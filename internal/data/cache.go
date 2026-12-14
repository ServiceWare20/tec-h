package data

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Disk caches are small JSON files under ~/.cache/tec-h, shared by every tec-h process on the machine: the remote
// runs a new `tec-h data` per call, so a cache that lives only in the process starts empty on every call there.
// They hold no secrets: transcript token sums, CLI login states and GitHub repo names.

// cachePath is "" with no home: then nothing is cached, never a relative path in the working folder.
func cachePath(name string) string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return ""
	}
	return filepath.Join(home, ".cache", "tec-h", name+".json")
}

// loadCache fills v from the named cache; a missing or unreadable file leaves v as it was. A file holding
// null sets a map v to nil: callers that write into it check for that.
func loadCache(name string, v any) {
	p := cachePath(name)
	if p == "" {
		return
	}
	if b, err := os.ReadFile(p); err == nil { // tec-h's own file; the transcript sums pass 1 MiB
		_ = json.Unmarshal(b, v)
	}
}

// saveCache writes v through a temp file and a rename, so a reader in another process never sees half a file.
func saveCache(name string, v any) {
	p := cachePath(name)
	if p == "" {
		return
	}
	b, err := json.Marshal(v)
	if err != nil || os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return
	}
	f, err := os.CreateTemp(filepath.Dir(p), name+"-*.tmp")
	if err != nil {
		return
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr != nil || cerr != nil || os.Rename(f.Name(), p) != nil {
		os.Remove(f.Name())
	}
}
