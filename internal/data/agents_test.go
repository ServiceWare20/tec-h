package data

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

const agentSchema = `
create table orchestration_v2_projection_threads (thread_id text primary key, project_id text not null, title text not null, default_provider text not null, runtime_mode text not null, interaction_mode text not null, active_provider_thread_id text, created_at text not null, updated_at text not null, archived_at text, deleted_at text, payload_json text not null, provider_instance_id text);
create table orchestration_v2_projection_subagents (subagent_id text primary key, thread_id text not null, run_id text, parent_node_id text not null, provider text not null, provider_thread_id text, child_thread_id text, origin text not null, status text not null, started_at text, completed_at text, updated_at text not null, payload_json text not null, driver text, provider_instance_id text, completion_delivery_state text);
create table orchestration_v2_projection_runs (run_id text primary key, thread_id text not null, ordinal integer not null, provider text not null, provider_thread_id text, status text not null, requested_at text not null, completed_at text, payload_json text not null, provider_instance_id text);
create table orchestration_v2_projection_runtime_requests (runtime_request_id text primary key, thread_id text not null, node_id text not null, provider_turn_id text, kind text not null, status text not null, created_at text not null, resolved_at text, payload_json text not null);
create table orchestration_v2_projection_provider_threads (provider_thread_id text primary key, thread_id text, owner_node_id text, provider text not null, provider_session_id text, status text not null, first_run_ordinal integer, last_run_ordinal integer, updated_at text not null, payload_json text not null, driver text, provider_instance_id text);
create table orchestration_v2_projection_messages (message_id text primary key, thread_id text not null, run_id text, node_id text, role text not null, streaming integer not null, created_at text not null, updated_at text not null, payload_json text not null, search_text text);`

var t0 = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

// at is t0 plus m minutes, as T3 writes timestamps.
func at(m int) string {
	return t0.Add(time.Duration(m) * time.Minute).Format("2006-01-02T15:04:05.000Z")
}

// world is the fake T3 database, with the real agent tables, inside setup's HOME.
type world struct {
	t  *testing.T
	db *sql.DB
	n  int
	e  env
}

func newWorld(t *testing.T) *world {
	t.Helper()
	e := setup(t)
	db, err := sql.Open("sqlite", filepath.Join(e.home, ".t3", "userdata", "statev2.sqlite"))
	must(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(agentSchema + liveSchema)
	must(t, err)
	return &world{t: t, db: db, e: e}
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	_, err := w.db.Exec(q, args...)
	must(w.t, err)
}

func (w *world) thread(id, parent, rel, title, model string) {
	lineage := map[string]any{"rootThreadId": id} // as T3 writes it: every thread names the top of its tree
	if parent != "" {
		var root string
		w.db.QueryRow(`select json_extract(payload_json,'$.lineage.rootThreadId') from orchestration_v2_projection_threads where thread_id = ?`, parent).Scan(&root)
		if root == "" {
			root = parent
		}
		lineage = map[string]any{"parentThreadId": parent, "relationshipToParent": rel, "rootThreadId": root}
	}
	p, _ := json.Marshal(map[string]any{"title": title, "lineage": lineage,
		"modelSelection": map[string]any{"instanceId": "claudeAgent", "model": model}})
	w.exec(`insert into orchestration_v2_projection_threads values (?,?,?,?,?,?,null,?,?,null,null,?,?)`,
		id, "p", title, "claudeAgent", "full-access", "default", at(0), at(0), string(p), "claudeAgent")
}

func (w *world) msg(thread, role string, min int, text string) {
	w.n++
	p, _ := json.Marshal(map[string]any{"role": role, "text": text})
	w.exec(`insert into orchestration_v2_projection_messages values (?,?,null,null,?,0,?,?,?,null)`,
		fmt.Sprint("m", w.n), thread, role, at(min), at(min), string(p))
}

func (w *world) sub(child, status string, updatedMin int, progress string) {
	w.n++
	p, _ := json.Marshal(map[string]any{"progress": progress, "status": status})
	w.exec(`insert into orchestration_v2_projection_subagents values (?,?,null,'n','claudeAgent',null,?,'provider_native',?,?,null,?,?,null,null,null)`,
		fmt.Sprint("s", w.n), "root", child, status, at(0), at(updatedMin), string(p))
}

func (w *world) run(thread, status string, min int) {
	w.n++
	w.exec(`insert into orchestration_v2_projection_runs values (?,?,?, 'claudeAgent',null,?,?,null,'{}',null)`,
		fmt.Sprint("r", w.n), thread, w.n, status, at(min))
}

func (w *world) request(thread, status string) {
	w.n++
	w.exec(`insert into orchestration_v2_projection_runtime_requests values (?,?,'n',null,'approval',?,?,null,'{}')`,
		fmt.Sprint("q", w.n), thread, status, at(0))
}

// agent adds a completed or running child of the root with a first brief and a reply.
func (w *world) agent(id, parent, status, brief string, startMin, endMin int) {
	w.thread(id, parent, "subagent", "title "+id, "claude-opus-5-5")
	w.msg(id, "user", startMin, brief)
	w.msg(id, "assistant", endMin, "done")
	w.sub(id, status, endMin, "")
}

func freezeNow(t *testing.T, at time.Time) {
	t.Helper()
	old := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = old })
}

