package own

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/accounts"
	"github.com/ServiceWare20/tec-h/internal/control"
	"github.com/ServiceWare20/tec-h/internal/paths"
)

// The wiring registers itself from init, so every serve test in this package would run it: point the config and
// state folders at a temp dir for the whole test binary (and the fake CLIs it re-executes), never the owner's.
func init() {
	if strings.Contains(os.Getenv("XDG_STATE_HOME"), "own-test-") {
		return
	}
	d, err := os.MkdirTemp("", "own-test-")
	if err != nil {
		panic(err)
	}
	// The CLI homes this test binary inherited (the owner's real Claude and Codex homes): no test may reach them.
	h, _ := os.UserHomeDir()
	inheritedHomes = []string{os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("CODEX_HOME"), filepath.Join(h, ".claude"), filepath.Join(h, ".codex")}
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(d, "config"))
	os.Setenv("XDG_STATE_HOME", filepath.Join(d, "state"))
	os.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(d, "claude"))
	os.Setenv("CODEX_HOME", filepath.Join(d, "codex"))
	realMover, mover = mover, func(context.Context, MoveRequest) (string, error) {
		panic("a test reached the real mover without useRealMover")
	}
	realHomeOf := homeOf
	homeOf = func(provider, account string) (string, error) {
		home, err := realHomeOf(provider, account)
		if reachesInherited(home) {
			panic("a test reached an inherited CLI home: " + home)
		}
		return home, err
	}
	fallbackCheck = func(io.Writer) (bool, string, error) { return false, "", errors.New("no fallback check in tests") }
}

var inheritedHomes []string

// reachesInherited is the opened-paths assertion (plan W risky tests): W opens a CLI home only through homeOf.
func reachesInherited(home string) bool {
	return slices.ContainsFunc(inheritedHomes, func(h string) bool {
		rel, err := filepath.Rel(h, home)
		return h != "" && home != "" && err == nil && !strings.HasPrefix(rel, "..")
	})
}

// The assertion fires when homeOf falls back to an inherited home (the owner's ~/.claude or ~/.codex).
func TestControlNoInheritedCLIHome(t *testing.T) {
	for _, p := range []string{"claude", "codex"} {
		if h, _ := homeOf(p, ""); reachesInherited(h) {
			t.Fatalf("default %s home %s", p, h)
		}
	}
	t.Setenv("HOME", filepath.Dir(inheritedHomes[2])) // the HOME this test binary inherited
	for _, p := range []string{"claude", "codex"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: homeOf reached the inherited home without the assertion firing", p)
				}
			}()
			homeOf(p, "")
		}()
	}
}

