package ui

// The mode picker (R2.D k-picker, k-picker-agg; plan K.1, K4.3-K4.5, K4.8, Q4): skills kept on and the Context
// saver level, written to modes.json through UpdateWatch (HANDOFF R2.W.F1).

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/control"
	"github.com/ServiceWare20/tec-h/internal/paths"

	tea "github.com/charmbracelet/bubbletea"
)

type modesEdit struct {
	scope  int // 0 this chat, 1 from this message, 2 this project
	sent   bool
	adding bool
	cands  []string
	key    string // modes.json chat key: own chat id, or a T3 chat's native session id
	root   string
}

const (
	rowSkillAdd = 50
	rowResend   = 60
	rowLevel    = 70  // + i over saverLevels
	rowTech     = 100 // + i over control.Techniques, shown while the level is Custom
	rowSkillNew = 300
)

var modeScopes = []string{"this chat", "from this message", "this project"}

// saverLevels is tech-modes K4.3 word for word, then Custom and Auto (DESIGN-modes §2): name, Turns on, reduction
// estimate, downsides.
var saverLevels = [][4]string{
	{"Off", "nothing cut", "", ""},
	{"Lite", "Terse replies, reports ≤150 words; CORE.md offered as first read", "5-15% estimate", "Little; a terse reply can drop a reason the owner wanted"},
	{"Medium", "Builders read CORE + own section + latest verdict only (core.sh, section 3a); plan history archived; CORE 8,000 B, static first (6.1); old tool output kept out of context, path only (6.2)", "30-50% estimate", "Builder misses cross-section context, may add a check round; a kept-out line may be needed (re-read the evidence file)"},
	{"Harsh", "Manager restarts from CORE + HANDOFF at about half context; subagent reports ≤80 words; sticky modes trimmed to skills the chat used; long tool output cut to head and tail", "45-65% estimate", "Restart rebuilds the prompt cache (one expensive turn); nuance lost across restarts; cut output can hide a failure's cause"},
	{"Aggressive", "Code read by symbol (serena or token-savior), builders get diff hunks not whole files, one-line reports", "60-80% estimate", "More misses and fix rounds; GPL-3.0 (serena) or MCP tool-list cost; harder debugging; can cost more than it saves on short tasks"},
	{"Custom", "depends on what you turn on", "varies", "each technique's own; move onto one to read it."},
	{"Auto", "picked per task, named in one line", "varies", "picks change per task; say \"full detail\" to stop a cut."},
}

// saverDetail is the Turns on detail line where it differs from the row's cell (DESIGN-modes §2).
var saverDetail = map[string]string{
	"Custom": "only the techniques you switch on in the list Custom opens under it; enter on a technique turns it on or off and saves at once. With nothing on, no Context saver text is sent, same as Off.",
	"Auto":   "the agent picks per task from 12 techniques (all but Read by symbol) and starts its first reply with Context saver picks: <names, or none>. What you say you need wins; when unsure, it picks less.",
}

// techDownside is each technique's share of its level's Downsides cell; none means no Downsides line.
var techDownside = map[string]string{
	"terse":          "A terse reply can drop a reason the owner wanted",
	"scoped-reads":   "Builder misses cross-section context, may add a check round",
	"output-by-path": "A kept-out line may be needed (re-read the evidence file)",
	"restart-half":   "Restart rebuilds the prompt cache (one expensive turn); nuance lost across restarts",
	"head-tail":      "Cut output can hide a failure's cause",
	"diff-hunks":     "More misses and fix rounds",
	"symbol-reads":   "GPL-3.0 (serena) or MCP tool-list cost; harder debugging; can cost more than it saves on short tasks",
}

// saverSkill is the open chat's Context saver mode string from modes.json (project, then chat: the chat's wins).
func (m Model) saverSkill() string {
	s := m.ctl.snap
	return saverOf(s.modes, s.key, s.root)
}

func saverOf(f control.ModesFile, key, root string) string {
	skill := ""
	for _, md := range append(append([]control.Mode(nil), f.Projects[root]...), f.Chats[key]...) {
		if strings.HasPrefix(md.Skill, "context-saver=") {
			skill = md.Skill
		}
	}
	return skill
}

// techDetail is the detail lines for technique x (DESIGN-modes §2).
func techDetail(x control.Technique) []bline {
	on := txt("Turns on (from "+x.Level+"): "+x.Rule, sFg)
	if x.Unavailable {
		on = txt("Not available until a symbol reader passes its trial and licence check. Turns on (from "+x.Level+"): "+x.Rule, sMuted)
	}
	L := []bline{on}
	if d := techDownside[x.ID]; d != "" {
		L = append(L, txt("Downsides: "+d, sFg))
	}
	if x.ID == "terse" || x.ID == "short-reports" || x.ID == "one-line-reports" {
		L = append(L, txt("When more than one report length is on, the shortest applies.", sMuted))
	}
	return L
}