func agents(t *testing.T, id string) AgentTree {
	t.Helper()
	tree, err := machine(t, LocalLabel).(AgentReader).Agents(context.Background(), id)
	must(t, err)
	return tree
}

func byID(tr AgentTree) map[string]Agent {
	m := map[string]Agent{}
	for _, a := range tr.Agents {
		m[a.ThreadID] = a
	}
	return m
}

var (
	_ AgentReader = (*local)(nil)
	_ AgentReader = (*remote)(nil)
)

func TestAgentsTreeNestingForkAndMCP(t *testing.T) {
	w := newWorld(t)
	w.thread("root", "", "", "root", "claude-opus-5-5")
	w.agent("a1", "root", "completed", "Board ID: S9   Model: x\nRole: engineer   Task folder: /nope\nGoal: build it", 1, 2)
	w.agent("a2", "a1", "completed", "x", 3, 4)
	w.agent("a3", "a2", "completed", "x", 5, 6)
	w.thread("f1", "root", "fork", "forked", "claude-opus-5-5")
	w.msg("f1", "user", 7, "x")
	w.thread("m1", "root", "subagent", "delegated", "claude-fable-5-2")
	w.msg("m1", "user", 8, "x")
	tr := agents(t, "root")
	var got []string
	for _, a := range tr.Agents {
		got = append(got, fmt.Sprint(a.ThreadID, ":", a.Depth, ":", a.ParentID))
	}
	if want := "a1:1: a2:2:a1 a3:3:a2 f1:1: m1:1:"; strings.Join(got, " ") != want {
		t.Fatalf("depth-first, siblings by start:\n got %v\nwant %s", got, want)
	}
	a := byID(tr)["a1"]
	if tr.RootID != "root" || a.Role != "engineer" || a.BoardID != "S9" || a.Goal != "build it" || a.Model != "claude-opus-5-5" || a.Provider != "claudeAgent" || a.Title != "title a1" {
		t.Fatalf("a1: %+v", a)
	}
	if byID(tr)["m1"].Model != "claude-fable-5-2" || byID(tr)["f1"].Status != "idle" {
		t.Fatalf("model from thread data, idle without rows: %+v %+v", byID(tr)["m1"], byID(tr)["f1"])
	}
}

func TestAgentsWorkTimeSkipsResumeGap(t *testing.T) {
	w := newWorld(t)
	w.thread("root", "", "", "root", "m")
	w.thread("c", "root", "subagent", "c", "m")
	w.msg("c", "user", 0, "brief")
	w.msg("c", "assistant", 5, "a")
	w.msg("c", "user", 60, "resume")
	w.msg("c", "assistant", 70, "b")
	w.sub("c", "completed", 70, "")
	w.exec(`update orchestration_v2_projection_subagents set started_at = ?`, at(60)) // a resume overwrites started_at
	a := byID(agents(t, "root"))["c"]
	if a.WorkTime != 15*time.Minute {
		t.Fatalf("work time %v, want 15m (5 + 10, gap skipped)", a.WorkTime)
	}
	if !a.StartedAt.Equal(t0) {
		t.Fatalf("StartedAt is the first message, got %v", a.StartedAt)
	}
}

func TestAgentsRunningAddsTimeSinceLastMessage(t *testing.T) {
	w := newWorld(t)
	freezeNow(t, t0.Add(10*time.Minute))
	w.thread("root", "", "", "root", "m")
	w.thread("c", "root", "subagent", "c", "m")
	w.msg("c", "user", 0, "brief")
	w.msg("c", "assistant", 2, "a")
	w.sub("c", "running", 2, "step 3 of 5")
	a := byID(agents(t, "root"))["c"]
	if a.WorkTime != 10*time.Minute || a.Status != "running" || a.Progress != "step 3 of 5" {
		t.Fatalf("%+v", a)
	}
	w.exec(`update orchestration_v2_projection_subagents set status='completed'`)
	if a := byID(agents(t, "root"))["c"]; a.Progress != "" || a.WorkTime != 2*time.Minute {
		t.Fatalf("progress only while running, no running add-on: %+v", a)
	}
}

