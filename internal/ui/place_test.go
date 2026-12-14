package ui

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/data"
	"github.com/ServiceWare20/tec-h/internal/keys"
)

func ghostOpener(g *ghCalls) Opener { return Opener{Name: "Ghostty", Open: g.open} }

// ghCalls records Opener.Open calls as "id|machine|project|where|afterPane|readOnly"; panes are returned in order.
type ghCalls struct {
	calls []string
	panes []string
	fell  bool
}

func (g *ghCalls) open(id, m, p, where, after string, ro bool) (string, bool, error) {
	g.calls = append(g.calls, fmt.Sprint(id, "|", m, "|", p, "|", where, "|", after, "|", ro))
	pane := ""
	if len(g.panes) > 0 {
		pane, g.panes = g.panes[0], g.panes[1:]
	}
	return pane, g.fell, nil
}

// fed2 is fed4 with a second chat in its scratch project.
func fed2() *fakeBE {
	f := fed4()
	p := "/home/x/.t3/scratch"
	f.threads[p] = append(f.threads[p], data.Thread{ID: "ft2", Title: "Second devbox chat", Status: "completed", Provider: "claudeAgent", Model: "claude-opus-5-5", UpdatedAt: t0.Add(-1)})
	return f
}

// 3.4: v on a highlighted chat in Chats opens that chat, on its machine, and leaves the open chat and focus alone.
func TestGhosttyHighlightedChat(t *testing.T) {
	g := &ghCalls{}
	h := newHarness(t, 200, 50, Options{Opener: ghostOpener(g)}, mac7(), fed2())
	h.toDevboxProject()
	h.selectChat("ft1")
	h.press("enter", "esc") // ft1 open, transcript focused
	h.selectChat("ft2")
	h.press("v")
	if want := []string{"ft2|devbox|/home/x/.t3/scratch|right||false"}; !reflect.DeepEqual(g.calls, want) {
		t.Fatalf("calls %q, want %q", g.calls, want)
	}
	if h.m.chat.id != "ft1" || h.m.focus != pChats {
		t.Errorf("open chat %s focus %v; want ft1 and Chats", h.m.chat.id, h.m.focus)
	}
	h.mustHave("Opened on the right: Second devbox chat")
	h.press("t", "V")
	if len(g.calls) != 3 || g.calls[1] != "ft2|devbox|/home/x/.t3/scratch|tab||false" || g.calls[2] != "ft2|devbox|/home/x/.t3/scratch|down||false" {
		t.Errorf("t and V: %q", g.calls)
	}
	h.press("/", "z", "z", "z", "enter", "v") // no chat row highlighted
	h.mustHave("No chat selected.")
	if len(g.calls) != 3 {
		t.Errorf("a call with no chat highlighted: %q", g.calls)
	}
	h.press("esc", "4", "v")
	if len(g.calls) != 4 || g.calls[3] != "ft1|devbox|/home/x/.t3/scratch|right||false" {
		t.Errorf("transcript v: %q", g.calls)
	}
}

// 3.3: V splits below, with the same target rule as v and t.
func TestGhosttyDownKey(t *testing.T) {
	g := &ghCalls{}
	o := Options{OpenID: "t1", OpenMachine: "devbox", OpenProject: "/home/x/p", Opener: ghostOpener(g)}
	fed := fed4()
	fed.tree = sampleTree()
	h := newHarness(t, 200, 50, o, mac(), fed)
	h.press("esc", "V")
	h.mustHave("Opened below tec-h: T3 CLI Availability")
	h.press("a", "j", "V")
	want := []string{"t1|devbox|/home/x/p|down||false", "a2|devbox|/home/x/p|down||true"}
	if !reflect.DeepEqual(g.calls, want) {
		t.Errorf("calls %q, want %q", g.calls, want)
	}
}

// A rebound key longer than 2 cells shows whole in the picker's key column.
func TestPlacePickerLongKey(t *testing.T) {
	keysHome(t, "ghostty.split = ctrl+v\nghostty.tab = alt+t\n")
	b, ps := keys.Load(Specs(Actions()), Reserved())
	h := newHarness(t, 200, 50, Options{Bindings: b, Problems: ps, Opener: ghostOpener(&ghCalls{})}, mac())
	h.openChat("t1")
	h.press("P")
	h.mustHave("ctrl+v")
	h.mustHave("alt+t")
}

