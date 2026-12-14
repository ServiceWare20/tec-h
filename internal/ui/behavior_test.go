package ui

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
)

func TestGammaRowsShowDifferentPaths(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}} {
		h := newHarness(t, sz[0], sz[1], Options{}, mac())
		h.mustHave("~/GAMMA")
		if sz[0] == 200 {
			h.mustHave("~/Work/GitHub_Repo/GAMMA")
		} else {
			h.mustHave("~/W/G/GAMMA")
		}
	}
}

func TestSettledChatsHiddenUntilToggle(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, mac())
	h.mustNot("Old settled chat")
	h.mustHave("1 settled, s shows")
	h.press("s")
	h.mustHave("Old settled chat")
	h.mustHave("s hides settled")
	h.press("s")
	h.mustNot("Old settled chat")
}

func TestChatsOrderWaitingThenRunningThenRecent(t *testing.T) {
	f := mac()
	root := "/Users/x/.t3/scratch"
	f.threads[root] = []data.Thread{
		{ID: "a", Title: "older", Status: "completed", UpdatedAt: t0.Add(-time.Hour)},
		{ID: "b", Title: "newer", Status: "completed", UpdatedAt: t0},
		{ID: "c", Title: "running one", Status: "running", UpdatedAt: t0.Add(-2 * time.Hour)},
		{ID: "d", Title: "needs you", Status: "idle", PendingRequests: 1, UpdatedAt: t0.Add(-3 * time.Hour)},
	}
	h := newHarness(t, 200, 50, Options{}, f)
	v := h.view()
	var order []string
	for _, n := range []string{"needs you", "running one", "newer", "older"} {
		order = append(order, n)
		if strings.Index(v, n) < 0 {
			t.Fatalf("%q missing", n)
		}
	}
	for i := 1; i < len(order); i++ {
		if strings.Index(v, order[i-1]) > strings.Index(v, order[i]) {
			t.Errorf("%q should come before %q", order[i-1], order[i])
		}
	}
}

func TestMachineNotesRender(t *testing.T) {
	f := mac()
	fed := &fakeBE{mc: data.Machine{Label: "devbox", Remote: true, Reachable: false, Note: "ssh: connect to host devbox port 22: Operation timed out"}}
	exp := &fakeBE{mc: data.Machine{Label: "old", Remote: true, Reachable: true, Note: "T3 link expired"}}
	h := newHarness(t, 200, 50, Options{}, f, fed, exp)
	h.mustHave("ssh: connect to host devbox")
	h.mustHave("T3 link expired")
	h.press("1", "j", "j", "j") // row 0 is All machines
	h.press("enter")
	h.mustHave("No projects.")
}

func TestUnreachableMachineProjectsPanel(t *testing.T) {
	f := mac()
	fed := &fakeBE{mc: data.Machine{Label: "devbox", Remote: true, Reachable: false, Note: "Operation timed out"}}
	h := newHarness(t, 200, 50, Options{}, f, fed)
	h.press("1", "j", "j", "enter") // row 0 is All machines
	h.mustHave("devbox is unreachable.")
	h.mustHave("Check it is on, then press r.")
}

func TestNonHTTPSLinkRefused(t *testing.T) {
	var opened []string
	f := mac()
	f.show = func(id string, n int) (data.ThreadState, error) {
		return data.ThreadState{Thread: data.Thread{ID: id, Title: "x", Status: "idle", Link: "http://insecure/x"}}, nil
	}
	h := newHarness(t, 200, 50, Options{OpenURL: func(u string) error { opened = append(opened, u); return nil }}, f)
	h.press("enter", "esc", "w")
	h.mustHave("no web link")
	if len(opened) != 0 {
		t.Errorf("opened %v", opened)
	}
}

func TestHTTPSLinkOpens(t *testing.T) {
	var opened []string
	h := newHarness(t, 200, 50, Options{OpenURL: func(u string) error { opened = append(opened, u); return nil }}, mac())
	h.press("enter", "esc", "w")
	if len(opened) != 1 || opened[0] != "https://example.com/t1" {
		t.Errorf("opened %v", opened)
	}
}

func TestRealWidthAt80x24(t *testing.T) {
	h := newHarness(t, 80, 24, Options{}, mac())
	assertGrid(t, "start", h.view(), 80, 24, 0, 31, 32, 79)
}

// ---- polling ----

