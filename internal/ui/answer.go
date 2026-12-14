package ui

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// answer is the answer panel (plan 0.2.b, DESIGN 7.13): one waiting request of one chat, one question at a time.
type answer struct {
	th      data.Thread // the chat it was opened for; w opens its link
	be      data.Backend
	path    string // the chat's project path, "" when unknown (an own approval says where it runs)
	req     data.Request
	q, cur  int                    // question shown; cursor: option i, Other = len(options), Send = len(options)+1
	picks   map[string]data.Answer // by question id
	other   textinput.Model
	editing bool   // the Other input has the keys
	err     string // the last send error
	sending bool
	noSend  bool // Answer said ErrNoAnswer: this machine cannot answer, the Send row points to T3
	mode    siMode
	code    textinput.Model    // the hidden code input (siCode)
	siErr   string             // the last sign-in error, shown under the sign-in rows
	siFoot  string             // what the footer under siErr adds to "Your picks are kept.": the key that follows, or nothing
	siOld   bool               // siErr is the older-tec-h line, drawn like 7.7's text, not as an error
	siNote  string             // shown under the rows after esc stopped a remote sign-in
	old     string             // the remote runs an older tec-h: its 7.7 text, in place of the sign-in rows
	stop    context.CancelFunc // ends the running SignIn or SignInBrowser
	top     int                // first body row shown (7.22)
	free    bool               // k on the first option scrolled up: the offset no longer follows the cursor
}

// siMode is the sign-in state of the panel (plan 0.A.U, DESIGN 7.13a).
type siMode string

const (
	siNone    siMode = ""
	siRows    siMode = "rows"    // Answer said ErrSignIn: the sign-in rows replace Send answers
	siCode    siMode = "code"    // the hidden code input has the keys
	siSigning siMode = "signing" // SignIn runs
	siWait    siMode = "wait"    // SignInBrowser waits for the browser
)

// reqsMsg is one machine's answer for the chats it was asked about: every id has an entry when err is nil.
type reqsMsg struct {
	label string
	ids   []string
	rm    map[string][]data.Request
	err   error
}

// maxReqIDs keeps a batch under the data layer's limit (data.maxRequestThreads); the rest wait for the next call.
const maxReqIDs = 200

// startReqs reads the due chats' requests, one RequestsMany call per machine.
func (m *Model) startReqs(start func(data.Backend, *bool, func(context.Context) tea.Msg)) {
	byMachine := map[string][]string{}
	bes := map[string]data.Backend{}
	for id, be := range m.reqDue {
		if _, ok := be.(data.RequestBatchReader); !ok {
			delete(m.reqDue, id)
			continue
		}
		l := label(be)
		if len(byMachine[l]) < maxReqIDs {
			byMachine[l] = append(byMachine[l], id)
		}
		bes[l] = be
	}
	for l, ids := range byMachine {
		be := bes[l]
		due := true
		start(be, &due, func(ctx context.Context) tea.Msg {
			rm, err := be.(data.RequestBatchReader).RequestsMany(ctx, ids)
			return reqsMsg{label: l, ids: ids, rm: rm, err: err}
		})
		if due {
			continue
		}
		for _, id := range ids {
			delete(m.reqDue, id)
		}
	}
}

type answerMsg struct {
	a   *answer
	err error
}

type signInMsg struct {
	a   *answer
	res data.SignInResult
	err error
}

// answerTarget is what R answers: the highlighted chat in Chats, else the open chat (the parent while an agent thread is open).
func (m Model) answerTarget() (data.Thread, data.Backend, bool) {
	if it, ok := m.chats.SelectedItem().(chatItem); ok && m.focus == pChats && m.loadedBE != nil {
		return it.t, m.loadedBE, true
	}
	if c := m.rootChat(); c != nil && !c.newChat && c.have {
		return c.state.Thread, c.be, true
	}
	return data.Thread{}, nil, false
}

// stopTarget is the run x stops: the highlighted or open chat, running or waiting for an answer, on a data.RunStopper (the local own entry only).
func (m Model) stopTarget() (string, data.RunStopper, bool) {
	th, be, ok := m.answerTarget()
	rs, can := be.(data.RunStopper)
	return th.ID, rs, ok && can && (th.Status == "running" || th.Status == "waiting")
}

// stopRun is x (`run.stop`): it asks the runner to interrupt the run; the chat poll shows the interrupted line.
func (m *Model) stopRun() (tea.Cmd, bool) {
	id, rs, ok := m.stopTarget()
	if !ok {
		return nil, false
	}
	timeout := m.callTimeout()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := rs.StopRun(ctx, id); err != nil {
			return noteMsg{"Couldn't stop the run: " + oneLine(err.Error()), true}
		}
		return nil
	}, true
}

