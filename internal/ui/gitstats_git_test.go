package ui

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// Git view: Graph, Diff, Branches, PRs (plan 4.2, checks 4.a).

// gitHarness opens Git on the spec data at w×h, the clock at the spec page's read, the zone the page draws in.
func gitHarness(t *testing.T, w, h int, f *fakeBE, o Options, keys ...string) *harness {
	t.Helper()
	hn := newHarness(t, w, h, o, f)
	hn.now = specNow
	hn.press("@")
	hn.press(keys...)
	return hn
}

// selectHash moves the Graph cursor to the commit with hash h.
func (h *harness) selectHash(hash string) {
	h.t.Helper()
	h.press("g")
	for range 400 {
		if c, ok := h.m.selCommit(); ok && c.Hash == hash {
			return
		}
		h.press("j")
	}
	h.t.Fatalf("no commit %s", hash)
}

// selectPR moves the PRs cursor to PR #n.
func (h *harness) selectPR(n int) {
	h.t.Helper()
	h.press("g")
	for range 100 {
		if p, ok := h.m.selPR(); ok && p.Number == n {
			return
		}
		h.press("j")
	}
	h.t.Fatalf("no PR #%d", n)
}

// detailRow is the detail area's line n (0-2) as plain text: the line after the gutter, trailing spaces trimmed.
func (h *harness) detailRow(n int) string {
	h.t.Helper()
	ls := h.lines()
	for i, l := range ls {
		if strings.HasPrefix(strings.TrimLeft(string([]rune(l)[h.m.sidebarWidthNow():]), " "), "├") {
			r := []rune(ls[i+1+n])[h.m.sidebarWidthNow()+2:]
			return strings.TrimRight(strings.TrimSuffix(strings.TrimRight(string(r), " "), "│"), " ")
		}
	}
	h.t.Fatalf("no detail area:\n%s", h.view())
	return ""
}

func (m Model) sidebarWidthNow() int {
	if m.collapsed() {
		return 0
	}
	return m.sidebarWidth()
}

func TestGitGraphGolden(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}} {
		hn := gitHarness(t, sz[0], sz[1], gsMac(), Options{StatePath: motionOff(t)})
		hn.selectHash("3212c0de")
		v := hn.view()
		assertGrid(t, "graph", v, sz[0], sz[1])
		if bad := foreignGlyphs(v, "┬┴"); len(bad) > 0 { // ┬ ┴: the S2 glyph question is still open (DESIGN.md §5)
			t.Errorf("glyphs outside DESIGN.md §5: %q", string(bad))
		}
		golden(t, "git-graph-"+itoa(sz[0]), v)
	}
	hn := gitHarness(t, 200, 50, gsMac(), Options{StatePath: motionOff(t)})
	hn.mustHave("Git  Graph · Branches · PRs")
	hn.mustHave("chat links: 2 of 60  ·  checked 0s ago")
	hn.mustHave("Workbuilder: lura Remy ketuha")
	hn.selectHash("671dc0de")
	hn.mustHave(" Koh Gobu to Workbuild…  ") // the made-in column, 24 cells from cw 100
}

func itoa(n int) string { return fmt.Sprint(n) }

