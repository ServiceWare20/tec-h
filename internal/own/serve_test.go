package own

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/accounts"
	"github.com/ServiceWare20/tec-h/internal/own/codexproto"
)

// TestServeProcess is `tec-h serve` for the two-process tests: the test binary re-execs itself with
// TEC_H_TEST_SERVE_ROOT set.
func TestServeProcess(t *testing.T) {
	root := os.Getenv("TEC_H_TEST_SERVE_ROOT")
	if root == "" {
		return
	}
	if filepath.Base(os.Args[0]) == "t3c" { // as main's startNotes does when run through the alias // alias: t3c
		os.Stderr.WriteString("t3c is now tec-h; the alias goes away in v0.3\n") // alias: t3c
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if err := (&Server{Root: root}).Run(ctx); err != nil {
		os.Stderr.WriteString(err.Error() + "\n") // main's two lines: row, then fix
		if se, ok := errors.AsType[*ServeError](err); ok {
			os.Stderr.WriteString(se.Fix + "\n")
		}
		os.Exit(1)
	}
	os.Exit(0)
}

// resetHooks clears the package's hook lists for one test.
func resetHooks(t *testing.T) {
	t.Helper()
	hooks.mu.Lock()
	saved := hooks.hookLists
	hooks.hookLists = hookLists{}
	hooks.mu.Unlock()
	t.Cleanup(func() {
		hooks.mu.Lock()
		hooks.hookLists = saved
		hooks.mu.Unlock()
	})
}

type testServe struct {
	s    *Server
	c    *Client
	done chan error
	stop context.CancelFunc
}

// runServer starts s in-process on a fresh root and waits for its socket.
func runServer(t *testing.T, s *Server) *testServe {
	t.Helper()
	if s.Root == "" {
		s.Root = shortRoot(t)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ts := &testServe{s: s, c: &Client{Socket: filepath.Join(s.Root, "run.sock")}, done: make(chan error, 1), stop: cancel}
	go func() { ts.done <- s.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-ts.done })
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := ts.c.Health(context.Background()); err == nil {
			return ts
		}
		select {
		case err := <-ts.done:
			ts.done <- err
			t.Fatalf("serve ended: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("serve did not come up")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (ts *testServe) call(t *testing.T, q Query, out any) {
	t.Helper()
	if err := ts.c.Call(context.Background(), q, out); err != nil {
		t.Fatalf("%s: %v", q.Op, err)
	}
}

// waitFor polls f every 20 ms for up to 5 s.
func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !f(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// fakeClaudeAccount points the claude driver at the fake claude (claude_test.go) replaying fixture.
func fakeClaudeAccount(t *testing.T, fixture string) (accounts func(string, string) (Config, error), dump string) {
	t.Helper()
	dump = t.TempDir()
	abs, _ := filepath.Abs(fixture)
	t.Setenv(fakeFixtureEnv, abs)
	t.Setenv(fakeDumpEnv, dump)
	return func(provider, account string) (Config, error) {
		return Config{Account: account, Bin: os.Args[0]}, nil
	}, dump
}

func (ts *testServe) chat(t *testing.T, id string) ShowReply {
	t.Helper()
	var r ShowReply
	ts.call(t, Query{Op: "show", ChatID: id}, &r)
	return r
}

func projectDir(t *testing.T) string {
	t.Helper()
	d, _ := filepath.EvalSymlinks(t.TempDir())
	return d
}

// Two processes: a client starts serve on demand; a second serve refuses (lock); SIGTERM ends it and
// removes the socket. Hooks registered in the client process are never called.
func TestServeTwoProcessLock(t *testing.T) {
	resetHooks(t)
	var called atomic.Int32
	OnStart(func(StartInfo) StartExtras { called.Add(1); return StartExtras{} })
	OnServe(func(context.Context) { called.Add(1) })
	OnRunEnd(func(RunEnd) { called.Add(1) })
	RegisterHealth("client-side", func() any { called.Add(1); return 1 })
	KeepAlive(func() bool { called.Add(1); return false })

	root := shortRoot(t)
	t.Setenv("TEC_H_TEST_SERVE_ROOT", root)
	c := &Client{Socket: filepath.Join(root, "run.sock"), Cmd: []string{os.Args[0], "-test.run=^TestServeProcess$"}}
	if _, err := c.Health(context.Background()); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Health before start = %v, want ErrNotRunning (Health never starts serve)", err)
	}
	var l ListReply
	if err := c.Call(context.Background(), Query{Op: "list"}, &l); err != nil {
		t.Fatal(err)
	}
	h, err := c.Health(context.Background())
	if err != nil || h.PID == os.Getpid() || h.PID == 0 {
		t.Fatalf("health = %+v, %v", h, err)
	}
	t.Cleanup(func() { syscall.Kill(h.PID, syscall.SIGKILL) }) // nothing outlives a failed run
	if _, ok := h.Extras["client-side"]; ok || called.Load() != 0 {
		t.Fatalf("client-process hooks reached serve: extras %v, calls %d", h.Extras, called.Load())
	}

	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second) // no lock: fail, don't hang
	defer cancel()
	second := exec.CommandContext(sctx, os.Args[0], "-test.run=^TestServeProcess$")
	out, err := second.CombinedOutput()
	if second.ProcessState.ExitCode() != 1 || !strings.Contains(string(out), "tec-h serve is already running") {
		t.Fatalf("second serve: %v %s", err, out)
	}

	if err := syscall.Kill(h.PID, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "socket removed", func() bool { _, err := os.Stat(c.Socket); return errors.Is(err, os.ErrNotExist) })
	waitFor(t, "serve exit", func() bool { return syscall.Kill(h.PID, 0) != nil })
}

// A start error reaches the client as serve's own lines.
func TestClientStartError(t *testing.T) {
	root := shortRoot(t)
	os.MkdirAll(root, 0o700)
	os.Chmod(root, 0o755)
	t.Setenv("TEC_H_TEST_SERVE_ROOT", root)
	c := &Client{Socket: filepath.Join(root, "run.sock"), Cmd: []string{os.Args[0], "-test.run=^TestServeProcess$"}}
	err := c.Call(context.Background(), Query{Op: "list"}, nil)
	var se *ServeError
	if !errors.As(err, &se) || !strings.HasSuffix(se.Msg, "is open to other users (mode 0755)") {
		t.Fatalf("err = %#v", err)
	}
}

// Run through the t3c alias link, the client still starts the real binary, so the refusal row is Msg (a
// serve run as t3c would print the alias notice first).
func TestClientStartsRealBinary(t *testing.T) {
	root := shortRoot(t)
	os.MkdirAll(root, 0o700)
	os.Chmod(root, 0o755)
	t.Setenv("TEC_H_TEST_SERVE_ROOT", root)
	link := filepath.Join(t.TempDir(), "t3c") // alias: t3c
	if err := os.Symlink(os.Args[0], link); err != nil {
		t.Fatal(err)
	}
	cmd := serveCmd(link)
	if cmd[1] != "serve" {
		t.Fatalf("serveCmd = %q", cmd)
	}
	c := &Client{Socket: filepath.Join(root, "run.sock"), Cmd: []string{cmd[0], "-test.run=^TestServeProcess$"}}
	err := c.Call(context.Background(), Query{Op: "list"}, nil)
	var se *ServeError
	if !errors.As(err, &se) || !strings.HasSuffix(se.Msg, "is open to other users (mode 0755)") ||
		!strings.HasPrefix(se.Fix, "tec-h keeps its socket there") {
		t.Fatalf("err = %#v", err)
	}
}

func TestServeIdleExit(t *testing.T) {
	resetHooks(t)
	// 1 s, not less: under a loaded -race run serve must outlive runServer's first health check.
	ts := runServer(t, &Server{idleAfter: time.Second})
	select {
	case err := <-ts.done:
		ts.done <- err
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no idle exit")
	}
	if _, err := os.Stat(ts.c.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket left: %v", err)
	}
}

// DECISION 2026-12-13 (R2.T): no idle exit while any keep-alive is true.
func TestServeKeepAlive(t *testing.T) {
	resetHooks(t)
	var keep atomic.Bool
	keep.Store(true)
	KeepAlive(func() bool { return false })
	KeepAlive(keep.Load)
	ts := runServer(t, &Server{idleAfter: 100 * time.Millisecond})
	select {
	case err := <-ts.done:
		ts.done <- err
		t.Fatalf("serve exited under a true keep-alive: %v", err)
	case <-time.After(600 * time.Millisecond):
	}
	keep.Store(false)
	select {
	case err := <-ts.done:
		ts.done <- err
	case <-time.After(3 * time.Second):
		t.Fatal("no idle exit once the keep-alive is false")
	}
}

// DECISION 2026-12-13: every registration is kept; two OnServe both start and both stop with serve.
func TestServeOnServeAll(t *testing.T) {
	resetHooks(t)
	var started, stopped sync.WaitGroup
	started.Add(2)
	stopped.Add(2)
	for range 2 {
		OnServe(func(ctx context.Context) {
			started.Done()
			<-ctx.Done()
			stopped.Done()
		})
	}
	ts := runServer(t, &Server{})
	started.Wait()
	ts.stop()
	<-ts.done
	ts.done <- nil
	stopped.Wait()
}

func TestServeHealthJSON(t *testing.T) {
	resetHooks(t)
	RegisterHealth("r2", func() any { return map[string]int{"rules": 3} })
	ts := runServer(t, &Server{})
	conn, err := net.Dial("unix", ts.c.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write([]byte(`{"op":"health"}` + "\n"))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Result map[string]json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(line, &r); err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	for _, k := range []string{"pid", "uptime_s", "active_chats", "children", "stalled_runs", "last_error", "providers", "drivers", "store", "extras"} {
		if _, ok := r.Result[k]; !ok {
			t.Errorf("health has no %q: %s", k, line)
		}
	}
	if got := string(r.Result["extras"]); got != `{"r2":{"rules":3}}` {
		t.Errorf("extras = %s", got)
	}
	h, err := ts.c.Health(context.Background())
	if err != nil || h.Store.Version != len(migrations) || !slices.Contains(h.Providers, "claude") {
		t.Fatalf("health = %+v, %v", h, err)
	}
}

// Serve drops every agent marker and T3CODE_* from its env; the child gets only its own chat id. OnStart
// hooks run in order and their Args land after the fixed flags.
func TestServeEnvScrubAndStartArgs(t *testing.T) {
	resetHooks(t)
	t.Setenv("T3CODE_THREAD_ID", "x")
	t.Setenv("T3CODE_OTHER", "z")
	t.Setenv("TEC_H_CHAT_ID", "y")
	t.Setenv("CLAUDECODE", "1")
	var infos []StartInfo
	OnStart(func(i StartInfo) StartExtras {
		infos = append(infos, i)
		return StartExtras{Args: []string{"--settings", "/a"}}
	})
	OnStart(func(StartInfo) StartExtras { return StartExtras{Args: []string{"--b"}} })
	acc, dump := fakeClaudeAccount(t, handClaude+"exit_after_result.jsonl")
	ts := runServer(t, &Server{Accounts: acc})
	dir := projectDir(t)
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "claude", Project: dir, Model: "sonnet", Text: "hi"}, &st)
	waitFor(t, "run end", func() bool { return ts.chat(t, st.ChatID).Chat.RunStatus == RunDone })

	env := readLines(t, filepath.Join(dump, "env"))
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if k == "TEC_H_CHAT_ID" && v == st.ChatID {
			continue
		}
		if k == "CLAUDECODE" || k == "TEC_H_CHAT_ID" || strings.HasPrefix(k, "T3CODE_") {
			t.Errorf("child env has %s", kv)
		}
	}
	if !slices.Contains(env, "TEC_H_CHAT_ID="+st.ChatID) {
		t.Errorf("child env lacks its chat id")
	}
	var argv []string
	b, _ := os.ReadFile(filepath.Join(dump, "argv.json"))
	json.Unmarshal(b, &argv)
	if !slices.Equal(argv[len(argv)-3:], []string{"--settings", "/a", "--b"}) || !slices.Contains(argv, "--permission-prompt-tool=stdio") {
		t.Errorf("argv = %q", argv)
	}
	if want := (StartInfo{Provider: "claude", Project: dir, ChatID: st.ChatID}); len(infos) != 1 || infos[0] != want {
		t.Errorf("OnStart got %+v, want %+v", infos, want)
	}
}