// 3.8: each place calls Opener.Open with its word; the last pane comes back as afterPane.
func TestPlacePicker(t *testing.T) {
	g := &ghCalls{panes: []string{"T-1", "T-2", "T-3", "T-4"}}
	h := newHarness(t, 200, 50, Options{Opener: ghostOpener(g)}, mac())
	h.openChat("t1")
	h.press("P")
	h.mustHave("Open in Ghostty")
	h.mustHave("Below the last pane tec-h opened")
	h.mustHave("No pane opened yet, so these two open") // the note wraps in the 46-column box
	h.mustNot("Not in Ghostty")
	h.press("esc")
	if h.m.overlay != ovNone || len(g.calls) != 0 {
		t.Fatalf("esc: overlay %v calls %q", h.m.overlay, g.calls)
	}
	for i := range 6 {
		h.press("P")
		for range i {
			h.press("j")
		}
		if i == 3 {
			g.fell = true
		}
		h.press("enter")
		g.fell = false
		if h.m.overlay != ovNone {
			t.Fatalf("place %d left the picker open", i+1)
		}
		switch i {
		case 0:
			h.mustHave("Opened on the right: T3 CLI Availability")
		case 2:
			h.mustHave("Opened below the last pane: T3 CLI Availability")
		case 3:
			h.mustHave("The last pane is closed; opened below tec-h instead")
		case 4:
			h.mustHave("Opened in a new tab: T3 CLI Availability")
		case 5:
			h.mustHave("Opened in a new window: T3 CLI Availability")
		}
	}
	want := []string{
		"t1|local|/Users/x/.t3/scratch|right||false",
		"t1|local|/Users/x/.t3/scratch|down|T-1|false",
		"t1|local|/Users/x/.t3/scratch|last-down|T-2|false",
		"t1|local|/Users/x/.t3/scratch|last-right|T-3|false",
		"t1|local|/Users/x/.t3/scratch|tab|T-4|false",
		"t1|local|/Users/x/.t3/scratch|window|T-4|false",
	}
	if !reflect.DeepEqual(g.calls, want) {
		t.Errorf("calls\n %q\nwant\n %q", g.calls, want)
	}
	h.press("P")
	h.mustNot("No pane opened yet")
}

// 3.8: with no pane opened yet, places 3 and 4 open below tec-h and say so as place 2 does.
func TestPlaceNoPaneYet(t *testing.T) {
	for _, n := range []int{2, 3} {
		g := &ghCalls{}
		h := newHarness(t, 200, 50, Options{Opener: ghostOpener(g)}, mac())
		h.openChat("t1")
		h.press("P")
		h.mustHave("No pane opened yet, so these two open")
		for range n {
			h.press("j")
		}
		h.press("enter")
		if want := []string{"t1|local|/Users/x/.t3/scratch|down||false"}; !reflect.DeepEqual(g.calls, want) {
			t.Errorf("place %d: calls %q, want %q", n+1, g.calls, want)
		}
		h.mustHave("Opened below tec-h: T3 CLI Availability")
		h.mustNot("The last pane is closed")
	}
	// Window opener: every place opens a new Terminal window, no lastPane set.
	g := &ghCalls{}
	h := newHarness(t, 200, 50, Options{Opener: Opener{Name: "Terminal", WindowOnly: true, Open: g.open}}, mac())
	h.openChat("t1")
	h.press("P")
	h.mustHave("Open in Terminal")
	h.mustHave("This terminal cannot split, so every place")
	h.mustNot("No pane opened yet")
	h.press("enter")
	h.mustHave("Opened in a new Terminal window: T3 CLI Availability")
	if h.m.lastPane != "" {
		t.Errorf("window opener set lastPane %q", h.m.lastPane)
	}
}

