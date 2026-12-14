package data

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const liveSchema = `
create table orchestration_v2_projection_turn_items (turn_item_id text primary key, thread_id text not null, run_id text, node_id text, provider_thread_id text, provider_turn_id text, parent_item_id text, ordinal integer not null, type text not null, status text not null, updated_at text not null, payload_json text not null, inline_work_output integer not null default 0);
create table orchestration_v2_projection_provider_turns (provider_turn_id text primary key, thread_id text not null, provider_thread_id text not null, node_id text not null, run_attempt_id text, ordinal integer not null, status text not null, started_at text, completed_at text, payload_json text not null);
CREATE INDEX orchestration_v2_projection_turn_items_thread_type_idx ON orchestration_v2_projection_turn_items(thread_id, type, status);
CREATE INDEX orchestration_v2_projection_turn_items_thread_ordinal_idx ON orchestration_v2_projection_turn_items(thread_id, ordinal, turn_item_id);
CREATE INDEX orchestration_v2_projection_turn_items_run_ordinal_idx ON orchestration_v2_projection_turn_items(run_id, ordinal);
CREATE UNIQUE INDEX orchestration_v2_projection_runs_thread_ordinal_idx ON orchestration_v2_projection_runs(thread_id, ordinal);`

// queryPlan is sqlite's plan for q, its detail lines joined.
func queryPlan(t *testing.T, w *world, q string) string {
	t.Helper()
	rows, err := w.db.Query("explain query plan "+q, "c")
	must(t, err)
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		must(t, rows.Scan(&id, &parent, &notused, &detail))
		lines = append(lines, detail)
	}
	return strings.Join(lines, "\n")
}

// The two Live reads that scanned a whole chat's turn items (4 ms each on a long chat) now seek T3's indexes.
func TestLiveQueriesUseIndexes(t *testing.T) {
	w := newWorld(t)
	if p := queryPlan(t, w, liveToolQuery); !strings.Contains(p, "turn_items_thread_type_idx (thread_id=? AND type=? AND status=?)") {
		t.Errorf("tool query plan:\n%s", p)
	}
	if p := queryPlan(t, w, liveLastQuery); !strings.Contains(p, "turn_items_run_ordinal_idx (run_id=?)") {
		t.Errorf("last-activity query plan:\n%s", p)
	}
}

// item adds a turn item; payload is marshalled as T3 writes it.
func (w *world) item(thread, typ, status string, min int, payload map[string]any) {
	w.n++
	p, _ := json.Marshal(payload)
	w.exec(`insert into orchestration_v2_projection_turn_items (turn_item_id, thread_id, ordinal, type, status, updated_at, payload_json) values (?,?,?,?,?,?,?)`,
		"item"+string(rune('a'+w.n)), thread, w.n, typ, status, at(min), string(p))
}

func (w *world) runtimeRequest(id, thread, kind, status string, min int) {
	w.exec(`insert into orchestration_v2_projection_runtime_requests values (?,?,'n',null,?,?,?,null,'{}')`, id, thread, kind, status, at(min))
}

func question(id, header string, multi bool, labels ...string) map[string]any {
	var opts []map[string]any
	for _, l := range labels {
		opts = append(opts, map[string]any{"label": l, "description": "about " + l})
	}
	return map[string]any{"id": id, "header": header, "question": id + "?", "multiSelect": multi, "options": opts}
}

func requests(t *testing.T, thread string) []Request {
	t.Helper()
	rs, err := machine(t, LocalLabel).(RequestReader).Requests(context.Background(), thread)
	must(t, err)
	return rs
}

func TestRequestsQuestionShape(t *testing.T) {
	w := newWorld(t)
	w.runtimeRequest("rq-old", "t1", "user_input", "resolved", 1)
	w.item("t1", "user_input_request", "completed", 1, map[string]any{"requestId": "rq-old", "questions": []any{question("Old", "Old", false, "a")}})
	w.runtimeRequest("rq1", "t1", "user_input", "pending", 2)
	w.item("t1", "user_input_request", "waiting", 2, map[string]any{"requestId": "rq1", "questions": []any{
		question("Which DB?", "DB", false, "Postgres", "SQLite"),
		question("Which parts?", "Parts", true, "API", "UI", "Docs"),
		question("Ship \x1b[31mnow?", "Ship", false, "Yes", "No"),
	}})
	w.runtimeRequest("rq-other", "t2", "user_input", "pending", 3)

	rs := requests(t, "t1")
	if len(rs) != 1 {
		t.Fatalf("want only the pending request, got %+v", rs)
	}
	r := rs[0]
	if r.ID != "rq1" || r.ThreadID != "t1" || r.Kind != "question" || !r.CreatedAt.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("request: %+v", r)
	}
	want := []Question{
		{ID: "Which DB?", Header: "DB", Text: "Which DB??", Options: []Option{{"Postgres", "about Postgres"}, {"SQLite", "about SQLite"}}},
		{ID: "Which parts?", Header: "Parts", Text: "Which parts??", Multi: true, Options: []Option{{"API", "about API"}, {"UI", "about UI"}, {"Docs", "about Docs"}}},
		{ID: "Ship \x1b[31mnow?", Header: "Ship", Text: "Ship  [31mnow??", Options: []Option{{"Yes", "about Yes"}, {"No", "about No"}}},
	}
	if !reflect.DeepEqual(r.Questions, want) {
		t.Fatalf("questions:\n%+v\nwant\n%+v", r.Questions, want)
	}
}

