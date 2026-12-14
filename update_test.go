package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type tarEnt struct {
	name, body, link string
	typ              byte
	size             int64 // when non-zero: a body of this many zero bytes
}

func tgz(t *testing.T, ents ...tarEnt) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, e := range ents {
		h := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: 0o755, Linkname: e.link, Size: int64(len(e.body))}
		if e.size > 0 {
			h.Size = e.size
		}
		if e.typ == tar.TypeSymlink || e.typ == tar.TypeLink || e.typ == tar.TypeDir {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.size > 0 {
			if _, err := tw.Write(make([]byte, e.size)); err != nil {
				t.Fatal(err)
			}
		} else if h.Size > 0 {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// goodArchive is what the release build ships: tec-h, install.sh and README.md at the top level.
func goodArchive(t *testing.T) []byte {
	return tgz(t, tarEnt{name: "README.md", typ: tar.TypeReg, body: "readme"},
		tarEnt{name: "install.sh", typ: tar.TypeReg, body: "#!/bin/sh"},
		tarEnt{name: "tec-h", typ: tar.TypeReg, body: "NEW BINARY"})
}

// fakeRelease serves a GitHub-shaped release over TLS: /latest (the API), /download/<tag>/<file>.
type fakeRelease struct {
	tag      string
	archive  []byte
	sums     string        // checksums.txt; empty: the archive's real sha256
	redirect string        // when set, the archive answers 302 to this URL
	hang     bool          // the API never answers
	drip     time.Duration // when set, the archive is sent in 10 pieces this far apart
	status   int           // when set, the API answers this status
	huge     bool          // checksums.txt is 128 MB
	sent     atomic.Int64  // bytes of it the server got out

	mu   sync.Mutex
	hits []string
}

func (f *fakeRelease) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits = append(f.hits, r.URL.Path)
	f.mu.Unlock()
	name := "tec-h_" + f.tag + "_" + "plan9_mips" + ".tar.gz"
	switch r.URL.Path {
	case "/latest":
		if f.hang {
			<-r.Context().Done()
			return
		}
		if f.status != 0 {
			w.WriteHeader(f.status)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"tag_name": f.tag, "name": "whatever"})
	case "/download/" + f.tag + "/checksums.txt":
		if f.huge {
			chunk := bytes.Repeat([]byte("a"), 1<<20)
			for range 2 * maxBinary >> 20 {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				f.sent.Add(int64(len(chunk)))
			}
			return
		}
		s := f.sums
		if s == "" {
			sum := sha256.Sum256(f.archive)
			s = "0000000000000000000000000000000000000000000000000000000000000000  tec-h_" + f.tag + "_linux_amd64.tar.gz\n" + hex.EncodeToString(sum[:]) + "  " + name + "\n"
		}
		fmt.Fprint(w, s)
	case "/download/" + f.tag + "/" + name:
		if f.redirect != "" {
			http.Redirect(w, r, f.redirect, http.StatusFound)
			return
		}
		if f.drip == 0 {
			w.Write(f.archive)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(f.archive)))
		for i := range 10 {
			time.Sleep(f.drip)
			w.Write(f.archive[i*len(f.archive)/10 : (i+1)*len(f.archive)/10])
			w.(http.Flusher).Flush()
		}
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeRelease) downloads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, h := range f.hits {
		if strings.HasPrefix(h, "/download/") {
			n++
		}
	}
	return n
}

// testUpdater installs over <tmp>/bin/tec-h (content "OLD BINARY") from a fake release.
func testUpdater(t *testing.T, f *fakeRelease, version string) (updater, string) {
	t.Helper()
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	tmp, err := filepath.EvalSymlinks(t.TempDir()) // macOS: /var is a link to /private/var
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "bin")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "tec-h")
	if err := os.WriteFile(exe, []byte("OLD BINARY"), 0o755); err != nil {
		t.Fatal(err)
	}
	u := newUpdater(version, "acme/tec-h")
	u.exe, u.argv0, u.goos, u.goarch = exe, exe, "plan9", "mips"
	u.api, u.dl = srv.URL+"/latest", srv.URL+"/download"
	u.hosts = map[string]bool{strings.TrimPrefix(srv.URL, "https://"): true}
	u.transport = srv.Client().Transport
	u.brewPrefix = func() string { return "" }
	u.home = ""
	return u, exe
}

