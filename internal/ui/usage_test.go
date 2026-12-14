package ui

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
)

func lim(w string, pct float64, reset time.Duration) data.Limit {
	return data.Limit{Window: w, UsedPct: pct, ResetsAt: t0.Add(reset)}
}

// usageMac is mac7 with the Mac's subscriptions: numbers, a passed window, an old reading, a limit, none yet, no data.
func usageMac() *fakeBE {
	f := mac7()
	f.usage = []data.Usage{
		{Instance: "codex", Name: "Codex", Driver: "codex", Limits: []data.Limit{lim("5h", 13, -time.Hour), lim("week", 47, 17*time.Hour)}, AsOf: t0.Add(-30 * time.Minute)},
		{Instance: "claudeAgent", Name: "Claude", Driver: "claudeAgent", Limits: []data.Limit{lim("5h", 85, 2*time.Hour), lim("week", 19, 70*time.Hour)}, AsOf: t0},
		{Instance: "claudeMax", Name: "Claude (Max)", Driver: "claudeAgent", Limits: []data.Limit{lim("5h", 100, 3*time.Hour), lim("week", 45, 100*time.Hour)}, AsOf: t0},
		{Instance: "claudeThird", Name: "Claude (Third Subscription)", Driver: "claudeAgent"},
		{Instance: "antigravity", Name: "Antigravity", Driver: "antigravity"},
	}
	return f
}

func usageFed() *fakeBE {
	f := fed4()
	f.usage = []data.Usage{
		{Instance: "codex", Name: "Codex", Driver: "codex", Limits: []data.Limit{lim("5h", 6, time.Hour), lim("week", 45, 40*time.Hour)}, AsOf: t0},
		{Instance: "claudeAgent", Name: "Claude", Driver: "claudeAgent", Limits: []data.Limit{lim("5h", 30, time.Hour), lim("week", 45, 90*time.Hour)}, AsOf: t0},
		{Instance: "claudeTeam", Name: "Claude (Team)", Driver: "claudeAgent"},
	}
	return f
}

// markedRows are the usage rows carrying ✓, as "<machine heading>/<name>".
func markedRows(h *harness) []string {
	var out []string
	mach := ""
	for _, l := range h.lines() {
		s := strings.Trim(stripPlain(l), " │")
		switch {
		case strings.HasPrefix(s, "this Mac "), strings.HasPrefix(s, "devbox "):
			mach = strings.Fields(s)[0]
		case strings.Contains(s, " ✓ ") && mach != "" && !strings.HasPrefix(s, "╰"): // not the bottom label
			out = append(out, mach+"/"+strings.TrimSpace(s[:strings.Index(s, " ✓ ")]))
		}
	}
	return out
}

// 3.1: the open chat's subscription on its own machine carries the mark; no open chat, no mark.
func TestUsageOverlayRows(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}} {
		m := usageMac()
		base := m.show
		m.show = func(id string, n int) (data.ThreadState, error) {
			st, err := base(id, n)
			st.Thread.Provider = "claudeMax"
			return st, err
		}
		h := newHarness(t, sz[0], sz[1], Options{}, m, usageFed())
		h.press("4", "ctrl+u")
		h.mustHave("Usage")
		if got := markedRows(h); len(got) != 0 {
			t.Errorf("%dx%d no chat: marked %q", sz[0], sz[1], got)
		}
		h.mustNot("this chat's subscription")
		h.press("esc")
		h.openChat("t1")
		h.press("ctrl+u")
		if got := markedRows(h); !reflect.DeepEqual(got, []string{"this/Claude (Max)"}) {
			t.Errorf("%dx%d Mac chat: marked %q", sz[0], sz[1], got)
		}
		h.mustHave("✓ this chat's subscription")
		for _, s := range []string{"no numbers yet: send one message with it", "no data", "limited until", "reset at", "5 hours", "week", "as of", "17:23"} {
			h.mustHave(s)
		}
		golden(t, "usage-"+map[int]string{80: "80", 200: "200"}[sz[0]], h.view())
		if bad := foreignGlyphs(h.view(), ""); len(bad) > 0 {
			t.Errorf("glyphs outside DESIGN.md section 5: %q", string(bad))
		}
		h.press("esc")
		h.toDevboxProject()
		h.press("enter", "esc", "ctrl+u")
		if got := markedRows(h); !reflect.DeepEqual(got, []string{"devbox/Claude"}) {
			t.Errorf("%dx%d devbox chat: marked %q", sz[0], sz[1], got)
		}
	}
}

