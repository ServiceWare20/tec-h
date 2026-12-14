package ui

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

const testCode = "FULL-ABCDEFGHJKMN"

var red = []map[string]data.Answer{{"q1": {Picks: []string{"Red"}}}}

// signMac is mac() with oneQ waiting on t2 and no session: the first Answer gives ErrSignIn.
func signMac() *fakeBE {
	f := askFake(map[string][]data.Request{"t2": {oneQ()}})
	f.needSignIn = true
	return f
}

// signFed is fed4() with threeQ waiting on ft1 and no session.
func signFed() *fakeBE {
	f := asking(fed4(), map[string][]data.Request{"ft1": {threeQ()}})
	f.needSignIn = true
	return f
}

// toSignIn opens t2's panel, picks Red and sends: the sign-in rows show.
func (h *harness) toSignIn() {
	h.t.Helper()
	h.openChat("t2")
	h.press("R", "enter", "enter")
	h.mustHave("Sign in to T3 with a code")
}

// sendFed answers ft1's three questions on devbox and sends.
func (h *harness) sendFed() {
	h.t.Helper()
	h.toDevboxProject()
	h.selectChat("ft1")
	h.press("R", " ", "tab", "enter", "enter", "enter")
}

// toSignInFed sends ft1's answers: the code row shows.
func (h *harness) toSignInFed() {
	h.t.Helper()
	h.sendFed()
	h.mustHave("Sign in to T3 with a code")
}

// codeRow is the frame line that holds the hidden input.
func (h *harness) codeRow() string {
	for _, l := range h.lines() {
		if strings.Contains(l, "Code: ") {
			return l
		}
	}
	h.t.Fatalf("no code row:\n%s", h.view())
	return ""
}

func TestAnswerPanelSignIn(t *testing.T) {
	f := signMac()
	f.signGate = make(chan struct{})
	h := newHarness(t, 200, 50, Options{}, f)
	h.toSignIn()
	h.press("j", "enter")
	h.mustHave("Make a Full access code in the T3 app (phone or Mac) and type it here")
	h.typeText(testCode)
	h.press("enter")
	h.mustHave("Signing in…")
	h.press("enter")
	if f.count("signin") != 1 || !reflect.DeepEqual(f.signCodes, []string{testCode}) {
		t.Fatalf("SignIn calls %d, codes %q", f.count("signin"), f.signCodes)
	}
	close(f.signGate)
	h.settle()
	h.mustHave("Signed in to T3 for 30 days")
	if want := append(red, red...); !reflect.DeepEqual(f.answers, want) {
		t.Errorf("answers %+v, want %+v", f.answers, want)
	}
	if h.m.overlay != ovNone {
		t.Error("the panel stayed open after the answers went")
	}
}

func TestAnswerPanelCodeHidden(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {200, 50}} {
		f := signMac()
		f.signGate = make(chan struct{})
		h := newHarness(t, sz[0], sz[1], Options{}, f)
		h.toSignIn()
		h.press("j", "enter")
		for _, r := range testCode {
			h.typeText(string(r))
			if v := h.view(); strings.Contains(v, "ABCDEFGHJKMN") || strings.Contains(v, "FULL-") {
				t.Fatalf("%dx%d: the code shows:\n%s", sz[0], sz[1], v)
			}
		}
		if n := strings.Count(h.codeRow(), "∙"); n != 17 {
			t.Errorf("%dx%d: input row has %d ∙, want 17: %q", sz[0], sz[1], n, h.codeRow())
		}
		h.press("enter")
		h.mustHave("Signing in…")
		if v := h.view(); strings.Contains(v, "ABCDEFGHJKMN") || strings.Contains(v, "FULL-") {
			t.Errorf("%dx%d: signing frame shows the code", sz[0], sz[1])
		}
		close(f.signGate)
		h.settle()
	}
}