// The one-call-per-machine rule is covered by TestTickSkippedWhileCallInFlight and TestChatTickWaitsForBusyCallThenPolls.
func TestPollingIntervals(t *testing.T) {
	f := mac()
	fed := &fakeBE{mc: data.Machine{Label: "devbox", Remote: true, Reachable: true}, show: mac().show}
	h := newHarness(t, 200, 50, Options{}, f, fed)
	want := map[int]time.Duration{tkSide: 15 * time.Second, tkSecond: time.Second, tkAgents: 5 * time.Second}
	got := map[int]time.Duration{}
	for _, tk := range h.ticks {
		got[tk.kind] = tk.d
	}
	for k, d := range want {
		if got[k] != d {
			t.Errorf("kind %d: interval %v, want %v", k, got[k], d)
		}
	}
	if got[tkChat] != 2500*time.Millisecond {
		t.Errorf("idle chat interval %v", got[tkChat])
	}
	// a running open chat on the Mac polls every 1.5 s
	h.press("enter")
	h.ticks = nil
	h.tick(tkChat)
	if h.ticks[0].d != 1500*time.Millisecond {
		t.Errorf("running chat: %v", h.ticks[0].d)
	}
	// on devbox: 3 s running, 5 s otherwise, 30 s sidebar, 10 s agents
	h2 := newHarness(t, 200, 50, Options{OpenID: "x", OpenMachine: "devbox"}, f, fed)
	h2.ticks = nil
	h2.tick(tkChat)
	if h2.ticks[0].d != 3*time.Second {
		t.Errorf("devbox running chat: %v", h2.ticks[0].d)
	}
	h2.ticks = nil
	h2.tick(tkAgents)
	if h2.ticks[0].d != 10*time.Second {
		t.Errorf("devbox agents: %v", h2.ticks[0].d)
	}
}

func TestIdleChatPollsSlowly(t *testing.T) {
	f := mac()
	f.show = func(id string, n int) (data.ThreadState, error) {
		return data.ThreadState{Thread: data.Thread{ID: id, Title: "x", Status: "completed"}}, nil
	}
	fed := &fakeBE{mc: data.Machine{Label: "devbox", Remote: true, Reachable: true}, show: f.show}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter")
	h.ticks = nil
	h.tick(tkChat)
	if h.ticks[0].d != 2500*time.Millisecond {
		t.Errorf("idle chat interval %v, want 2.5s (plan 3.3)", h.ticks[0].d)
	}
	h2 := newHarness(t, 200, 50, Options{OpenID: "x", OpenMachine: "devbox"}, f, fed)
	h2.ticks = nil
	h2.tick(tkChat)
	if h2.ticks[0].d != 5*time.Second {
		t.Errorf("devbox idle chat interval %v, want 5s (plan 3.3)", h2.ticks[0].d)
	}
}

// chatTicks lists the chat-poll intervals requested since the last reset.
func (h *harness) chatTicks() []time.Duration {
	var out []time.Duration
	for _, tk := range h.ticks {
		if tk.kind == tkChat {
			out = append(out, tk.d)
		}
	}
	return out
}

// QA r2 finding 1: a send or a start that makes the open chat run switches to the fast poll at once,
// and the slow timer armed before it no longer polls.
func TestSendOrStartSwitchesToFastPollAtOnce(t *testing.T) {
	idle := data.ThreadState{Thread: data.Thread{ID: "t1", Title: "T", Status: "completed"}}
	for _, c := range []struct {
		name, machine string
		fast          time.Duration
		act           func(h *harness)
	}{
		{"mac send", "local", 1500 * time.Millisecond, func(h *harness) { h.sendText("hi") }},
		{"devbox send", "devbox", 3 * time.Second, func(h *harness) { h.sendText("hi") }},
		{"mac start", "", 1500 * time.Millisecond, func(h *harness) { h.press("n"); h.sendText("hi") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, fed := mac(), &fakeBE{mc: data.Machine{Label: "devbox", Remote: true, Reachable: true}}
			for _, b := range []*fakeBE{f, fed} {
				b.show = func(id string, n int) (data.ThreadState, error) {
					if len(b.sends)+len(b.started) > 0 {
						return data.ThreadState{Thread: thread("r2")}, nil
					}
					return idle, nil
				}
			}
			o := Options{}
			if c.machine != "" {
				o = Options{OpenID: "t1", OpenMachine: c.machine}
			}
			h := newHarness(t, 200, 50, o, f, fed)
			if c.machine == "" {
				h.press("enter", "esc")
			}
			h.tick(tkChat) // the chat is idle: the poll is slow
			slow := h.m.chatGen
			h.ticks = nil
			c.act(h)
			if got := h.chatTicks(); len(got) != 1 || got[0] != c.fast {
				t.Fatalf("chat polls armed after the %s: %v, want [%v]", c.name, got, c.fast)
			}
			h.ticks = nil
			h.send(tickMsg{kind: tkChat, gen: slow})
			if got := h.chatTicks(); len(got) != 0 {
				t.Errorf("the old slow timer still polls: %v", got)
			}
		})
	}
}

