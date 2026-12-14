package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// nestBE: every chat X shows a few messages and, up to three levels down, one agent marker that opens chat X.1.
func nestBE() *fakeBE {
	f := mac()
	f.tree = sampleTree()
	f.show = func(id string, n int) (data.ThreadState, error) {
		th := thread("")
		th.ID, th.Title, th.Status = id, "chat "+id, "completed"
		var mks []data.Marker
		if strings.Count(id, ".") < 3 {
			mks = []data.Marker{agentMk(at(9, 1).Add(30*time.Second), id+".1", "level "+id, "running")}
		}
		return data.ThreadState{Thread: th, Messages: page(0, 6), Markers: mks}, nil
	}
	return f
}

// shown reports which of the transcript and the agent tree are drawn, from the frame itself.
func (h *harness) shown() (transcript, tree bool) {
	v := h.view()
	return strings.Contains(v, "[4]"), strings.Contains(v, "[a] Agents")
}

// TB.S3 rules 2 and 6: the key row names where esc lands, and each level comes back on the line it was left at.
func TestOpenPathBackLabelAndScroll(t *testing.T) {
	h := newHarness(t, 80, 24, Options{}, nestBE())
	h.press("enter", "esc", "a", "enter")
	h.mustHave("back to agents") // a1 covers the tree: esc lands on it
	h.press("(", "enter")
	h.mustHave("back to chat") // a1.1: esc lands on a1's transcript
	h.mustNot("back to agents")
	h.press("esc")
	h.mustHave("back to agents")

	h = newHarness(t, 80, 12, Options{}, nestBE())
	h.press("enter", "esc", "(", "enter", "(")
	y := h.m.vp.YOffset
	if y == 0 {
		t.Fatal("the marker in t1.1 is on the first line; the case needs a scrolled level")
	}
	h.press("enter", "esc")
	if h.m.chat.id != "t1.1" || h.m.vp.YOffset != y {
		t.Errorf("back on %s at line %d, want t1.1 at line %d", h.m.chat.id, h.m.vp.YOffset, y)
	}
}

// qa-S3-r2 #1: a level left at one width comes back on the same content after the tree narrows the transcript.
func TestOpenPathScrollAfterWidthChange(t *testing.T) {
	msgs := page(0, 30)
	for i := range msgs {
		msgs[i].Text = strings.Repeat(msgs[i].Text+" words that wrap at a narrower width ", 6)
	}
	f := s3BE(msgs, []data.Marker{agentMk(at(9, 15).Add(30*time.Second), "c1", "designer S3.D", "running")})
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{}, f)
	row := func() int {
		for _, p := range h.m.marks {
			if p.mk.ThreadID == "c1" {
				return p.start - h.m.vp.YOffset
			}
		}
		t.Fatal("no c1 marker")
		return 0
	}
	h.press("enter", "esc", "(")
	for range 12 {
		h.press("k")
	}
	want := row()
	k, _ := firstBlock(h)
	if _, msg := h.m.starts[k]; !msg || want < 4 {
		t.Fatalf("the case needs messages above the marker in view: first block %q, marker row %d", k, want)
	}
	h.press("(", "enter", "a", "4", "esc") // the marker is selected again only to open it; the tree then narrows c1
	if h.m.chat.id != "t1" || !h.m.split() {
		t.Fatalf("back on %s, split %v", h.m.chat.id, h.m.split())
	}
	if got := row(); got != want {
		t.Errorf("marker on row %d, was left on row %d:\n%s", got, want, ansi.Strip(h.m.vp.View()))
	}
}

// firstBlock is the first message or marker that starts at or below the top line, and its row.
func firstBlock(h *harness) (string, int) {
	y, key, at := h.m.vp.YOffset, "", -1
	try := func(k string, s int) {
		if s >= y && (at < 0 || s < at) {
			key, at = k, s
		}
	}
	for k, s := range h.m.starts {
		try(k, s)
	}
	for _, p := range h.m.marks {
		try(p.key, p.start)
	}
	return key, at - y
}

// code-check-S3F-r1 #1: a level left from the tree (no marker selected) keeps its first block in view on its row
// after the width changes.
func TestOpenPathFallbackAfterWidthChange(t *testing.T) {
	msgs := page(0, 30)
	for i := range msgs {
		msgs[i].Text = strings.Repeat(msgs[i].Text+" words that wrap at a narrower width ", 6)
	}
	f := s3BE(msgs, nil)
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "a", "4")
	for range 12 {
		h.press("k")
	}
	key, want := firstBlock(h)
	if key == "" || h.m.mkSel != "" {
		t.Fatalf("the case needs a block in view and no marker selected: block %q, marker %q", key, h.m.mkSel)
	}
	h.press("tab", "enter") // a1 from the tree
	if h.m.chat.id != "a1" {
		t.Fatalf("opened %s, want a1", h.m.chat.id)
	}
	h.send(sizeMsg(120, 50))
	h.press("esc")
	if h.m.chat.id != "t1" {
		t.Fatalf("back on %s, want t1", h.m.chat.id)
	}
	if got := h.m.starts[key] - h.m.vp.YOffset; got != want {
		t.Errorf("%s on row %d, was left on row %d:\n%s", key, got, want, ansi.Strip(h.m.vp.View()))
	}
}

