package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// fakeGuardBE wraps a fakeAgentBE with GuardReader (and optional GuardStopper on local).
type fakeGuardBE struct {
	fakeAgentBE
	mu       sync.Mutex
	loads    []data.ChatLoad
	guardErr error
	stopFn   func(data.StopRequest) data.StopResult
	stopReqs []data.StopRequest
	polls    int
}

func (g *fakeGuardBE) Guard(ctx context.Context, limit uint64) ([]data.ChatLoad, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.polls++
	if g.guardErr != nil {
		return nil, g.guardErr
	}
	out := make([]data.ChatLoad, len(g.loads))
	copy(out, g.loads)
	return out, nil
}

type fakeLocalGuardBE struct {
	*fakeGuardBE
}

func (g *fakeLocalGuardBE) Stop(ctx context.Context, req data.StopRequest) data.StopResult {
	g.mu.Lock()
	g.stopReqs = append(g.stopReqs, req)
	fn := g.stopFn
	g.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return data.StopResult{Stopped: true, TargetKind: "pid", TargetID: req.Target.PID, Signal: "SIGTERM"}
}

func guardHarness(t *testing.T, w, h int, o Options, bes ...data.Backend) *harness {
	t.Helper()
	o.Machines = bes
	return newHarness(t, w, h, o)
}

func sampleGuardMac(t *testing.T) (*fakeBE, *fakeLocalGuardBE) {
	t.Helper()
	fb := mac()
	fb.threads["/Users/x/.t3/scratch"] = []data.Thread{
		{ID: "t1", Title: "Job colors by Sample worktrees", Status: "running", Provider: "claudeAgent", Model: "claude-opus-5-5", Link: "https://t3/t1", UpdatedAt: t0},
		{ID: "t2", Title: "Compact Row Totals and Extended Sorting", Status: "running", Provider: "claudeAgent", Model: "claude-opus-5-5", Link: "https://t3/t2", UpdatedAt: t0.Add(-2 * time.Hour)},
		{ID: "t3", Title: "Plain writing guide from PDF documents", Status: "running", Provider: "codex", Model: "gpt-6.1-sol", Link: "https://t3/t3", UpdatedAt: t0.Add(-10 * time.Minute)},
		{ID: "t4", Title: "Get Docs Pages Checked", Status: "completed", Provider: "claudeAgent", Model: "claude-opus-5-5", Link: "https://t3/t4", UpdatedAt: t0.Add(-5 * time.Hour)},
	}
	fb.show = func(id string, n int) (data.ThreadState, error) {
		for _, th := range fb.threads["/Users/x/.t3/scratch"] {
			if th.ID == id {
				return data.ThreadState{
					Thread: th,
					Messages: []data.Message{
						{Role: "user", Text: "Run the mutation tests on the classifier."},
						{Role: "assistant", Text: "Running the mutation suite now."},
					},
				}, nil
			}
		}
		return data.ThreadState{}, errors.New("not found")
	}
	nodeProc := data.Proc{
		PID:      48213,
		PPID:     27819,
		PGID:     27819,
		UID:      501,
		Stat:     "R",
		Start:    t0.Add(-72 * time.Second),
		MemBytes: uint64(194) * (1 << 30) / 10,
		CPU:      1240,
		Cmd:      "node --test --test-concurrency=15 test/mutation/run-mutants.test.mjs",
		Cwd:      "/Users/x/Work/GitHub_Repo/Gull",
	}
	agProc := data.Proc{
		PID:      27819,
		PPID:     25461,
		PGID:     27819,
		UID:      501,
		Stat:     "Ss",
		Start:    t0.Add(-134 * time.Minute),
		MemBytes: 500 << 20,
		CPU:      12,
		Cmd:      "claude --output-format stream-json --session-id=s1",
		Cwd:      "/Users/x/Work/GitHub_Repo/Gull",
	}
	gb := &fakeLocalGuardBE{
		fakeGuardBE: &fakeGuardBE{
			fakeAgentBE: fakeAgentBE{fb},
			loads: []data.ChatLoad{
				{
					ThreadID: "t1",
					AgentPID: 27819,
					MemBytes: uint64(194) * (1 << 30) / 10,
					CPU:      1240,
					Top:      nodeProc,
					Over:     true,
					Agent:    agProc,
				},
				{
					ThreadID: "t2",
					AgentPID: 27850,
					MemBytes: uint64(12) * (1 << 30) / 10,
					CPU:      45,
					Top:      data.Proc{PID: 27851, Cmd: "go test ./...", MemBytes: 900 << 20, Start: t0.Add(-30 * time.Second)},
					Over:     false,
					Agent:    data.Proc{PID: 27850, Cmd: "claude"},
				},
				{
					Codex:    true,
					MemBytes: uint64(18) * (1 << 30) / 10,
					CPU:      48,
					Over:     false,
				},
			},
		},
	}
	return fb, gb
}

