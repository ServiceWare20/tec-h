package ui

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type projItem struct {
	p  data.Project
	be data.Backend
}

func (i projItem) FilterValue() string { return i.p.Title + " " + i.p.Path }

type chatItem struct{ t data.Thread }

func (i chatItem) FilterValue() string { return i.t.Title }

// modelItem is a model row of the picker: a Favorites row (number, provider column) or a provider's row (star).
type modelItem struct {
	c                   data.ModelChoice
	m                   data.CatModel
	prov, num           string
	fav, chosen, favRow bool
}

func (i modelItem) FilterValue() string { return i.m.Name + " " + i.prov }

type cmdItem struct{ a Action }

func (i cmdItem) FilterValue() string { return i.a.Desc + " " + i.a.ID + " " + i.a.Group }

// agentItem is one visible row of the agent tree, or of the flat list (no lines, no mark) while an order or filter is on.
type agentItem struct {
	a           data.Agent
	lines, mark string
	flat        bool
}

func (i agentItem) FilterValue() string { return i.a.Title + " " + i.a.Role + " " + i.a.BoardID }

// rowDelegate draws every list's rows; the context fields are set before each render.
type rowDelegate struct {
	focus      bool
	now        time.Time
	home       string
	keysOf     func(id string) []string
	treeAt     time.Time
	cmdKeyW    int
	tagW       int                       // machine tag column of project rows; 0 outside All machines
	wait       map[string][]data.Request // waiting requests by thread id while waiting details are on; nil when off
	live       bool                      // live info columns on chat and agent rows
	motion     bool                      // row animation (view.motion)
	tick       int                       // the spinner's tick count, the animation's clock
	chatGuard  map[string]data.ChatLoad  // Guard per-chat loads for Chats list
	chatRSS    bool                      // RSS-only fallback on Chats machine
	agentGuard map[string]data.ChatLoad  // Guard per-chat loads for Agents pane
	agentRSS   bool                      // RSS-only fallback on Agents machine
	mach       string                    // the machine rowFullText names: the chat list's, or the picker's provider name
	toks       map[string]string         // each chat's tokens while the token column is on (stats.rows); nil when off
	agToks     map[string]string         // each sub-agent's tokens, the same
	vd         viewDraw                  // the Git, Stats and Apps rows' widths
}

func (rowDelegate) Height() int                         { return 1 }
func (rowDelegate) Spacing() int                        { return 0 }
func (rowDelegate) Update(tea.Msg, *list.Model) tea.Cmd { return nil }

func (d rowDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	sel := index == m.Index()
	iw := m.Width()
	var s string
	switch it := item.(type) {
	case projItem:
		s = d.projRow(it, iw, sel)
	case chatItem:
		s = d.chatRow(it.t, iw, sel)
	case modelItem:
		ck := map[bool]string{true: " ✓"}[it.chosen]
		if it.favRow {
			num := "  "
			if it.num != "" {
				num = it.num + " "
			}
			s = cols(iw, sel, d.focus, sp(1), cw(num, sFgB, 2), cs(it.m.Name, sFg), sp(1), cw(it.prov, sMuted, max(0, min(12, iw-24))), cw(ck, sFgB, 2), sp(1))
		} else {
			s = cols(iw, sel, d.focus, sp(1), cs(it.m.Name, sFg), cw(map[bool]string{true: " *"}[it.fav], sFgB, 2), cw(ck, sFgB, 2), sp(1))
		}
	case cmdItem:
		ks := d.keysOf(it.a.ID)
		s = cols(iw, sel, true, sp(1), cs(it.a.Desc, sFg), cw(" "+it.a.ID, sMuted, 17), cw(" "+strings.Join(keyLabels(ks), "/"), sFgB, 11).right(), sp(1))
	case agentItem:
		s = d.agentRow(it, iw, sel)
	case commitItem:
		s = d.commitRow(it, iw, sel)
	case branchItem:
		s = d.branchRow(it, iw, sel)
	case prItem:
		s = d.prRow(it, iw, sel)
	case statItem:
		s = d.statRow(it, iw, sel)
	case agStatItem:
		s = d.agStatRow(it, iw, sel)
	case appItem:
		s = d.appRow(it, iw, sel)
	}
	fmt.Fprint(w, s)
}

