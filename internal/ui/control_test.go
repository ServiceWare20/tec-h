package ui

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/control"
	"github.com/ServiceWare20/tec-h/internal/data"
	"github.com/ServiceWare20/tec-h/internal/paths"
)

// R2.U: Fallback settings and consent, rules confirm, modes, header badge, status alarms and meter, the
// tec-h Fallback sender, the Guard-stop append and the Kit view (plan-r20-r2 §R2.U, copy from R2.D).

// ctlEnv points every file tec-h and the agents read at temp folders (SAFETY: never the real HOME).
func ctlEnv(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	for k, v := range map[string]string{"HOME": d + "/h", "XDG_CONFIG_HOME": d + "/c", "XDG_STATE_HOME": d + "/s",
		"XDG_CACHE_HOME": d + "/x", "CLAUDE_CONFIG_DIR": d + "/cc", "CODEX_HOME": d + "/cx"} {
		t.Setenv(k, v)
	}
	stubCheck(t, "") // never runs the real claude/codex auth status
	return d + "/h"
}

// stubCheck makes `tec-h fallback check` print out.
func stubCheck(t *testing.T, out string) {
	old := fallbackCheck
	fallbackCheck = func(w io.Writer) (bool, string, error) { io.WriteString(w, out); return true, "", nil }
	t.Cleanup(func() { fallbackCheck = old })
}

// health is a serve health.extras stand-in.
func health(ex map[string]any) func(context.Context) (map[string]any, error) {
	return func(context.Context) (map[string]any, error) { return ex, nil }
}

func (h *harness) ctlPoll() {
	h.t.Helper()
	h.m.ctl.busy = false
	h.run(h.m.startCtlPoll())
	h.settle()
}

func (h *harness) ctlRun(id string) {
	h.t.Helper()
	cmd, ok := h.m.run(id)
	if !ok {
		h.t.Fatalf("no action %s", id)
	}
	h.run(cmd)
	h.settle()
}

// watched reports whether watch.json's baseline holds file's current hash: tec-h's own write (DECISION R2.W.F1).
func watched(t *testing.T, file string) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var w control.Watch
	wb, err := os.ReadFile(filepath.Join(paths.State(), "watch.json"))
	if err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(wb, &w)
	sum := sha256.Sum256(b)
	if w.Baseline[file] != hex.EncodeToString(sum[:]) {
		t.Errorf("watch.json baseline for %s = %q, want the file's hash", file, w.Baseline[file])
	}
}

func fbFile(t *testing.T) string {
	t.Helper()
	p, err := control.FallbackPath()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestConsentGatesAndSavesCopyVersion(t *testing.T) {
	ctlEnv(t)
	h := newHarness(t, 80, 24, Options{ControlHealth: health(nil)}, mac())
	h.ctlRun("control.fallback")
	h.mustHave("Fallback is off.")
	h.m.ctl.box.cur = rowAction
	h.press("enter")
	h.mustHave("Turn on Fallback")
	h.mustHave("What Fallback does")
	if h.m.ctl.box.cur != -1 {
		t.Fatalf("cursor on a row before both rows are in view: %d", h.m.ctl.box.cur)
	}
	for i := 0; i < 10 && h.m.ctl.box.cur < 0; i++ {
		if _, err := os.Stat(fbFile(t)); err == nil {
			t.Fatal("fallback.json written before the rows were shown")
		}
		h.press("enter")
	}
	h.mustHave("Agree and turn Fallback on")
	h.press("enter")
	h.settle()
	c, err := control.LoadFallback(fbFile(t))
	if err != nil || c.Consent == nil || c.Consent.CopyVersion != copyVersion || !c.Consent.At.Equal(t0) {
		t.Fatalf("consent = %+v, %v; want copy version %s at t0", c.Consent, err, copyVersion)
	}
	watched(t, fbFile(t))
	h.mustNot("Turn on Fallback")
	h.mustHave("Fallback is on")
}

func TestConsentCopyVersionCoversCrossProviderLine(t *testing.T) {
	all := strings.Join(consentLines, "\n")
	if !strings.Contains(all, "earlier turns of the chat are sent to the next provider") {
		t.Errorf("consent copy has no cross-provider line:\n%s", all)
	}
	sum := sha256.Sum256([]byte(all))
	if copyVersion != hex.EncodeToString(sum[:6]) {
		t.Errorf("copy version %q does not hash the copy", copyVersion)
	}
	saved := consentLines[2]
	consentLines[2] += " "
	sum = sha256.Sum256([]byte(strings.Join(consentLines, "\n")))
	consentLines[2] = saved
	if hex.EncodeToString(sum[:6]) == copyVersion {
		t.Error("an edit to the cross-provider line keeps the same copy version")
	}
}

func TestControlFallbackStepsSaveThroughWatch(t *testing.T) {
	ctlEnv(t)
	h := newHarness(t, 120, 40, Options{ControlHealth: health(nil)}, mac())
	h.ctlRun("control.fallback")
	h.mustHave("No steps yet.")
	h.press("enter") // the cursor starts on + Add a step
	h.mustHave("opus-5-5")
	h.mustNot("fable")
	h.press("j", "enter")
	h.settle()
	c, err := control.LoadFallback(fbFile(t))
	if err != nil || len(c.Steps) != 1 || c.Steps[0] != (control.Step{Account: "claude", Model: "claude-opus-5-5"}) {
		t.Fatalf("steps = %+v, %v", c.Steps, err)
	}
	watched(t, fbFile(t))
	h.mustHave("Fallback") // the box stays open after a step save
	if h.m.ctl.box == nil {
		t.Fatal("box closed after a step save")
	}
}

func TestControlFallbackStepStateFromCheck(t *testing.T) {
	ctlEnv(t)
	stubCheck(t, "✓ Step 1   claude, claude-opus-5-5: signed in, model allowed\n✕ Step 2   codex, default: not signed in\n")
	writeFile(t, fbFile(t), `{"steps":[{"account":"claude","model":"claude-opus-5-5"},{"account":"codex","model":"default"}]}`)
	h := newHarness(t, 120, 40, Options{ControlHealth: health(nil)}, mac())
	h.ctlRun("control.fallback")
	h.settle()
	h.mustHave("not signed in: run tec-h setup")
	h.mustHave("ready")
}

func TestControlFallbackTextChanged(t *testing.T) {
	ctlEnv(t)
	writeFile(t, fbFile(t), `{"steps":[],"consent":{"at":"2026-12-01T10:00:00Z","copy_version":"0123456789ab"}}`)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, mac())
	h.ctlPoll()
	h.mustHave("Fallback off: its text changed")
	h.ctlRun("control.fallback")
	h.mustHave("The Fallback text changed in this version of tec-h.")
	h.mustHave("Read it and agree again…")
}

