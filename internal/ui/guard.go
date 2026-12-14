package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const (
	tkGuard       = tkSecond + 1
	guardInterval = 3 * time.Second
)

type guardMsg struct {
	label string
	loads []data.ChatLoad
	err   error
}

type guardStopMsg struct {
	gen     int
	name    string
	pid     int
	wrapper data.Proc // the wrapper of a wrapper pair, PID 0 otherwise
	res     data.StopResult
	be      data.Backend // the chat's machine and thread, for the agent's Guard-stop alert (W.3)
	thread  string
	why     string
}

type guardMach struct {
	byThread map[string]data.ChatLoad
	codex    *data.ChatLoad
	old      bool   // remote answered "unknown verb guard"
	err      string // local/remote sampler error
	rssOnly  bool
}

type guardConfirmState int

const (
	gkConfirm guardConfirmState = iota
	gkStopping
	gkRefused
	gkAgent
	gkBlocked // refused at K: a hidden wrapper, a non-carrier or tmux (DESIGN-guard.md); no Stop row
)

type guardConfirm struct {
	st           guardConfirmState
	gen          int
	be           data.Backend
	machineLabel string
	threadID     string
	chatTitle    string
	chatLink     string
	projectPath  string
	agentPID     int
	agentName    string
	scopePath    string
	proc         data.Proc
	wrapper      data.Proc   // the proven wrapper of proc (plan 2.5 wrapper pair), PID 0 when none
	via          data.TopVia // how proc belongs to the chat (box line 5)
	refuseAnc    int         // the pid above proc that a refusal names
	rssOnly      bool
	groupID      int
	groupCount   int
	cur          int // 0 = Stop, 1 = Cancel
	sentAt       time.Time
	refuseKind   string
	refuseDetail string
}

// fmtGB formats memory for wide rows, status bar, and confirm box (DESIGN-guard.md).
func fmtGB(bytes uint64) string {
	mb := float64(bytes) / float64(1<<20)
	if mb < 999.5 {
		return fmt.Sprintf("%d MB", int(math.Round(mb)))
	}
	gb := float64(bytes) / float64(1<<30)
	if gb < 9.95 {
		return fmt.Sprintf("%.1f GB", gb)
	}
	return fmt.Sprintf("%d GB", int(math.Round(gb)))
}

// fmtG formats memory for narrow rows and agent mem column (max 4 cells under 1000 GB).
func fmtG(bytes uint64) string {
	mb := float64(bytes) / float64(1<<20)
	if mb < 999.5 {
		return fmt.Sprintf("%dM", int(math.Round(mb)))
	}
	gb := float64(bytes) / float64(1<<30)
	if gb < 9.95 {
		return fmt.Sprintf("%.1fG", gb)
	}
	return fmt.Sprintf("%dG", int(math.Round(gb)))
}

func fmtCPU(cpu float64) string {
	return fmt.Sprintf("%d%%", int(math.Round(cpu)))
}

func fmtRunDur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d.Seconds())
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	mins := secs / 60
	if mins < 60 {
		return fmt.Sprintf("%dm %ds", mins, secs%60)
	}
	hrs := mins / 60
	return fmt.Sprintf("%dh %dm", hrs, mins%60)
}

func (m Model) guardLimitGB() int {
	if m.guardMemGB >= minGuardGB && m.guardMemGB <= maxGuardGB {
		return m.guardMemGB
	}
	return defaultGuardGB
}

func (m Model) guardLimitBytes() uint64 {
	return uint64(m.guardLimitGB()) << 30
}

func (m *Model) startGuardPoll() tea.Cmd {
	if m.o.GuardOff {
		return nil
	}
	var cmds []tea.Cmd
	limit := m.guardLimitBytes()
	timeout := m.callTimeout()
	for _, b := range m.machines {
		mc := b.Machine()
		if !mc.Reachable {
			continue
		}
		gr, ok := b.(data.GuardReader)
		if !ok || m.guardBusy[mc.Label] || (mc.Remote && !m.remoteGuardDue(mc.Label, limit)) {
			continue
		}
		m.guardBusy[mc.Label] = true
		lbl := mc.Label
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			loads, err := gr.Guard(ctx, limit)
			return guardMsg{label: lbl, loads: loads, err: err}
		})
	}
	return tea.Batch(cmds...)
}

// remoteGuardDue polls a remote machine every 6 s while one of its chats is over half the limit, else every 30 s:
// each poll is an ssh child, and G6 counts it (QA S2 r1 #1).
func (m Model) remoteGuardDue(lbl string, limit uint64) bool {
	if m.guardTicks%2 == 1 {
		return false
	}
	gm, ok := m.guard[lbl]
	if !ok || m.guardTicks%10 == 0 || (gm.codex != nil && gm.codex.MemBytes > limit/2) {
		return true
	}
	for _, cl := range gm.byThread {
		if cl.MemBytes > limit/2 {
			return true
		}
	}
	return false
}

