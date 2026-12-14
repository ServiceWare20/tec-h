package ui

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/lipgloss"
)

var update = flag.Bool("regen", false, "rewrite golden files")

const frameGlyphs = "│╭╮╰╯├┤"

// assertGrid is the grid rule of plan 3.12: every line is exactly w cells and the frame edges (the given columns) hold frame glyphs on every body row.
func assertGrid(t *testing.T, name, view string, w, h int, edges ...int) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if h > 0 && len(lines) != h {
		t.Errorf("%s: %d lines, want %d", name, len(lines), h)
	}
	for i, l := range lines {
		if got := lipgloss.Width(l); got != w {
			t.Errorf("%s: line %d is %d cells, want %d: %q", name, i, got, w, l)
		}
	}
	for i, l := range lines[:max(0, len(lines)-2)] {
		r := []rune(l)
		for _, e := range edges {
			if e >= len(r) || !strings.ContainsRune(frameGlyphs, r[e]) {
				t.Errorf("%s: line %d, column %d is not a frame glyph: %q", name, i, e, l)
				break
			}
		}
	}
}

// glyphSet is every non-ASCII glyph tec-h draws (DESIGN.md section 5).
const glyphSet = "─│╭╮╰╯├┤└●◆◌○✓✕∥›…·∙▸▾✢✳✶✻✽█▓▒░→◉┼↑↓←≤"

// The stop glyph is U+2225, one cell: JetBrains Mono has no U+2016 (DESIGN.md §5).
func TestStopGlyph(t *testing.T) {
	if gStop != "∥" || lipgloss.Width(gStop) != 1 {
		t.Fatalf("gStop = %q, %d cells", gStop, lipgloss.Width(gStop))
	}
	hn := newHarness(t, 80, 24, Options{}, mac())
	hn.m.chat = &chat{be: hn.m.machines[0], id: "t1", have: true, state: data.ThreadState{Thread: data.Thread{ID: "t1", Status: "interrupted"}}}
	if got := strings.Join(hn.m.transcriptLines(60), "\n"); !strings.Contains(got, "∥ This run was stopped before it finished.") {
		t.Fatalf("run notice:\n%s", got)
	}
}

// golden compares view with testdata/golden/<name>.txt; -regen rewrites it.
func golden(t *testing.T, name, view string) {
	t.Helper()
	p := filepath.Join("testdata", "golden", name+".txt")
	if *update {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(view+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("missing golden %s (run with -regen): %v", p, err)
	}
	if strings.TrimRight(string(want), "\n") != view {
		t.Errorf("golden %s differs; run with -regen to review.\n--- got\n%s", name, view)
	}
}

// ownGlyphs reports non-ASCII runes of a frame that are not in the design's glyph list and not part of the fixture text.
func foreignGlyphs(view, fixtureText string) []rune {
	var out []rune
	for _, r := range view {
		if r > 127 && !strings.ContainsRune(glyphSet, r) && !strings.ContainsRune(fixtureText, r) {
			out = append(out, r)
		}
	}
	return out
}
