package main

// `tec-h setup` and `tec-h setup --check` (plan R3.S4; copy from research/r3-design-notes.md, frames s-* and c-*).
// Plain lines, no TUI, safe to run again. Shape borrowed from Hermes' hermes_cli/setup*.py (steps, summary,
// import, doctor). Sign-in is always the provider's own CLI on the user's terminal: tec-h never sees a token.

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/muesli/termenv"
	xterm "golang.org/x/term" // already in go.mod (indirect, via bubbletea)

	"github.com/ServiceWare20/tec-h/internal/accounts"
	"github.com/ServiceWare20/tec-h/internal/control"
	"github.com/ServiceWare20/tec-h/internal/data"
	"github.com/ServiceWare20/tec-h/internal/own"
	"github.com/ServiceWare20/tec-h/internal/own/codexproto"
	"github.com/ServiceWare20/tec-h/internal/paths"
	"github.com/ServiceWare20/tec-h/internal/term"
)

type setupOpts struct {
	version            string // main.version, for the --check heading
	check, interactive bool   // interactive: stdin is a terminal, so setup may ask and write
	machine            string // "this Mac", or the host name elsewhere
}

const (
	markOK   = "✓"
	markErr  = "✕"
	markWarn = "◆"
	markInfo = "○"
	maxLabel = 24
)

type provider struct {
	id, name, env string   // claude, Claude, CLAUDE_CONFIG_DIR
	home          string   // the CLI's own default folder, under $HOME
	status, login []string // argv after the binary
	install       string
	loginCmd      string // what the user types: "claude auth login"
}

var providers = []provider{
	{id: "claude", name: "Claude", env: "CLAUDE_CONFIG_DIR", home: ".claude", status: []string{"auth", "status"}, login: []string{"auth", "login"},
		install: "Install Claude Code with `curl -fsSL https://claude.ai/install.sh | bash`", loginCmd: "claude auth login"},
	{id: "codex", name: "Codex", env: "CODEX_HOME", home: ".codex", status: []string{"login", "status"}, login: []string{"login"},
		install: "Install Codex with `npm install -g @openai/codex`", loginCmd: "codex login"},
}

// t3Info is what step 1 knows about T3 on this machine; loadT3 fills it, tests replace it.
type t3Info struct {
	found, hung, signedIn bool
	version               string   // "v0.1.11"; "" when `t3 --version` did not read as one
	accounts              []string // T3's Claude and Codex instance ids
	machines              []string // T3 environment labels
	signIn                func(context.Context) error
}

var loadT3 = func(ctx context.Context, home string, inst []t3Instance) t3Info {
	var t t3Info
	bin, found := data.T3Path()
	if !found {
		return t
	}
	t.found = true
	vctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := cliOutput(vctx, bin, "--version")
	if vctx.Err() != nil {
		t.hung = true
		return t
	}
	if m := regexp.MustCompile(`^t3 (v[0-9]+\.[0-9]+\.[0-9]+)$`).FindStringSubmatch(strings.TrimSpace(string(out))); err == nil && m != nil {
		t.version = m[1]
	}
	_, err = os.Stat(filepath.Join(paths.Config(), "t3-mcp.json")) // data's T3 session file
	t.signedIn = err == nil
	for _, s := range inst {
		t.accounts = append(t.accounts, s.id)
	}
	ms := data.Machines(ctx)
	for _, m := range ms[1:] {
		t.machines = append(t.machines, m.Machine().Label) // checked in runSetup before any ssh
	}
	t.signIn = func(ctx context.Context) error {
		si, ok := ms[0].(data.SignInner)
		if !ok {
			return errors.New("this machine's backend cannot sign in")
		}
		_, err := si.SignInAuto(ctx)
		return err
	}
	return t
}

type setup struct {
	setupOpts
	in         *bufio.Reader
	child      io.Reader // the login's stdin: the real terminal, or nil
	out        io.Writer
	color      *termenv.Output
	dark       bool // the terminal's ground, for the DESIGN.md token
	width      int  // wrap width: min(terminal width, 100), 80 when stdout is not a terminal
	home       string
	col        int
	t3         t3Info
	seeds      []accounts.Account // T3's accounts that keep their own folder (settings.json read once)
	done       map[[2]string]bool // accounts already shown this run: provider, lower-case label
	standalone bool
	noticed    bool // the Claude notice was printed this run
	eof        bool // the input ended: no more questions
	limited    int  // reachable machines that can't run every chat (frame c-machines)
	installed  int  // providers on PATH
	codexOff   bool
	doubles    int // T3 double-sends serve reports: the summary is Not ready (frame c-r2)
	runnerDown bool
	storeNewer bool            // the chat store is from a newer tec-h: serve refuses it
	health     own.ServeHealth // read once, before step 1: step 3 needs its limits, step 6 the rest
	healthErr  error
	limits     []own.Limit
	notSigned  int
	badMach    int
	saved      []accounts.Account
}

// isTerminal reports whether stdin or stdout is a terminal (not /dev/null, a pipe or a buffer): setupOpts.interactive
// for main.go (only a terminal may be asked) and feedback's copy hint.
func isTerminal(v any) bool {
	f, ok := v.(*os.File)
	return ok && xterm.IsTerminal(int(f.Fd()))
}

// outWidth is setup's wrap width (design: min(W, 100), 80 off a terminal); tests replace it.
var outWidth = func(w io.Writer) int {
	if f, ok := w.(*os.File); ok && xterm.IsTerminal(int(f.Fd())) {
		if n, _, err := xterm.GetSize(int(f.Fd())); err == nil && n > 0 {
			return min(n, 100)
		}
	}
	return 80
}

