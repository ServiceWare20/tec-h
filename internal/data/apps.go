package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// App is one row of the Apps view. Group: machine | device | provider | mcp | cli.
type App struct {
	Group, Name, State, Detail string
	When                       time.Time
	Warn                       bool
}

// AppsReader is implemented by the local and remote backends; deep = also run `claude mcp list`.
type AppsReader interface {
	Apps(ctx context.Context, deep bool) ([]App, error)
}

const (
	appCliTimeout  = 5 * time.Second
	appMcpTimeout  = 30 * time.Second
	linkWarnWindow = 7 * 24 * time.Hour
)

func (l *local) Apps(ctx context.Context, deep bool) ([]App, error) {
	var (
		machines, devices, providers, mcps, clis []App
		wg                                       sync.WaitGroup
	)
	wg.Add(4)
	go func() { defer wg.Done(); machines = l.appMachines(ctx) }()
	go func() { defer wg.Done(); devices = l.appDevices(ctx) }()
	go func() { defer wg.Done(); providers = l.appProviders() }()
	go func() { defer wg.Done(); clis = l.appCLIs(ctx, deep) }()
	if deep {
		wg.Add(1)
		go func() { defer wg.Done(); mcps = l.appMCP(ctx) }()
	}
	wg.Wait()

	out := make([]App, 0, len(machines)+len(devices)+len(providers)+len(mcps)+len(clis))
	out = append(out, machines...)
	out = append(out, devices...)
	out = append(out, providers...)
	out = append(out, mcps...)
	out = append(out, clis...)
	return out, nil
}

// appMachines reads linked machines from `t3 environment list --json`; URLs are never decoded.
func (l *local) appMachines(ctx context.Context) []App {
	cctx, cancel := context.WithTimeout(ctx, appCliTimeout)
	defer cancel()
	var envs []struct {
		Label         string `json:"label"`
		Status        string `json:"status"`
		ExpiresAt     string `json:"expiresAt"`
		LastReachedAt string `json:"lastReachedAt"`
	}
	if err := l.json(cctx, "", &envs, "environment", "list", "--json"); err != nil {
		return nil
	}
	tNow := now()
	out := make([]App, 0, len(envs))
	for _, e := range envs {
		a := App{Group: "machine", Name: cleanText(e.Label)}
		a.When, _ = time.Parse(time.RFC3339Nano, e.LastReachedAt)
		exp, expErr := time.Parse(time.RFC3339Nano, e.ExpiresAt)
		if strings.EqualFold(e.Status, "expired") || (expErr == nil && !exp.After(tNow)) {
			a.State, a.Detail, a.Warn = "expired", "link expired", true
		} else {
			switch strings.ToLower(e.Status) {
			case "", "reachable":
				a.State = "connected"
			default:
				a.State = cleanText(strings.ToLower(e.Status))
			}
			if expErr == nil {
				rem := exp.Sub(tNow)
				a.Warn = rem <= linkWarnWindow
				days := int(rem / (24 * time.Hour))
				switch days {
				case 0:
					a.Detail = "expires in <1 day"
				case 1:
					a.Detail = "expires in 1 day"
				default:
					a.Detail = fmt.Sprintf("expires in %d days", days)
				}
			}
		}
		out = append(out, a)
	}
	return out
}

// appDevices reads T3 Connect devices; IP, proof-key thumbprint, user-agent and verification code are never decoded.
func (l *local) appDevices(ctx context.Context) []App {
	cctx, cancel := context.WithTimeout(ctx, appCliTimeout)
	defer cancel()
	var raw struct {
		Waiting []struct {
			Client struct {
				Label string `json:"label"`
				OS    string `json:"os"`
			} `json:"client"`
			RequestedAt string `json:"requestedAt"`
			CreatedAt   string `json:"createdAt"`
		} `json:"waiting"`
		Trusted []struct {
			Client struct {
				Label string `json:"label"`
				OS    string `json:"os"`
			} `json:"client"`
			ApprovedAt string `json:"approvedAt"`
		} `json:"trusted"`
	}
	if err := l.json(cctx, "", &raw, "auth", "connect-device", "list", "--json"); err != nil {
		return nil
	}
	out := make([]App, 0, len(raw.Waiting)+len(raw.Trusted))
	for _, w := range raw.Waiting {
		name := cleanText(w.Client.Label)
		if name == "" {
			name = "Device"
		}
		ts := w.RequestedAt
		if ts == "" {
			ts = w.CreatedAt
		}
		when, _ := time.Parse(time.RFC3339Nano, ts)
		out = append(out, App{Group: "device", Name: name, State: "waiting for approval", Detail: cleanText(w.Client.OS), When: when, Warn: true})
	}
	for _, tr := range raw.Trusted {
		name := cleanText(tr.Client.Label)
		if name == "" {
			name = "Device"
		}
		when, _ := time.Parse(time.RFC3339Nano, tr.ApprovedAt)
		out = append(out, App{Group: "device", Name: name, State: "connected", Detail: cleanText(tr.Client.OS), When: when})
	}
	return out
}

