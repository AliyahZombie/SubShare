package auth_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/testutil"
)

func management(t *testing.T, dialect string) {
	ctx := context.Background()
	s := testutil.Open(t, dialect)
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	a := auth.New(s)
	root, e := a.Bootstrap(ctx, "root", password)
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct {
		role     string
		disabled bool
	}{{"user", false}, {"root", true}} {
		if _, e = a.SetUser(ctx, root.ID, root.ID, c.role, c.disabled); !errors.Is(e, auth.ErrLastRoot) {
			t.Fatal("last root protection", e)
		}
	}
	u, e := a.Register(ctx, "alice", password)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.SetUser(ctx, u.ID, root.ID, "user", false); !errors.Is(e, auth.ErrForbidden) {
		t.Fatal(e)
	}
	_, tok, e := a.Login(ctx, "alice", password, "cookie", "local")
	if e != nil {
		t.Fatal(e)
	}
	if e = a.RevokeUserSessions(ctx, root.ID, u.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = a.Authenticate(ctx, tok.Access, "cookie"); !errors.Is(e, auth.ErrSession) {
		t.Fatal("root revoke", e)
	}
	_, tok, e = a.Login(ctx, "alice", password, "cookie", "local")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.SetUser(ctx, root.ID, u.ID, "user", true); e != nil {
		t.Fatal(e)
	}
	if _, e = a.Authenticate(ctx, tok.Access, "cookie"); !errors.Is(e, auth.ErrSession) {
		t.Fatal("disabled access", e)
	}
	if _, e = a.Refresh(ctx, tok.Refresh, "cookie", tok.CSRF); !errors.Is(e, auth.ErrSession) {
		t.Fatal("disabled refresh", e)
	}
	if _, _, e = a.Login(ctx, "alice", password, "cookie", "local"); !errors.Is(e, auth.ErrCredentials) {
		t.Fatal("disabled login", e)
	}
	if _, e = a.SetUser(ctx, root.ID, u.ID, "root", false); e != nil {
		t.Fatal(e)
	}
	// Two active roots concurrently disable each other: at least one must remain.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, pair := range [][2]string{{root.ID, u.ID}, {u.ID, root.ID}} {
		wg.Add(1)
		go func(pair [2]string) {
			defer wg.Done()
			_, e := a.SetUser(ctx, pair[0], pair[1], "root", true)
			errs <- e
		}(pair)
	}
	wg.Wait()
	close(errs)
	success := 0
	for e := range errs {
		if e == nil {
			success++
		} else if !errors.Is(e, auth.ErrForbidden) && !errors.Is(e, auth.ErrLastRoot) {
			t.Fatal(e)
		}
	}
	var count int
	s.QueryRow(ctx, "SELECT count(*) FROM users WHERE role='root' AND disabled=0").Scan(&count)
	if count != 1 || success != 1 {
		t.Fatal("concurrent roots", count, success)
	}
}
func TestRBACLastRootRevoke(t *testing.T)         { management(t, "sqlite") }
func TestPostgresRBACLastRootRevoke(t *testing.T) { management(t, "postgres") }
