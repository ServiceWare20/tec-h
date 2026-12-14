package own

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shortRoot is a runner root short enough for a unix socket path (t.TempDir can pass macOS's 104 bytes).
func shortRoot(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "th")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	d, _ = filepath.EvalSymlinks(d)
	return filepath.Join(d, "tec-h")
}

// The runner root follows HOME; TMPDIR and XDG_* never move it; with HOME unset or relative it is the
// passwd home's (plan §2, R3.Q.F5).
func TestRunnerRootFollowsHome(t *testing.T) {
	pw := "/sentinel-passwd-home"
	saved := passwdHome
	passwdHome = func() string { return pw }
	t.Cleanup(func() { passwdHome = saved })
	t.Setenv("HOME", "/elsewhere")
	want := "/elsewhere/.local/state/tec-h"
	for _, kv := range [][2]string{{"TMPDIR", "/x"}, {"XDG_STATE_HOME", "/y"}, {"XDG_RUNTIME_DIR", "/z"}} {
		t.Setenv(kv[0], kv[1])
		if got := RunnerRoot(); got != want {
			t.Fatalf("%s=%s: RunnerRoot() = %q, want %q", kv[0], kv[1], got, want)
		}
	}
	t.Setenv("HOME", "rel")
	if got := RunnerRoot(); got != pw+"/.local/state/tec-h" {
		t.Fatalf("HOME relative: RunnerRoot() = %q", got)
	}
	os.Unsetenv("HOME")
	if got := RunnerRoot(); got != pw+"/.local/state/tec-h" {
		t.Fatalf("HOME unset: RunnerRoot() = %q", got)
	}
	pw = ""
	if got := RunnerRoot(); got != "" {
		t.Fatalf("no home at all: RunnerRoot() = %q", got)
	}
}

// R3.Q.F5: serve and its client under a temp HOME write nothing under the passwd home (a sentinel here).
func TestServeTempHomeLeavesPasswdHome(t *testing.T) {
	resetHooks(t)
	// Both short (the socket path limit is 100 bytes), so serve on either one would start.
	sentinel, home := filepath.Dir(shortRoot(t)), filepath.Dir(shortRoot(t))
	saved := passwdHome
	passwdHome = func() string { return sentinel }
	t.Cleanup(func() { passwdHome = saved })
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx) }()
	c := NewClient()
	c.Cmd = nil
	waitFor(t, "serve answers", func() bool {
		select {
		case err := <-done:
			t.Fatalf("serve exited: %v", err)
		default:
		}
		_, err := c.Health(ctx)
		return err == nil
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve: %v", err)
	}
	for _, f := range []string{"serve.lock", "state.sqlite", "serve.log"} {
		if _, err := os.Stat(filepath.Join(home, ".local", "state", "tec-h", f)); err != nil {
			t.Errorf("%s not under the temp HOME: %v", f, err)
		}
	}
	if es, _ := os.ReadDir(sentinel); len(es) != 0 {
		t.Fatalf("serve wrote under the passwd home: %v", es)
	}
}

func TestCheckRootRefuses(t *testing.T) {
	msg := func(err error) string {
		var se *ServeError
		if !errors.As(err, &se) || se.Fix == "" {
			t.Fatalf("err = %v, want a ServeError with a fix line", err)
		}
		return se.Msg
	}

	t.Run("created 0700 when missing", func(t *testing.T) {
		root := shortRoot(t)
		if err := checkRoot(root); err != nil {
			t.Fatal(err)
		}
		if fi, _ := os.Stat(root); fi.Mode().Perm() != 0o700 {
			t.Fatalf("mode = %v", fi.Mode())
		}
	})
	t.Run("open to others", func(t *testing.T) {
		root := shortRoot(t)
		os.Mkdir(root, 0o700)
		os.Chmod(root, 0o755)
		if m := msg(checkRoot(root)); !strings.HasSuffix(m, "is open to other users (mode 0755)") {
			t.Fatal(m)
		}
	})
	t.Run("link", func(t *testing.T) {
		root := shortRoot(t)
		real := root + "-real"
		os.Mkdir(real, 0o700)
		os.Symlink(real, root)
		if m := msg(checkRoot(root)); !strings.HasSuffix(m, "is a link, not a folder") {
			t.Fatal(m)
		}
	})
	t.Run("another user", func(t *testing.T) {
		root := shortRoot(t)
		os.Mkdir(root, 0o700)
		uid := getuid
		getuid = func() int { return uid() + 1 }
		defer func() { getuid = uid }()
		if m := msg(checkRoot(root)); !strings.HasSuffix(m, "belongs to another user") {
			t.Fatal(m)
		}
	})
	t.Run("network disk", func(t *testing.T) {
		root := shortRoot(t)
		fs := statFS
		statFS = func(string) (string, int64, error) { return "smbfs", 0, nil }
		defer func() { statFS = fs }()
		if m := msg(checkRoot(root)); !strings.HasSuffix(m, "is on a network disk (smbfs)") || !strings.HasPrefix(m, "can't start: ") {
			t.Fatal(m)
		}
	})
}

func TestNetworkFS(t *testing.T) {
	for _, c := range []struct {
		name  string
		magic int64
		want  string
	}{
		{"nfs", 0, "nfs"}, {"smbfs", 0, "smbfs"}, {"afpfs", 0, "afpfs"}, {"webdav", 0, "webdav"},
		{"", 0x6969, "NFS"}, {"", 0x517B, "SMB"}, {"", 0xFF534D42, "CIFS"}, {"", 0xFE534D42, "SMB2"},
		{"apfs", 0, ""}, {"", 0xEF53, ""},
	} {
		got, net := networkFS(c.name, c.magic)
		if got != c.want || net != (c.want != "") {
			t.Errorf("networkFS(%q, %#x) = %q, %v; want %q", c.name, c.magic, got, net, c.want)
		}
	}
}

func TestListenSocket(t *testing.T) {
	root := shortRoot(t)
	if err := checkRoot(root); err != nil {
		t.Fatal(err)
	}
	l, err := listen(root)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if fi, _ := os.Stat(filepath.Join(root, "run.sock")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %v", fi.Mode())
	}

	long := filepath.Join(root, strings.Repeat("x", 100))
	os.MkdirAll(long, 0o700)
	if _, err := listen(long); err == nil || !strings.Contains(err.Error(), "the socket path is") {
		t.Fatalf("long path: %v", err)
	}
}

// A peer of another uid is dropped before it can send anything.
func TestPeerUIDChecked(t *testing.T) {
	root := shortRoot(t)
	checkRoot(root)
	l, err := listen(root)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go net.Dial("unix", filepath.Join(root, "run.sock"))
	c, err := l.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !samePeer(c, os.Getuid()) {
		t.Fatal("own uid refused")
	}
	if samePeer(c, os.Getuid()+1) {
		t.Fatal("other uid accepted")
	}
}

// With no absolute home, RunnerRoot is "" and serve refuses rather than use a cwd-relative folder.
func TestCheckRootRefusesRelative(t *testing.T) {
	t.Chdir(t.TempDir()) // a broken check must not leave .local in the package folder
	for _, root := range []string{"", ".local/state/tec-h"} {
		var se *ServeError
		if err := checkRoot(root); !errors.As(err, &se) || se.Msg != "can't start: tec-h can't find your home folder" {
			t.Errorf("checkRoot(%q) = %v", root, err)
		}
	}
	if _, err := os.Stat(".local"); err == nil {
		t.Fatal("a relative root was created")
	}
}