func runU(u updater) (int, string, string) {
	var out, errb bytes.Buffer
	code := u.run(&out, &errb)
	return code, out.String(), errb.String()
}

type failTransport struct{ t *testing.T }

func (f failTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.t.Errorf("network call to %s", r.URL)
	return nil, fmt.Errorf("no network in this test")
}

// A build with no release home (built from source) fails closed: no network, no default owner.
func TestUpdateNoHome(t *testing.T) {
	u := newUpdater("v0.1.0", "")
	u.transport = failTransport{t}
	u.brewPrefix = func() string { t.Error("brew asked"); return "" }
	code, out, errb := runU(u)
	if want := "This tec-h was built from source and has no release page. Install a release with the command in the README.\n"; code != 1 || out != "" || errb != want {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errb)
	}
}

func TestUpdateURLs(t *testing.T) {
	u := newUpdater("v0.1.0", "acme/tec-h")
	if u.api != "https://api.github.com/repos/acme/tec-h/releases/latest" || u.dl != "https://github.com/acme/tec-h/releases/download" {
		t.Fatalf("api %q dl %q", u.api, u.dl)
	}
}

func mustContent(t *testing.T, path, want string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != want {
		t.Fatalf("%s = %q, %v; want %q", path, b, err, want)
	}
}

// noStrays: the binary's folder holds only the names given (no temp file left behind).
func noStrays(t *testing.T, dir string, names ...string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range ents {
		got = append(got, e.Name())
	}
	if strings.Join(got, ",") != strings.Join(names, ",") {
		t.Fatalf("%s holds %v, want %v", dir, got, names)
	}
}

const kept = "Nothing changed; tec-h v0.1.0 is still installed.\n"
const tryLater = "Try again later. If it fails the same way, report it on the tec-h GitHub page.\n"

func TestUpdateNewerInstalls(t *testing.T) {
	f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t)}
	u, exe := testUpdater(t, f, "0.1.0")
	code, out, errs := runU(u)
	want := "Checking the tec-h releases on GitHub…\n" +
		"Updating tec-h v0.1.0 to v0.1.1\n" +
		"  download   tec-h_v0.1.1_plan9_mips.tar.gz\n" +
		"  checksum   matches checksums.txt (sha256)\n" +
		"  installed  " + exe + "\n\n" +
		"Updated: tec-h v0.1.1.\n"
	if code != 0 || out != want || errs != "" {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s\nwant stdout:\n%s", code, out, errs, want)
	}
	mustContent(t, exe, "NEW BINARY")
	if fi, _ := os.Stat(exe); fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode %v, want 0755", fi.Mode())
	}
	noStrays(t, filepath.Dir(exe), "tec-h")
}

func TestUpdateHomeShownAsTilde(t *testing.T) {
	f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t)}
	u, exe := testUpdater(t, f, "v0.1.0")
	u.home = filepath.Dir(filepath.Dir(exe))
	_, out, _ := runU(u)
	if !strings.Contains(out, "  installed  ~/bin/tec-h\n") {
		t.Fatalf("stdout:\n%s", out)
	}
}

