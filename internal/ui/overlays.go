package ui

import (
	"fmt"
	"strings"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/lipgloss"
)

// ---- help ----

// wrapKeys joins key labels with ", " and breaks onto more lines when longer than n.
func wrapKeys(ks []string, n int) []string {
	var out []string
	cur := ""
	for _, k := range ks {
		add := k
		if cur != "" {
			add = cur + ", " + k
		}
		if rlen(add) <= n || cur == "" {
			cur = add
		} else {
			out = append(out, cur+",")
			cur = k
		}
	}
	return append(out, cur)
}

func problems(n int) string {
	if n == 1 {
		return "1 problem"
	}
	return fmt.Sprintf("%d problems", n)
}

// helpLines is the help text for content width cw: keys-file problems, every action by group, then the built-in keys.
func (m Model) helpLines(cwid int) []string {
	l, _ := m.helpRows(cwid)
	return l
}

// helpRows is helpLines with its selectable rows; the selected one is painted across cwid (DESIGN §7.21).
func (m Model) helpRows(cwid int) ([]string, []helpItem) {
	const kw = 18
	ww := min(23, cwid-kw-12)
	dw := cwid - kw - ww - 2
	var out []string
	var items []helpItem
	row := func(it helpItem, ks []string, desc, where string, notes []string) {
		sel := len(items) == m.ke.sel
		it.start = len(out)
		kl, dl := wrapKeys(ks, kw), wrap(desc, dw) // a long text wraps under itself, so it is never cut
		for i := range max(len(kl), len(dl)) {
			k, d, wh := "", "", ""
			if i < len(kl) {
				k = kl[i]
			}
			if i < len(dl) {
				d = dl[i]
			}
			if i == 0 {
				wh = where
			}
			out = append(out, cols(cwid, sel, sel, cw(k, sFgB, kw), sp(1), cw(d, sFg, dw), sp(1), cw(wh, sMuted, ww).right()))
		}
		for _, n := range notes {
			for _, l := range wrap(n, cwid-kw-1) {
				out = append(out, cols(cwid, sel, sel, sp(kw+1), ce(l, sWarn)))
			}
		}
		it.n = len(out) - it.start
		items = append(items, it)
	}
	if len(m.o.Problems) > 0 {
		head := "Keys file: " + problems(len(m.o.Problems))
		path := cutStart(homePath(m.o.KeysPath, m.o.Home), cwid-rlen(head)-2) // the file name always shows
		out = append(out, cols(cwid, false, false, ce(head, sWarn), ce("  "+path, sMuted)))
		for _, p := range m.o.Problems {
			for i, l := range wrap(p.Text, cwid-8) {
				lab := ""
				if i == 0 && p.Line > 0 {
					lab = fmt.Sprintf("line %d", p.Line)
				}
				out = append(out, cols(cwid, false, false, cw(lab, sMuted, 8), ce(l, sFg)))
			}
		}
		out = append(out, "")
	}
	for _, g := range []string{gMove, gChat, gAgents, gView, gViews, gGit, gOpen2, gApp} {
		out = append(out, cols(cwid, false, false, ce(g, sFgB)))
		for i := range actions {
			a := &actions[i]
			if a.Group != g {
				continue
			}
			ks := keyLabels(m.keysOf(a.ID))
			if len(ks) == 0 {
				ks = []string{"(none)"}
			}
			row(helpItem{act: a}, ks, a.Desc, helpWhere(*a), ghosttyNotes(m.ke.g, m.keysOf(a.ID)))
		}
		out = append(out, "")
	}
	defs := reservedDefs()
	for gi, g := range []string{"Lists", "Scroll", "Editing"} {
		out = append(out, cols(cwid, false, false, ce(g, sFgB), ce("  built in, cannot be rebound", sMuted)))
		for _, r := range defs {
			if r.Group == g {
				row(helpItem{res: r}, keyLabels(r.Keys), r.Desc, scopesWhere(r.Scopes), nil)
			}
		}
		if gi < 2 {
			out = append(out, "")
		}
	}
	for i, l := range out {
		if l == "" {
			out[i] = strings.Repeat(" ", cwid)
		}
	}
	return out, items
}

func (m Model) helpDims(w, h int) (bw, bx, cwid, vh int) {
	bw = min(w-4, 100)
	return bw, (w - bw) / 2, bw - 4, h - 2
}

