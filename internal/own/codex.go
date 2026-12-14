package own

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ServiceWare20/tec-h/internal/own/codexproto"
)

// The Codex driver runs one `codex app-server` per account home and maps its JSON-RPC to Events.
// Mapping borrowed from pingdotgg/t3code CodexAdapterV2.ts (MIT): usage-limit class and reset time;
// unsupported server requests answered -32601 as pmenglund/codex-sdk-go rpc/server_request_errors.go (Apache-2.0).
func init() { Register("codex", func(c Config) Driver { return newCodex(c) }) }

type codexChat struct {
	id, threadID, cwd, model string
	config                   map[string]any
	parent, title            string // a sub-agent's parent chat id and title
	gen                      int    // app-server generation the thread is loaded in
	turnID, tool             string
	doneTurn                 string // the last turn that completed
	ctxUsed, ctxMax          int
}

type codexReq struct {
	raw     json.RawMessage
	p       *codexProc
	method  string
	offered []string // the string availableDecisions of a command approval
}

type codexProc struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stderr  *tailBuffer
	gen     int
	wmu     sync.Mutex
	nextID  atomic.Int64
	pmu     sync.Mutex
	pending map[string]chan codexproto.Message
	done    chan struct{} // closed once the process exited and was reaped
}

type codexDriver struct {
	cfg     Config
	events  chan Event
	stopped chan struct{}
	readers sync.WaitGroup

	startMu   sync.Mutex // one spawn at a time; never taken by the reader or Stop
	extraArgs []string

	mu      sync.Mutex
	closed  bool
	proc    *codexProc
	live    map[*codexProc]bool // every app-server not yet reaped, one still initializing included
	gen     int
	chats   map[string]*codexChat // by chat id
	threads map[string]*codexChat // by thread id
	reqs    map[string]codexReq   // by chat id + "\x00" + request id
	limits  codexproto.RateLimitSnapshot
	health  map[string]int
}

func newCodex(c Config) *codexDriver {
	return &codexDriver{cfg: c, events: make(chan Event, 256), stopped: make(chan struct{}),
		chats: map[string]*codexChat{}, threads: map[string]*codexChat{}, reqs: map[string]codexReq{}, live: map[*codexProc]bool{},
		health: map[string]int{"restarts": 0, "refused_versions": 0, "refused_auth": 0, "unsupported_requests": 0, "scan_errors": 0}}
}

func (d *codexDriver) Events() <-chan Event { return d.events }

// Health is the driver's signal for `setup --check`: app-server restarts, refused versions and requests.
func (d *codexDriver) Health() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	h := map[string]any{"cli_version_tested": codexproto.Version}
	for k, v := range d.health {
		h[k] = v
	}
	return h
}

func (d *codexDriver) emit(e Event) {
	e.At = time.Now()
	select {
	case d.events <- e:
	default:
		select {
		case d.events <- e:
		case <-d.stopped:
		}
	}
}

// Start opens (or resumes) the chat's thread and sends its first prompt. o.ExtraArgs reach the app-server argv
// only when this call spawns it: the flags apply per account home, not per chat.
func (d *codexDriver) Start(ctx context.Context, o StartOpts) error {
	p, err := d.ensureProc(ctx, o.ExtraArgs)
	if err != nil {
		return err
	}
	c := &codexChat{id: o.ChatID, cwd: o.Cwd, model: o.Model, config: o.ThreadConfig, threadID: o.Resume}
	if err := d.openThread(ctx, p, c); err != nil {
		return err
	}
	d.emit(Event{Kind: EventSession, ChatID: c.id, NativeID: c.threadID})
	if o.Prompt == "" {
		return nil
	}
	return d.turn(ctx, p, c, o.Prompt)
}

func (d *codexDriver) Send(ctx context.Context, chatID, text string) error {
	d.mu.Lock()
	c := d.chats[chatID]
	d.mu.Unlock()
	if c == nil {
		return fmt.Errorf("codex: no chat %s", chatID)
	}
	p, err := d.ensureProc(ctx, nil)
	if err != nil {
		return err
	}
	d.mu.Lock()
	stale := c.gen != p.gen
	d.mu.Unlock()
	if stale { // the app-server restarted since: load the thread again, with its config
		if err := d.openThread(ctx, p, c); err != nil {
			return err
		}
	}
	return d.turn(ctx, p, c, text)
}

