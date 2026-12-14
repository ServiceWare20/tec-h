package own

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/accounts"
	"github.com/ServiceWare20/tec-h/internal/own/codexproto"
)

// fakeLightEnv makes the test binary a fake `codex` (TestMain): `mcp list --json` prints fakeMCPList,
// `app-server` answers initialize and skills/list (its params appended to <dir>/skills-params). Each call
// is appended to <dir>/calls; the files
// <dir>/mcp-fail (empty, or naming the one CODEX_HOME that fails), <dir>/probe-hang and <dir>/start-fail
// change its answer.
const fakeLightEnv = "TEC_H_FAKE_LIGHT"

const fakeMCPList = `[
 {"name":"x","enabled":true,"transport":{"type":"stdio","command":"true","args":["--token","argsecretvalue"],"env":{"SECRET_X":"envsecretvalue"}}},
 {"name":"y-z","enabled":true,"transport":{"type":"stdio","command":"true","args":[],"env":null}},
 {"name":"","enabled":true,"transport":{"type":"stdio","command":"true"}},
 {"name":"a.b","enabled":true,"transport":{"type":"streamable_http","url":"https://example.invalid/mcp"}},
 {"name":"q\"t","enabled":true,"transport":{"type":"stdio","command":"true"}}
]`

const fakeSkills = `{"data":[{"cwd":"/x","skills":[
 {"name":"foo","description":"Long foo","shortDescription":"Short foo","scope":"user","enabled":true,"path":"/x/skills/foo/SKILL.md"},
 {"name":"","scope":"user","enabled":true,"path":"/x/skills/blank/SKILL.md"},
 {"name":"imagegen","description":"Make images","scope":"system","enabled":false,"path":"/x/skills/.system/imagegen/SKILL.md"}]}]}`

// ghostStderr is codex-cli 0.177.1's stderr for a config naming an unknown MCP server (measured, temp homes).
const ghostStderr = "Error: invalid transport\nin `mcp_servers.ghost`\n\n"

// parseErrorStderr is codex's TOML parse error shape: it quotes the broken config line, value and all.
const parseErrorStderr = "Error: failed to load bootstrap configuration\n\nCaused by:\n    TOML parse error at line 3, column 36\n" +
	"      |\n    3 | env = { TOKEN = \"sk-SECRETVALUE123\" \n      |                                    ^\n    unclosed inline table, expected `}`\n"

const (
	wantClaudeLight = `--strict-mcp-config|--mcp-config|{"mcpServers":{}}|--disable-slash-commands`
	wantMCPArg      = `mcp_servers={"x"={enabled=false},"y-z"={enabled=false},"a.b"={enabled=false},"q\"t"={enabled=false}}`
	wantSkillsArg   = `skills.config=[{name="foo",enabled=false},{name="imagegen",enabled=false}]`
)

