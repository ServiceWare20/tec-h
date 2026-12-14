package data

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func guardDB(t *testing.T, pairs map[string]string) *local {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "statev2.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`create table orchestration_v2_projection_provider_threads (thread_id text, payload_json text)`)
	if err != nil {
		t.Fatal(err)
	}
	for nativeID, threadID := range pairs {
		_, err = db.Exec(`insert into orchestration_v2_projection_provider_threads values (?, ?)`,
			threadID, `{"nativeThreadRef":{"nativeId":"`+nativeID+`"}}`)
		if err != nil {
			t.Fatal(err)
		}
	}
	return &local{dir: dir}
}

func TestGuardParsePSAndFootprint(t *testing.T) {
	psRaw, err := os.ReadFile("testdata/guard/darwin-ps.txt")
	if err != nil {
		t.Fatal(err)
	}
	procs := parsePS(string(psRaw))
	for _, p := range procs {
		if p.PID == 39203 {
			t.Fatalf("zombie pid 39203 was not dropped: %+v", p)
		}
	}
	var node Proc
	for _, p := range procs {
		if p.PID == 39201 {
			node = p
		}
	}
	if node.PID != 39201 || node.PPID != 39200 || node.PGID != 39200 || node.UID != 501 {
		t.Fatalf("parsed node wrong: %+v", node)
	}
	if node.MemBytes != 10000000*1024 || node.CPU != 400.0 {
		t.Fatalf("node mem/cpu = %d / %v", node.MemBytes, node.CPU)
	}
	if !strings.Contains(node.Cmd, "run-mutants.test.mjs") {
		t.Fatalf("node cmd = %q", node.Cmd)
	}

	fpRaw, err := os.ReadFile("testdata/guard/darwin-footprint.txt")
	if err != nil {
		t.Fatal(err)
	}
	got, ok := parseFootprint(string(fpRaw))
	if !ok {
		t.Fatal("parseFootprint failed")
	}
	want := uint64(194) * (1 << 30) / 10
	if diff := int64(got) - int64(want); diff < -1024*1024 || diff > 1024*1024 {
		t.Fatalf("footprint = %d, want ~%d", got, want)
	}
}

// 2.b: agent + 3 children + 1 grandchild sum; the agent of another chat is not counted.
// Also verifies plan r6 §2.3 footprint + tree math: tree RSS - Top RSS + Top footprint.
func TestGuardSumsTree(t *testing.T) {
	psRaw, err := os.ReadFile("testdata/guard/darwin-ps.txt")
	if err != nil {
		t.Fatal(err)
	}
	pseRaw, err := os.ReadFile("testdata/guard/darwin-pse.txt")
	if err != nil {
		t.Fatal(err)
	}
	fpRaw, err := os.ReadFile("testdata/guard/darwin-footprint.txt")
	if err != nil {
		t.Fatal(err)
	}

	l := guardDB(t, map[string]string{"sess-2": "thread-2"})
	var fpCalls int
	g := &guardSampler{
		goos: "darwin",
		uid:  501,
		runPS: func(context.Context) (string, error) {
			return string(psRaw), nil
		},
		runPSEnv: func(context.Context, []int) (string, error) {
			return string(pseRaw), nil
		},
		runFootprint: func(context.Context, int) (string, error) {
			fpCalls++
			return string(fpRaw), nil
		},
		runCwd: func(context.Context, int) string {
			return "/Users/x/Work/Gull"
		},
		now: func() time.Time { return time.Date(2026, 12, 11, 16, 0, 0, 0, time.Local) },
	}
	l.guard = g

	limit := uint64(16) << 30
	loads, err := l.Guard(context.Background(), limit)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]ChatLoad{}
	for _, cl := range loads {
		byID[cl.ThreadID] = cl
	}
	if len(byID) != 2 {
		t.Fatalf("got %d chats (%+v), want 2 (thread-1, thread-2)", len(byID), loads)
	}

	// thread-1: agent 39149 (300000) + watchdog 39162 (640) + zsh 39200 (10000) + node 39201 (10000000 -> replaced by footprint 19.4 GB)
	// + python3 39202 (500000) + orphan 39500 (50000). Zombie 39203, orphan 39501, t3_joiner 39502, agent2 39300/39301 excluded.
	cl1 := byID["thread-1"]
	if cl1.AgentPID != 39149 || cl1.Top.PID != 39201 || !cl1.Over {
		t.Fatalf("thread-1 unexpected: %+v", cl1)
	}
	if fpCalls != 1 {
		t.Fatalf("footprint calls = %d, want 1 (only thread-1 is over half limit)", fpCalls)
	}
	fpBytes, _ := parseFootprint(string(fpRaw))
	otherRSS := uint64(300000+640+10000+500000+50000) * 1024
	if cl1.Top.MemBytes != fpBytes {
		t.Errorf("Top.MemBytes = %d, want footprint %d", cl1.Top.MemBytes, fpBytes)
	}
	if cl1.MemBytes != otherRSS+fpBytes {
		t.Errorf("MemBytes = %d, want treeRSS - TopRSS + TopFootprint = %d", cl1.MemBytes, otherRSS+fpBytes)
	}
	if wantCPU := 5.0 + 0.0 + 1.0 + 400.0 + 20.0 + 1.5; cl1.CPU != wantCPU {
		t.Errorf("CPU = %v, want %v", cl1.CPU, wantCPU)
	}
	if cl1.Top.Cwd != "/Users/x/Work/Gull" {
		t.Errorf("Top.Cwd = %q", cl1.Top.Cwd)
	}

	// thread-2: agent 39300 (200000) + child 39301 (100000) = 300000 KiB, under half limit.
	cl2 := byID["thread-2"]
	if cl2.AgentPID != 39300 || cl2.Top.PID != 39301 || cl2.Over {
		t.Fatalf("thread-2 unexpected: %+v", cl2)
	}
	if cl2.MemBytes != uint64(300000)*1024 {
		t.Errorf("thread-2 MemBytes = %d, want %d", cl2.MemBytes, uint64(300000)*1024)
	}
	if cl2.CPU != 5.0 {
		t.Errorf("thread-2 CPU = %v, want 5.0", cl2.CPU)
	}
}

// 2.c: no matching agent process gives no row (not 0 GB).
func TestGuardAgentMissing(t *testing.T) {
	l := guardDB(t, nil)
	l.guard = &guardSampler{
		goos: "darwin",
		runPS: func(context.Context) (string, error) {
			return "    1     0     1     0 Ss   Fri Dec 11 05:25:41 2026      23888   0.0 /sbin/launchd\n" +
				"25461 25452 25461   501 Ss   Fri Dec 11 11:38:47 2026     627184   1.9 /Applications/T3 Code (Beta).app/Contents/MacOS/T3 Code (Beta) /Applications/T3 Code (Beta).app/Contents/Resources/app.asar/apps/server/dist/bin.mjs\n", nil
		},
		runPSEnv: func(context.Context, []int) (string, error) { return "", nil },
		now:      time.Now,
	}
	loads, err := l.Guard(context.Background(), 16<<30)
	if err != nil {
		t.Fatal(err)
	}
	if len(loads) != 0 {
		t.Fatalf("got %+v, want empty slice", loads)
	}
}

// 2.d: Mac orphan/joiner/SESS-0/zombie rules, plus Linux cgroup scope & AgentPID wraparound.
func TestGuardTree(t *testing.T) {
	t.Run("darwin", func(t *testing.T) {
		psRaw, err := os.ReadFile("testdata/guard/darwin-ps.txt")
		if err != nil {
			t.Fatal(err)
		}
		pseRaw, err := os.ReadFile("testdata/guard/darwin-pse.txt")
		if err != nil {
			t.Fatal(err)
		}
		l := guardDB(t, map[string]string{"sess-2": "thread-2"})
		l.guard = &guardSampler{
			goos:         "darwin",
			uid:          501,
			runPS:        func(context.Context) (string, error) { return string(psRaw), nil },
			runPSEnv:     func(context.Context, []int) (string, error) { return string(pseRaw), nil },
			runFootprint: func(context.Context, int) (string, error) { return "", errors.New("skip") },
			runCwd:       func(context.Context, int) string { return "" },
			now:          time.Now,
		}
		loads, err := l.Guard(context.Background(), 100<<30) // high limit: pure RSS sum
		if err != nil {
			t.Fatal(err)
		}
		var cl1 ChatLoad
		for _, cl := range loads {
			if cl.ThreadID == "thread-1" {
				cl1 = cl
			}
		}
		// Must include: 39149 (300000) + 39162 (640) + 39200 (10000) + 39201 (10000000) + 39202 (500000) + orphan 39500 (50000)
		// Must exclude: zombie 39203 (9999999), orphan-in-other-group 39501 (80000), t3_joiner 39502 (70000), other chat 39300/39301
		wantRSS := uint64(300000+640+10000+10000000+500000+50000) * 1024
		if cl1.MemBytes != wantRSS {
			t.Fatalf("darwin tree RSS = %d KiB, want %d KiB", cl1.MemBytes/1024, wantRSS/1024)
		}
	})

	// Code check S2 r1 #1: T3's watchdog /bin/sh is never Top, so memory held by the agent itself shows no Top.
	t.Run("darwin_watchdog_never_top", func(t *testing.T) {
		psRaw := "25461 25452 25461   501 Ss   Fri Dec 11 11:38:47 2026     100000   0.0 T3 apps/server/dist/bin.mjs\n" +
			"39149 25461 39149   501 Ss   Fri Dec 11 15:21:37 2026   18874368  90.0 claude --session-id=sess-1\n" +
			"39162 39149 39149   501 S    Fri Dec 11 15:21:37 2026        640   0.0 /bin/sh -c trap '' TERM; read -r _ <&3; kill -TERM 0; sleep 5; kill -KILL 0\n"
		l := guardDB(t, nil)
		l.guard = &guardSampler{
			goos:  "darwin",
			uid:   501,
			runPS: func(context.Context) (string, error) { return psRaw, nil },
			runPSEnv: func(context.Context, []int) (string, error) {
				return "39149 claude --session-id=sess-1 T3CODE_THREAD_ID=thread-1\n", nil
			},
			runFootprint: func(context.Context, int) (string, error) { return "", errors.New("skip") },
			runCwd:       func(context.Context, int) string { return "" },
			now:          time.Now,
		}
		loads, err := l.Guard(context.Background(), 16<<30)
		if err != nil {
			t.Fatal(err)
		}
		if len(loads) != 1 || !loads[0].Over {
			t.Fatalf("loads = %+v, want 1 chat over its limit", loads)
		}
		if loads[0].Top.PID != 0 || loads[0].GroupID != 0 {
			t.Fatalf("Top = %+v GroupID = %d, want no Top (the watchdog is never a stop target)", loads[0].Top, loads[0].GroupID)
		}
		if want := uint64(18874368+640) * 1024; loads[0].MemBytes != want {
			t.Errorf("MemBytes = %d, want %d (the watchdog still counts toward the chat)", loads[0].MemBytes, want)
		}
	})

	t.Run("linux", func(t *testing.T) {
		l := guardDB(t, nil)
		t0 := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
		l.guard = &guardSampler{
			goos:       "linux",
			uid:        1000,
			cgroupRoot: "testdata/guard/linux/cgroup",
			procRoot:   "testdata/guard/linux/proc",
			now:        func() time.Time { return t0 },
		}
		loads, err := l.Guard(context.Background(), 16<<30)
		if err != nil {
			t.Fatal(err)
		}
		if len(loads) != 1 {
			t.Fatalf("linux loads = %+v, want 1", loads)
		}
		cl := loads[0]
		if cl.ThreadID != "thread-linux-1" {
			t.Errorf("ThreadID = %q, want thread-linux-1", cl.ThreadID)
		}
		// cgroup.procs has 105 before 200 (pid wraparound), but 200 has ppid 50 outside scope + comm claude!
		if cl.AgentPID != 200 {
			t.Errorf("AgentPID = %d, want 200 (parent outside scope, despite child 105 listed first)", cl.AgentPID)
		}
		// memory.current (20401094656) + memory.swap.current (1073741824)
		wantMem := uint64(20401094656 + 1073741824)
		if cl.MemBytes != wantMem || !cl.Over {
			t.Errorf("MemBytes = %d Over = %v, want %d true", cl.MemBytes, cl.Over, wantMem)
		}
		// Top must be 105 (node, 18000000+1000000 kB), not agent 200, not zombie 202
		if cl.Top.PID != 105 {
			t.Errorf("Top.PID = %d, want 105", cl.Top.PID)
		}
		// 105 is alone in its group (pgid 105), so Stop signals pid 105 alone: no GroupID (code check S2 r3 #4)
		if cl.GroupID != 0 {
			t.Errorf("GroupID = %d, want 0 (a one-member group is a pid signal)", cl.GroupID)
		}
		if cl.Via != (TopVia{}) {
			t.Errorf("Via = %+v, want none: 105 is under the agent", cl.Via)
		}
	})

	// 2.2b.g: a scope member re-parented to systemd --user whose group leader is gone still counts (the scope rule).
	t.Run("linux_reparented_leaderless", func(t *testing.T) {
		proc, cg := t.TempDir(), t.TempDir()
		if err := os.CopyFS(proc, os.DirFS("testdata/guard/linux/proc")); err != nil {
			t.Fatal(err)
		}
		if err := os.CopyFS(cg, os.DirFS("testdata/guard/linux/cgroup")); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			"206/stat":    "206 (node) S 1500 205 205 0 -1 4194304 0 0 0 0 10 10 0 0 20 0 1 0 10500\n",
			"206/status":  "Name:\tnode\nState:\tS (sleeping)\nPid:\t206\nPPid:\t1500\nUid:\t1000\t1000\t1000\t1000\nVmRSS:\t25000000 kB\nVmSwap:\t0 kB\n",
			"206/cmdline": "node\x00hog.js\x00",
		}
		if err := os.Mkdir(filepath.Join(proc, "206"), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(proc, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		procs := filepath.Join(cg, "app-t3code.slice/app-t3code-agents.slice/app-t3code-agents-1.slice/t3code-claude-abc.scope/cgroup.procs")
		if err := os.WriteFile(procs, []byte("105\n200\n201\n202\n206\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		l := guardDB(t, nil)
		t0 := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
		l.guard = &guardSampler{goos: "linux", uid: 1000, cgroupRoot: cg, procRoot: proc, now: func() time.Time { return t0 }}
		loads, err := l.Guard(context.Background(), 16<<30)
		if err != nil || len(loads) != 1 {
			t.Fatalf("loads = %+v err = %v, want 1", loads, err)
		}
		if loads[0].AgentPID != 200 || loads[0].Top.PID != 206 {
			t.Fatalf("AgentPID = %d Top.PID = %d, want agent 200 and the re-parented 206 as Top", loads[0].AgentPID, loads[0].Top.PID)
		}
		// qa-S2-r4 #3: line 5 must not say "under claude" for it.
		if loads[0].Via != (TopVia{Kind: "scope"}) {
			t.Fatalf("Via = %+v, want {Kind: scope} for a scope member that is not under the agent", loads[0].Via)
		}
	})

	// Code check S2 r2 #3 (mutant N10): the agent itself is the biggest process; Top is still never the agent.
	t.Run("linux_agent_biggest", func(t *testing.T) {
		proc := t.TempDir()
		if err := os.CopyFS(proc, os.DirFS("testdata/guard/linux/proc")); err != nil {
			t.Fatal(err)
		}
		status := "Name:\tclaude\nState:\tS (sleeping)\nPid:\t200\nPPid:\t50\nUid:\t1000\t1000\t1000\t1000\nVmRSS:\t30000000 kB\nVmSwap:\t0 kB\n"
		if err := os.WriteFile(filepath.Join(proc, "200", "status"), []byte(status), 0o644); err != nil {
			t.Fatal(err)
		}
		l := guardDB(t, nil)
		t0 := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
		l.guard = &guardSampler{goos: "linux", uid: 1000, cgroupRoot: "testdata/guard/linux/cgroup", procRoot: proc, now: func() time.Time { return t0 }}
		loads, err := l.Guard(context.Background(), 16<<30)
		if err != nil || len(loads) != 1 {
			t.Fatalf("loads = %+v err = %v, want 1", loads, err)
		}
		if loads[0].AgentPID != 200 || loads[0].Top.PID != 105 {
			t.Fatalf("AgentPID = %d Top.PID = %d, want agent 200 and Top 105 (never the agent)", loads[0].AgentPID, loads[0].Top.PID)
		}
	})

	// Code check S2 r2 #2: systemd may drop the implicit agents slice when T3's last chat ends, so T3 without it
	// is no chats (no rows, no error); only a cgroup tree Guard cannot read is an error.
	t.Run("linux_unreadable_cgroup_tree", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		root := t.TempDir()
		locked := filepath.Join(root, "app-t3code.slice")
		if err := os.Mkdir(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(locked, 0o755) })
		l := guardDB(t, nil)
		l.guard = &guardSampler{goos: "linux", uid: 1000, cgroupRoot: root, procRoot: "testdata/guard/linux/proc", now: time.Now}
		loads, err := l.Guard(context.Background(), 16<<30)
		if err == nil || len(loads) != 0 {
			t.Fatalf("loads = %+v err = %v, want no rows and an error", loads, err)
		}
	})

	t.Run("linux_no_agents_slice", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			dirs    []string
			wantErr bool
		}{
			{"t3_service_only", []string{"t3code.service"}, false},
			{"t3_slice_without_agents", []string{"app-t3code.slice/other.scope"}, false},
			{"agents_slice_no_chats", []string{"app-t3code.slice/app-t3code-agents.slice"}, false},
			{"no_t3", []string{"firecrawl.service"}, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv("XDG_STATE_HOME", t.TempDir())
				root := t.TempDir()
				for _, d := range tc.dirs {
					if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
						t.Fatal(err)
					}
				}
				l := guardDB(t, nil)
				l.guard = &guardSampler{goos: "linux", uid: 1000, cgroupRoot: root, procRoot: "testdata/guard/linux/proc", now: time.Now}
				loads, err := l.Guard(context.Background(), 16<<30)
				if (err != nil) != tc.wantErr || len(loads) != 0 {
					t.Fatalf("loads = %+v err = %v, want no rows and error=%v", loads, err, tc.wantErr)
				}
			})
		}
	})
}

// 2.d: env mapping wins; first-turn --session-id= maps via DB; unmapped agent gives no row.
func TestGuardMapping(t *testing.T) {
	psRaw := "25461 25452 25461   501 Ss   Fri Dec 11 11:38:47 2026     100000   0.0 T3 apps/server/dist/bin.mjs\n" +
		"1001 25461 1001   501 Ss   Fri Dec 11 15:00:00 2026     100000   0.0 claude --session-id=both-sess\n" +
		"1002 25461 1002   501 Ss   Fri Dec 11 15:00:00 2026     100000   0.0 claude --session-id=first-turn\n" +
		"1003 25461 1003   501 Ss   Fri Dec 11 15:00:00 2026     100000   0.0 claude --session-id=no-match\n"
	// 1004 and 1005 carry the variable's text in their args; only the environment after the args counts (code check S2 r1 #8).
	psRaw += "1004 25461 1004   501 Ss   Fri Dec 11 15:00:00 2026     100000   0.0 claude --session-id=no-match T3CODE_THREAD_ID=spoof\n" +
		"1005 25461 1005   501 Ss   Fri Dec 11 15:00:00 2026     100000   0.0 claude --session-id=no-match T3CODE_THREAD_ID=spoof\n"
	pseRaw := "1001 claude --session-id=both-sess T3CODE_THREAD_ID=from-env\n" +
		"1002 claude --session-id=first-turn HOME=/Users/x\n" +
		"1003 claude --session-id=no-match HOME=/Users/x\n" +
		"1004 claude --session-id=no-match T3CODE_THREAD_ID=spoof HOME=/Users/x\n" +
		"1005 claude --session-id=no-match T3CODE_THREAD_ID=spoof HOME=/Users/x T3CODE_THREAD_ID=real-env\n"

	l := guardDB(t, map[string]string{
		"both-sess":  "from-db",
		"first-turn": "thread-first-turn",
	})
	l.guard = &guardSampler{
		goos:     "darwin",
		runPS:    func(context.Context) (string, error) { return psRaw, nil },
		runPSEnv: func(context.Context, []int) (string, error) { return pseRaw, nil },
		now:      time.Now,
	}
	loads, err := l.Guard(context.Background(), 16<<30)
	if err != nil {
		t.Fatal(err)
	}
	byPID := map[int]string{}
	for _, cl := range loads {
		byPID[cl.AgentPID] = cl.ThreadID
	}
	if byPID[1001] != "from-env" {
		t.Errorf("pid 1001 mapped to %q, want from-env (env wins over DB)", byPID[1001])
	}
	if byPID[1002] != "thread-first-turn" {
		t.Errorf("pid 1002 mapped to %q, want thread-first-turn (DB --session-id=)", byPID[1002])
	}
	if _, ok := byPID[1003]; ok {
		t.Errorf("unmapped pid 1003 should be absent, got %q", byPID[1003])
	}
	if _, ok := byPID[1004]; ok {
		t.Errorf("pid 1004 mapped to %q from its args; only the environment counts", byPID[1004])
	}
	if byPID[1005] != "real-env" {
		t.Errorf("pid 1005 mapped to %q, want real-env (the environment, not the args)", byPID[1005])
	}
}

