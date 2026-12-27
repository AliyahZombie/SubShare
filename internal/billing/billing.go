// Package billing owns durable currency holds and terminal settlement.
package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/modelname"
	"github.com/AliyahZombie/SubShare/internal/money"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/store"
)

var ErrBalance = errors.New("insufficient_balance")
var ErrState = errors.New("billing_state_conflict")

// StaleHoldSeconds bounds ungraceful crash recovery without a per-request renew ticker.
const StaleHoldSeconds int64 = 1200

type Service struct {
	AfterSettlement func(context.Context, string)
	Store           *store.Store
	Now             func() time.Time

	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

func New(s *store.Store) *Service {
	return &Service{Store: s, Now: time.Now, cancels: map[string]context.CancelFunc{}}
}

func (s *Service) RegisterCancel(id string, cancel context.CancelFunc) {
	s.mu.Lock()
	if s.cancels == nil {
		s.cancels = map[string]context.CancelFunc{}
	}
	s.cancels[id] = cancel
	s.mu.Unlock()
}

func (s *Service) UnregisterCancel(id string) {
	s.mu.Lock()
	delete(s.cancels, id)
	s.mu.Unlock()
}

func (s *Service) triggerCancel(id string) {
	s.mu.Lock()
	cancel := s.cancels[id]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Service) isActive(id string) bool {
	s.mu.Lock()
	_, ok := s.cancels[id]
	s.mu.Unlock()
	return ok
}

type Snapshot struct {
	Price        pricing.Snapshot `json:"price"`
	GroupID      string           `json:"group_id"`
	GroupVersion int64            `json:"group_version"`
	Multiplier   string           `json:"multiplier"`
	Currency     string           `json:"currency"`
	FX           string           `json:"fx"`
	FXVersion    int64            `json:"fx_version"`
}
type Reservation struct {
	Attempt           string         `json:"attempt_id"`
	User              string         `json:"user_id"`
	APIKey            *string        `json:"api_key_id"`
	Credential        string         `json:"credential_id"`
	CredentialVersion int64          `json:"credential_version"`
	Hold              money.Amount   `json:"hold_nanos"`
	Snapshot          Snapshot       `json:"snapshot"`
	Input             metering.Input `json:"input"`
	Phase             string         `json:"phase"`
	Expires           int64          `json:"expires_at"`
	Cancel            bool           `json:"cancel_requested"`
	Charge            money.Amount   `json:"charge_nanos"`
	Revision          int64          `json:"revision"`
}

type ReserveRequest struct {
	AttemptID         string
	UserID            string
	APIKeyID          string
	CredentialID      string
	CredentialVersion int64
	Model             string
	Route             string
	ProfileVersion    string
	Price             pricing.Snapshot
	Input             metering.Input
}

func encode(v any) string { b, _ := json.Marshal(v); return string(b) }
func Price(p pricing.Prices, counts map[string]*int64, multiplier, fx string, mode money.Rounding) (money.Amount, error) {
	sum := new(big.Rat)
	for k, n := range counts {
		if n == nil {
			continue
		}
		if *n < 0 {
			return 0, fmt.Errorf("%w: negative token count %d for billing bucket %q", metering.ErrUsage, *n, k)
		}
		v, ok := p[k]
		if !ok {
			return 0, fmt.Errorf("%w: missing price bucket %q in resolved model prices", pricing.ErrPrice, k)
		}
		r, ok := new(big.Rat).SetString(v)
		if !ok || r.Sign() < 0 {
			return 0, fmt.Errorf("%w: invalid negative or unparseable price %q for bucket %q", pricing.ErrPrice, v, k)
		}
		r.Mul(r, new(big.Rat).SetInt64(*n))
		sum.Add(sum, r)
	}
	sum.Quo(sum, new(big.Rat).SetInt64(1000000))
	m, e := money.Positive(multiplier)
	if e != nil {
		return 0, e
	}
	f, e := money.Positive(fx)
	if e != nil {
		return 0, e
	}
	return money.Convert(sum, m, f, mode)
}
func effective(p pricing.Prices, m pricing.Mapping) pricing.Prices {
	out := pricing.Prices{}
	for k, v := range p {
		out[k] = v
	}
	if _, ok := out["cache_read"]; !ok && m.CacheInInput {
		out["cache_read"] = out["input"]
	}
	if _, ok := out["reasoning"]; !ok && m.ThoughtsInOutput {
		out["reasoning"] = out["output"]
	}
	return out
}

func computeHold(price pricing.Snapshot, in metering.Input, multiplier, fx string) (money.Amount, error) {
	worst := effective(price.Model.Worst(), price.Mapping)
	a, _ := new(big.Rat).SetString(worst["output"])
	b, _ := new(big.Rat).SetString(worst["reasoning"])
	if b != nil && a != nil && b.Cmp(a) > 0 {
		worst["output"] = worst["reasoning"]
	}
	return Price(worst, map[string]*int64{"input": &in.Upper, "output": &in.MaxOutput}, multiplier, fx, money.Ceiling)
}

func validateReserveInput(price pricing.Snapshot, in metering.Input) error {
	if in.Upper < 0 || in.Tokens < 0 || in.Upper > 100000000 || in.MaxOutput < 1 || in.MaxOutput > price.Mapping.MaxOutput || in.Version == "" {
		return fmt.Errorf("%w: invalid billing pre-hold input estimate (tokens=%d, upper=%d, max_output=%d, limit=%d, version=%q)", ErrState, in.Tokens, in.Upper, in.MaxOutput, price.Mapping.MaxOutput, in.Version)
	}
	if price.Model.Context < 1 {
		return fmt.Errorf("%w: pricing snapshot for %q has non-positive context window %d", metering.ErrUsage, price.Model.Canonical, price.Model.Context)
	}
	return pricing.Required(price.Model, price.Mapping)
}

// ReserveAttempt creates the attempt row, freezes pricing/FX/group snapshots,
// and reserves the wallet pre-hold in a single transaction (TX 1 of 2).
func (s *Service) ReserveAttempt(ctx context.Context, req ReserveRequest) (Reservation, error) {
	out := Reservation{
		Attempt:           req.AttemptID,
		User:              req.UserID,
		Credential:        req.CredentialID,
		CredentialVersion: req.CredentialVersion,
		Input:             req.Input,
		Phase:             "streaming",
	}
	if req.APIKeyID != "" {
		k := req.APIKeyID
		out.APIKey = &k
	}
	if err := validateReserveInput(req.Price, req.Input); err != nil {
		return out, err
	}
	now := s.Now().Unix()
	expiry := now + StaleHoldSeconds
	e := s.Store.Write(ctx, func(tx *store.Tx) error {
		var modelsJSON string
		e := tx.Row(ctx, `SELECT c.models,rev.billing_group_id,g.version,g.multiplier
 FROM users u
 JOIN api_keys k ON k.id=? AND k.user_id=u.id
 JOIN upstream_credentials c ON c.id=? AND c.version=?
 JOIN credential_revisions rev ON rev.credential_id=c.id AND rev.version=c.version
 JOIN billing_groups g ON g.id=rev.billing_group_id
 WHERE u.id=? AND u.disabled=0 AND k.revoked_at IS NULL AND c.status='active'`,
			req.APIKeyID, req.CredentialID, req.CredentialVersion, req.UserID,
		).Scan(&modelsJSON, &out.Snapshot.GroupID, &out.Snapshot.GroupVersion, &out.Snapshot.Multiplier)
		if errors.Is(e, sql.ErrNoRows) {
			return fmt.Errorf("%w: billing admission rejected for attempt %s (user disabled, API key revoked, or credential %s v%d inactive)", auth.ErrForbidden, req.AttemptID, req.CredentialID, req.CredentialVersion)
		}
		if e != nil {
			return e
		}
		var names []string
		if json.Unmarshal([]byte(modelsJSON), &names) != nil {
			return fmt.Errorf("%w: credential %s has corrupt models JSON during attempt %s reservation", ErrState, req.CredentialID, req.AttemptID)
		}
		matcher, err := modelname.LoadMatcher(ctx, tx.Rows)
		if err != nil {
			return err
		}
		if req.Model == "" || !matcher.Allows(names, req.Model) {
			return fmt.Errorf("%w: model %q is not authorized by credential %s whitelist for attempt %s", auth.ErrForbidden, req.Model, req.CredentialID, req.AttemptID)
		}
		if !matcher.Equal(req.Model, req.Price.Mapping.Native) {
			return fmt.Errorf("%w: requested model %q does not match resolved pricing mapping %q", pricing.ErrPrice, req.Model, req.Price.Mapping.Native)
		}
		out.Snapshot.Price = req.Price
		if e = tx.Row(ctx, "SELECT currency,fx_usd_to_base,fx_version FROM installation_config WHERE id=1").Scan(&out.Snapshot.Currency, &out.Snapshot.FX, &out.Snapshot.FXVersion); e != nil {
			return e
		}
		hold, e := computeHold(req.Price, req.Input, out.Snapshot.Multiplier, out.Snapshot.FX)
		if e != nil {
			return e
		}
		out.Hold = hold
		out.Expires = expiry
		res, e := tx.Exec(ctx, "UPDATE wallets SET open_holds_nanos=open_holds_nanos+? WHERE user_id=? AND balance_nanos>0 AND balance_nanos>=open_holds_nanos AND balance_nanos-open_holds_nanos>=?", int64(hold), req.UserID, int64(hold))
		if e != nil {
			return e
		}
		n64, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n64 != 1 {
			return fmt.Errorf("%w: insufficient available wallet balance for user %s to reserve pre-hold %s %s for model %q (attempt %s)", ErrBalance, req.UserID, hold.String(), out.Snapshot.Currency, req.Model, req.AttemptID)
		}
		if _, e = tx.Exec(ctx, "INSERT INTO request_attempts(id,user_id,api_key_id,credential_id,credential_version,model,lease_expires_at,route,profile_version,state,error_code,metering_state,bytes_received,created_at) VALUES(?,?,?,?,?,?,?,?,?,'streaming','','reserved',0,?)",
			req.AttemptID, req.UserID, req.APIKeyID, req.CredentialID, req.CredentialVersion, req.Model, expiry, req.Route, req.ProfileVersion, now,
		); e != nil {
			return e
		}
		_, e = tx.Exec(ctx, "INSERT INTO billing_reservations(attempt_id,user_id,api_key_id,credential_id,credential_version,hold_nanos,snapshot_json,input_json,phase,expires_at,created_at) VALUES(?,?,?,?,?,?,?,?,'streaming',?,?)",
			req.AttemptID, req.UserID, out.APIKey, req.CredentialID, req.CredentialVersion, int64(hold), encode(out.Snapshot), encode(req.Input), expiry, now,
		)
		return e
	})
	return out, e
}

// Reserve creates a billing reservation for an existing prepared attempt row.
func (s *Service) Reserve(ctx context.Context, attempt string, version int64, price pricing.Snapshot, in metering.Input) (Reservation, error) {
	out := Reservation{Attempt: attempt, Input: in, Phase: "streaming"}
	if err := validateReserveInput(price, in); err != nil {
		return out, err
	}
	e := s.Store.Write(ctx, func(tx *store.Tx) error {
		var old string
		e := tx.Row(ctx, "SELECT snapshot_json FROM billing_reservations WHERE attempt_id=?", attempt).Scan(&old)
		if e == nil {
			r, e := scan(tx.Row(ctx, "SELECT "+columns+" FROM billing_reservations WHERE attempt_id=?", attempt))
			if e != nil {
				return e
			}
			if e := ownership(ctx, tx, r); e != nil {
				return e
			}
			if r.CredentialVersion != version {
				return fmt.Errorf("%w: existing reservation for attempt %s has credential version %d, expected %d", ErrState, attempt, r.CredentialVersion, version)
			}
			if encode(r.Input) != encode(in) || encode(r.Snapshot.Price) != encode(price) {
				return fmt.Errorf("%w: existing reservation for attempt %s has mismatched frozen input or price snapshot", ErrState, attempt)
			}
			out = r
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		var native, modelsJSON, state string
		var expiry int64
		now := s.Now().Unix()
		e = tx.Row(ctx, `SELECT a.user_id,a.api_key_id,a.credential_id,a.credential_version,a.state,a.lease_expires_at,COALESCE(a.model,''),c.models,rev.billing_group_id,g.version,g.multiplier
 FROM request_attempts a
 JOIN users u ON u.id=a.user_id
 JOIN api_keys k ON k.id=a.api_key_id AND k.user_id=a.user_id
 JOIN upstream_credentials c ON c.id=a.credential_id AND c.version=?
 JOIN credential_revisions rev ON rev.credential_id=c.id AND rev.version=c.version
 JOIN billing_groups g ON g.id=rev.billing_group_id
 WHERE a.id=? AND u.disabled=0 AND k.revoked_at IS NULL AND c.status='active'`, version, attempt).Scan(
			&out.User, &out.APIKey, &out.Credential, &out.CredentialVersion, &state, &expiry, &native, &modelsJSON, &out.Snapshot.GroupID, &out.Snapshot.GroupVersion, &out.Snapshot.Multiplier,
		)
		if errors.Is(e, sql.ErrNoRows) {
			return fmt.Errorf("%w: prepared attempt %s cannot be reserved (user disabled, API key revoked, or credential version %d inactive)", auth.ErrForbidden, attempt, version)
		}
		if e != nil {
			return e
		}
		if state != "prepared" || expiry <= now {
			return fmt.Errorf("%w: prepared attempt %s is in state %q (expired=%v) and cannot be reserved", ErrState, attempt, state, expiry <= now)
		}
		var names []string
		if json.Unmarshal([]byte(modelsJSON), &names) != nil {
			return fmt.Errorf("%w: prepared attempt %s credential %s has corrupt models JSON", ErrState, attempt, out.Credential)
		}
		matcher, err := modelname.LoadMatcher(ctx, tx.Rows)
		if err != nil {
			return err
		}
		if native == "" || !matcher.Allows(names, native) {
			return fmt.Errorf("%w: prepared attempt %s model %q is not allowed by credential %s", auth.ErrForbidden, attempt, native, out.Credential)
		}
		if !matcher.Equal(native, price.Mapping.Native) {
			return fmt.Errorf("%w: prepared attempt %s model %q does not match pricing mapping %q", pricing.ErrPrice, attempt, native, price.Mapping.Native)
		}
		out.Snapshot.Price = price
		if e = tx.Row(ctx, "SELECT currency,fx_usd_to_base,fx_version FROM installation_config WHERE id=1").Scan(&out.Snapshot.Currency, &out.Snapshot.FX, &out.Snapshot.FXVersion); e != nil {
			return e
		}
		hold, e := computeHold(price, in, out.Snapshot.Multiplier, out.Snapshot.FX)
		if e != nil {
			return e
		}
		out.Hold = hold
		out.CredentialVersion = version
		out.Expires = expiry
		res, e := tx.Exec(ctx, "UPDATE wallets SET open_holds_nanos=open_holds_nanos+? WHERE user_id=? AND balance_nanos>0 AND balance_nanos>=open_holds_nanos AND balance_nanos-open_holds_nanos>=?", int64(hold), out.User, int64(hold))
		if e != nil {
			return e
		}
		n64, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n64 != 1 {
			return fmt.Errorf("%w: insufficient available balance for user %s to reserve pre-hold %s %s on prepared attempt %s", ErrBalance, out.User, hold.String(), out.Snapshot.Currency, attempt)
		}
		if _, e = tx.Exec(ctx, "UPDATE request_attempts SET credential_version=?,state='streaming' WHERE id=? AND state='prepared'", version, attempt); e != nil {
			return e
		}
		_, e = tx.Exec(ctx, "INSERT INTO billing_reservations(attempt_id,user_id,api_key_id,credential_id,credential_version,hold_nanos,snapshot_json,input_json,phase,expires_at,created_at) VALUES(?,?,?,?,?,?,?,?,'streaming',?,?)",
			attempt, out.User, out.APIKey, out.Credential, version, int64(hold), encode(out.Snapshot), encode(in), out.Expires, now,
		)
		return e
	})
	return out, e
}

func scan(row interface{ Scan(...any) error }) (Reservation, error) {
	var r Reservation
	var snap, input string
	var cancel int
	e := row.Scan(&r.Attempt, &r.User, &r.APIKey, &r.Credential, &r.CredentialVersion, &r.Hold, &snap, &input, &r.Phase, &r.Expires, &cancel, &r.Charge, &r.Revision)
	if e != nil {
		return r, e
	}
	r.Cancel = cancel == 1
	if json.Unmarshal([]byte(snap), &r.Snapshot) != nil || json.Unmarshal([]byte(input), &r.Input) != nil {
		return r, fmt.Errorf("%w: billing reservation %s has corrupt snapshot or input JSON", ErrState, r.Attempt)
	}
	return r, nil
}

const columns = "attempt_id,user_id,api_key_id,credential_id,credential_version,hold_nanos,snapshot_json,input_json,phase,expires_at,cancel_requested,charge_nanos,revision"

func (s *Service) Get(ctx context.Context, id string) (Reservation, error) {
	return scan(s.Store.QueryRow(ctx, "SELECT "+columns+" FROM billing_reservations WHERE attempt_id=?", id))
}
