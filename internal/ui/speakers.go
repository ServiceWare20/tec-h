package ui

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/lipgloss"
)

// Speaker tokens, DESIGN.md §2 (S3, owner Q8 A): truecolor and xterm-256 on each ground; ANSI falls back from the 256 value.
func spk(dark, dark256, light, light256 string) lipgloss.CompleteAdaptiveColor {
	return lipgloss.CompleteAdaptiveColor{
		Dark:  lipgloss.CompleteColor{TrueColor: dark, ANSI256: dark256, ANSI: dark256},
		Light: lipgloss.CompleteColor{TrueColor: light, ANSI256: light256, ANSI: light256},
	}
}

var (
	cSpkYou    = spk("#5c8efe", "105", "#346bf1", "27")
	cSpkClaude = spk("#da7858", "173", "#b8593a", "130")
	cSpkCodex  = spk("#f5f5f5", "255", "#18181b", "234")
	cSpkAnti   = spk("#9786dd", "140", "#7a68bd", "97")
	cSpkPi     = spk("#4fa18c", "72", "#2d826e", "23")
	cSpkParent = spk("#eb6efe", "207", "#bb36cf", "128")
	cSpkOther  = spk("#0dd1ec", "45", "#0a8091", "24")

	speakerTokens = map[string]lipgloss.CompleteAdaptiveColor{
		"speaker.you": cSpkYou, "speaker.claude": cSpkClaude, "speaker.codex": cSpkCodex, "speaker.antigravity": cSpkAnti,
		"speaker.pi": cSpkPi, "speaker.parent": cSpkParent, "speaker.other": cSpkOther,
	}
)

// driverColor is the assistant's token by its provider driver; a driver T3 gives no colour is drawn like Codex.
func driverColor(d string) lipgloss.TerminalColor {
	switch d {
	case "claudeAgent":
		return cSpkClaude
	case "antigravity":
		return cSpkAnti
	case "pi":
		return cSpkPi
	}
	return cSpkCodex
}

var toolTags = []string{"<task-notification>", "<local-command-stdout>", "<bash-stdout>", "<environment_context>"}

func isCommand(s string) bool {
	return strings.HasPrefix(s, "<command-name>") || strings.HasPrefix(s, "<command-message>")
}

// speaker is a message's label and token from the sender table (plan S3); the first matching row wins.
// A message without By comes from an older remote tec-h: never a guessed "you".
func speaker(m data.Message, st data.ThreadState) (string, lipgloss.TerminalColor) {
	if m.Role == "assistant" && (m.By == "" || m.By == "agent" && (m.Source == "provider" || m.Source == "server")) {
		if st.AssistantLabel != "" && m.By != "" {
			return st.AssistantLabel, driverColor(m.Driver)
		}
		return st.Thread.Provider, driverColor(m.Driver)
	}
	or := func(label, none string) string {
		if label == "" {
			return none
		}
		return label
	}
	if m.Role != "user" {
		return "unknown sender", cSpkOther
	}
	switch m.By {
	case "user":
		switch m.Source {
		case "web":
			return "you", cSpkYou
		case "mobile":
			return "you · phone", cSpkYou
		case "server":
			switch t := m.Text; {
			case isCommand(t):
				return "you · command", cSpkYou
			case strings.HasPrefix(t, "<bash-input>"):
				return "you · shell", cSpkYou
			case strings.HasPrefix(t, "[Request interrupted by user"):
				return "interrupted by you", cMuted
			}
			for _, tag := range toolTags {
				if strings.HasPrefix(m.Text, tag) {
					return "tool output", cMuted
				}
			}
			return "you", cSpkYou
		}
	case "agent":
		switch src := m.Source; {
		case m.Kind == "result":
			return "result from " + or(m.SenderLabel, "a sub-agent"), cSpkParent
		case m.Kind == "notification":
			return "T3 notice", cMuted
		case m.Kind == "completion" && src == "server":
			return "result from " + or(m.SenderLabel, "a sub-agent"), cSpkParent
		case m.Kind == "scheduled" && src == "mcp":
			return "scheduled task", cMuted
		case m.Kind == "workflow" && src == "provider":
			return "workflow · " + or(m.SenderLabel, "unknown sender"), cSpkParent
		case m.Sender != "" && (src == "provider" || src == "mcp"), src == "provider":
			if m.SenderLabel == "" {
				return "unknown sender", cSpkOther
			}
			return m.SenderLabel, cSpkParent
		case src == "server":
			return "T3", cMuted
		case src == "mcp" && m.ByT3c:
			return "you", cSpkYou
		case src == "mcp":
			return "via T3 CLI", cSpkOther
		}
	}
	return "unknown sender", cSpkOther
}

var (
	cmdName = regexp.MustCompile(`<command-name>([^<]*)</command-name>`)
	cmdMsg  = regexp.MustCompile(`<command-message>([^<]*)</command-message>`)
	cmdArgs = regexp.MustCompile(`<command-args>([^<]*)</command-args>`)
	bashIn  = regexp.MustCompile(`(?s)<bash-input>(.*?)</bash-input>`)
)

// speakerBody is the text drawn under the rule: a slash command (5a) and a shell line (5b) without their tags;
// false for "interrupted by you" (5c), whose rule says it all.
func speakerBody(m data.Message) (string, bool) {
	if m.Role != "user" || m.By != "user" || m.Source != "server" {
		return m.Text, true
	}
	t := m.Text
	switch {
	case isCommand(t):
		name := ""
		if s := cmdName.FindStringSubmatch(t); s != nil {
			name = s[1]
		} else if s := cmdMsg.FindStringSubmatch(t); s != nil {
			name = "/" + s[1]
		}
		if s := cmdArgs.FindStringSubmatch(t); s != nil && strings.TrimSpace(s[1]) != "" {
			name += " " + strings.TrimSpace(s[1])
		}
		return name, true
	case strings.HasPrefix(t, "<bash-input>"):
		if s := bashIn.FindStringSubmatch(t); s != nil {
			return strings.TrimSpace(s[1]), true
		}
	case strings.HasPrefix(t, "[Request interrupted by user"):
		return "", false
	}
	return t, true
}

