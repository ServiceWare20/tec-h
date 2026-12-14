package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/lipgloss"
)

// tenRunning is mac() whose scratch project lists 10 running chats; done makes them all completed instead.
func tenRunning(done bool) *fakeBE {
	f := mac()
	var ts []data.Thread
	for i := range 10 {
		st := "running"
		if done {
			st = "completed"
		}
		ts = append(ts, data.Thread{ID: fmt.Sprint("t", i+1), Title: fmt.Sprint("chat ", i+1), Status: st, Provider: "claudeAgent", Model: "claude-opus-5-5", UpdatedAt: t0})
	}
	f.threads["/Users/x/.t3/scratch"] = ts
	if done {
		base := f.show
		f.show = func(id string, n int) (data.ThreadState, error) {
			st, err := base(id, n)
			st.Thread.Status = "completed"
			return st, err
		}
	}
	return f
}

// 3.9: with motion on and nothing working or waiting, the tick stops once loading ends.
func TestSpinnerStopsWhenIdle(t *testing.T) {
	h := newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"motion": true`)}, tenRunning(true))
	h.openChat("t1")
	if h.m.loadingAny() {
		t.Fatal("still loading")
	}
	n := h.spins
	h.spin()
	if h.spins != n || h.m.spinning {
		t.Errorf("idle: %d spinner ticks scheduled after one fired, spinning %v", h.spins-n, h.m.spinning)
	}
	h.tick(tkSide)
	if h.spins != n {
		t.Errorf("a poll scheduled %d spinner ticks while idle", h.spins-n)
	}
}

// 3.9: 10 working rows share the one tick: each fired tick schedules exactly one more, and nothing starts a second.
func TestSpinnerOneTimer(t *testing.T) {
	h := newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"motion": true`)}, tenRunning(false))
	h.openChat("t1")
	for range 3 {
		n := h.spins
		h.spin()
		if h.spins != n+1 {
			t.Fatalf("one tick fired, %d scheduled, want 1", h.spins-n)
		}
	}
	n := h.spins
	h.press("r", "N", "N")
	h.tick(tkSide)
	if h.spins != n {
		t.Errorf("%d extra spinner ticks while one is in flight", h.spins-n)
	}
}

// 3.9: with motion off, working rows schedule no tick once loading ends.
func TestMotionOffNoTick(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, tenRunning(false))
	h.openChat("t1")
	h.press("N") // motion starts on (S4): N turns it off
	n := h.spins
	h.spin()
	h.tick(tkSide)
	if h.spins != n || h.m.spinning {
		t.Errorf("motion off: %d spinner ticks scheduled, spinning %v", h.spins-n, h.m.spinning)
	}
	h.press("N") // motion on: the one tick starts again
	if h.spins != n+1 || !h.m.spinning {
		t.Errorf("motion on: %d spinner ticks scheduled, spinning %v", h.spins-n, h.m.spinning)
	}
}

// 3.9, 7.25: working rows draw the star cycle without moving a column; the header and status bar draw the star and the word.
func TestMotionRowDot(t *testing.T) {
	for _, on := range []bool{true, false} {
		f := mac()
		f.tree = sampleTree()
		h := newHarness(t, 200, 50, Options{}, f)
		h.openChat("t1")
		h.press("a")
		if !on {
			h.press("N") // motion starts on (S4): N turns it off
			h.send(expireMsg{gen: h.m.statusGen})
		}
		chat := f.threads["/Users/x/.t3/scratch"][0]
		var agent data.Agent
		for _, a := range sampleTree().Agents {
			if a.ThreadID == "a2" {
				agent = a
			}
		}
		widths := map[int]bool{}
		for range 10 {
			k := h.m.ticks % 10
			d := h.m.delegate(false)
			rows := []string{stripPlain(d.chatRow(chat, 60, false)), stripPlain(d.agentRow(agentItem{a: agent}, 100, false))}
			want := "●"
			if on {
				want = starFrames[k]
			}
			for _, r := range rows {
				if !strings.HasPrefix(r, " "+want+" ") {
					t.Errorf("motion %v tick %d: row %q, want %s", on, k, r, want)
				}
				widths[lipgloss.Width(r)] = true
			}
			run := "● running"
			if on {
				run = starFrames[k] + " Working…"
			}
			if hd, sb := stripPlain(h.m.headerLine(100)), stripPlain(h.m.statusBar()); !strings.Contains(hd, run) || !strings.Contains(sb, run) {
				t.Errorf("motion %v tick %d: header %q status %q, want %q", on, k, hd, sb, run)
			}
			h.spin()
		}
		if len(widths) != 2 { // one width for the chat rows, one for the agent rows, on every tick
			t.Errorf("motion %v: row widths %v", on, widths)
		}
	}
}

