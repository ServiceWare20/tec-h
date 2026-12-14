package data

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	pairCode  = "ABCDEFGHJKMN"
	noT3Text  = "t3 is not installed (not in PATH or ~/.local/bin)."
	pairScope = "--scope orchestration:read --scope orchestration:operate --scope settings:write --scope source-control:write"
)

// pairCmds is every `t3 auth pairing <verb>` line the fake t3 logged.
func pairCmds(t *testing.T, verb string) []string {
	t.Helper()
	var out []string
	for _, c := range t3Cmds(t) {
		if strings.HasPrefix(c, "auth pairing "+verb) {
			out = append(out, c)
		}
	}
	return out
}

func TestSignInAuto(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	res, err := newLocal().SignInAuto(context.Background())
	must(t, err)
	label := f.clients["client-1"]
	want := "auth pairing create " + pairScope + " --ttl 2m --label " + label + " --json"
	if got := pairCmds(t, "create"); !reflect.DeepEqual(got, []string{want}) {
		t.Fatalf("create argv %q, want %q", got, want)
	}
	if d := f.decision["decision"].(map[string]any); !reflect.DeepEqual(d, map[string]any{"_tag": "pairing-code", "access": "full-access", "code": pairCode}) {
		t.Fatalf("decision %v", d)
	}
	signedInFile(t, f, res)
	if res.Label != label || res.Warning != "" {
		t.Fatalf("result %+v", res)
	}
	for _, c := range t3Cmds(t) {
		if strings.Contains(c, pairCode) {
			t.Fatalf("the code is in a t3 argv: %q", c)
		}
	}
	if got := pairCmds(t, "revoke"); len(got) != 0 {
		t.Fatalf("a used code is not revoked: %q", got)
	}
}

func TestSignInAutoCreateFails(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	t.Setenv("FAKE_T3_PAIR_FAIL", "1")
	_, err := newLocal().SignInAuto(context.Background())
	if err == nil || !strings.HasPrefix(err.Error(), "tec-h could not make a code on "+thisMachine()+": t3 auth pairing: ") {
		t.Fatalf("%v", err)
	}
	if f.callCount() != 0 || exists(sessionFile(t)) {
		t.Fatalf("no HTTP call and no file: %v", f.calls)
	}
}

func TestSignInAutoNoT3(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	t.Setenv("PATH", t.TempDir())
	_, err := newLocal().SignInAuto(context.Background())
	want := "tec-h could not make a code on " + thisMachine() + ": " + noT3Text
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
	if runtime.GOOS == "darwin" && !strings.HasPrefix(err.Error(), "tec-h could not make a code on this Mac: ") {
		t.Fatalf("on a Mac the machine is this Mac: %v", err)
	}
	if strings.Contains(err.Error(), os.Getenv("HOME")) || strings.Contains(err.Error(), "fork/exec") {
		t.Fatalf("the error shows a path or Go's exec error: %v", err)
	}
	if f.callCount() != 0 || exists(sessionFile(t)) {
		t.Fatalf("no HTTP call and no file: %v", f.calls)
	}
}

// The path devbox runs: `tec-h data` with the verb, no t3 there.
func TestRunCommandSignInAutoNoT3(t *testing.T) {
	setup(t)
	xdg(t)
	fakeT3Server(t)
	b := machine(t, "devbox")
	t.Setenv("PATH", filepath.Join(os.Getenv("FAKE_T3_DIR"), "fake-ssh"))
	var out strings.Builder
	if code := RunCommand(strings.NewReader(`{"verb":"signin.auto"}`), &out); code != 1 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	var m struct{ Error string }
	must(t, json.Unmarshal([]byte(out.String()), &m))
	if !strings.HasSuffix(m.Error, noT3Text) || strings.Contains(m.Error, os.Getenv("HOME")) {
		t.Fatalf("error %q", m.Error)
	}
	_, err := b.(SignInner).SignInAuto(context.Background())
	if err == nil || err.Error() != m.Error {
		t.Fatalf("over ssh: %v, want %q", err, m.Error)
	}
}

func TestSignInAutoBadOutput(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	const fixed = "t3 did not give tec-h a code"
	for _, c := range []struct {
		name, out string
		revokes   bool // the id is usable, so the made code is revoked
	}{
		{"bad json", `not json SECRETBYTES`, false},
		{"no credential", `{"id":"p1"}`, true},
		{"13 chars", `{"id":"p1","credential":"ABCDEFGHJKMNP"}`, true},
		{"no id", `{"credential":"` + pairCode + `"}`, false},
		{"flag-like id", `{"id":"-x","credential":"` + pairCode + `"}`, false},
	} {
		clearT3Log(t)
		t.Setenv("FAKE_T3_PAIR_BAD", c.out)
		_, err := newLocal().SignInAuto(context.Background())
		if err == nil || err.Error() != fixed {
			t.Errorf("%s: got %v, want %q", c.name, err, fixed)
		}
		var wantRevokes []string
		if c.revokes {
			wantRevokes = []string{"auth pairing revoke p1"}
		}
		if got := pairCmds(t, "revoke"); !reflect.DeepEqual(got, wantRevokes) {
			t.Errorf("%s: revokes %q, want %q", c.name, got, wantRevokes)
		}
		if f.callCount() != 0 || exists(sessionFile(t)) {
			t.Fatalf("%s: no HTTP call and no file: %v", c.name, f.calls)
		}
	}
}

