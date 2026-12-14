package data

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var usageNow = time.Now().Truncate(time.Second)

// useUsage sets up the Mac catalog plus claudeThird, a Claude instance that never sends an event, and an empty CODEX_HOME.
func useUsage(t *testing.T) env {
	t.Helper()
	e := setup(t)
	useCatalog(t, e, "mac")
	p := settingsPath(e)
	var s map[string]any
	must(t, json.Unmarshal([]byte(readFile(t, p)), &s))
	s["providerInstances"].(map[string]any)["claudeThird"] = map[string]any{"enabled": true}
	b, _ := json.Marshal(s)
	must(t, os.WriteFile(p, b, 0o644))
	cache := strings.Replace(readFile(t, filepath.Join(e.home, ".t3", "caches", "claudeMax.json")), "Claude (Max)", "Claude (Third)", 1)
	writeT3(t, e, "caches/claudeThird.json", cache)
	t.Setenv("CODEX_HOME", filepath.Join(e.home, "codex"))
	return e
}

// rateEvent is one provider log line as T3 writes it.
func rateEvent(instance string, at time.Time, five, week float64) string {
	return fmt.Sprintf(`[%s] NTIVE: {"provider":"claudeAgent","providerSessionId":"provider-session:provider-instance:%s:thread:t:s","event":{"payload":{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"five_hour":{"utilization":%g,"resetsAt":%d},"seven_day":{"utilization":%g,"resetsAt":%d}}}}}}`,
		at.UTC().Format("2006-01-02T15:04:05.000Z"), instance, five, at.Add(time.Hour).Unix(), week, at.Add(48*time.Hour).Unix())
}

func writeLog(t *testing.T, e env, name string, age time.Duration, lines ...string) {
	t.Helper()
	p := filepath.Join(e.home, ".t3", "userdata", "logs", "provider", name)
	must(t, os.MkdirAll(filepath.Dir(p), 0o755))
	must(t, os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644))
	mt := usageNow.Add(-age)
	must(t, os.Chtimes(p, mt, mt))
}

func usage(t *testing.T) map[string]Usage {
	t.Helper()
	us, err := machine(t, LocalLabel).(UsageReader).Usage(context.Background())
	must(t, err)
	m := map[string]Usage{}
	for _, u := range us {
		m[u.Instance] = u
	}
	return m
}

func claudeLimits(at time.Time, five, week float64) []Limit {
	return []Limit{{"5h", five, unixUTC(at.Add(time.Hour))}, {"week", week, unixUTC(at.Add(48 * time.Hour))}}
}

func unixUTC(t time.Time) time.Time { return time.Unix(t.Unix(), 0).UTC() }

func TestUsageClaudeLatestPerInstance(t *testing.T) {
	e := useUsage(t)
	tMax, tAgent := usageNow.Add(-10*time.Minute), usageNow.Add(-time.Minute)
	writeLog(t, e, "events.a.log.1", time.Hour, rateEvent("claudeMax", usageNow.Add(-time.Hour), 0.75, 0.75))
	writeLog(t, e, "events.a.log", 10*time.Minute, rateEvent("claudeMax", tMax, 0.25, 0.5), `[x] not an event`)
	writeLog(t, e, "events.b.log", 0, rateEvent("claudeAgent", tAgent, 0.5, 0.25), rateEvent("claudeMax", usageNow.Add(-2*time.Hour), 1, 1))
	us := usage(t)
	if u := us["claudeMax"]; u.Name != "Claude (Max)" || u.Driver != "claudeAgent" || !reflect.DeepEqual(u.Limits, claudeLimits(tMax, 25, 50)) || !u.AsOf.Equal(tMax) {
		t.Fatalf("claudeMax: %+v", u)
	}
	if u := us["claudeAgent"]; !reflect.DeepEqual(u.Limits, claudeLimits(tAgent, 50, 25)) || !u.AsOf.Equal(tAgent) {
		t.Fatalf("claudeAgent: %+v", u)
	}
	if u, ok := us["claudeThird"]; !ok || u.Limits != nil || !u.AsOf.IsZero() || u.Name != "Claude (Third)" {
		t.Fatalf("claudeThird: %+v %v", u, ok)
	}
}

