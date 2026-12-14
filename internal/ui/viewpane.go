package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The view pane: the tab row, the view's frame with its list and 3-row detail area, the side detail beside it
// (git-stats 4.9, DESIGN.md 7.14, 7.20) and the c list over it (4.11.c).

// viewPane draws a view in the chat pane's place, cwid by h.
func (m Model) viewPane(cwid, h int) []string {
	out := []string{m.tabRow(cwid)}
	bh := h - 1
	switch {
	case m.overlay == ovPicker && m.menu != nil:
		return append(out, m.framed(m.menuBlock(cwid, bh), cwid, bh)...)
	case m.vw.cpick != nil:
		return append(out, m.framed(m.pickBlock(m.vw.cpick, cwid, bh), cwid, bh)...)
	case m.tab() == "kit":
		return append(out, m.kitBox(cwid, bh)...)
	}
	return append(out, m.viewArea(cwid, bh)...)
}

// framed draws an overlay that cleared the view area inside the view's frame, which keeps its title and label.
func (m Model) framed(block []string, w, h int) []string {
	vb := m.viewBox(w, h, true)
	fs := sBorder
	if m.focus == pView {
		fs = sPrimary
	}
	for i := 1; i < h-1 && i < len(block); i++ {
		vb[i] = fs.Render("│") + ansi.Cut(block[i], 1, w-1) + fs.Render("│")
	}
	return vb
}

// sideOK: the view has a side detail (not the Diff, not Chats).
func (m Model) sideOK() bool {
	return m.tab() != "chats" && m.tab() != "kit" && !(m.tab() == "git" && m.vw.diff)
}

// sideShown: the panel is shown at rest: the setting from 120 columns, the peek below.
func (m Model) sideShown() bool {
	if !m.sideOK() {
		return false
	}
	if m.w >= 120 {
		return m.views.Detail
	}
	return m.vw.peek
}

// sideWidth is the panel's width in a pane cwid wide: agentWidth's share from 120 columns, the whole pane below.
func (m Model) sideWidth(cwid int) int {
	if m.w < 120 {
		return cwid
	}
	w, _ := agentWidth(cwid, m.detailPct())
	return w
}

func (m Model) viewArea(cwid, h int) []string {
	dw := m.sideWidth(cwid)
	switch {
	case m.vw.slide > 0 && m.sideOK():
		base := m.viewBox(cwid, h, false)
		panel := m.sideBox(dw, h)
		x := cwid - dw + (dw - (dw*m.vw.slide+2)/4)
		for i := range base {
			base[i] = ansi.Truncate(base[i], x, "") + ansi.Truncate(panel[i], cwid-x, "")
		}
		return base
	case m.sideShown() && m.w < 120:
		return m.sideBox(cwid, h)
	case m.sideShown():
		return hjoin(m.viewBox(cwid-dw, h, true), m.sideBox(dw, h))
	}
	return m.viewBox(cwid, h, false)
}

// viewTitle is the frame's title: the view in bold, then its sub-views, the shown one bold.
func (m Model) viewTitle() []seg {
	subs := func(on string, names ...string) []seg {
		var out []seg
		for i, n := range names {
			if i > 0 {
				out = append(out, seg{t: " · ", st: sMuted})
			}
			st := sMuted
			if strings.EqualFold(n, on) || on == "agents" && n == "Sub-agents" {
				st = sFgB
			}
			out = append(out, seg{t: n, st: st})
		}
		return out
	}
	switch m.tab() {
	case "git":
		switch {
		case m.vw.diff:
			return []seg{{t: "Git  ", st: sFgB}, {t: "Graph › ", st: sMuted}, {t: "diff " + short8(m.vw.diffHash), st: sFgB}}
		case m.gitSub() == "graph" && m.vw.bref != "":
			return []seg{{t: "Git  ", st: sFgB}, {t: "Graph · " + m.vw.bref, st: sFgB}, {t: " · Branches · PRs", st: sMuted}}
		}
		return append([]seg{{t: "Git  ", st: sFgB}}, subs(m.gitSub(), "Graph", "Branches", "PRs")...)
	case "stats":
		return append([]seg{{t: "Stats  ", st: sFgB}}, subs(m.subName(), "Chats", "Sub-agents")...)
	}
	return []seg{{t: "Apps", st: sFgB}}
}