func TestUpdateUpToDate(t *testing.T) {
	for _, c := range []struct{ version, tag string }{{"0.1.1", "v0.1.1"}, {"v0.1.1", "v0.1.1"}, {"0.2.0", "v0.1.9"}, {"0.10.0", "v0.9.0"}} {
		f := &fakeRelease{tag: c.tag, archive: goodArchive(t)}
		u, exe := testUpdater(t, f, c.version)
		code, out, errs := runU(u)
		want := "Checking the tec-h releases on GitHub…\ntec-h v" + strings.TrimPrefix(c.version, "v") + " is up to date.\n"
		if code != 0 || out != want || errs != "" {
			t.Fatalf("%v: code %d stdout %q stderr %q", c, code, out, errs)
		}
		if f.downloads() != 0 {
			t.Fatalf("%v: %d downloads, want none", c, f.downloads())
		}
		mustContent(t, exe, "OLD BINARY")
	}
}

func TestUpdateBadChecksum(t *testing.T) {
	f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t)}
	bad := strings.Repeat("ab", 32)
	f.sums = bad + "  tec-h_v0.1.1_plan9_mips.tar.gz\n"
	u, exe := testUpdater(t, f, "0.1.0")
	code, out, errs := runU(u)
	sum := sha256.Sum256(f.archive)
	want := "error: tec-h_v0.1.1_plan9_mips.tar.gz does not match checksums.txt\n" +
		"  expected   " + bad + "\n" +
		"  got        " + hex.EncodeToString(sum[:]) + "\n" + kept + tryLater
	if code != 1 || errs != want || strings.Contains(out, "installed") {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s\nwant:\n%s", code, out, errs, want)
	}
	mustContent(t, exe, "OLD BINARY")
	noStrays(t, filepath.Dir(exe), "tec-h")
}

func TestUpdateChecksumsWithoutTheArchive(t *testing.T) {
	f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t), sums: strings.Repeat("ab", 32) + "  tec-h_v0.1.1_plan9_mips.tar.gz.sig\n"}
	u, exe := testUpdater(t, f, "0.1.0")
	code, _, errs := runU(u)
	if code != 1 || !strings.HasPrefix(errs, "error: the release looks wrong (checksums.txt has no line for tec-h_v0.1.1_plan9_mips.tar.gz).\n"+kept) {
		t.Fatalf("code %d stderr:\n%s", code, errs)
	}
	mustContent(t, exe, "OLD BINARY")
}

func TestUpdateBrew(t *testing.T) {
	f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t)}
	u, exe := testUpdater(t, f, "0.1.0")
	u.brewPrefix = func() string { return filepath.Dir(filepath.Dir(exe)) }
	code, out, errs := runU(u)
	want := "tec-h was installed with Homebrew, so Homebrew updates it:\n  brew upgrade --cask tec-h\nNothing changed.\n"
	if code != 0 || out != want || errs != "" {
		t.Fatalf("code %d stdout %q stderr %q", code, out, errs)
	}
	f.mu.Lock()
	n := len(f.hits)
	f.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d requests, want none", n)
	}
	mustContent(t, exe, "OLD BINARY")
	// a prefix that is only a string prefix of the path is not Homebrew's
	u.brewPrefix = func() string { return filepath.Dir(exe)[:len(filepath.Dir(exe))-1] }
	if code, out, _ := runU(u); code != 0 || strings.Contains(out, "Homebrew") {
		t.Fatalf("sibling prefix taken as Homebrew: %q", out)
	}
}

func TestUpdateDevRefuses(t *testing.T) {
	for _, v := range []string{"dev", "", "v0.1.0-3-g412a7b6-dirty", "412a7b6", "v0.1"} {
		f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t)}
		u, exe := testUpdater(t, f, v)
		code, out, errs := runU(u)
		want := "error: this tec-h is a dev build, so tec-h update cannot tell if a release is newer.\nInstall a release with the command in the README, or rebuild from source.\n"
		if code != 1 || out != "" || errs != want {
			t.Fatalf("%q: code %d stdout %q stderr %q", v, code, out, errs)
		}
		if len(f.hits) != 0 {
			t.Fatalf("%q: requests %v, want none", v, f.hits)
		}
		mustContent(t, exe, "OLD BINARY")
	}
}

