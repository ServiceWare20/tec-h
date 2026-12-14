package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/muesli/termenv"

	"github.com/ServiceWare20/tec-h/internal/accounts"
	"github.com/ServiceWare20/tec-h/internal/control"
	"github.com/ServiceWare20/tec-h/internal/own"
)

// runnerFake stands in for tec-h serve: setup never reaches the real runner root or socket in tests.
type runnerFake struct {
	pre     error
	health  *own.ServeHealth // nil: not running
	stalled []stalledRun
	store   own.Health // the store on disk when serve is down; Version 0: no file yet
	limits  []own.Limit
	titles  map[string]string // chat id → "<title> (<project>)"
	// the fresh fallback check
	ready    bool
	check    string
	checkErr error
}

var stubbed bool

func fakeRunner(t *testing.T, f runnerFake) {
	t.Helper()
	p, h, s, st, u, ti, fb := runnerPreflight, runnerHealth, runnerStalled, runnerStore, runnerUsage, runnerTitles, fallbackNow
	stubbed = true
	t.Cleanup(func() {
		runnerPreflight, runnerHealth, runnerStalled, runnerStore, runnerUsage, runnerTitles, fallbackNow, stubbed = p, h, s, st, u, ti, fb, false
	})
	runnerUsage = func(context.Context) []own.Limit { return f.limits }
	runnerPreflight = func() error { return f.pre }
	runnerHealth = func(context.Context) (own.ServeHealth, error) {
		if f.health == nil {
			return own.ServeHealth{}, own.ErrNotRunning
		}
		return *f.health, nil
	}
	runnerStalled = func(context.Context) []stalledRun { return f.stalled }
	runnerTitles = func(context.Context) map[string]string { return f.titles }
	fallbackNow = func(io.Writer) (bool, string, error) {
		return f.ready, f.check, f.checkErr
	}
	runnerStore = func(context.Context) (own.Health, bool, error) {
		if f.store.Version == 0 {
			return own.Health{Version: 3}, true, nil
		}
		return f.store, false, nil
	}
}

func TestSetupRunnerNotRunning(t *testing.T) {
	e := newFakeEnv(t, "claude", "codex")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	e.signIn(t, filepath.Join(e.home, ".codex"))
	got, code := setupRun(t, false, true, "n\nn\nn\n")
	want := "○ tec-h serve       not running yet; it starts with your first chat\n" +
		"✓ Chat store        new, version 3\n" +
		"✓ claude            2.1.346, tested with tec-h\n" +
		"✓ codex             0.177.1, tested with tec-h\n\nReady."
	if !strings.Contains(got, want) || code != 0 {
		t.Fatalf("exit %d, got:\n%s", code, got)
	}
	for _, quiet := range []string{"Stalled runs", "Unknown events", "Ended runs"} {
		if strings.Contains(got, quiet) {
			t.Errorf("setup printed %q while all is well", quiet)
		}
	}
}

func TestSetupRunnerCannotStart(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	fakeRunner(t, runnerFake{pre: &own.ServeError{
		Msg: "can't start: ~/.local/state/tec-h is open to other users (mode 0755)",
		Fix: "tec-h keeps its socket there and needs it private. Run chmod 700 ~/.local/state/tec-h, then tec-h setup --check again."}})
	got, code := setupRun(t, true, false, "")
	want := "✕ tec-h serve       can't start: ~/.local/state/tec-h is open to other users\n" +
		"                    (mode 0755)\n" +
		"  tec-h keeps its socket there and needs it private. Run\n" +
		"  chmod 700 ~/.local/state/tec-h, then tec-h setup --check again.\n" +
		"○ Chat store        waits for tec-h serve\n" +
		"✓ claude            2.1.346, tested with tec-h\n"
	if !strings.Contains(got, want) || code != 1 ||
		!strings.HasSuffix(got, "\nNot ready: tec-h serve can't start, so no chat runs on this Mac.\nFix the ✕ line above, then run tec-h setup --check again.\n") {
		t.Fatalf("exit %d, got:\n%s", code, got)
	}
}

func TestSetupRunnerWarnings(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	t.Setenv("FAKE_CLAUDE_VERSION", "2.2.1")
	fakeRunner(t, runnerFake{
		health: &own.ServeHealth{UptimeSec: 6*3600 + 3*60, ActiveChats: 2, StalledRuns: 1,
			Drivers: map[string]map[string]any{"claude": {"unknown_events": map[string]any{"system/hook_progress": 14.0}, "runs_without_result": 1.0}},
			Store:   own.Health{Version: 3, Rows: map[string]int64{"chats": 42, "messages": 1204}},
			Extras: map[string]any{"fallback": "on", "t3fallback": "off: no t3", "t3_double_send": 0.0, // serve's profile extra (light: the whole map) and any other map never print raw
				"profile": map[string]any{"name": "light", "claude": []any{"--strict-mcp-config"}, "error": ""}, "guard": map[string]any{"on": true}, "queue": []any{"x"}}},
		stalled: []stalledRun{{title: "Add retry to the invoice sync", project: "billing-api", quiet: 12 * time.Minute}},
	})
	got, code := setupRun(t, true, false, "")
	want := "✓ tec-h serve       running for 6 h 3 min, 2 chats active\n" +
		"✓ Chat store        version 3, 42 chats, 1,204 messages\n" +
		"◆ claude            2.2.1 is newer than tec-h has tested (below 2.2.0). Chats\n" +
		"                    still run; if one acts oddly, run tec-h update.\n" +
		"◆ Stalled runs      1 chat has had no output for 12 min: Add retry to the\n" +
		"                    invoice sync (billing-api). Open it to stop it, or leave it.\n" +
		"◆ Unknown events    14 claude events tec-h does not know yet\n" +
		"                    (system/hook_progress, 14 times). They are skipped; the chat\n" +
		"                    goes on.\n" +
		"◆ Ended runs        1 run ended without claude saying it finished; it is marked\n" +
		"                    failed in its chat.\n" +
		"○ Profile           default; local models will use light\n"
	// unknown keys and T3 keys in standalone never print raw (design check R2U-built-r4 #1)
	if !strings.Contains(got, want) || code != 0 || strings.Contains(got, "map[") || strings.Contains(got, "queue") ||
		strings.Contains(got, "fallback") || strings.Contains(got, "t3") ||
		strings.Count(strings.ToLower(got), "profile") != 1 {
		t.Fatalf("exit %d, got:\n%s\nwant:\n%s", code, got, want)
	}
}

// An account that hit its usage limit (serve running) says when, and when it resets; a passed reset says nothing.
func TestSetupUsageLimitLine(t *testing.T) {
	e := newFakeEnv(t, "claude", "codex")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	e.signIn(t, filepath.Join(e.home, ".codex"))
	work := filepath.Join(e.cfg, "tec-h", "accounts", "work")
	e.signIn(t, work)
	accounts.Save([]accounts.Account{{Label: "work", Provider: "claude", Dir: work}})
	hit := time.Now().Add(-time.Hour).Truncate(time.Minute)
	reset := time.Now().Add(3 * time.Hour).Truncate(time.Minute)
	fakeRunner(t, runnerFake{health: &own.ServeHealth{Store: own.Health{Version: 3}}, limits: []own.Limit{
		{Provider: "claude", Account: "work", Window: "five_hour", UsedPct: 100, SeenAt: hit, ResetsAt: reset},
		{Provider: "codex", Account: "", Window: "primary", UsedPct: 100, SeenAt: hit, ResetsAt: time.Now().Add(-time.Minute)},
		{Provider: "codex", Account: "work", Window: "primary", UsedPct: 100, SeenAt: hit, ResetsAt: reset}, // another provider's "work"
		{Provider: "claude", Account: "", Window: "five_hour", UsedPct: 40, SeenAt: hit, ResetsAt: reset},
		{Provider: "", Account: "", Window: "five_hour", UsedPct: 100, SeenAt: hit, ResetsAt: reset}, // stored before migration 4: no provider, skipped
	}})
	got, _ := setupRun(t, true, false, "")
	want := "○ Claude · work     signed in; hit its usage limit at " + hit.Format("15:04") + ", resets at " + reset.Format("15:04") + "\n"
	if !strings.Contains(got, want) || !strings.Contains(got, "✓ Claude · default  signed in, in your usual ~/.claude\n") ||
		!strings.Contains(got, "✓ Codex · default   signed in, in your usual ~/.codex\n") {
		t.Fatalf("got:\n%s\nwant %q", got, want)
	}
}