func TestAgentsStatusSources(t *testing.T) {
	w := newWorld(t)
	w.thread("root", "", "", "root", "m")
	for _, id := range []string{"viaRun", "twoRows", "waits", "pend", "rolled"} {
		w.thread(id, "root", "subagent", id, "m")
		w.msg(id, "user", 0, "x")
	}
	w.run("viaRun", "failed", 1)
	w.run("viaRun", "completed", 2) // latest run wins
	w.sub("twoRows", "running", 1, "old")
	w.sub("twoRows", "completed", 5, "")
	w.sub("waits", "running", 1, "p")
	w.request("waits", "pending")
	w.request("viaRun", "resolved")
	w.sub("pend", "pending", 1, "")
	w.run("rolled", "rolled_back", 1)
	got := byID(agents(t, "root"))
	want := map[string]string{"viaRun": "completed", "twoRows": "completed", "waits": "waiting", "pend": "pending", "rolled": "rolled_back"}
	for id, s := range want {
		if got[id].Status != s {
			t.Errorf("%s: status %q, want %q", id, got[id].Status, s)
		}
	}
	if len(got) != 5 {
		t.Fatalf("each child once: %d", len(got))
	}
	if got["waits"].Progress != "" {
		t.Errorf("progress only while running, waiting wins: %q", got["waits"].Progress)
	}
}

func TestAgentsUntrustedTextCleaned(t *testing.T) {
	w := newWorld(t)
	w.thread("root", "", "", "root", "m")
	w.thread("c", "root", "subagent", "t\x1b]0;x\x07\tz\u009by", "m")
	w.msg("c", "user", 0, "Board ID: S1\nRole: engineer\nGoal: g\x1b[31m\tred\u009bx")
	w.sub("c", "running", 1, "p\x1b\tq")
	a := byID(agents(t, "root"))["c"]
	if a.Title != "t ]0;x  z y" || a.Goal != "g [31m red x" || a.Progress != "p  q" {
		t.Fatalf("control characters become spaces: %q %q %q", a.Title, a.Goal, a.Progress)
	}
}

func TestAgentsCleanText(t *testing.T) {
	if got := cleanText("a\x1bb\tc\u0085d\x9be\x7ff"); got != "a b c d e f" {
		t.Fatalf("%q", got)
	}
}

func TestAgentsThreadIDIsBoundNotFormatted(t *testing.T) {
	w := newWorld(t)
	w.thread("root", "", "", "root", "m")
	w.agent("a1", "root", "completed", "x", 0, 1)
	if tr := agents(t, "x' or 1=1 --"); len(tr.Agents) != 0 {
		t.Fatalf("injection listed %d agents", len(tr.Agents))
	}
	w.thread("o'b", "", "", "quoted", "m")
	w.agent("q1", "o'b", "completed", "x", 0, 1)
	if tr := agents(t, "o'b"); len(tr.Agents) != 1 || tr.Agents[0].ThreadID != "q1" {
		t.Fatalf("a quoted id is data, not SQL: %+v", tr.Agents)
	}
}

func TestAgentsDeletedThreadsAreNotListed(t *testing.T) {
	w := newWorld(t)
	w.thread("root", "", "", "root", "m")
	w.agent("keep", "root", "completed", "x", 0, 1)
	w.agent("gone", "root", "completed", "x", 0, 1)
	w.agent("deepgone", "keep", "completed", "x", 0, 1)
	w.exec(`update orchestration_v2_projection_threads set deleted_at = ? where thread_id in ('gone','deepgone')`, at(5))
	var got []string
	for _, a := range agents(t, "root").Agents {
		got = append(got, a.ThreadID)
	}
	if strings.Join(got, " ") != "keep" {
		t.Fatalf("deleted children, at any depth, are dropped: %v", got)
	}
}

func TestAgentsSiblingsSortByStartNotRowOrder(t *testing.T) {
	w := newWorld(t)
	w.thread("root", "", "", "root", "m")
	w.agent("late", "root", "completed", "x", 8, 9)
	w.agent("early", "root", "completed", "x", 2, 3)
	var got []string
	for _, a := range agents(t, "root").Agents {
		got = append(got, a.ThreadID)
	}
	if strings.Join(got, " ") != "early late" {
		t.Fatalf("%v", got)
	}
}

func TestAgentsCycleAndDepthLimit(t *testing.T) {
	w := newWorld(t)
	w.thread("r", "c1", "subagent", "r", "m") // the root is its own descendant
	w.thread("c1", "r", "subagent", "c1", "m")
	if tr := agents(t, "r"); len(tr.Agents) != 1 || tr.Agents[0].ThreadID != "c1" {
		t.Fatalf("cycle: %+v", tr.Agents)
	}
	w.thread("top", "", "", "top", "m")
	prev := "top"
	for i := 1; i <= AgentMaxDepth+3; i++ {
		id := fmt.Sprint("d", i)
		w.thread(id, prev, "subagent", id, "m")
		prev = id
	}
	tr := agents(t, "top")
	if len(tr.Agents) != AgentMaxDepth || tr.Agents[len(tr.Agents)-1].Depth != AgentMaxDepth {
		t.Fatalf("want %d levels, got %d", AgentMaxDepth, len(tr.Agents))
	}
}

