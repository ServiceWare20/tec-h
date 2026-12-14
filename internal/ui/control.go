package ui

// R2 "Control it" in the client (plan-r20-r2 §R2.U, design R2.D): Fallback, Guard rules, modes and Kit.
// Every R2 decision lives in internal/control; this file reads its files and serve's health.extras and draws them.
// Only this machine's chats get R2 lines: the files and serve it reads are this machine's.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/control"
	"github.com/ServiceWare20/tec-h/internal/data"
	"github.com/ServiceWare20/tec-h/internal/own"
	"github.com/ServiceWare20/tec-h/internal/paths"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// ctlLimit is G.1.2's stated limit; every Guard line ends with it (R2.D).
const ctlLimit = "Guard rules protect edits and common shell writes, not every write a program makes."

// consentLines is the consent text (R2.D f-consent, plan §R2.D copy additions) in order, never shortened.
// copyVersion hashes it, links and the cross-provider line included, so any edit asks again (Q2, Q5).
var consentLines = []string{
	"When a chat hits its usage limit, tec-h moves it to the next step in your list on its own. It moves only when the provider says the limit is reached: never before, never to spread load, never back and forth inside one limit. It does not move back when that limit resets.",
	"Every move is shown to you in the chat, in the status bar and in Kit › History, with the step that fired. That notice is not sent to the model. The next model gets the chat so far, or a handoff text that starts \"Continued from <account/model> after a usage limit.\"; a T3 chat moved in place gets the message \"Continue where you left off.\"",
	"For a step on another provider, earlier turns of the chat are sent to the next provider: the first message and recent turns in tec-h's own chats, every earlier turn in a T3 chat moved in place.",
	"For T3 chats: Fallback runs once tec-h has started since you logged in.",
	"tec-h never reads your sign-in tokens. Each account signs in through its own program.",
	"Anthropic: \"Advertised usage limits for Pro, Max, and Ultra plans assume ordinary, individual usage of Claude Code and the Agent SDK.\"",
	"Anthropic Consumer Terms: no access \"through automated or non-human means, whether through a bot, script, or otherwise\", and no \"bypassing any of our systems or protective measures\".",
	"OpenAI: you may not \"circumvent any rate limits or restrictions or bypass any protective measures or safety mitigations we put on our Services.\"",
	"Moving to another account of the same provider when its limit hits is the case these lines may cover. tec-h can't tell you it is allowed. Read the pages and decide:",
	"https://code.claude.com/docs/en/legal-and-compliance",
	"https://www.anthropic.com/legal/consumer-terms",
	"https://openai.com/policies/row-terms-of-use/",
	"You can turn Fallback off here at any time.",
}

// copyVersion is the version of the consent text this binary shows: the first 12 hex of its SHA-256.
var copyVersion = func() string {
	h := sha256.Sum256([]byte(strings.Join(consentLines, "\n")))
	return hex.EncodeToString(h[:6])
}()

// preToolMark is the part of control.HookCommand's pre-tool command that follows the quoted binary path
// (" hook 'pre-tool'"), so the check follows HookCommand's quoting rather than a second copy of it.
var preToolMark = func() string {
	c := control.HookCommand("", "pre-tool", control.FailClosedIfRules)
	c = strings.TrimPrefix(c, "''")
	if i := strings.Index(c, ";"); i >= 0 {
		c = c[:i]
	}
	return c
}()

func init() {
	// serve runs this binary too: its Fallback passes compare consent with the text this client shows.
	own.FallbackCopyVersion = copyVersion
	data.T3FallbackCopyVersion = copyVersion
	// data.T3FallbackOutside keeps its own per-call check (R2.T.F3): it gives the reason, and unlike
	// own.FallbackOutside it does not wait for W's 30 s pass.
}

// ctlState is the client's R2 state, behind a pointer like vw: Model is copied on every call.
type ctlState struct {
	busy   bool
	snap   ctlSnap
	box    *ctlBox
	kit    kitState
	hist   []histRow // alarms and confirms seen in this run, for Kit › History
	seen   map[string]bool
	binAck string     // the binary change the owner said was theirs
	check  fbCheckMsg // the last fallback check's step states
}

