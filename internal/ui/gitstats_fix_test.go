package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// Code check S4 r1 findings (S4.F2).

// #1: opening a Diff leaves the side detail and its slide alone; esc returns to the Graph with the panel as before.
func TestDiffKeepsSideDetail(t *testing.T) {
	for _, motion := range []bool{false, true} {
		p := filepath.Join(t.TempDir(), "state.json")
		if motion {
			p = motionOn(t, "")
		}
		hn := newHarness(t, 200, 50, Options{StatePath: p}, gsMac())
		hn.press("@", "e")
		for hn.m.vw.slide > 0 {
			hn.send(slideMsg{gen: hn.m.vw.slideGen})
		}
		hn.press("enter")
		if !hn.m.vw.diff || hn.m.vw.slide != 0 || hn.m.vw.slideBusy {
			t.Fatalf("motion %v enter: diff %v slide %d busy %v", motion, hn.m.vw.diff, hn.m.vw.slide, hn.m.vw.slideBusy)
		}
		if s, _ := loadState(p); !s.Views.Detail {
			t.Errorf("motion %v: the Diff saved the side detail off", motion)
		}
		hn.press("esc")
		if hn.m.vw.diff || !hn.m.sideShown() || hn.panelLeftAny() < 0 {
			t.Errorf("motion %v esc: diff %v shown %v", motion, hn.m.vw.diff, hn.m.sideShown())
		}
	}
}

// #2: a Stats chat from another project opens with its own project.
func TestStatsOpenUsesRowProject(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(p, []byte(`{"stats":{"scope":"all"}}`), 0o600)
	hn := newHarness(t, 200, 50, Options{StatePath: p}, gsMac())
	hn.press("#", "G") // g1 has no update time: last
	if it, _ := hn.m.selStat(); it.c.ThreadID != "g1" {
		t.Fatalf("selected %+v", it.c)
	}
	hn.press("enter")
	if c := hn.m.chat; c == nil || c.id != "g1" || c.project != "/Users/x/Work/GitHub_Repo/GAMMA" {
		t.Fatalf("opened %+v", hn.m.chat)
	}
	hn.mustHave("~/Work/GitHub_Repo/GAMMA")
}

// #3: r while the MCP check runs starts no second claude mcp list.
func TestAppsDeepRunsOnce(t *testing.T) {
	f := gsMac()
	f.gs.deepGate = make(chan struct{})
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, f)
	hn.press("$", "r", "r")
	if n := f.count("apps:deep"); n != 1 {
		t.Fatalf("deep calls %d: %v", n, f.calls)
	}
	hn.mustHave("Checking MCP servers on this Mac…")
	close(f.gs.deepGate)
	hn.settle()
	hn.mustHave("1 connected, 1 need login, 1 failed")
}

// #4: "+N more lines" counts exactly the lines the panel hides.
func TestSideMoreLinesCount(t *testing.T) {
	f := gsMac()
	f.gs.details = map[string]data.CommitDetail{"731fc0de": {Hash: "731fc0de", Message: "Subject\n\n" + strings.Repeat("Body line.\n", 60)}}
	hn := newHarness(t, 120, 40, Options{StatePath: motionOff(t)}, f)
	hn.press("@", "e")
	hn.send(settleMsg{gen: hn.m.vw.settleGen})
	// 35 panel rows. Lines: subject (2, wrapped), author and date (2), refs, blank, "Made in chat", "No chat…", blank (9),
	// 60 body lines, blank, "Files  0 changed" = 71; shown 35-2 = 33, so 38 are hidden.
	hn.mustHave("+38 more lines")
	hn.mustHave("enter shows the full diff")
}