// A child that dies mid-run: run error with child_exit, its exit code and last stderr line, no message
// row beyond the prompt, OnRunEnd once.
func TestServeChildExit(t *testing.T) {
	resetHooks(t)
	var ends []RunEnd
	var mu sync.Mutex
	OnRunEnd(func(e RunEnd) { mu.Lock(); ends = append(ends, e); mu.Unlock() })
	acc, _ := fakeClaudeAccount(t, handClaude+"crash.jsonl")
	ts := runServer(t, &Server{Accounts: acc})
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "claude", Project: projectDir(t), Text: "hi"}, &st)
	var r ShowReply
	waitFor(t, "run end", func() bool {
		r = ts.chat(t, st.ChatID)
		return r.Chat.RunStatus != RunRunning && r.Chat.RunStatus != ""
	})
	want := End{Reason: EndChildExit, ExitCode: 1, LastStderr: "fake claude: exit"}
	if r.Chat.RunStatus != RunError || r.Chat.End != want {
		t.Fatalf("chat = %+v, want error %+v", r.Chat, want)
	}
	if len(r.Messages) != 1 || r.Messages[0].Role != "user" {
		t.Fatalf("messages = %+v", r.Messages)
	}
	var l ListReply
	ts.call(t, Query{Op: "list", ProjectID: r.Chat.ProjectID}, &l)
	if len(l.Chats) != 1 || l.Chats[0].End != want {
		t.Fatalf("list = %+v", l.Chats)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ends) != 1 || ends[0].ChatID != st.ChatID || ends[0].Status != RunError || ends[0].End != want {
		t.Fatalf("OnRunEnd = %+v", ends)
	}
}

func TestServeStartRefusals(t *testing.T) {
	resetHooks(t)
	acc, _ := fakeClaudeAccount(t, handClaude+"exit_after_result.jsonl")
	ts := runServer(t, &Server{Accounts: acc})
	dir := projectDir(t)
	file := filepath.Join(dir, "f")
	os.WriteFile(file, nil, 0o600)
	for _, q := range []Query{
		{Provider: "claude", Project: dir, Model: "--dangerously-skip-permissions"},
		{Provider: "claude", Project: "rel/path"},
		{Provider: "claude", Project: "-x"},
		{Provider: "claude", Project: filepath.Join(dir, "missing")},
		{Provider: "claude", Project: file},
		{Provider: "nope", Project: dir},
	} {
		q.Op, q.Text = "start", "hi"
		if err := ts.c.Call(context.Background(), q, nil); err == nil {
			t.Errorf("start %+v accepted", q)
		}
	}

	link := filepath.Join(t.TempDir(), "link")
	os.Symlink(dir, link)
	os.Mkdir(filepath.Join(dir, "sub"), 0o700)
	var ids []string
	for _, p := range []string{dir, filepath.Join(dir, "sub", ".."), link} {
		var st StartReply
		ts.call(t, Query{Op: "start", Provider: "claude", Project: p, Text: "hi"}, &st)
		ids = append(ids, ts.chat(t, st.ChatID).Chat.ProjectID)
	}
	if ids[0] != ids[1] || ids[0] != ids[2] {
		t.Fatalf("project ids %v: a .. or link spelling made a new row", ids)
	}
	var l ListReply
	ts.call(t, Query{Op: "list"}, &l)
	if len(l.Projects) != 1 || l.Projects[0].Path != dir {
		t.Fatalf("projects = %+v", l.Projects)
	}
}

// A user interrupt ends the run with end_reason user; a silent run turns quiet past quietAfter.
func TestServeInterruptAndQuiet(t *testing.T) {
	resetHooks(t)
	acc, _ := fakeClaudeAccount(t, handClaude+"interrupt.jsonl")
	ts := runServer(t, &Server{Accounts: acc, quietAfter: 150 * time.Millisecond})
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "claude", Project: projectDir(t), Text: "hi"}, &st)
	live := func() LiveInfo {
		var m map[string]LiveInfo
		ts.call(t, Query{Op: "live", ChatIDs: []string{st.ChatID}}, &m)
		return m[st.ChatID]
	}
	waitFor(t, "assistant message", func() bool { return len(ts.chat(t, st.ChatID).Messages) == 2 })
	if l := live(); !l.Running || l.Quiet != 0 {
		t.Fatalf("live right after an event = %+v", l)
	}
	waitFor(t, "quiet", func() bool { return live().Quiet >= 150*time.Millisecond })
	var h ServeHealth
	ts.call(t, Query{Op: "health"}, &h)
	if h.StalledRuns != 1 || h.ActiveChats != 1 || h.Children != 1 {
		t.Fatalf("health = %+v", h)
	}

	ts.call(t, Query{Op: "interrupt", ChatID: st.ChatID}, nil)
	waitFor(t, "interrupted", func() bool { return ts.chat(t, st.ChatID).Chat.RunStatus == RunInterrupted })
	if e := ts.chat(t, st.ChatID).Chat.End; e != (End{Reason: EndUser}) {
		t.Fatalf("end = %+v", e)
	}
}

// A run left running by a dead serve is interrupted with end_reason restart at start.
func TestServeRestartMarksStale(t *testing.T) {
	resetHooks(t)
	root := shortRoot(t)
	checkRoot(root)
	st, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pid, _ := st.AddProject(ctx, "/p", "p")
	cid, _ := st.AddChat(ctx, Chat{ProjectID: pid, Provider: "claude"})
	st.StartRun(ctx, cid)
	st.Close()
	ts := runServer(t, &Server{Root: root})
	if c := ts.chat(t, cid).Chat; c.RunStatus != RunInterrupted || c.End.Reason != EndRestart {
		t.Fatalf("chat = %+v", c)
	}
}

// Codex: the app-server spawn gets the Spawn call's Args (no project, no chat); the chat call's
// ThreadConfig reaches thread/start and, after serve exits and a new one resumes the chat, thread/resume.
func TestServeCodexHooksAcrossRestart(t *testing.T) {
	resetHooks(t)
	var mu sync.Mutex
	var spawns []StartInfo
	OnStart(func(i StartInfo) StartExtras {
		if i.Spawn {
			mu.Lock()
			spawns = append(spawns, i)
			mu.Unlock()
			return StartExtras{Args: []string{"-c", "hooks=1"}}
		}
		return StartExtras{ThreadConfig: map[string]any{"rule": i.Project}}
	})
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	os.WriteFile(bin, []byte("#!/bin/sh\nexec \"$FAKE_CODEX_TESTBIN\" -test.run='^TestCodexFakeAppServer$' -- \"$@\"\n"), 0o700)
	fixtures := []string{"testdata/hand/codex/fast-turn.jsonl", "testdata/hand/codex/resume.jsonl"}
	for i := range fixtures {
		fixtures[i], _ = filepath.Abs(fixtures[i])
	}
	f := &fakeCodex{log: filepath.Join(dir, "log")}
	t.Setenv("FAKE_CODEX_TESTBIN", os.Args[0])
	t.Setenv("FAKE_CODEX_SCRIPTS", strings.Join(fixtures, ","))
	t.Setenv("FAKE_CODEX_LOG", f.log)
	acc := func(string, string) (Config, error) {
		return Config{Account: "work", Home: filepath.Join(dir, "home"), Bin: bin}, nil
	}

	root := shortRoot(t)
	project := projectDir(t)
	ts := runServer(t, &Server{Root: root, Accounts: acc})
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "codex", Account: "work", Project: project, Text: "hi"}, &st)
	waitFor(t, "first run end", func() bool { return ts.chat(t, st.ChatID).Chat.RunStatus == RunDone })
	first := ts.chat(t, st.ChatID).Chat.LatestRunID
	ts.stop()
	<-ts.done
	ts.done <- nil

	ts2 := runServer(t, &Server{Root: root, Accounts: acc})
	ts2.call(t, Query{Op: "send", ChatID: st.ChatID, Text: "again"}, nil)
	waitFor(t, "resumed run end", func() bool {
		c := ts2.chat(t, st.ChatID).Chat
		return c.RunStatus == RunDone && c.LatestRunID != first
	})
	want := `{"rule":"` + project + `"}`
	if ts := f.sent(t, codexproto.MethodThreadStart); len(ts) != 1 || !strings.Contains(string(ts[0]), `"config":`+want) {
		t.Errorf("thread/start = %s", ts)
	}
	if rs := f.sent(t, codexproto.MethodThreadResume); len(rs) != 1 || !strings.Contains(string(rs[0]), `"config":`+want) {
		t.Errorf("thread/resume = %s", rs)
	}
	b, _ := os.ReadFile(f.log)
	if n := strings.Count(string(b), `"-c","hooks=1"`); n != 2 {
		t.Errorf("spawn argv with the hook's args: %d of 2\n%s", n, b)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, i := range spawns {
		if i != (StartInfo{Provider: "codex", Account: "work", Spawn: true}) {
			t.Errorf("spawn call = %+v", i)
		}
	}
}

// Concurrent first sends to a chat this serve has not started (after a restart) all reach it: one resumes
// it, the rest wait and send; a later send works too (code-check-R31E-r1 #2).
func TestServeConcurrentFirstSends(t *testing.T) {
	resetHooks(t)
	acc, _ := fakeClaudeAccount(t, handClaude+"interrupt.jsonl")
	root := shortRoot(t)
	ts := runServer(t, &Server{Root: root, Accounts: acc})
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "claude", Project: projectDir(t), Text: "hi"}, &st)
	waitFor(t, "assistant message", func() bool { return len(ts.chat(t, st.ChatID).Messages) == 2 })
	ts.stop()
	<-ts.done
	ts.done <- nil

	ts2 := runServer(t, &Server{Root: root, Accounts: acc})
	before := childPIDs(os.Getpid())
	errs := make(chan error, 8)
	for range 8 {
		go func() {
			errs <- ts2.c.Call(context.Background(), Query{Op: "send", ChatID: st.ChatID, Text: "again"}, nil)
		}()
	}
	for range 8 {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent send: %v", err)
		}
	}
	ts2.call(t, Query{Op: "send", ChatID: st.ChatID, Text: "third"}, nil)
	if kids := slices.DeleteFunc(childPIDs(os.Getpid()), func(p int) bool { return slices.Contains(before, p) }); len(kids) != 1 {
		t.Fatalf("claude children %v, want 1", kids)
	}
}

// SIGTERM to serve stops its children: none outlives it (plan 1E.3).
func TestServeSIGTERMLeavesNoChild(t *testing.T) {
	root := shortRoot(t)
	bin, dump := t.TempDir(), t.TempDir()
	fixture, _ := filepath.Abs(handClaude + "hang.jsonl")
	// The fake's env goes on the wrapper only: serve itself is the same test binary and must stay serve.
	script := "#!/bin/sh\n" + fakeFixtureEnv + "='" + fixture + "' " + fakeDumpEnv + "='" + dump + "' exec '" + os.Args[0] + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("TEC_H_TEST_SERVE_ROOT", root)
	c := &Client{Socket: filepath.Join(root, "run.sock"), Cmd: []string{os.Args[0], "-test.run=^TestServeProcess$"}}
	var st StartReply
	if err := c.Call(context.Background(), Query{Op: "start", Provider: "claude", Project: projectDir(t), Text: "hi"}, &st); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "fake claude", func() bool { _, err := os.Stat(filepath.Join(dump, "stdin.jsonl")); return err == nil })
	h, err := c.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	kids := childPIDs(h.PID)
	t.Cleanup(func() { // nothing outlives a failed run
		syscall.Kill(h.PID, syscall.SIGKILL)
		for _, k := range kids {
			syscall.Kill(-k, syscall.SIGKILL)
		}
	})
	if h.Children != 1 || len(kids) != 1 {
		t.Fatalf("health children %d, children of serve %v; want 1", h.Children, kids)
	}
	syscall.Kill(h.PID, syscall.SIGTERM)
	// The hanging fake ignores stdin's EOF, so serve waits out its 5 s Stop before the kill.
	for deadline := time.Now().Add(10 * time.Second); syscall.Kill(h.PID, 0) == nil || syscall.Kill(kids[0], 0) == nil; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("after SIGTERM: serve alive %v, child alive %v", syscall.Kill(h.PID, 0) == nil, syscall.Kill(kids[0], 0) == nil)
		}
	}
}

