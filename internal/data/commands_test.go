package data

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/accounts"
	runner "github.com/ServiceWare20/tec-h/internal/own"
)

// writeCache puts a T3 provider cache at home/.t3/caches/<id>.json and returns the *local reading home.
func writeCache(t *testing.T, home, id, body string) *local {
	t.Helper()
	dir := filepath.Join(home, ".t3", "caches")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, id+".json"), []byte(body), 0o644))
	return &local{dir: filepath.Join(home, ".t3", "userdata")}
}

func inserts(cl CommandList) string {
	var s []string
	for _, c := range cl.Commands {
		s = append(s, c.Insert)
	}
	return strings.Join(s, "|")
}

func TestLocalCommandsClaude(t *testing.T) {
	l := writeCache(t, t.TempDir(), "claudeAgent", `{"driver":"claudeAgent",
		"slashCommands":[{"name":"compact","description":"Compact"},{"name":"review","description":"Review","input":{"hint":"<pr>"}},{"name":"init"}],
		"skills":[{"name":"s1","enabled":true},{"name":"s2","enabled":true}]}`)
	cl, err := l.Commands(context.Background(), "claudeAgent", "/work/a", "")
	if err != nil || cl.Err != "" || cl.Source != "T3" || inserts(cl) != "/compact |/review |/init " || cl.Commands[1].Hint != "<pr>" {
		t.Fatalf("%+v %v", cl, err)
	}
}

func TestLocalCommandsCodex(t *testing.T) {
	l := writeCache(t, t.TempDir(), "codex-2", `{"driver":"codex",
		"slashCommands":[{"name":"compact"},{"name":"review"},{"name":"init"}],
		"skills":[{"name":"pdf","description":"long","shortDescription":"short","enabled":true},{"name":"off","enabled":false}]}`)
	cl, err := l.Commands(context.Background(), "codex-2", "/work/a", "")
	if err != nil || inserts(cl) != "/compact |/review |/init |$pdf " || !cl.Commands[3].Skill || cl.Commands[3].Description != "short" {
		t.Fatalf("%+v %v", cl, err)
	}
}

// A missing cache keeps /compact and says why.
func TestLocalCommandsMissingCache(t *testing.T) {
	l := &local{dir: filepath.Join(t.TempDir(), ".t3", "userdata")}
	cl, err := l.Commands(context.Background(), "claudeAgent", "/work/a", "")
	if err != nil || cl.Err != errT3NoCommands || inserts(cl) != "/compact " {
		t.Fatalf("%+v %v", cl, err)
	}
}

func TestLocalCommandsBadInstance(t *testing.T) {
	home := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(home, ".t3"), 0o755))
	// caches/../x.json is a readable cache: reading it would succeed, so the error proves no read happened
	must(t, os.WriteFile(filepath.Join(home, ".t3", "x.json"), []byte(`{"driver":"claudeAgent","slashCommands":[{"name":"a"}]}`), 0o644))
	l := &local{dir: filepath.Join(home, ".t3", "userdata")}
	if cl, err := l.Commands(context.Background(), "../x", "/work/a", ""); err == nil {
		t.Fatalf("../x accepted: %+v", cl)
	}
}

// stubProbes replaces the own probes; a nil one fails the test when called.
func stubProbes(t *testing.T, claude, codex func(context.Context, runner.Config, string) ([]runner.Command, error)) {
	t.Helper()
	fail := func(context.Context, runner.Config, string) ([]runner.Command, error) {
		t.Fatal("probe called")
		return nil, nil
	}
	if claude == nil {
		claude = fail
	}
	if codex == nil {
		codex = fail
	}
	oc, ox := claudeCommands, codexSkills
	claudeCommands, codexSkills = claude, codex
	t.Cleanup(func() { claudeCommands, codexSkills = oc, ox })
}

func noServe(t *testing.T) func(context.Context, runner.Query, any) error {
	return func(context.Context, runner.Query, any) error { t.Fatal("serve called"); return nil }
}

func TestOwnCommandsLight(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	must(t, accounts.SaveProfile(accounts.Light))
	stubProbes(t, nil, nil)
	o := &ownBackend{call: noServe(t)}
	for _, p := range []string{"claude", "codex:work", "hermes"} {
		if cl, err := o.Commands(context.Background(), p, "/work/a", "c1"); err != nil || cl.Off != OffLight || len(cl.Commands) != 0 {
			t.Errorf("%s: %+v %v", p, cl, err)
		}
	}
}

func TestOwnCommandsProbes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var cwd string
	stubProbes(t, func(_ context.Context, _ runner.Config, dir string) ([]runner.Command, error) {
		cwd = dir
		return []runner.Command{{Name: "review", Hint: "<pr>", Enabled: true}}, nil
	}, func(context.Context, runner.Config, string) ([]runner.Command, error) {
		return []runner.Command{{Name: "pdf", Enabled: true}, {Name: "off"}, {Name: " "}}, nil
	})
	o := &ownBackend{call: noServe(t)}
	ctx := context.Background()
	if cl, err := o.Commands(ctx, "claude", "/work/a", ""); err != nil || cl.Source != "Claude" || inserts(cl) != "/review " || cwd != "/work/a" {
		t.Fatalf("claude: %+v %v %q", cl, err, cwd)
	}
	if cl, err := o.Commands(ctx, "codex", "/work/a", ""); err != nil || cl.Source != "Codex" || inserts(cl) != "/compact |$pdf " {
		t.Fatalf("codex: %+v %v", cl, err)
	}
}

