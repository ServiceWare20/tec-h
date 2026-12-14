package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/control"
)

// r2Home gives the test a temp HOME (never the owner's real one) and returns it.
func r2Home(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if r, err := filepath.EvalSymlinks(home); err == nil {
		home = r
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	return home
}

func r2Payload(cwd, tool string, input map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{"session_id": "s-1", "cwd": cwd, "hook_event_name": "PreToolUse",
		"tool_name": tool, "tool_input": input, "tool_use_id": "tu-1"})
	return b
}

func r2DenyReason(t *testing.T, stdout string) string {
	t.Helper()
	var out map[string]map[string]string
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout %q is not a JSON decision: %v", stdout, err)
	}
	h := out["hookSpecificOutput"]
	if h["hookEventName"] != "PreToolUse" || h["permissionDecision"] != "deny" {
		t.Fatalf("not a PreToolUse deny: %q", stdout)
	}
	return h["permissionDecisionReason"]
}

func r2WriteRules(t *testing.T, root, src string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".tec-h"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".tec-h", "rules.json"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestR2HookPreTool(t *testing.T) {
	home := r2Home(t)
	root := filepath.Join(home, "proj")
	os.MkdirAll(root, 0o700)
	var out, errb bytes.Buffer
	code, ok := runR2([]string{"hook", "pre-tool", "--chat", "c-1", "--root", root},
		bytes.NewReader(r2Payload(root, "Bash", map[string]any{"command": "git reset --hard"})), &out, &errb)
	if !ok || code != 0 {
		t.Fatalf("code %d ok %v stderr %q", code, ok, errb.String())
	}
	reason := r2DenyReason(t, out.String())
	if !strings.Contains(reason, "git.reset-hard") || strings.Contains(reason, "failed") {
		t.Errorf("reason %q", reason)
	}

	out.Reset()
	code, _ = runR2([]string{"hook", "pre-tool", "--chat", "c-1", "--root", root},
		bytes.NewReader(r2Payload(root, "Bash", map[string]any{"command": "go test ./..."})), &out, &errb)
	if code != 0 || out.Len() != 0 {
		t.Errorf("allow: code %d out %q", code, out.String())
	}
}

func TestR2HookPreToolUnknown(t *testing.T) {
	home := r2Home(t)
	var out, errb bytes.Buffer
	code, ok := runR2([]string{"hook", "pre-tool"}, bytes.NewReader(r2Payload(home, "Bash", map[string]any{"command": "git reset --hard"})), &out, &errb)
	if !ok || code != 0 || out.Len() != 0 || errb.Len() != 0 {
		t.Errorf("unknown chat without rules: code %d ok %v out %q err %q", code, ok, out.String(), errb.String())
	}
}

func TestR2HookPreToolLookupError(t *testing.T) {
	home := r2Home(t)
	root := filepath.Join(home, "proj")
	r2WriteRules(t, root, `{"block":[{"id":"b","prefix":["make","deploy"],"reason":"CI only"}]}`)
	db := filepath.Join(home, ".t3", "userdata")
	os.MkdirAll(db, 0o700)
	os.WriteFile(filepath.Join(db, "statev2.sqlite"), []byte("this is not an sqlite database at all"), 0o600)
	var out, errb bytes.Buffer
	code, _ := runR2([]string{"hook", "pre-tool"}, bytes.NewReader(r2Payload(root, "Bash", map[string]any{"command": "ls"})), &out, &errb)
	if code != 0 || !strings.Contains(r2DenyReason(t, out.String()), "T3") {
		t.Errorf("lookup error: code %d out %q", code, out.String())
	}
}

// fakeBin writes an executable shell script standing in for tec-h.
func fakeBin(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, "tec h")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func runSh(t *testing.T, cmd, stdin string, env ...string) (code int, stdout, stderr string) {
	t.Helper()
	c := exec.Command("/bin/sh", "-c", cmd)
	c.Env = append(os.Environ(), env...)
	c.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	err := c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return code, out.String(), errb.String()
}

func TestR2HookCommand(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "it's a root")
	got := filepath.Join(dir, "args")
	bin := fakeBin(t, dir, `printf '%s\n' "$@" > "`+got+`"`)
	code, _, stderr := runSh(t, control.HookCommand(bin, "pre-tool", control.FailClosed, "--root", root), "{}")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	b, _ := os.ReadFile(got)
	if want := "hook\npre-tool\n--root\n" + root + "\n"; string(b) != want {
		t.Errorf("args %q, want %q", b, want)
	}
}

func TestR2HookPreToolWrapper(t *testing.T) {
	dir := t.TempDir()
	deny := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no deploys"}}`
	missing := filepath.Join(dir, "missing", "tec-h")

	// FailClosed: a decision passes through; every failure blocks with the failure line.
	code, out, stderr := runSh(t, control.HookCommand(fakeBin(t, dir, "echo '"+deny+"'"), "pre-tool", control.FailClosed), "{}")
	if code != 0 || r2DenyReason(t, out) != "no deploys" || stderr != "" {
		t.Errorf("FailClosed deny: %d %q %q", code, out, stderr)
	}
	for _, body := range []string{"exit 2", "exit 1"} {
		code, _, stderr = runSh(t, control.HookCommand(fakeBin(t, dir, body), "pre-tool", control.FailClosed), "{}")
		if code != 2 || !strings.Contains(stderr, "Guard rules hook failed") {
			t.Errorf("FailClosed %s: exit %d %q", body, code, stderr)
		}
	}
	code, _, stderr = runSh(t, control.HookCommand(missing, "pre-tool", control.FailClosed), "{}")
	if code != 2 || !strings.Contains(stderr, "Guard rules hook failed (exit 127)") {
		t.Errorf("FailClosed 127: exit %d %q", code, stderr)
	}

	// FailClosedIfRules: a failure blocks only in a project with rules.
	withRules, without := filepath.Join(dir, "with"), filepath.Join(dir, "without")
	r2WriteRules(t, withRules, "{}")
	os.MkdirAll(without, 0o700)
	if code, _, _ = runSh(t, control.HookCommand(missing, "pre-tool", control.FailClosedIfRules), "{}", "CLAUDE_PROJECT_DIR="+withRules); code != 2 {
		t.Errorf("FailClosedIfRules with rules: exit %d, want 2", code)
	}
	if code, _, stderr = runSh(t, control.HookCommand(missing, "pre-tool", control.FailClosedIfRules), "{}", "CLAUDE_PROJECT_DIR="+without); code != 0 || !strings.Contains(stderr, "Guard rules hook failed") {
		t.Errorf("FailClosedIfRules without rules: exit %d %q, want 0", code, stderr)
	}

	// FailOpen: a failing hook never blocks (exit 1, never 2).
	for _, bin := range []string{fakeBin(t, dir, "exit 2"), missing} {
		if code, _, stderr = runSh(t, control.HookCommand(bin, "modes", control.FailOpen), "{}"); code != 1 || !strings.Contains(stderr, "tec-h hook modes failed") {
			t.Errorf("FailOpen %s: exit %d %q", bin, code, stderr)
		}
	}
}
