package main

// migrate_source.go resolves logical source host paths under --root for the
// swizzin reader: filesystem ids for the home-move same-filesystem check, and
// the nearest existing directory for outside-home data roots.

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/swizzin/s5n/internal/migrate/discover/swizzin"
)

// samplesSwizzin reports whether this run's source is a swizzin host, so cutover
// refuses clearly until the apply/cutover home-move lane lands.
func (o discoverOptions) samplesSwizzin() bool {
	switch strings.ToLower(strings.TrimSpace(o.Source)) {
	case "swizzin":
		return true
	case "", "auto":
		root := o.Root
		if root == "" {
			root = "/"
		}
		return o.FromDir == "" && o.Kubeconfig == "" && swizzin.Detect(root)
	}
	return false
}

// rootDevice is discovery's Options.Device resolvable under root.
func rootDevice(root string) func(string) (uint64, error) {
	root = filepath.Clean(root)
	return func(p string) (uint64, error) {
		logical := path.Clean(p)
		for {
			full := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(logical, "/")))
			var st syscall.Stat_t
			err := syscall.Stat(full, &st)
			if err == nil {
				return uint64(st.Dev), nil
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return 0, err
			}
			parent := path.Dir(logical)
			if parent == logical {
				return 0, err
			}
			logical = parent
		}
	}
}

// rootDir is discovery's Options.RootDir for a fixture root: the nearest
// existing directory above a logical path, still spelled logically.
func rootDir(root string) func(string) string {
	root = filepath.Clean(root)
	return func(p string) string {
		logical := path.Clean(p)
		for {
			full := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(logical, "/")))
			if info, err := os.Stat(full); err == nil && info.IsDir() {
				return logical
			}
			parent := path.Dir(logical)
			if parent == logical {
				return logical
			}
			logical = parent
		}
	}
}