// ctlSnap is one read of the R2 files and serve's health.
type ctlSnap struct {
	have      bool
	health    own.ControlHealth
	t3hooks   map[string]string // T3 thread → the settings file that turns hooks off (health.extras t3hooks)
	t3stuck   []string
	cfg       control.FallbackConfig
	cfgErr    string
	cfgAt     time.Time // fallback.json's last change (the "changed outside at" time)
	log       []control.FallbackEntry
	hookInUse bool            // Claude's user settings carry the tec-h hook (R2.P), for T3 chats
	accts     []string        // account ids a Fallback step can name (knownAccounts), read here, not in View
	known     map[string]bool // the same, as a set

	// the open chat
	chat    string
	key     string // modes.json / guard-rules.log chat id: own chat id, or a T3 chat's native session id
	meter   control.Meter
	decs    []guardDec
	cwd     bool   // its latest Guard decision took rules from the agent's folder
	root    string // the project root of the open chat
	oldRoot string // rules root at the chat's first start, and now (rules root notice)
	newRoot string
	rules   rulesState
	modes   control.ModesFile
	modesOK string // modes.json read error, "" when fine
}

// guardDec is one guard-rules.log deny for the open chat.
type guardDec struct {
	At                 time.Time
	Tool, Rule, Reason string
}

// ctlMsg carries a poll's result.
type ctlMsg struct{ s ctlSnap }

// healthExtras reads serve's health.extras; Options.ControlHealth replaces it in tests.
func (m Model) healthExtras(ctx context.Context) (map[string]any, error) {
	if m.o.ControlHealth != nil {
		return m.o.ControlHealth(ctx)
	}
	h, err := own.NewClient().Health(ctx)
	return h.Extras, err
}

// ctlLocal reports whether the open chat runs on this machine; R2 lines are drawn only for those.
func (m Model) ctlLocal() bool {
	return m.chat != nil && m.chat.be != nil && !m.chat.be.Machine().Remote && !m.chat.newChat && m.chat.id != ""
}

// startCtlPoll reads the R2 files and serve's health in the background, at most one at a time (Guard tick, 3 s).
func (m *Model) startCtlPoll() tea.Cmd {
	if m.ctl.busy {
		return nil
	}
	m.ctl.busy = true
	var c chat
	if m.ctlLocal() {
		c = *m.chat
	}
	home := m.o.Home
	health := m.healthExtras
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return ctlMsg{readCtl(ctx, health, c, home)}
	}
}

func readCtl(ctx context.Context, health func(context.Context) (map[string]any, error), c chat, home string) ctlSnap {
	s := ctlSnap{have: true, t3hooks: map[string]string{}}
	if ex, err := health(ctx); err == nil {
		remarshal(ex["control"], &s.health)
		var hooks []string
		remarshal(ex["t3hooks"], &hooks)
		for _, h := range hooks { // "off <thread> <file>"
			if f := strings.SplitN(h, " ", 3); len(f) == 3 && f[0] == "off" {
				s.t3hooks[f[1]] = f[2]
			}
		}
		remarshal(ex["t3_stuck"], &s.t3stuck)
	}
	if p, err := control.FallbackPath(); err != nil {
		s.cfgErr = err.Error()
	} else if s.cfg, err = control.LoadFallback(p); err != nil {
		s.cfgErr = err.Error()
	} else if fi, err := os.Stat(p); err == nil {
		s.cfgAt = fi.ModTime()
	}
	if p, err := control.FallbackLogPath(); err == nil {
		s.log, _ = control.ReadFallbackLog(p, "")
	}
	b, _ := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	s.hookInUse = strings.Contains(string(b), preToolMark)
	s.accts, s.known = knownAccounts()
	if c.id == "" {
		return s
	}
	s.chat, s.root = c.id, c.project
	s.key = c.id
	if !data.IsOwn(c.be) {
		s.key = t3Native(ctx, home, c.id)
	}
	s.meter = readMeter(ctx, c, home, s.key)
	s.decs, s.cwd, s.oldRoot, s.newRoot = guardDecisions(s.key)
	if data.IsOwn(c.be) {
		s.oldRoot, s.newRoot = ownFirstRoot(c.id), c.project
	}
	if s.root != "" {
		s.rules = readRules(s.root)
	}
	var err error
	if s.modes, err = control.ReadModes(); err != nil {
		s.modesOK = err.Error()
	}
	return s
}

func remarshal(v, out any) {
	if v == nil {
		return
	}
	if b, err := json.Marshal(v); err == nil {
		json.Unmarshal(b, out)
	}
}

// t3Native is a T3 chat's native session id (T4.e: provider_threads.payload_json.nativeThreadRef.nativeId), the
// id Guard pre-tool, `hook modes` and `hook alerts` key T3 chats on (DECISION manager → R2.U, R2.W). "" when unknown.
func t3Native(ctx context.Context, home, thread string) string {
	db := filepath.Join(home, ".t3", "userdata", "statev2.sqlite")
	if _, err := os.Stat(db); err != nil || thread == "" {
		return ""
	}
	conn, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: db, RawQuery: "mode=ro&_pragma=busy_timeout(1000)"}).String())
	if err != nil {
		return ""
	}
	defer conn.Close()
	var id sql.NullString
	// the latest provider thread: a provider.switch adds one (T4.a)
	conn.QueryRowContext(ctx, `select json_extract(payload_json, '$.nativeThreadRef.nativeId')
		from orchestration_v2_projection_provider_threads where thread_id = ? order by rowid desc limit 1`, thread).Scan(&id)
	return id.String
}

