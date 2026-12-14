package own

import (
	"bufio"
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The test binary doubles as a fake `claude` (os.Args[0] re-exec, the odysseus fake_agent pattern, U10):
// it replays a captured stdout fixture, waits for an answer after each can_use_tool request, and dumps
// its argv, env and every stdin line so the tests can check what the driver sent.
const (
	fakeFixtureEnv = "TEC_H_FAKE_CLAUDE"
	fakeDumpEnv    = "TEC_H_FAKE_DUMP"
	liveClaude     = "testdata/live/claude-2.1.346/"
	handClaude     = "testdata/hand/claude/"
)

func TestMain(m *testing.M) {
	if f := os.Getenv(fakeFixtureEnv); f != "" {
		fakeClaude(f, os.Getenv(fakeDumpEnv))
		os.Exit(0)
	}
	if d := os.Getenv(fakeLightEnv); d != "" {
		fakeLightCodex(d)
		os.Exit(0)
	}
	// No test may reach the real tec-h config, Claude home or Codex home, whatever the shell exports (a
	// shell's CLAUDE_CONFIG_DIR is the owner's real Claude home). A re-exec'd fake keeps the env its parent
	// test gave it (e.g. the driver's CODEX_HOME).
	if os.Getenv("TEC_H_TEST_HOME") != "" {
		os.Exit(m.Run())
	}
	tmp, err := os.MkdirTemp("", "own-test-home")
	if err != nil {
		panic(err)
	}
	for _, k := range []string{"TEC_H_TEST_HOME", "HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "CODEX_HOME", "CLAUDE_CONFIG_DIR"} {
		os.Setenv(k, tmp)
	}
	code := m.Run()
	os.RemoveAll(tmp)
	os.Exit(code)
}

func fakeClaude(fixture, dump string) {
	args, _ := json.Marshal(os.Args[1:])
	os.WriteFile(filepath.Join(dump, "argv.json"), args, 0o600)
	os.WriteFile(filepath.Join(dump, "env"), []byte(strings.Join(os.Environ(), "\n")), 0o600)
	log, _ := os.Create(filepath.Join(dump, "stdin.jsonl"))

	var outMu sync.Mutex
	out := func(b []byte) {
		outMu.Lock()
		os.Stdout.Write(append(b, '\n'))
		outMu.Unlock()
	}
	answers := make(chan string, 16) // request ids answered
	user := make(chan struct{}, 16)
	eof := make(chan struct{})
	var stall sync.Mutex // held once the fixture says hang: stdin is read no more
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(nil, 1<<20)
		for {
			stall.Lock()
			stall.Unlock()
			if !sc.Scan() {
				break
			}
			log.Write(append(sc.Bytes(), '\n'))
			var m struct {
				Type      string `json:"type"`
				RequestID string `json:"request_id"`
				Request   struct {
					Subtype string `json:"subtype"`
				} `json:"request"`
				Response struct {
					RequestID string `json:"request_id"`
				} `json:"response"`
			}
			json.Unmarshal(sc.Bytes(), &m)
			switch {
			case m.Type == "user":
				user <- struct{}{}
			case m.Type == "control_response":
				answers <- m.Response.RequestID
			case m.Type == "control_request" && m.Request.Subtype == "interrupt":
				out([]byte(`{"type":"control_response","response":{"subtype":"success","request_id":"` + m.RequestID + `"}}`))
				out([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"x","result":""}`))
			}
		}
		log.Close()
		close(eof)
	}()

	<-user
	b, _ := os.ReadFile(fixture)
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		switch line {
		case `{"fake":"exit"}`:
			os.Stderr.WriteString("fake claude: exit\n")
			os.Exit(1)
		case `{"fake":"hang"}`: // ignores stdin and its EOF until killed
			stall.Lock()
			time.Sleep(time.Hour) // not select{}: the runtime would call that a deadlock and exit
		}
		out([]byte(line))
		var m struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
		}
		json.Unmarshal([]byte(line), &m)
		if m.Type == "control_request" && m.RequestID != "" && !strings.Contains(line, `"subtype":"initialize"`) {
			for id := range answers {
				if id == m.RequestID {
					break
				}
			}
		}
	}
	<-eof
}

// fakeRun starts one chat on the fake claude replaying fixture and returns the driver, its event
// stream and the dump dir. Stop runs at cleanup and must close Events.
func fakeRun(t *testing.T, fixture string, o StartOpts) (*claude, <-chan Event, string) {
	t.Helper()
	dump := t.TempDir()
	abs, _ := filepath.Abs(fixture)
	t.Setenv(fakeFixtureEnv, abs)
	t.Setenv(fakeDumpEnv, dump)
	d := newClaude(Config{Account: "max", Home: filepath.Join(dump, "home"), Bin: os.Args[0]})
	if o.ChatID == "" {
		o.ChatID = "chat1"
	}
	if o.Cwd == "" {
		o.Cwd = dump
	}
	if o.Prompt == "" {
		o.Prompt = "Create hello.txt containing hi, ask before writing, and use one sub-agent to read README.txt."
	}
	if err := d.Start(context.Background(), o); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := d.Stop(ctx); err != nil {
			t.Errorf("Stop: %v", err)
		}
		closed := make(chan struct{})
		go func() {
			for range d.Events() { // drains; returns only once Stop closed it
			}
			close(closed)
		}()
		select {
		case <-closed:
		case <-time.After(10 * time.Second):
			t.Error("Events not closed after Stop")
		}
	})
	return d, d.Events(), dump
}

// until reads events until f returns true for one (the last event returned), failing after 10 s.
func until(t *testing.T, ch <-chan Event, f func(Event) bool) []Event {
	t.Helper()
	var got []Event
	timeout := time.After(10 * time.Second)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatalf("Events closed early; got %+v", got)
			}
			got = append(got, e)
			if f(e) {
				return got
			}
		case <-timeout:
			t.Fatalf("timed out; got %+v", got)
		}
	}
}

func rootEnd(e Event) bool { return e.Kind == EventRunEnd && e.ChatID == "chat1" }

func readLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func jsonEqual(a, b string) bool {
	var x, y any
	return json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
}

// TestClaudeLiveTurn replays the real 2.1.346 turn: session id, sub-agent row, requests under the
// parent chat, rate-limit windows, run end. The question gets the captured answer; the Bash request a
// bare deny and the Write request a bare allow, as the app sends them: the lines the driver writes
// must match the captured ones (the deny message text aside).
func TestClaudeLiveTurn(t *testing.T) {
	answers := map[string]json.RawMessage{
		"00000000-0000-4000-8000-000000000152": json.RawMessage(`{"behavior":"deny"}`),
		"00000000-0000-4000-8000-000000000182": json.RawMessage(`{"behavior":"allow"}`),
	}
	var answerLines []string
	for _, l := range readLines(t, liveClaude+"stdin.jsonl") {
		var m struct {
			Type     string `json:"type"`
			Response struct {
				RequestID string          `json:"request_id"`
				Response  json.RawMessage `json:"response"`
			} `json:"response"`
		}
		json.Unmarshal([]byte(l), &m)
		if m.Type == "control_response" {
			if answers[m.Response.RequestID] == nil {
				answers[m.Response.RequestID] = m.Response.Response
			}
			answerLines = append(answerLines, strings.Replace(l,
				"fixture run: only the temp project may be touched", "Permission to use Bash has been denied.", 1))
		}
	}

	d, ch, dump := fakeRun(t, liveClaude+"stdout.jsonl", StartOpts{})
	var all []Event
	for {
		evs := until(t, ch, func(e Event) bool { return e.Kind == EventRequest || rootEnd(e) })
		all = append(all, evs...)
		e := evs[len(evs)-1]
		if e.Kind != EventRequest {
			break
		}
		if e.ChatID != "chat1" {
			t.Errorf("request %s stored under %q, want the parent chat", e.RequestID, e.ChatID)
		}
		if err := d.Answer(context.Background(), "chat1", e.RequestID, answers[e.RequestID]); err != nil {
			t.Fatalf("Answer %s: %v", e.RequestID, err)
		}
		if err := d.Answer(context.Background(), "chat1", e.RequestID, answers[e.RequestID]); err == nil {
			t.Errorf("second Answer of %s accepted", e.RequestID)
		}
	}

	var kinds []string
	var sub Event
	childMsgs, assistant := 0, ""
	for _, e := range all {
		switch e.Kind {
		case EventSession:
			if e.NativeID != "00000000-0000-4000-8000-000000000003" {
				t.Errorf("native id %q", e.NativeID)
			}
		case EventSubagent:
			sub = e
		case EventRequest:
			kinds = append(kinds, e.RequestKind)
		case EventMessage:
			if sub.ChatID != "" && e.ChatID == sub.ChatID {
				childMsgs++
			}
			if e.ChatID == "chat1" && e.Role == "assistant" {
				assistant = e.Text
			}
		}
	}
	if sub.ParentChatID != "chat1" || sub.Title != "Read README.txt" || sub.ChatID == "" || sub.ChatID == "chat1" {
		t.Errorf("sub-agent event %+v", sub)
	}
	if childMsgs == 0 {
		t.Error("no message landed in the sub-agent chat")
	}
	if !slices.Equal(kinds, []string{"question", "approval", "approval"}) {
		t.Errorf("request kinds %v", kinds)
	}
	if !strings.HasPrefix(assistant, "`hello.txt` is created") {
		t.Errorf("last assistant message %q", assistant)
	}
	end := all[len(all)-1]
	if end.Status != RunDone || end.ErrorClass != "" {
		t.Errorf("run end %+v", end)
	}
	childEnded := slices.ContainsFunc(all, func(e Event) bool {
		return e.Kind == EventRunEnd && e.ChatID == sub.ChatID && e.Status == RunDone
	})
	if !childEnded {
		t.Error("sub-agent run not ended done")
	}

	// The real captured rate_limit_event: both windows with their exact reset times.
	var limits []Limit
	for _, e := range all {
		if e.Kind == EventLimit {
			limits = append(limits, *e.Limit)
		}
	}
	want := []Limit{
		{Account: "max", Window: "five_hour", UsedPct: 40, ResetsAt: time.Unix(1797130800, 0)},
		{Account: "max", Window: "seven_day", UsedPct: 29, ResetsAt: time.Unix(1797217200, 0)},
	}
	if len(limits) != 2 {
		t.Fatalf("limits %+v", limits)
	}
	for i := range want {
		l := limits[i]
		if l.Account != want[i].Account || l.Window != want[i].Window || !l.ResetsAt.Equal(want[i].ResetsAt) ||
			l.UsedPct < want[i].UsedPct-0.001 || l.UsedPct > want[i].UsedPct+0.001 || l.SeenAt.IsZero() {
			t.Errorf("limit %d = %+v, want %+v", i, l, want[i])
		}
	}

	// Answer lines on the child's stdin equal what the capture sent.
	var sent []string
	for _, l := range readLines(t, filepath.Join(dump, "stdin.jsonl")) {
		if strings.Contains(l, `"control_response"`) {
			sent = append(sent, l)
		}
	}
	if len(sent) != len(answerLines) {
		t.Fatalf("answer lines %v, want %v", sent, answerLines)
	}
	for i := range sent {
		if !jsonEqual(sent[i], answerLines[i]) {
			t.Errorf("answer line %d = %s, want %s", i, sent[i], answerLines[i])
		}
	}

	h := d.Health()
	if len(h["unknown_events"].(map[string]int)) != 0 || h["cli_version"] != "2.1.346" || h["cli_version_tested"] != true {
		t.Errorf("health %+v", h)
	}
}

func TestClaudeArgvAndEnv(t *testing.T) {
	t.Setenv("T3CODE_THREAD_ID", "leak")
	t.Setenv("CLAUDE_CONFIG_DIR", "/parent/home")
	t.Setenv("TEC_H_CHAT_ID", "parent-chat")
	_, ch, dump := fakeRun(t, handClaude+"interrupt.jsonl", StartOpts{Model: "sonnet", Resume: "sess-1",
		ExtraArgs: []string{"--settings", "/x/settings.json"}})
	parent := os.Environ()
	until(t, ch, func(e Event) bool { return e.Kind == EventMessage && e.Role == "assistant" })

	var argv []string
	b, _ := os.ReadFile(filepath.Join(dump, "argv.json"))
	json.Unmarshal(b, &argv)
	want := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--permission-prompt-tool=stdio", "--model", "sonnet", "--resume", "sess-1",
		"--settings", "/x/settings.json"}
	if !slices.Equal(argv, want) {
		t.Errorf("argv\n got %q\nwant %q", argv, want)
	}

	got := readLines(t, filepath.Join(dump, "env"))
	var wantEnv []string
	for _, kv := range parent {
		k, _, _ := strings.Cut(kv, "=")
		if k != "CLAUDE_CONFIG_DIR" && k != "TEC_H_CHAT_ID" && !strings.HasPrefix(k, "T3CODE_") {
			wantEnv = append(wantEnv, kv)
		}
	}
	wantEnv = append(wantEnv, "CLAUDE_CONFIG_DIR="+filepath.Join(dump, "home"), "TEC_H_CHAT_ID=chat1")
	slices.Sort(got)
	slices.Sort(wantEnv)
	if !slices.Equal(got, wantEnv) {
		t.Errorf("child env differs from parent env + CLAUDE_CONFIG_DIR + TEC_H_CHAT_ID")
	}
	for _, kv := range got {
		if strings.HasPrefix(kv, "T3CODE_") {
			t.Errorf("child env holds %s", kv)
		}
	}
}

func TestClaudeEnvDefaultHome(t *testing.T) {
	env := claudeEnv([]string{"A=1", "CLAUDE_CONFIG_DIR=/p", "T3CODE_X=y"}, "", "c9")
	if !slices.Equal(env, []string{"A=1", "TEC_H_CHAT_ID=c9"}) {
		t.Errorf("env %q", env)
	}
}

// TestClaudeUsageLimit: a rejected window turns the failed run into usage_limit with the window's reset
// time, even though the result line itself carries no reset (t3code #14169).
func TestClaudeUsageLimit(t *testing.T) {
	d, ch, _ := fakeRun(t, handClaude+"usage_limit.jsonl", StartOpts{})
	evs := until(t, ch, rootEnd)
	end := evs[len(evs)-1]
	if end.Status != RunError || end.ErrorClass != ErrorUsageLimit || !end.ResetAt.Equal(time.Unix(1797130800, 0)) {
		t.Errorf("run end %+v", end)
	}
	if lt, _ := d.Health()["last_usage_limit"].(time.Time); lt.IsZero() {
		t.Error("health has no last usage_limit")
	}
}

func TestClaudeUsageLimitWithoutReset(t *testing.T) {
	d := newClaude(Config{Account: "max"})
	c := newClaudeChat(StartOpts{ChatID: "c"})
	c.running = true
	evs, _ := d.handle(c, []byte(`{"type":"system","subtype":"api_retry","attempt":1,"max_retries":10,"retry_delay_ms":500,"error_status":429,"error":"rate_limit"}`))
	if len(evs) != 0 {
		t.Errorf("api_retry events %+v", evs)
	}
	evs, _ = d.handle(c, []byte(`{"type":"result","subtype":"success","is_error":true,"api_error_status":null,"result":"x"}`))
	end := evs[len(evs)-1]
	if end.Kind != EventRunEnd || end.ErrorClass != ErrorUsageLimit || !end.ResetAt.IsZero() {
		t.Errorf("run end %+v", end)
	}
	// An allowed window after a rejection clears it: a plain error stays a plain error.
	c.running = true
	d.handle(c, []byte(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":100,"rateLimitType":"five_hour"}}`))
	d.handle(c, []byte(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":200,"rateLimitType":"five_hour"}}`))
	evs, _ = d.handle(c, []byte(`{"type":"result","subtype":"error_during_execution","is_error":true}`))
	if end := evs[len(evs)-1]; end.Status != RunError || end.ErrorClass != "" {
		t.Errorf("run end after allowed %+v", end)
	}
}

func TestClaudeInterruptAndUnknown(t *testing.T) {
	d, ch, dump := fakeRun(t, handClaude+"interrupt.jsonl", StartOpts{})
	evs := until(t, ch, func(e Event) bool { return e.Kind == EventMessage && e.Role == "assistant" })
	for _, e := range evs {
		if e.Kind == EventTool && (e.CtxUsed != 1002) {
			t.Errorf("tool event %+v", e)
		}
	}
	if err := d.Interrupt(context.Background(), "chat1"); err != nil {
		t.Fatal(err)
	}
	evs = until(t, ch, rootEnd)
	if end := evs[len(evs)-1]; end.Status != RunInterrupted {
		t.Errorf("run end %+v", end)
	}
	if !slices.ContainsFunc(readLines(t, filepath.Join(dump, "stdin.jsonl")), func(l string) bool {
		return strings.Contains(l, `"subtype":"interrupt"`)
	}) {
		t.Error("no interrupt control_request sent")
	}
	h := d.Health()
	if h["unknown_events"].(map[string]int)["brand_new_event"] != 1 || h["cli_version_tested"] != false {
		t.Errorf("health %+v", h)
	}
}

func TestClaudeExitWithoutResult(t *testing.T) {
	d, ch, _ := fakeRun(t, handClaude+"crash.jsonl", StartOpts{})
	evs := until(t, ch, rootEnd)
	if end := evs[len(evs)-1]; end.Status != RunError || end.ExitCode != 1 || end.Signal != "" || end.Stderr != "fake claude: exit\n" {
		t.Errorf("run end %+v", end)
	}
	if !slices.ContainsFunc(evs, func(e Event) bool { return e.Kind == EventError }) {
		t.Error("no error event")
	}
	if d.Health()["runs_without_result"] != 1 {
		t.Errorf("health %+v", d.Health())
	}
}

// TestClaudeKilledMidRun: a child killed during a run ends it with the signal and exit code -1.
func TestClaudeKilledMidRun(t *testing.T) {
	d, ch, _ := fakeRun(t, handClaude+"hang.jsonl", StartOpts{})
	until(t, ch, func(e Event) bool { return e.Kind == EventSession })
	d.mu.Lock()
	pid := d.chats["chat1"].cmd.Process.Pid
	d.mu.Unlock()
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	evs := until(t, ch, rootEnd)
	if end := evs[len(evs)-1]; end.Status != RunError || end.Signal != "killed" || end.ExitCode != -1 {
		t.Errorf("run end %+v", end)
	}
}

// TestClaudeSubagentRequest: a sub-agent's can_use_tool names only its tool_use id; the driver links
// it through the earlier assistant line's parent_tool_use_id, keeps it on the parent chat and names
// the sub-agent (R3.1.C.F1, DECISION 02:07:32Z).
func TestClaudeSubagentRequest(t *testing.T) {
	d, ch, _ := fakeRun(t, handClaude+"subagent_request.jsonl", StartOpts{})
	evs := until(t, ch, func(e Event) bool { return e.Kind == EventRequest })
	var sub Event
	for _, e := range evs {
		if e.Kind == EventSubagent {
			sub = e
		}
	}
	req := evs[len(evs)-1]
	if sub.ChatID == "" || req.ChatID != "chat1" || req.NativeID != sub.ChatID || req.Title != "Write hello.txt" {
		t.Errorf("request %+v, sub-agent %+v", req, sub)
	}
	if err := d.Answer(context.Background(), "chat1", req.RequestID, json.RawMessage(`{"behavior":"allow"}`)); err != nil {
		t.Fatal(err)
	}
	until(t, ch, rootEnd)
}

// TestClaudeResumeOnRestart: a Send after the process exited starts it again on the same session.
func TestClaudeResumeOnRestart(t *testing.T) {
	d, ch, dump := fakeRun(t, handClaude+"exit_after_result.jsonl", StartOpts{})
	until(t, ch, rootEnd)
	for deadline := time.Now().Add(10 * time.Second); ; {
		d.mu.Lock()
		alive := d.chats["chat1"].alive
		d.mu.Unlock()
		if !alive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake claude did not exit")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := d.Send(context.Background(), "chat1", "again"); err != nil {
		t.Fatal(err)
	}
	until(t, ch, rootEnd)
	var argv []string
	b, _ := os.ReadFile(filepath.Join(dump, "argv.json"))
	json.Unmarshal(b, &argv)
	if i := slices.Index(argv, "--resume"); i < 0 || i+1 >= len(argv) || argv[i+1] != "00000000-0000-4000-8000-000000000040" {
		t.Errorf("restart argv %q", argv)
	}
}

// TestClaudeStopKills: a child that ignores stdin EOF, with a Send stuck on a full pipe, is killed
// once Stop's ctx ends; Stop returns and Events closes.
func TestClaudeStopKills(t *testing.T) {
	d, ch, _ := fakeRun(t, handClaude+"hang.jsonl", StartOpts{})
	until(t, ch, func(e Event) bool { return e.Kind == EventSession })
	drained := make(chan struct{})
	go func() {
		for range ch {
		}
		close(drained)
	}()
	d.mu.Lock()
	pid := d.chats["chat1"].cmd.Process.Pid
	d.mu.Unlock()
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) }) // leaves no hour-long fake when Stop fails
	sent := make(chan error, 1)
	go func() { sent <- d.Send(context.Background(), "chat1", strings.Repeat("x", 4<<20)) }()
	time.Sleep(200 * time.Millisecond) // let the Send block on the full pipe

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- d.Stop(ctx) }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return")
	}
	select {
	case <-drained:
	case <-time.After(5 * time.Second):
		t.Error("Events not closed")
	}
	select {
	case err := <-sent:
		if err == nil {
			t.Error("stuck Send returned no error")
		}
	case <-time.After(5 * time.Second):
		t.Error("stuck Send never returned")
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Errorf("child %d still there: %v", pid, err)
	}
}