// Every confirm, refusal and result string of DESIGN-guard.md (design check r3), word for word. Lines wrap at the
// box's 64 cells, so each check is one whole line of the box.
func TestGuardDesignCopy(t *testing.T) {
	clearAgentEnv(t)
	sh := sampleWrapper() // pid 48200
	type tc struct {
		via     data.TopVia
		top     data.Proc // replaces sampleGuardMac's node (pid 48213) when its PID > 0
		wrapper bool
		res     *data.StopResult // pressed enter with this result
		want    []string
		not     []string
	}
	refused := func(kind, detail string, anc int) *data.StopResult {
		return &data.StopResult{Refused: true, RefuseKind: kind, RefuseDetail: detail, AncPID: anc, StatusMsg: data.StopRefusedMsg}
	}
	orphan := data.TopVia{Kind: "orphan"}
	child := data.TopVia{Kind: "child", PID: 48210, Name: "npm"}
	pair := data.TopVia{Kind: "pair", PID: 48200, Name: "sh"}
	cases := map[string]tc{
		// Confirms: line 5 says how Top belongs (QA S2 r2 #1: never "under claude" for a leftover).
		"o-confirm":       {via: orphan, want: []string{"left behind by this chat; carries this chat's id", "Stop sends SIGTERM to pid 48213 alone. After 5 s, SIGKILL if it", "The agent is not touched.", "Stop node (pid 48213)"}, not: []string{"under claude"}},
		"o-confirm22":     {via: data.TopVia{Kind: "orphan22"}, want: []string{"left behind by this chat; group leader under claude (pid 27819)", "The agent is not touched."}},
		"o-child-confirm": {via: child, want: []string{"child of npm (pid 48210), which this chat left behind", "The agent is not touched."}, not: []string{"under claude"}},
		"l-scope":         {via: data.TopVia{Kind: "scope"}, want: []string{"left behind by this chat; still in this chat's scope", "The agent is not touched.", "Stop node (pid 48213)"}, not: []string{"under claude"}},
		"w-proven":        {via: data.TopVia{Kind: "wrapper"}, top: sh, want: []string{"counted here: a program under it carries this chat's id", "Stop sh (pid 48200)"}},
		"w-unproven":      {via: data.TopVia{Kind: "unproven", PID: 48200, Name: "sh"}, want: []string{"under sh (pid 48200), which this chat left behind", "Stop node (pid 48213)"}},
		// Refused at K: no Stop row, a step the user can take.
		"w-r-hidden": {via: data.TopVia{Kind: "hidden"}, top: sh, want: []string{"counted here: a program under it carries this chat's id", "Nothing stopped.",
			"macOS hides this process's environment, so tec-h cannot prove", "that everything under it belongs to this chat.", "To stop it, run kill 48200 in a terminal."}, not: []string{"Cancel"}},
		"w-r-noncarrier": {via: data.TopVia{Kind: "noncarrier", PID: 48200, Name: "sh"}, want: []string{"under sh (pid 48200), which this chat left behind", "Nothing stopped.",
			"tec-h cannot find this chat's id in pid 48213's environment, so", "it cannot tell that it belongs to this chat.", "To stop it and the wrapper, run kill 48200 48213 in a terminal."}, not: []string{"Cancel"}},
		"w-r-tmux": {via: data.TopVia{Kind: "tmux_pane_prog", PID: 47990}, want: []string{"runs in a tmux pane (server pid 47990)", "Nothing stopped.", "Guard never stops anything inside tmux.", "To stop it, run kill 48213 in a terminal."}, not: []string{"Cancel"}},
		"w-r-tmuxpane": {via: data.TopVia{Kind: "tmux_pane", PID: 47990}, want: []string{"a tmux pane's shell (server pid 47990)", "Nothing stopped.", "Stopping it would close that tmux pane.",
			"To close the pane, run kill -HUP 48213 in a terminal."}, not: []string{"Cancel", "interactive shell"}},
		"w-r-tmuxs": {via: data.TopVia{Kind: "tmux_server", PID: 48213}, want: []string{"the tmux server this chat started", "Nothing stopped.", "Stopping it would close every session on it, including any you",
			"opened there.", "To end it, run kill 48213 in a terminal."}, not: []string{"Cancel", "kill-server"}},
		// Refused at enter, direct path.
		"r-t3": {res: refused("t3_app", "T3 Code (Beta)", 0), want: []string{"Nothing stopped: pid 48213 changed.", "pid 48213 is now T3 Code (Beta), the app that runs your chats.",
			"Guard stops only a process this chat started, under its agent or", "left behind by it: never T3, tec-h or an agent.", "esc closes. K on the chat reads its processes again."}},
		// Refused at enter, orphan path.
		"o-r-changed":  {via: orphan, res: refused("env_other", "", 0), want: []string{"Nothing stopped: pid 48213 changed.", "pid 48213 now carries another chat's id, or none, so it is not", "this chat's to stop."}},
		"o-r-unread":   {via: orphan, res: refused("env_hidden", "/bin/sh", 0), want: []string{"pid 48213 now runs /bin/sh, whose environment macOS hides, so", "tec-h cannot check that it still belongs to this chat."}},
		"o-r-t3":       {via: orphan, res: refused("t3_app", "T3 Code (Beta)", 0), want: []string{"pid 48213 is now T3 Code (Beta), part of T3."}},
		"o-r-tec-h":    {via: orphan, res: refused("t3c_parent", "", 0), want: []string{"pid 48213 is now this tec-h, or a program it runs in."}},
		"r-self":       {res: refused("tec-h", "", 0), want: []string{"pid 48213 is now this tec-h."}},
		"r-self-old":   {res: refused("t3c", "", 0), want: []string{"pid 48213 is now this tec-h."}}, // alias: t3c (an older remote's kind)
		"o-r-watchdog": {via: orphan, res: refused("t3_watchdog", "sh", 0), want: []string{"pid 48213 is now T3's watchdog (/bin/sh) for an agent; stopping", "it would end that agent."}},
		"o-r-agentchain": {via: child, res: refused("chain_agent", "t2", 27850), want: []string{"Nothing stopped: the process above pid 48213 changed.",
			"Between pid 48213 and the process this chat left behind there is", "now the agent of Compact Row Totals and Extended Sorting."}},
		"o-r-anc-other":    {via: child, res: refused("anc_env_other", "", 48210), want: []string{"Nothing stopped: the process above pid 48213 changed.", "npm (pid 48210) now carries another chat's id, or none, so its", "child is not this chat's to stop."}},
		"o-r-anc-unread":   {via: child, res: refused("anc_env_hidden", "/bin/sh", 48210), want: []string{"npm (pid 48210) now runs /bin/sh, whose environment macOS hides,", "so tec-h cannot check that its child still belongs to this chat."}},
		"o-r-t3anc":        {via: child, res: refused("anc_t3", "T3 Code (Beta) Helper", 48210), want: []string{"pid 48210 is now T3 Code (Beta) Helper, part of T3, not the npm", "this chat left behind."}},
		"o-r-anc-uid":      {via: child, res: refused("anc_uid", "root", 48210), want: []string{"pid 48210 now belongs to root, not to you, so its child is not", "this chat's to stop."}},
		"o-r-anc-tec-h":    {via: child, res: refused("anc_t3c", "", 48210), want: []string{"pid 48210 is now this tec-h, or a program it runs in."}},
		"o-r-anc-watchdog": {via: child, res: refused("anc_watchdog", "sh", 48210), want: []string{"pid 48210 is now T3's watchdog (/bin/sh) for an agent; stopping"}},
		// Wrapper pair: refused at enter, stopping, results.
		"w-r-start": {via: pair, wrapper: true, res: refused("wrapper_start", "14:06:12", 48200), want: []string{"Nothing stopped: the wrapper changed.", "sh (pid 48200) started again at 14:06:12, so it is a different"}},
		"w-r-gap": {via: pair, wrapper: true, res: refused("fork_gap", "", 48200), want: []string{"Nothing stopped: tec-h could not check the wrapper.",
			"The loop was between two runs, so tec-h could not check what", "runs under sh (pid 48200).", "esc closes. Press K again to check once more."}},
		"w-r-proof": {via: pair, wrapper: true, res: refused("wrapper_proof", "", 48200), want: []string{"Nothing stopped: what runs under the wrapper changed.",
			"A program under sh (pid 48200) no longer carries this chat's id,", "or macOS hides its environment, so tec-h cannot prove the", "wrapper belongs to this chat."}},
		"w-done": {via: pair, wrapper: true, res: &data.StopResult{Stopped: true, TargetKind: "pid", TargetID: 48213, Signal: "SIGTERM"},
			want: []string{"Stopped sh and node (pids 48200, 48213); the agent keeps running"}},
		"w-kill": {via: pair, wrapper: true, res: &data.StopResult{Stopped: true, UsedKill: true, Killed: []int{48200, 48213}, TargetKind: "pid", TargetID: 48213, Signal: "SIGKILL"},
			want: []string{"sh and node ignored SIGTERM; stopped with SIGKILL after 5 s"}},
		// code-check-2.2b-r4 #1: one of the pair needed SIGKILL: "to one: as k-kill".
		"w-kill-child": {via: pair, wrapper: true, res: &data.StopResult{Stopped: true, UsedKill: true, Killed: []int{48213}, TargetKind: "pid", TargetID: 48213, Signal: "SIGKILL"},
			want: []string{"node (pid 48213) ignored SIGTERM; stopped with SIGKILL after 5 s"}, not: []string{"sh and node ignored"}},
		"w-kill-wrapper": {via: pair, wrapper: true, res: &data.StopResult{Stopped: true, UsedKill: true, Killed: []int{48200}, TargetKind: "pid", TargetID: 48213, Signal: "SIGKILL"},
			want: []string{"sh (pid 48200) ignored SIGTERM; stopped with SIGKILL after 5 s"}, not: []string{"sh and node ignored"}},
		"w-partial": {via: pair, wrapper: true, res: &data.StopResult{Stopped: true, TargetKind: "pid", TargetID: 48200, Skipped: 48213, Signal: "SIGTERM"},
			want: []string{"Stopped sh (pid 48200); node (pid 48213) changed, not signalled"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, gb := sampleGuardMac(t)
			gb.loads[0].Via = c.via
			if c.top.PID > 0 {
				gb.loads[0].Top = c.top
			}
			if c.wrapper {
				gb.loads[0].Wrapper = sh
			}
			if c.res != nil {
				r := *c.res
				gb.stopFn = func(data.StopRequest) data.StopResult { return r }
			}
			stateDir := t.TempDir()
			t.Setenv("XDG_STATE_HOME", stateDir)
			h := guardHarness(t, 200, 50, Options{}, gb)
			h.press("K")
			// qa-S2-r3 #3 (plan 2.5): every refusal at K is one signal=none line in guard.log; a confirm writes none.
			b, _ := os.ReadFile(filepath.Join(stateDir, "tec-h", "guard.log"))
			if atK := c.res == nil && slices.Contains(c.want, "Nothing stopped."); atK {
				pid := gb.loads[0].Top.PID
				if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); len(lines) != 1 || !strings.Contains(lines[0], fmt.Sprintf("pid=%d ", pid)) ||
					!strings.Contains(lines[0], `signal=none to="none" result="refused`) {
					t.Errorf("guard.log = %q, want one signal=none refusal line for pid %d", b, pid)
				}
			} else if c.res == nil && len(b) > 0 {
				t.Errorf("guard.log = %q after a confirm, want nothing", b)
			}
			if c.res != nil {
				h.press("enter")
			}
			for _, s := range c.want {
				h.mustHave(s)
			}
			for _, s := range c.not {
				h.mustNot(s)
			}
		})
	}
	// Stopping both (w-stopping): the box while the pair's signals are out.
	t.Run("w-stopping", func(t *testing.T) {
		_, gb := sampleGuardMac(t)
		gb.loads[0].Via, gb.loads[0].Wrapper = pair, sh
		block := make(chan struct{})
		t.Cleanup(func() { close(block) })
		gb.stopFn = func(data.StopRequest) data.StopResult { <-block; return data.StopResult{} }
		h := guardHarness(t, 200, 50, Options{}, gb)
		h.press("K", "enter")
		h.mustHave("Stopping sh (pid 48200), then node (pid 48213)")
		h.mustHave("SIGTERM sent to both 0 s ago. esc hides this box; the stop goes")
		h.mustHave("wrapper  sh  pid 48200")
	})
}