func TestChangedOutsideAlarmAndFallbackOff(t *testing.T) {
	ctlEnv(t)
	p := fbFile(t)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(map[string]any{
		"control": map[string]any{"changed_outside": []string{p + " changed outside tec-h"}}})}, mac())
	h.ctlPoll()
	h.mustHave("fallback.json changed outside tec-h")
	h.ctlRun("control.fallback")
	if !hasWords(h.view(), "✕ fallback.json changed outside tec-h. Fallback is off until you confirm again.") {
		t.Errorf("no outside line:\n%s", h.view())
	}
	h.press("esc")
	h.press("%", "}", "}")
	h.mustHave("changed outside tec-h") // every alarm also lands in Kit › History
}

// t3Chats is a statev2.sqlite with t1's native session id, as T3 keeps it (T4.e).
func t3Chats(t *testing.T, home, thread, native string) {
	t.Helper()
	p := filepath.Join(home, ".t3", "userdata", "statev2.sqlite")
	os.MkdirAll(filepath.Dir(p), 0o700)
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{`create table orchestration_v2_projection_provider_threads (thread_id text, payload_json text)`,
		`insert into orchestration_v2_projection_provider_threads values ('` + thread + `', '{"nativeThreadRef":{"nativeId":"` + native + `"}}')`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBadgeT3HooksGolden(t *testing.T) {
	ctlEnv(t)
	h := newHarness(t, 120, 30, Options{ControlHealth: health(map[string]any{
		"t3hooks": []string{"off t1 /Users/x/.t3/scratch/.claude/settings.json"}})}, mac())
	h.openChat("t1")
	h.ctlPoll()
	h.mustHave("Guard rules not active")
	h.mustHave("~/.t3/scratch/.claude/settings.json sets disableAllHooks")
	golden(t, "b-t3proj", h.view())
}

func TestBadgeT3NeedsHookInSettings(t *testing.T) {
	ctlEnv(t)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, mac())
	h.openChat("t1")
	h.ctlPoll()
	h.mustHave("T3 chats are checked only once the tec-h hook is in Claude's user settings.")
}

// qa-R2-K-r1 #1: the user-level hook as control.HookCommand writes it (R2.P) counts as in use.
func TestBadgeT3HookInSettings(t *testing.T) {
	ctlEnv(t)
	home := t.TempDir()
	cmd := control.HookCommand("/Users/x/go/bin/tec-h", "pre-tool", control.FailClosedIfRules)
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	enc.Encode(map[string]any{"hooks": map[string]any{"PreToolUse": []any{map[string]any{"matcher": "*",
		"hooks": []any{map[string]any{"type": "command", "command": cmd, "timeout": 10}}}}}})
	writeFile(t, filepath.Join(home, ".claude", "settings.json"), b.String())
	h := newHarness(t, 200, 50, Options{Home: home, ControlHealth: health(nil)}, mac())
	h.openChat("t1")
	h.ctlPoll()
	h.mustNot("Guard rules not active")
	h.mustNot("T3 chats are checked only once")
}

func TestMeterNotMeasured(t *testing.T) {
	ctlEnv(t)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, mac())
	h.openChat("t1")
	h.ctlPoll()
	h.mustNot("tokens not measured") // a Claude chat with no reading draws no meter
	h.mustNot(" 0 in")

	h = newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, ownMac(data.Thread{Status: "completed", Provider: "codex"}))
	h.openChat("t1")
	h.ctlPoll()
	h.mustHave("tokens not measured") // Codex has no source
	h.mustNot(" 0 in")
}

// ownRoot is ownMac with chat t1's project in root, so rules.json can live there.
func ownRoot(t *testing.T, provider, root string) *fakeBE {
	f := ownMac(data.Thread{Status: "completed", Provider: provider})
	f.projects[0].Path = root
	f.threads[root] = f.threads[ownScratch]
	return f
}

