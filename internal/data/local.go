package data

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ServiceWare20/tec-h/internal/worktree"

	_ "modernc.org/sqlite"
)

type local struct {
	t3, dir, note string
	hist          histCache
	guard         *guardSampler
	sent          sentCache
	repos         repoCache
	links         linkCache
	rateFile      rateCache
	transcripts   transcriptCache
}

func newLocal() *local {
	home, _ := os.UserHomeDir()
	t3, _ := T3Path()
	return &local{t3: t3, dir: filepath.Join(home, ".t3", "userdata")}
}

// T3Path is the t3 tec-h runs: the one on PATH, else ~/.local/bin/t3; found says whether that file exists.
func T3Path() (path string, found bool) {
	if p, err := exec.LookPath("t3"); err == nil {
		return p, true
	}
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".local", "bin", "t3")
	_, err := os.Stat(p)
	return p, home != "" && err == nil
}

func (l *local) Machine() Machine { return Machine{Label: LocalLabel, Reachable: true, Note: l.note} }

// run executes t3 with an argv list (no shell) and returns stdout; a failure carries stderr, trimmed.
func (l *local) run(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, l.t3, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	cmd.WaitDelay = time.Second // a killed t3 must not be held open by its children
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("t3 %s: %s", strings.Join(args[:min(2, len(args))], " "), trim(msg))
	}
	return out.Bytes(), nil
}

func trim(s string) string {
	return head(s, 300)
}

// flagLike rejects values t3 would read as a flag; it takes no `--` separator.
func flagLike(vals ...string) error {
	for _, v := range vals {
		if strings.HasPrefix(v, "-") {
			return fmt.Errorf("invalid argument %q", trim(v))
		}
	}
	return nil
}

