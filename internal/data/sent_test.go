package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const sentMsgID = "message:mcp:client%3Abd7a571d" // send-started.json's messageId

func readSent(t *testing.T, path string) sentList {
	t.Helper()
	var s sentList
	must(t, json.Unmarshal([]byte(readFile(t, path)), &s))
	return s
}

func perm(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(p)
	must(t, err)
	return fi.Mode().Perm()
}

func TestSentList(t *testing.T) {
	setup(t)
	dir := xdg(t)
	b, ctx := machine(t, LocalLabel), context.Background()
	sr, err := b.Send(ctx, "t1", "hi")
	must(t, err)
	if sr.MessageID != sentMsgID || sr.Note != "" {
		t.Fatalf("send result: %+v", sr)
	}
	sres, err := b.Start(ctx, "/work/a", "go", ModelChoice{"claudeAgent", "m"}, nil)
	must(t, err)
	if sres.ThreadID != "mcp:new-thread" || sres.Note != "" {
		t.Fatalf("start result: %+v", sres)
	}
	path := filepath.Join(dir, "tec-h", "tec-h-sent.json")
	s := readSent(t, path)
	if len(s.Messages) != 1 || s.Messages[0] != sentMsgID || len(s.Threads) != 1 || s.Threads[0] != "mcp:new-thread" {
		t.Fatalf("list: %+v", s)
	}
	if perm(t, path) != 0o600 || perm(t, filepath.Dir(path)) != 0o700 {
		t.Fatalf("modes %v %v", perm(t, path), perm(t, filepath.Dir(path)))
	}

	// 20,001 entries keep the newest 20,000
	full := sentList{Messages: make([]string, sentMax)}
	for i := range full.Messages {
		full.Messages[i] = fmt.Sprint("old", i)
	}
	b2, _ := json.Marshal(full)
	must(t, os.WriteFile(path, b2, 0o600))
	_, err = b.Send(ctx, "t1", "hi")
	must(t, err)
	if s := readSent(t, path); len(s.Messages) != sentMax || s.Messages[0] != "old1" || s.Messages[sentMax-1] != sentMsgID {
		t.Fatalf("cap: %d %q %q", len(s.Messages), s.Messages[0], s.Messages[len(s.Messages)-1])
	}

	// without XDG_CONFIG_HOME: $HOME/.config/tec-h
	t.Setenv("XDG_CONFIG_HOME", "")
	_, err = b.Send(ctx, "t1", "hi")
	must(t, err)
	if s := readSent(t, filepath.Join(os.Getenv("HOME"), ".config", "tec-h", "tec-h-sent.json")); len(s.Messages) != 1 {
		t.Fatalf("home list: %+v", s)
	}

	// an unwritable folder: the send still works and says so
	bad := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bad, "tec-h"), nil, 0o600))
	t.Setenv("XDG_CONFIG_HOME", bad)
	sr, err = b.Send(ctx, "t1", "hi")
	if err != nil || sr.Note != sentNote || sr.RunID == "" {
		t.Fatalf("unwritable: %+v %v", sr, err)
	}
	if sres, err := b.Start(ctx, "/work/a", "go", ModelChoice{"claudeAgent", "m"}, nil); err != nil || sres.Note != sentNote {
		t.Fatalf("start unwritable: %+v %v", sres, err)
	}
}

// The list under its old name is carried over on first use, so earlier messages still read "you".
func TestSentListOldName(t *testing.T) {
	setup(t)
	dir := filepath.Join(xdg(t), "tec-h")
	must(t, os.MkdirAll(dir, 0o700))
	old := filepath.Join(dir, "t3c-sent.json") // alias: t3c
	must(t, os.WriteFile(old, []byte(`{"messages":["m-old"],"threads":[]}`), 0o600))
	_, err := machine(t, LocalLabel).Send(context.Background(), "t1", "hi")
	must(t, err)
	if s := readSent(t, filepath.Join(dir, "tec-h-sent.json")); len(s.Messages) != 2 || s.Messages[0] != "m-old" {
		t.Fatalf("old list not carried over: %+v", s)
	}
	if _, err := os.Stat(old); err == nil {
		t.Fatal("old file still there")
	}
}