// 2.f: spike fixture shape (t3like, t3_helper, t3_joiner, agent, watchdog, runaway, capped, capped_child, mixed)
// plus refused targets and signalled cases (i)-(vii).
func TestStopRefusedTargets(t *testing.T) {
	t.Setenv("CLAUDECODE", "")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("T3CODE_THREAD_ID", "")
	t.Setenv("CODEX_COMPANION_SESSION_ID", "")
	t.Setenv("CODEX_THREAD_ID", "")
	t.Setenv("CODEX_TOOL_CALL_ID", "")

	st0 := time.Date(2026, 12, 11, 18, 58, 5, 0, time.Local)
	const (
		t3cParent   = 900
		t3cPID      = 901
		t3like      = 45210
		t3Helper    = 45211
		agentPID    = 45212
		t3Joiner    = 45213
		watchdog    = 45214
		runaway     = 45215
		capped      = 45216
		mixed       = 45217
		cappedChild = 45218
		otherAgent  = 45220
		otherUser   = 45221
		outsideTree = 45222
		uidLeader   = 45223 // a descendant leading a group that also holds another uid's process
		uidMember   = 45224
		t3Dev       = 45225 // a T3 server the agent started (plan r11 2.5: never a target)
		myUID       = 501
	)

	baseProcs := func() []Proc {
		return []Proc{
			{PID: 1, PPID: 0, PGID: 1, UID: 0, Stat: "Ss", Start: st0, Cmd: "/sbin/launchd"},
			{PID: t3cParent, PPID: 1, PGID: t3cParent, UID: myUID, Stat: "S", Start: st0, Cmd: "zsh"},
			{PID: t3cPID, PPID: t3cParent, PGID: t3cPID, UID: myUID, Stat: "S+", Start: st0, Cmd: "tec-h"},
			{PID: t3like, PPID: 1, PGID: t3like, UID: myUID, Stat: "Ss", Start: st0, Cmd: "/Applications/T3 Code (Beta).app/Contents/MacOS/T3 Code (Beta)"},
			{PID: t3Helper, PPID: t3like, PGID: t3like, UID: myUID, Stat: "S", Start: st0, Cmd: "/Applications/T3 Code (Beta).app/Contents/Frameworks/T3 Code (Beta) Helper (Renderer).app/Contents/MacOS/T3 Code (Beta) Helper (Renderer)"},
			{PID: t3Joiner, PPID: t3like, PGID: mixed, UID: myUID, Stat: "S", Start: st0, Cmd: "T3 Code (Beta) Helper"},
			{PID: agentPID, PPID: t3like, PGID: agentPID, UID: myUID, Stat: "Ss", Start: st0, Cmd: "claude --session-id=s1"},
			{PID: watchdog, PPID: agentPID, PGID: agentPID, UID: myUID, Stat: "S", Start: st0, Cmd: "/bin/sh -c { trap '' TERM; read -r _ <&3; kill -TERM 0; }"},
			{PID: runaway, PPID: agentPID, PGID: agentPID, UID: myUID, Stat: "R", Start: st0, Cmd: "node --test", MemBytes: 19 << 30},
			{PID: capped, PPID: agentPID, PGID: capped, UID: myUID, Stat: "S", Start: st0, Cmd: "run-capped node", MemBytes: 19 << 30},
			{PID: cappedChild, PPID: capped, PGID: capped, UID: myUID, Stat: "R", Start: st0, Cmd: "node worker"},
			{PID: mixed, PPID: agentPID, PGID: mixed, UID: myUID, Stat: "R", Start: st0, Cmd: "node mixed", MemBytes: 19 << 30},
			{PID: otherAgent, PPID: t3like, PGID: otherAgent, UID: myUID, Stat: "Ss", Start: st0, Cmd: "claude --session-id=s2"},
			{PID: otherUser, PPID: agentPID, PGID: otherUser, UID: 502, Stat: "S", Start: st0, Cmd: "other-user-proc"},
			{PID: outsideTree, PPID: 1, PGID: outsideTree, UID: myUID, Stat: "S", Start: st0, Cmd: "unrelated"},
			{PID: uidLeader, PPID: agentPID, PGID: uidLeader, UID: myUID, Stat: "R", Start: st0, Cmd: "node uid-leader", MemBytes: 19 << 30},
			{PID: uidMember, PPID: uidLeader, PGID: uidLeader, UID: 502, Stat: "S", Start: st0, Cmd: "sudo-ish helper"},
			{PID: t3Dev, PPID: agentPID, PGID: t3Dev, UID: myUID, Stat: "S", Start: st0, Cmd: "node /w/apps/server/dist/bin.mjs"},
		}
	}

	type sigCall struct {
		target int
		sig    syscall.Signal
	}
	assertNoAgentOrWatchdog := func(t *testing.T, calls []sigCall) {
		t.Helper()
		for _, c := range calls {
			if c.target == agentPID || c.target == -agentPID || c.target == watchdog || c.target == -watchdog {
				t.Fatalf("FORBIDDEN signal sent to agent/watchdog: %+v", c)
			}
		}
	}

	refusedCases := []struct {
		name         string
		target       int
		sampledStart time.Time
		wantKind     string
	}{
		{"changed_start", runaway, st0.Add(-time.Minute), "start_changed"},
		{"outside_tree", outsideTree, st0, "not_descendant"},
		{"agent", agentPID, st0, "this_agent"},
		{"ancestor_t3like", t3like, st0, "t3_app"},
		{"t3_helper", t3Helper, st0, "t3_helper"},
		{"t3_joiner_in_desc_group", t3Joiner, st0, "t3_helper"},
		{"t3c_self", t3cPID, st0, "tec-h"},
		{"t3c_parent", t3cParent, st0, "t3c_parent"},
		{"pid_1", 1, st0, "pid1"},
		{"other_uid", otherUser, st0, "other_uid"},
		{"other_agent", otherAgent, st0, "other_agent"},
		{"t3_watchdog", watchdog, st0, "t3_watchdog"},     // code check S2 r1 #1: a strict descendant, yet never signalled
		{"t3_server_descendant", t3Dev, st0, "t3_server"}, // QA S2 r2: its own reason, not t3_helper
	}

	for _, tc := range refusedCases {
		t.Run("refused_"+tc.name, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "guard.log")
			var calls []sigCall
			res := stopProcess(context.Background(), StopRequest{
				Machine:  "this Mac",
				ThreadID: "thread-1",
				AgentPID: agentPID,
				Target:   Proc{PID: tc.target, Start: tc.sampledStart, MemBytes: 19 << 30, Cmd: "test"},
				Agents:   map[int]string{agentPID: "thread-1", otherAgent: "thread-2"},
			}, stopDeps{
				me:      t3cPID,
				uid:     myUID,
				logPath: logPath,
				readPS:  func(context.Context) ([]Proc, error) { return baseProcs(), nil },
				kill: func(pid int, sig syscall.Signal) error {
					calls = append(calls, sigCall{pid, sig})
					return nil
				},
				wait: func(context.Context, time.Duration, func() bool) {},
				now:  func() time.Time { return st0.Add(time.Minute) },
			})
			assertNoAgentOrWatchdog(t, calls)
			if len(calls) != 0 {
				t.Fatalf("expected 0 signals, got %+v", calls)
			}
			if !res.Refused || res.StatusMsg != StopRefusedMsg {
				t.Fatalf("got %+v, want Refused with %q", res, StopRefusedMsg)
			}
			if res.RefuseKind != tc.wantKind {
				t.Errorf("RefuseKind = %q, want %q", res.RefuseKind, tc.wantKind)
			}
			b, err := os.ReadFile(logPath)
			if err != nil || strings.Count(strings.TrimSpace(string(b)), "\n") != 0 || len(b) == 0 {
				t.Errorf("expected 1 guard.log line, got %q (err %v)", string(b), err)
			}
		})
	}

	// Signalled case (i): descendant whose group's members are all descendants and exclude agent -> SIGTERM to group.
	t.Run("signal_i_group", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "guard.log")
		var calls []sigCall
		step := 0
		res := stopProcess(context.Background(), StopRequest{
			Machine:  "this Mac",
			ThreadID: "thread-1",
			AgentPID: agentPID,
			Target:   Proc{PID: capped, Start: st0, MemBytes: 19 << 30, Cmd: "run-capped node"},
			Agents:   map[int]string{agentPID: "thread-1"},
		}, stopDeps{
			me:      t3cPID,
			uid:     myUID,
			logPath: logPath,
			readPS: func(context.Context) ([]Proc, error) {
				step++
				if step == 1 {
					return baseProcs(), nil
				}
				// gone after SIGTERM
				var out []Proc
				for _, p := range baseProcs() {
					if p.PID != capped && p.PID != cappedChild {
						out = append(out, p)
					}
				}
				return out, nil
			},
			kill: func(pid int, sig syscall.Signal) error {
				calls = append(calls, sigCall{pid, sig})
				return nil
			},
			wait: func(context.Context, time.Duration, func() bool) {},
			now:  func() time.Time { return st0.Add(time.Minute) },
		})
		assertNoAgentOrWatchdog(t, calls)
		if len(calls) != 1 || calls[0].target != -capped || calls[0].sig != syscall.SIGTERM {
			t.Fatalf("calls = %+v, want 1 SIGTERM to -%d", calls, capped)
		}
		if !res.Stopped || res.UsedKill || res.TargetKind != "group" || res.TargetID != capped {
			t.Fatalf("unexpected res: %+v", res)
		}
	})

	// Signalled case (ii): descendant in the agent's own group -> SIGTERM to pid only, zero to agent/group.
	t.Run("signal_ii_agent_group_pid_only", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "guard.log")
		var calls []sigCall
		step := 0
		res := stopProcess(context.Background(), StopRequest{
			Machine:  "this Mac",
			ThreadID: "thread-1",
			AgentPID: agentPID,
			Target:   Proc{PID: runaway, Start: st0, MemBytes: 19 << 30, Cmd: "node --test"},
			Agents:   map[int]string{agentPID: "thread-1"},
		}, stopDeps{
			me:      t3cPID,
			uid:     myUID,
			logPath: logPath,
			readPS: func(context.Context) ([]Proc, error) {
				step++
				if step == 1 {
					return baseProcs(), nil
				}
				var out []Proc
				for _, p := range baseProcs() {
					if p.PID != runaway {
						out = append(out, p)
					}
				}
				return out, nil
			},
			kill: func(pid int, sig syscall.Signal) error {
				calls = append(calls, sigCall{pid, sig})
				return nil
			},
			wait: func(context.Context, time.Duration, func() bool) {},
			now:  func() time.Time { return st0.Add(time.Minute) },
		})
		assertNoAgentOrWatchdog(t, calls)
		if len(calls) != 1 || calls[0].target != runaway || calls[0].sig != syscall.SIGTERM {
			t.Fatalf("calls = %+v, want 1 SIGTERM to pid %d", calls, runaway)
		}
		if !res.Stopped || res.TargetKind != "pid" || res.TargetID != runaway {
			t.Fatalf("unexpected res: %+v", res)
		}
	})

	// Signalled case (iii): descendant whose group also holds t3_joiner (or another agent) -> SIGTERM to pid only.
	t.Run("signal_iii_mixed_group_pid_only", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "guard.log")
		var calls []sigCall
		step := 0
		res := stopProcess(context.Background(), StopRequest{
			Machine:  "this Mac",
			ThreadID: "thread-1",
			AgentPID: agentPID,
			Target:   Proc{PID: mixed, Start: st0, MemBytes: 19 << 30, Cmd: "node mixed"},
			Agents:   map[int]string{agentPID: "thread-1", otherAgent: "thread-2"},
		}, stopDeps{
			me:      t3cPID,
			uid:     myUID,
			logPath: logPath,
			readPS: func(context.Context) ([]Proc, error) {
				step++
				if step == 1 {
					return baseProcs(), nil
				}
				var out []Proc
				for _, p := range baseProcs() {
					if p.PID != mixed {
						out = append(out, p)
					}
				}
				return out, nil
			},
			kill: func(pid int, sig syscall.Signal) error {
				calls = append(calls, sigCall{pid, sig})
				return nil
			},
			wait: func(context.Context, time.Duration, func() bool) {},
			now:  func() time.Time { return st0.Add(time.Minute) },
		})
		assertNoAgentOrWatchdog(t, calls)
		if len(calls) != 1 || calls[0].target != mixed || calls[0].sig != syscall.SIGTERM {
			t.Fatalf("calls = %+v, want 1 SIGTERM to pid %d", calls, mixed)
		}
		if !res.Stopped || res.TargetKind != "pid" {
			t.Fatalf("unexpected res: %+v", res)
		}
	})

	// Signalled case (iii, other uid): a descendant whose group holds another uid's process -> SIGTERM to pid only.
	t.Run("signal_iii_other_uid_member_pid_only", func(t *testing.T) {
		var calls []sigCall
		step := 0
		res := stopProcess(context.Background(), StopRequest{
			Machine:  "this Mac",
			ThreadID: "thread-1",
			AgentPID: agentPID,
			Target:   Proc{PID: uidLeader, Start: st0, MemBytes: 19 << 30, Cmd: "node uid-leader"},
			Agents:   map[int]string{agentPID: "thread-1"},
		}, stopDeps{
			me:      t3cPID,
			uid:     myUID,
			logPath: filepath.Join(t.TempDir(), "guard.log"),
			readPS: func(context.Context) ([]Proc, error) {
				step++
				var out []Proc
				for _, p := range baseProcs() {
					if step == 1 || p.PID != uidLeader {
						out = append(out, p)
					}
				}
				return out, nil
			},
			kill: func(pid int, sig syscall.Signal) error { calls = append(calls, sigCall{pid, sig}); return nil },
			wait: func(context.Context, time.Duration, func() bool) {},
			now:  func() time.Time { return st0.Add(time.Minute) },
		})
		assertNoAgentOrWatchdog(t, calls)
		if len(calls) != 1 || calls[0] != (sigCall{uidLeader, syscall.SIGTERM}) {
			t.Fatalf("calls = %+v, want 1 SIGTERM to pid %d (group holds uid 502)", calls, uidLeader)
		}
		if !res.Stopped || res.TargetKind != "pid" {
			t.Fatalf("unexpected res: %+v", res)
		}
	})

	// Signalled case (iv, group): a group target still alive after 5 s -> SIGKILL to the same group.
	t.Run("signal_iv_group_sigkill_after_5s", func(t *testing.T) {
		var calls []sigCall
		res := stopProcess(context.Background(), StopRequest{
			Machine:  "this Mac",
			ThreadID: "thread-1",
			AgentPID: agentPID,
			Target:   Proc{PID: capped, Start: st0, MemBytes: 19 << 30, Cmd: "run-capped node"},
			Agents:   map[int]string{agentPID: "thread-1"},
		}, stopDeps{
			me:      t3cPID,
			uid:     myUID,
			logPath: filepath.Join(t.TempDir(), "guard.log"),
			readPS:  func(context.Context) ([]Proc, error) { return baseProcs(), nil },
			kill:    func(pid int, sig syscall.Signal) error { calls = append(calls, sigCall{pid, sig}); return nil },
			wait:    func(context.Context, time.Duration, func() bool) {},
			now:     func() time.Time { return st0.Add(time.Minute) },
		})
		assertNoAgentOrWatchdog(t, calls)
		if len(calls) != 2 || calls[0] != (sigCall{-capped, syscall.SIGTERM}) || calls[1] != (sigCall{-capped, syscall.SIGKILL}) {
			t.Fatalf("calls = %+v, want SIGTERM then SIGKILL to group -%d", calls, capped)
		}
		if !res.Stopped || !res.UsedKill || res.TargetKind != "group" {
			t.Fatalf("unexpected res: %+v", res)
		}
	})

	// Signalled case (iv): still alive after 5 s with same start -> SIGKILL under same rule.
	t.Run("signal_iv_sigkill_after_5s", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "guard.log")
		var calls []sigCall
		res := stopProcess(context.Background(), StopRequest{
			Machine:  "this Mac",
			ThreadID: "thread-1",
			AgentPID: agentPID,
			Target:   Proc{PID: runaway, Start: st0, MemBytes: 19 << 30, Cmd: "node --test"},
			Agents:   map[int]string{agentPID: "thread-1"},
		}, stopDeps{
			me:      t3cPID,
			uid:     myUID,
			logPath: logPath,
			readPS:  func(context.Context) ([]Proc, error) { return baseProcs(), nil },
			kill: func(pid int, sig syscall.Signal) error {
				calls = append(calls, sigCall{pid, sig})
				return nil
			},
			wait: func(context.Context, time.Duration, func() bool) {},
			now:  func() time.Time { return st0.Add(time.Minute) },
		})
		assertNoAgentOrWatchdog(t, calls)
		if len(calls) != 2 || calls[0] != (sigCall{runaway, syscall.SIGTERM}) || calls[1] != (sigCall{runaway, syscall.SIGKILL}) {
			t.Fatalf("calls = %+v, want SIGTERM then SIGKILL to %d", calls, runaway)
		}
		if !res.Stopped || !res.UsedKill {
			t.Fatalf("unexpected res: %+v", res)
		}
	})

	// Signalled case (v): pid reused (new start time) before SIGKILL -> no SIGKILL, log line written.
	t.Run("signal_v_pid_reused_before_sigkill", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "guard.log")
		var calls []sigCall
		step := 0
		res := stopProcess(context.Background(), StopRequest{
			Machine:  "this Mac",
			ThreadID: "thread-1",
			AgentPID: agentPID,
			Target:   Proc{PID: runaway, Start: st0, MemBytes: 19 << 30, Cmd: "node --test"},
			Agents:   map[int]string{agentPID: "thread-1"},
		}, stopDeps{
			me:      t3cPID,
			uid:     myUID,
			logPath: logPath,
			readPS: func(context.Context) ([]Proc, error) {
				step++
				ps := baseProcs()
				if step >= 2 {
					for i := range ps {
						if ps[i].PID == runaway {
							ps[i].Start = st0.Add(5 * time.Second)
						}
					}
				}
				return ps, nil
			},
			kill: func(pid int, sig syscall.Signal) error {
				calls = append(calls, sigCall{pid, sig})
				return nil
			},
			wait: func(context.Context, time.Duration, func() bool) {},
			now:  func() time.Time { return st0.Add(time.Minute) },
		})
		assertNoAgentOrWatchdog(t, calls)
		if len(calls) != 1 || calls[0].sig != syscall.SIGTERM {
			t.Fatalf("calls = %+v, want only SIGTERM (no SIGKILL on reused pid)", calls)
		}
		if !res.Refused || res.RefuseKind != "changed_before_kill" {
			t.Fatalf("unexpected res: %+v", res)
		}
		b, _ := os.ReadFile(logPath)
		if !strings.Contains(string(b), "changed before SIGKILL") {
			t.Errorf("log missing changed before SIGKILL: %q", string(b))
		}
	})

	// Signalled case (vi): zombie after SIGTERM -> counted as gone, no SIGKILL, result "stopped".
	t.Run("signal_vi_zombie_after_sigterm", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "guard.log")
		var calls []sigCall
		step := 0
		res := stopProcess(context.Background(), StopRequest{
			Machine:  "this Mac",
			ThreadID: "thread-1",
			AgentPID: agentPID,
			Target:   Proc{PID: runaway, Start: st0, MemBytes: 19 << 30, Cmd: "node --test"},
			Agents:   map[int]string{agentPID: "thread-1"},
		}, stopDeps{
			me:      t3cPID,
			uid:     myUID,
			logPath: logPath,
			readPS: func(context.Context) ([]Proc, error) {
				step++
				ps := baseProcs()
				if step >= 2 {
					for i := range ps {
						if ps[i].PID == runaway {
							ps[i].Stat = "Z+"
						}
					}
					return ps, nil // the code under test must drop the zombie row itself
				}
				return ps, nil
			},
			kill: func(pid int, sig syscall.Signal) error {
				calls = append(calls, sigCall{pid, sig})
				return nil
			},
			wait: func(context.Context, time.Duration, func() bool) {},
			now:  func() time.Time { return st0.Add(time.Minute) },
		})
		assertNoAgentOrWatchdog(t, calls)
		if len(calls) != 1 || calls[0].sig != syscall.SIGTERM {
			t.Fatalf("calls = %+v, want only SIGTERM (zombie counts as gone)", calls)
		}
		if !res.Stopped || res.UsedKill {
			t.Fatalf("unexpected res: %+v", res)
		}
		b, _ := os.ReadFile(logPath)
		if !strings.Contains(string(b), "stopped") {
			t.Errorf("log missing stopped: %q", string(b))
		}
	})

	// Signalled case (viii), plan r10: a child of a 2.2 orphan (group led by a live descendant of the agent), in the
	// orphan's group, gets one SIGTERM to its pid; once that leader has exited (the orphan carries no id), refused.
	t.Run("signal_viii_child_of_2.2_orphan", func(t *testing.T) {
		const leader, orphan, child = 45230, 45231, 45232
		for _, leaderLives := range []bool{true, false} {
			procs := baseProcs()
			if leaderLives {
				procs = append(procs, Proc{PID: leader, PPID: agentPID, PGID: leader, UID: myUID, Stat: "S", Start: st0, Cmd: "sh -c x"})
			}
			procs = append(procs,
				Proc{PID: orphan, PPID: 1, PGID: leader, UID: myUID, Stat: "S", Start: st0, Cmd: "npm run dev"},
				Proc{PID: child, PPID: orphan, PGID: leader, UID: myUID, Stat: "R", Start: st0, Cmd: "node server.js"})
			var calls []sigCall
			res := stopProcess(context.Background(), StopRequest{
				Machine:  "this Mac",
				ThreadID: "thread-1",
				AgentPID: agentPID,
				Target:   Proc{PID: child, Start: st0, Cmd: "node server.js"},
				Agents:   map[int]string{agentPID: "thread-1"},
			}, stopDeps{
				me:      t3cPID,
				uid:     myUID,
				logPath: filepath.Join(t.TempDir(), "guard.log"),
				readPS: func(context.Context) ([]Proc, error) {
					if len(calls) > 0 {
						return slices.DeleteFunc(slices.Clone(procs), func(p Proc) bool { return p.PID == child }), nil
					}
					return procs, nil
				},
				readEnv: func(int) (string, bool) { return "", true }, // readable, no thread id
				kill:    func(pid int, sig syscall.Signal) error { calls = append(calls, sigCall{pid, sig}); return nil },
				wait:    func(context.Context, time.Duration, func() bool) {},
				now:     func() time.Time { return st0.Add(time.Minute) },
			})
			assertNoAgentOrWatchdog(t, calls)
			if leaderLives && (!res.Stopped || !slices.Equal(calls, []sigCall{{child, syscall.SIGTERM}})) {
				t.Fatalf("leader alive: res %+v calls %+v, want one SIGTERM to pid %d", res, calls, child)
			}
			if !leaderLives && (!res.Refused || res.StatusMsg != StopRefusedMsg || len(calls) != 0) {
				t.Fatalf("leader gone: res %+v calls %+v, want refused with no signal", res, calls)
			}
		}
	})

	// stopOnce stops target over procs (gone after the first signal) and returns the result and every signal.
	stopOnce := func(t *testing.T, procs []Proc, target int) (StopResult, []sigCall) {
		t.Helper()
		var calls []sigCall
		res := stopProcess(context.Background(), StopRequest{
			Machine:  "this Mac",
			ThreadID: "thread-1",
			AgentPID: agentPID,
			Target:   Proc{PID: target, Start: st0, Cmd: "x"},
			Agents:   map[int]string{agentPID: "thread-1"},
		}, stopDeps{
			me:      t3cPID,
			uid:     myUID,
			logPath: filepath.Join(t.TempDir(), "guard.log"),
			readPS: func(context.Context) ([]Proc, error) {
				if len(calls) > 0 {
					return slices.DeleteFunc(slices.Clone(procs), func(p Proc) bool { return p.PID == target }), nil
				}
				return procs, nil
			},
			readEnv: func(int) (string, bool) { return "", true }, // readable, no thread id
			kill:    func(pid int, sig syscall.Signal) error { calls = append(calls, sigCall{pid, sig}); return nil },
			wait:    func(context.Context, time.Duration, func() bool) {},
			now:     func() time.Time { return st0.Add(time.Minute) },
		})
		assertNoAgentOrWatchdog(t, calls)
		return res, calls
	}

	// Signalled case (ix), plan r11: the 2.2 orphan of (viii) is Top and its child shares its group: one SIGTERM to
	// the orphan's pid, zero group signals (the child is valid only through the orphan).
	t.Run("signal_ix_2.2_orphan_top_child_in_group", func(t *testing.T) {
		const leader, orphan, child = 45230, 45231, 45232
		procs := append(baseProcs(),
			Proc{PID: leader, PPID: agentPID, PGID: leader, UID: myUID, Stat: "S", Start: st0, Cmd: "sh -c x"},
			Proc{PID: orphan, PPID: 1, PGID: leader, UID: myUID, Stat: "S", Start: st0, Cmd: "npm run dev"},
			Proc{PID: child, PPID: orphan, PGID: leader, UID: myUID, Stat: "R", Start: st0, Cmd: "node server.js"})
		res, calls := stopOnce(t, procs, orphan)
		if !res.Stopped || !slices.Equal(calls, []sigCall{{orphan, syscall.SIGTERM}}) {
			t.Fatalf("res %+v calls %+v, want one SIGTERM to pid %d", res, calls, orphan)
		}
	})

	// Plan r11 2.5: T3's server, app and helpers are never a group member, so a descendant-led group holding one
	// gets a pid signal only.
	t.Run("signal_x_t3_named_member_pid_only", func(t *testing.T) {
		const leader, member = 45240, 45241
		for _, cmd := range []string{
			"node /w/apps/server/dist/bin.mjs",
			`du -sh /Users/x/Library/Application Support/T3 Code`,
			"/A/T3 Code Helper.app/Contents/MacOS/T3 Code Helper",
		} {
			procs := append(baseProcs(),
				Proc{PID: leader, PPID: agentPID, PGID: leader, UID: myUID, Stat: "R", Start: st0, Cmd: "node build.js"},
				Proc{PID: member, PPID: leader, PGID: leader, UID: myUID, Stat: "S", Start: st0, Cmd: cmd})
			res, calls := stopOnce(t, procs, leader)
			if !res.Stopped || !slices.Equal(calls, []sigCall{{leader, syscall.SIGTERM}}) {
				t.Fatalf("member %q: res %+v calls %+v, want one SIGTERM to pid %d", cmd, res, calls, leader)
			}
		}
	})

	// Signalled case (vii): Linux scope member re-parented to systemd --user is valid; pid outside scope is not.
	t.Run("signal_vii_linux_scope", func(t *testing.T) {
		const (
			systemdUser   = 10
			reparented    = 50001
			outOfScope    = 50002
			reparentedKid = 50004 // 50003 is case 3's out-of-scope joiner
		)
		scope := map[int]bool{agentPID: true, reparented: true, reparentedKid: true}
		linuxProcs := func(alive bool) []Proc {
			ps := []Proc{
				{PID: 1, PPID: 0, PGID: 1, UID: 0, Stat: "Ss", Start: st0, Cmd: "systemd"},
				{PID: systemdUser, PPID: 1, PGID: systemdUser, UID: myUID, Stat: "Ss", Start: st0, Cmd: "systemd --user"},
				{PID: agentPID, PPID: systemdUser, PGID: agentPID, UID: myUID, Stat: "Ss", Start: st0, Cmd: "claude"},
				{PID: outOfScope, PPID: systemdUser, PGID: outOfScope, UID: myUID, Stat: "S", Start: st0, Cmd: "outside"},
			}
			if alive {
				// with its in-scope child, a group of 2 (a target alone in its group gets a pid signal, code check S2 r3 #4)
				ps = append(ps, Proc{PID: reparented, PPID: systemdUser, PGID: reparented, UID: myUID, Stat: "R", Start: st0, Cmd: "reparented-worker"},
					Proc{PID: reparentedKid, PPID: reparented, PGID: reparented, UID: myUID, Stat: "S", Start: st0, Cmd: "worker-child"})
			}
			return ps
		}

		// Valid: reparented is in scope
		var calls []sigCall
		step := 0
		res := stopProcess(context.Background(), StopRequest{
			Machine:   "devbox",
			ThreadID:  "thread-linux-1",
			AgentPID:  agentPID,
			ScopePath: "scope",
			Target:    Proc{PID: reparented, Start: st0, MemBytes: 19 << 30, Cmd: "reparented-worker"},
			Agents:    map[int]string{agentPID: "thread-linux-1"},
		}, stopDeps{
			me:        t3cPID,
			uid:       myUID,
			logPath:   filepath.Join(t.TempDir(), "guard.log"),
			readPS:    func(context.Context) ([]Proc, error) { step++; return linuxProcs(step == 1), nil },
			readScope: func(string) (map[int]bool, error) { return scope, nil },
			kill:      func(pid int, sig syscall.Signal) error { calls = append(calls, sigCall{pid, sig}); return nil },
			wait:      func(context.Context, time.Duration, func() bool) {},
			now:       func() time.Time { return st0.Add(time.Minute) },
		})
		assertNoAgentOrWatchdog(t, calls)
		if !res.Stopped || len(calls) != 1 || calls[0].target != -reparented {
			t.Fatalf("linux in-scope reparented failed: res=%+v calls=%+v", res, calls)
		}

		// Refused: outOfScope is NOT in scope
		calls = nil
		res2 := stopProcess(context.Background(), StopRequest{
			Machine:   "devbox",
			ThreadID:  "thread-linux-1",
			AgentPID:  agentPID,
			ScopePath: "scope",
			Target:    Proc{PID: outOfScope, Start: st0, MemBytes: 19 << 30, Cmd: "outside"},
			Agents:    map[int]string{agentPID: "thread-linux-1"},
		}, stopDeps{
			me:        t3cPID,
			uid:       myUID,
			logPath:   filepath.Join(t.TempDir(), "guard.log"),
			readPS:    func(context.Context) ([]Proc, error) { return linuxProcs(true), nil },
			readScope: func(string) (map[int]bool, error) { return scope, nil },
			kill:      func(pid int, sig syscall.Signal) error { calls = append(calls, sigCall{pid, sig}); return nil },
			wait:      func(context.Context, time.Duration, func() bool) {},
			now:       func() time.Time { return st0.Add(time.Minute) },
		})
		if len(calls) != 0 || !res2.Refused || res2.StatusMsg != StopRefusedMsg {
			t.Fatalf("linux out-of-scope should refuse: res=%+v calls=%+v", res2, calls)
		}

		// Pid only: an in-scope target whose group also holds a process outside the scope.
		calls = nil
		step = 0
		withJoiner := func() []Proc {
			return append(linuxProcs(step == 1), Proc{PID: outOfScope + 1, PPID: systemdUser, PGID: reparented, UID: myUID, Stat: "S", Start: st0, Cmd: "joined-from-outside"})
		}
		res3 := stopProcess(context.Background(), StopRequest{
			Machine:   "devbox",
			ThreadID:  "thread-linux-1",
			AgentPID:  agentPID,
			ScopePath: "scope",
			Target:    Proc{PID: reparented, Start: st0, MemBytes: 19 << 30, Cmd: "reparented-worker"},
			Agents:    map[int]string{agentPID: "thread-linux-1"},
		}, stopDeps{
			me:        t3cPID,
			uid:       myUID,
			logPath:   filepath.Join(t.TempDir(), "guard.log"),
			readPS:    func(context.Context) ([]Proc, error) { step++; return withJoiner(), nil },
			readScope: func(string) (map[int]bool, error) { return scope, nil },
			kill:      func(pid int, sig syscall.Signal) error { calls = append(calls, sigCall{pid, sig}); return nil },
			wait:      func(context.Context, time.Duration, func() bool) {},
			now:       func() time.Time { return st0.Add(time.Minute) },
		})
		if !res3.Stopped || len(calls) != 1 || calls[0] != (sigCall{reparented, syscall.SIGTERM}) {
			t.Fatalf("linux group with an out-of-scope member should signal the pid only: res=%+v calls=%+v", res3, calls)
		}
	})
}