// 3.8: the picker opens on an agent read-only, and refuses when there is nothing to open.
func TestPlacePickerTargets(t *testing.T) {
	g := &ghCalls{}
	f := mac()
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{Opener: ghostOpener(g)}, f)
	h.press("4", "P")
	h.mustHave("No chat open.")
	if h.m.overlay != ovNone {
		t.Fatal("picker opened with no chat")
	}
	h.openChat("t1")
	h.press("a", "j", "P")
	h.mustHave("Design round 2  read-only")
	h.press("j", "enter")
	if want := []string{"a2|local|/Users/x/.t3/scratch|down||true"}; !reflect.DeepEqual(g.calls, want) {
		t.Errorf("calls %q, want %q", g.calls, want)
	}
}

// 3.7: alt+1-5 reach their panel from anywhere, typing included, and close any overlay first.
func TestAltDigitFromBox(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {oneQ()}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t1")
	h.press("i")
	h.typeText("ab")
	h.press("alt+3")
	if h.m.focus != pChats || h.m.box.Value() != "ab" {
		t.Fatalf("focus %v box %q", h.m.focus, h.m.box.Value())
	}
	h.press("ctrl+p")
	h.typeText("zz")
	h.press("alt+2")
	if h.m.overlay != ovNone || h.m.focus != pProjects || h.m.palette.FilterInput.Value() != "zz" {
		t.Errorf("palette: overlay %v focus %v filter %q", h.m.overlay, h.m.focus, h.m.palette.FilterInput.Value())
	}
	h.press("/", "g", "alt+3")
	if h.m.focus != pChats || h.m.proj.FilterInput.Value() != "g" {
		t.Errorf("projects filter: focus %v filter %q", h.m.focus, h.m.proj.FilterInput.Value())
	}
	h.press("4", "alt+5")
	if h.m.focus != pBox {
		t.Errorf("alt+5 from the transcript: focus %v", h.m.focus)
	}
	if h.m.box.Value() != "ab" {
		t.Errorf("box %q", h.m.box.Value())
	}
	h.press("esc")
	h.openChat("t2")
	h.press("R", "enter") // Red picked, on to Send
	h.press("k", "enter") // Other
	h.typeText("x")
	h.press("alt+3")
	if h.m.overlay != ovNone || h.m.focus != pChats {
		t.Fatalf("answer panel: overlay %v focus %v", h.m.overlay, h.m.focus)
	}
	h.openChat("t2")
	h.press("R")
	if h.m.ans == nil || !reflect.DeepEqual(h.m.ans.picks["q1"].Picks, []string{"Red"}) {
		t.Errorf("picks not kept: %+v", h.m.ans)
	}
}

func TestPlaceCannot(t *testing.T) {
	g := &ghCalls{}
	op := Opener{
		Name:   "tmux",
		Cannot: map[string]string{"window": "tmux cannot open a window"},
		Open:   g.open,
	}
	h := newHarness(t, 200, 50, Options{Opener: op}, mac())
	h.openChat("t1")
	h.press("P")
	h.mustHave("Open in tmux")
	h.mustHave("New window: tmux cannot open a window.")
	for range 5 {
		h.press("j")
	}
	h.press("enter")
	h.mustHave("tmux cannot open a window")
	if h.m.overlay != ovPlace || h.m.place == nil || h.m.place.cur != 5 {
		t.Fatalf("picker should stay open on cursor 5, got overlay=%v place=%+v", h.m.overlay, h.m.place)
	}
	if len(g.calls) != 0 {
		t.Errorf("calls = %q, want 0", g.calls)
	}
}

func TestOpenerWhy(t *testing.T) {
	for _, k := range []string{"v", "V", "t", "P"} {
		t.Run(k, func(t *testing.T) {
			g := &ghCalls{}
			op := Opener{
				Why:  "No window to open over ssh.",
				Open: g.open,
			}
			h := newHarness(t, 80, 24, Options{Opener: op}, mac())
			h.openChat("t1")
			h.press("esc", k)
			if h.m.overlay != ovPlace {
				t.Fatalf("key %s: overlay=%v, want ovPlace", k, h.m.overlay)
			}
			h.mustHave("No window to open over ssh.")
			h.mustHave("tmux new -A -s tec-h tec-h")
			if len(g.calls) != 0 {
				t.Errorf("key %s: Open called %d times", k, len(g.calls))
			}
		})
	}
}