func TestGitDiffBackAndCopy(t *testing.T) {
	var clip bytes.Buffer
	f := gsMac()
	f.gs.details = map[string]data.CommitDetail{"5d1bc0de": {Hash: "5d1bc0de", Author: "Michael DOE", Message: "Refuzuci vehin: koh Red Harbor\n\nAnd a body.", Files: []data.FileDiff{
		{Path: "GAMexp/frontend/src/assets/logos/customers/plastiform.png", Binary: true},
		{Path: "GAMexp/frontend/src/components/Logos.tsx", Added: 3, Deleted: 1, Patch: "diff --git a/x b/x\nindex 1..2\n--- a/x\n+++ b/x\n@@ -1,2 +1,4 @@\n context\n-old line\n+new line\n+another"},
	}}}
	hn := gitHarness(t, 80, 24, f, Options{Clip: &clip})
	hn.selectHash("5d1bc0de")
	hn.press("enter")
	if !hn.m.vw.diff || f.count("commit:5d1bc0de") != 1 {
		t.Fatalf("enter: diff %v, calls %v", hn.m.vw.diff, f.calls)
	}
	hn.mustHave("Git  Graph › diff 5d1bc0de")
	hn.mustHave("2 files  +3 -1  ·  1 binary")
	hn.mustHave("binary file, not shown")
	hn.mustHave("@@ -1,2 +1,4 @@")
	hn.mustHave("+new line")
	hn.mustNot("index 1..2")
	hn.mustHave("no chat linked to this commit")
	assertGrid(t, "diff", hn.view(), 80, 24)
	hn.press("y")
	want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("5d1bc0de")) + "\a"
	if clip.String() != want || hn.m.statusMsg != "copied 5d1bc0d" {
		t.Errorf("y: clip %q msg %q", clip.String(), hn.m.statusMsg)
	}
	hn.press("esc")
	if hn.m.vw.diff || hn.m.tab() != "git" {
		t.Errorf("esc: diff %v tab %q", hn.m.vw.diff, hn.m.tab())
	}
	hn.mustHave("Git  Graph · Branches · PRs")
	hn.press("esc") // nothing left to close: back to Chats
	if hn.m.tab() != "chats" {
		t.Errorf("second esc: tab %q", hn.m.tab())
	}
}

func TestGitChatJump(t *testing.T) {
	f := gsMac()
	hn := gitHarness(t, 200, 50, f, Options{StatePath: motionOff(t)})
	hn.selectHash("2c10c0de")
	hn.press("c")
	if hn.m.statusMsg != "no chat linked to this commit" || hn.m.tab() != "git" {
		t.Fatalf("unlinked c: %q %q", hn.m.statusMsg, hn.m.tab())
	}
	hn.selectHash("671dc0de")
	hn.press("c")
	if c := hn.m.chat; c == nil || c.id != "thr-add-user" || label(c.be) != data.LocalLabel || hn.m.tab() != "chats" || hn.m.focus != pBox {
		t.Fatalf("linked c: chat %+v tab %q focus %v", hn.m.chat, hn.m.tab(), hn.m.focus)
	}
}

func TestPRRowsGolden(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}} {
		hn := gitHarness(t, sz[0], sz[1], gsMac(), Options{StatePath: motionOff(t)}, "}", "}")
		hn.selectPR(12)
		v := hn.view()
		assertGrid(t, "prs", v, sz[0], sz[1])
		if bad := foreignGlyphs(v, ""); len(bad) > 0 {
			t.Errorf("glyphs: %q", string(bad))
		}
		golden(t, "git-prs-"+itoa(sz[0]), v)
	}
	hn := gitHarness(t, 200, 50, gsMac(), Options{StatePath: motionOff(t)}, "}", "}")
	for _, s := range []string{"#12  open", "#9   draft", "#13  merged", "#4   closed", "#11  merged  ✓", "#12  open    ✕", "#9   draft   ◌", " RankViaAPI_branch → features", " Rivalsee vs Acmex Product Gaps", "6 PRs from gh  ·  checked 0s ago"} {
		hn.mustHave(s)
	}
	ls := hn.lines()
	open := strings.Index(hn.view(), "#7 ")
	if merged := strings.Index(hn.view(), "#13 "); open < 0 || merged < open || len(ls) == 0 {
		t.Error("open PRs are not first")
	}
}