// 2.g: each of the 5 harness markers + 2 Codex names set alone refuses (no signal, message, one log line);
// CODEX_HOME and CLAUDE_CONFIG_DIR set alone let the stop run.
func TestStopRefusedInAgent(t *testing.T) {
	all := []string{
		"CLAUDECODE",
		"CLAUDE_CODE_ENTRYPOINT",
		"CLAUDE_CODE_SESSION_ID",
		"T3CODE_THREAD_ID",
		"CODEX_COMPANION_SESSION_ID",
		"CODEX_THREAD_ID",
		"CODEX_TOOL_CALL_ID",
		"CODEX_HOME",
		"CLAUDE_CONFIG_DIR",
	}
	clearAll := func(t *testing.T) {
		t.Helper()
		for _, k := range all {
			t.Setenv(k, "")
		}
	}

	st0 := time.Date(2026, 12, 11, 18, 58, 5, 0, time.Local)
	procs := func(alive bool) []Proc {
		out := []Proc{
			{PID: 1, PPID: 0, PGID: 1, UID: 0, Stat: "Ss", Start: st0, Cmd: "launchd"},
			{PID: 100, PPID: 1, PGID: 100, UID: 501, Stat: "Ss", Start: st0, Cmd: "claude"},
		}
		if alive {
			out = append(out, Proc{PID: 101, PPID: 100, PGID: 100, UID: 501, Stat: "R", Start: st0, Cmd: "node"})
		}
		return out
	}

	markers := []string{
		"CLAUDECODE",
		"CLAUDE_CODE_ENTRYPOINT",
		"CLAUDE_CODE_SESSION_ID",
		"T3CODE_THREAD_ID",
		"CODEX_COMPANION_SESSION_ID",
		"CODEX_THREAD_ID",
		"CODEX_TOOL_CALL_ID",
	}
	for _, k := range markers {
		t.Run("refuse_"+k, func(t *testing.T) {
			clearAll(t)
			t.Setenv(k, "active")
			logPath := filepath.Join(t.TempDir(), "guard.log")
			var signals int
			res := stopProcess(context.Background(), StopRequest{
				Machine:  "this Mac",
				ThreadID: "thread-1",
				AgentPID: 100,
				Target:   Proc{PID: 101, Start: st0, MemBytes: 19 << 30, Cmd: "node"},
				Agents:   map[int]string{100: "thread-1"},
			}, stopDeps{
				me:      999,
				uid:     501,
				logPath: logPath,
				readPS:  func(context.Context) ([]Proc, error) { return procs(true), nil },
				kill:    func(int, syscall.Signal) error { signals++; return nil },
				wait:    func(context.Context, time.Duration, func() bool) {},
				now:     func() time.Time { return st0.Add(time.Minute) },
			})
			if signals != 0 {
				t.Fatalf("%s: sent %d signals, want 0", k, signals)
			}
			if !res.Refused || res.StatusMsg != StopInAgentMsg {
				t.Fatalf("%s: res = %+v, want Refused with %q", k, res, StopInAgentMsg)
			}
			b, err := os.ReadFile(logPath)
			if err != nil || strings.Count(strings.TrimSpace(string(b)), "\n") != 0 || len(b) == 0 {
				t.Errorf("%s: expected 1 log line, got %q (err %v)", k, string(b), err)
			}
		})
	}

	t.Run("allow_config_dirs_only", func(t *testing.T) {
		clearAll(t)
		t.Setenv("CODEX_HOME", "/tmp/codex")
		t.Setenv("CLAUDE_CONFIG_DIR", "/tmp/claude")
		logPath := filepath.Join(t.TempDir(), "guard.log")
		var signals int
		step := 0
		res := stopProcess(context.Background(), StopRequest{
			Machine:  "this Mac",
			ThreadID: "thread-1",
			AgentPID: 100,
			Target:   Proc{PID: 101, Start: st0, MemBytes: 19 << 30, Cmd: "node"},
			Agents:   map[int]string{100: "thread-1"},
		}, stopDeps{
			me:      999,
			uid:     501,
			logPath: logPath,
			readPS:  func(context.Context) ([]Proc, error) { step++; return procs(step == 1), nil },
			kill:    func(int, syscall.Signal) error { signals++; return nil },
			wait:    func(context.Context, time.Duration, func() bool) {},
			now:     func() time.Time { return st0.Add(time.Minute) },
		})
		if signals != 1 || !res.Stopped {
			t.Fatalf("CODEX_HOME/CLAUDE_CONFIG_DIR should allow stop: signals=%d res=%+v", signals, res)
		}
	})
}

// 2.h (data layer): remote answering "unknown verb guard" maps to ErrOldRemote and stays reachable.
func TestGuardRemoteOldData(t *testing.T) {
	setup(t)
	td, _ := filepath.Abs("../../testdata")
	t.Setenv("FAKE_SSH_EXEC", filepath.Join(td, "fake-ssh", "old-tec-h"))
	oldBin := filepath.Join(t.TempDir(), "old-tec-h")
	script := "#!/bin/sh\nprintf '{\"error\":\"unknown verb guard\"}\\n'\nexit 1\n"
	if err := os.WriteFile(oldBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_SSH_EXEC", oldBin)
	r := &remote{label: "devbox", bin: defaultRemoteBin, reachable: true}
	_, err := r.Guard(context.Background(), 16<<30)
	if !errors.Is(err, ErrOldRemote) {
		t.Fatalf("err = %v, want ErrOldRemote", err)
	}
	if !r.Machine().Reachable {
		t.Fatalf("machine should stay reachable on unknown verb guard")
	}
}

func TestGuardCodexMachineTotal(t *testing.T) {
	psRaw := "25461 25452 25461   501 Ss   Fri Dec 11 11:38:47 2026     100000   0.0 T3 apps/server/dist/bin.mjs\n" +
		"60001 25461 60001   501 Ss   Fri Dec 11 15:00:00 2026    1048576  12.0 codex app-server --listen stdio\n" +
		"60002 60001 60002   501 R    Fri Dec 11 15:01:00 2026    1048576  36.0 node tool-call.mjs\n"
	l := guardDB(t, nil)
	l.guard = &guardSampler{
		goos:     "darwin",
		uid:      501,
		runPS:    func(context.Context) (string, error) { return psRaw, nil },
		runPSEnv: func(context.Context, []int) (string, error) { return "", nil },
		now:      time.Now,
	}
	loads, err := l.Guard(context.Background(), 1<<30) // 1 GB limit: 2 GB Codex total is over
	if err != nil {
		t.Fatal(err)
	}
	if len(loads) != 1 || !loads[0].Codex || loads[0].ThreadID != "" || !loads[0].Over {
		t.Fatalf("got %+v, want 1 Codex total Over=true", loads)
	}
	if loads[0].MemBytes != 2<<30 || loads[0].CPU != 48.0 {
		t.Errorf("Codex mem=%d cpu=%v, want %d 48.0", loads[0].MemBytes, loads[0].CPU, uint64(2<<30))
	}
}

func TestGuardLinuxNulEnvironAndCPUDelta(t *testing.T) {
	root := t.TempDir()
	scope := filepath.Join(root, "cgroup", "app-t3code-agents.slice", "t3code-claude-x.scope")
	if err := os.MkdirAll(scope, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(scope, "memory.current"), []byte("1073741824\n"), 0o644)
	os.WriteFile(filepath.Join(scope, "memory.swap.current"), []byte("0\n"), 0o644)
	os.WriteFile(filepath.Join(scope, "cgroup.procs"), []byte("200\n"), 0o644)

	proc := filepath.Join(root, "proc")
	os.MkdirAll(filepath.Join(proc, "200"), 0o755)
	os.WriteFile(filepath.Join(proc, "stat"), []byte("btime 1765450000\n"), 0o644)
	os.WriteFile(filepath.Join(proc, "200", "stat"), []byte("200 (claude) S 50 200 200 0 -1 0 0 0 0 0 100 50 0 0 20 0 1 0 1000\n"), 0o644)
	os.WriteFile(filepath.Join(proc, "200", "status"), []byte("Uid:\t1000\nVmRSS:\t100000 kB\nVmSwap:\t0 kB\n"), 0o644)
	os.WriteFile(filepath.Join(proc, "200", "cmdline"), []byte("claude\x00--session-id=x\x00"), 0o644)
	os.WriteFile(filepath.Join(proc, "200", "environ"), []byte("FOO=1\x00T3CODE_THREAD_ID=nul-tid\x00BAR=2\x00"), 0o644)

	nowT := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	l := guardDB(t, nil)
	l.guard = &guardSampler{
		goos:       "linux",
		uid:        1000,
		cgroupRoot: filepath.Join(root, "cgroup"),
		procRoot:   proc,
		now:        func() time.Time { return nowT },
	}
	loads, err := l.Guard(context.Background(), 16<<30)
	if err != nil || len(loads) != 1 || loads[0].ThreadID != "nul-tid" {
		t.Fatalf("tick 1: loads=%+v err=%v", loads, err)
	}
	// Tick 2: 3 seconds later, +150 ticks (1.5 CPU-seconds in 3 s = 50% of 1 core).
	nowT = nowT.Add(3 * time.Second)
	os.WriteFile(filepath.Join(proc, "200", "stat"), []byte("200 (claude) S 50 200 200 0 -1 0 0 0 0 0 200 100 0 0 20 0 1 0 1000\n"), 0o644)
	loads, err = l.Guard(context.Background(), 16<<30)
	if err != nil || len(loads) != 1 || loads[0].CPU < 49.9 || loads[0].CPU > 50.1 {
		t.Fatalf("tick 2: loads=%+v err=%v, want CPU ~50%%", loads, err)
	}
}

// Code check S2 r1 #5: a sampler error is logged when its message changes, and a repeat at most once a minute.
func TestGuardErrorLogRateLimited(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	at := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	old := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = old; LogGuardError(nil) })
	LogGuardError(nil)

	a, b := errors.New("ps: exit 1"), errors.New("cgroup: permission denied")
	for _, step := range []struct {
		after time.Duration
		err   error
		lines int
	}{
		{0, a, 1},
		{3 * time.Second, a, 1},
		{6 * time.Second, a, 1},
		{9 * time.Second, b, 2},
		{12 * time.Second, a, 3},
		{40 * time.Second, a, 3},
		{73 * time.Second, a, 4},
		{76 * time.Second, nil, 4},
		{79 * time.Second, a, 5},
	} {
		at = time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC).Add(step.after)
		LogGuardError(step.err)
		got, _ := os.ReadFile(filepath.Join(dir, "tec-h", "guard.log"))
		if n := strings.Count(string(got), "\n"); n != step.lines {
			t.Fatalf("after +%v %v: %d lines, want %d:\n%s", step.after, step.err, n, step.lines, got)
		}
	}
}

