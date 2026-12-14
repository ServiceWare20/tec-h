package ui

// One overlay box for every R2 screen (R2.D build spec "Overlay box"): Fallback settings, consent, rules confirm
// and the mode picker. It is the answer-panel box: title, wrapped lines, list rows, j/k scroll with an n/m label.

import (
	"strconv"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// ctlBox is the open R2 box. cur is the cursor row's id (-1: no row has it); top the first body line shown.
type ctlBox struct {
	kind string // "fallback", "consent", "rules", "modes", "binary"
	cur  int
	top  int
	err  string // the last save or confirm error, shown under the rows (7.13 pattern)
	note string // a one-time line under the rows ("Aggressive needs a symbol reader…")

	fb    fbEdit
	rules rulesConfirm
	modes modesEdit
}

// bline is one body line: styled segments, or a list row (row ≥ 0) whose right cell is right-aligned.
type bline struct {
	segs  []seg
	row   int // -1: not a row
	right seg
}

func txt(t string, st lipgloss.Style) bline { return bline{segs: []seg{{t: t, st: st}}, row: -1} }
func blank() bline                          { return bline{row: -1} }
func row(id int, segs ...seg) bline         { return bline{segs: segs, row: id} }

// boxSpec is what a box kind draws.
type boxSpec struct {
	title string
	w     int
	lines []bline
	keys  []hint
}

// spec builds the open box's content for an inner width cw.
func (m Model) spec(cw int) boxSpec {
	switch m.ctl.box.kind {
	case "fallback":
		return m.fbSpec(cw)
	case "consent":
		return m.consentSpec()
	case "rules":
		return m.rulesSpec()
	case "modes":
		return m.modesSpec(cw)
	case "binary":
		return m.binSpec()
	}
	return boxSpec{}
}

// boxBody is the box's lines wrapped to cw, plus the error lines; rows never wrap.
func (m Model) boxBody(sp boxSpec, cw int) []bline {
	var out []bline
	for _, l := range sp.lines {
		if l.row >= 0 || len(l.segs) != 1 {
			out = append(out, l)
			continue
		}
		for _, w := range wrap(l.segs[0].t, cw) {
			out = append(out, txt(w, l.segs[0].st))
		}
	}
	b := m.ctl.box
	for _, e := range []struct {
		t  string
		st lipgloss.Style
	}{{b.note, sMuted}, {b.err, sErr}} {
		if e.t != "" { // right under the rows, no blank line (f-consent-err, g-confirm-err)
			for _, w := range wrap(e.t, cw) {
				out = append(out, txt(w, e.st))
			}
		}
	}
	if b.err != "" {
		out = append(out, txt(map[string]string{"consent": "Fallback stays off. enter tries again.", "rules": "Guard rules stay paused here. enter tries again.",
			"fallback": "The steps above are the saved ones. enter tries again.", "modes": "Nothing changed. enter tries again."}[b.kind], sFg))
	}
	return out
}

// boxGeom is the box's width, body and shown window for a w by h area.
func (m Model) boxGeom(w, h int) (sp boxSpec, bw int, body []bline, top, room int) {
	bw = min(m.boxWidth(), w-4)
	sp = m.spec(bw - 4)
	body = m.boxBody(sp, bw-4)
	room = max(1, h-2)
	top = min(m.ctl.box.top, max(0, len(body)-room))
	return
}

func (m Model) boxWidth() int {
	return map[string]int{"fallback": 76, "consent": 84, "rules": 88, "modes": 96, "binary": 76}[m.ctl.box.kind]
}

// ctlBlock draws the open box centred; when the body is taller than the screen it fills the height and scrolls.
func (m Model) ctlBlock(w, h int) []string {
	if m.ctl.box == nil {
		return blankBlock(w, h)
	}
	spec, bw, body, top, room := m.boxGeom(w, h)
	cw := bw - 4
	var lines []string
	for _, l := range body[top:min(len(body), top+room)] {
		if l.row < 0 {
			lines = append(lines, inset(cols(cw, false, false, segCells(l.segs)...), bw-2))
			continue
		}
		cells := append([]cell{sp(1)}, segCells(l.segs)...)
		cells = append(cells, cs("", sFg))
		if l.right.t != "" {
			cells = append(cells, ce(l.right.t, l.right.st))
		}
		lines = append(lines, cols(bw-2, l.row == m.ctl.box.cur, true, append(cells, sp(1))...))
	}
	label := ""
	if len(body) > room {
		label = strconv.Itoa(min(len(body), top+room)) + "/" + strconv.Itoa(len(body))
	}
	bh := min(h, len(lines)+2)
	return overlay(w, h, box(bw, bh, spec.title, label, true, lines), (w-bw)/2, (h-bh)/2)
}

func segCells(ss []seg) []cell {
	var out []cell
	for _, s := range ss {
		out = append(out, ce(s.t, s.st))
	}
	return out
}

// rowsShown are the row ids in the shown window, in order.
func (m Model) rowsShown() (all, shown []int) {
	_, _, body, top, room := m.boxGeom(m.w, m.bodyH())
	for i, l := range body {
		if l.row >= 0 {
			all = append(all, l.row)
			if i >= top && i < top+room {
				shown = append(shown, l.row)
			}
		}
	}
	return
}

// boxKeys is the key row of the open box.
func (m Model) boxKeys() []hint {
	return m.spec(m.boxWidth() - 4).keys
}

// openBox opens a box of kind with its first row under the cursor.
func (m *Model) openBox(b *ctlBox) {
	m.ctl.box, m.overlay, m.menu = b, ovCtl, nil
}

func (m *Model) closeBox() { m.ctl.box, m.overlay = nil, ovNone }

// ctlKey handles keys no action took inside the box: j/k move or scroll, J/K reorder, x remove.
func (m *Model) ctlKey(k tea.KeyMsg) tea.Cmd {
	b := m.ctl.box
	if b == nil {
		return nil
	}
	switch k.String() {
	case "j", "down":
		m.boxMove(1)
	case "k", "up":
		m.boxMove(-1)
	case "J", "K":
		if b.kind == "fallback" {
			return m.fbReorder(map[string]int{"J": 1, "K": -1}[k.String()])
		}
	case "x":
		switch b.kind {
		case "fallback":
			return m.fbRemove()
		case "modes":
			return m.modesRemove()
		}
	}
	return nil
}

// boxMove moves the cursor among the rows, scrolling to keep it shown; with no row shown it scrolls.
func (m *Model) boxMove(d int) {
	b := m.ctl.box
	_, _, body, top, room := m.boxGeom(m.w, m.bodyH())
	all, shown := m.rowsShown()
	if len(shown) == 0 || b.cur < 0 && b.kind == "consent" {
		b.top = max(0, min(len(body)-room, top+d))
		m.consentCursor()
		return
	}
	at := -1
	for i, r := range all {
		if r == b.cur {
			at = i
		}
	}
	next := max(0, min(len(all)-1, at+d))
	if at < 0 {
		next = 0
		if b.kind == "binary" { // the first move lands on the safe answer, "No: keep the alarm" (code-check-R2-U-r3 #1)
			next = len(all) - 1
		}
	}
	b.cur = all[next]
	for i, l := range body { // keep it in view
		if l.row == b.cur {
			if i < top {
				b.top = i
			} else if i >= top+room {
				b.top = i - room + 1
			}
		}
	}
	if b.kind == "consent" {
		m.consentCursor()
	}
}

// boxEnter is enter in the box.
func (m *Model) boxEnter() tea.Cmd {
	switch m.ctl.box.kind {
	case "fallback":
		return m.fbEnter()
	case "consent":
		return m.consentEnter()
	case "rules":
		return m.rulesEnter()
	case "modes":
		return m.modesEnter()
	case "binary":
		return m.binEnter()
	}
	return nil
}

// boxTab is tab in the box: the mode picker's "Applies to" cycles.
func (m *Model) boxTab() {
	if b := m.ctl.box; b != nil && b.kind == "modes" {
		b.modes.scope = (b.modes.scope + 1) % 3
	}
}

// ctlSaveMsg reports a save or confirm of the open box.
type ctlSaveMsg struct {
	kind string
	err  error
	ok   string // status message on success
	hist string // its Kit › History text, "" = ok
}

func (m *Model) onCtlSave(r ctlSaveMsg) tea.Cmd {
	b := m.ctl.box
	if r.err != nil {
		if b != nil && b.kind == r.kind {
			b.err = r.err.Error()
			_, _, body, _, room := m.boxGeom(m.w, m.bodyH()) // the error lines are last: scroll them in (f-consent-err at 120)
			b.top = max(0, len(body)-room)
		}
		return nil
	}
	if b != nil && b.kind == r.kind {
		b.err = ""
		if r.kind != "fallback" && r.kind != "modes" {
			m.closeBox()
		}
	}
	if r.kind == "rules" {
		m.ctl.hist = append(m.ctl.hist, histRow{at: m.o.Now(), kind: "rules", what: firstNonEmpty(r.hist, r.ok), st: sFg})
	}
	m.ctl.busy = false // read the files again at once
	if r.kind == "fallback" || r.kind == "consent" {
		return tea.Batch(m.flash(r.ok, false), m.startCtlPoll(), fbCheck())
	}
	return tea.Batch(m.flash(r.ok, false), m.startCtlPoll())
}
