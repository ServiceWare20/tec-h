package ui

// Fallback settings and consent (R2.D f-off … f-outside; plan F.1.4, Q-F1 "Agree once in settings", Q2).

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/accounts"
	"github.com/ServiceWare20/tec-h/internal/control"

	tea "github.com/charmbracelet/bubbletea"
)

// fbEdit is the settings box's own state: the "+ Add a step" list while it is open.
type fbEdit struct {
	adding  bool
	forChat bool // the list adds to this chat's override (Chats[<chat id>]), not the default steps
	cands   []control.Step
}

const (
	rowAdd       = 100
	rowChat      = 101
	rowAction    = 102
	rowChatClear = 103 // "Use the steps above": drop this chat's override
	rowCand      = 200 // + i: a step to add
)

// claudeModels are the Claude models a step offers: allowed ones only (never Fable, Opus 5.5 at most).
var claudeModels = []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}

// fbState is the settings box's state line: outside, changed, on or off.
func (m Model) fbState() string {
	s := m.ctl.snap
	for _, f := range s.health.ChangedOutside {
		if filepath.Base(strings.TrimSuffix(f, " changed outside tec-h")) == "fallback.json" {
			return "outside"
		}
	}
	switch c := s.cfg.Consent; {
	case c == nil:
		return "off"
	case c.CopyVersion != copyVersion:
		return "changed"
	}
	return "on"
}

// fallbackOpen opens Fallback settings (palette "Fallback", f in Kit).
func (m *Model) fallbackOpen() (tea.Cmd, bool) {
	m.openBox(&ctlBox{kind: "fallback", cur: 0})
	if len(m.ctl.snap.cfg.Steps) == 0 {
		m.ctl.box.cur = rowAdd
	}
	m.ctl.busy = false
	return tea.Batch(m.startCtlPoll(), fbCheck()), true
}

// fallbackCheck is `tec-h fallback check` (control's, the one source of step states); tests replace it.
var fallbackCheck = control.FallbackCheck

// fbCheckMsg is each step's state from the check, by "<account>|<model>": "signed in, model allowed",
// "not signed in" or "not allowed".
type fbCheckMsg map[string]string

// fbCheck runs the check off the UI goroutine (it runs each CLI's auth status) and reads its step lines.
func fbCheck() tea.Cmd {
	return func() tea.Msg {
		var b strings.Builder
		fallbackCheck(&b)
		out := fbCheckMsg{}
		for _, l := range strings.Split(b.String(), "\n") { // "✓ Step 1   claude, claude-opus-5-5: signed in, model allowed"
			_, rest, ok := strings.Cut(l, " Step ")
			if !ok || !(strings.HasPrefix(l, "✓") || strings.HasPrefix(l, "✕")) {
				continue
			}
			_, rest, _ = strings.Cut(strings.TrimSpace(rest), " ")
			head, state, _ := strings.Cut(strings.TrimSpace(rest), ": ")
			acct, model, _ := strings.Cut(head, ", ")
			out[acct+"|"+model] = state
		}
		return out
	}
}

// stepReady is a step's state line: the check's answer once it is in, else the static half (model allowed,
// account known).
func (m Model) stepReady(s control.Step) (string, bool) {
	state := m.ctl.check[s.Account+"|"+s.Model]
	switch {
	case !control.AllowedModel(control.Provider(s.Account), s.Model) || state == "not allowed":
		return "not allowed: tec-h never uses Fable or a Claude model above opus-5-5", false
	case !m.ctl.snap.known[s.Account] || state == "not signed in":
		return "not signed in: run tec-h setup", false
	}
	return "ready", true
}

// knownAccounts are the account ids a step can name: claude, codex and every account in accounts.json.
func knownAccounts() ([]string, map[string]bool) {
	ids := []string{"claude", "codex"}
	if as, err := accounts.Load(); err == nil {
		for _, a := range as {
			if a.Label != accounts.Default {
				ids = append(ids, a.Provider+":"+a.Label)
			}
		}
	}
	known := map[string]bool{}
	for _, id := range ids {
		known[id] = true
	}
	return ids, known
}

