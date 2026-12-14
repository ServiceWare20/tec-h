package data

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	runner "github.com/ServiceWare20/tec-h/internal/own"
)

// fakeServe answers the runner's socket protocol from handlers keyed by op and records every query.
type fakeServe struct {
	sock string
	mu   sync.Mutex
	got  []runner.Query
}

type serveHandlers map[string]func(runner.Query) (any, error)

func newFakeServe(t *testing.T, h serveHandlers) *fakeServe {
	t.Helper()
	dir, err := os.MkdirTemp("", "fs") // short: a unix socket path has a ~104 byte limit
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeServe{sock: filepath.Join(dir, "s")}
	l, err := net.Listen("unix", f.sock)
	must(t, err)
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var q runner.Query
				if json.NewDecoder(c).Decode(&q) != nil {
					return
				}
				f.mu.Lock()
				f.got = append(f.got, q)
				f.mu.Unlock()
				r := map[string]any{}
				if fn := h[q.Op]; fn == nil {
					r["error"] = "unknown request " + q.Op
				} else if v, err := fn(q); err != nil {
					r["error"] = err.Error()
				} else if v != nil {
					r["result"] = v
				}
				json.NewEncoder(c).Encode(r)
			}()
		}
	}()
	return f
}

func (f *fakeServe) queries(op string) []runner.Query {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []runner.Query
	for _, q := range f.got {
		if q.Op == op {
			out = append(out, q)
		}
	}
	return out
}

func (f *fakeServe) backend(launch string) *ownBackend {
	c := &runner.Client{Socket: f.sock}
	return &ownBackend{call: c.Call, l: newLocal(), launch: launch}
}

var t1 = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

// ownStore is the fake store the handlers serve: one project with a running Claude chat and a failed Codex chat.
func ownStore() serveHandlers {
	chats := []runner.ChatInfo{
		{Chat: runner.Chat{ID: "c1", ProjectID: "p1", Title: "fix\x1b it", Provider: "claude", Model: "opus", Status: runner.ChatRunning,
			PendingRequests: 1, UpdatedAt: t1, LatestRunID: "r1", ActiveRunID: "r1"}, RunStatus: runner.RunRunning},
		{Chat: runner.Chat{ID: "c2", ProjectID: "p1", Title: "port", Provider: "codex", Account: "work", Status: runner.ChatIdle, UpdatedAt: t1},
			RunStatus: runner.RunError, End: runner.End{Reason: runner.EndChildExit, ExitCode: 2, LastStderr: "panic:\x07 boom"}},
	}
	approval := `{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"},"tec_h_subagent":{"title":"helper","chat_id":"c9"}}`
	return serveHandlers{
		"list": func(q runner.Query) (any, error) {
			r := runner.ListReply{Projects: []runner.Project{{ID: "p1", Path: "/work/own", Title: "own", Chats: 2, LastActive: t1}}}
			if q.ProjectID == "p1" {
				r.Chats = chats
			}
			return r, nil
		},
		"show": func(q runner.Query) (any, error) {
			i := slices.IndexFunc(chats, func(c runner.ChatInfo) bool { return c.ID == q.ChatID })
			if i < 0 {
				return nil, errors.New(`unknown chat "` + q.ChatID + `"`)
			}
			r := runner.ShowReply{Chat: chats[i], More: q.Before > 0}
			r.Messages = []runner.Message{{ChatID: q.ChatID, Seq: 3, RunID: "r1", Role: "user", Text: "hi", CreatedAt: t1},
				{ChatID: q.ChatID, Seq: 4, RunID: "r1", Role: "assistant", Text: "hello", CreatedAt: t1}}
			if q.ChatID == "c2" { // a driver's note (ACP's "does not offer model" is one)
				r.Messages = append(r.Messages, runner.Message{ChatID: "c2", Seq: 5, RunID: "r1", Role: "system", Text: "note", CreatedAt: t1})
			}
			if q.ChatID == "c1" {
				r.Requests = []runner.Request{{ID: "q1", ChatID: "c1", Kind: "approval", PayloadJSON: approval, CreatedAt: t1}}
			} else if q.ChatID == "c2" { // an account chat: its notes name "codex:work"
				r.Requests = []runner.Request{{ID: "q2", ChatID: "c2", Kind: "approval", PayloadJSON: `{"command":"ls"}`, CreatedAt: t1}}
			}
			if q.ChatID == "c1" {
				r.Agents = []runner.TreeChat{{Chat: runner.Chat{ID: "s1", ParentChatID: "c1", Title: "sub", Provider: "claude", Account: "work", Status: runner.ChatRunning}, Depth: 1},
					{Chat: runner.Chat{ID: "s2", ParentChatID: "s1", Title: "subsub", Provider: "claude"}, Depth: 2}}
			}
			return r, nil
		},
		"send":      func(runner.Query) (any, error) { return map[string]string{"RunID": "r7"}, nil },
		"start":     func(runner.Query) (any, error) { return runner.StartReply{ChatID: "c3"}, nil },
		"interrupt": func(runner.Query) (any, error) { return nil, nil },
		"answer":    func(runner.Query) (any, error) { return nil, nil },
		"live": func(q runner.Query) (any, error) {
			return map[string]runner.LiveInfo{"c1": {Running: true, Tool: "Bash: ls", CtxUsed: 5, CtxMax: 9, Quiet: 11 * time.Minute}, "c2": {}}, nil
		},
		"usage": func(runner.Query) (any, error) {
			return []runner.Limit{{Provider: "claude", Window: "5h", UsedPct: 40, ResetsAt: t1, SeenAt: t1},
				{Provider: "claude", Account: "work", Window: "week", UsedPct: 90, SeenAt: t1},
				{Account: "old", Window: "5h"}}, nil
		},
	}
}