func TestAnswerPanelCodeInputTakesKeys(t *testing.T) {
	var ghost, links []string
	o := Options{
		Opener: Opener{Name: "Ghostty", Open: func(id, m, p, where, after string, ro bool) (string, bool, error) {
			ghost = append(ghost, id)
			return "", false, nil
		}},
		OpenURL: func(u string) error { links = append(links, u); return nil },
	}
	f := signMac()
	h := newHarness(t, 200, 50, o, f)
	h.toSignIn()
	h.press("j", "enter")
	h.press("R", "V", "P", "q", "w", "?", "1", "F")
	if h.m.overlay != ovAnswer || h.m.ans.mode != siCode {
		t.Fatalf("overlay %v mode %q", h.m.overlay, h.m.ans.mode)
	}
	if got := h.m.ans.code.Value(); got != "RVPqw?1F" {
		t.Errorf("input %q", got)
	}
	if n := strings.Count(h.codeRow(), "∙"); n != 8 {
		t.Errorf("input row has %d ∙, want 8", n)
	}
	if len(ghost)+len(links)+f.count("signin") != 0 || len(f.answers) != 1 {
		t.Errorf("an action ran: ghostty %v links %v signin %d answers %d", ghost, links, f.count("signin"), len(f.answers))
	}
}

func TestAnswerPanelSignInCancel(t *testing.T) {
	f := signMac()
	f.signGate = make(chan struct{})
	defer close(f.signGate)
	h := newHarness(t, 200, 50, Options{}, f)
	h.toSignIn()
	h.press("j", "enter")
	h.typeText("abc")
	h.press("esc")
	if h.m.ans.mode != siRows || h.m.ans.code.Value() != "" {
		t.Fatalf("esc in the input: mode %q value %q", h.m.ans.mode, h.m.ans.code.Value())
	}
	h.mustHave("Sign in to T3 with a code")
	h.press("enter")
	h.typeText(testCode)
	h.press("enter")
	h.mustHave("Signing in…")
	h.press("esc")
	h.settle()
	if f.signStops != 1 {
		t.Errorf("SignIn contexts ended %d, want 1", f.signStops)
	}
	h.mustNot("Signing in…")
	h.mustHave("Sign in to T3 with a code")
	if h.m.overlay != ovAnswer {
		t.Fatal("esc while signing in closed the panel")
	}
	h.press("esc")
	if h.m.overlay != ovNone {
		t.Error("a further esc kept the panel")
	}
}

func TestAnswerPanelSignInFails(t *testing.T) {
	const taken = "T3 did not take that code (wrong, used or expired). Make a new Full access code."
	f := signMac()
	f.signErr = errors.New(taken)
	h := newHarness(t, 200, 50, Options{}, f)
	h.toSignIn()
	h.press("j", "enter")
	h.typeText(testCode)
	h.press("enter")
	h.mustHave(taken)
	h.mustHave("Your picks are kept. enter tries again.")
	h.mustHave("Sign in to T3 with a code")
	if h.m.ans.code.Value() != "" || !reflect.DeepEqual(h.m.ans.picks["q1"].Picks, []string{"Red"}) {
		t.Errorf("input %q picks %v", h.m.ans.code.Value(), h.m.ans.picks)
	}
	if len(f.answers) != 1 {
		t.Errorf("Answer called %d times, want 1", len(f.answers))
	}
}

func TestAnswerPanelSignInWarning(t *testing.T) {
	f := signMac()
	f.signRes = data.SignInResult{Label: "tec-h-4f9a2c", Warning: "Revoke old tec-h-1b7e0d in T3 Settings → Connections"}
	h := newHarness(t, 200, 50, Options{}, f)
	h.toSignIn()
	h.press("j", "enter")
	h.typeText(testCode)
	h.press("enter")
	h.mustHave("Signed in. Revoke old tec-h-1b7e0d in T3 Settings → Connections")
	if want := append(red, red...); !reflect.DeepEqual(f.answers, want) {
		t.Errorf("answers %+v, want %+v", f.answers, want)
	}
}

// styleOf is the escape text a style puts before its text under the true-colour profile.
func styleOf(s lipgloss.Style) string { return strings.SplitN(s.Render("x"), "x", 2)[0] }

func trueColour(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
}

