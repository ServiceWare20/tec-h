package main

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/muesli/termenv"

	"github.com/ServiceWare20/tec-h/internal/accounts"
	"github.com/ServiceWare20/tec-h/internal/control"
)

// skillRun runs only stepSkill against a temp HOME with ~/.claude present; it returns the output and the skill path.
func skillRun(t *testing.T, check, interactive bool, answers string, prep func(path string)) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := skillPath(filepath.Join(home, ".claude"))
	if prep != nil {
		prep(path)
	}
	return stepSkillOut(home, check, interactive, answers), path
}

func stepSkillOut(home string, check, interactive bool, answers string, saved ...accounts.Account) string {
	var out bytes.Buffer
	s := &setup{setupOpts: setupOpts{check: check, interactive: interactive && !check}, in: bufio.NewReader(strings.NewReader(answers)),
		out: &out, color: termenv.NewOutput(&out, termenv.WithProfile(termenv.Ascii)), width: 80, home: home, saved: saved}
	s.stepSkill()
	return out.String()
}

func skillPath(claudeHome string) string {
	return filepath.Join(claudeHome, "skills", "context-saver", "SKILL.md")
}

func writeSkill(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readSkill(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// shipOld makes b count as a copy an earlier tec-h shipped, for this test.
func shipOld(t *testing.T, b []byte) {
	saved := control.ContextSaverShipped
	control.ContextSaverShipped = []string{control.SkillHash(b)}
	t.Cleanup(func() { control.ContextSaverShipped = saved })
}

func TestSetupSkillInstallsWhenMissing(t *testing.T) {
	got, path := skillRun(t, false, true, "\n", nil)
	if !bytes.Equal(readSkill(t, path), control.ContextSaverSkill) {
		t.Fatal("installed bytes differ from the embedded skill")
	}
	if !strings.Contains(got, "Install it? [Y/n]") || !strings.Contains(got, "✓ Context saver  skill installed in ~/.claude\n") {
		t.Errorf("output:\n%s", got)
	}
	for p, want := range map[string]os.FileMode{path: 0o644, filepath.Dir(path): 0o755, filepath.Dir(filepath.Dir(path)): 0o755} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s mode %o, want %o", p, fi.Mode().Perm(), want)
		}
	}
}

func TestSetupSkillDeclined(t *testing.T) {
	got, path := skillRun(t, false, true, "n\n", nil)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("wrote the skill after n: %v", err)
	}
	if strings.Contains(got, "✓") {
		t.Errorf("output:\n%s", got)
	}
}

func TestSetupSkillClaudeConfigDir(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", dir) // no ~/.claude: the exported folder is the only Claude home
	stepSkillOut(home, false, true, "y\n")
	if !bytes.Equal(readSkill(t, skillPath(dir)), control.ContextSaverSkill) {
		t.Fatal("not installed under CLAUDE_CONFIG_DIR")
	}
}

// Default chats read ~/.claude (serve drops CLAUDE_CONFIG_DIR), the shell's claude reads the exported folder: both.
func TestSetupSkillBothHomes(t *testing.T) {
	home := t.TempDir()
	other := filepath.Join(home, ".claude-max")
	for _, d := range []string{filepath.Join(home, ".claude"), other} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", other)
	got := stepSkillOut(home, false, true, "\n\n")
	for _, d := range []string{filepath.Join(home, ".claude"), other} {
		if !bytes.Equal(readSkill(t, skillPath(d)), control.ContextSaverSkill) {
			t.Errorf("not installed in %s", d)
		}
	}
	if !strings.Contains(got, "skill installed in ~/.claude\n") || !strings.Contains(got, "skill installed in ~/.claude-max\n") {
		t.Errorf("output:\n%s", got)
	}
}

// ~/.claude-max/skills linked to ~/.claude/skills is one skills folder: one line, one question.
func TestSetupSkillSharedSkillsFolder(t *testing.T) {
	home := t.TempDir()
	other := filepath.Join(home, ".claude-max")
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".claude", "skills"), filepath.Join(other, "skills")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", other)
	if got := stepSkillOut(home, true, false, ""); got != "○ Context saver  skill not installed in ~/.claude; run tec-h setup in a terminal\n" {
		t.Errorf("got %q", got)
	}
}

// A saved Claude account with its own folder reads its own skills folder.
func TestSetupSkillAccountFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	work := filepath.Join(home, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	stepSkillOut(home, false, true, "\n", accounts.Account{Label: "work", Provider: "claude", Dir: work},
		accounts.Account{Label: "cx", Provider: "codex", Dir: home})
	if !bytes.Equal(readSkill(t, skillPath(work)), control.ContextSaverSkill) {
		t.Fatal("not installed in the account's folder")
	}
}

func TestSetupSkillUpToDate(t *testing.T) {
	got, _ := skillRun(t, false, true, "", func(p string) { writeSkill(t, p, control.ContextSaverSkill) })
	if got != "✓ Context saver  skill up to date in ~/.claude\n" {
		t.Errorf("got %q", got)
	}
}

func TestSetupSkillUpdatesShipped(t *testing.T) {
	old := []byte("old tec-h copy\n")
	shipOld(t, old)
	got, path := skillRun(t, true, false, "", func(p string) { writeSkill(t, p, old) })
	if !bytes.Equal(readSkill(t, path), old) || got != "○ Context saver  skill update ready in ~/.claude; run tec-h setup in a terminal\n" {
		t.Fatalf("--check: %q", got)
	}
	got = stepSkillOut(os.Getenv("HOME"), false, true, "n\n")
	if !bytes.Equal(readSkill(t, path), old) || !strings.Contains(got, "Update it? [Y/n]") {
		t.Fatalf("n: %q", got)
	}
	got = stepSkillOut(os.Getenv("HOME"), false, true, "\n")
	if !bytes.Equal(readSkill(t, path), control.ContextSaverSkill) || !strings.HasSuffix(got, "✓ Context saver  skill updated in ~/.claude\n") {
		t.Errorf("got %q", got)
	}
}