func TestOfferTmux(t *testing.T) {
	var got []string
	wantArgv := []string{"tmux", "new-session", "-s", "tec-h", "--", "/opt/tec-h/tec-h", "t1", "--machine", "local", "--project", "/Users/x/.t3/scratch"}
	op := Opener{
		Why: "No window to open over ssh.",
		Restart: func(id, mach, proj string, ro bool) ([]string, error) {
			got = append(got, fmt.Sprintf("%s|%s|%s|%v", id, mach, proj, ro))
			return wantArgv, nil
		},
	}
	h := newHarness(t, 80, 24, Options{Opener: op}, mac())
	h.openChat("t1")
	h.press("esc", "v")
	h.mustHave("Open in tmux")
	h.mustHave("Start tmux and reopen tec-h inside it, on")
	h.mustHave("Yes, start tmux")
	h.press("enter")
	if want := []string{"t1|local|/Users/x/.t3/scratch|false"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Restart calls = %q, want %q", got, want)
	}
	if !h.quit {
		t.Error("expected tea.Quit")
	}
	if !reflect.DeepEqual(h.m.execArgv, wantArgv) {
		t.Errorf("execArgv = %q, want %q", h.m.execArgv, wantArgv)
	}
}

func TestOfferTmuxNoChat(t *testing.T) {
	var got []string
	wantArgv := []string{"tmux", "new-session", "-s", "tec-h", "--", "/bin/sh", "-c", `exec "$0"`, "/opt/tec-h/tec-h"}
	op := Opener{
		Why: "No terminal to open a window in.",
		Restart: func(id, mach, proj string, ro bool) ([]string, error) {
			got = append(got, fmt.Sprintf("%s|%s|%s|%v", id, mach, proj, ro))
			return wantArgv, nil
		},
	}
	h := newHarness(t, 80, 24, Options{Opener: op}, mac())
	h.press("n", "esc", "v") // new-chat form -> no chat open
	h.mustHave("Start tmux and reopen tec-h inside it?")
	h.mustNot("inside it, on")
	h.press("enter")
	if want := []string{"|||false"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Restart calls = %q, want %q", got, want)
	}
	if !h.quit || !reflect.DeepEqual(h.m.execArgv, wantArgv) {
		t.Errorf("quit=%v execArgv=%q", h.quit, h.m.execArgv)
	}
}

func TestOfferTmuxNo(t *testing.T) {
	calls := 0
	op := Opener{
		Why: "No window to open over ssh.",
		Restart: func(id, mach, proj string, ro bool) ([]string, error) {
			calls++
			return []string{"tmux"}, nil
		},
	}
	h := newHarness(t, 80, 24, Options{Opener: op}, mac())
	h.openChat("t1")
	// esc closes with 0 calls
	h.press("esc", "v", "esc")
	if h.m.overlay != ovNone || calls != 0 || h.quit {
		t.Fatalf("esc: overlay=%v calls=%d quit=%v", h.m.overlay, calls, h.quit)
	}
	// j three times clamps to No (row 1), enter closes with 0 calls
	h.press("v", "j", "j", "j", "enter")
	if h.m.overlay != ovNone || calls != 0 || h.quit {
		t.Fatalf("j*3 enter: overlay=%v calls=%d quit=%v", h.m.overlay, calls, h.quit)
	}
}

