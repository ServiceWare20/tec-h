package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
	"github.com/ServiceWare20/tec-h/internal/keys"
)

// withKeys builds options from a keys file text.
func withKeys(file string) (Options, []keys.Problem) {
	b, ps := keys.Parse(strings.NewReader(file), Specs(Actions()), Reserved())
	return Options{Bindings: b, Problems: ps, KeysPath: "/Users/x/.config/tec-h/keys"}, ps
}

// longChat gives a transcript that needs paging.
func longChat() *fakeBE {
	f := mac()
	f.show = func(id string, n int) (data.ThreadState, error) {
		var ms []data.Message
		for i := 0; i < 40; i++ {
			ms = append(ms, data.Message{Role: "assistant", RunID: "r", Text: fmt.Sprintf("line number %d of the answer", i)})
		}
		return data.ThreadState{Thread: data.Thread{ID: id, Title: "Long", Status: "completed", Provider: "claudeAgent", Model: "claude-opus-5-5", Link: "https://example.com/long"}, Messages: ms}, nil
	}
	return f
}

func TestComponentsStillGetTheirKeysWithNoFile(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, longChat())
	h.press("enter") // chat open, box focused
	h.typeText("abc def")
	h.press("left", "left", "left", "left")
	h.press("ctrl+k")
	if got := h.m.box.Value(); got != "abc" {
		t.Errorf("ctrl+k in the box: %q", got)
	}
	h.press("esc", "4")
	h.m.vp.GotoTop()
	h.press("f")
	if h.m.vp.YOffset == 0 {
		t.Error("f in the transcript did not page down")
	}
}

func TestActionWinsOverReservedKey(t *testing.T) {
	o, ps := withKeys("palette = ctrl+k\n")
	if len(ps) == 0 || !strings.Contains(ps[len(ps)-1].Text, "now runs palette") {
		t.Fatalf("problems: %+v", ps)
	}
	h := newHarness(t, 200, 50, o, longChat())
	h.press("enter")
	h.typeText("keep this")
	h.press("ctrl+k")
	h.mustHave("Commands")
	if h.m.box.Value() != "keep this" {
		t.Errorf("text changed: %q", h.m.box.Value())
	}
	var out strings.Builder
	if WriteKeys(&out, o.Bindings, ps, keys.GhosttyKeys{}) != 1 || !strings.Contains(out.String(), "now runs palette") {
		t.Errorf("tec-h keys did not list the problem:\n%s", out.String())
	}

	o2, _ := withKeys("web.open = f\n")
	var opened []string
	o2.OpenURL = func(u string) error { opened = append(opened, u); return nil }
	h = newHarness(t, 200, 50, o2, longChat())
	h.press("enter", "esc", "4")
	h.m.vp.GotoTop()
	h.press("f")
	if len(opened) != 1 || h.m.vp.YOffset != 0 {
		t.Errorf("f should open the link and not page: opened %v, offset %d", opened, h.m.vp.YOffset)
	}
}

func TestBuiltInKeyCannotBeRebound(t *testing.T) {
	_, ps := withKeys("textarea.DeleteAfterCursor = ctrl+y\n")
	if len(ps) != 1 || !strings.Contains(ps[0].Text, "built-in key, cannot be rebound") {
		t.Errorf("%+v", ps)
	}
}

func TestCustomKeyTogglesPaneAndShowsEverywhere(t *testing.T) {
	o, ps := withKeys("agents.toggle = ctrl+t\n")
	if len(ps) != 0 {
		t.Fatalf("%+v", ps)
	}
	f := mac()
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, o, f)
	h.press("enter", "esc", "a")
	h.mustNot("[a] Agents")
	h.press("ctrl+t")
	h.mustHave("[a] Agents")
	h.press("ctrl+p")
	h.typeText("agents")
	h.mustHave("ctrl+t")
	h.press("esc", "?", "pgdown") // the Agents group starts below the first page since the S3 marker rows
	h.mustHave("ctrl+t")
	var b strings.Builder
	WriteKeys(&b, o.Bindings, ps, keys.GhosttyKeys{})
	if !strings.Contains(b.String(), "agents.toggle\tbrowse/any\tctrl+t\t") {
		t.Errorf("tec-h keys:\n%s", b.String())
	}
}