// setupMachine is setupOpts.machine for main.go, the same rule as data's thisMachine (unexported there).
func setupMachine() string {
	if runtime.GOOS == "darwin" {
		return "this Mac"
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "this machine"
}

// runSetup runs setup; the caller decides whether stdin is a terminal. Exit 0 when ready, 1 when not.
func runSetup(o setupOpts, stdin io.Reader, stdout io.Writer) int {
	if o.check {
		o.interactive = false
	}
	s := &setup{setupOpts: o, in: bufio.NewReader(stdin), out: stdout, color: termenv.NewOutput(stdout), width: outWidth(stdout), done: map[[2]string]bool{}}
	s.dark = s.color.Profile == termenv.Ascii || s.color.HasDarkBackground() // no query when nothing is coloured
	if f, ok := stdin.(*os.File); ok {
		s.child = f
	}
	s.home, _ = os.UserHomeDir()
	ctx := context.Background()
	inst := readT3Instances(s.home)
	s.t3 = loadT3(ctx, s.home, inst)
	s.standalone = !s.t3.found
	if !s.standalone {
		s.seeds = slices.DeleteFunc(t3Seed(inst, s.home), func(a accounts.Account) bool {
			_, err := exec.LookPath(a.Provider) // a provider not on PATH is never run, so its folder is not offered
			return err != nil
		})
	}
	// the same rule as data.Machines: a bad label or "local" never reaches ssh
	s.t3.machines = slices.DeleteFunc(s.t3.machines, func(l string) bool { return !accounts.LabelRe.MatchString(l) || l == data.LocalLabel })
	var err error
	if s.saved, err = accounts.Load(); err != nil {
		fmt.Fprintln(stdout, "tec-h setup:", err)
		return 1
	}
	machines, err := accounts.LoadMachines()
	if err != nil {
		fmt.Fprintln(stdout, "tec-h setup:", err)
		return 1
	}
	switch {
	case o.check:
		mode := "standalone"
		if !s.standalone {
			mode = "T3 mode"
		}
		s.say(fmt.Sprintf("tec-h %s on %s, %s", o.version, o.machine, mode))
	case !o.interactive:
		s.say("No terminal to ask in, so setup only checks and changes nothing.")
		s.wrapped(nil, "To add an account or a machine, run `tec-h setup` in a terminal.", 0)
	default:
		s.say(fmt.Sprintf("tec-h setup checks what tec-h needs on %s. Run it again any time.", o.machine))
		s.say("Each question shows its default in capitals. Answer n to skip that step.")
	}
	s.say("")

	s.loadRunner(ctx)
	s.col = s.labelColumn(machines) // after loadRunner: serve's control alarms add labels
	t3Fail := s.stepMode(ctx)
	s.stepTerminal()
	for _, p := range providers {
		s.stepProvider(ctx, p)
		if p.id == "claude" && !s.standalone {
			s.stepT3Accounts(ctx)
		}
	}
	if agents := own.ACPAgents(); len(agents) > 0 {
		slices.Sort(agents)
		d := ": it signs in on its own"
		if len(agents) > 1 {
			d = ": they sign in on their own"
		}
		s.line(markInfo, "Other agents", strings.Join(agents, ", ")+d)
	}
	if o.interactive && s.installed > 0 {
		s.muted("tec-h only reports what each account loads. Change it in Claude's or Codex's own settings.")
	}
	s.stepSkill() // after sign-in: a first run's login makes ~/.claude and new account folders
	if _, err := exec.LookPath("ollama"); err == nil {
		s.line(markInfo, "Local models", "ollama found. When tec-h runs local models (a later release), they use the light profile: no skills, no MCP servers, Guard on.")
	}
	s.stepMachines(ctx, machines)
	s.stepRunner(ctx)
	return s.summary(t3Fail)
}

// labelColumn is the longest label this run can print, 24 cells at most (design: Check line).
func (s *setup) labelColumn(machines []string) int {
	labels := []string{"Mode", "Terminal", "Claude", "Codex", "Other machines", "tec-h serve", "Chat store", "Stalled runs", "Unknown events", "Ended runs"}
	if !s.standalone {
		labels = append(labels, "T3 accounts", "T3 Code", "Sign-in", "T3 fallback", "T3 double-send")
	}
	if _, ok := s.health.Extras["control"].(map[string]any); ok {
		labels = append(labels, "Fallback", "Fallback stuck", "Guard rules", "Not active", "Modes", "Changed outside", "Rules root", "tec-h binary")
	}
	for _, p := range providers {
		if _, err := exec.LookPath(p.id); err == nil {
			labels = append(labels, p.name+" · "+accounts.Default)
		}
	}
	for _, a := range append(slices.Clone(s.saved), s.seeds...) {
		labels = append(labels, providerName(a.Provider)+" · "+a.Label)
	}
	for _, m := range append(slices.Clone(machines), s.t3.machines...) {
		labels = append(labels, "ssh "+m)
	}
	col := 0
	for _, l := range labels {
		if n := utf8.RuneCountInString(l); n <= maxLabel {
			col = max(col, n)
		}
	}
	return col
}

func providerName(id string) string {
	for _, p := range providers {
		if p.id == id {
			return p.name
		}
	}
	return id
}

// stepMode is step 1; it returns the summary lines when T3 is here but not usable.
func (s *setup) stepMode(ctx context.Context) []string {
	t := s.t3
	again := "run `tec-h setup` again"
	switch {
	case s.standalone:
		if s.interactive {
			s.line(markInfo, "Mode", "standalone: no T3 on "+s.machine+", so tec-h runs chats itself")
		}
		return nil
	case t.hung:
		s.line(markErr, "T3 Code", "t3 did not answer in 5 s")
		s.fix("Start T3 Code, then " + again + ".")
		return []string{"Not ready: t3 did not answer. Start T3 Code, then " + again + "."}
	case t.version == "" || semverBelow(t.version, "v0.1.11"):
		v := cmp.Or(t.version, "(unknown version)")
		s.line(markErr, "T3 Code", "t3 "+v+" is too old; tec-h needs v0.1.11 or newer")
		s.fix("Update it with `t3 update`, then " + again + ".")
		return []string{"Not ready: update t3, then " + again + "."}
	case !t.signedIn && !s.interactive:
		s.line(markWarn, "Sign-in", "not signed in: no terminal to ask in")
		s.fix("Run `tec-h setup` in a terminal to sign in.")
		return []string{"Not ready: not signed in to T3. Run `tec-h setup` in a terminal to sign in."}
	case !t.signedIn:
		s.line(markInfo, "Sign-in", "not signed in yet")
		s.fix("tec-h signs in with a code from this machine's t3; there is nothing to type.")
		if !s.yes("Sign in now?", true) {
			s.line(markWarn, "Sign-in", "not signed in")
			s.fix("Without it, you cannot answer a chat's questions from tec-h.")
			return []string{"Not ready: not signed in to T3. Run `tec-h setup` again to sign in."}
		}
		sctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		err := t.signIn(sctx)
		cancel()
		if err != nil {
			s.line(markErr, "Sign-in", err.Error())
			if msg := err.Error(); strings.Contains(msg, "not running") || strings.Contains(msg, "not on this machine") {
				s.fix("Start T3 Code, then " + again + ".")
				return []string{"Not ready: not signed in to T3. Start T3 Code, then " + again + "."}
			}
			s.fix("Run `tec-h setup` again; if it fails the same way, run `tec-h feedback`.")
			return []string{"Not ready: not signed in to T3. Run `tec-h setup` again."}
		}
	}
	if s.interactive {
		s.line(markOK, "Mode", "T3 mode: t3 "+t.version+", signed in. tec-h shows T3's chats beside its own.")
	}
	return nil
}

// semverBelow compares vX.Y.Z strings numerically.
func semverBelow(a, b string) bool {
	pa, pb := strings.Split(strings.TrimPrefix(a, "v"), "."), strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := range 3 {
		var x, y int
		if i < len(pa) {
			fmt.Sscan(pa[i], &x)
		}
		if i < len(pb) {
			fmt.Sscan(pb[i], &y)
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// rcLine is the one line step 2 offers to write, per shell (design open question 3). It is guarded by $TMUX
// so typing tec-h inside tmux does not try to start tmux again.
func rcLine(shell, home string) (rc, line string) {
	const cmd = "tmux new -A -s tec-h command tec-h"
	switch filepath.Base(shell) {
	case "zsh":
		return filepath.Join(home, ".zshrc"), `[ -z "$TMUX" ] && alias tec-h='` + cmd + `'`
	case "bash":
		return filepath.Join(home, ".bashrc"), `[ -z "$TMUX" ] && alias tec-h='` + cmd + `'`
	case "fish":
		return filepath.Join(home, ".config", "fish", "config.fish"), `test -z "$TMUX"; and alias tec-h '` + cmd + `'`
	}
	return "", ""
}

func (s *setup) stepTerminal() {
	k, _ := term.Detect(term.SystemEnv())
	tmuxV, tmuxErr := cliOutput(context.Background(), "tmux", "-V")
	switch {
	case k == term.Ghostty:
		s.line(markOK, "Terminal", "Ghostty: chats open in splits and tabs beside tec-h")
	case k == term.Tmux:
		s.line(markOK, "Terminal", "tmux: chats open in panes beside tec-h")
	case tmuxErr == nil:
		rc, line := rcLine(os.Getenv("SHELL"), s.home)
		has, _ := rcHas(rc, line)
		if has {
			s.line(markOK, "Terminal", "added to "+s.tilde(rc)+"; typing tec-h now opens it inside tmux")
			return
		}
		s.line(markInfo, "Terminal", strings.TrimSpace(string(tmuxV))+" is here, but tec-h is not inside it: chats open one at a time")
		if !s.interactive {
			return
		}
		if rc == "" {
			s.fix("For panes beside tec-h, run tec-h inside tmux: `tmux new -A -s tec-h tec-h`")
			return
		}
		s.fix("tec-h can start inside tmux by itself. It would add this one line to " + s.tilde(rc) + ":")
		s.fix("`" + line + "`")
		if !s.yes("Write it?", false) {
			return
		}
		if err := rcAppend(rc, line); err != nil {
			s.line(markErr, "Terminal", "could not write "+s.tilde(rc)+": "+err.Error())
			return
		}
		s.line(markOK, "Terminal", "added to "+s.tilde(rc)+"; typing tec-h now opens it inside tmux")
	case k == term.MacWindow:
		s.line(markInfo, "Terminal", "Terminal: chats open in new Terminal windows")
		if s.interactive {
			s.fix("For splits and tabs beside tec-h, run tec-h in Ghostty, or inside tmux: `tmux new -A -s tec-h tec-h`")
		}
	default:
		s.line(markInfo, "Terminal", "none found: chats open one at a time in this window")
		if s.interactive {
			s.fix("For panes beside tec-h, install tmux (`sudo dnf install tmux` or `sudo apt install tmux`), then run tec-h inside it: `tmux new -A -s tec-h tec-h`")
		}
	}
}

// rcHas and rcAppend are the only writes outside tec-h's own files: step 2's one line, after the user's y.
func rcHas(rc, line string) (bool, error) {
	if rc == "" {
		return false, nil
	}
	b, err := os.ReadFile(rc)
	return bytes.Contains(b, []byte(line)), err
}

func rcAppend(rc, line string) error {
	if err := os.MkdirAll(filepath.Dir(rc), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(rc, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
		line = "\n" + line // shortcut: assumes the file may not end in a newline; an extra blank line is harmless
	}
	_, err = f.WriteString(line + "\n")
	return errors.Join(err, f.Close())
}

// stepProvider is step 3 (and step 4's load line) for one provider.
func (s *setup) stepProvider(ctx context.Context, p provider) {
	if _, err := exec.LookPath(p.id); err != nil {
		other := false
		for _, q := range providers {
			if _, err := exec.LookPath(q.id); q.id != p.id && err == nil {
				other = true
			}
		}
		switch {
		case !s.interactive:
			s.line(markInfo, p.name, p.id+" is not on your PATH; "+p.name+" chats are off")
			s.fix(p.install)
		case other:
			s.line(markInfo, p.name, "not installed")
			s.fix(p.install)
		default:
			s.line(markErr, p.name, p.id+" is not on your PATH")
			s.fix(p.install)
		}
		return
	}
	s.installed++
	if p.id == "codex" {
		out, _ := cliOutput(ctx, "codex", "--version")
		f := strings.Fields(string(out))
		if len(f) == 2 && f[0] == "codex-cli" && f[1] != codexproto.Version {
			s.codexOff = true
			s.line(markErr, "Codex · "+accounts.Default, "codex "+f[1]+" is not supported yet, so Codex chats are off")
			s.fix("Run `tec-h update`. If it says up to date, a newer tec-h is not out yet.")
			return
		}
	}
	list := []accounts.Account{{Label: accounts.Default, Provider: p.id}}
	for _, a := range s.saved {
		if a.Provider == p.id && a.Label != accounts.Default {
			list = append(list, a)
		}
	}
	for _, a := range list {
		s.account(ctx, p, a, false)
	}
	if !s.interactive || !s.yes("Add another "+p.name+" account, with its own sign-in?", false) {
		return
	}
	label := s.askLabel("Name it:", func(l string) string {
		// any case: accounts/<label> sits on a disk that may ignore case
		if slices.ContainsFunc(s.saved, func(a accounts.Account) bool { return strings.EqualFold(a.Label, l) }) || strings.EqualFold(l, accounts.Default) {
			return "There is already an account named " + l + ". Pick another name."
		}
		return ""
	})
	if label == "" {
		return
	}
	dir := filepath.Join(paths.Config(), "accounts", label)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		s.line(markErr, p.name+" · "+label, "could not make "+s.tilde(dir)+": "+err.Error())
		return
	}
	s.fix(p.name + "'s own sign-in runs now, in " + s.tilde(dir) + ". It may open your browser. tec-h never sees your password or token.")
	a := accounts.Account{Label: label, Provider: p.id, Dir: dir}
	if !s.save(append(slices.Clone(s.saved), a)) {
		return
	}
	s.account(ctx, p, a, true)
}

// account prints one account's line: status, then (asked) sign-in, then the load line. Each account once per run.
func (s *setup) account(ctx context.Context, p provider, a accounts.Account, loginNow bool) {
	key := [2]string{p.id, strings.ToLower(a.Label)}
	if s.done[key] {
		return
	}
	s.done[key] = true
	label := p.name + " · " + a.Label
	noted := false
	note := func() { // the env note, once, under the account's first line, whatever follows
		if !noted {
			noted = true
			s.envNote(p, a)
		}
	}
	if !loginNow && !s.signedIn(ctx, p, a) {
		s.line(markWarn, label, "not signed in")
		note()
		if !s.interactive || !s.yes("Sign in again?", true) {
			s.notSigned++
			return
		}
		loginNow = true
	}
	if loginNow {
		if code := s.login(ctx, p, a); code != 0 {
			s.line(markErr, label, fmt.Sprintf("not signed in: %s stopped (exit code %d)", p.loginCmd, code))
			cmd, dir := p.loginCmd, a.Dir
			if dir == "" && os.Getenv(p.env) != "" { // the exported folder would win over the usual one
				dir = filepath.Join(s.home, p.home)
			}
			if dir != "" {
				cmd = p.env + `="` + strings.Replace(dir, s.home, "$HOME", 1) + `" ` + cmd
			}
			s.fix("The folder is kept. Run `tec-h setup` again, or sign in there yourself:")
			s.fix("`" + cmd + "`")
			s.notSigned++
			return
		}
		if !s.signedIn(ctx, p, a) {
			s.line(markWarn, label, "not signed in")
			s.notSigned++
			return
		}
	}
	detail := "signed in"
	switch {
	case a.Label == accounts.Default:
		detail = "signed in, in your usual ~/" + p.home
	case slices.ContainsFunc(s.seeds, func(x accounts.Account) bool { return x.Dir == a.Dir }):
		detail = "signed in, folder from T3"
	}
	if l, hit := s.limitHit(p, a); hit {
		s.line(markInfo, label, detail+"; hit its usage limit at "+l.SeenAt.Local().Format("15:04")+", resets at "+l.ResetsAt.Local().Format("15:04"))
	} else {
		s.line(markOK, label, detail)
	}
	note()
	if a.Label == accounts.Default && s.interactive && !slices.Contains(s.saved, a) {
		s.save(append(slices.Clone(s.saved), a))
	}
	if !s.interactive {
		return
	}
	if p.id == "claude" && !s.noticed {
		s.noticed = true
		s.claudeNotice()
	}
	s.muted(loadLine(p, a, s.home))
}

// envNote is the muted line under the default account when the shell points the CLI at another folder.
func (s *setup) envNote(p provider, a accounts.Account) {
	if v := os.Getenv(p.env); a.Label == accounts.Default && v != "" && filepath.Clean(v) != filepath.Join(s.home, p.home) {
		s.muted("Your shell sets " + p.env + " to another folder; tec-h uses ~/" + p.home + " for the default account.")
	}
}

func (s *setup) save(a []accounts.Account) bool {
	if err := accounts.Save(a); err != nil {
		s.line(markErr, "Accounts", "could not save: "+err.Error())
		return false
	}
	s.saved = a
	return true
}

// withoutHome is env without the provider's home variable (CLAUDE_CONFIG_DIR, CODEX_HOME).
func withoutHome(env []string, p provider) []string {
	return slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, p.env+"=") })
}

// homeEnv is the environment for one account's CLI: its folder in the provider's variable; the default keeps the CLI's own.
func homeEnv(p provider, a accounts.Account) []string {
	// default is the CLI's usual home: serve drops an exported CLAUDE_CONFIG_DIR/CODEX_HOME for it, so setup does too
	env := withoutHome(os.Environ(), p)
	if a.Dir == "" {
		return env
	}
	return append(env, p.env+"="+a.Dir)
}

func (s *setup) signedIn(ctx context.Context, p provider, a accounts.Account) bool {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.id, p.status...)
	cmd.Env = homeEnv(p, a)
	return cmd.Run() == nil // both CLIs exit 0 only when signed in; their output (paths, account) is not shown
}

