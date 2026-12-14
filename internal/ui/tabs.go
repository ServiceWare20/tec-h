package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
)

// Views and the tab bar (git-stats plan 4.1, 4.6, 4.7; DESIGN.md 7.14, 7.19). Git, Stats and Apps draw in the chat
// pane's place; the sidebar, status bar and key row stay. Every view is hidden until opened (R-toggle).

func (m Model) tab() string {
	if m.views.Tab == "" {
		return "chats"
	}
	return m.views.Tab
}

func (m Model) gitSub() string {
	if m.st.Git.Sub == "" {
		return "graph"
	}
	return m.st.Git.Sub
}

// subName is the sub-view shown: graph, branches or prs in Git; chats or agents in Stats; "" elsewhere.
func (m Model) subName() string {
	switch m.tab() {
	case "git":
		return m.gitSub()
	case "stats":
		if m.views.StatsAgents {
			return "agents"
		}
		return "chats"
	}
	return ""
}

func (m Model) detailPct() int {
	if m.views.DetailPct == 0 {
		return defaultPct
	}
	return m.views.DetailPct
}

// appState is every kept setting, for one atomic write.
func (m Model) appState() appState {
	return appState{Pct: m.pct, Chats: m.ordChats, Agents: m.ordAgents, Views: m.views, Git: m.st.Git, Stats: m.st.Stats}
}

// The owner's two levels: [ and ] switch view, each opening on its last sub-view; { and } switch sub-view inside Git and Stats.
var viewOrder = []string{"chats", "git", "stats", "apps", "kit"}

// stepView moves d views along viewOrder.
func (m *Model) stepView(d int) tea.Cmd {
	at := 0
	for i, t := range viewOrder {
		if t == m.tab() {
			at = i
		}
	}
	return m.setView(viewOrder[(at+d+len(viewOrder))%len(viewOrder)])
}

// stepSub moves d sub-views inside Git (Graph, Branches, PRs) or Stats (Chats, Sub-agents).
func (m *Model) stepSub(d int) tea.Cmd {
	switch m.tab() {
	case "git":
		at := 0
		for i, s := range gitSubs {
			if s == m.gitSub() {
				at = i
			}
		}
		m.st.Git.Sub = gitSubs[(at+d+len(gitSubs))%len(gitSubs)]
		if m.st.Git.Sub == "graph" {
			m.st.Git.Sub = ""
		}
	case "stats":
		m.views.StatsAgents = !m.views.StatsAgents
	case "kit":
		m.kitStep(d)
		return nil
	default:
		return nil
	}
	return m.setView(m.tab())
}

// setView shows a view, moves focus to it (to the chat pane for Chats), asks for its data and saves the choice.
func (m *Model) setView(t string) tea.Cmd {
	m.views.Tab = t
	if t == "chats" {
		m.views.Tab = ""
	}
	m.vw.peek, m.vw.diff, m.vw.bref, m.vw.cpick = false, false, "", nil
	m.stopSlide()
	if m.overlay == ovPicker && m.menu != nil {
		m.menu, m.overlay = nil, ovNone
	}
	m.swapped = false
	switch {
	case t != "chats":
		m.setFocus(pView)
	case m.chat == nil:
		m.focusPanel(pChats)
	case m.focus == pView || m.focus <= pChats && !m.sidebarVisible():
		m.setFocus(m.firstMain())
	}
	m.markViewDue()
	var kit tea.Cmd
	if t == "kit" { // later opens show the last result at once and refresh behind it (R2.D k-loading)
		kit = m.kitLoad()
	}
	return tea.Batch(m.saveState(), m.pump(), m.startSpin(), kit)
}

// toggleBar pins or unpins the tab bar (view.bar).
func (m *Model) toggleBar() tea.Cmd {
	m.views.TabBar = !m.views.TabBar
	msg := "Tab bar unpinned"
	if m.views.TabBar {
		msg = "Tab bar pinned"
	}
	return tea.Batch(m.saveState(), m.flash(msg, false))
}

// barRows is 1 while the tab row shows over the Chats view.
func (m Model) barRows() int {
	if m.tab() == "chats" && m.views.TabBar {
		return 1
	}
	return 0
}

var tabNames = [][2]string{{"chats", "Chats"}, {"git", "Git"}, {"stats", "Stats"}, {"apps", "Apps"}, {"kit", "Kit"}}

var tabKeyIDs = map[string]string{"chats": "view.chats", "git": "view.git", "stats": "view.stats", "apps": "view.apps", "kit": "view.kit"}

// tabRow is the tab row of a pane w cells wide: the four tabs (kept), "pinned" and "<project> on <machine>" right-aligned.
func (m Model) tabRow(w int) string {
	ctx := ""
	if w >= 100 && m.tab() != "apps" && m.loadedProj != nil && m.loadedBE != nil {
		ctx = m.loadedProj.Title + " on " + machineName(m.loadedBE)
	}
	return m.tabRowKeys(m.tab(), w, ctx, m.views.TabBar)
}

