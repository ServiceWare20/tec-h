package ui

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
)

// Stats view: Chats and Sub-agents, sorted by the owner's four sorts, and the token column (git-stats 4.3, 4.4;
// DESIGN.md 7.16, 7.17).

type statItem struct {
	c     data.ChatStats
	label string // the machine, for All machines
}

func (i statItem) FilterValue() string { return i.c.Title }

type agStatItem struct{ a data.AgentStats }

func (i agStatItem) FilterValue() string {
	return i.a.Title + " " + i.a.Role + " " + i.a.BoardID + " " + i.a.ChatTitle
}

// tok prints a token count: 950, 12.3k, 410k, 4.1M, 1.2B.
func tok(n int64) string {
	f := float64(n)
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 100_000:
		return fmt.Sprintf("%.1fk", f/1e3)
	case n < 1_000_000:
		return fmt.Sprintf("%.0fk", math.Round(f/1e3))
	case n < 100_000_000:
		return fmt.Sprintf("%.1fM", f/1e6)
	case n < 1_000_000_000:
		return fmt.Sprintf("%.0fM", math.Round(f/1e6))
	}
	return fmt.Sprintf("%.1fB", f/1e9)
}

// usd prints a cost~: ~$0.42, ~$12, ~$1.2k; unpriced ~?; priced at the dearest model ≤~$….
func usd(c data.Cost) string {
	if !c.Known {
		return "~?"
	}
	s := fmt.Sprintf("~$%.2f", c.USD)
	switch {
	case c.USD >= 1000:
		s = fmt.Sprintf("~$%.1fk", c.USD/1000)
	case c.USD >= 10:
		s = fmt.Sprintf("~$%.0f", math.Round(c.USD))
	}
	if c.Upper {
		return "≤" + s
	}
	return s
}

func addCost(a, b data.Cost) data.Cost {
	return data.Cost{USD: a.USD + b.USD, Known: a.Known && b.Known, Upper: a.Upper || b.Upper}
}

func chatTok(c data.ChatStats) (int64, bool) {
	return c.Own.Total() + c.Agents.Total(), c.Own.Partial || c.Agents.Partial
}

// noTokens: no finished turn yet, so the row says "-", never 0.
func noTokens(c data.ChatStats) bool { t, _ := chatTok(c); return t == 0 && c.Turns == 0 }

func tokText(n int64, partial bool) string {
	if partial {
		return tok(n) + "+"
	}
	return tok(n)
}

var sortNames = map[string]string{"running": "Running first", "tokens": "Most tokens", "cost": "Highest cost~", "newest": "Newest"}
var scopeNames = map[string]string{"project": "This project", "all": "All projects", "machines": "All machines"}

func (o statsOrd) sort() string {
	if o.Sort == "" {
		return "running"
	}
	return o.Sort
}

func (o statsOrd) scope() string {
	if o.Scope == "" {
		return "project"
	}
	return o.Scope
}

func runningFirst(status string) int {
	if status == "running" || status == "waiting" {
		return 0
	}
	return 1
}

func sortStats(cs []statItem, by string) {
	sort.SliceStable(cs, func(i, j int) bool {
		a, b := cs[i].c, cs[j].c
		switch by {
		case "tokens":
			x, _ := chatTok(a)
			y, _ := chatTok(b)
			if x != y {
				return x > y
			}
		case "cost":
			x, y := addCost(a.OwnCost, a.AgentsCost).USD, addCost(b.OwnCost, b.AgentsCost).USD
			if x != y {
				return x > y
			}
		case "running":
			if ga, gb := runningFirst(a.Status), runningFirst(b.Status); ga != gb {
				return ga < gb
			}
		}
		return a.UpdatedAt.After(b.UpdatedAt)
	})
}

// fillStats lists the chats of the Stats scope in the chosen sort and keeps the selected chat.
func (m *Model) fillStats() tea.Cmd {
	var rows []statItem
	for _, k := range m.statsKeys() {
		lb, _, _ := strings.Cut(k, "|")
		if r := m.vw.stats[k]; r != nil {
			for _, c := range r.rows {
				rows = append(rows, statItem{c, lb})
			}
		}
	}
	sortStats(rows, m.st.Stats.sort())
	items := make([]list.Item, len(rows))
	for i, r := range rows {
		items[i] = r
	}
	sel := ""
	if it, ok := m.vw.statsL.SelectedItem().(statItem); ok {
		sel = it.c.ThreadID
	}
	cmd := setRows(&m.vw.statsL, items)
	for i, it := range m.vw.statsL.VisibleItems() {
		if it.(statItem).c.ThreadID == sel {
			m.vw.statsL.Select(i)
		}
	}
	return tag(lStats, cmd)
}

