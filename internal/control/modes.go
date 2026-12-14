package control

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

// ModeTextMax is the most characters (UTF-16 units, as the CLI counts) `hook modes` prints: Claude turns any hook
// output over 10,000 into a ~2,000-character preview (trial T3.b), so a longer text is never printed, never cut.
const ModeTextMax = 9000

// Mode is one sticky mode: a skill, or "context-saver=<level>" (K4.1). Scope is chat, from-message or project;
// a from-message mode joins the set at From.
type Mode struct {
	Skill string    `json:"skill"`
	Scope string    `json:"scope"`
	From  time.Time `json:"from,omitzero"`
}

// ModesFile is ~/.config/tec-h/modes.json: modes per chat id and per project root.
type ModesFile struct {
	Chats    map[string][]Mode `json:"chats,omitempty"`
	Projects map[string][]Mode `json:"projects,omitempty"`
}

// Event is the part of a CLI hook payload `hook modes` reads (Claude and Codex share the names).
type Event struct {
	Name      string `json:"hook_event_name"`
	Source    string `json:"source"`
	SessionID string `json:"session_id"`
}

// ParseEvent reads a hook payload.
func ParseEvent(b []byte) (Event, error) {
	var ev Event
	err := json.Unmarshal(b, &ev)
	return ev, err
}

const (
	contextSaver = "context-saver"
	modesHead    = "tec-h modes (sticky: this text stays the same until the modes change):"
	// modesCleared is sent once on the next prompt after every mode is removed, so the old text stops applying.
	modesCleared = "tec-h modes: none are active now; earlier tec-h mode text no longer applies."
	// neverCut is tech-modes K4.4, verbatim.
	neverCut = "Never cut, in any level: owner words verbatim; never-list tags and gates; checker, QA and tie-breaker full reads, model and effort; pasted evidence in verdicts; error output of a failing command; security and input validation; the bounded-runs rule."
)

// levels is tech-modes K4.3, in order: each level includes the ones above it. on is the "Turns on" cell verbatim.
var levels = []struct{ id, name, on string }{
	{"lite", "Lite", "Terse replies, reports ≤150 words; CORE.md offered as first read"},
	{"medium", "Medium", "Builders read CORE + own section + latest verdict only (core.sh, section 3a); plan history archived; CORE 8,000 B, static first (6.1); old tool output kept out of context, path only (6.2)"},
	{"harsh", "Harsh", "Manager restarts from CORE + HANDOFF at about half context; subagent reports ≤80 words; sticky modes trimmed to skills the chat used; long tool output cut to head and tail"},
	{"aggressive", "Aggressive", "Code read by symbol (serena or token-savior), builders get diff hunks not whole files, one-line reports"},
}

// Technique is one item of a level's "Turns on" cell, for Custom (the user picks) and Auto (the agent picks).
type Technique struct {
	ID, Name, Rule, Level string
	Unavailable           bool
}

// Techniques is plan-r2tm's technique table, in order; ids, names and rules are fixed (the mode text and saved
// Custom lists use them).
var Techniques = []Technique{
	{"terse", "Terse replies", "Terse replies; reports of 150 words or fewer", "Lite", false},
	{"core-first", "CORE first", "Offer CORE.md as the first read in every brief", "Lite", false},
	{"scoped-reads", "Scoped reads", "Builders read CORE.md, their own plan section and the latest verdict only; checkers, QA and the tie-breaker still read in full", "Medium", false},
	{"plan-history", "Plan history", "plan.md keeps only the latest change block; older ones go to plan-history.md", "Medium", false},
	{"core-budget", "Small CORE", "CORE.md stays within 8,000 bytes, static parts first", "Medium", false},
	{"output-by-path", "Output by path", "Old tool output stays out of context: keep its file path, re-read the file when a line is needed", "Medium", false},
	{"restart-half", "Restart at half", "The manager restarts from CORE.md and its HANDOFF file at about half context", "Harsh", false},
	{"short-reports", "Short reports", "Subagent reports of 80 words or fewer", "Harsh", false},
	{"trim-modes", "Trim modes", "Sticky modes trimmed to the skills the chat has used", "Harsh", false},
	{"head-tail", "Head and tail", "Long tool output cut to its head and tail; a failing command's error output is never cut", "Harsh", false},
	{"diff-hunks", "Diff hunks", "Builders get diff hunks, not whole files", "Aggressive", false},
	{"one-line-reports", "One-line reports", "Reports are one line", "Aggressive", false},
	{"symbol-reads", "Read by symbol", "Code read by symbol (serena or token-savior)", "Aggressive", true}, // until K4.8's symbol reader passes its trial
}

const customPrefix = contextSaver + "=custom:"