func TestControlFallbackSenderGolden(t *testing.T) {
	ctlEnv(t)
	lp, _ := control.FallbackLogPath()
	os.MkdirAll(filepath.Dir(lp), 0o700)
	steps := []control.Step{{Account: "claude", Model: "claude-opus-5-5"}, {Account: "claude:work", Model: "claude-opus-5-5"}}
	writeFile(t, fbFile(t), `{"steps":[{"account":"claude","model":"claude-opus-5-5"},{"account":"claude:work","model":"claude-opus-5-5"}]}`)
	if err := control.AppendFallbackLog(lp, control.FallbackEntry{At: t0.Add(-90 * time.Second), Chat: "t1", From: steps[0], To: steps[1],
		Result: "moved", RunID: "r2", ResetAt: t0.Add(3 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	f := ownMac(data.Thread{Status: "completed", Provider: "claude:work"})
	base := f.show
	f.show = func(id string, n int) (data.ThreadState, error) { // the owner's own message after the move stays "you"
		st, err := base(id, n)
		st.Messages = append(st.Messages, data.Message{ID: "m3", Role: "user", RunID: "r3", By: "user", Source: "web", At: t0.Add(-30 * time.Second), Text: "and keep the retries"})
		return st, err
	}
	h := newHarness(t, 120, 40, Options{ControlHealth: health(nil)}, f)
	h.openChat("t1")
	h.ctlPoll()
	if n := strings.Count(h.view(), "tec-h Fallback"); n != 1 {
		t.Errorf("%d messages labelled tec-h Fallback, want 1 (run r2 only)", n)
	}
	h.mustHave("── you · 17:53")
	h.mustHave("claude:work")
	h.mustHave("→ Moved to claude:work")
	h.mustHave("on claude:work since")
	golden(t, "fallback-sender-120", h.view())
}

func TestGuardStopAppendOnlyWhenStopped(t *testing.T) {
	ctlEnv(t)
	home := t.TempDir()
	t3Chats(t, home, "t1", "sess-native-1")
	h := newHarness(t, 200, 50, Options{Home: home, ControlHealth: health(nil)}, mac())
	be := h.m.o.Machines[0]
	stops := filepath.Join(paths.State(), "guard-stops.jsonl")

	h.run(h.m.appendGuardStop(be, "t1", data.StopResult{Refused: true}, "refused"))
	h.run(h.m.appendGuardStop(be, "t1", data.StopResult{Stopped: false, TargetKind: "pid", TargetID: 1}, "failed"))
	h.settle()
	if _, err := os.Stat(stops); err == nil {
		t.Fatal("a stop that did not happen was recorded")
	}
	h.run(h.m.appendGuardStop(be, "t1", data.StopResult{Stopped: true, TargetKind: "pid", TargetID: 4242}, "19 GB with a 16 GB limit; you stopped it in tec-h"))
	h.settle()
	b, err := os.ReadFile(stops)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `"sess-native-1"`) || !strings.Contains(s, "Guard stopped pid 4242: 19 GB with a 16 GB limit") || strings.Count(s, "\n") != 1 {
		t.Errorf("guard-stops.jsonl = %s", s)
	}
}

func TestGuardStopAppendFromTheStopFlow(t *testing.T) {
	clearAgentEnv(t)
	ctlEnv(t)
	home := t.TempDir()
	t3Chats(t, home, "t1", "sess-native-1")
	_, gb := sampleGuardMac(t)
	h := guardHarness(t, 200, 50, Options{Home: home, ControlHealth: health(nil)}, gb)
	h.press("K", "enter")
	h.settle()
	b, _ := os.ReadFile(filepath.Join(paths.State(), "guard-stops.jsonl"))
	if !strings.Contains(string(b), "Guard stopped pid 48213") || !strings.Contains(string(b), "you stopped it in tec-h") {
		t.Errorf("guard-stops.jsonl = %q", b)
	}
}

func TestControlRulesConfirmThroughConfirmRules(t *testing.T) {
	ctlEnv(t)
	root := t.TempDir()
	rules := `{"off":[{"id":"git.push-force","reason":"solo repo"}]}`
	writeFile(t, control.RulesFile(root), rules)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, ownRoot(t, "claude", root))
	h.openChat("t1")
	h.ctlPoll()
	h.mustHave("Guard rules paused: confirm rules.json")
	h.ctlRun("control.rules")
	h.mustHave("Confirm rules for " + filepath.Base(root))
	h.press("enter")
	h.settle()
	if h.m.ctl.box != nil {
		t.Fatalf("box still open: %q", h.m.ctl.box.err)
	}
	b, err := os.ReadFile(filepath.Join(paths.Config(), "rules-confirmed.json"))
	if err != nil || !strings.Contains(string(b), root) {
		t.Fatalf("rules-confirmed.json = %s, %v", b, err)
	}
	watched(t, filepath.Join(paths.Config(), "rules-confirmed.json"))
	h.mustNot("Guard rules paused")
	if n := len(h.m.ctl.hist); n == 0 || !strings.Contains(h.m.ctl.hist[n-1].what, "confirmed") {
		t.Errorf("history = %+v", h.m.ctl.hist)
	}
}

func TestControlRulesConfirmRefusesAChangedFile(t *testing.T) {
	ctlEnv(t)
	root := t.TempDir()
	writeFile(t, control.RulesFile(root), `{"off":[{"id":"git.push-force","reason":"solo repo"}]}`)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, ownRoot(t, "claude", root))
	h.openChat("t1")
	h.ctlPoll()
	h.ctlRun("control.rules")
	writeFile(t, control.RulesFile(root), `{"off":[{"id":"git.push-force","reason":"changed"}]}`)
	h.press("enter")
	h.settle()
	h.mustHave("Couldn't confirm: rules.json changed after it was shown")
	if len(h.m.ctl.hist) != 1 { // only the paused alarm: a failed confirm writes no History row
		t.Errorf("history = %+v", h.m.ctl.hist)
	}
}

func TestControlModesSaveThroughWatch(t *testing.T) {
	ctlEnv(t)
	root := t.TempDir()
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, ownRoot(t, "claude", root))
	h.openChat("t1")
	h.ctlPoll()
	h.ctlRun("control.modes")
	h.mustHave("Medium")
	h.m.ctl.box.cur = rowLevel + 2 // Medium
	h.press("enter")
	h.settle()
	mf, err := control.ReadModes()
	if err != nil {
		t.Fatal(err)
	}
	if len(mf.Chats["t1"]) != 1 || mf.Chats["t1"][0].Skill != "context-saver=medium" || len(mf.Projects) != 0 {
		t.Fatalf("modes.json = %+v, want medium under Chats[t1] only (scope: this chat)", mf)
	}
	watched(t, filepath.Join(paths.Config(), "modes.json"))
	h.m.ctl.box.cur = rowLevel + 4 // Aggressive
	h.press("enter")
	h.mustHave("Aggressive needs a symbol reader; it is not available yet.")
}

// modesPicker opens the mode picker on own chat t1 in root, with modes.json holding js ("" = none).
func modesPicker(t *testing.T, w, ht int, js string) (*harness, string) {
	ctlEnv(t)
	root := t.TempDir()
	if js != "" {
		writeFile(t, filepath.Join(paths.Config(), "modes.json"), js)
	}
	h := newHarness(t, w, ht, Options{ControlHealth: health(nil)}, ownRoot(t, "claude", root))
	h.openChat("t1")
	h.ctlPoll()
	h.ctlRun("control.modes")
	return h, root
}

func modesEnterAt(h *harness, row int) {
	h.m.ctl.box.cur = row
	h.press("enter")
	h.settle()
}

func savedSkills(t *testing.T, ms []control.Mode) []string {
	t.Helper()
	var out []string
	for _, md := range ms {
		out = append(out, md.Skill)
	}
	return out
}

