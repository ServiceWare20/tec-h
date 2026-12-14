package own

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ServiceWare20/tec-h/internal/accounts"
	"github.com/ServiceWare20/tec-h/internal/agentenv"
	"github.com/ServiceWare20/tec-h/internal/worktree"
)

const (
	// QuietAfter is how long a running turn may go without an event before Live reports it quiet (not killed:
	// long tool calls are legitimate; pi #4945).
	QuietAfter = 10 * time.Minute
	// IdleAfter is how long serve stays up with no open run and no true keep-alive (A-Q2).
	IdleAfter = 10 * time.Minute
)

// R2 seam (plan 1E.7). Registering is harmless anywhere; only Server.Run ever calls a hook. Every
// registration is kept and called in registration order; none replaces another.

// StartInfo describes a chat start or resume, or (Spawn) a Codex app-server spawn, where Project and
// ChatID are empty and only StartExtras.Args is used.
type StartInfo struct {
	Provider, Account, Project, ChatID string
	Spawn                              bool
}

// StartExtras is what an OnStart hook adds: Args go on the CLI (Claude, ACP) or app-server (Codex) argv;
// ThreadConfig goes in Codex's thread/start and thread/resume `config`.
type StartExtras struct {
	Args         []string
	ThreadConfig map[string]any
}

// RunEnd is one finished run, passed to OnRunEnd after the store write.
type RunEnd struct {
	ChatID, RunID, Provider, Account string
	Status, ErrorClass               string
	ResetAt                          time.Time
	End                              End
}

type hookLists struct {
	start  []func(StartInfo) StartExtras
	serve  []func(context.Context)
	runEnd []func(RunEnd)
	health []namedHealth
	keep   []func() bool
}

type namedHealth struct {
	name string
	f    func() any
}

var hooks struct {
	mu sync.Mutex
	hookLists
}

func addHook[T any](list *[]T, f T) {
	hooks.mu.Lock()
	*list = append(*list, f)
	hooks.mu.Unlock()
}

func hookList[T any](list *[]T) []T {
	hooks.mu.Lock()
	defer hooks.mu.Unlock()
	return slices.Clone(*list)
}

// OnStart registers f, called before every chat start and resume. Args of several hooks are joined in
// order; ThreadConfig keys merge, a later hook's key winning. For Codex, f is also called with Spawn=true
// before every chat start, not only when an app-server is spawned: the driver uses those Args only when it
// spawns one, and a respawn after a crash reuses the Args of the start that spawned the first. So f must be
// pure (the same answer for the same StartInfo).
func OnStart(f func(StartInfo) StartExtras) { addHook(&hooks.start, f) }

// OnServe registers f, run in its own goroutine while serve runs; its ctx ends at shutdown.
func OnServe(f func(ctx context.Context)) { addHook(&hooks.serve, f) }

// OnRunEnd registers f, called once per run end (done, error, interrupted, usage_limit) after the store write.
// f runs on the account's event loop: every later event of that account waits for it, so f must return
// quickly and hand slow work (a Fallback move, a send through the daemon) to its own goroutine.
func OnRunEnd(f func(RunEnd)) { addHook(&hooks.runEnd, f) }

// RegisterHealth adds f's result to the health reply under extras.<name>.
func RegisterHealth(name string, f func() any) { addHook(&hooks.health, namedHealth{name, f}) }

// KeepAlive registers f: serve does not exit idle while any keep-alive returns true.
func KeepAlive(f func() bool) { addHook(&hooks.keep, f) }

func startExtras(i StartInfo) StartExtras {
	var x StartExtras
	for _, f := range hookList(&hooks.start) {
		e := f(i)
		x.Args = append(x.Args, e.Args...)
		if len(e.ThreadConfig) > 0 {
			if x.ThreadConfig == nil {
				x.ThreadConfig = map[string]any{}
			}
			maps.Copy(x.ThreadConfig, e.ThreadConfig)
		}
	}
	return x
}

func keptAlive() bool {
	return slices.ContainsFunc(hookList(&hooks.keep), func(f func() bool) bool { return f() })
}

// Query is one socket request (newline JSON, one per connection). It carries no argv: the daemon builds
// every child's argv itself.
type Query struct {
	Op        string          `json:"op"` // list show send start move answer interrupt live usage health commands
	ProjectID string          `json:"project_id,omitempty"`
	ChatID    string          `json:"chat_id,omitempty"`
	ChatIDs   []string        `json:"chat_ids,omitempty"` // live
	Provider  string          `json:"provider,omitempty"`
	Account   string          `json:"account,omitempty"` // "" = the provider's default home
	Model     string          `json:"model,omitempty"`
	Project   string          `json:"project,omitempty"` // start: absolute folder
	Branch    string          `json:"branch,omitempty"`  // start: run the chat in a new worktree on this new branch
	Text      string          `json:"text,omitempty"`
	NativeID  string          `json:"native_id,omitempty"` // move: the CLI session to resume; "" = fresh
	RequestID string          `json:"request_id,omitempty"`
	Answer    json.RawMessage `json:"answer,omitempty"`
	Before    int64           `json:"before,omitempty"` // show: messages before this seq; 0 = newest
	N         int             `json:"n,omitempty"`      // show: message count; 0 = 50
}

type reply struct {
	Error  string          `json:"error,omitempty"`
	Code   string          `json:"code,omitempty"` // "busy": the error is ErrChatBusy
	Result json.RawMessage `json:"result,omitempty"`
}

// ChatInfo is a chat with its latest run's status and why it ended.
type ChatInfo struct {
	Chat
	RunStatus string // "" when the chat has no run
	End       End
}