// Forget drops a chat with no turn running (serve's move) and reports whether the driver no longer holds it.
// Its thread mapping goes too, so a turn this app-server later starts on that thread on its own never
// reaches serve as this chat.
// shortcut: a move back onto this same app-server while that self-started turn still runs re-maps the
// thread on resume, so the chat gets that turn's run end without a run start; track foreign turns per
// thread if serve ever shows such a stray end.
func (d *codexDriver) Forget(chatID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.chats[chatID]
	if c == nil {
		return true
	}
	if c.turnID != "" {
		return false
	}
	delete(d.chats, chatID)
	if d.threads[c.threadID] == c {
		delete(d.threads, c.threadID)
	}
	return true
}

// Answer sends the reply to a pending request, keeping only the keys its method takes (plan-check r7 #2):
// approvals a decision of accept, decline or cancel (only one the server offered), so tec-h never writes a
// lasting rule; permissions the granted profile for this turn only; user input the answers.
func (d *codexDriver) Answer(ctx context.Context, chatID, requestID string, answer json.RawMessage) error {
	key := chatID + "\x00" + requestID
	d.mu.Lock()
	r, ok := d.reqs[key]
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("codex: no pending request %s", requestID)
	}
	reply, err := codexReply(r, answer)
	if err != nil {
		return err
	}
	d.mu.Lock()
	_, ok = d.reqs[key]
	delete(d.reqs, key)
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("codex: no pending request %s", requestID)
	}
	return r.p.write(codexproto.Message{ID: r.raw, Result: reply})
}

func codexReply(r codexReq, answer json.RawMessage) (json.RawMessage, error) {
	switch r.method {
	case codexproto.MethodPermissionsApproval:
		var a struct {
			Permissions map[string]json.RawMessage `json:"permissions"`
			Scope       string                     `json:"scope"`
		}
		if json.Unmarshal(answer, &a) != nil || a.Permissions == nil || a.Scope != "" && a.Scope != "turn" {
			return nil, errors.New(`codex: a permissions answer is {"permissions":{…}} for this turn`)
		}
		return json.Marshal(struct {
			Permissions map[string]json.RawMessage `json:"permissions"`
			Scope       string                     `json:"scope"`
		}{a.Permissions, "turn"})
	case codexproto.MethodUserInput:
		var a struct {
			Answers map[string]struct {
				Answers []string `json:"answers"`
			} `json:"answers"`
		}
		if json.Unmarshal(answer, &a) != nil || a.Answers == nil {
			return nil, errors.New(`codex: a user-input answer is {"answers":{"<question id>":{"answers":[…]}}}`)
		}
		return json.Marshal(map[string]any{"answers": a.Answers})
	default: // command execution and file change approvals
		var a struct {
			Decision string `json:"decision"`
		}
		if json.Unmarshal(answer, &a) != nil || !slices.Contains([]string{"accept", "decline", "cancel"}, a.Decision) ||
			len(r.offered) > 0 && !slices.Contains(r.offered, a.Decision) {
			return nil, fmt.Errorf("codex: an approval answer is a decision of accept, decline or cancel, as offered %v", r.offered)
		}
		return json.Marshal(map[string]string{"decision": a.Decision})
	}
}

func (d *codexDriver) Interrupt(ctx context.Context, chatID string) error {
	d.mu.Lock()
	c, p := d.chats[chatID], d.proc
	var params codexproto.TurnInterruptParams
	if c != nil && p != nil && c.gen == p.gen {
		params = codexproto.TurnInterruptParams{ThreadID: c.threadID, TurnID: c.turnID}
	}
	d.mu.Unlock()
	if params.TurnID == "" {
		return nil
	}
	return p.call(ctx, codexproto.MethodTurnInterrupt, params, nil)
}

// Stop interrupts every turn, closes the app-server's stdin and waits for it until ctx ends, then kills its group.
// It takes neither startMu nor a write lock unbounded: a Start stuck in initialize or a write stuck on a full pipe
// would hold them (code-check-R31D-r1 #2; same shape as the Claude driver's Stop).
func (d *codexDriver) Stop(ctx context.Context) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	var procs []*codexProc
	for p := range d.live {
		procs = append(procs, p)
	}
	cur := d.proc
	var turns []codexproto.TurnInterruptParams
	for _, c := range d.chats {
		if cur != nil && c.gen == cur.gen && c.turnID != "" {
			turns = append(turns, codexproto.TurnInterruptParams{ThreadID: c.threadID, TurnID: c.turnID})
		}
	}
	d.mu.Unlock()
	go func() { // answers to these would come after stdin closes, so none is awaited
		for _, t := range turns {
			raw, _ := json.Marshal(t)
			_ = cur.write(codexproto.Message{ID: json.RawMessage(strconv.FormatInt(cur.nextID.Add(1), 10)), Method: codexproto.MethodTurnInterrupt, Params: raw})
		}
		for _, p := range procs {
			_ = p.stdin.Close()
		}
	}()
	exited := make(chan struct{})
	go func() {
		for _, p := range procs {
			<-p.done
		}
		close(exited)
	}()
	select {
	case <-exited:
	case <-ctx.Done():
		for _, p := range procs {
			_ = p.stdin.Close() // unblocks a stuck write
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		}
		<-exited
	}
	close(d.stopped)
	d.readers.Wait()
	close(d.events)
	return nil
}

