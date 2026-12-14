package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

type Option struct{ Label, Desc string }

type Question struct {
	ID, Header, Text string // ID is kept byte-exact, because answers are keyed by it; never print it
	Multi            bool
	Options          []Option
}

// Request is one thing a chat waits on the user for.
type Request struct {
	ID, ThreadID, Kind string     // Kind: "question" | "approval" | "secret" | "link" | the raw word
	Questions          []Question // Kind "question", or an own approval (one question ApprovalQuestion)
	Detail             string     // secret and link: the label, a newline, then the reason; own approval: the tool and command or path (and the sub-agent); T3 approval: ""
	CreatedAt          time.Time
	Approval           *Approval `json:",omitempty"` // own approvals only; nil for questions and every T3 request
}

// Approval is an own approval's parts, for the answer panel and the pinned note; its options (with a note each in
// Option.Desc, "" for ACP) are Questions[0].Options.
type Approval struct {
	Tool         string // "Bash", "Write" (Claude's tool names), "Command" (Codex), "file change", "permissions", or an ACP agent's tool title
	Command      string // the command, file path, requested permissions (JSON) or ACP locations; "" when none
	Subagent     string // the title of the sub-agent that asked; "" when the chat itself asked
	DenyEndsTurn bool   // Codex offers no plain deny: Deny cancels the turn (warning line before the options)
}

type Answer struct {
	Picks []string // option labels; each must be one of the question's options; at most one unless Multi
	Other string   // free text the owner typed; never checked against the options; at most 4 KiB
}

type Live struct {
	Tool            string        // current running tool: toolName, or "Bash: <command>", cut to 60 runes; "" when idle
	LastAct         time.Time     // newest turn item update
	RunStart        time.Time     // active run startedAt; zero when idle
	CtxUsed, CtxMax int           // provider turn tokenUsage; 0 when unknown
	Quiet           time.Duration // own chats: time since the run's last event, non-zero only past own.QuietAfter; the run is still running
}

// An own approval is answered like a question: one Question with ID ApprovalQuestion and one pick. Claude and
// Codex offer Allow and Deny; an ACP agent offers its own options, labels as sent. Other must be empty.
const (
	ApprovalQuestion = "decision"
	Allow            = "Allow"
	Deny             = "Deny"
)

var ErrNoAnswer = errors.New("answer this in T3 (w)")

// ErrOldRemote is wrapped in "<label> runs an older tec-h. Install the new one there: older tec-h" when a remote tec-h lacks a verb.
var ErrOldRemote = errors.New("older tec-h")

// RequestReader is implemented by the local and remote backends; the UI type-asserts it, like AgentReader.
type RequestReader interface {
	Requests(ctx context.Context, threadID string) ([]Request, error)                        // pending only, oldest first
	Answer(ctx context.Context, threadID, requestID string, answers map[string]Answer) error // keyed by Question.ID
	Live(ctx context.Context, threadID string) (Live, error)
}

// RequestBatchReader reads the requests of many chats on one machine in one call (one ssh round trip on a remote).
type RequestBatchReader interface {
	RequestsMany(ctx context.Context, threadIDs []string) (map[string][]Request, error) // every id has an entry; [] when none
}

const maxRequestThreads = 200

const maxOther = 4 << 10

// requestsQuery lists a thread's pending runtime requests, each with its waiting question item when there is one,
// and the waiting secret and link items, which T3 keeps as turn items only.
const requestsQuery = `
select r.runtime_request_id, r.kind, r.created_at, coalesce(t.payload_json, '{}')
  from orchestration_v2_projection_runtime_requests r
  left join orchestration_v2_projection_turn_items t
    on t.thread_id = r.thread_id and t.type = 'user_input_request' and t.status = 'waiting'
   and CASE WHEN json_valid(t.payload_json) THEN json_extract(t.payload_json, '$.requestId') END = r.runtime_request_id
 where r.thread_id = ?1 and r.status = 'pending'
union all
select turn_item_id, type, updated_at, payload_json
  from orchestration_v2_projection_turn_items
 where thread_id = ?1 and status = 'waiting' and type in ('secret_request', 'link_request')
 order by 3`

// shortcut: no approval request is stored on either machine, so its payload shape is unknown and Detail stays ""; read the tool from it once one is seen.
var requestKinds = map[string]string{"user_input": "question", "secret_request": "secret", "link_request": "link",
	"command": "approval", "file-read": "approval", "file-change": "approval", "permission": "approval"}

type rawRequest struct {
	Questions []struct {
		ID, Header, Question string
		MultiSelect          bool
		Options              []struct{ Label, Description string }
	}
	Label, Title, Reason string
}

func (l *local) Requests(ctx context.Context, threadID string) ([]Request, error) {
	rm, err := l.RequestsMany(ctx, []string{threadID})
	return rm[threadID], err
}

func (l *local) RequestsMany(ctx context.Context, threadIDs []string) (map[string][]Request, error) {
	if len(threadIDs) > maxRequestThreads {
		return nil, fmt.Errorf("requests: more than %d chats", maxRequestThreads)
	}
	db, err := l.openDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rm := map[string][]Request{}
	for _, id := range threadIDs {
		if rm[id], err = threadRequests(ctx, db, id); err != nil {
			return nil, err
		}
	}
	return rm, nil
}

