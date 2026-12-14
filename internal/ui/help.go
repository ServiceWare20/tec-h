package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/keys"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// keyEdit is the help editor (DESIGN §7.21): the selected help row, the key recorder and the clash panel,
// with the Ghostty facts read once per process, the first time help opens.
type keyEdit struct {
	g       keys.GhosttyKeys
	gState  int
	items   []helpItem     // help's selectable rows, as last laid out
	sel     int            // index into items
	mode    int            // edIdle, edRecord, edClash
	lines   map[string]int // the keys file line that sets each action
	refuse  string         // why the recorder did not take the last key
	notes   []string       // other keys that also arrive as the key the recorder received
	saved   string         // the key just saved, when notes are about it
	errText string         // a failed save, with its reason
	clash   *clashPanel
	okGen   int // statusGen of the Saved or Reset flash, drawn fg
}

const (
	ghNotAsked = iota
	ghLoading
	ghDone
)

const (
	edIdle = iota
	edRecord
	edClash
)

// helpItem is one selectable help row: an action, or a built-in binding when act is nil.
type helpItem struct {
	act      *Action
	res      reservedDef
	start, n int // its lines in helpText
}

type rowKind int

const (
	rowSwap rowKind = iota
	rowUse
	rowInfo // a line between the choices; the cursor skips it
	rowTake
	rowCancel
)

type clashRow struct {
	kind rowKind
	text string
	key  string // rowUse: the key offered
	off  bool   // a disabled Swap
}

// clashPanel is the strip after a taken key: who holds it, then the choices.
type clashPanel struct {
	key  string
	who  *Action // nil when a built-in holds the key
	head string
	rows []clashRow
	cur  int
}

type ghosttyMsg struct{ g keys.GhosttyKeys }

// openHelp starts help on its first action row and reads the Ghostty facts once, off the UI loop.
func (m *Model) openHelp() tea.Cmd {
	m.ke.sel, m.ke.mode, m.ke.clash = 0, edIdle, nil
	m.ke.refuse, m.ke.notes, m.ke.saved, m.ke.errText = "", nil, "", ""
	m.ke.lines = keys.FileLines(keys.Path())
	if m.ke.gState != ghNotAsked {
		return nil
	}
	if m.o.Ghostty == nil {
		m.ke.gState = ghDone
		return nil
	}
	m.ke.gState = ghLoading
	load, d := m.o.Ghostty, m.o.GhosttyTimeout
	if d == 0 {
		d = 2 * time.Second
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		ch := make(chan keys.GhosttyKeys, 1)
		go func() { ch <- load(ctx) }()
		select {
		case g := <-ch:
			return ghosttyMsg{g}
		case <-ctx.Done():
			return ghosttyMsg{} // AltUnknown, no maps: what a deadline gives
		}
	}
}

func (m Model) selItem() (helpItem, bool) {
	if m.ke.sel < 0 || m.ke.sel >= len(m.ke.items) {
		return helpItem{}, false
	}
	return m.ke.items[m.ke.sel], true
}

// helpSel moves the selection; the notes about the last save go with it.
func (m *Model) helpSel(i int) {
	i = max(0, min(i, len(m.ke.items)-1))
	if i != m.ke.sel {
		m.ke.sel, m.ke.notes, m.ke.saved, m.ke.errText = i, nil, "", ""
	}
}

// helpNav moves the selection with j/k, g/G; other viewport keys scroll and the selection moves with the page.
func (m *Model) helpNav(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "j", "down":
		m.helpSel(m.ke.sel + 1)
	case "k", "up":
		m.helpSel(m.ke.sel - 1)
	case "g", "home":
		m.helpSel(0)
	case "G", "end":
		m.helpSel(len(m.ke.items) - 1)
	default:
		y := m.help.YOffset
		var c tea.Cmd
		m.help, c = m.help.Update(k)
		if it, ok := m.selItem(); ok && m.help.YOffset != y {
			line := it.start + m.help.YOffset - y
			i := len(m.ke.items) - 1
			for j, x := range m.ke.items {
				if x.start+x.n > line {
					i = j
					break
				}
			}
			m.helpSel(i)
		}
		return c
	}
	return nil
}

