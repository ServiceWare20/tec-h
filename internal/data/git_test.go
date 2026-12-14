package data

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitEnv puts the logging fake git first on PATH and returns its log path.
func gitEnv(t *testing.T) string {
	t.Helper()
	real, err := exec.LookPath("git")
	must(t, err)
	td, _ := filepath.Abs("../../testdata")
	log := filepath.Join(t.TempDir(), "git.log")
	t.Setenv("FAKE_GIT_REAL", real)
	t.Setenv("FAKE_GIT_LOG", log)
	t.Setenv("PATH", filepath.Join(td, "fake-git")+":"+os.Getenv("PATH"))
	return log
}

// gitIn runs the real git in dir for test setup, with fixed identities and dates.
func gitIn(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command(os.Getenv("FAKE_GIT_REAL"), append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Ann", "GIT_AUTHOR_EMAIL=ann@x", "GIT_COMMITTER_NAME=Ann",
		"GIT_COMMITTER_EMAIL=ann@x", "GIT_AUTHOR_DATE=1765000000 +0000", "GIT_COMMITTER_DATE=1765000000 +0000")
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// importCommits makes a repo whose branch has n commits "c1".."cn", one second apart, through one fast-import.
func importCommits(t *testing.T, dir, branch string, n int) {
	t.Helper()
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "commit refs/heads/%s\ncommitter Ann <ann@x> %d +0000\ndata %d\nc%d\nM 644 inline f\ndata %d\n%d\n\n",
			branch, 1765000000+i, len(fmt.Sprint("c", i)), i, len(fmt.Sprint(i)), i)
	}
	gitIn(t, dir, b.String(), "fast-import", "--quiet")
}

func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "", "init", "-q", "-b", "main")
	return dir
}

func gitReader(t *testing.T) interface {
	GitLog(ctx context.Context, project, ref string) (GitLog, error)
	CommitDetail(ctx context.Context, project, hash string) (CommitDetail, error)
} {
	t.Helper()
	return machine(t, LocalLabel).(GitReader)
}