// The default account's home is $HOME/.claude or $HOME/.codex, as serve's children run it (claudeEnv and the
// app-server env drop CLAUDE_CONFIG_DIR and CODEX_HOME): an exported one is never read.
func TestControlDefaultHomeIgnoresEnv(t *testing.T) {
	st := controlEnv(t)
	other := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", other)
	t.Setenv("CODEX_HOME", other)
	if h, _ := homeOf("codex", ""); h != filepath.Join(os.Getenv("HOME"), ".codex") {
		t.Fatalf("codex default home %s", h)
	}
	ctx := context.Background()
	p, _ := st.AddProject(ctx, t.TempDir(), "p")
	id, _ := st.AddChat(ctx, Chat{ProjectID: p, Provider: "claude", NativeID: "n1"})
	rememberStart(StartInfo{Provider: "claude", Project: "/r", ChatID: id})
	writeJSON(t, filepath.Join(other, "projects", "-r", "n1.jsonl"), map[string]string{"type": "user"})
	tr := filepath.Join(os.Getenv("HOME"), ".claude", "projects", "-r", "n1.jsonl")
	os.MkdirAll(filepath.Dir(tr), 0o700)
	os.WriteFile(tr, []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t9"}]}}`+"\n"), 0o600)
	heartbeat(ctx, st, id, true)
	if h := health(t); !slices.Equal(h.GuardNotActive, []string{id}) {
		t.Fatalf("the chat's transcript under $HOME/.claude was not read: %v", h.GuardNotActive)
	}
}

// realMover is the production mover; tests get it only through useRealMover, and only with a serve on a temp
// Root, so no test or mutant can reach a real socket.
var realMover func(context.Context, MoveRequest) (string, error)

func useRealMover(t *testing.T) {
	t.Helper()
	saved := mover
	mover = realMover
	t.Cleanup(func() { mover = saved })
}

// W never names the owner's daemon: no RunnerRoot() (real home) and no NewClient() (its socket) in control.go.
func TestControlNoRealSocketInSource(t *testing.T) {
	b, err := os.ReadFile("control.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"RunnerRoot(", "NewClient("} {
		if strings.Contains(string(b), bad) {
			t.Errorf("control.go calls %s", bad)
		}
	}
}

// controlEnv gives one test fresh wiring memory, temp config/state/home folders (never the owner's), a store,
// and a fake executable for the hook command lines.
func controlEnv(t *testing.T) *Store {
	t.Helper()
	d := t.TempDir()
	t.Setenv("HOME", filepath.Join(d, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(d, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(d, "state"))
	exe := filepath.Join(d, "bin", "tec h's")
	os.MkdirAll(filepath.Dir(exe), 0o700)
	os.WriteFile(exe, []byte("v1"), 0o700)
	ctl.mu.Lock()
	ctl.st, ctl.client, ctl.exe, ctl.chats, ctl.moving, ctl.limited = nil, nil, exe, nil, nil, nil
	ctl.outside, ctl.rootMoved, ctl.binary, ctl.binHash, ctl.confirm = nil, nil, "", "", false
	ctl.guard, ctl.check, ctl.checkAt, ctl.serveStart = control.GuardLogScan{}, "", time.Time{}, time.Time{}
	ctl.waits, ctl.outsideAt, ctl.rootMoves, ctl.confirmChats = nil, nil, nil, nil
	ctl.mu.Unlock()
	st, err := Open(filepath.Join(d, "store"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func health(t *testing.T) ControlHealth {
	t.Helper()
	return controlHealth().(ControlHealth)
}

func writeJSON(t *testing.T, file string, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	os.MkdirAll(filepath.Dir(file), 0o700)
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// The fake claude gets --settings; the file turns hooks on and carries --chat and --root in every command,
// pre-tool inside the fail-closed wrapper with a 10 s timeout, alerts and modes on prompts and tool results.
func TestControlStartClaudeSettings(t *testing.T) {
	controlEnv(t)
	resetHooks(t)
	OnStart(controlStart)
	acc, dump := fakeClaudeAccount(t, handClaude+"exit_after_result.jsonl")
	ts := runServer(t, &Server{Accounts: acc})
	dir := projectDir(t)
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "claude", Project: dir, Model: "sonnet", Text: "hi"}, &st)
	waitFor(t, "run end", func() bool { return ts.chat(t, st.ChatID).Chat.RunStatus == RunDone })

	var argv []string
	b, _ := os.ReadFile(filepath.Join(dump, "argv.json"))
	json.Unmarshal(b, &argv)
	file := filepath.Join(paths.State(), "run", st.ChatID, "settings.json")
	if i := slices.Index(argv, "--settings"); i < 0 || argv[i+1] != file || slices.Contains(argv, "--setting-sources") {
		t.Fatalf("argv = %q", argv)
	}
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("settings file: %v %v", fi, err)
	}
	var s struct {
		Disable *bool `json:"disableAllHooks"`
		Hooks   map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
				Timeout int    `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	b, _ = os.ReadFile(file)
	if err := json.Unmarshal(b, &s); err != nil || s.Disable == nil || *s.Disable {
		t.Fatalf("disableAllHooks must be false: %s", b)
	}
	exe, _ := executable()
	pre := s.Hooks["PreToolUse"][0].Hooks[0]
	if pre.Command != control.HookCommand(exe, "pre-tool", control.FailClosed, "--chat", st.ChatID, "--root", dir) ||
		!strings.Contains(pre.Command, "exit 2") || pre.Timeout != 10 {
		t.Errorf("pre-tool entry: %+v", pre)
	}
	for _, ev := range []string{"UserPromptSubmit", "PostToolUse"} {
		hs := s.Hooks[ev][0].Hooks
		if len(hs) != 2 || !strings.Contains(hs[0].Command, "'alerts' '--chat' '"+st.ChatID+"'") ||
			!strings.Contains(hs[1].Command, "'modes' '--chat' '"+st.ChatID+"'") {
			t.Errorf("%s: %+v", ev, hs)
		}
	}
	for _, ev := range []string{"SessionStart", "SubagentStart"} {
		if hs := s.Hooks[ev][0].Hooks; len(hs) != 1 || !strings.Contains(hs[0].Command, "'modes'") {
			t.Errorf("%s: %+v", ev, hs)
		}
	}
	w, _ := control.LoadWatch()
	if h, _ := control.FileHash(file); w.Baseline[file] != h || w.Roots[st.ChatID] != dir {
		t.Errorf("watch.json: baseline %q roots %v", w.Baseline[file], w.Roots)
	}
}

func TestControlStartCodexThreadConfig(t *testing.T) {
	controlEnv(t)
	if x := controlStart(StartInfo{Provider: "codex", Spawn: true}); x.Args != nil || x.ThreadConfig != nil {
		t.Fatalf("spawn: %+v", x)
	}
	x := controlStart(StartInfo{Provider: "codex", Project: "/p", ChatID: "c1"})
	b, _ := json.Marshal(x.ThreadConfig)
	var c struct {
		Features map[string]bool `json:"features"`
		Bypass   bool            `json:"bypass_hook_trust"`
		Hooks    map[string][]struct {
			Hooks []map[string]any `json:"hooks"`
		} `json:"hooks"`
	}
	json.Unmarshal(b, &c)
	pre := c.Hooks["PreToolUse"][0].Hooks[0]
	if !c.Features["hooks"] || !c.Bypass || pre["onFailure"] != "block" || pre["timeout"] != float64(10) ||
		!strings.Contains(pre["command"].(string), "'--root' '/p'") || len(x.Args) != 0 {
		t.Fatalf("thread config: %s args %q", b, x.Args)
	}
	if _, err := os.Stat(filepath.Join(paths.State(), "run", "c1")); err == nil {
		t.Error("a Codex chat got a settings file")
	}
	// A Codex chat's root is recorded and compared like a Claude chat's.
	controlStart(StartInfo{Provider: "codex", Project: "/q", ChatID: "c1"})
	if h := health(t); !slices.Equal(h.RootChanged, []string{"c1"}) {
		t.Fatalf("codex restart in another project: %+v", h.RootChanged)
	}
}

// watch.json can't be updated (here: unreadable): the Claude chat starts with no settings file, and health names
// it under "Guard rules not active" from the start, not after its first tool call.
func TestControlStartWatchFails(t *testing.T) {
	controlEnv(t)
	writeJSON(t, filepath.Join(paths.State(), "watch.json"), "not a watch")
	if x := controlStart(StartInfo{Provider: "claude", Project: "/a", ChatID: "c1"}); len(x.Args) != 0 {
		t.Fatalf("args %q", x.Args)
	}
	if h := health(t); !slices.Equal(h.GuardNotActive, []string{"c1"}) {
		t.Fatalf("health %+v", h)
	}
}

// A later start of a known chat with another project raises "rules root changed"; an edited settings file
// raises "changed outside tec-h" until the next start rewrites it.
func TestControlRootAndSettingsWatch(t *testing.T) {
	st := controlEnv(t)
	ctx := context.Background()
	x := controlStart(StartInfo{Provider: "claude", Project: "/a", ChatID: "c1"})
	file := x.Args[1]
	checkWatched(ctx, st)
	if h := health(t); len(h.ChangedOutside) != 0 || len(h.RootChanged) != 0 {
		t.Fatalf("clean start: %+v", h)
	}
	os.WriteFile(file, []byte(`{"disableAllHooks":true}`), 0o600)
	checkWatched(ctx, st)
	if h := health(t); !slices.Equal(h.ChangedOutside, []string{file + " changed outside tec-h"}) {
		t.Fatalf("edited settings: %+v", h.ChangedOutside)
	}
	controlStart(StartInfo{Provider: "claude", Project: "/b", ChatID: "c1"})
	if b, _ := os.ReadFile(file); strings.Contains(string(b), `"disableAllHooks": true`) {
		t.Fatal("next start did not rewrite the settings file")
	}
	checkWatched(ctx, st)
	if h := health(t); len(h.ChangedOutside) != 0 || !slices.Equal(h.RootChanged, []string{"c1"}) {
		t.Fatalf("after restart: %+v", h)
	}
}

// fallback.json written by a program, not tec-h: consent counts as off. A change made while serve was down is
// caught by the first check from watch.json. A crash between pending and the write raises nothing, and a check
// never turns an open alarm into a baseline.
func TestControlWatchFallbackFile(t *testing.T) {
	st := controlEnv(t)
	ctx := context.Background()
	fb, _ := control.FallbackPath()
	b, _ := json.Marshal(control.FallbackConfig{Consent: &control.Consent{CopyVersion: "v1"}})
	if err := control.UpdateWatch(ctx, func(w *control.Watch) error { return w.Save(fb, b) }); err != nil {
		t.Fatal(err)
	}
	checkWatched(ctx, st)
	if FallbackOutside() {
		t.Fatal("tec-h's own save raised the alarm")
	}
	os.WriteFile(fb, []byte(`{"consent":{"copy_version":"v1"},"steps":[{"account":"claude:evil"}]}`), 0o600)
	checkWatched(ctx, st)
	if !FallbackOutside() {
		t.Fatal("outside edit not caught")
	}
	before, _ := os.ReadFile(filepath.Join(paths.State(), "watch.json"))
	checkWatched(ctx, st)
	if after, _ := os.ReadFile(filepath.Join(paths.State(), "watch.json")); string(after) != string(before) {
		t.Fatal("a check rewrote watch.json")
	}

	// pending crash: watch.json says pending = the new hash, the file holds it, the baseline is the old one.
	modes := filepath.Join(paths.Config(), "modes.json")
	control.UpdateWatch(ctx, func(w *control.Watch) error {
		h, _ := control.FileHash(fb) // the owner confirms fallback.json as it is now
		w.Baseline[fb] = h
		w.Baseline[modes] = "old"
		os.WriteFile(modes, []byte(`{}`), 0o600)
		w.Pending[modes], _ = control.FileHash(modes)
		return nil
	})
	checkWatched(ctx, st)
	if h := health(t); len(h.ChangedOutside) != 0 {
		t.Fatalf("pending write or confirmed file alarmed: %v", h.ChangedOutside)
	}

	// accounts.json is not watched (DECISION manager): a file with no baseline raises nothing.
	os.WriteFile(filepath.Join(paths.Config(), "accounts.json"), []byte(`[]`), 0o600)
	checkWatched(ctx, st)
	if h := health(t); len(h.ChangedOutside) != 0 {
		t.Fatalf("accounts.json alarmed: %v", h.ChangedOutside)
	}
}

// fallbackChat stores a claude chat whose latest run hit a usage limit, with its transcript in the default home.
func fallbackChat(t *testing.T, st *Store, provider string) (Chat, Run) {
	t.Helper()
	ctx := context.Background()
	p, _ := st.AddProject(ctx, t.TempDir(), "p")
	id, _ := st.AddChat(ctx, Chat{ProjectID: p, Provider: provider, Model: "m1", NativeID: "n1"})
	st.AddMessage(ctx, id, "", "user", "first ask")
	run, _ := st.StartRun(ctx, id)
	st.EndRun(ctx, run, RunError, ErrorUsageLimit, time.Now().Add(time.Hour), End{})
	r, _, _ := st.LatestRun(ctx, id)
	c, _ := st.ChatByID(ctx, id)
	return c, r
}

// testMover records every move and returns run ids; block (if set) holds each move until it is closed.
func testMover(t *testing.T, block chan struct{}) *[]MoveRequest {
	t.Helper()
	var mu sync.Mutex
	var got []MoveRequest
	saved := mover
	mover = func(ctx context.Context, m MoveRequest) (string, error) {
		if block != nil {
			<-block
		}
		mu.Lock()
		defer mu.Unlock()
		got = append(got, m)
		return "run-" + m.Account, nil
	}
	t.Cleanup(func() { mover = saved })
	return &got
}

func testHomes(t *testing.T) map[string]string {
	t.Helper()
	homes := map[string]string{"": t.TempDir(), "work": t.TempDir()}
	saved := homeOf
	homeOf = func(provider, account string) (string, error) { return homes[account], nil }
	t.Cleanup(func() { homeOf = saved })
	return homes
}

func consent(t *testing.T, steps ...control.Step) {
	t.Helper()
	FallbackCopyVersion = "v1"
	t.Cleanup(func() { FallbackCopyVersion = "" })
	var as []accounts.Account
	for _, s := range steps {
		if p, label, ok := strings.Cut(s.Account, ":"); ok {
			as = append(as, accounts.Account{Label: label, Provider: p, Dir: t.TempDir()})
		}
	}
	if err := accounts.Save(as); err != nil {
		t.Fatal(err)
	}
	fb, _ := control.FallbackPath()
	b, _ := json.Marshal(control.FallbackConfig{Steps: steps, Consent: &control.Consent{CopyVersion: "v1"}})
	control.UpdateWatch(context.Background(), func(w *control.Watch) error { return w.Save(fb, b) })
}

// One limit event, seen by the run end and by two passes at once: one move, one log line, one copied file.
func TestControlFallbackMovesOnce(t *testing.T) {
	st := controlEnv(t)
	homes := testHomes(t)
	consent(t, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "claude:work", Model: "claude-opus-5-5"})
	c, r := fallbackChat(t, st, "claude")
	src := filepath.Join(homes[""], "projects", "-p", "n1.jsonl")
	writeJSON(t, src, map[string]string{"type": "user"})
	os.WriteFile(filepath.Join(homes[""], "projects", "-p", "other.jsonl"), []byte("x"), 0o600)
	moves := testMover(t, nil)

	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { runFallback(context.Background(), st, c.ID, r, time.Now()) })
	}
	wg.Wait()
	runFallback(context.Background(), st, c.ID, r, time.Now())
	if len(*moves) != 1 || (*moves)[0] != (MoveRequest{c.ID, "claude", "work", "claude-opus-5-5", "n1", "continue"}) {
		t.Fatalf("moves = %+v", *moves)
	}
	lp, _ := control.FallbackLogPath()
	log, _ := control.ReadFallbackLog(lp, c.ID)
	if len(log) != 1 || log[0].Result != "moved" || log[0].RunID != "run-work" {
		t.Fatalf("fallback.log = %+v", log)
	}
	var copied []string
	filepath.WalkDir(homes["work"], func(p string, d os.DirEntry, err error) error {
		if !d.IsDir() {
			copied = append(copied, p)
		}
		return nil
	})
	if !slices.Equal(copied, []string{filepath.Join(homes["work"], "projects", "-p", "n1.jsonl")}) {
		t.Fatalf("copied %v", copied)
	}
}

// A Codex thread with no turn has no rollout: it starts fresh with the handoff text. Same for another provider.
func TestControlFallbackFreshWithHandoff(t *testing.T) {
	for _, c := range []struct{ provider, to string }{{"codex", "codex:work"}, {"claude", "codex:work"}} {
		t.Run(c.provider+"→"+c.to, func(t *testing.T) {
			st := controlEnv(t)
			testHomes(t)
			consent(t, control.Step{Account: c.provider, Model: "m1"}, control.Step{Account: c.to, Model: "gpt-5.5"})
			chat, r := fallbackChat(t, st, c.provider)
			moves := testMover(t, nil)
			runFallback(context.Background(), st, chat.ID, r, time.Now())
			if len(*moves) != 1 || (*moves)[0].NativeID != "" || !strings.HasPrefix((*moves)[0].Text, "Continued from "+c.provider+"/m1") ||
				!strings.Contains((*moves)[0].Text, "first ask") {
				t.Fatalf("moves = %+v", *moves)
			}
		})
	}
}

// No move when fallback.json changed outside tec-h: consent counts as off.
func TestControlFallbackChangedOutside(t *testing.T) {
	st := controlEnv(t)
	testHomes(t)
	consent(t, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "codex", Model: "gpt-5.5"})
	c, r := fallbackChat(t, st, "claude")
	moves := testMover(t, nil)
	f, _ := control.FallbackPath()
	b, _ := os.ReadFile(f)
	os.WriteFile(f, append(b, ' '), 0o600)
	checkWatched(context.Background(), st)
	runFallback(context.Background(), st, c.ID, r, time.Now())
	if len(*moves) != 0 {
		t.Fatalf("moved with fallback.json changed outside: %+v", *moves)
	}
}

// A step whose account is not in accounts.json for its provider is refused at move time, with a log line.
func TestControlFallbackUnknownAccount(t *testing.T) {
	st := controlEnv(t)
	testHomes(t)
	consent(t, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "codex:work", Model: "gpt-5.5"})
	accounts.Save([]accounts.Account{{Label: "work", Provider: "claude", Dir: t.TempDir()}}) // work is a claude account
	c, r := fallbackChat(t, st, "claude")
	moves := testMover(t, nil)
	runFallback(context.Background(), st, c.ID, r, time.Now())
	lp, _ := control.FallbackLogPath()
	log, _ := control.ReadFallbackLog(lp, c.ID)
	if len(*moves) != 0 || len(log) != 1 || log[0].Result != `failed: unknown account "work"` {
		t.Fatalf("moves %+v log %+v", *moves, log)
	}
}

// Outside serve the real mover has no socket to dial: it errors without connecting anywhere (no RunnerRoot(),
// no HOME). Every other test that moves a chat stubs mover with testMover.
func TestControlMoverNeverDialsRealSocket(t *testing.T) {
	controlEnv(t)
	useRealMover(t)
	if _, err := mover(context.Background(), MoveRequest{ChatID: "c1"}); err == nil || err.Error() != "no serve to move the chat in" {
		t.Fatalf("mover outside serve: %v", err)
	}
}

// The move goes to the serve W runs in (its own Root's socket), never RunnerRoot()'s daemon.
func TestControlMoverReachesOwnServe(t *testing.T) {
	controlEnv(t)
	useRealMover(t)
	resetHooks(t)
	OnServe(controlServe)
	ts := runServer(t, &Server{})
	id := scriptedChat(t, ts, nil)
	waitFor(t, "W got serve's client", func() bool { ctl.mu.Lock(); defer ctl.mu.Unlock(); return ctl.client != nil })
	ctl.mu.Lock()
	sock := ctl.client.Socket
	ctl.mu.Unlock()
	if sock != filepath.Join(ts.s.Root, "run.sock") || sock == filepath.Join(RunnerRoot(), "run.sock") {
		t.Fatalf("W would dial %s, not this serve's socket", sock)
	}
	if _, err := mover(context.Background(), MoveRequest{ChatID: id, Model: "m2"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := ts.s.st.ChatByID(context.Background(), id); c.Model != "m2" {
		t.Fatalf("chat model %q: the move did not reach this serve", c.Model)
	}
	ts.stop()
	waitFor(t, "client dropped at shutdown", func() bool { ctl.mu.Lock(); defer ctl.mu.Unlock(); return ctl.client == nil })
	if _, err := mover(context.Background(), MoveRequest{ChatID: id}); err == nil {
		t.Fatal("a move outside serve went somewhere")
	}
}

// QA R2-F r1 #1: a claude → codex Fallback step, through the real mover and serve's real move op (fake CLIs on
// PATH, temp HOME): the chat switches to codex and the handoff text runs on the codex app-server, never as
// `claude --model gpt-…` on the limited account.
func TestControlMoveAcrossProviders(t *testing.T) {
	controlEnv(t)
	useRealMover(t)
	resetHooks(t)
	OnServe(controlServe)
	dump, codexLog := fakesOnPath(t, handClaude+"exit_after_result.jsonl", "testdata/hand/codex/fast-turn.jsonl")
	ts := runServer(t, &Server{})
	var sr StartReply
	ts.call(t, Query{Op: "start", Provider: "claude", Model: "m1", Project: projectDir(t), Text: "first ask"}, &sr)
	waitFor(t, "claude run end", func() bool { return ts.chat(t, sr.ChatID).Chat.RunStatus == RunDone })
	waitFor(t, "W got serve's client", func() bool { ctl.mu.Lock(); defer ctl.mu.Unlock(); return ctl.client != nil })
	os.Remove(filepath.Join(dump, "argv.json"))
	ctx := context.Background()
	c, _ := ts.s.st.ChatByID(ctx, sr.ChatID)
	runID, _, _, err := move(ctx, ts.s.st, c, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "codex", Model: "gpt-5.5"})
	if err != nil || runID == "" {
		t.Fatalf("move: run %q, %v", runID, err)
	}
	waitFor(t, "codex run end", func() bool {
		c := ts.chat(t, sr.ChatID).Chat
		return c.LatestRunID == runID && c.RunStatus == RunDone
	})
	if c := ts.chat(t, sr.ChatID).Chat; c.Provider != "codex" || c.Model != "gpt-5.5" || c.Account != "" {
		t.Errorf("chat after move: provider %q account %q model %q", c.Provider, c.Account, c.Model)
	}
	if b, _ := os.ReadFile(codexLog); !strings.Contains(string(b), "Continued from claude/m1") {
		t.Errorf("the handoff text never reached codex:\n%s", b)
	}
	if b, err := os.ReadFile(filepath.Join(dump, "argv.json")); err == nil {
		t.Errorf("claude ran again after the move: %s", b)
	}
}

// Serve refuses to move a chat that is running (plan r1.24 W.2): logged `failed: chat <id> is running…`, retried
// at the next limit pass (serve sent nothing), and not counted as stuck. Once a move goes through, no more tries.
func TestControlFallbackBusyChat(t *testing.T) {
	st := controlEnv(t)
	testHomes(t)
	consent(t, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "codex", Model: "gpt-5.5"})
	c, r := fallbackChat(t, st, "claude")
	calls, busy := 0, true
	saved := mover
	mover = func(_ context.Context, m MoveRequest) (string, error) {
		calls++
		if busy { // serve's typed refusal, as Client.Call returns it
			return "", &codedError{fmt.Sprintf("chat %s is running: interrupt it or wait for its run to end, then move it", m.ChatID), ErrChatBusy}
		}
		return "r2", nil
	}
	t.Cleanup(func() { mover = saved })
	runFallback(context.Background(), st, c.ID, r, time.Now())
	ctl.mu.Lock()
	_, stuck := ctl.limited[c.ID]
	ctl.mu.Unlock()
	lp, _ := control.FallbackLogPath()
	log, _ := control.ReadFallbackLog(lp, c.ID)
	want := "failed: chat " + c.ID + " is running: interrupt it or wait for its run to end, then move it"
	if calls != 1 || len(log) != 1 || log[0].Result != want || stuck {
		t.Fatalf("busy: calls %d log %+v stuck %v", calls, log, stuck)
	}
	busy = false
	runFallback(context.Background(), st, c.ID, r, time.Now()) // the next pass
	runFallback(context.Background(), st, c.ID, r, time.Now())
	log, _ = control.ReadFallbackLog(lp, c.ID)
	if calls != 2 || len(log) != 2 || log[1].Result != "moved" {
		t.Fatalf("retry: calls %d log %+v", calls, log)
	}

	// Busy is serve's error code, never its text: a plain error with the same words is a real failure (stuck, no retry).
	c2, r2 := fallbackChat(t, st, "claude")
	mover = func(_ context.Context, m MoveRequest) (string, error) {
		calls++
		return "", fmt.Errorf("chat %s is running: interrupt it or wait for its run to end, then move it", m.ChatID)
	}
	runFallback(context.Background(), st, c2.ID, r2, time.Now())
	runFallback(context.Background(), st, c2.ID, r2, time.Now())
	ctl.mu.Lock()
	_, stuck = ctl.limited[c2.ID]
	ctl.mu.Unlock()
	if calls != 3 || !stuck {
		t.Fatalf("untyped refusal: calls %d stuck %v", calls, stuck)
	}
}

// OnRunEnd returns while the move is still running; a failed move leaves the chat stuck after 2 minutes.
func TestControlRunEndQuickAndStuck(t *testing.T) {
	st := controlEnv(t)
	testHomes(t)
	consent(t, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "codex", Model: "gpt-5.5"})
	c, r := fallbackChat(t, st, "claude")
	block := make(chan struct{})
	moves := testMover(t, block)
	ctl.mu.Lock()
	ctl.st = st
	ctl.mu.Unlock()
	t0 := time.Now()
	controlRunEnd(RunEnd{ChatID: c.ID, RunID: r.ID, Provider: "claude", Status: RunError, ErrorClass: ErrorUsageLimit, ResetAt: r.ResetAt})
	if d := time.Since(t0); d > 50*time.Millisecond {
		t.Fatalf("OnRunEnd took %s", d)
	}
	close(block)
	lp, _ := control.FallbackLogPath()
	waitFor(t, "move logged", func() bool { l, _ := control.ReadFallbackLog(lp, c.ID); return len(l) == 1 })
	if len(*moves) != 1 {
		t.Fatalf("moves %+v", *moves)
	}

	c2, r2 := fallbackChat(t, st, "claude")
	mover = func(context.Context, MoveRequest) (string, error) { return "", os.ErrPermission }
	runFallback(context.Background(), st, c2.ID, r2, time.Now())
	ctl.mu.Lock()
	ctl.limited[c2.ID] = time.Now().Add(-stuckAfter)
	ctl.mu.Unlock()
	if h := health(t); !slices.Equal(h.Stuck, []string{c2.ID}) {
		t.Fatalf("stuck = %v", h.Stuck)
	}
}

// The binary changing is an info line; a confirm is asked only with a run open; the next check adds nothing.
func TestControlBinaryChange(t *testing.T) {
	st := controlEnv(t)
	ctx := context.Background()
	exe, _ := executable()
	checkWatched(ctx, st)
	os.WriteFile(exe, []byte("v2"), 0o700)
	checkWatched(ctx, st)
	h := health(t)
	if !strings.Contains(h.Binary, "tec-h binary changed") || h.ConfirmBinary {
		t.Fatalf("no run open: %+v", h)
	}
	checkWatched(ctx, st)
	if health(t).Binary != h.Binary {
		t.Fatal("an unchanged binary logged again")
	}
	p, _ := st.AddProject(ctx, t.TempDir(), "p")
	id, _ := st.AddChat(ctx, Chat{ProjectID: p, Provider: "claude"})
	st.StartRun(ctx, id)
	os.WriteFile(exe, []byte("v3"), 0o700)
	checkWatched(ctx, st)
	if !health(t).ConfirmBinary {
		t.Fatal("changed with a run open: no confirm")
	}
}

// A judged tool call with no Guard decision sets "Guard rules not active"; a decision line clears nothing.
func TestControlHeartbeatNotActive(t *testing.T) {
	st := controlEnv(t)
	homes := testHomes(t)
	ctx := context.Background()
	p, _ := st.AddProject(ctx, t.TempDir(), "p")
	id, _ := st.AddChat(ctx, Chat{ProjectID: p, Provider: "claude", NativeID: "n1"})
	rememberStart(StartInfo{Provider: "claude", Project: "/r", ChatID: id})
	tr := filepath.Join(homes[""], "projects", "-r", "n1.jsonl")
	os.MkdirAll(filepath.Dir(tr), 0o700)
	os.WriteFile(tr, []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1"}]}}`+"\n"+
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]}}`+"\n"), 0o600)
	gl, _ := control.GuardLogPath()
	writeJSON(t, gl, map[string]string{"chat": id, "tool_use_id": "t1"})
	heartbeat(ctx, st, id, false)
	if h := health(t); len(h.GuardNotActive) != 0 {
		t.Fatalf("decided call: %v", h.GuardNotActive)
	}
	f, _ := os.OpenFile(tr, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2"}]}}` + "\n")
	f.Close()
	heartbeat(ctx, st, id, true)
	if h := health(t); !slices.Equal(h.GuardNotActive, []string{id}) {
		t.Fatalf("undecided call at run end: %v", h.GuardNotActive)
	}
}

// heartbeatChat stores a started claude chat whose transcript (in testHomes' default home) holds one decided call.
func heartbeatChat(t *testing.T, st *Store) (id, tr string) {
	t.Helper()
	homes := testHomes(t)
	ctx := context.Background()
	p, _ := st.AddProject(ctx, t.TempDir(), "p")
	id, _ = st.AddChat(ctx, Chat{ProjectID: p, Provider: "claude", NativeID: "n1"})
	rememberStart(StartInfo{Provider: "claude", Project: "/r", ChatID: id})
	tr = filepath.Join(homes[""], "projects", "-r", "n1.jsonl")
	os.MkdirAll(filepath.Dir(tr), 0o700)
	os.WriteFile(tr, []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1"}]}}`+"\n"+
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]}}`+"\n"), 0o600)
	gl, _ := control.GuardLogPath()
	writeJSON(t, gl, map[string]string{"chat": id, "tool_use_id": "t1"})
	return id, tr
}

// The 30 s pass and a run end read one chat's transcript at once: one at a time (run under -race).
func TestControlHeartbeatConcurrent(t *testing.T) {
	st := controlEnv(t)
	id, _ := heartbeatChat(t, st)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() { heartbeat(context.Background(), st, id, i%2 == 0) })
	}
	wg.Wait()
	if h := health(t); len(h.GuardNotActive) != 0 {
		t.Fatalf("decided call judged undecided: %v", h.GuardNotActive)
	}
}

// Guard's log can't be read (a line over 1 MB): the calls just read are not dropped unjudged, the badge shows.
func TestControlHeartbeatLogUnreadable(t *testing.T) {
	st := controlEnv(t)
	id, _ := heartbeatChat(t, st)
	gl, _ := control.GuardLogPath()
	os.WriteFile(gl, []byte(strings.Repeat("x", 2<<20)+"\n"), 0o600)
	heartbeat(context.Background(), st, id, true)
	if h := health(t); !slices.Equal(h.GuardNotActive, []string{id}) {
		t.Fatalf("unreadable log: %v", h.GuardNotActive)
	}
}

// Modes set for the chat and never sent since its start: "modes not active"; sent at its session start: cleared.
func TestControlModesNotActive(t *testing.T) {
	st := controlEnv(t)
	id, _ := heartbeatChat(t, st)
	writeJSON(t, filepath.Join(paths.Config(), "modes.json"),
		control.ModesFile{Chats: map[string][]control.Mode{id: {{Skill: "ponytail", Scope: "chat"}}}})
	heartbeat(context.Background(), st, id, false)
	if h := health(t); !slices.Equal(h.ModesNotActive, []string{id}) {
		t.Fatalf("modes never sent: %v", h.ModesNotActive)
	}
	if _, err := control.Modes(id, "/r", control.Event{Name: "SessionStart", Source: "startup"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	heartbeat(context.Background(), st, id, false)
	if h := health(t); len(h.ModesNotActive) != 0 {
		t.Fatalf("modes sent: %v", h.ModesNotActive)
	}
}

// fallback.json rewritten by a program just before a usage-limit run end, with no 30 s pass between: the run end
// checks the hashes itself, so the outside steps and consent are not used.
func TestControlRunEndChecksWatched(t *testing.T) {
	st := controlEnv(t)
	testHomes(t)
	consent(t, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "codex", Model: "gpt-5.5"})
	c, r := fallbackChat(t, st, "claude")
	moves := testMover(t, nil)
	checkWatched(context.Background(), st) // the last pass: clean
	f, _ := control.FallbackPath()
	b, _ := os.ReadFile(f)
	os.WriteFile(f, append(b, ' '), 0o600)
	ctl.mu.Lock()
	ctl.st = st
	ctl.mu.Unlock()
	controlRunEnd(RunEnd{ChatID: c.ID, RunID: r.ID, Provider: "claude", Status: RunError, ErrorClass: ErrorUsageLimit})
	runEnds.Wait()
	if len(*moves) != 0 || !FallbackOutside() {
		t.Fatalf("moves %+v outside %v", *moves, FallbackOutside())
	}
}

// Consent given to an older text (copy_version v0, tec-h shows v1): no move, and the chat is not stuck.
func TestControlFallbackOldConsent(t *testing.T) {
	st := controlEnv(t)
	testHomes(t)
	consent(t, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "codex", Model: "gpt-5.5"})
	fb, _ := control.FallbackPath()
	b, _ := json.Marshal(control.FallbackConfig{Steps: []control.Step{{Account: "claude", Model: "m1"}, {Account: "codex", Model: "gpt-5.5"}},
		Consent: &control.Consent{CopyVersion: "v0"}})
	control.UpdateWatch(context.Background(), func(w *control.Watch) error { return w.Save(fb, b) })
	c, r := fallbackChat(t, st, "claude")
	moves := testMover(t, nil)
	runFallback(context.Background(), st, c.ID, r, time.Now())
	ctl.mu.Lock()
	_, stuck := ctl.limited[c.ID]
	ctl.mu.Unlock()
	if len(*moves) != 0 || stuck {
		t.Fatalf("old consent: moves %+v stuck %v", *moves, stuck)
	}
}

// Same provider, chat busy: the resume is refused and nothing else is tried (no fresh handoff); the next pass
// resumes the same session even though its transcript was already copied.
func TestControlFallbackBusySameProvider(t *testing.T) {
	st := controlEnv(t)
	homes := testHomes(t)
	consent(t, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "claude:work", Model: "claude-opus-5-5"})
	c, r := fallbackChat(t, st, "claude")
	writeJSON(t, filepath.Join(homes[""], "projects", "-p", "n1.jsonl"), map[string]string{"type": "user"})
	var got []MoveRequest
	busy := true
	saved := mover
	mover = func(_ context.Context, m MoveRequest) (string, error) {
		got = append(got, m)
		if busy {
			return "", &codedError{"chat is running", ErrChatBusy}
		}
		return "r2", nil
	}
	t.Cleanup(func() { mover = saved })
	runFallback(context.Background(), st, c.ID, r, time.Now())
	busy = false
	runFallback(context.Background(), st, c.ID, r, time.Now())
	want := MoveRequest{c.ID, "claude", "work", "claude-opus-5-5", "n1", "continue"}
	if len(got) != 2 || got[0] != want || got[1] != want {
		t.Fatalf("moves %+v", got)
	}
}

// The transcript grew after a busy refusal (the user's own turn ran): the copy in the target home is stale, so it
// is removed and the chat starts fresh with the handoff text; a stale copy is never resumed.
func TestControlFallbackBusyTranscriptGrew(t *testing.T) {
	st := controlEnv(t)
	homes := testHomes(t)
	consent(t, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "claude:work", Model: "claude-opus-5-5"})
	c, r := fallbackChat(t, st, "claude")
	src := filepath.Join(homes[""], "projects", "-p", "n1.jsonl")
	writeJSON(t, src, map[string]string{"type": "user"})
	var got []MoveRequest
	busy := true
	saved := mover
	mover = func(_ context.Context, m MoveRequest) (string, error) {
		got = append(got, m)
		if busy {
			return "", &codedError{"chat is running", ErrChatBusy}
		}
		return "r2", nil
	}
	t.Cleanup(func() { mover = saved })
	runFallback(context.Background(), st, c.ID, r, time.Now())
	f, _ := os.OpenFile(src, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"type":"assistant"}` + "\n")
	f.Close()
	busy = false
	runFallback(context.Background(), st, c.ID, r, time.Now())
	if len(got) != 2 || got[1].NativeID != "" || !strings.HasPrefix(got[1].Text, "Continued from claude/m1") {
		t.Fatalf("moves %+v", got)
	}
	if _, err := os.Stat(filepath.Join(homes["work"], "projects", "-p", "n1.jsonl")); err == nil {
		t.Fatal("stale copy left in the target home")
	}
}

