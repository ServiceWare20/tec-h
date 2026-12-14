package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/ServiceWare20/tec-h/internal/control"
)

func init() { r2Verbs["hook alerts"] = runHookAlerts }

// runHookAlerts is `tec-h hook alerts [--chat <id>]` (plan W.3), on Claude and Codex UserPromptSubmit and
// PostToolUse: it prints the chat's Guard stops not yet shown as additionalContext, or nothing. It always exits
// 0, so an alerts failure never blocks the prompt or the tool.
func runHookAlerts(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hook alerts", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	chat := fs.String("chat", "", "")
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
	if *chat == "" { // a T3 chat: the chat is the payload's session_id, as pre-tool takes it
		var in struct {
			SessionID string `json:"session_id"`
		}
		json.Unmarshal(b, &in)
		*chat = in.SessionID
	}
	text, err := control.Alerts(*chat)
	if err != nil {
		fmt.Fprintln(stderr, "tec-h hook alerts:", err)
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
