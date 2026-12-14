package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/accounts"
	runner "github.com/ServiceWare20/tec-h/internal/own"
)

// Own-chat refusals for the verbs tec-h's own runner does not have (verb table, plan R3.1.F).
var (
	errOwnMarkers = errors.New("markers are not available for tec-h chats yet")
	errOwnStar    = errors.New("starring models is not available for tec-h chats yet")
	errOwnSignIn  = errors.New("tec-h has no sign-in of its own; run tec-h setup")
	errOwnStats   = errors.New("stats cover T3 chats only for now")
)

// defaultModel is the catalog's one model per provider: Start sends no --model, so the CLI uses its own default.
// shortcut: the drivers do not list models yet; read them from each CLI once a driver reports its list.
const defaultModel = "default"

// ownBackend is tec-h's own runner on this machine, reached through `tec-h serve`'s socket. On the Mac side it is
// "this Mac"; on a remote it answers the verbs sent with backend=runner.
type ownBackend struct {
	call   func(ctx context.Context, q runner.Query, out any) error
	l      *local // this machine's one *local: Git, Guard, Guard stop and Apps are machine-level (plan R3.1.F 6)
	launch string // the folder tec-h was started in, resolved; "" on remotes

	base string // a lasting warning (machines.json unreadable); shown while serve is up

	mu   sync.Mutex
	note string // "down: <why>" when serve could not start
}

var (
	_ Backend            = (*ownBackend)(nil)
	_ OlderReader        = (*ownBackend)(nil)
	_ RequestReader      = (*ownBackend)(nil)
	_ RequestBatchReader = (*ownBackend)(nil)
	_ AgentReader        = (*ownBackend)(nil)
	_ UsageReader        = (*ownBackend)(nil)
	_ RunStopper         = (*ownBackend)(nil)
	_ GitReader          = (*ownBackend)(nil)
	_ GuardReader        = (*ownBackend)(nil)
	_ GuardStopper       = (*ownBackend)(nil)
	_ AppsReader         = (*ownBackend)(nil)
	_ WorktreeStarter    = (*ownBackend)(nil)
)

func newOwn(l *local, launch string) *ownBackend {
	return &ownBackend{call: ownClient().Call, l: l, launch: launchFolder(launch)}
}

// ownRoot is the runner's folder (its store is read for Guard titles); tests point it at a temp folder.
var ownRoot = runner.RunnerRoot

// ownClient is the client of this user's serve. A test binary never starts one (it would start itself) and never
// reaches the user's: it dials only TEC_H_TEST_SOCKET.
func ownClient() *runner.Client {
	c := runner.NewClient()
	if testing.Testing() {
		c.Cmd, c.Socket = nil, os.Getenv("TEC_H_TEST_SOCKET")
	}
	return c
}

// ownCanStart reports whether serve's start checks pass on this machine (setup --check's Preflight). A test
// binary never checks the user's real runner folder (Preflight reads the passwd home, not $HOME):
// TEC_H_TEST_PREFLIGHT=fail stands in for a failing check, and it reaches the fake ssh's `data` child too.
func ownCanStart() bool {
	if testing.Testing() {
		return os.Getenv("TEC_H_TEST_PREFLIGHT") != "fail"
	}
	return runner.Preflight() == nil
}

// hasT3 reports whether this machine has a t3 binary (on PATH, else ~/.local/bin/t3).
func (l *local) hasT3() bool {
	_, err := os.Stat(l.t3)
	return err == nil
}

// launchFolder is dir resolved, or "" for / and the home folder, which are never offered as a project.
func launchFolder(dir string) string {
	r, err := filepath.EvalSymlinks(dir)
	if err != nil || r == "/" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil {
		if h, err := filepath.EvalSymlinks(home); err == nil && h == r {
			return ""
		}
	}
	return r
}