func threadRequests(ctx context.Context, db *sql.DB, threadID string) ([]Request, error) {
	rows, err := db.QueryContext(ctx, requestsQuery, threadID)
	if err != nil {
		return nil, fmt.Errorf("requests: %w", err)
	}
	defer rows.Close()
	rs := []Request{}
	for rows.Next() {
		var r Request
		var kind, created, payload string
		if err := rows.Scan(&r.ID, &kind, &created, &payload); err != nil {
			return nil, err
		}
		r.ThreadID, r.Kind = threadID, cleanText(kind)
		if k, ok := requestKinds[kind]; ok {
			r.Kind = k
		}
		r.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		var p rawRequest
		_ = json.Unmarshal([]byte(payload), &p) // a bad payload still lists the request, with no detail
		for _, q := range p.Questions {
			nq := Question{ID: q.ID, Header: cleanText(q.Header), Text: cleanText(q.Question), Multi: q.MultiSelect}
			for _, o := range q.Options {
				nq.Options = append(nq.Options, Option{cleanText(o.Label), cleanText(o.Description)})
			}
			r.Questions = append(r.Questions, nq)
		}
		switch r.Kind {
		case "secret":
			r.Detail = cleanText(p.Label) + "\n" + cleanText(p.Reason)
		case "link":
			r.Detail = cleanText(p.Title) + "\n" + cleanText(p.Reason)
		}
		rs = append(rs, r)
	}
	return rs, rows.Err()
}

// checkAnswers refuses answers that do not fit the waiting request; only Kind "question" can be answered.
func checkAnswers(rs []Request, requestID string, answers map[string]Answer) error {
	i := slices.IndexFunc(rs, func(r Request) bool { return r.ID == requestID })
	if i < 0 {
		return errors.New("this request is no longer waiting")
	}
	if rs[i].Kind != "question" || len(rs[i].Questions) == 0 {
		return ErrNoAnswer
	}
	for id, a := range answers {
		j := slices.IndexFunc(rs[i].Questions, func(q Question) bool { return q.ID == id })
		if j < 0 {
			return errors.New("answer for a question this request does not ask")
		}
		q := rs[i].Questions[j]
		if len(a.Picks) > 1 && !q.Multi {
			return fmt.Errorf("%s takes one choice", q.Header)
		}
		for _, p := range a.Picks {
			if !slices.ContainsFunc(q.Options, func(o Option) bool { return o.Label == p }) {
				return fmt.Errorf("%q is not a choice of %s", trim(p), q.Header)
			}
		}
		if len(a.Other) > maxOther {
			return errors.New("the typed answer is over 4 KiB")
		}
	}
	for _, q := range rs[i].Questions {
		if a := answers[q.ID]; len(a.Picks) == 0 && a.Other == "" {
			return fmt.Errorf("%s has no answer", q.Header)
		}
	}
	return nil
}

func (l *local) Live(ctx context.Context, threadID string) (Live, error) {
	db, err := l.openDB()
	if err != nil {
		return Live{}, err
	}
	defer db.Close()
	lv, err := live(ctx, db, threadID)
	if err != nil {
		return Live{}, fmt.Errorf("live: %w", err)
	}
	return lv, nil
}

// liveToolQuery is the chat's newest running tool item. The unary + keeps sqlite on thread_type_idx: ordering by
// thread_ordinal_idx walked every item of a long chat.
const liveToolQuery = `select type, json_extract(payload_json, '$.toolName'),
		case when type = 'command_execution' then json_extract(payload_json, '$.input') end
		from orchestration_v2_projection_turn_items
		where thread_id = ? and status = 'running' and type in ('dynamic_tool', 'command_execution') and json_valid(payload_json)
		order by +ordinal desc limit 1`

// liveLastQuery is the newest turn item update of the chat's latest run, seeking run_ordinal_idx; the whole-chat
// scan runs only when that run has no items or the chat has no run (owner Q8: active-ago reads the latest run).
const liveLastQuery = `select coalesce(
		(select max(updated_at) from orchestration_v2_projection_turn_items where run_id =
			(select run_id from orchestration_v2_projection_runs where thread_id = ?1 order by ordinal desc limit 1)),
		(select max(updated_at) from orchestration_v2_projection_turn_items where thread_id = ?1))`

// live reads the four live fields, each one indexed row (research/notes.md (f)).
func live(ctx context.Context, db *sql.DB, threadID string) (Live, error) {
	var lv Live
	var typ, name, cmd, last, start sql.NullString
	err := db.QueryRowContext(ctx, liveToolQuery, threadID).Scan(&typ, &name, &cmd)
	if err != nil && err != sql.ErrNoRows {
		return Live{}, err
	}
	switch typ.String {
	case "command_execution":
		lv.Tool = head(cleanText("Bash: "+cmd.String), 60)
	case "dynamic_tool":
		lv.Tool = head(cleanText(name.String), 60)
	}
	if err := db.QueryRowContext(ctx, liveLastQuery, threadID).Scan(&last); err != nil {
		return Live{}, err
	}
	lv.LastAct, _ = time.Parse(time.RFC3339Nano, last.String)
	err = db.QueryRowContext(ctx, `select json_extract(payload_json, '$.startedAt') from orchestration_v2_projection_runs
		where thread_id = ? and status in ('preparing', 'starting', 'running', 'waiting') and json_valid(payload_json)
		order by ordinal desc limit 1`, threadID).Scan(&start)
	if err != nil && err != sql.ErrNoRows {
		return Live{}, err
	}
	lv.RunStart, _ = time.Parse(time.RFC3339Nano, start.String)
	err = db.QueryRowContext(ctx, `select coalesce(cast(json_extract(payload_json, '$.tokenUsage.usedTokens') as integer), 0),
		cast(json_extract(payload_json, '$.tokenUsage.maxTokens') as integer)
		from orchestration_v2_projection_provider_turns
		where thread_id = ? and CASE WHEN json_valid(payload_json) THEN json_extract(payload_json, '$.tokenUsage.maxTokens') END > 0
		order by started_at desc limit 1`, threadID).Scan(&lv.CtxUsed, &lv.CtxMax)
	if err != nil && err != sql.ErrNoRows {
		return Live{}, err
	}
	return lv, nil
}
