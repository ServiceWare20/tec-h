package ghostty

import (
	"errors"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

const exe = "/opt/tec-h/tec-h"

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"plain":      `'plain'`,
		"a b":        `'a b'`,
		"it's":       `'it'\''s'`,
		`say "hi"`:   `'say "hi"'`,
		"$(rm -rf)":  `'$(rm -rf)'`,
		"`id`":       "'`id`'",
		`back\slash`: `'back\slash'`,
		"":           `''`,
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestAppleScriptString(t *testing.T) {
	if got, want := appleScriptString(`a\b"c`), `a\\b\"c`; got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestScriptText(t *testing.T) {
	cmd := `'/opt/tec-h/tec-h' 'thread-1' --machine 'local' --project '/Users/me/proj'`
	cfg := "\tset cfg to new surface configuration from {command:\"" + appleScriptString(cmd) + "\"}\n"
	const (
		saveID = "set t3cId to id of focused terminal of selected tab of front window"
		own    = "(first terminal whose id is t3cId)"
		focus  = "focus (first terminal whose id is t3cId)"
		last   = `(first terminal whose id is "T-1")`
	)
	split := func(dir string) string {
		return saveID + "\n\tset newId to id of (split " + own + " direction " + dir + " with configuration cfg)\n\t" + focus + "\n\treturn newId"
	}
	openKeep := func(call string) string {
		return saveID + "\n\t" + call + "\n\t" + focus + "\n\treturn \"\""
	}
	lastThen := func(dir string) string {
		return saveID + "\n\tif exists " + last + " then\n" +
			"\t\tset newId to id of (split " + last + " direction " + dir + " with configuration cfg)\n" +
			"\t\t" + focus + "\n" +
			"\t\treturn newId\n" +
			"\tend if\n" +
			"\tset newId to id of (split " + own + " direction down with configuration cfg)\n" +
			"\t" + focus + "\n" +
			"\treturn \"fallback:\" & newId"
	}
	cases := []struct {
		where  Where
		inside bool
		call   string
	}{
		{Split, true, split("right")},
		{Tab, true, openKeep("new tab in front window with configuration cfg")},
		{SplitDown, true, split("down")},
		{AfterLastDown, true, lastThen("down")},
		{AfterLastRight, true, lastThen("right")},
		{Window, true, openKeep("new window with configuration cfg")},
		{Split, false, "new window with configuration cfg"},
		{Tab, false, "new window with configuration cfg"},
		{SplitDown, false, "new window with configuration cfg"},
		{AfterLastDown, false, "new window with configuration cfg"},
		{AfterLastRight, false, "new window with configuration cfg"},
		{Window, false, "new window with configuration cfg"},
	}
	for _, c := range cases {
		got, err := script(exe, "thread-1", "local", "/Users/me/proj", c.where, "T-1", c.inside, false)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got, "set me") {
			t.Errorf("where=%d inside=%v: script uses reserved word me:\n%s", c.where, c.inside, got)
		}
		want := "tell application \"Ghostty\"\n" + cfg + "\t" + c.call + "\nend tell\n"
		if got != want {
			t.Errorf("where=%d inside=%v\n got: %q\nwant: %q", c.where, c.inside, got, want)
		}
	}
}

// 0.g: an agent row opens its thread read-only; the flag ends the command, after the quoted parts.
func TestReadOnlyScript(t *testing.T) {
	got, err := script(exe, "a1", "devbox", "/p q", Split, "", true, true)
	if err != nil {
		t.Fatal(err)
	}
	want := `'/opt/tec-h/tec-h' 'a1' --machine 'devbox' --project '/p q' --read-only`
	if cfg := strings.Split(got, "\n")[1]; !strings.Contains(cfg, `{command:"`+appleScriptString(want)+`"}`) {
		t.Fatalf("read-only script: %s", got)
	}
	got, err = script(exe, "a1", "devbox", "", Tab, "", false, false)
	if err != nil || strings.Contains(got, "--read-only") {
		t.Fatalf("not read-only: %s %v", got, err)
	}
}

func TestNoProjectOmitsFlag(t *testing.T) {
	got, err := script(exe, "t1", "devbox", "", Tab, "", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "--project") || !strings.Contains(got, `--machine 'devbox'`) {
		t.Fatalf("script: %s", got)
	}
}

func TestRefusesBadInput(t *testing.T) {
	bad := []struct{ name, thread, machine, project string }{
		{"empty thread", "", "local", ""},
		{"thread with quote", "a'b", "local", ""},
		{"thread with space", "a b", "local", ""},
		{"thread with substitution", "$(id)", "local", ""},
		{"thread too long", strings.Repeat("a", 129), "local", ""},
		{"empty machine", "t1", "", ""},
		{"machine with quote", "t1", "a'b", ""},
		{"machine leading dot", "t1", ".x", ""},
		{"machine with space", "t1", "a b", ""},
		{"project with newline", "t1", "local", "/a\nb"},
		{"project with NUL", "t1", "local", "/a\x00b"},
	}
	for _, c := range bad {
		for _, w := range wheres {
			for _, ro := range []bool{false, true} {
				if _, err := script(exe, c.thread, c.machine, c.project, w, "T-1", true, ro); err == nil {
					t.Errorf("%s (where %d, read-only %v): want error", c.name, w, ro)
				}
			}
		}
	}
	for _, thread := range []string{"t1", "a:b_c-D", strings.Repeat("a", 128)} {
		if _, err := script(exe, thread, "local", "", Split, "", true, false); err != nil {
			t.Errorf("thread %q refused: %v", thread, err)
		}
	}
}

var wheres = []Where{Split, Tab, SplitDown, AfterLastDown, AfterLastRight, Window}

// 3.8: the last pane's id goes into the script, so it must be a plain id; AfterLast* never runs without one.
func TestPlaceAfterLastEmptyRefused(t *testing.T) {
	f := setup(t, "ghostty")
	for _, w := range []Where{AfterLastDown, AfterLastRight} {
		if _, _, err := Open("t1", "local", "", w, "", false); err == nil {
			t.Errorf("where %d with no pane: want error", w)
		}
	}
	if f.n != 0 {
		t.Fatalf("runScript ran %d times", f.n)
	}
}

func TestPlaceAfterLastScript(t *testing.T) {
	f := setup(t, "ghostty")
	f.out = "T-2"
	if _, _, err := Open("t1", "local", "", AfterLastDown, "T-1", false); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`first terminal whose id is "T-1"`, "exists", "direction down"} {
		if !strings.Contains(f.script, s) {
			t.Errorf("script lacks %q:\n%s", s, f.script)
		}
	}
	if strings.Contains(f.script, `"T-1" of front window`) || strings.Contains(f.script, `"T-1") of front window`) {
		t.Errorf("the last pane is looked up in the front window only:\n%s", f.script)
	}
	f.script, f.n = "", 0
	for _, bad := range []string{`T-1"; do shell script "x`, "T 1", strings.Repeat("a", 65), "T-1\n"} {
		if _, _, err := Open("t1", "local", "", AfterLastRight, bad, false); err == nil {
			t.Errorf("pane %q accepted", bad)
		}
	}
	if f.n != 0 {
		t.Fatalf("runScript ran %d times for bad panes", f.n)
	}
}