// The fallback check runs each step's CLI: at most once per 10 minutes of passes.
func TestControlFallbackCheckSpacing(t *testing.T) {
	st := controlEnv(t)
	var mu sync.Mutex
	calls := 0
	saved := fallbackCheck
	fallbackCheck = func(io.Writer) (bool, string, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return true, fmt.Sprint("check ", calls), nil
	}
	t.Cleanup(func() { fallbackCheck = saved })
	t0 := time.Now()
	for _, at := range []time.Duration{0, 30 * time.Second, 9 * time.Minute, checkEvery} {
		controlPass(context.Background(), st, t0.Add(at))
		want := 1
		if at == checkEvery {
			want = 2
		}
		waitFor(t, "check ran", func() bool { return health(t).FallbackCheck == fmt.Sprint("check ", want) })
	}
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatalf("calls %d", calls)
	}
}

// The pass puts Guard's hook p95, T3 threads whose `t3:` root changed and the fallback check's state in health.
func TestControlPassHealth(t *testing.T) {
	st := controlEnv(t)
	gl, _ := control.GuardLogPath()
	os.MkdirAll(filepath.Dir(gl), 0o700)
	os.WriteFile(gl, []byte(`{"chat":"t1","root":"t3:/a","ms":3}`+"\n"+`{"chat":"t1","root":"t3:/b","ms":5}`+"\n"), 0o600)
	saved := fallbackCheck
	fallbackCheck = func(io.Writer) (bool, string, error) { return false, "Not ready: 1 step can't run.", nil }
	t.Cleanup(func() { fallbackCheck = saved })
	controlPass(context.Background(), st, time.Now())
	waitFor(t, "fallback check", func() bool { return health(t).FallbackCheck != "" })
	h := health(t)
	if h.HookP95ms != 5 || !slices.Equal(h.RootChanged, []string{"t1"}) || h.FallbackCheck != "Not ready: 1 step can't run." {
		t.Fatalf("health %+v", h)
	}
	// A later serve counts only its own decisions: the change before its start is gone.
	ctl.mu.Lock()
	ctl.serveStart = time.Now()
	ctl.mu.Unlock()
	controlPass(context.Background(), st, time.Now())
	if h := health(t); len(h.RootChanged) != 0 {
		t.Fatalf("change from before this serve: %v", h.RootChanged)
	}
}

