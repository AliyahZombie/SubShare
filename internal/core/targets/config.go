package targets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/privatefs"
)

// ClientConfig is the selected application's view of the shared paths.
type ClientConfig struct {
	AppID   string `json:"app_id"`
	CLIPath string `json:"cli_path"`
	AppPath string `json:"app_path"`
}

const (
	configFile  = "targets.json"
	configLimit = 65536
)

// Keys are <registered id>_<kind>_path. Read-modify-write keeps entries for
// other applications, including ones absent from this build.
type paths map[string]string

func (t *Target) key(kind string) string {
	return t.adapter.ID + "_" + kind + "_path"
}

func (t *Target) config(p paths) ClientConfig {
	return ClientConfig{
		AppID:   t.adapter.ID,
		CLIPath: strings.TrimSpace(p[t.key(TargetKindCLI)]),
		AppPath: strings.TrimSpace(p[t.key(TargetKindApp)]),
	}
}

func (t *Target) loadLocked() (paths, error) {
	b, err := t.dir.Read(configFile, configLimit)
	if errors.Is(err, os.ErrNotExist) {
		return paths{}, nil
	}
	if err != nil {
		return nil, err
	}
	var p paths
	if err := json.Unmarshal(b, &p); err != nil || p == nil {
		return nil, fmt.Errorf("%w: invalid targets.json path mapping", privatefs.ErrPrivate)
	}
	return p, nil
}

func (t *Target) LoadConfig() (ClientConfig, error) {
	unlock, err := t.dir.Lock()
	if err != nil {
		return ClientConfig{}, err
	}
	defer unlock()
	p, err := t.loadLocked()
	if err != nil {
		return ClientConfig{}, err
	}
	return t.config(p), nil
}

func (t *Target) update(fn func(paths)) (ClientConfig, error) {
	unlock, err := t.dir.Lock()
	if err != nil {
		return ClientConfig{}, err
	}
	defer unlock()
	p, err := t.loadLocked()
	if err != nil {
		return ClientConfig{}, err
	}
	fn(p)
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return ClientConfig{}, err
	}
	b = append(b, '\n')
	if len(b) > configLimit {
		return ClientConfig{}, errors.New("paths_too_large: too many configured executable paths")
	}
	if err := t.dir.Write(configFile, b); err != nil {
		return ClientConfig{}, err
	}
	return t.config(p), nil
}

func (t *Target) Reset() (ClientConfig, error) {
	return t.update(func(p paths) {
		delete(p, t.key(TargetKindCLI))
		delete(p, t.key(TargetKindApp))
	})
}

func (t *Target) SetTargetPath(ctx context.Context, kind, path string) (ClientConfig, error) {
	exe, err := t.executable(kind)
	if err != nil {
		return ClientConfig{}, err
	}
	path = strings.TrimSpace(path)
	if path != "" {
		v := exe.Validate(ctx, path)
		if !v.Valid {
			return ClientConfig{}, fmt.Errorf("invalid_target_path: %s (%s)", v.ErrorDetail, v.ErrorCode)
		}
	}
	if err := ctx.Err(); err != nil {
		return ClientConfig{}, err
	}
	return t.update(func(p paths) {
		key := t.key(kind)
		if path == "" {
			delete(p, key)
		} else {
			p[key] = path
		}
	})
}