func (o *ownBackend) Machine() Machine {
	o.mu.Lock()
	defer o.mu.Unlock()
	m := Machine{Label: LocalOwnLabel, Reachable: o.note == "", Note: o.note, Backend: BackendOwn}
	if m.Note == "" {
		m.Note = o.base
	}
	return m
}

// serveDown reports whether err says serve could not be started (not a refusal, a timeout or a stopping serve).
func serveDown(err error) bool {
	var se *runner.ServeError
	return errors.As(err, &se) || errors.Is(err, runner.ErrNotRunning) || errors.Is(err, runner.ErrServeNotStarted)
}

// do calls serve; a failure to start it marks the entry down with the reason, any answer from serve clears that.
func (o *ownBackend) do(ctx context.Context, q runner.Query, out any) error {
	err := o.call(ctx, q, out)
	o.mu.Lock()
	switch {
	case serveDown(err):
		o.note = "down: " + trim(err.Error())
	case err == nil || ctx.Err() == nil:
		o.note = ""
	}
	o.mu.Unlock()
	return err
}

func (o *ownBackend) list(ctx context.Context, projectID string) (r runner.ListReply, err error) {
	return r, o.do(ctx, runner.Query{Op: "list", ProjectID: projectID}, &r)
}

func (o *ownBackend) show(ctx context.Context, chatID string, before int64, n int) (r runner.ShowReply, err error) {
	return r, o.do(ctx, runner.Query{Op: "show", ChatID: chatID, Before: before, N: n}, &r)
}

func (o *ownBackend) Projects(ctx context.Context) ([]Project, error) {
	r, err := o.list(ctx, "")
	if err != nil {
		return nil, err
	}
	ps := make([]Project, 0, len(r.Projects)+1)
	seen := false
	for _, p := range r.Projects {
		ps = append(ps, Project{ID: p.ID, Title: cleanText(p.Title), Path: p.Path, Pinned: p.Pinned, ThreadCount: p.Chats, LastActive: p.LastActive})
		seen = seen || p.Path == o.launch
	}
	if o.launch != "" && !seen { // the first project without T3 (plan R3.1.F 5c)
		ps = append(ps, Project{Title: filepath.Base(o.launch), Path: o.launch})
	}
	return ps, nil
}

// projectID is the store id of the project at path, "" when the store has none.
func (o *ownBackend) projectID(ctx context.Context, path string) (string, error) {
	r, err := o.list(ctx, "")
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(path); err == nil {
		path = p
	}
	for _, p := range r.Projects {
		if p.Path == path {
			return p.ID, nil
		}
	}
	return "", nil
}

func (o *ownBackend) Threads(ctx context.Context, projectPath string) ([]Thread, error) {
	id, err := o.projectID(ctx, projectPath)
	if err != nil || id == "" {
		return []Thread{}, err
	}
	r, err := o.list(ctx, id)
	if err != nil {
		return nil, err
	}
	ts := make([]Thread, 0, len(r.Chats))
	for _, c := range r.Chats {
		ts = append(ts, ownThread(c))
	}
	return ts, nil
}

// providerLabel is what the app shows for a chat's account: the provider id on the default home, else <provider>:<label>.
func providerLabel(provider, account string) string {
	if account == "" || account == accounts.Default {
		return provider
	}
	return provider + ":" + account
}

// splitProvider undoes providerLabel.
func splitProvider(p string) (provider, account string) {
	provider, account, _ = strings.Cut(p, ":")
	return provider, account
}

func ownThread(c runner.ChatInfo) Thread {
	t := Thread{ID: c.ID, Title: cleanText(c.Title), Status: ownStatus(c), Provider: providerLabel(c.Provider, c.Account),
		Model: c.Model, Pinned: c.Pinned, Settled: c.Settled, PendingRequests: c.PendingRequests, UpdatedAt: c.UpdatedAt,
		LatestRunID: c.LatestRunID, ActiveRunID: c.ActiveRunID, Worktree: c.Worktree, Branch: c.Branch}
	if c.End.Reason != "" || c.RunStatus == runner.RunError || c.End.LastStderr != "" { // serve sets no reason for a Codex error run
		t.End = RunEnd{Reason: c.End.Reason, ExitCode: c.End.ExitCode, Signal: c.End.Signal, LastStderr: cleanText(c.End.LastStderr)}
	}
	return t
}

