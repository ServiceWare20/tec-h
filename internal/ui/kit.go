package ui

// Kit, the fifth view (R2.D k-loaded … k-empty-hist; plan K2, K3, K4.7): what the account loads, how each Context
// saver level performs, and the History of every switch, alarm and confirm. It reads only K2's control.ReadKit,
// ReadLoads and Kit.Items (no second reader) and runs K3's control.Learn when it opens (DECISION manager → R2.U).

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/control"
	"github.com/ServiceWare20/tec-h/internal/own"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var kitSubs = []string{"Loaded", "Context saver", "History"}

type kitState struct {
	sub, sel  int
	busy      bool
	have      bool
	acct      string // the Claude account Kit reports on; "" = claude
	filtering bool   // History: "/" typing a filter
	filter    string
	kit       control.Kit
	items     []control.KitItem
	props     int
	learnErr  string // the learning pass stopped; proposals stay as they were
}

type histRow struct {
	at         time.Time
	chat, kind string
	what       string
	st         lipgloss.Style
	subj       string   // the detail title's last part (a file name), "" = none
	more       []string // detail lines after the what line
}

type kitMsg struct {
	kit      control.Kit
	items    []control.KitItem
	props    int
	learnErr string
}

func (m Model) kitAcct() string { return firstNonEmpty(m.ctl.kit.acct, "claude") }

// kitHome is the Claude home of an account id: claude's own, or the one accounts.json gives claude:<label>.
func kitHome(userHome, acct string) string {
	if _, label, ok := strings.Cut(acct, ":"); ok {
		if cfg, err := own.AccountConfig("claude", label); err == nil && cfg.Home != "" {
			return cfg.Home
		}
	}
	return filepath.Join(userHome, ".claude")
}

// kitAccount switches Kit to the next Claude account (a).
func (m *Model) kitAccount() tea.Cmd {
	var ids []string
	for _, a := range m.ctl.snap.accts {
		if control.Provider(a) == "claude" {
			ids = append(ids, a)
		}
	}
	if len(ids) < 2 {
		return m.flash("Kit has one Claude account here: claude", false)
	}
	i := slices.Index(ids, m.kitAcct())
	k := &m.ctl.kit
	k.acct, k.have, k.busy, k.sel = ids[(i+1)%len(ids)], false, false, 0
	return m.kitLoad()
}

// kitLoad reads Kit in the background: K2's reader, then K3's Learn on the same Kit, then the open proposals.
func (m *Model) kitLoad() tea.Cmd {
	if m.ctl.kit.busy {
		return nil
	}
	m.ctl.kit.busy = true
	acct, userHome, now := m.kitAcct(), m.o.Home, m.o.Now()
	return func() tea.Msg {
		home := kitHome(userHome, acct)
		k := control.ReadKit(home, now)
		items := k.Items(control.ReadLoads(home, userHome, true))
		lessons, err := control.GuardLessons(now)
		if err == nil {
			_, err = control.Learn(home, k, lessons, now) // its result is the proposals count below
		}
		why := ""
		if err != nil {
			why = err.Error()
		}
		n, _ := control.OpenProposals()
		return kitMsg{k, items, n, why}
	}
}

func (m *Model) onKit(r kitMsg) tea.Cmd {
	k := &m.ctl.kit
	k.busy, k.have, k.kit, k.items, k.props, k.learnErr = false, true, r.kit, r.items, r.props, r.learnErr
	k.sel = min(k.sel, max(0, m.kitRows()-1))
	return nil
}

// kitStep switches sub-view ({ }).
func (m *Model) kitStep(d int) {
	k := &m.ctl.kit
	k.sub, k.sel = (k.sub+d+len(kitSubs))%len(kitSubs), 0
}

