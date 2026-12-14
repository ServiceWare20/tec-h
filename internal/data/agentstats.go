package data

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// AgentStats is one sub-agent row. Source "turns" | "transcript" | "parent" (no data of its own: tokens shown "in parent", cost ~?).
type AgentStats struct {
	Agent
	ChatID, ChatTitle, Source string
	Tok                       Tokens
	Cost                      Cost
	Turns                     int
}

const transcriptLineMax = 1 << 20

func (l *local) AgentStats(ctx context.Context, project string) ([]AgentStats, error) {
	db, err := l.openDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	d, err := l.loadStats(ctx, db)
	if err != nil {
		return nil, err
	}
	rows := l.agentRows(d, project)
	files := map[string]taskFiles{}
	for i := range rows {
		if s, ok := d.subs[rows[i].ThreadID]; !ok || s.origin != "provider_native" {
			if err := l.fill(ctx, db, &rows[i].Agent, files); err != nil {
				return nil, err
			}
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].StartedAt.Equal(rows[j].StartedAt) {
			return rows[i].StartedAt.After(rows[j].StartedAt)
		}
		return rows[i].ThreadID < rows[j].ThreadID
	})
	return rows, nil
}

// agentRows is one row per agent below a listed chat of project ("" = all), each with its own tokens only, so a
// chat's roll-up counts every agent once. A native agent's fields come from its subagents row; an app-owned
// agent's are filled by AgentStats.
func (l *local) agentRows(d statsData, project string) []AgentStats {
	rates := l.rates()
	var idx map[string]string
	var out []AgentStats
	// Pre-read all needed native transcripts in parallel (bounded worker pool).
	type need struct {
		idx  int
		path string
	}
	var needs []need
	for _, r := range d.threads {
		if r.parent == "" {
			continue
		}
		top, depth, ok := d.top(r.id)
		if !ok || top.archived || (project != "" && top.project != project) {
			continue
		}
		a := AgentStats{Agent: Agent{ThreadID: r.id, ParentID: r.parent, Depth: depth, Title: r.title, Provider: r.provider, Model: r.model},
			ChatID: top.id, ChatTitle: top.title, Source: "turns", Cost: Cost{Known: true}}
		o, hasTurns := d.own[r.id]
		s, native := d.subs[r.id]
		native = native && s.origin == "provider_native"
		if hasTurns {
			a.Tok, a.Cost, a.Turns = o.tok, o.cost, o.turns
		} else if native {
			a.Source, a.Cost = "parent", Cost{}
			if s.driver == "claudeAgent" {
				if idx == nil {
					idx = l.transcriptIndex()
				}
				if p := idx[s.nativeID]; p != "" {
					needs = append(needs, need{len(out), p})
				}
			}
		}
		if native {
			a.Status, a.StartedAt = cleanText(s.status), s.start
			if d.waiting[r.id] {
				a.Status = "waiting"
			}
			if s.title != "" {
				a.Title = cleanText(s.title)
			}
			if s.model != "" {
				a.Model = cleanText(s.model)
			}
			if s.provider != "" {
				a.Provider = cleanText(s.provider)
			}
			role, board, goal, _ := parseBrief(s.prompt, "")
			a.Role, a.BoardID, a.Goal = cleanText(role), cleanText(board), cleanText(goal)
			end := s.end
			if end.IsZero() {
				end = now()
			}
			if !s.start.IsZero() {
				a.WorkTime = max(end.Sub(s.start), 0)
			}
		}
		out = append(out, a)
	}
	if len(needs) > 0 {
		l.loadTranscripts()
		defer l.saveTranscripts(idx)
		results := make([]map[string]Tokens, len(needs))
		okFlags := make([]bool, len(needs))
		workers := min(len(needs), max(runtime.GOMAXPROCS(0), 1), 8)
		jobs := make(chan int, len(needs))
		for i := range needs {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for i := range jobs {
					results[i], okFlags[i] = l.transcript(needs[i].path)
				}
			}()
		}
		wg.Wait()
		for i, n := range needs {
			if okFlags[i] {
				a := &out[n.idx]
				a.Source, a.Cost = "transcript", Cost{Known: true}
				for model, tk := range results[i] {
					a.Tok, a.Cost = a.Tok.add(tk), a.Cost.add(price(rates, model, tk))
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.After(out[j].StartedAt)
		}
		return out[i].ThreadID < out[j].ThreadID
	})
	return out
}

// claudeHomes is ~/.claude and the home of every claudeAgent provider instance in T3's settings: Claude Code
// writes a native agent's transcript under the home it ran with.
func (l *local) claudeHomes() []string {
	home, _ := os.UserHomeDir()
	homes := []string{filepath.Join(home, ".claude")}
	var s struct {
		ProviderInstances map[string]struct {
			Driver string
			Config struct{ HomePath string }
		}
	}
	if b, err := os.ReadFile(filepath.Join(l.dir, "settings.json")); err == nil && json.Unmarshal(b, &s) == nil {
		for _, p := range s.ProviderInstances {
			if h := filepath.Clean(p.Config.HomePath); p.Driver == "claudeAgent" && filepath.IsAbs(h) && !slices.Contains(homes, h) {
				homes = append(homes, h)
			}
		}
	}
	return homes
}

