package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/money"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/store"
)

type Settlement struct {
	Attempt           string         `json:"attempt_id"`
	Revision          int64          `json:"revision"`
	EventKey          string         `json:"event_key"`
	Actor             string         `json:"actor_id"`
	Reason            string         `json:"reason"`
	Charge            money.Amount   `json:"charge_nanos"`
	Delta             money.Amount   `json:"delta_nanos"`
	Source            string         `json:"source"`
	Completeness      string         `json:"completeness"`
	Basis             string         `json:"basis"`
	DispatchUncertain bool           `json:"dispatch_uncertain"`
	Usage             metering.Usage `json:"usage"`
	Tier              int64          `json:"tier"`
	CreatedAt         int64          `json:"created_at"`
}

type SettleInput struct {
	Progress   metering.Progress
	Reason     string
	ErrorCode  string
	Bytes      int64
	Dispatched bool
}

func calculate(r Reservation, in SettleInput) (Settlement, error) {
	o := Settlement{
		Attempt:      r.Attempt,
		Actor:        r.User,
		Reason:       in.Reason,
		Source:       "estimated",
		Completeness: "partial",
		Basis:        "estimate_no_cache",
	}
	if !in.Dispatched {
		o.Source = "none"
		o.Completeness = "final"
		o.Basis = "not_sent"
		return o, nil
	}
	u := in.Progress.Usage
	if r.Snapshot.Price.Mapping.Rule == pricing.AGYEffortRule && in.Progress.Model != "" && !r.Snapshot.Price.Matches(in.Progress.Model) {
		u.Final = false
	}
	if u.Reliable() {
		o.Source = "observed"
		o.Basis = "last_known"
		if u.Final {
			o.Completeness = "final"
			o.Basis = "upstream_final"
		}
	} else if (in.ErrorCode == "upstream_error" || in.ErrorCode == "upstream_auth_error" || strings.HasPrefix(in.ErrorCode, "upstream_http_") || in.ErrorCode == "upstream_rate_limited" || in.ErrorCode == "upstream_bad_request" || in.ErrorCode == "upstream_server_error") && in.Bytes == 0 {
		o.Source = "none"
		o.Completeness = "final"
		o.Basis = "upstream_error"
		return o, nil
	} else {
		o.DispatchUncertain = in.Bytes == 0
		outTokens := in.Progress.Output.Tokens()
		u = metering.Usage{
			Input:      metering.Ptr(r.Input.Tokens),
			Candidates: metering.Ptr(outTokens),
			Output:     metering.Ptr(outTokens),
			Cache:      metering.Ptr(0),
		}
	}
	inputTokens := r.Input.Upper
	if u.Prompt != nil {
		inputTokens = *u.Prompt
	}
	prices, tier := r.Snapshot.Price.Model.At(inputTokens)
	prices = effective(prices, r.Snapshot.Price.Mapping)
	charge, e := Price(prices, map[string]*int64{
		"input":      u.Input,
		"cache_read": u.Cache,
		"output":     u.Candidates,
		"reasoning":  u.Thoughts,
	}, r.Snapshot.Multiplier, r.Snapshot.FX, money.HalfEven)
	o.Charge = charge
	o.Usage = u
	o.Tier = tier
	return o, e
}

func scanSettlement(row interface{ Scan(...any) error }) (Settlement, error) {
	var o Settlement
	var u string
	var d int
	e := row.Scan(&o.Attempt, &o.Revision, &o.EventKey, &o.Actor, &o.Reason, &o.Charge, &o.Delta, &o.Source, &o.Completeness, &o.Basis, &d, &u, &o.Tier, &o.CreatedAt)
	if e == nil {
		e = json.Unmarshal([]byte(u), &o.Usage)
	}
	o.DispatchUncertain = d == 1
	return o, e
}

const settlementCols = "attempt_id,revision,event_key,actor_id,reason,charge_nanos,delta_nanos,source,completeness,basis,dispatch_uncertain,usage_json,tier,created_at"