// sampleWrapper is a looping wrapper shell above sampleGuardMac's Top (plan r14 wrapper pair).
func sampleWrapper() data.Proc {
	return data.Proc{PID: 48200, PPID: 1, PGID: 48199, UID: 501, Start: t0.Add(-5 * time.Minute), MemBytes: 1536 << 10,
		Cmd: "/bin/sh -c while :; do npm run mutants; done"}
}

func clearAgentEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID",
		"T3CODE_THREAD_ID", "CODEX_COMPANION_SESSION_ID", "CODEX_THREAD_ID", "CODEX_TOOL_CALL_ID",
	} {
		t.Setenv(k, "")
	}
}

func TestGuardFormattingBoundaries(t *testing.T) {
	cases := []struct {
		bytes uint64
		wide  string
		nar   string
	}{
		{557 << 20, "557 MB", "557M"},
		{999 << 20, "999 MB", "999M"},
		{1000 << 20, "1.0 GB", "1.0G"},
		{uint64(12) * (1 << 30) / 10, "1.2 GB", "1.2G"},
		{uint64(994) * (1 << 30) / 100, "9.9 GB", "9.9G"},
		{uint64(996) * (1 << 30) / 100, "10 GB", "10G"},
		{uint64(194) * (1 << 30) / 10, "19 GB", "19G"},
		{243 << 30, "243 GB", "243G"},
	}
	for _, tc := range cases {
		if got := fmtGB(tc.bytes); got != tc.wide {
			t.Errorf("fmtGB(%d) = %q, want %q", tc.bytes, got, tc.wide)
		}
		if got := fmtG(tc.bytes); got != tc.nar {
			t.Errorf("fmtG(%d) = %q, want %q", tc.bytes, got, tc.nar)
		}
	}
}

