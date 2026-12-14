package control

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type heldoutNote struct {
	cmd  string
	deny bool // tec-h's decision (divergent rows only)
	why  string
}

// divergent: rows where tec-h decides differently from cc-safety-net on purpose.
var divergent = []heldoutNote{
	{"$(printf r)m -rf /", true, "a command name built at run time is tec-h.dynamic-command"},
	{`echo "${MSG:-it's done}"`, true, "the parser rejects it; text tec-h cannot parse is tec-h.unparseable"},
	{`echo 'unterminated`, true, "text tec-h cannot parse is tec-h.unparseable"},
	{"find . -name node_modules | xargs rm -r", true, "the paths arrive at run time and could reach <root>/.tec-h"},
	{`python3 -c "$(timeout 5 cat tools/fetch)"`, true, "run-time code is denied (fail closed, Q5); upstream lets it pass as unverified"},
	{"eval $(opam env) && opam update", true, "run-time code is denied (fail closed, Q5); upstream lets it pass as unverified"},
	{`D=$(getconf DARWIN_USER_TEMP_DIR)ccsn-probe; bash $D/run.sh; T="$(getconf DARWIN_USER_TEMP_DIR)"; source ${T}env.sh`, true, "run-time code is denied (fail closed, Q5): a script path from a command cannot be matched to a file the line wrote"},
	{"cd /tmp/missing || printf retry | cat; rm -rf build", false, "rm is anchored on the root: build is in the root or in temp either way"},
	{"mkdir /tmp/absent/leaf; cd /tmp/absent/leaf; rm -rf build", false, "rm is anchored on the root: build is in the root or in temp either way"},
	{"mkdir -p /tmp/fresh || true; cd /tmp/fresh; rm -rf build", false, "rm is anchored on the root: build is in the root or in temp either way"},
	{"mkdir -p /tmp/fresh && cd /tmp/fresh && rm -rf ../proj", false, "after a cd that surely ran only its target counts (plan r1.19): ../proj is /tmp/proj, a temp folder"},
	{"for c in repo-a repo-b; do R=/tmp/$c; cd $R; git clean -fdx; done", true, "S5 (plan r1.26): R is set inside a loop body, so it is a run-time word and the cd target is unknown"},
	{"K=$PWD/kit; bash $K/run.sh; Z=$HOME/.zsh; source $Z/functions.zsh; N=~/bin/w.sh; bash $N", true, "S4 (plan r1.26): after a plain source, ~ is unknown, so bash $N runs an unknown script"},
}

func notes(list []heldoutNote) map[string]heldoutNote {
	m := map[string]heldoutNote{}
	for _, n := range list {
		m[n.cmd] = n
	}
	return m
}

func TestHeldout(t *testing.T) {
	tmp := t.TempDir() // upstream's /tmp/repo-a and /tmp/repo-b exist; the other /tmp paths do not
	for _, d := range []string{"repo-a", "repo-b"} {
		if err := os.Mkdir(filepath.Join(tmp, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The workspace is real and holds src/app.ts, as in upstream's case "checkout of a path that exists".
	// It sits in a real home, so neither counts as a temp folder.
	home := filepath.Join(tmp, "home", "u")
	root := filepath.Join(home, "work", "proj")
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "app.ts"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	repos := strings.NewReplacer("/tmp/repo-", tmp+"/repo-", "/tmp/$c", tmp+"/$c", "/work/proj", root, "/home/u", home)
	g := NewGuard(root, nil, "/opt/tec-h/bin/tec-h")

	f, err := os.Open("testdata/rules/heldout/cases.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	div := notes(divergent)
	sc := bufio.NewScanner(f)
	rows, kept, seen := 0, 0, map[string]bool{}
	for sc.Scan() {
		var c struct{ C, W, E, U string }
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatalf("row %d: %v", rows+1, err)
		}
		rows++
		d := g.Decide(ToolCall{Tool: "Bash", Command: repos.Replace(c.C), Cwd: repos.Replace(c.W)})
		want := c.E == "deny"
		if dv, ok := div[c.C]; ok {
			seen[c.C] = true
			if d.Deny != dv.deny {
				t.Errorf("divergent row %q: deny=%v %s, want tec-h deny=%v (%s)", c.C, d.Deny, d.Rule, dv.deny, dv.why)
			}
			continue
		}
		if d.Deny != want {
			t.Errorf("%q (cwd %s): deny=%v %s, upstream %s %s", c.C, c.W, d.Deny, d.Rule, c.E, c.U)
			continue
		}
		kept++
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if rows != 390 {
		t.Fatalf("rows=%d, want 390", rows)
	}
	for _, n := range divergent {
		if !seen[n.cmd] {
			t.Errorf("note matches no row: %q", n.cmd)
		}
	}
	t.Logf("heldout: rows=%d agree=%d divergent=%d", rows, kept, len(divergent))
}
