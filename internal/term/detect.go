// Package term detects the terminal environment and opens tec-h chats in tmux, Terminal.app, or a new tmux session.
package term

import (
	"os"
	"os/exec"
	"regexp"
	"runtime"
)

// Kind is the terminal opener tec-h chose at startup.
type Kind int

const (
	None Kind = iota
	Ghostty
	Tmux
	MacWindow
)

// Env is what Detect reads; tests pass fakes.
type Env struct {
	Getenv   func(string) string
	GOOS     string
	LookPath func(string) (string, error)
}

// SystemEnv returns the live process environment for Detect.
func SystemEnv() Env {
	return Env{
		Getenv:   os.Getenv,
		GOOS:     runtime.GOOS,
		LookPath: exec.LookPath,
	}
}

var tmuxPaneRe = regexp.MustCompile(`^%[0-9]{1,9}$`)

func (e Env) get(k string) string {
	if e.Getenv == nil {
		return ""
	}
	return e.Getenv(k)
}

func (e Env) hasBin(name string) bool {
	if e.LookPath == nil {
		return false
	}
	_, err := e.LookPath(name)
	return err == nil
}

// Detect picks the opener; why is set only for None ("ssh" or "no-terminal").
func Detect(e Env) (k Kind, why string) {
	if e.get("TMUX") != "" && tmuxPaneRe.MatchString(e.get("TMUX_PANE")) && e.hasBin("tmux") {
		return Tmux, ""
	}
	ssh := e.get("SSH_CONNECTION") != "" || e.get("SSH_TTY") != ""
	if e.GOOS == "darwin" && !ssh && e.get("TERM_PROGRAM") == "ghostty" {
		return Ghostty, ""
	}
	if ssh {
		return None, "ssh"
	}
	if e.GOOS == "darwin" {
		return MacWindow, ""
	}
	return None, "no-terminal"
}
