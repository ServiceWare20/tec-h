package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/ServiceWare20/tec-h/internal/control"
)

func init() { r2Verbs["hook modes"] = runHookModes }

// runHookModes is `tec-h hook modes [--chat <id>] [--root <dir>]` (no --chat: a T3 chat, found by session_id), the K1 sticky-modes hook for Claude and Codex
// (SessionStart, SubagentStart, UserPromptSubmit). It prints the mode text as additionalContext, or nothing.
// It always exits 0: a modes failure must never block the user's prompt; the modes log shows it as "not active".
func runHookModes(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hook modes", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	chat := fs.String("chat", "", "")
	root := fs.String("root", "", "")
	if fs.Parse(args) != nil {
		return 0
	}
	b, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
	if err != nil {
		return 0
	}
	ev, err := control.ParseEvent(b)
	if err != nil {
		return 0
	}
	text, err := control.Modes(*chat, *root, ev, time.Now())
	if err != nil {
		fmt.Fprintln(stderr, "tec-h hook modes:", err)
	}
	if text == "" {
		return 0
	}
	var out struct {
		H struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	out.H.Event, out.H.Context = ev.Name, text
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	enc.Encode(out)
	return 0
}
