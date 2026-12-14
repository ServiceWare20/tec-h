package ui

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// R3.U: tec-h's own chats (plan-r20-r3 §R3.U; texts word for word from the R3.D copy Artifact, "Own-runner lines in the app").

const ownScratch = "/Users/x/.t3/scratch"

// ownMac is this Mac's own entry: a RunStopper, chats with no T3 in their titles, chat t1 shown as th.
func ownMac(th data.Thread) *fakeBE {
	f := mac()
	f.mc.Backend, f.stopper = data.BackendOwn, true
	f.threads[ownScratch][0].Title = "Add retry to the invoice sync"
	th.ID, th.Title, th.Model = "t1", "Add retry to the invoice sync", "claude-opus-5-5"
	if th.Provider == "" {
		th.Provider = "claude"
	}
	f.threads[ownScratch][0].Status = th.Status
	base := f.show
	f.show = func(id string, n int) (data.ThreadState, error) {
		st, err := base(id, n)
		if id == "t1" {
			st.Thread = th
			st.Messages = ownShaped(st.Messages, th.Provider)
		}
		return st, err
	}
	return f
}

// ownShaped makes messages as data/own.go sends them (r3-qf-data2 4bd7cd5): the user's text By "user"/Source "web"
// with no driver; a reply By "agent"/Source "provider" with the provider's driver ("claude" → "claudeAgent").
func ownShaped(ms []data.Message, provider string) []data.Message {
	p, _, _ := strings.Cut(provider, ":")
	if p == "claude" {
		p = "claudeAgent"
	}
	out := make([]data.Message, len(ms))
	for i, m := range ms {
		m.By, m.Source, m.Driver = "agent", "provider", p
		if m.Role == "user" {
			m.By, m.Source, m.Driver = "user", "web", ""
		}
		out[i] = m
	}
	return out
}

// remoteOwn makes f another machine's own entry: own text, but no RunStopper.
func remoteOwn(f *fakeBE) *fakeBE {
	f.mc.Label, f.mc.Remote, f.stopper = "devbox", true, false
	return f
}

// hasWords: the words of s in order, across wrapped lines and panel borders (the Artifact's rxw).
func hasWords(view, s string) bool {
	ws := strings.Fields(s)
	for i, w := range ws {
		ws[i] = regexp.QuoteMeta(w)
	}
	return regexp.MustCompile(strings.Join(ws, `[\s│]+`)).MatchString(view)
}

// mustWords checks the words with the sidebar hidden, so no sidebar text falls between two pane lines.
func (h *harness) mustWords(s string) {
	h.t.Helper()
	if h.m.collapsed() {
		h.mustWordsAsShown(s)
		return
	}
	h.press("z")
	defer h.press("z")
	h.mustWordsAsShown(s)
}

// mustSideWords checks the words in the sidebar's columns alone.
func (h *harness) mustSideWords(s string) {
	h.t.Helper()
	ls := h.lines()
	n := strings.IndexRune(ls[0], '╮')
	n = len([]rune(ls[0][:n])) + 1
	var side []string
	for _, l := range ls {
		if r := []rune(l); len(r) >= n {
			side = append(side, string(r[:n]))
		}
	}
	if !hasWords(strings.Join(side, "\n"), s) {
		h.t.Fatalf("sidebar lacks %q:\n%s", s, h.view())
	}
}

func (h *harness) mustWordsAsShown(s string) {
	h.t.Helper()
	if !hasWords(h.view(), s) {
		h.t.Fatalf("view lacks %q:\n%s", s, h.view())
	}
}

func (h *harness) keyRow() string { ls := h.lines(); return ls[len(ls)-1] }

// openOwn opens chat t1 with view.live and view.motion off (the notice comes from Thread.End alone, r8 #1).
func openOwn(t *testing.T, w, ht int, f *fakeBE) *harness {
	h := newHarness(t, w, ht, Options{}, f)
	if h.m.views.Motion {
		h.press("N")
	}
	h.openChat("t1")
	return h
}

