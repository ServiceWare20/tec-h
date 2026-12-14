package control

// K2 Kit reader (plan R2.K2, tech-modes K4.6/K4.7): the status-bar token meter, real skill and MCP use, and the
// Context saver block, all from Claude transcript records the way the context-saver task's tokens.sh reads them
// (testdata/usage/tokens.sh): an assistant record's message.usage, one count per message id (else uuid), last
// record wins. It is the only reader; the UI calls it. It keeps only numbers, skill names, MCP server names and
// board ids: no tool input, prompt or file content ever leaves this file.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// notMeasured counts every "not measured" answer and skipped transcript, for health.extras.
var notMeasured atomic.Int64

// NotMeasured is the number of "not measured" answers and skipped transcripts since start (health signal).
func NotMeasured() int64 { return notMeasured.Load() }

// Meter is the status-bar meter for one chat (K4.6). When Measured is false the view says "not measured" (Why says
// why) and never shows the zero numbers.
type Meter struct {
	Measured        bool
	Why             string `json:",omitempty"`
	TurnIn, TurnOut int64  // the last turn: from the last user prompt on
	In, Out         int64  // the whole transcript: tokens.sh's input sum and output sum
	Calls           int    // distinct message ids with usage, tokens.sh's calls
}

type tokenUsage struct {
	Input         *int64 `json:"input_tokens"`
	CacheCreation *int64 `json:"cache_creation_input_tokens"`
	CacheRead     *int64 `json:"cache_read_input_tokens"`
	Output        *int64 `json:"output_tokens"`
}

