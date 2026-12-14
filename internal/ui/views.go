package ui

import (
	"context"
	"fmt"
	"strings"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Waiting details and live info (plan 0.2.a, 0.2.c, 0.2.d; DESIGN 7.13). Each shows only while its view is on.

type liveMsg struct {
	label, id string
	lv        data.Live
	err       error
}

// waitText is what a request waits on: the long form for wide rows and details, the short form for narrow columns.
func waitText(rs []data.Request) (long, short string) {
	if len(rs) == 0 {
		return "", ""
	}
	r := rs[0]
	if r.Kind == "question" && len(r.Questions) > 0 {
		h := r.Questions[0].Header
		return "asks: " + h, h
	}
	long, short = r.Kind, r.Kind
	label, _, _ := strings.Cut(r.Detail, "\n")
	if r.Approval != nil { // own approvals: Detail is a summary for older code (HANDOFF R3.1.F.b)
		label = r.Approval.Tool
	}
	if label != "" {
		long += ": " + label
	}
	return oneLine(long), oneLine(short)
}

// toolText keeps a live tool to 60 runes, the data layer's cut, whatever another machine sends.
func toolText(s string) string {
	if r := []rune(oneLine(s)); len(r) > 60 {
		return string(r[:60])
	}
	return oneLine(s)
}

func ctxText(lv data.Live) string {
	if lv.CtxMax <= 0 {
		return ""
	}
	return fmt.Sprintf("%d%%", lv.CtxUsed*100/lv.CtxMax)
}

// noteWaits asks for the requests of every loaded chat and agent that waits, while waiting details are on.
func (m *Model) noteWaits() {
	if !m.views.Waiting {
		return
	}
	if lb := m.loadedBE; lb != nil {
		for _, t := range m.threads {
			if data.IsWaiting(t) {
				m.reqDue[t.ID] = lb
			}
		}
	}
	if c := m.chat; c != nil && c.have && !c.newChat && data.IsWaiting(c.state.Thread) {
		m.reqDue[c.id] = c.be
	}
	if c := m.rootChat(); c != nil && m.paneOpen && m.hasTree {
		for _, a := range m.tree.Agents {
			if a.Status == "waiting" {
				m.reqDue[a.ThreadID] = c.be
			}
		}
	}
}

func (m *Model) onLive(r liveMsg) tea.Cmd {
	m.busy[r.label] = false
	if c := m.chat; c != nil && c.id == r.id && label(c.be) == r.label && r.err == nil {
		r.lv.Tool = toolText(r.lv.Tool)
		c.live, c.haveLive = r.lv, true
	}
	return m.pump()
}

// startLive reads the open chat's live fields once due (pump).
func (m *Model) startLive(start func(data.Backend, *bool, func(context.Context) tea.Msg)) {
	c := m.chat
	if c == nil || c.newChat || c.be == nil {
		m.liveDue = false
		return
	}
	rr, ok := c.be.(data.RequestReader)
	if !ok {
		m.liveDue = false
		return
	}
	be, id := c.be, c.id
	start(be, &m.liveDue, func(ctx context.Context) tea.Msg {
		lv, err := rr.Live(ctx, id)
		return liveMsg{label: label(be), id: id, lv: lv, err: err}
	})
}

// motionDue: view.motion is on and something on screen works or waits, so the shared spinner tick runs (3.9):
// the open chat (the status bar shows its run state under every overlay) or a chat or agent row the last frame drew.
func (m Model) motionDue() bool {
	if !m.views.Motion || m.tooSmall() { // the too-small notice draws no glyph
		return false
	}
	busy := func(t data.Thread) bool { return t.Status == "running" || data.IsWaiting(t) }
	if c := m.chat; c != nil && c.have && !c.newChat && busy(c.state.Thread) {
		return true
	}
	for _, it := range m.shownRows(lChats, m.chats) {
		if busy(it.(chatItem).t) {
			return true
		}
	}
	for _, it := range m.shownRows(lAgents, m.agents) {
		if s := it.(agentItem).a.Status; s == "running" || s == "waiting" {
			return true
		}
	}
	return false
}

// shownRows are the rows of list id that the last frame drew (none when it drew no such list).
func (m Model) shownRows(id int, l list.Model) []list.Item {
	items := l.VisibleItems()
	top := min(m.top[id].row, len(items))
	return items[top:min(top+m.drawn[id], len(items))]
}

// animate is a row's status glyph on this tick (3.9, 7.25): a working row draws the star, a waiting mark is muted 4 ticks of 8.
func (d rowDelegate) animate(g string, st lipgloss.Style) (string, lipgloss.Style) {
	switch {
	case !d.motion:
	case g == gRun:
		g = starFrames[d.tick%len(starFrames)]
	case g == gWait && d.tick/4%2 == 1:
		st = sMuted
	}
	return g, st
}

// waitingCount is the number of waiting chats loaded: the Chats list and the open chat.
func (m Model) waitingCount() int {
	n := 0
	seen := map[string]bool{}
	for _, t := range m.threads {
		if data.IsWaiting(t) {
			n++
		}
		seen[t.ID] = true
	}
	if c := m.rootChat(); c != nil && c.have && !seen[c.id] && data.IsWaiting(c.state.Thread) {
		n++
	}
	return n
}

// liveShown: the chat header has its live line.
func (m Model) liveShown() bool {
	c := m.chat
	return m.views.Live && c != nil && !c.newChat && c.haveLive
}

func (m Model) liveLine(iw int) string {
	lv, now := m.chat.live, m.o.Now()
	var f []bfield
	if lv.Tool != "" {
		f = append(f, bfield{pr: 3, flex: true, segs: []seg{{t: lv.Tool, st: sFg}}})
	}
	if !lv.LastAct.IsZero() {
		a := age(now.Sub(lv.LastAct))
		f = append(f, bfield{pr: 1, keep: true, right: true, segs: []seg{{t: "active " + a + " ago", st: sMuted}}, short: []seg{{t: a + " ago", st: sMuted}}})
	}
	if !lv.RunStart.IsZero() {
		f = append(f, bfield{pr: 4, segs: []seg{{t: "run " + workDur(now.Sub(lv.RunStart)), st: sMuted}}})
	}
	if c := ctxText(lv); c != "" {
		f = append(f, bfield{pr: 2, segs: []seg{{t: "ctx " + c, st: sMuted}}})
	}
	return renderBar(giveWay(f, iw-1, seg{t: "  "}), iw) // one cell for the gap that right-aligns "active"
}

// pinShown: the open chat's waiting request is pinned under the transcript.
func (m Model) pinShown() bool {
	c := m.chat
	return m.views.Waiting && c != nil && !c.newChat && c.have && data.IsWaiting(c.state.Thread) && len(m.reqs[c.id]) > 0
}

// pinLines are the pinned request's lines at content width iw, at most maxH of them (DESIGN 7.13).
func (m Model) pinLines(iw, maxH int) []string {
	if !m.pinShown() {
		return nil
	}
	r := m.reqs[m.chat.id][0]
	var ls [][]cell
	long, _ := waitText([]data.Request{r})
	if r.Kind == "question" && len(r.Questions) > 0 {
		q := r.Questions[0]
		of := ""
		if n := len(r.Questions); n > 1 {
			of = fmt.Sprintf("  1 of %d", n)
		}
		ls = append(ls, []cell{ce("◆ "+long, sWarn), ce(of, sMuted)})
		for _, l := range clip(wrap(q.Text, iw), 2) {
			ls = append(ls, []cell{ce(l, sFg)})
		}
		for _, o := range q.Options {
			ls = append(ls, []cell{ce("  "+o.Label, sFg), cs("  "+o.Desc, sMuted)})
		}
	} else {
		head := []cell{ce("◆ "+long, sWarn)}
		_, rest, _ := strings.Cut(r.Detail, "\n")
		if approvalQs(m.chat.be, r) {
			head = append(head, ce("  "+asker(r, m.chat.state.Thread.Provider), sMuted))
			rest = approvalOf(r).Command
			if r.Approval == nil { // Detail is the body; the head says only "approval", so it shows once
				head[0] = ce("◆ "+r.Kind, sWarn)
			}
		}
		ls = append(ls, head)
		for _, l := range clip(wrap(rest, iw), 2) {
			if l != "" {
				ls = append(ls, []cell{ce(l, sFg)})
			}
		}
	}
	if len(ls)+1 > maxH {
		keep := max(1, maxH-2)
		hid := len(ls) - keep
		ls = append(ls[:keep], []cell{ce(fmt.Sprintf("  %d more lines; R shows them all", hid), sMuted)})
	}
	switch R := m.firstKey("request.answer"); {
	case approvalQs(m.chat.be, r): // own chats answer here; they have no web app (R3.U.4)
		ls = append(ls, []cell{ce("Press ", sMuted), ce(R, sFgB), ce(" to allow or deny.", sMuted)})
	case data.IsOwn(m.chat.be):
		ls = append(ls, []cell{ce("Press ", sMuted), ce(R, sFgB), ce(" to answer.", sMuted)})
	default:
		ls = append(ls, []cell{ce("Press ", sMuted), ce(R, sFgB), ce(" to answer here, ", sMuted), ce(m.firstKey("web.open"), sFgB), ce(" in T3.", sMuted)})
	}
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = cols(iw, false, false, l...)
	}
	return out
}

// pinRows is how many transcript rows the pin takes, its rule included, for a transcript box of height h.
func (m Model) pinRows(iw, h int) int {
	if n := len(m.pinLines(iw, m.pinMax(h))); n > 0 {
		return n + 1
	}
	return 0
}

// pinMax is half the transcript rows of a transcript box of height h.
func (m Model) pinMax(h int) int {
	extra := 0
	if m.liveShown() {
		extra = 1
	}
	return (h - 4 - extra) / 2
}