// QA r1 U2, devbox: the only claudeTeam event sat 5.3 MB into a 10.5 MB log, before the last 4 MB.
func TestUsageEventEarlyInLargeLog(t *testing.T) {
	e := useUsage(t)
	tThird := usageNow.Add(-time.Hour)
	filler := `[x] NTIVE: {"pad":"` + strings.Repeat("x", 1000) + `"}`
	lines := []string{rateEvent("claudeThird", tThird, 0.25, 0.19)}
	for range 5 << 10 {
		lines = append(lines, filler)
	}
	writeLog(t, e, "events.big.log", 0, append(lines, rateEvent("claudeMax", usageNow, 0.25, 0.25))...)
	if u := usage(t)["claudeThird"]; !reflect.DeepEqual(u.Limits, claudeLimits(tThird, 25, 19)) || !u.AsOf.Equal(tThird) {
		t.Fatalf("claudeThird: %+v", u)
	}
}

// QA r1 U2, Mac: the newest claudeThird event sat in a file with an older mtime than one holding an older event.
func TestUsageNewestEventInOlderFile(t *testing.T) {
	e := useUsage(t)
	tNew, tOld := usageNow.Add(-10*time.Minute), usageNow.Add(-30*time.Minute)
	writeLog(t, e, "events.a.log", 0, rateEvent("claudeMax", usageNow, 0.25, 0.25), rateEvent("claudeAgent", usageNow, 0.25, 0.25),
		rateEvent("claudeThird", tOld, 0.67, 0.25))
	writeLog(t, e, "events.b.log.3", 5*time.Minute, rateEvent("claudeThird", tNew, 0.5, 0.3))
	if u := usage(t)["claudeThird"]; !reflect.DeepEqual(u.Limits, claudeLimits(tNew, 50, 30)) || !u.AsOf.Equal(tNew) {
		t.Fatalf("claudeThird: %+v", u)
	}
}

// The owner chose to read every log of the last 7 days: no file-count cap.
func TestUsageReadsBeyond30Files(t *testing.T) {
	e := useUsage(t)
	tThird := usageNow.Add(-32 * time.Minute)
	for i := range 35 {
		line := rateEvent("claudeMax", usageNow.Add(-time.Duration(i)*time.Minute), 0.25, 0.25)
		if i == 31 { // the 32nd-newest file
			line = rateEvent("claudeThird", tThird, 0.5, 0.75)
		}
		writeLog(t, e, fmt.Sprintf("events.f%02d.log", i), time.Duration(i)*time.Minute, line)
	}
	if u := usage(t)["claudeThird"]; !reflect.DeepEqual(u.Limits, claudeLimits(tThird, 50, 75)) || !u.AsOf.Equal(tThird) {
		t.Fatalf("claudeThird in the 32nd-newest file: %+v", u)
	}
}