func n(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// in is tokens.sh's input: input + cache_creation + cache_read.
func (u tokenUsage) in() int64 { return n(u.Input) + n(u.CacheCreation) + n(u.CacheRead) }

// record is the part of a transcript line the reader decodes.
type record struct {
	Type          string          `json:"type"`
	UUID          *string         `json:"uuid"`
	Timestamp     time.Time       `json:"timestamp"`
	IsMeta        bool            `json:"isMeta"`
	ToolUseResult json.RawMessage `json:"toolUseResult"`
	Message       *struct {
		ID      *string         `json:"id"`
		Usage   *tokenUsage     `json:"usage"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Attachment *struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
	} `json:"attachment"`
}

type block struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Text  string          `json:"text"`
	Input json.RawMessage `json:"input"`
}

func (r *record) blocks() []block {
	var bs []block
	if r.Message != nil && len(r.Message.Content) > 0 && r.Message.Content[0] == '[' {
		json.Unmarshal(r.Message.Content, &bs) // a content array of another shape has no blocks the reader uses
	}
	return bs
}

// prompt reports whether r starts a turn: a user record the person typed, not a tool result or a meta line.
func (r *record) prompt() bool {
	if r.Type != "user" || r.IsMeta || len(r.ToolUseResult) > 0 || r.Message == nil {
		return false
	}
	if c := r.Message.Content; len(c) > 0 && c[0] == '"' {
		var s string
		json.Unmarshal(c, &s)
		return !interrupted(s)
	}
	return slices.ContainsFunc(r.blocks(), func(b block) bool { return b.Type == "text" && !interrupted(b.Text) })
}

// interrupted is the line Claude writes as a user record when the person stops a turn ("[Request interrupted by
// user]", "… for tool use]"): it ends a turn, it does not start one, so the meter keeps that turn's numbers.
func interrupted(s string) bool { return strings.HasPrefix(s, "[Request interrupted by user") }

// msgKey is tokens.sh's group key, `.message.id // .uuid`: a null or missing id falls back to the uuid.
func (r *record) msgKey() string {
	if r.Message.ID != nil {
		return "id:" + *r.Message.ID
	}
	if r.UUID != nil {
		return "uuid:" + *r.UUID
	}
	return "null"
}

// openRegular opens p for reading only if it is a regular file: a link is not followed and O_NONBLOCK keeps a FIFO
// from hanging the reader (the AllowOpen pattern).
func openRegular(p string) (*os.File, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("%s: not a plain file", p)
	}
	return f, nil
}

// eachRecord calls fn for every complete line of a transcript. A last line with no newline is still being written
// and is not read. Any other line that does not parse is an error, as it is for tokens.sh.
func eachRecord(path string, fn func(r *record)) error {
	f, err := openRegular(path)
	if err != nil {
		return err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 1<<16)
	for {
		line, err := br.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var r record
		if err := json.Unmarshal(line, &r); err != nil {
			return errors.New("a transcript line does not parse")
		}
		fn(&r)
	}
}

// usageCalls is one message id's last usage record and the line it sits on.
type usageCalls struct {
	order []string
	last  map[string]tokenUsage
	at    map[string]int
	time  map[string]time.Time
}

func (u *usageCalls) add(r *record, line int) {
	if r.Type != "assistant" || r.Message == nil || r.Message.Usage == nil {
		return
	}
	k := r.msgKey()
	if _, ok := u.last[k]; !ok {
		u.order = append(u.order, k)
	}
	u.last[k], u.at[k], u.time[k] = *r.Message.Usage, line, r.Timestamp
}

func newUsageCalls() *usageCalls {
	return &usageCalls{last: map[string]tokenUsage{}, at: map[string]int{}, time: map[string]time.Time{}}
}

// ReadMeter reads one Claude transcript for the status-bar meter. A missing or unreadable file, a line that does
// not parse, or no usage record at all (a Codex rollout, a chat with no reply yet) is "not measured".
// shortcut: reads the whole transcript on every call; keep an offset per chat if a long chat makes it slow.
func ReadMeter(path string) Meter {
	u, line, lastPrompt := newUsageCalls(), 0, -1
	err := eachRecord(path, func(r *record) {
		line++
		if r.prompt() {
			lastPrompt = line
		}
		u.add(r, line)
	})
	switch {
	case err != nil:
		notMeasured.Add(1)
		if errors.Is(err, os.ErrNotExist) {
			return Meter{Why: "no transcript"}
		}
		return Meter{Why: "transcript not readable"}
	case len(u.order) == 0:
		notMeasured.Add(1)
		return Meter{Why: "no usage records"}
	}
	m := Meter{Measured: true, Calls: len(u.order)}
	for _, k := range u.order {
		x := u.last[k]
		m.In, m.Out = m.In+x.in(), m.Out+n(x.Output)
		if u.at[k] > lastPrompt {
			m.TurnIn, m.TurnOut = m.TurnIn+x.in(), m.TurnOut+n(x.Output)
		}
	}
	return m
}

// Use is real use of one skill or MCP server: tool calls in the last 30 days and the latest one.
type Use struct {
	Calls int
	Last  time.Time
}

// SaverRow is one level and role of the Context saver block (K4.7), over the last 7 days: runs (transcripts) and
// their median input tokens (tokens.sh's median rule), and check rounds (verdict files written) with their
// must-fix findings. A round counts at the level and role of the builder whose work it checked; "unknown" when no
// builder was found. Level "off" is runs with no Context saver mode text.
type SaverRow struct {
	Level, Role     string
	Runs            int
	MedianTokens    int64
	Rounds, MustFix int
}

// Kit is the Kit view's measured part for one account home.
type Kit struct {
	Measured bool
	Why      string `json:",omitempty"`
	Skipped  int    // transcripts that could not be read
	SkipWhy  string `json:",omitempty"` // the first read error's cause, e.g. "permission denied"
	Skills   map[string]Use
	MCP      map[string]Use
	Saver    []SaverRow
	Flagged  []string // levels whose tokens per run fell while must-fix findings per round rose (7 days against the 7 before)
}

const (
	useWindow   = 30 * 24 * time.Hour
	saverWindow = 7 * 24 * time.Hour
	unknown     = "unknown"
)

var (
	// levelRe finds the level in K.1's mode text ("Context saver: Medium. Follow the …").
	levelRe = regexp.MustCompile(`Context saver: (Lite|Medium|Harsh|Aggressive|Custom|Auto)\. Follow the`)
	// verdictPathRe is a task folder's verdict file and channelPathRe its channel (work-pipeline §3); group 1 is
	// the task folder. mustFixRe is one must-fix finding line (§5).
	verdictPathRe = regexp.MustCompile(`^(.+)/verdicts/[^/]+\.md$`)
	channelPathRe = regexp.MustCompile(`^(.+)/channels/[^/]+\.md$`)
	verdictRe     = regexp.MustCompile(`(?m)^Verdict:`)
	mustFixRe     = regexp.MustCompile(`(?mi)^\s*\d+\.\s*\[must fix\]`)
	// handoffRe is a HANDOFF channel line and its board id; stageRe and roundRe are a verdict name's stage and round.
	handoffRe = regexp.MustCompile(`^HANDOFF ([A-Za-z0-9][A-Za-z0-9._-]*)`)
	stageRe   = regexp.MustCompile(`^(code-check|design-check|plan-check|qa)-`)
	roundRe   = regexp.MustCompile(`-r\d+$`)
	tokenSep  = regexp.MustCompile(`[.-]+`)
)

// cleanName keeps a skill or server name only when it is a plain name (the same rule as mode skills), so no text
// from a tool call rides along.
func cleanName(s string) (string, bool) {
	return s, len(s) <= 100 && skillName.MatchString(s)
}

// run is one transcript: its role, level, input tokens and the time of its last usage record.
type run struct {
	role, level string
	tokens      int64
	end         time.Time
}

// handoff is a HANDOFF line a run added to a task folder's channel.
type handoff struct {
	run   *run
	task  string
	board []string
	at    time.Time
}

// round is a verdict file; level and role are its builder's, set after the walk.
type round struct {
	task        string
	scope       []string
	at          time.Time
	mustFix     int
	level, role string
}

// verdictScope is a verdict file name's scope as lower-case tokens: code-check-R2-K2-r1.md → [r2 k2].
func verdictScope(name string) []string {
	s := roundRe.ReplaceAllString(strings.TrimSuffix(filepath.Base(name), ".md"), "")
	return boardTokens(stageRe.ReplaceAllString(s, ""))
}

func boardTokens(s string) []string { return tokenSep.Split(strings.ToLower(s), -1) }

// scopeMatches reports whether a board id is the scope's or one of its fix rows: the scope's tokens, joined, equal
// the board's first tokens joined (R2-K4S matches R2.K4.S; R2-K2 matches R2.K2.F1, not R2.K20).
func scopeMatches(scope, board []string) bool {
	want, got := strings.Join(scope, ""), ""
	for _, t := range board {
		if got += t; got == want {
			return true
		}
	}
	return false
}

// transcripts lists <home>/projects/*/*.jsonl and their sub-agents' subagents/agent-*.jsonl with ReadDir, so the
// home path is never a glob pattern. Only regular files are listed.
func transcripts(home string) ([]string, error) {
	proj := filepath.Join(home, "projects")
	dirs, err := os.ReadDir(proj)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := filepath.Join(proj, d.Name())
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			switch {
			case e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".jsonl"):
				out = append(out, filepath.Join(dir, e.Name()))
			case e.IsDir():
				subs, _ := os.ReadDir(filepath.Join(dir, e.Name(), "subagents"))
				for _, s := range subs {
					if s.Type().IsRegular() && strings.HasPrefix(s.Name(), "agent-") && strings.HasSuffix(s.Name(), ".jsonl") {
						out = append(out, filepath.Join(dir, e.Name(), "subagents", s.Name()))
					}
				}
			}
		}
	}
	return out, nil
}

