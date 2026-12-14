package ui

import (
	"strings"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// namedSet is a loading-line set offered in the picker (DESIGN.md 7.25); its FPS is the one shared tick's rate.
type namedSet struct {
	Name    string
	Spinner spinner.Spinner
}

// spinnerSets all have 4 frames, so a pick can swap m.spin.Spinner without its frame index running past the end.
var spinnerSets = []namedSet{{"Line", spinner.Line}, {"Points", spinner.Points}, {"Pulse", spinner.Pulse}}

// starFrames is the running cycle, ping-pong, one frame per shared tick.
var starFrames = []string{"·", "✢", "✳", "✶", "✻", "✽", "✻", "✶", "✳", "✢"}

// setByName is the saved set, or Line for none or an unknown name.
func setByName(name string) spinner.Spinner {
	for _, s := range spinnerSets {
		if s.Name == name {
			return s.Spinner
		}
	}
	return spinner.Line
}

func (m Model) star() string { return starFrames[m.ticks%len(starFrames)] }

// toolWord is Live.Tool's name before ":" (an MCP name mcp__<server>__<tool>: its last part) + "…",
// at most 24 cells, else "Working…".
func toolWord(tool string) string {
	n, _, _ := strings.Cut(tool, ":")
	n = strings.TrimSpace(n)
	if strings.HasPrefix(n, "mcp__") {
		n = n[strings.LastIndex(n, "__")+2:]
	}
	if n == "" {
		return "Working…"
	}
	return cut(n+"…", 24)
}

// runSegs is the run state of the chat header and the status bar: while running with motion on, the star and the tool word.
func (m Model) runSegs(g, word string, st lipgloss.Style) []seg {
	if c := m.chat; m.views.Motion && g == gRun {
		tool := ""
		if c.haveLive {
			tool = c.live.Tool
		}
		return []seg{{t: m.star(), st: sInfo}, {t: " " + toolWord(tool), st: sMuted}}
	}
	return []seg{{t: g + " " + word, st: st}}
}

// liveWanted: the open chat's live fields are read for live info, for the tool word while it runs with motion on,
// and for an own chat's quiet time while it runs (R3.U: a quiet run is still running).
func (m Model) liveWanted() bool {
	c := m.chat
	running := c != nil && c.have && !c.newChat && c.state.Thread.Status == "running"
	return m.views.Live || running && (m.views.Motion || data.IsOwn(c.be))
}

// ---- the set picker (view.spinner) ----

func (m *Model) spinOpen() tea.Cmd {
	m.spinCur = 0
	for i, s := range spinnerSets {
		if s.Name == m.views.Spinner {
			m.spinCur = i
		}
	}
	m.overlay, m.menu = ovSpinner, nil
	return nil
}

func (m *Model) spinKey(k tea.KeyMsg) {
	switch {
	case key.Matches(k, m.km.List.CursorUp):
		m.spinCur = max(0, m.spinCur-1)
	case key.Matches(k, m.km.List.CursorDown):
		m.spinCur = min(len(spinnerSets)-1, m.spinCur+1)
	}
}

// spinPick applies the set under the cursor, saves it and closes the picker.
func (m *Model) spinPick() tea.Cmd {
	s := spinnerSets[m.spinCur]
	m.overlay = ovNone
	m.views.Spinner, m.spin.Spinner = s.Name, s.Spinner
	if failed := m.saveState(); failed != nil {
		return failed
	}
	return m.flash("Loading animation: "+s.Name, false)
}

// spinOver draws the picker's box centred over the drawn body (frame 4.1.b-5), clearing only the box.
func (m Model) spinOver(body []string, w, h int) []string {
	bw := min(52, w-4)
	var rows []string
	for _, l := range wrap("Used by loading lines. Running chats and agents always use the star.", bw-4) {
		rows = append(rows, inset(cols(bw-4, false, false, ce(l, sMuted)), bw-2))
	}
	in := m.views.Spinner // loadState keeps only a known name
	if in == "" {
		in = "Line"
	}
	for i, s := range spinnerSets {
		mark := ""
		if s.Name == in {
			mark = "✓"
		}
		rows = append(rows, cols(bw-2, i == m.spinCur, true, sp(1), cw(mark, sFgB, 2), cw(s.Name, sFg, 8), cs(strings.Join(s.Spinner.Frames, " "), sInfo), sp(1)))
	}
	bh := min(h, len(rows)+2)
	return stamp(body, box(bw, bh, "Loading animation", "", true, rows), (w-bw)/2, max(0, (h-bh)/2))
}
