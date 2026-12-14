package data

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	runner "github.com/ServiceWare20/tec-h/internal/own"
)

// runVerb runs `tec-h data` in process with req and returns its JSON answer.
func runVerb(t *testing.T, req string) (int, string) {
	t.Helper()
	var out strings.Builder
	code := RunCommand(strings.NewReader(req), &out)
	return code, strings.TrimSpace(out.String())
}

// TestRemoteVerbTable: backend=own routes the chat verbs to serve and refuses the ones it does not have (plan R3.1.F).
func TestRemoteVerbTable(t *testing.T) {
	setup(t)
	f := newFakeServe(t, ownStore())
	t.Setenv("TEC_H_TEST_SOCKET", f.sock)
	repo := t.TempDir()
	for _, c := range []struct {
		req, want string
		ok        bool
	}{
		{`{"verb":"projects","backend":"own"}`, `"Path":"/work/own"`, true},
		{`{"verb":"projects","backend":"t3"}`, `"Path":"/work/a"`, true},
		{`{"verb":"projects"}`, `"Path":"/work/a"`, true},
		{`{"verb":"older","backend":"own","thread":"c1","before":"3","n":5}`, `"More":true`, true},
		{`{"verb":"markers","backend":"own","thread":"c1"}`, `{"error":"markers are not available for tec-h chats yet"}`, false},
		{`{"verb":"star","backend":"own","star":{"Provider":"claude","Model":"m","On":true}}`, `{"error":"starring models is not available for tec-h chats yet"}`, false},
		{`{"verb":"signin","backend":"own","code":"x"}`, `{"error":"tec-h has no sign-in of its own; run tec-h setup"}`, false},
		{`{"verb":"signin.auto","backend":"own"}`, `{"error":"tec-h has no sign-in of its own; run tec-h setup"}`, false},
		{`{"verb":"signout","backend":"own"}`, `{"error":"tec-h has no sign-in of its own; run tec-h setup"}`, false},
		{`{"verb":"chatstats","backend":"own","project":"/work/own"}`, `{"error":"stats cover T3 chats only for now"}`, false},
		{`{"verb":"agentstats","backend":"own","project":"/work/own"}`, `{"error":"stats cover T3 chats only for now"}`, false},
		{`{"verb":"projects","backend":"pi"}`, `{"error":"unknown backend"}`, false},
		{`{"verb":"backends","backend":"own"}`, `{"backends":["own","t3"],"version":"dev"}`, true},
		{`{"verb":"gitlog","backend":"own","project":"/work/a"}`, `{"error":"unknown project \"/work/a\""}`, false}, // a T3 project, not an own one
		{`{"verb":"gitlog","backend":"t3","project":"/work/own"}`, `{"error":"unknown project \"/work/own\""}`, false},
		{`{"verb":"gitlog","backend":"own","project":"` + repo + `"}`, `unknown project`, false},
	} {
		code, out := runVerb(t, c.req)
		if (code == 0) != c.ok || !strings.Contains(out, c.want) {
			t.Errorf("%s → %d %s; want ok=%v containing %s", c.req, code, out, c.ok, c.want)
		}
	}
	// A refused verb never reaches serve: only the projects, older and own gitlog checks did.
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, q := range f.got {
		if q.Op != "list" && q.Op != "show" {
			t.Errorf("serve got %+v", q)
		}
	}
}

// The own store's project passes the git check with backend=own (the check runs before git).
func TestRemoteOwnGitKnownProject(t *testing.T) {
	setup(t)
	repo, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	f := newFakeServe(t, serveHandlers{"list": func(runner.Query) (any, error) {
		return runner.ListReply{Projects: []runner.Project{{ID: "p", Path: repo}}}, nil
	}})
	t.Setenv("TEC_H_TEST_SOCKET", f.sock)
	_, out := runVerb(t, `{"verb":"gitlog","backend":"own","project":"`+repo+`"}`)
	if strings.Contains(out, "unknown project") {
		t.Fatalf("an own-store project was refused: %s", out)
	}
}

