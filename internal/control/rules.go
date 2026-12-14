package control

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Rules is <root>/.tec-h/rules.json. Every rule has an id and a reason; Line is the rule's line in the file.
type Rules struct {
	Block   []BlockRule
	Protect []ProtectRule
	Caps    []json.RawMessage // R1 Guard cap overrides, applied by Guard (R1); here only checked and counted
	Off     map[string]int    // pack rule id → line
}

// BlockRule denies a command whose words start with Prefix.
type BlockRule struct {
	ID     string   `json:"id"`
	Prefix []string `json:"prefix"`
	Reason string   `json:"reason"`
	Line   int      `json:"-"`
}

// ProtectRule denies writes to Paths (globs relative to the root, `**` = any folders).
type ProtectRule struct {
	ID     string   `json:"id"`
	Paths  []string `json:"paths"`
	Reason string   `json:"reason"`
	Line   int      `json:"-"`
}

// RulesFile is the rules file of a root.
func RulesFile(root string) string { return filepath.Join(root, ".tec-h", "rules.json") }

// LoadRules reads the root's rules.json: nil, nil when there is none; the bytes are returned for the
// confirm check. A bad file's error names its line.
func LoadRules(root string) (*Rules, []byte, error) {
	b, err := os.ReadFile(RulesFile(root))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	r, err := ParseRules(b)
	return r, b, err
}

// ParseRules parses rules.json; every error names the line, as "line N: …".
func ParseRules(src []byte) (*Rules, error) {
	r := &Rules{Off: map[string]int{}}
	dec := json.NewDecoder(bytes.NewReader(src))
	fail := func(off int64, format string, a ...any) error {
		return fmt.Errorf("line %d: %s", lineAt(src, off), fmt.Sprintf(format, a...))
	}
	syntaxErr := func(err error) error {
		var se *json.SyntaxError
		if errors.As(err, &se) {
			return fail(se.Offset, "%v", err)
		}
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) {
			return fail(te.Offset, "%v", err)
		}
		return fail(dec.InputOffset(), "%v", err)
	}
	if t, err := dec.Token(); err != nil {
		return nil, syntaxErr(err)
	} else if t != json.Delim('{') {
		return nil, fail(0, "rules.json must be a JSON object")
	}
	for dec.More() {
		keyOff := elemStart(src, dec.InputOffset())
		t, err := dec.Token()
		if err != nil {
			return nil, syntaxErr(err)
		}
		key, _ := t.(string)
		if t, err := dec.Token(); err != nil {
			return nil, syntaxErr(err)
		} else if t != json.Delim('[') {
			return nil, fail(keyOff, "%q must be a list", key)
		}
		for dec.More() {
			off := elemStart(src, dec.InputOffset())
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return nil, syntaxErr(err)
			}
			line := lineAt(src, off)
			var head struct{ ID, Reason string }
			if err := json.Unmarshal(raw, &head); err != nil {
				return nil, fail(off, "%v", err)
			}
			if head.ID == "" || head.Reason == "" {
				return nil, fail(off, "every rule needs an id and a reason")
			}
			switch key {
			case "block":
				var b BlockRule
				if err := json.Unmarshal(raw, &b); err != nil || len(b.Prefix) == 0 {
					return nil, fail(off, "block rule %q needs a prefix (a list of words)", head.ID)
				}
				b.Line = line
				r.Block = append(r.Block, b)
			case "protect":
				var p ProtectRule
				if err := json.Unmarshal(raw, &p); err != nil || len(p.Paths) == 0 {
					return nil, fail(off, "protect rule %q needs paths (a list of globs)", head.ID)
				}
				p.Line = line
				r.Protect = append(r.Protect, p)
			case "caps":
				r.Caps = append(r.Caps, raw)
			case "off":
				if _, ok := packReasons[head.ID]; !ok {
					return nil, fail(off, "%q is not a rule of the destructive pack", head.ID)
				}
				r.Off[head.ID] = line
			default:
				return nil, fail(keyOff, "unknown key %q (block, protect, caps, off)", key)
			}
		}
		if _, err := dec.Token(); err != nil {
			return nil, syntaxErr(err)
		}
	}
	if _, err := dec.Token(); err != nil {
		return nil, syntaxErr(err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fail(dec.InputOffset(), "text after the rules object")
	}
	return r, nil
}

