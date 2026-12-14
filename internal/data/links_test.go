package data

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const checkpointSchema = `create table orchestration_v2_projection_checkpoints (checkpoint_id text primary key, thread_id text not null,
scope_id text not null, run_id text, node_id text not null, parent_checkpoint_id text, ordinal_within_scope integer not null,
app_run_ordinal integer, status text not null, captured_at text not null, payload_json text not null);`

// linkWorld is a repo at dir, project "pl" in T3's database, and chats that work in it.
type linkWorld struct {
	*world
	dir string
	n   int
}

func newLinkWorld(t *testing.T) *linkWorld {
	t.Helper()
	w := newWorld(t)
	gitEnv(t)
	w.exec(checkpointSchema)
	lw := &linkWorld{world: w, dir: filepath.Join(t.TempDir(), "repo")}
	must(t, os.Mkdir(lw.dir, 0o755))
	lw.git(lw.dir, 0, "init", "-q", "-b", "main")
	lw.make(lw.dir, 0, "commit (initial): base")
	w.exec(`insert into projection_projects values ('pl','Links',?,'2026-12-09',null,null,null)`, lw.dir)
	return lw
}

// git runs the real git in dir with author and committer time t0 + m minutes, which reflog entries also take.
func (lw *linkWorld) git(dir string, m int, args ...string) string {
	lw.t.Helper()
	cmd := exec.Command(os.Getenv("FAKE_GIT_REAL"), append([]string{"-C", dir}, args...)...)
	date := fmt.Sprintf("%d +0000", t0.Unix()+int64(m)*60)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Ann", "GIT_AUTHOR_EMAIL=ann@x", "GIT_COMMITTER_NAME=Ann",
		"GIT_COMMITTER_EMAIL=ann@x", "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	out, err := cmd.CombinedOutput()
	if err != nil {
		lw.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// object makes a commit dated minute m on top of dir's HEAD, with no reflog entry (as one made in another clone).
func (lw *linkWorld) object(dir string, m int) string {
	lw.n++
	args := []string{"commit-tree", "4b825dc642cb6eb9a060e54bf8d69288fbee4904", "-m", fmt.Sprint("c", lw.n)}
	if head, err := exec.Command(os.Getenv("FAKE_GIT_REAL"), "-C", dir, "rev-parse", "-q", "--verify", "HEAD").Output(); err == nil {
		args = append(args, "-p", strings.TrimSpace(string(head)))
	}
	return lw.git(dir, m, args...)
}

// move points dir's HEAD at c with the reflog message msg at minute m.
func (lw *linkWorld) move(dir string, m int, c, msg string) {
	lw.git(dir, m, "update-ref", "-m", msg, "HEAD", c)
}

// make is a commit dated minute m whose one reflog entry, at m too, is msg; its subject is returned with it.
func (lw *linkWorld) make(dir string, m int, msg string) string {
	c := lw.object(dir, m)
	lw.move(dir, m, c, msg)
	return c
}

func (lw *linkWorld) chat(id, title, worktree, branch string) {
	lw.linkThread(id, title, worktree, branch, map[string]any{"rootThreadId": id})
}

// sub is a sub-agent thread of the top-level chat parent, stamped as T3 does with the top of its tree.
func (lw *linkWorld) sub(id, parent, title, worktree, branch string) {
	lw.linkThread(id, title, worktree, branch, map[string]any{"parentThreadId": parent, "rootThreadId": parent})
}

func (lw *linkWorld) linkThread(id, title, worktree, branch string, lineage map[string]any) {
	p, _ := json.Marshal(map[string]any{"title": title, "worktreePath": worktree, "branch": branch, "lineage": lineage})
	lw.exec(`insert into orchestration_v2_projection_threads values (?,?,?,?,?,?,null,?,?,null,null,?,?)`,
		id, "pl", title, "claudeAgent", "full-access", "default", at(0), at(0), string(p), "claudeAgent")
}

// prThread is a thread of project with PR records (JSON objects); parent "" makes it a top-level chat.
func (lw *linkWorld) prThread(id, project, parent string, records ...string) {
	lineage := `{"rootThreadId":"` + id + `"}`
	if parent != "" {
		lineage = `{"parentThreadId":"` + parent + `","rootThreadId":"` + parent + `"}`
	}
	lw.exec(`insert into orchestration_v2_projection_threads values (?,?,?,'claudeAgent','full-access','default',null,?,?,null,null,?,'claudeAgent')`,
		id, project, "title "+id, at(0), at(0), `{"title":"title `+id+`","lineage":`+lineage+`,"pullRequests":[`+strings.Join(records, ",")+`]}`)
}

// pr is a T3 PR record of repo #n merged at minute merged (no mergedAt when merged < 0), recorded at minute 0.
func pr(repo string, n, merged int) string {
	snap := `{"state":"merged"}`
	if merged >= 0 {
		snap = `{"state":"merged","mergedAt":"` + at(merged) + `"}`
	}
	return fmt.Sprintf(`{"host":"github.com","repository":%q,"number":%d,"source":"created","linkedAt":%q,"snapshot":%s}`, repo, n, at(0), snap)
}

// fetched is a commit with subject s dated minute m, brought into dir's HEAD by a fast-forward (as a merge on GitHub is).
func (lw *linkWorld) fetched(dir string, m int, s string) string {
	head := lw.git(dir, m, "rev-parse", "HEAD")
	c := lw.git(dir, m, "commit-tree", "4b825dc642cb6eb9a060e54bf8d69288fbee4904", "-p", head, "-m", s)
	lw.move(dir, m, c, "pull --ff-only: Fast-forward")
	return c
}

// runRow is a run of thread from minute start to end that ended in no checkpoint.
func (lw *linkWorld) runRow(thread string, ord, start, end int) {
	rp, _ := json.Marshal(map[string]any{"startedAt": at(start)})
	lw.exec(`insert into orchestration_v2_projection_runs values (?,?,?,'claudeAgent',null,'completed',?,?,?,null)`,
		fmt.Sprint("run:", thread, ":", ord), thread, ord, at(start), at(end), string(rp))
}

// links prints a commit's log one entry per line: chat[/agent] run action guess checkout minute.
func links(ls []ChatLink) string {
	var b strings.Builder
	for _, l := range ls {
		who := l.ThreadID
		if l.Agent != "" {
			who += "/" + l.Agent
		}
		fmt.Fprintf(&b, "%s %d %s %v %q %d\n", who, l.Run, l.Action, l.Guess, l.Checkout, int(l.At.Sub(t0).Minutes()))
	}
	return b.String()
}

// checkpoint ends run ord of thread: started at minute start, captured at cp, its commit on top of dir's HEAD.
func (lw *linkWorld) checkpoint(thread, dir string, ord, start, cp int) {
	head := lw.git(dir, cp, "rev-parse", "HEAD")
	obj := lw.git(dir, cp, "commit-tree", "4b825dc642cb6eb9a060e54bf8d69288fbee4904", "-p", head, "-m", "t3 checkpoint")
	ref := fmt.Sprintf("refs/t3/orchestration-v2/checkpoints/%s/ordinal/%d", thread, ord)
	lw.git(dir, cp, "update-ref", ref, obj)
	run := fmt.Sprintf("run:%s:%d", thread, ord)
	rp, _ := json.Marshal(map[string]any{"startedAt": at(start)})
	lw.exec(`insert into orchestration_v2_projection_runs values (?,?,?,'claudeAgent',null,'completed',?,?,?,null)`, run, thread, ord, at(start), at(cp), string(rp))
	cpp, _ := json.Marshal(map[string]any{"ref": ref})
	lw.exec(`insert into orchestration_v2_projection_checkpoints values (?,?,'scope',?,'n',null,?,?,'ready',?,?)`,
		fmt.Sprint("cp:", thread, ":", ord), thread, run, ord, ord, at(cp), string(cpp))
}

func (lw *linkWorld) log() map[string]Commit {
	lw.t.Helper()
	lg, err := gitReader(lw.t).GitLog(context.Background(), lw.dir, "")
	must(lw.t, err)
	byHash := map[string]Commit{}
	for _, c := range lg.Commits {
		byHash[c.Hash] = c
	}
	return byHash
}

func TestLinksFromCheckpoints(t *testing.T) {
	lw := newLinkWorld(t)
	lw.chat("t1", "Map Project", "", "")
	c1 := lw.make(lw.dir, 15, "commit: one")
	lw.checkpoint("t1", lw.dir, 1, 10, 20)
	c2 := lw.make(lw.dir, 32, "commit: two")
	c3 := lw.make(lw.dir, 35, "commit: three")
	lw.checkpoint("t1", lw.dir, 2, 30, 40)
	lw.checkpoint("t1", lw.dir, 3, 50, 60)

	cs := lw.log()
	if len(cs) != 4 {
		t.Fatalf("base and three commits, no checkpoint commit: %d", len(cs))
	}
	for _, h := range []string{c2, c3} {
		if c := cs[h]; c.ThreadID != "t1" || c.ThreadTitle != "Map Project" || c.RunOrdinal != 2 || c.LinkGuess {
			t.Fatalf("made in run 2: %+v", c)
		}
	}
	if c := cs[c1]; c.ThreadID != "" {
		t.Fatalf("run 1 has no checkpoint before it, so its commits stay unlinked: %+v", c)
	}
}

func TestLinksSkipCommitsBeforePrevCheckpoint(t *testing.T) {
	// a clock ahead dates `early` inside run 2's window, but HEAD already held it at run 1's checkpoint:
	// it is outside run 2's prevParent..parent range, so it stays unlinked
	lw := newLinkWorld(t)
	lw.chat("t1", "Map Project", "", "")
	early := lw.make(lw.dir, 35, "commit: early clock")
	lw.checkpoint("t1", lw.dir, 1, 10, 20)
	two := lw.make(lw.dir, 36, "commit: two")
	lw.checkpoint("t1", lw.dir, 2, 30, 40)

	cs := lw.log()
	if c := cs[two]; c.ThreadID != "t1" || c.RunOrdinal != 2 {
		t.Fatalf("made in run 2: %+v", c)
	}
	if c := cs[early]; c.ThreadID != "" {
		t.Fatalf("already reachable from run 1's checkpoint: %+v", c)
	}
}

func TestLinksFailedGitNotCached(t *testing.T) {
	// a git call that fails (a busy repo's timeout) must not keep the links empty until the next checkpoint
	lw := newLinkWorld(t)
	lw.chat("t1", "Map Project", "", "")
	lw.checkpoint("t1", lw.dir, 1, 10, 20)
	two := lw.make(lw.dir, 32, "commit: two")
	lw.checkpoint("t1", lw.dir, 2, 30, 40)
	b := gitReader(t) // one backend: its link cache lives as long as the UI's session
	log := func() Commit {
		lg, err := b.GitLog(context.Background(), lw.dir, "")
		must(t, err)
		for _, c := range lg.Commits {
			if c.Hash == two {
				return c
			}
		}
		t.Fatal("commit two not listed")
		return Commit{}
	}
	t.Setenv("FAKE_GIT_FAIL", "reflog")
	if c := log(); c.ThreadID != "" {
		t.Fatalf("no reflog, no link: %+v", c)
	}
	t.Setenv("FAKE_GIT_FAIL", "")
	if c := log(); c.ThreadID != "t1" || c.RunOrdinal != 2 {
		t.Fatalf("reflog back, same checkpoint: %+v", c)
	}
}

func TestLinksSkipPulledCommits(t *testing.T) {
	lw := newLinkWorld(t)
	linked := map[string]string{} // hash -> "thread run guess"
	var unlinked []string

	// one chat in the repo root: what a run made links, what it fetched or found does not
	lw.chat("t-pull", "Pull chat", "", "")
	lw.checkpoint("t-pull", lw.dir, 1, 99, 100)
	fetched := lw.object(lw.dir, 111) // made in a second clone during the run, brought in by a fast-forward
	lw.move(lw.dir, 112, fetched, "pull --ff-only: Fast-forward")
	old := lw.object(lw.dir, 105) // dated before the run
	lw.move(lw.dir, 113, old, "commit: old")
	own := lw.make(lw.dir, 115, "commit: own")
	pick := lw.make(lw.dir, 116, "rebase (pick): own")
	unlinked = append(unlinked, fetched, old)
	linked[own], linked[pick] = "t-pull 2 false", "t-pull 2 false"
	for i, msg := range []string{"pull --rebase --autostash (pick): a", "pull -q --rebase --autostash (pick): b", "pull (pick): c",
		"pull: Merge made by the 'ort' strategy.", "rebase (continue): d", "rebase -i (squash): e", "rebase -i (reword): f",
		"pull --ff-only: Fast-forward", "pull --rebase (finish): refs/heads/main onto 1234"} {
		c := lw.make(lw.dir, 117+i, msg)
		if strings.HasPrefix(msg, "pull --ff-only") || strings.Contains(msg, "(finish)") {
			unlinked = append(unlinked, c)
		} else {
			linked[c] = "t-pull 2 false"
		}
	}
	lw.checkpoint("t-pull", lw.dir, 2, 110, 140)

	// two chats at once, one in a worktree: the commit links to the one whose checkout made it
	wt := filepath.Join(filepath.Dir(lw.dir), "wt")
	lw.git(lw.dir, 200, "worktree", "add", "-q", "-b", "side", wt)
	lw.chat("t-root", "Root chat", "", "")
	lw.chat("t-wt", "Worktree chat", wt, "side")
	lw.checkpoint("t-root", lw.dir, 1, 200, 201)
	lw.checkpoint("t-wt", wt, 1, 200, 201)
	x := lw.make(wt, 215, "commit: x")
	lw.move(lw.dir, 216, x, "merge side: Fast-forward")
	lw.checkpoint("t-root", lw.dir, 2, 210, 230)
	lw.checkpoint("t-wt", wt, 2, 210, 230)
	linked[x] = "t-wt 2 false"

	// made in a worktree that was then removed, with its branch: its reflog is gone
	lw.chat("t-gone", "Gone chat", "", "")
	lw.checkpoint("t-gone", lw.dir, 1, 399, 400)
	wt2 := filepath.Join(filepath.Dir(lw.dir), "wt2")
	lw.git(lw.dir, 405, "worktree", "add", "-q", "-b", "tmp", wt2)
	z := lw.make(wt2, 415, "commit: z")
	lw.move(lw.dir, 416, z, "merge tmp: Fast-forward")
	lw.git(lw.dir, 417, "worktree", "remove", "--force", wt2)
	lw.git(lw.dir, 417, "branch", "-q", "-D", "tmp")
	lw.checkpoint("t-gone", lw.dir, 2, 410, 440)
	unlinked = append(unlinked, z)

	cs := lw.log()
	for h, want := range linked {
		c := cs[h]
		if got := fmt.Sprint(c.ThreadID, " ", c.RunOrdinal, " ", c.LinkGuess); got != want {
			t.Errorf("%s %q: linked %q, want %q", h[:7], c.Subject, got, want)
		}
	}
	for _, h := range unlinked {
		if c := cs[h]; c.ThreadID != "" || c.Hash == "" {
			t.Errorf("%s %q: want listed and unlinked, got %+v", h[:7], c.Subject, c)
		}
	}
}

func TestLinksBranchFallbackAndBranchChats(t *testing.T) {
	lw := newLinkWorld(t)
	lw.chat("t-feat", "Feature chat", "", "feat/x")
	lw.chat("t-main", "Main chat", "", "main")
	wt := filepath.Join(filepath.Dir(lw.dir), "wt")
	lw.git(lw.dir, 1, "worktree", "add", "-q", "-b", "side", wt)
	lw.chat("t-wt", "Worktree chat", wt, "")
	lw.git(lw.dir, 2, "branch", "feat/x")
	lw.git(wt, 3, "checkout", "-q", "feat/x")
	onFeat := lw.make(wt, 4, "commit: feature work")
	onFeatLater := lw.make(wt, 7, "commit: more feature work")
	lw.git(wt, 8, "checkout", "-q", "side")
	onMain := lw.make(lw.dir, 6, "commit: main work")
	// t-feat's runs: 1 ends before both commits, 3's window holds onFeat, 4 starts after onFeatLater
	for _, r := range [][3]int{{1, 0, 1}, {3, 3, 4}, {4, 10, 12}} {
		rp, _ := json.Marshal(map[string]any{"startedAt": at(r[1])})
		lw.exec(`insert into orchestration_v2_projection_runs values (?,'t-feat',?,'claudeAgent',null,'completed',?,?,?,null)`,
			fmt.Sprint("run:t-feat:", r[0]), r[0], at(r[1]), at(r[2]), string(rp))
	}

	lg, err := gitReader(t).GitLog(context.Background(), lw.dir, "")
	must(t, err)
	for _, c := range lg.Commits {
		switch c.Hash {
		case onFeat:
			if c.ThreadID != "t-feat" || c.ThreadTitle != "Feature chat" || c.RunOrdinal != 3 || c.LinkGuess {
				t.Fatalf("a commit only on the branch one chat names, in the run whose window holds it: %+v", c)
			}
		case onFeatLater:
			if c.ThreadID != "t-feat" || c.RunOrdinal != 3 || c.LinkGuess {
				t.Fatalf("between runs: the chat's last run started before it: %+v", c)
			}
		case onMain:
			if c.ThreadID != "" {
				t.Fatalf("main is never a fallback link: %+v", c)
			}
		}
	}
	for _, b := range lg.Branches {
		want := map[string]string{"feat/x": "t-feat", "side": "t-wt", "main": ""}[b.Name]
		if b.ThreadID != want {
			t.Fatalf("branch %s chat %q, want %q", b.Name, b.ThreadID, want)
		}
	}
}

// BenchmarkBranchLinksWorktrees is a Gull-sized repo (S5 L7): 240 local branches and 300 chats, each in a worktree
// folder under a symlinked parent, none matching, so every branch is compared with every chat.
func BenchmarkBranchLinksWorktrees(b *testing.B) {
	dir := b.TempDir()
	must(b, os.Mkdir(filepath.Join(dir, "real"), 0o755))
	must(b, os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link")))
	chats := map[string]chatRef{}
	for i := range 300 {
		wt := filepath.Join(dir, "link", fmt.Sprint("chat", i))
		must(b, os.Mkdir(wt, 0o755))
		id := fmt.Sprint("t", i)
		chats[id] = chatRef{id: id, top: id, worktree: wt}
	}
	var lg GitLog
	for i := range 240 {
		wt := filepath.Join(dir, "real", fmt.Sprint("branch", i))
		must(b, os.Mkdir(wt, 0o755))
		lg.Branches = append(lg.Branches, Branch{Name: fmt.Sprint("b", i), Worktree: wt})
	}
	for b.Loop() {
		branchLinks(&lg, chats, nil, dir)
	}
}

func TestLinksTieListsBoth(t *testing.T) {
	// two chats in the repo root, both with no worktreePath: both are listed as guesses, the later-started first
	lw := newLinkWorld(t)
	lw.chat("t-a", "First chat", "", "")
	lw.chat("t-b", "Second chat", "", "")
	lw.checkpoint("t-a", lw.dir, 1, 0, 1)
	lw.checkpoint("t-b", lw.dir, 1, 0, 1)
	y := lw.make(lw.dir, 25, "commit: y")
	lw.checkpoint("t-a", lw.dir, 2, 10, 40)
	lw.checkpoint("t-b", lw.dir, 2, 20, 40)

	c := lw.log()[y]
	if got, want := links(c.Links), "t-b 2 made true \"repo root\" 25\nt-a 2 made true \"repo root\" 25\n"; got != want {
		t.Fatalf("links:\n%swant:\n%s", got, want)
	}
	if c.ThreadID != "t-b" || c.ThreadTitle != "Second chat" || c.RunOrdinal != 2 || !c.LinkGuess || c.LinksMore != 0 {
		t.Fatalf("old fields are Links[0]: %+v", c)
	}
	if n := OtherChats(c.ChatLinks()); n != 1 {
		t.Fatalf("+N: %d", n)
	}
}

func TestLinksOneRunCheckoutDecidesGuess(t *testing.T) {
	// one run qualifies: made in its own checkout it is sure; made in another checkout it is a guess (plan 2.X.b)
	lw := newLinkWorld(t)
	x, y := filepath.Join(filepath.Dir(lw.dir), "x"), filepath.Join(filepath.Dir(lw.dir), "y")
	lw.git(lw.dir, 1, "worktree", "add", "-q", "-b", "bx", x)
	lw.git(lw.dir, 1, "worktree", "add", "-q", "--detach", y)
	lw.chat("t-a", "Chat A", x, "bx")
	lw.checkpoint("t-a", x, 1, 1, 2)
	own := lw.make(x, 15, "commit: in x")
	lw.git(y, 16, "checkout", "-q", "--detach", own)
	other := lw.make(y, 17, "commit: in y")
	lw.move(x, 18, other, "merge y: Fast-forward") // x only brings it in
	lw.checkpoint("t-a", x, 2, 10, 30)

	cs := lw.log()
	if got, want := links(cs[own].Links), "t-a 2 made false \"x\" 15\n"; got != want {
		t.Errorf("made in the run's checkout:\n%swant:\n%s", got, want)
	}
	if got, want := links(cs[other].Links), "t-a 2 made true \"y\" 17\n"; got != want {
		t.Errorf("made in another checkout:\n%swant:\n%s", got, want)
	}
}

func TestLinksActions(t *testing.T) {
	for _, tc := range [][2]string{
		{"commit: x", "made"},
		{"commit (initial): x", "made"},
		{"commit (amend): x", "amended"},
		{"commit (merge): Merge feat", "merged"},
		{"merge feat: Merge made by the 'ort' strategy.", "merged"},
		{"pull: Merge made by the 'ort' strategy.", "merged"},
		{"pull origin main: Merge made by the 'ort' strategy.", "merged"},
		{"cherry-pick: x", "cherry-picked"},
		{"commit (cherry-pick): x", "cherry-picked"},
		{"rebase (pick): x", "rebased"},
		{"rebase -i (squash): x", "rebased"},
		{"pull --rebase (pick): x", "rebased"},
	} {
		subject, want := tc[0], tc[1]
		if !creatingRe.MatchString(subject) {
			t.Fatalf("%q is not a creating entry", subject)
		}
		if got := action(subject); got != want {
			t.Errorf("action(%q) = %q, want %q", subject, got, want)
		}
	}
}

func TestLinksAllRuns(t *testing.T) {
	lw := newLinkWorld(t)
	x, y := filepath.Join(filepath.Dir(lw.dir), "x"), filepath.Join(filepath.Dir(lw.dir), "y")
	lw.git(lw.dir, 1, "worktree", "add", "-q", "-b", "bx", x)
	lw.git(lw.dir, 1, "worktree", "add", "-q", "-b", "by", y)
	lw.chat("t-a", "Chat A", x, "bx")
	lw.chat("t-b", "Chat B", y, "by")
	lw.checkpoint("t-a", x, 1, 1, 2)
	lw.checkpoint("t-b", y, 1, 1, 2)
	h := lw.make(x, 15, "commit: a")
	lw.move(y, 16, h, "merge bx: Fast-forward") // B only brings it in
	lw.checkpoint("t-a", x, 2, 10, 30)
	lw.checkpoint("t-b", y, 2, 10, 30)

	if got, want := links(lw.log()[h].Links), "t-a 2 made false \"x\" 15\n"; got != want {
		t.Fatalf("a fast-forward is not a link:\n%swant:\n%s", got, want)
	}
	f, err := os.OpenFile(filepath.Join(lw.dir, ".git", "worktrees", "y", "logs", "HEAD"), os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, err = fmt.Fprintf(f, "%s %s Ann <ann@x> %d +0000\trebase (pick): a\n", h, h, t0.Unix()+17*60)
	must(t, err)
	must(t, f.Close())
	if got, want := links(lw.log()[h].Links), "t-a 2 made false \"x\" 15\nt-b 2 rebased false \"y\" 17\n"; got != want {
		t.Fatalf("each checkout's creating entry names its own chat:\n%swant:\n%s", got, want)
	}
}

func TestLinksSubAgentRun(t *testing.T) {
	lw := newLinkWorld(t)
	// the sub-agent's own runs are 1 and 2; the chat's run at minute 25 is 5
	lw.chat("t-a", "Chat A", "", "")
	lw.runRow("t-a", 4, 0, 5)
	lw.runRow("t-a", 5, 10, 50)
	lw.sub("s-1", "t-a", "Engineer\x1b[2J one", "", "")
	lw.checkpoint("s-1", lw.dir, 1, 11, 12)
	h := lw.make(lw.dir, 25, "commit: by the agent")
	lw.checkpoint("s-1", lw.dir, 2, 20, 30)

	c := lw.log()[h]
	if got, want := links(c.Links), "t-a/Engineer [2J one 5 made false \"repo root\" 25\n"; got != want {
		t.Fatalf("the top-level chat, the agent named, the chat's run:\n%swant:\n%s", got, want)
	}
	if c.ThreadID != "t-a" || c.ThreadTitle != "Chat A" || c.Links[0].ThreadTitle != "Chat A" {
		t.Fatalf("old fields name the top-level chat: %+v", c)
	}
}

func TestLinksCap(t *testing.T) {
	for _, tc := range []struct {
		name    string
		chatB   bool
		other   int
		hasChat string
	}{{"one chat", false, 0, "t-a"}, {"two chats", true, 1, "t-b"}} {
		t.Run(tc.name, func(t *testing.T) {
			// 10 runs in one checkout qualify; t-b's run started first, so it sorts last
			lw := newLinkWorld(t)
			lw.chat("t-a", "Chat A", "", "")
			var threads []string
			if tc.chatB {
				lw.chat("t-b", "Chat B", "", "")
				threads = append(threads, "t-b")
			}
			for i := len(threads); i < 10; i++ {
				id := fmt.Sprint("s-", i)
				lw.sub(id, "t-a", "agent "+id, "", "")
				threads = append(threads, id)
			}
			for _, th := range threads {
				lw.checkpoint(th, lw.dir, 1, 0, 1)
			}
			h := lw.make(lw.dir, 25, "commit: busy")
			for i, th := range threads {
				lw.checkpoint(th, lw.dir, 2, 10+i, 40)
			}

			c := lw.log()[h]
			if len(c.Links) != 8 || c.LinksMore != 2 {
				t.Fatalf("8 entries and 2 more: %d %d\n%s", len(c.Links), c.LinksMore, links(c.Links))
			}
			if !slices.ContainsFunc(c.Links, func(l ChatLink) bool { return l.ThreadID == tc.hasChat }) || OtherChats(c.ChatLinks()) != tc.other {
				t.Fatalf("every chat keeps its first entry, +%d:\n%s", tc.other, links(c.Links))
			}
		})
	}
}

func TestLinksSharedBranchName(t *testing.T) {
	for _, tc := range []struct {
		name, branch string
		chats        func(lw *linkWorld)
		want, owner  string
	}{
		{"main is never named", "main", func(lw *linkWorld) { lw.chat("t-a", "Chat A", "", "main") }, "", ""},
		{"named once", "feat", func(lw *linkWorld) { lw.chat("t-a", "Chat A", "", "feat") }, "t-a 0 branch false \"\" 5\n", "t-a"},
		{"only a sub-agent names it", "feat", func(lw *linkWorld) {
			lw.chat("t-a", "Chat A", "", "")
			lw.sub("s-1", "t-a", "Sub one", "", "feat")
		}, "t-a/Sub one 0 branch false \"\" 5\n", "t-a"},
		{"a chat and its sub-agent", "feat", func(lw *linkWorld) {
			lw.chat("t-a", "Chat A", "", "feat")
			lw.sub("s-1", "t-a", "Sub one", "", "feat")
		}, "t-a 0 branch false \"\" 5\n", "t-a"},
		{"two chats", "feat", func(lw *linkWorld) {
			lw.chat("t-a", "Chat A", "", "feat")
			lw.chat("t-b", "Chat B", "", "feat")
		}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lw := newLinkWorld(t)
			if tc.branch != "main" {
				lw.git(lw.dir, 1, "checkout", "-q", "-b", tc.branch)
			}
			h := lw.make(lw.dir, 5, "commit: work")
			if tc.branch != "main" {
				lw.git(lw.dir, 6, "checkout", "-q", "main")
			}
			tc.chats(lw)
			lg, err := gitReader(t).GitLog(context.Background(), lw.dir, "")
			must(t, err)
			for _, c := range lg.Commits {
				if c.Hash == h && links(c.Links) != tc.want {
					t.Fatalf("links:\n%swant:\n%s", links(c.Links), tc.want)
				}
			}
			for _, b := range lg.Branches {
				if b.Name == tc.branch && b.ThreadID != tc.owner {
					t.Fatalf("branch %s chat %q, want %q", b.Name, b.ThreadID, tc.owner)
				}
			}
		})
	}
}

func TestLinksSubAgentsShareChatWorktree(t *testing.T) {
	// T3 gives a chat's sub-agents the chat's worktreePath: the branch checked out there is the chat's, every time
	lw := newLinkWorld(t)
	wt := filepath.Join(filepath.Dir(lw.dir), "wt")
	lw.git(lw.dir, 1, "worktree", "add", "-q", "-b", "side", wt)
	lw.chat("t-a", "Chat A", wt, "")
	for _, id := range []string{"s-1", "s-2", "s-3"} {
		lw.sub(id, "t-a", "agent "+id, wt, "")
	}
	for range 20 { // map order would hide a miss on one run
		lg, err := gitReader(t).GitLog(context.Background(), lw.dir, "")
		must(t, err)
		for _, b := range lg.Branches {
			if b.Name == "side" && (b.ThreadID != "t-a" || b.ThreadTitle != "Chat A") {
				t.Fatalf("branch side: %+v", b)
			}
		}
	}
}

func TestLinksPRMerged(t *testing.T) {
	const repo = "AcmexAI/Acmex"
	other := func(lw *linkWorld) {
		lw.exec(`insert into projection_projects values ('po','Other','/work/other','2026-12-09',null,null,null)`)
	}
	for _, tc := range []struct {
		name, origin     string
		setup            func(lw *linkWorld)
		fix, merge, bump string // the log of "Fix X (#12)" at minute 100, "Merge pull request #14" at 200, "Bump (#12) docs" at 300
	}{
		{name: "two chats of this project", setup: func(lw *linkWorld) {
			lw.prThread("t-a", "pl", "", pr(repo, 12, 101))
			lw.prThread("t-b", "pl", "", pr("acmexai/acmex", 12, 101))
			lw.runRow("t-a", 3, 90, 120)
			lw.runRow("t-b", 1, 98, 130)
		}, fix: "t-b 1 pr-merged false \"\" 101\nt-a 3 pr-merged false \"\" 101\n"},
		{name: "merged 9 min after", setup: func(lw *linkWorld) { lw.prThread("t-a", "pl", "", pr(repo, 12, 109)) }, fix: "t-a 0 pr-merged false \"\" 109\n"},
		{name: "merged 9 min before", setup: func(lw *linkWorld) { lw.prThread("t-a", "pl", "", pr(repo, 12, 91)) }, fix: "t-a 0 pr-merged false \"\" 91\n"},
		{name: "merged 11 min after", setup: func(lw *linkWorld) { lw.prThread("t-a", "pl", "", pr(repo, 12, 111)) }},
		{name: "merged 2 h after", setup: func(lw *linkWorld) { lw.prThread("t-a", "pl", "", pr(repo, 12, 220)) }},
		{name: "no mergedAt", setup: func(lw *linkWorld) { lw.prThread("t-a", "pl", "", pr(repo, 12, -1)) }},
		{name: "another project's chat, another repo", setup: func(lw *linkWorld) {
			other(lw)
			lw.prThread("t-a", "pl", "")
			lw.prThread("o-1", "po", "", pr("other/repo", 14, 200))
		}},
		{name: "another project's chat, this repo", setup: func(lw *linkWorld) {
			other(lw)
			lw.prThread("t-a", "pl", "")
			lw.prThread("o-1", "po", "", pr(repo, 14, 200))
		}, merge: "o-1 0 pr-merged false \"\" 200\n"},
		{name: "this project's chat, another repo", setup: func(lw *linkWorld) { lw.prThread("t-a", "pl", "", pr("other/repo", 12, 101)) }},
		{name: "a sub-agent's record", setup: func(lw *linkWorld) {
			lw.prThread("t-a", "pl", "")
			lw.prThread("s-1", "pl", "t-a", pr(repo, 12, 101))
		}, fix: "t-a/title s-1 0 pr-merged false \"\" 101\n"},
		{name: "a sub-agent's record and its chat's", setup: func(lw *linkWorld) {
			lw.prThread("t-a", "pl", "", pr(repo, 12, 101))
			lw.prThread("s-1", "pl", "t-a", pr(repo, 12, 101))
		}, fix: "t-a 0 pr-merged false \"\" 101\nt-a/title s-1 0 pr-merged false \"\" 101\n"},
		{name: "a sub-agent's record before its chat's", setup: func(lw *linkWorld) {
			lw.prThread("t-b", "pl", "", pr(repo, 12, 99))
			lw.prThread("t-a", "pl", "", pr(repo, 12, 102))
			lw.prThread("s-1", "pl", "t-a", pr(repo, 12, 98))
		}, fix: "t-a 0 pr-merged false \"\" 102\nt-a/title s-1 0 pr-merged false \"\" 98\nt-b 0 pr-merged false \"\" 99\n"},
		{name: "no chats of its own", setup: func(lw *linkWorld) {
			other(lw)
			lw.prThread("o-1", "po", "", pr(repo, 14, 200))
		}, merge: "o-1 0 pr-merged false \"\" 200\n"},
		{name: "no GitHub origin", origin: "-", setup: func(lw *linkWorld) { lw.prThread("t-a", "pl", "", pr(repo, 12, 101)) }},
		{name: "(#N) not at the end", setup: func(lw *linkWorld) { lw.prThread("t-a", "pl", "", pr(repo, 12, 301)) }},
		{name: "old repo name, current name cached", setup: func(lw *linkWorld) {
			saveCache("repos", map[string]cachedRepo{"examplecorp20/gamma": {repo, now()}})
			lw.prThread("t-a", "pl", "", pr("examplecorp20/gamma", 12, 101))
		}, fix: "t-a 0 pr-merged false \"\" 101\n"},
		{name: "old repo name, nothing cached", setup: func(lw *linkWorld) { lw.prThread("t-a", "pl", "", pr("examplecorp20/gamma", 12, 101)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lw := newLinkWorld(t)
			if tc.origin != "-" {
				lw.git(lw.dir, 0, "remote", "add", "origin", "git@github."+"com:"+repo+".git")
			}
			td, _ := filepath.Abs("../../testdata")
			ghLog := filepath.Join(t.TempDir(), "gh.log")
			t.Setenv("FAKE_GH_LOG", ghLog)
			t.Setenv("PATH", filepath.Join(td, "fake-gh")+":"+os.Getenv("PATH"))
			fix := lw.fetched(lw.dir, 100, "Fix X (#12)")
			merge := lw.fetched(lw.dir, 200, "Merge pull request #14 from a/b")
			bump := lw.fetched(lw.dir, 300, "Bump (#12) docs")
			tc.setup(lw)

			cs := lw.log()
			for _, c := range []struct {
				h, want string
			}{{fix, tc.fix}, {merge, tc.merge}, {bump, tc.bump}} {
				if got := links(cs[c.h].Links); got != c.want {
					t.Errorf("%q:\n%swant:\n%s", cs[c.h].Subject, got, c.want)
				}
			}
			if c := cs[fix]; tc.fix != "" && len(c.Links) > 0 && (c.ThreadID != c.Links[0].ThreadID || c.ThreadTitle != "title "+c.ThreadID || OtherChats(c.Links) != strings.Count(tc.fix, "t-b ")) {
				t.Errorf("old fields and +N: %+v", c)
			}
			if _, err := os.Stat(ghLog); err == nil {
				t.Fatalf("gitlog ran gh:\n%s", readFile(t, ghLog))
			}
		})
	}
}

func TestLinksOrderAndOneEntry(t *testing.T) {
	// at one time a sure entry leads a guess even from a later-started run; one run's two creating lines are one entry
	when := t0.Add(25 * time.Minute)
	guess := linkAt{ChatLink{ThreadID: "t-b", Run: 2, Action: "made", At: when, Guess: true}, t0.Add(20 * time.Minute)}
	sure := linkAt{ChatLink{ThreadID: "t-a", Run: 2, Action: "made", At: when}, t0.Add(10 * time.Minute)}
	var c Commit
	setLinks(&c, []linkAt{guess, sure, sure})
	if got, want := links(c.Links), "t-a 2 made false \"\" 25\nt-b 2 made true \"\" 25\n"; got != want {
		t.Fatalf("links:\n%swant:\n%s", got, want)
	}
}

func TestLinksBranchKeepsRunLink(t *testing.T) {
	// a commit a run made, on a branch its chat names, keeps the run's entry
	lw := newLinkWorld(t)
	lw.git(lw.dir, 1, "checkout", "-q", "-b", "feat")
	lw.chat("t1", "Map Project", "", "feat")
	lw.checkpoint("t1", lw.dir, 1, 10, 20)
	two := lw.make(lw.dir, 32, "commit: two")
	lw.checkpoint("t1", lw.dir, 2, 30, 40)
	if got, want := links(lw.log()[two].Links), "t1 2 made false \"repo root\" 32\n"; got != want {
		t.Fatalf("links:\n%swant:\n%s", got, want)
	}
}

func TestLinksDeletedChatsSubAgent(t *testing.T) {
	// a live sub-agent of a deleted chat names no one
	lw := newLinkWorld(t)
	lw.chat("t-dead", "Deleted chat", "", "")
	lw.exec(`update orchestration_v2_projection_threads set deleted_at = ? where thread_id = 't-dead'`, at(1))
	lw.sub("s-1", "t-dead", "Sub", "", "")
	lw.checkpoint("s-1", lw.dir, 1, 10, 20)
	two := lw.make(lw.dir, 32, "commit: two")
	lw.checkpoint("s-1", lw.dir, 2, 30, 40)
	if c := lw.log()[two]; c.Hash == "" || len(c.Links) != 0 {
		t.Fatalf("want listed and unlinked: %+v", c)
	}
}

func TestLinksTwoLoadsShareNothing(t *testing.T) {
	// one backend, loads side by side: the cached run links are never sorted or appended to in place
	lw := newLinkWorld(t)
	lw.chat("t-a", "First chat", "", "")
	lw.chat("t-b", "Second chat", "", "")
	lw.checkpoint("t-a", lw.dir, 1, 0, 1)
	lw.checkpoint("t-b", lw.dir, 1, 0, 1)
	y := lw.make(lw.dir, 25, "commit: y")
	lw.checkpoint("t-a", lw.dir, 2, 10, 40)
	lw.checkpoint("t-b", lw.dir, 2, 20, 40)
	b := gitReader(t)
	got := make([]string, 4)
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() {
			lg, err := b.GitLog(context.Background(), lw.dir, "")
			if err != nil {
				t.Error(err)
				return
			}
			for _, c := range lg.Commits {
				if c.Hash == y {
					got[i] = links(c.Links)
				}
			}
		})
	}
	wg.Wait()
	for _, g := range got {
		if g != "t-b 2 made true \"repo root\" 25\nt-a 2 made true \"repo root\" 25\n" {
			t.Fatalf("loads differ: %q", got)
		}
	}
}

func TestBranchBase(t *testing.T) {
	lw := newLinkWorld(t)
	lw.git(lw.dir, 0, "remote", "add", "origin", "git@github."+"com:AcmexAI/Acmex.git")
	base := lw.git(lw.dir, 0, "rev-parse", "HEAD")
	lw.git(lw.dir, 1, "update-ref", "refs/remotes/origin/main", base)
	// dev moves on from main; feat-fork starts on dev's new commit
	lw.git(lw.dir, 1, "checkout", "-q", "-b", "dev")
	lw.make(lw.dir, 2, "commit: d1")
	lw.git(lw.dir, 3, "checkout", "-q", "-b", "feat-fork")
	lw.make(lw.dir, 4, "commit: f1")
	// same-up tracks its own name on origin and starts on main's tip
	lw.git(lw.dir, 5, "checkout", "-q", "-b", "same-up", "main")
	s1 := lw.make(lw.dir, 6, "commit: s1")
	lw.git(lw.dir, 6, "update-ref", "refs/remotes/origin/same-up", s1)
	lw.git(lw.dir, 6, "branch", "-q", "--set-upstream-to=origin/same-up")
	// feat-up tracks origin/main; feat-pr is the head of a PR into dev that a chat recorded
	lw.git(lw.dir, 7, "checkout", "-q", "-b", "feat-up", "main")
	lw.git(lw.dir, 7, "branch", "-q", "--set-upstream-to=origin/main")
	lw.git(lw.dir, 7, "checkout", "-q", "-b", "feat-pr", "main")
	lw.make(lw.dir, 8, "commit: p1")
	lw.git(lw.dir, 9, "checkout", "-q", "main")
	rec := func(repo, head, base string, m int) string {
		return fmt.Sprintf(`{"host":"github.com","repository":%q,"number":%d,"linkedAt":%q,"snapshot":{"state":"open","headBranch":%q,"baseBranch":%q}}`, repo, m, at(m), head, base)
	}
	lw.prThread("t-a", "pl", "", rec("AcmexAI/Acmex", "feat-pr", "master", 1), rec("AcmexAI/Acmex", "feat-pr", "dev", 2), rec("other/repo", "feat-up", "x", 3))

	lg, err := gitReader(t).GitLog(context.Background(), lw.dir, "")
	must(t, err)
	got := map[string]string{}
	for _, b := range lg.Branches {
		got[b.Name] = fmt.Sprint(b.Base, " ", b.BaseGuess)
	}
	want := map[string]string{"main": " false", "dev": " false", "feat-fork": "dev true", "same-up": "main true", "feat-up": "main true",
		"feat-pr": "dev false", "origin/main": " false", "origin/same-up": " false"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("bases:\n%v\nwant:\n%v", got, want)
	}
}

func TestBranchBaseRemoteShared(t *testing.T) {
	// feat forks from an origin/dev commit that has no local dev: the remote counts by its short name
	lw := newLinkWorld(t)
	lw.git(lw.dir, 1, "checkout", "-q", "-b", "feat")
	d1 := lw.make(lw.dir, 2, "commit: d1")
	lw.git(lw.dir, 2, "update-ref", "refs/remotes/origin/dev", d1)
	lw.make(lw.dir, 3, "commit: f1")
	lw.git(lw.dir, 4, "checkout", "-q", "main")
	if got := branchBases(t, lw.dir)["feat"]; got != "dev true" {
		t.Fatalf("feat: %q, want \"dev true\"", got)
	}
}

func TestBranchBaseUnreadableDB(t *testing.T) {
	// a statev2.sqlite that will not open still gives the guessed bases (plan 2.Y.b)
	lw := newLinkWorld(t)
	lw.git(lw.dir, 1, "checkout", "-q", "-b", "feat")
	lw.make(lw.dir, 2, "commit: f1")
	lw.git(lw.dir, 3, "checkout", "-q", "main")
	must(t, os.WriteFile(filepath.Join(lw.e.home, ".t3", "userdata", "statev2.sqlite"), []byte("not a database"), 0o600))
	if got := branchBases(t, lw.dir)["feat"]; got != "main true" {
		t.Fatalf("feat: %q, want \"main true\"", got)
	}
}

// branchBases is each branch of dir's log as "<base> <guess>".
func branchBases(t *testing.T, dir string) map[string]string {
	t.Helper()
	lg, err := gitReader(t).GitLog(context.Background(), dir, "")
	must(t, err)
	got := map[string]string{}
	for _, b := range lg.Branches {
		got[b.Name] = fmt.Sprint(b.Base, " ", b.BaseGuess)
	}
	return got
}

func TestBranchBaseOldRepoNameExpired(t *testing.T) {
	// a PR base recorded under a repo's old name stays known after repos.json ages past repoTTL, and after a PR
	// list looks up another repo (code-check-S4-r3 #1)
	lw := newLinkWorld(t)
	lw.git(lw.dir, 0, "remote", "add", "origin", "git@github."+"com:AcmexAI/Acmex.git")
	lw.git(lw.dir, 1, "checkout", "-q", "-b", "feat-pr")
	lw.make(lw.dir, 2, "commit: p1")
	lw.git(lw.dir, 3, "checkout", "-q", "main")
	lw.prThread("t-a", "pl", "", fmt.Sprintf(`{"host":"github.com","repository":"examplecorp20/gamma","number":7,"linkedAt":%q,"snapshot":{"state":"open","headBranch":"feat-pr","baseBranch":"dev"}}`, at(1)))
	saveCache("repos", map[string]cachedRepo{"examplecorp20/gamma": {"AcmexAI/Acmex", now().Add(-2 * repoTTL)}})
	td, _ := filepath.Abs("../../testdata")
	t.Setenv("PATH", filepath.Join(td, "fake-gh")+":"+os.Getenv("PATH"))

	if got := branchBases(t, lw.dir)["feat-pr"]; got != "dev false" {
		t.Fatalf("expired cache: %q, want \"dev false\"", got)
	}
	newLocal().current(context.Background(), lw.dir, []string{"other/repo"})
	if got := branchBases(t, lw.dir)["feat-pr"]; got != "dev false" {
		t.Fatalf("after a lookup of another repo: %q, want \"dev false\"", got)
	}
}

func TestChatLinksFallback(t *testing.T) {
	old := Commit{ThreadID: "t1", ThreadTitle: "Chat", RunOrdinal: 3, LinkGuess: true}
	if got := old.ChatLinks(); len(got) != 1 || got[0] != (ChatLink{ThreadID: "t1", ThreadTitle: "Chat", Run: 3, Guess: true}) {
		t.Fatalf("an older peer's commit: %+v", got)
	}
	if got := (Commit{}).ChatLinks(); got != nil {
		t.Fatalf("no chat: %+v", got)
	}
	both := []ChatLink{{ThreadID: "a"}, {ThreadID: "b"}}
	if got := (Commit{ThreadID: "a", Links: both}).ChatLinks(); len(got) != 2 {
		t.Fatalf("Links when set: %+v", got)
	}
}

func TestPRChatLinksFallback(t *testing.T) {
	old := PR{ThreadID: "t1", ThreadTitle: "Chat"}
	if got := old.ChatLinks(); len(got) != 1 || got[0] != (ChatLink{ThreadID: "t1", ThreadTitle: "Chat", Action: "opened"}) {
		t.Fatalf("an older peer's PR: %+v", got)
	}
	if got := (PR{}).ChatLinks(); got != nil {
		t.Fatalf("no chat: %+v", got)
	}
	if got := (PR{ThreadID: "a", Chats: []ChatLink{{ThreadID: "a"}, {ThreadID: "b"}}}).ChatLinks(); len(got) != 2 || OtherChats(got) != 1 {
		t.Fatalf("Chats when set: %+v", got)
	}
}