// A client that drops its connection right after sending start does not stop the chat.
func TestServeClientGoneChatContinues(t *testing.T) {
	resetHooks(t)
	acc, _ := fakeClaudeAccount(t, handClaude+"exit_after_result.jsonl")
	ts := runServer(t, &Server{Accounts: acc})
	conn, err := net.Dial("unix", ts.c.Socket)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := json.Marshal(Query{Op: "start", Provider: "claude", Project: projectDir(t), Text: "hi"})
	conn.Write(append(q, '\n'))
	conn.Close()
	waitFor(t, "chat done", func() bool {
		var l ListReply
		ts.call(t, Query{Op: "list"}, &l)
		if len(l.Projects) != 1 {
			return false
		}
		ts.call(t, Query{Op: "list", ProjectID: l.Projects[0].ID}, &l)
		return len(l.Chats) == 1 && l.Chats[0].RunStatus == RunDone
	})
}

// A child killed by SIGKILL: show carries end child_exit with the signal and exit code -1.
func TestServeShowEndAfterSIGKILL(t *testing.T) {
	resetHooks(t)
	acc, dump := fakeClaudeAccount(t, handClaude+"hang.jsonl")
	ts := runServer(t, &Server{Accounts: acc})
	before := childPIDs(os.Getpid())
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "claude", Project: projectDir(t), Text: "hi"}, &st)
	waitFor(t, "fake claude", func() bool { _, err := os.Stat(filepath.Join(dump, "stdin.jsonl")); return err == nil })
	kids := slices.DeleteFunc(childPIDs(os.Getpid()), func(p int) bool { return slices.Contains(before, p) })
	if len(kids) != 1 {
		t.Fatalf("new children = %v", kids)
	}
	syscall.Kill(kids[0], syscall.SIGKILL)
	waitFor(t, "run end", func() bool { return ts.chat(t, st.ChatID).Chat.RunStatus == RunError })
	if e := ts.chat(t, st.ChatID).Chat.End; e != (End{Reason: EndChildExit, ExitCode: -1, Signal: "killed"}) {
		t.Fatalf("end = %+v", e)
	}
}

// Each end kind is stored as its own End and fires OnRunEnd exactly once, a repeated end event included.
func TestServeRunEndKinds(t *testing.T) {
	resetHooks(t)
	var mu sync.Mutex
	ends := map[string][]RunEnd{}
	OnRunEnd(func(e RunEnd) { mu.Lock(); ends[e.ChatID] = append(ends[e.ChatID], e); mu.Unlock() })
	ts := runServer(t, &Server{})
	ctx := context.Background()
	p, _ := ts.s.st.AddProject(ctx, "/p", "p")
	for _, c := range []struct {
		name string
		user bool
		e    Event
		want End
	}{
		{"done", false, Event{Status: RunDone}, End{}},
		{"usage_limit", false, Event{Status: RunError, ErrorClass: ErrorUsageLimit, ResetAt: time.Unix(2e9, 0)}, End{}},
		{"user stop", true, Event{Status: RunInterrupted}, End{Reason: EndUser}},
		{"interrupted, no user stop", false, Event{Status: RunInterrupted}, End{}},
		{"signal only", false, Event{Status: RunInterrupted, Signal: "terminated"}, End{Reason: EndChildExit, Signal: "terminated"}},
		{"stderr only, user stop", true, Event{Status: RunError, Stderr: "a\nboom"}, End{Reason: EndChildExit, LastStderr: "boom"}},
		{"exit code", false, Event{Status: RunError, ExitCode: 2}, End{Reason: EndChildExit, ExitCode: 2}},
	} {
		id, _ := ts.s.st.AddChat(ctx, Chat{ProjectID: p, Provider: "claude"})
		ts.s.event("claude", "", Event{Kind: EventRunStart, ChatID: id})
		if c.user {
			ts.s.mu.Lock()
			ts.s.userStop[id] = true
			ts.s.mu.Unlock()
		}
		e := c.e
		e.Kind, e.ChatID = EventRunEnd, id
		ts.s.event("claude", "", e)
		ts.s.event("claude", "", e)
		r, _, _ := ts.s.st.LatestRun(ctx, id)
		mu.Lock()
		got := ends[id]
		mu.Unlock()
		if r.Status != c.e.Status || r.ErrorClass != c.e.ErrorClass || r.End != c.want {
			t.Errorf("%s: stored %+v, want %s %+v", c.name, r, c.e.Status, c.want)
		}
		if len(got) != 1 || got[0].End != c.want || got[0].Status != c.e.Status || got[0].ErrorClass != c.e.ErrorClass {
			t.Errorf("%s: OnRunEnd %+v", c.name, got)
		}
	}
}

// A quiet run turns live again on its next event.
func TestServeQuietClearedOnEvent(t *testing.T) {
	resetHooks(t)
	ts := runServer(t, &Server{quietAfter: 100 * time.Millisecond})
	ctx := context.Background()
	p, _ := ts.s.st.AddProject(ctx, "/p", "p")
	id, _ := ts.s.st.AddChat(ctx, Chat{ProjectID: p, Provider: "claude"})
	ts.s.event("claude", "", Event{Kind: EventRunStart, ChatID: id})
	waitFor(t, "quiet", func() bool { return ts.s.live([]string{id})[id].Quiet > 0 })
	ts.s.event("claude", "", Event{Kind: EventTool, ChatID: id, Tool: "Bash"})
	if l := ts.s.live([]string{id})[id]; l.Quiet != 0 || l.Tool != "Bash" {
		t.Fatalf("live after an event = %+v", l)
	}
}

// serve drops a peer of another uid before reading its request.
func TestServeDropsOtherUID(t *testing.T) {
	resetHooks(t)
	ts := runServer(t, &Server{})
	ask := func() ([]byte, error) {
		conn, err := net.Dial("unix", ts.c.Socket)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.Write([]byte(`{"op":"health"}` + "\n"))
		return bufio.NewReader(conn).ReadBytes('\n')
	}
	ts.s.uid.Store(int64(os.Getuid() + 1))
	if b, err := ask(); len(b) != 0 || err == nil {
		t.Fatalf("other uid got %q, %v", b, err)
	}
	ts.s.uid.Store(int64(os.Getuid()))
	if b, err := ask(); err != nil || !strings.Contains(string(b), `"pid"`) {
		t.Fatalf("own uid got %q, %v", b, err)
	}
}

// An answer the driver refuses leaves the request pending, so a correct answer still goes through.
func TestServeRefusedAnswerStaysPending(t *testing.T) {
	resetHooks(t)
	acc, _ := fakeClaudeAccount(t, handClaude+"subagent_request.jsonl")
	ts := runServer(t, &Server{Accounts: acc})
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "claude", Project: projectDir(t), Text: "hi"}, &st)
	var r ShowReply
	waitFor(t, "request", func() bool { r = ts.chat(t, st.ChatID); return len(r.Requests) == 1 })
	if r.Chat.Status != ChatWaiting || !strings.Contains(r.Requests[0].PayloadJSON, `"tec_h_subagent"`) {
		t.Fatalf("chat %+v, request %+v", r.Chat, r.Requests[0])
	}
	q := Query{Op: "answer", ChatID: st.ChatID, RequestID: r.Requests[0].ID, Answer: json.RawMessage(`{"behavior":"maybe"}`)}
	if err := ts.c.Call(context.Background(), q, nil); err == nil {
		t.Fatal("a bad answer was accepted")
	}
	if r := ts.chat(t, st.ChatID); len(r.Requests) != 1 {
		t.Fatalf("request not pending after a refused answer: %+v", r.Requests)
	}
	q.Answer = json.RawMessage(`{"behavior":"allow"}`)
	ts.call(t, q, nil)
	waitFor(t, "run done", func() bool { return ts.chat(t, st.ChatID).Chat.RunStatus == RunDone })
}

// scriptedDriver is provider "scripted": every call succeeds except Answer, which returns answerErr.
type scriptedDriver struct {
	answerErr error
	start     chan error    // when set, Start waits for its result
	send      chan struct{} // when set, Send waits for it
	forget    func(chatID string) bool
	onStart   func(StartOpts)
	stops     atomic.Int32 // Interrupt calls
	events    chan Event
	once      sync.Once
}

// Start and Send open a run, as the real drivers do.
func (d *scriptedDriver) Forget(chatID string) bool {
	if d.forget == nil {
		return true
	}
	return d.forget(chatID)
}

func (d *scriptedDriver) Start(_ context.Context, o StartOpts) error {
	if d.onStart != nil {
		d.onStart(o)
	}
	if d.start != nil {
		if err := <-d.start; err != nil {
			return err
		}
	}
	d.events <- Event{Kind: EventRunStart, ChatID: o.ChatID}
	return nil
}
func (d *scriptedDriver) Send(_ context.Context, chatID, _ string) error {
	if d.send != nil {
		<-d.send
	}
	d.events <- Event{Kind: EventRunStart, ChatID: chatID}
	return nil
}
func (d *scriptedDriver) Answer(context.Context, string, string, json.RawMessage) error {
	return d.answerErr
}
func (d *scriptedDriver) Interrupt(context.Context, string) error { d.stops.Add(1); return nil }
func (d *scriptedDriver) Events() <-chan Event                    { return d.events }
func (d *scriptedDriver) Stop(context.Context) error {
	d.once.Do(func() { close(d.events) })
	return nil
}

// scriptedChat registers provider "scripted" for one test and adds one of its chats to ts.
func scriptedChat(t *testing.T, ts *testServe, answerErr error) (chatID string) {
	t.Helper()
	return scriptedChatWith(t, ts, &scriptedDriver{answerErr: answerErr})
}

