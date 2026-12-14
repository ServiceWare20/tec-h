// Package own is tec-h's own runner: the chat store and the provider drivers behind `tec-h serve`.
package own

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// migrations[i] takes the schema from user_version i to i+1. Append only; never edit a shipped step.
var migrations = []string{
	`CREATE TABLE projects(
		id TEXT PRIMARY KEY, path TEXT NOT NULL UNIQUE, title TEXT NOT NULL DEFAULT '',
		pinned INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL DEFAULT 0);
	CREATE TABLE chats(
		id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id),
		parent_chat_id TEXT REFERENCES chats(id), title TEXT NOT NULL DEFAULT '',
		account TEXT NOT NULL DEFAULT '', provider TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
		native_id TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'idle',
		pinned INTEGER NOT NULL DEFAULT 0, settled INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL DEFAULT 0);
	CREATE INDEX chats_project ON chats(project_id, updated_at);
	CREATE INDEX chats_parent ON chats(parent_chat_id);
	CREATE TABLE messages(
		chat_id TEXT NOT NULL REFERENCES chats(id), seq INTEGER NOT NULL, run_id TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL, text TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(chat_id, seq));
	CREATE TABLE runs(
		id TEXT PRIMARY KEY, chat_id TEXT NOT NULL REFERENCES chats(id), status TEXT NOT NULL,
		started_at INTEGER NOT NULL DEFAULT 0, ended_at INTEGER NOT NULL DEFAULT 0,
		error_class TEXT NOT NULL DEFAULT '', reset_at INTEGER NOT NULL DEFAULT 0,
		ctx_used INTEGER NOT NULL DEFAULT 0, ctx_max INTEGER NOT NULL DEFAULT 0, tool TEXT NOT NULL DEFAULT '');
	CREATE INDEX runs_chat ON runs(chat_id, started_at);
	CREATE TABLE requests(
		id TEXT NOT NULL, chat_id TEXT NOT NULL REFERENCES chats(id), kind TEXT NOT NULL,
		payload_json TEXT NOT NULL DEFAULT '{}', status TEXT NOT NULL DEFAULT 'pending',
		created_at INTEGER NOT NULL DEFAULT 0, answered_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(chat_id, id));
	CREATE TABLE limits(
		account TEXT NOT NULL, "window" TEXT NOT NULL, used_pct REAL NOT NULL DEFAULT 0,
		resets_at INTEGER NOT NULL DEFAULT 0, seen_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(account, "window"));`,
	// The idle watchdog (R3.1.E) reads the last event time of a running turn.
	`ALTER TABLE runs ADD COLUMN last_event_at INTEGER NOT NULL DEFAULT 0;`,
	// Why a run ended when no result said so (R3.1.B3, 1E.4).
	`ALTER TABLE runs ADD COLUMN end_reason TEXT NOT NULL DEFAULT '';
	ALTER TABLE runs ADD COLUMN exit_code INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE runs ADD COLUMN signal TEXT NOT NULL DEFAULT '';
	ALTER TABLE runs ADD COLUMN last_stderr TEXT NOT NULL DEFAULT '';`,
	// Default homes of two providers share account "": the provider joins the key (R3.1.E.F1, for setup).
	`CREATE TABLE limits_new(
		provider TEXT NOT NULL DEFAULT '', account TEXT NOT NULL, "window" TEXT NOT NULL, used_pct REAL NOT NULL DEFAULT 0,
		resets_at INTEGER NOT NULL DEFAULT 0, seen_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(provider, account, "window"));
	INSERT INTO limits_new(account, "window", used_pct, resets_at, seen_at) SELECT account, "window", used_pct, resets_at, seen_at FROM limits;
	DROP TABLE limits;
	ALTER TABLE limits_new RENAME TO limits;`,
	// A chat in a git worktree: its folder and branch, "" for a chat in the project's own checkout (R2.WT.S).
	`ALTER TABLE chats ADD COLUMN worktree TEXT NOT NULL DEFAULT '';
	ALTER TABLE chats ADD COLUMN branch TEXT NOT NULL DEFAULT '';`,
}

