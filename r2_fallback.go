package main

import (
	"fmt"
	"io"

	"github.com/ServiceWare20/tec-h/internal/control"
)

func init() { r2Verbs["fallback check"] = runFallbackCheck }

// runFallbackCheck is `tec-h fallback check`: each step's account signed in and model allowed;
// exit 1 when a step can't run. Static: it calls no model.
func runFallbackCheck(_ []string, _ io.Reader, stdout, stderr io.Writer) int {
	ready, _, err := control.FallbackCheck(stdout)
	if err != nil {
		fmt.Fprintln(stderr, "tec-h fallback check:", err)
		return 1
	}
	if !ready {
		return 1
	}
	return 0
}