// T3 appends to the active log between the listing and the read; the file's first line must still be read.
func TestUsageLogGrowsAfterListing(t *testing.T) {
	e := useUsage(t)
	tFirst := usageNow.Add(-time.Minute)
	writeLog(t, e, "events.a.log", time.Minute, rateEvent("claudeMax", tFirst, 0.25, 0.5))
	dir := filepath.Join(e.home, ".t3", "userdata", "logs", "provider")
	fs := newestFirst(filepath.Join(dir, "events.*.log*"))
	f, err := os.OpenFile(filepath.Join(dir, "events.a.log"), os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, err = f.WriteString(`[x] NTIVE: {"grown":"` + strings.Repeat("x", 4096) + "\"}\n")
	must(t, err)
	must(t, f.Close())
	u := &Usage{}
	rateEvents(fs, map[string]*Usage{"claudeMax": u})
	if !u.AsOf.Equal(tFirst) {
		t.Fatalf("first line lost after the log grew: %+v", u)
	}
}

// A file last written before every instance's newest event cannot hold a newer one, so it is not read.
func TestUsageStopsWhenOlderFilesCannotBeNewer(t *testing.T) {
	e := useUsage(t)
	at := usageNow.Add(-time.Minute)
	writeLog(t, e, "events.a.log", 0, rateEvent("claudeMax", at, 0.25, 0.25), rateEvent("claudeAgent", at, 0.25, 0.25), rateEvent("claudeThird", at, 0.25, 0.25))
	writeLog(t, e, "events.b.log", 2*time.Minute, rateEvent("claudeMax", usageNow, 1, 1)) // impossible line: proves the file is skipped
	if u := usage(t)["claudeMax"]; !u.AsOf.Equal(at) {
		t.Fatalf("a file older than every newest event was read: %+v", u)
	}
}

func TestUsageStopsAtWeekOldFile(t *testing.T) {
	e := useUsage(t)
	writeLog(t, e, "events.new.log", 0, rateEvent("claudeMax", usageNow, 0.25, 0.25))
	writeLog(t, e, "events.old.log", 8*24*time.Hour, rateEvent("claudeAgent", usageNow.Add(-8*24*time.Hour), 0.5, 0.5))
	us := usage(t)
	if us["claudeAgent"].Limits != nil || us["claudeMax"].Limits == nil {
		t.Fatalf("a file older than 7 days was read: %+v", us)
	}
}

func TestUsageCodexRateLimits(t *testing.T) {
	e := useUsage(t)
	line := func(at time.Time, five, week float64) string {
		return fmt.Sprintf(`{"timestamp":"%s","type":"event_msg","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":%g,"window_minutes":300,"resets_at":%d},"secondary":{"used_percent":%g,"window_minutes":10080,"resets_at":%d},"plan_type":"plus"}}}`,
			at.UTC().Format(time.RFC3339Nano), five, at.Add(time.Hour).Unix(), week, at.Add(48*time.Hour).Unix())
	}
	dir := filepath.Join(e.home, "codex", "sessions", "2026", "12", "09")
	must(t, os.MkdirAll(dir, 0o755))
	tNew := usageNow.Add(-time.Minute)
	files := map[string][]string{
		"old.jsonl": {line(usageNow, 99, 99)},
		"new.jsonl": {line(tNew.Add(-time.Minute), 1, 1), `{"type":"event_msg","payload":{"type":"agent_message"}}`, line(tNew, 13, 47), `{"type":"event_msg","payload":{"type":"token_count","rate_limits":null}}`},
	}
	for name, ls := range files {
		p := filepath.Join(dir, name)
		must(t, os.WriteFile(p, []byte(strings.Join(ls, "\n")+"\n"), 0o644))
	}
	must(t, os.Chtimes(filepath.Join(dir, "old.jsonl"), usageNow.Add(-time.Hour), usageNow.Add(-time.Hour)))
	u := usage(t)["codex"]
	want := []Limit{{"5h", 13, unixUTC(tNew.Add(time.Hour))}, {"week", 47, unixUTC(tNew.Add(48 * time.Hour))}}
	if u.Plan != "plus" || !reflect.DeepEqual(u.Limits, want) || !u.AsOf.Equal(tNew) || u.Name != "Codex" {
		t.Fatalf("codex: %+v", u)
	}
}

func TestUsageSkipsBadLines(t *testing.T) {
	e := useUsage(t)
	tGood := usageNow.Add(-time.Hour)
	good := rateEvent("claudeMax", tGood, 0.25, 0.25)
	huge := strings.Replace(rateEvent("claudeMax", usageNow, 1, 1), `"provider":`, `"pad":"`+strings.Repeat("x", 1<<20)+`","provider":`, 1)
	writeLog(t, e, "events.a.log", 0, good, huge, good[:len(good)/2])
	if u := usage(t)["claudeMax"]; !reflect.DeepEqual(u.Limits, claudeLimits(tGood, 25, 25)) {
		t.Fatalf("bad lines not skipped: %+v", u)
	}
}

func TestUsageNoLogsDir(t *testing.T) {
	useUsage(t)
	us, err := machine(t, LocalLabel).(UsageReader).Usage(context.Background())
	must(t, err)
	var ids []string
	for _, u := range us {
		ids = append(ids, u.Instance)
		if u.Limits != nil || !u.AsOf.IsZero() {
			t.Fatalf("numbers with no logs: %+v", u)
		}
	}
	if !reflect.DeepEqual(ids, []string{"codex", "claudeAgent", "claudeMax", "claudeThird", "antigravity", "hermes"}) {
		t.Fatalf("instances in rail order: %v", ids)
	}
}

func TestUsageOverSSH(t *testing.T) {
	e := useUsage(t)
	writeLog(t, e, "events.a.log", 0, rateEvent("claudeMax", usageNow, 0.25, 0.25))
	want, err := machine(t, LocalLabel).(UsageReader).Usage(context.Background())
	must(t, err)
	got, err := machine(t, "devbox").(UsageReader).Usage(context.Background())
	must(t, err)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("usage over ssh:\n%+v\nlocal:\n%+v", got, want)
	}

	old := filepath.Join(t.TempDir(), "old-tec-h")
	must(t, os.WriteFile(old, []byte("#!/bin/sh\necho '{\"error\":\"unknown verb usage\"}'\nexit 1\n"), 0o755))
	t.Setenv("FAKE_SSH_EXEC", old)
	b := machine(t, "devbox")
	if _, err := b.(UsageReader).Usage(context.Background()); err == nil || err.Error() != "unknown verb usage" || !b.Machine().Reachable {
		t.Fatalf("older devbox binary: %v %+v", err, b.Machine())
	}
}
