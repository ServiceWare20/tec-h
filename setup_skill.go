package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/ServiceWare20/tec-h/internal/control"
)

const skillLabel = "Context saver" // "Context saver skill" is wider than setup's narrowest label column (14)

// stepSkill installs the embedded context-saver skill in every Claude home tec-h's chats read. It never
// overwrites a copy tec-h did not ship (known by hash), and --check or a run with no terminal writes nothing.
func (s *setup) stepSkill() {
	for _, home := range s.claudeHomes() {
		s.skillIn(home)
	}
}

// claudeHomes is ~/.claude (default chats drop CLAUDE_CONFIG_DIR), $CLAUDE_CONFIG_DIR (the shell's claude, T3)
// and each saved Claude account's folder: only folders that exist, one per skills folder after symlinks.
func (s *setup) claudeHomes() []string {
	dirs := []string{filepath.Join(s.home, ".claude"), os.Getenv("CLAUDE_CONFIG_DIR")}
	for _, a := range s.saved {
		if a.Provider == "claude" {
			dirs = append(dirs, a.Dir)
		}
	}
	var homes []string
	seen := map[string]bool{}
	for _, d := range dirs {
		if fi, err := os.Stat(d); d == "" || err != nil || !fi.IsDir() { // no Claude here, no line
			continue
		}
		key, err := filepath.EvalSymlinks(filepath.Join(d, "skills")) // ~/.claude-max/skills may link to ~/.claude/skills
		if err != nil {
			key, _ = filepath.EvalSymlinks(d)
		}
		if !seen[key] {
			seen[key] = true
			homes = append(homes, d)
		}
	}
	return homes
}

func (s *setup) skillIn(home string) {
	path := filepath.Join(home, "skills", "context-saver", "SKILL.md")
	in := " in " + s.tilde(home)
	fi, err := os.Lstat(path)
	var b []byte
	if err == nil && fi.Mode().IsRegular() {
		b, err = os.ReadFile(path)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist) && notFolder(home) != "":
		s.leftAlone(notFolder(home), in)
	case errors.Is(err, fs.ErrNotExist):
		if !s.interactive {
			s.line(markInfo, skillLabel, "skill not installed"+in+"; run `tec-h setup` in a terminal")
			return
		}
		s.line(markInfo, skillLabel, "skill not installed"+in)
		s.fix("tec-h's token-saving modes follow this Claude skill. It would write " + s.tilde(path) + ".")
		if s.yes("Install it?", true) {
			s.writeSkill(path, "skill installed"+in)
		}
	case err != nil:
		s.line(markErr, skillLabel, "could not read "+s.tilde(path)+": "+err.Error())
	case !fi.Mode().IsRegular(): // a link, even a broken one, or a folder: the user's own, never written through
		s.leftAlone(path, in)
	case bytes.Equal(b, control.ContextSaverSkill):
		s.line(markOK, skillLabel, "skill up to date"+in)
	case slices.Contains(control.ContextSaverShipped, control.SkillHash(b)):
		if !s.interactive {
			s.line(markInfo, skillLabel, "skill update ready"+in+"; run `tec-h setup` in a terminal")
			return
		}
		s.line(markInfo, skillLabel, "skill update ready"+in)
		if s.yes("Update it?", true) {
			s.writeSkill(path, "skill updated"+in)
		}
	default:
		s.leftAlone(path, in)
	}
}

// notFolder is skills/ or skills/context-saver/ when it is there but is no folder (a broken link, a file),
// so setup could not make it; "" otherwise.
func notFolder(home string) string {
	for _, d := range []string{filepath.Join(home, "skills"), filepath.Join(home, "skills", "context-saver")} {
		if _, err := os.Lstat(d); err != nil {
			return "" // missing: writeSkill makes it
		}
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			return d
		}
	}
	return ""
}

func (s *setup) leftAlone(path, in string) {
	s.line(markWarn, skillLabel, "your copy"+in+" was changed, so tec-h left it")
	s.fix("To take tec-h's version, delete " + s.tilde(path) + " and run `tec-h setup` again.")
}

// writeSkill writes the skill readable by all (file 0644, new folders 0755); WriteFileAtomic alone gives 0600.
func (s *setup) writeSkill(path, done string) {
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err == nil {
		err = control.WriteFileAtomic(path, control.ContextSaverSkill)
	}
	if err == nil {
		err = os.Chmod(path, 0o644)
	}
	if err != nil {
		s.line(markErr, skillLabel, "could not write "+s.tilde(path)+": "+err.Error())
		return
	}
	s.line(markOK, skillLabel, done)
}
