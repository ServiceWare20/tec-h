package keys

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const newFileHead = "# tec-h keys (edited in tec-h help; your own lines are kept)"

// Save edits the keys file at path in one atomic write: each action in set gets its keys on the line that sets it
// (the later one when there are two), or a line appended at the end; each action in del loses every line.
// Every other line, comment and blank line stays as it was. A key # or , returns ErrKeyNotStorable and writes nothing.
func Save(path string, set map[string][]string, del []string) error {
	for _, ks := range set {
		for _, k := range ks {
			if k == "#" || k == "," {
				return ErrKeyNotStorable
			}
		}
	}
	old, err := os.ReadFile(path)
	var lines []string
	switch {
	case os.IsNotExist(err):
		lines = []string{newFileHead}
	case err != nil:
		return err
	case len(old) > 0:
		lines = strings.Split(strings.TrimSuffix(string(old), "\n"), "\n")
	}
	last := map[string]int{}
	for i, l := range lines {
		if id := lineID(l); id != "" {
			last[id] = i
		}
	}
	var out []string
	for i, l := range lines {
		id := lineID(l)
		if id != "" && contains(del, id) {
			continue
		}
		if ks, ok := set[id]; ok && id != "" && last[id] == i {
			l = editLine(l, id, ks)
		}
		out = append(out, l)
	}
	var added []string
	for id := range set {
		if _, ok := last[id]; !ok {
			added = append(added, id)
		}
	}
	sort.Strings(added)
	for _, id := range added {
		out = append(out, keyLine(id, set[id]))
	}
	return writeAtomic(path, []byte(strings.Join(out, "\n")+"\n"))
}

// FileLines maps each action the keys file at path names to its line number, the later one when there are two
// (the line Save edits). A missing or unreadable file gives none.
func FileLines(path string) map[string]int {
	out := map[string]int{}
	b, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for i, l := range strings.Split(string(b), "\n") {
		if id := lineID(l); id != "" {
			out[id] = i + 1
		}
	}
	return out
}

// lineID is the action a file line sets, "" for a comment, blank or bad line.
func lineID(raw string) string {
	line, _, _ := strings.Cut(raw, "#")
	name, _, ok := strings.Cut(line, "=")
	if !ok {
		return ""
	}
	return strings.TrimSpace(name)
}

func keyLine(id string, ks []string) string {
	if len(ks) == 0 {
		return id + " ="
	}
	words := make([]string, len(ks))
	for i, k := range ks {
		words[i] = show(k)
	}
	return id + " = " + strings.Join(words, ", ")
}

// editLine rewrites one line, keeping its indent and its trailing comment.
func editLine(raw, id string, ks []string) string {
	lead := raw[:len(raw)-len(strings.TrimLeft(raw, " \t"))]
	i := strings.Index(raw, "#")
	if i < 0 {
		return lead + keyLine(id, ks)
	}
	pre := raw[:i]
	gap := pre[len(strings.TrimRight(pre, " \t")):]
	if gap == "" {
		gap = " "
	}
	return lead + keyLine(id, ks) + gap + raw[i:]
}

// writeAtomic writes through a temp file in the same folder and a rename (folder 0700, file 0600), as saveState does.
// A symlinked file is written in its target's folder, so the link stays.
func writeAtomic(path string, b []byte) error {
	if st, err := os.Lstat(path); err == nil && st.Mode()&os.ModeSymlink != 0 {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			path = real
		} else if to, err := os.Readlink(path); err == nil { // the target does not exist yet: create it
			if !filepath.IsAbs(to) {
				to = filepath.Join(filepath.Dir(path), to)
			}
			path = to
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".keys-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
