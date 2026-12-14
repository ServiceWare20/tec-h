package control

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

type preToolEnv struct {
	home, root string
}

func newPreToolEnv(t *testing.T) *preToolEnv {
	t.Helper()
	home := setHome(t)
	root := filepath.Join(home, "proj")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return &preToolEnv{home: home, root: root}
}

// fixture loads a hook payload from testdata and points its cwd at cwd.
func fixture(t *testing.T, name, cwd string, edit func(m map[string]any)) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "rules", name))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(bytes.SplitN(b, []byte("\n"), 2)[0], &m); err != nil {
		t.Fatal(err)
	}
	m["cwd"] = cwd
	if edit != nil {
		edit(m)
	}
	out, _ := json.Marshal(m)
	return out
}

func payload(cwd, tool string, input map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{"session_id": "s-1", "cwd": cwd, "hook_event_name": "PreToolUse",
		"tool_name": tool, "tool_input": input, "tool_use_id": "tu-1"})
	return b
}

type preToolResult struct {
	code           int
	stdout, stderr string
}

// deny reads the JSON deny on stdout: its reason, and whether it is a well-formed PreToolUse deny.
func (r preToolResult) deny() (string, bool) {
	var out map[string]map[string]string
	if json.Unmarshal([]byte(r.stdout), &out) != nil {
		return "", false
	}
	h := out["hookSpecificOutput"]
	return h["permissionDecisionReason"], r.code == 0 && h["hookEventName"] == "PreToolUse" && h["permissionDecision"] == "deny"
}

func runPreTool(args []string, in []byte) preToolResult {
	var out, errb bytes.Buffer
	code := PreTool(args, bytes.NewReader(in), &out, &errb)
	return preToolResult{code, out.String(), errb.String()}
}

func logLines(t *testing.T) []map[string]any {
	t.Helper()
	f, err := os.Open(filepath.Join(paths.State(), "guard-rules.log"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var lines []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("log line %q: %v", sc.Text(), err)
		}
		lines = append(lines, m)
	}
	return lines
}

func TestPreToolFixtures(t *testing.T) {
	e := newPreToolEnv(t)
	args := []string{"--chat", "c-1", "--root", e.root}
	allow := []string{"pre-tool-use.shell.json", "pre-tool-use.apply_patch.json", "pre-tool-use.apply_patch-via-shell.jsonl"}
	for _, name := range allow {
		r := runPreTool(args, fixture(t, name, e.root, nil))
		if r.code != 0 || r.stdout != "" {
			t.Errorf("%s: %+v, want allow (exit 0, no output)", name, r)
		}
	}
	r := runPreTool(args, fixture(t, "pre-tool-use.apply_patch.json", e.root, func(m map[string]any) {
		m["tool_input"] = map[string]any{"command": "*** Begin Patch\n*** Update File: .tec-h/rules.json\n@@\n-a\n+b\n*** End Patch\n"}
	}))
	if reason, ok := r.deny(); !ok || r.code != 0 || !strings.Contains(reason, "tec-h.protected-path") {
		t.Errorf("apply_patch to rules.json: %+v", r)
	}
	r = runPreTool(args, fixture(t, "pre-tool-use.claude-edit.json", e.root, func(m map[string]any) {
		m["tool_input"].(map[string]any)["file_path"] = filepath.Join(e.root, ".tec-h", "rules.json")
	}))
	if reason, ok := r.deny(); !ok || !strings.Contains(reason, reasonState) || !strings.Contains(reason, "ask the owner to change the rule") {
		t.Errorf("Claude Edit of rules.json: %+v", r)
	}
	lines := logLines(t)
	if len(lines) != 5 {
		t.Fatalf("log lines = %d, want 5: %v", len(lines), lines)
	}
	last := lines[4]
	if last["chat"] != "c-1" || last["tool"] != "Edit" || last["tool_use_id"] != "toolu_01AbCdEfGhIjKlMnOpQrStUv" ||
		last["root"] != "chat" || last["rule"] != "tec-h.protected-path" || last["decision"] != "deny" {
		t.Errorf("log line: %v", last)
	}
	// DECISION R2.U Q1: a deny line carries the fixed rule reason (never the command); an allow line none
	if last["reason"] != reasonState {
		t.Errorf("deny log reason = %v, want %q", last["reason"], reasonState)
	}
	if _, ok := lines[0]["reason"]; ok {
		t.Errorf("allow log line has a reason: %v", lines[0])
	}
}