// S4.F3: check counts (spec e1 "✕ 42", "✕ failing, 42 checks") and branch bases with the guess mark.
func countsMac() *fakeBE {
	f := gsMac()
	prs := append([]data.PR(nil), specPRs...)
	prs[1].ChecksPassed, prs[1].ChecksFailed, prs[1].ChecksPending = 30, 3, 2 // #12, fail
	prs[2].ChecksPassed = 1                                                   // #11, pass
	f.gs.prs.PRs = prs
	bs := append([]data.Branch(nil), specBranches...)
	bs[3].Base = "main"                        // RankViaAPI_branch, from a PR
	bs[4].Base, bs[4].BaseGuess = "main", true // gazup-kison-new-features, guessed
	bs[2].Base, bs[2].BaseGuess = "main", true // backup/…
	f.gs.log.Branches = bs
	f.gs.logs["RankViaAPI_branch"] = data.GitLog{Commits: devCommits()}
	return f
}

func TestPRCheckCounts(t *testing.T) {
	hn := gitHarness(t, 200, 50, countsMac(), Options{StatePath: motionOff(t)}, "}", "}")
	hn.selectPR(12)
	if r := hn.rowOf("#12 "); !strings.Contains(r, " open    ✕ 35  ") {
		t.Errorf("row %q", r)
	}
	if r := hn.rowOf("#11 "); !strings.Contains(r, "✓ 1   ") {
		t.Errorf("one check: %q", r)
	}
	if got := hn.detailRow(1); !strings.Contains(got, "checks ✕ failing, 35 checks  review") {
		t.Errorf("detail %q", got)
	}
	hn.press("e")
	hn.mustHave("checks    ✕ failing, 35 checks")
	hn.mustHave("          30 passed, 3 failed, 2 pending")
	hn.selectPR(11)
	hn.mustHave("checks    ✓ passing, 1 check ") // the space rules out "1 checks"
	hn.mustNot("1 checks")
	hn.selectPR(7) // no rollup: no count
	hn.mustHave("checks    none")
	golden(t, "counts-prs-200", hn.view())
	h80 := gitHarness(t, 80, 24, countsMac(), Options{StatePath: motionOff(t)}, "}", "}")
	if r := h80.rowOf("#12 "); !strings.Contains(r, " open    ✕ ") || strings.Contains(r, "35") {
		t.Errorf("80: the count is a wide column: %q", r)
	}
}

func TestBranchBase(t *testing.T) {
	hn := gitHarness(t, 200, 50, countsMac(), Options{StatePath: motionOff(t)}, "}")
	hn.mustHave("base")
	if r := hn.rowOf("RankViaAPI_branch "); !strings.Contains(r, " main ") || strings.Contains(r, "(guess)") {
		t.Errorf("PR base row %q", r)
	}
	if r := hn.rowOf("gazup-kison-new-features "); !strings.Contains(r, " main (guess) ") {
		t.Errorf("guessed base row %q", r)
	}
	golden(t, "counts-branches-200", hn.view())
	for range 4 {
		hn.press("j")
	}
	hn.press("e")
	hn.mustHave("base      main (guess)")
	hn.press("e", "k", "enter") // RankViaAPI_branch's graph
	hn.mustHave("RankViaAPI_branch: 2 commits shown, base main  ·  esc shows all")
	h80 := gitHarness(t, 80, 24, countsMac(), Options{StatePath: motionOff(t)}, "}")
	if r := h80.rowOf("gazup-kison-new-f"); strings.Contains(r, "main") {
		t.Errorf("80: base is a wide column: %q", r)
	}
}