// helpBlock is the help list, then a ├─┤ rule and the edit strip; the list gives up the rows the strip needs.
func (m Model) helpBlock(w, h int) []string {
	bw, bx, cwid, _ := m.helpDims(w, h)
	total := len(m.helpText)
	var body []string
	for _, l := range strings.Split(m.help.View(), "\n") {
		body = append(body, inset(l, bw-2))
	}
	body = append(body, ruleMark)
	for _, l := range m.stripLines(cwid) {
		body = append(body, inset(l, bw-2))
	}
	label := fmt.Sprintf("%d/%d", min(m.help.YOffset+m.help.Height, total), total)
	return overlay(w, h, box(bw, h, "Keys and help", label, true, body), bx, 0)
}

// ---- palette ----

func paletteDims(w, h int) (bw, bh, bx, by int) {
	bw = min(72, w-4)
	bh = min(h-2, 35)
	return bw, bh, (w - bw) / 2, (h - bh) / 2
}

func (m Model) paletteBlock(w, h int) []string {
	bw, bh, bx, by := paletteDims(w, h)
	cwid := bw - 4
	total := len(m.palette.Items())
	vis := len(m.palette.VisibleItems())
	q := m.palette.FilterInput.Value()
	rows := bh - 3
	label := fmt.Sprintf("%d commands", total)
	switch {
	case q != "":
		label = fmt.Sprintf("%d of %d", vis, total)
	case rows < vis:
		label = fmt.Sprintf("%d of %d commands", rows, total)
	}
	body := []string{inset(sFg.Render("› ")+m.palette.FilterInput.View(), bw-2)}
	if vis == 0 {
		body = append(body, "")
		for _, l := range wrap(fmt.Sprintf("No command matches %q.", q), cwid) {
			body = append(body, inset(cols(cwid, false, false, ce(l, sFg)), bw-2))
		}
		body = append(body, inset(cols(cwid, false, false, ce("backspace edits the filter, esc closes.", sMuted)), bw-2))
	} else { // the selected entry in full under the list, always (7.22); the list gives up the rows
		full := m.delegate(true).rowFullText(m.palette.SelectedItem(), cwid)
		full = full[:min(len(full), max(0, rows-2))]
		lrows := rows - len(full) - 1
		body = append(body, m.drawList(lPalette, m.palette, true, bw-2, lrows)...)
		body = append(padTo(body, 1+lrows), stripBody(full, bw-2)...)
	}
	return overlay(w, h, box(bw, bh, "Commands", label, true, body), bx, by)
}

// ---- status bar and key row ----

// runField is the run state of the open chat, with the queued count.
func (m Model) runField() bfield {
	c := m.chat
	if c == nil || c.newChat || !c.have {
		return bfield{}
	}
	run, quiet := m.quietSegs(m.runSegs(threadStatus(c.state.Thread)))
	q := 0
	for _, p := range c.pending {
		if !p.sending && p.delivery == "queued" {
			q++
		}
	}
	f := bfield{pr: 2, keep: true, segs: run, short: quiet}
	if q > 0 {
		f.segs = append(run[:len(run):len(run)], seg{t: fmt.Sprintf("  ◌ %d queued", q), st: sWarn})
		f.short = append(run[:len(run):len(run)], seg{t: fmt.Sprintf("  ◌ %d", q), st: sWarn})
	}
	return f
}

// fishAll shortens every middle folder of a path (the short form of the status bar path).
func fishAll(p string) string {
	a := strings.Split(p, "/")
	for i := 1; i < len(a)-1; i++ {
		r := []rune(a[i])
		switch {
		case len(r) > 2 && r[0] == '.':
			a[i] = string(r[:2])
		case len(r) > 1 && r[0] != '.':
			a[i] = string(r[:1])
		}
	}
	return strings.Join(a, "/")
}

