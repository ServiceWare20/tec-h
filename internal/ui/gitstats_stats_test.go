package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// Stats, the token column and Apps (plan 4.3-4.5, checks 4.a).

func statsTitles(hn *harness) []string {
	var out []string
	for _, it := range hn.m.vw.statsL.VisibleItems() {
		out = append(out, it.(statItem).c.Title)
	}
	return out
}

func TestStatsSorts(t *testing.T) {
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, gsMac())
	hn.now = specNow
	hn.press("#")
	hn.mustHave("Stats  Chats · Sub-agents")
	hn.mustHave("Running first  ·  this project")
	want := map[string][]string{
		"running": {"T3 CLI Availability", "Improve Agent Workflow Quality", "Masi Viler Cozeb Rebo Ziric", "Content Studio sync", "Project Harnesses for Quality Control"},
		"tokens":  {"T3 CLI Availability", "Improve Agent Workflow Quality", "Masi Viler Cozeb Rebo Ziric", "Content Studio sync", "Project Harnesses for Quality Control"},
		"cost":    {"T3 CLI Availability", "Content Studio sync", "Improve Agent Workflow Quality", "Masi Viler Cozeb Rebo Ziric", "Project Harnesses for Quality Control"},
		"newest":  {"T3 CLI Availability", "Improve Agent Workflow Quality", "Masi Viler Cozeb Rebo Ziric", "Content Studio sync", "Project Harnesses for Quality Control"},
	}
	if got := statsTitles(hn); strings.Join(got, "|") != strings.Join(want["running"], "|") {
		t.Errorf("running first: %v", got)
	}
	for i, k := range []string{"running", "tokens", "cost", "newest"} {
		hn.press("o")
		hn.mustHave("Order and scope stats")
		hn.press("k", "k", "k") // the cursor starts on the current choice
		for range i {
			hn.press("j")
		}
		hn.press("enter", "esc")
		if got := statsTitles(hn); strings.Join(got, "|") != strings.Join(want[k], "|") {
			t.Errorf("%s: %v", k, got)
		}
		if s, _ := loadState(hn.m.o.StatePath); s.Stats.sort() != k {
			t.Errorf("%s not saved: %+v", k, s.Stats)
		}
	}
	// the total row is the sum of the rows; an agent's tokens are inside its chat's, never a row of their own
	var sum int64
	for _, c := range specStats() {
		x, _ := chatTok(c)
		sum += x
	}
	hn.mustHave("Total  5 chats")
	if !strings.Contains(hn.view(), tok(sum)+"+") {
		t.Errorf("total lacks %s+:\n%s", tok(sum), hn.view())
	}
	if strings.Contains(hn.view(), "Git-stats S1 design") {
		t.Error("an agent is a Chats row")
	}
	hn.mustHave("own 43.0M+ ~$15  42.1M cache read") // the detail line: own tokens and cost, then the split
	hn.mustHave("agents 288M ~$160  from 84, 28 in parent  ·  provider counted 514M inside agents (not added)")
}

func TestStatsNumbers(t *testing.T) {
	for n, want := range map[int64]string{950: "950", 12345: "12.3k", 410_000: "410k", 4_100_000: "4.1M", 287_542_897: "288M", 1_220_153_663: "1.2B"} {
		if got := tok(n); got != want {
			t.Errorf("tok(%d) = %q, want %q", n, got, want)
		}
	}
	for c, want := range map[data.Cost]string{{USD: 0.42, Known: true}: "~$0.42", {USD: 12.4, Known: true}: "~$12", {USD: 1234, Known: true}: "~$1.2k", {USD: 3, Known: false}: "~?", {USD: 3, Known: true, Upper: true}: "≤~$3.00"} {
		if got := usd(c); got != want {
			t.Errorf("usd(%+v) = %q, want %q", c, got, want)
		}
	}
	f := gsMac()
	f.gs.stats[scratch] = []data.ChatStats{{ThreadID: "t9", Title: "New chat in No project", Status: "idle", Project: scratch}}
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, f)
	hn.press("#")
	hn.mustHave("No token data for this chat.")
	if strings.Contains(hn.view(), " 0  ") && strings.Contains(hn.view(), "~$0.00") {
		t.Error("a chat with no data reads 0")
	}
}

