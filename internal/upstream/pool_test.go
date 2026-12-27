package upstream

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func checkPool(t *testing.T, d string, limit int) {
	r, root := fixture(t, d)
	ctx := context.Background()
	in := input()
	in.MaxConcurrency = limit
	c, e := r.Save(ctx, root, "", in)
	if e != nil {
		t.Fatal(e)
	}
	p := NewPool(r)
	var wins atomic.Int64
	var wg sync.WaitGroup
	var mu sync.Mutex
	var releases []func()
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, rel, e := p.Acquire(ctx, "agy", "stub-model")
			if e == nil {
				if got.ID != c.ID {
					t.Error("unexpected credential", got.ID)
				}
				wins.Add(1)
				mu.Lock()
				releases = append(releases, rel)
				mu.Unlock()
			} else if !errors.Is(e, ErrPool) {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != int64(limit) {
		t.Fatalf("over/under allocation: got=%d want=%d", wins.Load(), limit)
	}
	if p.Inflight(c.ID) != limit {
		t.Fatalf("inflight mismatch: got=%d want=%d", p.Inflight(c.ID), limit)
	}
	// Release one slot and verify next acquisition succeeds.
	releases[0]()
	got, rel, e := p.Acquire(ctx, "agy", "stub-model")
	if e != nil || got.ID != c.ID {
		t.Fatal("slot not released", e)
	}
	rel()
	for _, fn := range releases[1:] {
		fn()
	}
	if p.Inflight(c.ID) != 0 {
		t.Fatalf("inflight leak: %d", p.Inflight(c.ID))
	}
	// Disabled credential is not selected.
	in.Credential = c
	in.Status = "disabled"
	if _, e = r.Save(ctx, root, c.ID, in); e != nil {
		t.Fatal(e)
	}
	if _, _, e = p.Acquire(ctx, "agy", "stub-model"); !errors.Is(e, ErrPool) {
		t.Fatal("disabled selected", e)
	}
}

func TestPoolRequestSlots(t *testing.T) { checkPool(t, "sqlite", 3) }
func TestPostgresPool(t *testing.T)     { checkPool(t, "postgres", 3) }

func TestSingleSlotConcurrency(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) { checkPool(t, d, 1) })
	}
}

func TestCredentialRotationDoesNotSplitConcurrency(t *testing.T) {
	repo, root := fixture(t, "sqlite")
	ctx := context.Background()
	in := input()
	in.MaxConcurrency = 1
	c, e := repo.Save(ctx, root, "", in)
	if e != nil {
		t.Fatal(e)
	}
	pool := NewPool(repo)
	_, rel, e := pool.Acquire(ctx, "agy", "stub-model")
	if e != nil {
		t.Fatal(e)
	}
	defer rel()
	in.Credential = c
	if _, e = repo.Save(ctx, root, c.ID, in); e != nil {
		t.Fatal(e)
	}
	if _, _, e = pool.Acquire(ctx, "agy", "stub-model"); !errors.Is(e, ErrPool) {
		t.Fatal("credential versions split one slot", e)
	}
}