// QA S2 r1 #2: every chat carries its T3 title, so the UI can name a chat outside the open project.
func TestGuardTitles(t *testing.T) {
	l := guardDB(t, nil)
	db, err := sql.Open("sqlite", filepath.Join(l.dir, "statev2.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`create table orchestration_v2_projection_threads (thread_id text, title text)`)
	exec(`insert into orchestration_v2_projection_threads values ('thread-1', ?)`, "Runaway in \x1b[31manother\x1b[0m project")
	exec(`insert into orchestration_v2_projection_threads values ('thread-2', '')`)
	psRaw := "25461 25452 25461   501 Ss   Fri Dec 11 11:38:47 2026     100000   0.0 T3 apps/server/dist/bin.mjs\n" +
		"39149 25461 39149   501 Ss   Fri Dec 11 15:21:37 2026     500000   1.0 claude --session-id=sess-1\n" +
		"39150 25461 39150   501 Ss   Fri Dec 11 15:21:37 2026     500000   1.0 claude --session-id=sess-2\n"
	at := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	l.guard = &guardSampler{
		goos:  "darwin",
		uid:   501,
		runPS: func(context.Context) (string, error) { return psRaw, nil },
		runPSEnv: func(context.Context, []int) (string, error) {
			return "39149 claude --session-id=sess-1 T3CODE_THREAD_ID=thread-1\n39150 claude --session-id=sess-2 T3CODE_THREAD_ID=thread-2\n", nil
		},
		runCwd: func(context.Context, int) string { return "" },
		now:    func() time.Time { return at },
	}
	titles := func(after time.Duration) map[string]string {
		t.Helper()
		at = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC).Add(after)
		loads, err := l.Guard(context.Background(), 16<<30)
		if err != nil || len(loads) != 2 {
			t.Fatalf("+%v: loads = %+v err = %v", after, loads, err)
		}
		return map[string]string{loads[0].ThreadID: loads[0].Title, loads[1].ThreadID: loads[1].Title}
	}
	// Code check S2 r3 #2 (H): escape codes in a title never reach the terminal.
	if got := titles(0); got["thread-1"] != "Runaway in  [31manother [0m project" || got["thread-2"] != "" {
		t.Fatalf("titles = %q, want thread-1 with ESC made a space and thread-2 untitled", got)
	}
	// r3 #5: both answers are cached (an untitled chat does not reopen T3's database every tick) for a minute,
	// then read again, so a chat T3 renames gets its new title.
	exec(`update orchestration_v2_projection_threads set title = 'Renamed' where thread_id = 'thread-1'`)
	exec(`update orchestration_v2_projection_threads set title = 'Named later' where thread_id = 'thread-2'`)
	if got := titles(3 * time.Second); got["thread-1"] != "Runaway in  [31manother [0m project" || got["thread-2"] != "" {
		t.Fatalf("+3s titles = %q, want both still cached", got)
	}
	if got := titles(61 * time.Second); got["thread-1"] != "Renamed" || got["thread-2"] != "Named later" {
		t.Fatalf("+61s titles = %q, want both read again", got)
	}
}

// QA S2 r1 #1 (G6): Guard's own copy of T3's resource monitor, driven over its JSON-lines protocol v3.
func TestGuardFakeMonitorHelper(t *testing.T) {
	mode := os.Getenv("T3C_FAKE_MONITOR")
	if mode == "" {
		return
	}
	ver := 3
	if mode == "v4" {
		ver = 4
	}
	fmt.Printf(`{"version":%d,"type":"hello","sidecarPid":%d}`+"\n", ver, os.Getpid())
	sc := bufio.NewScanner(os.Stdin)
	root, ext := 0, ""
	for sc.Scan() {
		var req struct {
			Type, RequestID   string
			RootPid           int
			ExternalProcesses []struct{ Pid int }
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		if req.Type == "configure" {
			root, ext = req.RootPid, ""
			var pids []int
			for _, e := range req.ExternalProcesses { // T3's monitor reports each external pid among the processes
				pids = append(pids, e.Pid)
				ext += fmt.Sprintf(`,{"pid":%d,"ppid":1,"status":"Run","command":"orphan %d","cpuPercent":9,"residentBytes":3000}`, e.Pid, e.Pid)
			}
			if logDir := os.Getenv("T3C_FAKE_MONITOR_LOG"); logDir != "" {
				f, err := os.OpenFile(filepath.Join(logDir, fmt.Sprintf("%d.log", req.RootPid)), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
				if err == nil {
					if pids == nil {
						pids = []int{}
					}
					b, _ := json.Marshal(pids)
					f.Write(append(b, '\n'))
					f.Close()
				}
			}
			continue
		}
		if req.Type != "sampleNow" {
			continue
		}
		if mode == "die" {
			os.Exit(0)
		}
		snapVer := 3
		if mode == "snapv4" {
			snapVer = 4
		}
		fmt.Println(`{"version":3,"type":"snapshot","requestId":"stale","processes":[]}`)
		// pids are relative to the configured root (100 -> 100, 200, 201, 202), so two fakes watch two trees.
		fmt.Printf(`{"version":%d,"type":"snapshot","requestId":%q,"processes":[`+
			`{"pid":%d,"ppid":1,"status":"Run","command":"T3 apps/server/dist/bin.mjs","cpuPercent":1.5,"residentBytes":1000},`+
			`{"pid":%d,"ppid":%d,"status":"Sleep","command":"claude --session-id=s","cpuPercent":2,"residentBytes":5000},`+
			`{"pid":%d,"ppid":%d,"status":"Zombie","command":"x","cpuPercent":0,"residentBytes":0},`+
			`{"pid":%d,"ppid":999,"status":"Run","command":"reused pid","cpuPercent":0,"residentBytes":7}%s]}`+"\n",
			snapVer, req.RequestID, root, root+100, root, root+101, root+100, root+102, ext)
	}
	os.Exit(0)
}

// fakeMonitorCmd runs TestGuardFakeMonitorHelper as a monitor speaking protocol 3 in the given mode.
func fakeMonitorCmd(mode string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestGuardFakeMonitorHelper$")
	cmd.Env = append(os.Environ(), "T3C_FAKE_MONITOR="+mode)
	return cmd
}

// monitorSeams points sampleT3Monitor at a fake sysctl table, fake T3 monitors and fake monitor binaries, and
// counts how often it looks for T3's monitors and starts a copy.
func monitorSeams(t *testing.T, all *map[int]Proc, mons *[]t3Mon, mode *string) (finds, starts *int) {
	t.Helper()
	finds, starts = new(int), new(int)
	oldK, oldF, oldC := kinfoRead, findMonitors, monitorCmd
	kinfoRead = func() (map[int]Proc, error) {
		cp := make(map[int]Proc, len(*all))
		for k, v := range *all {
			cp[k] = v
		}
		return cp, nil
	}
	findMonitors = func() []t3Mon { *finds++; return *mons }
	monitorCmd = func(string) *exec.Cmd { *starts++; return fakeMonitorCmd(*mode) }
	StopGuardMonitor()
	t.Cleanup(func() { StopGuardMonitor(); kinfoRead, findMonitors, monitorCmd = oldK, oldF, oldC })
	resetGuardEnv(t, func(int) (string, string, []string) { return "", "", nil }) // fake pids: no real process's environment
	return finds, starts
}

// Code check S2 r3 #1, #2 (F, I), #6: orphans of a chat's groups are measured, every T3 server is watched,
// a restarted T3 gets a new copy, a missing monitor is looked for again only every 30 s.
func TestGuardMonitorLifecycle(t *testing.T) {
	uid := os.Getuid()
	t1 := time.Date(2026, 12, 12, 8, 0, 0, 0, time.Local)
	at := t1
	old := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = old })
	cfgDir := t.TempDir()
	t.Setenv("T3C_FAKE_MONITOR_LOG", cfgDir)
	readCfg := func(root int) []string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(cfgDir, fmt.Sprintf("%d.log", root)))
		if err != nil {
			t.Fatalf("read configure log for %d: %v", root, err)
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
	all := map[int]Proc{
		100: {PID: 100, PPID: 1, PGID: 100, UID: uid, Stat: "S", Start: t1},
		200: {PID: 200, PPID: 100, PGID: 200, UID: uid, Stat: "S", Start: t1},
		202: {PID: 202, PPID: 200, PGID: 200, UID: uid, Stat: "S", Start: t1},
		300: {PID: 300, PPID: 200, PGID: 300, UID: uid, Stat: "S", Start: t1},   // a tool shell's job leader under the agent
		301: {PID: 301, PPID: 1, PGID: 300, UID: uid, Stat: "S", Start: t1},     // `cmd &`: orphaned, its leader still lives
		302: {PID: 302, PPID: 1, PGID: 300, UID: uid, Stat: "Z", Start: t1},     // a zombie orphan: gone
		303: {PID: 303, PPID: 1, PGID: 300, UID: uid + 1, Stat: "S", Start: t1}, // another user's: never
		310: {PID: 310, PPID: 200, PGID: 310, UID: uid, Stat: "Z", Start: t1},   // zombie group leader under the agent
		311: {PID: 311, PPID: 1, PGID: 310, UID: uid, Stat: "S", Start: t1},     // orphan whose group leader is a zombie
		400: {PID: 400, PPID: 1, PGID: 400, UID: uid, Stat: "S", Start: t1},     // live group leader outside T3
		401: {PID: 401, PPID: 1, PGID: 400, UID: uid, Stat: "S", Start: t1},     // orphan of a group outside T3
		500: {PID: 500, PPID: 1, PGID: 500, UID: uid, Stat: "S", Start: t1},     // a second T3 server
		600: {PID: 600, PPID: 500, PGID: 600, UID: uid, Stat: "S", Start: t1},
		602: {PID: 602, PPID: 600, PGID: 600, UID: uid, Stat: "S", Start: t1},
	}
	mons := []t3Mon{{100, t1, "fake"}, {500, t1, "fake"}}
	mode := "ok"
	finds, starts := monitorSeams(t, &all, &mons, &mode)
	ctx := context.Background()

	procs, _, err := sampleT3Monitor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]Proc{}
	for _, p := range procs {
		got[p.PID] = p
	}
	if got[200].Cmd == "" || got[600].Cmd == "" {
		t.Fatalf("procs = %v, want both T3 servers' agents (200 and 600)", procs)
	}
	if o := got[301]; o.MemBytes != 3000 || o.PGID != 300 || o.PPID != 1 {
		t.Fatalf("orphan 301 = %+v, want it measured through externalProcesses", o)
	}
	for _, pid := range []int{302, 303, 311, 401} {
		if _, ok := got[pid]; ok {
			t.Errorf("pid %d measured; only this user's live orphans of live groups under T3 count", pid)
		}
	}
	if cfg := readCfg(100); !slices.Equal(cfg, []string{"[]", "[301]"}) {
		t.Fatalf("root 100 configure log = %v, want [[] [301]] (only live same-uid orphan 301)", cfg)
	}
	if cfg := readCfg(500); !slices.Equal(cfg, []string{"[]"}) {
		t.Fatalf("root 500 configure log = %v, want [[]] (no redundant configure)", cfg)
	}
	if *starts != 2 {
		t.Fatalf("started %d copies, want one per T3 server (2)", *starts)
	}

	// Unchanged orphans do not resend configure; a new orphan sends one update.
	at = at.Add(3 * time.Second)
	if _, _, err := sampleT3Monitor(ctx); err != nil {
		t.Fatal(err)
	}
	if cfg := readCfg(100); !slices.Equal(cfg, []string{"[]", "[301]"}) {
		t.Fatalf("root 100 resent configure on unchanged orphans: %v", cfg)
	}
	if cfg := readCfg(500); !slices.Equal(cfg, []string{"[]"}) {
		t.Fatalf("root 500 resent configure on unchanged orphans: %v", cfg)
	}
	at = at.Add(3 * time.Second)
	all[305] = Proc{PID: 305, PPID: 1, PGID: 300, UID: uid, Stat: "S", Start: t1}
	if _, _, err := sampleT3Monitor(ctx); err != nil {
		t.Fatal(err)
	}
	if cfg := readCfg(100); !slices.Equal(cfg, []string{"[]", "[301]", "[301,305]"}) {
		t.Fatalf("root 100 configure log after new orphan = %v, want [[] [301] [301,305]]", cfg)
	}
	delete(all, 305)

	// T3 server 100 restarts under the same pid: its copy is replaced at once, not kept on the dead tree.
	at = at.Add(3 * time.Second)
	r := all[100]
	r.Start = t1.Add(time.Minute)
	all[100] = r
	mons = []t3Mon{{100, r.Start, "fake"}, {500, t1, "fake"}}
	if _, _, err := sampleT3Monitor(ctx); err != nil {
		t.Fatal(err)
	}
	if *starts != 3 {
		t.Fatalf("after T3's restart: %d copies started in all, want 3", *starts)
	}

	// No T3 monitor at all: `ps` is used, and T3's monitors are looked for again only after 30 s.
	StopGuardMonitor()
	mons = nil
	f0 := *finds
	for range 3 {
		at = at.Add(3 * time.Second)
		if _, _, err := sampleT3Monitor(ctx); !errors.Is(err, errNoT3Monitor) {
			t.Fatalf("err = %v, want errNoT3Monitor", err)
		}
	}
	if *finds-f0 != 1 {
		t.Fatalf("looked for T3's monitor %d times in 9 s, want 1", *finds-f0)
	}
	at = at.Add(30 * time.Second)
	sampleT3Monitor(ctx)
	if *finds-f0 != 2 {
		t.Fatalf("looked %d times after 39 s, want 2", *finds-f0)
	}

	// A copy that stops answering (or speaks another snapshot version) is an error, so that tick uses `ps`.
	for _, m := range []string{"die", "snapv4"} {
		StopGuardMonitor()
		mode, mons = m, []t3Mon{{100, r.Start, "fake"}}
		at = at.Add(time.Minute)
		if _, _, err := sampleT3Monitor(ctx); err == nil {
			t.Errorf("mode %s: a failing copy gave a sample", m)
		}
	}
}

// Code check S2 r4 #2 (N1-N4): orphansUnder keeps only this user's live non-leader orphans whose group leader
// is a live strict descendant of that T3 server.
func TestGuardOrphansUnder(t *testing.T) {
	const uid = 501
	all := map[int]Proc{
		100: {PID: 100, PPID: 1, PGID: 100, UID: uid, Stat: "S"},
		200: {PID: 200, PPID: 100, PGID: 200, UID: uid, Stat: "S"},
		300: {PID: 300, PPID: 200, PGID: 300, UID: uid, Stat: "S"},   // live leader under T3 100
		301: {PID: 301, PPID: 1, PGID: 300, UID: uid, Stat: "S"},     // valid orphan -> in
		302: {PID: 302, PPID: 1, PGID: 300, UID: uid, Stat: "Z"},     // zombie orphan -> out (N4)
		303: {PID: 303, PPID: 1, PGID: 300, UID: uid + 1, Stat: "S"}, // other uid -> out (N1)
		304: {PID: 304, PPID: 1, PGID: 304, UID: uid, Stat: "S"},     // self-led orphan -> out
		305: {PID: 305, PPID: 300, PGID: 300, UID: uid, Stat: "S"},   // non-orphan -> out
		310: {PID: 310, PPID: 200, PGID: 310, UID: uid, Stat: "Z"},   // zombie leader under T3 100
		311: {PID: 311, PPID: 1, PGID: 310, UID: uid, Stat: "S"},     // orphan of zombie leader -> out (N2)
		400: {PID: 400, PPID: 1, PGID: 400, UID: uid, Stat: "S"},     // live leader outside T3
		401: {PID: 401, PPID: 1, PGID: 400, UID: uid, Stat: "S"},     // orphan of non-T3 leader -> out (N3)
		411: {PID: 411, PPID: 1, PGID: 410, UID: uid, Stat: "S"},     // orphan whose leader is gone -> out
		421: {PID: 421, PPID: 1, PGID: 100, UID: uid, Stat: "S"},     // orphan whose leader is root itself -> out
		500: {PID: 500, PPID: 1, PGID: 500, UID: uid, Stat: "S"},     // second T3 server
		600: {PID: 600, PPID: 500, PGID: 600, UID: uid, Stat: "S"},
		610: {PID: 610, PPID: 600, PGID: 610, UID: uid, Stat: "S"},
		611: {PID: 611, PPID: 1, PGID: 610, UID: uid, Stat: "S"}, // orphan under second T3 server
	}
	if got := orphansUnder(all, 100, uid); !slices.Equal(got, []int{301}) {
		t.Errorf("orphansUnder(root 100) = %v, want [301]", got)
	}
	if got := orphansUnder(all, 500, uid); !slices.Equal(got, []int{611}) {
		t.Errorf("orphansUnder(root 500) = %v, want [611]", got)
	}
}