func (m Model) statusBar() string {
	c := m.chat
	be := m.loadedBE
	if c != nil && c.be != nil {
		be = c.be
	}
	if be == nil {
		be = m.rowBackend(m.sm)
	}
	name := ""
	switch {
	case be != nil:
		name = machineName(be)
	case len(m.machines) > 1:
		name = "All machines" // D5: no project and no chat yet
	}
	col := m.collapsed()
	f := []bfield{{pr: 10, keep: true, tcut: 1, segs: []seg{{t: name, st: sFgB}}}}
	if m.statusMsg != "" {
		st := m.statusStyle()
		mf := bfield{pr: 20, flex: true, segs: []seg{{t: m.statusMsg, st: st}}}
		if m.statusShort != "" {
			mf.short = []seg{{t: m.statusShort, st: st}}
		}
		f = append(f, mf)
	} else {
		f = append(f, m.guardStatusFields(be)...)
		f = append(f, m.ctlStatusFields()...)
		path, title := m.statusProject()
		pf := bfield{}
		if path != "" { // a path is a detail (2.1.c)
			pf = bfield{pr: 60, start: true, segs: []seg{{t: path, st: sMuted}}, short: []seg{{t: fishAll(path), st: sMuted}}}
		}
		newField := bfield{}
		if prov, rest := m.newText(); prov != "" || rest != "" {
			newField = bfield{pr: 30, flex: true, segs: []seg{{t: "new: ", st: sMuted}, {t: prov, st: sFgB}, {t: " · " + rest, st: sMuted}}}
		}
		if !col {
			f = append(f, pf, newField)
		} else if c != nil {
			if title != "" {
				f = append(f, bfield{pr: 30, keep: true, tcut: 2, segs: []seg{{t: title, st: sFgB}}})
			}
			f = append(f, pf)
			ct := m.chatTitle()
			if c.newChat {
				ct = "New chat"
			}
			if ct != "Chat" {
				f = append(f, bfield{pr: 40, flex: true, segs: []seg{{t: ct, st: sFgB}}})
			}
			if c.have && !c.newChat {
				f = append(f, bfield{pr: 50, segs: []seg{{t: shortModel(c.state.Thread.Model), st: sMuted}}})
			}
		} else {
			f = append(f, pf, newField)
		}
		rf := m.runField()
		if len(rf.segs) > 0 {
			rf.pr = 20
		}
		f = append(f, rf)
		if n := m.waitingCount(); m.views.Waiting && n > 0 {
			f = append(f, bfield{pr: 30, keep: true, segs: []seg{{t: fmt.Sprintf("◆ %d waiting", n), st: sWarn}}, short: []seg{{t: fmt.Sprintf("◆ %d", n), st: sWarn}}})
		}
	}
	return " " + renderBar(giveWay(f, m.w-2, seg{t: " │ ", st: sMuted}), m.w-2) + " "
}

// statusStyle colours the status message: error, fg for the help editor's Saved and Reset (DESIGN §7.21) and
// "Nothing to show in full" (§7.22), else warning.
func (m Model) statusStyle() lipgloss.Style {
	switch {
	case m.statusErr:
		return sErr
	case m.ke.okGen != 0 && m.ke.okGen == m.statusGen, m.wt.okGen != 0 && m.wt.okGen == m.statusGen: // and "Removed worktree"
		return sFg
	}
	return sWarn
}

// statusProject is the project path and title the status bar shows: the open chat's project, else the selected one.
func (m Model) statusProject() (path, title string) {
	c := m.chat
	switch {
	case c != nil && c.project != "":
		path = homePath(c.project, m.o.Home)
		title = m.projectTitle(c.project)
	case c != nil:
		return "", ""
	case m.loadedProj != nil:
		path, title = homePath(m.loadedProj.Path, m.o.Home), m.loadedProj.Title
	}
	return path, title
}

// projectTitle is the Project whose Path equals p once the list is loaded, else the path's last folder.
func (m Model) projectTitle(p string) string {
	for _, it := range m.proj.Items() {
		if pi, ok := it.(projItem); ok && pi.p.Path == p {
			return pi.p.Title
		}
	}
	return p[strings.LastIndex(p, "/")+1:]
}

type hint struct {
	keys, label string
	pr          int
}