func TestKeysFileNoticeAtStart(t *testing.T) {
	o, _ := withKeys("no.such = x\nweb.open = ctrl+i\n")
	h := newHarness(t, 200, 50, o, mac())
	h.mustHave("keys file: 2 problems, ? to see")
	h.press("?")
	h.mustHave("Keys file: 2 problems")
	h.mustHave("no.such: unknown action")
}

// Design check S6 #5: help names the keys file that was read ($XDG_CONFIG_HOME when set).
func TestHelpNamesTheKeysFileRead(t *testing.T) {
	o, _ := withKeys("no.such = x\n")
	o.KeysPath = "/Users/x/xdg/tec-h/keys"
	h := newHarness(t, 200, 50, o, mac())
	h.press("?")
	h.mustHave("~/xdg/tec-h/keys")
	h.mustNot("~/.config/tec-h/keys")
}

// Design check S6 r2 #1: a long keys-file path is cut at the start, so the file name stays.
func TestHelpCutsLongKeysPathAtTheStart(t *testing.T) {
	o, _ := withKeys("no.such = x\n")
	o.KeysPath = "/Users/x/" + strings.Repeat("very-long-folder/", 6) + "tec-h/keys"
	h := newHarness(t, 80, 24, o, mac())
	h.press("?")
	h.mustHave("…")
	h.mustHave("folder/tec-h/keys")
}

// Design check S6 #4: problem lines carry no Markdown backticks; a terminal shows them as they are.
func TestKeysProblemsHaveNoBackticks(t *testing.T) {
	o, ps := withKeys("sidebar.toggle = f\nweb.open = ctrl+p\nquit.force = q\nfoo\n")
	if len(ps) < 4 {
		t.Fatalf("setup: problems %v", ps)
	}
	h := newHarness(t, 200, 50, o, mac())
	h.press("?")
	if h.has("`") {
		t.Errorf("backtick in help:\n%s", h.view())
	}
}

// ---- esc is one action with state-dependent meaning ----

func TestBackClearsKeptFilterThenSwapsBack(t *testing.T) {
	h := newHarness(t, 60, 24, Options{}, mac())
	h.press("z", "2", "/")
	h.typeText("gamma")
	h.press("enter")
	if h.m.proj.FilterState().String() != "filter applied" {
		t.Fatalf("filter state %v", h.m.proj.FilterState())
	}
	h.press("esc")
	if !h.m.swapped || h.m.proj.IsFiltered() {
		t.Errorf("first esc: swapped %v filtered %v", h.m.swapped, h.m.proj.IsFiltered())
	}
	h.press("esc")
	if h.m.swapped {
		t.Error("second esc should swap back")
	}
}

func TestPickerEscClearsFilterThenCloses(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, mac())
	h.press("M", "/")
	h.typeText("son")
	h.press("enter")
	h.press("esc")
	h.mustHave("Model for new chats")
	if h.m.picker.IsFiltered() {
		t.Error("filter should be cleared")
	}
	h.press("esc")
	h.mustNot("Model for new chats")
}

func TestQuestionMarkOpensHelpFromKeptFilter(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, mac())
	h.press("2", "/")
	h.typeText("geo")
	h.press("enter", "?")
	h.mustHave("Keys and help")
}

// ---- component key edits ----

func TestBoxKeys(t *testing.T) {
	f := mac()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter")
	h.press("ctrl+p")
	h.mustHave("Commands")
	h.press("esc")
	h.typeText("a")
	h.press("ctrl+j")
	h.typeText("b")
	h.press("up")
	if h.m.box.Line() != 0 {
		t.Errorf("up should move a line, cursor line %d", h.m.box.Line())
	}
	if !strings.Contains(h.m.box.Value(), "\n") {
		t.Error("ctrl+j should add a line")
	}
	h.press("backspace")
	if h.m.box.Value() != "\nb" {
		t.Errorf("backspace in the box: %q", h.m.box.Value())
	}
	h.press("enter")
	if len(f.sends) != 1 {
		t.Errorf("enter should send, sends %v", f.sends)
	}
}