// runs.end_reason words; "" = the run ended on its own result.
const (
	EndChildExit = "child_exit" // the CLI process exited without a run end
	EndRestart   = "restart"    // found running when serve started
	EndUser      = "user"       // the user interrupted it
	EndNoResume  = "no_resume"  // the agent cannot load the session after a restart
)

// End is the cause of a run's end, from EventRunEnd's ExitCode, Signal and Stderr. LastStderr holds the
// child's last stderr line on a child exit, and an error run's error text otherwise (its RunEnd Text, else
// the run's last EventError).
type End struct {
	Reason     string
	ExitCode   int
	Signal     string
	LastStderr string // EndRun keeps the last non-empty line, cut to 200 runes
}

var tables = []string{"projects", "chats", "messages", "runs", "requests", "limits"}

// MaxAgentDepth must equal data.AgentMaxDepth (internal/data/agents.go); data imports this package,
// so 1F defines one from the other or tests that they match.
const MaxAgentDepth = 6

var (
	ErrAnswered  = errors.New("own: request already answered")
	ErrExpired   = errors.New("own: request expired; its run ended")
	ErrNoRequest = errors.New("own: no such request")
)

// Store is the runner's sqlite database. Times are kept as unix milliseconds; 0 = unset.
type Store struct{ db *sql.DB }

type Project struct {
	ID, Path, Title string
	Pinned          bool
	CreatedAt       time.Time
	Chats           int       // top-level chats (read only)
	LastActive      time.Time // newest top-level chat update, else CreatedAt (read only)
}

type Chat struct {
	ID, ProjectID, ParentChatID string
	Title, Account, Provider    string
	Model, NativeID, Status     string
	Pinned, Settled             bool
	UpdatedAt                   time.Time
	Worktree, Branch            string // the chat's git worktree folder and branch; "" = the project's checkout
	PendingRequests             int    // read only
	LatestRunID, ActiveRunID    string // read only; ActiveRunID "" when no run is open
}

// TreeChat is one sub-agent chat under the chat AgentTree was asked about; Depth 1 = direct child.
type TreeChat struct {
	Chat
	Depth int
}

type Message struct {
	ChatID     string
	Seq        int64
	RunID      string
	Role, Text string
	CreatedAt  time.Time
}

type Run struct {
	ID, ChatID, Status   string
	StartedAt, EndedAt   time.Time
	ErrorClass           string
	ResetAt, LastEventAt time.Time
	CtxUsed, CtxMax      int
	Tool                 string
	End                  End
}

type Request struct {
	ID, ChatID, Kind, PayloadJSON, Status string
	CreatedAt, AnsweredAt                 time.Time
}

type Limit struct {
	Provider         string // set by serve from the driver that reported it; "" in rows stored before migration 4
	Account, Window  string
	UsedPct          float64
	ResetsAt, SeenAt time.Time
}

// Health is what `tec-h setup --check` prints for the store.
type Health struct {
	Path    string
	Version int
	Rows    map[string]int64
}

func dsn(path string) string {
	q := "_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate"
	return (&url.URL{Scheme: "file", Path: path, RawQuery: q}).String()
}

// Open opens (creating it 0600 in a 0700 dir) dir/state.sqlite and migrates it to the current schema.
// A database from a newer tec-h is refused, never downgraded.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "state.sqlite")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = f.Chmod(0o600) // an older or restored copy may be wider; SQLite gives -wal/-shm the db's mode
	f.Close()
	if err != nil {
		return nil, err
	}
	for _, side := range []string{path + "-wal", path + "-shm"} {
		if err := os.Chmod(side, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, err
	}
	// The switch to WAL on a fresh file does not wait on busy_timeout, so concurrent first opens retry here.
	deadline := time.Now().Add(5 * time.Second)
	for {
		err = migrate(context.Background(), db, len(migrations))
		if !isBusy(err) || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Duration(10+mrand.IntN(40)) * time.Millisecond)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("own: %s: %w", path, err)
	}
	return &Store{db}, nil
}