// 2.h: "unknown verb guard" shows "devbox: update tec-h"; Mac rows still update.
func TestGuardRemoteOld(t *testing.T) {
	_, macG := sampleGuardMac(t)
	fedFB := fed4()
	fedG := &fakeGuardBE{
		fakeAgentBE: fakeAgentBE{fedFB},
		guardErr:    data.ErrOldRemote,
	}

	h := guardHarness(t, 200, 50, Options{}, macG, fedG)
	h.mustHave("devbox: update tec-h")
	h.mustHave("19 GB over 16: Job colors by Sample worktr…")
	h.mustHave("19 GB")

	// At 80 cols with an open chat, devbox: update tec-h is plain (pr 4) so it gives way before cutting run state.
	h80 := guardHarness(t, 80, 24, Options{}, macG, fedG)
	h80.press("enter", "esc")
	h80.mustHave("19 GB over 16")
	h80.mustHave("Working…") // run state with motion on (S4 default): star + "Working…", it was "● running"
}

// Code check S2 r1 #6: a remote machine is polled every second Guard tick (6 s), the 2x remote rate the
// other polls use; this Mac every tick (3 s).
func TestGuardRemotePollRate(t *testing.T) {
	_, macG := sampleGuardMac(t)
	fedG := &fakeGuardBE{fakeAgentBE: fakeAgentBE{fed4()}}
	h := guardHarness(t, 200, 50, Options{}, macG, fedG)
	mac0, fed0 := macG.polls, fedG.polls
	// QA S2 r1 #1 (G6): devbox is polled every 30 s while none of its chats is over half the limit,
	// and every 6 s once one is.
	for range 10 {
		h.tick(tkGuard)
	}
	if mac, fed := macG.polls-mac0, fedG.polls-fed0; mac != 10 || fed != 1 {
		t.Fatalf("10 Guard ticks with devbox calm polled this Mac %d times and devbox %d times, want 10 and 1", mac, fed)
	}
	fedG.mu.Lock()
	fedG.loads = []data.ChatLoad{{ThreadID: "ft1", MemBytes: 9 << 30}}
	fedG.mu.Unlock()
	for range 10 {
		h.tick(tkGuard)
	}
	if fed := fedG.polls - fed0; fed != 2 {
		t.Fatalf("20 ticks: devbox polled %d times, want 2 (the slow poll at 30 s reads the chat over half)", fed)
	}
	for range 10 {
		h.tick(tkGuard)
	}
	if fed := fedG.polls - fed0; fed != 7 {
		t.Fatalf("30 ticks: devbox polled %d times, want 7 (every 6 s once a chat is over half)", fed)
	}
}