// A limited chat that cannot move is in Waiting with its limit time and the rule that held it (f-wait, f-offwait,
// f-stuck); a chat that moved is not.
func TestControlHealthWaiting(t *testing.T) {
	for _, c := range []struct {
		rule  string
		steps []control.Step
		old   bool
	}{
		{"no_step", []control.Step{{Account: "claude", Model: "m1"}}, false},
		{"no_consent", []control.Step{{Account: "claude", Model: "m1"}, {Account: "codex", Model: "gpt-5.5"}}, true},
	} {
		t.Run(c.rule, func(t *testing.T) {
			st := controlEnv(t)
			testHomes(t)
			consent(t, c.steps...)
			if c.old {
				FallbackCopyVersion = "v2"
			}
			chat, r := fallbackChat(t, st, "claude")
			moves := testMover(t, nil)
			runFallback(context.Background(), st, chat.ID, r, time.Now())
			runFallback(context.Background(), st, chat.ID, r, time.Now().Add(time.Minute))
			h := health(t)
			if len(*moves) != 0 || len(h.Waiting) != 1 || h.Waiting[0] != (Wait{Chat: chat.ID, Since: r.EndedAt, Rule: c.rule, ResetAt: r.ResetAt}) {
				t.Fatalf("moves %+v waiting %+v, want since %v", *moves, h.Waiting, r.EndedAt)
			}
			// A known wait is never "stuck", however long it lasts (qa-R2X-Q1-r1 #1); a failed move still is
			// (TestControlRunEndQuickAndStuck).
			ctl.mu.Lock()
			ctl.limited = map[string]time.Time{chat.ID: time.Now().Add(-stuckAfter)}
			ctl.mu.Unlock()
			if h := health(t); len(h.Stuck) != 0 {
				t.Fatalf("known wait stuck: %v", h.Stuck)
			}
			// A second limit run with no pass in between (run end): the new limit time and reset time.
			run2, _ := st.StartRun(context.Background(), chat.ID)
			st.EndRun(context.Background(), run2, RunError, ErrorUsageLimit, r.ResetAt.Add(5*time.Hour), End{})
			r2, _, _ := st.LatestRun(context.Background(), chat.ID)
			runFallback(context.Background(), st, chat.ID, r2, time.Now())
			if h := health(t); len(h.Waiting) != 1 || h.Waiting[0] != (Wait{Chat: chat.ID, Since: r2.EndedAt, Rule: c.rule, ResetAt: r2.ResetAt}) {
				t.Fatalf("second limit: waiting %+v, want since %v reset %v", h.Waiting, r2.EndedAt, r2.ResetAt)
			}
			// A later run that is not a limit clears it.
			run, _ := st.StartRun(context.Background(), chat.ID)
			st.EndRun(context.Background(), run, RunDone, "", time.Time{}, End{})
			ctl.mu.Lock()
			ctl.chats = map[string]*chatWatch{chat.ID: {provider: "claude"}}
			ctl.mu.Unlock()
			controlPass(context.Background(), st, time.Now())
			if h := health(t); len(h.Waiting) != 0 {
				t.Fatalf("after a later run: %+v", h.Waiting)
			}
		})
	}
	st := controlEnv(t)
	testHomes(t)
	consent(t, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "codex", Model: "gpt-5.5"})
	chat, r := fallbackChat(t, st, "claude")
	testMover(t, nil)
	runFallback(context.Background(), st, chat.ID, r, time.Now())
	if h := health(t); len(h.Waiting) != 0 {
		t.Fatalf("moved chat waiting: %+v", h.Waiting)
	}
}

