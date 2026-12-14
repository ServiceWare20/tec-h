package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
	"github.com/ServiceWare20/tec-h/internal/keys"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
)

type bootMsg struct{}

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.arm(tkChat, m.chatInterval()), m.arm(tkSide, interval(m.sideBackend(), 15*time.Second, 30*time.Second)),
		m.arm(tkAgents, interval(m.chatBackend(), 5*time.Second, 10*time.Second)), m.arm(tkSecond, time.Second),
		m.arm(tkGuard, guardInterval), m.spin.Tick,
		func() tea.Msg { return bootMsg{} })
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		was := m.w < 80
		m.w, m.h = max(msg.Width, 1), max(msg.Height, 1)
		if was != (m.w < 80) {
			m.swapped = false // crossing 80 columns: below it the sidebar is hidden, from it the user's choice returns
		}
		m.keepFocusShown()
	case tea.KeyMsg:
		if m.overlay == ovHelp && m.ke.mode != edIdle { // the recorder and the clash panel see the key before any action
			cmd = m.editKey(msg)
		} else {
			cmd = m.onKey(msg)
		}
	case ghosttyMsg:
		m.ke.g, m.ke.gState = msg.g, ghDone
	case listMsg:
		l := m.listFor(msg.id)
		var c tea.Cmd
		*l, c = l.Update(msg.msg)
		cmd = tag(msg.id, c)
		if msg.id == lPicker && m.menu == nil {
			m.syncLevel() // a search result moves the cursor model
		}
	case spinner.TickMsg:
		if m.loadingAny() || m.motionDue() {
			m.spin, _ = m.spin.Update(msg)
			m.ticks++
			id := m.spin.ID()
			cmd = m.o.Tick(m.spin.Spinner.FPS, func(t time.Time) tea.Msg { return spinner.TickMsg{Time: t, ID: id} })
		} else {
			m.spinning = false
		}
	case bootMsg:
		cmd = tea.Batch(m.pump(), m.probeRemotes(), m.startGuardPoll())
		if m.stateBad {
			cmd = tea.Batch(cmd, m.flash("state.json unreadable, using default order and pane width", false))
		}
		if n := len(m.o.Problems); n > 0 {
			cmd = tea.Batch(cmd, m.flash("keys file: "+problems(n)+", ? to see", false))
		}
	case tickMsg:
		if msg.kind != tkChat || msg.gen == m.chatGen {
			cmd = m.onTick(msg.kind)
		}
	case expireMsg:
		if msg.gen == m.statusGen {
			m.statusMsg = ""
		}
	case noteMsg:
		cmd = m.flash(msg.text, msg.err)
	case paneMsg:
		if msg.id != "" {
			m.lastPane = msg.id
		}
		cmd = m.flash(msg.said, false)
	case restartMsg:
		if m.overlay != ovPlace || m.place == nil || m.place != msg.p || !m.place.offer {
			break
		}
		m.place.asking = false
		if msg.err != nil {
			cmd = m.flash(msg.err.Error(), true)
		} else {
			m.execArgv = msg.argv
			cmd = tea.Quit
		}
	case usageMsg:
		cmd = m.onUsage(msg)
	case projectsMsg:
		cmd = m.onProjects(msg)
	case threadsMsg:
		cmd = m.onThreads(msg)
	case showMsg:
		cmd = tea.Batch(m.onShow(msg), m.fastPoll())
	case sendMsg:
		cmd = m.onSend(msg) // its show follows at once, and that result re-arms the poll
	case startMsg:
		cmd = m.onStart(msg)
	case wtRemovedMsg:
		cmd = m.onWtRemoved(msg)
	case olderMsg:
		cmd = m.onOlder(msg)
	case slashMsg:
		m.onSlash(msg)
	case modelsMsg:
		cmd = m.onModels(msg)
	case starMsg:
		cmd = m.onStar(msg)
	case agentsMsg:
		cmd = m.onAgents(msg)
	case reqsMsg:
		cmd = m.onReqs(msg)
	case liveMsg:
		cmd = m.onLive(msg)
	case answerMsg:
		cmd = m.onAnswer(msg)
	case signInMsg:
		cmd = m.onSignIn(msg)
	case guardMsg:
		cmd = m.onGuard(msg)
	case guardStopMsg:
		cmd = m.onGuardStop(msg)
	case ctlMsg:
		cmd = m.onCtl(msg)
	case ctlSaveMsg:
		cmd = m.onCtlSave(msg)
	case modeCandsMsg:
		m.onModeCands(msg)
	case fbCheckMsg:
		m.ctl.check = msg
	case kitMsg:
		cmd = m.onKit(msg)
	case flashMsg:
		cmd = m.flash(msg.text, msg.err)
	case gitMsg:
		cmd = m.onGit(msg)
	case prsMsg:
		cmd = m.onPRs(msg)
	case detailMsg:
		cmd = m.onDetail(msg)
	case statsMsg:
		cmd = m.onStats(msg)
	case agStatsMsg:
		cmd = m.onAgStats(msg)
	case appsMsg:
		cmd = m.onApps(msg)
	case settleMsg:
		cmd = m.onSettle(msg)
	case slideMsg:
		cmd = m.onSlide(msg)
	}
	m.relayout()
	m.ansFollow()
	if m.views.Motion && !m.spinning {
		// render once to record the list windows this frame shows, so a row scrolled into view starts the tick on this key;
		// a timer tick changes no row (its fetches answer later), so the last frame's windows stand (D6)
		if _, tick := msg.(tickMsg); !tick {
			m.View()
		}
		if m.motionDue() { // a row started working or waiting, came into view, or motion was turned on
			cmd = tea.Batch(cmd, m.startSpin())
		}
	}
	return m, cmd
}

func (m Model) loadingAny() bool {
	return m.loadingAnyProjects() || m.agentsLoad && !m.hasTree || m.usageLoading() || m.ans != nil && m.ans.busy() || m.gk != nil && m.gk.st == gkStopping ||
		m.chat != nil && m.chat.olderSt == olderLoading || m.viewLoading() || m.slashBusy()
}

func (m *Model) startSpin() tea.Cmd {
	if m.spinning {
		return nil
	}
	m.spinning = true
	return m.spin.Tick
}

// flash shows a status message for 4 seconds or until the next key; short is what the status bar shows when it does not fit.
func (m *Model) flash(text string, isErr bool, short ...string) tea.Cmd {
	m.statusMsg, m.statusErr, m.statusShort = text, isErr, strings.Join(short, "")
	m.statusGen++
	gen := m.statusGen
	return m.o.Tick(4*time.Second, func(time.Time) tea.Msg { return expireMsg{gen} })
}