// 3.9: a working chat row runs the tick only while it is on screen; no chat is open (code-check part 2 r1 #4).
func TestMotionChatRowOnScreen(t *testing.T) {
	f := tenRunning(true)
	ts := f.threads["/Users/x/.t3/scratch"]
	for i := range 30 {
		ts = append(ts, data.Thread{ID: fmt.Sprint("d", i), Title: fmt.Sprint("done ", i), Status: "completed", UpdatedAt: t0})
	}
	ts[0].Status = "running" // grouped first in the default order
	f.threads["/Users/x/.t3/scratch"] = ts
	h := newHarness(t, 80, 24, Options{StatePath: viewsState(t, `"motion": true`)}, f)
	if h.m.chat != nil || !h.m.motionDue() {
		t.Fatalf("running row on screen: chat %v, motionDue %v", h.m.chat, h.m.motionDue())
	}
	h.press("3", "G") // the window scrolls to the last row; the running row leaves the screen
	if h.m.motionDue() {
		t.Error("a running row off screen keeps the tick")
	}
	h.press("g")
	if !h.m.motionDue() {
		t.Error("back on screen: no tick")
	}
}

// 3.9: a working agent row runs the tick while the agent pane shows it; the open chat and its list are idle.
func TestMotionAgentRowOnScreen(t *testing.T) {
	f := tenRunning(true)
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"motion": true`)}, f)
	h.openChat("t1")
	if h.m.motionDue() {
		t.Fatal("idle chat and list: tick due")
	}
	h.press("a")
	if !h.m.motionDue() {
		t.Error("running agents shown: no tick")
	}
	h.press("a") // hide the pane
	if h.m.motionDue() {
		t.Error("agent pane hidden: tick still due")
	}
}

// 3.9: the key that scrolls a working row back into view starts the tick at once (code-check part 2 r2 #1).
func TestMotionTickStartsOnScrollBack(t *testing.T) {
	f := tenRunning(true)
	ts := f.threads["/Users/x/.t3/scratch"]
	for i := range 30 {
		ts = append(ts, data.Thread{ID: fmt.Sprint("d", i), Title: fmt.Sprint("done ", i), Status: "completed", UpdatedAt: t0})
	}
	ts[0].Status = "running"
	f.threads["/Users/x/.t3/scratch"] = ts
	h := newHarness(t, 80, 24, Options{StatePath: viewsState(t, `"motion": true`)}, f)
	h.press("3", "G")
	h.spin() // nothing on screen moves: the tick stops
	if h.m.spinning {
		t.Fatal("tick still running with the working row off screen")
	}
	n := h.spins
	h.press("g")
	if h.spins != n+1 || !h.m.spinning {
		t.Errorf("g: %d spinner ticks scheduled, spinning %v; want the tick at once", h.spins-n, h.m.spinning)
	}
}

// 3.9: list rows under a full-screen overlay are not drawn, so they do not tick; no chat is open (code-check part 2 r2 #2).
func TestMotionListRowsStopUnderOverlays(t *testing.T) {
	f := tenRunning(false)
	f.usage = usageMac().usage
	h := newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"motion": true`)}, f)
	for _, k := range []string{"?", "ctrl+u", "P", "ctrl+p", "M"} {
		h.press(k)
		if h.m.overlay == ovNone || h.m.chat != nil {
			t.Fatalf("%s: overlay %v chat %v", k, h.m.overlay, h.m.chat)
		}
		n := h.spins
		h.spin()
		if h.m.motionDue() || h.spins != n {
			t.Errorf("%s: motionDue %v, %d spinner ticks scheduled under the overlay", k, h.m.motionDue(), h.spins-n)
		}
		h.press("esc")
		if h.m.overlay != ovNone || !h.m.spinning {
			t.Errorf("%s closed: overlay %v spinning %v", k, h.m.overlay, h.m.spinning)
		}
	}
}

