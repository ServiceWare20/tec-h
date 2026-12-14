// Package ghostty opens a tec-h chat in a new Ghostty split, tab or window through its AppleScript API.
package ghostty

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

type Where int

const (
	Split Where = iota
	Tab
	SplitDown
	AfterLastDown  // below the last pane tec-h opened, else below tec-h (fellBack)
	AfterLastRight // right of the last pane tec-h opened, else below tec-h (fellBack)
	Window
)

// fallback marks a script's output when the last pane was gone and tec-h's own pane was split instead.
const fallback = "fallback:"

var (
	threadRe = regexp.MustCompile(`^[A-Za-z0-9:_-]{1,128}$`)
	paneRe   = regexp.MustCompile(`^[0-9A-Za-z-]{1,64}$`)
	// same rule as data.labelRe (plan 2.3); internal/data is not imported to keep this package standalone
	labelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

	runScript = func(s string) ([]byte, error) {
		return exec.Command("osascript", "-e", s).CombinedOutput()
	}
	executable = func() (string, error) {
		p, err := os.Executable()
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(p)
	}
	ghosttyInstalled = func() bool {
		home, _ := os.UserHomeDir()
		for _, p := range []string{"/Applications/Ghostty.app", filepath.Join(home, "Applications", "Ghostty.app")} {
			if _, err := os.Stat(p); err == nil {
				return true
			}
		}
		return false
	}
)

// Open starts `tec-h <threadID> --machine <machine> [--project <project>]` in Ghostty.
// Inside Ghostty it splits tec-h's pane (Split, SplitDown) or the pane afterPane (AfterLast*), or adds a tab or a window;
// elsewhere it opens a window. An empty project omits --project. paneID is the new pane's id ("" for a tab or a window);
// fellBack is true when afterPane was gone and tec-h's own pane was split below instead (plan 3.8).
func Open(threadID, machine, project string, where Where, afterPane string, readOnly bool) (paneID string, fellBack bool, err error) {
	exe, err := executable()
	if err != nil {
		return "", false, err
	}
	s, err := script(exe, threadID, machine, project, where, afterPane, os.Getenv("TERM_PROGRAM") == "ghostty", readOnly)
	if err != nil {
		return "", false, err
	}
	if !ghosttyInstalled() {
		return "", false, errors.New("Ghostty not found")
	}
	out, err := runScript(s)
	msg := strings.TrimSpace(string(out))
	if err == nil {
		id, fell := strings.CutPrefix(msg, fallback)
		if !paneRe.MatchString(id) { // a tab, a window, or a window opened outside Ghostty
			id = ""
		}
		return id, fell, nil
	}
	if strings.Contains(msg, "-1743") || strings.Contains(msg, "Not authorized") {
		return "", false, errors.New("Ghostty refused the request: allow tec-h in System Settings → Privacy → Automation")
	}
	return "", false, fmt.Errorf("ghostty: %s", msg)
}

// script builds the AppleScript. It validates every part first, quotes each one for the shell,
// then escapes the whole command for the AppleScript string literal.
func script(exe, threadID, machine, project string, where Where, afterPane string, insideGhostty, readOnly bool) (string, error) {
	if (where == AfterLastDown || where == AfterLastRight) && !paneRe.MatchString(afterPane) {
		return "", fmt.Errorf("bad pane id %q", afterPane)
	}
	if !threadRe.MatchString(threadID) {
		return "", fmt.Errorf("bad thread id %q", threadID)
	}
	if !labelRe.MatchString(machine) {
		return "", fmt.Errorf("bad machine label %q", machine)
	}
	cmd := shellQuote(exe) + " " + shellQuote(threadID) + " --machine " + shellQuote(machine)
	if project != "" {
		cmd += " --project " + shellQuote(project)
	}
	if readOnly {
		cmd += " --read-only"
	}
	if strings.ContainsFunc(cmd, func(r rune) bool { return r < ' ' }) {
		return "", errors.New("path contains a control character")
	}
	const (
		saveID = "set t3cId to id of focused terminal of selected tab of front window"
		own    = "(first terminal whose id is t3cId)"
		focus  = "focus (first terminal whose id is t3cId)"
	)
	split := func(target, dir, prefix, indent string) string {
		ret := "return newId"
		if prefix != "" {
			ret = `return "` + prefix + `" & newId`
		}
		return indent + "set newId to id of (split " + target + " direction " + dir + " with configuration cfg)\n" +
			indent + focus + "\n" +
			indent + ret
	}
	last := `(first terminal whose id is "` + afterPane + `")` // any window's pane; afterPane is paneRe-checked
	var call string
	if !insideGhostty {
		call = "\tnew window with configuration cfg"
	} else {
		body := ""
		switch where {
		case Window:
			body = "\tnew window with configuration cfg\n\t" + focus + "\n\treturn \"\""
		case Tab:
			body = "\tnew tab in front window with configuration cfg\n\t" + focus + "\n\treturn \"\""
		case Split:
			body = split(own, "right", "", "\t")
		case SplitDown:
			body = split(own, "down", "", "\t")
		default:
			dir := map[Where]string{AfterLastDown: "down", AfterLastRight: "right"}[where]
			body = "\tif exists " + last + " then\n" +
				split(last, dir, "", "\t\t") + "\n" +
				"\tend if\n" +
				split(own, "down", fallback, "\t")
		}
		call = "\t" + saveID + "\n" + body
	}
	return "tell application \"Ghostty\"\n" +
		"\tset cfg to new surface configuration from {command:\"" + appleScriptString(cmd) + "\"}\n" +
		call + "\n" +
		"end tell\n", nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func appleScriptString(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}