// keepSelInView scrolls help so the selected row shows, at about a third of the list when it had to move.
func (m *Model) keepSelInView() {
	it, ok := m.selItem()
	if !ok {
		return
	}
	if y, vh := m.help.YOffset, m.help.Height; it.start < y || it.start+it.n > y+vh {
		m.help.SetYOffset(max(0, it.start-vh/3))
	}
}

func helpWhere(a Action) string {
	if a.Fixed {
		return scopesWhere(a.Scopes) + ", fixed"
	}
	return scopesWhere(a.Scopes)
}

func actionByID(id string) *Action {
	for i := range actions {
		if actions[i].ID == id {
			return &actions[i]
		}
	}
	return nil
}

// reservedFor is the built-in binding named who that holds k where scopes reach.
func reservedFor(who, k string, scopes []keys.Scope) reservedDef {
	for _, r := range reservedDefs() {
		if r.Name == who && slices.Contains(r.Keys, k) {
			for _, s := range scopes {
				for _, t := range r.Scopes {
					if keys.Overlaps(s, t) {
						return r
					}
				}
			}
		}
	}
	return reservedDef{Reserved: keys.Reserved{Name: who}, Desc: who}
}

// bindingsNow are the keys in effect for every action.
func (m Model) bindingsNow() keys.Bindings {
	b := keys.Bindings{}
	for _, a := range actions {
		b[a.ID] = m.acts[a.ID].Keys()
	}
	return b
}

// ghosttyNotes says, for each key in effect that never reaches tec-h as itself, what Ghostty does with it (Q16 A, rule A1).
func ghosttyNotes(g keys.GhosttyKeys, ks []string) []string {
	var out []string
	for _, k := range ks {
		rest, isAlt := strings.CutPrefix(k, "alt+")
		switch {
		case g.Swallowed[k] != "":
			out = append(out, fmt.Sprintf("Ghostty uses %s for %s; tec-h never sees it", k, g.Swallowed[k]))
		case g.Rewritten[k] != "":
			out = append(out, fmt.Sprintf("Ghostty turns %s into %s; tec-h never sees %s", k, g.Rewritten[k], k))
		case g.Alt == keys.AltNotSent && isAlt && len([]rune(rest)) == 1 && keys.ValidKey(rest):
			out = append(out, fmt.Sprintf("Ghostty types a character for Option+%s on this keyboard; tec-h never sees %s", keyLabel(rest), keyLabel(k)))
		}
	}
	return out
}

// alsoSent names the other keys that arrive as k (the recorder saves the key that arrived).
func (m Model) alsoSent(k string) []string {
	var out []string
	for _, x := range keys.AlsoSentBy(m.ke.g, k) {
		if m.ke.g.Rewritten[x] == k {
			out = append(out, fmt.Sprintf("Ghostty also sends %s for %s", keyLabel(k), x))
		} else {
			out = append(out, fmt.Sprintf("Terminals also send %s for %s", keyLabel(k), x))
		}
	}
	return out
}

// editable is the selected action when it can be changed; otherwise the flash that says why not.
func (m *Model) editable() (*Action, tea.Cmd) {
	it, ok := m.selItem()
	switch {
	case !ok:
		return nil, nil
	case it.act == nil:
		return nil, m.flash(it.res.Desc+" is built in, cannot be rebound", false)
	case it.act.Fixed:
		return nil, m.flash(it.act.Desc+" is fixed", false)
	}
	return it.act, nil
}

// editStart is keys.edit: the recorder waits for the next key.
func (m *Model) editStart() tea.Cmd {
	if a, cmd := m.editable(); a == nil {
		return cmd
	}
	m.ke.mode, m.ke.refuse, m.ke.notes, m.ke.saved, m.ke.errText = edRecord, "", nil, "", ""
	return nil
}

// keyReset is keys.reset: the action's line leaves the keys file, so its default is back (a # default too).
func (m *Model) keyReset() tea.Cmd {
	a, cmd := m.editable()
	if a == nil {
		return cmd
	}
	m.ke.notes, m.ke.saved = nil, ""
	return m.saveKeys(nil, []string{a.ID}, "Reset: "+a.Desc+" is "+strings.Join(keyLabels(a.Default), ", ")+" again")
}