// appProviders reads providerInstances from settings.json; config blocks are never decoded.
func (l *local) appProviders() []App {
	b, err := readLimited(filepath.Join(l.dir, "settings.json"))
	if err != nil {
		return nil
	}
	var s struct {
		ProviderInstances map[string]struct {
			DisplayName string `json:"displayName"`
			Driver      string `json:"driver"`
			Enabled     *bool  `json:"enabled"`
		} `json:"providerInstances"`
	}
	if json.Unmarshal(b, &s) != nil || len(s.ProviderInstances) == 0 {
		return nil
	}
	ids := make([]string, 0, len(s.ProviderInstances))
	for id := range s.ProviderInstances {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]App, 0, len(ids))
	for _, id := range ids {
		p := s.ProviderInstances[id]
		name := cleanText(p.DisplayName)
		if name == "" {
			name = cleanText(id)
		}
		state := "connected"
		if p.Enabled != nil && !*p.Enabled {
			state = "off"
		}
		out = append(out, App{Group: "provider", Name: name, State: state, Detail: cleanText(p.Driver)})
	}
	return out
}

// appMCP runs `claude mcp list` on demand (deep=true only) with a 30 s limit; URLs and commands are dropped.
func (l *local) appMCP(ctx context.Context) []App {
	if _, err := exec.LookPath("claude"); err != nil {
		return []App{{Group: "mcp", Name: "claude", State: "not installed"}}
	}
	cctx, cancel := context.WithTimeout(ctx, appMcpTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "claude", "mcp", "list")
	cmd.Env = append(os.Environ(), "NO_COLOR=1")
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	apps := parseMCPList(out.String())
	if len(apps) == 0 && err != nil {
		return []App{{Group: "mcp", Name: "claude", State: "failed"}}
	}
	return apps
}

var mcpStatusRe = regexp.MustCompile(`\s+-\s+([✔✓!✘✗✕◌…].*|(?i:connected|needs authentication|needs login|failed|pending|connecting|checking)\b.*)$`)

// parseMCPList turns `claude mcp list` lines into App rows, dropping URLs and command lines.
func parseMCPList(raw string) []App {
	var out []App
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		name, rest, ok := strings.Cut(line, ": ")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		m := mcpStatusRe.FindStringSubmatch(rest)
		if len(m) < 2 {
			continue
		}
		state := mcpState(m[1])
		if state == "" {
			continue
		}
		out = append(out, App{Group: "mcp", Name: cleanText(strings.TrimSpace(name)), State: state})
	}
	rank := func(s string) int {
		switch s {
		case "failed":
			return 0
		case "needs login":
			return 1
		case "pending":
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i].State) < rank(out[j].State) })
	return out
}

func mcpState(s string) string {
	low := strings.ToLower(strings.TrimSpace(s))
	switch {
	case strings.HasPrefix(low, "✘"), strings.HasPrefix(low, "✗"), strings.HasPrefix(low, "✕"),
		strings.Contains(low, "failed"), strings.Contains(low, "error"):
		return "failed"
	case strings.HasPrefix(low, "!"), strings.Contains(low, "needs authentication"), strings.Contains(low, "needs login"):
		return "needs login"
	case strings.HasPrefix(low, "✔"), strings.HasPrefix(low, "✓"), strings.Contains(low, "connected"):
		return "connected"
	case strings.HasPrefix(low, "◌"), strings.HasPrefix(low, "…"),
		strings.Contains(low, "pending"), strings.Contains(low, "connecting"), strings.Contains(low, "checking"):
		return "pending"
	}
	return ""
}

// loginTTL is how long gh's and vercel's login states are kept: each check is a server round trip (0.4-1.1 s).
const loginTTL = 5 * time.Minute

// cliLogins is the "logins" disk cache.
type cliLogins struct {
	At         time.Time
	GH, Vercel App
}

// appCLIs checks gh, vercel, stripe and supabase login state; a missing CLI reports "not installed". gh and
// vercel come from the logins cache while it is under loginTTL old; deep (the view's r) checks them again.
func (l *local) appCLIs(ctx context.Context, deep bool) []App {
	out := make([]App, 4)
	var c cliLogins
	if !deep {
		loadCache("logins", &c)
	}
	if age := now().Sub(c.At); c.At.IsZero() || age < 0 || age > loginTTL {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); out[0] = cliGH(ctx) }()
		go func() { defer wg.Done(); out[1] = cliVercel(ctx) }()
		wg.Wait()
		if ctx.Err() == nil { // a check cut short by the caller is not an answer
			saveCache("logins", cliLogins{now(), out[0], out[1]})
		}
	} else {
		out[0], out[1] = c.GH, c.Vercel
	}
	out[2] = cliStripe()
	out[3] = cliSupabase()
	return out
}