// login runs the provider's own sign-in on the user's terminal; it returns the exit code.
func (s *setup) login(ctx context.Context, p provider, a accounts.Account) int {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.id, p.login...)
	cmd.Env = homeEnv(p, a)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s.child, s.out, s.out
	err := cmd.Run()
	if err == nil {
		return 0
	}
	if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() > 0 {
		return cmd.ProcessState.ExitCode()
	}
	return -1
}

func (s *setup) claudeNotice() {
	s.fix("How tec-h runs Claude: it starts the claude program you installed, unchanged and signed in as you, the way T3 Code does. Chats use your own Claude plan's limits. Anthropic writes:")
	s.muted(`"Advertised usage limits for Pro, Max, and Ultra plans assume ordinary, individual usage of Claude Code and the Agent SDK."`)
	s.muted(`"Unless previously approved, Anthropic does not allow third party developers to offer claude.ai login or rate limits for their products, including agents built on the Claude Agent SDK. Use the API key authentication methods described in the Quickstart instead."`)
	s.fix("tec-h offers no login of its own. Read both pages and decide:")
	s.fix("`https://code.claude.com/docs/en/legal-and-compliance`")
	s.fix("`https://code.claude.com/docs/en/agent-sdk/overview`")
}

// stepT3Accounts shows T3's accounts (read-only) and offers T3's own folders as tec-h accounts.
func (s *setup) stepT3Accounts(ctx context.Context) {
	if len(s.t3.accounts) > 0 {
		s.line(markInfo, "T3 accounts", strings.Join(s.t3.accounts, ", ")+": T3 manages these, tec-h only shows them")
	}
	var fresh []accounts.Account
	for _, a := range s.seeds {
		if !slices.ContainsFunc(s.saved, func(x accounts.Account) bool { return x.Dir == a.Dir || strings.EqualFold(x.Label, a.Label) }) {
			fresh = append(fresh, a)
		}
	}
	// shortcut: offered on every interactive run while a folder is left out (not remembered as "offered once"); upgrade with a state file if it nags
	if len(fresh) == 0 || !s.interactive {
		return
	}
	q := "Add them as tec-h accounts? Only the folder names are saved."
	if len(fresh) == 1 {
		s.fix("T3 keeps 1 of them in its own folder. tec-h can use the same folder, so it stays signed in:")
		q = "Add it as a tec-h account? Only the folder name is saved."
	} else {
		s.fix(fmt.Sprintf("T3 keeps %d of them in its own folders. tec-h can use the same folders, so they stay signed in:", len(fresh)))
	}
	w := 0
	for _, a := range fresh {
		w = max(w, len(a.Label))
	}
	for _, a := range fresh {
		fmt.Fprintln(s.out, "    "+s.color.String(fmt.Sprintf("%-*s  %s", w, a.Label, s.tilde(a.Dir))).Foreground(s.tok(tokMuted)).String())
	}
	if !s.yes(q, true) || !s.save(append(slices.Clone(s.saved), fresh...)) {
		return
	}
	for _, a := range fresh {
		for _, p := range providers {
			if p.id == a.Provider {
				s.account(ctx, p, a, false)
			}
		}
	}
}