func (d *codexDriver) ensureProc(ctx context.Context, extra []string) (*codexProc, error) {
	d.startMu.Lock()
	defer d.startMu.Unlock()
	d.mu.Lock()
	p, closed := d.proc, d.closed
	d.mu.Unlock()
	if closed {
		return nil, errCodexStopped
	}
	if p != nil {
		select {
		case <-p.done:
		default:
			return p, nil
		}
	}
	if p == nil && extra != nil {
		d.extraArgs = slices.Clone(extra)
	}
	np, err := d.spawn()
	if err != nil {
		return nil, err
	}
	var init codexproto.InitializeResponse
	err = np.call(ctx, codexproto.MethodInitialize, codexproto.InitializeParams{ClientInfo: codexproto.ClientInfo{Name: "tec-h", Version: "0"}}, &init)
	if err == nil {
		_, rest, _ := strings.Cut(init.UserAgent, "/")
		if v, _, _ := strings.Cut(rest, " "); v != codexproto.Version {
			d.count("refused_versions")
			err = ErrUnsupportedVersion{Provider: "Codex", Version: v}
		}
	}
	if err == nil {
		err = np.write(codexproto.Message{Method: codexproto.NotifyInitialized})
	}
	if err != nil {
		_ = syscall.Kill(-np.cmd.Process.Pid, syscall.SIGKILL)
		<-np.done
	}
	lightSpawned(d.cfg.Home, err, np.stderr.String()) // after done, stderr is all copied
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed { // Stop ran during initialize and is killing np
		return nil, errCodexStopped
	}
	if p != nil {
		d.health["restarts"]++
	}
	d.proc = np
	return np, nil
}

var errCodexStopped = errors.New("codex: driver stopped")

func (d *codexDriver) spawn() (*codexProc, error) {
	bin := d.cfg.Bin
	if bin == "" {
		bin = "codex"
	}
	cmd := exec.Command(bin, append([]string{"app-server"}, d.extraArgs...)...)
	// The app-server serves many chats, so it gets no TEC_H_CHAT_ID; CODEX_HOME only for a non-default home.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "TEC_H_CHAT_ID=") || strings.HasPrefix(kv, "CODEX_HOME=")
	})
	if d.cfg.Home != "" {
		cmd.Env = append(cmd.Env, "CODEX_HOME="+d.cfg.Home)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stderr := &tailBuffer{} // the Claude driver's: last 4 KiB
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second // a command's grandchild holding stderr open must not stall Wait
	// mu is held across Start so Stop either sees this process in live or refuses it here, before any pipe exists.
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, errCodexStopped
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe() // on error or a failed Start, exec closes the pipes it made
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("codex: start app-server: %w", err)
	}
	d.gen++
	p := &codexProc{cmd: cmd, stdin: stdin, stderr: stderr, gen: d.gen, pending: map[string]chan codexproto.Message{}, done: make(chan struct{})}
	d.live[p] = true
	d.readers.Add(1)
	go d.read(p, stdout)
	return p, nil
}