func TestRequestsSecretAndLink(t *testing.T) {
	w := newWorld(t)
	w.item("t1", "secret_request", "waiting", 1, map[string]any{"label": "API key", "reason": "to deploy"})
	w.item("t1", "link_request", "waiting", 2, map[string]any{"title": "Link an environment", "reason": "pick devbox"})
	w.item("t1", "secret_request", "completed", 3, map[string]any{"label": "done", "reason": "x"})
	w.runtimeRequest("rq-perm", "t1", "permission", "pending", 4)

	rs := requests(t, "t1")
	if len(rs) != 3 {
		t.Fatalf("want secret, link and approval, got %+v", rs)
	}
	if rs[0].Kind != "secret" || rs[0].Detail != "API key\nto deploy" || rs[0].ID == "" {
		t.Fatalf("secret: %+v", rs[0])
	}
	if rs[1].Kind != "link" || rs[1].Detail != "Link an environment\npick devbox" {
		t.Fatalf("link: %+v", rs[1])
	}
	if rs[2].Kind != "approval" || rs[2].ID != "rq-perm" {
		t.Fatalf("approval: %+v", rs[2])
	}
}

// T3 0.1.11's `thread list` has no pendingRequestCount and says "running" for a chat whose question waits (QA r1 R1).
func TestThreadsCountPendingRequestsFromDB(t *testing.T) {
	w := newWorld(t)
	w.runtimeRequest("rq1", "t-run", "user_input", "pending", 1)
	w.runtimeRequest("rq-done", "t-wait", "user_input", "resolved", 1)
	for _, label := range []string{LocalLabel, "devbox"} {
		ts, err := machine(t, label).Threads(context.Background(), "/work/a")
		must(t, err)
		if r := ts[0]; r.ID != "t-run" || r.Status != "running" || r.PendingRequests != 1 || !IsWaiting(r) {
			t.Fatalf("%s: a running chat with a pending request is waiting: %+v", label, r)
		}
		if w := ts[1]; w.PendingRequests != 0 || !IsWaiting(w) {
			t.Fatalf("%s: a resolved request is not counted: %+v", label, w)
		}
	}
}

// T3 0.1.11's `thread show` says idle for every subagent thread; the subagents table has its run state (QA r1 #3).
func TestShowSubagentStatusFromDB(t *testing.T) {
	w := newWorld(t)
	t.Setenv("FAKE_T3_SHOW", "thread-show-subagent.json")
	w.sub("thread:subagent:a1", "completed", 1, "")
	w.sub("thread:subagent:a1", "running", 2, "")
	for _, label := range []string{LocalLabel, "devbox"} {
		st, err := machine(t, label).Show(context.Background(), "thread:subagent:a1")
		must(t, err)
		if st.Thread.Status != "running" {
			t.Fatalf("%s: newest subagent status wins over show's idle: %+v", label, st.Thread)
		}
		st, err = machine(t, label).Show(context.Background(), "thread:subagent:other")
		must(t, err)
		if st.Thread.Status != "idle" {
			t.Fatalf("%s: no subagent row keeps show's status: %+v", label, st.Thread)
		}
	}
}

// With T3's database unreadable, a no-run thread keeps show's status.
func TestShowSubagentNoDBKeepsT3Status(t *testing.T) {
	e := setup(t)
	t.Setenv("FAKE_T3_SHOW", "thread-show-subagent.json")
	must(t, os.Remove(filepath.Join(e.home, ".t3", "userdata", "statev2.sqlite")))
	for _, label := range []string{LocalLabel, "devbox"} {
		st, err := machine(t, label).Show(context.Background(), "thread:subagent:a1")
		must(t, err)
		if st.Thread.Status != "idle" {
			t.Fatalf("%s: no database keeps show's status: %+v", label, st.Thread)
		}
		if len(st.Messages) == 0 || st.Messages[0].Text == "" || st.Messages[0].By != "" {
			t.Fatalf("%s: no database shows show's own messages, without senders: %+v", label, st.Messages)
		}
	}
}

