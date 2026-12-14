package ui

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/lipgloss"
)

// collapsed reports whether the sidebar is hidden (forced under 80 columns).
func (m Model) collapsed() bool { return m.w < 80 || m.userCollapse }

func (m Model) sidebarWidth() int {
	if m.w >= 120 {
		return min(64, m.w*32/100)
	}
	return 32
}

// chatWidth is the width of the chat area.
func (m Model) chatWidth() int {
	if m.collapsed() {
		return m.w
	}
	return m.w - m.sidebarWidth()
}

func (m Model) bodyH() int { return max(1, m.h-2) }

func (m Model) sidebarVisible() bool { return !m.collapsed() || m.swapped }

// split reports whether the agent pane sits beside the transcript.
func (m Model) split() bool { return m.paneOpen && m.w >= 120 }

// treeOnly: the tree has replaced the transcript.
func (m Model) treeOnly() bool { return m.paneOpen && !m.split() && !m.agentThd }

// agentWidth is the pane width in the split: the user's share, never under 44 and never leaving the transcript under 36.
func agentWidth(cwid, pct int) (int, bool) {
	want := cwid * pct / 100
	w := max(44, min(cwid-36, want))
	return w, w != want
}

func (m Model) delegate(focus bool) rowDelegate {
	cg, crss := m.chatGuardMap()
	ag, arss := m.agentGuardMap()
	d := rowDelegate{focus: focus, now: m.o.Now(), home: m.o.Home, treeAt: m.treeAt(), keysOf: m.keysOf, tagW: m.tagW(), live: m.views.Live,
		motion: m.views.Motion, tick: m.ticks, chatGuard: cg, chatRSS: crss, agentGuard: ag, agentRSS: arss}
	if m.views.Waiting {
		d.wait = m.reqs
	}
	d.toks, _ = m.chatTokens()
	d.agToks = m.agentTokens()
	return d
}

// tagW is the width of the machine tag on project rows: in All machines only, min(8, longest name) (7.12).
func (m Model) tagW() int {
	if len(m.machines) < 2 || m.rowBackend(m.sm) != nil {
		return 0
	}
	w := 0
	for _, b := range m.machines {
		w = max(w, rlen(machineName(b)))
	}
	return min(8, w)
}

func (m Model) keysOf(id string) []string { return m.acts[id].Keys() }

// firstKey is the first key in effect for an action, as help shows it.
func (m Model) firstKey(id string) string {
	ks := m.keysOf(id)
	if len(ks) == 0 {
		return ""
	}
	return keyLabel(ks[0])
}

// tooSmall: below this the panels cannot keep their frames, so the window shows a notice instead.
func (m Model) tooSmall() bool { return m.w < 30 || m.h < 12 }

func (m Model) smallNotice() string {
	lines := blankBlock(m.w, m.h)
	for i, t := range []string{"Window too small.", "tec-h needs 30x12."} { // the tooSmall bounds
		if i < len(lines) {
			lines[i] = " " + fit(sFg.Render(t), m.w-1)
		}
	}
	return strings.Join(lines, "\n")
}

func (m Model) View() string {
	*m.drawn = [lPalette + 1]int{} // drawList records the lists this frame draws; motionDue reads them
	if m.tooSmall() {
		return m.smallNotice()
	}
	bh := m.bodyH()
	var body []string
	switch {
	case m.overlay == ovHelp:
		body = m.helpBlock(m.w, bh)
	case m.overlay == ovPalette:
		body = m.paletteBlock(m.w, bh)
	case m.overlay == ovAnswer: // placed like the model picker (7.13)
		body = m.answerBlock(m.w, bh)
	case m.overlay == ovUsage:
		body = m.usageBlock(m.w, bh)
	case m.overlay == ovPlace:
		body = m.placeBlock(m.w, bh)
	case m.overlay == ovGuard:
		body = m.guardBlock(m.w, bh)
	case m.overlay == ovWorktree:
		body = m.wtBoxBlock(m.w, bh)
	case m.overlay == ovCtl:
		body = m.ctlBlock(m.w, bh)
	case m.overlay == ovPicker && m.menu == nil && m.vw.cpick == nil: // the picker's three columns need the whole width (7.12)
		body = m.pickerBlock(m.w, bh)
	case !m.collapsed():
		sw := m.sidebarWidth()
		body = hjoin(m.sidebar(sw, bh), m.pane(m.w-sw, bh))
	case m.swapped && m.overlay == ovPicker:
		body = m.menuBlock(m.w, bh)
	case m.swapped:
		body = m.sidebar(m.w, bh)
	default:
		body = m.pane(m.w, bh)
	}
	if m.overlay == ovSpinner {
		body = m.spinOver(body, m.w, bh)
	}
	body = append(body, m.statusBar(), m.hintBar())
	return strings.Join(body, "\n")
}