func TestStatsAllMachinesDevboxDown(t *testing.T) {
	mc, fd := gsMac(), fed4()
	fd.gs.statsErr = errors.New("ssh: connect to host devbox port 22: Operation timed out")
	p := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(p, []byte(`{"stats":{"scope":"machines"}}`), 0o600)
	hn := newHarness(t, 200, 50, Options{StatePath: p}, mc, fd)
	hn.press("#")
	if mc.count("chatstats") != 1 || fd.count("chatstats") != 1 {
		t.Fatalf("calls: mac %v devbox %v", mc.calls, fd.calls)
	}
	hn.mustHave("devbox is unreachable. Press r to try again.")
	hn.mustHave("Total, devbox not counted")
	hn.mustHave("all machines")
	if n := len(hn.m.vw.statsL.Items()); n != 6 { // the Mac's every-project list
		t.Errorf("rows %d", n)
	}
}

func TestSubAgentViewToggle(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	f := gsMac()
	hn := newHarness(t, 200, 50, Options{StatePath: p}, f)
	hn.now = specNow
	hn.press("#")
	if hn.m.views.StatsAgents || f.count("agentstats") != 0 {
		t.Fatalf("sub-agents shown by default, or read: %v", f.calls)
	}
	hn.press("A")
	if !hn.m.views.StatsAgents || f.count("agentstats") != 1 {
		t.Fatalf("A: %v %v", hn.m.views.StatsAgents, f.calls)
	}
	hn.mustHave("Stats  Chats · Sub-agents")
	hn.mustHave("4 agents  ·  Running first")
	hn.mustHave("Total  4 agents, 2 running, 1 in parent")
	hn.mustHave("in parent")
	hn.mustHave("G-S1 designer")
	if s, _ := loadState(p); !s.Views.StatsAgents {
		t.Error("A not saved")
	}
	hn.press("A")
	if hn.m.views.StatsAgents {
		t.Error("A again left it open")
	}
	hn.press("}")
	if !hn.m.views.StatsAgents {
		t.Error("} did not open Sub-agents")
	}
	h2 := newHarness(t, 200, 50, Options{StatePath: p}, gsMac())
	if !h2.m.views.StatsAgents {
		t.Error("not remembered")
	}
	hn.press("G") // the parent row's detail says why it has no numbers
	hn.mustHave("in parent  no transcript of its own")
}

func TestStatsRowsToggle(t *testing.T) {
	f := gsMac()
	f.tree = sampleTree()
	f.gs.agents = []data.AgentStats{{Agent: data.Agent{ThreadID: "a1"}, Tok: data.Tokens{Input: 12_300}, Source: "transcript"}, {Agent: data.Agent{ThreadID: "a2"}, Source: "parent"}}
	f.gs.stats[scratch] = []data.ChatStats{{ThreadID: "t1", Own: data.Tokens{Input: 41_000_000, Output: 200_000}, Turns: 3}, {ThreadID: "t2", Own: data.Tokens{Input: 1200}, Turns: 1}}
	hn := newHarness(t, 80, 24, Options{StatePath: motionOff(t)}, f)
	hn.press("S")
	if !hn.m.views.StatsRows || hn.m.statusMsg != "Token column on" {
		t.Fatalf("S: %v %q", hn.m.views.StatsRows, hn.m.statusMsg)
	}
	hn.mustHave("[3] Chats  41.2M+")
	hn.mustHave("T3 CLI Availab…  41.2M")
	hn.mustHave("1.2k")
	assertGrid(t, "S 80", hn.view(), 80, 24, 0, 31, 32, 79)
	hn.send(sizeMsg(200, 50))
	hn.mustHave("[3] Chats  No project  41.2M+")
	hn.press("enter", "esc", "a") // the agent pane gains the column
	hn.mustHave("tokens")
	hn.mustHave("12.3k")
	hn.mustHave(" parent")
	hn.press("S")
	if hn.m.views.StatsRows || strings.Contains(hn.view(), "41.2M") {
		t.Error("S again: the column stays")
	}
}