// scriptedChatWith is scriptedChat with the driver d (one per account, so every chat of the test shares it).
func scriptedChatWith(t *testing.T, ts *testServe, d *scriptedDriver) (chatID string) {
	t.Helper()
	d.events = make(chan Event)
	driversMu.Lock()
	drivers["scripted"] = func(Config) Driver { return d }
	driversMu.Unlock()
	t.Cleanup(func() { driversMu.Lock(); delete(drivers, "scripted"); driversMu.Unlock() })
	ctx := context.Background()
	p, _ := ts.s.st.AddProject(ctx, projectDir(t), "p")
	id, err := ts.s.st.AddChat(ctx, Chat{ProjectID: p, Provider: "scripted"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Claude and Codex default homes (account "") keep one limit row each, stamped with the provider.
func TestServeUsagePerProvider(t *testing.T) {
	resetHooks(t)
	ts := runServer(t, &Server{})
	for _, p := range []string{"claude", "codex"} {
		ts.s.event(p, "", Event{Kind: EventLimit, Limit: &Limit{Window: "5h", UsedPct: 10}})
	}
	var ls []Limit
	ts.call(t, Query{Op: "usage"}, &ls)
	if len(ls) != 2 || ls[0].Provider != "claude" || ls[1].Provider != "codex" {
		t.Fatalf("usage = %+v", ls)
	}
}

// With two requests pending, answering one leaves the chat waiting; answering both makes it running.
func TestServeAnswerKeepsWaiting(t *testing.T) {
	resetHooks(t)
	ts := runServer(t, &Server{})
	id := scriptedChat(t, ts, nil)
	ts.s.event("scripted", "", Event{Kind: EventRunStart, ChatID: id})
	for _, r := range []string{"r1", "r2"} {
		ts.s.event("scripted", "", Event{Kind: EventRequest, ChatID: id, RequestID: r, RequestKind: "approval", Payload: json.RawMessage(`{}`)})
	}
	ts.call(t, Query{Op: "answer", ChatID: id, RequestID: "r1", Answer: json.RawMessage(`{}`)}, nil)
	if s := ts.chat(t, id).Chat.Status; s != ChatWaiting {
		t.Fatalf("status after one of two answers = %s", s)
	}
	ts.call(t, Query{Op: "answer", ChatID: id, RequestID: "r2", Answer: json.RawMessage(`{}`)}, nil)
	if s := ts.chat(t, id).Chat.Status; s != ChatRunning {
		t.Fatalf("status after both answers = %s", s)
	}
}

// A driver error on a chat with no open run does not reopen the request: nothing could take a retry.
func TestServeAnswerAfterRunEndNotReopened(t *testing.T) {
	resetHooks(t)
	ts := runServer(t, &Server{})
	id := scriptedChat(t, ts, errors.New("scripted: child gone"))
	if err := ts.s.st.AddRequest(context.Background(), Request{ID: "r1", ChatID: id, Kind: "approval"}); err != nil {
		t.Fatal(err)
	}
	err := ts.c.Call(context.Background(), Query{Op: "answer", ChatID: id, RequestID: "r1", Answer: json.RawMessage(`{}`)}, nil)
	if err == nil || err.Error() != "scripted: child gone" {
		t.Fatalf("answer err = %v", err)
	}
	if r := ts.chat(t, id).Requests; len(r) != 0 {
		t.Fatalf("request reopened with no run to answer it: %+v", r)
	}
}

// Once serve is stopping, neither a new start nor a send to a started chat is accepted.
func TestServeStoppingRefuses(t *testing.T) {
	resetHooks(t)
	ts := runServer(t, &Server{})
	id := scriptedChat(t, ts, nil)
	ts.call(t, Query{Op: "send", ChatID: id, Text: "hi"}, nil) // starts it
	ts.s.mu.Lock()
	ts.s.lastActive = time.Time{}
	ts.s.mu.Unlock()
	if _, mine, err := ts.s.claim(id); err != nil || mine {
		t.Fatalf("claim of a started chat: mine %v, %v", mine, err)
	}
	ts.s.mu.Lock()
	active := ts.s.lastActive
	ts.s.closing = true
	ts.s.mu.Unlock()
	if active.IsZero() {
		t.Fatal("a send to a started chat did not count as activity")
	}
	// driver() also refuses once stopping; claim must too, for a send that passed driver() just before.
	if _, _, err := ts.s.claim(id); err != errStopping {
		t.Fatalf("claim of a started chat while stopping: %v", err)
	}
	if err := ts.c.Call(context.Background(), Query{Op: "send", ChatID: id, Text: "again"}, nil); err == nil || err.Error() != errStopping.Error() {
		t.Fatalf("send while stopping: %v", err)
	}
	if _, _, err := ts.s.claim("new-chat"); err != errStopping {
		t.Fatalf("new claim while stopping: %v", err)
	}
}

// The idle exit marks serve stopping in the same hold it decides in, so no start slips past it.
func TestWatchdogMarksStopping(t *testing.T) {
	resetHooks(t)
	stopped := false
	s := &Server{Root: t.TempDir(), idleAfter: time.Millisecond, runs: map[string]*openRun{}, stop: func() { stopped = true }}
	s.lastActive = time.Now().Add(-time.Second)
	s.watchdog(context.Background())
	if !stopped || !s.closing {
		t.Fatalf("after idle exit: stopped %v, closing %v", stopped, s.closing)
	}
}

// A serve that exits "already running" (the old one is stopping) is spawned again while the 3 s last.
func TestClientRespawnsAfterLockFreed(t *testing.T) {
	root := shortRoot(t)
	if err := checkRoot(root); err != nil {
		t.Fatal(err)
	}
	lk, err := lock(root)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(400*time.Millisecond, func() { lk.Close() })
	t.Setenv("TEC_H_TEST_SERVE_ROOT", root)
	c := &Client{Socket: filepath.Join(root, "run.sock"), Cmd: []string{os.Args[0], "-test.run=^TestServeProcess$"}}
	if err := c.Call(context.Background(), Query{Op: "list"}, nil); err != nil {
		t.Fatal(err)
	}
	h, err := c.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	syscall.Kill(h.PID, syscall.SIGTERM)
	waitFor(t, "serve exit", func() bool { return syscall.Kill(h.PID, 0) != nil })
}

// An interrupt that waited for a start that then failed leaves no user-stop flag behind, so the chat's
// next interrupted run is not stored as end_reason=user (code-check-R31E-r3 #1).
func TestServeFailedStartClearsUserStop(t *testing.T) {
	resetHooks(t)
	ts := runServer(t, &Server{})
	d := &scriptedDriver{start: make(chan error)}
	id := scriptedChatWith(t, ts, d)
	locked := func(f func() bool) func() bool {
		return func() bool { ts.s.mu.Lock(); defer ts.s.mu.Unlock(); return f() }
	}
	sent, stopped := make(chan error, 1), make(chan error, 1)
	go func() { sent <- ts.c.Call(context.Background(), Query{Op: "send", ChatID: id, Text: "hi"}, nil) }()
	waitFor(t, "start claimed", locked(func() bool { return ts.s.started[id] != nil }))
	go func() { stopped <- ts.c.Call(context.Background(), Query{Op: "interrupt", ChatID: id}, nil) }()
	waitFor(t, "user stop set", locked(func() bool { return ts.s.userStop[id] }))
	d.start <- errors.New("scripted: start failed")
	if err := <-sent; err == nil {
		t.Fatal("the failed start was reported as sent")
	}
	<-stopped
	if locked(func() bool { return ts.s.userStop[id] })() {
		t.Fatal("user-stop flag left after the start failed")
	}
}

// R3.1.E.N: named accounts. accountsHome points tec-h's config (accounts.json) at a temp folder.
func accountsHome(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", d)
	return filepath.Join(d, "tec-h")
}

// fakesOnPath puts a fake `claude` (replaying claudeFixture) and a fake `codex` app-server (replaying
// codexScripts) first on PATH, as the default Accounts (Bin "") finds them. The fakes' own env goes on the
// wrappers only. It returns the claude dump dir and the codex log.
func fakesOnPath(t *testing.T, claudeFixture string, codexScripts ...string) (dump, codexLog string) {
	t.Helper()
	bin, dump := t.TempDir(), t.TempDir()
	codexLog = filepath.Join(bin, "codex.log")
	fixture, _ := filepath.Abs(claudeFixture)
	for i := range codexScripts {
		codexScripts[i], _ = filepath.Abs(codexScripts[i])
	}
	scripts := map[string]string{
		"claude": fakeFixtureEnv + "='" + fixture + "' " + fakeDumpEnv + "='" + dump + "' exec '" + os.Args[0] + "' \"$@\"",
		"codex": "FAKE_CODEX_SCRIPTS='" + strings.Join(codexScripts, ",") + "' FAKE_CODEX_LOG='" + codexLog +
			"' exec '" + os.Args[0] + "' -test.run='^TestCodexFakeAppServer$' -- \"$@\"",
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return dump, codexLog
}

func TestAccountConfig(t *testing.T) {
	home := accountsHome(t)
	for _, a := range []string{"", accounts.Default} {
		if c, err := AccountConfig("codex", a); err != nil || c != (Config{}) {
			t.Fatalf("AccountConfig(codex, %q) with no accounts.json = %+v, %v", a, c, err)
		}
	}
	work := filepath.Join(t.TempDir(), "work")
	if err := accounts.Save([]accounts.Account{{Label: "work", Provider: "claude", Dir: work}}); err != nil {
		t.Fatal(err)
	}
	if c, err := AccountConfig("claude", "work"); err != nil || c != (Config{Account: "work", Home: work}) {
		t.Fatalf("claude work = %+v, %v", c, err)
	}
	for _, q := range [][2]string{{"codex", "work"}, {"claude", "nope"}} {
		if _, err := AccountConfig(q[0], q[1]); err == nil || err.Error() != `unknown account "`+q[1]+`"` {
			t.Errorf("AccountConfig(%s, %s) = %v", q[0], q[1], err)
		}
	}
	os.WriteFile(filepath.Join(home, "accounts.json"), []byte("{not json"), 0o600)
	if _, err := AccountConfig("claude", "work"); err == nil || !strings.HasPrefix(err.Error(), "can't read accounts: ") {
		t.Fatalf("corrupt file: %v", err)
	}
	if c, err := AccountConfig("claude", accounts.Default); err != nil || c != (Config{}) {
		t.Fatalf("default with a corrupt file = %+v, %v", c, err)
	}
}

// serve resolves a named account from accounts.json saved after it started: Claude gets CLAUDE_CONFIG_DIR,
// Codex CODEX_HOME; a label of the other provider or an unknown one is refused, nothing spawned.
func TestServeNamedAccounts(t *testing.T) {
	resetHooks(t)
	accountsHome(t)
	dump, codexLog := fakesOnPath(t, handClaude+"exit_after_result.jsonl", "testdata/hand/codex/fast-turn.jsonl")
	ts := runServer(t, &Server{})
	cwork, xwork := filepath.Join(t.TempDir(), "work"), filepath.Join(t.TempDir(), "work2")
	if err := accounts.Save([]accounts.Account{{Label: "work", Provider: "claude", Dir: cwork},
		{Label: "work2", Provider: "codex", Dir: xwork}}); err != nil {
		t.Fatal(err)
	}
	dir := projectDir(t)

	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "claude", Account: "work", Project: dir, Text: "hi"}, &st)
	waitFor(t, "claude run end", func() bool { return ts.chat(t, st.ChatID).Chat.RunStatus == RunDone })
	if env := readLines(t, filepath.Join(dump, "env")); !slices.Contains(env, "CLAUDE_CONFIG_DIR="+cwork) {
		t.Errorf("claude child env lacks CLAUDE_CONFIG_DIR=%s", cwork)
	}

	ts.call(t, Query{Op: "start", Provider: "codex", Account: "work2", Project: dir, Text: "hi"}, &st)
	waitFor(t, "codex run end", func() bool { return ts.chat(t, st.ChatID).Chat.RunStatus == RunDone })
	if b, _ := os.ReadFile(codexLog); !strings.Contains(string(b), "home="+xwork+" ") {
		t.Errorf("codex app-server not on CODEX_HOME=%s:\n%s", xwork, b)
	}

	for _, q := range [][2]string{{"codex", "work"}, {"claude", "nope"}} {
		err := ts.c.Call(context.Background(), Query{Op: "start", Provider: q[0], Account: q[1], Project: dir, Text: "hi"}, nil)
		if err == nil || err.Error() != `unknown account "`+q[1]+`"` {
			t.Errorf("start %s on %s: %v", q[0], q[1], err)
		}
	}
	var h ServeHealth
	ts.call(t, Query{Op: "health"}, &h)
	for _, k := range []string{"claude:work", "codex:work2"} {
		if _, ok := h.Drivers[k]; !ok {
			t.Errorf("health drivers lack %s: %v", k, slices.Collect(maps.Keys(h.Drivers)))
		}
	}
}

// "default" and "" share one driver (one app-server per home); a corrupt accounts.json refuses a named
// start but never a default one.
func TestServeDefaultAccountShared(t *testing.T) {
	resetHooks(t)
	home := accountsHome(t)
	fakesOnPath(t, handClaude+"exit_after_result.jsonl")
	ts := runServer(t, &Server{})
	os.MkdirAll(home, 0o700)
	os.WriteFile(filepath.Join(home, "accounts.json"), []byte("{not json"), 0o600)
	dir := projectDir(t)
	for _, a := range []string{"", accounts.Default} {
		ts.call(t, Query{Op: "start", Provider: "claude", Account: a, Project: dir, Text: "hi"}, nil)
	}
	ts.s.mu.Lock()
	keys := slices.Collect(maps.Keys(ts.s.drivers))
	ts.s.mu.Unlock()
	if len(keys) != 1 || keys[0] != [2]string{"claude", ""} {
		t.Fatalf("drivers = %v, want one claude default", keys)
	}
	err := ts.c.Call(context.Background(), Query{Op: "start", Provider: "claude", Account: "work", Project: dir, Text: "hi"}, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "can't read accounts: ") {
		t.Fatalf("named start with a corrupt accounts.json: %v", err)
	}
}

// R3.1.E.M: move resumes the chat's session on another account's driver with the new model, and returns
// the run the text started.
func TestServeMoveChat(t *testing.T) {
	resetHooks(t)
	accountsHome(t)
	dump, _ := fakesOnPath(t, handClaude+"exit_after_result.jsonl")
	ts := runServer(t, &Server{})
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "claude", Project: projectDir(t), Text: "hi"}, &st)
	waitFor(t, "first run end", func() bool { return ts.chat(t, st.ChatID).Chat.RunStatus == RunDone })
	work := filepath.Join(t.TempDir(), "work")
	if err := accounts.Save([]accounts.Account{{Label: "work", Provider: "claude", Dir: work}}); err != nil {
		t.Fatal(err)
	}
	var mr SendReply
	ts.call(t, Query{Op: "move", ChatID: st.ChatID, Account: "work", Model: "m2", NativeID: "sess-1", Text: "next"}, &mr)
	waitFor(t, "moved run end", func() bool {
		c := ts.chat(t, st.ChatID).Chat
		return c.RunStatus == RunDone && c.LatestRunID == mr.RunID
	})
	if mr.RunID == "" {
		t.Fatal("move returned no run id")
	}
	if c := ts.chat(t, st.ChatID).Chat; c.Account != "work" || c.Model != "m2" {
		t.Errorf("chat after move: account %q model %q", c.Account, c.Model)
	}
	var argv []string
	b, _ := os.ReadFile(filepath.Join(dump, "argv.json"))
	json.Unmarshal(b, &argv)
	if i := slices.Index(argv, "--resume"); i < 0 || i+1 >= len(argv) || argv[i+1] != "sess-1" {
		t.Errorf("moved child not resuming sess-1: %v", argv)
	}
	if i := slices.Index(argv, "--model"); i < 0 || i+1 >= len(argv) || argv[i+1] != "m2" {
		t.Errorf("moved child not on model m2: %v", argv)
	}
	if env := readLines(t, filepath.Join(dump, "env")); !slices.Contains(env, "CLAUDE_CONFIG_DIR="+work) {
		t.Errorf("moved child lacks CLAUDE_CONFIG_DIR=%s", work)
	}
}