type ListReply struct {
	Projects []Project
	Chats    []ChatInfo // top-level chats of Request.ProjectID; empty without one
}

type ShowReply struct {
	Chat     ChatInfo
	Messages []Message
	More     bool // older messages exist
	Requests []Request
	Agents   []TreeChat
}

type StartReply struct{ ChatID string }

// SendReply is the reply of send and move: the run the text went to ("" when none started in time).
type SendReply struct{ RunID string }

// LiveInfo is a chat's open run; Quiet is non-zero only past QuietAfter without an event.
type LiveInfo struct {
	Running         bool
	Tool            string
	CtxUsed, CtxMax int
	Quiet           time.Duration
}

// ServeHealth is the health reply (setup --check's runner block).
type ServeHealth struct {
	PID         int                       `json:"pid"`
	UptimeSec   int64                     `json:"uptime_s"`
	ActiveChats int                       `json:"active_chats"` // chats with an open run
	Children    int                       `json:"children"`     // live child processes (CLIs, app-servers, agents)
	StalledRuns int                       `json:"stalled_runs"` // open runs quiet past QuietAfter
	LastError   string                    `json:"last_error"`
	Providers   []string                  `json:"providers"`
	Drivers     map[string]map[string]any `json:"drivers"` // "<provider>" or "<provider>:<account>" → the driver's Health()
	Store       Health                    `json:"store"`
	Extras      map[string]any            `json:"extras"`
}

// Server is `tec-h serve`.
type Server struct {
	Root     string                                         // RunnerRoot() in production
	Accounts func(provider, account string) (Config, error) // nil: only the default home ("" account)

	idleAfter, quietAfter time.Duration // IdleAfter, QuietAfter unless a test sets them

	st    *Store
	begun time.Time
	stop  context.CancelFunc
	loops sync.WaitGroup
	uid   atomic.Int64 // peers of another uid are dropped

	mu         sync.Mutex
	closing    bool // set once serve stops; no new driver or chat start after it
	drivers    map[[2]string]Driver
	started    map[string]*launchState // chats whose driver knows them (or is starting them) in this serve
	runs       map[string]*openRun
	runWait    map[string][]chan string // sends in flight, each waiting for its chat's next run start
	userStop   map[string]bool
	lastActive time.Time
	lastErr    string
}

// launchState is one chat's Start in this serve: done closes once it returns; ok says it succeeded, on d.
type launchState struct {
	done chan struct{}
	ok   bool
	d    Driver
}

type openRun struct {
	id              string
	last            time.Time
	tool            string
	ctxUsed, ctxMax int
	errText         string // the last error event of this run
}

// Serve runs the daemon on RunnerRoot() until ctx ends or it has been idle for IdleAfter.
func Serve(ctx context.Context) error { return (&Server{Root: RunnerRoot()}).Run(ctx) }

type storeKey struct{}

type clientKey struct{}

// ServeClient is a client of the serve whose OnServe hook got ctx, on that serve's own socket; nil outside
// serve. It never starts a serve (no Cmd) and never dials RunnerRoot()'s socket.
func ServeClient(ctx context.Context) *Client {
	c, _ := ctx.Value(clientKey{}).(*Client)
	return c
}

// ErrChatBusy: move refused because the chat runs, starts or takes a send (check with errors.Is; it
// survives the socket as reply code "busy").
var ErrChatBusy = errors.New("chat is running")

// codedError is an error with serve's text that errors.Is matches to a sentinel.
type codedError struct {
	msg string
	is  error
}

func (e *codedError) Error() string { return e.msg }
func (e *codedError) Unwrap() error { return e.is }

// ServeStore is the store of the serve whose OnServe hook got ctx; nil outside serve. Hooks use it rather
// than opening RunnerRoot()'s store, so a serve on another Root stays on its own data.
func ServeStore(ctx context.Context) *Store {
	st, _ := ctx.Value(storeKey{}).(*Store)
	return st
}

func (s *Server) Run(ctx context.Context) error {
	if s.idleAfter == 0 {
		s.idleAfter = IdleAfter
	}
	if s.quietAfter == 0 {
		s.quietAfter = QuietAfter
	}
	if s.Accounts == nil {
		s.Accounts = AccountConfig
	}
	if err := checkRoot(s.Root); err != nil {
		return err
	}
	if err := checkSockLen(s.Root); err != nil {
		return err
	}
	lk, err := lock(s.Root)
	if err != nil {
		return err
	}
	defer lk.Close()
	scrubEnv()
	if s.st, err = Open(s.Root); err != nil {
		return err
	}
	defer s.st.Close()
	if n, err := s.st.MarkStaleRestart(ctx); err != nil {
		return err
	} else if n > 0 {
		s.logf("restart: %d runs left running marked interrupted", n)
	}
	l, err := listen(s.Root)
	if err != nil {
		return err
	}
	s.drivers, s.started, s.runs, s.userStop = map[[2]string]Driver{}, map[string]*launchState{}, map[string]*openRun{}, map[string]bool{}
	s.runWait = map[string][]chan string{}
	s.begun, s.lastActive = time.Now(), time.Now()
	s.uid.Store(int64(getuid()))
	ctx, s.stop = context.WithCancel(ctx)
	defer s.stop()
	s.logf("serve started, pid %d", os.Getpid())

	var hooksWG sync.WaitGroup
	hctx := context.WithValue(ctx, storeKey{}, s.st)
	hctx = context.WithValue(hctx, clientKey{}, &Client{Socket: filepath.Join(s.Root, "run.sock")})
	for _, f := range hookList(&hooks.serve) {
		hooksWG.Go(func() { f(hctx) })
	}
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		s.closing = true
		s.mu.Unlock()
		l.Close()
	}()
	go s.watchdog(ctx)

	var conns sync.WaitGroup
	for wait := 5 * time.Millisecond; ; {
		c, err := l.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			s.logf("accept: %v", err) // e.g. EMFILE: back off and keep serving, as net/http does
			time.Sleep(wait)
			wait = min(2*wait, time.Second)
			continue
		}
		wait = 5 * time.Millisecond
		conns.Go(func() { s.serveConn(ctx, c) })
	}
	s.stop()
	conns.Wait()

	s.mu.Lock()
	ds := slices.Collect(maps.Values(s.drivers))
	s.mu.Unlock()
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var stops sync.WaitGroup
	for _, d := range ds {
		stops.Go(func() { d.Stop(sctx) })
	}
	stops.Wait()
	s.loops.Wait()
	done := make(chan struct{})
	go func() { hooksWG.Wait(); close(done) }()
	select {
	case <-done:
	case <-sctx.Done():
		s.logf("an OnServe hook did not return at shutdown")
	}
	s.logf("serve stopped")
	return nil
}

