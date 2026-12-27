package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/testutil"
)

func TestAPIKeys(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) {
			ctx := context.Background()
			s := testutil.Attempt(t, d)
			a := auth.New(s)
			k, secret, e := a.CreateAPIKey(ctx, "root", "root", " CLI ")
			if e != nil {
				t.Fatal(e)
			}
			if k.Scope != "client_only" || k.Label != "CLI" {
				t.Fatal(k)
			}
			var hash string
			var sessions int
			if e = s.QueryRow(ctx, "SELECT key_hash FROM api_keys WHERE id=?", k.ID).Scan(&hash); e != nil || hash != auth.Hash(secret) || hash == secret {
				t.Fatal("hash", e)
			}
			if e = s.QueryRow(ctx, "SELECT count(*) FROM sessions").Scan(&sessions); e != nil || sessions != 0 {
				t.Fatal("session anchor", e)
			}
			a.Now = func() time.Time { return time.Now().AddDate(10, 0, 0) }
			p, e := a.Authenticate(ctx, secret, "bearer")
			if e != nil || p.APIKeyID != k.ID || !p.ClientOnly || p.SessionID != "" {
				t.Fatal(p, e)
			}
			if _, e = a.Authenticate(ctx, secret, "cookie"); !errors.Is(e, auth.ErrSession) {
				t.Fatal(e)
			}
			_, other, e := a.CreateAPIKey(ctx, "root", "root", "other")
			if e != nil {
				t.Fatal(e)
			}
			if e = a.RevokeAPIKey(ctx, "root", "root", k.ID); e != nil {
				t.Fatal(e)
			}
			if _, e = a.Authenticate(ctx, secret, "bearer"); !errors.Is(e, auth.ErrSession) {
				t.Fatal(e)
			}
			if _, e = a.Authenticate(ctx, other, "bearer"); e != nil {
				t.Fatal(e)
			}
			if _, e = s.DB.Exec("UPDATE users SET disabled=1 WHERE id='root'"); e != nil {
				t.Fatal(e)
			}
			if _, e = a.Authenticate(ctx, other, "bearer"); !errors.Is(e, auth.ErrSession) {
				t.Fatal(e)
			}
			if _, _, e = a.Login(ctx, "root", password, "bearer", "ip"); !errors.Is(e, auth.ErrInput) {
				t.Fatal("password bearer", e)
			}
		})
	}
}
