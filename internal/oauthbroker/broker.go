package oauthbroker

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/native"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Broker struct {
	Repo                           *upstream.Repository
	Factory                        *upstream.Factory
	NativePath, StateDir, TempBase string
	Trace                          func(RouteEvent)
}

func (b *Broker) state() (*privatefs.Dir, error) {
	path := b.StateDir
	if path == "" {
		path = "subshare-broker-state"
	}
	return privatefs.Open(path)
}
func (b *Broker) Ensure(ctx context.Context, id string) error {
	c, e := b.Repo.Get(ctx, id)
	if e != nil {
		return e
	}
	s, e := b.Repo.Secret(ctx, c)
	if e != nil {
		return e
	}
	if len(s.NativeProfile) == 0 {
		return nil
	}
	p, e := ValidateProfile(s.NativeProfile)
	if e != nil {
		return fmt.Errorf("%w: credential %s stored native profile failed validation during Ensure: %v", ErrReauth, id, e)
	}
	if p.Expiry().After(time.Now().Add(2 * time.Minute)) {
		return nil
	}
	_, e = b.Read(ctx, id, false)
	return e
}
func (b *Broker) Read(ctx context.Context, id string, force bool) (upstream.NativeSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	started := time.Now().UnixMilli()
	for {
		c, e := b.Repo.Get(ctx, id)
		if e != nil {
			return upstream.NativeSnapshot{}, e
		}
		if c.Status != "active" {
			return upstream.NativeSnapshot{}, fmt.Errorf("%w: credential %s status is %q (expected active) before broker quota read", ErrReauth, id, c.Status)
		}
		cached, ce := b.Repo.NativeSnapshot(ctx, c)
		if ce == nil && ((!force && cached.ObservedAt > time.Now().Add(-30*time.Second).UnixMilli()) || cached.ObservedAt >= started) {
			return cached, nil
		}
		if ce != nil && !errors.Is(ce, sql.ErrNoRows) {
			return upstream.NativeSnapshot{}, ce
		}
		l, e := b.Repo.AcquireBroker(ctx, c)
		if errors.Is(e, auth.ErrConflict) {
			continue
		}
		if errors.Is(e, upstream.ErrBrokerBusy) {
			select {
			case <-ctx.Done():
				return upstream.NativeSnapshot{}, ctx.Err()
			case <-time.After(50 * time.Millisecond):
				continue
			}
		}
		if e != nil {
			return upstream.NativeSnapshot{}, e
		}
		defer func() {
			cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			b.Repo.ReleaseBroker(cleanup, l)
		}()
		return b.readLeased(ctx, c, l)
	}
}

type boundedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(v []byte) (int, error) {
	if b.Len()+len(v) > b.limit {
		return 0, fmt.Errorf("%w: native broker stdout/stderr capture exceeded %d-byte limit", ErrQuota, b.limit)
	}
	return b.Buffer.Write(v)
}

type receipt struct {
	Version  int64                    `json:"version"`
	Key      string                   `json:"key"`
	Cipher   string                   `json:"cipher"`
	Snapshot *upstream.NativeSnapshot `json:"snapshot,omitempty"`
}

