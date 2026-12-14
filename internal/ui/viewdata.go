package ui

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

// load is one read a view waits on: due (wanted), busy (asked), have (answered once).
type load struct {
	have, due, busy bool
	err             string
	at              time.Time
}

func (l load) loading() bool { return !l.have && l.err == "" && (l.due || l.busy) }

// want marks a read due unless it is answered or under way; force marks it due again (r).
func (l *load) want(force bool) {
	if force || !l.have && !l.busy && l.err == "" {
		l.due = true
		if force {
			l.err = ""
		}
	}
}

type detailRes struct {
	d   data.CommitDetail
	err string
}

type statsRes struct {
	load
	rows []data.ChatStats
}

type appsRes struct {
	load
	apps      []data.App
	deep      load
	deepApps  []data.App
	deepStart time.Time
}

// viewState is what the views read and what they show besides the remembered settings.
type viewState struct {
	key        string // machine label | project path the Git data and the side caches are for
	log, blog  load
	lg, blg    data.GitLog
	bref       string // the branch whose graph shows (Branches enter); "" = all
	prs        load
	pl         data.PRList
	diff       bool // the Diff shows over the Graph
	diffHash   string
	prOff      bool                 // enter hid the PR detail area
	details    map[string]detailRes // by hash, until the project changes or r
	detailDue  string
	detailBusy map[string]bool
	settleGen  int
	stats      map[string]*statsRes // by "label|project" ("label|" = every project)
	ag         load
	agRows     []data.AgentStats
	agKey      string
	apps       map[string]*appsRes // by machine label
	peek       bool                // below 120 columns: the panel shows over the list (not the setting)
	slide      int                 // slide frame 1-3 while sliding; 0 at rest
	slideOpen  bool                // the slide runs towards open
	slideGen   int
	slideBusy  bool
	cpick      *chatPick
	dkey       diffKey // what the Diff page was built from

	gitL, branchL, prL, statsL, agStatsL, appsL list.Model
	dvp                                         viewport.Model // the Diff
}

func newViewState() *viewState {
	return &viewState{details: map[string]detailRes{}, detailBusy: map[string]bool{}, stats: map[string]*statsRes{}, apps: map[string]*appsRes{}}
}

type gitMsg struct {
	label, project, ref string
	lg                  data.GitLog
	err                 error
}

type prsMsg struct {
	label, project string
	pl             data.PRList
	err            error
}

type detailMsg struct {
	label, project, hash string
	d                    data.CommitDetail
	err                  error
}

type statsMsg struct {
	key, label string
	rows       []data.ChatStats
	err        error
}

type agStatsMsg struct {
	label, project string
	rows           []data.AgentStats
	err            error
}

type appsMsg struct {
	label string
	deep  bool
	apps  []data.App
	err   error
}

// settleMsg fires once the Graph cursor has rested 150 ms (4.9.a).
type settleMsg struct{ gen int }

// projectKey is the loaded project's "label|path", "" with none.
func (m Model) projectKey() string {
	if m.loadedBE == nil || m.loadedProj == nil {
		return ""
	}
	return label(m.loadedBE) + "|" + m.loadedProj.Path
}

// resetProject drops what belonged to the last project.
func (m *Model) resetProject(k string) {
	v := m.vw
	v.key, v.log, v.blog, v.prs, v.lg, v.blg, v.pl, v.bref, v.diff = k, load{}, load{}, load{}, data.GitLog{}, data.GitLog{}, data.PRList{}, "", false
	v.details, v.detailDue, v.detailBusy = map[string]detailRes{}, "", map[string]bool{}
	v.ag, v.agRows, v.agKey = load{}, nil, ""
	v.gitL.SetItems(nil)
	v.branchL.SetItems(nil)
	v.prL.SetItems(nil)
	v.agStatsL.SetItems(nil)
}

// statsKeys are the ChatStats reads the Stats scope needs: this project, every project, or every machine.
func (m Model) statsKeys() []string {
	switch m.st.Stats.Scope {
	case "all":
		if m.loadedBE != nil {
			return []string{label(m.loadedBE) + "|"}
		}
	case "machines":
		var out []string
		for _, b := range m.machines {
			out = append(out, label(b)+"|")
		}
		return out
	default:
		if k := m.projectKey(); k != "" {
			return []string{k}
		}
	}
	return nil
}

