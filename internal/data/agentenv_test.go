package data

import "testing"

func TestInAgentSessionMarkers(t *testing.T) {
	all := []string{
		"CLAUDECODE",
		"CLAUDE_CODE_ENTRYPOINT",
		"CLAUDE_CODE_SESSION_ID",
		"T3CODE_THREAD_ID",
		"CODEX_COMPANION_SESSION_ID",
		"CODEX_THREAD_ID",
		"CODEX_TOOL_CALL_ID",
		"TEC_H_CHAT_ID",
		"CODEX_HOME",
		"CLAUDE_CONFIG_DIR",
	}
	clearAll := func(t *testing.T) {
		t.Helper()
		for _, k := range all {
			t.Setenv(k, "")
		}
	}

	clearAll(t)
	if InAgentSession() {
		t.Fatal("InAgentSession() = true with all markers empty, want false")
	}

	markers := []string{
		"CLAUDECODE",
		"CLAUDE_CODE_ENTRYPOINT",
		"CLAUDE_CODE_SESSION_ID",
		"T3CODE_THREAD_ID",
		"CODEX_COMPANION_SESSION_ID",
		// Unconfirmed until a live Codex check (Q-G2 A).
		"CODEX_THREAD_ID",
		"CODEX_TOOL_CALL_ID",
		"TEC_H_CHAT_ID", // an own chat: Guard refuses a stop from inside it too
	}
	for _, k := range markers {
		t.Run(k, func(t *testing.T) {
			clearAll(t)
			t.Setenv(k, "1")
			if !InAgentSession() {
				t.Errorf("%s set: InAgentSession() = false, want true", k)
			}
		})
	}

	for _, k := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR"} {
		t.Run("not_marker_"+k, func(t *testing.T) {
			clearAll(t)
			t.Setenv(k, "/tmp/custom")
			if InAgentSession() {
				t.Errorf("%s set alone: InAgentSession() = true, want false", k)
			}
		})
	}
}