// answerOpen reads the target chat's waiting requests; the panel opens when they arrive (onReqs).
func (m *Model) answerOpen() (tea.Cmd, bool) {
	th, be, ok := m.answerTarget()
	if !ok {
		return m.flash("No chat open.", false), false
	}
	if _, can := be.(data.RequestReader); !can || !data.IsWaiting(th) {
		return m.flash("No question waiting in this chat.", false), true
	}
	m.ansFor = &answer{th: th, be: be, path: m.chatPath(th.ID)}
	m.reqDue[th.ID] = be
	return m.pump(), true
}

func (m *Model) onReqs(r reqsMsg) tea.Cmd {
	m.busy[r.label] = false
	var cmd tea.Cmd
	for _, id := range r.ids {
		rs := r.rm[id]
		if r.err == nil {
			m.reqs[id] = rs
		}
		switch want := m.ansFor; {
		case want != nil && want.th.ID == id:
			m.ansFor = nil
			switch {
			case r.err != nil:
				cmd = m.flash("Couldn't read the question: "+oneLine(r.err.Error()), true)
			case len(rs) == 0:
				cmd = m.flash("No question waiting in this chat.", false)
			default:
				m.showAnswer(want, rs[0])
			}
		case m.ans != nil && m.ans.th.ID == id && r.err == nil && m.ans.err == "" && !m.ans.sending && !hasReq(rs, m.ans.req.ID):
			own := m.ans.be != nil && data.IsOwn(m.ans.be)
			m.ans, m.ansKept, m.overlay = nil, nil, ovNone
			// own: the run ended or another tec-h answered; only a send of ours says "Answered." (design check R3U r2 #2)
			cmd = m.flash(map[bool]string{true: "The request was closed; nothing was sent.", false: "Answered in T3."}[own], false)
		}
	}
	return tea.Batch(cmd, m.pump())
}

func hasReq(rs []data.Request, id string) bool {
	for _, r := range rs {
		if r.ID == id {
			return true
		}
	}
	return false
}

// showAnswer opens the panel on req; the picks kept by esc come back while the request is the same.
func (m *Model) showAnswer(a *answer, req data.Request) {
	if k := m.ansKept; k != nil && k.th.ID == a.th.ID && k.req.ID == req.ID {
		a = k
	} else {
		a.picks = map[string]data.Answer{}
		a.other = textinput.New()
		a.other.KeyMap = m.km.Input
		a.other.Prompt = ""
		a.other.Cursor.SetMode(cursor.CursorStatic)
		a.other.Cursor.Style = cursorStyle
		a.other.TextStyle = sFg
	}
	a.req = req
	a.other.Width = max(1, min(m.w-4, 88)-13)
	m.ans, m.ansKept = a, nil
	m.overlay, m.menu = ovAnswer, nil
}

// keepAnswer closes the panel and keeps its picks for the next R on the same request.
func (m *Model) keepAnswer() {
	if m.ans != nil {
		m.ans.editing = false
		m.ans.other.Blur()
		m.ansKept, m.ans = m.ans, nil
	}
	if m.overlay == ovAnswer {
		m.overlay = ovNone
	}
}

func (a *answer) question() (data.Question, bool) {
	if a.req.Kind != "question" && !approvalQs(a.be, a.req) || a.q >= len(a.req.Questions) {
		return data.Question{}, false
	}
	return a.req.Questions[a.q], true
}

func (a *answer) last() bool { return a.q == len(a.req.Questions)-1 }

// sendRow is the cursor value of the Send row; -1 when the question shown has none.
func (a *answer) sendRow() int {
	q, ok := a.question()
	if !ok || !a.last() || a.noSend || approvalQs(a.be, a.req) {
		return -1
	}
	return len(q.Options) + 1
}

func (a *answer) answered(i int) bool {
	x := a.picks[a.req.Questions[i].ID]
	return len(x.Picks) > 0 || x.Other != ""
}

func (a *answer) left() int {
	n := 0
	for i := range a.req.Questions {
		if !a.answered(i) {
			n++
		}
	}
	return n
}

// browser: this chat's machine signs in through its browser (this Mac only).
func (a *answer) browser() bool {
	_, ok := a.be.(data.BrowserSignInner)
	return ok
}

func signs(be data.Backend) bool {
	_, ok := be.(data.SignInner)
	return ok
}

