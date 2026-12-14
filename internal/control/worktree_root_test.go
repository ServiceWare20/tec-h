package control

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// wtEnv is a main checkout <home>/proj with a confirmed rules.json protecting secrets/**, and a linked
// worktree <home>/wt made by a real `git worktree add`. HOME holds both, so the temp relaxation never applies.
type wtEnv struct{ home, main, wt string }

const wtRules = "{\n  \"protect\": [\n    {\"id\": \"no-secrets\", \"paths\": [\"secrets/**\", \"secret*\"], \"reason\": \"secrets stay put\"}\n  ]\n}\n"

func wtGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func newWtEnv(t *testing.T) wtEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	home := setHome(t)
	e := wtEnv{home, filepath.Join(home, "proj"), filepath.Join(home, "wt")}
	if err := os.MkdirAll(e.main, 0o700); err != nil {
		t.Fatal(err)
	}
	wtGit(t, e.main, "init", "-q", "-b", "main")
	wtGit(t, e.main, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x")
	wtGit(t, e.main, "worktree", "add", "-q", "-b", "tec-h/abc123", e.wt)
	writeRules(t, e.main, wtRules)
	if g := NewGuard(e.wt, nil, ""); g.inTemp(filepath.Join(e.wt, "build")) {
		t.Fatal("worktree counts as temp: the test would pass vacuously")
	}
	return e
}

func (e wtEnv) decide(t *testing.T, root, cwd, tool string, input preToolInput) (Decision, string) {
	t.Helper()
	input.ToolName, input.Cwd = tool, cwd
	d, source, _ := preToolDecide(context.Background(), root, input)
	return d, source
}

func wtWrite(p string) preToolInput {
	var in preToolInput
	in.ToolInput.FilePath = p
	return in
}

func wtBash(c string) preToolInput {
	var in preToolInput
	in.ToolInput.Command = c
	return in
}

func TestWorktreeProtectGlob(t *testing.T) {
	e := newWtEnv(t)
	d, source := e.decide(t, e.wt, e.wt, "Write", wtWrite(filepath.Join(e.wt, "secrets", "a")))
	if !d.Deny || d.Rule != "no-secrets" {
		t.Errorf("Write <wt>/secrets/a: %+v", d)
	}
	if !strings.HasSuffix(source, " (+rules from "+e.main+")") {
		t.Errorf("source %q lacks the main checkout", source)
	}
}

func TestWorktreeClaudeLocalSettings(t *testing.T) {
	e := newWtEnv(t)
	for _, root := range []string{e.wt, e.main} {
		p := filepath.Join(root, ".claude", "settings.local.json")
		if d, _ := e.decide(t, e.wt, e.wt, "Write", wtWrite(p)); !d.Deny || d.Rule != ruleProtected {
			t.Errorf("Write %s: %+v", p, d)
		}
	}
}

func TestWorktreeRmBuildAllowed(t *testing.T) {
	e := newWtEnv(t)
	for _, c := range []string{"rm -rf build", "rm -rf " + filepath.Join(e.wt, "build")} {
		if d, _ := e.decide(t, e.wt, e.wt, "Bash", wtBash(c)); d.Deny {
			t.Errorf("%s: %+v", c, d)
		}
	}
}

func TestWorktreeMainTecH(t *testing.T) {
	e := newWtEnv(t)
	if d, _ := e.decide(t, e.wt, e.wt, "Write", wtWrite(RulesFile(e.main))); !d.Deny || d.Rule != ruleProtected {
		t.Errorf("Write main rules.json: %+v", d)
	}
	if d, _ := e.decide(t, e.wt, e.wt, "Bash", wtBash("echo '{}' > "+RulesFile(e.main))); !d.Deny {
		t.Errorf("redirect to main rules.json: %+v", d)
	}
}