func TestAgentsSqliteErrorIsReturned(t *testing.T) {
	w := newWorld(t)
	w.exec(`drop table orchestration_v2_projection_messages`)
	w.thread("root", "", "", "root", "m")
	w.thread("c", "root", "subagent", "c", "m")
	if _, err := machine(t, LocalLabel).(AgentReader).Agents(context.Background(), "root"); err == nil {
		t.Fatal("want the sqlite error")
	}
	w.exec(`drop table orchestration_v2_projection_threads`)
	if _, err := machine(t, LocalLabel).(AgentReader).Agents(context.Background(), "root"); err == nil {
		t.Fatal("want the missing table error")
	}
}

func TestAgentsRunCommandMatchesLocalCall(t *testing.T) {
	w := newWorld(t)
	w.thread("root", "", "", "root", "m")
	w.agent("a1", "root", "completed", "Board ID: S1\nRole: designer\nGoal: g", 0, 4)
	want, _ := json.Marshal(agents(t, "root"))
	var out bytes.Buffer
	if code := RunCommand(strings.NewReader(`{"verb":"agents","thread":"root"}`), &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if strings.TrimSpace(out.String()) != string(want) {
		t.Fatalf("RunCommand:\n%s\nlocal:\n%s", out.String(), want)
	}
	got, err := machine(t, "devbox").(AgentReader).Agents(context.Background(), "root")
	must(t, err)
	if b, _ := json.Marshal(got); string(b) != string(want) {
		t.Fatalf("over ssh:\n%s\nlocal:\n%s", b, want)
	}
}

func TestAgentsRunCommandUnknownVerbOnOldBinaryStaysReachable(t *testing.T) {
	setup(t)
	var out bytes.Buffer
	if code := RunCommand(strings.NewReader(`{"verb":"nope"}`), &out); code == 0 || !strings.Contains(out.String(), "unknown verb") {
		t.Fatalf("%d %s", code, out.String())
	}
}

// --- brief parsing (2b.3) ---

func brief(t *testing.T, name string) string {
	t.Helper()
	return readFile(t, filepath.Join("..", "..", "testdata", "briefs", name+".txt"))
}

func TestBriefParseRealMessages(t *testing.T) {
	cases := []struct {
		name, first, latest, role, board, goalPrefix string
	}{
		{"s2 resumed", "pipe-s2-first", "pipe-s2-latest", "engineer", "S2.F1", "close all 3 must-fix findings"},
		{"s1 resumed", "pipe-s1-first", "pipe-s1-latest", "designer", "S1.F1", "close every must-fix finding"},
		{"s1 first only", "pipe-s1-first", "", "designer", "S1", "The owner picked direction"},
		{"opus checker", "ext-opus-checker", "", "", "cp/C2", "Confirm that the one finding"},
		{"sonnet researcher", "ext-sonnet-researcher", "", "", "deployflow/X1", "Find exactly why"},
		{"inherit", "ext-inherit", "", "", "1.2", "Produce a"},
		{"sonnet checker", "ext-sonnet-checker", "", "", "cvedit2/CA2", "Check builder row A2"},
		{"sonnet builder", "ext-sonnet-builder", "", "", "cvedit2/E1", "Build row E1"},
		{"haiku probe", "ext-haiku", "", "", "R3", "Report which messaging tools"},
		{"slash id", "cvedit-c2", "", "", "cvedit/C2", "Check builder row R2"},
		{"sentence period", "cvedit-r5", "", "", "cvedit/R5", ""},
	}
	for _, c := range cases {
		first, latest := brief(t, c.first), ""
		if c.latest != "" {
			latest = brief(t, c.latest)
		}
		role, board, goal, _ := parseBrief(first, latest)
		if role != c.role || board != c.board || !strings.HasPrefix(goal, c.goalPrefix) {
			t.Errorf("%s: role %q board %q goal %q", c.name, role, board, goal)
		}
	}
	_, _, _, folder := parseBrief(brief(t, "pipe-s2-first"), "")
	if !strings.HasSuffix(folder, "/.pipeline/2026-12-09-t3c-terminal-ux") {
		t.Errorf("task folder %q", folder)
	}
}

func TestBriefParseRules(t *testing.T) {
	role, board, goal, _ := parseBrief("Board ID: A1\nRole: builder\nGoal: x", "")
	if role != "" || board != "A1" || goal != "x" {
		t.Errorf("a role outside the nine is dropped: %q %q %q", role, board, goal)
	}
	role, board, goal, _ = parseBrief("Board ID: A1\nRole: code-checker\nGoal: first", "Board ID S2.F1 — fix round\nRole: designer\nGoal: second line\nmore")
	if role != "code-checker" || board != "S2.F1" || goal != "second line" {
		t.Errorf("role from the first brief, board and goal from the latest: %q %q %q", role, board, goal)
	}
	if role, board, goal, folder := parseBrief("no fields at all", ""); role+board+goal+folder != "" {
		t.Errorf("no match leaves fields empty: %q %q %q %q", role, board, goal, folder)
	}
	_, _, goal, _ = parseBrief("Goal: "+strings.Repeat("é", 1200), "") // QA S2 r2 #2: full text everywhere (7.22), the goal is whole
	if len([]rune(goal)) != 1200 {
		t.Errorf("goal cut: %d of 1200 characters", len([]rune(goal)))
	}
	// code check S2 r8 #2: a goal over 8 KB is cut at a word and ends with …; #4: "Goal:" after 1,000 characters is not read
	long := strings.Repeat("seven chars ", 2000)
	_, _, goal, _ = parseBrief("Goal: "+long, "")
	if body, ok := strings.CutSuffix(goal, "…"); !ok || len(body) > 8<<10 || len(body) < 8<<10-20 || !strings.HasPrefix(long, body+" ") {
		t.Errorf("long goal: %d bytes, ends %q", len(goal), goal[max(0, len(goal)-20):])
	}
	// code check S2 r9 #3: a space far back does not cut most of the goal away, and no white space stands before the …
	for _, body := range []string{"a " + strings.Repeat("w", 9<<10), strings.Repeat("abc\t", 2100)} { // byte 8192 ends a tab
		_, _, goal, _ = parseBrief("Goal: "+body, "")
		cutAt, ok := strings.CutSuffix(goal, "…")
		if !ok || len(cutAt) < 8<<10-64 || !strings.HasPrefix(body, cutAt) || strings.TrimRightFunc(cutAt, unicode.IsSpace) != cutAt {
			t.Errorf("goal of %q…: %d bytes, ends %q", body[:6], len(goal), goal[max(0, len(goal)-8):])
		}
	}
	// #4: byte 8192 falls inside a 3-byte rune: the cut keeps whole runes
	_, _, goal, _ = parseBrief("Goal: "+strings.Repeat("中", 3000), "")
	if !utf8.ValidString(goal) || !strings.HasSuffix(goal, "…") || len(goal) < 8<<10-8 {
		t.Errorf("CJK goal: valid %v, %d bytes", utf8.ValidString(goal), len(goal))
	}
	b := brief(t, "ext-sonnet-builder") // #5: a stored brief's goal line, over 200 characters, comes back whole
	_, line, _ := strings.Cut(b, "\nGoal: ")
	line, _, _ = strings.Cut(line, "\n")
	if _, _, goal, _ = parseBrief(b, ""); len(line) < 300 || goal != line {
		t.Errorf("stored goal (%d chars) came back as %d chars", len(line), len(goal))
	}
	if _, _, goal, _ = parseBrief(strings.Repeat("x", 1000)+"\nGoal: late", ""); goal != "" {
		t.Errorf("a goal after the first 1,000 characters is read: %q", goal)
	}
	role, _, _, _ = parseBrief(strings.Repeat("x", 1000)+"\nRole: engineer", "")
	if role != "" {
		t.Errorf("only the first 1,000 characters are read: %q", role)
	}
	for _, r := range []string{"curiosity-architect", "plan-checker", "designer", "design-checker", "engineer", "code-checker", "qa-tester", "tie-breaker", "gate-delegate"} {
		if got, _, _, _ := parseBrief("Role: "+r, ""); got != r {
			t.Errorf("role %s dropped", r)
		}
	}
}

func TestBriefTaskFolderValidation(t *testing.T) {
	e := setup(t)
	good := filepath.Join(e.home, "proj", ".pipeline", "t1")
	must(t, os.MkdirAll(good, 0o755))
	must(t, os.WriteFile(filepath.Join(good, "plan.md"), []byte("x"), 0o644))
	outside := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(outside, ".pipeline", "t"), 0o755))
	must(t, os.WriteFile(filepath.Join(outside, ".pipeline", "t", "plan.md"), []byte("x"), 0o644))
	must(t, os.Symlink(outside, filepath.Join(e.home, "link")))
	noPlan := filepath.Join(e.home, "proj", ".pipeline", "t2")
	must(t, os.MkdirAll(noPlan, 0o755))
	noPipeline := filepath.Join(e.home, "proj2")
	must(t, os.MkdirAll(noPipeline, 0o755))
	must(t, os.WriteFile(filepath.Join(noPipeline, "plan.md"), []byte("x"), 0o644))
	for raw, ok := range map[string]bool{
		noPipeline:      false,
		good:            true,
		good + "/../t1": true,
		"/etc":          false,
		"../":           false,
		".pipeline/t1":  false,
		filepath.Join(e.home, "link", ".pipeline", "t"): false,
		noPlan:                        false,
		filepath.Join(e.home, "proj"): false,
		filepath.Join(e.home, "proj", ".pipeline", "t9"): false,
	} {
		if _, got := taskFolder(raw); got != ok {
			t.Errorf("taskFolder(%q) = %v, want %v", raw, got, ok)
		}
	}
}