func (d rowDelegate) projRow(it projItem, iw int, sel bool) string {
	p := it.p
	wide := iw+2 >= 60
	path := homePath(p.Path, d.home)
	var tag cell
	tw := 0
	if d.tagW > 0 {
		tw = d.tagW + 1
		tag = cw(" "+machineName(it.be), sMuted, tw)
	}
	if wide {
		cells := []cell{sp(1), cw(p.Title, sFgB, 21), sp(1), cs(fish(path, iw-33-tw), sMuted).left()}
		if tw > 0 {
			cells = append(cells, tag)
		}
		return cols(iw, sel, d.focus, append(cells, cw(fmt.Sprint(p.ThreadCount), sMuted, 4).right(), cw(ago(p.LastActive, d.now), sMuted, 5).right(), sp(1))...)
	}
	if tw > 0 { // the tag tells the remote machine's GAMMA from this Mac's, so the count gives way (7.12)
		return cols(iw, sel, d.focus, sp(1), cw(p.Title, sFgB, 10), sp(1), cs(fish(path, iw-13-d.tagW), sMuted).left(), tag, sp(1))
	}
	return cols(iw, sel, d.focus, sp(1), cw(p.Title, sFgB, 12), sp(1), cs(fish(path, 12), sMuted).left(),
		cw(fmt.Sprint(p.ThreadCount), sMuted, 3).right(), sp(1))
}

func (d rowDelegate) chatRow(t data.Thread, iw int, sel bool) string {
	g, _, st := threadStatus(t)
	g, st = d.animate(g, st)
	title := sFgB // a name is fg bold (2.1.c); a settled title is its state
	if t.Settled {
		title = sMuted
	}
	long, short := "", ""
	if d.wait != nil && data.IsWaiting(t) {
		long, short = waitText(d.wait[t.ID])
	}
	cl, hasLoad := d.chatGuard[t.ID]
	over := hasLoad && cl.Over
	rss := d.chatRSS || (hasLoad && cl.RSSOnly)
	wide := iw+2 >= 60

	// Live on: every row with a ChatLoad shows memory and CPU (age gives way narrow; model gives way wide).
	// Precedence: Over always suppresses ask; Live + Waiting + Over keeps Live numbers and drops ask; when not over, ask wins over Live.
	if d.live && (long == "" || over) {
		mf := sMuted
		if over {
			mf = sErr
		}
		rssSuf := ""
		if rss {
			rssSuf = " RSS"
		}
		if wide {
			memTxt, cpuTxt := "", ""
			if hasLoad {
				memTxt = " " + fmtGB(cl.MemBytes) + rssSuf
				cpuTxt = " " + fmtCPU(cl.CPU)
			}
			memW := 8
			if rss {
				memW = 12
			}
			pr := ""
			if t.OpenPRs > 0 {
				pr = fmt.Sprintf(" %d PR", t.OpenPRs)
			}
			return cols(iw, sel, d.focus, sp(1), ce(g+" ", st), cs(t.Title, title),
				cw(memTxt, mf, memW).right(), cw(cpuTxt, sMuted, 7).right(),
				cw(pr, sMuted, 6).right(), cw(ago(t.UpdatedAt, d.now), sMuted, 4).right(), sp(1))
		}
		memTxt, cpuTxt := "", ""
		if hasLoad {
			memTxt = " " + fmtG(cl.MemBytes) + rssSuf
			cpuTxt = " " + fmtCPU(cl.CPU)
		}
		memW := 5
		if rss {
			memW = 9
		}
		return cols(iw, sel, d.focus, sp(1), ce(g+" ", st), cs(t.Title, title),
			cw(memTxt, mf, memW).right(), cw(cpuTxt, sMuted, 6).right(), sp(1))
	}

	switch {
	case long != "" && !over && wide: // what it waits on takes the PR and model columns (7.13)
		return cols(iw, sel, d.focus, sp(1), ce(g+" ", st), cs(t.Title, title), cw("  "+long, sWarn, 19), cw(ago(t.UpdatedAt, d.now), sMuted, 4).right(), sp(1))
	case long != "" && !over:
		return cols(iw, sel, d.focus, sp(1), ce(g+" ", st), cs(t.Title, title), cw(" "+short, sWarn, min(11, 1+rlen(short))), cw(ago(t.UpdatedAt, d.now), sMuted, 4).right(), sp(1))
	}
	tk := cw("", sFg, 0) // the token column (S): 8 cells from SW 60, 7 below; the title gives the room
	if d.toks != nil {
		tk = cw(d.toks[t.ID], sFg, 7).right()
	}
	if wide {
		pr := ""
		if t.OpenPRs > 0 {
			pr = fmt.Sprintf(" %d PR", t.OpenPRs)
		}
		if d.toks != nil {
			tk.w = 8
		}
		if over {
			rssSuf := ""
			if rss {
				rssSuf = " RSS"
			}
			return cols(iw, sel, d.focus, sp(1), ce(g+" ", st), cs(t.Title, title), cw(pr, sMuted, 6).right(), cw("  "+fmtGB(cl.MemBytes)+rssSuf, sErr, 13), tk,
				cw(ago(t.UpdatedAt, d.now), sMuted, 4).right(), sp(1))
		}
		model := cw("  "+shortModel(t.Model), sMuted, 13)
		if tag, ok := wtRowTag(t, iw); ok { // the worktree tag takes the model column (DESIGN-worktrees §1)
			model = cw(tag.t, sMuted, 13)
		}
		return cols(iw, sel, d.focus, sp(1), ce(g+" ", st), cs(t.Title, title), cw(pr, sMuted, 6).right(), model, tk,
			cw(ago(t.UpdatedAt, d.now), sMuted, 4).right(), sp(1))
	}
	if over {
		rssSuf := ""
		if rss {
			rssSuf = " RSS"
		}
		memW := 5
		if rss {
			memW = 9
		}
		return cols(iw, sel, d.focus, sp(1), ce(g+" ", st), cs(t.Title, title), cw(" "+fmtG(cl.MemBytes)+rssSuf, sErr, memW).right(), tk, cw(ago(t.UpdatedAt, d.now), sMuted, 4).right(), sp(1))
	}
	if tag, ok := wtRowTag(t, iw); ok {
		return cols(iw, sel, d.focus, sp(1), ce(g+" ", st), cs(t.Title, title), tag, tk, cw(ago(t.UpdatedAt, d.now), sMuted, 4).right(), sp(1))
	}
	return cols(iw, sel, d.focus, sp(1), ce(g+" ", st), cs(t.Title, title), tk, cw(ago(t.UpdatedAt, d.now), sMuted, 4).right(), sp(1))
}

