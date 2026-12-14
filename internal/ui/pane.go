package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// boxRows is how many rows the draft needs at the box width (before the 3-row cap).
func boxRows(text string, width int) int {
	n := 0
	for _, l := range strings.Split(text, "\n") {
		n += max(1, (rlen(l)+max(1, width)-1)/max(1, width))
	}
	return n
}

func (m Model) boxHeight(cwid int) int {
	return min(3, boxRows(m.box.Value(), max(1, cwid-6))) + 2
}

// pane draws the chat area: a view (Git, Stats, Apps) under its tab row, or the chat pane, under the tab row while pinned.
func (m Model) pane(cwid, h int) []string {
	switch {
	case m.tab() != "chats":
		return m.viewPane(cwid, h)
	case m.views.TabBar:
		return append([]string{m.tabRow(cwid)}, m.chatPane(cwid, h-1)...)
	}
	return m.chatPane(cwid, h)
}

// chatPane draws the transcript (and the agent pane) over the message box.
func (m Model) chatPane(cwid, h int) []string {
	ih := m.boxHeight(cwid)
	top := h - ih
	split, tree := m.split(), m.treeOnly()
	aw, tw := 0, cwid
	if split {
		aw, _ = agentWidth(cwid, m.pct)
		tw = cwid - aw
	}
	menu := m.overlay == ovPicker && m.menu != nil
	if menu && !(m.menu.agents && split) {
		return m.menuBlock(cwid, h) // the menu takes the chat pane; the list it orders stays in view beside it
	}
	var upper []string
	switch {
	case menu: // agents in the split: the menu covers the transcript only, so the tree stays in view
		upper = m.menuBlock(tw, top)
	case !tree:
		upper = m.transcriptBox(tw, top)
	}
	if split || tree {
		aw2 := aw
		if tree {
			aw2 = cwid
		}
		ag := m.agentsPane(aw2, top)
		if tree {
			upper = ag
		} else {
			upper = hjoin(upper, ag)
		}
	}
	if f, ok := m.slashNow(); ok { // the / menu rises over the transcript from the box (DESIGN-slash §1)
		if b := m.slashBlock(f, tw, top); b != nil {
			upper = stamp(upper, b, 0, top-len(b))
		}
	}
	return append(upper, m.messageBox(cwid, ih)...)
}

func (m Model) messageBox(w, h int) []string {
	iw := w - 4
	var body []string
	switch {
	case m.chat != nil && m.chat.readOnly:
		body = []string{inset(cols(iw, false, false, ce("read-only: agent thread", sMuted)), w-2)}
	default:
		v := m.box
		v.SetWidth(iw)
		v.SetHeight(h - 2)
		for _, l := range strings.Split(v.View(), "\n") {
			body = append(body, inset(l, w-2))
		}
	}
	return box(w, h, "[5] Message", "", m.focus == pBox, body)
}