func isBusy(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code()&0xff == sqlite3.SQLITE_BUSY
}

func (s *Store) Close() error { return s.db.Close() }

// migrate applies one step per immediate transaction, re-reading user_version inside it,
// so two processes opening the same file never apply a step twice.
func migrate(ctx context.Context, db *sql.DB, target int) error {
	for {
		done, err := func() (bool, error) {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return false, err
			}
			defer tx.Rollback()
			var v int
			if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil {
				return false, err
			}
			if v > len(migrations) {
				return false, fmt.Errorf("schema version %d is newer than this tec-h (%d); update tec-h", v, len(migrations))
			}
			if v >= target {
				return true, nil
			}
			if _, err := tx.ExecContext(ctx, migrations[v]); err != nil {
				return false, fmt.Errorf("migration %d: %w", v+1, err)
			}
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, v+1)); err != nil {
				return false, err
			}
			return false, tx.Commit()
		}()
		if err != nil || done {
			return err
		}
	}
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func tm(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v)
}

func now() int64 { return time.Now().UnixMilli() }

// dbOrTx is *sql.DB or *sql.Tx.
type dbOrTx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// AddProject returns the id of the project at path, adding it with title when new.
func (s *Store) AddProject(ctx context.Context, path, title string) (string, error) {
	return addProject(ctx, s.db, path, title)
}

func addProject(ctx context.Context, q dbOrTx, path, title string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `INSERT INTO projects(id, path, title, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET path = excluded.path RETURNING id`, newID(), path, title, now()).Scan(&id)
	return id, err
}

// AddChat adds c (a new id when c.ID is "") and returns its id.
func (s *Store) AddChat(ctx context.Context, c Chat) (string, error) {
	return addChat(ctx, s.db, c)
}

func addChat(ctx context.Context, q dbOrTx, c Chat) (string, error) {
	if c.ID == "" {
		c.ID = newID()
	}
	if c.Status == "" {
		c.Status = ChatIdle
	}
	_, err := q.ExecContext(ctx, `INSERT INTO chats(id, project_id, parent_chat_id, title, account, provider, model,
		native_id, status, pinned, settled, updated_at, worktree, branch) VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.ProjectID, c.ParentChatID, c.Title, c.Account, c.Provider, c.Model, c.NativeID, c.Status, c.Pinned, c.Settled, now(),
		c.Worktree, c.Branch)
	return c.ID, err
}

// AddProjectChat adds c in the project at path (added with title when new) in one transaction, so a
// concurrent DeleteEmptyProject can never remove the project between the two; c comes back with both ids.
func (s *Store) AddProjectChat(ctx context.Context, path, title string, c Chat) (Chat, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return c, err
	}
	defer tx.Rollback()
	if c.ProjectID, err = addProject(ctx, tx, path, title); err != nil {
		return c, err
	}
	if c.ID, err = addChat(ctx, tx, c); err != nil {
		return c, err
	}
	return c, tx.Commit()
}

// SetChat sets the chat's status and, when nativeID is not "", its native session/thread id.
func (s *Store) SetChat(ctx context.Context, id, status, nativeID string) error {
	return one(s.db.ExecContext(ctx, `UPDATE chats SET status = ?, native_id = COALESCE(NULLIF(?, ''), native_id), updated_at = ?
		WHERE id = ?`, status, nativeID, now(), id))
}

// DeleteEmptyChat removes chat id if nothing refers to it yet (no message, run, request or sub-agent chat).
func (s *Store) DeleteEmptyChat(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM chats WHERE id = ?
		AND NOT EXISTS (SELECT 1 FROM messages WHERE chat_id = ?) AND NOT EXISTS (SELECT 1 FROM runs WHERE chat_id = ?)
		AND NOT EXISTS (SELECT 1 FROM requests WHERE chat_id = ?) AND NOT EXISTS (SELECT 1 FROM chats WHERE parent_chat_id = ?)`,
		id, id, id, id, id)
	return err
}