func TestSetupSkillKeepsUserCopy(t *testing.T) {
	mine := []byte("my own skill\n")
	got, path := skillRun(t, false, true, "", func(p string) { writeSkill(t, p, mine) })
	if !bytes.Equal(readSkill(t, path), mine) {
		t.Fatal("user copy changed")
	}
	if !strings.Contains(got, "◆ Context saver  your copy in ~/.claude was changed, so tec-h left it\n") ||
		!strings.Contains(got, "delete ~/.claude/skills/context-saver/SKILL.md and") {
		t.Errorf("output:\n%s", got)
	}
}

// A link (to a shipped copy, or dangling) or a folder at the target is the user's: never replaced or written through.
func TestSetupSkillKeepsNonRegular(t *testing.T) {
	old := []byte("old tec-h copy\n")
	shipOld(t, old)
	for name, prep := range map[string]func(t *testing.T, path string) string{
		"link": func(t *testing.T, path string) string {
			dot := filepath.Join(t.TempDir(), "SKILL.md")
			writeSkill(t, dot, old)
			return dot
		},
		"dangling": func(t *testing.T, path string) string { return filepath.Join(t.TempDir(), "gone") },
		"folder":   func(t *testing.T, path string) string { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			var dot string
			got, path := skillRun(t, false, true, "y\ny\n", func(p string) {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if dot = prep(t, p); dot == "" {
					if err := os.Mkdir(p, 0o755); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Symlink(dot, p); err != nil {
					t.Fatal(err)
				}
			})
			fi, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if dot == "" && !fi.IsDir() || dot != "" && fi.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("target replaced: %v", fi.Mode())
			}
			if name == "link" && !bytes.Equal(readSkill(t, dot), old) {
				t.Fatal("wrote through the link")
			}
			if !strings.HasPrefix(got, "◆ Context saver  your copy in ~/.claude was changed") {
				t.Errorf("output:\n%s", got)
			}
		})
	}
}

// A broken skills link: no question, no raw error, the link stays.
func TestSetupSkillBrokenSkillsLink(t *testing.T) {
	got, path := skillRun(t, false, true, "y\n", func(p string) {
		if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(p))), "skills")); err != nil {
			t.Fatal(err)
		}
	})
	if fi, err := os.Lstat(filepath.Dir(filepath.Dir(path))); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("skills link replaced: %v %v", fi, err)
	}
	if !strings.HasPrefix(got, "◆ Context saver  your copy in ~/.claude was changed") || strings.Contains(got, "Install it?") ||
		!strings.Contains(got, "delete ~/.claude/skills and run") {
		t.Errorf("output:\n%s", got)
	}
}

// A first run: claude signs in (making ~/.claude) and the skill lands in that same run.
func TestSetupSkillFirstRun(t *testing.T) {
	e := newFakeEnv(t, "claude")
	got, _ := setupRun(t, false, true, "y\nn\n\nn\n") // sign in, no other account, install, no machine
	if !bytes.Equal(readSkill(t, skillPath(filepath.Join(e.home, ".claude"))), control.ContextSaverSkill) {
		t.Fatalf("no skill after the first run:\n%s", got)
	}
	if strings.Index(got, "tec-h only reports what each account loads") > strings.Index(got, "Context saver") {
		t.Errorf("the account note comes after the skill line:\n%s", got)
	}
}

func TestSetupSkillCheckWritesNothing(t *testing.T) {
	for _, check := range []bool{false, true} { // no terminal; --check, which wins over a terminal
		got, path := skillRun(t, check, check, "y\n", nil)
		if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
			t.Fatalf("wrote under ~/.claude: %v", err)
		}
		if got != "○ Context saver  skill not installed in ~/.claude; run tec-h setup in a terminal\n" {
			t.Errorf("got %q", got)
		}
	}
}

func TestSetupSkillNoClaudeDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "nope"))
	if got := stepSkillOut(home, false, true, "y\n"); got != "" {
		t.Errorf("got %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Errorf("created ~/.claude: %v", err)
	}
}

func TestSetupSkillWriteError(t *testing.T) {
	got, _ := skillRun(t, false, true, "y\n", func(p string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Dir(p), 0o500); err != nil { // a folder setup can't write in
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(filepath.Dir(p), 0o700) })
	})
	if !strings.Contains(got, "✕ Context saver  could not write") {
		t.Errorf("output:\n%s", got)
	}
}

func TestSaverLevelsCustomAuto(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if err := os.MkdirAll(filepath.Join(cfg, "tec-h"), 0o700); err != nil {
		t.Fatal(err)
	}
	modes := `{"chats":{"a":[{"skill":"context-saver=custom:terse","scope":"chat"}],"b":[{"skill":"context-saver=custom:terse,head-tail","scope":"chat"}],"c":[{"skill":"context-saver=auto","scope":"chat"}]}}`
	if err := os.WriteFile(filepath.Join(cfg, "tec-h", "modes.json"), []byte(modes), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := saverLevels(); got != "Context saver Auto on 1 chat, Custom on 2 chats; " {
		t.Errorf("got %q", got)
	}
}