func TestOwnBackendReads(t *testing.T) {
	f := newFakeServe(t, ownStore())
	o := f.backend("/tmp/launch")
	ctx := context.Background()

	ps, err := o.Projects(ctx)
	if err != nil || len(ps) != 2 || ps[0] != (Project{ID: "p1", Title: "own", Path: "/work/own", ThreadCount: 2, LastActive: t1}) ||
		ps[1] != (Project{Title: "launch", Path: "/tmp/launch"}) {
		t.Fatalf("Projects = %+v, %v", ps, err)
	}
	ts, err := o.Threads(ctx, "/work/own")
	if err != nil || len(ts) != 2 {
		t.Fatalf("Threads = %+v, %v", ts, err)
	}
	if c := ts[0]; c.ID != "c1" || c.Title != "fix  it" || c.Status != "running" || c.Provider != "claude" || c.Model != "opus" ||
		c.ActiveRunID != "r1" || !IsWaiting(c) {
		t.Fatalf("c1 = %+v", c)
	}
	if c := ts[1]; c.Status != "failed" || c.Provider != "codex:work" || c.End != (RunEnd{Reason: "child_exit", ExitCode: 2, LastStderr: "panic:  boom"}) {
		t.Fatalf("c2 = %+v", c)
	}
	if ts, err := o.Threads(ctx, "/elsewhere"); err != nil || len(ts) != 0 {
		t.Fatalf("Threads of a folder with no store row = %+v, %v", ts, err)
	}

	st, err := o.Show(ctx, "c1")
	// By/Source as the UI's sender table reads them: the user's text is "you", the reply the provider label
	// (QA qa-R3-Q1-r1 #1: with Source "" both read "unknown sender").
	want := []Message{{ID: "3", Role: "user", RunID: "r1", Text: "hi", At: t1, By: "user", Source: "web"},
		{ID: "4", Role: "assistant", RunID: "r1", Text: "hello", At: t1, By: "agent", Source: "provider", Driver: "claudeAgent"}}
	if err != nil || st.Thread.ID != "c1" || !reflect.DeepEqual(st.Messages, want) {
		t.Fatalf("Show = %+v, %v", st, err)
	}
	// An account chat keys its colour on the driver ("codex", not "codex:work"); a driver's system note reads as
	// the agent's line (design-check-R3QF2ui-built-r1 #1, code-check-R3QF2data-r1 #2).
	st2, err := o.Show(ctx, "c2")
	want2 := []Message{want[0], {ID: "4", Role: "assistant", RunID: "r1", Text: "hello", At: t1, By: "agent", Source: "provider", Driver: "codex"},
		{ID: "5", Role: "assistant", RunID: "r1", Text: "note", At: t1, By: "agent", Source: "provider", Driver: "codex"}}
	if err != nil || st2.Thread.Provider != "codex:work" || !reflect.DeepEqual(st2.Messages, want2) {
		t.Fatalf("Show c2 = %+v, %v", st2, err)
	}
	if q := f.queries("show"); q[len(q)-1].N != ShowWindow {
		t.Fatalf("show asked for %d messages, want %d", q[len(q)-1].N, ShowWindow)
	}
	if ms, more, err := o.Older(ctx, "c1", st.Messages[0], 20); err != nil || !more || len(ms) != 2 || ms[1].Driver != "claudeAgent" {
		t.Fatalf("Older = %v %v %v", ms, more, err)
	}
	if q := f.queries("show"); q[len(q)-1].Before != 3 || q[len(q)-1].N != 20 {
		t.Fatalf("older query %+v, want before seq 3, n 20", q[len(q)-1])
	}

	if sr, err := o.Send(ctx, "c1", "go on"); err != nil || sr.RunID != "r7" {
		t.Fatalf("Send = %+v, %v", sr, err)
	}
	if q := f.queries("send")[0]; q.ChatID != "c1" || q.Text != "go on" {
		t.Fatalf("send query %+v", q)
	}
	if r, err := o.Start(ctx, "/work/own", "do it", ModelChoice{"claude:work", defaultModel}, nil); err != nil || r.ThreadID != "c3" {
		t.Fatalf("Start = %+v, %v", r, err)
	}
	if q := f.queries("start")[0]; q.Provider != "claude" || q.Account != "work" || q.Model != "" || q.Project != "/work/own" || q.Text != "do it" {
		t.Fatalf("start query %+v", q)
	}

	rs, err := o.Requests(ctx, "c1")
	if err != nil || len(rs) != 1 || rs[0].Kind != "approval" || rs[0].Detail != "Bash: ls (sub-agent helper)" ||
		*rs[0].Approval != (Approval{Tool: "Bash", Command: "ls", Subagent: "helper"}) ||
		!reflect.DeepEqual(rs[0].Questions, []Question{{ID: ApprovalQuestion, Header: "Approve", Text: "Bash: ls (sub-agent helper)",
			Options: []Option{{Allow, "run it this once"}, {Deny, "claude is told no and carries on"}}}}) {
		t.Fatalf("Requests = %+v, %v", rs, err)
	}
	if rm, err := o.RequestsMany(ctx, []string{"c1", "c2"}); err != nil || len(rm["c1"]) != 1 || len(rm["c2"]) != 1 ||
		!reflect.DeepEqual(rm["c2"][0].Questions[0].Options, []Option{{Allow, "run it this once"}, {Deny, "codex:work is told no and carries on"}}) {
		t.Fatalf("RequestsMany = %+v, %v", rm, err)
	}

	tree, err := o.Agents(ctx, "c1")
	if err != nil || tree.RootID != "c1" || len(tree.Agents) != 2 ||
		tree.Agents[0].ThreadID != "s1" || tree.Agents[0].ParentID != "" || tree.Agents[0].Provider != "claude:work" || tree.Agents[0].Status != "running" ||
		tree.Agents[1].ParentID != "s1" || tree.Agents[1].Depth != 2 {
		t.Fatalf("Agents = %+v, %v", tree, err)
	}

	us, err := o.Usage(ctx)
	if err != nil || len(us) != 2 || us[0].Instance != "claude" || us[1].Instance != "claude:work" || us[1].Driver != "claude" ||
		us[0].Limits[0] != (Limit{Window: "5h", UsedPct: 40, ResetsAt: t1}) || !us[0].AsOf.Equal(t1) {
		t.Fatalf("Usage = %+v, %v", us, err)
	}

	if lv, err := o.Live(ctx, "c1"); err != nil || lv.Quiet != 11*time.Minute || lv.Tool != "Bash: ls" || lv.CtxUsed != 5 || lv.CtxMax != 9 {
		t.Fatalf("Live c1 = %+v, %v", lv, err)
	}
	if lv, err := o.Live(ctx, "c2"); err != nil || lv.Quiet != 0 {
		t.Fatalf("Live c2 = %+v, %v (a run under QuietAfter has Quiet 0)", lv, err)
	}

	if err := o.StopRun(ctx, "c1"); err != nil || len(f.queries("interrupt")) != 1 || f.queries("interrupt")[0].ChatID != "c1" {
		t.Fatalf("StopRun: %v %+v", err, f.queries("interrupt"))
	}
	if err := o.StarModel(ctx, ModelChoice{}, true); err != errOwnStar {
		t.Fatalf("StarModel = %v", err)
	}
	if m := o.Machine(); m.Label != LocalOwnLabel || !m.Reachable || m.Remote || !IsOwn(o) {
		t.Fatalf("Machine = %+v", m)
	}
}

