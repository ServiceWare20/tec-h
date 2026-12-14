package term

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

var (
	tmuxWinRe = regexp.MustCompile(`^@[0-9]{1,9}$`)
	getenv    = os.Getenv
	runTmux   = func(args ...string) ([]byte, error) {
		return exec.Command("tmux", args...).CombinedOutput()
	}
)

// tmuxArg escapes a trailing ";" so tmux's command parser passes it literally rather than splitting commands.
func tmuxArg(s string) string {
	if strings.HasSuffix(s, ";") {
		return s[:len(s)-1] + `\;`
	}
	return s
}

func tmuxArgs(argv []string) []string {
	out := make([]string, len(argv))
	for i, a := range argv {
		out[i] = tmuxArg(a)
	}
	return out
}

func tmuxErr(out []byte, err error) error {
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		msg = err.Error()
	}
	return fmt.Errorf("tmux: %s", msg)
}

// OpenTmux opens argv inside the current tmux session at where ("right", "down", "last-down", "last-right", "tab").
// Focus stays in tec-h's own pane (-d).
func OpenTmux(argv []string, where, afterPane string) (paneID string, fellBack bool, err error) {
	if where == "window" {
		return "", false, errors.New("tmux cannot open a window")
	}
	if err := checkArgv(argv); err != nil {
		return "", false, err
	}
	own := getenv("TMUX_PANE")
	if !tmuxPaneRe.MatchString(own) {
		return "", false, fmt.Errorf("bad tmux pane id %q", own)
	}
	cmdArgs := tmuxArgs(argv)
	split := func(dir, target string) (string, error) {
		args := append([]string{"split-window", "-d", dir, "-t", target, "-P", "-F", "#{pane_id}", "--"}, cmdArgs...)
		out, err := runTmux(args...)
		if err != nil {
			return "", tmuxErr(out, err)
		}
		id := strings.TrimSpace(string(out))
		if !tmuxPaneRe.MatchString(id) {
			id = ""
		}
		return id, nil
	}
	switch where {
	case "right":
		id, err := split("-h", own)
		return id, false, err
	case "down":
		id, err := split("-v", own)
		return id, false, err
	case "last-down", "last-right":
		if !tmuxPaneRe.MatchString(afterPane) {
			return "", false, fmt.Errorf("bad pane id %q", afterPane)
		}
		if out, err := runTmux("display-message", "-p", "-t", afterPane, "#{pane_id}"); err != nil || strings.TrimSpace(string(out)) != afterPane {
			id, err := split("-v", own)
			return id, err == nil, err
		}
		dir := "-v"
		if where == "last-right" {
			dir = "-h"
		}
		id, err := split(dir, afterPane)
		return id, false, err
	case "tab":
		out, err := runTmux("display-message", "-p", "-t", own, "#{window_id}")
		if err != nil {
			return "", false, tmuxErr(out, err)
		}
		winID := strings.TrimSpace(string(out))
		if !tmuxWinRe.MatchString(winID) {
			return "", false, fmt.Errorf("tmux: bad window id %q", winID)
		}
		args := append([]string{"new-window", "-d", "-a", "-t", winID, "--"}, cmdArgs...)
		if out, err := runTmux(args...); err != nil {
			return "", false, tmuxErr(out, err)
		}
		return "", false, nil
	default:
		return "", false, fmt.Errorf("unknown place %q", where)
	}
}