func (m *Model) onTick(kind int) tea.Cmd {
	var next tea.Cmd
	switch kind {
	case tkChat:
		if c := m.chat; c != nil && !c.newChat && c.be != nil {
			m.showDue = true // a busy machine runs it when its call ends (pump on every result), still one call at a time
		}
		if a := m.ans; a != nil { // so a request answered in T3 closes the panel
			m.reqDue[a.th.ID] = a.be
		}
		next = m.armChat(m.chatInterval())
	case tkSide:
		if lb := m.loadedBE; m.loadedProj != nil && lb != nil && !m.busy[label(lb)] {
			m.threadsDue = true
		}
		if m.tab() == "stats" { // running chats' numbers move (4.3.c)
			for _, k := range m.statsKeys() {
				if r := m.statsRes(k); !r.busy {
					r.due = true
				}
			}
		}
		next = m.arm(tkSide, interval(m.sideBackend(), 15*time.Second, 30*time.Second))
	case tkAgents:
		if c := m.rootChat(); m.paneOpen && c != nil && c.be != nil && !m.busy[label(c.be)] {
			m.agentsDue = true
		}
		next = m.arm(tkAgents, interval(m.chatBackend(), 5*time.Second, 10*time.Second))
	case tkSecond:
		return m.arm(tkSecond, time.Second)
	case tkGuard:
		m.guardTicks++
		return tea.Batch(m.arm(tkGuard, guardInterval), m.startGuardPoll(), m.startCtlPoll())
	}
	return tea.Batch(next, m.pump())
}

// ---- results ----

func (m *Model) onProjects(r projectsMsg) tea.Cmd {
	m.busy[r.label] = false
	delete(m.connecting, r.label)
	m.projLoad[r.label] = false
	if r.err != nil {
		m.projErrs[r.label] = oneLine(r.err.Error())
		m.noT3Data = noT3Data(m.o.Home)
		delete(m.projs, r.label) // D4: an unreachable machine's projects leave the list
	} else {
		for i := range r.ps {
			r.ps[i].Title, r.ps[i].Path = oneLine(r.ps[i].Title), oneLine(r.ps[i].Path)
		}
		m.projErrs[r.label], m.projs[r.label] = "", r.ps
	}
	return tea.Batch(m.rebuildProjects(), m.pump())
}

// rebuildProjects lists the listed machines' projects in machine order (D2), keeps the selected row,
// and loads the first row once the first machine in order has answered.
func (m *Model) rebuildProjects() tea.Cmd {
	var items []list.Item
	ls := m.listed()
	for _, b := range ls {
		for _, p := range m.projs[label(b)] {
			items = append(items, projItem{p, b})
		}
	}
	sel, had := m.proj.SelectedItem().(projItem)
	cmd := m.proj.SetItems(items)
	for i, it := range items {
		if pi := it.(projItem); had && m.proj.FilterState() == list.Unfiltered && pi.p.ID == sel.p.ID && label(pi.be) == label(sel.be) {
			m.proj.Select(i)
		}
	}
	if m.loadedProj == nil && len(ls) > 0 && !m.projLoad[label(ls[0])] && len(items) > 0 {
		first := items[0].(projItem)
		m.loadedProj, m.loadedBE = &first.p, first.be
		m.threadsDue = true
	}
	return tag(lProj, cmd)
}

func (m *Model) onThreads(r threadsMsg) tea.Cmd {
	m.busy[r.label] = false
	if r.label == label(m.loadedBE) && m.loadedProj != nil && m.loadedProj.Path == r.project {
		if r.err != nil {
			m.threadsErr = oneLine(r.err.Error())
		} else {
			for i := range r.ts {
				cleanThread(&r.ts[i])
			}
			m.threadsErr, m.threads = "", r.ts
			m.noteWaits()
			return tea.Batch(m.rebuildChats(), m.pump())
		}
	}
	return m.pump()
}

// rebuildChats refreshes the chat rows in the chosen order and Show, and keeps the selected chat selected.
func (m *Model) rebuildChats() tea.Cmd {
	sel := m.selectID
	if it, ok := m.chats.SelectedItem().(chatItem); ok && sel == "" {
		sel = it.t.ID
	}
	items, _ := orderedThreads(m.threads, m.showSettled, m.ordChats)
	cmd := setRows(&m.chats, items)
	for i, it := range m.chats.VisibleItems() {
		if it.(chatItem).t.ID == sel {
			m.chats.Select(i)
			m.selectID = ""
		}
	}
	return tag(lChats, cmd)
}

func (m *Model) onModels(r modelsMsg) tea.Cmd {
	m.busy[r.label] = false
	mm := m.models[r.label]
	if r.err != nil {
		if !mm.have {
			mm.err = oneLine(r.err.Error())
		}
		m.models[r.label] = mm
		return m.pump()
	}
	cat := r.cat
	for i := range cat.Providers { // names come from another machine's files: one clean line each
		p := &cat.Providers[i]
		p.ID, p.Name = oneLine(p.ID), oneLine(p.Name)
		for j := range p.Models {
			cm := &p.Models[j]
			cm.Slug, cm.Name = oneLine(cm.Slug), oneLine(cm.Name)
			for k := range cm.Levels {
				cm.Levels[k].ID, cm.Levels[k].Label = oneLine(cm.Levels[k].ID), oneLine(cm.Levels[k].Label)
			}
		}
	}
	for i := range cat.Favorites {
		cat.Favorites[i].Provider, cat.Favorites[i].Model = oneLine(cat.Favorites[i].Provider), oneLine(cat.Favorites[i].Model)
	}
	mm.cat, mm.have, mm.err = cat, true, ""
	if !mm.pick.picked {
		mm.pick = launch{c: cat.Default}
	}
	m.models[r.label] = mm
	var cmd tea.Cmd
	if m.overlay == ovPicker && m.menu == nil && m.pk.label == r.label {
		sel := ""
		if it, ok := m.pickCur(); ok {
			sel = choiceKey(it.c)
		}
		cmd = m.fillPicker(sel)
	}
	return tea.Batch(cmd, m.pump())
}

func (m *Model) onAgents(r agentsMsg) tea.Cmd {
	m.busy[r.label] = false
	if c := m.rootChat(); c != nil && c.id == r.id && m.paneOpen {
		m.agentsLoad = false
		if r.err != nil {
			m.agentsErr, m.hasTree = oneLine(r.err.Error()), false
		} else {
			for i := range r.tree.Agents {
				a := &r.tree.Agents[i]
				a.Title, a.Goal, a.Progress, a.Role, a.BoardID = oneLine(a.Title), oneLine(a.Goal), oneLine(a.Progress), oneLine(a.Role), oneLine(a.BoardID)
				a.Provider, a.Model, a.Status = oneLine(a.Provider), oneLine(a.Model), oneLine(a.Status)
				a.Live.Tool = toolText(a.Live.Tool)
			}
			m.agentsErr, m.tree, m.hasTree, m.treeStamp = "", r.tree, true, m.o.Now()
			m.noteWaits()
			return tea.Batch(m.syncAgents(), m.pump())
		}
	}
	return m.pump()
}