func TestBackspaceInFiltersAndPalette(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, mac())
	h.press("2", "/")
	h.typeText("geox")
	h.press("backspace")
	if v := h.m.proj.FilterInput.Value(); v != "geo" {
		t.Errorf("projects filter: %q", v)
	}
	h.press("esc", "ctrl+p")
	h.typeText("gx")
	h.press("backspace")
	if v := h.m.palette.FilterInput.Value(); v != "g" {
		t.Errorf("palette filter: %q", v)
	}
}

func TestRemovedPaletteKeysStayRemoved(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, mac())
	h.press("ctrl+p")
	h.typeText("gh")
	h.press("tab", "shift+tab", "ctrl+k", "ctrl+j")
	h.mustHave("Commands")
	h.typeText("o")
	if v := h.m.palette.FilterInput.Value(); v != "gho" {
		t.Errorf("filter %q", v)
	}
	if h.m.palette.FilterState().String() != "filtering" {
		t.Errorf("palette left filtering: %v", h.m.palette.FilterState())
	}
}

func TestPaletteListsEveryCommandAction(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, mac())
	h.press("ctrl+p")
	if n := len(h.m.palette.Items()); n != 70 { // worktree.new (R2.WT.U), slash.open (R2.SL.U), plus R2.U's control.fallback, control.rules, control.modes and view.kit, plus run.stop (tec-h R3.U), plus 33 plus order.menu (DESIGN.md 7.8), request.answer, the three view toggles, usage.open, ghostty.down, ghostty.place, keys.edit, keys.reset and view.full, plus guard.stop (tec-h R1.S2), plus marker.next, marker.prev, marker.open (S3), plus view.spinner (S4), plus git-stats' 14
		t.Errorf("%d palette entries, want 70", n)
	}
	h.mustHave("70 commands")
}

func TestPaletteMovesRunsAndCloses(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, mac())
	h.press("ctrl+p", "down", "down")
	if h.m.palette.Index() != 2 {
		t.Errorf("down: index %d", h.m.palette.Index())
	}
	h.press("up")
	if h.m.palette.Index() != 1 {
		t.Errorf("up: index %d", h.m.palette.Index())
	}
	h.press("esc")
	h.mustNot("Commands")
	h.press("ctrl+p")
	h.typeText("settled")
	h.press("enter")
	h.mustNot("Commands")
	h.mustHave("Old settled chat")
}

func TestPaletteFindsActionsAndRunsThem(t *testing.T) {
	var calls []string
	o := Options{Opener: Opener{Name: "Ghostty", Open: func(id, m, p, where, after string, ro bool) (string, bool, error) {
		calls = append(calls, fmt.Sprint(id, m, p, where, ro))
		return "", false, nil
	}}}
	h := newHarness(t, 200, 50, o, mac())
	h.press("enter", "esc", "ctrl+p")
	h.typeText("ghost")
	vis := h.m.palette.VisibleItems()
	var ids []string
	for _, it := range vis {
		ids = append(ids, it.(cmdItem).a.ID)
	}
	sort.Strings(ids)
	if strings.Join(ids, ",") != "ghostty.down,ghostty.place,ghostty.split,ghostty.tab" {
		t.Fatalf("ghost finds %v", ids)
	}
	h.press("enter")
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "t1local/Users/x/.t3/scratch") {
		t.Errorf("ghostty calls %v", calls)
	}
	h.press("ctrl+p")
	h.typeText("zzz")
	h.mustHave(`No command matches "zzz".`)
	h.mustHave("backspace edits the filter, esc closes.")
	h.press("esc", "ctrl+p")
	h.typeText("model")
	h.mustHave("model.pick")
}