// busy: a sign-in runs; only esc, w and ? act.
func (a *answer) busy() bool { return a.mode == siSigning || a.mode == siWait }

func (m *Model) ansMove(d int) {
	a := m.ans
	q, ok := a.question()
	if !ok || a.busy() {
		return
	}
	if d < 0 && a.cur == 0 { // k on the first option scrolls up toward the question's first line, keeping the cursor
		a.top, a.free = max(0, a.top-1), true
		return
	}
	a.free = false
	top := len(q.Options)
	if approvalQs(a.be, a.req) { // no Other row (r7 #5)
		top--
	}
	if s := a.sendRow(); s > 0 {
		top = s
		if a.mode == siRows {
			top = s + 1 // the new row, then "with a code"
			if a.browser() {
				top = s + 2
			}
		}
	}
	a.cur = max(0, min(top, a.cur+d))
}

func (m *Model) ansStep(d int) {
	a := m.ans
	if _, ok := a.question(); !ok || a.busy() {
		return
	}
	a.q, a.cur, a.top, a.free = max(0, min(len(a.req.Questions)-1, a.q+d)), 0, 0, false
}

// ansToggle picks or unpicks the option under the cursor of a multi-select question, keeping option order.
func (m *Model) ansToggle() {
	a := m.ans
	q, ok := a.question()
	if !ok || !q.Multi || a.cur >= len(q.Options) || a.busy() {
		return
	}
	x := a.picks[q.ID]
	on := map[string]bool{}
	for _, p := range x.Picks {
		on[p] = true
	}
	on[q.Options[a.cur].Label] = !on[q.Options[a.cur].Label]
	x.Picks = nil
	for _, o := range q.Options {
		if on[o.Label] {
			x.Picks = append(x.Picks, o.Label)
		}
	}
	a.picks[q.ID] = x
}

// ansEnter picks an option (single: and moves on), focuses Other, or sends.
func (m *Model) ansEnter() tea.Cmd {
	a := m.ans
	q, ok := a.question()
	switch {
	case !ok, a.busy():
	case a.cur < len(q.Options) && approvalQs(a.be, a.req): // one pick, sent at once
		a.picks[q.ID] = data.Answer{Picks: []string{q.Options[a.cur].Label}}
		return m.ansSend(a)
	case approvalQs(a.be, a.req):
	case a.cur < len(q.Options) && q.Multi:
		m.ansToggle()
	case a.cur < len(q.Options):
		x := a.picks[q.ID]
		x.Picks = []string{q.Options[a.cur].Label}
		a.picks[q.ID] = x
		if a.last() {
			a.cur = max(a.cur, a.sendRow())
		} else {
			a.q, a.cur, a.top = a.q+1, 0, 0
		}
	case a.cur == len(q.Options):
		a.editing = true
		a.other.SetValue(a.picks[q.ID].Other)
		a.other.CursorEnd()
		return a.other.Focus()
	case a.mode == siRows && a.cur == a.sendRow():
		return m.signIn(a, "", false)
	case a.mode == siRows && a.cur == a.sendRow()+1:
		return m.codeOpen()
	case a.mode == siRows && a.cur == a.sendRow()+2:
		return m.signIn(a, "", true)
	case a.cur == a.sendRow():
		return m.ansSend(a)
	}
	return nil
}

// codeOpen shows the hidden code input in place of the sign-in rows.
func (m *Model) codeOpen() tea.Cmd {
	a := m.ans
	a.mode, a.siErr, a.siNote = siCode, "", ""
	a.code = textinput.New()
	a.code.KeyMap = m.km.Input
	a.code.Prompt = ""
	a.code.EchoMode = textinput.EchoPassword
	a.code.EchoCharacter = '∙'
	a.code.Cursor.SetMode(cursor.CursorStatic)
	a.code.Cursor.Style = cursorStyle
	a.code.TextStyle = sFgB
	a.code.Width = a.other.Width
	return a.code.Focus()
}