// Weakens reports whether the rules turn something off or loosen a cap (they need the owner's confirm).
func (r *Rules) Weakens() bool { return len(r.Off) > 0 || len(r.Caps) > 0 }

func elemStart(src []byte, off int64) int64 {
	for off < int64(len(src)) && strings.ContainsRune(" \t\r\n,[", rune(src[off])) {
		off++
	}
	return off
}

func lineAt(src []byte, off int64) int {
	if off > int64(len(src)) {
		off = int64(len(src))
	}
	return 1 + bytes.Count(src[:off], []byte("\n"))
}

//go:embed packs/destructive.json
var packJSON []byte

var packReasons = func() map[string]string {
	var p struct{ Rules []struct{ ID, Reason string } }
	if err := json.Unmarshal(packJSON, &p); err != nil {
		panic(err)
	}
	m := map[string]string{}
	for _, r := range p.Rules {
		m[r.ID] = r.Reason
	}
	return m
}()

// Built-in rules (not in the pack, so rules.json cannot turn them off).
const (
	ruleProtected = "tec-h.protected-path"
	ruleSqlite    = "tec-h.sqlite-needs-safe"
	ruleVerb      = "tec-h.verb"
	ruleDynamic   = "tec-h.dynamic-command"
	ruleUnparse   = "tec-h.unparseable"
	ruleDynSource = "analysis.dynamic-shell-source"
)

var builtinReasons = map[string]string{
	ruleSqlite:    `use ` + "`" + `sqlite3 -safe -readonly <db> "select …"` + "`" + ` to read it`,
	ruleVerb:      "run this yourself, outside an agent",
	ruleDynamic:   "the command name is built at run time, so Guard rules cannot check it; write the command name literally",
	ruleUnparse:   "Guard rules could not read this command; write it as a plain shell command",
	ruleDynSource: "shell execution source cannot be verified safely. Use a literal command string or ask the user to run it manually.",
}

// RuleReason is rule id's reason: the pack's, else the built-in's, else "".
func RuleReason(id string) string {
	if r, ok := packReasons[id]; ok {
		return r
	}
	return builtinReasons[id]
}

// Decision is a hook's answer for one tool call.
type Decision struct {
	Deny   bool
	Rule   string
	Reason string
	Line   int // rules.json line of the rule; 0 = built-in or pack
}

// ToolCall is the part of a PreToolUse payload a decision reads.
type ToolCall struct {
	Tool    string   // Bash, Edit, Write, MultiEdit, NotebookEdit, apply_patch; other tools pass
	Command string   // Bash: the command; apply_patch: the patch text
	Paths   []string // Edit/Write/MultiEdit/NotebookEdit file paths
	Cwd     string   // the payload cwd; "" = the root
}

// Writes reports whether the tool can change files (these are the calls a bad or unconfirmed rules file denies).
func (c ToolCall) Writes() bool {
	switch c.Tool {
	case "Bash", "Edit", "Write", "MultiEdit", "NotebookEdit", "apply_patch":
		return true
	}
	return false
}

// Decide runs the built-in rules, the destructive pack (minus rules.json's off list) and rules.json's own rules.
func (g *Guard) Decide(c ToolCall) Decision {
	cwd := c.Cwd
	if cwd == "" {
		cwd = g.Root
	}
	switch c.Tool {
	case "Bash":
		return (&shell{g: g, start: cwd, cwd: cwd}).script(c.Command)
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		return g.pathsDecide(c.Paths, cwd)
	case "apply_patch":
		return g.pathsDecide(patchPaths(c.Command), cwd)
	}
	return Decision{}
}