func (d *codexDriver) read(p *codexProc, stdout io.Reader) {
	defer d.readers.Done()
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64<<10), codexproto.MaxLine)
	for sc.Scan() {
		var m codexproto.Message
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		switch {
		case m.Method == "" && m.ID != nil:
			p.pmu.Lock()
			ch := p.pending[string(m.ID)]
			delete(p.pending, string(m.ID))
			p.pmu.Unlock()
			if ch != nil {
				ch <- m
			}
		case m.ID != nil:
			d.serverRequest(p, m)
		default:
			d.notify(p, m)
		}
	}
	status, scanErr := RunInterrupted, sc.Err()
	if scanErr != nil { // a line over MaxLine or a read error: the stream is lost, so is this app-server
		status = RunError
		d.count("scan_errors")
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	}
	_ = p.cmd.Wait()
	close(p.done)

	// A dead app-server ends every turn it ran; the chats stay resumable (Send loads the thread again).
	d.mu.Lock()
	delete(d.live, p)
	var ended []string
	for _, c := range d.chats {
		if c.gen == p.gen && c.turnID != "" {
			c.turnID, c.tool = "", ""
			ended = append(ended, c.id)
		}
	}
	d.mu.Unlock()
	slices.Sort(ended)
	end := Event{Kind: EventRunEnd, Status: status, ExitCode: p.cmd.ProcessState.ExitCode(), Stderr: p.stderr.String()}
	if ws, ok := p.cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		end.Signal = ws.Signal().String()
	}
	for _, id := range ended {
		if scanErr != nil { // say why the run failed, as the Claude driver does
			d.emit(Event{Kind: EventError, ChatID: id, Text: "codex app-server output unreadable: " + scanErr.Error()})
		}
		end.ChatID = id
		d.emit(end)
	}
}

func (d *codexDriver) count(k string) {
	d.mu.Lock()
	d.health[k]++
	d.mu.Unlock()
}

func (d *codexDriver) openThread(ctx context.Context, p *codexProc, c *codexChat) error {
	var res codexproto.ThreadResponse
	var err error
	if c.threadID != "" {
		err = p.call(ctx, codexproto.MethodThreadResume, codexproto.ThreadResumeParams{ThreadID: c.threadID, Cwd: c.cwd, Model: c.model, Config: c.config}, &res)
	} else {
		err = p.call(ctx, codexproto.MethodThreadStart, codexproto.ThreadStartParams{Cwd: c.cwd, Model: c.model, Config: c.config}, &res)
	}
	if err != nil {
		return err
	}
	if res.Thread.ID == "" {
		return errors.New("codex: thread without id")
	}
	d.mu.Lock()
	c.threadID, c.gen = res.Thread.ID, p.gen
	d.chats[c.id], d.threads[c.threadID] = c, c
	d.mu.Unlock()
	return nil
}

func (d *codexDriver) turn(ctx context.Context, p *codexProc, c *codexChat, text string) error {
	var res codexproto.TurnStartResponse
	var err error
	if strings.TrimSpace(text) == "/compact" { // its turn is known only from turn/started
		err = p.call(ctx, codexproto.MethodThreadCompactStart, codexproto.ThreadCompactStartParams{ThreadID: c.threadID}, nil)
	} else {
		err = p.call(ctx, codexproto.MethodTurnStart, codexproto.TurnStartParams{ThreadID: c.threadID,
			Input: []codexproto.UserInput{{Type: "text", Text: text}}}, &res)
	}
	if err != nil {
		return err
	}
	d.mu.Lock()
	if c.turnID == "" && c.doneTurn != res.Turn.ID { // turn/started and even turn/completed may arrive before this response
		c.turnID = res.Turn.ID
	}
	d.mu.Unlock()
	// The driver reports the user's own message, as the Claude driver does, so the daemon stores it once.
	d.emit(Event{Kind: EventMessage, ChatID: c.id, Role: "user", Text: text})
	return nil
}

func (d *codexDriver) serverRequest(p *codexProc, m codexproto.Message) {
	refuse := func(what string) {
		d.count(what)
		_ = p.write(codexproto.Message{ID: m.ID, Error: &codexproto.RPCError{Code: -32601, Message: "unsupported by tec-h"}})
	}
	kind := "approval"
	switch m.Method {
	case codexproto.MethodUserInput:
		kind = "question"
	case codexproto.MethodCommandApproval, codexproto.MethodFileChangeApproval, codexproto.MethodPermissionsApproval:
	case codexproto.MethodAuthTokensRefresh: // never-list: tec-h holds no ChatGPT token and reads none
		refuse("refused_auth")
		return
	default:
		refuse("unsupported_requests")
		return
	}
	var rp codexproto.RequestParams
	_ = json.Unmarshal(m.Params, &rp)
	// availableDecisions is on the wire in 0.177.1 (live capture) but not in its schema, so it is read here, not in codexproto.
	var ad struct {
		AvailableDecisions []json.RawMessage `json:"availableDecisions"`
	}
	_ = json.Unmarshal(m.Params, &ad)
	var offered []string
	for _, raw := range ad.AvailableDecisions {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			offered = append(offered, s)
		}
	}
	d.mu.Lock()
	c := d.threads[rp.ThreadID]
	var from *codexChat
	for c != nil && c.parent != "" { // a sub-agent's request belongs to the chat that owns the run
		from, c = c, d.chats[c.parent]
	}
	id := strconv.Itoa(p.gen) + "-" + string(m.ID)
	if c != nil {
		d.reqs[c.id+"\x00"+id] = codexReq{raw: m.ID, p: p, method: m.Method, offered: offered}
	}
	d.mu.Unlock()
	if c == nil {
		refuse("unsupported_requests")
		return
	}
	e := Event{Kind: EventRequest, ChatID: c.id, RequestID: id, RequestKind: kind, Payload: m.Params}
	if from != nil { // DECISION 02:07:32Z (a): name the sub-agent that asked
		e.NativeID, e.Title = from.id, from.title
	}
	d.emit(e)
}