func (m Model) fbSpec(cw int) boxSpec {
	s, b := m.ctl.snap, m.ctl.box
	var L []bline
	switch m.fbState() {
	case "outside":
		t := s.cfgAt // an older serve: the outside write is the file's last change
		for f, when := range s.health.OutsideAt {
			if filepath.Base(f) == "fallback.json" {
				t = when
			}
		}
		at := ""
		if !t.IsZero() {
			at = " at " + t.In(m.o.Now().Location()).Format("15:04")
		}
		L = append(L, txt("✕ fallback.json changed outside tec-h"+at+". Fallback is off until you confirm again.", sErr))
	case "changed":
		L = append(L, txt("◆ The Fallback text changed in this version of tec-h. Fallback is off until you read it and agree again.", sWarn))
	case "on":
		at := s.cfg.Consent.At.In(m.o.Now().Location()).Format("2 Jan, 15:04")
		L = append(L, bline{segs: []seg{{t: "✓ ", st: sOk}, {t: "Fallback is on.", st: sFg}, {t: " You agreed on " + at + ".", st: sMuted}}, row: -1})
	default:
		L = append(L, bline{segs: []seg{{t: "○ ", st: sMuted}, {t: "Fallback is off.", st: sFg}, {t: " Nothing moves until you agree.", st: sMuted}}, row: -1})
	}
	if s.cfgErr != "" {
		L = append(L, txt("Couldn't read fallback.json: "+s.cfgErr, sErr))
	}
	L = append(L, txt("When a chat hits its usage limit, tec-h moves it to the next step that is not limited. It does not move back when that limit resets.", sMuted), blank(),
		bline{segs: []seg{{t: "Steps, in order", st: sFgB}}, row: -1})
	for i, st := range s.cfg.Steps {
		why, ok := m.stepReady(st)
		mark, tok := "✓ ", sOk
		if !ok {
			mark, tok = "◆ ", sWarn
		}
		L = append(L, row(i, seg{t: strconv.Itoa(i+1) + "  ", st: sMuted}, seg{t: padR(st.Account, 14), st: sFg},
			seg{t: padR(shortModel(st.Model), 12), st: sFg}, seg{t: cut(mark+why, max(1, cw-30)), st: tok}))
	}
	if len(s.cfg.Steps) == 0 {
		L = append(L, txt("No steps yet.", sFg), txt("A chat that hits its limit waits for the reset until there is a step to move to.", sMuted), txt("Choose + Add a step.", sFg))
	}
	cands := func() {
		for i, c := range b.fb.cands {
			L = append(L, row(rowCand+i, seg{t: "    " + padR(c.Account, 14), st: sFg}, seg{t: shortModel(c.Model), st: sFg}))
		}
	}
	L = append(L, row(rowAdd, seg{t: "+ Add a step", st: sFg}))
	if b.fb.adding && !b.fb.forChat {
		cands()
	}
	L = append(L, blank(), bline{segs: []seg{{t: "This chat", st: sFgB}}, row: -1})
	if m.chat != nil && m.chat.id != "" {
		uses := "uses the steps above"
		o, own := s.cfg.Chats[m.chat.id]
		if own {
			var p []string
			for _, st := range o {
				p = append(p, st.Account+" · "+shortModel(st.Model))
			}
			uses = strings.Join(p, ", ")
		}
		L = append(L, row(rowChat, seg{t: cut(m.chatTitle(), 40) + ": ", st: sFg}, seg{t: uses, st: sMuted}))
		if b.fb.adding && b.fb.forChat {
			cands()
			if own {
				L = append(L, row(rowChatClear, seg{t: "    Use the steps above", st: sFg}))
			}
		}
	} else {
		L = append(L, txt("No chat is open.", sMuted))
	}
	act := map[string]string{"on": "Turn Fallback off", "off": "Turn Fallback on…", "changed": "Read it and agree again…", "outside": "Read it and agree again…"}[m.fbState()]
	L = append(L, blank(), row(rowAction, seg{t: act, st: sFg}))
	return boxSpec{title: "Fallback", w: 76, lines: L, keys: []hint{{"j/k", "move", 1}, {"@open", "choose", 1}, {"J/K", "reorder", 2}, {"x", "remove", 2}, {"@overlay.close", "close", 1}, {"@help", "help", 1}}}
}