func TestUpdateHungServerStops(t *testing.T) {
	if stallLimit != 30*time.Second || runLimit != 10*time.Minute {
		t.Fatalf("stallLimit %v runLimit %v, want 30s and 10m", stallLimit, runLimit)
	}
	f := &fakeRelease{tag: "v0.1.1", hang: true}
	u, exe := testUpdater(t, f, "0.1.0")
	setLimits(t, 200*time.Millisecond, 5*time.Second)
	start := time.Now()
	code, _, errs := runU(u)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
	want := "error: GitHub did not answer in 30 s.\n" + kept + "Check your connection, then run tec-h update again.\n"
	if code != 1 || errs != want {
		t.Fatalf("code %d stderr %q", code, errs)
	}
	mustContent(t, exe, "OLD BINARY")
}

// setLimits shortens the stall and whole-run limits for one test.
func setLimits(t *testing.T, stall, whole time.Duration) {
	s, w := stallLimit, runLimit
	stallLimit, runLimit = stall, whole
	t.Cleanup(func() { stallLimit, runLimit = s, w })
}

func TestUpdateSlowButMovingCompletes(t *testing.T) {
	// the archive arrives in 10 pieces 100 ms apart: 1 s in all, past a 300 ms stall limit, never stalled
	f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t), drip: 100 * time.Millisecond}
	u, exe := testUpdater(t, f, "0.1.0")
	setLimits(t, 300*time.Millisecond, 5*time.Second)
	if code, _, errs := runU(u); code != 0 {
		t.Fatalf("code %d stderr %q", code, errs)
	}
	mustContent(t, exe, "NEW BINARY")
}

func TestUpdateWholeRunCap(t *testing.T) {
	f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t), drip: 100 * time.Millisecond}
	u, exe := testUpdater(t, f, "0.1.0")
	setLimits(t, 5*time.Second, 300*time.Millisecond)
	code, _, errs := runU(u)
	want := "error: the download did not finish in 10 min.\n" + kept + "Check your connection, then run tec-h update again.\n"
	if code != 1 || errs != want {
		t.Fatalf("code %d stderr %q", code, errs)
	}
	mustContent(t, exe, "OLD BINARY")
	noStrays(t, filepath.Dir(exe), "tec-h")
}

func TestUpdateBadTagRefused(t *testing.T) {
	for _, tag := range []string{"v1.2.3/../x", "v1.2.3\x1b[2J", "1.2.3", "v1.2.3-rc1", "v1.2", ""} {
		f := &fakeRelease{tag: tag, archive: goodArchive(t)}
		u, exe := testUpdater(t, f, "0.1.0")
		code, out, errs := runU(u)
		want := fmt.Sprintf("error: the release looks wrong (%q is not a version).\n", tag) + kept + tryLater
		if code != 1 || errs != want || strings.Contains(out, "Updating") {
			t.Fatalf("%q: code %d stdout %q stderr %q", tag, code, out, errs)
		}
		if f.downloads() != 0 {
			t.Fatalf("%q: downloaded with a bad tag: %v", tag, f.hits)
		}
		mustContent(t, exe, "OLD BINARY")
	}
}

