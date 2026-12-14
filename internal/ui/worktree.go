package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ServiceWare20/tec-h/internal/data"
	"github.com/ServiceWare20/tec-h/internal/worktree"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Chats in git worktrees (DESIGN-worktrees.md): the branch line of a new chat, the header and row tags, and the
// remove box on Git › Branches.

// wtNew is the branch line of a new chat in a worktree.
type wtNew struct {
	in    textinput.Model
	focus bool   // the branch line has focus (scope typing/branch)
	err   string // a refused start's error; "" shows the help sentence
}

// wtBox is the remove box over Git › Branches.
type wtBox struct {
	be                    data.Backend
	path, branch, project string
	gone                  bool // the folder was missing when the box opened
	st                    int
	cur                   int // 0 the action, 1 Cancel
	changed               []string
	err                   string
}

const (
	wbConfirm = iota
	wbDirty
	wbRemoving
	wbFailed
)

// wtState is the Model's worktree state: the remove box and the flash shown in fg.
type wtState struct {
	box   *wtBox
	okGen int // statusGen of the "Removed worktree" flash
}

type wtRemovedMsg struct {
	box     *wtBox
	changed []string
	err     error
}

const wtRunning = "A chat is running in this worktree. Stop it first."

// ---- new chat in a worktree ----

func (m *Model) newWorktreeChat() (tea.Cmd, bool) {
	if p, be := m.newChatTarget(); p != nil && m.vw.key == label(be)+"|"+p.Path && m.vw.log.have && m.vw.lg.NotRepo {
		return m.flash(p.Title+" is not a git repository.", true), false
	}
	cmd, ok := m.newChat()
	if !ok {
		return cmd, ok
	}
	in := textinput.New()
	in.Prompt = ""
	in.KeyMap = m.km.Input
	in.Cursor.SetMode(cursor.CursorStatic)
	in.Cursor.Style = cursorStyle
	in.TextStyle = sFg
	in.SetValue(worktree.NewBranch())
	in.CursorEnd()
	m.chat.wt = &wtNew{in: in}
	m.focusBranch()
	return cmd, true
}

func (m *Model) focusBranch() {
	m.setFocus(pTranscript)
	m.chat.wt.focus = true
	m.chat.wt.in.Focus()
}

// startInWorktree is startChat for a new worktree chat; an empty branch never reaches the backend, where an own
// start would take it as "no worktree".
func (m *Model) startInWorktree(c *chat, text string, mc data.ModelChoice, opts []data.ModelOption) tea.Cmd {
	be, path, branch := c.be, c.project, strings.TrimSpace(c.wt.in.Value())
	c.wt.err = ""
	return func() tea.Msg {
		var res data.StartResult
		err := errors.New("this machine's tec-h cannot start a chat in a worktree")
		ws, ok := be.(data.WorktreeStarter)
		switch {
		case branch == "":
			err = fmt.Errorf("%q is not a valid branch name.", branch) //nolint:staticcheck // exact UI copy
		case ok:
			res, err = ws.StartInWorktree(context.Background(), path, text, mc, opts, branch)
		}
		return startMsg{c: c, text: text, id: res.ThreadID, note: res.Note, err: err}
	}
}

// wtRefused shows a refused start in the slot; a branch or folder name problem puts focus on the branch line.
func (m *Model) wtRefused(c *chat, msg string) {
	c.wt.err = msg
	if strings.HasPrefix(msg, "branch ") || strings.HasPrefix(msg, "folder ") || strings.HasSuffix(msg, " is not a valid branch name.") {
		m.focusBranch()
	}
}

// wtNext is the next step under a refused start's error, "" when the spec gives none.
func (m Model) wtNext(c *chat, msg string) string {
	switch {
	case strings.HasPrefix(msg, "branch ") || strings.HasPrefix(msg, "folder "):
		return "Type another name, then press enter."
	case strings.HasSuffix(msg, " is not a valid branch name."):
		return `Branch names can't have spaces, ".." or a leading "-".`
	case msg == "this machine's t3 cannot start a chat in a worktree":
		return "Update T3 on " + machineName(c.be) + ", or press esc, then n for a chat in the main checkout."
	case msg == "this machine's tec-h cannot start a chat in a worktree":
		return "Install the new tec-h on " + machineName(c.be) + ", or press esc, then n for a chat in the main checkout."
	case msg == "Not a git repository.":
		return c.title + " is not kept in git, so it has no branches. Press esc, then n for a normal chat."
	}
	return ""
}

