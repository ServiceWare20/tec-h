package keys

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func sc(m Mode, p Panel) Scope { return Scope{m, p} }

func testSpecs() []Spec {
	return []Spec{
		{ID: "agents.toggle", Scopes: []Scope{sc("browse", "any")}, Default: []string{"a"}},
		{ID: "palette", Scopes: []Scope{sc("any", "any")}, Default: []string{"ctrl+p"}},
		{ID: "web.open", Scopes: []Scope{sc("browse", "transcript")}, Default: []string{"o"}},
		{ID: "box.leave", Scopes: []Scope{sc("typing", "box")}, Default: []string{"esc"}},
		{ID: "back", Scopes: []Scope{sc("browse", "chats"), sc("typing", "box")}, Default: []string{"b"}},
		{ID: "quit.force", Scopes: []Scope{sc("any", "any")}, Default: []string{"ctrl+c"}, Fixed: true},
		{ID: "enter.chats", Scopes: []Scope{sc("browse", "chats")}, Default: []string{"enter"}},
		{ID: "enter.agents", Scopes: []Scope{sc("browse", "agents")}, Default: []string{"enter"}},
		{ID: "enter.box", Scopes: []Scope{sc("typing", "box")}, Default: []string{"alt+enter"}},
		{ID: "enter.picker", Scopes: []Scope{sc("overlay", "picker")}, Default: []string{"enter"}},
	}
}

func testReserved() []Reserved {
	return []Reserved{
		{Name: "textarea.DeleteAfterCursor", Scopes: []Scope{sc("typing", "box")}, Keys: []string{"ctrl+k"}},
		{Name: "viewport.PageDown", Scopes: []Scope{sc("browse", "transcript")}, Keys: []string{"f", "pgdown"}},
	}
}

func parse(t *testing.T, file string) (Bindings, []Problem) {
	t.Helper()
	return Parse(strings.NewReader(file), testSpecs(), testReserved())
}

func wantOne(t *testing.T, ps []Problem, line int, substr string) {
	t.Helper()
	if len(ps) != 1 || ps[0].Line != line || !strings.Contains(ps[0].Text, substr) {
		t.Fatalf("want one problem at line %d containing %q, got %+v", line, substr, ps)
	}
}