// DeleteEmptyProject removes project id if it has no chat.
func (s *Store) DeleteEmptyProject(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM projects WHERE id = ? AND NOT EXISTS (SELECT 1 FROM chats WHERE project_id = ?)`, id, id)
	return err
}

// MoveChat points chat id at another provider, account, model and CLI session; nativeID "" starts it fresh.
func (s *Store) MoveChat(ctx context.Context, id, provider, account, model, nativeID string) error {
	return one(s.db.ExecContext(ctx, `UPDATE chats SET provider = ?, account = ?, model = ?, native_id = ?, updated_at = ? WHERE id = ?`,
		provider, account, model, nativeID, now(), id))
}

// chatCols takes one parameter, RequestPending, at its place in the query's argument order.
const chatCols = `c.id, c.project_id, COALESCE(c.parent_chat_id, ''), c.title, c.account, c.provider, c.model, c.native_id,
	c.status, c.pinned, c.settled, c.updated_at, c.worktree, c.branch,
	(SELECT COUNT(*) FROM requests r WHERE r.chat_id = c.id AND r.status = ?),
	COALESCE((SELECT id FROM runs u WHERE u.chat_id = c.id ORDER BY u.started_at DESC, u.rowid DESC LIMIT 1), ''),
	COALESCE((SELECT id FROM runs u WHERE u.chat_id = c.id AND u.ended_at = 0 ORDER BY u.started_at DESC, u.rowid DESC LIMIT 1), '')`

func scanChat(sc interface{ Scan(...any) error }, extra ...any) (Chat, error) {
	var c Chat
	var upd int64
	err := sc.Scan(append([]any{&c.ID, &c.ProjectID, &c.ParentChatID, &c.Title, &c.Account, &c.Provider, &c.Model, &c.NativeID,
		&c.Status, &c.Pinned, &c.Settled, &upd, &c.Worktree, &c.Branch, &c.PendingRequests, &c.LatestRunID, &c.ActiveRunID}, extra...)...)
	c.UpdatedAt = tm(upd)
	return c, err
}

func (s *Store) ChatByID(ctx context.Context, id string) (Chat, error) {
	return scanChat(s.db.QueryRowContext(ctx, `SELECT `+chatCols+` FROM chats c WHERE c.id = ?`, RequestPending, id))
}

// Projects lists projects, pinned first, then most recently active.
func (s *Store) Projects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.path, p.title, p.pinned, p.created_at, COUNT(c.id),
		COALESCE(MAX(c.updated_at), p.created_at) AS last
		FROM projects p LEFT JOIN chats c ON c.project_id = p.id AND c.parent_chat_id IS NULL
		GROUP BY p.id ORDER BY p.pinned DESC, last DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ps []Project
	for rows.Next() {
		var p Project
		var created, last int64
		if err := rows.Scan(&p.ID, &p.Path, &p.Title, &p.Pinned, &created, &p.Chats, &last); err != nil {
			return nil, err
		}
		p.CreatedAt, p.LastActive = tm(created), tm(last)
		ps = append(ps, p)
	}
	return ps, rows.Err()
}

// Chats lists a project's top-level chats (sub-agents are in AgentTree), pinned first, then newest.
func (s *Store) Chats(ctx context.Context, projectID string) ([]Chat, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+chatCols+` FROM chats c
		WHERE c.project_id = ? AND c.parent_chat_id IS NULL ORDER BY c.pinned DESC, c.updated_at DESC`, RequestPending, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cs []Chat
	for rows.Next() {
		c, err := scanChat(rows)
		if err != nil {
			return nil, err
		}
		cs = append(cs, c)
	}
	return cs, rows.Err()
}

// AgentTree lists every sub-agent chat below chatID, up to MaxAgentDepth levels, shallowest first.
func (s *Store) AgentTree(ctx context.Context, chatID string) ([]TreeChat, error) {
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE t(id, depth) AS (
			SELECT id, 1 FROM chats WHERE parent_chat_id = ?
			UNION ALL SELECT k.id, t.depth + 1 FROM chats k JOIN t ON k.parent_chat_id = t.id WHERE t.depth < ?)
		SELECT `+chatCols+`, t.depth FROM t JOIN chats c ON c.id = t.id ORDER BY t.depth, c.updated_at`, chatID, MaxAgentDepth, RequestPending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TreeChat
	for rows.Next() {
		var tc TreeChat
		if tc.Chat, err = scanChat(rows, &tc.Depth); err != nil {
			return nil, err
		}
		out = append(out, tc)
	}
	return out, rows.Err()
}

