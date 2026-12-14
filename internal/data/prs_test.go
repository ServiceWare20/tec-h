package data

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type prWorld struct {
	t                     *testing.T
	w                     *world
	gamma, scratch, ghLog string
	td                    string
}

// prChat is a chat of project with the PR records records (JSON objects, as T3 keeps them in the thread's payload).
func (p *prWorld) prChat(id, project, title, records string) {
	p.w.exec(`insert into orchestration_v2_projection_threads values (?,?,?,'claudeAgent','full-access','default',null,?,?,null,null,?,'claudeAgent')`,
		id, project, title, at(0), at(0), `{"title":"`+title+`","pullRequests":[`+records+`]}`)
}

// newPRWorld: project "gamma" (a repo, origin given) whose chat g1 made examplecorp20/gamma #9, and project
// "scratch" whose chat s1 made AcmexAI/acmex #12 and holds hostile and unknown repository records.
func newPRWorld(t *testing.T, origin string) *prWorld {
	t.Helper()
	w := newWorld(t)
	gitEnv(t)
	td, _ := filepath.Abs("../../testdata")
	root := t.TempDir()
	p := &prWorld{t: t, w: w, gamma: filepath.Join(root, "gamma"), scratch: filepath.Join(root, "scratch"), td: td,
		ghLog: filepath.Join(t.TempDir(), "gh.log")}
	must(t, os.Mkdir(p.gamma, 0o755))
	must(t, os.Mkdir(p.scratch, 0o755))
	gitIn(t, p.gamma, "", "init", "-q", "-b", "main")
	if origin != "" {
		gitIn(t, p.gamma, "", "remote", "add", "origin", origin)
	}
	w.exec(`insert into projection_projects values ('pg','GAMMA',?,'2026-12-09',null,null,null)`, p.gamma)
	w.exec(`insert into projection_projects values ('ps','Scratch',?,'2026-12-09',null,null,null)`, p.scratch)
	p.prChat("g1", "pg", "Rivalsee vs Acmex Product Gaps",
		`{"host":"github.com","repository":"examplecorp20/gamma","number":9,"url":"https://github.com/ExampleCorp20/GAMMA/pull/9","source":"created","snapshot":{"state":"open","title":"Gap \u001b[31mlist"}}`)
	p.prChat("s1", "ps", "Scratch PR", `{"host":"github.com","repository":"AcmexAI/acmex","number":12,"snapshot":{"state":"open"}},
		{"host":"github.com","repository":"a/b;rm","number":7,"snapshot":{"state":"open"}},{"host":"github.com","repository":"../x","number":8,"snapshot":{"state":"open"}},
		{"host":"github.com","repository":"gone/repo","number":5,"snapshot":{"state":"closed"}}`)
	repos := filepath.Join(t.TempDir(), "repos")
	must(t, os.WriteFile(repos, []byte("examplecorp20/gamma AcmexAI/Acmex\nAcmexAI/acmex AcmexAI/Acmex\n"), 0o644))
	t.Setenv("FAKE_GH_LOG", p.ghLog)
	t.Setenv("FAKE_GH_PRS", filepath.Join(td, "gh-prs.json"))
	t.Setenv("FAKE_GH_REPOS", repos)
	t.Setenv("PATH", filepath.Join(td, "fake-gh")+":"+os.Getenv("PATH"))
	return p
}

// noGh leaves only the fakes and the tools they use on PATH, so no gh is found.
func (p *prWorld) noGh() {
	p.t.Setenv("PATH", filepath.Join(p.td, "fake-git")+":"+filepath.Join(p.td, "fake-t3")+":"+fakeToolsDir(p.t))
}

// fakeToolsDir is a folder holding only the system tools the testdata fakes run (Linux keeps gh in /usr/bin,
// so /usr/bin itself cannot go on a PATH that must lack gh).
func fakeToolsDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, tool := range []string{"cat", "head", "tr", "sleep"} {
		p, err := exec.LookPath(tool)
		must(t, err)
		must(t, os.Symlink(p, filepath.Join(dir, tool)))
	}
	return dir
}

