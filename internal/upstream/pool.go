package upstream

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/AliyahZombie/SubShare/internal/modelname"
)

var ErrPool = errors.New("no_available_credential")
var ErrAttempt = errors.New("invalid_attempt")

const (
	affinityTTL       = 10 * time.Minute
	affinityMaxCached = 1024
)

type affinityEntry struct {
	credentialID string
	expiresAt    time.Time
}

// Pool tracks per-credential in-flight concurrency slots in memory.
type Pool struct {
	Repo *Repository
	Now  func() time.Time

	mu       sync.Mutex
	inflight map[string]int
	affinity map[string]affinityEntry
}

func NewPool(r *Repository) *Pool {
	return &Pool{
		Repo:     r,
		Now:      time.Now,
		inflight: map[string]int{},
		affinity: map[string]affinityEntry{},
	}
}

func (p *Pool) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// RecordAffinity associates a caller key (e.g. user/API key) with the
// credential ID just used for inference for a short TTL so follow-up telemetry
// routes stay pinned to the same credential.
func (p *Pool) RecordAffinity(key, credentialID string) {
	if key == "" || credentialID == "" {
		return
	}
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.affinity == nil {
		p.affinity = map[string]affinityEntry{}
	}
	if len(p.affinity) >= affinityMaxCached {
		for k, entry := range p.affinity {
			if !now.Before(entry.expiresAt) {
				delete(p.affinity, k)
			}
		}
	}
	p.affinity[key] = affinityEntry{
		credentialID: credentialID,
		expiresAt:    now.Add(affinityTTL),
	}
}

// PreferredCredential returns the non-expired preferred credential ID for key,
// or "" if none is recorded or the entry has expired.
func (p *Pool) PreferredCredential(key string) string {
	if key == "" {
		return ""
	}
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.affinity[key]
	if !ok {
		return ""
	}
	if !now.Before(entry.expiresAt) {
		delete(p.affinity, key)
		return ""
	}
	return entry.credentialID
}

func (p *Pool) Inflight(credentialID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inflight[credentialID]
}

// Acquire picks the highest-priority eligible credential with an available
// in-memory concurrency slot and returns a release callback.
func (p *Pool) Acquire(ctx context.Context, providerID, model string) (Credential, func(), error) {
	return p.AcquirePreferred(ctx, providerID, model, "")
}

// AcquirePreferred prefers preferredID when it is eligible and has an available
// concurrency slot, falling back to normal highest-priority / least-loaded
// pool selection otherwise.
func (p *Pool) AcquirePreferred(ctx context.Context, providerID, model, preferredID string) (Credential, func(), error) {
	now := p.now().Unix()
	rows, e := p.Repo.Store.Query(ctx, "SELECT "+credentialCols+" FROM upstream_credentials WHERE provider=? AND status='active' AND quota_state<>'exhausted' AND backoff_until<=? ORDER BY priority DESC,id", providerID, now)
	if e != nil {
		return Credential{}, nil, e
	}
	var candidates []Credential
	for rows.Next() {
		c, err := scanCredential(rows)
		if err != nil {
			rows.Close()
			return Credential{}, nil, err
		}
		candidates = append(candidates, c)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return Credential{}, nil, e
	}
	if len(candidates) == 0 {
		return Credential{}, nil, fmt.Errorf("%w: no active, non-backoff, non-exhausted %q credentials are configured in the pool", ErrPool, providerID)
	}
	var matcher modelname.Matcher
	if model != "" {
		matcher, e = p.Repo.modelMatcher(ctx)
		if e != nil {
			return Credential{}, nil, e
		}
	}
	p.mu.Lock()
	if p.inflight == nil {
		p.inflight = map[string]int{}
	}
	var selected Credential
	bestLoad := -1
	modelMatches := 0
	for _, c := range candidates {
		if model != "" && !matcher.Allows(c.Models, model) {
			continue
		}
		modelMatches++
		load := p.inflight[c.ID]
		if load >= c.MaxConcurrency {
			continue
		}
		if preferredID != "" && c.ID == preferredID {
			selected = c
			break
		}
		if selected.ID == "" || c.Priority > selected.Priority || (c.Priority == selected.Priority && load < bestLoad) {
			selected = c
			bestLoad = load
		}
	}
	if selected.ID == "" {
		p.mu.Unlock()
		if model != "" && modelMatches == 0 {
			return Credential{}, nil, fmt.Errorf("%w: none of the %d active %q credentials whitelist model %q", ErrPool, len(candidates), providerID, model)
		}
		return Credential{}, nil, fmt.Errorf("%w: all %d matching %q credentials (model=%q) are saturated at max_concurrency", ErrPool, modelMatches, providerID, model)
	}
	p.inflight[selected.ID]++
	p.mu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			p.mu.Lock()
			if p.inflight[selected.ID] > 0 {
				p.inflight[selected.ID]--
			}
			p.mu.Unlock()
		})
	}
	return selected, release, nil
}