func (m *Model) statsRes(k string) *statsRes {
	r := m.vw.stats[k]
	if r == nil {
		r = &statsRes{}
		m.vw.stats[k] = r
	}
	return r
}

func (m *Model) appsRes(l string) *appsRes {
	r := m.vw.apps[l]
	if r == nil {
		r = &appsRes{}
		m.vw.apps[l] = r
	}
	return r
}

// markViewDue asks for what the view on screen shows and has not read; force reads it again (r).
func (m *Model) markViewDue() { m.wantView(false) }

func (m *Model) wantView(force bool) {
	v := m.vw
	if k := m.projectKey(); k != v.key {
		m.resetProject(k)
	}
	if m.views.StatsRows && m.projectKey() != "" {
		m.statsRes(m.projectKey()).want(false)
		if m.paneOpen {
			m.wantAgents(false)
		}
	}
	switch m.tab() {
	case "git":
		if m.projectKey() == "" {
			return
		}
		switch {
		case m.gitSub() == "prs":
			v.prs.want(force)
		case m.gitSub() == "graph" && v.bref != "":
			v.blog.want(force)
		default:
			v.log.want(force)
		}
		if force {
			v.details = map[string]detailRes{}
			if v.diff {
				v.detailDue = v.diffHash
			}
		}
	case "stats":
		for _, k := range m.statsKeys() {
			m.statsRes(k).want(force)
		}
		if m.views.StatsAgents || m.sideShown() {
			m.wantAgents(force)
		}
	case "apps":
		for _, b := range m.machines {
			r := m.appsRes(label(b))
			r.want(false) // r runs only the deep check (4.5)
			if force && !r.deep.busy {
				r.deep.due, r.deep.err = true, ""
			}
		}
	}
}

// wantAgents asks for the project's sub-agent stats.
func (m *Model) wantAgents(force bool) {
	if k := m.projectKey(); k != "" {
		if m.vw.agKey != k {
			m.vw.ag, m.vw.agRows, m.vw.agKey = load{}, nil, k
		}
		m.vw.ag.want(force)
	}
}

// viewLoading: a view on screen waits on a read, so the spinner runs.
func (m Model) viewLoading() bool {
	v := m.vw
	switch m.tab() {
	case "git":
		return v.log.loading() || v.blog.loading() || v.prs.loading() || v.diff && v.detailBusy[v.diffHash] || m.sideShown() && len(v.detailBusy) > 0
	case "stats":
		for _, k := range m.statsKeys() {
			if r := v.stats[k]; r != nil && r.loading() {
				return true
			}
		}
		return v.ag.loading()
	case "apps":
		for _, r := range v.apps {
			if r.loading() || r.deep.busy || r.deep.due {
				return true
			}
		}
	}
	return false
}

