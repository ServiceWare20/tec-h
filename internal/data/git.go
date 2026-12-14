package data

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Commit is one row of the Git graph. Links is every chat that made it (plan S2.X), capped: LinksMore entries of chats
// already listed are left out. ThreadID, ThreadTitle, RunOrdinal and LinkGuess are Links[0], for older readers.
type Commit struct {
	Hash                  string
	Parents               []string
	Author                string
	When                  time.Time
	Refs                  []string
	Subject               string
	ThreadID, ThreadTitle string
	RunOrdinal            int
	LinkGuess             bool
	Links                 []ChatLink
	LinksMore             int
	committed             time.Time // committer time, for PRs merged on GitHub
}

// ChatLinks is the commit's log: Links, or the one chat an older tec-h sends, or nil.
func (c Commit) ChatLinks() []ChatLink {
	if len(c.Links) > 0 {
		return c.Links
	}
	if c.ThreadID == "" {
		return nil
	}
	return []ChatLink{{ThreadID: c.ThreadID, ThreadTitle: c.ThreadTitle, Run: c.RunOrdinal, Guess: c.LinkGuess}}
}

// Branch is a local or remote branch. Base is the branch a local one merges into ("" for main, master, dev, remote
// branches and when nothing says); BaseGuess marks a base read from the upstream or the history, not from a PR.
type Branch struct {
	Name, Upstream, Hash, Subject, Worktree, ThreadID, ThreadTitle string
	Remote, Head, Gone                                             bool
	Ahead, Behind                                                  int
	When                                                           time.Time
	Base                                                           string
	BaseGuess                                                      bool
}

// setBases gives each local branch its base: the base of the newest PR a chat recorded with it as head (recs: this
// repo's records); else, as a guess, the branch its upstream names when that is not its own name; else, as a guess,
// the shared branch its first-parent line meets first in the log, the one with fewest newer commits there.
func setBases(lg *GitLog, recs []prRecord) {
	prs := map[string]prRecord{}
	for _, r := range recs {
		if cur, ok := prs[r.head]; r.head != "" && r.base != "" && (!ok || r.linked.After(cur.linked)) {
			prs[r.head] = r
		}
	}
	idx := map[string]int{}
	for i, c := range lg.Commits {
		idx[c.Hash] = i
	}
	on := map[string]map[int]bool{} // shared branch (local or remote, by its short name) -> its commits in the log
	for _, b := range lg.Branches {
		name := b.Name
		if b.Remote {
			_, name, _ = strings.Cut(name, "/")
		}
		if !sharedBranches[name] {
			continue
		}
		if on[name] == nil {
			on[name] = map[int]bool{}
		}
		for stack := []string{b.Hash}; len(stack) > 0; {
			j, ok := idx[stack[len(stack)-1]]
			stack = stack[:len(stack)-1]
			if ok && !on[name][j] {
				on[name][j] = true
				stack = append(stack, lg.Commits[j].Parents...)
			}
		}
	}
	for i := range lg.Branches {
		b := &lg.Branches[i]
		if b.Remote || sharedBranches[b.Name] {
			continue
		}
		if r, ok := prs[b.Name]; ok {
			b.Base = r.base
			continue
		}
		if _, up, ok := strings.Cut(b.Upstream, "/"); ok && up != b.Name {
			b.Base, b.BaseGuess = up, true
			continue
		}
		b.Base = forkBase(lg, idx, on, b.Hash)
		b.BaseGuess = b.Base != ""
	}
}

