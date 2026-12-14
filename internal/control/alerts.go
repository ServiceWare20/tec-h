package control

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

// AlertsMax caps what one `hook alerts` call prints (Claude's additionalContext cap, trial T3.b); stops past
// it stay queued for the next call.
const AlertsMax = 9000

// Stop is one line of guard-stops.jsonl: a Guard stop the user made in a chat (plan W.3).
type Stop struct {
	At   time.Time `json:"at"`
	Chat string    `json:"chat"`
	Text string    `json:"text"`
}

func stopsPath() (string, error) { return inDir(paths.State(), "guard-stops.jsonl") }

// AppendStop records a Guard stop of chat for the chat's next `hook alerts`: target is what was stopped
// ("pid 4242", from data.StopResult's TargetKind and TargetID) and why what for ("9.1 GB > 6 GB cap (rule
// caps.memory)"). The caller records only stops that happened (StopResult.Stopped); control cannot import data,
// which imports own, which imports control.
func AppendStop(chat, target, why string, now time.Time) error {
	if chat == "" {
		return nil
	}
	p, err := stopsPath()
	if err != nil {
		return err
	}
	b, err := json.Marshal(Stop{now, chat, "Guard stopped " + target + ": " + why})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}

// StopsSince returns chat's stops in the file at path from byte offset off, as many as fit in max characters
// together, and the offset just past the last one returned (or past the last whole line read, when none fit
// or none are chat's). A torn last line is left for the next call.
func StopsSince(path, chat string, off int64, max int) ([]Stop, int64, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, off, nil
	}
	if err != nil {
		return nil, off, err
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, off, err
	}
	var out []Stop
	size := 0
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil { // io.EOF: a torn or missing last line
			return out, off, nil
		}
		var s Stop
		if json.Unmarshal(line, &s) == nil && s.Chat == chat {
			n := len([]rune(s.Text)) + 1
			if len(out) > 0 && size+n > max {
				return out, off, nil
			}
			out, size = append(out, s), size+n
		}
		off += int64(len(line))
	}
}

// Alerts is what `hook alerts --chat <id>` prints: the chat's Guard stops not yet shown, one per line, at most
// AlertsMax characters (one longer stop is cut to it). It records the shown offset, so each stop is shown once.
func Alerts(chat string) (string, error) {
	if chat == "" {
		return "", nil
	}
	p, err := stopsPath()
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	lock, err := os.OpenFile(p+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", err
	}
	defer lock.Close() // closing releases the flock; two hooks of one chat never both show a stop
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return "", err
	}
	offs := map[string]int64{}
	if b, err := os.ReadFile(p + ".offsets"); err == nil {
		json.Unmarshal(b, &offs) // a broken offsets file starts over: a stop shown twice beats one lost
	}
	stops, next, err := StopsSince(p, chat, offs[chat], AlertsMax)
	if err != nil || next == offs[chat] {
		return "", err
	}
	offs[chat] = next
	b, err := json.Marshal(offs)
	if err != nil {
		return "", err
	}
	if err := writeAtomic(p+".offsets", b); err != nil {
		return "", err
	}
	lines := make([]string, len(stops))
	for i, s := range stops {
		lines[i] = s.Text
	}
	text := []rune(strings.Join(lines, "\n"))
	return string(text[:min(len(text), AlertsMax)]), nil
}
