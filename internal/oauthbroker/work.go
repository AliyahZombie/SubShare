package oauthbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/AliyahZombie/SubShare/internal/native"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
	"github.com/AliyahZombie/SubShare/internal/upstream"
)

// A durable private work directory preserves native file rotation if the broker
// dies before it can seal the encrypted CAS receipt. Only the current fenced
// lease may recover it. Metadata contains no credential values.
type workRecord struct {
	Version int64  `json:"version"`
	Home    string `json:"home"`
}

func (b *Broker) recoverWork(ctx context.Context, state *privatefs.Dir, c upstream.Credential, l upstream.BrokerLease) (upstream.Credential, error) {
	name := "job-" + c.ID
	d, e := privatefs.OpenWithin(state.Root, name)
	if e != nil {
		if _, se := state.Root.Lstat(name); errors.Is(se, os.ErrNotExist) {
			return c, nil
		}
		return c, e
	}
	defer d.Close()
	raw, e := d.Read("work.json", 4096)
	if errors.Is(e, os.ErrNotExist) {
		return c, state.Root.RemoveAll(name)
	}
	if e != nil {
		return c, e
	}
	var record workRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return c, fmt.Errorf("%w: broker work recovery file %q for credential %s is invalid JSON: %v", ErrProfile, filepath.Join(d.Path, "work.json"), c.ID, err)
	}
	if record.Version != c.Version {
		if record.Version > c.Version {
			return c, fmt.Errorf("%w: broker work recovery file %q version %d exceeds credential %s v%d", ErrProfile, filepath.Join(d.Path, "work.json"), record.Version, c.ID, c.Version)
		}
		return c, state.Root.RemoveAll(name)
	}
	home, e := privatefs.OpenWithin(d.Root, record.Home)
	if e != nil {
		return c, e
	}
	defer home.Close()
	h := &native.Home{Root: home.Root}
	profileRaw, e := h.ReadProfile()
	if e != nil {
		return c, e
	}
	defer clear(profileRaw)
	profile, e := ValidateProfile(profileRaw)
	if e != nil {
		return c, e
	}
	original, e := b.Repo.Secret(ctx, c)
	if e != nil {
		return c, e
	}
	old, e := ValidateProfile(original.NativeProfile)
	if e != nil {
		return c, e
	}
	changed := profile.Token.Access != old.Token.Access || profile.Token.Refresh != old.Token.Refresh || profile.Token.Expiry != old.Token.Expiry
	if changed {
		original.AccessToken = profile.Token.Access
		original.RefreshToken = profile.Token.Refresh
		original.NativeProfile = bytes.Clone(profileRaw)
		key, cipher, e := b.Repo.Keys.Seal(c.ID, c.Version+1, original)
		if e != nil {
			return c, e
		}
		encoded, _ := json.Marshal(receipt{Version: c.Version, Key: key, Cipher: cipher})
		if e = state.Write(c.ID+".json", encoded); e != nil {
			return c, e
		}
		next, e := b.Repo.FinishBroker(ctx, l, c, &original, nil, false)
		if e != nil {
			return c, e
		}
		c = next
		if e = state.Root.Remove(c.ID + ".json"); e != nil {
			return c, e
		}
	}
	return c, state.Root.RemoveAll(name)
}
func writeWork(state *privatefs.Dir, credential string, version int64, home string) error {
	d, e := privatefs.OpenWithin(state.Root, "job-"+credential)
	if e != nil {
		return e
	}
	defer d.Close()
	relative, e := filepath.Rel(filepath.Join(state.Path, "job-"+credential), home)
	if e != nil {
		return e
	}
	raw, _ := json.Marshal(workRecord{Version: version, Home: relative})
	return d.Write("work.json", raw)
}