// ---- sidebar ----

func (m Model) machineLines(w int) []string {
	iw := w - 2
	wide := w >= 60
	var out []string
	row := func(i int, g string, gs lipgloss.Style, nm, right string, rs lipgloss.Style) {
		ns := sFg
		if i == m.sm {
			ns = sFgB
		}
		out = append(out, cols(iw, i == m.mcur, m.focus == pMachine, sp(1), ce(g+" ", gs), cw(nm, ns, min(rlen(nm), iw-8)), sp(2), cs(right, rs).right(), sp(1)))
	}
	off := 0
	if len(m.machines) > 1 {
		off = 1
		g, gs := gFail, sErr
		for _, b := range m.machines {
			if b.Machine().Reachable {
				g, gs = gRun, sOk
			}
		}
		right := ""
		if wide {
			right = fmt.Sprintf("%d machines", len(m.machines))
		}
		row(0, g, gs, "All machines", right, sMuted)
	}
	for i, b := range m.machines {
		mc := b.Machine()
		g, gs := gRun, sOk
		right, rs := "", sMuted
		switch {
		case m.connecting[mc.Label]:
			g, gs, right = gQueue, sMuted, "connecting…"
		case !mc.Reachable:
			g, gs, right, rs = gFail, sErr, "unreachable", sErr
		case mc.Note == "" && wide:
			right = "reachable"
		}
		switch {
		case runnerDown(b): // the Mac is there, its runner is not; the reason is in the Projects panel
			right, rs = "runner down", sErr
		case mc.Note != "":
			right, rs = oneLine(mc.Note), sWarn
			if !mc.Reachable {
				rs = sErr
			}
		}
		row(i+off, g, gs, m.entryName(b), right, rs)
	}
	return out
}

func (m Model) sidebar(w, h int) []string {
	iw := w - 2
	var note []string
	if b := m.rowBackend(m.mcur); m.focus == pMachine && b != nil && !m.full {
		// with an All row the Projects body no longer carries an unreachable machine's note, so it shows here (7.12)
		if mc := b.Machine(); mc.Note != "" && (mc.Reachable || len(m.machines) > 1) {
			note = clip(wrap(oneLine(mc.Note), iw-2), 3)
		}
	}
	body := m.machineLines(w)
	for _, l := range note {
		body = append(body, "  "+cols(iw-2, false, false, cs(l, sMuted)))
	}
	if m.focus == pMachine { // the strip replaces the 3-line note (7.22)
		body = append(body, stripBody(m.fullStrip(iw-2, h-m.machineRows()-9, ""), iw)...) // Projects and Chats keep a frame and a row each
	}
	mh := len(body) + 2
	out := box(w, mh, "[1] Machine", "", m.focus == pMachine, body)

	ph, pb, ptitle, plabel := m.projectsPanel(w, h-mh)
	out = append(out, box(w, ph, ptitle, plabel, m.focus == pProjects, pb)...)

	chh := h - mh - ph
	cb, ctitle, clabel := m.chatsPanel(w, chh)
	return append(out, box(w, chh, ctitle, clabel, m.focus == pChats, cb)...)
}

func (m Model) spinnerLine() string { return m.spin.View() }

// msgLines draws wrapped message lines (style per line) inside a panel body.
func msgLines(iw int, parts ...[2]interface{}) []string {
	var out []string
	for _, p := range parts {
		for _, l := range wrap(p[0].(string), iw-2) {
			out = append(out, " "+cols(iw-2, false, false, cs(l, p[1].(lipgloss.Style)))+" ")
		}
	}
	return out
}

