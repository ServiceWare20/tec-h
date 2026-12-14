package ui

import (
	"bytes"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	gansi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// mdKey is one cached render: the message text at a width, ground and colour profile.
type mdKey struct {
	text string
	w    int
	dark bool
	p    termenv.Profile
}

var md = struct {
	sync.Mutex
	lines map[mdKey][]string
	r     map[mdKey]goldmark.Markdown // glamour's, by width, ground and profile (text "")
	heads map[mdKey][][]string        // a table's header texts, then its body rows, by its rebuilt source (width 0)
}{lines: map[mdKey][]string{}, r: map[mdKey]goldmark.Markdown{}, heads: map[mdKey][][]string{}}

// renderMarkdown draws a message as DESIGN 7.23 Markdown: styled lines, each at most width cells, cached per text and width.
func renderMarkdown(text string, width int, dark bool) []string {
	width = max(1, width)
	k := mdKey{text, width, dark, lipgloss.ColorProfile()}
	md.Lock()
	defer md.Unlock()
	if l, ok := md.lines[k]; ok {
		return l
	}
	src := caretText(text)
	mdDark, mdProfile = dark, k.p
	var out []string
	if strings.TrimSpace(src) == "" {
		out = []string{paint("(empty message)", cMuted, dark, k.p)}
	} else {
		// glamour puts a word longer than the width on a line of its own and starts the next word on a new line; tec-h
		// breaks that word itself, so the line above (head) and the word's last piece (tail) join it when the block goes on
		code, tail, head := false, "", -1
		goesOn := func(q, p string) bool { // p's line continues the block of q's line
			body := strings.TrimLeft(p, " >")
			return strings.TrimSpace(q) != "" && body != "" && !itemRe.MatchString(body) && body[0] != '#' && !strings.HasPrefix(body, "```") &&
				p[:len(p)-len(body)] == q[:len(q)-len(strings.TrimLeft(q, " >"))]
		}
		rest := func(l, p string) string { // l without its lead
			return ansi.Cut(l, ansi.StringWidth(p)-ansi.StringWidth(strings.TrimLeft(p, " >")), ansi.StringWidth(p))
		}
		for _, l := range strings.Split(recordTables(src, width, func(s string, w int) string { return glamourRender(s, w, dark, k.p) }), "\n") {
			hard := strings.HasSuffix(strings.TrimRight(ansi.Strip(l), " "), lineMark)
			l = strings.ReplaceAll(l, lineMark, "")
			l = safeOut(l)
			l = ansi.Truncate(l, ansi.StringWidth(strings.TrimRight(ansi.Strip(l), " ")), "") // glamour's padding; escapes after it are kept
			p := ansi.Strip(l)
			fence := strings.HasPrefix(strings.TrimLeft(p, " >"), "```")
			if tail != "" {
				if !code && goesOn(ansi.Strip(tail), p) {
					l = tail + " " + rest(l, p)
				} else {
					out = append(out, tail)
				}
				tail = ""
			} else if !code && head >= 0 && head == len(out)-1 && ansi.StringWidth(p) > width && goesOn(ansi.Strip(out[head]), p) {
				// only when the long word's first piece, to a "/", then fits on the line above; else it starts its own line
				if m := out[head] + " " + rest(l, p); strings.HasSuffix(ansi.Strip(fitWide(m, width, false)[0]), "/") {
					l, out = m, out[:head]
				}
			}
			pieces := fitWide(l, width, code && !fence)
			if len(pieces) > 1 && !code && !hard {
				tail, pieces = pieces[len(pieces)-1], pieces[:len(pieces)-1]
			}
			out = append(out, pieces...)
			head = -1
			if !code && !fence && !hard && tail == "" {
				head = len(out) - 1
			}
			if fence {
				code = !code
			}
		}
		if tail != "" {
			out = append(out, tail)
		}
	}
	for len(out) > 0 && strings.TrimSpace(ansi.Strip(out[0])) == "" {
		out = out[1:]
	}
	for len(out) > 0 && strings.TrimSpace(ansi.Strip(out[len(out)-1])) == "" {
		out = out[:len(out)-1]
	}
	if k.p == termenv.Ascii { // glamour still writes bold and underline under Ascii; tec-h's own Ascii frames carry no escape
		for i := range out {
			out[i] = ansi.Strip(out[i])
		}
	}
	if len(md.lines) > 4000 { // shortcut: the cache is dropped whole when it grows; an LRU if long sessions show it
		md.lines = map[mdKey][]string{}
	}
	md.lines[k] = out
	return out
}

// hardMark is written where the message has a hard line break (holdBreaks), so a long word's tail is not joined past
// it, whatever style the word is in; zero cells and no break for both of glamour's wrappers (go-runewidth counts
// U+2060 as one, x/ansi's Wordwrap breaks after a C0). glamourRender turns it into lineMark before the targets go
// back, so a target's own U+200B is kept; renderMarkdown removes lineMark before safeOut.
// shortcut: a message's own U+200B in text (invisible) is dropped and can keep a tail apart; a private rune if that matters.
var hardMark = string(rune(0x200b))

// lineMark is hardMark after glamour: caretText leaves no C0 but "\n" in the source, so only tec-h writes it.
const lineMark = "\x01"

// itemRe is the start of a list item as glamour draws it.
var itemRe = regexp.MustCompile(`^(-|[0-9]+\.) `)

// glamourRender is one glamour render of src at width w with the token style; code fences get their language back.
// It is glamour.TermRenderer.Render (glamour.go :70-:100) with a step between parse and render: holdBreaks.
func glamourRender(src string, w int, dark bool, p termenv.Profile) string {
	rk := mdKey{"", w, dark, p}
	r := md.r[rk]
	if r == nil {
		r = goldmark.New(goldmark.WithExtensions(extension.GFM, extension.DefinitionList), goldmark.WithParserOptions(parser.WithAutoHeadingID()))
		r.SetRenderer(renderer.NewRenderer(renderer.WithNodeRenderers(util.Prioritized(gansi.NewRenderer(gansi.Options{WordWrap: w, ColorProfile: p, Styles: mdStyle(w, dark, p)}), 1000))))
		md.r[rk] = r
	}
	b := []byte(src)
	doc := r.Parser().Parse(text.NewReader(b))
	var buf bytes.Buffer
	held, back := holdBreaks(doc, b)
	if err := r.Renderer().Render(&buf, held, doc); err != nil {
		return src
	}
	out := unhold.Replace(buf.String())
	if strings.Contains(out, sepRow) {
		out = sepRun.ReplaceAllStringFunc(out, func(s string) string { return paint(seps.Replace(s), cBorder, dark, p) })
	}
	if strings.Contains(out, fenceMark) {
		for _, lang := range codeLangs(src) {
			out = strings.Replace(out, fenceMark, lang, 1)
		}
		out = strings.ReplaceAll(out, fenceMark, "")
	}
	out = strings.ReplaceAll(out, hardMark, lineMark)
	if back != nil { // targets last, after every hold and mark pass
		for i := 0; i < len(back); i += 2 { // glamour's wrapper drops the space before a footnote target when its label ends at the width
			if !strings.HasSuffix(back[i+1], lineMark) {
				continue
			}
			if j := strings.Index(out, back[i]); j > 0 {
				if p := ansi.Strip(out[max(0, j-64):j]); p != "" && !strings.HasSuffix(p, " ") && !strings.HasSuffix(p, "\n") {
					out = out[:j] + " " + out[j:]
				}
			}
		}
		out = strings.NewReplacer(back...).Replace(out)
	}
	return out
}

// fenceMark stands where a code block's language goes; caretText leaves no NUL in the source, so only the style writes it.
const fenceMark = "\x00"

// breakChars are where glamour's wrappers break besides a space, and where they miscount: reflow (paragraphs, headings)
// does not count a "-", and x/ansi (every block, then the whole document again) writes any of them past the width. The
// line one cell over is then broken again by the outer pass, which strands its last word (QA S2 r1 #2). Held as
// one-cell private-use runes from parse to output, they leave glamour only spaces to break at, which both count right.
// shortcut: a message's own U+10FFF0-U+10FFF8 come out as these characters or separators; a nonce set if one ever does.
const breakChars = "-,.;+| "

var unhold = func() *strings.Replacer {
	var pairs []string
	for i, c := range breakChars {
		pairs = append(pairs, string(rune(0x10FFF0+i)), string(c))
	}
	return strings.NewReplacer(pairs...)
}()

// sepCol and sepRow stand for a table's │ and ─ inside glamour; each run of them is drawn in border after it. Painted
// inside, they cost lipgloss 30-55 ms per 200 messages with tables (BenchmarkTranscript).
var (
	sepCol, sepRow = string(rune(0x10FFF7)), string(rune(0x10FFF8))
	sepRun         = regexp.MustCompile("[" + sepCol + sepRow + "]+")
	seps           = strings.NewReplacer(sepCol, "│", sepRow, "─")
)

// hold turns the characters of set in s into their held runes.
func hold(s, set string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(set, r) {
			return rune(0x10FFF0 + strings.IndexRune(breakChars, r))
		}
		return r
	}, s)
}