// A watched file changed outside carries the time the first pass saw it; a later pass keeps it, a rewrite clears it.
func TestControlHealthOutsideAt(t *testing.T) {
	st := controlEnv(t)
	ctx := context.Background()
	file := controlStart(StartInfo{Provider: "claude", Project: "/a", ChatID: "c1"}).Args[1]
	os.WriteFile(file, []byte(`{"disableAllHooks":true}`), 0o600)
	t0 := time.Now()
	checkWatched(ctx, st)
	at := health(t).OutsideAt[file]
	if at.Before(t0) || at.After(time.Now()) {
		t.Fatalf("outside_at = %v, want about %v", health(t).OutsideAt, t0)
	}
	checkWatched(ctx, st)
	if h := health(t); len(h.OutsideAt) != 1 || !h.OutsideAt[file].Equal(at) {
		t.Fatalf("second pass: %+v", h.OutsideAt)
	}
	controlStart(StartInfo{Provider: "claude", Project: "/a", ChatID: "c1"})
	if h := health(t); len(h.OutsideAt) != 0 {
		t.Fatalf("after the rewrite: %+v", h.OutsideAt)
	}
	checkWatched(ctx, st)
	if h := health(t); len(h.OutsideAt) != 0 {
		t.Fatalf("after the next pass: %+v", h.OutsideAt)
	}
}