func TestPRMadeRow(t *testing.T) {
	hn := gitHarness(t, 80, 24, gsMac(), Options{StatePath: motionOff(t)}, "}", "}")
	hn.selectPR(12)
	if got := hn.detailRow(2); got != "made in: Rivalsee vs Acmex Product Gaps" {
		t.Errorf("80×24: %q", got)
	}
	hn.send(sizeMsg(120, 40))
	if got := hn.detailRow(2); got != "made in: Rivalsee vs Acmex Product Gaps  c opens it  w opens the PR" {
		t.Errorf("120×40: %q", got)
	}
	links := []data.ChatLink{{ThreadID: "x", ThreadTitle: "Rivalsee vs Acmex Product Gaps"}}
	full := "made in: Rivalsee vs Acmex Product Gaps  c opens it  w opens the PR"
	for w, want := range map[int]string{
		rlen(full) - 1: "made in: Rivalsee vs Acmex Product Gaps  c opens it",
		44:             "made in: Rivalsee vs Acmex Product Gaps",
		38:             "made in: Rivalsee vs Acmex Product Ga…",
		30:             "made in: Rivalsee vs Acmex Pr…",
	} {
		if got := segText(prMadeRow(links, w)); got != want {
			t.Errorf("#12 at %d: %q, want %q", w, got, want)
		}
	}
	for w, want := range map[int]string{44: "no chat linked to this PR  w opens the PR", 30: "no chat linked to this PR", 20: "no chat linked to t…"} {
		if got := segText(prMadeRow(nil, w)); got != want {
			t.Errorf("#13 at %d: %q, want %q", w, got, want)
		}
	}
	for w := 10; w <= 80; w++ { // no row ends in a partial hint
		for _, l := range [][]data.ChatLink{links, nil} {
			got := segText(prMadeRow(l, w))
			if rlen(got) > w || strings.HasSuffix(got, "  c") || strings.HasSuffix(got, "  w") || strings.HasSuffix(got, "opens…") {
				t.Errorf("at %d: %q", w, got)
			}
		}
	}
	hn.selectPR(13)
	hn.press("c")
	if hn.m.statusMsg != "no chat linked to this PR" || hn.m.tab() != "git" {
		t.Errorf("c on #13: %q %q", hn.m.statusMsg, hn.m.tab())
	}
	hn.selectPR(12)
	hn.press("c")
	if hn.m.chat == nil || hn.m.chat.id != "thr-pr12" {
		t.Errorf("c on #12: %+v", hn.m.chat)
	}
}

func TestDiffHeaderLink(t *testing.T) {
	for _, c := range []struct {
		w, h int
		want string
	}{
		{80, 24, "made in: Kelera Batemujab Sa…  run 2 (guess)"},
		{120, 40, "made in: Kelera Batemujab Sasilu L…  run 2 (guess: chats shared this checkout)"},
	} {
		hn := gitHarness(t, c.w, c.h, gsMac(), Options{StatePath: motionOff(t)})
		hn.selectHash("3212c0de")
		hn.press("enter")
		if got := strings.TrimRight(stripPlain(hn.m.vw.dvp.View()), " \n"); !strings.Contains(got, c.want+"\n") && !strings.Contains(got, c.want+" ") {
			t.Errorf("%d×%d: header lacks %q:\n%s", c.w, c.h, c.want, got)
		}
		if hn.m.vw.dvp.Width != map[int]int{80: 44, 120: 78}[c.w] {
			t.Errorf("viewport width %d", hn.m.vw.dvp.Width)
		}
	}
	hn := gitHarness(t, 80, 24, gsMac(), Options{StatePath: motionOff(t)})
	hn.selectHash("2c10c0de")
	hn.press("enter")
	hn.mustHave("no chat linked to this commit")
}

// The chat row's give-way (tie-breaker-1): the title is cut while 8 cells of it stay, then the mark takes "(guess)".
func TestLinkRowGiveWay(t *testing.T) {
	links := []data.ChatLink{{ThreadID: "x", ThreadTitle: "Kelera Batemujab Sasilu Leporo", Run: 2, Guess: true}}
	for w, want := range map[int]string{
		60: "made in: Kelera …  run 2 (guess: chats shared this checkout)", // 8 cells of title stay: full mark
		59: "made in: Kelera Batemujab Sasilu Leporo  run 2 (guess)",       // 7 would stay: the mark shortens instead
		44: "made in: Kelera Batemujab Sa…  run 2 (guess)",
		93: "made in: Kelera Batemujab Sasilu Leporo  run 2 (guess: chats shared this checkout)",
		94: "made in: Kelera Batemujab Sasilu Leporo  run 2 (guess: chats shared this checkout)  c opens it",
	} {
		if got := segText(linkRow(links, w)); got != want {
			t.Errorf("%d: %q, want %q", w, got, want)
		}
	}
	links[0].Guess = false
	if got := segText(linkRow(links, 51)); got != "made in: Kelera Batemujab Sasilu Leporo  run 2  c…" && got != "made in: Kelera Batemujab Sasilu Leporo  run 2" {
		t.Errorf("no guess at 51: %q", got)
	}
}