// transcriptIndex maps a native agent id to its transcript file, from one glob per Claude home.
func (l *local) transcriptIndex() map[string]string {
	idx := map[string]string{}
	for _, h := range l.claudeHomes() {
		ms, _ := filepath.Glob(filepath.Join(h, "projects", "*", "*", "subagents", "agent-*.jsonl"))
		for _, m := range ms {
			id := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(m), "agent-"), ".jsonl")
			if _, seen := idx[id]; !seen {
				idx[id] = m
			}
		}
	}
	return idx
}

// transcriptCache keeps each transcript's sums while its size and mtime stay the same, in the process and in
// the "transcripts" disk cache.
type transcriptCache struct {
	mu            sync.Mutex
	m             map[string]transcriptSums
	loaded, dirty bool
}

type transcriptSums struct {
	Size int64
	Mod  time.Time
	Per  map[string]Tokens // by model
}

// loadTranscripts reads the disk cache once per process.
func (l *local) loadTranscripts() {
	c := &l.transcripts
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.loaded {
		loadCache("transcripts", &c.m)
		c.loaded = true
	}
}

// saveTranscripts writes the sums back when new ones were read, keeping only the transcripts idx still lists.
func (l *local) saveTranscripts(idx map[string]string) {
	c := &l.transcripts
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.dirty {
		return
	}
	listed := make(map[string]bool, len(idx))
	for _, p := range idx {
		listed[p] = true
	}
	keep := make(map[string]transcriptSums, len(listed))
	for p, s := range c.m {
		if listed[p] {
			keep[p] = s
		}
	}
	saveCache("transcripts", keep)
	c.dirty = false
}

// transcript sums a transcript's usage once per message id, by model. It only reads the file.
func (l *local) transcript(p string) (map[string]Tokens, bool) {
	if p == "" {
		return nil, false
	}
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, false
	}
	c := &l.transcripts
	c.mu.Lock()
	if got, ok := c.m[p]; ok && got.Size == fi.Size() && got.Mod.Equal(fi.ModTime()) {
		c.mu.Unlock()
		return got.Per, true
	}
	c.mu.Unlock()
	f, err := os.Open(p)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	type usage struct {
		InputTokens              int64 `json:"input_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		OutputTokens             int64 `json:"output_tokens"`
	}
	type msg struct {
		model string
		u     usage
	}
	last := map[string]msg{} // a streamed message repeats its usage on every line
	r := bufio.NewReaderSize(f, 256<<10)
	var scratch []byte
	for {
		var line []byte
		line, scratch, err = readCapped(r, scratch, transcriptLineMax)
		if bytes.Contains(line, []byte(`"usage"`)) && bytes.Contains(line, []byte(`"input_tokens"`)) {
			var e struct {
				Message struct {
					ID, Model string
					Usage     *usage
				}
			}
			// a line that is not JSON is skipped; reading goes on
			if json.Unmarshal(line, &e) == nil && e.Message.ID != "" && e.Message.Usage != nil {
				last[e.Message.ID] = msg{e.Message.Model, *e.Message.Usage}
			}
		}
		if err != nil {
			break
		}
	}
	per := map[string]Tokens{}
	for _, m := range last {
		u := m.u
		per[m.model] = per[m.model].add(Tokens{Input: u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens,
			Cached: u.CacheReadInputTokens, CacheWrite: u.CacheCreationInputTokens, Output: u.OutputTokens})
	}
	c.mu.Lock()
	if c.m == nil {
		c.m = map[string]transcriptSums{}
	}
	c.m[p] = transcriptSums{fi.Size(), fi.ModTime(), per}
	c.dirty = true
	c.mu.Unlock()
	return per, true
}

// readCapped reads one line; a line longer than max comes back empty, read to its end.
// When a line fits in a single ReadLine chunk, it returns the reader's slice directly without copying.
func readCapped(r *bufio.Reader, buf []byte, max int) ([]byte, []byte, error) {
	chunk, isPrefix, err := r.ReadLine()
	if err != nil {
		return nil, buf, err
	}
	if !isPrefix {
		if len(chunk) > max {
			return nil, buf, nil
		}
		return chunk, buf, nil
	}
	buf = append(buf[:0], chunk...)
	over := len(buf) > max
	if over {
		buf = buf[:0]
	}
	for isPrefix {
		chunk, isPrefix, err = r.ReadLine()
		if err != nil {
			if errors.Is(err, io.EOF) && !over && len(buf) > 0 {
				return buf, buf, nil
			}
			return buf, buf, err
		}
		if !over && len(buf)+len(chunk) > max {
			over, buf = true, buf[:0]
		}
		if !over {
			buf = append(buf, chunk...)
		}
	}
	if over {
		return nil, buf, nil
	}
	return buf, buf, nil
}