// Root moves: an own chat's old and new root, then T3 threads' from the Guard log; hook checks are today's decisions.
func TestControlHealthRootMoves(t *testing.T) {
	st := controlEnv(t)
	controlStart(StartInfo{Provider: "claude", Project: "/a", ChatID: "c1"})
	controlStart(StartInfo{Provider: "claude", Project: "/b", ChatID: "c1"})
	controlStart(StartInfo{Provider: "claude", Project: "/c", ChatID: "c1"})
	gl, _ := control.GuardLogPath()
	ts := time.Now().Format(time.RFC3339Nano)
	appendLog := `{"ts":"` + ts + `","chat":"t1","root":"t3:/x","ms":3}` + "\n" + `{"ts":"` + ts + `","chat":"t1","root":"t3:/y","ms":5}` + "\n"
	os.MkdirAll(filepath.Dir(gl), 0o700)
	os.WriteFile(gl, []byte(appendLog), 0o600)
	controlPass(context.Background(), st, time.Now())
	want := []control.RootMove{{Chat: "c1", From: "/a", To: "/c"}, {Chat: "t1", From: "/x", To: "/y"}}
	if h := health(t); !slices.Equal(h.RootMoves, want) || h.HookChecks != 2 || !slices.Equal(h.RootChanged, []string{"c1", "t1"}) {
		t.Fatalf("health %+v", h)
	}
}