// Code check S2 r4 #1 (N7, N8, N12): monitor-copy recovery paths and copy shutdown.
func TestGuardMonitorRecovery(t *testing.T) {
	uid := os.Getuid()
	t1 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	setupRecovery := func(t *testing.T, all *map[int]Proc, mons *[]t3Mon, at *time.Time) (starts *int, cmds *[]*exec.Cmd) {
		t.Helper()
		starts = new(int)
		var list []*exec.Cmd
		cmds = &list
		oldNow, oldK, oldF, oldC := now, kinfoRead, findMonitors, monitorCmd
		now = func() time.Time { return *at }
		kinfoRead = func() (map[int]Proc, error) {
			cp := make(map[int]Proc, len(*all))
			for k, v := range *all {
				cp[k] = v
			}
			return cp, nil
		}
		findMonitors = func() []t3Mon { return *mons }
		monitorCmd = func(exe string) *exec.Cmd {
			*starts++
			cmd := fakeMonitorCmd(exe)
			*cmds = append(*cmds, cmd)
			return cmd
		}
		StopGuardMonitor()
		t.Cleanup(func() {
			StopGuardMonitor()
			for _, c := range *cmds {
				if c.Process != nil && c.ProcessState == nil {
					_ = c.Process.Kill()
					_ = c.Wait()
				}
			}
			now, kinfoRead, findMonitors, monitorCmd = oldNow, oldK, oldF, oldC
		})
		return starts, cmds
	}

	t.Run("running_server_without_copy_falls_back_to_ps", func(t *testing.T) {
		at := t1
		all := map[int]Proc{
			100: {PID: 100, PPID: 1, PGID: 100, UID: uid, Stat: "S", Start: t1},
			200: {PID: 200, PPID: 100, PGID: 200, UID: uid, Stat: "S", Start: t1},
			500: {PID: 500, PPID: 1, PGID: 500, UID: uid, Stat: "S", Start: t1},
			600: {PID: 600, PPID: 500, PGID: 600, UID: uid, Stat: "S", Start: t1},
		}
		// Server 100 gets a working copy; server 500's monitor fails handshake (v4).
		mons := []t3Mon{{100, t1, "ok"}, {500, t1, "v4"}}
		setupRecovery(t, &all, &mons, &at)

		ctx := context.Background()
		if _, _, err := sampleT3Monitor(ctx); !errors.Is(err, errNoT3Monitor) {
			t.Fatalf("sampleT3Monitor err = %v, want errNoT3Monitor while running server 500 has no copy", err)
		}

		// Through Guard, the tick falls back to `ps` and chats from both servers are kept.
		psRaw := fmt.Sprintf(
			"100 1 100 %d Ss Fri Dec 11 11:38:47 2026 10000 0.0 T3 apps/server/dist/bin.mjs\n"+
				"200 100 200 %d Ss Fri Dec 11 11:38:48 2026 500000 1.0 claude --session-id=s1\n"+
				"500 1 500 %d Ss Fri Dec 11 11:38:47 2026 10000 0.0 T3 apps/server/dist/bin.mjs\n"+
				"600 500 600 %d Ss Fri Dec 11 11:38:48 2026 600000 2.0 claude --session-id=s2\n",
			uid, uid, uid, uid,
		)
		psRuns := 0
		l := guardDB(t, nil)
		l.guard = &guardSampler{
			goos:          "darwin",
			uid:           uid,
			sampleMonitor: sampleT3Monitor,
			runPS:         func(context.Context) (string, error) { psRuns++; return psRaw, nil },
			runPSEnv: func(context.Context, []int) (string, error) {
				return "200 claude --session-id=s1 T3CODE_THREAD_ID=thread-1\n" +
					"600 claude --session-id=s2 T3CODE_THREAD_ID=thread-2\n", nil
			},
			runCwd: func(context.Context, int) string { return "" },
			now:    func() time.Time { return at },
		}
		loads, err := l.Guard(ctx, 16<<30)
		if err != nil {
			t.Fatalf("Guard err = %v", err)
		}
		if psRuns != 1 {
			t.Fatalf("psRuns = %d, want 1 (fallback when server 500 lacks a copy)", psRuns)
		}
		got := map[string]int{}
		for _, cl := range loads {
			got[cl.ThreadID] = cl.AgentPID
		}
		if got["thread-1"] != 200 || got["thread-2"] != 600 {
			t.Fatalf("loads = %v, want both servers' chats (thread-1=200, thread-2=600)", got)
		}

		// Once server 500 exits, server 100's existing copy can serve samples again without `ps`.
		delete(all, 500)
		delete(all, 600)
		at = at.Add(3 * time.Second)
		if procs, _, err := sampleT3Monitor(ctx); err != nil || len(procs) == 0 {
			t.Fatalf("after server 500 exited: procs=%d err=%v, want server 100's copy to succeed", len(procs), err)
		}
	})

	t.Run("failed_copy_dropped_and_restarted", func(t *testing.T) {
		for _, failMode := range []string{"die", "snapv4"} {
			t.Run(failMode, func(t *testing.T) {
				at := t1
				all := map[int]Proc{
					100: {PID: 100, PPID: 1, PGID: 100, UID: uid, Stat: "S", Start: t1},
					200: {PID: 200, PPID: 100, PGID: 200, UID: uid, Stat: "S", Start: t1},
				}
				mons := []t3Mon{{100, t1, failMode}}
				starts, cmds := setupRecovery(t, &all, &mons, &at)
				ctx := context.Background()

				if _, _, err := sampleT3Monitor(ctx); err == nil {
					t.Fatalf("mode %s: want error from failing copy", failMode)
				}
				if *starts != 1 || len(*cmds) != 1 {
					t.Fatalf("starts = %d cmds = %d, want 1", *starts, len(*cmds))
				}
				if first := (*cmds)[0]; first.ProcessState == nil {
					t.Fatalf("mode %s: failed copy pid %d was not closed and waited", failMode, first.Process.Pid)
				} else if err := syscall.Kill(first.Process.Pid, 0); err == nil {
					t.Fatalf("mode %s: failed copy pid %d is still alive", failMode, first.Process.Pid)
				}

				// Within the 30 s scan back-off, the dropped copy is not reused: the tick falls back to `ps`.
				at = at.Add(3 * time.Second)
				if _, _, err := sampleT3Monitor(ctx); !errors.Is(err, errNoT3Monitor) {
					t.Fatalf("mode %s: next tick err = %v, want errNoT3Monitor", failMode, err)
				}

				// After the 30 s scan window, a fresh copy is started and succeeds.
				mons = []t3Mon{{100, t1, "ok"}}
				at = at.Add(30 * time.Second)
				procs, _, err := sampleT3Monitor(ctx)
				if err != nil {
					t.Fatalf("mode %s: restart err = %v, want recovered copy", failMode, err)
				}
				if *starts != 2 {
					t.Fatalf("mode %s: starts = %d, want 2 (restarted copy)", failMode, *starts)
				}
				foundAgent := false
				for _, p := range procs {
					if p.PID == 200 && p.Cmd != "" {
						foundAgent = true
					}
				}
				if !foundAgent {
					t.Fatalf("mode %s: restarted copy returned procs %+v without agent 200", failMode, procs)
				}
			})
		}
	})

	t.Run("stop_guard_monitor_closes_copies", func(t *testing.T) {
		at := t1
		all := map[int]Proc{
			100: {PID: 100, PPID: 1, PGID: 100, UID: uid, Stat: "S", Start: t1},
			200: {PID: 200, PPID: 100, PGID: 200, UID: uid, Stat: "S", Start: t1},
			500: {PID: 500, PPID: 1, PGID: 500, UID: uid, Stat: "S", Start: t1},
			600: {PID: 600, PPID: 500, PGID: 600, UID: uid, Stat: "S", Start: t1},
		}
		mons := []t3Mon{{100, t1, "ok"}, {500, t1, "ok"}}
		_, cmds := setupRecovery(t, &all, &mons, &at)

		if _, _, err := sampleT3Monitor(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(*cmds) != 2 {
			t.Fatalf("started %d copies, want 2", len(*cmds))
		}
		for _, c := range *cmds {
			if c.Process == nil || c.ProcessState != nil {
				t.Fatalf("copy %v not running before StopGuardMonitor", c.Process)
			}
			if err := syscall.Kill(c.Process.Pid, 0); err != nil {
				t.Fatalf("copy pid %d not alive before StopGuardMonitor: %v", c.Process.Pid, err)
			}
		}

		StopGuardMonitor()

		for _, c := range *cmds {
			if c.ProcessState == nil {
				t.Errorf("copy pid %d was not closed and waited by StopGuardMonitor", c.Process.Pid)
			}
			if err := syscall.Kill(c.Process.Pid, 0); err == nil {
				t.Errorf("copy pid %d still alive after StopGuardMonitor", c.Process.Pid)
			}
		}
	})
}

// r3 #2 (G): when the monitor fails, the Mac sample comes from `ps`; when it works, `ps` is not run.
func TestGuardMacPSFallback(t *testing.T) {
	psRaw := "25461 25452 25461   501 Ss   Fri Dec 11 11:38:47 2026     100000   0.0 T3 apps/server/dist/bin.mjs\n" +
		"39149 25461 39149   501 Ss   Fri Dec 11 15:21:37 2026     500000   1.0 claude --session-id=sess-1\n"
	for _, monErr := range []error{errNoT3Monitor, nil} {
		psRuns := 0
		l := guardDB(t, nil)
		l.guard = &guardSampler{
			goos:  "darwin",
			uid:   501,
			runPS: func(context.Context) (string, error) { psRuns++; return psRaw, nil },
			sampleMonitor: func(context.Context) ([]Proc, map[int]Proc, error) {
				if monErr != nil {
					return nil, nil, monErr
				}
				p := Proc{PID: 39149, PPID: 25461, PGID: 39149, UID: 501, MemBytes: 7 << 30, Cmd: "claude --session-id=sess-1"}
				s := Proc{PID: 25461, PPID: 1, PGID: 25461, UID: 501, Cmd: "T3 apps/server/dist/bin.mjs"}
				return []Proc{s, p}, map[int]Proc{25461: s, 39149: p}, nil
			},
			runPSEnv: func(context.Context, []int) (string, error) {
				return "39149 claude --session-id=sess-1 T3CODE_THREAD_ID=thread-1\n", nil
			},
			runCwd: func(context.Context, int) string { return "" },
			now:    time.Now,
		}
		loads, err := l.Guard(context.Background(), 16<<30)
		if err != nil || len(loads) != 1 {
			t.Fatalf("monitor err %v: loads = %+v err = %v", monErr, loads, err)
		}
		wantMem, wantPS := uint64(500000*1024), 1
		if monErr == nil {
			wantMem, wantPS = 7<<30, 0
		}
		if loads[0].MemBytes != wantMem || psRuns != wantPS {
			t.Errorf("monitor err %v: MemBytes = %d, ps runs = %d; want %d and %d", monErr, loads[0].MemBytes, psRuns, wantMem, wantPS)
		}
	}
}

// r3 #4: a target alone in its process group gets a pid signal, so the confirm's pid sentence is what happens.
func TestGuardOneMemberGroupIsPid(t *testing.T) {
	procs := map[int]Proc{
		200: {PID: 200, PPID: 50, PGID: 200, UID: 501, Cmd: "claude"},
		300: {PID: 300, PPID: 200, PGID: 300, UID: 501, Cmd: "node runaway.js"},
		400: {PID: 400, PPID: 200, PGID: 400, UID: 501, Cmd: "make"},
		401: {PID: 401, PPID: 400, PGID: 400, UID: 501, Cmd: "cc"},
	}
	if kind, id, n := groupDecision(procs, 200, 300, map[int]bool{200: true}, 1, 501, nil); kind != "pid" || id != 300 || n != 1 {
		t.Errorf("alone in group 300: %s %d (%d), want pid 300", kind, id, n)
	}
	if kind, id, n := groupDecision(procs, 200, 400, map[int]bool{200: true}, 1, 501, nil); kind != "group" || id != 400 || n != 2 {
		t.Errorf("group 400 of 2: %s %d (%d), want group 400 (2)", kind, id, n)
	}
}

func TestGuardT3Monitor(t *testing.T) {
	fake := func(mode string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestGuardFakeMonitorHelper$")
		cmd.Env = append(os.Environ(), "T3C_FAKE_MONITOR="+mode)
		return cmd
	}
	ctx := context.Background()
	all := map[int]Proc{
		100: {PID: 100, PPID: 1, PGID: 100, UID: 501, Stat: "S"},
		200: {PID: 200, PPID: 100, PGID: 200, UID: 501, Stat: "S"},
		201: {PID: 201, PPID: 200, PGID: 200, UID: 501, Stat: "Z"},
		202: {PID: 202, PPID: 200, PGID: 200, UID: 501, Stat: "S"},
	}
	m, err := startT3Monitor(fake("ok"), 100, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		snap, err := m.sample(ctx)
		if err != nil {
			t.Fatalf("sample %d: %v", i, err)
		}
		procs := mergeMonitor(snap, all)
		if len(procs) != 2 || procs[1].PID != 200 || procs[1].PGID != 200 || procs[1].MemBytes != 5000 || procs[1].CPU != 2 || procs[1].Cmd != "claude --session-id=s" {
			t.Fatalf("sample %d: procs = %+v, want T3 and claude 200 with sysctl pgid and monitor memory; zombie and reused pid dropped", i, procs)
		}
		// The group and watchdog checks read commands from the full table.
		if all[200].Cmd != "claude --session-id=s" || all[202].Cmd != "" {
			t.Fatalf("sample %d: all[200] = %+v all[202] = %+v, want the monitor's command on 200 only", i, all[200], all[202])
		}
	}
	m.close()

	if m, err := startT3Monitor(fake("v4"), 100, time.Time{}); err == nil {
		m.close()
		t.Fatal("a monitor speaking protocol 4 was accepted")
	}
	m, err = startT3Monitor(fake("die"), 100, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()
	if _, err := m.sample(ctx); err == nil {
		t.Fatal("a monitor that exited still gave a sample")
	}
}

// The Mac's monitor sees only T3's tree; the group decision reads every process from the sysctl table,
// so a group member outside that tree still turns the group signal into a pid signal, as Stop does.
func TestGuardMonitorGroupOutsideTree(t *testing.T) {
	st := time.Date(2026, 12, 11, 15, 0, 0, 0, time.Local)
	procs := []Proc{
		{PID: 25461, PPID: 25452, PGID: 25461, UID: 501, Start: st, MemBytes: 100 << 20, Cmd: "T3 apps/server/dist/bin.mjs"},
		{PID: 39149, PPID: 25461, PGID: 39149, UID: 501, Start: st, MemBytes: 500 << 20, Cmd: "claude --session-id=sess-1"},
		{PID: 39200, PPID: 39149, PGID: 39200, UID: 501, Start: st, MemBytes: 3 << 30, Cmd: "node runaway.js"},
		{PID: 39201, PPID: 39200, PGID: 39200, UID: 501, Start: st, MemBytes: 1 << 20, Cmd: "node worker.js"}, // a group of 2
	}
	all := map[int]Proc{}
	for _, p := range procs {
		all[p.PID] = p
	}
	for _, outside := range []bool{false, true} {
		if outside {
			all[39300] = Proc{PID: 39300, PPID: 77, PGID: 39200, UID: 501, Start: st}
		}
		l := guardDB(t, nil)
		l.guard = &guardSampler{
			goos:    "darwin",
			uid:     501,
			readMac: func(context.Context) ([]Proc, map[int]Proc, error) { return procs, all, nil },
			runPSEnv: func(context.Context, []int) (string, error) {
				return "39149 claude --session-id=sess-1 T3CODE_THREAD_ID=thread-1\n", nil
			},
			runFootprint: func(context.Context, int) (string, error) { return "", errors.New("skip") },
			runCwd:       func(context.Context, int) string { return "" },
			now:          time.Now,
		}
		loads, err := l.Guard(context.Background(), 4<<30)
		if err != nil || len(loads) != 1 || loads[0].Top.PID != 39200 {
			t.Fatalf("outside=%v: loads = %+v err = %v", outside, loads, err)
		}
		if want := map[bool]int{false: 39200, true: 0}[outside]; loads[0].GroupID != want {
			t.Errorf("outside=%v: GroupID = %d, want %d", outside, loads[0].GroupID, want)
		}
	}
}

// Code check S2 r2 #1: devbox runs a fresh `tec-h data` per poll, so the rate limit must hold across processes.
func TestGuardErrorLogRateLimitedAcrossProcesses(t *testing.T) {
	if os.Getenv("T3C_GUARD_LOG_HELPER") == "1" {
		LogGuardError(errors.New("cgroup: permission denied"))
		return
	}
	dir := t.TempDir()
	for range 2 {
		cmd := exec.Command(os.Args[0], "-test.run=^TestGuardErrorLogRateLimitedAcrossProcesses$")
		cmd.Env = append(os.Environ(), "T3C_GUARD_LOG_HELPER=1", "XDG_STATE_HOME="+dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("helper: %v\n%s", err, out)
		}
	}
	got, _ := os.ReadFile(filepath.Join(dir, "tec-h", "guard.log"))
	if n := strings.Count(string(got), "\n"); n != 1 {
		t.Fatalf("two processes logged %d lines, want 1:\n%s", n, got)
	}
}

// Code check S2 r2 #4 (mutants N3, N11): the watchdog needs both spike markers, and is never a valid group member.
func TestGuardWatchdogMarkers(t *testing.T) {
	for cmd, want := range map[string]bool{
		"/bin/sh -c trap '' TERM; read -r _ <&3; kill -TERM 0; sleep 5; kill -KILL 0": true,
		"/bin/sh -c trap '' TERM; sleep 600":                                          false,
		"/bin/sh -c sleep 5; kill -TERM 0":                                            false,
	} {
		if got := isT3Watchdog(cmd); got != want {
			t.Errorf("isT3Watchdog(%q) = %v, want %v", cmd, got, want)
		}
	}
	// 300 is the agent's child in its own group (not the agent's), running the watchdog's command.
	procs := map[int]Proc{
		200: {PID: 200, PPID: 50, PGID: 200, UID: 1000, Cmd: "claude"},
		300: {PID: 300, PPID: 200, PGID: 300, UID: 1000, Cmd: "/bin/sh -c trap '' TERM; read -r _ <&3; kill -TERM 0; sleep 5; kill -KILL 0"},
		301: {PID: 301, PPID: 300, PGID: 300, UID: 1000, Cmd: "node runaway.js"},
	}
	agAnc := ancestors(procs, 200)
	if groupMemberValid(procs, 300, 200, map[int]bool{200: true}, nil, agAnc, 1000, nil) {
		t.Error("watchdog 300 counted as a valid group member")
	}
	if !groupMemberValid(procs, 301, 200, map[int]bool{200: true}, nil, agAnc, 1000, nil) {
		t.Error("runaway 301 not a valid group member")
	}
}

// ---- 2.2b leaderless orphans (Mac) ----

// fx is one process of a 2.2b fixture table, served through `ps` and `ps -E` (the fallback path) or through
// readMac and the kern.procargs2 reader (the sysctl path).
type fx struct {
	pid, ppid, pgid, uid int
	stat                 string // "" is "S"
	rss                  uint64 // KiB
	cmd, env             string // env "" is no readable environment (an Apple program)
	start                time.Time
}

var fxT0 = time.Date(2026, 12, 12, 9, 0, 0, 0, time.Local)

func (f fx) proc() Proc {
	if f.stat == "" {
		f.stat = "S"
	}
	if f.start.IsZero() {
		f.start = fxT0
	}
	return Proc{PID: f.pid, PPID: f.ppid, PGID: f.pgid, UID: f.uid, Stat: f.stat, Start: f.start,
		MemBytes: f.rss * 1024, Cmd: f.cmd, Comm: strings.Fields(f.cmd)[0]}
}

func fxPS(rows []fx) string {
	var b strings.Builder
	for _, f := range rows {
		p := f.proc()
		fmt.Fprintf(&b, "%d %d %d %d %s %s %d 0.0 %s\n", p.PID, p.PPID, p.PGID, p.UID, p.Stat, p.Start.Format(time.ANSIC), f.rss, f.cmd)
	}
	return b.String()
}

// fxPSEnv answers `ps -E -o pid=,command=` for the asked pids and records each call's pids.
func fxPSEnv(rows []fx, calls *[][]int) func(context.Context, []int) (string, error) {
	return func(_ context.Context, pids []int) (string, error) {
		*calls = append(*calls, slices.Clone(pids))
		var b strings.Builder
		for _, pid := range pids {
			for _, f := range rows {
				if f.pid == pid {
					fmt.Fprintf(&b, "%d %s %s\n", pid, f.cmd, f.env)
				}
			}
		}
		return b.String(), nil
	}
}

// fxArgs stands in for procArgs (kern.procargs2) and counts reads per pid.
func fxArgs(rows *[]fx, reads map[int]int) func(int) (string, string, []string) {
	return func(pid int) (string, string, []string) {
		reads[pid]++
		for _, f := range *rows {
			if f.pid == pid {
				return "/x/" + strings.Fields(f.cmd)[0], f.cmd, strings.Fields(f.env)
			}
		}
		return "", "", nil
	}
}

// resetGuardEnv empties guardEnv and points the kern.procargs2 reader at read until the test ends.
func resetGuardEnv(t *testing.T, read func(int) (string, string, []string)) {
	t.Helper()
	guardMon.Lock()
	old := readProcArgs
	guardMon.env, readProcArgs = nil, read
	guardMon.Unlock()
	t.Cleanup(func() {
		guardMon.Lock()
		guardMon.env, readProcArgs = nil, old
		guardMon.Unlock()
	})
}

// fxGuard runs one Guard tick over rows, through `ps` (viaPS) or the sysctl path, and returns MemBytes and Top by thread.
func fxGuard(t *testing.T, g *guardSampler, rows *[]fx, viaPS bool, envCalls *[][]int) map[string]ChatLoad {
	t.Helper()
	g.goos = "darwin"
	g.runPSEnv = fxPSEnv(*rows, envCalls)
	g.runFootprint = func(context.Context, int) (string, error) { return "", errors.New("skip") }
	g.runCwd = func(context.Context, int) string { return "" }
	g.now = func() time.Time { return fxT0 }
	if viaPS {
		g.runPS = func(context.Context) (string, error) { return fxPS(*rows), nil }
	} else {
		g.readMac = func(context.Context) ([]Proc, map[int]Proc, error) {
			var procs []Proc
			all := map[int]Proc{}
			for _, f := range *rows {
				p := f.proc()
				all[p.PID] = p
				if p.Stat != "Z" {
					procs = append(procs, p)
				}
			}
			return procs, all, nil
		}
	}
	l := guardDB(t, nil)
	l.guard = g
	g.lastAt = time.Time{} // each call is a new UI tick, not a second entry's call in the same tick
	loads, err := l.Guard(context.Background(), 100<<30)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]ChatLoad{}
	for _, cl := range loads {
		out[cl.ThreadID] = cl
	}
	return out
}

// fxBase is T3's server and two chats: agent 200 (thread-A, 2000 KiB) and agent 210 (thread-B, 4000 KiB).
func fxBase(uid int) []fx {
	return []fx{
		{pid: 100, ppid: 1, pgid: 100, uid: uid, rss: 1000, cmd: "T3 apps/server/dist/bin.mjs"},
		{pid: 200, ppid: 100, pgid: 200, uid: uid, rss: 2000, cmd: "claude --session-id=a", env: "T3CODE_THREAD_ID=thread-A"},
		{pid: 210, ppid: 100, pgid: 210, uid: uid, rss: 4000, cmd: "claude --session-id=b", env: "T3CODE_THREAD_ID=thread-B"},
	}
}

// 2.2b.a, `ps` and sysctl paths: an orphan whose group leader is gone, and one that leads its own group (setsid,
// Q-G3 A), each carrying chat A's id, count in chat A; the bigger one is A's Top.
func TestGuardLeaderlessOrphan(t *testing.T) {
	const uid = 501
	for _, viaPS := range []bool{true, false} {
		t.Run(map[bool]string{true: "ps", false: "sysctl"}[viaPS], func(t *testing.T) {
			rows := append(fxBase(uid),
				fx{pid: 300, ppid: 1, pgid: 299, uid: uid, rss: 50000, cmd: "node hog.js", env: "PATH=/bin T3CODE_THREAD_ID=thread-A"},
				fx{pid: 310, ppid: 1, pgid: 310, uid: uid, rss: 700, cmd: "python3 daemon.py", env: "T3CODE_THREAD_ID=thread-A HOME=/x"},
			)
			resetGuardEnv(t, fxArgs(&rows, map[int]int{}))
			var calls [][]int
			got := fxGuard(t, &guardSampler{uid: uid}, &rows, viaPS, &calls)
			if a := got["thread-A"]; a.MemBytes != (2000+50000+700)*1024 || a.Top.PID != 300 {
				t.Fatalf("thread-A = %d KiB, Top %d; want 52700 KiB (agent + both orphans), Top 300", a.MemBytes/1024, a.Top.PID)
			}
			if b := got["thread-B"]; b.MemBytes != 4000*1024 {
				t.Fatalf("thread-B = %d KiB, want 4000", b.MemBytes/1024)
			}
		})
	}
}

// 2.2b.a wrapper (r12, r14): a hidden-env `sh` orphan whose descendants carry chat A's id counts with its whole
// subtree in A; with carriers of A and B, each carrier's subtree counts in its own chat and the `sh` in neither.
// The proven wrapper of a carrier Top is offered with it (ChatLoad.Wrapper); an id-less sibling withholds it.
func TestGuardLeaderlessWrapper(t *testing.T) {
	const uid = 501
	idA, idB := "T3CODE_THREAD_ID=thread-A", "T3CODE_THREAD_ID=thread-B"
	for _, viaPS := range []bool{true, false} {
		path := map[bool]string{true: "ps/", false: "sysctl/"}[viaPS]
		t.Run(path+"one_chat_proven", func(t *testing.T) {
			rows := append(fxBase(uid),
				fx{pid: 400, ppid: 1, pgid: 399, uid: uid, rss: 1500, cmd: "/bin/sh ./run.sh"},
				fx{pid: 401, ppid: 400, pgid: 399, uid: uid, rss: 900000, cmd: "node server.js", env: idA},
				fx{pid: 402, ppid: 401, pgid: 399, uid: uid, rss: 100, cmd: "node worker.js", env: idA},
			)
			resetGuardEnv(t, fxArgs(&rows, map[int]int{}))
			var calls [][]int
			got := fxGuard(t, &guardSampler{uid: uid}, &rows, viaPS, &calls)
			a := got["thread-A"]
			if a.MemBytes/1024 != 2000+1500+900000+100 || a.Top.PID != 401 || a.Wrapper.PID != 400 || a.Wrapper.Cmd == "" {
				t.Fatalf("thread-A = %d KiB, Top %d, Wrapper %+v; want 904600 KiB, Top 401, Wrapper 400", a.MemBytes/1024, a.Top.PID, a.Wrapper)
			}
		})
		t.Run(path+"one_chat_unproven", func(t *testing.T) {
			rows := append(fxBase(uid),
				fx{pid: 420, ppid: 1, pgid: 419, uid: uid, rss: 1500, cmd: "/bin/sh ./run.sh"},
				fx{pid: 421, ppid: 420, pgid: 419, uid: uid, rss: 900000, cmd: "node server.js", env: idA},
				fx{pid: 422, ppid: 420, pgid: 419, uid: uid, rss: 100, cmd: "node other.js", env: "PATH=/bin"},
			)
			resetGuardEnv(t, fxArgs(&rows, map[int]int{}))
			var calls [][]int
			got := fxGuard(t, &guardSampler{uid: uid}, &rows, viaPS, &calls)
			a := got["thread-A"]
			if a.MemBytes/1024 != 2000+1500+900000+100 || a.Top.PID != 421 || a.Wrapper.PID != 0 {
				t.Fatalf("thread-A = %d KiB, Top %d, Wrapper %d; want 904600 KiB, Top 421, no wrapper", a.MemBytes/1024, a.Top.PID, a.Wrapper.PID)
			}
		})
		// code-check-2.2b-r4 #7: the walk under a hidden wrapper never passes through T3's processes.
		t.Run(path+"t3_server_under_wrapper", func(t *testing.T) {
			rows := append(fxBase(uid),
				fx{pid: 430, ppid: 1, pgid: 429, uid: uid, rss: 1, cmd: "/bin/sh ./dev.sh"},
				fx{pid: 431, ppid: 430, pgid: 429, uid: uid, rss: 50000, cmd: "node /x/apps/server/dist/bin.mjs", env: idA},
				fx{pid: 432, ppid: 431, pgid: 429, uid: uid, rss: 300, cmd: "node under-t3.js", env: idA},
				fx{pid: 433, ppid: 430, pgid: 429, uid: uid, rss: 10, cmd: "node x.js", env: idA},
			)
			resetGuardEnv(t, fxArgs(&rows, map[int]int{}))
			var calls [][]int
			got := fxGuard(t, &guardSampler{uid: uid}, &rows, viaPS, &calls)
			if a := got["thread-A"].MemBytes / 1024; a != 2000+1+10 {
				t.Fatalf("thread-A = %d KiB, want 2011 (the wrapper and its carrier; not T3's server or what runs under it)", a)
			}
		})
		t.Run(path+"two_chats", func(t *testing.T) {
			rows := append(fxBase(uid),
				fx{pid: 410, ppid: 1, pgid: 409, uid: uid, rss: 1500, cmd: "/bin/sh ./both.sh"},
				fx{pid: 411, ppid: 410, pgid: 409, uid: uid, rss: 10, cmd: "node a.js", env: idA},
				fx{pid: 413, ppid: 411, pgid: 409, uid: uid, rss: 1, cmd: "node a-child.js"},
				fx{pid: 412, ppid: 410, pgid: 409, uid: uid, rss: 20, cmd: "node b.js", env: idB},
			)
			resetGuardEnv(t, fxArgs(&rows, map[int]int{}))
			var calls [][]int
			got := fxGuard(t, &guardSampler{uid: uid}, &rows, viaPS, &calls)
			if a, b := got["thread-A"].MemBytes/1024, got["thread-B"].MemBytes/1024; a != 2011 || b != 4020 {
				t.Fatalf("thread-A = %d KiB, thread-B = %d KiB; want 2011 and 4020 (the sh in neither)", a, b)
			}
		})
	}
}

// code-check-2.2b-r4 #8: the stop path's `ps` re-read fills Comm (argv's first word), which the tmux refusal reads.
func TestGuardParsePSStopComm(t *testing.T) {
	text := "  500     1   500   501 Ss   Fri Dec 11 15:22:00 2026 tmux new -d -s mutants\n" +
		"  510     1   510   501 Ss   Fri Dec 11 15:22:00 2026 /opt/homebrew/bin/tmux -L chat new -d\n" +
		"  520   500   520   501 Ss   Fri Dec 11 15:22:01 2026 -zsh\n"
	want := map[int]struct {
		comm string
		tmux bool
	}{500: {"tmux", true}, 510: {"/opt/homebrew/bin/tmux", true}, 520: {"-zsh", false}}
	got := parsePSStop(text)
	if len(got) != 3 {
		t.Fatalf("parsed %+v, want 3 rows", got)
	}
	for _, p := range got {
		if w := want[p.PID]; p.Comm != w.comm || isTmux(p) != w.tmux {
			t.Errorf("pid %d: Comm %q tmux %v, want %q %v", p.PID, p.Comm, isTmux(p), w.comm, w.tmux)
		}
	}
}

// DESIGN-guard.md line 5 and refusals at K: Guard says how Top belongs to the chat (ChatLoad.Via), so the confirm
// never claims "under claude" for a process left behind, and K refuses hidden wrappers, non-carriers and tmux.
func TestGuardTopVia(t *testing.T) {
	const uid = 501
	idA := "T3CODE_THREAD_ID=thread-A"
	for name, tc := range map[string]struct {
		rows []fx
		want TopVia
	}{
		"descendant": {[]fx{{pid: 300, ppid: 200, pgid: 300, uid: uid, rss: 9000, cmd: "node x.js"}}, TopVia{}},
		"orphan":     {[]fx{{pid: 300, ppid: 1, pgid: 299, uid: uid, rss: 9000, cmd: "node x.js", env: idA}}, TopVia{Kind: "orphan"}},
		"orphan22": {[]fx{
			{pid: 220, ppid: 200, pgid: 220, uid: uid, rss: 1, cmd: "sh -c x"},
			{pid: 221, ppid: 1, pgid: 220, uid: uid, rss: 9000, cmd: "node x.js"},
		}, TopVia{Kind: "orphan22"}},
		"child": {[]fx{
			{pid: 300, ppid: 1, pgid: 299, uid: uid, rss: 1, cmd: "npm run dev", env: idA},
			{pid: 301, ppid: 300, pgid: 299, uid: uid, rss: 9000, cmd: "node server.js"},
		}, TopVia{Kind: "child", PID: 300, Name: "npm"}},
		"pair": {[]fx{
			{pid: 400, ppid: 1, pgid: 399, uid: uid, rss: 1, cmd: "/bin/sh ./loop.sh"},
			{pid: 401, ppid: 400, pgid: 399, uid: uid, rss: 9000, cmd: "node x.js", env: idA},
		}, TopVia{Kind: "pair", PID: 400, Name: "sh"}},
		"wrapper": {[]fx{
			{pid: 400, ppid: 1, pgid: 399, uid: uid, rss: 9000, cmd: "/bin/sh ./loop.sh"},
			{pid: 401, ppid: 400, pgid: 399, uid: uid, rss: 1, cmd: "node x.js", env: idA},
		}, TopVia{Kind: "wrapper"}},
		"unproven": {[]fx{
			{pid: 400, ppid: 1, pgid: 399, uid: uid, rss: 1, cmd: "/bin/sh ./run.sh"},
			{pid: 401, ppid: 400, pgid: 399, uid: uid, rss: 9000, cmd: "node x.js", env: idA},
			{pid: 402, ppid: 400, pgid: 399, uid: uid, rss: 1, cmd: "node y.js", env: "PATH=/bin"},
		}, TopVia{Kind: "unproven", PID: 400, Name: "sh"}},
		"hidden": {[]fx{
			{pid: 400, ppid: 1, pgid: 399, uid: uid, rss: 9000, cmd: "/bin/bash ./run.sh"},
			{pid: 401, ppid: 400, pgid: 399, uid: uid, rss: 1, cmd: "node x.js", env: idA},
			{pid: 402, ppid: 400, pgid: 399, uid: uid, rss: 1, cmd: "/bin/sh -c y"},
		}, TopVia{Kind: "hidden"}},
		"noncarrier": {[]fx{
			{pid: 400, ppid: 1, pgid: 399, uid: uid, rss: 1, cmd: "/bin/sh ./run.sh"},
			{pid: 401, ppid: 400, pgid: 399, uid: uid, rss: 1, cmd: "node x.js", env: idA},
			{pid: 402, ppid: 400, pgid: 399, uid: uid, rss: 9000, cmd: "node y.js", env: "PATH=/bin"},
		}, TopVia{Kind: "noncarrier", PID: 400, Name: "sh"}},
		"tmux_server": {[]fx{{pid: 500, ppid: 1, pgid: 500, uid: uid, rss: 9000, cmd: "tmux new -d", env: idA}}, TopVia{Kind: "tmux_server", PID: 500}},
		"tmux_pane": {[]fx{
			{pid: 500, ppid: 1, pgid: 500, uid: uid, rss: 1, cmd: "tmux new -d", env: idA},
			{pid: 501, ppid: 500, pgid: 501, uid: uid, rss: 9000, cmd: "-zsh", env: idA},
		}, TopVia{Kind: "tmux_pane", PID: 500}},
		"tmux_pane_prog": {[]fx{
			{pid: 500, ppid: 1, pgid: 500, uid: uid, rss: 1, cmd: "tmux new -d", env: idA},
			{pid: 501, ppid: 500, pgid: 501, uid: uid, rss: 1, cmd: "-zsh", env: idA},
			{pid: 502, ppid: 501, pgid: 502, uid: uid, rss: 9000, cmd: "node x.js", env: idA},
		}, TopVia{Kind: "tmux_pane_prog", PID: 500}},
	} {
		t.Run(name, func(t *testing.T) {
			rows := append(fxBase(uid), tc.rows...)
			resetGuardEnv(t, fxArgs(&rows, map[int]int{}))
			var calls [][]int
			a := fxGuard(t, &guardSampler{uid: uid}, &rows, false, &calls)["thread-A"]
			if a.Via != tc.want || a.Top.MemBytes != 9000*1024 {
				t.Fatalf("Top %d Via %+v, want the 9000 KiB process with Via %+v", a.Top.PID, a.Via, tc.want)
			}
		})
	}
}

// 2.2b.a, monitor path: id-carrying candidates and their descendants go to the lowest root's copy only; the other
// copy keeps only its own 2.2 orphans; Guard then counts the carriers in their chat.
func TestGuardLeaderlessMonitor(t *testing.T) {
	uid := os.Getuid()
	at := fxT0
	old := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = old })
	cfgDir := t.TempDir()
	t.Setenv("T3C_FAKE_MONITOR_LOG", cfgDir)
	rows := []fx{
		{pid: 100, ppid: 1, pgid: 100, uid: uid, cmd: "T3 apps/server/dist/bin.mjs"},
		{pid: 200, ppid: 100, pgid: 200, uid: uid, cmd: "claude --session-id=s"},
		{pid: 500, ppid: 1, pgid: 500, uid: uid, cmd: "T3 apps/server/dist/bin.mjs"},
		{pid: 600, ppid: 500, pgid: 600, uid: uid, cmd: "claude --session-id=s"},
		{pid: 610, ppid: 600, pgid: 610, uid: uid, cmd: "sh"},
		{pid: 611, ppid: 1, pgid: 610, uid: uid, cmd: "node a.js"},                                            // 2.2 orphan of root 500
		{pid: 700, ppid: 1, pgid: 699, uid: uid, cmd: "node hog.js", env: "T3CODE_THREAD_ID=thread-A"},        // leader gone
		{pid: 701, ppid: 700, pgid: 699, uid: uid, cmd: "node child.js", env: "T3CODE_THREAD_ID=thread-A"},    // its child
		{pid: 710, ppid: 1, pgid: 710, uid: uid, cmd: "python3 d.py", env: "T3CODE_THREAD_ID=thread-A"},       // setsid
		{pid: 720, ppid: 1, pgid: 720, uid: uid, cmd: "node other.js", env: "PATH=/bin"},                      // no id
		{pid: 730, ppid: 1, pgid: 730, uid: uid + 1, cmd: "node theirs.js", env: "T3CODE_THREAD_ID=thread-A"}, // other uid
		{pid: 740, ppid: 1, pgid: 739, uid: uid, cmd: "/bin/sh run.sh"},                                       // hidden-env wrapper
		{pid: 741, ppid: 740, pgid: 739, uid: uid, cmd: "node w.js", env: "T3CODE_THREAD_ID=thread-A"},        // its carrier
		{pid: 742, ppid: 741, pgid: 739, uid: uid, cmd: "node w2.js"},                                         // and below
		{pid: 750, ppid: 1, pgid: 749, uid: uid, cmd: "/bin/sh idle.sh"},                                      // hidden, no carrier
		{pid: 751, ppid: 750, pgid: 749, uid: uid, cmd: "node idle.js", env: "PATH=/bin"},
	}
	all := map[int]Proc{}
	for _, f := range rows {
		all[f.pid] = f.proc()
	}
	mons := []t3Mon{{500, fxT0, "fake"}, {100, fxT0, "fake"}}
	mode := "ok"
	monitorSeams(t, &all, &mons, &mode)
	resetGuardEnv(t, fxArgs(&rows, map[int]int{}))

	l := guardDB(t, nil)
	l.guard = &guardSampler{
		goos:          "darwin",
		uid:           uid,
		sampleMonitor: sampleT3Monitor,
		runPS:         func(context.Context) (string, error) { t.Fatal("ps ran while the monitor works"); return "", nil },
		runPSEnv: func(context.Context, []int) (string, error) {
			return "200 claude --session-id=s T3CODE_THREAD_ID=thread-A\n600 claude --session-id=s T3CODE_THREAD_ID=thread-B\n", nil
		},
		runCwd: func(context.Context, int) string { return "" },
		now:    func() time.Time { return at },
	}
	loads, err := l.Guard(context.Background(), 100<<30)
	if err != nil {
		t.Fatal(err)
	}
	for root, want := range map[int][]string{100: {"[]", "[700,701,710,740,741,742]"}, 500: {"[]", "[611]"}} {
		b, err := os.ReadFile(filepath.Join(cfgDir, fmt.Sprintf("%d.log", root)))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Split(strings.TrimSpace(string(b)), "\n"); !slices.Equal(got, want) {
			t.Errorf("root %d externalProcesses = %v, want %v", root, got, want)
		}
	}
	var a ChatLoad
	for _, cl := range loads {
		if cl.ThreadID == "thread-A" {
			a = cl
		}
	}
	// The fake copy reports 5000 for the agent and 3000 for each external pid (701 is dropped: it reports ppid 1).
	if a.MemBytes != 5000+3000+3000 || (a.Top.PID != 700 && a.Top.PID != 710) {
		t.Fatalf("thread-A = %d bytes, Top %d; want 11000 (agent, 700 and 710), Top 700 or 710", a.MemBytes, a.Top.PID)
	}
}

