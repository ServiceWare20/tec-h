package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestMain(m *testing.M) {
	if os.Getenv("T3C_DATA_HELPER") == "1" {
		os.Exit(RunCommand(os.Stdin, os.Stdout))
	}
	if name := os.Getenv("T3C_SENT_HELPER"); name != "" {
		sentHelper(name)
	}
	os.Exit(m.Run())
}

const settings = `{"favorites":[{"provider":"claudeAgent","model":"claude-opus-5-5"},{"provider":"off","model":"m"},{"provider":"hermes","model":"x"}],
"fallbackModelSelection":{"instanceId":"claudeAgent","model":"claude-opus-5-5"},
"providerInstances":{"off":{"enabled":false},"claudeAgent":{"enabled":true}}}`

type env struct{ home, log, sshLog string }

// setup puts the fakes first on PATH and builds a HOME with a sqlite state db.
func setup(t *testing.T) env {
	t.Helper()
	td, _ := filepath.Abs("../../testdata")
	home := t.TempDir()
	e := env{home: home, log: filepath.Join(home, "t3.log"), sshLog: filepath.Join(home, "ssh.log")}
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(td, "fake-t3")+":"+filepath.Join(td, "fake-ssh")+":"+os.Getenv("PATH"))
	t.Setenv("FAKE_T3_DIR", td)
	t.Setenv("FAKE_T3_LOG", e.log)
	t.Setenv("FAKE_SSH_LOG", e.sshLog)
	t.Setenv("T3C_DATA_HELPER", "1") // the test binary doubles as the remote `tec-h data`
	exe, _ := os.Executable()
	t.Setenv("FAKE_SSH_EXEC", exe)
	ud := filepath.Join(home, ".t3", "userdata")
	must(t, os.MkdirAll(ud, 0o755))
	must(t, os.WriteFile(filepath.Join(ud, "settings.json"), []byte(settings), 0o644))
	db, err := sql.Open("sqlite", filepath.Join(ud, "statev2.sqlite"))
	must(t, err)
	defer db.Close()
	for _, q := range []string{
		`create table projection_projects (project_id text, title text, workspace_root text, updated_at text, deleted_at text, archived_at text, pinned_at text)`,
		`insert into projection_projects values ('p1','GAMMA','/work/a','2026-12-01',null,null,null)`,
		`insert into projection_projects values ('p2','GAMMA','/work/b c','2026-12-05',null,null,null)`,
		`insert into projection_projects values ('p3','Pinned','/work/pin','2026-11-01',null,null,'2026-11-02')`,
		`insert into projection_projects values ('p4','Gone','/work/gone','2026-12-07','2026-12-08',null,null)`,
		`insert into projection_projects values ('p5','Archived','/work/arch','2026-12-07',null,'2026-12-08',null)`,
	} {
		_, err := db.Exec(q)
		must(t, err)
	}
	return e
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func machine(t *testing.T, label string) Backend {
	t.Helper()
	for _, b := range Machines(context.Background()) {
		if b.Machine().Label == label {
			return b
		}
	}
	t.Fatalf("no machine %q", label)
	return nil
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	must(t, err)
	return string(b)
}

func TestProjectsLocalOrderCountsAndDuplicateTitles(t *testing.T) {
	setup(t)
	ps, err := machine(t, LocalLabel).Projects(context.Background())
	must(t, err)
	if len(ps) != 3 {
		t.Fatalf("want 3 projects, got %+v", ps)
	}
	if ps[0].Title != "Pinned" || !ps[0].Pinned {
		t.Fatalf("pinned first: %+v", ps)
	}
	if ps[1].Path != "/work/b c" || ps[2].Path != "/work/a" || ps[1].Title != "GAMMA" || ps[2].Title != "GAMMA" {
		t.Fatalf("duplicate GAMMA titles keep distinct paths, newest first: %+v", ps)
	}
	if ps[1].ThreadCount != 2 || ps[1].LastActive.IsZero() || ps[1].LastActive.Format("2006-01-02") != "2026-12-09" {
		t.Fatalf("count and last active from thread list: %+v", ps[1])
	}
}

func TestProjectsSqliteErrorIsReturned(t *testing.T) {
	e := setup(t)
	must(t, os.Remove(filepath.Join(e.home, ".t3", "userdata", "statev2.sqlite")))
	if _, err := machine(t, LocalLabel).Projects(context.Background()); err == nil {
		t.Fatal("want sqlite error")
	}
	if _, err := os.Stat(filepath.Join(e.home, ".t3", "userdata", "statev2.sqlite")); err == nil {
		t.Fatal("opening T3's database must be read-only: a file was created")
	}
}