// AccountConfig resolves a chat's account to its driver Config: "" and accounts.Default are the CLI's own
// home and never read accounts.json; any other label is the accounts.json entry of that label and provider.
func AccountConfig(provider, account string) (Config, error) {
	if account == "" || account == accounts.Default {
		return Config{}, nil
	}
	as, err := accounts.Load()
	if err != nil {
		return Config{}, fmt.Errorf("can't read accounts: %w", err)
	}
	for _, a := range as {
		if a.Label == account && a.Provider == provider {
			return Config{Account: a.Label, Home: a.Dir}, nil
		}
	}
	return Config{}, fmt.Errorf("unknown account %q", account)
}

// scrubEnv drops every agent-session marker and T3CODE_* variable, so no child looks like it runs inside
// T3 or another agent (plan 1E.8); the drivers then add each child's own TEC_H_CHAT_ID.
func scrubEnv() {
	for _, k := range agentenv.Markers {
		os.Unsetenv(k)
	}
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "T3CODE_") {
			os.Unsetenv(k)
		}
	}
}

func (s *Server) watchdog(ctx context.Context) {
	t := time.NewTicker(min(max(s.idleAfter/10, 10*time.Millisecond), 30*time.Second))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		keep := keptAlive() // hooks run outside s.mu
		s.mu.Lock()
		if keep || len(s.runs) > 0 {
			s.lastActive = time.Now()
		}
		idle := time.Since(s.lastActive)
		// Decided under the same hold launch takes, so a start accepted now either lands before this check
		// (and lastActive is fresh) or is refused as stopping.
		exit := idle >= s.idleAfter
		s.closing = s.closing || exit
		s.mu.Unlock()
		if exit {
			s.logf("idle exit after %s", idle.Round(time.Second))
			s.stop()
			return
		}
	}
}

func (s *Server) serveConn(ctx context.Context, c *net.UnixConn) {
	defer c.Close()
	if !samePeer(c, int(s.uid.Load())) {
		return
	}
	c.SetDeadline(time.Now().Add(30 * time.Second))
	var q Query
	var r reply
	if err := json.NewDecoder(io.LimitReader(c, 4<<20)).Decode(&q); err != nil {
		r.Error = "bad request: " + err.Error()
	} else if res, err := s.handle(ctx, q); err != nil {
		r.Error = err.Error()
		if errors.Is(err, ErrChatBusy) {
			r.Code = "busy"
		}
		if q.Op != "move" { // move writes its own one line per move
			s.logf("refused %s: %v", q.Op, err)
		}
	} else if r.Result, err = json.Marshal(res); err != nil {
		r = reply{Error: err.Error()}
	}
	json.NewEncoder(c).Encode(r)
}

func (s *Server) handle(ctx context.Context, q Query) (any, error) {
	switch q.Op {
	case "list":
		return s.list(ctx, q.ProjectID)
	case "show":
		return s.show(ctx, q)
	case "start":
		return s.startChat(ctx, q)
	case "send":
		id, err := s.send(ctx, q.ChatID, q.Text)
		return SendReply{id}, err
	case "move":
		return s.move(ctx, q)
	case "answer":
		return nil, s.answer(ctx, q)
	case "interrupt":
		return nil, s.interrupt(ctx, q.ChatID)
	case "live":
		return s.live(q.ChatIDs), nil
	case "usage":
		return s.st.Limits(ctx)
	case "health":
		return s.health(ctx)
	case "commands":
		return s.commands(ctx, q.ChatID), nil
	case "release":
		s.release(ctx)
		return nil, nil
	}
	return nil, fmt.Errorf("unknown request %q", q.Op)
}

// CommandsReply is the commands op's reply. OK is false when the chat's driver keeps no list (not an ACP
// chat, an unknown chat, or no session yet: ACP agents send their list only inside a session).
type CommandsReply struct {
	Commands []Command
	OK       bool
}

// commands never starts a driver: a chat whose driver is not running has no session.
func (s *Server) commands(ctx context.Context, chatID string) CommandsReply {
	c, err := s.st.ChatByID(ctx, chatID)
	if err != nil {
		return CommandsReply{}
	}
	s.mu.Lock()
	d := s.drivers[driverKey(c.Provider, c.Account)]
	s.mu.Unlock()
	var r CommandsReply
	if cl, ok := d.(interface {
		Commands(string) ([]Command, bool)
	}); ok {
		r.Commands, r.OK = cl.Commands(c.ID)
	}
	return r
}

