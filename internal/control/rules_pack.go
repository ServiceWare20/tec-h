package control

// The destructive pack's logic, ported from kenryu42/cc-safety-net (MIT, Copyright (c) 2026 J Liew):
// src/gate/analyzer/git/rules.ts, git/parse.ts, rm.ts, find.ts. tec-h anchors rm on the rules root,
// not the agent's cwd (plan G.1.3 divergence table).

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

var gitGlobalOptsWithValue = map[string]bool{"-c": true, "-C": true, "--git-dir": true, "--work-tree": true,
	"--namespace": true, "--super-prefix": true, "--config-env": true}

// git applies the git rules. As upstream, a repository in a temp folder (the cwd or -C) may discard its
// own local work, and a worktree in a temp folder may be force-removed.
func (s *shell) git(args []word, gitEnv bool) Decision {
	args, d := s.gitConfig(args)
	if d.Deny {
		return d
	}
	argv := make([]string, len(args))
	for i, w := range args {
		argv[i] = w.text
	}
	// The temp relaxation holds only for a repo the line moved into (cd, -C) from a workspace outside temp,
	// with no override of where the work tree or git dir is.
	dir, known := s.cwd, s.cwd != ""
	relax := !gitEnv && !s.g.inTemp(s.start)
	for i := 1; i+1 < len(args) && strings.HasPrefix(argv[i], "-"); i++ {
		switch {
		case argv[i] == "-C":
			abs, ok := absPath(argv[i+1], dir)
			dir, known = abs, ok && known && args[i+1].lit
		case argv[i] == "-c", strings.HasPrefix(argv[i], "--work-tree"), strings.HasPrefix(argv[i], "--git-dir"):
			relax = false
		}
		if gitGlobalOptsWithValue[argv[i]] {
			i++
		}
	}
	exists := func(p string) bool {
		abs, ok := absPath(p, dir)
		_, err := os.Stat(abs)
		return ok && known && err == nil
	}
	rule := gitRule(argv, exists)
	switch {
	case rule == "":
		return Decision{}
	case rule == "git.worktree-remove-force":
		if t := argv[len(argv)-1]; args[len(args)-1].lit && known && relax {
			if abs, ok := absPath(t, dir); ok && s.g.inTemp(abs) {
				return Decision{}
			}
		}
	case known && relax && s.g.inTemp(dir) && !strings.HasPrefix(rule, "git.push") && !strings.HasPrefix(rule, "git.branch") &&
		!strings.HasPrefix(rule, "git.tag") && !strings.HasPrefix(rule, "git.reflog") && !strings.HasPrefix(rule, "git.stash"):
		return Decision{}
	}
	return s.g.pack(rule)
}

// gitShellKey: a config key whose value git runs as a shell command (plan G.1.2 list, plus the other
// keys git documents as commands).
func gitShellKey(k string) bool {
	sec, _, _ := strings.Cut(k, ".")
	name := k[strings.LastIndexByte(k, '.')+1:]
	switch k {
	case "core.pager", "core.editor", "core.sshcommand", "core.fsmonitor", "core.askpass", "sequence.editor",
		"diff.external", "gpg.program":
		return true
	}
	return sec == "pager" || name == "helper" || name == "command" || name == "cmd"
}

// gitConfig checks git's -c and --config-env values: one git runs as shell text is re-parsed, core.hooksPath
// is denied (it points git at hooks the line can write), and a subcommand that names a non-! alias is
// replaced by the alias' words, so `-c alias.p='push --force' p` is a force push. Other keys are dropped.
func (s *shell) gitConfig(args []word) ([]word, Decision) {
	aliases := map[string]string{}
	sub := len(args)
	for i := 1; i < len(args); i++ {
		t := args[i].text
		if !args[i].lit || !strings.HasPrefix(t, "-") || t == "--" {
			sub = i
			if t == "--" && args[i].lit {
				sub = i + 1
			}
			break
		}
		val, attached := strings.CutPrefix(t, "--config-env=")
		if attached {
			t = "--config-env"
		} else if !gitGlobalOptsWithValue[t] {
			continue
		} else if i++; i >= len(args) || (t != "-c" && t != "--config-env") {
			continue
		} else if !args[i].lit {
			return args, s.g.builtin(ruleDynSource)
		} else {
			val = args[i].text
		}
		k, v, _ := strings.Cut(val, "=")
		k = strings.ToLower(k) // section and key names are case-insensitive
		alias, isAlias := strings.CutPrefix(k, "alias.")
		switch {
		case k == "core.hookspath":
			return args, s.g.pack("git.config-hooks-path")
		case t == "--config-env" && (isAlias || gitShellKey(k)): // the value is an environment variable's
			return args, s.g.builtin(ruleDynSource)
		case isAlias && !strings.HasPrefix(v, "!"):
			aliases[alias] = v
		case isAlias || gitShellKey(k):
			if d := s.reparse(strings.TrimPrefix(v, "!")); d.Deny {
				return args, d
			}
		}
	}
	if sub >= len(args) || !args[sub].lit {
		return args, Decision{}
	}
	v, ok := aliases[strings.ToLower(args[sub].text)]
	if !ok {
		return args, Decision{}
	}
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader("git "+v), "")
	if err != nil || len(f.Stmts) != 1 {
		return args, s.g.builtin(ruleUnparse)
	}
	ce, ok := f.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok {
		return args, s.g.builtin(ruleUnparse)
	}
	out := slices.Clone(args[:sub])
	for _, a := range ce.Args[1:] {
		out = append(out, s.word(a))
	}
	return append(out, args[sub+1:]...), Decision{} // shortcut: one level of alias, as a chain of aliases is rare
}