// A delegated-task thread is a full T3 chat with its own runs: show's status stands over its subagents row.
func TestShowDelegatedKeepsT3Status(t *testing.T) {
	w := newWorld(t)
	t.Setenv("FAKE_T3_SHOW", "thread-show-delegated.json")
	w.sub("thread:delegated-task:d1", "completed", 1, "")
	for _, label := range []string{LocalLabel, "devbox"} {
		st, err := machine(t, label).Show(context.Background(), "thread:delegated-task:d1")
		must(t, err)
		if st.Thread.Status != "running" {
			t.Fatalf("%s: a thread T3 shows running keeps it: %+v", label, st.Thread)
		}
	}

	// Finished run: latestRunId set, activeRunId empty; T3 says completed while the table says running.
	show := strings.NewReplacer(`"status":"running"`, `"status":"completed"`,
		`"activeRunId":"run:thread:delegated-task:d1:ordinal:2"`, `"activeRunId":null`).Replace(readFile(t, os.Getenv("FAKE_T3_DIR")+"/thread-show-delegated.json"))
	p := filepath.Join(t.TempDir(), "thread-show-done.json")
	must(t, os.WriteFile(p, []byte(show), 0o644))
	rel, err := filepath.Rel(os.Getenv("FAKE_T3_DIR"), p) // the fake reads $FAKE_T3_DIR/$FAKE_T3_SHOW
	must(t, err)
	t.Setenv("FAKE_T3_SHOW", rel)
	w.sub("thread:delegated-task:d1", "running", 2, "")
	for _, label := range []string{LocalLabel, "devbox"} {
		st, err := machine(t, label).Show(context.Background(), "thread:delegated-task:d1")
		must(t, err)
		if st.Thread.Status != "completed" || st.Thread.LatestRunID == "" || st.Thread.ActiveRunID != "" {
			t.Fatalf("%s: a thread with only latestRunId keeps T3's completed: %+v", label, st.Thread)
		}
	}
}

// When t3's list carries a count above the DB's (a lagging or unreadable DB), the list's count stands.
func TestThreadsListCountAboveDB(t *testing.T) {
	newWorld(t)
	t.Setenv("FAKE_T3_LIST", "thread-list-pending.json")
	for _, label := range []string{LocalLabel, "devbox"} {
		ts, err := machine(t, label).Threads(context.Background(), "/work/a")
		must(t, err)
		if len(ts) != 1 || ts[0].PendingRequests != 2 {
			t.Fatalf("%s: list count 2, no DB row: %+v", label, ts)
		}
	}
}

func TestAnswerValidates(t *testing.T) {
	w := newWorld(t)
	w.runtimeRequest("rq1", "t1", "user_input", "pending", 1)
	w.item("t1", "user_input_request", "waiting", 1, map[string]any{"requestId": "rq1", "questions": []any{
		question("q1", "One", false, "A", "B"),
		question("q2", "Many", true, "X", "Y"),
	}})
	w.runtimeRequest("rq-perm", "t1", "permission", "pending", 2)
	rr := machine(t, LocalLabel).(RequestReader)
	ctx := context.Background()
	for name, c := range map[string]struct {
		req string
		ans map[string]Answer
	}{
		"unknown label":         {"rq1", map[string]Answer{"q1": {Picks: []string{"C"}}}},
		"two picks on single":   {"rq1", map[string]Answer{"q1": {Picks: []string{"A", "B"}}}},
		"unknown question":      {"rq1", map[string]Answer{"q9": {Picks: []string{"A"}}}},
		"other over 4 KiB":      {"rq1", map[string]Answer{"q1": {Other: strings.Repeat("x", 4097)}}},
		"request not waiting":   {"rq-gone", map[string]Answer{"q1": {Picks: []string{"A"}}}},
		"approval is read-only": {"rq-perm", map[string]Answer{}},
		"empty map":             {"rq1", map[string]Answer{}},
		"missing question":      {"rq1", map[string]Answer{"q1": {Picks: []string{"A"}}}},
		"empty answer":          {"rq1", map[string]Answer{"q1": {Picks: []string{"A"}}, "q2": {}}},
	} {
		err := rr.Answer(ctx, "t1", c.req, c.ans)
		if err == nil || (errors.Is(err, ErrNoAnswer) && name != "approval is read-only") {
			t.Errorf("%s: want a validation error, got %v", name, err)
		}
	}
	xdg(t)
	fakeT3Server(t)
	y := Answer{Picks: []string{"Y"}}
	for name, ans := range map[string]map[string]Answer{
		"other not an option": {"q1": {Other: "not an option"}, "q2": y},
		"two picks on multi":  {"q1": {Picks: []string{"B"}}, "q2": {Picks: []string{"X", "Y"}}},
		"other at 4 KiB":      {"q1": {Other: strings.Repeat("x", 4096)}, "q2": y},
	} {
		if err := rr.Answer(ctx, "t1", "rq1", ans); !errors.Is(err, ErrSignIn) {
			t.Errorf("%s: valid, so the next step is sign-in; got %v", name, err)
		}
	}
}

