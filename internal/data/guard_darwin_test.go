//go:build darwin

package data

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The sysctl table must agree with the stop path's `ps` re-read, start time included, or every stop is refused.
func TestGuardKinfoMatchesPS(t *testing.T) {
	all, err := kinfoProcs()
	if err != nil {
		t.Fatal(err)
	}
	ps, err := execPSStop(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	me := os.Getpid()
	for _, p := range ps {
		if p.PID != me {
			continue
		}
		k := all[me]
		if k.PPID != p.PPID || k.PGID != p.PGID || k.UID != p.UID || !k.Start.Equal(p.Start) || k.Stat == "Z" {
			t.Fatalf("sysctl %+v, ps %+v", k, p)
		}
		return
	}
	t.Fatal("ps did not list this test process")
}

// Code check S2 r3 #2 (L): a child that exited but was not reaped is a zombie in the sysctl table.
func TestGuardKinfoZombie(t *testing.T) {
	c := exec.Command("/usr/bin/true")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Wait()
	for range 100 {
		if all, _ := kinfoProcs(); all[c.Process.Pid].Stat == "Z" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("an exited, unreaped child never showed as Z")
}

// qa-S2-r3 #1: the kernel leaves stale bytes after P_comm's NUL (live reads below); the name stops at the NUL.
func TestGuardCommCutAtNUL(t *testing.T) {
	for raw, want := range map[string]string{"tmux\x00n3.12\x00ta)": "tmux", "python3.12\x00ta)": "python3.12", "zsh\x00\x00\x00": "zsh", "abcdefghijklmnop": "abcdefghijklmnop"} {
		if got := commName([]byte(raw)); got != want {
			t.Errorf("commName(%q) = %q, want %q", raw, got, want)
		}
	}
}

// qa-S2-r3 #1, live: on the real sysctl table a tmux server, its pane shell and the pane's program are each
// refused at K (topVia's tmux kinds). Uses its own socket, killed at the end.
func TestGuardTmuxLive(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	tmux := func(a ...string) string {
		out, err := exec.Command("tmux", append([]string{"-L", "f14"}, a...)...).Output()
		if err != nil {
			t.Fatalf("tmux %v: %v", a, err)
		}
		return strings.TrimSpace(string(out))
	}
	tmux("new-session", "-d", "sh -c 'sleep 600; :'") // sh stays as the pane shell, sleep is its child
	t.Cleanup(func() { exec.Command("tmux", "-L", "f14", "kill-server").Run() })
	server, _ := strconv.Atoi(tmux("display-message", "-p", "#{pid}"))
	shell, _ := strconv.Atoi(tmux("list-panes", "-F", "#{pane_pid}"))
	var all map[int]Proc
	prog := 0
	for range 100 {
		all, _ = kinfoProcs()
		for pid, p := range all {
			if p.PPID == shell && p.Comm == "sleep" {
				prog = pid
			}
		}
		if prog > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if all[server].Comm != "tmux" || prog == 0 {
		t.Fatalf("server %d comm %q, pane shell %d, program %d", server, all[server].Comm, shell, prog)
	}
	for pid, want := range map[int]string{server: "tmux_server", shell: "tmux_pane", prog: "tmux_pane_prog"} {
		if v := topVia(all, all[pid], os.Getpid(), nil, Proc{}, nil, nil, 0, true); v != (TopVia{Kind: want, PID: server}) {
			t.Errorf("pid %d (%s): via %+v, want %s under server %d", pid, all[pid].Comm, v, want, server)
		}
	}
}

// r3 #1, live: `cmd &` from a shell leaves an orphan (ppid 1) in a group whose leader still runs under T3;
// the monitor path measures it, as `ps` does. Skipped when lp is not a strict descendant of a T3 server the monitor reads.
func TestGuardMonitorLiveOrphan(t *testing.T) {
	t.Cleanup(StopGuardMonitor)
	leader := exec.Command("/bin/sh", "-c", "(sleep 30 &); exec sleep 30")
	leader.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := leader.Start(); err != nil {
		t.Fatal(err)
	}
	lp := leader.Process.Pid
	t.Cleanup(func() { syscall.Kill(-lp, syscall.SIGKILL); leader.Wait() }) // this test's own fixture group
	orphan := 0
	for i := 0; i < 100 && orphan == 0; i++ {
		all, _ := kinfoProcs()
		for _, p := range all {
			if p.PPID == 1 && p.PGID == lp && p.PID != lp {
				orphan = p.PID
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if orphan == 0 {
		t.Fatal("the fixture left no orphan")
	}
	procs, all, err := sampleT3Monitor(context.Background())
	if errors.Is(err, errNoT3Monitor) {
		t.Skip("T3 is not running on this Mac")
	}
	if err != nil {
		t.Fatal(err)
	}
	// lp can also be sampled outside T3 (a 2.2b carrier's subtree), where this orphan rule does not apply.
	under := false
	guardMon.Lock()
	for root := range guardMon.ms {
		under = under || isStrictDescendant(all, lp, root)
	}
	guardMon.Unlock()
	if !under {
		t.Skip("this test does not run under a T3 server")
	}
	got := map[int]Proc{}
	for _, p := range procs {
		got[p.PID] = p
	}
	if o, ok := got[orphan]; !ok || o.PPID != 1 || o.PGID != lp || !strings.Contains(o.Cmd, "sleep") {
		t.Fatalf("orphan %d not measured by the monitor path: %+v", orphan, o)
	}
}

// TestGuardHelperSleep is 2.2b.f's fixture: this test binary re-exec'd, so not an Apple program and its
// environment is readable. It sleeps 50 s and exits; GUARD_HELPER_SETSID=1 makes it lead its own group first.
func TestGuardHelperSleep(t *testing.T) {
	if os.Getenv("GUARD_HELPER") != "1" {
		return
	}
	if os.Getenv("GUARD_HELPER_SETSID") == "1" {
		if _, err := syscall.Setsid(); err != nil {
			os.Exit(2)
		}
	}
	time.Sleep(50 * time.Second)
	os.Exit(0)
}

// 2.2b.f, live: `cmd &` from a shell that exits, and the same helper after setsid, each with and without a thread
// id; the real kinfoProcs + procArgs path attributes only the id-carrying ones.
func TestGuardLeaderlessLive(t *testing.T) {
	id := fmt.Sprintf("guard-test-%d", time.Now().UnixNano())
	spawn := func(cmd string, extra ...string) int { t.Helper(); return spawnFixture(t, cmd, extra...) }
	helper := os.Args[0] + " -test.run=^TestGuardHelperSleep$"
	withID := "T3CODE_THREAD_ID=" + id
	dfork, dforkTwin := spawn(helper, "GUARD_HELPER=1", withID), spawn(helper, "GUARD_HELPER=1")
	setsid, setsidTwin := spawn(helper, "GUARD_HELPER=1", "GUARD_HELPER_SETSID=1", withID), spawn(helper, "GUARD_HELPER=1", "GUARD_HELPER_SETSID=1")
	fixtures := []int{dfork, dforkTwin, setsid, setsidTwin}

	var all map[int]Proc
	for i := 0; ; i++ { // wait until every fixture is re-parented and each setsid helper leads its group
		var err error
		if all, err = kinfoProcs(); err != nil {
			t.Fatal(err)
		}
		ready := all[setsid].PGID == setsid && all[setsidTwin].PGID == setsidTwin
		for _, pid := range fixtures {
			ready = ready && all[pid].PPID == 1
		}
		if ready {
			break
		}
		if i == 100 {
			t.Fatalf("fixtures not orphaned: %+v", all)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if all[dfork].PGID == dfork {
		t.Fatalf("the `cmd &` helper leads its own group: %+v", all[dfork])
	}
	var cands []Proc
	for _, p := range all {
		if isOrphanOf(p, os.Getuid()) {
			cands = append(cands, p)
		}
	}
	guardMon.Lock()
	saved := guardMon.env
	guardMon.env = nil
	t0 := time.Now()
	envs := leaderlessEnv(context.Background(), all, cands, nil)
	cost := time.Since(t0)
	guardMon.env = saved
	guardMon.Unlock()
	t.Logf("env-read cost: %d own-uid ppid-1 candidates read in %v", len(cands), cost)

	for pid, want := range map[int]string{dfork: id, setsid: id, dforkTwin: "", setsidTwin: ""} {
		e, ok := envs[pid]
		if !ok || e.tid != want {
			t.Errorf("pid %d: entry %+v (read %v), want thread id %q", pid, e, ok, want)
		}
	}

	for _, pid := range fixtures {
		syscall.Kill(pid, syscall.SIGTERM)
	}
	for i := 0; ; i++ {
		cur, _ := kinfoProcs()
		left := 0
		for _, pid := range fixtures {
			if p, ok := cur[pid]; ok && p.Start.Equal(all[pid].Start) {
				left++
			}
		}
		if left == 0 {
			break
		}
		if i == 100 {
			t.Fatalf("%d fixtures left after SIGTERM", left)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 2.2b.f Apple-program pin (r12): the first of these quiet, self-ending programs whose environment this macOS
// hides is not counted by itself; when none is hidden, the version is logged and the pin skipped.
func TestGuardApplePinLive(t *testing.T) {
	pid := hiddenFixture(t, fmt.Sprintf("T3CODE_THREAD_ID=guard-pin-%d", time.Now().UnixNano()))
	if pid == 0 {
		t.Skip("no Apple program hides its environment here")
	}
	all, _ := kinfoProcs()
	guardMon.Lock()
	saved := guardMon.env
	guardMon.env = nil
	e := leaderlessEnv(context.Background(), all, []Proc{all[pid]}, nil)[pid]
	guardMon.env = saved
	guardMon.Unlock()
	killTree(t, pid)
	if !e.hidden || e.tid != "" || !strings.Contains(e.cmd, "sleep") {
		t.Fatalf("pid %d: entry %+v, want hidden, no thread id, its argv", pid, e)
	}
}

// hiddenFixture starts the first quiet, self-ending Apple program whose environment this macOS hides, with extra
// in its environment, and returns its pid; 0, after logging the macOS version, when none is hidden here (plan
// 2.2b.f: a version that lifts the limit shows in the log, never as a failure).
func hiddenFixture(t *testing.T, extra ...string) int {
	t.Helper()
	for _, cmd := range []string{"/bin/sleep 30", "/bin/sh -c 'sleep 30; true'"} {
		pid := spawnFixture(t, cmd, extra...)
		waitOrphaned(t, pid)
		if _, _, env := procArgs(pid); len(env) == 0 {
			return pid
		}
		killTree(t, pid)
	}
	v, _ := exec.Command("sw_vers", "-productVersion").Output()
	t.Logf("macOS %s shows the environment of every pinned Apple program", strings.TrimSpace(string(v)))
	return 0
}

// 2.2b.f wrapper (r12): `/bin/sh -c "<helper>; true" &` with the id counts with its sh in that chat (hidden-env
// rule, or plain 2.2b where this macOS shows sh's environment); the twin without the id does not. Runs Guard over
// the real sysctl table and kern.procargs2 reader, with one fake agent row for the chat.
func TestGuardWrapperLive(t *testing.T) {
	id := fmt.Sprintf("guard-wrap-%d", time.Now().UnixNano())
	helper := os.Args[0] + " -test.run=^TestGuardHelperSleep$"
	wrap := spawnFixture(t, "/bin/sh -c '"+helper+"; true'", "GUARD_HELPER=1", "T3CODE_THREAD_ID="+id)
	twin := spawnFixture(t, "/bin/sh -c '"+helper+"; true'", "GUARD_HELPER=1")
	t.Cleanup(func() { killTree(t, wrap); killTree(t, twin) })
	waitOrphaned(t, wrap)
	waitOrphaned(t, twin)
	kid, twinKid := waitChild(t, wrap), waitChild(t, twin)
	resetGuardEnv(t, procArgs)

	const agent = 1 << 30 // no real pid this high
	mem := map[int]uint64{wrap: 1 << 20, kid: 2 << 20, twin: 4 << 20, twinKid: 8 << 20}
	g := &guardSampler{
		goos: "darwin",
		readMac: func(context.Context) ([]Proc, map[int]Proc, error) {
			all, err := kinfoProcs()
			if err != nil {
				return nil, nil, err
			}
			all[agent] = Proc{PID: agent, PPID: 1, PGID: agent, UID: os.Getuid(), Stat: "S", Start: time.Now(), Cmd: "claude --x"}
			var procs []Proc
			for pid, p := range all {
				if p.Stat != "Z" {
					p.MemBytes = mem[pid]
					procs = append(procs, p)
				}
			}
			return procs, all, nil
		},
		runPSEnv: func(context.Context, []int) (string, error) {
			return fmt.Sprintf("%d claude --x T3CODE_THREAD_ID=%s\n", agent, id), nil
		},
		runFootprint: func(context.Context, int) (string, error) { return "", errors.New("skip") },
		runCwd:       func(context.Context, int) string { return "" },
	}
	l := guardDB(t, nil)
	l.guard = g
	loads, err := l.Guard(context.Background(), 100<<30)
	if err != nil || len(loads) != 1 {
		t.Fatalf("loads = %+v err = %v, want the one fake chat", loads, err)
	}
	_, _, shEnv := procArgs(wrap)
	t.Logf("wrapper sh environment readable: %v (hidden-env rule used: %v)", len(shEnv) > 0, len(shEnv) == 0)
	if loads[0].MemBytes != 3<<20 || loads[0].Top.PID != kid {
		t.Fatalf("chat = %d bytes, Top %d; want the wrapper and its helper (3 MiB), Top %d, and neither twin", loads[0].MemBytes, loads[0].Top.PID, kid)
	}
	if len(shEnv) == 0 && loads[0].Wrapper.PID != wrap {
		t.Errorf("Wrapper = %+v, want the proven wrapper %d", loads[0].Wrapper, wrap)
	}
}

// 2.2b.f looping-wrapper stop (r14): through the real stop path, with a kill seam that forwards only the fixtures'
// own pids. The proven loop and its helper are both gone within 5 s; the twin's wrapper (an id-less child beside
// the carrier) is refused, and only its id-carrying helper is stopped.
func TestStopLoopingWrapperLive(t *testing.T) {
	clearAgentMarkers(t)
	id := fmt.Sprintf("guard-loop-%d", time.Now().UnixNano())
	helper := os.Args[0] + " -test.run=^TestGuardHelperSleep$"
	loop := spawnFixture(t, "/bin/sh -c 'while :; do "+helper+"; done'", "GUARD_HELPER=1", "T3CODE_THREAD_ID="+id)
	twin := spawnFixture(t, "/bin/sh -c 'while :; do "+helper+" & env -u T3CODE_THREAD_ID "+helper+"; wait; done'",
		"GUARD_HELPER=1", "T3CODE_THREAD_ID="+id)
	t.Cleanup(func() { killTree(t, loop); killTree(t, twin) })
	waitOrphaned(t, loop)
	waitOrphaned(t, twin)
	kid := waitChild(t, loop)
	var twinID, twinNoID int
	for i := 0; twinID == 0 || twinNoID == 0; i++ {
		if i == 200 {
			t.Fatal("the twin loop did not start both helpers")
		}
		all, _ := kinfoProcs()
		for pid, p := range all {
			if p.PPID == twin {
				if _, _, env := procArgs(pid); threadIDOf(env) == id {
					twinID = pid
				} else if len(env) > 0 {
					twinNoID = pid
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	all, _ := kinfoProcs()
	allowed := map[int]bool{loop: true, kid: true, twinID: true}
	var signalled []int
	deps := defaultStopDeps()
	deps.logPath = filepath.Join(t.TempDir(), "guard.log")
	deps.kill = func(pid int, sig syscall.Signal) error {
		signalled = append(signalled, pid)
		if !allowed[pid] {
			t.Errorf("signal %v to %d refused by the test", sig, pid)
			return nil
		}
		return syscall.Kill(pid, sig)
	}
	req := func(wrapper, target int) StopRequest {
		r := StopRequest{Machine: "this Mac", ThreadID: id, AgentPID: os.Getppid(), Target: Proc{PID: target, Start: all[target].Start, Cmd: "helper"}}
		if wrapper > 0 {
			r.Wrapper = Proc{PID: wrapper, Start: all[wrapper].Start, Cmd: "/bin/sh loop"}
		}
		return r
	}

	res := stopProcess(context.Background(), req(loop, kid), deps)
	if !res.Stopped || !slices.Equal(signalled, []int{loop, kid}) {
		t.Fatalf("proven loop: %+v, signalled %v; want SIGTERM to %d then %d", res, signalled, loop, kid)
	}
	for i := 0; ; i++ {
		cur, _ := kinfoProcs()
		left := false
		for pid, p := range cur {
			left = left || (pid == loop && p.Start.Equal(all[loop].Start)) || (pid == kid && p.Start.Equal(all[kid].Start)) || p.PPID == loop
		}
		if !left {
			break
		}
		if i == 250 {
			t.Fatal("the loop or its helper still runs 5 s after the stop")
		}
		time.Sleep(20 * time.Millisecond)
	}

	signalled = nil
	if res := stopProcess(context.Background(), req(twin, twinID), deps); !res.Refused || len(signalled) != 0 {
		t.Fatalf("twin wrapper with an id-less child: %+v, signalled %v; want refused, no signal", res, signalled)
	}
	if res := stopProcess(context.Background(), req(0, twinID), deps); !res.Stopped || !slices.Equal(signalled, []int{twinID}) {
		t.Fatalf("twin's id-carrying helper: %+v, signalled %v; want one SIGTERM to %d", res, signalled, twinID)
	}
	killTree(t, twin)
}

// waitOrphaned waits until pid's ppid is 1 and returns the table it saw then.
func waitOrphaned(t *testing.T, pid int) map[int]Proc {
	t.Helper()
	for i := 0; ; i++ {
		all, _ := kinfoProcs()
		if all[pid].PPID == 1 {
			return all
		}
		if i == 100 {
			t.Fatalf("fixture %d not orphaned", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitChild waits for pid's first child and returns it.
func waitChild(t *testing.T, pid int) int {
	t.Helper()
	for i := 0; ; i++ {
		all, _ := kinfoProcs()
		for c, p := range all {
			if p.PPID == pid && p.Stat != "Z" {
				return c
			}
		}
		if i == 200 {
			t.Fatalf("fixture %d started no child", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// killTree sends SIGTERM to this test's fixture root and then to each of its descendants, by pid, each only while
// it still runs with the start seen here, and waits until none is left.
func killTree(t *testing.T, root int) {
	t.Helper()
	all, _ := kinfoProcs()
	if _, ok := all[root]; !ok {
		return
	}
	tree := []Proc{all[root]}
	for pid, p := range all {
		if pid != root && isStrictDescendant(all, pid, root) {
			tree = append(tree, p)
		}
	}
	for _, p := range tree {
		if cur, _ := kinfoProcs(); cur[p.PID].Start.Equal(p.Start) {
			syscall.Kill(p.PID, syscall.SIGTERM)
		}
	}
	for i := 0; ; i++ {
		cur, _ := kinfoProcs()
		left := 0
		for _, p := range tree {
			if c, ok := cur[p.PID]; ok && c.Start.Equal(p.Start) && c.Stat != "Z" {
				left++
			}
		}
		if left == 0 {
			return
		}
		if i == 250 {
			t.Errorf("%d fixtures under %d left after SIGTERM", left, root)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// killMarked sends SIGTERM to this user's processes whose own environment holds marker (this test's fixtures
// only; an Apple program's hidden environment never matches), each only while it runs with the start seen here.
func killMarked(marker string) {
	all, _ := kinfoProcs()
	for pid, p := range all {
		if p.UID != os.Getuid() || p.Stat == "Z" || pid == os.Getpid() {
			continue
		}
		if _, _, env := procArgs(pid); slices.Contains(env, marker) {
			if cur, _ := kinfoProcs(); cur[pid].Start.Equal(p.Start) {
				syscall.Kill(pid, syscall.SIGTERM)
			}
		}
	}
}

// spawnFixture runs `/bin/sh -c '<cmd> &'` in a new group without this process's thread id, plus extra, and
// returns the background pid once sh has exited. Cleanup sends SIGTERM to it only while the same pid still runs
// with the start recorded here, so a stopped fixture's pid, if reused, is never signalled.
func spawnFixture(t *testing.T, cmd string, extra ...string) int {
	t.Helper()
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "T3CODE_THREAD_ID=") {
			env = append(env, kv)
		}
	}
	// Every fixture, and every process it starts, carries this marker; the last cleanup stops any still
	// running, so a loop's last child outlives no failed test (code-check-2.2b-r4 #10).
	marker := fmt.Sprintf("GUARD_FIXTURE=%d-%s", os.Getpid(), t.Name())
	t.Cleanup(func() { killMarked(marker) })
	sh := exec.Command("/bin/sh", "-c", cmd+" </dev/null >/dev/null 2>&1 & echo $!")
	sh.Env = append(append(env, extra...), marker)
	sh.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := sh.Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	all, _ := kinfoProcs()
	if p, ok := all[pid]; ok {
		t.Cleanup(func() {
			if cur, _ := kinfoProcs(); cur[pid].Start.Equal(p.Start) && cur[pid].Stat != "Z" {
				syscall.Kill(pid, syscall.SIGTERM)
			}
		})
	}
	return pid
}

// 2.2b.e, live, on this test's own fixtures only: the real `ps` re-read and kern.procargs2 re-read stop the setsid
// helper carrying the chat's id; its twin without the id and /bin/sleep (environment hidden) are refused. The kill
// seam forwards only the one expected signal.
func TestStopLeaderlessLive(t *testing.T) {
	clearAgentMarkers(t)
	id := fmt.Sprintf("guard-stop-%d", time.Now().UnixNano())
	spawn := func(cmd string, extra ...string) int { t.Helper(); return spawnFixture(t, cmd, extra...) }
	helper := os.Args[0] + " -test.run=^TestGuardHelperSleep$"
	withID := "T3CODE_THREAD_ID=" + id
	target := spawn(helper, "GUARD_HELPER=1", "GUARD_HELPER_SETSID=1", withID)
	twin := spawn(helper, "GUARD_HELPER=1", "GUARD_HELPER_SETSID=1")
	hidden := hiddenFixture(t, withID) // 0 on a macOS that hides no pinned Apple program's environment

	var all map[int]Proc
	for i := 0; ; i++ {
		all, _ = kinfoProcs()
		if all[target].PGID == target && all[twin].PGID == twin && all[target].PPID == 1 {
			break
		}
		if i == 100 {
			t.Fatal("fixtures not orphaned")
		}
		time.Sleep(20 * time.Millisecond)
	}
	var signalled []int
	deps := defaultStopDeps()
	deps.logPath = filepath.Join(t.TempDir(), "guard.log")
	deps.kill = func(pid int, sig syscall.Signal) error {
		signalled = append(signalled, pid)
		if pid != target || sig != syscall.SIGTERM {
			t.Errorf("signal %v to %d refused by the test: only SIGTERM to %d is expected", sig, pid, target)
			return nil
		}
		return syscall.Kill(pid, sig)
	}
	stop := func(pid int) StopResult {
		return stopProcess(context.Background(), StopRequest{
			Machine: "this Mac", ThreadID: id, AgentPID: os.Getppid(),
			Target: Proc{PID: pid, Start: all[pid].Start, Cmd: "fixture"},
		}, deps)
	}
	// The twin carries no id; the Apple program's environment is hidden (DESIGN-guard.md refusal reasons).
	refusals := map[int]string{twin: "env_other"}
	if hidden > 0 {
		refusals[hidden] = "env_hidden"
	}
	for pid, kind := range refusals {
		if res := stop(pid); !res.Refused || res.StatusMsg != StopRefusedMsg || res.RefuseKind != kind {
			t.Errorf("pid %d: %+v, want refused %s", pid, res, kind)
		}
	}
	if len(signalled) != 0 {
		t.Fatalf("refused targets were signalled: %v", signalled)
	}
	if res := stop(target); !res.Stopped || res.TargetKind != "pid" || res.TargetID != target || res.UsedKill {
		t.Fatalf("setsid fixture with the id: %+v, want stopped by one SIGTERM to its pid", res)
	}
	if !slices.Equal(signalled, []int{target}) {
		t.Fatalf("signalled %v, want only %d", signalled, target)
	}
	cur, _ := kinfoProcs()
	for pid := range refusals {
		if p, ok := cur[pid]; !ok || !p.Start.Equal(all[pid].Start) {
			t.Errorf("refused fixture %d is gone", pid)
		}
	}
}

// Another tec-h's monitor copy is never taken for T3's: a second tec-h (here a helper process) sees this test's copy
// running and must still pick only monitors whose parent is a T3 server.
func TestGuardFindT3MonitorSkipsOtherT3c(t *testing.T) {
	if os.Getenv("T3C_FIND_MONITOR_HELPER") == "1" {
		for _, m := range t3Monitors() {
			fmt.Println(m.root)
		}
		os.Exit(0)
	}
	t.Cleanup(StopGuardMonitor)
	if _, _, err := sampleT3Monitor(context.Background()); err != nil {
		t.Skipf("no monitor copy running here: %v", err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestGuardFindT3MonitorSkipsOtherT3c$")
	cmd.Env = append(os.Environ(), "T3C_FIND_MONITOR_HELPER=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	roots := strings.Fields(string(out))
	if len(roots) == 0 {
		t.Fatal("the helper found no T3 monitor at all")
	}
	for _, r := range roots {
		if r == strconv.Itoa(os.Getpid()) {
			t.Fatalf("the helper took this test's monitor copy, so this test process (%s) as T3's root: %v", r, roots)
		}
	}
}

// Live: Guard's own copy of T3's resource monitor reads T3's tree (skipped when T3 is not running here).
func TestGuardT3MonitorLive(t *testing.T) {
	t.Cleanup(StopGuardMonitor)
	procs, all, err := sampleT3Monitor(context.Background())
	if errors.Is(err, errNoT3Monitor) {
		t.Skip("T3 is not running on this Mac")
	}
	if err != nil {
		t.Fatal(err)
	}
	server := false
	for _, p := range procs {
		server = server || isT3Server(p.Cmd)
		if k, ok := all[p.PID]; !ok || p.PGID <= 0 || p.PGID != k.PGID || p.Start.IsZero() {
			t.Fatalf("proc %+v lacks its sysctl fields (%+v)", p, k)
		}
	}
	if !server {
		t.Fatalf("no T3 server among %d monitor processes", len(procs))
	}
	if _, _, err := sampleT3Monitor(context.Background()); err != nil {
		t.Fatalf("second sample: %v", err)
	}
}

// The stop re-check reads an own chat's plain id from a real process, so a Guard stop of an own chat is not refused
// as another chat's process (plan 1F.7); with both variables the own id wins.
func TestStopReadEnvOwnChat(t *testing.T) {
	readEnv := defaultStopDeps().readEnv
	for _, extra := range [][]string{{"TEC_H_CHAT_ID=c1"}, {"T3CODE_THREAD_ID=t9", "TEC_H_CHAT_ID=c1"}} {
		// the test binary as a sleeper: macOS hides the environment of its own programs such as sleep
		pid := spawnFixture(t, os.Args[0]+" -test.run=^TestGuardHelperSleep$", append(extra, "GUARD_HELPER=1")...)
		var id string
		var ok bool
		for range 50 { // the shell execs the helper a moment after it prints the pid
			if id, ok = readEnv(pid); id == "c1" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if id != "c1" || !ok {
			t.Fatalf("%v: readEnv = %q, %v; want c1, true", extra, id, ok)
		}
	}
}