func (m *Model) onGuard(r guardMsg) tea.Cmd {
	m.guardBusy[r.label] = false
	gm := guardMach{byThread: map[string]data.ChatLoad{}}
	switch {
	case errors.Is(r.err, data.ErrOldRemote) || (r.err != nil && strings.Contains(r.err.Error(), "unknown verb guard")):
		gm.old = true
	case r.err != nil:
		// If remote became unreachable, its rows already leave via machine state; local or sampler error shows in status bar.
		be := m.backendByLabel(r.label)
		if be == nil || be.Machine().Reachable {
			gm.err = oneLine(r.err.Error())
		}
	default:
		for _, cl := range r.loads {
			if cl.RSSOnly {
				gm.rssOnly = true
			}
			if cl.Codex {
				c := cl
				gm.codex = &c
				continue
			}
			if cl.ThreadID != "" {
				cl.Title = clean1(cl.Title) // a remote's reply is a trust boundary
				gm.byThread[cl.ThreadID] = cl
			}
		}
	}
	m.guard[r.label] = gm
	return nil
}

func (m Model) chatGuardMap() (map[string]data.ChatLoad, bool) {
	lbl := label(m.loadedBE)
	if lbl == "" {
		return nil, false
	}
	gm := m.guard[lbl]
	return gm.byThread, gm.rssOnly
}

func (m Model) agentGuardMap() (map[string]data.ChatLoad, bool) {
	lbl := label(m.chatBackend())
	if lbl == "" {
		return nil, false
	}
	gm := m.guard[lbl]
	return gm.byThread, gm.rssOnly
}

func (m Model) agentGuardLoad(threadID string) (data.ChatLoad, bool) {
	gm, _ := m.agentGuardMap()
	if gm == nil {
		return data.ChatLoad{}, false
	}
	cl, ok := gm[threadID]
	return cl, ok
}

func (m Model) guardRSS(machineLabel string) bool {
	return m.guard[machineLabel].rssOnly
}

// chatTitleByID resolves a thread's title from loaded chats, open chat, or agent tree.
func (m Model) chatTitleByID(id string) string {
	if id == "" {
		return ""
	}
	if m.chat != nil && m.chat.id == id {
		if t := m.chatTitle(); t != "" && t != "Chat" {
			return t
		}
	}
	if m.parent != nil && m.parent.id == id && m.parent.title != "" {
		return m.parent.title
	}
	for _, t := range m.threads {
		if t.ID == id && t.Title != "" {
			return t.Title
		}
	}
	for _, a := range m.tree.Agents {
		if a.ThreadID == id {
			if a.Title != "" {
				return a.Title
			}
			if a.BoardID != "" {
				return a.BoardID
			}
		}
	}
	// The chat's project is not loaded (or it is on another machine): Guard's sample carries its title.
	for _, gm := range m.guard {
		if t := gm.byThread[id].Title; t != "" {
			return t
		}
	}
	return "untitled chat"
}

// guardStatusFields builds the Guard status-bar fields (DESIGN-guard.md, priorities scaled x10).
func (m Model) guardStatusFields(barBE data.Backend) []bfield {
	var out []bfield
	barLabel := label(barBE)
	lim := m.guardLimitGB()

	// Sampler error (kept, pr 1.5 -> 15)
	hasErr := false
	for _, b := range m.machines {
		if !b.Machine().Reachable {
			continue
		}
		if m.guard[label(b)].err != "" {
			hasErr = true
			break
		}
	}
	if hasErr {
		out = append(out, bfield{
			pr:    15,
			keep:  true,
			segs:  []seg{{t: "Guard can't read processes; see ~/.local/state/tec-h/guard.log", st: sErr}},
			short: []seg{{t: "Guard can't read processes", st: sErr}},
		})
	}

	// Worst over-limit chat (or Codex machine total) across all reachable machines (kept, pr 1.5 -> 15).
	type overEntry struct {
		machLabel string
		machName  string
		cl        data.ChatLoad
	}
	var worst *overEntry
	overCount := 0
	for _, b := range m.machines {
		if !b.Machine().Reachable {
			continue
		}
		lbl := label(b)
		gm := m.guard[lbl]
		check := func(cl data.ChatLoad) {
			if !cl.Over {
				return
			}
			overCount++
			if worst == nil || cl.MemBytes > worst.cl.MemBytes {
				e := overEntry{machLabel: lbl, machName: machineName(b), cl: cl}
				worst = &e
			}
		}
		for _, cl := range gm.byThread {
			check(cl)
		}
		if gm.codex != nil {
			check(*gm.codex)
		}
	}

	if worst != nil {
		var pre []seg
		if barLabel != "" && worst.machLabel != barLabel {
			pre = append(pre, seg{t: worst.machName + ": ", st: sMuted})
		}
		rssSuf := ""
		if worst.cl.RSSOnly || m.guard[worst.machLabel].rssOnly {
			rssSuf = " RSS"
		}
		numSeg := seg{t: fmt.Sprintf("%s%s over %d", fmtGB(worst.cl.MemBytes), rssSuf, lim), st: sErr}
		var more []seg
		if overCount > 1 {
			more = append(more, seg{t: fmt.Sprintf("  +%d", overCount-1), st: sErr})
		}

		var longSegs, shortSegs []seg
		longSegs = append(longSegs, pre...)
		longSegs = append(longSegs, numSeg)
		shortSegs = append(shortSegs, pre...)
		shortSegs = append(shortSegs, numSeg)
		if worst.cl.Codex {
			longSegs = append(longSegs, seg{t: ": Codex (machine total)", st: sFg})
			shortSegs = append(shortSegs, seg{t: ": Codex", st: sFg})
		} else {
			title := cut(m.chatTitleByID(worst.cl.ThreadID), 28)
			longSegs = append(longSegs, seg{t: ": " + title, st: sFg})
		}
		longSegs = append(longSegs, more...)
		shortSegs = append(shortSegs, more...)
		out = append(out, bfield{pr: 15, keep: true, segs: longSegs, short: shortSegs})
	}

	// Codex machine-level total under limit when Live is on (plain, pr 2.8 -> 28).
	if m.views.Live {
		codexLbl := barLabel
		if codexLbl == "" && len(m.machines) > 0 {
			codexLbl = label(m.machines[0])
		}
		if c := m.guard[codexLbl].codex; c != nil && !c.Over {
			out = append(out, bfield{
				pr:    28,
				segs:  []seg{{t: fmt.Sprintf("Codex: %s %s", fmtGB(c.MemBytes), fmtCPU(c.CPU)), st: sMuted}},
				short: []seg{{t: "Codex " + fmtG(c.MemBytes), st: sMuted}},
			})
		}
	}

	// Older remote machine answering "unknown verb guard" (plain, pr 4 -> 40).
	for _, b := range m.machines {
		if !b.Machine().Reachable {
			continue
		}
		if m.guard[label(b)].old {
			out = append(out, bfield{
				pr:   40,
				segs: []seg{{t: machineName(b) + ": update tec-h", st: sWarn}},
			})
		}
	}

	return out
}