func TestControlModesCustomToggle(t *testing.T) {
	h, _ := modesPicker(t, 200, 50, `{"chats":{"t1":[{"skill":"context-saver=lite","scope":"chat"}]}}`)
	step := func(row int, want, flash string) {
		t.Helper()
		modesEnterAt(h, row)
		mf, err := control.ReadModes()
		if err != nil {
			t.Fatal(err)
		}
		if got := savedSkills(t, mf.Chats["t1"]); len(got) != 1 || got[0] != want || len(mf.Projects) != 0 {
			t.Fatalf("modes.json = %+v, want only %q under Chats[t1]", mf, want)
		}
		h.mustHave(flash)
	}
	step(rowLevel+5, "context-saver=custom:terse,core-first", "Context saver: Custom")
	h.mustHave("2 on: Terse replies, CORE first")
	h.mustHave("Head and tail")
	step(rowTech+9, "context-saver=custom:terse,core-first,head-tail", "Head and tail on, this chat")
	step(rowTech+0, "context-saver=custom:core-first,head-tail", "Terse replies off, this chat")
	h.m.ctl.box.cur = rowTech + 7 // Short reports: report-length line
	h.mustHave("When more than one report length is on, the shortest applies.")
	h.mustHave("enter on/off")
}

// code-check-R2TM-U-r1 #1: enter on Custom while Custom is on keeps the set.
func TestControlModesCustomReenterKeepsSet(t *testing.T) {
	h, _ := modesPicker(t, 200, 50, `{"chats":{"t1":[{"skill":"context-saver=custom:terse,head-tail","scope":"chat"}]}}`)
	modesEnterAt(h, rowLevel+5)
	mf, _ := control.ReadModes()
	if got := savedSkills(t, mf.Chats["t1"]); len(got) != 1 || got[0] != "context-saver=custom:terse,head-tail" {
		t.Fatalf("Chats[t1] = %v, want custom:terse,head-tail kept", got)
	}
}

// code-check-R2TM-U-r1 #2: a second toggle before the first save is read back keeps the first.
func TestControlModesQuickTogglesKeepBoth(t *testing.T) {
	h, _ := modesPicker(t, 200, 50, `{"chats":{"t1":[{"skill":"context-saver=custom:terse","scope":"chat"}]}}`)
	h.m.ctl.box.cur = rowTech + 1 // CORE first on
	a := h.m.modesEnter()
	h.m.ctl.box.cur = rowTech + 9 // Head and tail on, from the same stale snapshot
	b := h.m.modesEnter()
	a()
	b()
	mf, _ := control.ReadModes()
	if got := savedSkills(t, mf.Chats["t1"]); len(got) != 1 || got[0] != "context-saver=custom:terse,core-first,head-tail" {
		t.Fatalf("Chats[t1] = %v, want both toggles kept", got)
	}
}

// code-check-R2TM-U-r1 #3: a technique row left under the cursor after the level moved off Custom does nothing.
func TestControlModesTechRowNotCustomNoop(t *testing.T) {
	h, _ := modesPicker(t, 200, 50, `{"chats":{"t1":[{"skill":"context-saver=medium","scope":"chat"}]}}`)
	modesEnterAt(h, rowTech+9)
	mf, _ := control.ReadModes()
	if got := savedSkills(t, mf.Chats["t1"]); len(got) != 1 || got[0] != "context-saver=medium" {
		t.Fatalf("Chats[t1] = %v, want medium unchanged", got)
	}
}

// code-check-R2TM-U-r2 #1: the screen still shows Custom, but modes.json moved to Medium: a toggle saves nothing.
func TestControlModesTechToggleFileNotCustom(t *testing.T) {
	h, _ := modesPicker(t, 200, 50, `{"chats":{"t1":[{"skill":"context-saver=custom:terse","scope":"chat"}]}}`)
	js := `{"chats":{"t1":[{"skill":"context-saver=medium","scope":"chat"}]}}`
	writeFile(t, filepath.Join(paths.Config(), "modes.json"), js)
	modesEnterAt(h, rowTech+9)
	if b, _ := os.ReadFile(filepath.Join(paths.Config(), "modes.json")); string(b) != js {
		t.Fatalf("modes.json = %s, want Medium untouched", b)
	}
	if lv := h.m.saverLevel(); lv != "Medium" {
		t.Fatalf("saverLevel = %q, want Medium after the refresh", lv)
	}
}

func TestControlModesCustomSymbolFlash(t *testing.T) {
	js := `{"chats":{"t1":[{"skill":"context-saver=custom:terse","scope":"chat"}]}}`
	h, _ := modesPicker(t, 200, 50, js)
	modesEnterAt(h, rowTech+12)
	h.mustHave("Read by symbol needs a symbol reader; it is not available yet.")
	if mf, _ := control.ReadModes(); savedSkills(t, mf.Chats["t1"])[0] != "context-saver=custom:terse" {
		t.Fatalf("modes.json changed: %+v", mf)
	}
}

func TestControlModesAuto(t *testing.T) {
	h, _ := modesPicker(t, 200, 50, "")
	modesEnterAt(h, rowLevel+6)
	mf, _ := control.ReadModes()
	if got := savedSkills(t, mf.Chats["t1"]); len(got) != 1 || got[0] != "context-saver=auto" {
		t.Fatalf("Chats[t1] = %v, want context-saver=auto", got)
	}
	h.mustHave("Context saver: Auto")
	h.mustHave("Context saver picks: <names, or none>")
	if lv := h.m.saverLevel(); lv != "Auto" {
		t.Fatalf("saverLevel = %q, want Auto", lv)
	}
}

func TestControlModesCustomProject(t *testing.T) {
	h, root := modesPicker(t, 200, 50, "")
	h.m.boxTab()
	h.m.boxTab() // this project
	modesEnterAt(h, rowLevel+5)
	mf, _ := control.ReadModes()
	if got := savedSkills(t, mf.Projects[root]); len(got) != 1 || got[0] != "context-saver=custom:" || len(mf.Chats["t1"]) != 0 {
		t.Fatalf("modes.json = %+v, want custom: (Off's empty set) under Projects[root] only", mf)
	}
	h.mustHave("nothing on, same as Off")
	if lv := h.m.saverLevel(); lv != "Custom" {
		t.Fatalf("saverLevel = %q, want Custom", lv)
	}
	modesEnterAt(h, rowTech+0)
	mf, _ = control.ReadModes()
	if got := savedSkills(t, mf.Projects[root]); len(got) != 1 || got[0] != "context-saver=custom:terse" {
		t.Fatalf("Projects[root] = %v, want custom:terse", got)
	}
	h.mustHave("Terse replies on, this project")
}

