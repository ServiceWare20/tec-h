package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/accounts"
	"github.com/ServiceWare20/tec-h/internal/data"
)

// The / command menu (plan R2.SL §SL.U, DESIGN-slash.md).

func TestSlashQuery(t *testing.T) {
	for _, c := range []struct {
		text   string
		cursor int
		q      string
		open   bool
	}{
		{"/", 1, "", true},
		{"/com", 4, "com", true},
		{"/com", 2, "com", true},
		{"/Users/x/a.go", 3, "", false}, // RF1: a path never opens it
		{`/tmp\a`, 2, "", false},
		{"/compact now", 12, "", false},
		{"/compact now", 8, "compact", true},
		{"hi /x", 5, "", false},
		{"", 0, "", false},
		{"/a\nb", 2, "a", true},
	} {
		q, open := slashQuery(c.text, c.cursor)
		if q != c.q || open != c.open {
			t.Errorf("slashQuery(%q, %d) = %q, %v; want %q, %v", c.text, c.cursor, q, open, c.q, c.open)
		}
	}
}

func names(cs []data.Command) string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return strings.Join(out, " ")
}

func cmds(ns ...string) []data.Command {
	var out []data.Command
	for _, n := range ns {
		out = append(out, data.Command{Name: n, Insert: "/" + n + " "})
	}
	return out
}

func TestRankCommands(t *testing.T) {
	rows := []data.Command{{Name: "pr", Description: "Open a review", Insert: "/pr "}, {Name: "code-review", Insert: "/code-review "}, {Name: "reload", Insert: "/reload "}}
	if got := names(rankCommands(rows, "re")); got != "reload code-review pr" {
		t.Errorf("re: %q", got)
	}
	if got := names(rankCommands(rows, "RE")); got != "reload code-review pr" {
		t.Errorf("case: %q", got)
	}
	if got := names(rankCommands(cmds("vercel:env", "vercel:deploy"), "vercel:dep")); got != "vercel:deploy" {
		t.Errorf("vercel:dep: %q", got)
	}
	if got := rankCommands(rows, "xyz"); len(got) != 0 {
		t.Errorf("xyz: %q", names(got))
	}
	if got := names(rankCommands(rows, "")); got != "pr code-review reload" {
		t.Errorf("empty query keeps the source order: %q", got)
	}
	// tiers: exact, prefix, boundary, contains, letters in order; stable within a tier
	if got := names(rankCommands(cmds("xaxbx", "abx", "xab", "x-ab", "ab", "abc"), "ab")); got != "ab abx abc x-ab xab xaxbx" {
		t.Errorf("tiers: %q", got)
	}
}

// slashBE is a backend that lists commands; calls counts the Commands calls.
type slashBE struct {
	data.Backend
	mu    sync.Mutex
	calls int
	fn    func(provider, project, chatID string) (data.CommandList, error)
}

func (s *slashBE) Commands(_ context.Context, provider, project, chatID string) (data.CommandList, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return s.fn(provider, project, chatID)
}

func lists(src string, cs ...data.Command) func(string, string, string) (data.CommandList, error) {
	return func(string, string, string) (data.CommandList, error) {
		return data.CommandList{Commands: cs, Source: src}, nil
	}
}

func claudeRows() []data.Command {
	return []data.Command{
		{Name: "compact", Description: "Summarize the chat to free context", Insert: "/compact "},
		{Name: "review", Description: "Review a pull request", Hint: "[pr]", Insert: "/review "},
		{Name: "init", Description: "Write a CLAUDE.md for this project", Insert: "/init "},
		{Name: "pstack:principle-attack-the-premise", Description: "(pstack) Question the task before you build it", Insert: "/pstack:principle-attack-the-premise "},
	}
}

func ownOne() *fakeBE { return ownMac(data.Thread{Status: "completed"}) }

// slashHarness opens chat t1 of f on a backend that lists commands with fn, with the box focused.
func slashHarness(t *testing.T, w, h int, f *fakeBE, fn func(string, string, string) (data.CommandList, error)) (*harness, *slashBE) {
	t.Helper()
	ctlEnv(t)
	hn := newHarness(t, w, h, Options{}, f)
	hn.openChat("t1")
	be := &slashBE{Backend: hn.m.chat.be, fn: fn}
	hn.m.chat.be = be
	hn.press("i")
	return hn, be
}