// TestClaudeScanError: a stdout line over the cap ends the process and the run, counted in Health.
func TestClaudeScanError(t *testing.T) {
	old := claudeMaxLine
	claudeMaxLine = 512
	t.Cleanup(func() { claudeMaxLine = old })
	d, ch, _ := fakeRun(t, liveClaude+"stdout.jsonl", StartOpts{})
	evs := until(t, ch, rootEnd)
	if end := evs[len(evs)-1]; end.Status != RunError {
		t.Errorf("run end %+v", end)
	}
	h := d.Health()
	if h["unknown_events"].(map[string]int)["scan_error"] != 1 || h["runs_without_result"] != 1 {
		t.Errorf("health %+v", h)
	}
}

func TestClaudeRefuses(t *testing.T) {
	d := newClaude(Config{Bin: "/nonexistent/claude"})
	for _, o := range []StartOpts{
		{ChatID: "c", Cwd: "/tmp", Model: "--dangerously-skip-permissions"},
		{ChatID: "c", Cwd: "/tmp", Resume: "-x"},
		{ChatID: "c", Cwd: "-/tmp"},
		{ChatID: "c", Cwd: "/tmp", ExtraArgs: []string{"--bare"}},
		{ChatID: "", Cwd: "/tmp"},
	} {
		if err := d.Start(context.Background(), o); err == nil {
			t.Errorf("Start(%+v) accepted", o)
		}
	}
	if err := d.Answer(context.Background(), "c", "r", json.RawMessage(`{"behavior":"allow"}`)); err == nil {
		t.Error("Answer of an unknown request accepted")
	}
	c := newClaudeChat(StartOpts{ChatID: "c"})
	c.pending["r"] = claudePending{tool: "Bash", input: json.RawMessage(`{}`)}
	d.chats["c"] = c
	for _, a := range []string{`{"behavior":"maybe"}`, `[]`, `nope`} {
		if err := d.Answer(context.Background(), "c", "r", json.RawMessage(a)); err == nil {
			t.Errorf("Answer %s accepted", a)
		}
	}
}