func TestUpdateArchiveTakesOnlyTecH(t *testing.T) {
	big := int64(maxBinary + 1)
	for name, a := range map[string][]tarEnt{
		"dotdot and symlink": {{name: "../x", typ: tar.TypeReg, body: "EVIL"}, {name: "tec-h", typ: tar.TypeSymlink, link: "/etc/passwd"}},
		"hardlink":           {{name: "x", typ: tar.TypeReg, body: "EVIL"}, {name: "tec-h", typ: tar.TypeLink, link: "x"}},
		"in a folder":        {{name: "bin/", typ: tar.TypeDir}, {name: "bin/tec-h", typ: tar.TypeReg, body: "EVIL"}},
		"dot slash":          {{name: "./tec-h", typ: tar.TypeReg, body: "EVIL"}},
		"dotdot path":        {{name: "../tec-h", typ: tar.TypeReg, body: "EVIL"}},
		"two of them":        {{name: "tec-h", typ: tar.TypeReg, body: "A"}, {name: "tec-h", typ: tar.TypeReg, body: "B"}},
		"over 64 MB":         {{name: "tec-h", typ: tar.TypeReg, size: big}},
		"none":               {{name: "README.md", typ: tar.TypeReg, body: "r"}},
		"empty":              {{name: "tec-h", typ: tar.TypeReg, body: ""}},
		"non-regular body":   {{name: "tec-h", typ: tar.TypeCont, body: "EVIL"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeRelease{tag: "v0.1.1", archive: tgz(t, a...)}
			u, exe := testUpdater(t, f, "0.1.0")
			code, _, errs := runU(u)
			want := "error: the release looks wrong (the archive has no single file named tec-h).\n" + kept + tryLater
			if code != 1 || !strings.HasSuffix(errs, want) {
				t.Fatalf("code %d stderr %q", code, errs)
			}
			mustContent(t, exe, "OLD BINARY")
			noStrays(t, filepath.Dir(exe), "tec-h")
			noStrays(t, filepath.Dir(filepath.Dir(exe)), "bin")
		})
	}
	// entries other than tec-h are skipped, whatever they are
	f := &fakeRelease{tag: "v0.1.1", archive: tgz(t, tarEnt{name: "../x", typ: tar.TypeReg, body: "EVIL"},
		tarEnt{name: "lnk", typ: tar.TypeSymlink, link: "/etc"}, tarEnt{name: "tec-h", typ: tar.TypeReg, body: "NEW BINARY"})}
	u, exe := testUpdater(t, f, "0.1.0")
	if code, _, errs := runU(u); code != 0 {
		t.Fatalf("code %d stderr %q", code, errs)
	}
	mustContent(t, exe, "NEW BINARY")
	noStrays(t, filepath.Dir(filepath.Dir(exe)), "bin")
}

func TestUpdateRedirectOffList(t *testing.T) {
	// a server the client trusts (httptest servers share one certificate) but whose host:port is not listed
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("EVIL")) }))
	defer other.Close()
	otherHost := strings.TrimPrefix(other.URL, "https://")
	for name, target := range map[string]string{
		"other host": "https://" + otherHost + "/x",
		"plain http": "", // filled below: the listed host over http
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t)}
			u, exe := testUpdater(t, f, "0.1.0")
			host := strings.TrimPrefix(u.dl, "https://")
			host = host[:strings.Index(host, "/")]
			f.redirect = target
			if target == "" {
				f.redirect = "http://" + host + "/x"
			}
			code, out, errs := runU(u)
			ru, _ := url.Parse(f.redirect)
			want := "error: GitHub sent the download to " + ru.Host + ", which tec-h does not download from.\n" + kept + tryLater
			if code != 1 || errs != want || strings.Contains(out, "installed") {
				t.Fatalf("code %d stderr %q want %q", code, errs, want)
			}
			mustContent(t, exe, "OLD BINARY")
		})
	}
}

func TestUpdateRedirectOnList(t *testing.T) {
	// a release asset now redirects to another listed host (r2 #2): followed
	arch := goodArchive(t)
	assets := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(arch) }))
	defer assets.Close()
	f := &fakeRelease{tag: "v0.1.1", archive: arch}
	u, exe := testUpdater(t, f, "0.1.0")
	ah := strings.TrimPrefix(assets.URL, "https://")
	f.redirect = assets.URL + "/asset"
	u.hosts[ah] = true
	if code, _, errs := runU(u); code != 0 {
		t.Fatalf("code %d stderr %q", code, errs)
	}
	mustContent(t, exe, "NEW BINARY")
}

