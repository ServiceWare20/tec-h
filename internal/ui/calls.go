package ui

import (
	"context"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
)

type projectsMsg struct {
	label string
	ps    []data.Project
	err   error
}

type threadsMsg struct {
	label, project string
	ts             []data.Thread
	err            error
}

type showMsg struct {
	label, id string
	seq       int
	st        data.ThreadState
	err       error
}

type sendMsg struct {
	c   *chat
	p   *pend
	res data.SendResult
	err error
}

type startMsg struct {
	c    *chat
	text string
	id   string
	note string // the sent-list note, flashed once
	err  error
}

type modelsMsg struct {
	label string
	cat   data.Catalog
	err   error
}

type agentsMsg struct {
	label, id string
	tree      data.AgentTree
	err       error
}

type noteMsg struct {
	text string
	err  bool
}

// paneMsg is an open that worked; id is the new pane's ("" for a tab or a window), said the status message.
type paneMsg struct{ id, said string }

// restartMsg carries the result of Opener.Restart (plan 2.6, 2.9).
type restartMsg struct {
	p    *placing
	argv []string
	err  error
}

type tickMsg struct{ kind, gen int } // gen: the chat poll's timer generation; an older one is stale

type expireMsg struct{ gen int }

// listMsg carries a list's own async message (its filter result) back to the list that asked for it.
type listMsg struct {
	id  int
	msg tea.Msg
}

const (
	tkChat = iota
	tkSide
	tkAgents
	tkSecond
)

const (
	lProj = iota
	lChats
	lAgents
	lPicker
	lGit
	lBranch
	lPR
	lStats
	lAgStats
	lApps
	lPalette // last: the drawn and top arrays are sized by it
)

// tag wraps a list's command so its message finds its way back to that list.
func tag(id int, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		msg := cmd()
		if b, ok := msg.(tea.BatchMsg); ok {
			out := make(tea.BatchMsg, len(b))
			for i, c := range b {
				out[i] = tag(id, c)
			}
			return out
		}
		if msg == nil {
			return nil
		}
		return listMsg{id, msg}
	}
}

// listTop is a list's first shown row and the selection it was drawn with.
type listTop struct{ row, sel int }

// drawList draws h rows of list id as a scrolling window that keeps the selection in view
// (DESIGN.md 7.7; the list's own View pages), and records the height so page keys move by it.
func (m Model) drawList(id int, l list.Model, focus bool, w, h int) []string {
	return m.drawListD(id, l, m.delegate(focus), w, h)
}

// drawListD is drawList with a delegate set up by the caller (the views add their column widths).
func (m Model) drawListD(id int, l list.Model, d rowDelegate, w, h int) []string {
	l.SetDelegate(d)
	l.SetSize(w, h)
	m.drawn[id] = h
	items, sel := l.VisibleItems(), l.Index()
	top := m.window(id, sel, len(items), h)
	m.top[id] = listTop{top, sel}
	out := make([]string, h)
	for r := range out {
		if i := top + r; i < len(items) {
			var b strings.Builder
			d.Render(&b, l, i, items[i])
			out[r] = b.String()
		} else {
			out[r] = strings.Repeat(" ", w)
		}
	}
	return out
}

// window is the first row list id shows next, h rows of n with sel selected.
func (m Model) window(id, sel, n, h int) int {
	top := m.top[id].row
	if d := sel - m.top[id].sel; d >= h || -d >= h {
		top += d // a page key: the window turns with it
	}
	top = max(0, min(top, sel, n-h)) // never past the selection, never short of a full window
	if sel >= top+h {
		top = sel - h + 1
	}
	return top
}

func (m Model) callTimeout() time.Duration {
	if m.o.CallTimeout == 0 {
		return 15 * time.Second
	}
	return m.o.CallTimeout
}

// probeRemotes calls Projects once on every other remote machine, so none shows "reachable" before ssh has answered.
func (m *Model) probeRemotes() tea.Cmd {
	var cmds []tea.Cmd
	for _, b := range m.machines {
		mc := b.Machine()
		if !mc.Remote || !mc.Reachable || m.busy[mc.Label] {
			continue
		}
		m.busy[mc.Label] = true
		m.projDue[mc.Label], m.projLoad[mc.Label] = false, true // its answer is that machine's project load
		timeout := m.callTimeout()
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			ps, err := b.Projects(ctx)
			return projectsMsg{label: mc.Label, ps: ps, err: err}
		})
	}
	return tea.Batch(cmds...)
}

func (m *Model) listFor(id int) *list.Model {
	switch id {
	case lProj:
		return &m.proj
	case lChats:
		return &m.chats
	case lAgents:
		return &m.agents
	case lPicker:
		return &m.picker
	case lGit:
		return &m.vw.gitL
	case lBranch:
		return &m.vw.branchL
	case lPR:
		return &m.vw.prL
	case lStats:
		return &m.vw.statsL
	case lAgStats:
		return &m.vw.agStatsL
	case lApps:
		return &m.vw.appsL
	}
	return &m.palette
}

func (m Model) chatBackend() data.Backend {
	if m.chat != nil && m.chat.be != nil {
		return m.chat.be
	}
	return m.newBackend()
}

