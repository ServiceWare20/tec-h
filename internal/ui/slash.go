package ui

// The / command menu (plan R2.SL §SL.U, build spec DESIGN-slash.md, direction A: it rises over the transcript).
// Ranking borrowed from T3 (pingdotgg/t3code, MIT, composerSlashCommandSearch.ts).

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/accounts"
	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const (
	slashKeep = 5 * time.Minute  // a list is kept this long; an open menu shows it while a newer one loads
	slashWait = 20 * time.Second // the own probes stop themselves at 10 s
)

// slashState is the menu's state, behind a pointer like vw: Model is copied on every call.
type slashState struct {
	shut     string // esc closed the menu on this box text; it opens again once the text changes
	sel, top int    // the selected row and the window's first row
	key      string // the open menu's list key, set at each key: View reads no files
	lists    map[string]slashList
	busy     map[string]bool
}

func newSlashState() *slashState {
	return &slashState{lists: map[string]slashList{}, busy: map[string]bool{}}
}

// slashList is one fetched list, by key (machine, provider, project, ACP chat, profile).
type slashList struct {
	cl  data.CommandList
	err error
	at  time.Time
}

type slashMsg struct {
	key string
	cl  data.CommandList
	err error
}

// t3NoList is data's Err text for T3 with no list (DESIGN-slash §3), also when T3's catalog lists no provider.
const t3NoList = "T3 has not listed this provider's commands yet"

var errNoProvider = errors.New("no provider")

// slashTarget is the chat the menu lists for.
type slashTarget struct {
	be                        data.Backend
	provider, project, chatID string
	src, who                  string // the footer's source word and the name in message lines (DESIGN-slash §3)
	acp                       bool
}

// slashFrame is what the menu draws: message lines, rows and the bottom label.
type slashFrame struct {
	msgs  [][2]interface{}
	rows  []data.Command
	label string
	total int
}