// keyset is the key row for the current mode: "@id" and "@a|b" take keys in effect, other text is shown as is.
func (m Model) keyset() []hint {
	z := hint{"@sidebar.toggle", "hide sidebar", 1}
	switch {
	case m.swapped:
		z.label = "back to chat"
	case m.collapsed():
		z.label = "show sidebar"
	}
	sc := m.scope()
	switch {
	case m.overlay == ovAnswer:
		return m.answerKeys()
	case m.overlay == ovUsage:
		return []hint{{"j/k", "scroll", 2}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}
	case m.overlay == ovPlace && m.place != nil && m.place.offer:
		if m.o.Opener.Restart == nil {
			return []hint{{"@open|overlay.close", "close", 1}, {"@help", "help", 1}}
		}
		return []hint{{"j/k", "move", 1}, {"@open", "choose", 1}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}
	case m.overlay == ovPlace:
		return []hint{{"j/k", "move", 1}, {"@open", "open here", 1}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}
	case m.overlay == ovGuard:
		return m.guardKeys()
	case m.overlay == ovWorktree:
		return m.wtBoxKeys()
	case m.overlay == ovCtl:
		return m.boxKeys()
	case m.overlay == ovSpinner:
		return []hint{{"j/k", "move", 1}, {"@open", "choose", 1}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}
	case m.overlay == ovPicker && m.menu != nil:
		return []hint{{"j/k", "move", 1}, {"@picker.column", "next group", 1}, {"@open", "choose", 1}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}
	case m.overlay == ovPicker && m.vw.cpick != nil:
		return []hint{{"j/k", "move", 1}, {"@open", "open chat", 1}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}
	case m.overlay == ovPicker && m.menu == nil && !m.models[m.pk.label].have: // loading, or no catalog: nothing to pick yet
		return []hint{{"@overlay.close", "close", 1}, {"@help", "help", 1}}
	case m.overlay == ovPicker && m.pk.confirm:
		return []hint{{"@picker.update", "start the update", 1}, {"@overlay.close", "cancel", 1}, {"@help", "help", 1}}
	case m.overlay == ovPicker && sc.Mode == "overlay" && m.pickOwn(): // tec-h's own catalog: no T3 to update, no favorites
		return []hint{{"j/k", "move", 1}, {"@picker.column", "column", 1}, {"@open", "choose", 1}, {"/", "search", 2}, {"1-9", "pick", 3}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}
	case m.overlay == ovPicker && sc.Mode == "overlay" && !m.pickCat().Options && m.models[m.pk.label].have:
		return []hint{{"j/k", "move", 1}, {"@picker.column", "column", 1}, {"@open", "choose", 1}, {"@picker.update", "update T3", 1}, {"/", "search", 2},
			{"@picker.star", "star", 2}, {"1-9", m.digitsWord(), 3}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}
	case m.overlay == ovPicker && sc.Mode == "overlay":
		h := []hint{{"j/k", "move", 1}, {"@picker.column", "column", 1}, {"@open", "choose", 1}, {"/", "search", 2}, {"@picker.star", "star", 2}, {"1-9", m.digitsWord(), 3}}
		if it, ok := m.pickCur(); ok && it.m.Fast != nil { // F and U only where they act (DESIGN.md 7.4)
			h = append(h, hint{"@picker.fast", "fast", 3})
		}
		if it, ok := m.pickCur(); ok && it.m.Ultra {
			h = append(h, hint{"@picker.ultracode", "ultracode", 3})
		}
		return append(h, hint{"@overlay.close", "close", 1}, hint{"@help", "help", 1})
	case m.overlay == ovPicker:
		return []hint{{"enter", "keep", 1}, {"esc", "clear filter", 1}, {"esc ?", "help", 1}, {"ctrl+c", "quit", 1}}
	case m.overlay == ovPalette:
		return []hint{{"@palette.run", "run", 1}, {"@palette.up|palette.down", "move", 1}, {"type", "to filter", 2}, {"@overlay.close", "close", 1}}
	case m.overlay == ovHelp:
		return m.helpKeys()
	case sc.Panel == "filter":
		return []hint{{"enter", "keep", 1}, {"esc", "clear filter", 1}, {"esc ?", "help", 1}, {"ctrl+c", "quit", 1}}
	case sc.Panel == "branch":
		return m.branchKeys()
	}
	tokens := hint{"@stats.rows", "token column", 3}
	if m.views.StatsRows {
		tokens.label = "hide tokens"
	}
	switch m.focus {
	case pView:
		return m.viewKeys()
	case pBox:
		if h, ok := m.slashHints(); ok { // the / menu's keys while it is open (DESIGN-slash §4)
			return h
		}
		h := []hint{{"@chat.send", "send", 1}}
		if c := m.chat; c != nil && c.newChat && c.wt != nil {
			h = append(h, hint{"@focus.prev", "branch", 2})
		}
		h = append(h, hint{"ctrl+j", "new line", 2}, hint{"@box.leave", "leave box", 1}, hint{"@focus.next", "pane", 3})
		if m.collapsed() {
			h = append(h, hint{"esc z", "sidebar", 1})
		}
		return append(h, hint{"@palette", "commands", 2}, hint{"esc ?", "help", 1}, hint{"@quit.force", "quit", 2})
	case pTranscript:
		if m.chat != nil && m.chat.readOnly && m.parent == nil { // a --read-only pane: nothing to go back to
			return m.fullHint(m.markerHints([]hint{{"j/k", "scroll", 1}, {"@marker.next|marker.prev", "markers", 2}, {"@transcript.bottom", "end", 2}, {"@focus.next", "pane", 2}, {"@palette", "commands", 2}, {"@help", "help", 1}, {"@quit.force", "quit", 1}}))
		}
		if m.chat != nil && m.chat.readOnly {
			back := "back to chat"
			if m.paneOpen && !m.split() && !m.under[len(m.under)-1].agentThd { // esc lands on the tree
				back = "back to agents"
			}
			return m.fullHint([]hint{{"@back", back, 1}, {"j/k", "scroll", 1}, {"@focus.next", "pane", 2}, {"@agents.toggle", "agents", 2}, {"@palette", "commands", 2}, {"@help", "help", 1}})
		}
		h := []hint{{"j/k", "scroll", 1}, {"@marker.next|marker.prev", "markers", 2}, {"@transcript.bottom", "end", 2}, {"@box.focus", "type", 1}, {"@focus.next", "pane", 2}, z, {"@agents.toggle", "agents", 2},
			tokens, {"@palette", "commands", 2}, {"@ghostty.split", "split", 3}, {"@web.open", "web", 3}, {"@help", "help", 1}}
		return m.fullHint(m.withGuardStop(m.withAnswer(m.withOwn(m.markerHints(h)))))
	case pAgents:
		h := []hint{{"j/k", "move", 1}, {"@agents.open", "read", 1}, {"@order.menu", "order", 2}, {"/", "filter", 3}, {"@agents.expand", "expand", 2}, {"@agents.collapse", "collapse", 2}, {"@agents.toggle", "close", 1}}
		if m.views.StatsRows {
			h = append(h, hint{"@stats.rows", "hide tokens", 2})
		}
		return m.fullHint(m.withGuardStop(append(h, hint{"@agents.narrower&agents.wider", "width", 3}, hint{"@focus.next", "pane", 3}, hint{"@ghostty.split", "split", 3}, hint{"@palette", "commands", 2}, hint{"@help", "help", 1})))
	case pProjects:
		return m.fullHint([]hint{{"@open", "open", 1}, {"@focus.next", "pane", 1}, {"/", "filter", 2}, {"@machine.next", "machine", 2}, {"@chat.new", "new chat", 2}, {"@worktree.new", "worktree chat", 3}, {"@refresh", "refresh", 3}, z,
			{"@palette", "commands", 1}, {"@help", "help", 1}, {"@quit", "quit", 1}})
	case pMachine:
		return m.fullHint([]hint{{"@open", "switch", 1}, {"@focus.next", "pane", 1}, {"@machine.next", "next", 2}, {"@refresh", "refresh", 2}, z, {"@palette", "commands", 1}, {"@help", "help", 1}, {"@quit", "quit", 1}})
	}
	bar := hint{"@view.bar", "pin tabs", 3}
	if m.views.TabBar {
		bar.label = "unpin tabs"
	}
	return m.fullHint(m.withGuardStop(m.withAnswer(m.withOwn([]hint{{"@open", "open", 1}, {"@focus.next", "pane", 1}, {"@order.menu", "order", 2}, {"/", "filter", 3}, {"@agents.toggle", "agents", 2}, {"@view.git", "git", 3}, bar,
		{"@palette", "commands", 1}, {"@machine.next", "machine", 2}, {"@model.pick", "model", 3},
		{"@chat.new", "new chat", 2}, {"@worktree.new", "worktree chat", 3}, {"@chats.settled", "settled", 3}, {"@refresh", "refresh", 3}, z, {"@ghostty.split", "split", 3}, {"@ghostty.down", "below", 3}, {"@ghostty.place", "place", 3},
		{"@ghostty.tab", "tab", 3}, {"@web.open", "web", 3}, {"@usage.open", "usage", 3}, {"@help", "help", 1}, {"@quit", "quit", 1}}))))
}

