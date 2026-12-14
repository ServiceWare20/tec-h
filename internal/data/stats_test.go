package data

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStatsTokensTotal(t *testing.T) {
	tk := Tokens{Input: 1000, Cached: 900, CacheWrite: 50, Output: 7}
	if tk.Total() != 1007 {
		t.Fatalf("Total = Input (cached and cache writes inside it) + Output: %d", tk.Total())
	}
}

// rates as T3's usage-model-rates.json holds them; haiku has no cache rates.
const ratesJSON = `{"fetchedAtMs":1,"document":{
"claude-opus-5-5":{"input_cost_per_token":4e-06,"output_cost_per_token":2e-05,"cache_read_input_token_cost":2e-07,"cache_creation_input_token_cost":5e-06},
"claude-haiku-x":{"input_cost_per_token":1e-06,"output_cost_per_token":5e-06},
"gpt-x":{"input_cost_per_token":2e-06,"output_cost_per_token":8e-06,"cache_read_input_token_cost":5e-07,"cache_creation_input_token_cost":2e-06}}}`

type statsWorld struct{ *world }

func newStatsWorld(t *testing.T) *statsWorld {
	t.Helper()
	w := newWorld(t) // liveSchema holds the provider turns table
	w.exec(`insert into projection_projects values ('p','Stats','/work/stats','2026-12-09',null,null,null)`)
	w.exec(`insert into projection_projects values ('q','Other','/work/other','2026-12-09',null,null,null)`)
	must(t, os.WriteFile(filepath.Join(w.e.home, ".t3", "userdata", "usage-model-rates.json"), []byte(ratesJSON), 0o644))
	return &statsWorld{w}
}

func (s *statsWorld) chat(id, project, parent, title, model string, archived bool) {
	lineage := map[string]any{"rootThreadId": id}
	if parent != "" {
		lineage = map[string]any{"parentThreadId": parent, "relationshipToParent": "subagent", "rootThreadId": parent}
	}
	p, _ := json.Marshal(map[string]any{"title": title, "lineage": lineage, "modelSelection": map[string]any{"instanceId": "claudeAgent", "model": model}})
	var arch any
	if archived {
		arch = at(1)
	}
	s.exec(`insert into orchestration_v2_projection_threads values (?,?,?,?,?,?,null,?,?,?,null,?,?)`,
		id, project, title, "claudeAgent", "full-access", "default", at(0), at(30), arch, string(p), "claudeAgent")
}

func (s *statsWorld) turn(thread string, in, cached, cw, out int64, status string, models []string, otherIn int64) {
	s.n++
	u := map[string]any{"inputTokens": in, "cachedInputTokens": cached, "cacheCreationTokens": cw, "outputTokens": out,
		"usageStatus": status, "otherUsage": map[string]any{"inputTokens": otherIn, "outputTokens": 0}}
	if models != nil {
		u["models"] = models
	}
	p, _ := json.Marshal(map[string]any{"turnTokenUsage": u})
	s.exec(`insert into orchestration_v2_projection_provider_turns values (?,?,'pt','n',null,?,'completed',null,null,?)`,
		fmt.Sprint("turn", s.n), thread, s.n, string(p))
}

// runRow adds a run from minute start to end; end < 0 is still running.
func (s *statsWorld) runRow(thread, status string, start, end int) {
	s.n++
	p, _ := json.Marshal(map[string]any{"startedAt": at(start)})
	var done any
	if end >= 0 {
		done = at(end)
	}
	s.exec(`insert into orchestration_v2_projection_runs values (?,?,?,'claudeAgent',null,?,?,?,?,null)`,
		fmt.Sprint("run", s.n), thread, s.n, status, at(start), done, string(p))
}

// native adds a provider-native agent spawned by parent's run, with its own child thread under parent.
func (s *statsWorld) native(child, parent, driver, nativeID, prompt, model, status string, start, end int) {
	s.chat(child, "p", parent, "thread "+child, model, false)
	s.n++
	p, _ := json.Marshal(map[string]any{"title": "Native " + child, "model": model, "prompt": prompt, "driver": driver,
		"providerInstanceId": "claudeMax", "status": status, "startedAt": at(start), "completedAt": at(end), "threadId": parent,
		"nativeTaskRef": map[string]any{"driver": driver, "nativeId": nativeID}})
	s.exec(`insert into orchestration_v2_projection_subagents values (?,?,null,'n',?,null,?,'provider_native',?,?,?,?,?,?,'claudeMax',null)`,
		fmt.Sprint("s", s.n), parent, driver, child, status, at(start), at(end), at(end), string(p), driver)
}