// `tec-h setup < /dev/null` must not ask: /dev/null is a character device but not a terminal (frame c-notty).
func TestStdinIsTerminal(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if isTerminal(null) || isTerminal(strings.NewReader("y\n")) {
		t.Fatal("a non-terminal stdin reads as a terminal")
	}
}

// The active profile shows in --check only (plan §6 health), last line before the summary.
func TestSetupCheckProfile(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	fakeRunner(t, runnerFake{health: &own.ServeHealth{Store: own.Health{Version: 3}}})
	got, _ := setupRun(t, true, false, "")
	if !strings.Contains(got, "○ Profile           default; local models will use light\n\nReady.") {
		t.Fatalf("got:\n%s", got)
	}
	if err := accounts.SaveProfile("light"); err != nil {
		t.Fatal(err)
	}
	if got, _ = setupRun(t, true, false, ""); !strings.Contains(got, "○ Profile           light\n\nReady.") {
		t.Fatalf("got:\n%s", got)
	}
	if got, _ = setupRun(t, false, true, "n\nn\n"); strings.Contains(got, "Profile") {
		t.Fatalf("setup (not --check) printed the profile:\n%s", got)
	}
}

func TestSetupRunnerCheckAllWell(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	fakeRunner(t, runnerFake{health: &own.ServeHealth{UptimeSec: 2*3600 + 14*60, ActiveChats: 3,
		Store: own.Health{Version: 3, Rows: map[string]int64{"chats": 42, "messages": 1204}}}})
	got, _ := setupRun(t, true, false, "")
	if !strings.Contains(got, "✓ tec-h serve       running for 2 h 14 min, 3 chats active\n") ||
		!strings.Contains(got, "✓ Stalled runs      none\n✓ Unknown events    none\n") || strings.Contains(got, "Ended runs") {
		t.Fatalf("got:\n%s", got)
	}
}

// The fakes record every call as "<argv>|<home env>" in $FAKE_LOG. Status is "signed in" when <home>/.signed-in exists;
// login makes that file unless $FAKE_LOGIN_FAIL is set. They never read any other file.
const fakeClaude = `#!/bin/sh
echo "claude $*|${CLAUDE_CONFIG_DIR-unset}" >> "$FAKE_LOG"
d=${CLAUDE_CONFIG_DIR:-$HOME/.claude}
case "$1 $2" in
"auth status") [ -f "$d/.signed-in" ] && exit 0; exit 1;;
"auth login") [ -n "$FAKE_LOGIN_FAIL" ] && exit 1; mkdir -p "$d"; touch "$d/.signed-in"; exit 0;;
"--version ") echo "${FAKE_CLAUDE_VERSION:-2.1.346} (Claude Code)";;
*) exit 3;;
esac
`

const fakeCodex = `#!/bin/sh
echo "codex $*|${CODEX_HOME-unset}" >> "$FAKE_LOG"
d=${CODEX_HOME:-$HOME/.codex}
case "$1 $2" in
"login status") [ -f "$d/.signed-in" ] && exit 0; exit 1;;
"login ") [ -n "$FAKE_LOGIN_FAIL" ] && exit 1; mkdir -p "$d"; touch "$d/.signed-in"; exit 0;;
"--version ") echo "codex-cli ${FAKE_CODEX_VERSION:-0.177.1}";;
*) exit 3;;
esac
`

// fakeSSH answers per label: "ok" hosts run --version, "pw" asks for a password, "gone" has no tec-h.
const fakeSSH = `#!/bin/sh
echo "ssh $*" >> "$FAKE_LOG"
while [ "$1" != "--" ]; do shift; done
shift
[ "$3" = data ] && { req=$(cat); [ "$req" = '{"verb":"backends"}' ] || exit 9; }
case "$1:$3" in
ok*:data) echo '{"backends":["own","t3"],"version":"v0.1.0"}';;
ownonly:data) echo '{"backends":["own"],"version":"v0.1.0"}';;
t3only:data) echo '{"backends":["t3"],"version":"v0.1.0"}';;
nothing:data) echo '{"backends":[],"version":"v0.1.0"}';;
oldtech:data) echo '{"error":"unknown verb backends"}'; exit 1;;
mini:data) echo "sh: .local/bin/tec-h: not found" >&2; exit 127;;
mini:--version) echo "t3c v0.0.9 (abc) linux/amd64";;
esac
case "$1" in
ok*|ownonly|t3only|nothing|oldtech|mini) ;;
pw) echo "pw: Permission denied (publickey,password)." >&2; exit 255;;
gone) echo "sh: .local/bin/tec-h: not found" >&2; exit 127;;
*) echo "ssh: Could not resolve hostname $1: nodename nor servname provided, or not known" >&2; exit 255;;
esac
`

type fakeEnv struct {
	home, cfg, log string
}

// newFakeEnv gives a temp HOME and config folder and a PATH holding only the named fakes (plus /bin for sh).
func newFakeEnv(t *testing.T, bins ...string) fakeEnv {
	t.Helper()
	root := t.TempDir()
	e := fakeEnv{home: filepath.Join(root, "home"), cfg: filepath.Join(root, "home", ".config"), log: filepath.Join(root, "log")}
	bin := filepath.Join(root, "bin")
	os.MkdirAll(e.home, 0o700)
	os.MkdirAll(bin, 0o700)
	src := map[string]string{"claude": fakeClaude, "codex": fakeCodex, "ssh": fakeSSH}
	for _, b := range bins {
		body, ok := src[b]
		if !ok {
			body = "#!/bin/sh\necho \"" + b + " $*\" >> \"$FAKE_LOG\"\n"
		}
		if err := os.WriteFile(filepath.Join(bin, b), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", e.home)
	t.Setenv("XDG_CONFIG_HOME", e.cfg)
	t.Setenv("PATH", bin+":/bin:/usr/bin")
	t.Setenv("FAKE_LOG", e.log)
	for _, k := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "TMUX", "TMUX_PANE", "TERM_PROGRAM", "SSH_CONNECTION", "SSH_TTY", "TEC_H_REMOTE_BIN", "T3C_REMOTE_BIN", "FAKE_LOGIN_FAIL", "SHELL"} {
		t.Setenv(k, "")
	}
	return e
}

func (e fakeEnv) signIn(t *testing.T, dir string) {
	t.Helper()
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, ".signed-in"), nil, 0o600)
}