// readMeter is K2's meter for the open chat's transcript (K4.6): Claude chats only; Codex has no usage source yet,
// so it reads "not measured", never 0.
func readMeter(ctx context.Context, c chat, home, native string) control.Meter {
	prov := c.state.Thread.Provider
	if data.IsOwn(c.be) && native != "" {
		var r own.ShowReply
		cl := own.NewClient()
		cl.Cmd = nil // a meter read never starts serve
		if cl.Call(ctx, own.Query{Op: "show", ChatID: c.id}, &r) == nil {
			native = r.Chat.NativeID
		}
	}
	claudeHome := filepath.Join(home, ".claude")
	if p, acct, ok := strings.Cut(prov, ":"); ok && p == "claude" {
		if cfg, err := own.AccountConfig("claude", acct); err == nil && cfg.Home != "" {
			claudeHome = cfg.Home
		}
	}
	if control.Provider(prov) != "claude" && prov != "claudeAgent" || native == "" || strings.ContainsAny(native, `/\*?[`) {
		return control.Meter{Why: "no usage source"}
	}
	ms, _ := filepath.Glob(filepath.Join(claudeHome, "projects", "*", native+".jsonl"))
	if len(ms) != 1 {
		return control.Meter{Why: "no transcript"}
	}
	return control.ReadMeter(ms[0])
}

// guardDecisions reads guard-rules.log for chat: its denies, and whether its latest decision was cwd-based.
// shortcut: reads the whole log each poll, like control.ScanGuardLog; keep an offset if it grows past a few MB.
// first and last are the first and latest T3 rules roots the log shows for chat (the rules root notice).
func guardDecisions(chat string) (out []guardDec, cwd bool, first, last string) {
	p, err := control.GuardLogPath()
	if err != nil || chat == "" {
		return
	}
	f, err := os.Open(p)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var d struct {
			Ts                                 time.Time
			Chat, Tool, Rule, Decision, Reason string // reason: DECISION manager → R2.U, R2.G Q1, read when present
			Root                               string
		}
		if json.Unmarshal(sc.Bytes(), &d) != nil || d.Chat != chat {
			continue
		}
		cwd = d.Root == "cwd"
		if r, ok := strings.CutPrefix(d.Root, "t3:"); ok {
			if first == "" {
				first = r
			}
			last = r
		}
		if d.Decision == "deny" {
			out = append(out, guardDec{d.Ts, d.Tool, d.Rule, d.Reason})
		}
	}
	return
}

// ownFirstRoot is the rules root watch.json recorded at an own chat's first start (read-only).
func ownFirstRoot(chat string) string {
	b, err := os.ReadFile(filepath.Join(paths.State(), "watch.json"))
	if err != nil {
		return ""
	}
	var w control.Watch
	json.Unmarshal(b, &w)
	return w.Roots[chat]
}

func (m *Model) onCtl(r ctlMsg) tea.Cmd {
	m.ctl.busy = false
	if r.s.chat != "" && (!m.ctlLocal() || m.chat.id != r.s.chat) { // the chat changed since: keep the shared parts only
		r.s.chat, r.s.key, r.s.meter, r.s.decs, r.s.cwd, r.s.root, r.s.rules = "", "", control.Meter{}, nil, false, "", rulesState{}
		r.s.oldRoot, r.s.newRoot = "", ""
	}
	before := m.ctlSig()
	m.ctl.snap = r.s
	if m.chat != nil && m.ctlSig() != before { // the transcript is cached by rev: redraw only when its R2 lines change
		m.chat.rev++
	}
	m.onBinary()
	for _, a := range m.ctlAlarms() { // every alarm also writes a Kit › History entry (R2.D Status alarm)
		if !m.ctl.seen[a.long] && a.kind != "tec-h" { // the binary change has its own History row (onBinary)
			m.ctl.seen[a.long] = true
			m.ctl.hist = append(m.ctl.hist, histRow{at: m.o.Now(), kind: firstNonEmpty(a.kind, "alarm"), what: a.long, st: a.st, subj: a.subj, more: a.more})
		}
	}
	return nil
}

// ---- status bar (R2.D Status alarm, Fallback status field, Token meter) ----

type alarm struct {
	long, short string
	st          lipgloss.Style
	kind, subj  string   // its Kit › History row: kind ("" = alarm), the detail's subject
	more        []string // History detail lines
}