func TestOwnRunNotices(t *testing.T) {
	cases := []struct {
		name string
		th   data.Thread
		want []string
	}{
		{"own-dead-code", data.Thread{Status: "failed", End: data.RunEnd{Reason: "child_exit", ExitCode: 1, LastStderr: "API Error: 500 Internal server error"}},
			[]string{"✕ claude stopped before finishing this run.", "It exited with code 1. Its last line: API Error: 500 Internal server error", "Send a message to try again."}},
		{"own-dead-kill", data.Thread{Status: "failed", End: data.RunEnd{Reason: "child_exit", ExitCode: -1, Signal: "KILL", LastStderr: "fatal: out of memory"}},
			[]string{"✕ claude stopped before finishing this run.", "It was stopped by signal KILL. Its last line: fatal: out of memory", "Send a message to try again."}},
		{"own-error-text", data.Thread{Status: "failed", End: data.RunEnd{Reason: "error", LastStderr: "Not logged in · Please run /login\n"}},
			[]string{"✕ This run failed.", "Not logged in · Please run /login", "Send a message to try again."}},
		{"own-restart", data.Thread{Status: "interrupted", End: data.RunEnd{Reason: "restart"}},
			[]string{"∥ This run stopped when tec-h's runner restarted. Send a message to continue."}},
		{"own-noresume", data.Thread{Status: "interrupted", Provider: "opencode", End: data.RunEnd{Reason: "no_resume"}},
			[]string{"∥ This run stopped when tec-h's runner restarted, and opencode can't pick a chat up again. The messages above stay here; your next message starts a new opencode session without them."}},
		{"own-user", data.Thread{Status: "interrupted", End: data.RunEnd{Reason: "user"}},
			[]string{"∥ This run was stopped before it finished. Send a message to continue."}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := openOwn(t, 80, 24, ownMac(c.th))
			for _, w := range c.want {
				h.mustWords(w)
			}
			h.mustNot("Press w")
			golden(t, c.name+"-80", h.view())
		})
	}
	// no stderr: the second sentence is left out
	h := openOwn(t, 200, 50, ownMac(data.Thread{Status: "failed", End: data.RunEnd{Reason: "child_exit", ExitCode: 2}}))
	h.mustWords("It exited with code 2. Send a message")
	h.mustNot("Its last line")
	// an error run with no text keeps the one line
	h = openOwn(t, 200, 50, ownMac(data.Thread{Status: "failed", End: data.RunEnd{Reason: "error"}}))
	h.mustWords("✕ This run failed. Send a message to try again.")
	// a long error text is one line cut with "…", not wrapped (code-check-R3QF2ui-r1 #1)
	long := strings.Repeat("upstream connect error or disconnect before headers ", 6)
	h = openOwn(t, 80, 24, ownMac(data.Thread{Status: "failed", End: data.RunEnd{Reason: "error", LastStderr: long}}))
	lines := strings.Split(h.view(), "\n")
	for i, l := range lines {
		if strings.Contains(l, "✕ This run failed.") {
			if i+2 >= len(lines) || !strings.Contains(lines[i+1], "…") || !strings.Contains(lines[i+2], "Send a message to try again.") {
				t.Errorf("error text is not one cut line:\n%s", h.view())
			}
		}
	}
}

