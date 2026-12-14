package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/control"
)

// setup isolates HOME and XDG_* in temp folders and returns the worktree root.
func setup(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	tmp := t.TempDir()
	for _, v := range []string{"HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CONFIG_HOME"} {
		d := filepath.Join(tmp, strings.ToLower(v))
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(v, d)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return Root()
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo makes a repo with one commit at dir.
func newRepo(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "init", "-q", "-b", "main")
	gitT(t, dir, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	return dir
}

func TestFolderPerRepo(t *testing.T) {
	root := setup(t)
	ctx := context.Background()
	tmp := t.TempDir()
	a, err := Add(ctx, newRepo(t, filepath.Join(tmp, "one", "app")), "feat")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Add(ctx, newRepo(t, filepath.Join(tmp, "two", "app")), "feat")
	if err != nil {
		t.Fatal(err)
	}
	if a.Path == b.Path {
		t.Fatalf("same folder %q for two repos", a.Path)
	}
	for _, i := range []Info{a, b} {
		if !strings.HasPrefix(i.Path, root+string(filepath.Separator)) || filepath.Base(i.Path) != "feat" || i.Branch != "feat" || i.Base != "main" {
			t.Errorf("info %+v under root %q", i, root)
		}
		if _, err := os.Stat(filepath.Join(i.Path, ".git")); err != nil {
			t.Errorf("no worktree at %q: %v", i.Path, err)
		}
	}
}

func TestBranchNames(t *testing.T) {
	setup(t)
	ctx := context.Background()
	repo := newRepo(t, filepath.Join(t.TempDir(), "app"))
	for _, bad := range []string{"-x", "a..b", "has space", "@{-1}", ""} {
		want := fmt.Sprintf("%q is not a valid branch name.", bad)
		if _, err := Add(ctx, repo, bad); err == nil || err.Error() != want {
			t.Errorf("Add(%q) = %v, want %q", bad, err, want)
		}
		if err := ValidateBranch(ctx, repo, bad); err == nil || err.Error() != want {
			t.Errorf("ValidateBranch(%q) = %v, want %q", bad, err, want)
		}
	}
	if err := ValidateBranch(ctx, repo, "free/name"); err != nil {
		t.Errorf("ValidateBranch(free/name) = %v", err)
	}
	if err := ValidateBranch(ctx, repo, "main"); err == nil || err.Error() != "branch main already exists" {
		t.Errorf("ValidateBranch(main) = %v", err)
	}
	i, err := Add(ctx, repo, "a/b")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(i.Path) != "a-b" || i.Branch != "a/b" {
		t.Errorf("a/b -> %+v", i)
	}
	if gitT(t, i.Path, "symbolic-ref", "--short", "HEAD") != "a/b" {
		t.Error("worktree not on a/b")
	}
	gitT(t, repo, "branch", "taken")
	if _, err := Add(ctx, repo, "taken"); err == nil || err.Error() != "branch taken already exists" {
		t.Errorf("existing branch: %v", err)
	}
	_, err = Add(ctx, repo, "a-b")
	if want := "folder a-b already exists"; err == nil || err.Error() != want {
		t.Errorf("clash: %v, want %q", err, want)
	}
	if out := gitT(t, repo, "branch", "--list", "a-b"); out != "" {
		t.Errorf("clash created branch: %q", out)
	}
	if b := NewBranch(); !strings.HasPrefix(b, "tec-h/") || len(b) != len("tec-h/")+6 || b == NewBranch() {
		t.Errorf("NewBranch() = %q", b)
	}
}

func TestAddRefusals(t *testing.T) {
	root := setup(t)
	ctx := context.Background()
	if _, err := Add(ctx, t.TempDir(), "x"); err == nil || err.Error() != "Not a git repository." {
		t.Errorf("non-repo: %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("root created for a refusal: %v", err)
	}
	repo := newRepo(t, filepath.Join(t.TempDir(), "app"))
	sub := filepath.Join(repo, "pkg", "deep")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	i, err := Add(ctx, sub, "x")
	if err != nil {
		t.Fatal(err)
	}
	top, _ := filepath.EvalSymlinks(repo)
	if got := gitT(t, i.Path, "rev-parse", "--path-format=absolute", "--git-common-dir"); got != filepath.Join(top, ".git") {
		t.Errorf("worktree of %q, want %q", got, top)
	}
	if filepath.Base(filepath.Dir(i.Path))[:4] != "app-" {
		t.Errorf("folder %q not named for the top level", i.Path)
	}
}

func TestRemoveDirty(t *testing.T) {
	setup(t)
	ctx := context.Background()
	repo := newRepo(t, filepath.Join(t.TempDir(), "app"))
	gitT(t, repo, "config", "status.showUntrackedFiles", "no")
	i, err := Add(ctx, repo, "dirty")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(i.Path, "new.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ch, err := Changed(ctx, i.Path); err != nil || len(ch) != 1 || ch[0] != "new.txt" {
		t.Errorf("Changed = %v, %v", ch, err)
	}
	if err := Remove(ctx, i.Path, false); !errors.Is(err, ErrDirty) {
		t.Fatalf("Remove(false) = %v, want ErrDirty", err)
	}
	if _, err := os.Stat(filepath.Join(i.Path, "new.txt")); err != nil {
		t.Fatalf("file lost: %v", err)
	}
	if err := Remove(ctx, i.Path, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(i.Path); !os.IsNotExist(err) {
		t.Errorf("folder still there: %v", err)
	}
	gitT(t, repo, "show-ref", "--verify", "refs/heads/dirty")
	if err := DeleteBranch(ctx, repo, "dirty"); err != nil {
		t.Fatal(err)
	}
	if out := gitT(t, repo, "branch", "--list", "dirty"); out != "" {
		t.Errorf("branch kept: %q", out)
	}
}

func TestChangedUnstagedRename(t *testing.T) {
	setup(t)
	ctx := context.Background()
	i, err := Add(ctx, newRepo(t, filepath.Join(t.TempDir(), "app")), "ren")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(i.Path, "original-name.txt"), []byte("same content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitT(t, i.Path, "add", "original-name.txt")
	gitT(t, i.Path, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "f")
	if err := os.Rename(filepath.Join(i.Path, "original-name.txt"), filepath.Join(i.Path, "renamed-file.txt")); err != nil {
		t.Fatal(err)
	}
	gitT(t, i.Path, "add", "-N", "renamed-file.txt")
	if ch, err := Changed(ctx, i.Path); err != nil || len(ch) != 1 || ch[0] != "renamed-file.txt" {
		t.Errorf("Changed = %q, %v; want [renamed-file.txt]", ch, err)
	}
}

func TestChangedListsEveryUntrackedFile(t *testing.T) {
	setup(t)
	ctx := context.Background()
	i, err := Add(ctx, newRepo(t, filepath.Join(t.TempDir(), "app")), "many")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(i.Path, "scratch"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(i.Path, "scratch", n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if ch, err := Changed(ctx, i.Path); err != nil || len(ch) != 3 {
		t.Errorf("Changed = %q, %v; want 3 files", ch, err)
	}
}

func TestRemoveLockedNoReason(t *testing.T) {
	setup(t)
	ctx := context.Background()
	repo := newRepo(t, filepath.Join(t.TempDir(), "app"))
	i, err := Add(ctx, repo, "locked")
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "worktree", "lock", i.Path)
	if err := Remove(ctx, i.Path, true); err == nil || err.Error() != "Worktree is locked." {
		t.Errorf("locked: %v", err)
	}
}

func TestAddFailLeavesNoFolder(t *testing.T) {
	root := setup(t)
	repo := filepath.Join(t.TempDir(), "empty")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "init", "-q", "-b", "main") // no commit: worktree add fails
	if _, err := Add(context.Background(), repo, "x"); err == nil {
		t.Fatal("Add on a repo with no commits succeeded")
	}
	if es, _ := os.ReadDir(root); len(es) != 0 {
		t.Errorf("stray folders under root: %v", es)
	}
}

func TestRemoveDeletedByHand(t *testing.T) {
	setup(t)
	ctx := context.Background()
	repo := newRepo(t, filepath.Join(t.TempDir(), "app"))
	i, err := Add(ctx, repo, "gone")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(i.Path); err != nil {
		t.Fatal(err)
	}
	if err := Remove(ctx, i.Path, false); err != nil {
		t.Fatalf("Remove of a deleted folder: %v", err)
	}
	if strings.Contains(gitT(t, repo, "worktree", "list", "--porcelain"), i.Path) {
		t.Error("worktree still listed after Remove")
	}
	gitT(t, repo, "show-ref", "--verify", "refs/heads/gone")
}

func TestRemoveGoneOnlyTarget(t *testing.T) {
	setup(t)
	ctx := context.Background()
	repo := newRepo(t, filepath.Join(t.TempDir(), "app"))
	one, err := Add(ctx, repo, "one")
	if err != nil {
		t.Fatal(err)
	}
	two, err := Add(ctx, repo, "two")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{one.Path, two.Path} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := Remove(ctx, one.Path, false); err != nil {
		t.Fatal(err)
	}
	list := gitT(t, repo, "worktree", "list", "--porcelain")
	if strings.Contains(list, "/one\n") || !strings.Contains(list, "/two\n") {
		t.Errorf("want only one's entry gone:\n%s", list)
	}
}

func TestRemoveGoneTamperedRepoLink(t *testing.T) {
	setup(t)
	ctx := context.Background()
	tmp := t.TempDir()
	a := newRepo(t, filepath.Join(tmp, "a"))
	b := newRepo(t, filepath.Join(tmp, "b"))
	x, err := Add(ctx, a, "x")
	if err != nil {
		t.Fatal(err)
	}
	y, err := Add(ctx, b, "y")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{x.Path, y.Path} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(filepath.Dir(x.Path), ".repo")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(b, link); err != nil {
		t.Fatal(err)
	}
	if err := Remove(ctx, x.Path, true); err == nil {
		t.Error("Remove with a .repo naming another repo succeeded")
	}
	if !strings.Contains(gitT(t, b, "worktree", "list", "--porcelain"), "/y\n") {
		t.Error("other repo's stale entry was cleared")
	}
	if !strings.Contains(gitT(t, a, "worktree", "list", "--porcelain"), "/x\n") {
		t.Error("a's entry changed by a refused remove")
	}
}

func TestRemoveGoneOutsideRoot(t *testing.T) {
	root := setup(t)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	b := newRepo(t, filepath.Join(tmp, "b"))
	out := filepath.Join(tmp, "out")
	wt := filepath.Join(out, "wt")
	gitT(t, b, "worktree", "add", "-q", "-b", "wt", wt)
	if err := os.Symlink(b, filepath.Join(out, ".repo")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	if err := Remove(context.Background(), wt, true); err == nil {
		t.Error("Remove of a path outside the root succeeded")
	}
	if !strings.Contains(gitT(t, b, "worktree", "list", "--porcelain"), "/out/wt\n") {
		t.Error("entry outside the root was removed")
	}
}

func TestValidateBranchRefusals(t *testing.T) {
	setup(t)
	ctx := context.Background()
	repo := newRepo(t, filepath.Join(t.TempDir(), "app"))
	for _, bad := range []string{"@", strings.Repeat("x", 256), "refs/heads/x"} {
		want := fmt.Sprintf("%q is not a valid branch name.", bad)
		if err := ValidateBranch(ctx, repo, bad); err == nil || err.Error() != want {
			t.Errorf("ValidateBranch(%.20q…) = %v", bad, err)
		}
	}
	if err := ValidateBranch(ctx, repo, strings.Repeat("x", 251)); err == nil {
		t.Error("251-byte name accepted")
	}
	if err := ValidateBranch(ctx, repo, strings.Repeat("x", 250)); err != nil {
		t.Errorf("250-byte name refused: %v", err)
	}
	if err := ValidateBranch(ctx, t.TempDir(), "main"); err == nil {
		t.Error("non-repo project accepted")
	}
	t.Chdir(repo) // "" must not fall back to the working folder's repo
	if err := ValidateBranch(ctx, "", "zzz"); err == nil {
		t.Error("empty project accepted")
	}
}

func TestRemoveSymlinkedPath(t *testing.T) {
	setup(t)
	ctx := context.Background()
	i, err := Add(ctx, newRepo(t, filepath.Join(t.TempDir(), "app")), "lnk")
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "wt")
	if err := os.Symlink(i.Path, link); err != nil {
		t.Fatal(err)
	}
	if err := Remove(ctx, link, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(i.Path); !os.IsNotExist(err) {
		t.Errorf("folder still there: %v", err)
	}
}

func TestAddRollsBackOnBadRepoLink(t *testing.T) {
	setup(t)
	ctx := context.Background()
	tmp := t.TempDir()
	repo := newRepo(t, filepath.Join(tmp, "app"))
	first, err := Add(ctx, repo, "first")
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(first.Path), ".repo")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmp, link); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(filepath.Dir(first.Path), "second")
	if _, err := Add(ctx, repo, "second"); err == nil {
		t.Fatal("Add with a .repo naming another folder succeeded")
	}
	if _, err := os.Stat(second); !os.IsNotExist(err) {
		t.Errorf("worktree kept: %v", err)
	}
	if out := gitT(t, repo, "branch", "--list", "second"); out != "" {
		t.Errorf("branch kept: %q", out)
	}
}

func TestIgnoresGitEnv(t *testing.T) {
	setup(t)
	tmp := t.TempDir()
	a := newRepo(t, filepath.Join(tmp, "a"))
	b := newRepo(t, filepath.Join(tmp, "b"))
	t.Setenv("GIT_DIR", filepath.Join(b, ".git"))
	t.Setenv("GIT_WORK_TREE", b)
	i, err := Add(context.Background(), a, "env")
	if err != nil {
		t.Fatal(err)
	}
	dotgit, err := os.ReadFile(filepath.Join(i.Path, ".git"))
	top, _ := filepath.EvalSymlinks(a)
	if err != nil || !strings.Contains(string(dotgit), filepath.Join(top, ".git", "worktrees")) {
		t.Errorf("worktree .git = %q, %v; want it under %s", dotgit, err, top)
	}
}

func TestErrorNamesSubcommand(t *testing.T) {
	setup(t)
	_, err := Changed(context.Background(), t.TempDir())
	if err == nil || !strings.HasPrefix(err.Error(), "git status: ") {
		t.Errorf("err = %v, want prefix \"git status: \"", err)
	}
}

func TestRemoveClean(t *testing.T) {
	setup(t)
	ctx := context.Background()
	i, err := Add(ctx, newRepo(t, filepath.Join(t.TempDir(), "app")), "clean")
	if err != nil {
		t.Fatal(err)
	}
	if err := Remove(ctx, i.Path, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(i.Path); !os.IsNotExist(err) {
		t.Errorf("folder still there: %v", err)
	}
}

func TestRemoveRefusals(t *testing.T) {
	setup(t)
	ctx := context.Background()
	repo := newRepo(t, filepath.Join(t.TempDir(), "app"))
	if err := Remove(ctx, repo, true); err == nil || err.Error() != "Can't remove the main checkout." {
		t.Errorf("main: %v", err)
	}
	i, err := Add(ctx, repo, "locked")
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "worktree", "lock", "--reason", "x", i.Path)
	if err := Remove(ctx, i.Path, true); err == nil || err.Error() != "Worktree is locked: x" {
		t.Errorf("locked: %v", err)
	}
	if _, err := os.Stat(i.Path); err != nil {
		t.Errorf("locked worktree removed: %v", err)
	}
}

func TestGuardDoesNotProtectRoot(t *testing.T) {
	root := setup(t)
	project := t.TempDir()
	d := control.NewGuard(project, nil, "").Decide(control.ToolCall{Tool: "Write", Paths: []string{filepath.Join(root, "x", "y", "file")}})
	if d.Deny {
		t.Errorf("write under the worktree root denied: %+v", d)
	}
}
