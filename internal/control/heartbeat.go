package control

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

// Beat follows one chat's own transcript for the "Guard rules not active" badge (plan W.4). The R3 seam passes
// no tool-use ids, so they come from the transcript: Claude `tool_use` blocks, Codex rollout calls that run
// PreToolUse. A call is judged once its result line is in the transcript, or at its run's end; never by a clock.
type Beat struct {
	Provider string // claude | codex
	Path     string // the chat's transcript file (append-only)
	// LastCompact is the time of the newest compaction line read (zero = none), for ModesActive's since.
	LastCompact time.Time

	off  int64
	open []string // calls seen without a result, in order
}

// line is the part of one transcript line Beat reads (Claude and Codex shapes together).
type line struct {
	Type      string    `json:"type"`
	Subtype   string    `json:"subtype"`
	Timestamp time.Time `json:"timestamp"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Payload struct {
		Type   string `json:"type"`
		Name   string `json:"name"`
		CallID string `json:"call_id"`
	} `json:"payload"`
}

// codexNoHook are the Codex 0.177.1 function tools that run no PreToolUse (codex-rs/core/src/tools:
// unified_exec/write_stdin.rs and code_mode/wait_handler.rs give no pre_tool_use_payload). Pinned like the fixtures.
var codexNoHook = []string{"write_stdin", "wait"}

// Read reads the whole lines appended since the last Read and returns the calls judged now: those whose result
// line arrived, plus, when runEnd, every call still open. A torn last line is read next time.
func (b *Beat) Read(runEnd bool) ([]string, error) {
	f, err := os.Open(b.Path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var judged []string
	if err == nil {
		defer f.Close()
		if _, err := f.Seek(b.off, io.SeekStart); err != nil {
			return nil, err
		}
		r := bufio.NewReader(f)
		for {
			raw, err := r.ReadBytes('\n')
			if err != nil {
				break
			}
			b.off += int64(len(raw))
			var l line
			if json.Unmarshal(raw, &l) != nil {
				continue
			}
			calls, results := b.ids(l)
			b.open = append(b.open, calls...)
			for _, id := range results {
				if i := slices.Index(b.open, id); i >= 0 {
					b.open = slices.Delete(b.open, i, i+1)
					judged = append(judged, id)
				}
			}
		}
	}
	if runEnd {
		judged, b.open = append(judged, b.open...), nil
	}
	return judged, nil
}

// ids returns the hooked calls and the results one transcript line carries.
func (b *Beat) ids(l line) (calls, results []string) {
	switch b.Provider {
	case "claude":
		if l.Type == "system" && l.Subtype == "compact_boundary" {
			b.LastCompact = l.Timestamp
		}
		if l.Type != "assistant" && l.Type != "user" {
			return nil, nil // api-request-blob lines repeat the results
		}
		var blocks []struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			ToolUseID string `json:"tool_use_id"`
		}
		if json.Unmarshal(l.Message.Content, &blocks) != nil {
			return nil, nil // a plain-text prompt
		}
		for _, x := range blocks {
			switch {
			case x.Type == "tool_use" && x.ID != "":
				calls = append(calls, x.ID)
			case x.Type == "tool_result" && x.ToolUseID != "":
				results = append(results, x.ToolUseID)
			}
		}
	case "codex":
		if l.Type == "compacted" {
			b.LastCompact = l.Timestamp
		}
		if l.Type != "response_item" || l.Payload.CallID == "" {
			return nil, nil
		}
		switch p := l.Payload; p.Type {
		case "function_call":
			if !slices.Contains(codexNoHook, p.Name) {
				calls = append(calls, p.CallID)
			}
		case "custom_tool_call":
			if p.Name == "apply_patch" {
				calls = append(calls, p.CallID)
			}
		case "function_call_output", "custom_tool_call_output":
			results = append(results, p.CallID)
		}
	}
	return calls, results
}

// GuardLogPath is ~/.local/state/tec-h/guard-rules.log, where `hook pre-tool` records each decision.
func GuardLogPath() (string, error) { return inDir(paths.State(), "guard-rules.log") }

// GuardLogScan is what health shows from the Guard rules log.
type GuardLogScan struct {
	P95ms         int64      // p95 of the newest p95Window decisions' hook time
	T3RootChanged []string   // T3 threads whose latest `t3:` root differs from their first since `since` (plan W.5)
	T3RootMoves   []RootMove // the same threads with their first and latest root (`t3:` dropped)
	Checks        int        // decisions since local midnight, whatever `since`
}

// RootMove is one chat's rules root change.
type RootMove struct {
	Chat string `json:"chat"`
	From string `json:"from"`
	To   string `json:"to"`
}

const p95Window = 1000

// ScanGuardLog reads the Guard rules log at path (missing = empty), counting only decisions at or after since
// (serve's start), so a change clears when its thread's root is back or serve restarts.
// shortcut: reads the whole log each pass, like Undecided; keep an offset if it grows past a few MB.
func ScanGuardLog(path string, since time.Time) (GuardLogScan, error) {
	var s GuardLogScan
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	defer f.Close()
	first, last := map[string]string{}, map[string]string{}
	var chats []string
	var ms []int64
	now := time.Now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var d struct {
			Ts   time.Time `json:"ts"`
			Chat string    `json:"chat"`
			Root string    `json:"root"`
			Ms   int64     `json:"ms"`
		}
		if json.Unmarshal(sc.Bytes(), &d) != nil {
			continue
		}
		if !d.Ts.Before(midnight) {
			s.Checks++
		}
		if d.Ts.Before(since) {
			continue
		}
		ms = append(ms, d.Ms)
		if !strings.HasPrefix(d.Root, "t3:") {
			continue
		}
		if _, ok := first[d.Chat]; !ok {
			first[d.Chat] = d.Root
			chats = append(chats, d.Chat)
		}
		last[d.Chat] = d.Root
	}
	if err := sc.Err(); err != nil {
		return s, err
	}
	for _, c := range chats {
		if last[c] != first[c] {
			s.T3RootChanged = append(s.T3RootChanged, c)
			s.T3RootMoves = append(s.T3RootMoves, RootMove{c, strings.TrimPrefix(first[c], "t3:"), strings.TrimPrefix(last[c], "t3:")})
		}
	}
	if len(ms) > 0 {
		ms = slices.Clone(ms[max(0, len(ms)-p95Window):])
		slices.Sort(ms)
		s.P95ms = ms[(len(ms)*95+99)/100-1]
	}
	return s, nil
}

// Undecided returns the ids in ids with no decision line for chat in the Guard rules log at path.
// shortcut: reads the whole log each call; keep an offset if it grows past a few MB.
func Undecided(path, chat string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	seen := map[string]bool{}
	if err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var d struct {
				Chat      string `json:"chat"`
				ToolUseID string `json:"tool_use_id"`
			}
			if json.Unmarshal(sc.Bytes(), &d) == nil && d.Chat == chat && d.ToolUseID != "" {
				seen[d.ToolUseID] = true
			}
		}
		if err := sc.Err(); err != nil {
			return nil, err
		}
	}
	var miss []string
	for _, id := range ids {
		if !seen[id] {
			miss = append(miss, id)
		}
	}
	return miss, nil
}