func (e fakeEnv) calls() []string {
	b, _ := os.ReadFile(e.log)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// setupRun runs setup with answers typed one byte at a time and echoed into the output, as a terminal shows them.
func setupRun(t *testing.T, check, interactive bool, answers string) (string, int) {
	t.Helper()
	if !stubbed {
		fakeRunner(t, runnerFake{})
	}
	var out bytes.Buffer
	in := io.TeeReader(iotest.OneByteReader(strings.NewReader(answers)), &out)
	code := runSetup(setupOpts{version: "v0.1.0", check: check, interactive: interactive, machine: "this Mac"}, in, &out)
	return out.String(), code
}

func TestSetupNoProvider(t *testing.T) {
	newFakeEnv(t)
	got, code := setupRun(t, false, true, "")
	want := `tec-h setup checks what tec-h needs on this Mac. Run it again any time.
Each question shows its default in capitals. Answer n to skip that step.

○ Mode            standalone: no T3 on this Mac, so tec-h runs chats itself
○ Terminal        Terminal: chats open in new Terminal windows
  For splits and tabs beside tec-h, run tec-h in Ghostty, or inside tmux:
  tmux new -A -s tec-h tec-h
✕ Claude          claude is not on your PATH
  Install Claude Code with curl -fsSL https://claude.ai/install.sh | bash
✕ Codex           codex is not on your PATH
  Install Codex with npm install -g @openai/codex
○ Other machines  wait for Claude Code or Codex

Not ready: tec-h needs Claude Code or Codex. Install one, then run tec-h setup
again.
`
	if !strings.HasPrefix(got, want[:strings.Index(want, "○ Terminal")]) || !strings.Contains(got, want[strings.Index(want, "✕ Claude"):]) {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if code != 1 {
		t.Fatalf("exit %d; want 1", code)
	}
}

// `setup --check` and no-tty runs must still say how to get a provider when none is on PATH.
func TestSetupCheckNoProviderInstall(t *testing.T) {
	newFakeEnv(t)
	got, _ := setupRun(t, true, false, "")
	for _, p := range providers {
		if want := strings.ReplaceAll(p.install, "`", ""); !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
}

func TestSetupDefaultSignedInNoQuestionsAnswered(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	got, code := setupRun(t, false, true, "n\nn\nn\n")
	for _, want := range []string{
		"○ Context saver     skill not installed in ~/.claude\n",
		"✓ Claude · default  signed in, in your usual ~/.claude\n",
		"  How tec-h runs Claude: it starts the claude program you installed, unchanged\n  and signed in as you, the way T3 Code does.",
		"  https://code.claude.com/docs/en/agent-sdk/overview\n",
		"  loads nothing beyond Claude itself: ~0 tokens\n",
		"  Add another Claude account, with its own sign-in? [y/N] n\n",
		"○ Codex             not installed\n  Install Codex with npm install -g @openai/codex\n",
		"  tec-h only reports what each account loads. Change it in Claude's or Codex's\n  own settings.\n",
		"○ Other machines    none yet\n  tec-h reaches other machines with ssh. Add one? [y/N] n\n",
		"\nReady. Run tec-h to start.\nIf something goes wrong later, tec-h setup --check shows what tec-h sees.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if code != 0 {
		t.Fatalf("exit %d; want 0", code)
	}
	a, _ := accounts.Load()
	if !slices.Equal(a, []accounts.Account{{Label: "default", Provider: "claude"}}) {
		t.Fatalf("accounts = %v; want the default Claude account saved", a)
	}
}

func TestSetupAddAccountLoginEnv(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	got, code := setupRun(t, false, true, "y\ndefault\n-work\nwork\nn\n")
	dir := filepath.Join(e.cfg, "tec-h", "accounts", "work")
	for _, want := range []string{
		"  Name it: default\n  There is already an account named default. Pick another name.\n",
		"  Name it: -work\n  That name can't be used. Use letters, digits, \".\", \"-\" and \"_\", starting with\n  a letter or digit.\n",
		"  Claude's own sign-in runs now, in ~/.config/tec-h/accounts/work. It may open\n  your browser. tec-h never sees your password or token.\n",
		"✓ Claude · work     signed in\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !slices.Contains(e.calls(), "claude auth login|"+dir) {
		t.Fatalf("login not run with CLAUDE_CONFIG_DIR=%s: %v", dir, e.calls())
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("account folder: %v %v; want 0700", fi, err)
	}
	a, _ := accounts.Load()
	if !slices.Contains(a, accounts.Account{Label: "work", Provider: "claude", Dir: dir}) {
		t.Fatalf("accounts = %v", a)
	}
}

// The default account's failed login, with CLAUDE_CONFIG_DIR exported elsewhere: the fix names ~/.claude.
func TestSetupDefaultLoginStoppedEnv(t *testing.T) {
	e := newFakeEnv(t, "claude")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(e.home, ".claude-max"))
	t.Setenv("FAKE_LOGIN_FAIL", "1")
	got, _ := setupRun(t, false, true, "y\nn\nn\n")
	if !strings.Contains(got, "  CLAUDE_CONFIG_DIR=\"$HOME/.claude\" claude auth login\n") {
		t.Fatalf("got:\n%s", got)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "") // nothing exported: the plain command
	if got, _ := setupRun(t, false, true, "y\nn\nn\n"); !strings.Contains(got, "\n  claude auth login\n") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestSetupLoginStopped(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	t.Setenv("FAKE_LOGIN_FAIL", "1")
	got, code := setupRun(t, false, true, "y\nwork\nn\n")
	for _, want := range []string{
		"✕ Claude · work     not signed in: claude auth login stopped (exit code 1)\n" +
			"  The folder is kept. Run tec-h setup again, or sign in there yourself:\n" +
			"  CLAUDE_CONFIG_DIR=\"$HOME/.config/tec-h/accounts/work\" claude auth login\n",
		"Ready. Run tec-h to start.\n1 account is not signed in; tec-h does not offer it in new chats until it is.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(e.cfg, "tec-h", "accounts", "work")); err != nil {
		t.Fatal("the folder is not kept")
	}
}

func TestSetupSignedOutAccountSignsInAgain(t *testing.T) {
	e := newFakeEnv(t, "codex")
	dir := filepath.Join(e.cfg, "tec-h", "accounts", "team")
	if err := accounts.Save([]accounts.Account{{Label: "team", Provider: "codex", Dir: dir}}); err != nil {
		t.Fatal(err)
	}
	got, _ := setupRun(t, false, true, "n\ny\nn\nn\n")
	if !strings.Contains(got, "◆ Codex · team     not signed in\n  Sign in again? [Y/n] y\n✓ Codex · team     signed in\n") {
		t.Fatalf("got:\n%s", got)
	}
	if !slices.Contains(e.calls(), "codex login|"+dir) {
		t.Fatalf("calls %v", e.calls())
	}
}

// Re-running setup with every question answered no changes nothing on disk.
func TestSetupRerunChangesNothing(t *testing.T) {
	e := newFakeEnv(t, "claude", "codex", "ssh")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	setupRun(t, false, true, "n\nn\nn\n")
	snap := func() map[string]string {
		m := map[string]string{}
		filepath.Walk(e.cfg, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				b, _ := os.ReadFile(p)
				m[p] = fi.Mode().String() + string(b)
			}
			return nil
		})
		return m
	}
	before := snap()
	setupRun(t, false, true, "n\nn\nn\nn\n")
	if after := snap(); !maps(before, after) {
		t.Fatalf("second run changed files: %v -> %v", before, after)
	}
}

func maps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestSetupNoTerminal(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	got, code := setupRun(t, false, false, "")
	want := "No terminal to ask in, so setup only checks and changes nothing.\nTo add an account or a machine, run tec-h setup in a terminal.\n\n"
	if !strings.HasPrefix(got, want) {
		t.Fatalf("got:\n%s", got)
	}
	for _, bad := range []string{"?", "How tec-h runs Claude", "loads ", "If something goes wrong later"} {
		if strings.Contains(got, bad) {
			t.Errorf("no-terminal output has %q:\n%s", bad, got)
		}
	}
	if !strings.Contains(got, "○ Codex             codex is not on your PATH; Codex chats are off\n") {
		t.Errorf("got:\n%s", got)
	}
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(e.cfg, "tec-h")); err == nil {
		t.Fatal("no-terminal run wrote the config folder")
	}
	for _, c := range e.calls() {
		if strings.Contains(c, "login|") && !strings.Contains(c, "status") {
			t.Fatalf("no-terminal run started a login: %v", e.calls())
		}
	}
}