// editKey takes every key while the recorder or the clash panel is open, before any action; ctrl+c still quits.
func (m *Model) editKey(k tea.KeyMsg) tea.Cmd {
	m.statusMsg = ""
	s := k.String()
	switch {
	case s == "ctrl+c":
		return tea.Quit
	case m.ke.mode == edClash:
		return m.clashKey(s)
	case s == "esc":
		m.ke.mode, m.ke.refuse, m.ke.notes = edIdle, "", nil
		return nil
	}
	return m.record(s)
}

func (m *Model) record(k string) tea.Cmd {
	a := m.ke.items[m.ke.sel].act
	m.ke.notes, m.ke.refuse = m.alsoSent(k), ""
	switch err := keys.KeyRefused(Specs([]Action{*a})[0], k); err {
	case nil:
	case keys.ErrKeyNotStorable:
		m.ke.refuse = "The keys file cannot hold # or ,. Pick another key."
		return nil
	case keys.ErrTypedText:
		m.ke.refuse = fmt.Sprintf("%s also works while typing, so it cannot use %s. Pick another key.", a.Desc, keyLabel(k))
		return nil
	default:
		m.ke.refuse = fmt.Sprintf("%s is not a key name tec-h can store. Pick another key.", keyLabel(k))
		return nil
	}
	b := m.bindingsNow()
	who, _, res, taken := keys.Clash(b, Specs(actions), Reserved(), a.ID, k)
	if !taken {
		m.ke.saved = k
		return m.saveKeys(map[string][]string{a.ID: {k}}, nil, "Saved: "+a.Desc+" is now "+keyLabel(k))
	}
	m.ke.clash, m.ke.mode = m.newClash(a, k, who, res, b), edClash
	return nil
}

func (m Model) newClash(a *Action, k, who string, res bool, b keys.Bindings) *clashPanel {
	c := &clashPanel{key: k}
	if res {
		r := reservedFor(who, k, a.Scopes)
		c.head = fmt.Sprintf("%s is built into %s (%s) and cannot be taken.", keyLabel(k), strings.ToLower(r.Group), r.Desc)
	} else {
		c.who = actionByID(who)
		c.head = fmt.Sprintf("%s is used by %s (%s).", keyLabel(k), c.who.Desc, helpWhere(*c.who))
		if len(b[a.ID]) > 0 {
			c.rows = append(c.rows, swapRow(a, c.who, k, b))
		}
	}
	use, dropped := keys.Suggest(b, Specs(actions), Reserved(), a.ID, k, m.ke.g)
	for _, u := range use {
		c.rows = append(c.rows, clashRow{kind: rowUse, text: "Use " + keyLabel(u), key: u})
	}
	switch {
	case dropped && m.ke.g.Alt == keys.AltNotSent:
		c.rows = append(c.rows, clashRow{kind: rowInfo, text: "No alt+ keys offered: Ghostty types a character for Option+key on this keyboard. Setting macos-option-as-alt = true in Ghostty's config changes that."})
	case dropped:
		c.rows = append(c.rows, clashRow{kind: rowInfo, text: "No alt+ keys offered: tec-h cannot tell whether your terminal sends Option as alt."})
	}
	if c.who != nil {
		c.rows = append(c.rows, clashRow{kind: rowTake, text: "Take it anyway (" + leftText(c.who, keys.Remove(b[c.who.ID], k)) + ")"})
	}
	c.rows = append(c.rows, clashRow{kind: rowCancel, text: "Cancel"})
	c.cur = -1
	c.move(1)
	return c
}

// leftText says what the other action keeps after losing the key.
func leftText(o *Action, left []string) string {
	if len(left) == 0 {
		return o.Desc + " will have no key"
	}
	return o.Desc + " keeps " + strings.Join(keyLabels(left), ", ")
}