func agentWork(a data.AgentStats, now time.Time) time.Duration {
	if a.WorkTime == 0 && a.Status == "running" && !a.StartedAt.IsZero() {
		return now.Sub(a.StartedAt)
	}
	return a.WorkTime
}

func (m *Model) fillAgStats() tea.Cmd {
	rows := append([]data.AgentStats(nil), m.vw.agRows...)
	by := m.st.Stats.sort()
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		switch by {
		case "tokens":
			if x, y := a.Tok.Total(), b.Tok.Total(); x != y {
				return x > y
			}
		case "cost":
			if a.Cost.USD != b.Cost.USD {
				return a.Cost.USD > b.Cost.USD
			}
		case "running":
			if ga, gb := runningFirst(a.Status), runningFirst(b.Status); ga != gb {
				return ga < gb
			}
		}
		return a.StartedAt.After(b.StartedAt)
	})
	items := make([]list.Item, len(rows))
	for i, r := range rows {
		items[i] = agStatItem{r}
	}
	sel := ""
	if it, ok := m.vw.agStatsL.SelectedItem().(agStatItem); ok {
		sel = it.a.ThreadID
	}
	cmd := setRows(&m.vw.agStatsL, items)
	for i, it := range m.vw.agStatsL.VisibleItems() {
		if it.(agStatItem).a.ThreadID == sel {
			m.vw.agStatsL.Select(i)
		}
	}
	return tag(lAgStats, cmd)
}

func statCols(iw int, c *data.ChatStats, now time.Time) []cell {
	wide, mid := iw >= 100, iw >= 60
	var cells []cell
	if c == nil {
		cells = []cell{sp(1), cw("", sMuted, 2), cs("chat", sMuted)}
		if wide {
			cells = append(cells, cw("model", sMuted, 11))
		}
		cells = append(cells, cw("tokens", sMuted, 8).right(), cw("cost~", sMuted, 9).right())
		if mid {
			cells = append(cells, cw("work", sMuted, 6).right())
		}
		if wide {
			cells = append(cells, cw("turns", sMuted, 6).right())
		}
		if mid {
			cells = append(cells, cw("agents", sMuted, 7).right())
		}
		if wide {
			cells = append(cells, cw("age", sMuted, 5).right())
		}
		return cells
	}
	g, _, st := statusLook(c.Status)
	t, p := chatTok(*c)
	tt, ct, ts := tokText(t, p), usd(addCost(c.OwnCost, c.AgentsCost)), sFg
	work := workDur(c.Work)
	if noTokens(*c) {
		tt, ct, ts, work = "-", "-", sMuted, ""
	}
	cells = []cell{sp(1), cw(g, st, 2), cs(c.Title, sFg)}
	if wide {
		cells = append(cells, cw(shortModel(c.Model), sMuted, 11))
	}
	cells = append(cells, cw(tt, ts, 8).right(), cw(ct, ts, 9).right())
	if mid {
		cells = append(cells, cw(work, sMuted, 6).right())
	}
	if wide {
		cells = append(cells, cw(fmt.Sprint(c.Turns), sMuted, 6).right())
	}
	if mid {
		ag := ""
		if c.AgentCount > 0 {
			ag = fmt.Sprint(c.AgentCount)
		}
		cells = append(cells, cw(ag, sMuted, 7).right())
	}
	if wide {
		cells = append(cells, cw(ago(c.UpdatedAt, now), sMuted, 5).right())
	}
	return cells
}

func (d rowDelegate) statRow(it statItem, iw int, sel bool) string {
	return cols(iw, sel, d.focus, statCols(iw, &it.c, d.now)...)
}

func agentTask(a data.Agent) (string, string) {
	if a.BoardID != "" {
		return a.BoardID, a.Role
	}
	if a.Role == "" {
		return a.Title, "agent"
	}
	return a.Title, a.Role
}

