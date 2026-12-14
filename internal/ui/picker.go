package ui

import (
	"context"
	"fmt"
	"strings"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// The model picker (plan S2-MP 2.a-2.f, DESIGN.md 7.12): a provider rail with Favorites first, that provider's models
// with the list's own search, and the reasoning levels of the model under the cursor.

// launch is one machine's new-chat choice: the model, its level id ("" = the model's default), Fast and Ultracode.
type launch struct {
	c           data.ModelChoice
	level       string
	fast, ultra bool
	picked      bool
}

// pickState is the model picker's state while it is open.
type pickState struct {
	label       string // the machine whose catalog it shows
	col         int    // 0 rail, 1 models, 2 reasoning
	rail        int    // 0 Favorites, i = Providers[i-1]
	lvl         int    // reasoning row that will be used; -1 none
	model       string // the model lvl belongs to
	fast, ultra bool
	confirm     bool // the update confirm line is showing
}

// starReq is a favorite change waiting for its machine.
type starReq struct {
	label, name string
	c           data.ModelChoice
	on, sent    bool
}

type starMsg struct {
	req starReq
	err error
}

func choiceKey(c data.ModelChoice) string { return c.Provider + "\x00" + c.Model }

// findModel is the catalog entry of a choice.
func findModel(cat data.Catalog, c data.ModelChoice) (data.CatModel, bool) {
	for _, p := range cat.Providers {
		if p.ID != c.Provider {
			continue
		}
		for _, x := range p.Models {
			if x.Slug == c.Model {
				return x, true
			}
		}
	}
	return data.CatModel{}, false
}

func defaultLevel(cm data.CatModel) int {
	for i, l := range cm.Levels {
		if l.Default {
			return i
		}
	}
	return -1
}

func levelIndex(cm data.CatModel, id string) int {
	for i, l := range cm.Levels {
		if l.ID == id {
			return i
		}
	}
	return -1
}

// railName is a provider's rail text: its display name, with the instance id when two listed providers share the
// name ("name · id" when it fits w, else the id alone).
func railName(cat data.Catalog, i, w int) []cell {
	p := cat.Providers[i]
	n := 0
	for _, q := range cat.Providers {
		if q.Name == p.Name {
			n++
		}
	}
	switch {
	case n < 2:
		return []cell{ce(p.Name, sFg)}
	case rlen(p.Name+" · "+p.ID) <= w:
		return []cell{ce(p.Name, sFg), ce(" · "+p.ID, sMuted)}
	}
	return []cell{ce(p.ID, sFg)}
}

func cellsText(cs []cell) string {
	var b strings.Builder
	for _, c := range cs {
		b.WriteString(c.t)
	}
	return b.String()
}

// pickRows are the model rows of rail entry r: Favorites in rail order, then each provider's model order; or a provider's models.
func (m Model) pickRows(r, provW int) []list.Item {
	mm := m.models[m.pk.label]
	cat := mm.cat
	fav := map[string]bool{}
	for _, c := range cat.Favorites {
		fav[choiceKey(c)] = true
	}
	chosen := choiceKey(mm.pick.c)
	var out []list.Item
	add := func(pi int, cm data.CatModel, favRow bool) {
		c := data.ModelChoice{Provider: cat.Providers[pi].ID, Model: cm.Slug}
		it := modelItem{c: c, m: cm, prov: cellsText(railName(cat, pi, provW)), fav: fav[choiceKey(c)], chosen: choiceKey(c) == chosen, favRow: favRow}
		if favRow && len(out) < 9 {
			it.num = fmt.Sprint(len(out) + 1)
		}
		out = append(out, it)
	}
	if r > 0 {
		for _, cm := range cat.Providers[r-1].Models {
			add(r-1, cm, false)
		}
		return out
	}
	if len(cat.Providers) == 0 { // a catalog with favorites only: show them as they are
		for i, c := range cat.Favorites {
			it := modelItem{c: c, m: data.CatModel{Slug: c.Model, Name: c.Model}, prov: c.Provider, fav: true, chosen: choiceKey(c) == chosen, favRow: true}
			if i < 9 {
				it.num = fmt.Sprint(i + 1)
			}
			out = append(out, it)
		}
		return out
	}
	all := noFavorites(cat) // nothing starred (tec-h's own catalog never has any): the first rail entry lists every model
	for pi, p := range cat.Providers {
		for _, cm := range p.Models {
			if all || fav[choiceKey(data.ModelChoice{Provider: p.ID, Model: cm.Slug})] {
				add(pi, cm, true)
			}
		}
	}
	return out
}

// noFavorites is a catalog with providers and no favorites: rail entry 0 is "All models", not an empty Favorites.
func noFavorites(cat data.Catalog) bool { return len(cat.Favorites) == 0 && len(cat.Providers) > 0 }

// digitsWord is what 1-9 does in the key row: the first rail entry's rows are favorites, or every model on "All models".
func (m Model) digitsWord() string {
	if noFavorites(m.pickCat()) {
		return "pick"
	}
	return "favorite"
}

// pickOwn is a picker on tec-h's own entry: no T3 there, so no T3 notes or update.
func (m Model) pickOwn() bool {
	b := m.backendByLabel(m.pk.label)
	return b != nil && data.IsOwn(b)
}

// pickModel opens the picker for the machine new chats use (model.pick).
func (m *Model) pickModel() (tea.Cmd, bool) {
	be := m.newBackend()
	if be == nil {
		return m.flash("Pick a project first.", false), false
	}
	l := label(be)
	mm := m.models[l]
	if !mm.have {
		delete(m.modelsAsk, l) // loading, or an earlier error: ask again
	}
	m.pk = pickState{label: l, col: 1, lvl: -1, fast: mm.pick.fast, ultra: mm.pick.ultra}
	m.overlay, m.menu = ovPicker, nil
	m.picker.ResetFilter()
	return tea.Batch(m.fillPicker(""), m.pump()), true
}

// fillPicker lists the rail entry's models and selects sel (a choice key), else the current choice, else the first row.
func (m *Model) fillPicker(sel string) tea.Cmd {
	items := m.pickRows(m.pk.rail, 12)
	cmd := setRows(&m.picker, items)
	want := 0
	for i, it := range m.picker.VisibleItems() {
		mi := it.(modelItem)
		if k := choiceKey(mi.c); k == sel || sel == "" && mi.chosen {
			want = i
		}
	}
	m.picker.Select(want)
	m.pk.model = ""
	m.syncLevel()
	return tag(lPicker, cmd)
}

// syncLevel puts the reasoning row on the current choice's level, else the model's default, when the cursor model changed.
func (m *Model) syncLevel() {
	it, ok := m.picker.SelectedItem().(modelItem)
	if !ok {
		m.pk.model, m.pk.lvl = "", -1
		return
	}
	if k := choiceKey(it.c); k != m.pk.model {
		m.pk.model = k
		m.pk.lvl = defaultLevel(it.m)
		if p := m.models[m.pk.label].pick; choiceKey(p.c) == k && p.level != "" {
			m.pk.lvl = levelIndex(it.m, p.level)
		}
	}
}

func (m Model) pickCat() data.Catalog { return m.models[m.pk.label].cat }

func (m Model) pickCur() (modelItem, bool) {
	it, ok := m.picker.SelectedItem().(modelItem)
	return it, ok
}

// pickKey handles a component key in the picker: the rail and the reasoning column move by hand; the model list is a list.
func (m *Model) pickKey(k tea.KeyMsg, upd func(int) tea.Cmd) tea.Cmd {
	if m.picker.FilterState() != list.Filtering && m.pk.col != 1 && k.String() != "/" {
		d := map[string]int{"up": -1, "k": -1, "down": 1, "j": 1}[k.String()]
		switch {
		case d == 0:
		case m.pk.col == 0:
			if r := max(0, min(len(m.pickCat().Providers), m.pk.rail+d)); r != m.pk.rail {
				m.pk.rail = r
				m.picker.ResetFilter()
				return m.fillPicker("")
			}
		case m.pk.col == 2:
			if it, ok := m.pickCur(); ok && m.pickCat().Options {
				m.pk.lvl = max(0, min(len(it.m.Levels)-1, m.pk.lvl+d))
			}
		}
		return nil
	}
	if k.String() == "/" {
		m.pk.col = 1
	}
	cmd := upd(lPicker)
	m.syncLevel()
	return cmd
}

// pickColumn moves between rail, models and reasoning; reasoning is skipped when it cannot be used.
func (m *Model) pickColumn(d int) {
	it, ok := m.pickCur()
	reason := ok && m.pickCat().Options && len(it.m.Levels) > 0
	for range 3 {
		m.pk.col = (m.pk.col + d + 3) % 3
		if m.pk.col != 2 || reason {
			return
		}
	}
}

// pickOpen is enter in the picker: on the rail it moves to the models; elsewhere it chooses the model under the cursor.
func (m *Model) pickOpen() {
	if m.pk.col == 0 {
		m.pk.col = 1
		return
	}
	if it, ok := m.pickCur(); ok {
		m.choose(it, m.pk.lvl)
	}
}

// choose keeps the choice for this machine's new chats and closes the picker.
func (m *Model) choose(it modelItem, lvl int) {
	mm := m.models[m.pk.label]
	ln := launch{c: it.c, picked: true}
	if mm.cat.Options {
		if it.m.ReasoningID != "" && lvl >= 0 && lvl < len(it.m.Levels) {
			ln.level = it.m.Levels[lvl].ID
		}
		ln.fast, ln.ultra = m.pk.fast && it.m.Fast != nil, m.pk.ultra && it.m.Ultra
	}
	mm.pick = ln
	m.models[m.pk.label] = mm
	m.overlay = ovNone
}

// pickFavorite chooses Favorites row n (1-9) with the model's default level, Fast and Ultracode off.
func (m *Model) pickFavorite(n int) {
	rows := m.pickRows(0, 12)
	if n < 1 || n > len(rows) {
		return
	}
	it := rows[n-1].(modelItem)
	m.pk.fast, m.pk.ultra = false, false
	m.choose(it, defaultLevel(it.m))
}

// pickStar adds or removes the model under the cursor from T3's favorites, through pump on that machine.
func (m *Model) pickStar() tea.Cmd {
	it, ok := m.pickCur()
	if !ok || m.starReq != nil {
		return nil
	}
	m.starReq = &starReq{label: m.pk.label, name: it.m.Name, c: it.c, on: !it.fav}
	return m.pump()
}

func (m *Model) onStar(r starMsg) tea.Cmd {
	m.busy[r.req.label] = false
	m.starReq = nil
	if r.err != nil {
		return tea.Batch(m.flash("Couldn't star: "+oneLine(r.err.Error()), true), m.pump())
	}
	what := " added to favorites"
	if !r.req.on {
		what = " removed from favorites"
	}
	delete(m.modelsAsk, r.req.label) // reload the catalog so the star shows
	return tea.Batch(m.flash(r.req.name+what, false), m.pump())
}

// startStar is the pump step for a waiting star.
func (m *Model) startStar(start func(data.Backend, *bool, func(context.Context) tea.Msg)) {
	r := m.starReq
	if r == nil || r.sent {
		return
	}
	be := m.backendByLabel(r.label)
	due := true
	req := *r
	start(be, &due, func(ctx context.Context) tea.Msg {
		return starMsg{req: req, err: be.StarModel(ctx, req.c, req.on)}
	})
	r.sent = !due // its result clears starReq
}

// pickToggle switches Fast or Ultracode, only for a model that has it on a machine whose t3 passes options.
func (m *Model) pickToggle(ultra bool) {
	it, ok := m.pickCur()
	if !ok || !m.pickCat().Options {
		return
	}
	switch {
	case ultra && it.m.Ultra:
		m.pk.ultra = !m.pk.ultra
	case !ultra && it.m.Fast != nil:
		m.pk.fast = !m.pk.fast
	}
}

// pickUpdate is T (2.f): on a machine whose t3 cannot pass options, confirm, then start an agent chat there that updates T3.
func (m *Model) pickUpdate() (tea.Cmd, bool) {
	mm := m.models[m.pk.label]
	from, to := mm.cat.T3Version, m.models[data.LocalLabel].cat.T3Version
	name := machineName(m.backendByLabel(m.pk.label))
	switch {
	case !mm.have || mm.cat.Options || m.pickOwn():
		return m.flash("Nothing to update", false), true
	case from == "":
		return m.flash("T3 version unknown on "+name, false), true
	case to == "":
		return m.flash("T3 version unknown on "+machineName(m.backendByLabel(data.LocalLabel)), false), true
	case from == to:
		return m.flash("Nothing to update", false), true
	case !m.pk.confirm:
		m.pk.confirm = true
		return nil, true
	}
	it, ok := m.pickCur()
	if !ok {
		return m.flash("Pick a model first.", false), false
	}
	m.overlay, m.pk.confirm = ovNone, false
	if cmd, ok := m.newChat(); !ok || label(m.chat.be) != m.pk.label {
		return tea.Batch(cmd, m.flash("Pick a project on "+name+" first.", false)), false
	}
	return m.startChat(m.chat, updatePrompt(m.pk.label, from, to), it.c, nil), true
}

// updatePrompt is the update agent's first message (plan S2-MP 2.f), word for word.
func updatePrompt(machine, from, to string) string {
	return "Update T3 Code on this machine (" + machine + ") from t3 " + from + " to " + to + ", the version the Mac runs.\n" +
		"Use `t3 update " + to + "` (the running t3 is under ~/.t3/runtime/versions/); restarting the T3 server from here needs `--yes`, because there is no prompt. Do not change T3's settings, projects or chats.\n" +
		"Before anything restarts the T3 server, reply with the exact commands you will run, because this chat runs on that server.\n" +
		"When done, run `t3 --version` and `t3 thread start --help` and reply with both outputs. If the update needs a password, a login or a choice, stop and say what is needed."
}

// launchOpts are the --option values a new chat on machine l passes (2.d): the level, Fast, Ultracode, nothing else.
func (m Model) launchOpts(l string) []data.ModelOption {
	mm := m.models[l]
	cm, ok := findModel(mm.cat, mm.pick.c)
	if !ok || !mm.cat.Options {
		return nil
	}
	var out []data.ModelOption
	if lv := effLevel(cm, mm.pick); lv != "" {
		out = append(out, data.ModelOption{ID: cm.ReasoningID, Value: lv})
	}
	if mm.pick.fast && cm.Fast != nil {
		out = append(out, *cm.Fast)
	}
	if mm.pick.ultra && cm.Ultra {
		out = append(out, data.ModelOption{ID: "ultracode", Value: "true"})
	}
	return out
}

// effLevel is the level a new chat uses: the one picked, else the model's default, else none.
func effLevel(cm data.CatModel, ln launch) string {
	if cm.ReasoningID == "" {
		return ""
	}
	if ln.level != "" {
		return ln.level
	}
	if i := defaultLevel(cm); i >= 0 {
		return cm.Levels[i].ID
	}
	return ""
}

// newText is the new-chat model as the status bar and the new-chat header show it: provider, then model with level, fast, ultracode.
func (m Model) newText() (prov, rest string) {
	l := label(m.newBackend())
	mm := m.models[l]
	p := mm.pick
	rest = shortModel(p.c.Model)
	if cm, ok := findModel(mm.cat, p.c); ok && mm.cat.Options {
		if lv := effLevel(cm, p); lv != "" {
			rest += " · " + lv
		}
		if p.fast && cm.Fast != nil {
			rest += " · fast"
		}
		if p.ultra && cm.Ultra {
			rest += " · ultracode"
		}
	}
	return p.c.Provider, rest
}

// ---- drawing ----

func (m Model) pickerBlock(w, h int) []string {
	bw, bh := min(w-4, 100), min(h-2, 20)
	bx, by := (w-bw)/2, max(0, (h-bh)/2)
	iw, cwid := bw-2, bw-4
	ra, la := 16, 19
	if bw >= 96 {
		ra, la = 26, 22
	}
	ra, la = min(ra, iw/3), min(la, iw/3) // small windows keep three columns
	ma := max(1, iw-ra-la-2)
	mm := m.models[m.pk.label]
	cat := mm.cat
	var full []string // the cursor model in full above the bottom row, always (7.22); the lists give up the rows
	if cur, ok := m.pickCur(); ok && mm.have {
		d := m.delegate(true)
		for _, p := range cat.Providers {
			if p.ID == cur.c.Provider && p.Name != p.ID { // the own catalog names a provider by its id: say it once
				d.mach = p.Name
			}
		}
		full = d.rowFullText(cur, cwid)
		full = full[:min(len(full), max(0, bh-7))]
	}
	bottom := m.pickBottom(m.pickCur())
	lh := max(1, bh-5-len(full)-map[bool]int{true: 1}[len(full) > 0])
	if len(bottom) == 0 { // nothing for the bottom row (own entries): the list takes its row and rule
		lh += 2
	}
	name := machineName(m.backendByLabel(m.pk.label))
	title := "Model for new chats on " + name
	if !mm.have {
		var msg [][2]interface{}
		switch {
		case mm.err == "":
			msg = [][2]interface{}{{m.spinnerLine() + " Loading models on " + name + "…", sMuted}}
		case strings.Contains(mm.err, "unknown verb catalog"):
			msg = [][2]interface{}{{"Model list unavailable.", sErr}, {mm.err, sMuted}, {name + " runs an older tec-h. Install the new one there.", sFg}}
		default:
			msg = [][2]interface{}{{"Model list unavailable.", sErr}, {mm.err, sMuted}, {"Press r to try again.", sFg}}
		}
		return overlay(w, h, box(bw, bh, title, "", true, msgLines(iw, msg...)), bx, by)
	}
	head := func(wd int, cs ...cell) string { return " " + cols(max(0, wd-2), false, false, cs...) + " " }
	headStyle := func(on bool) lipgloss.Style {
		if on {
			return sFgB
		}
		return sMuted
	}
	cur, hasCur := m.pickCur()
	search := head(ma, ce("/ ", sMuted), ce("Search models", sMuted))
	if m.picker.FilterState() != list.Unfiltered { // the input's view is already styled: drawn as Projects draws its filter line, outside cols
		search = " " + sFgB.Render("/ ") + fit(m.picker.FilterInput.View(), max(0, ma-4)) + " "
	}
	curName := ""
	if hasCur {
		curName = strings.TrimPrefix(cur.m.Name, "Claude ")
	}
	body := []string{head(ra, ce("Providers", headStyle(m.pk.col == 0))) + " " + search + " " +
		head(la, ce("Reasoning", headStyle(m.pk.col == 2 && cat.Options)), sp(1), cs(curName, sMuted).right())}
	rail := m.railRows(ra, lh)
	var models []string
	if len(m.picker.VisibleItems()) == 0 && m.picker.FilterValue() != "" {
		models = msgLines(ma, [2]interface{}{fmt.Sprintf("No model matches %q.", m.picker.FilterValue()), sFg}, [2]interface{}{"backspace edits the search, esc clears it.", sMuted})
	} else {
		models = m.drawList(lPicker, m.picker, m.pk.col == 1, ma, lh)
	}
	var reason []string
	switch {
	case !hasCur:
	case len(cur.m.Levels) == 0:
		reason = msgLines(la, [2]interface{}{"No reasoning levels for this model.", sMuted})
	default:
		for i, l := range cur.m.Levels {
			st, mark := sFg, ""
			if !cat.Options {
				st = sMuted
			} else if i == m.pk.lvl {
				mark = " ✓"
			}
			def := ""
			if l.Default {
				def = " default"
			}
			reason = append(reason, cols(la, cat.Options && m.pk.col == 2 && i == m.pk.lvl, true, sp(1), cs(l.Label, st), ce(def, sMuted), cw(mark, sFgB, 2), sp(1)))
		}
	}
	at := func(ls []string, i, wd int) string {
		if i < len(ls) {
			return ls[i]
		}
		return strings.Repeat(" ", wd)
	}
	for i := range lh {
		body = append(body, at(rail, i, ra)+" "+at(models, i, ma)+" "+at(reason, i, la))
	}
	body = append(body, stripBody(full, iw)...)
	if len(bottom) > 0 {
		body = append(body, ruleMark, " "+renderBar(giveWay(bottom, cwid, seg{t: "   "}), cwid)+" ")
	}
	return overlay(w, h, box(bw, bh, title, m.pickLabel(lh), true, body), bx, by)
}

func (m Model) railRows(ra, lh int) []string {
	cat := m.pickCat()
	first := "Favorites"
	if noFavorites(cat) {
		first = "All models"
	}
	out := []string{cols(ra, m.pk.rail == 0, m.pk.col == 0, sp(1), cs(first, sFg), sp(1))}
	for i, p := range cat.Providers {
		if len(out) >= lh {
			break
		}
		mark := cw("", sFg, 0)
		mw := 0
		switch p.Status {
		case "error":
			mark, mw = ce(" ✕", sErr), 2
		case "warning":
			mark, mw = ce(" ✕", sWarn), 2
		}
		name := railName(cat, i, ra-2)
		cells := []cell{sp(1)}
		if len(name) == 1 {
			name[0] = cw(name[0].t, name[0].st, min(rlen(name[0].t), max(0, ra-2-mw)))
		}
		cells = append(append(cells, name...), cs("", sFg), mark, sp(1))
		out = append(out, cols(ra, m.pk.rail == i+1, m.pk.col == 0, cells...))
	}
	return out
}

// pickLabel is the picker's bottom label: search count, hidden rows, or the favorites or models count.
func (m Model) pickLabel(lh int) string {
	tot := len(m.picker.Items())
	vis := len(m.picker.VisibleItems())
	switch {
	case m.picker.FilterValue() != "":
		return fmt.Sprintf("%d of %d", vis, tot)
	case vis > lh:
		return fmt.Sprintf("%d of %d models", lh, tot)
	case m.pk.rail == 0 && !noFavorites(m.pickCat()):
		return fmt.Sprintf("%d favorites", tot)
	}
	if tot == 1 {
		return "1 model"
	}
	return fmt.Sprintf("%d models", tot)
}

// pickBottom is the row under the rule: Fast, Ultracode and the access note; on a machine whose t3 cannot pass
// options, why and the update key; the update confirm line.
func (m Model) pickBottom(cur modelItem, hasCur bool) []bfield {
	name := machineName(m.backendByLabel(m.pk.label))
	cat := m.pickCat()
	to := m.models[data.LocalLabel].cat.T3Version
	access := bfield{right: true, segs: []seg{{t: "Access: set by T3", st: sMuted}}}
	k := func(id string) string { return m.firstKey(id) }
	switch {
	case m.pickOwn(): // tec-h's own catalog: no T3 to update or to set access, and no model options yet
		return nil
	case m.pk.confirm:
		return []bfield{{pr: 1, keep: true,
			segs:  []seg{{t: "Start an agent on " + name + " that updates T3 to " + to + "? ", st: sFg}, {t: k("picker.update"), st: sFgB}, {t: " again to start, ", st: sFg}, {t: k("overlay.close"), st: sFgB}, {t: " to cancel", st: sFg}},
			short: []seg{{t: "Update T3 on " + name + " to " + to + " with an agent? ", st: sFg}, {t: k("picker.update"), st: sFgB}, {t: " starts, ", st: sFg}, {t: k("overlay.close"), st: sFgB}, {t: " cancels", st: sFg}}}}
	case !cat.Options:
		f := []bfield{{pr: 1, keep: true, segs: []seg{{t: "needs a newer T3 on " + name, st: sWarn}}},
			{pr: 2, keep: true, segs: []seg{{t: k("picker.update"), st: sFgB}, {t: " send agent to update", st: sMuted}}}}
		access.pr = 3
		f = append(f, access)
		if hasCur && cur.m.Fast != nil {
			f = append(f, bfield{pr: 4, segs: []seg{{t: k("picker.fast") + " Standard / Fast", st: sMuted}}})
		}
		if hasCur && cur.m.Ultra {
			f = append(f, bfield{pr: 5, segs: []seg{{t: k("picker.ultracode") + " Ultracode off", st: sMuted}}})
		}
		return f
	}
	var f []bfield
	if hasCur && cur.m.Fast != nil {
		std, fst := sFgB, sMuted
		if m.pk.fast {
			std, fst = sMuted, sFgB
		}
		f = append(f, bfield{pr: 2, segs: []seg{{t: k("picker.fast") + " ", st: sFgB}, {t: "Standard", st: std}, {t: " / ", st: sMuted}, {t: "Fast", st: fst}}})
	}
	if hasCur && cur.m.Ultra {
		on, st := "off", sMuted
		if m.pk.ultra {
			on, st = "on", sFgB
		}
		f = append(f, bfield{pr: 3, segs: []seg{{t: k("picker.ultracode") + " ", st: sFgB}, {t: "Ultracode ", st: sFg}, {t: on, st: st}}})
	}
	access.pr = 4
	return append(f, access)
}
