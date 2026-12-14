package data

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFakeBin(t *testing.T, dir, name, body string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755))
}

func TestAppsNoSecrets(t *testing.T) {
	e := setup(t)
	td, _ := filepath.Abs("../../testdata")
	origNow := now
	now = func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = origNow })

	// Environments: devbox expiring in 5 days (Warn), steadybox in 40 days (no Warn), oldbox expired (Warn).
	envsPath := filepath.Join(t.TempDir(), "envs.json")
	must(t, os.WriteFile(envsPath, []byte(`[
		{"environmentId":"1","label":"devbox","urls":["https://10.20.30.40:8443/SECRET_ENV_URL"],"access":"full-access","expiresAt":"2026-12-15T12:00:00Z","lastReachedAt":"2026-12-10T11:55:00Z","status":"reachable"},
		{"environmentId":"2","label":"steadybox","urls":["https://10.20.30.41:8443"],"expiresAt":"2027-01-19T12:00:00Z","status":"reachable"},
		{"environmentId":"3","label":"oldbox","expiresAt":"2026-12-01T12:00:00Z","status":"expired"}
	]`), 0o644))
	t.Setenv("FAKE_T3_ENVS", envsPath)
	// fake-t3 joins FAKE_T3_DIR/FAKE_T3_ENVS unless we put it in FAKE_T3_DIR or pass relative; write envs under temp FAKE_T3_DIR or handle abs path.
	// Wait: let's verify fake-t3 handles absolute FAKE_T3_ENVS too.

	// Settings with providerInstances including a secret inside config.
	must(t, os.WriteFile(filepath.Join(e.home, ".t3", "userdata", "settings.json"), []byte(`{
		"providerInstances": {
			"claudeMax": {"driver": "claudeAgent", "displayName": "Claude Max", "enabled": true, "config": {"apiKey": "sk-SECRET_PROVIDER_KEY"}},
			"pi": {"driver": "pi", "enabled": false}
		}
	}`), 0o644))

	// Stripe config with display_name AND secret API keys.
	stripeDir := filepath.Join(e.home, ".config", "stripe")
	must(t, os.MkdirAll(stripeDir, 0o755))
	must(t, os.WriteFile(filepath.Join(stripeDir, "config.toml"), []byte(
		"[default]\n"+
			"display_name = \"Acme Corp\"\n"+
			"live_mode_api_key = \"rk_live_SECRET_STRIPE_KEY\"\n"+
			"test_mode_api_key = \"rk_test_SECRET_STRIPE_TEST\"\n"), 0o600))

	// Supabase token file present with secret content that must never be read.
	supaDir := filepath.Join(e.home, ".supabase")
	must(t, os.MkdirAll(supaDir, 0o755))
	must(t, os.WriteFile(filepath.Join(supaDir, "access-token"), []byte("sbp_SECRET_SUPABASE_TOKEN\n"), 0o600))

	// Vercel auth.json present with secret token that must never be read.
	vercelDir := filepath.Join(e.home, ".local", "share", "com.vercel.cli")
	must(t, os.MkdirAll(vercelDir, 0o755))
	must(t, os.WriteFile(filepath.Join(vercelDir, "auth.json"), []byte(`{"token":"SECRET_VERCEL_TOKEN"}`), 0o600))

	// Fake CLIs on PATH: gh, vercel, stripe, supabase, claude.
	bins := t.TempDir()
	ghLog := filepath.Join(t.TempDir(), "gh.log")
	ghHosts := filepath.Join(t.TempDir(), "gh-hosts.json")
	must(t, os.WriteFile(ghHosts, []byte(`{"hosts":{"github.com":[{"state":"success","active":true,"host":"github.com","login":"octocat","tokenSource":"SECRET_GH_TOKEN_SOURCE","scopes":"repo"}]}}`), 0o644))
	t.Setenv("FAKE_GH_LOG", ghLog)
	t.Setenv("FAKE_GH_HOSTS", ghHosts)

	claudeLog := filepath.Join(t.TempDir(), "claude.log")
	writeFakeBin(t, bins, "vercel", `echo "Vercel CLI 41.0.0" >&2; echo "acme-team"`)
	writeFakeBin(t, bins, "stripe", `echo "SECRET_STRIPE_CMD_OUTPUT_SHOULD_NOT_RUN" >&2; exit 99`)
	writeFakeBin(t, bins, "supabase", `echo "SECRET_SUPA_CMD_OUTPUT_SHOULD_NOT_RUN" >&2; exit 99`)
	writeFakeBin(t, bins, "claude", fmt.Sprintf(`echo "$*" >> %q
cat <<'EOF'
Checking MCP server health…

claude.ai Slack: https://mcp.slack.com/SECRET_MCP_URL?token=SECRET_MCP_TOK (HTTP) - ! Needs authentication
paperclip: npx -y paperclip --api-key SECRET_CMD_KEY - ✔ Connected
EOF`, claudeLog))
	t.Setenv("PATH", bins+":"+filepath.Join(td, "fake-gh")+":"+filepath.Join(td, "fake-t3")+":/usr/bin:/bin")

	// deep=false must not run claude
	b := machine(t, LocalLabel).(AppsReader)
	apps, err := b.Apps(context.Background(), false)
	must(t, err)
	if _, err := os.Stat(claudeLog); err == nil {
		t.Fatal("claude mcp list ran when deep=false")
	}
	for _, a := range apps {
		if a.Group == "mcp" {
			t.Fatalf("unexpected mcp row when deep=false: %+v", a)
		}
	}

	// deep=true runs claude once and returns all 5 groups
	apps, err = b.Apps(context.Background(), true)
	must(t, err)
	dump := fmt.Sprintf("%+v", apps)
	for _, secret := range []string{
		"10.99.88.77", "192.168.42.99",
		"SECRET_WAIT_THUMBPRINT_999", "SECRET_TRUST_THUMBPRINT_111",
		"SECRET-WAIT-CODE-888", "SECRET-TRUST-CODE-222",
		"SecretUA", "SECRET_ENV_URL", "10.20.30.40",
		"sk-SECRET_PROVIDER_KEY",
		"rk_live_SECRET_STRIPE_KEY", "rk_test_SECRET_STRIPE_TEST",
		"sbp_SECRET_SUPABASE_TOKEN",
		"SECRET_VERCEL_TOKEN",
		"SECRET_GH_TOKEN_SOURCE",
		"SECRET_MCP_URL", "SECRET_MCP_TOK", "SECRET_CMD_KEY",
		"https://mcp.slack.com", "npx -y paperclip",
	} {
		if strings.Contains(dump, secret) {
			t.Fatalf("secret %q leaked into Apps: %s", secret, dump)
		}
	}

	byKey := map[string]App{}
	for _, a := range apps {
		byKey[a.Group+":"+a.Name] = a
	}

	// Machine checks
	if fed := byKey["machine:devbox"]; fed.State != "connected" || !fed.Warn || !strings.Contains(fed.Detail, "expires in 5 days") {
		t.Fatalf("devbox machine: %+v", fed)
	}
	if sb := byKey["machine:steadybox"]; sb.State != "connected" || sb.Warn || !strings.Contains(sb.Detail, "expires in 40 days") {
		t.Fatalf("steadybox machine: %+v", sb)
	}
	if old := byKey["machine:oldbox"]; !old.Warn || old.State != "expired" {
		t.Fatalf("oldbox machine: %+v", old)
	}

	// Device checks
	if wait := byKey["device:T3 Code Mobile"]; wait.State != "waiting for approval" || !wait.Warn || wait.Detail != "iOS" {
		t.Fatalf("waiting device: %+v", wait)
	}
	if desk := byKey["device:T3 Code Desktop"]; desk.State != "connected" || desk.Warn || desk.Detail != "macOS" || desk.When.Format("2006-01-02") != "2026-12-08" {
		t.Fatalf("trusted device: %+v", desk)
	}

	// Provider checks
	if p := byKey["provider:Claude Max"]; p.State != "connected" || p.Detail != "claudeAgent" {
		t.Fatalf("enabled provider: %+v", p)
	}
	if p := byKey["provider:pi"]; p.State != "off" || p.Detail != "pi" {
		t.Fatalf("disabled provider: %+v", p)
	}

	// MCP checks
	if m := byKey["mcp:claude.ai Slack"]; m.State != "needs login" || m.Detail != "" {
		t.Fatalf("mcp slack: %+v", m)
	}
	if m := byKey["mcp:paperclip"]; m.State != "connected" || m.Detail != "" {
		t.Fatalf("mcp paperclip: %+v", m)
	}

	// CLI checks
	if c := byKey["cli:gh"]; c.State != "signed in" || c.Detail != "octocat" {
		t.Fatalf("cli gh: %+v", c)
	}
	if c := byKey["cli:vercel"]; c.State != "signed in" || c.Detail != "acme-team" {
		t.Fatalf("cli vercel: %+v", c)
	}
	if c := byKey["cli:stripe"]; c.State != "signed in" || c.Detail != "Acme Corp" {
		t.Fatalf("cli stripe: %+v", c)
	}
	if c := byKey["cli:supabase"]; c.State != "signed in" {
		t.Fatalf("cli supabase: %+v", c)
	}
}

