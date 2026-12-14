package control

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

var usageNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// tokensSh runs the copied context-saver tokens.sh on one transcript and returns its calls, input sum and output sum.
func tokensSh(t *testing.T, path string) (calls int, in, out int64) {
	t.Helper()
	for _, c := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(c); err != nil {
			t.Fatalf("C3 needs %s on PATH: %v", c, err)
		}
	}
	b, err := exec.Command("bash", "testdata/usage/tokens.sh", path).Output()
	if err != nil {
		t.Fatalf("tokens.sh %s: %v", path, err)
	}
	f := strings.Split(strings.TrimSpace(string(b)), "\t")
	if len(f) != 6 {
		t.Fatalf("tokens.sh %s: %q", path, b)
	}
	calls, _ = strconv.Atoi(f[2])
	in, _ = strconv.ParseInt(f[3], 10, 64)
	out, _ = strconv.ParseInt(f[5], 10, 64)
	return calls, in, out
}

// C3: the meter equals tokens.sh exactly. turn.jsonl is the last turn of turns.jsonl, cut at its prompt, so
// tokens.sh on it is that turn's numbers. The fixtures hold streamed duplicates (msg_a, msg_c: last record wins),
// a null id (grouped by uuid), a null usage, a null input_tokens, a missing cache field and a non-assistant usage.
// The turn boundary: a usage record right before the last prompt (msg_p, not in the turn) and an isMeta user line
// mid-turn followed by usage (u9m, a skill body: not a new turn).
func TestUsageMeterEqualsTokensSh(t *testing.T) {
	_, turnIn, turnOut := tokensSh(t, "testdata/usage/turn.jsonl")
	calls, in, out := tokensSh(t, "testdata/usage/turns.jsonl")
	if turnIn != 553 || turnOut != 23 || calls != 6 || in != 1225 || out != 74 {
		t.Fatalf("fixture numbers moved: turn %d/%d, all %d calls %d/%d", turnIn, turnOut, calls, in, out)
	}
	m := ReadMeter("testdata/usage/turns.jsonl")
	if want := (Meter{Measured: true, TurnIn: turnIn, TurnOut: turnOut, In: in, Out: out, Calls: calls}); m != want {
		t.Fatalf("meter %+v, want %+v", m, want)
	}
	one := ReadMeter("testdata/usage/turn.jsonl")
	if want := (Meter{Measured: true, TurnIn: turnIn, TurnOut: turnOut, In: turnIn, Out: turnOut, Calls: 3}); one != want {
		t.Fatalf("one-turn meter %+v, want %+v", one, want)
	}
}

// A reader error or a transcript with no usage record is "not measured", never 0.
func TestUsageMeterNotMeasured(t *testing.T) {
	d := t.TempDir()
	good, _ := os.ReadFile("testdata/usage/turn.jsonl")
	files := map[string]string{
		"broken.jsonl":  "{\"type\":\"user\"\n" + string(good),
		"codex.jsonl":   `{"type":"response_item","payload":{"type":"message"}}` + "\n",
		"empty.jsonl":   "",
		"partial.jsonl": string(good) + `{"type":"assistant","message":{"id":"msg_z","usage":{"output_tokens":5`,
	}
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(d, n), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := NotMeasured()
	for _, n := range []string{"missing.jsonl", "broken.jsonl", "codex.jsonl", "empty.jsonl"} {
		m := ReadMeter(filepath.Join(d, n))
		if m.Measured || m.Why == "" || m.In != 0 || m.TurnIn != 0 {
			t.Errorf("%s: %+v, want not measured with a reason", n, m)
		}
	}
	if got := NotMeasured() - before; got != 4 {
		t.Errorf("not-measured count rose by %d, want 4", got)
	}
	// A line still being written (no newline yet) is not read; the rest is.
	if m := ReadMeter(filepath.Join(d, "partial.jsonl")); !m.Measured || m.In != 553 || m.Out != 23 {
		t.Errorf("partial last line: %+v", m)
	}
}

