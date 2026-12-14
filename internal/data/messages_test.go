package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pmsg adds a message with its own id and payload fields, as T3 writes them; role and text go in the payload too.
func (w *world) pmsg(thread, id, role string, min int, text string, fields map[string]any) {
	w.t.Helper()
	p := map[string]any{"role": role, "text": text}
	for k, v := range fields {
		p[k] = v
	}
	b, _ := json.Marshal(p)
	w.exec(`insert into orchestration_v2_projection_messages values (?,?,?,null,?,0,?,?,?,null)`,
		id, thread, "run:"+thread, role, at(min), at(min), string(b))
}

func show(t *testing.T, b Backend, id string) ThreadState {
	t.Helper()
	st, err := b.Show(context.Background(), id)
	must(t, err)
	return st
}

func TestShowFromSQLite(t *testing.T) {
	w := newWorld(t)
	w.thread("t-run", "", "", "Map Project", "claude-opus-5-5")
	for i := range 60 {
		w.pmsg("t-run", fmt.Sprintf("m%03d", i), "user", i, fmt.Sprint("text ", i), map[string]any{"createdBy": "user", "creationSource": "web"})
	}
	w.pmsg("other", "x1", "user", 70, "not this chat", nil)
	st := show(t, machine(t, LocalLabel), "t-run")
	if len(st.Messages) != ShowWindow || st.Messages[0].ID != "m010" || st.Messages[49].ID != "m059" {
		t.Fatalf("last 50, oldest first: %d %+v", len(st.Messages), st.Messages[0])
	}
	m := st.Messages[49]
	want := Message{ID: "m059", Role: "user", RunID: "run:t-run", Text: "text 59", At: t0.Add(59 * time.Minute), By: "user", Source: "web"}
	if m.ID != want.ID || m.Role != want.Role || m.RunID != want.RunID || m.Text != want.Text || !m.At.Equal(want.At) || m.By != want.By || m.Source != want.Source {
		t.Fatalf("meta fields: %+v", m)
	}
	if st.Thread.ID != "t-run" || st.Thread.ActiveRunID == "" {
		t.Fatalf("thread record still from t3 thread show: %+v", st.Thread)
	}
}

// envID writes T3's environment-id file beside statev2.sqlite.
func (w *world) envID(id string) {
	must(w.t, os.WriteFile(filepath.Join(w.e.home, ".t3", "userdata", "environment-id"), []byte(id+"\n"), 0o644))
}

func ranShow(t *testing.T, e env) bool {
	t.Helper()
	b, _ := os.ReadFile(e.log)
	return strings.Contains(string(b), "thread\nshow\n")
}