func TestAppsMcpParse(t *testing.T) {
	// 38-line shape matching real `claude mcp list` output: header, blank line, claude.ai connectors,
	// plugin servers (colons in names), local stdio servers, connected / needs auth / failed / pending.
	raw := strings.Join([]string{
		"Checking MCP server health…",
		"",
		"claude.ai Claude Data: https://example.com/a (HTTP) - ✔ Connected",
		"claude.ai Claude Docs: https://example.com/b (HTTP) - ✔ Connected",
		"claude.ai Meetings: https://example.com/c (HTTP) - ✔ Connected",
		"claude.ai Google Slides: https://example.com/d (HTTP) - ✔ Connected",
		"claude.ai Google Docs: https://example.com/e (HTTP) - ✔ Connected",
		"claude.ai Slack: https://example.com/f (HTTP) - ! Needs authentication",
		"claude.ai Etherscan: https://example.com/g (HTTP) - ✔ Connected",
		"claude.ai Google Sheets: https://example.com/h (HTTP) - ✔ Connected",
		"claude.ai Google Drive: https://example.com/i (HTTP) - ✔ Connected",
		"claude.ai Ramp: https://example.com/j (HTTP) - ! Needs authentication",
		"claude.ai CoCounsel Legal: https://example.com/k (HTTP) - ! Needs authentication",
		"claude.ai Gmail: https://example.com/l (HTTP) - ✔ Connected",
		"claude.ai Google Calendar: https://example.com/m (HTTP) - ✔ Connected",
		"claude.ai Docusign: https://example.com/n (HTTP) - ! Needs authentication",
		"claude.ai Spotify: https://example.com/o (HTTP) - ✔ Connected",
		"claude.ai Microsoft 365: https://example.com/p (HTTP) - ! Needs authentication",
		"claude.ai ClickUp: https://example.com/q (HTTP) - ! Needs authentication",
		"claude.ai Notion: https://example.com/r (HTTP) - ! Needs authentication",
		"claude.ai monday.com: https://example.com/s (HTTP) - ! Needs authentication",
		"claude.ai Linear: https://example.com/t (HTTP) - ! Needs authentication",
		"claude.ai Intercom: https://example.com/u (HTTP) - ! Needs authentication",
		"claude.ai HubSpot: https://example.com/v (HTTP) - ! Needs authentication",
		"claude.ai Figma: https://example.com/w (HTTP) - ! Needs authentication",
		"claude.ai Canva: https://example.com/x (HTTP) - ! Needs authentication",
		"claude.ai Box: https://example.com/y (HTTP) - ! Needs authentication",
		"claude.ai Atlassian: https://example.com/z (HTTP) - ! Needs authentication",
		`claude.ai Asana: https://example.com/asana (HTTP) - ✘ Failed to connect — HTTP 410: {"error":"gone"}`,
		"plugin:vercel:vercel: https://mcp.vercel.com (HTTP) - ! Needs authentication",
		"plugin:supabase:supabase: https://mcp.supabase.com/mcp (HTTP) - ! Needs authentication",
		"plugin:stripe:stripe: https://mcp.stripe.com (HTTP) - ! Needs authentication",
		"plugin:context7:context7: https://mcp.context7.com/mcp?client=x (HTTP) - ✔ Connected",
		"plugin:github:github: https://api.githubcopilot.com/mcp/ (HTTP) - ! Needs authentication",
		"plugin:playwright:playwright: npx @playwright/mcp@latest - ✔ Connected",
		"plugin:resend:resend: https://mcp.resend.com/mcp (HTTP) - ! Needs authentication",
		"paperclip: node /tmp/paperclip.js --secret tok - ✔ Connected",
		"sharp-search: python3 /tmp/search.py - ◌ Pending",
	}, "\n") + "\n"

	got := parseMCPList(raw)
	if len(got) != 36 {
		t.Fatalf("want 36 servers from 38-line output, got %d: %+v", len(got), got)
	}
	counts := map[string]int{}
	byName := map[string]App{}
	for _, a := range got {
		if a.Group != "mcp" {
			t.Fatalf("wrong group: %+v", a)
		}
		if a.Detail != "" {
			t.Fatalf("URLs/commands must be dropped, got detail %q on %s", a.Detail, a.Name)
		}
		counts[a.State]++
		byName[a.Name] = a
	}
	if counts["failed"] != 1 || counts["needs login"] != 20 || counts["pending"] != 1 || counts["connected"] != 14 {
		t.Fatalf("state counts: %+v", counts)
	}
	if byName["plugin:vercel:vercel"].State != "needs login" {
		t.Fatalf("plugin name with colons: %+v", byName["plugin:vercel:vercel"])
	}
	if byName["plugin:playwright:playwright"].State != "connected" {
		t.Fatalf("playwright plugin: %+v", byName["plugin:playwright:playwright"])
	}
	if byName["claude.ai Asana"].State != "failed" {
		t.Fatalf("asana failed: %+v", byName["claude.ai Asana"])
	}
	if byName["sharp-search"].State != "pending" {
		t.Fatalf("sharp-search pending: %+v", byName["sharp-search"])
	}
	// Ordering: failed first, then needs login, then pending, then connected.
	if got[0].Name != "claude.ai Asana" || got[1].State != "needs login" || got[len(got)-1].State != "connected" {
		t.Fatalf("order: first=%+v second=%+v last=%+v", got[0], got[1], got[len(got)-1])
	}
}