// saveFallback rewrites fallback.json through UpdateWatch, so W.5 keeps tec-h's own write as the baseline
// (HANDOFF R2.W.F1: never SaveFallback or a plain write). fn edits the file as it is on disk now. Every save but
// the consent screen's Agree drops consent when watch.json says the file changed outside tec-h, so saving the
// outside bytes as tec-h's baseline never turns Fallback back on (F.1.4: only the consent screen does).
func saveFallback(fn func(*control.FallbackConfig), ok string) tea.Cmd {
	agree := strings.HasPrefix(ok, "Fallback is on")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		p, err := control.FallbackPath()
		if err == nil {
			err = control.UpdateWatch(ctx, func(w *control.Watch) error {
				out, err := control.Outside([]string{p}, w.Baseline, w.Pending)
				if err != nil {
					return err
				}
				c, err := control.LoadFallback(p)
				if err != nil {
					return err
				}
				fn(&c)
				if len(out) > 0 && !agree { // changed outside tec-h: only the consent screen's Agree turns Fallback on (F.1.4)
					c.Consent = nil
				}
				b, err := json.MarshalIndent(c, "", "  ")
				if err != nil {
					return err
				}
				return w.Save(p, append(b, '\n'))
			})
		}
		if err == control.ErrWatchBusy {
			err = errBusy
		}
		if err != nil {
			err = prefixErr("Couldn't save: fallback.json: ", err)
		}
		kind := "fallback"
		if agree {
			kind = "consent"
		}
		return ctlSaveMsg{kind: kind, err: err, ok: ok}
	}
}

type textErr string

func (e textErr) Error() string { return string(e) }

const errBusy = textErr("tec-h serve did not answer within 5 s")

func prefixErr(p string, err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) { // the file is named in p; the temp file's path is noise (R2.D f-save-err)
		err = pe.Err
	}
	t := err.Error()
	if !strings.HasSuffix(t, ".") {
		t += "."
	}
	return textErr(p + t)
}

func (m *Model) fbEnter() tea.Cmd {
	b := m.ctl.box
	switch cur := b.cur; {
	case cur == rowAdd || cur == rowChat && m.chat != nil && m.chat.id != "":
		forChat := cur == rowChat
		b.fb.adding = !(b.fb.adding && b.fb.forChat == forChat)
		b.fb.forChat, b.fb.cands = forChat, nil
		for _, a := range m.ctl.snap.accts {
			if control.Provider(a) == "codex" {
				b.fb.cands = append(b.fb.cands, control.Step{Account: a, Model: "default"})
				continue
			}
			for _, md := range claudeModels {
				b.fb.cands = append(b.fb.cands, control.Step{Account: a, Model: md})
			}
		}
	case cur >= rowCand && cur-rowCand < len(b.fb.cands):
		st := b.fb.cands[cur-rowCand]
		what := st.Account + " · " + shortModel(st.Model)
		if b.fb.forChat { // per-chat override (F.1.2), keyed like F and R2.T: own chat id or T3 thread id
			id := m.chat.id
			b.fb.adding, b.cur = false, rowChat
			return saveFallback(func(c *control.FallbackConfig) {
				if c.Chats == nil {
					c.Chats = map[string][]control.Step{}
				}
				c.Chats[id] = append(c.Chats[id], st)
			}, "This chat: step added: "+what)
		}
		b.fb.adding, b.cur = false, rowAdd
		return saveFallback(func(c *control.FallbackConfig) { c.Steps = append(c.Steps, st) }, "Step added: "+what)
	case cur == rowChatClear:
		id := m.chat.id
		b.fb.adding, b.cur = false, rowChat
		return saveFallback(func(c *control.FallbackConfig) { delete(c.Chats, id) }, "This chat uses the steps above")
	case cur == rowAction:
		if m.fbState() == "on" {
			return saveFallback(func(c *control.FallbackConfig) { c.Consent = nil }, "Fallback is off")
		}
		m.ctl.box = &ctlBox{kind: "consent", cur: -1}
		m.consentCursor()
	}
	return nil
}

// fbReorder moves the step under the cursor d places (J/K).
func (m *Model) fbReorder(d int) tea.Cmd {
	b := m.ctl.box
	i, n := b.cur, len(m.ctl.snap.cfg.Steps)
	if i < 0 || i >= n || i+d < 0 || i+d >= n {
		return nil
	}
	b.cur = i + d
	return saveFallback(func(c *control.FallbackConfig) {
		if i < len(c.Steps) && i+d < len(c.Steps) {
			c.Steps[i], c.Steps[i+d] = c.Steps[i+d], c.Steps[i]
		}
	}, "Steps saved")
}