// startViews starts the views' due reads through pump's one-call-per-machine start. The MCP check is returned
// apart: it takes ~10 s and must not hold the machine's other calls (the open chat's poll) back.
func (m *Model) startViews(start func(data.Backend, *bool, func(context.Context) tea.Msg)) (deep []tea.Cmd) {
	v := m.vw
	if m.tab() != "chats" || m.views.StatsRows {
		m.markViewDue() // a project switch drops the last project's data and asks for this one's
	}
	run := func(be data.Backend, l *load, mk func(context.Context) tea.Msg) {
		if l.due {
			start(be, &l.due, mk)
			if !l.due {
				l.busy = true
			}
		}
	}
	if be, p := m.loadedBE, m.loadedProj; be != nil && p != nil && v.key == m.projectKey() {
		path, lb := p.Path, label(be)
		if gr, ok := be.(data.GitReader); ok {
			run(be, &v.log, func(ctx context.Context) tea.Msg {
				lg, err := gr.GitLog(ctx, path, "")
				return gitMsg{lb, path, "", lg, err}
			})
			ref := v.bref
			run(be, &v.blog, func(ctx context.Context) tea.Msg {
				lg, err := gr.GitLog(ctx, path, ref)
				return gitMsg{lb, path, ref, lg, err}
			})
			run(be, &v.prs, func(ctx context.Context) tea.Msg {
				pl, err := gr.PRs(ctx, path)
				return prsMsg{lb, path, pl, err}
			})
			if h := v.detailDue; h != "" {
				due := true
				start(be, &due, func(ctx context.Context) tea.Msg {
					d, err := gr.CommitDetail(ctx, path, h)
					return detailMsg{lb, path, h, d, err}
				})
				if !due {
					v.detailDue, v.detailBusy[h] = "", true
				}
			}
		} else {
			for _, l := range []*load{&v.log, &v.blog, &v.prs} {
				if l.due {
					l.due, l.err = false, "this machine cannot read git"
				}
			}
		}
		if sr, ok := be.(data.StatsReader); ok && v.agKey == m.projectKey() {
			run(be, &v.ag, func(ctx context.Context) tea.Msg {
				rows, err := sr.AgentStats(ctx, path)
				return agStatsMsg{lb, path, rows, err}
			})
		}
	}
	for k, r := range v.stats {
		lb, proj, _ := strings.Cut(k, "|")
		be := m.backendByLabel(lb)
		if sr, ok := be.(data.StatsReader); ok {
			key := k
			run(be, &r.load, func(ctx context.Context) tea.Msg {
				rows, err := sr.ChatStats(ctx, proj)
				return statsMsg{key, lb, rows, err}
			})
		} else if r.due {
			r.due, r.err = false, "this machine cannot read stats"
		}
	}
	for lb, r := range v.apps {
		be := m.backendByLabel(lb)
		ar, ok := be.(data.AppsReader)
		if !ok {
			continue
		}
		run(be, &r.load, func(ctx context.Context) tea.Msg {
			as, err := ar.Apps(ctx, false)
			return appsMsg{lb, false, as, err}
		})
		if r.deep.due {
			r.deep.due, r.deep.busy, r.deepStart = false, true, m.o.Now()
			deep = append(deep, func() tea.Msg {
				// claude mcp list starts every server once: the data layer's own 35 s limit, not the 15 s call limit
				ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
				defer cancel()
				as, err := ar.Apps(ctx, true)
				return appsMsg{lb, true, as, err}
			})
		}
	}
	return deep
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return oneLine(err.Error())
}

func (m *Model) onGit(r gitMsg) tea.Cmd {
	m.busy[r.label] = false
	v := m.vw
	if r.label+"|"+r.project != v.key {
		return m.pump()
	}
	l, lg := &v.log, &v.lg
	if r.ref != "" {
		if r.ref != v.bref {
			return m.pump()
		}
		l, lg = &v.blog, &v.blg
	}
	l.busy, l.at = false, m.o.Now()
	if r.err != nil {
		l.err = errText(r.err)
		return m.pump()
	}
	l.have, l.err = true, ""
	cleanLog(&r.lg)
	*lg = r.lg
	if r.ref == "" {
		m.fillBranches()
	}
	return tea.Batch(m.fillGraph(), m.pump())
}

func (m *Model) onPRs(r prsMsg) tea.Cmd {
	m.busy[r.label] = false
	v := m.vw
	if r.label+"|"+r.project != v.key {
		return m.pump()
	}
	v.prs.busy, v.prs.at = false, m.o.Now()
	if r.err != nil {
		v.prs.err = errText(r.err)
		return m.pump()
	}
	v.prs.have, v.prs.err = true, ""
	cleanPRs(&r.pl)
	v.pl = r.pl
	m.fillPRs()
	return m.pump()
}

func (m *Model) onDetail(r detailMsg) tea.Cmd {
	m.busy[r.label] = false
	v := m.vw
	delete(v.detailBusy, r.hash)
	if r.label+"|"+r.project == v.key {
		cleanDetail(&r.d)
		v.details[r.hash] = detailRes{r.d, errText(r.err)}
		if v.diff && v.diffHash == r.hash {
			m.fillDiff()
		}
	}
	return m.pump()
}

func (m *Model) onStats(r statsMsg) tea.Cmd {
	m.busy[r.label] = false
	res := m.vw.stats[r.key]
	if res == nil {
		return m.pump()
	}
	res.busy, res.at = false, m.o.Now()
	if r.err != nil {
		res.err = errText(r.err)
	} else {
		for i := range r.rows {
			cleanStats(&r.rows[i])
		}
		res.have, res.err, res.rows = true, "", r.rows
	}
	return tea.Batch(m.fillStats(), m.rebuildChats(), m.pump())
}

func (m *Model) onAgStats(r agStatsMsg) tea.Cmd {
	m.busy[r.label] = false
	v := m.vw
	if r.label+"|"+r.project != v.agKey {
		return m.pump()
	}
	v.ag.busy, v.ag.at = false, m.o.Now()
	if r.err != nil {
		v.ag.err = errText(r.err)
		return m.pump()
	}
	for i := range r.rows {
		cleanAgentStats(&r.rows[i])
	}
	v.ag.have, v.ag.err, v.agRows = true, "", r.rows
	return tea.Batch(m.fillAgStats(), m.syncAgents(), m.pump())
}