func TestSetupCheckHeading(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	got, code := setupRun(t, true, true, "")
	if !strings.HasPrefix(got, "tec-h v0.1.0 on this Mac, standalone\n\n○ Terminal") {
		t.Fatalf("got:\n%s", got)
	}
	if strings.Contains(got, "?") || !strings.HasSuffix(got, "\nReady. Run tec-h to start.\n") {
		t.Fatalf("--check asked or added hints:\n%s", got)
	}
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestSetupCodexUnsupported(t *testing.T) {
	e := newFakeEnv(t, "claude", "codex")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	e.signIn(t, filepath.Join(e.home, ".codex"))
	t.Setenv("FAKE_CODEX_VERSION", "0.180.0")
	got, code := setupRun(t, true, false, "")
	want := "✕ Codex · default   codex 0.180.0 is not supported yet, so Codex chats are off\n  Run tec-h update. If it says up to date, a newer tec-h is not out yet.\n"
	if !strings.Contains(got, want) || !strings.HasSuffix(got, "Not ready: Codex chats are off. Claude chats still run.\nFix the ✕ line above, then run tec-h setup --check again.\n") {
		t.Fatalf("got:\n%s", got)
	}
	if code != 1 {
		t.Fatalf("exit %d; want 1", code)
	}
}

func TestSetupMachines(t *testing.T) {
	newFakeEnv(t, "claude", "ssh")
	e := fakeEnv{home: os.Getenv("HOME")}
	e.signIn(t, filepath.Join(e.home, ".claude"))
	got, _ := setupRun(t, false, true, "n\nn\ny\n-oProxyCommand=x\nok-server\ny\nstudio\ny\npw\ny\ngone\nn\n")
	for _, want := range []string{
		"  Its ssh name, as you would type it after ssh: -oProxyCommand=x\n  That name can't be used.",
		"✓ ssh ok-server     reachable, tec-h v0.1.0: its own chats and T3's\n  Add another? [y/N] y\n",
		"✕ ssh studio        unreachable\n  ssh: Could not resolve hostname studio: nodename nor servname provided, or not\n  known\n  Add a Host studio entry to ~/.ssh/config that logs in with a key, then run\n  tec-h setup again. studio is saved and shows as unreachable until then.\n",
		"✕ ssh pw            asks for a password\n  pw: Permission denied (publickey,password).\n  tec-h cannot type a password. Copy your key there with ssh-copy-id pw, then\n  run tec-h setup again.\n",
		"✕ ssh gone          reachable, but tec-h is not installed there\n  Install tec-h on gone with the same command, or set TEC_H_REMOTE_BIN on this\n  machine to where tec-h is on gone. Then run tec-h setup again.\n",
		"Ready. Run tec-h to start.\n3 machines need the fix above. Until then tec-h shows them as unreachable.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	m, _ := accounts.LoadMachines()
	if !slices.Equal(m, []string{"ok-server", "studio", "pw", "gone"}) {
		t.Fatalf("machines = %v", m)
	}
}

func TestSetupRemoveMachine(t *testing.T) {
	e := newFakeEnv(t, "claude", "ssh")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	accounts.SaveMachines([]string{"ok-server", "studio"})
	got, _ := setupRun(t, false, true, "n\nn\nmaybe\nr\nnope\nstudio\n")
	if !strings.Contains(got, "  Add or remove a machine? [a/r/N] maybe\n  Answer a, r or n.\n  Add or remove a machine? [a/r/N] r\n"+
		"  Which one: nope\n  nope is not a saved machine.\n  Which one: studio\n  studio removed.\n") {
		t.Fatalf("got:\n%s", got)
	}
	if m, _ := accounts.LoadMachines(); !slices.Equal(m, []string{"ok-server"}) {
		t.Fatalf("machines = %v", m)
	}
}

// Step 4 reads only the allowlist: credential files are never opened, and no secret value reaches the output.
func TestSetupLoadLineAllowlist(t *testing.T) {
	e := newFakeEnv(t, "claude", "codex")
	ch, cx := filepath.Join(e.home, ".claude"), filepath.Join(e.home, ".codex")
	e.signIn(t, ch)
	e.signIn(t, cx)
	for _, p := range []string{filepath.Join(ch, ".credentials.json"), filepath.Join(cx, "auth.json")} {
		os.WriteFile(p, []byte(`{"token":"sk-ant-secret"}`), 0o000)
	}
	os.MkdirAll(filepath.Join(ch, "skills", "a"), 0o700)
	os.WriteFile(filepath.Join(ch, "skills", "a", "SKILL.md"), []byte("---\nname: a\ndescription: "+strings.Repeat("x", 3990)+"\n---\nbody\n"), 0o600)
	os.MkdirAll(filepath.Join(ch, "plugins"), 0o700)
	os.WriteFile(filepath.Join(ch, "plugins", "installed_plugins.json"), []byte(`{"version":2,"plugins":{"p@m":[],"q@m":[]}}`), 0o600)
	os.WriteFile(filepath.Join(ch, "settings.json"), []byte(`{"mcpServers":{"github":{"env":{"API_KEY":"sk-test-0000"},"headers":{"Authorization":"Bearer hdr-secret"}}}}`), 0o600)
	os.WriteFile(filepath.Join(e.home, ".claude.json"), []byte(`{"mcpServers":{"linear":{"args":["--token","arg-secret"]}}}`), 0o600)
	os.WriteFile(filepath.Join(cx, "config.toml"), []byte("model = \"x\"\n[mcp_servers.github]\ncommand = \"gh\"\n[mcp_servers.github.env]\nTOKEN = \"toml-secret\"\n[mcp_servers.\"lin-ear\"]\n"), 0o600)
	op := recordOpens(t)
	got, _ := setupRun(t, false, true, "n\nn\nn\n")
	opened := *op
	for _, want := range []string{
		"  loads 1 skill, 2 plugins, 2 MCP servers (github, linear): ~1k tokens at the\n  start of each chat\n",
		"  loads 2 MCP servers (github, lin-ear): ~1k tokens at the start of each chat\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, s := range []string{"sk-test-0000", "hdr-secret", "arg-secret", "toml-secret", "sk-ant-secret", "API_KEY", "Authorization"} {
		if strings.Contains(got, s) {
			t.Errorf("output leaks %q", s)
		}
	}
	for _, p := range opened {
		if strings.HasSuffix(p, ".credentials.json") || strings.HasSuffix(p, "auth.json") {
			t.Errorf("opened %s", p)
		}
	}
	if len(opened) == 0 {
		t.Fatal("the recorder saw no reads")
	}
}

// recordOpens replaces control.OpenFile with one that records every path it is asked for.
func recordOpens(t *testing.T) *[]string {
	t.Helper()
	var opened []string
	old := control.OpenFile
	t.Cleanup(func() { control.OpenFile = old })
	control.OpenFile = func(p string, flag int) (*os.File, error) { opened = append(opened, p); return old(p, flag) }
	return &opened
}

// Every refused name exists in home, so only AllowOpen's own check can stop it (a loosened allowlist fails here).
func TestAllowOpenRefuses(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	for _, p := range []string{"x", "home/.credentials.json", "home/auth.json", "home/SKILL.md", "home/plugins/f", "home/skills/a/b/SKILL.md", "home/etc/passwd"} {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o700)
		os.WriteFile(filepath.Join(root, p), []byte("secret"), 0o600)
	}
	opened := recordOpens(t)
	for _, rel := range []string{"../x", "skills/../.credentials.json", "skills/../SKILL.md", ".credentials.json", "auth.json",
		"skills/a/../../auth.json", "/etc/passwd", "plugins", "skills/a/b/SKILL.md", "./settings.json"} {
		if f, err := control.AllowOpen(home, rel); err == nil {
			f.Close()
			t.Errorf("AllowOpen(%q) allowed", rel)
		}
	}
	if len(*opened) != 0 {
		t.Fatalf("refused names reached open: %v", *opened)
	}
}

// A link or a pipe at an allowed name is refused: a link could point at a credential file, a pipe would hang setup.
func TestAllowOpenRefusesLinkAndPipe(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, ".credentials.json"), []byte("secret"), 0o600)
	os.MkdirAll(filepath.Join(home, "skills", "x"), 0o700)
	os.Symlink("../../.credentials.json", filepath.Join(home, "skills", "x", "SKILL.md"))
	if err := syscall.Mkfifo(filepath.Join(home, "settings.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, rel := range []string{"skills/x/SKILL.md", "settings.json"} {
			if b, err := control.ReadAllowed(home, rel); err == nil {
				t.Errorf("ReadAllowed(%q) = %q; want refused", rel, b)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ReadAllowed hung on a pipe")
	}
}

// No exec of claude setup-token, ever: every argv the fakes saw is on the short list.
func TestSetupArgvOnlyKnownCommands(t *testing.T) {
	e := newFakeEnv(t, "claude", "codex")
	setupRun(t, false, true, "y\ny\nwork\ny\ny\nteam\nn\n")
	if !slices.Contains(e.calls(), "codex login|"+filepath.Join(e.cfg, "tec-h", "accounts", "team")) {
		t.Fatalf("calls %v", e.calls())
	}
	ok := regexp.MustCompile(`^(claude (auth status|auth login|--version)|codex (login status|login|--version))\|`)
	for _, c := range e.calls() {
		if c != "" && !ok.MatchString(c) {
			t.Errorf("unexpected call %q", c)
		}
	}
}

func fakeT3(t *testing.T, info t3Info) {
	t.Helper()
	old := loadT3
	t.Cleanup(func() { loadT3 = old })
	loadT3 = func(context.Context, string, []t3Instance) t3Info { return info }
}

// T3 machine names that data would skip (bad label, "local") never reach ssh.
func TestSetupT3BadMachineLabels(t *testing.T) {
	e := newFakeEnv(t, "claude", "ssh")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	fakeT3(t, t3Info{found: true, signedIn: true, version: "v0.1.11", machines: []string{"bad label;x", "local", "-oProxyCommand=x", "ok-server"}})
	got, _ := setupRun(t, true, false, "")
	for _, c := range e.calls() {
		if strings.HasPrefix(c, "ssh ") && !strings.Contains(c, "-- ok-server ") {
			t.Errorf("ssh called with %q", c)
		}
	}
	if !strings.Contains(got, "✓ ssh ok-server") || strings.Contains(got, "machines need") {
		t.Fatalf("got:\n%s", got)
	}
}

// Each T3 seed is shown, checked and offered sign-in once, and only for a provider on PATH.
func TestSetupT3SeedsOnce(t *testing.T) {
	e := newFakeEnv(t, "claude", "codex")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	e.signIn(t, filepath.Join(e.home, ".codex"))
	cl, cx := filepath.Join(e.home, ".claude-team"), filepath.Join(e.home, ".codex-team")
	e.signIn(t, cl) // the Codex seed is signed out: its "Sign in again?" must come once
	os.MkdirAll(filepath.Join(e.home, ".t3", "userdata"), 0o700)
	os.WriteFile(filepath.Join(e.home, ".t3", "userdata", "settings.json"), []byte(`{"providerInstances":{`+
		`"claudeTeam":{"driver":"claudeAgent","config":{"homePath":"`+cl+`"}},"codexTeam":{"driver":"codex","config":{"homePath":"`+cx+`"}}}}`), 0o600)
	fakeT3(t, t3Info{found: true, signedIn: true, version: "v0.1.11"})
	got, _ := setupRun(t, false, true, "n\ny\nn\nn\nn\n")
	for line, n := range map[string]int{"Claude · claudeTeam": 1, "Codex · codexTeam": 1, "Sign in again?": 1} {
		if c := strings.Count(got, line); c != n {
			t.Errorf("%q printed %d times; want %d:\n%s", line, c, n, got)
		}
	}
	n := 0
	for _, c := range e.calls() {
		if c == "codex login status|"+cx {
			n++
		}
	}
	if n != 1 {
		t.Errorf("codex login status on the seed ran %d times; want 1: %v", n, e.calls())
	}
}

func TestSetupT3SeedProviderMissing(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	cx := filepath.Join(e.home, ".codex-team")
	os.MkdirAll(filepath.Join(e.home, ".t3", "userdata"), 0o700)
	os.WriteFile(filepath.Join(e.home, ".t3", "userdata", "settings.json"),
		[]byte(`{"providerInstances":{"codexTeam":{"driver":"codex","config":{"homePath":"`+cx+`"}}}}`), 0o600)
	fakeT3(t, t3Info{found: true, signedIn: true, version: "v0.1.11"})
	got, _ := setupRun(t, false, true, "n\nn\nn\n")
	if strings.Contains(got, "codexTeam") || strings.Contains(got, "not signed in") {
		t.Fatalf("a Codex seed was offered with no codex installed:\n%s", got)
	}
	if !strings.Contains(got, "✓ Claude · default  signed in") { // the hidden seed does not widen the column
		t.Fatalf("label column widened by a hidden seed:\n%s", got)
	}
}

// A T3 seed whose label matches a saved account in any case is not offered (Save would refuse it).
func TestSetupT3SeedLabelAnyCase(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	work, seed := filepath.Join(e.cfg, "tec-h", "accounts", "work"), filepath.Join(e.home, ".claude-work")
	e.signIn(t, work)
	e.signIn(t, seed)
	accounts.Save([]accounts.Account{{Label: "work", Provider: "claude", Dir: work}})
	os.MkdirAll(filepath.Join(e.home, ".t3", "userdata"), 0o700)
	os.WriteFile(filepath.Join(e.home, ".t3", "userdata", "settings.json"),
		[]byte(`{"providerInstances":{"Work":{"driver":"claudeAgent","config":{"homePath":"`+seed+`"}}}}`), 0o600)
	fakeT3(t, t3Info{found: true, signedIn: true, version: "v0.1.11"})
	got, _ := setupRun(t, false, true, "n\ny\nn\nn\n") // the y would accept the offer if it came
	if strings.Contains(got, "T3 keeps") || strings.Contains(got, "Claude · Work") || strings.Contains(got, "could not save") {
		t.Fatalf("seed Work offered next to saved work:\n%s", got)
	}
}

// A TEC_H_REMOTE_BIN that data would refuse never goes on the ssh command line.
func TestSetupBadRemoteBin(t *testing.T) {
	e := newFakeEnv(t, "claude", "ssh")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	accounts.SaveMachines([]string{"ok-server"})
	t.Setenv("TEC_H_REMOTE_BIN", "x; touch pwned")
	got, _ := setupRun(t, true, false, "")
	for _, c := range e.calls() {
		if strings.HasPrefix(c, "ssh ") {
			t.Errorf("ssh called with %q", c)
		}
	}
	if !strings.Contains(got, "✕ ssh ok-server     skipped: bad TEC_H_REMOTE_BIN\n  Set TEC_H_REMOTE_BIN to a plain path") {
		t.Fatalf("got:\n%s", got)
	}
}

// A store at this tec-h's version reads as found, also when no temp store can be made to compare with.
func TestStoreOnDiskCurrent(t *testing.T) {
	dir := t.TempDir()
	st, err := own.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := st.Health(context.Background())
	st.Close()
	for _, tmp := range []string{os.TempDir(), filepath.Join(dir, "missing")} {
		t.Setenv("TMPDIR", tmp)
		h, isNew, err := storeOnDisk(context.Background(), dir)
		if err != nil || isNew || h.Version != want.Version || want.Version == 0 {
			t.Fatalf("TMPDIR %s: storeOnDisk = %+v, %v, %v; want version %d as found", tmp, h, isNew, err, want.Version)
		}
	}
}

// A store from a newer tec-h is ✕ in --check, as serve would refuse it.
func TestSetupStoreNewer(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	dir := t.TempDir()
	st, err := own.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	db, _ := sql.Open("sqlite", filepath.Join(dir, "state.sqlite"))
	db.Exec(`PRAGMA user_version = 99`)
	db.Close()
	fakeRunner(t, runnerFake{})
	runnerStore = func(ctx context.Context) (own.Health, bool, error) { return storeOnDisk(ctx, dir) }
	got, code := setupRun(t, true, false, "")
	if !regexp.MustCompile(`✕ Chat store +schema version 99 is newer than this tec-h \(\d+\)\n  Run tec-h update, then tec-h setup --check again\.\n`).MatchString(got) ||
		!strings.HasSuffix(got, "\nNot ready: the chat store is from a newer tec-h, so no chat runs on this Mac.\nFix the ✕ line above, then run tec-h setup --check again.\n") || code != 1 {
		t.Fatalf("exit %d, got:\n%s", code, got)
	}
}

func TestSetupLabelTakenAnyCase(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	work := filepath.Join(e.cfg, "tec-h", "accounts", "work")
	e.signIn(t, work)
	accounts.Save([]accounts.Account{{Label: "work", Provider: "claude", Dir: work}})
	got, _ := setupRun(t, false, true, "y\nWork\nDEFAULT\n\nn\n")
	for _, l := range []string{"Work", "DEFAULT"} {
		if !strings.Contains(got, "There is already an account named "+l+". Pick another name.") {
			t.Errorf("%s not refused:\n%s", l, got)
		}
	}
}

func TestSetupClaudeVersionLine(t *testing.T) {
	for v, want := range map[string]string{
		"2.0.0":   "◆ claude            2.0.0 is older than tec-h has tested (from 2.1.346). Chats\n                    still run; if one acts oddly, update Claude Code.\n",
		"2.2.1":   "◆ claude            2.2.1 is newer than tec-h has tested (below 2.2.0). Chats\n                    still run; if one acts oddly, run tec-h update.\n",
		"2.1.400": "✓ claude            2.1.400, tested with tec-h\n",
	} {
		e := newFakeEnv(t, "claude")
		e.signIn(t, filepath.Join(e.home, ".claude"))
		t.Setenv("FAKE_CLAUDE_VERSION", v)
		if got, _ := setupRun(t, true, false, ""); !strings.Contains(got, want) {
			t.Errorf("%s: missing %q in:\n%s", v, want, got)
		}
	}
}

// With CLAUDE_CONFIG_DIR exported, the default account is that folder: the line names it and the load line reads it.
// default is ~/.claude even when the shell exports CLAUDE_CONFIG_DIR (serve drops it for default, DECISION
// R3.Q.F2 #3): setup checks and reads ~/.claude and adds one muted line about the exported folder.
func TestSetupDefaultHomeIgnoresEnv(t *testing.T) {
	e := newFakeEnv(t, "claude")
	max := filepath.Join(e.home, ".claude-max")
	e.signIn(t, max)
	e.signIn(t, filepath.Join(e.home, ".claude"))
	os.WriteFile(filepath.Join(max, ".claude.json"), []byte(`{"mcpServers":{"linear":{}}}`), 0o600)
	t.Setenv("CLAUDE_CONFIG_DIR", max)
	got, _ := setupRun(t, false, true, "n\nn\n")
	note := "  Your shell sets CLAUDE_CONFIG_DIR to another folder; tec-h uses ~/.claude for\n  the default account.\n"
	want := "✓ Claude · default  signed in, in your usual ~/.claude\n" + note
	if !strings.Contains(got, want) || strings.Contains(got, "linear") {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if !slices.Contains(e.calls(), "claude auth status|unset") {
		t.Fatalf("auth status ran with CLAUDE_CONFIG_DIR set: %v", e.calls())
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(e.home, ".claude")) // the usual folder itself: no note
	if got, _ := setupRun(t, true, false, ""); strings.Contains(got, "Your shell sets") {
		t.Fatalf("note for the usual folder:\n%s", got)
	}

	// signed out: the note comes under the first line, once, whether the answer is n or y
	t.Setenv("CLAUDE_CONFIG_DIR", max)
	os.Remove(filepath.Join(e.home, ".claude", ".signed-in"))
	got, _ = setupRun(t, false, true, "n\nn\n")
	if !strings.Contains(got, "◆ Claude · default  not signed in\n"+note+"  Sign in again? [Y/n] n\n") {
		t.Fatalf("n: got:\n%s", got)
	}
	got, _ = setupRun(t, false, true, "y\nn\nn\n")
	if strings.Count(got, "Your shell sets") != 1 || !strings.Contains(got, "✓ Claude · default  signed in") {
		t.Fatalf("y: got:\n%s", got)
	}
}

func TestSetupStalledManyOpenOne(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	fakeRunner(t, runnerFake{health: &own.ServeHealth{StalledRuns: 2},
		stalled: []stalledRun{{title: "a", project: "p", quiet: 10 * time.Minute}, {title: "b", project: "p", quiet: 11 * time.Minute}}})
	got, _ := setupRun(t, true, false, "")
	if !strings.Contains(got, "(p), b (p). Open\n                    one to stop it, or leave it.\n") {
		t.Fatalf("got:\n%s", got)
	}
}

// --check reads the chat store as it is: no migration, no write.
func TestStoreOnDiskReadOnly(t *testing.T) {
	dir := t.TempDir()
	st, err := own.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	db, _ := sql.Open("sqlite", filepath.Join(dir, "state.sqlite"))
	db.Exec(`PRAGMA user_version = 1`)
	db.Close()
	h, isNew, err := storeOnDisk(context.Background(), dir)
	if err != nil || isNew || h.Version != 1 {
		t.Fatalf("storeOnDisk = %+v, %v, %v; want version 1 as found", h, isNew, err)
	}
	db, _ = sql.Open("sqlite", filepath.Join(dir, "state.sqlite"))
	defer db.Close()
	var v int
	db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != 1 {
		t.Fatalf("user_version after storeOnDisk = %d; want 1 (migrated)", v)
	}
}

// QA R3 r3 #1: version probes run without CLAUDE_CONFIG_DIR/CODEX_HOME, as the auth probes (codex writes into its home).
func TestCliOutputDropsHomes(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\necho \"c=$CLAUDE_CONFIG_DIR x=$CODEX_HOME k=$KEEP_ME\"\n"), 0o700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CLAUDE_CONFIG_DIR", "/sentinel/claude")
	t.Setenv("CODEX_HOME", "/sentinel/codex")
	t.Setenv("KEEP_ME", "1")
	out, err := cliOutput(context.Background(), "codex", "--version")
	if got := strings.TrimSpace(string(out)); err != nil || got != "c= x= k=1" {
		t.Fatalf("%q %v", got, err)
	}
}

// A CLI that hangs on --version stops at the limit; setup still finishes.
func TestSetupHungVersion(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	bin := filepath.Join(filepath.Dir(e.log), "bin")
	os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nsleep 30\n"), 0o700)
	os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n[ \"$1\" = --version ] && sleep 30\nexit 0\n"), 0o700)
	old := cliTimeout
	cliTimeout = 300 * time.Millisecond
	t.Cleanup(func() { cliTimeout = old })
	start := time.Now()
	setupRun(t, true, false, "")
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("setup took %v with hung CLIs", d)
	}
}

