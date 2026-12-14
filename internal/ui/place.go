package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// ghTarget is what v, V, t and P open (plan 3.4, 0.2.e).
type ghTarget struct {
	id, machine, project, title string
	ro                          bool
}

// ghostTarget is the highlighted chat in Chats, the highlighted agent read-only in the agent pane, else the open chat;
// why says what is missing when there is none.
func (m Model) ghostTarget() (t ghTarget, why string) {
	if m.focus == pChats {
		it, ok := m.chats.SelectedItem().(chatItem)
		if !ok {
			return t, "No chat selected."
		}
		if m.loadedProj != nil {
			t.project = m.loadedProj.Path
		}
		t.id, t.machine, t.title = it.t.ID, label(m.loadedBE), it.t.Title
		return t, ""
	}
	c := m.rootChat()
	if c == nil || c.newChat {
		return t, "No chat open."
	}
	t = ghTarget{id: c.id, machine: label(c.be), project: c.project, title: c.title}
	if c.have && c.state.Thread.Title != "" {
		t.title = c.state.Thread.Title
	}
	if a, ok := m.selectedAgent(); ok && m.focus == pAgents {
		t.id, t.title, t.ro = a.ThreadID, a.Title, true
	}
	return t, ""
}

func (m *Model) ghostty(where string) (tea.Cmd, bool) {
	if m.o.Opener.Why != "" {
		return m.openOffer()
	}
	t, why := m.ghostTarget()
	if why != "" {
		return m.flash(why, false), false
	}
	return m.openPlace(t, where)
}

var placeSaid = map[string]string{
	"right":      "Opened on the right: ",
	"down":       "Opened below tec-h: ",
	"last-down":  "Opened below the last pane: ",
	"last-right": "Opened right of the last pane: ",
	"tab":        "Opened in a new tab: ",
	"window":     "Opened in a new window: ",
}

// openPlace opens t via the configured Opener at where; with no pane opened yet, the last-pane places open below tec-h.
func (m *Model) openPlace(t ghTarget, where string) (tea.Cmd, bool) {
	op := m.o.Opener
	if op.Why != "" {
		return m.openOffer()
	}
	if reason, ok := op.Cannot[where]; ok {
		return m.flash(reason, false), false
	}
	if op.Open == nil {
		return m.flash("Terminal opener not available", true), false
	}
	after := m.lastPane
	if !op.WindowOnly && after == "" && (where == "last-down" || where == "last-right") {
		where = "down"
	}
	open, winOnly, name := op.Open, op.WindowOnly, op.Name
	return func() tea.Msg {
		pane, fell, err := open(t.id, t.machine, t.project, where, after, t.ro)
		if err != nil {
			return noteMsg{err.Error(), true}
		}
		if winOnly {
			return paneMsg{"", "Opened in a new " + name + " window: " + t.title}
		}
		text := placeSaid[where] + t.title
		if fell {
			text = "The last pane is closed; opened below tec-h instead"
		}
		return paneMsg{pane, text}
	}, true
}

// places are the placement picker's rows (plan 3.8), with the action that opens the same place directly.
var places = []struct{ name, where, act string }{
	{"Right of tec-h", "right", "ghostty.split"},
	{"Below tec-h", "down", "ghostty.down"},
	{"Below the last pane tec-h opened", "last-down", ""},
	{"Right of the last pane tec-h opened", "last-right", ""},
	{"New tab", "tab", "ghostty.tab"},
	{"New window", "window", ""},
}

// placing is the placement picker or the start-tmux offer while it is open.
type placing struct {
	t      ghTarget
	cur    int
	offer  bool // true for the D11 start-tmux prompt (Opener.Why != "")
	asking bool // true while Restart cmd is in flight
}

func (m *Model) openOffer() (tea.Cmd, bool) {
	cur := 0
	if strings.TrimSpace(m.box.Value()) != "" {
		cur = 1 // start on No when the box holds unsent text (plan 2.6, Review focus 7)
	}
	m.place = &placing{offer: true, cur: cur}
	m.overlay, m.menu = ovPlace, nil
	return nil, true
}

func (m *Model) placeOpen() (tea.Cmd, bool) {
	if m.o.Opener.Why != "" {
		return m.openOffer()
	}
	t, why := m.ghostTarget()
	if why != "" {
		return m.flash(why, false), false
	}
	m.place = &placing{t: t}
	m.overlay, m.menu = ovPlace, nil
	return nil, true
}

func (m *Model) placePick() tea.Cmd {
	p := m.place
	if p.offer {
		if p.asking {
			return nil
		}
		if m.o.Opener.Restart == nil || p.cur == 1 {
			m.place, m.overlay = nil, ovNone
			return nil
		}
		if m.sendBusy {
			return m.flash("Still sending; try again when it's sent", false)
		}
		p.asking = true
		var id, mach, proj string
		var ro bool
		if c := m.rootChat(); c != nil && !c.newChat {
			id, mach, proj, ro = c.id, label(c.be), c.project, c.readOnly
		}
		restart := m.o.Opener.Restart
		return func() tea.Msg {
			argv, err := restart(id, mach, proj, ro)
			return restartMsg{p: p, argv: argv, err: err}
		}
	}
	where := places[p.cur].where
	if reason, ok := m.o.Opener.Cannot[where]; ok {
		return m.flash(reason, false)
	}
	m.place, m.overlay = nil, ovNone
	cmd, _ := m.openPlace(p.t, where)
	return cmd
}

