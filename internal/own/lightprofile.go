package own

// Light profile wiring (plan R3.5.W): one OnStart hook gives each CLI its "no MCP servers, no skills"
// arguments while the active profile is light. The Codex half borrows t8y2/motty's foreignMCP
// (Apache-2.0): list the CLI's own servers, then turn each off by name, skipping empty names; `mcp list`
// runs in the app-server's folder; output capped at 4 MiB.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ServiceWare20/tec-h/internal/accounts"
)

func init() {
	OnStart(lightStart)
	RegisterHealth("profile", lightHealth)
}

// lightClaudeArgs end with a flag, so the variadic --mcp-config takes only the JSON.
var lightClaudeArgs = []string{"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--disable-slash-commands"}

const lightOutputCap = 4 << 20

var (
	lightLimit = 10 * time.Second // each of `codex mcp list` and the skills probe
	lightRetry = time.Minute      // a failed half is not tried again sooner
	lightNow   = time.Now
)

// staleMCPName is codex's start error for an mcp_servers name its config does not hold (0.177.1 puts a
// newline inside it).
var staleMCPName = regexp.MustCompile("invalid transport\\s+in\\s+`mcp_servers\\.")

// lightHalf is one cached half of a Codex home's light args: its -c value, or the error and when.
type lightHalf struct {
	arg string
	n   int
	err error
	at  time.Time
}

func (h *lightHalf) stale() bool {
	return h.at.IsZero() || h.err != nil && lightNow().Sub(h.at) >= lightRetry
}

// lightAccount is one Codex home's light state; mu guards every field.
type lightAccount struct {
	label       string
	mu          sync.Mutex
	mcp, skills lightHalf
	startErr    string        // the health line for the home's last app-server start, "" when it started
	busy        chan struct{} // closed when the running refresh ends; nil when none runs
}

// shortcut: names are listed once per Codex home for this serve; a server removed from config.toml after
// that fails the next app-server start (an unknown name in mcp_servers) until tec-h serve restarts (health
// says so). A profile change also reaches a running app-server only after it restarts. Re-ask the hook on
// every app-server restart if users hit either.
var light struct {
	mu       sync.Mutex
	accounts map[string]*lightAccount // by CODEX_HOME, "" = the CLI's own home
}

func lightStart(i StartInfo) StartExtras {
	if p, _ := accounts.ActiveProfile(); p.Name != accounts.Light { // a read error (no name) is shown by lightHealth
		return StartExtras{}
	}
	switch {
	case i.Provider == "claude":
		return StartExtras{Args: slices.Clone(lightClaudeArgs)}
	case i.Provider == "codex" && i.Spawn: // the chat call gets nothing: args matter only on the app-server
		return StartExtras{Args: codexLightArgs(i.Account)}
	}
	return StartExtras{} // ACP already sends mcpServers: []; an agent's own config has no ACP switch
}

// lightHome is the state of one Codex home; with add false it is nil when no light start asked for it.
func lightHome(home, label string, add bool) *lightAccount {
	light.mu.Lock()
	defer light.mu.Unlock()
	a := light.accounts[home]
	if a == nil && add {
		if light.accounts == nil {
			light.accounts = map[string]*lightAccount{}
		}
		if label == "" {
			label = accounts.Default
		}
		a = &lightAccount{label: label}
		light.accounts[home] = a
	}
	return a
}

// codexLightArgs is called before every Codex chat start, not only spawns. Only a home's first lookup
// makes a start wait; a retry after a failure runs in the background, so no start waits for it.
func codexLightArgs(account string) []string {
	cfg, err := AccountConfig("codex", account)
	if err != nil {
		return nil // the start itself fails with the same error
	}
	a := lightHome(cfg.Home, account, true)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mcp.stale() || a.skills.stale() {
		done := a.refresh(cfg)
		if a.mcp.at.IsZero() || a.skills.at.IsZero() {
			a.mu.Unlock()
			<-done
			a.mu.Lock()
		}
	}
	var args []string
	for _, h := range []lightHalf{a.mcp, a.skills} {
		if h.arg != "" {
			args = append(args, "-c", h.arg)
		}
	}
	return args
}

// refresh starts one background lookup of the stale halves, unless one runs; a.mu is held.
func (a *lightAccount) refresh(cfg Config) chan struct{} {
	if a.busy != nil {
		return a.busy
	}
	done := make(chan struct{})
	a.busy = done
	mcp, skills := a.mcp.stale(), a.skills.stale()
	go func() {
		var m, s lightHalf
		var wg sync.WaitGroup
		if mcp {
			wg.Go(func() { m = lightRefresh(codexMCPNames, cfg, "codex mcp list", mcpOffArg) })
		}
		if skills {
			wg.Go(func() { s = lightRefresh(codexSkillNames, cfg, "codex skills probe", skillsOffArg) })
		}
		wg.Wait()
		a.mu.Lock()
		if mcp {
			a.mcp = m
		}
		if skills {
			a.skills = s
		}
		a.busy = nil
		a.mu.Unlock()
		close(done)
	}()
	return done
}

// lightSpawned is codex.go's report of an app-server start for home: err is the start's error and stderr
// the app-server's last output.
func lightSpawned(home string, err error, stderr string) {
	a := lightHome(home, "", false)
	if a == nil {
		return
	}
	line := ""
	if err != nil && staleMCPName.MatchString(stderr) {
		line = "Codex can't start under light: an MCP server changed; restart tec-h serve"
	}
	a.mu.Lock()
	a.startErr = line
	a.mu.Unlock()
}