// 2.2b.b: what is never counted, through both paths. Each case adds rows to fxBase; neither chat changes.
func TestGuardLeaderlessRefused(t *testing.T) {
	const uid = 501
	me := os.Getpid()
	idA := "T3CODE_THREAD_ID=thread-A"
	cases := []struct {
		name         string
		rows         []fx
		wantA, wantB uint64 // KiB
	}{
		{"no_id", []fx{{pid: 300, ppid: 1, pgid: 299, uid: uid, rss: 9, cmd: "node x.js", env: "PATH=/bin"}}, 2000, 4000},
		{"no_id_setsid", []fx{{pid: 300, ppid: 1, pgid: 300, uid: uid, rss: 9, cmd: "node x.js", env: "PATH=/bin"}}, 2000, 4000},
		{"empty_id", []fx{{pid: 300, ppid: 1, pgid: 299, uid: uid, rss: 9, cmd: "node x.js", env: "T3CODE_THREAD_ID="}}, 2000, 4000},
		{"no_readable_env", []fx{{pid: 300, ppid: 1, pgid: 299, uid: uid, rss: 9, cmd: "/bin/sleep 60"}}, 2000, 4000},
		{"id_only_in_argv", []fx{{pid: 300, ppid: 1, pgid: 299, uid: uid, rss: 9, cmd: "node x.js " + idA, env: "PATH=/bin"}}, 2000, 4000},
		{"no_live_chat", []fx{{pid: 300, ppid: 1, pgid: 299, uid: uid, rss: 9, cmd: "node x.js", env: "T3CODE_THREAD_ID=thread-gone"}}, 2000, 4000},
		{"codex_thread", []fx{{pid: 300, ppid: 1, pgid: 299, uid: uid, rss: 9, cmd: "node x.js", env: "T3CODE_THREAD_ID=codex-thread-9"}}, 2000, 4000},
		{"other_uid", []fx{{pid: 300, ppid: 1, pgid: 299, uid: uid + 1, rss: 9, cmd: "node x.js", env: idA}}, 2000, 4000},
		{"zombie", []fx{{pid: 300, ppid: 1, pgid: 299, uid: uid, stat: "Z", rss: 9, cmd: "node x.js", env: idA}}, 2000, 4000},
		{"t3c_itself", []fx{{pid: me, ppid: 1, pgid: me, uid: uid, rss: 9, cmd: "tec-h", env: idA}}, 2000, 4000},
		{"t3c_ancestor", []fx{
			{pid: 900, ppid: 1, pgid: 900, uid: uid, rss: 9, cmd: "zsh -l", env: idA},
			{pid: me, ppid: 900, pgid: me, uid: uid, rss: 9, cmd: "tec-h", env: idA},
		}, 2000, 4000},
		{"t3_server", []fx{{pid: 300, ppid: 1, pgid: 300, uid: uid, rss: 9, cmd: "node t3-server --port 1", env: idA}}, 2000, 4000},
		{"t3_helper", []fx{{pid: 300, ppid: 1, pgid: 300, uid: uid, rss: 9, cmd: "/A/T3 Code Helper.app/Contents/MacOS/T3 Code Helper", env: idA}}, 2000, 4000},
		{"t3_app", []fx{{pid: 300, ppid: 1, pgid: 300, uid: uid, rss: 9, cmd: "/A/T3 Code.app/Contents/MacOS/T3 Code", env: idA}}, 2000, 4000},
		{"t3_watchdog", []fx{{pid: 300, ppid: 1, pgid: 299, uid: uid, rss: 9, cmd: "/bin/sh -c trap '' TERM; read -r _ <&3; kill -TERM 0", env: idA}}, 2000, 4000},
		{"pid_1", []fx{{pid: 1, ppid: 0, pgid: 1, uid: uid, rss: 9, cmd: "/sbin/launchd", env: idA}}, 2000, 4000},
		// Hidden-env wrappers (r12; env "" is no readable environment).
		{"wrapper_children_no_id", []fx{
			{pid: 400, ppid: 1, pgid: 399, uid: uid, rss: 9, cmd: "/bin/sh run.sh"},
			{pid: 401, ppid: 400, pgid: 399, uid: uid, rss: 9, cmd: "node x.js", env: "PATH=/bin"},
		}, 2000, 4000},
		{"wrapper_children_dead_or_codex_id", []fx{
			{pid: 400, ppid: 1, pgid: 399, uid: uid, rss: 9, cmd: "/bin/sh run.sh"},
			{pid: 401, ppid: 400, pgid: 399, uid: uid, rss: 9, cmd: "node x.js", env: "T3CODE_THREAD_ID=thread-gone"},
			{pid: 402, ppid: 400, pgid: 399, uid: uid, rss: 9, cmd: "node y.js", env: "T3CODE_THREAD_ID=codex-thread-9"},
		}, 2000, 4000},
		{"wrapper_is_t3_app", []fx{
			{pid: 600, ppid: 1, pgid: 600, uid: uid, rss: 9, cmd: "/A/T3 Code.app/Contents/MacOS/T3 Code"},
			{pid: 601, ppid: 600, pgid: 600, uid: uid, rss: 9, cmd: "node x.js", env: idA},
		}, 2000, 4000},
		{"wrapper_is_t3c_ancestor", []fx{
			{pid: 900, ppid: 1, pgid: 900, uid: uid, rss: 9, cmd: "/A/Terminal.app/Contents/MacOS/Terminal"},
			{pid: me, ppid: 900, pgid: me, uid: uid, rss: 9, cmd: "tec-h"},
			{pid: 901, ppid: 900, pgid: 901, uid: uid, rss: 9, cmd: "node x.js", env: idA},
		}, 2000, 4000},
		{"names_B", []fx{{pid: 300, ppid: 1, pgid: 299, uid: uid, rss: 9, cmd: "node x.js", env: "T3CODE_THREAD_ID=thread-B"}}, 2000, 4009},
		{"agent_A_child_names_B", []fx{{pid: 300, ppid: 200, pgid: 300, uid: uid, rss: 9, cmd: "node x.js", env: "T3CODE_THREAD_ID=thread-B"}}, 2009, 4000},
		// A 2.2 orphan (its group leader lives under agent A) counts once, in A, whatever id it carries.
		{"orphan_2.2_names_A", []fx{
			{pid: 220, ppid: 200, pgid: 220, uid: uid, rss: 20, cmd: "sh -c x"},
			{pid: 221, ppid: 1, pgid: 220, uid: uid, rss: 9, cmd: "node x.js", env: idA},
		}, 2029, 4000},
		{"orphan_2.2_names_B", []fx{
			{pid: 220, ppid: 200, pgid: 220, uid: uid, rss: 20, cmd: "sh -c x"},
			{pid: 221, ppid: 1, pgid: 220, uid: uid, rss: 9, cmd: "node x.js", env: "T3CODE_THREAD_ID=thread-B"},
		}, 2029, 4000},
	}
	for _, viaPS := range []bool{true, false} {
		for _, tc := range cases {
			t.Run(map[bool]string{true: "ps/", false: "sysctl/"}[viaPS]+tc.name, func(t *testing.T) {
				rows := append(fxBase(uid), tc.rows...)
				resetGuardEnv(t, fxArgs(&rows, map[int]int{}))
				var calls [][]int
				got := fxGuard(t, &guardSampler{uid: uid}, &rows, viaPS, &calls)
				if a, b := got["thread-A"].MemBytes/1024, got["thread-B"].MemBytes/1024; a != tc.wantA || b != tc.wantB {
					t.Fatalf("thread-A = %d KiB, thread-B = %d KiB; want %d and %d", a, b, tc.wantA, tc.wantB)
				}
			})
		}
	}

	// A chat's agent with ppid 1 (no T3 server) carries its own id: it counts once, in its own chat.
	t.Run("agent_counted_once", func(t *testing.T) {
		rows := []fx{
			{pid: 200, ppid: 1, pgid: 200, uid: uid, rss: 2000, cmd: "claude --session-id=a", env: idA},
			{pid: 210, ppid: 1, pgid: 210, uid: uid, rss: 4000, cmd: "claude --session-id=b", env: "T3CODE_THREAD_ID=thread-B"},
		}
		resetGuardEnv(t, fxArgs(&rows, map[int]int{}))
		var calls [][]int
		got := fxGuard(t, &guardSampler{uid: uid}, &rows, false, &calls)
		if a, b := got["thread-A"].MemBytes/1024, got["thread-B"].MemBytes/1024; a != 2000 || b != 4000 {
			t.Fatalf("thread-A = %d KiB, thread-B = %d KiB; want 2000 and 4000", a, b)
		}
	})
}

