package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Colour tokens from DESIGN.md section 2 (dark and light); lipgloss picks by terminal background.
var (
	cFg      = lipgloss.AdaptiveColor{Dark: "#f5f5f5", Light: "#18181b"}
	cMuted   = lipgloss.AdaptiveColor{Dark: "#a1a1a1", Light: "#71717b"}
	cBorder  = lipgloss.AdaptiveColor{Dark: "#75787d", Light: "#71717b"}
	cPrimary = lipgloss.AdaptiveColor{Dark: "#346bf1", Light: "#1b4ed8"}
	cOnPrim  = lipgloss.AdaptiveColor{Dark: "#ffffff", Light: "#ffffff"}
	cInfo    = lipgloss.AdaptiveColor{Dark: "#51a2ff", Light: "#1447e6"}
	cWarning = lipgloss.AdaptiveColor{Dark: "#ffb900", Light: "#bb4d00"}
	cSuccess = lipgloss.AdaptiveColor{Dark: "#00d492", Light: "#007a55"}
	cError   = lipgloss.AdaptiveColor{Dark: "#ff6467", Light: "#c10007"}
)

var (
	sFg      = lipgloss.NewStyle().Foreground(cFg)
	sFgB     = sFg.Bold(true)
	sMuted   = lipgloss.NewStyle().Foreground(cMuted)
	sMutedB  = sMuted.Bold(true)
	sBorder  = lipgloss.NewStyle().Foreground(cBorder)
	sPrimary = lipgloss.NewStyle().Foreground(cPrimary)
	sInfo    = lipgloss.NewStyle().Foreground(cInfo)
	sWarn    = lipgloss.NewStyle().Foreground(cWarning)
	sOk      = lipgloss.NewStyle().Foreground(cSuccess)
	sErr     = lipgloss.NewStyle().Foreground(cError)
	sSel     = lipgloss.NewStyle().Foreground(cOnPrim).Background(cPrimary).Bold(true)
)

// Glyphs tec-h draws (DESIGN.md section 5, the only non-ASCII set).
const (
	gRun, gWait, gQueue, gIdle, gDone = "●", "◆", "◌", "○", "✓"
	gFail, gStop, gSel, gFold, gOpen  = "✕", "∥", "›", "▸", "▾"
)

func rlen(s string) int { return lipgloss.Width(s) }

// clean1 replaces every control character (newline, tab and ESC included) with a space, so no byte of a title or error can move the layout.
func clean1(s string) string {
	for _, r := range s {
		if unicode.IsControl(r) {
			return strings.Map(func(r rune) rune {
				if unicode.IsControl(r) {
					return ' '
				}
				return r
			}, strings.ToValidUTF8(s, " "))
		}
	}
	return s
}

// cut keeps n cells of s and ends with … when it was longer. s must be plain text.
func cut(s string, n int) string {
	if n <= 0 {
		return ""
	}
	s = clean1(s)
	if rlen(s) <= n {
		return s
	}
	return ansi.Truncate(s, n, "…") // one pass: a rune-by-rune re-measure took seconds on a long goal (code check S2 r8 #2)
}

// cutStart keeps the last n cells of s, with a leading … (paths).
func cutStart(s string, n int) string {
	if n <= 0 {
		return ""
	}
	s = clean1(s)
	if rlen(s) <= n {
		return s
	}
	r := ansi.TruncateLeft(s, rlen(s)-n+1, "")
	if rlen(r) >= n { // the cut fell inside a wide rune, which TruncateLeft keeps (code check S2 r9 #1): drop it
		r = ansi.TruncateLeft(r, 2, "")
	}
	return "…" + r
}

func padR(s string, n int) string { return s + strings.Repeat(" ", max(0, n-rlen(s))) }
func padL(s string, n int) string { return strings.Repeat(" ", max(0, n-rlen(s))) + s }

// fit pads or cuts a styled or plain string to exactly n cells.
func fit(s string, n int) string {
	if rlen(s) > n {
		return cut(stripPlain(s), n)
	}
	return padR(s, n)
}