// AddMessage appends a message with the chat's next seq (gapless, from 1) and returns the seq.
func (s *Store) AddMessage(ctx context.Context, chatID, runID, role, text string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	t := now()
	var seq int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO messages(chat_id, seq, run_id, role, text, created_at)
		SELECT ?, COALESCE(MAX(seq), 0) + 1, ?, ?, ?, ? FROM messages WHERE chat_id = ? RETURNING seq`,
		chatID, runID, role, text, t, chatID).Scan(&seq); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chats SET updated_at = ? WHERE id = ?`, t, chatID); err != nil {
		return 0, err
	}
	return seq, tx.Commit()
}

// Messages returns up to n messages before seq beforeSeq (0 = the newest), oldest first,
// and whether older ones are left.
func (s *Store) Messages(ctx context.Context, chatID string, beforeSeq int64, n int) ([]Message, bool, error) {
	if n < 1 {
		return nil, false, fmt.Errorf("own: messages: n %d < 1", n)
	}
	if beforeSeq <= 0 {
		beforeSeq = 1<<63 - 1
	}
	rows, err := s.db.QueryContext(ctx, `SELECT seq, run_id, role, text, created_at FROM messages
		WHERE chat_id = ? AND seq < ? ORDER BY seq DESC LIMIT ?`, chatID, beforeSeq, n+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var ms []Message
	for rows.Next() {
		m := Message{ChatID: chatID}
		var at int64
		if err := rows.Scan(&m.Seq, &m.RunID, &m.Role, &m.Text, &at); err != nil {
			return nil, false, err
		}
		m.CreatedAt = tm(at)
		ms = append(ms, m)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(ms) > n
	if more {
		ms = ms[:n]
	}
	for i, j := 0, len(ms)-1; i < j; i, j = i+1, j-1 {
		ms[i], ms[j] = ms[j], ms[i]
	}
	return ms, more, nil
}

// StartRun opens a running turn for chatID and returns its id.
func (s *Store) StartRun(ctx context.Context, chatID string) (string, error) {
	id := newID()
	_, err := s.db.ExecContext(ctx, `INSERT INTO runs(id, chat_id, status, started_at) VALUES (?, ?, ?, ?)`, id, chatID, RunRunning, now())
	return id, err
}

// TouchRun records the run's current tool ("" = idle), context use and the time of this event.
func (s *Store) TouchRun(ctx context.Context, id, tool string, ctxUsed, ctxMax int) error {
	return one(s.db.ExecContext(ctx, `UPDATE runs SET tool = ?, ctx_used = ?, ctx_max = ?, last_event_at = ? WHERE id = ?`,
		tool, ctxUsed, ctxMax, now(), id))
}

// EndRun closes the run; errorClass is "" or e.g. "usage_limit" with resetAt; end says why when no
// result did (End{} otherwise).
// The chat's pending requests become expired: the process that asked can no longer take an answer.
func (s *Store) EndRun(ctx context.Context, id, status, errorClass string, resetAt time.Time, end End) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t := now()
	if err := one(tx.ExecContext(ctx, `UPDATE runs SET status = ?, error_class = ?, reset_at = ?, ended_at = ?, last_event_at = ?, tool = '',
		end_reason = ?, exit_code = ?, signal = ?, last_stderr = ? WHERE id = ?`, status, errorClass, ms(resetAt), t, t,
		end.Reason, end.ExitCode, end.Signal, lastLine(end.LastStderr, 200), id)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE requests SET status = ?, answered_at = ?
		WHERE status = ? AND chat_id = (SELECT chat_id FROM runs WHERE id = ?)`, RequestExpired, t, RequestPending, id); err != nil {
		return err
	}
	return tx.Commit()
}

// LatestRun returns the chat's newest run; ok is false when it has none.
func (s *Store) LatestRun(ctx context.Context, chatID string) (Run, bool, error) {
	r := Run{ChatID: chatID}
	var st, en, rs, le int64
	err := s.db.QueryRowContext(ctx, `SELECT id, status, started_at, ended_at, error_class, reset_at, last_event_at, ctx_used, ctx_max, tool,
		end_reason, exit_code, signal, last_stderr
		FROM runs WHERE chat_id = ? ORDER BY started_at DESC, rowid DESC LIMIT 1`, chatID).
		Scan(&r.ID, &r.Status, &st, &en, &r.ErrorClass, &rs, &le, &r.CtxUsed, &r.CtxMax, &r.Tool,
			&r.End.Reason, &r.End.ExitCode, &r.End.Signal, &r.End.LastStderr)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, false, nil
	}
	r.StartedAt, r.EndedAt, r.ResetAt, r.LastEventAt = tm(st), tm(en), tm(rs), tm(le)
	return r, err == nil, err
}

// MarkStaleRestart ends every run still running (left by a daemon that died) as interrupted with
// end_reason restart, sets their chats idle and expires those chats' pending requests; serve calls it at
// start. It returns the count.
func (s *Store) MarkStaleRestart(ctx context.Context) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	t := now()
	if _, err := tx.ExecContext(ctx, `UPDATE requests SET status = ?, answered_at = ?
		WHERE status = ? AND chat_id IN (SELECT chat_id FROM runs WHERE status = ?)`, RequestExpired, t, RequestPending, RunRunning); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chats SET status = ?, updated_at = ?
		WHERE id IN (SELECT chat_id FROM runs WHERE status = ?)`, ChatIdle, t, RunRunning); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE runs SET status = ?, end_reason = ?, ended_at = ?, tool = '' WHERE status = ?`,
		RunInterrupted, EndRestart, t, RunRunning)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), tx.Commit()
}

// lastLine is s's last non-empty line (split on \n or \r), cut to n runes.
func lastLine(s string, n int) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexAny(s, "\r\n"); i >= 0 { // \r: a progress line redrawn in place
		s = strings.TrimSpace(s[i+1:])
	}
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return s
}

// AddRequest records a pending request; r.ID must be unique within the chat.
func (s *Store) AddRequest(ctx context.Context, r Request) error {
	if r.PayloadJSON == "" {
		r.PayloadJSON = "{}"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO requests(id, chat_id, kind, payload_json, created_at) VALUES (?, ?, ?, ?, ?)`,
		r.ID, r.ChatID, r.Kind, r.PayloadJSON, now())
	return err
}

