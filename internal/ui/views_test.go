package ui

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// viewsState is a state.json with views on, so a frame has no toggle flash in the status bar.
func viewsState(t *testing.T, v string) string {
	p := t.TempDir() + "/state.json"
	if err := os.WriteFile(p, []byte(`{"views": {`+v+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// waitingHarness: chat t1 waits on a question, agent a6 waits on its own, the agent pane is open.
func waitingHarness(t *testing.T, w, hh int, statePath string) *harness {
	glyphs := data.Request{ID: "r6", Kind: "question", Questions: []data.Question{{ID: "g", Header: "Glyphs", Text: "Tree glyphs or plain?", Options: []data.Option{{Label: "Tree"}, {Label: "Plain"}}}}}
	f := askFake(map[string][]data.Request{"t1": {oneQ()}, "a6": {glyphs}})
	f.tree = sampleTree()
	h := newHarness(t, w, hh, Options{StatePath: statePath}, f)
	h.openChat("t1")
	h.press("a")
	return h
}

// 0.e: with view.waiting on, the chat row, the agent row, the status bar and the transcript say what is waited on;
// with it off, the frame is the one without the view.
func TestWaitingShownEverywhere(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}} {
		name := fmt.Sprintf("waiting-on-%d", sz[0])
		on := waitingHarness(t, sz[0], sz[1], viewsState(t, `"waiting": true`))
		v := on.view()
		assertGrid(t, name, v, sz[0], sz[1], 0, sz[0]-1)
		golden(t, name, v)
		on.mustHave("◆ 1 waiting")
		on.mustHave(" Glyphs ") // the waiting agent's row, ETA column
		if sz[0] == 200 {
			on.mustHave("asks: Pick a colour")
			on.mustHave("◆ asks: Pick a colour")
			on.mustHave("Press R to answer here, w in T3.")
		}
		off := waitingHarness(t, sz[0], sz[1], "")
		for _, s := range []string{"asks:", "◆ 1 waiting", " Glyphs ", "Press R to answer here, w"} {
			off.mustNot(s)
		}
		off.press("W", "W")
		off.send(expireMsg{off.m.statusGen})
		if off.view() != waitingHarness(t, sz[0], sz[1], "").view() {
			t.Errorf("%d: view off after on and off differs from the view never turned on", sz[0])
		}
	}
}

// Code check part 1 r1 #5: waiting details read every waiting chat of a machine in one call per poll.
func TestWaitingDetailsOneCallPerMachine(t *testing.T) {
	f := askFake(map[string][]data.Request{"t1": {oneQ()}, "t2": {oneQ()}, "t3": {oneQ()}})
	h := newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"waiting": true`)}, f)
	h.press("s") // settled chats shown: three waiting chats loaded
	if n, single := f.count("requests.many"), f.count("requests"); n != 1 || single != 0 {
		t.Fatalf("after the first load: %d batched, %d single calls; want 1, 0", n, single)
	}
	h.tick(tkSide)
	if n, single := f.count("requests.many"), f.count("requests"); n != 2 || single != 0 {
		t.Errorf("after one more poll: %d batched, %d single calls; want 2, 0", n, single)
	}
	h.mustHave("asks: Pick a col") // the row's 19 cells cut the header
}

// 0.2.a0: the open chat's Show updates its Chats row and the "N waiting" count before the next list poll, both ways.
func TestOpenChatWaitingUpdatesRowAndCount(t *testing.T) {
	f := mac()
	h := newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"waiting": true`)}, f)
	h.openChat("t1")
	lists := f.count("threads")
	row := func() data.Thread {
		for _, it := range h.m.chats.Items() {
			if c := it.(chatItem); c.t.ID == "t1" {
				return c.t
			}
		}
		t.Fatal("no t1 row")
		return data.Thread{}
	}
	show := func(pending int) {
		st, _ := f.show("t1", 0)
		st.Thread.PendingRequests = pending
		h.send(showMsg{label: data.LocalLabel, id: "t1", seq: h.m.reqSeq, st: st})
	}
	show(1)
	if !data.IsWaiting(row()) || h.m.waitingCount() != 1 {
		t.Errorf("open chat waits: row waiting %v, count %d; want true, 1", data.IsWaiting(row()), h.m.waitingCount())
	}
	h.mustHave("◆ 1 waiting")
	show(0)
	if data.IsWaiting(row()) || h.m.waitingCount() != 0 {
		t.Errorf("open chat stops waiting: row waiting %v, count %d; want false, 0", data.IsWaiting(row()), h.m.waitingCount())
	}
	h.mustNot("1 waiting")
	if n := f.count("threads"); n != lists {
		t.Errorf("list polled %d times during the test; want 0", n-lists)
	}
}

