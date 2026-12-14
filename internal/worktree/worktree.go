// Package worktree wraps `git worktree` for chats that run on their own branch (plan R2.WT §WT.K).
// Removal rules follow T3's worktreeRemoval.ts: untracked files count as changes, and nothing is forced
// or deleted unless the caller asks for it.
package worktree

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

// ErrDirty is Remove(…, false) on a worktree with changes or untracked files.
var ErrDirty = errors.New("worktree has changes")

// repoLink sits beside a repo's worktrees and links to its main checkout.
const repoLink = ".repo"

var errNotRepo = errors.New("Not a git repository.") //nolint:staticcheck // exact UI copy (plan R2.WT)

// Info is one worktree Add made.
type Info struct{ Path, Branch, Base string }

// Root is the folder every worktree lives under: never State() or <project>/.tec-h, which Guard protects.
func Root() string {
	if d := paths.Data(); d != "" {
		return filepath.Join(d, "worktrees")
	}
	return ""
}

// NewBranch is a default branch name: tec-h/ and 6 random hex.
func NewBranch() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return "tec-h/" + hex.EncodeToString(b)
}

// git runs one git call in dir with a timeout and returns stdout; a failure carries stderr's first line.
func git(ctx context.Context, timeout time.Duration, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "core.quotepath=off", "--no-pager"}, args...)...)
	// A caller's GIT_DIR or GIT_WORK_TREE would point git at another repo than dir.
	for _, kv := range os.Environ() {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); line != "" {
			return out, fmt.Errorf("git %s: %s", subcommand(args), line)
		}
		return out, fmt.Errorf("git %s: %w", subcommand(args), err)
	}
	return out, nil
}

// subcommand is the first argument after any leading "-c k=v" pairs.
func subcommand(args []string) string {
	for len(args) > 2 && args[0] == "-c" {
		args = args[2:]
	}
	return args[0]
}

func git30(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := git(ctx, 30*time.Second, dir, args...)
	return strings.TrimSpace(string(out)), err
}

// ValidateBranch refuses a name git would not take as a new branch in project, or one that already exists,
// with the build spec's copy (DESIGN-worktrees.md §3).
func ValidateBranch(ctx context.Context, project, name string) error {
	invalid := fmt.Errorf("%q is not a valid branch name.", name) //nolint:staticcheck // exact UI copy
	if project == "" {
		return errNotRepo
	}
	// A leading "-" would read as an option; "@{" is expanded by check-ref-format --branch; "@" alone is HEAD;
	// "refs/" would nest; 250 bytes keeps the folder (Add) and git's "<name>.lock" under the 255-byte NAME_MAX.
	if name == "" || name == "@" || len(name) > 250 || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "refs/") || strings.Contains(name, "@{") {
		return invalid
	}
	if got, err := git30(ctx, project, "check-ref-format", "--branch", name); err != nil || got != name {
		return invalid
	}
	_, err := git30(ctx, project, "show-ref", "--verify", "--quiet", "refs/heads/"+name)
	var ee *exec.ExitError
	switch {
	case err == nil:
		return fmt.Errorf("branch %s already exists", name)
	case errors.As(err, &ee) && ee.ExitCode() == 1: // "not found"; any stderr would have replaced the wrapped error
		return nil
	}
	return err
}