// Code check S5F2 #1: a chat tick that meets a busy machine still polls, as soon as that call ends.
func TestChatTickWaitsForBusyCallThenPolls(t *testing.T) {
	f := mac()
	h := newHarness(t, 200, 50, Options{OpenID: "t1"}, f)
	before := f.count("show")
	h.m.busy[data.LocalLabel] = true // a sidebar call is in flight
	h.tick(tkChat)
	if n := f.count("show") - before; n != 0 {
		t.Fatalf("%d shows while the machine was busy", n)
	}
	h.send(threadsMsg{label: data.LocalLabel, project: "elsewhere"}) // that call returns
	if n := f.count("show") - before; n != 1 {
		t.Errorf("%d shows after the busy call ended, want 1", n)
	}
}

// Code check S5F2 #2: a chat started from another project never steers this project's selection.
func TestStartInOtherProjectKeepsSelectionByChat(t *testing.T) {
	f := mac()
	gamma := "/Users/x/Work/GitHub_Repo/GAMMA"
	f.threads[gamma] = []data.Thread{
		{ID: "g1", Title: "one", Status: "completed", UpdatedAt: t0},
		{ID: "g2", Title: "two", Status: "completed", UpdatedAt: t0.Add(-time.Hour)},
	}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("n")                      // a new chat in the first project
	h.press("esc", "2", "j", "enter") // the sidebar moves to GAMMA
	h.press("j")                      // select g2
	h.m.setFocus(pBox)
	h.m.box.Focus()
	h.sendText("hi")
	if len(f.started) != 1 || !strings.HasPrefix(f.started[0], "/Users/x/.t3/scratch|") || h.m.loadedProj.Path != gamma {
		t.Fatalf("setup: started %v, sidebar on %s", f.started, h.m.loadedProj.Path)
	}
	f.threads[gamma] = []data.Thread{
		{ID: "g2", Title: "two", Status: "completed", UpdatedAt: t0.Add(time.Hour)},
		{ID: "g1", Title: "one", Status: "completed", UpdatedAt: t0},
	}
	h.tick(tkSide)
	if it := h.m.chats.SelectedItem().(chatItem); it.t.ID != "g2" {
		t.Errorf("selected %s after the reorder, want g2", it.t.ID)
	}
}

// QA r2 finding 2: starting a chat moves the chats cursor to that chat.
func TestStartedChatIsSelected(t *testing.T) {
	f := mac()
	root := "/Users/x/.t3/scratch"
	f.threads[root] = append(f.threads[root], data.Thread{ID: "thread-new", Title: "brand new", Status: "completed", UpdatedAt: t0.Add(-time.Hour)})
	h := newHarness(t, 200, 50, Options{}, f)
	if it := h.m.chats.SelectedItem().(chatItem); it.t.ID != "t1" {
		t.Fatalf("selected %s before the start", it.t.ID)
	}
	h.press("n")
	h.sendText("hi")
	if it := h.m.chats.SelectedItem().(chatItem); it.t.ID != "thread-new" {
		t.Errorf("selected %s after the start, want thread-new", it.t.ID)
	}
}

func TestTickSkippedWhileCallInFlight(t *testing.T) {
	f := mac()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter")
	before := f.count("show")
	h.m.busy[data.LocalLabel] = true
	h.tick(tkChat)
	h.tick(tkSide)
	if f.count("show") != before || f.count("threads") != 1 {
		t.Errorf("a call started while one was in flight: show %d threads %d", f.count("show"), f.count("threads"))
	}
	h.m.busy[data.LocalLabel] = false
	h.tick(tkChat)
	if f.count("show") != before+1 {
		t.Errorf("show did not run after the call finished: %d", f.count("show"))
	}
}

// ---- pending sends (plan 3.4) ----

// sendScenario opens the first chat and returns a harness whose Show answers come from *cur.
func sendScenario(t *testing.T, cur *data.ThreadState, res data.SendResult, onSend ...func()) (*harness, *fakeBE) {
	f := mac()
	f.show = func(id string, n int) (data.ThreadState, error) { return *cur, nil }
	f.send = func(id, text string) (data.SendResult, error) {
		for _, fn := range onSend {
			fn()
		}
		return res, nil
	}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter")
	return h, f
}

func thread(active string) data.Thread {
	return data.Thread{ID: "t1", Title: "T3 CLI Availability", Status: "running", Provider: "claudeAgent", Model: "claude-opus-5-5", ActiveRunID: active, Link: "https://example.com/t1"}
}