// onShow applies a Show result to the open chat and settles the pending sends (plan 3.4).
func (m *Model) onShow(r showMsg) tea.Cmd {
	m.busy[r.label] = false
	c := m.chat
	if c == nil || c.id != r.id || label(c.be) != r.label {
		return m.pump()
	}
	if r.err != nil {
		c.failed, c.failErr = true, oneLine(r.err.Error())
		return m.pump()
	}
	c.failed = false
	c.rev++
	cleanThread(&r.st.Thread)
	if (len(c.older) > 0 || c.olderSt == olderStart) && len(r.st.Messages) > 0 { // a poll replaces only the window: what left it joins the older pages
		first := r.st.Messages[0]
		all := append(append([]data.Message(nil), c.older...), c.state.Messages...)
		for i, x := range all {
			if x.ID == first.ID {
				c.older = all[:i]
				break
			}
		}
		for _, k := range c.state.Markers {
			if k.At.Before(first.At) {
				c.olderMk = append(c.olderMk, k)
			}
		}
	}
	var note tea.Cmd
	if n := r.st.SentNote; n != "" && m.sentNoted[r.label] != n {
		if m.sentNoted == nil {
			m.sentNoted = map[string]string{}
		}
		m.sentNoted[r.label] = n
		note = m.flash(n, false)
	}
	c.state, c.have, c.lastGood = r.st, true, m.o.Now()
	m.wtFill(c)
	if c.title == "" {
		c.title = r.st.Thread.Title
	}
	kept := c.pending[:0]
	for _, p := range c.pending {
		// its own message in any window settles it; an idle chat counts only in a Show requested after Send returned
		if !p.sending && (p.runID != "" && hasRun(r.st.Messages, p.runID) || r.seq > p.retSeq && r.st.Thread.ActiveRunID == "") {
			continue
		}
		kept = append(kept, p)
	}
	c.pending = kept
	var rebuild tea.Cmd
	if m.loadedBE != nil && label(m.loadedBE) == r.label {
		// the open chat's row takes Show's fresher waiting state; other rows wait for the list poll (0.2.a0)
		for i := range m.threads {
			if t := &m.threads[i]; t.ID == r.id && (t.Status != r.st.Thread.Status || t.PendingRequests != r.st.Thread.PendingRequests) {
				t.Status, t.PendingRequests = r.st.Thread.Status, r.st.Thread.PendingRequests
				rebuild = m.rebuildChats()
			}
		}
	}
	m.noteWaits()
	m.liveDue = m.liveDue || m.liveWanted()
	return tea.Batch(rebuild, note, m.pump())
}

type olderMsg struct {
	label string
	c     *chat
	msgs  []data.Message
	more  bool
	mks   []data.Marker
	err   error
}

// loadOlder asks for the page before the first loaded message (§7.24); nothing when the start is shown or a load runs.
func (m *Model) loadOlder() tea.Cmd {
	c := m.chat
	if c == nil || !c.have || c.newChat || c.olderSt == olderLoading || c.olderSt == olderOld || c.atStart() || c.oldFormat() {
		return nil
	}
	if _, ok := c.be.(data.OlderReader); !ok {
		return nil
	}
	c.olderSt, c.olderErr, m.olderDue = olderLoading, "", true
	c.rev++
	return tea.Batch(m.pump(), m.startSpin())
}

func (m *Model) onOlder(r olderMsg) tea.Cmd {
	m.busy[r.label] = false
	c := r.c
	c.rev++
	switch {
	case errors.Is(r.err, data.ErrOldRemote):
		c.olderSt = olderOld
	case r.err != nil:
		c.olderSt, c.olderErr = olderFailed, oneLine(r.err.Error())
	default:
		if msgs, _ := c.shown(); len(msgs) > 0 && m.chat == c {
			m.anchor = msgs[0].ID
		}
		c.older = append(append([]data.Message(nil), r.msgs...), c.older...)
		c.olderMk = append(c.olderMk, r.mks...)
		c.olderSt = olderIdle
		if !r.more {
			c.olderSt = olderStart
		}
	}
	return m.pump()
}

func hasRun(ms []data.Message, run string) bool {
	for _, x := range ms {
		if x.RunID == run {
			return true
		}
	}
	return false
}

func (m *Model) onSend(r sendMsg) tea.Cmd {
	m.sendBusy = false
	c := r.c
	c.rev++
	remove := func() {
		for i, p := range c.pending {
			if p == r.p {
				c.pending = append(c.pending[:i], c.pending[i+1:]...)
				return
			}
		}
	}
	if r.err != nil {
		remove()
		c.sendErr = "Couldn't send: " + oneLine(r.err.Error())
		c.draft = r.p.text
		if m.chat == c { // otherwise the text waits until the chat is back (see restoreDraft)
			return m.restoreDraft()
		}
		return m.flash(c.sendErr, true)
	}
	if r.res.RunID == "" {
		remove()
	} else {
		r.p.sending, r.p.runID, r.p.delivery, r.p.retSeq = false, r.res.RunID, r.res.Delivery, m.reqSeq
	}
	if m.chat == c {
		m.showDue = true
	}
	if r.res.Note != "" {
		return tea.Batch(m.flash(r.res.Note, false), m.pump())
	}
	return m.pump()
}

// restoreDraft puts a failed send's text back in the box and shows its error.
func (m *Model) restoreDraft() tea.Cmd {
	c := m.chat
	if c == nil || c.draft == "" {
		return nil
	}
	msg := c.sendErr
	if strings.TrimSpace(m.box.Value()) == "" { // never overwrite what the user has typed since
		m.box.SetValue(c.draft)
		c.draft = ""
	}
	c.sendErr = ""
	return m.flash(msg, true)
}

func oneLine(s string) string { return strings.Join(strings.Fields(clean1(s)), " ") }

func (m *Model) onStart(r startMsg) tea.Cmd {
	m.sendBusy = false
	if m.chat != r.c {
		return nil
	}
	if r.err != nil {
		m.box.SetValue(r.text)
		if r.c.wt != nil {
			m.wtRefused(r.c, oneLine(r.err.Error()))
		}
		if msg := oneLine(r.err.Error()); strings.HasPrefix(msg, "Can't start: ") { // already a whole sentence (own.ErrUnsupportedVersion, 1F.5a)
			return m.flash(msg, true)
		}
		return m.flash("Couldn't start the chat: "+oneLine(r.err.Error()), true)
	}
	c := r.c
	c.newChat, c.id, c.title, c.wt = false, r.id, "", nil
	m.showDue, m.threadsDue = true, true
	if m.loadedProj != nil && m.loadedProj.Path == c.project {
		m.selectID = r.id
	}
	if r.note != "" {
		return tea.Batch(m.flash(r.note, false), m.pump())
	}
	return m.pump()
}

// ---- keys ----

func scopeHit(a Action, sc keys.Scope) bool {
	for _, s := range a.Scopes {
		if keys.Overlaps(s, sc) {
			return true
		}
	}
	return false
}

func (m *Model) onKey(k tea.KeyMsg) tea.Cmd {
	before := m.box.Value()
	if cmd, ok := m.slashKey(k); ok { // the / menu's keys come first while it is open
		return tea.Batch(cmd, m.slashAfter(before))
	}
	return tea.Batch(m.onKeyRun(k), m.slashAfter(before))
}