// ownStatus maps a chat and its latest run to T3's status words: child_exit → failed; restart, user and no_resume → interrupted.
func ownStatus(c runner.ChatInfo) string {
	switch {
	case c.Status == runner.ChatRunning || c.Status == runner.ChatWaiting:
		return c.Status
	case c.End.Reason == runner.EndChildExit || c.RunStatus == runner.RunError:
		return "failed"
	case c.End.Reason != "" || c.RunStatus == runner.RunInterrupted:
		return "interrupted"
	case c.RunStatus == runner.RunDone:
		return "completed"
	}
	return "idle"
}

func ownMessages(ms []runner.Message, provider string) []Message {
	driver := ownDriver(provider)
	out := make([]Message, 0, len(ms))
	for _, m := range ms {
		// In T3's terms (the UI's sender table): the user typed it in an app ("web" reads "you"), a reply comes
		// from the provider (reads the chat's provider label, in its driver's colour).
		msg := Message{ID: strconv.FormatInt(m.Seq, 10), Role: m.Role, RunID: m.RunID, Text: m.Text, At: m.CreatedAt,
			By: "agent", Source: "provider", Driver: driver}
		switch m.Role {
		case "user":
			msg.By, msg.Source, msg.Driver = "user", "web", ""
		case "system": // a driver's note about the run (ACP: "<agent> does not offer model …"): shown as the agent's line
			msg.Role = "assistant"
		}
		out = append(out, msg)
	}
	return out
}

// ownDriver is a serve provider (account apart) as a T3 driver name, the key of the UI's speaker colours.
func ownDriver(provider string) string {
	if provider == "claude" {
		return "claudeAgent"
	}
	return provider // "codex", or the ACP agent's id
}

func (o *ownBackend) Show(ctx context.Context, threadID string) (ThreadState, error) {
	r, err := o.show(ctx, threadID, 0, ShowWindow)
	if err != nil {
		return ThreadState{}, err
	}
	return ThreadState{Thread: ownThread(r.Chat), Messages: ownMessages(r.Messages, r.Chat.Provider)}, nil
}

func (o *ownBackend) Older(ctx context.Context, threadID string, before Message, n int) ([]Message, bool, error) {
	seq, err := strconv.ParseInt(before.ID, 10, 64)
	if err != nil || seq <= 0 {
		return nil, false, fmt.Errorf("older: bad message id %q", trim(before.ID))
	}
	r, err := o.show(ctx, threadID, seq, max(n, 1))
	if err != nil {
		return nil, false, err
	}
	return ownMessages(r.Messages, r.Chat.Provider), r.More, nil
}

func (o *ownBackend) Send(ctx context.Context, threadID, text string) (SendResult, error) {
	var r struct{ RunID string }
	if err := o.do(ctx, runner.Query{Op: "send", ChatID: threadID, Text: text}, &r); err != nil {
		return SendResult{}, err
	}
	return SendResult{RunID: r.RunID, Delivery: "started"}, nil
}

func (o *ownBackend) Start(ctx context.Context, projectPath, text string, m ModelChoice, opts []ModelOption) (StartResult, error) {
	return o.StartInWorktree(ctx, projectPath, text, m, opts, "")
}

