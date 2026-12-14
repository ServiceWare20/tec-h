package control

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	fbT0   = time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	stA    = Step{Account: "claude", Model: "opus-5-5"}
	stB    = Step{Account: "claude:work", Model: "opus-5-5"}
	stC    = Step{Account: "codex", Model: "gpt-6.2"}
	fbCopy = "v1"
)

// limited is a chat on stA whose last run (ended at fbT0) hit a usage limit that resets at fbT0+reset.
func limited(reset time.Duration) Chat {
	return Chat{ID: "c1", RunID: "r1", Status: "failed", ErrorClass: "usage_limit", RunEnd: fbT0, ResetAt: fbT0.Add(reset), On: stA}
}

func cfg() FallbackConfig {
	return FallbackConfig{Steps: []Step{stA, stB, stC}, Consent: &Consent{At: fbT0.Add(-time.Hour), CopyVersion: fbCopy}}
}

func TestFallback(t *testing.T) {
	now := fbT0.Add(time.Minute)
	key := "c1:r1:" + strconv.FormatInt(fbT0.Add(time.Hour).UnixMilli(), 10)
	for _, c := range []struct {
		name    string
		chat    func() Chat
		cfg     func() FallbackConfig
		copyV   string
		outside bool
		limits  map[string]time.Time
		used    []FallbackEntry
		now     time.Time
		want    Step // zero = Wait
		rule    string
	}{
		{name: "reset in the future: move to the next step", want: stB, rule: "usage_limit"},
		{name: "not failed", chat: func() Chat { c := limited(time.Hour); c.Status = "done"; return c }, rule: "not_limit"},
		{name: "other error", chat: func() Chat { c := limited(time.Hour); c.ErrorClass = "overload"; return c }, rule: "not_limit"},
		{name: "no run id", chat: func() Chat { c := limited(time.Hour); c.RunID = ""; return c }, rule: "not_limit"},
		{name: "no reset", chat: func() Chat { c := limited(time.Hour); c.ResetAt = time.Time{}; return c }, rule: "not_limit"},
		{name: "archived", chat: func() Chat { c := limited(time.Hour); c.Archived = true; return c }, rule: "not_limit"},
		{name: "settled", chat: func() Chat { c := limited(time.Hour); c.Settled = true; return c }, rule: "not_limit"},
		{name: "pending request", chat: func() Chat { c := limited(time.Hour); c.Pending = true; return c }, rule: "not_limit"},
		// T3: an already-expired window reported with a fresh failure cannot start a retry loop.
		{name: "reset at run end", chat: func() Chat { return limited(0) }, rule: "expired"},
		{name: "reset before run end", chat: func() Chat { return limited(-time.Minute) }, rule: "expired"},
		{name: "reset already passed", now: fbT0.Add(2 * time.Hour), rule: "window_over"},
		{name: "overdue > 24 h", now: fbT0.Add(26 * time.Hour), rule: "window_over"},
		{name: "no consent", cfg: func() FallbackConfig { c := cfg(); c.Consent = nil; return c }, rule: "no_consent"},
		{name: "old copy_version", copyV: "v0", rule: "no_consent"},
		{name: "changed outside tec-h", outside: true, rule: "no_consent"},
		{name: "same limit event twice", used: []FallbackEntry{{Chat: "c1", IdemKey: key, Result: "moved", ResetAt: fbT0.Add(time.Hour)}}, rule: "done"},
		{name: "same limit event after a failed move", used: []FallbackEntry{{Chat: "c1", IdemKey: key, Result: "failed: x", ResetAt: fbT0.Add(time.Hour)}}, rule: "done"},
		{name: "next account limited: skip it", limits: map[string]time.Time{"claude:work": fbT0.Add(3 * time.Hour)}, want: stC, rule: "usage_limit"},
		{name: "expired limit row does not block", limits: map[string]time.Time{"claude:work": fbT0}, want: stB, rule: "usage_limit"},
		{name: "every next step limited", limits: map[string]time.Time{"claude:work": fbT0.Add(3 * time.Hour), "codex": fbT0.Add(3 * time.Hour)}, rule: "no_step"},
		{name: "last step: nothing after it", chat: func() Chat { c := limited(time.Hour); c.On = stC; return c }, rule: "no_step"},
		{name: "no bounce: a step used in this window", chat: func() Chat { c := limited(time.Hour); c.On = Step{Account: "elsewhere", Model: "m"}; return c },
			used: []FallbackEntry{{Chat: "c1", IdemKey: "c1:r0:1", From: stA, To: stB, Result: "moved", ResetAt: fbT0.Add(time.Hour)}}, want: stC, rule: "usage_limit"},
		{name: "steps used in an old window count again", chat: func() Chat { c := limited(time.Hour); c.On = Step{Account: "elsewhere", Model: "m"}; return c },
			used: []FallbackEntry{{Chat: "c1", IdemKey: "c1:r0:1", From: stA, To: stB, Result: "moved", ResetAt: fbT0.Add(-time.Hour)}}, want: stA, rule: "usage_limit"},
		{name: "another chat's log is not this chat's window", chat: func() Chat { c := limited(time.Hour); c.On = Step{Account: "elsewhere", Model: "m"}; return c },
			used: []FallbackEntry{{Chat: "c2", IdemKey: key, From: stA, To: stB, Result: "moved", ResetAt: fbT0.Add(time.Hour)}}, want: stA, rule: "usage_limit"},
		{name: "per-chat override beats the default list", cfg: func() FallbackConfig { c := cfg(); c.Chats = map[string][]Step{"c1": {stA, stC}}; return c }, want: stC, rule: "usage_limit"},
		{name: "override of another chat is ignored", cfg: func() FallbackConfig { c := cfg(); c.Chats = map[string][]Step{"c2": {stA, stC}}; return c }, want: stB, rule: "usage_limit"},
		{name: "not allowed model is skipped", cfg: func() FallbackConfig {
			c := cfg()
			c.Steps = []Step{stA, {Account: "claude:work", Model: "fable-5-2"}, stC}
			return c
		}, want: stC, rule: "usage_limit"},
		{name: "same account as now is skipped", cfg: func() FallbackConfig {
			c := cfg()
			c.Steps = []Step{stA, {Account: "claude", Model: "sonnet-5-5"}, stB}
			return c
		}, want: stB, rule: "usage_limit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			chat, conf, cv, n := limited(time.Hour), cfg(), fbCopy, now
			if c.chat != nil {
				chat = c.chat()
			}
			if c.cfg != nil {
				conf = c.cfg()
			}
			if c.copyV != "" {
				cv = c.copyV
			}
			if !c.now.IsZero() {
				n = c.now
			}
			d := Fallback(chat, conf, cv, c.outside, c.limits, c.used, n)
			if d.Move != (c.want != Step{}) || d.To != c.want || d.Rule != c.rule {
				t.Fatalf("got Move=%v To=%v Rule=%q; want To=%v Rule=%q", d.Move, d.To, d.Rule, c.want, c.rule)
			}
			if d.Move && d.IdemKey != key {
				t.Fatalf("IdemKey %q, want %q", d.IdemKey, key)
			}
		})
	}
}