type t3Instance struct{ id, driver, home string }

// readT3Instances reads T3's settings.json (through control.AllowOpen) for its Claude and Codex instances.
func readT3Instances(home string) []t3Instance {
	var st struct {
		ProviderInstances map[string]struct {
			Driver string
			Config struct {
				HomePath string `json:"homePath"`
			}
		} `json:"providerInstances"`
	}
	if b, err := control.ReadAllowed(filepath.Join(home, ".t3", "userdata"), "settings.json"); err != nil || json.Unmarshal(b, &st) != nil {
		return nil
	}
	var out []t3Instance
	for id, p := range st.ProviderInstances {
		if p.Driver == "claudeAgent" || p.Driver == "codex" {
			out = append(out, t3Instance{id, p.Driver, p.Config.HomePath})
		}
	}
	slices.SortFunc(out, func(a, b t3Instance) int { return cmp.Compare(a.id, b.id) })
	return out
}

// t3Seed is T3's accounts that keep their own folder, as tec-h accounts (plan A-Q8: homes only).
func t3Seed(inst []t3Instance, home string) []accounts.Account {
	var out []accounts.Account
	for _, i := range inst {
		prov := map[string]string{"claudeAgent": "claude", "codex": "codex"}[i.driver]
		dir := i.home
		if strings.HasPrefix(dir, "~/") {
			dir = filepath.Join(home, dir[2:])
		}
		def := filepath.Join(home, "."+prov)
		if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) == def || !accounts.LabelRe.MatchString(i.id) || i.id == accounts.Default {
			continue
		}
		out = append(out, accounts.Account{Label: i.id, Provider: prov, Dir: filepath.Clean(dir)})
	}
	return out
}

// stepMachines is step 3b: saved ssh labels plus T3's, each probed once; then add or remove.
func (s *setup) stepMachines(ctx context.Context, saved []string) {
	if s.installed == 0 && s.standalone {
		if s.interactive {
			s.line(markInfo, "Other machines", "wait for Claude Code or Codex")
		}
		return
	}
	for _, l := range saved {
		s.probe(ctx, l, "", false)
	}
	for _, l := range s.t3.machines {
		if !slices.Contains(saved, l) {
			s.probe(ctx, l, ", from T3", false)
		}
	}
	if !s.interactive {
		return
	}
	add := false
	if len(saved)+len(s.t3.machines) == 0 {
		s.line(markInfo, "Other machines", "none yet")
		add = s.yes("tec-h reaches other machines with ssh. Add one?", false)
	} else {
		switch s.ask("Add or remove a machine?", "a/r/N", "n", []string{"a", "r", "n"}) {
		case "a":
			add = true
		case "r":
			s.removeMachine(saved)
		}
	}
	for add {
		l := s.askLabel("Its ssh name, as you would type it after ssh:", func(l string) string {
			if l == data.LocalLabel {
				return "That name can't be used. Use letters, digits, \".\", \"-\" and \"_\", starting with a letter or digit."
			}
			return ""
		})
		if l == "" {
			return
		}
		if !slices.Contains(saved, l) {
			if err := accounts.SaveMachines(append(slices.Clone(saved), l)); err != nil {
				s.line(markErr, "ssh "+l, "could not save: "+err.Error())
				return
			}
			saved = append(saved, l)
		}
		s.probe(ctx, l, "", true)
		add = s.yes("Add another?", false)
	}
}

func (s *setup) removeMachine(saved []string) {
	for {
		l, ok := s.readLine("Which one:")
		if !ok || l == "" {
			return
		}
		if i := slices.Index(saved, l); i >= 0 {
			if err := accounts.SaveMachines(slices.Delete(slices.Clone(saved), i, i+1)); err != nil {
				s.fix("could not save: " + err.Error())
				return
			}
			s.fix(l + " removed.")
			return
		}
		s.refused(clean(l) + " is not a saved machine.")
	}
}

var deniedRe = regexp.MustCompile(`Permission denied`)

// backendsLine is the check line for a remote tec-h's `backends` answer (frame c-machines); ok is false
// when the machine can't run chats the usual way, so it counts in the summary.
func backendsLine(label, v string, backends []string) (mark, detail, fix string, ok bool) {
	own, t3 := slices.Contains(backends, data.BackendOwn), slices.Contains(backends, data.BackendT3)
	why := "Run `ssh " + label + " tec-h setup --check` to see why."
	switch {
	case own && t3:
		return markOK, "reachable, tec-h " + v + ": its own chats and T3's", "", true
	case own:
		return markOK, "reachable, tec-h " + v + ": its own chats; no T3 there", "", true
	case t3:
		return markInfo, "reachable, tec-h " + v + ": T3's chats only; its runner can't start there", why, false
	}
	return markErr, "reachable, but nothing there can run chats: no T3, and tec-h's runner can't start", why, false
}

// probe checks one machine over ssh in 5 s: `<bin> data` with the verb `backends` (R3.1.F), as data's
// remote calls it; an older t3c install answers only --version.
func (s *setup) probe(ctx context.Context, label, from string, justAdded bool) {
	bins := []string{".local/bin/tec-h", ".local/bin/t3c"} // alias: t3c (older installs)
	name := "ssh " + label
	for _, v := range []string{"TEC_H_REMOTE_BIN", "T3C_REMOTE_BIN"} { // alias: t3c
		if b := os.Getenv(v); b != "" {
			if !data.RemoteBinRe.MatchString(b) { // it goes on the remote shell's command line; data skips the machine too
				s.line(markErr, name, "skipped: bad "+v)
				s.fix("Set `" + v + "` to a plain path, like .local/bin/tec-h, then run `tec-h setup` again.")
				s.badMach++
				return
			}
			bins = []string{b}
			break
		}
	}
	var stderr string
	code, older := 0, false
	for i, bin := range bins {
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		verb := "data" // the request goes on stdin, never on the command line
		if i > 0 {
			verb = "--version"
		}
		cmd := exec.CommandContext(pctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "--", label, bin, verb)
		cmd.Stdin = strings.NewReader(`{"verb":"backends"}`)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		cmd.WaitDelay = time.Second
		err := cmd.Run()
		timedOut := pctx.Err() != nil
		cancel()
		stderr = clean(strings.TrimSpace(errb.String()))
		code = 0
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		switch {
		case timedOut:
			s.line(markErr, name, "did not answer in 5 s")
			s.fix("Check " + label + " is on and online, then run `tec-h setup` again.")
			s.badMach++
			return
		case err == nil && i > 0:
			v := ""
			if f := strings.Fields(out.String()); len(f) >= 2 {
				v = clean(f[1])
			}
			s.line(markWarn, name, "reachable, t3c "+v+" is older: T3's chats only"+from) // alias: t3c
			s.fix("Install tec-h there with the same command to run chats on " + label + " without T3.")
			s.limited++
			return
		case err == nil:
			var r struct {
				Backends []string
				Version  string
			}
			if json.Unmarshal(out.Bytes(), &r) != nil {
				older = true // not an answer this tec-h knows
				break
			}
			mark, detail, fix, ok := backendsLine(label, clean(r.Version), r.Backends)
			s.line(mark, name, detail+from)
			if fix != "" {
				s.fix(fix)
			}
			if !ok {
				s.limited++
			}
			return
		case code == 127 && i+1 < len(bins):
			continue
		case i == 0 && code != 127 && code != 255 && cmd.ProcessState != nil:
			older = true // a tec-h from before `backends` (or `data`) refuses the verb
		}
		break
	}
	switch {
	case older:
		s.line(markWarn, name, "reachable, its tec-h is older: T3's chats only"+from)
		s.fix("Install tec-h there with the same command to run chats on " + label + " without T3.")
		s.limited++
		return
	case code == 127:
		s.line(markErr, name, "reachable, but tec-h is not installed there"+from)
		s.fix("Install tec-h on " + label + " with the same command, or set `TEC_H_REMOTE_BIN` on this machine to where tec-h is on " + label + ". Then run `tec-h setup` again.")
	case deniedRe.MatchString(stderr):
		s.line(markErr, name, "asks for a password"+from)
		s.muted(stderr)
		s.fix("tec-h cannot type a password. Copy your key there with `ssh-copy-id " + label + "`, then run `tec-h setup` again.")
	default:
		s.line(markErr, name, "unreachable"+from)
		if stderr != "" {
			s.muted(stderr)
		}
		fix := "Add a Host " + label + " entry to ~/.ssh/config that logs in with a key, then run `tec-h setup` again."
		if justAdded {
			fix += " " + label + " is saved and shows as unreachable until then."
		}
		s.fix(fix)
	}
	s.badMach++
}

