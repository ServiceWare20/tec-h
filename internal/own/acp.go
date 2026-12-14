package own

// ACP driver (plan R3.1.H): drives any Agent Client Protocol agent over stdio with
// github.com/coder/acp-go-sdk (Apache-2.0, v0.20.0, U5). Ideas from openclaw/acpx (U6):
// one headless session per chat, history read from our store and never from the agent,
// model passthrough.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// acpCommands are the built-in ACP agents and their argv, confirmed 2026-12-13:
// `hermes acp` (local `hermes acp --help`), `opencode acp` (anomalyco/opencode help fixture
// cli/help/acp.txt), `gemini --acp` (google-gemini/gemini-cli config.ts; --experimental-acp is deprecated).
var acpCommands = map[string][]string{
	"gemini":   {"gemini", "--acp"},
	"hermes":   {"hermes", "acp"},
	"opencode": {"opencode", "acp"},
}

// acpCancelGrace is how long Interrupt waits for the agent's own "cancelled" reply before it
// stops waiting for the prompt (the run then ends interrupted; the agent's late reply is dropped).
// A var so a test can shorten it.
var acpCancelGrace = 5 * time.Second

func init() {
	for name, argv := range acpCommands {
		Register(name, func(c Config) Driver {
			a := slices.Clone(argv)
			if c.Bin != "" {
				a[0] = c.Bin
			}
			return newACP(name, c, a)
		})
	}
}

// ACPAgents lists the built-in ACP agents found on PATH; an agent not on PATH is not offered.
func ACPAgents() []string {
	var out []string
	for name, argv := range acpCommands {
		if _, err := exec.LookPath(argv[0]); err == nil {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// ACPAgentHealth is one agent's line in `setup --check`: sessions opened and protocol errors since start.
type ACPAgentHealth struct {
	Agent            string
	Sessions, Errors int64
}

var (
	acpStatsMu sync.Mutex
	acpStats   = map[string]*ACPAgentHealth{}
)

func acpCount(agent string, sessions, errs int64) {
	acpStatsMu.Lock()
	defer acpStatsMu.Unlock()
	s := acpStats[agent]
	if s == nil {
		s = &ACPAgentHealth{Agent: agent}
		acpStats[agent] = s
	}
	s.Sessions += sessions
	s.Errors += errs
}

func acpStat(agent string) ACPAgentHealth {
	acpStatsMu.Lock()
	defer acpStatsMu.Unlock()
	if s := acpStats[agent]; s != nil {
		return *s
	}
	return ACPAgentHealth{Agent: agent}
}

// acpErrCounter is the SDK's logger: it counts error records (bad JSON, ids, queue overflow)
// as protocol errors and drops the text, which may quote the agent's output.
type acpErrCounter string

func (acpErrCounter) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelError }
func (a acpErrCounter) Handle(context.Context, slog.Record) error {
	acpCount(string(a), 0, 1)
	return nil
}
func (a acpErrCounter) WithAttrs([]slog.Attr) slog.Handler { return a }
func (a acpErrCounter) WithGroup(string) slog.Handler      { return a }

// ACPHealth reports the agents on PATH with their counters.
func ACPHealth() []ACPAgentHealth {
	var out []ACPAgentHealth
	for _, a := range ACPAgents() {
		out = append(out, acpStat(a))
	}
	return out
}

type acpDriver struct {
	agent  string
	cfg    Config
	argv   []string
	events chan Event
	quit   chan struct{}

	mu      sync.Mutex
	chats   map[string]*acpChat
	dead    map[string]StartOpts // chats whose agent exited; Send restarts them with session/load
	stopped bool
	wg      sync.WaitGroup // every goroutine that may emit; Stop waits for it before closing events
}

func newACP(agent string, c Config, argv []string) *acpDriver {
	return &acpDriver{agent: agent, cfg: c, argv: argv, events: make(chan Event, 256), quit: make(chan struct{}),
		chats: map[string]*acpChat{}, dead: map[string]StartOpts{}}
}

// Health is this driver's line in `setup --check` (same method as the Claude driver).
func (d *acpDriver) Health() map[string]any {
	s := acpStat(d.agent)
	return map[string]any{"agent": d.agent, "sessions": s.Sessions, "protocol_errors": s.Errors}
}

func (d *acpDriver) Events() <-chan Event { return d.events }

func (d *acpDriver) emit(e Event) {
	e.At = time.Now()
	select {
	case d.events <- e:
	case <-d.quit:
	}
}

// goEmit runs f on a goroutine Stop waits for; false once the driver is stopped.
func (d *acpDriver) goEmit(f func()) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return false
	}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		f()
	}()
	return true
}