// fbRemove removes the step under the cursor (x).
func (m *Model) fbRemove() tea.Cmd {
	i := m.ctl.box.cur
	if i < 0 || i >= len(m.ctl.snap.cfg.Steps) {
		return nil
	}
	want := m.ctl.snap.cfg.Steps[i]
	return saveFallback(func(c *control.FallbackConfig) {
		if i < len(c.Steps) && c.Steps[i] == want {
			c.Steps = append(c.Steps[:i:i], c.Steps[i+1:]...)
		}
	}, "Step removed")
}

// ---- consent ----

func (m Model) consentSpec() boxSpec {
	changed := m.fbState() == "changed"
	var L []bline
	if changed {
		c := m.ctl.snap.cfg.Consent
		head := "◆ This text changed since you agreed on " + c.At.In(m.o.Now().Location()).Format("2 Jan") + " (text " + c.CopyVersion + ", now text " + copyVersion + "). Fallback is off until you agree again."
		if len(c.Text) == 0 { // agreed before tec-h kept the text: only its hash is known
			L = append(L, txt(head, sWarn), blank())
		} else { // the changed lines, as the rules diff draws them (Q5)
			L = append(L, txt(head+" What changed:", sWarn))
			for _, x := range lineDiff(c.Text, consentLines) {
				if x[0] == "+" {
					L = append(L, txt("+ "+x[1], sOk))
				} else if x[0] == "-" {
					L = append(L, txt("- "+x[1], sErr))
				}
			}
			L = append(L, blank())
		}
	}
	c := consentLines
	L = append(L, bline{segs: []seg{{t: "What Fallback does", st: sFgB}}, row: -1},
		txt(c[0], sFg), txt(c[1], sMuted), txt(c[2], sFg), txt(c[3], sMuted), txt(c[4], sMuted), blank(),
		bline{segs: []seg{{t: "The risk, in the providers' words", st: sFgB}}, row: -1},
		txt(c[5], sMuted), txt(c[6], sMuted), txt(c[7], sMuted), txt(c[8], sFg),
		bline{segs: []seg{{t: c[9], st: sFgB}}, row: -1}, bline{segs: []seg{{t: c[10], st: sFgB}}, row: -1}, bline{segs: []seg{{t: c[11], st: sFgB}}, row: -1}, blank(),
		txt(c[12], sMuted), blank(), row(0, seg{t: "Agree and turn Fallback on", st: sFg}), row(1, seg{t: "Not now", st: sFg}))
	title := "Turn on Fallback"
	if changed {
		title = "Fallback text changed"
	}
	keys := []hint{{"j/k", "move", 1}, {"@open", "choose", 1}, {"@overlay.close", "not now", 1}, {"@help", "help", 1}}
	if m.ctl.box.cur < 0 {
		keys = []hint{{"j/k", "scroll", 1}, {"@open", "next page", 1}, {"@overlay.close", "not now", 1}, {"@help", "help", 1}}
	}
	return boxSpec{title: title, w: 84, lines: L, keys: keys}
}

// consentCursor puts the cursor on the first row once both rows are in view, and never before: nobody agrees
// without passing every line (R2.D f-consent).
func (m *Model) consentCursor() {
	b := m.ctl.box
	if b == nil || b.kind != "consent" {
		return
	}
	_, shown := m.rowsShown()
	if len(shown) == 2 {
		if b.cur < 0 {
			b.cur = 0
		}
		return
	}
	b.cur = -1
}

func (m *Model) consentEnter() tea.Cmd {
	b := m.ctl.box
	switch b.cur {
	case -1: // enter pages down until the rows are in view
		_, _, _, top, room := m.boxGeom(m.w, m.bodyH())
		b.top = top + room
		m.consentCursor()
	case 0:
		at := m.o.Now()
		text := append([]string(nil), consentLines...) // kept so a later text change can say what changed
		return saveFallback(func(c *control.FallbackConfig) {
			c.Consent = &control.Consent{At: at, CopyVersion: copyVersion, Text: text}
		}, "Fallback is on")
	case 1:
		m.closeBox()
	}
	return nil
}
