package own

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// The fake ACP agent: this test binary re-run with FAKE_ACP=1 (the os/exec helper-process
// pattern; jpolec/odysseus fake_agent idea), built on the SDK's own agent side.
// FAKE_ACP_LOG gets every byte the client wrote; FAKE_ACP_NOLOAD=1 hides loadSession;
// FAKE_ACP_MODELS="a,b" offers a model config option (current: a); FAKE_ACP_LATE=1 makes
// "burst" reply before its chunks (the old SDK bug #5/#8, for the ordering test's evidence);
// FAKE_ACP_CMDS=1 sends fakeCmds right after session/new; FAKE_ACP_HOLD=<path> then holds
// session/new's answer until that file exists.
func TestACPFakeAgent(t *testing.T) {
	if os.Getenv("FAKE_ACP") != "1" {
		t.Skip("helper process")
	}
	var in io.Reader = os.Stdin
	if p := os.Getenv("FAKE_ACP_LOG"); p != "" {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			os.Exit(2)
		}
		in = io.TeeReader(os.Stdin, f)
	}
	a := &fakeACPAgent{}
	if m := os.Getenv("FAKE_ACP_MODELS"); m != "" {
		a.models = strings.Split(m, ",")
		a.model = a.models[0]
	}
	a.conn = acp.NewAgentSideConnection(a, os.Stdout, in)
	<-a.conn.Done()
	os.Exit(0)
}

type fakeACPAgent struct {
	conn   *acp.AgentSideConnection
	n      int
	models []string
	model  string
}

func (a *fakeACPAgent) Initialize(context.Context, acp.InitializeRequest) (acp.InitializeResponse, error) {
	return acp.InitializeResponse{
		ProtocolVersion:   acp.ProtocolVersionNumber,
		AgentCapabilities: acp.AgentCapabilities{LoadSession: os.Getenv("FAKE_ACP_NOLOAD") != "1"},
	}, nil
}

var fakeCmds = []acp.AvailableCommand{
	{Name: "plan", Description: "Make a plan", Input: &acp.AvailableCommandInput{Unstructured: &acp.UnstructuredCommandInput{Hint: "goal"}}},
	{Name: "review", Description: "Review the diff"},
}

func (a *fakeACPAgent) commands(ctx context.Context, sid acp.SessionId, cs []acp.AvailableCommand) error {
	return a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: sid, Update: acp.SessionUpdate{
		AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{AvailableCommands: cs}}})
}

func (a *fakeACPAgent) NewSession(ctx context.Context, _ acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	a.n++
	r := acp.NewSessionResponse{SessionId: acp.SessionId("s" + strconv.Itoa(a.n))}
	if os.Getenv("FAKE_ACP_CMDS") == "1" { // agents send their list right after session/new, outside any turn
		if err := a.commands(ctx, r.SessionId, fakeCmds); err != nil {
			return r, err
		}
		for hold := os.Getenv("FAKE_ACP_HOLD"); hold != ""; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(hold); err == nil { // the test released session/new's answer
				break
			}
		}
	}
	if a.models != nil {
		var opts acp.SessionConfigSelectOptionsUngrouped
		for _, m := range a.models {
			opts = append(opts, acp.SessionConfigSelectOption{Name: m, Value: acp.SessionConfigValueId(m)})
		}
		cat := acp.SessionConfigOptionCategoryModel
		r.ConfigOptions = []acp.SessionConfigOption{{Select: &acp.SessionConfigOptionSelect{
			Id: "model", Name: "Model", Type: "select", Category: &cat, CurrentValue: acp.SessionConfigValueId(a.model),
			Options: acp.SessionConfigSelectOptions{Ungrouped: &opts},
		}}}
	}
	return r, nil
}

// LoadSession replays history the way real agents do; the driver must not store it again.
func (a *fakeACPAgent) LoadSession(ctx context.Context, p acp.LoadSessionRequest) (acp.LoadSessionResponse, error) {
	err := a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: p.SessionId, Update: acp.UpdateAgentMessageText("replayed")})
	return acp.LoadSessionResponse{}, err
}

func (a *fakeACPAgent) SetSessionConfigOption(_ context.Context, p acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	if v := p.ValueId; v != nil && v.ConfigId == "model" && slices.Contains(a.models, string(v.Value)) {
		a.model = string(v.Value)
		return acp.SetSessionConfigOptionResponse{}, nil
	}
	return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(map[string]any{"error": "unknown value"})
}