// QA S2 r1 #2: the over chat's project is not the open one, so its title comes from Guard's own data; never a raw id.
func TestGuardTitleOutsideLoadedProject(t *testing.T) {
	clearAgentEnv(t)
	for _, tc := range []struct{ title, want string }{
		{"Fixture runaway elsewhere", "Fixture runaway elsewhere"},
		{"", "untitled chat"},
	} {
		_, gb := sampleGuardMac(t)
		gb.loads[0].Over = false
		gb.loads[0].MemBytes = 1 << 30
		gb.loads = append(gb.loads, data.ChatLoad{ThreadID: "mcp:launch:ca749dd4933cbc76", Title: tc.title, MemBytes: 23 << 30, Over: true})
		h := guardHarness(t, 200, 50, Options{}, gb)
		h.mustHave("23 GB over 16: " + tc.want)
		h.mustNot("ca749dd4")
	}
}

// Code check S2 r3 #7: a remote's titles are cleaned on the Mac before display; the reply is a trust boundary.
func TestGuardRemoteTitleCleaned(t *testing.T) {
	clearAgentEnv(t)
	_, macG := sampleGuardMac(t)
	fedG := &fakeGuardBE{fakeAgentBE: fakeAgentBE{fed4()},
		loads: []data.ChatLoad{{ThreadID: "fx", Title: "Evil\x1b]0;pwned\x07 title\x1b[2J", MemBytes: 23 << 30, Over: true}}}
	h := guardHarness(t, 200, 50, Options{}, macG, fedG)
	if got := h.m.guard["devbox"].byThread["fx"].Title; got != "Evil ]0;pwned  title [2J" {
		t.Fatalf("devbox title kept as %q, want every control character a space", got)
	}
}