// signIn runs SignIn with code, SignInBrowser when browser is set, or SignInAuto from the sign-in rows (a typed code
// comes from siCode), with a context esc cancels.
func (m *Model) signIn(a *answer, code string, browser bool) tea.Cmd {
	si, ok := a.be.(data.SignInner)
	bs, web := a.be.(data.BrowserSignInner)
	if !ok || browser && !web {
		return nil
	}
	auto := !browser && a.mode == siRows
	ctx, cancel := context.WithCancel(context.Background())
	a.stop, a.siErr, a.siNote = cancel, "", ""
	if browser {
		a.mode = siWait
		return tea.Batch(m.startSpin(), func() tea.Msg {
			res, err := bs.SignInBrowser(ctx)
			return signInMsg{a, res, err}
		})
	}
	a.mode = siSigning
	return tea.Batch(m.startSpin(), func() tea.Msg {
		if auto {
			res, err := si.SignInAuto(ctx)
			return signInMsg{a, res, err}
		}
		res, err := si.SignIn(ctx, code)
		return signInMsg{a, res, err}
	})
}

// signInStop is esc while a sign-in runs: it cancels it and gives the rows back; false when none runs.
func (m *Model) signInStop() bool {
	a := m.ans
	if a == nil || !a.busy() {
		return false
	}
	a.stop()
	if a.mode == siSigning && a.be.Machine().Remote {
		a.siNote = "Stopped waiting. " + machineName(a.be) + " may still finish signing in; the next answer will use it."
	}
	a.mode = siRows
	return true
}

func (m *Model) onSignIn(r signInMsg) tea.Cmd {
	a := r.a
	if errors.Is(r.err, context.Canceled) { // esc gave the rows back already
		return nil
	}
	a.stop()
	auto := a.cur == a.sendRow() // the cursor cannot move while busy: the busy row is the row that started it
	switch {
	case errors.Is(r.err, data.ErrOldRemote) && auto: // the rows stay: the code row still works there
		a.mode, a.siErr, a.siFoot, a.siOld = siRows, machineName(a.be)+"'s tec-h is too old to make a code. Install the new one there.", " enter types a code instead.", true
		a.cur++
		return nil
	case errors.Is(r.err, data.ErrOldRemote):
		a.mode, a.noSend, a.old = siNone, true, oldText(r.err)
		return nil
	case r.err != nil:
		a.mode, a.siErr, a.siFoot, a.siOld = siRows, oneLine(r.err.Error()), " enter tries again.", false
		if auto {
			a.siFoot = " enter types a code instead."
			if data.TypedCodeCannotFix(r.err) {
				a.siFoot = ""
			}
			a.cur++ // "with a code"
		}
		return nil
	}
	a.mode, a.cur = siNone, a.sendRow()
	text, short := "Signed in to T3 for 30 days", ""
	if r.res.Warning != "" {
		text, short = "Signed in. "+r.res.Warning, r.res.Warning
	}
	return tea.Batch(m.flash(text, false, short), m.ansSend(a))
}

// oldText is the 7.7 text of an older remote tec-h: the wrapped text before ": older tec-h", as a sentence.
func oldText(err error) string {
	return oneLine(strings.TrimSuffix(err.Error(), ": "+data.ErrOldRemote.Error())) + "."
}

func (m *Model) ansSend(a *answer) tea.Cmd {
	if a.sending {
		return nil
	}
	for i := range a.req.Questions {
		if !a.answered(i) {
			a.q, a.cur, a.top = i, 0, 0
			return nil
		}
	}
	rr, ok := a.be.(data.RequestReader)
	if !ok {
		return nil
	}
	answers := map[string]data.Answer{}
	for id, x := range a.picks {
		answers[id] = x
	}
	a.sending, a.err = true, ""
	timeout, th, req := m.callTimeout(), a.th.ID, a.req.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return answerMsg{a, rr.Answer(ctx, th, req, answers)}
	}
}

func (m *Model) onAnswer(r answerMsg) tea.Cmd {
	a := r.a
	a.sending = false
	switch {
	case errors.Is(r.err, data.ErrNoAnswer), errors.Is(r.err, data.ErrOldRemote):
		a.noSend = true
		if errors.Is(r.err, data.ErrOldRemote) {
			a.old = oldText(r.err)
		}
		a.cur = min(a.cur, len(a.req.Questions[a.q].Options))
		return nil
	case errors.Is(r.err, data.ErrSignIn) && signs(a.be):
		a.mode, a.siErr, a.siNote, a.err = siRows, "", "", ""
		a.cur = a.sendRow()
		return nil
	case r.err != nil:
		a.err = oneLine(r.err.Error())
		return nil
	}
	if m.ans == a {
		m.ans, m.overlay = nil, ovNone
	}
	if m.ansKept == a {
		m.ansKept = nil
	}
	m.showDue = m.chat != nil
	if data.IsOwn(a.be) {
		return tea.Batch(m.flash("Answered.", false), m.pump())
	}
	return m.pump()
}

