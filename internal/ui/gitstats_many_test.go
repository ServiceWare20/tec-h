package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// Several chats per commit and per PR (plan 4.11, S2.X; checks 4.11.e).

func lk(id, title string, run int, at time.Time, o ...func(*data.ChatLink)) data.ChatLink {
	l := data.ChatLink{ThreadID: id, ThreadTitle: title, Run: run, Action: "made", At: at, Checkout: "repo root"}
	for _, f := range o {
		f(&l)
	}
	return l
}

func agent(name string) func(*data.ChatLink) { return func(l *data.ChatLink) { l.Agent = name } }

func guess(l *data.ChatLink) { l.Guess = true }

var tMany = time.Unix(1795353363, 0)

// manyMac is gsMac with the S2.X shapes on real commit rows: 3 chats, a chat and its sub-agent, 7 entries of A and 1 of B
// past the cap, and the 3212c0de tie.
func manyMac() *fakeBE {
	f := gsMac()
	cs := append([]data.Commit(nil), specCommits...)
	set := func(h string, more int, ls ...data.ChatLink) {
		for i := range cs {
			if cs[i].Hash == h {
				cs[i].Links, cs[i].LinksMore = ls, more
			}
		}
	}
	set("2c10c0de", 0, lk("cA", "Lepuba Nomesag PR Tecore", 9, tMany), lk("cB", "Rivalsee vs Acmex Product Gaps", 47, tMany.Add(time.Minute)), lk("cC", "Cipi Workbuilder", 15, tMany.Add(2*time.Minute)))
	set("d93cc0de", 0, lk("cA", "Lepuba Nomesag PR Tecore", 9, tMany), lk("cA", "Lepuba Nomesag PR Tecore", 9, tMany, agent("Plan check ACM-512")))
	var sevenA []data.ChatLink
	for i := range 7 {
		a := ""
		if i > 0 {
			a = fmt.Sprintf("Plan check r%d ACM-512", i)
		}
		sevenA = append(sevenA, lk("cA", "Lepuba Nomesag PR Tecore", 9, tMany, agent(a), func(l *data.ChatLink) { l.Action, l.Checkout = "pr-merged", "" }))
	}
	set("b133c0de", 1, append(sevenA, lk("cB", "Rivalsee vs Acmex Product Gaps", 47, tMany, func(l *data.ChatLink) { l.Action, l.Checkout = "pr-merged", "" }))...)
	set("4713c0de", 0, lk("cA", "Lepuba Nomesag PR Tecore", 9, tMany), lk("cA", "Lepuba Nomesag PR Tecore", 9, tMany, agent("Engineer ACM-512")), lk("cB", "Rivalsee vs Acmex Product Gaps", 47, tMany))
	set("3212c0de", 0, lk("thr-remove-dash", "Kelera Batemujab Sasilu Leporo", 2, tMany, guess), lk("thr-refine", "Gukuri Gull Nifihed and Sesised Tapete", 75, tMany, guess))
	f.gs.log.Commits = cs
	prs := append([]data.PR(nil), specPRs...)
	prs[0].Chats = []data.ChatLink{{ThreadID: "p1", ThreadTitle: "Compact Row Totals and Extended Sorting", Run: 9, Action: "agent", At: tMany}, {ThreadID: "p2", ThreadTitle: "Mozaber Mab Bena Fimujapi", Run: 16, Action: "agent", At: tMany.Add(5 * time.Minute)}}
	prs[1].Chats = []data.ChatLink{{ThreadID: "thr-pr12", ThreadTitle: "Rivalsee vs Acmex Product Gaps", Run: 28, Action: "opened", At: tMany}, {ThreadID: "thr-pr12", ThreadTitle: "Rivalsee vs Acmex Product Gaps", Run: 28, Action: "opened", At: tMany, Agent: "30-Filoha RankViaAPI Jamu"}}
	f.gs.prs.PRs = prs
	return f
}

// rowOf is the Graph row of the commit (by its subject's start) as plain text.
func (h *harness) rowOf(subject string) string {
	h.t.Helper()
	for _, l := range h.lines() {
		if strings.Contains(l, subject) {
			return l
		}
	}
	h.t.Fatalf("no row %q:\n%s", subject, h.view())
	return ""
}