func TestThreadsV0111(t *testing.T) {
	setup(t)
	ts, err := machine(t, LocalLabel).Threads(context.Background(), "/work/a")
	must(t, err)
	r, w := ts[0], ts[1]
	if r.ID != "t-run" || r.Provider != "claudeMax" || r.Model != "claude-opus-5-5" || r.OpenPRs != 1 || !r.Pinned || r.LatestRunID != "run:t-run:ordinal:5" || r.Link == "" {
		t.Fatalf("running thread: %+v", r)
	}
	if !w.Settled || !IsWaiting(w) || w.PendingRequests != 0 {
		t.Fatalf("waiting thread: %+v", w)
	}
	if got := readFile(t, os.Getenv("FAKE_T3_LOG")); !strings.Contains(got, "--project\n/work/a\n--json") {
		t.Fatalf("argv: %q", got)
	}
}

func TestThreadsV019MissingFieldsAndPRCount(t *testing.T) {
	setup(t)
	t.Setenv("FAKE_T3_LIST", "thread-list-v019.json")
	ts, err := machine(t, LocalLabel).Threads(context.Background(), "/work/a")
	must(t, err)
	if len(ts) != 1 || ts[0].Pinned || ts[0].OpenPRs != 1 || ts[0].PendingRequests != 0 {
		t.Fatalf("v0.1.9 defaults, open PRs counted from pullRequests[]: %+v", ts)
	}
}

func TestShow(t *testing.T) {
	w := newWorld(t)
	w.pmsg("t-run", "m1", "user", 1, "hello", nil)
	w.pmsg("t-run", "m2", "assistant", 2, "hi\nthere", nil)
	st, err := machine(t, LocalLabel).Show(context.Background(), "t-run")
	must(t, err)
	if st.Thread.ActiveRunID != "run:t-run:ordinal:5" || len(st.Messages) != 2 || st.Messages[1].Role != "assistant" || st.Messages[1].Text != "hi\nthere" {
		t.Fatalf("%+v", st)
	}
	if got := readFile(t, os.Getenv("FAKE_T3_LOG")); !strings.Contains(got, "show\nt-run\n--json\n--messages\n50\n") {
		t.Fatalf("argv: %q", got)
	}
}

func TestSendParsesMeasuredOutputs(t *testing.T) {
	setup(t)
	for file, want := range map[string]SendResult{
		"send-started.json": {"run:thread:mcp%3A10000000-0000-4000-8000-000000000001:ordinal:3", "started", "message:mcp:client%3Abd7a571d", ""},
		"send-queued.json":  {"run:thread:mcp%3A10000000-0000-4000-8000-000000000001:ordinal:4", "queued", "message:mcp:client%3A8ee78322", ""},
		"send-v019.json":    {"run:thread:mcp%3Aabc:ordinal:2", "", "message:mcp:client%3A1", ""},
	} {
		t.Setenv("FAKE_T3_SEND", file)
		got, err := machine(t, LocalLabel).Send(context.Background(), "t1", "hi")
		must(t, err)
		if got != want {
			t.Fatalf("%s: got %+v want %+v", file, got, want)
		}
	}
}

func TestSendTextByteIdenticalOnStdin(t *testing.T) {
	e := setup(t)
	text := "say \"hi\"\n'x' $(touch /tmp/pwned) `id`\n\\n end\n"
	_, err := machine(t, LocalLabel).Send(context.Background(), "t1", text)
	must(t, err)
	if got := readFile(t, e.log+".stdin"); got != text {
		t.Fatalf("stdin %q", got)
	}
	if got := readFile(t, e.log); !strings.Contains(got, "send\nt1\n-\n--json\n") || strings.Contains(got, "--wait") || strings.Contains(got, "pwned") {
		t.Fatalf("argv: %q", got)
	}
}

func TestStart(t *testing.T) {
	e := setup(t)
	res, err := machine(t, LocalLabel).Start(context.Background(), "/work/b c", "do it", ModelChoice{"claudeMax", "claude-opus-5-5"}, nil)
	must(t, err)
	if res.ThreadID != "mcp:new-thread" || readFile(t, e.log+".stdin") != "do it" {
		t.Fatalf("start %+v", res)
	}
	got := readFile(t, e.log)
	if !strings.Contains(got, "start\n/work/b c\n-\n--provider\nclaudeMax\n--model\nclaude-opus-5-5\n--json\n") || strings.Contains(got, "--option") || strings.Contains(got, "--wait") || strings.Contains(got, "--help") {
		t.Fatalf("argv: %q", got)
	}
}