func (d *acpDriver) chat(id string) (*acpChat, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return nil, errors.New("own: acp driver stopped")
	}
	c := d.chats[id]
	if c == nil {
		return nil, fmt.Errorf("own: acp chat %s is not running", id)
	}
	return c, nil
}

func (d *acpDriver) Start(ctx context.Context, o StartOpts) error {
	for _, v := range []string{o.Cwd, o.Model, o.Resume} {
		if strings.HasPrefix(v, "-") {
			return fmt.Errorf("own: invalid argument %q", v)
		}
	}
	d.mu.Lock()
	if d.stopped || d.chats[o.ChatID] != nil {
		d.mu.Unlock()
		return fmt.Errorf("own: acp chat %s already running or driver stopped", o.ChatID)
	}
	argv := append(slices.Clone(d.argv), o.ExtraArgs...)
	cmd := exec.Command(argv[0], argv[1:]...) // not CommandContext: ctx bounds only this call
	cmd.Dir = o.Cwd
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "TEC_H_CHAT_ID=") }),
		"TEC_H_CHAT_ID="+o.ChatID)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stderr := &tailBuffer{}
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second // a tool's grandchild holding stderr open must not stall Wait
	stdin, err := cmd.StdinPipe()
	if err == nil {
		var stdout io.ReadCloser
		if stdout, err = cmd.StdoutPipe(); err == nil {
			err = cmd.Start() // closes both pipes when it fails
			if err == nil {
				c := &acpChat{d: d, id: o.ChatID, opts: o, cmd: cmd, stdin: stdin, stderr: stderr,
					exited: make(chan struct{}), perms: map[string]*acpPerm{}}
				c.conn = acp.NewClientSideConnection(c, acpStdin{stdin, c}, stdout)
				c.conn.SetLogger(slog.New(acpErrCounter(d.agent)))
				delete(d.dead, o.ChatID)
				d.chats[o.ChatID] = c
				d.wg.Add(2)
				go c.wait()
				go c.watchConn()
				d.mu.Unlock()
				return c.open(ctx, o)
			}
		} else {
			stdin.Close()
		}
	}
	d.mu.Unlock()
	acpCount(d.agent, 0, 1)
	return fmt.Errorf("own: start %s: %w", d.agent, err)
}

// Commands is the chat's latest list from its agent; false while the chat has no session (not started,
// session/new not answered yet, or the agent exited).
func (d *acpDriver) Commands(chatID string) ([]Command, bool) {
	d.mu.Lock()
	c := d.chats[chatID]
	d.mu.Unlock()
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sid == "" {
		return nil, false
	}
	out := make([]Command, 0, len(c.cmds))
	for _, a := range c.cmds {
		cmd := Command{Name: a.Name, Description: a.Description, Enabled: true}
		if a.Input != nil && a.Input.Unstructured != nil {
			cmd.Hint = a.Input.Unstructured.Hint
		}
		out = append(out, cmd)
	}
	return out, true
}

// Forget drops a chat with no turn running (serve's move) and reports whether the driver no longer holds it:
// its idle agent exits on stdin EOF, with no error event, and a later Start of the chat spawns afresh.
func (d *acpDriver) Forget(chatID string) bool {
	d.mu.Lock()
	c := d.chats[chatID]
	if c == nil {
		delete(d.dead, chatID)
	}
	d.mu.Unlock()
	if c == nil {
		return true
	}
	c.mu.Lock() // not under d.mu: c.mu is never held around d.mu's
	busy := c.cur != nil
	c.mu.Unlock()
	d.mu.Lock()
	if busy || d.chats[chatID] != c {
		d.mu.Unlock()
		return false
	}
	delete(d.chats, chatID)
	delete(d.dead, chatID)
	d.mu.Unlock()
	c.stdin.Close()
	return true
}