// codexToolless are the item types that are not a tool call.
var codexToolless = []string{"agentMessage", "userMessage", "reasoning", "plan", "subAgentActivity"}

func (d *codexDriver) notify(p *codexProc, m codexproto.Message) {
	var evs []Event
	d.mu.Lock()
	switch m.Method {
	case codexproto.NotifyTurnStarted, codexproto.NotifyTurnCompleted:
		var n codexproto.TurnNotification
		_ = json.Unmarshal(m.Params, &n)
		c := d.threads[n.ThreadID]
		if c == nil {
			break
		}
		if m.Method == codexproto.NotifyTurnStarted {
			c.turnID = n.Turn.ID
			evs = append(evs, Event{Kind: EventRunStart, ChatID: c.id})
			break
		}
		c.turnID, c.tool, c.doneTurn = "", "", n.Turn.ID
		e := Event{Kind: EventRunEnd, ChatID: c.id, Status: RunDone}
		switch n.Turn.Status {
		case codexproto.TurnInterrupted:
			e.Status = RunInterrupted
		case codexproto.TurnFailed:
			e.Status = RunError
			if n.Turn.Error != nil {
				e.Text = n.Turn.Error.Message
				if codexUsageLimit(n.Turn.Error.CodexErrorInfo) {
					e.ErrorClass = ErrorUsageLimit
					if e.ResetAt = codexLimitReset(d.limits); e.ResetAt.IsZero() {
						e.ResetAt = codexResetFromText(e.Text, time.Now())
					}
				}
			}
		}
		evs = append(evs, e)
	case codexproto.NotifyItemStarted, codexproto.NotifyItemCompleted:
		var n codexproto.ItemNotification
		_ = json.Unmarshal(m.Params, &n)
		c, it := d.threads[n.ThreadID], n.Item
		if c == nil {
			break
		}
		started := m.Method == codexproto.NotifyItemStarted
		switch {
		case it.Type == "subAgentActivity":
			if started && it.Kind == "started" && it.AgentThreadID != "" && d.threads[it.AgentThreadID] == nil {
				sub := &codexChat{id: newID(), threadID: it.AgentThreadID, parent: c.id, gen: p.gen, cwd: c.cwd, title: path.Base(it.AgentPath)}
				d.chats[sub.id], d.threads[sub.threadID] = sub, sub
				evs = append(evs, Event{Kind: EventSubagent, ChatID: sub.id, ParentChatID: c.id, NativeID: sub.threadID, Title: sub.title})
			}
		case it.Type == "agentMessage":
			if !started && it.Text != "" {
				evs = append(evs, Event{Kind: EventMessage, ChatID: c.id, Role: "assistant", Text: it.Text})
			}
		case !slices.Contains(codexToolless, it.Type):
			c.tool = ""
			if started {
				c.tool = it.Type
			}
			evs = append(evs, Event{Kind: EventTool, ChatID: c.id, Tool: c.tool, CtxUsed: c.ctxUsed, CtxMax: c.ctxMax})
		}
	case codexproto.NotifyTokenUsage:
		var n codexproto.TokenUsageNotification
		_ = json.Unmarshal(m.Params, &n)
		if c := d.threads[n.ThreadID]; c != nil {
			c.ctxUsed, c.ctxMax = n.TokenUsage.Last.TotalTokens, n.TokenUsage.ModelContextWindow
			evs = append(evs, Event{Kind: EventTool, ChatID: c.id, Tool: c.tool, CtxUsed: c.ctxUsed, CtxMax: c.ctxMax})
		}
	case codexproto.NotifyRateLimits:
		var n codexproto.RateLimitsNotification
		_ = json.Unmarshal(m.Params, &n)
		s := n.RateLimits
		if s.LimitID != "" && s.LimitID != "codex" { // model-specific limits are not the account's allowance (t3code)
			break
		}
		d.limits = s
		for _, w := range []struct {
			name string
			l    *codexproto.RateLimit
		}{{"primary", s.Primary}, {"secondary", s.Secondary}} {
			if w.l != nil {
				evs = append(evs, Event{Kind: EventLimit, Limit: &Limit{Account: d.cfg.Account, Window: w.name,
					UsedPct: w.l.UsedPercent, ResetsAt: unixOrZero(w.l.ResetsAt), SeenAt: time.Now()}})
			}
		}
	}
	d.mu.Unlock()
	for _, e := range evs {
		d.emit(e)
	}
}

