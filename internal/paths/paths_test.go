package paths

import (
	"os"
	"path/filepath"
	"testing"
)

const oldName = "t3c" // alias: t3c

func TestDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	if got, want := Config(), filepath.Join(home, ".config", "tec-h"); got != want {
		t.Errorf("Config() = %q, want %q", got, want)
	}
	if got, want := State(), filepath.Join(home, ".local", "state", "tec-h"); got != want {
		t.Errorf("State() = %q, want %q", got, want)
	}
	t.Setenv("XDG_CONFIG_HOME", "/x/cfg")
	t.Setenv("XDG_STATE_HOME", "/x/st")
	if got := Config(); got != "/x/cfg/tec-h" {
		t.Errorf("Config() with XDG = %q", got)
	}
	if got := State(); got != "/x/st/tec-h" {
		t.Errorf("State() with XDG = %q", got)
	}
	t.Setenv("XDG_CONFIG_HOME", "rel") // the XDG spec says a relative value is ignored
	if got, want := Config(), filepath.Join(home, ".config", "tec-h"); got != want {
		t.Errorf("Config() with relative XDG = %q, want %q", got, want)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if got := Config(); got != "" {
		t.Errorf("Config() with no home = %q, want \"\"", got)
	}
}

func TestData(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "rel")
	if got, want := Data(), filepath.Join(home, ".local", "share", "tec-h"); got != want {
		t.Errorf("Data() = %q, want %q", got, want)
	}
	t.Setenv("XDG_DATA_HOME", "/x/data")
	if got := Data(); got != "/x/data/tec-h" {
		t.Errorf("Data() with XDG = %q", got)
	}
}

func TestMigrate(t *testing.T) {
	setup := func(t *testing.T) string {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("XDG_STATE_HOME", "")
		return home
	}
	t.Run("old only: moved and linked back", func(t *testing.T) {
		home := setup(t)
		old := filepath.Join(home, ".config", oldName)
		if err := os.MkdirAll(old, 0o700); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(old, "keys"), []byte("k"), 0o600)
		moved, err := Migrate()
		if err != nil {
			t.Fatal(err)
		}
		if len(moved) != 1 || moved[0] != old {
			t.Fatalf("moved = %v, want [%s]", moved, old)
		}
		if b, err := os.ReadFile(filepath.Join(Config(), "keys")); err != nil || string(b) != "k" {
			t.Fatalf("new keys = %q, %v", b, err)
		}
		if l, err := os.Readlink(old); err != nil || l != "tec-h" {
			t.Fatalf("old link = %q, %v", l, err)
		}
		if b, err := os.ReadFile(filepath.Join(old, "keys")); err != nil || string(b) != "k" {
			t.Fatalf("keys through the old name = %q, %v", b, err)
		}
		if moved, err := Migrate(); err != nil || len(moved) != 0 {
			t.Fatalf("second Migrate = %v, %v; want nothing", moved, err)
		}
	})
	t.Run("both: new used, old untouched", func(t *testing.T) {
		home := setup(t)
		old := filepath.Join(home, ".local", "state", oldName)
		os.MkdirAll(old, 0o700)
		os.MkdirAll(State(), 0o700)
		os.WriteFile(filepath.Join(old, "guard.log"), []byte("old"), 0o600)
		moved, err := Migrate()
		if err != nil || len(moved) != 0 {
			t.Fatalf("Migrate = %v, %v; want nothing", moved, err)
		}
		if fi, err := os.Lstat(old); err != nil || !fi.IsDir() {
			t.Fatalf("old dir changed: %v, %v", fi, err)
		}
		if _, err := os.Stat(filepath.Join(State(), "guard.log")); err == nil {
			t.Fatal("old file copied into the new dir")
		}
	})
	t.Run("neither: created 0700", func(t *testing.T) {
		setup(t)
		if moved, err := Migrate(); err != nil || len(moved) != 0 {
			t.Fatalf("Migrate = %v, %v", moved, err)
		}
		for _, d := range []string{Config(), State()} {
			fi, err := os.Stat(d)
			if err != nil || fi.Mode().Perm() != 0o700 {
				t.Fatalf("%s: %v, %v; want a 0700 dir", d, fi, err)
			}
		}
	})
	t.Run("old is a link to a folder (dotfile managers): the link moves too", func(t *testing.T) {
		home := setup(t)
		os.MkdirAll(filepath.Join(home, ".config"), 0o700)
		elsewhere := t.TempDir()
		os.WriteFile(filepath.Join(elsewhere, "keys"), []byte("k"), 0o600)
		old := filepath.Join(home, ".config", oldName)
		os.Symlink(elsewhere, old)
		if moved, err := Migrate(); err != nil || len(moved) != 1 || moved[0] != old {
			t.Fatalf("Migrate = %v, %v; want [%s]", moved, err, old)
		}
		if l, _ := os.Readlink(Config()); l != elsewhere {
			t.Fatalf("tec-h should be the user's link to %s, is %q", elsewhere, l)
		}
		if l, _ := os.Readlink(old); l != "tec-h" {
			t.Fatalf("old link = %q, want tec-h", l)
		}
		if b, err := os.ReadFile(filepath.Join(Config(), "keys")); err != nil || string(b) != "k" {
			t.Fatalf("keys = %q, %v", b, err)
		}
	})
	t.Run("old is a broken link: left alone", func(t *testing.T) {
		home := setup(t)
		os.MkdirAll(filepath.Join(home, ".config"), 0o700)
		old := filepath.Join(home, ".config", oldName)
		os.Symlink(filepath.Join(home, "gone"), old)
		if moved, err := Migrate(); err != nil || len(moved) != 0 {
			t.Fatalf("Migrate = %v, %v", moved, err)
		}
		if l, _ := os.Readlink(old); l != filepath.Join(home, "gone") {
			t.Fatalf("old link changed to %q", l)
		}
	})
	t.Run("XDG dirs moved too", func(t *testing.T) {
		setup(t)
		x := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", x)
		os.Mkdir(filepath.Join(x, oldName), 0o700)
		if moved, err := Migrate(); err != nil || len(moved) != 1 {
			t.Fatalf("Migrate = %v, %v", moved, err)
		}
		if fi, err := os.Stat(filepath.Join(x, "tec-h")); err != nil || !fi.IsDir() {
			t.Fatalf("new XDG dir: %v", err)
		}
	})
	t.Run("no home: nothing", func(t *testing.T) {
		t.Setenv("HOME", "")
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("XDG_STATE_HOME", "")
		if moved, err := Migrate(); err != nil || len(moved) != 0 {
			t.Fatalf("Migrate = %v, %v", moved, err)
		}
	})
}