// threadStatus returns glyph, word and style of a chat's status (DESIGN.md section 3).
func threadStatus(t data.Thread) (string, string, lipgloss.Style) {
	if data.IsWaiting(t) {
		return gWait, "waiting for you", sWarn
	}
	return statusLook(t.Status)
}

func statusLook(s string) (string, string, lipgloss.Style) {
	switch s {
	case "running":
		return gRun, "running", sInfo
	case "waiting":
		return gWait, "waiting for you", sWarn
	case "completed":
		return gDone, "done", sOk
	case "idle":
		return gIdle, "idle", sMuted
	case "interrupted":
		return gStop, "interrupted", sWarn
	case "cancelled":
		return gStop, "cancelled", sMuted
	case "failed":
		return gFail, "failed", sErr
	}
	return gIdle, s, sMuted
}

// agentStatus is statusLook for agent rows, where "waiting" is the agent waiting, not the chat waiting for you.
func agentStatus(s string) (string, string, lipgloss.Style) {
	if s == "waiting" {
		return gWait, "waiting", sWarn
	}
	return statusLook(s)
}

// vrow is a visible agent row with its tree prefix.
type vrow struct {
	idx         int
	a           data.Agent
	lines, mark string
}

// flatten lists the visible rows of a depth-first agent list with tree lines; folded nodes hide their descendants.
func flatten(as []data.Agent, closed map[string]bool) []vrow {
	n := len(as)
	kids := func(i int) bool { return i+1 < n && as[i+1].Depth > as[i].Depth }
	last := func(i int) bool {
		for j := i + 1; j < n; j++ {
			if as[j].Depth < as[i].Depth {
				return true
			}
			if as[j].Depth == as[i].Depth {
				return false
			}
		}
		return true
	}
	const none = 1 << 30
	hide := none
	cont := make([]bool, 8)
	var out []vrow
	for i, a := range as {
		d := a.Depth
		if d > hide {
			continue
		}
		hide = none
		l := last(i)
		if d < len(cont) {
			cont[d] = !l
		}
		var p strings.Builder
		for k := 1; k < d; k++ {
			if k < len(cont) && cont[k] {
				p.WriteString("│  ")
			} else {
				p.WriteString("   ")
			}
		}
		shut := closed[a.ThreadID]
		if shut {
			hide = d
		}
		branch, mark := "├─", "─"
		if l {
			branch = "└─"
		}
		if kids(i) {
			mark = gOpen
			if shut {
				mark = gFold
			}
		}
		out = append(out, vrow{i, a, p.String() + branch, mark})
	}
	return out
}

// eta returns the ETA cell text and style for an agent.
func etaCell(a data.Agent, now time.Time) (string, lipgloss.Style) {
	if a.ETA.IsZero() || a.Status == "completed" {
		return "", sMuted
	}
	h := ""
	if a.ETASource == "history" {
		h = "~"
	}
	if a.Status == "running" && now.After(a.ETA) {
		return h + "late " + workDur(now.Sub(a.ETA)), sWarn
	}
	st := sMuted
	if a.ETASource == "board" {
		st = sFg
	}
	return h + a.ETA.Format("15:04"), st
}

// agentLabel is the task and role of a row: Board ID and role, else title and role (or "agent").
func agentLabel(a data.Agent) (string, string) {
	if a.BoardID != "" {
		return a.BoardID, " " + a.Role
	}
	role := a.Role
	if role == "" {
		role = "agent"
	}
	return a.Title, " " + role
}

