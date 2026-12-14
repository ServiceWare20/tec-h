package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

var remoteTimeout = 8 * time.Second

// remoteSignInTimeout bounds the verb signin on both sides: the remote machine's T3 calls and its session list take longer than a read.
var remoteSignInTimeout = 30 * time.Second

// remoteAppsDeepTimeout bounds `apps` with deep=true (`claude mcp list` has a 30 s limit).
var remoteAppsDeepTimeout = 35 * time.Second

// remoteWorktreeStartTimeout bounds a start with a branch on the remote side (the plan's 30 s for git calls);
// the client waits remoteWorktreeCallTimeout, longer, so it never kills ssh while the remote may still make the chat.
var (
	remoteWorktreeStartTimeout = 30 * time.Second
	remoteWorktreeCallTimeout  = 35 * time.Second
)

// request is the one JSON object sent on ssh's stdin; no value in it is ever on the ssh command line.
type request struct {
	Verb     string            `json:"verb"`
	Backend  string            `json:"backend,omitempty"` // BackendOwn | BackendT3; "" = T3, so an older Mac keeps working
	Project  string            `json:"project,omitempty"`
	Thread   string            `json:"thread,omitempty"`
	Threads  []string          `json:"threads,omitempty"`
	Request  string            `json:"request,omitempty"`
	Answers  map[string]Answer `json:"answers,omitempty"`
	Code     string            `json:"code,omitempty"` // a one-use sign-in code; never logged
	Text     string            `json:"text,omitempty"`
	Provider string            `json:"provider,omitempty"`
	Model    string            `json:"model,omitempty"`
	Options  []ModelOption     `json:"options,omitempty"`
	Branch   string            `json:"branch,omitempty"` // start: in a new worktree on this branch
	Limit    uint64            `json:"limit,omitempty"`
	Before   string            `json:"before,omitempty"` // older: the message id to page back from
	N        int               `json:"n,omitempty"`
	From     time.Time         `json:"from,omitzero"` // markers
	To       time.Time         `json:"to,omitzero"`
	Ref      string            `json:"ref,omitempty"`
	Hash     string            `json:"hash,omitempty"`
	Deep     bool              `json:"deep,omitempty"`
	Star     *struct {
		ModelChoice
		On bool
	} `json:"star,omitempty"`
}

// signsIn is a sign-in verb: it gets remoteSignInTimeout, and its timeout is its own error, not the machine's.
func signsIn(verb string) bool { return verb == "signin" || verb == "signin.auto" }

func callTimeout(req request) time.Duration {
	switch {
	case signsIn(req.Verb):
		return remoteSignInTimeout
	case req.Verb == "apps" && req.Deep:
		return remoteAppsDeepTimeout
	case req.Verb == "commands": // own probes run up to ownProbeCap on the remote side
		return remoteCommandsTimeout
	case req.Verb == "start" && req.Branch != "": // t3 runs `git worktree add`, a full checkout
		return remoteWorktreeCallTimeout
	default:
		return remoteTimeout
	}
}

var (
	_ GitReader   = (*local)(nil)
	_ GitReader   = (*remote)(nil)
	_ StatsReader = (*local)(nil)
	_ StatsReader = (*remote)(nil)
	_ AppsReader  = (*local)(nil)
	_ AppsReader  = (*remote)(nil)
)

type remote struct {
	label   string
	backend string // BackendOwn | BackendT3: which of the remote machine's backends this entry reads
	skipped bool   // label or TEC_H_REMOTE_BIN failed the check; never reaches ssh
	hasOwn  bool   // own entry: `backends` listed own once (under mu)
	older   string // own entry: the remote has no own backend; this note stays for the whole session (under mu)
	base    string

	mu        sync.Mutex
	bin       string // the remote binary: .local/bin/tec-h, or TEC_H_REMOTE_BIN
	alt       string // the older name tried once when bin is not installed there; "" for a binary the user named
	reachable bool
	note      string
}

// useAlt reports whether a call that found no bin should run again: once switched to alt, every call uses it.
func (r *remote) useAlt(bin string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if bin != r.bin { // another call switched already
		return true
	}
	if r.alt == "" {
		return false
	}
	r.bin, r.alt = r.alt, ""
	return true
}