func stripPlain(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == 0x1b:
			in = true
		case in && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'):
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// wrap breaks s at spaces to lines of at most w cells; longer words are hard-broken.
func wrap(s string, w int) []string {
	if w < 1 {
		return []string{""}
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		cur := ""
		for _, word := range strings.Split(para, " ") {
			for rlen(word) > w {
				if cur != "" {
					out = append(out, cur)
					cur = ""
				}
				r := []rune(word)
				n := 0
				for n < len(r) && rlen(string(r[:n+1])) <= w {
					n++
				}
				if n == 0 {
					n = 1
				}
				out = append(out, string(r[:n]))
				word = string(r[n:])
			}
			switch {
			case cur == "":
				cur = word
			case rlen(cur)+1+rlen(word) <= w:
				cur += " " + word
			default:
				out = append(out, cur)
				cur = word
			}
		}
		out = append(out, cur)
	}
	return out
}

// clip limits lines to n, ending the last with … when lines were dropped.
func clip(lines []string, n int) []string {
	if len(lines) <= n {
		return lines
	}
	out := append([]string{}, lines[:n]...)
	out[n-1] = cut(out[n-1]+" …", rlen(out[n-1])+1)
	return out
}

// fish shortens a path to fit n cells: middle folders to their first letter (dot folders to two), then cut at the start.
func fish(p string, n int) string {
	if rlen(p) <= n {
		return p
	}
	a := strings.Split(p, "/")
	for i := 1; i < len(a)-1 && rlen(strings.Join(a, "/")) > n; i++ {
		r := []rune(a[i])
		if len(r) > 0 && r[0] == '.' && len(r) > 2 {
			a[i] = string(r[:2])
		} else if len(r) > 1 && r[0] != '.' {
			a[i] = string(r[:1])
		}
	}
	return cutStart(strings.Join(a, "/"), n)
}

// homePath shows a path with $HOME as ~.
func homePath(p, home string) string {
	if home != "" && (p == home || strings.HasPrefix(p, home+"/")) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

func shortModel(m string) string { return strings.TrimPrefix(m, "claude-") }

func ago(t, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// agoText is ago in prose: "5m ago", or "now" for under a minute.
func agoText(t, now time.Time) string {
	if a := ago(t, now); a != "now" {
		return a + " ago"
	}
	return "now"
}

// workDur formats a work time as 48s, 12m, 1h05, 10h.
func workDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 10*time.Hour:
		return fmt.Sprintf("%dh%02d", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}

// seg is a run of text in one style; fill marks the flexible gap that right-aligns what follows.
type seg struct {
	t    string
	st   lipgloss.Style
	fill bool
}

// bfield is one field of a one-line bar (DESIGN.md 7.1 give-way rule).
type bfield struct {
	pr    int // 1 = highest priority
	segs  []seg
	short []seg
	keep  bool
	flex  bool
	start bool // a flex path cut at the start
	right bool
	tcut  int // >0: a kept text field that may be cut to 6 cells; the larger value is cut first
}

func segLen(ss []seg) int {
	n := 0
	for _, s := range ss {
		n += rlen(s.t)
	}
	return n
}

func segText(ss []seg) string {
	var b strings.Builder
	for _, s := range ss {
		b.WriteString(s.t)
	}
	return b.String()
}

// cutSegs cuts the segments to n cells with … (at the start for paths).
func cutSegs(ss []seg, n int, start bool) []seg {
	if len(ss) == 0 {
		return ss
	}
	if start {
		return []seg{{t: cutStart(segText(ss), n), st: ss[0].st}}
	}
	var out []seg
	left := n - 1
	for _, s := range ss {
		if left <= 0 {
			break
		}
		t := ansi.Truncate(clean1(s.t), left, "")
		out = append(out, seg{t: t, st: s.st})
		left -= rlen(t)
	}
	if len(out) == 0 {
		return []seg{{t: "…", st: ss[0].st}}
	}
	out[len(out)-1].t += "…"
	return out
}

// giveWay returns the segments of a bar that fits width w (the walk of DESIGN.md 7.1).
func giveWay(fields []bfield, w int, sep seg) []seg {
	var f []*bfield
	for i := range fields {
		x := fields[i]
		if len(x.segs) > 0 {
			f = append(f, &x)
		}
	}
	dropped := map[*bfield]bool{}
	width := func() int {
		n, c := 0, 0
		for _, x := range f {
			if dropped[x] {
				continue
			}
			if c > 0 {
				n += rlen(sep.t)
			}
			n += segLen(x.segs)
			c++
		}
		return n
	}
	order := append([]*bfield{}, f...)
	sort.SliceStable(order, func(a, b int) bool { return order[a].pr > order[b].pr })
	for _, x := range order {
		if width() <= w {
			break
		}
		if x.short != nil {
			x.segs = x.short
			if width() <= w {
				break
			}
		}
		if x.keep {
			continue
		}
		if room := w - (width() - segLen(x.segs)); x.flex && room >= 8 {
			x.segs = cutSegs(x.segs, room, x.start)
			break
		}
		dropped[x] = true
	}
	// kept text fields still too wide: cut from the right down to 6 cells, highest tcut first
	cuts := append([]*bfield{}, f...)
	sort.SliceStable(cuts, func(a, b int) bool { return cuts[a].tcut > cuts[b].tcut })
	for _, x := range cuts {
		if width() <= w {
			break
		}
		if x.tcut > 0 && !dropped[x] {
			room := max(6, w-(width()-segLen(x.segs)))
			x.segs = cutSegs(x.segs, min(room, segLen(x.segs)), false)
		}
	}
	var out []seg
	c := 0
	for _, x := range f {
		if dropped[x] {
			continue
		}
		if c > 0 {
			out = append(out, sep)
		}
		c++
		if x.right {
			out = append(out, seg{fill: true})
		}
		out = append(out, x.segs...)
	}
	return out
}

// renderBar draws segments in exactly w cells; a fill segment pushes later text to the right edge.
func renderBar(ss []seg, w int) string {
	used := 0
	for _, s := range ss {
		used += rlen(s.t)
	}
	var b strings.Builder
	filled := false
	for _, s := range ss {
		if s.fill && !filled {
			b.WriteString(strings.Repeat(" ", max(1, w-used)))
			filled = true
			continue
		}
		if s.t != "" {
			b.WriteString(s.st.Render(clean1(s.t)))
		}
	}
	out := b.String()
	if !filled {
		out += strings.Repeat(" ", max(0, w-used))
	}
	return out
}