// errCause drops a path error's operation and path (no home path in the UI), keeping "permission denied".
func errCause(err error) string {
	if pe := (*os.PathError)(nil); errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// ReadKit walks the Claude transcripts of one account home (<home>/projects/*/*.jsonl and their sub-agents) changed
// in the last 30 days. A transcript that cannot be read is skipped and counted; no transcript at all is "not
// measured".
// shortcut: walks every recent transcript on each call; the UI calls it when the Kit view opens, not per tick.
func ReadKit(home string, now time.Time) Kit {
	k := Kit{Skills: map[string]Use{}, MCP: map[string]Use{}}
	files, listErr := transcripts(home)
	var runs []*run
	var handoffs []handoff
	rounds := map[string]round{} // by verdict path: the last write wins
	seen := map[string]bool{}    // tool-use ids, so a streamed copy is one call
	read := 0
	for _, p := range files {
		if fi, err := os.Lstat(p); err != nil || now.Sub(fi.ModTime()) > useWindow {
			continue
		}
		r := &run{role: roleOf(p), level: "off"}
		u := newUsageCalls()
		var hs []handoff
		var writes []round
		var paths []string
		line := 0
		err := eachRecord(p, func(rc *record) {
			line++
			u.add(rc, line)
			// The level comes only from hook context (K.1's injected mode text); one level per chat, the last wins.
			if a := rc.Attachment; rc.Type == "attachment" && a != nil && a.Type == "hook_additional_context" {
				if m := levelRe.FindSubmatch(a.Content); m != nil {
					r.level = strings.ToLower(string(m[1]))
				}
			}
			if rc.Type != "assistant" || now.Sub(rc.Timestamp) > useWindow {
				return
			}
			for _, b := range rc.blocks() {
				if b.Type != "tool_use" || (b.ID != "" && seen[b.ID]) {
					continue
				}
				seen[b.ID] = true
				switch {
				case b.Name == "Skill":
					var in struct{ Skill string }
					if json.Unmarshal(b.Input, &in) == nil {
						if s, ok := cleanName(in.Skill); ok {
							k.Skills[s] = used(k.Skills[s], rc.Timestamp)
						}
					}
				case strings.HasPrefix(b.Name, "mcp__"):
					srv, _, _ := strings.Cut(strings.TrimPrefix(b.Name, "mcp__"), "__")
					if s, ok := cleanName(srv); ok {
						k.MCP[s] = used(k.MCP[s], rc.Timestamp)
					}
				case b.Name == "Write":
					var in struct {
						Path    string `json:"file_path"`
						Content string `json:"content"`
					}
					if json.Unmarshal(b.Input, &in) != nil || !verdictRe.MatchString(in.Content) {
						continue
					}
					if m := verdictPathRe.FindStringSubmatch(in.Path); m != nil {
						writes = append(writes, round{task: m[1], scope: verdictScope(in.Path), at: rc.Timestamp, mustFix: len(mustFixRe.FindAllString(in.Content, -1))})
						paths = append(paths, in.Path)
					}
				case b.Name == "Edit":
					var in struct {
						Path string `json:"file_path"`
						Old  string `json:"old_string"`
						New  string `json:"new_string"`
					}
					if json.Unmarshal(b.Input, &in) != nil {
						continue
					}
					m := channelPathRe.FindStringSubmatch(in.Path)
					if m == nil {
						continue
					}
					old := strings.Split(in.Old, "\n")
					for _, l := range strings.Split(in.New, "\n") {
						if h := handoffRe.FindStringSubmatch(l); h != nil && !slices.Contains(old, l) {
							hs = append(hs, handoff{run: r, task: m[1], board: boardTokens(h[1]), at: rc.Timestamp})
						}
					}
				}
			}
		})
		if err != nil {
			if k.Skipped == 0 {
				k.SkipWhy = errCause(err)
			}
			k.Skipped++
			notMeasured.Add(1)
			continue
		}
		read++
		for _, key := range u.order {
			r.tokens += u.last[key].in()
			r.end = maxTime(r.end, u.time[key])
		}
		if len(u.order) > 0 {
			runs = append(runs, r)
		}
		handoffs = append(handoffs, hs...)
		for i, w := range writes {
			if old, ok := rounds[paths[i]]; !ok || !w.at.Before(old.at) {
				rounds[paths[i]] = w
			}
		}
	}
	if read == 0 {
		notMeasured.Add(1)
		why := "no transcripts in the last 30 days"
		if (listErr != nil && !errors.Is(listErr, os.ErrNotExist)) || k.Skipped > 0 {
			why = "transcripts not readable"
		}
		if k.SkipWhy == "" && listErr != nil && !errors.Is(listErr, os.ErrNotExist) {
			k.SkipWhy = errCause(listErr)
		}
		return Kit{Why: why, Skipped: k.Skipped, SkipWhy: k.SkipWhy}
	}
	k.Measured = true
	k.Saver, k.Flagged = saver(runs, builderRounds(rounds, handoffs), now)
	return k
}

// builderRounds sets each round's level and role to its builder's (DECISION manager on code-check-R2-K2-r1 #5):
// the latest run that posted a HANDOFF for a matching board id in the same task folder at or before the verdict.
// With none, both are "unknown".
func builderRounds(rounds map[string]round, handoffs []handoff) []round {
	var out []round
	for _, rd := range rounds {
		var best *handoff
		for i, h := range handoffs {
			if h.task == rd.task && !h.at.After(rd.at) && scopeMatches(rd.scope, h.board) && (best == nil || h.at.After(best.at)) {
				best = &handoffs[i]
			}
		}
		rd.level, rd.role = unknown, unknown
		if best != nil {
			rd.level, rd.role = best.run.level, best.run.role
		}
		out = append(out, rd)
	}
	return out
}

func used(u Use, at time.Time) Use { return Use{Calls: u.Calls + 1, Last: maxTime(u.Last, at)} }

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// roleOf is tokens.sh's role: a sub-agent's meta agentType, else "main". The meta file is read through
// openRegular and at most 64 KiB.
func roleOf(p string) string {
	f, err := openRegular(strings.TrimSuffix(p, ".jsonl") + ".meta.json")
	if errors.Is(err, os.ErrNotExist) {
		return "main"
	}
	if err != nil {
		return unknown
	}
	defer f.Close()
	var m struct{ AgentType string }
	if json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&m) != nil {
		return unknown
	}
	if s, ok := cleanName(m.AgentType); ok {
		return s
	}
	return unknown
}