// 3.1, D4: an unreachable devbox leaves the Mac's rows and says how to try again; an older devbox says so.
func TestUsageOverlayDevboxDown(t *testing.T) {
	fed := usageFed()
	fed.usageErr = errors.New("ssh: connect to host devbox port 22: Operation timed out")
	h := newHarness(t, 200, 50, Options{}, usageMac(), fed)
	h.press("ctrl+u")
	h.mustHave("Claude (Max)")
	h.mustHave("devbox is unreachable. esc, then ctrl+u tries again.")
	h.mustHave("ssh: connect to host devbox port 22: Operation timed out")
	h.mustNot("Claude (Team)")

	fed.usageErr = errors.New("devbox answered: unknown verb usage")
	h.press("esc", "ctrl+u")
	h.mustHave("Usage unavailable.")
	h.mustHave("devbox answered: unknown verb usage")
	h.mustHave("devbox runs an older tec-h. Install the new one there.")
}

// 3.1: the overlay shows its loading row at once and reads fresh on every open.
func TestUsageLoadsOnEveryOpen(t *testing.T) {
	m := usageMac()
	h := newHarness(t, 200, 50, Options{}, m)
	nm, cmd := h.m.Update(keyMsg("ctrl+u"))
	h.m = nm.(Model)
	h.mustHave("Loading usage on this Mac…")
	h.run(cmd)
	h.mustNot("Loading usage")
	h.mustHave("Claude (Max)")
	h.press("esc", "ctrl+u")
	if n := m.count("usage"); n != 2 {
		t.Errorf("%d Usage calls for two opens, want 2", n)
	}
}

// 3.1, 3.9: the loading row's spinner moves while a machine is loading; an answer, even an empty one, ends
// loading and the tick (code-check part 2 r1 #1, #6).
func TestUsageLoadingTicksUntilAnswered(t *testing.T) {
	for _, us := range [][]data.Usage{nil, {}, usageMac().usage} {
		m := mac()
		m.usage = us
		h := newHarness(t, 80, 24, Options{}, m)
		nm, cmd := h.m.Update(keyMsg("ctrl+u"))
		h.m = nm.(Model)
		n := h.spins
		h.spin()
		if h.spins != n+1 {
			t.Errorf("%d subscriptions, loading: %d spinner ticks scheduled, want 1", len(us), h.spins-n)
		}
		h.run(cmd)
		h.mustNot("Loading usage")
		h.mustHave("5 hours") // the machine's heading row
		n = h.spins
		h.spin()
		if h.spins != n || h.m.usageLoading() {
			t.Errorf("%d subscriptions, answered: %d spinner ticks scheduled, loading %v", len(us), h.spins-n, h.m.usageLoading())
		}
	}
}

// 3.1: usage closed while a machine is busy never runs its Usage call later (code-check part 2 r1 #5).
func TestUsageClosedSkipsPendingCall(t *testing.T) {
	fed := usageFed()
	fed.gate = make(chan struct{}) // devbox's Projects call stays busy
	defer close(fed.gate)
	h := newHarness(t, 200, 50, Options{}, usageMac(), fed)
	h.press("ctrl+u", "esc")
	h.send(projectsMsg{label: "devbox", ps: fed.projects}) // devbox is free again
	if n := fed.count("usage"); n != 0 {
		t.Errorf("%d Usage calls on devbox after usage was closed", n)
	}
}

// 3.1: rows taller than the window scroll with the list keys and stop at both ends (code-check part 2 r1 #3).
func TestUsageScrolls(t *testing.T) {
	m, fed := mac(), fed4()
	for i := range 12 {
		m.usage = append(m.usage, data.Usage{Instance: fmt.Sprint("m", i), Name: fmt.Sprint("Mac sub ", i), Driver: "x"})
		fed.usage = append(fed.usage, data.Usage{Instance: fmt.Sprint("f", i), Name: fmt.Sprint("Fed sub ", i), Driver: "x"})
	}
	h := newHarness(t, 80, 24, Options{}, m, fed)
	h.press("ctrl+u")
	h.mustHave("Mac sub 0")
	h.mustNot("Fed sub 11")
	h.press("j")
	if h.m.use.top != 1 {
		t.Fatalf("j: top %d, want 1", h.m.use.top)
	}
	h.press("G")
	end := h.m.use.top
	h.mustHave("Fed sub 11")
	h.mustNot("Mac sub 0")
	for range 40 {
		h.press("j")
	}
	if h.m.use.top != end || end <= 1 {
		t.Errorf("j past the end: top %d, end %d", h.m.use.top, end)
	}
	h.press("g")
	if h.m.use.top != 0 {
		t.Errorf("g: top %d", h.m.use.top)
	}
	h.press("k")
	if h.m.use.top != 0 {
		t.Errorf("k past the start: top %d", h.m.use.top)
	}
	h.mustHave("Mac sub 0")
}

