package ui

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// 4.2.a: every frame of the star and of every offered set is one cell per glyph, and every glyph is in DESIGN.md §5.
func TestSpinnerSetsOneCell(t *testing.T) {
	sets := map[string][]string{"star": starFrames}
	for _, s := range spinnerSets {
		sets[s.Name] = s.Spinner.Frames
	}
	if len(sets) != 4 {
		t.Fatalf("sets %v, want star, Line, Points, Pulse", sets)
	}
	for name, fs := range sets {
		for _, f := range fs {
			for _, r := range f {
				if w := lipgloss.Width(string(r)); w != 1 {
					t.Errorf("%s frame %q: %q is %d cells", name, f, r, w)
				}
				if r > 127 && !strings.ContainsRune(glyphSet, r) {
					t.Errorf("%s frame %q: %q is not in DESIGN.md §5", name, f, r)
				}
			}
		}
	}
	if got := setByName("nope").Frames; !reflect.DeepEqual(got, spinner.Line.Frames) {
		t.Errorf("unknown set gives %q, want Line", got)
	}
}

// 4.2.b: with nothing saved, loading lines use Line, one frame per tick.
func TestLoadingLineUsesLine(t *testing.T) {
	h := newHarness(t, 80, 24, Options{}, mac())
	nm, _ := h.m.Update(keyMsg("ctrl+u")) // usage stays loading: its call is not run
	h.m = nm.(Model)
	first := -1
	for i, f := range spinner.Line.Frames {
		if h.m.spinnerLine() == f {
			first = i
		}
	}
	if first < 0 {
		t.Fatalf("loading frame %q is not a Line frame", h.m.spinnerLine())
	}
	for i := range 5 {
		want := spinner.Line.Frames[(first+i)%4] + " Loading usage"
		if !h.has(want) {
			t.Fatalf("tick %d: no %q:\n%s", i, want, h.view())
		}
		h.spin()
	}
}

// runningLive is mac() whose running chat t1 reports tool.
func runningLive(tool string) *fakeBE {
	f := mac()
	f.live = map[string]data.Live{"t1": {Tool: tool}}
	return f
}

// 4.2.a: running chat rows, agent rows, the header and the status bar draw the star cycle, one frame per tick,
// with live info off; the header and status bar add the tool word.
func TestStarsOnRunningRows(t *testing.T) {
	f := runningLive("Bash: go test ./...")
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t1")
	h.press("a")
	chat := f.threads["/Users/x/.t3/scratch"][0]
	var agent data.Agent
	for _, a := range sampleTree().Agents {
		if a.ThreadID == "a2" {
			agent = a
		}
	}
	first := h.m.ticks
	for i := range 12 {
		star := starFrames[(first+i)%10]
		d := h.m.delegate(false)
		for _, r := range []string{stripPlain(d.chatRow(chat, 60, false)), stripPlain(d.agentRow(agentItem{a: agent}, 100, false))} {
			if !strings.HasPrefix(r, " "+star+" ") {
				t.Errorf("tick %d: row %q, want %s", i, r, star)
			}
		}
		want := star + " Bash…"
		if hd, sb := stripPlain(h.m.headerLine(100)), stripPlain(h.m.statusBar()); !strings.HasPrefix(strings.TrimSpace(hd), want) || !strings.Contains(sb, want) {
			t.Errorf("tick %d: header %q status %q, want %q", i, hd, sb, want)
		}
		h.spin()
	}
}

// 4.1.b frames: the running chat at tick 3 and 4, a long MCP word, the set picker and N off, at both sizes.
func TestStarFrames(t *testing.T) {
	for _, c := range []struct {
		name  string
		tool  string
		keys  []string
		ticks int
	}{
		{"s4-row", "Bash: go test ./...", nil, 3},
		{"s4-tick", "Bash: go test ./...", nil, 4},
		{"s4-cut", "mcp__plugin_playwright_playwright__browser_network_requests", nil, 7},
		{"s4-pick", "Bash: go test ./...", []string{"ctrl+p", "loading anim", "enter", "j"}, 1},
		{"s4-off", "Bash: go test ./...", []string{"N"}, 2},
	} {
		for _, sz := range [][2]int{{80, 24}, {200, 50}} {
			name := c.name + map[int]string{80: "-80", 200: "-200"}[sz[0]]
			h := newHarness(t, sz[0], sz[1], Options{}, runningLive(c.tool))
			h.openChat("t1")
			for _, k := range c.keys {
				if len(k) > 1 && strings.Contains(k, " ") {
					h.typeText(k)
					continue
				}
				h.press(k)
			}
			for range c.ticks {
				h.spin()
			}
			v := h.view()
			assertGrid(t, name, v, sz[0], sz[1])
			if bad := foreignGlyphs(v, ""); len(bad) > 0 {
				t.Errorf("%s: glyphs outside DESIGN.md section 5: %q", name, string(bad))
			}
			golden(t, name, v)
		}
	}
}