// median is tokens.sh's median: the mean of the two middle values, rounded down.
func median(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	slices.Sort(v)
	return (v[(len(v)-1)/2] + v[len(v)/2]) / 2
}

// saver builds the Context saver rows for the last 7 days and flags each level whose median tokens per run fell
// and must-fix findings per round rose against the 7 days before (both windows need runs and rounds). Rounds with
// an unknown builder are shown but never flag.
func saver(runs []*run, rounds []round, now time.Time) ([]SaverRow, []string) {
	type win struct {
		tokens          []int64
		rounds, mustFix int
	}
	window := func(at time.Time) int { // 0: last 7 days, 1: the 7 before, -1: older
		switch age := now.Sub(at); {
		case age <= saverWindow:
			return 0
		case age <= 2*saverWindow:
			return 1
		}
		return -1
	}
	rows := map[[2]string]*win{}
	levels := map[string]*[2]win{}
	get := func(level, role string) (*win, *[2]win) {
		if rows[[2]string{level, role}] == nil {
			rows[[2]string{level, role}] = &win{}
		}
		if levels[level] == nil {
			levels[level] = &[2]win{}
		}
		return rows[[2]string{level, role}], levels[level]
	}
	for _, r := range runs {
		if w := window(r.end); w >= 0 {
			row, lv := get(r.level, r.role)
			if w == 0 {
				row.tokens = append(row.tokens, r.tokens)
			}
			lv[w].tokens = append(lv[w].tokens, r.tokens)
		}
	}
	for _, rd := range rounds {
		if w := window(rd.at); w >= 0 {
			row, lv := get(rd.level, rd.role)
			if w == 0 {
				row.rounds, row.mustFix = row.rounds+1, row.mustFix+rd.mustFix
			}
			lv[w].rounds, lv[w].mustFix = lv[w].rounds+1, lv[w].mustFix+rd.mustFix
		}
	}
	var out []SaverRow
	for key, w := range rows {
		if len(w.tokens) > 0 || w.rounds > 0 {
			out = append(out, SaverRow{Level: key[0], Role: key[1], Runs: len(w.tokens), MedianTokens: median(w.tokens), Rounds: w.rounds, MustFix: w.mustFix})
		}
	}
	slices.SortFunc(out, func(a, b SaverRow) int { return strings.Compare(a.Level+"\x00"+a.Role, b.Level+"\x00"+b.Role) })
	var flagged []string
	for level, w := range levels {
		cur, prev := w[0], w[1]
		if level == unknown || len(cur.tokens) == 0 || len(prev.tokens) == 0 || cur.rounds == 0 || prev.rounds == 0 {
			continue
		}
		// must-fix per round rose: cur.mustFix/cur.rounds > prev.mustFix/prev.rounds, without division
		if median(cur.tokens) < median(prev.tokens) && cur.mustFix*prev.rounds > prev.mustFix*cur.rounds {
			flagged = append(flagged, level)
		}
	}
	slices.Sort(flagged)
	return out, flagged
}