// gitRule is the pack rule id a git command line breaks, or "". exists says whether a checkout operand is
// a file in the working tree (then `git checkout <file>` restores it).
func gitRule(argv []string, exists func(string) bool) string {
	i := 1
	for i < len(argv) && strings.HasPrefix(argv[i], "-") && argv[i] != "--" {
		if gitGlobalOptsWithValue[argv[i]] {
			i++
		}
		i++
	}
	if i < len(argv) && argv[i] == "--" {
		i++
	}
	if i >= len(argv) {
		return ""
	}
	sub, rest := strings.ToLower(argv[i]), argv[i+1:]
	before, after, hasDD := splitDD(rest)
	short := shortOpts(before, "")
	long := func(opt string) bool {
		return slices.ContainsFunc(before, func(t string) bool { return gitLong(t, opt) })
	}
	switch sub {
	case "checkout":
		return gitCheckout(rest, before, hasDD, exists)
	case "switch":
		if long("--discard-changes") {
			return "git.switch-discard-changes"
		}
		if long("--force") || shortOpts(before, "cC")['f'] {
			return "git.switch-force"
		}
	case "restore":
		return gitRestore(rest)
	case "reset":
		for _, t := range rest {
			if gitLong(t, "--hard") {
				return "git.reset-hard"
			}
			if gitLong(t, "--merge") {
				return "git.reset-merge"
			}
		}
	case "clean":
		for _, t := range rest {
			if t == "-n" || gitLongExempt(t, "--dry-run") {
				return ""
			}
		}
		if slices.ContainsFunc(rest, func(t string) bool { return gitLong(t, "--force") }) || shortOpts(rest, "")['f'] {
			return "git.clean-force"
		}
	case "rm":
		force, cached, dry := false, false, false
		for _, t := range before {
			switch {
			case gitLongExempt(t, "--no-force"):
				force = false
			case gitLong(t, "--force"):
				force = true
			case gitLong(t, "--no-cached"):
				cached = false
			case gitLongExempt(t, "--cached"):
				cached = true
			case gitLong(t, "--no-dry-run"):
				dry = false
			case gitLongExempt(t, "--dry-run"):
				dry = true
			default:
				o := shortOpts([]string{t}, "")
				force, dry = force || o['f'], dry || o['n']
			}
		}
		if force && !cached && !dry {
			return "git.rm-force"
		}
	case "push":
		if long("--mirror") {
			return "git.push-mirror"
		}
		var refs []string
		for _, t := range before {
			if t != "" && !strings.HasPrefix(t, "-") {
				refs = append(refs, t)
			}
		}
		refs = append(refs, after...)
		if long("--force") || short['f'] || slices.ContainsFunc(refs, func(t string) bool { return strings.HasPrefix(t, "+") || strings.Contains(t, ":+") }) {
			return "git.push-force"
		}
		if long("--delete") || short['d'] || slices.ContainsFunc(refs, func(t string) bool { return len(t) > 1 && strings.HasPrefix(t, ":") }) {
			return "git.push-delete"
		}
	case "branch":
		del := short['D'] || short['d'] || long("--delete")
		force := short['D'] || short['f'] || long("--force")
		if del && force {
			return "git.branch-force-delete"
		}
	case "rebase":
		if long("--abort") {
			return "git.rebase-abort"
		}
	case "merge":
		if long("--abort") {
			return "git.merge-abort"
		}
	case "tag":
		if short['d'] || long("--delete") {
			return "git.tag-delete"
		}
	case "reflog":
		if len(rest) > 0 && rest[0] == "delete" {
			return "git.reflog-delete"
		}
	case "stash":
		for _, t := range rest {
			if t == "drop" {
				return "git.stash-drop"
			}
			if t == "clear" {
				return "git.stash-clear"
			}
		}
	case "worktree":
		if slices.Contains(before, "remove") && (long("--force") || short['f']) {
			return "git.worktree-remove-force"
		}
	}
	return ""
}

