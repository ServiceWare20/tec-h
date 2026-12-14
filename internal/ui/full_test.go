package ui

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/muesli/termenv"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// longQ is the frame 2.1.b-4 fixture: a 12-line question at 80 columns and six options with 3-line descriptions.
func longQ() data.Request {
	q := strings.TrimSpace(strings.Repeat("The dock should keep its icons in one row on the iPhone, so the owner can reach every app with one thumb while the case is on. ", 7))
	var opts []data.Option
	for i := 1; i <= 6; i++ {
		opts = append(opts, data.Option{Label: fmt.Sprintf("Option %d keeps the dock as it is today and moves the rest", i),
			Desc: strings.TrimSpace(strings.Repeat(fmt.Sprintf("Description %d explains what changes for the owner and what stays the same. ", i), 3))})
	}
	return data.Request{ID: "r6", Kind: "question", Questions: []data.Question{{ID: "q1", Header: "iPhone dock", Text: q, Options: opts}}}
}

// longFake is mac() with a long chat title, a long project path and an agent with a long goal.
func longFake() *fakeBE {
	f := mac()
	f.projects = append(f.projects, data.Project{ID: "p9", Title: "Fitness-Notebook", Path: "/Users/x/Work/GitHub_Repo/clients/finance/Fitness-Notebook-monorepo", ThreadCount: 0})
	ts := f.threads["/Users/x/.t3/scratch"]
	ts[1].Title = "2.2 Saved answers: rule and matching, with ruling (Opus 5.5 implementer)"
	ts[1].OpenPRs = 2
	f.tree = sampleTree()
	f.tree.Agents[6].Goal = "Build S3 of the plan: the speaker labels, the boundaries between runs, the agent and run markers and the older pages, with every test the plan names, then report back to the manager with the checks pasted."
	return f
}

// stripText is the view with frame glyphs and white space gone, so text wrapped at a space or after a "/" reads as one run.
func stripText(h *harness) string {
	return nonSpace(strings.NewReplacer("│", " ", "├", " ", "┤", " ", "─", " ").Replace(h.view()))
}

func TestViewFullChats(t *testing.T) {
	h := newHarness(t, 80, 24, Options{}, longFake())
	h.press("j", "E")
	v := stripText(h)
	for _, want := range []string{"2.2 Saved answers: rule and matching, with ruling (Opus 5.5 implementer)", "✓ done", "claudeAgent · opus-5-5", "2 open PRs", "active 6m ago", "this Mac", "E close"} {
		if !strings.Contains(v, nonSpace(want)) {
			t.Errorf("strip lacks %q:\n%s", want, h.view())
		}
	}
	assertGrid(t, "chats", h.view(), 80, 24, 0, 31, 32, 79)
	golden(t, "full-chats-80", h.view())
}

// QA S2 r1 #1: a 104-character title at 80 × 24 needs more rows than Chats has, so Chats takes them from Projects,
// which keeps a frame and 1 row (7.22); nothing is cut.
func TestViewFullChatsBorrowsFromProjects(t *testing.T) {
	f := longFake()
	for i := 0; i < 6; i++ {
		f.projects = append(f.projects, data.Project{ID: fmt.Sprintf("px%d", i), Title: fmt.Sprintf("Extra %d", i), Path: fmt.Sprintf("/Users/x/extra%d", i)})
	}
	title := "I want you to continue with the tasks, solving the urgent tasks that the last reviews found. [Image #13]"
	if len(title) != 104 {
		t.Fatalf("title is %d characters", len(title))
	}
	f.threads["/Users/x/.t3/scratch"][1].Title = title
	h := newHarness(t, 80, 24, Options{}, f)
	h.press("j", "E")
	v := stripText(h)
	for _, want := range []string{title, "✓ done", "claudeAgent · opus-5-5", "2 open PRs", "active 6m ago", "this Mac"} {
		if !strings.Contains(v, nonSpace(want)) {
			t.Errorf("strip lacks %q:\n%s", want, h.view())
		}
	}
	if strings.Contains(h.view(), "more lines") {
		t.Errorf("the strip is cut:\n%s", h.view())
	}
	assertGrid(t, "chats-borrow", h.view(), 80, 24, 0, 31, 32, 79)
	golden(t, "full-chats-borrow-80", h.view())
}

