package control

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// copyFile copies src to a temp file and returns its path, so a test can append to it.
func copyFile(t *testing.T, src string) string {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), filepath.Base(src))
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func appendLines(t *testing.T, p string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		if _, err := f.WriteString(l + "\n"); err != nil {
			t.Fatal(err)
		}
	}
}

// Fixture pairs from one fake-endpoint run each (spike scripts r2-t3/run_case.sh and r2-t2/run.sh, claude
// 2.1.346 and codex 0.177.1, scrubbed to the fields read): every transcript id has a hook line.
func TestHeartbeatFixtures(t *testing.T) {
	for _, c := range []struct{ provider, name string }{{"claude", "claude-2.1.346"}, {"codex", "codex-0.177.1"}} {
		t.Run(c.provider, func(t *testing.T) {
			tr := filepath.Join("testdata", "heartbeat", c.name+".jsonl")
			log := filepath.Join("testdata", "heartbeat", c.name+".guard-rules.log")
			b := &Beat{Provider: c.provider, Path: tr}
			ids, err := b.Read(false)
			if err != nil || len(ids) != 2 {
				t.Fatalf("judged %v, %v", ids, err)
			}
			if miss, err := Undecided(log, "c1", ids); err != nil || len(miss) != 0 {
				t.Fatalf("every id has a hook line, missing %v %v", miss, err)
			}
			lines, _ := os.ReadFile(log)
			dropped := copyFile(t, log)
			os.WriteFile(dropped, []byte(strings.SplitAfterN(string(lines), "\n", 2)[1]), 0o600)
			if miss, _ := Undecided(dropped, "c1", ids); len(miss) != 1 || miss[0] != ids[0] {
				t.Fatalf("dropping one hook line: missing %v", miss)
			}
		})
	}
}

func TestHeartbeatReadsOnce(t *testing.T) {
	tr := copyFile(t, filepath.Join("testdata", "heartbeat", "claude-2.1.346.jsonl"))
	b := &Beat{Provider: "claude", Path: tr}
	if ids, _ := b.Read(false); len(ids) != 2 {
		t.Fatalf("first read %v", ids)
	}
	if ids, _ := b.Read(false); len(ids) != 0 {
		t.Fatalf("second read judged again: %v", ids)
	}
	appendLines(t, tr,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_new"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_new"}]}}`)
	torn := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_torn"}]}}`
	f, _ := os.OpenFile(tr, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(torn[:40]) // torn: read once the line is whole
	f.Close()
	if ids, _ := b.Read(false); !slices.Equal(ids, []string{"toolu_new"}) {
		t.Fatalf("appended call: %v", ids)
	}
	appendLines(t, tr, torn[40:])
	if ids, _ := b.Read(true); !slices.Equal(ids, []string{"toolu_torn"}) {
		t.Fatalf("completed torn line, judged at run end: %v", ids)
	}
}