// ansKey takes the keys no action took: the Other input's while it has focus, else the cursor keys.
func (m *Model) ansKey(k tea.KeyMsg) tea.Cmd {
	a := m.ans
	if a.editing {
		switch k.String() {
		case "enter":
			q, _ := a.question()
			x := a.picks[q.ID]
			x.Other = strings.TrimSpace(a.other.Value())
			a.picks[q.ID] = x
			fallthrough
		case "esc":
			a.editing = false
			a.other.Blur()
			return nil
		}
		var c tea.Cmd
		a.other, c = a.other.Update(k)
		return c
	}
	if a.mode == siCode { // the code is cleared after every attempt and on esc
		switch k.String() {
		case "enter":
			code := a.code.Value()
			a.code.Reset()
			a.code.Blur()
			return m.signIn(a, code, false)
		case "esc":
			a.code.Reset()
			a.code.Blur()
			a.mode = siRows
			return nil
		}
		var c tea.Cmd
		a.code, c = a.code.Update(k)
		return c
	}
	switch k.String() {
	case "up", "k":
		m.ansMove(-1)
	case "down", "j":
		m.ansMove(1)
	}
	return nil
}

// openLink opens an https link through Options.OpenURL; anything else says "no web link".
func (m *Model) openLink(link string) (tea.Cmd, bool) {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return m.flash("no web link", false), false
	}
	open := m.o.OpenURL
	if open == nil {
		return m.flash("no web link", false), false
	}
	link = u.String()
	return func() tea.Msg {
		if err := open(link); err != nil {
			return noteMsg{err.Error(), true}
		}
		return nil
	}, true
}

// ---- drawing ----

// answerKeys is the key row of the answer panel (DESIGN 7.13).
func (m Model) answerKeys() []hint {
	a := m.ans
	q, ok := a.question()
	switch {
	case a.editing:
		return []hint{{"enter", "set", 1}, {"esc", "cancel", 1}, {"@palette", "commands", 1}, {"@quit.force", "quit", 1}}
	case approvalQs(a.be, a.req):
		return []hint{{"j/k", "move", 1}, {"@open", "choose", 1}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}
	case !ok:
		return []hint{{"@web.open", "answer in T3", 1}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}
	case a.mode == siCode:
		return []hint{{"enter", "sign in", 1}, {"esc", "cancel", 1}, {"@palette", "commands", 2}, {"@quit.force", "quit", 2}}
	case a.busy():
		return []hint{{"@overlay.close", "cancel", 1}, {"@web.open", "answer in T3", 1}, {"@help", "help", 1}}
	}
	pick, w := "pick", 3
	switch {
	case a.mode == siRows && a.sendRow() > 0 && a.cur >= a.sendRow():
		pick = "sign in"
	case a.cur == a.sendRow():
		pick = "send"
	}
	if a.noSend {
		w = 1
	}
	h := []hint{{"j/k", "move", 1}}
	if a.old == "" {
		h = append(h, hint{"@open", pick, 1})
	}
	if q.Multi {
		h = append(h, hint{"@request.toggle", "toggle", 1})
	}
	if len(a.req.Questions) > 1 {
		h = append(h, hint{"@picker.column", "next question", 2})
	}
	if a.be == nil || !data.IsOwn(a.be) { // own chats have no T3 to answer in
		h = append(h, hint{"@web.open", "answer in T3", w})
	}
	return append(h, hint{"@overlay.close", "close", 1}, hint{"@help", "help", 1})
}

// arow is one panel row: sel >= 0 is a cursor row drawn across the inner width; -1 a text row; raw a drawn row.
type arow struct {
	cells []cell
	sel   int
	raw   string
	of    int // a description row of option of-1
}

func inT3() []cell {
	return []cell{ce("answer this in T3 (", sFg), ce("w", sFgB), ce(")", sFg)}
}

// splitDetail is a read-only request's bold head and its text: secret and link carry "label\nreason".
func splitDetail(r data.Request) (string, string) {
	head, rest, _ := strings.Cut(r.Detail, "\n")
	if head == "" {
		head = map[string]string{"approval": "Approval", "secret": "Secret", "link": "Link"}[r.Kind]
	}
	if head == "" {
		head = oneLine(r.Kind)
	}
	return head, rest
}

// approvalQs: an own approval, answered here like a one-question request (plan 1F.5b, R3.U.5); T3 approvals stay read-only.
func approvalQs(be data.Backend, r data.Request) bool {
	return be != nil && data.IsOwn(be) && r.Kind == "approval" && len(r.Questions) > 0
}

