package own

// Claude driver (R3.1.C): the official `claude` binary in stream-json mode on the user's own login.
// Event mapping, sub-agent detection and usage-limit classification are borrowed from
// pingdotgg/t3code ClaudeAdapterV2.ts (MIT); the control protocol (can_use_tool, interrupt,
// allow without updatedInput) from anthropics/claude-agent-sdk-python (MIT).

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Claude Code versions the fixtures were captured from; outside this range chats still run and
// `setup --check` warns (Health cli_version_tested).
const claudeTestedMin, claudeTestedBelow = "2.1.346", "2.2.0"

func init() { Register("claude", func(c Config) Driver { return newClaude(c) }) }

type claude struct {
	cfg    Config
	events chan Event
	quit   chan struct{} // closed when Stop gives up waiting; unblocks emitters
	wg     sync.WaitGroup

	mu        sync.Mutex
	chats     map[string]*claudeChat
	stopped   bool
	version   string
	unknown   map[string]int
	noResult  int
	lastLimit time.Time
}

type claudeChat struct {
	id   string
	opts StartOpts
	cmd  *exec.Cmd
	inMu sync.Mutex
	in   io.WriteCloser

	alive, running, interrupting bool
	queued                       int // turns sent while one was running; each result starts the next
	native                       string
	seq                          int
	ctxMax                       int
	stderr                       *tailBuffer
	pending                      map[string]claudePending // native request id -> the request
	children                     map[string]string        // Agent tool_use id -> child chat id
	titles                       map[string]string        // child chat id -> title
	subTools                     map[string]string        // tool_use id made inside a sub-agent -> its child chat id
	open                         map[string]bool          // child chats with an open run
	limited                      bool                     // a 429 retry or a rate_limit assistant error this run
	rejected                     map[string]time.Time     // rate-limit type -> reset, while rejected
}

func newClaude(c Config) *claude {
	return &claude{cfg: c, events: make(chan Event, 256), quit: make(chan struct{}),
		chats: map[string]*claudeChat{}, unknown: map[string]int{}}
}

func newClaudeChat(o StartOpts) *claudeChat {
	return &claudeChat{id: o.ChatID, opts: o, pending: map[string]claudePending{}, children: map[string]string{},
		titles: map[string]string{}, subTools: map[string]string{}, open: map[string]bool{}, rejected: map[string]time.Time{}}
}

type claudePending struct {
	tool  string
	input json.RawMessage
}

