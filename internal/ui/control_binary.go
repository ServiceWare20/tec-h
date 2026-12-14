package ui

// The binary-change confirm (R2.D g-binary, plan §R2.U): serve's health.extras.control carries `binary` (the
// info line) and `confirm_binary` (it changed while a chat had a turn running). The answer is kept in this run,
// like the other History rows; serve has no op to clear confirm_binary.

import (
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// exePath is this binary, the one serve hashes (serve runs this binary too).
var exePath = func() string { e, _ := os.Executable(); return e }()

type binChange struct {
	at       time.Time
	was, now string
}

// parseBinary reads serve's line "<RFC3339> tec-h binary changed: <hash> → <hash>".
func parseBinary(s string) (binChange, bool) {
	ts, rest, ok := strings.Cut(s, " tec-h binary changed: ")
	was, now, ok2 := strings.Cut(rest, " → ")
	at, err := time.Parse(time.RFC3339, ts)
	if !ok || !ok2 || err != nil {
		return binChange{}, false
	}
	return binChange{at, was, now}, true
}

// onBinary adds the History info line once per change and opens the confirm when a run was open.
func (m *Model) onBinary() {
	h := m.ctl.snap.health
	bc, ok := parseBinary(h.Binary)
	if !ok {
		return
	}
	if !m.ctl.seen["bin:"+h.Binary] {
		m.ctl.seen["bin:"+h.Binary] = true
		m.ctl.hist = append(m.ctl.hist, histRow{at: bc.at, kind: "tec-h", what: "binary changed (" + short8(bc.was) + " → " + short8(bc.now) + ")", st: sMuted})
	}
	// never while the owner types (the next poll outside typing opens it), and with no row chosen, so no key
	// pressed before the box is drawn can answer it
	if h.ConfirmBinary && !m.ctl.seen["binask:"+h.Binary] && m.overlay == ovNone && m.scope().Mode != "typing" {
		m.ctl.seen["binask:"+h.Binary] = true
		m.openBox(&ctlBox{kind: "binary", cur: -1})
	}
}

// binAlarm is kept until the owner says the change was theirs.
func (m Model) binAlarm() bool {
	h := m.ctl.snap.health
	return h.ConfirmBinary && h.Binary != "" && m.ctl.binAck != h.Binary
}

func (m Model) binSpec() boxSpec {
	bc, _ := parseBinary(m.ctl.snap.health.Binary)
	at := bc.at.In(m.o.Now().Location()).Format("15:04")
	who := "a chat" // an older serve names no chat
	if ids := m.ctl.snap.health.ConfirmChats; len(ids) > 0 {
		var ts []string
		for _, id := range ids {
			ts = append(ts, m.chatTitleByID(id))
		}
		who = strings.Join(ts, ", ")
	}
	L := []bline{
		txt(homePath(exePath, m.o.Home)+" changed at "+at+" while "+who+" had a turn running.", sFg),
		txt("was "+short8(bc.was)+"   now "+short8(bc.now), sFg),
		txt("An update or a rebuild does this. If it was not you, something replaced the program that checks Guard rules.", sMuted),
		blank(),
		row(0, seg{t: "Yes, I updated or rebuilt it", st: sFg}),
		row(1, seg{t: "No: keep the alarm", st: sFg}),
		blank(),
		txt("Either way it stays in Kit › History.", sMuted),
	}
	return boxSpec{title: "tec-h changed while a chat was running: was this you?", w: 76, lines: L,
		keys: []hint{{"j/k", "move", 1}, {"@open", "choose", 1}, {"@overlay.close", "not now", 1}, {"@help", "help", 1}}}
}

func (m *Model) binEnter() tea.Cmd {
	if m.ctl.box.cur < 0 { // nothing chosen yet: j/k picks a row
		return nil
	}
	if m.ctl.box.cur == 0 {
		m.ctl.binAck = m.ctl.snap.health.Binary
		m.ctl.hist = append(m.ctl.hist, histRow{at: m.o.Now(), kind: "tec-h", what: "You said you updated or rebuilt tec-h", st: sMuted})
	}
	m.closeBox()
	return nil
}
