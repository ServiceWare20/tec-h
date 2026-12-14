// Package accounts keeps tec-h's provider accounts (accounts.json) and other machines (machines.json)
// in the config folder. Only labels, providers and folder names are stored: never a token (plan R3.S4).
package accounts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

// Default is the label of a provider's own default home (~/.claude, ~/.codex); its Dir is "",
// so no CLAUDE_CONFIG_DIR / CODEX_HOME is set for it.
const Default = "default"

// Account is one provider sign-in: Dir is the CLI's config home (CLAUDE_CONFIG_DIR or CODEX_HOME).
type Account struct {
	Label    string `json:"label"`
	Provider string `json:"provider"`
	Dir      string `json:"dir,omitempty"`
}

// Providers that have accounts; ACP agents sign in on their own and are never stored.
var Providers = []string{"claude", "codex"}

// LabelRe is the rule for account and machine labels (same as data.labelRe; this package imports no other).
var LabelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// Load reads accounts.json; a missing file is no accounts.
func Load() ([]Account, error) {
	var a []Account
	if err := load("accounts.json", &a); err != nil {
		return nil, err
	}
	return a, checkAccounts(a)
}

// Save writes accounts.json atomically, 0600 in a 0700 folder, after checking every entry.
func Save(a []Account) error {
	if err := checkAccounts(a); err != nil {
		return err
	}
	return save("accounts.json", a)
}

func checkAccounts(a []Account) error {
	// a label names one folder (accounts/<label>), so it is unique across providers and without regard to case
	// (macOS disks ignore case); default is per provider
	seen := map[[2]string]bool{}
	for _, x := range a {
		key := [2]string{"", strings.ToLower(x.Label)}
		if x.Label == Default {
			key[0] = x.Provider
		}
		switch {
		case !LabelRe.MatchString(x.Label):
			return fmt.Errorf("account %q: bad label", x.Label)
		case x.Provider != "claude" && x.Provider != "codex":
			return fmt.Errorf("account %q: unknown provider %q", x.Label, x.Provider)
		case x.Label == Default && x.Dir != "":
			return fmt.Errorf("account %q: the default account has no folder", x.Label)
		case x.Label != Default && !filepath.IsAbs(x.Dir):
			return fmt.Errorf("account %q: folder must be an absolute path", x.Label)
		case seen[key]:
			return fmt.Errorf("account %q: there is already an account with that name", x.Label)
		}
		seen[key] = true
	}
	return nil
}

func file(name string) (string, error) {
	d := paths.Config()
	if d == "" {
		return "", errors.New("no home folder for tec-h's config")
	}
	return filepath.Join(d, name), nil
}

func load(name string, v any) error {
	p, err := file(name)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	return nil
}

// save is data.saveJSON's atomic write (temp file + rename), copied: data imports this package.
func save(name string, v any) error {
	p, err := file(name)
	if err != nil {
		return err
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, name+"-*.tmp") // CreateTemp makes it 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(v); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}
