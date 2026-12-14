package ui

import (
	"fmt"
	"strings"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// wrapSegs wraps styled runs to lines of at most w cells (DESIGN 7.22): breaks at a space, else after a "/" (paths),
// else at w; continuation lines start with hang spaces. Nothing is cut.
func wrapSegs(segs []seg, w, hang int) []string {
	ls, _ := wrapLimit(segs, w, hang, -1)
	return ls
}

// wrapLimit is wrapSegs that styles only the first limit lines (limit < 0: all) and counts the rest in total
// (X.F: a 64 KB goal shows a few lines a frame). Graphemes are read a line at a time, so nothing grows with the text.
func wrapLimit(segs []seg, w, hang, limit int) (out []string, total int) {
	type rc struct {
		g     string // one grapheme, measured once: per line it cost a long goal's frame (code check S2 r8 #2)
		si, w int
	}
	texts := make([]string, len(segs))
	for i, s := range segs {
		texts[i] = clean1(s.t)
	}
	si := 0
	var cs []rc // the graphemes from the current line's start, read on demand
	fill := func(n int) bool {
		for len(cs) < n {
			for si < len(texts) && texts[si] == "" {
				si++
			}
			if si == len(texts) {
				return false
			}
			t := texts[si]
			g, w := t[:1], 1
			if t[0] >= 0x80 { // as rlen (ansi.StringWidth) counts: a rune at a time miscounts ❤️
				g, w = ansi.FirstGraphemeCluster(t, ansi.GraphemeWidth)
			}
			cs = append(cs, rc{g, si, w})
			texts[si] = t[len(g):]
		}
		return true
	}
	hang = min(hang, max(0, w-2)) // a continuation line has room for a wide grapheme
	for first := true; fill(1); first = false {
		lim := w
		if !first {
			lim = w - hang
		}
		end, cells := 0, 0
		for fill(end+1) && cells+cs[end].w <= max(1, lim) {
			cells += cs[end].w
			end++
		}
		if end == 0 {
			end++
		}
		if fill(end + 1) {
			b := -1
			for j := end; j > 0; j-- {
				if cs[j].g == " " {
					b = j
					break
				}
			}
			if b < 0 {
				for j := end - 1; j > 0; j-- {
					if cs[j].g == "/" {
						b = j + 1
						break
					}
				}
			}
			if b > 0 {
				end = b
			}
		}
		total++
		if limit < 0 || total <= limit {
			part := cs[:end]
			for len(part) > 0 && part[len(part)-1].g == " " {
				part = part[:len(part)-1]
			}
			var b strings.Builder
			if !first {
				b.WriteString(strings.Repeat(" ", hang))
			}
			for k := 0; k < len(part); {
				j := k
				for j < len(part) && part[j].si == part[k].si {
					j++
				}
				var t strings.Builder
				for _, c := range part[k:j] {
					t.WriteString(c.g)
				}
				b.WriteString(segs[part[k].si].st.Render(t.String()))
				k = j
			}
			out = append(out, b.String())
		}
		for fill(end+1) && cs[end].g == " " {
			end++
		}
		cs = cs[:copy(cs, cs[end:])]
	}
	return out, total
}

// active is a row's age in words: "active now", "active 10m ago", "no activity yet".
func active(a string) string {
	switch a {
	case "now":
		return "active now"
	case "-":
		return "no activity yet"
	}
	return "active " + a + " ago"
}

// rowFullText is one list row's full text at width w (DESIGN 7.22): the part fullText uses per list, and what
// git-stats' side panel may reuse for its own rows.
func (d rowDelegate) rowFullText(item list.Item, w int) []string {
	ls, _ := d.rowFull(item, w, -1)
	return ls
}

// rowFull is rowFullText with only its first limit lines styled (limit < 0: all) and total counting every line.
func (d rowDelegate) rowFull(item list.Item, w, limit int) (out []string, total int) {
	add := func(hang int, ss ...seg) {
		ls, n := wrapLimit(ss, w, hang, limit-len(out))
		out, total = append(out, ls...), total+n
	}
	switch it := item.(type) {
	case chatItem:
		t := it.t
		g, word, st := threadStatus(t)
		add(0, seg{t: t.Title, st: sFgB})
		line := []seg{{t: g + " " + word, st: st}}
		if d.wait != nil && data.IsWaiting(t) {
			if long, _ := waitText(d.wait[t.ID]); long != "" {
				line = append(line, seg{t: "  " + long, st: sWarn})
			}
		}
		add(2, append(line, seg{t: "  " + t.Provider + " · " + shortModel(t.Model), st: sMuted})...)
		pr := ""
		if t.OpenPRs > 0 {
			pr = fmt.Sprintf("%d open PR%s  ", t.OpenPRs, map[bool]string{true: "s"}[t.OpenPRs > 1])
		}
		add(0, seg{t: pr + active(ago(t.UpdatedAt, d.now)) + "  " + d.mach, st: sMuted})
	case projItem:
		p := it.p
		n := fmt.Sprintf("%d chat%s", p.ThreadCount, map[bool]string{true: "s"}[p.ThreadCount != 1])
		add(0, seg{t: p.Title, st: sFgB})
		add(0, seg{t: homePath(p.Path, d.home), st: sMuted})
		add(0, seg{t: machineName(it.be) + "  " + n + "  " + active(ago(p.LastActive, d.now)), st: sMuted})
	case agentItem:
		a := it.a
		if a.BoardID != "" {
			add(0, seg{t: a.BoardID, st: sFgB}, seg{t: map[bool]string{true: " " + a.Role}[a.Role != ""], st: sMuted}, seg{t: "  " + firstNonEmpty(a.Goal, a.Title), st: sFg})
		} else {
			add(0, seg{t: a.Title, st: sFgB}, seg{t: map[bool]string{true: "  " + a.Goal}[a.Goal != ""], st: sFg})
		}
		g, word, st := agentStatus(a.Status)
		line := []seg{{t: g + " " + word, st: st}}
		if wait, _ := d.agentWait(a); wait != "" {
			line = append(line, seg{t: "  " + wait, st: sWarn})
		}
		line = append(line, seg{t: "  " + a.Provider + " · " + shortModel(a.Model), st: sMuted}, seg{t: "  work " + workDur(d.work(a)), st: sMuted})
		switch {
		case a.Status != "running":
		case d.live && a.Live.Tool != "":
			line = append(line, seg{t: "  " + a.Live.Tool, st: sFg})
		case a.Progress != "":
			line = append(line, seg{t: "  " + a.Progress, st: sFg})
		}
		add(2, line...)
		if a.BoardID != "" && a.Title != "" {
			add(5, seg{t: "chat ", st: sMuted}, seg{t: a.Title, st: sFg})
		}
	case cmdItem:
		add(0, seg{t: it.a.Desc, st: sFgB})
		add(2, seg{t: it.a.ID, st: sMuted}, seg{t: "  "}, seg{t: strings.Join(keyLabels(d.keysOf(it.a.ID)), ", "), st: sFgB},
			seg{t: "  " + scopesWhere(it.a.Scopes), st: sMuted}, seg{t: "  " + it.a.Group, st: sMuted})
	case modelItem:
		prov := it.c.Provider
		if d.mach != "" {
			prov = d.mach + " · " + prov
		}
		add(2, seg{t: it.m.Name, st: sFgB}, seg{t: "  " + prov, st: sMuted}, seg{t: "  " + it.c.Model, st: sMuted})
	}
	return out, total
}

// fullText is the selected item's full text for the focused panel, wrapped to w (DESIGN 7.22), with total lines;
// at least its first limit lines are styled (limit < 0: all). ok is false when nothing is selected.
func (m Model) fullText(w, limit int) (lines []string, total int, ok bool) {
	d := m.delegate(true)
	switch m.focus {
	case pMachine:
		if m.mcur >= m.machineRows() {
			return nil, 0, false
		}
		b := m.rowBackend(m.mcur)
		if b == nil {
			ls := wrapSegs([]seg{{t: "All machines", st: sFgB}, {t: fmt.Sprintf("  %d machines", len(m.machines)), st: sMuted}}, w, 0)
			return ls, len(ls), true
		}
		mc := b.Machine()
		state := seg{t: gRun + " reachable", st: sOk}
		if !mc.Reachable {
			state = seg{t: gFail + " unreachable", st: sErr}
		}
		out := wrapSegs([]seg{{t: machineName(b), st: sFgB}, {t: "  "}, state}, w, 0)
		if mc.Note != "" {
			out = append(out, wrapSegs([]seg{{t: oneLine(mc.Note), st: sMuted}}, w, 0)...)
		}
		if !mc.Reachable {
			out = append(out, wrapSegs([]seg{{t: "Check it is on, then press r.", st: sFg}}, w, 0)...)
		}
		return out, len(out), true
	case pProjects:
		it := m.proj.SelectedItem()
		ls, n := d.rowFull(it, w, limit)
		return ls, n, it != nil
	case pChats:
		it := m.chats.SelectedItem()
		if m.loadedBE != nil {
			d.mach = machineName(m.loadedBE)
		}
		ls, n := d.rowFull(it, w, limit)
		return ls, n, it != nil
	case pAgents:
		it := m.agents.SelectedItem()
		ls, n := d.rowFull(it, w, limit)
		return ls, n, it != nil
	case pTranscript:
		c := m.chat
		if c == nil {
			return nil, 0, false
		}
		out := wrapSegs([]seg{{t: m.chatTitle(), st: sFgB}}, w, 0)
		if c.project != "" {
			mach := ""
			if c.be != nil {
				mach = "  " + machineName(c.be)
			}
			out = append(out, wrapSegs([]seg{{t: m.projectTitle(c.project), st: sFgB}, {t: "  " + homePath(c.project, m.o.Home), st: sMuted}, {t: mach, st: sMuted}}, w, 2)...)
		}
		return out, len(out), true
	}
	return nil, 0, false
}

// toggleFull is view.full: E opens the strip under the focused list, a second E closes it.
func (m *Model) toggleFull() (tea.Cmd, bool) {
	if m.full {
		m.full = false
		return nil, true
	}
	if _, _, ok := m.fullText(40, 0); !ok {
		cmd := m.flash("Nothing to show in full: no row is selected.", false)
		m.ke.okGen = m.statusGen // fg, as 7.22 "Nothing selected"
		return cmd, false
	}
	m.full = true
	return nil, true
}

// fullStrip is the strip's lines for the focused panel at content width w, at most n of them; when cut, the last says how many more.
func (m Model) fullStrip(w, n int, more string) []string {
	if !m.full {
		return nil
	}
	ls, total, _ := m.fullText(w, max(0, n))
	if total > n && n > 0 {
		rest := total - n + 1
		ls = append(ls[:n-1:n-1], sMuted.Render(cut(fmt.Sprintf("%d more lines%s", rest, more), w)))
	}
	return ls[:min(len(ls), max(0, n))]
}

// padTo adds blank lines up to n, so a strip sits at the bottom of its panel.
func padTo(body []string, n int) []string {
	for len(body) < n {
		body = append(body, "")
	}
	return body
}

// stripBody is the strip in a panel body of inner width iw: the ├─┤ rule in the frame colour, then its lines.
func stripBody(strip []string, iw int) []string {
	if len(strip) == 0 {
		return nil
	}
	out := []string{ruleMark}
	for _, l := range strip {
		out = append(out, inset(l, iw))
	}
	return out
}

// fullSel is what the strip's closing watches: the focus and every selection a key can move.
type fullSel struct {
	focus         panel
	mcur, p, c, a int
}

func (m Model) fullSel() fullSel {
	return fullSel{m.focus, m.mcur, m.proj.Index(), m.chats.Index(), m.agents.Index()}
}