// tabRowText is tabRow with the default keys.
func tabRowText(active string, w int, ctx string, pinned bool) string {
	return Model{}.tabRowKeys(active, w, ctx, pinned)
}

func (m Model) tabRowKeys(active string, w int, ctx string, pinned bool) string {
	key := func(t string) string {
		if m.acts == nil {
			return map[string]string{"chats": "!", "git": "@", "stats": "#", "apps": "$", "kit": "%"}[t]
		}
		return m.firstKey(tabKeyIDs[t])
	}
	full := 1
	for _, t := range tabNames {
		full += rlen(key(t[0])) + rlen(t[1]) + 4
	}
	short := full > w
	var b strings.Builder
	b.WriteString(" ")
	n := 1
	for _, t := range tabNames {
		k := key(t[0])
		switch {
		case t[0] == active:
			b.WriteString(sSel.Render(" "+k+" "+t[1]+" ") + " ")
			n += rlen(k) + rlen(t[1]) + 4
		case short:
			b.WriteString(" " + sFgB.Render(k) + "  ")
			n += rlen(k) + 3
		default:
			b.WriteString(" " + sFgB.Render(k) + " " + sMuted.Render(t[1]) + "  ")
			n += rlen(k) + rlen(t[1]) + 4
		}
	}
	var right []string
	if ctx != "" {
		right = append(right, ctx)
	}
	if pinned {
		right = append(right, "pinned")
	}
	for len(right) > 0 {
		t := strings.Join(right, "  ")
		if n+1+rlen(t) <= w-1 {
			return fit(b.String()+strings.Repeat(" ", w-1-rlen(t)-n)+sMuted.Render(t)+" ", w)
		}
		right = right[1:]
	}
	return fit(b.String(), w)
}

// topBorder is a box's top line with a title of styled segments (lipgloss v1 has no border titles, DESIGN 7.1).
func topBorder(w int, title []seg, focus bool) string {
	fs := sBorder
	if focus {
		fs = sPrimary
	}
	t := cutSegs(title, w-6, false)
	if segLen(title) <= w-6 {
		t = title
	}
	n := segLen(t) + 2
	return fs.Render("╭─") + " " + renderBar(t, n-2) + " " + fs.Render(strings.Repeat("─", max(0, w-3-n))+"╮")
}

// viewKey hands a key no action took to the view: the Diff scrolls, a list moves (off headings) and the side detail follows.
func (m *Model) viewKey(k tea.KeyMsg, upd func(int) tea.Cmd) tea.Cmd {
	if m.tab() == "kit" {
		return m.kitKey(k)
	}
	if m.tab() == "git" && m.vw.diff {
		var c tea.Cmd
		m.vw.dvp, c = m.vw.dvp.Update(k)
		return c
	}
	id, l := m.viewListID(), m.viewList()
	was, _ := m.selCommit()
	if keepEmptyFilter(l, k) {
		return nil
	}
	cmd := upd(id)
	if id == lBranch || id == lApps {
		d := 1
		switch k.String() {
		case "up", "k", "pgup", "b", "u", "home", "g":
			d = -1
		}
		skipHeads(l, d)
	}
	if now, _ := m.selCommit(); id == lGit && now.Hash != was.Hash {
		cmd = tea.Batch(cmd, m.settle())
	}
	return cmd
}