// StartInWorktree starts the chat in a new worktree on branch; serve makes it ("" = the project's checkout).
func (o *ownBackend) StartInWorktree(ctx context.Context, projectPath, text string, m ModelChoice, _ []ModelOption, branch string) (StartResult, error) {
	provider, account := splitProvider(m.Provider)
	model := m.Model
	if model == defaultModel {
		model = ""
	}
	var r runner.StartReply
	err := o.do(ctx, runner.Query{Op: "start", Project: projectPath, Text: text, Provider: provider, Account: account, Model: model, Branch: branch}, &r)
	return StartResult{ThreadID: r.ChatID}, err
}

// Catalog lists each provider whose CLI or agent is here, once per account in accounts.json.
func (o *ownBackend) Catalog(context.Context) (Catalog, error) {
	accts, err := accounts.Load()
	if err != nil {
		return Catalog{}, err
	}
	var c Catalog
	add := func(id, driver string) {
		c.Providers = append(c.Providers, Provider{ID: id, Name: id, Driver: driver, Status: "ready",
			Models: []CatModel{{Slug: defaultModel, Name: "Default model", Default: true}}})
	}
	for _, p := range accounts.Providers {
		if _, err := exec.LookPath(p); err != nil {
			continue
		}
		add(p, p)
		for _, a := range accts {
			if a.Provider == p && a.Label != accounts.Default {
				add(providerLabel(p, a.Label), p)
			}
		}
	}
	for _, a := range runner.ACPAgents() {
		add(a, a)
	}
	if len(c.Providers) > 0 {
		c.Default = ModelChoice{c.Providers[0].ID, defaultModel}
	}
	return c, nil
}

func (o *ownBackend) StarModel(context.Context, ModelChoice, bool) error { return errOwnStar }

func (o *ownBackend) StopRun(ctx context.Context, threadID string) error {
	return o.do(ctx, runner.Query{Op: "interrupt", ChatID: threadID}, nil)
}

func (o *ownBackend) Live(ctx context.Context, threadID string) (Live, error) {
	var r map[string]runner.LiveInfo
	if err := o.do(ctx, runner.Query{Op: "live", ChatIDs: []string{threadID}}, &r); err != nil {
		return Live{}, err
	}
	li := r[threadID]
	return Live{Tool: head(cleanText(li.Tool), 60), CtxUsed: li.CtxUsed, CtxMax: li.CtxMax, Quiet: li.Quiet}, nil
}

func (o *ownBackend) Agents(ctx context.Context, threadID string) (AgentTree, error) {
	r, err := o.show(ctx, threadID, 0, 1)
	if err != nil {
		return AgentTree{}, err
	}
	t := AgentTree{RootID: threadID, Agents: []Agent{}}
	for _, a := range r.Agents {
		parent := a.ParentChatID
		if parent == threadID {
			parent = ""
		}
		t.Agents = append(t.Agents, Agent{ThreadID: a.ID, ParentID: parent, Depth: a.Depth, Title: cleanText(a.Title),
			Provider: providerLabel(a.Provider, a.Account), Model: a.Model, Status: ownStatus(runner.ChatInfo{Chat: a.Chat}), StartedAt: a.UpdatedAt})
	}
	return t, nil
}

func (o *ownBackend) Usage(ctx context.Context) ([]Usage, error) {
	var ls []runner.Limit
	if err := o.do(ctx, runner.Query{Op: "usage"}, &ls); err != nil {
		return nil, err
	}
	var us []Usage
	for _, l := range ls {
		if l.Provider == "" { // stored before migration 4: no provider to name it by
			continue
		}
		id := providerLabel(l.Provider, l.Account)
		i := slices.IndexFunc(us, func(u Usage) bool { return u.Instance == id })
		if i < 0 {
			us, i = append(us, Usage{Instance: id, Name: id, Driver: l.Provider}), len(us)
		}
		us[i].Limits = append(us[i].Limits, Limit{Window: l.Window, UsedPct: l.UsedPct, ResetsAt: l.ResetsAt})
		if l.SeenAt.After(us[i].AsOf) {
			us[i].AsOf = l.SeenAt
		}
	}
	return us, nil
}