func TestPlaceReturnsPaneID(t *testing.T) {
	f := setup(t, "ghostty")
	for _, w := range []Where{Split, SplitDown, AfterLastDown, AfterLastRight} {
		f.out = "T-7\n"
		id, fell, err := Open("t1", "local", "", w, "T-1", false)
		if err != nil || id != "T-7" || fell {
			t.Errorf("where %d: %q %v %v", w, id, fell, err)
		}
	}
	for _, w := range []Where{Tab, Window} { // a tab or a window is not a pane tec-h can split later
		f.out = "tab id 3 of window id 5"
		if id, _, err := Open("t1", "local", "", w, "", false); err != nil || id != "" {
			t.Errorf("where %d: %q %v", w, id, err)
		}
	}
}

func TestPlaceAfterLastGone(t *testing.T) {
	f := setup(t, "ghostty")
	f.out = "fallback:T-9"
	id, fell, err := Open("t1", "local", "", AfterLastRight, "T-1", false)
	if err != nil || !fell || id != "T-9" {
		t.Fatalf("got %q %v %v, want T-9 fell back", id, fell, err)
	}
}

func TestPlaceAfterLastRefused(t *testing.T) {
	f := setup(t, "ghostty")
	f.err, f.out = errors.New("exit status 1"), "execution error: Not authorized to send Apple events to Ghostty. (-1743)"
	id, fell, err := Open("t1", "local", "", AfterLastDown, "T-1", false)
	if err == nil || !strings.Contains(err.Error(), "Ghostty refused") || fell || id != "" {
		t.Fatalf("got %q %v %v", id, fell, err)
	}
	if f.n != 1 {
		t.Fatalf("runScript ran %d times, want 1 (no fallback call)", f.n)
	}
}

// The scripts must be valid AppleScript with Ghostty's dictionary loaded (syntax only: an unknown enum word still compiles);
// compiling sends Ghostty nothing.
func TestScriptsCompile(t *testing.T) {
	if _, err := exec.LookPath("osacompile"); err != nil || !ghosttyInstalled() {
		t.Skip("needs osacompile and Ghostty")
	}
	for _, inside := range []bool{true, false} {
		for _, w := range wheres {
			s, err := script(exe, "t1", "local", "/p", w, "T-1", inside, false)
			if err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("osacompile", "-o", t.TempDir()+"/s.scpt", "-e", s).CombinedOutput(); err != nil {
				t.Errorf("where %d inside %v: %v %s\n%s", w, inside, err, out, s)
			}
		}
	}
}