func (d *acpDriver) Send(ctx context.Context, chatID, text string) error {
	d.mu.Lock()
	o, dead := d.dead[chatID]
	d.mu.Unlock()
	if dead {
		o.Prompt = text
		return d.Start(ctx, o)
	}
	c, err := d.chat(chatID)
	if err != nil {
		return err
	}
	return c.turn(text)
}

// Answer takes {"optionId": "<one of the request's options>"}.
func (d *acpDriver) Answer(_ context.Context, chatID, requestID string, answer json.RawMessage) error {
	c, err := d.chat(chatID)
	if err != nil {
		return err
	}
	var a struct {
		OptionID string `json:"optionId"`
	}
	if err := json.Unmarshal(answer, &a); err != nil {
		return fmt.Errorf("own: acp answer: %w", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.perms[requestID]
	if p == nil {
		return fmt.Errorf("own: acp chat %s has no pending request %s", chatID, requestID)
	}
	if !slices.ContainsFunc(p.options, func(o acp.PermissionOption) bool { return string(o.OptionId) == a.OptionID }) {
		return fmt.Errorf("own: option %q was not offered", a.OptionID)
	}
	delete(c.perms, requestID)
	p.reply <- acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: acp.PermissionOptionId(a.OptionID)}}
	return nil
}

func (d *acpDriver) Interrupt(_ context.Context, chatID string) error {
	c, err := d.chat(chatID)
	if err != nil {
		return err
	}
	c.cancel()
	return nil
}

func (d *acpDriver) Stop(ctx context.Context) error {
	d.mu.Lock()
	if d.stopped {
		d.mu.Unlock()
		return nil
	}
	d.stopped = true
	chats := make([]*acpChat, 0, len(d.chats))
	for _, c := range d.chats {
		chats = append(chats, c)
	}
	d.mu.Unlock()

	for _, c := range chats {
		c.cancel()
		_ = c.stdin.Close() // ACP agents exit at end of input
	}
	for _, c := range chats {
		select {
		case <-c.exited:
		case <-ctx.Done():
		}
	}
	for _, c := range chats {
		c.kill()
	}
	close(d.quit)
	d.wg.Wait()
	close(d.events)
	return nil
}

// acpChat is one agent process and its one session; it is the acp.Client of that connection.
type acpChat struct {
	d      *acpDriver
	id     string
	opts   StartOpts
	cmd    *exec.Cmd
	stdin  io.Closer
	stderr *tailBuffer
	conn   *acp.ClientSideConnection
	exited chan struct{}

	mu     sync.Mutex
	sid    acp.SessionId
	cur    *acpTurn // the turn a run goroutine owns; nil when idle
	queue  []string // texts sent while a turn runs
	inTurn bool     // a prompt is with the agent: its updates count (not session/load's replay)
	text   strings.Builder
	perms  map[string]*acpPerm
	nreq   int
	cmds   []acp.AvailableCommand // the agent's latest available_commands_update; each replaces the last
}

// acpTurn is one prompt; its fields are guarded by acpChat.mu.
type acpTurn struct {
	text        string
	ctx         context.Context
	stop        context.CancelFunc
	interrupted bool
	written     bool // session/prompt is on the agent's stdin: a cancel sent now follows it
	cancelSent  bool
}

// acpStdin tells the chat when its session/prompt is written. The SDK writes one message per
// Write, under its write lock, and JSON escapes quotes inside strings, so the needle only
// matches the method field.
type acpStdin struct {
	io.WriteCloser
	c *acpChat
}

var promptMethod = []byte(`"method":"session/prompt"`)

func (w acpStdin) Write(p []byte) (int, error) {
	n, err := w.WriteCloser.Write(p)
	if bytes.Contains(p, promptMethod) {
		w.c.promptWritten()
	}
	return n, err
}

// promptWritten sends a cancel that waited for the prompt (on its own goroutine: the SDK's write lock is held here).
func (c *acpChat) promptWritten() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t := c.cur; t != nil {
		t.written = true
		if t.interrupted {
			c.sendCancel(t)
		}
	}
}