// tailBuffer keeps the last 4 KiB written to it (the child's stderr).
type tailBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if n := len(t.b) - 4096; n > 0 {
		t.b = t.b[n:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

// claudeMaxLine caps one stdout line; a longer one ends the chat's process (a var so a test can lower it).
var claudeMaxLine = 64 << 20

var errClaudeStopped = errors.New("claude: driver stopped")

func (d *claude) Start(_ context.Context, o StartOpts) error {
	if o.ChatID == "" || o.Cwd == "" {
		return errors.New("claude: chat id and cwd are required")
	}
	for _, v := range []string{o.Model, o.Resume, o.Cwd} {
		if strings.HasPrefix(v, "-") {
			return fmt.Errorf("claude: invalid argument %q", v)
		}
	}
	if slices.Contains(o.ExtraArgs, "--bare") {
		return errors.New("claude: --bare is never used (it drops the subscription login)")
	}
	d.mu.Lock()
	if c := d.chats[o.ChatID]; c != nil && c.alive {
		d.mu.Unlock()
		return fmt.Errorf("claude: chat %s is already running", o.ChatID)
	}
	c := newClaudeChat(o)
	d.chats[o.ChatID] = c
	d.mu.Unlock()
	return d.spawnAndSend(c, o.Prompt)
}

// Forget drops a chat that has no turn running (serve's move) and reports whether the driver no longer holds
// it: the idle child exits on stdin EOF, silently, and a later Start of the chat spawns afresh.
func (d *claude) Forget(chatID string) bool {
	d.mu.Lock()
	c := d.chats[chatID]
	if c == nil || c.running {
		d.mu.Unlock()
		return c == nil
	}
	delete(d.chats, chatID)
	alive := c.alive
	d.mu.Unlock()
	if alive {
		c.inMu.Lock()
		c.in.Close()
		c.inMu.Unlock()
	}
	return true
}

func (d *claude) Send(_ context.Context, chatID, text string) error {
	d.mu.Lock()
	c := d.chats[chatID]
	d.mu.Unlock()
	if c == nil {
		return fmt.Errorf("claude: no chat %s", chatID)
	}
	return d.spawnAndSend(c, text)
}

// spawnAndSend starts c's process when it is not running (resuming its session) and sends one user turn.
func (d *claude) spawnAndSend(c *claudeChat, text string) error {
	d.mu.Lock()
	if d.stopped {
		d.mu.Unlock()
		return errClaudeStopped
	}
	if !c.alive {
		o := c.opts
		if c.native != "" {
			o.Resume = c.native
		}
		if err := d.spawn(c, o); err != nil {
			d.mu.Unlock()
			return err
		}
	}
	evs := []Event{{Kind: EventMessage, ChatID: c.id, Role: "user", Text: text}}
	if c.running {
		c.queued++
	} else {
		c.running = true
		evs = append([]Event{{Kind: EventRunStart, ChatID: c.id}}, evs...)
	}
	d.wg.Add(1) // Stop waits for this emit too
	d.mu.Unlock()
	defer d.wg.Done()
	d.emit(evs...)
	return c.write(map[string]any{"type": "user", "session_id": "", "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": text}})
}

// spawn starts the CLI for c; d.mu is held.
func (d *claude) spawn(c *claudeChat, o StartOpts) error {
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--permission-prompt-tool=stdio"}
	if o.Model != "" {
		args = append(args, "--model", o.Model)
	}
	if o.Resume != "" {
		args = append(args, "--resume", o.Resume)
	}
	args = append(args, o.ExtraArgs...)
	bin := d.cfg.Bin
	if bin == "" {
		bin = "claude"
	}
	cmd := exec.Command(bin, args...) // no ctx: the chat outlives the call that started it
	cmd.Dir = o.Cwd
	cmd.Env = claudeEnv(os.Environ(), d.cfg.Home, c.id)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stderr := &tailBuffer{}
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second // a tool's grandchild holding stderr open must not stall Wait
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("claude: start: %w", err)
	}
	c.cmd, c.in, c.stderr, c.alive, c.interrupting = cmd, in, stderr, true, false
	c.seq++
	initID := "tec-h-" + strconv.Itoa(c.seq)
	d.wg.Add(1)
	go d.read(c, cmd, out)
	// The pipe buffer takes this small line without blocking, so it is written under d.mu.
	return c.write(map[string]any{"type": "control_request", "request_id": initID,
		"request": map[string]any{"subtype": "initialize", "hooks": nil}})
}

// claudeEnv is the daemon's env (1E already removed T3CODE_*; dropped again here) plus the account's
// home, omitted for the default home, and the chat id Guard names the chat by.
func claudeEnv(parent []string, home, chatID string) []string {
	env := slices.DeleteFunc(slices.Clone(parent), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return k == "CLAUDE_CONFIG_DIR" || k == "TEC_H_CHAT_ID" || strings.HasPrefix(k, "T3CODE_")
	})
	if home != "" {
		env = append(env, "CLAUDE_CONFIG_DIR="+home)
	}
	return append(env, "TEC_H_CHAT_ID="+chatID)
}

func (c *claudeChat) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.inMu.Lock()
	defer c.inMu.Unlock()
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("claude: write to chat %s: %w", c.id, err)
	}
	return nil
}

func (d *claude) emit(evs ...Event) {
	for _, e := range evs {
		if e.At.IsZero() {
			e.At = time.Now()
		}
		select {
		case d.events <- e:
		case <-d.quit:
			return
		}
	}
}