// viewMsg is the message the view shows in its list's place, if any (7.14 Messages).
func (m Model) viewMsg() [][2]interface{} {
	be, p := m.loadedBE, m.loadedProj
	if m.tab() == "apps" {
		return nil
	}
	if be == nil || p == nil {
		return [][2]interface{}{{"Pick a project on the left.", sMuted}}
	}
	name, v := machineName(be), m.vw
	var l load
	what, verb, noun := "Git", "gitlog", p.Title+" commits"
	switch m.tab() {
	case "git":
		switch {
		case m.gitSub() == "prs":
			l, verb, noun = v.prs, "prs", p.Title+" pull requests"
		case m.gitSub() == "graph" && v.bref != "":
			l, noun = v.blog, v.bref+" commits"
		default:
			l = v.log
		}
	case "stats":
		what, verb, noun = "Stats", "chatstats", "token use"
		if m.views.StatsAgents {
			l, verb, noun = v.ag, "agentstats", "sub-agents"
		} else {
			l = load{have: true}
			for _, k := range m.statsKeys() {
				r := v.stats[k]
				if r == nil || r.loading() {
					l = load{due: true}
				} else if r.err != "" && len(m.statsKeys()) == 1 {
					l = r.load
				}
			}
		}
	}
	mc := be.Machine()
	switch {
	case !mc.Reachable && !l.have: // a list already read stays usable; the panel or footer says the machine is down (D7)
		return [][2]interface{}{{name + " is unreachable.", sErr}, {oneLine(mc.Note), sMuted}, {"Check it is on, then press r.", sFg}}
	case strings.Contains(l.err, "unknown verb"):
		return [][2]interface{}{{what + " unavailable on " + name + ".", sErr}, {name + " answered: unknown verb " + verb, sMuted}, {name + " runs an older tec-h. Install the new one there.", sFg}}
	case l.err != "" && mc.Remote && strings.Contains(l.err, "ssh"):
		return [][2]interface{}{{name + " is unreachable.", sErr}, {l.err, sMuted}, {"Check it is on, then press r.", sFg}}
	case l.err != "":
		return [][2]interface{}{{"Can't read " + strings.ToLower(what) + " here.", sErr}, {l.err, sMuted}, {"Press r to try again.", sFg}}
	case !l.have:
		return [][2]interface{}{{m.spinnerLine() + " Loading " + noun + "…", sMuted}}
	}
	if m.tab() == "git" {
		switch lg := v.lg; {
		case lg.NotRepo:
			return [][2]interface{}{{p.Title + " is not a git repository.", sFg}, {"Git shows commits, branches and pull requests for projects kept in git.", sMuted}}
		case m.gitSub() == "prs" && len(v.pl.PRs) == 0:
			return [][2]interface{}{{"No PRs.", sFg}, {p.Title + " has no pull requests yet.", sMuted}}
		case m.gitSub() != "prs" && len(lg.Commits) == 0 && v.bref == "":
			return [][2]interface{}{{"No commits yet.", sFg}, {"Commits show here once this folder has its first one.", sMuted}}
		}
	}
	return nil
}

func (m Model) vd(iw int) viewDraw {
	d := viewDraw{wide: iw >= 100, base: iw >= 120, lanes: 9, loc: m.o.Now().Location(), spin: m.spin.View()}
	if iw+2 < 100 {
		d.lanes = 4
	}
	d.t3 = m.vw.pl.Source == "t3"
	return d
}

