package ui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/keys"

	tea "github.com/charmbracelet/bubbletea"
)

// macGhostty is the Mac's Ghostty as the fixture of internal/keys reads it, with Option not sent as alt (rule A1).
func macGhostty() keys.GhosttyKeys {
	return keys.GhosttyKeys{Rewritten: map[string]string{"alt+left": "alt+b", "alt+right": "alt+f"}, Swallowed: map[string]string{}, Alt: keys.AltNotSent}
}

// keysHome points the keys file at a temp folder holding body ("" = no file) and returns the file's path.
func keysHome(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	p := filepath.Join(dir, "tec-h", "keys")
	if body != "" {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// withAction adds a fixture action to the registry for one test (actions from later tasks, such as view.stats).
func withAction(t *testing.T, a Action) {
	old := actions
	actions = append(append([]Action(nil), actions...), a)
	t.Cleanup(func() { actions = old })
}

// helpWith starts tec-h with the keys file keysHome set up and Ghostty facts g (nil = none), then opens help.
func helpWith(t *testing.T, w, h int, g *keys.GhosttyKeys) *harness {
	t.Helper()
	b, ps := keys.Load(Specs(Actions()), Reserved())
	o := Options{Bindings: b, Problems: ps, KeysPath: keys.Path()}
	if g != nil {
		gg := *g
		o.Ghostty = func(context.Context) keys.GhosttyKeys { return gg }
	}
	hn := newHarness(t, w, h, o, mac())
	hn.press("?")
	return hn
}

// selectAction moves the help selection onto action id with j.
func (h *harness) selectAction(id string) {
	h.t.Helper()
	for range 400 {
		if it := h.m.ke.items[h.m.ke.sel]; it.act != nil && it.act.ID == id {
			return
		}
		h.press("j")
	}
	h.t.Fatalf("no help row for %s", id)
}

func readKeys(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// stripText is the edit strip under help's ├─┤ rule, its lines joined and spaces folded, so wrapped text reads whole.
func (h *harness) stripText() string {
	var out []string
	in := false
	for _, l := range h.lines() {
		switch {
		case strings.Contains(l, "├"):
			in = true
		case strings.Contains(l, "╰"):
			in = false
		case in:
			out = append(out, strings.Trim(strings.TrimSpace(l), "│"))
		}
	}
	return strings.Join(strings.Fields(strings.Join(out, " ")), " ")
}

func (h *harness) stripHas(s string) {
	h.t.Helper()
	if !strings.Contains(h.stripText(), s) {
		h.t.Fatalf("strip lacks %q:\n%s", s, h.view())
	}
}

func (h *harness) stripNot(s string) {
	h.t.Helper()
	if strings.Contains(h.stripText(), s) {
		h.t.Fatalf("strip has %q:\n%s", s, h.view())
	}
}

// helpRow is the help list line that holds text, "" when none does.
func (h *harness) helpRow(text string) string {
	for _, l := range h.m.helpText {
		if strings.Contains(l, text) {
			return l
		}
	}
	return ""
}

func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	switch msg := cmd().(type) {
	case tea.QuitMsg:
		return true
	case tea.BatchMsg:
		for _, c := range msg {
			if isQuit(c) {
				return true
			}
		}
	}
	return false
}

func TestHelpEditFree(t *testing.T) {
	p := keysHome(t, "")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("chat.new")
	h.press("enter", "J")
	if !strings.Contains(readKeys(t, p), "\nchat.new = J\n") {
		t.Fatalf("keys file: %q", readKeys(t, p))
	}
	h.mustHave("Saved: New chat in this project is now J")
	if row := h.helpRow("New chat in this project"); !strings.HasPrefix(strings.TrimSpace(row), "J ") {
		t.Errorf("help row %q", row)
	}
	h.stripHas("chat.new default n keys file line 2")
	if h.m.firstKey("chat.new") != "J" {
		t.Errorf("binding %q", h.m.firstKey("chat.new"))
	}
}

// DESIGN §7.21 Status message: Saved and Reset are fg; "is fixed" stays warning.
func TestHelpSavedFlashIsFg(t *testing.T) {
	keysHome(t, "")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("chat.new")
	h.press("enter", "J")
	if h.m.statusStyle().GetForeground() != sFg.GetForeground() {
		t.Error("Saved is not fg")
	}
	h.press("backspace")
	h.mustHave("Reset: New chat in this project is n again")
	if h.m.statusStyle().GetForeground() != sFg.GetForeground() {
		t.Error("Reset is not fg")
	}
	h.selectAction("quit.force")
	h.press("enter")
	if h.m.statusStyle().GetForeground() != sWarn.GetForeground() {
		t.Error("is fixed is not warning")
	}
}

// Code check S1 r1 #1: keys.edit and keys.reset run from the palette opened over help act on help's row, and help stays.
func TestHelpEditFromPalette(t *testing.T) {
	p := keysHome(t, "chat.new = J\n")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("chat.new")
	h.press("ctrl+p")
	h.typeText("Change the selected key")
	h.press("enter")
	if h.m.overlay != ovHelp || h.m.ke.mode != edRecord {
		t.Fatalf("keys.edit: overlay %v mode %v", h.m.overlay, h.m.ke.mode)
	}
	h.stripHas("Press the new key. esc cancels.")
	h.press("Q")
	if !strings.Contains(readKeys(t, p), "chat.new = Q") || h.m.overlay != ovHelp {
		t.Fatalf("recorded: file %q overlay %v", readKeys(t, p), h.m.overlay)
	}

	h.press("ctrl+p")
	h.typeText("Put back the default key")
	h.press("enter")
	if h.m.overlay != ovHelp || strings.Contains(readKeys(t, p), "chat.new") {
		t.Fatalf("keys.reset: overlay %v file %q", h.m.overlay, readKeys(t, p))
	}
	h.mustHave("Reset: New chat in this project is n again")
}

func TestHelpRecorderRefusesTypedText(t *testing.T) {
	p := keysHome(t, "")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("focus.next")
	h.press("enter", "J")
	h.stripHas("Next panel also works while typing, so it cannot use J. Pick another key.")
	h.mustNot("Saved")
	if readKeys(t, p) != "" {
		t.Fatalf("keys file written: %q", readKeys(t, p))
	}
	h.press("f2") // still listening
	if !strings.Contains(readKeys(t, p), "\nfocus.next = f2\n") {
		t.Fatalf("keys file: %q", readKeys(t, p))
	}
}

func TestHelpEditClashSwap(t *testing.T) {
	p := keysHome(t, "")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("chat.new")
	h.press("enter", "s")
	h.stripHas("s is used by Show or hide settled chats (browsing).")
	h.stripHas("Swap (Show or hide settled chats gets n)")
	h.press("enter")
	if got := readKeys(t, p); !strings.Contains(got, "\nchat.new = s\n") || !strings.Contains(got, "\nchats.settled = n\n") {
		t.Fatalf("keys file: %q", got)
	}
	if h.m.firstKey("chat.new") != "s" || h.m.firstKey("chats.settled") != "n" {
		t.Errorf("bindings %q %q", h.m.firstKey("chat.new"), h.m.firstKey("chats.settled"))
	}

	// rule K1: Next panel works while typing, so it cannot take n
	h.selectAction("chat.new")
	h.press("enter", "tab")
	h.stripHas("Swap is off: Next panel also works while typing, so it cannot take s.")
	if c := h.m.ke.clash; c.rows[c.cur].kind == rowSwap {
		t.Error("cursor on the disabled Swap row")
	}
}

func TestHelpEditSwapNotStorable(t *testing.T) {
	withAction(t, Action{"stats.x", gView, "Stats view", sc("browse/any"), ks("#"), false, true})
	p := keysHome(t, "chat.new = S\n")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("stats.x")
	h.press("enter", "S")
	h.stripHas("S is used by New chat in this project (browsing).")
	h.stripHas("Swap is off: the keys file cannot hold #.")
	if err := keys.Save(p, map[string][]string{"chat.new": {"#"}}, nil); err != keys.ErrKeyNotStorable {
		t.Errorf("Save #: %v", err)
	}
}

func TestHelpResetHashDefault(t *testing.T) {
	withAction(t, Action{"stats.x", gView, "Stats view", sc("browse/any"), ks("#"), false, true})
	p := keysHome(t, "stats.x = S\n")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("stats.x")
	h.press("backspace")
	if got := readKeys(t, p); strings.Contains(got, "stats.x") {
		t.Fatalf("line kept: %q", got)
	}
	if h.m.firstKey("stats.x") != "#" {
		t.Errorf("stats.x %q", h.m.firstKey("stats.x"))
	}
	h.mustHave("Reset: Stats view is # again")
}

func TestHelpSuggestNoAlt(t *testing.T) {
	notSent := "No alt+ keys offered: Ghostty types a character for Option+key on this keyboard. Setting macos-option-as-alt = true in Ghostty's config changes that."
	unknown := "No alt+ keys offered: tec-h cannot tell whether your terminal sends Option as alt."
	for _, c := range []struct {
		alt      keys.AltMode
		has, not []string
	}{
		{keys.AltNotSent, []string{notSent}, []string{"Use alt+", unknown}},
		{keys.AltUnknown, []string{unknown}, []string{"Use alt+", notSent}},
		{keys.AltSent, []string{"Use alt+s"}, []string{notSent, unknown}},
	} {
		keysHome(t, "")
		g := macGhostty()
		g.Alt = c.alt
		h := helpWith(t, 200, 50, &g)
		h.selectAction("chat.new")
		h.press("enter", "s")
		for _, s := range c.has {
			h.stripHas(s)
		}
		for _, s := range c.not {
			h.stripNot(s)
		}
	}
}

func TestHelpRowAltFlag(t *testing.T) {
	note := "Ghostty types a character for Option+1 on this keyboard; tec-h never sees alt+1"
	keysHome(t, "")
	g := macGhostty()
	h := helpWith(t, 200, 50, &g)
	if !strings.Contains(strings.Join(strings.Fields(strings.Join(h.m.helpText, " ")), " "), note) { // the note may wrap
		t.Errorf("help lacks %q", note)
	}
	var b bytes.Buffer
	def, _ := keys.Parse(strings.NewReader(""), Specs(Actions()), Reserved())
	WriteKeys(&b, def, nil, g)
	if !strings.Contains(b.String(), "note\tfocus.alt.1\t"+note+"\n") {
		t.Errorf("tec-h keys lacks the note:\n%s", b.String())
	}

	g.Alt = keys.AltUnknown
	h = helpWith(t, 200, 50, &g)
	if strings.Contains(strings.Join(h.m.helpText, " "), "Option+") {
		t.Error("unknown: Option note shown")
	}
}

func TestHelpEditTakeAnyway(t *testing.T) {
	p := keysHome(t, "")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("chat.new")
	h.press("enter", "s")
	h.stripHas("Take it anyway (Show or hide settled chats will have no key)")
	for h.m.ke.clash.rows[h.m.ke.clash.cur].kind != rowTake {
		h.press("j")
	}
	h.press("enter")
	if got := readKeys(t, p); !strings.Contains(got, "\nchat.new = s\n") || !strings.Contains(got, "\nchats.settled =\n") {
		t.Fatalf("keys file: %q", got)
	}
	if len(h.m.keysOf("chats.settled")) != 0 {
		t.Errorf("chats.settled keeps %q", h.m.keysOf("chats.settled"))
	}
	h.mustHave("Show or hide settled chats will have no key")
}

func TestHelpEditReservedOnlySuggest(t *testing.T) {
	keysHome(t, "")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("chat.new")
	h.press("enter", "/")
	h.stripHas("/ is built into lists (Filter) and cannot be taken.")
	h.stripHas("Cancel")
	h.stripNot("Swap")
	h.stripNot("Take it anyway")
	for _, r := range h.m.ke.clash.rows {
		if r.kind != rowUse && r.kind != rowCancel && r.kind != rowInfo {
			t.Errorf("row %+v", r)
		}
	}
}

func TestHelpEditFixed(t *testing.T) {
	p := keysHome(t, "")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("quit.force")
	h.press("enter")
	h.mustHave("Quit now is fixed")
	if h.m.ke.mode != edIdle {
		t.Error("recorder started on a fixed action")
	}
	h.press("backspace")
	h.mustHave("Quit now is fixed")
	if readKeys(t, p) != "" {
		t.Error("keys file written")
	}
}

func TestHelpEditEscCancels(t *testing.T) {
	p := keysHome(t, "")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("chat.new")
	h.press("enter")
	h.stripHas("Press the new key. esc cancels.")
	h.press("esc")
	if h.m.ke.mode != edIdle || h.m.overlay != ovHelp {
		t.Errorf("mode %v overlay %v", h.m.ke.mode, h.m.overlay)
	}
	h.press("enter", "s", "esc") // the clash panel cancels too
	if h.m.ke.mode != edIdle || h.m.overlay != ovHelp || readKeys(t, p) != "" {
		t.Errorf("clash esc: mode %v overlay %v file %q", h.m.ke.mode, h.m.overlay, readKeys(t, p))
	}
}

func TestHelpRecorderTakesRawKeys(t *testing.T) {
	for _, k := range []string{"q", "?", "ctrl+p", "alt+1"} {
		keysHome(t, "")
		h := helpWith(t, 200, 50, nil)
		h.selectAction("chat.new")
		h.press("enter", k)
		if h.m.overlay != ovHelp || h.m.ke.mode != edClash {
			t.Errorf("%s: overlay %v mode %v", k, h.m.overlay, h.m.ke.mode)
		}
		h.stripHas(k + " is used by")
	}
}

func TestHelpRecorderRefusesHashComma(t *testing.T) {
	p := keysHome(t, "")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("chat.new")
	h.press("enter", "#")
	h.stripHas("The keys file cannot hold # or ,. Pick another key.")
	h.press(",")
	h.stripHas("The keys file cannot hold # or ,. Pick another key.")
	if h.m.ke.mode != edRecord || readKeys(t, p) != "" {
		t.Errorf("mode %v file %q", h.m.ke.mode, readKeys(t, p))
	}
}

func TestHelpRecorderAlsoSentNote(t *testing.T) {
	p := keysHome(t, "")
	g := macGhostty()
	h := helpWith(t, 200, 50, &g)
	h.selectAction("chat.new")
	h.press("enter", "alt+b")
	if !strings.Contains(readKeys(t, p), "\nchat.new = alt+b\n") {
		t.Fatalf("keys file %q", readKeys(t, p))
	}
	h.stripHas("Ghostty also sends alt+b for alt+left. tec-h saved alt+b, the key it receives.")
	h.press("enter", "tab")
	h.stripHas("tab is used by Next panel (browsing, box).")
	h.stripHas("Terminals also send tab for ctrl+i")
}

func TestHelpRowGhosttyFlag(t *testing.T) {
	keysHome(t, "chat.new = alt+left\n")
	g := macGhostty()
	h := helpWith(t, 200, 50, &g)
	if !strings.Contains(strings.Join(h.m.helpText, " "), "Ghostty turns alt+left into alt+b; tec-h never sees alt+left") {
		t.Errorf("help lacks the note:\n%s", h.view())
	}
}

func TestKeysOutGhosttyFlag(t *testing.T) {
	b, ps := keys.Parse(strings.NewReader("chat.new = alt+left\nrefresh = ctrl+g\n"), Specs(Actions()), Reserved())
	g := macGhostty()
	g.Swallowed = map[string]string{"ctrl+g": "new_tab"}
	var out bytes.Buffer
	WriteKeys(&out, b, ps, g)
	for _, want := range []string{"note\tchat.new\tGhostty turns alt+left into alt+b; tec-h never sees alt+left\n", "note\trefresh\tGhostty uses ctrl+g for new_tab; tec-h never sees it\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("tec-h keys lacks %q:\n%s", want, out.String())
		}
	}
}

func TestHelpReset(t *testing.T) {
	p := keysHome(t, "# mine\nchat.new = J\n")
	h := helpWith(t, 200, 50, nil)
	h.selectAction("chat.new")
	h.stripHas("chat.new default n keys file line 2")
	h.press("backspace")
	if got := readKeys(t, p); got != "# mine\n" {
		t.Fatalf("keys file %q", got)
	}
	h.mustHave("Reset: New chat in this project is n again")
	h.stripNot("keys file line")
	if h.m.firstKey("chat.new") != "n" {
		t.Errorf("chat.new %q", h.m.firstKey("chat.new"))
	}
}

func TestHelpSaveError(t *testing.T) {
	p := keysHome(t, "chat.new = J\n")
	dir := filepath.Dir(p)
	os.Chmod(dir, 0o500)
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	h := helpWith(t, 200, 50, nil)
	h.selectAction("chat.new")
	h.press("enter", "Q")
	if h.m.statusMsg != "tec-h could not save the keys file. Nothing changed." || !h.m.statusErr {
		t.Errorf("flash %q err %v", h.m.statusMsg, h.m.statusErr)
	}
	h.stripHas("tec-h could not save the keys file: ")
	h.stripHas("permission denied. Nothing changed.")
	if h.m.firstKey("chat.new") != "J" || readKeys(t, p) != "chat.new = J\n" {
		t.Errorf("binding %q file %q", h.m.firstKey("chat.new"), readKeys(t, p))
	}
}

func TestHelpGhosttyHangs(t *testing.T) {
	keysHome(t, "")
	block := make(chan struct{})
	defer close(block)
	o := Options{GhosttyTimeout: 50 * time.Millisecond, Ghostty: func(context.Context) keys.GhosttyKeys {
		<-block
		return macGhostty()
	}}
	h := newHarness(t, 200, 50, o, mac())
	h.press("?")
	h.mustHave("Keys and help")
	if _, cmd := h.m.Update(keyMsg("ctrl+c")); !isQuit(cmd) {
		t.Error("ctrl+c before the facts: no quit")
	}
	was := h.m.ke.sel
	h.press("j")
	if h.m.ke.sel != was+1 {
		t.Errorf("j: sel %d", h.m.ke.sel)
	}
	h.selectAction("chat.new")
	h.press("enter")
	if h.m.ke.mode != edRecord {
		t.Error("recorder did not start")
	}
	h.settle()
	if h.m.ke.gState != ghDone || h.m.ke.g.Alt != keys.AltUnknown {
		t.Errorf("state %v alt %v", h.m.ke.gState, h.m.ke.g.Alt)
	}
	if _, cmd := h.m.Update(keyMsg("ctrl+c")); !isQuit(cmd) {
		t.Error("ctrl+c after the facts: no quit")
	}
}

func TestHelpGhosttyOnce(t *testing.T) {
	keysHome(t, "")
	n := 0
	o := Options{Ghostty: func(context.Context) keys.GhosttyKeys { n++; return macGhostty() }}
	h := newHarness(t, 200, 50, o, mac())
	h.press("?", "?", "?")
	h.settle()
	if n != 1 {
		t.Errorf("Ghostty read %d times", n)
	}
}

func TestHelpFixedRow(t *testing.T) {
	keysHome(t, "")
	h := helpWith(t, 200, 50, nil)
	row := h.helpRow("Quit now")
	if !strings.Contains(row, "anywhere, fixed") || strings.Contains(row, "cannot be rebound") {
		t.Errorf("row %q", row)
	}
	h.selectAction("quit.force")
	// the key row only: with view.full's help row (S2) and git-stats' rows the list scrolls to show "Put back the default key"
	if l := h.lines(); strings.Contains(l[len(l)-1], "change key") || strings.Contains(l[len(l)-1], "default key") {
		t.Errorf("key row %q", l[len(l)-1])
	}
	h.stripHas("Fixed: ctrl+c always quits tec-h, so it cannot be changed.")
	h.press("enter")
	h.mustHave("Quit now is fixed")
}

func TestHelpBuiltInRow(t *testing.T) {
	keysHome(t, "")
	h := helpWith(t, 200, 50, nil)
	for range 400 {
		if it := h.m.ke.items[h.m.ke.sel]; it.act == nil && it.res.Name == "list.Filter" {
			break
		}
		h.press("j")
	}
	h.stripHas("list.Filter built in, cannot be rebound")
	h.mustNot("change key")
	h.press("enter")
	h.mustHave("Filter is built in, cannot be rebound")
}

// The selection stays on screen while it moves, and pgdown moves it with the page.
func TestHelpSelectionStaysInView(t *testing.T) {
	keysHome(t, "")
	h := helpWith(t, 80, 24, nil)
	for range 60 {
		h.press("j")
		it := h.m.ke.items[h.m.ke.sel]
		if it.start < h.m.help.YOffset || it.start >= h.m.help.YOffset+h.m.help.Height {
			t.Fatalf("selected line %d outside %d+%d", it.start, h.m.help.YOffset, h.m.help.Height)
		}
	}
	was := h.m.ke.sel
	h.press("pgdown")
	it := h.m.ke.items[h.m.ke.sel]
	if h.m.ke.sel <= was || it.start < h.m.help.YOffset || it.start >= h.m.help.YOffset+h.m.help.Height {
		t.Errorf("pgdown: sel %d -> %d at line %d, view %d+%d", was, h.m.ke.sel, it.start, h.m.help.YOffset, h.m.help.Height)
	}
	h.press("G")
	if h.m.ke.sel != len(h.m.ke.items)-1 {
		t.Errorf("G: sel %d", h.m.ke.sel)
	}
	h.press("g")
	if h.m.ke.sel != 0 {
		t.Errorf("g: sel %d", h.m.ke.sel)
	}
}

// editFrame is one design frame of plan 1.1.b, drawn from a keys file, Ghostty facts and key presses.
type editFrame struct {
	name, file, sel string // sel: an action ID, or "res:" and a built-in name
	g               func() keys.GhosttyKeys
	acts            []Action // fixture actions of later tasks
	keys            []string
	readOnly        bool
}

func editFrames() []editFrame {
	alt := func(a keys.AltMode) func() keys.GhosttyKeys {
		return func() keys.GhosttyKeys { g := macGhostty(); g.Alt = a; return g }
	}
	stats := []Action{{"stats.x", gView, "Stats view", sc("browse/any"), ks("#"), false, true}, {"stats.rows", gView, "Tokens column on chat and agent rows", sc("browse/any"), ks("S"), false, true}}
	harness := []Action{{"harness.instruct", gView, "Open the task's manager chat", sc("browse/harness"), ks("i"), false, true}}
	return []editFrame{
		{name: "1-select", sel: "chat.new", g: alt(keys.AltNotSent)},
		{name: "2-record", sel: "chat.new", g: alt(keys.AltNotSent), keys: []string{"enter"}},
		{name: "3-saved", sel: "chat.new", g: alt(keys.AltNotSent), keys: []string{"enter", "J"}},
		{name: "4-clash-notsent", sel: "chat.new", g: alt(keys.AltNotSent), keys: []string{"enter", "s"}},
		{name: "4b-clash-sent", sel: "chat.new", g: alt(keys.AltSent), keys: []string{"enter", "s"}},
		{name: "4c-clash-unknown", sel: "chat.new", g: alt(keys.AltUnknown), keys: []string{"enter", "s"}},
		{name: "5-swap-taken", sel: "box.focus", g: alt(keys.AltNotSent), acts: harness, keys: []string{"enter", "n"}},
		{name: "6-reserved", sel: "chat.new", g: alt(keys.AltNotSent), keys: []string{"enter", "/"}},
		{name: "7-alt-note", sel: "chat.new", g: alt(keys.AltNotSent), keys: []string{"enter", "alt+b"}},
		{name: "8-tab-note", sel: "chat.new", g: alt(keys.AltNotSent), keys: []string{"enter", "tab"}},
		{name: "9-swap-hash", sel: "stats.x", g: alt(keys.AltNotSent), acts: stats, keys: []string{"enter", "S"}},
		{name: "10-rewrite-row", file: "chat.new = alt+left\n", sel: "chat.new", g: alt(keys.AltNotSent)},
		{name: "10b-alt-row", sel: "focus.alt.1", g: alt(keys.AltNotSent)},
		{name: "11-swallow-row", file: "refresh = ctrl+g\n", sel: "refresh", g: func() keys.GhosttyKeys {
			g := macGhostty()
			g.Swallowed = map[string]string{"ctrl+g": "new_tab"}
			return g
		}},
		{name: "12-refused-hash", sel: "chat.new", g: alt(keys.AltNotSent), keys: []string{"enter", "#"}},
		{name: "12b-refused-typed", sel: "focus.next", g: alt(keys.AltNotSent), keys: []string{"enter", "J"}},
		{name: "13-fixed", sel: "quit.force", g: alt(keys.AltNotSent), keys: []string{"enter"}},
		{name: "13b-builtin", sel: "res:list.Filter", g: alt(keys.AltNotSent), keys: []string{"enter"}},
		{name: "14-reset", file: "chat.new = J\n", sel: "chat.new", g: alt(keys.AltNotSent), keys: []string{"backspace"}},
		{name: "15-write-error", file: "chat.new = J\n", sel: "chat.new", g: alt(keys.AltNotSent), keys: []string{"enter", "Q"}, readOnly: true},
		{name: "16-long-text", sel: "picker.column", g: alt(keys.AltNotSent)},
	}
}

var tempSuffix = regexp.MustCompile(`\.keys-[0-9]+`)

func (f editFrame) make(t *testing.T, w, h int) *harness {
	for _, a := range f.acts {
		withAction(t, a)
	}
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	p := keys.Path()
	os.MkdirAll(filepath.Dir(p), 0o700)
	if f.file != "" {
		os.WriteFile(p, []byte(f.file), 0o600)
	}
	if f.readOnly {
		os.Chmod(filepath.Dir(p), 0o500)
		t.Cleanup(func() { os.Chmod(filepath.Dir(p), 0o700) })
	}
	b, ps := keys.Load(Specs(Actions()), Reserved())
	g := f.g()
	o := Options{Bindings: b, Problems: ps, KeysPath: p, Ghostty: func(context.Context) keys.GhosttyKeys { return g }}
	if f.readOnly {
		o.Home = home // the reason reads ~/.config/tec-h/.keys-…, as the design frame does
	}
	hn := newHarness(t, w, h, o, mac())
	hn.press("?")
	if name, ok := strings.CutPrefix(f.sel, "res:"); ok {
		for range 400 {
			if it := hn.m.ke.items[hn.m.ke.sel]; it.act == nil && it.res.Name == name {
				break
			}
			hn.press("j")
		}
	} else {
		hn.selectAction(f.sel)
	}
	hn.press(f.keys...)
	hn.m.ke.errText = tempSuffix.ReplaceAllString(hn.m.ke.errText, ".keys-2961") // the temp file's random name
	hn.send(sizeMsg(w, h))
	return hn
}

// Plan 1.2.g: a golden for every 1.1.b frame at 80×24 and 200×50.
func TestHelpEditGoldens(t *testing.T) {
	for _, f := range editFrames() {
		for _, s := range [][2]int{{80, 24}, {200, 50}} {
			name := fmt.Sprintf("help-edit-%s-%d", f.name, s[0])
			t.Run(name, func(t *testing.T) {
				v := f.make(t, s[0], s[1]).view()
				assertGrid(t, name, v, s[0], s[1])
				if bad := foreignGlyphs(v, ""); len(bad) > 0 {
					t.Errorf("glyphs outside DESIGN.md section 5: %q", string(bad))
				}
				golden(t, name, v)
			})
		}
	}
}

// Every editor state keeps the grid at every size help can open in.
func TestHelpEditEverySize(t *testing.T) {
	keysHome(t, "")
	g := macGhostty()
	for _, s := range [][2]int{{30, 12}, {59, 15}, {80, 24}, {80, 12}, {121, 12}, {200, 50}} {
		for name, ks := range map[string][]string{"record": {"enter"}, "clash": {"enter", "s"}, "refused": {"enter", "#"}} {
			t.Run(fmt.Sprintf("%s-%dx%d", name, s[0], s[1]), func(t *testing.T) {
				h := helpWith(t, s[0], s[1], &g)
				h.selectAction("chat.new")
				h.press(ks...)
				assertGrid(t, name, h.view(), s[0], s[1])
			})
		}
	}
}
