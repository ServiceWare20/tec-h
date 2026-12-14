// Package agentenv lists the environment variables that mark a process as running inside an agent session.
// It imports nothing, so both internal/data (InAgentSession) and internal/own (serve's env scrub) use it.
package agentenv

// Markers indicate tec-h runs inside an agent session. CODEX_HOME and CLAUDE_CONFIG_DIR are excluded on
// purpose: they configure user homes, not an active session. Every T3CODE_* variable counts too (Scrub).
var Markers = []string{
	"CLAUDECODE",
	"CLAUDE_CODE_ENTRYPOINT",
	"CLAUDE_CODE_SESSION_ID",
	"T3CODE_THREAD_ID",
	"CODEX_COMPANION_SESSION_ID",
	// Unconfirmed until a live Codex check (Q-G2 A: skipped for now); read from codex-cli 0.172.0 in R1.S0 spike.
	"CODEX_THREAD_ID",
	"CODEX_TOOL_CALL_ID",
	"TEC_H_CHAT_ID", // set by tec-h serve on each own-chat child
}