// Settle releases the wallet hold, posts the exact charge delta, and finalizes
// the reservation and attempt in one atomic transaction (TX 2 of 2).
func (s *Service) Settle(ctx context.Context, id string, in SettleInput) (Settlement, error) {
	var out Settlement
	var changedCredential string
	if in.Reason != "completed" && in.Reason != "cancelled" && in.Reason != "failed" && in.Reason != "recovery" && in.Reason != "shutdown" {
		return out, fmt.Errorf("%w: unsupported settlement reason %q for attempt %s", ErrState, in.Reason, id)
	}
	e := s.Store.Write(ctx, func(tx *store.Tx) error {
		r, e := scan(tx.Row(ctx, "SELECT "+columns+" FROM billing_reservations WHERE attempt_id=?", id))
		if e != nil {
			return e
		}
		if e = ownership(ctx, tx, r); e != nil {
			return e
		}
		if r.Phase == "settled" {
			out, e = scanSettlement(tx.Row(ctx, "SELECT "+settlementCols+" FROM billing_settlements WHERE attempt_id=? ORDER BY revision DESC LIMIT 1", id))
			return e
		}
		if in.Reason == "recovery" {
			var expired int
			if e = tx.Row(ctx, "SELECT count(*) FROM request_attempts WHERE id=? AND state IN('prepared','dispatching','streaming') AND lease_expires_at<=?", id, s.Now().Unix()).Scan(&expired); e != nil {
				return e
			}
			if expired != 1 {
				return fmt.Errorf("%w: recovery settlement skipped because attempt %s lease is not expired or already terminal", ErrState, id)
			}
		}
		out, e = calculate(r, in)
		if e != nil {
			return e
		}
		out.Revision = 1
		out.EventKey = "terminal:" + id
		out.Reason = in.Reason
		out.CreatedAt = s.Now().Unix()
		out.Delta = out.Charge

		var balance, holds money.Amount
		var version int64
		if e = tx.Row(ctx, "SELECT balance_nanos,open_holds_nanos,version FROM wallets WHERE user_id=?", r.User).Scan(&balance, &holds, &version); e != nil {
			return e
		}
		after, e := money.Sub(balance, out.Delta)
		if e != nil {
			return e
		}
		holds, e = money.Sub(holds, r.Hold)
		if e != nil || holds < 0 {
			return fmt.Errorf("%w: releasing hold %d from open_holds on attempt %s resulted in negative or overflowing balance", ErrState, int64(r.Hold), id)
		}
		if out.Delta != 0 {
			if version == math.MaxInt64 {
				return fmt.Errorf("%w: wallet version counter overflow during settlement of attempt %s", money.ErrOverflow, id)
			}
			version++
			if _, e = tx.Exec(ctx, "INSERT INTO wallet_entries(id,user_id,actor_id,delta_nanos,before_nanos,after_nanos,currency,reason,idempotency_key,request_hash,version,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
				store.ID(), r.User, out.Actor, -int64(out.Delta), int64(balance), int64(after), r.Snapshot.Currency, "billing:"+in.Reason, "billing:"+id+":"+strconv.FormatInt(out.Revision, 10), "attempt:"+id, version, out.CreatedAt,
			); e != nil {
				return e
			}
		}
		if _, e = tx.Exec(ctx, "UPDATE wallets SET balance_nanos=?,open_holds_nanos=?,version=? WHERE user_id=?", int64(after), int64(holds), version, r.User); e != nil {
			return e
		}
		uncertain := 0
		if out.DispatchUncertain {
			uncertain = 1
		}
		if _, e = tx.Exec(ctx, "INSERT INTO billing_settlements("+settlementCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			id, out.Revision, out.EventKey, out.Actor, out.Reason, int64(out.Charge), int64(out.Delta), out.Source, out.Completeness, out.Basis, uncertain, encode(out.Usage), out.Tier, out.CreatedAt,
		); e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, "UPDATE billing_reservations SET phase='settled',charge_nanos=?,revision=? WHERE attempt_id=?", int64(out.Charge), out.Revision, id); e != nil {
			return e
		}
		state := "completed"
		if in.Reason != "completed" {
			state = "cancelled"
			if in.Reason == "failed" || in.Reason == "recovery" {
				state = "interrupted"
			}
		}
		code := in.ErrorCode
		if out.DispatchUncertain && code == "" {
			code = "dispatch_uncertain"
		}
		if in.Progress.InvalidUsage {
			code = "invalid_usage"
		}
		if in.Progress.Model != "" && !r.Snapshot.Price.Matches(in.Progress.Model) {
			code = "model_mismatch"
			if e = auth.Audit(ctx, tx, r.User, "response_model_mismatch", id, out.CreatedAt); e != nil {
				return e
			}
		}
		bytes := in.Bytes
		if bytes < 0 {
			bytes = 0
		}
		if _, e = tx.Exec(ctx, "UPDATE request_attempts SET state=?,metering_state=?,error_code=?,bytes_received=?,finished_at=COALESCE(finished_at,?) WHERE id=?",
			state, out.Source+":"+out.Completeness, code, bytes, out.CreatedAt, id,
		); e != nil {
			return e
		}
		changedCredential = r.Credential
		return auth.Audit(ctx, tx, r.User, "billing_"+out.Basis, id, out.CreatedAt)
	})
	if e == nil && changedCredential != "" && s.AfterSettlement != nil {
		s.AfterSettlement(ctx, changedCredential)
	}
	return out, e
}