// 3.2, 3.a: ctrl+u opens usage from every browse panel, and stays the editing key wherever text is typed.
func TestCtrlUKeys(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {oneQ()}})
	f.usage = usageMac().usage
	var long []data.Message
	for range 80 {
		long = append(long, data.Message{Role: "assistant", Text: "line"})
	}
	base := f.show
	f.show = func(id string, n int) (data.ThreadState, error) {
		st, err := base(id, n)
		st.Messages = long
		return st, err
	}
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t1")
	for _, k := range []string{"1", "2", "3", "4"} {
		h.press(k, "ctrl+u")
		if h.m.overlay != ovUsage {
			t.Errorf("panel %s: ctrl+u did not open usage", k)
		}
		h.press("esc")
	}
	h.press("a", "ctrl+u")
	if h.m.focus != pAgents || h.m.overlay != ovUsage {
		t.Errorf("agents: focus %v overlay %v", h.m.focus, h.m.overlay)
	}
	h.press("esc", "a", "4", "G")
	at := h.m.vp.YOffset
	h.press("u")
	if h.m.vp.YOffset >= at || at == 0 {
		t.Errorf("u in the transcript: offset %d -> %d", at, h.m.vp.YOffset)
	}
	h.press("i")
	h.typeText("helloworld")
	for range 5 {
		h.press("left")
	}
	h.press("ctrl+u")
	if h.m.box.Value() != "world" || h.m.overlay != ovNone {
		t.Errorf("box: %q overlay %v", h.m.box.Value(), h.m.overlay)
	}
	h.press("ctrl+p")
	h.typeText("abc")
	h.press("ctrl+u")
	if h.m.overlay != ovPalette || h.m.palette.FilterInput.Value() != "" {
		t.Errorf("palette: overlay %v filter %q", h.m.overlay, h.m.palette.FilterInput.Value())
	}
	h.press("esc", "esc")
	h.openChat("t2")
	h.press("R", "down", "down", "down", "enter")
	h.typeText("abc")
	h.press("ctrl+u")
	if h.m.overlay != ovAnswer || !h.m.ans.editing || h.m.ans.other.Value() != "" {
		t.Errorf("Other input: overlay %v value %q", h.m.overlay, h.m.ans.other.Value())
	}
}

// 3.a: the picker's keys do nothing in the usage overlay and the place picker.
func TestPickerKeysInertInUsageAndPlace(t *testing.T) {
	var opened, urls int
	o := Options{Opener: Opener{Name: "Ghostty", Open: func(id, m, p, where, after string, ro bool) (string, bool, error) { opened++; return "", false, nil }},
		OpenURL: func(string) error { urls++; return nil }}
	f := usageMac()
	h := newHarness(t, 200, 50, o, f)
	h.openChat("t1")
	h.press("ctrl+u")
	before, calls, pk := *h.m.use, len(f.calls), h.m.pk
	h.press("1", "*", "F", "U", "T", "w", "tab", "enter", " ")
	if h.m.overlay != ovUsage || !reflect.DeepEqual(*h.m.use, before) || len(f.calls) != calls || urls != 0 || len(f.stars) != 0 || !reflect.DeepEqual(h.m.pk, pk) {
		t.Errorf("usage changed: overlay %v calls %v urls %d", h.m.overlay, f.calls[calls:], urls)
	}
	h.press("esc", "P", "j")
	pb := *h.m.place
	h.press("1", "*", "F", "U", "T", "w", "tab", " ")
	if h.m.overlay != ovPlace || *h.m.place != pb || opened != 0 || urls != 0 || len(f.calls) != calls || !reflect.DeepEqual(h.m.pk, pk) {
		t.Errorf("place changed: overlay %v place %+v opened %d urls %d", h.m.overlay, *h.m.place, opened, urls)
	}
}
