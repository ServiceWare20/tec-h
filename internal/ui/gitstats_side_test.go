package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	tea "github.com/charmbracelet/bubbletea"
)

// The side detail (plan 4.9, checks 4.g).

// motionOn is a state file with view.motion on (master's S4 default, written out so the test says it).
func motionOn(t *testing.T, extra string) string {
	p := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(p, []byte(`{"views":{"motion":true`+extra+`}}`), 0o600)
	return p
}

func TestSideDetailToggle(t *testing.T) {
	type view struct {
		keys  []string
		title string
	}
	views := []view{{[]string{"@"}, "Commit 731fc0de"}, {[]string{"@", "}"}, "Branch"}, {[]string{"@", "}", "}"}, "Pull request #12"},
		{[]string{"#"}, "T3 CLI Availability"}, {[]string{"#", "A"}, "Sub-agent"}, {[]string{"$"}, "devbox"}}
	for _, v := range views {
		hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, gsMac())
		hn.press(v.keys...)
		if hn.m.sideShown() {
			t.Fatalf("%v: open on a fresh state", v.keys)
		}
		hn.press("e")
		if !hn.m.sideShown() || !strings.Contains(hn.lines()[1], v.title) {
			t.Errorf("%v e: shown %v, row 1 %q", v.keys, hn.m.sideShown(), hn.lines()[1])
		}
		if strings.Contains(hn.view(), "├") && v.keys[0] != "$" { // the 3-row detail area is hidden
			t.Errorf("%v: the detail area still shows", v.keys)
		}
		hn.press("e")
		if hn.m.sideShown() {
			t.Errorf("%v: e did not close", v.keys)
		}
		hn.press("e", "esc")
		if hn.m.sideShown() || hn.m.tab() == "chats" {
			t.Errorf("%v: esc closed %v, tab %q", v.keys, !hn.m.sideShown(), hn.m.tab())
		}
	}
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, gsMac())
	hn.press("e") // the Chats view: nothing
	if hn.m.views.Detail {
		t.Error("e in Chats opened the detail")
	}
	hn.press("@", "enter", "e") // the Diff: nothing
	if hn.m.sideShown() || !hn.m.vw.diff {
		t.Error("e in the Diff opened the detail")
	}
	hn.press("esc", "!", "enter")
	hn.typeText("e")
	if hn.m.box.Value() != "e" {
		t.Errorf("box %q", hn.m.box.Value())
	}
}

func TestSideDetailLayout(t *testing.T) {
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, gsMac())
	hn.press("@", "e")
	cw := 200 - hn.m.sidebarWidth()
	dw, _ := agentWidth(cw, 40)
	if got := 200 - hn.panelLeftAny(); got != dw {
		t.Errorf("panel %d wide, want %d", got, dw)
	}
	if cw-dw < 36 {
		t.Errorf("list %d", cw-dw)
	}
	assertGrid(t, "200", hn.view(), 200, 50)
	for _, sz := range [][2]int{{120, 40}, {80, 24}} {
		hn.send(sizeMsg(sz[0], sz[1]))
		assertGrid(t, "side", hn.view(), sz[0], sz[1])
	}
	p := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(p, []byte(`{"views":{"detail":true,"tab":"git","motionSet":true}}`), 0o600)
	hn = newHarness(t, 80, 24, Options{StatePath: p}, gsMac())
	if hn.m.sideShown() {
		t.Fatal("80×24 opened on the panel")
	}
	hn.press("e")
	if !hn.m.sideShown() || !strings.Contains(hn.lines()[1], "Commit 731fc0de") || !strings.HasPrefix(string([]rune(hn.lines()[1])[32:]), "╭") {
		t.Fatalf("peek: %q", hn.lines()[1])
	}
	hn.press("j")
	if !strings.Contains(hn.lines()[1], "Commit e33ec0de") {
		t.Errorf("j: the panel did not follow: %q", hn.lines()[1])
	}
	hn.press("esc")
	if hn.m.sideShown() || hn.m.tab() != "git" {
		t.Fatal("esc did not return to the list")
	}
	if c, _ := hn.m.selCommit(); c.Hash != "e33ec0de" {
		t.Errorf("back on %s", c.Hash)
	}
	if s, _ := loadState(p); !s.Views.Detail {
		t.Error("the peek wrote views.detail")
	}
	h2 := newHarness(t, 80, 24, Options{}, gsMac()) // a fresh state: the peek never turns the setting on
	h2.press("@", "e")
	if s, _ := loadState(h2.m.o.StatePath); !h2.m.sideShown() || s.Views.Detail || h2.m.views.Detail {
		t.Errorf("peek from a fresh state: shown %v, saved %v", h2.m.sideShown(), s.Views.Detail)
	}
	hn.send(sizeMsg(200, 50))
	if !hn.m.sideShown() {
		t.Error("200×50 with views.detail on: no panel")
	}
	hn.press("esc")
	if s, _ := loadState(p); s.Views.Detail || hn.m.sideShown() {
		t.Error("esc at 200×50 did not save the detail off")
	}
}

