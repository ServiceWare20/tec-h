package ui

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Plan 3.3.a: one case per sender-table row (plan S3), with the label and token the row gives.
func TestSpeakerName(t *testing.T) {
	st := data.ThreadState{Thread: data.Thread{Provider: "claudeMax"}}
	u := func(by, src, text string) data.Message {
		return data.Message{Role: "user", By: by, Source: src, Text: text}
	}
	ag := func(src, kind, sender, label string) data.Message {
		return data.Message{Role: "user", By: "agent", Source: src, Kind: kind, Sender: sender, SenderLabel: label, Text: "x"}
	}
	mcp := ag("mcp", "", "", "")
	byT3c := mcp
	byT3c.ByT3c = true
	cases := []struct {
		row   string
		msg   data.Message
		label string
		c     lipgloss.TerminalColor
	}{
		{"1", data.Message{Role: "assistant", By: "agent", Source: "provider", Driver: "claudeAgent"}, "claudeMax", cSpkClaude},
		{"2", data.Message{Role: "assistant", By: "agent", Source: "server", Driver: "claudeAgent"}, "claudeMax", cSpkClaude},
		{"3", u("user", "web", "continue"), "you", cSpkYou},
		{"4", u("user", "mobile", "is it live?"), "you · phone", cSpkYou},
		{"5a", u("user", "server", "<command-name>/clear</command-name>\n<command-message>clear</command-message>"), "you · command", cSpkYou},
		{"5a message first", u("user", "server", "<command-message>review</command-message>\n<command-name>/review</command-name>"), "you · command", cSpkYou},
		{"5b", u("user", "server", "<bash-input> railway redeploy --yes</bash-input>"), "you · shell", cSpkYou},
		{"5c", u("user", "server", "[Request interrupted by user]"), "interrupted by you", cMuted},
		{"5c tool use", u("user", "server", "[Request interrupted by user for tool use]"), "interrupted by you", cMuted},
		{"5 task", u("user", "server", "<task-notification>done</task-notification>"), "tool output", cMuted},
		{"5 stdout", u("user", "server", "<local-command-stdout>ok</local-command-stdout>"), "tool output", cMuted},
		{"5 bash", u("user", "server", "<bash-stdout>ok</bash-stdout>"), "tool output", cMuted},
		{"5 env", u("user", "server", "<environment_context>x</environment_context>"), "tool output", cMuted},
		{"6", u("user", "server", "is it live?"), "you", cSpkYou},
		{"7a", ag("provider", "result", "", "qa-tester S4"), "result from qa-tester S4", cSpkParent},
		{"7a unknown child", ag("server", "result", "", ""), "result from a sub-agent", cSpkParent},
		{"7", ag("mcp", "notification", "", ""), "T3 notice", cMuted},
		{"8 found", ag("server", "completion", "", "design-checker S2.DC"), "result from design-checker S2.DC", cSpkParent},
		{"8 not found", ag("server", "completion", "", ""), "result from a sub-agent", cSpkParent},
		{"9", ag("mcp", "scheduled", "", ""), "scheduled task", cMuted},
		{"10", ag("provider", "workflow", "s1", "Reusable FAQ Component"), "workflow · Reusable FAQ Component", cSpkParent},
		{"workflowScript false", ag("provider", "", "s1", "Improve AI Extension UX"), "Improve AI Extension UX", cSpkParent},
		{"11 provider", ag("provider", "", "s1", "manager S0"), "manager S0", cSpkParent},
		{"11 mcp", ag("mcp", "", "s1", "Gull manager"), "Gull manager", cSpkParent},
		{"12", ag("provider", "", "", "Workflow · gull-section-colours"), "Workflow · gull-section-colours", cSpkParent},
		{"12 no parent", ag("provider", "", "", ""), "unknown sender", cSpkOther},
		{"13", ag("server", "", "", ""), "T3", cMuted},
		{"14a", byT3c, "you", cSpkYou},
		{"14", mcp, "via T3 CLI", cSpkOther},
		{"15 createdBy", data.Message{Role: "user", By: "robot", Source: "mcp"}, "unknown sender", cSpkOther},
		{"15 source", u("user", "desktop", "hi"), "unknown sender", cSpkOther},
	}
	you := map[string]bool{"3": true, "4": true, "5a": true, "5a message first": true, "5b": true, "6": true, "14a": true}
	for _, c := range cases {
		label, col := speaker(c.msg, st)
		if label != c.label || col != c.c {
			t.Errorf("row %s: got %q %v, want %q %v", c.row, label, col, c.label, c.c)
		}
		if strings.HasPrefix(label, "you") != you[c.row] {
			t.Errorf("row %s: %q; only rows 3, 4, 5a, 5b, 6 and 14a say you", c.row, label)
		}
	}
	// a pipeline agent chat names its assistant by role and Board ID
	st.AssistantLabel = "qa-tester 3.Q"
	if l, _ := speaker(cases[0].msg, st); l != "qa-tester 3.Q" {
		t.Errorf("pipeline assistant: %q", l)
	}
}