func (r *remote) Machine() Machine {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := Machine{Label: r.label, Remote: true, Reachable: r.reachable, Note: r.note, Backend: r.backend, Host: r.label}
	if r.backend == BackendOwn {
		m.Label += OwnSuffix
	}
	return m
}

// twinReader is everything a remote T3 entry serves except the machine-level Guard and Apps.
type twinReader interface {
	Backend
	OlderReader
	MarkerReader
	RequestReader
	RequestBatchReader
	AgentReader
	UsageReader
	GitReader
	StatsReader
	SignInner
	WorktreeStarter
}

// t3Twin is a remote's T3 entry when its own entry is listed too: the own entry serves Guard and Apps for that
// machine, so the UI's type asserts skip the twin and the machine is polled once per tick.
type t3Twin struct{ twinReader }

func (r *remote) set(reachable bool, note string) {
	r.mu.Lock()
	r.reachable, r.note = reachable, note
	if reachable && r.older != "" { // a machine-level call that worked does not clear it
		r.note = r.older
	}
	r.mu.Unlock()
}

// chatVerbs are the verbs answered by one backend's chats; the others (git, guard, apps, backends) are machine-level.
var chatVerbs = map[string]bool{"projects": true, "threads": true, "show": true, "send": true, "start": true, "older": true,
	"markers": true, "agents": true, "requests": true, "requests.many": true, "live": true, "answer": true, "signin": true,
	"signin.auto": true, "signout": true, "usage": true, "catalog": true, "star": true, "chatstats": true, "agentstats": true, "commands": true}

// errNoT3 is a remote tec-h's answer to a T3 chat verb when that machine has no t3.
var errNoT3 = errors.New("no t3 here")

// noOwn holds the remotes whose tec-h answered "unknown verb backends" (an older tec-h): Machines lists no
// "· own" entry for them for the whole session (DECISION code-check-R31F-r1 #7). A `backends` reply without own
// (runner can't start there) is not kept here.
var noOwn struct {
	sync.Mutex
	hosts map[string]bool
}

func noOwnHost(label string) bool {
	noOwn.Lock()
	defer noOwn.Unlock()
	return noOwn.hosts[label]
}

func markNoOwn(label string) {
	noOwn.Lock()
	defer noOwn.Unlock()
	if noOwn.hosts == nil {
		noOwn.hosts = map[string]bool{}
	}
	noOwn.hosts[label] = true
}

// call sends req; an own entry first checks once, with `backends`, that the remote tec-h has an own backend, because
// an older tec-h ignores the backend field and would answer with its T3 chats.
func (r *remote) call(ctx context.Context, req request, v any) error {
	if r.backend == BackendOwn && chatVerbs[req.Verb] {
		if err := r.checkOwn(ctx); err != nil {
			return err
		}
	}
	err := r.send(ctx, req, v)
	if err != nil && err.Error() == errNoT3.Error() {
		msg := "no t3 on " + r.label
		r.set(true, msg)
		return errors.New(msg)
	}
	return err
}

// checkOwn asks `backends` until it lists own. An older tec-h ("unknown verb backends") is refused, with no ssh,
// for the whole session and keeps its note; a reply without own (runner can't start there) is refused with its
// fix and asked again on the next call.
func (r *remote) checkOwn(ctx context.Context) error {
	older := fmt.Errorf("%s runs an older tec-h. Install the new one there: %w", r.label, ErrOldRemote)
	r.mu.Lock()
	ok := r.hasOwn
	r.mu.Unlock()
	switch {
	case ok:
		return nil
	case noOwnHost(r.label):
		r.markOlder(older)
		return older
	}
	var reply struct{ Backends []string }
	err := r.send(ctx, request{Verb: "backends"}, &reply)
	switch {
	case err == nil && slices.Contains(reply.Backends, BackendOwn):
		r.mu.Lock()
		r.hasOwn = true
		r.mu.Unlock()
		return nil
	case err == nil: // a new tec-h whose runner can't start there; asked again next time, so a fix shows at once
		msg := r.label + ": tec-h's runner can't start there. Run `ssh " + r.label + " tec-h setup --check` to see why."
		r.set(true, msg)
		return errors.New(msg)
	case err.Error() == "unknown verb backends":
		markNoOwn(r.label)
		r.markOlder(older)
		return older
	}
	return err
}