// --- board ETA (2b.4) ---

func local1(t *testing.T, h, m int) time.Time { return time.Date(2026, 12, 9, h, m, 0, 0, time.Local) }

func TestBoardETAFromRealBoard(t *testing.T) {
	plan := readFile(t, "../../testdata/pipeline/plan.md")
	n := local1(t, 14, 0)
	for id, want := range map[string]time.Time{
		"S1.C":     local1(t, 15, 30),
		"S1.C.r3":  local1(t, 15, 30), // the longest ID that is a prefix, followed by "."
		"S3":       local1(t, 17, 5),
		"S3.F1":    local1(t, 17, 5),
		"S2b.F1":   {}, // S2b has a duration only, and there is no ledger
		"S2b.C":    {}, // "manager fills"
		"S1":       {}, // "done"
		"S1.R2.C":  {}, // matches S1.R2.C (manager fills), not S1.R2 or S1
		"S10":      {},
		"nothing":  {},
		"S3/4.C.x": {},
	} {
		got, ok := boardETA(plan, "", id, n)
		if ok != !want.IsZero() || !got.Equal(want) {
			t.Errorf("%s: %v %v, want %v", id, got, ok, want)
		}
	}
}

func TestBoardETADurationOnlyJoinsLedger(t *testing.T) {
	plan := readFile(t, "../../testdata/pipeline/plan.md")
	ledger := "[13:45] Owner approved. S0 start: Sonnet 5.5 engineer A\n[15:53] Owner approved plan r7. S1.R2 + S2b start\n"
	got, ok := boardETA(plan, ledger, "S2b", local1(t, 16, 0))
	if !ok || !got.Equal(local1(t, 16, 33)) {
		t.Fatalf("15:53 + 40 min: %v %v", got, ok)
	}
	if _, ok := boardETA(plan, "[15:53] S2b started\n", "S2b", local1(t, 16, 0)); ok {
		t.Fatal("no `<id> start` line, no ETA")
	}
}

