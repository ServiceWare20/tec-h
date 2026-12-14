package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/ServiceWare20/tec-h/internal/paths"

	_ "modernc.org/sqlite"
)

// preToolBudget is the hook's internal time limit; past it the call is denied (the CLI's own timeout is 10 s).
var preToolBudget = 2 * time.Second

const (
	ruleInvalid = "tec-h.rules-invalid"
	ruleLookup  = "tec-h.lookup-failed"
	ruleBudget  = "tec-h.over-budget"
	ruleInput   = "tec-h.bad-input"
)

type preToolInput struct {
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	ToolName  string `json:"tool_name"`
	ToolUseID string `json:"tool_use_id"`
	ToolInput struct {
		Command      string `json:"command"`
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	} `json:"tool_input"`
}

// PreTool is `tec-h hook pre-tool [--chat <id>] [--root <dir>]`: a Claude or Codex PreToolUse payload on
// stdin, a JSON deny on stdout (exit 0) or no output to allow. Any other exit is a hook failure, which the
// wrapper from HookCommand turns into a block where rules apply.
func PreTool(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("hook pre-tool", flag.ContinueOnError)
	fl.SetOutput(stderr)
	chat := fl.String("chat", "", "tec-h chat id")
	root := fl.String("root", "", "the chat's rules root")
	if err := fl.Parse(args); err != nil {
		return 1
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), preToolBudget)
	defer cancel()

	var in preToolInput
	raw, err := io.ReadAll(io.LimitReader(stdin, 16<<20))
	if err == nil {
		err = json.Unmarshal(raw, &in)
	}
	if err != nil {
		return emit(stdout, Decision{Deny: true, Rule: ruleInput, Reason: "Guard rules could not read the hook input: " + err.Error()})
	}
	if *chat == "" {
		*chat = in.SessionID
	}

	type result struct {
		d      Decision
		source string
		skip   bool
	}
	done := make(chan result, 1)
	go func() {
		d, source, skip := preToolDecide(ctx, *root, in)
		done <- result{d, source, skip}
	}()
	var res result
	select {
	case res = <-done:
	case <-ctx.Done():
	}
	if ctx.Err() != nil { // a decision that came too late counts as none
		res = result{d: Decision{Deny: true, Rule: ruleBudget, Reason: "Guard rules took over 2 s to decide"}, source: res.source}
	}
	if res.skip {
		return 0
	}
	logDecision(*chat, in, res.source, res.d, time.Since(start))
	return emit(stdout, res.d)
}

// preToolDecide finds the root, loads and confirms its rules and decides the call. skip: an unknown chat
// whose cwd has no rules file (exit 0, no output, no log).
func preToolDecide(ctx context.Context, root string, in preToolInput) (d Decision, source string, skip bool) {
	call := ToolCall{Tool: in.ToolName, Command: in.ToolInput.Command, Cwd: in.Cwd}
	if p := in.ToolInput.FilePath + in.ToolInput.NotebookPath; p != "" {
		call.Paths = []string{p}
	}
	var lookupErr error
	switch {
	case root != "":
		source = "chat"
	default:
		if root, lookupErr = t3Root(ctx, in.SessionID); root != "" {
			source = "t3:" + root
		} else {
			root, source = in.Cwd, "cwd"
		}
	}
	if !filepath.IsAbs(root) {
		return Decision{Deny: true, Rule: ruleInput, Reason: "Guard rules found no project folder for this call"}, source, false
	}
	if lookupErr != nil {
		return Decision{Deny: true, Rule: ruleLookup, Reason: "Guard rules could not read T3's chat list: " + lookupErr.Error()}, source, false
	}
	// Worktree (R2.WT.G, tie-break R2WT-G): the root's own rules always apply; a linked main checkout's
	// rules apply through a second Guard and can only add denies. Root stays where the agent works.
	main, admin, linked := worktreeLink(root)
	rules, data, err := LoadRules(root)
	var mainRules *Rules
	var mainData []byte
	var mainErr error
	if linked {
		if mainRules, mainData, mainErr = LoadRules(main); mainData != nil || mainErr != nil {
			source += " (+rules from " + main + ")"
		}
	}
	if source == "cwd" && data == nil && err == nil && mainData == nil && mainErr == nil {
		return Decision{}, source, true
	}
	for _, e := range []error{err, mainErr} {
		if e != nil && call.Writes() {
			return Decision{Deny: true, Rule: ruleInvalid, Reason: "rules.json " + e.Error()}, source, false
		}
	}
	if err != nil {
		return Decision{}, source, false
	}
	if call.Writes() {
		for _, c := range []struct {
			root  string
			data  []byte
			rules *Rules
			on    bool
		}{{root, data, rules, true}, {main, mainData, mainRules, mainData != nil}} {
			if !c.on {
				continue
			}
			cd, err := CheckRules(ctx, c.root, c.data, c.rules)
			if err != nil {
				return Decision{Deny: true, Rule: ruleUnconfirmed, Reason: "Guard rules could not read rules-confirmed.json: " + err.Error()}, source, false
			}
			if cd.Deny {
				return cd, source, false
			}
		}
	}
	guard := func(r *Rules) *Guard {
		g := NewGuard(root, r, selfPath())
		g.protectGitLink()
		if linked {
			g.alsoProtect(main, admin)
		}
		return g
	}
	d = guard(rules).Decide(call)
	if !d.Deny && mainData != nil && mainErr == nil {
		if dm := guard(mainRules).Decide(call); dm.Deny {
			return dm, source, false
		}
	}
	return d, source, false
}