func TestOfferWhileSending(t *testing.T) {
	t.Run("send to open chat in flight", func(t *testing.T) {
		gate := make(chan struct{})
		f := mac()
		f.send = func(id, text string) (data.SendResult, error) {
			<-gate
			return data.SendResult{RunID: "r9", Delivery: "started"}, nil
		}
		var calls []string
		op := Opener{
			Why: "No window to open over ssh.",
			Restart: func(id, mach, proj string, ro bool) ([]string, error) {
				calls = append(calls, id)
				return []string{"tmux", "attach-session", "-t", "=tec-h"}, nil
			},
		}
		h := newHarness(t, 80, 24, Options{Opener: op}, f)
		h.openChat("t1")
		h.press("i")
		h.typeText("hello")
		h.press("enter")
		if !h.m.sendBusy {
			t.Fatal("expected sendBusy true")
		}
		h.press("esc", "v", "enter")
		h.mustHave("Still sending; try again when it's sent")
		if len(calls) != 0 || h.quit || h.m.overlay != ovPlace {
			t.Fatalf("while sending: calls=%v quit=%v overlay=%v", calls, h.quit, h.m.overlay)
		}
		close(gate)
		h.settle()
		h.press("enter")
		if !reflect.DeepEqual(calls, []string{"t1"}) || !h.quit {
			t.Fatalf("after send: calls=%v quit=%v", calls, h.quit)
		}
	})

	t.Run("new chat first send in flight", func(t *testing.T) {
		gate := make(chan struct{})
		f := mac()
		f.startGate = gate
		var calls []string
		op := Opener{
			Why: "No window to open over ssh.",
			Restart: func(id, mach, proj string, ro bool) ([]string, error) {
				calls = append(calls, id)
				return []string{"tmux", "attach-session", "-t", "=tec-h"}, nil
			},
		}
		h := newHarness(t, 80, 24, Options{Opener: op}, f)
		h.press("n")
		h.typeText("start me")
		h.press("enter")
		if !h.m.sendBusy || !h.m.rootChat().newChat {
			t.Fatalf("expected sendBusy && newChat, got sendBusy=%v newChat=%v", h.m.sendBusy, h.m.rootChat().newChat)
		}
		h.press("esc", "v", "enter")
		h.mustHave("Still sending; try again when it's sent")
		if len(calls) != 0 || h.quit || h.m.overlay != ovPlace {
			t.Fatalf("while starting: calls=%v quit=%v overlay=%v", calls, h.quit, h.m.overlay)
		}
		close(gate)
		h.settle()
		h.press("enter")
		if !reflect.DeepEqual(calls, []string{"thread-new"}) || !h.quit {
			t.Fatalf("after start: calls=%v quit=%v, want [thread-new] and quit", calls, h.quit)
		}
	})
}

func TestOfferTmuxFails(t *testing.T) {
	op := Opener{
		Why: "No window to open over ssh.",
		Restart: func(id, mach, proj string, ro bool) ([]string, error) {
			return nil, errors.New("tmux: boom")
		},
	}
	h := newHarness(t, 80, 24, Options{Opener: op}, mac())
	h.openChat("t1")
	h.press("esc", "v", "enter")
	h.mustHave("tmux: boom")
	if h.quit || h.m.overlay != ovPlace || h.m.place.cur != 0 {
		t.Fatalf("on error: quit=%v overlay=%v place=%+v", h.quit, h.m.overlay, h.m.place)
	}
}

func TestOfferInstall(t *testing.T) {
	op := Opener{
		Why:     "No window to open over ssh.",
		Install: "sudo dnf install tmux\nsudo apt install tmux",
	}
	h := newHarness(t, 80, 24, Options{Opener: op}, mac())
	h.openChat("t1")
	h.press("esc", "v")
	h.mustHave("tmux is not installed. Install it with")
	h.mustHave("sudo dnf install tmux")
	h.mustHave("sudo apt install tmux")
	h.mustNot("Yes, start tmux")
	h.press("enter")
	if h.m.overlay != ovNone || h.quit {
		t.Fatalf("enter on install variant: overlay=%v quit=%v", h.m.overlay, h.quit)
	}
}

func TestOfferNestedHintOnly(t *testing.T) {
	op := Opener{
		Why: "No window to open over ssh.",
	}
	h := newHarness(t, 80, 24, Options{Opener: op}, mac())
	h.openChat("t1")
	h.press("esc", "v")
	h.mustHave("No window to open over ssh.")
	h.mustHave("tmux new -A -s tec-h tec-h")
	h.mustNot("Yes, start tmux")
	h.mustNot("tmux is not installed")
	h.press("enter")
	if h.m.overlay != ovNone || h.quit {
		t.Fatalf("enter on hint-only: overlay=%v quit=%v", h.m.overlay, h.quit)
	}
}