func TestViewFullProjects(t *testing.T) {
	h := newHarness(t, 80, 24, Options{}, longFake())
	h.press("2", "G", "E")
	v := stripText(h)
	for _, want := range []string{"Fitness-Notebook", "~/Work/GitHub_Repo/clients/finance/Fitness-Notebook-monorepo", "this Mac 0 chats no activity yet"} {
		if !strings.Contains(v, nonSpace(want)) {
			t.Errorf("strip lacks %q:\n%s", want, h.view())
		}
	}
	assertGrid(t, "projects", h.view(), 80, 24, 0, 31, 32, 79)
	golden(t, "full-projects-80", h.view())
}

func TestViewFullAgents(t *testing.T) {
	f := longFake()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "a")
	for i := 0; i < 12; i++ {
		if a, ok := h.m.selectedAgent(); ok && a.BoardID == "S3" {
			break
		}
		h.press("j")
	}
	h.press("E")
	v := stripText(h)
	for _, want := range []string{"S3 engineer " + f.tree.Agents[6].Goal, "● running", "claudeAgent · sonnet-5-5", "work 43m", "chat S3 TUI"} {
		if !strings.Contains(v, nonSpace(want)) {
			t.Errorf("strip lacks %q:\n%s", want, h.view())
		}
	}
	assertGrid(t, "agents", h.view(), 200, 50, 0, 63, 64, 199)
	golden(t, "full-agents-200", h.view())
}

// Frame 2.1.b-8b: a goal longer than the strip's room ends with how many lines are left and where they are.
func TestViewFullAgentOverflow(t *testing.T) {
	f := longFake()
	f.tree.Agents[0].Goal = strings.TrimSpace(strings.Repeat("Read the whole brief, then every file it names, and write down what the owner asked for. ", 16))
	h := newHarness(t, 80, 24, Options{}, f)
	h.press("enter", "esc", "a", "E")
	if !regexp.MustCompile(`\d+ more lines: enter opens the chat`).MatchString(h.view()) {
		t.Errorf("no overflow line:\n%s", h.view())
	}
	assertGrid(t, "overflow", h.view(), 80, 24, 0, 79)
}

// Code check S2 r8 #2: a goal has no length bound in the UI, so drawing the selected agent and its strip is linear:
// a 64 KB goal takes under 5 ms a frame (the S4 loading line redraws every 100 ms).
func TestAgentLongGoalFrameTime(t *testing.T) {
	f := longFake()
	f.tree.Agents[0].Goal = strings.TrimSpace(strings.Repeat("Read the brief and every file it names, then write down what the owner asked for. ", 800))[:64<<10]
	h := newHarness(t, 80, 24, Options{}, f)
	h.press("enter", "esc", "a")
	for _, full := range []bool{false, true} {
		if full {
			h.press("E")
		}
		h.view()
		const n = 20
		start := time.Now()
		for i := 0; i < n; i++ {
			h.view()
		}
		per := time.Since(start) / n
		t.Logf("strip %v: %v a frame", full, per)
		if per > 5*time.Millisecond*raceSlow {
			t.Errorf("strip %v: %v a frame with a 64 KB goal", full, per)
		}
	}
}

