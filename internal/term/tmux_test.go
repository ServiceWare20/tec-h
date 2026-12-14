package term

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakeTmux struct {
	calls [][]string
	reply func(args []string) ([]byte, error)
}

func (f *fakeTmux) run(args ...string) ([]byte, error) {
	cp := append([]string(nil), args...)
	f.calls = append(f.calls, cp)
	if f.reply != nil {
		return f.reply(cp)
	}
	return []byte("%9\n"), nil
}

func setupTmux(t *testing.T, ownPane string, reply func([]string) ([]byte, error)) *fakeTmux {
	t.Helper()
	f := &fakeTmux{reply: reply}
	oldRun, oldEnv := runTmux, getenv
	runTmux = f.run
	getenv = func(k string) string {
		if k == "TMUX_PANE" {
			return ownPane
		}
		return ""
	}
	t.Cleanup(func() { runTmux, getenv = oldRun, oldEnv })
	return f
}

func TestTmuxCalls(t *testing.T) {
	argv := []string{"/opt/tec-h/tec-h", "t1", "--machine", "devbox", "--project", "/home/x/p"}
	cases := []struct {
		name      string
		where     string
		after     string
		reply     func([]string) ([]byte, error)
		wantCalls [][]string
		wantPane  string
		wantFell  bool
	}{
		{
			name:  "right",
			where: "right",
			wantCalls: [][]string{
				{"split-window", "-d", "-h", "-t", "%0", "-P", "-F", "#{pane_id}", "--", "/opt/tec-h/tec-h", "t1", "--machine", "devbox", "--project", "/home/x/p"},
			},
			wantPane: "%9",
		},
		{
			name:  "down",
			where: "down",
			wantCalls: [][]string{
				{"split-window", "-d", "-v", "-t", "%0", "-P", "-F", "#{pane_id}", "--", "/opt/tec-h/tec-h", "t1", "--machine", "devbox", "--project", "/home/x/p"},
			},
			wantPane: "%9",
		},
		{
			name:  "last-down",
			where: "last-down",
			after: "%2",
			reply: func(args []string) ([]byte, error) {
				if args[0] == "display-message" {
					return []byte("%2\n"), nil
				}
				return []byte("%5\n"), nil
			},
			wantCalls: [][]string{
				{"display-message", "-p", "-t", "%2", "#{pane_id}"},
				{"split-window", "-d", "-v", "-t", "%2", "-P", "-F", "#{pane_id}", "--", "/opt/tec-h/tec-h", "t1", "--machine", "devbox", "--project", "/home/x/p"},
			},
			wantPane: "%5",
		},
		{
			name:  "last-right",
			where: "last-right",
			after: "%2",
			reply: func(args []string) ([]byte, error) {
				if args[0] == "display-message" {
					return []byte("%2\n"), nil
				}
				return []byte("%6\n"), nil
			},
			wantCalls: [][]string{
				{"display-message", "-p", "-t", "%2", "#{pane_id}"},
				{"split-window", "-d", "-h", "-t", "%2", "-P", "-F", "#{pane_id}", "--", "/opt/tec-h/tec-h", "t1", "--machine", "devbox", "--project", "/home/x/p"},
			},
			wantPane: "%6",
		},
		{
			name:  "tab",
			where: "tab",
			reply: func(args []string) ([]byte, error) {
				if args[0] == "display-message" {
					return []byte("@4\n"), nil
				}
				return nil, nil
			},
			wantCalls: [][]string{
				{"display-message", "-p", "-t", "%0", "#{window_id}"},
				{"new-window", "-d", "-a", "-t", "@4", "--", "/opt/tec-h/tec-h", "t1", "--machine", "devbox", "--project", "/home/x/p"},
			},
			wantPane: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := setupTmux(t, "%0", c.reply)
			pane, fell, err := OpenTmux(argv, c.where, c.after)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if pane != c.wantPane || fell != c.wantFell {
				t.Errorf("got (%q, %v), want (%q, %v)", pane, fell, c.wantPane, c.wantFell)
			}
			if !reflect.DeepEqual(f.calls, c.wantCalls) {
				t.Errorf("calls:\n got  %q\n want %q", f.calls, c.wantCalls)
			}
		})
	}
}

func TestTmuxTabBadWindowID(t *testing.T) {
	argv := []string{"/opt/tec-h/tec-h", "t1", "--machine", "local"}
	for _, out := range []string{"%0\n", "@4;x\n", ""} {
		f := setupTmux(t, "%0", func(args []string) ([]byte, error) {
			return []byte(out), nil
		})
		_, _, err := OpenTmux(argv, "tab", "")
		if err == nil {
			t.Errorf("window_id %q: want error", out)
		}
		if len(f.calls) != 1 {
			t.Errorf("window_id %q: got %d calls, want 1", out, len(f.calls))
		}
	}
}