// swapRow offers o a's old keys, or says why it cannot take them (DESIGN §7.21 Swap-off reasons).
func swapRow(a, o *Action, k string, b keys.Bindings) clashRow {
	old := b[a.ID]
	after := keys.Bindings{}
	for id, ks := range b {
		after[id] = ks
	}
	after[a.ID], after[o.ID] = []string{k}, keys.Remove(b[o.ID], k)
	off := func(text string) clashRow { return clashRow{kind: rowSwap, text: "Swap is off: " + text, off: true} }
	for _, x := range old {
		switch err := keys.KeyRefused(Specs([]Action{*o})[0], x); err {
		case nil:
		case keys.ErrKeyNotStorable:
			return off("the keys file cannot hold " + x + ".")
		case keys.ErrTypedText:
			return off(fmt.Sprintf("%s also works while typing, so it cannot take %s.", o.Desc, keyLabel(x)))
		default:
			return off(fmt.Sprintf("%s cannot take %s.", o.Desc, keyLabel(x)))
		}
		if who, s, res, taken := keys.Clash(after, Specs(actions), Reserved(), o.ID, x); taken {
			name := reservedFor(who, x, o.Scopes).Desc
			if !res {
				name = actionByID(who).Desc
			}
			return off(fmt.Sprintf("%s is taken in %s by %s.", keyLabel(x), scopesWhere([]keys.Scope{s}), name))
		}
	}
	return clashRow{kind: rowSwap, text: fmt.Sprintf("Swap (%s gets %s)", o.Desc, strings.Join(keyLabels(old), ", "))}
}

// move steps the cursor to the next choice in direction d, over disabled rows and lines.
func (c *clashPanel) move(d int) {
	for i := c.cur + d; i >= 0 && i < len(c.rows); i += d {
		if r := c.rows[i]; !r.off && r.kind != rowInfo {
			c.cur = i
			return
		}
	}
}

func (m *Model) clashKey(s string) tea.Cmd {
	c := m.ke.clash
	switch s {
	case "esc":
		m.ke.mode, m.ke.clash, m.ke.notes = edIdle, nil, nil
	case "j", "down":
		c.move(1)
	case "k", "up":
		c.move(-1)
	case "enter":
		return m.clashChoose()
	}
	return nil
}

func (m *Model) clashChoose() tea.Cmd {
	c := m.ke.clash
	a := m.ke.items[m.ke.sel].act
	b := m.bindingsNow()
	saved := "Saved: " + a.Desc + " is now " + keyLabel(c.key)
	switch r := c.rows[c.cur]; r.kind {
	case rowUse:
		m.ke.notes, m.ke.saved = nil, r.key
		return m.saveKeys(map[string][]string{a.ID: {r.key}}, nil, "Saved: "+a.Desc+" is now "+keyLabel(r.key))
	case rowSwap:
		got := keys.Remove(b[c.who.ID], c.key)
		for _, x := range b[a.ID] {
			if !slices.Contains(got, x) {
				got = append(got, x)
			}
		}
		m.ke.saved = c.key
		return m.saveKeys(map[string][]string{a.ID: {c.key}, c.who.ID: got}, nil, saved)
	case rowTake:
		left := keys.Remove(b[c.who.ID], c.key)
		m.ke.saved = c.key
		return m.saveKeys(map[string][]string{a.ID: {c.key}, c.who.ID: left}, nil, saved+". "+leftText(c.who, left)+".")
	}
	m.ke.mode, m.ke.clash, m.ke.notes = edIdle, nil, nil
	return nil
}

// saveKeys writes the keys file in one atomic write and reloads the bindings; a failure changes nothing.
func (m *Model) saveKeys(set map[string][]string, del []string, said string) tea.Cmd {
	m.ke.mode, m.ke.refuse, m.ke.clash = edIdle, "", nil
	p := keys.Path()
	err := errors.New("no home folder for the keys file")
	if p != "" {
		err = keys.Save(p, set, del)
	}
	if err != nil {
		reason := err.Error()
		if m.o.Home != "" {
			reason = strings.ReplaceAll(reason, m.o.Home+"/", "~/")
		}
		m.ke.notes, m.ke.saved = nil, ""
		m.ke.errText = "tec-h could not save the keys file: " + reason + ". Nothing changed."
		return m.flash("tec-h could not save the keys file. Nothing changed.", true)
	}
	m.ke.errText = ""
	b, ps := keys.Load(Specs(actions), Reserved())
	m.o.Bindings, m.o.Problems, m.o.KeysPath = b, ps, p
	for _, a := range actions {
		m.acts[a.ID] = key.NewBinding(key.WithKeys(b[a.ID]...))
	}
	m.ke.lines = keys.FileLines(p)
	cmd := m.flash(said, false)
	m.ke.okGen = m.statusGen // this flash is fg; the next one is not
	return cmd
}