// sendCancel sends session/cancel once for t, and stops waiting for its prompt after
// acpCancelGrace (an agent may never answer). The caller holds c.mu.
func (c *acpChat) sendCancel(t *acpTurn) {
	if t.cancelSent {
		return
	}
	t.cancelSent = true
	sid := c.sid
	go func() { _ = c.conn.Cancel(context.Background(), acp.CancelNotification{SessionId: sid}) }()
	time.AfterFunc(acpCancelGrace, t.stop)
}

func newTurn(text string) *acpTurn {
	ctx, stop := context.WithCancel(context.Background())
	return &acpTurn{text: text, ctx: ctx, stop: stop}
}

type acpPerm struct {
	options []acp.PermissionOption
	reply   chan acp.RequestPermissionOutcome
}

// open runs initialize and session/new or session/load, sets the model, and starts the first prompt.
// On failure it kills the agent; the chat is then gone, not dead (no session to load).
func (c *acpChat) open(ctx context.Context, o StartOpts) error {
	sid, cfg, err := c.session(ctx, o)
	if err != nil {
		acpCount(c.d.agent, 0, 1)
		c.kill()
		return err
	}
	acpCount(c.d.agent, 1, 0)
	c.mu.Lock()
	c.sid = sid
	c.mu.Unlock()
	c.d.emit(Event{Kind: EventSession, ChatID: c.id, NativeID: string(sid)})
	if o.Model != "" && !c.setModel(ctx, sid, cfg, o.Model) {
		c.d.emit(Event{Kind: EventMessage, ChatID: c.id, Role: "system",
			Text: fmt.Sprintf("%s does not offer model %q; it uses its own default model", c.d.agent, o.Model)})
	}
	if o.Prompt != "" {
		return c.turn(o.Prompt)
	}
	return nil
}

func (c *acpChat) session(ctx context.Context, o StartOpts) (acp.SessionId, []acp.SessionConfigOption, error) {
	// No fs or terminal capability: the agent reads and writes files itself, under its own permissions.
	ini, err := c.conn.Initialize(ctx, acp.InitializeRequest{ProtocolVersion: acp.ProtocolVersionNumber})
	if err != nil {
		return "", nil, fmt.Errorf("own: %s initialize: %w", c.d.agent, err)
	}
	mcp := []acp.McpServer{} // R3.5: chats get no MCP servers from tec-h; never null on the wire
	if o.Resume == "" {
		s, err := c.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: o.Cwd, McpServers: mcp})
		if err != nil {
			return "", nil, fmt.Errorf("own: %s session/new: %w", c.d.agent, err)
		}
		return s.SessionId, s.ConfigOptions, nil
	}
	if !ini.AgentCapabilities.LoadSession {
		err := fmt.Errorf("own: %s can't resume after restart (no session/load)", c.d.agent)
		c.d.emit(Event{Kind: EventError, ChatID: c.id, Text: err.Error()})
		return "", nil, err
	}
	s, err := c.conn.LoadSession(ctx, acp.LoadSessionRequest{SessionId: acp.SessionId(o.Resume), Cwd: o.Cwd, McpServers: mcp})
	if err != nil {
		return "", nil, fmt.Errorf("own: %s session/load: %w", c.d.agent, err)
	}
	return acp.SessionId(o.Resume), s.ConfigOptions, nil
}

// setModel picks model through the session's "model" config option (ACP v1 has no other model
// call); false when the agent offers no such option or refuses the value.
func (c *acpChat) setModel(ctx context.Context, sid acp.SessionId, cfg []acp.SessionConfigOption, model string) bool {
	for _, o := range cfg {
		if s := o.Select; s != nil && s.Category != nil && *s.Category == acp.SessionConfigOptionCategoryModel {
			_, err := c.conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
				SessionId: sid, ConfigId: s.Id, Value: acp.SessionConfigValueId(model)}})
			return err == nil
		}
	}
	return false
}