func TestGitLogSkipsT3Refs(t *testing.T) {
	setup(t)
	gitEnv(t)
	dir := newRepo(t)
	importCommits(t, dir, "main", 2)
	gitIn(t, dir, "", "checkout", "-q", "main")
	gitIn(t, dir, "", "tag", "v1", "main~1")
	gitIn(t, dir, "", "checkout", "-q", "-b", "feature")
	gitIn(t, dir, "", "commit", "-q", "--allow-empty", "-m", "on feature")
	gitIn(t, dir, "", "checkout", "-q", "main")
	tree := gitIn(t, dir, "", "rev-parse", "main^{tree}")
	cp := gitIn(t, dir, "", "commit-tree", tree, "-p", "main", "-m", "t3 checkpoint ref=refs/t3/x")
	gitIn(t, dir, "", "update-ref", "refs/t3/orchestration-v2/checkpoints/abc/ordinal/1", cp)
	gitIn(t, dir, "", "update-ref", "refs/remotes/origin/main", "main~1")
	gitIn(t, dir, "", "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	lg, err := gitReader(t).GitLog(context.Background(), dir, "")
	must(t, err)
	if len(lg.Commits) != 3 || lg.Truncated || lg.NotRepo {
		t.Fatalf("want main's 2 and feature's 1: %+v", lg)
	}
	for _, c := range lg.Commits {
		if strings.HasPrefix(c.Subject, "t3 checkpoint") || c.Hash == cp {
			t.Fatalf("checkpoint commit listed: %+v", c)
		}
		for _, r := range c.Refs {
			if strings.Contains(r, "refs/t3") {
				t.Fatalf("t3 ref shown: %+v", c)
			}
		}
	}
	top := lg.Commits[0]
	if top.Subject != "on feature" || top.Author != "Ann" || top.When.Unix() != 1765000000 || len(top.Parents) != 1 || len(top.Hash) != 40 {
		t.Fatalf("top commit: %+v", top)
	}
	c1 := lg.Commits[2]
	if strings.Join(c1.Refs, "|") != "tag: v1|origin/main" {
		t.Fatalf("refs of c1: %q", c1.Refs)
	}
	if lg.Head != "main" {
		t.Fatalf("head: %q", lg.Head)
	}
	names := map[string]Branch{}
	for _, b := range lg.Branches {
		names[b.Name] = b
	}
	if len(names) != 3 || !names["main"].Head || names["feature"].Head || !names["origin/main"].Remote || names["main"].Remote {
		t.Fatalf("branches (origin/HEAD dropped): %+v", lg.Branches)
	}
	if b := names["feature"]; b.Subject != "on feature" || b.Hash != top.Hash || b.When.Unix() != 1765000000 {
		t.Fatalf("feature: %+v", b)
	}
}

func TestGitBranchTracking(t *testing.T) {
	setup(t)
	gitEnv(t)
	dir := newRepo(t)
	importCommits(t, dir, "main", 3)
	gitIn(t, dir, "", "remote", "add", "origin", "https://github.com/a/b.git")
	gitIn(t, dir, "", "update-ref", "refs/remotes/origin/main", "main~1")
	gitIn(t, dir, "", "branch", "-q", "old", "main~2")
	gitIn(t, dir, "", "config", "branch.main.remote", "origin")
	gitIn(t, dir, "", "config", "branch.main.merge", "refs/heads/main")
	gitIn(t, dir, "", "config", "branch.old.remote", "origin")
	gitIn(t, dir, "", "config", "branch.old.merge", "refs/heads/old")
	wt := filepath.Join(t.TempDir(), "wt")
	gitIn(t, dir, "", "worktree", "add", "-q", "-b", "side", wt, "main~1")

	lg, err := gitReader(t).GitLog(context.Background(), dir, "")
	must(t, err)
	names := map[string]Branch{}
	for _, b := range lg.Branches {
		names[b.Name] = b
	}
	if b := names["main"]; b.Upstream != "origin/main" || b.Ahead != 1 || b.Behind != 0 || b.Gone {
		t.Fatalf("main: %+v", b)
	}
	if b := names["old"]; !b.Gone || b.Upstream != "origin/old" {
		t.Fatalf("old: %+v", b)
	}
	if p, _ := filepath.EvalSymlinks(wt); names["side"].Worktree != p && names["side"].Worktree != wt {
		t.Fatalf("side worktree: %+v", names["side"])
	}
}

func TestGitLogTruncates(t *testing.T) {
	setup(t)
	gitEnv(t)
	dir := newRepo(t)
	importCommits(t, dir, "main", 305)
	lg, err := gitReader(t).GitLog(context.Background(), dir, "")
	must(t, err)
	if len(lg.Commits) != 300 || !lg.Truncated || lg.Commits[0].Subject != "c305" || lg.Commits[299].Subject != "c6" {
		t.Fatalf("got %d commits, truncated %v", len(lg.Commits), lg.Truncated)
	}
}

func TestGitNoRepo(t *testing.T) {
	setup(t)
	gitEnv(t)
	lg, err := gitReader(t).GitLog(context.Background(), t.TempDir(), "")
	if err != nil || !lg.NotRepo || len(lg.Commits) != 0 {
		t.Fatalf("a folder that is no repo: %+v %v", lg, err)
	}
}

func TestGitHostileRef(t *testing.T) {
	setup(t)
	log := gitEnv(t)
	dir := newRepo(t)
	importCommits(t, dir, "main", 2)
	gitIn(t, dir, "", "branch", "-q", "feature", "main~1")
	g := gitReader(t)
	for _, ref := range []string{"--output=x", "a..b", "-n1", "main\n--all"} {
		if _, err := g.GitLog(context.Background(), dir, ref); err == nil {
			t.Fatalf("ref %q accepted", ref)
		}
	}
	if got := readFile(t, log); strings.Contains(got, "\nlog\n") {
		t.Fatalf("git log ran for a refused ref:\n%s", got)
	}
	if _, err := g.GitLog(context.Background(), "relative/path", ""); err == nil {
		t.Fatal("a relative project path was accepted")
	}
	lg, err := g.GitLog(context.Background(), dir, "feature")
	must(t, err)
	if len(lg.Commits) != 1 || lg.Commits[0].Subject != "c1" {
		t.Fatalf("one branch only: %+v", lg.Commits)
	}
	if _, err := os.Stat(filepath.Join(dir, "x")); err == nil {
		t.Fatal("--output wrote a file")
	}
}

func TestGitNoIndexLock(t *testing.T) {
	setup(t)
	log := gitEnv(t)
	dir := newRepo(t)
	importCommits(t, dir, "main", 2)
	g := gitReader(t)
	lg, err := g.GitLog(context.Background(), dir, "")
	must(t, err)
	_, err = g.CommitDetail(context.Background(), dir, lg.Commits[0].Hash)
	must(t, err)
	got := readFile(t, log)
	calls := strings.Count(got, "GIT_OPTIONAL_LOCKS=")
	if want := "GIT_OPTIONAL_LOCKS=0 GIT_TERMINAL_PROMPT=0\n-C\n" + dir + "\n-c\ncore.quotepath=off\n--no-pager\n"; calls < 4 || strings.Count(got, want) != calls {
		t.Fatalf("%d git calls, not all with the lock-free env and fixed prefix:\n%s", calls, got)
	}
}

func TestCommitDetailCapsPatch(t *testing.T) {
	setup(t)
	gitEnv(t)
	dir := newRepo(t)
	importCommits(t, dir, "main", 1)
	gitIn(t, dir, "", "checkout", "-q", "main")
	var big strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&big, "line %d\n", i)
	}
	must(t, os.WriteFile(filepath.Join(dir, "big.txt"), []byte(big.String()), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "pic.bin"), []byte{0, 1, 2, 0, 255}, 0o644))
	gitIn(t, dir, "", "add", ".")
	gitIn(t, dir, "", "commit", "-q", "-m", "big one\n\nbody line")
	hash := gitIn(t, dir, "", "rev-parse", "HEAD")

	g := gitReader(t)
	d, err := g.CommitDetail(context.Background(), dir, hash[:7])
	must(t, err)
	if d.Hash != hash || d.Author != "Ann" || d.Message != "big one\n\nbody line" || d.When.Unix() != 1765000000 || !d.Cut {
		t.Fatalf("detail: %+v", d)
	}
	if len(d.Files) != 2 || d.Files[0].Path != "big.txt" || d.Files[0].Added != 3000 || !d.Files[1].Binary || d.Files[1].Path != "pic.bin" {
		t.Fatalf("files: %+v", d.Files)
	}
	lines := 0
	for _, f := range d.Files {
		lines += strings.Count(f.Patch, "\n")
	}
	if lines > 2000 || lines < 1990 || !strings.HasPrefix(d.Files[0].Patch, "diff --git a/big.txt b/big.txt\n") {
		t.Fatalf("patch cut at 2000 lines: %d", lines)
	}

	small, err := g.CommitDetail(context.Background(), dir, gitIn(t, dir, "", "rev-parse", "HEAD~1"))
	must(t, err)
	if small.Cut || len(small.Files) != 1 || small.Files[0].Path != "f" || !strings.Contains(small.Files[0].Patch, "+1") {
		t.Fatalf("small commit: %+v", small)
	}
	for _, bad := range []string{"HEAD", "--output=x", "abc", strings.Repeat("a", 41), "ABCDEF1"} {
		if _, err := g.CommitDetail(context.Background(), dir, bad); err == nil {
			t.Fatalf("hash %q accepted", bad)
		}
	}
}