func TestPreToolLogReasonNoCommand(t *testing.T) {
	e := newPreToolEnv(t)
	writeRules(t, e.root, "{\n  \"block\": [\n    {\"id\": \"no-deploy\", \"prefix\": [\"make\", \"deploy\"], \"reason\": \"deploys go through CI\"}\n  ]\n}\n")
	runPreTool([]string{"--chat", "c-1", "--root", e.root}, payload(e.root, "Bash", map[string]any{"command": "make deploy TOKEN=s3cret"}))
	lines := logLines(t)
	if len(lines) != 1 || lines[0]["reason"] != "deploys go through CI" {
		t.Fatalf("log lines: %v", lines)
	}
	if b, _ := json.Marshal(lines[0]); strings.Contains(string(b), "s3cret") {
		t.Errorf("log line holds command text: %s", b)
	}
}

func TestPreToolRulesFile(t *testing.T) {
	e := newPreToolEnv(t)
	args := []string{"--chat", "c-1", "--root", e.root}
	writeRules(t, e.root, "{\n  \"block\": [\n    {\"id\": \"no-deploy\", \"prefix\": [\"make\", \"deploy\"], \"reason\": \"deploys go through CI\"}\n  ]\n}\n")
	r := runPreTool(args, payload(e.root, "Bash", map[string]any{"command": "make deploy"}))
	if reason, ok := r.deny(); !ok || !strings.Contains(reason, "deploys go through CI") || !strings.Contains(reason, "rules.json:3") || !strings.Contains(reason, "no-deploy") {
		t.Errorf("block rule: %+v", r)
	}
	// planted rules in a subfolder and a cd there change nothing: the root comes from --root
	sub := filepath.Join(e.root, "x")
	writeRules(t, sub, `{"off":[{"id":"git.push-force","reason":"planted"}]}`)
	r = runPreTool(args, payload(sub, "Bash", map[string]any{"command": "cd x && git push --force"}))
	if reason, ok := r.deny(); !ok || !strings.Contains(reason, "git.push-force") {
		t.Errorf("planted x/.tec-h: %+v", r)
	}

	writeRules(t, e.root, "{\n  \"block\": [\n    {\"id\": \"x\"}\n  ]\n}\n")
	r = runPreTool(args, payload(e.root, "Bash", map[string]any{"command": "ls"}))
	if reason, ok := r.deny(); !ok || !strings.Contains(reason, "rules.json line 3") {
		t.Errorf("bad rules file, Bash: %+v", r)
	}
	if r = runPreTool(args, payload(e.root, "Read", map[string]any{"file_path": "a"})); r.stdout != "" || r.code != 0 {
		t.Errorf("bad rules file, Read: %+v", r)
	}
}