func TestSlashPickInsertsAndKeepsBox(t *testing.T) {
	hn, be := slashHarness(t, 80, 24, ownOne(), lists("Claude", claudeRows()...))
	hn.typeText("/comp")
	hn.settle()
	hn.mustHave("/ commands")
	hn.press("tab")
	if got := hn.m.box.Value(); got != "/compact " {
		t.Fatalf("box %q", got)
	}
	hn.mustNot("/ commands")
	if len(hn.m.chat.pending) != 0 {
		t.Fatal("tab sent the message")
	}
	hn.press("backspace", "backspace", "backspace", "backspace") // "/comp": opens again
	hn.mustHave("/ commands")
	hn.press("enter") // enter picks too
	if got := hn.m.box.Value(); got != "/compact " || len(hn.m.chat.pending) != 0 {
		t.Fatalf("enter: box %q, %d pending", got, len(hn.m.chat.pending))
	}
	if be.calls != 1 {
		t.Errorf("%d Commands calls, want 1 (kept 5 minutes)", be.calls)
	}
}

func TestSlashMoveAndClose(t *testing.T) {
	hn, _ := slashHarness(t, 80, 24, ownOne(), lists("Claude", claudeRows()...))
	hn.typeText("/")
	hn.settle()
	hn.mustHave("4 from Claude")
	hn.press("down", "down", "up", "down")
	hn.press("tab")
	if got := hn.m.box.Value(); got != "/init " {
		t.Fatalf("box %q", got)
	}
	hn.press("ctrl+u") // clear the box (textarea DeleteBeforeCursor)
	hn.typeText("/re")
	hn.mustHave("/ commands")
	hn.press("esc")
	hn.mustNot("/ commands")
	if hn.m.box.Value() != "/re" || hn.m.focus != pBox {
		t.Fatalf("esc: box %q, focus %v", hn.m.box.Value(), hn.m.focus)
	}
	hn.press("esc") // the menu is shut: esc leaves the box as before
	if hn.m.focus == pBox {
		t.Fatal("second esc did not leave the box")
	}
}

// sent is what f was sent, once the harness's late commands are in.
func sent(hn *harness, f *fakeBE) string {
	hn.settle()
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.sends, "|")
}

func TestSlashEnterNoMatchSends(t *testing.T) { // RF2
	f := ownOne()
	hn, _ := slashHarness(t, 80, 24, f, lists("Claude", claudeRows()...))
	hn.typeText("/zzz")
	hn.settle()
	hn.mustHave(`No command matches "/zzz".`)
	hn.press("tab") // tab does nothing with no rows
	if hn.m.box.Value() != "/zzz" || hn.m.focus != pBox {
		t.Fatalf("tab: box %q", hn.m.box.Value())
	}
	hn.press("enter")
	if got := sent(hn, f); got != "/zzz" {
		t.Fatalf("sent %q", got)
	}
}

func TestSlashPathSendsAsTyped(t *testing.T) { // RF1
	f := ownOne()
	hn, _ := slashHarness(t, 80, 24, f, lists("Claude", claudeRows()...))
	hn.typeText("/Users/x/a.go")
	hn.mustNot("/ commands")
	hn.press("enter")
	if got := sent(hn, f); got != "/Users/x/a.go" {
		t.Fatalf("sent %q", got)
	}
}

func TestSlashSkillInsert(t *testing.T) {
	rows := []data.Command{{Name: "compact", Insert: "/compact "}, {Name: "gh-fix-ci", Description: "Fix CI", Skill: true, Insert: "$gh-fix-ci "}}
	hn, _ := slashHarness(t, 80, 24, ownOne(), lists("Codex", rows...))
	hn.typeText("/gh")
	hn.settle()
	hn.mustHave("$gh-fix-ci skill")
	hn.press("enter")
	if got := hn.m.box.Value(); got != "$gh-fix-ci " {
		t.Fatalf("box %q", got)
	}
}

func setProfile(t *testing.T, name string) {
	t.Helper()
	if err := accounts.SaveProfile(name); err != nil {
		t.Fatal(err)
	}
}

func TestSlashLight(t *testing.T) {
	f := ownOne()
	hn, _ := slashHarness(t, 80, 24, f, func(string, string, string) (data.CommandList, error) {
		return data.CommandList{Off: data.OffLight}, nil
	})
	hn.typeText("/")
	hn.settle()
	hn.mustHave("Light profile")
	if got := msgText(hn); got != "Slash commands are not available in Light profile mode.|esc closes and keeps your text." {
		t.Fatalf("lines %q", got)
	}
	hn.press("enter") // no rows: enter sends
	if got := sent(hn, f); got != "/" {
		t.Fatalf("sent %q", got)
	}
}

