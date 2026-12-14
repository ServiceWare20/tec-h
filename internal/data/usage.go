package data

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type Limit struct {
	Window   string // "5h" or "week"
	UsedPct  float64
	ResetsAt time.Time
}

// Usage is one subscription's limits, as of the provider's last write; nothing here asks the provider.
type Usage struct {
	Instance, Name, Driver string    // settings.json providerInstances id, displayName (else id), driver
	Limits                 []Limit   // empty = no numbers
	AsOf                   time.Time // when the provider wrote them; zero = no numbers
	Plan                   string    // codex plan_type when present
}

// UsageReader is implemented by the local and remote backends; the UI type-asserts it, like AgentReader.
type UsageReader interface {
	Usage(ctx context.Context) ([]Usage, error)
}

const (
	codexTail    = 4 << 20            // bytes read from the end of the newest Codex session file
	claudeLogCap = 64 << 20           // a provider log is read whole up to this; T3 rotates them at about 10 MB
	maxLogLine   = 1 << 20            // longer lines are skipped
	staleAfter   = 7 * 24 * time.Hour // older files hold numbers from before the weekly window reset; every newer file is read (owner)
)

// Usage lists the subscriptions in the model picker's rail order, with the numbers the providers last logged.
func (l *local) Usage(ctx context.Context) ([]Usage, error) {
	s, err := l.settings()
	if err != nil {
		return nil, err
	}
	var us []Usage
	for _, p := range l.providers(s) {
		us = append(us, Usage{Instance: p.ID, Name: cmp.Or(p.Name, p.ID), Driver: p.Driver})
	}
	claude := map[string]*Usage{}
	for i := range us {
		switch {
		case us[i].Driver == "claudeAgent":
			claude[us[i].Instance] = &us[i]
		// shortcut: only the built-in codex instance reads ~/.codex; another codex instance with its own home shows no numbers until it is needed.
		case us[i].Instance == "codex":
			codexUsage(&us[i])
		}
	}
	l.claudeUsage(claude)
	return us, nil
}

type logFile struct {
	path string
	mod  time.Time
}

// newestFirst stats the files matching pattern and sorts them by mtime, newest first.
func newestFirst(pattern string) []logFile {
	paths, _ := filepath.Glob(pattern)
	var fs []logFile
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			fs = append(fs, logFile{p, fi.ModTime()})
		}
	}
	slices.SortFunc(fs, func(a, b logFile) int { return b.mod.Compare(a.mod) })
	return fs
}

// tailLines returns the whole lines in the last n bytes of a file, skipping lines over maxLogLine.
func tailLines(path string, n int64) [][]byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	off := max(0, fi.Size()-n)
	b, err := io.ReadAll(io.NewSectionReader(f, off, n))
	if err != nil {
		return nil
	}
	lines := bytes.Split(b, []byte("\n"))
	if off > 0 {
		lines = lines[1:] // starts mid-line
	}
	return slices.DeleteFunc(lines, func(l []byte) bool { return len(l) > maxLogLine })
}

type rawRateEvent struct {
	ProviderSessionID string `json:"providerSessionId"`
	Event             struct {
		Payload struct {
			Type          string
			RateLimitInfo struct {
				UnifiedWindows map[string]struct {
					Utilization float64
					ResetsAt    int64
				}
			} `json:"rate_limit_info"`
		}
	}
}

// claudeUsage keeps the newest rate_limit_event per instance from T3's provider logs.
// A file's mtime bounds the times of the events in it, so files are read newest-first until none left can be newer.
func (l *local) claudeUsage(want map[string]*Usage) {
	rateEvents(newestFirst(filepath.Join(l.dir, "logs", "provider", "events.*.log*")), want)
}

// rateEvents reads the listed logs (newest mtime first) into want.
func rateEvents(fs []logFile, want map[string]*Usage) {
	for _, f := range fs {
		if now().Sub(f.mod) > staleAfter || !anyBefore(want, f.mod) {
			return
		}
		for _, line := range tailLines(f.path, claudeLogCap) {
			if !bytes.Contains(line, []byte("rate_limit_event")) {
				continue
			}
			id, at, limits := parseRateEvent(line)
			if u := want[id]; u != nil && len(limits) > 0 && at.After(u.AsOf) {
				u.AsOf, u.Limits = at, limits
			}
		}
	}
}

// anyBefore reports whether some instance has no event as new as t.
func anyBefore(us map[string]*Usage, t time.Time) bool {
	for _, u := range us {
		if u.AsOf.Before(t) {
			return true
		}
	}
	return false
}

// parseRateEvent reads `[<time>] <tag>: {json}`; any line it cannot read gives no limits.
func parseRateEvent(line []byte) (instance string, at time.Time, limits []Limit) {
	ts, rest, ok := bytes.Cut(bytes.TrimPrefix(line, []byte("[")), []byte("]"))
	i := bytes.IndexByte(rest, '{')
	var ev rawRateEvent
	if !ok || i < 0 || json.Unmarshal(rest[i:], &ev) != nil || ev.Event.Payload.Type != "rate_limit_event" {
		return "", at, nil
	}
	at, err := time.Parse(time.RFC3339Nano, string(ts))
	if err != nil {
		return "", at, nil
	}
	_, after, _ := strings.Cut(ev.ProviderSessionID, "provider-instance:")
	instance, _, _ = strings.Cut(after, ":")
	ws := ev.Event.Payload.RateLimitInfo.UnifiedWindows
	for _, w := range [][2]string{{"five_hour", "5h"}, {"seven_day", "week"}} {
		if v, ok := ws[w[0]]; ok {
			limits = append(limits, Limit{w[1], v.Utilization * 100, time.Unix(v.ResetsAt, 0).UTC()})
		}
	}
	return instance, at, limits
}

var codexWindows = map[int]string{300: "5h", 10080: "week"} // window_minutes

type codexWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
}

// codexUsage reads the last token_count event with rate_limits from the newest Codex session file.
func codexUsage(u *Usage) {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		h, _ := os.UserHomeDir()
		home = filepath.Join(h, ".codex")
	}
	fs := newestFirst(filepath.Join(home, "sessions", "*", "*", "*", "*.jsonl"))
	if len(fs) == 0 {
		return
	}
	for _, line := range tailLines(fs[0].path, codexTail) {
		if !bytes.Contains(line, []byte("rate_limits")) {
			continue
		}
		var ev struct {
			Timestamp time.Time
			Payload   struct {
				Type       string
				RateLimits *struct {
					Primary, Secondary *codexWindow
					PlanType           string `json:"plan_type"`
				} `json:"rate_limits"`
			}
		}
		if json.Unmarshal(line, &ev) != nil || ev.Payload.Type != "token_count" || ev.Payload.RateLimits == nil {
			continue
		}
		var limits []Limit
		for _, w := range []*codexWindow{ev.Payload.RateLimits.Primary, ev.Payload.RateLimits.Secondary} {
			if w != nil && codexWindows[w.WindowMinutes] != "" {
				limits = append(limits, Limit{codexWindows[w.WindowMinutes], w.UsedPercent, time.Unix(w.ResetsAt, 0).UTC()})
			}
		}
		if len(limits) > 0 {
			u.Limits, u.AsOf, u.Plan = limits, ev.Timestamp, ev.Payload.RateLimits.PlanType
		}
	}
}