// Design check S6 #3: palette matches keep the help order (split before tab), as the design frame shows.
func TestPaletteMatchesKeepHelpOrder(t *testing.T) {
	h := newHarness(t, 80, 24, Options{}, mac())
	h.press("ctrl+p")
	h.typeText("ghost")
	var ids []string
	for _, it := range h.m.palette.VisibleItems() {
		ids = append(ids, it.(cmdItem).a.ID)
	}
	if strings.Join(ids, ",") != "ghostty.split,ghostty.tab,ghostty.down,ghostty.place" {
		t.Errorf("ghost lists %v, want split, tab, down, place", ids)
	}
}

// Design check S6 #7: the small-window notice names the size tec-h really needs (tooSmall).
func TestSmallNoticeNamesTheRealMinimum(t *testing.T) {
	h := newHarness(t, 29, 24, Options{}, mac())
	h.mustHave("tec-h needs 30x12.")
	h = newHarness(t, 30, 12, Options{}, mac())
	h.mustNot("Window too small.")
}

func TestPaletteRunsActionOutOfScopeShowsNotAvailable(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, mac())
	h.press("ctrl+p")
	h.typeText("send the")
	h.press("enter")
	h.mustHave("not available here")
}

func TestPaletteOpensFromTypingModeWithoutSending(t *testing.T) {
	f := mac()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter")
	h.typeText("draft")
	h.press("ctrl+p")
	h.mustHave("Commands")
	h.press("esc")
	if len(f.sends) != 0 || h.m.box.Value() != "draft" {
		t.Errorf("sends %v box %q", f.sends, h.m.box.Value())
	}
}

// ---- help ----

func TestHelpListsEveryActionAndReservedKey(t *testing.T) {
	h := newHarness(t, 80, 24, Options{}, mac())
	lines := h.m.helpLines(72)
	if len(lines) != 199 { // the 3 worktree actions plus 2 wrapped texts (R2.WT.U), plus the 5 slash.* plus 1 wrapped text (R2.SL.U), plus kit.modes and kit.account (tec-h R2.U.F1), view.kit, kit.fallback and the 3 control.* actions plus 1 wrapped text (tec-h R2.U), plus run.stop's 1 (tec-h R3.U), plus DESIGN.md 7.9's 122 for 39 actions, plus the 8 actions and 3 wrapped texts of the all-machines task, plus 5 + 8 of usage-ghostty, plus keys.edit and keys.reset (chat-readability S1), plus view.full's 3 (chat-readability S2), plus guard.stop's 1 (tec-h R1.S2), plus the 3 marker actions and 2 wrapped texts (S3), plus view.spinner (S4), plus git-stats' 14 actions, 2 groups (heading and blank each) and 3 wrapped texts
		t.Errorf("help at 80 columns has %d lines, want 199", len(lines))
	}
	text := strings.Join(lines, "\n")
	var descs []string // the text column, wrapped lines joined, so a wrapped text reads whole
	for _, l := range lines {
		if r := []rune(l); len(r) > 19+29 {
			descs = append(descs, strings.TrimSpace(string(r[19:19+29])))
		}
	}
	descText := strings.Join(descs, " ")
	for _, a := range Actions() {
		if !strings.Contains(descText, a.Desc) {
			t.Errorf("help lacks action %s (%q)", a.ID, a.Desc)
		}
	}
	for _, g := range []string{"Lists  built in, cannot be rebound", "Scroll  built in, cannot be rebound", "Editing  built in, cannot be rebound"} {
		if !strings.Contains(text, g) {
			t.Errorf("help lacks %q", g)
		}
	}
	h.press("?")
	h.mustHave("Keys and help")
	h.mustHave("/199")
}

func TestHelpScrollsAt80x24(t *testing.T) {
	h := newHarness(t, 80, 24, Options{}, mac())
	h.press("?")
	a := h.lines()[22-1]
	_ = a
	pos := func() string {
		for _, l := range h.lines() {
			if i := strings.LastIndex(l, "/199"); i > 0 {
				return l[i-4 : i+4]
			}
		}
		return ""
	}
	first := pos()
	h.press("j") // DESIGN §7.21: j moves the selection; the list scrolls only to keep it in view
	if h.m.ke.sel != 1 || h.m.help.YOffset != 0 {
		t.Errorf("j: sel %d offset %d", h.m.ke.sel, h.m.help.YOffset)
	}
	h.press("pgdown")
	if h.m.help.YOffset <= 1 || pos() == first {
		t.Errorf("pgdown: offset %d, footer %q -> %q", h.m.help.YOffset, first, pos())
	}
	h.press("?")
	h.mustNot("Keys and help")
}

