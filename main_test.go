package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/data"
	"github.com/ServiceWare20/tec-h/internal/ghostty"
	"github.com/ServiceWare20/tec-h/internal/own"
	"github.com/ServiceWare20/tec-h/internal/term"
	"github.com/ServiceWare20/tec-h/internal/ui"
)

func TestStartNotes(t *testing.T) {
	if got := startNotes("/usr/local/bin/tec-h", nil, nil); len(got) != 0 {
		t.Fatalf("tec-h prints nothing unasked: %q", got)
	}
	got := startNotes("/x/t3c", []string{"/h/.config/t3c"}, errors.New("rename /h/.local/state/t3c: busy")) // alias: t3c
	want := []string{
		"t3c is now tec-h; the alias goes away in v0.3",                                    // alias: t3c
		"tec-h: moved /h/.config/t3c to /h/.config/tec-h; the old name links to it",        // alias: t3c
		"tec-h: could not move a folder to its new name: rename /h/.local/state/t3c: busy", // alias: t3c
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestParseArgs(t *testing.T) {
	cases := []struct {
		args                []string
		cmd, id, mach, proj string
		ro, bad             bool
	}{
		{nil, "tui", "", "", "", false, false},
		{[]string{"data"}, "data", "", "", "", false, false},
		{[]string{"keys"}, "keys", "", "", "", false, false},
		{[]string{"abc-123"}, "open", "abc-123", "", "", false, false},
		{[]string{"abc", "--machine", "devbox", "--project", "/p q"}, "open", "abc", "devbox", "/p q", false, false},
		{[]string{"abc", "--project=/x", "--machine=devbox"}, "open", "abc", "devbox", "/x", false, false},
		{[]string{"abc", "--machine", "devbox", "--read-only"}, "open", "abc", "devbox", "", true, false},
		{[]string{"--read-only"}, "", "", "", "", false, true},
		{[]string{"--read-only", "--machine", "devbox"}, "", "", "", "", false, true},
		{[]string{"--machine", "devbox"}, "", "", "", "", false, true},
		{[]string{"abc", "--machine"}, "", "", "", "", false, true},
		{[]string{"abc", "--nope", "x"}, "", "", "", "", false, true},
		{[]string{"abc", "def"}, "", "", "", "", false, true},
		{[]string{"data", "extra"}, "", "", "", "", false, true},
		{[]string{"signout"}, "signout", "", "", "", false, false},
		{[]string{"signout", "x"}, "", "", "", "", false, true},
		{[]string{"serve"}, "serve", "", "", "", false, false},
		{[]string{"serve", "x"}, "", "", "", "", false, true},
		{[]string{"update"}, "update", "", "", "", false, false},
		{[]string{"update", "now"}, "", "", "", "", false, true},
		{[]string{"version"}, "version", "", "", "", false, false},
		{[]string{"--version"}, "version", "", "", "", false, false},
		{[]string{"-v"}, "version", "", "", "", false, false},
		{[]string{"--version", "x"}, "", "", "", "", false, true},
		{[]string{"help"}, "help", "", "", "", false, false},
		{[]string{"--help"}, "help", "", "", "", false, false},
		{[]string{"-h"}, "help", "", "", "", false, false},
		{[]string{"-h", "x"}, "", "", "", "", false, true},
		{[]string{"abc", "--help"}, "", "", "", "", false, true},
		{[]string{"setup"}, "setup", "", "", "", false, false},
		{[]string{"setup", "--check"}, "setup", "", "", "", false, false},
		{[]string{"setup", "now"}, "", "", "", "", false, true},
		{[]string{"setup", "--check", "x"}, "", "", "", "", false, true},
		{[]string{"--check"}, "", "", "", "", false, true},
	}
	for _, c := range cases {
		o, err := parseArgs(c.args)
		if (err != nil) != c.bad {
			t.Errorf("%v: err = %v", c.args, err)
			continue
		}
		if c.bad {
			continue
		}
		if o.cmd != c.cmd || o.id != c.id || o.machine != c.mach || o.project != c.proj || o.readOnly != c.ro {
			t.Errorf("%v: got %+v", c.args, o)
		}
	}
}

// signOutFake is this machine's backend for `tec-h signout`: it counts SignOut calls.
type signOutFake struct {
	data.Backend
	n   int
	msg string
	err error
}

func (f *signOutFake) SignIn(ctx context.Context, code string) (data.SignInResult, error) {
	return data.SignInResult{}, nil
}

func (f *signOutFake) SignInAuto(ctx context.Context) (data.SignInResult, error) {
	return data.SignInResult{}, nil
}

func (f *signOutFake) SignOut(ctx context.Context) (string, error) {
	f.n++
	return f.msg, f.err
}

// 0.A.e: `tec-h signout` signs out the machine it runs on; the golden lines are the 1.0.i si-signout frame.
func TestSignOutCommand(t *testing.T) {
	for _, c := range []struct {
		args           []string
		msg            string
		err            error
		calls, code    int
		stdout, stderr string
	}{
		{[]string{"signout"}, "Signed out of T3 (tec-h-4f9a2c)", nil, 1, 0, "Signed out of T3 (tec-h-4f9a2c)\n", ""},
		{[]string{"signout"}, "tec-h is not signed in to T3", nil, 1, 0, "tec-h is not signed in to T3\n", ""},
		{[]string{"signout"}, "", errors.New("tec-h cannot find your home folder; the T3 sign-in needs it"), 1, 1, "", "tec-h: tec-h cannot find your home folder; the T3 sign-in needs it\n"},
		{[]string{"signout", "now"}, "", nil, 0, 2, "", "tec-h: signout takes no arguments\n" + seeHelp},
	} {
		f := &signOutFake{msg: c.msg, err: c.err}
		old := localBackend
		localBackend = func() data.Backend { return f }
		var out, errb bytes.Buffer
		code := run(c.args, strings.NewReader(""), &out, &errb)
		localBackend = old
		if code != c.code || f.n != c.calls || out.String() != c.stdout || errb.String() != c.stderr {
			t.Errorf("%v: exit %d, SignOut %d, stdout %q, stderr %q", c.args, code, f.n, out.String(), errb.String())
		}
	}
}

const seeHelp = "Run tec-h --help to see what tec-h takes.\n"

// ownOnly is this machine's first entry when t3 is not installed: the own backend, which cannot sign in to T3.
type ownOnly struct{ data.Backend }

// `tec-h setup [--check]` reaches runSetup with main.version, the flag, whether stdin is a terminal, and this machine's name.
func TestSetupCommand(t *testing.T) {
	old, oldV := setupCmd, version
	defer func() { setupCmd, version = old, oldV }()
	version = "0.1.0"
	var got []setupOpts
	setupCmd = func(o setupOpts, stdin io.Reader, stdout io.Writer) int { got = append(got, o); return 3 }
	for _, c := range []struct {
		args  []string
		check bool
	}{{[]string{"setup"}, false}, {[]string{"setup", "--check"}, true}} {
		got = nil
		var out, errb bytes.Buffer
		if code := run(c.args, strings.NewReader(""), &out, &errb); code != 3 || len(got) != 1 {
			t.Fatalf("%v: exit %d, calls %d", c.args, code, len(got))
		}
		// a strings.Reader is no terminal, so setup must not ask
		if want := (setupOpts{version: "0.1.0", check: c.check, interactive: false, machine: setupMachine()}); got[0] != want {
			t.Errorf("%v: %+v, want %+v", c.args, got[0], want)
		}
	}
	got = nil
	var out, errb bytes.Buffer
	if code := run([]string{"setup", "now"}, strings.NewReader(""), &out, &errb); code != 2 || got != nil || errb.String() != "tec-h: setup takes only --check\n"+seeHelp {
		t.Errorf("exit %d calls %d stderr %q", code, len(got), errb.String())
	}
}

// R3.1.F: without t3, Machines()[0] is the own entry; signout must not panic on it.
func TestSignOutWithoutT3(t *testing.T) {
	old := localBackend
	localBackend = func() data.Backend { return ownOnly{} }
	defer func() { localBackend = old }()
	var out, errb bytes.Buffer
	if code := run([]string{"signout"}, strings.NewReader(""), &out, &errb); code != 0 || out.String() != "tec-h is not signed in to T3\n" || errb.Len() != 0 {
		t.Fatalf("exit %d stdout %q stderr %q", code, out.String(), errb.String())
	}
}

// main.version reaches data.Version, which the `backends` verb answers to other machines.
func TestRunSetsDataVersion(t *testing.T) {
	oldV, oldD := version, data.Version
	defer func() { version, data.Version = oldV, oldD }()
	version, data.Version = "0.1.0", "dev"
	var out bytes.Buffer
	run([]string{"--version"}, strings.NewReader(""), &out, &out)
	if data.Version != "0.1.0" {
		t.Fatalf("data.Version = %q, want 0.1.0", data.Version)
	}
}

// `tec-h update` runs runUpdate with main.version and the build's release home; parseArgs alone refuses arguments.
func TestUpdateCommand(t *testing.T) {
	old, oldV := updateCmd, version
	defer func() { updateCmd, version = old, oldV }()
	version = "0.1.0"
	var got, gotRepo string
	updateCmd = func(v, repo string, stdout, stderr io.Writer) int {
		got, gotRepo = v, repo
		fmt.Fprintln(stdout, "ran")
		return 7
	}
	var out, errb bytes.Buffer
	if code := run([]string{"update"}, strings.NewReader(""), &out, &errb); code != 7 || got != "0.1.0" || gotRepo != releaseRepo() || out.String() != "ran\n" {
		t.Fatalf("exit %d, version %q, repo %q, stdout %q", code, got, gotRepo, out.String())
	}
	got, out, errb = "", bytes.Buffer{}, bytes.Buffer{}
	if code := run([]string{"update", "now"}, strings.NewReader(""), &out, &errb); code != 2 || got != "" || errb.String() != "tec-h: update takes no arguments\n"+seeHelp {
		t.Fatalf("exit %d, ran %q, stderr %q", code, got, errb.String())
	}
}

func TestVersionCommand(t *testing.T) {
	oldV, oldC := version, commit
	defer func() { version, commit = oldV, oldC }()
	plat := runtime.GOOS + "/" + runtime.GOARCH
	for _, c := range []struct{ v, c, want string }{
		{"0.1.0", "412a7b6", "tec-h v0.1.0 (412a7b6) " + plat}, // goreleaser's {{ .Version }} has no v
		{"v0.1.0-3-g412a7b6-dirty", "412a7b6", "tec-h v0.1.0-3-g412a7b6-dirty (412a7b6) " + plat},
		{"dev", "", "tec-h dev " + plat},
	} {
		version, commit = c.v, c.c
		for _, w := range []string{"--version", "-v", "version"} {
			var out, errb bytes.Buffer
			if code := run([]string{w}, strings.NewReader(""), &out, &errb); code != 0 || out.String() != c.want+"\n" || errb.Len() != 0 {
				t.Errorf("%s %v: exit %d stdout %q stderr %q", w, c, code, out.String(), errb.String())
			}
		}
	}
}

// --help names every word parseArgs takes, fits 80 columns, and a wrong word points to it.
func TestHelpNamesEveryWord(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"--help"}, strings.NewReader(""), &out, &errb); code != 0 || errb.Len() != 0 {
		t.Fatalf("exit %d stderr %q", code, errb.String())
	}
	help := out.String()
	words := []string{"--machine", "--project", "--read-only", "setup", "--check"}
	for w := range verbs {
		words = append(words, w)
	}
	for _, w := range words {
		if !regexp.MustCompile(`(?m)(^|[ (])` + regexp.QuoteMeta(w) + `([ ,)]|$)`).MatchString(help) {
			t.Errorf("--help does not name %q:\n%s", w, help)
		}
	}
	for w, cmd := range verbs {
		if o, err := parseArgs([]string{w}); err != nil || o.cmd != cmd {
			t.Errorf("parseArgs(%q) = %+v, %v; want cmd %q", w, o, err, cmd)
		}
	}
	for _, l := range strings.Split(help, "\n") {
		if len([]rune(l)) > 80 {
			t.Errorf("line over 80 columns: %q", l)
		}
	}
	if !strings.Contains(help, "\n  tec-h feedback        print a report to paste into a bug report\n") {
		t.Errorf("--help feedback line:\n%s", help)
	}
	for _, w := range []string{"-h", "help"} {
		var o2 bytes.Buffer
		if run([]string{w}, strings.NewReader(""), &o2, &errb); o2.String() != help {
			t.Errorf("%s prints something else than --help", w)
		}
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"--verbose"}, strings.NewReader(""), &out, &errb); code != 2 || errb.String() != "tec-h: unknown flag --verbose\n"+seeHelp {
		t.Errorf("exit %d stderr %q", code, errb.String())
	}
}