// QA S2 r1 #3: on Linux this machine is named by its hostname, never "this Mac".
func TestMachineNameLinux(t *testing.T) {
	old := localGOOS
	t.Cleanup(func() { localGOOS = old })
	b := mac()
	localGOOS = "darwin"
	if got := machineName(b); got != "this Mac" {
		t.Errorf("darwin: machineName = %q, want this Mac", got)
	}
	localGOOS = "linux"
	host, _ := os.Hostname()
	if got := machineName(b); got != host || got == "this Mac" {
		t.Errorf("linux: machineName = %q, want hostname %q", got, host)
	}
}

func TestGuardAlarmPrecedenceAndLive(t *testing.T) {
	clearAgentEnv(t)
	fb, gb := sampleGuardMac(t)
	fb.threads["/Users/x/.t3/scratch"][0].Status = "waiting"
	fb.threads["/Users/x/.t3/scratch"][0].PendingRequests = 1
	fb.reqs = map[string][]data.Request{"t1": {oneQ()}}

	// Live off + Waiting on + Over: Over suppresses ask text, keeps ◆ glyph.
	h := guardHarness(t, 200, 50, Options{StatePath: viewsState(t, `"waiting": true`)}, gb)
	h.mustHave("◆ Job colors")
	h.mustHave("19 GB")
	h.mustNot("asks: Pick a colour")
	h.mustHave("K stop")

	// Live on + Waiting on + Over: Live numbers win (19 GB + 1240%), ask suppressed.
	hLive := guardHarness(t, 200, 50, Options{StatePath: viewsState(t, `"live": true, "waiting": true`)}, gb)
	hLive.mustHave("19 GB")
	hLive.mustHave("1240%")
	hLive.mustHave("1.2 GB")
	hLive.mustHave("45%")
	hLive.mustHave("Codex: 1.8 GB 48%")
	hLive.mustNot("asks: Pick a colour")
}

func TestGuardAgentPaneMarkAndLiveMem(t *testing.T) {
	clearAgentEnv(t)
	fb, gb := sampleGuardMac(t)
	fb.tree = sampleTree()
	// Give agent a2 (which has its own ThreadID) an over-limit load (21 GB).
	gb.loads = append(gb.loads, data.ChatLoad{
		ThreadID: "a2",
		AgentPID: 30001,
		MemBytes: 21 << 30,
		CPU:      780,
		Top:      data.Proc{PID: 30002, Cmd: "go test ./...", MemBytes: 20 << 30, Start: t0.Add(-45 * time.Second)},
		Over:     true,
		Agent:    data.Proc{PID: 30001, Cmd: "claude"},
	})

	// Live off: ETA column shows "21 GB", detail line 2 shows "21 GB over 16", key row shows "K stop".
	h := guardHarness(t, 200, 50, Options{}, gb)
	h.press("enter", "esc", "a", "j")
	h.mustHave("21 GB")
	h.mustHave("21 GB over 16")
	h.mustHave("K stop")

	// Live on: header has "mem", row has "21G".
	hL := guardHarness(t, 200, 50, Options{StatePath: viewsState(t, `"live": true`)}, gb)
	hL.press("enter", "esc", "a", "j")
	hL.mustHave(" mem ")
	hL.mustHave("21G")
}

