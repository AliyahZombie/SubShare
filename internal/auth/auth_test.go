package auth_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/testutil"
)

const password = "Test-only long password 83!"

func authSuite(t *testing.T, dialect string) {
	ctx := context.Background()
	s := testutil.Open(t, dialect)
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.Configure(ctx, "CNY"); e != nil {
		t.Fatal(e)
	}
	a := auth.New(s)
	root, e := a.Bootstrap(ctx, " Root ", password)
	if e != nil || root.Username != "root" || root.Role != "root" {
		t.Fatal(root, e)
	}
	if _, e = a.Bootstrap(ctx, "second", password); !errors.Is(e, auth.ErrConflict) {
		t.Fatal("repeated bootstrap", e)
	}
	user, e := a.Register(ctx, " ALICE ", password)
	if e != nil || user.Username != "alice" || user.Role != "user" {
		t.Fatal(user, e)
	}
	if _, e = a.Register(ctx, "Alice", password); !errors.Is(e, auth.ErrConflict) {
		t.Fatal("normalization uniqueness", e)
	}
	var balance int64
	s.QueryRow(ctx, "SELECT balance_nanos FROM wallets WHERE user_id=?", user.ID).Scan(&balance)
	if balance != 0 {
		t.Fatal("nonzero initial wallet")
	}
	_, tok, e := a.Login(ctx, "ALICE", password, "cookie", "local")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.Authenticate(ctx, tok.Access, "bearer"); !errors.Is(e, auth.ErrSession) {
		t.Fatal("cross-mode token", e)
	}
	p, e := a.Authenticate(ctx, tok.Access, "cookie")
	if e != nil || p.User.ID != user.ID {
		t.Fatal(e)
	}
	var hash string
	s.QueryRow(ctx, "SELECT access_hash FROM sessions WHERE id=?", p.SessionID).Scan(&hash)
	if hash == tok.Access || hash != auth.Hash(tok.Access) {
		t.Fatal("token stored plaintext")
	}
	next, e := a.Refresh(ctx, tok.Refresh, "cookie", tok.CSRF)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.Authenticate(ctx, tok.Access, "cookie"); !errors.Is(e, auth.ErrSession) {
		t.Fatal("old access survives rotation", e)
	}
	if _, e = a.Refresh(ctx, tok.Refresh, "cookie", tok.CSRF); !errors.Is(e, auth.ErrSession) {
		t.Fatal("replay accepted", e)
	}
	if _, e = a.Authenticate(ctx, next.Access, "cookie"); !errors.Is(e, auth.ErrSession) {
		t.Fatal("replay did not revoke family", e)
	}
	_, tok, e = a.Login(ctx, "alice", password, "cookie", "local")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.Refresh(ctx, tok.Refresh, "cookie", "wrong"); !errors.Is(e, auth.ErrForbidden) {
		t.Fatal("missing csrf", e)
	}
	next, e = a.Refresh(ctx, tok.Refresh, "cookie", tok.CSRF)
	if e != nil {
		t.Fatal(e)
	}
	p, e = a.Authenticate(ctx, next.Access, "cookie")
	if e != nil {
		t.Fatal(e)
	}
	if e = a.Logout(ctx, p); e != nil {
		t.Fatal(e)
	}
	if _, e = a.Authenticate(ctx, next.Access, "cookie"); !errors.Is(e, auth.ErrSession) {
		t.Fatal("logout failed", e)
	}
	if _, e = a.Refresh(ctx, next.Refresh, "cookie", next.CSRF); !errors.Is(e, auth.ErrSession) {
		t.Fatal("refresh after logout", e)
	}
	// Access expiry does not extend the refresh deadline.
	_, tok, e = a.Login(ctx, "alice", password, "cookie", "local")
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	a.Now = func() time.Time { return now.Add(auth.AccessTTL + time.Second) }
	if _, e = a.Authenticate(ctx, tok.Access, "cookie"); !errors.Is(e, auth.ErrSession) {
		t.Fatal("expired access accepted", e)
	}
	a.Now = func() time.Time { return now.Add(auth.RefreshTTL + time.Second) }
	if _, e = a.Refresh(ctx, tok.Refresh, "cookie", tok.CSRF); !errors.Is(e, auth.ErrSession) {
		t.Fatal("expired refresh accepted", e)
	}
	a.Now = time.Now
	// Unknown/invalid usernames never map to a valid fallback account.
	if _, _, e = a.Login(ctx, "!!!", password, "cookie", "local"); !errors.Is(e, auth.ErrCredentials) {
		t.Fatal(e)
	}
}
func TestBootstrapRegisterLoginSession(t *testing.T)         { authSuite(t, "sqlite") }
func TestPostgresBootstrapRegisterLoginSession(t *testing.T) { authSuite(t, "postgres") }

func TestLoginRateLimit(t *testing.T) {
	ctx := context.Background()
	s := testutil.Open(t, "sqlite")
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	a := auth.New(s)
	for i := 0; i < 10; i++ {
		if _, _, e := a.Login(ctx, "nobody", password, "cookie", "test"); !errors.Is(e, auth.ErrCredentials) {
			t.Fatal(i, e)
		}
	}
	if _, _, e := a.Login(ctx, "nobody", password, "cookie", "test"); !errors.Is(e, auth.ErrRateLimited) {
		t.Fatal(e)
	}
	a.Now = func() time.Time { return time.Now().Add(301 * time.Second) }
	if _, _, e := a.Login(ctx, "nobody", password, "cookie", "test"); !errors.Is(e, auth.ErrCredentials) {
		t.Fatal("window not reset", e)
	}
}
func TestConcurrentRefreshReuse(t *testing.T) {
	ctx := context.Background()
	s := testutil.Open(t, "sqlite")
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	a := auth.New(s)
	if _, e := a.Bootstrap(ctx, "root", password); e != nil {
		t.Fatal(e)
	}
	_, tok, e := a.Login(ctx, "root", password, "cookie", "local")
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	outputs := make(chan auth.Tokens, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, e := a.Refresh(ctx, tok.Refresh, "cookie", tok.CSRF)
			outputs <- out
			errs <- e
		}()
	}
	wg.Wait()
	close(outputs)
	close(errs)
	success, failed := 0, 0
	for e := range errs {
		if e == nil {
			success++
		} else if errors.Is(e, auth.ErrSession) {
			failed++
		} else {
			t.Fatal(e)
		}
	}
	if success != 1 || failed != 1 {
		t.Fatal(success, failed)
	}
	for out := range outputs {
		if out.Access != "" {
			if _, e = a.Authenticate(ctx, out.Access, "cookie"); !errors.Is(e, auth.ErrSession) {
				t.Fatal("replay family still active", e)
			}
		}
	}
}