// 5a shows the command and its args, 5b the shell line, both without tags; 5c has no body.
func TestSpeakerBody(t *testing.T) {
	cases := []struct{ text, body string }{
		{"<command-name>/clear</command-name>\n<command-message>clear</command-message>\n<command-args></command-args>", "/clear"},
		{"<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args>opus</command-args>", "/model opus"},
		{"<command-message>review</command-message>\n<command-name>/review</command-name>", "/review"},
		{"<bash-input> railway redeploy --yes</bash-input>", "railway redeploy --yes"},
		{"is it live?", "is it live?"},
	}
	for _, c := range cases {
		m := data.Message{Role: "user", By: "user", Source: "server", Text: c.text}
		if b, ok := speakerBody(m); !ok || b != c.body {
			t.Errorf("%q: got %q %v, want %q", c.text, b, ok, c.body)
		}
	}
	if _, ok := speakerBody(data.Message{Role: "user", By: "user", Source: "server", Text: "[Request interrupted by user]"}); ok {
		t.Error("5c has a body line")
	}
	// the tags count only for the owner's own server-side lines
	m := data.Message{Role: "assistant", By: "agent", Source: "provider", Text: "<bash-input>x</bash-input>"}
	if b, _ := speakerBody(m); b != m.Text {
		t.Errorf("assistant text changed: %q", b)
	}
}

func TestSpeakerTokenByDriver(t *testing.T) {
	for drv, want := range map[string]lipgloss.TerminalColor{
		"claudeAgent": cSpkClaude, "codex": cSpkCodex, "antigravity": cSpkAnti, "pi": cSpkPi, "acpRegistry": cSpkCodex, "": cSpkCodex,
	} {
		m := data.Message{Role: "assistant", By: "agent", Source: "provider", Driver: drv}
		if _, c := speaker(m, data.ThreadState{Thread: data.Thread{Provider: "x"}}); c != want {
			t.Errorf("driver %q: %v, want %v", drv, c, want)
		}
	}
}

// An older remote tec-h sends no By and no time: never a guessed "you".
func TestSpeakerOldRemoteLabels(t *testing.T) {
	st := data.ThreadState{Thread: data.Thread{Provider: "claudeAgent"}, AssistantLabel: "qa-tester 3.Q"}
	if l, c := speaker(data.Message{Role: "user", Text: "continue"}, st); l != "unknown sender" || c != cSpkOther {
		t.Errorf("user: %q %v", l, c)
	}
	if l, _ := speaker(data.Message{Role: "assistant", Text: "ok"}, st); l != "claudeAgent" {
		t.Errorf("assistant: %q, want the provider id", l)
	}
}

// lum is WCAG relative luminance of #rrggbb.
func lum(t *testing.T, hex string) float64 {
	t.Helper()
	v, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	if err != nil || len(hex) != 7 {
		t.Fatalf("bad colour %q", hex)
	}
	ch := func(c uint64) float64 {
		x := float64(c) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(v>>16&255) + 0.7152*ch(v>>8&255) + 0.0722*ch(v&255)
}

func contrast(t *testing.T, a, b string) float64 {
	x, y := lum(t, a), lum(t, b)
	return (math.Max(x, y) + 0.05) / (math.Min(x, y) + 0.05)
}

// xterm256 is the sRGB value of an xterm 256-colour index 16-255.
func xterm256(t *testing.T, s string) string {
	n, err := strconv.Atoi(s)
	if err != nil || n < 16 || n > 255 {
		t.Fatalf("256 value %q outside 16-255", s)
	}
	if n >= 232 {
		g := 8 + 10*(n-232)
		return "#" + strings.Repeat(hex2(g), 3)
	}
	n -= 16
	lv := func(i int) int {
		if i == 0 {
			return 0
		}
		return 55 + 40*i
	}
	return "#" + hex2(lv(n/36)) + hex2(lv(n/6%6)) + hex2(lv(n%6))
}

func hex2(v int) string { return strconv.FormatInt(int64(0x100+v), 16)[1:] }

// Plan 3.3.a / 3.d: every speaker token reaches 4.5:1 on both grounds, truecolor and 256, computed here.
func TestSpeakerContrast(t *testing.T) {
	if len(speakerTokens) != 7 {
		t.Fatalf("%d speaker tokens, the design has 7", len(speakerTokens))
	}
	for name, c := range speakerTokens {
		for _, g := range []struct {
			ground string
			col    lipgloss.CompleteColor
		}{{"#282c34", c.Dark}, {"#fcfcfc", c.Light}} {
			if r := contrast(t, g.col.TrueColor, g.ground); r < 4.5 {
				t.Errorf("%s %s on %s: %.2f", name, g.col.TrueColor, g.ground, r)
			}
			if r := contrast(t, xterm256(t, g.col.ANSI256), g.ground); r < 4.5 {
				t.Errorf("%s 256 %s on %s: %.2f", name, g.col.ANSI256, g.ground, r)
			}
		}
	}
}

func plain(ls []string) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = ansi.Strip(l)
	}
	return out
}