func TestAppsLoginsCached(t *testing.T) {
	// gh and vercel ask their servers (0.4-1.1 s): their states are kept 5 minutes across processes; deep (r) asks again
	e := setup(t)
	td, _ := filepath.Abs("../../testdata")
	origNow := now
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	now = func() time.Time { return at }
	t.Cleanup(func() { now = origNow })
	bins, logs := t.TempDir(), t.TempDir()
	ghLog, vLog := filepath.Join(logs, "gh.log"), filepath.Join(logs, "vercel.log")
	vercelDir := filepath.Join(e.home, ".vercel")
	must(t, os.MkdirAll(vercelDir, 0o755))
	must(t, os.WriteFile(filepath.Join(vercelDir, "auth.json"), []byte(`{}`), 0o600))
	writeFakeBin(t, bins, "vercel", fmt.Sprintf(`echo x >> %q; echo acme`, vLog))
	hosts := filepath.Join(logs, "hosts.json")
	must(t, os.WriteFile(hosts, []byte(`{"hosts":{"github.com":[{"login":"octocat","state":"success","active":true}]}}`), 0o644))
	t.Setenv("FAKE_GH_LOG", ghLog)
	t.Setenv("FAKE_GH_HOSTS", hosts)
	t.Setenv("PATH", bins+":"+filepath.Join(td, "fake-gh")+":"+filepath.Join(td, "fake-t3")+":/usr/bin:/bin")
	calls := func() (int, int) {
		g, _ := os.ReadFile(ghLog)
		v, _ := os.ReadFile(vLog)
		return strings.Count(string(g), "auth\nstatus\n"), strings.Count(string(v), "x\n")
	}
	apps := func(deep bool) map[string]App {
		as, err := machine(t, LocalLabel).(AppsReader).Apps(context.Background(), deep) // a new backend each time, as a new process
		must(t, err)
		m := map[string]App{}
		for _, a := range as {
			m[a.Group+":"+a.Name] = a
		}
		return m
	}
	for i, step := range []struct {
		deep       bool
		later      time.Duration
		gh, vercel int
	}{{false, 0, 1, 1}, {false, 4 * time.Minute, 1, 1}, {true, 0, 2, 2}, {false, 6 * time.Minute, 3, 3}} {
		at = at.Add(step.later)
		m := apps(step.deep)
		if m["cli:gh"].State != "signed in" || m["cli:gh"].Detail != "octocat" || m["cli:vercel"].Detail != "acme" {
			t.Fatalf("step %d: %+v %+v", i, m["cli:gh"], m["cli:vercel"])
		}
		if g, v := calls(); g != step.gh || v != step.vercel {
			t.Fatalf("step %d: gh ran %d times, vercel %d; want %d, %d", i, g, v, step.gh, step.vercel)
		}
	}
}

