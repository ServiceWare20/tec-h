package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// mac7 is the Mac with seven projects, as plan S2 2.b asks.
func mac7() *fakeBE {
	f := mac()
	f.projects = append(f.projects,
		data.Project{ID: "p4", Title: "GitDocs", Path: "/Users/x/.t3/projects/gitdocs", ThreadCount: 1, LastActive: t0.Add(-16 * 24 * time.Hour)},
		data.Project{ID: "p5", Title: "MX-Learning-Workshop", Path: "/Users/x/Work/MX-Learning-Workshop", ThreadCount: 1, LastActive: t0},
		data.Project{ID: "p6", Title: "Fitness-Notebook", Path: "/Users/x/Clients/Fitness-Notebook"},
	)
	return f
}

// fed4 is devbox with four projects, its own models and one chat.
func fed4() *fakeBE {
	home := "/home/x"
	return &fakeBE{
		mc: data.Machine{Label: "devbox", Remote: true, Reachable: true},
		projects: []data.Project{
			{ID: "f0", Title: "No project", Path: home + "/.t3/scratch", ThreadCount: 19, LastActive: t0},
			{ID: "f1", Title: "GAMMA", Path: home + "/Dev/Work/GAMMA", ThreadCount: 3, LastActive: t0},
			{ID: "f2", Title: "Gull", Path: home + "/Dev/Work/Gull", ThreadCount: 3, LastActive: t0},
			{ID: "f3", Title: "gitdocs", Path: home + "/.t3/projects/gitdocs", ThreadCount: 2},
		},
		threads: map[string][]data.Thread{
			home + "/.t3/scratch": {{ID: "ft1", Title: "Jitter sorter", Status: "completed", Provider: "claudeAgent", Model: "claude-opus-5-5", UpdatedAt: t0}},
		},
		models: []data.ModelChoice{{Provider: "codex", Model: "gpt-6.2-sol"}, {Provider: "claudeAgent", Model: "claude-opus-5-5"}},
		def:    data.ModelChoice{Provider: "codex", Model: "gpt-6.2-sol"},
		show:   mac().show,
	}
}

// toDevboxProject moves the Projects cursor to devbox's first project (the first row after the Mac's block) and loads it.
func (h *harness) toDevboxProject() {
	h.press("2", "g")
	for i, it := range h.m.proj.Items() {
		if label(it.(projItem).be) == "devbox" {
			break
		}
		if i == len(h.m.proj.Items())-1 {
			h.t.Fatal("no devbox project listed")
		}
		h.press("j")
	}
	h.press("enter")
}

func TestAllMachinesListsBothProjects(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}} {
		h := newHarness(t, sz[0], sz[1], Options{}, mac7(), fed4())
		h.mustHave("[2] Projects  11")
		items := h.m.proj.Items()
		if len(items) != 11 {
			t.Fatalf("%d project rows, want 11", len(items))
		}
		for i, it := range items {
			want := data.LocalLabel
			if i >= 7 {
				want = "devbox"
			}
			if got := label(it.(projItem).be); got != want {
				t.Errorf("row %d on %q, want %q", i, got, want)
			}
		}
		v := h.view()
		if n := strings.Count(v, "this Mac"); n < 8 { // the Machine row, 6 tagged rows at 80 x 24 (7 at 200 x 50), the status bar
			t.Errorf("this Mac shown %d times, want a tag on every Mac row:\n%s", n, v)
		}
		if n := strings.Count(v, "devbox"); sz[0] == 200 && n < 5 { // 4 tagged rows and the Machine panel row
			t.Errorf("devbox shown %d times, want a tag on each of its 4 rows:\n%s", n, v)
		}
		if sz[0] == 200 {
			h.mustHave("devbox    19  now")
		}
		if h.m.loadedProj == nil || h.m.loadedProj.ID != "p0" || label(h.m.loadedBE) != data.LocalLabel {
			t.Errorf("loaded %v on %q, want the Mac's first project", h.m.loadedProj, label(h.m.loadedBE))
		}
	}
}

func TestAllMachinesOneUnreachable(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}} {
		fed := fed4()
		fed.projErr = errors.New("ssh: connect to host devbox port 22: Operation timed out")
		fed.onProjects = func() {
			fed.mc.Reachable, fed.mc.Note = false, "ssh: connect to host devbox port 22: Operation timed out"
		}
		h := newHarness(t, sz[0], sz[1], Options{}, mac7(), fed)
		h.mustHave("[2] Projects  7")
		h.mustHave("devbox is unreachable.")
		h.mustHave("Press r to try again.")
		h.mustHave("T3 CLI Availability") // the Mac keeps working
	}
}

func TestAllMachinesUsesProjectMachine(t *testing.T) {
	mc, fed := mac7(), fed4()
	h := newHarness(t, 200, 50, Options{}, mc, fed)
	calls := func(f *fakeBE) int {
		return f.count("show") + f.count("start") + f.count("threads") + f.count("catalog")
	}
	before := calls(mc)
	h.toDevboxProject()
	h.mustHave("Jitter sorter")
	h.press("enter") // open devbox's chat
	if fed.count("show") == 0 || label(h.m.chat.be) != "devbox" {
		t.Fatalf("the chat was not read from devbox")
	}
	h.press("esc", "n")
	h.sendText("hi")
	if len(fed.started) != 1 || len(mc.started) != 0 {
		t.Errorf("starts: devbox %v, Mac %v", fed.started, mc.started)
	}
	h.press("esc", "M")
	h.mustHave("gpt-6.2-sol")
	if n := calls(mc); n != before {
		t.Errorf("the Mac got %d calls for devbox's project", n-before)
	}
}

