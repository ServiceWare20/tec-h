package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Views and the tab bar (plan 4.1, 4.6, 4.7, R-toggle).

func TestViewsHiddenByDefault(t *testing.T) {
	f := gsMac()
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, f)
	if hn.m.tab() != "chats" || hn.m.views.TabBar || hn.m.views.StatsRows {
		t.Fatalf("fresh state: tab %q bar %v rows %v", hn.m.tab(), hn.m.views.TabBar, hn.m.views.StatsRows)
	}
	hn.mustNot("@ Git")
	hn.mustNot("Graph · Branches")
	if strings.Contains(hn.lines()[0], "+") { // no project total in the Chats title, no token column
		t.Errorf("token column shown: %q", hn.lines()[0])
	}
	if f.count("gitlog")+f.count("chatstats")+f.count("apps") != 0 {
		t.Errorf("a hidden view read data: %v", f.calls)
	}
}

func TestStateRestoresViews(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(p, []byte(`{"agentPanePct":55,"chats":{"order":"recent"},"agents":{"order":"work"},"views":{"live":true,"tab":"git","statsRows":true,"detail":true,"detailPct":60},"git":{"sub":"prs"},"stats":{"sort":"tokens","scope":"all"}}`), 0o600)
	hn := newHarness(t, 200, 50, Options{StatePath: p}, gsMac())
	m := hn.m
	if m.tab() != "git" || !m.views.StatsRows || !m.views.Detail || m.detailPct() != 60 || m.gitSub() != "prs" || m.st.Stats.Sort != "tokens" || m.st.Stats.Scope != "all" {
		t.Fatalf("restored: tab %q rows %v detail %v pct %d sub %q stats %+v", m.tab(), m.views.StatsRows, m.views.Detail, m.detailPct(), m.gitSub(), m.st.Stats)
	}
	hn.mustHave("@ Git")
	hn.press("T") // any save writes the whole file
	b, _ := os.ReadFile(p)
	if len(b) >= 4<<10 {
		t.Errorf("state.json is %d bytes", len(b))
	}
	var got map[string]any
	json.Unmarshal(b, &got)
	views := got["views"].(map[string]any)
	if got["agentPanePct"] != 55.0 || got["chats"].(map[string]any)["order"] != "recent" || got["agents"].(map[string]any)["order"] != "work" || views["live"] != true || views["tab"] != "git" || views["tabBar"] != true {
		t.Errorf("the write dropped a setting: %s", b)
	}

	os.WriteFile(p, []byte(`{"views":{"tab":"harness","tabBar":"yes","statsRows":1,"statsAgents":null,"detail":"on","detailPct":33},"git":{"sub":"blame"},"stats":{"sort":"x","scope":7}}`), 0o600)
	m = newHarness(t, 200, 50, Options{StatePath: p}, gsMac()).m
	if m.tab() != "chats" || m.views.TabBar || m.views.StatsRows || m.views.StatsAgents || m.views.Detail || m.detailPct() != 40 || m.gitSub() != "graph" || m.st.Stats != (statsOrd{}) || m.stateBad {
		t.Errorf("bad fields: tab %q bar %v rows %v agents %v detail %v pct %d sub %q stats %+v bad %v", m.tab(), m.views.TabBar, m.views.StatsRows, m.views.StatsAgents, m.views.Detail, m.detailPct(), m.gitSub(), m.st.Stats, m.stateBad)
	}
}

