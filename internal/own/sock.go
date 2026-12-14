package own

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// ServeError is why `tec-h serve` can't start: Msg is setup --check's row, Fix the line under it (R3.D copy).
type ServeError struct{ Msg, Fix string }

func (e *ServeError) Error() string { return e.Msg }

// Stubbed by tests.
var (
	getuid     = os.Getuid
	statFS     = fsType
	passwdHome = func() string {
		if u, err := user.Current(); err == nil {
			return u.HomeDir
		}
		return ""
	}
)

// RunnerRoot is the folder of the runner's socket, lock, store and log: <home>/.local/state/tec-h, where
// home is $HOME, or the uid's passwd entry when HOME is unset or relative (env -i). No other env var moves
// it, so every client with the same HOME (cron, launchd, ssh, env -i) finds the same daemon, and a temp
// HOME keeps serve off the real one (plan §2, R3.Q.F5). "" when there is no absolute home; serve then
// refuses to start.
func RunnerRoot() string {
	home := os.Getenv("HOME")
	if !filepath.IsAbs(home) {
		home = passwdHome()
	}
	if !filepath.IsAbs(home) {
		return ""
	}
	return filepath.Join(home, ".local", "state", "tec-h")
}

// Preflight runs serve's start checks on the runner root without starting it (setup --check).
func Preflight() error {
	root := RunnerRoot()
	if err := checkRoot(root); err != nil {
		return err
	}
	return checkSockLen(root)
}

// tilde writes the user's home as ~, as R3.D's lines do.
func tilde(p string) string {
	if h, err := os.UserHomeDir(); err == nil && h != "" && strings.HasPrefix(p, h+"/") {
		return "~" + p[len(h):]
	}
	return p
}

// checkRoot creates the root 0700 when missing and refuses a link, a folder of another uid, a mode other
// than 0700, or a network disk.
func checkRoot(root string) error {
	if !filepath.IsAbs(root) { // a relative root would differ between a client's cwd and serve's
		return &ServeError{"can't start: tec-h can't find your home folder", "Set HOME to your home folder, then run tec-h setup --check again."}
	}
	cant := func(why, fix string) error { return &ServeError{"can't start: " + tilde(root) + " " + why, fix} }
	fi, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return err
		}
		fi, err = os.Lstat(root)
	}
	if err != nil {
		return err
	}
	switch st, _ := fi.Sys().(*syscall.Stat_t); {
	case fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir():
		return cant("is a link, not a folder", "Replace it with a real folder: rm "+tilde(root)+", then run tec-h setup --check again.")
	case st == nil || int(st.Uid) != getuid():
		return cant("belongs to another user", "Remove or move it, then run tec-h setup --check again; tec-h makes a new one.")
	case fi.Mode().Perm() != 0o700:
		return cant(fmt.Sprintf("is open to other users (mode %04o)", fi.Mode().Perm()),
			"tec-h keeps its socket there and needs it private. Run chmod 700 "+tilde(root)+", then tec-h setup --check again.")
	}
	name, magic, err := statFS(root)
	if err != nil {
		return err
	}
	if n, bad := networkFS(name, magic); bad {
		return cant("is on a network disk ("+n+")",
			"tec-h keeps its chat store there, and that needs a disk of this machine's own. Run tec-h on a machine whose home folder is on its own disk.")
	}
	return nil
}

// networkFS names a network filesystem from darwin's f_fstypename or linux's f_type (SQLite WAL needs one host).
func networkFS(name string, magic int64) (string, bool) {
	switch name {
	case "nfs", "smbfs", "afpfs", "webdav":
		return name, true
	}
	n := map[int64]string{0x6969: "NFS", 0x517B: "SMB", 0xFF534D42: "CIFS", 0xFE534D42: "SMB2"}[magic]
	return n, n != ""
}

func checkSockLen(root string) error {
	if n := len(filepath.Join(root, "run.sock")); n > 100 {
		return &ServeError{fmt.Sprintf("can't start: the socket path is %d bytes; the limit is 100", n),
			"tec-h keeps it at ~/.local/state/tec-h/run.sock, so your home folder's path is too long for it."}
	}
	return nil
}

// lock takes serve.lock for the life of the process; a second serve gets errRunning.
func lock(root string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(root, "serve.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errRunning
		}
		return nil, err
	}
	return f, nil
}

var errRunning = errors.New("tec-h serve is already running")

// listen opens root/run.sock 0600; the caller holds the lock, so a socket left by a dead serve is removed.
func listen(root string) (*net.UnixListener, error) {
	if err := checkSockLen(root); err != nil {
		return nil, err
	}
	p := filepath.Join(root, "run.sock")
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	old := unix.Umask(0o077) // shortcut: process-wide for this instant; serve calls it before any driver starts
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: p, Net: "unix"})
	unix.Umask(old)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(p, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// samePeer reports whether the connected process runs as uid.
func samePeer(c *net.UnixConn, uid int) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	peer := -1
	if err := raw.Control(func(fd uintptr) { peer = peerUID(int(fd)) }); err != nil {
		return false
	}
	return peer >= 0 && peer == uid
}