func (p *prWorld) prs(project string) PRList {
	p.t.Helper()
	return prsOn(p.t, machine(p.t, LocalLabel), project)
}

func prsOn(t *testing.T, b Backend, project string) PRList {
	t.Helper()
	l, err := b.(GitReader).PRs(context.Background(), project)
	must(t, err)
	return l
}

func (p *prWorld) ghCalls() string {
	b, _ := os.ReadFile(p.ghLog)
	return string(b)
}

func numbers(l PRList) (out []int) {
	for _, pr := range l.PRs {
		out = append(out, pr.Number)
	}
	return out
}

func TestPRMarksChat(t *testing.T) {
	p := newPRWorld(t, "git@github."+"com:AcmexAI/Acmex.git")
	l := p.prs(p.gamma)
	if l.Source != "gh" || l.Note != "" {
		t.Fatalf("source: %+v", l)
	}
	if got := numbers(l); len(got) != 5 || got[0] != 9 || got[1] != 12 || got[2] != 10 || got[3] != 8 || got[4] != 7 {
		t.Fatalf("order open, drafts after, then merged/closed by update: %v", got)
	}
	pr := l.PRs[0]
	if pr.Title != "Rivalsee vs Acmex Product Gaps" || pr.State != "open" || pr.Author != "remy" || pr.Head != "feat/gaps" || pr.Base != "dev" ||
		pr.Added != 726 || pr.Deleted != 16 || pr.Review != "CHANGES_REQUESTED" || pr.Checks != "fail" || pr.Draft ||
		pr.URL != "https://github.com/AcmexAI/Acmex/pull/9" || pr.Updated.Format("2006-01-02") != "2026-12-09" {
		t.Fatalf("fields: %+v", pr)
	}
	if pr.ThreadID != "g1" || pr.ThreadTitle != "Rivalsee vs Acmex Product Gaps" {
		t.Fatalf("#9 made by g1 under the old repo name: %+v", pr)
	}
	if pr := l.PRs[1]; pr.ThreadID != "s1" || pr.Checks != "pending" {
		t.Fatalf("#12 made by a chat of another project: %+v", pr)
	}
	if l.PRs[2].ThreadID != "" || !l.PRs[2].Draft || l.PRs[3].State != "closed" || l.PRs[4].State != "merged" || l.PRs[4].ThreadID != "" {
		t.Fatalf("unmarked rows: %+v", l.PRs[2:])
	}
	calls := p.ghCalls()
	if !strings.Contains(calls, "GH_PROMPT_DISABLED=1 GH_NO_UPDATE_NOTIFIER=1 NO_COLOR=1\npr\nlist\n--repo\nAcmexAI/Acmex\n--state\nall\n--limit\n40\n--json\n") {
		t.Fatalf("gh argv or env: %s", calls)
	}
	if t3, _ := os.ReadFile(p.w.e.log); strings.Contains(string(t3), "thread") {
		t.Fatalf("the records come from T3's database, not one `t3 thread list` per project:\n%s", t3)
	}
}