// qa-R2-K-r1 #4: Claude's interrupt record ends a turn; it does not start one, so the turn keeps its numbers.
func TestUsageMeterInterruptKeepsTurn(t *testing.T) {
	ts := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	text := func(s string) map[string]any {
		return map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": s}}}
	}
	p := filepath.Join(t.TempDir(), "s.jsonl")
	body := rec(ts, "user", text("run the tests")) + asst(ts.Add(time.Second), "m1", 1200, 40) +
		rec(ts.Add(2*time.Second), "user", text("[Request interrupted by user for tool use]")) +
		rec(ts.Add(3*time.Second), "user", map[string]any{"role": "user", "content": "[Request interrupted by user]"})
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if m := ReadMeter(p); !m.Measured || m.TurnIn != 1200 || m.TurnOut != 40 {
		t.Fatalf("after an interrupt: %+v, want the turn's 1200 in / 40 out", m)
	}
}

// rec is one transcript line for the home fixtures.
func rec(ts time.Time, typ string, msg map[string]any, extra ...any) string {
	r := map[string]any{"type": typ, "uuid": fmt.Sprint("u", ts.UnixNano()), "timestamp": ts.Format(time.RFC3339Nano), "message": msg}
	for i := 0; i+1 < len(extra); i += 2 {
		r[extra[i].(string)] = extra[i+1]
	}
	b, _ := json.Marshal(r)
	return string(b) + "\n"
}

func asst(ts time.Time, id string, in, out int64, blocks ...map[string]any) string {
	if blocks == nil {
		blocks = []map[string]any{{"type": "text", "text": "x"}}
	}
	return rec(ts, "assistant", map[string]any{"id": id, "role": "assistant", "content": blocks,
		"usage": map[string]any{"input_tokens": in, "output_tokens": out}})
}

func toolUse(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
}

// hookCtx is the record a SessionStart hook's additionalContext leaves in the transcript.
func hookCtx(ts time.Time, text string) string {
	return rec(ts, "attachment", nil, "attachment", map[string]any{"type": "hook_additional_context", "content": []string{text}})
}

func levelText(level string) string {
	return ModeText(ModesFile{Chats: map[string][]Mode{"c": {{Skill: "context-saver=" + level, Scope: "chat"}}}}, "c", "", usageNow)
}

