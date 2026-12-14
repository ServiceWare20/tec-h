package term

import (
	"errors"
	"os"
	"os/exec"
	"regexp"
)

var (
	termRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	statFile = os.Stat
	lookPath = exec.LookPath

	hasTerminfo = func(name string) bool {
		// shortcut: without infocmp on PATH we cannot tell, so treat every terminfo name as present.
		if _, err := lookPath("infocmp"); err != nil {
			return true
		}
		return exec.Command("infocmp", "--", name).Run() == nil
	}
)

// HasTerminfo reports whether name has a terminfo entry.
func HasTerminfo(name string) bool {
	if !termRe.MatchString(name) {
		return false
	}
	return hasTerminfo(name)
}

// TmuxTERM picks the TERM value for the tmux client: cur if known, else xterm-256color if known.
// Empty and dumb terminals refuse so limited terminals do not receive xterm escape sequences.
func TmuxTERM(cur string, has func(name string) bool) (use string, ok bool) {
	if cur == "" || cur == "dumb" {
		return "", false
	}
	if has == nil {
		has = hasTerminfo
	}
	if termRe.MatchString(cur) && has(cur) {
		return cur, true
	}
	if has("xterm-256color") {
		return "xterm-256color", true
	}
	return "", false
}

// StartTmux prepares the tmux argv to exec after the TUI exits:
// if session tec-h (else the session of the old name) exists it opens a new active window there and returns
// attach-session; otherwise it returns new-session -s tec-h running argv.
func StartTmux(argv []string) (execArgv []string, err error) {
	if err := checkArgv(argv); err != nil {
		return nil, err
	}
	if _, err := statFile(argv[0]); err != nil {
		return nil, errors.New("tec-h's binary moved: run tmux new -A -s tec-h tec-h")
	}
	if len(argv) == 1 {
		// tmux passes a one-element command through sh -c; hand it 4 elements so $0 is never parsed as shell code.
		argv = []string{"/bin/sh", "-c", `exec "$0"`, argv[0]}
	}
	cmdArgs := tmuxArgs(argv)
	sess := ""
	for _, s := range []string{"tec-h", "t3c"} { // alias: t3c (attach to a session started by the old name)
		if _, err := runTmux("has-session", "-t", "="+s); err == nil {
			sess = s
			break
		}
	}
	if sess == "" {
		return append([]string{"tmux", "new-session", "-s", "tec-h", "--"}, cmdArgs...), nil
	}
	nw := append([]string{"new-window", "-t", "=" + sess + ":", "--"}, cmdArgs...)
	if out, err := runTmux(nw...); err != nil {
		return nil, tmuxErr(out, err)
	}
	return []string{"tmux", "attach-session", "-t", "=" + sess}, nil
}
