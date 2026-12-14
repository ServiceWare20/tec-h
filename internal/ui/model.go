// Package ui is the full-screen terminal client: panels, the action registry, help, palette and the agent pane.
package ui

import (
	"context"
	"io"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
	"github.com/ServiceWare20/tec-h/internal/keys"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Opener drives opening a chat in another terminal pane, tab or window, or restarting tec-h inside tmux.
type Opener struct {
	Name       string            // shown in the picker title ("Ghostty", "tmux", "Terminal"); "" when nothing can open
	Cannot     map[string]string // where word -> greyed reason (D6, D7)
	WindowOnly bool              // every place opens a new window (W1); lastPane is never used or set
	Why        string            // W3/W4 message; non-empty means nothing can open
	Open       func(threadID, machine, project, where, afterPane string, readOnly bool) (paneID string, fellBack bool, err error)
	// Set only with Why. Restart non-nil: the prompt offers it (threadID "" = no chat open).
	// Install non-empty: tmux is missing or TERM refused, show with no rows. Both empty: TMUX set, hint only.
	Restart func(threadID, machine, project string, readOnly bool) (execArgv []string, err error)
	Install string
}

// Options is everything the program hands to the UI. Every field but Machines has a working zero value.
type Options struct {
	Machines     []data.Backend // this Mac first
	OpenID       string         // tec-h <threadId>: open straight into this chat, sidebar hidden
	OpenMachine  string         // label of the chat's machine ("" = local)
	OpenProject  string         // project path for the status bar ("" = none known)
	OpenReadOnly bool           // --read-only: the chat opens read-only, transcript focused (an agent thread in its own pane)
	Bindings     keys.Bindings  // keys in effect (keys.Load); nil = defaults
	Problems     []keys.Problem
	KeysPath     string // the keys file that was read (keys.Path), named in help
	StatePath    string // state.json; "" = statePath()
	Home         string
	Now          func() time.Time
	// Tick schedules a message after d. Tests replace it to see the intervals.
	Tick func(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd
	// Opener opens a chat in another pane, tab or window, or offers to restart tec-h inside tmux.
	Opener      Opener
	OpenURL     func(url string) error
	Clip        io.Writer     // where y writes its OSC 52 copy; nil = stderr, the terminal tec-h draws in
	CallTimeout time.Duration // limit for each background call; 0 = 15 s
	// Ghostty reads which keys Ghostty takes before tec-h (keys.LoadGhostty); nil = no Ghostty facts.
	Ghostty        func(ctx context.Context) keys.GhosttyKeys
	GhosttyTimeout time.Duration // limit for Ghostty; 0 = 2 s
	GuardOff       bool          // disables Guard polling (G6 baseline measurement)
	// ControlHealth reads serve's health.extras for the R2 lines; nil = this machine's serve (tests replace it).
	ControlHealth func(ctx context.Context) (map[string]any, error)
}

type panel int

const (
	pMachine panel = iota
	pProjects
	pChats
	pTranscript
	pAgents
	pBox
	pView // the Git, Stats or Apps view in the chat pane's place (git-stats 4.1)
)

type overlayKind int

const (
	ovNone overlayKind = iota
	ovPicker
	ovHelp
	ovPalette
	ovAnswer   // the answer panel; keys scope overlay/picker like the picker
	ovUsage    // the usage screen, overlay/picker
	ovPlace    // the Ghostty placement picker, overlay/picker
	ovGuard    // the Guard stop confirm box, overlay/picker
	ovSpinner  // the loading-animation set picker, overlay/picker
	ovCtl      // an R2 box: Fallback settings, consent, rules confirm, mode picker; overlay/picker
	ovWorktree // the remove-worktree box on Git › Branches, overlay/picker
)

// chat is the open chat, or an agent thread read-only, or the new-chat form.
type chat struct {
	be       data.Backend
	id       string
	project  string // project path ("" = none known)
	title    string
	state    data.ThreadState
	have     bool
	lastGood time.Time
	failed   bool
	failErr  string
	draft    string // text of a failed send, restored when the chat is open again
	sendErr  string
	rev      int // bumped whenever the messages or the pending entries change
	pending  []*pend
	readOnly bool
	newChat  bool
	live     data.Live // the live fields as last read (view.live)
	haveLive bool
	older    []data.Message // pages loaded before the shown window, oldest first (§7.24)
	olderMk  []data.Marker  // markers of those pages and of messages that left the window
	olderSt  int
	olderErr string
	yoff     int    // the transcript line at the top when an agent thread was opened over this chat
	ykey     string // the message or marker kept in place on the way back (qa-S3-r2 #1), "" when none
	yrow     int    // its row in the view then
	restoreY bool   // back from that thread: the next build puts ykey back on yrow, else scrolls to yoff
	wt       *wtNew // the branch line of a new chat in a worktree; nil for any other chat
	wtSeen   string // the worktree folder last checked by wtFill
	wtGone   bool   // that folder is missing on this machine
}

// olderSt: what the top of the transcript says about earlier messages.
const (
	olderIdle = iota
	olderLoading
	olderStart // nothing left to load
	olderFailed
	olderOld // the machine runs an older tec-h
)

// level is a view under an open agent thread, as it was left.
type level struct {
	c        *chat
	agentThd bool
}

// pend is a message sent from the box that the transcript does not show yet (plan 3.4).
type pend struct {
	text     string
	sending  bool
	runID    string
	delivery string
	retSeq   int // request counter when Send returned
}

type Model struct {
	o    Options
	w, h int
	acts map[string]key.Binding
	km   ComponentKeyMaps

	machines   []data.Backend
	mcur       int // Machine panel cursor row (machineRows: row 0 is All machines with 2+ machines)
	sm         int // selected Machine panel row: whose projects are listed
	connecting map[string]bool
	busy       map[string]bool

	proj, chats list.Model
	projs       map[string][]data.Project // each machine's last project list, by label
	projErrs    map[string]string         // each machine's last Projects error
	noT3Data    bool                      // stat once at a failed Projects load: Home is there, ~/.t3/userdata is not
	projLoad    map[string]bool           // a machine whose Projects answer is still awaited
	projDue     map[string]bool
	loadedProj  *data.Project
	loadedBE    data.Backend
	threads     []data.Thread
	threadsErr  string
	showSettled bool
	selectID    string // a chat just started: select its row once the list has it

	focus        panel
	userCollapse bool
	swapped      bool
	full         bool // view.full: the focused panel shows its selected item's full text (7.22); never saved

	chat       *chat
	parent     *chat   // the chat the open agent threads belong to (the base of under)
	under      []level // the views below the open agent thread, base first; esc pops one (TB.S3)
	agentThd   bool    // narrow layout: the open agent thread covers the tree
	vp         viewport.Model
	vpKey      vpKey
	vpBuilds   int
	marks      []mkPos        // the transcript's markers as last built
	starts     map[string]int // the line each message starts on, as last built
	mkSel      string         // the selected marker's key, "" when none
	anchor     string         // a message that keeps its row when an older page arrives
	olderDue   bool
	sentNoted  map[string]string // the sent-list note last flashed, by machine
	box        textarea.Model
	reqSeq     int
	sendBusy   bool
	showDue    bool
	threadsDue bool
	agentsDue  bool
	spinning   bool
	treeStamp  time.Time
	helpText   []string

	paneOpen   bool
	pct        int
	ordChats   listOrd    // Chats order, Show and kept text (OF.2)
	ordAgents  listOrd    // agent pane order, Show and kept text
	menu       *orderMenu // the order and filter menu while it is open in the picker overlay
	spinCur    int        // the set picker's cursor (view.spinner)
	pk         pickState  // the model picker while it is open
	starReq    *starReq   // a favorite change waiting for its machine
	stateBad   bool       // state.json could not be read: the start notice
	views      views      // live info, waiting details, animation (owner UI rule: off until turned on)
	agents     list.Model
	tree       data.AgentTree
	agentsErr  string
	agentsLoad bool
	hasTree    bool
	closed     map[string]bool
	agentSel   string

	overlay   overlayKind
	prevScope keys.Scope
	picker    list.Model
	models    map[string]machModels // by machine label
	modelsAsk map[string]bool       // a Models call was started for that machine
	palette   list.Model
	help      viewport.Model
	spin      spinner.Model
	lastPane  string                    // the last Ghostty pane tec-h opened in this run (afterPane, plan 3.8)
	reqs      map[string][]data.Request // each chat's waiting requests as last read, by thread id
	reqDue    map[string]data.Backend   // chats whose requests are to be read
	ans       *answer                   // the answer panel while it is open
	ansKept   *answer                   // the panel esc closed: its picks come back on R while the request is the same
	ansFor    *answer                   // R asked for this chat's panel; it opens when the requests arrive
	liveDue   bool                      // the open chat's live fields are to be read
	use       *usageView                // the usage screen while it is open
	usageDue  map[string]bool           // machines whose usage is to be read, by label
	place     *placing                  // the placement picker or tmux offer while it is open
	execArgv  []string                  // non-nil when the user chose Yes to restart inside tmux
	ticks     int                       // spinner ticks so far: the row animation's clock (3.9)
	statusMsg string
	statusErr bool
	statusGen int
	chatGen   int                    // the live chat-poll timer; re-arming bumps it so the old timer's tick is ignored
	chatArmed time.Duration          // that timer's interval (0 until the first chat tick)
	drawn     *[lPalette + 1]int     // each list's height as last drawn; View sizes copies, so page keys need it to page by the shown rows
	top       *[lPalette + 1]listTop // each list's window; kept between frames so the window scrolls

	statusShort string // the give-way form of statusMsg, "" for none

	ke keyEdit // the help editor, with the Ghostty facts cached for the process

	guardMemGB int
	guard      map[string]guardMach // per-machine latest Guard sample, by label
	guardBusy  map[string]bool      // per-machine in-flight Guard poll
	guardGen   int
	guardTicks int           // Guard ticks so far; remote machines are polled on even ones
	gk         *guardConfirm // stop confirm / stopping / refused / agent-itself box

	st  viewOrd     // Git sub-view and Stats order, kept in state.json
	vw  *viewState  // the views' data, lists and transient state, behind a pointer: Model is copied on every call
	ctl *ctlState   // R2: Fallback, Guard rules, modes and Kit (control.go), behind a pointer like vw
	sl  *slashState // the / menu (slash.go), behind a pointer like vw
	wt  wtState     // the remove-worktree box and its result flash (worktree.go)
}

func New(o Options) Model {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Tick == nil {
		o.Tick = tea.Tick
	}
	if o.StatePath == "" {
		o.StatePath = statePath()
	}
	st, stOK := loadState(o.StatePath)
	m := Model{o: o, w: 80, h: 24, machines: o.Machines, km: componentKeyMaps(), pct: st.Pct, ordChats: st.Chats, ordAgents: st.Agents, views: st.Views, stateBad: !stOK,
		guardMemGB: st.guardLimitGB(), guard: map[string]guardMach{}, guardBusy: map[string]bool{},
		st: viewOrd{Git: st.Git, Stats: st.Stats}, vw: newViewState(), ctl: &ctlState{seen: map[string]bool{}}, sl: newSlashState(),
		connecting: map[string]bool{}, busy: map[string]bool{}, closed: map[string]bool{}, focus: pChats, drawn: new([lPalette + 1]int), top: new([lPalette + 1]listTop),
		projs: map[string][]data.Project{}, projErrs: map[string]string{}, projLoad: map[string]bool{}, projDue: map[string]bool{},
		models: map[string]machModels{}, modelsAsk: map[string]bool{}, reqs: map[string][]data.Request{}, reqDue: map[string]data.Backend{}, usageDue: map[string]bool{}}
	m.spinning = true
	for _, b := range m.machines {
		if mc := b.Machine(); mc.Remote && mc.Reachable {
			m.connecting[mc.Label] = true // no frame says "reachable" before a call has reached it
		}
	}
	if o.OpenID != "" {
		m.showDue = true
	}
	m.acts = map[string]key.Binding{}
	for _, a := range actions {
		ks := a.Default
		if b, ok := o.Bindings[a.ID]; ok {
			ks = b
		}
		m.acts[a.ID] = key.NewBinding(key.WithKeys(ks...))
	}
	m.proj = newList(m.km.List, true)
	m.chats = newList(m.km.List, true)
	m.agents = newList(m.km.Agents, true)
	m.chats.Filter, m.agents.Filter = substringInOrder, substringInOrder
	if t := m.ordChats.Text; t != "" {
		m.chats.SetFilterText(t)
	}
	if t := m.ordAgents.Text; t != "" {
		m.agents.SetFilterText(t)
	}
	v := m.vw
	for _, l := range []*list.Model{&v.gitL, &v.branchL, &v.prL, &v.statsL, &v.agStatsL, &v.appsL} {
		*l = newList(m.km.List, true)
		l.Filter = substringInOrder
	}
	v.dvp = viewport.New(10, 5)
	v.dvp.KeyMap = m.km.Viewport
	if m.tab() != "chats" {
		m.focus = pView
	}
	m.picker = newList(m.km.List, true)
	m.picker.Filter = substringInOrder // the model search keeps Favorites and provider order (7.12)
	m.palette = newList(m.km.Palette, true)
	m.palette.Filter = func(term string, targets []string) []list.Rank { // matches keep the help order, as the design frames show
		rs := list.DefaultFilter(term, targets)
		sort.SliceStable(rs, func(i, j int) bool { return rs[i].Index < rs[j].Index })
		return rs
	}
	m.spin = spinner.New(spinner.WithSpinner(setByName(st.Views.Spinner)), spinner.WithStyle(lipgloss.NewStyle())) // plain: every loading line styles itself muted, and cols drops escapes
	m.vp = viewport.New(10, 5)
	m.vp.KeyMap = m.km.Viewport
	m.help = viewport.New(10, 5)
	m.help.KeyMap = m.km.Viewport
	m.box = textarea.New()
	m.box.KeyMap = m.km.Textarea
	m.box.Prompt = "› "
	m.box.ShowLineNumbers = false
	m.box.Placeholder = "Type a message"
	m.box.Cursor.SetMode(cursor.CursorStatic)
	m.box.Cursor.Style = cursorStyle
	m.box.FocusedStyle.CursorLine = lipgloss.NewStyle()
	m.box.FocusedStyle.Prompt = sFg
	m.box.BlurredStyle.Prompt = sMuted
	m.box.FocusedStyle.Placeholder = sMuted
	m.box.BlurredStyle.Placeholder = sMuted
	m.box.FocusedStyle.Text = sFg
	m.box.BlurredStyle.Text = sFg
	m.box.Blur()
	if o.OpenID != "" {
		m.userCollapse = true
		m.views.Tab = "" // tec-h <threadId> opens on the chat
		m.focus = pBox
		if o.OpenReadOnly {
			m.focus = pTranscript
		}
		be := m.backendByLabel(o.OpenMachine)
		if be == nil && len(m.machines) > 0 {
			be = m.machines[0]
		}
		for i := range m.machineRows() {
			if b := m.rowBackend(i); b != nil && label(b) == label(be) {
				m.sm, m.mcur = i, i
			}
		}
		m.chat = &chat{be: be, id: o.OpenID, project: o.OpenProject, readOnly: o.OpenReadOnly}
		if m.focus == pBox {
			m.box.Focus()
		}
	}
	for _, b := range m.listed() {
		m.projDue[label(b)], m.projLoad[label(b)] = true, true
	}
	return m
}

func (m Model) backendByLabel(label string) data.Backend {
	if label == "" {
		label = data.LocalLabel
	}
	for _, b := range m.machines {
		if b.Machine().Label == label {
			return b
		}
	}
	return nil
}

func newList(km list.KeyMap, filtering bool) list.Model {
	l := list.New(nil, rowDelegate{}, 10, 5)
	l.SetShowTitle(false)
	l.SetShowFilter(false)
	l.SetShowStatusBar(false)
	l.SetShowPagination(false)
	l.SetShowHelp(false)
	l.SetFilteringEnabled(filtering)
	l.DisableQuitKeybindings()
	l.KeyMap = km
	l.FilterInput.Prompt = ""
	l.FilterInput.Cursor.SetMode(cursor.CursorStatic)
	l.FilterInput.Cursor.Style = cursorStyle
	l.FilterInput.TextStyle = sFg
	return l
}

var localGOOS = runtime.GOOS // tests set it

// machineName is "this Mac" on the Mac and the hostname on Linux (QA S2 r1 #3: guard.log names the real machine).
func machineName(b data.Backend) string {
	mc := b.Machine()
	if mc.Remote {
		return firstNonEmpty(mc.Host, mc.Label) // an own entry and its T3 twin share Host (HANDOFF R3.1.F.a2)
	}
	if localGOOS != "darwin" {
		if h, err := os.Hostname(); err == nil && h != "" {
			return h
		}
		return "this machine"
	}
	return "this Mac"
}

// entryName is machineName in the Machine list: a T3 entry gets " · T3" when tec-h's own entry for the same machine is listed too.
func (m Model) entryName(b data.Backend) string {
	n, mc := machineName(b), b.Machine()
	if data.IsOwn(b) {
		return n
	}
	for _, o := range m.machines {
		if oc := o.Machine(); data.IsOwn(o) && oc.Remote == mc.Remote && machineName(o) == n {
			return n + " · T3"
		}
	}
	return n
}

// machModels is one machine's catalog and the choice its new chats use (S2-MP 2.a).
type machModels struct {
	cat  data.Catalog
	have bool   // cat has arrived
	err  string // the last Catalog error while none has arrived
	pick launch
}

// machineRows is the number of Machine panel rows: with 2+ machines row 0 is All machines.
func (m Model) machineRows() int {
	if len(m.machines) > 1 {
		return len(m.machines) + 1
	}
	return len(m.machines)
}

// rowBackend is the machine of Machine panel row i; nil for All machines.
func (m Model) rowBackend(i int) data.Backend {
	if len(m.machines) > 1 {
		i--
	}
	if i < 0 || i >= len(m.machines) {
		return nil
	}
	return m.machines[i]
}

// listed are the machines whose projects the sidebar lists, in machine order.
func (m Model) listed() []data.Backend {
	if b := m.rowBackend(m.sm); b != nil {
		return []data.Backend{b}
	}
	return m.machines
}

// newBackend is the machine new chats and the model picker use: the new chat's, the loaded project's, the open chat's, else the selected one (D5).
func (m Model) newBackend() data.Backend {
	switch {
	case m.chat != nil && m.chat.newChat:
		return m.chat.be
	case m.loadedBE != nil:
		return m.loadedBE
	case m.chat != nil:
		return m.chat.be
	}
	return m.rowBackend(m.sm)
}

// sideBackend is the machine the chats list polls.
func (m Model) sideBackend() data.Backend {
	if m.loadedBE != nil {
		return m.loadedBE
	}
	return m.newBackend()
}

// scope is the (mode, panel) the next key lands in.
func (m Model) scope() keys.Scope {
	switch m.overlay {
	case ovAnswer:
		if m.ans.editing || m.ans.mode == siCode { // the Other and code inputs take every key, as the picker's filter does
			return keys.Scope{Mode: "typing", Panel: "filter"}
		}
		return keys.Scope{Mode: "overlay", Panel: "picker"}
	case ovUsage, ovPlace, ovGuard, ovSpinner, ovCtl, ovWorktree:
		return keys.Scope{Mode: "overlay", Panel: "picker"}
	case ovHelp:
		return keys.Scope{Mode: "overlay", Panel: "help"}
	case ovPalette:
		return keys.Scope{Mode: "typing", Panel: "palette"}
	case ovPicker:
		if m.menu == nil && m.picker.FilterState() == list.Filtering {
			return keys.Scope{Mode: "typing", Panel: "filter"}
		}
		return keys.Scope{Mode: "overlay", Panel: "picker"}
	}
	if m.focus == pTranscript && m.chat != nil && m.chat.wt != nil && m.chat.wt.focus {
		return keys.Scope{Mode: "typing", Panel: "branch"}
	}
	switch m.focus {
	case pBox:
		return keys.Scope{Mode: "typing", Panel: "box"}
	case pProjects, pChats, pAgents:
		if l := m.focusList(); l.FilterState() == list.Filtering {
			return keys.Scope{Mode: "typing", Panel: "filter"}
		}
	case pView:
		if l := m.viewListRO(); l != nil && l.FilterState() == list.Filtering || m.tab() == "kit" && m.ctl.kit.filtering {
			return keys.Scope{Mode: "typing", Panel: "filter"}
		}
		return keys.Scope{Mode: "browse", Panel: keys.Panel(m.tab())}
	}
	names := map[panel]keys.Panel{pMachine: "machine", pProjects: "projects", pChats: "chats", pTranscript: "transcript", pAgents: "agents"}
	return keys.Scope{Mode: "browse", Panel: names[m.focus]}
}

// focusList is the list of the focused Projects, Chats or agent panel.
func (m Model) focusList() list.Model {
	switch m.focus {
	case pProjects:
		return m.proj
	case pAgents:
		return m.agents
	}
	return m.chats
}

// substringInOrder is the Chats and agent pane text filter: case-insensitive substring, in the list's own order (OF.3).
func substringInOrder(term string, targets []string) []list.Rank {
	q := strings.ToLower(term)
	var out []list.Rank
	for i, t := range targets {
		if strings.Contains(strings.ToLower(t), q) {
			out = append(out, list.Rank{Index: i})
		}
	}
	return out
}

// vpKey says what the transcript was last built from.
type vpKey struct {
	c     *chat
	rev   int
	width int
	pin   bool   // the pinned request replaces the run notice
	mk    string // the marker painted selected
	spin  string // the loading line's spinner frame
	quiet int    // the quiet run's minute: the notice counts with the run field (R3.U)
}

// Run starts the full-screen program and returns the tmux argv to exec if the user accepted the restart offer.
func Run(o Options) ([]string, error) {
	final, err := tea.NewProgram(New(o), tea.WithAltScreen()).Run()
	if err != nil {
		return nil, err
	}
	if m, ok := final.(Model); ok {
		return m.execArgv, nil
	}
	return nil, nil
}

// cursorStyle is reversed by the cursor, so the character under it shows on-primary over primary.
var cursorStyle = lipgloss.NewStyle().Foreground(cPrimary).Background(cOnPrim)