// TestRemoteOwnRoundTrip: the Mac's "<label> · own" entry sends backend=own over ssh and gets the remote serve's rows;
// a version refusal arrives as exactly R3.D's text.
func TestRemoteOwnRoundTrip(t *testing.T) {
	e := setup(t)
	resetNoOwn(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(e.home, ".config"))
	writeMachines(t, `["devbox"]`)
	h := ownStore()
	h["start"] = func(runner.Query) (any, error) {
		return nil, runner.ErrUnsupportedVersion{Provider: "Codex", Version: "0.180.0"}
	}
	f := newFakeServe(t, h)
	t.Setenv("TEC_H_TEST_SOCKET", f.sock) // the remote side (the test binary run by the fake ssh) inherits it
	b := machine(t, "devbox"+OwnSuffix)
	if m := b.Machine(); m.Backend != BackendOwn || m.Host != "devbox" || !m.Remote || !IsOwn(b) {
		t.Fatalf("Machine = %+v", m)
	}
	if _, ok := b.(RunStopper); ok {
		t.Fatal("a remote own entry must not stop runs (stop over ssh is out of scope)")
	}
	ts, err := b.Threads(context.Background(), "/work/own")
	if err != nil || len(ts) != 2 || ts[1].End.Reason != "child_exit" || ts[0].Provider != "claude" {
		t.Fatalf("Threads over ssh = %+v, %v", ts, err)
	}
	if lv, err := b.(RequestReader).Live(context.Background(), "c1"); err != nil || lv.Quiet == 0 {
		t.Fatalf("Live over ssh = %+v, %v (Quiet must survive JSON)", lv, err)
	}
	_, err = b.Start(context.Background(), "/work/own", "x", ModelChoice{"codex", defaultModel}, nil)
	if err == nil || err.Error() != versionText {
		t.Fatalf("Start over ssh = %v, want %q", err, versionText)
	}
	if got := machine(t, "devbox"); IsOwn(got) {
		t.Fatalf("T3 twin reports own: %+v", got.Machine())
	}
}

// The backends reply of a machine without t3 lists own only (S4's setup lines read it).
func TestRemoteBackendsNoT3(t *testing.T) {
	noT3(t)
	if code, out := runVerb(t, `{"verb":"backends"}`); code != 0 || out != `{"backends":["own"],"version":"dev"}` {
		t.Fatalf("backends = %d %s", code, out)
	}
	// QUESTION in HANDOFF R3.Q.F1: own is listed only when the runner can start here (own.Preflight).
	t.Setenv("TEC_H_TEST_PREFLIGHT", "fail")
	if code, out := runVerb(t, `{"verb":"backends"}`); code != 0 || out != `{"backends":[],"version":"dev"}` {
		t.Fatalf("backends, runner can't start = %d %s", code, out)
	}
}

// A remote whose runner can't start: its own entry says so with the fix (not "older tec-h"), reachable, and asks
// again on the next chat call, so a fixed runner shows at once.
func TestRemoteOwnRunnerDown(t *testing.T) {
	e := setup(t)
	resetNoOwn(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(e.home, ".config"))
	writeMachines(t, `["devbox"]`)
	f := newFakeServe(t, ownStore())
	t.Setenv("TEC_H_TEST_SOCKET", f.sock)
	t.Setenv("TEC_H_TEST_PREFLIGHT", "fail") // the remote side (the test binary run by the fake ssh) inherits it
	b := machine(t, "devbox"+OwnSuffix)
	want := "devbox: tec-h's runner can't start there. Run `ssh devbox tec-h setup --check` to see why."
	for range 2 {
		_, err := b.Projects(context.Background())
		if m := b.Machine(); err == nil || err.Error() != want || errors.Is(err, ErrOldRemote) || !m.Reachable || m.Note != want {
			t.Fatalf("Projects = %v; machine %+v", err, m)
		}
	}
	if noOwnHost("devbox") || len(f.queries("list")) != 0 {
		t.Fatalf("runner down: host marked older %v, serve asked %d times", noOwnHost("devbox"), len(f.queries("list")))
	}
	t.Setenv("TEC_H_TEST_PREFLIGHT", "")
	if _, err := b.Projects(context.Background()); err != nil || b.Machine().Note != "" {
		t.Fatalf("after the fix: %v, %+v", err, b.Machine())
	}
}

// Plan 1F.3: a remote with no tec-h shows "no tec-h on <host>" on its own entry, as a warning (reachable).
func TestRemoteNoTecH(t *testing.T) {
	e := setup(t)
	resetNoOwn(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(e.home, ".config"))
	writeMachines(t, `["devbox"]`)
	t.Setenv("TEC_H_REMOTE_BIN", ".local/bin/nope")
	t.Setenv("FAKE_SSH_BIN", ".local/bin/nope")
	t.Setenv("FAKE_SSH_MISSING", ".local/bin/nope")
	b := machine(t, "devbox"+OwnSuffix)
	_, err := b.Projects(context.Background())
	if m := b.Machine(); err == nil || err.Error() != "no tec-h on devbox" || !m.Reachable || m.Note != "no tec-h on devbox" {
		t.Fatalf("Projects = %v; machine %+v", err, m)
	}
}

