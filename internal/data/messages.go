package data

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"
)

// msgCols reads one message row; p is the payload, '{}' when it is not valid JSON so one bad row cannot fail the page.
const msgCols = `select message_id, role, coalesce(run_id, ''), created_at,
       coalesce(json_extract(p, '$.text'), ''),
       coalesce(json_extract(p, '$.createdBy'), ''),
       coalesce(json_extract(p, '$.creationSource'), ''),
       coalesce(json_extract(p, '$.senderThreadId'), ''),
       json_extract(p, '$.notification') is not null,
       coalesce(json_extract(p, '$.notification.source.childThreadId'), ''),
       json_extract(p, '$.delegatedCompletion') is not null,
       coalesce(json_extract(p, '$.delegatedCompletion.taskIds[0]'), ''),
       json_extract(p, '$.scheduledTaskId') is not null,
       coalesce(json_type(p, '$.workflowScript') = 'true', 0)
  from (select *, case when json_valid(payload_json) then payload_json else '{}' end as p
          from orchestration_v2_projection_messages where thread_id = ?1`

// lastQuery is the newest ?2 messages; olderQuery the ?3 before message ?2, by (created_at, message_id), newest first.
const (
	lastQuery  = msgCols + `) order by created_at desc, message_id desc limit ?2`
	olderQuery = msgCols + ` and (created_at, message_id) < (select created_at, message_id
	        from orchestration_v2_projection_messages where thread_id = ?1 and message_id = ?2)) order by created_at desc, message_id desc limit ?3`
)