// 3.9: the status bar stays drawn under every overlay, so a running open chat's spinner keeps moving there
// (code-check part 2 r3 #1).
func TestMotionStatusBarTicksUnderOverlays(t *testing.T) {
	h := newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"motion": true`)}, usageMac())
	h.openChat("t1") // running
	for _, k := range []string{"?", "ctrl+u", "P", "ctrl+p", "M"} {
		h.press(k)
		if h.m.overlay == ovNone {
			t.Fatalf("%s opened no overlay", k)
		}
		before := stripPlain(h.lines()[48])
		n := h.spins
		h.spin()
		if h.spins != n+1 {
			t.Errorf("%s: %d spinner ticks scheduled, want 1", k, h.spins-n)
		}
		if after := stripPlain(h.lines()[48]); after == before || !strings.Contains(after, h.m.star()+" Working…") {
			t.Errorf("%s: status bar %q -> %q, want the next star frame", k, before, after)
		}
		h.press("esc")
	}
}

// 3.9: the order menu leaves the chat rows drawn only on a wide screen; below 80 columns it takes their place
// (code-check part 2 r3 #2).
func TestMotionOrderMenuKeepsDrawnRows(t *testing.T) {
	for _, c := range []struct {
		w    int
		want bool
	}{{200, true}, {70, false}} {
		h := newHarness(t, c.w, 24, Options{StatePath: viewsState(t, `"motion": true`)}, tenRunning(false))
		h.press("3", "o")
		if h.m.menu == nil {
			t.Fatalf("%d: no order menu", c.w)
		}
		n := h.spins
		h.spin()
		if got := h.spins == n+1; got != c.want || h.m.motionDue() != c.want {
			t.Errorf("%d columns: tick %v motionDue %v, want %v", c.w, got, h.m.motionDue(), c.want)
		}
	}
}

// agentTail is a tree whose only working agent is first, followed by n finished ones.
func agentTail(n int) data.AgentTree {
	as := []data.Agent{{ThreadID: "w", Depth: 1, Status: "running", Title: "working", Model: "claude-opus-5-5"}}
	for i := range n {
		as = append(as, data.Agent{ThreadID: fmt.Sprint("c", i), Depth: 1, Status: "completed", Title: fmt.Sprint("done ", i), Model: "claude-opus-5-5"})
	}
	return data.AgentTree{RootID: "t1", Agents: as}
}

// 3.9: a working agent row scrolled out of the agent list's window no longer runs the tick (code-check part 2 r2 #3).
func TestMotionAgentRowScrolledOut(t *testing.T) {
	f := tenRunning(true)
	f.tree = agentTail(40)
	h := newHarness(t, 200, 24, Options{StatePath: viewsState(t, `"motion": true`)}, f)
	h.openChat("t1")
	h.press("a")
	if !h.m.motionDue() {
		t.Fatal("working agent on screen: no tick")
	}
	h.press("G")
	if h.m.motionDue() {
		t.Error("working agent scrolled out: tick still due")
	}
}

// 3.9: in the narrow layout the tree-only pane shows its agents; an agent's own thread hides the tree (code-check part 2 r2 #3).
func TestMotionNarrowAgentPane(t *testing.T) {
	f := tenRunning(true)
	f.tree = agentTail(3)
	h := newHarness(t, 80, 24, Options{StatePath: viewsState(t, `"motion": true`)}, f)
	h.openChat("t1")
	h.press("a")
	if !h.m.treeOnly() || !h.m.motionDue() {
		t.Fatalf("tree-only pane with a working agent: treeOnly %v, motionDue %v", h.m.treeOnly(), h.m.motionDue())
	}
	h.press("enter") // the working agent's thread replaces the tree
	if !h.m.agentThd || h.m.motionDue() {
		t.Errorf("agent thread over the tree: agentThd %v, motionDue %v", h.m.agentThd, h.m.motionDue())
	}
}

// 3.9: rows that only wait keep the tick too: a waiting chat row with no open chat, then a waiting agent row in the drawn pane
// (code-check part 2 r4 #1).
func TestMotionWaitingRowsKeepTick(t *testing.T) {
	f := tenRunning(true)
	f.threads["/Users/x/.t3/scratch"][0].PendingRequests = 1 // waits, status still "completed"
	h := newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"motion": true`)}, f)
	n := h.spins
	h.spin()
	if !h.m.motionDue() || h.spins != n+1 {
		t.Errorf("waiting chat row: motionDue %v, %d ticks scheduled, want 1", h.m.motionDue(), h.spins-n)
	}

	f = tenRunning(true)
	f.tree = data.AgentTree{RootID: "t1", Agents: []data.Agent{{ThreadID: "w", Depth: 1, Status: "waiting", Title: "asks", Model: "claude-opus-5-5"}}}
	h = newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"motion": true`)}, f)
	h.openChat("t1")
	h.press("a")
	n = h.spins
	h.spin()
	if !h.m.motionDue() || h.spins != n+1 {
		t.Errorf("waiting agent row: motionDue %v, %d ticks scheduled, want 1", h.m.motionDue(), h.spins-n)
	}
}

// 3.9: "Window too small." draws no glyph, so a running open chat schedules no tick there (code-check part 2 r4 #2).
func TestMotionNoTickWhenTooSmall(t *testing.T) {
	h := newHarness(t, 200, 50, Options{StatePath: viewsState(t, `"motion": true`)}, usageMac())
	h.openChat("t1") // running
	h.send(sizeMsg(25, 10))
	h.mustHave("Window too small.")
	n := h.spins
	h.spin()
	if h.m.motionDue() || h.spins != n {
		t.Errorf("too small: motionDue %v, %d spinner ticks scheduled", h.m.motionDue(), h.spins-n)
	}
}

// 3.9: a waiting mark keeps its glyph and pulses between warning (4 ticks) and muted (4 ticks); off, it stays warning.
func TestMotionWaitingPulse(t *testing.T) {
	for tick := range 8 {
		for _, on := range []bool{true, false} {
			g, st := rowDelegate{motion: on, tick: tick}.animate(gWait, sWarn)
			want := cWarning
			if on && tick >= 4 {
				want = cMuted
			}
			if g != gWait || st.GetForeground() != want {
				t.Errorf("motion %v tick %d: %s %v, want %v", on, tick, g, st.GetForeground(), want)
			}
		}
	}
}

// D6: idle in the Git view with motion on, a timer tick costs what it costs with motion off: no spinner tick and
// no extra frame (a whole graph render per second, unseen) before the runtime's own render.
func TestGitViewIdleTick(t *testing.T) {
	renders := map[bool]int{}
	for _, on := range []bool{true, false} {
		f := gsMac()
		for p, ts := range f.threads {
			for i := range ts {
				ts[i].Status = "completed"
			}
			f.threads[p] = ts
		}
		h := newHarness(t, 120, 40, Options{StatePath: viewsState(t, fmt.Sprintf(`"motion": %v`, on))}, f)
		h.press("@")
		h.settle()
		h.spin() // the boot spinner stops on its first tick with nothing to animate
		if h.m.loadingAny() || h.m.spinning {
			t.Fatalf("motion %v: not idle (loading %v, spinning %v)", on, h.m.loadingAny(), h.m.spinning)
		}
		n, now := h.spins, h.m.o.Now
		h.m.o.Now = func() time.Time { renders[on]++; return now() } // every frame reads the clock
		for range 5 {
			h.tick(tkSecond)
		}
		if h.spins != n || h.m.spinning {
			t.Errorf("motion %v: %d spinner ticks scheduled by 5 timer ticks", on, h.spins-n)
		}
	}
	if renders[true] != renders[false] {
		t.Errorf("5 timer ticks read the clock %d times with motion on, %d with it off: a frame is rendered that nobody sees", renders[true], renders[false])
	}
}