func TestT3MissingIsAnError(t *testing.T) {
	setup(t)
	t.Setenv("PATH", "/nonexistent")
	t.Setenv("HOME", t.TempDir())
	if _, err := Machines(context.Background())[0].Threads(context.Background(), "/x"); err == nil {
		t.Fatal("want error when t3 is missing")
	}
}

func TestErrorCarriesStderrTrimmedTo300(t *testing.T) {
	setup(t)
	t.Setenv("FAKE_T3_LONGERR", "1") // 2000 x's on stderr
	_, err := machine(t, LocalLabel).Threads(context.Background(), "/x")
	if err == nil || strings.Count(err.Error(), "x") != 300 {
		t.Fatalf("want exactly 300 stderr chars kept: %v", err)
	}
}

func TestPathFallbackToHomeLocalBin(t *testing.T) {
	e := setup(t)
	bin := filepath.Join(e.home, ".local", "bin")
	must(t, os.MkdirAll(bin, 0o755))
	td, _ := filepath.Abs("../../testdata")
	must(t, os.WriteFile(filepath.Join(bin, "t3"), []byte(readFile(t, filepath.Join(td, "fake-t3", "t3"))), 0o755))
	t.Setenv("PATH", "/usr/bin:/bin")
	ts, err := Machines(context.Background())[0].Threads(context.Background(), "/x")
	if err != nil || len(ts) != 2 {
		t.Fatalf("%v %v", ts, err)
	}
}

func TestFlagLikeValuesRejectedWithoutRunningT3(t *testing.T) {
	e := setup(t)
	b, ctx := machine(t, LocalLabel), context.Background()
	if _, err := b.Threads(ctx, "--base-dir=/tmp/x"); err == nil {
		t.Fatal("threads")
	}
	if _, err := b.Show(ctx, "--help"); err == nil {
		t.Fatal("show")
	}
	if _, err := b.Send(ctx, "-x", "hi"); err == nil {
		t.Fatal("send")
	}
	if _, err := b.Start(ctx, "-x", "hi", ModelChoice{"a", "b"}, nil); err == nil {
		t.Fatal("start")
	}
	if _, err := b.Start(ctx, "/work/a", "hi", ModelChoice{"-x", "b"}, nil); err == nil {
		t.Fatal("start provider")
	}
	if _, err := b.Start(ctx, "/work/a", "hi", ModelChoice{"a", "-x"}, nil); err == nil {
		t.Fatal("start model")
	}
	if got := readFile(t, e.log); strings.Contains(got, "--help") || strings.Contains(got, "base-dir") {
		t.Fatalf("t3 ran: %q", got)
	}
}

func TestMachinesEnvListFailureShownAsNoteOnLocal(t *testing.T) {
	setup(t)
	t.Setenv("FAKE_T3_ENVS", "missing-file.json")
	ms := Machines(context.Background())
	if len(ms) != 2 || ms[1].Machine().Label != LocalOwnLabel || !strings.Contains(ms[0].Machine().Note, "other machines unavailable") {
		t.Fatalf("%+v", ms[0].Machine())
	}
}

func TestRunCommandStopsAtDeadline(t *testing.T) {
	setup(t)
	t.Setenv("FAKE_T3_SLEEP", "5")
	remoteTimeout = 200 * time.Millisecond
	defer func() { remoteTimeout = 8 * time.Second }()
	var out strings.Builder
	start := time.Now()
	code := RunCommand(strings.NewReader(`{"verb":"threads","project":"/x"}`), &out)
	if code == 0 || time.Since(start) > 3*time.Second {
		t.Fatalf("code %d after %v: %s", code, time.Since(start), out.String())
	}
}

func TestIsWaiting(t *testing.T) {
	for _, c := range []struct {
		t    Thread
		want bool
	}{{Thread{Status: "waiting"}, true}, {Thread{Status: "running", PendingRequests: 1}, true}, {Thread{Status: "running"}, false}} {
		if IsWaiting(c.t) != c.want {
			t.Fatalf("%+v", c.t)
		}
	}
}