// AnswerRequest marks a pending request answered. Call it before Driver.Answer: only the caller that gets nil
// may answer, so a request is answered once; later calls get ErrAnswered, a request whose run ended
// ErrExpired, unknown ids ErrNoRequest.
func (s *Store) AnswerRequest(ctx context.Context, chatID, id string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE requests SET status = ?, answered_at = ?
		WHERE chat_id = ? AND id = ? AND status = ?`, RequestAnswered, now(), chatID, id, RequestPending)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 1 {
		return err
	}
	var status string
	switch err := s.db.QueryRowContext(ctx, `SELECT status FROM requests WHERE chat_id = ? AND id = ?`, chatID, id).Scan(&status); {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNoRequest
	case err != nil:
		return err
	case status == RequestExpired:
		return ErrExpired
	}
	return ErrAnswered
}

// ReopenRequest makes an answered request pending again, for an answer the driver refused (nothing was sent),
// only while the chat has a running run: in SQL, so it is ordered against EndRun (a run already ended has
// no process to take a retry). sql.ErrNoRows when it did not reopen.
func (s *Store) ReopenRequest(ctx context.Context, chatID, id string) error {
	return one(s.db.ExecContext(ctx, `UPDATE requests SET status = ?, answered_at = 0 WHERE chat_id = ? AND id = ? AND status = ?
		AND EXISTS (SELECT 1 FROM runs WHERE chat_id = ? AND status = ?)`,
		RequestPending, chatID, id, RequestAnswered, chatID, RunRunning))
}

// PendingRequests lists the chat's unanswered requests, oldest first.
func (s *Store) PendingRequests(ctx context.Context, chatID string) ([]Request, error) {
	m, err := s.PendingRequestsMany(ctx, []string{chatID})
	return m[chatID], err
}

// PendingRequestsMany returns every id's unanswered requests, oldest first; each id gets an entry, [] when none.
func (s *Store) PendingRequestsMany(ctx context.Context, chatIDs []string) (map[string][]Request, error) {
	out := make(map[string][]Request, len(chatIDs))
	args := []any{RequestPending}
	for _, id := range chatIDs {
		out[id] = []Request{}
		args = append(args, id)
	}
	if len(chatIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, chat_id, kind, payload_json, status, created_at FROM requests
		WHERE status = ? AND chat_id IN (?`+strings.Repeat(", ?", len(chatIDs)-1)+`) ORDER BY created_at, rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Request
		var at int64
		if err := rows.Scan(&r.ID, &r.ChatID, &r.Kind, &r.PayloadJSON, &r.Status, &at); err != nil {
			return nil, err
		}
		r.CreatedAt = tm(at)
		out[r.ChatID] = append(out[r.ChatID], r)
	}
	return out, rows.Err()
}

// PutLimit stores the newest reading of one account's limit window; SeenAt defaults to now.
func (s *Store) PutLimit(ctx context.Context, l Limit) error {
	seen := ms(l.SeenAt)
	if seen == 0 {
		seen = now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO limits(provider, account, "window", used_pct, resets_at, seen_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(provider, account, "window") DO UPDATE SET used_pct = excluded.used_pct, resets_at = excluded.resets_at, seen_at = excluded.seen_at`,
		l.Provider, l.Account, l.Window, l.UsedPct, ms(l.ResetsAt), seen)
	return err
}

func (s *Store) Limits(ctx context.Context) ([]Limit, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT provider, account, "window", used_pct, resets_at, seen_at FROM limits ORDER BY provider, account, "window"`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ls []Limit
	for rows.Next() {
		var l Limit
		var rs, seen int64
		if err := rows.Scan(&l.Provider, &l.Account, &l.Window, &l.UsedPct, &rs, &seen); err != nil {
			return nil, err
		}
		l.ResetsAt, l.SeenAt = tm(rs), tm(seen)
		ls = append(ls, l)
	}
	return ls, rows.Err()
}

// Health reports the schema version and the row count of every table.
func (s *Store) Health(ctx context.Context) (Health, error) {
	h := Health{Rows: map[string]int64{}}
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&h.Version); err != nil {
		return h, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&h.Path); err != nil {
		return h, err
	}
	for _, t := range tables {
		var n int64
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&n); err != nil {
			return h, err
		}
		h.Rows[t] = n
	}
	return h, nil
}

// one turns an UPDATE that matched no row into sql.ErrNoRows.
func one(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 1 {
		return err
	}
	return sql.ErrNoRows
}