// SelectPreferred picks an active, healthy credential for providerID without
// consuming an inference concurrency slot (used by unauthenticated telemetry
// routes such as play.googleapis.com/log). It prefers preferredID when active
// and healthy, even if its inference slots are busy, preserving egress and
// device-profile affinity without starving or failing on active streams.
func (p *Pool) SelectPreferred(ctx context.Context, providerID, preferredID string) (Credential, error) {
	now := p.now().Unix()
	rows, e := p.Repo.Store.Query(ctx, "SELECT "+credentialCols+" FROM upstream_credentials WHERE provider=? AND status='active' AND quota_state<>'exhausted' AND backoff_until<=? ORDER BY priority DESC,id", providerID, now)
	if e != nil {
		return Credential{}, e
	}
	var candidates []Credential
	for rows.Next() {
		c, err := scanCredential(rows)
		if err != nil {
			rows.Close()
			return Credential{}, err
		}
		candidates = append(candidates, c)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return Credential{}, e
	}
	if len(candidates) == 0 {
		return Credential{}, fmt.Errorf("%w: no active, non-backoff, non-exhausted %q credentials are available for preferred selection", ErrPool, providerID)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var selected Credential
	bestLoad := -1
	for _, c := range candidates {
		if preferredID != "" && c.ID == preferredID {
			return c, nil
		}
		load := p.inflight[c.ID]
		if selected.ID == "" || c.Priority > selected.Priority || (c.Priority == selected.Priority && load < bestLoad) {
			selected = c
			bestLoad = load
		}
	}
	return selected, nil
}

// AcquiredCredential holds an active pool credential and its idempotent slot release callback.
type AcquiredCredential struct {
	Credential Credential
	Release    func()
}

// AcquireAll acquires one concurrency slot on every eligible, non-saturated
// active credential for providerID (ordered by priority DESC, id). Saturated
// credentials are skipped as long as at least one credential can be acquired.
func (p *Pool) AcquireAll(ctx context.Context, providerID string) ([]AcquiredCredential, error) {
	now := p.now().Unix()
	rows, e := p.Repo.Store.Query(ctx, "SELECT "+credentialCols+" FROM upstream_credentials WHERE provider=? AND status='active' AND quota_state<>'exhausted' AND backoff_until<=? ORDER BY priority DESC,id", providerID, now)
	if e != nil {
		return nil, e
	}
	var candidates []Credential
	for rows.Next() {
		c, err := scanCredential(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		candidates = append(candidates, c)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("%w: no active, non-backoff, non-exhausted %q credentials are available for catalog fan-out", ErrPool, providerID)
	}
	p.mu.Lock()
	if p.inflight == nil {
		p.inflight = map[string]int{}
	}
	acquired := make([]AcquiredCredential, 0, len(candidates))
	for _, c := range candidates {
		if p.inflight[c.ID] >= c.MaxConcurrency {
			continue
		}
		p.inflight[c.ID]++
		credID := c.ID
		var once sync.Once
		release := func() {
			once.Do(func() {
				p.mu.Lock()
				if p.inflight[credID] > 0 {
					p.inflight[credID]--
				}
				p.mu.Unlock()
			})
		}
		acquired = append(acquired, AcquiredCredential{Credential: c, Release: release})
	}
	p.mu.Unlock()
	if len(acquired) == 0 {
		return nil, fmt.Errorf("%w: all %d active %q credentials are saturated at max_concurrency for catalog fan-out", ErrPool, len(candidates), providerID)
	}
	return acquired, nil
}