func TestMachinesLabelsAndLocalFirst(t *testing.T) {
	setup(t)
	ms := Machines(context.Background())
	if ms[0].Machine().Label != "local" || ms[0].Machine().Remote || !ms[0].Machine().Reachable {
		t.Fatalf("%+v", ms[0].Machine())
	}
	got := map[string]Machine{}
	if ms[1].Machine().Label != LocalOwnLabel || ms[1].Machine().Remote {
		t.Fatalf("this Mac's own entry follows its T3 entry: %+v", ms[1].Machine())
	}
	for _, b := range ms[2:] {
		m := b.Machine()
		if !m.Remote {
			t.Fatalf("only local is not remote: %+v", m)
		}
		got[m.Label] = m
	}
	if m := got["devbox"]; !m.Reachable || m.Note != "" {
		t.Fatalf("devbox: %+v", m)
	}
	if m := got["oldbox"]; m.Note != "T3 link expired" {
		t.Fatalf("expired link still lists the machine: %+v", m)
	}
	for _, bad := range []string{"-oProxyCommand=x", "a b", "devbox;id", "local"} {
		m, ok := got[bad]
		if !ok || m.Reachable || m.Note == "" {
			t.Fatalf("%q must be listed unreachable with a note: %+v", bad, m)
		}
	}
	if got["local"].Note != "label 'local' is reserved" {
		t.Fatalf("%+v", got["local"])
	}
}

func TestSkippedLabelNeverReachesSSH(t *testing.T) {
	e := setup(t)
	b := machine(t, "devbox;id")
	if _, err := b.Threads(context.Background(), "/x"); err == nil {
		t.Fatal("want error")
	}
	if _, err := os.Stat(e.sshLog); err == nil {
		t.Fatal("ssh was run for a rejected label")
	}
}

func TestRemoteHostileValuesArriveIntactOnStdinOnly(t *testing.T) {
	w := newWorld(t)
	e := w.e
	path := "/tmp/a b; $(touch /tmp/pwned) `x`"
	text := "q\"uote\nline2 $(id) 'z'"
	b := machine(t, "devbox")
	ts, err := b.Threads(context.Background(), path)
	must(t, err)
	if len(ts) != 2 {
		t.Fatalf("round trip through RunCommand: %+v", ts)
	}
	if got := readFile(t, e.log); !strings.Contains(got, "--project\n"+path+"\n--json") {
		t.Fatalf("path not intact on the remote t3 argv: %q", got)
	}
	_, err = b.Send(context.Background(), "t1", text)
	must(t, err)
	if got := readFile(t, e.log+".stdin"); got != text {
		t.Fatalf("text not byte-identical: %q", got)
	}
	hostile := "`touch${IFS}/tmp/pwned`;$(id)|'\"&>x"
	_, err = b.Start(context.Background(), path, text, ModelChoice{"claudeAgent", "m"}, []ModelOption{{"effort", hostile}})
	must(t, err)
	if got := readFile(t, e.log); !strings.Contains(got, "start\n"+path+"\n-\n--provider\nclaudeAgent\n--model\nm\n--option\neffort="+hostile+"\n--json\n") {
		t.Fatalf("option value not intact on the remote t3 argv: %q", got)
	}
	if got := readFile(t, e.sshLog); strings.Contains(got, "effort") || strings.Contains(got, "pwned") {
		t.Fatalf("option value reached the ssh command line: %q", got)
	}
	if _, err := os.Stat("/tmp/pwned"); err == nil {
		t.Fatal("injection ran")
	}

	// an answer and a sign-in code reach devbox's tec-h on stdin, byte-equal
	devboxConfig(t)
	f := fakeT3Server(t)
	ans := waitingQuestions(w)
	other := "$(touch /tmp/pwned) 'x'\nline2 `id`"
	other += strings.Repeat("z", maxOther-len(other))
	ans["Name it"] = Answer{Other: other}
	_, err = b.(SignInner).SignIn(context.Background(), "full-ABCD efgh-JKMN")
	must(t, err)
	if got := f.decision["decision"].(map[string]any)["code"]; got != "FULL-ABCDEFGHJKMN" {
		t.Fatalf("code on devbox: %q", got)
	}
	must(t, b.(RequestReader).Answer(context.Background(), "t1", "rq1", ans))
	sent := f.mcp[len(f.mcp)-1].body["params"].(map[string]any)["arguments"].(map[string]any)["answers"].(map[string]any)
	if sent["Name it"] != other {
		t.Fatalf("Other not byte-equal on devbox's /mcp call: %d bytes", len(fmt.Sprint(sent["Name it"])))
	}
	if got := readFile(t, e.sshLog); strings.Contains(got, "pwned") || strings.Contains(got, "ABCD") || strings.Contains(got, "line2") {
		t.Fatalf("a value reached the ssh command line: %q", got)
	}
	if _, err := os.Stat("/tmp/pwned"); err == nil {
		t.Fatal("injection ran")
	}
	// older and markers: a hostile thread id and message id are bound parameters on devbox, never argv
	w.pmsg(hostile, other, "user", 1, "a", nil)
	w.pmsg(hostile, hostile, "user", 2, "b", nil)
	page, _, err := b.(OlderReader).Older(context.Background(), hostile, Message{ID: hostile}, 50)
	must(t, err)
	if len(page) != 1 || page[0].ID != other {
		t.Fatalf("older with hostile ids: %+v", page)
	}
	_, err = b.(MarkerReader).Markers(context.Background(), hostile, time.Time{}, time.Time{})
	must(t, err)
	if got := readFile(t, e.sshLog); strings.Contains(got, "pwned") || strings.Contains(got, "IFS") {
		t.Fatalf("a value reached the ssh command line: %q", got)
	}

	// hostile Ref and Hash stay on stdin only and never reach ssh argv
	hostileRef := "--output=/tmp/pwned;$(touch /tmp/pwned)"
	hostileHash := "$(touch /tmp/pwned)`id`"
	if _, err := b.(GitReader).GitLog(context.Background(), "/work/a", hostileRef); err == nil {
		t.Fatal("hostile ref accepted over ssh")
	}
	if _, err := b.(GitReader).CommitDetail(context.Background(), "/work/a", hostileHash); err == nil {
		t.Fatal("hostile hash accepted over ssh")
	}
	if got := readFile(t, e.sshLog); strings.Contains(got, "pwned") || strings.Contains(got, "output") || strings.Contains(got, "`id`") {
		t.Fatalf("ref or hash reached the ssh command line: %q", got)
	}
	if _, err := os.Stat("/tmp/pwned"); err == nil {
		t.Fatal("injection ran")
	}
	// fake-ssh already exits 97 on any argv other than the fixed one, so reaching here proves it.
	// 9 = 5 + master's older and markers + git-stats' gitlog and commit
	if lines := strings.Count(readFile(t, e.sshLog), "\n"); lines != 9 {
		t.Fatalf("ssh calls: %d", lines)
	}
}