func TestOwnQuietRun(t *testing.T) {
	quiet := func(remote bool, w, ht int) (*harness, *fakeBE) {
		f := ownMac(data.Thread{Status: "running"})
		f.live = map[string]data.Live{"t1": {Quiet: 12*time.Minute + 30*time.Second}}
		if remote {
			remoteOwn(f)
		}
		return openOwn(t, w, ht, f), f
	}
	h, f := quiet(false, 200, 50)
	// the notice comes in the same frame as the run field, with no re-layout (design check R3U r1 #1)
	h.mustWordsAsShown("● running  no output for 12 min")
	h.mustWordsAsShown("No output for 12 min. Long commands can be quiet, so tec-h lets the run go on. Press x to stop it.")
	f.mu.Lock()
	f.live["t1"] = data.Live{Quiet: 14 * time.Minute}
	f.mu.Unlock()
	h.tick(tkChat)
	h.mustWordsAsShown("● running  no output for 14 min")
	h.mustWordsAsShown("No output for 14 min.")
	h.mustNot("No output for 12 min")
	if !strings.Contains(h.keyRow(), "x stop") {
		t.Errorf("key row lacks x stop: %q", h.keyRow())
	}
	h.press("x")
	if f.count("stop") != 1 {
		t.Errorf("StopRun called %d times, want 1", f.count("stop"))
	}
	h80, _ := quiet(false, 80, 24)
	short := ""
	for _, s := range h80.m.runField().short { // the status bar's form when it gives way
		short += s.t
	}
	if !strings.HasSuffix(short, "running  quiet 12 min") {
		t.Errorf("short run field %q", short)
	}
	golden(t, "own-quiet-80", h80.view())

	r, rf := quiet(true, 80, 24)
	r.mustWords("No output for 12 min. Long commands can be quiet, so tec-h lets the run go on.")
	v := r.view()
	for _, bad := range []string{`Press x`, `\bx stop\b`, `\bw\b`, `\bT3\b`, `web app`, `phone`} {
		if regexp.MustCompile(bad).MatchString(v) {
			t.Errorf("remote own chat shows %s:\n%s", bad, v)
		}
	}
	r.press("x")
	if rf.count("stop") != 0 {
		t.Error("x stopped a run on another machine")
	}
	golden(t, "own-quiet-remote-80", v)
}

func TestRunStopOnlyOnRunStopper(t *testing.T) {
	f := mac() // a T3 chat, running
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t1")
	if strings.Contains(h.keyRow(), "x stop") {
		t.Errorf("T3 chat shows x stop: %q", h.keyRow())
	}
	h.press("x")
	h.mustHave("w web") // T3 keeps its web key
	o := ownMac(data.Thread{Status: "running"})
	h = newHarness(t, 200, 50, Options{}, o)
	h.selectChat("t1")
	if !strings.Contains(h.keyRow(), "x stop") || strings.Contains(h.keyRow(), "w web") {
		t.Errorf("own running chat in Chats: key row %q", h.keyRow())
	}
	h.press("x")
	if o.count("stop") != 1 {
		t.Errorf("x in Chats: StopRun %d times", o.count("stop"))
	}
	h.selectChat("t2") // completed: nothing to stop
	if strings.Contains(h.keyRow(), "x stop") {
		t.Errorf("idle chat shows x stop: %q", h.keyRow())
	}
}

// Guard never stops an agent; on an own chat its box points to x, and its key row has no "open in T3" (R3.U.4).
func TestOwnGuardAgentBox(t *testing.T) {
	f := ownMac(data.Thread{Status: "running"})
	h := openOwn(t, 80, 24, f)
	h.m.gk = &guardConfirm{st: gkAgent, be: f.backend(), threadID: "t1", chatTitle: "Add retry to the invoice sync", proc: data.Proc{PID: 48213, Cmd: "claude", Cwd: ownScratch}}
	h.m.overlay = ovGuard
	h.mustWordsAsShown("To end the run, press esc, then x on the chat.")
	if strings.Contains(h.keyRow(), "T3") {
		t.Errorf("key row %q", h.keyRow())
	}
	golden(t, "own-guard-80", h.view())
}

// design check R3U r1 #2: another machine's own chat; Guard's box names that machine and has no w or T3.
func TestOwnGuardAgentBoxRemote(t *testing.T) {
	f := remoteOwn(ownMac(data.Thread{Status: "running"}))
	h := openOwn(t, 80, 24, f)
	h.m.gk = &guardConfirm{st: gkAgent, be: f.backend(), threadID: "t1", chatTitle: "Add retry to the invoice sync", proc: data.Proc{PID: 48213, Cmd: "claude", Cwd: ownScratch}}
	h.m.overlay = ovGuard
	h.mustWordsAsShown("This chat runs on devbox. To end the run, open tec-h on devbox and stop it there.")
	if v := h.view(); t3Words.MatchString(v) {
		t.Errorf("remote own Guard box mentions w or T3:\n%s", v)
	}
}

