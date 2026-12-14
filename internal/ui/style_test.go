package ui

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/exp/teatest"
	"github.com/muesli/termenv"
)

func TestSelectedRowUsesPrimaryFillOnlyWhenFocused(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	h := newHarness(t, 80, 24, Options{}, mac())
	primaryBg := "48;2;52;107;241"
	var chatsRow, projRow string
	for _, l := range h.lines() {
		if strings.Contains(l, "T3 CLI Availability") {
			chatsRow = l
		}
		if strings.Contains(l, "No project") && strings.Contains(l, "~/.t/scratch") {
			projRow = l
		}
	}
	if !strings.Contains(chatsRow, primaryBg) {
		t.Errorf("focused selected row has no primary background: %q", chatsRow)
	}
	if strings.Contains(projRow, primaryBg) || !strings.Contains(projRow, "›") {
		t.Errorf("unfocused selected row: want › and no fill: %q", projRow)
	}
}

// Code check r1 #1: under a colour profile the picker's search line shows the typed text, not escape text.
func TestPickerSearchLineInColour(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	h := newHarness(t, 200, 50, Options{}, catMac())
	h.press("M", "/")
	h.typeText("opus")
	var line string
	for _, l := range h.lines() {
		if strings.Contains(l, "Providers") {
			line = l
		}
	}
	plain := stripANSI(line)
	if !strings.Contains(plain, "/ opus") || strings.Contains(plain, "[0m") || strings.Contains(plain, "[38;5") {
		t.Errorf("search line shows escape text: %q", plain)
	}
}

// No frame of this task's states shows escape text under a colour profile (styled text must never go through cols).
func TestNewStatesHaveNoEscapeTextInColour(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	for _, c := range frameCases() {
		if !strings.HasPrefix(c.name, "mp-") && !strings.HasPrefix(c.name, "of-") && !strings.HasPrefix(c.name, "all-") && !strings.HasPrefix(c.name, "picker") && !strings.HasPrefix(c.name, "loading") {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			if v := stripANSI(c.make(t).view()); strings.Contains(v, "[0m") || strings.Contains(v, "[38;5") {
				t.Errorf("escape text on screen:\n%s", v)
			}
		})
	}
}

// stripANSI drops real escape sequences, so escape text that lost its ESC byte stays visible.
func stripANSI(s string) string { return ansiSeq.ReplaceAllString(s, "") }

var ansiSeq = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

func TestRealProgramLoopWithTeatest(t *testing.T) {
	f := mac()
	o := Options{Machines: []data.Backend{f.backend()}, Home: "/Users/x", StatePath: t.TempDir() + "/state.json"}
	tm := teatest.NewTestModel(t, New(o), teatest.WithInitialTermSize(120, 30))
	teatest.WaitFor(t, tm.Output(), func(b []byte) bool { return strings.Contains(string(b), "T3 CLI Availability") }, teatest.WithDuration(3*time.Second))
	tm.Send(tea.KeyMsg{Type: tea.KeyEnter})
	teatest.WaitFor(t, tm.Output(), func(b []byte) bool { return strings.Contains(string(b), "Accepted and stored") }, teatest.WithDuration(3*time.Second))
	tm.Send(tea.KeyMsg{Type: tea.KeyCtrlC})
	tm.WaitFinished(t, teatest.WithFinalTimeout(3*time.Second))
}