func TestRemoteTimeoutMarksUnreachable(t *testing.T) {
	setup(t)
	t.Setenv("FAKE_SSH_SLEEP", "5")
	remoteTimeout = 200 * time.Millisecond
	defer func() { remoteTimeout = 8 * time.Second }()
	b := machine(t, "devbox")
	start := time.Now()
	if _, err := b.Projects(context.Background()); err == nil || b.Machine().Reachable || time.Since(start) > 3*time.Second {
		t.Fatalf("%v %+v", err, b.Machine())
	}
}

func TestRemoteAppsDeepTimeout(t *testing.T) {
	// deep runs `claude mcp list` (30 s limit), so it waits 35 s; every other call keeps the 8 s limit
	if got := callTimeout(request{Verb: "apps", Deep: true}); got != 35*time.Second {
		t.Fatalf("apps deep: %v", got)
	}
	for _, r := range []request{{Verb: "apps"}, {Verb: "prs", Deep: true}, {Verb: "chatstats"}} {
		if got := callTimeout(r); got != 8*time.Second {
			t.Fatalf("%+v: %v", r, got)
		}
	}
}

func TestRemoteAllVerbs(t *testing.T) {
	w := newWorld(t)
	e := w.e
	b := machine(t, "devbox")
	ctx := context.Background()
	if ps, err := b.Projects(ctx); err != nil || len(ps) != 3 {
		t.Fatalf("projects: %v %v", ps, err)
	}
	w.pmsg("t-run", "m1", "user", 1, "hello", nil)
	w.pmsg("t-run", "m2", "assistant", 2, "hi", nil)
	if st, err := b.Show(ctx, "t-run"); err != nil || len(st.Messages) != 2 {
		t.Fatalf("show: %+v %v", st, err)
	}
	if res, err := b.Start(ctx, "/work/a", "go", ModelChoice{"claudeAgent", "m"}, nil); err != nil || res.ThreadID != "mcp:new-thread" {
		t.Fatalf("start: %+v %v", res, err)
	}

	useCatalog(t, e, "mac")
	remoteCat, err := b.Catalog(ctx)
	must(t, err)
	if localCat := catalog(t); !reflect.DeepEqual(remoteCat, localCat) || len(remoteCat.Providers) != 5 || !remoteCat.Options {
		t.Fatalf("catalog over ssh differs:\n%+v\n%+v", remoteCat, localCat)
	}
	if us, err := b.(UsageReader).Usage(ctx); err != nil || len(us) != len(remoteCat.Providers) || us[0].Instance != "codex" {
		t.Fatalf("usage: %+v %v", us, err)
	}
	haiku := ModelChoice{"claudeAgent", "claude-haiku-4-5"}
	must(t, b.StarModel(ctx, haiku, true))
	if fs := favorites(t, e); len(fs) != 12 || fs[11] != haiku {
		t.Fatalf("star on: %+v", fs)
	}
	must(t, b.StarModel(ctx, haiku, false))
	if fs := favorites(t, e); len(fs) != 11 {
		t.Fatalf("star off: %+v", fs)
	}
	if err := b.StarModel(ctx, ModelChoice{"nope", "m"}, true); err == nil {
		t.Fatal("star of an unknown provider over ssh")
	}

	codex, opts := ModelChoice{"codex", "gpt-6.2-sol"}, []ModelOption{{"reasoningEffort", "max"}, {"serviceTier", "priority"}}
	must(t, os.Remove(e.log))
	_, err = b.Start(ctx, "/work/a", "go", codex, opts)
	must(t, err)
	remoteLog := readFile(t, e.log)
	must(t, os.Remove(e.log))
	_, err = machine(t, LocalLabel).Start(ctx, "/work/a", "go", codex, opts)
	must(t, err)
	localLog := strings.TrimPrefix(readFile(t, e.log), "environment\nlist\n--json\n--\n")
	if remoteLog != localLog || !strings.Contains(remoteLog, "--option\nserviceTier=priority\n") {
		t.Fatalf("start with options over ssh:\n%q\nlocal:\n%q", remoteLog, localLog)
	}

	devboxConfig(t)
	f := fakeT3Server(t)
	ans := waitingQuestions(w)
	si := b.(SignInner)
	res, err := si.SignIn(ctx, "FULL-ABCDEFGHJKMN")
	if err != nil || !strings.HasPrefix(res.Label, "tec-h-") || res.ExpiresAt.IsZero() {
		t.Fatalf("signin: %+v %v", res, err)
	}
	must(t, b.(RequestReader).Answer(ctx, "t1", "rq1", ans))
	if c := f.mcp[len(f.mcp)-1].body; c["method"] != "tools/call" {
		t.Fatalf("answer: %v", c)
	}
	if msg, err := si.SignOut(ctx); err != nil || msg != "Signed out of T3 ("+res.Label+")" {
		t.Fatalf("signout: %q %v", msg, err)
	}

	// 6 new git-stats verbs: gitlog, commit, prs, chatstats, agentstats, apps
	gitEnv(t)
	td, _ := filepath.Abs("../../testdata")
	t.Setenv("FAKE_GH_LOG", filepath.Join(t.TempDir(), "gh.log"))
	t.Setenv("PATH", filepath.Join(td, "fake-gh")+":"+os.Getenv("PATH"))
	repo := newRepo(t)
	importCommits(t, repo, "main", 2)
	w.exec(`insert into projection_projects values ('pr','Repo',?,'2026-12-09',null,null,null)`, repo)
	w.exec(`insert into orchestration_v2_projection_threads values ('c1','pr','Chat 1','claudeAgent','full-access','default',null,'2026-12-09T00:00:00Z','2026-12-09T00:10:00Z',null,null,'{"title":"Chat 1","lineage":{"rootThreadId":"c1"},"modelSelection":{"instanceId":"claudeAgent","model":"claude-opus-5-5"}}','claudeAgent')`)
	w.exec(`insert into orchestration_v2_projection_provider_turns values ('pt1','c1','pt','n',null,1,'completed',null,null,'{"turnTokenUsage":{"inputTokens":100,"cachedInputTokens":0,"cacheCreationTokens":0,"outputTokens":20,"usageStatus":"complete","models":["claude-opus-5-5"]}}')`)
	w.exec(`insert into orchestration_v2_projection_threads values ('a1','pr','Sub 1','claudeAgent','full-access','default',null,'2026-12-09T00:01:00Z','2026-12-09T00:05:00Z',null,null,'{"title":"Sub 1","lineage":{"parentThreadId":"c1","rootThreadId":"c1"},"modelSelection":{"instanceId":"claudeAgent","model":"claude-opus-5-5"}}','claudeAgent')`)
	w.exec(`insert into orchestration_v2_projection_provider_turns values ('pt2','a1','pt','n',null,1,'completed',null,null,'{"turnTokenUsage":{"inputTokens":50,"cachedInputTokens":0,"cacheCreationTokens":0,"outputTokens":10,"usageStatus":"complete","models":["claude-opus-5-5"]}}')`)

	// c1 works on feat, which holds one commit of its own, and recorded PR a/b #3
	gitIn(t, repo, "", "checkout", "-q", "-b", "feat")
	gitIn(t, repo, "", "commit", "-q", "--allow-empty", "-m", "feature")
	gitIn(t, repo, "", "checkout", "-q", "main")
	w.exec(`update orchestration_v2_projection_threads set payload_json = json_set(payload_json, '$.branch', 'feat', '$.pullRequests',
		json('[{"repository":"a/b","number":3,"source":"created","linkedAt":"2026-12-09T00:02:00Z","snapshot":{"state":"open"}}]')) where thread_id = 'c1'`)

	gr := b.(GitReader)
	lg, err := gr.GitLog(ctx, repo, "")
	if err != nil || len(lg.Commits) != 3 || lg.Head != "main" {
		t.Fatalf("gitlog: %+v %v", lg, err)
	}
	localLg, err := machine(t, LocalLabel).(GitReader).GitLog(ctx, repo, "")
	must(t, err)
	feat := slices.IndexFunc(lg.Commits, func(c Commit) bool { return c.Subject == "feature" })
	if got, want := jsonOf(t, lg.Commits), jsonOf(t, localLg.Commits); got != want || feat < 0 || len(lg.Commits[feat].Links) != 1 || !strings.Contains(got, `"LinksMore":0`) {
		t.Fatalf("gitlog links over ssh:\n%s\nlocal:\n%s", got, want)
	}
	if got, want := jsonOf(t, lg.Branches), jsonOf(t, localLg.Branches); got != want || !strings.Contains(got, `"Name":"feat","Upstream":"",`) ||
		!strings.Contains(got, `"Base":"main","BaseGuess":true`) {
		t.Fatalf("branch bases over ssh:\n%s\nlocal:\n%s", got, want)
	}
	if pl, err := gr.PRs(ctx, repo); err != nil || !strings.Contains(jsonOf(t, pl), `"ChecksPassed":0,"ChecksFailed":0,"ChecksPending":0`) ||
		len(pl.PRs) != 1 || jsonOf(t, pl.PRs[0].Chats) != `[{"ThreadID":"c1","ThreadTitle":"Chat 1","Run":0,"Action":"opened","At":"2026-12-09T00:02:00Z","Guess":false,"Checkout":"","Agent":""}]` {
		t.Fatalf("prs chats over ssh: %+v %v", pl, err)
	}
	c2 := lg.Commits[slices.IndexFunc(lg.Commits, func(c Commit) bool { return c.Subject == "c2" })]
	det, err := gr.CommitDetail(ctx, repo, c2.Hash)
	if err != nil || det.Hash != c2.Hash || len(det.Files) != 1 {
		t.Fatalf("commit: %+v %v", det, err)
	}
	pl, err := gr.PRs(ctx, repo)
	if err != nil || pl.Source != "t3" || pl.Note != "no GitHub remote" {
		t.Fatalf("prs: %+v %v", pl, err)
	}
	sr := b.(StatsReader)
	cs, err := sr.ChatStats(ctx, repo)
	if err != nil || len(cs) != 1 || cs[0].Own.Total() != 120 || cs[0].Agents.Total() != 60 {
		t.Fatalf("chatstats: %+v %v", cs, err)
	}
	as, err := sr.AgentStats(ctx, repo)
	if err != nil || len(as) != 1 || as[0].ThreadID != "a1" || as[0].Tok.Total() != 60 {
		t.Fatalf("agentstats: %+v %v", as, err)
	}
	apps, err := b.(AppsReader).Apps(ctx, false)
	if err != nil || len(apps) == 0 {
		t.Fatalf("apps: %+v %v", apps, err)
	}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	must(t, err)
	return string(b)
}