// X.F 2.1: wrapLimit styles only the first limit lines and counts the rest the same way wrapSegs wraps them.
func TestWrapLimit(t *testing.T) {
	segs := []seg{{t: "agent-7 engineer", st: sFgB}, {t: "  " + strings.Repeat("Read /Users/x/a/very/long/path/name/here then 日本語 ❤️ write. ", 40), st: sFg}}
	all := wrapSegs(segs, 30, 2)
	for _, limit := range []int{0, 1, 3, len(all), len(all) + 5} {
		ls, total := wrapLimit(segs, 30, 2, limit)
		if total != len(all) || fmt.Sprint(ls) != fmt.Sprint(all[:min(limit, len(all))]) {
			t.Errorf("limit %d: %d lines, total %d; want %d of %d", limit, len(ls), total, min(limit, len(all)), len(all))
		}
	}
}

// code-check-R2X-FHK-r1 should-fix: the strip's "N more lines" counts every hidden line of a long goal.
func TestFullStripMoreCount(t *testing.T) {
	f := longFake()
	f.tree.Agents[0].Goal = strings.Repeat("Read the brief and every file it names. ", 200)
	h := newHarness(t, 80, 24, Options{}, f)
	h.press("enter", "esc", "a", "E")
	all := h.m.delegate(true).rowFullText(h.m.agents.SelectedItem(), 40)
	ls := h.m.fullStrip(40, 5, "")
	want := fmt.Sprintf("%d more lines", len(all)-4)
	if len(all) < 20 || len(ls) != 5 || !strings.Contains(ls[4], want) {
		t.Errorf("strip of %d lines: last %q, want %q", len(all), ls[len(ls)-1], want)
	}
}

func TestViewFullHeader(t *testing.T) {
	f := longFake()
	long := f.threads["/Users/x/.t3/scratch"][1].Title
	base := f.show
	f.show = func(id string, n int) (data.ThreadState, error) {
		st, err := base(id, n)
		st.Thread.Title = long
		return st, err
	}
	h := newHarness(t, 80, 24, Options{}, f)
	h.press("enter", "esc", "E")
	var right []string
	for _, l := range h.lines() {
		right = append(right, string([]rune(l)[32:]))
	}
	v := nonSpace(strings.ReplaceAll(strings.Join(right, " "), "│", " "))
	for _, want := range []string{long, "No project ~/.t3/scratch this Mac"} {
		if !strings.Contains(v, nonSpace(want)) {
			t.Errorf("strip lacks %q:\n%s", want, h.view())
		}
	}
	assertGrid(t, "header", h.view(), 80, 24, 0, 79)
	golden(t, "full-header-80", h.view())
}

func TestViewFullMachine(t *testing.T) {
	fed := &fakeBE{mc: data.Machine{Label: "devbox", Remote: true, Reachable: false, Note: "ssh: connect to host devbox port 22: Operation timed out after waiting for the host to answer the key exchange"}}
	h := newHarness(t, 80, 24, Options{}, mac(), fed)
	h.press("1", "j", "j", "E")
	v := stripText(h)
	for _, want := range []string{"devbox ✕ unreachable", fed.mc.Note, "Check it is on, then press r."} {
		if !strings.Contains(v, nonSpace(want)) {
			t.Errorf("strip lacks %q:\n%s", want, h.view())
		}
	}
	assertGrid(t, "machine", h.view(), 80, 24, 0, 31, 32, 79)
}

// E with no row selected says so and opens nothing.
func TestViewFullNothingSelected(t *testing.T) {
	f := mac()
	h := newHarness(t, 80, 24, Options{}, f)
	h.press("2", "j", "j", "enter", "3") // GAMMA ~/GAMMA has no chats
	h.press("E")
	h.mustHave("Nothing to show in full: no row is selected.")
	if h.m.full {
		t.Error("the strip opened")
	}
	if h.m.statusStyle().GetForeground() != sFg.GetForeground() { // QA S2 r1 #4: 7.22 "Nothing selected" is fg
		t.Error("the message is not fg")
	}
}

func TestViewFullClosesOnMove(t *testing.T) {
	for _, k := range []string{"k", "tab", "2"} {
		h := newHarness(t, 80, 24, Options{}, longFake())
		h.press("j", "E")
		h.mustHave("E close")
		h.press(k)
		if h.m.full || h.has("E close") {
			t.Errorf("%s left the strip open", k)
		}
	}
}