func TestBoundaryLine(t *testing.T) {
	got := plain(ruleLines("you", cSpkYou, "15:04", 44))
	want := "── you · 15:04 " + strings.Repeat("─", 29)
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := plain(ruleLines("you", cSpkYou, "", 20)); got[0] != "── you "+strings.Repeat("─", 13) {
		t.Errorf("no time: %q", got)
	}
	now := time.Date(2026, 12, 10, 21, 0, 0, 0, time.Local)
	if s := whenText(time.Date(2026, 12, 10, 15, 4, 0, 0, time.Local), now); s != "15:04" {
		t.Errorf("today: %q", s)
	}
	if s := whenText(time.Date(2026, 1, 2, 15, 4, 0, 0, time.Local), now); s != "Jan 2 15:04" {
		t.Errorf("earlier day: %q", s)
	}
	if s := whenText(time.Time{}, now); s != "" {
		t.Errorf("no time: %q", s)
	}
}

// Owner R3 A: a label that does not fit wraps under itself; the time and 2 rule cells end the last line.
func TestBoundaryWrap(t *testing.T) {
	check := func(name string, ls []string, w int) {
		t.Helper()
		last := ls[len(ls)-1]
		if !regexp.MustCompile(` · 19:43 ─{2,}$`).MatchString(last) {
			t.Errorf("%s: last line %q does not end with the time and 2 rule cells", name, last)
		}
		for i, l := range ls {
			if rlen(l) != w {
				t.Errorf("%s: line %d is %d cells, want %d: %q", name, i, rlen(l), w, l)
			}
			if i > 0 && !strings.HasPrefix(l, "   ") {
				t.Errorf("%s: line %d not indented 3: %q", name, i, l)
			}
		}
	}
	one := plain(ruleLines("result from qa-tester S4", cSpkParent, "19:43", 44))
	if len(one) != 1 {
		t.Errorf("a label that fits takes %d lines", len(one))
	}
	check("fits", one, 44)
	two := plain(ruleLines("result from design-checker S2.DC", cSpkParent, "19:43", 44))
	if len(two) != 2 || !strings.HasPrefix(two[0], "── result from design-checker") {
		t.Errorf("two lines: %q", two)
	}
	check("design-checker", two, 44)
	long := strings.Repeat("abcdefghij", 6)
	ls := plain(ruleLines("result from "+long, cSpkParent, "19:43", 44))
	check("long word", ls, 44)
	all := strings.ReplaceAll(strings.Join(ls, ""), " ", "")
	if !strings.Contains(all, long) {
		t.Errorf("runes lost: %q", ls)
	}
	wide := "result from 設計チェッカー 設計チェッカー設計チェッカー設計チェッカー"
	ls = plain(ruleLines(wide, cSpkParent, "19:43", 44))
	check("wide", ls, 44)
	for _, l := range ls {
		if strings.ContainsRune(l, '�') {
			t.Errorf("split rune: %q", l)
		}
	}
	if got := strings.Count(strings.Join(ls, ""), "設"); got != 4 {
		t.Errorf("%d of 4 wide runes kept: %q", got, ls)
	}
}

// ---- transcript: rules, markers, older pages (plan 3.3.a) ----

func at(h, m int) time.Time { return time.Date(2026, 12, 9, h, m, 0, 0, time.Local) }

func youMsg(id string, when time.Time, text string) data.Message {
	return data.Message{ID: id, Role: "user", By: "user", Source: "web", At: when, Text: text}
}

func botMsg(id string, when time.Time, text string) data.Message {
	return data.Message{ID: id, Role: "assistant", By: "agent", Source: "provider", Driver: "claudeAgent", At: when, Text: text}
}

// s3BE shows chat t1 with these messages and markers; win (when set) replaces the window on each show.
func s3BE(msgs []data.Message, mks []data.Marker) *fakeBE {
	f := mac()
	f.show = func(id string, n int) (data.ThreadState, error) {
		th := thread("")
		th.ID, th.Status = id, "completed"
		return data.ThreadState{Thread: th, Messages: msgs, Markers: mks}, nil
	}
	return f
}