func (m *Model) placeKey(k tea.KeyMsg) {
	if m.place.offer {
		if m.place.asking || m.o.Opener.Restart == nil {
			return
		}
		switch {
		case key.Matches(k, m.km.List.CursorUp):
			m.place.cur = max(0, m.place.cur-1)
		case key.Matches(k, m.km.List.CursorDown):
			m.place.cur = min(1, m.place.cur+1)
		}
		return
	}
	switch {
	case key.Matches(k, m.km.List.CursorUp):
		m.place.cur = max(0, m.place.cur-1)
	case key.Matches(k, m.km.List.CursorDown):
		m.place.cur = min(len(places)-1, m.place.cur+1)
	}
}

// closeAll closes whatever overlay is open; the answer panel keeps its picks, as with esc.
func (m *Model) closeAll() {
	m.keepAnswer()
	m.overlay, m.menu, m.place, m.use = ovNone, nil, nil, nil
}

func (m Model) offerChatTitle() string {
	c := m.rootChat()
	if c == nil || c.newChat {
		return ""
	}
	if c.have && c.state.Thread.Title != "" {
		return c.state.Thread.Title
	}
	return c.title
}

func (m Model) placeBlock(w, h int) []string {
	p := m.place
	if p.offer {
		return m.offerBlock(w, h)
	}
	op := m.o.Opener
	bw := min(46, w-4)
	cwid := bw - 4
	noLast := !op.WindowOnly && m.lastPane == ""
	var notes []string
	if noLast {
		notes = append(notes, wrap("No pane opened yet, so these two open below tec-h.", cwid)...)
	}
	for _, pl := range places {
		if reason, ok := op.Cannot[pl.where]; ok {
			notes = append(notes, wrap(pl.name+": "+reason+".", cwid)...)
		}
	}
	if op.WindowOnly {
		notes = append(notes, wrap("This terminal cannot split, so every place opens a new "+op.Name+" window.", cwid)...)
	}
	ro := ""
	if p.t.ro {
		ro = "  read-only"
	}
	body := []string{inset(cols(cwid, false, false, cw(p.t.title, sFgB, min(rlen(p.t.title), cwid-rlen(ro))), ce(ro, sMuted)), bw-2), ""}
	for i, pl := range places {
		_, cannot := op.Cannot[pl.where]
		dim := cannot || (noLast && (i == 2 || i == 3))
		st, kst := sFg, sFgB
		if dim {
			st, kst = sMuted, sMuted
		}
		k := ""
		if pl.act != "" {
			k = m.firstKey(pl.act)
		}
		body = append(body, cols(bw-2, i == p.cur, true, sp(1), cs(pl.name, st), cw(k, kst, max(2, rlen(k))).right(), sp(1)))
	}
	if len(notes) > 0 {
		body = append(body, "")
		for _, n := range notes {
			body = append(body, inset(cols(cwid, false, false, ce(n, sMuted)), bw-2))
		}
	}
	bh := min(h, len(body)+2)
	return overlay(w, h, box(bw, bh, "Open in "+op.Name, "", true, body), (w-bw)/2, max(0, (h-bh)/2))
}

func (m Model) offerBlock(w, h int) []string {
	op := m.o.Opener
	p := m.place
	bw := min(46, w-4)
	cwid := bw - 4
	var body []string
	txt := func(s string, st lipgloss.Style) {
		for _, l := range wrap(s, cwid) {
			body = append(body, inset(cols(cwid, false, false, ce(l, st)), bw-2))
		}
	}
	cmd := func(s string) {
		body = append(body, inset(cols(cwid, false, false, ce("  "+s, sFgB)), bw-2))
	}
	const (
		tmuxCmd  = "tmux new -A -s tec-h tec-h"
		tmuxHint = "Run tec-h in tmux to open chats beside it:"
	)
	txt(op.Why, sFg)
	switch {
	case strings.HasPrefix(op.Install, "tmux can't start"):
		txt(tmuxHint, sMuted)
		cmd(tmuxCmd)
		body = append(body, "")
		txt(op.Install, sFg)
	case op.Install != "":
		txt("tmux is not installed. Install it with", sFg)
		for i, c := range strings.Split(op.Install, "\n") {
			if i > 0 {
				txt("or", sFg)
			}
			cmd(c)
		}
		txt("then run tec-h in tmux:", sFg)
		cmd(tmuxCmd)
	default:
		txt(tmuxHint, sMuted)
		cmd(tmuxCmd)
		if op.Restart != nil {
			body = append(body, "")
			ask := "Start tmux and reopen tec-h inside it?"
			if title := m.offerChatTitle(); title != "" {
				ask = "Start tmux and reopen tec-h inside it, on " + title + "?"
			}
			txt(ask, sFgB)
			if strings.TrimSpace(m.box.Value()) != "" {
				txt("Yes loses the unsent text in the message box.", sWarn)
			}
			for i, lbl := range []string{"Yes, start tmux", "No"} {
				body = append(body, cols(bw-2, i == p.cur, true, sp(1), cs(lbl, sFg), sp(1)))
			}
			body = append(body, "")
			txt("tec-h closes here and opens again in tmux session tec-h.", sMuted)
		}
	}
	bh := min(h, len(body)+2)
	return overlay(w, h, box(bw, bh, "Open in tmux", "", true, body), (w-bw)/2, max(0, (h-bh)/2))
}