func (d *claude) read(c *claudeChat, cmd *exec.Cmd, out io.Reader) {
	defer d.wg.Done()
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, min(64<<10, claudeMaxLine)), claudeMaxLine) // the cap is the larger of the two
	for sc.Scan() {
		evs, reply := d.handle(c, sc.Bytes())
		d.emit(evs...)
		if reply != nil {
			c.write(reply)
		}
	}
	scanErr := sc.Err()
	if scanErr != nil {
		// Nobody reads the pipe any more, so the child would block on its next write: end it.
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	err := cmd.Wait()
	d.mu.Lock()
	c.alive = false
	clear(c.pending)
	if scanErr != nil {
		d.unknown["scan_error"]++
	}
	var evs []Event
	if c.running {
		status := RunInterrupted
		if !c.interrupting || scanErr != nil {
			status = RunError
			d.noResult++
			why := err
			if scanErr != nil {
				why = scanErr
			}
			evs = append(evs, Event{Kind: EventError, ChatID: c.id, Text: fmt.Sprintf("claude exited without a result: %v", why)})
		}
		evs = append(evs, d.endRun(c, status, "", time.Time{})...)
		end := &evs[len(evs)-1]
		end.ExitCode, end.Stderr = cmd.ProcessState.ExitCode(), c.stderr.String()
		if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			end.Signal = ws.Signal().String()
		}
		c.queued = 0
	}
	d.mu.Unlock()
	d.emit(evs...)
}

// claudeLine holds the fields of one stdout line the driver reads.
type claudeLine struct {
	Type, Subtype   string
	SessionID       string `json:"session_id"`
	Version         string `json:"claude_code_version"`
	ParentToolUseID string `json:"parent_tool_use_id"`
	ToolUseID       string `json:"tool_use_id"`
	Description     string
	Status          string
	Error           string
	ErrorStatus     int             `json:"error_status"`
	IsError         bool            `json:"is_error"`
	APIErrorStatus  int             `json:"api_error_status"`
	RequestID       string          `json:"request_id"`
	Request         json.RawMessage `json:"request"`
	RateLimitInfo   *claudeRateInfo `json:"rate_limit_info"`
	APIErrorParams  struct {
		RateLimitInfo *claudeRateInfo `json:"rate_limit_info"`
	} `json:"api_error_params"`
	ModelUsage map[string]struct {
		ContextWindow int `json:"contextWindow"`
	} `json:"modelUsage"`
	Message struct {
		Content json.RawMessage
		Usage   struct {
			Input         int `json:"input_tokens"`
			CacheCreation int `json:"cache_creation_input_tokens"`
			CacheRead     int `json:"cache_read_input_tokens"`
		}
	}
}

type claudeRateInfo struct {
	Status, RateLimitType, OverageStatus string
	ResetsAt                             float64
	IsUsingOverage, OverageInUse         bool
	UnifiedWindows                       map[string]struct {
		Utilization float64
		ResetsAt    float64
	}
}

type claudeBlock struct {
	Type, Text, Name, ID string
}