func TestTmuxAfterLastGone(t *testing.T) {
	argv := []string{"/opt/tec-h/tec-h", "t1", "--machine", "local"}
	for _, tc := range []struct {
		name string
		out  string
		err  error
	}{
		{"exit error", "can't find pane: %2\n", errors.New("exit status 1")},
		{"empty output exit 0 (tmux 3.7c)", "\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupTmux(t, "%0", func(args []string) ([]byte, error) {
				if args[0] == "display-message" {
					return []byte(tc.out), tc.err
				}
				return []byte("%8\n"), nil
			})
			pane, fell, err := OpenTmux(argv, "last-right", "%2")
			if err != nil || !fell || pane != "%8" {
				t.Fatalf("got (%q, %v, %v), want (%%8, true, nil)", pane, fell, err)
			}
			want := [][]string{
				{"display-message", "-p", "-t", "%2", "#{pane_id}"},
				{"split-window", "-d", "-v", "-t", "%0", "-P", "-F", "#{pane_id}", "--", "/opt/tec-h/tec-h", "t1", "--machine", "local"},
			}
			if !reflect.DeepEqual(f.calls, want) {
				t.Errorf("calls:\n got  %q\n want %q", f.calls, want)
			}
		})
	}
}

func TestTmuxAfterLastBadID(t *testing.T) {
	argv := []string{"/opt/tec-h/tec-h", "t1", "--machine", "local"}
	for _, bad := range []string{"%1; kill-server", "", "2", "@1"} {
		f := setupTmux(t, "%0", nil)
		_, _, err := OpenTmux(argv, "last-down", bad)
		if err == nil {
			t.Errorf("afterPane %q: want error", bad)
		}
		if len(f.calls) != 0 {
			t.Errorf("afterPane %q: %d calls, want 0", bad, len(f.calls))
		}
	}
}

