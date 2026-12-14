package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/control"
)

func TestR2HookAlerts(t *testing.T) {
	d := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(d, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(d, "state"))
	run := func(stdin string, args ...string) (string, int) {
		var out, errb bytes.Buffer
		code, ok := runR2(append([]string{"hook", "alerts"}, args...), strings.NewReader(stdin), &out, &errb)
		if !ok {
			t.Fatal("hook alerts is not an R2 verb")
		}
		return out.String(), code
	}
	prompt := `{"hook_event_name":"UserPromptSubmit","prompt":"go"}`
	if out, code := run(prompt, "--chat", "c1"); out != "" || code != 0 {
		t.Fatalf("no stops: code %d out %q", code, out)
	}
	if err := control.AppendStop("c1", "pid 9", "9.1 GB > 6 GB cap (rule caps.memory)", time.Now()); err != nil {
		t.Fatal(err)
	}
	out, code := run(prompt, "--chat", "c1")
	var got struct {
		H struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 {
		t.Fatalf("code %d out %q (%v)", code, out, err)
	}
	if got.H.Event != "UserPromptSubmit" || got.H.Context != "Guard stopped pid 9: 9.1 GB > 6 GB cap (rule caps.memory)" {
		t.Fatalf("output: %+v", got.H)
	}
	// A T3 chat has no --chat: the chat is the payload's session_id, as for pre-tool.
	control.AppendStop("t3-thread", "pid 7", "over cap", time.Now())
	t3 := `{"hook_event_name":"PostToolUse","session_id":"t3-thread"}`
	if out, _ := run(t3); !strings.Contains(out, "Guard stopped pid 7: over cap") || !strings.Contains(out, `"PostToolUse"`) {
		t.Fatalf("session_id chat: %q", out)
	}
	for _, c := range []struct {
		name, stdin string
		args        []string
	}{
		{"shown once", prompt, []string{"--chat", "c1"}},
		{"t3 shown once", t3, nil},
		{"no chat", prompt, nil},
		{"bad stdin", "not json", []string{"--chat", "c1"}},
		{"bad flag", prompt, []string{"--chat"}},
	} {
		if out, code := run(c.stdin, c.args...); out != "" || code != 0 {
			t.Errorf("%s: code %d out %q", c.name, code, out)
		}
	}
}