func TestTabKeys(t *testing.T) {
	f := gsMac()
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, f)
	hn.press("@")
	if hn.m.tab() != "git" || hn.m.focus != pView || hn.m.scope().String() != "browse/git" {
		t.Fatalf("@: tab %q focus %v scope %s", hn.m.tab(), hn.m.focus, hn.m.scope())
	}
	hn.mustHave(" @ Git ")
	hn.mustHave("Graph · Branches · PRs")
	if f.count("gitlog") != 1 {
		t.Errorf("gitlog calls %d", f.count("gitlog"))
	}
	hn.press("!")
	if hn.m.tab() != "chats" {
		t.Fatalf("! left tab %q", hn.m.tab())
	}
	hn.mustNot("@ Git")
	// owner, two levels: ] and [ switch view; } and { switch sub-view inside Git and Stats
	type step struct{ tab, sub string }
	for _, w := range []step{{"git", "graph"}, {"stats", "chats"}, {"apps", ""}, {"kit", ""}, {"chats", ""}} {
		hn.press("]")
		if got := (step{hn.m.tab(), hn.m.subName()}); got != w {
			t.Fatalf("] gave %+v, want %+v", got, w)
		}
	}
	hn.press("[", "[", "[", "[") // kit, apps, stats, git
	for _, w := range []step{{"git", "branches"}, {"git", "prs"}, {"git", "graph"}} {
		hn.press("}")
		if got := (step{hn.m.tab(), hn.m.subName()}); got != w {
			t.Fatalf("} gave %+v, want %+v", got, w)
		}
	}
	hn.press("{")
	if hn.m.subName() != "prs" {
		t.Fatalf("{ gave %q", hn.m.subName())
	}
	hn.press("]", "}") // Stats: Chats → Sub-agents; Git keeps PRs
	if got := (step{hn.m.tab(), hn.m.subName()}); got != (step{"stats", "agents"}) {
		t.Fatalf("] } gave %+v", got)
	}
	hn.press("[")
	if got := (step{hn.m.tab(), hn.m.subName()}); got != (step{"git", "prs"}) {
		t.Fatalf("[ back to Git gave %+v (its last sub-view)", got)
	}
	hn.press("!", "}") // the Chats view has no sub-views: } does nothing there
	if hn.m.tab() != "chats" {
		t.Fatalf("} in Chats: tab %q", hn.m.tab())
	}
	hn.press("#")
	if hn.m.tab() != "stats" || hn.m.scope().String() != "browse/stats" {
		t.Fatalf("#: %q %s", hn.m.tab(), hn.m.scope())
	}
	hn.press("$")
	if hn.m.tab() != "apps" || hn.m.scope().String() != "browse/apps" {
		t.Fatalf("$: %q %s", hn.m.tab(), hn.m.scope())
	}
	hn.press("3")
	if hn.m.focus != pChats || hn.m.tab() != "apps" {
		t.Errorf("3: focus %v tab %q", hn.m.focus, hn.m.tab())
	}
	hn.press("enter") // a chat opened from the sidebar shows in the Chats view
	if hn.m.focus != pBox || hn.m.tab() != "chats" {
		t.Errorf("enter: focus %v tab %q", hn.m.focus, hn.m.tab())
	}
	hn.press("esc", "@", "5") // 5 still reaches the box
	if hn.m.focus != pBox || hn.m.tab() != "chats" {
		t.Errorf("5: focus %v tab %q", hn.m.focus, hn.m.tab())
	}
}

func TestTabKeysNotInBox(t *testing.T) {
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, gsMac())
	hn.press("enter") // opens the chat with the box focused
	hn.typeText("@#$![]eTSA")
	if got := hn.m.box.Value(); got != "@#$![]eTSA" || hn.m.tab() != "chats" {
		t.Errorf("box %q, tab %q", got, hn.m.tab())
	}
	hn.press("esc", "3", "/")
	hn.typeText("@#")
	if hn.m.chats.FilterInput.Value() != "@#" || hn.m.tab() != "chats" {
		t.Errorf("filter %q tab %q", hn.m.chats.FilterInput.Value(), hn.m.tab())
	}
}