func fakeLightCodex(dir string) {
	home, ok := os.LookupEnv("CODEX_HOME")
	if !ok {
		home = "-unset-"
	}
	cwd, _ := os.Getwd()
	if f, err := os.OpenFile(filepath.Join(dir, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintf(f, "%s home=%s pid=%d cwd=%s\n", strings.Join(os.Args[1:], " "), home, os.Getpid(), cwd)
		f.Close()
	}
	has := func(name string) bool { _, err := os.Stat(filepath.Join(dir, name)); return err == nil }
	switch {
	case slices.Equal(os.Args[1:], []string{"mcp", "list", "--json"}):
		if b, err := os.ReadFile(filepath.Join(dir, "mcp-fail")); err == nil && (len(b) == 0 || string(b) == home) {
			os.Stderr.WriteString(ghostStderr)
			os.Exit(1)
		}
		if has("mcp-parse-error") {
			os.Stderr.WriteString(parseErrorStderr)
			os.Exit(1)
		}
		if has("mcp-flood") { // over the output cap, then hangs with stdout open
			os.Stdout.WriteString(`[{"name":"` + strings.Repeat("a", 5<<20))
			time.Sleep(time.Hour)
		}
		os.Stdout.WriteString(fakeMCPList)
	case len(os.Args) > 1 && os.Args[1] == "app-server":
		if has("start-fail") {
			os.Stderr.WriteString(ghostStderr)
			os.Exit(1)
		}
		if has("probe-hang") { // with a grandchild in its group, so only a group kill ends it all
			exec.Command("sleep", "3600").Start()
			time.Sleep(time.Hour)
		}
		dec := json.NewDecoder(os.Stdin)
		for {
			var m codexproto.Message
			if dec.Decode(&m) != nil {
				return
			}
			var res string
			switch m.Method {
			case codexproto.MethodInitialize:
				res = `{"userAgent":"tec-h/0.177.1"}`
			case "skills/list":
				if f, err := os.OpenFile(filepath.Join(dir, "skills-params"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
					f.Write(append(m.Params, '\n'))
					f.Close()
				}
				if has("probe-error") {
					b, _ := json.Marshal(codexproto.Message{ID: m.ID, Error: &codexproto.RPCError{Code: -32600, Message: parseErrorStderr}})
					os.Stdout.Write(append(b, '\n'))
					continue
				}
				res = fakeSkills
			default:
				continue
			}
			b, _ := json.Marshal(codexproto.Message{ID: m.ID, Result: json.RawMessage(res)})
			os.Stdout.Write(append(b, '\n'))
		}
	}
}

// lightEnv gives the test its own tec-h config (profile name, or none) and a fake `codex` on PATH, and
// clears the hook's cache. It returns the fake's folder.
func lightEnv(t *testing.T, profile string) string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if profile != "" {
		if err := accounts.SaveProfile(profile); err != nil {
			t.Fatal(err)
		}
	}
	dir, bin := t.TempDir(), t.TempDir()
	script := "#!/bin/sh\n" + fakeLightEnv + "='" + dir + "' exec '" + os.Args[0] + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	light.mu.Lock()
	light.accounts = map[string]*lightAccount{}
	light.mu.Unlock()
	return dir
}

// calls is the fake codex's call log, one line per call.
func calls(t *testing.T, dir string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "calls"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func count(lines []string, prefix string) int {
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func profileHealth(t *testing.T) map[string]any {
	t.Helper()
	b, err := json.Marshal(lightHealth())
	if err != nil {
		t.Fatal(err)
	}
	var h map[string]any
	json.Unmarshal(b, &h)
	return h
}

func shorten(t *testing.T, limit, retry time.Duration) *time.Time {
	t.Helper()
	oldLimit, oldRetry, oldNow := lightLimit, lightRetry, lightNow
	now := time.Now()
	lightLimit, lightRetry, lightNow = limit, retry, func() time.Time { return now }
	t.Cleanup(func() { lightLimit, lightRetry, lightNow = oldLimit, oldRetry, oldNow })
	return &now
}

// TestMain gives the whole package one temp home: no test reaches the real tec-h config, ~/.claude or ~/.codex,
// whatever the shell exports.
func TestOwnTestsUseTempHome(t *testing.T) {
	tmp := os.Getenv("TEC_H_TEST_HOME")
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "CODEX_HOME", "CLAUDE_CONFIG_DIR"} {
		v := os.Getenv(k)
		if rel, err := filepath.Rel(os.TempDir(), v); tmp == "" || v != tmp || err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			t.Fatalf("%s=%q, want the test home %q under %s", k, v, tmp, os.TempDir())
		}
	}
}

func TestLightClaudeArgs(t *testing.T) {
	lightEnv(t, accounts.Light)
	got := lightStart(StartInfo{Provider: "claude", Project: "/p", ChatID: "c1"})
	if strings.Join(got.Args, "|") != wantClaudeLight || got.ThreadConfig != nil {
		t.Fatalf("claude light extras %q %v, want %s", got.Args, got.ThreadConfig, wantClaudeLight)
	}
}

func TestLightDefaultNoArgs(t *testing.T) {
	for _, profile := range []string{"", accounts.DefaultProfile} {
		dir := lightEnv(t, profile)
		for _, i := range []StartInfo{{Provider: "claude"}, {Provider: "codex", Spawn: true}, {Provider: "codex"}, {Provider: "gemini"}} {
			if got := lightStart(i); got.Args != nil {
				t.Fatalf("profile %q %+v: args %q, want none", profile, i, got.Args)
			}
		}
		if c := calls(t, dir); c != nil {
			t.Fatalf("profile %q: codex called %q", profile, c)
		}
		if h := profileHealth(t); h["name"] != accounts.DefaultProfile || h["error"] != nil {
			t.Fatalf("health %v", h)
		}
	}
}

func TestLightACPAndCodexChatNoArgs(t *testing.T) {
	dir := lightEnv(t, accounts.Light)
	for _, i := range []StartInfo{{Provider: "gemini", Project: "/p"}, {Provider: "codex", Project: "/p", ChatID: "c1"}} {
		if got := lightStart(i); got.Args != nil || got.ThreadConfig != nil {
			t.Fatalf("%+v: extras %+v, want none", i, got)
		}
	}
	if c := calls(t, dir); c != nil {
		t.Fatalf("codex called %q", c)
	}
}

func TestLightCorruptProfile(t *testing.T) {
	dir := lightEnv(t, "")
	cfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "tec-h")
	os.MkdirAll(cfg, 0o700)
	os.WriteFile(filepath.Join(cfg, "profile.json"), []byte("{"), 0o600)
	for _, i := range []StartInfo{{Provider: "claude"}, {Provider: "codex", Spawn: true}} {
		if got := lightStart(i); got.Args != nil {
			t.Fatalf("%+v: args %q, want none", i, got.Args)
		}
	}
	if c := calls(t, dir); c != nil {
		t.Fatalf("codex called %q", c)
	}
	if e, _ := profileHealth(t)["error"].(string); !strings.Contains(e, "profile.json") {
		t.Fatalf("health error %q, want the profile read error", e)
	}
}