func (a *fakeACPAgent) say(ctx context.Context, sid acp.SessionId, text string) error {
	return a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: sid, Update: acp.UpdateAgentMessageText(text)})
}

func (a *fakeACPAgent) burst(ctx context.Context, sid acp.SessionId) error {
	for i := range 500 {
		if err := a.say(ctx, sid, strconv.Itoa(i)+"\n"); err != nil {
			return err
		}
	}
	return nil
}

func (a *fakeACPAgent) Prompt(ctx context.Context, p acp.PromptRequest) (acp.PromptResponse, error) {
	end := acp.PromptResponse{StopReason: acp.StopReasonEndTurn}
	text := ""
	if len(p.Prompt) > 0 && p.Prompt[0].Text != nil {
		text = p.Prompt[0].Text.Text
	}
	switch text {
	case "env":
		return end, a.say(ctx, p.SessionId, os.Getenv("TEC_H_CHAT_ID"))
	case "model":
		return end, a.say(ctx, p.SessionId, "model:"+a.model)
	case "cmds2":
		return end, a.commands(ctx, p.SessionId, []acp.AvailableCommand{{Name: "only", Description: "The new list"}})
	case "burst":
		if os.Getenv("FAKE_ACP_LATE") == "1" {
			go func() { time.Sleep(50 * time.Millisecond); _ = a.burst(context.Background(), p.SessionId) }()
			return end, nil
		}
		return end, a.burst(ctx, p.SessionId)
	case "tool":
		if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: p.SessionId, Update: acp.StartToolCall("call_1", "Read README.txt")}); err != nil {
			return end, err
		}
		return end, a.say(ctx, p.SessionId, "read it")
	case "perm":
		b, err := os.ReadFile("testdata/hand/acp/request_permission.json")
		if err != nil {
			return end, err
		}
		var req acp.RequestPermissionRequest
		if err := json.Unmarshal(b, &req); err != nil {
			return end, err
		}
		req.SessionId = p.SessionId
		// not ctx: ACP has the client answer "cancelled" on cancel, so the agent waits for that answer
		resp, err := a.conn.RequestPermission(context.Background(), req)
		if err != nil {
			return end, err
		}
		if resp.Outcome.Selected == nil {
			return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
		}
		return end, a.say(ctx, p.SessionId, "outcome:"+string(resp.Outcome.Selected.OptionId))
	case "die":
		os.Exit(3)
	case "huge": // one stdout line over the SDK's 10 MiB limit, then hang
		os.Stdout.Write(append(bytes.Repeat([]byte("x"), 11<<20), '\n'))
		select {}
	case "deaf": // ignores session/cancel and never replies
		select {}
	case "wait":
		<-ctx.Done() // the SDK cancels ctx on session/cancel
		// an agent finishes its turn after a cancel: this chunk belongs to the cancelled turn
		_ = a.say(context.Background(), p.SessionId, "late")
		return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
	}
	return end, a.say(ctx, p.SessionId, "echo:"+text)
}

func (a *fakeACPAgent) Cancel(context.Context, acp.CancelNotification) error { return nil }
func (a *fakeACPAgent) Authenticate(context.Context, acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	return acp.AuthenticateResponse{}, nil
}
func (a *fakeACPAgent) Logout(context.Context, acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}
func (a *fakeACPAgent) CloseSession(context.Context, acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	return acp.CloseSessionResponse{}, nil
}
func (a *fakeACPAgent) DeleteSession(context.Context, acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	return acp.DeleteSessionResponse{}, nil
}
func (a *fakeACPAgent) ListSessions(context.Context, acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	return acp.ListSessionsResponse{}, nil
}
func (a *fakeACPAgent) ResumeSession(context.Context, acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	return acp.ResumeSessionResponse{}, nil
}
func (a *fakeACPAgent) SetSessionMode(context.Context, acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error) {
	return acp.SetSessionModeResponse{}, nil
}

// newFakeACP is a driver whose agent is the fake above; it returns the client→agent wire log path.
func newFakeACP(t *testing.T) (*acpDriver, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "wire.jsonl")
	t.Setenv("FAKE_ACP", "1")
	t.Setenv("FAKE_ACP_LOG", log)
	d := newACP("fake", Config{Account: "a"}, []string{os.Args[0], "-test.run=^TestACPFakeAgent$"})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = d.Stop(ctx)
	})
	return d, log
}

