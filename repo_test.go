package main

import (
	"strings"
	"testing"
)

func TestRepoFromModule(t *testing.T) {
	for _, c := range []struct {
		path, repo string
		ok         bool
	}{
		{"github.com/acme/tec-h", "acme/tec-h", true},
		{"github.com/a-1/tec-h", "a-1/tec-h", true},
		{"github.com/" + strings.Repeat("a", 39) + "/tec-h", strings.Repeat("a", 39) + "/tec-h", true},
		{"github.com/" + strings.Repeat("a", 40) + "/tec-h", "", false},
		{"github.com/" + strings.Repeat("a-", 38) + "a/tec-h", "", false},
		{"t3c", "", false},
		{"github.com/acme/tec-h/v2", "", false},
		{"github.com/acme/other", "", false},
		{"github.com/-x/tec-h", "", false},
		{"github.com/x-/tec-h", "", false},
		{"github.com/a--b/tec-h", "", false},
		{"github.com/a/b/tec-h", "", false},
		{"gitlab.com/acme/tec-h", "", false},
		{"github.com//tec-h", "", false},
		{"", "", false},
	} {
		if repo, ok := repoFromModule(c.path); repo != c.repo || ok != c.ok {
			t.Errorf("repoFromModule(%q) = %q, %v; want %q, %v", c.path, repo, ok, c.repo, c.ok)
		}
	}
}