// page is n messages numbered from first, one minute apart from 09:00, alternating you and the assistant.
func page(first, n int) []data.Message {
	var out []data.Message
	for i := first; i < first+n; i++ {
		id, when := fmt.Sprintf("m%03d", i), at(9, 0).Add(time.Duration(i)*time.Minute)
		if i%2 == 0 {
			out = append(out, youMsg(id, when, fmt.Sprintf("question %03d", i)))
		} else {
			out = append(out, botMsg(id, when, fmt.Sprintf("answer %03d", i)))
		}
	}
	return out
}

func indexOf(ls []string, s string) int {
	for i, l := range ls {
		if strings.Contains(ansi.Strip(l), s) {
			return i
		}
	}
	return -1
}

// One rule per message, at the transcript's full width, with the message's time.
func TestBoundaryPerMessage(t *testing.T) {
	msgs := []data.Message{youMsg("a", at(15, 4), "hi"), botMsg("b", at(15, 5), "hello"), youMsg("c", time.Date(2026, 1, 2, 15, 4, 0, 0, time.Local), "old")}
	h := newHarness(t, 200, 50, Options{}, s3BE(msgs, nil))
	h.press("enter")
	w := h.m.vp.Width
	ls := h.m.transcriptLines(w)
	n := 0
	for _, l := range ls {
		if strings.HasPrefix(ansi.Strip(l), "── ") {
			n++
			if rlen(l) != w {
				t.Errorf("rule %d cells, want %d: %q", rlen(l), w, ansi.Strip(l))
			}
		}
	}
	if n != 3 {
		t.Errorf("%d rules for 3 messages:\n%s", n, strings.Join(plain(ls), "\n"))
	}
	for _, s := range []string{"── you · 15:04 ──", "── claudeAgent · 15:05 ──", "── you · Jan 2 15:04 ──"} {
		if indexOf(ls, s) < 0 {
			t.Errorf("no %q", s)
		}
	}
	if i := indexOf(ls, "hello"); i < 0 || !strings.HasPrefix(ansi.Strip(ls[i]), "  hello") {
		t.Errorf("body not indented 2")
	}
}

// Plan 3.3.a: an older remote tec-h's messages carry no By: no time, assistant = provider id, never "you", one note line.
func TestSpeakerOldRemote(t *testing.T) {
	fed := fed4()
	fed.show = func(id string, n int) (data.ThreadState, error) {
		return data.ThreadState{Thread: data.Thread{ID: id, Title: "Jitter sorter", Status: "completed", Provider: "claudeAgent", Model: "claude-opus-5-5"},
			Messages: []data.Message{{Role: "user", Text: "cut it"}, {Role: "assistant", Text: "done"}}}, nil
	}
	h := newHarness(t, 200, 50, Options{}, mac7(), fed)
	h.toDevboxProject()
	h.press("enter")
	ls := plain(h.m.transcriptLines(h.m.vp.Width))
	if indexOf(ls, "devbox runs an older tec-h, so senders, times and earlier messages are not shown. Install the new one there.") != 0 {
		t.Errorf("no note on the first line:\n%s", strings.Join(ls, "\n"))
	}
	if indexOf(ls, "── unknown sender ──") < 0 || indexOf(ls, "── claudeAgent ──") < 0 || indexOf(ls, "── you") >= 0 {
		t.Errorf("labels:\n%s", strings.Join(ls, "\n"))
	}
	h.press("g")
	if fed.count("older") != 0 {
		t.Error("asked an older tec-h for earlier messages")
	}
}

func agentMk(when time.Time, id, label, status string) data.Marker {
	return data.Marker{At: when, Kind: "agent", ThreadID: id, Label: label, Title: label + " title", Provider: "claudeMax", Model: "claude-opus-5-5", Status: status}
}

func TestMarkersInOrder(t *testing.T) {
	msgs := []data.Message{youMsg("a", at(10, 0), "first"), botMsg("b", at(10, 10), "second"), youMsg("c", at(10, 20), "third")}
	mks := []data.Marker{
		agentMk(at(10, 5), "c1", "engineer S3", "running"),
		{At: at(10, 15), Kind: "run", Status: "failed", Reason: "Provider error: overloaded", Duration: 2 * time.Minute},
		agentMk(at(10, 25), "c2", "", "waiting"),
	}
	h := newHarness(t, 200, 50, Options{}, s3BE(msgs, mks))
	h.press("enter")
	ls := h.m.transcriptLines(h.m.vp.Width)
	order := []string{"  first", "▸ engineer S3 started · claudeMax · opus-5-5 · ● running", "  second",
		"▸ run ended after 2m · ✕ failed · Provider error: overloaded", "  third", "▸  title started · claudeMax · opus-5-5 · ◆ waiting"}
	last := -1
	for _, s := range order {
		i := indexOf(ls, s)
		if i <= last {
			t.Fatalf("%q at %d, after %d:\n%s", s, i, last, strings.Join(plain(ls), "\n"))
		}
		last = i
	}
}