func TestQuestionMarkTypesInTheBox(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, mac())
	h.press("enter")
	h.typeText("why?")
	h.mustNot("Keys and help")
	if h.m.box.Value() != "why?" {
		t.Errorf("box %q", h.m.box.Value())
	}
}

// ---- agent pane ----

func agentHarness(t *testing.T, w, hh int, f *fakeBE) *harness {
	f.tree = sampleTree()
	h := newHarness(t, w, hh, Options{}, f)
	return h
}

func TestAgentPaneFocusRules(t *testing.T) {
	h := agentHarness(t, 200, 50, mac())
	h.press("enter", "esc") // chat open, transcript focus
	h.press("3")
	h.press("a")
	if h.m.focus != pAgents || !h.m.paneOpen {
		t.Fatalf("a from Chats: focus %v open %v", h.m.focus, h.m.paneOpen)
	}
	h.press("a")
	if h.m.paneOpen || h.m.focus != pTranscript {
		t.Errorf("a inside closes: open %v focus %v", h.m.paneOpen, h.m.focus)
	}
	h.press("a")
	h.press("shift+tab") // agents -> transcript
	if h.m.focus != pTranscript {
		t.Errorf("shift+tab: %v", h.m.focus)
	}
	h.press("tab")
	if h.m.focus != pAgents {
		t.Errorf("tab from transcript: %v", h.m.focus)
	}
	h.press("tab")
	if h.m.focus != pBox {
		t.Errorf("tab from agents: %v", h.m.focus)
	}
}

func TestAgentPaneNarrowOpenAndBack(t *testing.T) {
	h := agentHarness(t, 80, 24, mac())
	h.press("enter", "esc", "a")
	h.mustHave("[a] Agents  10, 5 running")
	h.mustNot("[4]")
	h.press("j", "j")
	row := h.m.agents.Index()
	h.press("enter")
	h.mustHave("read-only")
	h.mustNot("[a] Agents")
	if h.m.focus != pTranscript {
		t.Errorf("focus %v", h.m.focus)
	}
	h.tick(tkAgents)
	h.press("esc")
	h.mustHave("[a] Agents")
	h.mustHave("S1.R2 designer")
	if h.m.focus != pAgents || h.m.agents.Index() != row {
		t.Errorf("back: focus %v row %d want %d", h.m.focus, h.m.agents.Index(), row)
	}
}

func TestAgentPaneSplitOpenKeepsPane(t *testing.T) {
	f := mac()
	h := agentHarness(t, 200, 50, f)
	h.press("enter", "esc", "a", "enter")
	h.mustHave("[a] Agents")
	h.mustHave("read-only: agent thread")
	f.tree.Agents[2].Status = "failed" // the parent's tree changes while the agent thread is open
	h.tick(tkAgents)                   // the poll keeps the parent's tree and shows the change
	h.mustHave("S1.R2 designer")
	h.mustHave("10, 4 running")
	h.mustNot("No agents in this chat yet.")
	if h.m.focus != pTranscript {
		t.Errorf("focus %v", h.m.focus)
	}
	h.press("esc")
	if h.m.chat.readOnly || h.m.focus != pTranscript {
		t.Errorf("back: readOnly %v focus %v", h.m.chat.readOnly, h.m.focus)
	}
}

func TestAgentThreadIsReadOnly(t *testing.T) {
	f := mac()
	show := f.show
	f.show = func(id string, n int) (data.ThreadState, error) {
		st, err := show(id, n)
		if id != "t1" { // the agent's brief, sent by the chat it belongs to (sender row 11)
			st.Messages = []data.Message{{ID: "b1", Role: "user", By: "agent", Source: "mcp", Sender: "t1", SenderLabel: "T3 CLI Availability", At: t0, Text: "Write the plan"}}
		}
		return st, err
	}
	h := agentHarness(t, 200, 50, f)
	h.press("enter", "esc", "a", "enter", "i")
	h.typeText("hi")
	h.press("enter")
	h.mustHave("agent threads are read-only")
	if len(f.sends) != 0 {
		t.Errorf("sent %v", f.sends)
	}
	h.mustHave("── T3 CLI Availability · 17:53 ──") // the user-role label inside an agent thread names its sender
	h.mustNot("── you")
}