func TestLightCodexSpawnArgs(t *testing.T) {
	dir := lightEnv(t, accounts.Light)
	got := lightStart(StartInfo{Provider: "codex", Spawn: true})
	if want := []string{"-c", wantMCPArg, "-c", wantSkillsArg}; !slices.Equal(got.Args, want) {
		t.Fatalf("codex spawn args\n%q\nwant\n%q", got.Args, want)
	}
	h := profileHealth(t)
	hb, _ := json.Marshal(h)
	for _, secret := range []string{"envsecretvalue", "argsecretvalue", "example.invalid"} {
		if strings.Contains(strings.Join(got.Args, " "), secret) || strings.Contains(string(hb), secret) {
			t.Fatalf("%s leaked: args %q health %s", secret, got.Args, hb)
		}
	}
	if h["name"] != accounts.Light || h["error"] != nil || h["claude"] != "mcp off, skills off" ||
		h["codex"] != "default: mcp off (4 servers), skills off (2); a trusted project's own servers and skills stay on" {
		t.Fatalf("health %s", hb)
	}
	c := calls(t, dir)
	if count(c, "mcp list --json") != 1 || count(c, "app-server") != 1 {
		t.Fatalf("calls %q", c)
	}
	// mcp list runs where the app-server runs (serve's folder, no cmd.Dir); the probe in an empty temp folder.
	wd, _ := os.Getwd()
	for _, l := range c {
		cwd := l[strings.Index(l, " cwd=")+5:]
		if strings.HasPrefix(l, "mcp") != (cwd == wd) || strings.HasPrefix(l, "app-server") && !strings.Contains(filepath.Base(cwd), "tec-h-probe") {
			t.Fatalf("call %q, test cwd %s", l, wd)
		}
	}
}

func TestLightCodexMCPListFails(t *testing.T) {
	dir := lightEnv(t, accounts.Light)
	os.WriteFile(filepath.Join(dir, "mcp-fail"), nil, 0o600)
	got := lightStart(StartInfo{Provider: "codex", Spawn: true})
	if want := []string{"-c", wantSkillsArg}; !slices.Equal(got.Args, want) {
		t.Fatalf("args %q, want %q", got.Args, want)
	}
	if e, _ := profileHealth(t)["error"].(string); e != "default: codex mcp list: exit status 1 (an MCP server in the config is unknown)" {
		t.Fatalf("health error %q", e)
	}
}

// codex quotes the broken config line on a parse error: only the exit status and a fixed class reach health.
func TestLightCodexMCPListStderrNotInHealth(t *testing.T) {
	dir := lightEnv(t, accounts.Light)
	os.WriteFile(filepath.Join(dir, "mcp-parse-error"), nil, 0o600)
	lightStart(StartInfo{Provider: "codex", Spawn: true})
	hb, _ := json.Marshal(profileHealth(t))
	if strings.Contains(string(hb), "SECRETVALUE") || strings.Contains(string(hb), "TOKEN") {
		t.Fatalf("config text in health: %s", hb)
	}
	if e, _ := profileHealth(t)["error"].(string); e != "default: codex mcp list: exit status 1 (config parse error)" {
		t.Fatalf("health error %q", e)
	}
}

// The probe's error answer can quote the config too: only a fixed class reaches health.
func TestLightCodexProbeErrorNotInHealth(t *testing.T) {
	dir := lightEnv(t, accounts.Light)
	os.WriteFile(filepath.Join(dir, "probe-error"), nil, 0o600)
	lightStart(StartInfo{Provider: "codex", Spawn: true})
	hb, _ := json.Marshal(profileHealth(t))
	if strings.Contains(string(hb), "SECRETVALUE") || strings.Contains(string(hb), "TOKEN") {
		t.Fatalf("config text in health: %s", hb)
	}
	if e, _ := profileHealth(t)["error"].(string); e != "default: codex skills probe: skills/list answered an error (config parse error)" {
		t.Fatalf("health error %q", e)
	}
}