func (h *harness) sendText(s string) {
	h.typeText(s)
	h.press("enter")
}

func TestIdleSendNeverShowsQueuedOrTwice(t *testing.T) {
	cur := &data.ThreadState{Thread: data.Thread{ID: "t1", Title: "T", Status: "completed", Provider: "p", Model: "m"}, Messages: []data.Message{{Role: "assistant", RunID: "r1", Text: "old"}}}
	h, _ := sendScenario(t, cur, data.SendResult{RunID: "r2", Delivery: "started"}, func() {
		*cur = data.ThreadState{Thread: thread("r2"), Messages: cur.Messages} // the run has started, its message is not in the window yet
	})
	h.sendText("hello there")
	h.mustNot("queued")
	h.mustHave("hello there")
	if n := strings.Count(h.view(), "hello there"); n != 1 {
		t.Fatalf("shown %d times", n)
	}
	// the run starts: its message is in the next window, the entry goes away
	*cur = data.ThreadState{Thread: thread("r2"), Messages: []data.Message{{Role: "assistant", RunID: "r1", Text: "old"}, {Role: "user", RunID: "r2", Text: "hello there"}}}
	h.tick(tkChat)
	if n := strings.Count(h.view(), "hello there"); n != 1 {
		t.Fatalf("after the run started: shown %d times\n%s", n, h.view())
	}
	h.mustNot("sent")
	h.mustNot("queued")
}

func TestBusySendQueuedUntilItsMessageAppears(t *testing.T) {
	cur := &data.ThreadState{Thread: thread("r1"), Messages: []data.Message{{Role: "assistant", RunID: "r1", Text: "working"}}}
	h, _ := sendScenario(t, cur, data.SendResult{RunID: "r2", Delivery: "queued"})
	h.sendText("next please")
	h.mustHave("queued")
	h.mustHave("sends when this run ends")
	h.mustHave("◌ 1 queued")
	// previous run still active and the new message absent: stays queued
	h.tick(tkChat)
	h.mustHave("queued")
	// the queued run starts: its message is in the window
	*cur = data.ThreadState{Thread: thread("r2"), Messages: []data.Message{{Role: "assistant", RunID: "r1", Text: "working"}, {Role: "user", RunID: "r2", Text: "next please"}}}
	h.tick(tkChat)
	h.mustNot("queued")
	if n := strings.Count(h.view(), "next please"); n != 1 {
		t.Errorf("shown %d times", n)
	}
}

func TestIdleChatClearsPendingEntry(t *testing.T) {
	cur := &data.ThreadState{Thread: thread("r1")}
	h, _ := sendScenario(t, cur, data.SendResult{RunID: "r2", Delivery: "queued"})
	h.sendText("will vanish")
	h.mustHave("queued")
	*cur = data.ThreadState{Thread: thread("")}
	h.tick(tkChat)
	h.mustNot("queued")
	h.mustNot("will vanish")
}

func TestSendWithoutRunIDClearsOnReturn(t *testing.T) {
	cur := &data.ThreadState{Thread: thread("r1")}
	h, _ := sendScenario(t, cur, data.SendResult{})
	h.sendText("old cli")
	h.mustNot("old cli")
	h.mustNot("queued")
	h.mustNot("sent")
}

func TestSameTextTwiceGivesTwoEntriesClearingSeparately(t *testing.T) {
	cur := &data.ThreadState{Thread: thread("r1")}
	f := mac()
	f.show = func(id string, n int) (data.ThreadState, error) { return *cur, nil }
	n := 0
	f.send = func(id, text string) (data.SendResult, error) {
		n++
		return data.SendResult{RunID: "q" + string(rune('0'+n)), Delivery: "queued"}, nil
	}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter")
	h.sendText("continue")
	h.sendText("continue")
	if c := strings.Count(h.view(), "continue"); c != 2 {
		t.Fatalf("want 2 entries, got %d\n%s", c, h.view())
	}
	h.mustHave("◌ 2 queued")
	*cur = data.ThreadState{Thread: thread("q1"), Messages: []data.Message{{Role: "user", RunID: "q1", Text: "continue"}}}
	h.tick(tkChat)
	if c := strings.Count(h.view(), "queued"); c < 1 || !h.has("◌ 1 queued") {
		t.Errorf("first entry should clear alone:\n%s", h.view())
	}
	if c := strings.Count(h.view(), "continue"); c != 2 {
		t.Errorf("one transcript message plus one pending entry expected, got %d", c)
	}
}

