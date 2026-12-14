package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

var t0 = time.Date(2026, 12, 9, 17, 53, 45, 0, time.Local)

// The fixtures are a Mac (/Users/x), so this machine is "this Mac" on every OS; guard_test sets Linux where it tests it.
func init() { localGOOS = "darwin" }

// fakeBE is a Backend and AgentReader that never leaves the process. It counts calls and overlap.
type fakeBE struct {
	mu         sync.Mutex
	mc         data.Machine
	projects   []data.Project
	threads    map[string][]data.Thread
	show       func(id string, n int) (data.ThreadState, error)
	send       func(id, text string) (data.SendResult, error)
	startGate  chan struct{}      // when set, Start waits for it to close
	models     []data.ModelChoice // the catalog's favorites and default when cat is nil
	def        data.ModelChoice
	cat        *data.Catalog
	catErr     error
	catGate    chan struct{} // when set, Catalog waits for it to close
	starErr    error
	tree       data.AgentTree
	treeErr    error
	noAgents   bool
	projErr    error
	gate       chan struct{} // when set, Projects waits for it to close
	onProjects func()        // runs under the lock when Projects is called, like a real backend marking itself
	listGate   chan struct{} // when set, Threads waits for it to close, then returns the list read when it was called

	reqs       map[string][]data.Request // pending requests by thread id
	answerErr  error
	answerGate chan struct{} // when set, Answer waits for it to close
	needSignIn bool          // Answer gives ErrSignIn until a sign-in succeeds
	signedIn   bool
	signRes    data.SignInResult
	signErr    error
	autoErr    error         // SignInAuto's own error; signErr is for the typed code and the browser
	signGate   chan struct{} // when set, SignIn and SignInBrowser wait for it to close or their context to end
	signCodes  []string
	signStops  int // sign-ins ended by their context
	live       map[string]data.Live
	usage      []data.Usage
	usageErr   error
	older      func(before data.Message, n int) ([]data.Message, bool, error) // nil: nothing before
	olderGate  chan struct{}                                                  // when set, Older waits for it to close
	markers    func(from, to time.Time) ([]data.Marker, error)
	startNote  string
	startErr   error
	stopper    bool   // the backend is a data.RunStopper (the local own entry)
	gs         gsFake // git, stats and apps (gitstats_helpers_test.go)

	calls   []string
	nShow   int
	sends   []string
	started []string
	stars   []string
	answers []map[string]data.Answer
}

func (f *fakeBE) Requests(ctx context.Context, id string) ([]data.Request, error) {
	f.enter("requests")
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]data.Request(nil), f.reqs[id]...), nil
}

func (f *fakeBE) RequestsMany(ctx context.Context, ids []string) (map[string][]data.Request, error) {
	f.enter("requests.many")
	f.mu.Lock()
	defer f.mu.Unlock()
	rm := map[string][]data.Request{}
	for _, id := range ids {
		rm[id] = append([]data.Request{}, f.reqs[id]...)
	}
	return rm, nil
}

func (f *fakeBE) Answer(ctx context.Context, id, reqID string, a map[string]data.Answer) error {
	f.enter("answer")
	if f.answerGate != nil {
		select {
		case <-f.answerGate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, a)
	if f.needSignIn && !f.signedIn {
		return data.ErrSignIn
	}
	return f.answerErr
}

func (f *fakeBE) SignIn(ctx context.Context, code string) (data.SignInResult, error) {
	f.enter("signin")
	f.mu.Lock()
	f.signCodes = append(f.signCodes, code)
	f.mu.Unlock()
	return f.signWait(ctx)
}

func (f *fakeBE) SignInAuto(ctx context.Context) (data.SignInResult, error) {
	f.enter("signin.auto")
	if f.autoErr != nil {
		return data.SignInResult{}, f.autoErr
	}
	return f.signWait(ctx)
}

func (f *fakeBE) SignOut(ctx context.Context) (string, error) {
	f.enter("signout")
	return "tec-h is not signed in to T3", nil
}

func (f *fakeBE) signWait(ctx context.Context) (data.SignInResult, error) {
	if f.signGate != nil {
		select {
		case <-f.signGate:
		case <-ctx.Done():
			f.mu.Lock()
			f.signStops++
			f.mu.Unlock()
			return data.SignInResult{}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signedIn = f.signErr == nil
	return f.signRes, f.signErr
}

func (f *fakeBE) Live(ctx context.Context, id string) (data.Live, error) {
	f.enter("live")
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.live[id], nil
}

func (f *fakeBE) Usage(ctx context.Context) ([]data.Usage, error) {
	f.enter("usage")
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]data.Usage(nil), f.usage...), f.usageErr
}

// enter records a call; the harness runs one command at a time, so calls never overlap here.
func (f *fakeBE) enter(name string) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.mu.Unlock()
}

