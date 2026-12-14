package data

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
)

type Agent struct {
	ThreadID, ParentID     string // ParentID "" for children of the open chat's root
	Depth                  int    // 1 = direct child
	Title, Provider, Model string // Model from the child thread's modelSelection (truth), not the brief
	Role, BoardID, Goal    string // parsed from briefs; "" when absent
	Status                 string // running | completed | failed | cancelled | interrupted | waiting | idle; any other word is passed through raw
	Progress               string // payload "progress" while running, else ""
	StartedAt              time.Time
	WorkTime               time.Duration
	ETA                    time.Time // zero when unknown
	ETASource              string    // "board" | "history" ("~" in the UI) | ""
	Live                   Live      // running agents only
}

type AgentTree struct {
	RootID string
	Agents []Agent // depth-first order, siblings by StartedAt
}

// AgentReader is implemented by the local and remote backends; the UI type-asserts it.
type AgentReader interface {
	Agents(ctx context.Context, threadID string) (AgentTree, error)
}

const AgentMaxDepth = 6

// now is a variable so tests can fix the clock.
var now = time.Now

// cleanText is the one gate for text agents write: every control character, ESC and tab included, becomes a space.
func cleanText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, " "))
}

// treeQuery reads only the open chat's family: T3 stamps every thread with the top of its tree
// (lineage.rootThreadId), which has an index, so the recursion walks a few rows instead of
// scanning every thread's JSON once per agent.
const treeQuery = `
with recursive fam as materialized (
  select thread_id, json_extract(payload_json,'$.lineage.parentThreadId') as parent
    from orchestration_v2_projection_threads
   where deleted_at is null
     and CASE WHEN json_valid(payload_json) THEN json_extract(payload_json, '$.lineage.rootThreadId') END = coalesce(
       (select CASE WHEN json_valid(payload_json) THEN json_extract(payload_json, '$.lineage.rootThreadId') END
          from orchestration_v2_projection_threads where thread_id = ?1), ?1)),
tree(id, parent, depth) as (
  select thread_id, parent, 1 from fam where parent = ?1
  union
  select fam.thread_id, fam.parent, tree.depth + 1
    from fam join tree on fam.parent = tree.id
   where tree.depth < ?2)
select t.thread_id, tree.parent, t.title,
       coalesce(json_extract(t.payload_json,'$.modelSelection.instanceId'), t.provider_instance_id, ''),
       coalesce(json_extract(t.payload_json,'$.modelSelection.model'), '')
  from tree join orchestration_v2_projection_threads t on t.thread_id = tree.id`

type node struct {
	Agent
	parent string
}

func (l *local) Agents(ctx context.Context, threadID string) (AgentTree, error) {
	db, err := l.openDB()
	if err != nil {
		return AgentTree{}, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, treeQuery, threadID, AgentMaxDepth)
	if err != nil {
		return AgentTree{}, fmt.Errorf("agents: %w", err)
	}
	children := map[string][]*node{}
	for rows.Next() {
		var n node
		var parent sql.NullString
		if err := rows.Scan(&n.ThreadID, &parent, &n.Title, &n.Provider, &n.Model); err != nil {
			rows.Close()
			return AgentTree{}, err
		}
		n.parent = parent.String
		children[n.parent] = append(children[n.parent], &n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return AgentTree{}, fmt.Errorf("agents: %w", err)
	}

	tree := AgentTree{RootID: threadID}
	seen := map[string]bool{threadID: true}
	files := map[string]taskFiles{}
	var walk func(parent string, depth int) error
	walk = func(parent string, depth int) error {
		var level []*node
		for _, n := range children[parent] {
			if !seen[n.ThreadID] {
				seen[n.ThreadID] = true
				level = append(level, n)
			}
		}
		for _, n := range level {
			if err := l.fill(ctx, db, &n.Agent, files); err != nil {
				return err
			}
		}
		sort.SliceStable(level, func(i, j int) bool { return level[i].StartedAt.Before(level[j].StartedAt) })
		for _, n := range level {
			n.Depth = depth
			if parent != threadID {
				n.ParentID = parent
			}
			tree.Agents = append(tree.Agents, n.Agent)
			if err := walk(n.ThreadID, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(threadID, 1); err != nil {
		return AgentTree{}, fmt.Errorf("agents: %w", err)
	}
	return tree, nil
}

type message struct {
	role string
	at   time.Time
}

// fill adds status, brief fields, work time and ETA to an agent whose thread row is already read.
func (l *local) fill(ctx context.Context, db *sql.DB, a *Agent, files map[string]taskFiles) error {
	var progress sql.NullString
	err := db.QueryRowContext(ctx, `select status, json_extract(payload_json,'$.progress') from orchestration_v2_projection_subagents
		where child_thread_id = ? order by updated_at desc limit 1`, a.ThreadID).Scan(&a.Status, &progress)
	if err == sql.ErrNoRows {
		err = db.QueryRowContext(ctx, `select status from orchestration_v2_projection_runs where thread_id = ? order by requested_at desc, ordinal desc limit 1`,
			a.ThreadID).Scan(&a.Status)
		if err == sql.ErrNoRows {
			a.Status, err = "idle", nil
		}
	}
	if err != nil {
		return err
	}
	var waiting bool
	if err := db.QueryRowContext(ctx, `select exists(select 1 from orchestration_v2_projection_runtime_requests where thread_id = ? and status = 'pending')`,
		a.ThreadID).Scan(&waiting); err != nil {
		return err
	}
	if waiting {
		a.Status = "waiting"
	}
	if a.Status == "running" {
		a.Progress = progress.String
		a.Live, _ = live(ctx, db, a.ThreadID) // live fields are extra: one odd row must not blank the agent tree
	}

	rows, err := db.QueryContext(ctx, `select role, created_at, case when role = 'user' then substr(coalesce(json_extract(payload_json,'$.text'), ''), 1, 1000) else '' end
		from orchestration_v2_projection_messages where thread_id = ? order by created_at`, a.ThreadID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var msgs []message
	var first, latest string
	var lastUser time.Time
	for rows.Next() {
		var role, created, text string
		if err := rows.Scan(&role, &created, &text); err != nil {
			return err
		}
		at, err := time.Parse(time.RFC3339Nano, created)
		if err != nil {
			continue
		}
		msgs = append(msgs, message{role, at})
		if role == "user" {
			if first == "" {
				first = text
			}
			if strings.Contains(text, "Board ID") {
				latest = text
			}
			lastUser = at
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(msgs) > 0 {
		a.StartedAt = msgs[0].at
		for i := 0; i+1 < len(msgs); i++ {
			if msgs[i+1].role != "user" {
				a.WorkTime += msgs[i+1].at.Sub(msgs[i].at)
			}
		}
		if a.Status == "running" {
			a.WorkTime += now().Sub(msgs[len(msgs)-1].at)
		}
	}

	role, board, goal, folder := parseBrief(first, latest)
	a.Role, a.BoardID, a.Goal = role, board, goal
	if a.Status == "running" || a.Status == "waiting" || a.Status == "pending" {
		l.estimate(ctx, db, a, folder, lastUser, files)
	}
	for _, s := range []*string{&a.Title, &a.Provider, &a.Model, &a.Status, &a.Progress, &a.Role, &a.BoardID, &a.Goal} {
		*s = cleanText(*s)
	}
	return nil
}