// clean turns every control character in remote text into a space, so ssh output cannot move the cursor.
var clean = control.Printable

func (s *setup) summary(t3Fail []string) int {
	s.say("")
	fixAbove := "Fix the ✕ line above, then run `tec-h setup --check` again."
	switch {
	case len(t3Fail) > 0:
		s.wrapped(s.tok(tokErr), t3Fail[0], 0)
		return 1
	case s.installed == 0 && s.standalone:
		s.wrapped(s.tok(tokErr), "Not ready: tec-h needs Claude Code or Codex. Install one, then run `tec-h setup` again.", 0)
		return 1
	case s.runnerDown:
		s.wrapped(s.tok(tokErr), "Not ready: tec-h serve can't start, so no chat runs on "+s.machine+".", 0)
		s.muted0(fixAbove)
		return 1
	case s.storeNewer:
		s.wrapped(s.tok(tokErr), "Not ready: the chat store is from a newer tec-h, so no chat runs on "+s.machine+".", 0)
		s.muted0(fixAbove)
		return 1
	case s.codexOff:
		s.wrapped(s.tok(tokErr), "Not ready: Codex chats are off. Claude chats still run.", 0)
		s.muted0(fixAbove)
		return 1
	case s.doubles > 0:
		what := "a chat"
		if s.doubles > 1 {
			what = fmt.Sprintf("%d chats", s.doubles)
		}
		s.wrapped(s.tok(tokErr), "Not ready: "+what+" got two sends for one limit.", 0)
		s.muted0(fixAbove)
		return 1
	}
	s.wrapped(s.tok(tokOK), "Ready. Run `tec-h` to start.", 0)
	switch {
	case s.notSigned == 1:
		s.muted0("1 account is not signed in; tec-h does not offer it in new chats until it is.")
	case s.notSigned > 1:
		s.muted0(fmt.Sprintf("%d accounts are not signed in; tec-h does not offer them in new chats until they are.", s.notSigned))
	}
	switch { // reachable but limited (frame c-machines)
	case s.limited == 1:
		s.muted0("1 machine needs the fix above; tec-h shows what it can run.")
	case s.limited > 1:
		s.muted0(fmt.Sprintf("%d machines need the fix above; tec-h shows what each can run.", s.limited))
	}
	switch {
	case s.badMach == 1:
		s.muted0("1 machine needs the fix above. Until then tec-h shows it as unreachable.")
	case s.badMach > 1:
		s.muted0(fmt.Sprintf("%d machines need the fix above. Until then tec-h shows them as unreachable.", s.badMach))
	}
	if s.interactive { // a --check or no-terminal run already shows what --check shows
		s.muted0("If something goes wrong later, `tec-h setup --check` shows what tec-h sees.")
	}
	return 0
}

// --- step 6: the runner block (R3.1.E's health; read only, never starts serve) ---

type stalledRun struct {
	title, project string
	quiet          time.Duration
}

// The runner as setup sees it; tests replace all four.
var (
	runnerPreflight = own.Preflight
	runnerHealth    = func(ctx context.Context) (own.ServeHealth, error) { return own.NewClient().Health(ctx) }
	runnerStalled   = stalledRuns
	runnerStore     = func(ctx context.Context) (own.Health, bool, error) { return storeOnDisk(ctx, own.RunnerRoot()) }
	runnerTitles    = chatTitles
	// fallbackNow reruns the fallback check: serve's copy can be 10 minutes old (control.go checkEvery).
	fallbackNow = control.FallbackCheck
)

// runnerUsage reads the usage limits serve has seen; called only while serve runs (Call would start it).
var runnerUsage = func(ctx context.Context) []own.Limit {
	var ls []own.Limit
	own.NewClient().Call(ctx, own.Query{Op: "usage"}, &ls)
	return ls
}

// loadRunner asks serve for its health and, when it runs, its usage limits. It never starts serve.
func (s *setup) loadRunner(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if s.healthErr = runnerPreflight(); s.healthErr == nil {
		s.health, s.healthErr = runnerHealth(ctx)
	}
	if s.healthErr == nil {
		s.limits = runnerUsage(ctx)
	}
}

// limitHit is the account's window that is used up and not yet reset. Limit.Account is the label ("" for a
// default home); rows without a Provider (stored before migration 4) are skipped.
func (s *setup) limitHit(p provider, a accounts.Account) (own.Limit, bool) {
	acct := a.Label
	if acct == accounts.Default {
		acct = ""
	}
	for _, l := range s.limits {
		if l.Provider == p.id && l.Account == acct && l.UsedPct >= 100 && l.ResetsAt.After(time.Now()) {
			return l, true
		}
	}
	return own.Limit{}, false
}

// stalledRuns names the chats whose open run has been quiet past own.QuietAfter; called only while serve runs.
// chatTitles names every chat serve knows as "<title> (<project>)", for the control lines.
func chatTitles(ctx context.Context) map[string]string {
	c := own.NewClient()
	var top own.ListReply
	if c.Call(ctx, own.Query{Op: "list"}, &top) != nil {
		return nil
	}
	out := map[string]string{}
	for _, p := range top.Projects {
		var l own.ListReply
		if c.Call(ctx, own.Query{Op: "list", ProjectID: p.ID}, &l) != nil {
			continue
		}
		addTitles(out, p, l.Chats)
	}
	return out
}

// addTitles maps each chat of p to "<title> (<project>)"; a chat with no title (a sub-agent chat can have
// none) is left out, so the caller shows its id.
func addTitles(out map[string]string, p own.Project, chats []own.ChatInfo) {
	for _, ch := range chats {
		if t := clean(ch.Title); strings.TrimSpace(t) != "" {
			out[ch.ID] = t + " (" + clean(cmp.Or(p.Title, filepath.Base(p.Path))) + ")"
		}
	}
}

func stalledRuns(ctx context.Context) []stalledRun {
	c := own.NewClient()
	var top own.ListReply
	if c.Call(ctx, own.Query{Op: "list"}, &top) != nil {
		return nil
	}
	var out []stalledRun
	for _, p := range top.Projects {
		var l own.ListReply
		if c.Call(ctx, own.Query{Op: "list", ProjectID: p.ID}, &l) != nil {
			continue
		}
		var ids []string
		titles := map[string]string{}
		for _, ch := range l.Chats {
			if ch.ActiveRunID != "" {
				ids, titles[ch.ID] = append(ids, ch.ID), ch.Title
			}
		}
		if len(ids) == 0 {
			continue
		}
		live := map[string]own.LiveInfo{}
		if c.Call(ctx, own.Query{Op: "live", ChatIDs: ids}, &live) != nil {
			continue
		}
		for id, lv := range live {
			if lv.Quiet >= own.QuietAfter {
				out = append(out, stalledRun{titles[id], cmp.Or(p.Title, filepath.Base(p.Path)), lv.Quiet})
			}
		}
	}
	return out
}

