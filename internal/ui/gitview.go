package ui

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
	"github.com/ServiceWare20/tec-h/internal/graph"

	"github.com/aymanbagabas/go-osc52/v2"
	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Git view: Graph, Branches, PRs and the Diff (git-stats plan 4.2, 4.11; DESIGN.md 7.15).

type commitItem struct {
	c      data.Commit
	r4, r9 graph.Row // the graph cells at 4 lanes (below 100 columns) and at 9
}

func (i commitItem) FilterValue() string {
	return i.c.Subject + " " + i.c.Hash + " " + i.c.Author + " " + strings.Join(i.c.Refs, " ")
}

// branchItem is a branch row, or a heading ("Local  N") or the blank row between the groups.
type branchItem struct {
	b     data.Branch
	head  string
	n     int
	blank bool
}

func (i branchItem) FilterValue() string { return i.b.Name + " " + i.b.Subject }

type prItem struct{ p data.PR }

func (i prItem) FilterValue() string {
	return fmt.Sprintf("#%d %s %s", i.p.Number, i.p.Title, i.p.Head)
}

// viewDraw is what a view's rows need besides the row itself.
type viewDraw struct {
	wide  bool
	base  bool // the Branches base column: list width 120 and up (S1.7)
	lanes int  // 4 or 9
	gw    int  // graph cells
	t3    bool // PRs from T3's own records: no checks, no age
	loc   *time.Location
	spin  string // the spinner frame for loading rows
}

// lane colours (DESIGN §2): info, warning, success, then three of T3's provider colours; no text is drawn in them.
var laneStyles = []lipgloss.Style{sInfo, sWarn, sOk,
	lipgloss.NewStyle().Foreground(lipgloss.Color("#8c7bd1")), lipgloss.NewStyle().Foreground(lipgloss.Color("#d97757")), lipgloss.NewStyle().Foreground(lipgloss.Color("#4d9f8a"))}