func (m *Model) onKeyRun(k tea.KeyMsg) tea.Cmd {
	if m.full { // the strip closes on any selection move or focus change (7.22)
		was := m.fullSel()
		defer func() {
			if m.fullSel() != was {
				m.full = false
			}
		}()
	}
	m.statusMsg = ""
	sc := m.scope()
	for _, a := range actions { // a view's own action shadows a browse/any one on the same key (keys.Shadows)
		for _, s := range a.Scopes {
			if s == sc && keys.Shadows(s, keys.Scope{Mode: "browse", Panel: "any"}) && key.Matches(k, m.acts[a.ID]) {
				cmd, _ := m.run(a.ID)
				return cmd
			}
		}
	}
	for _, a := range actions {
		if scopeHit(a, sc) && key.Matches(k, m.acts[a.ID]) {
			if a.ID == "picker.favorite" { // which of its keys says which row
				if m.overlay == ovPicker && m.menu == nil && m.vw.cpick == nil && !m.pk.confirm {
					for i, x := range m.acts[a.ID].Keys() {
						if x == k.String() {
							m.pickFavorite(i + 1)
						}
					}
				}
				return nil
			}
			cmd, _ := m.run(a.ID)
			return cmd
		}
	}
	return m.toComponent(k, sc)
}

// toComponent hands a key no action took to the focused component.
func (m *Model) toComponent(k tea.KeyMsg, sc keys.Scope) tea.Cmd {
	var c tea.Cmd
	upd := func(id int) tea.Cmd {
		l := m.listFor(id)
		if h := m.drawn[id]; h > 0 {
			l.SetHeight(h) // height only: the stored width also sizes the filter input, which the panels draw themselves
		}
		var cmd tea.Cmd
		*l, cmd = l.Update(k)
		return tag(id, cmd)
	}
	switch {
	case m.overlay == ovAnswer:
		return m.ansKey(k)
	case m.overlay == ovUsage:
		m.usageKey(k)
	case m.overlay == ovPlace:
		m.placeKey(k)
	case m.overlay == ovGuard:
		m.guardKey(k)
	case m.overlay == ovWorktree:
		m.wtBoxKey(k)
	case m.overlay == ovCtl:
		return m.ctlKey(k)
	case m.overlay == ovSpinner:
		m.spinKey(k)
	case sc.Mode == "typing" && sc.Panel == "box":
		m.box, c = m.box.Update(k)
	case sc.Panel == "branch":
		m.chat.wt.in, c = m.chat.wt.in.Update(k)
	case sc.Panel == "palette":
		return upd(lPalette)
	case m.overlay == ovPicker && m.menu != nil:
		switch k.String() {
		case "up", "k":
			m.menuMove(-1)
		case "down", "j":
			m.menuMove(1)
		}
	case m.overlay == ovPicker && m.vw.cpick != nil:
		p := m.vw.cpick
		switch k.String() {
		case "up", "k":
			p.cur = max(0, p.cur-1)
		case "down", "j":
			p.cur = min(len(p.links)-1, p.cur+1)
		}
	case m.overlay == ovPicker:
		if m.pk.confirm {
			return nil
		}
		return m.pickKey(k, upd)
	case sc.Mode == "overlay" && sc.Panel == "help":
		return m.helpNav(k)
	case m.focus == pView:
		return m.viewKey(k, upd)
	case m.focus == pProjects:
		return upd(lProj)
	case m.focus == pChats:
		if keepEmptyFilter(&m.chats, k) {
			return m.noteFilter(lChats)
		}
		return tea.Batch(upd(lChats), m.noteFilter(lChats))
	case m.focus == pAgents:
		was := m.agents.Items()
		if keepEmptyFilter(&m.agents, k) {
			return m.noteFilter(lAgents)
		}
		c = upd(lAgents)
		if len(was) > 0 && was[0].(agentItem).flat != m.agentsFlat() { // "/" or clearing it turns the tree flat or back
			c = tea.Batch(c, m.syncAgents())
		}
		m.noteAgentSel()
		c = tea.Batch(c, m.noteFilter(lAgents))
	case m.focus == pTranscript:
		top, km := m.vp.AtTop(), m.vp.KeyMap
		m.vp, c = m.vp.Update(k)
		m.mkSel = ""
		if top && key.Matches(k, km.Up, km.PageUp, km.HalfPageUp) { // scrolling above the first line loads the page before
			c = tea.Batch(c, m.loadOlder())
		}
	}
	return c
}

// markerMove selects the next (d 1) or previous (d -1) marker and scrolls it into view; with none selected,
// the first one from the top of the view down, or the last one from its bottom up.
func (m *Model) markerMove(d int) bool {
	cur := -1
	for i, p := range m.marks {
		if p.key == m.mkSel {
			cur = i
		}
	}
	next := cur + d
	if cur < 0 {
		next = -1
		for i, p := range m.marks {
			if d > 0 && p.start >= m.vp.YOffset && next < 0 || d < 0 && p.start < m.vp.YOffset+m.vp.Height {
				next = i
			}
		}
	}
	if next < 0 || next >= len(m.marks) {
		return false
	}
	p := m.marks[next]
	m.mkSel = p.key
	if p.start < m.vp.YOffset {
		m.vp.SetYOffset(p.start)
	} else if end := p.start + p.n; end > m.vp.YOffset+m.vp.Height {
		m.vp.SetYOffset(end - m.vp.Height)
	}
	return true
}

// keepEmptyFilter keeps a typed text that matches nothing when it is accepted: the list itself would drop it,
// and the panel then says what is on and how to clear it (QA r1 #2).
func keepEmptyFilter(l *list.Model, k tea.KeyMsg) bool {
	if l.FilterState() != list.Filtering || !key.Matches(k, l.KeyMap.AcceptWhileFiltering) || l.FilterValue() == "" || len(l.VisibleItems()) > 0 {
		return false
	}
	l.SetFilterText(l.FilterValue())
	return true
}

func (m *Model) noteAgentSel() {
	if it, ok := m.agents.SelectedItem().(agentItem); ok {
		m.agentSel = it.a.ThreadID
	}
}

func (m Model) selectedAgent() (data.Agent, bool) {
	it, ok := m.agents.SelectedItem().(agentItem)
	return it.a, ok
}

// syncAgents rebuilds the visible rows (the tree, or the flat list in the chosen order and Show) and keeps the selected agent selected.
func (m *Model) syncAgents() tea.Cmd {
	flat := m.agentsFlat()
	vis := flatten(m.tree.Agents, m.closed)
	if flat {
		vis = orderedAgents(m.tree.Agents, m.ordAgents)
	}
	items := make([]list.Item, len(vis))
	for i, v := range vis {
		items[i] = agentItem{v.a, v.lines, v.mark, flat}
	}
	cmd := setRows(&m.agents, items)
	sel := 0
	for i, it := range m.agents.VisibleItems() {
		if it.(agentItem).a.ThreadID == m.agentSel {
			sel = i
		}
	}
	m.agents.Select(sel)
	m.noteAgentSel()
	return tag(lAgents, cmd)
}