// viewBox is the view's frame w by h; side says the side detail is open beside it (no detail area).
func (m Model) viewBox(w, h int, side bool) []string {
	iw := w - 2
	focus := m.focus == pView
	title := m.viewTitle()
	now := m.o.Now()
	label := ""
	var body []string
	if msg := m.viewMsg(); msg != nil {
		body = append([]string{""}, msgLines(iw, msg...)...)
		out := box(w, h, "", label, focus, body)
		out[0] = topBorder(w, title, focus)
		return out
	}
	d := m.delegate(focus)
	d.vd = m.vd(iw)
	rows := h - 2
	var detail []string
	var head, foot []string
	id := m.viewListID()
	l := m.viewList()
	v := m.vw
	switch {
	case m.tab() == "git" && v.diff:
		c, _ := m.diffCommit()
		dr, ok := v.details[v.diffHash]
		switch {
		case !ok:
			body = append([]string{""}, msgLines(iw, [2]interface{}{m.spinnerLine() + " Loading the diff of " + short8(c.Hash) + "…", sMuted})...)
		case dr.err != "":
			body = append([]string{""}, msgLines(iw, m.detailErr(dr.err)...)...)
		default:
			for _, line := range strings.Split(m.vw.dvp.View(), "\n") {
				body = append(body, " "+fit(line, iw-2)+" ")
			}
			n := m.vw.dvp.TotalLineCount()
			label = fmt.Sprintf("lines %d-%d of %d  ·  %s", m.vw.dvp.YOffset+1, min(n, m.vw.dvp.YOffset+m.vw.dvp.Height), n, files(len(dr.d.Files)))
		}
		out := box(w, h, "", label, focus, body)
		out[0] = topBorder(w, title, focus)
		return out
	case m.tab() == "git" && m.gitSub() == "graph":
		lg := v.lg
		label = fmt.Sprintf("chat links: %d of %d  ·  checked %s ago", linked(lg.Commits), len(lg.Commits), age(now.Sub(v.log.at)))
		if v.bref != "" {
			b := data.Branch{Name: v.bref}
			for _, lb := range v.lg.Branches {
				if lb.Name == v.bref {
					b = lb
				}
			}
			label = oneLabel(b, len(v.blg.Commits), m.firstKey("back"), w-6) // box keeps w-6 cells of a label
		}
		if c, ok := m.selCommit(); ok {
			detail = m.graphDetail(c, iw)
		}
	case m.tab() == "git" && m.gitSub() == "branches":
		label = fmt.Sprintf("%d branches  ·  checked %s ago", len(v.lg.Branches), age(now.Sub(v.log.at)))
		if d.vd.wide {
			base := cw("base", sMuted, 16)
			if !d.vd.base {
				base = cw("", sMuted, 0)
			}
			head = []string{cols(iw, false, false, cw("", sMuted, 3), cw("branch", sMuted, 34), cw("upstream", sMuted, 12), base, cw("worktree", sMuted, 36), cs("last commit", sMuted), cw("age", sMuted, 5).right())}
		}
	case m.tab() == "git":
		src := "gh"
		label = fmt.Sprintf("%d PRs from %s  ·  checked %s ago", len(v.pl.PRs), src, age(now.Sub(v.prs.at)))
		if d.vd.t3 {
			label = fmt.Sprintf("%d PRs from chats  ·  %s", len(v.pl.PRs), firstNonEmpty(v.pl.Note, "gh is not signed in on "+machineName(m.loadedBE)))
		}
		if d.vd.wide {
			ck, age5 := "checks", "age"
			if d.vd.t3 {
				ck, age5 = "", ""
			}
			head = []string{cols(iw, false, false, cw("", sMuted, 1), cw("#", sMuted, 5), cw("state", sMuted, 8), cw(ck, sMuted, 8), cs("title", sMuted), cw(map[bool]string{true: "", false: "branch"}[d.vd.t3], sMuted, 34), cw("made in chat", sMuted, 26), cw(age5, sMuted, 5).right())}
		}
		if p, ok := m.selPR(); ok && !v.prOff {
			detail = m.prDetail(p, iw)
		}
	case m.tab() == "stats" && m.views.StatsAgents:
		label = m.statsLabel()
		head = []string{cols(iw, false, false, agStatCols(iw, nil, now)...)}
		foot = []string{cols(iw, false, false, cs(strings.Repeat("─", iw), sBorder)), cols(iw, false, false, m.agTotal(iw)...)}
		if a, ok := m.selAgStat(); ok {
			detail = m.agDetail(a, iw)
		}
	case m.tab() == "stats":
		label = m.statsLabel()
		head = []string{cols(iw, false, false, statCols(iw, nil, now)...)}
		foot = []string{cols(iw, false, false, cs(strings.Repeat("─", iw), sBorder)), cols(iw, false, false, m.statsTotal(iw)...)}
		if down := m.statsDown(); len(down) > 0 {
			foot = append([]string{" " + renderBar(fitSegs([]seg{{t: down[0] + " is unreachable.", st: sErr}, {t: " Press r to try again.", st: sFg}}, iw-2), iw-2) + " "}, foot...)
		}
		if it, ok := m.selStat(); ok {
			detail = m.statDetail(it.c, iw)
		}
	case m.tab() == "apps":
		label = m.appsLabel()
	}
	if side {
		detail = nil
	}
	if detail != nil {
		rows -= 4
	}
	rows -= len(head) + len(foot)
	if l != nil && l.FilterState() != list.Unfiltered {
		body = append(body, " "+sFgB.Render("/ ")+fit(l.FilterInput.View(), iw-4)+" ")
		rows--
	}
	body = append(body, head...)
	capNote := false
	if id == lGit {
		items := l.VisibleItems()
		if v.bref == "" && v.lg.Truncated && l.Index() >= len(items)-rows { // the cap note goes under the last commit
			rows, capNote = rows-2, true
		}
		top := m.window(id, l.Index(), len(items), max(1, rows))
		d.vd.gw = graphWidth(items[min(top, len(items)):min(len(items), top+max(1, rows))], d.vd.lanes)
	}
	body = append(body, m.drawListD(id, *l, d, iw, max(1, rows))...)
	if capNote {
		body = append(body, "", " "+cols(iw-1, false, false, cs("Newest 300 commits shown. Older history: git log in a terminal.", sMuted)))
	}
	body = append(body, foot...)
	if detail != nil {
		body = append(body, ruleMark)
		body = append(body, detail...)
	}
	out := box(w, h, "", label, focus, body)
	out[0] = topBorder(w, title, focus)
	return out
}

// graphWidth is the graph cells the shown commits need (two per lane) at the lane cap.
func graphWidth(items []list.Item, lanes int) int {
	w := 0
	for _, it := range items {
		r := it.(commitItem).r9
		if lanes == 4 {
			r = it.(commitItem).r4
		}
		w = max(w, len(r.Cells))
	}
	return w
}

func linked(cs []data.Commit) int {
	n := 0
	for _, c := range cs {
		if len(c.ChatLinks()) > 0 {
			n++
		}
	}
	return n
}

// detailErr is the older-binary or D4 copy for a commit detail that did not come.
func (m Model) detailErr(err string) [][2]interface{} {
	be := m.loadedBE
	name := machineName(be)
	switch {
	case strings.Contains(err, "unknown verb"):
		return [][2]interface{}{{"Commit detail unavailable on " + name + ".", sErr}, {name + " answered: unknown verb commit", sMuted}, {name + " runs an older tec-h. Install the new one there.", sFg}}
	case !be.Machine().Reachable || be.Machine().Remote && strings.Contains(err, "ssh"):
		return [][2]interface{}{{name + " is unreachable.", sErr}, {err, sMuted}, {"Check it is on, then press r.", sFg}}
	}
	return [][2]interface{}{{"Couldn't read this commit.", sErr}, {err, sMuted}, {"Press r to try again.", sFg}}
}