func TestAgentCollapseHidesChildren(t *testing.T) {
	h := agentHarness(t, 200, 50, mac())
	h.press("enter", "esc", "a", "j")
	h.mustHave("Fetch Google")
	h.press("h")
	h.mustNot("Fetch Google")
	h.mustNot("Measure gl")
	h.press("l")
	h.mustHave("Fetch Google")
	h.mustHave("Measure gl")
}

// shownRows lists, in screen order, the numbers of the rows titled "<prefix>NN" in the view
// (each once: the agent pane's detail area repeats the selected row's title).
func shownRows(v, prefix string) []int {
	var out []int
	seen := map[int]bool{}
	for _, l := range strings.Split(v, "\n") {
		if i := strings.Index(l, prefix); i >= 0 {
			var n int
			if _, err := fmt.Sscanf(l[i+len(prefix):], "%d", &n); err == nil && !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

// Design check S6 #1: the lists scroll, so the last row sits at the bottom of a full window, and "N of M" counts the rows shown.
func TestListsScrollToAFullWindow(t *testing.T) {
	f := mac()
	tr := data.AgentTree{}
	for i := 0; i < 41; i++ {
		tr.Agents = append(tr.Agents, data.Agent{ThreadID: fmt.Sprint("x", i), Depth: 1, Status: "completed", Title: fmt.Sprintf("agent %02d", i), Model: "claude-opus-5-5"})
	}
	f.tree = tr
	var ts []data.Thread
	for i := 0; i < 62; i++ {
		ts = append(ts, data.Thread{ID: fmt.Sprint("c", i), Title: fmt.Sprintf("chat %02d", i), Status: "completed", UpdatedAt: t0.Add(-time.Duration(i) * time.Minute)})
	}
	f.threads["/Users/x/.t3/scratch"] = ts
	h := newHarness(t, 200, 50, Options{}, f)

	check := func(what, prefix string, total int) {
		t.Helper()
		rows := shownRows(h.view(), prefix)
		if len(rows) == 0 || rows[len(rows)-1] != total-1 {
			t.Fatalf("%s: last row not shown: %v\n%s", what, rows, h.view())
		}
		if want := fmt.Sprintf("%d of %d", len(rows), total); !h.has(want) || len(rows) < 30 {
			t.Errorf("%s: %d rows shown, label %q missing\n%s", what, len(rows), want, h.view())
		}
	}
	h.press("G")
	check("chats", "chat ", 62)
	h.press("g")
	n := len(shownRows(h.view(), "chat "))
	h.press("f") // a page key turns the window with it, as far as a full window allows
	if rows := shownRows(h.view(), "chat "); len(rows) != n || rows[0] != min(n, 62-n) || h.m.chats.Index() != n {
		t.Errorf("chats after f: rows %v, selected %d, want %d rows from %d", rows, h.m.chats.Index(), n, min(n, 62-n))
	}
	h.press("b")
	for range n {
		h.press("j") // a row key past the bottom scrolls by one row
	}
	if rows := shownRows(h.view(), "chat "); rows[0] != 1 || h.m.chats.Index() != n {
		t.Errorf("chats after %d j: rows %v, selected %d", n, rows, h.m.chats.Index())
	}
	f.threads = mac().threads // the agent tree belongs to t1
	h = newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "a", "G")
	check("agents", "agent ", 41)
}

func TestAgentPanePagesWithPgdn(t *testing.T) {
	f := mac()
	tr := data.AgentTree{}
	for i := 0; i < 40; i++ {
		tr.Agents = append(tr.Agents, data.Agent{ThreadID: fmt.Sprint("x", i), Depth: 1, Status: "completed", Title: fmt.Sprint("agent ", i), Model: "claude-opus-5-5"})
	}
	f.tree = tr
	h := newHarness(t, 80, 24, Options{}, f)
	h.press("enter", "esc", "a", "pgdown")
	if h.m.agents.Paginator.Page != 1 {
		t.Errorf("pgdown: page %d", h.m.agents.Paginator.Page)
	}
	h.press("pgup")
	if h.m.agents.Paginator.Page != 0 {
		t.Errorf("pgup: page %d", h.m.agents.Paginator.Page)
	}
}

func TestAgentTreeUnavailableStates(t *testing.T) {
	f := mac()
	f.treeErr = errors.New("devbox answered: unknown verb agents")
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "a")
	h.mustHave("Agent tree unavailable.")
	h.mustHave("unknown verb agents")
	if !h.m.machines[0].Machine().Reachable {
		t.Error("the machine must stay reachable")
	}

	f2 := mac()
	f2.noAgents = true
	h = newHarness(t, 200, 50, Options{}, f2)
	h.press("enter", "esc", "a")
	h.mustHave("Agent tree unavailable.")

	f3 := mac()
	h = newHarness(t, 200, 50, Options{}, f3)
	h.press("enter", "esc", "a")
	h.mustHave("No agents in this chat yet.")
}

func TestHostileAgentTextCannotMoveTheGrid(t *testing.T) {
	f := mac()
	f.tree = data.AgentTree{Agents: []data.Agent{
		{ThreadID: "z", Depth: 1, Status: "running", Role: "engineer", BoardID: "S3", Model: "claude-opus-5-5", Provider: "claudeAgent", Title: "t\x1b[2Jx\ty",
			Goal: "go\x1b[31mred\u009b\ttab\nnewline", Progress: "p\x1b]0;x\x07"},
	}}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "a")
	v := h.view()
	if strings.ContainsAny(v, "\x1b\x9b\x07\t") {
		t.Errorf("control byte reached the screen: %q", v)
	}
	assertGrid(t, "hostile", v, 200, 50, 0, 199)

	// the same tree with every control character already replaced by a space draws the identical frame
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
				return ' '
			}
			return r
		}, s)
	}
	g := f.tree.Agents[0]
	g.Title, g.Goal, g.Progress = clean(g.Title), clean(g.Goal), clean(g.Progress)
	f2 := mac()
	f2.tree = data.AgentTree{Agents: []data.Agent{g}}
	h2 := newHarness(t, 200, 50, Options{}, f2)
	h2.press("enter", "esc", "a")
	if h2.view() != v {
		t.Errorf("a control byte changed other cells:\n%s\n---\n%s", v, h2.view())
	}
}