// CustomSkill is the mode string for a Custom set: known, available ids only, in table order, once each.
func CustomSkill(ids []string) string {
	var out []string
	for _, x := range Techniques {
		if !x.Unavailable && slices.Contains(ids, x.ID) {
			out = append(out, x.ID)
		}
	}
	return customPrefix + strings.Join(out, ",")
}

// CustomIDs parses a CustomSkill string (ok false for any other mode), dropping unknown, duplicate and unavailable ids.
func CustomIDs(skill string) (ids []string, ok bool) {
	list, ok := strings.CutPrefix(skill, customPrefix)
	if !ok {
		return nil, false
	}
	s, _ := strings.CutPrefix(CustomSkill(strings.Split(list, ",")), customPrefix)
	if s == "" {
		return []string{}, true
	}
	return strings.Split(s, ","), true
}

// LevelTechniques is the ids a level turns on (Custom's starting set); nil for off or an unknown level.
func LevelTechniques(level string) []string {
	if level == "aggressive" {
		level = "harsh" // shortcut: as ModeText, Aggressive sends Harsh until K4.8; drop this line then.
	}
	i := slices.IndexFunc(levels, func(l struct{ id, name, on string }) bool { return l.id == level })
	if i < 0 {
		return nil
	}
	var ids []string
	for _, x := range Techniques {
		if !x.Unavailable && slices.ContainsFunc(levels[:i+1], func(l struct{ id, name, on string }) bool { return l.name == x.Level }) {
			ids = append(ids, x.ID)
		}
	}
	return ids
}

// skillName keeps a skill name from carrying text of its own into the model's context.
var skillName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:._-]*$`)

// ModeText is the fixed text for a chat: the project's modes, then the chat's own, active at now. It names skills
// and skill sections and never inlines a skill file, so it is byte-identical while the set is unchanged (C2).
// "" when the chat has no modes.
func ModeText(f ModesFile, chat, root string, now time.Time) string {
	var skills, custom []string
	level, auto := -1, false
	add := func(ms []Mode) {
		for _, m := range ms {
			if !m.From.IsZero() && now.Before(m.From) {
				continue
			}
			if id, ok := strings.CutPrefix(m.Skill, contextSaver+"="); ok {
				if id == "aggressive" {
					id = "harsh" // shortcut: Aggressive is greyed out and sends Harsh until K4.8's symbol reader passes its trial; drop this line then.
				}
				// One saver per chat (level, Custom or Auto): the last one wins, so the chat's beats the project's.
				if ids, ok := CustomIDs(m.Skill); ok {
					level, auto, custom = -1, false, ids
				} else if id == "auto" {
					level, auto, custom = -1, true, nil
				}
				for i, l := range levels {
					if l.id == id {
						level, auto, custom = i, false, nil
					}
				}
				continue
			}
			if skillName.MatchString(m.Skill) && !slices.Contains(skills, m.Skill) {
				skills = append(skills, m.Skill)
			}
		}
	}
	if root != "" {
		add(f.Projects[root])
	}
	if chat != "" {
		add(f.Chats[chat])
	}
	if len(skills) == 0 && level < 0 && !auto && len(custom) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(modesHead)
	for _, s := range skills {
		fmt.Fprintf(&b, "\n- Use the `%s` skill.", s)
	}
	if level >= 0 {
		l := levels[level]
		fmt.Fprintf(&b, "\n- Context saver: %s. Follow the `## %s` section of the `%s` skill.\n  %s\n  Turns on (each level includes the ones above it):", l.name, l.id, contextSaver, neverCut)
		for _, x := range levels[:level+1] {
			fmt.Fprintf(&b, "\n  - %s: %s", x.name, x.on)
		}
	}
	if len(custom) > 0 {
		fmt.Fprintf(&b, "\n- Context saver: Custom. Follow the `## custom` section of the `%s` skill.\n  %s\n  Turns on (only these):", contextSaver, neverCut)
		for _, x := range Techniques {
			if slices.Contains(custom, x.ID) {
				fmt.Fprintf(&b, "\n  - %s: %s", x.Name, x.Rule)
			}
		}
	}
	if auto {
		fmt.Fprintf(&b, "\n- Context saver: Auto. Follow the `## auto` section of the `%s` skill.\n  %s\n  Pick per task from (only these):", contextSaver, neverCut)
		for _, x := range Techniques {
			if !x.Unavailable {
				fmt.Fprintf(&b, "\n  - %s: %s", x.Name, x.Rule)
			}
		}
		b.WriteString("\n  What the user says they need wins over any pick; when unsure, pick less. Start the first reply of each task with one line `Context saver picks: <names, or none>`, and repeat it when the picks change.")
	}
	return b.String()
}

// modesRecord is one line of ~/.local/state/tec-h/modes.log, the record behind the "modes not active" badge.
// Result: sent, modes too long, or resend (the owner picked "Send modes again").
type modesRecord struct {
	Time   time.Time `json:"time"`
	Chat   string    `json:"chat"`
	Event  string    `json:"event"`
	Source string    `json:"source,omitempty"`
	Hash   string    `json:"hash,omitempty"`
	Result string    `json:"result"`
}