func TestLiveFields(t *testing.T) {
	w := newWorld(t)
	w.item("t1", "dynamic_tool", "completed", 1, map[string]any{"toolName": "Read"})
	w.item("t1", "dynamic_tool", "running", 2, map[string]any{"toolName": "AskUserQuestion"})
	w.exec(`insert into orchestration_v2_projection_runs values ('r1','t1',1,'claudeAgent',null,'running',?,null,?,null)`,
		at(0), `{"startedAt":"`+at(1)+`"}`)
	w.exec(`insert into orchestration_v2_projection_provider_turns values ('pt1','t1','pth','n',null,1,'completed',?,null,?)`,
		at(0), `{"tokenUsage":{"usedTokens":100,"maxTokens":1000}}`)
	w.exec(`insert into orchestration_v2_projection_provider_turns values ('pt2','t1','pth','n',null,2,'running',?,null,?)`,
		at(1), `{"tokenUsage":{"usedTokens":250000,"maxTokens":1000000}}`)
	rr := machine(t, LocalLabel).(RequestReader)
	lv, err := rr.Live(context.Background(), "t1")
	must(t, err)
	want := Live{Tool: "AskUserQuestion", LastAct: t0.Add(2 * time.Minute), RunStart: t0.Add(time.Minute), CtxUsed: 250000, CtxMax: 1000000}
	if !reflect.DeepEqual(lv, want) {
		t.Fatalf("live:\n%+v\nwant\n%+v", lv, want)
	}

	w.item("t2", "command_execution", "running", 3, map[string]any{"input": "ls -la"})
	if lv, err := rr.Live(context.Background(), "t2"); err != nil || lv.Tool != "Bash: ls -la" || !lv.RunStart.IsZero() || lv.CtxMax != 0 {
		t.Fatalf("bash: %+v %v", lv, err)
	}
	w.item("t3", "command_execution", "running", 3, map[string]any{"input": strings.Repeat("é", 200) + "\x1b"})
	if lv, _ := rr.Live(context.Background(), "t3"); len([]rune(lv.Tool)) != 60 || !strings.HasPrefix(lv.Tool, "Bash: éé") {
		t.Fatalf("long command not cut to 60 runes: %q", lv.Tool)
	}
	if lv, err := rr.Live(context.Background(), "idle"); err != nil || !reflect.DeepEqual(lv, Live{}) {
		t.Fatalf("idle: %+v %v", lv, err)
	}
}

func TestRequestsAndLiveOverSSHMatchLocal(t *testing.T) {
	w := newWorld(t)
	w.runtimeRequest("rq1", "t1", "user_input", "pending", 1)
	w.item("t1", "user_input_request", "waiting", 1, map[string]any{"requestId": "rq1", "questions": []any{question("q1", "One", false, "A", "B")}})
	w.item("t1", "command_execution", "running", 2, map[string]any{"input": "make"})
	ctx := context.Background()
	local, devbox := machine(t, LocalLabel).(RequestReader), machine(t, "devbox").(RequestReader)
	wantRS, err := local.Requests(ctx, "t1")
	must(t, err)
	gotRS, err := devbox.Requests(ctx, "t1")
	must(t, err)
	if !reflect.DeepEqual(gotRS, wantRS) || len(gotRS) != 1 {
		t.Fatalf("requests over ssh:\n%+v\nlocal:\n%+v", gotRS, wantRS)
	}
	wantLV, _ := local.Live(ctx, "t1")
	if gotLV, err := devbox.Live(ctx, "t1"); err != nil || !reflect.DeepEqual(gotLV, wantLV) || gotLV.Tool != "Bash: make" {
		t.Fatalf("live over ssh: %+v %v, local %+v", gotLV, err, wantLV)
	}
	devboxConfig(t)
	fakeT3Server(t)
	if err := devbox.Answer(ctx, "t1", "rq1", map[string]Answer{"q1": {Picks: []string{"A"}}}); !errors.Is(err, ErrSignIn) {
		t.Fatalf("a valid answer over ssh asks devbox to sign in: %v", err)
	}
	if err := devbox.Answer(ctx, "t1", "rq1", map[string]Answer{"q1": {Picks: []string{"Z"}}}); err == nil || errors.Is(err, ErrNoAnswer) {
		t.Fatalf("bad answer over ssh: %v", err)
	}
}