// 4.2.a, §7.25: the word is Live.Tool's name before ":" (an MCP name: its last part) + "…", at most 24 cells, else "Working…".
func TestWordFromLiveTool(t *testing.T) {
	for tool, want := range map[string]string{
		"":                    "Working…",
		"Bash: go test ./...": "Bash…",
		"WebFetch":            "WebFetch…",
		"mcp__plugin_playwright_playwright__browser_take_screenshot":  "browser_take_screenshot…",
		"mcp__plugin_playwright_playwright__browser_network_requests": "browser_network_request…",
		"AVeryLongToolNameThatGoesOnAndOn":                            "AVeryLongToolNameThatGo…",
	} {
		if got := toolWord(tool); got != want || lipgloss.Width(got) > 24 {
			t.Errorf("toolWord(%q) = %q, want %q", tool, got, want)
		}
	}
	h := newHarness(t, 80, 24, Options{}, runningLive("Read"))
	h.openChat("t1")
	h.mustHave(h.m.star() + " Read…")
	h.m.chat.live.Tool = ""
	h.mustHave(h.m.star() + " Working…")
}

// 4.2.a, owner M1 A: motion is on unless the owner pressed N; N saves motion and motionSet; a restart keeps it.
func TestMotionDefaultOn(t *testing.T) {
	if h := newHarness(t, 80, 24, Options{}, mac()); !h.m.views.Motion {
		t.Error("no state: motion off")
	}
	p := viewsState(t, `"motion": false, "live": true`)
	h := newHarness(t, 80, 24, Options{StatePath: p}, mac())
	if !h.m.views.Motion {
		t.Error(`"motion": false without motionSet: motion off`)
	}
	h.press("N")
	h.mustHave("Animation off")
	b, _ := os.ReadFile(p)
	if h.m.views.Motion || !strings.Contains(string(b), `"motion":false`) || !strings.Contains(string(b), `"motionSet":true`) {
		t.Errorf("after N: motion %v, state %s", h.m.views.Motion, b)
	}
	h = newHarness(t, 80, 24, Options{StatePath: p}, mac())
	if h.m.views.Motion {
		t.Error("restart after N: motion on")
	}
	h.press("N")
	h.mustHave("Animation on")
	if h = newHarness(t, 80, 24, Options{StatePath: p}, mac()); !h.m.views.Motion {
		t.Error("restart after N twice: motion off")
	}
}

// 4.2.a: N off stops the star on rows, header and status bar, and loading lines still turn; on, everything turns.
func TestMotionOneSwitch(t *testing.T) {
	for _, on := range []bool{true, false} {
		f := runningLive("Bash: ls")
		f.tree = sampleTree()
		h := newHarness(t, 200, 50, Options{}, f)
		h.openChat("t1")
		h.press("a")
		if !on {
			h.press("N")
		}
		nm, _ := h.m.Update(keyMsg("ctrl+u"))
		h.m = nm.(Model)
		var hd, sb []string
		frames := map[string]bool{}
		for range 3 {
			hd = append(hd, stripPlain(h.m.headerLine(100)))
			sb = append(sb, stripPlain(h.m.statusBar()))
			frames[h.m.spinnerLine()] = true
			d := h.m.delegate(false)
			r := stripPlain(d.chatRow(f.threads["/Users/x/.t3/scratch"][0], 60, false))
			if moving := !strings.HasPrefix(r, " ● "); moving != on {
				t.Errorf("motion %v: row %q", on, r)
			}
			h.spin()
		}
		if moving := hd[0] != hd[1] && sb[0] != sb[1]; moving != on {
			t.Errorf("motion %v: header %q status %q", on, hd, sb)
		}
		if !on && (!strings.Contains(hd[0], "● running") || !strings.Contains(sb[0], "● running")) {
			t.Errorf("motion off: header %q status %q, want ● running", hd[0], sb[0])
		}
		if len(frames) != 3 {
			t.Errorf("motion %v: loading frames %v, want 3 different", on, frames)
		}
	}
}