func TestAnswerPanelWrongAccess(t *testing.T) {
	trueColour(t)
	for _, c := range []struct{ err, label string }{
		{"T3 gave tec-h the wrong access. Make a Full access code and sign in again.", ""},
		{"T3 gave tec-h the wrong access. Make a Full access code and sign in again. Revoke tec-h-4f9a2c in T3 Settings → Connections.", "tec-h-4f9a2c"},
	} {
		f := signMac()
		f.signErr = errors.New(c.err)
		h := newHarness(t, 200, 50, Options{}, f)
		h.toSignIn()
		h.press("j", "enter")
		h.typeText(testCode)
		h.press("enter")
		var line string
		for _, l := range h.lines() {
			if strings.Contains(stripPlain(l), "T3 gave tec-h the wrong access.") {
				line = l
			}
		}
		if !strings.Contains(line, styleOf(sErr)+"T3 gave tec-h") {
			t.Errorf("error not in the error style: %q", line)
		}
		if c.label != "" && !strings.Contains(h.view(), styleOf(sFgB)+c.label) {
			t.Errorf("label %s not bold:\n%q", c.label, h.view())
		}
		if !strings.Contains(stripPlain(h.view()), "Sign in to T3 with a code") || h.m.ans.mode != siRows {
			t.Errorf("sign-in row did not return: mode %q", h.m.ans.mode)
		}
	}
}

func TestAnswerPanelChoices(t *testing.T) {
	f := signMac()
	f.signGate = make(chan struct{})
	defer close(f.signGate)
	h := newHarness(t, 200, 50, Options{}, f)
	h.toSignIn()
	h.mustHave("Sign in to T3 in this Mac's browser")
	h.press("j", "j", "enter")
	if f.count("signin.browser") != 1 {
		t.Fatalf("SignInBrowser calls %d", f.count("signin.browser"))
	}
	h.mustHave("Waiting for the browser")
	h.mustHave("Approve tec-h in the browser and choose Full access.")
	h.mustHave("If T3 asks for a code, make one in the T3 app.")
	h.press("enter", "j", "k")
	if f.count("signin.browser") != 1 || f.count("signin") != 0 {
		t.Errorf("calls while waiting: browser %d code %d", f.count("signin.browser"), f.count("signin"))
	}
	h.press("esc")
	h.settle()
	if f.signStops != 1 {
		t.Errorf("browser contexts ended %d, want 1", f.signStops)
	}
	h.mustHave("Sign in to T3 in this Mac's browser")

	fed := signFed()
	h = newHarness(t, 200, 50, Options{}, mac(), fed)
	h.toSignInFed()
	h.mustNot("in this Mac's browser")
	h.press("j", "enter")
	h.mustHave("Make a Full access code for devbox in the T3 app and type it here")
	h.mustHave("or on devbox:")
}

func TestAnswerPanelDevboxSignsInThere(t *testing.T) {
	m, fed := mac(), signFed()
	h := newHarness(t, 200, 50, Options{}, m, fed)
	h.toSignInFed()
	h.press("j", "enter")
	h.typeText(testCode)
	h.press("enter")
	if m.count("signin") != 0 || !reflect.DeepEqual(fed.signCodes, []string{testCode}) {
		t.Errorf("Mac signin %d, devbox codes %q", m.count("signin"), fed.signCodes)
	}
	if len(m.answers) != 0 || len(fed.answers) != 2 {
		t.Errorf("answers: Mac %d devbox %d, want 0 and 2", len(m.answers), len(fed.answers))
	}
}

// S3.C r1 #4: while a sign-in runs only esc, w and ? act: tab, shift+tab, space, j and k change nothing.
func TestAnswerPanelBusyKeysInert(t *testing.T) {
	fed := signFed()
	fed.signGate = make(chan struct{})
	defer close(fed.signGate)
	h := newHarness(t, 200, 50, Options{}, mac(), fed)
	h.toSignInFed()
	h.press("j", "enter")
	h.typeText(testCode)
	h.press("enter")
	a := h.m.ans
	q, cur, picks := a.q, a.cur, fmt.Sprint(a.picks)
	h.press("tab", "shift+tab", " ", "j", "k")
	if a.mode != siSigning || a.q != q || a.cur != cur || fmt.Sprint(a.picks) != picks {
		t.Errorf("mode %q q %d->%d cur %d->%d picks %s -> %v", a.mode, q, a.q, cur, a.cur, picks, a.picks)
	}
	h.mustHave("Signing in…")
}

