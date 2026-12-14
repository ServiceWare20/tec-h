package term

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTmuxTERM(t *testing.T) {
	cases := []struct {
		name      string
		cur       string
		known     map[string]bool
		wantUse   string
		wantOK    bool
		forbidArg string
	}{
		{
			name:    "xterm-ghostty unknown falls back to xterm-256color",
			cur:     "xterm-ghostty",
			known:   map[string]bool{"xterm-256color": true},
			wantUse: "xterm-256color", wantOK: true,
		},
		{
			name:    "xterm-ghostty known uses itself",
			cur:     "xterm-ghostty",
			known:   map[string]bool{"xterm-ghostty": true, "xterm-256color": true},
			wantUse: "xterm-ghostty", wantOK: true,
		},
		{
			name:   "dumb refused",
			cur:    "dumb",
			known:  map[string]bool{"dumb": true, "xterm-256color": true},
			wantOK: false,
		},
		{
			name:   "empty refused",
			cur:    "",
			known:  map[string]bool{"xterm-256color": true},
			wantOK: false,
		},
		{
			name:      "hostile TERM rejected by regex, falls back",
			cur:       "x;rm -rf ~",
			known:     map[string]bool{"xterm-256color": true},
			wantUse:   "xterm-256color",
			wantOK:    true,
			forbidArg: "x;rm -rf ~",
		},
		{
			name:      "-V rejected by regex, falls back",
			cur:       "-V",
			known:     map[string]bool{"xterm-256color": true, "-V": true},
			wantUse:   "xterm-256color",
			wantOK:    true,
			forbidArg: "-V",
		},
		{
			name:   "nothing known refused",
			cur:    "xterm-ghostty",
			known:  map[string]bool{},
			wantOK: false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			has := func(name string) bool {
				if c.forbidArg != "" && name == c.forbidArg {
					t.Errorf("has called with forbidden arg %q", name)
				}
				return c.known[name]
			}
			gotUse, gotOK := TmuxTERM(c.cur, has)
			if gotUse != c.wantUse || gotOK != c.wantOK {
				t.Errorf("TmuxTERM(%q) = (%q, %v), want (%q, %v)", c.cur, gotUse, gotOK, c.wantUse, c.wantOK)
			}
		})
	}
}

func TestHasTerminfoReal(t *testing.T) {
	if _, err := exec.LookPath("infocmp"); err != nil {
		t.Skip("infocmp not on PATH")
	}
	if !hasTerminfo("xterm-256color") {
		t.Error("expected xterm-256color to have terminfo")
	}
	if hasTerminfo("tec-h-no-such-term") {
		t.Error("expected tec-h-no-such-term to have no terminfo")
	}
	if hasTerminfo("-V") {
		t.Error("expected -V to return false (infocmp -- -V)")
	}
}

func setupStart(t *testing.T, reply func([]string) ([]byte, error)) *fakeTmux {
	t.Helper()
	f := setupTmux(t, "", reply)
	oldStat := statFile
	statFile = func(string) (os.FileInfo, error) { return nil, nil }
	t.Cleanup(func() { statFile = oldStat })
	return f
}