func (o *ownBackend) Requests(ctx context.Context, threadID string) ([]Request, error) {
	r, err := o.show(ctx, threadID, 0, 1)
	if err != nil {
		return nil, err
	}
	rs := []Request{}
	for _, q := range r.Requests {
		rs = append(rs, ownRequest(r.Chat.Provider, providerLabel(r.Chat.Provider, r.Chat.Account), q))
	}
	return rs, nil
}

func (o *ownBackend) RequestsMany(ctx context.Context, threadIDs []string) (map[string][]Request, error) {
	if len(threadIDs) > maxRequestThreads {
		return nil, fmt.Errorf("requests: more than %d chats", maxRequestThreads)
	}
	rm := make(map[string][]Request, len(threadIDs))
	for _, id := range threadIDs {
		rs, err := o.Requests(ctx, id)
		if err != nil {
			return nil, err
		}
		rm[id] = rs
	}
	return rm, nil
}

// ownPayload is the union of the request payloads the drivers store: Claude's can_use_tool request, Codex's
// request params, ACP's session/request_permission, plus serve's "tec_h_subagent".
type ownPayload struct {
	ToolName string          `json:"tool_name"` // Claude
	Input    json.RawMessage `json:"input"`     // Claude
	// Codex
	Command            string          `json:"command"`
	Reason             string          `json:"reason"`
	GrantRoot          string          `json:"grantRoot"`
	Permissions        json.RawMessage `json:"permissions"`
	AvailableDecisions []any           `json:"availableDecisions"`
	Questions          []struct {
		ID, Header, Question string
		Options              []struct{ Label, Description string }
	} `json:"questions"`
	// ACP
	ToolCall *struct {
		Title     string `json:"title"`
		Locations []struct {
			Path string `json:"path"`
		} `json:"locations"`
	} `json:"toolCall"`
	Options []struct {
		OptionID string `json:"optionId"`
		Name     string `json:"name"`
	} `json:"options"`
	Sub *struct{ Title string } `json:"tec_h_subagent"`
}

// claudeQuestions is AskUserQuestion's input.
type claudeQuestions struct {
	Questions []struct {
		Question, Header string
		MultiSelect      bool `json:"multiSelect"`
		Options          []struct{ Label, Description string }
	}
}