// storeOnDisk reads the chat store in dir while serve is down, read-only so no migration runs; isNew when
// there is none yet. The version a new store gets is read from an empty store in a temp folder.
func storeOnDisk(ctx context.Context, dir string) (h own.Health, isNew bool, err error) {
	p := filepath.Join(dir, "state.sqlite")
	if _, err := os.Stat(p); err != nil {
		fresh, err := newStoreHealth(ctx)
		return fresh, err == nil, err
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro"}).String())
	if err != nil {
		return h, false, err
	}
	defer db.Close()
	h.Path, h.Rows = p, map[string]int64{}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&h.Version); err != nil {
		return h, false, err
	}
	// shortcut: when no temp store can be made the version is not compared (serve still refuses a newer one); own exports no schema constant
	if fresh, err := newStoreHealth(ctx); err == nil && h.Version > fresh.Version { // serve refuses this store (own.Open), so say it the way serve does
		return h, false, &storeNewerError{h.Version, fresh.Version}
	}
	for _, t := range []string{"chats", "messages"} {
		var n int64
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+t).Scan(&n); err != nil {
			return h, false, err
		}
		h.Rows[t] = n
	}
	return h, false, nil
}

// storeNewerError is a store serve refuses to open; Error is serve's wording (own.Open).
type storeNewerError struct{ have, want int }

func (e *storeNewerError) Error() string { return e.detail() + "; update tec-h" }
func (e *storeNewerError) detail() string {
	return fmt.Sprintf("schema version %d is newer than this tec-h (%d)", e.have, e.want)
}

func newStoreHealth(ctx context.Context) (own.Health, error) {
	dir, err := os.MkdirTemp("", "tec-h-setup-*")
	if err != nil {
		return own.Health{}, err
	}
	defer os.RemoveAll(dir)
	st, err := own.Open(dir)
	if err != nil {
		return own.Health{}, err
	}
	defer st.Close()
	return st.Health(ctx)
}

var cliTimeout = 5 * time.Second // tests shorten it

// cliOutput runs a CLI's version command with a time limit, so a hung binary cannot hang setup.
func cliOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second // a child that keeps stdout open cannot hold Output past the limit
	cmd.Env = os.Environ()
	for _, p := range providers { // as the auth probes: codex --version writes into CODEX_HOME, which setup does not use
		cmd.Env = withoutHome(cmd.Env, p)
	}
	return cmd.Output()
}

// Claude versions the fixtures cover; same as own.claudeTestedMin/claudeTestedBelow (unexported there).
const claudeTestedMin, claudeTestedBelow = "2.1.346", "2.2.0"