// What each machine can run, from its tec-h's `backends` answer (frame c-machines).
func TestSetupMachineBackends(t *testing.T) {
	e := newFakeEnv(t, "claude", "ssh")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	accounts.SaveMachines([]string{"ok-a", "ownonly", "t3only", "mini", "nothing", "oldtech", "studio"})
	got, code := setupRun(t, true, false, "")
	want := "✓ ssh ok-a          reachable, tec-h v0.1.0: its own chats and T3's\n" +
		"✓ ssh ownonly       reachable, tec-h v0.1.0: its own chats; no T3 there\n" +
		"○ ssh t3only        reachable, tec-h v0.1.0: T3's chats only; its runner can't\n" +
		"                    start there\n" +
		"  Run ssh t3only tec-h setup --check to see why.\n" +
		"◆ ssh mini          reachable, t3c v0.0.9 is older: T3's chats only\n" +
		"  Install tec-h there with the same command to run chats on mini without T3.\n" +
		"✕ ssh nothing       reachable, but nothing there can run chats: no T3, and\n" +
		"                    tec-h's runner can't start\n" +
		"  Run ssh nothing tec-h setup --check to see why.\n" +
		"◆ ssh oldtech       reachable, its tec-h is older: T3's chats only\n" +
		"  Install tec-h there with the same command to run chats on oldtech without T3.\n"
	sum := "\n4 machines need the fix above; tec-h shows what each can run.\n" + // mixed: both lines (DECISION :338)
		"1 machine needs the fix above. Until then tec-h shows it as unreachable.\n"
	if !strings.Contains(got, want) || !strings.Contains(got, sum) || code != 0 {
		t.Fatalf("exit %d, got:\n%s\nwant:\n%s%s", code, got, want, sum)
	}
	for _, c := range e.calls() { // the request goes on stdin: the remote command line is only bin and verb
		if strings.HasPrefix(c, "ssh ") && !strings.HasSuffix(c, " .local/bin/tec-h data") && !strings.HasSuffix(c, " .local/bin/t3c --version") {
			t.Errorf("ssh argv %q", c)
		}
	}
}