// holdBreaks holds the break characters of the parsed message's text outside tables and character references (spaces
// stay: prose wraps there), stands in for every link target, and draws table header cells bold (7.23). Held text
// goes after src, so the parse is not redone; it returns the source to render doc from, and the pairs that put the
// targets back.
func holdBreaks(doc ast.Node, src []byte) ([]byte, []string) {
	set := breakChars[:len(breakChars)-1]
	var autos []*ast.AutoLink
	var back []string
	// target is the one rule for a link or image target in every form (inline, reference, autolink, bare URL, image;
	// tie-breaker S2): glamour gets a stand-in it draws as written and cannot break, as wide as the text it would draw
	// (drawn), and the pair puts that text back after the hold and mark passes, so neither ever touches a target.
	// shortcut: a message's own "x:" + the same plane-15 private rune + "x"s would be swapped too; a nonce if one does.
	target := func(drawn string) (string, bool) {
		w := ansi.StringWidth(drawn)
		if w < 3 || len(back)/2 > 0xfffd { // too short to break: glamour draws it itself
			return "", false
		}
		s := "x:" + string(rune(0xf0000+len(back)/2)) + strings.Repeat("x", w-3)
		back = append(back, s, drawn)
		return s, true
	}
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch c := n.(type) {
		case *extast.Table: // lipgloss wraps cells
			for i, a := range c.Alignments { // lipgloss v1.1.1 draws a right-aligned header cell blank when the cell has a
				if a == extast.AlignRight { // margin, as glamour gives every cell: the table then read as cut (QA S2 r4 #1)
					c.Alignments[i] = extast.AlignNone
				}
			}
			if head, ok := c.FirstChild().(*extast.TableHeader); ok {
				for cell := head.FirstChild(); cell != nil; cell = cell.NextSibling() {
					strong := ast.NewEmphasis(2)
					for k := cell.FirstChild(); k != nil; k = cell.FirstChild() {
						strong.AppendChild(strong, k)
					}
					cell.AppendChild(cell, strong)
				}
			}
			src = footTargets(c, src, &back)
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			v := c.Segment.Value(src)
			var h []byte
			last := 0
			for _, ref := range refRe.FindAllIndex(v, -1) {
				h = append(append(h, hold(string(v[last:ref[0]]), set)...), v[ref[0]:ref[1]]...)
				last = ref[1]
			}
			h = append(h, hold(string(v[last:]), set)...)
			if c.HardLineBreak() {
				h = append(h, hardMark...)
			}
			c.Segment = text.NewSegment(len(src), len(src)+len(h))
			src = append(src, h...)
		case *ast.Link:
			if d, ok := hrefText(string(c.Destination)); ok {
				if s, ok := target(d); ok {
					c.Destination = []byte(s)
				}
			}
		case *ast.Image:
			if len(c.Destination) > 0 {
				if s, ok := target(drawnURL(string(c.Destination))); ok {
					c.Destination = []byte(s)
				}
			}
		case *ast.AutoLink:
			autos = append(autos, c)
		}
		return ast.WalkContinue, nil
	})
	for _, a := range autos { // a bare URL is an autolink too (GFM linkify)
		u := string(a.URL(src))
		d, ok := hrefText(u)
		if a.AutoLinkType == ast.AutoLinkEmail { // glamour draws the address, then "mailto:" and the address
			_, ok = hrefText("mailto:" + u)
			d = escapes.Replace(u)
		}
		if !ok {
			continue
		}
		s, fits := target(d)
		if !fits {
			continue
		}
		held := ast.NewAutoLink(a.AutoLinkType, ast.NewTextSegment(text.NewSegment(len(src), len(src)+len(s))))
		src = append(src, s...)
		a.Parent().ReplaceChild(a.Parent(), a, held)
	}
	return src, back
}

