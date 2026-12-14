package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// FallbackCheck writes the `tec-h fallback check` report to w: each step's account signed in and model allowed.
// ready is false when a step can't run or there are no steps; summary is the report's Ready/Not ready line
// (health.extras shows it). Static: it calls no model.
func FallbackCheck(w io.Writer) (ready bool, summary string, err error) {
	p, err := FallbackPath()
	if err != nil {
		return false, "", err
	}
	cfg, err := LoadFallback(p)
	if err != nil {
		return false, "", fmt.Errorf("fallback.json: %w", err)
	}
	homes, err := accountHomes(filepath.Join(filepath.Dir(p), "accounts.json"))
	if err != nil {
		return false, "", fmt.Errorf("accounts.json: %w", err)
	}
	if cfg.Consent != nil {
		fmt.Fprintf(w, "✓ %-9sagreed %s\n", "Consent", cfg.Consent.At.Local().Format("2 Jan, 15:04"))
	} else {
		fmt.Fprintf(w, "○ %-9soff: Fallback does nothing until you agree in tec-h\n", "Consent")
	}
	bad := 0
	for i, s := range cfg.Steps {
		label := fmt.Sprintf("Step %d", i+1)
		p := Provider(s.Account)
		home, known := homes[s.Account]
		switch {
		case !AllowedModel(p, s.Model):
			bad++
			fmt.Fprintf(w, "✕ %-9s%s, %s: not allowed\n  tec-h never uses Fable, and the highest Claude model it runs is opus-5-5.\n  Change the step in Fallback settings.\n", label, s.Account, s.Model)
		case !known || !signedIn(p, home):
			bad++
			fmt.Fprintf(w, "✕ %-9s%s, %s: not signed in\n  Run tec-h setup to sign in, or remove the step in Fallback settings.\n", label, s.Account, s.Model)
		default:
			fmt.Fprintf(w, "✓ %-9s%s, %s: signed in, model allowed\n", label, s.Account, s.Model)
		}
	}
	switch {
	case len(cfg.Steps) == 0:
		summary = "Not ready: Fallback has no steps."
	case bad == 1:
		summary = "Not ready: 1 step can't run."
	case bad > 1:
		summary = fmt.Sprintf("Not ready: %d steps can't run.", bad)
	default:
		summary = "Ready: every step can run."
	}
	fmt.Fprintf(w, "\n%s\nThis check calls no model.\n", summary)
	return bad == 0 && len(cfg.Steps) > 0, summary, nil
}

// accountHomes maps account ids ("claude", "claude:work") to their CLI home from accounts.json; a
// provider's default account is always known, with the CLI's own home ("").
// shortcut: reads accounts.json's three keys itself; use accounts.Load (R3.S4) once it is in r2 (R3.M merge).
func accountHomes(path string) (map[string]string, error) {
	homes := map[string]string{"claude": "", "codex": ""}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return homes, nil
	}
	if err != nil {
		return nil, err
	}
	var as []struct{ Label, Provider, Dir string }
	if err := json.Unmarshal(b, &as); err != nil {
		return nil, err
	}
	for _, a := range as {
		if a.Label != "default" {
			homes[a.Provider+":"+a.Label] = a.Dir
		}
	}
	return homes, nil
}

// signedIn runs `claude auth status` / `codex login status` on the account's home: exit 0 is signed in.
func signedIn(provider, home string) bool {
	args, env := []string{"auth", "status"}, "CLAUDE_CONFIG_DIR"
	if provider == "codex" {
		args, env = []string{"login", "status"}, "CODEX_HOME"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, provider, args...)
	// The default account ("") runs on the CLI's own home, never one inherited from this shell.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { k, _, _ := strings.Cut(kv, "="); return k == env })
	if home != "" {
		cmd.Env = append(cmd.Env, env+"="+home)
	}
	return cmd.Run() == nil
}
