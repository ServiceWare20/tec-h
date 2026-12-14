package ui

import (
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// catMac is the Mac fake with a full catalog.
func catMac() *fakeBE {
	f := mac()
	f.cat = macCat()
	return f
}

// catFed is devbox (fed4's projects) with a catalog; opts says whether its t3 takes --option.
func catFed(opts bool) *fakeBE {
	f := fed4()
	f.cat = fedCat(opts)
	return f
}

func TestPickerSearchTakesKeys(t *testing.T) {
	f := catMac()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("M", "/")
	h.typeText("5FT*U")
	if got := h.m.picker.FilterValue(); got != "5FT*U" {
		t.Errorf("search text %q, want 5FT*U", got)
	}
	h.mustHave("Model for new chats on this Mac")
	h.mustHave("new: claudeAgent · opus-5-5 · medium")
	h.mustNot("Start an agent")
	if f.count("star") != 0 || h.m.pk.fast || h.m.pk.ultra {
		t.Errorf("a picker key fired while searching: stars %d fast %v ultra %v", f.count("star"), h.m.pk.fast, h.m.pk.ultra)
	}
	h.press("esc")
	if sc := h.m.scope(); sc.Mode != "overlay" || sc.Panel != "picker" {
		t.Errorf("esc did not end the search: scope %v", sc)
	}
	h.mustHave("Model for new chats on this Mac")
}

// Code check r1 #4: the picker search is a substring match that keeps the row order, as Chats and agents are.
func TestPickerSearchIsSubstringInOrder(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, catMac())
	h.press("M", "/")
	h.typeText("snt") // a fuzzy filter would match "Gemini 3.8 Flash Antigravity" (s…n…t)
	if n := len(h.m.picker.VisibleItems()); n != 0 {
		t.Errorf("%q matched %d rows, want none", "snt", n)
	}
	h.press("backspace", "backspace", "backspace")
	h.typeText("claude opus")
	var got []string
	for _, it := range h.m.picker.VisibleItems() {
		got = append(got, it.(modelItem).m.Name)
	}
	if strings.Join(got, ", ") != "Claude Opus 5.5, Claude Opus 5" {
		t.Errorf("rows %v, want Favorites order", got)
	}
}

func TestPickerSameNameProviders(t *testing.T) {
	for _, sz := range [][2]int{{200, 50}, {80, 24}} {
		fed := catFed(false)
		second := fed.cat.Providers[1]
		second.ID = "claudeAgent_2"
		fed.cat.Providers = append(fed.cat.Providers, second)
		h := newHarness(t, sz[0], sz[1], Options{OpenID: "x", OpenMachine: "devbox"}, catMac(), fed)
		h.press("esc", "M")
		if sz[0] == 200 {
			h.mustHave("Claude · claudeAgent ")
			h.mustHave("Claude · claudeAgent_2")
		} else {
			h.mustHave("│ claudeAgent ")
			h.mustHave("│ claudeAgent_2")
			h.mustNot("Claude · claudeAgent")
		}
		cur, _ := h.m.pickCur()
		for _, l := range h.lines() { // only the cursor model's full line (7.22) names a provider with its instance id
			if strings.Contains(l, "Codex · codex") && !strings.Contains(l, cur.c.Model) {
				t.Errorf("a row names Codex with its id: %q", l)
			}
		}
	}
}

// levelMark finds a reasoning row with the ✓ mark: "<label>   [default] ✓".
var levelMark = regexp.MustCompile(`(Low|Medium|High|Extra High|Max) +(default )?✓`)

// marked is the level label carrying ✓ and whether it is the default.
func marked(h *harness) string {
	return strings.Join(strings.Fields(levelMark.FindString(h.view())), " ")
}