func (m *Model) onApps(r appsMsg) tea.Cmd {
	if !r.deep {
		m.busy[r.label] = false
	}
	res := m.appsRes(r.label)
	l := &res.load
	if r.deep {
		l = &res.deep
	}
	l.busy, l.at = false, m.o.Now()
	for i := range r.apps {
		a := &r.apps[i]
		a.Group, a.Name, a.State, a.Detail = oneLine(a.Group), oneLine(a.Name), oneLine(a.State), oneLine(a.Detail)
	}
	switch {
	case r.err != nil:
		l.err = errText(r.err)
	case r.deep:
		l.have, l.err = true, ""
		res.deepApps = nil
		for _, a := range r.apps {
			if a.Group == "mcp" {
				res.deepApps = append(res.deepApps, a)
			}
		}
	default:
		l.have, l.err, res.apps = true, "", r.apps
	}
	return tea.Batch(m.fillApps(), m.pump())
}

// cleanLog makes every text of a git log safe to draw: it comes from another machine's repository.
func cleanLog(lg *data.GitLog) {
	for i := range lg.Commits {
		c := &lg.Commits[i]
		c.Hash, c.Author, c.Subject = oneLine(c.Hash), oneLine(c.Author), oneLine(c.Subject)
		for j := range c.Refs {
			c.Refs[j] = oneLine(c.Refs[j])
		}
		c.Links = append([]data.ChatLink(nil), c.Links...)
		for j := range c.Links {
			cleanLink(&c.Links[j])
		}
		c.ThreadTitle = oneLine(c.ThreadTitle)
	}
	for i := range lg.Branches {
		b := &lg.Branches[i]
		b.Name, b.Upstream, b.Subject, b.Worktree, b.ThreadTitle = oneLine(b.Name), oneLine(b.Upstream), oneLine(b.Subject), oneLine(b.Worktree), oneLine(b.ThreadTitle)
	}
	lg.WebBase = oneLine(lg.WebBase)
}

func cleanLink(l *data.ChatLink) {
	l.ThreadTitle, l.Action, l.Checkout, l.Agent = oneLine(l.ThreadTitle), oneLine(l.Action), oneLine(l.Checkout), oneLine(l.Agent)
}

func cleanPRs(pl *data.PRList) {
	pl.Note = oneLine(pl.Note)
	for i := range pl.PRs {
		p := &pl.PRs[i]
		p.Title, p.State, p.Author, p.Head, p.Base, p.URL, p.Review, p.Checks, p.ThreadTitle = oneLine(p.Title), oneLine(p.State), oneLine(p.Author), oneLine(p.Head),
			oneLine(p.Base), oneLine(p.URL), oneLine(p.Review), oneLine(p.Checks), oneLine(p.ThreadTitle)
		p.Chats = append([]data.ChatLink(nil), p.Chats...)
		for j := range p.Chats {
			cleanLink(&p.Chats[j])
		}
	}
}

func cleanDetail(d *data.CommitDetail) {
	d.Author, d.Message = oneLine(d.Author), cleanMsg(d.Message)
	for i := range d.Files {
		f := &d.Files[i]
		f.Path, f.Patch = oneLine(f.Path), cleanMsg(f.Patch)
	}
}

// cleanMsg replaces control characters in a commit message or patch (tabs as one space) so no byte can move the layout.
// It was view.go's chat-text cleaner; master's S2 dropped it there for caret text, and the Diff still needs it.
func cleanMsg(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case unicode.IsControl(r):
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, " "))
}

func cleanStats(c *data.ChatStats) {
	c.Title, c.Status, c.Provider, c.Model, c.Project = oneLine(c.Title), oneLine(c.Status), oneLine(c.Provider), oneLine(c.Model), oneLine(c.Project)
}

func cleanAgentStats(a *data.AgentStats) {
	a.Title, a.Goal, a.Role, a.BoardID, a.Status, a.Provider, a.Model = oneLine(a.Title), oneLine(a.Goal), oneLine(a.Role), oneLine(a.BoardID), oneLine(a.Status), oneLine(a.Provider), oneLine(a.Model)
	a.ChatTitle, a.Source = oneLine(a.ChatTitle), oneLine(a.Source)
}