func TestTabBarPin(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	hn := newHarness(t, 200, 50, Options{StatePath: p}, gsMac())
	hn.press("T")
	if !hn.m.views.TabBar || hn.m.statusMsg != "Tab bar pinned" {
		t.Fatalf("T: bar %v msg %q", hn.m.views.TabBar, hn.m.statusMsg)
	}
	l0 := hn.lines()[0]
	if !strings.Contains(l0, " ! Chats ") || !strings.Contains(l0, "pinned") || !strings.Contains(l0, "No project on this Mac") {
		t.Errorf("tab row: %q", l0)
	}
	assertGrid(t, "pinned", hn.view(), 200, 50)
	if l1 := []rune(hn.lines()[1]); l1[64] != '╭' || l1[199] != '╮' {
		t.Errorf("the chat pane starts one row lower: %q", string(l1))
	}
	hn.press("T")
	if hn.m.views.TabBar || hn.m.statusMsg != "Tab bar unpinned" {
		t.Errorf("T again: %v %q", hn.m.views.TabBar, hn.m.statusMsg)
	}
	if s, _ := loadState(p); s.Views.TabBar {
		t.Error("unpin not saved")
	}
}

// Every new view and state at 80×24 (and 120×40): no line wider than the window, no glyph the design did not measure.
func TestNarrow80(t *testing.T) {
	cases := [][]string{
		{"@"}, {"@", "e"}, {"@", "enter"}, {"@", "c"}, {"@", "}"}, {"@", "}", "e"}, {"@", "}", "enter"}, {"@", "}", "}"}, {"@", "}", "}", "e"}, {"@", "}", "}", "enter"},
		{"#"}, {"#", "e"}, {"#", "o"}, {"#", "A"}, {"#", "A", "e"}, {"$"}, {"$", "r"}, {"$", "e"}, {"T"}, {"S"}, {"@", "?"}, {"#", "ctrl+p"},
	}
	for _, sz := range [][2]int{{80, 24}, {120, 40}} {
		for _, keys := range cases {
			hn := newHarness(t, sz[0], sz[1], Options{StatePath: motionOff(t)}, manyMac())
			hn.press(keys...)
			v := hn.view()
			assertGrid(t, fmt.Sprint(sz[0], keys), v, sz[0], sz[1])
			if bad := foreignGlyphs(v, "┬┴"); len(bad) > 0 {
				t.Errorf("%v: glyphs %q", keys, string(bad))
			}
		}
	}
}

// glyphSet is DESIGN.md §5's text= list, so a frame test refuses any glyph the design did not measure.
// Master's S4 motion glyphs are left out: master's DESIGN.md §5 does not list them (its S4.F1 kept only the Actions row).
func TestGlyphSetIsDesignList(t *testing.T) {
	gs := strings.Replace(glyphSet, "✢✳✶✻✽█▓▒░", "", 1)
	for _, l := range designLines(t) {
		if rest, ok := strings.CutPrefix(l, "Text as `text=`: `"); ok {
			if list, _, _ := strings.Cut(rest, "`"); list != gs {
				t.Errorf("glyphSet %q, DESIGN.md %q", glyphSet, list)
			}
			return
		}
	}
	t.Fatal("no text= line in DESIGN.md")
}

func TestTabRowShortForm(t *testing.T) {
	const five = "  ! Chats   @ Git   # Stats   $ Apps   % Kit  " // 46 cells: 1 in, each tab " key name ", 1 apart (R2.U adds Kit)
	if got := tabRowText("git", 46, "", false); got != five {
		t.Errorf("46: %q", got)
	}
	if got := tabRowText("git", 38, "", false); got != "  !   @ Git   #   $   %  "+strings.Repeat(" ", 13) {
		t.Errorf("38: %q", got)
	}
	if got := tabRowText("stats", 90, "GAMMA on this Mac", true); got != five+strings.Repeat(" ", 18)+"GAMMA on this Mac  pinned " {
		t.Errorf("90: %q", got)
	}
	if got := tabRowText("stats", 58, "GAMMA on this Mac", true); got != five+strings.Repeat(" ", 5)+"pinned " {
		t.Errorf("58: %q", got)
	}
}