func TestGraphManyChats(t *testing.T) {
	hn := gitHarness(t, 200, 50, manyMac(), Options{StatePath: motionOff(t)})
	if r := hn.rowOf("push  "); !strings.Contains(r, " Lepuba Nomesag PR … +2") { // 24 cells: the title gives way to " +2"
		t.Errorf("3 chats: %q", r)
	}
	if r := hn.rowOf("Jugu subona on dev  "); !strings.Contains(r, " Lepuba Nomesag PR Tec…  ") || strings.Contains(r, "+") {
		t.Errorf("a chat and its sub-agent: %q", r)
	}
	if r := hn.rowOf("ci: bump the actions"); !strings.Contains(r, " Lepuba Nomesag PR … +1") {
		t.Errorf("7 A + 1 B past the cap: %q", r)
	}
	for _, c := range []struct {
		w, h     int
		row, dif string
	}{
		{120, 40, "made in: Kelera Batemujab Sasilu… +1  run 2 (guess: chats shared this checkout)", "made in: Kelera Batemujab Sasil… +1  run 2 (guess: chats shared this checkout)"},
		{80, 24, "made in: Kelera Batemujab … +1  run 2 (guess)", "made in: Kelera Batemujab… +1  run 2 (guess)"},
	} {
		hn := gitHarness(t, c.w, c.h, manyMac(), Options{StatePath: motionOff(t)})
		hn.selectHash("3212c0de")
		if got := hn.detailRow(2); got != c.row {
			t.Errorf("%d detail row %q, want %q", c.w, got, c.row)
		}
		hn.press("enter")
		if !strings.Contains(stripPlain(hn.m.vw.dvp.View()), c.dif) {
			t.Errorf("%d Diff header lacks %q:\n%s", c.w, c.dif, hn.m.vw.dvp.View())
		}
	}
	for w, want := range map[int]string{133: "made in: Kelera Batemujab Sasilu Leporo +1  run 2 (guess: chats shared this checkout)  c lists them"} {
		l := manyMac().gs.log.Commits
		for _, c := range l {
			if c.Hash == "3212c0de" {
				if got := segText(linkRow(c.ChatLinks(), w)); got != want {
					t.Errorf("%d: %q", w, got)
				}
			}
		}
	}
	links := []data.ChatLink{lk("a", "Lepuba Nomesag PR Tecore", 9, tMany)} // one chat, no guess: the hint at full width
	if got := segText(linkRow(links, 80)); got != "made in: Lepuba Nomesag PR Tecore  run 9  c opens it" {
		t.Errorf("one chat: %q", got)
	}
	hn = gitHarness(t, 200, 50, manyMac(), Options{StatePath: motionOff(t)})
	hn.mustHave("chat links: 6 of 60") // commits with at least one link
	for _, sz := range [][2]int{{80, 24}, {200, 50}} {
		hn := gitHarness(t, sz[0], sz[1], manyMac(), Options{StatePath: motionOff(t)})
		hn.selectHash("3212c0de")
		golden(t, fmt.Sprintf("many-graph-%d", sz[0]), hn.view())
	}
}