// A second E closes the strip; it is a press, not a view, so state.json never holds it.
func TestViewFullToggle(t *testing.T) {
	p := t.TempDir() + "/state.json"
	h := newHarness(t, 80, 24, Options{StatePath: p}, longFake())
	h.press("j", "E")
	if !h.m.full {
		t.Fatal("E did not open the strip")
	}
	h.press("E")
	if h.m.full {
		t.Error("a second E did not close it")
	}
	h.press("E", "L") // a view toggle saves state.json while the strip is open
	if b, _ := os.ReadFile(p); strings.Contains(string(b), "full") {
		t.Errorf("state.json holds the strip: %s", b)
	}
}

// E does nothing outside the five main panels: git-stats' views (not in this build) and every overlay keep their own detail.
func TestViewFullNotInGitViews(t *testing.T) {
	var a Action
	for _, x := range actions {
		if x.ID == "view.full" {
			a = x
		}
	}
	var got []string
	for _, s := range a.Scopes {
		got = append(got, s.String())
	}
	if strings.Join(got, ",") != "browse/machine,browse/projects,browse/chats,browse/agents,browse/transcript" {
		t.Errorf("view.full scopes %v", got)
	}
	for _, ov := range []string{"ctrl+u", "?", "M"} {
		h := newHarness(t, 80, 24, Options{}, longFake())
		h.press(ov, "E")
		if h.m.full {
			t.Errorf("E opened the strip over %s", ov)
		}
	}
}

func TestPaletteSelectedFull(t *testing.T) {
	h := newHarness(t, 80, 24, Options{}, mac())
	h.press("ctrl+p")
	v := stripText(h)
	if !strings.Contains(v, nonSpace("Next panel focus.next tab browsing, box Move")) {
		t.Errorf("palette lacks the selected entry in full:\n%s", h.view())
	}
	assertGrid(t, "palette", h.view(), 80, 24)
}

func TestPickerSelectedFull(t *testing.T) {
	h := newHarness(t, 80, 24, Options{}, catMac())
	h.press("M")
	cur, ok := h.m.pickCur()
	if !ok {
		t.Fatal("no cursor model")
	}
	v := stripText(h)
	prov := ""
	for _, p := range h.m.pickCat().Providers {
		if p.ID == cur.c.Provider {
			prov = p.Name
		}
	}
	if prov == "" || !strings.Contains(v, nonSpace(cur.m.Name+" "+prov+" · "+cur.c.Provider+" "+cur.c.Model)) {
		t.Errorf("picker lacks %s / %s / %s in full:\n%s", cur.m.Name, cur.c.Provider, cur.c.Model, h.view())
	}
	assertGrid(t, "picker", h.view(), 80, 24)
}

// runStyle is the SGR parameters of the first styled run of a frame that starts with text.
var sgrRun = regexp.MustCompile("\x1b\\[([0-9;]*)m([^\x1b]*)")

func runStyle(view, text string) string {
	for _, m := range sgrRun.FindAllStringSubmatch(view, -1) {
		if strings.HasPrefix(m[2], text) {
			return m[1]
		}
	}
	return "missing"
}

