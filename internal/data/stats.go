package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Tokens: Input includes Cached and CacheWrite.
type Tokens struct {
	Input, Cached, CacheWrite, Output int64
	Partial                           bool
}

// Total is every token kind of this data: Input (which holds Cached and CacheWrite) + Output.
func (t Tokens) Total() int64 { return t.Input + t.Output }

func (t Tokens) add(o Tokens) Tokens {
	return Tokens{t.Input + o.Input, t.Cached + o.Cached, t.CacheWrite + o.CacheWrite, t.Output + o.Output, t.Partial || o.Partial}
}

// Cost: Known false = some part unpriced (~?); Upper = priced at the dearest of several models (≤~$).
type Cost struct {
	USD          float64
	Known, Upper bool
}

func (c Cost) add(o Cost) Cost { return Cost{c.USD + o.USD, c.Known && o.Known, c.Upper || o.Upper} }

// ChatStats is one top-level chat. ProviderInside = Σ otherUsage in+out: shown in the detail only, never added or priced.
type ChatStats struct {
	ThreadID, Title, Project, Status, Provider, Model string
	Own, Agents                                       Tokens
	OwnCost, AgentsCost                               Cost
	ProviderInside                                    int64
	AgentCount, AgentsNoData                          int
	Work                                              time.Duration
	Turns                                             int
	UpdatedAt                                         time.Time
}

// StatsReader is implemented by the local and remote backends; the UI type-asserts it.
type StatsReader interface {
	ChatStats(ctx context.Context, project string) ([]ChatStats, error) // project "" = every project on this machine
	AgentStats(ctx context.Context, project string) ([]AgentStats, error)
}

// rate is one model's per-token prices from T3's usage-model-rates.json; a missing cache price is nil.
type rate struct {
	In         *float64 `json:"input_cost_per_token"`
	Out        *float64 `json:"output_cost_per_token"`
	CacheRead  *float64 `json:"cache_read_input_token_cost"`
	CacheWrite *float64 `json:"cache_creation_input_token_cost"`
}

// rateCache holds the rates file, read again when its mtime changes.
type rateCache struct {
	mu  sync.Mutex
	mod time.Time
	doc map[string]rate
}

func (l *local) rates() map[string]rate {
	c := &l.rateFile
	c.mu.Lock()
	defer c.mu.Unlock()
	p := filepath.Join(l.dir, "usage-model-rates.json")
	fi, err := os.Stat(p)
	if err != nil {
		return nil // no prices: every cost shows ~?
	}
	if c.doc != nil && fi.ModTime().Equal(c.mod) {
		return c.doc
	}
	var f struct{ Document map[string]rate }
	if b, err := os.ReadFile(p); err == nil && json.Unmarshal(b, &f) == nil {
		c.doc, c.mod = f.Document, fi.ModTime()
	}
	return c.doc
}

// price is t at model's rates, by its exact id; a model with no entry is unpriced.
func price(rates map[string]rate, model string, t Tokens) Cost {
	r, ok := rates[model]
	if !ok || r.In == nil || r.Out == nil {
		return Cost{}
	}
	c := Cost{Known: true}
	read, write := r.CacheRead, r.CacheWrite
	if read == nil {
		read, c.Upper = r.In, c.Upper || t.Cached > 0
	}
	if write == nil {
		write, c.Upper = r.In, c.Upper || t.CacheWrite > 0
	}
	in, out, cr, cw := *r.In, *r.Out, *read, *write
	c.USD = float64(t.Input-t.Cached-t.CacheWrite)*in + float64(t.Cached)*cr + float64(t.CacheWrite)*cw + float64(t.Output)*out
	return c
}

// turnCost prices a turn: its one model; the dearest of several (Upper); with none, the chat's model.
func turnCost(rates map[string]rate, models []string, chatModel string, t Tokens) Cost {
	switch len(models) {
	case 0:
		return price(rates, chatModel, t)
	case 1:
		return price(rates, models[0], t)
	}
	best := Cost{Known: true, Upper: true}
	for _, m := range models {
		c := price(rates, m, t)
		if !c.Known {
			return Cost{}
		}
		best.USD = max(best.USD, c.USD)
	}
	return best
}