// ctlAlarms are the kept status alarms, most urgent first.
func (m Model) ctlAlarms() []alarm {
	s := m.ctl.snap
	var out []alarm
	for _, f := range s.health.ChangedOutside { // "<path> changed outside tec-h"
		name := filepath.Base(strings.TrimSuffix(f, " changed outside tec-h"))
		why := "Changed outside tec-h."
		if name == "fallback.json" {
			why = "Changed outside tec-h, so Fallback is off."
		}
		out = append(out, alarm{long: name + " changed outside tec-h", short: "changed outside tec-h", st: sErr, subj: name, more: []string{why}})
	}
	if m.binAlarm() {
		out = append(out, alarm{long: "tec-h changed while a chat was running", short: "tec-h changed", st: sWarn, kind: "tec-h"})
	}
	n := 0
	for _, id := range append(slices.Clone(s.health.Stuck), s.t3stuck...) {
		if !s.knownWait(id) {
			n++
		}
	}
	if n > 0 {
		out = append(out, alarm{long: fmt.Sprintf("Fallback stuck: %d %s", n, plural(n, "chat", "chats")), short: fmt.Sprintf("stuck: %d", n), st: sErr})
	}
	if c := s.cfg.Consent; c != nil && c.CopyVersion != copyVersion {
		out = append(out, alarm{long: "Fallback off: its text changed", short: "Fallback off", st: sWarn})
	}
	switch {
	case s.rules.broken != "":
		file, _, _ := strings.Cut(s.rules.broken, ":") // "rules.json line <n>" or "rules-confirmed.json: <err>"
		file, _, _ = strings.Cut(file, " ")
		out = append(out, alarm{long: s.rules.broken + ": fix it", short: file + " broken", st: sErr})
	case s.rules.paused:
		out = append(out, alarm{long: "Guard rules paused: confirm rules.json", short: "rules paused", st: sWarn})
	}
	for _, id := range s.health.RootChanged {
		out = append(out, alarm{long: "rules root changed: " + m.chatTitleByID(id), short: "rules root changed", st: sWarn, kind: "rules"})
	}
	return out
}