// markerHints puts "enter open agent" first while an agent marker is selected (§7.24).
func (m Model) markerHints(h []hint) []hint {
	for _, p := range m.marks {
		if p.key == m.mkSel && p.mk.Kind == "agent" {
			return append([]hint{{"@marker.open", "open agent", 1}}, h...)
		}
	}
	return h
}

// fullHint adds view.full to a panel's key row (7.22): "E full text" before the last key; while the strip is open,
// "E close" right after the first, and "ctrl+p commands" gives way when the priority-1 keys would not fit.
func (m Model) fullHint(h []hint) []hint {
	if !m.full {
		return append(h[:len(h)-1:len(h)-1], hint{"@view.full", "full text", 3}, h[len(h)-1])
	}
	h = append([]hint{h[0], {"@view.full", "close", 1}}, h[1:]...)
	used := 1
	for _, x := range h {
		if x.pr == 1 {
			used += rlen(m.hintKeys(x.keys)) + rlen(x.label) + 3
		}
	}
	if used <= m.w {
		return h
	}
	var out []hint
	for _, x := range h {
		if x.keys != "@palette" {
			out = append(out, x)
		}
	}
	return out
}

// hintKeys is a key row entry's key text: "@id" and "@a|b" take the keys in effect, other text is shown as is.
// "@a|b" prints "j/k"; "@a&b" prints a pair as "[ ]" or "< >" (DESIGN-git-stats 7.3).
func (m Model) hintKeys(k string) string {
	if !strings.HasPrefix(k, "@") {
		return k
	}
	sep := "/"
	if strings.Contains(k, "&") {
		sep = " "
	}
	var parts []string
	for _, id := range strings.FieldsFunc(k[1:], func(r rune) bool { return r == '|' || r == '&' }) {
		if f := m.firstKey(id); f != "" {
			parts = append(parts, f)
		}
	}
	return strings.Join(parts, sep)
}