func agStatCols(iw int, a *data.AgentStats, now time.Time) []cell {
	wide, mid := iw >= 100, iw >= 60
	if a == nil {
		cells := []cell{sp(1), cw("", sMuted, 2)}
		if wide {
			cells = append(cells, cw("status", sMuted, 12))
		}
		cells = append(cells, cs("task, role", sMuted))
		if mid {
			cells = append(cells, cw("model", sMuted, 11))
		}
		if wide {
			cells = append(cells, cw("chat", sMuted, 24), cw("start", sMuted, 6).right())
		}
		cells = append(cells, cw("work", sMuted, 6).right(), cw("tokens", sMuted, 10).right())
		if mid {
			cells = append(cells, cw("cost~", sMuted, 8).right())
		}
		return cells
	}
	g, word, st := agentStatus(a.Status)
	task, role := agentTask(a.Agent)
	cells := []cell{sp(1), cw(g, st, 2)}
	if wide {
		cells = append(cells, cw(word, st, 12)) // "interrupted" and a space
	}
	fixed := 3 + 6 + 10 + map[bool]int{true: 12 + 30}[wide] + map[bool]int{true: 19}[mid]
	n := min(rlen(task), max(0, iw-fixed))
	cells = append(cells, cw(task, sFg, n), cs(" "+role, sMuted))
	if mid {
		cells = append(cells, cw(shortModel(a.Model), sMuted, 11))
	}
	if wide {
		start := ""
		if !a.StartedAt.IsZero() {
			start = a.StartedAt.In(now.Location()).Format("15:04")
		}
		cells = append(cells, cw(" "+cut(a.ChatTitle, 22), sMuted, 24), cw(start, sMuted, 6).right())
	}
	tt, ct, ts := tok(a.Tok.Total()), usd(a.Cost), sFg
	if a.Source == "parent" {
		tt, ct, ts = "in parent", "~?", sMuted
	}
	cells = append(cells, cw(workDur(agentWork(*a, now)), sMuted, 6).right(), cw(tt, ts, 10).right())
	if mid {
		cells = append(cells, cw(ct, ts, 8).right())
	}
	return cells
}

func (d rowDelegate) agStatRow(it agStatItem, iw int, sel bool) string {
	return cols(iw, sel, d.focus, agStatCols(iw, &it.a, d.now)...)
}

// statsDown are the machines whose stats could not be read in All machines.
func (m Model) statsDown() []string {
	var out []string
	if m.st.Stats.scope() != "machines" {
		return nil
	}
	for _, k := range m.statsKeys() {
		lb, _, _ := strings.Cut(k, "|")
		if r := m.vw.stats[k]; r != nil && r.err != "" {
			if b := m.backendByLabel(lb); b != nil {
				out = append(out, machineName(b))
			}
		}
	}
	return out
}

func (m Model) statsTotal(iw int) []cell {
	var t int64
	partial := false
	cost := data.Cost{Known: true}
	var work time.Duration
	agents := 0
	items := m.vw.statsL.Items()
	for _, it := range items {
		c := it.(statItem).c
		x, p := chatTok(c)
		t, partial, cost, work, agents = t+x, partial || p, addCost(cost, addCost(c.OwnCost, c.AgentsCost)), work+c.Work, agents+c.AgentCount
	}
	lab := fmt.Sprintf("Total  %d chats", len(items))
	if down := m.statsDown(); len(down) > 0 {
		lab = "Total, " + strings.Join(down, ", ") + " not counted"
	}
	wide, mid := iw >= 100, iw >= 60
	cells := []cell{cw("", sFg, 3), cs(lab, sFgB)}
	if wide {
		cells = append(cells, cw("", sFg, 11))
	}
	cells = append(cells, cw(tokText(t, partial), sFgB, 8).right(), cw(usd(cost), sFgB, 9).right())
	if mid {
		cells = append(cells, cw(workDur(work), sFgB, 6).right())
	}
	if wide {
		cells = append(cells, cw("", sFg, 6))
	}
	if mid {
		cells = append(cells, cw(fmt.Sprint(agents), sFgB, 7).right())
	}
	if wide {
		cells = append(cells, cw("", sFg, 5))
	}
	return cells
}

