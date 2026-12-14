package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Apps view: per machine, the groups of plan 2.7; read only, tec-h never signs in or out here (git-stats 4.5, DESIGN.md 7.18).

// appItem is an app row (row true), or a heading, note or blank line around them.
type appItem struct {
	row     bool
	a       data.App
	machine string // the machine's name
	segs    []seg  // a heading or note
	at      time.Time
	checked bool      // a machine heading: "checked Ns ago" after it
	loading bool      // a machine heading: the spinner and "Loading <machine>…" after it
	spin    time.Time // the MCP check's start: a spinner line with the seconds so far
}

func (i appItem) FilterValue() string { return i.a.Name + " " + i.a.State + " " + i.a.Detail }

var appGroups = [][2]string{{"machine", "Machines"}, {"device", "T3 Connect devices"}, {"provider", "Providers"}, {"mcp", "MCP servers and connectors"}, {"cli", "CLI logins"}}

// appLook is an app's glyph, state text, right text and their styles (DESIGN.md §3 Apps states).
func appLook(a data.App) (g string, gs lipgloss.Style, text, right string, rs lipgloss.Style) {
	g, gs, rs = gIdle, sMuted, sMuted
	switch a.State {
	case "connected", "signed in":
		g, gs = gDone, sOk
	case "needs login", "waiting for approval":
		g, gs = gWait, sWarn
	case "failed", "expired":
		g, gs = gFail, sErr
	}
	text = a.State
	switch a.Group {
	case "machine":
		if a.State == "connected" {
			g, text = gRun, "reachable"
		}
		if a.Detail != "" && a.Detail != "link expired" {
			right = "link " + a.Detail
		}
		if a.Warn {
			rs = sWarn
		}
	case "device":
		if a.State == "connected" {
			text = a.Detail
			if !a.When.IsZero() {
				right = "approved " + a.When.Format("2 Jan")
			}
		}
	case "provider":
		text = a.Detail
		right = "on"
		if a.State != "connected" {
			right = a.State
		}
	case "cli":
		if a.Detail != "" {
			text = a.State + " as " + a.Detail
		}
	}
	return
}

func (d rowDelegate) appRow(it appItem, iw int, sel bool) string {
	switch {
	case it.spin != (time.Time{}):
		s := fmt.Sprintf("%s Checking MCP servers on %s…  %ds", d.vd.spin, it.machine, int(d.now.Sub(it.spin).Seconds()))
		return cols(iw, false, false, sp(3), cs(s, sMuted))
	case !it.row:
		ss := it.segs
		switch {
		case it.checked:
			ss = append(append([]seg(nil), ss...), seg{t: "  checked " + age(d.now.Sub(it.at)) + " ago", st: sMuted})
		case it.loading:
			ss = append(append([]seg(nil), ss...), seg{t: "  " + d.vd.spin + " Loading " + it.machine + "…", st: sMuted})
		}
		if len(ss) == 0 {
			return strings.Repeat(" ", iw)
		}
		return renderBar(fitSegs(ss, iw), iw)
	}
	g, gs, text, right, rs := appLook(it.a)
	ts := sMuted
	switch g {
	case gFail:
		ts = sErr
	case gWait:
		ts = sWarn
	}
	nw := 16
	if d.vd.wide {
		nw = 30
	}
	cells := []cell{sp(1), sp(2), cw(g, gs, 2), cw(it.a.Name, sFg, nw), sp(1)}
	switch {
	case d.vd.wide:
		cells = append(cells, cs(text, ts), cw(" "+right, rs, 24).right())
	case right != "":
		cells = append(cells, cs(right, rs))
	default:
		cells = append(cells, cs(text, ts))
	}
	return cols(iw, sel, d.focus, cells...)
}

