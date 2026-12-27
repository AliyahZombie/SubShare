package nativeprofile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/privatefs"
)

type Status struct {
	Pending bool `json:"pending"`
	Active  bool `json:"active"`
}

// Inspect does not restore or open native credential contents.
func Inspect(home, id string) (Status, error) {
	if !filepath.IsAbs(home) || id == "" || strings.ContainsAny(id, "/\\.") {
		return Status{}, errors.New("native_status_path: cannot inspect an invalid native runtime location")
	}
	parent, err := os.Lstat(filepath.Join(home, ".subshare"))
	if errors.Is(err, os.ErrNotExist) {
		return Status{}, nil
	}
	if err != nil || !parent.IsDir() {
		return Status{}, errors.New("native_status_parent: native runtime parent is not an ordinary directory")
	}
	path := filepath.Join(home, ".subshare", "native-runtime-"+id)
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return Status{}, nil
	}
	if err != nil || !st.IsDir() {
		return Status{}, errors.New("native_status_directory: native runtime directory is unavailable")
	}
	dir, err := privatefs.Open(path)
	if err != nil {
		return Status{}, err
	}
	defer dir.Close()
	unlock, err := dir.Lock()
	if err != nil {
		return Status{}, err
	}
	defer unlock()
	state := Status{}
	_, err = dir.Root.Lstat("session.json")
	state.Pending = !errors.Is(err, os.ErrNotExist)
	live, err := countLiveSessions(dir, "")
	if err != nil {
		return state, err
	}
	state.Active = live > 0
	return state, nil
}