// footTargets stands in for the targets of a table's links, images and autolinks (QA S2 r3 #1). glamour draws them as
// footnotes under the table ("[1]: text target") and cuts each target at the width with "…" (ansi/table_links.go:72);
// a stand-in of zero cells is never cut, and the pair puts the target back whole, with lineMark so the footnote keeps
// its own line when renderMarkdown breaks it. An autolink becomes a link with glamour's own label. It returns src with
// the added label text.
func footTargets(table ast.Node, src []byte, back *[]string) []byte {
	ids := map[string]string{} // one stand-in per target, so glamour still numbers a repeated link once
	stand := func(d string) []byte {
		if s, ok := ids[d]; ok {
			return []byte(s)
		}
		// an SGR that glamour never writes: zero cells for every width counter and wrapper; caretText leaves no ESC in the source
		s := "\x1b[0;" + strconv.Itoa(1000+len(*back)/2) + "m"
		ids[d] = s
		*back = append(*back, s, escapes.Replace(d)+lineMark)
		return []byte(s)
	}
	label := func(n ast.Node, s string) {
		n.AppendChild(n, ast.NewTextSegment(text.NewSegment(len(src), len(src)+len(s))))
		src = append(src, s...)
	}
	var autos []*ast.AutoLink
	ast.Walk(table, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch c := n.(type) {
		case *ast.Link:
			c.Destination = stand(string(c.Destination))
		case *ast.Image:
			if c.FirstChild() == nil { // glamour labels it by its target's host (linkDomain), which the stand-in no longer has
				h := "link"
				if u, err := url.Parse(string(c.Destination)); err == nil {
					h = u.Hostname()
				}
				if h == "" { // no host: an empty label, which glamour would replace, so a zero-cell one put back as ""
					h = "\x1b[0;" + strconv.Itoa(1000+len(*back)/2) + "m"
					*back = append(*back, h, "")
				}
				label(c, h)
			}
			c.Destination = stand(string(c.Destination))
		case *ast.AutoLink:
			autos = append(autos, c)
		}
		return ast.WalkContinue, nil
	})
	for _, a := range autos {
		l := ast.NewLink()
		label(l, autoLabel(a, src))
		l.Destination = stand(string(a.URL(src)))
		a.Parent().ReplaceChild(a.Parent(), a, l)
	}
	return src
}