func fakeOpts(o StartOpts) StartOpts {
	if o.ChatID == "" {
		o.ChatID = "c1"
	}
	if o.Cwd == "" {
		o.Cwd, _ = os.Getwd() // the fake agent reads its fixture relative to the package dir
	}
	return o
}

// startFake runs one chat on the fake agent.
func startFake(t *testing.T, o StartOpts) (*acpDriver, string) {
	t.Helper()
	d, log := newFakeACP(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.Start(ctx, fakeOpts(o)); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return d, log
}

// acpUntil reads events until one of kind arrives (10 s cap) and returns all events read, that one last.
func acpUntil(t *testing.T, d *acpDriver, kind EventKind) []Event {
	t.Helper()
	var seen []Event
	deadline := time.After(10 * time.Second)
	for {
		select {
		case e, ok := <-d.Events():
			if !ok {
				t.Fatalf("Events closed before %s; saw %+v", kind, seen)
			}
			seen = append(seen, e)
			if e.Kind == kind {
				return seen
			}
		case <-deadline:
			t.Fatalf("no %s within 10 s; saw %+v", kind, seen)
		}
	}
}

// messages returns the assistant texts; the user's own messages are checked where they matter.
func messages(evs []Event) []string {
	var out []string
	for _, e := range evs {
		if e.Kind == EventMessage && e.Role == "assistant" {
			out = append(out, e.Text)
		}
	}
	return out
}

func TestACPNewSessionEmptyMCPServersAndChatEnv(t *testing.T) {
	t.Setenv("TEC_H_CHAT_ID", "inherited-from-daemon") // the child's value must be the chat's, not the daemon's
	d, log := startFake(t, StartOpts{ChatID: "chat-7", Prompt: "env"})
	evs := acpUntil(t, d, EventRunEnd)
	if evs[0].Kind != EventSession || evs[0].NativeID != "s1" || evs[0].ChatID != "chat-7" {
		t.Fatalf("first event = %+v, want session s1 for chat-7", evs[0])
	}
	if got := messages(evs); !slices.Equal(got, []string{"chat-7"}) {
		t.Fatalf("agent saw TEC_H_CHAT_ID %q, want chat-7", got)
	}
	if end := evs[len(evs)-1]; end.Status != RunDone {
		t.Fatalf("run end = %+v", end)
	}
	wire, _ := os.ReadFile(log)
	if !bytes.Contains(wire, []byte(`"method":"session/new"`)) || !bytes.Contains(wire, []byte(`"mcpServers":[]`)) {
		t.Fatalf("session/new without mcpServers: [] on the wire:\n%s", wire)
	}
}

// #8 (out-of-order messages) and #5 (Prompt returning before its updates) regressions:
// 500 chunks arrive in order and all of them are in the message emitted before run_end.
// With FAKE_ACP_LATE=1 (an agent that replies before its chunks, as the old SDK delivered them)
// this test fails: verdicts/evidence/R31H-F1-ordering.txt.
func TestACPBurstOrderedAndBeforeRunEnd(t *testing.T) {
	d, _ := startFake(t, StartOpts{Prompt: "burst"})
	evs := acpUntil(t, d, EventRunEnd)
	var want strings.Builder
	for i := range 500 {
		fmt.Fprintf(&want, "%d\n", i)
	}
	if got := strings.Join(messages(evs), ""); got != want.String() {
		t.Fatalf("burst text out of order or incomplete: %d bytes, want %d", len(got), want.Len())
	}
}

func TestACPToolThenText(t *testing.T) {
	d, _ := startFake(t, StartOpts{Prompt: "tool"})
	evs := acpUntil(t, d, EventRunEnd)
	var tools []string
	for _, e := range evs {
		if e.Kind == EventTool {
			tools = append(tools, e.Tool)
		}
	}
	if !slices.Equal(tools, []string{"Read README.txt", ""}) || !slices.Equal(messages(evs), []string{"read it"}) {
		t.Fatalf("tools %q messages %q", tools, messages(evs))
	}
}

func TestACPPermissionRoundTrip(t *testing.T) {
	d, _ := startFake(t, StartOpts{Prompt: "perm"})
	req := acpUntil(t, d, EventRequest)
	r := req[len(req)-1]
	if r.RequestKind != "approval" || r.RequestID == "" || !bytes.Contains(r.Payload, []byte(`"Write hello.txt"`)) {
		t.Fatalf("request = %+v payload %s", r, r.Payload)
	}
	ctx := context.Background()
	if err := d.Answer(ctx, "c1", r.RequestID, json.RawMessage(`{"optionId":"not-offered"}`)); err == nil {
		t.Fatal("answer with an option the agent did not offer was accepted")
	}
	if err := d.Answer(ctx, "c1", r.RequestID, json.RawMessage(`{"optionId":"allow"}`)); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	evs := acpUntil(t, d, EventRunEnd)
	if !slices.Equal(messages(evs), []string{"outcome:allow"}) || evs[len(evs)-1].Status != RunDone {
		t.Fatalf("after answer: %+v", evs)
	}
	if err := d.Answer(ctx, "c1", r.RequestID, json.RawMessage(`{"optionId":"allow"}`)); err == nil {
		t.Fatal("second answer to the same request accepted")
	}
}

// Interrupt sends session/cancel and waits for the agent's own reply, so the cancelled turn keeps
// its last chunk ("late"), a pending permission is answered "cancelled" on the wire, and the
// chat stays usable.
func TestACPInterruptCancelsTurnAndPendingRequest(t *testing.T) {
	for _, prompt := range []string{"wait", "perm"} {
		t.Run(prompt, func(t *testing.T) {
			d, log := startFake(t, StartOpts{Prompt: prompt})
			if prompt == "perm" {
				acpUntil(t, d, EventRequest)
			} else {
				acpUntil(t, d, EventRunStart)
				time.Sleep(100 * time.Millisecond) // the prompt is with the agent
			}
			if err := d.Interrupt(context.Background(), "c1"); err != nil {
				t.Fatalf("Interrupt: %v", err)
			}
			evs := acpUntil(t, d, EventRunEnd)
			if end := evs[len(evs)-1]; end.Status != RunInterrupted {
				t.Fatalf("run end %+v, want interrupted", end)
			}
			wire, _ := os.ReadFile(log)
			if prompt == "perm" && !bytes.Contains(wire, []byte(`"outcome":"cancelled"`)) {
				t.Fatalf("pending permission not answered cancelled:\n%s", wire)
			}
			if prompt == "wait" && !slices.Equal(messages(evs), []string{"late"}) {
				t.Fatalf("cancelled turn messages %q, want the agent's last chunk", messages(evs))
			}
			if err := d.Send(context.Background(), "c1", "again"); err != nil {
				t.Fatalf("Send after interrupt: %v", err)
			}
			if got := messages(acpUntil(t, d, EventRunEnd)); !slices.Equal(got, []string{"echo:again"}) {
				t.Fatalf("after interrupt: %q", got)
			}
		})
	}
}

// code-check-R31H-r1 #1: an Interrupt straight after Start (before or while the prompt is written)
// never panics and always ends the run interrupted.
func TestACPInterruptRightAfterStart(t *testing.T) {
	d, _ := newFakeACP(t)
	for i := range 20 {
		id := "c" + strconv.Itoa(i)
		if err := d.Start(context.Background(), fakeOpts(StartOpts{ChatID: id, Prompt: "wait"})); err != nil {
			t.Fatal(err)
		}
		if err := d.Interrupt(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		evs := acpUntil(t, d, EventRunEnd)
		if end := evs[len(evs)-1]; end.ChatID != id || end.Status != RunInterrupted {
			t.Fatalf("try %d: run end %+v", i, end)
		}
	}
}

// code-check-R31H-r2 #1: an agent that ignores session/cancel still has its run ended
// (interrupted) after acpCancelGrace.
func TestACPInterruptDeafAgentEndsAfterGrace(t *testing.T) {
	old := acpCancelGrace
	acpCancelGrace = 300 * time.Millisecond
	t.Cleanup(func() { acpCancelGrace = old })
	d, log := startFake(t, StartOpts{Prompt: "deaf"})
	acpUntil(t, d, EventRunStart)
	time.Sleep(100 * time.Millisecond) // the prompt is with the agent
	at := time.Now()
	if err := d.Interrupt(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	evs := acpUntil(t, d, EventRunEnd)
	if end := evs[len(evs)-1]; end.Status != RunInterrupted {
		t.Fatalf("run end %+v, want interrupted", end)
	}
	if took := time.Since(at); took > 3*time.Second {
		t.Fatalf("run ended %v after Interrupt, want about the grace (300ms)", took)
	}
	if wire, _ := os.ReadFile(log); !bytes.Contains(wire, []byte(`"method":"session/cancel"`)) {
		t.Fatal("no session/cancel sent before giving up")
	}
}

// code-check-R31H-r2 #2: an Interrupt that lands before the prompt is written holds its cancel
// back (a cancel that reaches the agent first is ignored) and sends it once the write happens.
func TestACPCancelWaitsForPromptWrite(t *testing.T) {
	d, log := startFake(t, StartOpts{})
	d.mu.Lock()
	c := d.chats["c1"]
	d.mu.Unlock()
	cancels := func() int {
		wire, _ := os.ReadFile(log)
		return bytes.Count(wire, []byte(`"method":"session/cancel"`))
	}
	tr := newTurn("x")
	c.mu.Lock()
	c.cur = tr // a turn whose prompt is not written yet
	c.mu.Unlock()
	c.cancel()
	time.Sleep(200 * time.Millisecond)
	if n := cancels(); n != 0 {
		t.Fatalf("%d session/cancel sent before the prompt was written", n)
	}
	c.promptWritten()
	for deadline := time.Now().Add(5 * time.Second); cancels() == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("held-back session/cancel never sent after the prompt write")
		}
	}
	c.mu.Lock()
	c.cur = nil
	c.mu.Unlock()
	tr.stop()
}

// code-check-R31H-r1 #2: with a slow reader, a Send right after turn 1's reply is queued and
// turn 1's run_end comes before turn 2's run_start.
func TestACPRunEndBeforeNextRunStart(t *testing.T) {
	d, _ := newFakeACP(t)
	d.events = make(chan Event) // unbuffered: every emit waits for the reader
	replied := make(chan struct{})
	kinds := make(chan []EventKind)
	go func() {
		var ks []EventKind
		ends := 0
		for e := range d.events {
			ks = append(ks, e.Kind)
			if e.Kind == EventMessage && e.Role == "assistant" && ends == 0 {
				close(replied)
			}
			if e.Kind == EventRunEnd {
				if ends++; ends == 2 {
					kinds <- ks
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	if err := d.Start(context.Background(), fakeOpts(StartOpts{Prompt: "hi"})); err != nil {
		t.Fatal(err)
	}
	<-replied
	if err := d.Send(context.Background(), "c1", "next"); err != nil {
		t.Fatal(err)
	}
	var ks []EventKind
	select {
	case ks = <-kinds:
	case <-time.After(10 * time.Second):
		t.Fatal("no second run_end")
	}
	firstEnd := slices.Index(ks, EventRunEnd)
	starts := 0
	for i, k := range ks {
		if k == EventRunStart {
			if starts++; starts == 2 && i < firstEnd {
				t.Fatalf("turn 2 started before turn 1 ended: %v", ks)
			}
		}
	}
}

// Same contract as the Claude driver (1C HANDOFF): the driver emits run_start then the user's
// own message, and a Send while a turn runs is queued, not refused.
func TestACPEmitsUserMessageAndQueuesSend(t *testing.T) {
	d, _ := startFake(t, StartOpts{Prompt: "wait"})
	evs := acpUntil(t, d, EventMessage)
	if len(evs) != 3 || evs[1].Kind != EventRunStart || evs[2].Role != "user" || evs[2].Text != "wait" {
		t.Fatalf("start events %+v, want session, run_start, user message", evs)
	}
	if err := d.Send(context.Background(), "c1", "next"); err != nil {
		t.Fatalf("Send while busy: %v", err)
	}
	if e := acpUntil(t, d, EventMessage); e[len(e)-1].Role != "user" || e[len(e)-1].Text != "next" {
		t.Fatalf("queued send events %+v", e)
	}
	if err := d.Interrupt(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	// interrupt ends the running turn only; the queued one then runs, without the cancelled turn's text
	if e := acpUntil(t, d, EventRunEnd); e[len(e)-1].Status != RunInterrupted {
		t.Fatalf("first turn %+v", e)
	}
	evs = acpUntil(t, d, EventRunEnd)
	if !slices.Equal(messages(evs), []string{"echo:next"}) || evs[0].Kind != EventRunStart {
		t.Fatalf("queued turn %+v", evs)
	}
}

// crashAndRestart waits for the agent's exit and the failed run end, then Sends "again".
func crashAndRestart(t *testing.T, d *acpDriver, log string) Event {
	t.Helper()
	var crashed bool
	var end Event
	for timeout := time.After(15 * time.Second); !crashed || end.Kind == ""; {
		select {
		case e := <-d.Events():
			crashed = crashed || e.Kind == EventError && strings.Contains(e.Text, "exited")
			if e.Kind == EventRunEnd {
				end = e
			}
		case <-timeout:
			t.Fatalf("crashed %v, run end %+v", crashed, end)
		}
	}
	if err := d.Send(context.Background(), "c1", "again"); err != nil {
		t.Fatalf("Send to a dead chat: %v", err)
	}
	evs := acpUntil(t, d, EventRunEnd)
	if evs[0].Kind != EventSession || evs[0].NativeID != "s1" || !slices.Equal(messages(evs), []string{"echo:again"}) {
		t.Fatalf("respawn events %+v", evs)
	}
	if wire, _ := os.ReadFile(log); !bytes.Contains(wire, []byte(`"method":"session/load"`)) {
		t.Fatal("respawn did not session/load the old session")
	}
	return end
}

func TestACPSendRespawnsDeadChatWithLoad(t *testing.T) {
	d, log := startFake(t, StartOpts{Prompt: "die"})
	if end := crashAndRestart(t, d, log); end.Status != RunError || end.ExitCode != 3 {
		t.Fatalf("run end of the dead turn %+v, want error with exit code 3", end)
	}
}

// DECISION 02:07:32Z (b), as TestClaudeKilledMidRun.
func TestACPKilledMidRun(t *testing.T) {
	d, _ := startFake(t, StartOpts{Prompt: "wait"})
	acpUntil(t, d, EventRunStart)
	d.mu.Lock()
	pid := d.chats["c1"].cmd.Process.Pid
	d.mu.Unlock()
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	evs := acpUntil(t, d, EventRunEnd)
	if end := evs[len(evs)-1]; end.Status != RunError || end.Signal != "killed" || end.ExitCode != -1 {
		t.Fatalf("run end %+v", end)
	}
}

// code-check-R31H-r1 #5: a stdout line over the SDK's limit stops its reader; the driver kills the
// agent (else it hangs on a full pipe) and the next Send restarts the chat.
func TestACPReaderStopKillsAndRestarts(t *testing.T) {
	before := acpStat("fake").Errors
	d, log := startFake(t, StartOpts{Prompt: "huge"})
	crashAndRestart(t, d, log)
	if acpStat("fake").Errors <= before {
		t.Fatal("stopped reader not counted as a protocol error")
	}
}

func TestACPModel(t *testing.T) {
	notice := func(evs []Event) string {
		for _, e := range evs {
			if e.Kind == EventMessage && e.Role == "system" {
				return e.Text
			}
		}
		return ""
	}
	t.Run("offered", func(t *testing.T) {
		t.Setenv("FAKE_ACP_MODELS", "m1,m2")
		d, _ := startFake(t, StartOpts{Model: "m2", Prompt: "model"})
		evs := acpUntil(t, d, EventRunEnd)
		if !slices.Equal(messages(evs), []string{"model:m2"}) || notice(evs) != "" {
			t.Fatalf("events %+v", evs)
		}
	})
	for name, models := range map[string]string{"not offered": "m1", "no model option": ""} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FAKE_ACP_MODELS", models)
			d, _ := startFake(t, StartOpts{Model: "m9", Prompt: "hi"})
			evs := acpUntil(t, d, EventRunEnd)
			if n := notice(evs); !strings.Contains(n, `"m9"`) || !strings.Contains(n, "default model") {
				t.Fatalf("notice %q in %+v", n, evs)
			}
		})
	}
}

func TestACPResume(t *testing.T) {
	t.Run("loadSession", func(t *testing.T) {
		d, log := startFake(t, StartOpts{Resume: "s9", Prompt: "hi"})
		evs := acpUntil(t, d, EventRunEnd)
		if evs[0].Kind != EventSession || evs[0].NativeID != "s9" {
			t.Fatalf("first event %+v, want session s9", evs[0])
		}
		if got := messages(evs); !slices.Equal(got, []string{"echo:hi"}) {
			t.Fatalf("messages %q: replayed history must not be stored again", got)
		}
		if wire, _ := os.ReadFile(log); !bytes.Contains(wire, []byte(`"method":"session/load"`)) {
			t.Fatalf("no session/load on the wire:\n%s", wire)
		}
	})
	t.Run("no loadSession", func(t *testing.T) {
		t.Setenv("FAKE_ACP_NOLOAD", "1")
		d, _ := newFakeACP(t)
		err := d.Start(context.Background(), StartOpts{ChatID: "c1", Cwd: t.TempDir(), Resume: "s9", Prompt: "hi"})
		if err == nil || !strings.Contains(err.Error(), "can't resume after restart") {
			t.Fatalf("Start = %v, want can't resume after restart", err)
		}
	})
}

// Forget (serve's move) ends an idle chat's agent with no error event, so the chat starts again; a chat
// with a turn running is kept.
func TestACPForget(t *testing.T) {
	d, _ := startFake(t, StartOpts{Prompt: "wait"})
	acpUntil(t, d, EventRunStart)
	if !d.Forget("never-held") {
		t.Fatal("Forget of a chat the driver never held not released")
	}
	released := d.Forget("c1")
	d.mu.Lock()
	kept := d.chats["c1"] != nil
	d.mu.Unlock()
	if !kept || released {
		t.Fatalf("Forget of a chat with a turn running: kept %v, released %v", kept, released)
	}
	d.Interrupt(context.Background(), "c1")
	acpUntil(t, d, EventRunEnd)
	d.mu.Lock()
	pid := d.chats["c1"].cmd.Process.Pid
	d.mu.Unlock()
	if !d.Forget("c1") {
		t.Fatal("Forget of an idle chat not released")
	}
	waitFor(t, "forgotten agent exit", func() bool { return !processAlive(pid) })
	if err := d.Start(context.Background(), fakeOpts(StartOpts{Prompt: "hi"})); err != nil {
		t.Fatalf("Start after Forget: %v", err)
	}
	for _, e := range acpUntil(t, d, EventRunEnd) {
		if e.Kind == EventError {
			t.Fatalf("error event after Forget: %+v", e)
		}
	}
}

func TestACPStartTwiceRefused(t *testing.T) {
	d, _ := startFake(t, StartOpts{})
	if err := d.Start(context.Background(), fakeOpts(StartOpts{})); err == nil {
		t.Fatal("second Start of a running chat accepted")
	}
}

func TestACPStopClosesEventsAndEndsChild(t *testing.T) {
	d, _ := startFake(t, StartOpts{Prompt: "wait"})
	acpUntil(t, d, EventRunStart)
	d.mu.Lock()
	pid := d.chats["c1"].cmd.Process.Pid
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	for range d.Events() {
	}
	if processAlive(pid) {
		t.Fatalf("agent pid %d alive after Stop", pid)
	}
	if err := d.Send(context.Background(), "c1", "x"); err == nil {
		t.Fatal("Send after Stop succeeded")
	}
}

func processAlive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestACPRefusesFlagLikeValues(t *testing.T) {
	d := newACP("fake", Config{}, []string{"/bin/false"})
	defer d.Stop(context.Background())
	for _, o := range []StartOpts{{ChatID: "c", Cwd: "-x"}, {ChatID: "c", Cwd: "/", Model: "--yolo"}} {
		if err := d.Start(context.Background(), o); err == nil {
			t.Fatalf("Start(%+v) accepted a flag-like value", o)
		}
	}
}

func TestACPAgentsOnPathAndHealth(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hermes"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if got := ACPAgents(); !slices.Equal(got, []string{"hermes"}) {
		t.Fatalf("ACPAgents = %q, want only the one on PATH", got)
	}
	for _, p := range []string{"gemini", "hermes", "opencode"} {
		if !slices.Contains(Providers(), p) {
			t.Fatalf("provider %s not registered: %v", p, Providers())
		}
	}
	h := ACPHealth()
	if len(h) != 1 || h[0].Agent != "hermes" {
		t.Fatalf("ACPHealth = %+v", h)
	}
}

func TestACPHealthCountsSessionsAndErrors(t *testing.T) {
	before := acpStat("fake")
	d, _ := startFake(t, StartOpts{Prompt: "hi"})
	acpUntil(t, d, EventRunEnd)
	if err := d.Answer(context.Background(), "c1", "nope", json.RawMessage(`{}`)); err == nil {
		t.Fatal("answer to an unknown request accepted")
	}
	after := acpStat("fake")
	if after.Sessions != before.Sessions+1 {
		t.Fatalf("sessions %d → %d", before.Sessions, after.Sessions)
	}
	if h := d.Health(); h["agent"] != "fake" || h["sessions"] != after.Sessions || h["protocol_errors"] != after.Errors {
		t.Fatalf("Health() = %v, want %+v", h, after)
	}
	t.Setenv("FAKE_ACP", "") // the child prints "PASS" (not JSON) and exits
	d2 := newACP("fake", Config{}, []string{os.Args[0], "-test.run=^TestACPFakeAgent$"})
	defer d2.Stop(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d2.Start(ctx, StartOpts{ChatID: "c2", Cwd: t.TempDir()}); err == nil {
		t.Fatal("Start on a dead agent succeeded")
	}
	// one for the unparsable line (SDK logger), one for the failed start
	if got := acpStat("fake").Errors - after.Errors; got < 2 {
		t.Fatalf("protocol errors counted %d, want ≥ 2", got)
	}
}

// acpCmds waits up to 5 s for chat's list to equal want.
func acpCmds(t *testing.T, d *acpDriver, chatID string, want []Command) {
	t.Helper()
	var got []Command
	var ok bool
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got, ok = d.Commands(chatID); ok && slices.Equal(got, want) {
			return
		}
	}
	t.Fatalf("Commands = %+v, %v; want %+v, true", got, ok, want)
}

var fakeCmdsWant = []Command{
	{Name: "plan", Description: "Make a plan", Hint: "goal", Enabled: true},
	{Name: "review", Description: "Review the diff", Enabled: true},
}

func TestACPCommandsOutsideTurn(t *testing.T) {
	t.Setenv("FAKE_ACP_CMDS", "1")
	d, _ := newFakeACP(t)
	if cs, ok := d.Commands("c1"); ok || cs != nil {
		t.Fatalf("before Start: Commands = %+v, %v; want no session", cs, ok)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.Start(ctx, fakeOpts(StartOpts{})); err != nil { // no prompt: the list arrives outside a turn
		t.Fatalf("Start: %v", err)
	}
	acpCmds(t, d, "c1", fakeCmdsWant)
}

// The list arrives before session/new is answered: until then the chat has no session.
func TestACPCommandsBeforeSession(t *testing.T) {
	t.Setenv("FAKE_ACP_CMDS", "1")
	hold := filepath.Join(t.TempDir(), "release")
	t.Setenv("FAKE_ACP_HOLD", hold)
	d, _ := newFakeACP(t)
	started := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		started <- d.Start(ctx, fakeOpts(StartOpts{}))
	}()
	waitFor(t, "the list before session/new's answer", func() bool {
		c, err := d.chat("c1")
		if err != nil {
			return false
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.cmds) > 0
	})
	if cs, ok := d.Commands("c1"); ok || cs != nil {
		t.Fatalf("before session/new's answer: Commands = %+v, %v; want nil, false", cs, ok)
	}
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-started; err != nil {
		t.Fatalf("Start: %v", err)
	}
	acpCmds(t, d, "c1", fakeCmdsWant)
}

func TestACPCommandsReplace(t *testing.T) {
	t.Setenv("FAKE_ACP_CMDS", "1")
	d, _ := startFake(t, StartOpts{})
	acpCmds(t, d, "c1", fakeCmdsWant)
	if err := d.Send(context.Background(), "c1", "cmds2"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	acpUntil(t, d, EventRunEnd)
	acpCmds(t, d, "c1", []Command{{Name: "only", Description: "The new list", Enabled: true}})
}

// The op over the socket: an ACP chat's list, ok false for an unknown chat.
func TestServeCommandsOp(t *testing.T) {
	t.Setenv("FAKE_ACP_CMDS", "1")
	ts := runServer(t, &Server{})
	ctx := context.Background()
	c, err := ts.s.st.AddProjectChat(ctx, projectDir(t), "p", Chat{Provider: "gemini"})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := newFakeACP(t)
	if err := d.Start(ctx, fakeOpts(StartOpts{ChatID: c.ID})); err != nil {
		t.Fatalf("Start: %v", err)
	}
	acpCmds(t, d, c.ID, fakeCmdsWant)
	ts.s.mu.Lock()
	ts.s.drivers[driverKey("gemini", "")] = d // the gemini argv is not the fake's: put the fake in its place
	ts.s.mu.Unlock()

	var r CommandsReply
	ts.call(t, Query{Op: "commands", ChatID: c.ID}, &r)
	if !r.OK || !slices.Equal(r.Commands, fakeCmdsWant) {
		t.Fatalf("ACP chat: %+v", r)
	}
	r = CommandsReply{}
	ts.call(t, Query{Op: "commands", ChatID: "nope"}, &r)
	if r.OK || len(r.Commands) != 0 {
		t.Fatalf("unknown chat: %+v", r)
	}
}
