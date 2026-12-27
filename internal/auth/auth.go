package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AliyahZombie/SubShare/internal/store"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInput       = errors.New("invalid_input")
	ErrCredentials = errors.New("invalid_credentials")
	ErrForbidden   = errors.New("forbidden")
	ErrConflict    = errors.New("conflict")
	ErrRateLimited = errors.New("rate_limited")
	ErrSession     = errors.New("invalid_session")
)

const PasswordCost = 12
const AccessTTL = 15 * time.Minute
const RefreshTTL = 7 * 24 * time.Hour

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{2,31}$`)
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("subshare-dummy-password"), PasswordCost)

type User struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Role      string `json:"role"`
	Disabled  bool   `json:"disabled"`
	CreatedAt int64  `json:"created_at"`
}
type Principal struct {
	User                                User
	ClientOnly                          bool
	SessionID, FamilyID, Mode, CSRFHash string
	APIKeyID                            string
}
type Tokens struct {
	Access, Refresh, CSRF             string
	AccessExpiresAt, RefreshExpiresAt int64
}
type Service struct {
	Store *store.Store
	Now   func() time.Time
}

func New(s *store.Store) *Service { return &Service{Store: s, Now: time.Now} }
func NormalizeUsername(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if !usernamePattern.MatchString(s) {
		return "", fmt.Errorf("%w: username %q must be 3-32 lowercase ASCII chars matching ^[a-z0-9][a-z0-9_.-]{2,31}$", ErrInput, s)
	}
	return s, nil
}
func HashPassword(s string) (string, error) {
	if len(s) < 12 || len(s) > 72 {
		return "", fmt.Errorf("%w: password byte length %d must be between 12 and 72 bytes", ErrInput, len(s))
	}
	if !utf8.ValidString(s) {
		return "", fmt.Errorf("%w: password must be valid UTF-8", ErrInput)
	}
	if strings.ContainsRune(s, 0) {
		return "", fmt.Errorf("%w: password must not contain NUL bytes", ErrInput)
	}
	h, e := bcrypt.GenerateFromPassword([]byte(s), PasswordCost)
	return string(h), e
}
func Hash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func token() string {
	var b [32]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic("secure random unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func ValidToken(s string) bool {
	if len(s) != 43 {
		return false
	}
	b, e := base64.RawURLEncoding.DecodeString(s)
	return e == nil && len(b) == 32
}
func (a *Service) Bootstrap(ctx context.Context, username, password string) (User, error) {
	return a.create(ctx, username, password, true, "")
}
func (a *Service) Register(ctx context.Context, username, password string) (User, error) {
	return a.create(ctx, username, password, false, "")
}

// CreateUser creates an ordinary, active user with a zero wallet, regardless of
// the public registration setting. The actor is rechecked in the write transaction.
func (a *Service) CreateUser(ctx context.Context, actor, username, password string) (User, error) {
	if actor == "" {
		return User{}, fmt.Errorf("%w: CreateUser requires a non-empty root actor ID", ErrForbidden)
	}
	return a.create(ctx, username, password, false, actor)
}
func (a *Service) create(ctx context.Context, username, password string, bootstrap bool, actor string) (User, error) {
	username, e := NormalizeUsername(username)
	if e != nil {
		return User{}, e
	}
	hash, e := HashPassword(password)
	if e != nil {
		return User{}, e
	}
	role := "user"
	if bootstrap {
		role = "root"
	}
	u := User{ID: store.ID(), Username: username, Role: role, CreatedAt: a.Now().Unix()}
	e = a.Store.Write(ctx, func(tx *store.Tx) error {
		if actor != "" {
			if e := AssertRoot(ctx, tx, actor); e != nil {
				return e
			}
		}
		if bootstrap {
			var consumed, roots int
			if e := tx.Row(ctx, "SELECT consumed FROM bootstrap_state WHERE id=1").Scan(&consumed); e != nil {
				return e
			}
			if e := tx.Row(ctx, "SELECT count(*) FROM users WHERE role='root'").Scan(&roots); e != nil {
				return e
			}
			if consumed != 0 || roots != 0 {
				return fmt.Errorf("%w: root bootstrap has already been consumed (consumed=%d, existing_roots=%d)", ErrConflict, consumed, roots)
			}
		}
		var exists int
		if e := tx.Row(ctx, "SELECT count(*) FROM users WHERE username=?", username).Scan(&exists); e != nil {
			return e
		}
		if exists != 0 {
			return fmt.Errorf("%w: username %q is already registered", ErrConflict, username)
		}
		if _, e := tx.Exec(ctx, "INSERT INTO users(id,username,password_hash,role,disabled,created_at) VALUES(?,?,?,?,0,?)", u.ID, u.Username, hash, u.Role, u.CreatedAt); e != nil {
			return e
		}
		if _, e := tx.Exec(ctx, "INSERT INTO wallets(user_id) VALUES(?)", u.ID); e != nil {
			return e
		}
		if bootstrap {
			if _, e := tx.Exec(ctx, "UPDATE bootstrap_state SET consumed=1 WHERE id=1"); e != nil {
				return e
			}
		}
		if actor == "" {
			actor = u.ID
		}
		return Audit(ctx, tx, actor, "user_created", u.ID, a.Now().Unix())
	})
	return u, e
}
func Audit(ctx context.Context, tx *store.Tx, actor, action, target string, now int64) error {
	_, e := tx.Exec(ctx, "INSERT INTO audit_events(id,actor_id,action,target_id,created_at) VALUES(?,?,?,?,?)", store.ID(), actor, action, target, now)
	return e
}
func AssertRoot(ctx context.Context, tx *store.Tx, actor string) error {
	var role string
	var disabled int
	e := tx.Row(ctx, "SELECT role,disabled FROM users WHERE id=?", actor).Scan(&role, &disabled)
	if errors.Is(e, sql.ErrNoRows) {
		return fmt.Errorf("%w: actor user %q does not exist", ErrForbidden, actor)
	}
	if e != nil {
		return e
	}
	if disabled != 0 {
		return fmt.Errorf("%w: actor user %q is disabled", ErrForbidden, actor)
	}
	if role != "root" {
		return fmt.Errorf("%w: actor user %q has role %q; root role is required", ErrForbidden, actor, role)
	}
	return nil
}
func (a *Service) Login(ctx context.Context, username, password, mode, ip string) (User, Tokens, error) {
	if mode != "cookie" {
		return User{}, Tokens{}, fmt.Errorf("%w: login mode %q is unsupported (only mode=\"cookie\" is allowed)", ErrInput, mode)
	}
	normalized, e := NormalizeUsername(username)
	if e != nil {
		normalized = "!invalid"
	}
	if e = a.limit(ctx, normalized, ip); e != nil {
		return User{}, Tokens{}, e
	}
	var u User
	var hash string
	var disabled int
	e = a.Store.QueryRow(ctx, "SELECT id,username,role,disabled,created_at,password_hash FROM users WHERE username=?", normalized).Scan(&u.ID, &u.Username, &u.Role, &disabled, &u.CreatedAt, &hash)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return User{}, Tokens{}, e
	}
	candidate := []byte(hash)
	if e != nil {
		candidate = dummyHash
	}
	passwordOK := bcrypt.CompareHashAndPassword(candidate, []byte(password)) == nil
	if errors.Is(e, sql.ErrNoRows) {
		return User{}, Tokens{}, fmt.Errorf("%w: login rejected for unknown username %q", ErrCredentials, normalized)
	}
	if disabled != 0 {
		return User{}, Tokens{}, fmt.Errorf("%w: login rejected because account %q is disabled", ErrCredentials, u.Username)
	}
	if !passwordOK {
		return User{}, Tokens{}, fmt.Errorf("%w: login rejected due to incorrect password for user %q", ErrCredentials, u.Username)
	}
	var tokens Tokens
	e = a.Store.Write(ctx, func(tx *store.Tx) error {
		var currentHash string
		if e := tx.Row(ctx, "SELECT role,disabled,password_hash FROM users WHERE id=?", u.ID).Scan(&u.Role, &disabled, &currentHash); e != nil {
			return e
		}
		if disabled != 0 || currentHash != hash {
			return fmt.Errorf("%w: login aborted because account %q state or password changed concurrently", ErrCredentials, u.Username)
		}
		_, t, e := a.newSession(ctx, tx, u.ID, store.ID())
		tokens = t
		return e
	})
	return u, tokens, e
}
func (a *Service) limit(ctx context.Context, username, ip string) error {
	now := a.Now().Unix()
	limitedBucket := ""
	e := a.Store.Write(ctx, func(tx *store.Tx) error {
		for _, bucket := range []struct {
			kind string
			key  string
			max  int
		}{{"ip", "ip:" + ip, 60}, {"username", "user:" + username, 10}} {
			key := Hash(bucket.key)
			var attempts int
			var start int64
			e := tx.Row(ctx, "SELECT attempts,window_start FROM login_limits WHERE key_hash=?", key).Scan(&attempts, &start)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return e
			}
			if errors.Is(e, sql.ErrNoRows) || now-start >= 300 {
				attempts = 0
				start = now
			}
			if attempts >= bucket.max {
				if limitedBucket == "" {
					limitedBucket = bucket.kind
				}
			} else {
				attempts++
			}
			if _, e = tx.Exec(ctx, "INSERT INTO login_limits(key_hash,attempts,window_start) VALUES(?,?,?) ON CONFLICT(key_hash) DO UPDATE SET attempts=excluded.attempts,window_start=excluded.window_start", key, attempts, start); e != nil {
				return e
			}
		}
		// Bounded retention for expired IP/user buckets; no raw username/IP stored.
		_, e := tx.Exec(ctx, "DELETE FROM login_limits WHERE window_start<?", now-600)
		return e
	})
	if e != nil {
		return e
	}
	if limitedBucket == "ip" {
		return fmt.Errorf("%w: login rate limit exceeded for client IP (max 60 attempts per 5 minutes)", ErrRateLimited)
	}
	if limitedBucket == "username" {
		return fmt.Errorf("%w: login rate limit exceeded for username %q (max 10 attempts per 5 minutes)", ErrRateLimited, username)
	}
	return nil
}
func (a *Service) newSession(ctx context.Context, tx *store.Tx, user, family string) (string, Tokens, error) {
	now := a.Now().Unix()
	id := store.ID()
	t := Tokens{Access: token(), Refresh: token(), CSRF: token(), AccessExpiresAt: now + int64(AccessTTL.Seconds()), RefreshExpiresAt: now + int64(RefreshTTL.Seconds())}

	_, e := tx.Exec(ctx, "INSERT INTO sessions(id,family_id,user_id,mode,access_hash,refresh_hash,csrf_hash,access_expires_at,refresh_expires_at,created_at,client_only) VALUES(?,?,?,?,?,?,?,?,?,?,?)", id, family, user, "cookie", Hash(t.Access), Hash(t.Refresh), Hash(t.CSRF), t.AccessExpiresAt, t.RefreshExpiresAt, now, 0)
	return id, t, e
}

func (a *Service) Authenticate(ctx context.Context, access, mode string) (Principal, error) {
	if mode == "bearer" {
		return a.authenticateKey(ctx, access)
	}
	if mode != "cookie" {
		return Principal{}, fmt.Errorf("%w: unsupported authentication mode %q (expected cookie or bearer)", ErrSession, mode)
	}
	if access == "" {
		return Principal{}, fmt.Errorf("%w: missing ss_access session cookie", ErrSession)
	}
	if !ValidToken(access) {
		return Principal{}, fmt.Errorf("%w: ss_access cookie token has invalid format (expected 43-char base64url token)", ErrSession)
	}
	var p Principal
	var disabled int
	var accessExpiresAt int64
	var revokedAt sql.NullInt64
	e := a.Store.QueryRow(ctx, "SELECT u.id,u.username,u.role,u.disabled,u.created_at,s.id,s.family_id,s.mode,s.csrf_hash,s.client_only,s.access_expires_at,s.revoked_at FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.access_hash=?", Hash(access)).Scan(&p.User.ID, &p.User.Username, &p.User.Role, &disabled, &p.User.CreatedAt, &p.SessionID, &p.FamilyID, &p.Mode, &p.CSRFHash, &p.ClientOnly, &accessExpiresAt, &revokedAt)
	if errors.Is(e, sql.ErrNoRows) {
		return Principal{}, fmt.Errorf("%w: cookie session access token not found", ErrSession)
	}
	if e != nil {
		return Principal{}, e
	}
	if p.Mode != mode {
		return Principal{}, fmt.Errorf("%w: session %s mode %q does not match required cookie transport", ErrSession, p.SessionID, p.Mode)
	}
	if revokedAt.Valid {
		return Principal{}, fmt.Errorf("%w: cookie session %s has been revoked", ErrSession, p.SessionID)
	}
	if accessExpiresAt <= a.Now().Unix() {
		return Principal{}, fmt.Errorf("%w: cookie session %s access token has expired", ErrSession, p.SessionID)
	}
	if disabled != 0 {
		return Principal{}, fmt.Errorf("%w: cookie session owner account %q is disabled", ErrSession, p.User.Username)
	}
	return p, nil
}
func (a *Service) Refresh(ctx context.Context, refresh, mode, csrf string) (Tokens, error) {
	if mode != "cookie" {
		return Tokens{}, fmt.Errorf("%w: refresh mode %q is unsupported (only mode=\"cookie\" is allowed)", ErrSession, mode)
	}
	if refresh == "" {
		return Tokens{}, fmt.Errorf("%w: missing ss_refresh cookie for session refresh", ErrSession)
	}
	if !ValidToken(refresh) {
		return Tokens{}, fmt.Errorf("%w: ss_refresh cookie token has invalid format (expected 43-char base64url token)", ErrSession)
	}
	var out Tokens
	replayedFamily := ""
	e := a.Store.Write(ctx, func(tx *store.Tx) error {
		var id, family, user, csrfHash string
		var expires int64
		var revoked sql.NullInt64
		var disabled int
		e := tx.Row(ctx, "SELECT s.id,s.family_id,s.user_id,s.csrf_hash,s.refresh_expires_at,s.revoked_at,u.disabled FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.refresh_hash=? AND s.mode=?", Hash(refresh), mode).Scan(&id, &family, &user, &csrfHash, &expires, &revoked, &disabled)
		if errors.Is(e, sql.ErrNoRows) {
			return fmt.Errorf("%w: refresh token not found for cookie session", ErrSession)
		}
		if e != nil {
			return e
		}
		if mode == "cookie" && !CSRFMatches(csrf, csrfHash) {
			return fmt.Errorf("%w: X-CSRF-Token does not match stored CSRF hash for refresh session %s", ErrForbidden, id)
		}
		if revoked.Valid {
			replayedFamily = family
			_, e = tx.Exec(ctx, "UPDATE sessions SET revoked_at=? WHERE family_id=? AND revoked_at IS NULL", a.Now().Unix(), family)
			return e
		}
		if expires <= a.Now().Unix() {
			return fmt.Errorf("%w: refresh session %s has expired", ErrSession, id)
		}
		if disabled != 0 {
			return fmt.Errorf("%w: refresh session %s rejected because user account is disabled", ErrSession, id)
		}
		next, t, e := a.newSession(ctx, tx, user, family)
		if e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, "UPDATE sessions SET revoked_at=?,successor_id=? WHERE id=?", a.Now().Unix(), next, id); e != nil {
			return e
		}

		out = t
		return nil
	})
	if e != nil {
		return Tokens{}, e
	}
	if replayedFamily != "" {
		return Tokens{}, fmt.Errorf("%w: revoked refresh token was replayed; revoked entire session family %s", ErrSession, replayedFamily)
	}
	return out, nil
}
func (a *Service) Logout(ctx context.Context, p Principal) error {
	if p.Mode != "cookie" || p.ClientOnly {
		return fmt.Errorf("%w: logout requires a browser cookie session (mode=%q, client_only=%v)", ErrForbidden, p.Mode, p.ClientOnly)
	}
	return a.Store.Write(ctx, func(tx *store.Tx) error {
		_, e := tx.Exec(ctx, "UPDATE sessions SET revoked_at=? WHERE family_id=? AND revoked_at IS NULL", a.Now().Unix(), p.FamilyID)
		return e
	})
}