func TestShowHeaderFromSQLite(t *testing.T) {
	id := "thread:x%3Ay"
	w := newWorld(t)
	w.envID("env 1")
	w.thread(id, "", "", "Header chat", "claude-opus-5-5")
	w.msg(id, "user", 0, "hi")
	w.runRow(id, "r-done", "completed", 1, 10)
	w.runRow(id, "r-now", "running", 2, 10)
	w.request(id, "pending")
	w.request(id, "resolved")
	st := show(t, machine(t, LocalLabel), id)
	if ranShow(t, w.e) {
		t.Fatal("t3 thread show ran for a header the database holds")
	}
	want := Thread{ID: id, Title: "Header chat", Status: "running", Provider: "claudeAgent", Model: "claude-opus-5-5",
		LatestRunID: "r-now", ActiveRunID: "r-now", PendingRequests: 1,
		Link: "https://app.t3.codes/threads/env+1/thread%3Ax%253Ay"}
	if st.Thread != want {
		t.Fatalf("header:\n got %+v\nwant %+v", st.Thread, want)
	}
	if len(st.Messages) != 1 || st.Messages[0].Text != "hi" {
		t.Fatalf("messages: %+v", st.Messages)
	}
	for _, c := range []struct {
		name, status, latest, active string
		setup                        func(w *world, id string)
	}{
		{"latest failed", "failed", "b", "", func(w *world, id string) { w.runRow(id, "a", "completed", 1, 1); w.runRow(id, "b", "failed", 2, 1) }},
		{"latest completed", "completed", "b", "", func(w *world, id string) { w.runRow(id, "a", "failed", 1, 1); w.runRow(id, "b", "completed", 2, 1) }},
		{"no runs", "idle", "", "", func(w *world, id string) {}},
		{"active run beats background", "running", "a", "a", func(w *world, id string) {
			w.runRow(id, "a", "running", 1, 1)
			w.item(id, "subagent", "running", 1, nil)
		}},
		{"failed beats background", "failed", "a", "", func(w *world, id string) {
			w.runRow(id, "a", "failed", 1, 1)
			w.item(id, "subagent", "running", 1, nil)
		}},
	} {
		w := newWorld(t)
		w.envID("e")
		w.thread("c", "", "", "chat", "m")
		c.setup(w, "c")
		// An ActiveRunID left on a settled chat stops update.go from clearing a pending send.
		if th := show(t, machine(t, LocalLabel), "c").Thread; th.Status != c.status || th.LatestRunID != c.latest || th.ActiveRunID != c.active {
			t.Errorf("%s: status %q latest %q active %q, want %q %q %q", c.name, th.Status, th.LatestRunID, th.ActiveRunID, c.status, c.latest, c.active)
		}
		if ranShow(t, w.e) {
			t.Errorf("%s: t3 thread show ran", c.name)
		}
	}
}

// Regression guard: whatever the database cannot settle comes from `t3 thread show`, and the chat is never blank.
func TestShowHeaderFallsBack(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(w *world)
	}{
		{"no environment-id", func(w *world) { must(t, os.Remove(filepath.Join(w.e.home, ".t3", "userdata", "environment-id"))) }},
		{"running subagent item", func(w *world) { w.item("c", "subagent", "running", 1, nil) }},
		{"background task", func(w *world) {
			w.exec(`insert into orchestration_v2_projection_provider_threads (provider_thread_id, thread_id, provider, status, updated_at, payload_json)
				values ('pt', 'c', 'claudeAgent', 'running', ?, '{"pendingBackgroundTasks":[{"id":"b1"}]}')`, at(0))
		}},
		{"watched PR", func(w *world) {
			w.exec(`update orchestration_v2_projection_threads set payload_json = json_set(payload_json, '$.pullRequests', json('[{"number":1,"watch":{}}]')) where thread_id = 'c'`)
		}},
		{"no thread row", func(w *world) { w.exec(`delete from orchestration_v2_projection_threads`) }},
		{"messages table gone", func(w *world) { w.exec(`drop table orchestration_v2_projection_messages`) }},
	} {
		w := newWorld(t)
		w.envID("e")
		w.thread("c", "", "", "chat", "m")
		w.runRow("c", "a", "completed", 1, 1)
		w.msg("c", "user", 0, "from the db")
		c.setup(w)
		st := show(t, machine(t, LocalLabel), "c")
		if !ranShow(t, w.e) || st.Thread.Title != "Map Project" || st.Thread.Provider != "claudeMax" {
			t.Errorf("%s: want show's header, got %+v", c.name, st.Thread)
		}
		if len(st.Messages) == 0 {
			t.Fatalf("%s: blank chat", c.name)
		}
		if c.name == "messages table gone" && st.Messages[0].Text != "hello" {
			t.Errorf("%s: want show's messages, got %+v", c.name, st.Messages)
		}
	}
}

// messages() takes the sent-list note once per broken file; a header read whose messages then fail must not lose it.
func TestShowFallbackKeepsSentNote(t *testing.T) {
	w := newWorld(t)
	dir := xdg(t)
	must(t, os.MkdirAll(filepath.Join(dir, "tec-h"), 0o700))
	must(t, os.WriteFile(filepath.Join(dir, "tec-h", "tec-h-sent.json"), []byte("not JSON"), 0o600))
	w.envID("e")
	w.thread("c", "", "", "chat", "m")
	w.exec(`drop table orchestration_v2_projection_messages`)
	if st := show(t, machine(t, LocalLabel), "c"); st.SentNote != sentReadNote {
		t.Fatalf("note lost: %q", st.SentNote)
	}
}