// `tec-h serve` prints a start error as its row and fix line (the client reads them back as own.ServeError).
func TestServeCommand(t *testing.T) {
	for _, c := range []struct {
		err    error
		code   int
		stderr string
	}{
		{nil, 0, ""},
		{&own.ServeError{Msg: "can't start: x is a link, not a folder", Fix: "Replace it."}, 1, "can't start: x is a link, not a folder\nReplace it.\n"},
		{errors.New("tec-h serve is already running"), 1, "tec-h serve is already running\n"},
	} {
		old := ownServe
		ownServe = func(context.Context) error { return c.err }
		var out, errb bytes.Buffer
		code := run([]string{"serve"}, strings.NewReader(""), &out, &errb)
		ownServe = old
		if code != c.code || out.Len() != 0 || errb.String() != c.stderr {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", c.err, code, out.String(), errb.String())
		}
	}
}

func TestWhereMapping(t *testing.T) {
	for word, want := range map[string]ghostty.Where{"right": ghostty.Split, "tab": ghostty.Tab, "down": ghostty.SplitDown,
		"last-down": ghostty.AfterLastDown, "last-right": ghostty.AfterLastRight, "window": ghostty.Window} {
		if got, err := whereOf(word); err != nil || got != want {
			t.Errorf("%s: got %v, %v", word, got, err)
		}
	}
	for _, word := range []string{"up", "", "Right"} {
		if _, err := whereOf(word); err == nil {
			t.Errorf("%q accepted", word)
		}
	}
}

