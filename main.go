// tec-h is a full-screen terminal client for T3 Code threads.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/muesli/termenv"

	"github.com/ServiceWare20/tec-h/internal/data"
	"github.com/ServiceWare20/tec-h/internal/ghostty"
	"github.com/ServiceWare20/tec-h/internal/keys"
	"github.com/ServiceWare20/tec-h/internal/own"
	"github.com/ServiceWare20/tec-h/internal/paths"
	"github.com/ServiceWare20/tec-h/internal/term"
	"github.com/ServiceWare20/tec-h/internal/ui"
)

type opts struct {
	cmd, id, machine, project string
	readOnly, check           bool
}

// The release build sets these with -X main.version=… -X main.commit=… (.goreleaser.yaml, Makefile).
var version, commit = "dev", ""

// verbs are the words tec-h takes with no further arguments, each with its command; --help names every one.
var verbs = map[string]string{"data": "data", "keys": "keys", "signout": "signout", "serve": "serve", "update": "update", "feedback": "feedback",
	"version": "version", "--version": "version", "-v": "version", "help": "help", "--help": "help", "-h": "help"}

const helpText = `tec-h is a terminal client for Claude Code and Codex chats, with or without
T3 Code.

Usage
  tec-h                 start tec-h
  tec-h setup           check this machine and fix what tec-h needs
  tec-h setup --check   only report what tec-h needs; change nothing
  tec-h update          install the newest tec-h release
  tec-h feedback        print a report to paste into a bug report
  tec-h keys            list the keys and where to change them
  tec-h signout         sign tec-h out of T3 on this machine
  tec-h <chat id>       open one chat (tec-h uses this for splits and tabs)
    --machine <label>   the machine the chat is on
    --project <path>    its project folder
    --read-only         open it without the message box
  tec-h --version       print the version (also -v, version)
  tec-h --help          print this help (also -h, help)
  tec-h serve           run chats without T3; tec-h starts it when needed
  tec-h data            used by tec-h on your other machines, over ssh

Files
  ~/.config/tec-h/keys          your key changes
  ~/.config/tec-h/t3-mcp.json   the T3 sign-in
`

// parseArgs reads: no args (the TUI), a word in verbs, `setup [--check]`, or `<threadId> [--machine <label>] [--project <path>] [--read-only]`.
func parseArgs(args []string) (opts, error) {
	if len(args) == 0 {
		return opts{cmd: "tui"}, nil
	}
	if cmd, ok := verbs[args[0]]; ok {
		if len(args) > 1 {
			return opts{}, fmt.Errorf("%s takes no arguments", args[0])
		}
		return opts{cmd: cmd}, nil
	}
	if args[0] == "setup" {
		if len(args) > 2 || len(args) == 2 && args[1] != "--check" {
			return opts{}, errors.New("setup takes only --check")
		}
		return opts{cmd: "setup", check: len(args) == 2}, nil
	}
	o := opts{cmd: "open"}
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, val, hasVal := strings.Cut(a, "=")
		switch {
		case name == "--machine" || name == "--project":
			if !hasVal {
				if i+1 >= len(args) {
					return opts{}, fmt.Errorf("%s needs a value", name)
				}
				i++
				val = args[i]
			}
			if name == "--machine" {
				o.machine = val
			} else {
				o.project = val
			}
		case a == "--read-only":
			o.readOnly = true
		case strings.HasPrefix(a, "-"):
			return opts{}, fmt.Errorf("unknown flag %s", a)
		case o.id == "":
			o.id = a
		default:
			return opts{}, fmt.Errorf("unexpected argument %s", a)
		}
	}
	if o.id == "" {
		return opts{}, errors.New("a thread id is required")
	}
	return o, nil
}

// openMachine sets o.machine to the entry `tec-h <chat id>` opens on: --machine's label, else this machine's first
// entry (T3's "local", or "local · own" without T3). False when there is no such entry.
func (o *opts) openMachine(ms []data.Backend) bool {
	if o.machine == "" && len(ms) > 0 {
		o.machine = ms[0].Machine().Label
		return true
	}
	for _, m := range ms {
		if m.Machine().Label == o.machine {
			return true
		}
	}
	return false
}

// openLimit bounds openChat's read of the chat; tests shorten it.
var openLimit = 15 * time.Second