func TestOlderPaging(t *testing.T) {
	w := newWorld(t)
	w.thread("t-run", "", "", "Map Project", "m")
	ids := make([]string, 150)
	for i := range 150 {
		min := i
		if i >= 70 && i < 80 {
			min = 70 // ten messages share one created_at
		}
		ids[i] = fmt.Sprintf("m%03d", 149-i) // ids run against time, so the tie order is by id, not insert order
		w.pmsg("t-run", ids[i], "assistant", min, fmt.Sprint(i), nil)
	}
	b := machine(t, LocalLabel)
	st := show(t, b, "t-run")
	got := st.Messages
	more := true
	for pages := 0; more; pages++ {
		if pages > 3 {
			t.Fatal("paging does not end")
		}
		var page []Message
		var err error
		page, more, err = b.(OlderReader).Older(context.Background(), "t-run", got[0], ShowWindow)
		must(t, err)
		got = append(page, got...)
	}
	if len(got) != 150 {
		t.Fatalf("want 150 messages, got %d", len(got))
	}
	seen := map[string]bool{}
	for i, m := range got {
		if seen[m.ID] {
			t.Fatalf("duplicate %s", m.ID)
		}
		seen[m.ID] = true
		if i > 0 && (m.At.Before(got[i-1].At) || m.At.Equal(got[i-1].At) && m.ID < got[i-1].ID) {
			t.Fatalf("order broken at %d: %s after %s", i, m.ID, got[i-1].ID)
		}
	}
	page, more, err := b.(OlderReader).Older(context.Background(), "t-run", got[0], ShowWindow)
	if err != nil || len(page) != 0 || more {
		t.Fatalf("at the start: %d %v %v", len(page), more, err)
	}
}

// senderWorld holds one message per sender-table row in chat "c", plus the threads they name.
func senderWorld(t *testing.T) *world {
	w := newWorld(t)
	w.thread("c", "", "", "chat", "m")
	w.thread("child", "c", "subagent", "Design check S2", "m")
	w.msg("child", "user", 0, "Board ID: S2.DC   Model: Opus 5.5\nRole: design-checker   Task folder: -\nGoal: check")
	w.thread("sender", "", "", "Sender chat title", "m")
	w.thread("thread:delegated-task:x1", "", "", "Delegated", "m")
	w.msg("thread:delegated-task:x1", "user", 0, "Board ID: S3.B   Model: x\nRole: engineer   Task folder: -")
	u := func(by, src string, more map[string]any) map[string]any {
		f := map[string]any{"createdBy": by, "creationSource": src}
		for k, v := range more {
			f[k] = v
		}
		return f
	}
	w.pmsg("c", "r01", "assistant", 1, "a", u("agent", "provider", nil))
	w.pmsg("c", "r02", "assistant", 2, "a", u("agent", "server", nil))
	w.pmsg("c", "r03", "user", 3, "hi", u("user", "web", nil))
	w.pmsg("c", "r04", "user", 4, "hi", u("user", "mobile", nil))
	w.pmsg("c", "r05a", "user", 5, "<command-name>/clear</command-name>", u("user", "server", nil))
	w.pmsg("c", "r05b", "user", 6, "<bash-input>ls</bash-input>", u("user", "server", nil))
	w.pmsg("c", "r05c1", "user", 7, "[Request interrupted by user]", u("user", "server", nil))
	w.pmsg("c", "r05c2", "user", 8, "[Request interrupted by user for tool use]", u("user", "server", nil))
	w.pmsg("c", "r05", "user", 9, "<task-notification>x", u("user", "server", nil))
	w.pmsg("c", "r06", "user", 10, "is it live?", u("user", "server", nil))
	w.pmsg("c", "r07a", "user", 11, "done", u("agent", "provider", map[string]any{"notification": map[string]any{"source": map[string]any{"childThreadId": "child"}}}))
	w.pmsg("c", "r07", "user", 12, "done", u("agent", "provider", map[string]any{"notification": map[string]any{"summary": "x"}}))
	w.pmsg("c", "r08", "user", 13, "res", u("agent", "server", map[string]any{"delegatedCompletion": map[string]any{"taskIds": []string{"node:delegated-task:x1"}}}))
	w.pmsg("c", "r08n", "user", 14, "res", u("agent", "server", map[string]any{"delegatedCompletion": map[string]any{"taskIds": []string{"node:delegated-task:gone"}}}))
	w.pmsg("c", "r09", "user", 15, "tick", u("agent", "mcp", map[string]any{"scheduledTaskId": "s1"}))
	w.pmsg("c", "r10", "user", 16, "wf", u("agent", "provider", map[string]any{"workflowScript": true, "senderThreadId": "sender"}))
	w.pmsg("c", "r10f", "user", 17, "wf", u("agent", "provider", map[string]any{"workflowScript": false, "senderThreadId": "sender"}))
	w.pmsg("c", "r11", "user", 18, "hey", u("agent", "mcp", map[string]any{"senderThreadId": "sender"}))
	w.pmsg("c", "r12", "user", 19, "brief", u("agent", "provider", nil))
	w.pmsg("c", "r13", "user", 20, "Continue where you left off.", u("agent", "server", nil))
	w.pmsg("c", "r14", "user", 21, "via cli", u("agent", "mcp", nil))
	w.pmsg("c", "r14a", "user", 22, "from tec-h", u("agent", "mcp", nil))
	w.pmsg("c", "r15", "user", 23, "new", u("robot", "telepathy", nil))
	// row 12's parent: the subagents row whose child is this chat
	w.exec(`insert into orchestration_v2_projection_subagents values ('s-c','sender',null,'n','claudeAgent',null,'c','provider_native','running',?,null,?,'{}',null,null,null)`, at(0), at(0))
	return w
}