func TestReadOnlyNeedsThreadID(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"--read-only"}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Errorf("exit %d", code)
	}
	if !strings.Contains(errb.String(), "a thread id is required") {
		t.Errorf("stderr %q", errb.String())
	}
}

func TestKeysCommandPrintsBindings(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var out, errb bytes.Buffer
	if code := run([]string{"keys"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "agents.toggle\tbrowse/any\ta\tcommand\t") {
		t.Errorf("missing agents.toggle line:\n%s", out.String())
	}
}

func TestDataCommandAnswersFromStdin(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"data"}, strings.NewReader(`{"verb":"nope"}`), &out, &errb)
	if code == 0 {
		t.Errorf("unknown verb should fail, got 0: %s", out.String())
	}
}

// R2.H.2: run() hands R2 verbs to runR2 before parseArgs; no tec-h word or chat id goes there.
func TestRunReachesR2Verbs(t *testing.T) {
	var got []string
	for _, k := range []string{"fallback check", "hook pre-tool"} {
		old := r2Verbs[k]
		t.Cleanup(func() { r2Verbs[k] = old })
		r2Verbs[k] = func(args []string, _ io.Reader, stdout, _ io.Writer) int {
			got = append(got, strings.Join(append([]string{k}, args...), " "))
			fmt.Fprint(stdout, k)
			return 5
		}
	}
	for _, args := range [][]string{{"fallback", "check"}, {"hook", "pre-tool", "--chat", "x"}} {
		got = nil
		var out, errb bytes.Buffer
		code := run(args, strings.NewReader(""), &out, &errb)
		if want := strings.Join(args, " "); code != 5 || len(got) != 1 || got[0] != want || out.String() != args[0]+" "+args[1] || errb.Len() != 0 {
			t.Errorf("%v: exit %d, calls %v, out %q, err %q", args, code, got, out.String(), errb.String())
		}
	}
	// a stale hook entry: silent exit 0 (DECISION H.2)
	var out, errb bytes.Buffer
	if code := run([]string{"hook", "renamed", "--chat", "x"}, strings.NewReader(""), &out, &errb); code != 0 || out.Len() != 0 || errb.Len() != 0 {
		t.Errorf("hook renamed: exit %d out %q err %q", code, out.String(), errb.String())
	}
	words := [][]string{{"setup"}, {"setup", "--check"}, {"abc"}, {"abc", "--machine", "box"}}
	for w := range verbs {
		words = append(words, []string{w})
	}
	for _, args := range words {
		if _, ok := runR2(args, nil, io.Discard, io.Discard); ok {
			t.Errorf("%v reached runR2", args)
		}
	}
	got = nil
	out.Reset()
	if code := run([]string{"--version"}, strings.NewReader(""), &out, &errb); code != 0 || got != nil || !strings.HasPrefix(out.String(), "tec-h ") {
		t.Errorf("--version: exit %d, R2 calls %v, out %q", code, got, out.String())
	}
}