func TestPRRecordsListedChatsOnly(t *testing.T) {
	// a deleted and an archived thread never mark a PR, an agent child marks it with its chat; one malformed payload drops only itself
	p := newPRWorld(t, "git@github."+"com:AcmexAI/Acmex.git")
	rec := func(n int) string {
		return fmt.Sprintf(`{"pullRequests":[{"host":"github.com","repository":"AcmexAI/Acmex","number":%d,"snapshot":{"state":"open"}}]}`, n)
	}
	insIn := func(project, id, archived, deleted, payload string) {
		p.w.exec(`insert into orchestration_v2_projection_threads values (?,?,?,'claudeAgent','full-access','default',null,?,?,nullif(?,''),nullif(?,''),?,'claudeAgent')`,
			id, project, id, at(0), at(0), archived, deleted, payload)
	}
	ins := func(id, archived, deleted, payload string) { insIn("pg", id, archived, deleted, payload) }
	ins("deleted", "", at(1), rec(10))
	ins("archived", at(1), "", rec(8))
	ins("child", "", "", strings.Replace(rec(7), `{"pullRequests"`, `{"lineage":{"parentThreadId":"g1","rootThreadId":"g1"},"pullRequests"`, 1))
	ins("broken", "", "", `{"pullRequests":[{"number":`)
	ins("orphan", "", "", strings.Replace(rec(8), `{"pullRequests"`, `{"lineage":{"parentThreadId":"deleted","rootThreadId":"deleted"},"pullRequests"`, 1))
	// live chats in a deleted and an archived project
	p.w.exec(`insert into projection_projects values ('pdel','Gone','/work/gone-prs','2026-12-09',?,null,null)`, at(1))
	p.w.exec(`insert into projection_projects values ('parch','Old','/work/old-prs','2026-12-09',null,?,null)`, at(1))
	insIn("pdel", "in-deleted-project", "", "", rec(7))
	insIn("parch", "in-archived-project", "", "", rec(10))
	l := p.prs(p.gamma)
	for _, pr := range l.PRs {
		want := map[int]string{9: "g1", 12: "s1", 7: "g1"}[pr.Number]
		if pr.ThreadID != want {
			t.Fatalf("#%d marked %q, want %q: %+v", pr.Number, pr.ThreadID, want, l.PRs)
		}
		if pr.Number == 7 && (len(pr.Chats) != 1 || pr.Chats[0].Agent != "child" || pr.ThreadTitle != "Rivalsee vs Acmex Product Gaps") {
			t.Fatalf("#7 by g1's sub-agent: %+v", pr)
		}
	}
}

func TestPRChatsAll(t *testing.T) {
	// #9 recorded by g1 (created), h1 (agent), g1's sub-agent and a deleted chat
	setupChats := func(p *prWorld) {
		rec := func(source string, m int) string {
			return fmt.Sprintf(`{"host":"github.com","repository":"AcmexAI/Acmex","number":9,"source":%q,"linkedAt":%q,"snapshot":{"state":"open"}}`, source, at(m))
		}
		p.w.exec(`update orchestration_v2_projection_threads set payload_json = json_set(payload_json, '$.pullRequests[0].linkedAt', ?) where thread_id = 'g1'`, at(10))
		p.prChat("h1", "pg", "Helper chat", rec("agent", 20))
		p.w.exec(`insert into orchestration_v2_projection_threads values ('g1-sub','pg','Sub of g1','claudeAgent','full-access','default',null,?,?,null,null,?,'claudeAgent')`,
			at(0), at(0), `{"lineage":{"parentThreadId":"g1","rootThreadId":"g1"},"pullRequests":[`+rec("agent", 25)+`,`+rec("agent", 5)+`]}`)
		p.w.exec(`insert into orchestration_v2_projection_threads values ('gone','pg','Gone','claudeAgent','full-access','default',null,?,?,null,?,?,'claudeAgent')`,
			at(0), at(0), at(1), `{"pullRequests":[`+rec("created", 5)+`]}`)
		p.w.exec(`insert into orchestration_v2_projection_runs values ('run:g1:1','g1',1,'claudeAgent',null,'completed',?,?,?,null)`, at(0), at(40), `{"startedAt":"`+at(0)+`"}`)
	}
	// the sub-agent recorded first (twice), but its chat's entry leads; h1 follows g1 as first recorded
	want := "g1 1 opened  10\ng1 1 agent Sub of g1 5\nh1 0 agent  20\n"
	got := func(pr PR) string {
		var b strings.Builder
		for _, c := range pr.Chats {
			fmt.Fprintf(&b, "%s %d %s %s %d\n", c.ThreadID, c.Run, c.Action, c.Agent, int(c.At.Sub(t0).Minutes()))
		}
		return b.String()
	}
	for _, path := range []string{"gh", "t3"} {
		t.Run(path, func(t *testing.T) {
			p := newPRWorld(t, "git@github."+"com:AcmexAI/Acmex.git")
			if path == "t3" {
				p.noGh()
			}
			setupChats(p)
			l := p.prs(p.gamma)
			i := slices.IndexFunc(l.PRs, func(pr PR) bool { return pr.Number == 9 })
			if l.Source != path || i < 0 {
				t.Fatalf("%+v", l)
			}
			pr := l.PRs[i]
			if got(pr) != want || pr.ThreadID != "g1" || pr.ThreadTitle != "Rivalsee vs Acmex Product Gaps" || OtherChats(pr.ChatLinks()) != 1 {
				t.Fatalf("chats:\n%swant:\n%s%+v", got(pr), want, pr)
			}
		})
	}
}