// ---- the side detail ----

// sideBox is the panel w by h: never focused, content one cell in, text that does not fit ends in "+N more lines"
// and the view's next step.
func (m Model) sideBox(w, h int) []string {
	dw := w - 4
	title, lines, more := m.sideLines(dw, h-2)
	room := h - 2
	if len(lines) > room {
		keep := room - 1
		if more != nil {
			keep--
		}
		hid := len(lines) - keep
		lines = append(lines[:keep], []seg{{t: fmt.Sprintf("+%d more lines", hid), st: sMuted}})
		if more != nil {
			lines = append(lines, more)
		}
	}
	body := make([]string, len(lines))
	for i, l := range lines {
		body[i] = " " + renderBar(fitSegs(l, dw), dw) + " "
	}
	return box(w, h, title, "", false, body)
}

var actWords = map[string]string{"made": "made it", "amended": "amended it", "merged": "merged it", "cherry-picked": "cherry-picked it", "rebased": "rebased it",
	"branch": "works on the branch", "opened": "opened it", "agent": "its agent opened it"}

func actionWords(l data.ChatLink, pr int) string {
	if l.Action == "pr-merged" {
		if pr > 0 {
			return fmt.Sprintf("merged its PR #%d on GitHub", pr)
		}
		return "merged its PR on GitHub"
	}
	if w, ok := actWords[l.Action]; ok {
		return w
	}
	return l.Action
}

// chatLog is the side panel's chat log (S2.X, 1.5.c): the heading, one entry per link (a chat's title once over its run
// of entries, its sub-agent after ─, then run, action, when and where), "+N more entries" and the hint. after is
// how many rows must stay free under it; it reports whether entries were folded.
func (m Model) chatLog(add func(...seg), n func() int, links []data.ChatLink, more, dw int, hint []seg, room, after, pr int) bool {
	chats := len(firstPerChat(links))
	total := len(links) + more
	head := []seg{{t: "Made in chat", st: sFgB}}
	if chats > 1 {
		head[0].t = fmt.Sprintf("Made in %d chats", chats)
	}
	if total > 1 {
		head = append(head, seg{t: fmt.Sprintf("  %d entries", total), st: sMuted})
	}
	add(head...)
	loc := m.o.Now().Location()
	var es [][][]seg
	for i, l := range links {
		var e [][]seg
		if i == 0 || links[i-1].ThreadID != l.ThreadID {
			e = append(e, []seg{{t: cut(l.ThreadTitle, dw), st: sFg}})
		}
		if l.Agent != "" {
			e = append(e, []seg{{t: "  ─ ", st: sBorder}, {t: cut(l.Agent, dw-4), st: sFg}})
		}
		var fs []string
		if l.Run > 0 {
			fs = append(fs, fmt.Sprintf("run %d", l.Run))
		}
		fs = append(fs, actionWords(l, pr))
		if !l.At.IsZero() {
			fs = append(fs, l.At.In(loc).Format("2 Jan 15:04"))
		}
		if l.Checkout != "" && l.Action != "pr-merged" {
			fs = append(fs, "in "+l.Checkout)
		}
		cur := ""
		for _, f := range fs {
			f = cut(f, dw-2)
			if cur != "" && rlen(cur)+2+rlen(f) > dw-2 {
				e = append(e, []seg{{t: "  " + cur, st: sMuted}})
				cur = f
			} else if cur != "" {
				cur += "  " + f
			} else {
				cur = f
			}
		}
		if cur != "" {
			e = append(e, []seg{{t: "  " + cur, st: sMuted}})
		}
		if l.Guess {
			e = append(e, []seg{{t: "  (guess: chats shared this checkout)", st: sMuted}})
		}
		es = append(es, e)
	}
	shown, lines := len(es), 0
	for _, e := range es {
		lines += len(e)
	}
	extra := 0
	if more > 0 {
		extra = 1
	}
	if n()+lines+extra+1 > room-2*after {
		k, acc := 0, n()
		for k < len(es) {
			rest := 0
			if len(es)-k-1+more > 0 {
				rest = 1
			}
			if acc+len(es[k])+rest+1+after > room {
				break
			}
			acc += len(es[k])
			k++
		}
		shown = k
	}
	for _, e := range es[:shown] {
		for _, l := range e {
			add(l...)
		}
	}
	if rest := len(es) - shown + more; rest > 0 {
		add(seg{t: fmt.Sprintf("+%d more %s", rest, map[bool]string{true: "entry", false: "entries"}[rest == 1]), st: sMuted})
	}
	add(hint...)
	return shown < len(es)
}

func cHint(m Model, links []data.ChatLink) []seg {
	w := " opens it"
	if data.OtherChats(links) > 0 {
		w = " lists them"
	}
	return []seg{{t: m.firstKey("git.chat"), st: sFgB}, {t: w, st: sMuted}}
}

