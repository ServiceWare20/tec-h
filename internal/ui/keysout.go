package ui

import (
	"fmt"
	"io"
	"strings"

	"github.com/ServiceWare20/tec-h/internal/keys"
)

// WriteKeys prints `tec-h keys`: one line per action, one per reserved binding, a note for each key in effect
// that Ghostty takes before tec-h (help shows the same), then the keys-file problems.
// It returns the exit code: 1 when there are problems.
func WriteKeys(w io.Writer, b keys.Bindings, ps []keys.Problem, g keys.GhosttyKeys) int {
	scopes := func(ss []keys.Scope) string { return strings.Join(scopeStrings(ss), ",") }
	for _, a := range actions {
		ks, ok := b[a.ID]
		if !ok {
			ks = a.Default
		}
		kind := "key"
		if a.Command {
			kind = "command"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", a.ID, scopes(a.Scopes), strings.Join(keyLabels(ks), ","), kind, a.Desc)
	}
	for _, r := range reservedDefs() {
		fmt.Fprintf(w, "%s\t%s\t%s\tcomponent\t%s\n", r.Name, scopes(r.Scopes), strings.Join(keyLabels(r.Keys), ","), r.Desc)
	}
	for _, a := range actions {
		ks, ok := b[a.ID]
		if !ok {
			ks = a.Default
		}
		for _, n := range ghosttyNotes(g, ks) {
			fmt.Fprintf(w, "note\t%s\t%s\n", a.ID, n)
		}
	}
	for _, p := range ps {
		line := "-"
		if p.Line > 0 {
			line = fmt.Sprint(p.Line)
		}
		fmt.Fprintf(w, "problem\t%s\t%s\n", line, p.Text)
	}
	if len(ps) > 0 {
		return 1
	}
	return 0
}

func scopeStrings(ss []keys.Scope) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.String()
	}
	return out
}