type threadRow struct {
	id, project, title, parent, provider, model string
	archived                                    bool
	updated                                     time.Time
}

// own is what a thread's own provider turns add up to.
type own struct {
	tok    Tokens
	cost   Cost
	turns  int
	inside int64
}

type runSum struct {
	status string // the latest run's
	work   time.Duration
}

type subRow struct {
	origin, status, driver, title, model, prompt, nativeID, provider string
	start, end                                                       time.Time
}

// statsData is one read of everything the Stats views need.
type statsData struct {
	threads map[string]threadRow
	own     map[string]own
	runs    map[string]runSum
	waiting map[string]bool
	subs    map[string]subRow // by child thread
}

func (l *local) loadStats(ctx context.Context, db *sql.DB) (statsData, error) {
	d := statsData{threads: map[string]threadRow{}, own: map[string]own{}, runs: map[string]runSum{}, waiting: map[string]bool{}, subs: map[string]subRow{}}
	rows, err := db.QueryContext(ctx, `select t.thread_id, coalesce(p.workspace_root,''), t.title, t.archived_at is not null,
		coalesce(json_extract(t.payload_json,'$.lineage.parentThreadId'),''),
		coalesce(json_extract(t.payload_json,'$.modelSelection.instanceId'), t.provider_instance_id, ''),
		coalesce(json_extract(t.payload_json,'$.modelSelection.model'),''), t.updated_at
		from orchestration_v2_projection_threads t left join projection_projects p on p.project_id = t.project_id
		where t.deleted_at is null`)
	if err != nil {
		return d, fmt.Errorf("stats: %w", err)
	}
	for rows.Next() {
		var r threadRow
		var updated string
		if err := rows.Scan(&r.id, &r.project, &r.title, &r.archived, &r.parent, &r.provider, &r.model, &updated); err != nil {
			rows.Close()
			return d, err
		}
		r.updated, _ = time.Parse(time.RFC3339Nano, updated)
		r.title, r.provider, r.model = cleanText(r.title), cleanText(r.provider), cleanText(r.model)
		d.threads[r.id] = r
	}
	rows.Close()

	rates := l.rates()
	rows, err = db.QueryContext(ctx, `select tr.thread_id, json_extract(tr.payload_json,'$.turnTokenUsage') is null,
		coalesce(json_extract(tr.payload_json,'$.turnTokenUsage.inputTokens'),0), coalesce(json_extract(tr.payload_json,'$.turnTokenUsage.cachedInputTokens'),0),
		coalesce(json_extract(tr.payload_json,'$.turnTokenUsage.cacheCreationTokens'),0), coalesce(json_extract(tr.payload_json,'$.turnTokenUsage.outputTokens'),0),
		coalesce(json_extract(tr.payload_json,'$.turnTokenUsage.otherUsage.inputTokens'),0) + coalesce(json_extract(tr.payload_json,'$.turnTokenUsage.otherUsage.outputTokens'),0),
		coalesce(json_extract(tr.payload_json,'$.turnTokenUsage.usageStatus'),''), coalesce(json_extract(tr.payload_json,'$.turnTokenUsage.models'),'[]'),
		coalesce(json_extract(t.payload_json,'$.modelSelection.model'),'')
		from orchestration_v2_projection_provider_turns tr left join orchestration_v2_projection_threads t on t.thread_id = tr.thread_id`)
	if err != nil {
		return d, fmt.Errorf("stats: %w", err)
	}
	for rows.Next() {
		var id, status, models, chatModel string
		var none bool
		var tk Tokens
		var inside int64
		if err := rows.Scan(&id, &none, &tk.Input, &tk.Cached, &tk.CacheWrite, &tk.Output, &inside, &status, &models, &chatModel); err != nil {
			rows.Close()
			return d, err
		}
		tk.Partial = none || status != "complete"
		var ms []string
		_ = json.Unmarshal([]byte(models), &ms) // a bad list prices by the chat's model
		o, ok := d.own[id]
		if !ok {
			o.cost = Cost{Known: true}
		}
		o.tok, o.cost, o.turns, o.inside = o.tok.add(tk), o.cost.add(turnCost(rates, ms, chatModel, tk)), o.turns+1, o.inside+inside
		d.own[id] = o
	}
	rows.Close()

	rows, err = db.QueryContext(ctx, `select thread_id, status, coalesce(completed_at,''), coalesce(json_extract(payload_json,'$.startedAt'),'')
		from orchestration_v2_projection_runs order by requested_at, ordinal`)
	if err != nil {
		return d, fmt.Errorf("stats: %w", err)
	}
	for rows.Next() {
		var id, status, done, started string
		if err := rows.Scan(&id, &status, &done, &started); err != nil {
			rows.Close()
			return d, err
		}
		r := d.runs[id]
		r.status = status
		if s, err := time.Parse(time.RFC3339Nano, started); err == nil {
			end, err := time.Parse(time.RFC3339Nano, done)
			if err != nil {
				end = now() // a run without an end is still going
			}
			r.work += max(end.Sub(s), 0)
		}
		d.runs[id] = r
	}
	rows.Close()

	rows, err = db.QueryContext(ctx, `select distinct thread_id from orchestration_v2_projection_runtime_requests where status = 'pending'`)
	if err != nil {
		return d, fmt.Errorf("stats: %w", err)
	}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			d.waiting[id] = true
		}
	}
	rows.Close()

	rows, err = db.QueryContext(ctx, `select coalesce(child_thread_id,''), origin, status, coalesce(driver,''),
		coalesce(json_extract(payload_json,'$.title'),''), coalesce(json_extract(payload_json,'$.model'),''),
		substr(coalesce(json_extract(payload_json,'$.prompt'),''), 1, 1000), coalesce(json_extract(payload_json,'$.nativeTaskRef.nativeId'),''),
		coalesce(json_extract(payload_json,'$.providerInstanceId'), provider_instance_id, ''),
		coalesce(json_extract(payload_json,'$.startedAt'), started_at, ''), coalesce(json_extract(payload_json,'$.completedAt'), completed_at, '')
		from orchestration_v2_projection_subagents order by updated_at`)
	if err != nil {
		return d, fmt.Errorf("stats: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var child, start, end string
		var s subRow
		if err := rows.Scan(&child, &s.origin, &s.status, &s.driver, &s.title, &s.model, &s.prompt, &s.nativeID, &s.provider, &start, &end); err != nil {
			return d, err
		}
		s.start, _ = time.Parse(time.RFC3339Nano, start)
		s.end, _ = time.Parse(time.RFC3339Nano, end)
		if child != "" {
			d.subs[child] = s // the newest row wins
		}
	}
	return d, rows.Err()
}