// DESIGN-modes E10: at 80 × 24 the switch view keeps every technique and Auto reachable by j/k, no scroll.
func TestControlModesSwitchView(t *testing.T) {
	h, _ := modesPicker(t, 80, 24, `{"chats":{"t1":[{"skill":"context-saver=custom:terse,core-first","scope":"chat"}]}}`)
	h.m.ctl.box.cur = rowLevel + 5
	for i := 0; i < 14; i++ {
		h.press("j")
	}
	if h.m.ctl.box.cur != rowLevel+6 {
		t.Fatalf("after 14 j: cur = %d, want Auto (%d)", h.m.ctl.box.cur, rowLevel+6)
	}
	h.mustHave("picked per task, named in one line")
	h.mustHave("tab this chat")
	h.mustNot("Applies to")
	for i := 0; i < 14; i++ {
		h.press("k")
	}
	if h.m.ctl.box.cur != rowLevel+5 {
		t.Fatalf("after 14 k: cur = %d, want Custom (%d)", h.m.ctl.box.cur, rowLevel+5)
	}
	h.mustHave("2 on: Terse replies, CORE first")
}

func TestKitSaverCustomNoEstimate(t *testing.T) {
	k := control.Kit{Measured: true, Saver: []control.SaverRow{
		{Level: "custom", Role: "engineer", Runs: 4, MedianTokens: 233000, Rounds: 3, MustFix: 2},
		{Level: "off", Role: "engineer", Runs: 6, MedianTokens: 412000, Rounds: 4, MustFix: 5}}}
	h := kitOpen(t, 200, 50, 1, &kitMsg{kit: k}, nil)
	h.mustHave("Custom · engineer: 233k a run, 44% under Off")
	h.mustNot("is still an estimate")
}

func TestKitViewsAndEmptyStates(t *testing.T) {
	ctlEnv(t)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil), Home: t.TempDir()}, mac())
	h.press("%")
	h.settle()
	if h.m.views.Tab != "kit" {
		t.Fatalf("view %q", h.m.views.Tab)
	}
	h.mustHave("Loaded")
	h.mustHave("No chats on claude in the last 30 days.")
	h.press("}")
	h.mustHave("No runs in the last 7 days.")
	h.press("}")
	h.mustHave("Nothing in History yet.")
	h.press("f")
	if h.m.ctl.box == nil || h.m.ctl.box.kind != "fallback" {
		t.Fatal("f in Kit did not open Fallback settings")
	}
}

// ---- R2.U.F1 (code-check-R2-U-r1) ----

const binLine = "2026-12-09T17:40:00+02:00 tec-h binary changed: 9f2c41d0aaaa → 41aa0e6cbbbb"

func TestControlBinaryConfirm(t *testing.T) {
	ctlEnv(t)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(map[string]any{
		"control": map[string]any{"binary": binLine, "confirm_binary": true}})}, mac())
	h.ctlPoll()
	h.mustHave("tec-h changed while a chat was running: was this you?")
	h.mustHave("was 9f2c41d0   now 41aa0e6c")
	h.mustHave("No: keep the alarm")
	h.mustHave("Either way it stays in Kit › History.")
	h.press("enter") // nothing chosen yet: enter answers nothing
	if h.m.ctl.box == nil || h.m.ctl.binAck != "" {
		t.Fatal("enter with no row chosen answered the binary confirm")
	}
	h.press("j") // the first move lands on "No: keep the alarm" (code-check-R2-U-r3 #1)
	if h.m.ctl.box.cur != 1 {
		t.Fatalf("first j from no row: cur %d, want 1 (No)", h.m.ctl.box.cur)
	}
	h.press("k", "enter") // Yes, I updated or rebuilt it
	h.mustNot("was this you?")
	h.mustNot("tec-h changed while a chat was running")
	h.ctlPoll()
	h.mustNot("was this you?") // asked once per change
	h.press("%", "}", "}")
	h.mustHave("binary changed (9f2c41d0 → 41aa0e6c)")
	h.mustHave("You said you updated or rebuilt tec-h")
}

func TestControlBinaryNoKeepsTheAlarm(t *testing.T) {
	ctlEnv(t)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(map[string]any{
		"control": map[string]any{"binary": binLine, "confirm_binary": true}})}, mac())
	h.ctlPoll()
	h.press("j", "j", "enter")
	h.mustNot("was this you?")
	h.mustHave("tec-h changed while a chat was running")
}

func TestControlBinaryInfoOnlyInHistory(t *testing.T) {
	ctlEnv(t)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(map[string]any{
		"control": map[string]any{"binary": binLine}})}, mac())
	h.ctlPoll()
	h.mustNot("was this you?")
	h.mustNot("tec-h changed while")
	h.press("%", "}", "}")
	h.mustHave("binary changed (9f2c41d0 → 41aa0e6c)")
}

func TestChangedOutsideStepEditDropsConsent(t *testing.T) {
	ctlEnv(t)
	p := fbFile(t)
	writeFile(t, p, `{"steps":[{"account":"claude","model":"claude-opus-5-5"},{"account":"codex","model":"default"}],"consent":{"at":"2026-12-01T10:00:00Z","copy_version":"`+copyVersion+`"}}`)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(map[string]any{
		"control": map[string]any{"changed_outside": []string{p + " changed outside tec-h"}}})}, mac())
	h.ctlPoll()
	h.ctlRun("control.fallback")
	h.m.ctl.box.cur = 1
	h.press("x")
	h.settle()
	c, err := control.LoadFallback(p)
	if err != nil || len(c.Steps) != 1 || c.Consent != nil {
		t.Fatalf("after x: steps %+v consent %+v, %v; want 1 step and no consent", c.Steps, c.Consent, err)
	}
	watched(t, p)
}

func TestControlModesT3NativeKey(t *testing.T) {
	ctlEnv(t)
	home := t.TempDir()
	t3Chats(t, home, "t1", "sess-native-1")
	h := newHarness(t, 200, 50, Options{Home: home, ControlHealth: health(nil)}, mac())
	h.openChat("t1")
	h.ctlPoll()
	h.ctlRun("control.modes")
	h.m.ctl.box.cur = rowLevel + 1 // Lite
	h.press("enter")
	h.settle()
	mf, err := control.ReadModes()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := mf.Chats["t1"]; ok || len(mf.Chats["sess-native-1"]) != 1 || mf.Chats["sess-native-1"][0].Skill != "context-saver=lite" {
		t.Fatalf("modes.json chats = %+v, want Lite under the native session id only", mf.Chats)
	}
}