// send returns the run its text started; move is refused while the chat runs, and for an account the
// chat's provider lacks, leaving the chat as it was.
func TestServeMoveRefusals(t *testing.T) {
	resetHooks(t)
	accountsHome(t)
	ts := runServer(t, &Server{})
	d := &scriptedDriver{}
	id := scriptedChatWith(t, ts, d)
	var sr SendReply
	ts.call(t, Query{Op: "send", ChatID: id, Text: "hi"}, &sr)
	if c := ts.chat(t, id).Chat; sr.RunID == "" || sr.RunID != c.ActiveRunID {
		t.Fatalf("send run id %q, open run %q", sr.RunID, c.ActiveRunID)
	}
	sr2 := SendReply{RunID: "unset"} // a send into an open run: the driver queues it, the run is unknown
	ts.call(t, Query{Op: "send", ChatID: id, Text: "more"}, &sr2)
	if sr2.RunID != "" {
		t.Fatalf("send into open run %q returned %q, want \"\"", sr.RunID, sr2.RunID)
	}
	err := ts.c.Call(context.Background(), Query{Op: "move", ChatID: id, Model: "-x"}, nil)
	if err == nil || err.Error() != `invalid model "-x"` {
		t.Fatalf("move to model -x: %v", err)
	}
	if err := accounts.Save([]accounts.Account{{Label: "other", Provider: "claude", Dir: t.TempDir()},
		{Label: "cx", Provider: "codex", Dir: t.TempDir()}}); err != nil {
		t.Fatal(err)
	}
	move := func(account string) error {
		return ts.c.Call(context.Background(), Query{Op: "move", ChatID: id, Account: account, NativeID: "s", Text: "x"}, nil)
	}
	if err := move(accounts.Default); err == nil || !strings.Contains(err.Error(), "is running") {
		t.Fatalf("move of a running chat: %v", err)
	}
	// The end goes through the driver's event stream, after the RunStart the second send emitted: called
	// directly, it could land before that RunStart is handled, which reopens the run (seen on remote1 -race).
	d.events <- Event{Kind: EventRunEnd, ChatID: id, Status: RunDone}
	waitFor(t, "run end handled", func() bool { return ts.s.chatStatus(id) == ChatIdle })
	for _, a := range []string{"other", "nope"} {
		if err := move(a); err == nil || err.Error() != `unknown account "`+a+`"` {
			t.Errorf("move to %s: %v", a, err)
		}
	}
	for _, c := range []struct {
		q    Query
		want string
	}{
		{Query{Op: "move", ChatID: id, Provider: "nope"}, `unknown provider "nope"`},
		{Query{Op: "move", ChatID: id, Provider: "codex", NativeID: "s"}, "can't resume a scripted session on codex: move with no native_id"},
		{Query{Op: "move", ChatID: id, Provider: "codex", Account: "other"}, `unknown account "other"`},
	} {
		if err := ts.c.Call(context.Background(), c.q, nil); err == nil || err.Error() != c.want {
			t.Errorf("move %+v: %v, want %q", c.q, err, c.want)
		}
	}
	if c := ts.chat(t, id).Chat; c.Account != "" || c.NativeID != "" {
		t.Fatalf("refused moves changed the chat: account %q native %q", c.Account, c.NativeID)
	}
	if err := move(accounts.Default); err != nil {
		t.Fatalf("move once the run ended: %v", err)
	}
	if c := ts.chat(t, id).Chat; c.Account != accounts.Default || c.NativeID != "s" {
		t.Fatalf("chat after move: account %q native %q", c.Account, c.NativeID)
	}
	// Another provider's account is looked up under that provider: codex's "cx" exists, the chat's provider has none.
	id2 := scriptedChat(t, ts, nil)
	if err := ts.c.Call(context.Background(), Query{Op: "move", ChatID: id2, Provider: "codex", Account: "cx"}, nil); err != nil {
		t.Fatalf("move to codex:cx: %v", err)
	}
	if c := ts.chat(t, id2).Chat; c.Provider != "codex" || c.Account != "cx" || c.NativeID != "" {
		t.Fatalf("chat after the provider move: %s/%s native %q", c.Provider, c.Account, c.NativeID)
	}
}

// R3.1.E.M2: an OnServe hook gets serve's own store (here the temp Root's), never RunnerRoot()'s.
func TestServeStoreInHookCtx(t *testing.T) {
	resetHooks(t)
	if ServeStore(context.Background()) != nil {
		t.Fatal("ServeStore outside serve is not nil")
	}
	got := make(chan *Store, 1)
	dir := projectDir(t)
	OnServe(func(ctx context.Context) {
		st := ServeStore(ctx)
		if st != nil {
			st.AddProject(ctx, dir, "from-hook")
		}
		got <- st
	})
	ts := runServer(t, &Server{})
	if st := <-got; st == nil || st != ts.s.st {
		t.Fatalf("hook store %p, serve store %p", st, ts.s.st)
	}
	var lr ListReply
	ts.call(t, Query{Op: "list"}, &lr)
	if len(lr.Projects) != 1 || lr.Projects[0].Title != "from-hook" {
		t.Fatalf("projects on the temp Root: %+v", lr.Projects)
	}
}

// R3.1.E.M.F5: an OnServe hook gets a client of its own serve (the temp Root's socket), which never starts one.
func TestServeClientInHookCtx(t *testing.T) {
	resetHooks(t)
	if ServeClient(context.Background()) != nil {
		t.Fatal("ServeClient outside serve is not nil")
	}
	got := make(chan *Client, 1)
	OnServe(func(ctx context.Context) { got <- ServeClient(ctx) })
	ts := runServer(t, &Server{})
	c := <-got
	if c == nil || c.Socket != filepath.Join(ts.s.Root, "run.sock") || c.Cmd != nil {
		t.Fatalf("hook client %+v, want this serve's socket and no Cmd", c)
	}
	var h ServeHealth
	if err := c.Call(context.Background(), Query{Op: "health"}, &h); err != nil || h.PID != os.Getpid() {
		t.Fatalf("hook client health: pid %d, %v", h.PID, err)
	}
}

// R3.1.E.M.F1 #1: a send still in flight (its start, or its Send before the driver's run start) makes a
// move busy, so the chat never runs on its old driver while the store names the new account.
func TestServeMoveWaitsOutInflightSend(t *testing.T) {
	resetHooks(t)
	accountsHome(t)
	ts := runServer(t, &Server{})
	d := &scriptedDriver{start: make(chan error), send: make(chan struct{})}
	id := scriptedChatWith(t, ts, d)
	release := sync.OnceFunc(func() { close(d.send) })
	t.Cleanup(func() { // a failed check must not leave serve's shutdown waiting on the blocked driver
		release()
		select {
		case d.start <- errors.New("test over"):
		default:
		}
	})
	move := func() error {
		return ts.c.Call(context.Background(), Query{Op: "move", ChatID: id, Account: accounts.Default}, nil)
	}
	sent := make(chan error, 1)
	call := func(text string) {
		go func() { sent <- ts.c.Call(context.Background(), Query{Op: "send", ChatID: id, Text: text}, nil) }()
	}
	// A new chat's start (op start: no send waiter) blocks in the driver: moving that chat is refused.
	go func() {
		sent <- ts.c.Call(context.Background(), Query{Op: "start", Provider: "scripted", Project: projectDir(t), Text: "new"}, nil)
	}()
	var newID string
	waitFor(t, "start in flight", func() bool {
		ts.s.mu.Lock()
		defer ts.s.mu.Unlock()
		for k := range ts.s.started {
			newID = k
		}
		return newID != ""
	})
	err := ts.c.Call(context.Background(), Query{Op: "move", ChatID: newID, Account: accounts.Default}, nil)
	if err == nil || !strings.Contains(err.Error(), "is running") {
		t.Fatalf("move during a start: %v", err)
	}
	d.start <- nil
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	call("first") // starts id; its Start takes the next d.start value
	d.start <- nil
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	ts.s.event("scripted", "", Event{Kind: EventRunEnd, ChatID: id, Status: RunDone})
	waitFor(t, "run end", func() bool { ts.s.mu.Lock(); defer ts.s.mu.Unlock(); return ts.s.runs[id] == nil })

	call("second") // the chat is started and idle: this send blocks in the driver's Send, no run open yet
	waitFor(t, "send in flight", func() bool {
		ts.s.mu.Lock()
		defer ts.s.mu.Unlock()
		return len(ts.s.runWait[id]) == 1 && ts.s.runs[id] == nil
	})
	if err := move(); err == nil || !strings.Contains(err.Error(), "is running") {
		t.Fatalf("move during a send: %v", err)
	}
	// Two run starts before the send reads its run: event never blocks on the waiter (it holds s.mu).
	evs := make(chan struct{})
	go func() {
		ts.s.event("scripted", "", Event{Kind: EventRunStart, ChatID: id})
		ts.s.event("scripted", "", Event{Kind: EventRunStart, ChatID: id})
		close(evs)
	}()
	select {
	case <-evs:
	case <-time.After(5 * time.Second):
		t.Fatal("a run start blocked on a send's waiter")
	}
	release()
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if c := ts.chat(t, id).Chat; c.Account != "" {
		t.Fatalf("refused moves changed the account to %q", c.Account)
	}
}