func TestSenderFields(t *testing.T) {
	senderWorld(t)
	st := show(t, machine(t, LocalLabel), "c")
	got := map[string]Message{}
	for _, m := range st.Messages {
		got[m.ID] = m
	}
	for _, c := range []struct{ id, by, src, sender, kind, parent, label string }{
		{"r01", "agent", "provider", "", "", "", ""},
		{"r02", "agent", "server", "", "", "", ""},
		{"r03", "user", "web", "", "", "", ""},
		{"r04", "user", "mobile", "", "", "", ""},
		{"r05a", "user", "server", "", "", "", ""},
		{"r05b", "user", "server", "", "", "", ""},
		{"r05c1", "user", "server", "", "", "", ""},
		{"r05c2", "user", "server", "", "", "", ""},
		{"r05", "user", "server", "", "", "", ""},
		{"r06", "user", "server", "", "", "", ""},
		{"r07a", "agent", "provider", "", "result", "child", "design-checker S2.DC"},
		{"r07", "agent", "provider", "", "notification", "", ""},
		{"r08", "agent", "server", "", "completion", "thread:delegated-task:x1", "engineer S3.B"},
		{"r08n", "agent", "server", "", "completion", "", ""},
		{"r09", "agent", "mcp", "", "scheduled", "", ""},
		{"r10", "agent", "provider", "sender", "workflow", "", "Sender chat title"},
		{"r10f", "agent", "provider", "sender", "", "", "Sender chat title"},
		{"r11", "agent", "mcp", "sender", "", "", "Sender chat title"},
		{"r12", "agent", "provider", "", "", "sender", "Sender chat title"},
		{"r13", "agent", "server", "", "", "", ""},
		{"r14", "agent", "mcp", "", "", "", ""},
		{"r15", "robot", "telepathy", "", "", "", ""},
	} {
		m, ok := got[c.id]
		if !ok {
			t.Fatalf("%s missing", c.id)
		}
		if m.By != c.by || m.Source != c.src || m.Sender != c.sender || m.Kind != c.kind || m.ParentThread != c.parent || m.SenderLabel != c.label {
			t.Errorf("%s: got by=%q src=%q sender=%q kind=%q parent=%q label=%q, want %+v", c.id, m.By, m.Source, m.Sender, m.Kind, m.ParentThread, m.SenderLabel, c)
		}
	}
	if got["r05c2"].Text != "[Request interrupted by user for tool use]" || got["r05a"].Text != "<command-name>/clear</command-name>" {
		t.Fatal("texts are passed through for the UI's starts-with rows")
	}
}