// A refused yes/no answer gets an error line; ctrl-D ends the line and no question is asked after it.
func TestSetupAnswerRefusedAndEOF(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	got, _ := setupRun(t, false, true, "maybe\nn") // "n" then end of input, no newline
	if !strings.Contains(got, "[y/N] maybe\n  Answer y or n.\n  Add another Claude account, with its own sign-in? [y/N] n\n") {
		t.Fatalf("got:\n%s", got)
	}
	if strings.Count(got, "? [") != 2 {
		t.Fatalf("a question was asked after the input ended:\n%s", got)
	}
}

func TestWrapWordsBracketBeforeCommand(t *testing.T) {
	got := strings.ReplaceAll(strings.Join(wrapWords("install tmux (`sudo dnf install tmux` or `x`), then `y`.", 80, 80), "|"), "\x00", "")
	if want := "install tmux (sudo dnf install tmux or x), then y."; got != want {
		t.Fatalf("got %q; want %q", got, want)
	}
	// Å is C3 85: its last byte must not read as a space (U+0085), so the command is glued to it
	if got := strings.Join(wrapWords("Å`x` Å `y`", 80, 80), "|"); got != "Å\x00x\x00 Å \x00y\x00" {
		t.Fatalf("got %q", got)
	}
}

// serve's profile error (light: a Codex start that failed) is one ◆ line; the rest of that map stays hidden.
func TestSetupProfileError(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	fakeRunner(t, runnerFake{health: &own.ServeHealth{Extras: map[string]any{"profile": map[string]any{"name": "light",
		"error": "work: Codex can't start under light: an MCP server changed; restart tec-h serve"},
		"queue": map[string]any{"error": "not a profile error"}}}}) // sorts after "profile"; only serve's profile extra is the Profile row
	want := "◆ Profile           work: Codex can't start under light: an MCP server changed;\n                    restart tec-h serve\n"
	for _, check := range []bool{true, false} { // --check and plain setup (it is "not clean")
		got, _ := setupRun(t, check, false, "")
		if !strings.Contains(got, want) || strings.Contains(got, "map[") || strings.Count(got, "Profile ") != 1 || strings.Contains(got, "not a profile error") {
			t.Fatalf("check=%v got:\n%s\nwant:\n%s", check, got, want)
		}
	}
}

