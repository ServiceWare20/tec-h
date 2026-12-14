package control

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWatchOutside(t *testing.T) {
	dir := t.TempDir()
	own, edited, pend, fresh, gone, absent := filepath.Join(dir, "own"), filepath.Join(dir, "edited"),
		filepath.Join(dir, "pending"), filepath.Join(dir, "fresh"), filepath.Join(dir, "gone"), filepath.Join(dir, "absent")
	for _, f := range []string{own, edited, pend, fresh} {
		if err := os.WriteFile(f, []byte("tec-h wrote "+f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	base, pending := map[string]string{}, map[string]string{}
	for _, f := range []string{own, edited, gone} {
		h, _ := FileHash(own)
		if f != own {
			h, _ = FileHash(f)
		}
		base[f] = h
	}
	base[gone] = "deadbeef"
	pending[pend], _ = FileHash(pend)
	base[pend] = "old"
	os.WriteFile(edited, []byte(`{"consent":{"copy_version":"forged"}}`), 0o600)

	got, err := Outside([]string{own, edited, pend, fresh, gone, absent}, base, pending)
	if err != nil {
		t.Fatal(err)
	}
	// edited: not tec-h's last write; fresh: no baseline at all; gone: deleted. A crash between pending and the
	// write leaves a file matching pending: accepted. absent with no baseline: nothing to compare.
	if want := []string{edited, fresh, gone}; !slices.Equal(got, want) {
		t.Fatalf("Outside = %v, want %v", got, want)
	}
}

func TestFileHashMissing(t *testing.T) {
	if h, err := FileHash(filepath.Join(t.TempDir(), "none")); h != "" || err != nil {
		t.Fatalf("%q %v", h, err)
	}
}