const keepLine = "Every level keeps: owner words verbatim; never-list tags and gates; checker, QA and tie-breaker full reads, model and effort; pasted evidence in verdicts; error output of a failing command; security and input validation; the bounded-runs rule."

// modesOpen opens the mode picker for the open chat (palette "Modes for this chat").
func (m *Model) modesOpen() (tea.Cmd, bool) {
	s := m.ctl.snap
	if !m.ctlLocal() || s.chat != m.chat.id {
		return m.flash("Open a chat on this machine to set its modes", false), true
	}
	if s.key == "" {
		return m.flash("tec-h can't find this T3 chat's session yet: send a message first", false), true
	}
	m.openBox(&ctlBox{kind: "modes", cur: rowResend, modes: modesEdit{key: s.key, root: s.root}})
	return nil, true
}

// skillModes are the chat's and the project's sticky skills, Context saver left out.
func (m Model) skillModes() (chat, proj []control.Mode) {
	e, f := m.ctl.box.modes, m.ctl.snap.modes
	keep := func(ms []control.Mode) (out []control.Mode) {
		for _, md := range ms {
			if !strings.HasPrefix(md.Skill, "context-saver=") {
				out = append(out, md)
			}
		}
		return
	}
	return keep(f.Chats[e.key]), keep(f.Projects[e.root])
}

func (m Model) modesSpec(cw int) boxSpec {
	b := m.ctl.box
	e := b.modes
	var L []bline
	ap := []seg{{t: "Applies to  ", st: sMuted}}
	for i, s := range modeScopes {
		if i > 0 {
			ap = append(ap, seg{t: "  ·  ", st: sMuted})
		}
		st := sMuted
		if i == e.scope {
			st = sFgB
		}
		ap = append(ap, seg{t: s, st: st})
	}
	L = append(L, bline{segs: ap, row: -1}, bline{segs: []seg{{t: "Skills kept on", st: sFgB}}, row: -1})
	chat, proj := m.skillModes()
	i := 0
	for _, md := range chat {
		where := "this chat"
		if md.Scope == "from-message" {
			where = "from a message"
		}
		L = append(L, bline{segs: []seg{{t: md.Skill, st: sFg}}, row: i, right: seg{t: where, st: sMuted}})
		i++
	}
	for _, md := range proj {
		L = append(L, bline{segs: []seg{{t: md.Skill, st: sFg}}, row: i, right: seg{t: "this project", st: sMuted}})
		i++
	}
	L = append(L, row(rowSkillAdd, seg{t: "+ Add a skill", st: sFg}))
	if e.adding {
		for j, c := range e.cands {
			L = append(L, row(rowSkillNew+j, seg{t: "    " + c, st: sFg}))
		}
	}
	right := seg{t: "once, with your next prompt", st: sMuted}
	if e.sent {
		right = seg{t: "✓ goes with your next prompt", st: sOk}
	}
	L = append(L, bline{segs: []seg{{t: "Send modes again", st: sFg}}, row: rowResend, right: right}, blank(),
		bline{segs: []seg{{t: "Context saver", st: sFgB}}, row: -1})
	cur := m.saverLevel()
	if cur == "" {
		cur = "Off"
	}
	ids, custom := control.CustomIDs(m.saverSkill())
	var sw []bline // the switch view (DESIGN-modes E10): Custom, its techniques, Auto
	mark := func(on bool) string {
		if on {
			return "✓ "
		}
		return "  "
	}
	for j, lv := range saverLevels {
		on, nameSt, red := lv[1], sFg, lv[2]
		switch {
		case lv[0] == "Aggressive":
			on, nameSt, red = "needs symbol reader", sMuted, ""
		case lv[0] == "Custom" && custom && len(ids) == 0:
			on, red = "nothing on, same as Off", ""
		case lv[0] == "Custom" && custom:
			var names []string
			for _, x := range control.Techniques {
				if slices.Contains(ids, x.ID) {
					names = append(names, x.Name)
				}
			}
			on = strconv.Itoa(len(ids)) + " on: " + strings.Join(names, ", ")
		}
		// mark 2 + name 11 + Turns on (cut) + reduction cell 20, right-aligned: the cell never loses its text (k-picker)
		l := bline{segs: []seg{{t: mark(lv[0] == cur), st: sFgB}, {t: padR(lv[0], 11), st: nameSt}, {t: cut(on, max(1, cw-33)), st: sMuted}}, row: rowLevel + j, right: seg{t: red, st: sMuted}}
		L = append(L, l)
		if lv[0] == "Auto" && custom {
			sw = append(sw, l)
		}
		if lv[0] != "Custom" || !custom {
			continue
		}
		sw = append(sw, l)
		for i, x := range control.Techniques {
			// "  " indent + mark 2 + name 17 + rule (cut, the levels' Turns on width) + level cell
			t := bline{segs: []seg{{t: "  " + mark(slices.Contains(ids, x.ID)), st: sFgB}, {t: padR(x.Name, 17), st: sFg}, {t: cut(x.Rule, max(1, cw-33)), st: sMuted}},
				row: rowTech + i, right: seg{t: x.Level, st: sMuted}}
			if x.Unavailable {
				t.segs[1].st, t.segs[2].t, t.right = sMuted, "needs symbol reader", seg{}
			}
			L = append(L, t)
			sw = append(sw, t)
		}
	}
	var det []bline
	if j := b.cur - rowLevel; j > 0 && j < len(saverLevels) {
		lv := saverLevels[j]
		on, st := "Turns on: "+firstNonEmpty(saverDetail[lv[0]], lv[1]), sFg
		if lv[0] == "Aggressive" {
			on, st = "Not available until a symbol reader (serena or token-savior) passes its trial and licence check. "+on, sMuted
		}
		det = []bline{blank(), txt(on, st), txt("Downsides: "+lv[3], sFg)}
	}
	tech := custom && b.cur >= rowTech && b.cur < rowTech+len(control.Techniques)
	if tech {
		det = append([]bline{blank()}, techDetail(control.Techniques[b.cur-rowTech])...)
	}
	L = append(append(L, det...), blank(), txt(keepLine, sMuted))
	set := "set"
	if tech {
		set = "on/off"
	}
	keys := []hint{{"j/k", "move", 1}, {"@open", set, 1}, {"@picker.column", "applies to", 2}, {"x", "remove", 3}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}
	sp := boxSpec{title: "Modes for " + cut(m.chatTitle(), 50), w: 96, lines: L, keys: keys}
	if (tech || custom && b.cur == rowLevel+len(saverLevels)-1) && len(m.boxBody(sp, cw)) > m.bodyH()-2 {
		sp.lines = append(sw, det...)
		keys[2].label = modeScopes[e.scope] // "Applies to" is hidden here: the hint names the scope (design-check-R2TM-D-r3 #1)
	}
	return sp
}

