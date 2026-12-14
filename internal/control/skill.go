package control

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// ContextSaverSkill is the context-saver skill tec-h setup installs at ~/.claude/skills/context-saver/SKILL.md.
//
//go:embed skills/context-saver/SKILL.md
var ContextSaverSkill []byte

// ContextSaverShipped holds the SkillHash of every earlier shipped copy, so setup can tell an old copy from a
// user-edited one. A release that changes the skill appends the old hash.
var ContextSaverShipped = []string{"0a3d7e208b265c98"}

// SkillHash is the first 16 hex digits of the sha256 of b.
func SkillHash(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:8])
}

// WriteFileAtomic writes b to path through a temp file and a rename (0600, folder 0700).
func WriteFileAtomic(path string, b []byte) error { return writeAtomic(path, b) }
