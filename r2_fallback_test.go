package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/control"
)

// fakeCLIs puts a fake claude and codex on PATH: signed in for the default home and any home ending in /in.
func fakeCLIs(t *testing.T) {
	bin := t.TempDir()
	for name, script := range map[string]string{
		"claude": `[ "$1 $2" = "auth status" ] || exit 9; case "$CLAUDE_CONFIG_DIR" in ""|*/in) exit 0;; esac; exit 1`,
		"codex":  `[ "$1 $2" = "login status" ] || exit 9; case "$CODEX_HOME" in */in) exit 0;; esac; exit 1`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

func TestR2FallbackCheck(t *testing.T) {
	fakeCLIs(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	in := filepath.Join(t.TempDir(), "in")
	// A default account runs on the CLI's own home, never one inherited from this shell: with these set
	// and not dropped, claude would be signed out ("ready" fails) and codex signed in ("not ready" fails).
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "out"))
	t.Setenv("CODEX_HOME", in)
	cfgDir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "tec-h")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	accounts := `[{"label":"default","provider":"claude"},{"label":"work","provider":"claude","dir":"` + in + `"},{"label":"default","provider":"codex"}]`
	if err := os.WriteFile(filepath.Join(cfgDir, "accounts.json"), []byte(accounts), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 13, 9, 40, 0, 0, time.Local)

	for _, c := range []struct {
		name string
		cfg  control.FallbackConfig
		code int
		out  string
	}{
		{"ready", control.FallbackConfig{
			Steps:   []control.Step{{Account: "claude", Model: "opus-5-5"}, {Account: "claude:work", Model: "opus-5-5"}},
			Consent: &control.Consent{At: at, CopyVersion: "v1"},
		}, 0, `✓ Consent  agreed 13 Dec, 09:40
✓ Step 1   claude, opus-5-5: signed in, model allowed
✓ Step 2   claude:work, opus-5-5: signed in, model allowed

Ready: every step can run.
This check calls no model.
`},
		{"not ready", control.FallbackConfig{
			Steps: []control.Step{{Account: "claude", Model: "opus-5-5"}, {Account: "claude:work", Model: "fable-5-2"}, {Account: "codex", Model: "gpt-6.2"}},
		}, 1, `○ Consent  off: Fallback does nothing until you agree in tec-h
✓ Step 1   claude, opus-5-5: signed in, model allowed
✕ Step 2   claude:work, fable-5-2: not allowed
  tec-h never uses Fable, and the highest Claude model it runs is opus-5-5.
  Change the step in Fallback settings.
✕ Step 3   codex, gpt-6.2: not signed in
  Run tec-h setup to sign in, or remove the step in Fallback settings.

Not ready: 2 steps can't run.
This check calls no model.
`},
		{"unknown account", control.FallbackConfig{Steps: []control.Step{{Account: "claude:gone", Model: "opus-5-5"}}}, 1, `○ Consent  off: Fallback does nothing until you agree in tec-h
✕ Step 1   claude:gone, opus-5-5: not signed in
  Run tec-h setup to sign in, or remove the step in Fallback settings.

Not ready: 1 step can't run.
This check calls no model.
`},
		{"no steps", control.FallbackConfig{}, 1, `○ Consent  off: Fallback does nothing until you agree in tec-h

Not ready: Fallback has no steps.
This check calls no model.
`},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, err := control.FallbackPath()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := control.SaveFallback(p, c.cfg); err != nil {
				t.Fatal(err)
			}
			var out, errb bytes.Buffer
			code, ok := runR2([]string{"fallback", "check"}, nil, &out, &errb)
			if !ok || code != c.code || out.String() != c.out || errb.Len() != 0 {
				t.Fatalf("exit %d ok %v err %q out:\n%s\nwant exit %d:\n%s", code, ok, errb.String(), out.String(), c.code, c.out)
			}
		})
	}

	p, _ := control.FallbackPath()
	if err := os.WriteFile(p, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code, _ := runR2([]string{"fallback", "check"}, nil, &out, &errb); code != 1 || errb.Len() == 0 {
		t.Fatalf("bad fallback.json: exit %d err %q, want exit 1 and a message", code, errb.String())
	}

	// No home folder: an error, never a fallback.json or accounts.json read from the current folder.
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	out.Reset()
	errb.Reset()
	if code, _ := runR2([]string{"fallback", "check"}, nil, &out, &errb); code != 1 || !strings.Contains(errb.String(), "no home folder") {
		t.Fatalf("no home: exit %d err %q, want exit 1 and \"no home folder\"", code, errb.String())
	}
}