// ---- panels and focus ----

func (m Model) focusOrder() []panel {
	var out []panel
	switch {
	case m.collapsed() && m.swapped:
		return []panel{pMachine, pProjects, pChats}
	case !m.collapsed():
		out = []panel{pMachine, pProjects, pChats}
	}
	if m.tab() != "chats" {
		return append(out, pView)
	}
	if !m.treeOnly() {
		out = append(out, pTranscript)
	}
	if m.paneOpen {
		out = append(out, pAgents)
	}
	return append(out, pBox)
}

func (m *Model) setFocus(p panel) {
	m.focus, m.mkSel = p, ""
	if p == pBox {
		m.box.Focus()
	} else {
		m.box.Blur()
	}
	if c := m.chat; c != nil && c.wt != nil { // focusBranch sets it again after this
		c.wt.focus = false
		c.wt.in.Blur()
	}
}

func (m *Model) showSidebar() {
	if m.w < 80 {
		m.swapped = true
	} else {
		m.userCollapse = false
	}
}

func (m *Model) cycle(dir int) {
	o := m.focusOrder()
	i := 0
	for j, p := range o {
		if p == m.focus {
			i = (j + dir + len(o)) % len(o)
			m.setFocus(o[i])
			return
		}
	}
	m.setFocus(o[0])
}

func (m *Model) focusPanel(p panel) {
	switch p {
	case pMachine, pProjects, pChats:
		m.showSidebar()
	default:
		m.swapped = false
	}
	m.setFocus(p)
}

// run does an action; ok is false when it cannot apply here (the palette then says so).
func (m *Model) run(id string) (tea.Cmd, bool) {
	switch id {
	case "focus.next":
		m.cycle(1)
	case "focus.prev":
		if c := m.chat; m.focus == pBox && c != nil && c.newChat && c.wt != nil { // back to the branch line
			m.focusBranch()
			return nil, true
		}
		m.cycle(-1)
	case "focus.1", "focus.2", "focus.3":
		m.focusPanel(map[string]panel{"focus.1": pMachine, "focus.2": pProjects, "focus.3": pChats}[id])
	case "focus.4":
		if m.tab() != "chats" { // the view stands where the transcript stands
			m.swapped = false
			m.setFocus(pView)
			return nil, true
		}
		if m.treeOnly() {
			return m.flash("transcript is hidden: press a to show it", false), false
		}
		m.focusPanel(pTranscript)
	case "focus.5":
		if m.chat == nil {
			return m.flash("No chat open.", false), false
		}
		var cmd tea.Cmd
		if m.tab() != "chats" {
			cmd = m.setView("chats")
		}
		m.focusPanel(pBox)
		return cmd, true
	case "view.chats", "view.git", "view.stats", "view.apps", "view.kit":
		return m.setView(strings.TrimPrefix(id, "view.")), true
	case "control.fallback", "kit.fallback":
		return m.fallbackOpen()
	case "control.rules":
		return m.rulesOpen()
	case "control.modes", "kit.modes":
		return m.modesOpen()
	case "kit.account":
		return m.kitAccount(), true
	case "view.next":
		return m.stepView(1), true
	case "view.prev":
		return m.stepView(-1), true
	case "subview.next":
		return m.stepSub(1), true
	case "subview.prev":
		return m.stepSub(-1), true
	case "view.bar":
		return m.toggleBar(), true
	case "detail.side":
		return m.toggleSide()
	case "stats.rows":
		return m.toggleTokens(), true
	case "stats.agents":
		return m.toggleSubAgents(), true
	case "git.chat":
		return m.gitChat()
	case "git.copy":
		return m.gitCopy()
	case "focus.alt.1", "focus.alt.2", "focus.alt.3", "focus.alt.4", "focus.alt.5":
		m.closeAll()
		return m.run("focus." + id[len(id)-1:])
	case "open":
		return m.open()
	case "back":
		return m.back()
	case "machine.up":
		m.mcur = max(0, m.mcur-1)
	case "machine.down":
		m.mcur = max(0, min(m.machineRows()-1, m.mcur+1))
	case "transcript.top":
		m.vp.GotoTop()
		m.mkSel = ""
		return m.loadOlder(), true
	case "transcript.bottom":
		m.vp.GotoBottom()
		m.mkSel = ""
	case "marker.next", "marker.prev":
		return nil, m.markerMove(map[bool]int{true: 1, false: -1}[id == "marker.next"])
	case "marker.open":
		for _, p := range m.marks {
			if p.key == m.mkSel && p.mk.Kind == "agent" {
				return m.openThread(p.mk.ThreadID, p.mk.Title)
			}
		}
		return nil, false
	case "box.leave":
		if m.treeOnly() {
			m.setFocus(pAgents)
		} else {
			m.setFocus(pTranscript)
		}
	case "chat.send":
		return m.send()
	case "slash.open":
		return m.slashOpenCmd()
	case "box.focus":
		if m.chat == nil {
			return nil, false
		}
		m.setFocus(pBox)
	case "chat.new":
		return m.newChat()
	case "worktree.new":
		return m.newWorktreeChat()
	case "branch.next":
		m.setFocus(pBox)
	case "worktree.remove":
		return m.wtRemoveKey()
	case "model.pick":
		return m.pickModel()
	case "chats.settled":
		m.showSettled = !m.showSettled
		return m.rebuildChats(), true
	case "order.menu":
		return m.openMenu()
	case "picker.column", "picker.column.prev":
		d := map[string]int{"picker.column": 1, "picker.column.prev": -1}[id]
		switch {
		case m.overlay == ovAnswer:
			m.ansStep(d)
		case m.overlay == ovCtl: // the mode picker's "Applies to"
			m.boxTab()
		case m.overlay != ovPicker: // usage and the place picker have no columns
		case m.menu != nil:
			m.menuGroupStep(d)
		case m.vw.cpick != nil: // the c list has one column
		case !m.pk.confirm:
			m.pickColumn(d)
		}
	case "picker.star", "picker.fast", "picker.ultracode", "picker.update":
		if m.overlay != ovPicker || m.menu != nil || m.vw.cpick != nil || m.pk.confirm && id != "picker.update" { // the answer panel, the order menu, or the update confirm, takes none of these
			return nil, true
		}
		switch id {
		case "picker.star":
			return m.pickStar(), true
		case "picker.update":
			return m.pickUpdate()
		}
		m.pickToggle(id == "picker.ultracode")
	case "request.answer":
		return m.answerOpen()
	case "request.toggle":
		if m.overlay == ovAnswer {
			m.ansToggle()
		}
	case "guard.stop":
		return m.guardOpen()
	case "run.stop":
		return m.stopRun()
	case "agents.toggle":
		return m.toggleAgents()
	case "agents.expand", "agents.collapse":
		if a, ok := m.selectedAgent(); ok {
			m.closed[a.ThreadID] = id == "agents.collapse"
			return m.syncAgents(), true
		}
	case "agents.open":
		return m.openAgent()
	case "agents.wider", "agents.narrower":
		d := map[string]int{"agents.wider": pctStep, "agents.narrower": -pctStep}[id]
		if m.tab() != "chats" { // the meaning comes from the view shown, not from focus (4.9.b)
			return m.resizeDetail(d)
		}
		return m.resizePane(d)
	case "machine.next":
		if len(m.machines) > 0 {
			m.mcur = (m.sm + 1) % m.machineRows()
			return m.switchMachine()
		}
	case "refresh":
		if m.focus == pView {
			return m.viewRefresh()
		}
		m.threadsDue, m.showDue, m.agentsDue = m.loadedProj != nil, m.chat != nil, m.paneOpen
		m.threadsErr = ""
		for _, b := range m.listed() {
			m.projDue[label(b)], m.projLoad[label(b)], m.projErrs[label(b)] = true, true, ""
		}
		delete(m.modelsAsk, label(m.newBackend())) // the catalog too, so a star made in the T3 app shows
		return tea.Batch(m.pump(), m.startSpin()), true
	case "sidebar.toggle":
		m.toggleSidebar()
	case "view.live", "view.waiting", "view.motion":
		return m.toggleView(id), true
	case "view.spinner":
		return m.spinOpen(), true
	case "view.full":
		return m.toggleFull()
	case "usage.open":
		return m.usageOpen()
	case "ghostty.split", "ghostty.tab", "ghostty.down":
		return m.ghostty(map[string]string{"ghostty.split": "right", "ghostty.tab": "tab", "ghostty.down": "down"}[id])
	case "ghostty.place":
		return m.placeOpen()
	case "web.open":
		switch m.overlay {
		case ovAnswer: // every panel state opens the panel's own chat
			return m.openLink(m.ans.th.Link)
		case ovGuard:
			if m.gk != nil && m.gk.st == gkAgent {
				if m.gk.chatLink != "" {
					return m.openLink(m.gk.chatLink)
				}
				return m.web()
			}
			return nil, true
		case ovPicker, ovUsage, ovPlace, ovSpinner, ovCtl, ovWorktree: // other pickers: nothing
			return nil, true
		}
		if m.focus == pView {
			if m.tab() == "git" {
				return m.gitWeb()
			}
			return m.flash("no web link", false), false
		}
		return m.web()
	case "palette":
		return m.togglePalette()
	case "palette.run":
		return m.runPalette()
	case "palette.up":
		m.palette.CursorUp()
	case "palette.down":
		m.palette.CursorDown()
	case "help":
		return m.toggleHelp(), true
	case "keys.edit":
		return m.editStart(), true
	case "keys.reset":
		return m.keyReset(), true
	case "overlay.close":
		m.closeOverlay()
	case "quit", "quit.force":
		return tea.Quit, true
	}
	return nil, true
}