func TestControlChatOverride(t *testing.T) {
	ctlEnv(t)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, mac())
	h.openChat("t1")
	h.ctlPoll()
	h.ctlRun("control.fallback")
	h.m.ctl.box.cur = rowChat
	h.press("enter")
	h.mustHave("codex")
	h.m.ctl.box.cur = rowCand + 1 // claude · sonnet-5-5
	h.press("enter")
	h.settle()
	c, err := control.LoadFallback(fbFile(t))
	want := []control.Step{{Account: "claude", Model: "claude-sonnet-5-5"}}
	if err != nil || len(c.Steps) != 0 || len(c.Chats["t1"]) != 1 || c.Chats["t1"][0] != want[0] {
		t.Fatalf("fallback.json = %+v, %v; want Chats[t1] = %v and no default steps", c, err, want)
	}
	watched(t, fbFile(t))
	h.mustHave("T3 CLI Availability: claude · sonnet-5-5")
	h.m.ctl.box.cur = rowChat
	h.press("enter")
	h.m.ctl.box.cur = rowChatClear
	h.press("enter")
	h.settle()
	if c, _ := control.LoadFallback(fbFile(t)); len(c.Chats) != 0 {
		t.Fatalf("override kept: %+v", c.Chats)
	}
	h.mustHave("T3 CLI Availability: uses the steps above")
}

func TestControlRulesConfirmedFileBroken(t *testing.T) {
	ctlEnv(t)
	root := t.TempDir()
	writeFile(t, control.RulesFile(root), `{"block":[{"id":"no-deploy","prefix":["make","deploy"],"reason":"deploys go through CI"}]}`)
	writeFile(t, filepath.Join(paths.Config(), "rules-confirmed.json"), `{not json`)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, ownRoot(t, "claude", root))
	h.openChat("t1")
	h.ctlPoll()
	h.mustHave("rules-confirmed.json: ")
	h.mustHave("fix it")
	// qa-R2X-Q1-r1 should #2: at 80 columns the short alarm names the broken file
	n := newHarness(t, 80, 24, Options{ControlHealth: health(nil)}, ownRoot(t, "claude", root))
	n.openChat("t1")
	n.ctlPoll()
	n.mustHave("rules-confirmed.json broken")
	n.mustNot("rules.json broken")
}

// qa-R2-K-r1 #2: a rules.json that does not parse offers no confirm.
func TestControlRulesBrokenOffersNoConfirm(t *testing.T) {
	ctlEnv(t)
	root := t.TempDir()
	writeFile(t, control.RulesFile(root), `{"off":[{"id":"git.push-force","reason":"solo repo"}]}`)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, ownRoot(t, "claude", root))
	h.openChat("t1")
	h.ctlPoll()
	h.ctlRun("control.rules")
	h.press("enter")
	h.settle()
	writeFile(t, control.RulesFile(root), "{\n  \"off\": [\n")
	h.ctlPoll()
	h.ctlRun("control.rules")
	if !hasWords(h.view(), "rules.json does not read cleanly: line 2:") { // words, so the temp path's length can't break it
		t.Errorf("no parse error line:\n%s", h.view())
	}
	h.mustNot("Confirm these rules")
	before := len(h.m.ctl.hist)
	h.press("enter") // a bare enter, as the box opens (code-check-R2-U-r4 #1)
	h.settle()
	if h.m.ctl.box != nil || len(h.m.ctl.hist) != before {
		t.Fatalf("broken file: box %v, history %+v", h.m.ctl.box, h.m.ctl.hist)
	}
	b, _ := os.ReadFile(filepath.Join(paths.Config(), "rules-confirmed.json"))
	if s := sha256.Sum256([]byte("{\n  \"off\": [\n")); strings.Contains(string(b), hex.EncodeToString(s[:])) {
		t.Fatal("the broken file's hash was confirmed")
	}
}

// A replaced confirmed copy gives no diff base; the hash on record means it is not a first sight either
// (qa-R2-K-r1 #3), so the box says the earlier copy was not kept.
func TestControlRulesTamperedBaseIsNotDiffed(t *testing.T) {
	ctlEnv(t)
	root := t.TempDir()
	writeFile(t, control.RulesFile(root), `{"off":[{"id":"git.push-force","reason":"solo repo"}]}`)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, ownRoot(t, "claude", root))
	h.openChat("t1")
	h.ctlPoll()
	h.ctlRun("control.rules")
	h.press("enter")
	h.settle()
	ms, _ := filepath.Glob(filepath.Join(paths.State(), "rules-seen", "*.json"))
	if len(ms) != 1 {
		t.Fatalf("rules-seen = %v", ms)
	}
	writeFile(t, ms[0], `{"off":[{"id":"git.push-force","reason":"solo repo"}, {"id":"git.reset-hard","reason":"x"}]}`) // a replaced copy
	writeFile(t, control.RulesFile(root), `{"off":[{"id":"git.push-force","reason":"solo repo"},{"id":"git.reset-hard","reason":"x"}]}`)
	h.ctlPoll()
	h.ctlRun("control.rules")
	if !hasWords(h.view(), "changed since tec-h last trusted it") || !hasWords(h.view(), "(earlier copy not kept)") {
		t.Errorf("no untracked-change copy:\n%s", h.view())
	}
	h.mustNot("First time tec-h sees")
	h.mustNot("changed since you confirmed it")
}

func TestControlBlockedByPausedRules(t *testing.T) {
	ctlEnv(t)
	root := t.TempDir()
	lp, _ := control.GuardLogPath()
	writeFile(t, lp, `{"ts":"`+t0.Add(-30*time.Second).Format(time.RFC3339)+`","chat":"t1","tool":"Bash","root":"`+root+`","rule":"tec-h.rules-unconfirmed","decision":"deny"}`+"\n")
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, ownRoot(t, "claude", root))
	h.openChat("t1")
	h.ctlPoll()
	h.mustHave("✕ Guard rules blocked Bash")
	h.mustHave("rules.json changed since you last confirmed it; confirm it in tec-h")
	h.mustHave("Guard rules are paused in " + filepath.Base(root) + ": shell commands and edits wait for you.")
}