// R3.1.E.M.F1 #2: the old driver lets go of a moved chat, so with a claude child that stays alive after its
// result, a move to `work`, back to the default home, and a model change on that home all start.
func TestServeMoveBackAndSameAccount(t *testing.T) {
	resetHooks(t)
	accountsHome(t)
	dump, _ := fakesOnPath(t, handClaude+"usage_limit.jsonl")
	ts := runServer(t, &Server{})
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "claude", Project: projectDir(t), Text: "hi"}, &st)
	ended := func(what string) {
		t.Helper()
		waitFor(t, what, func() bool { c := ts.chat(t, st.ChatID).Chat; return c.LatestRunID != "" && c.ActiveRunID == "" })
	}
	ended("first run end")
	work := filepath.Join(t.TempDir(), "work")
	if err := accounts.Save([]accounts.Account{{Label: "work", Provider: "claude", Dir: work}}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []Query{{Account: "work"}, {Account: ""}, {Account: "", Model: "m2"}} {
		m.Op, m.ChatID, m.NativeID, m.Text = "move", st.ChatID, "sess-1", "go"
		var mr SendReply
		if err := ts.c.Call(context.Background(), m, &mr); err != nil {
			t.Fatalf("move to %q model %q: %v", m.Account, m.Model, err)
		}
		waitFor(t, "moved run end", func() bool {
			c := ts.chat(t, st.ChatID).Chat
			return c.LatestRunID == mr.RunID && c.ActiveRunID == ""
		})
	}
	var argv []string
	b, _ := os.ReadFile(filepath.Join(dump, "argv.json"))
	json.Unmarshal(b, &argv)
	if i := slices.Index(argv, "--model"); i < 0 || i+1 >= len(argv) || argv[i+1] != "m2" {
		t.Errorf("last child not on model m2: %v", argv)
	}
	waitFor(t, "one claude child left", func() bool {
		var h ServeHealth
		ts.call(t, Query{Op: "health"}, &h)
		return h.Children == 1
	})
}

// Claude's Forget keeps a chat whose turn runs, and says so.
func TestServeClaudeForgetKeepsRunningChat(t *testing.T) {
	resetHooks(t)
	accountsHome(t)
	fakesOnPath(t, handClaude+"hang.jsonl")
	ts := runServer(t, &Server{})
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "claude", Project: projectDir(t), Text: "hi"}, &st)
	ts.s.mu.Lock()
	d := ts.s.drivers[[2]string{"claude", ""}].(*claude)
	ts.s.mu.Unlock()
	if d.Forget(st.ChatID) {
		t.Fatal("Forget released a chat with its turn running")
	}
	d.mu.Lock()
	kept := d.chats[st.ChatID] != nil
	d.mu.Unlock()
	if !kept {
		t.Fatal("Forget dropped a running chat")
	}
	if !d.Forget("never-held") { // e.g. after a serve restart: nothing holds it, the move may go on
		t.Fatal("Forget of a chat the driver never held not released")
	}
}

// startedIdle sends one text to chat id on d and ends its run, so the chat is started and idle in serve.
func startedIdle(t *testing.T, ts *testServe, id string) {
	t.Helper()
	ts.call(t, Query{Op: "send", ChatID: id, Text: "hi"}, nil)
	ts.s.event("scripted", "", Event{Kind: EventRunEnd, ChatID: id, Status: RunDone})
	waitFor(t, "run end", func() bool { ts.s.mu.Lock(); defer ts.s.mu.Unlock(); return ts.s.runs[id] == nil })
}

// R3.1.E.M.F2 #1, #5: serve sees the chat idle, but its old driver still runs it (Claude's queued turn
// between its RunEnd and RunStart): the move is refused with nothing written, sends still reach the old
// driver, and serve.log has one line per move, refused or not.
func TestServeMoveRefusedWhileDriverHoldsChat(t *testing.T) {
	resetHooks(t)
	accountsHome(t)
	ts := runServer(t, &Server{})
	var starts atomic.Int32
	keep := atomic.Bool{}
	keep.Store(true)
	d := &scriptedDriver{forget: func(string) bool { return !keep.Load() }, onStart: func(StartOpts) { starts.Add(1) }}
	id := scriptedChatWith(t, ts, d)
	startedIdle(t, ts, id)
	err := ts.c.Call(context.Background(), Query{Op: "move", ChatID: id, Account: accounts.Default, Model: "m2", NativeID: "s"}, nil)
	if !errors.Is(err, ErrChatBusy) || !strings.Contains(err.Error(), "chat "+id+" is running") {
		t.Fatalf("move while the driver holds the chat: %v (want ErrChatBusy through the socket)", err)
	}
	if c := ts.chat(t, id).Chat; c.Account != "" || c.Model != "" || c.NativeID != "" {
		t.Fatalf("refused move changed the chat: %+v", c)
	}
	ts.call(t, Query{Op: "send", ChatID: id, Text: "again"}, nil)
	if n := starts.Load(); n != 1 {
		t.Fatalf("a send after the refused move started the chat again (%d starts): the started entry was lost", n)
	}
	ts.s.event("scripted", "", Event{Kind: EventRunEnd, ChatID: id, Status: RunDone})
	waitFor(t, "run end", func() bool { ts.s.mu.Lock(); defer ts.s.mu.Unlock(); return ts.s.runs[id] == nil })
	keep.Store(false)
	ts.call(t, Query{Op: "move", ChatID: id, Account: accounts.Default, Model: "m2"}, nil)
	b, _ := os.ReadFile(filepath.Join(ts.s.Root, "serve.log"))
	for _, want := range []string{
		"move " + id + " scripted -> scripted:default model \"m2\": refused: chat " + id + " is running",
		"move " + id + " scripted -> scripted:default model \"m2\": ok",
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("serve.log lacks %q:\n%s", want, b)
		}
	}
}