// Plan 3.3.a: ] and [ select markers and scroll them into view; enter on an agent marker opens it read only; on a run marker nothing.
func TestMarkerNav(t *testing.T) {
	msgs := page(0, 50)
	mks := []data.Marker{
		agentMk(at(9, 1).Add(30*time.Second), "c1", "designer S3.D", "running"),
		{At: at(9, 2).Add(30 * time.Second), Kind: "run", Status: "completed", Duration: 3 * time.Minute},
	}
	f := s3BE(msgs, mks)
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc")
	if h.m.focus != pTranscript || !h.m.vp.AtBottom() {
		t.Fatalf("focus %v, at bottom %v", h.m.focus, h.m.vp.AtBottom())
	}
	inView := func(s string) {
		t.Helper()
		if !strings.Contains(ansi.Strip(h.m.vp.View()), s) {
			t.Errorf("%q not in view:\n%s", s, ansi.Strip(h.m.vp.View()))
		}
	}
	h.press(")") // nothing at or below the top of the view
	if h.m.mkSel != "" {
		t.Errorf(") selected %q with no marker below", h.m.mkSel)
	}
	h.press("(")
	inView("▸ run ended after 3m")
	h.mustNot("open agent")
	h.press("enter")
	if h.m.chat.id != "t1" {
		t.Fatal("enter on a run marker opened a chat")
	}
	h.press("(")
	inView("▸ designer S3.D started")
	h.mustHave("open agent")
	if !strings.Contains(strings.Join(h.m.transcriptLines(h.m.vp.Width), "\n"), sSel.Render(padR("▸ designer S3.D started · claudeMax · opus-5-5 · ● running", h.m.vp.Width))) {
		t.Error("the selected marker is not painted primary")
	}
	h.press(")")
	inView("▸ run ended after 3m")
	h.press("(", "j")
	if h.m.mkSel != "" {
		t.Error("j kept the selection")
	}
	h.press("G", "(", "(", "enter") // from the bottom: the run marker, then the agent
	if c := h.m.chat; c.id != "c1" || !c.readOnly || h.m.parent == nil {
		t.Fatalf("enter opened %q read-only %v", c.id, c.readOnly)
	}
}

// QA S3 r1 #1: esc from an agent opened from a marker returns to the transcript, the marker still in view; with the
// tree on screen (agent pane, narrow) it still returns to the tree.
func TestMarkerOpenBack(t *testing.T) {
	mks := []data.Marker{agentMk(at(9, 1).Add(30*time.Second), "c1", "designer S3.D", "running")}
	h := newHarness(t, 200, 50, Options{}, s3BE(page(0, 50), mks))
	h.press("enter", "esc", "(")
	y := h.m.vp.YOffset
	h.press("enter", "esc")
	if h.m.chat.id != "t1" || h.m.focus != pTranscript {
		t.Fatalf("after esc: chat %q focus %v, want t1 and the transcript (pane open %v)", h.m.chat.id, h.m.focus, h.m.paneOpen)
	}
	if h.m.vp.YOffset != y || !strings.Contains(ansi.Strip(h.m.vp.View()), "▸ designer S3.D started") {
		t.Errorf("offset %d, was %d:\n%s", h.m.vp.YOffset, y, ansi.Strip(h.m.vp.View()))
	}
	f := mac()
	f.tree = sampleTree()
	h = newHarness(t, 80, 24, Options{}, f)
	h.press("enter", "esc", "a", "enter", "esc")
	if h.m.focus != pAgents || !h.m.treeOnly() {
		t.Errorf("from the narrow tree: focus %v, tree shown %v", h.m.focus, h.m.treeOnly())
	}
}

// QA S3 r1 #2: a --read-only pane's key row names the marker keys too.
func TestReadOnlyKeyRowMarkers(t *testing.T) {
	mks := []data.Marker{agentMk(at(9, 1).Add(30*time.Second), "c1", "designer S3.D", "running")}
	h := newHarness(t, 200, 50, Options{OpenID: "t1", OpenReadOnly: true}, s3BE(page(0, 4), mks))
	h.mustHave(")/( markers")
	h.mustNot("open agent")
	h.press(")")
	h.mustHave("enter open agent")
}

