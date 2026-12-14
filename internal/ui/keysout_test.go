package ui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/keys"
)

func TestWriteKeysFormat(t *testing.T) {
	var b bytes.Buffer
	bind, ps := keys.Parse(strings.NewReader("agents.toggle = ctrl+t\nno.such = x\nsidebar.toggle = space\n"), Specs(Actions()), Reserved())
	code := WriteKeys(&b, bind, ps, keys.GhosttyKeys{})
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	want := len(Actions()) + len(Reserved()) + len(ps)
	if len(lines) != want {
		t.Fatalf("lines: got %d want %d", len(lines), want)
	}
	if code != 1 {
		t.Errorf("exit code with problems: %d", code)
	}
	var cmds int
	for _, l := range lines[:len(Actions())+len(Reserved())] {
		f := strings.Split(l, "\t")
		if len(f) != 5 {
			t.Fatalf("want 5 columns: %q", l)
		}
		if f[3] == "command" {
			cmds++
		}
		switch f[0] {
		case "agents.toggle":
			if f[2] != "ctrl+t" {
				t.Errorf("keys in effect: %q", f[2])
			}
		case "sidebar.toggle":
			if f[2] != "space" {
				t.Errorf("space: %q", f[2])
			}
		case "focus.next":
			if f[1] != "browse/any,typing/box" {
				t.Errorf("scopes: %q", f[1])
			}
		case "textarea.DeleteAfterCursor":
			if f[3] != "component" {
				t.Errorf("kind: %q", f[3])
			}
		}
	}
	if cmds != 70 { // worktree.new (R2.WT.U), slash.open (R2.SL.U), plus view.kit and the 3 control.* (R2.U), plus run.stop (R3.U), plus 33 plus order.menu, request.answer, the three view toggles, usage.open, ghostty.down, ghostty.place, keys.edit, keys.reset and view.full, plus guard.stop, plus the 3 marker actions (S3), plus view.spinner (S4), plus git-stats' 14; picker.*, request.toggle and focus.alt.* are "key"
		t.Errorf("command lines: %d", cmds)
	}
	if !strings.Contains(b.String(), "order.menu\tbrowse/chats,browse/agents,browse/stats\to\tcommand") {
		t.Errorf("no order.menu line: %q", b.String())
	}
	if !strings.Contains(b.String(), "problem\t2\tno.such") {
		t.Errorf("no problem line for the unknown action: %q", b.String())
	}
}

func TestWriteKeysCleanExitsZero(t *testing.T) {
	var b bytes.Buffer
	bind, ps := keys.Parse(strings.NewReader(""), Specs(Actions()), Reserved())
	if WriteKeys(&b, bind, ps, keys.GhosttyKeys{}) != 0 {
		t.Error("exit code")
	}
}

// What a 2 s deadline gives (empty facts, AltUnknown) prints every key and no Ghostty note.
func TestKeysOutGhosttyDeadline(t *testing.T) {
	var b bytes.Buffer
	bind, ps := keys.Parse(strings.NewReader("chat.new = alt+left\n"), Specs(Actions()), Reserved())
	WriteKeys(&b, bind, ps, keys.GhosttyKeys{})
	if strings.Contains(b.String(), "note\t") {
		t.Errorf("note without Ghostty facts:\n%s", b.String())
	}
	if n := strings.Count(b.String(), "\n"); n != len(Actions())+len(Reserved()) {
		t.Errorf("%d lines", n)
	}
}