func TestSideDetailWidth(t *testing.T) {
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, gsMac())
	hn.press("@", ">")
	if hn.m.statusMsg != "side detail is closed" {
		t.Errorf("closed: %q", hn.m.statusMsg)
	}
	hn.press("e", ">")
	if hn.m.statusMsg != "detail 45%" || hn.m.detailPct() != 45 || hn.m.pct != defaultPct {
		t.Errorf("> : %q pct %d agent %d", hn.m.statusMsg, hn.m.detailPct(), hn.m.pct)
	}
	for range 6 {
		hn.press(">")
	}
	if hn.m.statusMsg != "detail at 70%" || hn.m.detailPct() != 70 {
		t.Errorf("at the limit: %q %d", hn.m.statusMsg, hn.m.detailPct())
	}
	hn.press("1", ">") // focus on the sidebar: still the side detail, the view's meaning
	if hn.m.statusMsg != "detail at 70%" || hn.m.pct != defaultPct {
		t.Errorf("sidebar focus: %q, agent pane %d", hn.m.statusMsg, hn.m.pct)
	}
	hn.send(sizeMsg(120, 40)) // CW 82
	hn.press("<", ">")
	if hn.m.statusMsg != "detail 70%, held at 46 columns (list minimum)" {
		t.Errorf("120 at 70: %q", hn.m.statusMsg)
	}
	for range 10 {
		hn.press("<")
	}
	if hn.m.statusMsg != "detail at 25%" {
		t.Errorf("at 25: %q", hn.m.statusMsg)
	}
	hn.press(">", "<")
	if hn.m.statusMsg != "detail 25%, held at 44 columns (panel minimum)" {
		t.Errorf("120 at 25: %q", hn.m.statusMsg)
	}
	hn.send(sizeMsg(80, 24))
	hn.press("4", "e", ">") // below 120 the panel is the whole pane: no hold message
	if hn.m.statusMsg != "detail 30%" {
		t.Errorf("80: %q", hn.m.statusMsg)
	}
	hn.press("esc", "!", "enter", "esc", "a", ">") // the Chats view: the agent pane
	if hn.m.pct != 45 || hn.m.detailPct() != 30 {
		t.Errorf("chats: agent pane %d, detail %d", hn.m.pct, hn.m.detailPct())
	}
}

// slideFrames sends the slide's ticks and returns the panel's left column after the key and after each tick.
func slideFrames(hn *harness, key string) []int {
	hn.press(key)
	cols := []int{hn.panelLeftAny()}
	for range 3 {
		hn.send(slideMsg{gen: hn.m.vw.slideGen})
		cols = append(cols, hn.panelLeftAny())
	}
	return cols
}

// panelLeftAny finds the side panel's top-left corner on the view's first row, -1 when none.
func (h *harness) panelLeftAny() int {
	r := []rune(h.lines()[1])
	for i := len(r) - 1; i > h.m.sidebarWidthNow(); i-- {
		if r[i] == '╭' {
			return i
		}
	}
	return -1
}

func TestSideDetailSlide(t *testing.T) {
	for _, extra := range []string{"", `,"motionSet":false`} {
		var ticks []time.Duration
		hn := newHarness(t, 200, 50, Options{StatePath: motionOn(t, extra)}, gsMac())
		o := hn.m.o.Tick
		hn.m.o.Tick = func(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
			if _, ok := fn(time.Time{}).(slideMsg); ok {
				ticks = append(ticks, d)
			}
			return o(d, fn)
		}
		hn.press("@")
		final := 200 - hn.m.sideWidth(200-hn.m.sidebarWidth())
		cols := slideFrames(hn, "e")
		if len(ticks) != 3 || ticks[0] != 30*time.Millisecond {
			t.Errorf("ticks %v", ticks)
		}
		for i := 1; i < len(cols); i++ {
			if cols[i] >= cols[i-1] {
				t.Errorf("open: column %v does not move left", cols)
			}
		}
		if cols[3] != final || hn.m.vw.slide != 0 {
			t.Errorf("open ends at %d (slide %d), want %d", cols[3], hn.m.vw.slide, final)
		}
		if total := time.Duration(len(ticks)) * 30 * time.Millisecond; total != 90*time.Millisecond {
			t.Errorf("last frame at %v", total)
		}
		ticks = nil
		cols = slideFrames(hn, "e")
		for i := 1; i < 3; i++ {
			if cols[i] <= cols[i-1] {
				t.Errorf("close: column %v does not move right", cols)
			}
		}
		if cols[3] != -1 || strings.Contains(hn.lines()[2], "Commit") {
			t.Errorf("close does not end with the list full width: %v", cols)
		}
		// e after tick 1 reverses from that frame, the one tick in flight carries on
		hn.press("e")
		hn.send(slideMsg{gen: hn.m.vw.slideGen})
		at := hn.panelLeftAny()
		busy := hn.m.vw.slideBusy
		n := len(ticks)
		hn.press("e")
		if hn.m.vw.slideOpen || len(ticks) != n || !busy || !hn.m.vw.slideBusy {
			t.Errorf("reverse: open %v ticks %d→%d busy %v", hn.m.vw.slideOpen, n, len(ticks), hn.m.vw.slideBusy)
		}
		hn.send(slideMsg{gen: hn.m.vw.slideGen})
		if hn.panelLeftAny() <= at {
			t.Errorf("reverse moved left: %d → %d", at, hn.panelLeftAny())
		}
		hn.send(slideMsg{gen: hn.m.vw.slideGen - 1}) // a stale tick changes nothing
		if hn.m.vw.slide == 0 {
			t.Error("a stale tick moved the slide")
		}
	}
}

