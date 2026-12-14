package ui

import (
	"crypto/rand"
	"encoding/hex"
	"html"
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// mdParser is glamour's own parser setup (glamour.go :72-:80), used to find tables and code blocks, never to render.
func mdParser() parser.Parser {
	return goldmark.New(goldmark.WithExtensions(extension.GFM, extension.DefinitionList), goldmark.WithParserOptions(parser.WithAutoHeadingID())).Parser()
}

func textReader(b []byte) text.Reader { return text.NewReader(b) }

// mdTable is one table of the source as plan 2.2.e.4 reads it.
type mdTable struct {
	head    []string   // header cell sources
	rows    [][]string // body cell sources
	longest []int      // per column, the longest cell text
	cells   [][]string // body rows of cells as glamour draws them whole (QA S2 r3 #3)
	from    int        // byte range of its whole source lines
	to      int
	prefix  string // container prefix of the header line: "- ", "1. ", "> ", ": ", "  "
	h       []string
	records bool
	nonce   string
}

var markerRe = regexp.MustCompile(`([-*+]|[0-9]+[.)]|:)( |$)`)

// cont is a prefix with list and definition markers turned to spaces, right-trimmed, so ">" stays.
func cont(prefix string) string {
	return strings.TrimRight(markerRe.ReplaceAllStringFunc(prefix, func(s string) string { return strings.Repeat(" ", len(s)) }), " ")
}

// recordTables renders src with every table glamour would cut drawn as records instead (plan 2.2.e.4, tie-breaker 1):
// the decision is read from glamour's own render, and records are placed in the Markdown source with a nonce.
func recordTables(src string, w int, render func(string, int) string) string {
	b := []byte(src)
	var tables []*mdTable
	ast.Walk(mdParser().Parse(textReader(b)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if t, ok := n.(*extast.Table); ok && entering {
			tables = append(tables, readTable(t, b))
		}
		return ast.WalkContinue, nil
	})
	if len(tables) == 0 {
		return render(src, w)
	}
	for _, t := range tables {
		t.nonce = nonce()
		t.h, t.cells = headerTexts(t, render)
	}
	out := render(src, w)
	bare, rest := "", swap(src, tables, func(*mdTable) bool { return true })
	for _, t := range tables {
		// glamour draws │ only in tables, so without one elsewhere (and with 2+ columns) bare holds no header line: skip its render
		if len(t.h) < 2 || strings.Contains(html.UnescapeString(rest), "│") {
			bare = render(rest, w)
			break
		}
	}
	groups := map[string][]*mdTable{}
	for _, t := range tables {
		k := strings.Join(t.h, "\x00")
		groups[k] = append(groups[k], t)
	}
	some := false
	for _, g := range groups {
		t := g[0]
		wo, no := wholeLines(out, t)
		wb, nb := wholeLines(bare, t)
		// tie-breaker S2b: a table stays a table only when every one of its drawn copies is shown to spell its cells whole
		ok, n := whole(out, g)
		okb, nbare := whole(bare, g) // copies that are not the table (a code block): neither counted nor counted as spelling
		if cut := t.h == nil || wo-wb < len(g) || no-nb > 0 || n-nbare < len(g) || ok-okb < n-nbare; cut {
			for _, x := range g {
				x.records, some = true, true
			}
		}
	}
	if !some {
		return out
	}
	placed := render(swap(src, tables, func(t *mdTable) bool { return t.records }), w)
	lines := strings.Split(placed, "\n")
	for _, t := range tables {
		if !t.records {
			continue
		}
		at := -1
		for i, l := range lines {
			if c := strings.Count(l, t.nonce); c > 1 || c == 1 && at >= 0 {
				return out
			} else if c == 1 {
				at = i
			}
		}
		if at < 0 {
			return out
		}
		if !markerRe.MatchString(t.prefix) { // remove the placeholder's drawn fences
			fence := func(i int) bool {
				return i >= 0 && i < len(lines) && strings.TrimRight(strings.TrimLeft(ansi.Strip(lines[i]), " >"), " ") == "```"
			}
			if !fence(at-1) || !fence(at+1) {
				return out
			}
			lines = append(lines[:at-1], append([]string{lines[at]}, lines[at+2:]...)...)
			at--
		}
		before, after, _ := strings.Cut(lines[at], t.nonce)
		pb := ansi.Strip(before)
		lead := leadOf(pb)
		quote := paint(">", cMuted, mdDark, mdProfile)
		c := strings.ReplaceAll(markerRe.ReplaceAllStringFunc(lead, func(s string) string { return strings.Repeat(" ", len(s)) }), ">", quote) // the lead's continuation, not trimmed: blank lines are trimmed below
		recs := t.recordLines(w-ansi.StringWidth(lead), render)
		if len(recs) == 0 { // a table of empty cells only
			recs = []string{""}
		}
		var repl []string
		if pb == lead {
			repl = append(repl, before+recs[0])
			recs = recs[1:]
		} else {
			repl = append(repl, before+after)
		}
		for _, r := range recs {
			repl = append(repl, strings.TrimRight(c+r, " "))
		}
		lines = append(lines[:at], append(repl, lines[at+1:]...)...)
	}
	return strings.Join(lines, "\n")
}

// mdDark and mdProfile are the ground and profile of the render in progress (set under md's lock).
var (
	mdDark    bool
	mdProfile = termenv.Ascii
)

func nonce() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// readTable reads a table's cell sources, its source line range and its container prefix.
func readTable(t *extast.Table, b []byte) *mdTable {
	cellSrc := func(c ast.Node) string {
		if l := c.Lines(); l.Len() > 0 {
			seg := l.At(0)
			return string(seg.Value(b))
		}
		return ""
	}
	mt := &mdTable{}
	lastStop, headStart := -1, -1
	for r := t.FirstChild(); r != nil; r = r.NextSibling() {
		var row []string
		col := 0
		for c := r.FirstChild(); c != nil; c = c.NextSibling() {
			row = append(row, cellSrc(c))
			if l := c.Lines(); l.Len() > 0 {
				if headStart < 0 {
					headStart = l.At(0).Start
				}
				lastStop = l.At(0).Stop
			}
			if col >= len(mt.longest) {
				mt.longest = append(mt.longest, 0)
			}
			mt.longest[col] = max(mt.longest[col], ansi.StringWidth(string(c.Text(b)))) //nolint:staticcheck // glamour reads the same
			col++
		}
		if _, ok := r.(*extast.TableHeader); ok {
			mt.head = row
		} else {
			mt.rows = append(mt.rows, row)
		}
	}
	mt.from = strings.LastIndexByte(string(b[:headStart]), '\n') + 1
	pre := string(b[mt.from:headStart])
	if p := strings.TrimRight(pre, " "); strings.HasSuffix(p, "|") {
		pre = strings.TrimSuffix(p, "|")
	}
	mt.prefix = pre
	end := lastStop
	if len(mt.rows) == 0 { // the delimiter line ends the table
		end = headStart
		if i := strings.IndexByte(string(b[end:]), '\n'); i >= 0 {
			end += i + 1
		}
	}
	if i := strings.IndexByte(string(b[end:]), '\n'); i >= 0 {
		mt.to = end + i
	} else {
		mt.to = len(b)
	}
	return mt
}

// sepLine is a drawn table's separator line: the container's lead, then the table from its left edge.
var sepLine = regexp.MustCompile(`^([ >]*)─+ *$`)

// whole counts the drawn copies of g's header in r (its header line exactly, past the container's lead, then the
// separator line), and ok, those whose body lines spell one of g's tables' cells whole (QA S2 r3 #3, tie-breaker
// S2b). It is read from glamour's own render: past the lead, each column's drawn lines must spell its cells as the wide
// render draws them (t.cells), broken only where lipgloss breaks (a space it drops, or after a "-"). Anything else is
// not whole: a word split, a cell or row lipgloss cut, lines that spell no cell.
func whole(r string, g []*mdTable) (ok, n int) {
	lines := strings.Split(ansi.Strip(r), "\n")
	cut := func(s string, lead int) string { return ansi.Cut(s, lead, ansi.StringWidth(s)) }
	for i := 0; i+1 < len(lines); i++ {
		m := sepLine.FindStringSubmatch(lines[i+1])
		if m == nil {
			continue
		}
		lead := ansi.StringWidth(m[1])
		if h, is := g[0].headerAt(lines[i]); !is || strings.Join(strings.Fields(cut(h[0], lead)), " ") != g[0].h[0] {
			continue
		}
		n++
		var rows [][]string
		for _, row := range lines[i+2:] { // to the table's end (one column runs on: spells stops at its blank line)
			parts := strings.Split(row, "│")
			if len(parts) != len(g[0].h) {
				break
			}
			parts[0] = cut(parts[0], lead)
			rows = append(rows, parts)
		}
		for _, t := range g {
			if len(t.rows) == 0 || len(t.cells) >= len(t.rows) && spells(rows, t.cells) {
				ok++
				break
			}
		}
	}
	return ok, n
}

// spells reports that each column's drawn lines (rows, lead removed) spell its whole cells in order, each line a
// piece of one cell that starts where lipgloss may break: the cell's start, after a space, or after a "-".
func spells(rows, cells [][]string) bool {
	for c := range cells[0] {
		r, pos := 0, 0
		for _, row := range rows {
			for r < len(cells) && pos >= len(cells[r][c]) {
				r, pos = r+1, 0
			}
			line := strings.TrimSpace(row[c])
			if r == len(cells) { // every cell spelled: the rest must be blank
				if line != "" {
					return false
				}
				if len(cells[0]) == 1 { // one column: glamour's blank line after the table ends it
					break
				}
				continue
			}
			if line == "" {
				continue
			}
			cell := cells[r][c]
			rest := strings.TrimLeft(cell[pos:], " ")
			sp := len(cell) - pos - len(rest)
			if !strings.HasPrefix(rest, line) || pos > 0 && sp == 0 && cell[pos-1] != '-' {
				return false
			}
			pos += sp + len(line)
		}
		for r < len(cells) && pos >= len(cells[r][c]) {
			r, pos = r+1, 0
		}
		if r < len(cells) {
			return false
		}
	}
	return true
}

// rebuilt is the table alone as Markdown, from its cell sources.
func (t *mdTable) rebuilt() string {
	row := func(cs []string) string {
		cs = append(cs, make([]string, max(0, len(t.head)-len(cs)))...)
		return "| " + strings.Join(cs[:len(t.head)], " | ") + " |"
	}
	lines := []string{row(t.head), "|" + strings.Repeat(" --- |", len(t.head))}
	for _, r := range t.rows {
		lines = append(lines, row(r))
	}
	return strings.Join(lines, "\n")
}

// headerTexts are the header cells as glamour draws them, and its body cells (rows of cells), from a render of the
// table alone wide enough to cut nothing; nil when they cannot be read.
func headerTexts(t *mdTable, render func(string, int) string) ([]string, [][]string) {
	src := t.rebuilt()
	k := mdKey{src, 0, mdDark, mdProfile} // the texts do not depend on the width: a resize renders them once
	if h, ok := md.heads[k]; ok {
		return h[0], h[1:]
	}
	h := headerLine(render(src, len(src)+8*len(t.head)), len(t.head))
	if len(md.heads) > 4000 { // shortcut: dropped whole when it grows, as md.lines
		md.heads = map[mdKey][][]string{}
	}
	md.heads[k] = h
	return h[0], h[1:]
}

// headerLine splits a table render's first non-blank line into n collapsed header texts, then each body line (after
// the separator line) into its n trimmed cells: the header first, then the rows; {nil} when the header cannot be read.
func headerLine(r string, n int) [][]string {
	lines := strings.Split(ansi.Strip(r), "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		parts := strings.Split(l, "│")
		if len(parts) != n {
			return [][]string{nil}
		}
		for i := range parts {
			parts[i] = strings.Join(strings.Fields(parts[i]), " ")
		}
		out := [][]string{parts}
		for _, l := range lines[min(i+2, len(lines)):] {
			cells := strings.Split(l, "│")
			if len(cells) != n {
				break
			}
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			out = append(out, cells)
		}
		return out
	}
	return [][]string{nil}
}

// headerAt splits a plain drawn line at its separators when it draws t's header whole.
func (t *mdTable) headerAt(l string) ([]string, bool) {
	parts := strings.Split(l, "│")
	if t.h == nil || len(parts) != len(t.h) || !strings.HasSuffix(strings.Join(strings.Fields(parts[0]), " "), t.h[0]) {
		return nil, false
	}
	for i := 1; i < len(parts); i++ {
		if strings.Join(strings.Fields(parts[i]), " ") != t.h[i] {
			return nil, false
		}
	}
	return parts, true
}

// wholeLines counts the lines of a render that draw t's header whole, and those of them with a narrow column.
func wholeLines(r string, t *mdTable) (whole, narrow int) {
	for _, l := range strings.Split(ansi.Strip(r), "\n") {
		parts, ok := t.headerAt(l)
		if !ok {
			continue
		}
		whole++
		switch i := strings.LastIndex(parts[0], t.h[0]); {
		case t.h[0] == "": // an empty header: the part less the container's drawn prefix
			parts[0] = ansi.Cut(parts[0], ansi.StringWidth(t.prefix), ansi.StringWidth(parts[0]))
		case i > 0:
			parts[0] = parts[0][i-1:]
		}
		for i, p := range parts {
			if cw := ansi.StringWidth(p); i < len(t.longest) && cw < 6 && cw < t.longest[i]+2 {
				narrow++
				break
			}
		}
	}
	return whole, narrow
}

// swap replaces the chosen tables' source lines with their placeholder: prefix + nonce, then a blank line in the container.
func swap(src string, tables []*mdTable, pick func(*mdTable) bool) string {
	var b strings.Builder
	last := 0
	for _, t := range tables {
		if !pick(t) {
			continue
		}
		b.WriteString(src[last:t.from])
		c := cont(t.prefix)
		if markerRe.MatchString(t.prefix) { // the table is the first block of an item or description
			b.WriteString(t.prefix + t.nonce + "\n" + c)
		} else { // a code block of its own: glamour joins a later paragraph onto an item's text, never a code block
			b.WriteString(c + "\n" + t.prefix + "```\n" + t.prefix + t.nonce + "\n" + t.prefix + "```\n" + c)
		}
		last = t.to
	}
	b.WriteString(src[last:])
	return b.String()
}

var leadRe = regexp.MustCompile(`^[ >]*(?:(?:-|[0-9]+\.) )?[ >]*`)

// leadOf is the longest start of a drawn line made of spaces, ">" and at most one list marker.
func leadOf(s string) string { return leadRe.FindString(s) }

// recordLines draws a table as records at width w (DESIGN 7.23): one record per body row, a blank line between records.
func (t *mdTable) recordLines(w int, render func(string, int) string) []string {
	rows := t.rows
	if len(rows) == 0 {
		rows = [][]string{nil}
	}
	h := t.h
	if h == nil { // glamour's header could not be read: the cell sources label the values
		h = t.head
	}
	var out []string
	for ri, r := range rows {
		if ri > 0 {
			out = append(out, "")
		}
		val := func(i int) string {
			if i < len(r) {
				return strings.ReplaceAll(r[i], `\|`, "|")
			}
			return ""
		}
		for i := range h {
			if h[i] == "" && val(i) != "" {
				out = append(out, cellLines("**"+val(i)+"**", nil, w, render)...)
			}
		}
		for i := range h {
			if h[i] != "" {
				out = append(out, cellLines(val(i), strings.Fields(h[i]+":"), w, render)...)
			}
		}
	}
	return out
}

// cellLines renders "<x-runs> <value>" as one paragraph at w-2 and writes the label words over the x-runs in muted;
// wrapped lines hang 2 cells in and glamour's blank lines are dropped.
func cellLines(value string, label []string, w int, render func(string, int) string) []string {
	runs := make([]string, len(label))
	for i, l := range label {
		runs[i] = strings.Repeat("x", ansi.StringWidth(l))
	}
	doc := strings.TrimSpace(strings.Join(runs, " ") + " " + value)
	var out []string
	k := 0
	for _, l := range strings.Split(render(doc, max(1, w-2)), "\n") {
		if strings.TrimSpace(ansi.Strip(l)) == "" {
			continue
		}
		l = strings.TrimRight(l, " ")
		for k < len(label) {
			p := ansi.Strip(l)
			at := labelAt(p, runs[k])
			if at < 0 {
				break
			}
			n := ansi.StringWidth(runs[k])
			l = ansi.Cut(l, 0, at) + paint(label[k], cMuted, mdDark, mdProfile) + ansi.Cut(l, at+n, ansi.StringWidth(p))
			k++
		}
		if len(out) > 0 {
			l = "  " + l
		}
		out = append(out, l)
	}
	return out
}

// labelAt is the cell where the first x-run of exactly len(run) cells stands as a word, or -1.
func labelAt(p, run string) int {
	for i := 0; i+len(run) <= len(p); i++ {
		if p[i:i+len(run)] == run && (i == 0 || p[i-1] == ' ') && (i+len(run) == len(p) || p[i+len(run)] != 'x') {
			return ansi.StringWidth(p[:i])
		}
	}
	return -1
}