func TestMainCheckoutPlain(t *testing.T) {
	e := newWtEnv(t)
	if got := MainCheckout(e.wt); got != e.main {
		t.Errorf("real worktree: %q, want %q", got, e.main)
	}
	plain := filepath.Join(e.home, "plain")
	if err := os.MkdirAll(plain, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{e.main, plain} {
		if got := MainCheckout(root); got != root {
			t.Errorf("MainCheckout(%q) = %q", root, got)
		}
	}

	// relative gitdir: and commondir resolve against their own file's folder
	rel := filepath.Join(e.home, "rel")
	admin := filepath.Join(e.main, ".git", "worktrees", "rel")
	wtFile(t, filepath.Join(admin, "commondir"), "../..\n")
	wtFile(t, filepath.Join(admin, "gitdir"), "../../../../rel/.git\n")
	wtFile(t, filepath.Join(rel, ".git"), "gitdir: ../proj/.git/worktrees/rel\n")
	if got := MainCheckout(rel); got != e.main {
		t.Errorf("relative paths: %q, want %q", got, e.main)
	}

	// bad commondir, missing commondir (a submodule), common dir not named .git: today's root
	bad := filepath.Join(e.home, "bad")
	for _, c := range []struct{ gitdir, commondir string }{
		{filepath.Join(e.home, "adm1"), "../nowhere/.git"},
		{filepath.Join(e.home, "adm2"), ""},
		{filepath.Join(e.home, "adm3"), e.home},
	} {
		if c.commondir != "" {
			wtFile(t, filepath.Join(c.gitdir, "commondir"), c.commondir)
		}
		wtFile(t, filepath.Join(bad, ".git"), "gitdir: "+c.gitdir)
		if got := MainCheckout(bad); got != bad {
			t.Errorf("gitdir %s commondir %q: %q", c.gitdir, c.commondir, got)
		}
	}
}

func TestWorktreeRulesUnconfirmed(t *testing.T) {
	e := newWtEnv(t)
	writeRules(t, e.main, `{"off":[{"id":"git.push-force","reason":"planted"}]}`)
	dm, _ := e.decide(t, e.main, e.main, "Write", wtWrite(filepath.Join(e.main, "notes.txt")))
	dw, _ := e.decide(t, e.wt, e.wt, "Write", wtWrite(filepath.Join(e.wt, "notes.txt")))
	if !dm.Deny || dm.Rule != ruleUnconfirmed || dw != dm {
		t.Errorf("main %+v, worktree %+v", dm, dw)
	}
}

func TestWorktreeMainProtectGlob(t *testing.T) {
	e := newWtEnv(t)
	for _, c := range []struct {
		tool string
		in   preToolInput
	}{
		{"Write", wtWrite(filepath.Join(e.main, "secrets", "a"))},
		{"Bash", wtBash("echo x > " + filepath.Join(e.main, "secrets", "a"))},
		{"Bash", wtBash("cp f " + filepath.Join(e.main, "secret*"))},
	} {
		if d, _ := e.decide(t, e.wt, e.wt, c.tool, c.in); !d.Deny || d.Rule != "no-secrets" {
			t.Errorf("%s %+v: %+v", c.tool, c.in.ToolInput, d)
		}
	}
	if d, _ := e.decide(t, e.wt, e.wt, "Write", wtWrite(filepath.Join(e.main, "notes.txt"))); d.Deny {
		t.Errorf("Write <main>/notes.txt: %+v", d)
	}
}

func TestMainCheckoutNoMainRoot(t *testing.T) {
	e := newWtEnv(t)
	if g := NewGuard(e.main, nil, ""); g.mainRoot != "" {
		t.Errorf("mainRoot %q", g.mainRoot)
	}
	d, source := e.decide(t, e.main, e.main, "Write", wtWrite(filepath.Join(e.main, "secrets", "a")))
	if !d.Deny || d.Rule != "no-secrets" || source != "chat" {
		t.Errorf("main chat, main secrets: %+v %q", d, source)
	}
	// a main-checkout chat gains no deny on the worktree's paths
	for _, p := range []string{filepath.Join(e.wt, "secrets", "a"), filepath.Join(e.wt, ".tec-h", "rules.json")} {
		if d, _ := e.decide(t, e.main, e.main, "Write", wtWrite(p)); d.Deny {
			t.Errorf("main chat, Write %s: %+v", p, d)
		}
	}
}

// denyAsBefore: the root's own protect rule and its .tec-h still hold (code-check-R2WT-G-r1 #1).
func (e wtEnv) denyAsBefore(t *testing.T, root, what string) {
	t.Helper()
	for _, c := range []struct{ p, rule string }{
		{filepath.Join(root, "secrets", "a"), "no-secrets"},
		{RulesFile(root), ruleProtected},
	} {
		for _, r := range []string{root, ""} { // chat root, then cwd mode
			d, _, skip := preToolDecide(context.Background(), r, preToolInput{ToolName: "Write", Cwd: root, ToolInput: wtWrite(c.p).ToolInput})
			if skip || !d.Deny || d.Rule != c.rule {
				t.Errorf("%s, root %q: Write %s: %+v skip=%v", what, r, c.p, d, skip)
			}
		}
	}
}

// forge writes the layout git would: <common>/worktrees/x/{gitdir,commondir} and <root>/.git.
func forge(t *testing.T, root, common, backLink string) {
	t.Helper()
	admin := filepath.Join(common, "worktrees", "x")
	wtFile(t, filepath.Join(admin, "commondir"), "../..\n")
	wtFile(t, filepath.Join(admin, "gitdir"), backLink+"\n")
	wtFile(t, filepath.Join(common, "HEAD"), "ref: refs/heads/main\n")
	wtFile(t, filepath.Join(root, ".git"), "gitdir: "+admin+"\n")
}

func TestWorktreeForgedGitFile(t *testing.T) {
	e := newWtEnv(t)
	writeRules(t, e.wt, wtRules) // the worktree's own copy, as a committed rules.json would be
	if d, _ := e.decide(t, e.wt, e.wt, "Write", wtWrite(filepath.Join(e.wt, ".git"))); !d.Deny || d.Rule != ruleProtected {
		t.Errorf("Write <wt>/.git: %+v", d)
	}
	admin := filepath.Join(e.main, ".git", "worktrees", "wt")
	for _, f := range []string{"gitdir", "commondir"} {
		if d, _ := e.decide(t, e.wt, e.wt, "Write", wtWrite(filepath.Join(admin, f))); !d.Deny || d.Rule != ruleProtected {
			t.Errorf("Write admin %s: %+v", f, d)
		}
	}
	// an empty folder with git's layout, back-link and all, and a permissive rules.json
	empty := filepath.Join(e.home, "empty")
	forge(t, e.wt, filepath.Join(empty, ".git"), filepath.Join(e.wt, ".git"))
	writeRules(t, empty, "{}")
	if got := MainCheckout(e.wt); got != empty {
		t.Fatalf("forged layout not taken as a worktree: %q", got)
	}
	e.denyAsBefore(t, e.wt, "forged .git to an empty folder")
}

func TestWorktreeGitFileInNonGitProject(t *testing.T) {
	e := newWtEnv(t)
	p := filepath.Join(e.home, "plainproj")
	writeRules(t, p, wtRules)
	if d, _ := e.decide(t, p, p, "Write", wtWrite(filepath.Join(p, ".git"))); !d.Deny || d.Rule != ruleProtected {
		t.Errorf("Write <p>/.git (absent): %+v", d)
	}
	if d, _ := e.decide(t, p, p, "Bash", wtBash("printf 'gitdir: /x' > .git")); !d.Deny {
		t.Errorf("redirect to <p>/.git: %+v", d)
	}
	wtFile(t, filepath.Join(p, ".git"), "gitdir: "+filepath.Join(e.home, "evil", "y")+"\n")
	wtFile(t, filepath.Join(e.home, "evil", "y", "commondir"), filepath.Join(e.home, "empty2", ".git"))
	e.denyAsBefore(t, p, ".git file in a non-git project")
}

func TestWorktreeForgedBackLink(t *testing.T) {
	e := newWtEnv(t)
	writeRules(t, e.wt, wtRules)
	empty := filepath.Join(e.home, "empty")
	other := filepath.Join(e.home, "other")
	forge(t, e.wt, filepath.Join(empty, ".git"), filepath.Join(other, ".git")) // back-link names another folder
	if got := MainCheckout(e.wt); got != e.wt {
		t.Errorf("back-link to another folder accepted: %q", got)
	}
	// admin dir not <common>/worktrees/<name>
	wtFile(t, filepath.Join(e.home, "adm", "commondir"), filepath.Join(empty, ".git"))
	wtFile(t, filepath.Join(e.home, "adm", "gitdir"), filepath.Join(e.wt, ".git"))
	wtFile(t, filepath.Join(e.wt, ".git"), "gitdir: "+filepath.Join(e.home, "adm"))
	if got := MainCheckout(e.wt); got != e.wt {
		t.Errorf("admin outside <common>/worktrees accepted: %q", got)
	}
	e.denyAsBefore(t, e.wt, "forged back-link")
}

// 9: the checker's chain with real git: --separate-git-dir builds a valid-looking link to <evil>, whose
// rules.json is {}; the root's own rules still apply (tie-break R2WT-G (a)).
func TestWorktreeSepGitDirForge(t *testing.T) {
	for _, repo := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "repo"}[repo], func(t *testing.T) {
			e := newWtEnv(t)
			p, evil := filepath.Join(e.home, "p"), filepath.Join(e.home, "evil")
			writeRules(t, p, wtRules)
			if repo {
				wtGit(t, p, "init", "-q")
			}
			wtFile(t, filepath.Join(evil, ".git", "worktrees", ".keep"), "")
			admin := filepath.Join(evil, ".git", "worktrees", "x")
			wtGit(t, p, "init", "-q", "--separate-git-dir", admin)
			writeRules(t, evil, "{}")
			wtFile(t, filepath.Join(evil, ".git", "HEAD"), "ref: refs/heads/main\n")
			wtFile(t, filepath.Join(admin, "commondir"), "../..")
			wtFile(t, filepath.Join(admin, "gitdir"), filepath.Join(p, ".git"))
			if got := MainCheckout(p); got != evil {
				t.Fatalf("chain not linked: %q", got)
			}
			e.denyAsBefore(t, p, "separate-git-dir forge")
		})
	}
}

