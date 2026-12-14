package control

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

const (
	reasonState = "Guard state is protected; change it in tec-h, not from an agent"
	reasonHooks = "Guard's hooks live here; edit it yourself, outside an agent"
	reasonBin   = "the tec-h binary is protected; rebuild or install it yourself, outside an agent"
	// reasonRunTime: a write to a path only known when the command runs (plan G.1.1, TB1).
	reasonRunTime  = "this command writes to a path only known when it runs, which could be Guard state; name the path literally"
	reasonAncestor = "this copies into a folder that holds Guard files (.tec-h, …); copy into a subfolder instead"
)

// Guard is what one decision needs: the rules root, its rules, the tec-h binary and the built-in
// protected paths, which no rules file can turn off (plan G.1.1).
type Guard struct {
	Root      string
	Rules     *Rules // nil: no rules file, built-in rules and the destructive pack only
	Bin       string // resolved path of the running tec-h binary
	home      string
	mainRoot  string // a linked worktree's main checkout ("" = none): protect globs anchor here too (R2.WT.G)
	protected []protectedPath
	tails     []tail
}

type protectedPath struct{ path, reason string }

// tail is a protected path's home- or root-relative part (case-folded): a run-time word whose source
// text holds it reaches the path in any position (TB1).
type tail struct {
	text string
	p    *protectedPath
}

// NewGuard lists the built-in protected paths for root: <root>/.tec-h, tec-h's config and state, T3's
// userdata, the binary, and every Claude settings file that can hold Guard's hooks (user, $CLAUDE_CONFIG_DIR,
// each Claude home in accounts.json, the project's .claude/settings.json and settings.local.json), and
// Codex's hooks.json and config.toml (~/.codex, $CODEX_HOME, each Codex home in accounts.json).
func NewGuard(root string, rules *Rules, bin string) *Guard {
	home, _ := os.UserHomeDir()
	g := &Guard{Root: filepath.Clean(root), Rules: rules, Bin: bin, home: home}
	add := func(p, reason string) {
		if p == "" || !filepath.IsAbs(p) {
			return
		}
		p = filepath.Clean(p)
		g.protected = append(g.protected, protectedPath{p, reason})
		if r := resolveExisting(p); r != p {
			g.protected = append(g.protected, protectedPath{r, reason})
		}
	}
	add(filepath.Join(g.Root, ".tec-h"), reasonState)
	add(paths.Config(), reasonState)
	add(paths.State(), reasonState)
	if home != "" {
		add(filepath.Join(home, ".t3", "userdata"), reasonState)
		add(filepath.Join(home, ".claude", "settings.json"), reasonHooks)
	}
	add(bin, reasonBin)
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		add(filepath.Join(d, "settings.json"), reasonHooks)
	}
	for _, d := range guardAccountHomes("claude") {
		add(filepath.Join(d, "settings.json"), reasonHooks)
	}
	// Codex reads its hooks and their trust from hooks.json and config.toml (DECISION after QUESTION R2.P).
	codexHomes := guardAccountHomes("codex")
	if home != "" {
		codexHomes = append(codexHomes, filepath.Join(home, ".codex"))
	}
	if d := os.Getenv("CODEX_HOME"); d != "" {
		codexHomes = append(codexHomes, d)
	}
	for _, d := range codexHomes {
		add(filepath.Join(d, "hooks.json"), reasonHooks)
		add(filepath.Join(d, "config.toml"), reasonHooks)
	}
	add(filepath.Join(g.Root, ".claude", "settings.json"), reasonHooks)
	add(filepath.Join(g.Root, ".claude", "settings.local.json"), reasonHooks)
	g.buildTails()
	return g
}

// buildTails (re)builds every protected path's tail, so each points into the current protected slice.
func (g *Guard) buildTails() {
	g.tails = g.tails[:0]
	for i := range g.protected {
		p := &g.protected[i]
		t := p.path
		for _, base := range []string{g.Root, g.home} {
			if r, err := filepath.Rel(base, p.path); base != "" && err == nil && within(p.path, base) && r != "." {
				t = r
				break
			}
		}
		g.tails = append(g.tails, tail{fold(t), p})
	}
}

// guardAccountHomes reads one provider's homes from accounts.json ({label, provider, dir} entries, R3.S4).
// A missing or unreadable file gives none; their folders under ~/.config/tec-h are protected anyway.
func guardAccountHomes(provider string) []string {
	b, err := os.ReadFile(filepath.Join(paths.Config(), "accounts.json"))
	if err != nil {
		return nil
	}
	var accounts []struct{ Provider, Dir string }
	if json.Unmarshal(b, &accounts) != nil {
		return nil
	}
	var dirs []string
	for _, a := range accounts {
		if a.Provider == provider && a.Dir != "" {
			dirs = append(dirs, a.Dir)
		}
	}
	return dirs
}

// ReachesProtected reports whether the shell word (its source text, e.g. `~/.config/tec-?/x`) can name a
// built-in protected path when run from cwd ("" = unknown). A word the parser rejects counts as reaching.
func (g *Guard) ReachesProtected(word, cwd string) bool {
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(": "+word), "")
	if err != nil || len(f.Stmts) != 1 {
		return true
	}
	ce, ok := f.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok || len(ce.Args) != 2 {
		return true
	}
	return g.reaches(g.word(ce.Args[1], nil), cwd, false, true) != nil
}

var runTimeWrite = protectedPath{reason: reasonRunTime}