func lightRefresh(list func(context.Context, Config) ([]string, error), cfg Config, what string, arg func([]string) string) lightHalf {
	ctx, cancel := context.WithTimeout(context.Background(), lightLimit)
	defer cancel()
	names, err := list(ctx, cfg)
	if ctx.Err() != nil {
		err = fmt.Errorf("no answer in %v", lightLimit)
	}
	names = slices.DeleteFunc(names, func(n string) bool { return n == "" }) // an unknown name stops the app-server
	h := lightHalf{n: len(names), at: lightNow()}
	if err != nil {
		h.n, h.err = 0, fmt.Errorf("%s: %w", what, err)
	} else if len(names) > 0 {
		h.arg = arg(names)
	}
	return h
}

// tomlString writes s as a TOML basic string: JSON's string escapes are a subset of TOML's.
func tomlString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// mcpOffArg is one inline table: the per-key form breaks on dotted names, and `mcp_servers={}` merges away.
func mcpOffArg(names []string) string {
	for i, n := range names {
		names[i] = tomlString(n) + "={enabled=false}"
	}
	return "mcp_servers={" + strings.Join(names, ",") + "}"
}

// skillsOffArg names every listed skill: an unlisted one stays enabled.
func skillsOffArg(names []string) string {
	for i, n := range names {
		names[i] = "{name=" + tomlString(n) + ",enabled=false}"
	}
	return "skills.config=[" + strings.Join(names, ",") + "]"
}

// codexCmd runs the account's codex in its own process group, killed whole when ctx ends, with the
// app-server's env (codex.go spawn).
func codexCmd(ctx context.Context, cfg Config, args ...string) *exec.Cmd {
	bin := cfg.Bin
	if bin == "" {
		bin = "codex"
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "TEC_H_CHAT_ID=") || strings.HasPrefix(kv, "CODEX_HOME=")
	})
	if cfg.Home != "" {
		env = append(env, "CODEX_HOME="+cfg.Home)
	}
	return probeCmd(ctx, bin, "", env, args...)
}

// stderrClass names what codex's stderr says without quoting it: a config parse error prints the broken
// config line, secrets included.
func stderrClass(stderr string) string {
	switch {
	case staleMCPName.MatchString(stderr):
		return "an MCP server in the config is unknown"
	case strings.Contains(stderr, "parse error"), strings.Contains(stderr, "failed to load"):
		return "config parse error"
	}
	return "other error"
}

// codexMCPNames lists the servers' names only: env, args and every other value are dropped at decode.
// No cmd.Dir: the app-server gets none either, so both read the same project config.
func codexMCPNames(ctx context.Context, cfg Config) ([]string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := codexCmd(ctx, cfg, "mcp", "list", "--json")
	stderr := &tailBuffer{}
	cmd.Stderr = stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var servers []struct {
		Name string `json:"name"`
	}
	derr := json.NewDecoder(io.LimitReader(out, lightOutputCap)).Decode(&servers)
	if derr != nil && !errors.Is(derr, io.EOF) { // garbage or past the cap: codex may still be writing
		cancel()
	}
	if err := cmd.Wait(); err != nil && ctx.Err() == nil {
		return nil, fmt.Errorf("%w (%s)", err, stderrClass(stderr.String()))
	}
	if derr != nil {
		return nil, errors.New("unreadable output") // a decode error can quote the output
	}
	var names []string
	for _, s := range servers {
		names = append(names, s.Name)
	}
	return names, nil
}

// codexSkillNames asks a short-lived app-server, started in an empty folder, for every user and system
// skill, disabled ones included (CodexSkills with no cwd).
func codexSkillNames(ctx context.Context, cfg Config) ([]string, error) {
	skills, err := CodexSkills(ctx, cfg, "")
	var names []string
	for _, s := range skills {
		names = append(names, s.Name)
	}
	return names, err
}

// lightHealth is health.extras.profile: one status and the errors of each Codex home, by label.
func lightHealth() any {
	p, err := accounts.ActiveProfile()
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	h := map[string]any{"name": p.Name}
	if p.Name != accounts.Light {
		return h
	}
	light.mu.Lock()
	homes := slices.Collect(maps.Values(light.accounts))
	light.mu.Unlock()
	slices.SortFunc(homes, func(x, y *lightAccount) int { return strings.Compare(x.label, y.label) })
	var codex, errs []string
	for _, a := range homes {
		a.mu.Lock()
		codex = append(codex, fmt.Sprintf("%s: mcp off (%d servers), skills off (%d)", a.label, a.mcp.n, a.skills.n))
		for _, e := range []error{a.mcp.err, a.skills.err} {
			if e != nil {
				errs = append(errs, a.label+": "+e.Error())
			}
		}
		if a.startErr != "" {
			errs = append(errs, a.label+": "+a.startErr)
		}
		a.mu.Unlock()
	}
	if len(codex) == 0 {
		codex = []string{"mcp off, skills off from the next Codex start"}
	}
	h["claude"], h["acp"] = "mcp off, skills off", "agent's own mcp and skills kept"
	h["codex"] = strings.Join(append(codex, "a trusted project's own servers and skills stay on"), "; ")
	if len(errs) > 0 {
		h["error"] = strings.Join(errs, "; ")
	}
	return h
}
