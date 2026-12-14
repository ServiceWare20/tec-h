package main

// tec-h update (plan R3.S3): replace this binary with the latest GitHub release, the way
// scripts/install.sh installs (a temp file in the same folder, then a rename). Stdlib only; run only on
// request, never in the background (B-Q4). Credit: the UX follows pi's `update` and opencode's upgrade.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// A request fails when connecting, the headers or the body stall for stallLimit; the whole run is capped at runLimit.
// Vars so tests can shorten them.
var (
	stallLimit = 30 * time.Second
	runLimit   = 10 * time.Minute
)

var errStalled = &updateError{"GitHub did not answer in 30 s.", hintTimeout}

const maxBinary = 64 << 20 // the tec-h entry, and the archive download

// tagRe is the only form a tag may have before it goes into a URL or a file name.
var (
	tagRe = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
	hexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type updater struct {
	version, exe, argv0, goos, goarch, home string
	repo                                    string // "<owner>/tec-h"; "" for a build from source, which has no release page
	api, dl                                 string // the latest-release API URL; the base of release downloads
	hosts                                   map[string]bool
	transport                               http.RoundTripper // nil: http.DefaultTransport
	brewPrefix                              func() string
}

func newUpdater(version, repo string) updater {
	exe, _ := os.Executable()
	home, _ := os.UserHomeDir()
	return updater{version: version, exe: exe, argv0: os.Args[0], goos: runtime.GOOS, goarch: runtime.GOARCH, home: home, repo: repo,
		api: "https://api.github.com/repos/" + repo + "/releases/latest",
		dl:  "https://github.com/" + repo + "/releases/download",
		// a release asset redirects from github.com to one of the last two (plan r2 #2)
		hosts:      map[string]bool{"api.github.com": true, "github.com": true, "objects.githubusercontent.com": true, "release-assets.githubusercontent.com": true},
		brewPrefix: brewPrefix}
}

// runUpdate is `tec-h update`; version is main.version, repo is releaseRepo(). parseArgs refuses arguments, as for data/keys/signout.
func runUpdate(version, repo string, stdout, stderr io.Writer) int {
	return newUpdater(version, repo).run(stdout, stderr)
}

func brewPrefix() string {
	if _, err := exec.LookPath("brew"); err != nil {
		return ""
	}
	out, err := exec.Command("brew", "--prefix").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// updateError is a failure that is shown as is, followed by its hint.
type updateError struct{ msg, hint string }

func (e *updateError) Error() string { return e.msg }

const (
	hintRetry   = "Try again later. If it fails the same way, report it on the tec-h GitHub page."
	hintTimeout = "Check your connection, then run tec-h update again."
	hintWrite   = "Run the install command from the README again; it installs to ~/.local/bin."
)

func looksWrong(what string) error {
	return &updateError{"the release looks wrong (" + what + ").", hintRetry}
}

func (u updater) run(stdout, stderr io.Writer) int {
	if u.repo == "" {
		fmt.Fprintln(stderr, "This tec-h was built from source and has no release page. Install a release with the command in the README.")
		return 1
	}
	cur := "v" + strings.TrimPrefix(u.version, "v")
	if !tagRe.MatchString(cur) {
		fmt.Fprint(stderr, "error: this tec-h is a dev build, so tec-h update cannot tell if a release is newer.\n"+
			"Install a release with the command in the README, or rebuild from source.\n")
		return 1
	}
	// the real binary, so an update run as t3c replaces tec-h and keeps the link
	exe, err := filepath.EvalSymlinks(u.exe)
	if err != nil {
		fmt.Fprintf(stderr, "error: can't find this tec-h: %v\nNothing changed; tec-h %s is still installed.\n", err, cur)
		return 1
	}
	if p := u.brewPrefix(); p != "" && strings.HasPrefix(exe, filepath.Clean(p)+string(filepath.Separator)) {
		fmt.Fprint(stdout, "tec-h was installed with Homebrew, so Homebrew updates it:\n  brew upgrade --cask tec-h\nNothing changed.\n")
		return 0
	}
	fmt.Fprintln(stdout, "Checking the tec-h releases on GitHub…")
	ctx, cancel := context.WithTimeout(context.Background(), runLimit)
	defer cancel()
	if err := u.update(ctx, cur, exe, stdout); err != nil {
		var ue *updateError
		switch {
		case errors.As(err, &ue):
		case errors.Is(err, context.DeadlineExceeded):
			ue = &updateError{"the download did not finish in 10 min.", hintTimeout}
		case errors.As(err, new(*net.OpError)): // a DNS failure in a dial comes wrapped in one too
			ue = &updateError{"GitHub could not be reached.", hintTimeout}
		default:
			ue = &updateError{err.Error(), hintRetry}
		}
		fmt.Fprintf(stderr, "error: %s\nNothing changed; tec-h %s is still installed.\n%s\n", ue.msg, cur, ue.hint)
		return 1
	}
	return 0
}

func (u updater) update(ctx context.Context, cur, exe string, stdout io.Writer) error {
	var rel struct {
		Tag string `json:"tag_name"`
	}
	body, err := u.get(ctx, u.api)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, &rel); err != nil {
		return looksWrong("GitHub's answer is not a release")
	}
	if !tagRe.MatchString(rel.Tag) {
		return looksWrong(strconv.Quote(rel.Tag) + " is not a version")
	}
	if !newer(rel.Tag, cur) {
		fmt.Fprintf(stdout, "tec-h %s is up to date.\n", cur)
		return nil
	}
	fmt.Fprintf(stdout, "Updating tec-h %s to %s\n", cur, rel.Tag)
	name := "tec-h_" + rel.Tag + "_" + u.goos + "_" + u.goarch + ".tar.gz"
	sums, err := u.get(ctx, u.dl+"/"+rel.Tag+"/checksums.txt")
	if err != nil {
		return err
	}
	want := sumFor(sums, name)
	if want == "" {
		return looksWrong("checksums.txt has no line for " + name)
	}
	archive, err := u.get(ctx, u.dl+"/"+rel.Tag+"/"+name)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(archive)
	if got := hex.EncodeToString(sum[:]); got != want {
		return &updateError{fmt.Sprintf("%s does not match checksums.txt\n  expected   %s\n  got        %s", name, want, got), hintRetry}
	}
	bin, err := tecHEntry(archive)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "  download   %s\n  checksum   matches checksums.txt (sha256)\n", name)
	if err := install(bin, exe); err != nil {
		return err
	}
	shown := exe
	if u.home != "" && strings.HasPrefix(exe, u.home+string(filepath.Separator)) {
		shown = "~" + exe[len(u.home):]
	}
	if filepath.Base(u.argv0) == "t3c" { // alias: t3c
		shown += " (t3c still points to it)" // alias: t3c
	}
	// shortcut: no "Running chats finish on …" line until tec-h serve (R3.1.E) can be asked whether it runs
	fmt.Fprintf(stdout, "  installed  %s\n\nUpdated: tec-h %s.\n", shown, rel.Tag)
	return nil
}