func TestPickerColumns(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, catMac())
	h.press("M")
	if h.m.pk.col != 1 {
		t.Fatalf("picker opens on column %d, want the models", h.m.pk.col)
	}
	if got := marked(h); got != "Medium default ✓" { // the cursor model (Opus 5.5, the current choice) with its default level
		t.Errorf("marked level %q", got)
	}
	for _, want := range []int{2, 0, 1} {
		h.press("tab")
		if h.m.pk.col != want {
			t.Errorf("tab: column %d, want %d", h.m.pk.col, want)
		}
	}
	h.press("shift+tab")
	if h.m.pk.col != 0 {
		t.Errorf("shift+tab: column %d, want the rail", h.m.pk.col)
	}
	h.press("j") // rail: Codex
	h.mustHave("GPT-6-Astra")
	if got := marked(h); got != "Low default ✓" {
		t.Errorf("Codex's first model: marked %q", got)
	}
	h.press("tab", "j") // models: GPT-6-Astra
	if got := marked(h); got != "Medium default ✓" {
		t.Errorf("GPT-6-Astra: marked %q", got)
	}
	h.press("shift+tab", "j", "j", "j", "tab", "j") // Antigravity, Claude Sonnet 4.6: no default level
	h.mustHave("Claude Sonnet 4.6 (Thinking)")
	if m := levelMark.FindString(h.view()); m != "" {
		t.Errorf("a level is marked on a model with no default: %q", m)
	}
}

// a T3 catalog with no favorites lists "All models": 1-9 picks from it, so the row says "pick"; with favorites it says "favorite" (code-check-R3QF2main-r1 #2)
func TestPickerDigitsWord(t *testing.T) {
	for _, fav := range []bool{true, false} {
		f := catMac()
		if !fav {
			f.cat.Favorites = nil
		}
		h := newHarness(t, 200, 50, Options{}, f)
		h.press("M")
		kr := h.keyRow()
		want, not := "1-9 favorite", "1-9 pick"
		if !fav {
			want, not = not, want
		}
		if !strings.Contains(kr, want) || strings.Contains(kr, not) {
			t.Errorf("favorites %v: key row %q, want %q", fav, kr, want)
		}
		if !fav {
			h.press("2")
			if h.m.overlay == ovPicker {
				t.Error("2 picked nothing on All models")
			}
		}
	}
}

// QA R3 r3 #3: a provider with one model counts "1 model", not "1 models".
func TestPickerOneModelCount(t *testing.T) {
	f := ownMac(data.Thread{Status: "completed"})
	f.cat = &data.Catalog{Default: data.ModelChoice{Provider: "claude", Model: "default"}}
	for _, id := range []string{"claude", "claude:work"} {
		f.cat.Providers = append(f.cat.Providers, data.Provider{ID: id, Name: id, Driver: id, Status: "ready",
			Models: []data.CatModel{{Slug: "default", Name: "Default model", Default: true}}})
	}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("M")
	h.mustHave("2 models")
	h.press("shift+tab", "j", "j") // rail: claude:work
	h.mustHave("─ 1 model ─")
}

// QA R3-Q1 #2: the own catalog (no T3) has one Default model per provider/account, no favorites and no options.
// Every row is reachable with j from the opened picker, and nothing speaks of T3.
func TestPickerOwnCatalog(t *testing.T) {
	f := ownMac(data.Thread{Status: "completed"})
	f.cat = &data.Catalog{}
	for _, id := range []string{"claude", "claude:work", "codex", "codex:work2", "gemini"} {
		f.cat.Providers = append(f.cat.Providers, data.Provider{ID: id, Name: id, Driver: id, Status: "ready",
			Models: []data.CatModel{{Slug: "default", Name: "Default model", Default: true}}})
	}
	f.cat.Default = data.ModelChoice{Provider: "claude", Model: "default"}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("M")
	h.mustHave("5 models")
	// design check R3QF2ui-built-r1 #2, #3: the full row names the provider once; no empty framed bottom row
	h.mustHave("Default model  claude  default")
	h.mustNot("claude · claude")
	ls := strings.Split(h.view(), "\n")
	for i, l := range ls {
		if strings.Contains(l, "╰") && (i < 2 || !strings.Contains(ls[i-1], "Default model  claude  default") || strings.Count(h.view(), "├") != 1) {
			t.Errorf("own picker: the full row must be last, over no empty framed row:\n%s", h.view())
		}
	}
	for _, no := range []string{"T3", "update", "Favorites", "favorites"} {
		v := h.view() // the picker box only; the key row under it is overlays.go (QUESTION in HANDOFF R3.Q.F2-main)
		if box := v[strings.Index(v, "Model for new chats"):strings.Index(v, "╯")]; strings.Contains(box, no) {
			t.Errorf("own picker shows %q:\n%s", no, v)
		}
	}
	kr := h.keyRow() // the plain row: no T3 update, no star or favorites (R3.Q.F2-ui)
	for _, no := range []string{"T3", "update", "star", "favorite"} {
		if strings.Contains(kr, no) {
			t.Errorf("own picker key row has %q: %q", no, kr)
		}
	}
	if !strings.Contains(kr, "choose") || !strings.Contains(kr, "search") || !strings.Contains(kr, "1-9 pick") {
		t.Errorf("own picker key row lacks choose/search/1-9 pick: %q", kr)
	}
	h.press("j", "j", "enter")
	h.mustNot("Model for new chats")
	h.mustHave("new: codex · default")
	h.press("M", "k", "enter")
	h.mustHave("new: claude:work · default")
	h.press("M", "T")
	h.mustNot("T3 version unknown")
	h.mustNot("Start an agent")
}