func TestShowAssistantLabel(t *testing.T) {
	w := newWorld(t)
	w.thread("t-run", "", "", "Map Project", "m")
	w.msg("t-run", "user", 0, "Board ID: 3.Q   Model: x\nRole: qa-tester   Task folder: -")
	if l := show(t, machine(t, LocalLabel), "t-run").AssistantLabel; l != "qa-tester 3.Q" {
		t.Fatalf("pipeline chat: %q", l)
	}
	w2 := newWorld(t)
	w2.thread("t-run", "", "", "Map Project", "m")
	w2.msg("t-run", "user", 0, "just a question")
	if l := show(t, machine(t, LocalLabel), "t-run").AssistantLabel; l != "" {
		t.Fatalf("plain chat: %q", l)
	}
}

// subagentRow adds a subagents row of parent with its 'subagent' turn item, as T3 writes both.
func (w *world) subagentRow(parent, child, instance, status string, startMin, endMin int, title string) {
	w.n++
	id := fmt.Sprint("sa", w.n)
	end := any(nil)
	if endMin >= 0 {
		end = at(endMin)
	}
	w.exec(`insert into orchestration_v2_projection_subagents values (?,?,null,'n','claudeAgent',null,?,'provider_native',?,?,?,?,'{}','claudeAgent',?,null)`,
		id, parent, child, status, at(startMin), end, at(startMin), instance)
	w.item(parent, "subagent", status, startMin, map[string]any{"type": "subagent", "subagentId": id, "title": title, "childThreadId": child})
}

func readMarkers(t *testing.T, thread string, from, to time.Time) []Marker {
	t.Helper()
	ms, err := machine(t, LocalLabel).(MarkerReader).Markers(context.Background(), thread, from, to)
	must(t, err)
	return ms
}

// TestMarkersManyAgentsFast pins the one-pass title read: the per-agent title scan made each chat poll of the
// manager chat (436 agents, ~4 KB items) cost about 0.5 s of CPU.
func TestMarkersManyAgentsFast(t *testing.T) {
	w := newWorld(t)
	w.thread("p", "", "", "parent", "m")
	for i := range 400 {
		w.subagentRow("p", fmt.Sprint("k", i), "claudeAgent", "completed", i, i+1, "Task")
	}
	w.exec(`update orchestration_v2_projection_turn_items set payload_json = json_set(payload_json, '$.pad', printf('%.4000c', 'x')) where type = 'subagent'`)

	readMarkers(t, "p", t0.Add(398*time.Minute), time.Time{})
	start := time.Now()
	ms := readMarkers(t, "p", t0.Add(398*time.Minute), time.Time{})
	took := time.Since(start)
	if len(ms) != 2 || ms[1].Title != "Task" {
		t.Fatalf("markers: %+v", ms)
	}
	if took > raceSlow*60*time.Millisecond {
		t.Fatalf("took %v, want under 60ms", took)
	}
}

// TestMarkersTitleLookupLinear pins the title lookup by id: a scan of all titles per agent grows with the square of
// the agent count, and was most of the remaining poll cost of the manager chat (S1.F1).
func TestMarkersTitleLookupLinear(t *testing.T) {
	w := newWorld(t)
	w.thread("p", "", "", "parent", "m")
	for i := range 3000 {
		w.subagentRow("p", fmt.Sprint("k", i), "claudeAgent", "completed", i, i+1, fmt.Sprint("Task ", i))
	}

	readMarkers(t, "p", t0.Add(2998*time.Minute), time.Time{})
	start := time.Now()
	ms := readMarkers(t, "p", t0.Add(2998*time.Minute), time.Time{})
	took := time.Since(start)
	if len(ms) != 2 || ms[1].Title != "Task 2999" {
		t.Fatalf("markers: %+v", ms)
	}
	if took > raceSlow*60*time.Millisecond {
		t.Fatalf("took %v, want under 60ms", took)
	}
}