// toggleView flips one view, says so and keeps it in state.json.
func (m *Model) toggleView(id string) tea.Cmd {
	v, name := &m.views.Live, "Live info"
	switch id {
	case "view.waiting":
		v, name = &m.views.Waiting, "Waiting details"
	case "view.motion":
		v, name = &m.views.Motion, "Animation"
		m.views.MotionSet = true
	}
	*v = !*v
	if failed := m.saveState(); failed != nil { // the "couldn't save state.json" flash
		return failed
	}
	m.noteWaits()
	m.liveDue = m.liveDue || m.liveWanted()
	return tea.Batch(m.flash(name+map[bool]string{true: " on", false: " off"}[*v], false), m.pump())
}

func (m *Model) toggleSidebar() {
	if m.w < 80 {
		m.swapped = !m.swapped
		if m.swapped {
			m.setFocus(pChats)
		}
	} else {
		m.userCollapse = !m.userCollapse
	}
	if !m.sidebarVisible() && m.focus <= pChats {
		m.setFocus(m.firstMain())
	}
}

func (m Model) firstMain() panel {
	if m.tab() != "chats" {
		return pView
	}
	if m.treeOnly() {
		return pAgents
	}
	return pTranscript
}

func (m *Model) open() (tea.Cmd, bool) {
	switch {
	case m.overlay == ovAnswer:
		return m.ansEnter(), true
	case m.overlay == ovPlace:
		return m.placePick(), true
	case m.overlay == ovGuard:
		return m.guardEnter(), true
	case m.overlay == ovWorktree:
		return m.wtBoxEnter(), true
	case m.overlay == ovCtl:
		return m.boxEnter(), true
	case m.overlay == ovSpinner:
		return m.spinPick(), true
	case m.overlay == ovUsage: // read-only
	case m.overlay == ovPicker && m.menu != nil:
		return m.menuPick(), true
	case m.overlay == ovPicker && m.vw.cpick != nil:
		return m.pickChatOpen(), true
	case m.overlay == ovPicker:
		if !m.pk.confirm {
			m.pickOpen()
		}
	case m.focus == pView:
		return m.viewOpen()
	case m.focus == pMachine:
		return m.switchMachine()
	case m.focus == pProjects:
		if it, ok := m.proj.SelectedItem().(projItem); ok {
			p := it.p
			m.loadedProj, m.loadedBE, m.threads, m.threadsErr, m.selectID = &p, it.be, nil, "", ""
			cmd := m.rebuildChats()
			m.threadsDue = true
			m.setFocus(pChats)
			return tea.Batch(cmd, m.pump()), true
		}
	case m.focus == pChats:
		if it, ok := m.chats.SelectedItem().(chatItem); ok {
			return m.openChat(it.t), true
		}
	}
	return nil, true
}

func (m *Model) switchMachine() (tea.Cmd, bool) {
	m.sm = m.mcur
	m.proj.SetItems(nil)
	m.proj.ResetFilter()
	m.loadedProj, m.loadedBE, m.threads, m.threadsErr, m.selectID = nil, nil, nil, "", ""
	m.rebuildChats()
	for _, b := range m.listed() {
		l := label(b)
		m.projDue[l], m.projLoad[l], m.projErrs[l] = true, true, ""
		delete(m.projs, l)
		if b.Machine().Remote {
			m.connecting[l] = true
		}
	}
	return tea.Batch(m.pump(), m.startSpin()), true
}

func (m *Model) openChat(t data.Thread) tea.Cmd {
	c := &chat{be: m.loadedBE, id: t.ID, title: t.Title}
	if m.loadedProj != nil {
		c.project = m.loadedProj.Path
	}
	m.setChat(c)
	m.swapped = false
	m.setFocus(pBox)
	return tea.Batch(m.leaveView(), m.pump())
}

// leaveView shows the Chats view again, for a chat opened from anywhere.
func (m *Model) leaveView() tea.Cmd {
	if m.views.Tab == "" {
		return nil
	}
	m.views.Tab, m.vw.cpick = "", nil
	m.stopSlide()
	return m.saveState()
}

