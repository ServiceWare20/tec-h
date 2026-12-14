package own

// Own probes for the / command menu (plan R2.SL §SL.O). They run in the calling process (the UI, or the
// remote tec-h), never in serve: the caller passes own.AccountConfig(cli, account).

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ServiceWare20/tec-h/internal/agentenv"
	"github.com/ServiceWare20/tec-h/internal/own/codexproto"
)

// Command is one entry of a CLI's own list, text as the CLI sent it.
type Command struct {
	Name, Description, Hint string
	Enabled                 bool // Codex skills only; Claude and ACP commands are always true
}

var probeLimit = 10 * time.Second // each probe's cap

const probeOutputCap = 4 << 20

// probeEnv is os.Environ() without agentenv.Markers, T3CODE_*, TEC_H_CHAT_ID, CLAUDE_CONFIG_DIR and
// CODEX_HOME, plus the home variable when cfg.Home != "".
func probeEnv(homeVar string, cfg Config) []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.Contains(agentenv.Markers, k) || strings.HasPrefix(k, "T3CODE_") || // Markers holds TEC_H_CHAT_ID
			k == "CLAUDE_CONFIG_DIR" || k == "CODEX_HOME"
	})
	if cfg.Home != "" {
		env = append(env, homeVar+"="+cfg.Home)
	}
	return env
}

// probeCmd runs bin in cwd in its own process group, killed whole when ctx ends.
func probeCmd(ctx context.Context, bin, cwd string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir, cmd.Env = cwd, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

const claudeProbeID = "tec-h-commands"

// ClaudeCommands runs cfg's claude in cwd and sends one initialize control request. It returns the
// commands from the response. No prompt is sent, no session is saved, hooks and MCP servers are off
// (MCP-prompt commands are therefore not listed). 10 s cap and 4 MiB output cap; the process group is
// killed on return.
func ClaudeCommands(ctx context.Context, cfg Config, cwd string) ([]Command, error) {
	ctx, cancel := context.WithTimeout(ctx, probeLimit)
	defer cancel()
	bin := cfg.Bin
	if bin == "" {
		bin = "claude"
	}
	// --mcp-config is variadic: it stays last so it takes only the JSON.
	cmd := probeCmd(ctx, bin, cwd, probeEnv("CLAUDE_CONFIG_DIR", cfg),
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--no-session-persistence", "--settings", `{"disableAllHooks":true}`,
		"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("claude: start: %w", err)
	}
	defer func() {
		in.Close()
		cancel()
		cmd.Wait()
	}()
	req, _ := json.Marshal(map[string]any{"type": "control_request", "request_id": claudeProbeID,
		"request": map[string]any{"subtype": "initialize", "hooks": nil}})
	if _, err := in.Write(append(req, '\n')); err != nil {
		return nil, fmt.Errorf("claude: write: %w", err)
	}
	sc := bufio.NewScanner(io.LimitReader(out, probeOutputCap))
	sc.Buffer(make([]byte, 64<<10), probeOutputCap)
	for sc.Scan() {
		var m struct {
			Type     string `json:"type"`
			Response struct {
				Subtype   string `json:"subtype"`
				RequestID string `json:"request_id"`
				Response  struct {
					Commands []struct {
						Name         string `json:"name"`
						Description  string `json:"description"`
						ArgumentHint string `json:"argumentHint"`
					} `json:"commands"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.Type != "control_response" || m.Response.RequestID != claudeProbeID {
			continue
		}
		if m.Response.Subtype != "success" { // the error text is not quoted: it can name the config
			return nil, errors.New("claude: initialize answered an error")
		}
		cmds := make([]Command, 0, len(m.Response.Response.Commands))
		for _, c := range m.Response.Response.Commands {
			cmds = append(cmds, Command{Name: c.Name, Description: c.Description, Hint: c.ArgumentHint, Enabled: true})
		}
		return cmds, nil
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("claude: no answer in %v", probeLimit)
	}
	return nil, errors.New("claude: exited without an answer") // stdout and stderr are not quoted
}

type skillsListParams struct {
	Cwds []string `json:"cwds"`
}

type skillsListResponse struct {
	Data []struct {
		Skills []struct {
			Name             string `json:"name"`
			Description      string `json:"description"`
			ShortDescription string `json:"shortDescription"`
			Enabled          bool   `json:"enabled"`
		} `json:"skills"`
	} `json:"data"`
}

// CodexSkills starts a short-lived app-server in cwd and calls skills/list. cwd "" means an empty temp
// folder with `cwds: []` (the Light request). Otherwise the request is `cwds: [cwd]`. Every skill is
// returned with Enabled; Description is shortDescription when set. 10 s cap; the process group is killed
// on return.
func CodexSkills(ctx context.Context, cfg Config, cwd string) ([]Command, error) {
	cwds := []string{}
	if cwd == "" {
		dir, err := os.MkdirTemp("", "tec-h-probe")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		cwd = dir
	} else {
		cwds = []string{cwd}
	}
	ctx, cancel := context.WithTimeout(ctx, probeLimit)
	defer cancel()
	bin := cfg.Bin
	if bin == "" {
		bin = "codex"
	}
	cmd := probeCmd(ctx, bin, cwd, probeEnv("CODEX_HOME", cfg), "app-server")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		in.Close()
		cancel()
		cmd.Wait()
	}()
	dec := json.NewDecoder(io.LimitReader(out, probeOutputCap))
	send := func(m codexproto.Message) error {
		b, err := json.Marshal(m)
		if err == nil {
			_, err = in.Write(append(b, '\n'))
		}
		return err
	}
	call := func(id, method string, params any) (json.RawMessage, error) {
		p, _ := json.Marshal(params)
		if err := send(codexproto.Message{ID: json.RawMessage(id), Method: method, Params: p}); err != nil {
			return nil, err
		}
		for {
			var m codexproto.Message
			if err := dec.Decode(&m); errors.Is(err, io.EOF) {
				return nil, errors.New("app-server exited")
			} else if err != nil {
				return nil, errors.New("unreadable output") // a decode error can quote the output
			}
			if string(m.ID) != id || m.Method != "" {
				continue // a notification or a server request
			}
			if m.Error != nil { // the message can quote the config
				return nil, fmt.Errorf("%s answered an error (%s)", method, stderrClass(m.Error.Message))
			}
			return m.Result, nil
		}
	}
	if _, err := call("1", codexproto.MethodInitialize, codexproto.InitializeParams{ClientInfo: codexproto.ClientInfo{Name: "tec-h", Version: "0"}}); err != nil {
		return nil, err
	}
	if err := send(codexproto.Message{Method: codexproto.NotifyInitialized}); err != nil {
		return nil, err
	}
	raw, err := call("2", "skills/list", skillsListParams{Cwds: cwds})
	if err != nil {
		return nil, err
	}
	var r skillsListResponse
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, errors.New("unreadable skills/list answer")
	}
	var skills []Command
	for _, d := range r.Data {
		for _, s := range d.Skills {
			desc := s.Description
			if s.ShortDescription != "" {
				desc = s.ShortDescription
			}
			skills = append(skills, Command{Name: s.Name, Description: desc, Enabled: s.Enabled})
		}
	}
	return skills, nil
}