func cliGH(ctx context.Context) App {
	a := App{Group: "cli", Name: "gh"}
	if _, err := exec.LookPath("gh"); err != nil {
		a.State = "not installed"
		return a
	}
	cctx, cancel := context.WithTimeout(ctx, appCliTimeout)
	defer cancel()
	cmd := ghCmd(cctx, "", "auth", "status", "--json", "hosts")
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run() // a failed token still prints its account; no account at all is "not signed in"
	type account struct {
		Login, State string
		Active       bool
	}
	var raw struct{ Hosts map[string][]account }
	_ = json.Unmarshal(out.Bytes(), &raw)
	// the active github.com account, else the first entry of the first host by name
	var pick *account
	for i, h := range raw.Hosts["github.com"] {
		if h.Active {
			pick = &raw.Hosts["github.com"][i]
			break
		}
	}
	if pick == nil {
		hosts := slices.Sorted(maps.Keys(raw.Hosts))
		for _, k := range hosts {
			if len(raw.Hosts[k]) > 0 {
				pick = &raw.Hosts[k][0]
				break
			}
		}
	}
	switch {
	case pick == nil:
		a.State = "not signed in"
	case strings.EqualFold(pick.State, "success"):
		a.State, a.Detail = "signed in", cleanText(pick.Login)
	default:
		a.State, a.Detail = "needs login", cleanText(pick.Login)
	}
	return a
}

func vercelHasAuth(home string) bool {
	if os.Getenv("VERCEL_TOKEN") != "" {
		return true
	}
	paths := []string{
		filepath.Join(home, "Library", "Application Support", "com.vercel.cli", "auth.json"),
		filepath.Join(home, ".local", "share", "com.vercel.cli", "auth.json"),
		filepath.Join(home, ".config", "com.vercel.cli", "auth.json"),
		filepath.Join(home, ".vercel", "auth.json"),
	}
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		paths = append(paths, filepath.Join(xdg, "com.vercel.cli", "auth.json"))
	}
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
			return true
		}
	}
	return false
}

func cliVercel(ctx context.Context) App {
	a := App{Group: "cli", Name: "vercel"}
	if _, err := exec.LookPath("vercel"); err != nil {
		a.State = "not installed"
		return a
	}
	// Avoid starting vercel's interactive device-login flow when no auth file exists.
	home, err := os.UserHomeDir()
	if err != nil || !vercelHasAuth(home) {
		a.State = "not signed in"
		return a
	}
	cctx, cancel := context.WithTimeout(ctx, appCliTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "vercel", "whoami")
	cmd.Env = append(os.Environ(), "NO_COLOR=1")
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		a.State = "not signed in"
		return a
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if u := strings.TrimSpace(line); u != "" {
			a.State, a.Detail = "signed in", cleanText(u)
			return a
		}
	}
	a.State = "not signed in"
	return a
}

// cliStripe reads only the `display_name` line of ~/.config/stripe/config.toml (never runs `stripe config --list`).
func cliStripe() App {
	a := App{Group: "cli", Name: "stripe"}
	if _, err := exec.LookPath("stripe"); err != nil {
		a.State = "not installed"
		return a
	}
	home, err := os.UserHomeDir()
	if err != nil {
		a.State = "not signed in"
		return a
	}
	b, err := readLimited(filepath.Join(home, ".config", "stripe", "config.toml"))
	if err != nil {
		a.State = "not signed in"
		return a
	}
	if name := stripeDisplayName(string(b)); name != "" {
		a.State, a.Detail = "signed in", name
		return a
	}
	a.State = "not signed in"
	return a
}

func stripeDisplayName(toml string) string {
	for _, line := range strings.Split(toml, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != "display_name" {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if v != "" {
			return cleanText(v)
		}
	}
	return ""
}

// cliSupabase checks only whether a supabase access-token file is present; its contents are never read.
func cliSupabase() App {
	a := App{Group: "cli", Name: "supabase"}
	if _, err := exec.LookPath("supabase"); err != nil {
		a.State = "not installed"
		return a
	}
	home, err := os.UserHomeDir()
	if err != nil {
		a.State = "not signed in"
		return a
	}
	for _, p := range []string{
		filepath.Join(home, ".supabase", "access-token"),
		filepath.Join(home, ".config", "supabase", "access-token"),
	} {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
			a.State = "signed in"
			return a
		}
	}
	a.State = "not signed in"
	return a
}