func TestPRReposCacheCorrupt(t *testing.T) {
	// a repos.json of null (or junk) reads as empty and is written again after the next lookup
	for _, junk := range []string{"null", "{not json", `{"examplecorp20/gamma":null}`} {
		t.Run(junk, func(t *testing.T) { // one world each: a second newPRWorld in one test would wrap fake git in itself
			p := newPRWorld(t, "git@github."+"com:AcmexAI/Acmex.git")
			must(t, os.MkdirAll(filepath.Dir(cachePath("repos")), 0o700))
			must(t, os.WriteFile(cachePath("repos"), []byte(junk), 0o600))
			if l := p.prs(p.gamma); l.PRs[0].ThreadID != "g1" {
				t.Fatalf("#9 marked: %+v", l.PRs[0])
			}
			var disk map[string]cachedRepo
			loadCache("repos", &disk)
			if disk["examplecorp20/gamma"].Name != "AcmexAI/Acmex" {
				t.Fatalf("cache written again: %+v", disk)
			}
		})
	}
}

func TestPRReposNotCachedOnCancel(t *testing.T) {
	// a lookup cut short by the caller (tab switch, devbox's 8 s deadline) is not an answer: nothing is kept
	p := newPRWorld(t, "git@github."+"com:AcmexAI/Acmex.git")
	l := newLocal()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l.current(ctx, p.gamma, []string{"examplecorp20/gamma"})
	if _, err := os.Stat(cachePath("repos")); err == nil {
		t.Fatal("a canceled lookup was written to repos.json")
	}
	if got := l.current(context.Background(), p.gamma, []string{"examplecorp20/gamma"}); got["examplecorp20/gamma"] != "AcmexAI/Acmex" {
		t.Fatalf("a canceled lookup was kept in the session: %v", got)
	}
}

func TestPRRepoLookupsParallelAndKept(t *testing.T) {
	p := newPRWorld(t, "git@github."+"com:AcmexAI/Acmex.git")
	t.Setenv("FAKE_GH_API_SLEEP", "0.6")
	apiLog := filepath.Join(t.TempDir(), "api.log")
	t.Setenv("FAKE_GH_API_LOG", apiLog)
	origNow := now
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	now = func() time.Time { return at }
	t.Cleanup(func() { now = origNow })
	lookups := func() int {
		b, _ := os.ReadFile(apiLog)
		return strings.Count(string(b), "\n")
	}

	start := time.Now()
	if l := p.prs(p.gamma); l.PRs[0].ThreadID != "g1" {
		t.Fatalf("#9 marked: %+v", l.PRs[0])
	}
	// three repos at 0.6 s each: 1.8 s one after another
	if d := time.Since(start); lookups() != 3 || d > 1500*time.Millisecond {
		t.Fatalf("%d lookups in %v", lookups(), d)
	}
	at = at.Add(50 * time.Minute)
	if l := p.prs(p.gamma); l.PRs[0].ThreadID != "g1" || lookups() != 3 { // a new backend, as devbox's next `tec-h data`
		t.Fatalf("names kept on disk: %d lookups, %+v", lookups(), l.PRs[0])
	}
	at = at.Add(20 * time.Minute)
	if p.prs(p.gamma); lookups() != 6 {
		t.Fatalf("names older than an hour are looked up again: %d", lookups())
	}
}