func TestPRFallbackNote(t *testing.T) {
	f := gsMac()
	f.gs.prs = data.PRList{PRs: []data.PR{{Number: 12, Title: "Bireru AI Zigenuseg", State: "OPEN", ThreadID: "thr-pr12", ThreadTitle: "Rivalsee vs Acmex Product Gaps"}}, Source: "t3", Note: "gh is not signed in on this Mac"}
	hn := gitHarness(t, 200, 50, f, Options{StatePath: motionOff(t)}, "}", "}")
	hn.mustHave("1 PRs from chats  ·  gh is not signed in on this Mac")
	hn.mustNot("checks")
	hn.mustHave("made in chat")
	f.gs.prs = data.PRList{}
	hn.press("r")
	hn.mustHave("No PRs.")
}

func TestBranchEnterFilters(t *testing.T) {
	f := gsMac()
	hn := gitHarness(t, 200, 50, f, Options{StatePath: motionOff(t)}, "}")
	hn.mustHave("Local  5")
	hn.mustHave("Remote  3")
	hn.mustHave("↑133 ↓13")
	hn.mustHave("gone")
	hn.mustHave("8 branches  ·  checked 0s ago")
	if b, ok := hn.m.selBranch(); !ok || b.Name != "dev" {
		t.Fatalf("cursor starts on %+v (headings are skipped)", b)
	}
	hn.press("enter")
	if hn.m.gitSub() != "graph" || hn.m.vw.bref != "dev" || f.count("gitlog") != 2 {
		t.Fatalf("enter: sub %q ref %q calls %v", hn.m.gitSub(), hn.m.vw.bref, f.calls)
	}
	hn.mustHave("Git  Graph · dev · Branches · PRs")
	n := len(devCommits())
	hn.mustHave(fmt.Sprintf("dev: %d commits shown  ·  esc shows all", n))
	if got := len(hn.m.vw.gitL.Items()); got != n {
		t.Errorf("dev's graph has %d commits, want %d", got, n)
	}
	hn.press("esc")
	hn.mustHave("Git  Graph · Branches · PRs")
	if got := len(hn.m.vw.gitL.Items()); got != 60 {
		t.Errorf("all branches: %d commits", got)
	}
}

func TestGitStates(t *testing.T) {
	f := gsMac()
	f.gs.logGate = make(chan struct{})
	hn := gitHarness(t, 80, 24, f, Options{StatePath: motionOff(t)})
	hn.mustHave("Loading No project commits…")
	close(f.gs.logGate)
	hn.settle()
	hn.mustHave("Git  Graph")

	f = gsMac()
	f.gs.log = data.GitLog{NotRepo: true}
	gitHarness(t, 80, 24, f, Options{StatePath: motionOff(t)}).mustHave("No project is not a git repository.")

	f = gsMac()
	f.gs.log = data.GitLog{}
	gitHarness(t, 80, 24, f, Options{StatePath: motionOff(t)}).mustHave("No commits yet.")

	f = gsMac()
	f.gs.logErr = errors.New("devbox answered: unknown verb gitlog")
	f.mc = data.Machine{Label: "devbox", Remote: true, Reachable: true}
	hn = gitHarness(t, 120, 40, f, Options{StatePath: motionOff(t)})
	hn.mustHave("Git unavailable on devbox.")
	hn.mustHave("devbox answered: unknown verb gitlog")
	hn.mustHave("devbox runs an older tec-h. Install the new one there.")
	if !strings.Contains(hn.lines()[39], "r try again") {
		t.Errorf("key row: %q", hn.lines()[39])
	}

	f = gsMac()
	f.gs.log.Truncated = true
	hn = gitHarness(t, 200, 50, f, Options{StatePath: motionOff(t)}, "G")
	hn.mustHave("Newest 300 commits shown. Older history: git log in a terminal.")
}

func TestGitHostileTextStaysInItsCell(t *testing.T) {
	f := gsMac()
	f.gs.log.Commits = []data.Commit{{Hash: "abcdef12", Author: "x\x1b[31m", Subject: "evil\nsubject\twith\x1b]52;c;AAAA\a", When: time.Unix(1795969452, 0), Refs: []string{"main\x1b"}}}
	hn := gitHarness(t, 80, 24, f, Options{StatePath: motionOff(t)})
	v := hn.view()
	if strings.ContainsAny(v, "\x1b\a\t") {
		t.Errorf("control bytes reached the frame: %q", v)
	}
	assertGrid(t, "hostile", v, 80, 24)
}