// wtFolderText is the fixed "folder" field: who makes the folder and where.
func (m Model) wtFolderText(be data.Backend, n int) string {
	switch {
	case !data.IsOwn(be):
		return "chosen by T3, under ~/.t3/worktrees"
	case be.Machine().Remote:
		return "made by tec-h on " + machineName(be)
	}
	const pre = "made by tec-h, under "
	return pre + fish(homePath(worktree.Root(), m.o.Home), n-rlen(pre)) // fish keeps "worktrees", the last part
}

// wtNewLines are the field lines, a blank and the help-or-error slot of a new worktree chat (iw cells each).
func (m Model) wtNewLines(iw int) []string {
	c := m.chat
	b := c.wt.in.Value()
	bl := cols(iw, false, false, cw("branch", sMuted, 8), cs(b, sFg))
	if c.wt.focus {
		in := c.wt.in
		in.Width = max(1, iw-9)
		bl = sMuted.Render("branch  ") + fit(in.View(), iw-8)
	}
	out := []string{bl, cols(iw, false, false, cw("folder", sMuted, 8), cs(m.wtFolderText(c.be, iw-8), sMuted)), ""}
	para := func(t string, st lipgloss.Style) {
		for _, l := range wrap(t, iw) {
			out = append(out, cols(iw, false, false, ce(l, st)))
		}
	}
	prov, rest := m.newText()
	switch {
	case c.wt.err != "":
		para(c.wt.err, sErr)
		if n := m.wtNext(c, c.wt.err); n != "" {
			para(n, sMuted)
		}
	case c.wt.focus:
		para("Keep this name or type your own, then press enter to write the first message.", sMuted)
	default:
		para(fmt.Sprintf("Type the first message and press enter. It starts a chat on the new branch %s, cut from the current branch (or commit), in its own worktree, with %s · %s.", strings.TrimSpace(b), prov, rest), sMuted)
	}
	return out
}

// branchKeys is the key row on the branch line.
func (m Model) branchKeys() []hint {
	h := []hint{{"@branch.next", "use branch", 1}, {"@box.leave", "leave", 1}}
	if m.collapsed() {
		h = append(h, hint{"esc z", "sidebar", 1})
	}
	return append(h, hint{"@palette", "commands", 2}, hint{"esc ?", "help", 1}, hint{"@quit.force", "quit", 2})
}

// ---- header and row tags ----

// wtFill takes the branch and folder from the chats list when Show has none, and checks once per folder whether
// it still exists on this machine (at load, never per frame).
func (m *Model) wtFill(c *chat) {
	t := &c.state.Thread
	if t.Worktree == "" && m.loadedBE != nil && label(m.loadedBE) == label(c.be) {
		for _, x := range m.threads {
			if x.ID == t.ID {
				t.Branch, t.Worktree = x.Branch, x.Worktree
			}
		}
	}
	if t.Worktree == c.wtSeen {
		return
	}
	c.wtSeen, c.wtGone = t.Worktree, false
	if t.Worktree != "" && !c.be.Machine().Remote {
		_, err := os.Stat(t.Worktree)
		c.wtGone = err != nil
	}
}

// wtTag is the header field of a chat in a linked worktree; empty for any other chat. status is the run field's width.
func (m Model) wtTag(iw, status int) bfield {
	c := m.chat
	t := c.state.Thread
	if !c.have || t.Worktree == "" {
		return bfield{}
	}
	var segs []seg
	if t.Branch != "" {
		segs = []seg{{t: t.Branch, st: sFg}, {t: " · ", st: sMuted}}
	}
	if c.wtGone {
		return bfield{pr: 3, keep: true, segs: append(segs, seg{t: "worktree removed", st: sWarn})}
	}
	short := t.Branch
	if short == "" {
		short = filepath.Base(t.Worktree)
	}
	return bfield{pr: 3, keep: true, segs: append(segs, seg{t: filepath.Base(t.Worktree), st: sMuted}),
		short: []seg{{t: cutStart(short, max(8, iw-status-16)), st: sFg}}}
}

// wtRowTag is the Chats row column of a worktree chat: its branch (else folder), cut at the start.
func wtRowTag(t data.Thread, iw int) (cell, bool) {
	if t.Worktree == "" {
		return cell{}, false
	}
	text := t.Branch
	if text == "" {
		text = filepath.Base(t.Worktree)
	}
	n := 9
	if iw >= 34 {
		n = 13
	}
	n = min(rlen(text)+1, n)
	return cw(" "+cutStart(text, n-1), sMuted, n), true
}

// ---- remove from Git › Branches ----