// S4.F3 (design S1.7.F1, strips n): the one-branch label gives way by whole fields, never inside the base clause.
func TestOneBranchLabel(t *testing.T) {
	for _, c := range []struct {
		name, base string
		guess      bool
		w          int
		want       string
	}{
		{"RankViaAPI_branch", "dev", false, 130, "RankViaAPI_branch: 300 commits shown, base dev  ·  esc shows all"},
		{"RankViaAPI_branch", "dev", false, 76, "RankViaAPI_branch: 300 commits shown, base dev  ·  esc shows all"},
		{"RankViaAPI_branch", "dev", false, 42, "RankViaAPI_branch: 300 commits, base dev"},
		{"RankViaAPI_branch", "dev", false, 30, "RankViaAPI_branch: 300 commits"},
		{"RankViaAPI_branch", "dev", false, 24, "RankViaAPI…: 300 commits"},
		{"zar/col", "dev", true, 130, "zar/col: 300 commits shown, base dev (guess)  ·  esc shows all"},
		{"zar/col", "dev", true, 76, "zar/col: 300 commits shown, base dev (guess)  ·  esc shows all"},
		{"zar/col", "dev", true, 42, "zar/col: 300 commits, base dev (guess)"},
		{"zar/col", "dev", true, 30, "zar/col: 300 commits"},
		{"zar/col", "dev", true, 24, "zar/col: 300 commits"},
		{"workbuilder-fixes-2026-11-20", "main", true, 130, "workbuilder-fixes-2026-11-20: 300 commits shown, base main (guess)  ·  esc shows all"},
		{"workbuilder-fixes-2026-11-20", "main", true, 76, "workbuilder-fixes-2026-11-20: 300 commits shown, base main (guess)"},
		{"workbuilder-fixes-2026-11-20", "main", true, 42, "workbuild…: 300 commits, base main (guess)"},
		{"workbuilder-fixes-2026-11-20", "main", true, 30, "workbuilder-fixe…: 300 commits"},
		{"workbuilder-fixes-2026-11-20", "main", true, 24, "workbuilde…: 300 commits"},
		{"layoutMike", "", false, 130, "layoutMike: 300 commits shown  ·  esc shows all"},
		{"layoutMike", "", false, 76, "layoutMike: 300 commits shown  ·  esc shows all"},
		{"layoutMike", "", false, 42, "layoutMike: 300 commits shown"},
		{"layoutMike", "", false, 30, "layoutMike: 300 commits shown"},
		{"layoutMike", "", false, 24, "layoutMike: 300 commits"},
	} {
		if got := oneLabel(data.Branch{Name: c.name, Base: c.base, BaseGuess: c.guess}, 300, "esc", c.w); got != c.want {
			t.Errorf("%s at %d:\n got %q\nwant %q", c.name, c.w, got, c.want)
		}
	}
	hn := gitHarness(t, 80, 24, countsMac(), Options{StatePath: motionOff(t)}, "}")
	for range 3 {
		hn.press("j")
	}
	hn.press("enter") // RankViaAPI_branch's graph, label room 42 at 80 columns
	hn.mustHave("RankViaAPI_branch: 2 commits, base main ")
	// at 82 columns the room is 44 and the full label (45 cells) is w-5: it gives way, the box never cuts it
	hn = gitHarness(t, 82, 24, countsMac(), Options{StatePath: motionOff(t)}, "}")
	hn.press("j", "j", "j", "enter")
	hn.mustHave("RankViaAPI_branch: 2 commits, base main ")
}

// S4.F4 (design S1.7): the base column shows from list width 120, so at 100-119 the age stays on the row.
func TestBranchBaseColumnFrom120(t *testing.T) {
	b := data.Branch{Name: "gazup-kison-new-features", Upstream: "origin/gazup-kison-new-features", Base: "main", BaseGuess: true, Subject: "Vacokad Zubek lamuv", When: t0}
	for iw, base := range map[int]bool{100: false, 119: false, 120: true, 134: true} {
		d := rowDelegate{now: t0, vd: viewDraw{wide: true, base: iw >= 120}}
		r := d.branchRow(branchItem{b: b}, iw, false)
		if rlen(r) != iw || strings.Contains(r, "main (guess)") != base || !strings.HasSuffix(strings.TrimRight(r, " "), "now") {
			t.Errorf("%d: %q", iw, r)
		}
	}
	hn := gitHarness(t, 200, 50, countsMac(), Options{StatePath: motionOff(t)}, "}")
	hn.mustHave("upstream    base            worktree")
	hn.send(sizeMsg(150, 40)) // list width 104: no base column, no base header
	hn.mustNot("main (guess)")
	hn.mustNot("upstream    base")
	hn.press("j", "j", "j", "j", "e") // below 120 the side panel still names it
	hn.mustHave("base      main (guess)")
}

// M18: Stats reads again on the selected machine's poll tick (4.3.c).
func TestStatsPollRefreshes(t *testing.T) {
	f := gsMac()
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, f)
	hn.press("#")
	n := f.count("chatstats")
	hn.tick(tkSide)
	if f.count("chatstats") != n+1 {
		t.Errorf("poll: %d → %d", n, f.count("chatstats"))
	}
}

