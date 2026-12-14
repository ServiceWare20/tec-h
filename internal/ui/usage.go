package ui

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
)

// The usage screen (plan 3.1, DESIGN 7.13): each machine's subscriptions with the numbers the providers last wrote.

type usageMsg struct {
	label string
	us    []data.Usage
	err   error
}

// usageView is the usage overlay while it is open: each machine's answer by label; neither map set means loading.
type usageView struct {
	got  map[string][]data.Usage
	errs map[string]string
	top  int // first row shown
}

// usageOpen reads every machine afresh and shows the loading rows until each answers.
func (m *Model) usageOpen() (tea.Cmd, bool) {
	m.use = &usageView{got: map[string][]data.Usage{}, errs: map[string]string{}}
	m.overlay, m.menu = ovUsage, nil
	for _, b := range m.machines {
		if _, ok := b.(data.UsageReader); ok {
			m.usageDue[label(b)] = true
		}
	}
	return tea.Batch(m.pump(), m.startSpin()), true
}

// startUsage asks each due machine for its usage (pump: one call per machine at a time).
func (m *Model) startUsage(start func(data.Backend, *bool, func(context.Context) tea.Msg)) {
	if m.use == nil || m.overlay != ovUsage { // closed: a machine that was busy is not scanned for a screen nobody sees
		return
	}
	for _, b := range m.machines {
		l := label(b)
		ur, ok := b.(data.UsageReader)
		if !ok || !m.usageDue[l] {
			continue
		}
		due := true
		start(b, &due, func(ctx context.Context) tea.Msg {
			us, err := ur.Usage(ctx)
			return usageMsg{label: l, us: us, err: err}
		})
		m.usageDue[l] = due
	}
}

func (m *Model) onUsage(r usageMsg) tea.Cmd {
	m.busy[r.label] = false
	if u := m.use; u != nil {
		if r.err != nil {
			u.errs[r.label] = oneLine(r.err.Error())
		} else {
			for i := range r.us { // names come from another machine's files: one clean line each
				r.us[i].Instance, r.us[i].Name, r.us[i].Driver = oneLine(r.us[i].Instance), oneLine(r.us[i].Name), oneLine(r.us[i].Driver)
			}
			u.got[r.label] = append([]data.Usage{}, r.us...) // non-nil even when empty: nil means still loading
		}
	}
	return m.pump()
}

func (m Model) usageLoading() bool {
	if m.use == nil || m.overlay != ovUsage {
		return false
	}
	for _, b := range m.machines {
		l := label(b)
		if _, ok := b.(data.UsageReader); ok && m.use.got[l] == nil && m.use.errs[l] == "" {
			return true
		}
	}
	return false
}

// usageKey scrolls the rows with the list keys.
func (m *Model) usageKey(k tea.KeyMsg) {
	rows, _ := m.usageRows(min(m.w-4, 100) - 4)
	room := min(m.bodyH()-2, len(rows)+2) - 2
	u, km := m.use, m.km.List
	switch {
	case key.Matches(k, km.CursorUp):
		u.top--
	case key.Matches(k, km.CursorDown):
		u.top++
	case key.Matches(k, km.PrevPage):
		u.top -= room
	case key.Matches(k, km.NextPage):
		u.top += room
	case key.Matches(k, km.GoToStart):
		u.top = 0
	case key.Matches(k, km.GoToEnd):
		u.top = len(rows)
	}
	u.top = max(0, min(u.top, len(rows)-room))
}

// clock is a reset or reading time: "04:40" within a day of now, else "Mon 05:00".
func (m Model) clock(t time.Time) string {
	if d := t.Sub(m.o.Now()); d < 24*time.Hour && d > -24*time.Hour {
		return t.Local().Format("15:04")
	}
	return t.Local().Format("Mon 15:04")
}