// ownRequest maps a stored request to the app's shape: a question keeps its questions; an approval becomes one
// question ApprovalQuestion whose options are Allow and Deny (ACP: the agent's own labels) (plan R3.1.F 5b).
// who is the chat's provider label ("claude", "claude:work"), used in the option notes.
func ownRequest(provider, who string, q runner.Request) Request {
	r := Request{ID: q.ID, ThreadID: q.ChatID, Kind: q.Kind, CreatedAt: q.CreatedAt}
	var p ownPayload
	_ = json.Unmarshal([]byte(q.PayloadJSON), &p) // a bad payload still lists the request, with no detail
	if q.Kind == "question" {
		var cq claudeQuestions
		if provider == "claude" && json.Unmarshal(p.Input, &cq) == nil {
			for _, x := range cq.Questions { // Claude's questions have no id: answers are keyed by the question text
				nq := Question{ID: x.Question, Header: cleanText(x.Header), Text: cleanText(x.Question), Multi: x.MultiSelect}
				for _, o := range x.Options {
					nq.Options = append(nq.Options, Option{cleanText(o.Label), cleanText(o.Description)})
				}
				r.Questions = append(r.Questions, nq)
			}
		}
		for _, x := range p.Questions {
			nq := Question{ID: x.ID, Header: cleanText(x.Header), Text: cleanText(x.Question)}
			for _, o := range x.Options {
				nq.Options = append(nq.Options, Option{cleanText(o.Label), cleanText(o.Description)})
			}
			r.Questions = append(r.Questions, nq)
		}
		return r
	}
	if q.Kind != "approval" {
		return r
	}
	// Option notes word for word from R3.D's own-approval panel row; who is the chat's provider label.
	once, toldNo := "run it this once", who+" is told no and carries on"
	a := &Approval{}
	opts := []Option{{Allow, once}, {Deny, toldNo}}
	switch {
	case provider == "claude":
		var in struct {
			Command, Path string
			FilePath      string `json:"file_path"`
		}
		_ = json.Unmarshal(p.Input, &in)
		a.Tool, a.Command = p.ToolName, firstOf(in.Command, in.FilePath, in.Path)
	case provider == "codex":
		switch {
		case len(p.Permissions) > 0:
			a.Tool, a.Command = "permissions", string(p.Permissions)
			opts = []Option{{Allow, who + " keeps these permissions until this turn ends"}, {Deny, "no permissions are granted; " + who + " carries on"}}
		case p.Command != "":
			a.Tool, a.Command = "Command", p.Command // the panel's word for a Codex command (design-check-R3U-built-r2 #1)
		default:
			a.Tool, a.Command = "file change", firstOf(p.GrantRoot, p.Reason)
		}
		if a.DenyEndsTurn = codexCancelOnly(p) && len(p.Permissions) == 0; a.DenyEndsTurn {
			opts[1].Desc = who + " stops; the turn ends and the chat waits for you"
		}
	case p.ToolCall != nil:
		a.Tool = p.ToolCall.Title
		var paths []string
		for _, l := range p.ToolCall.Locations {
			paths = append(paths, l.Path)
		}
		a.Command = strings.Join(paths, " ")
		opts = nil // the agent's own options, labels as sent, no notes
		for _, o := range p.Options {
			opts = append(opts, Option{Label: cleanText(o.Name)})
		}
	}
	if p.Sub != nil {
		a.Subagent = head(cleanText(p.Sub.Title), 80)
	}
	a.Tool, a.Command = head(cleanText(a.Tool), 80), head(cleanText(a.Command), 2000)
	r.Approval = a
	r.Detail = strings.TrimSuffix(a.Tool+": "+a.Command, ": ")
	if a.DenyEndsTurn {
		r.Detail += " (Deny ends the turn)"
	}
	if a.Subagent != "" {
		r.Detail += " (sub-agent " + a.Subagent + ")"
	}
	r.Detail = head(r.Detail, 300)
	r.Questions = []Question{{ID: ApprovalQuestion, Header: "Approve", Text: r.Detail, Options: opts}}
	return r
}