func (r *remote) markOlder(e error) {
	r.mu.Lock()
	r.older = e.Error()
	r.mu.Unlock()
	r.set(true, e.Error())
}

// send runs one `tec-h data` over ssh.
func (r *remote) send(ctx context.Context, req request, v any) error {
	if r.skipped {
		return errors.New(r.base)
	}
	if r.backend == BackendOwn {
		req.Backend = BackendOwn
	}
	body, _ := json.Marshal(req)
	timeout := callTimeout(req)
	r.mu.Lock()
	bin := r.bin
	r.mu.Unlock()
	callCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "ControlMaster=auto",
		"-o", "ControlPath=~/.ssh/tec-h-%C", "-o", "ControlPersist=10m", "--", r.label, bin, "data")
	cmd.Stdin = bytes.NewReader(body)
	cmd.WaitDelay = time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case errors.Is(ctx.Err(), context.Canceled): // the caller stopped waiting (esc); the machine's state is unknown, so keep it
		return ctx.Err()
	case errors.Is(ctx.Err(), context.DeadlineExceeded) && signsIn(req.Verb):
		// a slow sign-in is that sign-in's error; the remote machine still answers everything else
		return fmt.Errorf("%s did not finish signing in within %d s", r.label, int(timeout.Seconds()))
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		r.set(false, "timed out")
		return errors.New("ssh " + r.label + ": timed out")
	case err == nil:
		r.set(true, r.base)
		return json.Unmarshal(out.Bytes(), v)
	case errors.As(err, &ee) && ee.ExitCode() == 127 && r.useAlt(bin): // the remote shell found no such command
		return r.send(callCtx, req, v)
	case errors.As(err, &ee) && ee.ExitCode() == 127 && r.backend == BackendOwn:
		msg := "no tec-h on " + r.label
		r.set(true, msg)
		return errors.New(msg)
	case errors.As(err, &ee) && ee.ExitCode() != 255:
		r.set(true, r.base)
		var e struct{ Error string }
		if json.Unmarshal(out.Bytes(), &e) == nil && e.Error != "" {
			return errors.New(trim(e.Error))
		}
	}
	msg := trim(strings.TrimSpace(errb.String()))
	if msg == "" {
		msg = err.Error()
	}
	if ee != nil && ee.ExitCode() != 255 {
		return errors.New(msg)
	}
	r.set(false, msg)
	return errors.New(msg)
}

func (r *remote) Projects(ctx context.Context) (ps []Project, err error) {
	return ps, r.call(ctx, request{Verb: "projects"}, &ps)
}

func (r *remote) Threads(ctx context.Context, projectPath string) (ts []Thread, err error) {
	return ts, r.call(ctx, request{Verb: "threads", Project: projectPath}, &ts)
}

func (r *remote) Show(ctx context.Context, threadID string) (st ThreadState, err error) {
	return st, r.call(ctx, request{Verb: "show", Thread: threadID}, &st)
}

func (r *remote) Send(ctx context.Context, threadID, text string) (sr SendResult, err error) {
	return sr, r.call(ctx, request{Verb: "send", Thread: threadID, Text: text}, &sr)
}

// Start reads the remote machine's {"threadId","note"} reply, or the bare id string an older remote tec-h sends.
func (r *remote) Start(ctx context.Context, projectPath, text string, m ModelChoice, opts []ModelOption) (StartResult, error) {
	return r.start(ctx, request{Verb: "start", Project: projectPath, Text: text, Provider: m.Provider, Model: m.Model, Options: opts})
}

// StartInWorktree sends start with a branch; an older remote ignores it and replies without Worktree.
func (r *remote) StartInWorktree(ctx context.Context, projectPath, text string, m ModelChoice, opts []ModelOption, branch string) (StartResult, error) {
	res, err := r.start(ctx, request{Verb: "start", Project: projectPath, Text: text, Provider: m.Provider, Model: m.Model, Options: opts, Branch: branch})
	if err == nil && res.Worktree == "" {
		res.Note = "Started in the main checkout: tec-h on " + r.label + " is older. Update it to use worktrees."
	}
	return res, err
}