func TestFallbackNotice(t *testing.T) {
	d := Fallback(limited(time.Hour), cfg(), fbCopy, false, nil, nil, fbT0.Add(time.Minute))
	want := "→ Moved to claude:work · opus-5-5 at 09:01\n" +
		"  claude hit its usage limit at 09:00; it resets at 10:00. Step 2 of 3 in Fallback. Shown to you only."
	if d.Notice != want {
		t.Fatalf("notice:\n%s\nwant:\n%s", d.Notice, want)
	}
}

func TestFallbackCurrent(t *testing.T) {
	log := []FallbackEntry{
		{Chat: "orch", From: stA, To: stB, Result: "moved"},
		{Chat: "orch", From: stB, To: stC, Result: "failed: no resume"},
		{Chat: "other", From: stA, To: stC, Result: "moved"},
	}
	// A sub-agent starts on the orchestrator's current step: its last successful move.
	if got := Current("orch", stA, log); got != stB {
		t.Fatalf("Current(orch) = %v, want %v", got, stB)
	}
	if got := Current("never-moved", stA, log); got != stA {
		t.Fatalf("Current(never-moved) = %v, want its start %v", got, stA)
	}
}

func TestAllowedModel(t *testing.T) {
	for _, c := range []struct {
		provider, model string
		ok              bool
	}{
		{"claude", "opus-5-5", true},
		{"claude", "claude-opus-5-5", true},
		{"claude", "opus-5.5", true},
		{"claude", "opus-4-7", true},
		{"claude", "sonnet-5-5", true},
		{"claude", "haiku-5-5", true},
		{"claude", "opus-5-6", false},
		{"claude", "opus-6", false},
		{"claude", "opus-5", false}, // no minor version: could be any 5.x
		{"claude", "claude-opus-5", false},
		{"claude", "claude-opus-6-0", false},
		{"claude", "opus", false}, // an alias can move above the ceiling
		{"claude", "default", false},
		{"claude", "best", false},
		{"claude", "opusplan", false},
		{"claude", "claude-next", false},
		{"claude", "fable-5-2", false},
		{"claude", "claude-fable-5-2", false},
		{"claude", "Fable", false},
		{"claude", "", false},
		{"codex", "gpt-6.2", true},
		{"codex", "fable-5-2", false},
		{"codex", "", false},
		{"gemini", "gemini-3", false},
	} {
		if got := AllowedModel(c.provider, c.model); got != c.ok {
			t.Errorf("AllowedModel(%q, %q) = %v, want %v", c.provider, c.model, got, c.ok)
		}
	}
}

