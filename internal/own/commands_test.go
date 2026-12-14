package own

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/agentenv"
)

// fakeProbeClaude writes a fake `claude` shell script into a temp folder. It dumps its argv (one per
// line), env and every stdin line into dump, answers the first stdin line with the file `out`, then logs
// stdin until EOF. With `hang` present it never answers, with a grandchild in its process group.
func fakeProbeClaude(t *testing.T, out []byte) (cfg Config, dump string) {
	t.Helper()
	dump = t.TempDir()
	if err := os.WriteFile(filepath.Join(dump, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nd='" + dump + "'\n" + `echo $$ > "$d/pid"
printf '%s\n' "$@" > "$d/argv"
env > "$d/env"
IFS= read -r l
printf '%s\n' "$l" > "$d/stdin"
if [ -e "$d/hang" ]; then sleep 3600 & wait; fi
cat "$d/out"
cat >> "$d/stdin"
`
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return Config{Bin: bin}, dump
}

func fixtureBytes(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/hand/claude-init-commands.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestClaudeCommandsFromInit(t *testing.T) {
	cfg, _ := fakeProbeClaude(t, fixtureBytes(t))
	got, err := ClaudeCommands(context.Background(), cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want := []Command{
		{Name: "compact", Description: "Clear conversation history but keep a summary in context", Hint: "<optional custom summarization instructions>", Enabled: true},
		{Name: "review", Description: "Review a pull request", Enabled: true},
		{Name: "my-skill", Description: "A user skill (user)", Enabled: true},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestClaudeCommandsNoPromptSent(t *testing.T) {
	cfg, dump := fakeProbeClaude(t, fixtureBytes(t))
	if _, err := ClaudeCommands(context.Background(), cfg, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	lines := readLines(t, filepath.Join(dump, "stdin"))
	if len(lines) != 1 {
		t.Fatalf("stdin lines %q, want only initialize", lines)
	}
	var m struct {
		Type      string `json:"type"`
		RequestID string `json:"request_id"`
		Request   struct {
			Subtype string `json:"subtype"`
		} `json:"request"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &m); err != nil || m.Type != "control_request" || m.Request.Subtype != "initialize" || m.RequestID != "tec-h-commands" {
		t.Fatalf("stdin line %q", lines[0])
	}
}

func TestClaudeCommandsArgs(t *testing.T) {
	cfg, dump := fakeProbeClaude(t, fixtureBytes(t))
	if _, err := ClaudeCommands(context.Background(), cfg, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	want := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--no-session-persistence", "--settings", `{"disableAllHooks":true}`,
		"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`}
	if got := readLines(t, filepath.Join(dump, "argv")); !slices.Equal(got, want) {
		t.Fatalf("argv %q\nwant %q", got, want)
	}
}

// Must 3: the probe child never looks like it runs inside an agent, and gets the account's home.
func TestProbeEnvNoMarkers(t *testing.T) {
	for _, k := range agentenv.Markers {
		t.Setenv(k, "x")
	}
	t.Setenv("T3CODE_X", "x")
	t.Setenv("TEC_H_CHAT_ID", "x")
	cfg, dump := fakeProbeClaude(t, fixtureBytes(t))
	cfg.Home = t.TempDir()
	if _, err := ClaudeCommands(context.Background(), cfg, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, kv := range readLines(t, filepath.Join(dump, "env")) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for k := range env {
		if slices.Contains(agentenv.Markers, k) || strings.HasPrefix(k, "T3CODE_") || k == "TEC_H_CHAT_ID" || k == "CODEX_HOME" {
			t.Errorf("child env has %s", k)
		}
	}
	if env["CLAUDE_CONFIG_DIR"] != cfg.Home {
		t.Errorf("CLAUDE_CONFIG_DIR %q, want cfg.Home %q", env["CLAUDE_CONFIG_DIR"], cfg.Home)
	}
}

// RF4: a CLI that never answers is stopped at the cap with its whole process group.
func TestClaudeCommandsTimeout(t *testing.T) {
	old := probeLimit
	probeLimit = 3 * time.Second // a loaded -race run needs time to start the fake
	t.Cleanup(func() { probeLimit = old })
	cfg, dump := fakeProbeClaude(t, nil)
	os.WriteFile(filepath.Join(dump, "hang"), nil, 0o600)
	start := time.Now()
	_, err := ClaudeCommands(context.Background(), cfg, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "no answer") {
		t.Fatalf("err %v, want no answer", err)
	}
	if took := time.Since(start); took > 6*time.Second {
		t.Fatalf("took %v", took)
	}
	b, _ := os.ReadFile(filepath.Join(dump, "pid"))
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "probe process group gone", func() bool { return errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) })
}

func TestClaudeCommandsDisabled(t *testing.T) {
	cfg, _ := fakeProbeClaude(t, []byte(`{"type":"control_response","response":{"subtype":"success","request_id":"tec-h-commands","response":{"commands":[]}}}`+"\n"))
	got, err := ClaudeCommands(context.Background(), cfg, t.TempDir())
	if err != nil || len(got) != 0 {
		t.Fatalf("got %+v, %v; want an empty list", got, err)
	}
}

// skillsParams is the fake app-server's log of skills/list params, one JSON line per call.
func skillsParams(t *testing.T, dir string) []string {
	t.Helper()
	return readLines(t, filepath.Join(dir, "skills-params"))
}

func TestCodexSkillsCwd(t *testing.T) {
	dir := lightEnv(t, "")
	cwd := t.TempDir()
	got, err := CodexSkills(context.Background(), Config{}, cwd)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(skillsListParams{Cwds: []string{cwd}})
	if p := skillsParams(t, dir); len(p) != 1 || !jsonEqual(p[0], string(want)) {
		t.Fatalf("params %q, want %s", p, want)
	}
	wantSkills := []Command{
		{Name: "foo", Description: "Short foo", Enabled: true},
		{Name: "", Enabled: true},
		{Name: "imagegen", Description: "Make images", Enabled: false},
	}
	if !slices.Equal(got, wantSkills) {
		t.Fatalf("got %+v\nwant %+v", got, wantSkills)
	}
	real, _ := filepath.EvalSymlinks(cwd)
	if c := calls(t, dir); len(c) != 1 || !strings.HasSuffix(c[0], " cwd="+real) {
		t.Fatalf("calls %q, want one app-server in %s", c, real)
	}
}

func TestLightSkillNamesUnchanged(t *testing.T) {
	dir := lightEnv(t, "")
	names, err := codexSkillNames(context.Background(), Config{})
	if err != nil {
		t.Fatal(err)
	}
	if p := skillsParams(t, dir); len(p) != 1 || !jsonEqual(p[0], `{"cwds":[]}`) {
		t.Fatalf("params %q, want cwds []", p)
	}
	if want := []string{"foo", "", "imagegen"}; !slices.Equal(names, want) { // the blank is dropped by lightRefresh
		t.Fatalf("names %q, want %q", names, want)
	}
}