// M21: the chat log folds so the "+N more" line and the hint still fit the room.
func TestChatLogFoldFitsRoom(t *testing.T) {
	var links []data.ChatLink
	for i := range 4 {
		links = append(links, data.ChatLink{ThreadID: "a", ThreadTitle: "Lepuba Nomesag PR Tecore", Run: 9, Action: "made", Agent: fmt.Sprintf("Agent %d", i)})
	}
	var out [][]seg
	add := func(ss ...seg) { out = append(out, ss) }
	m := newHarness(t, 80, 24, Options{StatePath: motionOff(t)}, gsMac()).m
	folded := m.chatLog(add, func() int { return len(out) }, links, 0, 40, []seg{{t: "c opens it"}}, 10, 0, 0)
	if !folded || len(out) != 10 || segText(out[8]) != "+1 more entry" {
		var ls []string
		for _, l := range out {
			ls = append(ls, segText(l))
		}
		t.Errorf("folded %v, %d lines:\n%s", folded, len(out), strings.Join(ls, "\n"))
	}
}

// M22: a merge subject's PR number is its last "(#N)".
func TestPRNumber(t *testing.T) {
	for s, want := range map[string]int{"Fix (#3) for the cache (#45)": 45, "Merge pull request #16 from AcmexAI/x": 16, "push": 0} {
		if got := prNumber(s); got != want {
			t.Errorf("%q: %d, want %d", s, got, want)
		}
	}
}

// M24: esc in a view clears a kept filter before it leaves the view.
func TestViewEscClearsFilter(t *testing.T) {
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, gsMac())
	hn.press("@", "/")
	hn.typeText("push")
	hn.press("enter", "esc")
	if hn.m.tab() != "git" || hn.m.vw.gitL.FilterState() != 0 {
		t.Errorf("tab %q filter %v", hn.m.tab(), hn.m.vw.gitL.FilterState())
	}
}

// M25: switching view starts on the list: no Diff, no branch graph, no peek (4.9.a).
func TestViewSwitchStartsOnList(t *testing.T) {
	hn := newHarness(t, 80, 24, Options{StatePath: motionOff(t)}, gsMac())
	hn.press("@", "enter", "#", "@")
	if hn.m.vw.diff {
		t.Error("the Diff came back")
	}
	hn.press("}", "enter", "#", "@")
	if hn.m.vw.bref != "" {
		t.Errorf("branch graph %q came back", hn.m.vw.bref)
	}
	hn.press("e", "]", "[")
	if hn.m.vw.peek || hn.m.sideShown() {
		t.Error("the peek came back")
	}
}

// M13: the Sub-agents total leaves "in parent" rows out, so its cost stays priced.
func TestSubAgentTotalSkipsParent(t *testing.T) {
	hn := newHarness(t, 200, 50, Options{StatePath: motionOff(t)}, gsMac())
	hn.press("#", "A")
	var total string
	for _, l := range hn.lines() {
		if strings.Contains(l, "Total  4 agents") {
			total = l
		}
	}
	if !strings.Contains(total, "~$4.83") {
		t.Errorf("total %q", total)
	}
}

// QA S5 r2 #4: a commit younger than a minute reads "now", never "now ago", in the side panel and the detail area.
func TestAgoNow(t *testing.T) {
	for _, w := range []int{80, 120} {
		f := gsMac()
		f.gs.log.Commits = append([]data.Commit(nil), f.gs.log.Commits...)
		f.gs.log.Commits[0].When = specNow.Add(-10 * time.Second)
		hn := newHarness(t, w, 40, Options{StatePath: motionOff(t)}, f)
		hn.now = specNow
		hn.press("@", "e")
		hn.send(settleMsg{gen: hn.m.vw.settleGen})
		hn.settle()
		if hn.has("now ago") || !hn.has(", now") {
			t.Errorf("width %d: want \", now\" and no \"now ago\":\n%s", w, hn.view())
		}
	}
}