func TestUnknownMachineExitsTwo(t *testing.T) {
	t.Setenv("PATH", "testdata/fake-t3:"+os.Getenv("PATH"))
	var out, errb bytes.Buffer
	if code := run([]string{"abc", "--machine", "nosuch"}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Errorf("exit %d", code)
	}
	if !strings.Contains(errb.String(), "unknown machine nosuch") {
		t.Errorf("stderr %q", errb.String())
	}
}

// labelled is a machine entry with only a label.
type labelled struct {
	data.Backend
	l    string
	host string // set: a remote entry on that ssh host
}

func (b labelled) Machine() data.Machine {
	return data.Machine{Label: b.l, Host: b.host, Remote: b.host != ""}
}

// shower is a machine entry that knows the chats in has.
type shower struct {
	labelled
	has   map[string]bool
	asked *[]string
}

func (s shower) Show(_ context.Context, id string) (data.ThreadState, error) {
	*s.asked = append(*s.asked, s.l+"/"+id)
	if !s.has[id] {
		return data.ThreadState{}, fmt.Errorf("unknown chat %q", id)
	}
	return data.ThreadState{}, nil
}

// QA R3 r2 #3: `tec-h <id>` reads the chat on its machine first; an unknown id is said, not opened as an empty chat.
func TestOpenChat(t *testing.T) {
	var asked []string
	ms := []data.Backend{shower{labelled{l: data.LocalOwnLabel}, map[string]bool{"c1": true}, &asked}, shower{labelled{l: "box · own", host: "box"}, map[string]bool{"c2": true}, &asked}}
	for _, c := range []struct{ id, machine, err string }{
		{"c1", data.LocalOwnLabel, ""},
		{"c2", "box · own", ""},
		// QA R3 r3 #2: the machine as the UI names it, not the entry label
		{"c2", data.LocalOwnLabel, `can't open chat c2 on ` + setupMachine() + `: unknown chat "c2"`},
		{"c1", "box · own", `can't open chat c1 on box: unknown chat "c1"`},
	} {
		asked = nil
		o := opts{cmd: "open", id: c.id, machine: c.machine}
		err := o.openChat(ms)
		if got := fmt.Sprint(err); c.err == "" && err != nil || c.err != "" && got != c.err {
			t.Errorf("%s on %s: %v, want %q", c.id, c.machine, err, c.err)
		}
		if len(asked) != 1 || asked[0] != c.machine+"/"+c.id {
			t.Errorf("%s on %s asked %v", c.id, c.machine, asked)
		}
	}
}