// withAnswer adds "R answer" after the first key while the chat R would answer waits (DESIGN 7.13 key rows).
func (m Model) withAnswer(h []hint) []hint {
	if th, be, ok := m.answerTarget(); ok && data.IsWaiting(th) {
		if _, can := be.(data.RequestReader); can {
			return append([]hint{h[0], {"@request.answer", "answer", 2}}, h[1:]...)
		}
	}
	return h
}

// withOwn fits a key row to an own chat (R3.U): no web app, so no "w web"; "x stop" after the first key while x would stop a run.
func (m Model) withOwn(h []hint) []hint {
	if _, be, ok := m.answerTarget(); !ok || !data.IsOwn(be) {
		return h
	}
	var out []hint
	for _, x := range h {
		if x.keys != "@web.open" {
			out = append(out, x)
		}
	}
	if _, _, ok := m.stopTarget(); ok {
		out = append([]hint{out[0], {"@run.stop", "stop", 1}}, out[1:]...)
	}
	return out
}

func (m Model) hintBar() string {
	type kl struct {
		k, l string
		pr   int
	}
	var ks []kl
	for _, h := range m.keyset() {
		if k := m.hintKeys(h.keys); k != "" {
			ks = append(ks, kl{k, h.label, h.pr})
		}
	}
	cost := func(k kl) int { return rlen(k.k) + rlen(k.l) + 3 }
	keep := map[int]bool{}
	used := 1
	for i, k := range ks {
		if k.pr == 1 {
			keep[i] = true
			used += cost(k)
		}
	}
	for _, p := range []int{2, 3} {
		for i, k := range ks {
			if k.pr == p && used+cost(k) <= m.w {
				keep[i] = true
				used += cost(k)
			}
		}
	}
	for used > m.w { // priority 1 alone can still be too wide on a narrow window: drop from the end, never the help key
		drop := -1
		for i := len(ks) - 1; i >= 0; i-- {
			if keep[i] && ks[i].l != "help" {
				drop = i
				break
			}
		}
		if drop < 0 {
			break
		}
		delete(keep, drop)
		used -= cost(ks[drop])
	}
	var b strings.Builder
	b.WriteString(" ")
	n := 1
	for i, k := range ks {
		if keep[i] {
			b.WriteString(sFgB.Render(k.k) + sMuted.Render(" "+k.l+"  "))
			n += cost(k)
		}
	}
	return b.String() + strings.Repeat(" ", max(0, m.w-n))
}
