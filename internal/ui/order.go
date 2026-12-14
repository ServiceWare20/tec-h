package ui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
)

// Order and filter for Chats and the agent pane (plan S2-OF, DESIGN.md 7.12).

var (
	showNames = map[string]string{"all": "All", "running": "Running only", "waiting": "Waiting for me", "not": "Not running"}
	showWords = map[string]string{"running": "running only", "waiting": "waiting for me", "not": "not running"}
	ordNames  = map[string]string{"status": "Status", "recent": "Last active", "title": "Title", "tree": "Tree", "started": "Started", "work": "Work time"}
	dirNames  = map[string][2]string{"status": {"Running first", "Running last"}, "recent": {"Newest first", "Oldest first"}, "started": {"Newest first", "Oldest first"},
		"work": {"Longest first", "Shortest first"}, "title": {"A to Z", "Z to A"}}
	sumLong = map[string][2]string{"status": {"status, running first", "status, running last"}, "recent": {"last active, newest first", "last active, oldest first"},
		"started": {"started, newest first", "started, oldest first"}, "work": {"work time, longest first", "work time, shortest first"}, "title": {"title, A to Z", "title, Z to A"}}
	sumShort = map[string][2]string{"status": {"running first", "running last"}, "recent": {"newest first", "oldest first"}, "started": {"newest first", "oldest first"},
		"work": {"longest first", "shortest first"}, "title": {"A to Z", "Z to A"}}
)

// order is the list's order with its default filled in.
func (o listOrd) order(agents bool) string {
	switch {
	case o.Order != "":
		return o.Order
	case agents:
		return "tree"
	}
	return "status"
}

func (o listOrd) show() string {
	if o.Show == "" {
		return "all"
	}
	return o.Show
}

// statusGroup is 0 waiting, 1 running, 2 the rest; "running last" puts the rest first, then waiting, then running.
func statusGroup(waiting, running bool, dir int) int {
	g := 2
	switch {
	case waiting:
		g = 0
	case running:
		g = 1
	}
	if dir == 1 {
		return [3]int{1, 2, 0}[g]
	}
	return g
}

func showOK(show string, waiting, running bool) bool {
	switch show {
	case "running":
		return running
	case "waiting":
		return waiting
	case "not":
		return !running && !waiting
	}
	return true
}

func chatWaitRun(t data.Thread) (bool, bool) {
	w := data.IsWaiting(t)
	return w, t.Status == "running" && !w
}

// orderedThreads is the chat rows in the chosen order with Show applied; settled chats (shown only when asked) come last.
func orderedThreads(ts []data.Thread, showSettled bool, o listOrd) (items []list.Item, settled int) {
	var open, set []data.Thread
	for _, t := range ts {
		if t.Settled {
			settled++
			if !showSettled {
				continue
			}
		}
		if w, r := chatWaitRun(t); !showOK(o.show(), w, r) {
			continue
		}
		if t.Settled {
			set = append(set, t)
		} else {
			open = append(open, t)
		}
	}
	for _, g := range [][]data.Thread{open, set} {
		sortThreads(g, o)
		for _, t := range g {
			items = append(items, chatItem{t})
		}
	}
	return items, settled
}

func sortThreads(ts []data.Thread, o listOrd) {
	sort.SliceStable(ts, func(i, j int) bool {
		a, b := ts[i], ts[j]
		switch o.order(false) {
		case "recent":
			if o.Dir == 1 {
				return a.UpdatedAt.Before(b.UpdatedAt)
			}
		case "title":
			x, y := strings.ToLower(a.Title), strings.ToLower(b.Title)
			if o.Dir == 1 {
				return x > y
			}
			return x < y
		default:
			wa, ra := chatWaitRun(a)
			wb, rb := chatWaitRun(b)
			if ga, gb := statusGroup(wa, ra, o.Dir), statusGroup(wb, rb, o.Dir); ga != gb {
				return ga < gb
			}
		}
		return a.UpdatedAt.After(b.UpdatedAt) // inside a status group, and Last active newest first
	})
}

// agentsFlat: any order but Tree, any Show but All, or a text filter turns the tree into a flat list.
func (m Model) agentsFlat() bool {
	return m.ordAgents.order(true) != "tree" || m.ordAgents.show() != "all" || m.agents.FilterState() != list.Unfiltered
}

// orderedAgents is the flat agent rows: Show applied, in the chosen order (tree order for Tree).
func orderedAgents(as []data.Agent, o listOrd) []vrow {
	var out []vrow
	for i, a := range as {
		if showOK(o.show(), a.Status == "waiting", a.Status == "running") {
			out = append(out, vrow{idx: i, a: a})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].a, out[j].a
		switch o.order(true) {
		case "status":
			ga, gb := statusGroup(a.Status == "waiting", a.Status == "running", o.Dir), statusGroup(b.Status == "waiting", b.Status == "running", o.Dir)
			if ga != gb {
				return ga < gb
			}
			return a.StartedAt.After(b.StartedAt)
		case "started":
			if o.Dir == 1 {
				return a.StartedAt.Before(b.StartedAt)
			}
			return a.StartedAt.After(b.StartedAt)
		case "work":
			if o.Dir == 1 {
				return a.WorkTime < b.WorkTime
			}
			return a.WorkTime > b.WorkTime
		case "title":
			x, y := strings.ToLower(agentText(a)), strings.ToLower(agentText(b))
			if o.Dir == 1 {
				return x > y
			}
			return x < y
		}
		return false
	})
	return out
}