// turn runs text now, or queues it behind the running turn (as the Claude driver does; ACP
// allows one prompt per session at a time). The user's message is emitted either way.
func (c *acpChat) turn(text string) error {
	user := Event{Kind: EventMessage, ChatID: c.id, Role: "user", Text: text}
	c.mu.Lock()
	if c.cur != nil {
		c.queue = append(c.queue, text)
		c.mu.Unlock()
		c.d.emit(user)
		return nil
	}
	t := newTurn(text)
	c.cur = t // set with its ctx under the lock, so cancel never sees a turn without one
	c.mu.Unlock()
	if !c.d.goEmit(func() { c.run(t, &user) }) {
		t.stop()
		c.mu.Lock()
		c.cur = nil
		c.mu.Unlock()
		return errors.New("own: acp driver stopped")
	}
	return nil
}

// run sends t, then each queued text, one run per prompt; user is emitted after the first run_start.
// The chat stays owned (cur != nil) until the last run_end is emitted, so a Send meanwhile queues.
func (c *acpChat) run(t *acpTurn, user *Event) {
	for {
		c.d.emit(Event{Kind: EventRunStart, ChatID: c.id})
		if user != nil {
			c.d.emit(*user)
			user = nil
		}
		c.mu.Lock()
		skip := t.interrupted // interrupted before the prompt went out: don't send it
		c.inTurn = !skip
		sid := c.sid
		c.mu.Unlock()
		var resp acp.PromptResponse
		var err error
		if !skip {
			resp, err = c.conn.Prompt(t.ctx, acp.PromptRequest{SessionId: sid, Prompt: []acp.ContentBlock{acp.TextBlock(t.text)}})
		}
		t.stop()
		// The SDK has delivered every update sent before the reply (acp-go-sdk #5); later ones are dropped.
		c.mu.Lock()
		c.inTurn = false
		interrupted := t.interrupted
		c.mu.Unlock()
		c.flush()
		end := Event{Kind: EventRunEnd, ChatID: c.id, Status: RunDone}
		switch {
		case interrupted || err == nil && resp.StopReason == acp.StopReasonCancelled:
			end.Status = RunInterrupted
		case err != nil:
			acpCount(c.d.agent, 0, 1)
			end.Status, end.Text = RunError, err.Error()
			c.exitInfo(&end)
		}
		c.d.emit(Event{Kind: EventTool, ChatID: c.id})
		c.d.emit(end)

		c.mu.Lock()
		select {
		case <-c.exited:
			// shortcut: texts queued behind a turn whose agent died are dropped (their user
			// messages were already emitted); the next Send restarts the chat.
			c.queue = nil
		default:
		}
		if len(c.queue) == 0 {
			c.cur = nil
			c.mu.Unlock()
			return
		}
		late := t.interrupted && !interrupted // an Interrupt during the emits above stops the next turn
		t = newTurn(c.queue[0])
		t.interrupted = late
		c.queue = c.queue[1:]
		c.cur = t
		c.mu.Unlock()
	}
}

// exitInfo fills a run end's exit fields when the connection broke because the agent exited
// (DECISION 02:07:32Z (b)); the watchConn kill bounds the wait.
func (c *acpChat) exitInfo(end *Event) {
	select {
	case <-c.conn.Done():
	default:
		return // the agent answered with an error; it is still running
	}
	<-c.exited
	end.ExitCode, end.Stderr = c.cmd.ProcessState.ExitCode(), c.stderr.String()
	if ws, ok := c.cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		end.Signal = ws.Signal().String()
	}
}

// flush emits the text gathered so far as one assistant message.
func (c *acpChat) flush() {
	c.mu.Lock()
	t := c.text.String()
	c.text.Reset()
	c.mu.Unlock()
	if t != "" {
		c.d.emit(Event{Kind: EventMessage, ChatID: c.id, Role: "assistant", Text: t})
	}
}

// cancel answers every pending permission "cancelled", as ACP requires, then sends session/cancel
// once the prompt is written (a cancel that reaches the agent first is ignored) and lets the agent
// finish its turn: its last chunks and "cancelled" reply stay with this turn. A turn whose prompt
// was not sent yet is not sent at all.
func (c *acpChat) cancel() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, p := range c.perms {
		p.reply <- acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}
		delete(c.perms, id)
	}
	if t := c.cur; t != nil {
		t.interrupted = true
		if t.written {
			c.sendCancel(t)
		}
	}
}

// kill ends the agent's whole process group, unless it already exited (its pid may be reused).
func (c *acpChat) kill() {
	select {
	case <-c.exited:
		return
	default:
	}
	_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
	<-c.exited
}