func TestAppsLoginsNotCachedOnCancel(t *testing.T) {
	// a check cut short by the caller reads "not signed in"; that must not be kept for 5 minutes
	setup(t)
	td, _ := filepath.Abs("../../testdata")
	hosts := filepath.Join(t.TempDir(), "hosts.json")
	must(t, os.WriteFile(hosts, []byte(`{"hosts":{"github.com":[{"login":"octocat","state":"success","active":true}]}}`), 0o644))
	t.Setenv("FAKE_GH_LOG", filepath.Join(t.TempDir(), "gh.log"))
	t.Setenv("FAKE_GH_HOSTS", hosts)
	t.Setenv("PATH", filepath.Join(td, "fake-gh")+":"+filepath.Join(td, "fake-t3")+":/usr/bin:/bin")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l := newLocal()
	l.appCLIs(ctx, false)
	if _, err := os.Stat(cachePath("logins")); err == nil {
		t.Fatal("a canceled check was written to logins.json")
	}
	if a := l.appCLIs(context.Background(), false)[0]; a.State != "signed in" || a.Detail != "octocat" {
		t.Fatalf("after a canceled check: %+v", a)
	}
}

func TestAppsGhPick(t *testing.T) {
	setup(t)
	td, _ := filepath.Abs("../../testdata")
	t.Setenv("PATH", filepath.Join(td, "fake-gh")+":/usr/bin:/bin")
	t.Setenv("FAKE_GH_LOG", filepath.Join(t.TempDir(), "gh.log"))
	hosts := filepath.Join(t.TempDir(), "hosts.json")
	t.Setenv("FAKE_GH_HOSTS", hosts)
	for _, tc := range []struct{ name, hosts, auth, state, login string }{
		{"active github.com account", `{"hosts":{"github.com":[{"login":"old","state":"success"},{"login":"cur","state":"success","active":true}],"ghe.io":[{"login":"ent","state":"success","active":true}]}}`, "0", "signed in", "cur"},
		{"no active github.com: the first entry", `{"hosts":{"ghe.io":[{"login":"ent","state":"success"}],"github.com":[{"login":"gone","state":"error"}]}}`, "1", "signed in", "ent"},
		{"token failed", `{"hosts":{"github.com":[{"login":"cur","state":"error","active":true}]}}`, "1", "needs login", "cur"},
		{"no accounts", `{"hosts":{}}`, "1", "not signed in", ""},
		{"no JSON", ``, "0", "not signed in", ""},
	} {
		must(t, os.WriteFile(hosts, []byte(tc.hosts), 0o644))
		t.Setenv("FAKE_GH_AUTH", tc.auth)
		if a := cliGH(context.Background()); a.State != tc.state || a.Detail != tc.login {
			t.Errorf("%s: %+v", tc.name, a)
		}
	}
}

func TestAppsCliMissing(t *testing.T) {
	setup(t)
	td, _ := filepath.Abs("../../testdata")
	// Only fake-t3 and its tools on PATH; no gh, vercel, stripe, supabase, claude (Linux puts gh in /usr/bin).
	t.Setenv("PATH", filepath.Join(td, "fake-t3")+":"+fakeToolsDir(t))

	b := machine(t, LocalLabel).(AppsReader)
	apps, err := b.Apps(context.Background(), true)
	must(t, err)

	byKey := map[string]App{}
	for _, a := range apps {
		byKey[a.Group+":"+a.Name] = a
	}
	for _, cli := range []string{"gh", "vercel", "stripe", "supabase"} {
		if a, ok := byKey["cli:"+cli]; !ok || a.State != "not installed" {
			t.Fatalf("missing %s: ok=%v %+v", cli, ok, a)
		}
	}
	if a, ok := byKey["mcp:claude"]; !ok || a.State != "not installed" {
		t.Fatalf("missing claude with deep=true: ok=%v %+v", ok, a)
	}
}