// top walks lineage up to the chat T3 lists; depth is how far below it id sits. ok is false for a broken or cyclic line.
func (d statsData) top(id string) (top threadRow, depth int, ok bool) {
	r, ok := d.threads[id]
	for ; ok && r.parent != ""; depth++ {
		if depth > AgentMaxDepth*4 {
			return threadRow{}, 0, false
		}
		r, ok = d.threads[r.parent]
	}
	return r, depth, ok
}

func (l *local) ChatStats(ctx context.Context, project string) ([]ChatStats, error) {
	db, err := l.openDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	d, err := l.loadStats(ctx, db)
	if err != nil {
		return nil, err
	}
	agents := l.agentRows(d, project)
	var out []ChatStats
	for _, r := range d.threads {
		if r.parent != "" || r.archived || (project != "" && r.project != project) {
			continue
		}
		o := d.own[r.id]
		if o.turns == 0 {
			o.cost = Cost{Known: true}
		}
		c := ChatStats{ThreadID: r.id, Title: r.title, Project: r.project, Status: d.runs[r.id].status, Provider: r.provider, Model: r.model,
			Own: o.tok, OwnCost: o.cost, ProviderInside: o.inside, Turns: o.turns, Work: d.runs[r.id].work, UpdatedAt: r.updated, AgentsCost: Cost{Known: true}}
		switch {
		case d.waiting[r.id]:
			c.Status = "waiting"
		case c.Status == "":
			c.Status = "idle"
		}
		for _, a := range agents {
			if a.ChatID == r.id {
				c.Agents, c.AgentsCost, c.AgentCount = c.Agents.add(a.Tok), c.AgentsCost.add(a.Cost), c.AgentCount+1
				if a.Source == "parent" {
					c.AgentsNoData++
				}
			}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}