// watchConn kills an agent whose connection closed while it lives: the SDK's reader stopped
// (a stdout line over 10 MiB, a full notification queue) and the agent would hang on a full pipe.
func (c *acpChat) watchConn() {
	defer c.d.wg.Done()
	select {
	case <-c.conn.Done():
	case <-c.exited:
		return
	}
	select {
	case <-c.exited: // the agent exited and closed its stdout
		return
	case <-time.After(time.Second):
	}
	acpCount(c.d.agent, 0, 1)
	c.kill()
}

func (c *acpChat) wait() {
	defer c.d.wg.Done()
	err := c.cmd.Wait()
	close(c.exited)
	c.mu.Lock()
	sid := c.sid
	c.mu.Unlock()
	c.d.mu.Lock()
	stopping := c.d.stopped
	forgotten := c.d.chats[c.id] != c // Forget dropped it (Start never replaces a live chat)
	if !forgotten {
		delete(c.d.chats, c.id)
		if sid != "" { // the session opened: the next Send loads it again
			o := c.opts
			o.Resume, o.Prompt = string(sid), ""
			c.d.dead[c.id] = o
		}
	}
	c.d.mu.Unlock()
	if !stopping && !forgotten {
		c.d.emit(Event{Kind: EventError, ChatID: c.id, Text: fmt.Sprintf("%s exited: %v", c.d.agent, err)})
	}
}

// acp.Client: what the agent may ask of us.

func (c *acpChat) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	u := n.Update
	c.mu.Lock()
	if u.AvailableCommandsUpdate != nil { // agents send it right after session/new, outside a turn
		c.cmds = u.AvailableCommandsUpdate.AvailableCommands
	}
	if !c.inTurn {
		c.mu.Unlock()
		return nil
	}
	if u.AgentMessageChunk != nil && u.AgentMessageChunk.Content.Text != nil {
		c.text.WriteString(u.AgentMessageChunk.Content.Text.Text)
	}
	c.mu.Unlock()
	if u.ToolCall != nil {
		c.flush()
		c.d.emit(Event{Kind: EventTool, ChatID: c.id, Tool: u.ToolCall.Title})
	}
	return nil
}

func (c *acpChat) RequestPermission(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	payload, err := json.Marshal(p)
	if err != nil {
		return acp.RequestPermissionResponse{}, err
	}
	c.flush()
	c.mu.Lock()
	c.nreq++
	id := "p" + strconv.Itoa(c.nreq)
	perm := &acpPerm{options: p.Options, reply: make(chan acp.RequestPermissionOutcome, 1)}
	c.perms[id] = perm
	c.mu.Unlock()
	c.d.emit(Event{Kind: EventRequest, ChatID: c.id, RequestID: id, RequestKind: "approval", Payload: payload})
	select {
	case o := <-perm.reply:
		return acp.RequestPermissionResponse{Outcome: o}, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.perms, id)
		c.mu.Unlock()
		return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, nil
	}
}

// Not advertised in initialize, so a well-behaved agent never calls these.

func (c *acpChat) ReadTextFile(context.Context, acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	return acp.ReadTextFileResponse{}, acp.NewMethodNotFound("fs/read_text_file")
}
func (c *acpChat) WriteTextFile(context.Context, acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	return acp.WriteTextFileResponse{}, acp.NewMethodNotFound("fs/write_text_file")
}
func (c *acpChat) CreateTerminal(context.Context, acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, acp.NewMethodNotFound("terminal/create")
}
func (c *acpChat) KillTerminal(context.Context, acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, acp.NewMethodNotFound("terminal/kill")
}
func (c *acpChat) TerminalOutput(context.Context, acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, acp.NewMethodNotFound("terminal/output")
}
func (c *acpChat) ReleaseTerminal(context.Context, acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, acp.NewMethodNotFound("terminal/release")
}
func (c *acpChat) WaitForTerminalExit(context.Context, acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, acp.NewMethodNotFound("terminal/wait_for_exit")
}
func (c *acpChat) CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{}, acp.NewMethodNotFound("elicitation/create")
}
func (c *acpChat) CompleteElicitation(context.Context, acp.CompleteElicitationNotification) error {
	return nil
}