func (s *Server) chatInfo(ctx context.Context, c Chat) (ChatInfo, error) {
	r, _, err := s.st.LatestRun(ctx, c.ID)
	return ChatInfo{Chat: c, RunStatus: r.Status, End: r.End}, err
}

func (s *Server) list(ctx context.Context, projectID string) (ListReply, error) {
	var r ListReply
	var err error
	if r.Projects, err = s.st.Projects(ctx); err != nil || projectID == "" {
		return r, err
	}
	cs, err := s.st.Chats(ctx, projectID)
	for _, c := range cs {
		ci, err := s.chatInfo(ctx, c)
		if err != nil {
			return r, err
		}
		r.Chats = append(r.Chats, ci)
	}
	return r, err
}

func (s *Server) show(ctx context.Context, q Query) (ShowReply, error) {
	var r ShowReply
	c, err := s.st.ChatByID(ctx, q.ChatID)
	if err != nil {
		return r, fmt.Errorf("unknown chat %q", q.ChatID)
	}
	if r.Chat, err = s.chatInfo(ctx, c); err != nil {
		return r, err
	}
	n := q.N
	if n <= 0 {
		n = 50
	}
	if r.Messages, r.More, err = s.st.Messages(ctx, c.ID, q.Before, n); err != nil {
		return r, err
	}
	if r.Requests, err = s.st.PendingRequests(ctx, c.ID); err != nil {
		return r, err
	}
	r.Agents, err = s.st.AgentTree(ctx, c.ID)
	return r, err
}

// projectPath resolves a start's project folder: absolute, existing, a folder; links and .. resolved so
// one folder is one projects row.
func projectPath(p string) (string, error) {
	if !filepath.IsAbs(p) || strings.HasPrefix(p, "-") {
		return "", fmt.Errorf("project must be an absolute folder path: %q", p)
	}
	r, err := filepath.EvalSymlinks(filepath.Clean(p))
	if err != nil {
		return "", fmt.Errorf("project %s does not exist", p)
	}
	if fi, err := os.Stat(r); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("project %s is not a folder", p)
	}
	return r, nil
}

func (s *Server) startChat(ctx context.Context, q Query) (StartReply, error) {
	if strings.HasPrefix(q.Model, "-") {
		return StartReply{}, fmt.Errorf("invalid model %q", q.Model)
	}
	if strings.TrimSpace(q.Text) == "" {
		return StartReply{}, errEmptySend
	}
	dir, err := projectPath(q.Project)
	if err != nil {
		return StartReply{}, err
	}
	if _, err := s.driver(q.Provider, q.Account); err != nil {
		return StartReply{}, err
	}
	ps, err := s.st.Projects(ctx)
	if err != nil {
		return StartReply{}, err
	}
	fresh := !slices.ContainsFunc(ps, func(p Project) bool { return p.Path == dir })
	var wt worktree.Info
	if q.Branch != "" {
		if wt, err = worktree.Add(ctx, dir, q.Branch); err != nil {
			return StartReply{}, err
		}
	}
	// dropWorktree removes the worktree and the branch this start made: only while no chat row holds them.
	dropWorktree := func(ctx context.Context) {
		if wt.Path == "" {
			return
		}
		err := worktree.Remove(ctx, wt.Path, true)
		if err == nil {
			err = worktree.DeleteBranch(ctx, dir, wt.Branch)
		}
		if err != nil {
			s.logf("refused start: can't remove its worktree %s: %v", wt.Path, err)
		}
	}
	// One transaction: another start's refusal cleanup can't delete the project between the two inserts.
	c, err := s.st.AddProjectChat(ctx, dir, filepath.Base(dir),
		Chat{Title: title(q.Text), Account: q.Account, Provider: q.Provider, Model: q.Model, Worktree: wt.Path, Branch: wt.Branch})
	if err != nil {
		dropWorktree(context.WithoutCancel(ctx))
		return StartReply{}, err
	}
	pid := c.ProjectID
	l, _, err := s.claim(c.ID)
	if err == nil {
		err = s.launch(ctx, c.ID, q.Text, l)
	}
	if err != nil {
		// A refused start (stopping, an unsupported CLI version) leaves no chat behind, nor a project it
		// created, unless the chat got content meanwhile.
		dctx := context.WithoutCancel(ctx)
		derr := s.st.DeleteEmptyChat(dctx, c.ID)
		if derr == nil {
			if _, gone := s.st.ChatByID(dctx, c.ID); errors.Is(gone, sql.ErrNoRows) {
				dropWorktree(dctx)
			}
		}
		if derr == nil && fresh {
			derr = s.st.DeleteEmptyProject(dctx, pid)
		}
		if derr != nil {
			s.logf("refused start %s: can't remove its rows: %v", c.ID, derr)
		}
		return StartReply{}, err
	}
	if wt.Path != "" {
		s.logf("start %s worktree %s branch %s", c.ID, wt.Path, wt.Branch) // health signal (plan R2.WT §WT.Q)
	}
	return StartReply{c.ID}, nil
}

var (
	errStopping  = errors.New("tec-h serve is stopping")
	errEmptySend = errors.New("nothing to send: the message is empty")
)

// claim returns chatID's start in this serve; mine is true when the caller made it and must launch it.
// The check and the claim are one s.mu hold, so two first sends never both start a chat.
func (s *Server) claim(chatID string) (l *launchState, mine bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing { // also for a started chat: a send accepted now would be killed by the shutdown
		return nil, false, errStopping
	}
	s.lastActive = time.Now()
	if l = s.started[chatID]; l != nil {
		return l, false, nil
	}
	l = &launchState{done: make(chan struct{})}
	s.started[chatID] = l
	return l, true, nil
}

