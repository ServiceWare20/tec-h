package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestR2HookModes(t *testing.T) {
	d := t.TempDir()
	t.Setenv("HOME", d) // a call with no --chat looks the session up in ~/.t3: never the real one
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(d, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(d, "state"))
	if err := os.MkdirAll(filepath.Join(d, "config", "tec-h"), 0o755); err != nil {
		t.Fatal(err)
	}
	modes := `{"chats":{"c1":[{"skill":"ponytail","scope":"chat"}]},"projects":{"/r x":[{"skill":"context-saver=lite","scope":"project"},{"skill":"` + strings.Repeat("s", 9000) + `","scope":"project"}]}}`
	if err := os.WriteFile(filepath.Join(d, "config", "tec-h", "modes.json"), []byte(modes), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(stdin string, args ...string) (string, string, int) {
		var out, errb bytes.Buffer
		code, ok := runR2(append([]string{"hook", "modes"}, args...), strings.NewReader(stdin), &out, &errb)
		if !ok {
			t.Fatal("hook modes is not an R2 verb")
		}
		return out.String(), errb.String(), code
	}
	start := `{"session_id":"s","hook_event_name":"SessionStart","source":"startup"}`

	out, errs, code := run(start, "--chat", "c1")
	var got struct {
		H struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 || errs != "" {
		t.Fatalf("SessionStart: code %d out %q err %q (%v)", code, out, errs, err)
	}
	if got.H.Event != "SessionStart" || !strings.Contains(got.H.Context, "`ponytail` skill") {
		t.Fatalf("SessionStart output: %+v", got.H)
	}

	for _, c := range []struct {
		name, stdin string
		args        []string
	}{
		{"prompt, set unchanged", `{"hook_event_name":"UserPromptSubmit","prompt":"go"}`, []string{"--chat", "c1"}},
		{"no chat", start, nil},
		{"unknown chat", start, []string{"--chat", "nope"}},
		{"bad stdin", "not json", []string{"--chat", "c1"}},
		{"Stop", `{"hook_event_name":"Stop"}`, []string{"--chat", "c1"}},
		{"bad flag", start, []string{"--chat"}},
	} {
		if out, _, code := run(c.stdin, c.args...); out != "" || code != 0 {
			t.Errorf("%s: code %d out %q", c.name, code, out)
		}
	}

	// A project text over the cap prints nothing, logs "modes too long" and still exits 0.
	out, errs, code = run(start, "--chat", "c2", "--root", "/r x")
	log, _ := os.ReadFile(filepath.Join(d, "state", "tec-h", "modes.log"))
	if out != "" || errs != "" || code != 0 || !strings.Contains(string(log), `"chat":"c2","event":"SessionStart","source":"startup","hash":`) || !strings.Contains(string(log), `"result":"modes too long"`) {
		t.Errorf("over the cap: code %d out %d chars err %q log %s", code, len(out), errs, log)
	}
}
