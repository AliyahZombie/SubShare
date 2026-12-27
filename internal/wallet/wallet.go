// Package wallet appends manual postings and reads committed wallet state.
// Inference holds/settlements live in billing, sharing Store.Write and the same
// append-only wallet posting boundary.
package wallet

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/money"
	"github.com/AliyahZombie/SubShare/internal/store"
)

var ErrIdempotency = errors.New("idempotency_conflict")
var keyPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{8,128}$`)

type Service struct{ Store *store.Store }
type Balance struct {
	UserID    string       `json:"user_id"`
	Currency  string       `json:"currency"`
	Posted    money.Amount `json:"posted_nanos"`
	OpenHolds money.Amount `json:"open_holds_nanos"`
	Available money.Amount `json:"available_nanos"`
	Version   int64        `json:"version,string"`
}
type Entry struct {
	ID        string       `json:"id"`
	UserID    string       `json:"user_id"`
	ActorID   string       `json:"actor_id"`
	Delta     money.Amount `json:"delta_nanos"`
	Before    money.Amount `json:"before_nanos"`
	After     money.Amount `json:"after_nanos"`
	Currency  string       `json:"currency"`
	Reason    string       `json:"reason"`
	Key       string       `json:"idempotency_key"`
	Version   int64        `json:"version,string"`
	CreatedAt int64        `json:"created_at"`
}
type Adjustment struct {
	ActorID, UserID       string
	Delta                 money.Amount
	Currency, Reason, Key string
}

const entryColumns = "id,user_id,actor_id,delta_nanos,before_nanos,after_nanos,currency,reason,idempotency_key,version,created_at"

type scanner interface{ Scan(...any) error }

func scanEntry(row scanner) (Entry, error) {
	var e Entry
	err := row.Scan(&e.ID, &e.UserID, &e.ActorID, &e.Delta, &e.Before, &e.After, &e.Currency, &e.Reason, &e.Key, &e.Version, &e.CreatedAt)
	return e, err
}
func (s *Service) Adjust(ctx context.Context, in Adjustment) (Entry, bool, error) {
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Delta == 0 {
		return Entry{}, false, fmt.Errorf("%w: wallet adjustment delta must be non-zero", auth.ErrInput)
	}
	if len(in.Reason) == 0 || len(in.Reason) > 500 {
		return Entry{}, false, fmt.Errorf("%w: wallet adjustment reason length %d must be between 1 and 500 bytes", auth.ErrInput, len(in.Reason))
	}
	if !keyPattern.MatchString(in.Key) {
		return Entry{}, false, fmt.Errorf("%w: wallet adjustment idempotency_key %q must match ^[A-Za-z0-9_.:-]{8,128}$", auth.ErrInput, in.Key)
	}
	if in.Currency != "CNY" && in.Currency != "USD" {
		return Entry{}, false, fmt.Errorf("%w: wallet adjustment currency %q unsupported (expected CNY or USD)", auth.ErrInput, in.Currency)
	}
	canonical, _ := json.Marshal(struct {
		Actor, Target    string
		Delta            money.Amount
		Currency, Reason string
	}{in.ActorID, in.UserID, in.Delta, in.Currency, in.Reason})
	h := sha256.Sum256(canonical)
	digest := hex.EncodeToString(h[:])
	var out Entry
	replayed := false
	err := s.Store.Write(ctx, func(tx *store.Tx) error {
		if e := auth.AssertRoot(ctx, tx, in.ActorID); e != nil {
			return e
		}
		var oldHash string
		e := tx.Row(ctx, "SELECT request_hash FROM wallet_entries WHERE idempotency_key=?", in.Key).Scan(&oldHash)
		if e == nil {
			if oldHash != digest {
				return fmt.Errorf("%w: idempotency_key %q was previously used with different wallet adjustment parameters", ErrIdempotency, in.Key)
			}
			out, e = scanEntry(tx.Row(ctx, "SELECT "+entryColumns+" FROM wallet_entries WHERE idempotency_key=?", in.Key))
			replayed = true
			return e
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		var currency string
		if e = tx.Row(ctx, "SELECT currency FROM installation_config WHERE id=1").Scan(&currency); e != nil {
			return e
		}
		if currency != in.Currency {
			return fmt.Errorf("%w: wallet adjustment currency %q does not match installation currency %q", auth.ErrInput, in.Currency, currency)
		}
		var before money.Amount
		var version int64
		e = tx.Row(ctx, "SELECT balance_nanos,version FROM wallets WHERE user_id=?", in.UserID).Scan(&before, &version)
		if errors.Is(e, sql.ErrNoRows) {
			return fmt.Errorf("%w: wallet not found for target user %q", auth.ErrNotFound, in.UserID)
		}
		if e != nil {
			return e
		}
		after, e := money.Add(before, in.Delta)
		if e != nil {
			return e
		}
		if version == math.MaxInt64 {
			return fmt.Errorf("%w: wallet version counter for user %q reached int64 maximum", money.ErrOverflow, in.UserID)
		}
		out = Entry{ID: store.ID(), UserID: in.UserID, ActorID: in.ActorID, Delta: in.Delta, Before: before, After: after, Currency: currency, Reason: in.Reason, Key: in.Key, Version: version + 1, CreatedAt: time.Now().Unix()}
		if _, e = tx.Exec(ctx, "UPDATE wallets SET balance_nanos=?,version=? WHERE user_id=?", int64(after), out.Version, in.UserID); e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, "INSERT INTO wallet_entries("+entryColumns+",request_hash) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", out.ID, out.UserID, out.ActorID, int64(out.Delta), int64(out.Before), int64(out.After), out.Currency, out.Reason, out.Key, out.Version, out.CreatedAt, digest); e != nil {
			return e
		}
		return auth.Audit(ctx, tx, in.ActorID, "wallet_adjusted", out.ID, out.CreatedAt)
	})
	return out, replayed, err
}
func (s *Service) Get(ctx context.Context, actor, target string) (Balance, error) {
	var b Balance
	e := s.Store.QueryRow(ctx, "SELECT w.user_id,c.currency,w.balance_nanos,w.open_holds_nanos,w.version FROM wallets w CROSS JOIN installation_config c JOIN users a ON a.id=? WHERE w.user_id=? AND c.id=1 AND a.disabled=0 AND (a.id=w.user_id OR a.role='root')", actor, target).Scan(&b.UserID, &b.Currency, &b.Posted, &b.OpenHolds, &b.Version)
	if errors.Is(e, sql.ErrNoRows) {
		return b, fmt.Errorf("%w: actor %q is not authorized to read wallet for user %q (or wallet does not exist)", auth.ErrForbidden, actor, target)
	}
	if e != nil {
		return b, e
	}
	b.Available, e = money.Sub(b.Posted, b.OpenHolds)
	return b, e
}
func (s *Service) Ledger(ctx context.Context, actor, target string, before int64, limit int) ([]Entry, error) {
	if limit < 1 || limit > 100 {
		return nil, fmt.Errorf("%w: ledger limit %d must be between 1 and 100", auth.ErrInput, limit)
	}
	if before < 0 {
		return nil, fmt.Errorf("%w: ledger before_version %d must be non-negative", auth.ErrInput, before)
	}
	if _, e := s.Get(ctx, actor, target); e != nil {
		return nil, e
	}
	rows, e := s.Store.Query(ctx, "SELECT "+entryColumns+" FROM wallet_entries WHERE user_id=? AND (CAST(? AS BIGINT)=0 OR version<?) ORDER BY version DESC LIMIT ?", target, before, before, limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	entries := make([]Entry, 0)
	for rows.Next() {
		entry, e := scanEntry(rows)
		if e != nil {
			return nil, e
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}