// saveModes rewrites modes.json as it is on disk now, through UpdateWatch (W.5 baseline).
// fn returning false writes nothing; the message then only refreshes the screen.
func saveModes(fn func(*control.ModesFile) bool, ok string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := control.UpdateWatch(ctx, func(w *control.Watch) error {
			f, err := control.ReadModes()
			if err != nil {
				return err
			}
			if !fn(&f) {
				ok = ""
				return nil
			}
			b, err := json.MarshalIndent(f, "", "  ")
			if err != nil {
				return err
			}
			return w.Save(filepath.Join(paths.Config(), "modes.json"), append(b, '\n'))
		})
		if errors.Is(err, control.ErrWatchBusy) {
			err = errBusy
		}
		if err != nil {
			err = prefixErr("Couldn't save: modes.json: ", err)
		}
		return ctlSaveMsg{kind: "modes", err: err, ok: ok}
	}
}

// setMode replaces the modes matching drop in the scope's list with md (md.Skill "" removes only).
func setMode(f *control.ModesFile, scope int, key, root string, drop func(control.Mode) bool, md control.Mode) {
	if f.Chats == nil {
		f.Chats = map[string][]control.Mode{}
	}
	if f.Projects == nil {
		f.Projects = map[string][]control.Mode{}
	}
	list, put := f.Chats[key], func(l []control.Mode) { f.Chats[key] = l }
	if scope == 2 {
		list, put = f.Projects[root], func(l []control.Mode) { f.Projects[root] = l }
	}
	var out []control.Mode
	for _, x := range list {
		if !drop(x) {
			out = append(out, x)
		}
	}
	if md.Skill != "" {
		out = append(out, md)
	}
	put(out)
}

func modeOf(skill string, scope int, now time.Time) control.Mode {
	switch scope {
	case 1:
		return control.Mode{Skill: skill, Scope: "from-message", From: now}
	case 2:
		return control.Mode{Skill: skill, Scope: "project"}
	}
	return control.Mode{Skill: skill, Scope: "chat"}
}