// msgText is the open menu's message lines, unwrapped.
func msgText(hn *harness) string {
	f, _ := hn.m.slashNow()
	var out []string
	for _, l := range f.msgs {
		out = append(out, l[0].(string))
	}
	return strings.Join(out, "|")
}

func TestSlashProfileSwitch(t *testing.T) { // should 6: the profile is part of the cache key
	hn, be := slashHarness(t, 80, 24, ownOne(), nil)
	be.fn = func(string, string, string) (data.CommandList, error) {
		if p, _ := accounts.ActiveProfile(); p.Name == accounts.Light {
			return data.CommandList{Off: data.OffLight}, nil
		}
		return data.CommandList{Commands: claudeRows(), Source: "Claude"}, nil
	}
	hn.typeText("/")
	hn.settle()
	hn.mustHave("4 from Claude")
	hn.press("backspace")
	setProfile(t, accounts.Light)
	hn.typeText("/")
	hn.settle()
	hn.mustNot("4 from Claude")
	hn.mustHave("Light profile")
	if be.calls != 2 {
		t.Errorf("%d calls, want 2", be.calls)
	}
}

func TestSlashOldRemote(t *testing.T) { // RF5
	f := mac()
	f.mc.Label, f.mc.Host, f.mc.Remote = "devbox", "devbox", true
	hn, _ := slashHarness(t, 80, 24, f, func(string, string, string) (data.CommandList, error) {
		return data.CommandList{}, fmt.Errorf("devbox runs an older tec-h. Install the new one there: %w", data.ErrOldRemote)
	})
	hn.typeText("/")
	hn.settle()
	if got := msgText(hn); got != "Command list unavailable.|devbox answered: unknown verb commands|devbox runs an older tec-h. Install the new one there." {
		t.Fatalf("lines %q", got)
	}
	hn.mustHave("from T3 on devbox")
}

func TestSlashOldServe(t *testing.T) { // RF5: an own ACP chat on a serve started by an older tec-h
	hn, _ := slashHarness(t, 80, 24, ownMac(data.Thread{Status: "completed", Provider: "hermes"}), func(string, string, string) (data.CommandList, error) {
		return data.CommandList{Source: "ACP", Err: data.ErrOldServe}, nil
	})
	hn.typeText("/")
	hn.settle()
	if got := msgText(hn); got != `Command list unavailable.|tec-h serve answered: unknown request "commands"|This serve started before tec-h was updated. hermes's commands show once a new serve starts.` {
		t.Fatalf("lines %q", got)
	}
	hn.mustHave("from ACP")
}

func TestSlashNoSession(t *testing.T) {
	hn, _ := slashHarness(t, 80, 24, ownMac(data.Thread{Status: "completed", Provider: "hermes"}), func(_, _, chatID string) (data.CommandList, error) {
		if chatID != "t1" {
			t.Errorf("chat id %q", chatID)
		}
		return data.CommandList{Off: data.OffNoSession, Source: "ACP"}, nil
	})
	hn.typeText("/")
	hn.settle()
	if got := msgText(hn); got != "hermes lists its commands once the chat has started.|Send a first message, then type / again." {
		t.Fatalf("lines %q", got)
	}
}

func TestSlashProbeErrorKeepsCompact(t *testing.T) { // RF4
	hn, _ := slashHarness(t, 80, 24, ownOne(), func(string, string, string) (data.CommandList, error) {
		return data.CommandList{Err: "timeout", Source: "Claude", Commands: []data.Command{{Name: "compact", Insert: "/compact "}}}, nil
	})
	hn.typeText("/")
	hn.settle()
	hn.mustHave("Command list unavailable.")
	hn.mustHave("1 from Claude")
	hn.mustHave("/compact")
}

func TestSlashLoadingListsBuiltins(t *testing.T) { // RF4: never blocks the UI; /compact while the first list loads
	gate := make(chan struct{})
	hn, _ := slashHarness(t, 80, 24, ownOne(), func(string, string, string) (data.CommandList, error) {
		<-gate
		return data.CommandList{Commands: claudeRows(), Source: "Claude"}, nil
	})
	hn.typeText("/")
	hn.mustHave("loading from Claude")
	hn.mustHave("/compact")
	close(gate)
	hn.settle()
	hn.mustHave("4 from Claude")
}