// hostile values: the AppleScript string literal must decode back to exactly the shell command,
// and no unescaped quote may end the literal early.
var hostile = []string{
	`/tmp/it's a "dir"/tec-h`,
	`/tmp/$(touch pwned)/tec-h`,
	"/tmp/`touch pwned`/tec-h",
	`/tmp/back\slash\"/tec-h`,
	`/tmp/end\`,
	`/tmp/" & (do shell script "touch pwned") & "/tec-h`,
}

func TestInjectionLiteralRoundTrip(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("osascript is macOS only")
	}
	for _, path := range hostile {
		for _, w := range wheres {
			for _, ro := range []bool{false, true} {
				s, err := script(path, "t1", "local", "", w, "T-1", true, ro)
				if err != nil {
					t.Fatal(err)
				}
				lit := strings.TrimSuffix(strings.TrimPrefix(strings.Split(s, "\n")[1], "\tset cfg to new surface configuration from {command:"), "}")
				// Only evaluate the literal: Ghostty is never contacted.
				out, err := exec.Command("osascript", "-e", "return "+lit).Output()
				if err != nil {
					t.Fatalf("path %q: osascript: %v", path, err)
				}
				want := shellQuote(path) + " " + shellQuote("t1") + " --machine " + shellQuote("local") + map[bool]string{true: " --read-only"}[ro]
				if got := strings.TrimSuffix(string(out), "\n"); got != want {
					t.Errorf("path %q where %d read-only %v: literal decodes to %q, want %q", path, w, ro, got, want)
				}
			}
		}
	}
}

func TestInjectionShellRoundTrip(t *testing.T) {
	for _, path := range hostile {
		for _, ro := range []bool{false, true} {
			cmd := shellQuote(path) + " " + shellQuote("t1") + map[bool]string{true: " --read-only"}[ro]
			// sh -c re-parses the command the way Ghostty will: every part must arrive as one argv word.
			out, err := exec.Command("sh", "-c", `printf '%s\n' `+cmd).Output()
			if err != nil {
				t.Fatal(err)
			}
			if got, want := string(out), path+"\nt1\n"+map[bool]string{true: "--read-only\n"}[ro]; got != want {
				t.Errorf("path %q read-only %v: sh sees %q", path, ro, got)
			}
		}
	}
}

func TestScriptEscapesHostileExecutable(t *testing.T) {
	for _, w := range wheres {
		for _, ro := range []bool{false, true} {
			got, err := script(`/tmp/" & (do shell script "x") & "/tec-h`, "t1", "local", "/p/it's", w, "T-1", true, ro)
			if err != nil {
				t.Fatal(err)
			}
			cfg := strings.Split(got, "\n")[1]
			if n := strings.Count(regexp.MustCompile(`\\.`).ReplaceAllString(cfg, ""), `"`); n != 2 {
				t.Fatalf("where %d: %d unescaped quotes in %s, want 2 (the literal's own)", w, n, cfg)
			}
		}
	}
}

type fakeRun struct {
	script string
	out    string
	err    error
	n      int // runs
}

func (f *fakeRun) run(s string) ([]byte, error) { f.script = s; f.n++; return []byte(f.out), f.err }

func setup(t *testing.T, term string) *fakeRun {
	t.Helper()
	f := &fakeRun{}
	oldRun, oldExe, oldApp := runScript, executable, ghosttyInstalled
	runScript, executable, ghosttyInstalled = f.run, func() (string, error) { return exe, nil }, func() bool { return true }
	t.Setenv("TERM_PROGRAM", term)
	t.Cleanup(func() { runScript, executable, ghosttyInstalled = oldRun, oldExe, oldApp })
	return f
}

func TestOpenUsesGhosttyEnv(t *testing.T) {
	f := setup(t, "ghostty")
	if _, _, err := Open("t1", "local", "/p", Split, "", false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.script, "split (first terminal whose id is t3cId)") || !strings.Contains(f.script, "focus (first terminal whose id is t3cId)") {
		t.Fatalf("inside ghostty: %s", f.script)
	}
	f = setup(t, "iTerm.app")
	if _, _, err := Open("t1", "local", "/p", Split, "", false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.script, "new window with configuration cfg") {
		t.Fatalf("outside ghostty: %s", f.script)
	}
}

func TestOpenErrors(t *testing.T) {
	f := setup(t, "ghostty")
	ghosttyInstalled = func() bool { return false }
	if _, _, err := Open("t1", "local", "", Tab, "", false); err == nil || err.Error() != "Ghostty not found" {
		t.Fatalf("missing app: %v", err)
	}
	ghosttyInstalled = func() bool { return true }
	f.err, f.out = errors.New("exit status 1"), "execution error: Not authorized to send Apple events to Ghostty. (-1743)"
	_, _, err := Open("t1", "local", "", Tab, "", false)
	if err == nil || !strings.Contains(err.Error(), "allow tec-h in System Settings → Privacy → Automation") {
		t.Fatalf("permission: %v", err)
	}
	f.out = "execution error: something else (-1)"
	_, _, err = Open("t1", "local", "", Tab, "", false)
	if err == nil || !strings.Contains(err.Error(), "something else") {
		t.Fatalf("other: %v", err)
	}
	if _, _, err := Open("bad id", "local", "", Tab, "", false); err == nil {
		t.Fatal("bad id accepted")
	}
}