func TestChatPick(t *testing.T) {
	f := manyMac()
	hn := gitHarness(t, 200, 50, f, Options{StatePath: motionOff(t)})
	hn.selectHash("2c10c0de")
	hn.press("c")
	p := hn.m.vw.cpick
	if p == nil || len(p.links) != 3 || p.links[0].ThreadID != "cA" || p.links[1].ThreadID != "cB" || p.links[2].ThreadID != "cC" || hn.m.scope().String() != "overlay/picker" {
		t.Fatalf("c on 3 chats: %+v scope %s", p, hn.m.scope())
	}
	hn.mustHave("Chats that made 2c10c0de")
	hn.mustHave("3 chats")
	if !strings.HasPrefix(hn.lines()[49], " j/k move  enter open chat  esc close  ? help") {
		t.Errorf("key row %q", hn.lines()[49])
	}
	golden(t, "many-pick-200", hn.view())
	hn.press("tab", "1", "*", "F", "U", "T", " ") // the picker keys that mean nothing here
	if hn.m.vw.cpick == nil || hn.m.chat != nil && hn.m.chat.id != "t1" {
		t.Fatalf("a picker key acted: %+v", hn.m.vw.cpick)
	}
	hn.press("esc")
	if hn.m.vw.cpick != nil || hn.m.overlay != ovNone || hn.m.tab() != "git" || hn.m.chat != nil {
		t.Fatalf("esc: pick %v overlay %v tab %q chat %+v", hn.m.vw.cpick, hn.m.overlay, hn.m.tab(), hn.m.chat)
	}
	if c, _ := hn.m.selCommit(); c.Hash != "2c10c0de" {
		t.Error("esc moved the Graph")
	}
	hn.press("c", "j", "enter")
	if hn.m.chat == nil || hn.m.chat.id != "cB" || label(hn.m.chat.be) != data.LocalLabel || hn.m.tab() != "chats" {
		t.Fatalf("j enter: %+v tab %q", hn.m.chat, hn.m.tab())
	}
	for _, c := range []struct {
		hash string
		rows int
	}{{"b133c0de", 2}, {"4713c0de", 2}} {
		hn := gitHarness(t, 80, 24, manyMac(), Options{StatePath: motionOff(t)})
		hn.selectHash(c.hash)
		hn.press("c")
		if p := hn.m.vw.cpick; p == nil || len(p.links) != c.rows || p.links[0].Agent != "" {
			t.Fatalf("%s: %+v", c.hash, p)
		}
		golden(t, "many-pick-80-"+c.hash, hn.view())
		hn.press("enter")
		if hn.m.chat == nil || hn.m.chat.id != "cA" || hn.m.chat.readOnly {
			t.Errorf("%s enter: %+v", c.hash, hn.m.chat)
		}
	}
	hn = gitHarness(t, 200, 50, manyMac(), Options{StatePath: motionOff(t)})
	hn.selectHash("d93cc0de") // a chat and its own sub-agent: one chat, opened at once
	hn.press("c")
	if hn.m.vw.cpick != nil || hn.m.chat == nil || hn.m.chat.id != "cA" {
		t.Errorf("one chat: pick %v chat %+v", hn.m.vw.cpick, hn.m.chat)
	}
	hn = gitHarness(t, 200, 50, manyMac(), Options{StatePath: motionOff(t)})
	hn.selectHash("731fc0de")
	hn.press("c")
	if hn.m.statusMsg != "no chat linked to this commit" {
		t.Errorf("unlinked: %q", hn.m.statusMsg)
	}
}

// The c list and the Stats order menu sit inside the view's frame, which keeps its title and label (spec m7, k1).
func TestOverlaysKeepTheViewFrame(t *testing.T) {
	hn := gitHarness(t, 80, 24, manyMac(), Options{StatePath: motionOff(t)})
	hn.selectHash("3212c0de")
	hn.press("c")
	ls := hn.lines()
	if !strings.Contains(ls[1], "╭─ Git  Graph · Branches · PRs ─") || !strings.Contains(ls[21], "chat links: 6 of 60") || !strings.Contains(ls[9], "│ ╭─ Chats that made 3212c0de") {
		t.Errorf("c list frame:\n%s", hn.view())
	}
	assertGrid(t, "c list", hn.view(), 80, 24)
	hn = newHarness(t, 80, 24, Options{StatePath: motionOff(t)}, gsMac())
	hn.press("#", "o")
	ls = hn.lines()
	if !strings.Contains(ls[1], "╭─ Stats  Chats · Sub-agents ─") || !strings.Contains(ls[21], "Running first  ·  this project") || !strings.Contains(ls[5], "│     ╭─ Order and scope stats") {
		t.Errorf("order menu frame:\n%s", hn.view())
	}
}

func TestSideDetailManyChats(t *testing.T) {
	hn := gitHarness(t, 200, 50, manyMac(), Options{StatePath: motionOff(t)})
	hn.selectHash("b133c0de")
	hn.press("e")
	hn.mustHave("Made in 2 chats  9 entries")
	hn.mustHave("  ─ Plan check r6 ACM-512")
	hn.mustHave("merged its PR on GitHub")
	hn.mustHave("+1 more entry")
	golden(t, "many-side-200", hn.view())
	hn.send(sizeMsg(80, 24))
	hn.press("e") // the peek
	v := hn.view()
	if !strings.Contains(v, "more entries") || !strings.Contains(v, "c lists them") {
		t.Errorf("80×24 fold:\n%s", v)
	}
	golden(t, "many-side-80", v)
	n := 0
	for _, l := range hn.lines() {
		if strings.Contains(l, "─ Plan check") {
			n++
		}
	}
	shown := strings.Count(v, "merged its PR")
	if want := fmt.Sprintf("+%d more entries", 8-shown+1); !strings.Contains(v, want) {
		t.Errorf("fold says %q? shown %d sub-agents %d:\n%s", want, shown, n, v)
	}

	hn = gitHarness(t, 200, 50, manyMac(), Options{StatePath: motionOff(t)})
	hn.selectHash("d93cc0de")
	if r := hn.rowOf("Jugu subona on dev  "); strings.Contains(r, "+1") {
		t.Errorf("row %q", r)
	}
	hn.press("e")
	hn.mustHave("Made in chat  2 entries")
	hn.mustHave("  ─ Plan check ACM-512")
	hn.mustHave("c opens it")
}