func (m Model) agTotal(iw int) []cell {
	var t int64
	cost := data.Cost{Known: true}
	run, nd := 0, 0
	items := m.vw.agStatsL.Items()
	for _, it := range items {
		a := it.(agStatItem).a
		if a.Status == "running" {
			run++
		}
		if a.Source == "parent" {
			nd++
			continue
		}
		t, cost = t+a.Tok.Total(), addCost(cost, a.Cost)
	}
	wide, mid := iw >= 100, iw >= 60
	cells := []cell{cw("", sFg, 3)}
	if wide {
		cells = append(cells, cw("", sFg, 12))
	}
	cells = append(cells, cs(fmt.Sprintf("Total  %d agents, %d running, %d in parent", len(items), run, nd), sFgB))
	if mid {
		cells = append(cells, cw("", sFg, 11))
	}
	if wide {
		cells = append(cells, cw("", sFg, 30))
	}
	cells = append(cells, cw("", sFg, 6), cw(tok(t), sFgB, 10).right())
	if mid {
		cells = append(cells, cw(usd(cost), sFgB, 8).right())
	}
	return cells
}

func (m Model) statDetail(c data.ChatStats, iw int) []string {
	g, word, st := statusLook(c.Status)
	l1 := detailLine(iw, []seg{{t: c.Title + "  ", st: sFgB}, {t: g + " " + word, st: st}, {t: fmt.Sprintf("  %d turns  %s work  %s · %s", c.Turns, workDur(c.Work), c.Provider, shortModel(c.Model)), st: sMuted}})
	if noTokens(c) {
		return []string{l1, detailLine(iw, []seg{{t: "No token data for this chat.", st: sFg}}), detailLine(iw, []seg{{t: "T3 records tokens per turn; this chat has no finished turn yet.", st: sMuted}})}
	}
	split := fmt.Sprintf("  %s cache read, %s cache write, %s out", tok(c.Own.Cached), tok(c.Own.CacheWrite), tok(c.Own.Output))
	if c.Own.Partial {
		split += "; some turns report no usage, so + marks a floor"
	}
	l2 := detailLine(iw, []seg{{t: "own ", st: sMuted}, {t: tokText(c.Own.Total(), c.Own.Partial) + " " + usd(c.OwnCost), st: sFg}, {t: split, st: sMuted}})
	l3 := detailLine(iw, []seg{{t: "no agents", st: sMuted}})
	if c.AgentCount > 0 {
		from := fmt.Sprintf("  from %d", c.AgentCount)
		if c.AgentsNoData > 0 {
			from += fmt.Sprintf(", %d in parent  ·  provider counted %s inside agents (not added)", c.AgentsNoData, tok(c.ProviderInside))
		}
		l3 = detailLine(iw, []seg{{t: "agents ", st: sMuted}, {t: tokText(c.Agents.Total(), c.Agents.Partial) + " " + usd(c.AgentsCost), st: sFg}, {t: from, st: sMuted}})
	}
	return []string{l1, l2, l3}
}

func (m Model) agDetail(a data.AgentStats, iw int) []string {
	task, role := agentTask(a.Agent)
	g, word, st := agentStatus(a.Status)
	l3 := []seg{{t: tok(a.Tok.Total()) + " " + usd(a.Cost), st: sFg}, {t: "  " + tok(a.Tok.Cached) + " cache read; from its Claude Code transcript", st: sMuted}}
	if a.Source == "turns" {
		l3[1].t = "  " + tok(a.Tok.Cached) + " cache read; from its own turns"
	}
	if a.Source == "parent" {
		l3 = []seg{{t: "in parent", st: sMuted}, {t: "  no transcript of its own, so its tokens are inside its parent chat's numbers", st: sMuted}}
	}
	return []string{detailLine(iw, []seg{{t: task + " ", st: sFgB}, {t: role + "  ", st: sMuted}, {t: a.Goal, st: sFg}}),
		detailLine(iw, []seg{{t: g + " " + word, st: st}, {t: "  " + a.Provider + " · " + shortModel(a.Model) + "  in ", st: sMuted}, {t: a.ChatTitle, st: sFg}}),
		detailLine(iw, l3)}
}

func (m Model) selStat() (statItem, bool) {
	it, ok := m.vw.statsL.SelectedItem().(statItem)
	return it, ok
}

func (m Model) selAgStat() (data.AgentStats, bool) {
	it, ok := m.vw.agStatsL.SelectedItem().(agStatItem)
	return it.a, ok
}

