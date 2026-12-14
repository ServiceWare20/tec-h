package own

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTest(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// seed makes one project with one chat, one sub-agent chat, a run, two messages, a pending request and a limit.
func seed(t *testing.T, s *Store) (project, chat, child string) {
	t.Helper()
	ctx := context.Background()
	p, err := s.AddProject(ctx, "/work/app", "app")
	if err != nil {
		t.Fatal(err)
	}
	c := Chat{ProjectID: p, Title: "fix", Account: "max", Provider: "claude", Model: "opus", Status: "running"}
	if c.ID, err = s.AddChat(ctx, c); err != nil {
		t.Fatal(err)
	}
	k := Chat{ProjectID: p, ParentChatID: c.ID, Title: "sub", Account: "max", Provider: "claude"}
	if k.ID, err = s.AddChat(ctx, k); err != nil {
		t.Fatal(err)
	}
	run, err := s.StartRun(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct{ role, text string }{{"user", "hi"}, {"assistant", "hello"}} {
		if _, err := s.AddMessage(ctx, c.ID, run, m.role, m.text); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddRequest(ctx, Request{ID: "r1", ChatID: c.ID, Kind: "approval", PayloadJSON: `{"tool":"Write"}`}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutLimit(ctx, Limit{Account: "max", Window: "5h", UsedPct: 40, ResetsAt: time.Unix(2e9, 0)}); err != nil {
		t.Fatal(err)
	}
	return p, c.ID, k.ID
}

func TestStoreOpenFileModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	openTest(t, dir)
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "state.sqlite"): 0o600} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("%s mode %v, want %v", path, got, want)
		}
	}
}