func (g *Guard) pathsDecide(ps []string, cwd string) Decision {
	var ws []word
	for _, p := range ps {
		ws = append(ws, word{text: p, lit: true})
	}
	return g.writeTargets(ws, cwd)
}

// writeTargets denies a write to a protected path or to a path a protect rule names.
func (g *Guard) writeTargets(ws []word, cwd string) Decision {
	for _, w := range ws {
		if p := g.reaches(w, cwd, false, true); p != nil {
			return Decision{Deny: true, Rule: ruleProtected, Reason: p.reason}
		}
	}
	if g.Rules == nil {
		return Decision{}
	}
	for _, r := range g.Rules.Protect {
		for _, glob := range r.Paths {
			for _, w := range ws {
				if g.protectMatches(glob, w, cwd) {
					return Decision{Deny: true, Rule: r.ID, Reason: r.Reason, Line: r.Line}
				}
			}
		}
	}
	return Decision{}
}

// protectMatches: a literal path matches the glob; a word that is not literal matches when its literal
// prefix lies in the root (it could name anything there) or is unknown. A worktree chat checks both its
// root and the main checkout (R2.WT.G).
func (g *Guard) protectMatches(glob string, w word, cwd string) bool {
	roots := []string{g.Root}
	if g.mainRoot != "" {
		roots = append(roots, g.mainRoot)
	}
	if !w.lit || w.glob {
		pre := w.text
		if i := strings.IndexAny(pre, "*?[{"); i >= 0 {
			pre = pre[:i]
		}
		abs, ok := absPrefix(pre, cwd)
		if !ok || pre == "" {
			return true
		}
		for _, root := range roots {
			if within(abs, root) || within(root, strings.TrimSuffix(abs, "/")) {
				return true
			}
		}
		return false
	}
	abs, ok := absPath(w.text, cwd)
	if !ok {
		return true
	}
	phys := physical(joinRaw(cwd, w.text))
	for _, root := range roots {
		pat := filepath.Join(root, glob)
		for _, p := range []string{pat, physical(pat)} {
			if globMatch(p, abs) || globMatch(p, resolveExisting(abs)) || globMatch(p, phys) {
				return true
			}
		}
	}
	return false
}

// globMatch matches a whole path against a glob whose `**` element matches any number of folders.
func globMatch(pat, p string) bool {
	return matchParts(strings.Split(fold(pat), "/"), strings.Split(fold(p), "/"))
}

func matchParts(pat, p []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(p); i++ {
				if matchParts(pat[1:], p[i:]) {
					return true
				}
			}
			return false
		}
		if len(p) == 0 {
			return false
		}
		if ok, err := filepath.Match(pat[0], p[0]); err != nil || !ok {
			return false
		}
		pat, p = pat[1:], p[1:]
	}
	return len(p) == 0
}

// patchPaths lists the files an apply_patch text touches (its Add/Update/Delete File and Move to headers).
func patchPaths(patch string) []string {
	var ps []string
	for _, l := range strings.Split(patch, "\n") {
		l = strings.TrimRight(l, "\r")
		for _, h := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "} {
			if strings.HasPrefix(l, h) {
				ps = append(ps, strings.TrimSpace(l[len(h):]))
			}
		}
	}
	return ps
}

func (g *Guard) builtin(rule string) Decision {
	return Decision{Deny: true, Rule: rule, Reason: builtinReasons[rule]}
}

// pack is the destructive-pack decision for rule, or no decision when rules.json turns it off.
func (g *Guard) pack(rule string) Decision {
	if g.Rules != nil {
		if _, off := g.Rules.Off[rule]; off {
			return Decision{}
		}
	}
	return Decision{Deny: true, Rule: rule, Reason: packReasons[rule]}
}