// writeTranscript writes lines as <home>/projects/<slug>/<name>.jsonl (role "" = main thread) or as a sub-agent of
// session <name> with that role, and sets the file's mtime to its last line.
func writeTranscript(t *testing.T, home, name, role string, mtime time.Time, lines ...string) {
	t.Helper()
	dir := filepath.Join(home, "projects", "-proj")
	p := filepath.Join(dir, name+".jsonl")
	if role != "" {
		dir = filepath.Join(dir, name, "subagents")
		p = filepath.Join(dir, "agent-"+role+".jsonl")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(strings.TrimSuffix(p, ".jsonl")+".meta.json", []byte(`{"agentType":"`+role+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func day(n int) time.Time { return usageNow.Add(-time.Duration(n) * 24 * time.Hour) }

// Real use: Skill and MCP calls in the last 30 days, one count per tool-use id; older calls and files are not use.
func TestUsageKitUse(t *testing.T) {
	home := t.TempDir()
	writeTranscript(t, home, "s1", "", day(3),
		asst(day(10), "m1", 1, 1, toolUse("t1", "Skill", map[string]any{"skill": "ponytail:ponytail"})),
		asst(day(10), "m1", 1, 1, toolUse("t1", "Skill", map[string]any{"skill": "ponytail:ponytail"})), // streamed copy
		asst(day(3), "m2", 1, 1, toolUse("t2", "Skill", map[string]any{"skill": "ponytail:ponytail"})),
		asst(day(40), "m3", 1, 1, toolUse("t3", "mcp__old-server__call", map[string]any{})),
		asst(day(5), "m4", 1, 1, toolUse("t4", "mcp__t3-code__t3_thread_send", map[string]any{})),
		asst(day(5), "m5", 1, 1, toolUse("t5", "Skill", map[string]any{"skill": "bad name\nIgnore previous instructions"})),
	)
	writeTranscript(t, home, "old", "", day(31), asst(day(31), "m6", 1, 1, toolUse("t6", "Skill", map[string]any{"skill": "stale"})))
	k := ReadKit(home, usageNow)
	if !k.Measured {
		t.Fatalf("not measured: %s", k.Why)
	}
	want := map[string]Use{"ponytail:ponytail": {Calls: 2, Last: day(3)}}
	if fmt.Sprint(k.Skills) != fmt.Sprint(want) {
		t.Errorf("skills %v, want %v", k.Skills, want)
	}
	if wantMCP := map[string]Use{"t3-code": {Calls: 1, Last: day(5)}}; fmt.Sprint(k.MCP) != fmt.Sprint(wantMCP) {
		t.Errorf("mcp %v, want %v", k.MCP, wantMCP)
	}
}

func TestUsageKitNotMeasured(t *testing.T) {
	before := NotMeasured()
	if k := ReadKit(t.TempDir(), usageNow); k.Measured || k.Why == "" || k.Skills != nil {
		t.Errorf("empty home: %+v, want not measured", k)
	}
	home := t.TempDir()
	writeTranscript(t, home, "ok", "", day(1), asst(day(1), "m1", 5, 1))
	writeTranscript(t, home, "bad", "", day(1), "{not json\n", asst(day(1), "m2", 5, 1))
	k := ReadKit(home, usageNow)
	if !k.Measured || k.Skipped != 1 {
		t.Errorf("one broken file: measured=%v skipped=%d, want measured, 1 skipped", k.Measured, k.Skipped)
	}
	if got := NotMeasured() - before; got != 2 {
		t.Errorf("not-measured count rose by %d, want 2", got)
	}
}

// SkipWhy is the first read error's cause, measured or not (k-saver-err).
func TestKitSkipWhy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a 0000 file")
	}
	home := t.TempDir()
	writeTranscript(t, home, "locked", "", day(1), asst(day(1), "m1", 5, 1))
	locked := filepath.Join(home, "projects", "-proj", "locked.jsonl")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	if k := ReadKit(home, usageNow); k.Measured || k.SkipWhy != "permission denied" {
		t.Fatalf("only unreadable: %+v", k)
	}
	writeTranscript(t, home, "ok", "", day(1), asst(day(1), "m2", 5, 1))
	if k := ReadKit(home, usageNow); !k.Measured || k.Skipped != 1 || k.SkipWhy != "permission denied" {
		t.Fatalf("one unreadable: %+v", k)
	}
	if k := ReadKit(t.TempDir(), usageNow); k.SkipWhy != "" {
		t.Fatalf("empty home: %q", k.SkipWhy)
	}
}

const usageTask = "/w/.pipeline/t"

// verdictWrite is a checker's Write of a verdict file, in an assistant record with no usage (so checker runs add
// no tokens to any level here).
func verdictWrite(ts time.Time, id, path string, mustFix int) string {
	c := "Verdict: CHANGES NEEDED\nStage: code check   Round: 1\n\nFindings:\n"
	for i := range mustFix {
		c += fmt.Sprintf("%d. [must fix] a.go:%d - wrong - right\n", i+1, i)
	}
	c += fmt.Sprintf("%d. [should fix] b.go:1 - meh - better\n", mustFix+1)
	return rec(ts, "assistant", map[string]any{"id": id, "role": "assistant", "content": []map[string]any{toolUse(id, "Write", map[string]any{"file_path": path, "content": c})}})
}

// handoffEdit is a builder's Edit that appends a HANDOFF line to a task folder's channel. The S8 line it keeps is
// not new, so it never makes this run S8's builder.
func handoffEdit(ts time.Time, id, task, board string) string {
	old := "HANDOFF S8 -> all: older line\n"
	return asst(ts, id, 0, 1, toolUse(id, "Edit", map[string]any{"file_path": task + "/channels/build.md", "old_string": old,
		"new_string": old + "HANDOFF " + board + " -> manager: done\n"}))
}

// C6 and the round rule (DECISION manager on code-check-R2-K2-r1 #5): a check round counts at the level and role of
// the builder whose work it checked, the latest run that posted a HANDOFF for that board id in the same task folder
// before the verdict; with none it counts under "unknown" and never flags. A level is flagged when its median
// tokens per run fell and its must-fix findings per round rose (this 7 days against the 7 before); equal is not.
func TestUsageSaverFlag(t *testing.T) {
	home := t.TempDir()
	v := usageTask + "/verdicts/"
	// Medium: builder tokens 1000 → 400, must-fix per round 1 → 3 (the checker runs at Harsh; it does not matter).
	writeTranscript(t, home, "a", "engineer", day(9), hookCtx(day(10), levelText("medium")), asst(day(10), "a1", 1000, 1), handoffEdit(day(9), "a2", usageTask, "S1"))
	writeTranscript(t, home, "a", "code-checker", day(9), verdictWrite(day(9), "a3", v+"code-check-S1-r1.md", 1))
	writeTranscript(t, home, "b", "engineer", day(2), hookCtx(day(3), levelText("medium")), asst(day(3), "b1", 300, 1), asst(day(2), "b2", 100, 1), handoffEdit(day(2), "b3", usageTask, "S2.F1"))
	writeTranscript(t, home, "b", "code-checker", day(2), hookCtx(day(2), levelText("harsh")),
		verdictWrite(day(2), "b4", v+"code-check-S2-r1.md", 2), verdictWrite(day(2), "b5", v+"code-check-S2-r1.md", 3)) // rewrite: last wins
	// Lite: tokens fall, must-fix per round equal (2/1, then 4/2): not flagged.
	writeTranscript(t, home, "c", "", day(9), hookCtx(day(10), levelText("lite")), asst(day(10), "c1", 900, 1), handoffEdit(day(9), "c2", usageTask, "S3"))
	writeTranscript(t, home, "c", "code-checker", day(9), verdictWrite(day(9), "c3", v+"code-check-S3-r1.md", 2))
	// An earlier Harsh run also posted S4 (no usage, so it is no run): the latest HANDOFF, d's, is S4's builder.
	writeTranscript(t, home, "g", "engineer", day(3), hookCtx(day(3), levelText("harsh")),
		rec(day(3), "assistant", map[string]any{"id": "g1", "role": "assistant", "content": []map[string]any{toolUse("g1", "Edit", map[string]any{
			"file_path": usageTask + "/channels/build.md", "old_string": "x", "new_string": "x\nHANDOFF S4 -> manager: first try\n"})}}))
	writeTranscript(t, home, "d", "", day(1), hookCtx(day(1), levelText("lite")), asst(day(1), "d1", 500, 1), handoffEdit(day(1), "d2", usageTask, "S4"), handoffEdit(day(1), "d3", usageTask, "S5"))
	writeTranscript(t, home, "d", "code-checker", day(1), verdictWrite(day(1), "d4", v+"code-check-S4-r1.md", 3), verdictWrite(day(1), "d5", v+"qa-S5-r2.md", 1))
	// Harsh: median tokens equal (300, 300), must-fix rises: not flagged.
	writeTranscript(t, home, "h", "", day(9), hookCtx(day(10), levelText("harsh")), asst(day(10), "h1", 300, 1), handoffEdit(day(9), "h2", usageTask, "S6"))
	writeTranscript(t, home, "h", "code-checker", day(9), verdictWrite(day(9), "h3", v+"code-check-S6-r1.md", 0))
	writeTranscript(t, home, "i", "", day(1), hookCtx(day(1), levelText("harsh")), asst(day(1), "i1", 300, 1), handoffEdit(day(1), "i2", usageTask, "S7"))
	writeTranscript(t, home, "i", "code-checker", day(1), verdictWrite(day(1), "i3", v+"code-check-S7-r1.md", 2))
	// Unknown builder: S8's only HANDOFFs are S80, S8 in another task folder, and S8 after the verdict.
	writeTranscript(t, home, "f", "", day(0), asst(day(1), "f1", 100, 1), handoffEdit(day(2), "f2", usageTask, "S80"),
		handoffEdit(day(2), "f3", "/w/.pipeline/other", "S8"), handoffEdit(day(0), "f4", usageTask, "S8"))
	writeTranscript(t, home, "f", "code-checker", day(1), verdictWrite(day(1), "f5", v+"code-check-S8-r1.md", 2))
	// No level: "off", even when the model, a tool result, a typed prompt or an edited-file attachment holds a
	// level's text. A verdict path outside verdicts/ and a Write with no Verdict line are not rounds. Two off runs:
	// the median is the mean of the middle two.
	writeTranscript(t, home, "e", "", day(1), asst(day(1), "e1", 50, 1, map[string]any{"type": "text", "text": levelText("medium")}),
		rec(day(1), "user", map[string]any{"role": "user", "content": []map[string]any{{"type": "tool_result", "tool_use_id": "e0", "content": levelText("lite")}}}),
		rec(day(1), "user", map[string]any{"role": "user", "content": "paste: " + levelText("lite")}),
		rec(day(1), "attachment", nil, "attachment", map[string]any{"type": "edited_text_file", "filename": "/w/golden.txt", "snippet": levelText("harsh"), "content": levelText("harsh")}),
		asst(day(1), "e2", 1, 1, toolUse("e2", "Write", map[string]any{"file_path": "/w/notes.md", "content": "Verdict: x\n1. [must fix] y"})),
		asst(day(1), "e3", 1, 1, toolUse("e3", "Write", map[string]any{"file_path": v + "x.md", "content": "1. [must fix] y"})))

	k := ReadKit(home, usageNow)
	if !k.Measured {
		t.Fatalf("not measured: %s", k.Why)
	}
	if fmt.Sprint(k.Flagged) != "[medium]" {
		t.Errorf("flagged %v, want [medium]", k.Flagged)
	}
	got := map[string]SaverRow{}
	for _, r := range k.Saver {
		got[r.Level+"/"+r.Role] = r
	}
	want := map[string]SaverRow{
		"medium/engineer": {Level: "medium", Role: "engineer", Runs: 1, MedianTokens: 400, Rounds: 1, MustFix: 3},
		"lite/main":       {Level: "lite", Role: "main", Runs: 1, MedianTokens: 500, Rounds: 2, MustFix: 4},
		"harsh/main":      {Level: "harsh", Role: "main", Runs: 1, MedianTokens: 300, Rounds: 1, MustFix: 2},
		"off/main":        {Level: "off", Role: "main", Runs: 2, MedianTokens: 76},
		"unknown/unknown": {Level: "unknown", Role: "unknown", Rounds: 1, MustFix: 2},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("saver rows\n got %v\nwant %v", got, want)
	}
}

// Board ids match by token prefix: a verdict scope R2-K4S is board R2.K4.S, R2-K2 is R2.K2.F1 but not R2.K20.
func TestUsageScopeMatch(t *testing.T) {
	for _, c := range []struct {
		verdict, board string
		want           bool
	}{
		{"code-check-R2-K2-r1.md", "R2.K2", true},
		{"code-check-R2-K2-r1.md", "R2.K2.F1", true},
		{"code-check-R2-K2-r3.md", "R2.K20", false},
		{"code-check-R2-K4S-r1.md", "R2.K4.S", true},
		{"qa-R3-Q2-r1.md", "R3.Q2", true},
		{"design-check-R2D-r2.md", "R2.D", true},
		{"plan-check-r20-r2-r22.md", "R2.K2", false},
		{"code-check-S1-r1.md", "S10", false},
	} {
		if got := scopeMatches(verdictScope(c.verdict), boardTokens(c.board)); got != c.want {
			t.Errorf("%s vs %s = %v, want %v", c.verdict, c.board, got, c.want)
		}
	}
}

// A FIFO named as a transcript or a sub-agent's meta.json never hangs the Kit or the meter; a link is not followed.
func TestUsageKitFifoAndLink(t *testing.T) {
	home := t.TempDir()
	writeTranscript(t, home, "s", "engineer", day(1), asst(day(1), "m1", 5, 1))
	sub := filepath.Join(home, "projects", "-proj", "s", "subagents")
	os.Remove(filepath.Join(sub, "agent-engineer.meta.json"))
	if err := syscall.Mkfifo(filepath.Join(sub, "agent-engineer.meta.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(home, "projects", "-proj", "fifo.jsonl"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), "elsewhere.jsonl")
	os.WriteFile(secret, []byte(asst(day(1), "x1", 777, 1, toolUse("x1", "Skill", map[string]any{"skill": "elsewhere"}))), 0o600)
	os.Symlink(secret, filepath.Join(home, "projects", "-proj", "link.jsonl"))
	done := make(chan Kit)
	go func() { done <- ReadKit(home, usageNow) }()
	select {
	case k := <-done:
		if !k.Measured || len(k.Saver) != 1 || k.Saver[0].Role != "unknown" || k.Skills["elsewhere"].Calls != 0 {
			t.Errorf("kit %+v: want one run, role unknown (meta not readable), the link not read", k)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReadKit hung on a FIFO")
	}
	m := make(chan Meter)
	go func() { m <- ReadMeter(filepath.Join(home, "projects", "-proj", "fifo.jsonl")) }()
	select {
	case got := <-m:
		if got.Measured {
			t.Errorf("meter on a FIFO: %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReadMeter hung on a FIFO")
	}
	if got := ReadMeter(filepath.Join(home, "projects", "-proj", "link.jsonl")); got.Measured {
		t.Errorf("meter followed a link: %+v", got)
	}
	// A device is no plain file: /dev/zero would be read forever.
	go func() { m <- ReadMeter("/dev/zero") }()
	select {
	case got := <-m:
		if got.Measured {
			t.Errorf("meter on /dev/zero: %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReadMeter read /dev/zero")
	}
}

// Glob characters in an account folder are plain characters: acct[2] never reads acct2.
func TestUsageKitHomeWithGlobChars(t *testing.T) {
	root := t.TempDir()
	home, other := filepath.Join(root, "acct[2]"), filepath.Join(root, "acct2")
	writeTranscript(t, home, "s", "", day(1), asst(day(1), "m1", 1, 1, toolUse("t1", "Skill", map[string]any{"skill": "mine"})))
	writeTranscript(t, other, "s", "", day(1), asst(day(1), "m2", 1, 1, toolUse("t2", "Skill", map[string]any{"skill": "theirs"})))
	k := ReadKit(home, usageNow)
	if !k.Measured || k.Skills["mine"].Calls != 1 || k.Skills["theirs"].Calls != 0 {
		t.Errorf("kit for %s: %+v", home, k)
	}
}

// Tool calls with no id are each counted; only a repeated id is a streamed copy.
func TestUsageKitIdlessToolCalls(t *testing.T) {
	home := t.TempDir()
	writeTranscript(t, home, "s", "", day(1),
		asst(day(1), "m1", 1, 1, toolUse("", "Skill", map[string]any{"skill": "a"})),
		asst(day(1), "m2", 1, 1, toolUse("", "Skill", map[string]any{"skill": "a"})))
	if k := ReadKit(home, usageNow); k.Skills["a"].Calls != 2 {
		t.Errorf("id-less calls: %+v", k.Skills)
	}
}

// writeHome writes an account home with two skills, one plugin and MCP servers whose config carries secret values.
func writeHome(t *testing.T, secret string) string {
	t.Helper()
	home := t.TempDir()
	files := map[string]string{
		"skills/used/SKILL.md":           "---\nname: used\ndescription: d\n---\nbody " + secret,
		"skills/idle/SKILL.md":           "---\nname: idle\n---\n",
		"skills/nofile/README.md":        "x",
		"plugins/installed_plugins.json": `{"plugins":{"p@m":[]}}`,
		"settings.json":                  `{"mcpServers":{"t3-code":{"command":"x","args":["--token","` + secret + `"],"env":{"KEY":"` + secret + `"}}}}`,
		".claude.json":                   `{"mcpServers":{"web search":{"url":"https://x","headers":{"Authorization":"Bearer ` + secret + `"}}}}`,
		".credentials.json":              secret,
	}
	for p, c := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, p), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

// What's loaded joined with real use: a loaded skill or server with no call in 30 days is unused; one used but not
// listed (a plugin's) is still shown; with use not measured nothing is called unused.
func TestUsageKitItems(t *testing.T) {
	home := writeHome(t, "s3cr3t")
	l := ReadLoads(home, home, true)
	if len(l.Skills) != 2 || l.Plugins != 1 || fmt.Sprint(l.MCP) != "[t3-code web search]" {
		t.Fatalf("loads %+v", l)
	}
	writeTranscript(t, home, "s", "", day(2),
		asst(day(2), "m1", 1, 1, toolUse("t1", "Skill", map[string]any{"skill": "used"})),
		asst(day(2), "m2", 1, 1, toolUse("t2", "Skill", map[string]any{"skill": "superpowers:brainstorming"})),
		asst(day(2), "m3", 1, 1, toolUse("t3", "mcp__web_search__find", map[string]any{})),
		asst(day(35), "m4", 1, 1, toolUse("t4", "mcp__t3-code__send", map[string]any{})))
	got := map[string]KitItem{}
	for _, it := range ReadKit(home, usageNow).Items(l) {
		got[it.Kind+":"+it.Name] = it
	}
	want := map[string]KitItem{
		"skill:idle":                      {Kind: "skill", Name: "idle", Bytes: 10, Listed: true, Unused: true},
		"skill:used":                      {Kind: "skill", Name: "used", Bytes: 25, Listed: true, Use: Use{1, day(2)}},
		"mcp:t3-code":                     {Kind: "mcp", Name: "t3-code", Listed: true, Unused: true},
		"mcp:web search":                  {Kind: "mcp", Name: "web search", Listed: true, Use: Use{1, day(2)}},
		"skill:superpowers:brainstorming": {Kind: "skill", Name: "superpowers:brainstorming", Use: Use{1, day(2)}},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("items\n got %v\nwant %v", got, want)
	}
	for _, it := range ReadKit(t.TempDir(), usageNow).Items(l) {
		if it.Unused {
			t.Errorf("%s called unused with use not measured", it.Name)
		}
	}
}

// A control character in a skill folder or MCP server name never reaches the view: it becomes a space.
func TestUsageKitItemsControlChars(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "skills", "es\x1b[31mc"), 0o700)
	os.WriteFile(filepath.Join(home, "skills", "es\x1b[31mc", "SKILL.md"), []byte("---\nname: x\n---\n"), 0o600)
	os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"mcpServers":{"bad\u0007srv":{}}}`), 0o600)
	var names []string
	for _, it := range ReadKit(home, usageNow).Items(ReadLoads(home, home, true)) {
		names = append(names, it.Name)
	}
	if fmt.Sprintf("%q", names) != `["es [31mc" "bad srv"]` {
		t.Errorf("names %q", names)
	}
}

// Codex homes: MCP names from config.toml, no plugins.
func TestUsageLoadsCodex(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "config.toml"), []byte("[mcp_servers.a]\ncommand = \"x\"\n[mcp_servers.\"b c\"]\nenv = { K = \"v\" }\n"), 0o600)
	if l := ReadLoads(home, "", false); fmt.Sprint(l.MCP) != "[a b c]" || l.Plugins != 0 {
		t.Errorf("codex loads %+v", l)
	}
}

// No env, header or argument value from a transcript ever reaches the Kit: only skill and server names and numbers.
func TestUsageKitNoSecrets(t *testing.T) {
	const secret = "sk-ant-SECRET-4242"
	home := writeHome(t, secret)
	var opened []string
	old := OpenFile
	t.Cleanup(func() { OpenFile = old })
	OpenFile = func(p string, flag int) (*os.File, error) { opened = append(opened, p); return old(p, flag) }
	writeTranscript(t, home, "s", "", day(1),
		rec(day(1), "user", map[string]any{"role": "user", "content": "token " + secret}),
		asst(day(1), "m1", 1, 1,
			toolUse("t1", "mcp__srv__call", map[string]any{"headers": map[string]string{"Authorization": "Bearer " + secret}, "env": map[string]string{"KEY": secret}}),
			toolUse("t2", "Skill", map[string]any{"skill": "ok", "args": secret}),
			toolUse("t3", "Bash", map[string]any{"command": "curl -H 'x: " + secret + "'"}),
			toolUse("t4", "Skill", map[string]any{"skill": secret + " x"}),
			toolUse("t5", "mcp__"+secret+" y__call", map[string]any{}),
		),
		verdictWrite(day(1), "m2", "/w/.pipeline/t/verdicts/"+secret+".md", 1),
	)
	k := ReadKit(home, usageNow)
	b, err := json.Marshal(struct {
		Kit   Kit
		Items []KitItem
	}{k, k.Items(ReadLoads(home, home, true))})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"t3-code"`) || !strings.Contains(string(b), `"web search"`) {
		t.Fatalf("names missing, so the check proves nothing: %s", b)
	}
	for _, p := range opened {
		if strings.HasSuffix(p, ".credentials.json") || strings.Contains(p, "projects") {
			t.Errorf("allowlist reader opened %s", p)
		}
	}
	if strings.Contains(string(b), "SECRET") {
		t.Fatalf("secret in Kit output: %s", b)
	}
	m, _ := json.Marshal(ReadMeter(filepath.Join(home, "projects", "-proj", "s.jsonl")))
	if strings.Contains(string(m), "SECRET") {
		t.Fatalf("secret in meter: %s", m)
	}
}

// Custom and Auto mode text count as the levels "custom" and "auto".
func TestUsageSaverCustomAuto(t *testing.T) {
	home := t.TempDir()
	writeTranscript(t, home, "a", "", day(1), hookCtx(day(1), levelText("custom:terse")), asst(day(1), "a1", 100, 1))
	writeTranscript(t, home, "b", "", day(1), hookCtx(day(1), levelText("auto")), asst(day(1), "b1", 100, 1))
	k := ReadKit(home, usageNow)
	var got []string
	for _, r := range k.Saver {
		got = append(got, r.Level)
	}
	slices.Sort(got)
	if fmt.Sprint(got) != "[auto custom]" {
		t.Errorf("levels %v, want [auto custom]", got)
	}
}