// Risky: a database written by an older tec-h keeps every row when a newer one opens it.
func TestStoreMigrationKeepsRows(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	// v0 -> v1 by hand: the schema an older binary left behind, with rows in it.
	db, err := sql.Open("sqlite", dsn(filepath.Join(dir, "state.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, db, 1); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO projects(id, path, title) VALUES ('p1', '/work/app', 'app')`,
		`INSERT INTO chats(id, project_id, title, account, provider) VALUES ('c1', 'p1', 'fix', 'max', 'claude')`,
		`INSERT INTO runs(id, chat_id, status, started_at) VALUES ('u1', 'c1', 'running', 5)`,
		`INSERT INTO messages(chat_id, seq, run_id, role, text) VALUES ('c1', 1, 'u1', 'user', 'hi')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()

	s := openTest(t, dir)
	h, err := s.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.Version != len(migrations) {
		t.Fatalf("user_version %d, want %d", h.Version, len(migrations))
	}
	for table, want := range map[string]int64{"projects": 1, "chats": 1, "runs": 1, "messages": 1} {
		if h.Rows[table] != want {
			t.Errorf("%s rows %d, want %d", table, h.Rows[table], want)
		}
	}
	r, ok, err := s.LatestRun(ctx, "c1")
	if err != nil || !ok || r.ID != "u1" || !r.LastEventAt.IsZero() || r.End != (End{}) {
		t.Fatalf("LatestRun = %+v %v %v, want u1 with no last event and no end cause", r, ok, err)
	}
	// The new column is usable on the old row.
	if err := s.TouchRun(ctx, "u1", "Bash: ls", 10, 100); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := s.LatestRun(ctx, "c1"); r.LastEventAt.IsZero() || r.Tool != "Bash: ls" {
		t.Fatalf("after TouchRun %+v", r)
	}
	// Opening again is a no-op.
	s.Close()
	s = openTest(t, dir)
	if h, _ := s.Health(ctx); h.Version != len(migrations) || h.Rows["messages"] != 1 {
		t.Fatalf("reopen health %+v", h)
	}
}

func TestStoreRefusesNewerSchema(t *testing.T) {
	dir := t.TempDir()
	openTest(t, dir).Close()
	db, _ := sql.Open("sqlite", dsn(filepath.Join(dir, "state.sqlite")))
	if _, err := db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := Open(dir); err == nil {
		t.Fatal("Open accepted a schema newer than this binary")
	}
}

// Risky: readers keep working while another handle writes (WAL, busy timeout).
func TestStoreConcurrentReadWhileWriting(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	w := openTest(t, dir)
	r := openTest(t, dir)
	var mode string
	if err := r.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode %q %v, want wal", mode, err)
	}
	_, chat, _ := seed(t, w)

	const n = 200
	var wg sync.WaitGroup
	errc := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			if _, err := w.AddMessage(ctx, chat, "", "assistant", "x"); err != nil {
				errc <- err
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		last := 0
		for i := 0; i < n; i++ {
			ms, _, err := r.Messages(ctx, chat, 0, 1000)
			if err != nil {
				errc <- err
				return
			}
			if len(ms) < last {
				errc <- errors.New("reader went backwards")
				return
			}
			last = len(ms)
		}
	}()
	wg.Wait()
	close(errc)
	for err := range errc {
		t.Fatal(err)
	}
	ms, _, err := r.Messages(ctx, chat, 0, 1000)
	if err != nil || len(ms) != n+2 {
		t.Fatalf("messages %d %v, want %d", len(ms), err, n+2)
	}
	for i, m := range ms {
		if m.Seq != int64(i+1) {
			t.Fatalf("seq %d at %d: not gapless", m.Seq, i)
		}
	}
}

// Risky: a request can be answered once; a second answer is refused and leaves the first.
func TestStoreAnswerTwiceRefused(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	_, chat, _ := seed(t, s)
	if err := s.AnswerRequest(ctx, chat, "r1"); err != nil {
		t.Fatal(err)
	}
	if err := s.AnswerRequest(ctx, chat, "r1"); !errors.Is(err, ErrAnswered) {
		t.Fatalf("second answer err %v, want ErrAnswered", err)
	}
	if err := s.AnswerRequest(ctx, chat, "nope"); !errors.Is(err, ErrNoRequest) {
		t.Fatalf("unknown request err %v, want ErrNoRequest", err)
	}
	if err := s.AnswerRequest(ctx, "other-chat", "r1"); !errors.Is(err, ErrNoRequest) {
		t.Fatalf("other chat's answer err %v, want ErrNoRequest", err)
	}
	if rs, _ := s.PendingRequests(ctx, chat); len(rs) != 0 {
		t.Fatalf("pending after answer %+v", rs)
	}

	// Two answers racing: exactly one wins.
	if err := s.AddRequest(ctx, Request{ID: "r2", ChatID: chat, Kind: "question"}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	res := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); res <- s.AnswerRequest(ctx, chat, "r2") }()
	}
	wg.Wait()
	close(res)
	ok := 0
	for err := range res {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrAnswered):
			t.Fatal(err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d answers accepted, want 1", ok)
	}
}

func TestStoreQueries(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	p, chat, child := seed(t, s)

	if id, err := s.AddProject(ctx, "/work/app", "renamed"); err != nil || id != p {
		t.Fatalf("AddProject same path = %q %v, want %q", id, err, p)
	}
	ps, err := s.Projects(ctx)
	if err != nil || len(ps) != 1 || ps[0].Chats != 1 || ps[0].Title != "app" || ps[0].LastActive.IsZero() {
		t.Fatalf("Projects = %+v %v", ps, err)
	}

	cs, err := s.Chats(ctx, p)
	if err != nil || len(cs) != 1 || cs[0].ID != chat || cs[0].PendingRequests != 1 || cs[0].LatestRunID == "" || cs[0].ActiveRunID != cs[0].LatestRunID {
		t.Fatalf("Chats = %+v %v", cs, err)
	}

	ms, more, err := s.Messages(ctx, chat, 0, 1)
	if err != nil || len(ms) != 1 || ms[0].Text != "hello" || !more {
		t.Fatalf("Messages last 1 = %+v %v %v", ms, more, err)
	}
	ms, more, err = s.Messages(ctx, chat, ms[0].Seq, 5)
	if err != nil || len(ms) != 1 || ms[0].Text != "hi" || more {
		t.Fatalf("Messages before = %+v %v %v", ms, more, err)
	}

	rs, err := s.PendingRequests(ctx, chat)
	if err != nil || len(rs) != 1 || rs[0].PayloadJSON != `{"tool":"Write"}` {
		t.Fatalf("PendingRequests = %+v %v", rs, err)
	}
	many, err := s.PendingRequestsMany(ctx, []string{chat, child, "none"})
	if err != nil || len(many) != 3 || len(many[chat]) != 1 || many[child] == nil || len(many["none"]) != 0 {
		t.Fatalf("PendingRequestsMany = %+v %v", many, err)
	}

	gk := Chat{ProjectID: p, ParentChatID: child, Title: "grandchild", Account: "max", Provider: "claude"}
	if _, err := s.AddChat(ctx, gk); err != nil {
		t.Fatal(err)
	}
	tree, err := s.AgentTree(ctx, chat)
	if err != nil || len(tree) != 2 || tree[0].ID != child || tree[0].Depth != 1 || tree[1].Depth != 2 || tree[1].ParentChatID != child {
		t.Fatalf("AgentTree = %+v %v", tree, err)
	}

	run, _, _ := s.LatestRun(ctx, chat)
	if run.Status != RunRunning {
		t.Fatalf("new run status %q, want %q", run.Status, RunRunning)
	}
	if err := s.EndRun(ctx, run.ID, RunError, ErrorUsageLimit, time.Unix(2e9, 0), End{}); err != nil {
		t.Fatal(err)
	}
	run, ok, err := s.LatestRun(ctx, chat)
	if err != nil || !ok || run.Status != RunError || run.ErrorClass != ErrorUsageLimit || run.EndedAt.IsZero() || !run.ResetAt.Equal(time.Unix(2e9, 0)) {
		t.Fatalf("LatestRun after end = %+v %v %v", run, ok, err)
	}
	if cs, _ := s.Chats(ctx, p); cs[0].ActiveRunID != "" {
		t.Fatalf("ended run still active: %+v", cs[0])
	}
	if _, ok, _ := s.LatestRun(ctx, child); ok {
		t.Fatal("LatestRun for a chat with no runs reported one")
	}

	if err := s.SetChat(ctx, chat, ChatWaiting, "sess-1"); err != nil {
		t.Fatal(err)
	}
	c, err := s.ChatByID(ctx, chat)
	if err != nil || c.Status != ChatWaiting || c.NativeID != "sess-1" {
		t.Fatalf("ChatByID = %+v %v", c, err)
	}

	if err := s.PutLimit(ctx, Limit{Account: "max", Window: "5h", UsedPct: 90, ResetsAt: time.Unix(2e9, 0)}); err != nil {
		t.Fatal(err)
	}
	ls, err := s.Limits(ctx)
	if err != nil || len(ls) != 1 || ls[0].UsedPct != 90 || ls[0].SeenAt.IsZero() {
		t.Fatalf("Limits = %+v %v", ls, err)
	}

	h, err := s.Health(ctx)
	if err != nil || h.Rows["chats"] != 3 || h.Rows["requests"] != 1 || h.Rows["limits"] != 1 {
		t.Fatalf("Health = %+v %v", h, err)
	}

	if _, _, err := s.Messages(ctx, chat, 0, 0); err == nil {
		t.Fatal("Messages n=0 accepted")
	}
	for _, n := range []int{-1, -2} {
		if _, _, err := s.Messages(ctx, chat, 0, n); err == nil {
			t.Fatalf("Messages n=%d accepted", n)
		}
	}
}

// Concurrent first open of a fresh file: every opener succeeds (busy is retried, not returned).
func TestStoreConcurrentFirstOpen(t *testing.T) {
	for round := 0; round < 20; round++ {
		dir := t.TempDir()
		var wg sync.WaitGroup
		errc := make(chan error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s, err := Open(dir)
				if err == nil {
					_, err = s.Health(context.Background())
					s.Close()
				}
				errc <- err
			}()
		}
		wg.Wait()
		close(errc)
		for err := range errc {
			if err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
	}
}

// Ending a run expires the chat's pending requests: nobody can answer them any more.
func TestStoreEndRunExpiresRequests(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	_, chat, _ := seed(t, s)
	run, _, _ := s.LatestRun(ctx, chat)
	if err := s.EndRun(ctx, run.ID, RunInterrupted, "", time.Time{}, End{Reason: EndUser}); err != nil {
		t.Fatal(err)
	}
	if rs, _ := s.PendingRequests(ctx, chat); len(rs) != 0 {
		t.Fatalf("pending after run end %+v", rs)
	}
	if err := s.AnswerRequest(ctx, chat, "r1"); !errors.Is(err, ErrExpired) {
		t.Fatalf("answer of an expired request err %v, want ErrExpired", err)
	}
}

// Each run-end cause is written and read back; stderr keeps its last line, cut to 200 runes.
func TestStoreRunEndReasons(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	_, chat, _ := seed(t, s)
	long := strings.Repeat("é", 250)
	for _, c := range []struct {
		status string
		in     End
		want   End
	}{
		{RunError, End{Reason: EndChildExit, ExitCode: 2, LastStderr: "warming up\nError: auth failed\n"},
			End{Reason: EndChildExit, ExitCode: 2, LastStderr: "Error: auth failed"}},
		{RunError, End{Reason: EndChildExit, ExitCode: 1, LastStderr: "Loading...\r" + long + "\rError: auth failed\r\n"},
			End{Reason: EndChildExit, ExitCode: 1, LastStderr: "Error: auth failed"}},
		{RunError, End{Reason: EndChildExit, ExitCode: -1, Signal: "killed", LastStderr: "x\n" + long},
			End{Reason: EndChildExit, ExitCode: -1, Signal: "killed", LastStderr: strings.Repeat("é", 200)}},
		{RunInterrupted, End{Reason: EndRestart}, End{Reason: EndRestart}},
		{RunInterrupted, End{Reason: EndUser}, End{Reason: EndUser}},
		{RunError, End{Reason: EndNoResume}, End{Reason: EndNoResume}},
		{RunDone, End{}, End{}},
	} {
		id, err := s.StartRun(ctx, chat)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.EndRun(ctx, id, c.status, "", time.Time{}, c.in); err != nil {
			t.Fatal(err)
		}
		r, _, err := s.LatestRun(ctx, chat)
		if err != nil || r.ID != id || r.Status != c.status || r.End != c.want {
			t.Errorf("%+v: read back %+v %v", c.in, r, err)
		}
	}
}

// MarkStaleRestart turns every running run into interrupted/restart and leaves ended runs alone.
func TestStoreMarkStaleRestart(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	_, chat, child := seed(t, s)
	stale, _, _ := s.LatestRun(ctx, chat)
	stale2, err := s.StartRun(ctx, child)
	if err != nil {
		t.Fatal(err)
	}
	done, _ := s.StartRun(ctx, child)
	if err := s.EndRun(ctx, done, RunDone, "", time.Time{}, End{}); err != nil {
		t.Fatal(err)
	}
	n, err := s.MarkStaleRestart(ctx)
	if err != nil || n != 2 {
		t.Fatalf("MarkStaleRestart = %d %v, want 2", n, err)
	}
	if r, _, _ := s.LatestRun(ctx, chat); r.ID != stale.ID || r.Status != RunInterrupted || r.End != (End{Reason: EndRestart}) || r.EndedAt.IsZero() {
		t.Errorf("stale run %+v", r)
	}
	if rs, _ := s.PendingRequests(ctx, chat); len(rs) != 0 {
		t.Errorf("pending after restart %+v", rs)
	}
	for _, id := range []string{chat, child} {
		if c, err := s.ChatByID(ctx, id); err != nil || c.Status != ChatIdle || c.ActiveRunID != "" {
			t.Errorf("chat %s after restart %+v %v", id, c, err)
		}
	}
	var st, reason string
	s.db.QueryRow(`SELECT status, end_reason FROM runs WHERE id = ?`, stale2).Scan(&st, &reason)
	if st != RunInterrupted || reason != EndRestart {
		t.Errorf("second stale run %s %s", st, reason)
	}
	s.db.QueryRow(`SELECT status, end_reason FROM runs WHERE id = ?`, done).Scan(&st, &reason)
	if st != RunDone || reason != "" {
		t.Errorf("ended run changed: %s %q", st, reason)
	}
	if n, _ := s.MarkStaleRestart(ctx); n != 0 {
		t.Errorf("second MarkStaleRestart touched %d", n)
	}
}

// AgentTree stops at MaxAgentDepth (data.AgentMaxDepth's source) on a deeper chain.
func TestStoreAgentTreeDepthCap(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	p, root, _ := seed(t, s)
	parent := root
	for i := 0; i < MaxAgentDepth+3; i++ {
		id, err := s.AddChat(ctx, Chat{ProjectID: p, ParentChatID: parent, Provider: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		parent = id
	}
	tree, err := s.AgentTree(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if d := tree[len(tree)-1].Depth; d != MaxAgentDepth {
		t.Fatalf("deepest depth %d, want %d", d, MaxAgentDepth)
	}
}

// Every open makes the db and its -wal/-shm files 0600, also when an older copy was 0644.
func TestStoreOpenTightensModes(t *testing.T) {
	dir := t.TempDir()
	keep := openTest(t, dir) // holds the -wal and -shm files open
	if _, err := keep.AddProject(context.Background(), "/x", "x"); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(dir, "state.sqlite")
	files := []string{base, base + "-wal", base + "-shm"}
	for _, f := range files {
		if err := os.Chmod(f, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	openTest(t, dir)
	for _, f := range files {
		fi, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Errorf("%s mode %v, want 0600", f, got)
		}
	}
}

// Default homes of Claude and Codex share account "": each keeps its own window row (R3.1.E.F1).
func TestStoreLimitsPerProvider(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	for _, p := range []string{"claude", "codex", "claude"} {
		if err := s.PutLimit(ctx, Limit{Provider: p, Window: "5h", UsedPct: 10}); err != nil {
			t.Fatal(err)
		}
	}
	ls, err := s.Limits(ctx)
	if err != nil || len(ls) != 2 || ls[0].Provider != "claude" || ls[1].Provider != "codex" {
		t.Fatalf("Limits = %+v %v", ls, err)
	}
}

// Migration 4 keeps a v3 database's limit rows, with Provider "" (code-check-R31E-r2 #1).
func TestStoreMigration4KeepsLimits(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", dsn(filepath.Join(dir, "state.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, db, 3); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO limits(account, "window", used_pct, resets_at, seen_at) VALUES ('', '5h', 42.5, 2000000000000, 1000)`,
		`INSERT INTO limits(account, "window", used_pct, resets_at, seen_at) VALUES ('work', 'primary', 7, 0, 2000)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()

	s := openTest(t, dir)
	ls, err := s.Limits(ctx)
	want := []Limit{
		{Window: "5h", UsedPct: 42.5, ResetsAt: time.UnixMilli(2e12), SeenAt: time.UnixMilli(1000)},
		{Account: "work", Window: "primary", UsedPct: 7, SeenAt: time.UnixMilli(2000)},
	}
	if err != nil || len(ls) != 2 {
		t.Fatalf("Limits = %+v %v", ls, err)
	}
	for i := range want {
		if ls[i].Provider != "" || ls[i].Account != want[i].Account || ls[i].Window != want[i].Window ||
			ls[i].UsedPct != want[i].UsedPct || !ls[i].ResetsAt.Equal(want[i].ResetsAt) || !ls[i].SeenAt.Equal(want[i].SeenAt) {
			t.Errorf("row %d = %+v, want %+v", i, ls[i], want[i])
		}
	}
}

// Migration 5 (R2.WT.S): a store at user_version 4 opens, its chats get worktree and branch "", and new
// chats keep theirs through AddProjectChat, ChatByID and Chats.
func TestMigrationWorktreeColumns(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", dsn(filepath.Join(dir, "state.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, db, 4); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO projects(id, path) VALUES ('p1', '/work/app')`,
		`INSERT INTO chats(id, project_id, provider) VALUES ('c1', 'p1', 'claude')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()

	s := openTest(t, dir)
	if c, err := s.ChatByID(ctx, "c1"); err != nil || c.Provider != "claude" || c.Worktree != "" || c.Branch != "" {
		t.Fatalf("old chat = %+v %v", c, err)
	}
	c, err := s.AddProjectChat(ctx, "/work/app", "app", Chat{Provider: "claude", Worktree: "/wt/app-1/tec-h-abc123", Branch: "tec-h/abc123"})
	if err != nil || c.ProjectID != "p1" {
		t.Fatalf("AddProjectChat = %+v %v", c, err)
	}
	got, err := s.ChatByID(ctx, c.ID)
	if err != nil || got.Worktree != c.Worktree || got.Branch != c.Branch {
		t.Fatalf("ChatByID = %+v %v", got, err)
	}
	cs, err := s.Chats(ctx, "p1")
	if err != nil || len(cs) != 2 {
		t.Fatalf("Chats = %+v %v", cs, err)
	}
	for _, x := range cs {
		if x.ID == c.ID && (x.Worktree != c.Worktree || x.Branch != c.Branch) || x.ID == "c1" && (x.Worktree != "" || x.Branch != "") {
			t.Errorf("Chats row = %+v", x)
		}
	}
}

// DeleteEmptyChat removes only a chat nothing refers to.
func TestStoreDeleteEmptyChat(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	p, err := s.AddProject(ctx, t.TempDir(), "p")
	if err != nil {
		t.Fatal(err)
	}
	add := func() string {
		id, err := s.AddChat(ctx, Chat{ProjectID: p, Provider: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	withMsg, withRun, withReq, parent, empty := add(), add(), add(), add(), add()
	s.AddMessage(ctx, withMsg, "", "user", "hi")
	s.StartRun(ctx, withRun)
	s.AddRequest(ctx, Request{ID: "r", ChatID: withReq, Kind: "approval"})
	s.AddChat(ctx, Chat{ProjectID: p, ParentChatID: parent, Provider: "claude"})
	for _, id := range []string{withMsg, withRun, withReq, parent, empty} {
		if err := s.DeleteEmptyChat(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{withMsg, withRun, withReq, parent} {
		if _, err := s.ChatByID(ctx, id); err != nil {
			t.Errorf("chat with content deleted: %v", err)
		}
	}
	if _, err := s.ChatByID(ctx, empty); err == nil {
		t.Error("empty chat kept")
	}
	bare, _ := s.AddProject(ctx, t.TempDir(), "bare")
	for _, id := range []string{p, bare} {
		if err := s.DeleteEmptyProject(ctx, id); err != nil { // a project with chats is kept, not an error
			t.Fatal(err)
		}
	}
	ps, _ := s.Projects(ctx)
	if len(ps) != 1 || ps[0].ID != p {
		t.Errorf("projects after DeleteEmptyProject: %+v, want only the one with chats", ps)
	}
}

// AddProjectChat adds both rows or neither.
func TestStoreAddProjectChat(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	dir := t.TempDir()
	c, err := s.AddProjectChat(ctx, dir, "p", Chat{Provider: "claude"})
	if err != nil || c.ID == "" || c.ProjectID == "" {
		t.Fatalf("AddProjectChat: %+v, %v", c, err)
	}
	if got, err := s.ChatByID(ctx, c.ID); err != nil || got.ProjectID != c.ProjectID {
		t.Fatalf("chat %+v, %v", got, err)
	}
	// A failing chat insert (its id taken) leaves no new project behind.
	if _, err := s.AddProjectChat(ctx, t.TempDir(), "q", Chat{ID: c.ID, Provider: "claude"}); err == nil {
		t.Fatal("duplicate chat id accepted")
	}
	if ps, _ := s.Projects(ctx); len(ps) != 1 {
		t.Fatalf("failed AddProjectChat left a project: %+v", ps)
	}
}

// A refused answer reopens its request; only an answered request reopens.
func TestStoreReopenRequest(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, t.TempDir())
	_, chat, _ := seed(t, s)
	if err := s.ReopenRequest(ctx, chat, "r1"); err == nil {
		t.Fatal("a pending request reopened")
	}
	s.AnswerRequest(ctx, chat, "r1")
	if err := s.ReopenRequest(ctx, chat, "r1"); err != nil {
		t.Fatal(err)
	}
	if err := s.AnswerRequest(ctx, chat, "r1"); err != nil {
		t.Fatalf("answer after reopen: %v", err)
	}
	// Once the chat's run has ended, an answered request stays answered (nothing could take a retry).
	r, _, _ := s.LatestRun(ctx, chat)
	if err := s.EndRun(ctx, r.ID, RunError, "", time.Time{}, End{}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReopenRequest(ctx, chat, "r1"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("reopen after the run ended: %v", err)
	}
}