func short8(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

// refsOf drops origin/HEAD and the "HEAD -> " mark.
func refsOf(rs []string) []string {
	var out []string
	for _, r := range rs {
		r = strings.TrimPrefix(r, "HEAD -> ")
		if r != "origin/HEAD" && r != "" {
			out = append(out, r)
		}
	}
	return out
}

// refsLabel is a Graph row's labels: two at most, each cut to 22, all to 30, then two spaces.
func refsLabel(rs []string) string {
	rs = refsOf(rs)
	if len(rs) == 0 {
		return ""
	}
	if len(rs) > 2 {
		rs = rs[:2]
	}
	for i := range rs {
		rs[i] = cut(rs[i], 22)
	}
	return cut(strings.Join(rs, ", "), 30) + "  "
}

// plusN is " +N" for the other top-level chats of a log (2.X.a), "" for none.
func plusN(links []data.ChatLink) string {
	if n := data.OtherChats(links); n > 0 {
		return fmt.Sprintf(" +%d", n)
	}
	return ""
}

// chatCell is the list column: the first chat, then " +N" kept whole; the title is cut first (1.5.a).
func chatCell(links []data.ChatLink, w int) string {
	if len(links) == 0 {
		return ""
	}
	p := plusN(links)
	return " " + cut(links[0].ThreadTitle, w-1-rlen(p)) + p
}

func (d rowDelegate) commitRow(it commitItem, iw int, sel bool) string {
	c, r := it.c, it.r9
	if d.vd.lanes == 4 {
		r = it.r4
	}
	cells := []cell{sp(1)}
	for i := range d.vd.gw {
		g, st := " ", sFg
		if i < len(r.Cells) && r.Cells[i].Glyph != 0 {
			gc := r.Cells[i]
			g, st = string(gc.Glyph), laneStyles[gc.Lane%len(laneStyles)]
			if gc.Glyph == '…' {
				st = sMuted
			}
		}
		cells = append(cells, cw(g, st, 1))
	}
	cells = append(cells, sp(1))
	fixed := 1 + d.vd.gw + 1 + 5
	if d.vd.wide {
		cells = append(cells, cw(short8(c.Hash), sMuted, 9))
		fixed += 9 + 24 + 20
	}
	if refs := refsLabel(c.Refs); refs != "" {
		cells = append(cells, cw(refs, sFgB, min(rlen(refs), max(0, iw-fixed))))
	}
	cells = append(cells, cs(c.Subject, sFg))
	if d.vd.wide {
		cells = append(cells, cw(chatCell(c.ChatLinks(), 23), sMuted, 24), cw(" "+cut(c.Author, 18), sMuted, 20))
	}
	return cols(iw, sel, d.focus, append(cells, cw(ago(c.When, d.now), sMuted, 5).right())...)
}

func upstreamCell(b data.Branch) (string, lipgloss.Style) {
	if b.Gone {
		return "gone", sWarn
	}
	t := ""
	if b.Ahead > 0 {
		t = fmt.Sprintf("↑%d ", b.Ahead)
	}
	if b.Behind > 0 {
		t += fmt.Sprintf("↓%d", b.Behind)
	}
	return t, sFg
}

func (d rowDelegate) branchRow(it branchItem, iw int, sel bool) string {
	switch {
	case it.blank:
		return strings.Repeat(" ", iw)
	case it.head != "":
		return cols(iw, false, false, sp(1), ce(it.head+"  ", sFgB), cs(fmt.Sprint(it.n), sMuted))
	}
	b := it.b
	ns := sFg
	switch {
	case b.Remote:
		ns = sMuted
	case b.Head:
		ns = sFgB
	}
	cur := " "
	if b.Head {
		cur = "*"
	}
	up, us := upstreamCell(b)
	cells := []cell{sp(1), cw(cur, sFgB, 2)}
	if d.vd.wide {
		cells = append(cells, cw(b.Name, ns, 33), sp(1), cw(up, us, 12))
		if d.vd.base {
			cells = append(cells, cw(baseText(b), sMuted, 16))
		}
		cells = append(cells, cw(fish(homePath(b.Worktree, d.home), 34), sMuted, 36), cs(b.Subject, sMuted))
	} else {
		cells = append(cells, cs(b.Name, ns), sp(1), cw(up, us, 10))
	}
	return cols(iw, sel, d.focus, append(cells, cw(ago(b.When, d.now), sMuted, 5).right())...)
}

func prState(p data.PR) (string, lipgloss.Style) {
	switch {
	case p.Draft:
		return "draft", sMuted
	case p.State == "OPEN":
		return "open", sOk
	case p.State == "MERGED":
		return "merged", sInfo
	}
	return strings.ToLower(p.State), sMuted
}

func checkGlyph(c string) (string, lipgloss.Style) {
	switch c {
	case "pass":
		return gDone, sOk
	case "fail":
		return gFail, sErr
	case "pending":
		return gQueue, sWarn
	}
	return " ", sMuted
}

func (d rowDelegate) prRow(it prItem, iw int, sel bool) string {
	p := it.p
	st, sst := prState(p)
	g, gs := checkGlyph(p.Checks)
	cw2 := 2
	if d.vd.wide {
		cw2 = 8
	}
	if n := checkTotal(p); d.vd.wide && n > 0 && g != " " { // "✕ 42" from cw 100 (spec e1)
		g += fmt.Sprintf(" %d", n)
	}
	if d.vd.t3 {
		g = ""
	}
	cells := []cell{sp(1), cw(fmt.Sprintf("#%d", p.Number), sFgB, 5), cw(st, sst, 8), cw(g, gs, cw2), cs(p.Title, sFg)}
	if d.vd.wide {
		br := ""
		if p.Head != "" {
			br = " " + cut(p.Head, 18) + " → " + p.Base
		}
		cells = append(cells, cw(br, sMuted, 34), cw(chatCell(p.ChatLinks(), 25), sFg, 26))
	}
	a := ""
	if !d.vd.t3 && !p.Updated.IsZero() {
		a = ago(p.Updated, d.now)
	}
	return cols(iw, sel, d.focus, append(cells, cw(a, sMuted, 5).right())...)
}

// fillGraph lists the commits of the graph shown (all branches, or one branch's) and keeps the selected commit.
func (m *Model) fillGraph() tea.Cmd {
	v := m.vw
	lg := v.lg
	if v.bref != "" {
		lg = v.blg
	}
	nodes := make([]graph.Node, len(lg.Commits))
	for i, c := range lg.Commits {
		nodes[i] = graph.Node{Hash: c.Hash, Parents: c.Parents}
	}
	r4, r9 := graph.Rows(nodes, 4), graph.Rows(nodes, 9)
	items := make([]list.Item, len(lg.Commits))
	for i, c := range lg.Commits {
		items[i] = commitItem{c, r4[i], r9[i]}
	}
	sel := ""
	if it, ok := m.vw.gitL.SelectedItem().(commitItem); ok {
		sel = it.c.Hash
	}
	cmd := setRows(&m.vw.gitL, items)
	for i, it := range m.vw.gitL.VisibleItems() {
		if it.(commitItem).c.Hash == sel {
			m.vw.gitL.Select(i)
		}
	}
	return tag(lGit, cmd)
}

func (m *Model) fillBranches() {
	var loc, rem []list.Item
	for _, b := range m.vw.lg.Branches {
		if b.Remote {
			rem = append(rem, branchItem{b: b})
		} else {
			loc = append(loc, branchItem{b: b})
		}
	}
	items := append([]list.Item{branchItem{head: "Local", n: len(loc)}}, loc...)
	if len(rem) > 0 {
		items = append(items, branchItem{blank: true}, branchItem{head: "Remote", n: len(rem)})
		items = append(items, rem...)
	}
	sel := m.vw.branchL.Index()
	setRows(&m.vw.branchL, items)
	m.vw.branchL.Select(sel)
	skipHeads(&m.vw.branchL, 1)
}

func (m *Model) fillPRs() {
	ps := append([]data.PR(nil), m.vw.pl.PRs...)
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].State == "OPEN" && ps[j].State != "OPEN" })
	items := make([]list.Item, len(ps))
	for i, p := range ps {
		items[i] = prItem{p}
	}
	sel := m.vw.prL.Index()
	setRows(&m.vw.prL, items)
	m.vw.prL.Select(sel)
}