// appOwned adds an app-owned agent thread under parent with its brief.
func (s *statsWorld) appOwned(child, parent, title, model, brief string) {
	s.chat(child, "p", parent, title, model, false)
	s.msg(child, "user", 2, brief)
	s.msg(child, "assistant", 7, "done")
	s.n++
	p, _ := json.Marshal(map[string]any{"status": "completed"})
	s.exec(`insert into orchestration_v2_projection_subagents values (?,?,null,'n','claudeAgent',null,?,'app_owned','completed',?,?,?,?,'claudeAgent','claudeAgent',null)`,
		fmt.Sprint("s", s.n), parent, child, at(2), at(7), at(7), string(p))
}

// transcript writes a Claude Code sub-agent transcript under ~/.claude/projects.
func (s *statsWorld) transcript(nativeID string, lines ...string) string {
	dir := filepath.Join(s.e.home, ".claude", "projects", "-work-stats", "session1", "subagents")
	must(s.t, os.MkdirAll(dir, 0o755))
	p := filepath.Join(dir, "agent-"+nativeID+".jsonl")
	must(s.t, os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644))
	return p
}

func usageLine(id, model string, in, cacheRead, cacheWrite, out int64) string {
	b, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"id": id, "model": model,
		"usage": map[string]any{"input_tokens": in, "cache_read_input_tokens": cacheRead, "cache_creation_input_tokens": cacheWrite, "output_tokens": out}}})
	return string(b)
}

// family: chat c1 (2 own turns, one partial with 4 M otherUsage), its app-owned agent a1 (1 turn) and a1's
// native agent n1 with a transcript; chats c2 and c3 without turns; c-arch archived; o1 in another project.
func newFamily(t *testing.T) *statsWorld {
	s := newStatsWorld(t)
	s.chat("c1", "p", "", "Chat one", "claude-opus-5-5", false)
	s.turn("c1", 1000, 800, 100, 50, "complete", []string{"claude-opus-5-5"}, 0)
	s.turn("c1", 2000, 0, 0, 100, "partial", nil, 4_000_000)
	s.runRow("c1", "completed", 0, 10)
	s.chat("c2", "p", "", "Chat two", "claude-opus-5-5", false)
	s.chat("c3", "p", "", "Chat three", "claude-opus-5-5", false)
	s.chat("c-arch", "p", "", "Archived", "claude-opus-5-5", true)
	s.chat("o1", "q", "", "Other project", "claude-opus-5-5", false)
	s.turn("o1", 10, 0, 0, 1, "complete", []string{"claude-opus-5-5"}, 0)
	s.appOwned("a1", "c1", "App agent", "claude-haiku-x", "Role: engineer\nBoard ID: S2\nGoal: build the data")
	s.turn("a1", 500, 0, 0, 20, "complete", []string{"claude-haiku-x"}, 0)
	s.native("n1", "a1", "claudeAgent", "abc123", "Role: code-checker\nBoard ID: S2.C\nGoal: check the data", "claude-opus-5-5", "completed", 3, 6)
	s.transcript("abc123",
		usageLine("m1", "claude-opus-5-5", 10, 100, 5, 7),
		usageLine("m1", "claude-opus-5-5", 10, 100, 5, 7), // a streamed message repeats its usage
		usageLine("m2", "claude-haiku-x", 1, 0, 0, 3))
	return s
}

func chatStats(t *testing.T, project string) map[string]ChatStats {
	t.Helper()
	cs, err := machine(t, LocalLabel).(StatsReader).ChatStats(context.Background(), project)
	must(t, err)
	m := map[string]ChatStats{}
	for _, c := range cs {
		if _, dup := m[c.ThreadID]; dup {
			t.Fatalf("chat listed twice: %s", c.ThreadID)
		}
		m[c.ThreadID] = c
	}
	return m
}