// 10: core.bare set through the worktree changes nothing: the link holds and nothing is skipped.
func TestWorktreeCoreBare(t *testing.T) {
	e := newWtEnv(t)
	wtGit(t, e.wt, "config", "core.bare", "true")
	for _, p := range []string{filepath.Join(e.main, "secrets", "a"), filepath.Join(e.wt, "secrets", "a")} {
		for _, root := range []string{e.wt, ""} {
			d, _, skip := preToolDecide(context.Background(), root, preToolInput{ToolName: "Write", Cwd: e.wt, ToolInput: wtWrite(p).ToolInput})
			if skip || !d.Deny || d.Rule != "no-secrets" {
				t.Errorf("root %q, Write %s: %+v skip=%v", root, p, d, skip)
			}
		}
	}
}

// 11: a worktree's own stricter rules still apply next to the main checkout's.
func TestWorktreeStricterOwnRules(t *testing.T) {
	e := newWtEnv(t)
	writeRules(t, e.wt, "{\n  \"protect\": [\n    {\"id\": \"no-secrets\", \"paths\": [\"secrets/**\"], \"reason\": \"secrets stay put\"},\n    {\"id\": \"no-prod\", \"paths\": [\"prod/**\"], \"reason\": \"prod stays put\"}\n  ]\n}\n")
	for _, root := range []string{e.wt, ""} {
		for p, rule := range map[string]string{filepath.Join(e.wt, "prod", "a"): "no-prod", filepath.Join(e.wt, "secrets", "a"): "no-secrets"} {
			d, _, _ := preToolDecide(context.Background(), root, preToolInput{ToolName: "Write", Cwd: e.wt, ToolInput: wtWrite(p).ToolInput})
			if !d.Deny || d.Rule != rule {
				t.Errorf("root %q, Write %s: %+v", root, p, d)
			}
		}
	}
}