func (m Model) projectsPanel(w, avail int) (h int, body []string, title, label string) {
	iw := w - 2
	ls := m.listed()
	title = "[2] Projects"
	var one data.Backend
	oneErr := ""
	if len(ls) == 1 {
		one, oneErr = ls[0], m.projErrs[ls[0].Machine().Label]
	}
	empty := len(m.proj.Items()) == 0
	var msg [][2]interface{}
	switch {
	case one != nil && runnerDown(one):
		msg = append(msg, [2]interface{}{"tec-h's runner can't start on " + machineName(one) + ".", sErr}, [2]interface{}{oneLine(one.Machine().Note), sMuted}, [2]interface{}{"Run tec-h setup --check to see the fix.", sFg})
	case one != nil && !one.Machine().Reachable:
		mc := one.Machine()
		msg = append(msg, [2]interface{}{machineName(one) + " is unreachable.", sErr}, [2]interface{}{oneLine(mc.Note), sMuted}, [2]interface{}{"Check it is on, then press r.", sFg})
	case oneErr != "" && m.t3NeverOpened(one):
		t3 := "t3"
		if v := m.models[one.Machine().Label].cat.T3Version; v != "" {
			t3 += " " + v
		}
		msg = append(msg, [2]interface{}{"T3 Code has not been opened on " + machineName(one) + " yet.", sErr},
			[2]interface{}{t3 + " is here, but T3 has no data folder yet (~/.t3/userdata).", sMuted}, [2]interface{}{"Start T3 Code once, then run tec-h setup.", sFg})
	case oneErr != "":
		msg = append(msg, [2]interface{}{"Can't read T3's project list.", sErr}, [2]interface{}{oneErr, sMuted}, [2]interface{}{"Press r to try again.", sFg})
	case empty && m.loadingAnyProjects():
		name := "projects"
		if one != nil && one.Machine().Remote {
			name = one.Machine().Label + " projects"
		}
		msg = append(msg, [2]interface{}{m.spinnerLine() + " Loading " + name + "…", sMuted})
	case empty && len(m.projTail(iw)) > 0:
		body = m.projTail(iw)
		return len(body) + 2, body, title, ""
	case empty:
		msg = append(msg, [2]interface{}{"No projects.", sFg}, [2]interface{}{"Create one in the T3 app.", sMuted})
	}
	if msg != nil {
		body = msgLines(iw, msg...)
		return len(body) + 2, body, title, ""
	}
	tail := m.projTail(iw)
	total := len(m.proj.Items())
	filt := m.proj.FilterState() != list.Unfiltered
	vis := len(m.proj.VisibleItems())
	mh := 0
	if filt {
		mh = 1
		title += fmt.Sprintf("  %d of %d", vis, total)
	} else {
		title += fmt.Sprintf("  %d", total)
	}
	capRows := max(3+len(tail), (avail)/2-2)
	rows := min(vis+mh+len(tail), capRows)
	if m.focus == pChats && m.full { // Chats takes rows for its strip, down to a frame and 1 row here (7.22)
		_, total, _ := m.fullText(iw-2, 0)
		need := 4 + total // Chats' frame, list row and rule, then the strip
		if m.chats.FilterState() != list.Unfiltered {
			need++
		}
		rows = max(1, min(rows, avail-2-need))
	}
	lrows := max(1, rows-mh-len(tail))
	if filt {
		body = append(body, " "+sFgB.Render("/ ")+fit(m.proj.FilterInput.View(), iw-4)+" ")
	}
	body = append(body, m.drawList(lProj, m.proj, m.focus == pProjects, iw, lrows)...)
	body = append(body, tail...)
	if vis > lrows {
		label = fmt.Sprintf("%d of %d", lrows, vis)
	}
	if m.focus == pProjects { // the strip takes rows from Chats, which keeps a frame and 1 row (7.22)
		body = append(body, stripBody(m.fullStrip(iw-2, avail-len(body)-6, ""), iw)...)
	}
	return len(body) + 2, body, title, label
}

// runnerDown: this machine's own entry whose runner can't start (1F health); the Note says why.
func runnerDown(b data.Backend) bool {
	mc := b.Machine()
	return data.IsOwn(b) && !mc.Remote && !mc.Reachable
}

// noProjects: the one machine shown can list no project: its runner is down, or T3 was never opened there.
func (m Model) noProjects() bool {
	b := m.rowBackend(m.sm)
	return b != nil && (runnerDown(b) || m.projErrs[b.Machine().Label] != "" && m.t3NeverOpened(b))
}

// t3NeverOpened (tester-ready 2.5 D(b)): this machine's T3 list failed and ~/.t3/userdata is not there: T3 Code was installed, never started.
func (m Model) t3NeverOpened(b data.Backend) bool {
	return m.noT3Data && !b.Machine().Remote && !data.IsOwn(b)
}

// shortcut: a UI-side stat, once per failed Projects load (DECISION on QUESTION :276); use a typed data error if 1F adds one.
func noT3Data(home string) bool {
	if _, err := os.Stat(home); err != nil || home == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(home, ".t3", "userdata"))
	return errors.Is(err, fs.ErrNotExist)
}