func (l *local) json(ctx context.Context, stdin string, v any, args ...string) error {
	b, err := l.run(ctx, stdin, args...)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

type rawThread struct {
	ThreadID, Title, Status, Link, Model, LatestRunID, ActiveRunID string
	ProviderInstanceID                                             string `json:"providerInstanceId"`
	Pinned, Settled                                                bool
	OpenPullRequestCount, PendingRequestCount                      int
	PullRequests                                                   []struct {
		State, Host, Repository, URL string
		Number                       int
	}
	UpdatedAt time.Time
}

func (r rawThread) thread() Thread {
	open := r.OpenPullRequestCount
	if open == 0 {
		for _, pr := range r.PullRequests {
			if strings.EqualFold(pr.State, "open") {
				open++
			}
		}
	}
	return Thread{ID: r.ThreadID, Title: r.Title, Status: r.Status, Provider: r.ProviderInstanceID, Model: r.Model, Link: r.Link,
		Pinned: r.Pinned, Settled: r.Settled, OpenPRs: open, PendingRequests: r.PendingRequestCount, UpdatedAt: r.UpdatedAt,
		LatestRunID: r.LatestRunID, ActiveRunID: r.ActiveRunID}
}

func (l *local) Threads(ctx context.Context, projectPath string) ([]Thread, error) {
	if err := flagLike(projectPath); err != nil {
		return nil, err
	}
	var raw []rawThread
	if err := l.json(ctx, "", &raw, "thread", "list", "--project", projectPath, "--json"); err != nil {
		return nil, err
	}
	pending := l.pendingCounts(ctx)
	wts := l.worktrees(ctx)
	ts := make([]Thread, len(raw))
	for i, r := range raw {
		ts[i] = r.thread()
		ts[i].PendingRequests = max(ts[i].PendingRequests, pending[r.ThreadID])
		ts[i].Branch, ts[i].Worktree = wts[r.ThreadID][0], wts[r.ThreadID][1]
	}
	return ts, nil
}

// worktrees is each worktree chat's branch and folder from T3's payload; `thread list` lacks them.
// An unreadable database gives none.
func (l *local) worktrees(ctx context.Context) map[string][2]string {
	db, err := l.openDB()
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `select thread_id, coalesce(json_extract(payload_json,'$.branch'),''), json_extract(payload_json,'$.worktreePath')
		from orchestration_v2_projection_threads where coalesce(json_extract(payload_json,'$.worktreePath'),'') != ''`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	w := map[string][2]string{}
	for rows.Next() {
		var id, branch, path string
		if rows.Scan(&id, &branch, &path) == nil {
			w[id] = [2]string{branch, path}
		}
	}
	return w
}

// pendingCounts counts each chat's pending runtime requests, as `thread show` does; T3 0.1.11's `thread list` lacks the count.
// An unreadable database gives none, and the list keeps what t3 said.
func (l *local) pendingCounts(ctx context.Context) map[string]int {
	db, err := l.openDB()
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `select thread_id, count(*) from orchestration_v2_projection_runtime_requests
		where status = 'pending' group by thread_id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	n := map[string]int{}
	for rows.Next() {
		var id string
		var c int
		if rows.Scan(&id, &c) == nil {
			n[id] = c
		}
	}
	return n
}

// shortcut: the CLI has no `project list`, so projects come from T3's own sqlite; switch to the CLI once it gets one.
const projectsQuery = `select project_id, title, workspace_root, pinned_at is not null from projection_projects
	where deleted_at is null and archived_at is null order by pinned_at is not null desc, updated_at desc`

// openDB opens T3's database read-only.
func (l *local) openDB() (*sql.DB, error) {
	dsn := (&url.URL{Scheme: "file", Path: filepath.Join(l.dir, "statev2.sqlite"), RawQuery: "mode=ro"}).String()
	return sql.Open("sqlite", dsn)
}

func (l *local) Projects(ctx context.Context) ([]Project, error) {
	ps, err := l.projectRows(ctx)
	if err != nil {
		return nil, err
	}
	eachProject(len(ps), func(i int) {
		// A project whose thread list fails keeps a zero count; the sidebar still lists it.
		ts, _ := l.Threads(ctx, ps[i].Path)
		ps[i].ThreadCount = len(ts)
		for _, t := range ts {
			if t.UpdatedAt.After(ps[i].LastActive) {
				ps[i].LastActive = t.UpdatedAt
			}
		}
	})
	return ps, nil
}

// projectRows is the projects T3 lists, from its database, without thread counts.
func (l *local) projectRows(ctx context.Context) ([]Project, error) {
	db, err := l.openDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, projectsQuery)
	if err != nil {
		return nil, fmt.Errorf("projects: %w", err)
	}
	defer rows.Close()
	var ps []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Title, &p.Path, &p.Pinned); err != nil {
			return nil, err
		}
		ps = append(ps, p)
	}
	return ps, rows.Err()
}

// eachProject runs f(0..n-1), four at a time: one t3 call per project, or one gh lookup per repo.
func eachProject(n int, f func(i int)) {
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			f(i)
		}()
	}
	wg.Wait()
}

func (l *local) Show(ctx context.Context, threadID string) (ThreadState, error) {
	if err := flagLike(threadID); err != nil {
		return ThreadState{}, err
	}
	var st ThreadState
	ok := false
	if th, hok := l.header(ctx, threadID); hok {
		st.Thread = th
		ok = l.messages(ctx, threadID, &st) == nil
	}
	if !ok {
		note := st.SentNote // messages() hands out the sent-list note once; a failed first read must not lose it
		var raw struct {
			Thread   rawThread
			Messages []struct{ Role, RunID, Text string }
		}
		if err := l.json(ctx, "", &raw, "thread", "show", threadID, "--json", "--messages", fmt.Sprint(ShowWindow)); err != nil {
			return ThreadState{}, err
		}
		st = ThreadState{Thread: raw.Thread.thread()}
		if l.messages(ctx, threadID, &st) != nil {
			// T3's database cannot be read: show's own messages, without senders or times, keep the chat readable
			st.Messages = nil
			for _, m := range raw.Messages {
				st.Messages = append(st.Messages, Message{Role: m.Role, RunID: m.RunID, Text: m.Text})
			}
		}
		if st.SentNote == "" {
			st.SentNote = note
		}
	}
	// Only a thread T3 shows with no run (a subagent); a delegated-task chat has its own runs and show is right for it.
	if st.Thread.LatestRunID == "" && st.Thread.ActiveRunID == "" {
		if s := l.subagentStatus(ctx, threadID); s != "" {
			st.Thread.Status = s
		}
	}
	return st, nil
}

// headerQuery derives `thread show`'s header the way T3's threadDetail does. One statement reads one snapshot.
// Its last column is T3's background-work test (pending background tasks, a running tool or sub-agent item, a
// watched PR), a superset of T3's rule: a chat with background work and no active or failed run is left to show.
const headerQuery = `
select t.title,
  coalesce(json_extract(t.payload_json, '$.modelSelection.instanceId'), ''),
  coalesce(json_extract(t.payload_json, '$.modelSelection.model'), ''),
  coalesce((select run_id from orchestration_v2_projection_runs where thread_id = t.thread_id order by ordinal desc limit 1), ''),
  coalesce((select status from orchestration_v2_projection_runs where thread_id = t.thread_id order by ordinal desc limit 1), 'idle'),
  coalesce((select run_id from orchestration_v2_projection_runs where thread_id = t.thread_id
    and status in ('preparing', 'starting', 'running', 'waiting') order by ordinal desc limit 1), ''),
  coalesce((select status from orchestration_v2_projection_runs where thread_id = t.thread_id
    and status in ('preparing', 'starting', 'running', 'waiting') order by ordinal desc limit 1), ''),
  (select count(*) from orchestration_v2_projection_runtime_requests where thread_id = t.thread_id and status = 'pending'),
  exists(select 1 from orchestration_v2_projection_provider_threads where thread_id = t.thread_id
    and CASE WHEN json_valid(payload_json) THEN json_array_length(payload_json, '$.pendingBackgroundTasks') > 0 END)
  or exists(select 1 from orchestration_v2_projection_turn_items where thread_id = t.thread_id
    and type in ('command_execution', 'dynamic_tool', 'subagent') and status in ('pending', 'running', 'waiting'))
  or exists(select 1 from json_each(t.payload_json, '$.pullRequests')
    where CASE WHEN type = 'object' THEN json_type(value, '$.watch') END is not null)
from orchestration_v2_projection_threads t where t.thread_id = ?`

// header reads Show's thread header from T3's database, so a poll starts no `t3 thread show`. false when
// T3's database or environment-id cannot be read, the chat has no row, or only T3 can derive its status.
func (l *local) header(ctx context.Context, threadID string) (Thread, bool) {
	b, err := os.ReadFile(filepath.Join(l.dir, "environment-id"))
	env := strings.TrimSpace(string(b))
	if err != nil || env == "" {
		return Thread{}, false
	}
	db, err := l.openDB()
	if err != nil {
		return Thread{}, false
	}
	defer db.Close()
	// shortcut: differs from JS encodeURIComponent on space and !'()* (no thread id holds them today: 0 of the DB's ids); swap for a replacer if T3 ids ever do
	th := Thread{ID: threadID, Link: "https://app.t3.codes/threads/" + url.QueryEscape(env) + "/" + url.QueryEscape(threadID)}
	var latest, active string
	var background bool
	if err := db.QueryRowContext(ctx, headerQuery, threadID).Scan(&th.Title, &th.Provider, &th.Model,
		&th.LatestRunID, &latest, &th.ActiveRunID, &active, &th.PendingRequests, &background); err != nil {
		return Thread{}, false
	}
	switch {
	case active != "":
		th.Status = active
	case latest == "failed":
		th.Status = latest
	case background:
		return Thread{}, false // T3 says waiting here; its rule is not reimplemented
	default:
		th.Status = latest
	}
	return th, true
}

// subagentStatus is the newest subagents-table status of an agent thread, as the agent row reads it (fill);
// T3 0.1.11's `thread show` says idle for every subagent. "" when there is no row or the database cannot be read.
func (l *local) subagentStatus(ctx context.Context, threadID string) string {
	db, err := l.openDB()
	if err != nil {
		return ""
	}
	defer db.Close()
	var s string
	_ = db.QueryRowContext(ctx, `select status from orchestration_v2_projection_subagents
		where child_thread_id = ? order by updated_at desc limit 1`, threadID).Scan(&s)
	return s
}

func (l *local) Send(ctx context.Context, threadID, text string) (SendResult, error) {
	if err := flagLike(threadID); err != nil {
		return SendResult{}, err
	}
	var sr SendResult
	if err := l.json(ctx, text, &sr, "thread", "send", threadID, "-", "--json"); err != nil {
		return sr, err
	}
	sr.Note = recordSent("messages", sr.MessageID)
	return sr, nil
}

func (l *local) Start(ctx context.Context, projectPath, text string, m ModelChoice, opts []ModelOption) (StartResult, error) {
	args, err := startArgs(projectPath, m, opts)
	if err != nil {
		return StartResult{}, err
	}
	if len(opts) > 0 && !l.hasOptions(ctx) {
		return StartResult{}, errNoOptions
	}
	return l.start(ctx, text, args)
}

var errNoOptions = errors.New("this machine's t3 cannot set model options")

// StartInWorktree starts the chat with t3's --worktree (the project's current branch, else its HEAD commit) and --branch.
// StartResult.Worktree stays empty here: RunCommand sets it as the new remote's marker.
func (l *local) StartInWorktree(ctx context.Context, projectPath, text string, m ModelChoice, opts []ModelOption, branch string) (StartResult, error) {
	args, err := startArgs(projectPath, m, opts)
	if err != nil {
		return StartResult{}, err
	}
	base, err := git(ctx, projectPath, "symbolic-ref", "--short", "-q", "HEAD")
	if errors.Is(err, errNotRepo) {
		return StartResult{}, errors.New("Not a git repository.")
	}
	if err != nil || len(bytes.TrimSpace(base)) == 0 { // detached HEAD: symbolic-ref exits 1 with no output
		if base, err = git(ctx, projectPath, "rev-parse", "--verify", "HEAD"); err != nil {
			return StartResult{}, err
		}
	}
	if err := worktree.ValidateBranch(ctx, projectPath, branch); err != nil { // the same check as own chats
		return StartResult{}, err
	}
	help, err := l.run(ctx, "", "thread", "start", "--help") // one probe for both flags; a missing t3 says so
	switch {
	case err != nil:
		return StartResult{}, err
	case len(opts) > 0 && !bytes.Contains(help, []byte("--option")):
		return StartResult{}, errNoOptions
	case !bytes.Contains(help, []byte("--worktree")):
		return StartResult{}, errors.New("this machine's t3 cannot start a chat in a worktree")
	}
	return l.start(ctx, text, append(args, "--worktree", string(bytes.TrimSpace(base)), "--branch", branch))
}

// startArgs is `thread start` up to the model options, checked.
func startArgs(projectPath string, m ModelChoice, opts []ModelOption) ([]string, error) {
	if err := flagLike(projectPath, m.Provider, m.Model); err != nil {
		return nil, err
	}
	args := []string{"thread", "start", projectPath, "-", "--provider", m.Provider, "--model", m.Model}
	for _, o := range opts {
		if err := checkOption(o); err != nil {
			return nil, err
		}
		args = append(args, "--option", o.ID+"="+o.Value)
	}
	return args, nil
}

func (l *local) start(ctx context.Context, text string, args []string) (StartResult, error) {
	var res StartResult
	if err := l.json(ctx, text, &res, append(args, "--json")...); err != nil {
		return StartResult{}, err
	}
	res.Note = recordSent("threads", res.ThreadID)
	return res, nil
}

// checkOption refuses an id or value t3 could misread: empty, flag-like, or holding '=', a space or a control character.
func checkOption(o ModelOption) error {
	for _, v := range []string{o.ID, o.Value} {
		if v == "" || v[0] == '-' || strings.ContainsFunc(v, func(r rune) bool { return r == '=' || unicode.IsSpace(r) || unicode.IsControl(r) }) {
			return fmt.Errorf("invalid model option %q", trim(o.ID+"="+o.Value))
		}
	}
	return nil
}