// TestClaudeAllowFillsInput: an allow without updatedInput sends the tool's original input back,
// as claude-agent-sdk-python does.
// A deny without a message names the tool; keys other than behavior, updatedInput and message are
// dropped (updatedPermissions would write a lasting rule into the account's settings).
func TestClaudeAllowFillsInput(t *testing.T) {
	p := claudePending{tool: "Write", input: json.RawMessage(`{"file_path":"/p/a"}`)}
	for in, want := range map[string]string{
		`{"behavior":"allow"}`: `{"behavior":"allow","updatedInput":{"file_path":"/p/a"}}`,
		`{"behavior":"allow","updatedInput":{"answers":{"q":"a"}},"updatedPermissions":[{"type":"addRules","destination":"userSettings"}]}`: `{"behavior":"allow","updatedInput":{"answers":{"q":"a"}}}`,
		`{"behavior":"deny"}`:                                       `{"behavior":"deny","message":"Permission to use Write has been denied."}`,
		`{"behavior":"deny","message":"  "}`:                        `{"behavior":"deny","message":"Permission to use Write has been denied."}`,
		`{"behavior":"deny","message":"no","interrupt":true,"x":1}`: `{"behavior":"deny","message":"no"}`,
	} {
		got, err := claudeAnswer(json.RawMessage(in), p)
		if err != nil || !jsonEqual(string(got), want) {
			t.Errorf("claudeAnswer(%s) = %s %v, want %s", in, got, err, want)
		}
	}
}

// TestClaudeOpensNoFile: the driver reads no file at all (so nothing under the config home, where the
// login lives; never-list). Only setup's allowlist (R3.S4) reads there.
func TestClaudeOpensNoFile(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "claude.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && (pkg.Name == "os" || pkg.Name == "filepath") {
				switch sel.Sel.Name {
				case "Environ", "Getenv":
				default:
					if pkg.Name == "filepath" || strings.Contains("Open OpenFile ReadFile ReadDir Stat Lstat DirFS Create WriteFile", sel.Sel.Name) {
						t.Errorf("claude.go uses %s.%s", pkg.Name, sel.Sel.Name)
					}
				}
			}
		}
		return true
	})
}

func TestClaudeVersionTested(t *testing.T) {
	for v, want := range map[string]bool{"2.1.346": true, "2.1.400": true, "2.1.345": false, "2.2.0": false, "3.0.0": false, "": false, "x": false} {
		if claudeVersionTested(v) != want {
			t.Errorf("claudeVersionTested(%q) != %v", v, want)
		}
	}
}

func TestClaudeRegistered(t *testing.T) {
	if !slices.Contains(Providers(), "claude") {
		t.Error("claude driver not registered")
	}
}