func TestMarkersAgents(t *testing.T) {
	w := newWorld(t)
	w.thread("p", "", "", "parent", "m")
	w.thread("k1", "p", "subagent", "Build it", "claude-opus-5-5")
	w.msg("k1", "user", 1, "Board ID: S2   Model: x\nRole: engineer   Task folder: -")
	w.thread("k2", "p", "subagent", "Plain task", "claude-sonnet-5-5")
	w.subagentRow("p", "k1", "claudeMax", "completed", 1, 5, "Build it")
	w.subagentRow("p", "k2", "claudeAgent", "running", 10, -1, "Plain task")
	w.runtimeRequest("rq", "k2", "approval", "pending", 11)
	w.thread("late", "p", "subagent", "Late", "m")
	w.subagentRow("p", "late", "claudeAgent", "running", 100, -1, "Late")

	ms := readMarkers(t, "p", t0, t0.Add(50*time.Minute))
	if len(ms) != 2 {
		t.Fatalf("only markers inside the window: %+v", ms)
	}
	a, b := ms[0], ms[1]
	if a.Kind != "agent" || a.ThreadID != "k1" || a.Title != "Build it" || a.Label != "engineer S2" || a.Provider != "claudeMax" ||
		a.Model != "claude-opus-5-5" || a.Status != "completed" || !a.At.Equal(t0.Add(time.Minute)) || a.Duration != 4*time.Minute {
		t.Fatalf("agent marker: %+v", a)
	}
	if b.ThreadID != "k2" || b.Status != "waiting" || b.Label != "Plain task" || b.Model != "claude-sonnet-5-5" {
		t.Fatalf("running child with a pending request is waiting: %+v", b)
	}
	if all := readMarkers(t, "p", time.Time{}, time.Time{}); len(all) != 3 {
		t.Fatalf("zero from and to: no bound: %d", len(all))
	}
}

// runRow adds a run of thread that took secs seconds and ended endMin minutes after t0.
func (w *world) runRow(thread, id, status string, endMin, secs int) {
	w.n++
	end := t0.Add(time.Duration(endMin) * time.Minute)
	f := func(t time.Time) string { return t.Format("2006-01-02T15:04:05.000Z") }
	w.exec(`insert into orchestration_v2_projection_runs values (?,?,?, 'claudeAgent',null,?,?,?,'{}',null)`,
		id, thread, w.n, status, f(end.Add(-time.Duration(secs)*time.Second)), f(end))
}

func (w *world) errItem(thread, run, title, msg string, min int) {
	w.n++
	p, _ := json.Marshal(map[string]any{"type": "error", "title": title, "failure": map[string]any{"message": msg}})
	w.exec(`insert into orchestration_v2_projection_turn_items (turn_item_id, thread_id, run_id, ordinal, type, status, updated_at, payload_json) values (?,?,?,?,?,?,?,?)`,
		fmt.Sprint("e", w.n), thread, run, w.n, "error", "failed", at(min), string(p))
}