func agentStats(t *testing.T, project string) map[string]AgentStats {
	t.Helper()
	as, err := machine(t, LocalLabel).(StatsReader).AgentStats(context.Background(), project)
	must(t, err)
	m := map[string]AgentStats{}
	for _, a := range as {
		m[a.ThreadID] = a
	}
	return m
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-12 }

func TestStatsSumsAndRollup(t *testing.T) {
	newFamily(t)
	cs := chatStats(t, "/work/stats")
	c := cs["c1"]
	if c.Own != (Tokens{Input: 3000, Cached: 800, CacheWrite: 100, Output: 150, Partial: true}) || c.Turns != 2 {
		t.Fatalf("own: %+v", c)
	}
	if c.Agents != (Tokens{Input: 616, Cached: 100, CacheWrite: 5, Output: 30}) || c.AgentCount != 2 || c.AgentsNoData != 0 {
		t.Fatalf("agents, the grandchild counted once in the top-level chat: %+v", c)
	}
	if c.ProviderInside != 4_000_000 || c.Work != 10*time.Minute || c.Title != "Chat one" || c.Project != "/work/stats" ||
		c.Model != "claude-opus-5-5" || c.Provider != "claudeAgent" || c.Status != "completed" {
		t.Fatalf("chat fields: %+v", c)
	}
	if len(cs) != 3 {
		t.Fatalf("rows: %v", cs)
	}
	if cs["c2"].Own.Total() != 0 || cs["c2"].Status != "idle" {
		t.Fatalf("a chat with no turns: %+v", cs["c2"])
	}
}

func TestStatsListsTopLevelOnly(t *testing.T) {
	newFamily(t)
	cs := chatStats(t, "/work/stats")
	for _, id := range []string{"c1", "c2", "c3"} {
		if _, ok := cs[id]; !ok {
			t.Fatalf("missing %s: %v", id, cs)
		}
	}
	if len(cs) != 3 {
		t.Fatalf("3 top-level chats; no agent, no archived chat: %v", cs)
	}
	if all := chatStats(t, ""); len(all) != 4 || all["o1"].Project != "/work/other" || all["o1"].Own.Total() != 11 {
		t.Fatalf("every project: %+v", all)
	}
}

func TestStatsCost(t *testing.T) {
	s := newStatsWorld(t)
	s.chat("opus", "p", "", "Opus", "claude-opus-5-5", false)
	s.turn("opus", 1000, 800, 100, 50, "complete", []string{"claude-opus-5-5"}, 4_000_000)
	s.chat("unknown", "p", "", "Unknown", "claude-opus-5-5", false)
	s.turn("unknown", 1000, 0, 0, 50, "complete", []string{"gpt-9-unpriced"}, 0)
	s.chat("two", "p", "", "Two models", "claude-opus-5-5", false)
	s.turn("two", 1000, 0, 0, 10, "complete", []string{"claude-haiku-x", "claude-opus-5-5"}, 0)
	s.chat("none", "p", "", "No models", "gpt-x", false)
	s.turn("none", 100, 50, 0, 10, "complete", nil, 0)
	s.chat("nocache", "p", "", "Haiku cache", "claude-haiku-x", false)
	s.turn("nocache", 100, 60, 0, 10, "complete", []string{"claude-haiku-x"}, 0)
	cs := chatStats(t, "/work/stats")

	want := float64(1000-800-100)*4e-06 + float64(800)*2e-07 + float64(100)*5e-06 + float64(50)*2e-05
	if c := cs["opus"]; c.OwnCost.USD != want || !c.OwnCost.Known || c.OwnCost.Upper {
		t.Fatalf("opus: %+v want %v", c.OwnCost, want)
	}
	if c := cs["opus"]; c.ProviderInside != 4_000_000 || c.Own.Input != 1000 {
		t.Fatalf("otherUsage is counted inside, never added or priced: %+v", c)
	}
	if c := cs["unknown"].OwnCost; c.Known {
		t.Fatalf("unknown model: %+v", c)
	}
	if c := cs["two"].OwnCost; !c.Known || !c.Upper || !near(c.USD, 1000*4e-06+10*2e-05) {
		t.Fatalf("two models: dearest, marked upper: %+v", c)
	}
	if c := cs["none"].OwnCost; !c.Known || c.Upper || !near(c.USD, 50*2e-06+50*5e-07+10*8e-06) {
		t.Fatalf("no models[]: the chat's model: %+v", c)
	}
	if c := cs["nocache"].OwnCost; !c.Known || !c.Upper || !near(c.USD, 100*1e-06+10*5e-06) {
		t.Fatalf("no cache rate: input rate, marked upper: %+v", c)
	}
}