// wait blocks until l's start returned and reports whether the chat is started.
func wait(ctx context.Context, l *launchState) (bool, error) {
	select {
	case <-l.done:
		return l.ok, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// title is a new chat's name: the prompt's first line, cut to 80 runes.
func title(prompt string) string {
	t, _, _ := strings.Cut(strings.TrimSpace(prompt), "\n")
	if r := []rune(t); len(r) > 80 {
		t = string(r[:80])
	}
	return t
}

// launch runs the start l claimed: the chat on its account's driver (resuming its NativeID when set) after
// the OnStart hooks. A failed start drops only its own claim, so a later send tries again.
func (s *Server) launch(ctx context.Context, chatID, prompt string, l *launchState) (err error) {
	defer func() {
		s.mu.Lock()
		if l.ok = err == nil; !l.ok && s.started[chatID] == l {
			delete(s.started, chatID)
		}
		s.mu.Unlock()
		close(l.done)
	}()
	// Read here, not by the caller: a move may have changed the chat while this start waited for its claim.
	c, err := s.st.ChatByID(ctx, chatID)
	if err != nil {
		return fmt.Errorf("unknown chat %q", chatID)
	}
	if l.d, err = s.driver(c.Provider, c.Account); err != nil {
		return err
	}
	d, cwd := l.d, s.projectPathOf(ctx, c.ProjectID)
	if cwd == "" {
		return fmt.Errorf("chat %s has no project", c.ID)
	}
	if c.Worktree != "" { // never fall back to the main checkout
		if err := worktreeGone(c); err != nil {
			return err
		}
		cwd = c.Worktree // also StartInfo.Project: Guard's root is where the agent works
	}
	o := StartOpts{ChatID: c.ID, Cwd: cwd, Model: c.Model, Resume: c.NativeID, Prompt: prompt}
	x := startExtras(StartInfo{Provider: c.Provider, Account: c.Account, Project: cwd, ChatID: c.ID})
	o.ExtraArgs, o.ThreadConfig = x.Args, x.ThreadConfig
	if c.Provider == "codex" { // one app-server per account home: its argv comes from the Spawn call only
		o.ExtraArgs = startExtras(StartInfo{Provider: c.Provider, Account: c.Account, Spawn: true}).Args
	}
	return d.Start(ctx, o)
}

// worktreeRemoved is the refusal of a chat whose worktree folder no longer exists: its last path part.
type worktreeRemoved string

func (f worktreeRemoved) Error() string {
	return "This chat's worktree " + string(f) + " was removed. Start a new chat."
}

// worktreeGone returns worktreeRemoved when the chat's worktree folder does not exist, any other stat error
// as is, and nil for a chat in the project's checkout.
func worktreeGone(c Chat) error {
	if c.Worktree == "" {
		return nil
	}
	if _, err := os.Stat(c.Worktree); errors.Is(err, os.ErrNotExist) {
		return worktreeRemoved(filepath.Base(c.Worktree))
	} else if err != nil {
		return err
	}
	return nil
}

// letGo stops the agent serve still holds for a chat whose worktree is gone: its open turn is interrupted
// and the driver drops its child (Forget), so no later text reaches a process in a deleted folder.
func (s *Server) letGo(ctx context.Context, chatID string) {
	s.mu.Lock()
	l, open := s.started[chatID], s.runs[chatID] != nil
	s.mu.Unlock()
	if l == nil {
		return
	}
	if open {
		if err := s.interrupt(ctx, chatID); err != nil {
			s.logf("worktree gone %s: interrupt: %v", chatID, err)
		}
	}
	if ok, err := wait(ctx, l); err != nil || !ok {
		return
	}
	f, ok := l.d.(interface{ Forget(chatID string) bool })
	if !ok || !f.Forget(chatID) {
		s.logf("worktree gone %s: its agent still holds the chat", chatID)
		return
	}
	s.mu.Lock()
	if s.started[chatID] == l {
		delete(s.started, chatID)
	}
	s.mu.Unlock()
}

// release lets go of the idle agent of every started chat whose worktree folder was removed; the remover calls
// it after a removal, so an idle child does not stay in the deleted folder until the next send. A running turn
// is never interrupted here: its next send or serve's exit lets go.
func (s *Server) release(ctx context.Context) {
	s.mu.Lock()
	var ids []string
	for id := range s.started {
		if s.runs[id] == nil {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		if c, err := s.st.ChatByID(ctx, id); err == nil {
			if _, ok := worktreeGone(c).(worktreeRemoved); ok {
				s.letGo(ctx, id)
			}
		}
	}
}

// runStartWait bounds how long send waits for the run its text starts.
const runStartWait = 30 * time.Second

// send sends text to chatID and returns the run its text started. It returns "" when a run was already
// open (the driver queues the text, or adds it to that run, and serve can't tell which run it lands in) or
// when no run started within runStartWait.
func (s *Server) send(ctx context.Context, chatID, text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", errEmptySend
	}
	// The waiter, taken before the chat is read, also marks this send in flight: move refuses meanwhile.
	ch := make(chan string, 1)
	s.mu.Lock()
	s.runWait[chatID] = append(s.runWait[chatID], ch)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.runWait[chatID] = slices.DeleteFunc(s.runWait[chatID], func(w chan string) bool { return w == ch }); len(s.runWait[chatID]) == 0 {
			delete(s.runWait, chatID)
		}
		s.mu.Unlock()
	}()
	c, err := s.st.ChatByID(ctx, chatID)
	if err != nil {
		return "", fmt.Errorf("unknown chat %q", chatID)
	}
	if _, err := s.driver(c.Provider, c.Account); err != nil {
		return "", err
	}
	if err := worktreeGone(c); err != nil { // launch checks too, but a started chat skips launch
		if _, ok := err.(worktreeRemoved); ok { // a transient stat error keeps the agent
			s.letGo(ctx, c.ID)
		}
		return "", err
	}
	s.mu.Lock()
	open := s.runs[c.ID] != nil
	s.mu.Unlock()
	if err := s.deliver(ctx, c.ID, text); err != nil || open {
		return "", err
	}
	select {
	case id := <-ch:
		return id, nil
	case <-time.After(runStartWait):
		return "", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// deliver starts the chat with text, or sends text on the driver another send started it on.
func (s *Server) deliver(ctx context.Context, chatID, text string) error {
	for {
		l, mine, err := s.claim(chatID)
		if err != nil {
			return err
		}
		if mine {
			return s.launch(ctx, chatID, text, l)
		}
		if ok, err := wait(ctx, l); err != nil || ok {
			if err != nil {
				return err
			}
			return l.d.Send(ctx, chatID, text)
		}
	}
}

// move points a chat at another account (of q.Provider, "" = its own; another provider starts fresh), a model
// and a CLI session (native_id, "" = fresh), then sends text there: the next start runs on the new account's driver. Refused while the chat
// runs, starts or takes a send, or while its old driver still runs it (a queued Claude turn, a start whose
// run start serve has not seen yet): the old driver must let go of the chat first (Claude and ACP end its
// idle child), so a move back or on the same account starts it afresh. Each move is one serve.log line.
func (s *Server) move(ctx context.Context, q Query) (SendReply, error) {
	from, to, err := s.moveChat(ctx, q)
	result := "ok"
	if err != nil {
		result = "refused: " + err.Error()
	}
	s.logf("move %s %s -> %s model %q: %s", q.ChatID, from, to, q.Model, result)
	if err != nil || q.Text == "" {
		return SendReply{}, err
	}
	id, err := s.send(ctx, q.ChatID, q.Text)
	return SendReply{id}, err
}

// moveChat does move's checks and change; from and to are the account labels ("?" while unknown).
func (s *Server) moveChat(ctx context.Context, q Query) (from, to string, err error) {
	from, to = "?", "?"
	if strings.HasPrefix(q.Model, "-") {
		return from, to, fmt.Errorf("invalid model %q", q.Model)
	}
	if q.Text != "" && strings.TrimSpace(q.Text) == "" { // refused before moving: the send after it would fail
		return from, to, errEmptySend
	}
	errBusy := &codedError{fmt.Sprintf("chat %s is running: interrupt it or wait for its run to end, then move it", q.ChatID), ErrChatBusy}
	hold := &launchState{done: make(chan struct{})} // sends wait on it until the move is done
	// One s.mu hold reads the chat, checks it and takes the hold, so no other move or send slips in between.
	s.mu.Lock()
	c, err := s.st.ChatByID(ctx, q.ChatID)
	if err != nil {
		s.mu.Unlock()
		return from, to, fmt.Errorf("unknown chat %q", q.ChatID)
	}
	provider := cmp.Or(q.Provider, c.Provider) // "" = stay on the chat's provider
	from, to = label(c.Provider, c.Account), label(provider, q.Account)
	if !slices.Contains(Providers(), provider) {
		s.mu.Unlock()
		return from, to, fmt.Errorf("unknown provider %q", provider)
	}
	if provider != c.Provider && q.NativeID != "" { // a CLI session never resumes on another provider
		s.mu.Unlock()
		return from, to, fmt.Errorf("can't resume a %s session on %s: move with no native_id", c.Provider, provider)
	}
	if _, err := s.Accounts(provider, q.Account); err != nil { // the account must exist for this provider
		s.mu.Unlock()
		return from, to, err
	}
	if s.closing {
		s.mu.Unlock()
		return from, to, errStopping
	}
	busy := s.runs[c.ID] != nil || len(s.runWait[c.ID]) > 0
	prev := s.started[c.ID]
	if prev != nil {
		select {
		case <-prev.done:
		default:
			busy = true
		}
	}
	if !busy {
		s.started[c.ID] = hold
	}
	old := s.drivers[driverKey(c.Provider, c.Account)]
	s.mu.Unlock()
	if busy {
		return from, to, errBusy
	}
	released := true
	if f, ok := old.(interface{ Forget(chatID string) bool }); ok {
		released = f.Forget(c.ID)
	}
	if released {
		err = s.st.MoveChat(ctx, c.ID, provider, q.Account, q.Model, q.NativeID)
	} else {
		err = errBusy
	}
	s.mu.Lock()
	if s.started[c.ID] == hold {
		delete(s.started, c.ID)
		if !released && prev != nil {
			s.started[c.ID] = prev // the old driver still has the chat: sends go on reaching it there
		}
	}
	s.mu.Unlock()
	close(hold.done) // not ok: a waiting send claims again, a new start reading the moved chat
	return from, to, err
}

// projectPathOf is the stored folder of project id, "" when unknown.
func (s *Server) projectPathOf(ctx context.Context, id string) string {
	ps, _ := s.st.Projects(ctx)
	if i := slices.IndexFunc(ps, func(p Project) bool { return p.ID == id }); i >= 0 {
		return ps[i].Path
	}
	return ""
}

func (s *Server) answer(ctx context.Context, q Query) error {
	c, err := s.st.ChatByID(ctx, q.ChatID)
	if err != nil {
		return fmt.Errorf("unknown chat %q", q.ChatID)
	}
	d, err := s.driver(c.Provider, c.Account)
	if err != nil {
		return err
	}
	if err := s.st.AnswerRequest(ctx, c.ID, q.RequestID); err != nil {
		return err
	}
	if err := d.Answer(ctx, c.ID, q.RequestID, q.Answer); err != nil {
		// Nothing was sent: the request stays answerable while its run is open (ReopenRequest checks that).
		if rerr := s.st.ReopenRequest(ctx, c.ID, q.RequestID); rerr != nil && !errors.Is(rerr, sql.ErrNoRows) {
			return errors.Join(err, rerr)
		}
		return err
	}
	status := s.chatStatus(c.ID)
	if ps, err := s.st.PendingRequests(ctx, c.ID); err == nil && len(ps) > 0 {
		status = ChatWaiting
	}
	return s.st.SetChat(ctx, c.ID, status, "")
}

func (s *Server) interrupt(ctx context.Context, chatID string) error {
	c, err := s.st.ChatByID(ctx, chatID)
	if err != nil {
		return fmt.Errorf("unknown chat %q", chatID)
	}
	for {
		s.mu.Lock()
		l := s.started[c.ID]
		if l != nil {
			s.userStop[c.ID] = true
		}
		s.mu.Unlock()
		if l == nil {
			return nil
		}
		ok, err := wait(ctx, l)
		if ok {
			return l.d.Interrupt(ctx, c.ID)
		}
		s.mu.Lock()
		next := s.started[c.ID]
		if next == nil { // the start failed (or a move let go of the chat): nothing runs to stop
			delete(s.userStop, c.ID)
		}
		s.mu.Unlock()
		if err != nil || next == nil {
			return err
		}
		// A newer start, or the entry a refused move put back: stop the chat there.
	}
}

func (s *Server) live(ids []string) map[string]LiveInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]LiveInfo, len(ids))
	for _, id := range ids {
		r := s.runs[id]
		if r == nil {
			out[id] = LiveInfo{}
			continue
		}
		l := LiveInfo{Running: true, Tool: r.tool, CtxUsed: r.ctxUsed, CtxMax: r.ctxMax}
		if q := time.Since(r.last); q >= s.quietAfter {
			l.Quiet = q
		}
		out[id] = l
	}
	return out
}