// wtRemovable says whether D acts on the selected branch (the key hint shows only then).
func (m Model) wtRemovable() bool {
	b, ok := m.selBranch()
	return ok && b.Worktree != "" && !b.Head && m.loadedBE != nil && !m.loadedBE.Machine().Remote
}

func (m *Model) wtRemoveKey() (tea.Cmd, bool) {
	if m.focus != pView || m.tab() != "git" || m.gitSub() != "branches" || m.loadedBE == nil {
		return nil, false
	}
	b, ok := m.selBranch()
	if !ok {
		return nil, false
	}
	if x := m.wt.box; x != nil && x.st == wbRemoving { // one removal at a time; its result must still reach the status bar
		return m.flash("Still removing the worktree "+filepath.Base(x.path)+". The status bar says when it ends.", false), true
	}
	be := m.loadedBE
	switch {
	case b.Worktree == "":
		return m.flash("This branch has no worktree.", false), true
	case be.Machine().Remote:
		return m.flash("Remove it on "+machineName(be)+": open tec-h there.", false), true
	case b.Head:
		return m.flash("Can't remove the main checkout.", true), true
	}
	if _, ok := be.(data.WorktreeRemover); !ok {
		return m.flash("this machine's tec-h cannot remove a worktree", true), true
	}
	_, err := os.Stat(b.Worktree)
	m.wt.box = &wtBox{be: be, path: b.Worktree, branch: b.Name, project: m.loadedPath(), gone: err != nil}
	m.overlay = ovWorktree
	return nil, true
}

func (m *Model) wtBoxKey(k tea.KeyMsg) {
	x := m.wt.box
	if x == nil || x.st != wbConfirm && x.st != wbDirty {
		return
	}
	switch k.String() {
	case "up", "k":
		x.cur = 0
	case "down", "j":
		x.cur = 1
	}
}

func (m *Model) wtBoxEnter() tea.Cmd {
	x := m.wt.box
	if x == nil || x.st != wbConfirm && x.st != wbDirty {
		return nil
	}
	if x.cur == 1 {
		m.overlay, m.wt.box = ovNone, nil
		return nil
	}
	force := x.st == wbDirty
	x.st = wbRemoving
	rm, path := x.be.(data.WorktreeRemover), x.path
	return tea.Batch(func() tea.Msg {
		ch, err := rm.RemoveWorktree(context.Background(), path, force)
		return wtRemovedMsg{box: x, changed: ch, err: err}
	}, m.startSpin())
}

// wtClose is esc on the box: a removal under way goes on with the box hidden.
func (m *Model) wtClose() {
	m.overlay = ovNone
	if x := m.wt.box; x != nil && x.st != wbRemoving {
		m.wt.box = nil
	}
}

func (m *Model) onWtRemoved(r wtRemovedMsg) tea.Cmd {
	x := r.box
	if m.wt.box != x {
		return nil
	}
	shown := m.overlay == ovWorktree
	switch {
	case r.err == nil:
		m.wt.box = nil
		if shown {
			m.overlay = ovNone
		}
		cmd := m.flash(fmt.Sprintf("Removed worktree %s. Branch %s kept.", filepath.Base(x.path), x.branch), false)
		m.wt.okGen = m.statusGen
		if m.focus == pView && m.tab() == "git" {
			rc, _ := m.viewRefresh()
			cmd = tea.Batch(cmd, rc)
		}
		return cmd
	case errors.Is(r.err, worktree.ErrDirty):
		x.st, x.changed, x.cur = wbDirty, r.changed, 1 // Cancel first: a stray enter must not delete files
	default:
		x.st, x.err = wbFailed, oneLine(r.err.Error())
	}
	switch {
	case shown:
		return nil
	case x.st == wbFailed: // hidden: the status bar says how it ended
		m.wt.box = nil
		return m.flash("Couldn't remove the worktree: "+x.err, true)
	case m.overlay == ovNone: // hidden and dirty: the second confirm comes back
		m.overlay = ovWorktree
		m.statusMsg = "" // a "Still removing" flash is no longer true
		return nil
	}
	m.wt.box = nil // dirty under another box: D asks again from the start
	files := fmt.Sprintf("%d uncommitted or untracked files", len(x.changed))
	if len(x.changed) == 1 {
		files = "1 uncommitted or untracked file"
	}
	return m.flash(fmt.Sprintf("Worktree %s has %s. Press D again to choose.", filepath.Base(x.path), files), false)
}