// kitKey moves the cursor (j/k); in History "/" types a filter (esc clears it, enter keeps it).
func (m *Model) kitKey(k tea.KeyMsg) tea.Cmd {
	kt := &m.ctl.kit
	if kt.filtering {
		switch k.Type {
		case tea.KeyEsc:
			kt.filtering, kt.filter = false, ""
		case tea.KeyEnter, tea.KeyTab:
			kt.filtering = false
		case tea.KeyBackspace:
			if r := []rune(kt.filter); len(r) > 0 {
				kt.filter = string(r[:len(r)-1])
			}
		case tea.KeyRunes, tea.KeySpace:
			kt.filter += string(k.Runes)
			if k.Type == tea.KeySpace {
				kt.filter += " "
			}
		}
		kt.sel = 0
		return nil
	}
	switch k.String() {
	case "/":
		if kt.sub == 2 {
			kt.filtering, kt.filter, kt.sel = true, "", 0
		}
	case "esc":
		kt.filter = ""
	case "j", "down":
		m.ctl.kit.sel = min(m.ctl.kit.sel+1, max(0, m.kitRows()-1))
	case "k", "up":
		m.ctl.kit.sel = max(0, m.ctl.kit.sel-1)
	}
	return nil
}

func (m Model) kitRows() int {
	switch m.ctl.kit.sub {
	case 0:
		return len(m.ctl.kit.items)
	case 1:
		return len(m.ctl.kit.kit.Saver)
	}
	return len(m.histRows())
}