// Output past the cap ends the lookup at once (its group killed), not at the time limit.
func TestLightCodexMCPListOverCap(t *testing.T) {
	dir := lightEnv(t, accounts.Light)
	os.WriteFile(filepath.Join(dir, "mcp-flood"), nil, 0o600)
	start := time.Now()
	if got := lightStart(StartInfo{Provider: "codex", Spawn: true}); !slices.Equal(got.Args, []string{"-c", wantSkillsArg}) {
		t.Fatalf("args %q", got.Args)
	}
	if took := time.Since(start); took > 7*time.Second {
		t.Fatalf("lookup took %v, want well under the 10 s limit", took)
	}
	if e, _ := profileHealth(t)["error"].(string); e != "default: codex mcp list: unreadable output" {
		t.Fatalf("health error %q", e)
	}
}

// One home's failure stays in health while another home spawns fine; each home has its own line.
func TestLightCodexHealthPerAccount(t *testing.T) {
	dir := lightEnv(t, accounts.Light)
	home := t.TempDir()
	if err := accounts.Save([]accounts.Account{{Label: "work", Provider: "codex", Dir: home}}); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "mcp-fail"), []byte(home), 0o600)
	lightStart(StartInfo{Provider: "codex", Account: "work", Spawn: true})
	lightStart(StartInfo{Provider: "codex", Spawn: true})
	h := profileHealth(t)
	if e, _ := h["error"].(string); !strings.HasPrefix(e, "work: codex mcp list: exit status 1") {
		t.Fatalf("health error %q", e)
	}
	if h["codex"] != "default: mcp off (4 servers), skills off (2); work: mcp off (0 servers), skills off (2); a trusted project's own servers and skills stay on" {
		t.Fatalf("health codex %q", h["codex"])
	}
}