// handle maps one stdout line to events and, for a control request tec-h does not serve, an error reply.
func (d *claude) handle(c *claudeChat, line []byte) ([]Event, any) {
	var m claudeLine
	if err := json.Unmarshal(line, &m); err != nil {
		d.mu.Lock()
		d.unknown["invalid_json"]++
		d.mu.Unlock()
		return nil, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	switch m.Type {
	case "system":
		switch m.Subtype {
		case "init":
			c.native, d.version = m.SessionID, m.Version
			return []Event{{Kind: EventSession, ChatID: c.id, NativeID: m.SessionID}}, nil
		case "task_started":
			_, evs := d.child(c, m.ToolUseID, m.Description)
			return evs, nil
		case "task_notification":
			id := c.children[m.ToolUseID]
			if !c.open[id] {
				return nil, nil
			}
			delete(c.open, id)
			status := map[string]string{"completed": RunDone, "failed": RunError, "killed": RunInterrupted}[m.Status]
			if status == "" {
				status = RunError
			}
			return []Event{{Kind: EventRunEnd, ChatID: id, Status: status}}, nil
		case "api_retry":
			c.limited = c.limited || m.ErrorStatus == 429
		case "status", "hook_started", "hook_response", "hook_progress", "thinking_tokens", "task_progress",
			"task_updated", "compact_boundary":
		default:
			d.unknown["system/"+m.Subtype]++
		}
	case "stream_event", "control_response", "keep_alive":
	case "assistant":
		chat, evs := d.child(c, m.ParentToolUseID, "")
		if m.Error == "rate_limit" {
			c.limited = true
			if info := m.APIErrorParams.RateLimitInfo; info != nil {
				c.applyRate(info)
			}
		}
		var blocks []claudeBlock
		json.Unmarshal(m.Message.Content, &blocks)
		for _, b := range blocks {
			switch b.Type {
			case "text":
				evs = append(evs, Event{Kind: EventMessage, ChatID: chat, Role: "assistant", Text: b.Text})
			case "tool_use":
				if chat != c.id && b.ID != "" {
					c.subTools[b.ID] = chat // its can_use_tool names only this id
				}
				u := m.Message.Usage
				evs = append(evs, Event{Kind: EventTool, ChatID: chat, Tool: b.Name,
					CtxUsed: u.Input + u.CacheCreation + u.CacheRead, CtxMax: c.ctxMax})
			}
		}
		if len(blocks) > 0 && blocks[0].Type == "text" && m.ParentToolUseID == "" {
			u := m.Message.Usage
			evs = append(evs, Event{Kind: EventTool, ChatID: chat, CtxUsed: u.Input + u.CacheCreation + u.CacheRead, CtxMax: c.ctxMax})
		}
		return evs, nil
	case "user":
		if m.ParentToolUseID == "" {
			return nil, nil // our own prompt (emitted at send), tool results, synthetic lines
		}
		chat, evs := d.child(c, m.ParentToolUseID, "")
		var blocks []claudeBlock
		if json.Unmarshal(m.Message.Content, &blocks) != nil {
			var s string
			if json.Unmarshal(m.Message.Content, &s) == nil {
				blocks = []claudeBlock{{Type: "text", Text: s}}
			}
		}
		for _, b := range blocks {
			if b.Type == "text" {
				evs = append(evs, Event{Kind: EventMessage, ChatID: chat, Role: "user", Text: b.Text})
			}
		}
		return evs, nil
	case "rate_limit_event":
		info := m.RateLimitInfo
		if info == nil {
			return nil, nil
		}
		var evs []Event
		names := make([]string, 0, len(info.UnifiedWindows))
		for n := range info.UnifiedWindows {
			names = append(names, n)
		}
		slices.Sort(names)
		now := time.Now()
		for _, n := range names {
			w := info.UnifiedWindows[n]
			evs = append(evs, Event{Kind: EventLimit, ChatID: c.id, Limit: &Limit{Account: d.cfg.Account, Window: n,
				UsedPct: w.Utilization * 100, ResetsAt: unixTime(w.ResetsAt), SeenAt: now}})
		}
		c.applyRate(info)
		return evs, nil
	case "control_request":
		var r struct {
			Subtype   string
			ToolName  string          `json:"tool_name"`
			ToolUseID string          `json:"tool_use_id"`
			Input     json.RawMessage `json:"input"`
		}
		json.Unmarshal(m.Request, &r)
		if r.Subtype != "can_use_tool" || m.RequestID == "" {
			d.unknown["control_request/"+r.Subtype]++
			return nil, map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "error", "request_id": m.RequestID, "error": "unsupported by tec-h"}}
		}
		c.pending[m.RequestID] = claudePending{tool: r.ToolName, input: r.Input}
		kind := "approval"
		if r.ToolName == "AskUserQuestion" {
			kind = "question"
		}
		// Sub-agent requests too go under the chat that owns the run, naming the sub-agent
		// (manager DECISIONs 2026-12-13T01:49:40Z and 02:07:32Z).
		e := Event{Kind: EventRequest, ChatID: c.id, RequestID: m.RequestID, RequestKind: kind, Payload: m.Request}
		if sub, ok := c.subTools[r.ToolUseID]; ok {
			e.NativeID, e.Title = sub, c.titles[sub]
		}
		return []Event{e}, nil
	case "result":
		for _, u := range m.ModelUsage {
			c.ctxMax = max(c.ctxMax, u.ContextWindow)
		}
		if !c.running {
			return nil, nil
		}
		status, class, reset := RunDone, "", time.Time{}
		switch {
		case c.interrupting:
			status = RunInterrupted
		case m.IsError || m.Subtype != "success":
			status = RunError
			if m.APIErrorStatus == 429 || c.limited || len(c.rejected) > 0 {
				class = ErrorUsageLimit
				for _, t := range c.rejected {
					if t.After(reset) {
						reset = t
					}
				}
				d.lastLimit = time.Now()
			}
		}
		evs := d.endRun(c, status, class, reset)
		if c.queued > 0 {
			c.queued--
			c.running = true
			evs = append(evs, Event{Kind: EventRunStart, ChatID: c.id})
		}
		return evs, nil
	default:
		d.unknown[m.Type]++
	}
	return nil, nil
}