// TB.S3 rule: opened views form a stack; esc on a thread pops one level and the level below comes back as it was left;
// the focused panel is always drawn. Keys: m = marker.open ("(" then enter), T = agents.open from the tree, w80/w200 resize, the rest as pressed.
func TestOpenPathTable(t *testing.T) {
	type step struct {
		keys string // space separated
		id   string // chat open after the keys
		foc  panel
		tree bool // the agent tree is drawn
	}
	T, A, B := pTranscript, pAgents, pBox
	cases := []struct {
		name  string
		w, h  int
		steps []step
	}{
		{"wide, marker, pane closed, 3 deep", 200, 50, []step{
			{"m", "t1.1", T, false}, {"m", "t1.1.1", T, false}, {"m", "t1.1.1.1", T, false},
			{"esc", "t1.1.1", T, false}, {"esc", "t1.1", T, false}, {"esc", "t1", T, false}, {"esc", "t1", T, false}}},
		{"wide, marker, pane open, 3 deep", 200, 50, []step{
			{"a 4", "t1", T, true}, {"m", "t1.1", T, true}, {"m", "t1.1.1", T, true}, {"m", "t1.1.1.1", T, true},
			{"esc", "t1.1.1", T, true}, {"esc", "t1.1", T, true}, {"esc", "t1", T, true}}},
		{"wide, tree then markers", 200, 50, []step{
			{"a T", "a1", T, true}, {"m", "a1.1", T, true}, {"m", "a1.1.1", T, true},
			{"esc", "a1.1", T, true}, {"esc", "a1", T, true}, {"esc", "t1", T, true}}},
		{"wide, tree from inside a thread", 200, 50, []step{
			{"m", "t1.1", T, false}, {"a", "t1.1", A, true}, {"T", "a1", T, true}, {"m", "a1.1", T, true},
			{"esc", "a1", T, true}, {"esc", "t1.1", T, true}, {"esc", "t1", T, true}}},
		{"narrow, marker, pane closed, 3 deep", 80, 24, []step{
			{"m", "t1.1", T, false}, {"m", "t1.1.1", T, false}, {"m", "t1.1.1.1", T, false},
			{"esc", "t1.1.1", T, false}, {"esc", "t1.1", T, false}, {"esc", "t1", T, false}}},
		{"narrow, tree then markers (code-check-S3-r2 path 6)", 80, 24, []step{
			{"a", "t1", A, true}, {"T", "a1", T, false}, {"m", "a1.1", T, false}, {"m", "a1.1.1", T, false},
			{"esc", "a1.1", T, false}, {"esc", "a1", T, false}, {"esc", "t1", A, true}}},
		{"narrow, marker then tree", 80, 24, []step{
			{"m", "t1.1", T, false}, {"a", "t1.1", A, true}, {"T", "a1", T, false}, {"m", "a1.1", T, false},
			{"esc", "a1", T, false}, {"esc", "t1.1", A, true}, {"a", "t1.1", T, false}, {"esc", "t1", T, false}}},
		{"narrow, a from a covered nested thread returns to the tree", 80, 24, []step{
			{"a T m m", "a1.1.1", T, false}, {"a", "t1", A, true}, {"T", "a1", T, false}, {"esc", "t1", A, true}}},
		{"narrow, chats list replaces the stack", 80, 24, []step{
			{"a T m", "a1.1", T, false}, {"3 j enter", "t2", B, true}, {"esc", "t2", A, true}, {"esc", "t2", A, true}}},
		{"resize: a thread on screen keeps its place over the tree", 200, 50, []step{
			{"a T", "a1", T, true}, {"m", "a1.1", T, true}, {"w80", "a1.1", T, false}, {"esc", "a1", A, true}, {"a", "a1", T, false}, {"esc", "t1", T, false}}},
		{"resize: focus on a tree the narrow thread covers moves to the thread", 80, 24, []step{
			{"a T", "a1", T, false}, {"w200", "a1", T, true}, {"tab", "a1", A, true}, {"w80", "a1", T, false}, {"esc", "t1", A, true}}},
		{"wide, chats list replaces the stack", 200, 50, []step{
			{"m m", "t1.1.1", T, false}, {"3 j enter", "t2", B, false}, {"esc", "t2", T, false}, {"esc", "t2", T, false}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, c.w, c.h, Options{}, nestBE())
			h.press("enter", "esc")
			var trail []string
			for _, s := range c.steps {
				for _, k := range strings.Fields(s.keys) {
					switch k {
					case "m":
						h.press("(", "enter")
					case "T":
						h.press("enter")
					case "w80":
						h.send(sizeMsg(80, 24))
					case "w200":
						h.send(sizeMsg(200, 50))
					default:
						h.press(k)
					}
				}
				trail = append(trail, s.keys)
				tr, tree := h.shown()
				got := fmt.Sprintf("chat %s focus %v tree %v", h.m.chat.id, h.m.focus, tree)
				want := fmt.Sprintf("chat %s focus %v tree %v", s.id, s.foc, s.tree)
				if got != want {
					t.Fatalf("after %q: %s, want %s\n%s", strings.Join(trail, " | "), got, want, h.view())
				}
				if s.foc == T && !tr {
					t.Fatalf("after %q: focus on the transcript, which is not drawn\n%s", strings.Join(trail, " | "), h.view())
				}
			}
		})
	}
}
