package ui

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/data"
)

const (
	noT3     = "tec-h could not make a code on this Mac: t3 is not installed (not in PATH or ~/.local/bin)."
	autoHint = "Your picks are kept. enter types a code instead."
	keptOnly = "Your picks are kept."
)

// enter on the new top row makes the code and signs in: SignInAuto once, no typed code, then the answer goes with the kept picks.
func TestSignInAutoRow(t *testing.T) {
	f := signMac()
	h := newHarness(t, 200, 50, Options{}, f)
	h.toSignIn()
	h.mustHave("Sign in to T3 on this Mac")
	h.mustHave("tec-h makes a one-use code")
	if h.m.ans.cur != h.m.ans.sendRow() {
		t.Fatalf("the new row is not selected: cur %d, row %d", h.m.ans.cur, h.m.ans.sendRow())
	}
	h.press("enter")
	h.settle()
	if f.count("signin.auto") != 1 || f.count("signin") != 0 || f.count("signin.browser") != 0 || len(f.signCodes) != 0 {
		t.Fatalf("calls: auto %d code %d browser %d", f.count("signin.auto"), f.count("signin"), f.count("signin.browser"))
	}
	h.mustHave("Signed in to T3 for 30 days")
	if want := append(red, red...); !reflect.DeepEqual(f.answers, want) {
		t.Errorf("answers %+v, want %+v", f.answers, want)
	}
}

// The cursor stops on the last row: the Mac has three rows, devbox two.
func TestSignInAutoRowsReach(t *testing.T) {
	f := signMac()
	h := newHarness(t, 200, 50, Options{}, f)
	h.toSignIn()
	s := h.m.ans.sendRow()
	h.press("j", "j", "j", "j")
	if h.m.ans.cur != s+2 {
		t.Errorf("Mac: cursor %d, want %d", h.m.ans.cur, s+2)
	}
	fed := signFed()
	h = newHarness(t, 200, 50, Options{}, mac(), fed)
	h.toSignInFed()
	h.mustHave("Sign in to T3 on devbox")
	s = h.m.ans.sendRow()
	h.press("j", "j", "j")
	if h.m.ans.cur != s+1 {
		t.Errorf("devbox: cursor %d, want %d", h.m.ans.cur, s+1)
	}
}

// A failed code leaves the rows, shows the error, keeps the picks and puts the cursor on "with a code".
func TestSignInAutoFailFallsBack(t *testing.T) {
	f := signMac()
	f.autoErr = errors.New(noT3)
	h := newHarness(t, 200, 50, Options{}, f)
	h.toSignIn()
	h.press("enter")
	h.mustHave("tec-h could not make a code on this Mac: t3 is not installed (not in PATH or") // the line wraps
	h.mustHave(autoHint)
	h.mustHave("Sign in to T3 with a code")
	a := h.m.ans
	if a.mode != siRows || a.cur != a.sendRow()+1 || !reflect.DeepEqual(a.picks["q1"].Picks, []string{"Red"}) {
		t.Fatalf("mode %q cur %d (row %d) picks %v", a.mode, a.cur, a.sendRow(), a.picks)
	}
	h.press("enter")
	h.typeText(testCode)
	h.press("enter")
	h.settle()
	h.mustHave("Signed in to T3 for 30 days")
	if !reflect.DeepEqual(f.signCodes, []string{testCode}) || len(f.answers) != 2 {
		t.Errorf("codes %q, answers %d", f.signCodes, len(f.answers))
	}
}

// Errors a typed code cannot fix do not promise one: the footer drops the hint and the cursor still moves to "with a code".
func TestSignInAutoUnfixableDropsHint(t *testing.T) {
	for _, err := range []string{"T3 is not running on this Mac", "devbox did not finish signing in within 30 s", "tec-h cannot find your home folder; the T3 sign-in needs it"} {
		f := signMac()
		f.autoErr = errors.New(err)
		h := newHarness(t, 200, 50, Options{}, f)
		h.toSignIn()
		h.press("enter")
		h.mustHave(err)
		h.mustHave(keptOnly)
		h.mustNot("enter types a code instead.")
		h.mustNot("enter tries again.")
		if a := h.m.ans; a.cur != a.sendRow()+1 {
			t.Errorf("%s: cursor %d, want the code row %d", err, a.cur, a.sendRow()+1)
		}
	}
}