func (s *Server) health(ctx context.Context) (ServeHealth, error) {
	h := ServeHealth{PID: os.Getpid(), UptimeSec: int64(time.Since(s.begun).Seconds()), Providers: Providers(),
		Drivers: map[string]map[string]any{}, Extras: map[string]any{}}
	h.Children = len(childPIDs(os.Getpid())) // a scan of every process: outside s.mu
	s.mu.Lock()
	h.ActiveChats, h.LastError = len(s.runs), s.lastErr
	for _, r := range s.runs {
		if time.Since(r.last) >= s.quietAfter {
			h.StalledRuns++
		}
	}
	ds := maps.Clone(s.drivers)
	s.mu.Unlock()
	for k, d := range ds {
		if hd, ok := d.(interface{ Health() map[string]any }); ok {
			h.Drivers[label(k[0], k[1])] = hd.Health()
		}
	}
	for _, n := range hookList(&hooks.health) {
		h.Extras[n.name] = n.f()
	}
	var err error
	h.Store, err = s.st.Health(ctx)
	return h, err
}

// label names an account the way the app does: the provider for its default home, else provider:account.
func label(provider, account string) string {
	if account == "" {
		return provider
	}
	return provider + ":" + account
}

// driverKey is the s.drivers key of provider's account: accounts.Default is "", one driver (one Codex
// app-server) for the default home.
func driverKey(provider, account string) [2]string {
	if account == accounts.Default {
		account = ""
	}
	return [2]string{provider, account}
}

