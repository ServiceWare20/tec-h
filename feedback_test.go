package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// fbMachine is a machine for feedback: its label must never be printed; Projects fails when down.
type fbMachine struct {
	data.Backend
	label  string
	remote bool
	down   bool
	host   string // "" means the label, as remote.go sets it
}

func (f fbMachine) Machine() data.Machine {
	m := data.Machine{Label: f.label, Remote: f.remote, Reachable: true, Host: f.host}
	if f.remote && m.Host == "" {
		m.Host = f.label
	}
	return m
}

// One ssh machine with tec-h and T3 is two entries ("box · own" and its T3 twin "box"): it counts once, reachable when either answers.
func TestFeedbackCountsMachinesNotEntries(t *testing.T) {
	setFeedback(t, func(context.Context) (string, error) { return "v1", nil }, []data.Backend{fbMachine{label: data.LocalLabel},
		fbMachine{label: "box · own", host: "box", remote: true, down: true}, fbMachine{label: "box", remote: true},
		fbMachine{label: "far · own", host: "far", remote: true, down: true}, fbMachine{label: "far", remote: true, down: true}})
	var out bytes.Buffer
	run([]string{"feedback"}, strings.NewReader(""), &out, &out)
	if !strings.Contains(out.String(), "  machines   2 other, 1 reachable\n") {
		t.Fatalf("got:\n%s", out.String())
	}
}