func TestSlashErrorFromBackend(t *testing.T) {
	hn, _ := slashHarness(t, 80, 24, ownOne(), func(string, string, string) (data.CommandList, error) {
		return data.CommandList{}, errors.New("boom")
	})
	hn.typeText("/")
	hn.settle()
	hn.mustHave("Command list unavailable.")
}

func TestSlashPaletteOpens(t *testing.T) {
	hn, _ := slashHarness(t, 80, 24, ownOne(), lists("Claude", claudeRows()...))
	hn.press("esc") // leave the box
	hn.press("ctrl+p")
	hn.typeText("Slash commands")
	hn.press("enter")
	hn.settle()
	if hn.m.focus != pBox || hn.m.box.Value() != "/" {
		t.Fatalf("focus %v, box %q", hn.m.focus, hn.m.box.Value())
	}
	hn.mustHave("4 from Claude")
}

func frameText(f slashFrame) string {
	var out []string
	for _, l := range f.msgs {
		out = append(out, l[0].(string))
	}
	return strings.Join(out, "|") + " [" + f.label + "] " + names(f.rows)
}

// design-check-R2SL-U-built-r1 #1: a new chat with no provider (no claude or codex installed) shows the probe's
// "not found" frame, never an empty name, ACP, or a loading line no fetch backs.
func TestSlashNoProvider(t *testing.T) {
	own := slashTarget{src: "Claude", who: "Claude"}
	if got := frameText(slashFrameOf(own, "/", "", slashList{err: errNoProvider}, true, "/")); got != "Command list unavailable.|Claude's probe stopped: not found. /compact is still listed. [1 from Claude] compact" {
		t.Errorf("own: %q", got)
	}
	t3 := slashTarget{src: "T3", who: "T3"}
	if got := frameText(slashFrameOf(t3, "/", "", slashList{err: errNoProvider}, true, "/")); got != "Command list unavailable.|T3 has not listed this provider's commands yet. [1 from T3] compact" {
		t.Errorf("t3: %q", got)
	}
	for _, c := range []struct {
		own            bool
		prov, src, who string
		acp            bool
	}{
		{true, "", "Claude", "Claude", false}, // own default CLI, never an empty ACP name
		{true, "claude", "Claude", "Claude", false},
		{true, "codex:work", "Codex", "Codex", false},
		{true, "hermes", "ACP", "hermes", true},
		{false, "", "T3", "T3", false},
		{false, "codex", "T3", "T3", false},
	} {
		if src, who, acp := slashSource(c.own, c.prov); src != c.src || who != c.who || acp != c.acp {
			t.Errorf("slashSource(%v, %q) = %q, %q, %v", c.own, c.prov, src, who, acp)
		}
	}
}

// #1: an open chat that has not loaded yet keeps the menu shut (no provider, so no fetch).
func TestSlashShutUntilChatLoads(t *testing.T) {
	hn := newHarness(t, 80, 24, Options{}, ownOne())
	hn.m.chat = &chat{be: hn.m.machines[0], id: "t9"}
	hn.m.setFocus(pBox)
	hn.typeText("/")
	if hn.m.slashOpen() {
		t.Fatal("menu open on a chat that has not loaded")
	}
}

// #2: a failed T3 fetch uses T3's approved copy, never a bare "failed.".
func TestSlashT3FetchError(t *testing.T) {
	f := mac()
	f.mc.Label, f.mc.Host, f.mc.Remote = "devbox", "devbox", true
	tg := slashTarget{be: f.backend(), provider: "claudeAgent", src: "T3", who: "T3"}
	for err, class := range map[error]string{errors.New("ssh: connection refused"): "failed", fmt.Errorf("x: %w", context.DeadlineExceeded): "timeout"} {
		got := frameText(slashFrameOf(tg, "/", "", slashList{err: err}, true, ""))
		if want := "Command list unavailable.|The call to T3 on devbox stopped: " + class + ". /compact is still listed. [1 from T3] compact"; got != want {
			t.Errorf("%q\nwant %q", got, want)
		}
	}
}

