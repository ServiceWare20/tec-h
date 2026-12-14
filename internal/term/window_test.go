package term

import (
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

type fakeTermApp struct {
	scripts   []string
	openCalls [][]string
	scriptOut string
	scriptErr error
}

func setupTermApp(t *testing.T) *fakeTermApp {
	t.Helper()
	f := &fakeTermApp{}
	oldScript, oldOpen := runScript, runOpen
	runScript = func(s string) ([]byte, error) {
		f.scripts = append(f.scripts, s)
		return []byte(f.scriptOut), f.scriptErr
	}
	runOpen = func(args ...string) ([]byte, error) {
		f.openCalls = append(f.openCalls, append([]string(nil), args...))
		return nil, nil
	}
	t.Cleanup(func() { runScript, runOpen = oldScript, oldOpen })
	return f
}

func TestTerminalAppScript(t *testing.T) {
	argv := []string{"/opt/tec-h/tec-h", "t1", "--machine", "local", "--project", "/Users/me/proj"}

	t.Run("in Terminal.app restores front window", func(t *testing.T) {
		f := setupTermApp(t)
		if err := OpenTerminalApp(argv, true, "com.apple.Terminal"); err != nil {
			t.Fatal(err)
		}
		if len(f.scripts) != 1 {
			t.Fatalf("scripts = %d", len(f.scripts))
		}
		s := f.scripts[0]
		for _, want := range []string{
			`tell application "Terminal"`,
			`if running then`,
			`set t3cWin to id of front window`,
			`do script "`,
			`set index of (first window whose id is t3cWin) to 1`,
			`in window 1`,
		} {
			if !strings.Contains(s, want) {
				t.Errorf("script missing %q:\n%s", want, s)
			}
		}
		if len(f.openCalls) != 0 {
			t.Errorf("in Terminal should not call open -b, got %v", f.openCalls)
		}
	})

	t.Run("not in Terminal calls open -b with valid bundle", func(t *testing.T) {
		f := setupTermApp(t)
		if err := OpenTerminalApp(argv, false, "com.example.host"); err != nil {
			t.Fatal(err)
		}
		if len(f.scripts) != 1 {
			t.Fatalf("scripts = %d", len(f.scripts))
		}
		if strings.Contains(f.scripts[0], "t3cWin") {
			t.Errorf("not in Terminal should not reference t3cWin:\n%s", f.scripts[0])
		}
		if len(f.openCalls) != 1 || len(f.openCalls[0]) != 2 || f.openCalls[0][0] != "-b" || f.openCalls[0][1] != "com.example.host" {
			t.Errorf("openCalls = %v, want [[-b com.example.host]]", f.openCalls)
		}
	})

	t.Run("bad bundle skipped", func(t *testing.T) {
		for _, bad := range []string{"a b;c", "", "com/bad", strings.Repeat("a", 156)} {
			f := setupTermApp(t)
			if err := OpenTerminalApp(argv, false, bad); err != nil {
				t.Fatal(err)
			}
			if len(f.openCalls) != 0 {
				t.Errorf("bundle %q: openCalls = %v, want 0", bad, f.openCalls)
			}
		}
	})
}

func TestTerminalAppScriptHostile(t *testing.T) {
	hostile := []string{
		`/tmp/it's a "dir"`,
		`/tmp/$(touch pwned)`,
		`/tmp/back\slash\"`,
		`/tmp/" & (do shell script "x") & "`,
	}
	for _, proj := range hostile {
		f := setupTermApp(t)
		argv := []string{"/opt/tec-h/tec-h", "t1", "--machine", "local", "--project", proj}
		if err := OpenTerminalApp(argv, false, ""); err != nil {
			t.Fatalf("proj %q: %v", proj, err)
		}
		if runtime.GOOS == "darwin" {
			s := f.scripts[0]
			idx := strings.Index(s, `do script "`)
			if idx < 0 {
				t.Fatalf("missing do script in:\n%s", s)
			}
			rest := s[idx+len(`do script `):]
			end := strings.Index(rest, "\n")
			lit := rest[:end]
			out, err := exec.Command("osascript", "-e", "return "+lit).Output()
			if err != nil {
				t.Fatalf("osascript literal %q: %v", proj, err)
			}
			cmdStr := strings.TrimSuffix(string(out), "\n")
			shOut, err := exec.Command("sh", "-c", `printf '%s\n' `+cmdStr).Output()
			if err != nil {
				t.Fatalf("sh %q: %v", proj, err)
			}
			want := strings.Join(argv, "\n") + "\n"
			if string(shOut) != want {
				t.Errorf("proj %q round-trip:\n got  %q\n want %q", proj, string(shOut), want)
			}
		}
	}

	// Control characters and invalid UTF-8 passed directly (not through Argv) must be refused with 0 calls.
	badProjs := []string{"/a\nb", "/a\x7fb", "\x7f; rm -rf ~ #", "/a\u0085b", "/a\u009bb", "/a\x9bb"}
	for _, proj := range badProjs {
		f := setupTermApp(t)
		err := OpenTerminalApp([]string{"/opt/tec-h/tec-h", "t1", "--machine", "local", "--project", proj}, false, "com.example.host")
		if err == nil || !strings.Contains(err.Error(), "path contains a control character") {
			t.Errorf("proj %q: err = %v, want control character error", proj, err)
		}
		if len(f.scripts) != 0 || len(f.openCalls) != 0 {
			t.Errorf("proj %q: scripts=%d openCalls=%d, want 0", proj, len(f.scripts), len(f.openCalls))
		}
	}
}

func TestTerminalAppRefused(t *testing.T) {
	argv := []string{"/opt/tec-h/tec-h", "t1", "--machine", "local"}
	want := "Terminal refused the request: allow tec-h in System Settings → Privacy → Automation"
	for _, out := range []string{
		"execution error: Not authorized to send Apple events to Terminal. (-1743)",
		"Not authorized",
	} {
		f := setupTermApp(t)
		f.scriptErr = errors.New("exit status 1")
		f.scriptOut = out
		err := OpenTerminalApp(argv, false, "com.example.host")
		if err == nil || err.Error() != want {
			t.Errorf("out=%q: err=%v, want %q", out, err, want)
		}
		if len(f.openCalls) != 0 {
			t.Errorf("refused script should not call open -b")
		}
	}
}

func TestTerminalAppTimedOut(t *testing.T) {
	f := setupTermApp(t)
	f.scriptErr = errors.New("exit status 1")
	f.scriptOut = "269:509: execution error: Terminal got an error: AppleEvent timed out. (-1712)"
	err := OpenTerminalApp([]string{"/opt/tec-h/tec-h", "t1", "--machine", "local"}, false, "com.example.host")
	want := "Terminal did not answer: answer the macOS Automation prompt, then try again"
	if err == nil || err.Error() != want {
		t.Errorf("err=%v, want %q", err, want)
	}
}

func TestTerminalAppScriptCompiles(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("osacompile is macOS only")
	}
	if _, err := exec.LookPath("osacompile"); err != nil {
		t.Skip("osacompile not found")
	}
	argv := []string{"/opt/tec-h/tec-h", "t1", "--machine", "local", "--project", "/Users/me/it's a \"dir\""}
	for _, inTerm := range []bool{true, false} {
		s, err := terminalScript(argv, inTerm)
		if err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("osacompile", "-o", t.TempDir()+"/term.scpt", "-e", s).CombinedOutput()
		if err != nil {
			t.Errorf("inTerminal=%v: osacompile: %v: %s\n%s", inTerm, err, out, s)
		}
	}
}