// guardTarget returns the chat/agent targeted by K from the current focus panel.
func (m Model) guardTarget() (be data.Backend, threadID, title, provider, link, project string, ok bool) {
	switch m.focus {
	case pChats:
		if it, ok := m.chats.SelectedItem().(chatItem); ok && m.loadedBE != nil {
			proj := ""
			if m.loadedProj != nil {
				proj = m.loadedProj.Path
			}
			return m.loadedBE, it.t.ID, it.t.Title, it.t.Provider, it.t.Link, proj, true
		}
	case pAgents:
		if a, ok := m.selectedAgent(); ok {
			be := m.chatBackend()
			proj := ""
			if m.chat != nil {
				proj = m.chat.project
			}
			return be, a.ThreadID, firstNonEmpty(a.Title, a.BoardID), a.Provider, "", proj, be != nil
		}
	case pTranscript:
		if m.chat != nil && !m.chat.newChat && m.chat.be != nil {
			prov, link := "", ""
			if m.chat.have {
				prov, link = m.chat.state.Thread.Provider, m.chat.state.Thread.Link
			}
			return m.chat.be, m.chat.id, m.chatTitle(), prov, link, m.chat.project, true
		}
	}
	return nil, "", "", "", "", "", false
}

func isCodexProvider(prov string) bool {
	return strings.HasPrefix(strings.ToLower(prov), "codex")
}

// overHighlighted reports whether the highlighted chat/agent (or open transcript) is over its Guard limit.
func (m Model) overHighlighted() bool {
	if m.overlay != ovNone {
		return false
	}
	be, tid, _, prov, _, _, ok := m.guardTarget()
	if !ok || be == nil || isCodexProvider(prov) {
		return false
	}
	cl, has := m.guard[label(be)].byThread[tid]
	return has && cl.Over
}

// withGuardStop inserts "K stop" (priority 1) second in the key row when the highlighted item is over limit.
func (m Model) withGuardStop(h []hint) []hint {
	if len(h) == 0 || !m.overHighlighted() {
		return h
	}
	out := make([]hint, 0, len(h)+1)
	out = append(out, h[0], hint{"@guard.stop", "stop", 1})
	return append(out, h[1:]...)
}

func (m Model) guardKeys() []hint {
	if m.gk == nil {
		return []hint{{"@overlay.close", "close", 1}, {"@help", "help", 1}}
	}
	switch m.gk.st {
	case gkConfirm:
		return []hint{{"j/k", "move", 1}, {"@open", "choose", 1}, {"@overlay.close", "cancel", 1}, {"@help", "help", 1}}
	case gkStopping:
		return []hint{{"@overlay.close", "hide", 1}, {"@help", "help", 1}}
	case gkRefused, gkBlocked:
		return []hint{{"@overlay.close", "close", 1}, {"@help", "help", 1}}
	case gkAgent:
		if m.gk.be != nil && data.IsOwn(m.gk.be) {
			return []hint{{"@overlay.close", "close", 1}, {"@help", "help", 1}}
		}
		return []hint{{"@web.open", "open in T3", 1}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}
	}
	return []hint{{"@overlay.close", "close", 1}, {"@help", "help", 1}}
}

