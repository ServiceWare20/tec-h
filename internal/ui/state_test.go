package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadStatePctFallsBackTo40(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "state.json")
	for name, body := range map[string]string{
		"missing":     "",
		"not json":    "not json",
		"no field":    `{"other": 1}`,
		"too big":     `{"agentPanePct": 99}`,
		"too small":   `{"agentPanePct": 20}`,
		"not step":    `{"agentPanePct": 42}`,
		"float":       `{"agentPanePct": 45.5}`,
		"string":      `{"agentPanePct": "50"}`,
		"file > 4 KB": `{"agentPanePct": 50, "pad": "` + strings.Repeat("x", 5000) + `"}`,
	} {
		os.Remove(p)
		if body != "" {
			os.WriteFile(p, []byte(body), 0o600)
		}
		if s, _ := loadState(p); s.Pct != 40 {
			t.Errorf("%s: got %d, want 40", name, s.Pct)
		}
	}
	os.WriteFile(p, []byte(`{"agentPanePct": 55, "other": true}`), 0o600)
	if s, _ := loadState(p); s.Pct != 55 {
		t.Errorf("valid file: got %d", s.Pct)
	}
}

func TestSaveStateIsAtomicAndPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tec-h")
	p := filepath.Join(dir, "state.json")
	want := appState{Pct: 50, Chats: listOrd{Order: "title", Dir: 1, Show: "running", Text: "geo"}, Agents: listOrd{Order: "work"}, Views: views{Motion: true}}
	if err := saveState(p, want); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	di, _ := os.Stat(dir)
	if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
		t.Errorf("modes: file %v dir %v", fi.Mode().Perm(), di.Mode().Perm())
	}
	es, _ := os.ReadDir(dir)
	if len(es) != 1 {
		t.Errorf("stray files: %v", es)
	}
	if got, ok := loadState(p); !ok || got != want {
		t.Errorf("round trip: %+v, want %+v", got, want)
	}
}

func TestStatePathUsesXDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x/cfg")
	if got := statePath(); got != "/x/cfg/tec-h/state.json" {
		t.Errorf("got %s", got)
	}
}

// 2.e: guard.memGB limit parsing: 0, 257, "x", missing give 16; 32 gives 32.
func TestStatePathNoHome(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	t.Chdir(t.TempDir())
	if p := statePath(); p != "" {
		t.Fatalf("statePath() = %q, want \"\" (never a relative path)", p)
	}
	if err := saveState(statePath(), appState{Pct: 50}); err == nil {
		t.Fatal("saved with no home")
	}
	if ents, _ := os.ReadDir("."); len(ents) != 0 {
		t.Fatalf("wrote into the working folder: %v", ents)
	}
}

func TestGuardLimitParse(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "state.json")
	cases := []struct {
		name string
		body string
		want int
	}{
		{"missing file", "", 16},
		{"missing field", `{"agentPanePct": 40}`, 16},
		{"zero", `{"guard": {"memGB": 0}}`, 16},
		{"negative", `{"guard": {"memGB": -4}}`, 16},
		{"over max", `{"guard": {"memGB": 257}}`, 16},
		{"string", `{"guard": {"memGB": "x"}}`, 16},
		{"float", `{"guard": {"memGB": 16.5}}`, 16},
		{"min valid", `{"guard": {"memGB": 1}}`, 1},
		{"valid 32", `{"guard": {"memGB": 32}}`, 32},
		{"max valid", `{"guard": {"memGB": 256}}`, 256},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			os.Remove(p)
			if tc.body != "" {
				if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			s, _ := loadState(p)
			if got := s.guardLimitGB(); got != tc.want {
				t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
			}
		})
	}
}