// The whole command: an id T3 can't show exits 2 with one line on stderr, before the UI starts.
func TestOpenUnknownChatExitsTwo(t *testing.T) {
	fake, _ := filepath.Abs("testdata/fake-t3") // absolute: LookPath refuses a PATH entry relative to the cwd
	t.Setenv("PATH", fake+":"+os.Getenv("PATH"))
	t.Setenv("FAKE_T3_DIR", t.TempDir()) // no thread-show.json: t3 thread show fails as for an unknown id
	t.Setenv("FAKE_T3_LOG", filepath.Join(t.TempDir(), "log"))
	old := uiRun
	defer func() { uiRun = old }()
	uiRun = func(ui.Options) ([]string, error) { t.Fatal("the UI started"); return nil, nil }
	var out, errb bytes.Buffer
	if code := run([]string{"nosuchchat"}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Errorf("exit %d", code)
	}
	if s := errb.String(); !strings.HasPrefix(s, "tec-h: can't open chat nosuchchat on "+setupMachine()+": ") || strings.Count(s, "\n") != 1 {
		t.Errorf("stderr %q", s)
	}
}

// QA R3-Q1 #9: with no --machine, `tec-h <chat id>` opens on this machine's first entry, "local · own" without T3.
func TestOpenMachine(t *testing.T) {
	noT3 := []data.Backend{labelled{l: data.LocalOwnLabel}, labelled{l: "box · own"}}
	withT3 := []data.Backend{labelled{l: data.LocalLabel}, labelled{l: data.LocalOwnLabel}}
	for _, c := range []struct {
		want string
		ms   []data.Backend
		got  string
		ok   bool
	}{
		{"", noT3, data.LocalOwnLabel, true},
		{"", withT3, data.LocalLabel, true},
		{"box · own", noT3, "box · own", true},
		{"nosuch", noT3, "nosuch", false},
		{data.LocalLabel, noT3, data.LocalLabel, false},
		{"", nil, "", false},
	} {
		o := opts{cmd: "open", id: "abc", machine: c.want}
		if ok := o.openMachine(c.ms); o.machine != c.got || ok != c.ok {
			t.Errorf("openMachine(%q, %d entries) = %q %v, want %q %v", c.want, len(c.ms), o.machine, ok, c.got, c.ok)
		}
	}
}