// footR builds glamour's elements outside a render: its table context is empty, so a footnote label has no number.
var footR = gansi.NewRenderer(gansi.Options{})

// autoLabel is the label glamour draws for an autolink in a table: its host, or GitHub's short form ("o/r#153"),
// read from glamour's own element because the short forms are in an internal package.
func autoLabel(a *ast.AutoLink, src []byte) string {
	if l, ok := footR.NewElement(a, src).Renderer.(*gansi.LinkElement); ok && len(l.Children) == 1 {
		if b, ok := l.Children[0].(*gansi.BaseElement); ok {
			return b.Token
		}
	}
	return string(a.URL(src))
}

// hrefText is the text glamour draws for a link target d, and false when it draws none: a target that does not parse,
// or only an anchor (glamour link.go renderHrefPart).
func hrefText(d string) (string, bool) {
	if u, err := url.Parse(d); err != nil || "#"+u.Fragment == d {
		return "", false
	}
	return drawnURL(d), true
}

// drawnURL is a target as glamour draws it: resolveRelativeURL with no base URL ("plan.md" → "/plan.md"), then its
// escapeReplacer; but a path shows as written (owner, after QA S2 r3 #2): its raw form is kept ("(" stays, so do a
// "%20" it writes), and with no "%" written the escapes url.URL.String still adds ("\" → "%5C") are undone.
// shortcut: a path that writes a "%" and a character url must escape keeps that escape; decode per escape if one shows up.
func drawnURL(d string) string {
	if u, err := url.Parse(d); err == nil && !u.IsAbs() {
		u.Path, u.RawPath = strings.TrimPrefix(u.Path, "/"), strings.TrimPrefix(u.RawPath, "/") // glamour trims Path alone, so its raw form was lost
		r := (&url.URL{}).ResolveReference(u).String()
		if p, err := url.PathUnescape(r); err == nil && !strings.Contains(d, "%") {
			r = p
		}
		d = r
	}
	return escapes.Replace(d)
}

