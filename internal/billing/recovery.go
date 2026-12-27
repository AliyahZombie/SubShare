package billing

import (
	"context"
	"errors"
	"fmt"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/store"
)

func (s *Service) Cancel(ctx context.Context, actor, id string) error {
	e := s.Store.Write(ctx, func(tx *store.Tx) error {
		res, e := tx.Exec(ctx, "UPDATE billing_reservations SET cancel_requested=1 WHERE attempt_id=? AND EXISTS(SELECT 1 FROM users WHERE id=? AND disabled=0 AND (role='root' OR id=billing_reservations.user_id))", id, actor)
		if e != nil {
			return e
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			return fmt.Errorf("%w: actor %q is not authorized to cancel attempt %q (or attempt reservation does not exist)", auth.ErrForbidden, actor, id)
		}
		return auth.Audit(ctx, tx, actor, "request_cancelled", id, s.Now().Unix())
	})
	if e == nil {
		s.triggerCancel(id)
	}
	return e
}

// Recover settles expired holds left behind by ungraceful process crashes.
func (s *Service) Recover(ctx context.Context) error {
	rows, e := s.Store.Query(ctx, "SELECT a.id FROM request_attempts a WHERE a.state IN('prepared','dispatching','streaming') AND a.lease_expires_at<=?", s.Now().Unix())
	if e != nil {
		return e
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			rows.Close()
			return e
		}
		ids = append(ids, id)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, id := range ids {
		if s.isActive(id) {
			continue
		}
		var reserved bool
		e = s.Store.Write(ctx, func(tx *store.Tx) error {
			var n int
			if e := tx.Row(ctx, "SELECT count(*) FROM billing_reservations WHERE attempt_id=?", id).Scan(&n); e != nil {
				return e
			}
			reserved = n != 0
			if reserved {
				return nil
			}
			_, e := tx.Exec(ctx, "UPDATE request_attempts SET state='interrupted',error_code='dispatch_uncertain',finished_at=? WHERE id=? AND state IN('prepared','dispatching','streaming') AND lease_expires_at<=?", s.Now().Unix(), id, s.Now().Unix())
			return e
		})
		if e != nil {
			return e
		}
		if reserved {
			if _, e = s.Settle(ctx, id, SettleInput{Reason: "recovery", Dispatched: true}); e != nil && !errors.Is(e, ErrState) {
				return e
			}
		}
	}
	return nil
}

// ownership is checked before every settlement, including nullable legacy keys.
func ownership(ctx context.Context, tx *store.Tx, r Reservation) error {
	var user, credential string
	var key *string
	var version int64
	if e := tx.Row(ctx, "SELECT user_id,api_key_id,credential_id,credential_version FROM request_attempts WHERE id=?", r.Attempt).Scan(&user, &key, &credential, &version); e != nil {
		return e
	}
	sameKey := (key == nil && r.APIKey == nil) || (key != nil && r.APIKey != nil && *key == *r.APIKey)
	if user != r.User || credential != r.Credential || version != r.CredentialVersion || !sameKey {
		return fmt.Errorf("%w: billing reservation ownership mismatch for attempt %s", ErrState, r.Attempt)
	}
	return nil
}

func (s *Service) Bill(ctx context.Context, actor, id string) (Reservation, []Settlement, error) {
	var allowed int
	if e := s.Store.QueryRow(ctx, "SELECT count(*) FROM billing_reservations b JOIN users u ON u.id=? WHERE b.attempt_id=? AND u.disabled=0 AND (u.id=b.user_id OR u.role='root')", actor, id).Scan(&allowed); e != nil {
		return Reservation{}, nil, e
	}
	if allowed != 1 {
		return Reservation{}, nil, fmt.Errorf("%w: actor %q is not authorized to read bill for attempt %q (or attempt reservation does not exist)", auth.ErrForbidden, actor, id)
	}
	r, e := s.Get(ctx, id)
	if e != nil {
		return r, nil, e
	}
	rows, e := s.Store.Query(ctx, "SELECT "+settlementCols+" FROM billing_settlements WHERE attempt_id=? ORDER BY revision", id)
	if e != nil {
		return r, nil, e
	}
	defer rows.Close()
	out := []Settlement{}
	for rows.Next() {
		v, e := scanSettlement(rows)
		if e != nil {
			return r, nil, e
		}
		out = append(out, v)
	}
	return r, out, rows.Err()
}