// Plan 3.3.a: g or scrolling above the first line loads a page; the line under the loading line stays in place.
func TestOlderKeepsPosition(t *testing.T) {
	f := s3BE(page(100, 50), nil)
	f.older = func(before data.Message, n int) ([]data.Message, bool, error) {
		var first int
		fmt.Sscanf(before.ID, "m%d", &first)
		from := max(0, first-n)
		return page(from, first-from), from > 0, nil
	}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc")
	row := func(i int) string { return ansi.Strip(strings.Split(h.m.vp.View(), "\n")[i]) }
	h.press("k")
	if f.count("older") != 0 {
		t.Fatal("k below the top loaded a page")
	}
	h.m.vp.GotoTop()
	h.press("k") // above the first line
	if f.count("older") != 1 {
		t.Fatalf("k at the top made %d older calls", f.count("older"))
	}
	if got := row(1); !strings.HasPrefix(got, "── you · 10:40") {
		t.Errorf("row 1 is %q, want the rule of m100 (10:40), as under the loading line", got)
	}
	h.press("g") // the next page
	if f.count("older") != 2 {
		t.Fatalf("g made %d older calls", f.count("older"))
	}
	if got := row(1); !strings.HasPrefix(got, "── you · 09:50") {
		t.Errorf("row 1 is %q, want the rule of m050 (09:50)", got)
	}
}

func TestOlderLoadingAndStart(t *testing.T) {
	f := s3BE(page(20, 50), nil)
	f.olderGate = make(chan struct{})
	f.older = func(before data.Message, n int) ([]data.Message, bool, error) { return page(0, 20), false, nil }
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "g")
	if !strings.Contains(ansi.Strip(h.m.vp.View()), "Loading earlier messages…") {
		t.Fatalf("no loading line:\n%s", ansi.Strip(h.m.vp.View()))
	}
	if h.spins == 0 {
		t.Error("the loading spinner does not turn")
	}
	close(f.olderGate)
	h.settle()
	h.press("g")
	ls := plain(h.m.transcriptLines(h.m.vp.Width))
	if ls[0] != padR("Start of chat", h.m.vp.Width) || indexOf(ls, "question 000") < 0 {
		t.Errorf("after the last page:\n%s", strings.Join(ls[:5], "\n"))
	}
	if f.count("older") != 1 {
		t.Errorf("%d older calls; the start was known", f.count("older"))
	}
	// a chat shorter than one window starts at its first message: nothing to ask
	g := s3BE(page(0, 3), nil)
	h = newHarness(t, 200, 50, Options{}, g)
	h.press("enter", "esc", "g")
	if g.count("older") != 0 || !h.has("Start of chat") {
		t.Errorf("short chat: %d older calls", g.count("older"))
	}
}

func TestOlderFails(t *testing.T) {
	f := s3BE(page(20, 50), nil)
	f.older = func(before data.Message, n int) ([]data.Message, bool, error) {
		return nil, false, errors.New("ssh: connect to host devbox port 22: Operation timed out")
	}
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "g")
	for _, s := range []string{"Could not load earlier messages.", "this Mac answered: ssh: connect to host devbox port 22: Operation timed out", "Scroll up or press g to try again."} {
		h.mustHave(s)
	}
	h.mustHave("question 020")
	f.older = func(before data.Message, n int) ([]data.Message, bool, error) { return nil, false, data.ErrOldRemote }
	h.press("g")
	h.mustHave("this Mac runs an older tec-h, so senders, times and earlier messages are not shown. Install the new one there.")
}

// Plan 3.3.a: a poll replaces only the newest window; the loaded pages and a message that left the window stay.
func TestPollKeepsOlder(t *testing.T) {
	win := page(20, 50)
	f := s3BE(nil, nil)
	f.show = func(id string, n int) (data.ThreadState, error) {
		return data.ThreadState{Thread: data.Thread{ID: id, Title: "T", Status: "completed", Provider: "claudeAgent"}, Messages: win}, nil
	}
	f.older = func(before data.Message, n int) ([]data.Message, bool, error) { return page(0, 20), false, nil }
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "g")
	win = page(21, 50) // m070 arrives; m020 leaves the window
	h.tick(tkChat)
	ls := plain(h.m.transcriptLines(h.m.vp.Width))
	for i := 0; i <= 70; i++ {
		s := fmt.Sprintf("%03d", i)
		n := 0
		for _, l := range ls {
			if strings.HasSuffix(strings.TrimSpace(l), s) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("message %s shown %d times", s, n)
		}
	}
	// a chat of exactly one window: older finds nothing, then a new message must not push the first one out under "Start of chat"
	win = page(0, 50)
	f.older = func(before data.Message, n int) ([]data.Message, bool, error) { return nil, false, nil }
	h = newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "g")
	win = page(1, 50)
	h.tick(tkChat)
	if ls := plain(h.m.transcriptLines(h.m.vp.Width)); indexOf(ls, "Start of chat") != 0 || indexOf(ls, "question 000") < 0 {
		t.Errorf("first message lost under Start of chat:\n%s", strings.Join(ls[:4], "\n"))
	}
}