func agentText(a data.Agent) string {
	if a.BoardID != "" {
		return a.BoardID
	}
	return a.Title
}

// setRows replaces a list's rows; a kept text filter is applied again at once, so the list never shows empty in between.
func setRows(l *list.Model, items []list.Item) tea.Cmd {
	cmd := l.SetItems(items)
	if l.FilterState() == list.FilterApplied {
		l.SetFilterText(l.FilterValue())
		return nil
	}
	return cmd
}

// filterText is a list's text filter while one is typed or kept.
func filterText(l list.Model) string {
	if l.FilterState() == list.Unfiltered {
		return ""
	}
	return l.FilterValue()
}

// ordLabel is a list's bottom label (DESIGN.md 7.1): "M of T" while Show or a text filter is on, else "N of M" when rows are
// hidden; the summary; for Chats the settled field.
func ordLabel(o listOrd, agents bool, text string, shown, total, rows, settled int, showSettled bool, w int) string {
	var f []bfield
	switch {
	case o.show() != "all" || text != "":
		f = append(f, bfield{pr: 1, keep: true, segs: []seg{{t: fmt.Sprintf("%d of %d", shown, total), st: sMuted}}})
	case shown > rows:
		f = append(f, bfield{pr: 1, keep: true, segs: []seg{{t: fmt.Sprintf("%d of %d", rows, shown), st: sMuted}}})
	}
	def := "status"
	if agents {
		def = "tree"
	}
	sh, od := showWords[o.show()], ""
	if ord := o.order(agents); ord != "tree" && (ord != def || o.Dir == 1) {
		od = sumLong[ord][o.Dir]
	}
	if t := strings.Trim(sh+", "+od, ", "); t != "" {
		x := bfield{pr: 2, flex: true, segs: []seg{{t: t, st: sMuted}}}
		short := sh
		if short == "" && od != "" {
			short = sumShort[o.order(agents)][o.Dir]
		}
		if short != t {
			x.short = []seg{{t: short, st: sMuted}}
		}
		f = append(f, x)
	}
	if settled > 0 {
		x := bfield{pr: 3}
		if showSettled {
			x.segs = []seg{{t: "s hides settled", st: sMuted}}
		} else {
			x.segs = []seg{{t: fmt.Sprintf("%d settled, s shows", settled), st: sMuted}}
			x.short = []seg{{t: fmt.Sprintf("%d settled", settled), st: sMuted}}
		}
		f = append(f, x)
	}
	return segText(giveWay(f, w, seg{t: "  "}))
}

// emptyLines say what a list's filter is and how to clear it, when it matches nothing (DESIGN.md 7.12).
func emptyLines(kind string, o listOrd, text string) [][2]interface{} {
	var what []string
	if o.show() != "all" {
		what = append(what, showNames[o.show()])
	}
	if text != "" {
		what = append(what, fmt.Sprintf("%q", text))
	}
	fix := "Press o to change Show."
	switch {
	case text != "" && o.show() != "all":
		fix = "Press esc to clear the text, or o to change Show."
	case text != "":
		fix = "Press esc to clear the text."
	}
	return [][2]interface{}{{"No " + kind + " match " + strings.Join(what, " and ") + ".", sFg}, {fix, sMuted}}
}

// ---- the menu ----

// orderMenu is the order and filter menu: three groups, a cursor in one of them.
type orderMenu struct {
	agents     bool
	stats      bool // Stats: groups Sort and Scope (git-stats 4.3.a)
	group, cur int
}

type menuGroup struct {
	head  string
	keys  []string // the choice ids
	names []string
	on    int // the current choice
	none  string
}

func (m Model) menuGroups() []menuGroup {
	if m.menu.stats {
		return m.statsMenuGroups()
	}
	agents := m.menu.agents
	o := m.ordChats
	orders := chatOrders
	if agents {
		o, orders = m.ordAgents, agentOrders
	}
	var g [3]menuGroup
	g[0] = menuGroup{head: "Order by", keys: orders}
	for i, k := range orders {
		g[0].names = append(g[0].names, ordNames[k])
		if k == o.order(agents) {
			g[0].on = i
		}
	}
	g[1] = menuGroup{head: "Direction", on: o.Dir, none: "Tree has no direction"}
	if d, ok := dirNames[o.order(agents)]; ok {
		g[1].keys, g[1].names = []string{"0", "1"}, d[:]
	}
	g[2] = menuGroup{head: "Show", keys: shows}
	for i, k := range shows {
		g[2].names = append(g[2].names, showNames[k])
		if k == o.show() {
			g[2].on = i
		}
	}
	return g[:]
}