func firstOf(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// codexCancelOnly: the server lists its decisions and decline is not one, so the only refusal is cancel.
func codexCancelOnly(p ownPayload) bool {
	return len(p.AvailableDecisions) > 0 && !slices.Contains(p.AvailableDecisions, any("decline"))
}

// Answer maps the app's answer to the driver's answer JSON; serve and the driver check it again.
func (o *ownBackend) Answer(ctx context.Context, threadID, requestID string, answers map[string]Answer) error {
	r, err := o.show(ctx, threadID, 0, 1)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(r.Requests, func(q runner.Request) bool { return q.ID == requestID })
	if i < 0 {
		return errors.New("this request is no longer waiting")
	}
	body, err := ownAnswer(r.Chat.Provider, r.Requests[i], answers)
	if err != nil {
		return err
	}
	return o.do(ctx, runner.Query{Op: "answer", ChatID: threadID, RequestID: requestID, Answer: body}, nil)
}

// ownAnswer builds the answer JSON for one stored request (plan R3.1.F 5b, one line per method).
func ownAnswer(provider string, q runner.Request, answers map[string]Answer) (json.RawMessage, error) {
	req := ownRequest(provider, provider, q) // notes play no part in the answer
	var p ownPayload
	_ = json.Unmarshal([]byte(q.PayloadJSON), &p)
	if q.Kind == "question" {
		if err := checkAnswers([]Request{req}, req.ID, answers); err != nil {
			return nil, err
		}
		if provider == "claude" {
			in := map[string]any{}
			if json.Unmarshal(p.Input, &in) != nil {
				return nil, errors.New("this question cannot be answered")
			}
			got := map[string]string{}
			for _, x := range req.Questions {
				got[x.ID] = strings.Join(answerValues(answers[x.ID]), ", ")
			}
			in["answers"] = got
			return json.Marshal(map[string]any{"behavior": "allow", "updatedInput": in})
		}
		got := map[string]map[string][]string{}
		for _, x := range req.Questions {
			got[x.ID] = map[string][]string{"answers": answerValues(answers[x.ID])}
		}
		return json.Marshal(map[string]any{"answers": got})
	}
	if q.Kind != "approval" {
		return nil, ErrNoAnswer
	}
	a, ok := answers[ApprovalQuestion]
	if len(answers) != 1 || !ok || len(a.Picks) != 1 || a.Other != "" ||
		!slices.ContainsFunc(req.Questions[0].Options, func(o Option) bool { return o.Label == a.Picks[0] }) {
		return nil, errors.New("an approval takes exactly one of its choices")
	}
	allow := a.Picks[0] == Allow
	switch {
	case provider == "claude" && allow:
		return json.Marshal(map[string]json.RawMessage{"behavior": json.RawMessage(`"allow"`), "updatedInput": p.Input})
	case provider == "claude":
		return json.Marshal(map[string]string{"behavior": "deny", "message": "Denied in tec-h."})
	case provider == "codex" && len(p.Permissions) > 0 && allow:
		return json.Marshal(map[string]any{"permissions": p.Permissions, "scope": "turn"})
	case provider == "codex" && len(p.Permissions) > 0:
		return json.RawMessage(`{"permissions":{}}`), nil
	case provider == "codex" && allow:
		return json.RawMessage(`{"decision":"accept"}`), nil
	case provider == "codex" && codexCancelOnly(p):
		return json.RawMessage(`{"decision":"cancel"}`), nil
	case provider == "codex":
		return json.RawMessage(`{"decision":"decline"}`), nil
	}
	for _, o := range p.Options { // ACP: the chosen option's id
		if cleanText(o.Name) == a.Picks[0] {
			return json.Marshal(map[string]string{"optionId": o.OptionID})
		}
	}
	return nil, errors.New("an approval takes exactly one of its choices")
}

func answerValues(a Answer) []string {
	v := slices.Clone(a.Picks)
	if a.Other != "" {
		v = append(v, a.Other)
	}
	return v
}

// Machine-level readers: the same *local as this machine's T3 entry, so one Guard sample serves both.

func (o *ownBackend) GitLog(ctx context.Context, project, ref string) (GitLog, error) {
	return o.l.GitLog(ctx, project, ref)
}

func (o *ownBackend) CommitDetail(ctx context.Context, project, hash string) (CommitDetail, error) {
	return o.l.CommitDetail(ctx, project, hash)
}

func (o *ownBackend) PRs(ctx context.Context, project string) (PRList, error) {
	return o.l.PRs(ctx, project)
}

func (o *ownBackend) Guard(ctx context.Context, limit uint64) ([]ChatLoad, error) {
	return o.l.Guard(ctx, limit)
}

func (o *ownBackend) Stop(ctx context.Context, req StopRequest) StopResult { return o.l.Stop(ctx, req) }

func (o *ownBackend) Apps(ctx context.Context, deep bool) ([]App, error) { return o.l.Apps(ctx, deep) }

// knownProject reports whether path is a project of the own store (remote git verbs with backend=own).
func (o *ownBackend) knownProject(ctx context.Context, path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("unknown project %q", trim(path))
	}
	r, err := o.list(ctx, "")
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(r.Projects, func(p runner.Project) bool { return p.Path == path }) {
		return fmt.Errorf("unknown project %q", trim(path))
	}
	return nil
}