func TestControlRulesDiffRemovalsFirst(t *testing.T) {
	got := lineDiff([]string{"a", "old", "c"}, []string{"a", "new", "c"})
	want := [][2]string{{" ", "a"}, {"-", "old"}, {"+", "new"}, {" ", "c"}}
	if len(got) != len(want) {
		t.Fatalf("diff = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("diff = %v, want %v", got, want)
		}
	}
}

// Kit's m and a shadow machine.next and the account keys only inside Kit (DECISION Q2 option A).
func TestKitShadowKeysOnlyInKit(t *testing.T) {
	ctlEnv(t)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil), Home: t.TempDir()}, ownRoot(t, "claude", t.TempDir()))
	h.openChat("t1")
	h.ctlPoll()
	h.press("%")
	h.settle()
	h.press("m")
	h.settle()
	if h.m.ctl.box == nil || h.m.ctl.box.kind != "modes" {
		t.Fatal("m in Kit did not open the mode picker")
	}
	h.press("esc")
	h.press("!")
	h.press("m")
	if h.m.ctl.box != nil {
		t.Fatal("m outside Kit opened a box")
	}
}

func TestKitAccountAndHistoryFilter(t *testing.T) {
	ctlEnv(t)
	writeFile(t, filepath.Join(paths.Config(), "accounts.json"), `[{"label":"work","provider":"claude","dir":"`+filepath.Join(paths.Config(), "accounts", "work")+`"}]`)
	writeFile(t, fbFile(t), `{"steps":[{"account":"claude","model":"claude-opus-5-5"},{"account":"claude:work","model":"claude-opus-5-5"}]}`)
	fbLog(t, control.FallbackEntry{At: t0.Add(-2 * time.Hour), Chat: "t1", From: sClaude, To: sWork, Result: "moved"},
		control.FallbackEntry{At: t0.Add(-time.Hour), Chat: "t1", From: sWork, To: sClaude, Result: "failed: codex login status failed"})
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil), Home: t.TempDir()}, mac())
	h.ctlPoll()
	h.press("%")
	h.settle()
	h.press("a")
	h.settle()
	if h.m.kitAcct() != "claude:work" {
		t.Fatalf("a in Kit: account %q, want claude:work", h.m.kitAcct())
	}
	h.mustHave("No chats on claude:work in the last 30 days.")
	h.press("}", "}", "/")
	h.typeText("login")
	h.press("enter")
	h.mustHave("/ login")
	h.mustHave("codex login status")
	h.mustNot("claude → claude:work")
	h.press("esc")
	h.mustHave("claude → claude:work")
}

// code-check-R2-U-r2 #1: a key meant for the composer never answers the binary confirm.
func TestControlBinaryNotWhileTyping(t *testing.T) {
	ctlEnv(t)
	f := mac()
	h := newHarness(t, 200, 50, Options{ControlHealth: health(map[string]any{
		"control": map[string]any{"binary": binLine, "confirm_binary": true}})}, f)
	h.openChat("t1")
	h.press("i")
	h.typeText("hel")
	h.ctlPoll()
	h.typeText("lo")
	h.press("enter")
	h.settle()
	if h.m.ctl.binAck != "" || h.m.ctl.box != nil {
		t.Fatalf("typing answered or opened the confirm: ack %q, box %v", h.m.ctl.binAck, h.m.ctl.box)
	}
	if len(f.sends) != 1 || f.sends[0] != "hello" {
		t.Fatalf("sends = %q, want [hello]", f.sends)
	}
	h.mustHave("tec-h changed while a chat was running")
	h.press("esc")
	h.ctlPoll() // outside typing the next poll asks, with no row chosen
	h.mustHave("was this you?")
	h.press("enter")
	if h.m.ctl.binAck != "" {
		t.Fatal("enter with no row chosen said yes")
	}
}

// r2 #2: an outside write the last poll did not see still loses its consent on a step edit.
func TestFallbackOutsideUnseenDropsConsent(t *testing.T) {
	ctlEnv(t)
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, mac())
	h.ctlPoll()
	h.ctlRun("control.fallback")
	writeFile(t, fbFile(t), `{"steps":[{"account":"claude","model":"claude-opus-5-5"},{"account":"codex","model":"default"}],"consent":{"at":"2026-12-01T10:00:00Z","copy_version":"`+copyVersion+`"}}`)
	h.ctlPoll()
	if h.m.fbState() == "outside" {
		t.Fatal("fixture: the poll already reports outside")
	}
	h.m.ctl.box.cur = 1
	h.press("x")
	h.settle()
	c, err := control.LoadFallback(fbFile(t))
	if err != nil || len(c.Steps) != 1 || c.Consent != nil {
		t.Fatalf("steps %+v consent %+v, %v; want 1 step and no consent", c.Steps, c.Consent, err)
	}
}

// r2 #3: an unreadable rules-confirmed.json is not "rules.json changed".
func TestControlBlockedRulesConfirmedUnreadable(t *testing.T) {
	ctlEnv(t)
	root := t.TempDir()
	lp, _ := control.GuardLogPath()
	b, _ := json.Marshal(map[string]any{"ts": t0.Add(-30 * time.Second).Format(time.RFC3339), "chat": "t1", "tool": "Bash", "root": root,
		"rule": "tec-h.rules-unconfirmed", "decision": "deny", "reason": "Guard rules could not read rules-confirmed.json: unexpected end of JSON input"})
	writeFile(t, lp, string(b)+"\n")
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, ownRoot(t, "claude", root))
	h.openChat("t1")
	h.ctlPoll()
	h.mustHave("Guard rules could not read rules-confirmed.json: unexpected end of JSON input")
	h.mustHave("Until rules-confirmed.json reads cleanly")
	h.mustNot("changed since you last confirmed it")
}

// r2 #4: a level that costs more than Off says so, never "-n% under Off".
func TestKitSaverOverOff(t *testing.T) {
	k := control.Kit{Measured: true, Saver: []control.SaverRow{
		{Level: "Medium", Role: "engineer", Runs: 3, MedianTokens: 500000, Rounds: 2, MustFix: 1},
		{Level: "off", Role: "engineer", Runs: 3, MedianTokens: 400000, Rounds: 2, MustFix: 1}}}
	h := kitOpen(t, 200, 50, 1, &kitMsg{kit: k}, nil)
	h.mustHave("Medium · engineer: 500k a run, 25% over Off")
	h.mustNot("under Off")
}