// Plan 1F.3: a remote tec-h without t3 answers T3 chat verbs so the T3 entry shows "no t3 on <host>" (reachable).
func TestRemoteNoT3(t *testing.T) {
	setup(t)
	td, _ := filepath.Abs("../../testdata")
	t.Setenv("PATH", filepath.Join(td, "fake-ssh")+":/usr/bin:/bin") // the remote side, run by the fake ssh, has no t3
	b := &remote{label: "devbox", backend: BackendT3, bin: defaultRemoteBin, reachable: true}
	_, err := b.Projects(context.Background())
	if m := b.Machine(); err == nil || err.Error() != "no t3 on devbox" || !m.Reachable || m.Note != "no t3 on devbox" {
		t.Fatalf("Projects = %v; machine %+v", err, m)
	}
	if _, err := b.Guard(context.Background(), 16<<30); err != nil {
		t.Fatalf("Guard is machine-level and runs without t3: %v", err)
	}
}

// DECISION code-check-R31F-r1 #7: a remote whose backends reply has no own (an older tec-h answers "unknown verb")
// never gets backend=own verbs, and the next Machines lists no "· own" entry for it; its T3 twin stays.
func TestRemoteNoOwnBackend(t *testing.T) {
	// A backends reply without own now means the runner can't start (TestRemoteOwnRunnerDown), not an older tec-h.
	for _, reply := range []string{`{"error":"unknown verb backends"}`} {
		e := setup(t)
		resetNoOwn(t)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(e.home, ".config"))
		writeMachines(t, `["devbox"]`)
		dir := t.TempDir()
		log := filepath.Join(dir, "stdin.log")
		script := filepath.Join(dir, "old-tec-h")
		code := "0"
		if strings.Contains(reply, "error") {
			code = "1"
		}
		must(t, os.WriteFile(script, []byte("#!/bin/sh\ncat >> "+log+"; echo\necho '"+reply+"'\nexit "+code+"\n"), 0o755))
		t.Setenv("FAKE_SSH_EXEC", script)
		b := machine(t, "devbox"+OwnSuffix)
		_, err := b.Projects(context.Background())
		if !errors.Is(err, ErrOldRemote) || !b.Machine().Reachable || !strings.Contains(b.Machine().Note, "older tec-h") {
			t.Fatalf("%s: Projects = %v; machine %+v", reply, err, b.Machine())
		}
		if got := readFile(t, log); strings.Count(got, `"verb"`) != 1 || !strings.Contains(got, `"verb":"backends"`) {
			t.Fatalf("%s: the remote got %s; want only the backends check", reply, got)
		}
		// F2: the note stays for the whole session: a machine-level call that works keeps it, and a later chat
		// verb on this or a new entry for the host is refused with no ssh at all.
		before := strings.Count(readFile(t, e.sshLog), "devbox\n")
		b.(*remote).set(true, "") // what a working guard/apps/git call does
		if !strings.Contains(b.Machine().Note, "older tec-h") {
			t.Fatalf("%s: note cleared by a machine-level call: %+v", reply, b.Machine())
		}
		fresh := &remote{label: "devbox", backend: BackendOwn, bin: defaultRemoteBin, reachable: true}
		for _, x := range []*remote{b.(*remote), fresh} {
			if _, err := x.Threads(context.Background(), "/p"); !errors.Is(err, ErrOldRemote) || !strings.Contains(x.Machine().Note, "older tec-h") {
				t.Fatalf("%s: second call %v, %+v", reply, err, x.Machine())
			}
		}
		if n := strings.Count(readFile(t, e.sshLog), "devbox\n"); n != before {
			t.Fatalf("%s: %d more ssh calls after the host was known as older", reply, n-before)
		}
		// Unreachable: the cause is shown, not the older-tec-h note.
		if b.(*remote).set(false, "ssh: timed out"); b.Machine().Note != "ssh: timed out" {
			t.Fatalf("%s: an unreachable machine shows %q", reply, b.Machine().Note)
		}
		for _, m := range Machines(context.Background()) {
			if m.Machine().Label == "devbox"+OwnSuffix {
				t.Fatalf("%s: devbox · own still listed", reply)
			}
		}
		machine(t, "devbox") // the T3 twin stays
	}
}
