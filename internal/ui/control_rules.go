package ui

// The rules-change confirm (R2.D g-confirm, g-first, g-removed, g-confirm-err; plan G.1.1, finding r3-6): the diff
// of rules.json against the last confirmed copy, confirmed only through control.ConfirmRules.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/control"
	"github.com/ServiceWare20/tec-h/internal/paths"

	tea "github.com/charmbracelet/bubbletea"
)

// rulesConfirm is the confirm box's state: what it showed, so ConfirmRules can refuse a file changed since.
type rulesConfirm struct {
	root  string
	shown []byte // nil: the file is gone
	base  []byte // the last confirmed copy tec-h kept; nil when it has none
	st    rulesState
}

// seenDir keeps a copy of each rules.json the owner confirmed here, by hash, so the next change can show a diff:
// rules-confirmed.json keeps only hashes.
// shortcut: a file trusted on first sight by the hook has no copy, so its next change shows as a whole new file;
// keep copies in control if that is too coarse.
func seenDir() string { return filepath.Join(paths.State(), "rules-seen") }

// rulesOpen opens the confirm for the open chat's project (palette "Confirm rules.json", or from the alarm).
func (m *Model) rulesOpen() (tea.Cmd, bool) {
	s := m.ctl.snap
	if !m.ctlLocal() || s.root == "" || s.chat != m.chat.id {
		return m.flash("Open a chat on this machine to confirm its project's rules.json", false), true
	}
	if !s.rules.paused {
		return m.flash("Guard rules are not paused in "+filepath.Base(s.root)+": nothing to confirm", false), true
	}
	cur := 0
	if s.rules.rules == nil && s.rules.data != nil { // a rules.json that does not parse: the box offers only Close
		cur = 1
	}
	m.openBox(&ctlBox{kind: "rules", cur: cur, rules: rulesConfirm{root: s.root, shown: s.rules.data, base: s.rules.base, st: s.rules}})
	return nil, true
}