func TestNewChatModelFollowsMachine(t *testing.T) {
	mc, fed := mac7(), fed4()
	h := newHarness(t, 200, 50, Options{}, mc, fed)
	h.press("M", "j", "enter") // the Mac's second model
	h.mustHave("new: claudeMax · sonnet-5-5")
	h.toDevboxProject()
	h.press("n")
	h.mustHave("new: codex · gpt-6.2-sol")
	h.sendText("hi")
	if len(fed.started) != 1 || !strings.HasSuffix(fed.started[0], "|codex/gpt-6.2-sol") {
		t.Errorf("devbox started %v, want its default model", fed.started)
	}
	h.press("esc", "2", "g", "enter") // back on a Mac project: the Mac's pick is kept
	h.mustHave("new: claudeMax · sonnet-5-5")

	// S2-MP: the level and Fast picked on the Mac do not carry to devbox
	mc, fed = catMac(), fed4()
	fed.cat = fedCat(true)
	h = newHarness(t, 200, 50, Options{}, mc, fed)
	h.press("M", "tab", "j", "F", "enter") // Opus 5.5, High, Fast
	h.mustHave("new: claudeAgent · opus-5-5 · high · fast")
	h.toDevboxProject()
	h.press("n")
	h.mustHave("new: codex · gpt-6.2-sol · low")
	h.sendText("hi")
	if len(fed.started) != 1 || !strings.HasSuffix(fed.started[0], "|codex/gpt-6.2-sol|reasoningEffort=low") {
		t.Errorf("devbox started %v, want its default model and level only", fed.started)
	}
}

func TestAllMachinesBusyMachineGetsNoSecondCall(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	mc, fed := mac7(), fed4()
	fed.gate = gate
	h := newHarness(t, 200, 50, Options{}, mc, fed)
	if n := len(fed.calls); n != 1 {
		t.Fatalf("devbox calls at start: %d", n)
	}
	h.press("enter") // a Mac chat: tkChat has work on the Mac
	macBefore := len(mc.calls)
	h.tick(tkSide)
	h.tick(tkChat)
	h.press("esc", "r")
	if n := len(fed.calls); n != 1 {
		t.Errorf("devbox got %d calls while its first one ran: %v", n, fed.calls)
	}
	if len(mc.calls) == macBefore {
		t.Error("the Mac got no calls: the test does not exercise the other machine")
	}
}

func TestStartProbeIsDevboxsLoad(t *testing.T) {
	fed := fed4()
	h := newHarness(t, 200, 50, Options{}, mac7(), fed)
	if n := fed.count("projects"); n != 1 {
		t.Errorf("devbox projects calls at start: %d, want 1", n)
	}
	h.mustHave("[2] Projects  11")
}

func TestFirstProjectIsMacWhenDevboxAnswersFirst(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	mc, fed := mac7(), fed4()
	mc.gate = gate
	h := newHarness(t, 200, 50, Options{}, mc, fed)
	if h.m.loadedProj != nil {
		t.Fatalf("loaded %s before the Mac answered", h.m.loadedProj.Title)
	}
	h.mustHave("[2] Projects  4")
	h.send(projectsMsg{label: data.LocalLabel, ps: mc.projects})
	if h.m.loadedProj == nil || h.m.loadedProj.ID != "p0" || label(h.m.loadedBE) != data.LocalLabel {
		t.Errorf("loaded %v, want the Mac's first project", h.m.loadedProj)
	}
	if it := h.m.proj.Items()[0].(projItem); it.p.ID != "p0" {
		t.Errorf("first row %s, want p0", it.p.ID)
	}
}

func TestMachineRows(t *testing.T) {
	fed := fed4()
	fed.mc.Note = "T3 link expired"
	h := newHarness(t, 200, 50, Options{}, mac7(), fed)
	if h.m.sm != 0 || h.m.machineRows() != 3 {
		t.Fatalf("start row %d of %d, want All (0 of 3)", h.m.sm, h.m.machineRows())
	}
	h.mustHave("All machines")
	h.press("1")
	h.mustNot("│  T3 link expired") // the note line under the rows: only for the row under the cursor
	h.press("down", "down", "down")
	if h.m.mcur != 2 {
		t.Errorf("cursor %d after 3 downs, want 2 (the last machine)", h.m.mcur)
	}
	h.mustHave("│  T3 link expired")
	for i := 2; i >= 0; i-- {
		h.m.mcur = i
		h.press("enter")
		if h.m.sm != i {
			t.Errorf("enter on row %d selected %d", i, h.m.sm)
		}
		h.press("1")
	}
	for _, want := range []int{1, 2, 0} {
		h.press("m")
		if h.m.sm != want {
			t.Errorf("m: row %d, want %d", h.m.sm, want)
		}
	}
	one := newHarness(t, 80, 24, Options{}, mac())
	if one.m.machineRows() != 1 || one.has("All machines") {
		t.Error("one machine shows an All row")
	}
}

func TestStatusBarAllMachinesBeforeAnyProject(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	mc, fed := mac7(), fed4()
	mc.gate, fed.gate = gate, gate
	h := newHarness(t, 80, 24, Options{}, mc, fed)
	if l := h.lines()[22]; !strings.HasPrefix(l, " All machines ") || strings.Contains(l, "new:") {
		t.Errorf("status bar %q", l)
	}
}