func TestSignInAutoRevokesUnused(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	revokedOnce := func(what string) {
		t.Helper()
		if got := pairCmds(t, "revoke"); !reflect.DeepEqual(got, []string{"auth pairing revoke p1"}) {
			t.Fatalf("%s: revokes %q", what, got)
		}
	}
	f.decisionStatus = 400
	if _, err := newLocal().SignInAuto(context.Background()); !errors.Is(err, errNotTaken) {
		t.Fatalf("decision 400: %v", err)
	}
	revokedOnce("decision 400")
	f.decisionStatus = 0

	clearT3Log(t)
	f.registerStatus = 500
	before := f.callCount()
	_, err := newLocal().SignInAuto(context.Background())
	if err == nil || strings.Contains(err.Error(), pairCode) || f.callCount() != before+1 || exists(sessionFile(t)) { // only the register call
		t.Fatalf("register 500: %v, calls %v", err, f.calls)
	}
	revokedOnce("register 500")
	f.registerStatus = 0

	clearT3Log(t)
	n := f.callCount()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newLocal().SignInAuto(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	revokedOnce("cancelled after create")
	if f.callCount() != n {
		t.Fatalf("no HTTP call once cancelled: %v", f.calls)
	}

	clearT3Log(t)
	t.Setenv("FAKE_T3_SLEEP", "0.3")
	ctx, cancel = context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := newLocal().SignInAuto(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled during create: %v", err)
	}
	if got := pairCmds(t, "create"); len(got) != 1 {
		t.Fatalf("create runs to its end: %q", got)
	}
	revokedOnce("cancelled during create")
	if f.callCount() != n || exists(sessionFile(t)) {
		t.Fatalf("no HTTP call and no file: %v", f.calls)
	}
}

// devbox's own run of signin.auto gets the 30 s sign-in limit, not the 8 s read limit.
func TestRunCommandSignInAutoDeadline(t *testing.T) {
	setup(t)
	xdg(t)
	fakeT3Server(t)
	remoteTimeout, remoteSignInTimeout = 200*time.Millisecond, 5*time.Second
	defer func() { remoteTimeout, remoteSignInTimeout = 8*time.Second, 30*time.Second }()
	t.Setenv("FAKE_T3_SLEEP", "0.5") // create alone outlasts the read limit
	var out strings.Builder
	if code := RunCommand(strings.NewReader(`{"verb":"signin.auto"}`), &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
}

func TestSignInTypedCodeCannotFix(t *testing.T) {
	for _, c := range []struct {
		err  string
		want bool
	}{
		{errHome.Error(), true},
		{"T3 is not running on this Mac", true},
		{"T3 is not running on devbox", true},
		{"T3's address http://example.com is not on this machine; tec-h sends nothing there", true},
		{"devbox did not finish signing in within 30 s", true},
		{"tec-h could not make a code on this Mac: " + noT3Text, false},
		{"tec-h could not make a code on devbox: t3 auth pairing: boom", false},
		{errNoCode.Error(), false},
		{errNotTaken.Error(), false},
		{"T3 gave tec-h the wrong access. Sign in again.", false},
	} {
		if got := TypedCodeCannotFix(errors.New(c.err)); got != c.want {
			t.Errorf("%q: got %v, want %v", c.err, got, c.want)
		}
	}
}

func TestRemoteSignInAuto(t *testing.T) {
	e := setup(t)
	devboxConfig(t)
	f := fakeT3Server(t)
	// a wrapper between the fake ssh and the real `tec-h data` copies what ssh sent on stdin
	stdinFile := filepath.Join(t.TempDir(), "stdin")
	wrapper := filepath.Join(t.TempDir(), "tec-h")
	must(t, os.WriteFile(wrapper, []byte("#!/bin/sh\ncat > '"+stdinFile+"'\nexec '"+os.Getenv("FAKE_SSH_EXEC")+"' data < '"+stdinFile+"'\n"), 0o755))
	t.Setenv("FAKE_SSH_EXEC", wrapper)
	fed := machine(t, "devbox")
	b := fed.(SignInner)
	res, err := b.SignInAuto(context.Background())
	must(t, err)
	if !strings.HasPrefix(res.Label, "tec-h-") || f.decision["decision"].(map[string]any)["code"] != pairCode {
		t.Fatalf("result %+v, decision %v", res, f.decision)
	}
	if got := readFile(t, stdinFile); got != `{"verb":"signin.auto"}` {
		t.Fatalf("ssh stdin %q", got)
	}
	if got := readFile(t, e.sshLog); strings.Contains(got, pairCode) {
		t.Fatalf("the code reached the ssh argv: %q", got)
	}

	t.Setenv("FAKE_SSH_EXIT", "1")
	t.Setenv("FAKE_SSH_ERR", "unknown verb signin.auto")
	if _, err := b.SignInAuto(context.Background()); !errors.Is(err, ErrOldRemote) {
		t.Fatalf("an older devbox tec-h: %v", err)
	}
	t.Setenv("FAKE_SSH_EXIT", "")
	t.Setenv("FAKE_SSH_ERR", "")

	remoteTimeout, remoteSignInTimeout = 200*time.Millisecond, time.Second
	defer func() { remoteTimeout, remoteSignInTimeout = 8*time.Second, 30*time.Second }()
	t.Setenv("FAKE_SSH_SLEEP", "1.5")
	_, err = b.SignInAuto(context.Background())
	if err == nil || err.Error() != "devbox did not finish signing in within 1 s" || !fed.Machine().Reachable {
		t.Fatalf("%v", err)
	}
}
