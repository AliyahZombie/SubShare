//go:build windows

package shell

import (
	"fmt"
	"os"
)

func openNoFollowPath(path string) (*os.File, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular file %q", path)
	}
	return os.Open(path)
}

func openNoFollowRoot(root *os.Root, name string) (*os.File, error) {
	st, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular shim file %q in state directory", name)
	}
	return root.Open(name)
}