// R3-8: the sent-list notes flash once: on send, on start and from show.
func TestSentNotes(t *testing.T) {
	const note = "tec-h could not note this message as yours; it may show as \"via T3 CLI\"."
	cur := &data.ThreadState{Thread: data.Thread{ID: "t1", Title: "T", Status: "completed", Provider: "p"}}
	h, _ := sendScenario(t, cur, data.SendResult{RunID: "r2", Delivery: "started", Note: note})
	h.sendText("hi")
	if h.m.statusMsg != note {
		t.Errorf("send note: %q", h.m.statusMsg)
	}
	const sent = "tec-h's list of messages you sent could not be read and starts again; older ones may show as \"via T3 CLI\"."
	cur.SentNote = sent
	h.tick(tkChat)
	if h.m.statusMsg != sent {
		t.Errorf("show note: %q", h.m.statusMsg)
	}
	h.m.statusMsg = ""
	h.tick(tkChat)
	if h.m.statusMsg == sent {
		t.Error("the show note flashed twice")
	}
	f := mac()
	f.startNote = note
	h = newHarness(t, 200, 50, Options{}, f)
	h.press("n")
	h.sendText("start it")
	if h.m.statusMsg != note {
		t.Errorf("start note: %q", h.m.statusMsg)
	}
}

// ---- goldens: the 3.1.c frames at 80×24 and 200×50 ----

// senderMsgs is one message per sender-table row, in plan order, from 16:00 one minute apart (today).
func senderMsgs() []data.Message {
	u := func(src, text string) data.Message {
		return data.Message{Role: "user", By: "user", Source: src, Text: text}
	}
	ag := func(src, kind, sender, label, text string) data.Message {
		return data.Message{Role: "user", By: "agent", Source: src, Kind: kind, Sender: sender, SenderLabel: label, Text: text}
	}
	t14a := ag("mcp", "", "", "", "eta")
	t14a.ByT3c = true
	ms := []data.Message{
		{Role: "assistant", By: "agent", Source: "provider", Driver: "claudeAgent", Text: "Build passes. Now the e2e widget spec, desktop and mobile."},
		{Role: "assistant", By: "agent", Source: "server", Driver: "claudeAgent", Text: "Partly. Both are close."},
		u("web", "continue"),
		u("mobile", "Another bug in CV creation: it put in all of my skills."),
		u("server", "<command-name>/clear</command-name>\n<command-message>clear</command-message>\n<command-args></command-args>"),
		u("server", "<bash-input> railway redeploy --service gull-core-api --yes</bash-input>"),
		u("server", "[Request interrupted by user]"),
		u("server", "<task-notification>"),
		u("server", "I liked the initiative of the last one."),
		ag("provider", "result", "", "qa-tester S4", "Agent terminated early due to an API error."),
		ag("mcp", "notification", "", "", "Background command completed (exit code 0)"),
		ag("server", "completion", "", "Recheck Adastrion model picker plan", "Verdict: APPROVED (round 2)."),
		ag("mcp", "scheduled", "", "", "Run the job-levels skill."),
		ag("provider", "workflow", "s1", "Reusable FAQ Component and Page Colors", "export const meta = {}"),
		ag("provider", "", "s1", "Improve AI Extension UX and Design", "Board ID: 3.Q   Model: opus, qa-tester"),
		ag("provider", "", "", "Workflow · gull-section-colours-round-2", "Board ID: 4.sitepages"),
		ag("server", "", "", "", "Continue where you left off."),
		t14a,
		ag("mcp", "", "", "", "Use the bash tool to run: python3 -c \"import time\""),
		{Role: "user", By: "robot", Source: "mcp", Text: "A message whose createdBy tec-h does not know."},
	}
	for i := range ms {
		ms[i].ID, ms[i].At = fmt.Sprintf("s%02d", i), at(16, i)
	}
	return ms
}

func markerChat() ([]data.Message, []data.Marker) {
	msgs := []data.Message{
		youMsg("a", at(16, 0), "Start the design check and QA."),
		botMsg("b", at(16, 10), "Both are started."),
		{ID: "c", Role: "user", By: "agent", Source: "server", Kind: "completion", SenderLabel: "design-checker S2.DC", At: at(16, 20), Text: "Verdict: APPROVED."},
		botMsg("d", at(16, 30), "QA failed on the rate limit; I will rerun it."),
	}
	mks := []data.Marker{
		agentMk(at(16, 5), "c1", "design-checker S2.DC", "completed"),
		agentMk(at(16, 6), "c2", "qa-tester S4", "failed"),
		agentMk(at(16, 7), "c3", "designer S3.D", "running"),
		agentMk(at(16, 8), "c4", "", "waiting"),
		agentMk(at(16, 9), "c5", "qa-tester S5", "cancelled"),
		{At: at(16, 15), Kind: "run", Status: "completed", Duration: 2 * time.Minute},
		{At: at(16, 25), Kind: "run", Status: "failed", Duration: 40 * time.Second, Reason: "Provider error: Claude API returned 529 Overloaded."},
		{At: at(16, 35), Kind: "run", Status: "interrupted", Duration: 25 * time.Minute},
	}
	mks[3].Title = "Ask about tree glyphs"
	return msgs, mks
}