func TestSideDetailNoMotion(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	hn := newHarness(t, 200, 50, Options{StatePath: p}, gsMac())
	hn.press("N") // master S4: motion is on by default, so one N turns it off and marks it set
	hn.press("@")
	hn.spin()
	hn.spin()
	spins := hn.spins
	final := 200 - hn.m.sideWidth(200-hn.m.sidebarWidth())
	hn.press("e")
	if hn.panelLeftAny() != final || hn.m.vw.slide != 0 || hn.m.vw.slideBusy {
		t.Errorf("motion off: column %d slide %d busy %v", hn.panelLeftAny(), hn.m.vw.slide, hn.m.vw.slideBusy)
	}
	if hn.spins > spins+1 { // the settle may start the loading spinner once; the slide adds no tick
		t.Errorf("spinner ticks %d → %d", spins, hn.spins)
	}
}

func TestSideDetailCommitSettle(t *testing.T) {
	f := gsMac()
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, f)
	hn.press("@", "e")
	hn.send(settleMsg{gen: hn.m.vw.settleGen})
	if f.count("commit:731fc0de") != 1 {
		t.Fatalf("open: %v", f.calls)
	}
	hn.press("j")
	first := hn.m.vw.settleGen
	hn.press("j")
	hn.send(settleMsg{gen: first}) // the first move's tick fires while the cursor is still moving: stale
	hn.press("j")
	hn.send(settleMsg{gen: first + 1})
	hn.send(settleMsg{gen: hn.m.vw.settleGen})
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, "commit:") {
			n++
		}
	}
	if n != 2 || f.count("commit:d93cc0de") != 1 {
		t.Errorf("three j: %v", f.calls)
	}
	hn.press("k", "k", "k")
	hn.send(settleMsg{gen: hn.m.vw.settleGen})
	if f.count("commit:731fc0de") != 1 {
		t.Errorf("a seen hash read again: %v", f.calls)
	}
}