// skipHeads moves the cursor off heading and blank rows, in direction d, else back.
func skipHeads(l *list.Model, d int) {
	items := l.VisibleItems()
	head := func(i int) bool {
		switch it := items[i].(type) {
		case branchItem:
			return it.head != "" || it.blank
		case appItem:
			return !it.row
		}
		return false
	}
	i := l.Index()
	for _, dir := range []int{d, -d} {
		for j := i; j >= 0 && j < len(items); j += dir {
			if !head(j) {
				l.Select(j)
				return
			}
		}
	}
}

func (m Model) selCommit() (data.Commit, bool) {
	it, ok := m.vw.gitL.SelectedItem().(commitItem)
	return it.c, ok
}

func (m Model) selBranch() (data.Branch, bool) {
	it, ok := m.vw.branchL.SelectedItem().(branchItem)
	return it.b, ok && it.head == "" && !it.blank
}

func (m Model) selPR() (data.PR, bool) {
	it, ok := m.vw.prL.SelectedItem().(prItem)
	return it.p, ok
}

// diffCommit is the commit the Diff shows.
func (m Model) diffCommit() (data.Commit, bool) {
	lg := m.vw.lg
	if m.vw.bref != "" {
		lg = m.vw.blg
	}
	for _, c := range lg.Commits {
		if c.Hash == m.vw.diffHash {
			return c, true
		}
	}
	return data.Commit{}, false
}

// ---- the chat rows (tie-breaker-1, S2.X): one give-way for the Graph detail row and the Diff header ----

const guessFull, guessShort = " (guess: chats shared this checkout)", " (guess)"