func (f *fakeBE) Machine() data.Machine { f.mu.Lock(); defer f.mu.Unlock(); return f.mc }
func (f *fakeBE) Projects(ctx context.Context) ([]data.Project, error) {
	f.enter("projects")
	if f.onProjects != nil {
		f.mu.Lock()
		f.onProjects()
		f.mu.Unlock()
	}
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.projects, f.projErr
}
func (f *fakeBE) Threads(ctx context.Context, p string) ([]data.Thread, error) {
	f.enter("threads")
	f.mu.Lock()
	ts, g := append([]data.Thread(nil), f.threads[p]...), f.listGate // the list as it was when the call started
	f.mu.Unlock()
	if g != nil {
		select {
		case <-g:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return ts, nil
}
func (f *fakeBE) Show(ctx context.Context, id string) (data.ThreadState, error) {
	f.enter("show")
	f.mu.Lock()
	f.nShow++
	n := f.nShow
	f.mu.Unlock()
	if f.show == nil {
		return data.ThreadState{}, errors.New("no show")
	}
	return f.show(id, n)
}
func (f *fakeBE) Send(ctx context.Context, id, text string) (data.SendResult, error) {
	f.enter("send")
	f.mu.Lock()
	f.sends = append(f.sends, text)
	f.mu.Unlock()
	if f.send == nil {
		return data.SendResult{}, nil
	}
	return f.send(id, text)
}
func (f *fakeBE) Start(ctx context.Context, path, text string, m data.ModelChoice, opts []data.ModelOption) (data.StartResult, error) {
	f.enter("start")
	if f.startGate != nil {
		select {
		case <-f.startGate:
		case <-ctx.Done():
			return data.StartResult{}, ctx.Err()
		}
	}
	if f.startErr != nil {
		return data.StartResult{}, f.startErr
	}
	s := path + "|" + text + "|" + m.Provider + "/" + m.Model
	for _, o := range opts {
		s += "|" + o.ID + "=" + o.Value
	}
	f.mu.Lock()
	f.started = append(f.started, s)
	f.mu.Unlock()
	return data.StartResult{ThreadID: "thread-new", Note: f.startNote}, nil
}

func (f *fakeBE) Older(ctx context.Context, id string, before data.Message, n int) ([]data.Message, bool, error) {
	f.enter("older")
	if f.olderGate != nil {
		select {
		case <-f.olderGate:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	if f.older == nil {
		return nil, false, nil
	}
	return f.older(before, n)
}

func (f *fakeBE) Markers(ctx context.Context, id string, from, to time.Time) ([]data.Marker, error) {
	f.enter("markers")
	if f.markers == nil {
		return nil, nil
	}
	return f.markers(from, to)
}
func (f *fakeBE) Catalog(ctx context.Context) (data.Catalog, error) {
	f.enter("catalog")
	if f.catGate != nil {
		select {
		case <-f.catGate:
		case <-ctx.Done():
			return data.Catalog{}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.catErr != nil {
		return data.Catalog{}, f.catErr
	}
	if f.cat != nil {
		c := *f.cat
		c.Favorites = append([]data.ModelChoice(nil), c.Favorites...)
		return c, nil
	}
	return data.Catalog{Favorites: f.models, Default: f.def, Options: true}, nil // a current t3 with favorites only
}

// StarModel records "provider/model on|off" and, when it succeeds, changes the fake catalog's favorites.
func (f *fakeBE) StarModel(ctx context.Context, c data.ModelChoice, on bool) error {
	f.enter("star")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stars = append(f.stars, fmt.Sprintf("%s/%s %v", c.Provider, c.Model, on))
	if f.starErr != nil {
		return f.starErr
	}
	if f.cat != nil {
		kept := f.cat.Favorites[:0:0]
		for _, x := range f.cat.Favorites {
			if x != c {
				kept = append(kept, x)
			}
		}
		if on {
			kept = append(kept, c)
		}
		f.cat.Favorites = kept
	}
	return nil
}

// lv is a reasoning column: level ids with T3's labels, def the default id ("" = none).
func lv(def string, ids ...string) []data.Level {
	names := map[string]string{"low": "Low", "medium": "Medium", "high": "High", "xhigh": "Extra High", "max": "Max", "ultra": "Ultra"}
	var out []data.Level
	for _, id := range ids {
		out = append(out, data.Level{ID: id, Label: names[id], Default: id == def})
	}
	return out
}

// macCat is a Mac-shaped catalog: rail Codex, Claude, Claude (Max), Antigravity (status error); favorites in file order
// that differs from the view's rail-then-model order.
func macCat() *data.Catalog {
	cl := lv("medium", "low", "medium", "high", "xhigh", "max")
	fast := &data.ModelOption{ID: "fastMode", Value: "true"}
	return &data.Catalog{
		Providers: []data.Provider{
			{ID: "codex", Name: "Codex", Driver: "codex", Status: "ready", Models: []data.CatModel{
				{Slug: "gpt-6.2-sol", Name: "GPT-6.2-Sol", ReasoningID: "reasoningEffort", Levels: lv("low", "low", "medium", "high", "xhigh", "max", "ultra"), Fast: &data.ModelOption{ID: "serviceTier", Value: "priority"}},
				{Slug: "gpt-6-astra", Name: "GPT-6-Astra", ReasoningID: "reasoningEffort", Levels: lv("medium", "low", "medium", "high"), Fast: &data.ModelOption{ID: "serviceTier", Value: "priority"}},
			}},
			{ID: "claudeAgent", Name: "Claude", Driver: "claudeAgent", Status: "ready", Models: []data.CatModel{
				{Slug: "claude-opus-5-5", Name: "Claude Opus 5.5", Default: true, ReasoningID: "effort", Levels: cl, Fast: fast, Ultra: true},
				{Slug: "claude-sonnet-5-5", Name: "Claude Sonnet 5.5", ReasoningID: "effort", Levels: cl, Ultra: true},
				{Slug: "claude-opus-5", Name: "Claude Opus 5", ReasoningID: "effort", Levels: cl, Fast: fast, Ultra: true},
				{Slug: "claude-haiku-4-5", Name: "Claude Haiku 4.5"},
			}},
			{ID: "claudeMax", Name: "Claude (Max)", Driver: "claudeAgent", Status: "ready", Models: []data.CatModel{
				{Slug: "claude-opus-5", Name: "Claude Opus 5", ReasoningID: "effort", Levels: cl, Fast: fast, Ultra: true},
			}},
			{ID: "antigravity", Name: "Antigravity", Driver: "antigravity", Status: "error", Models: []data.CatModel{
				{Slug: "gemini-3.8-flash", Name: "Gemini 3.8 Flash", ReasoningID: "thinking_level", Levels: lv("high", "low", "medium", "high")},
				{Slug: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6 (Thinking)", ReasoningID: "thinking_level", Levels: lv("", "low", "medium", "high")},
			}},
		},
		Favorites: []data.ModelChoice{
			{Provider: "claudeAgent", Model: "claude-opus-5-5"}, {Provider: "antigravity", Model: "gemini-3.8-flash"},
			{Provider: "codex", Model: "gpt-6.2-sol"}, {Provider: "claudeMax", Model: "claude-opus-5"}, {Provider: "claudeAgent", Model: "claude-sonnet-5-5"},
		},
		Default:   data.ModelChoice{Provider: "claudeAgent", Model: "claude-opus-5-5"},
		Options:   true,
		T3Version: "v0.1.11",
	}
}

// fedCat is a devbox-shaped catalog; t3 there has no --option unless opts.
func fedCat(opts bool) *data.Catalog {
	c := macCat()
	c.Providers = c.Providers[:2]
	c.Favorites = []data.ModelChoice{{Provider: "codex", Model: "gpt-6.2-sol"}, {Provider: "claudeAgent", Model: "claude-opus-5-5"}}
	c.Default = data.ModelChoice{Provider: "codex", Model: "gpt-6.2-sol"}
	c.Options, c.T3Version = opts, "v0.1.9"
	if opts {
		c.T3Version = "v0.1.11"
	}
	return c
}

type fakeAgentBE struct{ *fakeBE }

func (f fakeAgentBE) Agents(ctx context.Context, id string) (data.AgentTree, error) {
	f.enter("agents")
	if id != "t1" { // only the open chat has a tree; an agent's own subtree is empty
		return data.AgentTree{RootID: id}, nil
	}
	return f.tree, f.treeErr
}

// fakeMacBE is this Mac's backend: only it signs in through the browser (data.BrowserSignInner).
type fakeMacBE struct{ fakeAgentBE }

func (f fakeMacBE) SignInBrowser(ctx context.Context) (data.SignInResult, error) {
	f.enter("signin.browser")
	return f.signWait(ctx)
}

// fakeOwnBE is the local own entry: it alone stops a run (data.RunStopper).
type fakeOwnBE struct{ fakeMacBE }

func (f fakeOwnBE) StopRun(ctx context.Context, id string) error {
	f.enter("stop")
	return nil
}

func (f *fakeBE) backend() data.Backend {
	switch {
	case f.stopper:
		return fakeOwnBE{fakeMacBE{fakeAgentBE{f}}}
	case f.noAgents:
		return f
	case !f.mc.Remote:
		return fakeMacBE{fakeAgentBE{f}}
	}
	return fakeAgentBE{f}
}

func (f *fakeBE) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == name {
			n++
		}
	}
	return n
}

// harness runs a Model without a terminal: commands run at once, timers are recorded and never fire.
type harness struct {
	t         *testing.T
	m         Model
	ticks     []tickReq
	spins     int           // spinner ticks scheduled (they never fire by themselves; spin fires one)
	spinEvery time.Duration // the interval the last spinner tick was scheduled at
	now       time.Time
	late      []chan tea.Msg // results of commands run gave up waiting for; settle feeds them
	quit      bool           // tea.QuitMsg received
}

type tickReq struct {
	d    time.Duration
	kind int
}

func newHarness(t *testing.T, w, h int, o Options, bes ...*fakeBE) *harness {
	t.Helper()
	hn := &harness{t: t, now: t0}
	for _, b := range bes {
		o.Machines = append(o.Machines, b.backend())
	}
	if o.Home == "" {
		o.Home = "/Users/x"
	}
	if o.StatePath == "" {
		o.StatePath = t.TempDir() + "/state.json"
	}
	o.Now = func() time.Time { return hn.now }
	o.Tick = func(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
		switch tm := fn(hn.now).(type) {
		case tickMsg:
			hn.ticks = append(hn.ticks, tickReq{d, tm.kind})
		case spinner.TickMsg:
			hn.spins++
			hn.spinEvery = d
		}
		return nil
	}
	hn.m = New(o)
	hn.run(hn.m.Init())
	hn.send(tea.WindowSizeMsg{Width: w, Height: h})
	return hn
}

// run executes cmds (and the messages they return) until nothing is left; commands that block are dropped.
func (h *harness) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		h.feed(msg)
	case <-time.After(30 * time.Millisecond):
		h.late = append(h.late, done)
	}
}

// settle waits for the commands run gave up on (a gate was closed or a context ended since) and feeds their results.
func (h *harness) settle() {
	h.t.Helper()
	late := h.late
	h.late = nil
	for _, c := range late {
		select {
		case msg := <-c:
			h.feed(msg)
		case <-time.After(time.Second):
			h.t.Fatal("a command never finished")
		}
	}
}

func (h *harness) feed(msg tea.Msg) {
	switch v := msg.(type) {
	case nil:
		return
	case tea.QuitMsg:
		h.quit = true
		return
	case tea.BatchMsg:
		for _, c := range v {
			h.run(c)
		}
		return
	}
	nm, cmd := h.m.Update(msg)
	h.m = nm.(Model)
	h.m.View() // the runtime renders after every update; a textarea scrolls by what it drew last
	h.run(cmd)
}

func (h *harness) send(msg tea.Msg) { h.feed(msg) }

var keyNames = map[string]tea.KeyType{
	"enter": tea.KeyEnter, "esc": tea.KeyEsc, "tab": tea.KeyTab, "shift+tab": tea.KeyShiftTab, "up": tea.KeyUp, "down": tea.KeyDown,
	"left": tea.KeyLeft, "right": tea.KeyRight, "pgdown": tea.KeyPgDown, "pgup": tea.KeyPgUp, "home": tea.KeyHome, "end": tea.KeyEnd,
	"backspace": tea.KeyBackspace, "ctrl+c": tea.KeyCtrlC, "ctrl+p": tea.KeyCtrlP, "ctrl+j": tea.KeyCtrlJ, "ctrl+k": tea.KeyCtrlK,
	"ctrl+t": tea.KeyCtrlT, "ctrl+y": tea.KeyCtrlY, "ctrl+n": tea.KeyCtrlN, "ctrl+u": tea.KeyCtrlU,
}

func keyMsg(name string) tea.KeyMsg {
	if name == " " {
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")}
	}
	if rest, ok := strings.CutPrefix(name, "alt+"); ok && len([]rune(rest)) == 1 {
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(rest), Alt: true}
	}
	if name == "alt+enter" {
		return tea.KeyMsg{Type: tea.KeyEnter, Alt: true}
	}
	if t, ok := keyNames[name]; ok {
		return tea.KeyMsg{Type: t}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(name)}
}

// press sends keys one by one; a name longer than a rune is a key name.
func (h *harness) press(names ...string) {
	for _, n := range names {
		h.send(keyMsg(n))
	}
}

// typeText types text rune by rune.
func (h *harness) typeText(s string) {
	for _, r := range s {
		h.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

// tick fires the live timer of that kind (the chat poll's current generation).
func (h *harness) tick(kind int) { h.send(tickMsg{kind: kind, gen: h.m.chatGen}) }

// spin fires the scheduled spinner tick.
func (h *harness) spin() { h.send(spinner.TickMsg{ID: h.m.spin.ID(), Time: h.now}) }

func (h *harness) view() string { return h.m.View() }

func (h *harness) lines() []string { return strings.Split(h.view(), "\n") }

func (h *harness) has(s string) bool { return strings.Contains(h.view(), s) }

func (h *harness) mustHave(s string) {
	h.t.Helper()
	if !h.has(s) {
		h.t.Fatalf("view lacks %q:\n%s", s, h.view())
	}
}

func (h *harness) mustNot(s string) {
	h.t.Helper()
	if h.has(s) {
		h.t.Fatalf("view has %q:\n%s", s, h.view())
	}
}

func mac() *fakeBE {
	home := "/Users/x"
	return &fakeBE{
		mc: data.Machine{Label: data.LocalLabel, Reachable: true},
		projects: []data.Project{
			{ID: "p0", Title: "No project", Path: home + "/.t3/scratch", ThreadCount: 27, LastActive: t0},
			{ID: "p1", Title: "GAMMA", Path: home + "/Work/GitHub_Repo/GAMMA", ThreadCount: 7, LastActive: t0},
			{ID: "p2", Title: "GAMMA", Path: home + "/GAMMA", ThreadCount: 1, LastActive: t0.Add(-19 * time.Hour)},
			{ID: "p3", Title: "Gull", Path: home + "/Work/GitHub_Repo/Gull", ThreadCount: 17, LastActive: t0.Add(-time.Hour)},
		},
		threads: map[string][]data.Thread{
			home + "/.t3/scratch": {
				{ID: "t1", Title: "T3 CLI Availability", Status: "running", Provider: "claudeAgent", Model: "claude-opus-5-5", UpdatedAt: t0, Link: "https://example.com/t1"},
				{ID: "t2", Title: "Precomputes Sample Previews on CPU", Status: "completed", Provider: "claudeAgent", Model: "claude-opus-5-5", UpdatedAt: t0.Add(-6 * time.Minute)},
				{ID: "t3", Title: "Old settled chat", Status: "completed", Settled: true, Provider: "claudeAgent", Model: "claude-opus-5-5", UpdatedAt: t0.Add(-48 * time.Hour)},
			},
			home + "/Work/GitHub_Repo/GAMMA": {
				{ID: "g1", Title: "Deploy to Integration Workstation", Status: "waiting", Provider: "claudeMax", Model: "claude-opus-5-5", UpdatedAt: t0},
			},
		},
		models: []data.ModelChoice{{Provider: "claudeAgent", Model: "claude-opus-5-5"}, {Provider: "claudeMax", Model: "claude-sonnet-5-5"}},
		def:    data.ModelChoice{Provider: "claudeAgent", Model: "claude-opus-5-5"},
		show: func(id string, n int) (data.ThreadState, error) {
			th := data.Thread{ID: id, Title: "T3 CLI Availability", Status: "running", Provider: "claudeAgent", Model: "claude-opus-5-5", Link: "https://example.com/" + id}
			return data.ThreadState{Thread: th, Messages: []data.Message{
				{ID: "m1", Role: "assistant", RunID: "r1", By: "agent", Source: "provider", Driver: "claudeAgent", At: t0.Add(-2 * time.Minute),
					Text: "Accepted and stored. Starting layout phase 2 for the user schedules in sequence."},
				{ID: "m2", Role: "user", RunID: "r2", By: "user", Source: "web", At: t0.Add(-time.Minute), Text: "progress, and minimize answers"},
			}}, nil
		},
	}
}

func sizeMsg(w, h int) tea.Msg { return tea.WindowSizeMsg{Width: w, Height: h} }

func sampleTree() data.AgentTree {
	mk := func(id, parent string, depth int, status, role, board, model, title, goal, prog string, work time.Duration, eta time.Time, src string) data.Agent {
		return data.Agent{ThreadID: id, ParentID: parent, Depth: depth, Status: status, Role: role, BoardID: board, Provider: "claudeAgent", Model: model,
			Title: title, Goal: goal, Progress: prog, WorkTime: work, ETA: eta, ETASource: src}
	}
	return data.AgentTree{RootID: "t1", Agents: []data.Agent{
		mk("a1", "", 1, "completed", "curiosity-architect", "0.1", "claude-opus-5-5", "Plan", "Write the plan", "", 18*time.Minute, time.Time{}, ""),
		mk("a2", "", 1, "running", "designer", "S1.R2", "claude-opus-5-5", "Design round 2", "Do plan.md section S1b", "Re-dumping frames", 6*time.Minute, t0.Add(10*time.Minute), "history"),
		mk("a3", "a2", 2, "running", "", "", "claude-haiku-5-5", "Fetch Google Fonts subsets", "", "Reading css2", time.Minute, time.Time{}, ""),
		mk("a4", "a3", 3, "pending", "", "", "claude-haiku-5-5", "Measure glyph widths", "", "", 0, time.Time{}, ""),
		mk("a5", "a3", 3, "completed", "", "", "claude-haiku-5-5", "Read unicode-range", "", "", 41*time.Second, time.Time{}, ""),
		mk("a6", "a2", 2, "waiting", "", "", "claude-sonnet-5-5", "Ask about tree glyphs", "", "", 2*time.Minute, time.Time{}, ""),
		mk("a7", "", 1, "running", "engineer", "S3", "claude-sonnet-5-5", "S3 TUI", "Build S3", "go test", 43*time.Minute, t0.Add(-23*time.Minute), "board"),
		mk("a8", "", 1, "running", "engineer", "S4", "claude-sonnet-5-5", "S4", "Build S4", "", 21*time.Minute, t0.Add(26*time.Minute), "board"),
		mk("a9", "", 1, "interrupted", "engineer", "S3.F1", "claude-sonnet-5-5", "S3 fix", "Fix", "", 10*time.Minute, time.Time{}, ""),
		mk("a10", "", 1, "running", "qa-tester", "S5", "claude-fable-5-2", "S5 QA", "Run A1-A19", "", 5*time.Minute, time.Time{}, ""),
	}}
}