func (r *remote) start(ctx context.Context, req request) (StartResult, error) {
	var raw json.RawMessage
	if err := r.call(ctx, req, &raw); err != nil {
		return StartResult{}, err
	}
	var res StartResult
	if json.Unmarshal(raw, &res.ThreadID) == nil {
		return res, nil
	}
	return res, json.Unmarshal(raw, &res)
}

func (r *remote) Older(ctx context.Context, threadID string, before Message, n int) ([]Message, bool, error) {
	var page olderPage
	err := r.mapErr("older", r.call(ctx, request{Verb: "older", Thread: threadID, Before: before.ID, N: n}, &page))
	return page.Messages, page.More, err
}

func (r *remote) Markers(ctx context.Context, threadID string, from, to time.Time) (ms []Marker, err error) {
	return ms, r.mapErr("markers", r.call(ctx, request{Verb: "markers", Thread: threadID, From: from, To: to}, &ms))
}

type olderPage struct {
	Messages []Message
	More     bool
}

func (r *remote) Agents(ctx context.Context, threadID string) (t AgentTree, err error) {
	return t, r.call(ctx, request{Verb: "agents", Thread: threadID}, &t)
}

func (r *remote) Requests(ctx context.Context, threadID string) (rs []Request, err error) {
	return rs, r.call(ctx, request{Verb: "requests", Thread: threadID}, &rs)
}

func (r *remote) RequestsMany(ctx context.Context, threadIDs []string) (rm map[string][]Request, err error) {
	return rm, r.call(ctx, request{Verb: "requests.many", Threads: threadIDs}, &rm)
}

// Answer sends through the remote verb `answer`: the remote machine's tec-h validates and sends with its own session,
// so the token never leaves the remote machine.
func (r *remote) Answer(ctx context.Context, threadID, requestID string, answers map[string]Answer) error {
	var ok string
	return r.mapErr("answer", r.call(ctx, request{Verb: "answer", Thread: threadID, Request: requestID, Answers: answers}, &ok))
}

// SignIn sends the code on stdin to the remote machine's tec-h, which signs in to that machine's T3 and keeps the session there.
func (r *remote) SignIn(ctx context.Context, code string) (res SignInResult, err error) {
	return res, r.mapErr("signin", r.call(ctx, request{Verb: "signin", Code: code}, &res))
}

// SignInAuto asks the remote machine's tec-h to make its own code and sign in with it; no code crosses ssh.
func (r *remote) SignInAuto(ctx context.Context) (res SignInResult, err error) {
	return res, r.mapErr("signin.auto", r.call(ctx, request{Verb: "signin.auto"}, &res))
}

func (r *remote) SignOut(ctx context.Context) (msg string, err error) {
	return msg, r.mapErr("signout", r.call(ctx, request{Verb: "signout"}, &msg))
}

// mapErr turns the remote tec-h's error texts back into the errors the UI tests with errors.Is.
func (r *remote) mapErr(verb string, err error) error {
	switch {
	case err == nil:
		return nil
	case err.Error() == "unknown verb "+verb:
		return fmt.Errorf("%s runs an older tec-h. Install the new one there: %w", r.label, ErrOldRemote)
	case err.Error() == ErrSignIn.Error(), err.Error() == "sign in to T3 to answer from t3c": // alias: t3c (an older remote's text)
		return ErrSignIn
	case err.Error() == ErrNoAnswer.Error():
		return ErrNoAnswer
	}
	return err
}

func (r *remote) Live(ctx context.Context, threadID string) (lv Live, err error) {
	return lv, r.call(ctx, request{Verb: "live", Thread: threadID}, &lv)
}

// Usage over ssh; an older remote tec-h answers "unknown verb usage" and the machine stays reachable.
func (r *remote) Usage(ctx context.Context) (us []Usage, err error) {
	return us, r.call(ctx, request{Verb: "usage"}, &us)
}