// twoLines hard-wraps s at n cells on at most 2 lines; a longer one keeps "git worktree: " and the end.
func twoLines(s string, n int) []string {
	const pre = "git worktree: "
	if rlen(s) > 2*n {
		if rest, ok := strings.CutPrefix(s, pre); ok {
			s = pre + cutStart(rest, 2*n-rlen(pre))
		} else {
			s = cutStart(s, 2*n)
		}
	}
	r := []rune(s)
	if len(r) <= n {
		return []string{s}
	}
	return []string{string(r[:n]), string(r[n:])}
}

func (m Model) wtBoxBlock(w, h int) []string {
	x := m.wt.box
	if x == nil {
		return blankBlock(w, h)
	}
	bw := min(72, w-4)
	cwid := max(1, bw-4)
	var body []string
	add := func(l string) { body = append(body, inset(l, bw-2)) }
	blank := func() { body = append(body, strings.Repeat(" ", bw-2)) }
	para := func(t string, st lipgloss.Style) {
		for _, l := range wrap(t, cwid) {
			add(cols(cwid, false, false, ce(l, st)))
		}
	}
	choices := func(labels ...string) {
		for i, l := range labels {
			body = append(body, cols(bw-2, i == x.cur, true, sp(1), cs(l, sFg), sp(1)))
		}
	}
	b := x.branch
	add(cols(cwid, false, false, ce("branch ", sMuted), ce(cutStart(b, cwid-7), sFgB)))
	add(cols(cwid, false, false, ce(fish(homePath(x.path, m.o.Home), cwid), sMuted)))
	blank()
	switch x.st {
	case wbConfirm:
		if x.gone {
			para("The folder is already gone. Removing clears git's record of it. The branch "+b+" and its commits stay.", sFg)
		} else {
			para("Removes this folder from disk. The branch "+b+" and its commits stay.", sFg)
			para("If the folder has uncommitted or untracked files, you are asked again.", sMuted)
		}
		blank()
		choices("Remove the worktree", "Cancel")
	case wbDirty:
		n := len(x.changed)
		files := fmt.Sprintf("%d files", n)
		if n == 1 {
			files = "1 file"
		}
		para(files+" will be lost.", sErr)
		para("They are uncommitted or untracked, so no commit has them.", sFg)
		for _, p := range x.changed[:min(5, n)] {
			add(cols(cwid, false, false, sp(2), ce(cutStart(p, cwid-2), sFg)))
		}
		if n > 5 {
			add(cols(cwid, false, false, sp(2), ce(fmt.Sprintf("and %d more", n-5), sMuted)))
		}
		para("The branch "+b+" and its commits stay.", sMuted)
		blank()
		choices("Delete "+files+" and remove the worktree", "Cancel")
	case wbRemoving:
		dot := "●∙∙"
		if m.views.Motion {
			dot = m.spinnerLine()
		}
		add(cols(cwid, false, false, ce(dot+" ", sMuted), ce("Removing the worktree…", sMuted)))
		para("esc hides this box; the removal goes on and the status bar says how it ended.", sMuted)
	case wbFailed:
		e := x.err
		two := func(st lipgloss.Style) {
			for _, l := range twoLines(e, cwid) {
				add(cols(cwid, false, false, ce(l, st)))
			}
		}
		switch {
		case strings.HasPrefix(e, "Worktree is locked"):
			para(e, sErr)
			para("Nothing was removed. Unlock it with git worktree unlock, then try again.", sMuted)
		case e == wtRunning || e == "Can't remove the main checkout.":
			para(e, sErr)
			para("Nothing was removed.", sMuted)
		case strings.Contains(e, "is gone and its repository is unknown"):
			para("Couldn't remove the worktree.", sErr)
			two(sMuted)
			para("esc closes. Then run git worktree prune in "+homePath(x.project, m.o.Home)+" to clear it.", sFg)
		default:
			para("Couldn't remove the worktree.", sErr)
			two(sMuted)
			para("esc closes. Then press r to see what is left.", sFg)
		}
	}
	bh := min(h-2, len(body)+2)
	return overlay(w, h, box(bw, bh, cut("Remove worktree "+filepath.Base(x.path), bw-6), "", true, body), (w-bw)/2, (h-bh)/2)
}

func (m Model) wtBoxKeys() []hint {
	if x := m.wt.box; x != nil && (x.st == wbConfirm || x.st == wbDirty) {
		return []hint{{"j/k", "move", 1}, {"@open", "choose", 1}, {"@overlay.close", "cancel", 1}, {"@help", "help", 1}}
	}
	return []hint{{"@overlay.close", "close", 1}, {"@help", "help", 1}}
}