// Plan 2.2.f, DESIGN 2.1.c: a name is fg bold, a detail muted, a state its status colour.
func TestHighlightRule(t *testing.T) {
	withProfile(t, termenv.TrueColor, true)
	fg, mu := "38;2;245;245;245", "38;2;161;161;161"
	bold := func(s string) bool { return strings.Contains(";"+s+";", ";1;") }
	check := func(name, view, text, want string, b bool) {
		t.Helper()
		st := runStyle(view, text)
		if !strings.Contains(st, want) || bold(st) != b {
			t.Errorf("%s: %q styled %q, want %s bold=%v", name, text, st, want, b)
		}
	}
	h := newHarness(t, 80, 24, Options{}, mac())
	v := h.view()
	check("projects", v, "GAMMA", fg, true)
	check("projects", v, "~/W/G/GAMMA", mu, false)
	check("chats", v, "Precomputes", fg, true)
	check("status", v, "~/.t3/scratch", mu, false)
	check("status", v, "claudeAgent", fg, true)
	check("status", v, " · opus-5-5", mu, false)

	a := newHarness(t, 200, 50, Options{}, func() *fakeBE { f := mac(); f.tree = sampleTree(); return f }())
	a.press("enter", "esc", "a")
	av := a.view()
	check("agents", av, "S1.R2", fg, true)
	check("agents", av, " designer", mu, false)
	check("agents", av, "Fetch Google", fg, true)

	c := newHarness(t, 100, 24, Options{}, mac())
	c.press("enter", "esc", "z")
	cv := c.lines()[len(c.lines())-2]
	check("collapsed status", cv, "No project", fg, true)
	check("collapsed status", cv, "T3 CLI Availability", fg, true)
	check("collapsed status", cv, "opus-5-5", mu, false)
	golden(t, "hl-frame-80", v)
	golden(t, "hl-agents-200", av)
}

func panelText(h *harness) string {
	var b strings.Builder
	for _, l := range h.lines() {
		b.WriteString(l + "\n")
	}
	return b.String()
}

// Plan 2.2.c: nothing in the answer panel is cut; every word shows while j scrolls.
func TestAnswerPanelFullText(t *testing.T) {
	req := longQ()
	f := askFake(map[string][]data.Request{"t2": {req}})
	h := newHarness(t, 80, 24, Options{}, f)
	h.openChat("t2")
	h.press("R")
	seen := map[string]bool{}
	for i := 0; i < 10; i++ {
		v := panelText(h)
		if strings.Contains(v, "…") {
			t.Errorf("frame %d has …:\n%s", i, v)
		}
		assertGrid(t, "answer", h.view(), 80, 24)
		for _, w := range strings.Fields(v) {
			seen[w] = true
		}
		switch i {
		case 2:
			golden(t, "answer-six-middle-80", h.view())
		case 9:
			golden(t, "answer-six-end-80", h.view())
		}
		h.press("j")
	}
	q := req.Questions[0]
	words := strings.Fields(q.Text)
	for _, o := range q.Options {
		words = append(words, strings.Fields(o.Label+" "+o.Desc)...)
	}
	for _, w := range words {
		if !seen[w] {
			t.Errorf("word %q never shown", w)
		}
	}
}

// The whole item under the cursor stays in view; k on the first option scrolls back to the question's first line.
func TestAnswerPanelScrollKeepsSelection(t *testing.T) {
	req := longQ()
	f := askFake(map[string][]data.Request{"t2": {req}})
	h := newHarness(t, 80, 24, Options{}, f)
	h.openChat("t2")
	h.press("R")
	q := req.Questions[0]
	for i := range q.Options {
		if h.m.ans.cur != i {
			t.Fatalf("cursor %d, want %d", h.m.ans.cur, i)
		}
		v := strings.Join(strings.Fields(strings.ReplaceAll(panelText(h), "│", " ")), " ")
		for _, part := range []string{q.Options[i].Label, q.Options[i].Desc} {
			if !strings.Contains(v, part) {
				t.Errorf("option %d: %q not wholly in view", i, part)
			}
		}
		h.press("j")
	}
	h.press("j") // past Other to Send answers
	h.mustHave("Send answers")
	h.mustHave("48/48") // last line shown/total, counting the header row
	for range len(q.Options) + 1 {
		h.press("k")
	}
	first := strings.Fields(q.Text)[0] + " " + strings.Fields(q.Text)[1]
	for i := 0; i < 20 && !h.has(first); i++ {
		h.press("k")
	}
	h.mustHave(first)
	if h.m.ans.cur != 0 {
		t.Errorf("k at the top moved the cursor to %d", h.m.ans.cur)
	}
	h.mustHave("iPhone dock") // the header row stays
}