func TestHeartbeatJudgesOnResultOrRunEnd(t *testing.T) {
	dir := t.TempDir()
	tr, log := filepath.Join(dir, "t.jsonl"), filepath.Join(dir, "guard-rules.log")
	// One message, two calls: the second's decision is written after the first call's result.
	appendLines(t, tr,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"go"},{"type":"tool_use","id":"git"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"go"}]}}`)
	appendLines(t, log, `{"chat":"c1","tool_use_id":"go"}`)
	b := &Beat{Provider: "claude", Path: tr}
	ids, _ := b.Read(false)
	if miss, _ := Undecided(log, "c1", ids); !slices.Equal(ids, []string{"go"}) || len(miss) != 0 {
		t.Fatalf("judged %v missing %v", ids, miss)
	}
	appendLines(t, log, `{"chat":"c1","tool_use_id":"git"}`)
	appendLines(t, tr, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"git"}]}}`)
	ids, _ = b.Read(false)
	if miss, _ := Undecided(log, "c1", ids); !slices.Equal(ids, []string{"git"}) || len(miss) != 0 {
		t.Fatalf("second call: judged %v missing %v", ids, miss)
	}

	// A call with a result and no decision is a miss; so is one with no decision by run end.
	appendLines(t, tr,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"skipped"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"skipped"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"never"}]}}`)
	appendLines(t, log, `{"chat":"c1","tool_use_id":"","tool":"Bash"}`, `{"chat":"c2","tool_use_id":"skipped"}`) // forged / other chat
	ids, _ = b.Read(false)
	if miss, _ := Undecided(log, "c1", ids); !slices.Equal(miss, []string{"skipped"}) {
		t.Fatalf("result, no decision: missing %v", miss)
	}
	ids, _ = b.Read(true)
	if miss, _ := Undecided(log, "c1", ids); !slices.Equal(miss, []string{"never"}) {
		t.Fatalf("run end, no decision: missing %v", miss)
	}
}

func TestHeartbeatLastCompact(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct{ provider, line string }{
		{"claude", `{"type":"system","subtype":"compact_boundary","timestamp":"2026-12-13T12:05:00Z"}`},
		{"codex", `{"type":"compacted","timestamp":"2026-12-13T12:05:00Z","payload":{}}`},
	} {
		tr := filepath.Join(dir, c.provider+".jsonl")
		appendLines(t, tr, c.line)
		b := &Beat{Provider: c.provider, Path: tr}
		b.Read(false)
		if want := alertsT0.Add(5 * time.Minute); !b.LastCompact.Equal(want) {
			t.Errorf("%s: LastCompact %v, want %v", c.provider, b.LastCompact, want)
		}
	}
}

func TestHeartbeatCodexCallsWithoutHook(t *testing.T) {
	dir := t.TempDir()
	tr, log := filepath.Join(dir, "rollout.jsonl"), filepath.Join(dir, "guard-rules.log")
	appendLines(t, tr,
		`{"type":"response_item","payload":{"type":"function_call","name":"write_stdin","call_id":"ws"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"wait","call_id":"wt"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"js","call_id":"cc"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"ws"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"wt"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"cc"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"ex"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"ex"}}`)
	b := &Beat{Provider: "codex", Path: tr}
	ids, _ := b.Read(true)
	if miss, _ := Undecided(log, "c1", ids); !slices.Equal(miss, []string{"ex"}) {
		t.Fatalf("only the hooked call without a decision counts: %v", miss)
	}
}

// A T3 thread's root move carries its first and last `t3:` root, prefix dropped; a root that came back has none.
func TestScanGuardLogRootMoves(t *testing.T) {
	log := filepath.Join(t.TempDir(), "guard-rules.log")
	appendLines(t, log,
		`{"chat":"t1","root":"t3:/a","ms":1}`,
		`{"chat":"t2","root":"t3:/x","ms":1}`,
		`{"chat":"t1","root":"t3:/b","ms":1}`,
		`{"chat":"t1","root":"t3:/c","ms":1}`,
		`{"chat":"t2","root":"t3:/y","ms":1}`,
		`{"chat":"t2","root":"t3:/x","ms":1}`,
		`{"chat":"c1","root":"chat","ms":1}`)
	s, err := ScanGuardLog(log, time.Time{})
	if err != nil || !slices.Equal(s.T3RootMoves, []RootMove{{Chat: "t1", From: "/a", To: "/c"}}) || !slices.Equal(s.T3RootChanged, []string{"t1"}) {
		t.Fatalf("scan = %+v %v", s, err)
	}
}

// Checks counts decisions since local midnight, whatever serve's start: yesterday's lines are not counted.
func TestScanGuardLogChecksToday(t *testing.T) {
	now := time.Now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	ts := func(at time.Time) string { return at.Format(time.RFC3339Nano) }
	log := filepath.Join(t.TempDir(), "guard-rules.log")
	appendLines(t, log,
		`{"ts":"`+ts(midnight.Add(-time.Minute))+`","chat":"c","root":"chat","ms":1}`,
		`{"ts":"`+ts(midnight.Add(-24*time.Hour))+`","chat":"c","root":"chat","ms":1}`,
		`{"ts":"`+ts(midnight)+`","chat":"c","root":"chat","ms":1}`,
		`not json`,
		`{"ts":"`+ts(now)+`","chat":"c","root":"chat","ms":1}`)
	if s, err := ScanGuardLog(log, time.Time{}); err != nil || s.Checks != 2 {
		t.Fatalf("checks = %d %v, want 2", s.Checks, err)
	}
	if s, _ := ScanGuardLog(log, now.Add(time.Hour)); s.Checks != 2 || s.P95ms != 0 {
		t.Fatalf("serve started later: %+v, want 2 checks and no p95", s)
	}
}

// RuleReason gives a pack rule's reason, else a built-in rule's, else "".
func TestRuleReason(t *testing.T) {
	var pack string
	for id := range packReasons {
		pack = id
		break
	}
	if pack == "" || RuleReason(pack) == "" || RuleReason(pack) != packReasons[pack] {
		t.Fatalf("pack %q: %q", pack, RuleReason(pack))
	}
	if RuleReason(ruleVerb) != builtinReasons[ruleVerb] || RuleReason(ruleVerb) == "" {
		t.Fatalf("built-in: %q", RuleReason(ruleVerb))
	}
	if RuleReason("no.such.rule") != "" {
		t.Fatal("unknown id has a reason")
	}
}

// Two different `root=t3:` roots in a row for one T3 thread raise "rules root changed" (plan W.5); a chat's own
// root (`chat`) or a cwd lookup never does. p95 is over the newest decisions' ms.
func TestScanGuardLog(t *testing.T) {
	log := filepath.Join(t.TempDir(), "guard-rules.log")
	if s, err := ScanGuardLog(log, time.Time{}); err != nil || s.P95ms != 0 || s.T3RootChanged != nil {
		t.Fatalf("no log: %+v %v", s, err)
	}
	lines := []string{
		`{"chat":"t1","root":"t3:/a","ms":1}`,
		`{"chat":"t1","root":"t3:/a","ms":2}`,
		`{"chat":"t2","root":"t3:/x","ms":3}`,
		`{"chat":"c1","root":"chat","ms":4}`,
		`{"chat":"c1","root":"cwd","ms":5}`,
		`{"chat":"t2","root":"t3:/x","ms":6}`,
		`not json`,
		`{"chat":"t1","root":"t3:/b","ms":7}`,
		`{"chat":"t1","root":"t3:/b","ms":8}`,
	}
	for ms := 9; ms <= 20; ms++ {
		lines = append(lines, fmt.Sprintf(`{"chat":"t3","root":"t3:/z","ms":%d}`, ms))
	}
	appendLines(t, log, lines...)
	s, err := ScanGuardLog(log, time.Time{})
	if err != nil || !slices.Equal(s.T3RootChanged, []string{"t1"}) || s.P95ms != 19 {
		t.Fatalf("scan = %+v %v", s, err)
	}
	// The alarm clears once the thread's root is back to its first one.
	appendLines(t, log, `{"chat":"t1","root":"t3:/a","ms":1}`)
	if s, _ := ScanGuardLog(log, time.Time{}); s.T3RootChanged != nil {
		t.Fatalf("root back: %+v", s.T3RootChanged)
	}
	// Only decisions since this serve's start count: an older change raises nothing.
	t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	appendLines(t, log, `{"ts":"2026-12-13T09:00:00Z","chat":"t4","root":"t3:/m","ms":1}`,
		`{"ts":"2026-12-13T09:01:00Z","chat":"t4","root":"t3:/n","ms":1}`,
		`{"ts":"2026-12-13T10:01:00Z","chat":"t4","root":"t3:/n","ms":3}`)
	if s, _ := ScanGuardLog(log, t0); s.T3RootChanged != nil || s.P95ms != 3 {
		t.Fatalf("since serve start: %+v", s)
	}
}
