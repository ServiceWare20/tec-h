package control

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestContextSaverSkillEmbedded(t *testing.T) {
	if len(ContextSaverSkill) == 0 {
		t.Fatal("embedded skill is empty")
	}
	for _, want := range []string{"\n## custom\n", "\n## auto\n", "Context saver picks:"} {
		if !bytes.Contains(ContextSaverSkill, []byte(want)) {
			t.Errorf("embedded skill lacks %q", want)
		}
	}
	if h := SkillHash(ContextSaverSkill); slices.Contains(ContextSaverShipped, h) {
		t.Errorf("hash %s of the changed skill is listed as an earlier shipped copy", h)
	}
}

func TestSkillHash(t *testing.T) {
	// sha256("abc") = ba7816bf8f01cfea414140de5dae2223...
	if got := SkillHash([]byte("abc")); got != "ba7816bf8f01cfea" {
		t.Errorf("SkillHash(abc) = %q", got)
	}
}

func TestWriteFileAtomic(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a", "SKILL.md")
	if err := WriteFileAtomic(p, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "x" {
		t.Fatalf("read back %q, %v", b, err)
	}
}
