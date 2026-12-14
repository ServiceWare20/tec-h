package keys

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// putFile writes a test fixture, making its folder. Plan check 1.e greps this package for the stdlib one-call writer: Save is the only writer.
func putFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(body); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func saveFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "tec-h", "keys")
	if body != "" {
		putFile(t, p, body)
	}
	return p
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSaveKeepsOtherLines(t *testing.T) {
	p := saveFile(t, "# mine\nchat.new = n\n\n  # x\nquit = q # trailing\n")
	if err := Save(p, map[string][]string{"quit": {"Q"}}, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, p), "# mine\nchat.new = n\n\n  # x\nquit = Q # trailing\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestSaveLaterLineWins(t *testing.T) {
	p := saveFile(t, "quit = q\nchat.new = n\nquit = x\n")
	if err := Save(p, map[string][]string{"quit": {"Q"}}, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, p), "quit = q\nchat.new = n\nquit = Q\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestSaveAppends(t *testing.T) {
	p := saveFile(t, "chat.new = n")
	if err := Save(p, map[string][]string{"quit": {"Q"}}, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, p), "chat.new = n\nquit = Q\n"; got != want {
		t.Errorf("append: got %q want %q", got, want)
	}
	p = saveFile(t, "")
	if err := Save(p, map[string][]string{"quit": {"Q"}}, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, p), "# tec-h keys (edited in tec-h help; your own lines are kept)\nquit = Q\n"; got != want {
		t.Errorf("new file: got %q want %q", got, want)
	}
}

func TestSaveSpaceWord(t *testing.T) {
	p := saveFile(t, "")
	if err := Save(p, map[string][]string{"sidebar.toggle": {" ", "z"}}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readFile(t, p), "\nsidebar.toggle = space, z\n") {
		t.Errorf("got %q", readFile(t, p))
	}
}

func TestSaveModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	p := filepath.Join(dir, "keys")
	if err := Save(p, map[string][]string{"quit": {"Q"}}, nil); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %o", st.Mode().Perm())
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf("file mode %o", st.Mode().Perm())
	}

	p = saveFile(t, "quit = q\n")
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Save(p, map[string][]string{"quit": {"Q"}}, nil); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf("0644 file ends %o", st.Mode().Perm())
	}

	p = saveFile(t, "quit = q\n")
	ro := filepath.Dir(p)
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(ro, 0o700) })
	if err := Save(p, map[string][]string{"quit": {"Q"}}, nil); err == nil {
		t.Error("save into a read-only folder: no error")
	}
	if got := readFile(t, p); got != "quit = q\n" {
		t.Errorf("old file changed: %q", got)
	}
	ents, _ := os.ReadDir(ro)
	if len(ents) != 1 {
		t.Errorf("files left in the folder: %v", ents)
	}
}

func TestSaveDelete(t *testing.T) {
	p := saveFile(t, "quit = q\n# c\nchat.new = n\n  quit = x # mine\n")
	if err := Save(p, nil, []string{"quit"}); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, p), "# c\nchat.new = n\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestSaveRoundTrip(t *testing.T) {
	specs := []Spec{
		{ID: "a", Scopes: []Scope{sc("browse", "chats")}, Default: []string{"a"}},
		{ID: "b", Scopes: []Scope{sc("browse", "chats")}, Default: []string{"b"}},
	}
	for _, set := range []map[string][]string{
		{"a": {"Q"}}, {"a": {"="}}, {"a": {" "}}, {"a": {"alt+backspace"}}, {"a": {"x", "ctrl+x"}}, {"a": {"Q"}, "b": {"="}},
	} {
		p := saveFile(t, "")
		if err := Save(p, set, nil); err != nil {
			t.Fatal(err)
		}
		b, ps := Parse(strings.NewReader(readFile(t, p)), specs, nil)
		if len(ps) > 0 {
			t.Errorf("%v: problems %v", set, ps)
		}
		for id, ks := range set {
			if !reflect.DeepEqual(b[id], ks) {
				t.Errorf("%s: got %q want %q", id, b[id], ks)
			}
		}
	}
}

// Code check S1 r1 #2: a symlinked keys file (dotfiles) stays a link; the edit lands in its target.
func TestSaveThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "tec-h-keys")
	putFile(t, target, "quit = q\n")
	link := filepath.Join(dir, "tec-h", "keys")
	os.MkdirAll(filepath.Dir(link), 0o700)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := Save(link, map[string][]string{"quit": {"Q"}}, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Errorf("keys is no longer a link: %v %v", st, err)
	}
	if got := readFile(t, target); got != "quit = Q\n" {
		t.Errorf("target %q", got)
	}
	ents, _ := os.ReadDir(filepath.Dir(link))
	if len(ents) != 1 {
		t.Errorf("files left by the link: %v", ents)
	}
}

// Code check S1 r2: a link whose target does not exist yet stays a link; Save creates the target, 0600.
func TestSaveThroughDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "dotfiles"), 0o700)
	link := filepath.Join(dir, "tec-h", "keys")
	os.MkdirAll(filepath.Dir(link), 0o700)
	if err := os.Symlink("../dotfiles/tec-h-keys", link); err != nil { // relative, as dotfile managers write them
		t.Fatal(err)
	}
	if err := Save(link, map[string][]string{"quit": {"Q"}}, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Errorf("keys is no longer a link: %v", err)
	}
	target := filepath.Join(dir, "dotfiles", "tec-h-keys")
	if got := readFile(t, target); got != newFileHead+"\nquit = Q\n" {
		t.Errorf("target %q", got)
	}
	if st, _ := os.Stat(target); st.Mode().Perm() != 0o600 {
		t.Errorf("target mode %o", st.Mode().Perm())
	}
}

// Code check S1 r1 #3: a write that fails after its temp file exists leaves no temp file.
func TestSaveFailedRenameLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "keys")
	putFile(t, filepath.Join(p, "inside"), "x") // the path is a folder that is not empty: the rename fails
	if err := writeAtomic(p, []byte("quit = Q\n")); err == nil {
		t.Fatal("rename onto a folder: no error")
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".keys-") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}
}

func TestSaveFileLines(t *testing.T) {
	p := saveFile(t, "# mine\nquit = q\nchat.new = n # c\n\nquit = x\n")
	if got, want := FileLines(p), map[string]int{"quit": 5, "chat.new": 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
	if got := FileLines(filepath.Join(t.TempDir(), "none")); len(got) != 0 {
		t.Errorf("missing file: %v", got)
	}
}

func TestSaveRefusesHashComma(t *testing.T) {
	for _, k := range []string{"#", ","} {
		p := saveFile(t, "quit = q\n")
		if err := Save(p, map[string][]string{"quit": {k}}, nil); !errors.Is(err, ErrKeyNotStorable) {
			t.Errorf("%s: err %v", k, err)
		}
		if got := readFile(t, p); got != "quit = q\n" {
			t.Errorf("%s: file changed: %q", k, got)
		}
	}
}