// slashQuery says whether the menu is open for text with the cursor at rune index cursor, and its filter: the box
// starts with "/", the cursor is in the first word, and that word holds no second "/" and no "\" (RF1: a path).
func slashQuery(text string, cursor int) (string, bool) {
	if !strings.HasPrefix(text, "/") {
		return "", false
	}
	word := text
	if i := strings.IndexAny(text, " \t\n"); i >= 0 {
		word = text[:i]
	}
	if cursor > len([]rune(word)) || strings.ContainsAny(word[1:], `/\`) {
		return "", false
	}
	return word[1:], true
}

// rankCommands orders the rows that match q, best first: name exact, prefix, word boundary (- _ : /), contains,
// letters in order, then description contains. Stable within a tier, case-insensitive; q "" keeps every row.
func rankCommands(cs []data.Command, q string) []data.Command {
	if q == "" {
		return cs
	}
	q = strings.ToLower(q)
	var tiers [6][]data.Command
	for _, c := range cs {
		if t := rankTier(strings.ToLower(c.Name), strings.ToLower(c.Description), q); t >= 0 {
			tiers[t] = append(tiers[t], c)
		}
	}
	var out []data.Command
	for _, t := range tiers {
		out = append(out, t...)
	}
	return out
}

func rankTier(name, desc, q string) int {
	switch {
	case name == q:
		return 0
	case strings.HasPrefix(name, q):
		return 1
	}
	for i := 1; i < len(name); i++ {
		if strings.ContainsRune("-_:/", rune(name[i-1])) && strings.HasPrefix(name[i:], q) {
			return 2
		}
	}
	switch {
	case strings.Contains(name, q):
		return 3
	case inOrder(name, q):
		return 4
	case strings.Contains(desc, q):
		return 5
	}
	return -1
}

func inOrder(s, q string) bool {
	for _, r := range q {
		i := strings.IndexRune(s, r)
		if i < 0 {
			return false
		}
		s = s[i+len(string(r)):]
	}
	return true
}

// slashWord is the box's first word and the menu's filter, if the menu is open.
func (m Model) slashWord() (word, q string, open bool) {
	if m.sl == nil || m.focus != pBox || m.overlay != ovNone || m.tab() != "chats" || m.chat == nil || m.chat.readOnly || m.box.Line() != 0 ||
		!m.chat.newChat && !m.chat.have { // an open chat still loading has no provider yet: the menu stays shut (#1)
		return "", "", false
	}
	v := m.box.Value()
	if v == m.sl.shut {
		return "", "", false
	}
	li := m.box.LineInfo()
	q, open = slashQuery(v, li.StartColumn+li.ColumnOffset)
	return "/" + q, q, open
}

func (m Model) slashOpen() bool { _, _, ok := m.slashWord(); return ok }

func (m Model) slashTarget() slashTarget {
	c := m.chat
	t := slashTarget{be: c.be, project: m.chatPath(c.id)}
	switch {
	case c.newChat:
		t.provider, _ = m.newText()
	case c.have:
		t.provider, t.chatID = c.state.Thread.Provider, c.id
	}
	t.src, t.who, t.acp = slashSource(data.IsOwn(c.be), t.provider)
	return t
}

// slashSource is the footer's source word and the name in message lines. An own chat with no provider yet is
// Claude's (the own default), so the menu never shows an empty ACP name (design-check-R2SL-U-built-r1 #1).
func slashSource(own bool, provider string) (src, who string, acp bool) {
	cli, _, _ := strings.Cut(provider, ":")
	switch {
	case !own:
		return "T3", "T3", false
	case cli == "" || cli == "claude":
		return "Claude", "Claude", false
	case cli == "codex":
		return "Codex", "Codex", false
	}
	return "ACP", cli, true
}

// key is the cache key; the profile is part of it, so a list kept for one profile never shows under another (should 6).
func (t slashTarget) key(profile string) string {
	chatID := ""
	if t.acp {
		chatID = t.chatID
	}
	return strings.Join([]string{label(t.be), t.provider, t.project, chatID, profile}, "\x00")
}

func activeProfile() string {
	p, _ := accounts.ActiveProfile()
	return p.Name
}

// slashAfter runs after every key: a changed box text resets the selection and reopens a shut menu; an open
// menu with no fresh list for its key starts one fetch.
func (m *Model) slashAfter(before string) tea.Cmd {
	if m.sl == nil {
		return nil
	}
	if v := m.box.Value(); v != before {
		m.sl.sel, m.sl.top = 0, 0
		if v != m.sl.shut {
			m.sl.shut = ""
		}
	}
	return m.slashFetch()
}

func (m *Model) slashFetch() tea.Cmd {
	if !m.slashOpen() { // a no-session or failed answer is dropped when the menu closes: the next open asks again
		if e, ok := m.sl.lists[m.sl.key]; ok && (e.err != nil || e.cl.Err != "" || e.cl.Off == data.OffNoSession) {
			delete(m.sl.lists, m.sl.key)
		}
		return nil
	}
	t := m.slashTarget()
	k := t.key(activeProfile())
	m.sl.key = k
	if e, ok := m.sl.lists[k]; ok && m.o.Now().Sub(e.at) < slashKeep || m.sl.busy[k] {
		return nil
	}
	if t.provider == "" { // a new chat: "not found" only once the catalog has come and lists no provider (code check r2 #1)
		if m.models[label(t.be)].have {
			m.sl.lists[k] = slashList{err: errNoProvider, at: m.o.Now()}
		}
		return nil
	}
	l, ok := t.be.(data.CommandLister)
	if !ok {
		m.sl.lists[k] = slashList{err: errors.New("no command list"), at: m.o.Now()}
		return nil
	}
	m.sl.busy[k] = true
	return tea.Batch(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), slashWait)
		defer cancel()
		cl, err := l.Commands(ctx, t.provider, t.project, t.chatID)
		return slashMsg{k, cl, err}
	}, m.startSpin())
}

func (m *Model) onSlash(r slashMsg) {
	m.sl.busy[r.key] = false
	m.sl.lists[r.key] = slashList{r.cl, r.err, m.o.Now()}
}

// slashBusy keeps the spinner ticking while a list loads.
func (m Model) slashBusy() bool {
	for _, b := range m.sl.busy {
		if b {
			return true
		}
	}
	return false
}

// slashKey runs a menu key while the menu is open; false hands the key on (enter with no rows sends, RF2).
func (m *Model) slashKey(k tea.KeyMsg) (tea.Cmd, bool) {
	f, ok := m.slashNow()
	if !ok {
		return nil, false
	}
	switch {
	case key.Matches(k, m.acts["slash.close"]):
		m.sl.shut = m.box.Value()
	case key.Matches(k, m.acts["slash.next"]):
		m.sl.sel = min(max(0, len(f.rows)-1), m.sl.sel+1)
	case key.Matches(k, m.acts["slash.prev"]):
		m.sl.sel = max(0, m.sl.sel-1)
	case key.Matches(k, m.acts["slash.pick"]):
		if len(f.rows) == 0 {
			return nil, !key.Matches(k, m.acts["chat.send"]) // tab does nothing; enter sends (RF2)
		}
		v := m.box.Value()
		rest := ""
		if i := strings.IndexAny(v, " \t\n"); i >= 0 {
			rest = strings.TrimLeft(v[i:], " \t")
		}
		m.box.SetValue(f.rows[min(m.sl.sel, len(f.rows)-1)].Insert + rest)
		m.box.CursorEnd()
	default:
		return nil, false
	}
	return nil, true
}

// slashOpenCmd is the palette's "Slash commands": focus the box and type "/" when it is empty (Q1).
func (m *Model) slashOpenCmd() (tea.Cmd, bool) {
	cmd, ok := m.run("focus.5")
	if !ok {
		return cmd, false
	}
	if m.box.Value() == "" {
		m.box.InsertString("/")
	}
	m.sl.shut, m.sl.sel, m.sl.top = "", 0, 0
	return tea.Batch(cmd, m.slashFetch()), true
}

// slashNow is the open menu's frame.
func (m Model) slashNow() (slashFrame, bool) {
	word, q, open := m.slashWord()
	if !open {
		return slashFrame{}, false
	}
	e, have := m.sl.lists[m.sl.key]
	if !have && !m.sl.busy[m.sl.key] { // no list and no fetch behind it (the provider is not known yet): stay shut (code check r2 #1)
		return slashFrame{}, false
	}
	return slashFrameOf(m.slashTarget(), word, q, e, have, m.spinnerLine()), true
}

func sline(s string, st lipgloss.Style) [2]interface{} { return [2]interface{}{s, st} }

// slashFrameOf builds every state of DESIGN-slash §3.
func slashFrameOf(t slashTarget, word, q string, e slashList, have bool, spin string) slashFrame {
	var f slashFrame
	src := t.src
	t3Call := "" // a T3 call that failed outright: tec-h never reached T3 (DESIGN-slash §3 "T3 call failed")
	switch {
	case !have: // loading, first open: the fixed built-ins at once (DESIGN-slash §1)
		f.msgs = append(f.msgs, sline(spin+" Loading "+t.who+"'s commands…", sMuted))
		if !t.acp {
			f.rows = []data.Command{{Name: "compact", Description: "Summarize the chat to free context", Insert: "/compact "}}
		}
		f.label = "loading from " + src
		return f
	case errors.Is(e.err, data.ErrOldRemote):
		mn := machineName(t.be)
		f.msgs = append(f.msgs, sline("Command list unavailable.", sErr), sline(mn+" answered: unknown verb commands", sMuted), sline(oldText(e.err), sFg))
		f.label = "from " + src + " on " + mn
		return f
	case e.err == nil && e.cl.Err == data.ErrOldServe:
		f.msgs = append(f.msgs, sline("Command list unavailable.", sErr), sline(`tec-h serve answered: unknown request "commands"`, sMuted),
			sline("This serve started before tec-h was updated. "+t.who+"'s commands show once a new serve starts.", sFg))
		f.label = "from " + src
		return f
	case e.err != nil: // a failed call keeps the fixed built-ins
		class := "failed"
		switch {
		case errors.Is(e.err, errNoProvider): // the catalog lists no provider: no CLI installed
			class = map[bool]string{true: t3NoList, false: "not found"}[src == "T3"]
		case errors.Is(e.err, context.DeadlineExceeded):
			class = "timeout"
		}
		if src == "T3" && !errors.Is(e.err, errNoProvider) {
			t3Call = "The call to T3 on " + machineName(t.be) + " stopped: " + class + ". /compact is still listed."
		}
		e.cl = data.CommandList{Err: class, Source: src}
		if !t.acp {
			e.cl.Commands = []data.Command{{Name: "compact", Description: "Summarize the chat to free context", Insert: "/compact "}}
		}
	case e.cl.Off == data.OffLight:
		f.msgs = append(f.msgs, sline("Slash commands are not available in Light profile mode.", sFg), sline("esc closes and keeps your text.", sMuted))
		f.label = "Light profile"
		return f
	case e.cl.Off == data.OffNoSession:
		f.msgs = append(f.msgs, sline(t.who+" lists its commands once the chat has started.", sFg), sline("Send a first message, then type / again.", sMuted))
		f.label = "from " + src
		return f
	case t.acp && len(e.cl.Commands) == 0 && e.cl.Err == "": // serve answered and the agent's list is empty (code check r2 #3)
		f.msgs = append(f.msgs, sline(t.who+" sent no commands for this chat.", sFg), sline("esc closes and keeps your text.", sMuted))
		f.label = "0 from ACP"
		return f
	}
	f.total = len(e.cl.Commands)
	f.rows = rankCommands(e.cl.Commands, q)
	switch {
	case t3Call != "":
		f.msgs = append(f.msgs, sline("Command list unavailable.", sErr), sline(t3Call, sMuted))
	case e.cl.Err != "" && src == "T3":
		f.msgs = append(f.msgs, sline("Command list unavailable.", sErr), sline(e.cl.Err+".", sMuted))
	case e.cl.Err != "" && t.acp:
		f.msgs = append(f.msgs, sline("Command list unavailable.", sErr), sline(t.who+"'s probe stopped: "+e.cl.Err+".", sMuted))
		f.label = "from ACP"
		return f
	case e.cl.Err != "":
		f.msgs = append(f.msgs, sline("Command list unavailable.", sErr), sline(t.who+"'s probe stopped: "+e.cl.Err+". /compact is still listed.", sMuted))
	case len(f.rows) == 0 && f.total > 0:
		f.msgs = append(f.msgs, sline(fmt.Sprintf("No command matches %q.", word), sFg), sline("backspace edits, esc closes and keeps your text.", sMuted))
	}
	f.label = fmt.Sprintf("%d from %s", f.total, src)
	if q != "" {
		f.label = fmt.Sprintf("%d of %s", len(f.rows), f.label)
	}
	return f
}

// slashBlock draws the frame w wide over a transcript of top rows, or nil when it does not fit (DESIGN-slash §1).
func (m Model) slashBlock(f slashFrame, w, top int) []string {
	maxH := top - 3 // the frame's top stays below the chat header rule
	if maxH < 3 || w < 20 {
		return nil
	}
	iw, cwid := w-2, w-4
	msgs := msgLines(iw, f.msgs...)
	vis := min(len(f.rows), 12)
	if m.h < 40 {
		vis = min(len(f.rows), 8)
	}
	vis = max(0, min(vis, maxH-2-len(msgs)))
	msgs = msgs[:min(len(msgs), maxH-2-vis)]
	sl := m.sl
	sl.sel = min(sl.sel, max(0, len(f.rows)-1))
	if sl.sel < sl.top {
		sl.top = sl.sel
	}
	if vis > 0 && sl.sel >= sl.top+vis {
		sl.top = sl.sel - vis + 1
	}
	sl.top = max(0, min(sl.top, len(f.rows)-vis))
	label := f.label
	if sl.top > 0 {
		label = fmt.Sprintf("row %d · %s", sl.sel+1, label)
	}
	rows := f.rows[sl.top : sl.top+vis]
	c := 0 // the first column: name and hint, padded to the visible rows' longest, at most 45% (DESIGN-slash §1)
	for _, r := range rows {
		c = max(c, rlen(slashName(r))+slashHintW(r))
	}
	c = min(c, cwid*45/100)
	body := msgs
	for i, r := range rows {
		body = append(body, slashRow(r, c, cwid, sl.top+i == sl.sel))
	}
	return box(w, len(body)+2, "/ commands", label, true, body)
}

func slashName(r data.Command) string { return strings.TrimSpace(r.Insert) }

func slashHint(r data.Command) string {
	if r.Skill {
		return "skill"
	}
	return r.Hint
}

func slashHintW(r data.Command) int {
	if h := slashHint(r); h != "" {
		return 1 + rlen(h)
	}
	return 0
}

// slashRow draws one row: name, hint (or "skill"), then the description in the rest (DESIGN-slash §1).
func slashRow(r data.Command, c, cwid int, sel bool) string {
	name, hint := slashName(r), slashHint(r)
	room := c
	switch {
	case r.Skill:
		room = c - 6 // " skill" always fits
	case hint != "" && rlen(name)+1+rlen(hint) > c:
		if c-rlen(name)-1 < 2 {
			hint = ""
		} else {
			hint = cut(hint, c-rlen(name)-1)
		}
	}
	if rlen(name) > room {
		if strings.Contains(name, ":") { // plugin names share long starts: keep the end (DESIGN-slash §1)
			name = name[:1] + cutStart(name[1:], room-1)
		} else {
			name = cut(name, room)
		}
	}
	cells := []cell{sp(1), ce(name, sFg)}
	used := rlen(name)
	if hint != "" {
		cells = append(cells, ce(" "+hint, sMuted))
		used += 1 + rlen(hint)
	}
	if cwid-c >= 12 && r.Description != "" {
		cells = append(cells, sp(max(0, c-used)+2), cs(r.Description, sMuted))
	} else {
		cells = append(cells, cs("", sFg))
	}
	return cols(cwid+2, sel, true, append(cells, sp(1))...)
}

// slashHints is the keys row while the menu is open (DESIGN-slash §4).
func (m Model) slashHints() ([]hint, bool) {
	f, ok := m.slashNow()
	switch {
	case !ok:
		return nil, false
	case len(f.rows) == 0:
		return []hint{{"@chat.send", "send", 1}, {"@slash.close", "close", 1}, {"ctrl+j", "new line", 2}, {"@palette", "commands", 2}}, true
	}
	fill := strings.Join(keyLabels(m.acts["slash.pick"].Keys()), "/") // both keys, as rebound (hintKeys shows the first)
	return []hint{{fill, "fill", 1}, {"@slash.prev|slash.next", "move", 1}, {"@slash.close", "close", 1}, {"@palette", "commands", 2}}, true
}