// guardOpen handles K (`guard.stop`) in browse/chats, browse/agents, and browse/transcript.
func (m *Model) guardOpen() (tea.Cmd, bool) {
	be, tid, title, prov, link, proj, ok := m.guardTarget()
	if !ok || be == nil {
		return nil, false
	}

	// Refused inside an agent session (plan global constraint, 2.g).
	if data.InAgentSession() {
		var tgt data.Proc
		if cl, has := m.guard[label(be)].byThread[tid]; has {
			tgt = cl.Top
		}
		data.LogGuardRefusal(machineName(be), tid, tgt, data.StopInAgentMsg)
		return m.flash(data.StopInAgentMsg, false), true
	}

	// Refused on remote rows (plan 2.5).
	if be.Machine().Remote {
		return m.flash("Stop it in tec-h on "+machineName(be), false), true
	}

	// Codex chat (Q-G2 A).
	if isCodexProvider(prov) {
		if _, ok := be.(data.RunStopper); ok { // own chats have no T3 (R3.U)
			return m.flash("Codex shares one process on "+machineName(be)+"; press "+m.firstKey("run.stop")+" to stop the run", false), true
		}
		return m.flash("Codex shares one process on "+machineName(be)+"; press w to stop in T3", false), true
	}

	gm := m.guard[label(be)]
	cl, has := gm.byThread[tid]
	if !has {
		return m.flash("Nothing to stop: this chat runs no process on "+machineName(be), false), true
	}

	m.keepAnswer()
	m.guardGen++
	rss := gm.rssOnly || cl.RSSOnly
	agName := data.ProcName(cl.Agent.Cmd)
	if agName == "" || agName == "process" {
		agName = "claude"
	}

	if cl.Top.PID == 0 {
		// The agent itself: no child process to stop.
		agProc := cl.Agent
		if agProc.PID == 0 {
			agProc.PID = cl.AgentPID
			agProc.Cmd = agName
		}
		if agProc.MemBytes == 0 {
			agProc.MemBytes = cl.MemBytes
		}
		if agProc.CPU == 0 {
			agProc.CPU = cl.CPU
		}
		m.gk = &guardConfirm{
			st:           gkAgent,
			gen:          m.guardGen,
			be:           be,
			machineLabel: label(be),
			threadID:     tid,
			chatTitle:    title,
			chatLink:     link,
			projectPath:  proj,
			agentPID:     cl.AgentPID,
			agentName:    agName,
			scopePath:    cl.ScopePath,
			proc:         agProc,
			rssOnly:      rss,
		}
		m.overlay, m.menu = ovGuard, nil
		return nil, true
	}

	m.gk = &guardConfirm{
		st:           gkConfirm,
		gen:          m.guardGen,
		be:           be,
		machineLabel: label(be),
		threadID:     tid,
		chatTitle:    title,
		chatLink:     link,
		projectPath:  proj,
		agentPID:     cl.AgentPID,
		agentName:    agName,
		scopePath:    cl.ScopePath,
		proc:         cl.Top,
		wrapper:      cl.Wrapper,
		via:          cl.Via,
		rssOnly:      rss,
		groupID:      cl.GroupID,
		groupCount:   cl.GroupCount,
		cur:          0, // cursor starts on Stop (G2: K, enter)
	}
	if why, _, blocked := guardBlockedWhy(m.gk); blocked {
		m.gk.st = gkBlocked
		data.LogGuardRefusal(machineName(be), tid, cl.Top, why)
	}
	m.overlay, m.menu = ovGuard, nil
	return nil, true
}

func (m *Model) guardKey(k tea.KeyMsg) {
	if m.gk == nil || m.gk.st != gkConfirm {
		return
	}
	switch k.String() {
	case "up", "k":
		m.gk.cur = 0
	case "down", "j":
		m.gk.cur = 1
	}
}

func (m *Model) guardEnter() tea.Cmd {
	if m.gk == nil || m.gk.st != gkConfirm {
		return nil
	}
	if m.gk.cur == 1 {
		m.overlay, m.gk = ovNone, nil
		return nil
	}
	stopper, ok := m.gk.be.(data.GuardStopper)
	if !ok {
		return m.flash("Stop it in tec-h on "+machineName(m.gk.be), false)
	}
	agents := map[int]string{}
	for tid, cl := range m.guard[m.gk.machineLabel].byThread {
		if cl.AgentPID > 0 {
			agents[cl.AgentPID] = tid
		}
	}
	req := data.StopRequest{
		Machine:   machineName(m.gk.be),
		ThreadID:  m.gk.threadID,
		AgentPID:  m.gk.agentPID,
		ScopePath: m.gk.scopePath,
		Target:    m.gk.proc,
		Wrapper:   m.gk.wrapper,
		Via:       m.gk.via,
		Agents:    agents,
	}
	gen := m.gk.gen
	name := data.ProcName(m.gk.proc.Cmd)
	pid := m.gk.proc.PID
	wrapper := m.gk.wrapper
	m.gk.st = gkStopping
	m.gk.sentAt = m.o.Now()
	be, thread := m.gk.be, m.gk.threadID
	why := fmt.Sprintf("%s with a %d GB limit; you stopped it in tec-h", fmtGB(m.gk.proc.MemBytes), m.guardLimitGB())
	return tea.Batch(m.startSpin(), func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		res := stopper.Stop(ctx, req)
		return guardStopMsg{gen: gen, name: name, pid: pid, wrapper: wrapper, res: res, be: be, thread: thread, why: why}
	})
}