// endRun closes c's run and any sub-agent run still open; d.mu is held.
func (d *claude) endRun(c *claudeChat, status, class string, reset time.Time) []Event {
	var evs []Event
	for id := range c.open {
		evs = append(evs, Event{Kind: EventRunEnd, ChatID: id, Status: status})
	}
	clear(c.open)
	evs = append(evs, Event{Kind: EventTool, ChatID: c.id},
		Event{Kind: EventRunEnd, ChatID: c.id, Status: status, ErrorClass: class, ResetAt: reset})
	c.running, c.interrupting, c.limited = false, false, false
	clear(c.rejected)
	return evs
}

// child returns the chat a line with parent tool-use id belongs to, creating the sub-agent chat
// (and its run) the first time; d.mu is held.
// shortcut: every sub-agent is a child of the root chat, also a sub-agent's own sub-agent (the line
// names only the Agent tool use); nest them when a fixture shows a depth-2 parent link.
func (d *claude) child(c *claudeChat, toolUseID, title string) (string, []Event) {
	if toolUseID == "" {
		return c.id, nil
	}
	if id, ok := c.children[toolUseID]; ok {
		if title != "" {
			c.titles[id] = title
		}
		return id, nil
	}
	id := newID()
	c.children[toolUseID] = id
	c.titles[id] = title
	c.open[id] = true
	return id, []Event{{Kind: EventSubagent, ChatID: id, ParentChatID: c.id, Title: title},
		{Kind: EventRunStart, ChatID: id}}
}

// applyRate records a rejected window's reset, or clears it once allowed (t3code's rule: overage in
// use counts as allowed).
func (c *claudeChat) applyRate(info *claudeRateInfo) {
	overage := info.OverageStatus == "allowed" || info.OverageStatus == "allowed_warning" || info.IsUsingOverage || info.OverageInUse
	typ := info.RateLimitType
	if typ == "" {
		typ = "unknown"
	}
	switch {
	case info.Status == "rejected" && !overage:
		c.rejected[typ] = unixTime(info.ResetsAt)
	case info.Status == "allowed" || info.Status == "allowed_warning" || overage:
		delete(c.rejected, typ)
	}
}

func unixTime(sec float64) time.Time {
	if sec <= 0 || sec > 1e12 {
		return time.Time{}
	}
	return time.Unix(int64(sec), 0)
}

func (d *claude) Answer(_ context.Context, chatID, requestID string, answer json.RawMessage) error {
	d.mu.Lock()
	c := d.chats[chatID]
	var p claudePending
	ok := false
	if c != nil {
		p, ok = c.pending[requestID]
	}
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("claude: no pending request %s in chat %s", requestID, chatID)
	}
	resp, err := claudeAnswer(answer, p)
	if err != nil {
		return err
	}
	d.mu.Lock()
	_, still := c.pending[requestID]
	delete(c.pending, requestID)
	d.mu.Unlock()
	if !still {
		return fmt.Errorf("claude: request %s already answered", requestID)
	}
	return c.write(map[string]any{"type": "control_response",
		"response": map[string]any{"subtype": "success", "request_id": requestID, "response": resp}})
}