func (s *setup) stepRunner(ctx context.Context) {
	if s.installed == 0 && s.standalone { // frame s-none: nothing to run yet
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	h, err := s.health, s.healthErr
	var se *own.ServeError
	switch {
	case errors.As(err, &se):
		s.runnerDown = true
		s.line(markErr, "tec-h serve", se.Msg)
		s.fix(cmdify(se.Fix))
		s.line(markInfo, "Chat store", "waits for tec-h serve")
	case errors.Is(err, own.ErrNotRunning):
		s.line(markInfo, "tec-h serve", "not running yet; it starts with your first chat")
		st, isNew, err := runnerStore(ctx)
		var newer *storeNewerError
		switch {
		case errors.As(err, &newer): // serve refuses this store, so no chat can start
			s.storeNewer = true
			s.line(markErr, "Chat store", newer.detail())
			s.fix("Run `tec-h update`, then `tec-h setup --check` again.")
		case err != nil:
			s.line(markErr, "Chat store", err.Error())
		case isNew:
			s.line(markOK, "Chat store", fmt.Sprintf("new, version %d", st.Version))
		default:
			s.storeLine(st)
		}
	case err != nil:
		s.runnerDown = true
		s.line(markErr, "tec-h serve", "can't start: "+err.Error())
		s.line(markInfo, "Chat store", "waits for tec-h serve")
	default:
		up := time.Duration(h.UptimeSec) * time.Second
		d := fmt.Sprintf("%d min", int(up.Minutes())%60)
		if up >= time.Hour {
			d = fmt.Sprintf("%d h %s", int(up.Hours()), d)
		}
		s.line(markOK, "tec-h serve", fmt.Sprintf("running for %s, %d chats active", d, h.ActiveChats))
		s.storeLine(h.Store)
	}
	s.cliLines(ctx)
	if err != nil {
		return
	}
	s.healthLines(ctx, h)
}

func (s *setup) storeLine(h own.Health) {
	s.line(markOK, "Chat store", fmt.Sprintf("version %d, %s chats, %s messages", h.Version, thousands(h.Rows["chats"]), thousands(h.Rows["messages"])))
}

// cliLines checks each installed provider CLI's version against the range tec-h was tested with.
func (s *setup) cliLines(ctx context.Context) {
	if out, err := cliOutput(ctx, "claude", "--version"); err == nil {
		if v, _, _ := strings.Cut(strings.TrimSpace(string(out)), " "); v != "" {
			switch {
			case semverBelow("v"+v, "v"+claudeTestedMin):
				s.line(markWarn, "claude", v+" is older than tec-h has tested (from "+claudeTestedMin+"). Chats still run; if one acts oddly, update Claude Code.")
			case !semverBelow("v"+v, "v"+claudeTestedBelow):
				s.line(markWarn, "claude", v+" is newer than tec-h has tested (below "+claudeTestedBelow+"). Chats still run; if one acts oddly, run `tec-h update`.")
			default:
				s.line(markOK, "claude", v+", tested with tec-h")
			}
		}
	}
	if _, err := exec.LookPath("codex"); err == nil && !s.codexOff {
		s.line(markOK, "codex", codexproto.Version+", tested with tec-h")
	}
}

// healthLines are the lines shown by --check, and by setup only when something is wrong.
func (s *setup) healthLines(ctx context.Context, h own.ServeHealth) {
	if h.StalledRuns > 0 {
		runs := runnerStalled(ctx)
		if len(runs) == 0 {
			s.line(markWarn, "Stalled runs", fmt.Sprintf("%d %s no output for %d min or more. Open %s to stop it, or leave it.", h.StalledRuns, chatsHave(h.StalledRuns), int(own.QuietAfter.Minutes()), itOrOne(h.StalledRuns)))
		} else {
			var names []string
			longest := time.Duration(0)
			for _, r := range runs {
				names = append(names, clean(r.title)+" ("+clean(r.project)+")")
				longest = max(longest, r.quiet)
			}
			s.line(markWarn, "Stalled runs", fmt.Sprintf("%d %s no output for %d min: %s. Open %s to stop it, or leave it.",
				len(runs), chatsHave(len(runs)), int(longest.Minutes()), strings.Join(names, ", "), itOrOne(len(runs))))
		}
	} else if s.check {
		s.line(markOK, "Stalled runs", "none")
	}
	var unknown []string
	ended := map[string]int{}
	for _, name := range slices.Sorted(mapsKeys(h.Drivers)) {
		d := h.Drivers[name]
		prov, _, _ := strings.Cut(name, ":")
		if m, ok := d["unknown_events"].(map[string]any); ok && len(m) > 0 {
			total, parts := 0, []string{}
			for _, typ := range slices.Sorted(mapsKeys(m)) {
				n := num(m[typ])
				total += n
				parts = append(parts, fmt.Sprintf("%s, %d times", clean(typ), n))
			}
			unknown = append(unknown, fmt.Sprintf("%d %s events tec-h does not know yet (%s)", total, prov, strings.Join(parts, "; ")))
		}
		if n := num(d["runs_without_result"]); n > 0 {
			ended[prov] += n
		}
	}
	switch {
	case len(unknown) > 0:
		s.line(markWarn, "Unknown events", strings.Join(unknown, "; ")+". They are skipped; the chat goes on.")
	case s.check:
		s.line(markOK, "Unknown events", "none")
	}
	for _, prov := range slices.Sorted(mapsKeys(ended)) {
		n := ended[prov]
		runs, it := "1 run", "it is"
		if n > 1 {
			runs, it = fmt.Sprintf("%d runs", n), "they are"
		}
		s.line(markWarn, "Ended runs", fmt.Sprintf("%s ended without %s saying it finished; %s marked failed in its chat.", runs, prov, it))
	}
	profErr := ""
	for _, name := range slices.Sorted(mapsKeys(h.Extras)) {
		switch v := h.Extras[name].(type) { // only keys setup knows; an unknown key never prints raw
		case string:
			if name == "t3fallback" && !s.standalone { // data/t3fallback.go: "off: <reason>" or "session=… expires=…"
				if r, off := strings.CutPrefix(v, "off: "); off {
					if r == "no t3" { // serve says this when T3 has no server-runtime.json too; t3 is on PATH here
						r = "T3 is not running"
					}
					s.line(markInfo, "T3 fallback", "off: "+clean(r))
				} else {
					s.line(markOK, "T3 fallback", "on")
				}
			}
		case float64:
			if name == "t3_double_send" && !s.standalone { // frame c-r2
				s.doubles = int(v)
				var names []string // data's t3_double_send_chats, by title; an older serve sends none
				if ids, _ := h.Extras["t3_double_send_chats"].([]any); len(ids) > 0 {
					titles := runnerTitles(ctx)
					for _, id := range ids {
						if id, ok := id.(string); ok {
							names = append(names, clean(cmp.Or(titles[id], id)))
						}
					}
				}
				d := ""
				if len(names) > 0 {
					d = ": " + strings.Join(names, ", ")
				}
				switch n := s.doubles; {
				case n == 1:
					s.line(markErr, "T3 double-send", "1 chat got two sends for one limit within 10 min"+d)
				case n > 1:
					s.line(markErr, "T3 double-send", fmt.Sprintf("%d chats got two sends for one limit within 10 min", n)+d)
				default:
					s.line(markOK, "T3 double-send", "none")
				}
			}
		case map[string]any: // serve's "profile": setup prints its own Profile row; only its runtime error is new
			if e, _ := v["error"].(string); name == "profile" && e != "" {
				profErr = clean(e)
			}
			if name == "control" {
				s.controlLines(ctx, v)
			}
		}
	}
	if s.check || profErr != "" { // last, as in frames c-ok and c-warn; one Profile row
		switch p, err := accounts.ActiveProfile(); {
		case profErr != "":
			s.line(markWarn, "Profile", profErr)
		case err != nil:
			s.line(markWarn, "Profile", err.Error())
		case p.Name == "default":
			s.line(markInfo, "Profile", "default; local models will use light")
		default:
			s.line(markInfo, "Profile", p.Name)
		}
	}
}

// controlLines are R2's control alarms from serve's health (frame c-r2): the fallback check, then one line per set alarm.
func (s *setup) controlLines(ctx context.Context, v map[string]any) {
	var c own.ControlHealth
	if b, err := json.Marshal(v); err != nil || json.Unmarshal(b, &c) != nil {
		return
	}
	ids := func(l []string) string {
		for i := range l {
			l[i] = clean(l[i])
		}
		return strings.Join(l, ", ")
	}
	chats := func(n int) string {
		if n == 1 {
			return "1 chat"
		}
		return fmt.Sprintf("%d chats", n)
	}
	var titles map[string]string
	named := func(l []string) string { // "<title> (<project>)" from the chat store; the id when it has none
		if titles == nil {
			if titles = runnerTitles(ctx); titles == nil {
				titles = map[string]string{}
			}
		}
		for i, id := range l {
			l[i] = cmp.Or(titles[id], id)
		}
		return ids(l)
	}
	if c.FallbackCheck != "" { // serve checks; rerun it so a settings save shows now, as `tec-h fallback check` does
		ready, f, err := fallbackNow(io.Discard)
		if err != nil {
			f = "fallback check failed: " + err.Error()
		}
		mark := markWarn
		if ready && err == nil {
			mark = markOK
		}
		s.line(mark, "Fallback", clean(f))
	}
	if n := len(c.Stuck); n > 0 {
		s.line(markWarn, "Fallback stuck", chats(n)+": "+named(c.Stuck))
		s.fix("Run `tec-h fallback check` to see which step can't run.")
	}
	if p := c.HookP95ms; p > 0 { // 0: no Guard decision yet
		mark, d := markOK, fmt.Sprintf("hook p95 %d ms", p)
		if p > 200 {
			mark = markWarn
		}
		if c.HookChecks > 0 { // an older serve sends no count
			d += " over " + thousands(int64(c.HookChecks)) + " checks today"
		}
		s.line(mark, "Guard rules", d)
	}
	if n := len(c.GuardNotActive); n > 0 {
		s.line(markWarn, "Not active", chats(n)+" had a tool run with no rules check: "+named(c.GuardNotActive))
	}
	if n := len(c.ModesNotActive); n > 0 {
		s.line(markWarn, "Modes", "not active on "+chats(n)+": "+named(c.ModesNotActive))
	} else if s.check {
		s.line(markInfo, "Modes", saverLevels()+"every session has its modes")
	}
	for _, f := range c.ChangedOutside { // one line per file, as the UI's alarms
		path := strings.TrimSuffix(f, " changed outside tec-h")
		name := clean(filepath.Base(path))
		if t, ok := c.OutsideAt[path]; ok { // an older serve sends no time
			name += " at " + t.Local().Format("15:04")
		}
		if filepath.Base(path) == "fallback.json" { // only fallback.json turns Fallback off (own.FallbackOutside)
			name += "; Fallback is off until you confirm it in tec-h"
		}
		s.line(markWarn, "Changed outside", name)
	}
	var plain []string // chats whose move serve did not send (an older serve): today's line
	for _, id := range c.RootChanged {
		if !slices.ContainsFunc(c.RootMoves, func(m control.RootMove) bool { return m.Chat == id }) {
			plain = append(plain, id)
		}
	}
	for _, m := range c.RootMoves {
		s.line(markWarn, "Rules root", "changed for "+named([]string{m.Chat})+": "+s.tilde(clean(m.From))+" → "+s.tilde(clean(m.To)))
	}
	if n := len(plain); n > 0 {
		s.line(markWarn, "Rules root", "changed for "+chats(n)+": "+named(plain))
	}
	if b := clean(c.Binary); b != "" {
		mark, d := markInfo, b
		if c.ConfirmBinary {
			mark, d = markWarn, b+"; confirm it in tec-h"
		}
		s.line(mark, "tec-h binary", d)
	}
}

// saverLevels is "Context saver Lite on 2 chats; " from modes.json (frame c-r2), "" when no chat has a level.
func saverLevels() string {
	m, err := control.ReadModes()
	if err != nil { // a broken modes.json shows in the hook and the UI; this info line just leaves the level out
		return ""
	}
	per := map[string]int{}
	for _, ms := range m.Chats {
		level := ""
		for _, md := range ms {
			if l, ok := strings.CutPrefix(md.Skill, "context-saver="); ok && l != "" {
				level, _, _ = strings.Cut(l, ":") // the last one wins, as control.ModeText; every custom:<ids> is Custom
			}
		}
		if level != "" {
			per[level]++
		}
	}
	var parts []string
	for _, l := range slices.Sorted(mapsKeys(per)) {
		chats := "chats"
		if per[l] == 1 {
			chats = "chat"
		}
		r, n := utf8.DecodeRuneInString(l)
		parts = append(parts, fmt.Sprintf("%s on %d %s", clean(strings.ToUpper(string(r))+l[n:]), per[l], chats))
	}
	if len(parts) == 0 {
		return ""
	}
	return "Context saver " + strings.Join(parts, ", ") + "; "
}

func itOrOne(n int) string {
	if n == 1 {
		return "it"
	}
	return "one"
}

func chatsHave(n int) string {
	if n == 1 {
		return "chat has had"
	}
	return "chats have had"
}

func mapsKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// num reads a JSON number (float64 after the socket) or an int.
func num(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

// thousands writes 1204 as 1,204.
func thousands(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// cmdify marks serve's fix commands (chmod …, rm …) as unbreakable commands.
var fixCmdRe = regexp.MustCompile(`(chmod 700 \S+?|rm \S+?)(,|$)`)

func cmdify(fix string) string {
	return strings.ReplaceAll(fixCmdRe.ReplaceAllString(fix, "`$1`$2"), "tec-h setup --check", "`tec-h setup --check`")
}

// --- step 4: what each account loads (allowlist reads only) ---

// loadLine is step 4's muted line: counts and MCP server names only, never a value. The reader is control.ReadLoads
// (the Kit's too), which opens only the allowlisted files.
func loadLine(p provider, a accounts.Account, userHome string) string {
	home := a.Dir
	if home == "" {
		home = filepath.Join(userHome, p.home)
	}
	cj := home
	if a.Dir == "" {
		cj = userHome // the default home keeps .claude.json beside the folder
	}
	l := control.ReadLoads(home, cj, p.id == "claude")
	skills, bytesN, plugins, mcp := len(l.Skills), 0, l.Plugins, l.MCP
	for _, s := range l.Skills {
		bytesN += s.Bytes
	}
	// shortcut: tokens count skill front matter only; MCP tool lists need the server started. Upgrade when 1E can report them.
	if skills+plugins+len(mcp) == 0 {
		return "loads nothing beyond " + p.name + " itself: ~0 tokens"
	}
	var parts []string
	plural := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %ss", n, one)
	}
	if skills > 0 {
		parts = append(parts, plural(skills, "skill"))
	}
	if plugins > 0 {
		parts = append(parts, plural(plugins, "plugin"))
	}
	if len(mcp) > 0 {
		names := make([]string, len(mcp))
		for i, n := range mcp {
			names[i] = clean(n)
		}
		slices.Sort(names)
		if len(names) > 5 {
			names = append(names[:4], fmt.Sprintf("and %d more", len(names)-4))
		}
		parts = append(parts, plural(len(mcp), "MCP server")+" ("+strings.Join(names, ", ")+")")
	}
	// a line that lists anything never says it costs nothing: ~1k at least
	return fmt.Sprintf("loads %s: ~%dk tokens at the start of each chat", strings.Join(parts, ", "), max(1, (bytesN/4+500)/1000))
}

// --- output: check lines, fix lines, questions ---

// DESIGN.md §2 tokens: dark truecolor, dark 256, light truecolor, light 256.
var (
	tokFg    = [4]string{"#f5f5f5", "255", "#18181b", "234"}
	tokMuted = [4]string{"#a1a1a1", "247", "#71717b", "242"}
	tokOK    = [4]string{"#00d492", "42", "#007a55", "29"}
	tokWarn  = [4]string{"#ffb900", "214", "#bb4d00", "130"}
	tokErr   = [4]string{"#ff6467", "203", "#c10007", "124"}
)

// tokenValue picks a token's value for the terminal's ground and colour depth.
func tokenValue(t [4]string, dark, trueColor bool) string {
	i := 1
	if trueColor {
		i = 0
	}
	if !dark {
		i += 2
	}
	return t[i]
}

func (s *setup) tok(t [4]string) termenv.Color {
	return s.color.Color(tokenValue(t, s.dark, s.color.Profile == termenv.TrueColor))
}

func (s *setup) say(t string) { fmt.Fprintln(s.out, t) }

func (s *setup) tilde(p string) string {
	if s.home != "" && strings.HasPrefix(p, s.home+"/") {
		return "~" + p[len(s.home):]
	}
	return p
}

// line prints a check line: mark, label padded to the label column, two spaces, detail hanging under itself.
func (s *setup) line(mark, label, detail string) {
	c := map[string][4]string{markOK: tokOK, markErr: tokErr, markWarn: tokWarn}[mark]
	if c[0] == "" {
		c = tokMuted
	}
	m := s.color.String(mark).Foreground(s.tok(c))
	n := utf8.RuneCountInString(label)
	col := s.col
	if n <= maxLabel { // a label added during the run, longer than the column, still fits on its line
		col = max(col, n)
	}
	at := 2 + col + 2
	lines := wrapWords(detail, s.width-at, s.width-at)
	if n > col { // a label over 24 cells takes its own line; the detail starts on the next one
		fmt.Fprintf(s.out, "%s %s\n", m, label)
	} else {
		first := ""
		if len(lines) > 0 {
			first, lines = s.style(s.tok(tokMuted), lines[0]), lines[1:]
		}
		fmt.Fprintf(s.out, "%s %s%s%s\n", m, label, strings.Repeat(" ", col-n+2), first)
	}
	for _, l := range lines {
		fmt.Fprintf(s.out, "%s%s\n", strings.Repeat(" ", at), s.style(s.tok(tokMuted), l))
	}
}

func (s *setup) fix(t string)    { s.wrapped(nil, t, 2) }
func (s *setup) muted(t string)  { s.wrapped(s.tok(tokMuted), t, 2) }
func (s *setup) muted0(t string) { s.wrapped(s.tok(tokMuted), t, 0) }

// wrapped prints t at indent, wrapped at the line width; `back-quoted` parts are commands, never broken, in fg bold.
func (s *setup) wrapped(c termenv.Color, t string, indent int) {
	for _, l := range wrapWords(t, s.width-indent, s.width-indent) {
		fmt.Fprintln(s.out, strings.Repeat(" ", indent)+s.style(c, l))
	}
}

func (s *setup) style(c termenv.Color, l string) string {
	var b strings.Builder
	for i, part := range strings.Split(l, "\x00") { // odd parts are commands
		st := s.color.String(part)
		if i%2 == 1 {
			st = st.Bold().Foreground(s.tok(tokFg))
		} else if c != nil {
			st = st.Foreground(c)
		}
		b.WriteString(st.String())
	}
	return b.String()
}

// wrapWords splits t into lines of at most first (then rest) cells; a `command` is one unbreakable word,
// marked with NUL bytes around it for style.
func wrapWords(t string, first, rest int) []string {
	var words []string
	prev := " " // the text before the current segment
	for i, seg := range strings.Split(t, "`") {
		if i%2 == 1 {
			c := "\x00" + seg + "\x00"
			if r, _ := utf8.DecodeLastRuneInString(prev); len(words) > 0 && prev != "" && !unicode.IsSpace(r) {
				words[len(words)-1] += c // "(`cmd`" keeps the bracket on the command
			} else {
				words = append(words, c)
			}
			continue
		}
		prev = seg
		f := strings.Fields(seg)
		if len(f) > 0 && len(words) > 0 && !strings.HasPrefix(seg, " ") { // "`cmd`." keeps the period on the command
			words[len(words)-1] += f[0]
			f = f[1:]
		}
		words = append(words, f...)
	}
	var lines []string
	cur, width := "", first
	for _, w := range words {
		n := utf8.RuneCountInString(strings.ReplaceAll(w, "\x00", ""))
		curN := utf8.RuneCountInString(strings.ReplaceAll(cur, "\x00", ""))
		switch {
		case cur == "":
			cur = w
		case curN+1+n <= width:
			cur += " " + w
		default:
			lines, cur, width = append(lines, cur), w, rest
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// readLine prints a prompt as a fix line and reads one answer; ok is false at the end of input.
func (s *setup) readLine(prompt string) (string, bool) {
	if s.eof { // input ended (ctrl-D): ask nothing more, every later question takes "no"
		return "", false
	}
	ls := wrapWords(prompt, s.width-2, s.width-2)
	for _, l := range ls[:len(ls)-1] {
		fmt.Fprintln(s.out, "  "+s.style(nil, l))
	}
	fmt.Fprint(s.out, "  "+s.style(nil, ls[len(ls)-1])+" ")
	a, err := s.in.ReadString('\n')
	if err != nil { // also "n" then ctrl-D: end the prompt's line so the next output starts on its own
		fmt.Fprintln(s.out)
		s.eof = true
		return "", false
	}
	return strings.TrimSpace(a), true
}

// refused is the error line under a refused answer; the same question is then asked again.
func (s *setup) refused(msg string) { s.wrapped(s.tok(tokErr), msg, 2) }

// ask asks until the answer is one of opts; enter gives def; end of input gives "n".
func (s *setup) ask(q, choices, def string, opts []string) string {
	for {
		a, ok := s.readLine(q + " [" + choices + "]")
		if !ok {
			return "n"
		}
		a = strings.ToLower(a)
		if a == "" {
			return def
		}
		if slices.Contains(opts, a) {
			return a
		}
		if a == "yes" || a == "no" {
			return a[:1]
		}
		s.refused("Answer " + strings.Join(opts[:len(opts)-1], ", ") + " or " + opts[len(opts)-1] + ".")
	}
}

func (s *setup) yes(q string, def bool) bool {
	if def {
		return s.ask(q, "Y/n", "y", []string{"y", "n"}) == "y"
	}
	return s.ask(q, "y/N", "n", []string{"y", "n"}) == "y"
}

// askLabel asks for a name until it passes the label rule and taken; "" when the input ends or is empty.
func (s *setup) askLabel(prompt string, taken func(string) string) string {
	for {
		l, ok := s.readLine(prompt)
		if !ok || l == "" {
			return ""
		}
		if !accounts.LabelRe.MatchString(l) {
			s.refused(`That name can't be used. Use letters, digits, ".", "-" and "_", starting with a letter or digit.`)
			continue
		}
		if msg := taken(l); msg != "" {
			s.refused(msg)
			continue
		}
		return l
	}
}