// Guard over ssh (read only); an older remote tec-h answers "unknown verb guard" and the machine stays reachable.
func (r *remote) Guard(ctx context.Context, limit uint64) (ls []ChatLoad, err error) {
	return ls, r.mapErr("guard", r.call(ctx, request{Verb: "guard", Limit: limit}, &ls))
}

// Catalog over ssh; an older remote tec-h answers "unknown verb catalog" and the machine stays reachable.
func (r *remote) Catalog(ctx context.Context) (c Catalog, err error) {
	return c, r.call(ctx, request{Verb: "catalog"}, &c)
}

func (r *remote) StarModel(ctx context.Context, c ModelChoice, on bool) error {
	var ok any
	req := request{Verb: "star", Star: &struct {
		ModelChoice
		On bool
	}{c, on}}
	return r.call(ctx, req, &ok)
}

// Commands over ssh; an older remote tec-h answers "unknown verb commands", mapped to ErrOldRemote. The rows
// are cleaned again here: they crossed the wire.
func (r *remote) Commands(ctx context.Context, provider, projectPath, chatID string) (cl CommandList, err error) {
	err = r.mapErr("commands", r.call(ctx, request{Verb: "commands", Provider: provider, Project: projectPath, Thread: chatID}, &cl))
	return cleanList(cl), err
}

func (r *remote) GitLog(ctx context.Context, project, ref string) (lg GitLog, err error) {
	return lg, r.call(ctx, request{Verb: "gitlog", Project: project, Ref: ref}, &lg)
}

func (r *remote) CommitDetail(ctx context.Context, project, hash string) (d CommitDetail, err error) {
	return d, r.call(ctx, request{Verb: "commit", Project: project, Hash: hash}, &d)
}

func (r *remote) PRs(ctx context.Context, project string) (pl PRList, err error) {
	return pl, r.call(ctx, request{Verb: "prs", Project: project}, &pl)
}

func (r *remote) ChatStats(ctx context.Context, project string) (cs []ChatStats, err error) {
	return cs, r.call(ctx, request{Verb: "chatstats", Project: project}, &cs)
}

func (r *remote) AgentStats(ctx context.Context, project string) (as []AgentStats, err error) {
	return as, r.call(ctx, request{Verb: "agentstats", Project: project}, &as)
}

func (r *remote) Apps(ctx context.Context, deep bool) (as []App, err error) {
	return as, r.call(ctx, request{Verb: "apps", Deep: deep}, &as)
}

// checkKnownProject verifies project is an absolute path equal to one of this machine's T3 projects before git or gh runs.
func (l *local) checkKnownProject(ctx context.Context, project string) error {
	if !filepath.IsAbs(project) {
		return fmt.Errorf("unknown project %q", trim(project))
	}
	ps, err := l.projectRows(ctx)
	if err != nil {
		return err
	}
	for _, p := range ps {
		if p.Path == project {
			return nil
		}
	}
	return fmt.Errorf("unknown project %q", trim(project))
}

// Version is this binary's version, answered by the verb `backends`; main sets it.
var Version = "dev"

// chatReader is the chat verbs one backend of this machine serves.
type chatReader interface {
	Backend
	OlderReader
	RequestReader
	RequestBatchReader
	AgentReader
	UsageReader
	CommandLister
}