// R2.WT.S: an own chat starts in a worktree through serve's start with a branch, and its row's worktree
// and branch reach the Thread.
func TestOwnThreadWorktree(t *testing.T) {
	f := newFakeServe(t, ownStore())
	var ws WorktreeStarter = f.backend("")
	r, err := ws.StartInWorktree(context.Background(), "/work/own", "hi", ModelChoice{Provider: "claude:work", Model: defaultModel}, nil, "tec-h/abc123")
	if err != nil || r.ThreadID != "c3" || r.Worktree != "" {
		t.Fatalf("StartInWorktree = %+v %v", r, err)
	}
	want := runner.Query{Op: "start", Project: "/work/own", Text: "hi", Provider: "claude", Account: "work", Branch: "tec-h/abc123"}
	if qs := f.queries("start"); len(qs) != 1 || !reflect.DeepEqual(qs[0], want) {
		t.Fatalf("start queries = %+v, want %+v", qs, want)
	}
	th := ownThread(runner.ChatInfo{Chat: runner.Chat{ID: "c", Worktree: "/wt/own-abc123/tec-h-abc123", Branch: "tec-h/abc123"}})
	if th.Worktree != "/wt/own-abc123/tec-h-abc123" || th.Branch != "tec-h/abc123" {
		t.Fatalf("ownThread = %+v", th)
	}
	if th := ownThread(runner.ChatInfo{Chat: runner.Chat{ID: "c"}}); th.Worktree != "" || th.Branch != "" {
		t.Fatalf("main-checkout chat = %+v", th)
	}
}