// R3.1.E.M.F2 #4: a send that arrives while the old driver forgets the chat waits for the move and then
// starts the moved chat (new model), never the old one.
func TestServeSendDuringForgetStartsMovedChat(t *testing.T) {
	resetHooks(t)
	accountsHome(t)
	ts := runServer(t, &Server{})
	armed, forgetting, gate := make(chan struct{}), make(chan struct{}), make(chan struct{})
	starts := make(chan StartOpts, 4)
	d := &scriptedDriver{onStart: func(o StartOpts) { starts <- o }, forget: func(string) bool {
		select {
		case <-armed: // the move under test: block until the send is in
			close(forgetting)
			<-gate
		default:
		}
		return true
	}}
	id := scriptedChatWith(t, ts, d)
	startedIdle(t, ts, id)
	<-starts
	close(armed)
	moved := make(chan error, 1)
	go func() {
		moved <- ts.c.Call(context.Background(), Query{Op: "move", ChatID: id, Account: accounts.Default, Model: "m2"}, nil)
	}()
	<-forgetting
	sent := make(chan error, 1)
	go func() { sent <- ts.c.Call(context.Background(), Query{Op: "send", ChatID: id, Text: "during"}, nil) }()
	openGate := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(openGate) // a failed check must not leave the move (and serve's shutdown) blocked
	waitFor(t, "send in flight", func() bool {
		ts.s.mu.Lock()
		defer ts.s.mu.Unlock()
		return len(ts.s.runWait[id]) == 1 || len(starts) > 0
	})
	select {
	case o := <-starts:
		t.Fatalf("a send started the chat while its old driver forgot it (model %q)", o.Model)
	case <-time.After(300 * time.Millisecond):
	}
	openGate()
	if err := <-moved; err != nil {
		t.Fatal(err)
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if o := <-starts; o.Model != "m2" {
		t.Fatalf("the send started model %q, want the moved chat's m2", o.Model)
	}
}

// R3.1.E.M.F3 (a): an interrupt that arrives while a move holds the chat, and the old driver then keeps it
// (move refused), still stops the turn on that driver.
func TestServeInterruptDuringRefusedMove(t *testing.T) {
	resetHooks(t)
	accountsHome(t)
	ts := runServer(t, &Server{})
	armed, forgetting, gate := make(chan struct{}), make(chan struct{}), make(chan struct{})
	d := &scriptedDriver{forget: func(string) bool {
		select {
		case <-armed:
			close(forgetting)
			<-gate
			return false // the old driver still runs the chat
		default:
			return true
		}
	}}
	id := scriptedChatWith(t, ts, d)
	startedIdle(t, ts, id)
	openGate := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(openGate)
	close(armed)
	moved := make(chan error, 1)
	go func() {
		moved <- ts.c.Call(context.Background(), Query{Op: "move", ChatID: id, Account: accounts.Default}, nil)
	}()
	<-forgetting
	stopped := make(chan error, 1)
	go func() { stopped <- ts.c.Call(context.Background(), Query{Op: "interrupt", ChatID: id}, nil) }()
	waitFor(t, "interrupt waiting on the move", func() bool { ts.s.mu.Lock(); defer ts.s.mu.Unlock(); return ts.s.userStop[id] })
	openGate()
	if err := <-moved; err == nil || !strings.Contains(err.Error(), "is running") {
		t.Fatalf("move: %v", err)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if n := d.stops.Load(); n != 1 {
		t.Fatalf("driver interrupted %d times, want 1: the user's stop was dropped", n)
	}
}

// R3.1.E.M.F3 (c): once serve is stopping, a move is refused before it changes anything.
func TestServeMoveWhileStopping(t *testing.T) {
	resetHooks(t)
	ts := runServer(t, &Server{})
	id := scriptedChat(t, ts, nil)
	ts.s.mu.Lock()
	ts.s.closing = true
	ts.s.mu.Unlock()
	if _, err := ts.s.move(context.Background(), Query{ChatID: id, Model: "m2"}); err != errStopping {
		t.Fatalf("move while stopping: %v", err)
	}
	if c := ts.chat(t, id).Chat; c.Model != "" {
		t.Fatalf("move while stopping changed the model to %q", c.Model)
	}
}

// A started serve whose socket never answers ends Call with ErrServeNotStarted after the 3 s budget.
func TestClientServeNotStarted(t *testing.T) {
	c := &Client{Socket: filepath.Join(shortRoot(t), "run.sock"), Cmd: []string{"/bin/sleep", "4"}}
	err := c.Call(context.Background(), Query{Op: "health"}, nil)
	if !errors.Is(err, ErrServeNotStarted) {
		t.Fatalf("Call = %v, want ErrServeNotStarted", err)
	}
}

// R3.1.E.M.F4: Codex's Forget keeps a chat whose turn runs; an idle chat goes with its thread, so a turn
// the old app-server then starts on that thread by itself (the self-wake gap) never comes out as the chat.
func TestCodexForget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	t.Run("running turn kept", func(t *testing.T) {
		f := newFakeCodex(t, "testdata/hand/codex/hang-turn.jsonl")
		if err := f.d.Start(ctx, StartOpts{ChatID: "c1", Cwd: "/tmp/project", Prompt: "hi"}); err != nil {
			t.Fatal(err)
		}
		f.wait(t, "run start", func(e Event) bool { return e.Kind == EventRunStart })
		if f.d.Forget("c1") {
			t.Fatal("Forget released a chat with its turn running")
		}
		f.d.mu.Lock()
		kept := f.d.chats["c1"] != nil
		f.d.mu.Unlock()
		if !kept {
			t.Fatal("Forget dropped a running chat")
		}
	})
	t.Run("idle chat and its thread dropped", func(t *testing.T) {
		f := newFakeCodex(t, "testdata/hand/codex/self-wake.jsonl")
		if !f.d.Forget("never-held") {
			t.Fatal("Forget of a chat the driver never held not released")
		}
		if err := f.d.Start(ctx, StartOpts{ChatID: "c1", Cwd: "/tmp/project", Prompt: "hi"}); err != nil {
			t.Fatal(err)
		}
		f.wait(t, "run end", func(e Event) bool { return e.Kind == EventRunEnd && e.ChatID == "c1" })
		for drained := false; !drained; { // the first turn's own events still queued (its user message)
			select {
			case e := <-f.d.Events():
				f.evs = append(f.evs, e)
			default:
				drained = true
			}
		}
		if !f.d.Forget("c1") {
			t.Fatal("Forget of an idle chat not released")
		}
		f.d.mu.Lock()
		_, kept := f.d.chats["c1"]
		f.d.mu.Unlock()
		if kept {
			t.Fatal("Forget released an idle chat but kept it")
		}
		// Opening another chat lets the fake go on: it starts turn-2 on thr-1 by itself, then answers.
		if err := f.d.Start(ctx, StartOpts{ChatID: "c2", Cwd: "/tmp/project"}); err != nil {
			t.Fatal(err)
		}
		n := len(f.evs)
		f.wait(t, "c2 session", func(e Event) bool { return e.Kind == EventSession && e.ChatID == "c2" })
		for _, e := range f.evs[n:] {
			if e.ChatID == "c1" && (e.Kind == EventRunStart || e.Kind == EventRunEnd) {
				t.Fatalf("the old thread's self-started turn reached serve as c1: %+v", e)
			}
		}
	})
}

// R3.Q.F2 #4: a failed turn keeps its error text (the run's own, else the run's last error event) in
// End.LastStderr, so the app can show why (Codex: not signed in).
func TestServeRunErrorKeepsText(t *testing.T) {
	resetHooks(t)
	ts := runServer(t, &Server{})
	id := scriptedChat(t, ts, nil)
	for _, c := range []struct{ errEvent, endText, status, want string }{
		{"", "Not signed in. Run codex login.", RunError, "Not signed in. Run codex login."},
		{"stream failed: 401", "", RunError, "stream failed: 401"},
		{"retrying after 429", "", RunDone, ""}, // a run that ends well keeps no earlier error
	} {
		ts.call(t, Query{Op: "send", ChatID: id, Text: "hi"}, nil)
		if c.errEvent != "" {
			ts.s.event("scripted", "", Event{Kind: EventError, ChatID: id, Text: c.errEvent})
		}
		ts.s.event("scripted", "", Event{Kind: EventRunEnd, ChatID: id, Status: c.status, Text: c.endText})
		if got := ts.chat(t, id).Chat.End.LastStderr; got != c.want {
			t.Errorf("End.LastStderr = %q, want %q", got, c.want)
		}
	}
}

// R3.Q.F2 #5, #7, #8: a refused start leaves no chat row; an empty send is refused before any start; a
// refused move is one serve.log line.
// A start with empty or whitespace-only text is refused like send: no run, no rows.
func TestServeEmptyStartRefused(t *testing.T) {
	resetHooks(t)
	ts := runServer(t, &Server{})
	var starts atomic.Int32
	scriptedChatWith(t, ts, &scriptedDriver{onStart: func(StartOpts) { starts.Add(1) }})
	for _, text := range []string{"", " \n\t"} {
		dir := projectDir(t)
		if err := ts.c.Call(context.Background(), Query{Op: "start", Provider: "scripted", Project: dir, Text: text}, nil); err == nil || err.Error() != errEmptySend.Error() {
			t.Fatalf("start %q: %v", text, err)
		}
		if ps, _ := ts.s.st.Projects(context.Background()); slices.ContainsFunc(ps, func(p Project) bool { return p.Path == dir }) {
			t.Fatalf("empty start %q wrote a project", text)
		}
	}
	if n := starts.Load(); n != 0 {
		t.Fatalf("empty starts ran %d runs", n)
	}
}

func TestServeRefusalsLeaveNothing(t *testing.T) {
	resetHooks(t)
	ts := runServer(t, &Server{})
	var starts atomic.Int32
	d := &scriptedDriver{start: make(chan error, 1), onStart: func(StartOpts) { starts.Add(1) }}
	id := scriptedChatWith(t, ts, d)
	dir := projectDir(t)
	d.start <- ErrUnsupportedVersion{Provider: "Codex", Version: "0.178.0"}
	if err := ts.c.Call(context.Background(), Query{Op: "start", Provider: "scripted", Project: dir, Text: "hi"}, nil); err == nil {
		t.Fatal("start with a refusing driver succeeded")
	}
	var l ListReply
	ts.call(t, Query{Op: "list"}, &l)
	if len(l.Projects) != 1 || l.Projects[0].ID != ts.chat(t, id).Chat.ProjectID {
		t.Fatalf("refused start in a new folder left its project: %+v", l.Projects)
	}
	// A project serve knew before the refused start stays, even with no chat.
	known := projectDir(t)
	kid, _ := ts.s.st.AddProject(context.Background(), known, "known")
	d.start <- ErrUnsupportedVersion{Provider: "Codex", Version: "0.178.0"}
	ts.c.Call(context.Background(), Query{Op: "start", Provider: "scripted", Project: known, Text: "hi"}, nil)
	if ps, _ := ts.s.st.Projects(context.Background()); !slices.ContainsFunc(ps, func(p Project) bool { return p.ID == kid }) {
		t.Fatal("refused start removed a project serve already knew")
	}
	ts.s.st.DeleteEmptyProject(context.Background(), kid)
	for _, p := range l.Projects {
		ts.call(t, Query{Op: "list", ProjectID: p.ID}, &l)
		for _, c := range l.Chats {
			if c.ID != id {
				t.Fatalf("refused start left chat %+v", c.Chat)
			}
		}
	}
	for _, text := range []string{"", " \n"} {
		if err := ts.c.Call(context.Background(), Query{Op: "send", ChatID: id, Text: text}, nil); err == nil || err.Error() != errEmptySend.Error() {
			t.Fatalf("send %q: %v", text, err)
		}
	}
	if n := starts.Load(); n != 2 {
		t.Fatalf("%d starts, want only the 2 refused ones", n)
	}
	ts.c.Call(context.Background(), Query{Op: "move", ChatID: id, Account: "nope"}, nil)
	b, _ := os.ReadFile(filepath.Join(ts.s.Root, "serve.log"))
	if n := strings.Count(string(b), "move "+id) + strings.Count(string(b), "refused move"); n != 1 {
		t.Fatalf("refused move logged %d times:\n%s", n, b)
	}
	// F7 #1: whitespace-only move text is refused before the chat moves.
	err := ts.c.Call(context.Background(), Query{Op: "move", ChatID: id, Model: "m2", Text: " "}, nil)
	if err == nil || err.Error() != errEmptySend.Error() || ts.chat(t, id).Chat.Model != "" {
		t.Fatalf("move with blank text: %v, model %q", err, ts.chat(t, id).Chat.Model)
	}
	// A start while stopping is refused by driver() before any row is written. (claim's stopping refusal, after
	// the rows, has no hook to reach; its cleanup is the same code as the refused-version start above.)
	ts.s.mu.Lock()
	ts.s.closing = true
	ts.s.mu.Unlock()
	if _, err := ts.s.startChat(context.Background(), Query{Provider: "scripted", Project: projectDir(t), Text: "hi"}); err != errStopping {
		t.Fatalf("start while stopping: %v", err)
	}
	ps, _ := ts.s.st.Projects(context.Background())
	if len(ps) != 1 || ps[0].Chats != 1 {
		t.Fatalf("start refused while stopping left rows: %+v", ps)
	}
}

// refusingDriver refuses a start whose prompt is "no".
type refusingDriver struct{ scriptedDriver }

func (d *refusingDriver) Start(ctx context.Context, o StartOpts) error {
	if o.Prompt == "no" {
		return ErrUnsupportedVersion{Provider: "Codex", Version: "0.178.0"}
	}
	return d.scriptedDriver.Start(ctx, o)
}

// A good start survives a concurrent refused start's cleanup in the same new folder: the cleanup used to
// delete the project between the good start's project and chat inserts (FK error). Racy by nature; the old
// code failed ~10 of 150 pairs.
func TestServeConcurrentStartsOneRefused(t *testing.T) {
	resetHooks(t)
	ts := runServer(t, &Server{})
	d := &refusingDriver{}
	scriptedChatWith(t, ts, &d.scriptedDriver)
	driversMu.Lock()
	drivers["scripted"] = func(Config) Driver { return d }
	driversMu.Unlock()
	for i := 0; i < 150; i++ {
		dir := projectDir(t)
		var wg sync.WaitGroup
		var good StartReply
		var goodErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			ts.c.Call(context.Background(), Query{Op: "start", Provider: "scripted", Project: dir, Text: "no"}, nil)
		}()
		go func() {
			defer wg.Done()
			goodErr = ts.c.Call(context.Background(), Query{Op: "start", Provider: "scripted", Project: dir, Text: "yes"}, &good)
		}()
		wg.Wait()
		if goodErr != nil {
			t.Fatalf("pair %d: good start failed: %v", i, goodErr)
		}
		c, err := ts.s.st.ChatByID(context.Background(), good.ChatID)
		ps, _ := ts.s.st.Projects(context.Background())
		if err != nil || !slices.ContainsFunc(ps, func(p Project) bool { return p.ID == c.ProjectID && p.Path == dir }) {
			t.Fatalf("pair %d: good chat %+v (%v) has no project row", i, c, err)
		}
	}
}

// wtRepo is a git repo on branch main with one commit; HOME and the worktree root are temp folders.
func wtRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", projectDir(t))
	dir := projectDir(t)
	wtGit(t, dir, "init", "-q", "-b", "main")
	wtGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x")
	return dir
}

func wtGit(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil && args[0] != "show-ref" {
		t.Fatalf("git %q: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out)), err
}

// wtDriver is a scripted driver that records each start's options and OnStart's info.
func wtDriver(t *testing.T, ts *testServe, d *scriptedDriver) (opts func() []StartOpts, infos func() []StartInfo) {
	t.Helper()
	var mu sync.Mutex
	var ops []StartOpts
	var is []StartInfo
	on := d.onStart
	d.onStart = func(o StartOpts) {
		mu.Lock()
		ops = append(ops, o)
		mu.Unlock()
		if on != nil {
			on(o)
		}
	}
	OnStart(func(i StartInfo) StartExtras { mu.Lock(); is = append(is, i); mu.Unlock(); return StartExtras{} })
	scriptedChatWith(t, ts, d)
	return func() []StartOpts { mu.Lock(); defer mu.Unlock(); return slices.Clone(ops) },
		func() []StartInfo { mu.Lock(); defer mu.Unlock(); return slices.Clone(is) }
}

// A start with a branch makes the worktree, stores it on the chat and launches the agent there; the
// project stays the repo, and Guard's root (StartInfo.Project) is the worktree.
func TestStartInWorktree(t *testing.T) {
	resetHooks(t)
	repo := wtRepo(t)
	ts := runServer(t, &Server{})
	opts, infos := wtDriver(t, ts, &scriptedDriver{})
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "scripted", Project: repo, Text: "hi", Branch: "tec-h/abc123"}, &st)
	c := ts.chat(t, st.ChatID).Chat
	if c.Branch != "tec-h/abc123" || filepath.Base(c.Worktree) != "tec-h-abc123" || !strings.HasPrefix(c.Worktree, os.Getenv("XDG_DATA_HOME")) {
		t.Fatalf("chat = %+v", c.Chat)
	}
	if b, _ := wtGit(t, c.Worktree, "symbolic-ref", "--short", "HEAD"); b != "tec-h/abc123" {
		t.Fatalf("worktree on %q", b)
	}
	if p := ts.s.projectPathOf(context.Background(), c.ProjectID); p != repo {
		t.Fatalf("project = %q, want the repo %q", p, repo)
	}
	if o := opts(); len(o) != 1 || o[0].Cwd != c.Worktree {
		t.Fatalf("StartOpts = %+v, want Cwd %s", o, c.Worktree)
	}
	if i := infos(); len(i) != 1 || i[0].Project != c.Worktree {
		t.Fatalf("StartInfo = %+v, want Project %s", i, c.Worktree)
	}
	// Without a branch nothing changes: the chat runs in the project.
	ts.call(t, Query{Op: "start", Provider: "scripted", Project: repo, Text: "hi"}, &st)
	if c := ts.chat(t, st.ChatID).Chat; c.Worktree != "" || c.Branch != "" || opts()[1].Cwd != repo {
		t.Fatalf("plain start: chat %+v, cwd %s", c.Chat, opts()[1].Cwd)
	}
}