func TestSentListNoHome(t *testing.T) {
	setup(t)
	b := machine(t, LocalLabel) // made while HOME is set, so the fake t3 is found
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	sr, err := b.Send(context.Background(), "t1", "hi")
	if err != nil || sr.RunID == "" || sr.Note != "" {
		t.Fatalf("no home: nothing recorded, the send works: %+v %v", sr, err)
	}
	if _, err := os.Stat(".config"); err == nil {
		t.Fatal("a relative path was written")
	}
}

func TestSentListLock(t *testing.T) {
	dir := xdg(t)
	path := filepath.Join(dir, "tec-h", "tec-h-sent.json")
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "T3C_SENT_HELPER=p")
	var wg sync.WaitGroup
	for g := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 100 {
				if n := recordSent("messages", fmt.Sprintf("g%d-%d", g, i)); n != "" {
					t.Error(n)
				}
			}
		}()
	}
	out, err := cmd.CombinedOutput()
	wg.Wait()
	if err != nil {
		t.Fatalf("helper: %v %s", err, out)
	}
	if s := readSent(t, path); len(s.Messages) != 400 {
		t.Fatalf("lost ids: %d of 400", len(s.Messages))
	}

	lock := path + ".lock"
	must(t, os.WriteFile(lock, nil, 0o600))
	start := time.Now()
	if n := recordSent("messages", "held"); n != sentNote || time.Since(start) < 2*time.Second {
		t.Fatalf("held lock: %q after %v", n, time.Since(start))
	}
	if strings.Contains(readFile(t, path), "held") {
		t.Fatal("written without the lock")
	}
	old := time.Now().Add(-31 * time.Second)
	must(t, os.Chtimes(lock, old, old))
	if n := recordSent("messages", "stale"); n != "" || !strings.Contains(readFile(t, path), "stale") {
		t.Fatalf("stale lock not taken over: %q", n)
	}
	if _, err := os.Stat(lock); err == nil {
		t.Fatal("lock left behind")
	}
}

// sentHelper is the second process of TestSentListLock: it records 200 ids.
func sentHelper(name string) {
	for i := range 200 {
		if n := recordSent("messages", fmt.Sprintf("%s-%d", name, i)); n != "" {
			fmt.Println(n)
			os.Exit(1)
		}
	}
	os.Exit(0)
}

func TestSentListReread(t *testing.T) {
	w := newWorld(t)
	dir := xdg(t)
	path := filepath.Join(dir, "tec-h", "tec-h-sent.json")
	w.thread("t-run", "", "", "Map Project", "m")
	w.pmsg("t-run", "m1", "user", 1, "a", map[string]any{"createdBy": "agent", "creationSource": "mcp"})
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte(`{"messages":[],"threads":[]}`), 0o600))
	b := machine(t, LocalLabel)
	before := sentParses.Load()
	show(t, b, "t-run")
	show(t, b, "t-run")
	if n := sentParses.Load() - before; n != 1 {
		t.Fatalf("unchanged file parsed %d times", n)
	}
	must(t, os.WriteFile(path, []byte(`{"messages":["m1"],"threads":[]}`), 0o600))
	later := time.Now().Add(time.Second)
	must(t, os.Chtimes(path, later, later))
	if !show(t, b, "t-run").Messages[0].ByT3c {
		t.Fatal("another process's id not seen")
	}
	for name, body := range map[string][]byte{
		"3 MiB":       []byte(`{"messages":["m1"],"threads":["` + strings.Repeat("x", 3<<20) + `"]}`),
		"not JSON":    []byte("m1\n"),
		"wrong shape": []byte(`{"messages":"m1"}`),
	} {
		must(t, os.WriteFile(path, body, 0o600))
		later = later.Add(time.Second)
		must(t, os.Chtimes(path, later, later))
		st := show(t, b, "t-run")
		if st.SentNote != sentReadNote || st.Messages[0].ByT3c {
			t.Fatalf("%s: note %q, ByT3c %v", name, st.SentNote, st.Messages[0].ByT3c)
		}
		if st := show(t, b, "t-run"); st.SentNote != "" {
			t.Fatalf("%s: note shown twice", name)
		}
	}
}