// escapes is glamour's escapeReplacer (ansi/baseelement.go), which it runs on every token it draws.
var escapes = strings.NewReplacer(`\\`, `\`, "\\`", "`", `\*`, `*`, `\_`, `_`, `\{`, `{`, `\}`, `}`, `\[`, `[`, `\]`, `]`,
	`\<`, `<`, `\>`, `>`, `\(`, `(`, `\)`, `)`, `\#`, `#`, `\+`, `+`, `\-`, `-`, `\.`, `.`, `\!`, `!`, `\|`, `|`)

// codeLangs is the info word of every code block in document order ("" for an indented block), as glamour draws them.
func codeLangs(src string) []string {
	b := []byte(src)
	var out []string
	ast.Walk(mdParser().Parse(textReader(b)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		switch c := n.(type) {
		case *ast.FencedCodeBlock:
			if entering {
				out = append(out, string(c.Language(b)))
			}
		case *ast.CodeBlock:
			if entering {
				out = append(out, "")
			}
		}
		return ast.WalkContinue, nil
	})
	return out
}

// paint draws s in one token colour, pre-rendered for glamour's style strings.
func paint(s string, c lipgloss.AdaptiveColor, dark bool, p termenv.Profile) string {
	if p == termenv.Ascii {
		return s
	}
	return open(c, dark, p) + s + "\x1b[0m"
}

// open is the SGR that starts a token colour.
func open(c lipgloss.AdaptiveColor, dark bool, p termenv.Profile) string {
	if p == termenv.Ascii {
		return ""
	}
	return "\x1b[" + p.Color(tokenHex(c, dark)).Sequence(false) + "m"
}

func tokenHex(c lipgloss.AdaptiveColor, dark bool) string {
	if dark {
		return c.Dark
	}
	return c.Light
}

// mdStyle is the DESIGN 7.23 glamour style from tokens: no default theme, no chroma, marks kept in muted.
func mdStyle(w int, dark bool, p termenv.Profile) gansi.StyleConfig {
	str := func(s string) *string { return &s }
	yes, zero := true, uint(0)
	fg, mu := str(tokenHex(cFg, dark)), str(tokenHex(cMuted, dark))
	held := func(s string) string { return hold(s, breakChars) } // glamour's own marks and indents: no break inside or after them
	mut := func(s string) string { return paint(held(s), cMuted, dark, p) }
	h := func(n int) gansi.StyleBlock {
		return gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Prefix: mut(strings.Repeat("#", n)+" ") + open(cFg, dark, p)}}
	}
	one := uint(1)
	return gansi.StyleConfig{
		Document: gansi.StyleBlock{Margin: &zero}, // no block colour: glamour would paint every padding cell (tie-break S2.T2 #1)
		Text:     gansi.StylePrimitive{Color: fg},
		// the token is 2 cells: as a margin of 1 glamour takes 2 off the width and writes it once; as an indent of 1 it took 1
		BlockQuote:     gansi.StyleBlock{Margin: &one, IndentToken: str(mut("> "))},
		List:           gansi.StyleList{LevelIndent: 2, StyleBlock: gansi.StyleBlock{IndentToken: str(held(" "))}},
		Heading:        gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Color: fg, Bold: &yes, BlockSuffix: "\n"}},
		H1:             h(1),
		H2:             h(2),
		H3:             h(3),
		H4:             h(4),
		H5:             h(5),
		H6:             h(6),
		Strong:         gansi.StylePrimitive{Bold: &yes},
		HorizontalRule: gansi.StylePrimitive{Format: "\n" + paint(strings.Repeat("─", w), cBorder, dark, p) + "\n"},
		Item:           gansi.StylePrimitive{BlockPrefix: mut("- ")},
		Enumeration:    gansi.StylePrimitive{BlockPrefix: mut(". ")},
		Task:           gansi.StyleTask{Ticked: paint(held("[x] "), cFg, dark, p), Unticked: paint(held("[ ] "), cFg, dark, p)},
		Link:           gansi.StylePrimitive{Color: mu},
		LinkText:       gansi.StylePrimitive{Color: fg, Underline: &yes},
		Image:          gansi.StylePrimitive{Color: mu},
		ImageText:      gansi.StylePrimitive{Color: fg},
		Code:           gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Prefix: mut("`") + open(cFg, dark, p), Suffix: mut("`")}},
		CodeBlock:      gansi.StyleCodeBlock{StyleBlock: gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Color: fg, BlockPrefix: mut("```"+fenceMark) + "\n", BlockSuffix: mut("```") + "\n"}, Margin: &zero}},
		Table:          gansi.StyleTable{CenterSeparator: str(sepRow), ColumnSeparator: str(sepCol), RowSeparator: str(sepRow)},
	}
}