func TestLiveOddTokenCounts(t *testing.T) {
	w := newWorld(t)
	w.exec(`insert into orchestration_v2_projection_provider_turns values ('pt1','t1','pth','n',null,1,'running',?,null,?)`,
		at(1), `{"tokenUsage":{"usedTokens":1.5e6,"maxTokens":2e6}}`)
	w.exec(`insert into orchestration_v2_projection_provider_turns values ('pt2','t2','pth2','n',null,1,'running',?,null,?)`,
		at(1), `{"tokenUsage":{"usedTokens":"many","maxTokens":1000}}`)
	rr := machine(t, LocalLabel).(RequestReader)
	if lv, err := rr.Live(context.Background(), "t1"); err != nil || lv.CtxUsed != 1500000 || lv.CtxMax != 2000000 {
		t.Fatalf("real-valued counts: %+v %v", lv, err)
	}
	if lv, err := rr.Live(context.Background(), "t2"); err != nil || lv.CtxUsed != 0 || lv.CtxMax != 1000 {
		t.Fatalf("string count: %+v %v", lv, err)
	}
}

func TestAgentsLiveErrorKeepsTree(t *testing.T) {
	w := newWorld(t)
	w.thread("root", "", "", "root", "m")
	w.agent("c1", "root", "running", "brief", 0, 1)
	w.exec(`drop table orchestration_v2_projection_provider_turns`)
	if got := byID(agents(t, "root")); got["c1"].Status != "running" || got["c1"].Live != (Live{}) {
		t.Fatalf("agent: %+v", got["c1"])
	}
}

func TestRequestsManyOneSSHCall(t *testing.T) {
	w := newWorld(t)
	for i, id := range []string{"t1", "t2", "t3"} {
		w.runtimeRequest("rq"+id, id, "user_input", "pending", i)
		w.item(id, "user_input_request", "waiting", i, map[string]any{"requestId": "rq" + id, "questions": []any{question("q"+id, "H", false, "A")}})
	}
	ctx := context.Background()
	local := machine(t, LocalLabel).(RequestReader)
	want := map[string][]Request{"idle": {}}
	for _, id := range []string{"t1", "t2", "t3"} {
		rs, err := local.Requests(ctx, id)
		must(t, err)
		want[id] = rs
	}
	ids := []string{"t1", "t2", "t3", "idle"}
	many := local.(RequestBatchReader)
	if got, err := many.RequestsMany(ctx, ids); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("local:\n%+v %v\nwant\n%+v", got, err, want)
	}
	sshLog := os.Getenv("FAKE_SSH_LOG")
	os.Remove(sshLog)
	got, err := machine(t, "devbox").(RequestBatchReader).RequestsMany(ctx, ids)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("over ssh:\n%+v %v\nwant\n%+v", got, err, want)
	}
	if n := strings.Count(readFile(t, sshLog), "\n"); n != 1 {
		t.Fatalf("want one ssh call for 3 waiting chats, got %d", n)
	}
	if _, err := many.RequestsMany(ctx, make([]string, maxRequestThreads+1)); err == nil {
		t.Fatal("over-long id list accepted")
	}
}

func TestAgentsCarryLive(t *testing.T) {
	w := newWorld(t)
	w.thread("root", "", "", "root", "m")
	w.agent("c1", "root", "running", "brief", 0, 1)
	w.agent("c2", "root", "completed", "brief", 0, 1)
	w.item("c1", "command_execution", "running", 2, map[string]any{"input": "go test ./..."})
	w.item("c2", "command_execution", "running", 2, map[string]any{"input": "stale"})
	got := byID(agents(t, "root"))
	if got["c1"].Live.Tool != "Bash: go test ./..." || !got["c1"].Live.LastAct.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("running agent: %+v", got["c1"].Live)
	}
	if got["c2"].Live != (Live{}) {
		t.Fatalf("finished agent has live fields: %+v", got["c2"].Live)
	}
}