func TestPRMarksTransferredRepo(t *testing.T) {
	// reverse: the origin still has the old name; gh answers with the current one
	p := newPRWorld(t, "https://github.com/ExampleCorp20/GAMMA.git")
	l := p.prs(p.gamma)
	if l.PRs[0].Number != 9 || l.PRs[0].ThreadID != "g1" {
		t.Fatalf("old-name origin, record examplecorp20/gamma: %+v", l.PRs[0])
	}
	if !strings.Contains(p.ghCalls(), "--repo\nExampleCorp20/GAMMA\n") {
		t.Fatalf("gh asked for the origin's own name: %s", p.ghCalls())
	}

	if strings.Contains(p.prs(p.gamma).Note, "by number") {
		t.Fatal("a record under the origin's own name is not a match by number")
	}
}

func TestPRMarksByNumberWithoutGh(t *testing.T) {
	// the origin has the new name, the project's chat recorded the old one, and no gh can resolve it
	p := newPRWorld(t, "git@github."+"com:AcmexAI/Acmex.git")
	p.noGh()
	l := p.prs(p.gamma)
	if l.Source != "t3" || len(l.PRs) != 2 || !strings.Contains(l.Note, "by number") {
		t.Fatalf("no gh: %+v", l)
	}
	if pr := l.PRs[1]; pr.Number != 9 || pr.ThreadID != "g1" || pr.State != "open" || pr.URL != "https://github.com/ExampleCorp20/GAMMA/pull/9" || pr.Title != cleanText("Gap \x1b[31mlist") {
		t.Fatalf("#9 from the project's own chat: %+v", pr)
	}
	if pr := l.PRs[0]; pr.Number != 12 || pr.ThreadID != "s1" {
		t.Fatalf("#12 recorded under the origin's name by another project's chat: %+v", pr)
	}
}

func TestPRRepoChecked(t *testing.T) {
	p := newPRWorld(t, "git@github."+"com:AcmexAI/Acmex.git")
	apiLog := filepath.Join(t.TempDir(), "api.log")
	t.Setenv("FAKE_GH_API_LOG", apiLog) // lookups run side by side: one line each
	b := machine(t, LocalLabel)         // the cache lives as long as the backend: the UI keeps one per session
	prsOn(t, b, p.gamma)
	prsOn(t, b, p.gamma)
	calls := p.ghCalls()
	for _, bad := range []string{"a/b;rm", "../x"} {
		if strings.Contains(calls, bad) {
			t.Fatalf("hostile repository %q reached gh:\n%s", bad, calls)
		}
	}
	api, _ := os.ReadFile(apiLog)
	if n := strings.Count(string(api), "repos/gone/repo\n"); n != 1 {
		t.Fatalf("a 404 is cached for the session: %d lookups", n)
	}
	if n := strings.Count(string(api), "repos/examplecorp20/gamma\n"); n != 1 {
		t.Fatalf("a resolved name is cached: %d lookups", n)
	}
}