func (m Model) loadingAnyProjects() bool {
	for _, b := range m.listed() {
		if m.projLoad[label(b)] {
			return true
		}
	}
	return false
}

// projTail is the line under the Projects list in All machines (D4, 7.12): a machine that failed, or one still loading.
func (m Model) projTail(iw int) []string {
	if len(m.machines) < 2 || m.rowBackend(m.sm) != nil {
		return nil
	}
	var out []string
	for _, b := range m.machines {
		l := label(b)
		var a, z string
		switch {
		case runnerDown(b):
			a, z = "tec-h's runner can't start on "+machineName(b)+".", "Run tec-h setup --check to see the fix."
		case m.projErrs[l] != "" && m.t3NeverOpened(b):
			a, z = "T3 Code has not been opened on "+machineName(b)+" yet.", "Start T3 Code once, then run tec-h setup."
		case m.projErrs[l] != "" && !b.Machine().Remote:
			a, z = "Can't read T3's project list.", "Press r to try again."
		case m.projErrs[l] != "" || !b.Machine().Reachable:
			a, z = machineName(b)+" is unreachable.", "Press r to try again."
		case m.projLoad[l] && m.projs[l] == nil:
			out = append(out, msgLines(iw, [2]interface{}{m.spinnerLine() + " Loading " + machineName(b) + " projects…", sMuted})...)
			continue
		default:
			continue
		}
		if rlen(a)+1+rlen(z) <= iw-2 {
			out = append(out, " "+cols(iw-2, false, false, ce(a, sErr), ce(" "+z, sFg))+" ")
		} else {
			out = append(out, msgLines(iw, [2]interface{}{a, sErr}, [2]interface{}{z, sFg})...)
		}
	}
	return out
}

func (m Model) chatsPanel(w, h int) (body []string, title, label string) {
	iw := w - 2
	title = "[3] Chats"
	_, total := m.chatTokens()
	switch {
	case m.loadedProj != nil && (total == "" || rlen(title+"  "+m.loadedProj.Title+"  "+total) <= w-6):
		title += "  " + m.loadedProj.Title
		if total != "" {
			title += "  " + total
		}
	case total != "": // the project total keeps its place; the project name gives way (7.17)
		title += "  " + total
	}
	all, settled := orderedThreads(m.threads, m.showSettled, listOrd{})
	switch {
	case m.threadsErr != "":
		return msgLines(iw, [2]interface{}{"Can't read this project's chats.", sErr}, [2]interface{}{m.threadsErr, sMuted}, [2]interface{}{"Press r to try again.", sFg}), title, ""
	case m.loadedProj == nil && m.noProjects(): // no project to pick (R3.D r-down, tester-ready r-nodata)
		return nil, title, ""
	case m.loadedProj == nil:
		return msgLines(iw, [2]interface{}{"Pick a project above.", sMuted}), title, ""
	case len(all) == 0 && settled == 0 && m.loadedBE != nil && data.IsOwn(m.loadedBE): // the standalone first launch (1F.5c)
		return msgLines(iw, [2]interface{}{"No chats in " + m.loadedProj.Title + " yet.", sFg}, [2]interface{}{"Press " + m.firstKey("chat.new") + " to start one.", sFg},
			[2]interface{}{"For another folder, quit and start tec-h in it.", sMuted}), title, ""
	case len(all) == 0 && settled == 0:
		return msgLines(iw, [2]interface{}{"No chats in " + m.loadedProj.Title + " yet.", sFg}, [2]interface{}{"Press n to start one.", sMuted}), title, ""
	}
	rows := max(1, h-2)
	text := filterText(m.chats)
	if m.chats.FilterState() != list.Unfiltered {
		body = append(body, " "+sFgB.Render("/ ")+fit(m.chats.FilterInput.View(), iw-4)+" ")
		rows = max(1, rows-1)
	}
	var strip []string
	if m.focus == pChats {
		strip = m.fullStrip(iw-2, rows-2, "")
	}
	if len(strip) > 0 {
		rows -= len(strip) + 1 // the list gives up the rows (7.22)
	}
	shown := len(m.chats.VisibleItems())
	if shown == 0 && (m.ordChats.show() != "all" || text != "") {
		body = append(body, msgLines(iw, emptyLines("chats", m.ordChats, text)...)...)
	} else {
		body = append(body, m.drawList(lChats, m.chats, m.focus == pChats, iw, rows)...)
	}
	body = append(padTo(body, h-2-len(strip)-1), stripBody(strip, iw)...)
	return body, title, ordLabel(m.ordChats, false, text, shown, len(all), rows, settled, m.showSettled, w-6)
}