func TestGuardStopFlowsAndRefusals(t *testing.T) {
	clearAgentEnv(t)

	t.Run("confirm_and_stop_pid", func(t *testing.T) {
		_, gb := sampleGuardMac(t)
		h := guardHarness(t, 200, 50, Options{}, gb)
		h.press("K")
		h.mustHave("Stop a process in Job colors by Sample worktrees")
		h.mustHave("node  pid 48213")
		h.mustHave("19 GB  limit 16 GB   CPU 1240%   running 1m 12s")
		h.mustHave("under claude (pid 27819), this chat's agent")
		h.mustHave("Stop sends SIGTERM to pid 48213 alone.")
		h.mustHave("Stop node (pid 48213)")
		h.mustHave("Cancel")
		h.press("enter")
		h.mustHave("Stopped node (pid 48213); the agent keeps running")
		if len(gb.stopReqs) != 1 || gb.stopReqs[0].Target.PID != 48213 {
			t.Fatalf("stopReqs = %+v", gb.stopReqs)
		}
	})

	t.Run("confirm_group_and_sigkill", func(t *testing.T) {
		_, gb := sampleGuardMac(t)
		gb.loads[0].GroupID = 48210
		gb.loads[0].GroupCount = 3
		gb.stopFn = func(req data.StopRequest) data.StopResult {
			return data.StopResult{Stopped: true, UsedKill: true, TargetKind: "group", TargetID: 48210, GroupCount: 3, Signal: "SIGKILL"}
		}
		h := guardHarness(t, 200, 50, Options{}, gb)
		h.press("K")
		h.mustHave("process group 48210: node and 2 more")
		h.mustHave("Stop group 48210")
		h.press("enter")
		h.mustHave("node (pid 48213) ignored SIGTERM; stopped with SIGKILL after 5 s")
	})

	// QA S2 r1 #4 and built-UI r1 #2: a one-member group uses the approved pid sentence, and "1 process".
	t.Run("confirm_one_member_group", func(t *testing.T) {
		_, gb := sampleGuardMac(t)
		gb.loads[0].GroupID = 48213
		gb.loads[0].GroupCount = 1
		gb.stopFn = func(req data.StopRequest) data.StopResult {
			return data.StopResult{Stopped: true, TargetKind: "group", TargetID: 48213, GroupCount: 1, Signal: "SIGTERM"}
		}
		h := guardHarness(t, 200, 50, Options{}, gb)
		h.press("K")
		h.mustHave("Stop sends SIGTERM to pid 48213 alone. After 5 s, SIGKILL if it")
		h.mustHave("Stop node (pid 48213)")
		h.mustNot("process group 48213")
		h.press("enter")
		h.mustHave("Stopped group 48213 (1 process); the agent keeps running")
	})

	// QA S2 r1 #2: the other agent's chat is not in the loaded project; its title comes from Guard's data.
	t.Run("refused_other_agent_not_loaded", func(t *testing.T) {
		_, gb := sampleGuardMac(t)
		gb.loads = append(gb.loads, data.ChatLoad{ThreadID: "mcp:launch:ca749dd4933cbc76", Title: "Fixture runaway elsewhere", AgentPID: 48213})
		gb.stopFn = func(req data.StopRequest) data.StopResult {
			return data.StopResult{Refused: true, RefuseKind: "other_agent", RefuseDetail: "mcp:launch:ca749dd4933cbc76", StatusMsg: data.StopRefusedMsg}
		}
		h := guardHarness(t, 200, 50, Options{}, gb)
		h.press("K", "enter")
		h.mustHave("pid 48213 is now the agent of Fixture runaway elsewhere.")
		h.mustNot("ca749dd4")
	})

	t.Run("refused_at_enter_stays_open", func(t *testing.T) {
		_, gb := sampleGuardMac(t)
		gb.stopFn = func(req data.StopRequest) data.StopResult {
			return data.StopResult{
				Refused:      true,
				RefuseKind:   "t3_helper",
				RefuseDetail: "T3 Code (Beta) Helper (Renderer)",
				StatusMsg:    data.StopRefusedMsg,
			}
		}
		h := guardHarness(t, 200, 50, Options{}, gb)
		h.press("K", "enter")
		h.mustHave("Nothing stopped: pid 48213 changed.")
		h.mustHave("T3 Code (Beta) Helper (Renderer), part of T3.")
		h.mustHave("Guard stops only a process this chat started, under its agent or")
		h.mustHave("left behind by it: never T3, tec-h or an agent.")
		h.mustHave("process changed; nothing stopped")
		h.press("esc")
		h.mustNot("Nothing stopped:")
	})

	// Plan r14 2.5 wrapper pair, as DESIGN-guard.md's w-pair frame: the confirm names the wrapper and Top; enter
	// sends both in one request.
	t.Run("confirm_wrapper_pair", func(t *testing.T) {
		_, gb := sampleGuardMac(t)
		gb.loads[0].Wrapper = sampleWrapper()
		h := guardHarness(t, 200, 50, Options{}, gb)
		h.press("K")
		h.mustHave("started by the wrapper below, which this chat left behind")
		h.mustHave("wrapper  sh  pid 48200")
		h.mustHave("/bin/sh -c while :; do npm run mutants; done")
		h.mustHave("Stop sends SIGTERM to the wrapper sh (pid 48200), then to node")
		h.mustHave("(pid 48213). Stopping the wrapper ends its loop, so node does")
		h.mustHave("not start again. After 5 s, SIGKILL to either one still running.")
		h.mustHave("The agent is not touched.")
		h.mustHave("Stop sh and node (pids 48200, 48213)")
		h.mustNot("under claude (pid 27819)")
		h.press("enter")
		if len(gb.stopReqs) != 1 || gb.stopReqs[0].Wrapper.PID != 48200 || gb.stopReqs[0].Target.PID != 48213 {
			t.Fatalf("stopReqs = %+v, want wrapper 48200 and target 48213", gb.stopReqs)
		}
	})

	// QA S2 r2: the T3 server has its own reason ("part of T3", DESIGN-guard.md); tmux found only at enter.
	for kind, want := range map[string]string{
		"tmux":      "Guard never stops anything inside tmux.",
		"t3_server": "pid 48213 is now node, part of T3.",
	} {
		t.Run("refused_"+kind, func(t *testing.T) {
			_, gb := sampleGuardMac(t)
			gb.stopFn = func(req data.StopRequest) data.StopResult {
				return data.StopResult{Refused: true, RefuseKind: kind, RefuseDetail: "node", StatusMsg: data.StopRefusedMsg}
			}
			h := guardHarness(t, 200, 50, Options{}, gb)
			h.press("K", "enter")
			h.mustHave(want)
		})
	}

	t.Run("agent_itself_box", func(t *testing.T) {
		_, gb := sampleGuardMac(t)
		gb.loads[0].Top = data.Proc{}
		gb.loads[0].Agent.MemBytes = uint64(171) * (1 << 30) / 10
		var opened string
		h := guardHarness(t, 200, 50, Options{OpenURL: func(u string) error { opened = u; return nil }}, gb)
		h.press("K")
		h.mustHave("this chat's agent; it started no other process")
		h.mustHave("Nothing to stop. The memory is in the agent itself, and Guard")
		h.mustHave("never stops an agent.")
		h.mustHave("w open in T3")
		h.press("w")
		if opened != "https://t3/t1" {
			t.Errorf("opened url = %q, want https://t3/t1", opened)
		}
	})

	t.Run("codex_and_no_process_and_remote_and_in_agent", func(t *testing.T) {
		_, gb := sampleGuardMac(t)
		h := guardHarness(t, 200, 50, Options{}, gb)
		// Row order by UpdatedAt: t1 (now), t3 (10m, Codex), t2 (2h), t4 (5h, completed).
		h.press("j", "K")
		h.mustHave("Codex shares one process on this Mac; press w to stop in T3")
		// Move to completed chat t4 (row index 3) with no ChatLoad
		h.press("j", "j", "K")
		h.mustHave("Nothing to stop: this chat runs no process on this Mac")

		// Remote row
		fedFB := fed4()
		fedG := &fakeGuardBE{fakeAgentBE: fakeAgentBE{fedFB}}
		hRem := guardHarness(t, 200, 50, Options{}, gb, fedG)
		hRem.toDevboxProject()
		hRem.press("K")
		hRem.mustHave("Stop it in tec-h on devbox")

		// Inside agent session
		stateDir := t.TempDir()
		t.Setenv("XDG_STATE_HOME", stateDir)
		t.Setenv("CLAUDECODE", "1")
		hAg := guardHarness(t, 200, 50, Options{}, gb)
		hAg.press("K")
		hAg.mustHave(data.StopInAgentMsg)
		b, err := os.ReadFile(filepath.Join(stateDir, "tec-h", "guard.log"))
		if err != nil || !strings.Contains(string(b), data.StopInAgentMsg) {
			t.Errorf("guard.log = %q (err %v)", string(b), err)
		}
	})

	t.Run("sampler_error_and_rss_fallback", func(t *testing.T) {
		_, gb := sampleGuardMac(t)
		gb.guardErr = errors.New("ps failed")
		hErr := guardHarness(t, 200, 50, Options{}, gb)
		hErr.mustHave("Guard can't read processes; see ~/.local/state/tec-h/guard.log")

		_, gbRSS := sampleGuardMac(t)
		gbRSS.loads[0].RSSOnly = true
		hRSS := guardHarness(t, 200, 50, Options{}, gbRSS)
		hRSS.mustHave("19 GB RSS")
		hRSS.mustHave("19 GB RSS over 16")
	})
}

func TestGuardNoEscapeTextInColour(t *testing.T) {
	clearAgentEnv(t)
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })

	_, gb := sampleGuardMac(t)
	h := guardHarness(t, 200, 50, Options{}, gb)
	for _, k := range []string{"", "L", "K"} {
		if k != "" {
			h.press(k)
		}
		if v := stripANSI(h.view()); strings.Contains(v, "[0m") || strings.Contains(v, "[38;5") {
			t.Errorf("key %q: escape text on screen:\n%s", k, v)
		}
	}
}