// histRows are fallback.log's moves and failures, then the alarms and confirms seen in this run, oldest first.
func (m Model) histRows() []histRow {
	var out []histRow
	for _, e := range m.ctl.snap.log {
		r := histRow{at: e.At, chat: m.chatTitleByID(e.Chat), kind: "fallback", st: sFg}
		if e.Result == "moved" {
			r.what = e.From.Account + " → " + e.To.Account
			steps := m.ctl.snap.cfg.Steps
			if o, ok := m.ctl.snap.cfg.Chats[e.Chat]; ok {
				steps = o
			}
			if n := slices.Index(steps, e.To); n >= 0 {
				r.what += fmt.Sprintf(", step %d of %d", n+1, len(steps))
			}
			if !e.ResetAt.IsZero() {
				r.what += "; " + e.From.Account + " resets at " + e.ResetAt.In(m.o.Now().Location()).Format("15:04")
			}
		} else {
			r.what, r.st = e.Result, sErr
		}
		out = append(out, r)
	}
	for _, h := range m.ctl.hist {
		if h.chat == "" {
			h.chat = "-"
		}
		out = append(out, h)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	if f := strings.ToLower(m.ctl.kit.filter); f != "" {
		out = slices.DeleteFunc(out, func(r histRow) bool {
			return !strings.Contains(strings.ToLower(r.kind+" "+r.chat+" "+r.what), f)
		})
	}
	return out
}

// kitKeys is Kit's key row, per sub-view as drawn (k-loaded, k-saver, k-hist; no j/k on an empty or loading list).
func (m Model) kitKeys() []hint {
	k := m.ctl.kit
	if k.filtering {
		return []hint{{"enter", "keep filter", 1}, {"esc", "clear", 1}}
	}
	var hs []hint
	if k.have && m.kitRows() > 0 {
		hs = append(hs, hint{"j/k", "move", 1})
	}
	hs = append(hs, hint{"@subview.prev&subview.next", "views", 1})
	switch k.sub {
	case 0:
		hs = append(hs, hint{"@kit.account", "account", 2})
	case 1:
		hs = append(hs, hint{"@kit.modes", "modes", 2})
	default:
		if len(m.histRows()) > 0 || k.filter != "" {
			hs = append(hs, hint{"/", "filter", 2})
		}
	}
	return append(hs, hint{"@palette", "commands", 1}, hint{"@help", "help", 1}, hint{"@quit", "quit", 1})
}

// kitBox draws Kit in the view frame: title, top line, header, rows and the 3-row detail area (7.14).
func (m Model) kitBox(w, h int) []string {
	k := m.ctl.kit
	foc := m.focus == pView
	iw := w - 4
	title := []seg{{t: "Kit  ", st: sFgB}}
	for i, n := range kitSubs {
		if i > 0 {
			title = append(title, seg{t: " · ", st: sMuted})
		}
		st := sMuted
		if i == k.sub {
			st = sFgB
		}
		title = append(title, seg{t: n, st: st})
	}
	var body []string
	put := func(t string, st lipgloss.Style) {
		for _, l := range wrap(t, iw) {
			body = append(body, inset(cols(iw, false, false, ce(l, st)), w-2))
		}
	}
	label, acct := "", m.kitAcct()
	msg := func(lines ...[2]any) { // Messages shape (7.14): a blank line first
		body = append(body, strings.Repeat(" ", w-2))
		for _, l := range lines {
			put(l[0].(string), l[1].(lipgloss.Style))
		}
	}
	var head []cell
	var rows [][]cell
	var det [][2]any
	switch {
	case !k.have:
		label = acct
		msg([2]any{m.spinnerLine() + " Reading the last 30 days of chats on " + acct + "…", sMuted})
	case k.sub == 0:
		label = acct
		if len(k.items) == 0 {
			msg([2]any{"No chats on " + acct + " in the last 30 days.", sFg}, [2]any{"Kit reads what an account loads from the start of its chats.", sMuted}, [2]any{"Start a chat on " + acct + ", or press a for another account.", sFg})
			break
		}
		tok, unused := 0, 0
		for _, it := range k.items {
			tok += it.Bytes / 4
			if it.Unused {
				unused++
			}
		}
		put(fmt.Sprintf(acct+": ~%s tokens at the start of each chat · %d not used in 30 days · %d %s open", kTok(int64(tok)), unused, k.props, plural(k.props, "proposal", "proposals")), sMuted)
		if k.learnErr != "" {
			put("Couldn't check for skill proposals: "+strings.TrimSuffix(k.learnErr, ".")+". Open proposals stay as they were.", sErr)
		}
		body = append(body, strings.Repeat(" ", w-2))
		head = []cell{cs("name", sMuted)}
		if iw >= 60 {
			head = append(head, cw("kind", sMuted, 12))
		}
		head = append(head, cw("tokens", sMuted, 7).right(), cw("  last used", sMuted, 16))
		for _, it := range k.items {
			kind := map[string]string{"skill": "skill", "mcp": "MCP server"}[it.Kind]
			r := []cell{cs(it.Name, sFg)}
			if iw >= 60 {
				r = append(r, cw(kind, sMuted, 12))
			}
			r = append(r, cw(tokCell(it), sFg, 7).right(), cw("  "+m.lastUsed(it), lastSt(it), 16))
			rows = append(rows, r)
		}
		if k.sel < len(k.items) {
			it := k.items[k.sel]
			det = [][2]any{{it.Name + " · " + map[string]string{"skill": "skill", "mcp": "MCP server"}[it.Kind] + " · " + tokCell(it) + " tokens", sFg},
				{m.lastUsedLine(it), sMuted}, {"tec-h only reports what is loaded; it changes nothing.", sMuted}}
		}
	case k.sub == 1:
		label = "last 7 days"
		kt := k.kit
		switch {
		case kt.Skipped > 0:
			why := ""
			if kt.SkipWhy != "" { // the first read error; an older control.Kit has none
				why = " (" + kt.SkipWhy + ")"
			}
			put(fmt.Sprintf("Can't read %d %s%s. Their runs show as not measured, never as 0.", kt.Skipped, plural(kt.Skipped, "transcript", "transcripts"), why), sErr)
		case !kt.Measured && kt.Why != "no transcripts in the last 30 days": // K2's empty state is no runs, not an error
			put("Can't read the chats: "+kt.Why+". Their runs show as not measured, never as 0.", sErr)
		}
		if len(kt.Saver) == 0 && kt.Skipped == 0 {
			msg([2]any{"No runs in the last 7 days.", sFg}, [2]any{"Numbers come from builder, checker and chat runs that had a Context saver level set.", sMuted}, [2]any{"Set a level in the mode picker (m), then run a task.", sFg})
			break
		}
		if kt.Skipped == 0 {
			put("Per level and role, last 7 days: median tokens per run and must-fix findings per check round.", sMuted)
		}
		body = append(body, strings.Repeat(" ", w-2))
		wide := iw >= 60
		lw, rw, tw := 7, 8, 6
		if wide {
			lw, rw, tw = 11, 9, 7
		}
		head = []cell{cw("level", sMuted, lw), cw("role", sMuted, rw)}
		if wide {
			head = append(head, cw("runs", sMuted, 5).right())
		}
		head = append(head, cw("tokens", sMuted, tw).right(), cw("must-fix", sMuted, 9).right(), cs(" reduction", sMuted))
		for _, s := range kt.Saver {
			lv := strings.ToUpper(s.Level[:1]) + s.Level[1:]
			mf := "-"
			if s.Rounds > 0 {
				mf = fmt.Sprintf("%.1f", float64(s.MustFix)/float64(s.Rounds))
			}
			red, rst := saverReduction(lv), sMuted
			if saverRose(kt, s) {
				red, rst = "◆ findings up", sWarn
			}
			if !wide {
				red = strings.TrimSpace(strings.TrimLeft(red, "0123456789.%-"))
			}
			r := []cell{cw(lv, sFg, lw), cw(s.Role, sMuted, rw)}
			if wide {
				r = append(r, cw(fmt.Sprint(s.Runs), sFg, 5).right())
			}
			r = append(r, cw(kTok(s.MedianTokens), sFg, tw).right(), cw(mf, sFg, 9).right(), cs(" "+red, rst))
			rows = append(rows, r)
		}
		if k.sel < len(kt.Saver) {
			s := kt.Saver[k.sel]
			lv := strings.ToUpper(s.Level[:1]) + s.Level[1:]
			top := lv + " · " + s.Role + ": " + kTok(s.MedianTokens) + " a run"
			off := saverOff(kt, s.Role)
			if off != nil && off.MedianTokens > 0 && s.Level != "off" {
				if d := 100 - 100*s.MedianTokens/off.MedianTokens; d >= 0 {
					top += fmt.Sprintf(", %d%% under Off", d)
				} else {
					top += fmt.Sprintf(", %d%% over Off", -d)
				}
			}
			mid := fmt.Sprintf("%d runs, %d check rounds, %d must-fix findings.", s.Runs, s.Rounds, s.MustFix)
			if saverRose(kt, s) {
				mid = fmt.Sprintf("Must-fix per round rose %.1f → %.1f.", float64(off.MustFix)/float64(off.Rounds), float64(s.MustFix)/float64(s.Rounds))
			}
			det = [][2]any{{top, sFg}, {mid, sMuted}}
			if r := saverReduction(lv); s.Level != "off" && strings.HasSuffix(r, " estimate") {
				det = append(det, [2]any{strings.TrimSuffix(r, " estimate") + " is still an estimate.", sMuted})
			}
		}
	default:
		hs := m.histRows()
		today := 0
		y, mo, d := m.o.Now().Date()
		for _, r := range hs {
			if ry, rm, rd := r.at.In(m.o.Now().Location()).Date(); ry == y && rm == mo && rd == d {
				today++
			}
		}
		label = fmt.Sprintf("%d today", today)
		if len(hs) == 0 {
			msg([2]any{"Nothing in History yet.", sFg}, [2]any{"Fallback moves, alarms, rules confirms and tec-h changes show here as they happen.", sMuted})
			break
		}
		cwid := 18
		if iw >= 120 {
			cwid = 34
		}
		head = []cell{cw("time", sMuted, 6)}
		if iw >= 60 {
			head = append(head, cw("chat", sMuted, cwid))
		}
		head = append(head, cw("kind", sMuted, 10), cs("what", sMuted))
		loc := m.o.Now().Location()
		for _, r := range hs {
			c := []cell{cw(r.at.In(loc).Format("15:04"), sFg, 6)}
			if iw >= 60 {
				c = append(c, cw(cut(r.chat, cwid-1), sFg, cwid))
			}
			rows = append(rows, append(c, cw(r.kind, sMuted, 10), cs(r.what, r.st)))
		}
		if k.sel < len(hs) {
			r := hs[k.sel]
			t := r.at.In(loc).Format("15:04") + " · " + r.kind
			if r.subj != "" {
				t += " · " + r.subj
			}
			det = [][2]any{{t, sFg}}
			if len(r.more) == 0 {
				det = append(det, [2]any{r.what, sMuted})
			}
			for _, l := range r.more {
				det = append(det, [2]any{l, sMuted})
			}
			if r.subj == "fallback.json" {
				det = append(det, [2]any{"Confirm it in Fallback settings (f).", sFg})
			}
		}
	}
	if head != nil {
		if k.sub == 2 && (k.filtering || k.filter != "") {
			put("/ "+k.filter, sFg)
		}
		body = append(body, " "+cols(w-4, false, false, head...)+" ")
		room := h - 2 - len(body) - len(det)
		if len(det) > 0 {
			room-- // the rule above the detail
		}
		if k.sub == 0 && len(rows) > room { // k-loaded: "7 of 19  claude" once the list scrolls
			label = fmt.Sprintf("%d of %d  %s", min(len(rows), max(k.sel+1, room)), len(rows), acct)
		}
		start := max(0, min(k.sel-room+1, len(rows)-room))
		for i := start; i < len(rows) && i < start+room; i++ {
			body = append(body, " "+cols(w-4, i == k.sel, foc, rows[i]...)+" ")
		}
		for len(body) < h-2-len(det)-1 {
			body = append(body, strings.Repeat(" ", w-2))
		}
		if len(det) > 0 {
			body = append(body, ruleMark)
			for _, d := range det {
				body = append(body, inset(cols(iw, false, false, ce(cut(d[0].(string), iw), d[1].(lipgloss.Style))), w-2))
			}
		}
	}
	out := box(w, h, "", label, foc, body)
	out[0] = topBorder(w, title, foc)
	return out
}

func tokCell(it control.KitItem) string {
	if it.Bytes == 0 {
		return "-"
	}
	return "~" + kTok(int64(it.Bytes/4))
}

func (m Model) lastUsed(it control.KitItem) string {
	switch {
	case it.Unused:
		return "not in 30 days"
	case it.Last.IsZero():
		return "not measured"
	}
	return usedWords(it.Last, m.o.Now())
}

// usedWords is a last use as k-loaded writes it: today, 2h ago, yesterday, 3 days ago.
func usedWords(t, now time.Time) string {
	d := now.Sub(t)
	ty, tm, td := t.In(now.Location()).Date()
	ny, nm, nd := now.Date()
	yy, ym, yd := now.AddDate(0, 0, -1).Date()
	switch {
	case d < time.Hour:
		return "today"
	case ty == ny && tm == nm && td == nd:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case ty == yy && tm == ym && td == yd:
		return "yesterday"
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

// lastUsedLine is the Loaded detail's use line (k-loaded "Last used 41 days ago.").
func (m Model) lastUsedLine(it control.KitItem) string {
	if it.Last.IsZero() {
		if it.Unused {
			return "Not used in 30 days."
		}
		return "Last use not measured."
	}
	return "Last used " + usedWords(it.Last, m.o.Now()) + "."
}

func lastSt(it control.KitItem) lipgloss.Style {
	if it.Unused {
		return sWarn
	}
	return sMuted
}

// saverOff is role's Off row, nil when there is none.
func saverOff(k control.Kit, role string) *control.SaverRow {
	for i, o := range k.Saver {
		if o.Level == "off" && o.Role == role {
			return &k.Saver[i]
		}
	}
	return nil
}

// saverRose: s's level is flagged (tokens fell, must-fix rose) and this role's must-fix per round is above its
// Off row's, so a role whose rate did not rise is never marked (design-check-R2U-built-r2 #7).
func saverRose(k control.Kit, s control.SaverRow) bool {
	off := saverOff(k, s.Role)
	return contains(k.Flagged, s.Level) && off != nil && off.Rounds > 0 && s.Rounds > 0 &&
		float64(s.MustFix)/float64(s.Rounds) > float64(off.MustFix)/float64(off.Rounds)
}

// saverReduction is the level's reduction cell: always "estimate" until the trial measures it (C5).
func saverReduction(level string) string {
	if level == "Off" {
		return "baseline"
	}
	for _, l := range saverLevels {
		if l[0] == level {
			return l[2]
		}
	}
	return ""
}