func TestAgentPaneWidthChangesAndPersists(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state.json")
	f := mac()
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{StatePath: state}, f)
	h.press("enter", "esc", "3", ">")
	h.mustHave("agent pane is closed")
	h.press("a")
	width := func() int {
		for _, l := range h.lines() {
			if i := strings.Index(l, "[a] Agents"); i > 0 {
				return len([]rune(l)) - (len([]rune(l[:i])) - 3)
			}
		}
		return 0
	}
	if w := width(); w != 54 {
		t.Errorf("40%% of 136 = 54, got %d", w)
	}
	h.press(">", ">")
	h.mustHave("agents 50%")
	if s, ok := loadState(state); !ok || s.Pct != 50 {
		b, _ := os.ReadFile(state)
		t.Errorf("state file %q", b)
	}
	if w := width(); w != 68 {
		t.Errorf("50%% of 136 = 68, got %d", w)
	}
	for i := 0; i < 10; i++ {
		h.press(">")
	}
	h.mustHave("agent pane at 70%")
	for i := 0; i < 10; i++ {
		h.press("<")
	}
	h.mustHave("agent pane at 25%")
	h.press(">", "<")
	h.mustHave("held at 44 columns (minimum)")
	if w := width(); w != 44 {
		t.Errorf("minimum width: %d", w)
	}
	// a new start reads the file
	os.WriteFile(state, []byte(`{"agentPanePct": 50}`), 0o600)
	h2 := newHarness(t, 200, 50, Options{StatePath: state}, f)
	if h2.m.pct != 50 {
		t.Errorf("restart pct %d", h2.m.pct)
	}
}

