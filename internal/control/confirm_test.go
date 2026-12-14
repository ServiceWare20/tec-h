package control

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

const (
	rulesBlockOnly = `{"block":[{"id":"no-deploy","prefix":["make","deploy"],"reason":"deploys go through CI"}]}`
	rulesWithOff   = `{"off":[{"id":"git.push-force","reason":"solo repo"}]}`
	rulesWithCaps  = `{"caps":[{"id":"long-jobs","reason":"overnight runs","max_usd":5}]}`
)

func writeRules(t *testing.T, root, src string) []byte {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".tec-h"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(RulesFile(root), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return []byte(src)
}

// check runs the hook's confirm step on the file as it is on disk.
func check(t *testing.T, root string) Decision {
	t.Helper()
	data, err := os.ReadFile(RulesFile(root))
	if err != nil {
		data = nil
	}
	var r *Rules
	if data != nil {
		if r, err = ParseRules(data); err != nil {
			t.Fatal(err)
		}
	}
	d, err := CheckRules(context.Background(), root, data, r)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func confirmed(t *testing.T) map[string]string {
	t.Helper()
	m := map[string]string{}
	b, err := os.ReadFile(filepath.Join(paths.Config(), "rules-confirmed.json"))
	if err == nil {
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func TestRulesConfirm(t *testing.T) {
	home := setHome(t)
	ctx := context.Background()
	a, b, c, d := filepath.Join(home, "a"), filepath.Join(home, "b"), filepath.Join(home, "c"), filepath.Join(home, "d")

	// No file: nothing to confirm, nothing recorded.
	if dec := check(t, a); dec.Deny || len(confirmed(t)) != 0 {
		t.Fatalf("no file: %+v, recorded %v", dec, confirmed(t))
	}

	// First sight, only adds rules: trusted and recorded.
	blockOnly := writeRules(t, a, rulesBlockOnly)
	if dec := check(t, a); dec.Deny || confirmed(t)[a] != sha(blockOnly) {
		t.Fatalf("first-seen block-only: %+v, recorded %v", dec, confirmed(t))
	}

	// An agent's change to a known root denies until confirmed.
	withOff := writeRules(t, a, rulesWithOff)
	if dec := check(t, a); !dec.Deny || dec.Rule != ruleUnconfirmed || dec.Reason != reasonChanged {
		t.Fatalf("changed: %+v", dec)
	}
	if err := ConfirmRules(ctx, a, blockOnly); err == nil {
		t.Fatal("confirming bytes that are not on disk must fail")
	}
	if err := ConfirmRules(ctx, a, withOff); err != nil {
		t.Fatal(err)
	}
	if dec := check(t, a); dec.Deny {
		t.Fatalf("after confirm: %+v", dec)
	}

	// Removal of a known file denies until confirmed.
	if err := os.Remove(RulesFile(a)); err != nil {
		t.Fatal(err)
	}
	if dec := check(t, a); !dec.Deny || dec.Reason != reasonChanged {
		t.Fatalf("removed: %+v", dec)
	}
	if err := ConfirmRules(ctx, a, nil); err != nil {
		t.Fatal(err)
	}
	if dec := check(t, a); dec.Deny {
		t.Fatalf("after confirming removal: %+v", dec)
	}

	// First sight with off or caps: denied until confirmed.
	writeRules(t, b, rulesWithOff+"\n")
	if dec := check(t, b); !dec.Deny || dec.Rule != ruleUnconfirmed {
		t.Fatalf("first-seen off: %+v", dec)
	}
	writeRules(t, c, rulesWithCaps)
	if dec := check(t, c); !dec.Deny {
		t.Fatalf("first-seen caps: %+v", dec)
	}
	if _, ok := confirmed(t)[c]; ok {
		t.Fatal("a weakening first sight must not be recorded")
	}

	// A new worktree of a file already confirmed elsewhere: trusted and recorded, no watch alarm.
	writeRules(t, a, rulesWithOff)
	if err := ConfirmRules(ctx, a, withOff); err != nil {
		t.Fatal(err)
	}
	writeRules(t, d, rulesWithOff)
	if dec := check(t, d); dec.Deny || confirmed(t)[d] != sha(withOff) {
		t.Fatalf("worktree of confirmed file: %+v, recorded %v", dec, confirmed(t))
	}
	w, err := LoadWatch()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(paths.Config(), "rules-confirmed.json")
	disk, _ := os.ReadFile(file)
	if w.Baseline[file] != sha(disk) || len(w.Pending) != 0 {
		t.Fatalf("watch baseline %q, disk %q, pending %v", w.Baseline[file], sha(disk), w.Pending)
	}
}

// holdWatchLock takes the watch.json lock through its own descriptor (flock locks are per open file).
func holdWatchLock(t *testing.T) func() {
	t.Helper()
	if err := os.MkdirAll(paths.State(), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(paths.State(), "watch.json.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	return func() { f.Close() }
}

func TestRulesConfirmBusySkipsRecord(t *testing.T) {
	home := setHome(t)
	root := filepath.Join(home, "p")
	writeRules(t, root, rulesBlockOnly)
	release := holdWatchLock(t)
	defer release()
	if dec := check(t, root); dec.Deny {
		t.Fatalf("busy lock must not change the decision: %+v", dec)
	}
	if _, ok := confirmed(t)[root]; ok {
		t.Fatal("record must be skipped while the lock is held")
	}
}

// TestRulesStatusSharedByHookAndUI: RulesStatus (the UI's read) and CheckRules (the hook) agree on every case.
func TestRulesStatusSharedByHookAndUI(t *testing.T) {
	blockOnly, withOff := sha([]byte(rulesBlockOnly)), sha([]byte(rulesWithOff))
	rows := []struct {
		name   string
		rules  string // "" no file
		conf   string // raw rules-confirmed.json, "" none; ROOT is replaced by the root
		want   RulesState
		reason string // CheckRules' deny reason, "" allow
		err    bool
	}{
		{name: "no record", want: RulesState{}},
		{name: "same hash", rules: rulesWithOff, conf: `{"ROOT":"` + withOff + `"}`,
			want: RulesState{Hash: withOff, Confirmed: withOff, Known: true}},
		{name: "changed", rules: rulesWithOff, conf: `{"ROOT":"` + blockOnly + `"}`,
			want: RulesState{Hash: withOff, Confirmed: blockOnly, Known: true, Changed: true}, reason: reasonChanged},
		{name: "removed", conf: `{"ROOT":"` + blockOnly + `"}`,
			want: RulesState{Confirmed: blockOnly, Known: true, Changed: true}, reason: reasonChanged},
		{name: "first weakens", rules: rulesWithOff,
			want: RulesState{Hash: withOff, First: true}, reason: reasonWeakens},
		{name: "first adds only", rules: rulesBlockOnly, want: RulesState{Hash: blockOnly}},
		{name: "hash trusted by another root", rules: rulesWithOff, conf: `{"/elsewhere":"` + withOff + `"}`,
			want: RulesState{Hash: withOff}},
		{name: "unparseable confirmed file", rules: rulesBlockOnly, conf: `{not json`, err: true},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			home := setHome(t)
			root := filepath.Join(home, "p")
			var data []byte
			var r *Rules
			if row.rules != "" {
				data = writeRules(t, root, row.rules)
				var err error
				if r, err = ParseRules(data); err != nil {
					t.Fatal(err)
				}
			}
			if row.conf != "" {
				if err := os.MkdirAll(paths.Config(), 0o700); err != nil {
					t.Fatal(err)
				}
				src := strings.ReplaceAll(row.conf, "ROOT", root)
				if err := os.WriteFile(filepath.Join(paths.Config(), "rules-confirmed.json"), []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			st, serr := RulesStatus(root, data, r) // first: CheckRules may record a first sight
			d, derr := CheckRules(context.Background(), root, data, r)
			if row.err {
				if serr == nil || derr == nil {
					t.Fatalf("unparseable confirmed file must fail both: status %v, check %v", serr, derr)
				}
				return
			}
			if serr != nil || derr != nil {
				t.Fatalf("status %v, check %v", serr, derr)
			}
			if st != row.want {
				t.Fatalf("RulesStatus = %+v, want %+v", st, row.want)
			}
			if d.Deny != (row.reason != "") || d.Reason != row.reason || d.Deny != (st.Changed || st.First) {
				t.Fatalf("CheckRules = %+v, want reason %q, status %+v", d, row.reason, st)
			}
		})
	}
}