// An invalid main checkout rules.json denies writes in the worktree as invalid (code-check-R2WT-G-r3 #2).
func TestWorktreeMainRulesInvalid(t *testing.T) {
	e := newWtEnv(t)
	writeRules(t, e.main, "{not json")
	for _, root := range []string{e.wt, ""} {
		if d, _ := e.decide(t, root, e.wt, "Write", wtWrite(filepath.Join(e.wt, "src", "x"))); !d.Deny || d.Rule != ruleInvalid {
			t.Errorf("root %q: %+v", root, d)
		}
	}
}

// 12: the main checkout's confirmed `off` never switches a pack rule off in the worktree.
func TestWorktreeMainOffNotTaken(t *testing.T) {
	e := newWtEnv(t)
	shown := writeRules(t, e.main, `{"off":[{"id":"git.push-force","reason":"main allows it"}]}`)
	if err := ConfirmRules(context.Background(), e.main, shown); err != nil {
		t.Fatal(err)
	}
	if d, _ := e.decide(t, e.main, e.main, "Bash", wtBash("git push --force")); d.Deny {
		t.Fatalf("main's off not active in main: %+v", d) // the setup must make main allow it
	}
	for _, root := range []string{e.wt, ""} {
		if d, _ := e.decide(t, root, e.wt, "Bash", wtBash("git push --force")); !d.Deny || d.Rule != "git.push-force" {
			t.Errorf("root %q: %+v", root, d)
		}
	}
}

func wtFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}