// QA r1 #2: a worktree start writes the health line `start <chat> worktree <path>` to serve.log; a plain start none.
func TestStartWorktreeLogLine(t *testing.T) {
	resetHooks(t)
	repo := wtRepo(t)
	ts := runServer(t, &Server{})
	wtDriver(t, ts, &scriptedDriver{})
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "scripted", Project: repo, Text: "hi", Branch: "tec-h/log"}, &st)
	wt := ts.chat(t, st.ChatID).Chat.Worktree
	ts.call(t, Query{Op: "start", Provider: "scripted", Project: repo, Text: "hi"}, nil)
	b, _ := os.ReadFile(filepath.Join(ts.s.Root, "serve.log"))
	if n := strings.Count(string(b), " worktree "); n != 1 || !strings.Contains(string(b), " start "+st.ChatID+" worktree "+wt+" branch tec-h/log\n") {
		t.Fatalf("serve.log has %d worktree lines, want `start %s worktree %s`:\n%s", n, st.ChatID, wt, b)
	}
}

// F2 r1 #3: after a worktree is removed, the release op lets go of the idle agent held for a chat in it,
// with no send; a chat whose worktree still exists keeps its agent, and so does a running turn in a removed
// folder (never interrupted: its next send or serve's exit lets go).
func TestReleaseRemovedWorktree(t *testing.T) {
	resetHooks(t)
	repo := wtRepo(t)
	ts := runServer(t, &Server{})
	var mu sync.Mutex
	var released []string
	d := &scriptedDriver{forget: func(id string) bool { mu.Lock(); released = append(released, id); mu.Unlock(); return true }}
	wtDriver(t, ts, d)
	ids := map[string]string{}
	for _, b := range []string{"tec-h/gone", "tec-h/kept", "tec-h/busy"} {
		var st StartReply
		ts.call(t, Query{Op: "start", Provider: "scripted", Project: repo, Text: "hi", Branch: b}, &st)
		waitFor(t, "run start", func() bool { return ts.s.chatStatus(st.ChatID) == ChatRunning })
		if b != "tec-h/busy" {
			d.events <- Event{Kind: EventRunEnd, ChatID: st.ChatID, Status: RunDone}
			waitFor(t, "run end", func() bool { return ts.s.chatStatus(st.ChatID) == ChatIdle })
		}
		ids[b] = st.ChatID
	}
	for _, b := range []string{"tec-h/gone", "tec-h/busy"} {
		if err := os.RemoveAll(ts.chat(t, ids[b]).Chat.Worktree); err != nil {
			t.Fatal(err)
		}
	}
	ts.call(t, Query{Op: "release"}, nil)
	mu.Lock()
	got := slices.Clone(released)
	mu.Unlock()
	ts.s.mu.Lock()
	gone, kept, busy := ts.s.started[ids["tec-h/gone"]], ts.s.started[ids["tec-h/kept"]], ts.s.started[ids["tec-h/busy"]]
	ts.s.mu.Unlock()
	if !slices.Equal(got, []string{ids["tec-h/gone"]}) || gone != nil || kept == nil || busy == nil {
		t.Fatalf("released %v; hold of the removed chat %v, the kept chat %v, the running chat %v", got, gone != nil, kept != nil, busy != nil)
	}
	if n := d.stops.Load(); n != 0 {
		t.Fatalf("release interrupted %d turns", n)
	}
}

// QA r1 #1: a send to a chat whose worktree folder is gone is refused even while serve still holds the chat's
// agent: an idle one is let go (Forget); a running turn is interrupted, and like the real drivers the fake
// refuses Forget while the turn is open, so serve keeps its hold until a send after the run end lets go.
func TestSendWorktreeGoneLiveChild(t *testing.T) {
	resetHooks(t)
	repo := wtRepo(t)
	ts := runServer(t, &Server{})
	var mu sync.Mutex
	var released []string
	d := &scriptedDriver{forget: func(id string) bool {
		ts.s.mu.Lock()
		open := ts.s.runs[id] != nil
		ts.s.mu.Unlock()
		if !open {
			mu.Lock()
			released = append(released, id)
			mu.Unlock()
		}
		return !open
	}}
	wtDriver(t, ts, d)
	ctx := context.Background()
	// send sends to a removed worktree and checks the refusal, that no run started, the interrupts it caused,
	// and whether the driver let go of the chat and serve dropped its hold.
	send := func(id, wt, run string, interrupts int32, letGo bool) {
		t.Helper()
		stops := d.stops.Load()
		err := ts.c.Call(ctx, Query{Op: "send", ChatID: id, Text: "after removal"}, nil)
		if want := "This chat's worktree " + filepath.Base(wt) + " was removed. Start a new chat."; err == nil || err.Error() != want {
			t.Fatalf("send: %v, want %q", err, want)
		}
		if r, _, _ := ts.s.st.LatestRun(ctx, id); r.ID != run {
			t.Fatalf("the refused send started run %+v", r)
		}
		if n := d.stops.Load() - stops; n != interrupts {
			t.Fatalf("%d interrupts, want %d", n, interrupts)
		}
		mu.Lock()
		got := slices.Contains(released, id)
		mu.Unlock()
		ts.s.mu.Lock()
		held := ts.s.started[id] != nil
		ts.s.mu.Unlock()
		if got != letGo || held == letGo {
			t.Fatalf("released %v, serve holds the chat %v; want released %v", got, held, letGo)
		}
	}
	start := func(branch string) (id, wt, run string) {
		t.Helper()
		var st StartReply
		ts.call(t, Query{Op: "start", Provider: "scripted", Project: repo, Text: "hi", Branch: branch}, &st)
		waitFor(t, "run start", func() bool { return ts.s.chatStatus(st.ChatID) == ChatRunning })
		r, _, _ := ts.s.st.LatestRun(ctx, st.ChatID)
		return st.ChatID, ts.chat(t, st.ChatID).Chat.Worktree, r.ID
	}
	end := func(id string) {
		t.Helper()
		d.events <- Event{Kind: EventRunEnd, ChatID: id, Status: RunDone}
		waitFor(t, "run end", func() bool { return ts.s.chatStatus(id) == ChatIdle })
	}

	id, wt, run := start("tec-h/idle")
	end(id)
	os.RemoveAll(wt)
	send(id, wt, run, 0, true)

	id, wt, run = start("tec-h/busy")
	os.RemoveAll(wt)
	send(id, wt, run, 1, false) // interrupted; Forget refused while the turn is open: serve keeps its hold
	end(id)
	send(id, wt, run, 0, true) // the run ended: this refused send lets go

	// A stat error other than "not there" (here ENOTDIR: the folder's parent became a file) is returned as
	// is, and the agent is kept.
	id, wt, _ = start("tec-h/odd")
	end(id)
	if err := os.RemoveAll(filepath.Dir(wt)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Dir(wt), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := ts.c.Call(ctx, Query{Op: "send", ChatID: id, Text: "x"}, nil)
	ts.s.mu.Lock()
	held := ts.s.started[id] != nil
	ts.s.mu.Unlock()
	mu.Lock()
	got := slices.Contains(released, id)
	mu.Unlock()
	if err == nil || strings.Contains(err.Error(), "was removed") || got || !held {
		t.Fatalf("stat error: send %v, released %v, held %v", err, got, held)
	}
}

// A sub-agent of a worktree chat is stored in the parent's worktree, so a send to it never runs in the main checkout.
func TestSubagentWorktree(t *testing.T) {
	resetHooks(t)
	repo := wtRepo(t)
	ts := runServer(t, &Server{})
	d := &scriptedDriver{}
	wtDriver(t, ts, d)
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "scripted", Project: repo, Text: "hi", Branch: "tec-h/sub"}, &st)
	p := ts.chat(t, st.ChatID).Chat
	d.events <- Event{Kind: EventSubagent, ChatID: "sub1", ParentChatID: st.ChatID, Title: "helper"}
	var c Chat
	waitFor(t, "sub-agent row", func() bool {
		var err error
		c, err = ts.s.st.ChatByID(context.Background(), "sub1")
		return err == nil
	})
	if c.Worktree != p.Worktree || c.Branch != "tec-h/sub" || c.Worktree == "" {
		t.Fatalf("sub-agent row = %+v, parent worktree %q", c, p.Worktree)
	}
}

// A chat whose worktree folder is gone is refused with the exact copy; the agent never starts.
func TestLaunchWorktreeGone(t *testing.T) {
	resetHooks(t)
	repo := wtRepo(t)
	ts := runServer(t, &Server{})
	opts, _ := wtDriver(t, ts, &scriptedDriver{})
	var st StartReply
	ts.call(t, Query{Op: "start", Provider: "scripted", Project: repo, Text: "hi", Branch: "tec-h/gone"}, &st)
	wt := ts.chat(t, st.ChatID).Chat.Worktree
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	c, err := ts.s.st.AddProjectChat(context.Background(), repo, "r", Chat{Provider: "scripted", Worktree: wt, Branch: "tec-h/gone"})
	if err != nil {
		t.Fatal(err)
	}
	err = ts.c.Call(context.Background(), Query{Op: "send", ChatID: c.ID, Text: "hi"}, nil)
	if want := "This chat's worktree tec-h-gone was removed. Start a new chat."; err == nil || err.Error() != want {
		t.Fatalf("send: %v, want %q", err, want)
	}
	if n := len(opts()); n != 1 {
		t.Fatalf("%d starts, want only the first chat's", n)
	}
}

// A refused start removes its worktree and new branch only when its chat row went too; a chat that got
// content keeps both. A start with a branch outside a repo leaves no row.
func TestStartRefusedRemovesWorktree(t *testing.T) {
	resetHooks(t)
	repo := wtRepo(t)
	ts := runServer(t, &Server{})
	d := &scriptedDriver{start: make(chan error, 1)}
	d.onStart = func(o StartOpts) {
		if o.Prompt == "keep" {
			ts.s.st.AddMessage(context.Background(), o.ChatID, "", "user", "keep")
		}
	}
	wtDriver(t, ts, d)
	refused := ErrUnsupportedVersion{Provider: "Codex", Version: "0.178.0"}
	folder := func(b string) string {
		m, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_DATA_HOME"), "tec-h", "worktrees", "*", b))
		return strings.Join(m, " ")
	}
	branch := func(b string) bool {
		_, err := wtGit(t, repo, "show-ref", "--verify", "--quiet", "refs/heads/"+b)
		return err == nil
	}

	d.start <- refused
	if err := ts.c.Call(context.Background(), Query{Op: "start", Provider: "scripted", Project: repo, Text: "hi", Branch: "tec-h/drop"}, nil); err == nil {
		t.Fatal("refused start succeeded")
	}
	if f := folder("tec-h-drop"); f != "" || branch("tec-h/drop") {
		t.Fatalf("refused start left folder %q or its branch", f)
	}
	if l, _ := wtGit(t, repo, "worktree", "list", "--porcelain"); strings.Count(l, "worktree ") != 1 {
		t.Fatalf("worktree list:\n%s", l)
	}

	d.start <- refused
	if err := ts.c.Call(context.Background(), Query{Op: "start", Provider: "scripted", Project: repo, Text: "keep", Branch: "tec-h/keep"}, nil); err == nil {
		t.Fatal("refused start succeeded")
	}
	if f := folder("tec-h-keep"); f == "" || !branch("tec-h/keep") {
		t.Fatalf("a kept chat lost its folder %q or branch", f)
	}

	plain := projectDir(t)
	err := ts.c.Call(context.Background(), Query{Op: "start", Provider: "scripted", Project: plain, Text: "hi", Branch: "tec-h/x"}, nil)
	if err == nil || err.Error() != "Not a git repository." {
		t.Fatalf("start outside a repo: %v", err)
	}
	if ps, _ := ts.s.st.Projects(context.Background()); slices.ContainsFunc(ps, func(p Project) bool { return p.Path == plain }) {
		t.Fatal("start outside a repo left a project row")
	}
}