func TestAssistantWindowFromPreviousRunDoesNotClearQueued(t *testing.T) {
	var ms []data.Message
	for i := 0; i < 50; i++ {
		ms = append(ms, data.Message{Role: "assistant", RunID: "r1", Text: "step"})
	}
	cur := &data.ThreadState{Thread: thread("r1"), Messages: ms}
	h, _ := sendScenario(t, cur, data.SendResult{RunID: "r2", Delivery: "queued"})
	h.sendText("later")
	h.tick(tkChat)
	h.tick(tkChat)
	h.mustHave("queued")
}

func TestSecondEnterWhileSendingIsRefused(t *testing.T) {
	cur := &data.ThreadState{Thread: thread("")}
	f := mac()
	f.show = func(id string, n int) (data.ThreadState, error) { return *cur, nil }
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter")
	h.m.sendBusy = true
	h.typeText("second")
	h.press("enter")
	h.mustHave("Still sending. Press enter once it is sent.")
	if len(f.sends) != 0 {
		t.Errorf("sent %v", f.sends)
	}
	if h.m.box.Value() != "second" {
		t.Errorf("typing was blocked: %q", h.m.box.Value())
	}
}

func TestSendFailureRestoresTextAndShowsError(t *testing.T) {
	cur := &data.ThreadState{Thread: thread("")}
	f := mac()
	f.show = func(id string, n int) (data.ThreadState, error) { return *cur, nil }
	f.send = func(id, text string) (data.SendResult, error) {
		return data.SendResult{}, errors.New("t3 failed:\nboom")
	}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter")
	h.sendText("keep me")
	h.mustHave("Couldn't send: t3 failed: boom")
	if h.m.box.Value() != "keep me" {
		t.Errorf("box %q", h.m.box.Value())
	}
}

func TestFailedShowKeepsWindowAndMarksStale(t *testing.T) {
	fail := false
	f := mac()
	base := f.show
	f.show = func(id string, n int) (data.ThreadState, error) {
		if fail {
			return data.ThreadState{}, errors.New("timeout")
		}
		return base(id, n)
	}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter")
	h.mustHave("Accepted and stored")
	fail = true
	h.now = h.now.Add(24 * time.Second)
	h.tick(tkChat)
	h.mustHave("Accepted and stored")
	h.mustHave("✕ not updated for 24s")
}

func TestNewChatStartsWithStatusBarModel(t *testing.T) {
	f := mac()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("n")
	h.mustHave("+ new chat")
	h.mustHave("M changes model")
	h.sendText("build it")
	if len(f.started) != 1 || f.started[0] != "/Users/x/.t3/scratch|build it|claudeAgent/claude-opus-5-5" {
		t.Errorf("started %v", f.started)
	}
	h.mustHave("T3 CLI Availability")
}

func TestModelPickerChoosesForNewChats(t *testing.T) {
	f := mac()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("M")
	h.mustHave("Model for new chats")
	h.mustHave("2 favorites")
	if !regexp.MustCompile(`claude-opus-5-5 +claudeAgent +✓`).MatchString(h.view()) { // ✓ marks what new chats use; the old "default" mark is dropped (DESIGN.md 7.12)
		t.Errorf("the current choice is not marked:\n%s", h.view())
	}
	h.press("j", "enter")
	h.mustNot("Model for new chats")
	h.mustHave("new: claudeMax · sonnet-5-5")
}

func TestOpenedByIDHidesSidebarAndFocusesBox(t *testing.T) {
	f := mac()
	h := newHarness(t, 200, 50, Options{OpenID: "t1", OpenProject: "/Users/x/Work/GitHub_Repo/GAMMA"}, f)
	h.mustNot("[1] Machine")
	h.mustHave("[5] Message")
	h.mustHave("this Mac │ GAMMA")
	assertGrid(t, "by id", h.view(), 200, 50, 0, 199)
	h.press("esc", "z")
	h.mustHave("[1] Machine")
}

func TestSidebarCollapseAndSwapAt60Columns(t *testing.T) {
	h := newHarness(t, 60, 24, Options{}, mac())
	h.mustNot("[1] Machine")
	h.press("z")
	h.mustHave("[1] Machine")
	assertGrid(t, "swapped", h.view(), 60, 24, 0, 59)
	h.press("esc")
	h.mustNot("[1] Machine")
	// widening restores the user's choice
	h.send(sizeMsg(100, 30))
	h.mustHave("[1] Machine")
	h.press("z")
	h.mustNot("[1] Machine")
	h.send(sizeMsg(60, 24))
	h.send(sizeMsg(100, 30))
	h.mustNot("[1] Machine")
}