// ctlSig is what the transcript draws from the snapshot: notices, sender labels, switch notices and blocks.
func (m Model) ctlSig() string {
	var b strings.Builder
	for _, s := range m.ctlNotices() {
		b.WriteString(s.t)
	}
	s := m.ctl.snap
	fmt.Fprint(&b, len(s.log), len(s.decs), len(s.cfg.Steps), s.chat, string(s.rules.data))
	return b.String()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// ctlStatusFields are the R2 status-bar fields: alarms (kept, as Guard's over-limit field), then "on <account>
// since <hh:mm>" while the open chat runs on a Fallback step, then the token meter (gives way first).
func (m Model) ctlStatusFields() []bfield {
	var f []bfield
	for _, a := range m.ctlAlarms() {
		f = append(f, bfield{pr: 15, keep: true, segs: []seg{{t: a.long, st: a.st}}, short: []seg{{t: a.short, st: a.st}}})
	}
	if !m.ctlLocal() || m.ctl.snap.chat != m.chat.id {
		return f
	}
	if e, ok := m.lastMove(); ok {
		f = append(f, bfield{pr: 26, segs: []seg{{t: "on ", st: sMuted}, {t: e.To.Account, st: sFg}, {t: " since " + e.At.In(m.o.Now().Location()).Format("15:04"), st: sMuted}},
			short: []seg{{t: "on " + e.To.Account, st: sMuted}}})
	}
	mt := m.ctl.snap.meter
	if !mt.Measured {
		if !m.chat.have || control.Provider(m.chat.state.Thread.Provider) != "codex" {
			return f // a Claude chat with no reading yet draws no meter (b-notactive, a-root); Codex has no source (k-meter-na)
		}
		return append(f, bfield{pr: 27, segs: []seg{{t: "tokens not measured", st: sMuted}}, short: []seg{{t: "not measured", st: sMuted}}})
	}
	var segs []seg
	if lv := m.saverLevel(); lv != "" {
		segs = append(segs, seg{t: lv + " · ", st: sMuted})
	}
	segs = append(segs, seg{t: kTok(mt.TurnIn) + " in", st: sFg}, seg{t: " · ", st: sMuted}, seg{t: kTok(mt.TurnOut) + " out", st: sFg})
	return append(f, bfield{pr: 27, segs: segs, short: []seg{{t: kTok(mt.TurnIn) + "/" + kTok(mt.TurnOut), st: sMuted}}})
}

// kTok is a token count: k with one decimal under 100k (R2.D Token meter).
func kTok(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 100_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%dk", n/1000)
}

// lastMove is the open chat's last successful Fallback move.
func (m Model) lastMove() (control.FallbackEntry, bool) {
	log := m.ctl.snap.log
	for i := len(log) - 1; i >= 0; i-- {
		if log[i].Chat == m.chat.id && log[i].Result == "moved" {
			return log[i], true
		}
	}
	return control.FallbackEntry{}, false
}

// ---- transcript (7.24): the "tec-h Fallback" sender, switch notices and blocked messages ----

// ctlSpeaker labels a user-role message whose run id is in fallback.log "tec-h Fallback" (speaker.other): tec-h
// sent it, so it is never "you", "via T3 CLI" or T3's own limit resume (plan R2.U DESIGN.md rows).
func (m Model) ctlSpeaker(msg data.Message) (string, lipgloss.TerminalColor, bool) {
	if m.chat == nil {
		return "", nil, false
	}
	if msg.Role == "assistant" && msg.By == "agent" && data.IsOwn(m.chat.be) { // a reply keeps the account that wrote it
		var moves []control.FallbackEntry
		for _, e := range m.ctl.snap.log {
			if e.Chat == m.chat.id && e.Result == "moved" {
				moves = append(moves, e)
			}
		}
		if len(moves) == 0 {
			return "", nil, false
		}
		acct := moves[0].From.Account
		for _, e := range moves { // fallback.log is in time order
			if !e.At.After(msg.At) {
				acct = e.To.Account
			}
		}
		return acct, driverColor(msg.Driver), true
	}
	if msg.Role != "user" || msg.RunID == "" {
		return "", nil, false
	}
	for _, e := range m.ctl.snap.log {
		if e.RunID == msg.RunID && e.Chat == m.chat.id {
			return "tec-h Fallback", cSpkOther, true
		}
	}
	return "", nil, false
}

// ctlLines are the tec-h lines that happened after a message at `after` and before the next message at `before`
// (zero = none after): switch notices and Guard rules blocks. They sit under that message's body, no rule of their own.
func (m Model) ctlLines(after, before time.Time, iw int) []string {
	if !m.ctlLocal() {
		return nil
	}
	in := func(t time.Time) bool { return !t.Before(after) && (before.IsZero() || t.Before(before)) }
	type ev struct {
		at    time.Time
		lines []seg
	}
	var evs []ev
	for _, e := range m.ctl.snap.log {
		if e.Chat == m.chat.id && e.Result == "moved" && in(e.At) {
			evs = append(evs, ev{e.At, m.switchNotice(e)})
		}
	}
	if m.ctl.snap.chat == m.chat.id {
		for _, d := range m.ctl.snap.decs {
			if in(d.At) {
				evs = append(evs, ev{d.At, m.blockLines(d)})
			}
		}
	}
	var out []string
	for i := range evs { // a few per chat: insertion order is time order in each file; merge by time
		for j := i + 1; j < len(evs); j++ {
			if evs[j].at.Before(evs[i].at) {
				evs[i], evs[j] = evs[j], evs[i]
			}
		}
		for k, s := range evs[i].lines {
			ind := ""
			if k > 0 {
				ind = "  "
			}
			for _, l := range wrap(s.t, iw-len(ind)) {
				out = append(out, cols(iw, false, false, ce(ind+l, s.st)))
			}
		}
	}
	return out
}

// switchNotice is R2.D's switch notice: display-only (Q7); it names the reset and promises nothing (Q6).
func (m Model) switchNotice(e control.FallbackEntry) []seg {
	loc := m.o.Now().Location()
	hm := func(t time.Time) string { return t.In(loc).Format("15:04") }
	steps := m.ctl.snap.cfg.Steps
	if o, ok := m.ctl.snap.cfg.Chats[e.Chat]; ok {
		steps = o
	}
	n := 0
	for i, s := range steps {
		if s == e.To {
			n = i + 1
		}
	}
	from, to := e.From.Account, e.To.Account
	if !data.IsOwn(m.chat.be) && m.chat.have {
		from = m.chat.state.Thread.Provider // T3 keeps provider ids raw
	}
	body := from + " hit its usage limit at " + hm(e.At)
	if !e.ResetAt.IsZero() {
		body += "; it resets at " + hm(e.ResetAt)
	}
	body += "."
	fp, tp := control.Provider(e.From.Account), control.Provider(to)
	switch {
	case !data.IsOwn(m.chat.be):
		body += " T3 switched this chat to " + tp + " in place, so " + tp + " has the earlier turns, and tec-h sent \"Continue where you left off.\" to carry on."
	case fp != tp && e.Turns > 0:
		body += fmt.Sprintf(" %s can't read %s's chat, so tec-h sent it this chat's first message and the last %d %s (%.1f KB).", tp, fp, e.Turns, plural(e.Turns, "turn", "turns"), float64(e.Bytes)/1000)
	case fp != tp: // an older log line carries no count
		body += " " + tp + " can't read " + fp + "'s chat, so tec-h sent it this chat's first message and the last turns."
	}
	if n > 0 {
		body += fmt.Sprintf(" Step %d of %d in Fallback.", n, len(steps))
	}
	body += " Shown to you only."
	return []seg{{t: "→ Moved to " + to + " · " + shortModel(e.To.Model) + " at " + hm(e.At), st: sFg}, {t: body, st: sMuted}}
}

// blockLines is R2.D's blocked message. guard-rules.log has no command text or reason (control owns it), so a
// project rule's reason comes from rules.json by id and a pack or built-in rule shows where it lives.
func (m Model) blockLines(d guardDec) []seg {
	out := []seg{{t: "✕ Guard rules blocked " + d.Tool, st: sErr}}
	where := "rule " + d.Rule + " · built in"
	proj := filepath.Base(m.ctl.snap.root)
	unreadable := strings.HasPrefix(d.Reason, "Guard rules could not read") || d.Reason == "" && strings.HasPrefix(m.ctl.snap.rules.broken, "rules-confirmed.json")
	switch r := m.ctl.snap.rules; {
	case d.Rule == "tec-h.rules-unconfirmed" && unreadable: // the hook could not read rules-confirmed.json (hookcmd_pretool.go)
		out = append(out, seg{t: firstNonEmpty(d.Reason, r.broken), st: sFg})
		where = "Until rules-confirmed.json reads cleanly, tec-h blocks shell commands and edits in " + proj + "."
	case d.Rule == "tec-h.rules-unconfirmed": // R2.D's paused copy
		out = append(out, seg{t: "rules.json changed since you last confirmed it; confirm it in tec-h", st: sFg})
		where = "Guard rules are paused in " + proj + ": shell commands and edits wait for you."
	case d.Rule == "tec-h.rules-invalid": // R2.D's bad-file copy
		if why := firstNonEmpty(d.Reason, r.broken); why != "" {
			out = append(out, seg{t: why, st: sFg})
		}
		where = "Until rules.json reads cleanly, tec-h blocks shell commands and edits in " + proj + "."
	case strings.HasPrefix(d.Rule, "tec-h."):
		if d.Reason != "" {
			out = append(out, seg{t: d.Reason, st: sFg})
		}
	case r.rules != nil && r.reason(d.Rule) != "":
		out = append(out, seg{t: firstNonEmpty(d.Reason, r.reason(d.Rule)), st: sFg})
		where = fmt.Sprintf("rule %s · .tec-h/rules.json line %d", d.Rule, r.line(d.Rule))
	default:
		if d.Reason != "" {
			out = append(out, seg{t: d.Reason, st: sFg})
		}
		where = "rule " + d.Rule + " · destructive pack, on by default"
	}
	prov := "The agent"
	if m.chat.have {
		prov = m.chat.state.Thread.Provider
	}
	return append(out, seg{t: where, st: sMuted}, seg{t: prov + " was told why and carries on. " + ctlLimit, st: sMuted})
}

// ---- header badge and its plain line (R2.D Header badge, Rules root notice, stuck notice) ----

// ctlBadge is the chat header's badge: one at a time, in R2.D's order, with its plain lines for the run notice.
func (m Model) ctlBadge() (long, short string, st lipgloss.Style, lines []seg) {
	if !m.ctlLocal() || !m.ctl.snap.have {
		return
	}
	s, id := m.ctl.snap, m.chat.id
	t3 := !data.IsOwn(m.chat.be)
	prov := "the agent"
	if m.chat.have {
		prov = m.chat.state.Thread.Provider
	}
	not := func(why string) (string, string, lipgloss.Style, []seg) {
		return "Guard rules not active", "rules not active", sWarn, []seg{{t: why + " " + ctlLimit, st: sWarn}}
	}
	switch {
	case t3 && s.t3hooks[id] != "":
		return not("Guard rules not active (project settings turn hooks off): " + homePath(s.t3hooks[id], m.o.Home) + " sets disableAllHooks, so no tool call in this chat is checked.")
	case t3 && !s.hookInUse:
		return not("Guard rules not active: T3 chats are checked only once the tec-h hook is in Claude's user settings.")
	case contains(s.health.GuardNotActive, id):
		cause := "claude stopped the hook at its time limit"
		if control.Provider(prov) == "codex" {
			cause = "codex skipped the hook (Codex skips a hook it does not trust)"
		}
		return not("Guard rules not active: a tool call in this turn has no rules check, or it may be a tool call that never ran. Likely cause: " + cause + ".")
	case s.chat == id && s.cwd:
		return "Guard rules: cwd-based", "cwd rules", sMuted, []seg{{t: "Guard rules: cwd-based (chat not known to tec-h). Rules come from the folder the agent is in, and a cd can change that folder. " + ctlLimit, st: sMuted}}
	case contains(s.health.ModesNotActive, id):
		lv := m.saverLevel()
		what := "the kept skills"
		if lv != "" {
			what = "Context saver " + lv + " and the kept skills"
		}
		return "modes not active", "modes off", sWarn, []seg{
			{t: "Modes not active: tec-h has no record of this session getting its modes since it started or last compacted, so " + what + " may be missing from its context.", st: sWarn},
			{t: "To send them, choose Send modes again in the mode picker (ctrl+p, Modes); they go with your next prompt.", st: sFg}}
	}
	return
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// ctlNotices are the R2 run notices after the run marker: stuck, the badge's plain line, rules root changed.
func (m Model) ctlNotices() []seg {
	if !m.ctlLocal() {
		return nil
	}
	s, id := m.ctl.snap, m.chat.id
	var out []seg
	w, waits := m.waiting()
	if (contains(s.health.Stuck, id) || contains(s.t3stuck, id)) && !s.knownWait(id) && !s.knownWait(s.key) {
		e, ok := m.lastEntry()
		ago := ""
		since := w.Since
		if since.IsZero() && ok { // an older serve: the last fallback.log try stands in for the limit time
			since = e.At
		}
		if !since.IsZero() {
			ago = " " + strconv.Itoa(max(0, int(m.o.Now().Sub(since).Minutes()))) + " min ago"
		}
		out = append(out, seg{t: "✕ Fallback did not move this chat. It hit its limit" + ago + " and Fallback is on.", st: sErr})
		if ok && e.Result != "moved" {
			why := strings.TrimPrefix(e.Result, "failed: ")
			if !strings.HasSuffix(why, ".") {
				why += "."
			}
			out = append(out, seg{t: "Its log says: " + why, st: sMuted})
		}
		out = append(out, seg{t: "Run tec-h fallback check to see which step can't run.", st: sFg})
	} else if waits && (w.Rule == "no_step" || w.Rule == "no_consent") {
		out = append(out, m.waitLines(w)...)
	}
	if _, _, _, ls := m.ctlBadge(); len(ls) > 0 {
		out = append(out, ls...)
	}
	if contains(s.health.RootChanged, id) || contains(s.health.RootChanged, s.key) {
		from := "a different folder"
		oldR, newR := s.oldRoot, s.newRoot
		for _, mv := range s.health.RootMoves { // serve's record wins; older serves have none
			if mv.Chat == id || mv.Chat == s.key {
				oldR, newR = mv.From, mv.To
			}
		}
		if newR != "" && oldR != "" && newR != oldR {
			from = homePath(newR, m.o.Home) + " (was " + homePath(oldR, m.o.Home) + ")"
		}
		out = append(out, seg{t: "Guard rules now come from " + from + ": rules root changed. Check it was a worktree move you expected.", st: sWarn})
	}
	return out
}

// knownWait: serve says chat waits for a known reason (no free step, Fallback off). serve also lists such a
// chat as stuck once 2 min pass with consent on, but it is f-wait, not a failed move (code-check-R2X-D-r1 #2).
func (s ctlSnap) knownWait(chat string) bool {
	for _, w := range s.health.Waiting {
		if chat != "" && w.Chat == chat && (w.Rule == "no_step" || w.Rule == "no_consent") {
			return true
		}
	}
	return false
}

// waiting is serve's record of the open chat waiting at a usage limit (health control.waiting).
func (m Model) waiting() (own.Wait, bool) {
	for _, w := range m.ctl.snap.health.Waiting {
		if w.Chat == m.chat.id || w.Chat == m.ctl.snap.key && w.Chat != "" {
			return w, true
		}
	}
	return own.Wait{}, false
}

// waitLines are R2.D f-wait (no free step) and f-offwait (Fallback off).
func (m Model) waitLines(w own.Wait) []seg {
	who := "This chat"
	if m.chat.have {
		who = m.chat.state.Thread.Provider
	}
	hm := func(t time.Time) string { return t.In(m.o.Now().Location()).Format("15:04") }
	head := who + " hit its usage limit"
	if !w.Since.IsZero() {
		head += " at " + hm(w.Since)
	}
	until := "the limit resets" // an older serve gives no reset time
	if !w.ResetAt.IsZero() {
		head += "; it resets at " + hm(w.ResetAt)
		until = hm(w.ResetAt)
	}
	if w.Rule == "no_consent" {
		return []seg{{t: head + ". Fallback is off, so this chat waits.", st: sWarn},
			{t: "To move chats to another account at a limit, turn Fallback on (ctrl+p, Fallback).", st: sFg}}
	}
	return []seg{{t: head + ". No Fallback step is free, so this chat waits until " + until + ".", st: sWarn},
		{t: "Send a message after " + until + ", or add a step in Fallback settings (ctrl+p, Fallback).", st: sFg}}
}

func (m Model) lastEntry() (control.FallbackEntry, bool) {
	log := m.ctl.snap.log
	for i := len(log) - 1; i >= 0; i-- {
		if log[i].Chat == m.chat.id {
			return log[i], true
		}
	}
	return control.FallbackEntry{}, false
}

// saverLevel is the open chat's Context saver level from modes.json (chat, then project), "" when none; any
// Custom set reads "Custom".
func (m Model) saverLevel() string {
	lv, _, _ := strings.Cut(strings.TrimPrefix(m.saverSkill(), "context-saver="), ":")
	if lv == "" {
		return ""
	}
	return strings.ToUpper(lv[:1]) + lv[1:]
}

// ---- Guard-stop append (plan W.3) ----

// appendGuardStop records a Guard stop the user made, for the chat's next `hook alerts`: only a stop that
// happened (DECISION R2.W), keyed like `hook alerts` (own chat id; a T3 chat's native session id).
func (m Model) appendGuardStop(be data.Backend, thread string, res data.StopResult, why string) tea.Cmd {
	if !res.Stopped || be == nil || be.Machine().Remote || thread == "" {
		return nil
	}
	home, now := m.o.Home, m.o.Now()
	target := fmt.Sprintf("%s %d", res.TargetKind, res.TargetID)
	return func() tea.Msg {
		key := thread
		if !data.IsOwn(be) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			key = t3Native(ctx, home, thread)
			cancel()
		}
		if err := control.AppendStop(key, target, why, now); err != nil {
			return flashMsg{"Couldn't record the stop for the agent: " + err.Error(), true}
		}
		return nil
	}
}

// flashMsg shows a status message from a background command.
type flashMsg struct {
	text string
	err  bool
}

// ---- rules.json state for the open chat's project ----

type rulesState struct {
	data    []byte // nil: no file
	rules   *control.Rules
	broken  string    // "rules.json line <n>" when it does not parse
	paused  bool      // known and changed, or first sight of a file that turns something off
	first   bool      // no confirmed hash for this root
	removed bool      // confirmed once, now gone
	conf    string    // confirmed hash
	base    []byte    // the confirmed copy from rules-seen, nil when missing or not matching conf
	confAt  time.Time // when it was confirmed (the copy's time), zero when unknown
}

func (r rulesState) reason(id string) string {
	for _, b := range r.rules.Block {
		if b.ID == id {
			return b.Reason
		}
	}
	for _, p := range r.rules.Protect {
		if p.ID == id {
			return p.Reason
		}
	}
	return ""
}

func (r rulesState) line(id string) int {
	for _, b := range r.rules.Block {
		if b.ID == id {
			return b.Line
		}
	}
	for _, p := range r.rules.Protect {
		if p.ID == id {
			return p.Line
		}
	}
	return 0
}

// readRules reads root's rules.json and its confirmed hash, read-only: CheckRules would record a first sight.
func readRules(root string) rulesState {
	var r rulesState
	rules, b, err := control.LoadRules(root)
	r.data, r.rules = b, rules
	if err != nil && b != nil {
		r.broken = "rules.json " + strings.TrimPrefix(err.Error(), "rules.json ")
	}
	// the hook's own rule (CheckRules), read-only; an unreadable rules-confirmed.json denies in the hook too
	st, err := control.RulesStatus(root, b, rules)
	if err != nil {
		r.broken = "rules-confirmed.json: " + err.Error()
		return r
	}
	prev := st.Confirmed
	r.conf = prev
	r.paused, r.first, r.removed = st.Changed || st.First, st.First, st.Changed && b == nil
	if prev != "" { // the diff base: the copy kept at the last confirm, only if it still hashes to it
		f := filepath.Join(seenDir(), prev+".json")
		if base, err := os.ReadFile(f); err == nil {
			if s := sha256.Sum256(base); hex.EncodeToString(s[:]) == prev {
				r.base = base
				if fi, err := os.Stat(f); err == nil {
					r.confAt = fi.ModTime() // the copy is written at the confirm
				}
			}
		}
	}
	return r
}