// code-check-R2SL-U-r2 #1: no "not found" before the catalog says so, and no loading line no fetch backs.
func TestSlashNoProviderWaitsForCatalog(t *testing.T) {
	ctlEnv(t)
	hn := newHarness(t, 80, 24, Options{}, ownOne())
	be := &slashBE{Backend: hn.m.machines[0], fn: lists("Claude", claudeRows()...)}
	l := label(be)
	hn.m.chat = &chat{be: be, newChat: true, title: "scratch"}
	delete(hn.m.models, l)
	hn.m.modelsAsk[l] = true // the catalog is still loading
	hn.m.setFocus(pBox)
	hn.typeText("/")
	hn.mustNot("/ commands")
	hn.mustNot("probe stopped")
	hn.m.models[l] = machModels{have: true} // it lists no provider
	hn.mustNot("Loading")                   // no fetch is behind it until the next key
	hn.typeText("x")
	if got := msgText(hn); got != "Command list unavailable.|Claude's probe stopped: not found. /compact is still listed." {
		t.Fatalf("lines %q", got)
	}
	if be.calls != 0 {
		t.Errorf("%d calls, want 0", be.calls)
	}
}

// code-check-R2SL-U-r1 #1: a no-session answer is not kept; the next open of the menu asks again.
func TestSlashNoSessionNotKept(t *testing.T) {
	hn, be := slashHarness(t, 80, 24, ownMac(data.Thread{Status: "completed", Provider: "hermes"}), nil)
	be.fn = func(string, string, string) (data.CommandList, error) {
		if be.calls == 1 {
			return data.CommandList{Off: data.OffNoSession, Source: "ACP"}, nil
		}
		return data.CommandList{Commands: cmds("plan", "web"), Source: "ACP"}, nil
	}
	hn.typeText("/")
	hn.settle()
	hn.mustHave("Send a first message")
	hn.typeText("p") // keys while it stays open do not ask again
	hn.settle()
	hn.press("backspace", "backspace")
	hn.typeText("/")
	hn.settle()
	hn.mustHave("2 from ACP")
	if be.calls != 2 {
		t.Errorf("%d calls, want 2", be.calls)
	}
}

// code-check-R2SL-U-r1 #5: a "/" word on a later line never opens the menu.
func TestSlashOnlyOnFirstLine(t *testing.T) {
	hn, _ := slashHarness(t, 80, 24, ownOne(), lists("Claude", claudeRows()...))
	hn.typeText("/a")
	hn.press("ctrl+j")
	hn.typeText("b")
	hn.press("home") // line start of line 2: slashQuery alone would see cursor 0
	hn.mustNot("/ commands")
}

// code check r2 #3: an ACP chat with a session whose agent sent an empty list says so (not "no session").
func TestSlashEmptyACPList(t *testing.T) {
	e := slashList{cl: data.CommandList{Source: "ACP"}}
	got := frameText(slashFrameOf(slashTarget{provider: "hermes", src: "ACP", who: "hermes", acp: true}, "/", "", e, true, ""))
	if got != "hermes sent no commands for this chat.|esc closes and keeps your text. [0 from ACP] " {
		t.Errorf("%q", got)
	}
}