// 4.2.a, §7.25: view.spinner (palette) opens the picker; enter applies the set and saves it; a restart keeps it.
func TestSpinnerPick(t *testing.T) {
	p := t.TempDir() + "/state.json"
	h := newHarness(t, 80, 24, Options{StatePath: p}, mac())
	h.press("ctrl+p")
	h.typeText("loading anim")
	h.press("enter")
	h.mustHave("Loading animation")
	h.mustHave("Used by loading lines.")
	h.mustHave("✓ Line")
	h.press("j", "enter")
	h.mustHave("Loading animation: Points")
	if h.m.overlay != ovNone || !reflect.DeepEqual(h.m.spin.Spinner, spinner.Points) {
		t.Errorf("after choosing: overlay %v, spinner %v", h.m.overlay, h.m.spin.Spinner.Frames)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"spinner":"Points"`) {
		t.Errorf("state %s", b)
	}
	h = newHarness(t, 80, 24, Options{StatePath: p}, mac())
	if !reflect.DeepEqual(h.m.spin.Spinner, spinner.Points) {
		t.Errorf("restart: spinner %v", h.m.spin.Spinner.Frames)
	}
	h.press("ctrl+p")
	h.typeText("loading anim")
	h.press("enter", "esc")
	if h.m.overlay != ovNone || h.m.views.Spinner != "Points" {
		t.Errorf("esc: overlay %v, set %q", h.m.overlay, h.m.views.Spinner)
	}
}

// frame 4.1.b-5: the picker clears only its own box; the screen stays drawn around it, every line W cells.
func TestSpinnerPickerOverScreen(t *testing.T) {
	h := newHarness(t, 80, 24, Options{}, mac())
	h.openChat("t1")
	under := h.lines()
	h.press("ctrl+p")
	h.typeText("loading anim")
	h.press("enter")
	over := h.lines()
	top := -1
	for i, l := range over {
		if strings.Contains(l, "Loading animation") {
			top = i
		}
	}
	if top < 0 {
		t.Fatal("no picker")
	}
	x := strings.Index(over[top], "╭")
	x = lipgloss.Width(over[top][:x])
	for i := range 22 {
		o, u := []rune(over[i]), []rune(under[i])
		if lipgloss.Width(over[i]) != 80 {
			t.Errorf("line %d is %d cells", i, lipgloss.Width(over[i]))
		}
		if i < top || i > top+6 { // outside the box's rows the screen is unchanged
			if over[i] != under[i] {
				t.Errorf("line %d changed:\n%q\n%q", i, under[i], over[i])
			}
			continue
		}
		if string(o[:x]) != string(u[:x]) || string(o[x+52:]) != string(u[x+52:]) { // beside the box too
			t.Errorf("line %d beside the box changed:\n%q\n%q", i, under[i], over[i])
		}
	}
	old := lipgloss.ColorProfile() // in colour, the cut styles leave every line 80 cells and no escape text on screen
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	for i, l := range strings.Split(h.view(), "\n") {
		if w := lipgloss.Width(l); w != 80 || strings.Contains(stripANSI(l), "[0m") || strings.Contains(stripANSI(l), "[38;5") {
			t.Errorf("colour line %d: %d cells %q", i, w, stripANSI(l))
		}
	}
}

// §7.25: the one shared tick re-arms at the chosen set's rate: Line 100 ms with nothing saved, Points 143 ms, Pulse 125 ms.
func TestTickRateFollowsSet(t *testing.T) {
	f := mac()
	f.gate = make(chan struct{}) // projects stay loading, so the tick keeps running
	defer close(f.gate)
	h := newHarness(t, 80, 24, Options{}, f)
	for _, c := range []struct {
		pick []string
		want time.Duration
	}{{nil, 100 * time.Millisecond}, {[]string{"j"}, time.Second / 7}, {[]string{"j", "j"}, time.Second / 8}} {
		if c.pick != nil {
			h.press("ctrl+p")
			h.typeText("loading anim")
			h.press("enter")
			h.press(c.pick...)
			h.press("enter")
		}
		h.spin()
		if h.spinEvery != c.want {
			t.Errorf("after %v: tick every %v, want %v", c.pick, h.spinEvery, c.want)
		}
	}
}

// 4.2.a, §7.25 Idle: motion on by default, and with no running chat and no loading line no tick is scheduled.
func TestNoTickWhenIdle(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, tenRunning(true))
	h.openChat("t1")
	if !h.m.views.Motion || h.m.loadingAny() {
		t.Fatalf("motion %v, loading %v", h.m.views.Motion, h.m.loadingAny())
	}
	n := h.spins
	h.spin()
	h.tick(tkSide)
	h.tick(tkChat)
	if h.spins != n || h.m.spinning {
		t.Errorf("idle: %d spinner ticks scheduled, spinning %v", h.spins-n, h.m.spinning)
	}
}
