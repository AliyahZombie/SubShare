package auth_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/testutil"
)

func TestAdminCreationRechecksActorAndUniqueness(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			s := testutil.Open(t, dialect)
			if err := s.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			a := auth.New(s)
			root, err := a.Bootstrap(ctx, "root", password)
			if err != nil {
				t.Fatal(err)
			}
			user, err := a.CreateUser(ctx, root.ID, "alice", password)
			if err != nil {
				t.Fatal(err)
			}
			for _, actor := range []string{"", user.ID, "missing"} {
				if _, err := a.CreateUser(ctx, actor, "forbidden", password); !errors.Is(err, auth.ErrForbidden) {
					t.Fatal("invalid actor allowed", err)
				}
			}
			var wg sync.WaitGroup
			results := make(chan error, 2)
			for _, name := range []string{"same.user", " SAME.USER "} {
				wg.Add(1)
				go func(name string) {
					defer wg.Done()
					_, err := a.CreateUser(ctx, root.ID, name, password)
					results <- err
				}(name)
			}
			wg.Wait()
			close(results)
			successes, conflicts := 0, 0
			for err := range results {
				switch {
				case err == nil:
					successes++
				case errors.Is(err, auth.ErrConflict):
					conflicts++
				default:
					t.Fatal(err)
				}
			}
			if successes != 1 || conflicts != 1 {
				t.Fatal("concurrent uniqueness", successes, conflicts)
			}
			if _, err := a.SetUser(ctx, root.ID, user.ID, "root", false); err != nil {
				t.Fatal(err)
			}
			if _, _, err := a.CreateAPIKey(ctx, root.ID, user.ID, "CLI"); err != nil {
				t.Fatal(err)
			}
			if _, err := a.SetUser(ctx, user.ID, root.ID, "root", true); err != nil {
				t.Fatal(err)
			}
			if _, err := a.CreateUser(ctx, root.ID, "forbidden", password); !errors.Is(err, auth.ErrForbidden) {
				t.Fatal("disabled root created user", err)
			}
			if _, _, err := a.CreateAPIKey(ctx, root.ID, root.ID, "CLI"); !errors.Is(err, auth.ErrNotFound) {
				t.Fatal("disabled root issued key", err)
			}
			if _, _, err := a.CreateAPIKey(ctx, root.ID, user.ID, "CLI"); !errors.Is(err, auth.ErrForbidden) {
				t.Fatal("disabled issuer allowed", err)
			}
		})
	}
}