// usageRows are the overlay's rows at content width cwid; marked says the open chat's subscription is among them.
func (m Model) usageRows(cwid int) (rows []string, marked bool) {
	bar := 5
	if cwid+4 >= 96 {
		bar = 11
	}
	blk := bar + 5 + 12
	nw := cwid - (1 + 2 + 1 + 2*blk + 2 + 1 + 5)
	now := m.o.Now()
	line := func(cs ...cell) { rows = append(rows, " "+cols(cwid, false, false, cs...)+" ") }
	block := func(l *data.Limit) []cell {
		switch {
		case l == nil:
			return []cell{cw("", sFg, blk)}
		case l.ResetsAt.Before(now): // the window has reset since the numbers were taken
			return []cell{cw("reset at "+m.clock(l.ResetsAt), sMuted, blk)}
		case l.UsedPct >= 100:
			return []cell{cw("limited until "+m.clock(l.ResetsAt), sErr, blk)}
		}
		used := min(bar, int(math.Round(l.UsedPct/100*float64(bar))))
		st := sInfo
		if l.UsedPct >= 80 {
			st = sWarn
		}
		return []cell{ce(strings.Repeat("─", used), st), ce(strings.Repeat("─", bar-used), sBorder),
			cw(fmt.Sprintf("%d%%", int(math.Round(l.UsedPct))), sFg, 5).right(), cw(" "+m.clock(l.ResetsAt), sMuted, 12)}
	}
	var open *chat
	if c := m.chat; c != nil && !c.newChat && c.have {
		open = c
	}
	for i, b := range m.machines {
		if _, ok := b.(data.UsageReader); !ok {
			continue
		}
		if i > 0 {
			rows = append(rows, "")
		}
		l, name := label(b), machineName(b)
		us, err := m.use.got[l], m.use.errs[l]
		if us == nil {
			line(ce(name, sFgB))
		}
		switch {
		case strings.Contains(err, "unknown verb"):
			rows = append(rows, msgLines(cwid+2, [2]interface{}{"Usage unavailable.", sErr}, [2]interface{}{name + " answered: unknown verb usage", sMuted},
				[2]interface{}{name + " runs an older tec-h. Install the new one there.", sFg})...)
			continue
		case err != "":
			a, z := name+" is unreachable.", " esc, then ctrl+u tries again."
			if rlen(a+z) <= cwid {
				line(ce(a, sErr), ce(z, sFg))
			} else {
				rows = append(rows, msgLines(cwid+2, [2]interface{}{a, sErr}, [2]interface{}{strings.TrimSpace(z), sFg})...)
			}
			rows = append(rows, msgLines(cwid+2, [2]interface{}{err, sMuted})...)
			continue
		case us == nil:
			line(ce(m.spinnerLine()+" Loading usage on "+name+"…", sMuted))
			continue
		}
		line(cw(name, sFgB, nw+2), sp(1), cw("5 hours", sMuted, blk), sp(2), cw("week", sMuted, blk), sp(1), cw("as of", sMuted, 5).right())
		for _, u := range us {
			on := open != nil && label(open.be) == l && u.Instance == open.state.Thread.Provider
			marked = marked || on
			ns, mk := sFg, ""
			if on {
				ns, mk = sFgB, " ✓"
			}
			cells := []cell{cw(u.Name, ns, nw), cw(mk, sFgB, 2), sp(1)}
			if len(u.Limits) == 0 {
				none := "no data"
				if u.Driver == "claudeAgent" {
					none = "no numbers yet: send one message with it"
				}
				line(append(cells, cs(none, sMuted))...)
				continue
			}
			var five, week *data.Limit
			for j := range u.Limits {
				switch u.Limits[j].Window {
				case "5h":
					five = &u.Limits[j]
				case "week":
					week = &u.Limits[j]
				}
			}
			asOf := ""
			if now.Sub(u.AsOf) > 10*time.Minute {
				asOf = u.AsOf.Local().Format("15:04")
				if now.Sub(u.AsOf) >= 24*time.Hour {
					asOf = u.AsOf.Local().Format("Mon")
				}
			}
			cells = append(append(append(cells, block(five)...), sp(2)), block(week)...)
			line(append(cells, sp(1), cw(asOf, sMuted, 5).right())...)
		}
	}
	return rows, marked
}

func (m Model) usageBlock(w, h int) []string {
	bw := min(w-4, 100)
	rows, marked := m.usageRows(bw - 4)
	bh := min(h-2, len(rows)+2)
	top := max(0, min(m.use.top, len(rows)-(bh-2)))
	label := ""
	if marked {
		label = "✓ this chat's subscription"
	}
	return overlay(w, h, box(bw, bh, "Usage", label, true, rows[top:]), (w-bw)/2, max(0, (h-bh)/2))
}