// approvalOf is an own approval's structured fields (HANDOFF R3.1.F.b); an older own remote sends none, so Detail stands in.
func approvalOf(r data.Request) data.Approval {
	if r.Approval != nil {
		return *r.Approval
	}
	return data.Approval{Tool: "Approval", Command: r.Detail}
}

// asker is who asks for an own approval: the chat's provider, or the sub-agent it runs (HANDOFF R3.1.F.b).
func asker(r data.Request, provider string) string {
	if s := oneLine(approvalOf(r).Subagent); s != "" {
		return oneLine(provider) + "'s sub-agent " + s + " asks"
	}
	return oneLine(provider) + " asks"
}

// chatPath is chat id's project path: the open chat's, else the loaded project's (the Chats panel lists its chats).
func (m Model) chatPath(id string) string {
	if c := m.rootChat(); c != nil && c.id == id && c.project != "" {
		return c.project
	}
	if m.loadedProj != nil {
		return m.loadedProj.Path
	}
	return ""
}

// approvalRows are an own approval's panel rows (R3.D r-approve-panel): the tool and who asks, the command, where,
// one row per option with its note, and no Other row.
func (m Model) approvalRows(a *answer, cwid int) []arow {
	text := func(cs ...cell) arow { return arow{cells: cs, sel: -1} }
	ap := approvalOf(a.req)
	tool := firstNonEmpty(oneLine(ap.Tool), "Approval")
	rows := []arow{text(ce(tool, sFgB), cs("", sFg), ce(asker(a.req, a.th.Provider), sMuted))}
	add := func(s string, st lipgloss.Style) {
		for _, l := range wrap(s, cwid) {
			if l != "" {
				rows = append(rows, text(ce(l, st)))
			}
		}
	}
	add(ap.Command, sFg)
	if a.path != "" {
		add("in "+homePath(a.path, m.o.Home), sMuted)
	}
	if ap.DenyEndsTurn {
		add("Codex offers no plain deny for this command: Deny ends this turn.", sWarn)
	}
	q := a.req.Questions[0]
	rows = append(rows, text())
	for i, o := range q.Options {
		for _, l := range wrap(o.Label, cwid-2) {
			rows = append(rows, arow{cells: []cell{sp(1), cs(l, sFg), sp(1)}, sel: i})
		}
		for _, l := range wrap(o.Desc, cwid-2) {
			if l != "" {
				rows = append(rows, arow{cells: []cell{sp(2), cs(l, sMuted)}, sel: -1, of: i + 1})
			}
		}
	}
	rows = append(rows, text())
	switch {
	case a.sending:
		add(m.spinnerLine()+" Sending…", sMuted)
	case a.err != "":
		add("Couldn't send: "+a.err, sErr)
		add("Your picks are kept. enter tries again.", sMuted) // DESIGN.md 7.13's send error line
	default:
		add("Nothing runs until you choose.", sMuted)
	}
	return rows
}

