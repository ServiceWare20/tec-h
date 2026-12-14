package graph

import (
	"os"
	"strings"
	"testing"
)

// chain builds nodes from "hash:parent,parent" words.
func chain(spec string) []Node {
	var ns []Node
	for _, w := range strings.Fields(spec) {
		h, ps, _ := strings.Cut(w, ":")
		n := Node{Hash: h}
		if ps != "" {
			n.Parents = strings.Split(ps, ",")
		}
		ns = append(ns, n)
	}
	return ns
}

func draw(rows []Row) string {
	var b strings.Builder
	for _, r := range rows {
		var line []rune
		for _, c := range r.Cells {
			line = append(line, c.Glyph)
		}
		b.WriteString(strings.TrimRight(string(line), " ") + "\n")
	}
	return b.String()
}

func TestRowsShapes(t *testing.T) {
	for _, tc := range []struct{ name, spec, want string }{
		{"linear", "a:b b:c c", "●\n●\n●\n"},
		{"branch and merge", "m:a,b a:c b:c c", "◉─╮\n● │\n│ ●\n●─╯\n"},
		{"octopus", "m:a,b,c a b c", "◉─┬─╮\n● │ │\n  ● │\n    ●\n"},
		{"parent beyond the cut", "a:x b:y", "●\n│ ●\n"},
		{"two roots", "a b", "●\n●\n"},
		// b's lane ends at d; e's lane moves left into the freed slot, so the rows below stay two lanes wide
		{"lane moves left into a freed slot", "a:c,b b:d c:d,e d:g g:f e:f f", "◉─╮\n│ ●\n◉─┼─╮\n●─╯ │\n● ╭─╯\n│ ●\n●─╯\n"},
	} {
		if got := draw(Rows(chain(tc.spec), 0)); got != tc.want {
			t.Errorf("%s:\n%s\nwant:\n%s", tc.name, got, tc.want)
		}
	}
}

// screenshot is the owner's screenshot shape: two merges into main, a merge inside a merged branch, lines that
// run past several commits and one that leaves the list at the bottom.
const screenshot = "c01:c02 c02:c05,c03 c03:c17,c04 c04:c15 c05:c06 c06:c07 c07:c08 c08:c09 c09:c10 c10:c11 c11:c12 " +
	"c12:c16,c13 c13:c15,c14 c14:c15 c15:c17 c16:c18 c17:c18 c18:c19 c19:c20 c20:zz"

const screenshotGolden = `●
◉─╮
│ ◉─╮
│ │ ●
● │ │
● │ │
● │ │
● │ │
● │ │
● │ │
● │ │
◉─┼─┼─╮
│ │ │ ◉─╮
│ │ │ │ ●
│ │ ●─┴─╯
● │ │
│ ●─╯
●─╯
●
●
`

func TestRowsScreenshotGolden(t *testing.T) {
	if got := draw(Rows(chain(screenshot), 0)); got != screenshotGolden {
		t.Fatalf("got:\n%s", got)
	}
}

func TestRowsMarksCommitAndMergeCells(t *testing.T) {
	rows := Rows(chain("m:a,b a:c b:c c"), 0)
	if c := rows[0].Cells[0]; !c.Commit || !c.Merge {
		t.Fatalf("merge node: %+v", c)
	}
	if c := rows[1].Cells[0]; !c.Commit || c.Merge {
		t.Fatalf("commit node: %+v", c)
	}
	if c := rows[1].Cells[2]; c.Commit || c.Glyph != '│' {
		t.Fatalf("line cell: %+v", c)
	}
}

func TestRowsLaneFollowsTheBranch(t *testing.T) {
	rows := Rows(chain("m:a,b a:c b:c c"), 0)
	main, side := rows[0].Cells[0].Lane, rows[0].Cells[2].Lane
	if main == side {
		t.Fatalf("the merged branch needs its own lane: %d %d", main, side)
	}
	if rows[1].Cells[2].Lane != side || rows[2].Cells[2].Lane != side || rows[3].Cells[2].Lane != side {
		t.Fatalf("the side line keeps its lane down to where it joins: %+v", rows)
	}
	if rows[3].Cells[0].Lane != main {
		t.Fatalf("main keeps its lane: %+v", rows[3])
	}
}

func TestRowsCollapseLanesPastMax(t *testing.T) {
	rows := Rows(chain("m:a,b,c a b c"), 2)
	if got := draw(rows); got != "◉─┬─…\n● │ …\n  ● …\n    …\n" {
		t.Fatalf("got:\n%s", got)
	}
	if c := rows[3].Cells[len(rows[3].Cells)-1]; c.Glyph != '…' || !c.Commit {
		t.Fatalf("a commit past the last lane sits in the … cell: %+v", c)
	}
	for _, r := range rows {
		if len(r.Cells) > 2*2+1 {
			t.Fatalf("row wider than 2 lanes and …: %d cells", len(r.Cells))
		}
	}
}

func TestRowsGlyphSet(t *testing.T) {
	allowed := "│─╭╮╰╯├┤┼┬┴●◉… " // ┬ ┴ asked of S1.4 in channels/build.md
	for _, r := range Rows(chain(screenshot), 0) {
		for _, c := range r.Cells {
			if !strings.ContainsRune(allowed, c.Glyph) {
				t.Fatalf("glyph %q is not in the measured set", c.Glyph)
			}
		}
	}
}

// gamma reads testdata/gamma-300.txt: "hash parent parent…" items split by ";", newest first, from GAMMA's
// `git log --branches --remotes --tags --date-order -n 300 --abbrev=10 --format='%h %p'`.
func gamma(tb testing.TB) []Node {
	b, err := os.ReadFile("testdata/gamma-300.txt")
	if err != nil {
		tb.Fatal(err)
	}
	var ns []Node
	for _, item := range strings.Split(strings.TrimSpace(string(b)), ";") {
		w := strings.Fields(item)
		ns = append(ns, Node{Hash: w[0], Parents: w[1:]})
	}
	if len(ns) != 300 {
		tb.Fatalf("fixture has %d commits", len(ns))
	}
	return ns
}

func BenchmarkRows300(b *testing.B) {
	ns := gamma(b)
	for b.Loop() {
		Rows(ns, 0)
	}
}