func TestOpenedByIDOnDevboxSelectsThatMachine(t *testing.T) {
	f := mac()
	fed := &fakeBE{mc: data.Machine{Label: "devbox", Remote: true, Reachable: true}, show: mac().show}
	h := newHarness(t, 200, 50, Options{OpenID: "x", OpenMachine: "devbox"}, f, fed)
	if h.m.sm != 2 || h.m.rowBackend(h.m.sm) == nil || label(h.m.rowBackend(h.m.sm)) != "devbox" || label(h.m.chat.be) != "devbox" { // row 0 is All machines
		t.Errorf("sidebar machine %d, chat machine %q", h.m.sm, label(h.m.chat.be))
	}
	if fed.count("show") == 0 {
		t.Error("the chat was not read from devbox")
	}
	h.mustHave("devbox │")
}

func TestLoadingFrameShowsSpinner(t *testing.T) {
	f := mac()
	gate := make(chan struct{})
	f.gate = gate
	h := newHarness(t, 80, 24, Options{}, f)
	defer close(gate)
	h.mustHave("/ Loading projects…") // frame 1 of the default set, Line (S4); it was Points' "●∙∙"
	golden(t, "loading-80", h.view())
}

func TestSelectedChatStaysSelectedWhenOrderChanges(t *testing.T) {
	f := mac()
	root := "/Users/x/.t3/scratch"
	f.threads[root] = []data.Thread{
		{ID: "a", Title: "alpha", Status: "completed", UpdatedAt: t0},
		{ID: "b", Title: "bravo", Status: "completed", UpdatedAt: t0.Add(-time.Hour)},
	}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("j")
	if it := h.m.chats.SelectedItem().(chatItem); it.t.ID != "b" {
		t.Fatalf("selected %s", it.t.ID)
	}
	f.threads[root] = []data.Thread{
		{ID: "a", Title: "alpha", Status: "completed", UpdatedAt: t0.Add(-2 * time.Hour)},
		{ID: "b", Title: "bravo", Status: "running", UpdatedAt: t0},
		{ID: "c", Title: "charlie", Status: "completed", UpdatedAt: t0.Add(time.Hour)},
	}
	h.tick(tkSide)
	if it := h.m.chats.SelectedItem().(chatItem); it.t.ID != "b" {
		t.Errorf("selection jumped to %s", it.t.ID)
	}
}

// A Show requested before Send returned must not settle the entry (plan 3.4: only results requested after).
func TestStaleShowRequestedBeforeSendReturnedKeepsEntry(t *testing.T) {
	cur := &data.ThreadState{Thread: data.Thread{ID: "t1", Title: "T", Status: "completed", Provider: "p", Model: "m"}}
	h, _ := sendScenario(t, cur, data.SendResult{RunID: "r2", Delivery: "started"}, func() {
		*cur = data.ThreadState{Thread: thread("r2")} // run started, message not in the window yet
	})
	h.sendText("hello stale")
	p := h.m.chat.pending[0]
	h.mustHave("hello stale")
	// the Show that left before Send returned arrives now, showing the idle chat
	stale := data.ThreadState{Thread: data.Thread{ID: "t1", Title: "T", Status: "completed", Provider: "p", Model: "m"}}
	h.send(showMsg{label: data.LocalLabel, id: "t1", seq: p.retSeq, st: stale})
	h.mustHave("hello stale")
	// the next Show is requested after Send returned and settles it
	fresh := data.ThreadState{Thread: thread("r2"), Messages: []data.Message{{Role: "user", RunID: "r2", Text: "hello stale"}}}
	h.send(showMsg{label: data.LocalLabel, id: "t1", seq: p.retSeq + 1, st: fresh})
	if len(h.m.chat.pending) != 0 || strings.Count(h.view(), "hello stale") != 1 {
		t.Errorf("entry not settled:\n%s", h.view())
	}
}