// oldPeer makes devbox's `tec-h data` an older build that answers every call with reply.
func oldPeer(t *testing.T, reply string) {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "tec-h-r20")
	must(t, os.WriteFile(exe, []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '"+reply+"'\n"), 0o755))
	t.Setenv("FAKE_SSH_EXEC", exe)
}

func TestRemoteGitLogOldPeer(t *testing.T) {
	setup(t)
	oldPeer(t, `{"Commits":[{"Hash":"abc1234","Subject":"s","ThreadID":"t1","ThreadTitle":"Chat","RunOrdinal":2,"LinkGuess":true}],"Head":"main"}`)
	b := machine(t, "devbox")
	lg, err := b.(GitReader).GitLog(context.Background(), "/work/a", "")
	must(t, err)
	if got := lg.Commits[0].ChatLinks(); len(got) != 1 || got[0] != (ChatLink{ThreadID: "t1", ThreadTitle: "Chat", Run: 2, Guess: true}) || !b.Machine().Reachable {
		t.Fatalf("an r20 commit gives its one chat: %+v", got)
	}
}

func TestRemotePRsOldPeer(t *testing.T) {
	setup(t)
	oldPeer(t, `{"PRs":[{"Number":9,"ThreadID":"g1","ThreadTitle":"Chat"}],"Source":"gh"}`)
	b := machine(t, "devbox")
	pl, err := b.(GitReader).PRs(context.Background(), "/work/a")
	must(t, err)
	if got := pl.PRs[0].ChatLinks(); len(got) != 1 || got[0] != (ChatLink{ThreadID: "g1", ThreadTitle: "Chat", Action: "opened"}) || !b.Machine().Reachable {
		t.Fatalf("an r20 PR gives its one chat: %+v", got)
	}
}

func TestRemoteRejectsUnknownProject(t *testing.T) {
	setup(t)
	log := gitEnv(t)
	unlisted := newRepo(t)
	importCommits(t, unlisted, "main", 1)
	b := machine(t, "devbox").(GitReader)
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		fn   func() error
	}{
		{"gitlog", func() error { _, err := b.GitLog(ctx, unlisted, ""); return err }},
		{"gitlog relative", func() error { _, err := b.GitLog(ctx, "relative/path", ""); return err }},
		{"commit", func() error { _, err := b.CommitDetail(ctx, unlisted, "0123456"); return err }},
		{"prs", func() error { _, err := b.PRs(ctx, unlisted); return err }},
	} {
		if err := tc.fn(); err == nil {
			t.Fatalf("%s: unknown project accepted", tc.name)
		}
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatalf("git ran for an unlisted project:\n%s", readFile(t, log))
	}
}