func (b *Broker) readLeased(ctx context.Context, c upstream.Credential, l upstream.BrokerLease) (upstream.NativeSnapshot, error) {
	state, e := b.state()
	if e != nil {
		return upstream.NativeSnapshot{}, e
	}
	defer state.Close()
	name := c.ID + ".json"
	if raw, e := state.Read(name, 128<<10); e == nil {
		var r receipt
		if err := json.Unmarshal(raw, &r); err != nil {
			return upstream.NativeSnapshot{}, fmt.Errorf("%w: broker recovery receipt %q for credential %s is invalid JSON: %v", ErrProfile, filepath.Join(state.Path, name), c.ID, err)
		}
		if r.Version == c.Version {
			secret, e := b.Repo.Keys.Open(c.ID, r.Key, c.Version+1, r.Cipher)
			if e != nil {
				return upstream.NativeSnapshot{}, e
			}
			if _, e = ValidateProfile(secret.NativeProfile); e != nil {
				return upstream.NativeSnapshot{}, e
			}
			c, e = b.Repo.FinishBroker(ctx, l, c, &secret, r.Snapshot, false)
			if e != nil {
				return upstream.NativeSnapshot{}, e
			}
			l.Version = c.Version
			if e = state.Root.Remove(name); e != nil {
				return upstream.NativeSnapshot{}, e
			}
			if r.Snapshot != nil {
				r.Snapshot.CredentialVersion = c.Version
				return *r.Snapshot, nil
			}
		} else if r.Version < c.Version {
			if e = state.Root.Remove(name); e != nil {
				return upstream.NativeSnapshot{}, e
			}
		} else {
			return upstream.NativeSnapshot{}, fmt.Errorf("%w: broker recovery receipt %q version %d is newer than credential %s v%d", ErrProfile, filepath.Join(state.Path, name), r.Version, c.ID, c.Version)
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return upstream.NativeSnapshot{}, e
	}
	c, e = b.recoverWork(ctx, state, c, l)
	if e != nil {
		return upstream.NativeSnapshot{}, e
	}
	l.Version = c.Version

	s, e := b.Repo.Secret(ctx, c)
	if e != nil {
		return upstream.NativeSnapshot{}, e
	}
	before, e := ValidateProfile(s.NativeProfile)
	if e != nil {
		return upstream.NativeSnapshot{}, fmt.Errorf("%w: credential %s native profile invalid prior to agy usage execution: %v", ErrReauth, c.ID, e)
	}
	jobName := "job-" + c.ID
	if e = state.Root.Mkdir(jobName, 0700); e != nil {
		return upstream.NativeSnapshot{}, e
	}
	retainWork := false
	defer func() {
		if !retainWork {
			state.Root.RemoveAll(jobName)
		}
	}()
	h, e := native.New(native.Options{Base: filepath.Join(state.Path, jobName), Profile: s.NativeProfile})
	if e != nil {
		return upstream.NativeSnapshot{}, e
	}
	defer h.Root.Close()
	path, e := native.Resolve(b.NativePath)
	if e != nil {
		return upstream.NativeSnapshot{}, e
	}
	version, e := native.DetectVersion(ctx, path, h)
	if e != nil {
		return upstream.NativeSnapshot{}, e
	}
	f := b.Factory
	if f == nil {
		f = upstream.NewFactory()
		defer f.Close()
	}
	p, ca, e := nativeProxy(h.Path, f, c, s, b.Trace)
	if e != nil {
		return upstream.NativeSnapshot{}, e
	}
	defer p.Close()
	network, e := native.New(native.Options{Base: h.Path, Profile: s.NativeProfile, Proxy: p.URL(), CA: ca})
	if e != nil {
		return upstream.NativeSnapshot{}, e
	}
	defer network.Root.Close()
	if e = writeWork(state, c.ID, c.Version, network.Path); e != nil {
		return upstream.NativeSnapshot{}, e
	}
	commandCtx, stop := context.WithTimeout(ctx, 45*time.Second)
	defer stop()
	cmd := exec.Command(path, "usage", "--json")
	cmd.Env = network.Env
	cmd.Dir = filepath.Join(network.Path, "workspace")
	input, e := os.Open(os.DevNull)
	if e != nil {
		return upstream.NativeSnapshot{}, e
	}
	defer input.Close()
	out := &boundedBuffer{limit: 1 << 20}
	errout := &boundedBuffer{limit: 64 << 10}
	retainWork = true
	startedAt := time.Now().UnixMilli()
	code, runErr := native.Run(commandCtx, cmd, input, out, errout)
	finishedAt := time.Now().UnixMilli()
	defer clear(out.Bytes())
	defer clear(errout.Bytes())
	raw, profileErr := network.ReadProfile()
	if profileErr != nil {
		return upstream.NativeSnapshot{}, fmt.Errorf("%w: failed reading post-run native profile in %q for credential %s: %v", ErrProfile, network.Path, c.ID, profileErr)
	}
	defer clear(raw)
	after, profileErr := ValidateProfile(raw)
	if profileErr != nil {
		return upstream.NativeSnapshot{}, profileErr
	}
	data, quotaErr := quotaData(out.Bytes())
	var snapshot *upstream.NativeSnapshot
	if quotaErr == nil && runErr == nil && code == 0 {
		observedAt := startedAt
		if finishedAt > startedAt {
			observedAt = startedAt + (finishedAt-startedAt)/2
		}
		snapshot = &upstream.NativeSnapshot{ObservedAt: observedAt, NativeVersion: version, Data: data}
	}
	changed := after.Token.Access != before.Token.Access || after.Token.Refresh != before.Token.Refresh || after.Token.Expiry != before.Token.Expiry
	if !changed {
		retainWork = false
	}
	var updated *upstream.Secret
	if changed {
		s.AccessToken = after.Token.Access
		s.RefreshToken = after.Token.Refresh
		s.NativeProfile = append([]byte(nil), raw...)
		updated = &s
		key, cipher, e := b.Repo.Keys.Seal(c.ID, c.Version+1, s)
		if e != nil {
			return upstream.NativeSnapshot{}, e
		}
		encoded, e := json.Marshal(receipt{Version: c.Version, Key: key, Cipher: cipher, Snapshot: snapshot})
		if e != nil {
			return upstream.NativeSnapshot{}, e
		}
		if e = state.Write(name, encoded); e != nil {
			return upstream.NativeSnapshot{}, e
		}
		retainWork = false
	}
	reauth := !changed && (strings.Contains(errout.String(), "invalid_grant") || strings.Contains(errout.String(), "not signed in") || strings.Contains(errout.String(), "not authenticated"))
	persist, finish := context.WithTimeout(context.Background(), 10*time.Second)
	defer finish()
	next, e := b.Repo.FinishBroker(persist, l, c, updated, snapshot, reauth)
	if e != nil {
		return upstream.NativeSnapshot{}, e
	}
	l.Version = next.Version
	if snapshot != nil {
		snapshot.CredentialVersion = next.Version
	}
	if changed {
		if e = state.Root.Remove(name); e != nil {
			return upstream.NativeSnapshot{}, e
		}
	}
	if reauth {
		return upstream.NativeSnapshot{}, fmt.Errorf("%w: native agy CLI reported authentication rejection for credential %s; credential marked reauth", ErrReauth, c.ID)
	}
	if runErr != nil || code != 0 || quotaErr != nil {
		b.Repo.BrokerBackoff(persist, l)
		shape, _ := json.Marshal(quota.Shape(out.Bytes()))
		return upstream.NativeSnapshot{}, quotaFailure{cause: fmt.Errorf("%w: agy usage --json failed for credential %s (exit=%d, run_err=%v, parse_err=%v)", ErrQuota, c.ID, code, runErr, quotaErr), shape: shape}
	}
	return *snapshot, nil
}

type quotaFailure struct {
	cause error
	shape []byte
}

func (e quotaFailure) Error() string          { return e.cause.Error() }
func (e quotaFailure) Unwrap() error          { return e.cause }
func (e quotaFailure) QuotaStructure() []byte { return e.shape }
