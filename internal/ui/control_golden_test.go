package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/control"
	"github.com/ServiceWare20/tec-h/internal/paths"
)

// One golden per drawn R2 state (plan §R2.U Check, design-check-R2U-built-r1 #16), named as the R2.D frames in
// research/r2-design-notes.md: every state at 80×24, the boxes also at 120×40.

type gstate struct {
	name string
	box  bool
	run  func(t *testing.T, w, ht int) *harness
}

// gHome is ctlEnv with Options.Home on its HOME, so paths under it draw as ~/… in every run.
func gHome(t *testing.T) (string, Options) {
	home := ctlEnv(t)
	os.MkdirAll(home, 0o700)
	return home, Options{Home: home, ControlHealth: health(nil)}
}

func ctlExtras(o Options, ctl map[string]any) Options {
	o.ControlHealth = health(map[string]any{"control": ctl})
	return o
}

// gRoot is the billing-api project under home, chat t1 its own Claude chat.
func gRoot(t *testing.T, home string) (string, *fakeBE) {
	root := filepath.Join(home, "code", "billing-api")
	os.MkdirAll(root, 0o700)
	return root, ownRoot(t, "claude", root)
}

func touch(t *testing.T, p string, at time.Time) {
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

// readOnlyConfig makes tec-h's config dir unwritable, so the next save fails as a full disk would.
func readOnlyConfig(t *testing.T) {
	d := paths.Config()
	os.MkdirAll(d, 0o700)
	os.Chmod(d, 0o500)
	t.Cleanup(func() { os.Chmod(d, 0o700) })
}

func denyLine(t *testing.T, at time.Time, tool, root, rule, reason string) {
	lp, _ := control.GuardLogPath()
	b, _ := json.Marshal(map[string]any{"ts": at.Format(time.RFC3339), "chat": "t1", "tool": tool, "root": root, "rule": rule, "decision": "deny", "reason": reason})
	writeFile(t, lp, string(b)+"\n")
}

func fbLog(t *testing.T, es ...control.FallbackEntry) {
	lp, _ := control.FallbackLogPath()
	os.MkdirAll(filepath.Dir(lp), 0o700)
	for _, e := range es {
		if err := control.AppendFallbackLog(lp, e); err != nil {
			t.Fatal(err)
		}
	}
}

const (
	gSteps   = `"steps":[{"account":"claude","model":"claude-opus-5-5"},{"account":"claude:work","model":"claude-opus-5-5"},{"account":"codex","model":"default"}]`
	gConsent = `"consent":{"at":"2026-12-01T10:00:00Z","copy_version":"`
)

var (
	sClaude = control.Step{Account: "claude", Model: "claude-opus-5-5"}
	sWork   = control.Step{Account: "claude:work", Model: "claude-opus-5-5"}
	sCodex  = control.Step{Account: "codex", Model: "default"}
)

// fbBox opens Fallback settings on t1 with fallback.json cfg ("" = none).
func fbBox(t *testing.T, w, ht int, cfg string, ctl map[string]any) *harness {
	_, o := gHome(t)
	if cfg != "" {
		writeFile(t, fbFile(t), cfg)
		touch(t, fbFile(t), t0.Add(-5*time.Minute))
	}
	if ctl != nil {
		o = ctlExtras(o, ctl)
	}
	h := newHarness(t, w, ht, o, mac())
	h.openChat("t1")
	h.ctlPoll()
	h.ctlRun("control.fallback")
	h.settle()
	return h
}

func consentEnd(h *harness) {
	h.m.ctl.box.cur = rowAction
	h.press("enter")
	for i := 0; i < 20 && h.m.ctl.box.cur < 0; i++ {
		h.press("enter")
	}
}

// ownChat opens t1 as an own chat of provider in billing-api, with ctl as health's control part.
func ownChat(t *testing.T, w, ht int, provider string, ctl map[string]any, prep func(home, root string)) *harness {
	home, o := gHome(t)
	root := filepath.Join(home, "code", "billing-api")
	os.MkdirAll(root, 0o700)
	if prep != nil {
		prep(home, root)
	}
	if ctl != nil {
		o = ctlExtras(o, ctl)
	}
	h := newHarness(t, w, ht, o, ownRoot(t, provider, root))
	h.openChat("t1")
	h.ctlPoll()
	return h
}

// confirmed confirms rules.json in root through the box, then dates the confirmed copy 2 h back.
func confirmed(t *testing.T, h *harness) {
	h.ctlRun("control.rules")
	h.press("enter")
	h.settle()
	h.m.statusMsg = "" // the confirm's flash has expired by the next change
	ms, _ := filepath.Glob(filepath.Join(paths.State(), "rules-seen", "*.json"))
	for _, p := range ms {
		touch(t, p, t0.Add(-2*time.Hour))
	}
}

func kitOpen(t *testing.T, w, ht int, sub int, r *kitMsg, prep func()) *harness {
	_, o := gHome(t)
	if prep != nil {
		prep()
	}
	h := newHarness(t, w, ht, o, mac())
	h.ctlPoll()
	h.press("%")
	h.settle()
	if r != nil {
		h.m.onKit(*r)
	}
	for i := 0; i < sub; i++ {
		h.press("}")
	}
	return h
}

var gKit = control.Kit{Measured: true,
	Saver: []control.SaverRow{
		{Level: "off", Role: "engineer", Runs: 6, MedianTokens: 412000, Rounds: 4, MustFix: 5},
		{Level: "Medium", Role: "engineer", Runs: 9, MedianTokens: 251000, Rounds: 6, MustFix: 9},
		{Level: "Medium", Role: "checker", Runs: 5, MedianTokens: 98000, Rounds: 5, MustFix: 0}},
	Flagged: []string{"Medium"}}

var gItems = []control.KitItem{
	{Kind: "skill", Name: "ponytail", Bytes: 2400, Listed: true, Use: control.Use{Calls: 12, Last: t0.Add(-2 * time.Hour)}},
	{Kind: "skill", Name: "humanizer", Bytes: 1800, Listed: true, Unused: true},
	{Kind: "mcp", Name: "context7", Listed: true, Use: control.Use{Calls: 3, Last: t0.Add(-50 * time.Hour)}}}

// gOldText is consent text as agreed before its cross-provider line changed (R2.D f-changed).
func gOldText() string {
	old := append([]string(nil), consentLines...)
	old[2] = "For a step on another provider, the chat so far is sent to the next provider."
	b, _ := json.Marshal(old)
	return string(b)
}

func gStates() []gstate {
	return []gstate{
		// Fallback settings and consent
		{"f-off", true, func(t *testing.T, w, ht int) *harness { return fbBox(t, w, ht, "{"+gSteps+"}", nil) }},
		{"f-empty", true, func(t *testing.T, w, ht int) *harness { return fbBox(t, w, ht, "", nil) }},
		{"f-on", true, func(t *testing.T, w, ht int) *harness {
			return fbBox(t, w, ht, "{"+gSteps+","+gConsent+copyVersion+`"}}`, nil)
		}},
		{"f-save-err", true, func(t *testing.T, w, ht int) *harness {
			h := fbBox(t, w, ht, "", nil)
			readOnlyConfig(t)
			h.press("enter", "j", "enter") // + Add a step, then the first model
			h.settle()
			if h.m.ctl.box == nil || h.m.ctl.box.err == "" {
				t.Fatal("no save error drawn")
			}
			return h
		}},
		{"f-outside", true, func(t *testing.T, w, ht int) *harness {
			return fbBox(t, w, ht, "{"+gSteps+","+gConsent+copyVersion+`"}}`, map[string]any{"changed_outside": []string{fbFile(t) + " changed outside tec-h"},
				"outside_at": map[string]time.Time{fbFile(t): t0.Add(-22 * time.Minute)}})
		}},
		{"f-consent", true, func(t *testing.T, w, ht int) *harness {
			h := fbBox(t, w, ht, "{"+gSteps+"}", nil)
			h.m.ctl.box.cur = rowAction
			h.press("enter")
			return h
		}},
		{"f-consent-end", true, func(t *testing.T, w, ht int) *harness {
			h := fbBox(t, w, ht, "{"+gSteps+"}", nil)
			consentEnd(h)
			return h
		}},
		{"f-consent-err", true, func(t *testing.T, w, ht int) *harness {
			h := fbBox(t, w, ht, "{"+gSteps+"}", nil)
			consentEnd(h)
			readOnlyConfig(t)
			h.press("enter")
			h.settle()
			return h
		}},
		{"f-changed", true, func(t *testing.T, w, ht int) *harness {
			h := fbBox(t, w, ht, "{"+gSteps+","+gConsent+`0123456789ab","text":`+gOldText()+`}}`, nil)
			h.m.ctl.box.cur = rowAction
			h.press("enter")
			return h
		}},
		// transcript notices
		{"f-switch", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "claude:work", nil, func(string, string) {
				writeFile(t, fbFile(t), "{"+gSteps+"}")
				fbLog(t, control.FallbackEntry{At: t0.Add(-90 * time.Second), Chat: "t1", From: sClaude, To: sWork, Result: "moved", RunID: "r2", ResetAt: t0.Add(3 * time.Hour)})
			})
		}},
		{"f-handoff", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "codex", nil, func(string, string) {
				writeFile(t, fbFile(t), "{"+gSteps+"}")
				fbLog(t, control.FallbackEntry{At: t0.Add(-90 * time.Second), Chat: "t1", From: sWork, To: sCodex, Result: "moved", RunID: "r2", ResetAt: t0.Add(3 * time.Hour), Turns: 6, Bytes: 7400})
			})
		}},
		{"f-wait", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "claude", map[string]any{"waiting": []map[string]any{{"chat": "t1", "since": t0.Add(-4 * time.Minute), "reset_at": t0.Add(3 * time.Hour), "rule": "no_step"}}}, nil)
		}},
		{"f-offwait", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "claude", map[string]any{"waiting": []map[string]any{{"chat": "t1", "since": t0.Add(-4 * time.Minute), "reset_at": t0.Add(3 * time.Hour), "rule": "no_consent"}}}, nil)
		}},
		{"f-stuck", false, func(t *testing.T, w, ht int) *harness {
			stuck := map[string]any{"stuck": []string{"t1"}, "waiting": []map[string]any{{"chat": "t1", "since": t0.Add(-3 * time.Minute)}}}
			return ownChat(t, w, ht, "claude", stuck, func(string, string) {
				writeFile(t, fbFile(t), "{"+gSteps+","+gConsent+copyVersion+`"}}`)
				fbLog(t, control.FallbackEntry{At: t0.Add(-time.Minute), Chat: "t1", From: sClaude, To: sWork, Result: "failed: step 2 claude:work: claude auth status failed (exit 1)"})
			})
		}},
		{"f-t3move", false, func(t *testing.T, w, ht int) *harness {
			_, o := gHome(t)
			writeFile(t, fbFile(t), "{"+gSteps+"}")
			fbLog(t, control.FallbackEntry{At: t0.Add(-90 * time.Second), Chat: "t1", From: sWork, To: sCodex, Result: "moved", RunID: "r2", ResetAt: t0.Add(3 * time.Hour)})
			h := newHarness(t, w, ht, o, mac())
			h.openChat("t1")
			h.ctlPoll()
			return h
		}},
		// Guard rules: blocked messages
		{"g-block", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "claude", nil, func(_, root string) {
				writeFile(t, control.RulesFile(root), `{"block":[{"id":"no-deploy","prefix":["make","deploy"],"reason":"deploys go through CI"}]}`)
				denyLine(t, t0.Add(-30*time.Second), "Bash", root, "no-deploy", "")
			})
		}},
		{"g-block-pack", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "claude", nil, func(_, root string) {
				denyLine(t, t0.Add(-30*time.Second), "Bash", root, "git.push-force", "force-push rewrites shared history")
			})
		}},
		{"g-block-own", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "claude", nil, func(_, root string) {
				denyLine(t, t0.Add(-30*time.Second), "Edit", root, "tec-h.protected-path", "tec-h's own config files are edited only in tec-h")
			})
		}},
		{"g-bad", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "claude", nil, func(_, root string) {
				writeFile(t, control.RulesFile(root), "{\n  \"block\": [\n")
				denyLine(t, t0.Add(-30*time.Second), "Bash", root, "tec-h.rules-invalid", "")
			})
		}},
		{"g-paused", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "claude", nil, func(_, root string) {
				writeFile(t, control.RulesFile(root), `{"off":[{"id":"git.push-force","reason":"solo repo"}]}`)
				denyLine(t, t0.Add(-30*time.Second), "Bash", root, "tec-h.rules-unconfirmed", "")
			})
		}},
		// Guard rules: confirm box
		{"g-confirm", true, func(t *testing.T, w, ht int) *harness {
			var root string
			h := ownChat(t, w, ht, "claude", nil, func(_, r string) {
				root = r
				writeFile(t, control.RulesFile(r), "{\n  \"off\": [\n    {\"id\": \"git.push-force\", \"reason\": \"solo repo\"}\n  ]\n}\n")
			})
			confirmed(t, h)
			writeFile(t, control.RulesFile(root), "{\n  \"off\": [\n    {\"id\": \"git.push-force\", \"reason\": \"solo repo\"},\n    {\"id\": \"git.reset-hard\", \"reason\": \"scratch branch\"}\n  ]\n}\n")
			h.ctlPoll()
			h.ctlRun("control.rules")
			return h
		}},
		{"g-first", true, func(t *testing.T, w, ht int) *harness {
			h := ownChat(t, w, ht, "claude", nil, func(_, r string) {
				writeFile(t, control.RulesFile(r), `{"off":[{"id":"git.push-force","reason":"solo repo"}]}`)
			})
			h.ctlRun("control.rules")
			return h
		}},
		{"g-removed", true, func(t *testing.T, w, ht int) *harness {
			var root string
			h := ownChat(t, w, ht, "claude", nil, func(_, r string) {
				root = r
				writeFile(t, control.RulesFile(r), `{"block":[{"id":"no-deploy","prefix":["make","deploy"],"reason":"deploys go through CI"}],"off":[{"id":"git.push-force","reason":"solo repo"}]}`)
			})
			confirmed(t, h)
			os.Remove(control.RulesFile(root))
			h.ctlPoll()
			h.ctlRun("control.rules")
			return h
		}},
		{"g-confirm-err", true, func(t *testing.T, w, ht int) *harness {
			var root string
			h := ownChat(t, w, ht, "claude", nil, func(_, r string) {
				root = r
				writeFile(t, control.RulesFile(r), `{"off":[{"id":"git.push-force","reason":"solo repo"}]}`)
			})
			h.ctlRun("control.rules")
			writeFile(t, control.RulesFile(root), `{"off":[{"id":"git.push-force","reason":"changed"}]}`)
			h.press("enter")
			h.settle()
			return h
		}},
		{"g-binary", true, func(t *testing.T, w, ht int) *harness {
			home, o := gHome(t)
			old := exePath
			exePath = filepath.Join(home, "go", "bin", "tec-h")
			t.Cleanup(func() { exePath = old })
			h := newHarness(t, w, ht, ctlExtras(o, map[string]any{"binary": binLine, "confirm_binary": true, "confirm_chats": []string{"t1"}}), mac())
			h.ctlPoll()
			return h
		}},
		// header badges and the rules root notice
		{"b-notactive", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "claude", map[string]any{"guard_not_active": []string{"t1"}}, nil)
		}},
		{"b-codex", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "codex", map[string]any{"guard_not_active": []string{"t1"}}, nil)
		}},
		{"b-t3hook", false, func(t *testing.T, w, ht int) *harness {
			_, o := gHome(t)
			h := newHarness(t, w, ht, o, mac())
			h.openChat("t1")
			h.ctlPoll()
			return h
		}},
		{"b-t3proj", false, func(t *testing.T, w, ht int) *harness {
			_, o := gHome(t)
			o.ControlHealth = health(map[string]any{"t3hooks": []string{"off t1 /Users/x/.t3/scratch/.claude/settings.json"}})
			h := newHarness(t, w, ht, o, mac())
			h.openChat("t1")
			h.ctlPoll()
			return h
		}},
		{"b-cwd", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "claude", nil, func(string, string) {
				lp, _ := control.GuardLogPath()
				writeFile(t, lp, `{"ts":"`+t0.Add(-20*time.Second).Format(time.RFC3339)+`","chat":"t1","tool":"Bash","root":"cwd","rule":"","decision":"allow"}`+"\n")
			})
		}},
		{"b-modes", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "claude", map[string]any{"modes_not_active": []string{"t1"}}, nil)
		}},
		{"a-root", false, func(t *testing.T, w, ht int) *harness {
			return ownChat(t, w, ht, "claude", map[string]any{"root_changed": []string{"t1"}}, func(home, _ string) {
				writeFile(t, filepath.Join(paths.State(), "watch.json"), `{"roots":{"t1":"`+filepath.Join(home, "code", "billing-api-old")+`"}}`)
			})
		}},
		// mode picker and meter
		{"k-picker", true, func(t *testing.T, w, ht int) *harness {
			h := ownChat(t, w, ht, "claude", nil, nil)
			h.ctlRun("control.modes")
			h.settle()
			return h
		}},
		{"k-picker-agg", true, func(t *testing.T, w, ht int) *harness {
			h := ownChat(t, w, ht, "claude", nil, nil)
			h.ctlRun("control.modes")
			h.settle()
			h.m.ctl.box.cur = rowLevel + 4
			h.press("enter") // the flash
			return h
		}},
		{"k-picker-level", true, func(t *testing.T, w, ht int) *harness {
			h := ownChat(t, w, ht, "claude", nil, func(string, string) {
				writeFile(t, filepath.Join(paths.Config(), "modes.json"), `{"chats":{"t1":[{"skill":"ponytail","scope":"chat"},{"skill":"context-saver=lite","scope":"chat"}]}}`)
			})
			h.ctlRun("control.modes")
			h.settle()
			h.m.ctl.box.cur = rowLevel + 2 // Medium
			return h
		}},
		{"k-picker-custom", true, func(t *testing.T, w, ht int) *harness { // S2: toggle a fifth technique on, flash names the scope
			h := ownChat(t, w, ht, "claude", nil, func(string, string) {
				writeFile(t, filepath.Join(paths.Config(), "modes.json"), `{"chats":{"t1":[{"skill":"context-saver=custom:terse,core-first,scoped-reads,plan-history","scope":"chat"}]}}`)
			})
			h.ctlRun("control.modes")
			h.settle()
			h.m.ctl.box.cur = rowTech + 9 // Head and tail
			h.press("enter")
			h.settle()
			return h
		}},
		{"k-picker-auto", true, func(t *testing.T, w, ht int) *harness { // S5: Auto chosen, cursor on it
			h := ownChat(t, w, ht, "claude", nil, func(string, string) {
				writeFile(t, filepath.Join(paths.Config(), "modes.json"), `{"chats":{"t1":[{"skill":"context-saver=auto","scope":"chat"}]}}`)
			})
			h.ctlRun("control.modes")
			h.settle()
			h.m.ctl.box.cur = rowLevel + 6
			return h
		}},
		{"k-meter", false, func(t *testing.T, w, ht int) *harness {
			home, o := gHome(t)
			t3Chats(t, home, "t1", "sess-native-1")
			at := t0.Add(-time.Minute).UTC().Format(time.RFC3339)
			writeFile(t, filepath.Join(home, ".claude", "projects", "p", "sess-native-1.jsonl"),
				`{"type":"user","timestamp":"`+at+`","message":{"content":"go"}}`+"\n"+
					`{"type":"assistant","timestamp":"`+at+`","message":{"id":"a1","usage":{"input_tokens":48200,"output_tokens":1100},"content":[{"type":"text","text":"x"}]}}`+"\n")
			h := newHarness(t, w, ht, o, mac())
			h.openChat("t1")
			h.ctlPoll()
			return h
		}},
		{"k-meter-custom", false, func(t *testing.T, w, ht int) *harness { // S6: the meter names Custom
			home, o := gHome(t)
			t3Chats(t, home, "t1", "sess-native-1")
			writeFile(t, filepath.Join(paths.Config(), "modes.json"), `{"chats":{"sess-native-1":[{"skill":"context-saver=custom:terse,head-tail","scope":"chat"}]}}`)
			at := t0.Add(-time.Minute).UTC().Format(time.RFC3339)
			writeFile(t, filepath.Join(home, ".claude", "projects", "p", "sess-native-1.jsonl"),
				`{"type":"user","timestamp":"`+at+`","message":{"content":"go"}}`+"\n"+
					`{"type":"assistant","timestamp":"`+at+`","message":{"id":"a1","usage":{"input_tokens":48200,"output_tokens":1100},"content":[{"type":"text","text":"x"}]}}`+"\n")
			h := newHarness(t, w, ht, o, mac())
			h.openChat("t1")
			h.ctlPoll()
			return h
		}},
		{"k-meter-na", false, func(t *testing.T, w, ht int) *harness { return ownChat(t, w, ht, "codex", nil, nil) }},
		// Kit
		{"k-loaded", false, func(t *testing.T, w, ht int) *harness {
			return kitOpen(t, w, ht, 0, &kitMsg{kit: gKit, items: gItems, props: 1}, nil)
		}},
		{"k-saver", false, func(t *testing.T, w, ht int) *harness {
			return kitOpen(t, w, ht, 1, &kitMsg{kit: gKit, items: gItems}, nil)
		}},
		{"k-saver-flag", false, func(t *testing.T, w, ht int) *harness {
			h := kitOpen(t, w, ht, 1, &kitMsg{kit: gKit, items: gItems}, nil)
			h.press("j") // Medium · engineer, the row whose must-fix rate rose
			return h
		}},
		{"k-saver-custom", false, func(t *testing.T, w, ht int) *harness { // S7: Custom and Auto rows, no third detail line
			k := control.Kit{Measured: true, Saver: []control.SaverRow{
				{Level: "auto", Role: "engineer", Runs: 3, MedianTokens: 268000, Rounds: 2, MustFix: 2},
				{Level: "custom", Role: "engineer", Runs: 4, MedianTokens: 233000, Rounds: 3, MustFix: 3},
				{Level: "off", Role: "engineer", Runs: 6, MedianTokens: 412000, Rounds: 4, MustFix: 5}}}
			h := kitOpen(t, w, ht, 1, &kitMsg{kit: k, items: gItems}, nil)
			h.press("j") // Custom · engineer
			return h
		}},
		{"k-hist-kinds", false, func(t *testing.T, w, ht int) *harness {
			_, o := gHome(t)
			p := fbFile(t)
			writeFile(t, p, "{"+gSteps+"}")
			fbLog(t, control.FallbackEntry{At: t0.Add(-3 * time.Hour), Chat: "t1", From: sClaude, To: sWork, Result: "moved", RunID: "r1"})
			root := filepath.Join(o.Home, "code", "billing-api")
			writeFile(t, control.RulesFile(root), `{"off":[{"id":"git.push-force","reason":"solo repo"}]}`)
			o = ctlExtras(o, map[string]any{"changed_outside": []string{p + " changed outside tec-h"}, "binary": binLine})
			h := newHarness(t, w, ht, o, ownRoot(t, "claude", root))
			h.openChat("t1")
			h.ctlPoll()
			h.press("%")
			h.settle()
			h.press("}", "}")
			for i := 0; i < 10 && !strings.Contains(h.view(), "Changed outside tec-h, so Fallback is off."); i++ {
				h.press("j") // the changed-outside alarm, with its detail
			}
			return h
		}},
		{"k-saver-err", false, func(t *testing.T, w, ht int) *harness {
			k := gKit
			k.Skipped, k.SkipWhy = 2, "permission denied"
			return kitOpen(t, w, ht, 1, &kitMsg{kit: k, items: gItems}, nil)
		}},
		{"k-hist", false, func(t *testing.T, w, ht int) *harness {
			return kitOpen(t, w, ht, 2, nil, func() {
				writeFile(t, fbFile(t), "{"+gSteps+"}")
				fbLog(t, control.FallbackEntry{At: t0.Add(-3 * time.Hour), Chat: "t1", From: sClaude, To: sWork, Result: "moved", RunID: "r1"},
					control.FallbackEntry{At: t0.Add(-time.Hour), Chat: "t1", From: sWork, To: sCodex, Result: "failed: codex login status failed (exit 1)"})
			})
		}},
		{"k-loading", false, func(t *testing.T, w, ht int) *harness {
			h := kitOpen(t, w, ht, 0, nil, nil)
			h.m.ctl.kit.have, h.m.ctl.kit.busy = false, true
			return h
		}},
		{"k-empty-loaded", false, func(t *testing.T, w, ht int) *harness { return kitOpen(t, w, ht, 0, nil, nil) }},
		{"k-empty-saver", false, func(t *testing.T, w, ht int) *harness { return kitOpen(t, w, ht, 1, nil, nil) }},
		{"k-empty-hist", false, func(t *testing.T, w, ht int) *harness { return kitOpen(t, w, ht, 2, nil, nil) }},
	}
}

func TestControlStateGoldens(t *testing.T) {
	for _, s := range gStates() {
		sizes := [][2]int{{80, 24}}
		if s.box {
			sizes = append(sizes, [2]int{120, 40})
		}
		for _, sz := range sizes {
			name := s.name + "-" + strconv.Itoa(sz[0])
			t.Run(name, func(t *testing.T) {
				golden(t, name, s.run(t, sz[0], sz[1]).view())
			})
		}
	}
}