// R2.X review focus 5: health and logs from an older serve carry none of the item-2 fields, so each state keeps
// its earlier wording, never a zero time or an empty arrow.
func TestControlR2XOlderServeWording(t *testing.T) {
	h := ownChat(t, 200, 50, "codex", map[string]any{"stuck": []string{"t1"}, "root_changed": []string{"t1"}}, func(string, string) {
		writeFile(t, fbFile(t), "{"+gSteps+"}")
		fbLog(t, control.FallbackEntry{At: t0.Add(-90 * time.Second), Chat: "t1", From: sWork, To: sCodex, Result: "moved", RunID: "r2"})
	})
	h.mustWords("this chat's first message and the last turns.")
	h.mustWords("It hit its limit 1 min ago")
	h.mustNot("0.0 KB")
	h.mustHave("now come from a different folder")
	_, o := gHome(t)
	b := newHarness(t, 200, 50, ctlExtras(o, map[string]any{"binary": binLine, "confirm_binary": true}), mac())
	b.ctlPoll()
	if !hasWords(b.view(), "while a chat had a turn running.") { // words: the binary's path length moves the wrap
		t.Errorf("binary confirm names a chat:\n%s", b.view())
	}
	k := kitOpen(t, 200, 50, 1, &kitMsg{kit: control.Kit{Measured: true, Skipped: 2}}, nil)
	k.mustHave("Can't read 2 transcripts. Their runs show as not measured")
	c := fbBox(t, 200, 50, "{"+gSteps+","+gConsent+`0123456789ab"}}`, nil)
	c.m.ctl.box.cur = rowAction
	c.press("enter")
	c.mustHave("Fallback is off until you agree again.")
	c.mustNot("What changed")
}

// code-check-R2X-FHK-r1 should #3: a stopped learning pass shows its error in Kit, not a normal view.
func TestKitShowsLearnError(t *testing.T) {
	h := kitOpen(t, 200, 50, 0, &kitMsg{kit: gKit, items: gItems, props: 1, learnErr: "rejected.json: unexpected end of JSON input"}, nil)
	h.mustHave("Couldn't check for skill proposals: rejected.json: unexpected end of JSON input.")
}

// code-check-R2X-D-r1 should #2: serve also lists a no_step wait as stuck after 2 min; a known wait stays f-wait.
func TestControlR2XKnownWaitIsNotStuck(t *testing.T) {
	h := ownChat(t, 200, 50, "claude", map[string]any{"stuck": []string{"t1"},
		"waiting": []map[string]any{{"chat": "t1", "since": t0.Add(-5 * time.Minute), "rule": "no_step"}}}, nil)
	h.mustWords("No Fallback step is free, so this chat waits until the limit resets.")
	h.mustNot("Fallback did not move this chat")
	h.mustNot("Fallback stuck")
}

func TestControlR2XWaitWithoutReset(t *testing.T) {
	h := ownChat(t, 200, 50, "claude", map[string]any{"waiting": []map[string]any{{"chat": "t1", "since": t0.Add(-4 * time.Minute), "rule": "no_step"}}}, nil)
	h.mustWords("claude hit its usage limit at 17:49. No Fallback step is free, so this chat waits until the limit resets.")
	h.mustNot("resets at")
}

func TestControlR2XRootMovesFromHealth(t *testing.T) {
	var home string
	h := ownChat(t, 200, 50, "claude", nil, func(hm, _ string) { home = hm })
	h.m.o.ControlHealth = health(map[string]any{"control": map[string]any{"root_changed": []string{"t1"},
		"root_moves": []map[string]any{{"chat": "t1", "from": filepath.Join(home, "code", "a"), "to": filepath.Join(home, "code", "b")}}}})
	h.ctlPoll()
	h.mustHave("Guard rules now come from ~/code/b (was ~/code/a)")
}

// Q5: Agree keeps the text agreed to, so a later version can list what changed.
func TestControlConsentKeepsText(t *testing.T) {
	h := fbBox(t, 200, 50, "{"+gSteps+"}", nil)
	consentEnd(h)
	h.press("enter")
	h.settle()
	c, err := control.LoadFallback(fbFile(t))
	if err != nil || c.Consent == nil || strings.Join(c.Consent.Text, "\n") != strings.Join(consentLines, "\n") {
		t.Fatalf("consent = %+v, %v", c.Consent, err)
	}
}

// X.H: RulesStatus counts an unparseable rules.json as a first sight (the hook denies it), but the box still
// shows the broken-file state, never the first-time wording (qa-R2-K-r1 #3).
func TestReadRulesBrokenFirstSight(t *testing.T) {
	ctlEnv(t)
	root := t.TempDir()
	writeFile(t, control.RulesFile(root), "{\n  \"off\": [\n")
	if r := readRules(root); !r.paused || r.broken == "" {
		t.Fatalf("readRules = paused %v broken %q", r.paused, r.broken)
	}
	h := newHarness(t, 200, 50, Options{ControlHealth: health(nil)}, ownRoot(t, "claude", root))
	h.openChat("t1")
	h.ctlPoll()
	h.ctlRun("control.rules")
	if !hasWords(h.view(), "rules.json does not read cleanly: line 2:") {
		t.Errorf("no broken-file state:\n%s", h.view())
	}
	h.mustNot("First time tec-h sees")
	h.mustNot("Confirm these rules")
}

// X.H: an unreadable rules-confirmed.json marks the rules broken, not paused (the hook denies on it too).
func TestReadRulesConfirmedUnparseable(t *testing.T) {
	ctlEnv(t)
	root := t.TempDir()
	writeFile(t, control.RulesFile(root), `{"off":[{"id":"git.push-force","reason":"solo repo"}]}`)
	writeFile(t, filepath.Join(paths.Config(), "rules-confirmed.json"), `{not json`)
	if r := readRules(root); r.paused || !strings.HasPrefix(r.broken, "rules-confirmed.json: ") {
		t.Fatalf("readRules = paused %v broken %q", r.paused, r.broken)
	}
}