// S3.C r1 #5: a sign-in wait is a load: the spinner ticks with view.motion off and stops when the wait ends.
func TestSignInSpinnerTicks(t *testing.T) {
	f := signMac()
	f.signGate = make(chan struct{})
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("N") // motion starts on (S4): N turns it off, so only the load ticks
	h.toSignIn()
	h.spin() // ends the start-up loading tick
	m0 := h.spins
	h.press("j", "j", "enter")
	n := h.spins
	if n != m0+1 {
		t.Fatal("no spinner tick when the browser wait started")
	}
	before := h.m.spinnerLine()
	h.spin()
	if h.spins != n+1 || h.m.spinnerLine() == before {
		t.Errorf("waiting: %d ticks after one fired (want %d), frame %q -> %q", h.spins, n+1, before, h.m.spinnerLine())
	}
	close(f.signGate)
	h.settle()
	n = h.spins
	h.spin()
	if h.spins != n {
		t.Errorf("the tick kept running after the wait: %d more", h.spins-n)
	}
}

// S3.C r1 #1: enter on an empty code goes the code way (data says "That is not a T3 code."), never to the browser,
// and leaves no dead input on devbox.
func TestAnswerPanelEmptyCode(t *testing.T) {
	const notCode = "That is not a T3 code."
	f := signMac()
	f.signErr = errors.New(notCode)
	h := newHarness(t, 200, 50, Options{}, f)
	h.toSignIn()
	h.press("j", "enter", "enter")
	if f.count("signin.browser") != 0 || !reflect.DeepEqual(f.signCodes, []string{""}) {
		t.Errorf("Mac: browser %d, codes %q", f.count("signin.browser"), f.signCodes)
	}
	h.mustHave(notCode)

	fed := signFed()
	fed.signErr = errors.New(notCode)
	h = newHarness(t, 200, 50, Options{}, mac(), fed)
	h.toSignInFed()
	h.press("j", "enter", "enter")
	h.mustHave(notCode)
	if h.m.ans.mode != siRows {
		t.Fatalf("devbox: mode %q after an empty code", h.m.ans.mode)
	}
	h.press("enter")
	h.typeText(testCode)
	if !h.m.ans.code.Focused() || h.m.ans.code.Value() != testCode {
		t.Errorf("devbox: input focused %v value len %d", h.m.ans.code.Focused(), len(h.m.ans.code.Value()))
	}
}

// esc while devbox signs in only stops the Mac waiting; the panel says devbox may still finish.
func TestAnswerPanelDevboxEscNote(t *testing.T) {
	fed := signFed()
	fed.signGate = make(chan struct{})
	defer close(fed.signGate)
	h := newHarness(t, 200, 50, Options{}, mac(), fed)
	h.toSignInFed()
	h.press("j", "enter")
	h.typeText(testCode)
	h.press("enter", "esc")
	h.settle()
	h.mustHave("Stopped waiting. devbox may still finish signing in; the next answer will use it.")
}

func TestAnswerPanelOldDevbox(t *testing.T) {
	var links []string
	fed := asking(fed4(), map[string][]data.Request{"ft1": {threeQ()}})
	fed.answerErr = fmt.Errorf("devbox runs an older tec-h. Install the new one there: %w", data.ErrOldRemote)
	h := newHarness(t, 200, 50, Options{OpenURL: func(u string) error { links = append(links, u); return nil }}, mac(), fed)
	h.sendFed()
	h.mustHave("devbox runs an older tec-h. Install the new one there.")
	h.mustHave("answer this in T3 (w)")
	h.mustNot("Sign in to T3")
	h.mustNot("older tec-h:")
	h.press("w")
	if !reflect.DeepEqual(links, []string{"https://example.com/ft1"}) {
		t.Errorf("opened %v", links)
	}
}