func TestPRNoteByCause(t *testing.T) {
	on := " on " + thisMachine()
	for _, tc := range []struct {
		name, origin, fail, auth, note string
		noGh, ghRuns                   bool
	}{
		{name: "no GitHub origin", note: "no GitHub remote"},
		{name: "gitlab origin", origin: "https://gitlab.com/a/b.git", note: "no GitHub remote"},
		{name: "gh missing", origin: "git@github." + "com:AcmexAI/Acmex.git", noGh: true, note: "gh is not installed" + on},
		{name: "signed out", origin: "git@github." + "com:AcmexAI/Acmex.git", fail: "HTTP 401: Bad credentials", auth: "1", ghRuns: true, note: "gh is not signed in" + on},
		{name: "other", origin: "git@github." + "com:AcmexAI/Acmex.git", fail: "GraphQL: boom\nsecond line", ghRuns: true, note: "gh: GraphQL: boom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPRWorld(t, tc.origin)
			t.Setenv("FAKE_GH_FAIL", tc.fail)
			t.Setenv("FAKE_GH_AUTH", tc.auth)
			if tc.noGh {
				p.noGh()
			}
			l := p.prs(p.gamma)
			if l.Source != "t3" || !strings.HasPrefix(l.Note, tc.note) {
				t.Fatalf("note: %+v", l)
			}
			// with a GitHub origin, scratch's record of AcmexAI/acmex #12 belongs to this repo too
			want := []int{9}
			if strings.Contains(tc.origin, "github.com") {
				want = []int{12, 9}
			}
			if got := numbers(l); fmt.Sprint(got) != fmt.Sprint(want) || l.PRs[len(want)-1].ThreadID != "g1" {
				t.Fatalf("the chats' PRs: %+v", l.PRs)
			}
			if ran := strings.Contains(p.ghCalls(), "pr\nlist"); ran != tc.ghRuns {
				t.Fatalf("gh pr list ran: %v\n%s", ran, p.ghCalls())
			}
		})
	}
}

func TestPRCheckCounts(t *testing.T) {
	p := newPRWorld(t, "git@github."+"com:AcmexAI/Acmex.git")
	l := p.prs(p.gamma)
	got := map[int]string{}
	for _, pr := range l.PRs {
		got[pr.Number] = fmt.Sprint(pr.ChecksPassed, pr.ChecksFailed, pr.ChecksPending)
	}
	// #9: one failure, one success; #12: one running, one status success; #7: one success; #8 #10: none
	if want := map[int]string{7: "1 0 0", 8: "0 0 0", 9: "1 1 0", 10: "0 0 0", 12: "1 0 1"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("passed failed pending: %v, want %v", got, want)
	}
	if n := strings.Count(p.ghCalls(), "pr\nlist"); n != 1 {
		t.Fatalf("counts come from the one list call: %d", n)
	}
	run := func(status, conclusion string) checkItem { return checkItem{Status: status, Conclusion: conclusion} }
	items := []checkItem{run("COMPLETED", "SUCCESS"), run("COMPLETED", "SKIPPED"), run("COMPLETED", "NEUTRAL"), run("COMPLETED", "CANCELLED"),
		run("COMPLETED", "TIMED_OUT"), {State: "ERROR"}, {State: "EXPECTED"}, {State: "PENDING"}, run("QUEUED", "")}
	if pass, fail, pending := checkCounts(items); pass != 3 || fail != 3 || pending != 3 {
		t.Fatalf("checkCounts: %d %d %d", pass, fail, pending)
	}
}

func TestPRChecksRollup(t *testing.T) {
	run := func(status, conclusion string) checkItem { return checkItem{Status: status, Conclusion: conclusion} }
	ctxState := func(s string) checkItem { return checkItem{State: s} }
	for _, tc := range []struct {
		want  string
		items []checkItem
	}{
		{"none", nil},
		{"pass", []checkItem{run("COMPLETED", "SUCCESS"), run("COMPLETED", "SKIPPED"), run("COMPLETED", "NEUTRAL"), ctxState("SUCCESS")}},
		{"fail", []checkItem{run("COMPLETED", "SUCCESS"), run("COMPLETED", "FAILURE")}},
		{"fail", []checkItem{run("IN_PROGRESS", ""), run("COMPLETED", "TIMED_OUT")}},
		{"fail", []checkItem{ctxState("ERROR")}},
		{"pending", []checkItem{run("COMPLETED", "SUCCESS"), run("QUEUED", "")}},
		{"pending", []checkItem{ctxState("PENDING")}},
		{"pending", []checkItem{ctxState("EXPECTED")}},
		// not a pass and not running: cancelled or waiting on an action
		{"fail", []checkItem{run("COMPLETED", "CANCELLED")}},
	} {
		if got := checks(tc.items); got != tc.want {
			t.Errorf("checks(%+v) = %q, want %q", tc.items, got, tc.want)
		}
	}
}