// lineDiff is a line diff of a against b: each line with "+", "-" or " " (an LCS; rules files are small).
func lineDiff(a, b []string) [][2]string {
	n, k := len(a), len(b)
	l := make([][]int, n+1)
	for i := range l {
		l[i] = make([]int, k+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := k - 1; j >= 0; j-- {
			if a[i] == b[j] {
				l[i][j] = l[i+1][j+1] + 1
			} else {
				l[i][j] = max(l[i+1][j], l[i][j+1])
			}
		}
	}
	var out [][2]string
	i, j := 0, 0
	for i < n || j < k {
		switch {
		case i < n && j < k && a[i] == b[j]:
			out = append(out, [2]string{" ", a[i]})
			i, j = i+1, j+1
		case i < n && (j == k || l[i+1][j] >= l[i][j+1]): // removals first in each hunk, as the Git diff (7.15)
			out = append(out, [2]string{"-", a[i]})
			i++
		default:
			out = append(out, [2]string{"+", b[j]})
			j++
		}
	}
	return out
}

func splitLines(b []byte) []string {
	if b == nil {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func (m Model) rulesSpec() boxSpec {
	r := m.ctl.box.rules
	p := homePath(control.RulesFile(r.root), m.o.Home)
	L := []bline{txt("◆ Guard rules are paused in this project until you confirm.", sWarn)}
	kind := "changed"
	on := ""
	if !r.st.confAt.IsZero() {
		on = " on " + r.st.confAt.In(m.o.Now().Location()).Format("2 Jan, 15:04") // no-break spaces: the date wraps as one unit
	}
	switch {
	case r.shown == nil:
		kind = "removed"
		last := "."
		if on != "" {
			last = ". It was last confirmed" + on + "."
		}
		L = append(L, txt(p+" was removed"+last, sMuted))
	case r.st.rules == nil && strings.HasPrefix(r.st.broken, "rules.json"): // qa-R2-K-r1 #2: nothing to confirm until it parses
		L = append(L, txt(p+" does not read cleanly: "+strings.TrimPrefix(r.st.broken, "rules.json ")+".", sErr), // the path names the file once
			txt("tec-h confirms only rules it can read. Fix the file; until then shell commands and edits stay blocked here.", sMuted),
			blank(), row(1, seg{t: "Close: fix rules.json first", st: sFg}))
		return boxSpec{title: "Confirm rules for " + filepath.Base(r.root), w: 88, lines: L,
			keys: []hint{{"@open", "close", 1}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}}
	case r.base == nil && r.st.first:
		kind = "first"
		L = append(L, txt("First time tec-h sees "+p+". Rules that only add blocks are trusted the first time; rules that turn something off or loosen a cap wait for you.", sMuted))
	case r.base == nil: // qa-R2-K-r1 #3: a hash is on record (trusted on first sight, or its copy is gone)
		kind = "untracked"
		L = append(L, txt(p+" changed since tec-h last trusted it"+on+". tec-h did not keep that copy, so the whole file shows below.", sMuted))
	default:
		L = append(L, txt(p+" changed since you confirmed it"+on+".", sMuted))
	}
	L = append(L, blank())
	d := lineDiff(splitLines(r.base), splitLines(r.shown))
	add, del := 0, 0
	for _, x := range d {
		add += map[bool]int{true: 1}[x[0] == "+"]
		del += map[bool]int{true: 1}[x[0] == "-"]
	}
	count := fmt.Sprintf("  +%d -%d", add, del)
	switch kind {
	case "first":
		count = fmt.Sprintf("  +%d  (new: no confirmed file to compare)", add)
	case "untracked":
		count = fmt.Sprintf("  +%d  (earlier copy not kept)", add)
	case "removed":
		count = fmt.Sprintf("  -%d", del)
	}
	L = append(L, bline{segs: []seg{{t: ".tec-h/rules.json", st: sFgB}, {t: count, st: sMuted}}, row: -1})
	for _, x := range d {
		st := sFg
		mk := sMuted
		switch x[0] {
		case "+":
			mk = sOk
			if kind == "changed" {
				st = sOk
			}
		case "-":
			mk = sErr
			if kind == "changed" {
				st = sErr
			}
		}
		L = append(L, bline{segs: []seg{{t: x[0] + " ", st: mk}, {t: x[1], st: st}}, row: -1})
	}
	L = append(L, blank())
	base, _ := control.ParseRules(r.base)
	if rs := r.st.rules; rs != nil && kind != "removed" {
		lead := map[string]string{"first": "These rules turn off ", "changed": "This change turns off ", "untracked": "These rules turn off "}[kind]
		var off []string
		for id := range rs.Off {
			if base == nil || base.Off[id] == 0 { // only what this change turns off
				off = append(off, id)
			}
		}
		sort.Strings(off)
		for _, id := range off {
			line := lead + id + " (destructive pack)."
			if why := control.RuleReason(id); why != "" {
				line += " Turning it off lets agents run it again: " + why
			}
			L = append(L, txt(line, sWarn))
		}
		if len(rs.Caps) > 0 {
			L = append(L, txt("This change sets Guard caps of its own: check them before you confirm.", sWarn))
		}
	}
	if kind == "removed" && base != nil {
		for _, b := range base.Block {
			L = append(L, txt("Removing it ends rule "+b.ID+": agents could run "+strings.Join(b.Prefix, " ")+" again.", sWarn))
		}
		for _, p := range base.Protect {
			L = append(L, txt("Removing it ends rule "+p.ID+": agents could edit "+strings.Join(p.Paths, ", ")+" again.", sWarn))
		}
	}
	first := "Confirm these rules"
	if kind == "removed" {
		first = "Confirm: no project rules here"
	}
	L = append(L, blank(), row(0, seg{t: first, st: sFg}), row(1, seg{t: "Not now: keep Guard rules paused here", st: sFg}))
	return boxSpec{title: "Confirm rules for " + filepath.Base(r.root), w: 88, lines: L,
		keys: []hint{{"j/k", "move", 1}, {"@open", "choose", 1}, {"@overlay.close", "not now", 1}, {"@help", "help", 1}}}
}

func (m *Model) rulesEnter() tea.Cmd {
	b := m.ctl.box
	if b.cur == 1 {
		m.closeBox()
		return nil
	}
	r := b.rules
	hist := "rules.json confirmed for " + homePath(r.root, m.o.Home)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := control.ConfirmRules(ctx, r.root, r.shown)
		switch {
		case errors.Is(err, control.ErrWatchBusy):
			err = textErr("Couldn't confirm: tec-h serve did not answer within 5 s.")
		case err != nil:
			err = prefixErr("Couldn't confirm: ", err)
		case r.shown != nil: // keep a copy for the next diff; failing to keep it only costs that diff
			h := sha256.Sum256(r.shown)
			if os.MkdirAll(seenDir(), 0o700) == nil {
				os.WriteFile(filepath.Join(seenDir(), hex.EncodeToString(h[:])+".json"), r.shown, 0o600)
			}
		}
		return ctlSaveMsg{kind: "rules", err: err, ok: "Guard rules confirmed for " + filepath.Base(r.root), hist: hist}
	}
}