// An app-server start that fails on an MCP name its config no longer holds shows the plan's fix line.
func TestLightCodexStartErrorLine(t *testing.T) {
	dir := lightEnv(t, accounts.Light)
	lightStart(StartInfo{Provider: "codex", Spawn: true})
	os.WriteFile(filepath.Join(dir, "start-fail"), nil, 0o600)
	start := func() error {
		d, err := NewDriver("codex", Config{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			d.Stop(ctx)
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return d.Start(ctx, StartOpts{ChatID: "c1", Cwd: t.TempDir(), Prompt: "hi"})
	}
	if err := start(); err == nil {
		t.Fatal("start with a failing app-server: no error")
	}
	if e, _ := profileHealth(t)["error"].(string); e != "default: Codex can't start under light: an MCP server changed; restart tec-h serve" {
		t.Fatalf("health error %q", e)
	}
	os.Remove(filepath.Join(dir, "start-fail"))
	start() // the app-server now starts (the fake then leaves thread/start unanswered)
	if e := profileHealth(t)["error"]; e != nil {
		t.Fatalf("health error %v after a good start", e)
	}
}

// A probe that never answers is stopped at the limit with its whole process group; the MCP half still applies.
func TestLightCodexProbeHangs(t *testing.T) {
	dir := lightEnv(t, accounts.Light)
	shorten(t, 3*time.Second, time.Minute) // the fake `mcp list` (a -race test binary) needs ~1.5 s to start
	os.WriteFile(filepath.Join(dir, "probe-hang"), nil, 0o600)
	start := time.Now()
	got := lightStart(StartInfo{Provider: "codex", Spawn: true})
	if took := time.Since(start); took > 6*time.Second {
		t.Fatalf("hook took %v", took)
	}
	if want := []string{"-c", wantMCPArg}; !slices.Equal(got.Args, want) {
		t.Fatalf("args %q, want %q", got.Args, want)
	}
	if e, _ := profileHealth(t)["error"].(string); !strings.Contains(e, "skills") {
		t.Fatalf("health error %q", e)
	}
	for _, l := range calls(t, dir) {
		var pid int
		if _, err := fmt.Sscanf(l[strings.Index(l, "pid="):], "pid=%d", &pid); err != nil {
			t.Fatal(err)
		}
		// a killed grandchild is reaped by init a moment later (Linux), so wait briefly for the group to go
		waitFor(t, fmt.Sprintf("process group %d gone (%s)", pid, l), func() bool { return errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) })
	}
}

func TestLightCodexFailureRetriedAfterAMinute(t *testing.T) {
	dir := lightEnv(t, accounts.Light)
	now := shorten(t, 10*time.Second, time.Minute)
	os.WriteFile(filepath.Join(dir, "mcp-fail"), nil, 0o600)
	lightStart(StartInfo{Provider: "codex", Spawn: true})
	os.Remove(filepath.Join(dir, "mcp-fail"))
	*now = now.Add(59 * time.Second)
	if got := lightStart(StartInfo{Provider: "codex", Spawn: true}); len(got.Args) != 2 {
		t.Fatalf("within 1 min: args %q, want the skills -c only", got.Args)
	}
	if c := calls(t, dir); count(c, "mcp list") != 1 {
		t.Fatalf("retried within 1 min: %q", c)
	}
	*now = now.Add(2 * time.Second)
	// After 1 min the retry runs in the background: this start does not wait for it, a later one gets it.
	if got := lightStart(StartInfo{Provider: "codex", Spawn: true}); len(got.Args) != 2 {
		t.Fatalf("start that triggers the retry: args %q, want the cached skills -c only", got.Args)
	}
	waitFor(t, "the retried MCP -c", func() bool {
		return slices.Equal(lightStart(StartInfo{Provider: "codex", Spawn: true}).Args, []string{"-c", wantMCPArg, "-c", wantSkillsArg})
	})
	if c := calls(t, dir); count(c, "mcp list") != 2 || count(c, "app-server") != 1 {
		t.Fatalf("calls %q", c)
	}
	if e := profileHealth(t)["error"]; e != nil {
		t.Fatalf("health error %v after a good retry", e)
	}
}

func TestLightCodexCachedPerAccount(t *testing.T) {
	dir := lightEnv(t, accounts.Light)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { lightStart(StartInfo{Provider: "codex", Spawn: true}) })
	}
	wg.Wait()
	if c := calls(t, dir); count(c, "mcp list") != 1 || count(c, "app-server") != 1 {
		t.Fatalf("calls %q, want one of each", c)
	}
	lightStart(StartInfo{Provider: "codex", Spawn: true}) // a good cache starts no background lookup either
	a := lightHome("", "", false)
	a.mu.Lock()
	busy := a.busy != nil
	a.mu.Unlock()
	if busy {
		t.Fatal("a cached home started a refresh")
	}
}

func TestLightCodexAccountHome(t *testing.T) {
	dir := lightEnv(t, accounts.Light)
	lightStart(StartInfo{Provider: "codex", Spawn: true}) // no accounts.json: the CLI's own home
	home := t.TempDir()
	if err := accounts.Save([]accounts.Account{{Label: "work", Provider: "codex", Dir: home}}); err != nil {
		t.Fatal(err)
	}
	lightStart(StartInfo{Provider: "codex", Account: "work", Spawn: true})
	lightStart(StartInfo{Provider: "codex", Account: accounts.Default, Spawn: true}) // same home as "": cached
	c := calls(t, dir)
	if len(c) != 4 {
		t.Fatalf("calls %q, want 2 per home", c)
	}
	for i, l := range c {
		want := "home=-unset-" // TestMain's inherited CODEX_HOME must not reach the default home
		if i >= 2 {
			want = "home=" + home
		}
		if !strings.Contains(l, want+" ") {
			t.Fatalf("call %d %q, want %s", i, l, want)
		}
	}
}

// Through serve: with light saved, the claude child's argv carries the light flags.
func TestServeLightProfileClaudeArgv(t *testing.T) {
	lightEnv(t, accounts.Light)
	acc, dump := fakeClaudeAccount(t, handClaude+"exit_after_result.jsonl")
	ts := runServer(t, &Server{Accounts: acc})
	ts.call(t, Query{Op: "start", Provider: "claude", Project: projectDir(t), Text: "hi"}, nil)
	var argv []string
	waitFor(t, "fake claude argv", func() bool {
		b, err := os.ReadFile(filepath.Join(dump, "argv.json"))
		return err == nil && json.Unmarshal(b, &argv) == nil
	})
	if !strings.Contains(strings.Join(argv, "|"), wantClaudeLight) {
		t.Fatalf("claude argv %q", argv)
	}
	var h ServeHealth
	ts.call(t, Query{Op: "health"}, &h)
	if p, _ := h.Extras["profile"].(map[string]any); p["name"] != accounts.Light {
		t.Fatalf("health extras %v", h.Extras)
	}
}
