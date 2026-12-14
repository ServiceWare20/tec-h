// Package paths is the one resolver for tec-h's config and state folders (XDG, plan R3 §2).
// The runner's own files are not here: they live under own.RunnerRoot().
package paths

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

const name = "tec-h"

// Config is $XDG_CONFIG_HOME/tec-h, else ~/.config/tec-h; "" when there is neither.
func Config() string { return join(base("XDG_CONFIG_HOME", ".config"), name) }

// State is $XDG_STATE_HOME/tec-h, else ~/.local/state/tec-h; "" when there is neither.
func State() string { return join(base("XDG_STATE_HOME", filepath.Join(".local", "state")), name) }

// Data is $XDG_DATA_HOME/tec-h, else ~/.local/share/tec-h; "" when there is neither.
func Data() string { return join(base("XDG_DATA_HOME", filepath.Join(".local", "share")), name) }

// base is the XDG folder: the variable when it is absolute (the spec ignores a relative one), else home/rel.
func base(env, rel string) string {
	if d := os.Getenv(env); filepath.IsAbs(d) {
		return d
	}
	h, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(h) {
		return ""
	}
	return filepath.Join(h, rel)
}

func join(dir, elem string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, elem)
}

// Migrate runs at start: a config or state folder (or a link to one) under the old name with no tec-h one beside it is renamed
// to tec-h and left as a link to it, so an older binary on this machine keeps working; a missing tec-h
// folder is created 0700. It returns the old folders it moved.
func Migrate() ([]string, error) {
	var moved []string
	var errs []error
	for _, b := range []string{base("XDG_CONFIG_HOME", ".config"), base("XDG_STATE_HOME", filepath.Join(".local", "state"))} {
		if b == "" {
			continue
		}
		old, cur := filepath.Join(b, "t3c"), filepath.Join(b, name) // alias: t3c
		if _, err := os.Lstat(cur); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if fi, err := os.Stat(old); err == nil && fi.IsDir() { // a link to a folder (dotfile managers) moves as the link
			if err := os.Rename(old, cur); err != nil {
				errs = append(errs, err)
				continue
			}
			moved = append(moved, old)
			errs = append(errs, os.Symlink(name, old))
			continue
		}
		errs = append(errs, os.MkdirAll(cur, 0o700))
	}
	return moved, errors.Join(errs...)
}