func unixOrZero(s int64) time.Time {
	if s == 0 {
		return time.Time{}
	}
	return time.Unix(s, 0)
}

// codexUsageLimit says whether a turn error's codexErrorInfo means the account is out of allowance (t3code codexUsageLimitError).
func codexUsageLimit(info json.RawMessage) bool {
	var code string
	if json.Unmarshal(info, &code) == nil {
		return code == "usageLimitExceeded" || code == "rateLimitExceeded"
	}
	var obj map[string]struct {
		HTTPStatusCode int `json:"httpStatusCode"`
	}
	_ = json.Unmarshal(info, &obj)
	for _, v := range obj {
		if v.HTTPStatusCode == 429 {
			return true
		}
	}
	return false
}

// codexLimitReset is when every exhausted window has reset (t3code activeCodexUsageLimit); zero when none is
// exhausted or one has no reset time.
func codexLimitReset(s codexproto.RateLimitSnapshot) time.Time {
	var at int64
	for _, w := range []*codexproto.RateLimit{s.Primary, s.Secondary} {
		if w == nil || w.UsedPercent < 100 {
			continue
		}
		if w.ResetsAt == 0 {
			return time.Time{}
		}
		at = max(at, w.ResetsAt)
	}
	return unixOrZero(at)
}

var codexResetText = regexp.MustCompile(`[Tt]ry again at (?:([A-Z][a-z]{2}) (\d{1,2})(?:st|nd|rd|th), (\d{4}) )?(\d{1,2}):(\d{2}) ([AP]M)\.`)

var codexMonths = []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}

// codexResetFromText reads "try again at 3:37 PM." (today) or "try again at Nov 11th, 2026 3:37 PM." from a usage-limit
// message, in failedAt's zone (Codex prints its local time), plus a minute for the dropped seconds (t3code codexMessageResetAt).
// shortcut: a time in a DST fall-back hour takes Go's first instant, not the later one; upgrade if a resume fires early.
func codexResetFromText(msg string, failedAt time.Time) time.Time {
	m := codexResetText.FindStringSubmatch(msg)
	if m == nil {
		return time.Time{}
	}
	y, mon, day := failedAt.Date()
	if m[1] != "" {
		i := slices.Index(codexMonths, m[1])
		if i < 0 {
			return time.Time{}
		}
		mon = time.Month(i + 1)
		day, _ = strconv.Atoi(m[2])
		y, _ = strconv.Atoi(m[3])
	}
	h, _ := strconv.Atoi(m[4])
	mi, _ := strconv.Atoi(m[5])
	h %= 12
	if m[6] == "PM" {
		h += 12
	}
	at := time.Date(y, mon, day, h, mi, 0, 0, failedAt.Location()).Add(time.Minute)
	if !at.After(failedAt) {
		return time.Time{}
	}
	return at
}

func (p *codexProc) write(m codexproto.Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_, err = p.stdin.Write(append(b, '\n'))
	return err
}

// call sends one request and waits for its response, the process's exit, or ctx.
func (p *codexProc) call(ctx context.Context, method string, params, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	id := json.RawMessage(strconv.FormatInt(p.nextID.Add(1), 10))
	ch := make(chan codexproto.Message, 1)
	p.pmu.Lock()
	p.pending[string(id)] = ch
	p.pmu.Unlock()
	defer func() {
		p.pmu.Lock()
		delete(p.pending, string(id))
		p.pmu.Unlock()
	}()
	if err := p.write(codexproto.Message{ID: id, Method: method, Params: raw}); err != nil {
		return fmt.Errorf("codex %s: %w", method, err)
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return fmt.Errorf("codex %s: %s", method, m.Error.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(m.Result, result)
	case <-p.done:
		return fmt.Errorf("codex %s: app-server exited", method)
	case <-ctx.Done():
		return ctx.Err()
	}
}
