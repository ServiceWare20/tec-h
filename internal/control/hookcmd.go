package control

import "strings"

// HookMode says what a hook entry does when the tec-h hook itself fails (plan G.1.5).
type HookMode int

const (
	// FailClosed: only exit 0 passes; any failure blocks with "Guard rules hook failed" (own-runner pre-tool).
	FailClosed HookMode = iota
	// FailClosedIfRules: a failure blocks only in a project with .tec-h/rules.json (T3 chats' user-level pre-tool).
	FailClosedIfRules
	// FailOpen: a failure exits 1, which never blocks (modes, alerts).
	FailOpen
)

// HookCommand is the one builder of hook command lines (R2.W and R2.P call it): `bin hook verb args…`
// with every value POSIX single-quoted, wrapped for mode.
func HookCommand(bin, verb string, mode HookMode, args ...string) string {
	q := []string{shellQuote(bin), "hook", shellQuote(verb)}
	for _, a := range args {
		q = append(q, shellQuote(a))
	}
	cmd := strings.Join(q, " ")
	const failed = `; rc=$?; [ "$rc" -eq 0 ] && exit 0; echo "Guard rules hook failed (exit $rc)" >&2; `
	switch mode {
	case FailClosed:
		return cmd + failed + "exit 2"
	case FailClosedIfRules:
		return cmd + failed + `[ -e "${CLAUDE_PROJECT_DIR:-$PWD}/.tec-h/rules.json" ] && exit 2; exit 0`
	default:
		return cmd + ` || { echo "tec-h hook ` + verb + ` failed" >&2; exit 1; }`
	}
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