// whenText is a rule's time: 15:04 today, Jan 2 15:04 on another day, local; "" when the message has none.
func whenText(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	at, now = at.Local(), now.Local()
	if y, mo, d := at.Date(); y == now.Year() && mo == now.Month() && d == now.Day() {
		return at.Format("15:04")
	}
	return at.Format("Jan 2 15:04")
}

// ruleLines is a message's boundary (DESIGN §7.24, direction B): "── " and the name in the speaker token, " · " and the time
// in muted, then ─ in border to w. A label that does not fit wraps under itself at indent 3; the time and at least
// 2 ─ always end the last line. Every line is exactly w cells.
func ruleLines(label string, c lipgloss.TerminalColor, when string, w int) []string {
	mark := lipgloss.NewStyle().Foreground(c)
	ls := wrapSegs([]seg{{t: "── ", st: mark}, {t: oneLine(label), st: mark.Bold(true)}}, w, 3)
	tail, tw := []seg{{t: " "}}, 3
	if when != "" {
		tail, tw = []seg{{t: " · " + when + " ", st: sMuted}}, rlen(when)+6
	}
	if rlen(ls[len(ls)-1])+tw > w {
		ls = append(ls, "   ")
	}
	last := len(ls) - 1
	used := rlen(ls[last]) + tw - 2
	tail = append(tail, seg{t: strings.Repeat("─", max(0, w-used)), st: sBorder})
	for _, s := range tail {
		ls[last] += s.st.Render(s.t)
	}
	for i := range ls[:last] {
		ls[i] = padR(ls[i], w)
	}
	return ls
}

// mkPos is where a marker sits in the built transcript.
type mkPos struct {
	key      string
	start, n int
	mk       data.Marker
}

func markerKey(k data.Marker) string {
	return fmt.Sprint(k.Kind, " ", k.ThreadID, " ", k.At.UnixNano())
}

// markerLines draws an agent start or a run end (§7.24), wrapped with a hang of 2.
func markerLines(k data.Marker, w int) []string {
	g, word, st := agentStatus(k.Status)
	segs := []seg{{t: "▸ run ended after " + workDur(k.Duration) + " · ", st: sMuted}, {t: g + " " + word, st: st}}
	if k.Kind == "agent" {
		segs = []seg{{t: "▸ ", st: lipgloss.NewStyle().Foreground(cSpkParent)}, {t: firstNonEmpty(k.Label, k.Title), st: sFgB},
			{t: " started · " + k.Provider + " · " + shortModel(k.Model) + " · ", st: sMuted}, {t: g + " " + word, st: st}}
	} else if k.Reason != "" {
		segs = append(segs, seg{t: " · " + k.Reason, st: sFg})
	}
	return wrapSegs(segs, w, 2)
}

// shown is every loaded message, oldest first, and their markers by time; a window marker replaces its older copy (live state).
func (c *chat) shown() ([]data.Message, []data.Marker) {
	msgs := append(append([]data.Message(nil), c.older...), c.state.Messages...)
	at := map[string]int{}
	var mks []data.Marker
	for _, k := range append(append([]data.Marker(nil), c.olderMk...), c.state.Markers...) {
		if i, ok := at[markerKey(k)]; ok {
			mks[i] = k
			continue
		}
		at[markerKey(k)] = len(mks)
		mks = append(mks, k)
	}
	sort.SliceStable(mks, func(i, j int) bool { return mks[i].At.Before(mks[j].At) })
	return msgs, mks
}

// oldFormat: every message lacks its sender fields, as an older remote tec-h's show sends them.
func (c *chat) oldFormat() bool {
	for _, x := range c.state.Messages {
		if x.By != "" {
			return false
		}
	}
	return len(c.state.Messages) > 0 && c.be != nil && c.be.Machine().Remote
}

// atStart: the first loaded message is the chat's first.
func (c *chat) atStart() bool {
	return c.olderSt == olderStart || c.olderSt == olderIdle && len(c.older) == 0 && len(c.state.Messages) < data.ShowWindow
}

// olderTop is the transcript's first lines: loading, start of chat, a failed load or the older-tec-h note (§7.24).
func (m Model) olderTop(iw int) []string {
	c := m.chat
	var ps [][2]interface{}
	switch {
	case c.olderSt == olderOld || c.oldFormat():
		ps = [][2]interface{}{{machineName(c.be) + " runs an older tec-h, so senders, times and earlier messages are not shown. Install the new one there.", sFg}}
	case c.olderSt == olderLoading:
		ps = [][2]interface{}{{m.spinnerLine() + " Loading earlier messages…", sMuted}}
	case c.olderSt == olderFailed:
		ps = [][2]interface{}{{"Could not load earlier messages.", sErr}, {machineName(c.be) + " answered: " + c.olderErr, sMuted}, {"Scroll up or press g to try again.", sFg}}
	case c.atStart() && c.have:
		ps = [][2]interface{}{{"Start of chat", sMuted}}
	}
	var out []string
	for _, p := range ps {
		for _, l := range wrapSegs([]seg{{t: p[0].(string), st: p[1].(lipgloss.Style)}}, iw, 0) {
			out = append(out, padR(l, iw))
		}
	}
	return out
}