// t3Root maps a payload session id to its T3 project folder (T4.e): "" with no error when T3 is not
// installed or the chat is not T3's.
func t3Root(ctx context.Context, session string) (string, error) {
	home, _ := os.UserHomeDir()
	db := filepath.Join(home, ".t3", "userdata", "statev2.sqlite")
	if _, err := os.Stat(db); errors.Is(err, fs.ErrNotExist) || session == "" {
		return "", nil
	}
	conn, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: db, RawQuery: "mode=ro&_pragma=busy_timeout(1000)"}).String())
	if err != nil {
		return "", err
	}
	defer conn.Close()
	var worktree, workspace sql.NullString
	err = conn.QueryRowContext(ctx, `select json_extract(t.payload_json, '$.worktreePath'), pr.workspace_root
		from orchestration_v2_projection_provider_threads p
		join orchestration_v2_projection_threads t on t.thread_id = p.thread_id
		left join projection_projects pr on pr.project_id = t.project_id
		where json_extract(p.payload_json, '$.nativeThreadRef.nativeId') = ?`, session).Scan(&worktree, &workspace)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if worktree.String != "" {
		return worktree.String, nil
	}
	return workspace.String, nil
}

func selfPath() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// emit writes a deny as the PreToolUse JSON both CLIs read on exit 0; an allow writes nothing.
func emit(stdout io.Writer, d Decision) int {
	if !d.Deny {
		return 0
	}
	reason := fmt.Sprintf("%s (Guard rule %s", d.Reason, d.Rule)
	if d.Line > 0 {
		reason += fmt.Sprintf(", rules.json:%d", d.Line)
	}
	reason += "; ask the owner to change the rule)"
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": reason,
	}})
	fmt.Fprintln(stdout, string(b))
	return 0
}

// logDecision appends one jsonl line to guard-rules.log; the "Guard rules not active" badge keys on its
// tool_use_id. A log failure never changes the decision.
func logDecision(chat string, in preToolInput, source string, d Decision, took time.Duration) {
	line := map[string]any{
		"ts": time.Now().UTC().Format(time.RFC3339Nano), "chat": chat, "tool": in.ToolName, "tool_use_id": in.ToolUseID,
		"root": source, "rule": d.Rule, "decision": "allow", "ms": took.Milliseconds(),
	}
	if d.Deny {
		line["decision"], line["reason"] = "deny", d.Reason // the fixed rule reason, never the command text
	}
	b, _ := json.Marshal(line)
	if os.MkdirAll(paths.State(), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(paths.State(), "guard-rules.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(b, '\n'))
}