func (m *Model) onGuardStop(msg guardStopMsg) tea.Cmd {
	res := msg.res
	// Refresh guard data on next poll immediately; a stop that happened goes to the agent's next `hook alerts` (W.3).
	poll := tea.Batch(m.startGuardPoll(), m.appendGuardStop(msg.be, msg.thread, res, msg.why))

	if res.Stopped {
		if m.overlay == ovGuard && m.gk != nil && m.gk.gen == msg.gen {
			m.overlay, m.gk = ovNone, nil
		}
		var text string
		wname, wpid := data.ProcName(msg.wrapper.Cmd), msg.wrapper.PID
		switch {
		case wpid > 0 && res.Skipped > 0:
			text = fmt.Sprintf("Stopped %s (pid %d); %s (pid %d) changed, not signalled", wname, wpid, msg.name, msg.pid)
		case wpid > 0 && len(res.Killed) == 1 && res.Killed[0] == wpid:
			text = fmt.Sprintf("%s (pid %d) ignored SIGTERM; stopped with SIGKILL after 5 s", wname, wpid)
		case wpid > 0 && len(res.Killed) == 1:
			text = fmt.Sprintf("%s (pid %d) ignored SIGTERM; stopped with SIGKILL after 5 s", msg.name, msg.pid)
		case wpid > 0 && res.UsedKill:
			text = fmt.Sprintf("%s and %s ignored SIGTERM; stopped with SIGKILL after 5 s", wname, msg.name)
		case wpid > 0:
			text = fmt.Sprintf("Stopped %s and %s (pids %d, %d); the agent keeps running", wname, msg.name, wpid, msg.pid)
		case res.UsedKill:
			text = fmt.Sprintf("%s (pid %d) ignored SIGTERM; stopped with SIGKILL after 5 s", msg.name, msg.pid)
		case res.TargetKind == "group":
			n := fmt.Sprintf("%d processes", res.GroupCount)
			if res.GroupCount == 1 {
				n = "1 process"
			}
			text = fmt.Sprintf("Stopped group %d (%s); the agent keeps running", res.TargetID, n)
		default:
			text = fmt.Sprintf("Stopped %s (pid %d); the agent keeps running", msg.name, msg.pid)
		}
		return tea.Batch(m.flash(text, false), poll)
	}

	if res.RefuseKind == "changed_before_kill" {
		if m.overlay == ovGuard && m.gk != nil && m.gk.gen == msg.gen {
			m.overlay, m.gk = ovNone, nil
		}
		return tea.Batch(m.flash(res.StatusMsg, true), poll)
	}

	if res.RefuseKind == "in_agent" {
		if m.overlay == ovGuard && m.gk != nil && m.gk.gen == msg.gen {
			m.overlay, m.gk = ovNone, nil
		}
		return tea.Batch(m.flash(data.StopInAgentMsg, false), poll)
	}

	// Refused at enter: keep confirm box open in refused state with reason, plus status message.
	isErr := res.RefuseKind != "gone"
	if m.gk != nil && m.gk.gen == msg.gen {
		m.gk.st = gkRefused
		m.gk.refuseKind = res.RefuseKind
		if m.gk.refuseKind == "t3c" { // alias: t3c (an older remote's kind for itself)
			m.gk.refuseKind = "tec-h"
		}
		m.gk.refuseDetail = res.RefuseDetail
		m.gk.refuseAnc = res.AncPID
	}
	return tea.Batch(m.flash(firstNonEmpty(res.StatusMsg, data.StopRefusedMsg), isErr), poll)
}