// code-check-S4F2-r1 #2: a Mac chat's Show never lands on a devbox row that has the same chat id.
func TestOpenChatWaitingStaysOnItsMachine(t *testing.T) {
	fed := fed4()
	fed.threads["/home/x/.t3/scratch"] = append(fed.threads["/home/x/.t3/scratch"], data.Thread{ID: "t1", Title: "devbox t1", Status: "completed", UpdatedAt: t0})
	h := newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"waiting": true`)}, mac7(), fed)
	h.openChat("t1")
	h.toDevboxProject()
	if label(h.m.loadedBE) != "devbox" || h.m.chat == nil || label(h.m.chat.be) != data.LocalLabel {
		t.Fatalf("setup: list %q, chat %v; want the devbox list beside the Mac chat t1", label(h.m.loadedBE), h.m.chat)
	}
	st, _ := mac().show("t1", 0)
	st.Thread.Status, st.Thread.PendingRequests = "waiting", 1
	h.send(showMsg{label: data.LocalLabel, id: "t1", seq: h.m.reqSeq, st: st})
	for _, it := range h.m.chats.Items() {
		if c := it.(chatItem); c.t.ID == "t1" && (data.IsWaiting(c.t) || c.t.Status != "completed") {
			t.Errorf("devbox row t1 took the Mac chat's state: status %q, pending %d", c.t.Status, c.t.PendingRequests)
		}
	}
}

// plan-check-r21 #1: a Chats list that started before a question is asked (or answered) lands before the open chat's next
// Show can start (one call per machine), so it never undoes the Show's waiting state on the row and the count.
func TestOpenChatWaitingSurvivesOlderList(t *testing.T) {
	for _, answered := range []bool{false, true} {
		f := mac()
		pending := 0
		if answered {
			pending = 1
		}
		setPending := func(n int) {
			f.mu.Lock()
			pending = n
			f.threads["/Users/x/.t3/scratch"][0].PendingRequests = n
			f.mu.Unlock()
		}
		setPending(pending)
		base := f.show
		f.show = func(id string, n int) (data.ThreadState, error) {
			st, err := base(id, n)
			f.mu.Lock()
			st.Thread.PendingRequests = pending
			f.mu.Unlock()
			return st, err
		}
		h := newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"waiting": true`)}, f)
		h.openChat("t1")
		want := 1 - pending

		f.mu.Lock()
		f.listGate = make(chan struct{})
		f.mu.Unlock()
		h.tick(tkSide) // the list call starts and stays in flight
		setPending(want)
		shows := f.count("show")
		h.tick(tkChat)
		if n := f.count("show"); n != shows {
			t.Fatalf("answered %v: a Show started while the list call was in flight", answered)
		}
		close(f.listGate)
		h.settle() // the older list lands, then the Show it held back runs
		if f.count("show") != shows+1 {
			t.Fatalf("answered %v: no Show after the list landed", answered)
		}
		for _, it := range h.m.chats.Items() {
			if c := it.(chatItem); c.t.ID == "t1" && data.IsWaiting(c.t) != (want == 1) {
				t.Errorf("answered %v: row waiting %v; want %v", answered, data.IsWaiting(c.t), want == 1)
			}
		}
		if n := h.m.waitingCount(); n != want {
			t.Errorf("answered %v: count %d; want %d", answered, n, want)
		}
	}
}