// Add makes a worktree of project's repo on a new branch cut from the current branch (else HEAD),
// in <Root>/<repo base>-<6 hex of the top level's sha256>/<branch, "/" as "-">.
func Add(ctx context.Context, project, branch string) (Info, error) {
	top, err := git30(ctx, project, "rev-parse", "--show-toplevel")
	if err != nil || top == "" {
		return Info{}, errNotRepo
	}
	if err := ValidateBranch(ctx, top, branch); err != nil {
		return Info{}, err
	}
	base, err := git30(ctx, top, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil || base == "" {
		if base, err = git30(ctx, top, "rev-parse", "--verify", "HEAD"); err != nil {
			return Info{}, err
		}
	}
	root := Root()
	if root == "" {
		return Info{}, errors.New("no home folder for worktrees")
	}
	sum := sha256.Sum256([]byte(top))
	dir := filepath.Join(root, filepath.Base(top)+"-"+hex.EncodeToString(sum[:3]), strings.ReplaceAll(branch, "/", "-"))
	if _, err := os.Lstat(dir); err == nil {
		return Info{}, fmt.Errorf("folder %s already exists", filepath.Base(dir))
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return Info{}, err
	}
	if _, err := git30(ctx, top, "worktree", "add", "-q", "-b", branch, "--", dir, base); err != nil {
		_ = os.Remove(filepath.Dir(dir)) // only when empty: never RemoveAll here
		return Info{}, err
	}
	// .repo names the main checkout, so Remove can clear a worktree whose folder was deleted by hand.
	// No branch maps to ".repo": check-ref-format refuses a component starting with ".".
	link := filepath.Join(filepath.Dir(dir), repoLink)
	err = os.Symlink(top, link)
	if errors.Is(err, fs.ErrExist) {
		if got, _ := os.Readlink(link); got == top {
			err = nil
		} else {
			err = fmt.Errorf("%s names %q, not %q", link, got, top)
		}
	}
	if err != nil { // roll back: the caller gets no Info to clean up with
		_, _ = git30(ctx, top, "worktree", "remove", "--force", "--", dir)
		_ = DeleteBranch(ctx, top, branch)
		return Info{}, err
	}
	return Info{Path: dir, Branch: branch, Base: base}, nil
}

// Changed lists the worktree's changed and untracked files, whatever the repo's showUntrackedFiles says.
func Changed(ctx context.Context, path string) ([]string, error) {
	out, err := git(ctx, 30*time.Second, path, "status", "--porcelain", "-z", "--untracked-files=all") // every file, so the confirm's count is true
	if err != nil {
		return nil, err
	}
	var files []string
	fields := strings.Split(string(out), "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) < 4 {
			continue
		}
		files = append(files, f[3:])
		if strings.ContainsAny(f[:2], "RC") { // a rename or copy (staged or not) is followed by its old path
			i++
		}
	}
	return files, nil
}

// Remove removes a linked worktree. It refuses the main checkout and a locked worktree, returns ErrDirty
// for changes unless force, and never deletes the branch.
func Remove(ctx context.Context, path string, force bool) error {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return removeGone(ctx, path, force)
	}
	if r, err := filepath.EvalSymlinks(path); err == nil {
		path = r
	}
	b, err := os.ReadFile(filepath.Join(path, ".git"))
	if err != nil {
		if fi, serr := os.Stat(filepath.Join(path, ".git")); serr == nil && fi.IsDir() {
			return errors.New("Can't remove the main checkout.") //nolint:staticcheck // exact UI copy
		}
		return errNotRepo
	}
	admin, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if !ok {
		return errNotRepo
	}
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(path, admin)
	}
	if reason, err := os.ReadFile(filepath.Join(admin, "locked")); err == nil {
		if r := strings.TrimSpace(string(reason)); r != "" {
			return fmt.Errorf("Worktree is locked: %s", r) //nolint:staticcheck // exact UI copy
		}
		return errors.New("Worktree is locked.") //nolint:staticcheck // exact UI copy
	}
	common, err := git30(ctx, path, "rev-parse", "--git-common-dir") // no --path-format: git 2.17 lacks it
	if err != nil {
		return err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(path, common) // path is symlink-resolved above: git answers from its physical cwd
	}
	if !force {
		files, err := Changed(ctx, path)
		if err != nil {
			return err
		}
		if len(files) > 0 {
			return ErrDirty
		}
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	// Run from the common dir: git refuses to remove the worktree it runs in.
	_, err = git(ctx, 2*time.Minute, common, append(args, "--", path)...)
	return err
}

// removeGone clears the entry of a tec-h worktree whose folder was deleted by hand: only under Root, only
// in the repo .repo names, and only when that repo lists it. Needs git >= 2.18 (remove of a missing folder).
func removeGone(ctx context.Context, path string, force bool) error {
	gone := fmt.Errorf("worktree folder %s is gone and its repository is unknown", path)
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	root, rerr := filepath.EvalSymlinks(Root())
	if err != nil || rerr != nil || filepath.Dir(parent) != root {
		return gone
	}
	top, err := os.Readlink(filepath.Join(parent, repoLink))
	if err != nil {
		return gone
	}
	target := filepath.Join(parent, filepath.Base(path))
	list, err := git30(ctx, top, "worktree", "list", "--porcelain")
	if err != nil || !strings.Contains(list+"\n", "worktree "+target+"\n") {
		return gone
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	_, err = git(ctx, 2*time.Minute, top, append(args, "--", target)...)
	return err
}

// DeleteBranch deletes a merged branch (git branch -d, never -D); only for the branch a refused start made.
func DeleteBranch(ctx context.Context, project, branch string) error {
	_, err := git30(ctx, project, "branch", "-q", "-d", "--", branch)
	return err
}