// fitWide breaks one rendered line wider than w by the 7.23 code-line rule: at the last space between w/3 and w,
// otherwise at w, never inside a wide rune; continuation lines hang under the line's own indent + 2, capped at w/3.
// A prose line (code false) goes on at its own lead instead: its indent and quote marks, styles kept, no hang; it
// also breaks after a "/", whichever of that and a space comes last.
// Styles are kept (ansi.Cut). A line of w cells or fewer comes back unchanged.
func fitWide(line string, w int, code bool) []string {
	plain := ansi.Strip(line)
	total := ansi.StringWidth(plain)
	if total <= w {
		return []string{line}
	}
	type stop struct {
		at           int // cell where the rune starts
		space, slash bool
	}
	var stops []stop
	at := 0
	for _, r := range plain {
		stops = append(stops, stop{at, r == ' ', r == '/'})
		at += ansi.StringWidth(string(r))
	}
	stops = append(stops, stop{at: total})
	lead := strings.Repeat(" ", min(len(plain)-len(strings.TrimLeft(plain, " "))+2, w/3))
	if !code {
		lead = ansi.Cut(line, 0, min(len(plain)-len(strings.TrimLeft(plain, " >")), w/3))
	}
	hang := ansi.StringWidth(lead)
	var out []string
	i := 0 // index into stops
	for first := true; stops[i].at < total; first = false {
		lim := w
		if !first {
			lim = w - hang
		}
		start := stops[i].at
		j := i
		for j+1 < len(stops) && stops[j+1].at-start <= lim {
			j++
		}
		if j == i { // one rune wider than the room
			j++
		}
		next := j
		if stops[j].at < total {
			for k := j; k > i && stops[k].at-start >= lim/3; k-- { // from j: a word ending at the limit stays
				if stops[k].space {
					j, next = k, k+1
					break
				}
				if !code && stops[k-1].slash && k-1 > i { // prose: a path or URL breaks after a "/" (7.22, QA S2 r2 #3)
					j, next = k, k
					break
				}
			}
		}
		piece := ansi.Cut(line, start, stops[j].at)
		if !first {
			piece = lead + piece
		}
		out = append(out, piece)
		i = next
	}
	return out
}