// linkRow is a commit's chat row in w cells: "made in: <chat> +N" (flex, +N kept) · "run N" (kept) · the guess mark (kept,
// short form last) · the key hint (dropped first).
func linkRow(links []data.ChatLink, w int) []seg {
	if len(links) == 0 {
		return []seg{{t: "no chat linked to this commit", st: sMuted}}
	}
	l := links[0]
	run, plus, hint := "", plusN(links), "  c opens it"
	if l.Run > 0 {
		run = fmt.Sprintf("  run %d", l.Run)
	}
	if plus != "" {
		hint = "  c lists them"
	}
	mark := func(s string) string {
		if l.Guess {
			return s
		}
		return ""
	}
	row := func(title, mk string, c bool) []seg {
		out := []seg{{t: "made in: ", st: sMuted}, {t: title + plus, st: sFg}, {t: run, st: sMuted}, {t: mk, st: sMuted}}
		if c {
			out = append(out, seg{t: "  ", st: sFg}, seg{t: "c", st: sFgB}, seg{t: hint[3:], st: sMuted})
		}
		return out
	}
	t := l.ThreadTitle
	base := 9 + rlen(t) + rlen(plus) + rlen(run)
	switch full := mark(guessFull); {
	case base+rlen(full)+rlen(hint) <= w:
		return row(t, full, true)
	case base+rlen(full) <= w:
		return row(t, full, false)
	case w-9-rlen(plus)-rlen(run)-rlen(full) >= 8:
		return row(cut(t, w-9-rlen(plus)-rlen(run)-rlen(full)), full, false)
	}
	return row(cut(t, w-9-rlen(plus)-rlen(run)-rlen(mark(guessShort))), mark(guessShort), false)
}

// prMadeRow is a PR's detail third row in w cells: "made in: <chat> +N" > "c opens it" > "w opens the PR"; whole hints drop
// first, the last first, then the title is cut (1.3.e).
func prMadeRow(links []data.ChatLink, w int) []seg {
	var head []seg
	hints := [][]seg{{{t: "  ", st: sFg}, {t: "c", st: sFgB}, {t: " opens it", st: sMuted}}, {{t: "  ", st: sFg}, {t: "w", st: sFgB}, {t: " opens the PR", st: sMuted}}}
	plus := plusN(links)
	if plus != "" {
		hints[0][2].t = " lists them"
	}
	if len(links) > 0 {
		head = []seg{{t: "made in: ", st: sMuted}, {t: links[0].ThreadTitle + plus, st: sFg}}
	} else {
		head, hints = []seg{{t: "no chat linked to this PR", st: sMuted}}, hints[1:]
	}
	for k := len(hints); k >= 0; k-- {
		r := append([]seg(nil), head...)
		for _, h := range hints[:k] {
			r = append(r, h...)
		}
		if segLen(r) <= w {
			return r
		}
	}
	if len(links) == 0 {
		return []seg{{t: cut(head[0].t, w), st: sMuted}}
	}
	return []seg{{t: "made in: ", st: sMuted}, {t: cut(links[0].ThreadTitle, w-9-rlen(plus)) + plus, st: sFg}}
}

// fitSegs keeps segments within n cells, cutting the one that does not fit with ….
func fitSegs(ss []seg, n int) []seg {
	if segLen(ss) <= n {
		return ss
	}
	return cutSegs(ss, n, false)
}

func (m Model) when(t time.Time) string { return t.In(m.o.Now().Location()).Format("Mon 2 Jan 15:04") }

// detailLine is one line of a 3-row detail area: a gutter cell, then the segments cut to the rest.
func detailLine(iw int, ss []seg) string { return " " + renderBar(fitSegs(ss, iw-1), iw-1) }

func (m Model) graphDetail(c data.Commit, iw int) []string {
	now := m.o.Now()
	l2 := []seg{{t: c.Author, st: sMuted}, {t: "  " + m.when(c.When) + ", " + agoText(c.When, now), st: sMuted}}
	if rs := refsOf(c.Refs); len(rs) > 0 {
		l2 = append(l2, seg{t: "  " + strings.Join(rs, ", "), st: sFg})
	}
	return []string{detailLine(iw, []seg{{t: short8(c.Hash) + "  ", st: sFgB}, {t: c.Subject, st: sFg}}), detailLine(iw, l2), detailLine(iw, linkRow(c.ChatLinks(), iw-1))}
}

// checkTotal is the PR's checks in its rollup; 0 without gh.
func checkTotal(p data.PR) int { return p.ChecksPassed + p.ChecksFailed + p.ChecksPending }

// checkWords is the rollup in words with its count: "✕ failing, 42 checks" (spec e1).
func checkWords(p data.PR) (string, lipgloss.Style) {
	w, st := "none", sMuted
	switch p.Checks {
	case "pass":
		w, st = gDone+" passing", sOk
	case "fail":
		w, st = gFail+" failing", sErr
	case "pending":
		w, st = gQueue+" pending", sWarn
	}
	if n := checkTotal(p); n > 0 && w != "none" {
		w += fmt.Sprintf(", %d %s", n, map[bool]string{true: "check", false: "checks"}[n == 1])
	}
	return w, st
}