func TestMinimumKeepsTranscriptAt36(t *testing.T) {
	if w, held := agentWidth(136, 70); w != 95 || held {
		t.Errorf("70%% of 136: %d %v", w, held)
	}
	if w, held := agentWidth(82, 70); w != 46 || !held {
		t.Errorf("transcript minimum: %d %v", w, held)
	}
	if w, _ := agentWidth(136, 25); w != 44 {
		t.Errorf("pane minimum: %d", w)
	}
}

func TestChatTickAdvancesRunningWorkTime(t *testing.T) {
	f := mac()
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "a")
	h.mustHave("43m")
	h.now = h.now.Add(2 * time.Minute)
	h.tick(tkSecond)
	h.mustHave("45m")
	h.mustHave("late 25m")
}

// A send that returns while an agent thread is open still settles on its own chat.
func TestSendResultSettlesOnItsChatWhileAnAgentThreadIsOpen(t *testing.T) {
	for _, fail := range []bool{false, true} {
		h := agentHarness(t, 200, 50, mac())
		h.press("enter", "esc", "a")
		c := h.m.chat
		p := &pend{text: "typed text", sending: true}
		c.pending = append(c.pending, p)
		h.m.sendBusy = true
		h.press("enter") // read an agent thread; c is now the parent
		if h.m.chat == c {
			t.Fatal("agent thread did not open")
		}
		msg := sendMsg{c: c, p: p, res: data.SendResult{RunID: "r9", Delivery: "queued"}}
		if fail {
			msg = sendMsg{c: c, p: p, err: errors.New("ssh timed out")}
		}
		h.send(msg)
		if h.m.sendBusy {
			t.Error("sendBusy stuck")
		}
		h.press("esc") // back to the parent chat
		h.mustNot("sending…")
		if fail {
			h.mustHave("Couldn't send: ssh timed out")
			if h.m.box.Value() != "typed text" {
				t.Errorf("text lost: %q", h.m.box.Value())
			}
		} else if len(c.pending) == 1 && (c.pending[0].sending || c.pending[0].runID != "r9") {
			t.Errorf("entry not settled: %+v", c.pending[0])
		}
	}
}

// Ghostty and the web link use the parent chat while an agent thread is open, so no writable pane opens on an agent.
func TestOpenElsewhereUsesParentWhileAgentThreadOpen(t *testing.T) {
	var ids, links []string
	o := Options{Opener: Opener{Name: "Ghostty", Open: func(id, m, p, where, after string, ro bool) (string, bool, error) {
		ids = append(ids, id)
		return "", false, nil
	}},
		OpenURL: func(u string) error { links = append(links, u); return nil }}
	f := mac()
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, o, f)
	h.press("enter", "esc", "a", "enter") // agent thread open, focus on the transcript
	h.press("v", "w")
	if len(ids) != 1 || ids[0] != "t1" {
		t.Errorf("ghostty opened %v, want the parent chat t1", ids)
	}
	if len(links) != 1 || links[0] != "https://example.com/t1" {
		t.Errorf("web opened %v", links)
	}
}

// QA r1 finding 3: a running agent past its history ETA shows "~late <n>m" (plan 2b.4, 3.11).
func TestHistoryETAShowsTildeLate(t *testing.T) {
	f := mac()
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "a")
	h.mustHave("~18:03")
	h.now = h.now.Add(17 * time.Minute)
	h.tick(tkSecond)
	h.mustHave("~late 7m")
	h.mustNot("~18:03")
}

// QA r1 finding 4: one problem is "1 problem", in the notice and in help.
func TestKeysFileNoticeSingular(t *testing.T) {
	o, _ := withKeys("no.such = x\n")
	h := newHarness(t, 200, 50, o, mac())
	h.mustHave("keys file: 1 problem, ? to see")
	h.press("?")
	h.mustHave("Keys file: 1 problem ")
}