func TestOfferWarnsDraft(t *testing.T) {
	op := Opener{
		Why: "No window to open over ssh.",
		Restart: func(id, mach, proj string, ro bool) ([]string, error) {
			return []string{"tmux"}, nil
		},
	}
	// Empty box: no warning, cursor starts on Yes (0)
	h := newHarness(t, 80, 24, Options{Opener: op}, mac())
	h.openChat("t1")
	h.press("esc", "v")
	h.mustNot("Yes loses the unsent text")
	if h.m.place.cur != 0 {
		t.Errorf("empty box cursor = %d, want 0 (Yes)", h.m.place.cur)
	}
	h.press("esc")

	// Box holds "hello": warning shown, cursor starts on No (1)
	h.press("i")
	h.typeText("hello")
	h.press("esc", "v")
	h.mustHave("Yes loses the unsent text in the message")
	if h.m.place.cur != 1 {
		t.Errorf("draft cursor = %d, want 1 (No)", h.m.place.cur)
	}
}

func TestOfferRestartInFlightIgnoresEnter(t *testing.T) {
	gate := make(chan struct{})
	calls := 0
	op := Opener{
		Why: "No window to open over ssh.",
		Restart: func(id, mach, proj string, ro bool) ([]string, error) {
			calls++
			<-gate
			return []string{"tmux", "attach-session", "-t", "=tec-h"}, nil
		},
	}
	h := newHarness(t, 80, 24, Options{Opener: op}, mac())
	h.openChat("t1")
	h.press("esc", "v", "enter")
	// Second enter while Restart is still in flight must be ignored.
	h.press("enter", "j")
	if h.m.place.cur != 0 {
		t.Errorf("cursor moved while Restart in flight: %d", h.m.place.cur)
	}
	close(gate)
	h.settle()
	if calls != 1 || !h.quit {
		t.Fatalf("calls=%d quit=%v, want 1 and quit", calls, h.quit)
	}
}

func TestOfferStaleRestartIgnored(t *testing.T) {
	run := func(t *testing.T, restartErr error, afterEnter func(*harness)) *harness {
		t.Helper()
		gate := make(chan struct{})
		op := Opener{
			Why: "No window to open over ssh.",
			Restart: func(id, mach, proj string, ro bool) ([]string, error) {
				<-gate
				if restartErr != nil {
					return nil, restartErr
				}
				return []string{"tmux", "attach-session", "-t", "=tec-h"}, nil
			},
		}
		h := newHarness(t, 80, 24, Options{Opener: op}, mac())
		h.openChat("t1")
		h.press("esc", "v", "enter")
		afterEnter(h)
		close(gate)
		h.settle()
		return h
	}

	t.Run("esc then reopen v does not quit", func(t *testing.T) {
		h := run(t, nil, func(h *harness) { h.press("esc", "v") })
		if h.quit || h.m.execArgv != nil {
			t.Fatalf("stale restart quit=%v execArgv=%q, want false/nil", h.quit, h.m.execArgv)
		}
		if h.m.overlay != ovPlace || h.m.place == nil || h.m.place.asking {
			t.Fatalf("overlay=%v place=%+v, want open idle offer", h.m.overlay, h.m.place)
		}
	})

	t.Run("open help with ? does not quit", func(t *testing.T) {
		h := run(t, nil, func(h *harness) { h.press("?") })
		if h.quit || h.m.execArgv != nil {
			t.Fatalf("stale restart in help: quit=%v execArgv=%q, want false/nil", h.quit, h.m.execArgv)
		}
		if h.m.overlay != ovHelp || h.m.place != nil {
			t.Fatalf("overlay=%v place=%+v, want ovHelp and nil place", h.m.overlay, h.m.place)
		}
	})

	t.Run("open palette with ctrl+p does not quit", func(t *testing.T) {
		h := run(t, nil, func(h *harness) { h.press("ctrl+p") })
		if h.quit || h.m.execArgv != nil {
			t.Fatalf("stale restart in palette: quit=%v execArgv=%q, want false/nil", h.quit, h.m.execArgv)
		}
		if h.m.overlay != ovPalette || h.m.place != nil {
			t.Fatalf("overlay=%v place=%+v, want ovPalette and nil place", h.m.overlay, h.m.place)
		}
	})

	t.Run("stale restart error is ignored after esc and reopen", func(t *testing.T) {
		h := run(t, errors.New("tmux: stale boom"), func(h *harness) { h.press("esc", "v") })
		if h.quit || h.m.execArgv != nil {
			t.Fatalf("stale error quit=%v execArgv=%q", h.quit, h.m.execArgv)
		}
		h.mustNot("tmux: stale boom")
	})
}

