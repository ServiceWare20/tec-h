package accounts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func cfg(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", d)
	return filepath.Join(d, "tec-h")
}

func TestLoadMissing(t *testing.T) {
	cfg(t)
	got, err := Load()
	if err != nil || got != nil {
		t.Fatalf("Load() = %v, %v; want nil, nil", got, err)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := cfg(t)
	want := []Account{
		{Label: "default", Provider: "claude"},
		{Label: "work", Provider: "claude", Dir: "/h/.config/tec-h/accounts/work"},
		{Label: "default", Provider: "codex"},
		{Label: "team", Provider: "codex", Dir: "/h/.config/tec-h/accounts/team"},
	}
	if err := Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load() = %v, %v; want %v", got, err, want)
	}
	fi, err := os.Stat(filepath.Join(dir, "accounts.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("accounts.json mode = %v, %v; want 0600", fi.Mode().Perm(), err)
	}
	if di, _ := os.Stat(dir); di.Mode().Perm() != 0o700 {
		t.Fatalf("config dir mode = %v; want 0700", di.Mode().Perm())
	}
	tmp, _ := filepath.Glob(filepath.Join(dir, "*.tmp"))
	if len(tmp) != 0 {
		t.Fatalf("temp files left: %v", tmp)
	}
}

// The file holds only label, provider and dir: no token or other field ever reaches it.
func TestSaveOnlyThreeKeys(t *testing.T) {
	dir := cfg(t)
	if err := Save([]Account{{Label: "work", Provider: "claude", Dir: "/x/work"}}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "accounts.json"))
	var raw []map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	for k := range raw[0] {
		if k != "label" && k != "provider" && k != "dir" {
			t.Fatalf("unexpected key %q in %s", k, b)
		}
	}
}

func TestSaveRefuses(t *testing.T) {
	cfg(t)
	for name, a := range map[string][]Account{
		"bad label":                 {{Label: "../x", Provider: "claude", Dir: "/x"}},
		"empty label":               {{Label: "", Provider: "claude", Dir: "/x"}},
		"long label":                {{Label: string(make([]byte, 64)), Provider: "claude", Dir: "/x"}},
		"bad provider":              {{Label: "a", Provider: "gemini", Dir: "/x"}},
		"relative dir":              {{Label: "a", Provider: "claude", Dir: "x"}},
		"no dir":                    {{Label: "a", Provider: "claude"}},
		"default with dir":          {{Label: "default", Provider: "claude", Dir: "/x"}},
		"duplicate":                 {{Label: "a", Provider: "codex", Dir: "/x"}, {Label: "a", Provider: "codex", Dir: "/y"}},
		"same label, two providers": {{Label: "a", Provider: "claude", Dir: "/x"}, {Label: "a", Provider: "codex", Dir: "/y"}},
		"two defaults":              {{Label: "default", Provider: "codex"}, {Label: "default", Provider: "codex"}},
		"same label, other case":    {{Label: "work", Provider: "claude", Dir: "/x/work"}, {Label: "Work", Provider: "codex", Dir: "/x/Work"}},
	} {
		if err := Save(a); err == nil {
			t.Errorf("%s: Save(%v) = nil; want an error", name, a)
		}
	}
	if got, _ := Load(); got != nil {
		t.Fatalf("a refused Save wrote %v", got)
	}
}

func TestLoadRefusesBadFile(t *testing.T) {
	dir := cfg(t)
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "accounts.json"), []byte(`[{"label":"a/../b","provider":"claude","dir":"/x"}]`), 0o600)
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted a bad label")
	}
}

func TestNoHome(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if err := Save(nil); err == nil {
		t.Fatal("Save with no home = nil; want an error")
	}
	if _, err := Load(); err == nil {
		t.Fatal("Load with no home = nil; want an error")
	}
}