// setChat makes c the open chat and resets what belonged to the old one.
func (m *Model) setChat(c *chat) {
	m.chat, m.parent, m.under, m.agentThd = c, nil, nil, false
	m.tree, m.hasTree, m.agentsErr, m.agentSel = data.AgentTree{}, false, "", ""
	m.closed = map[string]bool{}
	m.agents.SetItems(nil)
	m.box.Reset()
	m.vp.GotoTop()
	m.showDue = !c.newChat
	if m.paneOpen && !c.newChat {
		m.agentsDue, m.agentsLoad = true, true
	}
}

func (m *Model) back() (tea.Cmd, bool) {
	if m.focus == pView {
		return m.viewBack()
	}
	if m.focus == pTranscript && len(m.under) > 0 {
		return m.pop(false), true
	}
	if m.focus == pProjects && m.proj.FilterState() == list.FilterApplied {
		m.proj.ResetFilter()
		return nil, true
	}
	if m.focus == pChats && m.chats.FilterState() == list.FilterApplied {
		m.chats.ResetFilter()
		return m.noteFilter(lChats), true
	}
	if m.focus == pAgents && m.agents.FilterState() == list.FilterApplied {
		m.agents.ResetFilter()
		return tea.Batch(m.syncAgents(), m.noteFilter(lAgents)), true
	}
	if m.swapped {
		m.swapped = false
		if m.chat != nil {
			m.setFocus(pTranscript)
		}
	}
	return nil, true
}

// pop closes the open agent thread: the level under it comes back as it was left, focus on the panel now drawn.
// toTree keeps popping while the thread covers the narrow tree (agents.toggle).
func (m *Model) pop(toTree bool) tea.Cmd {
	for {
		l := m.under[len(m.under)-1]
		m.under = m.under[:len(m.under)-1]
		m.chat, m.agentThd = l.c, l.agentThd
		if !toTree || !m.agentThd || len(m.under) == 0 {
			break
		}
	}
	if len(m.under) == 0 {
		m.parent = nil
	}
	m.chat.restoreY = true
	m.showDue = true
	m.setFocus(m.firstMain())
	return tea.Batch(m.pump(), m.restoreDraft())
}

// keepFocusShown moves focus off a main panel the layout no longer draws (a resize): an agent thread keeps its
// place over the tree; otherwise the drawn panel takes focus.
func (m *Model) keepFocusShown() {
	switch {
	case m.focus == pTranscript && m.treeOnly() && len(m.under) > 0:
		m.agentThd = true
	case m.focus == pTranscript && m.treeOnly(), m.focus == pAgents && (!m.paneOpen || !m.split() && m.agentThd):
		m.setFocus(m.firstMain())
	}
}

func (m *Model) send() (tea.Cmd, bool) {
	c := m.chat
	if c == nil {
		return m.flash("No chat open.", false), false
	}
	if c.readOnly {
		return m.flash("agent threads are read-only", false), true
	}
	if m.sendBusy {
		return m.flash("Still sending. Press enter once it is sent.", false), true
	}
	text := strings.TrimSpace(m.box.Value())
	if text == "" {
		return nil, true
	}
	m.sendBusy = true
	m.box.Reset()
	be := c.be
	if c.newChat {
		return m.startChat(c, text, m.models[label(be)].pick.c, m.launchOpts(label(be))), true
	}
	p := &pend{text: text, sending: true}
	c.pending = append(c.pending, p)
	c.rev++
	id := c.id
	return func() tea.Msg {
		res, err := be.Send(context.Background(), id, text)
		return sendMsg{c: c, p: p, res: res, err: err}
	}, true
}

// newChatTarget is the project and machine a new chat starts in: the selected project, else the loaded one.
func (m *Model) newChatTarget() (*data.Project, data.Backend) {
	p, be := m.loadedProj, m.loadedBE
	if m.focus == pProjects {
		if it, ok := m.proj.SelectedItem().(projItem); ok {
			p, be = &it.p, it.be
		}
	}
	return p, be
}

func (m *Model) newChat() (tea.Cmd, bool) {
	p, be := m.newChatTarget()
	if p == nil {
		return m.flash("Pick a project first.", false), false
	}
	m.setChat(&chat{be: be, project: p.Path, title: p.Title, newChat: true})
	m.swapped = false
	m.setFocus(pBox)
	return tea.Batch(m.leaveView(), m.pump()), true // that machine's models, if it has none yet
}

// startChat starts chat c with its first message through the existing Start → onStart path.
func (m *Model) startChat(c *chat, text string, mc data.ModelChoice, opts []data.ModelOption) tea.Cmd {
	m.sendBusy = true
	if c.wt != nil {
		return m.startInWorktree(c, text, mc, opts)
	}
	be, path := c.be, c.project
	return func() tea.Msg {
		res, err := be.Start(context.Background(), path, text, mc, opts)
		return startMsg{c: c, text: text, id: res.ThreadID, note: res.Note, err: err}
	}
}

func (m *Model) toggleAgents() (tea.Cmd, bool) {
	if m.chat == nil || m.chat.newChat {
		return m.flash("Open a chat first.", false), false
	}
	switch {
	case m.paneOpen && m.agentThd && !m.split():
		return m.pop(true), true
	case !m.paneOpen:
		m.paneOpen, m.agentThd = true, false // the tree shows over the open view
		m.agentsDue, m.agentsLoad = true, true
		m.setFocus(pAgents)
		if _, ok := m.chat.be.(data.AgentReader); !ok {
			m.agentsErr, m.agentsLoad = "this machine cannot list agents", false
		}
		return tea.Batch(m.pump(), m.startSpin()), true
	case m.focus != pAgents:
		m.setFocus(pAgents)
	default:
		m.paneOpen = false
		m.setFocus(pTranscript)
	}
	return nil, true
}

func (m *Model) openAgent() (tea.Cmd, bool) {
	a, ok := m.selectedAgent()
	if !ok {
		return nil, false
	}
	return m.openThread(a.ThreadID, a.Title)
}

// openThread opens an agent's chat read only over the chat it belongs to (agents.open, marker.open).
func (m *Model) openThread(id, title string) (tea.Cmd, bool) {
	if m.chat == nil {
		return nil, false
	}
	parent := m.rootChat()
	c := &chat{be: parent.be, id: id, title: title, project: parent.project, readOnly: true}
	m.chat.yoff = m.vp.YOffset // back returns to this line (a marker opened from the transcript stays in view)
	m.chat.ykey, m.chat.yrow = m.keptBlock()
	m.under = append(m.under, level{m.chat, m.agentThd})
	m.chat, m.parent = c, parent
	m.agentThd = m.paneOpen && !m.split() // narrow: the thread takes the tree's place
	m.showDue = true
	m.vp.GotoTop()
	m.setFocus(pTranscript)
	return m.pump(), true
}

// keptBlock names what the way back keeps on its row: the selected marker, else the first message or marker that
// starts at or below the top line; "" when nothing does.
func (m *Model) keptBlock() (string, int) {
	y := m.vp.YOffset
	if s, ok := m.blockStart(m.mkSel); ok && m.focus == pTranscript {
		return m.mkSel, s - y
	}
	key, at := "", -1
	try := func(k string, s int) {
		if s >= y && (at < 0 || s < at) {
			key, at = k, s
		}
	}
	for k, s := range m.starts {
		try(k, s)
	}
	for _, p := range m.marks {
		try(p.key, p.start)
	}
	return key, at - y
}