func TestPickerTitlePerOpener(t *testing.T) {
	g := &ghCalls{}
	dummyRestart := func(id, mach, proj string, ro bool) ([]string, error) { return []string{"tmux"}, nil }
	cases := []struct {
		name  string
		w, h  int
		op    Opener
		draft string
		title string
		keys  []string
	}{
		{"place-ghostty-80", 80, 24, Opener{Name: "Ghostty", Open: g.open}, "", "", []string{"P"}},
		{"place-ghostty-200", 200, 50, Opener{Name: "Ghostty", Open: g.open}, "", "", []string{"P"}},
		{"place-tmux-80", 80, 24, Opener{Name: "tmux", Cannot: map[string]string{"window": "tmux cannot open a window"}, Open: g.open}, "", "", []string{"P"}},
		{"place-tmux-200", 200, 50, Opener{Name: "tmux", Cannot: map[string]string{"window": "tmux cannot open a window"}, Open: g.open}, "", "", []string{"P"}},
		{"place-term-80", 80, 24, Opener{Name: "Terminal", WindowOnly: true, Open: g.open}, "", "", []string{"P"}},
		{"place-term-200", 200, 50, Opener{Name: "Terminal", WindowOnly: true, Open: g.open}, "", "", []string{"P"}},
		{"place-why-80", 80, 24, Opener{Why: "No window to open over ssh.", Restart: dummyRestart}, "", "", []string{"v"}},
		{"place-why-200", 200, 50, Opener{Why: "No window to open over ssh.", Restart: dummyRestart}, "", "", []string{"v"}},
		{"offer-draft-80", 80, 24, Opener{Why: "No window to open over ssh.", Restart: dummyRestart}, "hello", "", []string{"v"}},
		{"offer-install-80", 80, 24, Opener{Why: "No window to open over ssh.", Install: "sudo dnf install tmux\nsudo apt install tmux"}, "", "", []string{"v"}},
		{"offer-noterm-80", 80, 24, Opener{Why: "No window to open over ssh.", Install: "tmux can't start in this terminal (TERM=dumb)"}, "", "", []string{"v"}},
		{"offer-hint-80", 80, 24, Opener{Why: "No window to open over ssh."}, "", "", []string{"v"}},
		{"offer-long-60", 60, 24, Opener{Why: "No window to open over ssh.", Restart: dummyRestart}, "", "2.2 Saved searches and filters for every remote machine", []string{"v"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := mac()
			if c.title != "" {
				f.threads["/Users/x/.t3/scratch"][0].Title = c.title
				origShow := f.show
				f.show = func(id string, n int) (data.ThreadState, error) {
					st, err := origShow(id, n)
					st.Thread.Title = c.title
					return st, err
				}
			}
			h := newHarness(t, c.w, c.h, Options{Opener: c.op}, f)
			h.openChat("t1")
			if c.draft != "" {
				h.press("i")
				h.typeText(c.draft)
			}
			h.press("esc")
			h.press(c.keys...)
			v := h.view()
			assertGrid(t, c.name, v, c.w, c.h)
			if bad := foreignGlyphs(v, ""); len(bad) > 0 {
				t.Errorf("glyphs outside DESIGN.md section 5: %q", string(bad))
			}
			if strings.ContainsAny(v, "\x1b") {
				t.Error("escape byte in a frame")
			}
			golden(t, c.name, v)
		})
	}
}