func TestCommitDetailMergeShowsFirstParentDiff(t *testing.T) {
	setup(t)
	gitEnv(t)
	dir := newRepo(t)
	importCommits(t, dir, "main", 1)
	gitIn(t, dir, "", "checkout", "-q", "main")
	gitIn(t, dir, "", "checkout", "-q", "-b", "side")
	must(t, os.WriteFile(filepath.Join(dir, "s.txt"), []byte("s\n"), 0o644))
	gitIn(t, dir, "", "add", ".")
	gitIn(t, dir, "", "commit", "-q", "-m", "side work")
	gitIn(t, dir, "", "checkout", "-q", "main")
	gitIn(t, dir, "", "commit", "-q", "--allow-empty", "-m", "main work")
	gitIn(t, dir, "", "merge", "-q", "--no-ff", "-m", "Merge side", "side")
	d, err := gitReader(t).CommitDetail(context.Background(), dir, gitIn(t, dir, "", "rev-parse", "HEAD"))
	must(t, err)
	if len(d.Files) != 1 || d.Files[0].Path != "s.txt" || d.Files[0].Added != 1 {
		t.Fatalf("merge diff against its first parent: %+v", d.Files)
	}
}

func TestGitWebBase(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/AcmexAI/Acmex.git":        "https://github.com/AcmexAI/Acmex",
		"https://github.com/AcmexAI/Acmex":            "https://github.com/AcmexAI/Acmex",
		"git@github." + "com:ExampleCorp20/GAMMA.git": "https://github.com/ExampleCorp20/GAMMA",
		"ssh://git@github." + "com/a-b/c.d.git":       "https://github.com/a-b/c.d",
		"https://user:tok@github." + "com/a/b.git":    "https://github.com/a/b",
		"https://gitlab.com/a/b.git":                  "",
		"git@github." + "com:a/b;rm -rf.git":          "",
		"https://github.com/a/b/c":                    "",
		"":                                            "",
		"https://github.com.evil.com/a/b.git":         "",
		"git@github." + "com:../x.git":                "",
	} {
		if got := webBase(in); got != want {
			t.Errorf("webBase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGitLogWebBaseFromOrigin(t *testing.T) {
	setup(t)
	gitEnv(t)
	dir := newRepo(t)
	importCommits(t, dir, "main", 1)
	gitIn(t, dir, "", "remote", "add", "origin", "git@github."+"com:AcmexAI/Acmex.git")
	lg, err := gitReader(t).GitLog(context.Background(), dir, "")
	must(t, err)
	if lg.WebBase != "https://github.com/AcmexAI/Acmex" {
		t.Fatalf("web base: %q", lg.WebBase)
	}
}
