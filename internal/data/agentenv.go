package data

import (
	"os"

	"github.com/ServiceWare20/tec-h/internal/agentenv"
)

// agentSessionMarkers lists environment variables indicating tec-h is running inside an agent session.
// This is a guard, not a security boundary; R1 Guard and harness reuse this one function.
var agentSessionMarkers = agentenv.Markers

// InAgentSession reports whether the current process has any agent-session environment marker set.
func InAgentSession() bool {
	for _, k := range agentSessionMarkers {
		if os.Getenv(k) != "" {
			return true
		}
	}
	return false
}