func gitCheckout(rest, before []string, hasDD bool, exists func(string) bool) string {
	short := shortOpts(before, "bBU")
	if slices.ContainsFunc(before, func(t string) bool { return gitLong(t, "--force") }) || short['f'] {
		return "git.checkout-force"
	}
	for _, t := range rest {
		if t == "-b" || t == "-B" || t == "--orphan" {
			return ""
		}
		if gitLong(t, "--pathspec-from-file") {
			return "git.checkout-pathspec-from-file"
		}
	}
	if hasDD {
		if slices.ContainsFunc(before, func(t string) bool { return !strings.HasPrefix(t, "-") }) {
			return "git.checkout-ref-path"
		}
		return "git.checkout-double-dash"
	}
	var pos []string
	withValue := map[string]bool{"-b": true, "-B": true, "--orphan": true, "--conflict": true, "--inter-hunk-context": true, "--pathspec-from-file": true, "--unified": true}
	for i := 0; i < len(rest); i++ {
		t := rest[i]
		switch {
		case !strings.HasPrefix(t, "-"):
			pos = append(pos, t)
		case withValue[t]:
			i++
		case t == "--recurse-submodules" || t == "--track" || t == "-t":
			modes := []string{"direct", "inherit"}
			if t == "--recurse-submodules" {
				modes = []string{"checkout", "on-demand"}
			}
			if i+1 < len(rest) && slices.Contains(modes, rest[i+1]) {
				i++
			}
		}
	}
	if len(pos) >= 2 {
		return "git.checkout-ambiguous"
	}
	if len(pos) == 0 || short['d'] || short['t'] || slices.ContainsFunc(rest, func(t string) bool {
		return gitLongExempt(t, "--detach") || gitLongExempt(t, "--track")
	}) {
		return ""
	}
	if op := pos[0]; op == "." || op == ".." || strings.HasPrefix(op, "./") || strings.HasPrefix(op, "../") ||
		strings.HasPrefix(op, "/") || strings.HasSuffix(op, "/") || strings.HasPrefix(op, ":") || strings.ContainsAny(op, "*?[") || exists(op) {
		return "git.checkout-double-dash"
	}
	return ""
}

func gitRestore(rest []string) string {
	pathspec, patch, worktree, explicit := false, false, true, false
	setLoc := func(wt *bool) {
		if !explicit {
			worktree, explicit = false, true
		}
		if wt != nil {
			worktree = *wt
		}
	}
	yes, no := true, false
	withValue := map[string]bool{"--source": true, "--conflict": true, "--unified": true, "--inter-hunk-context": true}
	for i := 0; i < len(rest); i++ {
		t := rest[i]
		switch {
		case t == "--":
			pathspec = pathspec || i+1 < len(rest)
			i = len(rest)
		case t == "--pathspec-from-file":
			pathspec = true
			i++
		case strings.HasPrefix(t, "--pathspec-from-file="):
			pathspec = true
		case t == "-h" || t == "--help" || t == "--version":
			return ""
		case t == "--staged" || t == "--no-staged":
			setLoc(nil)
		case t == "--worktree":
			setLoc(&yes)
		case t == "--no-worktree":
			setLoc(&no)
		case t == "--patch":
			patch = true
		case t == "--no-patch":
			patch = false
		case withValue[t]:
			i++
		case strings.HasPrefix(t, "--"):
		case t == "-" || !strings.HasPrefix(t, "-"):
			pathspec = true
		default:
			for j := 1; j < len(t); j++ {
				switch t[j] {
				case 'h':
					return ""
				case 'S':
					setLoc(nil)
				case 'W':
					setLoc(&yes)
				case 'p':
					patch = true
				case 's', 'U':
					if j == len(t)-1 {
						i++
					}
					j = len(t)
				}
			}
		}
	}
	if (!pathspec && !patch) || !worktree {
		return ""
	}
	if explicit {
		return "git.restore-worktree"
	}
	return "git.restore-unstaged"
}