func TestBoardLongestPrefixWinsWhateverTheRowOrder(t *testing.T) {
	plan := "| ID | ETA |\n|---|---|\n| A.B | 10:00 |\n| A | 11:00 |\n"
	got, ok := boardETA(plan, "", "A.B.x", local1(t, 8, 0))
	if !ok || !got.Equal(local1(t, 10, 0)) {
		t.Fatalf("%v %v", got, ok)
	}
}

func TestBoardOnlyFirstTableWithIDAndETA(t *testing.T) {
	plan := "| ID | Note |\n|---|---|\n| A | 09:00 |\n\n| ID | ETA |\n|---|---|\n| A | 10:15 |\n\n| ID | ETA |\n|---|---|\n| A | 11:00 |\n"
	got, ok := boardETA(plan, "", "A", local1(t, 8, 0))
	if !ok || !got.Equal(local1(t, 10, 15)) {
		t.Fatalf("%v %v", got, ok)
	}
}

func TestBoardPrefixNeedsTheDotAndLaterTablesAreIgnored(t *testing.T) {
	plan := "| ID | ETA |\n|---|---|\n| S1 | 10:00 |\n\n| ID | ETA |\n|---|---|\n| T9 | 11:00 |\n"
	if got, ok := boardETA(plan, "", "S10", local1(t, 8, 0)); ok {
		t.Fatalf("S1 is not a parent of S10: %v", got)
	}
	if got, ok := boardETA(plan, "", "T9", local1(t, 8, 0)); ok {
		t.Fatalf("an id only in the second table has no ETA: %v", got)
	}
}

func TestBoardFilesOver256KBAreRefused(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "plan.md"), bytes.Repeat([]byte("x"), 300<<10), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "ledger.md"), []byte("ok"), 0o644))
	if _, err := readTaskFile(dir, "plan.md"); err == nil {
		t.Fatal("300 KB plan.md must be refused")
	}
	if b, err := readTaskFile(dir, "ledger.md"); err != nil || b != "ok" {
		t.Fatalf("%q %v", b, err)
	}
}