// guardRefuseWhy is the refused-at-enter box (DESIGN-guard.md "Why a stop was refused"): header, why, whether
// the rule line follows, and the last line.
func (m Model) guardRefuseWhy(gk *guardConfirm) (hdr string, hdrStyle lipgloss.Style, why string, showRule bool, next string) {
	pid, d, anc := gk.proc.PID, gk.refuseDetail, gk.refuseAnc
	orphan := gk.via.Kind != ""
	hdr = fmt.Sprintf("Nothing stopped: pid %d changed.", pid)
	above := fmt.Sprintf("Nothing stopped: the process above pid %d changed.", pid)
	hdrStyle = sErr
	next = "esc closes. K on the chat reads its processes again."
	ancName := firstNonEmpty(gk.via.Name, "the process")
	wname := data.ProcName(firstNonEmpty(gk.wrapper.Cmd, gk.proc.Cmd))
	switch gk.refuseKind {
	case "gone":
		hdr = fmt.Sprintf("Nothing stopped: pid %d is already gone.", pid)
		hdrStyle = sWarn
		why = fmt.Sprintf("pid %d exited (or became a zombie, stat Z) before enter; no signal was sent.", pid)
	case "start_changed":
		why = fmt.Sprintf("pid %d started again at %s, so it is a different process.", pid, d)
	case "not_descendant":
		why = fmt.Sprintf("pid %d is no longer under this chat's agent.", pid)
	case "t3_app":
		why, showRule = fmt.Sprintf("pid %d is now %s, the app that runs your chats.", pid, firstNonEmpty(d, "T3 Code (Beta)")), true
		if orphan {
			why = fmt.Sprintf("pid %d is now %s, part of T3.", pid, firstNonEmpty(d, "T3 Code (Beta)"))
		}
	case "t3_helper", "t3_server":
		why, showRule = fmt.Sprintf("pid %d is now %s, part of T3.", pid, firstNonEmpty(d, "T3 Code (Beta) Helper")), true
	case "t3_watchdog":
		why, showRule = fmt.Sprintf("pid %d is now T3's watchdog (/bin/sh) for an agent; stopping it would end that agent.", pid), true
	case "tec-h", "t3c_parent":
		showRule = true
		switch {
		case orphan:
			why = fmt.Sprintf("pid %d is now this tec-h, or a program it runs in.", pid)
		case gk.refuseKind == "tec-h":
			why = fmt.Sprintf("pid %d is now this tec-h.", pid)
		default:
			why = fmt.Sprintf("pid %d is now the terminal tec-h runs in.", pid)
		}
	case "env_other":
		why, showRule = fmt.Sprintf("pid %d now carries another chat's id, or none, so it is not this chat's to stop.", pid), true
	case "env_hidden":
		why = fmt.Sprintf("pid %d now runs %s, whose environment macOS hides, so tec-h cannot check that it still belongs to this chat.", pid, d)
	case "chain_agent":
		hdr, showRule = above, true
		why = fmt.Sprintf("Between pid %d and the process this chat left behind there is now the agent of %s.", pid, m.chatTitleByID(d))
	case "anc_env_other":
		hdr = above
		why = fmt.Sprintf("%s (pid %d) now carries another chat's id, or none, so its child is not this chat's to stop.", ancName, anc)
	case "anc_env_hidden":
		hdr = above
		why = fmt.Sprintf("%s (pid %d) now runs %s, whose environment macOS hides, so tec-h cannot check that its child still belongs to this chat.", ancName, anc, d)
	case "anc_t3":
		hdr, showRule = above, true
		why = fmt.Sprintf("pid %d is now %s, part of T3, not the %s this chat left behind.", anc, d, ancName)
	case "anc_uid":
		hdr = above
		why = fmt.Sprintf("pid %d now belongs to %s, not to you, so its child is not this chat's to stop.", anc, d)
	case "anc_t3c":
		hdr, showRule = above, true
		why = fmt.Sprintf("pid %d is now this tec-h, or a program it runs in.", anc)
	case "anc_watchdog":
		hdr, showRule = above, true
		why = fmt.Sprintf("pid %d is now T3's watchdog (/bin/sh) for an agent; stopping under it could end that agent.", anc)
	case "wrapper_start":
		hdr = "Nothing stopped: the wrapper changed."
		why = fmt.Sprintf("%s (pid %d) started again at %s, so it is a different process.", wname, anc, d)
	case "fork_gap":
		hdr = "Nothing stopped: tec-h could not check the wrapper."
		why = fmt.Sprintf("The loop was between two runs, so tec-h could not check what runs under %s (pid %d).", wname, anc)
		next = "esc closes. Press K again to check once more."
	case "wrapper_proof":
		hdr = "Nothing stopped: what runs under the wrapper changed."
		why = fmt.Sprintf("A program under %s (pid %d) no longer carries this chat's id, or macOS hides its environment, so tec-h cannot prove the wrapper belongs to this chat.", wname, anc)
	case "tmux":
		why = "Guard never stops anything inside tmux."
	case "this_agent":
		why = fmt.Sprintf("pid %d is now this chat's agent, claude.", pid)
		showRule = true
	case "other_agent":
		why = fmt.Sprintf("pid %d is now the agent of %s.", pid, m.chatTitleByID(gk.refuseDetail))
		showRule = true
	case "other_uid":
		why = fmt.Sprintf("pid %d now belongs to %s, not to you.", pid, gk.refuseDetail)
	case "pid1":
		why = fmt.Sprintf("pid %d is the system's own process.", pid)
	default:
		why = firstNonEmpty(gk.refuseDetail, fmt.Sprintf("pid %d could not be verified.", pid))
	}
	return hdr, hdrStyle, why, showRule, next
}

// guardBlockedWhy is the refused-at-K box for a hidden wrapper, a non-carrier and tmux (DESIGN-guard.md): the
// reason and a next step the user can take; blocked is false for every other Top.
func guardBlockedWhy(gk *guardConfirm) (why, next string, blocked bool) {
	n, v := gk.proc.PID, gk.via
	switch v.Kind {
	case "hidden":
		return "macOS hides this process's environment, so tec-h cannot prove that everything under it belongs to this chat.",
			fmt.Sprintf("To stop it, run kill %d in a terminal.", n), true
	case "noncarrier":
		return fmt.Sprintf("tec-h cannot find this chat's id in pid %d's environment, so it cannot tell that it belongs to this chat.", n),
			fmt.Sprintf("To stop it and the wrapper, run kill %d %d in a terminal.", v.PID, n), true
	case "tmux_pane_prog":
		return "Guard never stops anything inside tmux.", fmt.Sprintf("To stop it, run kill %d in a terminal.", n), true
	case "tmux_pane":
		return "Stopping it would close that tmux pane.", fmt.Sprintf("To close the pane, run kill -HUP %d in a terminal.", n), true
	case "tmux_server":
		return "Stopping it would close every session on it, including any you opened there.",
			fmt.Sprintf("To end it, run kill %d in a terminal.", v.PID), true
	}
	return "", "", false
}

