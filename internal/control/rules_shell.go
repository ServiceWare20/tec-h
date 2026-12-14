package control

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// word is what one shell word can be. lit: no expansion beyond ~, $HOME and variables set to a literal
// earlier in the same command line, and text is its value; otherwise text is the literal part before the
// first expansion. glob: unquoted * ? [ or a brace group; alts then holds the brace alternatives as match
// patterns (quoted metacharacters escaped).
type word struct {
	text string
	lit  bool
	glob bool
	alts []string
	src  string // not literal: the source text, ~ and $HOME expanded, case-folded (TB1 tail rule)
	dots bool   // a glob may match dot entries (the line sets GLOBIGNORE)
	leaf bool   // a glob names exactly its own depth, never a folder holding a protected path
	wild bool   // a brace word too big to expand: reaches a protected path in every position
}

var dynamicWord = word{} // input a command gets at run time (xargs, find -exec {})

// wordEnv is what a word's expansion knows: line-set variables, the home ("" = unknown), the current
// folder for ~+ ("" = unknown) and whether unquoted variables may split anywhere (IFS set on the line).
type wordEnv struct {
	vars    map[string]string
	home    string
	cwd     string
	noSplit bool
}

func (g *Guard) word(w *syntax.Word, vars map[string]string) word {
	return g.wordIn(w, wordEnv{vars: vars, home: g.home})
}

// maxBraces bounds brace expansion: {a,b} repeated or {1..N} grows without limit (time and memory).
const maxBraces = 1024

// braceCount is how many words the split brace parts expand to, capped just above maxBraces.
func braceCount(parts []syntax.WordPart) int {
	n := 1
	for _, p := range parts {
		b, ok := p.(*syntax.BraceExp)
		if !ok {
			continue
		}
		k := 0
		if b.Sequence {
			k = seqLen(b)
		} else {
			for _, e := range b.Elems {
				k = min(k+braceCount(e.Parts), maxBraces+1)
			}
		}
		n = min(n*max(k, 1), maxBraces+1)
	}
	return n
}

// seqLen is how many words a {x..y} sequence gives, capped just above maxBraces; a bound outside
// ±maxBraces*maxBraces counts as over the cap, so the span never overflows.
func seqLen(b *syntax.BraceExp) int {
	const lim = maxBraces * maxBraces
	if len(b.Elems) < 2 {
		return maxBraces + 1
	}
	a, z := b.Elems[0].Lit(), b.Elems[1].Lit()
	x, err1 := strconv.Atoi(a)
	y, err2 := strconv.Atoi(z)
	switch {
	case err1 == nil && err2 == nil:
		if x < -lim || x > lim || y < -lim || y > lim {
			return maxBraces + 1
		}
		return min(max(x-y, y-x), maxBraces) + 1
	case len(a) == 1 && len(z) == 1: // {a..z}
		return max(int(a[0])-int(z[0]), int(z[0])-int(a[0])) + 1
	}
	return maxBraces + 1
}

// globSeqs replaces every {x..y} sequence with *: a glob over at least the names it gives.
func globSeqs(parts []syntax.WordPart) []syntax.WordPart {
	out := make([]syntax.WordPart, len(parts))
	for i, p := range parts {
		b, ok := p.(*syntax.BraceExp)
		switch {
		case !ok:
			out[i] = p
		case b.Sequence:
			out[i] = &syntax.Lit{Value: "*"}
		default:
			nb := &syntax.BraceExp{Elems: make([]*syntax.Word, len(b.Elems))}
			for j, e := range b.Elems {
				nb.Elems[j] = &syntax.Word{Parts: globSeqs(e.Parts)}
			}
			out[i] = nb
		}
	}
	return out
}

func (g *Guard) wordIn(w *syntax.Word, env wordEnv) word {
	out := word{lit: true}
	cp := &syntax.Word{Parts: append([]syntax.WordPart(nil), w.Parts...)}
	split := syntax.SplitBraces(cp)
	if split && braceCount(cp.Parts) > maxBraces {
		cp.Parts = globSeqs(cp.Parts) // too many words: sequences become *
	}
	if split && braceCount(cp.Parts) > maxBraces {
		out.lit, out.wild = false, true // still too many: reaches a protected path in every position
		out.text = g.wordParts(w.Parts, env).text
	} else if split {
		out.glob = true
		for _, alt := range expand.Braces(cp) {
			a := g.wordParts(joinLits(alt.Parts), env)
			out.lit = out.lit && a.lit
			out.alts = append(out.alts, a.pat)
		}
		out.text = g.wordParts(w.Parts, env).text
	} else {
		p := g.wordParts(w.Parts, env)
		out.text, out.lit, out.glob = p.text, p.lit, p.glob
		if p.glob {
			out.alts = []string{p.pat}
		}
	}
	if !out.lit {
		var b strings.Builder
		if syntax.NewPrinter().Print(&b, w) == nil {
			out.src = b.String()
			if env.home != "" {
				out.src = strings.NewReplacer("${HOME}", env.home, "$HOME", env.home, "~", env.home).Replace(out.src)
			}
			out.src = fold(out.src)
		}
	}
	return out
}