func splitDD(ts []string) (before, after []string, found bool) {
	if i := slices.Index(ts, "--"); i >= 0 {
		return ts[:i], ts[i+1:], true
	}
	return ts, nil, false
}

// shortOpts collects the letters of short option clusters before "--"; a letter in withValue ends its cluster.
func shortOpts(ts []string, withValue string) map[byte]bool {
	m := map[byte]bool{}
	for _, t := range ts {
		if t == "--" {
			break
		}
		if !strings.HasPrefix(t, "-") || strings.HasPrefix(t, "--") || len(t) < 2 {
			continue
		}
		for j := 1; j < len(t); j++ {
			c := t[j]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
				break
			}
			m[c] = true
			if strings.IndexByte(withValue, c) >= 0 {
				break
			}
		}
	}
	return m
}

// gitLong: t is opt or an abbreviation git accepts (`--for` for `--force`), with or without `=value`.
func gitLong(t, opt string) bool {
	name, _, _ := strings.Cut(t, "=")
	return len(name) > 2 && strings.HasPrefix(opt, name)
}

// gitLongExempt is gitLong for options that make a command safe: a one-letter `--x` never counts.
func gitLongExempt(t, opt string) bool {
	name, _, _ := strings.Cut(t, "=")
	return len(name) != 3 && gitLong(t, opt)
}

// rm denies recursive deletes of root or home, of git metadata, of the project root or the current folder,
// and of anything outside the rules root other than the temp folders.
func (s *shell) rm(args []word) Decision {
	recursive, force := rmFlags(args)
	var targets []word
	dd := false
	for _, w := range args[1:] {
		switch {
		case dd || !(w.lit && strings.HasPrefix(w.text, "-") && w.text != "-"):
			targets = append(targets, w)
		case w.text == "--":
			dd = true
		}
	}
	if !recursive {
		for _, t := range targets {
			if t.lit && gitMetaFile(t.text) {
				return s.g.pack("rm.git-metadata")
			}
		}
		return Decision{}
	}
	if s.xargs && force {
		return s.g.pack("xargs.rm-recursive-force-dynamic")
	}
	for _, t := range targets {
		if d := s.rmTarget(t); d.Deny {
			return d
		}
	}
	return Decision{}
}

func (s *shell) rmTarget(t word) Decision {
	if len(t.alts) > 1 { // a brace word: every alternative is a target of its own
		for _, a := range t.alts {
			if w := patWord(a, t.lit); w.text != "" {
				if d := s.rmTarget(w); d.Deny {
					return d
				}
			}
		}
		return Decision{}
	}
	home := s.g.home
	if !t.lit || t.glob {
		pre := t.text
		if i := strings.IndexAny(pre, "*?["); i >= 0 {
			pre = pre[:i]
		}
		if t.lit && t.glob { // `/*`, `~/*`: the folder itself
			if abs, ok := absPath(strings.TrimSuffix(pre, "/"), s.cwd); ok && pre != "" && (abs == "/" || abs == home) {
				return s.g.pack("rm.recursive-force-root-or-home")
			}
		}
		if pre == "" {
			if !t.lit && s.cwd == home && s.g.Root != home {
				return s.g.pack("rm.recursive-force-home-cwd")
			}
			return Decision{} // upstream allows a dynamic target outside strict mode
		}
		abs, ok := absPrefix(pre, s.cwd)
		if !ok {
			return s.g.pack("rm.recursive-force-outside-cwd")
		}
		return s.rmPath(strings.TrimSuffix(abs, "/"), true)
	}
	abs, ok := absPath(t.text, s.cwd)
	if !ok {
		return s.g.pack("rm.recursive-force-outside-cwd")
	}
	if slices.Contains(strings.Split(filepath.ToSlash(t.text), "/"), ".git") {
		return s.g.pack("rm.git-metadata")
	}
	return s.rmPath(abs, false)
}

// patWord is one brace alternative (a match pattern, quoted metacharacters escaped) as a word.
func patWord(pat string, lit bool) word {
	var b strings.Builder
	w := word{lit: lit}
	for i := 0; i < len(pat); i++ {
		c := pat[i]
		if c == '\\' && i+1 < len(pat) {
			i++
			c = pat[i]
		} else if c == '*' || c == '?' || c == '[' {
			w.glob = true
		}
		b.WriteByte(c)
	}
	w.text = b.String()
	return w
}