// viewKeys is the key row of the view shown (DESIGN-git-stats 7.3 rows).
func (m Model) viewKeys() []hint {
	vs := hint{"@subview.prev&subview.next", "views", 1} // "{ }" in Git and Stats, "[ ]" (views) in Apps
	if m.tab() == "apps" {
		vs.keys = "@view.prev&view.next"
	}
	tail := []hint{{"@palette", "commands", 1}, {"@help", "help", 1}, {"@quit", "quit", 1}}
	if m.tab() == "kit" {
		return m.kitKeys()
	}
	switch {
	case len(m.viewMsg()) == 3: // every error reads three lines: what, why, what to do (7.14)
		vs.pr = 2
		return append([]hint{{"@refresh", "try again", 1}, {"@view.chats", "chats", 1}, vs}, tail...)
	case m.sideShown() && m.w < 120:
		return []hint{{"@detail.side&back", "back to list", 1}, {"j/k", "move", 1}, {"@open", "open", 2}, {"@palette", "commands", 2}, {"@help", "help", 1}, {"@quit", "quit", 1}}
	case m.sideShown():
		vs.pr = 3
		return []hint{{"@detail.side", "close detail", 1}, {"j/k", "move", 1}, {"@open", "open", 2}, {"@agents.narrower&agents.wider", "width", 2}, vs, {"@palette", "commands", 2}, {"@help", "help", 1}, {"@quit", "quit", 1}}
	}
	detail := hint{"@detail.side", "detail", 2}
	switch m.tab() + "/" + m.subName() {
	case "git/graph":
		switch {
		case m.vw.diff:
			return []hint{{"j/k", "scroll", 1}, {"@back", "back", 1}, {"@git.copy", "copy hash", 2}, {"@web.open", "web", 2}, {"@git.chat", "chat", 2}, {"G", "end", 3}, {"@palette", "commands", 2}, {"@help", "help", 1}}
		case m.vw.bref != "":
			return []hint{{"@open", "diff", 1}, {"@back", "all branches", 1}, {"@git.chat", "chat", 2}, detail, {"@git.copy", "copy hash", 2}, {"@web.open", "web", 3}, {"@palette", "commands", 2}, {"@help", "help", 1}}
		}
		return append([]hint{{"@open", "diff", 1}, {"@git.chat", "chat", 1}, detail, {"@git.copy", "copy hash", 2}, {"@web.open", "web", 2}, vs, {"@refresh", "refresh", 3}, {"@view.chats", "chats", 2}}, tail...)
	case "git/branches":
		h := []hint{{"@open", "graph of branch", 1}}
		if m.wtRemovable() {
			h = append(h, hint{"@worktree.remove", "remove", 1})
		}
		return append(append(h, detail, vs, hint{"@web.open", "web", 2}, hint{"@refresh", "refresh", 3}, hint{"@view.chats", "chats", 2}), tail...)
	case "git/prs":
		return append([]hint{{"@open", "details", 1}, {"@git.chat", "chat", 1}, {"@web.open", "web", 1}, detail, vs, {"@refresh", "refresh", 3}}, tail...)
	case "stats/chats":
		vs.pr = 2
		return append([]hint{{"@open", "open", 1}, {"@order.menu", "sort", 1}, {"@stats.agents", "sub-agents", 1}, detail, vs, {"@stats.rows", "token column", 3}, {"@refresh", "refresh", 3}}, tail...)
	case "stats/agents":
		vs.pr = 2
		return append([]hint{{"@open", "read", 1}, {"@order.menu", "sort", 2}, {"@stats.agents", "close", 1}, detail, vs, {"@refresh", "refresh", 3}}, tail...)
	}
	h := []hint{{"@refresh", "check MCP", 1}, {"j/k", "move", 2}, detail, {"@view.chats", "chats", 2}}
	for _, r := range m.vw.apps {
		if r.deep.busy {
			h = h[1:] // while MCP servers are checked
			break
		}
	}
	return append(h, tail...)
}

// viewOpen is enter in a view.
func (m *Model) viewOpen() (tea.Cmd, bool) {
	switch m.tab() {
	case "git":
		return m.gitOpen()
	case "stats":
		return m.statsOpen()
	}
	return nil, true
}

// viewBack is esc in a view: the side detail first, then the Diff or a branch's graph, then a kept filter, else Chats.
func (m *Model) viewBack() (tea.Cmd, bool) {
	if cmd, ok := m.closeSide(); ok {
		return cmd, true
	}
	if m.tab() == "git" {
		if cmd, ok := m.gitBack(); ok {
			return cmd, true
		}
	}
	if l := m.viewList(); l != nil && l.FilterState() == list.FilterApplied {
		l.ResetFilter()
		return nil, true
	}
	return m.setView("chats"), true
}

// viewRefresh is r in a view: read it again; in Apps, check the MCP servers.
func (m *Model) viewRefresh() (tea.Cmd, bool) {
	m.wantView(true)
	if m.tab() == "apps" {
		return tea.Batch(m.fillApps(), m.pump(), m.startSpin()), true
	}
	return tea.Batch(m.pump(), m.startSpin()), true
}

// viewList is the list the view shows, or nil (Apps rows are a list too).
func (m *Model) viewList() *list.Model {
	switch m.tab() {
	case "git":
		switch m.gitSub() {
		case "branches":
			return &m.vw.branchL
		case "prs":
			return &m.vw.prL
		}
		return &m.vw.gitL
	case "stats":
		if m.views.StatsAgents {
			return &m.vw.agStatsL
		}
		return &m.vw.statsL
	case "apps":
		return &m.vw.appsL
	}
	return nil
}

// viewListRO is viewList on a copy, for reads; nil while the Diff shows.
func (m Model) viewListRO() *list.Model {
	if m.tab() == "git" && m.vw.diff {
		return nil
	}
	return m.viewList()
}

// viewListID is the drawList id of the view's list.
func (m Model) viewListID() int {
	switch m.tab() {
	case "git":
		switch m.gitSub() {
		case "branches":
			return lBranch
		case "prs":
			return lPR
		}
		return lGit
	case "stats":
		if m.views.StatsAgents {
			return lAgStats
		}
		return lStats
	}
	return lApps
}