func (m *Model) modesEnter() tea.Cmd {
	b := m.ctl.box
	e := &b.modes
	b.note = ""
	now := m.o.Now()
	switch cur := b.cur; {
	case cur == rowResend:
		key := e.key
		e.sent = true
		return func() tea.Msg {
			err := control.SendModesAgain(key, now)
			if err != nil {
				err = prefixErr("Couldn't mark the modes to send again: ", err)
			}
			return ctlSaveMsg{kind: "modes", err: err, ok: "Modes go with your next prompt"}
		}
	case cur == rowSkillAdd:
		e.adding = !e.adding
		e.cands = nil
		if e.adding { // ReadLoads walks every SKILL.md: off the UI goroutine
			home := m.o.Home
			return func() tea.Msg {
				var c modeCandsMsg
				for _, s := range control.ReadLoads(filepath.Join(home, ".claude"), home, true).Skills {
					c = append(c, s.Name)
				}
				return c
			}
		}
	case cur >= rowSkillNew && cur-rowSkillNew < len(e.cands):
		skill, sc, key, root := e.cands[cur-rowSkillNew], e.scope, e.key, e.root
		e.adding, b.cur = false, rowSkillAdd
		return saveModes(func(f *control.ModesFile) bool {
			setMode(f, sc, key, root, func(x control.Mode) bool { return x.Skill == skill }, modeOf(skill, sc, now))
			return true
		}, skill+" kept on")
	case cur >= rowLevel && cur < rowLevel+len(saverLevels):
		lv := saverLevels[cur-rowLevel][0]
		if lv == "Aggressive" {
			return m.flash("Aggressive needs a symbol reader; it is not available yet.", false) // R2.D: enter on it flashes
		}
		return m.saveSaver(func(cur string) (string, bool) {
			switch {
			case lv == "Off":
				return "", true
			case lv == "Custom" && strings.HasPrefix(cur, "context-saver=custom:"):
				return cur, true
			case lv == "Custom": // start from the level now on
				return control.CustomSkill(control.LevelTechniques(strings.TrimPrefix(cur, "context-saver="))), true
			}
			return "context-saver=" + strings.ToLower(lv), true
		}, "Context saver: "+lv)
	case cur >= rowTech && cur < rowTech+len(control.Techniques):
		ids, custom := control.CustomIDs(m.saverSkill())
		if !custom { // the level left Custom outside the picker: the row is gone
			return nil
		}
		x := control.Techniques[cur-rowTech]
		if x.Unavailable {
			return m.flash(x.Name+" needs a symbol reader; it is not available yet.", false)
		}
		on := !slices.Contains(ids, x.ID) // the direction the user sees; applied to the set on disk
		state := " off, "
		if on {
			state = " on, "
		}
		return m.saveSaver(func(cur string) (string, bool) {
			ids, custom := control.CustomIDs(cur)
			if !custom { // modes.json left Custom since the screen was read: save nothing
				return "", false
			}
			ids = slices.DeleteFunc(ids, func(id string) bool { return id == x.ID })
			if on {
				ids = append(ids, x.ID)
			}
			return control.CustomSkill(ids), true
		}, x.Name+state+modeScopes[e.scope])
	}
	return nil
}

// saveSaver puts next(the Context saver on disk now) ("" = none) as the Context saver of the picker's scope,
// so a second change before the first is read back builds on it; next's false saves nothing.
func (m *Model) saveSaver(next func(cur string) (string, bool), ok string) tea.Cmd {
	e := m.ctl.box.modes
	sc, key, root, now := e.scope, e.key, e.root, m.o.Now()
	return saveModes(func(f *control.ModesFile) bool {
		skill, write := next(saverOf(*f, key, root))
		if !write {
			return false
		}
		md := control.Mode{}
		if skill != "" {
			md = modeOf(skill, sc, now)
		}
		setMode(f, sc, key, root, func(x control.Mode) bool { return strings.HasPrefix(x.Skill, "context-saver=") }, md)
		return true
	}, ok)
}

// modeCandsMsg is the skills the mode picker can keep on, read in the background.
type modeCandsMsg []string

func (m *Model) onModeCands(c modeCandsMsg) {
	if b := m.ctl.box; b != nil && b.kind == "modes" && b.modes.adding {
		b.modes.cands = c
	}
}

// modesRemove removes the skill row under the cursor (x).
func (m *Model) modesRemove() tea.Cmd {
	b := m.ctl.box
	chat, proj := m.skillModes()
	i, e := b.cur, b.modes
	var md control.Mode
	sc := 0
	switch {
	case i >= 0 && i < len(chat):
		md = chat[i]
	case i >= len(chat) && i < len(chat)+len(proj):
		md, sc = proj[i-len(chat)], 2
	default:
		return nil
	}
	return saveModes(func(f *control.ModesFile) bool {
		setMode(f, sc, e.key, e.root, func(x control.Mode) bool { return x.Skill == md.Skill }, control.Mode{})
		return true
	}, md.Skill+" removed")
}