// design check R3U r1 #3: K on a local own Codex chat points to x, never to w or T3.
func TestOwnGuardCodexFlash(t *testing.T) {
	clearAgentEnv(t)
	f := ownMac(data.Thread{Status: "running", Provider: "codex"})
	f.threads[ownScratch][0].Provider = "codex"
	h := openOwn(t, 200, 50, f)
	h.press("K")
	if s := h.m.statusMsg; !strings.Contains(s, "press x to stop the run") || t3Words.MatchString(s) {
		t.Errorf("own Codex K: %q", s)
	}
	g := mac() // a T3 Codex chat keeps its line
	g.threads[ownScratch][0].Provider = "codex"
	base := g.show
	g.show = func(id string, n int) (data.ThreadState, error) {
		st, err := base(id, n)
		st.Thread.Provider = "codex"
		return st, err
	}
	h = newHarness(t, 200, 50, Options{}, g)
	h.openChat("t1")
	h.press("K")
	if !strings.Contains(h.m.statusMsg, "press w to stop in T3") {
		t.Errorf("T3 Codex K: %q", h.m.statusMsg)
	}
}

// design check R3U r1 #4: a request answered elsewhere closes an own chat's panel without naming T3.
func TestOwnAnsweredElsewhere(t *testing.T) {
	f := asking(ownMac(data.Thread{}), map[string][]data.Request{"t2": {oneQ()}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R")
	f.mu.Lock()
	f.reqs = map[string][]data.Request{}
	f.mu.Unlock()
	h.tick(tkChat)
	// the request left without a send (run ended, or answered elsewhere): no claim it was answered (design check R3U r2 #2)
	if h.m.overlay != ovNone || h.m.statusMsg != "The request was closed; nothing was sent." {
		t.Errorf("overlay %v, status %q", h.m.overlay, h.m.statusMsg)
	}

	// the user's pick was sent: "Answered."
	f = asking(ownMac(data.Thread{}), map[string][]data.Request{"t2": {oneQ()}})
	h = newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R", "enter", "enter") // pick, then Send answers
	if len(f.answers) != 1 || h.m.overlay != ovNone || h.m.statusMsg != "Answered." {
		t.Errorf("after send: answers %d, overlay %v, status %q", len(f.answers), h.m.overlay, h.m.statusMsg)
	}
}

// own messages as 1F sends them (eec7618): the user's text reads "you", the reply the provider label (QA R3-Q1 r1 #1)
func TestOwnSpeakers(t *testing.T) {
	chat := func(provider string) *fakeBE {
		f := ownMac(data.Thread{Status: "completed", Provider: provider})
		base := f.show
		f.show = func(id string, n int) (data.ThreadState, error) {
			st, err := base(id, n)
			if id == "t1" {
				st.Messages = ownShaped([]data.Message{
					{ID: "3", Role: "user", RunID: "r1", Text: "Add a retry to the invoice sync.", At: t0},
					{ID: "4", Role: "assistant", RunID: "r1", Text: "Added a retry with backoff in sync.go.", At: t0},
				}, provider)
			}
			return st, err
		}
		return f
	}
	h := openOwn(t, 80, 24, chat("claude:work"))
	v := h.view()
	if !regexp.MustCompile(`\byou\b`).MatchString(v) || !strings.Contains(v, "claude:work") || strings.Contains(v, "unknown sender") {
		t.Errorf("speakers:\n%s", v)
	}
	golden(t, "own-speakers-80", v)

	// the reply heading is in its driver's speaker colour: Claude's for claude:work, fg for codex (design check R3QF2ui r1 #1)
	withProfile(t, termenv.TrueColor, true)
	for _, c := range []struct{ provider, want string }{{"claude:work", "38;2;218;120;88"}, {"codex", "38;2;245;245;245"}} {
		h := openOwn(t, 80, 24, chat(c.provider))
		got := "missing"
		for _, l := range strings.Split(h.view(), "\n") {
			if !strings.Contains(ansi.Strip(l), "── "+c.provider+" · ") {
				continue
			}
			plain, first := "", ""
			sgrWalk(l, func(r rune, fg string, _ bool) {
				plain += string(r)
				if first == "" && strings.HasSuffix(plain, "── "+c.provider[:1]) {
					first = fg // the heading name's first rune
				}
			})
			got = first
		}
		if got != c.want {
			t.Errorf("%s heading colour %q, want %s", c.provider, got, c.want)
		}
	}
}

// a run waiting for an approval is still open: x stops it and the key row says so (QA R3-Q1 r1 #6)
func TestRunStopWhileWaiting(t *testing.T) {
	f := ownMac(data.Thread{Status: "waiting"})
	h := openOwn(t, 200, 50, f)
	if !strings.Contains(h.keyRow(), "x stop") {
		t.Errorf("key row lacks x stop: %q", h.keyRow())
	}
	h.press("x")
	if f.count("stop") != 1 {
		t.Errorf("StopRun called %d times, want 1", f.count("stop"))
	}
}

// an approval with options from a T3 backend stays read-only: only tec-h's own runner takes answers here (code check R3U r2)
func TestApprovalAnsweredHereOnlyOwn(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {ownApproval(data.Approval{Tool: "Bash", Command: "ls"}, allowDeny...)}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R")
	h.mustHave("read-only")
	h.mustNot("Nothing runs until you choose.")
	h.press("enter")
	if len(f.answers) != 0 {
		t.Errorf("a T3 approval was answered: %+v", f.answers)
	}
}

func TestRunStopAction(t *testing.T) {
	var a Action
	for _, x := range Actions() {
		if x.ID == "run.stop" {
			a = x
		}
	}
	if a.Desc != "Stop this run" || !reflect.DeepEqual(a.Default, []string{"x"}) || a.Group != gChat || !a.Command {
		t.Errorf("run.stop = %+v", a)
	}
}

// ownApproval is a request as 1F's own.go builds it (bf9169c): structured Approval, a one-line Detail for older code.
func ownApproval(ap data.Approval, opts ...data.Option) data.Request {
	d := strings.TrimSuffix(ap.Tool+": "+ap.Command, ": ")
	if ap.DenyEndsTurn {
		d += " (Deny ends the turn)"
	}
	if ap.Subagent != "" {
		d += " (sub-agent " + ap.Subagent + ")"
	}
	return data.Request{ID: "a1", Kind: "approval", Detail: d, Approval: &ap,
		Questions: []data.Question{{ID: data.ApprovalQuestion, Header: "Approve", Text: d, Options: opts}}}
}

var allowDeny = []data.Option{{Label: data.Allow, Desc: "run it this once"}, {Label: data.Deny, Desc: "claude is told no and carries on"}}

func TestOwnApprovalAnsweredHere(t *testing.T) {
	for _, remote := range []bool{false, true} {
		f := asking(ownMac(data.Thread{}), map[string][]data.Request{"t2": {ownApproval(data.Approval{Tool: "Bash", Command: "go test ./... -run TestInvoiceSync -count=1"}, allowDeny...)}})
		if remote {
			remoteOwn(f)
		}
		h := newHarness(t, 200, 50, Options{}, f)
		h.openChat("t2")
		h.press("R")
		h.mustHave("Approval for Precomputes Sample Previews on CPU")
		h.mustHave("go test ./... -run TestInvoiceSync -count=1")
		h.mustHave("Nothing runs until you choose.")
		h.mustNot("Other:")
		h.mustNot("answer this in T3")
		h.press("enter")
		want := []map[string]data.Answer{{data.ApprovalQuestion: {Picks: []string{data.Allow}}}}
		if !reflect.DeepEqual(f.answers, want) {
			t.Errorf("remote %v: answers %+v, want %+v", remote, f.answers, want)
		}
	}
}

func TestOwnApprovalSendError(t *testing.T) {
	f := asking(ownMac(data.Thread{}), map[string][]data.Request{"t2": {ownApproval(data.Approval{Tool: "Bash", Command: "ls"}, allowDeny...)}})
	f.answerErr = errors.New("runner said no")
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R", "enter")
	h.mustHave("Couldn't send: runner said no")
	h.mustHave("Your picks are kept. enter tries again.") // DESIGN.md 7.13
}

// an older own remote sends an approval with no Approval: the panel shows Detail and still answers (code-check-R31Fb-r1)
func TestOwnApprovalNoStructuredFields(t *testing.T) {
	r := ownApproval(data.Approval{Tool: "Bash", Command: "rm -rf build"}, allowDeny...)
	r.Approval = nil
	f := asking(ownMac(data.Thread{}), map[string][]data.Request{"t2": {r}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("W")
	h.openChat("t2")
	if pin := strings.Join(h.m.pinLines(80, 20), "\n"); strings.Count(pin, "rm -rf build") != 1 { // once, not in the head too
		t.Errorf("pin:\n%s", pin)
	}
	h.press("R")
	h.mustHave("Bash: rm -rf build")
	h.mustHave("Nothing runs until you choose.")
	h.press("enter")
	if want := []map[string]data.Answer{{data.ApprovalQuestion: {Picks: []string{data.Allow}}}}; !reflect.DeepEqual(f.answers, want) {
		t.Errorf("answers %+v", f.answers)
	}
}

// a sub-agent's approval names it; no Deny-ends-turn flag, no warning (HANDOFF R3.1.F.b)
func TestOwnApprovalSubagent(t *testing.T) {
	f := asking(ownMac(data.Thread{}), map[string][]data.Request{"t2": {ownApproval(data.Approval{Tool: "Write", Command: "hello.txt", Subagent: "Read the README"}, allowDeny...)}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("W")
	h.openChat("t2")
	if pin := strings.Join(h.m.pinLines(80, 20), "\n"); !strings.Contains(pin, "claudeAgent's sub-agent Read the README asks") || !strings.Contains(pin, "hello.txt") || strings.Contains(pin, "(sub-agent") {
		t.Errorf("pin:\n%s", pin)
	}
	h.press("R")
	h.mustHave("claudeAgent's sub-agent Read the README asks")
	h.mustHave("hello.txt")
	h.mustHave("run it this once")
	h.mustNot("Codex offers no plain deny")
	h.mustNot("(sub-agent")
}

func TestOwnApprovalCodexCancelWarns(t *testing.T) {
	f := asking(ownMac(data.Thread{}), map[string][]data.Request{"t2": {ownApproval(data.Approval{Tool: "Command", Command: "npm run migrate -- --env staging", DenyEndsTurn: true},
		data.Option{Label: data.Allow, Desc: "run it this once"}, data.Option{Label: data.Deny, Desc: "codex stops; the turn ends and the chat waits for you"})}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R")
	h.mustHave("Codex offers no plain deny for this command: Deny ends this turn.")
	h.mustNot("(Deny ends the turn)") // Detail is for older code; the panel reads Approval only
	h80 := newHarness(t, 80, 24, Options{}, f)
	h80.openChat("t2")
	h80.press("R")
	golden(t, "own-approve-panel-80", h80.view())
	h.press("j", "j", "j", "enter") // the cursor stops on Deny: no Other row
	if want := []map[string]data.Answer{{data.ApprovalQuestion: {Picks: []string{data.Deny}}}}; !reflect.DeepEqual(f.answers, want) {
		t.Errorf("answers %+v", f.answers)
	}
}

// own-chat lines carry no w, T3, web app or phone; the same check finds them in the T3 chat (r7 #8).
var t3Words = regexp.MustCompile(`\bw\b|\bT3\b|web app|phone`)

func TestOwnWaitingText(t *testing.T) {
	pinOf := func(f *fakeBE) (*harness, string) {
		h := newHarness(t, 80, 24, Options{}, f)
		h.press("W")
		h.openChat("t2")
		return h, strings.Join(h.m.pinLines(44, 20), "\n")
	}
	q := map[string][]data.Request{"t2": {oneQ()}}
	h, pin := pinOf(asking(ownMac(data.Thread{}), q))
	if !strings.Contains(pin, "Press R to answer.") || t3Words.MatchString(pin) {
		t.Errorf("own pin:\n%s", pin)
	}
	golden(t, "own-ask-80", h.view())
	h.press("R") // the question panel's key row: no "answer in T3"
	if kr := h.keyRow(); !strings.Contains(kr, "pick") || strings.Contains(kr, "T3") {
		t.Errorf("own question panel key row %q", kr)
	}
	_, t3pin := pinOf(askFake(q))
	if !t3Words.MatchString(t3pin) {
		t.Errorf("the check misses the T3 pin:\n%s", t3pin)
	}
	ha, apin := pinOf(asking(ownMac(data.Thread{}), map[string][]data.Request{"t2": {ownApproval(data.Approval{Tool: "Bash", Command: "go test ./..."}, allowDeny...)}}))
	if !hasWords(apin, "◆ approval: Bash  claudeAgent asks") || !strings.Contains(apin, "Press R to allow or deny.") || t3Words.MatchString(apin) {
		t.Errorf("own approval pin:\n%s", apin)
	}
	golden(t, "own-approve-80", ha.view())

	// without the pinned view, the run notice
	h = newHarness(t, 200, 50, Options{}, asking(ownMac(data.Thread{}), q))
	h.openChat("t2")
	h.mustWords("◆ Waiting for your answer. Press R to answer here.")
	if strings.Contains(h.keyRow(), "w web") {
		t.Errorf("own key row has w: %q", h.keyRow())
	}
}

func TestOwnEmptyProject(t *testing.T) {
	f := mac()
	f.mc.Backend, f.stopper = data.BackendOwn, true
	f.projects = []data.Project{{ID: "/Users/x/code/billing-api", Title: "billing-api", Path: "/Users/x/code/billing-api"}}
	f.threads = map[string][]data.Thread{}
	h := newHarness(t, 80, 24, Options{}, f)
	h.mustSideWords("No chats in billing-api yet. Press n to start one. For another folder, quit and start tec-h in it.")
	h.mustWords("No chat open. Press n to start the first chat in billing-api.")
	v := h.view()
	if t3Words.MatchString(v) {
		t.Errorf("empty standalone app mentions T3:\n%s", v)
	}
	golden(t, "own-empty-80", v)
	h.press("n")
	h.typeText("hi")
	h.press("enter")
	if len(f.started) != 1 || !strings.HasPrefix(f.started[0], "/Users/x/code/billing-api|hi|") {
		t.Errorf("started %v", f.started)
	}
}

func TestRefusedVersionPrintedUnchanged(t *testing.T) {
	const msg = "Can't start: Codex 0.180.0 isn't supported yet; run tec-h update."
	f := ownMac(data.Thread{Status: "completed"})
	f.startErr = errors.New(msg)
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("n")
	h.typeText("Speed up the CSV export")
	h.press("enter")
	if got := h.m.statusMsg; got != msg {
		t.Errorf("status message %q, want %q", got, msg)
	}
}

func TestOwnRunnerDown(t *testing.T) {
	f := mac()
	f.mc.Backend, f.mc.Reachable, f.mc.Note = data.BackendOwn, false, "~/.local/state/tec-h is open to other users (mode 0755)."
	f.projErr, f.projects, f.threads = errors.New("runner down"), nil, map[string][]data.Thread{}
	h := newHarness(t, 80, 24, Options{}, f)
	h.mustHave("runner down")
	h.mustSideWords("tec-h's runner can't start on this Mac. ~/.local/state/tec-h is open to other users (mode 0755). Run tec-h setup --check to see the fix.")
	h.mustWords("No chat open. New chats can start once the runner is up again.")
	golden(t, "own-down-80", h.view())

	// another machine's own entry that can't be reached is unreachable, not "runner down" (code check R3U r1 #4)
	r := remoteOwn(mac())
	r.mc.Backend, r.mc.Reachable = data.BackendOwn, false
	r.projErr, r.projects, r.threads = errors.New("dial: refused"), nil, map[string][]data.Thread{}
	hr := newHarness(t, 80, 24, Options{}, r)
	hr.mustSideWords("devbox is unreachable. Check it is on, then press r.")
	hr.mustNot("runner down")
	hr.mustNot("can't start")
}

// a stale Live after the run ends shows no quiet field or notice (code check R3U r1 #5)
func TestOwnQuietOnlyWhileRunning(t *testing.T) {
	f := ownMac(data.Thread{Status: "running"})
	f.live = map[string]data.Live{"t1": {Quiet: 12 * time.Minute}}
	h := openOwn(t, 200, 50, f)
	h.mustWordsAsShown("No output for 12 min.")
	done := ownMac(data.Thread{Status: "completed"})
	f.mu.Lock()
	f.show = done.show
	f.mu.Unlock()
	h.tick(tkChat)
	h.mustNot("no output for")
	h.mustNot("No output for")
}

// the dead-child notice reads Thread.End only: it shows with Live and Motion off (plan R3.U risky test)
func TestOwnDeadNoticeLiveOff(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, ownMac(data.Thread{Status: "failed", End: data.RunEnd{Reason: "child_exit", ExitCode: 1, LastStderr: "boom"}}))
	h.m.views.Live, h.m.views.Motion = false, false
	h.openChat("t1")
	h.mustWords("✕ claude stopped before finishing this run.")
	h.mustWords("It exited with code 1. Its last line: boom")
}

// tester-ready 2.5 D(b): t3 installed, T3 never opened (no ~/.t3/userdata).
func TestT3NeverOpened(t *testing.T) {
	home := t.TempDir()
	f := mac()
	f.projErr = errors.New("unable to open database file (14)")
	f.cat = &data.Catalog{T3Version: "v0.1.11"}
	h := newHarness(t, 80, 24, Options{Home: home}, f)
	h.mustSideWords("T3 Code has not been opened on this Mac yet. t3 v0.1.11 is here, but T3 has no data folder yet (~/.t3/userdata). Start T3 Code once, then run tec-h setup.")
	h.mustNot("Pick a project above.") // the Chats panel is empty, as tester-ready r-nodata (design check R3U r1 #5)
	golden(t, "t3-never-opened-80", h.view())

	os.MkdirAll(filepath.Join(home, ".t3", "userdata"), 0o700) // the folder is there: the error is another one
	h = newHarness(t, 80, 24, Options{Home: home}, f)
	h.mustSideWords("Can't read T3's project list.")
}

// 1F's labels (HANDOFF R3.1.F.a2): names are the machine's; a T3 entry gets " · T3" only beside an own entry for the same machine.
func TestTwinEntryNames(t *testing.T) {
	t3, own := mac(), mac()
	t3.mc.Backend = data.BackendT3
	own.mc.Label, own.mc.Backend = data.LocalOwnLabel, data.BackendOwn
	rt3, rown := mac(), mac()
	rt3.mc = data.Machine{Label: "devbox", Host: "devbox", Remote: true, Reachable: true, Backend: data.BackendT3}
	rown.mc = data.Machine{Label: "devbox" + data.OwnSuffix, Host: "devbox", Remote: true, Reachable: true, Backend: data.BackendOwn}
	h := newHarness(t, 200, 50, Options{}, t3, own, rt3, rown)
	want := map[*fakeBE]string{t3: "this Mac · T3", own: "this Mac", rt3: "devbox · T3", rown: "devbox"}
	for f, w := range want {
		if got := h.m.entryName(f.backend()); got != w {
			t.Errorf("%s: entryName = %q, want %q", f.mc.Label, got, w)
		}
	}
	for _, w := range []string{"this Mac · T3", "devbox · T3"} {
		h.mustSideWords(w)
	}
	if got := machineName(rown.backend()); got != "devbox" {
		t.Errorf("own remote machineName = %q", got) // messages name the machine, not the entry
	}
	alone := newHarness(t, 200, 50, Options{}, mac())
	alone.mustNot("· T3")
}