// claudeAnswer builds the CLI's permission result from a client's answer, as claude-agent-sdk-python
// does: allow carries updatedInput (the tool's own input when the client sent none), deny carries a
// message (a fixed one naming the tool when blank; the API refuses empty content). Any other key, such
// as updatedPermissions (a lasting rule in the account's settings), is dropped.
func claudeAnswer(answer json.RawMessage, p claudePending) (json.RawMessage, error) {
	var a struct {
		Behavior     string          `json:"behavior"`
		UpdatedInput json.RawMessage `json:"updatedInput"`
		Message      string          `json:"message"`
	}
	if err := json.Unmarshal(answer, &a); err != nil {
		return nil, fmt.Errorf("claude: answer is not a JSON object: %w", err)
	}
	switch a.Behavior {
	case "allow":
		if len(a.UpdatedInput) == 0 || string(a.UpdatedInput) == "null" {
			a.UpdatedInput = p.input
		}
		if len(a.UpdatedInput) == 0 {
			a.UpdatedInput = json.RawMessage(`{}`)
		}
		return json.Marshal(map[string]any{"behavior": "allow", "updatedInput": a.UpdatedInput})
	case "deny":
		if strings.TrimSpace(a.Message) == "" {
			a.Message = "Permission to use " + p.tool + " has been denied."
		}
		return json.Marshal(map[string]any{"behavior": "deny", "message": a.Message})
	}
	return nil, fmt.Errorf("claude: answer behavior %q, want allow or deny", a.Behavior)
}

func (d *claude) Interrupt(_ context.Context, chatID string) error {
	d.mu.Lock()
	c := d.chats[chatID]
	if c == nil {
		d.mu.Unlock()
		return fmt.Errorf("claude: no chat %s", chatID)
	}
	if !c.alive || !c.running {
		d.mu.Unlock()
		return nil
	}
	c.interrupting = true
	c.seq++
	id := "tec-h-" + strconv.Itoa(c.seq)
	d.mu.Unlock()
	return c.write(map[string]any{"type": "control_request", "request_id": id,
		"request": map[string]any{"subtype": "interrupt"}})
}

func (d *claude) Events() <-chan Event { return d.events }

// Stop interrupts every turn and closes stdin (the CLI exits at EOF), waits until ctx ends, then kills
// the process groups and closes Events.
func (d *claude) Stop(ctx context.Context) error {
	d.mu.Lock()
	if d.stopped {
		d.mu.Unlock()
		return nil
	}
	d.stopped = true
	type proc struct {
		id  string
		in  io.Closer
		pid int
	}
	var alive []proc
	for _, c := range d.chats {
		if c.alive {
			alive = append(alive, proc{c.id, c.in, c.cmd.Process.Pid})
		}
	}
	d.mu.Unlock()
	for _, p := range alive {
		// A write stuck on a full pipe holds the chat's stdin lock, so this must not hold up the ctx wait.
		go func() {
			d.Interrupt(ctx, p.id)
			p.in.Close()
		}()
	}
	done := make(chan struct{})
	go func() { d.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		for _, p := range alive {
			p.in.Close() // unblocks a stuck write
			syscall.Kill(-p.pid, syscall.SIGKILL)
		}
	}
	close(d.quit)
	<-done
	close(d.events)
	return nil
}

// Health is the driver's part of `setup --check`.
func (d *claude) Health() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return map[string]any{
		"cli_version":         d.version,
		"cli_version_tested":  claudeVersionTested(d.version),
		"unknown_events":      maps.Clone(d.unknown),
		"runs_without_result": d.noResult,
		"last_usage_limit":    d.lastLimit,
	}
}

func claudeVersionTested(v string) bool {
	return semverLess(v, claudeTestedBelow) && !semverLess(v, claudeTestedMin) && len(strings.Split(v, ".")) == 3
}

// semverLess compares dotted numeric versions; a non-numeric part reads as 0.
func semverLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range 3 {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}