// blockStart is the line a message (by id) or marker (by key) starts on in the last build.
func (m *Model) blockStart(key string) (int, bool) {
	if i, ok := m.starts[key]; ok && key != "" {
		return i, true
	}
	for _, p := range m.marks {
		if p.key == key && key != "" {
			return p.start, true
		}
	}
	return 0, false
}

func (m *Model) resizePane(d int) (tea.Cmd, bool) {
	if !m.paneOpen {
		return m.flash("agent pane is closed", false), false
	}
	n := m.pct + d
	if n < minPct || n > maxPct {
		return m.flash(fmt.Sprintf("agent pane at %d%%", m.pct), false), true
	}
	m.pct = n
	var cmds []tea.Cmd
	if err := saveState(m.o.StatePath, m.appState()); err != nil {
		cmds = append(cmds, m.flash("couldn't save the agent pane width", true))
	} else if _, held := agentWidth(m.chatWidth(), n); held && m.split() {
		cmds = append(cmds, m.flash(fmt.Sprintf("agents %d%%, held at 44 columns (minimum)", n), false))
	} else {
		cmds = append(cmds, m.flash(fmt.Sprintf("agents %d%%", n), false))
	}
	return tea.Batch(cmds...), true
}

func (m *Model) web() (tea.Cmd, bool) {
	c := m.rootChat()
	if c == nil || !c.have {
		return m.flash("no web link", false), false
	}
	return m.openLink(c.state.Thread.Link)
}

// ---- overlays ----

func (m *Model) togglePalette() (tea.Cmd, bool) {
	if m.overlay == ovPalette {
		m.overlay = ovNone
		return nil, true
	}
	m.prevScope = m.scope()
	m.keepAnswer()
	var items []list.Item
	for _, a := range actions {
		if a.Command {
			items = append(items, cmdItem{a})
		}
	}
	m.palette.SetFilterState(list.Unfiltered)
	m.palette.ResetFilter()
	m.palette.SetItems(items)
	m.palette.SetFilterText("")
	m.palette.SetFilterState(list.Filtering)
	m.overlay, m.menu, m.place = ovPalette, nil, nil
	return nil, true
}

func (m *Model) runPalette() (tea.Cmd, bool) {
	it, ok := m.palette.SelectedItem().(cmdItem)
	m.overlay = ovNone
	if !ok {
		return nil, false
	}
	if !scopeHit(it.a, m.prevScope) {
		return m.flash("not available here", false), false
	}
	if it.a.ID == "keys.edit" || it.a.ID == "keys.reset" { // they act on help's selected row, so help comes back
		m.overlay = ovHelp
	}
	cmd, ok := m.run(it.a.ID)
	if !ok && m.statusMsg == "" {
		return m.flash("not available here", false), false
	}
	return cmd, ok
}

func (m *Model) toggleHelp() tea.Cmd {
	if m.overlay == ovHelp {
		m.overlay = ovNone
		return nil
	}
	m.keepAnswer()
	m.overlay, m.menu, m.place = ovHelp, nil, nil
	m.help.GotoTop()
	return m.openHelp()
}

func (m *Model) closeOverlay() {
	if m.overlay == ovAnswer {
		if !m.signInStop() {
			m.keepAnswer()
		}
		return
	}
	if m.menu != nil || m.vw.cpick != nil {
		m.menu, m.vw.cpick, m.overlay = nil, nil, ovNone
		return
	}
	if m.overlay == ovPicker && m.pk.confirm { // esc cancels the confirm first; the picker stays
		m.pk.confirm = false
		return
	}
	if m.overlay == ovPicker && m.picker.FilterState() == list.FilterApplied {
		m.picker.ResetFilter()
		return
	}
	if m.overlay == ovCtl {
		m.closeBox()
		return
	}
	if m.overlay == ovGuard {
		m.overlay = ovNone
		if m.gk != nil && m.gk.st != gkStopping {
			m.gk = nil
		}
		return
	}
	if m.overlay == ovWorktree {
		m.wtClose()
		return
	}
	m.overlay, m.use, m.place = ovNone, nil, nil
}

// ---- layout ----

// relayout sizes the transcript, the box and the help to the window and refreshes their content.
func (m *Model) relayout() {
	if m.tooSmall() {
		return
	}
	cwid := m.chatWidth()
	tw := cwid
	if m.split() {
		aw, _ := agentWidth(cwid, m.pct)
		tw = cwid - aw
	}
	m.box.SetWidth(max(1, cwid-4))
	m.box.SetHeight(m.boxHeight(cwid) - 2)
	top := m.bodyH() - m.barRows() - m.boxHeight(cwid)
	if m.tab() == "git" && m.vw.diff { // the Diff: the view's frame under the tab row, one cell of padding each side
		m.syncDiff(cwid-4, m.bodyH()-3)
	}
	extra := m.pinRows(tw-4, top) + len(m.headStrip(tw-4, top))
	if m.liveShown() {
		extra++
	}
	m.vp.Width, m.vp.Height = max(1, tw-4), max(1, top-4-extra)
	if c := m.chat; c != nil && !c.newChat {
		k := vpKey{c: c, rev: c.rev, width: m.vp.Width, pin: m.pinShown(), quiet: m.quietMin()}
		if m.focus == pTranscript {
			k.mk = m.mkSel
		}
		if c.olderSt == olderLoading {
			k.spin = m.spinnerLine()
		}
		if k != m.vpKey {
			m.vpKey = k
			m.vpBuilds++
			at := m.vp.AtBottom()
			lines, marks, starts := m.transcript(m.vp.Width)
			m.marks, m.starts = marks, starts
			m.vp.SetContent(strings.Join(lines, "\n"))
			if c.restoreY {
				y := c.yoff
				if i, ok := m.blockStart(c.ykey); ok { // the width may have changed: the same content, not the same line number
					y = i - c.yrow
				}
				m.vp.SetYOffset(y)
				c.restoreY = false
			} else if i, ok := starts[m.anchor]; ok && m.anchor != "" { // an older page arrived: the line that was under the loading line stays
				m.vp.SetYOffset(i - 1)
			} else if at {
				m.vp.GotoBottom()
			}
			m.anchor = ""
		}
	}
	if m.overlay == ovHelp {
		_, _, hc, hv := m.helpDims(m.w, m.bodyH())
		m.helpText, m.ke.items = m.helpRows(hc)
		m.help.Width, m.help.Height = hc, max(1, hv-1-len(m.stripLines(hc)))
		m.help.SetContent(strings.Join(m.helpText, "\n"))
		m.keepSelInView()
	}
}

// cleanThread makes the text fields of a chat safe to draw.
func cleanThread(t *data.Thread) {
	t.Title, t.Provider, t.Model, t.Status = oneLine(t.Title), oneLine(t.Provider), oneLine(t.Model), oneLine(t.Status)
}