func TestRatesExactIdOnly(t *testing.T) {
	s := newStatsWorld(t)
	s.chat("c", "p", "", "Prefixed", "claude-opus-5-5", false)
	s.turn("c", 100, 0, 0, 10, "complete", []string{"anthropic/claude-opus-5-5"}, 0)
	if c := chatStats(t, "/work/stats")["c"].OwnCost; c.Known || c.USD != 0 {
		t.Fatalf("a prefixed id is not the same model: %+v", c)
	}
}

func TestAgentStatsFields(t *testing.T) {
	newFamily(t)
	as := agentStats(t, "/work/stats")
	if len(as) != 2 {
		t.Fatalf("rows: %+v", as)
	}
	a := as["a1"]
	if a.Source != "turns" || a.Tok != (Tokens{Input: 500, Output: 20}) || a.Turns != 1 || a.ChatID != "c1" || a.ChatTitle != "Chat one" ||
		a.Depth != 1 || a.ParentID != "c1" || a.Role != "engineer" || a.BoardID != "S2" || a.Goal != "build the data" ||
		a.Title != "App agent" || a.Model != "claude-haiku-x" || a.Status != "completed" || a.WorkTime != 5*time.Minute {
		t.Fatalf("app-owned: %+v", a)
	}
	if !near(a.Cost.USD, 500*1e-06+20*5e-06) || !a.Cost.Known {
		t.Fatalf("app-owned cost: %+v", a.Cost)
	}
	n := as["n1"]
	if n.Depth != 2 || n.ParentID != "a1" || n.ChatID != "c1" || n.Role != "code-checker" || n.BoardID != "S2.C" || n.Goal != "check the data" ||
		n.Title != "Native n1" || n.Model != "claude-opus-5-5" || n.Status != "completed" || n.Provider != "claudeMax" ||
		n.WorkTime != 3*time.Minute || !n.StartedAt.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("native: %+v", n)
	}
}

func TestAgentStatsNativeTranscript(t *testing.T) {
	newFamily(t)
	n := agentStats(t, "/work/stats")["n1"]
	if n.Source != "transcript" || n.Tok != (Tokens{Input: 116, Cached: 100, CacheWrite: 5, Output: 10}) {
		t.Fatalf("one usage per message id, cache split: %+v", n)
	}
	want := float64(10)*4e-06 + float64(100)*2e-07 + float64(5)*5e-06 + float64(7)*2e-05 + (1*1e-06 + 3*5e-06)
	if !near(n.Cost.USD, want) || !n.Cost.Known || n.Cost.Upper {
		t.Fatalf("priced per line's model: %+v want %v", n.Cost, want)
	}
}

func TestAgentStatsTranscriptSumsKeptAcrossProcesses(t *testing.T) {
	// devbox runs a new `tec-h data` per call: sums read once are kept on disk while size and mtime stay the same
	s := newFamily(t)
	want := agentStats(t, "/work/stats")["n1"].Tok
	p := filepath.Join(s.e.home, ".claude", "projects", "-work-stats", "session1", "subagents", "agent-abc123.jsonl")
	must(t, os.Chmod(p, 0)) // unreadable from here on; stat still sees the same size and mtime
	t.Cleanup(func() { os.Chmod(p, 0o644) })
	if n := agentStats(t, "/work/stats")["n1"]; n.Source != "transcript" || n.Tok != want { // a new backend, as a new process
		t.Fatalf("sums from the disk cache: %+v want %+v", n, want)
	}
	must(t, os.Chmod(p, 0o644))
	s.transcript("abc123", usageLine("m9", "claude-opus-5-5", 1, 0, 0, 1))
	if n := agentStats(t, "/work/stats")["n1"]; n.Tok.Total() != 2 {
		t.Fatalf("a changed transcript is read again: %+v", n.Tok)
	}
}