// forkBase walks first parents from hash to the first commit on a shared branch and names that branch; "" when the
// line leaves the log first.
func forkBase(lg *GitLog, idx map[string]int, on map[string]map[int]bool, hash string) string {
	for j, ok := idx[hash]; ok; {
		best, fewest := "", len(lg.Commits)+1
		for _, s := range []string{"dev", "main", "master"} { // shortcut: a tie goes to dev, then main; weigh by tip distance if ties name the wrong base
			if !on[s][j] {
				continue
			}
			newer := 0
			for k := range on[s] {
				if k < j { // the log is newest first
					newer++
				}
			}
			if newer < fewest {
				best, fewest = s, newer
			}
		}
		if best != "" {
			return best
		}
		if len(lg.Commits[j].Parents) == 0 {
			return ""
		}
		j, ok = idx[lg.Commits[j].Parents[0]]
	}
	return ""
}

type GitLog struct {
	Commits            []Commit
	Branches           []Branch
	Head, WebBase      string
	Truncated, NotRepo bool
}

type FileDiff struct {
	Path           string
	Added, Deleted int
	Binary         bool
	Patch          string
}

type CommitDetail struct {
	Hash, Author, Message string
	When                  time.Time
	Files                 []FileDiff
	Cut                   bool
}

// GitReader is implemented by the local and remote backends; the UI type-asserts it.
type GitReader interface {
	GitLog(ctx context.Context, project, ref string) (GitLog, error) // ref "" = all branches, remotes, tags
	CommitDetail(ctx context.Context, project, hash string) (CommitDetail, error)
	PRs(ctx context.Context, project string) (PRList, error)
}

const (
	gitTimeout  = 5 * time.Second
	logMax      = 300
	patchLines  = 2000
	patchBytes  = 256 << 10
	gitFieldSep = "\x1f"
)

var (
	hashRe = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	// repoRe is a GitHub owner/repo; the parts may not be "." or "..", which the pattern alone allows.
	repoRe = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
)

func validRepo(s string) bool {
	if !repoRe.MatchString(s) {
		return false
	}
	owner, name, _ := strings.Cut(s, "/")
	return owner != "." && owner != ".." && name != "." && name != ".."
}

// gitCmd is git in project, argv only, never taking the index lock: agents commit in these repos.
func gitCmd(ctx context.Context, project string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", project, "-c", "core.quotepath=off", "--no-pager"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	cmd.WaitDelay = time.Second
	return cmd
}

var errNotRepo = errors.New("not a git repository")

// git runs one git call with the 5 s limit and returns stdout; a failure carries stderr's first line.
func git(ctx context.Context, project string, args ...string) ([]byte, error) {
	return gitInput(ctx, project, "", args...)
}