// Golden frames, one per 1.0.i frame (plan 0.A.e); S0.A.UD reads them against the Artifact.
func TestSignInFramesGolden(t *testing.T) {
	type sc struct {
		name string
		w, h int
		fed  bool
		set  func(f *fakeBE)
		keys []string
	}
	errCase := func(name, err string, keys ...string) sc {
		return sc{name: "si-" + name + "-80", w: 80, h: 24, set: func(f *fakeBE) { f.signErr = errors.New(err) }, keys: keys}
	}
	code := []string{"j", "enter", testCode, "enter"}
	browser := []string{"j", "j", "enter"}
	gate := func(f *fakeBE) { f.signGate = make(chan struct{}) }
	cases := []sc{
		errCase("notcode", "That is not a T3 code.", code...),
		errCase("level", "This is a Supervised code. Make a Full access code.", code...),
		errCase("taken", "T3 did not take that code (wrong, used or expired). Make a new Full access code.", code...),
		errCase("mismatch", "T3 sign-in answer did not match; try again", code...),
		errCase("declined", "T3 sign-in was declined", browser...),
		errCase("other", "T3 sign-in failed (invalid_target)", code...),
		errCase("nocode", "T3 sign-in failed (no code)", code...),
		errCase("timeout", "T3 sign-in timed out after 15 minutes", browser...),
		errCase("access", "T3 gave tec-h the wrong access. Make a Full access code and sign in again.", code...),
		errCase("revoke", "T3 gave tec-h the wrong access. Sign in again and choose Full access. Revoke tec-h-4f9a2c in T3 Settings → Connections.", browser...),
		errCase("down", "T3 is not running on this Mac", code...),
		errCase("home", "tec-h cannot find your home folder; the T3 sign-in needs it", code...),
		{name: "si-ok-80", w: 80, h: 24, set: func(f *fakeBE) { f.signRes = data.SignInResult{Label: "tec-h-4f9a2c"} }, keys: code},
		{name: "si-warn-80", w: 80, h: 24, set: func(f *fakeBE) {
			f.signRes = data.SignInResult{Label: "tec-h-4f9a2c", Warning: "Revoke old tec-h-1b7e0d in T3 Settings → Connections"}
		}, keys: code},
		{name: "si-fed-esc-80", w: 80, h: 24, fed: true, set: gate, keys: []string{"j", "enter", testCode, "enter", "esc"}},
		{name: "si-fed-slow-80", w: 80, h: 24, fed: true, set: func(f *fakeBE) { f.signErr = errors.New("devbox did not finish signing in within 30 s") }, keys: code},
	}
	for _, s := range [][2]int{{80, 24}, {200, 50}} {
		sz := fmt.Sprintf("-%d", s[0])
		more := func(f *fakeBE) {
			f.signRes = data.SignInResult{Label: "tec-h-4f9a2c", Warning: "Revoke old tec-h-1b7e0d (+2 more) in T3 Settings → Connections"}
		}
		cases = append(cases,
			sc{name: "si-rows" + sz, w: s[0], h: s[1]},
			sc{name: "si-rows-fed" + sz, w: s[0], h: s[1], fed: true},
			sc{name: "si-code" + sz, w: s[0], h: s[1], keys: []string{"j", "enter", testCode}},
			sc{name: "si-code-fed" + sz, w: s[0], h: s[1], fed: true, keys: []string{"j", "enter", testCode}},
			sc{name: "si-signing" + sz, w: s[0], h: s[1], set: gate, keys: code},
			sc{name: "si-wait" + sz, w: s[0], h: s[1], set: gate, keys: browser},
			sc{name: "si-old" + sz, w: s[0], h: s[1], fed: true, set: func(f *fakeBE) {
				f.needSignIn = false
				f.answerErr = fmt.Errorf("devbox runs an older tec-h. Install the new one there: %w", data.ErrOldRemote)
			}},
			sc{name: "si-warn-more" + sz, w: s[0], h: s[1], set: more, keys: code},
		)
		// the new top row (S1 7.13b): enter on it, or esc after it
		autoFail := func(err string) func(*fakeBE) { return func(f *fakeBE) { f.autoErr = errors.New(err) } }
		stderr := []rune("Error: request to http://127.0.0.1:3773/api/auth/pairing failed: the T3 server answered 503 Service Unavailable while it was still loading settings. Retry once T3 has finished starting. Details: settings store busy (lock held by another T3 process, pid 4182); pairing credentials cannot be issued until the lock is released.")
		create := func(where string) string {
			return "tec-h could not make a code on " + where + ": t3 auth pairing: " + string(stderr[:300])
		}
		enter := []string{"enter"}
		cases = append(cases,
			sc{name: "si-auto-signing" + sz, w: s[0], h: s[1], set: gate, keys: enter},
			sc{name: "si-auto-signing-fed" + sz, w: s[0], h: s[1], fed: true, set: gate, keys: enter},
			sc{name: "si-auto-t3" + sz, w: s[0], h: s[1], set: autoFail("tec-h could not make a code on this Mac: t3 is not installed (not in PATH or ~/.local/bin)."), keys: enter},
			sc{name: "si-auto-nocode" + sz, w: s[0], h: s[1], set: autoFail("t3 did not give tec-h a code"), keys: enter},
			sc{name: "si-auto-create" + sz, w: s[0], h: s[1], set: autoFail(create("this Mac")), keys: enter},
			sc{name: "si-auto-create-fed" + sz, w: s[0], h: s[1], fed: true, set: autoFail(string([]rune(create("devbox"))[:300])), keys: enter}, // remote.call cuts the whole error at 300 runes
			sc{name: "si-auto-access" + sz, w: s[0], h: s[1], set: autoFail("T3 gave tec-h the wrong access. Sign in again. Revoke tec-h-4f9a2c in T3 Settings → Connections."), keys: enter},
			sc{name: "si-auto-down" + sz, w: s[0], h: s[1], set: autoFail("T3 is not running on this Mac"), keys: enter},
			sc{name: "si-auto-fed" + sz, w: s[0], h: s[1], fed: true, set: autoFail("devbox did not finish signing in within 30 s"), keys: enter},
			sc{name: "si-auto-old" + sz, w: s[0], h: s[1], fed: true, set: func(f *fakeBE) {
				f.autoErr = fmt.Errorf("devbox runs an older tec-h. Install the new one there: %w", data.ErrOldRemote)
			}, keys: enter},
			sc{name: "si-auto-fed-esc" + sz, w: s[0], h: s[1], fed: true, set: gate, keys: []string{"enter", "esc"}},
			sc{name: "si-auto-ok" + sz, w: s[0], h: s[1], set: func(f *fakeBE) { f.signRes = data.SignInResult{Label: "tec-h-4f9a2c"} }, keys: enter},
			sc{name: "si-auto-ok-fed" + sz, w: s[0], h: s[1], fed: true, set: func(f *fakeBE) { f.signRes = data.SignInResult{Label: "tec-h-4f9a2c"} }, keys: enter},
		)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, bes := signMac(), []*fakeBE{}
			if c.fed {
				f = signFed()
				bes = append(bes, mac())
			}
			if c.set != nil {
				c.set(f)
			}
			if f.signGate != nil {
				t.Cleanup(func() { close(f.signGate) })
			}
			h := newHarness(t, c.w, c.h, Options{}, append(bes, f)...)
			switch {
			case c.fed && f.answerErr != nil:
				h.sendFed()
			case c.fed:
				h.toSignInFed()
			default:
				h.toSignIn()
			}
			if strings.HasPrefix(c.name, "si-ok") || strings.HasPrefix(c.name, "si-warn") || strings.HasPrefix(c.name, "si-auto-ok") {
				f.answerGate = make(chan struct{}) // the retried Answer stays "Sending…" for the frame
				t.Cleanup(func() { close(f.answerGate) })
			}
			for _, k := range c.keys {
				if k == testCode {
					h.typeText(k)
				} else {
					h.press(k)
				}
			}
			v := h.view()
			assertGrid(t, c.name, v, c.w, c.h)
			if bad := foreignGlyphs(v, "→"); len(bad) > 0 {
				t.Errorf("glyphs outside DESIGN.md section 5: %q", string(bad))
			}
			if strings.Contains(v, "ABCDEFGHJKMN") {
				t.Error("the code shows")
			}
			golden(t, c.name, v)
		})
	}
}