// Code check S5F3 #1: a start whose Threads call is still waiting must not steer the selection
// after the sidebar moves to another project or machine.
func TestSwitchDropsPendingStartSelection(t *testing.T) {
	for _, c := range []struct {
		name   string
		keys   []string
		folder string
		label  string
	}{
		{"project", []string{"esc", "2", "j", "enter"}, "/Users/x/Work/GitHub_Repo/GAMMA", data.LocalLabel},
		{"machine", []string{"esc", "1", "j", "j", "enter", "3"}, "/home/x/proj", "devbox"}, // row 0 is All machines
	} {
		t.Run(c.name, func(t *testing.T) {
			f := mac()
			fed := &fakeBE{mc: data.Machine{Label: "devbox", Remote: true, Reachable: true},
				projects: []data.Project{{ID: "q", Title: "proj", Path: "/home/x/proj", LastActive: t0}}, threads: map[string][]data.Thread{}}
			for _, b := range []*fakeBE{f, fed} {
				b.threads[c.folder] = []data.Thread{
					{ID: "a", Title: "one", Status: "completed", UpdatedAt: t0},
					{ID: "b", Title: "two", Status: "completed", UpdatedAt: t0.Add(-time.Hour)},
				}
			}
			h := newHarness(t, 200, 50, Options{}, f, fed)
			h.press("n")
			h.m.busy[data.LocalLabel] = true // the open chat's Show holds the Mac: the start's Threads call waits
			h.sendText("hi")
			if h.m.selectID != "thread-new" {
				t.Fatalf("setup: selectID %q", h.m.selectID)
			}
			h.press(c.keys...)
			h.m.busy[data.LocalLabel] = false
			h.tick(tkSide)
			h.press("j") // select b
			for _, b := range []*fakeBE{f, fed} {
				b.threads[c.folder] = []data.Thread{
					{ID: "b", Title: "two", Status: "completed", UpdatedAt: t0.Add(time.Hour)},
					{ID: "a", Title: "one", Status: "completed", UpdatedAt: t0},
				}
			}
			h.tick(tkSide)
			if h.m.loadedProj == nil || h.m.loadedProj.Path != c.folder || label(h.m.loadedBE) != c.label {
				t.Fatalf("setup: sidebar not on %s %s", c.label, c.folder)
			}
			if it := h.m.chats.SelectedItem().(chatItem); it.t.ID != "b" {
				t.Errorf("selected %s after the reorder, want b", it.t.ID)
			}
		})
	}
}

// QA r3 finding 1: a Show requested before Send returned that already holds the sent message
// settles the entry, so the message is never shown twice.
func TestOverlappingShowWithTheMessageSettlesEntry(t *testing.T) {
	cur := &data.ThreadState{Thread: data.Thread{ID: "t1", Title: "T", Status: "completed", Provider: "p", Model: "m"}}
	h, _ := sendScenario(t, cur, data.SendResult{RunID: "r2", Delivery: "started"}, func() {
		*cur = data.ThreadState{Thread: thread("r2")} // run started, message not in the window yet
	})
	h.sendText("hello overlap")
	p := h.m.chat.pending[0]
	// the idle-tick Show that left before Send returned arrives now, already holding the message
	early := data.ThreadState{Thread: thread("r2"), Messages: []data.Message{{Role: "user", RunID: "r2", Text: "hello overlap"}}}
	h.send(showMsg{label: data.LocalLabel, id: "t1", seq: p.retSeq, st: early})
	if n := strings.Count(h.view(), "hello overlap"); n != 1 || len(h.m.chat.pending) != 0 {
		t.Errorf("shown %d times, %d entries left:\n%s", n, len(h.m.chat.pending), h.view())
	}
}

func TestMessageTextCannotMoveTheGrid(t *testing.T) {
	f := mac()
	f.show = func(id string, n int) (data.ThreadState, error) {
		return data.ThreadState{Thread: data.Thread{ID: id, Title: "x", Status: "idle", Provider: "claudeAgent", Model: "m"},
			Messages: []data.Message{{Role: "assistant", Text: "a\x1b[2Jb\u009bc\rd\te\x07f\nsecond\n" + strings.Repeat("ab\x1b[2J", 30) + "end"}}}, nil
	}
	h := newHarness(t, 80, 24, Options{}, f)
	h.press("enter", "esc")
	v := h.view()
	if strings.ContainsAny(v, "\x1b\u009b\r\t\x07") {
		t.Errorf("control character reached the screen: %q", v)
	}
	h.mustHave("a^[[2Jb^[[c^Md  e^Gf") // caret text (plan 2.2.e.1); the tab goes to the next stop of 4
	h.mustHave("second")
	h.mustHave("end") // wrapped by its cleaned width, not cut with …
	for _, l := range h.lines() {
		if r := []rune(l); len(r) > 34 && strings.Contains(string(r[34:]), "…") {
			t.Errorf("transcript line cut: %q", l)
		}
	}
	assertGrid(t, "message text", v, 80, 24, 0, 31, 32, 79)
}

// A call that hangs is cancelled, so the one-call-per-machine gate opens again.
func TestHungCallTimesOutAndFreesTheMachine(t *testing.T) {
	f := mac()
	gate := make(chan struct{})
	f.gate = gate
	defer close(gate)
	h := newHarness(t, 80, 24, Options{CallTimeout: 10 * time.Millisecond}, f)
	if h.m.busy[data.LocalLabel] {
		t.Error("machine still busy after the timeout")
	}
	h.mustHave("context deadline exceeded")
}