// stripLines is the edit strip under help's list (DESIGN §7.21), each line cwid cells.
func (m Model) stripLines(cwid int) []string {
	var out []string
	add := func(text string, st lipgloss.Style, indent int, sel bool) {
		for _, l := range wrap(text, max(1, cwid-indent)) {
			out = append(out, cols(cwid, sel, sel, sp(indent), ce(l, st)))
		}
	}
	it, ok := m.selItem()
	switch {
	case !ok:
		return []string{cols(cwid, false, false), cols(cwid, false, false)}
	case it.act == nil:
		out = append(out, cols(cwid, false, false, ce(it.res.Name, sFgB), ce("  built in, cannot be rebound", sMuted)), cols(cwid, false, false))
		return out
	case m.ke.mode == edIdle:
		a := it.act
		line := ""
		if n := m.ke.lines[a.ID]; n > 0 {
			line = fmt.Sprintf("  keys file line %d", n)
		}
		out = append(out, cols(cwid, false, false, ce(a.ID, sFgB), ce("  default "+strings.Join(keyLabels(a.Default), ", ")+line, sMuted)))
		switch {
		case m.ke.errText != "":
			add(m.ke.errText, sErr, 0, false)
		case len(m.ke.notes) > 0 && m.ke.saved != "":
			add(strings.Join(m.ke.notes, ". ")+". tec-h saved "+keyLabel(m.ke.saved)+", the key it receives.", sWarn, 0, false)
		case a.Fixed:
			add("Fixed: "+strings.Join(keyLabels(a.Default), ", ")+" always quits tec-h, so it cannot be changed.", sMuted, 0, false)
		default:
			out = append(out, cols(cwid, false, false))
		}
		return out
	}
	a := it.act
	out = append(out, cols(cwid, false, false, ce(a.Desc, sFgB), ce("  "+helpWhere(*a), sMuted)))
	if m.ke.mode == edRecord {
		out = append(out, cols(cwid, false, false, ce("› ", sFgB), ce(" ", cursorStyle), ce("  Press the new key. esc cancels.", sMuted)))
		if m.ke.refuse != "" {
			add(m.ke.refuse, sWarn, 0, false)
		}
		for _, n := range m.ke.notes {
			add(n, sWarn, 0, false)
		}
		return out
	}
	c := m.ke.clash
	add(c.head, sFg, 0, false)
	for _, n := range m.ke.notes {
		add(n, sWarn, 0, false)
	}
	for i, r := range c.rows {
		switch {
		case r.kind == rowInfo:
			add(r.text, sMuted, 0, false)
		case r.off:
			add(r.text, sMuted, 2, false)
		default:
			add(r.text, sFg, 2, i == c.cur)
		}
	}
	return out
}

// helpKeys is the key row while help is open (DESIGN §7.21 key rows).
func (m Model) helpKeys() []hint {
	switch m.ke.mode {
	case edRecord:
		return []hint{{"esc", "cancel", 1}, {"ctrl+c", "quit", 1}}
	case edClash:
		return []hint{{"j/k", "move", 1}, {"enter", "choose", 1}, {"esc", "cancel", 1}}
	}
	h := []hint{{"j/k", "move", 1}}
	if it, ok := m.selItem(); ok && it.act != nil && !it.act.Fixed { // 7.12: no hint for a key that does nothing here
		h = append(h, hint{"@keys.edit", "change key", 1}, hint{"@keys.reset", "default key", 2})
	}
	return append(h, hint{"pgdown", "page", 2}, hint{"@help|overlay.close", "close", 1})
}