// The answer panel and the views draw no escape text under a colour profile (styled text never goes through cols).
func TestAnswerAndViewsHaveNoEscapeTextInColour(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	ask := func(f *fakeBE, keys ...string) func() string {
		return func() string {
			h := newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"waiting": true, "live": true`)}, f)
			h.openChat("t2")
			h.press(keys...)
			return h.view()
		}
	}
	failing := askFake(map[string][]data.Request{"t2": {threeQ()}})
	failing.answerErr = fmt.Errorf("server said no")
	for name, view := range map[string]func() string{
		"question":   ask(askFake(map[string][]data.Request{"t2": {threeQ()}}), "R", " "),
		"other":      ask(askFake(map[string][]data.Request{"t2": {threeQ()}}), "R", "down", "down", "down", "enter", "h", "i"),
		"send error": ask(failing, "R", " ", "tab", "enter", "enter", "enter"),
		"approval":   ask(askFake(map[string][]data.Request{"t2": {{ID: "a", Kind: "approval"}}}), "R"),
		"pinned":     ask(askFake(map[string][]data.Request{"t2": {oneQ()}})),
		"waiting": func() string {
			return waitingHarness(t, 200, 50, viewsState(t, `"waiting": true, "live": true`)).view()
		},
	} {
		if v := stripANSI(view()); strings.Contains(v, "[0m") || strings.Contains(v, "[38;5") {
			t.Errorf("%s: escape text on screen:\n%s", name, v)
		}
	}
}

// 0.e: with view.live on, the chat header and the agent rows show the tool (cut to 60 runes), last activity, run time and ctx.
func TestLiveFieldsGolden(t *testing.T) {
	cmd := "Bash: " + strings.Repeat("x", 200)
	mk := func(w, hh int, state string) *harness {
		f := mac()
		f.tree = sampleTree()
		f.tree.Agents[1].Live = data.Live{Tool: "WebFetch", LastAct: t0.Add(-12 * time.Second), RunStart: t0.Add(-6 * time.Minute), CtxUsed: 60, CtxMax: 200}
		f.live = map[string]data.Live{"t1": {Tool: cmd, LastAct: t0.Add(-5 * time.Second), RunStart: t0.Add(-12 * time.Minute), CtxUsed: 25, CtxMax: 100}}
		h := newHarness(t, w, hh, Options{StatePath: state}, f)
		h.openChat("t1")
		h.press("a", "j") // the running designer: its detail line shows the tool
		return h
	}
	for _, sz := range [][2]int{{80, 24}, {200, 50}} {
		name := fmt.Sprintf("live-on-%d", sz[0])
		h := mk(sz[0], sz[1], viewsState(t, `"live": true`))
		v := h.view()
		assertGrid(t, name, v, sz[0], sz[1], 0, sz[0]-1)
		golden(t, name, v)
		if n := len([]rune(h.m.chat.live.Tool)); n != 60 {
			t.Errorf("tool kept %d runes, want 60", n)
		}
		if sz[0] == 200 {
			h.mustHave("Bash: xxxx")
			for _, s := range []string{"active 5s ago", "ctx 25%", " mem", " 30%", "WebFetch"} {
				h.mustHave(s)
			}
			// At default 40% split (cw=50 < 56), mem replaces last; widening to cw >= 56 brings last back beside ctx and mem.
			hWide := mk(sz[0], sz[1], viewsState(t, `"live": true`))
			hWide.press(">", ">")
			hWide.mustHave(" last")
			hWide.mustHave(" mem")
			if l := h.m.liveLine(140); !strings.Contains(l, "run 12m") { // in the split the run time gives way first (pr 4)
				t.Errorf("wide live line lacks the run time: %q", l)
			}
		}
		off := mk(sz[0], sz[1], "")
		for _, s := range []string{"Bash: x", "active 5s ago", "ctx 25%", "run 12m", " last ", " 30%", "WebFetch"} {
			off.mustNot(s)
		}
	}
}

// 0.e: live and waiting start off and motion on (S4, owner M1), L (or its palette entry) turns one on,
// and state.json keeps it with every other field.
func TestViewsDefaultOffAndRemembered(t *testing.T) {
	p := t.TempDir() + "/state.json"
	if err := os.WriteFile(p, []byte(`{"agentPanePct": 55, "chats": {"order": "title"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, 200, 50, Options{StatePath: p}, mac())
	if h.m.views != (views{Motion: true}) {
		t.Fatalf("views at start %+v, want live and waiting off, motion on", h.m.views)
	}
	h.press("L")
	h.mustHave("Live info on")
	if !h.m.views.Live {
		t.Fatal("L did not turn live info on")
	}
	b, _ := os.ReadFile(p)
	for _, s := range []string{`"live":true`, `"agentPanePct":55`, `"order":"title"`} {
		if !strings.Contains(string(b), s) {
			t.Errorf("state.json lacks %s: %s", s, b)
		}
	}
	h.press("ctrl+p")
	h.typeText("live info")
	h.press("enter")
	if h.m.views.Live {
		t.Error("the palette entry did not turn live info off")
	}
	h.mustHave("Live info off")
	h.press("L")
	h2 := newHarness(t, 200, 50, Options{StatePath: p}, mac())
	if !h2.m.views.Live || h2.m.views.Waiting || !h2.m.views.Motion {
		t.Errorf("reloaded views %+v, want live and motion (never set)", h2.m.views)
	}
	for _, bad := range []string{`{"views": "x"}`, `{"views": {"live": "yes", "waiting": 1, "motion": null}}`} {
		if err := os.WriteFile(p, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if h3 := newHarness(t, 200, 50, Options{StatePath: p}, mac()); h3.m.views != (views{Motion: true}) {
			t.Errorf("%s gives %+v, want live and waiting off, motion on", bad, h3.m.views)
		}
	}
}

// 0.e: help lists the three view keys; W and N flip their views; L typed in the box is text.
func TestViewKeysInHelp(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, mac())
	help := strings.Join(h.m.helpLines(96), "\n")
	for _, want := range [][2]string{{"L", "Live info"}, {"W", "Waiting details"}, {"N", "Animation"}} {
		found := false
		for _, l := range strings.Split(help, "\n") {
			f := strings.Fields(stripPlain(l))
			found = found || len(f) > 1 && f[0] == want[0] && strings.Contains(l, want[1])
		}
		if !found {
			t.Errorf("help lacks %s %q", want[0], want[1])
		}
	}
	h.press("W")
	h.mustHave("Waiting details on")
	h.press("N") // motion starts on (S4), so the first N turns it off
	h.mustHave("Animation off")
	if !h.m.views.Waiting || h.m.views.Motion || h.m.views.Live {
		t.Errorf("views %+v", h.m.views)
	}
	h.press("enter") // open t1, focus the box
	h.typeText("L")
	if h.m.box.Value() != "L" || h.m.views.Live {
		t.Errorf("box %q, live %v", h.m.box.Value(), h.m.views.Live)
	}
}

// 0.f: with the agent pane focused, v and t open the highlighted agent read-only on its own machine.
func TestAgentRowToGhostty(t *testing.T) {
	var calls []string
	o := Options{OpenID: "t1", OpenMachine: "devbox", OpenProject: "/home/x/p",
		Opener: Opener{Name: "Ghostty", Open: func(id, m, p, where, after string, ro bool) (string, bool, error) {
			calls = append(calls, fmt.Sprint(id, "|", m, "|", p, "|", where, "|", ro))
			return "", false, nil
		}}}
	fed := fed4()
	fed.tree = sampleTree()
	h := newHarness(t, 200, 50, o, mac(), fed)
	h.press("esc", "a", "j")
	if h.m.focus != pAgents {
		t.Fatalf("focus %v, want the agent pane", h.m.focus)
	}
	h.press("v", "t")
	want := []string{"a2|devbox|/home/x/p|right|true", "a2|devbox|/home/x/p|tab|true"}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Errorf("calls %q, want %q", calls, want)
	}
	h.press("4", "v") // from the transcript, the chat itself, writable
	if len(calls) != 3 || calls[2] != "t1|devbox|/home/x/p|right|false" {
		t.Errorf("transcript v: %q", calls)
	}
}