// openChat reads the chat on o.machine before the UI starts, so an unknown id is said here, not shown as an empty chat.
// Any read error stops it, with the error: serve's `unknown chat "x"`, t3's own text, or why the machine can't be read.
func (o *opts) openChat(ms []data.Backend) error {
	ctx, cancel := context.WithTimeout(context.Background(), openLimit)
	defer cancel()
	for _, b := range ms {
		if b.Machine().Label != o.machine {
			continue
		}
		if _, err := b.Show(ctx, o.id); err != nil {
			name := setupMachine() // the name the UI gives this machine ("this Mac"); a remote is its ssh host
			if m := b.Machine(); m.Remote {
				name = cmp.Or(m.Host, m.Label)
			}
			return fmt.Errorf("can't open chat %s on %s: %v", o.id, name, err)
		}
	}
	return nil
}

// localBackend is this machine's backend, which `tec-h signout` signs out; tests replace it.
var (
	localBackend    = func() data.Backend { return data.Machines(context.Background())[0] }
	ownServe        = own.Serve
	updateCmd       = runUpdate
	setupCmd        = runSetup
	uiRun           = ui.Run
	execTmux        = syscall.Exec
	hasTerminfo     = term.HasTerminfo
	detectEnv       = term.SystemEnv
	openTerminalApp = term.OpenTerminalApp
	executablePath  = func() (string, error) {
		p, err := os.Executable()
		if err != nil {
			return "", err
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return real, nil
		}
		return p, nil
	}
)

func opener(e term.Env) ui.Opener {
	op, _ := openerWithTerm(e)
	return op
}

func openerWithTerm(e term.Env) (ui.Opener, string) {
	get := func(k string) string {
		if e.Getenv == nil {
			return ""
		}
		return e.Getenv(k)
	}
	kind, why := term.Detect(e)
	switch kind {
	case term.Ghostty:
		return ui.Opener{
			Name: "Ghostty",
			Open: func(id, machine, project, where, afterPane string, readOnly bool) (string, bool, error) {
				w, err := whereOf(where)
				if err != nil {
					return "", false, err
				}
				return ghostty.Open(id, machine, project, w, afterPane, readOnly)
			},
		}, ""
	case term.Tmux:
		return ui.Opener{
			Name:   "tmux",
			Cannot: map[string]string{"window": "tmux cannot open a window"},
			Open: func(id, machine, project, where, afterPane string, readOnly bool) (string, bool, error) {
				exe, err := executablePath()
				if err != nil {
					return "", false, err
				}
				argv, err := term.Argv(exe, id, machine, project, readOnly)
				if err != nil {
					return "", false, err
				}
				return term.OpenTmux(argv, where, afterPane)
			},
		}, ""
	case term.MacWindow:
		inTerm := get("TERM_PROGRAM") == "Apple_Terminal"
		hostBundle := get("__CFBundleIdentifier")
		return ui.Opener{
			Name:       "Terminal",
			WindowOnly: true,
			Open: func(id, machine, project, where, afterPane string, readOnly bool) (string, bool, error) {
				exe, err := executablePath()
				if err != nil {
					return "", false, err
				}
				argv, err := term.Argv(exe, id, machine, project, readOnly)
				if err != nil {
					return "", false, err
				}
				if err := openTerminalApp(argv, inTerm, hostBundle); err != nil {
					return "", false, err
				}
				return "", false, nil
			},
		}, ""
	default:
		msg := "No terminal to open a window in."
		if why == "ssh" {
			msg = "No window to open over ssh."
		}
		op := ui.Opener{Why: msg}
		if get("TMUX") != "" {
			return op, ""
		}
		if e.LookPath == nil {
			op.Install = installHint(e.GOOS)
			return op, ""
		}
		if _, err := e.LookPath("tmux"); err != nil {
			op.Install = installHint(e.GOOS)
			return op, ""
		}
		curTerm := get("TERM")
		useTerm, ok := term.TmuxTERM(curTerm, hasTerminfo)
		if !ok {
			op.Install = fmt.Sprintf("tmux can't start in this terminal (TERM=%s)", curTerm)
			return op, ""
		}
		op.Restart = func(id, machine, project string, readOnly bool) ([]string, error) {
			exe, err := executablePath()
			if err != nil {
				return nil, err
			}
			var argv []string
			if id == "" {
				argv = []string{exe}
			} else {
				if machine == "" {
					machine = data.LocalLabel
				}
				argv, err = term.Argv(exe, id, machine, project, readOnly)
				if err != nil {
					return nil, err
				}
			}
			return term.StartTmux(argv)
		}
		return op, useTerm
	}
}