func TestRemoteSSH255MarksUnreachable(t *testing.T) {
	setup(t)
	t.Setenv("FAKE_SSH_EXIT", "255")
	t.Setenv("FAKE_SSH_ERR", "ssh: connect to host devbox port 22: Connection refused")
	b := machine(t, "devbox")
	_, err := b.Projects(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Connection refused") {
		t.Fatalf("%v", err)
	}
	if m := b.Machine(); m.Reachable || !strings.Contains(m.Note, "Connection refused") {
		t.Fatalf("%+v", m)
	}
	t.Setenv("FAKE_SSH_EXIT", "")
	if _, err := b.Projects(context.Background()); err != nil || !b.Machine().Reachable {
		t.Fatalf("recovers on the next good call: %v %+v", err, b.Machine())
	}
}

func TestRemoteRemoteErrorKeepsMachineReachable(t *testing.T) {
	setup(t)
	t.Setenv("FAKE_T3_LIST", "missing-file.json")
	b := machine(t, "devbox")
	_, err := b.Threads(context.Background(), "/x")
	if err == nil || !strings.Contains(err.Error(), "missing-file.json") || !b.Machine().Reachable {
		t.Fatalf("%v %+v", err, b.Machine())
	}
}

func TestRunCommandBadInput(t *testing.T) {
	setup(t)
	for _, in := range []string{`not json`, `{"verb":"nope"}`} {
		var out strings.Builder
		if code := RunCommand(strings.NewReader(in), &out); code == 0 || !strings.Contains(out.String(), `"error"`) {
			t.Fatalf("%q -> %d %q", in, code, out.String())
		}
	}
}

// T3Path: PATH first, else ~/.local/bin/t3, found only when that file exists.
func TestT3Path(t *testing.T) {
	home, onPath := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", onPath)
	want := filepath.Join(home, ".local", "bin", "t3")
	if p, found := T3Path(); p != want || found {
		t.Fatalf("no t3: %q %v", p, found)
	}
	must(t, os.MkdirAll(filepath.Dir(want), 0o755))
	must(t, os.WriteFile(want, []byte("#!/bin/sh\n"), 0o755))
	if p, found := T3Path(); p != want || !found {
		t.Fatalf("home t3: %q %v", p, found)
	}
	must(t, os.WriteFile(filepath.Join(onPath, "t3"), []byte("#!/bin/sh\n"), 0o755))
	if p, found := T3Path(); p != filepath.Join(onPath, "t3") || !found {
		t.Fatalf("PATH t3: %q %v", p, found)
	}
}
