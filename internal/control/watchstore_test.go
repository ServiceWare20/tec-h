package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

// setHome points HOME at a fresh folder and clears the XDG overrides, so paths.Config/State live in it.
func setHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if r, err := filepath.EvalSymlinks(home); err == nil { // macOS: /var → /private/var
		home = r
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	return home
}

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// TestMain lets this test binary act as a second process for the lock tests.
func TestMain(m *testing.M) {
	switch os.Getenv("WATCH_HELPER") {
	case "writer": // UpdateWatch over N rounds with keys prefix-i
		n, _ := strconv.Atoi(os.Getenv("WATCH_ROUNDS"))
		for i := 0; i < n; i++ {
			key := fmt.Sprintf("%s-%d", os.Getenv("WATCH_PREFIX"), i)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			err := UpdateWatch(ctx, func(w *Watch) error { w.Roots[key] = key; return nil })
			cancel()
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
		os.Exit(0)
	case "holder": // take the lock, say so, then sleep until killed
		f, err := os.OpenFile(filepath.Join(paths.State(), "watch.json.lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil || syscall.Flock(int(f.Fd()), syscall.LOCK_EX) != nil {
			os.Exit(1)
		}
		fmt.Println("locked")
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func helper(t *testing.T, mode string, env ...string) *exec.Cmd {
	c := exec.Command(os.Args[0], "-test.run=^$")
	c.Env = append(os.Environ(), append([]string{"WATCH_HELPER=" + mode}, env...)...)
	return c
}

func TestUpdateWatchMergesFromDisk(t *testing.T) {
	setHome(t)
	ctx := context.Background()
	if err := UpdateWatch(ctx, func(w *Watch) error { w.Roots["a"] = "/r1"; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := UpdateWatch(ctx, func(w *Watch) error { w.Roots["b"] = "/r2"; return nil }); err != nil {
		t.Fatal(err)
	}
	w, err := LoadWatch()
	if err != nil {
		t.Fatal(err)
	}
	if w.Roots["a"] != "/r1" || w.Roots["b"] != "/r2" {
		t.Fatalf("roots = %v, want both entries", w.Roots)
	}
	fi, err := os.Stat(filepath.Join(paths.State(), "watch.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("watch.json mode: %v %v", fi, err)
	}
	boom := errors.New("boom")
	if err := UpdateWatch(ctx, func(w *Watch) error { w.Roots["c"] = "x"; return boom }); !errors.Is(err, boom) {
		t.Fatalf("closure error not returned: %v", err)
	}
	if w, _ := LoadWatch(); w.Roots["c"] != "" {
		t.Fatal("a failed closure's change was written")
	}
}

func TestWatchSavePendingThenBaseline(t *testing.T) {
	setHome(t)
	f := filepath.Join(paths.Config(), "fallback.json")
	data := []byte(`{"steps":[]}`)
	err := UpdateWatch(context.Background(), func(w *Watch) error { return w.Save(f, data) })
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(f)
	if err != nil || string(got) != string(data) {
		t.Fatalf("file = %q, %v", got, err)
	}
	w, _ := LoadWatch()
	if w.Baseline[f] != sha(data) || len(w.Pending) != 0 {
		t.Fatalf("baseline %q pending %v, want hash and no pending", w.Baseline[f], w.Pending)
	}
	// A crash after the pending write leaves pending = the new hash: the file is either old or new.
	err = UpdateWatch(context.Background(), func(w *Watch) error {
		w.Pending[f] = "abc"
		return errors.New("crash")
	})
	if err == nil {
		t.Fatal("want the crash error")
	}
}

func TestUpdateWatchRace(t *testing.T) {
	setHome(t)
	if err := os.MkdirAll(paths.State(), 0o700); err != nil {
		t.Fatal(err)
	}
	hook := helper(t, "writer", "WATCH_ROUNDS=200", "WATCH_PREFIX=hook")
	if err := hook.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ { // the serve side, in this process
		key := fmt.Sprintf("serve-%d", i)
		f := filepath.Join(paths.Config(), fmt.Sprintf("f%d.json", i%5))
		data := []byte(key)
		if err := UpdateWatch(context.Background(), func(w *Watch) error {
			w.Roots[key] = key
			return w.Save(f, data)
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := hook.Wait(); err != nil {
		t.Fatalf("hook-side writer: %v", err)
	}
	w, err := LoadWatch()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		for _, k := range []string{fmt.Sprintf("hook-%d", i), fmt.Sprintf("serve-%d", i)} {
			if w.Roots[k] != k {
				t.Fatalf("entry %s lost", k)
			}
		}
	}
	// The compare W.5 makes: every watched file's hash equals its baseline.
	for f, h := range w.Baseline {
		b, err := os.ReadFile(f)
		if err != nil || sha(b) != h {
			t.Fatalf("%s: hash differs from its baseline (alarm)", f)
		}
	}
}

func TestUpdateWatchKilledHolder(t *testing.T) {
	setHome(t)
	if err := os.MkdirAll(paths.State(), 0o700); err != nil {
		t.Fatal(err)
	}
	h := helper(t, "holder")
	out, _ := h.StdoutPipe()
	if err := h.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 6)
	if _, err := out.Read(buf); err != nil || string(buf) != "locked" {
		t.Fatalf("holder did not lock: %q %v", buf, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), HookWatchWait)
	start := time.Now()
	err := UpdateWatch(ctx, func(w *Watch) error { w.Roots["x"] = "x"; return nil })
	cancel()
	if took := time.Since(start); !errors.Is(err, ErrWatchBusy) || took > HookWatchWait+200*time.Millisecond {
		t.Fatalf("live holder: err %v after %v, want ErrWatchBusy within ~500ms", err, took)
	}
	h.Process.Signal(syscall.SIGKILL)
	h.Wait()
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := UpdateWatch(ctx, func(w *Watch) error { w.Roots["x"] = "x"; return nil }); err != nil {
		t.Fatalf("after SIGKILL of the holder: %v", err)
	}
}