func age(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", max(0, int(d.Seconds())))
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

func (m Model) chatTitle() string {
	c := m.chat
	switch {
	case c == nil:
		return "Chat"
	case c.newChat:
		return "New chat in " + c.title
	case c.have && c.state.Thread.Title != "":
		return c.state.Thread.Title
	case c.title != "":
		return c.title
	}
	return "Chat"
}

func (m Model) headerLine(iw int) string {
	c := m.chat
	if c.newChat {
		prov, rest := m.newText()
		first := bfield{pr: 1, keep: true, segs: []seg{{t: "+ new chat", st: sFg}}}
		if c.wt != nil {
			first.segs, first.short = []seg{{t: "+ new chat in a worktree", st: sFg}}, first.segs
		}
		f := []bfield{
			first,
			{pr: 3, flex: true, segs: []seg{{t: prov, st: sFgB}, {t: " · " + rest, st: sMuted}}},
			{pr: 4, right: true, segs: []seg{{t: "M changes model", st: sMuted}}},
		}
		return renderBar(giveWay(f, iw, seg{t: "  "}), iw)
	}
	run := []seg{{t: gQueue + " loading", st: sMuted}}
	var quiet []seg
	var prov, model string
	if c.have {
		run, quiet = m.quietSegs(m.runSegs(threadStatus(c.state.Thread)))
		prov, model = c.state.Thread.Provider, c.state.Thread.Model
	}
	now := m.o.Now()
	right := bfield{pr: 4, right: true, segs: []seg{{t: "checked " + age(now.Sub(c.lastGood)) + " ago", st: sMuted}}, short: []seg{{t: age(now.Sub(c.lastGood)) + " ago", st: sMuted}}}
	if c.failed && c.have {
		d := age(now.Sub(c.lastGood))
		right = bfield{pr: 4, right: true, keep: true, segs: []seg{{t: "✕ not updated for " + d, st: sErr}}, short: []seg{{t: "✕ " + d, st: sErr}}}
	}
	if !c.have {
		right = bfield{}
	}
	ro := bfield{}
	if c.readOnly && m.parent == nil { // a --read-only start; an agent thread opened here says so in its box
		ro = bfield{pr: 2, keep: true, segs: []seg{{t: "read-only", st: sFgB}}}
	}
	badge := bfield{}
	if long, short, st, _ := m.ctlBadge(); long != "" { // R2.D Header badge: kept, after read-only
		badge = bfield{pr: 2, keep: true, segs: []seg{{t: long, st: st}}, short: []seg{{t: short, st: st}}}
	}
	f := []bfield{
		{pr: 1, keep: true, segs: run, short: quiet},
		ro,
		badge,
		m.wtTag(iw, segLen(run)), // before provider · model, so it gives way first (DESIGN-worktrees §1)
		{pr: 3, flex: true, segs: append([]seg{{t: prov, st: sFgB}}, seg{t: " · " + shortModel(model), st: sMuted})},
		right,
	}
	if !c.have {
		f[4].segs = nil
	}
	return renderBar(giveWay(f, iw, seg{t: "  "}), iw)
}

func (m Model) transcriptBox(w, h int) []string {
	iw := w - 4
	label := ""
	var body []string
	c := m.chat
	switch {
	case c == nil:
		body = append([]string{""}, msgLines(w-2, [2]interface{}{"No chat open.", sFgB}, [2]interface{}{m.noChatHint(), sMuted})...)
	default:
		body = append(body, inset(m.headerLine(iw), w-2))
		if m.liveShown() {
			body = append(body, inset(m.liveLine(iw), w-2))
		}
		for _, l := range m.headStrip(iw, h) {
			body = append(body, inset(l, w-2))
		}
		body = append(body, ruleMark)
		switch {
		case c.newChat && c.wt != nil:
			for _, l := range m.wtNewLines(iw) {
				body = append(body, inset(l, w-2))
			}
		case c.newChat:
			prov, rest := m.newText()
			txt := fmt.Sprintf("Type the first message and press enter. It starts a chat in %s with %s · %s.", c.project, prov, rest)
			for _, l := range wrap(txt, iw) {
				body = append(body, inset(cols(iw, false, false, ce(l, sMuted)), w-2))
			}
		case !c.have && c.failed:
			for _, l := range m.failLines(iw) {
				body = append(body, inset(l, w-2))
			}
		default:
			v := m.vp
			for _, l := range strings.Split(v.View(), "\n") {
				body = append(body, inset(l, w-2))
			}
			if pin := m.pinLines(iw, m.pinMax(h)); len(pin) > 0 {
				body = append(body, ruleMark)
				for _, l := range pin {
					body = append(body, inset(l, w-2))
				}
			}
		}
	}
	return box(w, h, "[4] "+m.chatTitle(), label, m.focus == pTranscript, body)
}

// headStrip is the chat header's full text under the header line while the transcript is focused; the transcript gives up the rows (7.22).
func (m Model) headStrip(iw, h int) []string {
	if m.focus != pTranscript || m.chat == nil {
		return nil
	}
	return m.fullStrip(iw, h-6, "")
}

func (m Model) failLines(iw int) []string {
	var out []string
	for _, p := range [][2]interface{}{{"Couldn't load this chat.", sErr}, {m.chat.failErr, sMuted}, {"Press r to try again.", sFg}} {
		for _, l := range wrap(p[0].(string), iw) {
			out = append(out, cols(iw, false, false, ce(l, p[1].(lipgloss.Style))))
		}
	}
	return out
}

func (m Model) transcriptLines(iw int) []string {
	ls, _, _ := m.transcript(iw)
	return ls
}

// transcript draws the earlier-messages line, the loaded messages each under its rule with the markers between them,
// the pending sends and the run notice (plan 3.4, S3; DESIGN 7.3, §7.24). It also says where each marker and message starts.
func (m Model) transcript(iw int) ([]string, []mkPos, map[string]int) {
	c := m.chat
	out := m.olderTop(iw)
	add := func(t string, st lipgloss.Style) {
		out = append(out, cols(iw, false, false, ce(t, st)))
	}
	msgs, mks := c.shown()
	var marks []mkPos
	starts := map[string]int{}
	now := m.o.Now()
	putMarks := func(before *data.Message) {
		for len(mks) > 0 && (before == nil || mks[0].At.Before(before.At)) {
			k := mks[0]
			mks = mks[1:]
			p := mkPos{key: markerKey(k), start: len(out), mk: k}
			ls := markerLines(k, iw)
			for _, l := range ls {
				if m.focus == pTranscript && p.key == m.mkSel {
					l = sSel.Render(padR(ansi.Strip(l), iw))
				}
				out = append(out, padR(l, iw))
			}
			p.n = len(ls)
			marks = append(marks, p)
		}
	}
	for i := range msgs {
		msg := &msgs[i]
		putMarks(msg)
		starts[msg.ID] = len(out)
		label, col := speaker(*msg, c.state)
		if l, cl, ok := m.ctlSpeaker(*msg); ok {
			label, col = l, cl
		}
		out = append(out, ruleLines(label, col, whenText(msg.At, now), iw)...)
		var next time.Time
		if i+1 < len(msgs) {
			next = msgs[i+1].At
		}
		body, ok := speakerBody(*msg)
		if !ok {
			out = append(out, m.ctlLines(msg.At, next, iw)...)
			continue
		}
		for _, l := range renderMarkdown(body, iw-2, lipgloss.HasDarkBackground()) {
			l = ansi.Truncate("  "+l, iw, "") // renderMarkdown keeps the width; this guard only
			out = append(out, l+strings.Repeat(" ", iw-lipgloss.Width(l)))
		}
		out = append(out, m.ctlLines(msg.At, next, iw)...) // switch notices and Guard blocks (R2.D)
	}
	putMarks(nil)
	for _, p := range c.pending {
		g, word, st := gQueue, "sent", sMuted
		switch {
		case p.sending:
			word = "sending…"
		case p.delivery == "queued":
			word, st = "queued", sWarn
		}
		line := cols(iw, false, false, ce(g+" "+word, st), ce(map[bool]string{true: "  sends when this run ends"}[word == "queued"], sMuted))
		out = append(out, line)
		for _, l := range wrap(caretText(p.text), iw-2) {
			add("  "+l, sMuted)
		}
	}
	if c.have {
		if ns := append(m.runNotice(c.state.Thread, c.be, iw), m.ctlNotices()...); len(ns) > 0 {
			out = append(out, "")
			for _, n := range ns {
				for _, l := range wrap(n.t, iw) {
					add(l, n.st)
				}
			}
		}
	}
	for i, l := range out {
		if l == "" {
			out[i] = strings.Repeat(" ", iw)
		}
	}
	return out, marks, starts
}

// noChatHint is the chat pane's second line with no chat open; an own machine says when n can't start one, or names the first chat.
func (m Model) noChatHint() string {
	if b := m.rowBackend(m.sm); b != nil && runnerDown(b) {
		return "New chats can start once the runner is up again."
	}
	if p := m.loadedProj; p != nil && m.loadedBE != nil && data.IsOwn(m.loadedBE) && len(m.threads) == 0 {
		return "Press " + m.firstKey("chat.new") + " to start the first chat in " + p.Title + "."
	}
	return "Pick a chat on the left with enter, or press n for a new chat."
}

// runNotice is the line after the last message (DESIGN 7.3 run notice); own chats get R3.D's own-runner lines, no w (no web app).
func (m Model) runNotice(t data.Thread, be data.Backend, iw int) []seg {
	_, canAnswer := be.(data.RequestReader)
	own := data.IsOwn(be)
	_, stopper := be.(data.RunStopper)
	switch {
	case m.pinShown(): // the pinned request says it
	case data.IsWaiting(t) && own:
		return []seg{{"◆ Waiting for your answer. Press " + m.firstKey("request.answer") + " to answer here.", sWarn, false}}
	case data.IsWaiting(t) && canAnswer && m.parent == nil:
		return []seg{{"◆ Waiting for your answer. Press " + m.firstKey("request.answer") + " to answer here, or " + m.firstKey("web.open") + " to answer in the web app or on your phone.", sWarn, false}}
	case data.IsWaiting(t):
		return []seg{{"◆ Waiting for your answer. Press w to answer in the web app or on your phone.", sWarn, false}}
	case t.Status == "failed" && own && t.End.Reason == "child_exit":
		why := fmt.Sprintf("It exited with code %d.", t.End.ExitCode)
		if t.End.Signal != "" {
			why = "It was stopped by signal " + oneLine(t.End.Signal) + "."
		}
		if s := oneLine(t.End.LastStderr); s != "" {
			why += " Its last line: " + s
		}
		return []seg{{"✕ " + oneLine(t.Provider) + " stopped before finishing this run.", sErr, false}, {cut(why, iw), sMuted, false}, {"Send a message to try again.", sFg, false}}
	case t.Status == "failed" && own && oneLine(t.End.LastStderr) != "": // serve keeps the run's error text (QA R3-Q1 r1 #4)
		return []seg{{"✕ This run failed.", sErr, false}, {cut(oneLine(t.End.LastStderr), iw), sMuted, false}, {"Send a message to try again.", sFg, false}}
	case t.Status == "failed" && own:
		return []seg{{"✕ This run failed. Send a message to try again.", sErr, false}}
	case t.Status == "failed":
		return []seg{{"✕ This run failed. Press w to see why in the web app, or send a message to try again.", sErr, false}}
	case t.Status == "interrupted" && own && t.End.Reason == "restart":
		return []seg{{"∥ This run stopped when tec-h's runner restarted. Send a message to continue.", sWarn, false}}
	case t.Status == "interrupted" && own && t.End.Reason == "no_resume":
		a := oneLine(t.Provider)
		return []seg{{"∥ This run stopped when tec-h's runner restarted, and " + a + " can't pick a chat up again. The messages above stay here; your next message starts a new " + a + " session without them.", sWarn, false}}
	case t.Status == "interrupted":
		return []seg{{"∥ This run was stopped before it finished. Send a message to continue.", sWarn, false}}
	case m.quietMin() > 0:
		n := fmt.Sprintf("No output for %d min. Long commands can be quiet, so tec-h lets the run go on.", m.quietMin())
		if stopper {
			n += " Press " + m.firstKey("run.stop") + " to stop it."
		}
		return []seg{{n, sWarn, false}}
	}
	return nil
}

// quietMin is how long the open chat's running run has been silent, in whole minutes; 0 when it is not quiet (own chats only).
func (m Model) quietMin() int {
	c := m.chat
	if c == nil || c.newChat || !c.have || !c.haveLive || c.state.Thread.Status != "running" {
		return 0
	}
	return int(c.live.Quiet / time.Minute)
}

// quietSegs append the quiet run's field to the run state: long in the header, short where the status bar gives way.
func (m Model) quietSegs(run []seg) (long, short []seg) {
	n := m.quietMin()
	if n == 0 {
		return run, nil
	}
	long = append(run[:len(run):len(run)], seg{t: fmt.Sprintf("  no output for %d min", n), st: sWarn})
	short = append(run[:len(run):len(run)], seg{t: fmt.Sprintf("  quiet %d min", n), st: sWarn})
	return long, short
}

// ---- agent pane ----

func (m Model) treeAt() time.Time { return m.treeStamp }

func (m Model) agentsMessage() ([][2]interface{}, bool) {
	be := m.chatBackend()
	switch {
	case m.agentsErr != "":
		label := ""
		if be != nil {
			label = be.Machine().Label
		}
		msg := [][2]interface{}{{"Agent tree unavailable.", sErr}, {m.agentsErr, sMuted}}
		if strings.Contains(m.agentsErr, "unknown verb") {
			msg = [][2]interface{}{{"Agent tree unavailable.", sErr}, {label + " answered: unknown verb agents", sMuted},
				{label + " runs an older tec-h. Install the new one there; this pane tries again every 10 s.", sFg}}
		}
		return msg, true
	case m.agentsLoad && !m.hasTree:
		return [][2]interface{}{{m.spinnerLine() + " Loading agents…", sMuted}}, true
	case m.hasTree && len(m.tree.Agents) == 0:
		return [][2]interface{}{{"No agents in this chat yet.", sFg}, {"Agents it starts show here as a tree.", sMuted}}, true
	}
	return nil, false
}

func (m Model) agentsPane(w, h int) []string {
	cwid := w - 4
	title := "[a] Agents"
	focus := m.focus == pAgents
	if msg, ok := m.agentsMessage(); ok {
		if m.hasTree && len(m.tree.Agents) == 0 {
			title = "[a] Agents"
		}
		return box(w, h, title, "", focus, append([]string{}, msgLines(w-2, msg...)...))
	}
	all := m.tree.Agents
	run := 0
	for _, a := range all {
		if a.Status == "running" {
			run++
		}
	}
	title += fmt.Sprintf("  %d", len(all))
	if run > 0 {
		title += fmt.Sprintf(", %d running", run)
	}
	var strip []string
	if focus {
		strip = m.fullStrip(cwid, h-6, ": enter opens the chat")
	}
	detail := max(2, len(strip)) // the strip takes the detail area's place and the tree gives up the rows (7.22)
	rowsH := max(1, h-4-detail)
	text := filterText(m.agents)
	var body []string
	if m.agents.FilterState() != list.Unfiltered {
		body = append(body, inset(sFgB.Render("/ ")+fit(m.agents.FilterInput.View(), cwid-2), w-2))
		rowsH = max(1, rowsH-1)
	}
	shown := len(m.agents.VisibleItems())
	label := ordLabel(m.ordAgents, true, text, shown, len(all), rowsH, 0, false, w-6)
	flat := m.agentsFlat()
	wide, mcol := agentCols(cwid, m.views.Live)
	hdr := []cell{cw("", sMuted, 2), cw("", sMuted, 4), cs("task, role", sMuted)}
	if wide {
		hdr[0] = cw("status", sMuted, 14)
	}
	if flat {
		hdr[1] = cw("", sMuted, 0)
	}
	if mcol {
		hdr = append(hdr, cw(" model", sMuted, 11))
	}
	if m.views.Live {
		if cwid >= 56 {
			hdr = append(hdr, cw(" last", sMuted, 5).right())
		}
		hdr = append(hdr, cw(" ctx", sMuted, 5).right(), cw(" mem", sMuted, 5).right())
	}
	hdr = append(hdr, cw(" work", sMuted, 5).right(), cw(" ETA", sMuted, 11).right())
	if m.views.StatsRows {
		hdr = append(hdr, cw("tokens", sMuted, 7).right())
	}
	body = append(body, inset(cols(cwid, false, false, hdr...), w-2))
	if shown == 0 {
		lines := msgLines(w-2, emptyLines("agents", m.ordAgents, text)...)
		body = append(body, lines...)
		for range max(0, rowsH-len(lines)) {
			body = append(body, "")
		}
		return box(w, h, title, label, focus, append(body, ruleMark))
	}
	body = append(body, m.drawList(lAgents, m.agents, focus, w-2, rowsH)...)
	body = append(body, ruleMark)
	sel, ok := m.selectedAgent()
	if !ok {
		sel = all[0]
	}
	if len(strip) > 0 {
		for _, l := range strip {
			body = append(body, inset(l, w-2))
		}
		return box(w, h, title, label, focus, body)
	}
	long, _ := m.delegate(focus).agentWait(sel)
	overTxt := ""
	if cl, has := m.agentGuardLoad(sel.ThreadID); has && cl.Over {
		_, arss := m.agentGuardMap()
		rssSuf := ""
		if arss || cl.RSSOnly {
			rssSuf = " RSS"
		}
		overTxt = fmt.Sprintf("  %s%s over %d", fmtGB(cl.MemBytes), rssSuf, m.guardLimitGB())
	}
	body = append(body, inset(agentDetail1(sel, cwid), w-2), inset(agentDetail2(sel, cwid, long, m.views.Live, overTxt), w-2))
	return box(w, h, title, label, focus, body)
}

func agentDetail1(a data.Agent, cwid int) string {
	var cs []cell
	if a.BoardID != "" {
		cs = []cell{ce(a.BoardID, sFgB)}
		if a.Role != "" {
			cs = append(cs, ce(" "+a.Role, sMuted))
		}
		cs = append(cs, ce("  "+firstNonEmpty(a.Goal, a.Title), sFg))
	} else {
		cs = []cell{ce(a.Title, sFgB)}
		if a.Goal != "" {
			cs = append(cs, ce("  "+a.Goal, sFg))
		}
	}
	return fitCells(cwid, cs)
}

// agentDetail2 is the status line under the tree: with waiting details, what the agent waits on; with live info, its tool for its progress.
func agentDetail2(a data.Agent, cwid int, wait string, live bool, overTxt string) string {
	g, word, st := agentStatus(a.Status)
	cs := []cell{ce(g+" "+word, st)}
	if overTxt != "" {
		cs = append(cs, ce(overTxt, sErr))
	}
	if wait != "" {
		cs = append(cs, ce("  "+wait, sWarn))
	}
	cs = append(cs, ce("  "+a.Provider+" · "+shortModel(a.Model), sMuted))
	switch {
	case a.Status != "running":
	case live && a.Live.Tool != "":
		cs = append(cs, ce("  "+a.Live.Tool, sFg))
	case a.Progress != "":
		cs = append(cs, ce("  "+a.Progress, sFg))
	}
	return fitCells(cwid, cs)
}

// fitCells draws cells one after another, cutting the one that does not fit with … and dropping the rest.
func fitCells(w int, cs []cell) string {
	var out []cell
	left := w
	for _, c := range cs {
		if left <= 0 {
			break
		}
		t := clean1(c.t)
		if rlen(t) > left {
			t = cut(t, left)
		}
		out = append(out, ce(t, c.st))
		left -= rlen(t)
	}
	return cols(w, false, false, out...)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