func installHint(goos string) string {
	if goos == "darwin" {
		return "brew install tmux"
	}
	return "sudo dnf install tmux\nsudo apt install tmux"
}

func envWithTERM(base []string, curTerm, useTerm string) []string {
	if useTerm == "" || useTerm == curTerm {
		return base
	}
	out := make([]string, 0, len(base)+1)
	replaced := false
	for _, kv := range base {
		if strings.HasPrefix(kv, "TERM=") {
			if !replaced {
				out = append(out, "TERM="+useTerm)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, "TERM="+useTerm)
	}
	return out
}

// guardBench is set via -ldflags "-X main.guardBench=1" for G6 Guard CPU cost measurement.
var guardBench string

func rusageSec() (self, children float64) {
	tv := func(t syscall.Timeval) float64 { return float64(t.Sec) + float64(t.Usec)/1e6 }
	var rs, rc syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &rs) == nil {
		self = tv(rs.Utime) + tv(rs.Stime)
	}
	if syscall.Getrusage(syscall.RUSAGE_CHILDREN, &rc) == nil {
		children = tv(rc.Utime) + tv(rc.Stime)
	}
	return self, children
}

// whereOf maps the UI's place word to a Ghostty place.
func whereOf(word string) (ghostty.Where, error) {
	w, ok := map[string]ghostty.Where{"right": ghostty.Split, "tab": ghostty.Tab, "down": ghostty.SplitDown,
		"last-down": ghostty.AfterLastDown, "last-right": ghostty.AfterLastRight, "window": ghostty.Window}[word]
	if !ok {
		return 0, fmt.Errorf("unknown place %q", word)
	}
	return w, nil
}