func modesPath() string    { return filepath.Join(paths.Config(), "modes.json") }
func modesLogPath() string { return filepath.Join(paths.State(), "modes.log") }

// ReadModes reads modes.json; a missing file is no modes.
func ReadModes() (ModesFile, error) {
	var f ModesFile
	if paths.Config() == "" {
		return f, errors.New("no config folder")
	}
	b, err := os.ReadFile(modesPath())
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("modes.json: %w", err)
	}
	return f, nil
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

// lastMain is the chat's last main-thread record whose result is one of results, or any result when none are given
// (sub-agent records never stand for the chat itself).
// shortcut: reads the whole log on every prompt; rotate or index it if it grows past a few MB.
func lastMain(chat string, results ...string) (*modesRecord, error) {
	b, err := os.ReadFile(modesLogPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var last *modesRecord
	s := bufio.NewScanner(bytes.NewReader(b))
	for s.Scan() {
		var r modesRecord
		if json.Unmarshal(s.Bytes(), &r) == nil && r.Chat == chat && r.Event != "SubagentStart" &&
			(len(results) == 0 || slices.Contains(results, r.Result)) {
			last = &r
		}
	}
	return last, s.Err()
}

func appendRecord(r modesRecord) error {
	if paths.State() == "" {
		return errors.New("no state folder")
	}
	if err := os.MkdirAll(paths.State(), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(modesLogPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}

// Modes decides what `hook modes` prints for one event of chat (project root may be ""), logs it, and returns it
// ("" = print nothing). SessionStart (startup, resume, compact) and SubagentStart always inject; UserPromptSubmit
// injects only when the set changed or after SendModesAgain. A text over ModeTextMax prints nothing and logs
// "modes too long". With no chat (a T3-run chat's user-level hook) the chat is the payload's session_id and, with
// no root, the root is its T3 project (T4.e, as pre-tool); a failed lookup drops only the project's modes.
func Modes(chat, root string, ev Event, now time.Time) (string, error) {
	var lookupErr error
	if chat == "" {
		chat = ev.SessionID
		if root == "" {
			ctx, cancel := context.WithTimeout(context.Background(), preToolBudget)
			root, lookupErr = t3Root(ctx, chat)
			cancel()
		}
	}
	s, err := modes(chat, root, ev, now)
	return s, errors.Join(err, lookupErr)
}

func modes(chat, root string, ev Event, now time.Time) (string, error) {
	if chat == "" {
		return "", nil
	}
	switch ev.Name {
	case "SessionStart", "SubagentStart", "UserPromptSubmit":
	default:
		return "", nil
	}
	f, err := ReadModes()
	if err != nil {
		return "", err
	}
	text := ModeText(f, chat, root, now)
	if ev.Name == "UserPromptSubmit" {
		last, err := lastMain(chat)
		if err != nil {
			return "", err
		}
		if last != nil && last.Hash == hash(text) {
			return "", nil
		}
		if text == "" {
			// The clearing line goes only to a chat whose last sent text was a non-empty set.
			sent, err := lastMain(chat, "sent")
			if err != nil || sent == nil || sent.Hash == hash("") {
				return "", err
			}
			return modesCleared, appendRecord(modesRecord{now, chat, ev.Name, ev.Source, hash(text), "sent"})
		}
	} else if text == "" {
		return "", nil
	}
	r := modesRecord{now, chat, ev.Name, ev.Source, hash(text), "sent"}
	if len(utf16.Encode([]rune(text))) > ModeTextMax {
		r.Result, text = "modes too long", ""
	}
	return text, appendRecord(r)
}

// SendModesAgain marks the chat's set as changed, so the next prompt carries the mode text once ("Send modes again"
// in the mode picker). It starts no turn. Its record has no hash, so it never matches the current text's hash:
// that is what makes the next prompt inject.
func SendModesAgain(chat string, now time.Time) error {
	return appendRecord(modesRecord{Time: now, Chat: chat, Event: "SendModesAgain", Result: "resend"})
}

// ModesActive backs the "modes not active" badge. since is the chat's session start or last compact, whichever is
// later (the caller reads it from the transcript; Codex fires no SessionStart for a compact). It is true when the
// chat has no modes, or its last main-thread text record is a sent copy of the current text at or after since.
func ModesActive(chat, root string, since, now time.Time) bool {
	f, err := ReadModes()
	if err != nil {
		return false
	}
	text := ModeText(f, chat, root, now)
	if text == "" {
		return true
	}
	last, err := lastMain(chat, "sent", "modes too long")
	return err == nil && last != nil && last.Result == "sent" && last.Hash == hash(text) && !last.Time.Before(since)
}