// driver returns the running driver of provider's account, starting it (and its event loop) on first use.
func (s *Server) driver(provider, account string) (Driver, error) {
	if !slices.Contains(Providers(), provider) {
		return nil, fmt.Errorf("unknown provider %q", provider)
	}
	k := driverKey(provider, account)
	account = k[1]
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return nil, errStopping
	}
	if d := s.drivers[k]; d != nil {
		return d, nil
	}
	// shortcut: removal applies at next serve start; watch accounts.json if a user ever needs it sooner.
	cfg, err := s.Accounts(provider, account)
	if err != nil {
		return nil, err
	}
	d, err := NewDriver(provider, cfg)
	if err != nil {
		return nil, err
	}
	s.drivers[k] = d
	s.loops.Go(func() {
		for e := range d.Events() {
			s.event(provider, account, e)
		}
	})
	return d, nil
}

func (s *Server) chatStatus(chatID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[chatID] != nil {
		return ChatRunning
	}
	return ChatIdle
}

// event stores one driver event. The daemon writes state only, never a chat line of its own: the app draws
// every notice from the run's status and End.
func (s *Server) event(provider, account string, e Event) {
	ctx := context.Background()
	s.mu.Lock()
	r := s.runs[e.ChatID]
	if r != nil {
		r.last = time.Now()
	}
	s.mu.Unlock()
	var err error
	switch e.Kind {
	case EventRunStart:
		var id string
		if id, err = s.st.StartRun(ctx, e.ChatID); err == nil {
			s.mu.Lock()
			s.runs[e.ChatID] = &openRun{id: id, last: time.Now()}
			for _, ch := range s.runWait[e.ChatID] { // each send removes its own waiter when it returns
				select {
				case ch <- id:
				default: // that send already has its run
				}
			}
			s.mu.Unlock()
			err = s.st.SetChat(ctx, e.ChatID, ChatRunning, "")
			s.logf("run start %s %s", label(provider, account), e.ChatID)
		}
	case EventRunEnd:
		err = s.endRun(ctx, provider, account, e)
	case EventSession:
		err = s.st.SetChat(ctx, e.ChatID, s.chatStatus(e.ChatID), e.NativeID)
	case EventSubagent:
		var p Chat
		if p, err = s.st.ChatByID(ctx, e.ParentChatID); err == nil {
			_, err = s.st.AddChat(ctx, Chat{ID: e.ChatID, ProjectID: p.ProjectID, ParentChatID: p.ID, Title: e.Title,
				Account: account, Provider: provider, Model: p.Model, NativeID: e.NativeID, Worktree: p.Worktree, Branch: p.Branch})
		}
	case EventMessage:
		runID := ""
		if r != nil {
			runID = r.id
		}
		_, err = s.st.AddMessage(ctx, e.ChatID, runID, e.Role, e.Text)
	case EventTool:
		if r != nil {
			s.mu.Lock()
			r.tool = e.Tool
			if e.CtxUsed != 0 || e.CtxMax != 0 {
				r.ctxUsed, r.ctxMax = e.CtxUsed, e.CtxMax
			}
			id, tool, used, mx := r.id, r.tool, r.ctxUsed, r.ctxMax
			s.mu.Unlock()
			err = s.st.TouchRun(ctx, id, tool, used, mx)
		}
	case EventRequest:
		if err = s.st.AddRequest(ctx, Request{ID: e.RequestID, ChatID: e.ChatID, Kind: e.RequestKind,
			PayloadJSON: requestPayload(e)}); err == nil {
			err = s.st.SetChat(ctx, e.ChatID, ChatWaiting, "")
		}
	case EventLimit:
		if e.Limit != nil {
			l := *e.Limit
			l.Provider = provider
			err = s.st.PutLimit(ctx, l)
		}
	case EventError:
		s.mu.Lock()
		s.lastErr = e.Text
		if r != nil {
			r.errText = e.Text
		}
		s.mu.Unlock()
		s.logf("error %s %s: %s", label(provider, account), e.ChatID, e.Text)
	}
	if err != nil {
		s.mu.Lock()
		s.lastErr = err.Error()
		s.mu.Unlock()
		s.logf("store %s %s: %v", e.Kind, e.ChatID, err)
	}
}