func TestAppsDeepOnlyOnR(t *testing.T) {
	f := gsMac()
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, f)
	hn.press("$")
	if f.count("apps") != 1 || f.count("apps:deep") != 0 {
		t.Fatalf("open: %v", f.calls)
	}
	hn.mustHave("press r to check MCP servers (takes ~10 s, starts each server once)")
	hn.mustHave("MCP not checked")
	hn.mustHave("CLI logins  2")
	hn.tick(tkSide)
	hn.press("$")
	if f.count("apps:deep") != 0 {
		t.Fatalf("a poll or reopening ran the MCP check: %v", f.calls)
	}
	hn.press("r")
	if f.count("apps:deep") != 1 {
		t.Fatalf("r: %v", f.calls)
	}
	hn.mustHave("1 connected, 1 need login, 1 failed  ·  checked 0s ago")
	v := hn.view()
	if strings.Index(v, "plugin:github:github") > strings.Index(v, "claude.ai Asana") || strings.Index(v, "claude.ai Asana") > strings.Index(v, "t3-code") {
		t.Error("MCP rows are not failed, needs login, connected")
	}
	hn.mustHave("signed in as ExampleCorp20")
	hn.mustHave("link expires in 5 days")
	hn.mustHave("MCP checked 0s ago")
}

func TestAppsNoSecretsOnScreen(t *testing.T) {
	f := gsMac()
	f.gs.apps = append(f.gs.apps, data.App{Group: "device", Name: "iPhone\x1b]52;c;c2VjcmV0\a", State: "waiting for approval", Detail: "iOS"})
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, f)
	hn.press("$", "e")
	v := hn.view()
	for _, s := range []string{"\x1b", "\a", "c2VjcmV0\a"} {
		if strings.Contains(v, s) {
			t.Errorf("frame holds %q", s)
		}
	}
	assertGrid(t, "apps", v, 200, 50)
	hn.mustHave("tec-h reads this; it never signs in or out.")
}

// Design check S5.D r1 #2: from cw 100 every status word, "interrupted" too, keeps a space before the task.
func TestAgStatusGap(t *testing.T) {
	for _, s := range []string{"running", "waiting", "completed", "done", "failed", "idle", "interrupted", "cancelled"} {
		a := specAgents()[0]
		a.Status = s
		for _, iw := range []int{100, 196} {
			_, word, _ := agentStatus(s)
			row := stripANSI(cols(iw, false, false, agStatCols(iw, &a, specNow)...))
			if !strings.Contains(row, word+" ") || strings.Contains(row, word+"G-S1") {
				t.Errorf("%s at %d: %q", s, iw, row)
			}
			if hd := stripANSI(cols(iw, false, false, agStatCols(iw, nil, specNow)...)); strings.Index(hd, "task") != rlen(row[:strings.Index(row, "G-S1")]) {
				t.Errorf("%s at %d: header and row columns differ:\n%s\n%s", s, iw, hd, row)
			}
		}
	}
}

// Enter on a Stats sub-agent opens its thread read-only over its parent chat; esc goes back to that chat (7.7).
func TestStatsAgentEscBack(t *testing.T) {
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, gsMac())
	hn.press("#", "A", "enter")
	p := hn.m.parent
	if hn.m.chat == nil || !hn.m.chat.readOnly || p == nil || len(hn.m.under) != 1 {
		t.Fatalf("not open read-only over its parent: chat %+v parent %v under %d", hn.m.chat, p, len(hn.m.under))
	}
	hn.press("esc")
	if hn.m.chat != p || hn.m.chat.readOnly || hn.m.parent != nil || hn.m.focus != pTranscript {
		t.Errorf("esc: chat==parent %v readOnly %v parent %v focus %v", hn.m.chat == p, hn.m.chat.readOnly, hn.m.parent, hn.m.focus)
	}
}
