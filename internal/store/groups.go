package store

import (
	"context"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/money"
)

// BillingGroup is the snapshot boundary for later NOT NULL credential group FKs.
// No credentials or user-to-upstream bindings are created in batch 1.
type BillingGroup struct {
	ID, Name, Multiplier string
	Version              int64
}

func (s *Store) BillingGroup(ctx context.Context, id string) (BillingGroup, error) {
	var g BillingGroup
	e := s.QueryRow(ctx, "SELECT id,name,multiplier,version FROM billing_groups WHERE id=?", id).Scan(&g.ID, &g.Name, &g.Multiplier, &g.Version)
	if e != nil {
		return g, fmt.Errorf("store.BillingGroup: query billing group %q failed: %w", id, e)
	}
	if _, e = money.Positive(g.Multiplier); e != nil {
		return g, fmt.Errorf("store.BillingGroup: billing group %q has invalid multiplier %q: %w", id, g.Multiplier, e)
	}
	return g, nil
}