// readMessages runs a page query and returns its rows oldest first, with the sender fields resolved.
func (l *local) readMessages(ctx context.Context, db *sql.DB, threadID, query string, args ...any) ([]Message, error) {
	rows, err := db.QueryContext(ctx, query, append([]any{threadID}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("messages: %w", err)
	}
	defer rows.Close()
	var ms []Message
	for rows.Next() {
		var m Message
		var created, child, task string
		var notice, completion, scheduled, workflow bool
		if err := rows.Scan(&m.ID, &m.Role, &m.RunID, &created, &m.Text, &m.By, &m.Source, &m.Sender,
			&notice, &child, &completion, &task, &scheduled, &workflow); err != nil {
			return nil, err
		}
		m.At, _ = time.Parse(time.RFC3339Nano, created)
		switch {
		case child != "":
			m.Kind, m.ParentThread = "result", child
		case notice:
			m.Kind = "notification"
		case completion:
			m.Kind = "completion"
			if x, ok := strings.CutPrefix(task, "node:delegated-task:"); ok && threadExists(ctx, db, "thread:delegated-task:"+x) {
				m.ParentThread = "thread:delegated-task:" + x
			}
		case scheduled:
			m.Kind = "scheduled"
		case workflow:
			m.Kind = "workflow"
		}
		ms = append(ms, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("messages: %w", err)
	}
	slices.Reverse(ms)
	return ms, l.resolve(ctx, db, threadID, ms)
}

// resolve fills the fields that need other rows: row 12's parent, sender labels, ByT3c and Driver.
func (l *local) resolve(ctx context.Context, db *sql.DB, threadID string, ms []Message) error {
	var parent, firstUser string
	err := db.QueryRowContext(ctx, `select thread_id from orchestration_v2_projection_subagents
		where child_thread_id = ? order by updated_at desc limit 1`, threadID).Scan(&parent)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	sentMsgs, sentThreads, _ := l.sent.load()
	if sentThreads[threadID] {
		err := db.QueryRowContext(ctx, `select message_id from orchestration_v2_projection_messages
			where thread_id = ? and role = 'user' order by created_at, message_id limit 1`, threadID).Scan(&firstUser)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
	}
	driver := l.driver(ctx, db, threadID)
	labels := map[string]string{}
	for i := range ms {
		m := &ms[i]
		if m.Role == "user" && m.By == "agent" && m.Source == "provider" && m.Sender == "" && m.Kind == "" {
			m.ParentThread = parent // row 12: a native sub-agent's brief
		}
		if id := cmp.Or(m.ParentThread, m.Sender); id != "" {
			if _, ok := labels[id]; !ok {
				labels[id] = senderLabel(ctx, db, id)
			}
			m.SenderLabel = labels[id]
		}
		m.ByT3c = sentMsgs[m.ID] || m.ID == firstUser && firstUser != ""
		m.Driver = driver
	}
	return nil
}

func threadExists(ctx context.Context, db *sql.DB, id string) bool {
	var ok bool
	db.QueryRowContext(ctx, `select exists(select 1 from orchestration_v2_projection_threads where thread_id = ?)`, id).Scan(&ok)
	return ok
}

// briefLabel is "<role> <Board ID>" from the chat's briefs, as the agent rows read them; "" without a Board ID.
func briefLabel(ctx context.Context, db *sql.DB, threadID string) string {
	const text = `substr(coalesce(case when json_valid(payload_json) then json_extract(payload_json, '$.text') end, ''), 1, 1000)`
	var first, latest string
	db.QueryRowContext(ctx, `select `+text+` from orchestration_v2_projection_messages
		where thread_id = ? and role = 'user' order by created_at, message_id limit 1`, threadID).Scan(&first)
	db.QueryRowContext(ctx, `select `+text+` from orchestration_v2_projection_messages
		where thread_id = ? and role = 'user' and instr(`+text+`, 'Board ID') > 0 order by created_at desc, message_id desc limit 1`, threadID).Scan(&latest)
	role, board, _, _ := parseBrief(first, latest)
	if board == "" {
		return ""
	}
	return cleanText(strings.TrimSpace(role + " " + board))
}

// senderLabel names another chat: its brief label, else its title; "" when the chat is not in this database.
func senderLabel(ctx context.Context, db *sql.DB, threadID string) string {
	var title string
	if db.QueryRowContext(ctx, `select title from orchestration_v2_projection_threads where thread_id = ?`, threadID).Scan(&title) != nil {
		return ""
	}
	return cmp.Or(briefLabel(ctx, db, threadID), cleanText(title))
}

// driver is the chat's provider driver from this machine's settings.json. The built-in codex and claudeAgent
// (as providers lists them) need no entry there: the remote machine's settings list neither. Any other unlisted instance gives "".
func (l *local) driver(ctx context.Context, db *sql.DB, threadID string) string {
	var instance string
	db.QueryRowContext(ctx, `select coalesce(provider_instance_id, '') from orchestration_v2_projection_threads where thread_id = ?`, threadID).Scan(&instance)
	if s, err := l.settings(); err == nil && s.ProviderInstances[instance].Driver != "" {
		return s.ProviderInstances[instance].Driver
	}
	if instance == "codex" || instance == "claudeAgent" {
		return instance
	}
	return ""
}

// messages is Show's sqlite part: the newest ShowWindow messages, the markers from the first of them on,
// the chat's own label and, once per broken file, the sent-list note.
func (l *local) messages(ctx context.Context, threadID string, st *ThreadState) error {
	db, err := l.openDB()
	if err != nil {
		return err
	}
	defer db.Close()
	_, _, st.SentNote = l.sent.load()
	if st.Messages, err = l.readMessages(ctx, db, threadID, lastQuery, ShowWindow); err != nil {
		return err
	}
	var from time.Time
	if len(st.Messages) > 0 {
		from = st.Messages[0].At
	}
	st.Markers, _ = markers(ctx, db, threadID, from, time.Time{}) // markers are extra: one odd row must not blank the chat
	st.AssistantLabel = briefLabel(ctx, db, threadID)
	return nil
}

func (l *local) Older(ctx context.Context, threadID string, before Message, n int) ([]Message, bool, error) {
	if n < 1 || n > maxOlder { // n arrives on stdin in the remote verb
		return nil, false, fmt.Errorf("older: page size %d is not 1 to %d", n, maxOlder)
	}
	db, err := l.openDB()
	if err != nil {
		return nil, false, err
	}
	defer db.Close()
	ms, err := l.readMessages(ctx, db, threadID, olderQuery, before.ID, n+1)
	if err != nil || len(ms) <= n {
		return ms, false, err
	}
	return ms[1:], true, nil
}

func (l *local) Markers(ctx context.Context, threadID string, from, to time.Time) ([]Marker, error) {
	db, err := l.openDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return markers(ctx, db, threadID, from, to)
}

// titleQuery: each sub-agent's title, from the chat's 'subagent' turn items, read once per call (a per-agent
// subquery re-scans every item for each agent).
const titleQuery = `
select json_extract(payload_json, '$.subagentId'), coalesce(json_extract(payload_json, '$.title'), '')
  from orchestration_v2_projection_turn_items
 where thread_id = ? and type = 'subagent' and json_valid(payload_json)`

// agentMarkerQuery: one row per sub-agent of the chat, its id (for its title), its model from the
// child chat's modelSelection (as treeQuery), and whether the child waits on a pending request.
const agentMarkerQuery = `
select s.child_thread_id, coalesce(s.provider_instance_id, s.provider), s.status, s.started_at, coalesce(s.completed_at, ''),
       s.subagent_id,
       coalesce((select case when json_valid(t.payload_json) then json_extract(t.payload_json, '$.modelSelection.model') end
                   from orchestration_v2_projection_threads t where t.thread_id = s.child_thread_id), ''),
       exists(select 1 from orchestration_v2_projection_runtime_requests r where r.thread_id = s.child_thread_id and r.status = 'pending')
  from orchestration_v2_projection_subagents s
 where s.thread_id = ?1 and s.child_thread_id is not null and s.started_at is not null`

// runMarkerQuery: the runs that can get a marker; the 60 s rule for completed runs is applied after reading.
const runMarkerQuery = `
select run_id, status, requested_at, coalesce(completed_at, '') from orchestration_v2_projection_runs
 where thread_id = ? and status in ('completed', 'failed', 'interrupted', 'cancelled')`

const reasonQuery = `
select coalesce(json_extract(payload_json, '$.title'), ''), coalesce(json_extract(payload_json, '$.failure.message'), '')
  from orchestration_v2_projection_turn_items
 where thread_id = ? and run_id = ? and type = 'error' and json_valid(payload_json)
 order by updated_at desc, ordinal desc limit 1`

const maxOlder = 500

// minRun is the shortest completed run that gets a marker (owner R1 A).
const minRun = time.Minute

func markers(ctx context.Context, db *sql.DB, threadID string, from, to time.Time) ([]Marker, error) {
	outside := func(m Marker) bool {
		return !from.IsZero() && m.At.Before(from) || !to.IsZero() && m.At.After(to)
	}
	titles := map[string]string{}
	rows, err := db.QueryContext(ctx, titleQuery, threadID)
	if err != nil {
		return nil, fmt.Errorf("markers: %w", err)
	}
	for rows.Next() {
		var id sql.NullString
		var title string
		if err := rows.Scan(&id, &title); err != nil {
			rows.Close()
			return nil, err
		}
		if id.Valid {
			titles[id.String] = title
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("markers: %w", err)
	}

	var ms []Marker
	rows, err = db.QueryContext(ctx, agentMarkerQuery, threadID)
	if err != nil {
		return nil, fmt.Errorf("markers: %w", err)
	}
	for rows.Next() {
		m := Marker{Kind: "agent"}
		var started, completed, id string
		var waiting bool
		if err := rows.Scan(&m.ThreadID, &m.Provider, &m.Status, &started, &completed, &id, &m.Model, &waiting); err != nil {
			rows.Close()
			return nil, err
		}
		m.Title = titles[id]
		m.At, _ = time.Parse(time.RFC3339Nano, started)
		if end, err := time.Parse(time.RFC3339Nano, completed); err == nil {
			m.Duration = end.Sub(m.At)
		}
		if waiting {
			m.Status = "waiting" // the subagents table never says waiting
		}
		ms = append(ms, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("markers: %w", err)
	}
	ms = slices.DeleteFunc(ms, outside) // label only the kept markers
	for i := range ms {
		ms[i].Title = cleanText(ms[i].Title)
		ms[i].Label = cmp.Or(briefLabel(ctx, db, ms[i].ThreadID), ms[i].Title)
	}

	rows, err = db.QueryContext(ctx, runMarkerQuery, threadID)
	if err != nil {
		return nil, fmt.Errorf("markers: %w", err)
	}
	var runs []Marker
	var ids []string
	for rows.Next() {
		var id, requested, completed string
		m := Marker{Kind: "run", ThreadID: threadID}
		if err := rows.Scan(&id, &m.Status, &requested, &completed); err != nil {
			rows.Close()
			return nil, err
		}
		start, _ := time.Parse(time.RFC3339Nano, requested)
		m.At = start
		if end, err := time.Parse(time.RFC3339Nano, completed); err == nil {
			m.At, m.Duration = end, end.Sub(start)
		}
		if m.Status == "completed" && m.Duration < minRun {
			continue
		}
		runs, ids = append(runs, m), append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("markers: %w", err)
	}
	for i := range runs {
		if runs[i].Status == "completed" {
			continue // a completed run never shows a reason, even with a "Provider recovered" error item
		}
		var title, msg string
		if err := db.QueryRowContext(ctx, reasonQuery, threadID, ids[i]).Scan(&title, &msg); err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		runs[i].Reason = head(cleanText(strings.Join(slices.DeleteFunc([]string{title, msg}, func(s string) bool { return s == "" }), ": ")), 200)
	}
	ms = append(ms, runs...)

	ms = slices.DeleteFunc(ms, outside)
	slices.SortStableFunc(ms, func(a, b Marker) int { return a.At.Compare(b.At) })
	return ms, nil
}