func TestOldPeerOneChat(t *testing.T) {
	f := manyMac()
	f.mc = data.Machine{Label: "devbox", Remote: true, Reachable: true}
	for i := range f.gs.log.Commits {
		c := &f.gs.log.Commits[i]
		if c.Hash == "3212c0de" { // an older devbox tec-h sends one chat per commit
			c.Links, c.ThreadID, c.ThreadTitle, c.RunOrdinal, c.LinkGuess = nil, "thr-remove-dash", "Kelera Batemujab Sasilu Leporo", 2, true
		}
	}
	f.gs.prs.PRs[0].Chats = nil
	f.gs.prs.PRs[0].ThreadID, f.gs.prs.PRs[0].ThreadTitle = "p1", "Compact Row Totals and Extended Sorting"
	hn := gitHarness(t, 200, 50, f, Options{StatePath: motionOff(t)})
	hn.selectHash("3212c0de")
	if r := hn.rowOf("3212c0de "); strings.Contains(r, "+1") || !strings.Contains(r, "Kelera Batemujab Sasi…") {
		t.Errorf("row %q", r)
	}
	if got := hn.detailRow(2); !strings.HasPrefix(got, "made in: Kelera Batemujab Sasilu Leporo  run 2") || strings.Contains(got, "+") {
		t.Errorf("detail %q", got)
	}
	hn.press("c")
	if hn.m.chat == nil || hn.m.chat.id != "thr-remove-dash" || label(hn.m.chat.be) != "devbox" {
		t.Errorf("c: %+v", hn.m.chat)
	}
	hn.press("esc", "@", "}", "}") // c left the box focused
	hn.selectPR(13)
	if got := hn.detailRow(2); got != "made in: Compact Row Totals and Extended Sorting  c opens it  w opens the PR" {
		t.Errorf("PR row %q", got)
	}
	hn.press("c")
	if hn.m.chat == nil || hn.m.chat.id != "p1" {
		t.Errorf("PR c: %+v", hn.m.chat)
	}
}

func TestPRManyChats(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}} {
		hn := gitHarness(t, sz[0], sz[1], manyMac(), Options{StatePath: motionOff(t)}, "}", "}")
		hn.selectPR(13)
		if sz[0] == 200 {
			if r := hn.rowOf("#13 "); !strings.Contains(r, " Compact Row Totals a… +1") {
				t.Errorf("row %q", r)
			}
		}
		if got := hn.detailRow(2); !strings.HasPrefix(got, "made in: Compact Row Totals") || !strings.Contains(got, " +1") {
			t.Errorf("%d detail %q", sz[0], got)
		}
		golden(t, fmt.Sprintf("many-prs-%d", sz[0]), hn.view())
	}
	hn := gitHarness(t, 200, 50, manyMac(), Options{StatePath: motionOff(t)}, "}", "}")
	hn.selectPR(13)
	hn.press("e")
	hn.mustHave("Made in 2 chats  2 entries")
	hn.mustHave("its agent opened it")
	hn.mustHave("c lists them  w opens the PR")
	hn.press("c")
	if p := hn.m.vw.cpick; p == nil || len(p.links) != 2 || p.title != "Chats on PR #13" {
		t.Fatalf("c: %+v", p)
	}
	hn.press("esc", "esc") // the list, then the panel
	hn.selectPR(12)
	if r := hn.rowOf("#12 "); strings.Contains(r, "+1") {
		t.Errorf("chat + sub-agent row %q", r)
	}
	hn.press("e")
	hn.mustHave("Made in chat  2 entries")
	hn.mustHave("  ─ 30-Filoha RankViaAPI Jamu")
	hn.press("c")
	if hn.m.vw.cpick != nil || hn.m.chat == nil || hn.m.chat.id != "thr-pr12" {
		t.Errorf("c on #12: %+v %+v", hn.m.vw.cpick, hn.m.chat)
	}
}