func TestStartTmuxNew(t *testing.T) {
	f := setupStart(t, func(args []string) ([]byte, error) {
		return []byte("can't find session: tec-h\n"), errors.New("exit status 1")
	})
	argv := []string{"/opt/tec-h/tec-h", "t1", "--machine", "devbox", "--project", "/home/x/p"}
	got, err := StartTmux(argv)
	if err != nil {
		t.Fatal(err)
	}
	wantCalls := [][]string{{"has-session", "-t", "=tec-h"}, {"has-session", "-t", "=t3c"}} // alias: t3c
	if !reflect.DeepEqual(f.calls, wantCalls) {
		t.Errorf("calls = %q, want %q", f.calls, wantCalls)
	}
	want := []string{"tmux", "new-session", "-s", "tec-h", "--", "/opt/tec-h/tec-h", "t1", "--machine", "devbox", "--project", "/home/x/p"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestStartTmuxExisting(t *testing.T) {
	f := setupStart(t, func(args []string) ([]byte, error) {
		return nil, nil
	})
	argv := []string{"/opt/tec-h/tec-h", "t1", "--machine", "devbox"}
	got, err := StartTmux(argv)
	if err != nil {
		t.Fatal(err)
	}
	wantCalls := [][]string{
		{"has-session", "-t", "=tec-h"},
		{"new-window", "-t", "=tec-h:", "--", "/opt/tec-h/tec-h", "t1", "--machine", "devbox"},
	}
	if !reflect.DeepEqual(f.calls, wantCalls) {
		t.Errorf("calls = %q, want %q", f.calls, wantCalls)
	}
	want := []string{"tmux", "attach-session", "-t", "=tec-h"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestStartTmuxOldSession(t *testing.T) {
	f := setupStart(t, func(args []string) ([]byte, error) {
		if args[0] == "has-session" && args[2] == "=tec-h" {
			return []byte("can't find session: tec-h\n"), errors.New("exit status 1")
		}
		return nil, nil
	})
	got, err := StartTmux([]string{"/opt/tec-h/tec-h", "t1", "--machine", "devbox"})
	if err != nil {
		t.Fatal(err)
	}
	wantCalls := [][]string{
		{"has-session", "-t", "=tec-h"},
		{"has-session", "-t", "=t3c"}, // alias: t3c
		{"new-window", "-t", "=t3c:", "--", "/opt/tec-h/tec-h", "t1", "--machine", "devbox"}, // alias: t3c
	}
	if !reflect.DeepEqual(f.calls, wantCalls) {
		t.Errorf("calls = %q, want %q", f.calls, wantCalls)
	}
	if want := []string{"tmux", "attach-session", "-t", "=t3c"}; !reflect.DeepEqual(got, want) { // alias: t3c
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestStartTmuxNewWindowFails(t *testing.T) {
	setupStart(t, func(args []string) ([]byte, error) {
		if args[0] == "new-window" {
			return []byte("no space for new window\n"), errors.New("exit status 1")
		}
		return nil, nil
	})
	got, err := StartTmux([]string{"/opt/tec-h/tec-h", "t1", "--machine", "devbox"})
	if got != nil || err == nil || err.Error() != "tmux: no space for new window" {
		t.Fatalf("got (%v, %v), want (nil, tmux: no space for new window)", got, err)
	}
}

func TestStartTmuxHostile(t *testing.T) {
	for _, bad := range []string{"/a\x7fb", "/a\u009bb", "/a\x9bb"} {
		f := setupStart(t, nil)
		_, err := StartTmux([]string{"/opt/tec-h/tec-h", "t1", "--machine", "devbox", "--project", bad})
		if err == nil || !strings.Contains(err.Error(), "path contains a control character") {
			t.Errorf("bad %q: err = %v", bad, err)
		}
		if len(f.calls) != 0 {
			t.Errorf("bad %q: %d calls, want 0", bad, len(f.calls))
		}
	}
	// /w/a; arrives as /w/a\; in both new-session and new-window shapes.
	argv := []string{"/opt/tec-h/tec-h", "t1", "--machine", "devbox", "--project", "/w/a;"}
	setupStart(t, func(args []string) ([]byte, error) { return nil, errors.New("no session") })
	got, err := StartTmux(argv)
	if err != nil {
		t.Fatal(err)
	}
	if got[len(got)-1] != `/w/a\;` {
		t.Errorf("new-session last arg = %q, want /w/a\\;", got[len(got)-1])
	}
	f := setupStart(t, func(args []string) ([]byte, error) { return nil, nil })
	if _, err := StartTmux(argv); err != nil {
		t.Fatal(err)
	}
	nw := f.calls[1]
	if nw[len(nw)-1] != `/w/a\;` {
		t.Errorf("new-window last arg = %q, want /w/a\\;", nw[len(nw)-1])
	}
}

func TestStartTmuxBare(t *testing.T) {
	exe := "/tmp/my dir/tec-h"
	setupStart(t, func(args []string) ([]byte, error) { return nil, errors.New("no session") })
	got, err := StartTmux([]string{exe})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"tmux", "new-session", "-s", "tec-h", "--", "/bin/sh", "-c", `exec "$0"`, exe}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("new-session bare:\n got  %q\n want %q", got, want)
	}

	f := setupStart(t, func(args []string) ([]byte, error) { return nil, nil })
	got, err = StartTmux([]string{exe})
	if err != nil {
		t.Fatal(err)
	}
	wantNW := []string{"new-window", "-t", "=tec-h:", "--", "/bin/sh", "-c", `exec "$0"`, exe}
	if !reflect.DeepEqual(f.calls[1], wantNW) {
		t.Errorf("new-window bare:\n got  %q\n want %q", f.calls[1], wantNW)
	}
	if !reflect.DeepEqual(got, []string{"tmux", "attach-session", "-t", "=tec-h"}) {
		t.Errorf("attach = %q", got)
	}
}

func TestStartTmuxMissingExe(t *testing.T) {
	f := setupTmux(t, "", nil)
	missing := filepath.Join(t.TempDir(), "tec-h-gone")
	_, err := StartTmux([]string{missing, "t1", "--machine", "devbox"})
	want := "tec-h's binary moved: run tmux new -A -s tec-h tec-h"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls = %d, want 0", len(f.calls))
	}
}

func TestStartTmuxReal(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	fake := findFakeT3C(t)
	// t.TempDir is too long for tmux's socket path on macOS (sun_path is 104 bytes).
	tmuxDir, err := os.MkdirTemp("/tmp", "tec-h")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmuxDir) })
	outDir := t.TempDir()
	t.Setenv("TMUX_TMPDIR", tmuxDir)
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("T3C_FAKE_OUT", outDir)

	tmuxCmd := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command("tmux", "kill-server").Run()
	})

	// (1) only session tec-h-old exists -> exact match misses, returns new-session shape
	tmuxCmd("new-session", "-d", "-s", "tec-h-old", "sleep", "60")
	argv, err := Argv(fake, "t1", "devbox", "/w/a;", false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := StartTmux(argv)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 5 || got[0] != "tmux" || got[1] != "new-session" || got[2] != "-s" || got[3] != "tec-h" {
		t.Fatalf("with only tec-h-old, got %q, want new-session -s tec-h", got)
	}

	// (2) session tec-h exists -> StartTmux adds an active window running fake with /w/a;
	tmuxCmd("new-session", "-d", "-s", "tec-h", "sleep", "60")
	sleepPane := tmuxCmd("display-message", "-t", "=tec-h:", "-p", "#{pane_id}")
	got, err = StartTmux(argv)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"tmux", "attach-session", "-t", "=tec-h"}) {
		t.Fatalf("existing session: got %q", got)
	}
	wins := strings.Split(tmuxCmd("list-windows", "-t", "=tec-h", "-F", "#{window_active} #{pane_id}"), "\n")
	if len(wins) != 2 {
		t.Fatalf("windows = %v, want 2", wins)
	}
	var activePane string
	hasSleep := false
	for _, w := range wins {
		fields := strings.Fields(w)
		if len(fields) >= 2 {
			if fields[0] == "1" {
				activePane = fields[1]
			}
			if fields[0] == "0" && fields[1] == sleepPane {
				hasSleep = true
			}
		}
	}
	if activePane == "" || activePane == sleepPane || !hasSleep {
		t.Fatalf("unexpected windows (sleepPane=%s): %v", sleepPane, wins)
	}
	gotArgv := waitForFile(t, filepath.Join(outDir, activePane))
	if wantArgv := strings.Join(argv[1:], "\n") + "\n"; gotArgv != wantArgv {
		t.Errorf("argv mismatch:\n got  %q\n want %q", gotArgv, wantArgv)
	}

	// (3) no chat: exe path with a space runs via /bin/sh -c 'exec "$0"'
	spaceDir := filepath.Join(t.TempDir(), "my dir")
	if err := os.MkdirAll(spaceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeBytes, err := os.ReadFile(fake)
	if err != nil {
		t.Fatal(err)
	}
	spaceFake := filepath.Join(spaceDir, "fake-tec-h")
	if err := os.WriteFile(spaceFake, fakeBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = StartTmux([]string{spaceFake})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"tmux", "attach-session", "-t", "=tec-h"}) {
		t.Fatalf("bare existing: got %q", got)
	}
	barePane := tmuxCmd("display-message", "-t", "=tec-h:", "-p", "#{pane_id}")
	gotBare := waitForFile(t, filepath.Join(outDir, barePane))
	if gotBare != "" {
		t.Errorf("bare argv file = %q, want empty", gotBare)
	}
}