func TestPickerFavoritesOrderAndNumbers(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, catMac())
	h.press("M")
	h.mustHave("5 favorites")
	v := h.view()
	at := -1
	for i, row := range []string{"1 GPT-6.2-Sol", "2 Claude Opus 5.5", "3 Claude Sonnet 5.5", "4 Claude Opus 5", "5 Gemini 3.8 Flash"} {
		j := strings.Index(v, row)
		if j < 0 || j < at {
			t.Fatalf("favorites row %d %q missing or out of order:\n%s", i+1, row, v)
		}
		at = j
	}
	h.press("9")
	h.mustHave("Model for new chats")
	h.press("3")
	h.mustNot("Model for new chats")
	h.mustHave("new: claudeAgent · sonnet-5-5 · medium")
}

func TestPickerStar(t *testing.T) {
	f, fed := catMac(), catFed(true)
	h := newHarness(t, 200, 50, Options{}, f, fed)
	h.press("M", "shift+tab", "j", "j", "tab", "j", "j") // Claude, Claude Opus 5
	h.press("*")
	if len(f.stars) != 1 || f.stars[0] != "claudeAgent/claude-opus-5 true" || fed.count("star") != 0 {
		t.Fatalf("stars: Mac %v, devbox %d", f.stars, fed.count("star"))
	}
	h.mustHave("Claude Opus 5 added to favorites")
	if !regexp.MustCompile(`Claude Opus 5 +\*`).MatchString(h.view()) {
		t.Errorf("no star after the reload:\n%s", h.view())
	}
	h.press("j") // Claude Haiku 4.5, not a favorite
	f.starErr = errors.New("settings.json kept changing; try again")
	h.press("*")
	h.mustHave("Couldn't star: settings.json kept changing; try again")
	if regexp.MustCompile(`Claude Haiku 4\.5 +\*`).MatchString(h.view()) {
		t.Error("a failed star shows as starred")
	}
}

func TestPickerStartPassesOptions(t *testing.T) {
	f := catMac()
	h := newHarness(t, 200, 50, Options{}, f)
	start := func(keys ...string) string {
		t.Helper()
		f.started = nil
		h.press("esc", "esc", "3", "M")
		h.press(keys...)
		h.press("n")
		h.sendText("go")
		if len(f.started) != 1 {
			t.Fatalf("starts %v", f.started)
		}
		return f.started[0]
	}
	if s := start("tab", "j", "F", "U", "enter"); !strings.HasSuffix(s, "|claudeAgent/claude-opus-5-5|effort=high|fastMode=true|ultracode=true") {
		t.Errorf("Opus High Fast Ultracode: %s", s)
	}
	h.mustHave("opus-5-5 · high · fast · ultracode")
	if s := start("j", "F", "enter"); strings.Contains(s, "fastMode") || !strings.Contains(s, "claude-sonnet-5-5|effort=medium") {
		t.Errorf("Sonnet with F: %s", s)
	}
	if s := start("g", "F", "enter"); !strings.HasSuffix(s, "|codex/gpt-6.2-sol|reasoningEffort=low|serviceTier=priority") {
		t.Errorf("Codex Fast: %s", s)
	}
	if s := start("shift+tab", "j", "j", "j", "j", "tab", "j", "enter"); !strings.HasSuffix(s, "|antigravity/claude-sonnet-4-6") {
		t.Errorf("no level picked: %s", s)
	}
}