// HandoffParts gives Handoff's text and the number of message blocks in it (plan-r2x Item 2, f-switch/f-handoff).
func TestHandoffPartsCounts(t *testing.T) {
	from := Step{Account: "claude"}
	big := strings.Repeat("x", 3000)
	for _, msgs := range [][]Msg{
		nil,
		{{"user", "a"}, {"assistant", "b"}, {"user", "c"}},
		{{"user", "first task"}, {"assistant", big}, {"user", big}, {"assistant", big}, {"user", "last"}},
	} {
		text, turns := HandoffParts(from, msgs)
		if text != Handoff(from, msgs) {
			t.Fatalf("text differs from Handoff: %.80q", text)
		}
		if want := strings.Count(text, "\nuser: ") + strings.Count(text, "\nassistant: "); turns != want {
			t.Fatalf("turns = %d, want %d (%d msgs)", turns, want, len(msgs))
		}
	}
	if _, turns := HandoffParts(from, []Msg{{"user", "first task"}, {"assistant", big}, {"user", big}, {"assistant", big}, {"user", "last"}}); turns != 4 {
		t.Fatalf("cut handoff: turns = %d, want 4", turns)
	}
}

// qa-R2-K-r1 #5: a step on the default model (no model name) has no trailing slash.
func TestHandoffDefaultModel(t *testing.T) {
	got := Handoff(Step{Account: "claude"}, []Msg{{"user", "hi"}})
	if !strings.HasPrefix(got, "Continued from claude after a usage limit.\n\n") {
		t.Fatalf("head = %q", got)
	}
}

func TestHandoff(t *testing.T) {
	from := Step{Account: "claude", Model: "opus-5-5"}
	head := "Continued from claude/opus-5-5 after a usage limit.\n\n"
	msgs := []Msg{{"user", "fix the build"}, {"assistant", "looking"}, {"user", "and the tests"}, {"assistant", "done"}}
	got := Handoff(from, msgs)
	want := head + "user: fix the build\n\nassistant: looking\n\nuser: and the tests\n\nassistant: done\n"
	if got != want {
		t.Fatalf("all fit:\n%q\nwant\n%q", got, want)
	}

	big := strings.Repeat("x", 3000)
	msgs = []Msg{{"user", "first task"}, {"assistant", big}, {"user", big}, {"assistant", big}, {"user", "last"}}
	got = Handoff(from, msgs)
	if len(got) > HandoffMax {
		t.Fatalf("len %d > %d", len(got), HandoffMax)
	}
	// First message kept, then the newest turns that fit, oldest of them dropped whole.
	want = head + "user: first task\n\n" + "user: " + big + "\n\nassistant: " + big + "\n\nuser: last\n"
	if got != want {
		t.Fatalf("cut:\n%.200q…\nwant\n%.200q…", got, want)
	}
	for _, m := range msgs {
		if strings.Contains(got, m.Text[:1]) && !strings.Contains(got, m.Text) {
			t.Fatalf("message split: %.20q", m.Text)
		}
	}

	// Exactly HandoffMax bytes fit, the blank lines between messages included; one byte more does not.
	fixed := len(head) + len("user: a\n") + 1 + len("assistant: \n")
	exact := []Msg{{"user", "a"}, {"assistant", strings.Repeat("z", HandoffMax-fixed)}}
	if got = Handoff(from, exact); len(got) != HandoffMax {
		t.Fatalf("exact fit: len %d, want %d", len(got), HandoffMax)
	}
	exact[1].Text += "z"
	if got = Handoff(from, exact); got != head+"user: a\n" {
		t.Fatalf("one byte over: len %d, want the last message left out", len(got))
	}

	// A message larger than the whole budget is left out, never cut.
	huge := strings.Repeat("y", HandoffMax)
	got = Handoff(from, []Msg{{"user", huge}, {"assistant", "ok"}})
	if got != head+"assistant: ok\n" {
		t.Fatalf("huge first message: %.200q", got)
	}
}

func TestFallbackFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "fallback.json")
	c, err := LoadFallback(p)
	if err != nil || len(c.Steps) != 0 || c.Consent != nil {
		t.Fatalf("missing file: %+v %v; want empty config", c, err)
	}
	want := cfg()
	want.Chats = map[string][]Step{"c1": {stC}}
	sum, err := SaveFallback(p, want)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v, want 0600", fi.Mode().Perm(), err)
	}
	b, _ := os.ReadFile(p)
	if s := sha256.Sum256(b); sum != hex.EncodeToString(s[:]) {
		t.Fatalf("SaveFallback sum %q is not the file's SHA-256", sum)
	}
	got, err := LoadFallback(p)
	if err != nil || len(got.Steps) != 3 || got.Steps[1] != stB || got.Chats["c1"][0] != stC ||
		got.Consent == nil || !got.Consent.At.Equal(want.Consent.At) || got.Consent.CopyVersion != fbCopy {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "*")); len(left) != 1 {
		t.Fatalf("temp file left: %v", left)
	}
	if err := os.WriteFile(p, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFallback(p); err == nil {
		t.Fatal("bad json: want an error")
	}
}

func TestFallbackLog(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state", "fallback.log")
	e1 := FallbackEntry{At: fbT0, Chat: "c1", From: stA, To: stB, Rule: "usage_limit", ResetAt: fbT0.Add(time.Hour), IdemKey: "c1:r1:1", Result: "moved", RunID: "run-9"}
	e2 := FallbackEntry{At: fbT0, Chat: "c2", From: stA, To: stC, Rule: "usage_limit", IdemKey: "c2:r1:1", Result: "failed: x"}
	for _, e := range []FallbackEntry{e1, e2} {
		if err := AppendFallbackLog(p, e); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"chat":"c1","torn`) // a torn last line is skipped
	f.Close()
	e3 := FallbackEntry{At: fbT0, Chat: "c1", From: stB, To: stC, Rule: "usage_limit", IdemKey: "c1:r2:1", Result: "moved"}
	if err := AppendFallbackLog(p, e3); err != nil { // must start its own line, not join the torn one
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("log mode %v", fi.Mode().Perm())
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"run_id":"run-9"`) {
		t.Fatalf("log line has no run_id: %s", b)
	}
	got, err := ReadFallbackLog(p, "c1")
	if err != nil || len(got) != 2 || got[0].RunID != "run-9" || got[0].To != stB || !got[0].ResetAt.Equal(e1.ResetAt) || got[1].IdemKey != e3.IdemKey {
		t.Fatalf("ReadFallbackLog(c1) = %+v %v", got, err)
	}
	if got, err := ReadFallbackLog(filepath.Join(t.TempDir(), "none.log"), "c1"); err != nil || len(got) != 0 {
		t.Fatalf("missing log: %v %v", got, err)
	}
}

func TestFallbackPaths(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/cfg")
	t.Setenv("XDG_STATE_HOME", "/st")
	if p, err := FallbackPath(); p != "/cfg/tec-h/fallback.json" || err != nil {
		t.Fatalf("FallbackPath = %q %v", p, err)
	}
	if p, err := FallbackLogPath(); p != "/st/tec-h/fallback.log" || err != nil {
		t.Fatalf("FallbackLogPath = %q %v", p, err)
	}
	// No home and no absolute XDG folder: an error, never a path relative to the current folder.
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "rel")
	t.Setenv("XDG_STATE_HOME", "")
	if p, err := FallbackPath(); err == nil {
		t.Fatalf("FallbackPath = %q, want an error", p)
	}
	if p, err := FallbackLogPath(); err == nil {
		t.Fatalf("FallbackLogPath = %q, want an error", p)
	}
}