// 2.2b.b: the environment is read only after exactly argc argv strings, so an argument never poses as it.
func TestGuardProcArgsEnv(t *testing.T) {
	raw := func(argc int32, parts ...string) []byte {
		b := []byte{byte(argc), byte(argc >> 8), byte(argc >> 16), byte(argc >> 24)}
		return append(b, strings.Join(parts, "\x00")...)
	}
	exe, args, env := parseProcArgs(raw(3, "/usr/local/bin/node", "", "", "node", "T3CODE_THREAD_ID=thread-A", "x.js",
		"PATH=/bin", "T3CODE_THREAD_ID=thread-B", "", "ptr_munge=", ""))
	if exe != "/usr/local/bin/node" || args != "node T3CODE_THREAD_ID=thread-A x.js" || threadIDOf(env) != "thread-B" {
		t.Fatalf("exe %q args %q env %q, want node's argv and thread-B from the environment", exe, args, env)
	}
	// An Apple program: argv only, no environment.
	_, args, env = parseProcArgs(raw(2, "/bin/sleep", "", "sleep", "T3CODE_THREAD_ID=thread-A", "", ""))
	if args != "sleep T3CODE_THREAD_ID=thread-A" || threadIDOf(env) != "" {
		t.Fatalf("args %q env %q, want no thread id", args, env)
	}
	if _, _, env := parseProcArgs([]byte{1, 0}); env != nil {
		t.Fatalf("short buffer gave env %q", env)
	}
	cmd := "node x.js T3CODE_THREAD_ID=thread-A"
	got, readable := parsePSEnv("300 "+cmd+" PATH=/bin\n301 /bin/sleep 60\n", map[int]string{300: cmd, 301: "/bin/sleep 60"})
	if got[300] != "" {
		t.Fatalf("parsePSEnv read the id from argv: %v", got)
	}
	if !readable[300] || readable[301] {
		t.Fatalf("readable = %v, want 300 (has an environment) and not 301 (argv only, hidden)", readable)
	}
}

// 2.2b.c: a counted orphan's children and grandchildren count in its chat, so do a 2.2 orphan's; another user's
// child does not, and another chat's agent below it stops the walk.
func TestGuardLeaderlessDescendants(t *testing.T) {
	const uid = 501
	for _, viaPS := range []bool{true, false} {
		t.Run(map[bool]string{true: "ps", false: "sysctl"}[viaPS], func(t *testing.T) {
			rows := []fx{ // no T3 server: any claude whose parent is not claude is an agent
				{pid: 200, ppid: 50, pgid: 200, uid: uid, rss: 2000, cmd: "claude --session-id=a", env: "T3CODE_THREAD_ID=thread-A"},
				{pid: 300, ppid: 1, pgid: 299, uid: uid, rss: 100, cmd: "npm run dev", env: "T3CODE_THREAD_ID=thread-A"},
				{pid: 301, ppid: 300, pgid: 299, uid: uid, rss: 10, cmd: "node server.js"},
				{pid: 302, ppid: 301, pgid: 299, uid: uid, rss: 1, cmd: "esbuild"},
				{pid: 303, ppid: 300, pgid: 299, uid: uid + 1, rss: 1000, cmd: "sudo x"},
				{pid: 210, ppid: 300, pgid: 210, uid: uid, rss: 4000, cmd: "claude --session-id=b", env: "T3CODE_THREAD_ID=thread-B"},
				{pid: 211, ppid: 210, pgid: 210, uid: uid, rss: 7, cmd: "go test"},
				{pid: 220, ppid: 200, pgid: 220, uid: uid, rss: 20, cmd: "sh -c x"},
				{pid: 221, ppid: 1, pgid: 220, uid: uid, rss: 200, cmd: "node 2.2-orphan.js"},
				{pid: 222, ppid: 221, pgid: 220, uid: uid, rss: 2, cmd: "node grandchild.js"},
			}
			resetGuardEnv(t, fxArgs(&rows, map[int]int{}))
			var calls [][]int
			got := fxGuard(t, &guardSampler{uid: uid}, &rows, viaPS, &calls)
			if a := got["thread-A"].MemBytes / 1024; a != 2000+100+10+1+20+200+2 {
				t.Errorf("thread-A = %d KiB, want 2333 (agent, its job and 2.2 orphan with child, the 2.2b orphan, child, grandchild)", a)
			}
			if b := got["thread-B"].MemBytes / 1024; b != 4007 {
				t.Errorf("thread-B = %d KiB, want 4007 (its agent and child only)", b)
			}
		})
	}
}

// 2.2b.d: one read per (pid, start, comm); a reused pid and an exec are read again; a gone pid leaves the cache;
// the sysctl path reads every new candidate at once, the `ps` path 64 a tick, newest first.
func TestGuardLeaderlessCache(t *testing.T) {
	const uid = 501
	t.Run("sysctl", func(t *testing.T) {
		rows := fxBase(uid)
		for i := range 419 {
			rows = append(rows, fx{pid: 1000 + i, ppid: 1, pgid: 1000 + i, uid: uid, rss: 1, cmd: "App" + fmt.Sprint(i), env: "HOME=/x"})
		}
		reads := map[int]int{}
		resetGuardEnv(t, fxArgs(&rows, reads))
		g := &guardSampler{uid: uid}
		var calls [][]int
		fxGuard(t, g, &rows, false, &calls)
		if n := len(reads); n < 419 {
			t.Fatalf("first tick read %d processes, want all 419 candidates", n)
		}
		for range 9 {
			fxGuard(t, g, &rows, false, &calls)
		}
		for pid, n := range reads {
			if n != 1 {
				t.Fatalf("pid %d read %d times in 10 ticks, want 1", pid, n)
			}
		}
		rows[3].start = fxT0.Add(time.Hour) // 1000: a reused pid
		rows[4].cmd = "node exec.js"        // 1001: exec'd, new P_comm
		rows = slices.Delete(rows, 5, 6)    // 1002: gone
		fxGuard(t, g, &rows, false, &calls)
		if reads[1000] != 2 || reads[1001] != 2 || reads[1003] != 1 {
			t.Fatalf("reads 1000 %d, 1001 %d, 1003 %d; want 2, 2, 1", reads[1000], reads[1001], reads[1003])
		}
		guardMon.Lock()
		defer guardMon.Unlock()
		for k := range guardMon.env {
			if k.pid == 1002 || (k.pid == 1000 && k.start.Equal(fxT0)) || (k.pid == 1001 && k.comm == "App1") {
				t.Errorf("guardEnv still holds %+v", k)
			}
		}
	})

	t.Run("ps", func(t *testing.T) {
		rows := fxBase(uid)
		for i := range 100 {
			rows = append(rows, fx{pid: 1000 + i, ppid: 1, pgid: 1000 + i, uid: uid, rss: 1, cmd: "app", env: "HOME=/x", start: fxT0.Add(time.Duration(i) * time.Second)})
		}
		resetGuardEnv(t, fxArgs(&rows, map[int]int{}))
		g := &guardSampler{uid: uid}
		var sizes []int
		for range 3 {
			var calls [][]int
			fxGuard(t, g, &rows, true, &calls)
			for _, c := range calls {
				n := 0
				for _, p := range c {
					if p >= 1000 {
						n++
					}
				}
				if n > 0 {
					sizes = append(sizes, n)
					if len(sizes) == 1 && (len(c) != 64 || !slices.Contains(c, 1099)) {
						t.Errorf("first call %v: want 64 pids with the newest candidate 1099", c)
					}
				}
			}
		}
		if !slices.Equal(sizes, []int{64, 36}) {
			t.Fatalf("ps -E calls for candidates = %v, want [64 36] (one call a tick, none once all are read)", sizes)
		}
	})
}

// clearAgentMarkers makes this test run as the user's own tec-h, not inside an agent session.
func clearAgentMarkers(t *testing.T) {
	for _, k := range agentSessionMarkers {
		t.Setenv(k, "")
	}
}