// RunCommand is `tec-h data`: it reads one JSON request from stdin and prints the JSON answer.
// The remote backend sends it over ssh, so no request value ever reaches a shell.
// It stops at the same deadline as the Mac side, so a hung t3 does not outlive the ssh session.
func RunCommand(stdin io.Reader, out io.Writer) int {
	fail := func(err error) int {
		json.NewEncoder(out).Encode(map[string]string{"error": err.Error()})
		return 1
	}
	var req request
	if err := json.NewDecoder(stdin).Decode(&req); err != nil {
		return fail(err)
	}
	var (
		l   = newLocal()
		v   any
		err error
	)
	// b serves the chat verbs of the named backend; the machine-level verbs (git, guard, apps, backends) use l.
	var b chatReader = l
	known := l.checkKnownProject
	switch req.Backend {
	case "", BackendT3:
	case BackendOwn:
		o := &ownBackend{call: ownClient().Call, l: l}
		b, known = o, o.knownProject
	default:
		return fail(errors.New("unknown backend"))
	}
	own := req.Backend == BackendOwn
	// The Mac shows "no t3 on <host>"; the sign-in verbs keep their own no-t3 answer.
	if !own && chatVerbs[req.Verb] && !strings.HasPrefix(req.Verb, "sign") && !l.hasT3() {
		return fail(errNoT3)
	}
	timeout := callTimeout(req)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	switch req.Verb {
	case "projects":
		v, err = b.Projects(ctx)
	case "threads":
		v, err = b.Threads(ctx, req.Project)
	case "show":
		v, err = b.Show(ctx, req.Thread)
	case "send":
		v, err = b.Send(ctx, req.Thread, req.Text)
	case "start":
		ws, ok := b.(WorktreeStarter)
		switch {
		case req.Branch == "":
			v, err = b.Start(ctx, req.Project, req.Text, ModelChoice{req.Provider, req.Model}, req.Options)
		case ok:
			var res StartResult
			wctx, wcancel := context.WithTimeout(ctx, remoteWorktreeStartTimeout)
			res, err = ws.StartInWorktree(wctx, req.Project, req.Text, ModelChoice{req.Provider, req.Model}, req.Options, req.Branch)
			wcancel()
			res.Worktree = req.Branch // the new-remote marker, for every backend; an older tec-h never sets it
			v = res
		default:
			err = errors.New("this machine's tec-h cannot start a chat in a worktree")
		}
	case "older":
		var p olderPage
		p.Messages, p.More, err = b.Older(ctx, req.Thread, Message{ID: req.Before}, req.N)
		v = p
	case "markers":
		if err = errOwnMarkers; !own {
			v, err = l.Markers(ctx, req.Thread, req.From, req.To)
		}
	case "agents":
		v, err = b.Agents(ctx, req.Thread)
	case "requests":
		v, err = b.Requests(ctx, req.Thread)
	case "requests.many":
		v, err = b.RequestsMany(ctx, req.Threads)
	case "live":
		v, err = b.Live(ctx, req.Thread)
	case "answer":
		v, err = "ok", b.Answer(ctx, req.Thread, req.Request, req.Answers)
	case "signin", "signin.auto", "signout":
		switch {
		case own:
			err = errOwnSignIn
		case req.Verb == "signin":
			v, err = l.SignIn(ctx, req.Code)
		case req.Verb == "signin.auto":
			v, err = l.SignInAuto(ctx)
		default:
			v, err = l.SignOut(ctx)
		}
	case "usage":
		v, err = b.Usage(ctx)
	case "guard":
		v, err = l.Guard(ctx, req.Limit)
	case "catalog":
		v, err = b.Catalog(ctx)
	case "star":
		if req.Star == nil {
			err = errors.New("star: no model given")
		} else {
			err = b.StarModel(ctx, req.Star.ModelChoice, req.Star.On)
		}
	case "gitlog":
		if err = known(ctx, req.Project); err == nil {
			v, err = l.GitLog(ctx, req.Project, req.Ref)
		}
	case "commands":
		if err = known(ctx, req.Project); err == nil {
			v, err = b.Commands(ctx, req.Provider, req.Project, req.Thread)
		}
	case "commit":
		if err = known(ctx, req.Project); err == nil {
			v, err = l.CommitDetail(ctx, req.Project, req.Hash)
		}
	case "prs":
		if err = known(ctx, req.Project); err == nil {
			v, err = l.PRs(ctx, req.Project)
		}
	case "chatstats", "agentstats":
		switch {
		case own:
			err = errOwnStats
		case req.Verb == "chatstats":
			v, err = l.ChatStats(ctx, req.Project)
		default:
			v, err = l.AgentStats(ctx, req.Project)
		}
	case "apps":
		v, err = l.Apps(ctx, req.Deep)
	case "backends":
		bs := []string{}
		if ownCanStart() {
			bs = append(bs, BackendOwn)
		}
		if l.hasT3() {
			bs = append(bs, BackendT3)
		}
		v = map[string]any{"backends": bs, "version": Version}
	default:
		err = errors.New("unknown verb " + req.Verb)
	}
	if err != nil {
		return fail(err)
	}
	json.NewEncoder(out).Encode(v)
	return 0
}
