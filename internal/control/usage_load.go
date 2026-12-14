package control

// What an account home loads at the start of a chat: R3.S4's setup reader (moved here from setup.go so the Kit
// and `tec-h setup` share one reader; DECISION manager on QUESTION R2.K2). Only the allowlisted files are opened,
// and only names and counts leave it, never a value.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode"
)

// allowRe is every file setup may open under an account home (plan S4.4); nothing else is ever read there.
var allowRe = regexp.MustCompile(`^(skills|skills/[^/]+/SKILL\.md|plugins/installed_plugins\.json|settings\.json|\.claude\.json|config\.toml)$`)

// OpenFile opens every allowlisted file; tests replace it to record the paths asked for.
var OpenFile = func(p string, flag int) (*os.File, error) { return os.OpenFile(p, flag, 0) }

// AllowOpen opens home/rel only when rel is on the allowlist and has no "." or ".." part, and only a
// regular file (the skills folder: a folder). A link as the last part is refused; O_NONBLOCK keeps a pipe from hanging.
func AllowOpen(home, rel string) (*os.File, error) {
	if !allowRe.MatchString(rel) || slices.ContainsFunc(strings.Split(rel, "/"), func(p string) bool { return p == "." || p == ".." }) {
		return nil, fmt.Errorf("setup does not read %s", rel)
	}
	flag := os.O_RDONLY | syscall.O_NONBLOCK
	if rel != "skills" { // shortcut: a linked skills folder is followed (users link shared skill sets); upgrade if that matters
		flag |= syscall.O_NOFOLLOW
	}
	f, err := OpenFile(filepath.Join(home, rel), flag)
	if err != nil {
		return nil, err
	}
	if fi, err := f.Stat(); err != nil || fi.IsDir() != (rel == "skills") || (rel != "skills" && !fi.Mode().IsRegular()) {
		f.Close()
		return nil, fmt.Errorf("setup does not read %s: not a plain file", rel)
	}
	return f, nil
}

// ReadAllowed reads an allowed file, at most 1 MiB.
func ReadAllowed(home, rel string) ([]byte, error) {
	f, err := AllowOpen(home, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 1<<20))
}

var tomlMCPRe = regexp.MustCompile(`(?m)^\s*\[mcp_servers\.(?:"([^"\]]+)"|([A-Za-z0-9_-]+))\]\s*$`)

// LoadedSkill is one skill folder with a SKILL.md; Bytes is its front matter, the part that loads at chat start.
type LoadedSkill struct {
	Name  string
	Bytes int
}

// Loads is what an account home loads at the start of a chat: names and counts only.
type Loads struct {
	Skills  []LoadedSkill
	Plugins int
	MCP     []string // server names, sorted
}

// ReadLoads reads an account home through the allowlist. claudeJSONDir is the folder holding the Claude account's
// .claude.json (the default home keeps it beside the folder); claude false reads Codex's config.toml instead.
func ReadLoads(home, claudeJSONDir string, claude bool) Loads {
	var l Loads
	if f, err := AllowOpen(home, "skills"); err == nil {
		ents, _ := f.ReadDir(-1)
		f.Close()
		for _, e := range ents {
			if b, err := ReadAllowed(home, "skills/"+e.Name()+"/SKILL.md"); err == nil {
				l.Skills = append(l.Skills, LoadedSkill{e.Name(), len(frontMatter(b))}) // only the name and description load at the start of a chat
			}
		}
	}
	mcp := map[string]bool{}
	if claude {
		var ip struct{ Plugins map[string]json.RawMessage }
		if b, err := ReadAllowed(home, "plugins/installed_plugins.json"); err == nil && json.Unmarshal(b, &ip) == nil {
			l.Plugins = len(ip.Plugins)
		}
		for _, f := range [][2]string{{home, "settings.json"}, {claudeJSONDir, ".claude.json"}} {
			var m struct {
				MCPServers map[string]json.RawMessage `json:"mcpServers"`
			}
			if b, err := ReadAllowed(f[0], f[1]); err == nil && json.Unmarshal(b, &m) == nil {
				for n := range m.MCPServers {
					mcp[n] = true
				}
			}
		}
	} else if b, err := ReadAllowed(home, "config.toml"); err == nil {
		for _, m := range tomlMCPRe.FindAllStringSubmatch(string(b), -1) {
			mcp[m[1]+m[2]] = true
		}
	}
	for n := range mcp {
		l.MCP = append(l.MCP, n)
	}
	slices.Sort(l.MCP)
	return l
}

func frontMatter(b []byte) []byte {
	rest, ok := bytes.CutPrefix(b, []byte("---\n"))
	if !ok {
		return nil
	}
	fm, _, _ := bytes.Cut(rest, []byte("\n---"))
	return fm
}

// KitItem is one line of the Kit's "what's loaded" list: a skill or MCP server the home loads, or one the chats
// used without it being listed there (a plugin's). Unused is true only when use was measured and there was none
// in 30 days.
type KitItem struct {
	Kind   string // "skill" or "mcp"
	Name   string
	Bytes  int // skill front matter (~Bytes/4 tokens at chat start); 0 for MCP (its tool list is not read)
	Listed bool
	Use
	Unused bool
}

// mcpToolName is the server name as Claude puts it in a tool name (mcp__<server>__<tool>).
var mcpToolName = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// Items joins what l loads with k's real use.
func (k Kit) Items(l Loads) []KitItem {
	var out []KitItem
	add := func(kind, name string, bytes int, listed bool, use map[string]Use, key string) {
		u := use[key]
		out = append(out, KitItem{Kind: kind, Name: name, Bytes: bytes, Listed: listed, Use: u, Unused: k.Measured && u.Calls == 0})
	}
	seen := map[string]bool{}
	for _, s := range l.Skills {
		seen["skill:"+s.Name] = true
		add("skill", Printable(s.Name), s.Bytes, true, k.Skills, s.Name)
	}
	for _, m := range l.MCP {
		key := mcpToolName.ReplaceAllString(m, "_")
		seen["mcp:"+key] = true
		add("mcp", Printable(m), 0, true, k.MCP, key)
	}
	for _, name := range slices.Sorted(maps.Keys(k.Skills)) {
		if !seen["skill:"+name] {
			add("skill", name, 0, false, k.Skills, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(k.MCP)) {
		if !seen["mcp:"+name] {
			add("mcp", name, 0, false, k.MCP, name)
		}
	}
	return out
}

// Printable turns control characters into spaces, so a folder, config or CLI text never drives the terminal
// (setup's lines and the Kit view share it).
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
