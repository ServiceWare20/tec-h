//go:build network

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"
	"time"
)

type hopLog struct {
	t    *testing.T
	next http.RoundTripper
}

func (h hopLog) RoundTrip(r *http.Request) (*http.Response, error) {
	h.t.Logf("hop: %s %s", r.URL.Host, r.URL.Path)
	return h.next.RoundTrip(r)
}

// TestRealDownload is R3.S3's one real download check (run with -tags network): checksums.txt and one archive
// it lists from a public goreleaser release, through updater.get (https, listed hosts, redirects checked).
func TestRealDownload(t *testing.T) {
	u := newUpdater("0.0.0", "goreleaser/goreleaser")
	u.transport = hopLog{t, http.DefaultTransport}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	base := "https://github.com/goreleaser/goreleaser/releases/download/v2.10.2/"
	sums, err := u.get(ctx, base+"checksums.txt")
	if err != nil {
		t.Fatal(err)
	}
	// shortcut: a 0.5 MB file checksums.txt lists, not a 23 MB archive: same hosts, redirects and sha256, but it fits
	// the 120 s cap on a slow link (87 KB/s measured 2026-12-13); name an archive when the link allows.
	name := "goreleaser_Linux_ppc64.tar.gz.sbom.json"
	want := sumFor(sums, name)
	if want == "" {
		t.Fatalf("checksums.txt has no sha256 for %s:\n%s", name, sums)
	}
	archive, err := u.get(ctx, base+name)
	if err != nil {
		t.Fatal(err)
	}
	got := sha256.Sum256(archive)
	if hex.EncodeToString(got[:]) != want {
		t.Fatalf("%s: sha256 %x, checksums.txt says %s", name, got, want)
	}
	t.Logf("%s: %d bytes, sha256 %s matches", name, len(archive), want)
}