func TestValidKey(t *testing.T) {
	for _, k := range []string{"backspace", "delete", "alt+backspace", "alt+delete", "alt+left", "ctrl+home", "ctrl+end", "ctrl+left", "alt+enter", "alt+<", " ", "f2", "G", "?", "<", "ctrl+@", `ctrl+\`, "shift+tab", "ctrl+pgup", "f20", "alt+ "} {
		if !ValidKey(k) {
			t.Errorf("ValidKey(%q) = false, want true", k)
		}
	}
	for _, k := range []string{"space", "ctrl+i", "ctrl+m", "ctrl+[", "alt+alt+x", "", "ctrl+shift+a", "alt+", "runes", "ab", "f21", "ctrl+A"} {
		if ValidKey(k) {
			t.Errorf("ValidKey(%q) = true, want false", k)
		}
	}
}

// The name table must be exactly Bubble Tea's own: every name its KeyMsg.String()
// can produce is valid (except "runes"), and every name we accept is one it produces.
func TestValidKeyMatchesBubbleTea(t *testing.T) {
	seen := map[string]bool{}
	for ty := tea.KeyType(-1000); ty < 1000; ty++ {
		n := tea.KeyMsg{Type: ty}.String()
		if n == "" || ty == tea.KeyRunes {
			continue
		}
		seen[n] = true
		if n != " " && n != "ctrl+i" && n != "ctrl+m" && n != "ctrl+[" && !ValidKey(n) {
			t.Errorf("bubbletea name %q rejected", n)
		}
		if n != " " && n != "ctrl+i" && n != "ctrl+m" && n != "ctrl+[" && !ValidKey("alt+"+n) {
			t.Errorf("alt+%s rejected", n)
		}
	}
	for n := range keyNames {
		if !seen[n] {
			t.Errorf("keyNames has %q, which bubbletea never produces", n)
		}
	}
}

func TestOverlaps(t *testing.T) {
	cases := []struct {
		a, b Scope
		want bool
	}{
		{sc("browse", "chats"), sc("browse", "agents"), false},
		{sc("any", "any"), sc("typing", "box"), true},
		{sc("browse", "any"), sc("typing", "box"), false},
		{sc("browse", "any"), sc("browse", "chats"), true},
		{sc("any", "box"), sc("typing", "box"), true},
		{sc("any", "box"), sc("typing", "filter"), false},
	}
	for _, c := range cases {
		if got := Overlaps(c.a, c.b); got != c.want || Overlaps(c.b, c.a) != c.want {
			t.Errorf("Overlaps(%v,%v) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// DECISION manager → R2.U Q2: only a view scope (browse/<view>) shadows browse/any; panels and other modes still clash.
func TestShadowsOnlyViewScoped(t *testing.T) {
	cases := []struct {
		a, b Scope
		want bool
	}{
		{sc("browse", "kit"), sc("browse", "any"), true},
		{sc("browse", "git"), sc("browse", "any"), true},
		{sc("browse", "chats"), sc("browse", "any"), false},
		{sc("browse", "kit"), sc("any", "any"), false},
		{sc("any", "kit"), sc("browse", "any"), false},
		{sc("browse", "any"), sc("browse", "kit"), false},
	}
	for _, c := range cases {
		if got := Shadows(c.a, c.b); got != c.want {
			t.Errorf("Shadows(%v,%v) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
	specs := []Spec{{ID: "machine.next", Scopes: []Scope{sc("browse", "any")}, Default: []string{"m"}},
		{ID: "kit.modes", Scopes: []Scope{sc("browse", "kit")}, Default: []string{"m"}},
		{ID: "chats.m", Scopes: []Scope{sc("browse", "chats")}, Default: []string{"x"}}}
	b := Bindings{"machine.next": {"m"}, "kit.modes": {"m"}, "chats.m": {"x"}}
	if who, _, _, ok := Clash(b, specs, nil, "kit.modes", "m"); ok {
		t.Errorf("kit.modes m clashes with %s; a view scope shadows browse/any", who)
	}
	if who, _, _, ok := Clash(b, specs, nil, "chats.m", "m"); !ok || who != "machine.next" {
		t.Errorf("chats.m on m: clash %q %v, want machine.next (a panel scope does not shadow)", who, ok)
	}
}

func TestEmptyFileGivesDefaults(t *testing.T) {
	b, ps := parse(t, "")
	if len(ps) != 0 {
		t.Fatalf("problems: %+v", ps)
	}
	if got := b["palette"]; len(got) != 1 || got[0] != "ctrl+p" {
		t.Fatalf("palette = %v", got)
	}
	if len(b) != len(testSpecs()) {
		t.Fatalf("len(b) = %d", len(b))
	}
}

func TestSameKeyInDistinctScopesIsNoProblem(t *testing.T) {
	// enter is held by enter.chats, enter.agents, enter.picker (browse/chats, browse/agents, overlay/picker)
	if _, ps := parse(t, ""); len(ps) != 0 {
		t.Fatalf("problems: %+v", ps)
	}
}

func TestRebindAndSpaceWord(t *testing.T) {
	b, ps := parse(t, "agents.toggle = ctrl+t\npalette = ctrl+p, f2\n")
	if len(ps) != 0 {
		t.Fatalf("problems: %+v", ps)
	}
	if got := b["agents.toggle"]; len(got) != 1 || got[0] != "ctrl+t" {
		t.Fatalf("agents.toggle = %q", got)
	}
	if got := b["palette"]; len(got) != 2 || got[1] != "f2" {
		t.Fatalf("palette = %q", got)
	}
	// browse-only action: space is allowed and binds " "
	b, ps = parse(t, "web.open = space\n")
	if len(ps) != 0 || len(b["web.open"]) != 1 || b["web.open"][0] != " " {
		t.Fatalf("web.open = %q, %+v", b["web.open"], ps)
	}
}

func TestEmptyUnbinds(t *testing.T) {
	b, ps := parse(t, "web.open =               # empty: unbind\n")
	if len(ps) != 0 || len(b["web.open"]) != 0 {
		t.Fatalf("web.open = %q, %+v", b["web.open"], ps)
	}
	if _, ok := b["web.open"]; !ok {
		t.Fatal("unbound action must stay in the map")
	}
}

func TestCommentsAndSpaces(t *testing.T) {
	b, ps := parse(t, "# top\n\n   \n  web.open\t=\t  x ,  y   # trailing\r\nagents.toggle=z\n")
	if len(ps) != 0 {
		t.Fatalf("problems: %+v", ps)
	}
	if got := b["web.open"]; len(got) != 2 || got[0] != "x" || got[1] != "y" {
		t.Fatalf("web.open = %q", got)
	}
	if got := b["agents.toggle"]; len(got) != 1 || got[0] != "z" {
		t.Fatalf("agents.toggle = %q", got)
	}
}

func TestValidationProblems(t *testing.T) {
	cases := []struct {
		name, file, want string
	}{
		{"unknown action", "agent.toggle = A\n", "agent.toggle: unknown action"},
		{"bad key", "web.open = hello\n", "hello"},
		{"no equals", "web.open ctrl+t\n", "="},
		{"fixed", "quit.force = ctrl+q\n", "fixed"},
		{"ctrl+i", "web.open = ctrl+i\n", "sends it as tab"},
		{"ctrl+m", "web.open = ctrl+m\n", "sends it as enter"},
		{"ctrl+[", "web.open = ctrl+[\n", "sends it as esc"},
		{"printable on typing", "box.leave = x\n", "typed"},
		{"printable on any", "palette = x\n", "typed"},
		{"space on typing", "box.leave = space\n", "typed"},
		{"printable on mixed scopes", "back = x\n", "typed"},
		{"built-in", "textarea.DeleteAfterCursor = ctrl+y\n", "textarea.DeleteAfterCursor: built-in key, cannot be rebound"},
		{"empty key in list", "web.open = x,,y\n", "key name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, ps := parse(t, c.file)
			wantOne(t, ps, 1, c.want)
			if def := testSpecs(); b["web.open"] != nil && len(b["web.open"]) != len(def[2].Default) {
				t.Fatalf("a bad line must be ignored, web.open = %v", b["web.open"])
			}
		})
	}
}

func TestBadLineIgnoredRestApplies(t *testing.T) {
	b, ps := parse(t, "web.open = ctrl+i\nagents.toggle = ctrl+t\n")
	wantOne(t, ps, 1, "ctrl+i")
	if b["web.open"][0] != "o" || b["agents.toggle"][0] != "ctrl+t" {
		t.Fatalf("web.open=%v agents.toggle=%v", b["web.open"], b["agents.toggle"])
	}
}

func TestDefaultLosesToFile(t *testing.T) {
	// back holds "b" in (browse, chats); web.open takes b in (browse, transcript): distinct, no conflict.
	// agents.toggle (browse, any) takes "b": overlaps back's (browse, chats), so the default "b" moves.
	b, ps := parse(t, "agents.toggle = b\n")
	wantOne(t, ps, 1, "b moved from back to agents.toggle")
	if len(b["back"]) != 0 || b["agents.toggle"][0] != "b" {
		t.Fatalf("back=%v agents.toggle=%v", b["back"], b["agents.toggle"])
	}
}

func TestFileVsFileLaterWins(t *testing.T) {
	b, ps := parse(t, "web.open = x\nagents.toggle = x\n")
	wantOne(t, ps, 1, "x moved from web.open to agents.toggle")
	if len(b["web.open"]) != 0 || b["agents.toggle"][0] != "x" {
		t.Fatalf("web.open=%v agents.toggle=%v", b["web.open"], b["agents.toggle"])
	}
}

func TestMultiScopeActionConflictsOnlyWhereScopesOverlap(t *testing.T) {
	// back has {(browse,chats),(typing,box)}; enter.box is (typing, box) only, so alt+enter on back conflicts.
	b, ps := parse(t, "back = alt+enter\n")
	wantOne(t, ps, 1, "moved from enter.box to back")
	if len(b["enter.box"]) != 0 {
		t.Fatalf("enter.box = %v", b["enter.box"])
	}
	// enter.chats overlaps back's (browse, chats) and loses; enter.agents and enter.picker do not overlap and keep it.
	b, ps = parse(t, "back = enter\n")
	wantOne(t, ps, 1, "moved from enter.chats to back")
	if len(b["enter.chats"]) != 0 || len(b["enter.agents"]) != 1 || len(b["enter.picker"]) != 1 {
		t.Fatalf("chats=%v agents=%v picker=%v", b["enter.chats"], b["enter.agents"], b["enter.picker"])
	}
}

func TestFixedActionKeepsItsKey(t *testing.T) {
	b, ps := parse(t, "web.open = ctrl+c\n")
	wantOne(t, ps, 1, "ctrl+c is fixed to quit.force")
	if len(b["web.open"]) != 0 || b["quit.force"][0] != "ctrl+c" {
		t.Fatalf("web.open=%v quit.force=%v", b["web.open"], b["quit.force"])
	}
}

func TestActionVsReservedAppliesAndReports(t *testing.T) {
	b, ps := parse(t, "palette = ctrl+k\n")
	wantOne(t, ps, 1, "ctrl+k in typing/box now runs palette; textarea.DeleteAfterCursor no longer gets it")
	if b["palette"][0] != "ctrl+k" {
		t.Fatalf("line must still apply, palette = %v", b["palette"])
	}
	b, ps = parse(t, "web.open = f\n")
	wantOne(t, ps, 1, "f in browse/transcript now runs web.open; viewport.PageDown no longer gets it")
	if b["web.open"][0] != "f" {
		t.Fatalf("web.open = %v", b["web.open"])
	}
	// reserved key in a non-overlapping scope: no problem
	if _, ps = parse(t, "agents.toggle = ctrl+k\n"); len(ps) != 0 {
		t.Fatalf("browse vs typing must not report: %+v", ps)
	}
}

func TestFileOver64KBRefused(t *testing.T) {
	big := "web.open = x\n" + strings.Repeat("# pad pad pad pad pad pad pad pad pad pad pad\n", 1500)
	if len(big) <= 64*1024 {
		t.Fatalf("test file only %d bytes", len(big))
	}
	b, ps := parse(t, big)
	wantOne(t, ps, 0, "64 KB")
	if b["web.open"][0] != "o" {
		t.Fatalf("defaults must apply, web.open = %v", b["web.open"])
	}
	// exactly 64 KB is accepted
	ok := "web.open = x\n"
	ok += strings.Repeat("#", 64*1024-len(ok)-1) + "\n"
	if _, ps = parse(t, ok); len(ps) != 0 {
		t.Fatalf("64 KB file refused: %+v", ps)
	}
}

func TestParseDoesNotMutateSpecs(t *testing.T) {
	specs := testSpecs()
	Parse(strings.NewReader("web.open = x\nagents.toggle = b\n"), specs, testReserved())
	if specs[2].Default[0] != "o" || specs[4].Default[0] != "b" {
		t.Fatal("specs mutated")
	}
}

func TestLoadXDGPrecedenceAndMissingFile(t *testing.T) {
	home, xdg := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	b, ps := Load(testSpecs(), testReserved())
	if len(ps) != 0 || b["web.open"][0] != "o" {
		t.Fatalf("missing file: %v %+v", b["web.open"], ps)
	}
	write := func(dir, body string) { putFile(t, filepath.Join(dir, "tec-h", "keys"), body) }
	write(filepath.Join(home, ".config"), "web.open = h\n")
	if b, _ = Load(testSpecs(), testReserved()); b["web.open"][0] != "h" {
		t.Fatalf("~/.config: %v", b["web.open"])
	}
	write(xdg, "web.open = j\n")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if b, _ = Load(testSpecs(), testReserved()); b["web.open"][0] != "j" {
		t.Fatalf("XDG: %v", b["web.open"])
	}
}

func TestLoadUnreadableFileIsAProblem(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if err := os.MkdirAll(filepath.Join(xdg, "tec-h", "keys"), 0o755); err != nil { // a directory, not a file
		t.Fatal(err)
	}
	b, ps := Load(testSpecs(), testReserved())
	if len(ps) != 1 || ps[0].Line != 0 || b["web.open"][0] != "o" {
		t.Fatalf("%+v %v", ps, b["web.open"])
	}
}

func TestThreeWayConflictReportsEachLossOnce(t *testing.T) {
	// back holds "b" by default; the file gives "b" to agents.toggle (line 1) and then to enter.chats (line 2).
	// back loses it to agents.toggle, agents.toggle loses it to enter.chats; back must not be reported again.
	b, ps := parse(t, "agents.toggle = b\nenter.chats = b\n")
	if len(ps) != 2 {
		t.Fatalf("want 2 problems, got %+v", ps)
	}
	for _, p := range ps {
		if strings.Contains(p.Text, "from back to enter.chats") {
			t.Fatalf("back reported twice: %+v", ps)
		}
	}
	if len(b["back"]) != 0 || len(b["agents.toggle"]) != 0 || b["enter.chats"][0] != "b" {
		t.Fatalf("back=%v agents.toggle=%v enter.chats=%v", b["back"], b["agents.toggle"], b["enter.chats"])
	}
}

// QA r1 finding 4: problems come in file-line order, conflicts included.
func TestProblemsInLineOrder(t *testing.T) {
	_, ps := parse(t, "web.open = ctrl+p\n\nno.such = x\n")
	if len(ps) != 2 || ps[0].Line != 1 || ps[1].Line != 3 {
		t.Fatalf("problems %+v, want line 1 then line 3", ps)
	}
}

// Rule K1 (plan 1.0): one function refuses what the keys file cannot hold or the reader would drop.
func TestKeyRefused(t *testing.T) {
	next := Spec{ID: "focus.next", Scopes: []Scope{sc("browse", "any"), sc("typing", "box")}, Default: []string{"tab"}}
	newChat := Spec{ID: "chat.new", Scopes: []Scope{sc("browse", "chats")}, Default: []string{"n"}}
	cases := []struct {
		spec Spec
		k    string
		want error
	}{
		{next, "J", ErrTypedText}, {next, " ", ErrTypedText}, {next, "ß", ErrTypedText},
		{next, "ctrl+j", nil}, {next, "alt+j", nil}, {next, "tab", nil}, {next, "f2", nil},
		{next, "#", ErrKeyNotStorable}, {next, ",", ErrKeyNotStorable},
		{next, "ctrl+i", ErrNotKeyName}, {next, "hello", ErrNotKeyName},
		{newChat, "J", nil}, {newChat, " ", nil}, {newChat, "#", ErrKeyNotStorable},
	}
	for _, c := range cases {
		if got := KeyRefused(c.spec, c.k); got != c.want {
			t.Errorf("%s %q: got %v want %v", c.spec.ID, c.k, got, c.want)
		}
	}
}

func suggestSpecs() []Spec {
	return []Spec{
		{ID: "focus.next", Scopes: []Scope{sc("browse", "any"), sc("typing", "box")}, Default: []string{"tab"}},
		{ID: "chat.new", Scopes: []Scope{sc("browse", "any")}, Default: []string{"n"}},
		{ID: "chats.settled", Scopes: []Scope{sc("browse", "any")}, Default: []string{"s"}},
		{ID: "stats.rows", Scopes: []Scope{sc("browse", "any")}, Default: []string{"S"}},
	}
}

func TestSuggest(t *testing.T) {
	specs := suggestSpecs()
	b, _ := Parse(strings.NewReader(""), specs, nil)
	sent := GhosttyKeys{Alt: AltSent}
	got, _ := Suggest(b, specs, nil, "chats.settled", "s", sent)
	if len(got) == 0 || got[0] == "S" {
		t.Errorf("S taken: got %q", got)
	}

	// every candidate of a taken, except one, is bound or reserved
	full := append(suggestSpecs(), Spec{ID: "x", Scopes: []Scope{sc("browse", "any")}, Default: []string{"Q", "alt+q", "w", "a"}})
	fb, _ := Parse(strings.NewReader(""), full, nil)
	res := []Reserved{{Name: "list.Filter", Scopes: []Scope{sc("browse", "any")}, Keys: []string{"ctrl+q"}}}
	got, _ = Suggest(fb, full, res, "chat.new", "q", sent)
	if want := []string{"1"}; !reflect.DeepEqual(got, want) { // q's neighbours: w taken, row above 1, row below a taken
		t.Errorf("crowded: got %q want %q", got, want)
	}

	got, _ = Suggest(b, specs, nil, "focus.next", "j", sent)
	for _, k := range got {
		if typedText(k) {
			t.Errorf("focus.next offered typed text %q (K1)", k)
		}
	}
	if len(got) == 0 {
		t.Error("focus.next: nothing offered")
	}

	for _, alt := range []AltMode{AltNotSent, AltUnknown} {
		got, dropped := Suggest(b, specs, nil, "chat.new", "s", GhosttyKeys{Alt: alt})
		if contains(got, "alt+s") || !dropped {
			t.Errorf("alt %v: got %q dropped %v", alt, got, dropped)
		}
		got, _ = Suggest(b, specs, nil, "chat.new", "up", GhosttyKeys{Alt: alt})
		if !contains(got, "alt+up") {
			t.Errorf("alt %v: named key alt+up not offered: %q", alt, got)
		}
	}
	got, dropped := Suggest(b, specs, nil, "chat.new", "s", sent)
	if !contains(got, "alt+s") || dropped {
		t.Errorf("sent: got %q dropped %v", got, dropped)
	}

	mac := GhosttyKeys{Rewritten: map[string]string{"alt+left": "alt+b", "alt+right": "alt+f"}, Swallowed: map[string]string{"ctrl+b": "new_tab"}, Alt: AltSent}
	got, _ = Suggest(b, specs, nil, "chat.new", "b", mac)
	if contains(got, "alt+b") || contains(got, "ctrl+b") {
		t.Errorf("Ghostty keys offered: %q", got)
	}
}

func TestSuggestClash(t *testing.T) {
	specs := suggestSpecs()
	b, _ := Parse(strings.NewReader(""), specs, nil)
	res := []Reserved{{Name: "list.Filter", Scopes: []Scope{sc("browse", "chats")}, Keys: []string{"/"}}}
	if who, _, r, ok := Clash(b, specs, res, "chat.new", "s"); who != "chats.settled" || r || !ok {
		t.Errorf("s: %s %v %v", who, r, ok)
	}
	if who, s, r, ok := Clash(b, specs, res, "chat.new", "/"); who != "list.Filter" || !r || !ok || s != sc("browse", "chats") {
		t.Errorf("/: %s %v %v %v", who, s, r, ok)
	}
	if _, _, _, ok := Clash(b, specs, res, "chat.new", "n"); ok {
		t.Error("its own key is not a clash")
	}
	if _, _, _, ok := Clash(b, specs, res, "chat.new", "J"); ok {
		t.Error("J is free")
	}
}