// rmFlags reads rm's -r/-R/--recursive and -f/--force options (before any --).
func rmFlags(args []word) (recursive, force bool) {
	for _, w := range args[1:] {
		t := w.text
		if t == "--" {
			break
		}
		switch {
		case !w.lit || !strings.HasPrefix(t, "-"):
		case t == "--recursive":
			recursive = true
		case t == "--force":
			force = true
		case !strings.HasPrefix(t, "--"):
			recursive = recursive || strings.ContainsAny(t, "rR")
			force = force || strings.Contains(t, "f")
		}
	}
	return recursive, force
}

// rmPath classifies one recursive-delete target; prefix: only its start is known (glob or expansion after it).
func (s *shell) rmPath(abs string, prefix bool) Decision {
	home, root := s.g.home, s.g.Root
	switch {
	case abs == "/" || abs == home:
		if prefix {
			if s.g.inTemp(abs) {
				return Decision{}
			}
			return s.g.pack("rm.recursive-force-outside-cwd")
		}
		return s.g.pack("rm.recursive-force-root-or-home")
	case s.g.inTemp(abs):
		return Decision{}
	case !prefix && (abs == root || abs == s.cwd):
		return s.g.pack("rm.recursive-force-cwd-self")
	case s.cwd == home && root != home:
		return s.g.pack("rm.recursive-force-home-cwd")
	case within(abs, root) && (prefix || abs != root):
		return Decision{}
	}
	return s.g.pack("rm.recursive-force-outside-cwd")
}

// gitMetaFile: a non-recursive rm of a file git needs (hooks, config, HEAD).
func gitMetaFile(p string) bool {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(p)), "/")
	i := slices.Index(parts, ".git")
	if i < 0 || i == len(parts)-1 {
		return false
	}
	next := parts[i+1]
	return next == "hooks" || (i+2 == len(parts) && (next == "config" || next == "HEAD"))
}

// inTemp: abs is inside a temp folder, both as written and with its symlinks resolved (a link in /tmp to
// another folder is not scratch). The home and the root are never scratch, even when they sit in one.
func (g *Guard) inTemp(abs string) bool {
	return g.inTempLexical(abs) && g.inTempLexical(resolveExisting(abs))
}

func (g *Guard) inTempLexical(abs string) bool {
	if within(abs, g.home) || within(abs, g.Root) {
		return false
	}
	dirs := []string{"/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp"}
	if t := os.Getenv("TMPDIR"); filepath.IsAbs(t) {
		dirs = append(dirs, filepath.Clean(t), resolveExisting(filepath.Clean(t)))
	}
	for _, d := range dirs {
		if abs != d && within(abs, d) {
			return true
		}
	}
	return false
}

// find denies -delete unless every starting point is a temp folder, and -exec rm -rf; every -exec
// command is checked as a command of its own, with {} as input it gets at run time.
func (s *shell) find(args []word) Decision {
	i := 1
	for i < len(args) && (args[i].text == "-H" || args[i].text == "-L" || args[i].text == "-P") {
		i++
	}
	var starts []word
	for ; i < len(args); i++ {
		t := args[i].text
		if args[i].lit && (strings.HasPrefix(t, "-") || t == "!" || t == "(" || t == ")") {
			break
		}
		starts = append(starts, args[i])
	}
	follow := slices.ContainsFunc(args, func(w word) bool { return w.text == "-L" || w.text == "-follow" })
	for j := i; j < len(args); j++ {
		switch args[j].text {
		case "-delete": // allowed only below the current folder inside the root, or in a temp folder the line moved to
			if follow || len(starts) == 0 || slices.ContainsFunc(starts, func(w word) bool {
				abs, ok := absPath(w.text, s.cwd)
				scoped := ok && (s.g.inTemp(abs) && !s.g.inTemp(s.start) ||
					abs != s.cwd && abs != s.g.Root && within(abs, s.g.Root) && within(abs, s.cwd))
				return !w.lit || w.glob || !scoped
			}) {
				return s.g.pack("find.delete")
			}
		case "-exec", "-execdir", "-ok", "-okdir":
			k := j + 1
			for k < len(args) && args[k].text != ";" && args[k].text != "+" {
				k++
			}
			inner := make([]word, 0, k-j-1)
			for _, w := range args[j+1 : k] {
				if strings.Contains(w.text, "{}") {
					w = word{text: w.text[:strings.Index(w.text, "{}")]}
				}
				inner = append(inner, w)
			}
			if len(inner) > 0 && inner[0].lit && filepath.Base(inner[0].text) == "rm" {
				if r, f := rmFlags(inner); r && f {
					return s.g.pack("find.exec-rm-recursive-force")
				}
			}
			if d := s.command(inner, cmdIO{}); d.Deny {
				return d
			}
			j = k
		}
	}
	return Decision{}
}