// commas prints n with thousands separators.
func commas(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// sideLines is the panel's title, its lines at width dw, and the view's next step ("enter shows the full diff").
func (m Model) sideLines(dw, room int) (title string, out [][]seg, more []seg) {
	add := func(ss ...seg) { out = append(out, ss) }
	wrapAdd := func(t string, st seg) {
		for _, l := range wrap(t, dw) {
			add(seg{t: l, st: st.st})
		}
	}
	now := m.o.Now()
	field := func(name, value string, vs seg) { add(seg{t: padR(name, 10), st: sMuted}, seg{t: value, st: vs.st}) }
	switch {
	case m.tab() == "git" && m.gitSub() == "graph":
		c, ok := m.selCommit()
		if !ok {
			return "Commit", [][]seg{{{t: "No commit selected.", st: sMuted}}}, nil
		}
		title, more = "Commit "+short8(c.Hash), []seg{{t: m.firstKey("open"), st: sFgB}, {t: " shows the full diff", st: sMuted}}
		wrapAdd(c.Subject, seg{st: sFgB})
		ad := c.Author + "  " + m.when(c.When) + ", " + agoText(c.When, now)
		if rlen(ad) <= dw {
			add(seg{t: ad, st: sMuted})
		} else {
			add(seg{t: c.Author, st: sMuted})
			add(seg{t: m.when(c.When) + ", " + agoText(c.When, now), st: sMuted})
		}
		if rs := refsOf(c.Refs); len(rs) > 0 {
			wrapAdd(strings.Join(rs, ", "), seg{st: sFg})
		}
		add()
		if links := c.ChatLinks(); len(links) > 0 {
			if m.chatLog(add, func() int { return len(out) }, links, c.LinksMore, dw, cHint(m, links), room, 1, prNumber(c.Subject)) {
				add(more...)
				return title, out, more
			}
		} else {
			add(seg{t: "Made in chat", st: sFgB})
			add(seg{t: "No chat linked to this commit.", st: sMuted})
		}
		add()
		dr, ok := m.vw.details[c.Hash]
		switch {
		case !ok:
			add(seg{t: m.spinnerLine() + " Loading message and files…", st: sMuted})
			return title, out, more
		case dr.err != "":
			for _, p := range m.detailErr(dr.err) {
				wrapAdd(p[0].(string), seg{st: p[1].(lipgloss.Style)})
			}
			return title, out, more
		}
		if body := commitBody(dr.d.Message); body != "" {
			for _, l := range strings.Split(body, "\n") {
				wrapAdd(l, seg{st: sFg})
			}
			add()
		}
		a, d := 0, 0
		for _, f := range dr.d.Files {
			a, d = a+f.Added, d+f.Deleted
		}
		add(seg{t: "Files  ", st: sFgB}, seg{t: fmt.Sprintf("%d changed  ", len(dr.d.Files)), st: sMuted}, seg{t: "+" + commas(a) + " ", st: sOk}, seg{t: "-" + commas(d), st: sErr})
		for _, f := range dr.d.Files {
			if f.Binary {
				add(seg{t: "  binary   ", st: sMuted}, seg{t: cutStart(f.Path, dw-11), st: sFg})
			} else {
				add(seg{t: padL(fmt.Sprintf("+%d", f.Added), 5), st: sOk}, seg{t: padL(fmt.Sprintf("-%d", f.Deleted), 5) + " ", st: sErr}, seg{t: cutStart(f.Path, dw-11), st: sFg})
			}
		}
	case m.tab() == "git" && m.gitSub() == "branches":
		b, ok := m.selBranch()
		if !ok {
			return "Branch", [][]seg{{{t: "No branch selected.", st: sMuted}}}, nil
		}
		title = "Branch"
		add(seg{t: b.Name, st: sFgB})
		add()
		switch {
		case b.Gone:
			field("upstream", "gone", seg{st: sWarn})
		case b.Upstream == "":
			field("upstream", "none", seg{st: sMuted})
		default:
			field("upstream", b.Upstream, seg{st: sFg})
		}
		field("ahead", fmt.Sprintf("↑%d", b.Ahead), seg{st: sFg})
		field("behind", fmt.Sprintf("↓%d", b.Behind), seg{st: sFg})
		if b.Base != "" {
			bs := []seg{{t: padR("base", 10), st: sMuted}, {t: b.Base, st: sFg}}
			if b.BaseGuess {
				bs = append(bs, seg{t: " (guess)", st: sMuted})
			}
			add(bs...)
		}
		if b.Worktree != "" {
			field("worktree", fish(homePath(b.Worktree, m.o.Home), dw-10), seg{st: sFg})
		}
		add()
		add(seg{t: "Last commit", st: sFgB})
		wrapAdd(b.Subject, seg{st: sFg})
		add(seg{t: short8(b.Hash) + "  " + agoText(b.When, now), st: sMuted})
		add()
		add(seg{t: "Chat", st: sFgB})
		if b.ThreadTitle != "" {
			add(seg{t: b.ThreadTitle, st: sFg})
		} else {
			add(seg{t: "No chat names this branch.", st: sMuted})
		}
		add()
		add(seg{t: m.firstKey("open"), st: sFgB}, seg{t: " shows its graph", st: sMuted})
	case m.tab() == "git":
		p, ok := m.selPR()
		if !ok {
			return "Pull request", [][]seg{{{t: "No PR selected.", st: sMuted}}}, nil
		}
		title = fmt.Sprintf("Pull request #%d", p.Number)
		wrapAdd(p.Title, seg{st: sFgB})
		add()
		st, sst := prState(p)
		ck, cks := checkWords(p)
		field("state", st, seg{st: sst})
		field("checks", ck, seg{st: cks})
		if checkTotal(p) > 0 {
			field("", fmt.Sprintf("%d passed, %d failed, %d pending", p.ChecksPassed, p.ChecksFailed, p.ChecksPending), seg{st: sMuted})
		}
		field("review", reviewWord(p.Review), seg{st: sFg})
		field("into", p.Base+" ← "+cut(p.Head, dw-16), seg{st: sFg})
		add(seg{t: padR("changes", 10), st: sMuted}, seg{t: fmt.Sprintf("+%d", p.Added), st: sOk}, seg{t: fmt.Sprintf(" -%d", p.Deleted), st: sErr})
		field("author", p.Author, seg{st: sFg})
		if !p.Updated.IsZero() {
			field("updated", agoText(p.Updated, now), seg{st: sFg})
		}
		add()
		wHint := []seg{{t: "  ", st: sFg}, {t: m.firstKey("web.open"), st: sFgB}, {t: " opens the PR", st: sMuted}}
		if links := p.ChatLinks(); len(links) > 0 {
			m.chatLog(add, func() int { return len(out) }, links, 0, dw, append(cHint(m, links), wHint...), room, 0, p.Number)
		} else {
			add(seg{t: "Made in chat", st: sFgB})
			add(seg{t: "No chat linked to this PR.", st: sMuted})
			add(wHint[1:]...)
		}
	case m.tab() == "stats" && m.views.StatsAgents:
		a, ok := m.selAgStat()
		if !ok {
			return "Sub-agent", [][]seg{{{t: "No agent selected.", st: sMuted}}}, nil
		}
		title = "Sub-agent"
		task, role := agentTask(a.Agent)
		add(seg{t: task + " ", st: sFgB}, seg{t: role, st: sMuted})
		if a.Goal != "" {
			g := wrap(a.Goal, dw)
			if len(g) > 5 {
				g = g[:5]
				g[4] = cut(g[4]+" …", dw)
			}
			for _, l := range g {
				add(seg{t: l, st: sFg})
			}
		}
		add()
		gl, word, gst := agentStatus(a.Status)
		field("status", gl+" "+word, seg{st: gst})
		field("model", a.Provider+" · "+shortModel(a.Model), seg{st: sFg})
		field("chat", a.ChatTitle, seg{st: sFg})
		if !a.StartedAt.IsZero() {
			field("started", a.StartedAt.In(now.Location()).Format("15:04"), seg{st: sFg})
			if a.Status != "running" && a.WorkTime > 0 {
				field("ended", a.StartedAt.Add(a.WorkTime).In(now.Location()).Format("15:04"), seg{st: sFg})
			}
		}
		field("work", workDur(agentWork(a, now)), seg{st: sFg})
		add()
		if a.Source == "parent" {
			field("tokens", "in parent", seg{st: sMuted})
			wrapAdd("No transcript of its own, so its tokens are inside its parent chat's numbers; cost ~?.", seg{st: sMuted})
		} else {
			field("tokens", tok(a.Tok.Total())+"  "+usd(a.Cost), seg{st: sFg})
			add(seg{t: "  cache read  ", st: sMuted}, seg{t: tok(a.Tok.Cached), st: sFg})
			src := "its Claude Code transcript"
			if a.Source == "turns" {
				src = "its own turns"
			}
			field("source", src, seg{st: sFg})
		}
		add()
		add(seg{t: m.firstKey("open"), st: sFgB}, seg{t: " reads it", st: sMuted})
	case m.tab() == "stats":
		it, ok := m.selStat()
		if !ok {
			return "Chat", [][]seg{{{t: "No chat selected.", st: sMuted}}}, nil
		}
		c := it.c
		title, more = c.Title, []seg{{t: m.firstKey("stats.agents"), st: sFgB}, {t: " lists every agent", st: sMuted}}
		g, word, gst := statusLook(c.Status)
		add(seg{t: g + " " + word + "  ", st: gst}, seg{t: fmt.Sprintf("%d turns, %s work", c.Turns, workDur(c.Work)), st: sMuted})
		add(seg{t: c.Provider + " · " + shortModel(c.Model), st: sMuted})
		add()
		if noTokens(c) {
			add(seg{t: "No token data for this chat.", st: sFg})
			wrapAdd("T3 records tokens per turn; this chat has no finished turn yet.", seg{st: sMuted})
			return title, out, nil
		}
		row := func(name string, n string, cost string, st seg) {
			add(seg{t: name, st: sMuted}, seg{t: padL(n, 8) + padL(cost, 8), st: st.st})
		}
		row("own     ", tokText(c.Own.Total(), c.Own.Partial), usd(c.OwnCost), seg{st: sFg})
		row("  cache read   ", tok(c.Own.Cached), "", seg{st: sFg})
		row("  cache write  ", tok(c.Own.CacheWrite), "", seg{st: sFg})
		row("  new input    ", tok(c.Own.Input-c.Own.Cached-c.Own.CacheWrite), "", seg{st: sFg})
		row("  output       ", tok(c.Own.Output), "", seg{st: sFg})
		row("agents  ", tokText(c.Agents.Total(), c.Agents.Partial), usd(c.AgentsCost), seg{st: sFg})
		t, p := chatTok(c)
		row("total   ", tokText(t, p), usd(addCost(c.OwnCost, c.AgentsCost)), seg{st: sFgB})
		if c.ProviderInside > 0 {
			wrapAdd("provider counted "+tok(c.ProviderInside)+" inside agents, not added", seg{st: sMuted})
		}
		add()
		add(seg{t: "Agents  ", st: sFgB}, seg{t: fmt.Sprintf("%d, %d in parent", c.AgentCount, c.AgentsNoData), st: sMuted})
		switch {
		case m.vw.ag.loading():
			add(seg{t: m.spinnerLine() + " Loading its agents…", st: sMuted})
		case m.vw.ag.err != "":
			wrapAdd(m.vw.ag.err, seg{st: sErr})
		}
		for _, a := range m.vw.agRows {
			if a.ChatID != c.ThreadID {
				continue
			}
			ag, _, ast := agentStatus(a.Status)
			task, _ := agentTask(a.Agent)
			tt, ts := tok(a.Tok.Total()), sFg
			if a.Source == "parent" {
				tt, ts = "in parent", sMuted
			}
			// one cell more than the spec's 9 for the tokens, so "in parent" never runs into the work time
			add(seg{t: ag + " ", st: ast}, seg{t: padR(cut(task, dw-18), dw-18), st: sFg}, seg{t: padL(workDur(agentWork(a, now)), 6), st: sMuted}, seg{t: padL(tt, 10), st: ts})
		}
	case m.tab() == "apps":
		it, ok := m.selApp()
		if !ok {
			return "Apps", [][]seg{{{t: "No app selected.", st: sMuted}}}, nil
		}
		a := it.a
		title = a.Name
		g, gs, text, right, rs := appLook(a)
		add(seg{t: a.Name, st: sFgB})
		add()
		add(seg{t: g + " ", st: gs}, seg{t: a.State, st: sFg})
		if text != a.State && text != "" {
			wrapAdd(text, seg{st: sFg})
		}
		if right != "" {
			wrapAdd(right, seg{st: rs})
		}
		add(seg{t: "on " + it.machine, st: sMuted})
		add(seg{t: "checked " + age(now.Sub(it.at)) + " ago", st: sMuted})
		add()
		wrapAdd("tec-h reads this; it never signs in or out.", seg{st: sMuted})
	}
	return title, out, more
}

// commitBody is a commit message without its subject line.
func commitBody(msg string) string {
	_, body, _ := strings.Cut(msg, "\n")
	return strings.Trim(body, "\n ")
}

// prNumber is the "(#N)" a GitHub merge leaves in a subject, for "merged its PR #N on GitHub".
func prNumber(subject string) int {
	n := 0
	if i := strings.LastIndex(subject, "(#"); i >= 0 {
		fmt.Sscanf(subject[i:], "(#%d)", &n)
	}
	if i := strings.Index(subject, "pull request #"); n == 0 && i >= 0 {
		fmt.Sscanf(subject[i:], "pull request #%d", &n)
	}
	return n
}

// ---- open, close, width and the slide (4.9) ----

type slideMsg struct{ gen int }

const slideTick = 30 * time.Millisecond

// toggleSide is e: from 120 columns it flips views.Detail and saves it; below, it shows or hides the peek.
func (m *Model) toggleSide() (tea.Cmd, bool) {
	if !m.sideOK() {
		return nil, true
	}
	if m.vw.slide > 0 { // e mid-slide turns it round from the frame it is on
		return m.reverseSlide(), true
	}
	open := !m.sideShown()
	var cmd tea.Cmd
	if m.w >= 120 {
		m.views.Detail = open
		cmd = m.saveState()
	} else {
		m.vw.peek = open
	}
	if open {
		cmd = tea.Batch(cmd, m.settle(), m.startSpin())
		if m.views.StatsAgents || m.tab() == "stats" {
			m.wantAgents(false)
			cmd = tea.Batch(cmd, m.pump())
		}
	}
	return tea.Batch(cmd, m.startSlide(open)), true
}

// closeSide is esc's first meaning in the views: close the panel (saved off from 120 columns).
func (m *Model) closeSide() (tea.Cmd, bool) {
	if m.vw.slide > 0 {
		if m.vw.slideOpen {
			return m.reverseSlide(), true
		}
		return nil, true
	}
	if !m.sideShown() {
		return nil, false
	}
	var cmd tea.Cmd
	if m.w >= 120 {
		m.views.Detail = false
		cmd = m.saveState()
	} else {
		m.vw.peek = false
	}
	return tea.Batch(cmd, m.startSlide(false)), true
}

func (m *Model) startSlide(open bool) tea.Cmd {
	if !m.views.Motion {
		return nil
	}
	m.vw.slideOpen = open
	m.vw.slide = 3
	if open {
		m.vw.slide = 1
	}
	return m.armSlide()
}

func (m *Model) armSlide() tea.Cmd {
	if m.vw.slideBusy {
		return nil
	}
	m.vw.slideBusy = true
	gen := m.vw.slideGen
	return m.o.Tick(slideTick, func(time.Time) tea.Msg { return slideMsg{gen} })
}

// reverseSlide turns a running slide round; the one tick in flight carries it on.
func (m *Model) reverseSlide() tea.Cmd {
	v := m.vw
	v.slideOpen = !v.slideOpen
	if m.w >= 120 {
		m.views.Detail = v.slideOpen
	} else {
		v.peek = v.slideOpen
	}
	return tea.Batch(m.saveState(), m.armSlide())
}

// stopSlide ends a slide at once; a tick still in flight is dropped by its generation.
func (m *Model) stopSlide() {
	m.vw.slide, m.vw.slideBusy = 0, false
	m.vw.slideGen++
}

func (m *Model) onSlide(r slideMsg) tea.Cmd {
	v := m.vw
	if r.gen != v.slideGen || v.slide == 0 {
		return nil
	}
	v.slideBusy = false
	if v.slideOpen {
		v.slide++
	} else {
		v.slide--
	}
	if v.slide <= 0 || v.slide >= 4 {
		v.slide = 0
		return nil
	}
	return m.armSlide()
}

// resizeDetail is > and < with a view shown: the side detail's share, 25-70 in steps of 5 (4.9.b).
func (m *Model) resizeDetail(d int) (tea.Cmd, bool) {
	if !m.sideShown() {
		return m.flash("side detail is closed", false), false
	}
	pct := m.detailPct()
	n := pct + d
	if n < minPct || n > maxPct {
		return m.flash(fmt.Sprintf("detail at %d%%", pct), false), true
	}
	m.views.DetailPct = n
	if err := saveState(m.o.StatePath, m.appState()); err != nil {
		return m.flash("couldn't save the side detail width", true), true
	}
	cwid := m.chatWidth()
	if w, held := agentWidth(cwid, n); held && m.w >= 120 {
		if cwid*n/100 < 44 {
			return m.flash(fmt.Sprintf("detail %d%%, held at 44 columns (panel minimum)", n), false), true
		}
		return m.flash(fmt.Sprintf("detail %d%%, held at %d columns (list minimum)", n, w), false), true
	}
	return m.flash(fmt.Sprintf("detail %d%%", n), false), true
}

// settle asks for the selected commit's detail once the cursor has rested 150 ms (one o.Tick).
func (m *Model) settle() tea.Cmd {
	if m.tab() != "git" || m.gitSub() != "graph" || !m.sideShown() && m.vw.slide == 0 {
		return nil
	}
	m.vw.settleGen++
	gen := m.vw.settleGen
	return m.o.Tick(150*time.Millisecond, func(time.Time) tea.Msg { return settleMsg{gen} })
}

func (m *Model) onSettle(r settleMsg) tea.Cmd {
	if r.gen != m.vw.settleGen || !m.sideShown() {
		return nil
	}
	c, ok := m.selCommit()
	if !ok {
		return nil
	}
	if _, have := m.vw.details[c.Hash]; have || m.vw.detailBusy[c.Hash] {
		return nil
	}
	m.vw.detailDue = c.Hash
	return tea.Batch(m.pump(), m.startSpin())
}

// ---- the c list (4.11.c): one row per top-level chat, in the order menu's picker overlay at the palette's width ----

type chatPick struct {
	links []data.ChatLink
	title string
	cur   int
}

func (m Model) pickBlock(p *chatPick, w, h int) []string {
	bw := min(72, w-4)
	inner := bw - 2
	rw, aw := 0, 0
	for _, l := range p.links {
		if l.Run > 0 {
			rw = max(rw, rlen(fmt.Sprintf("run %d", l.Run)))
		}
		aw = max(aw, rlen(actionWords(l, 0)))
	}
	runW := 0
	if rw > 0 {
		runW = rw + 2
	}
	showA := inner-2-runW-(aw+2)-6 >= 16
	now := m.o.Now()
	var body []string
	for i, l := range p.links {
		cells := []cell{sp(1), cs(l.ThreadTitle, sFg)}
		if rw > 0 {
			run := ""
			if l.Run > 0 {
				run = fmt.Sprintf("  run %d", l.Run)
			}
			cells = append(cells, cw(run, sMuted, runW))
		}
		if showA {
			cells = append(cells, cw("  "+actionWords(l, 0), sMuted, aw+2))
		}
		cells = append(cells, cw(ago(l.At, now), sMuted, 5).right(), sp(1))
		body = append(body, cols(inner, i == p.cur, true, cells...))
	}
	bh := len(p.links) + 2
	return overlay(w, h, box(bw, bh, p.title, fmt.Sprintf("%d chats", len(p.links)), true, body), (w-bw)/2, max(0, (h-bh)/2))
}

func (m *Model) pickChatOpen() tea.Cmd {
	p := m.vw.cpick
	l := p.links[p.cur]
	return m.openViewChat(m.loadedBE, l.ThreadID, l.ThreadTitle, m.loadedPath())
}