// guardVia is box line 5: how the process belongs to the chat (DESIGN-guard.md), cut to w cells by shortening
// the process name in it first.
func guardVia(gk *guardConfirm, w int) string {
	v := gk.via
	if gk.wrapper.PID > 0 {
		v.Kind = "pair"
	}
	line := func(name string) string {
		switch v.Kind {
		case "orphan":
			return "left behind by this chat; carries this chat's id"
		case "scope":
			return "left behind by this chat; still in this chat's scope"
		case "orphan22":
			return fmt.Sprintf("left behind by this chat; group leader under %s (pid %d)", name, gk.agentPID)
		case "child":
			return fmt.Sprintf("child of %s (pid %d), which this chat left behind", name, v.PID)
		case "pair":
			return "started by the wrapper below, which this chat left behind"
		case "wrapper", "hidden":
			return "counted here: a program under it carries this chat's id"
		case "unproven", "noncarrier":
			return fmt.Sprintf("under %s (pid %d), which this chat left behind", name, v.PID)
		case "tmux_pane_prog":
			return fmt.Sprintf("runs in a tmux pane (server pid %d)", v.PID)
		case "tmux_pane":
			return fmt.Sprintf("a tmux pane's shell (server pid %d)", v.PID)
		case "tmux_server":
			return "the tmux server this chat started"
		}
		return fmt.Sprintf("under %s (pid %d), this chat's agent", name, gk.agentPID)
	}
	name := v.Name
	if v.Kind == "" || v.Kind == "orphan22" {
		name = gk.agentName
	}
	s := line(name)
	if over := rlen(s) - w; over > 0 && rlen(name) > over+1 {
		s = line(cut(name, rlen(name)-over))
	}
	return s
}

var (
	pidGroup = regexp.MustCompile(`\((pids?) ([\d, ]+)\)`)
	nbsp     = string(rune(0xa0)) // one cell wide, never a wrap point; turned back into a space after wrapping
)

const guardRuleText = "Guard stops only a process this chat started, under its agent or left behind by it: never T3, tec-h or an agent."