func TestBoardETAThroughAgents(t *testing.T) {
	w := newWorld(t)
	freezeNow(t, local1(t, 16, 0))
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "proj", ".pipeline", "t")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "plan.md"), []byte("| ID | ETA |\n|---|---|\n| S5 | 16:40 (~40 min) |\n"), 0o644))
	w.thread("root", "", "", "root", "m")
	brief := "Board ID: S5\nRole: qa-tester   Task folder: " + dir + "\nGoal: g"
	w.agent("run", "root", "running", brief, 0, 1)
	w.agent("done", "root", "completed", brief, 0, 1)
	w.agent("bad", "root", "running", strings.Replace(brief, dir, "/etc", 1), 0, 1)
	got := byID(agents(t, "root"))
	if a := got["run"]; a.ETASource != "board" || !a.ETA.Equal(local1(t, 16, 40)) {
		t.Errorf("running: %+v", a)
	}
	if a := got["done"]; !a.ETA.IsZero() || a.ETASource != "" {
		t.Errorf("completed agents show no ETA: %+v", a)
	}
	if a := got["bad"]; !a.ETA.IsZero() {
		t.Errorf("a folder outside the rules is ignored: %+v", a)
	}
}

// --- history ETA (2b.4) ---

// samples adds n completed engineer agents on model m, each with one segment of the given minutes.
func (w *world) samples(m string, minutes ...int) {
	for i, d := range minutes {
		id := fmt.Sprint("h", w.n, "-", i)
		w.thread(id, "other", "subagent", id, m)
		w.msg(id, "user", 0, "Board ID: H\nRole: engineer\nGoal: g")
		w.msg(id, "assistant", d, "done")
		w.sub(id, "completed", d, "")
		w.n++
	}
}

func (w *world) runningEngineer(id, model string, userMin int) {
	w.thread(id, "root", "subagent", id, model)
	w.msg(id, "user", userMin, "Board ID: H2\nRole: engineer\nGoal: g")
	w.sub(id, "running", userMin, "")
}

func TestETAHistoryNeedsThreeSamples(t *testing.T) {
	w := newWorld(t)
	freezeNow(t, t0.Add(30*time.Minute))
	w.thread("root", "", "", "root", "m")
	w.samples("m", 10, 30)
	w.runningEngineer("r", "m", 20)
	if a := byID(agents(t, "root"))["r"]; !a.ETA.IsZero() || a.ETASource != "" {
		t.Fatalf("2 samples: %+v", a)
	}
}

func TestETAHistoryMedianOfLastSegmentStart(t *testing.T) {
	w := newWorld(t)
	freezeNow(t, t0.Add(30*time.Minute))
	w.thread("root", "", "", "root", "m")
	w.samples("m", 10, 40, 20) // median 20
	w.samples("other-model", 90, 90, 90)
	w.runningEngineer("r", "m", 5)
	w.msg("r", "assistant", 6, "a")
	w.msg("r", "user", 25, "resume") // the latest segment starts here
	a := byID(agents(t, "root"))["r"]
	if a.ETASource != "history" || !a.ETA.Equal(t0.Add(45*time.Minute)) {
		t.Fatalf("latest user message (25) + median 20 min: %+v", a)
	}
}

func TestETAHistoryCountsEverySegmentOfAResumedAgent(t *testing.T) {
	w := newWorld(t)
	freezeNow(t, t0.Add(30*time.Minute))
	w.thread("root", "", "", "root", "m")
	w.samples("m", 30)
	id := "resumed"
	w.thread(id, "other", "subagent", id, "m")
	w.msg(id, "user", 0, "Role: engineer")
	w.msg(id, "assistant", 10, "a")
	w.msg(id, "user", 100, "again")
	w.msg(id, "assistant", 120, "b")
	w.sub(id, "completed", 120, "")
	w.runningEngineer("r", "m", 0)
	if a := byID(agents(t, "root"))["r"]; a.ETASource != "history" || !a.ETA.Equal(t0.Add(20*time.Minute)) {
		t.Fatalf("segments 30, 10 and 20 give median 20: %+v", a)
	}
}

func TestETAHistoryUsesOnlyTheLast50Agents(t *testing.T) {
	w := newWorld(t)
	freezeNow(t, t0.Add(30*time.Minute))
	w.thread("root", "", "", "root", "m")
	old := make([]int, 60)
	for i := range old {
		old[i] = 90
	}
	w.samples("m", old...)
	w.exec(`update orchestration_v2_projection_threads set updated_at = ?`, at(-100))
	w.samples("m", 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10,
		10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10, 10)
	w.exec(`update orchestration_v2_projection_threads set updated_at = ? where updated_at = ?`, at(-50), at(0))
	w.runningEngineer("r", "m", 20)
	if a := byID(agents(t, "root"))["r"]; !a.ETA.Equal(t0.Add(30 * time.Minute)) {
		t.Fatalf("median of the 50 newest agents (10 min) from 20: %+v", a)
	}
}

