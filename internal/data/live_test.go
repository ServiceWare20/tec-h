//go:build live

package data

import (
	"context"
	"database/sql"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Read-only: lists projects through the real t3 on this Mac, and on devbox once tec-h is installed there.
func TestLiveMacProjects(t *testing.T) {
	ps, err := Machines(context.Background())[0].Projects(context.Background())
	if err != nil || len(ps) != 7 {
		t.Fatalf("want 7 Mac projects, got %d, err %v", len(ps), err)
	}
}

func TestLiveDevboxProjects(t *testing.T) {
	for _, b := range Machines(context.Background()) {
		if b.Machine().Label != "devbox" {
			continue
		}
		ps, err := b.Projects(context.Background())
		if err != nil {
			t.Skipf("devbox not ready (S4 installs tec-h there): %v", err)
		}
		if len(ps) < 3 {
			t.Fatalf("want >= 3 devbox projects, got %d", len(ps))
		}
		return
	}
	t.Skip("no devbox environment")
}

// Read-only: this pipeline's manager chat has at least 14 agents, among them the first plan check.
func TestLiveAgents(t *testing.T) {
	tr, err := Machines(context.Background())[0].(AgentReader).Agents(context.Background(), "70000000-0000-4000-8000-000000000003")
	if err != nil || len(tr.Agents) < 14 {
		t.Fatalf("want >= 14 agents, got %d, err %v", len(tr.Agents), err)
	}
	for _, a := range tr.Agents {
		if a.Title == "Plan check: tec-h TUI" {
			if a.Role != "plan-checker" || a.Model != "claude-fable-5-2" || a.BoardID != "0.2" || a.WorkTime <= 0 {
				t.Fatalf("plan check agent: %+v", a)
			}
			return
		}
	}
	t.Fatal("no agent titled 'Plan check: tec-h TUI'")
}

// landscape.md section 10, "History ETA samples": one row per segment of every completed agent with the role and model.
const historyReference = `
with agent as (
  select t.thread_id from orchestration_v2_projection_threads t
  where t.deleted_at is null
    and json_extract(t.payload_json,'$.modelSelection.model') = :model
    and (select s.status from orchestration_v2_projection_subagents s where s.child_thread_id = t.thread_id
         order by s.updated_at desc limit 1) = 'completed'
    and (select json_extract(m.payload_json,'$.text') from orchestration_v2_projection_messages m
         where m.thread_id = t.thread_id and m.role = 'user' order by m.created_at limit 1)
        like '%Role: ' || :role || '%'),
m as (
  select m.thread_id, m.created_at,
         sum(m.role = 'user') over (partition by m.thread_id order by m.created_at) seg
  from orchestration_v2_projection_messages m join agent using (thread_id))
select thread_id, seg, round((julianday(max(created_at)) - julianday(min(created_at))) * 1440, 1) minutes
from m where seg > 0 group by thread_id, seg order by thread_id, seg`

func TestLiveHistoryETA(t *testing.T) {
	const role, model = "design-checker", "claude-fable-5-2"
	ctx := context.Background()
	db, err := newLocal().openDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	got, err := historySamples(ctx, db, role, model)
	if err != nil || len(got) < 3 {
		t.Fatalf("want >= 3 segment samples, got %d, err %v", len(got), err)
	}
	rows, err := db.QueryContext(ctx, historyReference, sql.Named("model", model), sql.Named("role", role))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var want []time.Duration
	agents := map[string]bool{}
	for rows.Next() {
		var id string
		var seg int
		var min float64
		if err := rows.Scan(&id, &seg, &min); err != nil {
			t.Fatal(err)
		}
		agents[id] = true
		want = append(want, time.Duration(min*float64(time.Minute)))
	}
	// The reference rounds to 0.1 min, hence the 6 s slack. The query takes every agent and matches Role: anywhere; the code takes the last 50 and the first Role: in 1,000 characters.
	same := len(agents) <= historyAgents
	for id := range agents {
		var text string
		if err := db.QueryRowContext(ctx, `select coalesce(json_extract(payload_json,'$.text'),'') from orchestration_v2_projection_messages
			where thread_id = ? and role = 'user' order by created_at limit 1`, id).Scan(&text); err != nil {
			t.Fatal(err)
		}
		if i := strings.Index(text, "Role: "); i < 0 || i >= 1000 {
			same = false
		}
	}
	if !same {
		t.Skip("the reference query reads every agent and Role: anywhere, so it cannot be compared with the code's last 50 and first 1,000 characters")
	}
	if len(got) != len(want) {
		t.Fatalf("%d samples, the reference query has %d", len(got), len(want))
	}
	if d := median(got) - median(want); d < -6*time.Second || d > 6*time.Second {
		t.Fatalf("median %v, reference %v", median(got), median(want))
	}
}

// Read-only: the agent pane refreshes every 5 s, so one warm tree read of the manager chat must stay cheap (QA r1 finding 5).
func TestLiveAgentsCost(t *testing.T) {
	ar := Machines(context.Background())[0].(AgentReader)
	const id = "70000000-0000-4000-8000-000000000003"
	if _, err := ar.Agents(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	const n = 10
	c0, w0 := cpuTime(), time.Now()
	for i := 0; i < n; i++ {
		ar.Agents(context.Background(), id)
	}
	cpu, wall := (cpuTime()-c0)/n, time.Since(w0)/n
	t.Logf("Agents: %v CPU, %v wall per call", cpu, wall)
	if cpu > 40*time.Millisecond {
		t.Errorf("Agents costs %v CPU per call, want under 40ms", cpu)
	}
}

func cpuTime() time.Duration {
	var r syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &r)
	return time.Duration(r.Utime.Nano() + r.Stime.Nano())
}
