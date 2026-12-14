package ui

import (
	"math/rand"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// tie-breaker S2: cutStart drew a wide rune it cut into, one cell over (code check S2 r9 #1).
func TestCutStartWide(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{{"中文", 2, "…"}, {"ab中文x", 3, "…x"}, {"abc", 1, "…"}, {"abc", 2, "…c"}, {"ab中文x", 4, "…文x"}, {"abc", 3, "abc"}} {
		if got := cutStart(c.s, c.n); got != c.want {
			t.Errorf("cutStart(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}

// randText is a string of ASCII, spaces, "/", CJK, emoji (with skin tones, ZWJ, VS16 and flags) and combining marks.
func randText(r *rand.Rand) string {
	parts := []string{"a", "b", "Z", "1", " ", " ", "/", "-", "中", "文", "財", "가", "👍", "👍🏽", "👩‍💻", "❤️", "🇬🇧", "é", "́", "̈", "é", "ｱ", "…", "\t", "\x1b"}
	var b strings.Builder
	for k := r.Intn(40); k > 0; k-- {
		b.WriteString(parts[r.Intn(len(parts))])
	}
	return b.String()
}

// tie-breaker S2: no width-cutting helper draws wider than its cells, on 20,000 random strings.
func TestWidthHelpersNeverOverrun(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	over := 0
	for i := 0; i < 20000; i++ {
		s := randText(r)
		n := r.Intn(20)
		check := func(name string, got string, w int) {
			if lipgloss.Width(got) > w {
				over++
				if over < 10 {
					t.Errorf("%s(%q, %d) = %q, %d cells", name, s, n, got, lipgloss.Width(got))
				}
			}
		}
		check("cut", cut(s, n), n)
		check("cutStart", cutStart(s, n), n)
		if n == 1 && lipgloss.Width(clean1(s)) > 1 && cutStart(s, n) != "…" {
			t.Errorf("cutStart(%q, 1) = %q, want …", s, cutStart(s, n))
		}
		head, tail, _ := strings.Cut(s, " ") // two runs, split where a grapheme ends
		segs := []seg{{t: head, st: sFgB}, {t: " " + tail, st: sMuted}}
		check("cutSegs", segText(cutSegs(segs, n, false)), max(n, 1))
		check("cutSegs start", segText(cutSegs(segs, n, true)), n)
		if n >= 2 {
			for _, l := range wrapSegs(segs, n, r.Intn(4)) {
				check("wrapSegs", l, n)
			}
		}
	}
	if over > 0 {
		t.Errorf("%d results wider than their cells", over)
	}
}

// code check S2 r9 #1: a project whose path has CJK draws its row in the pane's width, with its chat count.
func TestProjectRowCJKPath(t *testing.T) {
	f := mac()
	f.projects = append([]data.Project{{ID: "pc", Title: "财务", Path: "/Users/x/财务平台项目代码仓库主干很长的名字", ThreadCount: 3}}, f.projects...)
	h := newHarness(t, 80, 24, Options{}, f)
	h.press("2")
	assertGrid(t, "cjk", h.view(), 80, 24)
	if !regexp.MustCompile(`(?m)^│.财务 +…\S*名字 +3 │`).MatchString(h.view()) {
		t.Errorf("no project row with the path's end and its chat count:\n%s", h.view())
	}
}
