package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/store"
)

var ErrNotFound = errors.New("not_found")
var ErrLastRoot = errors.New("last_root")

// SetUser and session revocation share the same DB transaction and lock as
// bootstrap and wallet writes, preventing two roots disabling each other.
func (a *Service) SetUser(ctx context.Context, actor, target, role string, disabled bool) (User, error) {
	if role != "root" && role != "user" {
		return User{}, fmt.Errorf("%w: invalid user role %q (expected \"root\" or \"user\")", ErrInput, role)
	}
	var u User
	e := a.Store.Write(ctx, func(tx *store.Tx) error {
		if e := AssertRoot(ctx, tx, actor); e != nil {
			return e
		}
		var oldRole string
		var oldDisabled int
		e := tx.Row(ctx, "SELECT id,username,role,disabled,created_at FROM users WHERE id=?", target).Scan(&u.ID, &u.Username, &oldRole, &oldDisabled, &u.CreatedAt)
		if errors.Is(e, sql.ErrNoRows) {
			return fmt.Errorf("%w: user %q not found for role/status update", ErrNotFound, target)
		}
		if e != nil {
			return e
		}
		if oldRole == "root" && oldDisabled == 0 && (role != "root" || disabled) {
			var count int
			if e = tx.Row(ctx, "SELECT count(*) FROM users WHERE role='root' AND disabled=0").Scan(&count); e != nil {
				return e
			}
			if count <= 1 {
				return fmt.Errorf("%w: cannot demote or disable %q because it is the last active root account", ErrLastRoot, u.Username)
			}
		}
		bit := 0
		if disabled {
			bit = 1
		}
		if _, e = tx.Exec(ctx, "UPDATE users SET role=?,disabled=? WHERE id=?", role, bit, target); e != nil {
			return e
		}
		if oldRole != role || disabled {
			if _, e = tx.Exec(ctx, "UPDATE sessions SET revoked_at=? WHERE user_id=? AND revoked_at IS NULL", a.Now().Unix(), target); e != nil {
				return e
			}
		}
		u.Role = role
		u.Disabled = disabled
		return Audit(ctx, tx, actor, "user_updated", target, a.Now().Unix())
	})
	return u, e
}
func (a *Service) RevokeUserSessions(ctx context.Context, actor, target string) error {
	return a.Store.Write(ctx, func(tx *store.Tx) error {
		if e := AssertRoot(ctx, tx, actor); e != nil {
			return e
		}
		var id string
		e := tx.Row(ctx, "SELECT id FROM users WHERE id=?", target).Scan(&id)
		if errors.Is(e, sql.ErrNoRows) {
			return fmt.Errorf("%w: user %q not found for session revocation", ErrNotFound, target)
		}
		if e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, "UPDATE sessions SET revoked_at=? WHERE user_id=? AND revoked_at IS NULL", a.Now().Unix(), target); e != nil {
			return e
		}
		return Audit(ctx, tx, actor, "sessions_revoked", target, a.Now().Unix())
	})
}