// fillApps lists every machine's apps: this Mac first, the groups in plan 2.7 order, MCP waiting for r.
func (m *Model) fillApps() tea.Cmd {
	var items []list.Item
	note := func(ss ...seg) { items = append(items, appItem{segs: append([]seg{{t: "   ", st: sFg}}, ss...)}) }
	blank := func() { items = append(items, appItem{}) }
	for i, b := range m.machines {
		lb, name := label(b), machineName(b)
		r := m.vw.apps[lb]
		if r == nil {
			continue
		}
		head := []seg{{t: " " + name, st: sFgB}}
		mc := b.Machine()
		switch {
		case !mc.Reachable || r.err != "" && b.Machine().Remote && !r.have:
			items = append(items, appItem{segs: append(head, seg{t: "  " + name + " is unreachable.", st: sErr}, seg{t: " Press r to try again.", st: sFg})})
			blank()
			continue
		case r.err != "" && !r.have:
			items = append(items, appItem{segs: append(head, seg{t: "  Can't read the apps list: " + r.err, st: sErr})})
			blank()
			continue
		case !r.have:
			items = append(items, appItem{segs: head, machine: name, loading: true})
			blank()
			continue
		}
		items = append(items, appItem{segs: head, checked: true, at: r.at}, appItem{})
		for _, g := range appGroups {
			if g[0] == "machine" && i > 0 {
				continue
			}
			var rows []data.App
			for _, a := range r.apps {
				if a.Group == g[0] {
					rows = append(rows, a)
				}
			}
			count := fmt.Sprint(len(rows))
			if g[0] == "mcp" {
				rows, count = mcpRows(r.deepApps), ""
				if r.deep.have && !r.deep.busy {
					ok, login, fail := 0, 0, 0
					for _, a := range rows {
						switch a.State {
						case "connected":
							ok++
						case "needs login":
							login++
						default:
							fail++
						}
					}
					count = fmt.Sprintf("%d connected, %d need login, %d failed  ·  checked %s ago", ok, login, fail, age(m.o.Now().Sub(r.deep.at)))
				}
			}
			items = append(items, appItem{segs: []seg{{t: " " + g[1] + "  ", st: sFgB}, {t: count, st: sMuted}}})
			switch {
			case g[0] == "mcp" && r.deep.busy:
				items = append(items, appItem{machine: name, spin: r.deepStart})
			case g[0] == "mcp" && r.deep.err != "":
				note(seg{t: "MCP check failed: " + r.deep.err, st: sErr})
			case g[0] == "mcp" && !r.deep.have:
				note(seg{t: "press " + m.firstKey("refresh") + " to check MCP servers (takes ~10 s, starts each server once)", st: sMuted})
			case len(rows) == 0 && g[0] == "device" && mc.Remote:
				note(seg{t: "t3 on " + name + " could not list devices.", st: sMuted})
			}
			for _, a := range rows {
				items = append(items, appItem{row: true, a: a, machine: name, at: r.at})
			}
			blank()
		}
	}
	sel := m.vw.appsL.Index()
	cmd := setRows(&m.vw.appsL, items)
	m.vw.appsL.Select(sel)
	skipHeads(&m.vw.appsL, 1)
	return tag(lApps, cmd)
}

// mcpRows puts failed servers first, then those that need a login, then the connected ones (7.18).
func mcpRows(as []data.App) []data.App {
	var out []data.App
	for _, st := range []string{"failed", "needs login", "connected"} {
		for _, a := range as {
			if a.State == st || st == "failed" && a.State != "needs login" && a.State != "connected" {
				out = append(out, a)
			}
		}
	}
	return out
}

func (m Model) selApp() (appItem, bool) {
	it, ok := m.vw.appsL.SelectedItem().(appItem)
	return it, ok && it.row
}

// appsLabel is the Apps bottom label: "MCP not checked" or "MCP checked 3m ago".
func (m Model) appsLabel() string {
	var at time.Time
	for _, r := range m.vw.apps {
		if r.deep.have && r.deep.at.After(at) {
			at = r.deep.at
		}
	}
	if at.IsZero() {
		return "MCP not checked"
	}
	return "MCP checked " + age(m.o.Now().Sub(at)) + " ago"
}