// statsOpen is enter in Stats: a chat opens in the Chats view on its machine; an agent's thread opens read-only (7.7).
func (m *Model) statsOpen() (tea.Cmd, bool) {
	if m.views.StatsAgents {
		a, ok := m.selAgStat()
		if !ok || m.loadedBE == nil {
			return nil, false
		}
		cmd := m.openViewChat(m.loadedBE, a.ChatID, a.ChatTitle, m.loadedPath())
		open, _ := m.openThread(a.ThreadID, a.Title)
		return tea.Batch(cmd, open), true
	}
	it, ok := m.selStat()
	if !ok {
		return nil, false
	}
	return m.openViewChat(m.backendByLabel(it.label), it.c.ThreadID, it.c.Title, it.c.Project), true // its own project: All projects lists others
}

// toggleSubAgents is A: Sub-agents on or off, remembered (4.3).
func (m *Model) toggleSubAgents() tea.Cmd {
	m.views.StatsAgents = !m.views.StatsAgents
	return m.setView("stats")
}

// toggleTokens is S: the token column on Chats and agent rows, remembered (4.4).
func (m *Model) toggleTokens() tea.Cmd {
	m.views.StatsRows = !m.views.StatsRows
	msg := "Token column off"
	if m.views.StatsRows {
		msg = "Token column on"
		m.markViewDue()
	}
	return tea.Batch(m.saveState(), m.flash(msg, false), m.rebuildChats(), m.syncAgents(), m.pump())
}

// chatTokens is each chat's tokens for the Chats rows while the token column is on, and the project total.
func (m Model) chatTokens() (map[string]string, string) {
	if !m.views.StatsRows {
		return nil, ""
	}
	r := m.vw.stats[m.projectKey()]
	if r == nil || !r.have {
		return map[string]string{}, ""
	}
	out := map[string]string{}
	var sum int64
	for _, c := range r.rows {
		t, p := chatTok(c)
		sum += t
		out[c.ThreadID] = tokText(t, p)
		if noTokens(c) {
			out[c.ThreadID] = "-"
		}
	}
	return out, tok(sum) + "+"
}

// agentTokens is each sub-agent's tokens for the agent pane rows; "parent" for one with no numbers of its own.
func (m Model) agentTokens() map[string]string {
	if !m.views.StatsRows {
		return nil
	}
	out := map[string]string{}
	if m.vw.agKey == m.projectKey() {
		for _, a := range m.vw.agRows {
			out[a.ThreadID] = tok(a.Tok.Total())
			if a.Source == "parent" {
				out[a.ThreadID] = "parent"
			}
		}
	}
	return out
}

// statsMenuGroups are the order menu's groups on Stats: Sort and Scope (DESIGN.md 7.16).
func (m Model) statsMenuGroups() []menuGroup {
	g := []menuGroup{{head: "Sort", keys: statsSorts}, {head: "Scope", keys: statsScopes}}
	for i, k := range statsSorts {
		g[0].names = append(g[0].names, sortNames[k])
		if k == m.st.Stats.sort() {
			g[0].on = i
		}
	}
	for i, k := range statsScopes {
		g[1].names = append(g[1].names, scopeNames[k])
		if k == m.st.Stats.scope() {
			g[1].on = i
		}
	}
	return g
}

// statsMenuPick applies a Sort or Scope choice at once and saves it.
func (m *Model) statsMenuPick() tea.Cmd {
	g := m.statsMenuGroups()[m.menu.group]
	k := g.keys[m.menu.cur]
	if m.menu.group == 0 {
		m.st.Stats.Sort = k
		if k == "running" {
			m.st.Stats.Sort = ""
		}
	} else {
		m.st.Stats.Scope = k
		if k == "project" {
			m.st.Stats.Scope = ""
		}
	}
	m.markViewDue()
	cmd := tea.Batch(m.fillStats(), m.fillAgStats())
	m.vw.statsL.Select(0)
	m.vw.agStatsL.Select(0)
	return tea.Batch(cmd, m.saveState(), m.pump(), m.startSpin())
}

func (m Model) statsLabel() string {
	s := sortNames[m.st.Stats.sort()]
	if m.views.StatsAgents {
		return fmt.Sprintf("%d agents  ·  %s", len(m.vw.agStatsL.Items()), s)
	}
	return s + "  ·  " + strings.ToLower(scopeNames[m.st.Stats.scope()])
}