// ctl reports a rune the terminal would act on: C0, DEL and C1 (DESIGN 7.23).
func ctl(r rune) bool { return r < 0x20 || r == 0x7f || r >= 0x80 && r <= 0x9f }

// caret is the caret text of a control rune: ^[ for ESC, ^? for DEL, ^[ + the rune - 0x40 for C1.
func caret(r rune) string {
	if r >= 0x80 {
		return "^[" + string(r-0x40)
	}
	return "^" + string(r^0x40)
}

// refRe is every character reference html.UnescapeString (glamour's decoder) takes, with or without the ";".
var refRe = regexp.MustCompile(`&(#[xX][0-9A-Fa-f]+|#[0-9]+|[A-Za-z][A-Za-z0-9]*);?`)

// caretText is the control-character pass of plan 2.2.e.1, run on message and pending text before anything else:
// controls become caret text, tabs go to the next stop of 4 on the source line, and a reference that would decode
// to a control is replaced by the same output, so nothing glamour decodes can reach the terminal.
func caretText(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, " "), "\r\n", "\n")
	var b strings.Builder
	ls := 0 // where the current line starts in b
	put := func(t string) {
		for _, r := range t {
			switch {
			case r == '\n':
				b.WriteByte('\n')
				ls = b.Len()
			case r == '\t':
				b.WriteString(strings.Repeat(" ", 4-ansi.StringWidth(b.String()[ls:])%4))
			case ctl(r):
				b.WriteString(caret(r))
			default:
				b.WriteRune(r)
			}
		}
	}
	for s != "" {
		loc := refRe.FindStringIndex(s)
		if loc == nil {
			put(s)
			break
		}
		put(s[:loc[0]])
		ref := s[loc[0]:loc[1]]
		if dec := html.UnescapeString(ref); strings.ContainsFunc(dec, func(r rune) bool { return r != '\n' && ctl(r) }) {
			put(dec)
		} else {
			put(ref)
		}
		s = s[loc[1]:]
	}
	return b.String()
}

// isSGR: ESC [ params m, the only sequence tec-h lets through.
func isSGR(seq string) bool {
	if len(seq) < 3 || seq[0] != 0x1b || seq[1] != '[' || seq[len(seq)-1] != 'm' {
		return false
	}
	return strings.Trim(seq[2:len(seq)-1], "0123456789;:") == ""
}

// safeOut is the output guard of plan 2.2.e.1, run on every line glamour returns: SGR kept byte-equal,
// a tab to the next stop of 4 visible cells, every other control rune or sequence as caret text.
func safeOut(line string) string {
	var b strings.Builder
	col := 0
	var state byte
	for line != "" {
		seq, w, n, ns := ansi.DecodeSequence(line, state, nil)
		state, line = ns, line[n:]
		switch {
		case isSGR(seq):
			b.WriteString(seq)
		case seq == "\t":
			b.WriteString(strings.Repeat(" ", 4-col%4))
			col += 4 - col%4
		case strings.ContainsFunc(seq, ctl):
			for _, r := range seq {
				c := string(r)
				if ctl(r) {
					c = caret(r)
				}
				b.WriteString(c)
				col += ansi.StringWidth(c)
			}
		default:
			b.WriteString(seq)
			col += w
		}
	}
	return b.String()
}