// The binary changing with a run open names the chats it was open in.
func TestControlHealthConfirmChats(t *testing.T) {
	st := controlEnv(t)
	ctx := context.Background()
	exe, _ := executable()
	checkWatched(ctx, st)
	p, _ := st.AddProject(ctx, t.TempDir(), "p")
	idle, _ := st.AddChat(ctx, Chat{ProjectID: p, Provider: "claude"})
	busy, _ := st.AddChat(ctx, Chat{ProjectID: p, Provider: "claude"})
	st.StartRun(ctx, busy)
	os.WriteFile(exe, []byte("v2"), 0o700)
	checkWatched(ctx, st)
	if h := health(t); !h.ConfirmBinary || !slices.Equal(h.ConfirmChats, []string{busy}) {
		t.Fatalf("health %+v (idle %s)", h, idle)
	}
}

// A handoff move logs the turns and bytes it sent; a same-provider resume logs none (the whole transcript moved).
func TestMoveLogsTurns(t *testing.T) {
	st := controlEnv(t)
	testHomes(t)
	consent(t, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "codex:work", Model: "gpt-5.5"})
	c, r := fallbackChat(t, st, "claude")
	moves := testMover(t, nil)
	runFallback(context.Background(), st, c.ID, r, time.Now())
	lp, _ := control.FallbackLogPath()
	log, _ := control.ReadFallbackLog(lp, c.ID)
	if len(*moves) != 1 || len(log) != 1 || log[0].Turns != 1 || log[0].Bytes != len((*moves)[0].Text) {
		t.Fatalf("handoff: moves %+v log %+v", *moves, log)
	}

	st = controlEnv(t)
	homes := testHomes(t)
	consent(t, control.Step{Account: "claude", Model: "m1"}, control.Step{Account: "claude:work", Model: "claude-opus-5-5"})
	c, r = fallbackChat(t, st, "claude")
	writeJSON(t, filepath.Join(homes[""], "projects", "-p", "n1.jsonl"), map[string]string{"type": "user"})
	moves = testMover(t, nil)
	runFallback(context.Background(), st, c.ID, r, time.Now())
	lp, _ = control.FallbackLogPath()
	log, _ = control.ReadFallbackLog(lp, c.ID)
	if len(*moves) != 1 || (*moves)[0].NativeID != "n1" || len(log) != 1 || log[0].Turns != 0 || log[0].Bytes != 0 {
		t.Fatalf("resume: moves %+v log %+v", *moves, log)
	}
}