// work is the work time shown: a running agent keeps counting since the tree was read.
func (d rowDelegate) work(a data.Agent) time.Duration {
	if a.Status == "running" && !d.treeAt.IsZero() {
		return a.WorkTime + d.now.Sub(d.treeAt)
	}
	return a.WorkTime
}

func (d rowDelegate) agentRow(it agentItem, iw int, sel bool) string {
	a := it.a
	cwid := iw - 2
	wide, mcol := agentCols(cwid, d.live)
	g, word, st := agentStatus(a.Status)
	liveW := 0
	showLast := false
	if d.live {
		if cwid >= 56 {
			liveW = 15 // last (5) + ctx (5) + mem (5)
			showLast = true
		} else {
			liveW = 10 // ctx (5) + mem (5); mem replaces last below 56
		}
	}
	lw := cwid - 20 + map[bool]int{true: 2}[it.flat] - rlen(it.lines) - map[bool]int{true: 12}[wide] - map[bool]int{true: 11}[mcol] - liveW - map[bool]int{true: 7}[d.agToks != nil]
	id, role := agentLabel(a)
	n1 := min(rlen(id), lw)
	idc := cw(id, sFgB, n1)
	roc := cw(role, sMuted, min(rlen(role), max(0, lw-n1)))
	if rlen(id) > lw {
		idc = cw(cut(id, lw), sFgB, lw)
		roc = cw("", sMuted, 0)
	}
	tool := cw("", sMuted, 0)
	if room := lw - rlen(idc.t) - rlen(roc.t); d.live && a.Live.Tool != "" && room-2 >= 8 {
		tool = cw("  "+a.Live.Tool, sMuted, min(room, 2+rlen(a.Live.Tool)))
	}
	ag, ast := d.animate(g, st)
	cells := []cell{sp(1), ce(ag+" ", ast)}
	if wide {
		cells = append(cells, cw(word, st, 12))
	}
	if !it.flat {
		cells = append(cells, ce(it.lines, sBorder))
		if it.mark == "─" {
			cells = append(cells, ce(it.mark, sBorder))
		} else {
			cells = append(cells, ce(it.mark, sFg))
		}
		cells = append(cells, sp(1))
	}
	cells = append(cells, idc, roc, tool, cw("", sFg, max(0, lw-rlen(idc.t)-rlen(roc.t)-tool.w)))
	if mcol {
		cells = append(cells, cw(" "+shortModel(a.Model), sMuted, 11))
	}
	cl, hasLoad := d.agentGuard[a.ThreadID]
	over := hasLoad && cl.Over
	rss := d.agentRSS || (hasLoad && cl.RSSOnly)
	if d.live {
		if showLast {
			last := ""
			if !a.Live.LastAct.IsZero() {
				last = " " + age(d.now.Sub(a.Live.LastAct))
			}
			cells = append(cells, cw(last, sMuted, 5).right())
		}
		cells = append(cells, cw(" "+ctxText(a.Live), sMuted, 5).right())
		memTxt, memSt := "", sMuted
		if hasLoad {
			memTxt = " " + fmtG(cl.MemBytes)
			if over {
				memSt = sErr
			}
		}
		cells = append(cells, cw(memTxt, memSt, 5).right())
	}
	cells = append(cells, cw(" "+workDur(d.work(a)), sMuted, 5).right())
	if !d.live && over {
		rssSuf := ""
		if rss {
			rssSuf = " RSS"
		}
		cells = append(cells, cw(" "+fmtGB(cl.MemBytes)+rssSuf, sErr, 11).right())
	} else if _, short := d.agentWait(a); short != "" {
		cells = append(cells, cw(" "+short, sWarn, 11))
	} else {
		et, es := etaCell(a, d.now)
		cells = append(cells, cw(" "+et, es, 11).right())
	}
	if d.agToks != nil {
		t, ts := d.agToks[a.ThreadID], sFg
		if t == "parent" {
			ts = sMuted
		}
		cells = append(cells, cw(t, ts, 7).right())
	}
	return cols(iw, sel, d.focus, append(cells, sp(1))...)
}

// agentCols says which optional agent columns fit content width cwid: the status word, and the model,
// which gives way to the live columns below 72 (7.13).
func agentCols(cwid int, live bool) (wide, mcol bool) {
	wide = cwid >= 72
	return wide, cwid >= 48 && (wide || !live)
}

// agentWait is what a waiting agent waits on, while waiting details are on.
func (d rowDelegate) agentWait(a data.Agent) (long, short string) {
	if d.wait == nil || a.Status != "waiting" {
		return "", ""
	}
	return waitText(d.wait[a.ThreadID])
}