func TestShowByT3c(t *testing.T) {
	w := newWorld(t)
	dir := xdg(t)
	w.thread("t-run", "", "", "Map Project", "m")
	mcp := map[string]any{"createdBy": "agent", "creationSource": "mcp"}
	w.pmsg("t-run", "first", "user", 1, "start", mcp)
	w.pmsg("t-run", "listed", "user", 2, "mine", mcp)
	w.pmsg("t-run", "cli", "user", 3, "someone", mcp)
	path := filepath.Join(dir, "tec-h", "tec-h-sent.json")
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte(`{"messages":["listed"],"threads":["t-run"]}`), 0o600))
	got := map[string]bool{}
	for _, m := range show(t, machine(t, LocalLabel), "t-run").Messages {
		got[m.ID] = m.ByT3c
	}
	if !got["first"] || !got["listed"] || got["cli"] {
		t.Fatalf("%v", got)
	}

	// a remote send records on the remote side only
	remoteXDG := t.TempDir()
	t.Setenv("FAKE_SSH_XDG", remoteXDG)
	must(t, os.Remove(path))
	_, err := machine(t, "devbox").Send(context.Background(), "t1", "hi")
	must(t, err)
	if s := readSent(t, filepath.Join(remoteXDG, "tec-h", "tec-h-sent.json")); len(s.Messages) != 1 || s.Messages[0] != sentMsgID {
		t.Fatalf("remote list: %+v", s)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the Mac recorded a devbox send")
	}
}

func TestRemoteSendNote(t *testing.T) {
	w := newWorld(t)
	xdg(t)
	w.thread("t-run", "", "", "Map Project", "m")
	w.pmsg("t-run", "m1", "user", 1, "a", nil)
	remoteXDG := t.TempDir()
	t.Setenv("FAKE_SSH_XDG", remoteXDG)
	must(t, os.WriteFile(filepath.Join(remoteXDG, "tec-h"), nil, 0o600)) // devbox's list cannot be written
	b := machine(t, "devbox")
	sr, err := b.Send(context.Background(), "t1", "hi")
	if err != nil || sr.Note != sentNote || sr.MessageID != sentMsgID {
		t.Fatalf("send: %+v %v", sr, err)
	}
	must(t, os.Remove(filepath.Join(remoteXDG, "tec-h")))
	must(t, os.MkdirAll(filepath.Join(remoteXDG, "tec-h"), 0o700))
	must(t, os.WriteFile(filepath.Join(remoteXDG, "tec-h", "tec-h-sent.json"), []byte("broken"), 0o600))
	if st := show(t, b, "t-run"); st.SentNote != sentReadNote {
		t.Fatalf("devbox's broken list: %q", st.SentNote)
	}
}

// An older remote still sends its sign-in text under the old name; the UI must still get its sign-in rows.
func TestRemoteOldSignInText(t *testing.T) {
	setup(t)
	old := filepath.Join(t.TempDir(), "old-remote")
	must(t, os.WriteFile(old, []byte("#!/bin/sh\ncat >/dev/null\nprintf '{\"error\":\"sign in to T3 to answer from t3c\"}\\n'\nexit 1\n"), 0o755)) // alias: t3c
	t.Setenv("FAKE_SSH_EXEC", old)
	r := &remote{label: "devbox", bin: defaultRemoteBin, reachable: true}
	if err := r.Answer(context.Background(), "t1", "rq1", map[string]Answer{}); !errors.Is(err, ErrSignIn) {
		t.Fatalf("want ErrSignIn, got %v", err)
	}
}

func TestRemoteStartReply(t *testing.T) {
	setup(t)
	xdg(t)
	b := machine(t, "devbox")
	res, err := b.Start(context.Background(), "/work/a", "go", ModelChoice{"claudeAgent", "m"}, nil)
	if err != nil || res.ThreadID != "mcp:new-thread" {
		t.Fatalf("new reply: %+v %v", res, err)
	}
	old := filepath.Join(t.TempDir(), "old-tec-h")
	must(t, os.WriteFile(old, []byte("#!/bin/sh\ncat >/dev/null\necho '\"mcp:old-thread\"'\n"), 0o755))
	t.Setenv("FAKE_SSH_EXEC", old)
	res, err = b.Start(context.Background(), "/work/a", "go", ModelChoice{"claudeAgent", "m"}, nil)
	if err != nil || res.ThreadID != "mcp:old-thread" || res.Note != "" {
		t.Fatalf("older devbox's bare string: %+v %v", res, err)
	}
}