func TestUpdateThroughSymlink(t *testing.T) {
	f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t)}
	u, exe := testUpdater(t, f, "0.1.0")
	link := filepath.Join(filepath.Dir(exe), "t3c")
	if err := os.Symlink("tec-h", link); err != nil {
		t.Fatal(err)
	}
	u.exe, u.argv0 = link, "t3c"
	code, out, errs := runU(u)
	if code != 0 || !strings.Contains(out, "  installed  "+exe+" (t3c still points to it)\n") {
		t.Fatalf("code %d stdout:\n%s\nstderr:\n%s", code, out, errs)
	}
	mustContent(t, exe, "NEW BINARY")
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("t3c is no longer a symlink: %v %v", fi, err)
	}
	if to, _ := os.Readlink(link); to != "tec-h" {
		t.Fatalf("t3c -> %q, want tec-h", to)
	}
	noStrays(t, filepath.Dir(exe), "t3c", "tec-h")
}

func TestUpdateCantWrite(t *testing.T) {
	f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t)}
	u, exe := testUpdater(t, f, "0.1.0")
	dir := filepath.Dir(exe)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	code, out, errs := runU(u)
	want := "error: can't write to " + dir + ": permission denied\n" + kept + "Run the install command from the README again; it installs to ~/.local/bin.\n"
	if code != 1 || errs != want || !strings.Contains(out, "  checksum   matches") {
		t.Fatalf("code %d stdout %q stderr %q", code, out, errs)
	}
	mustContent(t, exe, "OLD BINARY")
}

func TestUpdateDownloadCap(t *testing.T) {
	// a listed host sending 128 MB: the read stops just past 64 MB and the run fails
	f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t), huge: true}
	u, exe := testUpdater(t, f, "0.1.0")
	code, _, errs := runU(u)
	want := "error: the release looks wrong (/download/v0.1.1/checksums.txt is over 64 MB).\n" + kept + tryLater
	if code != 1 || errs != want {
		t.Fatalf("code %d stderr %q", code, errs)
	}
	mustContent(t, exe, "OLD BINARY")
	if n := f.sent.Load(); n > maxBinary+16<<20 {
		t.Fatalf("server got %d MB out: the client read past the cap", n>>20)
	}
}

func TestUpdateUnreachable(t *testing.T) {
	gone := httptest.NewTLSServer(http.NotFoundHandler())
	gone.Close() // its port now refuses connections
	for name, api := range map[string]string{"refused": gone.URL + "/latest", "no such host": "https://tec-h-update-test.invalid/latest"} {
		t.Run(name, func(t *testing.T) {
			u, exe := testUpdater(t, &fakeRelease{tag: "v0.1.1"}, "0.1.0")
			l, _ := url.Parse(api)
			u.api, u.hosts[l.Host] = api, true
			code, _, errs := runU(u)
			want := "error: GitHub could not be reached.\n" + kept + "Check your connection, then run tec-h update again.\n"
			if code != 1 || errs != want {
				t.Fatalf("code %d stderr %q", code, errs)
			}
			mustContent(t, exe, "OLD BINARY")
		})
	}
}

func TestUpdateNot200(t *testing.T) {
	f := &fakeRelease{tag: "v0.1.1", status: http.StatusForbidden}
	u, exe := testUpdater(t, f, "0.1.0")
	code, _, errs := runU(u)
	want := "error: GitHub answered 403 Forbidden for /latest\n" + kept + tryLater
	if code != 1 || errs != want {
		t.Fatalf("code %d stderr %q", code, errs)
	}
	mustContent(t, exe, "OLD BINARY")
}

func TestUpdateFailedRenameLeavesNoTemp(t *testing.T) {
	f := &fakeRelease{tag: "v0.1.1", archive: goodArchive(t)}
	u, exe := testUpdater(t, f, "0.1.0")
	// a non-empty folder where the binary should be: the rename over it fails
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(exe, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, errs := runU(u)
	if code != 1 || !strings.HasPrefix(errs, "error: can't write to "+filepath.Dir(exe)+": ") {
		t.Fatalf("code %d stderr %q", code, errs)
	}
	noStrays(t, filepath.Dir(exe), "tec-h")
}