func TestETAHistoryCacheLasts10Minutes(t *testing.T) {
	w := newWorld(t)
	freezeNow(t, t0.Add(30*time.Minute))
	w.thread("root", "", "", "root", "m")
	w.samples("m", 10, 20, 30)
	w.runningEngineer("r", "m", 25)
	b := machine(t, LocalLabel).(AgentReader)
	first, err := b.Agents(context.Background(), "root")
	must(t, err)
	w.samples("m", 90, 90, 90) // now the median would be 55
	second, _ := b.Agents(context.Background(), "root")
	if !first.Agents[0].ETA.Equal(second.Agents[0].ETA) || !first.Agents[0].ETA.Equal(t0.Add(45*time.Minute)) {
		t.Fatalf("cached for 10 minutes: %v %v", first.Agents[0].ETA, second.Agents[0].ETA)
	}
	freezeNow(t, t0.Add(41*time.Minute))
	third, _ := b.Agents(context.Background(), "root")
	if !third.Agents[0].ETA.Equal(t0.Add(85 * time.Minute)) {
		t.Fatalf("after 10 minutes the median (60) is recomputed: %v", third.Agents[0].ETA)
	}
}

// --- T3C_REMOTE_BIN (2b.6) ---

func TestRemoteBinOverrideIsTheSshCommand(t *testing.T) {
	setup(t)
	t.Setenv("T3C_REMOTE_BIN", ".cache/tec-h-qa/tec-h")
	if _, err := machine(t, "devbox").Projects(context.Background()); err == nil || !strings.Contains(err.Error(), "unexpected argv") {
		t.Fatalf("fake-ssh expects the default binary, so the override must reach it: %v", err)
	}
	t.Setenv("FAKE_SSH_BIN", ".cache/tec-h-qa/tec-h")
	if _, err := machine(t, "devbox").Projects(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteBinEnvOrder(t *testing.T) {
	setup(t)
	t.Setenv("TEC_H_REMOTE_BIN", ".cache/new/tec-h")
	t.Setenv("T3C_REMOTE_BIN", ".cache/old/t3c") // alias: t3c
	t.Setenv("FAKE_SSH_BIN", ".cache/new/tec-h")
	if _, err := machine(t, "devbox").Projects(context.Background()); err != nil {
		t.Fatalf("TEC_H_REMOTE_BIN comes first: %v", err)
	}
	t.Setenv("TEC_H_REMOTE_BIN", "x;id")
	if m := machine(t, "devbox").Machine(); m.Note != "bad TEC_H_REMOTE_BIN" {
		t.Fatalf("the note names the variable used: %+v", m)
	}
}

func TestRemoteBinFallsBackToOldName(t *testing.T) {
	e := setup(t)
	t.Setenv("FAKE_SSH_MISSING", ".local/bin/tec-h")
	t.Setenv("FAKE_SSH_BIN", ".local/bin/t3c") // alias: t3c
	b := machine(t, "devbox")
	for i := 0; i < 2; i++ {
		if _, err := b.Projects(context.Background()); err != nil {
			t.Fatalf("call %d: a remote with only the old binary stays reachable: %v", i, err)
		}
	}
	if got, want := readFile(t, e.sshLog), "missing .local/bin/tec-h\ndevbox\ndevbox\n"; got != want {
		t.Fatalf("one miss, then the old name is remembered: ssh calls %q, want %q", got, want)
	}
	must(t, os.WriteFile(e.sshLog, nil, 0o600))
	t.Setenv("TEC_H_REMOTE_BIN", ".local/bin/tec-h") // a binary the user named is never swapped
	if _, err := machine(t, "devbox").Projects(context.Background()); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("a named binary that is missing: want the 127 error, got %v", err)
	}
	if got := readFile(t, e.sshLog); got != "missing .local/bin/tec-h\n" {
		t.Fatalf("a named binary is tried exactly once: ssh calls %q", got)
	}
}

func TestRemoteBinBadValuesNeverReachSSH(t *testing.T) {
	for _, v := range []string{"x;id", "-oProxyCommand=x", "/tmp/tec-h", "a b", "a$(id)", strings.Repeat("a", 201)} {
		e := setup(t)
		t.Setenv("T3C_REMOTE_BIN", v)
		b := machine(t, "devbox")
		if m := b.Machine(); m.Reachable || m.Note != "bad T3C_REMOTE_BIN" {
			t.Errorf("%q: %+v", v, m)
		}
		if _, err := b.Projects(context.Background()); err == nil || !strings.Contains(err.Error(), "bad T3C_REMOTE_BIN") {
			t.Errorf("%q: %v", v, err)
		}
		if _, err := os.Stat(e.sshLog); err == nil {
			t.Errorf("%q: ssh was run", v)
		}
	}
}