// The transcript is rewrapped when its messages, pending entries or width change, not on every tick or key.
func TestTranscriptRewrapsOnlyOnChange(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, mac())
	h.press("enter")
	n := h.m.vpBuilds
	h.tick(tkSecond)
	h.tick(tkSecond)
	h.press("esc", "4")
	if h.m.vpBuilds != n {
		t.Errorf("rewrapped %d times with no change", h.m.vpBuilds-n)
	}
	h.tick(tkChat) // a new Show result with the same text still counts as a change of window
	if h.m.vpBuilds == n {
		t.Error("a new window did not rewrap")
	}
	n = h.m.vpBuilds
	h.send(sizeMsg(150, 40))
	if h.m.vpBuilds == n {
		t.Error("a width change did not rewrap")
	}
}

// A just-sent message shows at once as "sending…", and a failed send takes it off the screen at once.
func TestSendingEntryShowsAtOnceAndFailureRemovesIt(t *testing.T) {
	f := mac()
	gate := make(chan struct{})
	defer close(gate)
	f.send = func(id, text string) (data.SendResult, error) {
		<-gate
		return data.SendResult{}, nil
	}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter")
	h.sendText("is this visible")
	h.mustHave("sending…")
	h.mustHave("is this visible")
	p := h.m.chat.pending[0]
	h.send(sendMsg{c: h.m.chat, p: p, err: errors.New("boom")})
	h.mustNot("sending…")
}

// QA r1 finding 1: the chats list pages by the rows it shows, not by a stale stored size.
func TestChatsPageKeysMoveByShownRows(t *testing.T) {
	f := mac()
	root := "/Users/x/.t3/scratch"
	var ts []data.Thread
	for i := 0; i < 62; i++ {
		ts = append(ts, data.Thread{ID: fmt.Sprint("c", i), Title: fmt.Sprintf("chat %02d", i), Status: "completed", UpdatedAt: t0.Add(-time.Duration(i) * time.Minute)})
	}
	f.threads[root] = ts
	h := newHarness(t, 200, 50, Options{}, f)
	var rows int
	if mm := regexp.MustCompile(`(\d+) of 62`).FindStringSubmatch(h.view()); mm != nil {
		fmt.Sscan(mm[1], &rows)
	}
	if rows < 10 {
		t.Fatalf("shown rows %d:\n%s", rows, h.view())
	}
	h.mustHave("chat 00")
	for _, k := range []string{"f", "pgdown", "d"} {
		h.press(k)
		if i := h.m.chats.Index(); i != rows {
			t.Errorf("%s: selected %d, want %d", k, i, rows)
		}
		h.mustNot("chat 00")
		h.mustHave(fmt.Sprintf("chat %02d", rows))
		h.press("b")
		if i := h.m.chats.Index(); i != 0 {
			t.Errorf("b: selected %d, want 0", i)
		}
		h.mustHave("chat 00")
	}
}

// QA r1 finding 2: a remote machine is never shown "reachable" before a call has reached it.
func TestRemoteMachineProbedAtStart(t *testing.T) {
	first := New(Options{Machines: []data.Backend{mac().backend(), (&fakeBE{mc: data.Machine{Label: "devbox", Remote: true, Reachable: true}}).backend()}, StatePath: t.TempDir() + "/state.json"})
	if v := first.View(); strings.Contains(v, "reachable") || !strings.Contains(v, "connecting…") {
		t.Fatalf("first frame, before any Update:\n%s", v)
	}

	gate := make(chan struct{})
	fed := &fakeBE{mc: data.Machine{Label: "devbox", Remote: true, Reachable: true}, gate: gate}
	h := newHarness(t, 200, 50, Options{}, mac(), fed)
	if fed.count("projects") != 1 {
		t.Fatalf("devbox probes at start: %d", fed.count("projects"))
	}
	h.mustNot("devbox  reachable")
	h.mustHave("connecting…")
	close(gate)

	down := &fakeBE{mc: data.Machine{Label: "devbox", Remote: true, Reachable: true}, projErr: errors.New("ssh: connect to host devbox port 22: Operation timed out")}
	down.onProjects = func() {
		down.mc.Reachable, down.mc.Note = false, "ssh: connect to host devbox port 22: Operation timed out"
	}
	h = newHarness(t, 200, 50, Options{}, mac(), down)
	h.mustHave("✕ devbox  ssh: connect to host devbox")
	h.mustNot("connecting…")
	h.mustHave("this Mac") // the Mac's own panels are untouched
}