func TestOwnCommandsProbeError(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	// a hung probe is killed at the cap; its own error text does not say so (Codex: "app-server exited")
	hung := func(ctx context.Context, _ runner.Config, _ string) ([]runner.Command, error) {
		<-ctx.Done()
		return nil, errors.New("app-server exited")
	}
	stubProbes(t, hung, hung)
	old := ownProbeCap
	ownProbeCap = 50 * time.Millisecond
	t.Cleanup(func() { ownProbeCap = old })
	o := &ownBackend{call: noServe(t)}
	for _, p := range []string{"claude", "codex"} {
		if cl, err := o.Commands(context.Background(), p, "/work/a", ""); err != nil || cl.Err != "timeout" || inserts(cl) != "/compact " {
			t.Errorf("%s: %+v %v", p, cl, err)
		}
	}
	stubProbes(t, func(context.Context, runner.Config, string) ([]runner.Command, error) {
		return nil, &os.PathError{Op: "fork/exec", Path: "/x/claude", Err: os.ErrNotExist}
	}, nil)
	if cl, _ := o.Commands(context.Background(), "claude", "/work/a", ""); cl.Err != "not found" {
		t.Errorf("missing binary: %+v", cl)
	}
	if ownProbeCap >= remoteCommandsTimeout || 10*time.Second >= remoteCommandsTimeout {
		t.Errorf("the remote verb's timeout %v must exceed the probe cap", remoteCommandsTimeout)
	}
}

func TestOwnCommandsACP(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	stubProbes(t, nil, nil)
	var reply runner.CommandsReply
	var err error
	var got []runner.Query
	o := &ownBackend{call: func(_ context.Context, q runner.Query, out any) error {
		got = append(got, q)
		*out.(*runner.CommandsReply) = reply
		return err
	}}
	ctx := context.Background()
	reply = runner.CommandsReply{OK: true, Commands: []runner.Command{{Name: "plan", Description: "Plan", Hint: "<goal>", Enabled: true}}}
	if cl, e := o.Commands(ctx, "hermes", "/work/a", "c1"); e != nil || cl.Source != "ACP" || inserts(cl) != "/plan " || len(got) != 1 || got[0].Op != "commands" || got[0].ChatID != "c1" {
		t.Fatalf("list: %+v %v %+v", cl, e, got)
	}
	reply = runner.CommandsReply{}
	if cl, e := o.Commands(ctx, "hermes", "/work/a", "c1"); e != nil || cl.Off != OffNoSession {
		t.Fatalf("ok false: %+v %v", cl, e)
	}
	if cl, e := o.Commands(ctx, "hermes", "/work/a", ""); e != nil || cl.Off != OffNoSession || len(got) != 2 {
		t.Fatalf("new chat: %+v %v", cl, e)
	}
	err = errors.New(`unknown request "commands"`)
	if cl, e := o.Commands(ctx, "hermes", "/work/a", "c1"); e != nil || cl.Err != ErrOldServe || len(cl.Commands) != 0 {
		t.Fatalf("older serve: %+v %v", cl, e)
	}
	err = errors.New("serve: boom")
	if cl, e := o.Commands(ctx, "hermes", "/work/a", "c1"); e != nil || cl.Err != "failed" || len(cl.Commands) != 0 {
		t.Fatalf("serve error: %+v %v", cl, e)
	}
}

func TestCommandsDedupeAndClean(t *testing.T) {
	long := strings.Repeat("é", 300)
	cs := finishCommands([]Command{
		{Name: "Foo", Description: "red \x1b[31mtext\x1b[0m\nnext", Hint: "a\x1b]0;title\x07 b"},
		{Name: "foo", Description: "dupe"},
		{Name: "pdf", Skill: true},
		{Name: "  "},
		{Name: long, Description: long},
	})
	if len(cs) != 3 || cs[0].Insert != "/Foo " || cs[0].Description != "red text next" || cs[0].Hint != "a b" || cs[1].Insert != "$pdf " ||
		len([]rune(cs[2].Name)) != 64 || len([]rune(cs[2].Description)) != 200 {
		t.Fatalf("%+v", cs)
	}
}

func TestRemoteCommandsUnknownProject(t *testing.T) {
	e := setup(t)
	writeCache(t, e.home, "claudeAgent", `{"driver":"claudeAgent","slashCommands":[{"name":"review"}]}`)
	if code, out := runVerb(t, `{"verb":"commands","provider":"claudeAgent","project":"/work/nope"}`); code == 0 || !strings.Contains(out, "unknown project") {
		t.Fatalf("unknown project accepted: %d %s", code, out)
	}
	r := &remote{label: "box", bin: defaultRemoteBin, reachable: true}
	ctx := context.Background()
	if cl, err := r.Commands(ctx, "claudeAgent", "/work/a", ""); err != nil || inserts(cl) != "/review " {
		t.Fatalf("over ssh: %+v %v", cl, err)
	}
	// a modified remote's Err, Source and Off are cleaned too
	if cl := cleanList(CommandList{Err: "x\x1b[2Jy", Source: "T3\n", Off: "weird"}); cl.Err != "xy" || cl.Source != "T3" || cl.Off != "" {
		t.Fatalf("remote fields: %+v", cl)
	}
	t.Setenv("FAKE_SSH_EXIT", "1")
	t.Setenv("FAKE_SSH_ERR", "unknown verb commands")
	if _, err := r.Commands(ctx, "claudeAgent", "/work/a", ""); !errors.Is(err, ErrOldRemote) {
		t.Fatalf("older remote: %v", err)
	}
}