// 2.2b.e (manager DECISION: a counted orphan is signalled by its pid only, never its group): the environment and
// start are re-read before SIGTERM and before SIGKILL; anything else not in the chat's tree is refused.
func TestStopLeaderless(t *testing.T) {
	clearAgentMarkers(t)
	st := time.Date(2026, 12, 12, 9, 0, 0, 0, time.Local)
	const (
		uid      = 501
		server   = 100
		agent    = 200
		watchdog = 201
		setsid   = 300 // leads its own group, carries thread-A
		orphanA  = 310 // leader 309 gone, carries thread-A
		orphanA2 = 311 // same group, carries thread-A
		twin     = 312 // same group, no id
		child    = 320 // child of setsid, carries thread-A
		t3srv    = 330 // a T3 server with ppid 1 carrying thread-A
		npm      = 340 // `npm run dev &`: orphan carrying thread-A
		npmNode  = 341 // its node child, the chat's Top
		spawner  = 350 // orphan carrying thread-A whose child is chat B's agent
		agentB   = 351
		underB   = 352
		// Orphan ancestors carrying thread-A that fail the 2.2b checks, each with a child target (+1).
		anUID  = 360 // another uid
		anT3c  = 370 // an ancestor of tec-h (pid 9999)
		anHelp = 380 // a T3 helper
		anSrv  = 385 // a T3 server
		anApp  = 390 // the T3 app
		anWd   = 395 // T3's watchdog
		// (xiii): a child of the counted setsid orphan whose command is a T3 helper.
		helpKid = 322
		// (xv) hidden-env wrappers (no readable environment) and (xvi) tmux.
		w1      = 400 // `./run.sh &`: its node child and grandchild carry thread-A
		n1      = 401
		n1c     = 402
		w2      = 410 // a carrier and an id-less sibling
		c2a     = 411
		c2b     = 412
		w3      = 420 // a nested hidden-env sh, then a carrier
		s3      = 421
		c3      = 422
		w4      = 430 // no child
		w5      = 440 // P_comm tmux, a carrier child
		c5      = 441
		tmx     = 450 // a tmux server carrying thread-A
		pane    = 451 // a pane's shell (hidden env)
		paneKid = 452 // node run in the pane, carrying thread-A
	)
	procs := func() []Proc {
		ps := []Proc{
			{PID: server, PPID: 1, PGID: server, UID: uid, Start: st, Cmd: "T3 apps/server/dist/bin.mjs"},
			{PID: agent, PPID: server, PGID: agent, UID: uid, Start: st, Cmd: "claude --session-id=a"},
			{PID: watchdog, PPID: agent, PGID: agent, UID: uid, Start: st, Cmd: "/bin/sh -c trap '' TERM; read -r _ <&3; kill -TERM 0"},
			{PID: setsid, PPID: 1, PGID: setsid, UID: uid, Start: st, Cmd: "node daemon.js"},
			{PID: orphanA, PPID: 1, PGID: 309, UID: uid, Start: st, Cmd: "node a.js"},
			{PID: orphanA2, PPID: 1, PGID: 309, UID: uid, Start: st, Cmd: "node b.js"},
			{PID: twin, PPID: 1, PGID: 309, UID: uid, Start: st, Cmd: "node c.js"},
			{PID: child, PPID: setsid, PGID: setsid, UID: uid, Start: st, Cmd: "node child.js"},
			{PID: t3srv, PPID: 1, PGID: t3srv, UID: uid, Start: st, Cmd: "node t3-server"},
			{PID: npm, PPID: 1, PGID: 339, UID: uid, Start: st, Cmd: "npm run dev"},
			{PID: npmNode, PPID: npm, PGID: 339, UID: uid, Start: st, Cmd: "node server.js"},
			{PID: spawner, PPID: 1, PGID: spawner, UID: uid, Start: st, Cmd: "node spawner.js"},
			{PID: agentB, PPID: spawner, PGID: agentB, UID: uid, Start: st, Cmd: "claude --session-id=b"},
			{PID: underB, PPID: agentB, PGID: agentB, UID: uid, Start: st, Cmd: "node b-work.js"},
			{PID: anUID, PPID: 1, PGID: anUID, UID: uid + 1, Start: st, Cmd: "node theirs.js"},
			{PID: anT3c, PPID: 1, PGID: anT3c, UID: uid, Start: st, Cmd: "zsh -l"},
			{PID: 9999, PPID: anT3c, PGID: 9999, UID: uid, Start: st, Cmd: "tec-h"},
			{PID: anHelp, PPID: 1, PGID: anHelp, UID: uid, Start: st, Cmd: "/A/T3 Code Helper.app/Contents/MacOS/T3 Code Helper"},
			{PID: anApp, PPID: 1, PGID: anApp, UID: uid, Start: st, Cmd: "/A/T3 Code.app/Contents/MacOS/T3 Code"},
			{PID: anSrv, PPID: 1, PGID: anSrv, UID: uid, Start: st, Cmd: "node /x/apps/server/dist/bin.mjs"},
			{PID: helpKid, PPID: setsid, PGID: setsid, UID: uid, Start: st, Cmd: "/A/T3 Code Helper.app/Contents/MacOS/T3 Code Helper"},
			{PID: anWd, PPID: 1, PGID: anWd, UID: uid, Start: st, Cmd: "/bin/sh -c trap '' TERM; read -r _ <&3; kill -TERM 0"},
		}
		for _, an := range []int{anUID, anT3c, anHelp, anSrv, anApp, anWd} {
			ps = append(ps, Proc{PID: an + 1, PPID: an, PGID: an, UID: uid, Start: st, Cmd: "node child.js"})
		}
		for _, r := range [][3]int{{w1, 1, 399}, {n1, w1, 399}, {n1c, n1, 399}, {w2, 1, 409}, {c2a, w2, 409}, {c2b, w2, 409},
			{w3, 1, 419}, {s3, w3, 419}, {c3, s3, 419}, {w4, 1, 429}, {w5, 1, w5}, {c5, w5, w5}, {tmx, 1, tmx}, {pane, tmx, pane}, {paneKid, pane, pane}} {
			ps = append(ps, Proc{PID: r[0], PPID: r[1], PGID: r[2], UID: uid, Start: st, Cmd: "/bin/sh x", Comm: "sh"})
		}
		for i := range ps {
			switch ps[i].PID {
			case w5, tmx:
				ps[i].Cmd, ps[i].Comm = "tmux new -d", "tmux"
			case n1, n1c, c2a, c2b, c3, c5, paneKid:
				ps[i].Cmd, ps[i].Comm = "node server.js", "node"
			}
		}
		return ps
	}
	// A pid absent from ids has no readable environment (an Apple program); "" is readable without an id.
	// npmNode carries no readable environment: it counts, and is stopped, through its orphan ancestor npm.
	ids := map[int]string{setsid: "thread-A", orphanA: "thread-A", orphanA2: "thread-A", child: "thread-A", t3srv: "thread-A",
		npm: "thread-A", spawner: "thread-A", agentB: "thread-B", underB: "thread-A", twin: "",
		anUID: "thread-A", anT3c: "thread-A", anHelp: "thread-A", anSrv: "thread-A", anApp: "thread-A", anWd: "thread-A",
		n1: "thread-A", n1c: "thread-A", c2a: "thread-A", c2b: "", c3: "thread-A", c5: "thread-A", tmx: "thread-A", paneKid: "thread-A"}
	reqTID := "thread-A"
	reqVia := TopVia{} // how the confirmed Top belonged to the chat when sampled
	type call struct {
		pid int
		sig syscall.Signal
	}
	// stop runs one stop of target (with wrapper when its pid > 0); psAt gives the table after n signals.
	stop := func(t *testing.T, wrapper Proc, target int, start time.Time, envAt func(read, pid int) (string, bool), psAt func(n int) []Proc) (StopResult, []call) {
		t.Helper()
		var calls []call
		reads := 0
		res := stopProcess(context.Background(), StopRequest{
			Machine: "this Mac", ThreadID: reqTID, AgentPID: agent,
			Target:  Proc{PID: target, Start: start, Cmd: "x"},
			Wrapper: wrapper,
			Via:     reqVia,
			Agents:  map[int]string{agent: "thread-A", agentB: "thread-B"},
		}, stopDeps{
			me:      9999,
			uid:     uid,
			logPath: filepath.Join(t.TempDir(), "guard.log"),
			readPS:  func(context.Context) ([]Proc, error) { return psAt(len(calls)), nil },
			readEnv: func(pid int) (string, bool) {
				reads++
				return envAt(reads, pid)
			},
			kill: func(pid int, sig syscall.Signal) error { calls = append(calls, call{pid, sig}); return nil },
			wait: func(context.Context, time.Duration, func() bool) {},
			now:  func() time.Time { return st },
		})
		for _, c := range calls {
			if c.pid == agent || c.pid == -agent || c.pid == watchdog || c.pid == -watchdog || c.pid < 0 {
				t.Fatalf("forbidden signal %+v (agent, watchdog or a group)", c)
			}
		}
		return res, calls
	}
	without := func(ps []Proc, pids ...int) []Proc {
		return slices.DeleteFunc(ps, func(p Proc) bool { return slices.Contains(pids, p.PID) })
	}
	// run stops target alone; unless alive, it is gone once signalled.
	run := func(t *testing.T, target int, start time.Time, envAt func(read, pid int) (string, bool), alive bool) (StopResult, []call) {
		t.Helper()
		return stop(t, Proc{}, target, start, envAt, func(n int) []Proc {
			if !alive && n > 0 {
				return without(procs(), target)
			}
			return procs()
		})
	}
	same := func(_, pid int) (string, bool) { v, ok := ids[pid]; return v, ok }
	hidden := func(int, int) (string, bool) { return "", false }
	namesB := func(int, int) (string, bool) { return "thread-B", true }

	for name, target := range map[string]int{"i_setsid": setsid, "ii_group_all_with_id": orphanA, "iii_group_with_twin": orphanA2,
		"descendant_of_orphan": child, "npm_run_dev_child_env_hidden": npmNode} {
		t.Run(name, func(t *testing.T) {
			res, calls := run(t, target, st, same, false)
			if !res.Stopped || res.TargetKind != "pid" || !slices.Equal(calls, []call{{target, syscall.SIGTERM}}) {
				t.Fatalf("res %+v calls %v, want one SIGTERM to pid %d", res, calls, target)
			}
		})
	}
	t.Run("sigkill_same_rule", func(t *testing.T) {
		res, calls := run(t, setsid, st, same, true)
		if !res.UsedKill || !slices.Equal(calls, []call{{setsid, syscall.SIGTERM}, {setsid, syscall.SIGKILL}}) {
			t.Fatalf("res %+v calls %v, want SIGTERM then SIGKILL to pid %d", res, calls, setsid)
		}
	})
	t.Run("iv_env_changed_before_enter", func(t *testing.T) {
		res, calls := run(t, setsid, st, namesB, false)
		if !res.Refused || res.StatusMsg != StopRefusedMsg || len(calls) != 0 {
			t.Fatalf("res %+v calls %v, want refused with no signal", res, calls)
		}
	})
	t.Run("v_env_changed_before_sigkill", func(t *testing.T) {
		res, calls := run(t, setsid, st, func(n, pid int) (string, bool) {
			if n > 1 {
				return "thread-B", true
			}
			return same(n, pid)
		}, true)
		if res.RefuseKind != "changed_before_kill" || !slices.Equal(calls, []call{{setsid, syscall.SIGTERM}}) || !strings.Contains(res.LogLine, "SIGKILL") {
			t.Fatalf("res %+v calls %v, want SIGTERM only and a log line", res, calls)
		}
	})
	t.Run("child_ancestor_env_changed_before_sigkill", func(t *testing.T) {
		res, calls := run(t, npmNode, st, func(n, pid int) (string, bool) {
			if n > 1 {
				return "thread-B", true
			}
			return same(n, pid)
		}, true)
		if res.RefuseKind != "changed_before_kill" || !slices.Equal(calls, []call{{npmNode, syscall.SIGTERM}}) {
			t.Fatalf("res %+v calls %v, want SIGTERM to %d only", res, calls, npmNode)
		}
	})
	t.Run("empty_thread_id_hidden_env", func(t *testing.T) {
		reqTID = ""
		defer func() { reqTID = "thread-A" }()
		res, calls := run(t, setsid, st, hidden, false)
		if !res.Refused || len(calls) != 0 {
			t.Fatalf("res %+v calls %v, want refused with no signal", res, calls)
		}
	})
	t.Run("vi_pid_reused", func(t *testing.T) {
		res, calls := run(t, setsid, st.Add(-time.Hour), same, false)
		if res.RefuseKind != "start_changed" || len(calls) != 0 {
			t.Fatalf("res %+v calls %v, want start_changed, no signal", res, calls)
		}
	})
	// Refusals at enter: the status message is always "process changed; nothing stopped"; the kind (and the pid
	// above, AncPID) picks DESIGN-guard.md's reason.
	childOf := TopVia{Kind: "child", PID: npm, Name: "npm"}
	asWrapper := TopVia{Kind: "wrapper"}
	underW := func(w int) TopVia { return TopVia{Kind: "unproven", PID: w, Name: "sh"} }
	for name, tc := range map[string]struct {
		target int
		env    func(int, int) (string, bool)
		via    TopVia
		kind   string
		anc    int
	}{
		"vii_env_unreadable": {setsid, hidden, TopVia{Kind: "orphan"}, "env_hidden", 0},
		"twin_without_id":    {twin, same, TopVia{Kind: "orphan"}, "env_other", 0},
		"t3_server_with_id":  {t3srv, same, TopVia{Kind: "orphan"}, "t3_server", 0},
		"child_ancestor_names_B": {npmNode, func(n, pid int) (string, bool) {
			if pid == npm {
				return "thread-B", true
			}
			return same(n, pid)
		}, childOf, "anc_env_other", npm},
		"child_ancestor_env_unreadable": {npmNode, hidden, childOf, "anc_env_hidden", npm},
		"child_through_other_agent":     {underB, same, TopVia{Kind: "child", PID: spawner}, "chain_agent", agentB},
		"child_of_other_uid_orphan":     {anUID + 1, same, TopVia{Kind: "child", PID: anUID}, "anc_uid", anUID},
		"child_of_t3c_ancestor_orphan":  {anT3c + 1, same, TopVia{Kind: "child", PID: anT3c}, "anc_t3c", anT3c},
		"child_of_t3_helper":            {anHelp + 1, same, TopVia{Kind: "child", PID: anHelp}, "anc_t3", anHelp},
		"child_of_t3_server":            {anSrv + 1, same, TopVia{Kind: "child", PID: anSrv}, "anc_t3", anSrv},
		"xiii_t3_helper_child":          {helpKid, same, TopVia{Kind: "child", PID: setsid}, "t3_helper", 0},
		"child_of_t3_app":               {anApp + 1, same, TopVia{Kind: "child", PID: anApp}, "anc_t3", anApp},
		"child_of_t3_watchdog":          {anWd + 1, same, TopVia{Kind: "child", PID: anWd}, "anc_watchdog", anWd},
		"wrapper_carrier_env_changed":   {n1, func(n, pid int) (string, bool) { return map[bool]string{true: "thread-B"}[pid == n1], pid != w1 }, TopVia{Kind: "pair", PID: w1}, "env_other", 0},
		"wrapper_idless_child_refused":  {w2, same, asWrapper, "wrapper_proof", w2},
		"wrapper_hidden_child_refused":  {w3, same, asWrapper, "wrapper_proof", w3},
		"wrapper_no_child_refused":      {w4, same, asWrapper, "fork_gap", w4},
		"wrapper_noncarrier_refused":    {c2b, same, underW(w2), "env_other", 0},
		"wrapper_tmux_refused":          {w5, same, asWrapper, "tmux", w5},
		"tmux_server_refused":           {tmx, same, TopVia{Kind: "tmux_server", PID: tmx}, "tmux", tmx},
		"tmux_pane_refused":             {pane, same, TopVia{Kind: "tmux_pane", PID: tmx}, "tmux", tmx},
		"tmux_pane_child_refused":       {paneKid, same, TopVia{Kind: "tmux_pane_prog", PID: tmx}, "tmux", tmx},
	} {
		t.Run(name, func(t *testing.T) {
			reqVia = tc.via
			defer func() { reqVia = TopVia{} }()
			res, calls := run(t, tc.target, st, tc.env, false)
			if !res.Refused || res.StatusMsg != StopRefusedMsg || res.RefuseKind != tc.kind || res.AncPID != tc.anc || len(calls) != 0 {
				t.Fatalf("res %+v calls %v, want refused %s (pid above %d) with no signal", res, calls, tc.kind, tc.anc)
			}
		})
	}

	// (xv) wrapper rows that signal.
	for name, target := range map[string]int{"wrapper_carrier_stopped": n1, "wrapper_proven_stopped": w1, "wrapper_pair_unproven_child_only": c2a} {
		t.Run(name, func(t *testing.T) {
			if target == w1 {
				reqVia = asWrapper
				defer func() { reqVia = TopVia{} }()
			}
			res, calls := run(t, target, st, same, false)
			if !res.Stopped || !slices.Equal(calls, []call{{target, syscall.SIGTERM}}) {
				t.Fatalf("res %+v calls %v, want one SIGTERM to pid %d", res, calls, target)
			}
		})
	}
	t.Run("wrapper_start_changed", func(t *testing.T) {
		res, calls := run(t, w1, st.Add(-time.Hour), same, false)
		if res.RefuseKind != "start_changed" || len(calls) != 0 {
			t.Fatalf("res %+v calls %v, want start_changed, no signal", res, calls)
		}
	})
	t.Run("wrapper_idless_before_sigkill", func(t *testing.T) {
		reqVia = asWrapper
		defer func() { reqVia = TopVia{} }()
		res, calls := stop(t, Proc{}, w1, st, same, func(n int) []Proc {
			if n == 0 {
				return procs()
			}
			return append(procs(), Proc{PID: 403, PPID: w1, PGID: 399, UID: uid, Start: st, Cmd: "node idless.js", Comm: "node"})
		})
		if res.RefuseKind != "changed_before_kill" || !slices.Equal(calls, []call{{w1, syscall.SIGTERM}}) {
			t.Fatalf("res %+v calls %v, want SIGTERM to %d only", res, calls, w1)
		}
	})

	// (xv) wrapper pair (r14): the confirm targets the wrapper and Top; pid by pid, wrapper first.
	wrap := Proc{PID: w1, Start: st, Cmd: "/bin/sh x"}
	t.Run("wrapper_pair_stopped", func(t *testing.T) {
		res, calls := stop(t, wrap, n1, st, same, func(n int) []Proc {
			if n == 2 {
				return without(procs(), w1, n1)
			}
			return procs()
		})
		if !res.Stopped || res.UsedKill || !slices.Equal(calls, []call{{w1, syscall.SIGTERM}, {n1, syscall.SIGTERM}}) {
			t.Fatalf("res %+v calls %v, want SIGTERM to %d then %d", res, calls, w1, n1)
		}
	})
	t.Run("wrapper_pair_wrapper_start_changed", func(t *testing.T) {
		old := wrap
		old.Start = st.Add(-time.Hour)
		res, calls := stop(t, old, n1, st, same, func(int) []Proc { return procs() })
		if !res.Refused || res.StatusMsg != StopRefusedMsg || res.RefuseKind != "wrapper_start" || res.AncPID != w1 || len(calls) != 0 {
			t.Fatalf("res %+v calls %v, want refused wrapper_start (%d) with no signal", res, calls, w1)
		}
	})
	t.Run("wrapper_pair_proof_fails_at_enter", func(t *testing.T) {
		res, calls := stop(t, wrap, n1, st, same, func(int) []Proc {
			return append(procs(), Proc{PID: 403, PPID: w1, PGID: 399, UID: uid, Start: st, Cmd: "node idless.js", Comm: "node"})
		})
		if !res.Refused || res.RefuseKind != "wrapper_proof" || res.AncPID != w1 || len(calls) != 0 {
			t.Fatalf("res %+v calls %v, want refused wrapper_proof (%d) with no signal", res, calls, w1)
		}
	})
	t.Run("wrapper_pair_child_changed", func(t *testing.T) {
		res, calls := stop(t, wrap, n1, st, same, func(n int) []Proc {
			ps := procs()
			if n > 0 {
				ps = without(ps, w1)
				for i := range ps {
					if ps[i].PID == n1 {
						ps[i].Start = st.Add(time.Minute)
					}
				}
			}
			return ps
		})
		if !slices.Equal(calls, []call{{w1, syscall.SIGTERM}}) || !strings.Contains(res.LogLine, fmt.Sprint(n1)) || !res.Stopped || res.Skipped != n1 {
			t.Fatalf("res %+v calls %v, want SIGTERM to %d only and a log line naming %d", res, calls, w1, n1)
		}
		if last := lastLine(res.LogLine); !strings.Contains(last, fmt.Sprintf(`signal=SIGTERM to="pid %d" result="stopped"`, w1)) {
			t.Fatalf("final log line %q, want SIGTERM to pid %d alone", last, w1)
		}
	})
	t.Run("wrapper_pair_sigkill", func(t *testing.T) {
		res, calls := stop(t, wrap, n1, st, same, func(n int) []Proc {
			if n == 4 {
				return without(procs(), w1, n1)
			}
			return procs()
		})
		want := []call{{w1, syscall.SIGTERM}, {n1, syscall.SIGTERM}, {w1, syscall.SIGKILL}, {n1, syscall.SIGKILL}}
		if !res.Stopped || !res.UsedKill || !slices.Equal(calls, want) || !slices.Equal(res.Killed, []int{w1, n1}) {
			t.Fatalf("res %+v calls %v, want %v and Killed [%d %d]", res, calls, want, w1, n1)
		}
		if last := lastLine(res.LogLine); !strings.Contains(last, fmt.Sprintf(`signal=SIGKILL to="pid %d, pid %d"`, w1, n1)) {
			t.Fatalf("final log line %q, want SIGKILL to both pids", last)
		}
	})
	// code-check-2.2b-r4 #1: the loop's sh exits on SIGTERM, node is re-parented and needs SIGKILL alone.
	t.Run("wrapper_pair_sigkill_child_only", func(t *testing.T) {
		res, calls := stop(t, wrap, n1, st, same, func(n int) []Proc {
			ps := without(procs(), w1)
			if n < 2 {
				return procs()
			}
			for i := range ps {
				if ps[i].PID == n1 {
					ps[i].PPID = 1
				}
			}
			if n == 3 {
				return without(ps, n1)
			}
			return ps
		})
		want := []call{{w1, syscall.SIGTERM}, {n1, syscall.SIGTERM}, {n1, syscall.SIGKILL}}
		if !res.Stopped || !res.UsedKill || !slices.Equal(calls, want) || !slices.Equal(res.Killed, []int{n1}) {
			t.Fatalf("res %+v calls %v, want %v and Killed [%d]", res, calls, want, n1)
		}
		// qa-S2-r3 #4: the final line names only the pid that got SIGKILL.
		if last := lastLine(res.LogLine); !strings.Contains(last, fmt.Sprintf(`signal=SIGKILL to="pid %d" result=`, n1)) {
			t.Fatalf("final log line %q, want SIGKILL to pid %d alone", last, n1)
		}
	})
	// code-check-2.2b-r4 #2: each pid is re-checked before SIGKILL; a reused pid or a changed subtree gets none.
	t.Run("wrapper_pair_child_reused_before_sigkill", func(t *testing.T) {
		res, calls := stop(t, wrap, n1, st, same, func(n int) []Proc {
			ps := procs()
			if n >= 2 {
				for i := range ps {
					if ps[i].PID == n1 {
						ps[i].Start = st.Add(time.Minute)
					}
				}
			}
			return ps
		})
		if slices.Contains(calls, call{n1, syscall.SIGKILL}) || !strings.Contains(res.LogLine, fmt.Sprintf("pid %d changed before SIGKILL", n1)) {
			t.Fatalf("res %+v calls %v, want no SIGKILL to the reused pid %d and a log line", res, calls, n1)
		}
	})
	t.Run("wrapper_pair_idless_child_before_sigkill", func(t *testing.T) {
		res, calls := stop(t, wrap, n1, st, same, func(n int) []Proc {
			if n < 2 {
				return procs()
			}
			return append(procs(), Proc{PID: 403, PPID: w1, PGID: 399, UID: uid, Start: st, Cmd: "node idless.js", Comm: "node"})
		})
		if slices.Contains(calls, call{w1, syscall.SIGKILL}) || !strings.Contains(res.LogLine, fmt.Sprintf("pid %d changed before SIGKILL", w1)) {
			t.Fatalf("res %+v calls %v, want no SIGKILL to the wrapper %d and a log line", res, calls, w1)
		}
	})
	// code-check-2.2b-r4 #7: a carrier whose chain to its hidden wrapper passes a T3 process is refused.
	t.Run("carrier_through_t3_refused", func(t *testing.T) {
		res, calls := stop(t, Proc{}, 462, st, func(n, pid int) (string, bool) {
			if pid == 462 {
				return "thread-A", true
			}
			return "", false
		}, func(int) []Proc {
			return append(procs(),
				Proc{PID: 460, PPID: 1, PGID: 459, UID: uid, Start: st, Cmd: "/bin/sh run.sh", Comm: "sh"},
				Proc{PID: 461, PPID: 460, PGID: 459, UID: uid, Start: st, Cmd: "/A/T3 Code Helper.app/Contents/MacOS/T3 Code Helper", Comm: "T3 Code Helper"},
				Proc{PID: 462, PPID: 461, PGID: 459, UID: uid, Start: st, Cmd: "node x.js", Comm: "node"})
		})
		if !res.Refused || len(calls) != 0 {
			t.Fatalf("res %+v calls %v, want refused with no signal", res, calls)
		}
	})
	t.Run("wrapper_pair_fork_gap", func(t *testing.T) {
		res, calls := stop(t, wrap, n1, st, same, func(int) []Proc { return without(procs(), n1, n1c) })
		if !res.Refused || res.StatusMsg != StopRefusedMsg || res.RefuseKind != "fork_gap" || res.AncPID != w1 || len(calls) != 0 {
			t.Fatalf("res %+v calls %v, want refused fork_gap (%d) with no signal", res, calls, w1)
		}
	})
}

func TestGuardSampleLive(t *testing.T) {
	ps, err := Sample(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) == 0 {
		t.Fatal("Sample returned 0 processes")
	}
	for _, p := range ps {
		if strings.HasPrefix(p.Stat, "Z") {
			t.Fatalf("Sample returned zombie: %+v", p)
		}
	}
}

func lastLine(s string) string { return s[strings.LastIndex(s, "\n")+1:] }