func TestPickerMachineWithoutOptions(t *testing.T) {
	fed := catFed(false)
	h := newHarness(t, 200, 50, Options{}, catMac(), fed)
	h.toDevboxProject()
	h.press("M")
	h.mustHave("Model for new chats on devbox")
	h.mustHave("needs a newer T3 on devbox")
	h.mustHave("T send agent to update")
	h.mustHave("Medium")
	if m := levelMark.FindString(h.view()); m != "" {
		t.Errorf("greyed levels carry a mark: %q", m)
	}
	h.press("tab") // reasoning is skipped on a machine without options: tab goes to the rail
	if h.m.pk.col != 0 {
		t.Errorf("tab went to column %d, want the rail", h.m.pk.col)
	}
	h.press("tab", "j", "F", "U", "enter", "n")
	h.sendText("go")
	if len(fed.started) != 1 || strings.Count(fed.started[0], "|") != 2 {
		t.Errorf("devbox started %v, want no options", fed.started)
	}
}

func TestOrderMenuIgnoresPickerKeys(t *testing.T) {
	f := catMac()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("o")
	before := h.m.ordChats
	h.press("1", "*", "F", "U", "T")
	if h.m.ordChats != before || f.count("star") != 0 || h.m.menu == nil || len(f.started) != 0 {
		t.Errorf("a picker key acted in the order menu: %+v stars %d", h.m.ordChats, f.count("star"))
	}
	h.mustHave("Order and filter chats")
}

func TestUpdatePromptText(t *testing.T) {
	golden(t, "update-prompt", updatePrompt("devbox", "v0.1.9", "v0.1.11"))
}

func TestPickerUpdateAgent(t *testing.T) {
	f, fed := catMac(), catFed(false)
	h := newHarness(t, 200, 50, Options{}, f, fed)
	h.toDevboxProject()
	h.press("M", "T")
	if len(fed.started) != 0 {
		t.Fatalf("the first T started %v", fed.started)
	}
	h.mustHave("Start an agent on devbox that updates T3 to v0.1.11? T again to start, esc to cancel")
	h.press("esc")
	h.mustNot("Start an agent on devbox")
	h.mustHave("Model for new chats on devbox")
	h.press("T", "T")
	want := "/home/x/.t3/scratch|" + updatePrompt("devbox", "v0.1.9", "v0.1.11") + "|codex/gpt-6.2-sol"
	if len(fed.started) != 1 || fed.started[0] != want {
		t.Errorf("devbox started %q, want %q", fed.started, want)
	}
	if len(f.started) != 0 {
		t.Errorf("the Mac started %v", f.started)
	}
	if c := h.m.chat; c == nil || label(c.be) != "devbox" || c.id != "thread-new" || c.newChat {
		t.Errorf("open chat %+v, want the new devbox chat", c)
	}
	h.mustNot("Model for new chats")

	for name, fd := range map[string]*fakeBE{"same version": catFed(false), "has options": catFed(true)} {
		if name == "same version" {
			fd.cat.T3Version = "v0.1.11"
		}
		h := newHarness(t, 200, 50, Options{}, catMac(), fd)
		h.toDevboxProject()
		h.press("M", "T", "T")
		if len(fd.started) != 0 {
			t.Errorf("%s: T started %v", name, fd.started)
		}
		h.mustHave("Nothing to update")
	}
}

// tester-ready 2.5 (picker.go:352): an unknown local t3 version names this machine, not "this Mac", on Linux.
func TestPickerUpdateLocalVersionUnknown(t *testing.T) {
	old := localGOOS
	t.Cleanup(func() { localGOOS = old })
	host, _ := os.Hostname()
	for goos, want := range map[string]string{"darwin": "T3 version unknown on this Mac", "linux": "T3 version unknown on " + host} {
		localGOOS = goos
		mac := catMac()
		mac.cat.T3Version = ""
		h := newHarness(t, 200, 50, Options{}, mac, catFed(false))
		h.toDevboxProject()
		h.press("M", "T")
		h.mustHave(want)
	}
}

func TestPickerShowsOlderT3c(t *testing.T) {
	fed := fed4()
	fed.catErr = errors.New("devbox answered: unknown verb catalog")
	h := newHarness(t, 200, 50, Options{}, catMac(), fed)
	h.toDevboxProject()
	h.press("M")
	h.mustHave("Model list unavailable.")
	h.mustHave("devbox answered: unknown verb catalog")
	h.mustHave("devbox runs an older tec-h. Install the new one there.")
	if !fed.mc.Reachable {
		t.Error("devbox marked unreachable")
	}
}