// The real feedbackT3 against a t3 whose child keeps stdout open: it returns within the limit + WaitDelay.
func TestFeedbackRealT3HungChild(t *testing.T) {
	dir := t.TempDir()
	// the marker proves t3 started (macOS scans a new executable first, which can outlast a short limit)
	if err := os.WriteFile(filepath.Join(dir, "t3"), []byte("#!/bin/sh\n: > \"$0.started\"\nsleep 30\necho v9\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := feedbackLimit
	feedbackLimit = 1500 * time.Millisecond
	t.Cleanup(func() { feedbackLimit = old })
	setFeedback(t, feedbackT3, []data.Backend{fbMachine{label: data.LocalLabel}})
	start := time.Now()
	var out bytes.Buffer
	run([]string{"feedback"}, strings.NewReader(""), &out, &out)
	if d := time.Since(start); d > 3500*time.Millisecond {
		t.Fatalf("took %v, want ≤ limit + 1 s WaitDelay", d)
	}
	if _, err := os.Stat(filepath.Join(dir, "t3.started")); err != nil {
		t.Fatalf("fake t3 never started, so the hang was not tested: %v", err)
	}
	if !strings.Contains(out.String(), "  t3         unknown (no answer in 3 s)\n") {
		t.Fatalf("got:\n%s", out.String())
	}
}

// A t3 that answers just as the limit passes prints its version, not "no answer".
func TestFeedbackT3AnswersAtLimit(t *testing.T) {
	old := feedbackLimit
	feedbackLimit = 50 * time.Millisecond
	t.Cleanup(func() { feedbackLimit = old })
	setFeedback(t, func(ctx context.Context) (string, error) { <-ctx.Done(); return "v9", nil }, []data.Backend{fbMachine{label: data.LocalLabel}})
	var out bytes.Buffer
	run([]string{"feedback"}, strings.NewReader(""), &out, &out)
	if !strings.Contains(out.String(), "  t3         v9\n") {
		t.Fatalf("got:\n%s", out.String())
	}
}

// A t3 that fails at once (the wrapper's exit 127) is "unknown", not "no answer in 3 s".
func TestFeedbackT3FailsFast(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "t3"), []byte("#!/bin/sh\necho 'T3 Code has moved' >&2\nexit 127\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	setFeedback(t, feedbackT3, []data.Backend{fbMachine{label: data.LocalLabel}})
	var out bytes.Buffer
	run([]string{"feedback"}, strings.NewReader(""), &out, &out)
	if !strings.Contains(out.String(), "  t3         unknown\n") {
		t.Fatalf("got:\n%s", out.String())
	}
}

func (f fbMachine) Projects(ctx context.Context) ([]data.Project, error) {
	if f.down {
		return nil, errors.New("ssh: connect to host secret-box: timed out")
	}
	return []data.Project{{Title: "Private project", Path: "/Users/someone/private"}}, nil
}

func setFeedback(t *testing.T, t3 func(context.Context) (string, error), ms []data.Backend) {
	oldT, oldM, oldV, oldC := feedbackT3, feedbackMachines, version, commit
	feedbackT3 = t3
	feedbackMachines = func(context.Context) []data.Backend { return ms }
	version, commit = "0.1.0", "412a7b6"
	t.Cleanup(func() { feedbackT3, feedbackMachines, version, commit = oldT, oldM, oldV, oldC })
}

func TestFeedbackReport(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "ghostty")
	t.Setenv("TMUX", "")
	setFeedback(t, func(context.Context) (string, error) { return "v0.1.11", nil },
		[]data.Backend{fbMachine{label: data.LocalLabel}, fbMachine{label: "secret-box", remote: true}, fbMachine{label: "other-box", remote: true, down: true}})
	head := "tec-h feedback report\n" +
		"  tec-h      v0.1.0 (412a7b6)\n" +
		"  system     " + runtime.GOOS + "/" + runtime.GOARCH + "\n" +
		"  terminal   ghostty, not in tmux\n" +
		"  t3         v0.1.11\n" +
		"  machines   2 other, 1 reachable\n\n" +
		"No names, paths, chat titles or messages are in this report.\n" +
		"Say what you were doing when it went wrong.\n"
	for repo, last := range map[string]string{
		"acme/tec-h": "Report it at https://github.com/acme/tec-h/issues and paste this text.\n",
		"":           "Paste this text into a new issue on tec-h's GitHub page.\n",
	} {
		var out bytes.Buffer
		if code := runFeedback(&out, repo); code != 0 {
			t.Fatalf("repo %q: exit %d", repo, code)
		}
		if out.String() != head+last {
			t.Fatalf("repo %q got:\n%s\nwant:\n%s", repo, out.String(), head+last)
		}
		for _, leak := range []string{"secret-box", "other-box", "Private", "/Users", "someone"} {
			if strings.Contains(out.String(), leak) {
				t.Errorf("report leaks %q", leak)
			}
		}
	}
}

func TestFeedbackNoT3NoTmuxUnset(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "")
	t.Setenv("TMUX", "/tmp/tmux-501/default,1,0")
	setFeedback(t, func(context.Context) (string, error) { return "", errNoT3 }, []data.Backend{fbMachine{label: data.LocalLabel}})
	var out bytes.Buffer
	run([]string{"feedback"}, strings.NewReader(""), &out, &out)
	for _, l := range []string{"  terminal   not set, in tmux\n", "  t3         not found\n", "  machines   none other\n"} {
		if !strings.Contains(out.String(), l) {
			t.Errorf("missing %q in:\n%s", l, out.String())
		}
	}
}

func TestFeedbackHungT3StopsAtLimit(t *testing.T) {
	old := feedbackLimit
	feedbackLimit = 200 * time.Millisecond
	t.Cleanup(func() { feedbackLimit = old })
	hang := func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() }
	setFeedback(t, hang, []data.Backend{fbMachine{label: data.LocalLabel}})
	start := time.Now()
	var out bytes.Buffer
	run([]string{"feedback"}, strings.NewReader(""), &out, &out)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
	if !strings.Contains(out.String(), "  t3         unknown (no answer in 3 s)\n") {
		t.Fatalf("got:\n%s", out.String())
	}
	if feedbackLimit = old; old != 3*time.Second {
		t.Fatalf("feedbackLimit = %v, want 3s", old)
	}
}

func TestFeedbackCleansTerminalValues(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "evil\x1b]0;x\x07")
	setFeedback(t, func(context.Context) (string, error) { return "v0.1.11\x1b[2J", nil }, []data.Backend{fbMachine{label: data.LocalLabel}})
	var out bytes.Buffer
	run([]string{"feedback"}, strings.NewReader(""), &out, &out)
	if strings.ContainsAny(out.String(), "\x1b\x07") {
		t.Fatalf("control characters printed: %q", out.String())
	}
}
