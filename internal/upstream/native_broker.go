package upstream

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/store"
	"time"
)

var ErrBrokerBusy = errors.New("native_broker_busy")
var ErrBrokerFence = errors.New("native_broker_lease_lost")

type BrokerLease struct {
	CredentialID, Owner       string
	Fence, Version, ExpiresAt int64
}
type NativeSnapshot struct {
	CredentialVersion int64           `json:"credential_version,omitempty"`
	ObservedAt        int64           `json:"observed_at"`
	NativeVersion     string          `json:"native_version"`
	Data              json.RawMessage `json:"quota"`
}

func (r *Repository) AcquireBroker(ctx context.Context, c Credential) (BrokerLease, error) {
	l := BrokerLease{CredentialID: c.ID, Owner: store.ID(), Version: c.Version, ExpiresAt: time.Now().Add(90 * time.Second).Unix()}
	e := r.Store.Write(ctx, func(tx *store.Tx) error {
		var version int64
		var status string
		if e := tx.Row(ctx, "SELECT version,status FROM upstream_credentials WHERE id=?", c.ID).Scan(&version, &status); e != nil {
			return e
		}
		if version != c.Version || status != "active" {
			return fmt.Errorf("%w: cannot acquire broker lease for credential %s (db v%d status=%q, expected v%d active)", auth.ErrConflict, c.ID, version, status, c.Version)
		}
		var expires int64
		e := tx.Row(ctx, "SELECT expires_at,fence FROM native_broker_leases WHERE credential_id=?", c.ID).Scan(&expires, &l.Fence)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		now := time.Now().Unix()
		if e == nil && expires > now {
			return fmt.Errorf("%w: native broker lease for credential %s is held until %d", ErrBrokerBusy, c.ID, expires)
		}
		l.Fence++
		_, e = tx.Exec(ctx, "INSERT INTO native_broker_leases(credential_id,owner,fence,expires_at,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(credential_id) DO UPDATE SET owner=excluded.owner,fence=excluded.fence,expires_at=excluded.expires_at,updated_at=excluded.updated_at", c.ID, l.Owner, l.Fence, l.ExpiresAt, now)
		return e
	})
	return l, e
}
func (r *Repository) ReleaseBroker(ctx context.Context, l BrokerLease) error {
	return r.Store.Write(ctx, func(tx *store.Tx) error {
		_, e := tx.Exec(ctx, "UPDATE native_broker_leases SET expires_at=0,owner='' WHERE credential_id=? AND owner=? AND fence=?", l.CredentialID, l.Owner, l.Fence)
		return e
	})
}
func (r *Repository) NativeSnapshot(ctx context.Context, c Credential) (NativeSnapshot, error) {
	s := NativeSnapshot{CredentialVersion: c.Version}
	var raw string
	e := r.Store.QueryRow(ctx, "SELECT observed_at,native_version,result_json FROM native_broker_observations WHERE credential_id=? AND credential_version=?", c.ID, c.Version).Scan(&s.ObservedAt, &s.NativeVersion, &raw)
	s.Data = json.RawMessage(raw)
	return s, e
}

// FinishBroker fences both the lease and credential CAS in the same transaction.
// New native refresh tokens are persisted even if quota reading failed later.
func (r *Repository) FinishBroker(ctx context.Context, l BrokerLease, c Credential, secret *Secret, snapshot *NativeSnapshot, reauth bool) (Credential, error) {
	next := c
	changed := secret != nil || reauth
	if changed {
		next.Version++
		if reauth {
			next.Status = "reauth"
		}
	}
	var key, cipher string
	var e error
	if secret != nil {
		key, cipher, e = r.Keys.Seal(c.ID, next.Version, *secret)
		if e != nil {
			return c, e
		}
	} else if reauth {
		old, e := r.Secret(ctx, c)
		if e != nil {
			return c, e
		}
		key, cipher, e = r.Keys.Seal(c.ID, next.Version, old)
		if e != nil {
			return c, e
		}
	}
	e = r.Store.Write(ctx, func(tx *store.Tx) error {
		var n int
		if e := tx.Row(ctx, "SELECT count(*) FROM native_broker_leases l JOIN upstream_credentials c ON c.id=l.credential_id WHERE l.credential_id=? AND l.owner=? AND l.fence=? AND l.expires_at>? AND c.version=? AND c.status='active'", c.ID, l.Owner, l.Fence, time.Now().Unix(), c.Version).Scan(&n); e != nil {
			return e
		}
		if n != 1 {
			return fmt.Errorf("%w: native broker lease fence %d expired or credential %s v%d changed before commit", ErrBrokerFence, l.Fence, c.ID, c.Version)
		}
		if changed {
			res, e := tx.Exec(ctx, "UPDATE upstream_credentials SET version=?,status=?,key_id=?,secret_cipher=?,backoff_until=0 WHERE id=? AND version=?", next.Version, next.Status, key, cipher, c.ID, c.Version)
			if e != nil {
				return e
			}
			n, e := res.RowsAffected()
			if e != nil || n != 1 {
				return fmt.Errorf("%w: CAS update failed while committing broker rotation for credential %s v%d", ErrBrokerFence, c.ID, c.Version)
			}
			var actor string
			if e = tx.Row(ctx, "SELECT actor_id FROM credential_revisions WHERE credential_id=? ORDER BY version DESC LIMIT 1", c.ID).Scan(&actor); e != nil {
				return e
			}
			if e = recordRevision(ctx, tx, actor, c.ID); e != nil {
				return e
			}
			if _, e = tx.Exec(ctx, "INSERT INTO audit_events(id,actor_id,action,target_id,created_at) VALUES(?,NULL,?,?,?)", store.ID(), "native_broker_credential_rotated", c.ID, time.Now().Unix()); e != nil {
				return e
			}
		}
		if snapshot != nil {
			_, e := tx.Exec(ctx, "INSERT INTO native_broker_observations(credential_id,credential_version,observed_at,native_version,result_json) VALUES(?,?,?,?,?) ON CONFLICT(credential_id) DO UPDATE SET credential_version=excluded.credential_version,observed_at=excluded.observed_at,native_version=excluded.native_version,result_json=excluded.result_json", c.ID, next.Version, snapshot.ObservedAt, snapshot.NativeVersion, string(snapshot.Data))
			if e != nil {
				return e
			}
		}
		return nil
	})
	return next, e
}
func (r *Repository) BrokerBackoff(ctx context.Context, l BrokerLease) error {
	return r.Store.Write(ctx, func(tx *store.Tx) error {
		_, e := tx.Exec(ctx, "UPDATE upstream_credentials SET backoff_until=? WHERE id=? AND version=? AND EXISTS(SELECT 1 FROM native_broker_leases WHERE credential_id=? AND owner=? AND fence=? AND expires_at>?)", time.Now().Add(time.Minute).Unix(), l.CredentialID, l.Version, l.CredentialID, l.Owner, l.Fence, time.Now().Unix())
		return e
	})
}
