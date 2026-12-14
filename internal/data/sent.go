package data

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// The sent list holds the ids of messages and chats this machine's tec-h sent, so they read "you" (R3-8):
// T3 stores a `t3 thread send` exactly like an agent's MCP send. Ids only, never text.
type sentList struct {
	Messages []string `json:"messages"`
	Threads  []string `json:"threads"`
}

const (
	sentMax      = 20000   // entries kept per list, newest last
	sentMaxBytes = 2 << 20 // a bigger file is treated as empty
	sentNote     = `tec-h could not note this message as yours; it may show as "via T3 CLI".`
	sentReadNote = `tec-h's list of messages you sent could not be read and starts again; older ones may show as "via T3 CLI".`
)

var (
	lockRetry    = 20 * time.Millisecond
	lockWait     = 2 * time.Second
	lockStale    = 30 * time.Second
	sentParses   atomic.Int64 // test seam: how often the file was parsed
	errNoSentDir = errors.New("no home folder")
)

// sentPath sits beside the session file; with no home and no XDG_CONFIG_HOME there is none, never a relative one.
func sentPath() (string, error) {
	p, err := sessionPath()
	if err != nil {
		return "", errNoSentDir
	}
	dir := filepath.Dir(p)
	cur := filepath.Join(dir, "tec-h-sent.json")
	if _, err := os.Lstat(cur); errors.Is(err, fs.ErrNotExist) {
		os.Rename(filepath.Join(dir, "t3c-sent.json"), cur) // alias: t3c; carries the list over once, a missing old file is fine
	}
	return cur, nil
}

// readSentFile parses the list; ok is false for a file that is too big, not JSON or of the wrong shape.
func readSentFile(path string) (s sentList, ok bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return s, true, err
	}
	defer f.Close()
	sentParses.Add(1)
	b, err := io.ReadAll(io.LimitReader(f, sentMaxBytes+1))
	if err != nil {
		return s, true, err
	}
	if len(b) > sentMaxBytes || json.Unmarshal(b, &s) != nil {
		return sentList{}, false, nil
	}
	return s, true, nil
}

// recordSent adds id to the "messages" or "threads" list under the lock file; it returns sentNote when it could not.
// With no home folder nothing is recorded and nothing is said: there is nowhere to keep the list.
func recordSent(kind, id string) string {
	path, err := sentPath()
	if err != nil || id == "" {
		return ""
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return sentNote
	}
	unlock, err := lockSent(path + ".lock")
	if err != nil {
		return sentNote
	}
	defer unlock()
	s, _, err := readSentFile(path) // a broken file starts fresh
	if err != nil && !os.IsNotExist(err) {
		return sentNote
	}
	list := &s.Messages
	if kind == "threads" {
		list = &s.Threads
	}
	*list = append(*list, id)
	if len(*list) > sentMax {
		*list = (*list)[len(*list)-sentMax:]
	}
	if saveJSON(path, s) != nil {
		return sentNote
	}
	return ""
}

// lockSent takes the lock file, retrying for lockWait; one older than lockStale is a crashed holder's and is removed.
// shortcut: two writers that both find the same stale lock can both take it and one id is lost; needs a crashed holder
// plus two sends within milliseconds; upgrade to rename-then-create if it is ever seen.
func lockSent(lock string) (func(), error) {
	deadline := time.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			return func() { os.Remove(lock) }, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		if fi, err := os.Stat(lock); err == nil && time.Since(fi.ModTime()) > lockStale {
			os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return nil, errors.New("sent list is locked")
		}
		time.Sleep(lockRetry)
	}
}

// sentCache re-reads the list only when its mtime or size changes, so a 1.5 s poll costs one stat.
type sentCache struct {
	mu       sync.Mutex
	read     bool
	mod      time.Time
	size     int64
	messages map[string]bool
	threads  map[string]bool
}

// load returns the current sets and, once per broken file, sentReadNote.
func (c *sentCache) load() (messages, threads map[string]bool, note string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	path, err := sentPath()
	if err != nil {
		return nil, nil, ""
	}
	fi, err := os.Stat(path)
	if err != nil {
		c.read, c.messages, c.threads = false, nil, nil
		return nil, nil, ""
	}
	if c.read && fi.ModTime().Equal(c.mod) && fi.Size() == c.size {
		return c.messages, c.threads, ""
	}
	c.read, c.mod, c.size = true, fi.ModTime(), fi.Size()
	s, ok, err := readSentFile(path)
	c.messages, c.threads = set(s.Messages), set(s.Threads)
	if !ok {
		note = sentReadNote
	}
	if err != nil {
		c.read = false
	}
	return c.messages, c.threads, note
}

func set(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}