// reaches returns the protected path the word can name, or nil. ancestors: a literal word naming a folder
// that holds a protected path counts too (rm and mv targets). write: the word is a write target. A run-time
// word reaches only as a write target or when its source names a protected tail (plan G.1.1, TB1).
func (g *Guard) reaches(w word, cwd string, ancestors, write bool) *protectedPath {
	if w.wild {
		return &runTimeWrite
	}
	if runTime(w, cwd) {
		src := w.src
		if w.lit {
			src = fold(w.text)
		}
		for _, t := range g.tails {
			if strings.Contains(src, t.text) {
				return t.p
			}
		}
		if write {
			return &runTimeWrite
		}
		return nil
	}
	for i := range g.protected {
		p := &g.protected[i]
		if g.wordReaches(w, cwd, p.path, ancestors) {
			return p
		}
	}
	return nil
}

func (g *Guard) wordReaches(w word, cwd, prot string, ancestors bool) bool {
	switch {
	case !w.lit: // literal prefix: could the rest of the word complete it to prot or below?
		pre := w.text
		if i := strings.IndexAny(pre, "*?["); i >= 0 && w.glob {
			pre = pre[:i]
		}
		if pre == "" {
			return true
		}
		abs, ok := absPrefix(pre, cwd)
		if !ok {
			return true
		}
		return strings.HasPrefix(fold(prot), fold(abs)) || within(abs, prot) || within(resolveExisting(abs), prot)
	case w.glob:
		for _, pat := range w.alts {
			abs, ok := absPath(pat, cwd)
			if !ok || globReaches(abs, prot, w.dots, w.leaf) {
				return true
			}
		}
		return false
	default:
		abs, ok := absPath(w.text, cwd)
		if !ok {
			return true
		}
		for _, a := range []string{abs, resolveExisting(abs), physical(joinRaw(cwd, w.text))} {
			if within(a, prot) || (ancestors && within(prot, a)) {
				return true
			}
		}
		return false
	}
}

// runTime: a word only known when the command runs: not literal with an empty literal prefix, or relative
// in an unknown folder (plan G.1.1).
func runTime(w word, cwd string) bool {
	switch {
	case !w.lit:
		pre := w.text
		if i := strings.IndexAny(pre, "*?["); i >= 0 && w.glob {
			pre = pre[:i]
		}
		return pre == "" || (cwd == "" && !filepath.IsAbs(pre))
	case cwd != "":
		return false
	case w.glob:
		for _, a := range w.alts {
			if !filepath.IsAbs(a) {
				return true
			}
		}
		return false
	}
	return !filepath.IsAbs(w.text)
}

// globReaches: every component the pattern and prot share matches, so the pattern can name prot,
// something under it, or a folder holding it. `**` matches any number of components. A component that
// does not start with `.` never matches one that does, unless dots (the line sets GLOBIGNORE). leaf: the
// pattern names only its own depth (a copied file), so a shorter pattern never reaches.
func globReaches(pat, prot string, dots, leaf bool) bool {
	pc, rc := strings.Split(fold(pat), "/"), strings.Split(fold(prot), "/")
	if leaf && len(pc) < len(rc) && !slices.ContainsFunc(pc, func(c string) bool { return strings.Contains(c, "**") }) {
		return false
	}
	for i := 0; i < len(pc) && i < len(rc); i++ {
		if !dots && strings.HasPrefix(rc[i], ".") && !strings.HasPrefix(pc[i], ".") {
			return false
		}
		if strings.Contains(pc[i], "**") {
			return true
		}
		if ok, err := path.Match(pc[i], rc[i]); err != nil || !ok {
			return err != nil
		}
	}
	return true
}

// absPath makes p absolute against cwd; false when p is relative and cwd is unknown.
func absPath(p, cwd string) (string, bool) {
	if !filepath.IsAbs(p) {
		if cwd == "" {
			return "", false
		}
		p = filepath.Join(cwd, p)
	}
	return filepath.Clean(p), true
}

// absPrefix is absPath for a word's literal prefix: the folder part is cleaned and resolved, the
// unfinished last element is kept as typed ("~/.config/tec-" stays a prefix of "~/.config/tec-h").
func absPrefix(pre, cwd string) (string, bool) {
	dir, last := pre, ""
	if i := strings.LastIndex(pre, "/"); i >= 0 {
		dir, last = pre[:i+1], pre[i+1:]
	} else {
		dir = "."
		last = pre
	}
	if _, ok := absPath(dir, cwd); !ok {
		return "", false
	}
	d := physical(joinRaw(cwd, dir))
	if last == "" || last == "." || last == ".." {
		return filepath.Join(d, last) + "/", true
	}
	return strings.TrimSuffix(d, "/") + "/" + last, true
}

// joinRaw is p against cwd without cleaning, so `..` stays for physical to apply after symlinks.
func joinRaw(cwd, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return cwd + "/" + p
}

// physical resolves an absolute path element by element as the kernel does: an existing symlink is
// replaced by its target before a later `..` applies; elements that do not exist are kept as written.
func physical(p string) string {
	out, parts := "/", strings.Split(p, "/")
	for links := 0; len(parts) > 0; {
		e := parts[0]
		parts = parts[1:]
		switch e {
		case "", ".":
			continue
		case "..":
			out = filepath.Dir(out)
			continue
		}
		next := filepath.Join(out, e)
		if t, err := os.Readlink(next); err == nil && links < 40 {
			links++
			if filepath.IsAbs(t) {
				out = "/"
			}
			parts = append(strings.Split(t, "/"), parts...)
			continue
		}
		out = next
	}
	return out
}

// resolveExisting resolves symlinks in the longest existing leading part of p and keeps the rest.
func resolveExisting(p string) string {
	rest := ""
	for cur := p; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// within: a is p or below it, compared case-insensitively (APFS default; on Linux the fold only adds denies).
func within(a, p string) bool {
	a, p = fold(a), fold(strings.TrimSuffix(p, "/"))
	return a == p || strings.HasPrefix(a, p+"/")
}

func fold(s string) string { return strings.ToLower(s) }