// requestPayload is the driver's payload; a sub-agent's request also carries "tec_h_subagent" with that
// chat's title and id, so the app can name it (DECISION 02:07:32Z (a)).
func requestPayload(e Event) string {
	if e.Title == "" && e.NativeID == "" {
		return string(e.Payload)
	}
	var m map[string]any
	if json.Unmarshal(e.Payload, &m) != nil || m == nil {
		m = map[string]any{"request": e.Payload}
	}
	m["tec_h_subagent"] = map[string]string{"title": e.Title, "chat_id": e.NativeID}
	b, _ := json.Marshal(m)
	return string(b)
}

// endRun closes the chat's open run. A run whose child exited (Signal, Stderr or ExitCode set, DECISION
// 02:32:40Z) ends child_exit; otherwise an interrupt the user asked for ends user.
func (s *Server) endRun(ctx context.Context, provider, account string, e Event) error {
	s.mu.Lock()
	r := s.runs[e.ChatID]
	delete(s.runs, e.ChatID)
	user := s.userStop[e.ChatID]
	delete(s.userStop, e.ChatID)
	s.lastActive = time.Now()
	s.mu.Unlock()
	if r == nil {
		return nil
	}
	var end End
	switch {
	case e.Signal != "" || e.Stderr != "" || e.ExitCode != 0:
		end = End{Reason: EndChildExit, ExitCode: e.ExitCode, Signal: e.Signal, LastStderr: e.Stderr}
	case user && e.Status == RunInterrupted:
		end.Reason = EndUser
	}
	if e.Status == RunError && end.Reason == "" { // a child exit already says why, with its own stderr
		// The turn's own error text (Codex: not signed in), else an error event of this run: the app shows it.
		end.LastStderr = cmp.Or(e.Text, r.errText)
	}
	if err := s.st.EndRun(ctx, r.id, e.Status, e.ErrorClass, e.ResetAt, end); err != nil {
		return err
	}
	if err := s.st.SetChat(ctx, e.ChatID, ChatIdle, ""); err != nil {
		return err
	}
	if run, ok, err := s.st.LatestRun(ctx, e.ChatID); err == nil && ok {
		end = run.End // as stored: LastStderr cut to its last line
	}
	s.logf("run end %s %s %s %s", label(provider, account), e.ChatID, e.Status, end.Reason)
	re := RunEnd{ChatID: e.ChatID, RunID: r.id, Provider: provider, Account: account, Status: e.Status,
		ErrorClass: e.ErrorClass, ResetAt: e.ResetAt, End: end}
	for _, f := range hookList(&hooks.runEnd) {
		f(re)
	}
	return nil
}

var logMu sync.Mutex

// logf appends one line to serve.log, rotating it to serve.log.1 past 5 MB. It never carries chat text.
func (s *Server) logf(format string, args ...any) {
	line := time.Now().UTC().Format(time.RFC3339) + " " + fmt.Sprintf(format, args...) + "\n"
	p := filepath.Join(s.Root, "serve.log")
	logMu.Lock()
	defer logMu.Unlock()
	if fi, err := os.Stat(p); err == nil && fi.Size()+int64(len(line)) > 5<<20 {
		os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	f.WriteString(line)
	f.Close()
}