// baseText is a branch's base, "(guess)" after one read from the upstream or the history.
func baseText(b data.Branch) string {
	if b.BaseGuess && b.Base != "" {
		return b.Base + " (guess)"
	}
	return b.Base
}

// oneLabel is the one-branch Graph label in w cells (DESIGN-git-stats S1.7.F1): the esc hint drops, "commits shown"
// becomes "commits", the name is cut while it keeps 8 cells, the base clause drops whole, then the name is cut further.
func oneLabel(b data.Branch, n int, esc string, w int) string {
	bc := ""
	if b.Base != "" {
		bc = ", base " + baseText(b)
	}
	for _, f := range [][2]string{{" commits shown", "  ·  " + esc + " shows all"}, {" commits shown", ""}, {" commits", ""}} {
		if t := fmt.Sprintf("%s: %d%s%s%s", b.Name, n, f[0], bc, f[1]); rlen(t) <= w {
			return t
		}
	}
	rest := fmt.Sprintf(": %d commits", n)
	if room := w - rlen(rest+bc); bc != "" && room >= min(8, rlen(b.Name)) {
		return cut(b.Name, room) + rest + bc
	}
	return cut(b.Name, max(1, w-rlen(rest))) + rest
}

func reviewWord(r string) string {
	if r == "" {
		return "none"
	}
	return strings.ReplaceAll(strings.ToLower(r), "_", " ")
}

func (m Model) prDetail(p data.PR, iw int) []string {
	st, sst := prState(p)
	cw, cst := checkWords(p)
	l2 := []seg{{t: st, st: sst}, {t: "  checks ", st: sMuted}, {t: cw, st: cst}, {t: "  review " + reviewWord(p.Review) + "  ", st: sMuted},
		{t: p.Base + " ← " + p.Head, st: sFg}, {t: "  ", st: sFg}, {t: fmt.Sprintf("+%d", p.Added), st: sOk}, {t: fmt.Sprintf(" -%d", p.Deleted), st: sErr}, {t: "  " + p.Author, st: sMuted}}
	if m.vw.pl.Source == "t3" { // T3's own records: no checks, review, branches or changes
		l2 = []seg{{t: st, st: sst}, {t: "  from T3's records", st: sMuted}}
	}
	return []string{detailLine(iw, []seg{{t: fmt.Sprintf("#%d  ", p.Number), st: sFgB}, {t: p.Title, st: sFg}}), detailLine(iw, l2), detailLine(iw, prMadeRow(p.ChatLinks(), iw-1))}
}

// ---- the Diff: one viewport, the way git show reads ----

