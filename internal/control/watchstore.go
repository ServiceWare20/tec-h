package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

// Watch is watch.json: the hashes of tec-h's own last writes of the files it guards (plan W.5).
type Watch struct {
	Baseline map[string]string `json:"baseline"` // path → SHA-256 of tec-h's own last write
	Pending  map[string]string `json:"pending"`  // path → hash of a write in progress
	Roots    map[string]string `json:"roots"`    // chat → rules root at its first start
	file     string
}

// HookWatchWait is how long the hook waits for the watch.json lock before it skips its record.
const HookWatchWait = 500 * time.Millisecond

// ErrWatchBusy is returned when ctx ends before the watch.json lock is free.
var ErrWatchBusy = errors.New("watch.json is locked by another tec-h process")

// LoadWatch reads watch.json without the lock (it is only ever replaced by rename).
func LoadWatch() (*Watch, error) {
	if paths.State() == "" {
		return nil, errors.New("no state folder (HOME unset)")
	}
	return readWatch(filepath.Join(paths.State(), "watch.json"))
}

func readWatch(file string) (*Watch, error) {
	w := &Watch{file: file}
	b, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, w); err != nil {
			return nil, err
		}
	}
	for _, m := range []*map[string]string{&w.Baseline, &w.Pending, &w.Roots} {
		if *m == nil {
			*m = map[string]string{}
		}
	}
	return w, nil
}

// UpdateWatch is the only writer of watch.json. Under an flock on the fixed file watch.json.lock it
// re-reads watch.json, applies fn to that copy and writes it back (temp + rename). The kernel drops the
// lock when its holder dies, so a SIGKILLed hook never leaves it held. It waits for the lock until ctx
// ends (the hook passes HookWatchWait, serve 5 s), then returns ErrWatchBusy. Callers never nest it.
func UpdateWatch(ctx context.Context, fn func(*Watch) error) error {
	dir := paths.State()
	if dir == "" {
		return errors.New("no state folder (HOME unset)")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "watch.json.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close() // closing the last descriptor releases the flock
	for syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		select {
		case <-ctx.Done():
			return ErrWatchBusy
		case <-time.After(10 * time.Millisecond):
		}
	}
	w, err := readWatch(filepath.Join(dir, "watch.json"))
	if err != nil {
		return err
	}
	if err := fn(w); err != nil {
		return err
	}
	return w.write()
}

func (w *Watch) write() error {
	b, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(w.file, b)
}

// Save writes a watched file from inside an UpdateWatch closure: its hash goes into watch.json as
// pending first, then the file is written (temp + rename, 0600), then the hash becomes its baseline.
// A crash between the steps leaves a pending hash that W.5 accepts at the next start, never an alarm.
func (w *Watch) Save(file string, data []byte) error {
	h := sha256.Sum256(data)
	hash := hex.EncodeToString(h[:])
	w.Pending[file] = hash
	if err := w.write(); err != nil {
		return err
	}
	if err := writeAtomic(file, data); err != nil {
		return err
	}
	w.Baseline[file] = hash
	delete(w.Pending, file)
	return nil
}

// writeAtomic writes data to file through a temp file in the same folder (0700) and a rename, 0600.
func writeAtomic(file string, data []byte) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(file)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}