func TestAgentStatsTranscriptInClaudeHomes(t *testing.T) {
	s := newFamily(t)
	// a provider instance with its own Claude home keeps its agents' transcripts there
	home := filepath.Join(s.e.home, ".claude-max")
	must(t, os.WriteFile(filepath.Join(s.e.home, ".t3", "userdata", "settings.json"),
		[]byte(`{"providerInstances":{"claudeMax":{"driver":"claudeAgent","enabled":true,"config":{"homePath":"`+home+`"}}}}`), 0o644))
	s.native("n9", "c1", "claudeAgent", "max999", "Goal: elsewhere", "claude-opus-5-5", "completed", 3, 6)
	dir := filepath.Join(home, "projects", "-x", "s", "subagents")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "agent-max999.jsonl"), []byte(usageLine("m", "claude-opus-5-5", 4, 0, 0, 2)+"\n"), 0o644))
	if n := agentStats(t, "/work/stats")["n9"]; n.Source != "transcript" || n.Tok.Total() != 6 {
		t.Fatalf("transcript under the instance's homePath: %+v", n)
	}
}

func TestAgentStatsTranscriptLongLines(t *testing.T) {
	s := newFamily(t)
	long := usageLine("m3", "claude-opus-5-5", 2, 0, 0, 1)
	long = strings.Replace(long, `"type":"assistant"`, `"type":"assistant","pad":"`+strings.Repeat("x", 70<<10)+`"`, 1)
	s.transcript("abc123",
		usageLine("m1", "claude-opus-5-5", 10, 100, 5, 7),
		long,
		strings.Repeat("{not json", 130<<10), // over 1 MiB
		usageLine("m4", "claude-opus-5-5", 3, 0, 0, 2))
	n := agentStats(t, "/work/stats")["n1"]
	if n.Tok != (Tokens{Input: 115 + 2 + 3, Cached: 100, CacheWrite: 5, Output: 7 + 1 + 2}) {
		t.Fatalf("a 70 KiB usage line counts; a line over 1 MiB is skipped and reading goes on: %+v", n.Tok)
	}
}

func TestAgentStatsNativeNoData(t *testing.T) {
	s := newFamily(t)
	s.native("n2", "c1", "codex", "cx1", "Goal: codex work", "gpt-x", "completed", 3, 6)
	n := agentStats(t, "/work/stats")["n2"]
	if n.Source != "parent" || n.Tok.Total() != 0 || n.Cost.Known {
		t.Fatalf("no data of its own: %+v", n)
	}
	if c := chatStats(t, "/work/stats")["c1"]; c.AgentsNoData != 1 || c.AgentCount != 3 || c.AgentsCost.Known {
		t.Fatalf("parent counts it as no data: %+v", c)
	}
}

func TestAgentStatsNativeWithTurns(t *testing.T) {
	s := newFamily(t)
	s.native("n3", "c1", "claudeAgent", "abc123", "Goal: has turns", "claude-opus-5-5", "completed", 3, 6)
	s.turn("n3", 40, 0, 0, 4, "complete", []string{"claude-opus-5-5"}, 0)
	n := agentStats(t, "/work/stats")["n3"]
	if n.Source != "turns" || n.Tok != (Tokens{Input: 40, Output: 4}) || n.Turns != 1 {
		t.Fatalf("own turns win over the transcript: %+v", n)
	}
	c := chatStats(t, "/work/stats")["c1"]
	if c.Agents.Input != 616+40 || c.Own.Input != 3000 {
		t.Fatalf("counted once, otherUsage never added: %+v", c)
	}
}

func TestAgentStatsOrderIncludesAppOwnedStart(t *testing.T) {
	s := newFamily(t)
	// a2 is app-owned starting at minute 9, newer than native n1 (minute 3) and app-owned a1 (minute 2).
	s.chat("a2", "p", "c1", "Newer app agent", "claude-haiku-x", false)
	s.msg("a2", "user", 9, "Role: engineer\nGoal: newer")
	s.msg("a2", "assistant", 10, "done")
	as, err := machine(t, LocalLabel).(StatsReader).AgentStats(context.Background(), "/work/stats")
	must(t, err)
	if len(as) != 3 || as[0].ThreadID != "a2" || as[1].ThreadID != "n1" || as[2].ThreadID != "a1" {
		t.Fatalf("want [a2 n1 a1] newest first, got [%s %s %s]", as[0].ThreadID, as[1].ThreadID, as[2].ThreadID)
	}
}