func gitInput(ctx context.Context, project, stdin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := gitCmd(ctx, project, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg, _, _ := strings.Cut(strings.TrimSpace(errb.String()), "\n")
		if strings.Contains(msg, "not a git repository") {
			return nil, errNotRepo
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", args[0], trim(msg))
	}
	return out.Bytes(), nil
}

func checkProject(project string) error {
	if !filepath.IsAbs(project) {
		return fmt.Errorf("invalid project path %q", trim(project))
	}
	return nil
}

// checkRef refuses a ref git could read as a flag, a range or anything but one branch, remote branch or tag name.
func checkRef(ctx context.Context, project, ref string) error {
	if err := flagLike(ref); err != nil {
		return err
	}
	if strings.ContainsFunc(ref, func(r rune) bool { return r <= ' ' }) {
		return fmt.Errorf("invalid ref %q", trim(ref))
	}
	if _, err := git(ctx, project, "check-ref-format", "--branch", ref); err != nil {
		return fmt.Errorf("invalid ref %q", trim(ref))
	}
	return nil
}

func (l *local) GitLog(ctx context.Context, project, ref string) (GitLog, error) {
	if err := checkProject(project); err != nil {
		return GitLog{}, err
	}
	args := []string{"log", "--decorate-refs-exclude=refs/t3", "--decorate-refs-exclude=refs/remotes/*/HEAD", "--date-order", "-n", strconv.Itoa(logMax + 1), "-z",
		"--format=%H%x1f%P%x1f%an%x1f%at%x1f%D%x1f%ct%x1f%s"}
	if ref == "" {
		// never --all: T3 keeps hundreds of checkpoint commits under refs/t3
		args = append(args, "--branches", "--remotes", "--tags")
	} else {
		if err := checkRef(ctx, project, ref); err != nil {
			return GitLog{}, err
		}
		args = append(args, ref, "--")
	}
	out, err := git(ctx, project, args...)
	if errors.Is(err, errNotRepo) {
		return GitLog{NotRepo: true}, nil
	}
	if err != nil {
		return GitLog{}, err
	}
	var lg GitLog
	for _, rec := range strings.Split(string(out), "\x00") {
		f := strings.SplitN(strings.TrimPrefix(rec, "\n"), gitFieldSep, 7)
		if len(f) != 7 {
			continue
		}
		c := Commit{Hash: f[0], Author: cleanText(f[2]), Subject: cleanText(f[6]), Parents: strings.Fields(f[1]), When: unixTime(f[3]), committed: unixTime(f[5])}
		for _, r := range strings.Split(f[4], ", ") {
			if r != "" {
				c.Refs = append(c.Refs, cleanText(r))
			}
		}
		lg.Commits = append(lg.Commits, c)
	}
	if len(lg.Commits) > logMax {
		lg.Commits, lg.Truncated = lg.Commits[:logMax], true
	}
	if lg.Branches, err = branches(ctx, project); err != nil {
		return GitLog{}, err
	}
	for _, b := range lg.Branches {
		if b.Head {
			lg.Head = b.Name
		}
	}
	// no origin is a normal case: no web links
	if u, err := git(ctx, project, "remote", "get-url", "origin"); err == nil {
		lg.WebBase = webBase(strings.TrimSpace(string(u)))
	}
	l.addLinks(ctx, project, &lg)
	return lg, nil
}

// unixTime is not named unix: guard_darwin.go imports golang.org/x/sys/unix.
func unixTime(s string) time.Time {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

var trackRe = regexp.MustCompile(`(ahead|behind) (\d+)`)

func branches(ctx context.Context, project string) ([]Branch, error) {
	out, err := git(ctx, project, "for-each-ref", "refs/heads", "refs/remotes",
		"--format=%(refname)%1f%(upstream:short)%1f%(upstream:track)%1f%(objectname)%1f%(subject)%1f%(worktreepath)%1f%(HEAD)%1f%(committerdate:unix)%1f%(symref)")
	if err != nil {
		return nil, err
	}
	var bs []Branch
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(line, gitFieldSep)
		if len(f) != 9 || f[8] != "" { // a symref such as origin/HEAD is not a branch of its own
			continue
		}
		b := Branch{Upstream: f[1], Hash: f[3], Subject: cleanText(f[4]), Worktree: f[5], Head: f[6] == "*", When: unixTime(f[7]), Gone: f[2] == "[gone]"}
		if name, ok := strings.CutPrefix(f[0], "refs/heads/"); ok {
			b.Name = name
		} else {
			b.Name, b.Remote = strings.TrimPrefix(f[0], "refs/remotes/"), true
		}
		for _, m := range trackRe.FindAllStringSubmatch(f[2], -1) {
			n, _ := strconv.Atoi(m[2])
			if m[1] == "ahead" {
				b.Ahead = n
			} else {
				b.Behind = n
			}
		}
		b.Name, b.Upstream = cleanText(b.Name), cleanText(b.Upstream)
		bs = append(bs, b)
	}
	return bs, nil
}

// webBase is https://github.com/<owner>/<repo> for a GitHub origin (https, ssh or scp form), else "".
// It is built from the parsed parts, so a token in the URL never reaches it.
func webBase(origin string) string {
	var host, path string
	if u, err := url.Parse(origin); err == nil && u.Host != "" {
		host, path = u.Hostname(), u.Path
	} else if user, rest, ok := strings.Cut(origin, "@"); ok && !strings.Contains(user, "/") {
		host, path, _ = strings.Cut(rest, ":")
	}
	repo := strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if !strings.EqualFold(host, "github.com") || !validRepo(repo) {
		return ""
	}
	return "https://github.com/" + repo
}

func (l *local) CommitDetail(ctx context.Context, project, hash string) (CommitDetail, error) {
	if err := checkProject(project); err != nil {
		return CommitDetail{}, err
	}
	if !hashRe.MatchString(hash) {
		return CommitDetail{}, fmt.Errorf("invalid commit hash %q", trim(hash))
	}
	out, err := git(ctx, project, "show", "-s", "--format=%H%x1f%an%x1f%at%x1f%B", hash, "--")
	if err != nil {
		return CommitDetail{}, err
	}
	f := strings.SplitN(string(out), gitFieldSep, 4)
	if len(f) != 4 {
		return CommitDetail{}, errors.New("git show: unexpected output")
	}
	d := CommitDetail{Hash: f[0], Author: cleanText(f[1]), When: unixTime(f[2]), Message: strings.TrimRight(f[3], "\n")}
	// a merge shows its diff against the first parent
	if out, err = git(ctx, project, "show", "--diff-merges=first-parent", "--numstat", "-z", "--format=", hash, "--"); err != nil {
		return CommitDetail{}, err
	}
	d.Files = numstat(string(out))
	patches, cut, err := patch(ctx, project, hash)
	if err != nil {
		return CommitDetail{}, err
	}
	d.Cut = cut
	for i := range d.Files {
		if i < len(patches) {
			d.Files[i].Patch = patches[i]
		}
	}
	return d, nil
}

// numstat reads `--numstat -z`: "added\tdeleted\tpath\0", or for a rename "added\tdeleted\t\0old\0new\0".
func numstat(out string) []FileDiff {
	var fs []FileDiff
	parts := strings.Split(out, "\x00")
	for i := 0; i < len(parts); i++ {
		f := strings.SplitN(strings.TrimPrefix(parts[i], "\n"), "\t", 3)
		if len(f) != 3 {
			continue
		}
		fd := FileDiff{Path: f[2], Binary: f[0] == "-"}
		fd.Added, _ = strconv.Atoi(f[0])
		fd.Deleted, _ = strconv.Atoi(f[1])
		if fd.Path == "" && i+2 < len(parts) {
			fd.Path = parts[i+2] // the new name
			i += 2
		}
		fd.Path = cleanText(fd.Path)
		fs = append(fs, fd)
	}
	return fs
}

// capWriter keeps the first patchLines lines or patchBytes bytes, then refuses more, which stops git.
type capWriter struct {
	buf   bytes.Buffer
	lines int
	cut   bool
}

var errPatchCut = errors.New("patch cut")

func (w *capWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		line := p
		if i >= 0 {
			line = p[:i+1]
		}
		if w.lines >= patchLines || w.buf.Len()+len(line) > patchBytes {
			w.cut = true
			return 0, errPatchCut
		}
		w.buf.Write(line)
		if i >= 0 {
			w.lines++
		}
		p = p[len(line):]
	}
	return n, nil
}

// patch returns each file's patch in numstat order, cut at 2000 lines or 256 KiB.
func patch(ctx context.Context, project, hash string) ([]string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := gitCmd(ctx, project, "show", "--diff-merges=first-parent", "--patch", "--format=", "--no-color", "--no-ext-diff", hash, "--")
	w := &capWriter{}
	var errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = w, &errb
	if err := cmd.Run(); err != nil && !w.cut {
		return nil, false, fmt.Errorf("git show: %s", trim(strings.TrimSpace(errb.String())))
	}
	var ps []string
	for s := w.buf.String(); s != ""; {
		i := strings.Index(s[1:], "\ndiff --git ")
		if i < 0 {
			ps = append(ps, s)
			break
		}
		ps, s = append(ps, s[:i+2]), s[i+2:]
	}
	return ps, w.cut, nil
}