// serve's control extras (R2 alarms) reach setup --check as lines, never dropped or printed raw.
func TestSetupControlLines(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	var h own.ServeHealth
	if err := json.Unmarshal([]byte(`{"extras":{"control":{"fallback_check":"Ready: 2 steps can run.",
		"stuck":["chat-1"],"guard_not_active":["chat-2","chat-3"],"changed_outside":["`+e.home+`/.config/tec-h/fallback.json changed outside tec-h"],
		"root_changed":["chat-4"],"hook_p95_ms":4}}}`), &h); err != nil {
		t.Fatal(err)
	}
	// serve's check is stale (Ready); setup shows the fresh one. Chats the store knows show by title.
	fakeRunner(t, runnerFake{health: &h, check: "Not ready: 1 step can't run.",
		titles: map[string]string{"chat-2": "Fix login (web)", "chat-4": "Docs (site)"}})
	got, _ := setupRun(t, true, false, "")
	for _, want := range []string{
		"◆ Fallback          Not ready: 1 step can't run.\n",
		"◆ Fallback stuck    1 chat: chat-1\n  Run tec-h fallback check to see which step can't run.\n",
		"◆ Not active        2 chats had a tool run with no rules check: Fix login (web),\n                    chat-3\n",
		"◆ Changed outside   fallback.json; Fallback is off until you confirm it in tec-h\n",
		"✓ Guard rules       hook p95 4 ms\n",
		"◆ Rules root        changed for 1 chat: Docs (site)\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "map[") || strings.Contains(got, "control") {
		t.Errorf("raw control extra:\n%s", got)
	}
	h.Extras["control"].(map[string]any)["hook_p95_ms"] = 250.0 // over 200 ms: a warning
	if got, _ := setupRun(t, true, false, ""); !strings.Contains(got, "◆ Guard rules       hook p95 250 ms\n") {
		t.Errorf("slow hook:\n%s", got)
	}
	fakeRunner(t, runnerFake{health: &h, ready: true, check: "Ready: 2 steps can run."})
	if got, _ := setupRun(t, true, false, ""); !strings.Contains(got, "✓ Fallback          Ready: 2 steps can run.\n") {
		t.Errorf("fresh ready check:\n%s", got)
	}
	fakeRunner(t, runnerFake{health: &h, ready: true, check: "Ready: 2 steps can run.", checkErr: errors.New("bad fallback.json")})
	if got, _ := setupRun(t, true, false, ""); !strings.Contains(got, "◆ Fallback          fallback check failed: bad fallback.json\n") {
		t.Errorf("failed check:\n%s", got)
	}
	// design check R2U-built-r3 #1: only fallback.json turns Fallback off
	h.Extras["control"].(map[string]any)["changed_outside"] = []any{e.home + "/.config/tec-h/modes.json changed outside tec-h"}
	if got, _ := setupRun(t, true, false, ""); !strings.Contains(got, "◆ Changed outside   modes.json\n") || strings.Contains(got, "Fallback is off") {
		t.Errorf("modes.json changed:\n%s", got)
	}
	// an older serve has none of R2.X's fields: today's wording, no zero time, no empty arrow
	if got, _ := setupRun(t, true, false, ""); strings.Contains(got, "json at ") || strings.Contains(got, "→") || strings.Contains(got, "checks today") ||
		!strings.Contains(got, "○ Modes             every session has its modes\n") {
		t.Errorf("older serve:\n%s", got)
	}

	// R2.X item 2: serve's new fields (plan-r2x.md 5.DS); modes.json gives the saver level
	at := time.Date(2026, 12, 13, 9, 12, 0, 0, time.Local)
	f := e.home + "/.config/tec-h/fallback.json"
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(f), "modes.json"), []byte(`{"chats":{"chat-2":[{"skill":"context-saver=lite","scope":"chat"}],
		"chat-3":[{"skill":"context-saver=lite","scope":"chat"}],"chat-9":[{"skill":"ponytail","scope":"chat"}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := h.Extras["control"].(map[string]any)
	c["changed_outside"] = []any{f + " changed outside tec-h"}
	c["outside_at"] = map[string]any{f: at.Format(time.RFC3339)}
	c["root_changed"] = []any{"chat-4", "chat-5"}
	c["root_moves"] = []any{map[string]any{"chat": "chat-4", "from": e.home + "/code/billing-api", "to": e.home + "/code/billing-api-wt"}}
	c["hook_checks"] = 1204.0
	c["hook_p95_ms"] = 4.0
	fakeRunner(t, runnerFake{health: &h, ready: true, check: "Ready: 2 steps can run.", titles: map[string]string{"chat-4": "Docs (site)"}})
	got, _ = setupRun(t, true, false, "")
	for _, want := range []string{
		"◆ Changed outside   fallback.json at 09:12; Fallback is off until you confirm it\n",
		"✓ Guard rules       hook p95 4 ms over 1,204 checks today\n",
		"◆ Rules root        changed for Docs (site): ~/code/billing-api →\n                    ~/code/billing-api-wt\n",
		"◆ Rules root        changed for 1 chat: chat-5\n",
		"○ Modes             Context saver Lite on 2 chats; every session has its modes\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "chat-4\n") {
		t.Errorf("chat-4 has a move; it must not repeat on the plain line:\n%s", got)
	}

	// T3 double-send names the chats (data's t3_double_send_chats), the id when the store has no title
	t.Run("t3", func(t *testing.T) {
		newFakeEnv(t)
		fakeT3(t, t3Info{found: true, signedIn: true, version: "v0.1.11"})
		fakeRunner(t, runnerFake{health: &own.ServeHealth{Extras: map[string]any{"t3_double_send": 2.0, "t3_double_send_chats": []any{"t-1", "t-2"}}},
			titles: map[string]string{"t-1": "Speed up the CSV export (web)"}})
		got, _ := setupRun(t, true, false, "")
		if !strings.Contains(got, "✕ T3 double-send  2 chats got two sends for one limit within 10 min: Speed up\n                  the CSV export (web), t-2\n") {
			t.Errorf("double-send titles:\n%s", got)
		}
	})
}

// code-check-R2X-D-r1 #5: a non-ASCII level is capitalised by rune, never cut mid-rune.
func TestSetupSaverLevelsRune(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if err := os.MkdirAll(filepath.Join(cfg, "tec-h"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "tec-h", "modes.json"), []byte(`{"chats":{"c":[{"skill":"context-saver=über","scope":"chat"}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := saverLevels(); got != "Context saver Über on 1 chat; " {
		t.Errorf("got %q", got)
	}
}

// QA R2-FG should #2: in T3 mode no account label is wider, so the control labels set the column.
func TestSetupControlColumnT3(t *testing.T) {
	newFakeEnv(t)
	fakeT3(t, t3Info{found: true, signedIn: true, version: "v0.1.11"})
	h := own.ServeHealth{Extras: map[string]any{"control": map[string]any{
		"fallback_check": "Ready", "changed_outside": []any{"fallback.json changed outside tec-h"}}}}
	fakeRunner(t, runnerFake{health: &h, ready: true, check: "Ready: 1 step can run."})
	got, _ := setupRun(t, true, false, "")
	for _, want := range []string{
		"✓ Fallback         Ready: 1 step can run.\n",
		"◆ Changed outside  fallback.json; Fallback is off until you confirm it in tec-h\n",
		"✓ Chat store       version",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

// design check R2U-built-r4 #1: serve's T3 keys read as frame c-r2 draws them, never raw.
func TestSetupT3HealthKeys(t *testing.T) {
	newFakeEnv(t)
	fakeT3(t, t3Info{found: true, signedIn: true, version: "v0.1.11"})
	for _, c := range []struct {
		fb    string
		n     float64
		code  int
		wants []string
	}{ // reasons as data/t3fallback.go sends them
		{"off: no t3", 0, 0, []string{"○ T3 fallback     off: T3 is not running\n", "✓ T3 double-send  none\n", "Ready."}},
		{"off: consent", 0, 0, []string{"○ T3 fallback     off: consent\n"}},
		{"session=s1 expires=2026-12-13T10:00:00Z", 1, 1, []string{"✓ T3 fallback     on\n", "✕ T3 double-send  1 chat got two sends for one limit within 10 min\n",
			"Not ready: a chat got two sends for one limit.\nFix the ✕ line above, then run tec-h setup --check again.\n"}},
		{"session=s1 expires=2026-12-13T10:00:00Z", 2, 1, []string{"✕ T3 double-send  2 chats got two sends for one limit within 10 min\n",
			"Not ready: 2 chats got two sends for one limit.\n"}},
	} {
		fakeRunner(t, runnerFake{health: &own.ServeHealth{Extras: map[string]any{"t3fallback": c.fb, "t3_double_send": c.n, "mystery": "x"}}})
		got, code := setupRun(t, true, false, "")
		if code != c.code {
			t.Errorf("%s/%v: exit %d, want %d", c.fb, c.n, code, c.code)
		}
		for _, want := range c.wants {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in:\n%s", want, got)
			}
		}
		if strings.Contains(got, "t3_") || strings.Contains(got, "t3fallback") || strings.Contains(got, "mystery") || strings.Contains(got, "session=") {
			t.Errorf("raw key in:\n%s", got)
		}
	}
}

func TestSetupT3Mode(t *testing.T) {
	e := newFakeEnv(t, "claude", "ssh")
	team := filepath.Join(e.home, ".claude-team")
	e.signIn(t, team)
	e.signIn(t, filepath.Join(e.home, ".claude"))
	os.MkdirAll(filepath.Join(e.home, ".t3", "userdata"), 0o700)
	os.WriteFile(filepath.Join(e.home, ".t3", "userdata", "settings.json"),
		[]byte(`{"providerInstances":{"claudeTeam":{"driver":"claudeAgent","config":{"homePath":"`+team+`"}}}}`), 0o600)
	fakeT3(t, t3Info{found: true, signedIn: true, version: "v0.1.11", accounts: []string{"claudeAgent", "claudeTeam", "codex"}, machines: []string{"ok-server"}})
	got, code := setupRun(t, false, true, "n\ny\nn\n")
	for _, want := range []string{
		"✓ Mode                 T3 mode: t3 v0.1.11, signed in. tec-h shows T3's chats\n                       beside its own.\n",
		"○ T3 accounts          claudeAgent, claudeTeam, codex: T3 manages these, tec-h\n                       only shows them\n",
		"  T3 keeps 1 of them in its own folder. tec-h can use the same folder, so it\n  stays signed in:\n    claudeTeam  ~/.claude-team\n  Add it as a tec-h account? Only the folder name is saved. [Y/n] y\n✓ Claude · claudeTeam  signed in, folder from T3\n",
		"✓ ssh ok-server        reachable, tec-h v0.1.0: its own chats and T3's, from T3\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if a, _ := accounts.Load(); !slices.Contains(a, accounts.Account{Label: "claudeTeam", Provider: "claude", Dir: team}) {
		t.Fatalf("accounts = %v", a)
	}
}

func TestSetupT3NotSignedInNoTerminal(t *testing.T) {
	newFakeEnv(t, "claude")
	fakeT3(t, t3Info{found: true, version: "v0.1.11"})
	got, code := setupRun(t, false, false, "")
	if !strings.Contains(got, "◆ Sign-in") || !strings.HasSuffix(got, "Not ready: not signed in to T3. Run tec-h setup in a terminal to sign in.\n") || code != 1 {
		t.Fatalf("exit %d, got:\n%s", code, got)
	}
}

func TestSetupT3SignInAsked(t *testing.T) {
	newFakeEnv(t, "claude")
	called := 0
	fakeT3(t, t3Info{found: true, version: "v0.1.11", signIn: func(context.Context) error { called++; return nil }})
	got, _ := setupRun(t, false, true, "\nn\nn\n")
	if called != 1 || !strings.Contains(got, "  Sign in now? [Y/n] \n✓ Mode") {
		t.Fatalf("signIn called %d times, got:\n%s", called, got)
	}
}

func TestSetupSeedFromT3(t *testing.T) {
	e := newFakeEnv(t, "claude", "t3")
	team := filepath.Join(e.home, ".claude-team")
	e.signIn(t, team)
	e.signIn(t, filepath.Join(e.home, ".claude"))
	os.MkdirAll(filepath.Join(e.home, ".t3", "userdata"), 0o700)
	s, _ := json.Marshal(map[string]any{"providerInstances": map[string]any{
		"claudeTeam": map[string]any{"driver": "claudeAgent", "config": map[string]any{"homePath": team}},
		"other":      map[string]any{"driver": "acpRegistry"},
	}})
	os.WriteFile(filepath.Join(e.home, ".t3", "userdata", "settings.json"), s, 0o600)
	got := t3Seed(readT3Instances(e.home), e.home)
	if want := []accounts.Account{{Label: "claudeTeam", Provider: "claude", Dir: team}}; !slices.Equal(got, want) {
		t.Fatalf("t3Seed = %v; want %v", got, want)
	}
}

// A terminal wider than 80 columns wraps at its width, at most 100 (design: min(W, 100)).
func TestSetupWrapWidth(t *testing.T) {
	newFakeEnv(t)
	old := outWidth
	outWidth = func(io.Writer) int { return 100 }
	t.Cleanup(func() { outWidth = old })
	got, _ := setupRun(t, false, true, "")
	if want := "\nNot ready: tec-h needs Claude Code or Codex. Install one, then run tec-h setup again.\n"; !strings.HasSuffix(got, want) {
		t.Fatalf("got:\n%s\nwant suffix:\n%s", got, want)
	}
	if outWidth(&bytes.Buffer{}) != 100 || old(&bytes.Buffer{}) != 80 {
		t.Fatal("not a terminal: want 80")
	}
}

// A label added during the run that fits in 24 cells stays on its check line.
func TestSetupNewLabelMidRun(t *testing.T) {
	e := newFakeEnv(t, "claude")
	e.signIn(t, filepath.Join(e.home, ".claude"))
	got, _ := setupRun(t, false, true, "y\nresearch\nn\n")
	if !strings.Contains(got, "✓ Claude · research  signed in\n") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestTokenValue(t *testing.T) {
	for _, c := range []struct {
		tok             [4]string
		dark, trueColor bool
		want            string
	}{
		{tokMuted, true, false, "247"}, {tokMuted, false, false, "242"}, {tokOK, false, false, "29"},
		{tokWarn, false, false, "130"}, {tokErr, false, false, "124"}, {tokErr, true, true, "#ff6467"},
		{tokOK, false, true, "#007a55"}, {tokFg, false, false, "234"},
	} {
		if got := tokenValue(c.tok, c.dark, c.trueColor); got != c.want {
			t.Errorf("tokenValue(%v, dark=%v, true=%v) = %s; want %s", c.tok, c.dark, c.trueColor, got, c.want)
		}
	}
}

// On a light 256-colour terminal a check line uses the light tokens, and a command in its detail is fg bold.
func TestSetupLineColours(t *testing.T) {
	var b bytes.Buffer
	s := &setup{out: &b, color: termenv.NewOutput(&b, termenv.WithProfile(termenv.ANSI256)), width: 80, col: 10}
	s.line(markOK, "Claude", "run `tec-h setup` again")
	got := b.String()
	for _, want := range []string{"\x1b[38;5;29m✓", "\x1b[38;5;242m", "\x1b[1;38;5;234mtec-h setup\x1b[0m"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "\x00") || strings.Contains(got, "`") {
		t.Errorf("raw marker in %q", got)
	}
}

// code-check-R2-U-r3 #3: a chat with no title is left out of the map, so the control lines show its id.
func TestChatTitlesSkipsEmpty(t *testing.T) {
	out := map[string]string{}
	addTitles(out, own.Project{Path: "/Users/x/code/billing-api"}, []own.ChatInfo{
		{Chat: own.Chat{ID: "c1", Title: "Add retry to the invoice sync"}}, {Chat: own.Chat{ID: "c2", Title: " "}}, {Chat: own.Chat{ID: "c3"}}})
	if len(out) != 1 || out["c1"] != "Add retry to the invoice sync (billing-api)" {
		t.Fatalf("titles = %q", out)
	}
}