// Provider label (design Q4): an account's default home shows the provider id, any other account <provider>:<label>.
func TestOwnProviderLabel(t *testing.T) {
	for _, c := range [][3]string{{"claude", "", "claude"}, {"claude", "default", "claude"}, {"claude", "work", "claude:work"}} {
		if got := providerLabel(c[0], c[1]); got != c[2] {
			t.Errorf("providerLabel(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

// TestOwnRunEnd: each end reason reaches Thread.End and maps Thread.Status (plan R3.1.F 5a).
func TestOwnRunEnd(t *testing.T) {
	for _, c := range []struct {
		run    string
		end    runner.End
		status string
	}{
		{runner.RunError, runner.End{Reason: runner.EndChildExit, ExitCode: 3, LastStderr: "Error: x"}, "failed"},
		// A Codex run that fails: serve sets no reason, only the error text (qa-R3-r2 Q1 #4).
		{runner.RunError, runner.End{LastStderr: "stream error: 401"}, "failed"},
		{runner.RunError, runner.End{ExitCode: 1}, "failed"},                // an error run: its End even with no text
		{runner.RunDone, runner.End{LastStderr: "warning: x"}, "completed"}, // text alone is passed on
		{runner.RunInterrupted, runner.End{Reason: runner.EndChildExit, ExitCode: -1, Signal: "killed"}, "failed"},
		{runner.RunInterrupted, runner.End{Reason: runner.EndRestart}, "interrupted"},
		{runner.RunInterrupted, runner.End{Reason: runner.EndUser}, "interrupted"},
		{runner.RunInterrupted, runner.End{Reason: runner.EndNoResume}, "interrupted"},
		{runner.RunDone, runner.End{}, "completed"},
		{"", runner.End{}, "idle"},
	} {
		ci := runner.ChatInfo{Chat: runner.Chat{ID: "c", Provider: "claude", Status: runner.ChatIdle}, RunStatus: c.run, End: c.end}
		f := newFakeServe(t, serveHandlers{
			"show": func(runner.Query) (any, error) { return runner.ShowReply{Chat: ci}, nil },
			"list": func(q runner.Query) (any, error) {
				return runner.ListReply{Projects: []runner.Project{{ID: "p", Path: "/p"}}, Chats: []runner.ChatInfo{ci}}, nil
			},
		})
		o := f.backend("")
		st, err := o.Show(context.Background(), "c")
		ts, err2 := o.Threads(context.Background(), "/p")
		want := RunEnd{Reason: c.end.Reason, ExitCode: c.end.ExitCode, Signal: c.end.Signal, LastStderr: c.end.LastStderr}
		if err != nil || err2 != nil || st.Thread.End != want || st.Thread.Status != c.status || len(ts) != 1 || ts[0].End != want || ts[0].Status != c.status {
			t.Errorf("%s %+v: show %+v, threads %+v (%v %v); want %s %+v", c.run, c.end, st.Thread, ts, err, err2, c.status, want)
		}
	}
}

const versionText = "Can't start: Codex 0.180.0 isn't supported yet; run tec-h update."

func TestUnsupportedVersionText(t *testing.T) {
	if got := (runner.ErrUnsupportedVersion{Provider: "Codex", Version: "0.180.0"}).Error(); got != versionText {
		t.Fatalf("own.ErrUnsupportedVersion text = %q", got)
	}
	f := newFakeServe(t, serveHandlers{"start": func(runner.Query) (any, error) {
		return nil, runner.ErrUnsupportedVersion{Provider: "Codex", Version: "0.180.0"}
	}})
	o := f.backend("")
	_, err := o.Start(context.Background(), "/p", "x", ModelChoice{"codex", defaultModel}, nil)
	if err == nil || err.Error() != versionText {
		t.Fatalf("Start error = %v, want %q", err, versionText)
	}
	if m := o.Machine(); !m.Reachable || m.Note != "" {
		t.Fatalf("a refusal must not mark serve down: %+v", m)
	}
}

// Health: serve that cannot start marks this Mac's own entry down with its reason; a refusal, a slow reply or a
// stopping serve does not.
func TestOwnDownNote(t *testing.T) {
	for _, c := range []struct {
		err  error
		down bool
	}{
		{&runner.ServeError{Msg: "can't start: tec-h can't find your home folder", Fix: "x"}, true},
		{runner.ErrServeNotStarted, true},
		{errors.New("tec-h serve did not start within 3 s"), false}, // the same text untyped is not trusted
		{runner.ErrNotRunning, true},
		{errors.New("tec-h serve: read unix ->run.sock: i/o timeout"), false},
		{errors.New("tec-h serve is stopping"), false},
		{errors.New(versionText), false},
	} {
		var next error = c.err
		o := &ownBackend{call: func(context.Context, runner.Query, any) error { e := next; next = nil; return e }}
		_, err := o.Projects(context.Background())
		if m := o.Machine(); err == nil || m.Reachable == c.down || c.down && m.Note != "down: "+c.err.Error() || !c.down && m.Note != "" {
			t.Errorf("%v: %+v; want down %v", c.err, m, c.down)
		}
		o.Projects(context.Background())
		if m := o.Machine(); !m.Reachable || m.Note != "" {
			t.Errorf("%v: after serve answered: %+v", c.err, m)
		}
	}
}

// fixtureLine is line n (1-based) of an internal/own fixture.
func fixtureLine(t *testing.T, path string, n int) string {
	t.Helper()
	fh, err := os.Open(filepath.Join("../own/testdata", path))
	must(t, err)
	defer fh.Close()
	s := bufio.NewScanner(fh)
	s.Buffer(nil, 1<<20)
	for i := 1; s.Scan(); i++ {
		if i == n {
			return s.Text()
		}
	}
	t.Fatalf("%s has no line %d", path, n)
	return ""
}

func jsonEq(t *testing.T, got, want []byte) bool {
	t.Helper()
	var a, b any
	must(t, json.Unmarshal(got, &a))
	must(t, json.Unmarshal(want, &b))
	return reflect.DeepEqual(a, b)
}

func keys(t *testing.T, b []byte) []string {
	t.Helper()
	var m map[string]json.RawMessage
	must(t, json.Unmarshal(b, &m))
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

func pick(p string) map[string]Answer {
	return map[string]Answer{ApprovalQuestion: {Picks: []string{p}}}
}

func TestOwnApprovalAnswer(t *testing.T) {
	// Claude, live fixture: stdout 140 (Bash) answered Deny is stdin 4's shape; stdout 170 (Write) answered Allow is stdin 5.
	claudeReq := func(line int) runner.Request {
		var m struct{ Request json.RawMessage }
		must(t, json.Unmarshal([]byte(fixtureLine(t, "live/claude-2.1.346/stdout.jsonl", line)), &m))
		return runner.Request{ID: "r", Kind: "approval", PayloadJSON: string(m.Request)}
	}
	claudeResp := func(line int) []byte {
		var m struct {
			Response struct{ Response json.RawMessage }
		}
		must(t, json.Unmarshal([]byte(fixtureLine(t, "live/claude-2.1.346/stdin.jsonl", line)), &m))
		return m.Response.Response
	}
	got, err := ownAnswer("claude", claudeReq(140), pick(Deny))
	if err != nil || !slices.Equal(keys(t, got), keys(t, claudeResp(4))) || !jsonEq(t, got, []byte(`{"behavior":"deny","message":"Denied in tec-h."}`)) {
		t.Fatalf("Claude Deny = %s, %v; want stdin line 4's keys and message Denied in tec-h.", got, err)
	}
	if got, err := ownAnswer("claude", claudeReq(170), pick(Allow)); err != nil || !jsonEq(t, got, claudeResp(5)) {
		t.Fatalf("Claude Allow = %s, %v; want %s", got, err, claudeResp(5))
	}

	// Codex, live stdout 48 offers no decline: Deny is cancel; a request without availableDecisions declines.
	var live struct{ Params json.RawMessage }
	must(t, json.Unmarshal([]byte(fixtureLine(t, "live/codex-0.177.1/stdout.jsonl", 48)), &live))
	cmd := runner.Request{ID: "r", Kind: "approval", PayloadJSON: string(live.Params)}
	if r := ownRequest("codex", "codex", cmd); !strings.HasSuffix(r.Detail, "(Deny ends the turn)") || !strings.HasPrefix(r.Detail, "Command: /bin/zsh") {
		t.Fatalf("Codex detail = %q", r.Detail)
	}
	hand := runner.Request{ID: "r", Kind: "approval", PayloadJSON: `{"threadId":"t","turnId":"u","itemId":"i","command":"ls"}`}
	perm := runner.Request{ID: "r", Kind: "approval", PayloadJSON: `{"threadId":"t","turnId":"u","itemId":"i","cwd":"/p","permissions":{"network":{"enabled":true}}}`}
	for _, c := range []struct {
		name string
		req  runner.Request
		pick string
		want string
	}{
		{"live Deny", cmd, Deny, `{"decision":"cancel"}`},
		{"live Allow", cmd, Allow, `{"decision":"accept"}`},
		{"hand Deny", hand, Deny, `{"decision":"decline"}`},
		{"hand Allow", hand, Allow, `{"decision":"accept"}`},
		// PermissionsRequestApprovalResponse: {permissions, scope} (no response schema is committed; the driver's codexReply takes exactly this)
		{"permissions Allow", perm, Allow, `{"permissions":{"network":{"enabled":true}},"scope":"turn"}`},
		{"permissions Deny", perm, Deny, `{"permissions":{}}`},
	} {
		if got, err := ownAnswer("codex", c.req, pick(c.pick)); err != nil || !jsonEq(t, got, []byte(c.want)) {
			t.Errorf("Codex %s = %s, %v; want %s", c.name, got, err, c.want)
		}
	}

	// ACP: the chosen option's id, picked by its label.
	acpPayload, err := os.ReadFile("../own/testdata/hand/acp/request_permission.json")
	must(t, err)
	acp := runner.Request{ID: "p1", Kind: "approval", PayloadJSON: string(acpPayload)}
	if r := ownRequest("gemini", "gemini", acp); r.Detail != "Write hello.txt: hello.txt" || !reflect.DeepEqual(r.Questions[0].Options, []Option{{Label: "Allow once"}, {Label: "Reject"}}) {
		t.Fatalf("ACP request = %+v", r)
	}
	if got, err := ownAnswer("gemini", acp, pick("Reject")); err != nil || string(got) != `{"optionId":"reject"}` {
		t.Fatalf("ACP Reject = %s, %v", got, err)
	}

	// Refused, nothing sent: an unknown pick, two picks, a pick plus Other text.
	f := newFakeServe(t, serveHandlers{
		"show": func(runner.Query) (any, error) {
			return runner.ShowReply{Chat: runner.ChatInfo{Chat: runner.Chat{ID: "c", Provider: "codex"}}, Requests: []runner.Request{hand}}, nil
		},
		"answer": func(runner.Query) (any, error) { return nil, nil },
	})
	o := f.backend("")
	for _, a := range []Answer{{Picks: []string{"Maybe"}}, {Picks: []string{Allow, Deny}}, {Picks: []string{Allow}, Other: "but"}, {}} {
		if err := o.Answer(context.Background(), "c", "r", map[string]Answer{ApprovalQuestion: a}); err == nil {
			t.Errorf("answer %+v was accepted", a)
		}
	}
	if n := len(f.queries("answer")); n != 0 {
		t.Fatalf("%d answers sent for refused picks", n)
	}
	if err := o.Answer(context.Background(), "c", "r", pick(Allow)); err != nil {
		t.Fatal(err)
	}
	if q := f.queries("answer"); len(q) != 1 || q[0].RequestID != "r" || string(q[0].Answer) != `{"decision":"accept"}` {
		t.Fatalf("answer queries %+v", q)
	}
}

// TestOwnApprovalShape: each method's approval carries Tool, Command, the per-option notes from R3.D's panel row
// and, for a Codex request that offers no decline, DenyEndsTurn (DECISION channels/build.md :271 (b)).
func TestOwnApprovalShape(t *testing.T) {
	var live struct{ Params json.RawMessage }
	must(t, json.Unmarshal([]byte(fixtureLine(t, "live/codex-0.177.1/stdout.jsonl", 48)), &live))
	acp, err := os.ReadFile("../own/testdata/hand/acp/request_permission.json")
	must(t, err)
	once, toldNo := "run it this once", "codex:work is told no and carries on"
	for _, c := range []struct {
		name, provider, payload string
		want                    Approval
		opts                    []Option
	}{
		{"claude Write", "claude", `{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":"/p/a.txt","content":"x"}}`,
			Approval{Tool: "Write", Command: "/p/a.txt"}, []Option{{Allow, once}, {Deny, "claude:work is told no and carries on"}}},
		{"codex command, decline offered", "codex", `{"command":"ls -la","availableDecisions":["accept","decline","cancel"]}`,
			Approval{Tool: "Command", Command: "ls -la"}, []Option{{Allow, once}, {Deny, toldNo}}},
		{"codex command, no availableDecisions", "codex", `{"command":"ls"}`,
			Approval{Tool: "Command", Command: "ls"}, []Option{{Allow, once}, {Deny, toldNo}}},
		{"codex live, cancel only", "codex", string(live.Params),
			Approval{Tool: "Command", Command: "/bin/zsh -lc 'cat /Users/example/.codex/skills/example-skill/SKILL.md'", DenyEndsTurn: true},
			[]Option{{Allow, once}, {Deny, "codex:work stops; the turn ends and the chat waits for you"}}},
		{"codex file change, sub-agent", "codex", `{"grantRoot":"/p","tec_h_subagent":{"title":"helper","chat_id":"s1"}}`,
			Approval{Tool: "file change", Command: "/p", Subagent: "helper"}, []Option{{Allow, once}, {Deny, toldNo}}},
		{"codex permissions", "codex", `{"permissions":{"network":{"enabled":true}}}`,
			Approval{Tool: "permissions", Command: `{"network":{"enabled":true}}`},
			[]Option{{Allow, "codex:work keeps these permissions until this turn ends"}, {Deny, "no permissions are granted; codex:work carries on"}}},
		{"acp", "gemini", string(acp), Approval{Tool: "Write hello.txt", Command: "hello.txt"}, []Option{{Label: "Allow once"}, {Label: "Reject"}}},
		{"cut and cleaned", "claude", fmt.Sprintf(`{"tool_name":"T\u001b%s","input":{"command":"c\u0007%s"},"tec_h_subagent":{"title":"s\t%s"}}`,
			strings.Repeat("t", 100), strings.Repeat("c", 3000), strings.Repeat("s", 100)),
			Approval{Tool: "T " + strings.Repeat("t", 78), Command: "c " + strings.Repeat("c", 1998), Subagent: "s " + strings.Repeat("s", 78)},
			[]Option{{Allow, once}, {Deny, "claude:work is told no and carries on"}}},
	} {
		r := ownRequest(c.provider, providerLabel(c.provider, "work"), runner.Request{ID: "r", Kind: "approval", PayloadJSON: c.payload})
		if r.Approval == nil || *r.Approval != c.want || !reflect.DeepEqual(r.Questions[0].Options, c.opts) {
			t.Errorf("%s: approval %+v options %+v; want %+v %+v", c.name, r.Approval, r.Questions[0].Options, c.want, c.opts)
		}
	}
	// It survives the JSON of a remote round trip.
	r := ownRequest("codex", "codex", runner.Request{ID: "r", Kind: "approval", PayloadJSON: string(live.Params)})
	b, err := json.Marshal(r)
	must(t, err)
	var back Request
	must(t, json.Unmarshal(b, &back))
	if back.Approval == nil || *back.Approval != *r.Approval {
		t.Fatalf("after JSON: %+v", back.Approval)
	}
}

// Questions keep today's shape and answer in each driver's form.
func TestOwnQuestionAnswer(t *testing.T) {
	cq := runner.Request{ID: "r", Kind: "question", PayloadJSON: `{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Which?","header":"Pick","multiSelect":true,"options":[{"label":"a","description":"A"},{"label":"b"}]}]}}`}
	r := ownRequest("claude", "claude", cq)
	if r.Approval != nil || !reflect.DeepEqual(r.Questions, []Question{{ID: "Which?", Header: "Pick", Text: "Which?", Multi: true, Options: []Option{{"a", "A"}, {"b", ""}}}}) {
		t.Fatalf("Claude question = %+v", r)
	}
	got, err := ownAnswer("claude", cq, map[string]Answer{"Which?": {Picks: []string{"a", "b"}, Other: "c"}})
	want := `{"behavior":"allow","updatedInput":{"questions":[{"question":"Which?","header":"Pick","multiSelect":true,"options":[{"label":"a","description":"A"},{"label":"b"}]}],"answers":{"Which?":"a, b, c"}}}`
	if err != nil || !jsonEq(t, got, []byte(want)) {
		t.Fatalf("Claude answer = %s, %v", got, err)
	}
	var codex struct{ Params json.RawMessage }
	must(t, json.Unmarshal([]byte(fixtureLine(t, "hand/codex/answers.jsonl", 6)), &codex))
	xq := runner.Request{ID: "r", Kind: "question", PayloadJSON: string(codex.Params)}
	if got, err := ownAnswer("codex", xq, map[string]Answer{"q1": {Picks: []string{"yes"}}}); err != nil || !jsonEq(t, got, []byte(`{"answers":{"q1":{"answers":["yes"]}}}`)) {
		t.Fatalf("Codex answer = %s, %v", got, err)
	}
	if _, err := ownAnswer("codex", xq, map[string]Answer{"q1": {Picks: []string{"no"}}}); err == nil {
		t.Fatal("a pick that is not an option was accepted")
	}
}

func TestOwnFirstProject(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	real, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	link := filepath.Join(t.TempDir(), "link")
	must(t, os.Symlink(real, link))
	stored := serveHandlers{"list": func(runner.Query) (any, error) {
		return runner.ListReply{Projects: []runner.Project{{ID: "p", Path: real, Title: "x", Chats: 1}}}, nil
	}}
	empty := serveHandlers{"list": func(runner.Query) (any, error) { return runner.ListReply{}, nil }}
	for _, c := range []struct {
		name   string
		h      serveHandlers
		launch string
		want   []string
	}{
		{"empty store, launch folder", empty, real, []string{real}},
		{"launch folder is home", empty, home, nil},
		{"launch folder is /", empty, "/", nil},
		{"through a symlink to a stored project", stored, link, []string{real}},
	} {
		o := newFakeServe(t, c.h).backend(launchFolder(c.launch))
		ps, err := o.Projects(context.Background())
		var got []string
		for _, p := range ps {
			got = append(got, p.Path)
		}
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, %v; want %v", c.name, got, err, c.want)
		}
		if c.name == "empty store, launch folder" && (ps[0].ThreadCount != 0 || ps[0].Title != filepath.Base(real)) {
			t.Errorf("launch project = %+v", ps[0])
		}
	}
}

// noT3 runs setup without any t3: PATH holds only the fake ssh and the system tools.
func noT3(t *testing.T) env {
	e := setup(t)
	td, _ := filepath.Abs("../../testdata")
	t.Setenv("PATH", filepath.Join(td, "fake-ssh")+":/usr/bin:/bin")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(e.home, ".config"))
	return e
}

// writeMachines writes machines.json under XDG_CONFIG_HOME.
func writeMachines(t *testing.T, body string) {
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "tec-h")
	must(t, os.MkdirAll(dir, 0o700))
	must(t, os.WriteFile(filepath.Join(dir, "machines.json"), []byte(body), 0o600))
}

// resetNoOwn forgets which remotes answered without own, for this test and after it.
func resetNoOwn(t *testing.T) {
	noOwn.Lock()
	noOwn.hosts = nil
	noOwn.Unlock()
	t.Cleanup(func() { noOwn.Lock(); noOwn.hosts = nil; noOwn.Unlock() })
}

// Entry order with no t3 (plan 1F.3): this Mac's own entry first, then each machines.json remote's own entry, no T3 twin.
func TestMachinesNoT3Order(t *testing.T) {
	noT3(t)
	resetNoOwn(t)
	writeMachines(t, `["devbox","box2"]`)
	var got []string
	for _, b := range Machines(context.Background()) {
		got = append(got, b.Machine().Label)
	}
	if want := []string{LocalOwnLabel, "devbox" + OwnSuffix, "box2" + OwnSuffix}; !slices.Equal(got, want) {
		t.Fatalf("labels %q, want %q", got, want)
	}
}

// A machines.json read error stays on this Mac's own entry after serve answers.
func TestOwnMachinesNoteStays(t *testing.T) {
	noT3(t)
	writeMachines(t, `not json`)
	f := newFakeServe(t, ownStore())
	t.Setenv("TEC_H_TEST_SOCKET", f.sock)
	o := Machines(context.Background())[0]
	if _, err := o.Projects(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m := o.Machine(); !m.Reachable || !strings.HasPrefix(m.Note, "other machines unavailable: ") {
		t.Fatalf("after a good serve call: %+v", m)
	}
}

func TestOwnLocalReaders(t *testing.T) {
	noT3(t)
	ms := Machines(context.Background())
	if len(ms) != 1 || ms[0].Machine().Label != LocalOwnLabel {
		t.Fatalf("no t3: %+v, want only this Mac's own entry", ms)
	}
	b := ms[0]
	_, git := b.(GitReader)
	_, gr := b.(GuardReader)
	_, gs := b.(GuardStopper)
	_, ap := b.(AppsReader)
	_, rs := b.(RunStopper)
	_, st := b.(StatsReader)
	_, mk := b.(MarkerReader)
	if !git || !gr || !gs || !ap || !rs || st || mk {
		t.Fatalf("own entry: git %v guard %v stop %v apps %v runstop %v; stats %v markers %v", git, gr, gs, ap, rs, st, mk)
	}
	if runner.MaxAgentDepth != AgentMaxDepth {
		t.Fatalf("own.MaxAgentDepth %d != data.AgentMaxDepth %d", runner.MaxAgentDepth, AgentMaxDepth)
	}
}

// TestGuardOneSample: the T3 and own entries of this Mac polled at once sample once; 1.5 s later they sample again.
func TestGuardOneSample(t *testing.T) {
	setup(t)
	ms := Machines(context.Background())
	if len(ms) < 2 || ms[1].Machine().Label != LocalOwnLabel {
		t.Fatalf("machines %v", ms)
	}
	o := ms[1].(*ownBackend)
	clock := fxT0
	var mu sync.Mutex
	samples := 0
	rows := fxBase(501)
	resetGuardEnv(t, fxArgs(&rows, map[int]int{}))
	o.l.guard = &guardSampler{uid: 501, goos: "darwin", now: func() time.Time { mu.Lock(); defer mu.Unlock(); return clock },
		runPSEnv:     fxPSEnv(rows, &[][]int{}),
		runFootprint: func(context.Context, int) (string, error) { return "", errors.New("skip") },
		runCwd:       func(context.Context, int) string { return "" },
		readMac: func(context.Context) ([]Proc, map[int]Proc, error) {
			mu.Lock()
			samples++
			mu.Unlock()
			time.Sleep(20 * time.Millisecond) // the other entry's call arrives while this sample is in flight
			all := map[int]Proc{}
			var procs []Proc
			for _, f := range rows {
				all[f.pid] = f.proc()
				procs = append(procs, f.proc())
			}
			return procs, all, nil
		}}
	var a, b []ChatLoad
	var wg sync.WaitGroup
	wg.Go(func() { a, _ = ms[0].(GuardReader).Guard(context.Background(), 16<<30) })
	wg.Go(func() { b, _ = ms[1].(GuardReader).Guard(context.Background(), 16<<30) })
	wg.Wait()
	if samples != 1 || len(a) == 0 || !reflect.DeepEqual(a, b) {
		t.Fatalf("samples %d, a %+v, b %+v; want one sample shared", samples, a, b)
	}
	ms[1].(GuardReader).Guard(context.Background(), 8<<30)
	if samples != 2 {
		t.Fatalf("a different limit must sample again: %d", samples)
	}
	mu.Lock()
	clock = clock.Add(guardReuse)
	mu.Unlock()
	ms[0].(GuardReader).Guard(context.Background(), 8<<30)
	if samples != 3 {
		t.Fatalf("a call %v later must sample again: %d samples", guardReuse, samples)
	}
	// A cancelled caller's sample is not shared: the next call samples again.
	mu.Lock()
	clock = clock.Add(guardReuse)
	mu.Unlock()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	ms[0].(GuardReader).Guard(cancelled, 8<<30)
	ms[1].(GuardReader).Guard(context.Background(), 8<<30)
	if samples != 5 {
		t.Fatalf("after a cancelled sample: %d samples, want 5", samples)
	}
}

// TestRemoteTwinNoGuard: one host in machines.json and in T3 gives two entries; only the own one reads Guard.
func TestRemoteTwinNoGuard(t *testing.T) {
	e := setup(t)
	resetNoOwn(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(e.home, ".config"))
	writeMachines(t, `["devbox"]`)
	var guards []GuardReader
	labels := map[string]bool{}
	for _, b := range Machines(context.Background()) {
		m := b.Machine()
		labels[m.Label] = true
		if g, ok := b.(GuardReader); ok && m.Host == "devbox" {
			guards = append(guards, g)
			if m.Backend != BackendOwn {
				t.Fatalf("the Guard entry for devbox is %+v, want the own one", m)
			}
		}
		if _, ok := b.(AppsReader); ok && m.Host == "devbox" && m.Backend != BackendOwn {
			t.Fatalf("the T3 twin serves Apps: %+v", m)
		}
	}
	if !labels["devbox"] || !labels["devbox"+OwnSuffix] || len(guards) != 1 {
		t.Fatalf("labels %v, %d Guard entries for devbox", labels, len(guards))
	}
	guards[0].Guard(context.Background(), 16<<30)
	if n := strings.Count(readFile(t, e.sshLog), "devbox\n"); n != 1 {
		t.Fatalf("%d ssh guard calls to devbox in one tick, want 1", n)
	}
}

// ownStateDB writes a runner store fixture with one chat title and points ownRoot at it.
func ownStateDB(t *testing.T) {
	root := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(root, "state.sqlite"))
	must(t, err)
	_, err = db.Exec(`create table chats (id text primary key, title text not null)`)
	must(t, err)
	_, err = db.Exec(`insert into chats values ('c1', 'Own chat')`)
	must(t, err)
	db.Close()
	old := ownRoot
	ownRoot = func() string { return root }
	t.Cleanup(func() { ownRoot = old })
}

// TestGuardOwnChat: a process carrying TEC_H_CHAT_ID belongs to that own chat and gets its store title; a Guard tick
// never reaches serve (no query on the test socket) (TestGuardOwnTitleNoDaemon).
func TestGuardOwnChat(t *testing.T) {
	ownStateDB(t)
	f := newFakeServe(t, serveHandlers{})
	t.Setenv("TEC_H_TEST_SOCKET", f.sock)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, viaPS := range []bool{true, false} {
		rows := fxBase(501)
		rows[1].env = "TEC_H_CHAT_ID=c1"                           // pid 200
		rows[2].env = "T3CODE_THREAD_ID=thread-B TEC_H_CHAT_ID=c1" // both: the own id wins
		resetGuardEnv(t, fxArgs(&rows, map[int]int{}))
		got := fxGuard(t, &guardSampler{uid: 501}, &rows, viaPS, &[][]int{})
		if c := got["c1"]; !c.Own || c.Title != "Own chat" || c.AgentPID == 0 {
			t.Fatalf("viaPS %v: c1 = %+v (all %v)", viaPS, c, got)
		}
		if _, ok := got["thread-B"]; ok {
			t.Fatalf("viaPS %v: thread-B listed although its process carries an own chat id", viaPS)
		}
	}
	f.mu.Lock()
	n := len(f.got)
	f.mu.Unlock()
	if n != 0 {
		t.Fatalf("Guard sent %d queries to serve", n)
	}
	// The first T3 id of a ps -E line still wins over a later one, as before; an own id wins over both.
	if ids, _ := parsePSEnv("7 claude x T3CODE_THREAD_ID=a T3CODE_THREAD_ID=b\n8 claude y T3CODE_THREAD_ID=a TEC_H_CHAT_ID=c1\n",
		map[int]string{7: "claude x", 8: "claude y"}); ids[7] != "a" || ids[8] != ownChatPrefix+"c1" {
		t.Fatalf("parsePSEnv = %v", ids)
	}
	// threadIDOf marks the own id (the stop re-check strips the mark).
	if id := threadIDOf([]string{"T3CODE_THREAD_ID=t", "TEC_H_CHAT_ID=c1"}); id != ownChatPrefix+"c1" {
		t.Fatalf("threadIDOf = %q", id)
	}

	// Linux: /proc/<pid>/environ with both variables: the own id wins.
	proc := t.TempDir()
	must(t, os.CopyFS(proc, os.DirFS("testdata/guard/linux/proc")))
	must(t, os.WriteFile(filepath.Join(proc, "200", "environ"), []byte("HOME=/home/user\x00T3CODE_THREAD_ID=thread-linux-1\x00TEC_H_CHAT_ID=c1\x00"), 0o644))
	l := guardDB(t, nil)
	l.guard = &guardSampler{goos: "linux", uid: 1000, cgroupRoot: "testdata/guard/linux/cgroup", procRoot: proc, now: func() time.Time { return fxT0 }}
	loads, err := l.Guard(context.Background(), 16<<30)
	if err != nil || len(loads) != 1 || loads[0].ThreadID != "c1" || !loads[0].Own || loads[0].Title != "Own chat" {
		t.Fatalf("linux loads = %+v, %v", loads, err)
	}
}
