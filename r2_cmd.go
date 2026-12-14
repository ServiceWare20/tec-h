package main

import (
	"io"
	"strings"
)

// r2Verbs holds the R2 verbs, keyed "group sub" (e.g. "hook pre-tool").
// Each verb file adds itself in init():
//
//	func init() { r2Verbs["hook pre-tool"] = runHookPreTool }
var r2Verbs = map[string]func(args []string, stdin io.Reader, stdout, stderr io.Writer) int{}

// runR2 runs the R2 verb named by args[0] and args[1] with the rest of args.
// ok is false when args[0] is no R2 group, so main can show its usage error.
// An unknown sub-verb of a known group exits 0 with no output, so a stale hook
// entry never blocks a session.
func runR2(args []string, stdin io.Reader, stdout, stderr io.Writer) (code int, ok bool) {
	if len(args) == 0 {
		return 0, false
	}
	if len(args) > 1 {
		if f := r2Verbs[args[0]+" "+args[1]]; f != nil {
			return f(args[2:], stdin, stdout, stderr), true
		}
	}
	for k := range r2Verbs {
		if strings.HasPrefix(k, args[0]+" ") {
			return 0, true
		}
	}
	return 0, false
}