func TestMarkersRuns(t *testing.T) {
	w := newWorld(t)
	w.thread("p", "", "", "parent", "m")
	w.runRow("p", "short", "completed", 1, 59)
	w.runRow("p", "long", "completed", 2, 60)
	w.runRow("p", "failed", "failed", 3, 5)
	w.errItem("p", "failed", "Provider error", "old", 2)
	w.errItem("p", "failed", "Provider error", "The stream closed", 3)
	w.runRow("p", "recovered", "completed", 4, 120)
	w.errItem("p", "recovered", "Provider recovered", "Claude API unknown.", 4)
	w.runRow("p", "intr", "interrupted", 5, 1)
	w.errItem("p", "intr", "Interrupted", "stopped "+strings.Repeat("x", 300), 5)
	w.runRow("p", "canc", "cancelled", 6, 1)
	w.runRow("p", "run", "running", 7, 100)
	w.runRow("p", "rb", "rolled_back", 8, 100)

	ms := readMarkers(t, "p", time.Time{}, time.Time{})
	var got []string
	for _, m := range ms {
		if m.Kind != "run" || m.ThreadID != "p" {
			t.Fatalf("run marker: %+v", m)
		}
		got = append(got, fmt.Sprintf("%s %s %q", m.Status, m.Duration, m.Reason))
	}
	want := []string{
		`completed 1m0s ""`,
		`failed 5s "Provider error: The stream closed"`,
		`completed 2m0s ""`,
		`interrupted 1s "Interrupted: stopped ` + strings.Repeat("x", 200-len("Interrupted: stopped ")) + `"`,
		`cancelled 1s ""`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !ms[0].At.Equal(t0.Add(2 * time.Minute)) {
		t.Fatalf("a run marker sits at its end: %v", ms[0].At)
	}
}

func TestShowCarriesMarkers(t *testing.T) {
	w := newWorld(t)
	w.thread("t-run", "", "", "Map Project", "m")
	w.pmsg("t-run", "m1", "user", 1, "go", nil)
	w.runRow("t-run", "f", "failed", 2, 5)
	if ms := show(t, machine(t, LocalLabel), "t-run").Markers; len(ms) != 1 || ms[0].Status != "failed" {
		t.Fatalf("markers of the shown window: %+v", ms)
	}
}

func TestMarkersWindow(t *testing.T) {
	w := newWorld(t)
	w.thread("t-run", "", "", "Map Project", "m")
	for i := range 60 { // Show's window starts at message 10, minute 10
		w.pmsg("t-run", fmt.Sprintf("m%03d", i), "user", i, fmt.Sprint(i), nil)
	}
	w.runRow("t-run", "before", "failed", 5, 1)
	w.thread("early", "t-run", "subagent", "Early", "m")
	w.subagentRow("t-run", "early", "claudeAgent", "completed", 9, 9, "Early")
	w.runRow("t-run", "inside", "failed", 20, 1)
	w.thread("late", "t-run", "subagent", "Late", "m")
	w.subagentRow("t-run", "late", "claudeAgent", "running", 70, -1, "Late")

	st := show(t, machine(t, LocalLabel), "t-run")
	if st.Messages[0].ID != "m010" {
		t.Fatalf("window: %s", st.Messages[0].ID)
	}
	var got []string
	for _, m := range st.Markers {
		got = append(got, m.Kind+" "+m.At.Format("15:04"))
	}
	if strings.Join(got, ",") != "run 10:20,agent 11:10" {
		t.Fatalf("Show's markers start at the first shown message and run to now: %v", got)
	}
	got = nil
	for _, m := range readMarkers(t, "t-run", t0.Add(9*time.Minute), t0.Add(20*time.Minute)) {
		got = append(got, m.Kind+" "+m.At.Format("15:04"))
	}
	if strings.Join(got, ",") != "agent 10:09,run 10:20" {
		t.Fatalf("Markers(from, to) keeps only [from, to], both ends included: %v", got)
	}
}

func TestShowOldRemoteFields(t *testing.T) {
	var st ThreadState
	must(t, json.Unmarshal([]byte(`{"Thread":{"ID":"t"},"Messages":[{"Role":"user","RunID":"r","Text":"hi"}]}`), &st))
	if m := st.Messages[0]; m.Text != "hi" || m.By != "" || !m.At.IsZero() || st.Markers != nil {
		t.Fatalf("%+v", st)
	}
}

func TestShowDriver(t *testing.T) {
	w := newWorld(t)
	w.thread("t-run", "", "", "Map Project", "m")
	w.pmsg("t-run", "m1", "assistant", 1, "hi", nil)
	w.exec(`update orchestration_v2_projection_threads set provider_instance_id = 'claudeTeam'`)
	ud := filepath.Join(w.e.home, ".t3", "userdata")
	must(t, os.WriteFile(filepath.Join(ud, "settings.json"),
		[]byte(`{"providerInstances":{"claudeTeam":{"driver":"claudeAgent"},"hermes":{"driver":"acpRegistry"}}}`), 0o644))
	if d := show(t, machine(t, LocalLabel), "t-run").Messages[0].Driver; d != "claudeAgent" {
		t.Fatalf("driver %q", d)
	}
	w.exec(`update orchestration_v2_projection_threads set provider_instance_id = 'hermes'`)
	if d := show(t, machine(t, LocalLabel), "t-run").Messages[0].Driver; d != "acpRegistry" {
		t.Fatalf("driver %q", d)
	}
	for _, builtIn := range []string{"claudeAgent", "codex"} { // devbox's settings list neither; T3 has them built in
		w.exec(`update orchestration_v2_projection_threads set provider_instance_id = ?`, builtIn)
		if d := show(t, machine(t, LocalLabel), "t-run").Messages[0].Driver; d != builtIn {
			t.Fatalf("built-in %s: driver %q", builtIn, d)
		}
	}
	w.exec(`update orchestration_v2_projection_threads set provider_instance_id = 'claudeTeam'`)
	st := show(t, machine(t, "devbox"), "t-run")
	if d := st.Messages[0].Driver; d != "claudeAgent" {
		t.Fatalf("remote driver comes from the remote side: %q", d)
	}
	must(t, os.WriteFile(filepath.Join(ud, "settings.json"), []byte(`{"providerInstances":{"hermes":{"driver":"acpRegistry"}}}`), 0o644))
	if d := show(t, machine(t, LocalLabel), "t-run").Messages[0].Driver; d != "" {
		t.Fatalf("an instance not in settings: %q", d)
	}
}

func TestRemoteOlderAndMarkers(t *testing.T) {
	w := newWorld(t)
	w.thread("t-run", "", "", "Map Project", "m")
	for i := range 60 {
		w.pmsg("t-run", fmt.Sprintf("m%03d", i), "user", i, fmt.Sprint(i), nil)
	}
	w.runRow("t-run", "f", "failed", 2, 5)
	b := machine(t, "devbox")
	st := show(t, b, "t-run")
	if len(st.Messages) != 50 || st.Messages[0].ID != "m010" || st.Messages[0].At.IsZero() {
		t.Fatalf("widened show over ssh: %d %+v", len(st.Messages), st.Messages[0])
	}
	page, more, err := b.(OlderReader).Older(context.Background(), "t-run", st.Messages[0], 50)
	must(t, err)
	if len(page) != 10 || more || page[9].ID != "m009" {
		t.Fatalf("older over ssh: %d %v", len(page), more)
	}
	ms, err := b.(MarkerReader).Markers(context.Background(), "t-run", time.Time{}, time.Time{})
	must(t, err)
	if len(ms) != 1 || ms[0].Status != "failed" {
		t.Fatalf("markers over ssh: %+v", ms)
	}
}

func TestRemoteOldT3cOlder(t *testing.T) {
	setup(t)
	t.Setenv("FAKE_SSH_EXIT", "1")
	t.Setenv("FAKE_SSH_ERR", "unknown verb older")
	b := machine(t, "devbox")
	_, _, err := b.(OlderReader).Older(context.Background(), "t", Message{ID: "m"}, 50)
	if !errors.Is(err, ErrOldRemote) || !b.Machine().Reachable {
		t.Fatalf("older: %v %+v", err, b.Machine())
	}
	t.Setenv("FAKE_SSH_ERR", "unknown verb markers")
	if _, err := b.(MarkerReader).Markers(context.Background(), "t", time.Time{}, time.Time{}); !errors.Is(err, ErrOldRemote) {
		t.Fatalf("markers: %v", err)
	}
}

var (
	_ OlderReader  = (*local)(nil)
	_ OlderReader  = (*remote)(nil)
	_ MarkerReader = (*local)(nil)
	_ MarkerReader = (*remote)(nil)
)
