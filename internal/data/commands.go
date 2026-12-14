package data

// The / command menu's lists (plan R2.SL §SL.DA). List rules borrowed from T3 (pingdotgg/t3code, MIT):
// dedupe by lower-case name, Claude lists commands only, Codex lists /compact plus its skills as $name.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/accounts"
	runner "github.com/ServiceWare20/tec-h/internal/own"
)

// Command is one menu row. Insert is the text the box gets: "/name " or, for a Codex skill, "$name ".
type Command struct {
	Name, Description, Hint, Insert string
	Skill                           bool // a Codex skill (drawn as one)
}

// CommandList is one chat's menu. Off != "" means the list is off on purpose.
type CommandList struct {
	Commands []Command
	Off      string // OffLight, or OffNoSession (ACP chat before its first message)
	Err      string // the probe failed ("timeout", "not found", "failed", ErrOldServe); Commands then hold the fixed built-ins
	Source   string // "T3", "Claude", "Codex", "ACP": the footer's source
}

const (
	OffLight     = "light"
	OffNoSession = "nosession"
	ErrOldServe  = "oldserve" // Err: the running serve is older and has no commands op (ACP chats only)
)

// CommandLister is implemented by the local (T3), own and remote backends; the UI type-asserts it.
// chatID is "" for a new chat. A call can block up to the probe cap (10 s, own Claude and Codex probes run in
// the caller's process); call it from a tea.Cmd, never the UI loop.
type CommandLister interface {
	Commands(ctx context.Context, provider, projectPath, chatID string) (CommandList, error)
}

var (
	_ CommandLister = (*local)(nil)
	_ CommandLister = (*ownBackend)(nil)
	_ CommandLister = (*remote)(nil)
)

const errT3NoCommands = "T3 has not listed this provider's commands yet"

var compactCmd = Command{Name: "compact", Description: "Summarize the chat to free context"}

// The own probes; tests replace them.
var (
	claudeCommands = runner.ClaudeCommands
	codexSkills    = runner.CodexSkills
)

// ownProbeCap is the data layer's own deadline for a probe, equal to own's cap, so a hang always reads "timeout"
// whatever error text the probe returns. remoteCommandsTimeout stays above it on both ssh sides.
var ownProbeCap = 10 * time.Second

const remoteCommandsTimeout = 15 * time.Second

// escSeq is a CSI or OSC sequence: cleanText would leave its printable tail ("[31m") on screen.
var escSeq = regexp.MustCompile("\x1b(\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(\x07|\x1b\\\\)?)")

// clean is one line of text with escape sequences dropped, cut to n runes.
func clean(s string, n int) string {
	return cutRunes(strings.TrimSpace(cleanText(escSeq.ReplaceAllString(s, ""))), n)
}