func TestSideDetailStates(t *testing.T) {
	f := gsMac()
	f.gs.detailGate = make(chan struct{})
	hn := newHarness(t, 120, 40, Options{StatePath: motionOff(t)}, f)
	hn.now = specNow
	hn.press("@", "e")
	hn.send(settleMsg{gen: hn.m.vw.settleGen})
	hn.mustHave("Loading message and files…")
	golden(t, "side-loading-120", hn.view())
	close(f.gs.detailGate)
	hn.settle()

	f = gsMac()
	f.mc = data.Machine{Label: "devbox", Remote: true, Reachable: true}
	f.gs.detailErr = errors.New("devbox answered: unknown verb commit")
	hn = newHarness(t, 120, 40, Options{StatePath: motionOff(t)}, f)
	hn.press("@", "e")
	hn.send(settleMsg{gen: hn.m.vw.settleGen})
	hn.mustHave("Commit detail unavailable on devbox.") // the panel is 40 cells: the lines wrap
	hn.mustHave("devbox answered: unknown verb commit")
	hn.mustHave("devbox runs an older tec-h.")
	hn.press("j")
	if c, _ := hn.m.selCommit(); c.Hash != "e33ec0de" {
		t.Error("the list is not usable")
	}

	f = gsMac()
	f.gs.detailErr = errors.New("ssh: connect to host devbox port 22: Operation timed out")
	f.mc = data.Machine{Label: "devbox", Remote: true, Reachable: true}
	hn = newHarness(t, 120, 40, Options{StatePath: motionOff(t)}, f)
	hn.press("@", "e")
	hn.send(settleMsg{gen: hn.m.vw.settleGen})
	hn.mustHave("devbox is unreachable.")

	// D7: devbox goes down mid-session; the call that finds it marks it unreachable, and the list stays usable
	f = gsMac()
	f.gs.detailErr = errors.New("ssh: connect to host devbox port 22: Operation timed out")
	f.mc = data.Machine{Label: "devbox", Remote: true, Reachable: true}
	hn = newHarness(t, 120, 40, Options{}, f)
	hn.press("@")
	f.mu.Lock()
	f.mc.Reachable, f.mc.Note = false, "ssh: connect to host devbox port 22: Operation timed out"
	f.mu.Unlock()
	hn.press("e")
	hn.send(settleMsg{gen: hn.m.vw.settleGen})
	hn.mustHave("devbox is unreachable.")
	hn.mustHave("Lusenuj musogu goni")
	hn.press("j")
	if c, _ := hn.m.selCommit(); c.Hash != "e33ec0de" {
		t.Error("D7: the list is not usable while devbox is down")
	}

	f = gsMac()
	long := "Subject\n\n" + strings.Repeat("A long body line that wraps in the panel and goes on.\n", 40)
	f.gs.details = map[string]data.CommitDetail{"731fc0de": {Hash: "731fc0de", Message: long}}
	hn = newHarness(t, 120, 40, Options{StatePath: motionOff(t)}, f)
	hn.press("@", "e")
	hn.send(settleMsg{gen: hn.m.vw.settleGen})
	hn.mustHave(" more lines")
	hn.mustHave("enter shows the full diff")

	hn = newHarness(t, 120, 40, Options{StatePath: motionOff(t)}, gsMac())
	hn.press("#", "A", "G", "e")
	hn.mustHave("in parent")
	hn.mustHave("No transcript of its own")

	hn = newHarness(t, 120, 40, Options{StatePath: motionOff(t)}, gsMac())
	hn.now = specNow
	hn.press("@")
	hn.selectHash("2c10c0de")
	hn.press("e")
	hn.mustHave("No chat linked to this commit.")
	hn.press("e")
	hn.selectHash("3212c0de")
	if got := hn.detailRow(2); got != "made in: Kelera Batemujab Sasilu Le…  run 2 (guess: chats shared this checkout)" {
		t.Errorf("120×40 detail row: %q", got)
	}
	hn.press("e")
	hn.mustHave("  (guess: chats shared this checkout)")
	golden(t, "side-guess-120", hn.view())
	hn.press("e")
	hn.send(sizeMsg(80, 24))
	if got := hn.detailRow(2); got != "made in: Kelera Batemujab Sas…  run 2 (guess)" {
		t.Errorf("80×24 detail row: %q", got)
	}
	hn.selectHash("671dc0de")
	if got := hn.detailRow(2); got != "made in: Koh Gobu to Workbuilder and …  run 4" {
		t.Errorf("80×24 linked row: %q", got)
	}
}

func TestSideDetailGolden(t *testing.T) {
	for _, c := range []struct {
		name string
		keys []string
	}{{"graph", []string{"@"}}, {"stats", []string{"#"}}} {
		for _, sz := range [][2]int{{200, 50}, {80, 24}} {
			f := gsMac()
			f.gs.details = map[string]data.CommitDetail{"3212c0de": {Hash: "3212c0de", Author: "Example Robin-Jackson", Message: "Sasilu: suru the Batemujab leporo potu to Dame\n\nBatemujab cukuf libigiket from the zipera jima and the mejanu jima.",
				Files: []data.FileDiff{{Path: "GAMexp/frontend/src/components/Header.tsx", Deleted: 3}}}}
			hn := newHarness(t, sz[0], sz[1], Options{StatePath: motionOff(t)}, f)
			hn.now = specNow
			hn.press(c.keys...)
			if c.name == "graph" {
				hn.selectHash("3212c0de")
			}
			hn.press("e")
			hn.send(settleMsg{gen: hn.m.vw.settleGen})
			v := hn.view()
			assertGrid(t, c.name, v, sz[0], sz[1])
			if bad := foreignGlyphs(v, "┬┴"); len(bad) > 0 {
				t.Errorf("glyphs: %q", string(bad))
			}
			golden(t, fmt.Sprintf("side-%s-%d", c.name, sz[0]), v)
			last := hn.lines()[sz[1]-1]
			want := map[int]string{200: " e close detail  j/k move  enter open  < > width  { } views", 80: " e esc back to list  j/k move"}[sz[0]]
			if !strings.HasPrefix(last, want) {
				t.Errorf("%s %d key row: %q", c.name, sz[0], last)
			}
		}
	}
}