// An older devbox tec-h keeps the rows (unlike an answer), says so, and the code row still works.
func TestSignInAutoOldRemote(t *testing.T) {
	fed := signFed()
	fed.autoErr = fmt.Errorf("devbox runs an older tec-h. Install the new one there: %w", data.ErrOldRemote)
	h := newHarness(t, 200, 50, Options{}, mac(), fed)
	h.toSignInFed()
	h.press("enter")
	h.mustHave("devbox's tec-h is too old to make a code. Install the new one there.")
	h.mustHave(autoHint)
	h.mustHave("Sign in to T3 on devbox")
	h.mustHave("Sign in to T3 with a code")
	a := h.m.ans
	if a.mode != siRows || a.noSend || a.cur != a.sendRow()+1 {
		t.Fatalf("mode %q noSend %v cur %d (row %d)", a.mode, a.noSend, a.cur, a.sendRow())
	}
	h.press("enter")
	h.typeText(testCode)
	h.press("enter")
	if !reflect.DeepEqual(fed.signCodes, []string{testCode}) {
		t.Errorf("codes %q", fed.signCodes)
	}
}

// While busy, the selected row is the one that started the sign-in: the new row, or the code row below it.
func TestSignInBusyRowSelected(t *testing.T) {
	trueColour(t)
	for _, c := range []struct {
		name string
		keys []string
		row  int
	}{{"auto", []string{"enter"}, 0}, {"code", []string{"j", "enter", testCode, "enter"}, 1}} {
		f := signMac()
		f.signGate = make(chan struct{})
		h := newHarness(t, 200, 50, Options{}, f)
		h.toSignIn()
		for _, k := range c.keys {
			if k == testCode {
				h.typeText(k)
			} else {
				h.press(k)
			}
		}
		a := h.m.ans
		if a.mode != siSigning || a.cur != a.sendRow()+c.row {
			t.Errorf("%s: mode %q cur %d, want row %d", c.name, a.mode, a.cur, a.sendRow()+c.row)
		}
		var line string
		for _, l := range h.lines() {
			if strings.Contains(stripPlain(l), "Signing in…") {
				line = l
			}
		}
		if !strings.Contains(line, styleOf(sSel)) {
			t.Errorf("%s: the busy row is not drawn selected: %q", c.name, line)
		}
		close(f.signGate)
		h.settle()
	}
}

// The older-tec-h line is drawn like 7.7's text (fg), not as an error.
func TestSignInAutoOldLineColour(t *testing.T) {
	trueColour(t)
	fed := signFed()
	fed.autoErr = fmt.Errorf("devbox runs an older tec-h. Install the new one there: %w", data.ErrOldRemote)
	h := newHarness(t, 200, 50, Options{}, mac(), fed)
	h.toSignInFed()
	h.press("enter")
	var line string
	for _, l := range h.lines() {
		if strings.Contains(stripPlain(l), "too old to make a code") {
			line = l
		}
	}
	if !strings.Contains(line, styleOf(sFg)+"devbox's tec-h") || strings.Contains(line, styleOf(sErr)) {
		t.Errorf("the older-tec-h line is not in fg: %q", line)
	}
}

// A typed code that fails keeps its own footer and cursor row, even with the new row above it.
func TestSignInTypedFailKeepsFooter(t *testing.T) {
	f := signMac()
	f.signErr = errors.New("T3 is not running on this Mac")
	h := newHarness(t, 200, 50, Options{}, f)
	h.toSignIn()
	h.press("j", "enter")
	h.typeText(testCode)
	h.press("enter")
	h.mustHave("T3 is not running on this Mac")
	h.mustHave("Your picks are kept. enter tries again.")
	if a := h.m.ans; a.cur != a.sendRow()+1 {
		t.Errorf("cursor %d, want the code row %d", a.cur, a.sendRow()+1)
	}
}