// finishCommands cleans every row (one line, name cut to 64 runes, hint to 64, description to 200), drops blank
// names, sets Insert and drops repeats: the first of each lower-cased Insert wins (T3 #11161).
func finishCommands(cs []Command) []Command {
	out := make([]Command, 0, len(cs))
	seen := map[string]bool{}
	for _, c := range cs {
		c.Name = clean(c.Name, 64)
		c.Hint = clean(c.Hint, 64)
		c.Description = clean(c.Description, 200)
		c.Insert = "/" + c.Name + " "
		if c.Skill {
			c.Insert = "$" + c.Name + " "
		}
		if key := strings.ToLower(c.Insert); c.Name != "" && !seen[key] {
			seen[key] = true
			out = append(out, c)
		}
	}
	return out
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Commands reads T3's cached lists for the instance provider (caches/<provider>.json). The project and chat do
// not change T3's list.
func (l *local) Commands(_ context.Context, provider, _, _ string) (CommandList, error) {
	if !labelRe.MatchString(provider) {
		return CommandList{}, fmt.Errorf("unknown provider %q", trim(provider))
	}
	var c struct {
		Driver        string
		SlashCommands []struct {
			Name, Description string
			Input             struct{ Hint string }
		} `json:"slashCommands"`
		Skills []struct {
			Name, Description, ShortDescription string
			Enabled                             bool
		}
	}
	b, err := readLimited(filepath.Join(filepath.Dir(l.dir), "caches", provider+".json"))
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	var cs []Command
	for _, s := range c.SlashCommands {
		cs = append(cs, Command{Name: s.Name, Description: s.Description, Hint: s.Input.Hint})
	}
	if c.Driver == "codex" { // Claude's skills are already in its commands
		for _, s := range c.Skills {
			if s.Enabled {
				cs = append(cs, Command{Name: s.Name, Description: cmp.Or(s.ShortDescription, s.Description), Skill: true})
			}
		}
	}
	cl := CommandList{Source: "T3", Commands: finishCommands(cs)}
	if err != nil || len(cl.Commands) == 0 {
		cl.Err, cl.Commands = errT3NoCommands, finishCommands([]Command{compactCmd})
	}
	return cl, nil
}

// Commands lists an own chat's commands: Claude and Codex are probed in this process, an ACP agent's list comes
// from serve. The Light profile lists none (Q3).
func (o *ownBackend) Commands(ctx context.Context, provider, projectPath, chatID string) (CommandList, error) {
	p, err := accounts.ActiveProfile()
	if err != nil {
		return CommandList{}, err
	}
	if p.Name == accounts.Light {
		return CommandList{Off: OffLight}, nil
	}
	cli, acct := splitProvider(provider)
	if cli != "claude" && cli != "codex" {
		return o.acpCommands(ctx, chatID)
	}
	probe, cl, skill := claudeCommands, CommandList{Source: "Claude"}, false
	if cli == "codex" {
		probe, cl, skill = codexSkills, CommandList{Source: "Codex"}, true
	}
	cfg, err := runner.AccountConfig(cli, acct)
	var got []runner.Command
	if err == nil {
		pctx, cancel := context.WithTimeout(ctx, ownProbeCap)
		got, err = probe(pctx, cfg, projectPath)
		if err != nil && errors.Is(pctx.Err(), context.DeadlineExceeded) {
			err = context.DeadlineExceeded
		}
		cancel()
	}
	if err != nil {
		cl.Err, cl.Commands = probeClass(err), finishCommands([]Command{compactCmd})
		return cl, nil
	}
	var cs []Command
	if skill {
		cs = append(cs, compactCmd)
	}
	for _, c := range got {
		if c.Enabled {
			cs = append(cs, Command{Name: c.Name, Description: c.Description, Hint: c.Hint, Skill: skill})
		}
	}
	cl.Commands = finishCommands(cs)
	return cl, nil
}

// acpCommands asks serve for the list the agent sent in the chat's session; there is none before a session.
func (o *ownBackend) acpCommands(ctx context.Context, chatID string) (CommandList, error) {
	cl := CommandList{Source: "ACP"}
	if chatID == "" {
		cl.Off = OffNoSession
		return cl, nil
	}
	var r runner.CommandsReply
	err := o.do(ctx, runner.Query{Op: "commands", ChatID: chatID}, &r)
	switch {
	case err != nil && err.Error() == `unknown request "commands"`: // a serve started by an older tec-h
		cl.Err = ErrOldServe
	case err != nil:
		cl.Err = probeClass(err)
	case !r.OK:
		cl.Off = OffNoSession
	default:
		cs := make([]Command, 0, len(r.Commands))
		for _, c := range r.Commands {
			cs = append(cs, Command{Name: c.Name, Description: c.Description, Hint: c.Hint})
		}
		cl.Commands = finishCommands(cs)
	}
	return cl, nil
}

// probeClass is what the menu says about a failed probe: never a path or the CLI's output.
func probeClass(err error) string {
	switch {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return "not found"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return "failed"
}

// cleanList is a list that crossed the wire, cleaned again: rows, Err, Source, and an Off this tec-h knows.
func cleanList(cl CommandList) CommandList {
	cl.Commands = finishCommands(cl.Commands)
	cl.Err, cl.Source = clean(cl.Err, 200), clean(cl.Source, 64)
	if cl.Off != OffLight && cl.Off != OffNoSession {
		cl.Off = ""
	}
	return cl
}