func (m Model) ansRows(a *answer, qi, iw, cwid int) []arow {
	text := func(cs ...cell) arow { return arow{cells: cs, sel: -1} }
	var rows []arow
	if approvalQs(a.be, a.req) {
		return m.approvalRows(a, cwid)
	}
	if a.req.Kind != "question" || len(a.req.Questions) == 0 {
		head, rest := splitDetail(a.req)
		rows = append(rows, text(ce(head, sFgB), cs("", sFg), ce("read-only", sMuted)))
		for _, l := range wrap(rest, cwid) {
			if l != "" {
				rows = append(rows, text(ce(l, sFg)))
			}
		}
		rows = append(rows, text())
		switch a.req.Kind {
		case "approval":
			rows = append(rows, text(ce("tec-h answers questions only.", sMuted)))
		case "secret":
			rows = append(rows, text(ce("tec-h never asks for a secret.", sMuted)))
		}
		return append(rows, text(inT3()...))
	}
	q := a.req.Questions[qi]
	n := len(a.req.Questions)
	right := map[bool]string{true: "choose any", false: "one choice"}[q.Multi]
	if n > 1 {
		right = fmt.Sprintf("%d of %d  %s", qi+1, n, right)
	}
	rows = append(rows, text(ce(q.Header, sFgB), cs("", sFg), ce(right, sMuted)))
	for _, l := range wrap(q.Text, cwid) {
		rows = append(rows, text(ce(l, sFg)))
	}
	rows = append(rows, text())
	x := a.picks[q.ID]
	for i, o := range q.Options {
		mark := ""
		for _, p := range x.Picks {
			if p == o.Label {
				mark = "✓ "
			}
		}
		for k, l := range wrap(o.Label, cwid-2) { // the whole label is the cursor row (7.22)
			rows = append(rows, arow{cells: []cell{sp(1), cw(map[bool]string{true: mark}[k == 0], sFgB, 2), cs(l, sFg), sp(1)}, sel: i})
		}
		if o.Desc != "" {
			for _, l := range wrap(o.Desc, cwid-5) {
				rows = append(rows, arow{cells: []cell{sp(5), cs(l, sMuted)}, sel: -1, of: i + 1})
			}
		}
	}
	typing := a.editing && a.q == qi
	switch {
	case typing:
		rows = append(rows, arow{sel: -1, raw: "   " + sFg.Render("Other: ") + fit(a.other.View(), iw-11) + " "})
	case x.Other != "":
		for k, l := range wrap("Other: "+x.Other, cwid-2) {
			rows = append(rows, arow{cells: []cell{sp(1), cw(map[bool]string{true: "✓ "}[k == 0], sFgB, 2), cs(l, sFg), sp(1)}, sel: len(q.Options)})
		}
	default:
		rows = append(rows, arow{cells: []cell{sp(1), cw("", sFgB, 2), ce("Other: ", sFg), cs("type an answer", sMuted), sp(1)}, sel: len(q.Options)})
	}
	if qi != n-1 {
		return rows
	}
	rows = append(rows, text())
	if a.old != "" {
		rows = append(rows, text(ce(a.old, sFg)))
	}
	if a.noSend {
		return append(rows, arow{cells: append([]cell{sp(3)}, inT3()...), sel: -2})
	}
	if a.mode != siNone {
		return append(rows, m.signInRows(a, len(q.Options)+1, iw, cwid)...)
	}
	left, st, note := a.left(), sFgB, ""
	switch {
	case a.sending:
		note = m.spinnerLine() + " Sending…"
	case left == 1:
		note = "1 question left"
	case left > 1:
		note = fmt.Sprintf("%d questions left", left)
	}
	if left > 0 {
		st = sMuted
	}
	rows = append(rows, arow{cells: []cell{sp(3), ce("Send answers", st), cs("", sFg), ce(note, sMuted), sp(1)}, sel: len(q.Options) + 1})
	if a.err != "" {
		for _, l := range wrap("Couldn't send: "+a.err, cwid) {
			rows = append(rows, text(ce(l, sErr)))
		}
		rows = append(rows, text(ce("Your picks are kept. enter tries again.", sMuted)))
	}
	return rows
}

// pairCmd is the terminal fallback for a Full access code, three lines that copy as one command (DESIGN 7.13a).
var pairCmd = []string{
	"  t3 auth pairing create --scope orchestration:read \\",
	"    --scope orchestration:operate --scope settings:write \\",
	"    --scope source-control:write --ttl 5m",
}

var revokeLabel = regexp.MustCompile(`Revoke (\S+) in T3`)

// signInRows replace the Send answers row (sr) while the panel signs in (DESIGN 7.13a).
func (m Model) signInRows(a *answer, sr, iw, cwid int) []arow {
	text := func(cs ...cell) arow { return arow{cells: cs, sel: -1} }
	row := func(label string, st lipgloss.Style, right string, sel int) arow {
		return arow{cells: []cell{sp(3), ce(label, st), cs("", sFg), ce(right, sMuted), sp(1)}, sel: sel}
	}
	var rows []arow
	switch a.mode {
	case siCode:
		say, where := "Make a Full access code in the T3 app (phone or Mac) and type it here", "or in a terminal:"
		if mc := a.be.Machine(); mc.Remote {
			say, where = "Make a Full access code for "+mc.Label+" in the T3 app and type it here", "or on "+mc.Label+":"
		}
		for _, l := range wrap(say, cwid) {
			rows = append(rows, text(ce(l, sFg)))
		}
		rows = append(rows, arow{sel: -1, raw: "   " + sFg.Render("Code: ") + fit(a.code.View(), iw-10) + " "}, text(), text(ce(where, sMuted)))
		for _, l := range pairCmd {
			rows = append(rows, text(ce(l, sFg)))
		}
		return append(rows, text(ce("Option-drag over the three lines copies one command.", sMuted)))
	case siSigning:
		return append(rows, row(m.spinnerLine()+" Signing in…", sFg, "esc cancels", a.cur))
	case siWait:
		return append(rows, row(m.spinnerLine()+" Waiting for the browser", sFg, "esc cancels", a.cur),
			text(ce("Approve tec-h in the browser and choose Full access.", sFg)),
			text(ce("If T3 asks for a code, make one in the T3 app.", sMuted)))
	}
	rows = append(rows, row("Sign in to T3 on "+machineName(a.be), sFgB, "tec-h makes a one-use code", sr),
		row("Sign in to T3 with a code", sFgB, "code from the T3 app", sr+1))
	if a.browser() {
		rows = append(rows, row("Sign in to T3 in this Mac's browser", sFgB, "opens the browser", sr+2))
	}
	switch {
	case a.siErr != "":
		label := "\x00" // the label tec-h could not revoke is bold; no label, no split
		if x := revokeLabel.FindStringSubmatch(a.siErr); x != nil {
			label = x[1]
		}
		st := sErr
		if a.siOld {
			st = sFg
		}
		for _, l := range wrap(a.siErr, cwid) {
			var cs []cell
			for i, part := range strings.Split(l, label) {
				if i > 0 {
					cs = append(cs, ce(label, sFgB))
				}
				cs = append(cs, ce(part, st))
			}
			rows = append(rows, text(cs...))
		}
		rows = append(rows, text(ce("Your picks are kept."+a.siFoot, sMuted)))
	case a.siNote != "":
		for _, l := range wrap(a.siNote, cwid) {
			rows = append(rows, text(ce(l, sMuted)))
		}
	default:
		rows = append(rows, text(ce("Your picks are kept. One sign-in lasts 30 days.", sMuted)))
	}
	return rows
}