// joinLits merges adjacent literal parts, so a brace alternative such as {~,x}/a reads as `~/a`: the shell
// expands braces before the tilde.
func joinLits(ps []syntax.WordPart) []syntax.WordPart {
	var out []syntax.WordPart
	for _, p := range ps {
		if l, ok := p.(*syntax.Lit); ok && len(out) > 0 {
			if prev, ok := out[len(out)-1].(*syntax.Lit); ok {
				out[len(out)-1] = &syntax.Lit{ValuePos: prev.ValuePos, ValueEnd: l.ValueEnd, Value: prev.Value + l.Value}
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

// assignArgRe: the part of an argument before `=` after which bash expands `~` (`dd of=~/x`).
var assignArgRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=$`)

type parts struct {
	text, pat string
	lit, glob bool
}

func (g *Guard) wordParts(ps []syntax.WordPart, env wordEnv) parts {
	var text, pat strings.Builder
	lit := func(s string) { text.WriteString(s); pat.WriteString(escapeGlob(s)) }
	out := parts{lit: true}
	stop := func() parts { out.text, out.pat, out.lit = text.String(), pat.String(), false; return out }
	param := func(p *syntax.ParamExp) bool {
		v, ok := g.paramValue(p, env)
		if ok {
			lit(v)
		}
		return ok
	}
	chars := func(v string) {
		for j := 0; j < len(v); j++ {
			switch c := v[j]; {
			case c == '\\' && j+1 < len(v):
				j++
				lit(v[j : j+1])
			case c == '*' || c == '?' || c == '[':
				out.glob = true
				text.WriteByte(c)
				pat.WriteByte(c)
			default:
				text.WriteByte(c)
				pat.WriteByte(c)
			}
		}
	}
	// tilde is ~ or ~+ before a `/` or the end; ~-, ~N, ~+N, ~name and a home not known are run-time words
	tilde := func(pre string) bool {
		switch {
		case pre == "~" && env.home != "":
			lit(env.home)
		case pre == "~+" && env.cwd != "":
			lit(env.cwd)
		default:
			return false
		}
		return true
	}
	for i, part := range ps {
		switch p := part.(type) {
		case *syntax.Lit:
			v := p.Value
			if i == 0 && strings.HasPrefix(v, "~") {
				pre, rest := v, ""
				if j := strings.IndexByte(v, '/'); j >= 0 {
					pre, rest = v[:j], v[j:]
				} else if len(ps) > 1 {
					return stop() // a quoted or expanded part in the tilde prefix
				}
				if !tilde(pre) {
					return stop()
				}
				v = rest
			} else if k := strings.Index(v, "=~"); i == 0 && k > 0 && assignArgRe.MatchString(v[:k+1]) &&
				(k+2 == len(v) && len(ps) == 1 || strings.HasPrefix(v[k+2:], "/")) {
				chars(v[:k+1])
				if !tilde("~") {
					return stop()
				}
				v = v[k+2:]
			}
			chars(v)
		case *syntax.SglQuoted:
			if p.Dollar {
				return stop()
			}
			lit(p.Value)
		case *syntax.DblQuoted:
			if p.Dollar {
				return stop()
			}
			for _, q := range p.Parts {
				switch q := q.(type) {
				case *syntax.Lit:
					lit(unescapeDbl(q.Value))
				case *syntax.ParamExp:
					if !param(q) {
						return stop()
					}
				default:
					return stop()
				}
			}
		case *syntax.ParamExp:
			// unquoted, a value with spaces or glob characters splits or globs, and an empty one may vanish
			v, ok := g.paramValue(p, env)
			if !ok || env.noSplit || v == "" || strings.ContainsAny(v, " \t\n*?[") {
				return stop()
			}
			lit(v)
		default:
			return stop()
		}
	}
	out.text, out.pat = text.String(), pat.String()
	return out
}

// paramValue is the value of a plain $NAME / ${NAME}: a variable set to a literal earlier in the line, HOME,
// TMPDIR (the hook runs with the agent shell's environment), or a number for $? $# $$ $! and ${#x}.
// HOME, OLDPWD, CDPATH and IFS are never taken from the line (plan G.1.1 closed subset).
func (g *Guard) paramValue(p *syntax.ParamExp, env wordEnv) (string, bool) {
	if p.Param == nil || p.Exp != nil || p.Slice != nil || p.Repl != nil || p.Index != nil || p.Excl ||
		p.Names != 0 || p.NestedParam != nil {
		return "", false
	}
	name := p.Param.Value
	if p.Length || name == "?" || name == "#" || name == "$" || name == "!" {
		return "0", true
	}
	if name == "HOME" {
		return env.home, env.home != ""
	}
	if name == "PWD" { // the tracked folder
		return env.cwd, env.cwd != ""
	}
	if stateVars[name] {
		return "", false
	}
	if v, ok := env.vars[name]; ok {
		return v, v != unknownVar
	}
	if t := os.Getenv("TMPDIR"); name == "TMPDIR" && filepath.IsAbs(t) {
		return filepath.Clean(t), true
	}
	return "", false
}

func escapeGlob(s string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(s)
}

var dblEscapes = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, `$`, "\\`", "`", "\\\n", "")

func unescapeDbl(s string) string { return dblEscapes.Replace(s) }

// invisible are characters a shell reads as part of a word but a person (or a hook) reads as space.
var invisible = string([]rune{'\r', '\v', '\f', 0xa0, 0x1680, 0x2000, 0x2001, 0x2002, 0x2003, 0x2004, 0x2005,
	0x2006, 0x2007, 0x2008, 0x2009, 0x200a, 0x200b, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff})

// parseHazard: forms where mvdan/sh and bash may read the text differently (a line continuation inside
// ${…} or backquotes, process substitution inside ${…}); they are denied as unparseable.
var parseHazard = regexp.MustCompile(`\$\\\n|\$\{[^}]*[<>]\(`)

// shell checks one command line: every simple command in its syntax tree, in order, with cd tracked.
type shell struct {
	g      *Guard
	start  string            // the folder the command line starts in (the payload cwd)
	cwd    string            // the tracked folder; "" = unknown (a cd to a target that is not literal)
	stack  []string          // pushd
	vars   map[string]string // NAME=literal set earlier in the line
	depth  int               // nested re-parses (bash -c, eval, a script fed to a shell)
	src    string
	pipeIn map[*syntax.Stmt]*syntax.Stmt
	xargs  bool         // the command being checked gets xargs' or parallel's input appended
	states []shellState // every state the shell may be in here; cwd, stack and vars hold the one being checked
	// lost: the line did something outside the closed subset (plan G.1.1): the folder, the home and
	// unquoted splitting are unknown for the rest of the line, in every state
	lost       bool
	folder     bool            // S2: the folder is unknown for the whole line
	unstable   map[string]bool // S5: variables never substituted on this line
	loopN      int             // S6: the combined values of the per-value loops being walked
	globIgnore bool            // the line sets GLOBIGNORE: globs may match dot entries
	fails      []shellState    // states in which the statement being checked failed (a cd to a missing folder)
	ok         []shellState    // the states after okFor when it succeeded
	okFor      *syntax.Stmt
	inStdin    stdinFn // the stdin of the enclosing sh -c, block or subshell; read by a command with none of its own
	// funcs: functions declared on the line, name -> the source of each body declared for it
	funcs map[string][]string
	traps []string // trap bodies set on the line; they run later, with the stdin in force then
	// written: files the line wrote (folded absolute path) and what they hold; nil = not known (a download)
	written map[string]*string
}

// wrote records that w now holds content (nil: not known).
func (s *shell) wrote(w word, content *string) {
	if abs, ok := absPath(w.text, s.cwd); ok && w.lit && !w.glob {
		s.written[fold(abs)] = content
	}
}

// writtenFile: w names a file the line wrote; text is what it holds, nil when not known.
func (s *shell) writtenFile(w word) (text *string, ok bool) {
	abs, absOK := absPath(w.text, s.cwd)
	if !w.lit || w.glob || !absOK {
		return nil, false
	}
	text, ok = s.written[fold(abs)]
	return text, ok
}

// runWritten checks a file the line wrote and now runs: its text through check, a download as dynamic.
// A text the bash parser rejects (a zsh script) is left unread, like any script file.
func (s *shell) runWritten(w word, check func(string) Decision) (Decision, bool) {
	text, ok := s.writtenFile(w)
	switch {
	case !ok:
		return Decision{}, false
	case text == nil:
		return s.g.builtin(ruleDynSource), true
	}
	if d := check(*text); d.Rule != ruleUnparse {
		return d, true
	}
	return Decision{}, true
}

// recordWrites notes the files a command just wrote and, when it is plain, what they hold: a file-less
// cat's heredoc or here-string, or echo/printf's literal words. Downloads hold what the network sends.
func (s *shell) recordWrites(name string, args []word, io cmdIO) {
	var content *string
	switch {
	case name == "cat" && len(args) == 1 || name == "tee":
		content = io.stdin
	case name == "echo" || name == "printf":
		var parts []string
		for _, w := range args[1:] {
			if !w.lit {
				parts = nil
				break
			}
			if !(name == "echo" && strings.HasPrefix(w.text, "-") && len(parts) == 0) {
				parts = append(parts, w.text)
			}
		}
		if parts != nil {
			t := strings.Join(parts, " ")
			content = &t
		}
	}
	for _, w := range io.writes {
		s.wrote(w, content)
	}
	switch name {
	case "tee":
		for _, w := range operands(args) {
			s.wrote(w, content)
		}
	case "curl", "wget":
		ts, _ := writeTargets(name, args)
		for _, w := range ts {
			s.wrote(w, nil)
		}
	}
}

func (s *shell) word(w *syntax.Word) word {
	env := wordEnv{vars: s.vars, home: s.g.home, cwd: s.cwd, noSplit: s.lost}
	if len(s.unstable) > 0 { // S5: a variable set more than once, in a loop or function body, or by a setter
		env.vars = make(map[string]string, len(s.vars))
		for k, v := range s.vars {
			if !s.unstable[k] {
				env.vars[k] = v
			}
		}
	}
	if s.lost {
		env.home = ""
	}
	out := s.g.wordIn(w, env)
	out.dots = s.globIgnore
	return out
}

// stateVars move the folder or ~ (zsh's cdpath and dirstack too); never taken from the line.
var stateVars = map[string]bool{"HOME": true, "PWD": true, "OLDPWD": true, "CDPATH": true, "IFS": true, "cdpath": true, "dirstack": true}

// setters are builtins that can set a variable named in their arguments.
var setters = map[string]bool{"read": true, "printf": true, "mapfile": true, "readarray": true, "getopts": true, "unset": true,
	"set": true, "export": true, "declare": true, "typeset": true, "local": true, "readonly": true, "vared": true}

var arithAssign = map[syntax.BinAritOperator]bool{syntax.Assgn: true, syntax.AddAssgn: true, syntax.SubAssgn: true,
	syntax.MulAssgn: true, syntax.QuoAssgn: true, syntax.RemAssgn: true, syntax.AndAssgn: true, syntax.OrAssgn: true,
	syntax.XorAssgn: true, syntax.ShlAssgn: true, syntax.ShrAssgn: true, syntax.AndBoolAssgn: true,
	syntax.OrBoolAssgn: true, syntax.XorBoolAssgn: true, syntax.PowAssgn: true}

// Plan G.1.1 S1-S5 (TB2): the line's tier is decided once, from its text, before the walk.
var (
	// S3: a state name as a token, not as $NAME / ${NAME
	stateNameRe = regexp.MustCompile(`(^|[^$\w{])(HOME|PWD|OLDPWD|CDPATH|IFS|BASHOPTS|SHELLOPTS|BASH_ENV|ENV|ZDOTDIR|cdpath|dirstack)\b`)
	lostNames   = map[string]bool{"alias": true, "trap": true, "hash": true, "builtin": true, "emulate": true, "vared": true, "let": true}
	setterNames = map[string]bool{"read": true, "mapfile": true, "readarray": true, "getopts": true, "unset": true}
	folderNames = map[string]bool{"popd": true, "dirs": true, "chdir": true}
	cdArgNames  = map[string]bool{"cd": true, "pushd": true, "popd": true, "dirs": true, "chdir": true, "eval": true,
		"source": true, "builtin": true, "alias": true, "hash": true}
)

// lineTier puts the parsed text in a tier: folder (S2: the folder is unknown for the whole line) and lost
// (S3: today's loseState for the whole line, and globs may match dot entries). It also returns the
// variables S5 never substitutes.
func (s *shell) lineTier(f *syntax.File, src string) (folder, lost bool, unstable map[string]bool) {
	unstable = map[string]bool{}
	lost = stateNameRe.MatchString(src)
	seen := map[string]int{}
	assign := func(name string, inBody bool) {
		if seen[name]++; seen[name] > 1 || inBody {
			unstable[name] = true
		}
	}
	var stack []syntax.Node
	body := 0 // loop and function bodies around the node
	syntax.Walk(f, func(n syntax.Node) bool {
		if n == nil {
			switch stack[len(stack)-1].(type) {
			case *syntax.ForClause, *syntax.WhileClause, *syntax.FuncDecl:
				body--
			}
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		switch n := n.(type) {
		case *syntax.ForClause:
			if it, ok := n.Loop.(*syntax.WordIter); ok {
				assign(it.Name.Value, body > 0)
			}
			body++
		case *syntax.WhileClause:
			body++
		case *syntax.FuncDecl:
			body++
			folder = true
		case *syntax.ParamExp:
			if n.Exp != nil && (n.Exp.Op == syntax.AssignUnset || n.Exp.Op == syntax.AssignUnsetOrNull) {
				lost = true
			}
		case *syntax.Assign:
			if n.Name != nil {
				assign(n.Name.Value, body > 0)
			}
		case *syntax.DeclClause:
			for _, a := range n.Args {
				t := valueWord(a).Lit()
				switch {
				case n.Variant.Value == "nameref",
					a.Name == nil && t == "", // a name built at run time
					a.Name == nil && strings.HasPrefix(t, "-") && strings.ContainsAny(t, "ni"):
					lost = true
				case a.Name != nil:
					unstable[a.Name.Value] = true // set by a setter
				case !strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "+"):
					unstable[varName(t)] = true
				}
			}
		case *syntax.LetClause, *syntax.CoprocClause:
			lost = true
		case *syntax.ArithmExp, *syntax.ArithmCmd:
			syntax.Walk(n, func(m syntax.Node) bool {
				switch m := m.(type) {
				case *syntax.ParamExp, *syntax.CmdSubst:
					lost = true
				case *syntax.BinaryArithm:
					if w, ok := m.X.(*syntax.Word); ok && arithAssign[m.Op] {
						assign(w.Lit(), true)
					}
				case *syntax.UnaryArithm:
					if w, ok := m.X.(*syntax.Word); ok && (m.Op == syntax.Inc || m.Op == syntax.Dec) {
						assign(w.Lit(), true)
					}
				}
				return true
			})
		case *syntax.BinaryTest: // [[ a -eq b ]]: the operands are arithmetic
			switch n.Op {
			case syntax.TsEql, syntax.TsNeq, syntax.TsLss, syntax.TsLeq, syntax.TsGtr, syntax.TsGeq:
				for _, x := range []syntax.TestExpr{n.X, n.Y} {
					if w, ok := x.(*syntax.Word); !ok || !isInt(w.Lit()) {
						lost = true
					}
				}
			}
		case *syntax.CallExpr:
			if len(n.Args) == 0 {
				break
			}
			name := ""
			if w := s.word(n.Args[0]); w.lit { // unquoted, as the walk reads it: \cd and "cd" are cd
				name = path.Base(w.text)
			}
			switch {
			case lostNames[name]:
				lost = true
			case setterNames[name]:
				for _, a := range n.Args[1:] {
					if t := a.Lit(); t == "" {
						lost = true
					} else if !strings.HasPrefix(t, "-") {
						unstable[varName(t)] = true
					}
				}
			case name == "printf":
				for i, a := range n.Args[1:] {
					if t := a.Lit(); strings.HasPrefix(t, "-v") {
						v := t[2:]
						if v == "" && i+2 < len(n.Args) {
							v = n.Args[i+2].Lit()
						}
						if v == "" {
							lost = true
						}
						unstable[varName(v)] = true
					}
				}
			case folderNames[name]:
				folder = true
			case name == "eval" || name == "source" || name == ".":
				if !plainPos(n, stack) {
					lost = true
				}
			case name == "cd" || name == "pushd":
				if !plainCd(n, stack) {
					folder = true
				}
			}
			for _, a := range n.Args[1:] {
				if cdArgNames[a.Lit()] {
					folder = true
				}
			}
			if s.autoCd(n.Args[0].Lit()) {
				folder = true
			}
		}
		return true
	})
	return folder, lost, unstable
}

// autoCd: a command name that is an existing folder (zsh AUTO_CD changes into it).
func (s *shell) autoCd(name string) bool {
	if name == "" || name == "." {
		return false
	}
	if strings.HasPrefix(name, "~") && s.g.home != "" {
		name = s.g.home + name[1:]
	} else if !strings.Contains(name, "/") {
		if _, err := exec.LookPath(name); err == nil || s.cwd == "" {
			return false
		}
	}
	abs, ok := absPath(name, s.cwd)
	if !ok {
		return false
	}
	fi, err := os.Stat(abs)
	return err == nil && fi.IsDir()
}

func isInt(t string) bool {
	t = strings.TrimPrefix(t, "-")
	return t != "" && strings.Trim(t, "0123456789") == ""
}

// plainPos (S1): the command is a direct element of a list, &&/||, ( ), $( ), an if/case branch or a { }
// group; not in a pipeline, &, a loop, a function or time; no prefix assignment.
func plainPos(ce *syntax.CallExpr, stack []syntax.Node) bool {
	if len(ce.Assigns) > 0 {
		return false
	}
	inSubst := false // a $( ) that is an argument or a value is itself a plain position
	for i := len(stack) - 2; i >= 0; i-- {
		switch p := stack[i].(type) {
		case *syntax.Stmt:
			if p.Background || p.Coprocess {
				return false
			}
		case *syntax.BinaryCmd:
			if p.Op == syntax.Pipe || p.Op == syntax.PipeAll {
				return false
			}
		case *syntax.CmdSubst:
			inSubst = true
		case *syntax.File, *syntax.Subshell, *syntax.IfClause, *syntax.CaseClause, *syntax.CaseItem, *syntax.Block:
		case *syntax.CallExpr, *syntax.Word, *syntax.Assign, *syntax.DblQuoted:
			if !inSubst {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// plainCd (S2): a plain cd/pushd with one static target (a bare cd goes home); no option, -, ±N, second
// argument, glob or brace.
func plainCd(ce *syntax.CallExpr, stack []syntax.Node) bool {
	if !plainPos(ce, stack) || len(ce.Args) > 2 || ce.Args[0].Lit() == "pushd" && len(ce.Args) != 2 {
		return false
	}
	if len(ce.Args) == 2 {
		t := ce.Args[1].Lit()
		if t == "" {
			return true // not literal: the walk makes the folder unknown from here
		}
		if strings.HasPrefix(t, "-") || strings.HasPrefix(t, "+") || strings.ContainsAny(t, "*?[{") {
			return false
		}
	}
	return true
}

// varName is the variable an argument like NAME, NAME=v or NAME[k]=v names.
func varName(t string) string {
	if i := strings.IndexAny(t, "=["); i >= 0 {
		return t[:i]
	}
	return t
}

// globOptions: st changes how globs match (zsh or bash options, a zsh glob qualifier); denied as unparseable
// (plan G.1.1). sets GLOBIGNORE reports a GLOBIGNORE assignment, which lets globs match dot entries.
func globOptions(f *syntax.File) (unparse, globIgnore bool) {
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.ExtGlob:
			unparse = true
		case *syntax.Assign:
			if n.Name != nil && n.Name.Value == "options" {
				unparse = true
			}
			if n.Name != nil && n.Name.Value == "GLOBIGNORE" || n.Name == nil && n.Value != nil && varName(n.Value.Lit()) == "GLOBIGNORE" {
				globIgnore = true
			}
		case *syntax.CallExpr:
			if len(n.Args) == 0 {
				break
			}
			switch path.Base(n.Args[0].Lit()) {
			case "setopt", "unsetopt", "shopt":
				unparse = true
			case "set":
				for _, a := range n.Args[1:] {
					t := a.Lit()
					if t == "-o" || t == "+o" || (strings.HasPrefix(t, "-") || strings.HasPrefix(t, "+")) && strings.ContainsAny(t, "0123456789") {
						unparse = true
					}
				}
			}
			for _, a := range n.Args[1:] {
				if varName(a.Lit()) == "GLOBIGNORE" && setters[path.Base(n.Args[0].Lit())] {
					globIgnore = true
				}
			}
		}
		return true
	})
	return unparse, globIgnore
}

// strictUnparse: forms upstream's strict parser rejects (plan r1.23): a funsub `${ …; }` / `${| …; }`, and a
// "$(…)" directly inside an unquoted ${X:-…} (unlike ${X:-$(…)} or ${X:-${Y}}).
func strictUnparse(f *syntax.File) bool {
	found := false
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.CmdSubst:
			found = found || n.TempFile || n.ReplyVar
		case *syntax.Word: // its own parts are unquoted
			for _, p := range n.Parts {
				pe, ok := p.(*syntax.ParamExp)
				if !ok || pe.Exp == nil || pe.Exp.Word == nil {
					continue
				}
				for _, q := range pe.Exp.Word.Parts {
					if dq, ok := q.(*syntax.DblQuoted); ok && slices.ContainsFunc(dq.Parts, func(x syntax.WordPart) bool {
						_, cs := x.(*syntax.CmdSubst)
						return cs
					}) {
						found = true
					}
				}
			}
		}
		return !found
	})
	return found
}

func (s *shell) script(src string) Decision {
	if n := len(src) - len(strings.TrimRight(src, `\`)); n%2 == 1 { // bash and zsh drop a lone \ ending the input
		src = src[:len(src)-1]
	}
	if s.depth > 8 || strings.ContainsAny(src, invisible) || parseHazard.MatchString(src) ||
		(strings.Contains(src, "`") && strings.Contains(src, "\\\n")) {
		return s.g.builtin(ruleUnparse)
	}
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(src), "")
	if err != nil {
		return s.g.builtin(ruleUnparse)
	}
	unparse, globIgnore := globOptions(f)
	if unparse || strictUnparse(f) {
		return s.g.builtin(ruleUnparse)
	}
	s.globIgnore = s.globIgnore || globIgnore
	folder, lost, unstable := s.lineTier(f, src)
	if s.unstable == nil {
		s.unstable = map[string]bool{}
	}
	maps.Copy(s.unstable, unstable)
	if lost {
		s.loseState()
		s.globIgnore = true
	}
	if folder {
		s.folder, s.cwd, s.stack = true, "", nil
	}
	if s.vars == nil {
		s.vars = map[string]string{}
	}
	if s.written == nil {
		s.written = map[string]*string{}
	}
	if s.states == nil {
		s.states = []shellState{s.save()}
	}
	savedSrc, savedPipe := s.src, s.pipeIn
	s.src, s.pipeIn = src, map[*syntax.Stmt]*syntax.Stmt{}
	defer func() { s.src, s.pipeIn = savedSrc, savedPipe }()
	var d Decision
	descend := map[syntax.Node]bool{} // nodes whose children the walk is entering on purpose
	var visit func(n syntax.Node) bool
	walk := func(n syntax.Node) { descend[n] = true; syntax.Walk(n, visit) }
	visit = func(n syntax.Node) bool {
		if d.Deny { // Walk still visits siblings; the first deny stands
			return false
		}
		if descend[n] {
			delete(descend, n)
			return true
		}
		switch n := n.(type) {
		case *syntax.Subshell, *syntax.CmdSubst, *syntax.ProcSubst: // a child shell: its cd and variables end with it
			s.scoped(func() { walk(n) })
			return false
		case *syntax.ForClause:
			// S6: for x in a b: the body runs once per listed value, up to 64 combined values
			if vals, ok := s.loopValues(n); ok && max(s.loopN, 1)*len(vals) <= 64 {
				name := n.Loop.(*syntax.WordIter).Name.Value
				saved := s.loopN
				s.loopN = max(s.loopN, 1) * len(vals)
				defer func() { s.loopN = saved }()
				s.maybe(func() {
					for _, v := range vals {
						for i, st := range s.states {
							s.states[i].vars = maps.Clone(st.vars)
							s.states[i].vars[name] = v
						}
						for _, st := range n.Do {
							if syntax.Walk(st, visit); d.Deny {
								return
							}
						}
					}
				})
			} else {
				s.maybe(func() {
					if it, ok := n.Loop.(*syntax.WordIter); ok { // the variable is unknown in the body
						for i, st := range s.states {
							s.states[i].vars = maps.Clone(st.vars)
							s.states[i].vars[it.Name.Value] = unknownVar
						}
					}
					walk(n)
				})
			}
			return false
		case *syntax.IfClause, *syntax.WhileClause, *syntax.CaseClause, *syntax.FuncDecl:
			if fd, ok := n.(*syntax.FuncDecl); ok && fd.Body != nil { // a call with stdin re-checks the body
				if s.funcs == nil {
					s.funcs = map[string][]string{}
				}
				// every body: which one a call runs depends on scope and on branches taken (code-check-R2GS-F4-r1 #2)
				name, body := fd.Name.Value, s.src[fd.Body.Pos().Offset():fd.Body.End().Offset()]
				if !slices.Contains(s.funcs[name], body) {
					s.funcs[name] = append(s.funcs[name], body)
				}
			}
			s.maybe(func() { walk(n) })
			return false
		case *syntax.BinaryCmd:
			switch n.Op {
			case syntax.Pipe, syntax.PipeAll: // each side runs in a child shell
				y := n.Y
				for b, ok := y.Cmd.(*syntax.BinaryCmd); ok && (b.Op == syntax.Pipe || b.Op == syntax.PipeAll); b, ok = y.Cmd.(*syntax.BinaryCmd) {
					y = b.X
				}
				s.pipeIn[y] = n.X
				s.scoped(func() { syntax.Walk(n.X, visit) })
				s.scoped(func() { syntax.Walk(n.Y, visit) })
			default: // a && b || c: a surely runs, and so does each op after a && whose left cannot fail;
				// the rest may run: it sees what the ops before it did, the rest of the line may not
				ops, x := []*syntax.Stmt{n.Y}, n.X
				for b, ok := x.Cmd.(*syntax.BinaryCmd); ok && b.Op == n.Op && len(x.Redirs) == 0; b, ok = x.Cmd.(*syntax.BinaryCmd) {
					ops, x = append(ops, b.Y), b.X
				}
				ops = append(ops, x)
				slices.Reverse(ops)
				var exits []shellState // states in which the chain stopped at a failed op
				// step walks op; sure: it cannot fail. After &&, the rest sees only the states in which op worked.
				step := func(op *syntax.Stmt, sure bool) {
					syntax.Walk(op, visit)
					if _, simple := op.Cmd.(*syntax.CallExpr); simple && !sure && n.Op == syntax.AndStmt && s.okFor == op {
						exits = append(exits, s.states...)
						s.states = s.ok
					}
				}
				i := 0
				for sure := true; i < len(ops) && sure; i++ {
					sure = n.Op == syntax.AndStmt && s.cannotFail(ops[i])
					step(ops[i], sure)
				}
				if i < len(ops) {
					s.maybe(func() {
						for ; i < len(ops); i++ {
							step(ops[i], false)
						}
					})
				}
				s.states = distinct(append(s.states, exits...))
			}
			return false
		case *syntax.Stmt:
			if d = s.stmtAll(n); d.Deny {
				return false
			}
			// | time sh, | { sh; }, | if …; then sh; fi, (sh) <<< …: the commands inside read the stdin
			if _, call := n.Cmd.(*syntax.CallExpr); !call {
				if io := s.redirIO(n); !noStdin(io) {
					restore := s.inherit(io)
					walk(n)
					restore()
					return false
				}
			}
		}
		return !d.Deny
	}
	syntax.Walk(f, visit)
	return d
}

// loopValues are the values of `for x in a b …` when every listed word is one literal, non-glob value.
func (s *shell) loopValues(n *syntax.ForClause) ([]string, bool) {
	it, ok := n.Loop.(*syntax.WordIter)
	if !ok || n.Select || len(it.Items) == 0 || s.lost {
		return nil, false
	}
	var vals []string
	for _, item := range it.Items {
		if w := s.word(item); w.lit && !w.glob {
			vals = append(vals, w.text)
		} else {
			return nil, false
		}
	}
	return vals, true
}

// unknownVar marks a variable whose value is not known here (set to a non-literal, or set where it may not run).
const unknownVar = "\x00"

// maxStates caps the possible shell states tracked at once; past it they merge, and what differs is unknown.
const maxStates = 8

// shellState is one possible state of the shell at a point of the command line.
type shellState struct {
	cwd   string
	stack []string
	vars  map[string]string
}

func (s *shell) save() shellState {
	vars := make(map[string]string, len(s.vars))
	for k, v := range s.vars {
		vars[k] = v
	}
	return shellState{s.cwd, slices.Clone(s.stack), vars}
}

func (s *shell) load(st shellState) {
	s.cwd, s.stack = st.cwd, slices.Clone(st.stack)
	if s.lost || s.folder {
		s.cwd, s.stack = "", nil
	}
	s.vars = make(map[string]string, len(st.vars))
	for k, v := range st.vars {
		s.vars[k] = v
	}
}

// stmtAll checks st in every possible state; the states after it are the states each run leaves, worked
// (s.ok) or failed.
func (s *shell) stmtAll(st *syntax.Stmt) Decision {
	var ok, failed []shellState
	for _, cur := range s.states {
		s.load(cur)
		s.fails = nil
		if d := s.stmt(st); d.Deny {
			return d
		}
		ok = append(ok, s.save())
		failed = append(failed, s.fails...)
	}
	s.ok, s.okFor = distinct(ok), st
	s.states = distinct(append(ok, failed...))
	return Decision{}
}

// cannotFail: st surely succeeds in every state: assignments with no $(…), or a cd to an existing folder
// the shell may enter (never on a line outside the closed subset, e.g. one that sets CDPATH).
func (s *shell) cannotFail(st *syntax.Stmt) bool {
	ce, ok := st.Cmd.(*syntax.CallExpr)
	if !ok || len(st.Redirs) > 0 || st.Negated || st.Background {
		return false
	}
	subst := false
	syntax.Walk(st, func(n syntax.Node) bool {
		switch n.(type) {
		case *syntax.CmdSubst, *syntax.ProcSubst:
			subst = true
		}
		return !subst
	})
	if subst {
		return false
	}
	if len(ce.Args) == 0 {
		return true
	}
	if len(ce.Assigns) > 0 || len(ce.Args) != 2 || ce.Args[0].Lit() != "cd" || s.lost || s.folder {
		return false
	}
	cur := s.save()
	defer s.load(cur)
	for _, state := range s.states {
		s.load(state)
		w := s.word(ce.Args[1])
		abs, ok := absPath(w.text, s.cwd)
		if !w.lit || w.glob || w.text == "-" || strings.HasPrefix(w.text, "+") || strings.HasPrefix(w.text, "-") || !ok {
			return false
		}
		if fi, err := os.Stat(abs); err != nil || !fi.IsDir() || syscall.Access(abs, 1) != nil { // 1: search (x)
			return false
		}
	}
	return true
}

// loseState: the line left the closed subset (plan G.1.1); the folder and the home are unknown from here on.
func (s *shell) loseState() {
	s.lost, s.cwd, s.stack = true, "", nil
}

// scoped runs fn as a child shell: the folder, the pushd stack and the variables are as before afterwards.
func (s *shell) scoped(fn func()) {
	saved := s.states
	fn()
	s.states = saved
}

// maybe runs fn as code that may or may not run (a branch, a loop, the right of && or ||): afterwards the
// shell is in any state it was in before or after.
func (s *shell) maybe(fn func()) {
	before := s.states
	fn()
	s.states = distinct(append(slices.Clone(s.states), before...))
}

// reparse checks text run by a child shell (bash -c, a script fed to a shell or interpreter).
func (s *shell) reparse(text string) Decision {
	cur := s.save()
	d := s.nested(text)
	s.load(cur)
	return d
}

// nested checks text run by this same shell (eval), from the current state; after it the shell is in the
// merge of the states the text can leave.
func (s *shell) nested(text string) Decision {
	s.depth++
	saved := s.states
	s.states = []shellState{s.save()}
	d := s.script(text)
	end := merge(s.states)
	s.states = saved
	s.depth--
	s.load(end)
	return d
}

func (st shellState) key() string {
	keys := slices.Sorted(maps.Keys(st.vars))
	var b strings.Builder
	b.WriteString(st.cwd + "\x01" + strings.Join(st.stack, "\x02") + "\x01")
	for _, k := range keys {
		b.WriteString(k + "=" + st.vars[k] + "\x02")
	}
	return b.String()
}

// distinct drops repeated states; more than maxStates merge into one.
func distinct(states []shellState) []shellState {
	seen := map[string]bool{}
	var out []shellState
	for _, st := range states {
		if k := st.key(); !seen[k] {
			seen[k] = true
			out = append(out, st)
		}
	}
	if len(out) > maxStates {
		return []shellState{merge(out)}
	}
	return out
}

// merge is one state for all of states: what they agree on is kept, the rest is unknown.
func merge(states []shellState) shellState {
	m := shellState{cwd: states[0].cwd, stack: states[0].stack, vars: map[string]string{}}
	for _, st := range states[1:] {
		if st.cwd != m.cwd {
			m.cwd = ""
		}
		if !slices.Equal(st.stack, m.stack) {
			m.stack = nil
		}
	}
	for _, st := range states {
		for k := range st.vars {
			m.vars[k] = st.vars[k]
			for _, o := range states {
				if v, ok := o.vars[k]; !ok || v != st.vars[k] {
					m.vars[k] = unknownVar
				}
			}
		}
	}
	return m
}

// cmdIO is what a simple command's redirections and pipe give it.
type cmdIO struct {
	writes, reads []word
	stdin         *string      // heredoc or here-string text
	stdinDyn      bool         // stdin is built at run time (<<< "$(…)", < <(…))
	from          *syntax.Stmt // the command piping into this one (nil when stdin is redirected)
	env           []string     // names assigned before the command (X=1 cmd)
}

func (s *shell) stmt(st *syntax.Stmt) Decision {
	io := s.redirIO(st)
	ce, ok := st.Cmd.(*syntax.CallExpr)
	if !ok {
		return s.g.writeTargets(io.writes, s.cwd)
	}
	if len(ce.Args) == 0 { // NAME=value: a literal value is known to later words
		for _, a := range ce.Assigns {
			if a.Name == nil {
				continue
			}
			if w := s.word(valueWord(a)); w.lit && !w.glob && a.Array == nil && !a.Append {
				s.vars[a.Name.Value] = w.text
			} else {
				s.vars[a.Name.Value] = unknownVar
			}
		}
		return s.g.writeTargets(io.writes, s.cwd)
	}
	for _, a := range ce.Assigns {
		if a.Name != nil {
			io.env = append(io.env, a.Name.Value)
		}
	}
	args := make([]word, len(ce.Args))
	for i, a := range ce.Args {
		args[i] = s.word(a)
	}
	return s.command(args, io)
}

// redirIO is what st's redirections give it, and the command piping into it unless stdin is redirected.
func (s *shell) redirIO(st *syntax.Stmt) cmdIO {
	io := cmdIO{from: s.pipeIn[st]}
	unknown := false // stdin is known only through plain fd 0 inputs and fd 1/2 outputs (tie-break R2.GS.F5)
	for _, r := range st.Redirs {
		fd := ""
		if r.N != nil {
			fd = r.N.Value
		}
		switch r.Op {
		case syntax.RdrIn, syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
			unknown = unknown || fd != "" && fd != "0"
		case syntax.RdrOut, syntax.AppOut, syntax.RdrClob, syntax.RdrAll, syntax.AppAll, syntax.DplOut:
			unknown = unknown || fd != "" && fd != "1" && fd != "2"
		default: // <&, <>, zsh clobber forms: no fd table, stdin is not known
			unknown = true
		}
		if r.Op == syntax.WordHdoc || r.Op == syntax.RdrIn {
			if w := s.word(r.Word); !w.lit {
				io.stdinDyn, io.from = true, nil
				continue
			} else if stdinPaths[w.text] {
				continue
			}
		}
		switch r.Op {
		case syntax.Hdoc, syntax.DashHdoc:
			t := ""
			if r.Hdoc != nil {
				if t = r.Hdoc.Lit(); t == "" { // a body with expansions: its source text
					t = s.src[r.Hdoc.Pos().Offset():r.Hdoc.End().Offset()]
				}
			}
			io.stdin, io.from = &t, nil
		case syntax.WordHdoc:
			io.from = nil
			if w := s.word(r.Word); w.lit {
				io.stdin = &w.text
			}
		case syntax.RdrIn:
			w := s.word(r.Word)
			io.reads, io.from = append(io.reads, w), nil
			// < a file the line wrote: its text, a download unknown; a later redirect wins (F4-r2 #1, F5-r1 #1)
			if text, ok := s.writtenFile(w); ok {
				io.stdin, io.stdinDyn = text, io.stdinDyn || text == nil
			}
		default: // > >> >| <> &> &>> and >& / <& to a file
			w := s.word(r.Word)
			if w.lit && (r.Op == syntax.DplIn || r.Op == syntax.DplOut) && (w.text == "-" || strings.Trim(w.text, "0123456789") == "") {
				continue
			}
			if w.lit && (w.text == "/dev/null" || w.text == "/dev/stdout" || w.text == "/dev/stderr") {
				continue
			}
			io.writes = append(io.writes, w)
		}
	}
	if unknown { // a shell or interpreter reading this stdin denies as dynamic
		io.stdin, io.stdinDyn, io.from = nil, true, nil
	}
	return io
}

func valueWord(a *syntax.Assign) *syntax.Word {
	if a.Value == nil {
		return &syntax.Word{}
	}
	return a.Value
}

var interpreterRe = regexp.MustCompile(`^(python[0-9.]*|pypy[0-9.]*|node|nodejs|perl|ruby|bun|deno)$`)

// command checks one simple command (wrappers stripped first). Its own cd/pushd/popd change s.cwd for
// what follows; any other command's cwd change (env -C) ends with it.
func (s *shell) command(args []word, io cmdIO) Decision {
	savedCwd, savedXargs := s.cwd, s.xargs
	defer func() { s.xargs = savedXargs }()
	restore, wrapped := true, false
	defer func() {
		if restore {
			s.cwd = savedCwd
		}
	}()
strip:
	for {
		if len(args) == 0 {
			return s.g.writeTargets(io.writes, s.cwd)
		}
		if !args[0].lit || args[0].glob && args[0].text != "[" { // `[` is test; a glob or brace name is not known
			return s.g.builtin(ruleDynamic)
		}
		rest := args[1:]
		switch path.Base(args[0].text) {
		case "sudo", "doas":
			args = skipOpts(rest, "ugChpDrtTUR", nil)
		case "nohup", "builtin", "busybox", "toybox": // busybox: the applet is the command
			args = rest
		case "setsid":
			args = skipOpts(rest, "", nil)
		case "caffeinate":
			args = skipOpts(rest, "tw", nil)
		case "ionice":
			args = skipOpts(rest, "cnpPu", []string{"--class", "--classdata", "--pid", "--pgid", "--uid"})
		case "chrt", "taskset", "chroot": // then the priority, the CPU mask or the new root
			if args = skipOpts(rest, "TPD", []string{"--sched-runtime", "--sched-period", "--sched-deadline", "--userspec", "--groups"}); len(args) > 0 {
				args = args[1:]
			}
		case "flock":
			r := skipOpts(rest, "wE", []string{"--timeout", "--conflict-exit-code"})
			if len(r) > 2 && (r[1].text == "-c" || r[1].text == "--command") {
				if !r[2].lit {
					return s.g.builtin(ruleDynSource)
				}
				return s.reparse(r[2].text)
			}
			if len(r) > 0 {
				r = r[1:]
			}
			args = r
		case "script": // util-linux: -c 'cmd'; BSD/macOS: script [opts] file cmd args
			if code, ok := scriptCommand(rest); ok {
				if !code.lit {
					return s.g.builtin(ruleDynSource)
				}
				return s.reparse(code.text)
			}
			r := skipOpts(rest, "FtTIOBEm", nil)
			if len(r) < 2 {
				break strip
			}
			args = r[1:]
		case "command":
			if len(rest) > 0 && (rest[0].text == "-v" || rest[0].text == "-V") {
				return s.g.writeTargets(io.writes, s.cwd)
			}
			args = skipOpts(rest, "", nil)
		case "exec":
			if len(rest) == 0 && !noStdin(io) { // exec <<< text: the rest of the script reads it (no restore)
				s.inherit(io)
				for _, t := range s.traps { // and so do traps set before it (F4-r2 #2)
					if d := s.reparse(t); d.Deny {
						return d
					}
				}
			}
			args = skipOpts(rest, "a", nil)
		case "time":
			args = skipOpts(rest, "", nil)
		case "nice":
			args = skipOpts(rest, "n", []string{"--adjustment"})
		case "stdbuf":
			args = skipOpts(rest, "ioe", nil)
		case "unshare":
			args = skipOpts(rest, "SGRw", nil)
		case "timeout":
			if args = skipOpts(rest, "sk", []string{"--signal", "--kill-after"}); len(args) > 0 {
				args = args[1:]
			}
		case "uv":
			if len(rest) == 0 || rest[0].text != "run" {
				break strip
			}
			args = skipOpts(rest[1:], "pw", []string{"--with", "--with-editable", "--with-requirements", "--python",
				"--project", "--directory", "--package", "--extra", "--group", "--env-file", "--index", "--index-url"})
		case "env":
			var d Decision
			if args, d = s.env(rest); d.Deny {
				return d
			}
		case "xargs", "parallel":
			inner, repl := xargsInner(rest)
			if path.Base(args[0].text) == "parallel" {
				inner, repl = parallelInner(rest), "{"
			}
			if len(inner) == 0 {
				return s.g.writeTargets(io.writes, s.cwd)
			}
			if repl == "" {
				inner = append(inner, dynamicWord)
			}
			for i, w := range inner {
				if i > 0 && repl != "" && strings.Contains(w.text, repl) && !shellNames[path.Base(inner[0].text)] {
					inner[i] = word{text: w.text[:strings.Index(w.text, repl)]}
				}
			}
			args, s.xargs = inner, true
			io.stdin, io.from = nil, nil
		default:
			break strip
		}
		wrapped = true
	}
	if wrapped { // P1: the pack and the shell rules also at every later word naming one of their commands
		for i := 1; i < len(args); i++ {
			if d := s.innerRules(args[i:], io); d.Deny {
				return d
			}
		}
	}
	if strings.Contains(args[0].text, "/") { // ./x.sh: a script the line wrote runs as its text
		if d, ok := s.runWritten(args[0], s.reparse); ok && d.Deny {
			return d
		}
	}
	name := path.Base(args[0].text)
	if s.isTecH(args[0].text) {
		if !(len(args) > 1 && args[1].text == "hook") && !(len(args) > 2 && args[1].text == "fallback" && args[2].text == "check") {
			return s.g.builtin(ruleVerb)
		}
	}
	switch name {
	case "cd", "pushd", "popd", "dirs":
		restore = false
		s.chdir(name, args[1:])
		return s.g.writeTargets(io.writes, s.cwd)
	}
	if d := s.blockRules(args); d.Deny {
		return d
	}
	var d Decision
	// f <<< text, … | f, or f inside a block, body or exec that has a stdin: the body reads it (F4-r1 #1)
	// shortcut: each call re-checks its callee, so k calls per body nested d deep cost k^d and end in
	// over-budget (a deny, fails closed); a memo per (body, stdin) is unsound since cwd and variables also
	// change the result. Upgrade with a key over the whole shell state if real lines hit the budget.
	if bodies := s.funcs[name]; len(bodies) > 0 && (!noStdin(io) || s.inStdin != nil) {
		restore := s.inherit(io) // with no stdin of its own, io reads the enclosing one
		for _, body := range bodies {
			if d = s.reparse(body); d.Deny {
				break
			}
		}
		restore()
		if d.Deny {
			return d
		}
	}
	switch {
	case shellNames[name]:
		d = s.shellCall(args[1:], io)
	case name == "eval": // S4: the text is checked, then the state is lost
		restore = false
		d = s.reparseWords(args[1:])
		s.loseState()
	case name == "source" || name == ".":
		restore = false
		defer s.loseState()
		switch {
		case len(args) > 1 && args[1].lit && stdinPaths[args[1].text]:
			// the raw text keeps the state handling; the decoded copy is only checked (plan-r2gs.md 1.3),
			// and needed: printf '%b' 'rm \x2e…' | source /dev/stdin is caught only by it (code-check-R2GS-r2 #2)
			if text, dec, d2 := s.stdinText(io, true); d2.Deny || text == nil {
				d = d2
			} else {
				d = s.reparseCopies(s.nested(*text), dec)
			}
		case len(args) > 1 && !args[1].lit:
			d = s.g.builtin(ruleDynSource)
		case len(args) > 1:
			d, _ = s.runWritten(args[1], s.nested)
		}
	case name == "alias": // the body runs later as a command line
		for _, w := range args[1:] {
			if v, ok := afterEquals(w); ok && !strings.HasPrefix(w.text, "-") {
				if !v.lit {
					d = s.g.builtin(ruleDynSource)
				} else {
					d = s.reparse(v.text)
				}
				if d.Deny {
					break
				}
			}
		}
	case name == "trap": // trap 'command' SIGNAL…
		if r := skipOpts(args[1:], "", nil); len(r) > 1 && r[0].text != "-" {
			if !r[0].lit {
				d = s.g.builtin(ruleDynSource)
			} else {
				d = s.reparse(r[0].text)
				s.traps = append(s.traps, r[0].text)
			}
		}
	case interpreterRe.MatchString(name):
		d = s.interpreter(name, args[1:], io)
	}
	if d.Deny {
		return d
	}
	if d := s.packDecide(name, args, io); d.Deny {
		return d
	}
	if d := s.protectedArgs(name, args, io); d.Deny {
		return d
	}
	ts, anc := writeTargets(name, args)
	if d := s.g.writeTargets(slices.Concat(io.writes, ts, anc), s.cwd); d.Deny {
		return d
	}
	s.recordWrites(name, args, io)
	return Decision{}
}

// innerRules (P1) tries the destructive pack and the shell/interpreter rules on args as a command, when its
// first word names one of their commands.
func (s *shell) innerRules(args []word, io cmdIO) Decision {
	if !args[0].lit {
		return Decision{}
	}
	name := path.Base(args[0].text)
	switch {
	case shellNames[name]:
		return s.shellCall(args[1:], io)
	case interpreterRe.MatchString(name):
		return s.interpreter(name, args[1:], io)
	}
	return s.packDecide(name, args, io)
}

// stdinPaths name the shell's own stdin as a file.
var stdinPaths = map[string]bool{"/dev/stdin": true, "/dev/fd/0": true, "/proc/self/fd/0": true}

// scriptCommand is util-linux script's -c/--command value.
func scriptCommand(args []word) (word, bool) {
	for i, w := range args {
		t := w.text
		switch {
		case !w.lit || !strings.HasPrefix(t, "-") || t == "--":
			return word{}, false
		case t == "--command" || strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && strings.HasSuffix(t, "c"):
			if i+1 < len(args) {
				return args[i+1], true
			}
			return word{}, false
		case strings.HasPrefix(t, "--command="):
			v, _ := afterEquals(w)
			return v, true
		}
	}
	return word{}, false
}

// skipOpts drops leading options; letters in withValue (and the long options listed) take the next word.
func skipOpts(args []word, withValue string, longWithValue []string) []word {
	i := 0
	for i < len(args) {
		t := args[i].text
		if t == "--" {
			return args[i+1:]
		}
		if !args[i].lit || !strings.HasPrefix(t, "-") || t == "-" {
			break
		}
		i++
		if strings.HasPrefix(t, "--") {
			for _, l := range longWithValue {
				if t == l {
					i++
				}
			}
			continue
		}
		for j := 1; j < len(t); j++ {
			if strings.IndexByte(withValue, t[j]) >= 0 {
				if j == len(t)-1 {
					i++
				}
				break
			}
		}
	}
	if i > len(args) {
		i = len(args)
	}
	return args[i:]
}

var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// env strips env's options and NAME=value words; -C changes the folder, -S splits a string into words.
func (s *shell) env(args []word) ([]word, Decision) {
	for i := 0; i < len(args); i++ {
		t := args[i].text
		switch {
		case !args[i].lit:
			return args[i:], Decision{}
		case t == "--":
			return args[i+1:], Decision{}
		case t == "-u" || t == "--unset":
			i++
		case t == "-C" || t == "--chdir":
			if i++; i < len(args) {
				s.cd(args[i])
			}
		case strings.HasPrefix(t, "--chdir="):
			s.cd(word{text: t[len("--chdir="):], lit: true})
		case t == "-S" || t == "--split-string" || strings.HasPrefix(t, "-S") || strings.HasPrefix(t, "--split-string="):
			str := strings.TrimPrefix(strings.TrimPrefix(t, "--split-string="), "-S")
			if t == "-S" || t == "--split-string" {
				if i++; i >= len(args) {
					return nil, Decision{}
				}
				if !args[i].lit {
					return nil, s.g.builtin(ruleDynSource)
				}
				str = args[i].text
			}
			for _, w := range args[i+1:] {
				if !w.lit {
					return nil, s.g.builtin(ruleDynSource)
				}
				str += " " + shellQuote(w.text)
			}
			return nil, s.reparse(str)
		case strings.HasPrefix(t, "-"), envNameRe.MatchString(t):
		default:
			return args[i:], Decision{}
		}
	}
	return nil, Decision{}
}

// xargsInner returns xargs' command and its replace string (-I, -i, --replace).
func xargsInner(args []word) (inner []word, repl string) {
	value := map[string]bool{"-L": true, "-n": true, "-P": true, "-s": true, "-d": true, "-E": true, "-a": true,
		"--max-args": true, "--max-procs": true, "--delimiter": true, "--arg-file": true, "--max-chars": true,
		"--max-lines": true, "--eof": true, "--process-slot-var": true}
	i := 0
	for i < len(args) {
		t := args[i].text
		if t == "--" {
			i++
			break
		}
		if !strings.HasPrefix(t, "-") || t == "-" {
			break
		}
		i++
		switch {
		case t == "-I":
			if i < len(args) {
				repl = args[i].text
				i++
			}
		case strings.HasPrefix(t, "-I"):
			repl = t[2:]
		case t == "-i" || t == "--replace":
			repl = "{}"
		case strings.HasPrefix(t, "-i"):
			repl = t[2:]
		case strings.HasPrefix(t, "--replace="):
			repl = t[len("--replace="):]
		case value[t]:
			i++
		}
	}
	if i > len(args) {
		i = len(args)
	}
	return args[i:], repl
}

// parallelInner is GNU parallel's command: the words after its options, up to the first ::: or :::: list.
func parallelInner(args []word) []word {
	value := map[string]bool{"-j": true, "--jobs": true, "-S": true, "--sshlogin": true, "-a": true, "--arg-file": true,
		"--joblog": true, "--results": true, "--delay": true, "--timeout": true, "-d": true, "--delimiter": true}
	i := 0
	for i < len(args) && strings.HasPrefix(args[i].text, "-") && args[i].lit {
		if value[args[i].text] {
			i++
		}
		i++
	}
	if i > len(args) {
		i = len(args)
	}
	inner := args[i:]
	for j, w := range inner {
		if w.text == ":::" || w.text == "::::" || w.text == ":::+" {
			return inner[:j]
		}
	}
	return inner
}

func (s *shell) isTecH(name string) bool {
	if s.g.Bin == "" {
		return false
	}
	p := name
	if !strings.Contains(name, "/") {
		lp, err := exec.LookPath(name)
		if err != nil {
			return false
		}
		p = lp
	}
	abs, ok := absPath(p, s.cwd)
	return ok && resolveExisting(abs) == resolveExisting(s.g.Bin)
}

// chdir tracks a plain cd/pushd <static path> and a bare cd (home); every other folder change put the line
// in the folder tier (S2), where the folder stays unknown.
func (s *shell) chdir(name string, args []word) {
	switch {
	case name == "cd" && len(args) == 0 && !s.folder && !s.lost:
		s.cwd = s.g.home
	case s.folder || s.lost || name == "popd" || name == "dirs" || len(args) != 1:
		s.cwd = ""
	case name == "pushd":
		s.stack = append(s.stack, s.cwd)
		s.cd(args[0])
	default:
		s.cd(args[0])
	}
}

// cd tracks a cd. A target that is not a folder (yet) may fail: the shell is then in the folder before
// (a failed state, s.fails) or in the target.
func (s *shell) cd(w word) {
	if s.lost || s.folder || !w.lit || w.glob {
		s.cwd = ""
		return
	}
	abs, ok := absPath(w.text, s.cwd)
	if !ok {
		s.cwd = ""
		return
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() || syscall.Access(abs, 1) != nil { // 1: search (x)
		s.fails = append(s.fails, s.save())
	}
	s.cwd = abs
}

func (s *shell) blockRules(args []word) Decision {
	if s.g.Rules == nil {
		return Decision{}
	}
next:
	for _, r := range s.g.Rules.Block {
		if len(args) < len(r.Prefix) {
			continue
		}
		for i, p := range r.Prefix {
			t := args[i].text
			if i == 0 {
				t = path.Base(t)
			}
			if args[i].lit && t != p {
				continue next
			}
		}
		return Decision{Deny: true, Rule: r.ID, Reason: r.Reason, Line: r.Line}
	}
	return Decision{}
}

// P4: the shell options a shell's command line may carry; any other is tec-h.unparseable.
var (
	shellFlags     = "ceuxvnlisf"
	shellLongOpts  = map[string]bool{"--login": true, "--noprofile": true, "--norc": true}
	shellOptValues = map[string]bool{"pipefail": true, "errexit": true, "nounset": true, "xtrace": true}
)

var shellNames = map[string]bool{"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true, "mksh": true, "ash": true, "fish": true, "csh": true, "tcsh": true}

// shellCall checks `sh -c script`, a script fed on stdin, or a script file (allowed: files are not read;
// a file named at run time is not). `-n` (noexec) runs nothing.
func (s *shell) shellCall(args []word, io cmdIO) Decision {
	hasC, hasS, noexec := false, false, false
	i := 0
	for i < len(args) {
		t := args[i].text
		if !args[i].lit || t == "-" || t == "--" {
			if t == "-" || t == "--" {
				i++
			}
			break
		}
		if !strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "+") {
			break
		}
		i++
		if strings.HasPrefix(t, "--") {
			if !shellLongOpts[t] {
				return s.g.builtin(ruleUnparse)
			}
			continue
		}
		if t[0] == '+' {
			return s.g.builtin(ruleUnparse)
		}
		for _, c := range t[1:] {
			switch {
			case c == 'o':
				if i >= len(args) || !shellOptValues[args[i].text] {
					return s.g.builtin(ruleUnparse)
				}
				i++
			case !strings.ContainsRune(shellFlags, c):
				return s.g.builtin(ruleUnparse)
			case c == 'c':
				hasC = true
			case c == 's':
				hasS = true
			case c == 'n':
				noexec = true
			}
		}
	}
	if noexec {
		return Decision{}
	}
	if hasS && !hasC { // sh -s a b: the operands are $1 $2, the script is stdin
		return s.shellStdin(io)
	}
	if i < len(args) {
		w := args[i]
		if !w.lit {
			return s.g.builtin(ruleDynSource)
		}
		if !hasC && !stdinPaths[w.text] { // a script file: not read, unless the line wrote it
			d, _ := s.runWritten(w, s.reparse)
			return d
		}
		if !hasC { // the script is the shell's own stdin
			return s.shellStdin(io)
		}
		text := w.text
		if s.xargs && strings.Contains(text, "{}") { // the input is substituted into the script
			text = strings.ReplaceAll(text, "{}", `"$__xargs_input"`)
		}
		// the script's commands read this shell's stdin: sh -c 'exec sh', sh -c 'cat | sh' (qa-R2GS-r1 #1);
		// made before $0 … $9 are set, so io reads with this level's variables
		restore := s.inherit(io)
		// sh -c script name a b: $0 $1 $2 are known when literal; with xargs input appended, the rest are not
		cur := s.save()
		for n := range 10 {
			v := unknownVar
			if j := i + 1 + n; j < len(args) && args[j].lit {
				v = args[j].text
			} else if j >= len(args) && !s.xargs {
				v = ""
			}
			s.vars[strconv.Itoa(n)] = v
		}
		d := s.reparse(text)
		restore()
		s.load(cur)
		return d
	}
	if hasC {
		return Decision{}
	}
	return s.shellStdin(io)
}

// stdinFn reads, in the context it was made in, the stdin of an enclosing sh -c, block or subshell.
type stdinFn func(shell bool) (text *string, decoded []string, d Decision)

// inherit makes io (as seen from the current script) the stdin of the commands checked until restore that
// have none of their own. It reads io with the current pipes and the current enclosing stdin, so the chain
// reaches the outermost pipe through any depth (code-check-R2GS-F3-r1 #1).
func (s *shell) inherit(io cmdIO) (restore func()) {
	src, pipe, parent, st := s.src, s.pipeIn, s.inStdin, s.save()
	s.inStdin = func(shell bool) (*string, []string, Decision) {
		curSrc, curPipe, curIn, cur := s.src, s.pipeIn, s.inStdin, s.save()
		s.src, s.pipeIn, s.inStdin = src, pipe, parent
		s.load(st) // the variables of io's level, not those the inner script set (code-check-R2GS-F3-r2 #1)
		defer func() { s.src, s.pipeIn, s.inStdin = curSrc, curPipe, curIn; s.load(cur) }()
		return s.stdinText(io, shell)
	}
	return func() { s.inStdin = parent }
}

// noStdin: io names no stdin of its own (no pipe, heredoc, here-string or < file).
func noStdin(io cmdIO) bool {
	return io.stdin == nil && !io.stdinDyn && io.from == nil && len(io.reads) == 0
}

// shellStdin checks the script a shell reads on stdin, then, apart (a raw heredoc or trailing \ could
// swallow a joined copy), what a literal printf or echo really prints into it.
func (s *shell) shellStdin(io cmdIO) Decision {
	text, dec, d := s.stdinText(io, true)
	if d.Deny || text == nil {
		return d
	}
	return s.reparseCopies(s.reparse(*text), dec)
}

// reparseCopies checks each decoded copy apart, unless d (the raw text's decision) already denies.
func (s *shell) reparseCopies(d Decision, copies []string) Decision {
	for _, t := range copies {
		if d.Deny {
			break
		}
		d = s.reparse(t)
	}
	return d
}

var fetchers = map[string]bool{"curl": true, "wget": true, "fetch": true, "aria2c": true, "http": true, "https": true,
	"xh": true, "nc": true, "ncat": true, "netcat": true}

// stdinText is the script a shell (shell) or interpreter reads on stdin: a heredoc or here-string, or the
// literal text of an echo/printf or a file-less cat piped into it. A download piped into it cannot be checked.
// For a shell, decoded is what a literal printf or echo prints (each way a shell may), where it differs from text.
func (s *shell) stdinText(io cmdIO, shell bool) (text *string, decoded []string, d Decision) {
	if noStdin(io) && s.inStdin != nil {
		return s.inStdin(shell)
	}
	if io.stdin != nil {
		return io.stdin, nil, Decision{}
	}
	if io.stdinDyn {
		return nil, nil, s.g.builtin(ruleDynSource)
	}
	if io.from == nil {
		return nil, nil, Decision{}
	}
	ce, ok := io.from.Cmd.(*syntax.CallExpr)
	if !ok || len(ce.Args) == 0 {
		return nil, nil, s.g.builtin(ruleDynSource)
	}
	args := make([]word, len(ce.Args))
	for i, a := range ce.Args {
		args[i] = s.word(a)
	}
	for len(args) > 0 && args[0].lit {
		switch path.Base(args[0].text) {
		case "timeout":
			args = skipOpts(args[1:], "sk", []string{"--signal", "--kill-after"})
			if len(args) > 0 {
				args = args[1:]
			}
			continue
		case "nice", "env", "command", "exec", "nohup", "stdbuf", "sudo", "time":
			args = skipOpts(args[1:], "naiouCS", nil)
			continue
		}
		break
	}
	if len(args) == 0 || !args[0].lit {
		return nil, nil, s.g.builtin(ruleDynSource)
	}
	switch name := path.Base(args[0].text); {
	case fetchers[name]:
		return nil, nil, s.g.builtin(ruleDynSource)
	case name == "cat" && !slices.ContainsFunc(args[1:], func(w word) bool {
		return !w.lit || !strings.HasPrefix(w.text, "-") && !stdinPaths[w.text]
	}):
		// a cat with no file operand (options, -, /dev/stdin) passes its own stdin on: a heredoc or
		// here-string, a pipe, or the enclosing sh -c's or block's stdin (sh -c 'cat | sh')
		return s.stdinText(s.redirIO(io.from), shell)
	case (name == "echo" || name == "printf") && len(io.from.Redirs) == 0:
		var parts []string
		for _, w := range args[1:] {
			if !w.lit {
				return nil, nil, s.g.builtin(ruleDynSource)
			}
			if !(name == "echo" && strings.HasPrefix(w.text, "-") && len(parts) == 0) {
				parts = append(parts, w.text)
			}
		}
		t := strings.Join(parts, " ")
		if shell { // the shell reads what printf / echo -e print (plan-r2gs.md S1)
			outs, err := printfOutput(name, parts)
			if err != nil {
				return nil, nil, Decision{Deny: true, Rule: ruleUnsure, Reason: reasonUnsure}
			}
			return &t, slices.DeleteFunc(outs, func(o string) bool { return o == t }), Decision{}
		}
		// printf and echo -e decode escapes first: the interpreter gets a second layer (r5 #2)
		if d, _, _ := codeDecode(echoOctal(t), decKeep, "js"); d != t {
			t += "\n" + d
		}
		return &t, nil, Decision{}
	}
	if shell { // P3: any other producer piped into a shell cannot be checked
		return nil, nil, s.g.builtin(ruleDynSource)
	}
	return nil, nil, Decision{} // an interpreter reading a local file or another program's output
}

// maxWidth and maxDecoded cap what printfOutput builds (plan-r2gs.md 1.2.d).
const (
	maxWidth   = 4096
	maxDecoded = 1 << 20
)

var errDecodedSize = errors.New("printf output over the size cap")

// printfOutput is what echo -e (zsh's plain echo too; args without leading flags) or printf prints, the way
// mvdan's interp/builtin.go builds it. A printf format with \c gives two outputs: bash prints \c as written,
// zsh stops there (code-check-R2GS-r1 #1). The size is bounded before Format allocates anything.
func printfOutput(name string, args []string) ([]string, error) {
	format, calls := strings.TrimSuffix(strings.Repeat("%b ", len(args)), " "), 1
	convs := []byte{'b'}
	if name == "printf" {
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		if len(args) == 0 {
			return nil, nil
		}
		format, args = args[0], args[1:] // the format reads \0056 as \005 then 6, as bash's does
		calls = max(1, len(args))        // every call but the last uses at least one argument
		convs = printfConvs(format)
	}
	args = append([]string{}, args...) // non-nil: with nil args Format fills no % spec
	for i, a := range args {
		if len(convs) > 0 && convs[i%len(convs)] == 'b' { // only %b reads \0NNN; %s prints it as written
			args[i] = echoOctal(a)
		}
	}
	// Bound: each call prints at most the format, its widths and 24 bytes per spec (%o of -1 is 22), and
	// each argument once.
	call := len(format) + 24*strings.Count(format, "%")
	for _, m := range printfWidthRe.FindAllStringSubmatch(format, -1) {
		w, err := strconv.Atoi(m[1])
		if err != nil || w > maxWidth {
			return nil, errDecodedSize
		}
		call += w
	}
	if calls*call+sum(args) > maxDecoded {
		return nil, errDecodedSize
	}
	var outs []string
	if i := printfStop(format); i >= 0 { // zsh: output ends at \c, in the first round
		out, _, err := expand.Format(nil, format[:i], args)
		if err != nil {
			return nil, err
		}
		outs = append(outs, out)
	}
	var b strings.Builder
	for {
		out, n, err := expand.Format(nil, format, args)
		if err != nil {
			return nil, err
		}
		b.WriteString(out)
		args = args[n:]
		if n == 0 || len(args) == 0 {
			return append(outs, b.String()), nil
		}
	}
}

// printfWidthRe: a printf width (Format reads flags then digits after %).
var printfWidthRe = regexp.MustCompile(`%[-+ 0]*([0-9]+)`)

// printfConvs is the conversion letter of each spec in a printf format, in the order arguments meet them
// (Format's grammar: a \ escape, or % then flags and digits then the letter; %% takes no argument).
func printfConvs(format string) (convs []byte) {
	for i := 0; i < len(format); i++ {
		switch format[i] {
		case '\\':
			i++
		case '%':
			i++
			for i < len(format) && strings.IndexByte("+- 0123456789", format[i]) >= 0 {
				i++
			}
			if i < len(format) && format[i] != '%' {
				convs = append(convs, format[i])
			}
		}
	}
	return convs
}

// printfStop is the index of the first \c escape in a printf format, or -1.
func printfStop(format string) int {
	for i := 0; i+1 < len(format); i++ {
		if format[i] == '\\' {
			if format[i+1] == 'c' {
				return i
			}
			i++
		}
	}
	return -1
}

func sum(args []string) (n int) {
	for _, a := range args {
		n += len(a)
	}
	return n
}

// echoOctal applies echo -e's \0NNN (one octal byte) before Format, which would read \0056 as \005 then 6.
func echoOctal(t string) string {
	return echoOctalRe.ReplaceAllStringFunc(t, func(m string) string {
		n, _ := strconv.ParseUint(m[2:], 8, 16)
		return string([]byte{byte(n)})
	})
}

func (s *shell) reparseWords(args []word) Decision {
	var parts []string
	for _, w := range args {
		if !w.lit {
			return s.g.builtin(ruleDynSource)
		}
		parts = append(parts, w.text)
	}
	return s.nested(strings.Join(parts, " "))
}

// interpreter checks the code of a one-liner (python -c, node -e, perl -e, ruby -e) or of a script fed
// on stdin. A script file named literally is allowed (files are not read); one named at run time is not.
func (s *shell) interpreter(name string, args []word, io cmdIO) Decision {
	if name == "deno" && len(args) > 0 && args[0].text == "eval" { // deno eval [opts] code
		if r := skipOpts(args[1:], "", []string{"--ext"}); len(r) > 0 {
			if !r[0].lit {
				return s.g.builtin(ruleDynSource)
			}
			return s.code(name, r[0].text)
		}
		return Decision{}
	}
	for i := 0; i < len(args); i++ {
		t := args[i].text
		if !args[i].lit {
			return s.g.builtin(ruleDynSource)
		}
		if t == "-" {
			break
		}
		if strings.HasPrefix(name, "py") && (t == "-W" || t == "-X") { // an option value, not a script
			i++
			continue
		}
		if !strings.HasPrefix(t, "-") { // a script file: not read, unless the line wrote it
			d, _ := s.runWritten(args[i], func(src string) Decision { return s.code(name, src) })
			return d
		}
		if strings.HasPrefix(name, "py") && strings.HasPrefix(t, "-m") ||
			((name == "node" || name == "nodejs") && (t == "--check" || t == "-c")) || (name == "ruby" && t == "-c") {
			return Decision{} // python -m module; a syntax check runs nothing
		}
		code, attached, isCode := codeFlag(name, t)
		if !isCode {
			continue
		}
		c := word{text: code, lit: true}
		if !attached {
			if i+1 >= len(args) {
				return Decision{}
			}
			c = args[i+1]
		}
		if !c.lit {
			return s.g.builtin(ruleDynSource)
		}
		return s.code(name, c.text)
	}
	text, _, d := s.stdinText(io, false)
	if d.Deny || text == nil {
		return d
	}
	return s.code(name, *text)
}

// codeFlag says whether t is the flag before (or holding) the interpreter's code.
func codeFlag(name, t string) (code string, attached, ok bool) {
	switch {
	case strings.HasPrefix(name, "py"): // -c, or a cluster such as -Ic / -Bc: the code follows the c
		if strings.HasPrefix(t, "--") {
			return "", false, false
		}
		for j := 1; j < len(t); j++ {
			switch t[j] {
			case 'c':
				if j == len(t)-1 {
					return "", false, true
				}
				return t[j+1:], true, true
			case 'W', 'X', 'm':
				return "", false, false
			}
		}
	case name == "node" || name == "nodejs" || name == "bun" || name == "deno":
		switch {
		case t == "-e" || t == "--eval" || t == "-p" || t == "--print" || t == "-pe":
			return "", false, true
		case strings.HasPrefix(t, "--eval="): // --print=X runs no code (node 24)
			return t[len("--eval="):], true, true
		}
	case name == "perl" || name == "ruby":
		if strings.HasPrefix(t, "--") {
			return "", false, false
		}
		if i := strings.IndexAny(t, "eE"); i > 0 {
			if i == len(t)-1 {
				return "", false, true
			}
			return t[i+1:], true, true
		}
	}
	return "", false, false
}

const homeArg = `(?:os\.path\.expanduser\(\s*['"]~['"]\s*\)|(?:require\(\s*['"]os['"]\s*\)|os)\.homedir\(\)|Dir\.home(?:\(\))?|\$ENV\{HOME\}|os\.environ\[\s*['"]HOME['"]\s*\]|os\.getenv\(\s*['"]HOME['"]\s*\)|Path\.home\(\))`

var (
	codeStringRe = regexp.MustCompile(`'((?:[^'\\\n]|\\.)*)'|"((?:[^"\\\n]|\\.)*)"|` + "`([^`\\n]*)`")
	// a recursive delete of / or of home
	codeDeleteRe = regexp.MustCompile(`\b(rmtree|rmSync|rmdirSync|removeSync|rm_rf|rm_r|remove_dir_all)\s*\(?\s*(?:['"]/['"]|` + homeArg + `)\s*[,)][^)]*`)
	// a call that runs its string argument as a command
	// perl's 2-argument open mode before the file name: ">x", ">> x", "+<x"
	codeOpenMode = regexp.MustCompile(`^\+?(?:>>|[<>])\s*`)
	codeExecRe   = regexp.MustCompile(`\b(?:os\s*\.\s*system|os\s*\.\s*popen|subprocess\s*\.\s*\w+|execSync|execFileSync|spawnSync|exec|spawn|system|popen|IO\.popen|Open3\.\w+|%x)\s*[\(\s]`)
)

// codeDeletes reports a recursive delete of / or home; node's rmSync/rmdirSync recurse only with `recursive`.
func codeDeletes(src string) bool {
	for _, m := range codeDeleteRe.FindAllStringSubmatch(src, -1) {
		if !strings.HasSuffix(m[1], "Sync") || strings.Contains(m[0], "recursive") {
			return true
		}
	}
	return false
}

// Interpreter strings with an escape Guard does not decode deny on doubt (plan-r2x X.G 1.1.d). Built in:
// rules.json cannot turn it off.
const (
	ruleUnsure   = "analysis.unsure-escape"
	reasonUnsure = "this one-liner uses an escape Guard can't read; write the path plainly or use the Read tool"
	readHint     = "; to read it, use the Read tool, or cat or jq on the path, outside an interpreter"
)

// codeLit is one string literal of interpreter source. kind: 'e' escapes decode (1.1.a-c), 'r' a python
// raw string, 'q' perl q / ruby %q (only \\ and an escaped delimiter), 'w' a word list (as q; ruby
// %W/%I too, whose escapes the whole-source decode covers), 'x' a command (as e).
type codeLit struct {
	raw         string
	kind        byte
	open, close byte
}

var (
	bareRunRe    = regexp.MustCompile(`[\w.~/-]+`)
	codeBrackets = map[byte]byte{'(': ')', '[': ']', '{': '}', '<': '>'}
)

func identByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// litEnd is the index of the delimiter that closes a literal body starting at from, or -1. A backslash
// skips the next byte; brackets nest; a line-bound literal stops at a newline.
func litEnd(src string, from int, open, close byte, lines bool) int {
	depth := 0
	for i := from; i < len(src); i++ {
		switch c := src[i]; {
		case c == '\\':
			i++
		case c == '\n' && lines:
			return -1
		case c == close && depth == 0:
			return i
		case c == close:
			depth--
		case c == open && open != close:
			depth++
		}
	}
	return -1
}

// codeLiterals finds the string literals of interpreter source (1.1.g). ok is false when a literal never
// ends. Python and JS '…' "…" cannot span lines, so an unclosed one there (a comment's apostrophe) is
// skipped, as codeStringRe did; perl and ruby strings and JS backticks can.
func codeLiterals(name, src string) (lits []codeLit, ok bool) {
	lang := codeLang(name)
	py, perl, ruby := lang == "py", lang == "perl", lang == "ruby"
	for i := 0; i < len(src); i++ {
		c, prev := src[i], byte(' ')
		if i > 0 {
			prev = src[i-1]
		}
		l := codeLit{kind: 'e'}
		body := i + 1
		switch {
		case strings.IndexByte(" \t\n;", prev) >= 0 && ((py || perl || ruby) && c == '#' ||
			!py && !perl && !ruby && c == '/' && i+1 < len(src) && src[i+1] == '/'):
			// a comment (# or // at a line start or after a blank or ;): its quotes open nothing. It only
			// decides that: codeCheck's whole-source pass never trusts the pairing (tie-break R2.X.G.TB).
			if j := strings.IndexByte(src[i:], '\n'); j >= 0 {
				i += j
			} else {
				i = len(src)
			}
			continue
		case py && (strings.HasPrefix(src[i:], `'''`) || strings.HasPrefix(src[i:], `"""`)):
			q := src[i : i+3]
			end := -1
			for j := i + 3; j+3 <= len(src); j++ {
				if src[j] == '\\' {
					j++
				} else if src[j:j+3] == q {
					end = j
					break
				}
			}
			if end < 0 {
				return nil, false
			}
			lits = append(lits, codeLit{raw: src[i+3 : end], kind: 'e'})
			i = end + 2
			continue
		case c == '\'' || c == '"' || c == '`':
			if (perl || ruby) && prev == '$' { // $' $" $` are variables
				continue
			}
			l.open, l.close = c, c
			if py {
				j := i
				for j > 0 && identByte(src[j-1]) {
					j--
				}
				if p := strings.ToLower(src[j:i]); p == "r" || p == "rb" || p == "br" {
					l.kind = 'r'
				}
			}
			if end := litEnd(src, body, c, c, py || (c != '`' && !perl && !ruby)); end >= 0 {
				l.raw = src[body:end]
				lits = append(lits, l)
				i = end
			} else if !py && (c == '`' || perl || ruby) {
				return nil, false
			}
			continue
		case perl && c == 'q' && !identByte(prev) && !strings.ContainsRune("$@%&*>", rune(prev)):
			j := i + 1
			l.kind = 'q'
			if j < len(src) && strings.IndexByte("qwx", src[j]) >= 0 {
				l.kind = map[byte]byte{'q': 'e', 'w': 'w', 'x': 'x'}[src[j]]
				j++
			}
			for j < len(src) && (src[j] == ' ' || src[j] == '\t') {
				j++
			}
			if j >= len(src) || identByte(src[j]) || strings.IndexByte(" \t\n#=,;)}]>", src[j]) >= 0 {
				continue
			}
			body = j
		case ruby && c == '%':
			j := i + 1
			l.kind = 'e'
			if j < len(src) && strings.IndexByte("qQwWiIx", src[j]) >= 0 {
				l.kind = map[byte]byte{'q': 'q', 'Q': 'e', 'w': 'w', 'i': 'w', 'W': 'w', 'I': 'w', 'x': 'x'}[src[j]]
				j++
			} else if j >= len(src) || codeBrackets[src[j]] == 0 {
				continue
			}
			if j >= len(src) || identByte(src[j]) || strings.IndexByte(" \t\n=", src[j]) >= 0 {
				continue
			}
			body = j
		default:
			continue
		}
		l.open, l.close = src[body], src[body]
		if b := codeBrackets[l.open]; b != 0 {
			l.close = b
		}
		end := litEnd(src, body+1, l.open, l.close, false)
		if end < 0 {
			return nil, false
		}
		l.raw = src[body+1 : end]
		lits = append(lits, l)
		i = end
	}
	return lits, true
}

// value decodes a literal's body. unsure: it holds an escape Guard does not decode.
func (l codeLit) value(lang string) (string, bool) {
	switch l.kind {
	case 'r':
		return l.raw, false
	case 'q', 'w':
		var b strings.Builder
		for i := 0; i < len(l.raw); i++ {
			if l.raw[i] == '\\' && i+1 < len(l.raw) && (l.raw[i+1] == '\\' || l.raw[i+1] == l.open || l.raw[i+1] == l.close) {
				i++
			}
			b.WriteByte(l.raw[i])
		}
		return b.String(), false
	}
	return codeString(l.raw, lang)
}

// codeLang is the escape dialect of an interpreter: py, perl, ruby or js.
func codeLang(name string) string {
	switch {
	case strings.HasPrefix(name, "py"):
		return "py"
	case name == "perl" || name == "ruby":
		return name
	}
	return "js"
}

// codeString decodes the escapes of a string body (1.1.a), drops perl's case and quote markers in perl
// (1.1.b), and is unsure at any other backslash sequence (1.1.c).
func codeString(raw, lang string) (string, bool) {
	s, unsure, _ := codeDecode(raw, decStrict, lang)
	return s, unsure
}

// How codeDecode treats a sequence it cannot decode: strict gives up (unsure); keep writes it as written;
// exact writes what lang makes of it (tie-break R2.X.G.TB, amended).
const (
	decStrict = iota
	decKeep
	decExact
)

// echoOctalRe: echo -e, zsh echo and printf %b read \0NNN as one octal byte (r6 #1).
var echoOctalRe = regexp.MustCompile(`\\0[0-7]{1,3}`)

// codeExactNone: the unknown escapes that give nothing, a control or a blank character, per language.
var codeExactNone = map[string]string{"perl": "Fabef", "ruby": "abefvs", "py": "abfv", "js": "bfv"}

// codeDecode is codeString with a mode for sequences it cannot decode. hard: one of them is a code-point
// escape that could stand for any character (\u{…}, \N{…}, a bad \x{…} or \o{…}, \c before a character
// that does not make a control character).
func codeDecode(raw string, mode int, lang string) (string, bool, bool) {
	perl := lang == "perl"
	hard := false
	var b strings.Builder
	digits := func(from, max int, base int) (int, int) { // value and count of up to max digits at from
		v, n := 0, 0
		for ; n < max && from+n < len(raw); n++ {
			d := strings.IndexByte("0123456789abcdef"[:base], raw[from+n]|0x20)
			if raw[from+n] < '0' || d < 0 {
				break
			}
			v = v*base + d
		}
		return v, n
	}
	braced := func(i, base int) (int, bool) { // \x{…} \o{…}: one code point; i is at the {
		v, n := digits(i+1, 9, base)
		if n == 0 || i+1+n >= len(raw) || raw[i+1+n] != '}' || v > 0x10FFFF {
			return 0, false
		}
		b.WriteRune(rune(v))
		return i + 1 + n, true
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			b.WriteByte(raw[i])
			continue
		}
		if i++; i >= len(raw) {
			if mode == decStrict {
				return "", true, false
			}
			if mode == decKeep {
				b.WriteByte('\\')
			}
			break
		}
		at := i
		next := func(k int) byte {
			if i+k < len(raw) {
				return raw[i+k]
			}
			return 0
		}
		ok := true
		switch c := raw[i]; {
		case c == '\\' || c == '\'' || c == '"':
			b.WriteByte(c)
		case c == 'n' || c == 't' || c == 'r':
			b.WriteByte(map[byte]byte{'n': '\n', 't': '\t', 'r': '\r'}[c])
		case c >= '0' && c <= '7':
			v, n := digits(i, 3, 8)
			b.WriteRune(rune(v))
			i += n - 1
		case (c == 'x' || c == 'o') && next(1) == '{':
			i, ok = braced(i+1, map[byte]int{'x': 16, 'o': 8}[c])
		case c == 'x':
			v, n := digits(i+1, 2, 16)
			if ok = n == 2; ok {
				b.WriteRune(rune(v))
				i += n
			}
		case c == 'u' || c == 'U':
			want := map[byte]int{'u': 4, 'U': 8}[c]
			v, n := digits(i+1, want, 16)
			if ok = n == want; ok {
				b.WriteRune(rune(v))
				i += n
			} else if perl && next(1) != '{' {
				ok = true // perl's \u (ucfirst) or \U (uppercase) marker: dropped
			}
		case c == 'l':
			_, n := digits(i+1, 4, 16)
			ok = perl && n < 4 && next(1) != '{'
		case c == 'E' || c == 'Q' || c == 'L':
			ok = perl
		default:
			ok = false
		}
		if ok {
			continue
		}
		if mode == decStrict {
			return "", true, false
		}
		c, n := raw[at], byte(0)
		if at+1 < len(raw) {
			n = raw[at+1]
		}
		ctrl := n != 0 && (n|0x20 >= 'a' && n|0x20 <= 'z' || strings.IndexByte(`@[\]^_?`, n) >= 0)
		if c == 'c' && !ctrl || n == '{' && strings.IndexByte("Nuxo", c) >= 0 {
			hard = true
		}
		i = at
		switch {
		case mode == decKeep || mode == decExact && lang == "py" && c != '\n' && !(c == '\r' && n == '\n') &&
			strings.IndexByte(codeExactNone[lang], c) < 0:
			b.WriteByte('\\') // python keeps an unknown escape as written
			b.WriteByte(c)
		case c == '\n': // a line continuation
		case c == '\r' && n == '\n' || c == 'c' && ctrl && (perl || lang == "ruby"): // \cX: a control character
			i++
		case lang == "ruby" && (c == 'C' || c == 'M') && n == '-' && at+2 < len(raw): // \C-x \M-x
			i += 2
		case strings.IndexByte(codeExactNone[lang], c) >= 0:
		default:
			b.WriteByte(c) // an identity escape: its own character
		}
	}
	return b.String(), false, hard
}

// code checks interpreter source; a protected-path deny carries the read hint (plan-r2x X.G 1.2).
func (s *shell) code(name, src string) Decision {
	d := s.codeCheck(name, src)
	if d.Rule == ruleProtected {
		d.Reason += readHint
	}
	return d
}

// codeCheck checks interpreter source (ported in spirit from cc-safety-net's interpreter analyzer, MIT): a
// protected path in any string, decoded or as written, or in the bare text around them is denied like a
// shell word; an escape Guard cannot decode denies; the strings given to a call that runs a command
// (os.system, subprocess, execSync, system, backticks, qx …) are checked as a command line; a recursive
// delete of / or home is denied.
func (s *shell) codeCheck(name, src string) Decision {
	if codeDeletes(src) {
		return s.g.pack("interpreter.dangerous-command")
	}
	unsure := Decision{Deny: true, Rule: ruleUnsure, Reason: reasonUnsure}
	lits, ok := codeLiterals(name, src)
	if !ok {
		return unsure
	}
	seen := map[string]bool{} // each text is checked once (hook time)
	reaches := func(str string) *protectedPath {
		str = codeOpenMode.ReplaceAllString(str, "")
		if str == "" || seen[str] {
			return nil
		}
		seen[str] = true
		w := word{text: str, lit: true}
		if strings.HasPrefix(str, "~/") || str == "~" {
			w.text = s.g.home + str[1:]
		}
		return s.g.reaches(w, s.cwd, false, false)
	}
	var cmds []string
	// The whole source, comments included, also goes through the escape decode, so a string the scanner
	// paired wrongly (a regex's quote, a nested interpolation, a # that is not a comment) is still checked
	// (tie-break R2.X.G.TB, amended): a code-point escape Guard can't decode denies anywhere, and any other
	// unknown sequence is scanned kept as written and as the language reads it.
	lang := codeLang(name)
	kept, _, hard := codeDecode(src, decKeep, lang)
	if hard {
		return unsure
	}
	exact, _, _ := codeDecode(src, decExact, lang)
	scan := []string{src, kept, exact}
	for _, l := range lits {
		dec, doubt := l.value(lang)
		if doubt {
			return unsure
		}
		strs := []string{l.raw}
		if dec != l.raw {
			strs = append(strs, dec)
		}
		if l.kind == 'w' {
			strs = append(strs, strings.Fields(dec)...)
		}
		for _, str := range strs {
			if p := reaches(str); p != nil {
				return Decision{Deny: true, Rule: ruleProtected, Reason: p.reason}
			}
		}
		if l.kind == 'x' {
			cmds = append(cmds, dec)
		}
	}
	// 1.1.h: a path in plain text anywhere: in the source as written, decoded whole, or in a decoded literal.
	for _, run := range bareRunRe.FindAllString(strings.Join(scan, "\n"), -1) {
		if !strings.Contains(run, "/") && run[0] != '.' && run[0] != '~' {
			continue
		}
		if p := reaches(run); p != nil {
			return Decision{Deny: true, Rule: ruleProtected, Reason: p.reason}
		}
	}
	for _, loc := range codeExecRe.FindAllStringIndex(src, -1) {
		seg := callArgs(src[loc[1]-1:])
		var strs, decs []string
		for _, m := range codeStringRe.FindAllStringSubmatch(seg, -1) {
			raw := m[1] + m[2] + m[3]
			dec, doubt := codeString(raw, lang)
			if doubt {
				dec = raw
			}
			strs, decs = append(strs, raw), append(decs, dec)
		}
		for _, ss := range [][]string{strs, decs} {
			if strings.Contains(seg, "[") { // an argv list: one command
				cmds = append(cmds, strings.Join(ss, " "))
			} else {
				cmds = append(cmds, ss...)
			}
			if slices.Equal(strs, decs) {
				break
			}
		}
	}
	for _, m := range regexp.MustCompile("`([^`\\n]+)`").FindAllStringSubmatch(src, -1) {
		cmds = append(cmds, m[1])
	}
	for _, c := range cmds {
		d := s.reparse(c)
		if !d.Deny || d.Rule == ruleUnparse || d.Rule == ruleDynamic || d.Rule == ruleDynSource {
			continue
		}
		if d.Rule == ruleProtected || d.Line > 0 {
			return d
		}
		return s.g.pack("interpreter.dangerous-command")
	}
	return Decision{}
}

// callArgs is the text of a call's arguments: from its opening ( to the matching ), or to the line's end.
func callArgs(s string) string {
	if !strings.HasPrefix(s, "(") {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			return s[:i]
		}
		return s
	}
	depth := 0
	for i, c := range s {
		switch c {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return s[:i+1]
			}
		}
	}
	return s
}

var readOnly = map[string]bool{"cat": true, "head": true, "tail": true, "ls": true, "stat": true, "wc": true, "grep": true, "jq": true}

// protectedArgs denies a command naming a built-in protected path, unless it only reads (the read-only
// list with no write redirect, or the one `sqlite3 -safe` read form). sqlite3 gets its own rule id.
func (s *shell) protectedArgs(name string, args []word, io cmdIO) Decision {
	hit, reason := s.writeHit(name, args, io)
	ancestors := name == "rm" || name == "mv"
	ro := (readOnly[name] && len(io.writes) == 0) || noFileArgs[name]
	if hit == nil && !ro {
		for _, w := range lnTargets(name, args) { // a link to a Guard path or a folder holding one reaches it
			if hit = s.g.reaches(w, s.cwd, true, false); hit != nil {
				break
			}
		}
	}
	if hit == nil && !ro {
		for _, w := range slices.Concat(io.reads, args[1:]) {
			if hit = s.g.reaches(w, s.cwd, ancestors, false); hit != nil {
				break
			}
			if v, ok := afterEquals(w); ok {
				if hit = s.g.reaches(v, s.cwd, ancestors, false); hit != nil {
					break
				}
			}
			if strings.HasPrefix(w.text, "file:") && w.lit {
				if hit = s.g.reaches(word{text: sqliteURIPath(w.text), lit: true}, s.cwd, false, false); hit != nil {
					break
				}
			}
		}
	}
	if hit == nil {
		return Decision{}
	}
	if name == "sqlite3" {
		if len(io.writes) == 0 && sqliteSafeRead(args[1:]) {
			return Decision{}
		}
		return s.g.builtin(ruleSqlite)
	}
	if reason == "" {
		reason = hit.reason
	}
	return Decision{Deny: true, Rule: ruleProtected, Reason: reason}
}

// writeHit: a redirect target or a write target of the command reaches a protected path; the target of a
// recursive copy or extract also when it holds one (reason then says so).
func (s *shell) writeHit(name string, args []word, io cmdIO) (*protectedPath, string) {
	ts, anc := writeTargets(name, args)
	for _, w := range slices.Concat(io.writes, ts, anc) {
		if hit := s.g.reaches(w, s.cwd, false, true); hit != nil {
			return hit, ""
		}
	}
	for _, w := range anc {
		if hit := s.g.reaches(w, s.cwd, true, true); hit != nil {
			return hit, reasonAncestor
		}
	}
	return nil, ""
}

// lnTargets are the paths an ln -s link points to: a relative target resolves against the link's folder
// (-t DIR, the link name's folder, or the link name when it is a folder the link goes into).
func lnTargets(name string, args []word) []word {
	if name != "ln" {
		return nil
	}
	symbolic := slices.ContainsFunc(args[1:], func(w word) bool {
		return w.lit && (w.text == "--symbolic" || strings.HasPrefix(w.text, "-") && !strings.HasPrefix(w.text, "--") && strings.Contains(w.text, "s"))
	})
	var dirs []string
	var targets, own []word
	for i := 1; i < len(args); i++ {
		w := args[i]
		short := w.lit && strings.HasPrefix(w.text, "-") && !strings.HasPrefix(w.text, "--")
		switch t := w.text; {
		case w.lit && t == "--target-directory" && i+1 < len(args):
			i++
			dirs = []string{args[i].text}
		case w.lit && strings.HasPrefix(t, "--target-directory="):
			dirs = []string{t[len("--target-directory="):]}
		case short && strings.Contains(t, "t"): // -t DIR, -tDIR, -st DIR
			if j := strings.IndexByte(t, 't'); j < len(t)-1 {
				dirs = []string{t[j+1:]}
			} else if i+1 < len(args) {
				i++
				dirs = []string{args[i].text}
			}
		case !(w.lit && strings.HasPrefix(t, "-") && t != "-"):
			targets = append(targets, w)
		}
	}
	// P2: an ln operand or target folder that is protected or holds a protected path denies
	own = slices.Clone(targets)
	for _, d := range dirs {
		own = append(own, word{text: d, lit: true})
	}
	if !symbolic {
		return own
	}
	if dirs == nil && len(targets) == 1 {
		dirs = []string{"."}
	} else if dirs == nil && len(targets) > 1 {
		link := targets[len(targets)-1].text
		dirs, targets = []string{path.Dir(link), link}, targets[:len(targets)-1]
	}
	out := own
	for _, t := range targets {
		if !t.lit || filepath.IsAbs(t.text) {
			continue // already in own
		}
		for _, d := range dirs {
			out = append(out, word{text: d + "/" + t.text, lit: true})
		}
	}
	return out
}

// operands are a command's words that are not options.
func operands(args []word) []word {
	var ops []word
	for _, w := range args[1:] {
		if !(w.lit && strings.HasPrefix(w.text, "-") && w.text != "-") {
			ops = append(ops, w)
		}
	}
	return ops
}

// noFileArgs are commands whose arguments are never files they open (their redirects are still checked).
var noFileArgs = map[string]bool{"echo": true, "printf": true, "test": true, "[": true, "true": true, "false": true,
	"sleep": true, "dirname": true, "basename": true}

// optKeyRe is the key of a word whose value after `=` may be a path: --opt=, NAME=, a.config.key=.
var optKeyRe = regexp.MustCompile(`^-{0,2}[A-Za-z_][A-Za-z0-9_.-]*$`)

// afterEquals is the value of an `--opt=value`, `of=value` or `core.worktree=value` word (any literal word).
func afterEquals(w word) (word, bool) {
	i := strings.IndexByte(w.text, '=')
	if i < 0 || (!w.lit && !optKeyRe.MatchString(w.text[:i])) {
		return word{}, false
	}
	v := word{text: w.text[i+1:], lit: w.lit, glob: w.glob}
	if w.glob {
		v.alts = []string{escapeGlob(v.text)}
	}
	return v, true
}

func sqliteURIPath(u string) string {
	p := strings.TrimPrefix(u, "file:")
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	return p
}

// sqliteOperands are sqlite3's words that are not options or option values: the database, then SQL.
func sqliteOperands(args []word) []word {
	value := map[string]bool{"-cmd": true, "-init": true, "-separator": true, "-newline": true, "-nullvalue": true,
		"-mmap": true, "-vfs": true, "-maxsize": true, "-lookaside": true, "-pagecache": true, "-heap": true, "-escape": true}
	var ops []word
	for i := 0; i < len(args); i++ {
		switch t := args[i].text; {
		case args[i].lit && value[t]:
			i++
		case args[i].lit && strings.HasPrefix(t, "-"):
		default:
			ops = append(ops, args[i])
		}
	}
	return ops
}

var sqliteWriteRe = regexp.MustCompile(`(?i)\b(insert|update|delete|replace|create|drop|alter|attach|detach|pragma|vacuum|reindex)\b`)

// sqliteSafeRead: -safe, one database opened read-only (-readonly, or a file: URI with mode=ro), and
// exactly one SQL argument that is a single SELECT or WITH … SELECT statement.
func sqliteSafeRead(args []word) bool {
	safe, ro := false, false
	var pos []word
	for _, w := range args {
		if !w.lit { // only the database may be named at run time
			if len(pos) > 0 {
				return false
			}
			pos = append(pos, w)
			continue
		}
		switch t := w.text; {
		case t == "-safe":
			safe = true
		case t == "-readonly":
			ro = true
		case strings.HasPrefix(t, "-"):
			switch t {
			case "-json", "-csv", "-header", "-noheader", "-line", "-list", "-column", "-box", "-table", "-markdown", "-batch", "-bail":
			default:
				return false // -cmd, -init and anything unknown
			}
		default:
			pos = append(pos, w)
		}
	}
	if !safe || len(pos) != 2 {
		return false
	}
	db, sql := pos[0].text, strings.TrimSpace(pos[1].text)
	if strings.HasPrefix(db, "file:") && strings.Contains(db, "mode=ro") {
		ro = true
	}
	sql = strings.TrimSpace(strings.TrimSuffix(sql, ";"))
	lower := strings.ToLower(sql)
	return ro && !strings.Contains(sql, ";") && !strings.HasPrefix(sql, ".") &&
		(strings.HasPrefix(lower, "select") || (strings.HasPrefix(lower, "with") && strings.Contains(lower, "select"))) &&
		!sqliteWriteRe.MatchString(sql)
}

// writeTargets are the files a command writes by its own arguments (plan G.1.2); anc are the targets of a
// recursive copy or extract, which also reach a protected path they hold.
// opTargets (P2): every operand and option value of cp/mv/install/ln, as itself and as <it>/<base of each
// other literal operand>.
func opTargets(args []word) []word {
	var ws []word
	optAfter, operand := false, false // GNU takes options after operands
	for _, w := range args[1:] {
		if w.lit && strings.HasPrefix(w.text, "-") && w.text != "-" {
			optAfter = optAfter || operand && w.text != "--"
			if v, ok := afterEquals(w); ok {
				ws = append(ws, v)
			}
			continue
		}
		operand = true
		if w.lit { // shortcut: a run-time operand stays a source (stated limit, DECISION on BLOCKER R2.G.F3)
			ws = append(ws, w)
		}
	}
	out := slices.Clone(ws)
	// The pairs cost len² filesystem walks, so they are built for up to 16 words. Above that, with all
	// literal operands and options first, only the last operand or a -t value is a folder target, and
	// copyTargets has those; with a glob or an option after an operand the targets are unknown.
	if len(ws) > 16 {
		if optAfter || slices.ContainsFunc(ws, func(w word) bool { return w.glob }) {
			return append(out, word{})
		}
		return out
	}
	for i, t := range ws {
		for j, o := range ws {
			if i != j && t.lit && !t.glob && o.lit && !o.glob {
				out = append(out, word{text: strings.TrimSuffix(t.text, "/") + "/" + path.Base(o.text), lit: true})
			}
		}
	}
	return out
}

func writeTargets(name string, args []word) (ts, anc []word) {
	ops := operands(args)
	switch name {
	case "tee", "truncate", "rm", "shred", "touch", "mkdir", "rmdir", "unlink", "chmod", "chown", "chgrp",
		"chflags", "xattr", "patch":
		return ops, nil
	case "rsync", "ditto":
		if len(ops) > 0 {
			return ops, ops[len(ops)-1:]
		}
	case "cp", "install", "ln", "mv":
		ts, anc = copyTargets(name, args)
		return append(ts, opTargets(args)...), anc
	case "dd":
		for _, w := range args[1:] {
			if strings.HasPrefix(w.text, "of=") {
				v, _ := afterEquals(w)
				return []word{v}, nil
			}
		}
	case "sed":
		for _, w := range args[1:] {
			if strings.HasPrefix(w.text, "-i") || strings.HasPrefix(w.text, "--in-place") {
				if len(ops) > 1 {
					return ops[1:], nil
				}
			}
		}
	case "perl", "ruby":
		return inPlaceFiles(args), nil
	case "tar":
		extract := slices.ContainsFunc(args[1:2], func(w word) bool { return strings.Contains(strings.TrimLeft(w.text, "-"), "x") }) ||
			slices.ContainsFunc(args[1:], func(w word) bool {
				return w.text == "--extract" || w.text == "--get" || strings.HasPrefix(w.text, "-") && !strings.HasPrefix(w.text, "--") && strings.Contains(w.text, "x")
			})
		if extract {
			anc = optValues(args, "C", "fbTXLNgKVH", []string{"--directory"})
		}
		return args[1:], anc
	case "unzip":
		return args[1:], optValues(args, "d", "P", nil)
	case "curl":
		return optValues(args, "oDc", "AbCdeEFHKmPQrtTuUwxXyYz",
			[]string{"--output", "--dump-header", "--cookie-jar", "--output-dir", "--trace", "--trace-ascii", "--stderr"}), nil
	case "wget":
		return optValues(args, "OPoa", "eilQtTwUARIXDB",
			[]string{"--output-document", "--directory-prefix", "--output-file", "--append-output"}), nil
	case "sqlite3":
		if !sqliteSafeRead(args[1:]) {
			if ops := sqliteOperands(args[1:]); len(ops) > 0 {
				return ops[:1], nil
			}
		}
	}
	return nil, nil
}

// shortValueOpts: cp/mv/install/ln short options that take a value (GNU), so their value is not an operand.
var shortValueOpts = map[string]string{"cp": "S", "mv": "S", "ln": "S", "install": "Smog"}

// longOpts: each command's GNU long options (coreutils 9); true = it takes a value in the next word when
// not given with =. Options whose value is optional take it only after =.
var longOpts = map[string]map[string]bool{
	"cp": {"--archive": false, "--attributes-only": false, "--backup": false, "--copy-contents": false,
		"--debug": false, "--dereference": false, "--force": false, "--interactive": false, "--link": false,
		"--no-clobber": false, "--no-dereference": false, "--preserve": false, "--no-preserve": true,
		"--parents": false, "--recursive": false, "--reflink": false, "--remove-destination": false,
		"--sparse": true, "--strip-trailing-slashes": false, "--suffix": true, "--symbolic-link": false,
		"--target-directory": true, "--no-target-directory": false, "--update": false, "--verbose": false,
		"--keep-directory-symlink": false, "--one-file-system": false, "--context": false, "--exchange": false,
		"--help": false, "--version": false},
	"mv": {"--backup": false, "--debug": false, "--exchange": false, "--force": false, "--interactive": false,
		"--no-clobber": false, "--no-copy": false, "--strip-trailing-slashes": false, "--suffix": true,
		"--target-directory": true, "--no-target-directory": false, "--update": false, "--verbose": false,
		"--context": false, "--help": false, "--version": false},
	"ln": {"--backup": false, "--directory": false, "--force": false, "--interactive": false, "--logical": false,
		"--no-dereference": false, "--physical": false, "--relative": false, "--symbolic": false, "--suffix": true,
		"--target-directory": true, "--no-target-directory": false, "--verbose": false, "--help": false,
		"--version": false},
	"install": {"--backup": false, "--compare": false, "--debug": false, "--directory": false, "--group": true,
		"--mode": true, "--owner": true, "--preserve-timestamps": false, "--preserve-context": false,
		"--context": false, "--strip": false, "--strip-program": true, "--suffix": true,
		"--target-directory": true, "--no-target-directory": false, "--verbose": false, "--help": false,
		"--version": false},
}

// longOpt is the long option of cmd that opt names: an exact name, or a prefix of exactly one (GNU getopt).
// "" for an unknown or ambiguous one (the command then fails before it writes).
func longOpt(cmd, opt string) string {
	if _, ok := longOpts[cmd][opt]; ok {
		return opt
	}
	found := ""
	for name := range longOpts[cmd] {
		if len(opt) > 2 && strings.HasPrefix(name, opt) {
			if found != "" {
				return ""
			}
			found = name
		}
	}
	return found
}

// copyTargets: the destination (last operand, or -t DIR) and, as a copy into a folder writes
// <folder>/<source name>, that path for each source; mv's sources too (they are removed). The
// destination of a recursive copy (cp -r/-R/-a, install -d) is an ancestor target.
func copyTargets(name string, args []word) (ts, anc []word) {
	var srcs []word
	var dst *word
	recursive := false
	for i := 1; i < len(args); i++ {
		w := args[i]
		t := w.text
		switch {
		case !w.lit || !strings.HasPrefix(t, "-") || t == "-":
			srcs = append(srcs, w)
		case t == "--":
			srcs = append(srcs, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(t, "--"): // GNU takes any unambiguous prefix of a long option
			opt, _, eq := strings.Cut(t, "=")
			switch opt = longOpt(name, opt); {
			case opt == "--target-directory":
				d, _ := afterEquals(w)
				if !eq && i+1 < len(args) {
					i++
					d = args[i]
				}
				dst = &d
			case !eq && longOpts[name][opt]:
				i++ // its value
			default:
				recursive = recursive || opt == "--recursive" || opt == "--archive"
			}
		default: // a short cluster: flags, then -t DIR or an option that takes a value (the rest or the next word)
			for j := 1; j < len(t); j++ {
				c := t[j]
				if c == 't' || strings.IndexByte(shortValueOpts[name], c) >= 0 {
					d := word{text: t[j+1:], lit: true}
					if j == len(t)-1 && i+1 < len(args) {
						i++
						d = args[i]
					}
					if c == 't' {
						dst = &d
					}
					break
				}
				recursive = recursive || strings.IndexByte("rRa", c) >= 0 || name == "install" && c == 'd'
			}
		}
	}
	if dst == nil {
		if len(srcs) == 0 {
			return nil, nil
		}
		dst, srcs = &srcs[len(srcs)-1], srcs[:len(srcs)-1]
	}
	ts = []word{*dst}
	for _, src := range srcs {
		into := word{text: dst.text, lit: false} // <dst>/<a name known at run time>
		switch {
		case dst.lit && src.lit && !src.glob: // <dst>/<name>, or <dst>/<name>/<name> when that is a folder
			b := dst.text + "/" + path.Base(src.text)
			ts = append(ts, word{text: b + "/" + path.Base(src.text), lit: true})
			into = word{text: b, lit: true}
		case dst.lit && src.lit: // a glob: <dst>/<match>
			// shortcut: <dst>/<match>/<match> (a file copied onto a folder of its own name) is not traced
			// for globs; it reaches only a protected path ending in a repeated name. Trace it if one does.
			into = word{text: dst.text + "/", lit: true, glob: true, leaf: true, dots: src.dots}
			for _, alt := range src.alts {
				into.alts = append(into.alts, escapeGlob(dst.text)+"/"+path.Base(alt))
			}
		case dst.lit:
			into.text += "/"
		}
		ts = append(ts, into)
	}
	if name == "mv" {
		ts = append(ts, srcs...)
	}
	if recursive && name != "mv" && name != "ln" {
		anc = []word{*dst}
	}
	return ts, anc
}

// inPlaceFiles are the files perl -i / ruby -i edit: the operands after the -e code (or after the script).
func inPlaceFiles(args []word) []word {
	inPlace, code := false, false
	var ops []word
	for i := 1; i < len(args); i++ {
		t := args[i].text
		if !args[i].lit || !strings.HasPrefix(t, "-") || t == "-" {
			ops = append(ops, args[i])
			continue
		}
		if strings.HasPrefix(t, "--") {
			continue
		}
		inPlace = inPlace || strings.Contains(t, "i")
		if j := strings.IndexAny(t, "eE"); j > 0 {
			code = true
			if j == len(t)-1 {
				i++
			}
		}
	}
	if !inPlace {
		return nil
	}
	if !code && len(ops) > 0 {
		ops = ops[1:] // the script file
	}
	return ops
}

// optValues are the values of a command's options: short letters in out (-o FILE, -oFILE, in a cluster
// -sSo FILE) and long ones (--output FILE, --output=FILE). Letters in other take a value too and end a
// cluster.
func optValues(args []word, out, other string, long []string) []word {
	var vs []word
	for i := 1; i < len(args); i++ {
		w := args[i]
		t := w.text
		if t == "--" {
			break
		}
		if strings.HasPrefix(t, "--") {
			for _, l := range long {
				if t == l && i+1 < len(args) {
					i++
					vs = append(vs, args[i])
				} else if strings.HasPrefix(t, l+"=") {
					v, _ := afterEquals(w)
					vs = append(vs, v)
				}
			}
			continue
		}
		if !strings.HasPrefix(t, "-") {
			continue
		}
		for j := 1; j < len(t); j++ {
			c := t[j]
			if !strings.ContainsRune(out+other, rune(c)) {
				continue
			}
			v := word{text: t[j+1:], lit: w.lit}
			if j == len(t)-1 && w.lit {
				if i+1 >= len(args) {
					break
				}
				i++
				v = args[i]
			}
			if strings.IndexByte(out, c) >= 0 {
				vs = append(vs, v)
			}
			break
		}
	}
	return vs
}

func (s *shell) packDecide(name string, args []word, io cmdIO) Decision {
	switch name {
	case "git":
		return s.git(args, slices.ContainsFunc(io.env, func(n string) bool { return strings.HasPrefix(n, "GIT_") }))
	case "rm":
		return s.rm(args)
	case "find":
		return s.find(args)
	}
	return Decision{}
}
