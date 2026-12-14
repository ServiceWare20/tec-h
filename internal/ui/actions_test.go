package ui

import (
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/keys"
)

func designLines(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("../../DESIGN.md")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(b), "\n")
}

var tick = regexp.MustCompile("`([^`]*)`")

func ticks(s string) []string {
	var out []string
	for _, m := range tick.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

func cells(line string) []string {
	parts := strings.Split(strings.Trim(line, "| "), "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func TestActionsEqualDesignTable(t *testing.T) {
	lines := designLines(t)
	start := -1
	for i, l := range lines {
		if l == "**Actions**" {
			start = i
		}
	}
	if start < 0 {
		t.Fatal("no Actions table in DESIGN.md")
	}
	var want []Action
	for _, l := range lines[start+1:] {
		if strings.HasPrefix(l, "**Reserved") {
			break
		}
		c := cells(l)
		if !strings.HasPrefix(l, "| `") || len(c) < 6 {
			continue
		}
		var sc []keys.Scope
		for _, s := range strings.Split(c[2], ",") {
			sc = append(sc, parseScope(strings.TrimSpace(s)))
		}
		ks := ticks(c[1])
		switch c[1] {
		case "`1`-`9`": // the design writes picker.favorite's nine keys as a range
			ks = strings.Split("1 2 3 4 5 6 7 8 9", " ")
		case "`space`": // the key Bubble Tea delivers as " " (plan 4.3)
			ks = []string{" "}
		}
		want = append(want, Action{ID: ticks(c[0])[0], Default: ks, Scopes: sc, Group: c[3], Desc: c[4], Command: c[5] == "yes"})
	}
	got := Actions()
	if len(got) != len(want) || len(got) != 98 { // worktree.new, branch.next and worktree.remove (R2.WT.U), plus the 5 slash.* (R2.SL.U), plus kit.modes and kit.account (tec-h R2.U.F1), plus view.full (chat-readability S2), plus guard.stop (tec-h R1.S2), plus the 3 marker actions (S3), plus view.spinner (S4), plus git-stats' 14, plus run.stop (tec-h R3.U), plus view.kit, kit.fallback and the 3 control.* (tec-h R2.U)
		t.Fatalf("actions: got %d, design has %d (want 98)", len(got), len(want))
	}
	ids := map[string]bool{}
	for i, g := range got {
		if ids[g.ID] {
			t.Errorf("duplicate id %s", g.ID)
		}
		ids[g.ID] = true
		w := want[i]
		w.Fixed = g.Fixed
		if g.ID != w.ID || !reflect.DeepEqual(g.Default, w.Default) || !reflect.DeepEqual(scopeStrings(g.Scopes), scopeStrings(w.Scopes)) ||
			g.Group != w.Group || g.Desc != strings.TrimSuffix(w.Desc, " (cannot be rebound)") && g.Desc != w.Desc || g.Command != w.Command {
			t.Errorf("row %d differs:\n got  %+v\n want %+v", i, g, w)
		}
		for _, k := range g.Default {
			if !keys.ValidKey(k) {
				t.Errorf("%s: default key %q is not valid", g.ID, k)
			}
		}
	}
}

func parseScope(s string) keys.Scope {
	m, p, _ := strings.Cut(s, "/")
	return keys.Scope{Mode: keys.Mode(m), Panel: keys.Panel(p)}
}

func TestReservedEqualDesignTables(t *testing.T) {
	lines := designLines(t)
	type row struct{ name, keys, scopes string }
	var want []row
	var scopes string
	in := false
	for _, l := range lines {
		if strings.HasPrefix(l, "**Reserved keys**") {
			in = true
			continue
		}
		if strings.HasPrefix(l, "**Component KeyMap edits**") {
			break
		}
		if !in {
			continue
		}
		if strings.HasPrefix(l, "**") {
			i := strings.LastIndex(l, "(")
			scopes, _, _ = strings.Cut(strings.Trim(l[i:], "()*"), ";") // "; chats and agents added in ..." is a note
			continue
		}
		c := cells(l)
		if strings.HasPrefix(l, "| `") && len(c) >= 2 {
			var kk []string
			for _, k := range ticks(c[1]) {
				if k == "space" {
					k = " "
				}
				kk = append(kk, k)
			}
			want = append(want, row{ticks(c[0])[0], strings.Join(kk, "|"), scopes})
		}
	}
	got := Reserved()
	if len(got) != 58 || len(want) != 58 {
		t.Fatalf("reserved: got %d, design %d, want 58", len(got), len(want))
	}
	key := func(r row) string { return r.scopes + " " + r.name + " " + r.keys }
	var a, b []string
	for _, g := range got {
		a = append(a, strings.Join(scopeStrings(g.Scopes), ", ")+" "+g.Name+" "+strings.Join(g.Keys, "|"))
		if !regexp.MustCompile(`^(list|viewport|textinput|textarea)\.[A-Z][A-Za-z]+$`).MatchString(g.Name) {
			t.Errorf("bad name %s", g.Name)
		}
	}
	for _, w := range want {
		b = append(b, key(w))
	}
	sort.Strings(a)
	sort.Strings(b)
	if !reflect.DeepEqual(a, b) {
		for i := range a {
			if i < len(b) && a[i] != b[i] {
				t.Fatalf("first difference:\n got  %s\n want %s", a[i], b[i])
			}
		}
		t.Fatal("reserved tables differ")
	}
	found := false
	for _, g := range got {
		found = found || g.Name == "textarea.DeleteAfterCursor"
	}
	if !found {
		t.Error("textarea.DeleteAfterCursor missing")
	}
}

func TestDefaultsHaveNoProblems(t *testing.T) {
	b, ps := keys.Parse(strings.NewReader(""), Specs(Actions()), Reserved())
	if len(ps) != 0 {
		t.Fatalf("problems with an empty keys file: %+v", ps)
	}
	if len(b) != 98 { // the 3 worktree actions (R2.WT.U), plus the 5 slash.* (R2.SL.U), plus kit.modes and kit.account (R2.U.F1), R2.U's 5 (view.kit, kit.fallback, control.fallback, control.rules, control.modes), plus run.stop (tec-h R3.U), plus 47, plus request.answer, request.toggle and the three view toggles (S0.U), plus focus.alt.1-5, usage.open, ghostty.down and ghostty.place (S3), plus keys.edit and keys.reset (chat-readability S1), plus view.full (chat-readability S2), plus guard.stop (tec-h R1.S2), plus marker.next, marker.prev and marker.open (chat-readability S3), plus view.spinner (S4), plus git-stats' 14
		t.Errorf("bindings: %d", len(b))
	}
}

func TestRemovedKeysStayDead(t *testing.T) {
	c := componentKeyMaps()
	for name, b := range map[string]interface{ Enabled() bool }{
		"list quit":    c.List.Quit,
		"force quit":   c.List.ForceQuit,
		"show help":    c.List.ShowFullHelp,
		"close help":   c.List.CloseFullHelp,
		"clear":        c.List.ClearFilter,
		"agents clear": c.Agents.ClearFilter,
		"palette acc":  c.Palette.AcceptWhileFiltering,
		"palette can":  c.Palette.CancelWhileFiltering,
		"suggest":      c.Input.AcceptSuggestion,
	} {
		if b.Enabled() {
			t.Errorf("%s still enabled", name)
		}
	}
}