func files(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

func (m Model) diffLines(c data.Commit, d data.CommitDetail, w int) []string {
	now := m.o.Now()
	line := func(ss ...seg) string { return renderBar(fitSegs(ss, w), w) }
	out := []string{line(seg{t: short8(c.Hash) + "  ", st: sFgB}, seg{t: c.Subject, st: sFg}),
		line(seg{t: c.Author + "  " + m.when(c.When) + ", " + agoText(c.When, now), st: sMuted}),
		line(linkRow(c.ChatLinks(), w)...), ""}
	add, del, bin := 0, 0, 0
	for _, f := range d.Files {
		add, del = add+f.Added, del+f.Deleted
		if f.Binary {
			bin++
		}
	}
	sum := []seg{{t: files(len(d.Files)) + "  ", st: sFgB}, {t: fmt.Sprintf("+%d ", add), st: sOk}, {t: fmt.Sprintf("-%d", del), st: sErr}}
	if bin > 0 {
		sum = append(sum, seg{t: fmt.Sprintf("  ·  %d binary", bin), st: sMuted})
	}
	out = append(out, line(sum...))
	shown := d.Files
	if d.Cut && len(shown) > 6 {
		shown = shown[:6]
	}
	for _, f := range shown {
		if f.Binary {
			out = append(out, cols(w, false, false, ce("  binary   ", sMuted), cs(f.Path, sFg).left()))
		} else {
			out = append(out, cols(w, false, false, cw(fmt.Sprintf("+%d", f.Added), sOk, 6).right(), ce(padL(fmt.Sprintf("-%d", f.Deleted), 5)+"  ", sErr), cs(f.Path, sFg).left()))
		}
	}
	if n := len(d.Files) - len(shown); n > 0 {
		out = append(out, line(seg{t: fmt.Sprintf("  … %d more %s", n, map[bool]string{true: "file", false: "files"}[n == 1]), st: sMuted}))
	}
	for _, f := range d.Files {
		out = append(out, "")
		note := fmt.Sprintf("  +%d -%d", f.Added, f.Deleted)
		if f.Binary {
			note = "  binary file, not shown"
		}
		out = append(out, cols(w, false, false, cs(f.Path, sFgB).left(), ce(note, sMuted)))
		for _, l := range strings.Split(f.Patch, "\n") {
			switch {
			case l == "" || strings.HasPrefix(l, "index ") || strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ ") ||
				strings.HasPrefix(l, "new file") || strings.HasPrefix(l, "deleted file") || strings.HasPrefix(l, "Binary files") || strings.HasPrefix(l, "diff --git "):
				continue
			case strings.HasPrefix(l, "@@"):
				out = append(out, line(seg{t: l, st: sInfo}))
			case l[0] == '+':
				out = append(out, line(seg{t: l, st: sOk}))
			case l[0] == '-':
				out = append(out, line(seg{t: l, st: sErr}))
			default:
				out = append(out, line(seg{t: l, st: sFg}))
			}
		}
	}
	if d.Cut {
		out = append(out, "", line(seg{t: fmt.Sprintf("Cut at 2,000 patch lines (%s).", files(len(d.Files))), st: sFg}),
			line(seg{t: m.firstKey("web.open"), st: sFgB}, seg{t: " opens the whole commit on GitHub.", st: sMuted}))
	}
	for i, l := range out {
		if l == "" {
			out[i] = strings.Repeat(" ", w)
		}
	}
	return out
}

// fillDiff makes the Diff rebuild its page on the next layout.
func (m *Model) fillDiff() { m.vw.dkey = diffKey{} }

type diffKey struct {
	hash string
	w    int
	have bool
}

// syncDiff sets the Diff viewport to the commit's page when the commit, the width or the detail changed.
func (m *Model) syncDiff(w, h int) {
	m.vw.dvp.Width, m.vw.dvp.Height = max(1, w), max(1, h)
	d, ok := m.vw.details[m.vw.diffHash]
	k := diffKey{m.vw.diffHash, w, ok}
	if k == m.vw.dkey {
		return
	}
	c, _ := m.diffCommit()
	m.vw.dkey = k
	if !ok || d.err != "" {
		m.vw.dvp.SetContent("")
		return
	}
	m.vw.dvp.SetContent(strings.Join(m.diffLines(c, d.d, w), "\n"))
}

// ---- actions ----

// gitOpen is enter in Git: Graph → its Diff, Branches → that branch's Graph, PRs → the detail area on or off.
func (m *Model) gitOpen() (tea.Cmd, bool) {
	v := m.vw
	switch m.gitSub() {
	case "graph":
		c, ok := m.selCommit()
		if !ok || v.diff {
			return nil, false
		}
		v.diff, v.diffHash = true, c.Hash // the side detail keeps its setting; the Diff just does not draw it
		m.vw.dvp.GotoTop()
		if _, ok := v.details[c.Hash]; !ok && !v.detailBusy[c.Hash] {
			v.detailDue = c.Hash
		}
		return tea.Batch(m.pump(), m.startSpin()), true
	case "branches":
		b, ok := m.selBranch()
		if !ok {
			return nil, false
		}
		v.bref, v.blog, v.blg = b.Name, load{}, data.GitLog{}
		m.st.Git.Sub = ""
		m.vw.gitL.ResetFilter()
		m.vw.gitL.SetItems(nil)
		v.blog.want(false)
		return tea.Batch(m.saveState(), m.pump(), m.startSpin()), true
	case "prs":
		v.prOff = !v.prOff
	}
	return nil, true
}

// gitBack is esc in Git: the Diff, then one branch's graph, then a kept filter; false when there is nothing to close.
func (m *Model) gitBack() (tea.Cmd, bool) {
	v := m.vw
	switch {
	case v.diff:
		v.diff = false
	case m.gitSub() == "graph" && v.bref != "":
		v.bref = ""
		m.vw.gitL.ResetFilter()
		return m.fillGraph(), true
	default:
		return nil, false
	}
	return nil, true
}

// gitLinks is the chat log of the selected commit (Graph, Diff) or PR.
func (m Model) gitLinks() (links []data.ChatLink, what, title string, ok bool) {
	switch {
	case m.vw.diff:
		c, ok := m.diffCommit()
		return c.ChatLinks(), "commit", "Chats that made " + short8(c.Hash), ok
	case m.gitSub() == "graph":
		c, ok := m.selCommit()
		return c.ChatLinks(), "commit", "Chats that made " + short8(c.Hash), ok
	case m.gitSub() == "prs":
		p, ok := m.selPR()
		return p.ChatLinks(), "PR", fmt.Sprintf("Chats on PR #%d", p.Number), ok
	}
	return nil, "", "", false
}

// gitChat is c: no link → the flash; one top-level chat → opens it; several → the c list (4.11.c).
func (m *Model) gitChat() (tea.Cmd, bool) {
	links, what, title, ok := m.gitLinks()
	if !ok {
		return nil, false
	}
	first := firstPerChat(links)
	switch len(first) {
	case 0:
		return m.flash("no chat linked to this "+what, false), true
	case 1:
		return m.openViewChat(m.loadedBE, first[0].ThreadID, first[0].ThreadTitle, m.loadedPath()), true
	}
	m.vw.cpick = &chatPick{links: first, title: title}
	m.overlay = ovPicker
	return nil, true
}

// firstPerChat is each top-level chat's first entry, in log order.
func firstPerChat(links []data.ChatLink) []data.ChatLink {
	seen := map[string]bool{}
	var out []data.ChatLink
	for _, l := range links {
		if !seen[l.ThreadID] {
			seen[l.ThreadID] = true
			out = append(out, l)
		}
	}
	return out
}

// openViewChat opens a chat of project on machine be in the Chats view.
func (m *Model) openViewChat(be data.Backend, id, title, project string) tea.Cmd {
	if be == nil {
		return nil
	}
	c := &chat{be: be, id: id, title: title, project: project}
	m.setChat(c)
	m.overlay = ovNone
	m.swapped = false
	m.setFocus(pBox)
	return tea.Batch(m.leaveView(), m.pump())
}

// loadedPath is the loaded project's folder, "" with none: Git's chats and the project's sub-agents belong to it.
func (m Model) loadedPath() string {
	if m.loadedProj == nil {
		return ""
	}
	return m.loadedProj.Path
}

// gitCopy is y: the full hash over OSC 52, which works over ssh in Ghostty.
func (m *Model) gitCopy() (tea.Cmd, bool) {
	c, ok := m.selCommit()
	if m.vw.diff {
		c, ok = m.diffCommit()
	}
	if !ok || m.gitSub() != "graph" {
		return nil, false
	}
	w := m.o.Clip
	if w == nil {
		w = os.Stderr
	}
	hash := c.Hash
	return func() tea.Msg {
		if _, err := osc52.New(hash).WriteTo(w); err != nil {
			return noteMsg{"couldn't copy: " + oneLine(err.Error()), true}
		}
		return noteMsg{"copied " + hash[:min(7, len(hash))], false}
	}, true
}

// gitWeb is w: the commit, the branch or the PR on GitHub.
func (m *Model) gitWeb() (tea.Cmd, bool) {
	base := m.vw.lg.WebBase
	url := ""
	switch {
	case m.vw.diff:
		if c, ok := m.diffCommit(); ok && base != "" {
			url = base + "/commit/" + c.Hash
		}
	case m.gitSub() == "graph":
		if c, ok := m.selCommit(); ok && base != "" {
			url = base + "/commit/" + c.Hash
		}
	case m.gitSub() == "branches":
		if b, ok := m.selBranch(); ok && base != "" {
			name := b.Name
			if b.Remote {
				_, name, _ = strings.Cut(name, "/")
			}
			url = base + "/tree/" + name
		}
	case m.gitSub() == "prs":
		if p, ok := m.selPR(); ok {
			url = p.URL
		}
	}
	if url == "" {
		return m.flash("no web link", false), false
	}
	return m.openLink(url)
}
