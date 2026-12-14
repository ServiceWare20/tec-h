package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	auto = -1 // a cell as wide as its text
	star = -2 // a cell that takes the room the others leave
)

// cell is one column of a row: text, its style and its width.
type cell struct {
	t    string
	st   lipgloss.Style
	w    int
	l, r bool // cut at the start (paths); align right
}

func ce(t string, st lipgloss.Style) cell        { return cell{t: t, st: st, w: auto} }
func cw(t string, st lipgloss.Style, w int) cell { return cell{t: t, st: st, w: w} }
func cs(t string, st lipgloss.Style) cell        { return cell{t: t, st: st, w: star} }
func (c cell) left() cell                        { c.l = true; return c }
func (c cell) right() cell                       { c.r = true; return c }
func sp(n int) cell                              { return cell{t: strings.Repeat(" ", n), st: sFg, w: auto} }

// cols draws cells into exactly w cells. A selected row in the focused panel is one primary-filled run;
// a selected row elsewhere gets a bold › in its first cell (the gutter).
func cols(w int, sel, focus bool, cells ...cell) string {
	for i := range cells {
		cells[i].t = clean1(cells[i].t)
	}
	fixed := 0
	for _, c := range cells {
		switch c.w {
		case star:
		case auto:
			fixed += rlen(c.t)
		default:
			fixed += c.w
		}
	}
	rest := max(0, w-fixed)
	type piece struct {
		t  string
		st lipgloss.Style
	}
	var ps []piece
	cx := 0
	for _, c := range cells {
		gw := c.w
		switch c.w {
		case star:
			gw = rest
		case auto:
			gw = rlen(c.t)
		}
		gw = min(gw, w-cx)
		if gw <= 0 {
			continue
		}
		t := c.t
		if c.l {
			t = cutStart(t, gw)
		} else {
			t = cut(t, gw)
		}
		if c.r {
			t = padL(t, gw)
		} else {
			t = padR(t, gw)
		}
		ps = append(ps, piece{t, c.st})
		cx += gw
	}
	if cx < w {
		ps = append(ps, piece{strings.Repeat(" ", w-cx), sFg})
	}
	if sel && focus {
		var b strings.Builder
		for _, p := range ps {
			b.WriteString(p.t)
		}
		return sSel.Render(b.String())
	}
	var b strings.Builder
	for i, p := range ps {
		t := p.t
		if sel && !focus && i == 0 {
			r := []rune(t)
			b.WriteString(sFgB.Render(gSel))
			t = string(r[1:])
		}
		if t != "" {
			b.WriteString(p.st.Render(t))
		}
	}
	return b.String()
}

// ruleMark in a box body draws a ├──┤ rule in the frame colour.
const ruleMark = "\x00rule"

// box draws a rounded frame of w by h. body holds inner lines of exactly w-2 cells (or ruleMark);
// title sits on the top border, label on the bottom border, right aligned.
func box(w, h int, title, label string, focus bool, body []string) []string {
	fs := sBorder
	ts := sMuted
	if focus {
		fs, ts = sPrimary, sFgB
	}
	top := fs.Render("╭─")
	if title != "" {
		t := " " + cut(title, w-6) + " "
		top += ts.Render(t) + fs.Render(strings.Repeat("─", max(0, w-3-rlen(t))))
	} else {
		top += fs.Render(strings.Repeat("─", w-3))
	}
	top += fs.Render("╮")
	bot := fs.Render("╰" + strings.Repeat("─", w-2) + "╯")
	if label != "" {
		t := " " + cut(label, w-6) + " "
		bot = fs.Render("╰"+strings.Repeat("─", max(0, w-3-rlen(t)))) + sMuted.Render(t) + fs.Render("─╯")
	}
	out := []string{top}
	for r := 0; r < h-2; r++ {
		line := strings.Repeat(" ", w-2)
		if r < len(body) {
			line = body[r]
		}
		if line == ruleMark {
			out = append(out, fs.Render("├"+strings.Repeat("─", w-2)+"┤"))
			continue
		}
		out = append(out, fs.Render("│")+fit(line, w-2)+fs.Render("│"))
	}
	return append(out, bot)
}

// inset puts a line inside a panel with one cell of padding on each side.
func inset(line string, inner int) string { return " " + fit(line, inner-2) + " " }

func blankBlock(w, h int) []string {
	out := make([]string, h)
	for i := range out {
		out[i] = strings.Repeat(" ", w)
	}
	return out
}

// hjoin puts two blocks of the same height side by side.
func hjoin(a, b []string) []string {
	n := max(len(a), len(b))
	out := make([]string, n)
	for i := range out {
		var x, y string
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		out[i] = x + y
	}
	return out
}

// overlay draws block over a w by h blank area at (x, y).
// stamp draws block over body at x, y and keeps body's cells around it; a wide glyph cut by an edge becomes spaces.
func stamp(body, block []string, x, y int) []string {
	out := append([]string(nil), body...)
	for i, l := range block {
		r := y + i
		if r < 0 || r >= len(out) {
			continue
		}
		w := ansi.StringWidth(out[r])
		left := ansi.Truncate(out[r], x, "")
		if strings.Contains(left, "\x1b") { // a style cut open at the edge must not run into the block
			left += ansi.ResetStyle
		}
		right := ansi.TruncateLeft(out[r], x+rlen(l), "")
		out[r] = left + strings.Repeat(" ", max(0, x-ansi.StringWidth(left))) + l +
			strings.Repeat(" ", max(0, w-x-rlen(l)-ansi.StringWidth(right))) + right
	}
	return out
}

func overlay(w, h int, block []string, x, y int) []string {
	out := blankBlock(w, h)
	for i, l := range block {
		if y+i >= 0 && y+i < h {
			out[y+i] = strings.Repeat(" ", x) + l + strings.Repeat(" ", max(0, w-x-rlen(l)))
		}
	}
	return out
}