func envOf(goos string, vars map[string]string, bins ...string) term.Env {
	has := map[string]bool{}
	for _, b := range bins {
		has[b] = true
	}
	return term.Env{
		GOOS:   goos,
		Getenv: func(k string) string { return vars[k] },
		LookPath: func(name string) (string, error) {
			if has[name] {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
	}
}

func TestOpenerWiring(t *testing.T) {
	oldHas := hasTerminfo
	hasTerminfo = func(name string) bool { return name == "xterm-256color" }
	t.Cleanup(func() { hasTerminfo = oldHas })

	t.Run("Ghostty", func(t *testing.T) {
		op := opener(envOf("darwin", map[string]string{"TERM_PROGRAM": "ghostty"}))
		if op.Name != "Ghostty" || len(op.Cannot) != 0 || op.Why != "" || op.WindowOnly || op.Open == nil {
			t.Fatalf("got %+v", op)
		}
	})

	t.Run("Tmux", func(t *testing.T) {
		op := opener(envOf("linux", map[string]string{"TMUX": "/tmp/tmux,1,0", "TMUX_PANE": "%0"}, "tmux"))
		if op.Name != "tmux" || op.Cannot["window"] != "tmux cannot open a window" || op.Why != "" || op.WindowOnly || op.Open == nil {
			t.Fatalf("got %+v", op)
		}
	})

	t.Run("MacWindow", func(t *testing.T) {
		oldOpen := openTerminalApp
		openTerminalApp = func(argv []string, inTerm bool, bundle string) error { return nil }
		t.Cleanup(func() { openTerminalApp = oldOpen })
		op := opener(envOf("darwin", map[string]string{"TERM_PROGRAM": "Apple_Terminal"}))
		if op.Name != "Terminal" || len(op.Cannot) != 0 || op.Why != "" || !op.WindowOnly || op.Open == nil {
			t.Fatalf("got %+v", op)
		}
		for _, w := range []string{"right", "down", "last-down", "last-right", "tab", "window"} {
			pane, fell, err := op.Open("t1", "local", "/p", w, "", false)
			if err != nil || pane != "" || fell {
				t.Errorf("place %s: got (%q, %v, %v), want empty pane", w, pane, fell, err)
			}
		}
	})

	t.Run("None ssh with tmux on PATH", func(t *testing.T) {
		op := opener(envOf("linux", map[string]string{"SSH_CONNECTION": "1 2 3 4", "TERM": "xterm-ghostty"}, "tmux"))
		if op.Name != "" || op.Why != "No window to open over ssh." || op.Restart == nil || op.Install != "" {
			t.Fatalf("got Name=%q Why=%q Restart=%v Install=%q", op.Name, op.Why, op.Restart != nil, op.Install)
		}
	})

	t.Run("None no-terminal without tmux on linux", func(t *testing.T) {
		op := opener(envOf("linux", map[string]string{"TERM": "xterm-256color"}))
		if op.Why != "No terminal to open a window in." || op.Restart != nil || !strings.Contains(op.Install, "dnf") {
			t.Fatalf("got Why=%q Restart=%v Install=%q", op.Why, op.Restart != nil, op.Install)
		}
	})

	t.Run("None ssh without tmux on darwin", func(t *testing.T) {
		op := opener(envOf("darwin", map[string]string{"SSH_TTY": "/dev/ttys1", "TERM": "xterm-256color"}))
		if op.Why != "No window to open over ssh." || op.Restart != nil || !strings.Contains(op.Install, "brew install tmux") {
			t.Fatalf("got Why=%q Restart=%v Install=%q", op.Why, op.Restart != nil, op.Install)
		}
	})

	t.Run("None with TMUX set (bad pane) is hint only", func(t *testing.T) {
		op := opener(envOf("linux", map[string]string{"SSH_CONNECTION": "1 2 3 4", "TMUX": "/x,1,0", "TERM": "xterm-256color"}, "tmux"))
		if op.Why == "" || op.Restart != nil || op.Install != "" {
			t.Fatalf("got Why=%q Restart=%v Install=%q", op.Why, op.Restart != nil, op.Install)
		}
	})

	t.Run("None with unknown terminfo refuses restart", func(t *testing.T) {
		old := hasTerminfo
		hasTerminfo = func(string) bool { return false }
		t.Cleanup(func() { hasTerminfo = old })
		op := opener(envOf("linux", map[string]string{"SSH_CONNECTION": "1 2 3 4", "TERM": "xterm-ghostty"}, "tmux"))
		if op.Restart != nil || !strings.Contains(op.Install, "TERM=") {
			t.Fatalf("got Restart=%v Install=%q, want nil and TERM=", op.Restart != nil, op.Install)
		}
	})
}

func TestRunExecsTmux(t *testing.T) {
	setupRun := func(t *testing.T, termVal string, known map[string]bool, uiArgv []string, execErr error) (gotPath *string, gotArgv *[]string, gotEnv *[]string, calls *int, code int, stderr string) {
		t.Helper()
		t.Setenv("PATH", "testdata/fake-t3:"+os.Getenv("PATH"))
		t.Setenv("TERM", termVal)
		t.Setenv("SSH_CONNECTION", "1 2 3 4")
		t.Setenv("TMUX", "")

		var p string
		var av, ev []string
		var n int
		oldUI, oldExec, oldHas, oldDetect := uiRun, execTmux, hasTerminfo, detectEnv
		t.Cleanup(func() { uiRun, execTmux, hasTerminfo, detectEnv = oldUI, oldExec, oldHas, oldDetect })

		uiRun = func(o ui.Options) ([]string, error) { return uiArgv, nil }
		execTmux = func(argv0 string, argv []string, envv []string) error {
			n++
			p = argv0
			av = append([]string(nil), argv...)
			ev = append([]string(nil), envv...)
			return execErr
		}
		hasTerminfo = func(name string) bool { return known[name] }
		detectEnv = func() term.Env {
			return term.Env{
				GOOS:   "linux",
				Getenv: os.Getenv,
				LookPath: func(name string) (string, error) {
					if name == "tmux" {
						return "/usr/bin/tmux", nil
					}
					return "", errors.New("not found")
				},
			}
		}
		var out, errb bytes.Buffer
		c := run(nil, strings.NewReader(""), &out, &errb)
		return &p, &av, &ev, &n, c, errb.String()
	}

	t.Run("execs tmux with fallback TERM when unknown", func(t *testing.T) {
		wantArgv := []string{"tmux", "attach-session", "-t", "=tec-h"}
		p, av, ev, n, code, errS := setupRun(t, "xterm-ghostty", map[string]bool{"xterm-256color": true}, wantArgv, nil)
		if code != 0 || errS != "" || *n != 1 || *p != "/usr/bin/tmux" || !reflect.DeepEqual(*av, wantArgv) {
			t.Fatalf("code=%d err=%q calls=%d path=%q argv=%q", code, errS, *n, *p, *av)
		}
		var termEntries []string
		origOther := map[string]string{}
		for _, kv := range os.Environ() {
			k, v, _ := strings.Cut(kv, "=")
			if k != "TERM" {
				origOther[k] = v
			}
		}
		gotOther := map[string]string{}
		for _, kv := range *ev {
			if strings.HasPrefix(kv, "TERM=") {
				termEntries = append(termEntries, kv)
			} else {
				k, v, _ := strings.Cut(kv, "=")
				gotOther[k] = v
			}
		}
		if !reflect.DeepEqual(termEntries, []string{"TERM=xterm-256color"}) {
			t.Errorf("TERM entries = %q, want [TERM=xterm-256color]", termEntries)
		}
		if !reflect.DeepEqual(gotOther, origOther) {
			t.Errorf("other env entries changed")
		}
	})

	t.Run("execs tmux with unchanged env when TERM known", func(t *testing.T) {
		wantArgv := []string{"tmux", "attach-session", "-t", "=tec-h"}
		_, _, ev, n, code, _ := setupRun(t, "xterm-256color", map[string]bool{"xterm-256color": true}, wantArgv, nil)
		if code != 0 || *n != 1 {
			t.Fatalf("code=%d calls=%d", code, *n)
		}
		if !reflect.DeepEqual(*ev, os.Environ()) {
			t.Errorf("env differed from os.Environ()")
		}
	})

	t.Run("nil argv does not exec", func(t *testing.T) {
		_, _, _, n, code, errS := setupRun(t, "xterm-256color", map[string]bool{"xterm-256color": true}, nil, nil)
		if code != 0 || errS != "" || *n != 0 {
			t.Fatalf("code=%d err=%q calls=%d", code, errS, *n)
		}
	})

	t.Run("exec error returns 1 with stderr", func(t *testing.T) {
		_, _, _, n, code, errS := setupRun(t, "xterm-256color", map[string]bool{"xterm-256color": true}, []string{"tmux", "attach-session", "-t", "=tec-h"}, errors.New("permission denied"))
		if code != 1 || *n != 1 || !strings.Contains(errS, "tec-h: tmux: permission denied") {
			t.Fatalf("code=%d calls=%d stderr=%q", code, *n, errS)
		}
	})

	t.Run("does not re-query terminfo after uiRun returns", func(t *testing.T) {
		t.Setenv("PATH", "testdata/fake-t3:"+os.Getenv("PATH"))
		t.Setenv("TERM", "xterm-ghostty")
		t.Setenv("TERM_PROGRAM", "ghostty")
		t.Setenv("SSH_CONNECTION", "")
		t.Setenv("SSH_TTY", "")
		t.Setenv("TMUX", "")

		var ev []string
		terminfoCalls := 0
		oldUI, oldExec, oldHas, oldDetect := uiRun, execTmux, hasTerminfo, detectEnv
		t.Cleanup(func() { uiRun, execTmux, hasTerminfo, detectEnv = oldUI, oldExec, oldHas, oldDetect })

		uiRun = func(o ui.Options) ([]string, error) { return []string{"tmux", "attach-session", "-t", "=tec-h"}, nil }
		execTmux = func(argv0 string, argv []string, envv []string) error {
			ev = append([]string(nil), envv...)
			return nil
		}
		hasTerminfo = func(name string) bool {
			terminfoCalls++
			return name == "xterm-256color"
		}
		detectEnv = func() term.Env {
			return term.Env{
				GOOS:   "darwin",
				Getenv: os.Getenv,
				LookPath: func(name string) (string, error) {
					if name == "tmux" {
						return "/usr/bin/tmux", nil
					}
					return "", errors.New("not found")
				},
			}
		}
		var out, errb bytes.Buffer
		if code := run(nil, strings.NewReader(""), &out, &errb); code != 0 {
			t.Fatalf("code=%d stderr=%q", code, errb.String())
		}
		if terminfoCalls != 0 {
			t.Errorf("hasTerminfo called %d times after uiRun, want 0", terminfoCalls)
		}
		if !reflect.DeepEqual(ev, os.Environ()) {
			t.Errorf("env modified when openerWithTerm returned empty useTerm")
		}
	})
}