func TestS3Goldens(t *testing.T) {
	chat := func(msgs []data.Message, mks []data.Marker, edit func(*fakeBE), keys ...string) func(t *testing.T, w, h int) *harness {
		return func(t *testing.T, w, h int) *harness {
			f := s3BE(msgs, mks)
			if edit != nil {
				edit(f)
			}
			hn := newHarness(t, w, h, Options{}, f)
			hn.press("enter", "esc")
			hn.press(keys...)
			return hn
		}
	}
	mmsgs, mks := markerChat()
	prov := []data.Message{botMsg("p1", at(16, 29), "The second review passed."), botMsg("p2", at(16, 30), "Checked the clash table: 0 conflicts."),
		botMsg("p3", at(16, 31), "Summary written."), botMsg("p4", at(16, 32), "Plan loaded.")}
	for i, d := range []string{"codex", "antigravity", "pi", "acpRegistry"} {
		prov[i].Driver = d
	}
	older := func(f *fakeBE) {
		f.older = func(before data.Message, n int) ([]data.Message, bool, error) { return page(0, 20), false, nil }
	}
	frames := []struct {
		name string
		make func(t *testing.T, w, h int) *harness
	}{
		{"s3-senders-top", chat(senderMsgs(), nil, nil, "g")},
		{"s3-senders-end", chat(senderMsgs(), nil, nil)},
		{"s3-providers", chat(prov, nil, nil)},
		{"s3-agent-chat", chat(page(0, 4), nil, func(f *fakeBE) {
			show := f.show
			f.show = func(id string, n int) (data.ThreadState, error) {
				st, err := show(id, n)
				st.AssistantLabel = "qa-tester 3.Q"
				return st, err
			}
		})},
		{"s3-markers", chat(mmsgs, mks, nil, "g")},
		{"s3-runs", chat(mmsgs, mks, nil)},
		{"s3-selected", chat(mmsgs, mks, nil, "g", ")", ")")},
		{"s3-loading", func(t *testing.T, w, h int) *harness {
			f := s3BE(page(20, 50), nil)
			f.olderGate = make(chan struct{})
			t.Cleanup(func() { close(f.olderGate) })
			hn := newHarness(t, w, h, Options{}, f)
			hn.press("enter", "esc", "g")
			return hn
		}},
		{"s3-start", chat(page(20, 50), nil, older, "g", "g")},
		{"s3-older-error", chat(page(20, 50), nil, func(f *fakeBE) {
			f.older = func(before data.Message, n int) ([]data.Message, bool, error) {
				return nil, false, errors.New("ssh: connect to host devbox port 22: Operation timed out")
			}
		}, "g")},
		{"s3-old-remote", func(t *testing.T, w, h int) *harness {
			fed := fed4()
			fed.show = func(id string, n int) (data.ThreadState, error) {
				return data.ThreadState{Thread: data.Thread{ID: id, Title: "Jitter sorter", Status: "completed", Provider: "claudeAgent", Model: "claude-opus-5-5"},
					Messages: []data.Message{{Role: "user", Text: "cut the puzzle into 24 pieces"}, {Role: "assistant", Text: "Done: 24 pieces."}}}, nil
			}
			hn := newHarness(t, w, h, Options{}, mac7(), fed)
			hn.toDevboxProject()
			hn.press("enter", "esc")
			return hn
		}},
		{"s3-dates", chat([]data.Message{youMsg("y", time.Date(2026, 12, 8, 23, 59, 0, 0, time.Local), "still up"), youMsg("z", at(0, 1), "eta")}, nil, nil)},
	}
	for _, fr := range frames {
		for _, sz := range [][2]int{{80, 24}, {200, 50}} {
			name := fmt.Sprintf("%s-%d", fr.name, sz[0])
			t.Run(name, func(t *testing.T) {
				v := fr.make(t, sz[0], sz[1]).view()
				assertGrid(t, name, v, sz[0], sz[1])
				if bad := foreignGlyphs(v, ""); len(bad) > 0 {
					t.Errorf("glyphs outside DESIGN.md section 5: %q", string(bad))
				}
				golden(t, name, v)
			})
		}
	}
}
