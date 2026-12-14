package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

const (
	ruleUnconfirmed = "tec-h.rules-unconfirmed"
	reasonChanged   = "rules.json changed since you last confirmed it; confirm it in tec-h"
	reasonWeakens   = "rules.json turns rules off or changes caps; confirm it in tec-h"
)

// confirmedFile is ~/.config/tec-h/rules-confirmed.json: project root → SHA-256 of the rules.json bytes the
// owner confirmed (or tec-h recorded on first sight).
func confirmedFile() string { return filepath.Join(paths.Config(), "rules-confirmed.json") }

func readConfirmed() (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(confirmedFile())
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func hashRules(data []byte) string {
	if data == nil {
		return ""
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// RulesState is where root's rules.json stands against rules-confirmed.json, shared by the hook and the UI.
type RulesState struct {
	Hash, Confirmed string // current bytes' hash ("" no file) and the hash on record ("" none)
	Known           bool   // root has a record
	Changed         bool   // Known and Hash != Confirmed: CheckRules denies reasonChanged
	First           bool   // not Known, a file that weakens rules (or does not parse) and no root trusts its hash: denies reasonWeakens
}

// RulesStatus applies the confirm rule to root's rules.json bytes (nil: no file) and their parsed rules (nil:
// they do not parse), read-only. A known root must match its confirmed hash. On first sight a hash confirmed
// for any root, or a file that only adds rules, is trusted. err: rules-confirmed.json unreadable or unparseable.
func RulesStatus(root string, data []byte, r *Rules) (RulesState, error) {
	m, err := readConfirmed()
	if err != nil {
		return RulesState{}, err
	}
	s := RulesState{Hash: hashRules(data)}
	s.Confirmed, s.Known = m[root]
	if s.Known {
		s.Changed = s.Hash != s.Confirmed
		return s, nil
	}
	if data == nil {
		return s, nil
	}
	trusted := r != nil && !r.Weakens()
	for _, h := range m {
		trusted = trusted || h == s.Hash
	}
	s.First = !trusted
	return s, nil
}

// CheckRules is RulesStatus plus the first-sight record: a trusted first-seen file is recorded. The record
// waits at most HookWatchWait for the lock and is skipped when busy (retried next call); the decision stands
// either way.
func CheckRules(ctx context.Context, root string, data []byte, r *Rules) (Decision, error) {
	s, err := RulesStatus(root, data, r)
	if err != nil {
		return Decision{}, err
	}
	switch {
	case s.Changed:
		return Decision{Deny: true, Rule: ruleUnconfirmed, Reason: reasonChanged}, nil
	case s.First:
		return Decision{Deny: true, Rule: ruleUnconfirmed, Reason: reasonWeakens}, nil
	case s.Known || data == nil:
		return Decision{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, HookWatchWait)
	defer cancel()
	err = UpdateWatch(ctx, func(w *Watch) error { return saveConfirmed(w, root, s.Hash) })
	if errors.Is(err, ErrWatchBusy) {
		err = nil
	}
	return Decision{}, err
}

// ConfirmRules records the owner's confirm of root's rules.json, called from tec-h's confirm screen with the
// bytes it showed (nil: the file is gone). It fails when the file on disk no longer matches what was shown.
func ConfirmRules(ctx context.Context, root string, shown []byte) error {
	return UpdateWatch(ctx, func(w *Watch) error {
		disk, err := os.ReadFile(RulesFile(root))
		if errors.Is(err, fs.ErrNotExist) {
			disk, err = nil, nil
		}
		if err != nil {
			return err
		}
		if (disk == nil) != (shown == nil) || !bytes.Equal(disk, shown) {
			return errors.New("rules.json changed after it was shown; review it again")
		}
		return saveConfirmed(w, root, hashRules(disk))
	})
}

// saveConfirmed re-reads rules-confirmed.json under the watch lock, sets root (hash "" removes it) and saves.
func saveConfirmed(w *Watch, root, hash string) error {
	m, err := readConfirmed()
	if err != nil {
		return err
	}
	if hash == "" {
		delete(m, root)
	} else {
		m[root] = hash
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return w.Save(confirmedFile(), b)
}
