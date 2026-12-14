package data

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCacheFileModes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	saveCache("x", map[string]int{"a": 1})
	dir := filepath.Join(home, ".cache", "tec-h")
	for p, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "x.json"): 0o600} {
		fi, err := os.Stat(p)
		must(t, err)
		if fi.Mode().Perm() != want {
			t.Fatalf("%s: %v, want %v", p, fi.Mode().Perm(), want)
		}
	}
	var got map[string]int
	loadCache("x", &got)
	if got["a"] != 1 {
		t.Fatalf("read back: %v", got)
	}
}

func TestCacheNoHomeWritesNothing(t *testing.T) {
	// with HOME unset or relative there is no cache, never a .cache/tec-h under the working folder
	for _, home := range []string{"", "rel"} {
		t.Run("HOME="+home, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("HOME", home)
			if p := cachePath("x"); p != "" {
				t.Fatalf("cachePath: %q", p)
			}
			saveCache("x", map[string]int{"a": 1})
			got := map[string]int{"keep": 1}
			loadCache("x", &got)
			entries, _ := os.ReadDir(".")
			if len(entries) != 0 || got["keep"] != 1 || len(got) != 1 {
				t.Fatalf("wrote into the working folder %v or changed v: %v", entries, got)
			}
		})
	}
}
