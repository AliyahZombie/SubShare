package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/AliyahZombie/SubShare/internal/store"
)

// APIKey contains safe metadata only. Plaintext is returned by CreateAPIKey once.
type APIKey struct {
	ID        string `json:"id"`
	UserID    string `json:"user_id"`
	Prefix    string `json:"prefix"`
	Label     string `json:"label"`
	Scope     string `json:"scope"`
	CreatedAt int64  `json:"created_at"`
	RevokedAt *int64 `json:"revoked_at"`
}

func keyOwner(ctx context.Context, tx *store.Tx, actor, user string) error {
	if actor != user {
		if e := AssertRoot(ctx, tx, actor); e != nil {
			return e
		}
	}
	var n int
	if e := tx.Row(ctx, "SELECT count(*) FROM users WHERE id=?", user).Scan(&n); e != nil {
		return e
	}
	if n != 1 {
		return fmt.Errorf("%w: target API key owner user %q not found", ErrNotFound, user)
	}
	return nil
}
func (a *Service) CreateAPIKey(ctx context.Context, actor, user, label string) (APIKey, string, error) {
	label = strings.TrimSpace(label)
	if len(label) > 100 || !utf8.ValidString(label) || strings.ContainsAny(label, "\r\n\x00") {
		return APIKey{}, "", fmt.Errorf("%w: API key label must be valid UTF-8 up to 100 bytes without control characters", ErrInput)
	}
	secret := token()
	k := APIKey{ID: store.ID(), UserID: user, Prefix: secret[:8], Label: label, Scope: "client_only", CreatedAt: a.Now().Unix()}
	e := a.Store.Write(ctx, func(tx *store.Tx) error {
		if e := keyOwner(ctx, tx, actor, user); e != nil {
			return e
		}
		var disabled bool
		if e := tx.Row(ctx, "SELECT disabled FROM users WHERE id=?", user).Scan(&disabled); e != nil {
			return e
		}
		if disabled {
			return fmt.Errorf("%w: cannot create API key for disabled user %q", ErrNotFound, user)
		}
		if _, e := tx.Exec(ctx, "INSERT INTO api_keys(id,user_id,key_hash,prefix,label,created_at) VALUES(?,?,?,?,?,?)", k.ID, user, Hash(secret), k.Prefix, label, k.CreatedAt); e != nil {
			return e
		}
		return Audit(ctx, tx, actor, "api_key_created", k.ID, k.CreatedAt)
	})
	if e != nil {
		return APIKey{}, "", e
	}
	return k, secret, nil
}
func (a *Service) APIKeys(ctx context.Context, actor, user string) ([]APIKey, error) {
	out := []APIKey{}
	e := a.Store.Read(ctx, func(tx *store.Tx) error {
		if e := keyOwner(ctx, tx, actor, user); e != nil {
			return e
		}
		rows, e := tx.Rows(ctx, "SELECT id,user_id,prefix,label,created_at,revoked_at FROM api_keys WHERE user_id=? ORDER BY created_at DESC,id", user)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var k APIKey
			if e = rows.Scan(&k.ID, &k.UserID, &k.Prefix, &k.Label, &k.CreatedAt, &k.RevokedAt); e != nil {
				return e
			}
			k.Scope = "client_only"
			out = append(out, k)
		}
		return rows.Err()
	})
	return out, e
}
func (a *Service) RevokeAPIKey(ctx context.Context, actor, user, id string) error {
	return a.Store.Write(ctx, func(tx *store.Tx) error {
		if e := keyOwner(ctx, tx, actor, user); e != nil {
			return e
		}
		res, e := tx.Exec(ctx, "UPDATE api_keys SET revoked_at=COALESCE(revoked_at,?) WHERE id=? AND user_id=?", a.Now().Unix(), id, user)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return fmt.Errorf("%w: API key %q not found for user %q", ErrNotFound, id, user)
		}
		return Audit(ctx, tx, actor, "api_key_revoked", id, a.Now().Unix())
	})
}
func (a *Service) authenticateKey(ctx context.Context, secret string) (Principal, error) {
	var p Principal
	if strings.TrimSpace(secret) == "" {
		return p, fmt.Errorf("%w: Bearer API key is empty", ErrSession)
	}
	if !ValidToken(secret) {
		return p, fmt.Errorf("%w: Bearer API key has invalid token format (expected 43-char base64url key)", ErrSession)
	}
	var prefix string
	var revokedAt sql.NullInt64
	e := a.Store.QueryRow(ctx, "SELECT u.id,u.username,u.role,u.disabled,u.created_at,k.id,k.prefix,k.revoked_at FROM api_keys k JOIN users u ON u.id=k.user_id WHERE k.key_hash=?", Hash(secret)).Scan(&p.User.ID, &p.User.Username, &p.User.Role, &p.User.Disabled, &p.User.CreatedAt, &p.APIKeyID, &prefix, &revokedAt)
	if errors.Is(e, sql.ErrNoRows) {
		return Principal{}, fmt.Errorf("%w: Bearer API key not found", ErrSession)
	}
	if e != nil {
		return Principal{}, e
	}
	if revokedAt.Valid {
		return Principal{}, fmt.Errorf("%w: Bearer API key (prefix %s) has been revoked", ErrSession, prefix)
	}
	if p.User.Disabled {
		return Principal{}, fmt.Errorf("%w: Bearer API key (prefix %s) owner account %q is disabled", ErrSession, prefix, p.User.Username)
	}
	p.ClientOnly = true
	p.Mode = "bearer"
	return p, nil
}