// openMenu opens the menu for the focused list (order.menu).
func (m *Model) openMenu() (tea.Cmd, bool) {
	m.menu = &orderMenu{agents: m.focus == pAgents, stats: m.focus == pView && m.tab() == "stats"}
	m.menu.cur = m.menuGroups()[0].on
	m.overlay = ovPicker
	return nil, true
}

// menuMove moves the cursor in the menu's group.
func (m *Model) menuMove(d int) {
	n := len(m.menuGroups()[m.menu.group].keys)
	m.menu.cur = max(0, min(n-1, m.menu.cur+d))
}

// menuGroupStep moves to the next or previous group, skipping Direction while it has no choices.
func (m *Model) menuGroupStep(d int) {
	gs := m.menuGroups()
	for range gs {
		m.menu.group = (m.menu.group + d + len(gs)) % len(gs)
		if len(gs[m.menu.group].keys) > 0 {
			break
		}
	}
	m.menu.cur = gs[m.menu.group].on
}

// menuPick applies the choice under the cursor at once and saves it.
func (m *Model) menuPick() tea.Cmd {
	g := m.menuGroups()[m.menu.group]
	if len(g.keys) == 0 {
		return nil
	}
	if m.menu.stats {
		return m.statsMenuPick()
	}
	o := &m.ordChats
	if m.menu.agents {
		o = &m.ordAgents
	}
	k := g.keys[m.menu.cur]
	switch m.menu.group {
	case 0:
		if k != o.order(m.menu.agents) {
			o.Order, o.Dir = k, 0
		}
	case 1:
		o.Dir = m.menu.cur
	case 2:
		o.Show = k
	}
	var cmd tea.Cmd
	if m.menu.agents { // a new order or Show starts at its first row, so its top is in view
		m.agentSel = ""
		cmd = m.syncAgents()
		m.agents.Select(0)
		m.noteAgentSel()
	} else {
		cmd = m.rebuildChats()
		m.chats.Select(0)
	}
	return tea.Batch(cmd, m.saveState())
}

// saveState writes state.json with every kept setting.
func (m *Model) saveState() tea.Cmd {
	if err := saveState(m.o.StatePath, m.appState()); err != nil {
		return m.flash("couldn't save state.json: "+oneLine(err.Error()), true)
	}
	return nil
}

// noteFilter keeps a list's text filter in state.json once it is kept or cleared.
func (m *Model) noteFilter(id int) tea.Cmd {
	l, o := m.chats, &m.ordChats
	if id == lAgents {
		l, o = m.agents, &m.ordAgents
	}
	if l.FilterState() == list.Filtering || filterText(l) == o.Text {
		return nil
	}
	o.Text = filterText(l)
	return m.saveState()
}

// menuCount is how many rows a Show choice leaves (the settled rule and the text applied).
func (m Model) menuCount(show string) int {
	if m.menu.agents {
		n := 0
		for _, v := range orderedAgents(m.tree.Agents, listOrd{Show: show}) {
			if textHit(agentItem{a: v.a}.FilterValue(), filterText(m.agents)) {
				n++
			}
		}
		return n
	}
	items, _ := orderedThreads(m.threads, m.showSettled, listOrd{Show: show})
	n := 0
	for _, it := range items {
		if textHit(it.FilterValue(), filterText(m.chats)) {
			n++
		}
	}
	return n
}

func textHit(s, q string) bool { return strings.Contains(strings.ToLower(s), strings.ToLower(q)) }

// menuBlock draws the menu centred in a w by h area, which it clears.
func (m Model) menuBlock(w, h int) []string {
	gs := m.menuGroups()
	bh := 2 + len(gs) - 1
	for _, g := range gs {
		bh += 1 + max(1, len(g.names))
	}
	bw := min(36, w-4)
	var body []string
	for gi, g := range gs {
		if gi > 0 {
			body = append(body, "")
		}
		hs := sMuted
		if gi == m.menu.group {
			hs = sFgB
		}
		body = append(body, inset(cols(bw-4, false, false, ce(g.head, hs)), bw-2))
		if len(g.names) == 0 {
			body = append(body, inset(cols(bw-4, false, false, ce(g.none, sMuted)), bw-2))
			continue
		}
		for i, name := range g.names {
			n := ""
			if gi == 2 {
				n = fmt.Sprint(m.menuCount(g.keys[i]))
			}
			mark := ""
			if i == g.on {
				mark = " ✓"
			}
			body = append(body, cols(bw-2, gi == m.menu.group && i == m.menu.cur, true, sp(1), cs(name, sFg), cw(n, sMuted, 4).right(), cw(mark, sFgB, 2), sp(1)))
		}
	}
	title := "Order and filter chats"
	switch {
	case m.menu.stats:
		title = "Order and scope stats"
	case m.menu.agents:
		title = "Order and filter agents"
	}
	return overlay(w, h, box(bw, bh, title, "", true, body), (w-bw)/2, max(1, (h-bh)/2))
}