func TestTmuxWindowRefused(t *testing.T) {
	f := setupTmux(t, "%0", nil)
	_, _, err := OpenTmux([]string{"/opt/tec-h/tec-h", "t1", "--machine", "local"}, "window", "")
	if err == nil || err.Error() != "tmux cannot open a window" {
		t.Fatalf("err = %v, want tmux cannot open a window", err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls = %d, want 0", len(f.calls))
	}
}

func TestTmuxArgvHostile(t *testing.T) {
	cases := []struct {
		proj     string
		wantProj string
		ro       bool
	}{
		{"/a b/'$(x)'", "/a b/'$(x)'", false},
		{"/w/a;", `/w/a\;`, false},
		{"/w/a;", `/w/a\;`, true},
		{`/w/a\;`, `/w/a\\;`, false},
		{"a;b", "a;b", true},
	}
	for _, c := range cases {
		argv, err := Argv("/opt/tec-h/tec-h", "t1", "devbox", c.proj, c.ro)
		if err != nil {
			t.Fatalf("Argv(%q): %v", c.proj, err)
		}
		f := setupTmux(t, "%0", nil)
		if _, _, err := OpenTmux(argv, "right", ""); err != nil {
			t.Fatalf("OpenTmux(%q): %v", c.proj, err)
		}
		if len(f.calls) != 1 {
			t.Fatalf("calls = %d", len(f.calls))
		}
		call := f.calls[0]
		wantTail := []string{"--", "/opt/tec-h/tec-h", "t1", "--machine", "devbox", "--project", c.wantProj}
		if c.ro {
			wantTail = append(wantTail, "--read-only")
		}
		gotTail := call[len(call)-len(wantTail):]
		if !reflect.DeepEqual(gotTail, wantTail) {
			t.Errorf("proj=%q ro=%v:\n got  %q\n want %q", c.proj, c.ro, gotTail, wantTail)
		}
	}
}

func findFakeT3C(t *testing.T) string {
	t.Helper()
	candidates := []string{}
	if p := os.Getenv("T3C_FAKE_T3C"); p != "" {
		candidates = append(candidates, p)
	}
	candidates = append(candidates,
		filepath.Join("..", "..", "testdata", "fake-tec-h"),
		filepath.Join(filepath.Dir(os.Args[0]), "fake-tec-h"),
	)
	for _, p := range candidates {
		abs, err := filepath.Abs(p)
		if err == nil {
			if st, err := os.Stat(abs); err == nil && !st.IsDir() {
				return abs
			}
		}
	}
	t.Fatalf("fake-tec-h not found in %v", candidates)
	return ""
}

func waitForFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(path)
		if err == nil {
			return string(b)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
	return ""
}

func TestTmuxReal(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	fake := findFakeT3C(t)
	outDir := t.TempDir()
	sock := fmt.Sprintf("tec-h-test-%d", os.Getpid())
	t.Setenv("T3C_FAKE_OUT", outDir)
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")

	tmuxCmd := func(args ...string) string {
		t.Helper()
		full := append([]string{"-L", sock, "-f", "/dev/null"}, args...)
		out, err := exec.Command("tmux", full...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command("tmux", "-L", sock, "kill-server").Run()
	})

	tmuxCmd("new-session", "-d", "-x", "200", "-y", "50", "sleep", "60")
	sockPath := tmuxCmd("display-message", "-p", "#{socket_path},#{pid},0")
	ownPane := tmuxCmd("display-message", "-p", "#{pane_id}")
	ownWinIdx := tmuxCmd("display-message", "-p", "#{window_index}")
	t.Setenv("TMUX", sockPath)
	t.Setenv("TMUX_PANE", ownPane)

	argv1, err := Argv(fake, "t1", "devbox", "/w/a;", true)
	if err != nil {
		t.Fatal(err)
	}
	pRight, fell, err := OpenTmux(argv1, "right", "")
	if err != nil || fell || pRight == "" {
		t.Fatalf("right: pane=%q fell=%v err=%v", pRight, fell, err)
	}
	got1 := waitForFile(t, filepath.Join(outDir, pRight))
	if want1 := strings.Join(argv1[1:], "\n") + "\n"; got1 != want1 {
		t.Errorf("argv1 mismatch:\n got  %q\n want %q", got1, want1)
	}

	argv2, err := Argv(fake, "t2", "devbox", `/w/a\;`, false)
	if err != nil {
		t.Fatal(err)
	}
	pDown, fell, err := OpenTmux(argv2, "down", "")
	if err != nil || fell || pDown == "" {
		t.Fatalf("down: pane=%q fell=%v err=%v", pDown, fell, err)
	}
	got2 := waitForFile(t, filepath.Join(outDir, pDown))
	if want2 := strings.Join(argv2[1:], "\n") + "\n"; got2 != want2 {
		t.Errorf("argv2 mismatch:\n got  %q\n want %q", got2, want2)
	}

	pLastDown, fell, err := OpenTmux(argv2, "last-down", pDown)
	if err != nil || fell || pLastDown == "" {
		t.Fatalf("last-down: pane=%q fell=%v err=%v", pLastDown, fell, err)
	}

	panes := strings.Split(tmuxCmd("list-panes", "-F", "#{pane_id} #{pane_active}"), "\n")
	if len(panes) != 4 {
		t.Fatalf("want 4 panes, got %d: %v", len(panes), panes)
	}
	activeOwn := false
	for _, line := range panes {
		if line == ownPane+" 1" {
			activeOwn = true
		}
	}
	if !activeOwn {
		t.Errorf("own pane %s not active: %v", ownPane, panes)
	}

	tmuxCmd("kill-pane", "-t", pRight)
	pFallback, fell, err := OpenTmux(argv2, "last-right", pRight)
	if err != nil || !fell || pFallback == "" {
		t.Fatalf("last-right after kill: pane=%q fell=%v err=%v", pFallback, fell, err)
	}

	winBefore := len(strings.Split(tmuxCmd("list-windows", "-F", "#{window_id}"), "\n"))
	tabPane, fell, err := OpenTmux(argv2, "tab", "")
	if err != nil || fell || tabPane != "" {
		t.Fatalf("tab: pane=%q fell=%v err=%v", tabPane, fell, err)
	}
	winLines := strings.Split(tmuxCmd("list-windows", "-F", "#{window_index} #{window_active}"), "\n")
	if len(winLines) != winBefore+1 {
		t.Fatalf("windows count = %d, want %d: %v", len(winLines), winBefore+1, winLines)
	}
	if curWin := tmuxCmd("display-message", "-p", "#{window_index}"); curWin != ownWinIdx {
		t.Errorf("active window changed to %s, want %s", curWin, ownWinIdx)
	}
	if curPane := tmuxCmd("display-message", "-p", "#{pane_id}"); curPane != ownPane {
		t.Errorf("active pane changed to %s, want %s", curPane, ownPane)
	}
	// New window index is ownWinIdx + 1.
	var ownNum int
	fmt.Sscanf(ownWinIdx, "%d", &ownNum)
	wantNext := fmt.Sprintf("%d 0", ownNum+1)
	foundNext := false
	for _, l := range winLines {
		if l == wantNext {
			foundNext = true
		}
	}
	if !foundNext {
		t.Errorf("new window not at index %d (inactive): %v", ownNum+1, winLines)
	}
}
