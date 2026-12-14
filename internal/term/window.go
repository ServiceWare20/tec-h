package term

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

var (
	bundleRe  = regexp.MustCompile(`^[A-Za-z0-9.-]{1,155}$`)
	runScript = func(s string) ([]byte, error) {
		return exec.Command("osascript", "-e", s).CombinedOutput()
	}
	runOpen = func(args ...string) ([]byte, error) {
		return exec.Command("open", args...).CombinedOutput()
	}
)

// shellQuote and appleScriptString are copied from internal/ghostty/ghostty.go
// so both packages stay standalone.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func appleScriptString(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

func terminalScript(argv []string, inTerminal bool) (string, error) {
	if err := checkArgv(argv); err != nil {
		return "", err
	}
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = shellQuote(a)
	}
	cmd := appleScriptString(strings.Join(parts, " "))
	var runningBody string
	if inTerminal {
		runningBody = "\t\tset t3cWin to id of front window\n" +
			"\t\tdo script \"" + cmd + "\"\n" +
			"\t\tset index of (first window whose id is t3cWin) to 1\n"
	} else {
		runningBody = "\t\tdo script \"" + cmd + "\"\n"
	}
	return "tell application \"Terminal\"\n" +
		"\tif running then\n" +
		runningBody +
		"\telse\n" +
		"\t\tdo script \"" + cmd + "\" in window 1\n" +
		"\tend if\n" +
		"end tell\n", nil
}

// OpenTerminalApp opens argv in a new Terminal.app window and keeps focus with tec-h's window or host app.
func OpenTerminalApp(argv []string, inTerminal bool, hostBundle string) error {
	if err := checkArgv(argv); err != nil {
		return err
	}
	s, err := terminalScript(argv, inTerminal)
	if err != nil {
		return err
	}
	out, err := runScript(s)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "-1743") || strings.Contains(msg, "Not authorized") {
			return errors.New("Terminal refused the request: allow tec-h in System Settings → Privacy → Automation")
		}
		if strings.Contains(msg, "-1712") {
			return errors.New("Terminal did not answer: answer the macOS Automation prompt, then try again")
		}
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("Terminal: %s", msg)
	}
	if !inTerminal && bundleRe.MatchString(hostBundle) {
		_, _ = runOpen("-b", hostBundle)
	}
	return nil
}