// ansLayout is the panel's box for the window and the rows of the question shown: the header row stays at the top,
// the body under it scrolls (DESIGN 7.22).
func (m Model) ansLayout(w, h int) (bw, bh int, hdr arow, body []arow) {
	a := m.ans
	bw = min(w-4, 88)
	n := 1
	if a.req.Kind == "question" && len(a.req.Questions) > 0 {
		n = len(a.req.Questions)
	}
	var rows []arow
	tall := 0
	for i := range n {
		r := m.ansRows(a, i, bw-2, bw-4)
		tall = max(tall, len(r))
		if i == a.q {
			rows = r
		}
	}
	return bw, min(h-2, tall+2), rows[0], rows[1:]
}

// ansFollow moves the panel's offset so the whole item under the cursor is in view: an option's label and description,
// Send answers with its error lines, the Other input, or the sign-in text.
func (m *Model) ansFollow() {
	a := m.ans
	if a == nil || a.free || m.tooSmall() {
		return
	}
	_, bh, _, body := m.ansLayout(m.w, m.bodyH())
	room := max(1, bh-3)
	lo, hi := -1, -1
	for i, r := range body {
		if r.sel == a.cur || r.raw != "" || r.of == a.cur+1 && hi == i-1 {
			if lo < 0 {
				lo = i
			}
			hi = i
		}
	}
	if s := a.sendRow(); a.cur >= s && s > 0 || a.mode != siNone && a.last() {
		hi = len(body) - 1
	}
	if lo < 0 {
		return
	}
	switch {
	case hi-lo+1 > room || lo < a.top:
		a.top = lo
	case hi >= a.top+room:
		a.top = hi - room + 1
	}
}

func (m Model) answerBlock(w, h int) []string {
	a := m.ans
	bw, bh, hdr, rows := m.ansLayout(w, h)
	iw, cwid := bw-2, bw-4
	room := max(0, bh-3)
	st := max(0, min(a.top, len(rows)-room))
	body := []string{inset(cols(cwid, false, false, hdr.cells...), iw)}
	for _, r := range rows[st:min(len(rows), st+room)] {
		switch {
		case r.raw != "":
			body = append(body, r.raw)
		case r.sel != -1:
			body = append(body, cols(iw, r.sel == a.cur && !a.editing, true, r.cells...))
		default:
			body = append(body, inset(cols(cwid, false, false, r.cells...), iw))
		}
	}
	label := ""
	if len(rows) > room {
		label = fmt.Sprintf("%d/%d", min(len(rows), st+room)+1, len(rows)+1)
	}
	title := map[string]string{"question": "Question from ", "approval": "Approval for ", "secret": "Secret for "}[a.req.Kind]
	if title == "" {
		title = "Request from "
	}
	title += a.th.Title
	if a.be != nil && a.be.Machine().Remote {
		title += " on " + machineName(a.be)
	}
	return overlay(w, h, box(bw, bh, title, label, true, body), (w-bw)/2, max(0, (h-bh)/2))
}