func label(b data.Backend) string {
	if b == nil {
		return ""
	}
	return b.Machine().Label
}

// interval is a polling interval from plan 3.3: the Mac and remote machine columns.
func interval(b data.Backend, mac, fed time.Duration) time.Duration {
	if b != nil && b.Machine().Remote {
		return fed
	}
	return mac
}

func (m Model) chatInterval() time.Duration {
	fast := false
	if c := m.chat; c != nil && c.have {
		fast = c.state.Thread.Status == "running"
		for _, p := range c.pending {
			fast = fast || (!p.sending && p.delivery == "queued")
		}
	}
	if fast {
		return interval(m.chatBackend(), 1500*time.Millisecond, 3*time.Second)
	}
	return interval(m.chatBackend(), 2500*time.Millisecond, 5*time.Second)
}

// armChat starts a new chat-poll timer and retires the one before it.
func (m *Model) armChat(d time.Duration) tea.Cmd {
	m.chatGen++
	m.chatArmed = d
	return m.arm(tkChat, d)
}

// fastPoll re-arms the chat poll when the chat now needs a faster one than the timer it is waiting on (QA r2 #1).
func (m *Model) fastPoll() tea.Cmd {
	if d := m.chatInterval(); m.chat != nil && !m.chat.newChat && (m.chatArmed == 0 || d < m.chatArmed) {
		return m.armChat(d)
	}
	return nil
}

func (m Model) arm(kind int, d time.Duration) tea.Cmd {
	gen := m.chatGen
	return m.o.Tick(d, func(time.Time) tea.Msg { return tickMsg{kind: kind, gen: gen} })
}

// pump starts the due calls, at most one per machine, in the priority show, projects, threads, models, agents.
func (m *Model) pump() tea.Cmd {
	var cmds []tea.Cmd
	start := func(b data.Backend, due *bool, mk func(context.Context) tea.Msg) {
		if !*due || b == nil || m.busy[label(b)] {
			return
		}
		*due = false
		m.busy[label(b)] = true
		timeout := m.callTimeout()
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			return mk(ctx)
		})
	}
	if c := m.chat; c != nil && !c.newChat && c.be != nil && m.showDue && !m.busy[label(c.be)] {
		be, id := c.be, c.id
		m.reqSeq++
		seq := m.reqSeq
		start(be, &m.showDue, func(ctx context.Context) tea.Msg {
			st, err := be.Show(ctx, id)
			return showMsg{label: label(be), id: id, seq: seq, st: st, err: err}
		})
	}
	if c := m.chat; c != nil && m.olderDue && c.olderSt == olderLoading && c.be != nil {
		if or, ok := c.be.(data.OlderReader); ok {
			be, id := c.be, c.id
			msgs, _ := c.shown()
			before := msgs[0]
			start(be, &m.olderDue, func(ctx context.Context) tea.Msg {
				ms, more, err := or.Older(ctx, id, before, data.ShowWindow)
				var mks []data.Marker
				if mr, ok := be.(data.MarkerReader); ok && err == nil && len(ms) > 0 {
					mks, _ = mr.Markers(ctx, id, ms[0].At, before.At) // a failed read leaves the page without markers; messages matter more
				}
				return olderMsg{label: label(be), c: c, msgs: ms, more: more, mks: mks, err: err}
			})
		}
	}
	m.startUsage(start)
	m.startReqs(start)
	if m.liveDue {
		m.startLive(start)
	}
	for _, b := range m.listed() {
		l := label(b)
		due := m.projDue[l]
		start(b, &due, func(ctx context.Context) tea.Msg {
			ps, err := b.Projects(ctx)
			return projectsMsg{label: l, ps: ps, err: err}
		})
		m.projDue[l] = due
	}
	if lb := m.loadedBE; m.loadedProj != nil {
		path := m.loadedProj.Path
		start(lb, &m.threadsDue, func(ctx context.Context) tea.Msg {
			ts, err := lb.Threads(ctx, path)
			return threadsMsg{label: label(lb), project: path, ts: ts, err: err}
		})
	}
	cmds = append(cmds, m.startViews(start)...)
	m.startStar(start)
	if nb := m.newBackend(); nb != nil { // the picker's machine is this one while it is open
		l := label(nb)
		due := !m.modelsAsk[l]
		start(nb, &due, func(ctx context.Context) tea.Msg {
			cat, err := nb.Catalog(ctx)
			return modelsMsg{label: l, cat: cat, err: err}
		})
		m.modelsAsk[l] = !due
	}
	if c := m.rootChat(); c != nil && !c.newChat && c.be != nil && m.paneOpen {
		if ar, ok := c.be.(data.AgentReader); ok {
			id, be := c.id, c.be
			start(be, &m.agentsDue, func(ctx context.Context) tea.Msg {
				t, err := ar.Agents(ctx, id)
				return agentsMsg{label: label(be), id: id, tree: t, err: err}
			})
		}
	}
	return tea.Batch(cmds...)
}

// rootChat is the chat the agent tree belongs to: the parent while an agent thread is open.
func (m Model) rootChat() *chat {
	if m.parent != nil {
		return m.parent
	}
	return m.chat
}