// checkURL is the trust boundary for every request and every redirect: https to a listed host only.
func (u updater) checkURL(l *url.URL) error {
	if l.Scheme != "https" || !u.hosts[l.Host] {
		return &updateError{"GitHub sent the download to " + l.Host + ", which tec-h does not download from.", hintRetry}
	}
	return nil
}

func (u updater) get(ctx context.Context, raw string) ([]byte, error) {
	l, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if err := u.checkURL(l); err != nil {
		return nil, err
	}
	c := &http.Client{Transport: u.transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return u.checkURL(r.URL)
	}}
	// the stall timer covers connect and headers, then restarts on every body read that brings bytes
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stalled atomic.Bool
	timer := time.AfterFunc(stallLimit, func() { stalled.Store(true); cancel() })
	defer timer.Stop()
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "tec-h-update")
	resp, err := c.Do(req)
	if err != nil {
		if stalled.Load() {
			return nil, errStalled
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub answered %s for %s", resp.Status, l.Path)
	}
	b, err := io.ReadAll(io.LimitReader(movingReader{resp.Body, timer}, maxBinary+1))
	if err != nil && stalled.Load() {
		return nil, errStalled
	}
	if err == nil && len(b) > maxBinary {
		err = looksWrong(l.Path + " is over 64 MB")
	}
	return b, err
}

// movingReader restarts the stall timer whenever a read brings bytes.
type movingReader struct {
	r     io.Reader
	timer *time.Timer
}

func (m movingReader) Read(p []byte) (int, error) {
	n, err := m.r.Read(p)
	if n > 0 {
		m.timer.Reset(stallLimit)
	}
	return n, err
}

// sumFor is name's sha256 in a goreleaser checksums.txt ("<64 hex>  <name>" lines), or "".
func sumFor(sums []byte, name string) string {
	want := ""
	for _, l := range strings.Split(string(sums), "\n") {
		if h, n, ok := strings.Cut(strings.TrimSpace(l), "  "); ok && n == name && hexRe.MatchString(h) {
			want = h
		}
	}
	return want
}

// newer reports whether tag a is a later version than b (both match tagRe).
func newer(a, b string) bool {
	pa, pb := strings.Split(a[1:], "."), strings.Split(b[1:], ".")
	for i := range 3 {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x > y
		}
	}
	return false
}

// tecHEntry returns the one regular file named exactly tec-h (at most 64 MB); every other entry is skipped.
func tecHEntry(archive []byte) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, looksWrong("the archive is not a .tar.gz")
	}
	tr := tar.NewReader(gz)
	var bin []byte
	n := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, looksWrong("the archive is not a .tar.gz")
		}
		if h.Name != "tec-h" || h.Typeflag != tar.TypeReg {
			continue
		}
		n++
		if h.Size > maxBinary {
			continue
		}
		if bin, err = io.ReadAll(tr); err != nil {
			return nil, looksWrong("the archive is not a .tar.gz")
		}
	}
	if n != 1 || len(bin) == 0 {
		return nil, looksWrong("the archive has no single file named tec-h")
	}
	return bin, nil
}

// install writes bin next to exe under a temp name, then renames it over exe (as scripts/install.sh).
func install(bin []byte, exe string) error {
	dir := filepath.Dir(exe)
	cantWrite := func(err error) error {
		var pe *os.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return &updateError{"can't write to " + dir + ": " + err.Error(), hintWrite}
	}
	f, err := os.CreateTemp(dir, ".tec-h-update-*")
	if err != nil {
		return cantWrite(err)
	}
	tmp := f.Name()
	_, err = f.Write(bin)
	if err == nil {
		err = f.Chmod(0o755)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, exe)
	}
	if err != nil {
		os.Remove(tmp)
		return cantWrite(err)
	}
	return nil
}
