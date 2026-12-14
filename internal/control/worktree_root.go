package control

import (
	"os"
	"path/filepath"
	"strings"
)

// MainCheckout maps a linked git worktree to its main checkout, or returns root (see worktreeLink).
func MainCheckout(root string) string {
	if main, _, ok := worktreeLink(root); ok {
		return main
	}
	return root
}

// worktreeLink accepts only git's own layout: <root>/.git is a file `gitdir: <common>/worktrees/<name>`,
// that admin folder's commondir names <common> (a folder named .git) and its gitdir file points back to
// <root>/.git. Relative paths resolve against their own file's folder, as git writes them. Anything else
// (a main checkout, submodule, unreadable or odd files) is not a worktree. A forged link can only add the
// linked folder's rules: the root's own always apply (tie-break R2WT-G). File reads only: no git process
// in the hook's time budget.
func worktreeLink(root string) (main, admin string, ok bool) {
	dotgit := filepath.Join(root, ".git")
	gitdir, ok := strings.CutPrefix(readLine(dotgit), "gitdir:")
	if !ok {
		return "", "", false
	}
	admin = relTo(root, strings.TrimSpace(gitdir))
	c := readLine(filepath.Join(admin, "commondir"))
	back := readLine(filepath.Join(admin, "gitdir"))
	if c == "" || back == "" {
		return "", "", false
	}
	common := relTo(admin, c)
	if filepath.Base(common) != ".git" || realPath(filepath.Dir(admin)) != realPath(filepath.Join(common, "worktrees")) ||
		realPath(relTo(admin, back)) != realPath(dotgit) {
		return "", "", false
	}
	if fi, err := os.Lstat(common); err != nil || !fi.IsDir() {
		return "", "", false
	}
	return filepath.Dir(common), admin, true
}

// readLine returns a small file's trimmed text, "" when unreadable (a folder included).
func readLine(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func relTo(dir, p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return filepath.Clean(p)
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// protectGitLink protects <root>/.git unless it is a folder: a file there (or a new one) would choose
// where the rules load from (code-check-R2WT-G-r1 #1).
func (g *Guard) protectGitLink() {
	p := filepath.Join(g.Root, ".git")
	if fi, err := os.Lstat(p); err == nil && fi.IsDir() {
		return
	}
	g.protect(protectedPath{p, reasonState})
}

// alsoProtect anchors the project's protect globs at the main checkout too, and protects its Guard state,
// its Claude settings and the worktree's admin files the way NewGuard protects the root's.
func (g *Guard) alsoProtect(main, admin string) {
	g.mainRoot = filepath.Clean(main)
	g.protect(
		protectedPath{filepath.Join(g.mainRoot, ".tec-h"), reasonState},
		protectedPath{filepath.Join(g.mainRoot, ".claude", "settings.json"), reasonHooks},
		protectedPath{filepath.Join(g.mainRoot, ".claude", "settings.local.json"), reasonHooks},
		protectedPath{filepath.Join(admin, "gitdir"), reasonState},
		protectedPath{filepath.Join(admin, "commondir"), reasonState},
	)
}

// protect adds paths (and their resolved twins) and rebuilds the tails.
func (g *Guard) protect(ps ...protectedPath) {
	for _, p := range ps {
		g.protected = append(g.protected, p)
		if r := resolveExisting(p.path); r != p.path {
			g.protected = append(g.protected, protectedPath{r, p.reason})
		}
	}
	g.buildTails()
}