// TestSlashGoldens draws every state of DESIGN-slash §3 at 80 × 24 and 200 × 50 (§5).
func TestSlashGoldens(t *testing.T) {
	fail := func(cl data.CommandList, err error) func(string, string, string) (data.CommandList, error) {
		return func(string, string, string) (data.CommandList, error) { return cl, err }
	}
	compact := data.Command{Name: "compact", Description: "Summarize the chat to free context", Insert: "/compact "}
	codex := []data.Command{compact, {Name: "gh-fix-ci", Description: "Fix failing GitHub CI checks", Skill: true, Insert: "$gh-fix-ci "},
		{Name: "imagegen", Description: "Make or edit images", Skill: true, Insert: "$imagegen "}}
	acp := []data.Command{{Name: "plan", Description: "Make a plan before editing", Insert: "/plan "}, {Name: "web", Description: "Search the web", Hint: "<query>", Insert: "/web "}}
	var long, many []data.Command
	for _, n := range []string{"pstack:principle-attack-the-premise", "pstack:principle-make-the-smallest-change-that-works", "superpowers:test-driven-development-with-a-very-long-name"} {
		long = append(long, data.Command{Name: n, Hint: "[a long argument hint that will not fit]", Description: "(" + strings.Split(n, ":")[0] + ") A long description that runs past the end of the row at both sizes and is cut with an ellipsis at the end of the row", Insert: "/" + n + " "})
	}
	for i := range 30 {
		many = append(many, data.Command{Name: fmt.Sprintf("command-%02d", i), Description: "Row " + fmt.Sprint(i+1), Insert: fmt.Sprintf("/command-%02d ", i)})
	}
	hermes := func() *fakeBE { return ownMac(data.Thread{Status: "completed", Provider: "hermes"}) }
	remote := func() *fakeBE {
		f := mac()
		f.mc.Label, f.mc.Host, f.mc.Remote = "devbox", "devbox", true
		return f
	}
	for _, c := range []struct {
		name  string
		be    func() *fakeBE
		fn    func(string, string, string) (data.CommandList, error)
		typed string
		keys  []string
	}{
		{"list-claude", ownOne, lists("Claude", claudeRows()...), "/", nil},
		{"list-codex", func() *fakeBE { return ownMac(data.Thread{Status: "completed", Provider: "codex"}) }, lists("Codex", codex...), "/", nil},
		{"list-acp", hermes, lists("ACP", acp...), "/", nil},
		{"list-t3", mac, lists("T3", claudeRows()...), "/", nil},
		{"filter", ownOne, lists("Claude", claudeRows()...), "/re", nil},
		{"long", ownOne, lists("Claude", long...), "/", nil},
		{"scroll", ownOne, lists("Claude", many...), "/", []string{"down", "down", "down", "down", "down", "down", "down", "down", "down", "down", "down", "down", "down", "down"}},
		{"none", ownOne, lists("Claude", claudeRows()...), "/zzz", nil},
		{"loading", ownOne, nil, "/", nil},
		{"error", ownOne, fail(data.CommandList{Err: "timeout", Source: "Claude", Commands: []data.Command{compact}}, nil), "/", nil},
		{"error-acp", hermes, fail(data.CommandList{Err: "timeout", Source: "ACP"}, nil), "/", nil},
		{"t3-nolist", mac, fail(data.CommandList{Err: "T3 has not listed this provider's commands yet", Source: "T3", Commands: []data.Command{compact}}, nil), "/", nil},
		{"light", ownOne, fail(data.CommandList{Off: data.OffLight}, nil), "/", nil},
		{"nosession", hermes, fail(data.CommandList{Off: data.OffNoSession, Source: "ACP"}, nil), "/", nil},
		{"old-remote", remote, fail(data.CommandList{}, fmt.Errorf("devbox runs an older tec-h. Install the new one there: %w", data.ErrOldRemote)), "/", nil},
		{"old-serve", hermes, fail(data.CommandList{Source: "ACP", Err: data.ErrOldServe}, nil), "/", nil},
	} {
		for _, sz := range [][2]int{{80, 24}, {200, 50}} {
			name := fmt.Sprintf("slash-%s-%d", c.name, sz[0])
			t.Run(name, func(t *testing.T) {
				fn := c.fn
				if fn == nil { // loading: the list never comes
					gate := make(chan struct{})
					t.Cleanup(func() { close(gate) })
					fn = func(string, string, string) (data.CommandList, error) { <-gate; return data.CommandList{}, nil }
				}
				hn, _ := slashHarness(t, sz[0], sz[1], c.be(), fn)
				hn.typeText(c.typed)
				if c.fn != nil {
					hn.settle()
				}
				hn.press(c.keys...)
				hn.mustHave("/ commands")
				v := hn.view()
				assertGrid(t, name, v, sz[0], sz[1])
				if g := foreignGlyphs(v, ""); len(g) > 0 {
					t.Errorf("%s: glyphs outside the design set: %q", name, string(g))
				}
				golden(t, name, v)
			})
		}
	}
}

func BenchmarkSlashKeystroke500(b *testing.B) { // RF3: rank and draw 500 rows per keystroke within 1 ms
	var rows []data.Command
	for i := range 500 {
		n := fmt.Sprintf("plugin-%03d:command-name-%d", i, i)
		rows = append(rows, data.Command{Name: n, Description: "A description of the command that is long enough to be cut", Hint: "[arg]", Insert: "/" + n + " "})
	}
	m := New(Options{StatePath: b.TempDir() + "/s.json"})
	m.w, m.h = 200, 50
	tg := slashTarget{src: "Claude", who: "Claude"}
	e := slashList{cl: data.CommandList{Commands: rows, Source: "Claude"}}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := []string{"p", "pl", "plu", "plugin-1", "comm"}[i%5]
		if m.slashBlock(slashFrameOf(tg, "/"+q, q, e, true, ""), 196, 40) == nil {
			b.Fatal("no block")
		}
	}
}