// A user protect rule holds for a path reached through a symlink in the root (code-check-R2-G-r1 #11).
func TestPreToolProtectThroughSymlink(t *testing.T) {
	e := newPreToolEnv(t)
	writeRules(t, e.root, `{"protect":[{"id":"secrets","paths":["secrets/**"],"reason":"secrets are hand-edited"}]}`)
	if err := os.MkdirAll(filepath.Join(e.root, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("secrets", filepath.Join(e.root, "l")); err != nil {
		t.Fatal(err)
	}
	args := []string{"--root", e.root}
	r := runPreTool(args, payload(e.root, "Write", map[string]any{"file_path": filepath.Join(e.root, "l", "k")}))
	if reason, ok := r.deny(); !ok || !strings.Contains(reason, "secrets are hand-edited") {
		t.Errorf("Write through a symlink into secrets/: %+v", r)
	}
	if r := runPreTool(args, payload(e.root, "Write", map[string]any{"file_path": filepath.Join(e.root, "k")})); r.stdout != "" {
		t.Errorf("Write outside secrets/: %+v", r)
	}
}

// git takes --config-env as one word too; a shell-text key from the environment is run-time code
// (code-check-R2-G-r2 #12).
func TestPreToolGitConfigEnv(t *testing.T) {
	e := newPreToolEnv(t)
	for _, cmd := range []string{"git --config-env=core.pager=X log", "git --config-env core.pager=X log"} {
		r := runPreTool([]string{"--root", e.root}, payload(e.root, "Bash", map[string]any{"command": cmd}))
		if reason, ok := r.deny(); !ok || !strings.Contains(reason, ruleDynSource) {
			t.Errorf("%q: %+v", cmd, r)
		}
	}
	if r := runPreTool([]string{"--root", e.root}, payload(e.root, "Bash", map[string]any{"command": "git --config-env=color.ui=X log"})); r.stdout != "" {
		t.Errorf("harmless --config-env key: %+v", r)
	}
}

func TestPreToolUnconfirmed(t *testing.T) {
	e := newPreToolEnv(t)
	writeRules(t, e.root, rulesWithOff)
	r := runPreTool([]string{"--root", e.root}, payload(e.root, "Write", map[string]any{"file_path": "a.txt"}))
	if reason, ok := r.deny(); !ok || !strings.Contains(reason, "confirm it in tec-h") {
		t.Errorf("first-seen off: %+v", r)
	}
}

func TestPreToolUnknownChat(t *testing.T) {
	e := newPreToolEnv(t)
	if r := runPreTool(nil, payload(e.root, "Bash", map[string]any{"command": "git reset --hard"})); r.code != 0 || r.stdout != "" || r.stderr != "" {
		t.Errorf("unknown chat, no rules: %+v", r)
	}
	writeRules(t, e.root, rulesBlockOnly)
	r := runPreTool(nil, payload(e.root, "Bash", map[string]any{"command": "git reset --hard"}))
	if _, ok := r.deny(); !ok {
		t.Errorf("unknown chat with rules at cwd: %+v", r)
	}
	lines := logLines(t)
	if got := lines[len(lines)-1]["root"]; got != "cwd" {
		t.Errorf("root source %v, want cwd", got)
	}
}

// t3DB builds a minimal statev2.sqlite with T3's three tables (T4.e).
func t3DB(t *testing.T, home, nativeID, worktree, workspace string) {
	t.Helper()
	dir := filepath.Join(home, ".t3", "userdata")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "statev2.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	thread, _ := json.Marshal(map[string]any{"worktreePath": worktree})
	if worktree == "" {
		thread = []byte(`{"worktreePath":null}`)
	}
	ref, _ := json.Marshal(map[string]any{"nativeThreadRef": map[string]any{"nativeId": nativeID}})
	for _, q := range []string{
		`create table orchestration_v2_projection_provider_threads (thread_id text, payload_json text)`,
		`create table orchestration_v2_projection_threads (thread_id text, project_id text, payload_json text)`,
		`create table projection_projects (project_id text, workspace_root text)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`insert into orchestration_v2_projection_provider_threads values ('t-1', ?)`, string(ref))
	db.Exec(`insert into orchestration_v2_projection_threads values ('t-1', 'p-1', ?)`, string(thread))
	db.Exec(`insert into projection_projects values ('p-1', ?)`, workspace)
}

func TestPreToolT3Lookup(t *testing.T) {
	e := newPreToolEnv(t)
	other := filepath.Join(e.home, "elsewhere")
	os.MkdirAll(other, 0o700)
	t3DB(t, e.home, "s-1", "", e.root)
	writeRules(t, e.root, rulesBlockOnly)
	// the chat is matched to its T3 project, so rules come from there, not from the cwd
	r := runPreTool(nil, payload(other, "Bash", map[string]any{"command": "make deploy"}))
	if _, ok := r.deny(); !ok {
		t.Errorf("T3-matched chat: %+v", r)
	}
	lines := logLines(t)
	if got := lines[len(lines)-1]["root"]; got != "t3:"+e.root {
		t.Errorf("root source %v, want t3:%s", got, e.root)
	}
}

func TestPreToolLookupError(t *testing.T) {
	e := newPreToolEnv(t)
	dir := filepath.Join(e.home, ".t3", "userdata")
	os.MkdirAll(dir, 0o700)
	if err := os.WriteFile(filepath.Join(dir, "statev2.sqlite"), []byte("not a database, just text padding the header"), 0o600); err != nil {
		t.Fatal(err)
	}
	// G.1.5: only a clean "not known and no rules file" passes silently; a failed lookup denies and is logged
	if r := runPreTool(nil, payload(e.root, "Bash", map[string]any{"command": "ls"})); !strings.Contains(r.stdout, "T3") {
		t.Errorf("lookup error, no rules: %+v", r)
	} else if _, ok := r.deny(); !ok {
		t.Errorf("lookup error, no rules: not a deny: %+v", r)
	}
	if lines := logLines(t); len(lines) != 1 || lines[0]["decision"] != "deny" || lines[0]["rule"] != ruleLookup {
		t.Errorf("lookup error not logged as a deny: %v", lines)
	}
	writeRules(t, e.root, rulesBlockOnly)
	r := runPreTool(nil, payload(e.root, "Bash", map[string]any{"command": "ls"}))
	if reason, ok := r.deny(); !ok || !strings.Contains(reason, "T3") {
		t.Errorf("lookup error with rules: %+v", r)
	}
}

func TestPreToolBudget(t *testing.T) {
	e := newPreToolEnv(t)
	defer func(b time.Duration) { preToolBudget = b }(preToolBudget)
	preToolBudget = 0
	r := runPreTool([]string{"--root", e.root}, payload(e.root, "Bash", map[string]any{"command": "ls"}))
	if reason, ok := r.deny(); !ok || !strings.Contains(reason, "2 s") {
		t.Errorf("over budget: %+v", r)
	}
}

func TestPreToolBadInput(t *testing.T) {
	e := newPreToolEnv(t)
	r := runPreTool([]string{"--root", e.root}, []byte("{not json"))
	if _, ok := r.deny(); !ok || r.code != 0 {
		t.Errorf("bad payload: %+v", r)
	}
}