// guardBlock renders the centred Stop confirm / stopping / refused / agent-itself overlay (DESIGN-guard.md).
func (m Model) guardBlock(w, h int) []string {
	gk := m.gk
	if gk == nil {
		return blankBlock(w, h)
	}
	bw := min(68, w-4)
	cwid := max(1, bw-4)
	p := gk.proc
	name := data.ProcName(p.Cmd)
	lim := m.guardLimitGB()

	var body []string
	addLine := func(line string) {
		body = append(body, inset(line, bw-2))
	}
	// DESIGN-guard.md: "(pid N)" and "(pids N, M)" never break across lines.
	addWrapped := func(text string, st lipgloss.Style) {
		text = pidGroup.ReplaceAllStringFunc(text, func(s string) string { return strings.ReplaceAll(s, " ", nbsp) })
		for _, l := range wrap(text, cwid) {
			addLine(cols(cwid, false, false, ce(strings.ReplaceAll(l, nbsp, " "), st)))
		}
	}

	// Line 1: <name>  pid N
	addLine(cols(cwid, false, false, ce(name, sFgB), ce(fmt.Sprintf("  pid %d", p.PID), sMuted)))

	// Line 2: 19 GB [RSS]  limit 16 GB   CPU 1240%   running 1m 12s
	memSt := sFg
	if p.MemBytes > m.guardLimitBytes() {
		memSt = sErr
	}
	rssSuf := ""
	if gk.rssOnly {
		rssSuf = " RSS"
	}
	runTxt := "0s"
	if !p.Start.IsZero() {
		runTxt = fmtRunDur(m.o.Now().Sub(p.Start))
	}
	addLine(cols(cwid, false, false,
		ce(fmtGB(p.MemBytes)+rssSuf, memSt),
		ce(fmt.Sprintf("  limit %d GB   CPU %s   running %s", lim, fmtCPU(p.CPU), runTxt), sMuted)))

	// Line 3: command cut at 60 runes after clean1
	addLine(cols(cwid, false, false, ce(cut(oneLine(p.Cmd), 60), sFg)))
	pair := gk.wrapper.PID > 0 && (gk.st == gkConfirm || gk.st == gkStopping)
	wname := data.ProcName(gk.wrapper.Cmd)

	// Line 4: in <folder> (cut at its start)
	folder := p.Cwd
	if folder == "" {
		folder = gk.projectPath
	}
	if folder != "" {
		folder = homePath(folder, m.o.Home)
	} else {
		folder = "-"
	}
	addLine(cols(cwid, false, false, ce("in ", sMuted), cs(folder, sMuted).left()))

	// Line 5: how it belongs to the chat
	line5 := guardVia(gk, cwid)
	if gk.st == gkAgent {
		line5 = "this chat's agent; it started no other process"
	}
	addLine(cols(cwid, false, false, ce(line5, sMuted)))

	// Blank line
	body = append(body, strings.Repeat(" ", bw-2))

	if pair { // the wrapper's lines stay while stopping (DESIGN-guard.md w-pair, w-stopping)
		addLine(cols(cwid, false, false, ce("wrapper  ", sMuted), ce(wname, sFgB), ce(fmt.Sprintf("  pid %d", gk.wrapper.PID), sMuted)))
		addLine(cols(cwid, false, false, ce(cut(oneLine(gk.wrapper.Cmd), 60), sFg)))
		body = append(body, strings.Repeat(" ", bw-2))
	}

	switch {
	case pair && gk.st == gkStopping:
		agoS := max(0, int(m.o.Now().Sub(gk.sentAt).Seconds()))
		dot := "●∙∙"
		if m.views.Motion {
			dot = m.spin.View()
		}
		addLine(cols(cwid, false, false, ce(dot+" ", sMuted), ce(fmt.Sprintf("Stopping %s (pid %d), then %s (pid %d)", wname, gk.wrapper.PID, name, p.PID), sMuted)))
		addWrapped(fmt.Sprintf("SIGTERM sent to both %d s ago. esc hides this box; the stop goes on and the status bar says how it ended.", agoS), sMuted)

	case pair:
		// Plan r14 2.5 wrapper pair (DESIGN-guard.md w-pair): two pid signals, the wrapper first.
		w := gk.wrapper
		addWrapped(fmt.Sprintf("Stop sends SIGTERM to the wrapper %s (pid %d), then to %s (pid %d). Stopping the wrapper ends its loop, so %s does not start again. After 5 s, SIGKILL to either one still running.",
			wname, w.PID, name, p.PID, name), sFg)
		addWrapped("The agent is not touched.", sMuted)
		body = append(body, strings.Repeat(" ", bw-2))
		for i, lbl := range []string{fmt.Sprintf("Stop %s and %s (pids %d, %d)", wname, name, w.PID, p.PID), "Cancel"} {
			body = append(body, cols(bw-2, i == gk.cur, true, sp(1), cs(lbl, sFg), sp(1)))
		}

	case gk.st == gkConfirm:
		// A group whose only member is the target stops just that process, so it reads as the pid (DESIGN-guard.md).
		what := fmt.Sprintf("Stop sends SIGTERM to pid %d alone. After 5 s, SIGKILL if it is still running.", p.PID)
		stopLabel := fmt.Sprintf("Stop %s (pid %d)", name, p.PID)
		if gk.groupID > 0 && gk.groupCount > 1 {
			what = fmt.Sprintf("Stop sends SIGTERM to process group %d: %s and %d more, all under this chat's agent. After 5 s, SIGKILL to any still running.",
				gk.groupID, name, gk.groupCount-1)
			stopLabel = fmt.Sprintf("Stop group %d", gk.groupID)
		}
		addWrapped(what, sFg)
		if gk.via.Kind != "" { // a process left behind: the agent is not its parent (DESIGN-guard.md orphan confirm)
			addWrapped("The agent is not touched.", sMuted)
		} else {
			addWrapped("The agent keeps running and sees its command end.", sMuted)
		}
		body = append(body, strings.Repeat(" ", bw-2))

		for i, lbl := range []string{stopLabel, "Cancel"} {
			body = append(body, cols(bw-2, i == gk.cur, true, sp(1), cs(lbl, sFg), sp(1)))
		}

	case gk.st == gkStopping:
		agoS := max(0, int(m.o.Now().Sub(gk.sentAt).Seconds()))
		dot := "●∙∙"
		if m.views.Motion {
			dot = m.spin.View()
		}
		addLine(cols(cwid, false, false, ce(dot+" ", sMuted), ce(fmt.Sprintf("Stopping %s (pid %d): SIGTERM sent %d s ago", name, p.PID, agoS), sMuted)))
		addWrapped("esc hides this box; the stop goes on and the status bar says how it ended.", sMuted)

	case gk.st == gkRefused:
		hdr, hdrSt, why, showRule, next := m.guardRefuseWhy(gk)
		addWrapped(hdr, hdrSt)
		addWrapped(why, sFg)
		if showRule {
			addWrapped(guardRuleText, sFg)
		}
		body = append(body, strings.Repeat(" ", bw-2))
		addWrapped(next, sMuted)

	case gk.st == gkBlocked:
		why, next, _ := guardBlockedWhy(gk)
		addWrapped("Nothing stopped.", sErr)
		addWrapped(why, sFg)
		body = append(body, strings.Repeat(" ", bw-2))
		addWrapped(next, sMuted)

	case gk.st == gkAgent:
		addWrapped("Nothing to stop. The memory is in the agent itself, and Guard never stops an agent.", sFg)
		_, stopper := gk.be.(data.RunStopper)
		switch {
		case stopper:
			addWrapped("To end the run, press esc, then "+m.firstKey("run.stop")+" on the chat.", sMuted)
		case gk.be != nil && data.IsOwn(gk.be): // another machine's own chat: x can't reach it (R3.D r-guard-remote)
			n := machineName(gk.be)
			addWrapped("This chat runs on "+n+". To end the run, open tec-h on "+n+" and stop it there.", sMuted)
		default:
			addWrapped("To end the run, press w and stop it in T3.", sMuted)
		}
	}

	bh := min(h-2, len(body)+2)
	bx := (w - bw) / 2
	by := (h - bh) / 2
	return overlay(w, h, box(bw, bh, "Stop a process in "+gk.chatTitle, "", true, body), bx, by)
}