// loadGhostty reads which keys Ghostty takes before tec-h, from the config files Ghostty loads by default (plan 1.2.d).
func loadGhostty(ctx context.Context) keys.GhosttyKeys {
	home, _ := os.UserHomeDir()
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".config")
	}
	app := filepath.Join(home, "Library", "Application Support", "com.mitchellh.ghostty")
	paths := []string{filepath.Join(xdg, "ghostty", "config"), filepath.Join(xdg, "ghostty", "config.ghostty"),
		filepath.Join(app, "config"), filepath.Join(app, "config.ghostty")}
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).Output()
	}
	return keys.LoadGhostty(ctx, run, paths)
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if code, ok := runR2(args, stdin, stdout, stderr); ok { // R2 verbs (`hook …`, `fallback …`) before tec-h's own words
		return code
	}
	data.Version = version // the `backends` verb answers it to other machines
	o, err := parseArgs(args)
	if err != nil {
		fmt.Fprintln(stderr, "tec-h:", err)
		fmt.Fprintln(stderr, "Run tec-h --help to see what tec-h takes.")
		return 2
	}
	switch o.cmd {
	case "version":
		fmt.Fprintf(stdout, "tec-h %s %s/%s\n", versionText(), runtime.GOOS, runtime.GOARCH)
		return 0
	case "feedback":
		return runFeedback(stdout, releaseRepo())
	case "help":
		fmt.Fprint(stdout, helpText)
		return 0
	case "update":
		return updateCmd(version, releaseRepo(), stdout, stderr)
	case "setup":
		return setupCmd(setupOpts{version: version, check: o.check, interactive: isTerminal(stdin), machine: setupMachine()}, stdin, stdout)
	case "data":
		return data.RunCommand(stdin, stdout)
	case "keys":
		b, ps := keys.Load(ui.Specs(ui.Actions()), ui.Reserved())
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return ui.WriteKeys(stdout, b, ps, loadGhostty(ctx))
	case "signout":
		si, ok := localBackend().(data.SignInner)
		if !ok { // no t3 here: the first entry is the own backend, which has no T3 sign-in
			fmt.Fprintln(stdout, "tec-h is not signed in to T3")
			return 0
		}
		msg, err := si.SignOut(context.Background())
		if err != nil {
			fmt.Fprintln(stderr, "tec-h:", err)
			return 1
		}
		fmt.Fprintln(stdout, msg)
		return 0
	case "serve":
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		if err := ownServe(ctx); err != nil {
			fmt.Fprintln(stderr, err) // first line only: the client reads it back as own.ServeError
			if se, ok := errors.AsType[*own.ServeError](err); ok && se.Fix != "" {
				fmt.Fprintln(stderr, se.Fix)
			}
			return 1
		}
		return 0
	}
	machines := data.Machines(context.Background())
	if o.cmd == "open" {
		if !o.openMachine(machines) {
			fmt.Fprintf(stderr, "unknown machine %s\n", cmp.Or(o.machine, data.LocalLabel))
			return 2
		}
		if err := o.openChat(machines); err != nil {
			fmt.Fprintf(stderr, "tec-h: %v\n", err)
			return 2
		}
	}
	home, _ := os.UserHomeDir()
	b, ps := keys.Load(ui.Specs(ui.Actions()), ui.Reserved())
	guardOff := false
	if guardBench != "" {
		guardOff = os.Getenv("T3C_GUARD_OFF") == "1"
		s0, c0 := rusageSec()
		fmt.Fprintf(stderr, "guard-rusage start guardOff=%v self=%.4f children=%.4f total=%.4f\n", guardOff, s0, c0, s0+c0)
		go func() {
			time.Sleep(60 * time.Second)
			data.StopGuardMonitor() // waited for, so its CPU lands in RUSAGE_CHILDREN
			s1, c1 := rusageSec()
			delta := (s1 + c1) - (s0 + c0)
			fmt.Fprintf(stderr, "guard-rusage end guardOff=%v self=%.4f children=%.4f total=%.4f delta=%.4f pct=%.2f%%\n",
				guardOff, s1, c1, s1+c1, delta, delta/60.0*100.0)
		}()
	}
	env := detectEnv()
	op, useTerm := openerWithTerm(env)
	argv, err := uiRun(ui.Options{
		Machines: machines, OpenID: o.id, OpenMachine: o.machine, OpenProject: o.project, OpenReadOnly: o.readOnly,
		Bindings: b, Problems: ps, KeysPath: keys.Path(), Home: home, GuardOff: guardOff,
		Opener:  op,
		OpenURL: func(link string) error { return exec.Command(data.OpenCommand(), link).Run() },
		Ghostty: loadGhostty,
	})
	if err != nil {
		fmt.Fprintln(stderr, "tec-h:", err)
		return 1
	}
	if len(argv) > 0 {
		look := env.LookPath
		if look == nil {
			look = exec.LookPath
		}
		tmuxPath, err := look("tmux")
		if err != nil {
			fmt.Fprintln(stderr, "tec-h: tmux:", err)
			return 1
		}
		curTerm := ""
		if env.Getenv != nil {
			curTerm = env.Getenv("TERM")
		}
		if err := execTmux(tmuxPath, argv, envWithTERM(os.Environ(), curTerm, useTerm)); err != nil {
			fmt.Fprintln(stderr, "tec-h: tmux:", err)
			return 1
		}
	}
	return 0
}

// startNotes are the only lines tec-h prints unasked, before anything else: the alias notice when run under
// the old name, then one line per config or state folder moved to its tec-h name (plan R3.S1 1.1, 1.2).
func startNotes(argv0 string, moved []string, err error) []string {
	var notes []string
	if filepath.Base(argv0) == "t3c" { // alias: t3c
		notes = append(notes, "t3c is now tec-h; the alias goes away in v0.3") // alias: t3c
	}
	for _, old := range moved {
		notes = append(notes, fmt.Sprintf("tec-h: moved %s to %s; the old name links to it", old, filepath.Join(filepath.Dir(old), "tec-h")))
	}
	if err != nil {
		notes = append(notes, "tec-h: could not move a folder to its new name: "+err.Error())
	}
	return notes
}

func main() {
	moved, err := paths.Migrate()
	out := termenv.NewOutput(os.Stderr) // muted on a terminal, plain otherwise
	for _, n := range startNotes(os.Args[0], moved, err) {
		fmt.Fprintln(os.Stderr, out.String(n).Faint())
	}
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
