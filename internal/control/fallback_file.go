package control

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

// FallbackConfig is fallback.json: the default steps, per-chat overrides and the user's consent.
// No consent (nil) means Fallback is off; withdrawing consent removes it.
type FallbackConfig struct {
	Steps   []Step            `json:"steps"`
	Chats   map[string][]Step `json:"chats,omitempty"`
	Consent *Consent          `json:"consent,omitempty"`
}

// Consent records when the user agreed and to which version of the consent text (Q2).
type Consent struct {
	At          time.Time `json:"at"`
	CopyVersion string    `json:"copy_version"`
	Text        []string  `json:"text,omitempty"` // the consent lines agreed to, so a new version can show what changed (Q5)
}

// FallbackPath is ~/.config/tec-h/fallback.json (a Guard rules built-in protected path, G.1.1).
func FallbackPath() (string, error) { return inDir(paths.Config(), "fallback.json") }

// FallbackLogPath is ~/.local/state/tec-h/fallback.log, one FallbackEntry per line.
func FallbackLogPath() (string, error) { return inDir(paths.State(), "fallback.log") }

// inDir refuses an empty folder (no home), so a file never lands relative to the current folder.
func inDir(dir, name string) (string, error) {
	if dir == "" {
		return "", errors.New("no home folder for tec-h's " + name)
	}
	return filepath.Join(dir, name), nil
}

// LoadFallback reads fallback.json; a missing file is an empty config (Fallback off).
func LoadFallback(path string) (FallbackConfig, error) {
	var c FallbackConfig
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

// SaveFallback writes fallback.json atomically (temp file + rename, 0600) and returns the hex SHA-256
// of the saved bytes, which the daemon keeps to spot a change made outside tec-h (W.5).
func SaveFallback(path string, c FallbackConfig) (string, error) {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", err
	}
	b = append(b, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".fallback-*.json") // CreateTemp makes it 0600
	if err != nil {
		return "", err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// FallbackEntry is one fallback.log line. RunID is the run of tec-h's own continue send, so the UI can label
// that message "tec-h Fallback".
type FallbackEntry struct {
	At      time.Time `json:"at"`
	Chat    string    `json:"chat"`
	From    Step      `json:"from"`
	To      Step      `json:"to"`
	Rule    string    `json:"rule"`
	ResetAt time.Time `json:"reset_at,omitzero"`
	IdemKey string    `json:"idem_key"`
	Result  string    `json:"result"` // "moved" or "failed: <reason>"
	RunID   string    `json:"run_id,omitempty"`
	Turns   int       `json:"turns,omitempty"` // messages in the handoff text; 0: same-provider resume (whole transcript)
	Bytes   int       `json:"bytes,omitempty"` // the handoff text's size
}

// AppendFallbackLog adds e to the log at path (0600, folder 0700). After a torn last line it starts a
// new line, so e (and its idem_key) is never lost with the torn one.
func AppendFallbackLog(path string, e FallbackEntry) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, fi.Size()-1); err == nil && last[0] != '\n' {
			b = append([]byte{'\n'}, b...)
		}
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// ReadFallbackLog returns chat's log entries in order ("" = every chat); a missing log is none, a line
// that does not parse (a torn write) is skipped.
func ReadFallbackLog(path, chat string) ([]FallbackEntry, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []FallbackEntry
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var e FallbackEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil && (chat == "" || e.Chat == chat) {
			out = append(out, e)
		}
	}
	return out, sc.Err()
}
