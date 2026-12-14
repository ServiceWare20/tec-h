package data

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

const (
	// StopRefusedMsg is the plan 2.5 status message when a pre-signal re-check refuses to stop a process.
	StopRefusedMsg = "process changed; nothing stopped"
	// StopInAgentMsg is the global-constraint message when guard.stop is invoked inside an agent session.
	StopInAgentMsg = "Stop runs only in your own tec-h, not from an agent"

	footprintTTL = 30 * time.Second
	cwdTTL       = 30 * time.Second
	titleTTL     = time.Minute
	stopWait     = 5 * time.Second
	stopPoll     = 200 * time.Millisecond
	// guardReuse is half the UI's 3 s Guard tick: both entries of one machine polled in one tick share one sample.
	guardReuse = 1500 * time.Millisecond
	// ownChatPrefix marks, inside one sample, a chat id read from TEC_H_CHAT_ID; Guard strips it and sets ChatLoad.Own.
	ownChatPrefix = "tec-h-own:"
)

// Proc describes one live process sampled by Guard (plan 2.1).
type Proc struct {
	PID, PPID, PGID, UID int
	Stat                 string
	Start                time.Time
	MemBytes             uint64
	CPU                  float64
	Cmd, Cwd             string
	Comm                 string `json:"-"` // P_comm on the sysctl path, argv's first word on `ps`: guardEnv's key
}

// ChatLoad is Guard's per-chat resource summary (plan 2.2), or a Codex machine-level total when Codex is true.
type ChatLoad struct {
	ThreadID   string
	Title      string `json:",omitempty"` // the chat's title from T3, so a chat outside the open project is still named
	AgentPID   int
	MemBytes   uint64
	CPU        float64
	Top        Proc
	Over       bool
	Agent      Proc   `json:",omitempty"`
	GroupID    int    `json:",omitempty"` // >0 when Stop would signal the process group rather than Top.PID alone
	GroupCount int    `json:",omitempty"` // live members in GroupID when GroupID > 0
	RSSOnly    bool   `json:",omitempty"` // true when footprint fallback dropped footprint
	Codex      bool   `json:",omitempty"` // true for Codex machine-level total (ThreadID == "")
	ScopePath  string `json:",omitempty"` // Linux systemd cgroup scope path for pre-signal cgroup.procs re-read
	Wrapper    Proc   `json:",omitempty"` // Mac: Top's proven hidden-env wrapper (plan 2.5 wrapper pair), PID 0 when none
	Via        TopVia `json:",omitempty"` // how Top belongs to the chat (DESIGN-guard.md line 5)
	Own        bool   `json:",omitempty"` // ThreadID came from TEC_H_CHAT_ID: a tec-h own chat, titled from its store
}

// TopVia says how a chat's Top belongs to it when it is not a strict descendant of the agent (Kind ""):
// orphan (2.2b, its own id), orphan22 (2.2, group leader under the agent), child (of the counted orphan PID,
// Name), pair (carrier under the proven wrapper PID), wrapper (the proven wrapper itself), unproven (carrier under
// the unproven wrapper PID), and, refused at K, hidden (an unproven wrapper), noncarrier (under the wrapper PID),
// tmux_server, tmux_pane, tmux_pane_prog (PID is the tmux server). On Linux only scope: a scope member re-parented
// away from the agent.
type TopVia struct {
	Kind string `json:",omitempty"`
	PID  int    `json:",omitempty"`
	Name string `json:",omitempty"`
}

// StopRequest identifies the sampled target the user confirmed stopping.
type StopRequest struct {
	Machine   string
	ThreadID  string
	AgentPID  int
	ScopePath string
	Target    Proc
	Wrapper   Proc           // when PID > 0, stopped first, pid by pid (plan 2.5 wrapper pair)
	Via       TopVia         // how Target belonged to the chat when sampled
	Agents    map[int]string // all known agent pid -> thread id (or chat title)
}

// StopResult describes the outcome of a stop attempt (plan 2.5, DESIGN-guard.md).
type StopResult struct {
	Stopped      bool
	UsedKill     bool
	Refused      bool
	RefuseKind   string // in_agent, gone, start_changed, not_descendant, t3_app, t3_helper, t3_server, t3_watchdog, tec-h, t3c_parent, this_agent, other_agent, other_uid, pid1, tmux, env_other, env_hidden, chain_agent, anc_env_other, anc_env_hidden, anc_t3, anc_uid, anc_t3c, anc_watchdog, wrapper_start, fork_gap, wrapper_proof, changed_before_kill, err
	RefuseDetail string // extra context for the box (process name or program, HH:MM:SS, user, thread id, error)
	AncPID       int    // the process above the target that the refusal names (orphan ancestor, wrapper, agent, tmux server)
	Skipped      int    // wrapper pair: Top's pid, not signalled because it changed after the wrapper's SIGTERM
	Killed       []int  // wrapper pair: the pids that got SIGKILL, wrapper first
	StatusMsg    string
	TargetKind   string // "pid" or "group"
	TargetID     int
	GroupCount   int
	Signal       string // "SIGTERM", "SIGKILL", or ""
	LogLine      string
}

type pidStart struct {
	pid   int
	start time.Time
}

type cachedMem struct {
	bytes uint64
	at    time.Time
}

type cachedStr struct {
	val string
	at  time.Time
}

type cpuSample struct {
	ticks uint64
	at    time.Time
}

type guardSampler struct {
	// sampleMu is held across a whole sample (never g.mu, which the sample takes): concurrent callers wait for the
	// one in flight, and a call within guardReuse with the same limit gets the last result.
	sampleMu  sync.Mutex
	last      []ChatLoad
	lastAt    time.Time
	lastLimit uint64

	mu            sync.Mutex
	goos          string
	cgroupRoot    string
	procRoot      string
	rssOnly       bool
	uid           int // >0 overrides os.Getuid() in cross-platform fixture tests
	runPS         func(context.Context) (string, error)
	runPSEnv      func(context.Context, []int) (string, error)
	runFootprint  func(context.Context, int) (string, error)
	runCwd        func(context.Context, int) string
	readMac       func(context.Context) ([]Proc, map[int]Proc, error) // tests: the Mac sample and every process
	sampleMonitor func(context.Context) ([]Proc, map[int]Proc, error) // tests: the monitor path before `ps`
	now           func() time.Time

	titleCache  map[string]cachedStr
	threadCache map[pidStart]string
	fpCache     map[pidStart]cachedMem
	cwdCache    map[pidStart]cachedStr
	cpuPrev     map[pidStart]cpuSample
	bootTime    int64
}

func (g *guardSampler) myUID() int {
	if g.uid > 0 {
		return g.uid
	}
	return os.Getuid()
}

// samplerMu guards the lazy l.guard: this machine's T3 and own entries share one *local.
var samplerMu sync.Mutex

func (l *local) sampler() *guardSampler {
	samplerMu.Lock()
	defer samplerMu.Unlock()
	if l.guard != nil {
		return l.guard
	}
	l.guard = &guardSampler{goos: runtime.GOOS}
	return l.guard
}

func (g *guardSampler) osName() string {
	if g.goos != "" {
		return g.goos
	}
	return runtime.GOOS
}

func (g *guardSampler) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return now()
}

// Sample reads the live process table, dropping zombie (stat Z) rows (plan 2.1).
func Sample(ctx context.Context) ([]Proc, error) {
	out, err := execPS(ctx)
	if err != nil {
		return nil, err
	}
	return parsePS(out), nil
}

func execPS(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,pgid=,uid=,stat=,lstart=,rss=,%cpu=,args=")
	cmd.WaitDelay = time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("ps: %s", trim(msg))
	}
	return out.String(), nil
}

func execPSStop(ctx context.Context) ([]Proc, error) {
	cmd := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,pgid=,uid=,stat=,lstart=,args=")
	cmd.WaitDelay = time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("ps: %s", trim(msg))
	}
	return parsePSStop(out.String()), nil
}

func execPSEnv(ctx context.Context, pids []int) (string, error) {
	if len(pids) == 0 {
		return "", nil
	}
	parts := make([]string, len(pids))
	for i, p := range pids {
		parts[i] = strconv.Itoa(p)
	}
	cmd := exec.CommandContext(ctx, "ps", "-E", "-o", "pid=,command=", "-p", strings.Join(parts, ","))
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		// ps exits 1 if all requested pids exited; return whatever stdout arrived.
		if out.Len() == 0 {
			return "", err
		}
	}
	return out.String(), nil
}

func execFootprint(ctx context.Context, pid int) (string, error) {
	fctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(fctx, "footprint", "-p", strconv.Itoa(pid))
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out.String(), nil
}

func execCwdMac(ctx context.Context, pid int) string {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "lsof", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn")
	cmd.WaitDelay = time.Second
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "n") && len(line) > 1 {
			return cleanText(strings.TrimSpace(line[1:]))
		}
	}
	return ""
}

// parsePS parses `ps -axo pid=,ppid=,pgid=,uid=,stat=,lstart=,rss=,%cpu=,args=` and drops zombie (stat Z) rows.
func parsePS(text string) []Proc {
	var out []Proc
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Columns: pid(0) ppid(1) pgid(2) uid(3) stat(4) lstart(5..9: Dow Mon DD HH:MM:SS YYYY) rss(10) %cpu(11) args(12..)
		fields, rest := splitFieldsN(line, 12)
		if len(fields) < 12 {
			continue
		}
		stat := fields[4]
		if strings.HasPrefix(stat, "Z") {
			continue
		}
		pid, e1 := strconv.Atoi(fields[0])
		ppid, e2 := strconv.Atoi(fields[1])
		pgid, e3 := strconv.Atoi(fields[2])
		uid, e4 := strconv.Atoi(fields[3])
		rss, e5 := strconv.ParseUint(fields[10], 10, 64)
		cpu, e6 := strconv.ParseFloat(fields[11], 64)
		start, e7 := parseLstart(fields[5:10])
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || e6 != nil || e7 != nil {
			continue
		}
		comm, _ := splitFieldsN(rest, 1)
		out = append(out, Proc{
			PID:      pid,
			PPID:     ppid,
			PGID:     pgid,
			UID:      uid,
			Stat:     stat,
			Start:    start,
			MemBytes: rss * 1024,
			CPU:      cpu,
			Cmd:      cleanText(strings.TrimSpace(rest)),
			Comm:     strings.Join(comm, ""),
		})
	}
	return out
}

// parsePSStop parses `ps -axo pid=,ppid=,pgid=,uid=,stat=,lstart=,args=` (pre-signal re-check) and drops stat Z rows.
func parsePSStop(text string) []Proc {
	var out []Proc
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields, rest := splitFieldsN(line, 10)
		if len(fields) < 10 {
			continue
		}
		stat := fields[4]
		if strings.HasPrefix(stat, "Z") {
			continue
		}
		pid, e1 := strconv.Atoi(fields[0])
		ppid, e2 := strconv.Atoi(fields[1])
		pgid, e3 := strconv.Atoi(fields[2])
		uid, e4 := strconv.Atoi(fields[3])
		start, e5 := parseLstart(fields[5:10])
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil {
			continue
		}
		comm, _ := splitFieldsN(rest, 1)
		out = append(out, Proc{
			PID:   pid,
			PPID:  ppid,
			PGID:  pgid,
			UID:   uid,
			Stat:  stat,
			Start: start,
			Cmd:   cleanText(strings.TrimSpace(rest)),
			Comm:  strings.Join(comm, ""),
		})
	}
	return out
}

// splitFieldsN extracts the first n whitespace-separated tokens and returns the unparsed remainder.
func splitFieldsN(s string, n int) ([]string, string) {
	out := make([]string, 0, n)
	i := 0
	for len(out) < n {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		start := i
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		out = append(out, s[start:i])
	}
	return out, s[i:]
}

func parseLstart(tokens []string) (time.Time, error) {
	if len(tokens) != 5 {
		return time.Time{}, errors.New("bad lstart")
	}
	// Normalize single-digit day for time.ANSIC ("Mon Jan _2 15:04:05 2006").
	day := tokens[2]
	if len(day) == 1 {
		day = " " + day
	}
	s := fmt.Sprintf("%s %s %s %s %s", tokens[0], tokens[1], day, tokens[3], tokens[4])
	return time.ParseInLocation(time.ANSIC, s, time.Local)
}

func dropZombies(ps []Proc) []Proc {
	out := make([]Proc, 0, len(ps))
	for _, p := range ps {
		if !strings.HasPrefix(p.Stat, "Z") {
			out = append(out, p)
		}
	}
	return out
}

var footprintRe = regexp.MustCompile(`Footprint:\s*([0-9]+(?:\.[0-9]+)?)\s*(B|KB|MB|GB|TB)\b`)

// parseFootprint extracts phys_footprint bytes from macOS `footprint -p <pid>` output.
func parseFootprint(text string) (uint64, bool) {
	m := footprintRe.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil || v < 0 {
		return 0, false
	}
	mult := float64(1)
	switch m[2] {
	case "KB":
		mult = 1 << 10
	case "MB":
		mult = 1 << 20
	case "GB":
		mult = 1 << 30
	case "TB":
		mult = 1 << 40
	}
	return uint64(v * mult), true
}

// parsePSEnv reads `ps -E -o pid=,command=` output and extracts T3CODE_THREAD_ID per pid from the environment,
// which ps prints after the args: the sampled args (cmds) are cut off first, so an argument cannot pose as it.
// readable holds the pids that showed any environment (macOS hides it for Apple's own programs).
func parsePSEnv(text string, cmds map[int]string) (out map[int]string, readable map[int]bool) {
	out, readable = map[int]string{}, map[int]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields, rest := splitFieldsN(line, 1)
		if len(fields) < 1 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		env, ok := strings.CutPrefix(cleanText(strings.TrimSpace(rest)), cmds[pid])
		if !ok || cmds[pid] == "" {
			continue
		}
		readable[pid] = strings.TrimSpace(env) != ""
		for _, tok := range strings.Fields(env) {
			if val, ok := strings.CutPrefix(tok, "TEC_H_CHAT_ID="); ok && val != "" {
				out[pid] = ownChatPrefix + val
				break
			}
			if val, ok := strings.CutPrefix(tok, "T3CODE_THREAD_ID="); ok && val != "" && out[pid] == "" {
				out[pid] = val
			}
		}
	}
	return out, readable
}

// extractSessionID reads --resume=<id> or --session-id=<id> from a claude command line.
func extractSessionID(cmd string) string {
	toks := strings.Fields(cmd)
	for i, tok := range toks {
		for _, pref := range []string{"--resume=", "--session-id="} {
			if val, ok := strings.CutPrefix(tok, pref); ok && val != "" {
				return val
			}
		}
		if (tok == "--resume" || tok == "--session-id") && i+1 < len(toks) && toks[i+1] != "" {
			return toks[i+1]
		}
	}
	return ""
}

// ProcName returns the short executable name of a process command line.
func ProcName(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return "process"
	}
	// Handle macOS app bundle paths with spaces, e.g. "/Applications/T3 Code (Beta).app/Contents/MacOS/T3 Code (Beta) ..."
	if idx := strings.Index(cmd, ".app/Contents/MacOS/"); idx >= 0 {
		rest := cmd[idx+len(".app/Contents/MacOS/"):]
		if flag := strings.Index(rest, " --"); flag > 0 {
			rest = rest[:flag]
		}
		if arg := strings.Index(rest, " /"); arg > 0 {
			rest = rest[:arg]
		}
		return strings.TrimSpace(rest)
	}
	tok := cmd
	if i := strings.IndexAny(cmd, " \t"); i > 0 {
		tok = cmd[:i]
	}
	base := filepath.Base(tok)
	base = strings.TrimPrefix(base, "-")
	if base == "" {
		return "process"
	}
	return base
}

func isT3Server(cmd string) bool {
	return strings.Contains(cmd, "apps/server/dist/bin.mjs") ||
		strings.Contains(cmd, "t3-server") ||
		strings.Contains(cmd, "t3code-server")
}

func isT3Helper(cmd string) bool {
	return strings.Contains(cmd, "T3 Code") && strings.Contains(cmd, "Helper")
}

func isT3App(cmd string) bool {
	return strings.Contains(cmd, "T3 Code") && !isT3Helper(cmd)
}

// isT3Watchdog matches T3's per-agent `/bin/sh` cleanup child (spike-guard.md), which kills the agent's group
// when T3 closes its fd; it is never a stop target.
func isT3Watchdog(cmd string) bool {
	return strings.Contains(cmd, "trap '' TERM") && strings.Contains(cmd, "kill -TERM 0")
}

// isT3Proc matches any of T3's own processes: never a stop target or a group member (plan 2.5).
func isT3Proc(cmd string) bool {
	return isT3Server(cmd) || isT3App(cmd) || isT3Helper(cmd) || isT3Watchdog(cmd)
}

// isTmux matches a tmux server by P_comm (on `ps`, argv's first word): `K` is never offered on it or under it.
func isTmux(p Proc) bool { return filepath.Base(p.Comm) == "tmux" }

// pickTop returns the biggest process in a chat's tree that is neither the agent nor T3's watchdog (plan 2.2).
func pickTop(tree []Proc, agent int) Proc {
	var top Proc
	for _, p := range tree {
		if p.PID != agent && !isT3Watchdog(p.Cmd) && p.MemBytes >= top.MemBytes {
			top = p
		}
	}
	return top
}

func isClaudeCmd(cmd string) bool {
	return ProcName(cmd) == "claude"
}

func isCodexServer(cmd string) bool {
	return ProcName(cmd) == "codex" && strings.Contains(cmd, "app-server")
}

// Guard returns per-chat memory and CPU summaries for this machine (plan 2.2, 2.3).
func (l *local) Guard(ctx context.Context, limit uint64) ([]ChatLoad, error) {
	if limit == 0 {
		limit = 16 << 30
	}
	g := l.sampler()
	g.sampleMu.Lock()
	defer g.sampleMu.Unlock()
	if nowT := g.clock(); !g.lastAt.IsZero() && g.lastLimit == limit && nowT.Sub(g.lastAt) >= 0 && nowT.Sub(g.lastAt) < guardReuse {
		return slices.Clone(g.last), nil
	}
	var loads []ChatLoad
	var err error
	if g.osName() == "linux" {
		loads, err = l.guardLinux(ctx, g, limit)
	} else {
		loads, err = l.guardDarwin(ctx, g, limit)
	}
	LogGuardError(err)
	if err == nil {
		l.fillTitles(ctx, g, loads)
	}
	for i := range loads {
		if id, ok := strings.CutPrefix(loads[i].ThreadID, ownChatPrefix); ok {
			loads[i].ThreadID, loads[i].Own = id, true
		}
	}
	if err == nil && ctx.Err() == nil { // a failed or cancelled sample is that caller's, never shared
		g.last, g.lastAt, g.lastLimit = slices.Clone(loads), g.clock(), limit
	}
	return loads, err
}

// fillTitles names each chat from T3's threads table, so the UI never shows a raw thread id for a chat whose
// project is not open or that is on another machine (QA S2 r1 #2). Each answer, an empty title too, is kept for
// titleTTL, so a renamed chat is read again and an untitled one does not open T3's database every tick.
func (l *local) fillTitles(ctx context.Context, g *guardSampler, loads []ChatLoad) {
	nowT := g.clock()
	g.mu.Lock()
	if g.titleCache == nil {
		g.titleCache = map[string]cachedStr{}
	}
	var miss, ownMiss []any
	for i := range loads {
		id := loads[i].ThreadID
		if c, ok := g.titleCache[id]; ok && nowT.Sub(c.at) < titleTTL {
			loads[i].Title = c.val
		} else if own, ok := strings.CutPrefix(id, ownChatPrefix); ok {
			ownMiss = append(ownMiss, own)
		} else if id != "" {
			miss = append(miss, id)
		}
	}
	g.mu.Unlock()
	if len(miss)+len(ownMiss) == 0 {
		return
	}
	got := map[string]string{}
	if len(miss) > 0 {
		if db, err := l.openDB(); err == nil {
			readTitles(ctx, db, `select thread_id, coalesce(title, '') from orchestration_v2_projection_threads where thread_id in`, "", miss, got)
			db.Close()
		}
	}
	// Own chats: the runner's store, read only; never the client, so a Guard tick never starts serve.
	if root := ownRoot(); len(ownMiss) > 0 && root != "" {
		dsn := (&url.URL{Scheme: "file", Path: filepath.Join(root, "state.sqlite"), RawQuery: "mode=ro"}).String()
		if db, err := sql.Open("sqlite", dsn); err == nil {
			readTitles(ctx, db, `select id, title from chats where id in`, ownChatPrefix, ownMiss, got)
			db.Close()
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, id := range miss {
		g.titleCache[id.(string)] = cachedStr{val: got[id.(string)], at: nowT}
	}
	for _, id := range ownMiss {
		g.titleCache[ownChatPrefix+id.(string)] = cachedStr{val: got[ownChatPrefix+id.(string)], at: nowT}
	}
	for i := range loads {
		if loads[i].Title == "" {
			loads[i].Title = g.titleCache[loads[i].ThreadID].val
		}
	}
}

// readTitles runs query (ending "in") for ids and puts each title in got under prefix+id; any error leaves them out.
func readTitles(ctx context.Context, db *sql.DB, query, prefix string, ids []any, got map[string]string) {
	rows, err := db.QueryContext(ctx, query+` (?`+strings.Repeat(",?", len(ids)-1)+`)`, ids...)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, t string
		if rows.Scan(&id, &t) == nil {
			got[prefix+id] = cleanText(t)
		}
	}
}

// ---- Guard's own copy of T3's resource monitor (plan 2.3 fallback, research/spike-guard.md §1) ----

var errNoT3Monitor = errors.New("T3's resource monitor is not running here")

const monitorWait = 3 * time.Second

// monProc is one process of a monitor snapshot (private protocol v3); pgid, uid and zombie state come from sysctl.
type monProc struct {
	PID           int     `json:"pid"`
	PPID          int     `json:"ppid"`
	Command       string  `json:"command"`
	CPUPercent    float64 `json:"cpuPercent"`
	ResidentBytes uint64  `json:"residentBytes"`
}

type monMsg struct {
	Version   int       `json:"version"`
	Type      string    `json:"type"`
	RequestID string    `json:"requestId"`
	Processes []monProc `json:"processes"`
}

type t3Monitor struct {
	root      int
	rootStart time.Time
	cmd       *exec.Cmd
	in        io.WriteCloser
	lines     chan []byte
	seq       int
	ext       string // the externalProcesses last configured, as JSON
}

// t3Mon is one of T3's own resource monitors: its parent (a T3 server) and its binary.
type t3Mon struct {
	root      int
	rootStart time.Time
	exe       string
}

// guardMon holds this tec-h's monitor copies, one per T3 server; each lives as long as tec-h and exits when its
// stdin closes.
var guardMon struct {
	sync.Mutex
	ms     map[int]*t3Monitor  // by T3 server pid
	want   map[int]t3Mon       // T3 servers found by the last look
	scanAt time.Time           // when to look for T3's monitors again
	env    map[envKey]envEntry // guardEnv (plan 2.2b): one environment read per orphan, shared by both paths
}

type envKey struct {
	pid   int
	start time.Time
	comm  string // an exec keeps pid and start but changes comm, which forces a new read
}

// envEntry is one environment read: the command, for the candidate exclusions, T3CODE_THREAD_ID or "", and
// whether no environment could be read at all (hidden: an Apple program, plan 2.2b Hidden-env orphans).
type envEntry struct {
	cmd, tid string
	hidden   bool
}

// Test seams: the sysctl table, the lookup of T3's monitors, the command that starts a copy and the
// kern.procargs2 reader.
var (
	kinfoRead    = kinfoProcs
	findMonitors = t3Monitors
	monitorCmd   = func(exe string) *exec.Cmd { return exec.Command(exe) }
	readProcArgs = procArgs
)

// startT3Monitor starts cmd, checks its hello is protocol 3 and points it at T3's server (root).
func startT3Monitor(cmd *exec.Cmd, root int, rootStart time.Time) (*t3Monitor, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	m := &t3Monitor{root: root, rootStart: rootStart, cmd: cmd, in: in, lines: make(chan []byte, 8)}
	go func() {
		r := bufio.NewReaderSize(out, 1<<16)
		for {
			b, err := r.ReadBytes('\n')
			if len(b) > 0 {
				m.lines <- b
			}
			if err != nil {
				close(m.lines)
				return
			}
		}
	}()
	hello, err := m.next(context.Background(), func(x monMsg) bool { return x.Type == "hello" })
	if err == nil && hello.Version != 3 {
		err = fmt.Errorf("t3-resource-monitor speaks protocol %d, not 3", hello.Version)
	}
	if err == nil {
		err = m.configure(nil)
	}
	if err != nil {
		m.close()
		return nil, err
	}
	return m, nil
}

// configure points the copy at T3's server plus ext, pids outside T3's tree to sample too (orphans); it is
// sent again only when ext changes.
func (m *t3Monitor) configure(ext []int) error {
	type extProc struct {
		PID int `json:"pid"`
	}
	es := make([]extProc, len(ext))
	for i, p := range ext {
		es[i] = extProc{p}
	}
	b, _ := json.Marshal(es)
	if m.ext == string(b) {
		return nil
	}
	m.ext = string(b)
	return m.send(map[string]any{"version": 3, "type": "configure", "rootPid": m.root, "sampleIntervalMs": 0, "externalProcesses": es})
}

func (m *t3Monitor) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = m.in.Write(append(b, '\n'))
	return err
}

func (m *t3Monitor) next(ctx context.Context, want func(monMsg) bool) (monMsg, error) {
	t := time.NewTimer(monitorWait)
	defer t.Stop()
	for {
		select {
		case b, ok := <-m.lines:
			if !ok {
				return monMsg{}, errors.New("t3-resource-monitor exited")
			}
			var x monMsg
			if json.Unmarshal(b, &x) == nil && want(x) {
				return x, nil
			}
		case <-t.C:
			return monMsg{}, errors.New("t3-resource-monitor did not answer")
		case <-ctx.Done():
			return monMsg{}, ctx.Err()
		}
	}
}

func (m *t3Monitor) sample(ctx context.Context) ([]monProc, error) {
	m.seq++
	id := strconv.Itoa(m.seq)
	if err := m.send(map[string]any{"version": 3, "type": "sampleNow", "requestId": id}); err != nil {
		return nil, err
	}
	x, err := m.next(ctx, func(x monMsg) bool { return x.Type == "snapshot" && x.RequestID == id })
	if err != nil {
		return nil, err
	}
	if x.Version != 3 {
		return nil, fmt.Errorf("t3-resource-monitor snapshot protocol %d, not 3", x.Version)
	}
	return x.Processes, nil
}

func (m *t3Monitor) close() {
	m.in.Close()
	done := make(chan struct{})
	go func() {
		for range m.lines { // drain so the reader reaches EOF
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		m.cmd.Process.Kill()
		<-done
	}
	m.cmd.Wait()
}

// mergeMonitor gives the monitor's processes the sysctl fields (pgid, uid, start); a zombie, or a pid that
// ended or was reused between the two reads, is dropped. The merged row also goes back into all, because the
// group check reads commands (T3's watchdog) from it.
func mergeMonitor(snap []monProc, all map[int]Proc) []Proc {
	out := make([]Proc, 0, len(snap))
	for _, s := range snap {
		k, ok := all[s.PID]
		if !ok || k.Stat == "Z" || k.PPID != s.PPID {
			continue
		}
		k.MemBytes, k.CPU, k.Cmd = s.ResidentBytes, s.CPUPercent, cleanText(s.Command)
		all[s.PID] = k
		out = append(out, k)
	}
	return out
}

// orphansUnder lists this user's live orphans (ppid 1) whose process group leader is a live strict descendant
// of root: plan 2.2's orphan (`cmd &` from a tool shell that exited), which T3's tree no longer holds.
func orphansUnder(all map[int]Proc, root, uid int) []int {
	var out []int
	for _, p := range all {
		if p.PPID != 1 || p.Stat == "Z" || p.UID != uid || p.PGID == p.PID {
			continue
		}
		if l, ok := all[p.PGID]; ok && l.Stat != "Z" && isStrictDescendant(all, l.PID, root) {
			out = append(out, p.PID)
		}
	}
	sort.Ints(out)
	return out
}

// isOrphanOf reports whether p is one of uid's live orphans (ppid 1, pid > 1): plan 2.2b's candidates before
// the exclusions that need a command.
func isOrphanOf(p Proc, uid int) bool {
	return p.PID > 1 && p.PPID == 1 && p.UID == uid && !strings.HasPrefix(p.Stat, "Z")
}

// parseProcArgs splits kern.procargs2: argc (int32), the path, NUL padding, argc argv strings, then the
// environment up to the first empty string. The environment starts only after exactly argc strings, so an argv
// word never reads as it. macOS gives no environment for Apple's own programs.
func parseProcArgs(b []byte) (exe, args string, env []string) {
	if len(b) < 5 {
		return "", "", nil
	}
	argc := int(int32(b[0]) | int32(b[1])<<8 | int32(b[2])<<16 | int32(b[3])<<24)
	parts := bytes.Split(b[4:], []byte{0})
	i := 1
	for i < len(parts) && len(parts[i]) == 0 {
		i++
	}
	var argv []string
	for ; i < len(parts) && len(argv) < argc; i++ {
		argv = append(argv, string(parts[i]))
	}
	for ; i < len(parts) && len(parts[i]) > 0; i++ {
		env = append(env, string(parts[i]))
	}
	return string(parts[0]), strings.Join(argv, " "), env
}

// threadIDOf is the chat id in env: TEC_H_CHAT_ID (marked with ownChatPrefix) before T3CODE_THREAD_ID.
func threadIDOf(env []string) string {
	t3, found := "", false
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "TEC_H_CHAT_ID="); ok && v != "" {
			return ownChatPrefix + v
		}
		if v, ok := strings.CutPrefix(kv, "T3CODE_THREAD_ID="); ok && !found {
			t3, found = v, true
		}
	}
	return t3
}

func envKeyOf(p Proc) envKey { return envKey{p.PID, p.Start, p.Comm} }

// leaderlessEnv returns guardEnv's entry for each candidate, reading the ones not cached: in-process from
// kern.procargs2, all at once (psEnv nil), or on the `ps` fallback with one `ps -E` of at most 64, newest first,
// so a fresh runaway is read in its first tick. Entries whose process is not in all are dropped first.
// guardMon must be held.
func leaderlessEnv(ctx context.Context, all map[int]Proc, cands []Proc, psEnv func(context.Context, []int) (string, error)) map[int]envEntry {
	if guardMon.env == nil {
		guardMon.env = map[envKey]envEntry{}
	}
	for k := range guardMon.env {
		if p, ok := all[k.pid]; !ok || !p.Start.Equal(k.start) || p.Comm != k.comm {
			delete(guardMon.env, k)
		}
	}
	out := make(map[int]envEntry, len(cands))
	var unread []Proc
	for _, p := range cands {
		if e, ok := guardMon.env[envKeyOf(p)]; ok {
			out[p.PID] = e
		} else {
			unread = append(unread, p)
		}
	}
	if psEnv == nil {
		for _, p := range unread {
			_, args, env := readProcArgs(p.PID)
			e := envEntry{cleanText(args), threadIDOf(env), len(env) == 0}
			guardMon.env[envKeyOf(p)], out[p.PID] = e, e
		}
		return out
	}
	if len(unread) == 0 {
		return out
	}
	sort.Slice(unread, func(i, j int) bool { return unread[i].Start.After(unread[j].Start) })
	unread = unread[:min(len(unread), 64)]
	pids := make([]int, len(unread))
	cmds := make(map[int]string, len(unread))
	for i, p := range unread {
		pids[i], cmds[p.PID] = p.PID, p.Cmd
	}
	text, err := psEnv(ctx, pids)
	if err != nil {
		return out
	}
	ids, readable := parsePSEnv(text, cmds)
	for _, p := range unread {
		e := envEntry{p.Cmd, ids[p.PID], !readable[p.PID]}
		guardMon.env[envKeyOf(p)], out[p.PID] = e, e
	}
	return out
}

// rootAbove returns roots' value for the first of roots on pid's ppid chain (pid itself excluded); false when
// the chain reaches pid 1, leaves the table or meets one of agents first.
func rootAbove(all map[int]Proc, pid int, roots map[int]int, agents map[int]bool) (int, bool) {
	cur := all[pid].PPID
	for n := 0; cur > 1 && n < len(all); n++ {
		if v, ok := roots[cur]; ok {
			return v, true
		}
		if agents[cur] {
			return 0, false
		}
		cur = all[cur].PPID
	}
	return 0, false
}

// idCarriers lists the candidates whose environment holds a thread id, and the hidden-env candidates (not T3's)
// with a descendant that holds one, plus uid's live strict descendants of them: plan 2.2b's externalProcesses,
// sent before any chat is mapped. guardMon must be held.
func idCarriers(ctx context.Context, all map[int]Proc, envs map[int]envEntry, uid int) []int {
	roots, hidden := map[int]int{}, map[int]int{}
	for pid, e := range envs {
		if e.tid != "" {
			roots[pid] = pid
		} else if e.hidden && !isT3Proc(e.cmd) {
			hidden[pid] = pid
		}
	}
	if len(hidden) > 0 {
		var sub []Proc
		for _, p := range all {
			if _, below := rootAbove(all, p.PID, hidden, nil); below && p.UID == uid && p.Stat != "Z" {
				sub = append(sub, p)
			}
		}
		for pid, e := range leaderlessEnv(ctx, all, sub, nil) {
			if h, _ := rootAbove(all, pid, hidden, nil); e.tid != "" {
				roots[h] = h
			}
		}
	}
	if len(roots) == 0 {
		return nil
	}
	var out []int
	for _, p := range all {
		_, carrier := roots[p.PID]
		if !carrier && (p.UID != uid || p.Stat == "Z") {
			continue
		}
		if _, below := rootAbove(all, p.PID, roots, nil); carrier || below {
			out = append(out, p.PID)
		}
	}
	return out
}

// sampleT3Monitor reads every T3 server's tree, plus the orphans of its groups, from Guard's monitor copies,
// and every process from sysctl. errNoT3Monitor (or any copy's error) means this tick uses `ps`.
func sampleT3Monitor(ctx context.Context) ([]Proc, map[int]Proc, error) {
	guardMon.Lock()
	defer guardMon.Unlock()
	all, err := kinfoRead()
	if err != nil {
		return nil, nil, err
	}
	if guardMon.ms == nil {
		guardMon.ms = map[int]*t3Monitor{}
	}
	for root, m := range guardMon.ms {
		if r, ok := all[root]; !ok || !r.Start.Equal(m.rootStart) { // T3 quit or restarted: look again now
			m.close()
			delete(guardMon.ms, root)
			guardMon.scanAt = time.Time{}
		}
	}
	if !now().Before(guardMon.scanAt) {
		guardMon.scanAt = now().Add(30 * time.Second)
		guardMon.want = map[int]t3Mon{}
		for _, t := range findMonitors() {
			guardMon.want[t.root] = t
			if _, ok := guardMon.ms[t.root]; ok {
				continue
			}
			if m, err := startT3Monitor(monitorCmd(t.exe), t.root, t.rootStart); err == nil {
				guardMon.ms[t.root] = m
			}
		}
	}
	if len(guardMon.ms) == 0 {
		return nil, nil, errNoT3Monitor
	}
	for root := range guardMon.want {
		if _, ok := guardMon.ms[root]; !ok && all[root].PID != 0 {
			return nil, nil, errNoT3Monitor // a running T3 server without a copy: `ps` sees all of it
		}
	}
	var procs []Proc
	seen := map[int]bool{}
	uid := os.Getuid()
	// Orphans carrying a thread id (plan 2.2b) go to one copy only, the lowest root's.
	var cands []Proc
	lowest := 0
	for _, p := range all {
		if isOrphanOf(p, uid) {
			cands = append(cands, p)
		}
	}
	carried := idCarriers(ctx, all, leaderlessEnv(ctx, all, cands, nil), uid)
	for root := range guardMon.ms {
		if lowest == 0 || root < lowest {
			lowest = root
		}
	}
	for root, m := range guardMon.ms {
		ext := orphansUnder(all, root, uid)
		if root == lowest && len(carried) > 0 {
			ext = append(ext, carried...)
			sort.Ints(ext)
			ext = slices.Compact(ext)
		}
		err := m.configure(ext)
		var snap []monProc
		if err == nil {
			snap, err = m.sample(ctx)
		}
		if err != nil {
			m.close()
			delete(guardMon.ms, root)
			return nil, nil, err
		}
		for _, p := range mergeMonitor(snap, all) {
			if !seen[p.PID] {
				seen[p.PID] = true
				procs = append(procs, p)
			}
		}
	}
	return procs, all, nil
}

// StopGuardMonitor ends Guard's monitor copies and waits for them, so the G6 bench counts their CPU as a child's.
func StopGuardMonitor() {
	guardMon.Lock()
	defer guardMon.Unlock()
	for root, m := range guardMon.ms {
		m.close()
		delete(guardMon.ms, root)
	}
	guardMon.want, guardMon.scanAt = nil, time.Time{}
}

// macProcs returns the processes Guard measures and every process by pid (for ancestry and group checks).
// It reads Guard's own copies of T3's resource monitor plus the sysctl table (plan 2.3 fallback after G6),
// and `ps` when they cannot be used (viaPS).
func (g *guardSampler) macProcs(ctx context.Context) (procs []Proc, all map[int]Proc, viaPS bool, err error) {
	if g.readMac != nil {
		procs, all, err = g.readMac(ctx)
		return procs, all, false, err
	}
	mon, runPS := g.sampleMonitor, g.runPS
	if runPS == nil {
		runPS = execPS
		if mon == nil {
			mon = sampleT3Monitor
		}
	}
	if mon != nil {
		if procs, all, err := mon(ctx); err == nil {
			return procs, all, false, nil
		}
	}
	raw, err := runPS(ctx)
	if err != nil {
		return nil, nil, true, err
	}
	procs = parsePS(raw)
	all = make(map[int]Proc, len(procs))
	for _, p := range procs {
		all[p.PID] = p
	}
	return procs, all, true, nil
}

func (l *local) guardDarwin(ctx context.Context, g *guardSampler, limit uint64) ([]ChatLoad, error) {
	procs, byPID, viaPS, err := g.macProcs(ctx)
	if err != nil {
		return nil, err
	}
	t3Servers := map[int]bool{}
	for _, p := range procs {
		if isT3Server(p.Cmd) {
			t3Servers[p.PID] = true
		}
	}

	// Identify candidate claude agents (child of T3 server when one exists; never child of another claude).
	var cand []Proc
	var codexRoots []Proc
	for _, p := range procs {
		if isCodexServer(p.Cmd) {
			codexRoots = append(codexRoots, p)
			continue
		}
		if !isClaudeCmd(p.Cmd) {
			continue
		}
		if len(t3Servers) > 0 && !t3Servers[p.PPID] {
			continue
		}
		if par, ok := byPID[p.PPID]; ok && isClaudeCmd(par.Cmd) {
			continue
		}
		cand = append(cand, p)
	}

	// Map new agent pids via cache -> ps -E -> DB fallback.
	agentThread := l.mapDarwinAgents(ctx, g, cand)

	// Build chat trees per mapped agent.
	allAgents := make(map[int]bool, len(agentThread))
	for pid := range agentThread {
		allAgents[pid] = true
	}

	nowT := g.clock()
	me := os.Getpid()
	uid := g.myUID()
	var loads []ChatLoad

	type chatTree struct {
		ag   Proc
		tid  string
		tree []Proc
	}
	var chats []chatTree
	placed := map[int]bool{}
	roots := map[int]int{} // a counted orphan -> its chat's index, for its descendants
	byTID := map[string]int{}
	for _, ag := range cand {
		tid := agentThread[ag.PID]
		if tid == "" {
			continue
		}
		// Collect tree: agent + strict descendants + orphans (ppid 1) whose pgid is a live strict descendant.
		// Exclude any other chat's agent and its descendants.
		var tree []Proc
		desc := map[int]bool{}
		for _, p := range procs {
			if p.PID == ag.PID {
				tree = append(tree, p)
				continue
			}
			if isStrictDescendantExcluding(byPID, p.PID, ag.PID, allAgents) {
				desc[p.PID] = true
				tree = append(tree, p)
			}
		}
		for _, p := range procs {
			if p.PID == ag.PID || desc[p.PID] || allAgents[p.PID] {
				continue
			}
			if p.PPID == 1 && desc[p.PGID] {
				tree = append(tree, p)
				roots[p.PID] = len(chats)
			}
		}
		for _, p := range tree {
			placed[p.PID] = true
		}
		if _, ok := byTID[tid]; !ok {
			byTID[tid] = len(chats)
		}
		chats = append(chats, chatTree{ag, tid, tree})
	}

	// Leaderless orphans (plan 2.2b): this user's other orphans count in the chat their own environment names.
	proven := map[int]int{}        // a proven hidden-env wrapper -> its chat (plan 2.5 wrapper pair)
	carrierTID := map[int]string{} // thread id read from each process under a hidden-env wrapper
	orphanRow := map[int]Proc{}    // each hidden-env wrapper's row
	if len(chats) > 0 {
		meAnc := ancestors(byPID, me)
		var orphans []Proc
		for _, p := range procs {
			if isOrphanOf(p, uid) && !placed[p.PID] && !allAgents[p.PID] && !meAnc[p.PID] {
				orphans = append(orphans, p)
			}
		}
		var psEnv func(context.Context, []int) (string, error)
		if viaPS {
			if psEnv = g.runPSEnv; psEnv == nil {
				psEnv = execPSEnv
			}
		}
		guardMon.Lock()
		envs := leaderlessEnv(ctx, byPID, orphans, psEnv)
		guardMon.Unlock()
		for _, p := range orphans {
			e := envs[p.PID]
			i, ok := byTID[e.tid]
			if !ok || isT3Server(e.cmd) || isT3Helper(e.cmd) || isT3App(e.cmd) || isT3Watchdog(e.cmd) {
				continue
			}
			chats[i].tree = append(chats[i].tree, p)
			placed[p.PID] = true
			roots[p.PID] = i
		}

		// Hidden-env orphans (plan 2.2b, r12): a wrapper whose environment macOS hides is attributed by its strict
		// same-uid descendants that carry a live chat's id (its carriers), never walking through an agent, tec-h's
		// ancestors or T3's processes. One chat named: the whole subtree counts there; more: each carrier's own.
		hidden := map[int]int{}
		for _, p := range orphans {
			if e := envs[p.PID]; e.hidden && !placed[p.PID] && !isT3Proc(e.cmd) {
				hidden[p.PID] = p.PID
				p.Cmd = cmp.Or(p.Cmd, e.cmd)
				orphanRow[p.PID] = p
			}
		}
		if len(hidden) > 0 {
			stop := map[int]bool{}
			for _, p := range procs {
				stop[p.PID] = allAgents[p.PID] || meAnc[p.PID] || isT3Proc(p.Cmd)
			}
			subs := map[int][]Proc{}
			var under []Proc
			for _, p := range procs {
				if placed[p.PID] || stop[p.PID] || p.UID != uid {
					continue
				}
				if h, ok := rootAbove(byPID, p.PID, hidden, stop); ok {
					subs[h] = append(subs[h], p)
					under = append(under, p)
				}
			}
			guardMon.Lock()
			denv := leaderlessEnv(ctx, byPID, under, psEnv)
			guardMon.Unlock()
			for h, sub := range subs {
				named := map[int]bool{}
				for _, q := range sub {
					carrierTID[q.PID] = denv[q.PID].tid
					if i, ok := byTID[denv[q.PID].tid]; ok {
						named[i] = true
					}
				}
				if len(named) > 1 {
					for _, q := range sub {
						if i, ok := byTID[denv[q.PID].tid]; ok {
							chats[i].tree = append(chats[i].tree, q)
							placed[q.PID] = true
							roots[q.PID] = i
						}
					}
					continue
				}
				for i := range named {
					// Proof (2.2b, 2.5): not tmux, and every live descendant readable and naming this chat.
					ok := !isTmux(orphanRow[h])
					for _, q := range sub {
						ok = ok && !denv[q.PID].hidden && denv[q.PID].tid == chats[i].tid
					}
					if ok {
						proven[h] = i
					}
					chats[i].tree = append(chats[i].tree, orphanRow[h])
					chats[i].tree = append(chats[i].tree, sub...)
					placed[h] = true
					for _, q := range sub {
						placed[q.PID] = true
					}
				}
			}
		}
		// The strict descendants of a counted orphan (2.2 or 2.2b) count in its chat, never through an agent.
		for _, p := range procs {
			if placed[p.PID] || allAgents[p.PID] || p.UID != uid {
				continue
			}
			if i, ok := rootAbove(byPID, p.PID, roots, allAgents); ok {
				chats[i].tree = append(chats[i].tree, p)
			}
		}
	}

	for ci, c := range chats {
		ag, tid, tree := c.ag, c.tid, c.tree
		var memSum uint64
		var cpuSum float64
		for _, p := range tree {
			memSum += p.MemBytes
			cpuSum += p.CPU
		}
		top := pickTop(tree, ag.PID)
		var wrapper Proc // Top's proven hidden-env wrapper: `K` offers both (plan 2.5 wrapper pair)
		if w, ok := orphanAncestor(byPID, top.PID, allAgents); ok && top.PID > 0 && w != top.PID {
			if i, ok := proven[w]; ok && i == ci && carrierTID[top.PID] == tid {
				wrapper = orphanRow[w]
			}
		}

		// Footprint refinement (plan r6 §2.3): for chats over half their limit, replace Top's RSS with footprint.
		if !g.rssOnly && memSum > limit/2 && top.PID > 0 {
			if fpBytes, ok := g.cachedFootprint(ctx, top, nowT); ok {
				topRSS := top.MemBytes
				top.MemBytes = fpBytes
				if memSum >= topRSS {
					memSum = memSum - topRSS + fpBytes
				} else {
					memSum = fpBytes
				}
			}
		}

		over := memSum > limit
		if over {
			if top.PID > 0 {
				top.Cwd = g.cachedCwd(ctx, top, nowT)
			} else {
				ag.Cwd = g.cachedCwd(ctx, ag, nowT)
			}
		}

		var groupID, groupCount int
		if top.PID > 0 {
			if kind, id, cnt := groupDecision(byPID, ag.PID, top.PID, allAgents, me, uid, nil); kind == "group" {
				groupID, groupCount = id, cnt
			}
		}

		loads = append(loads, ChatLoad{
			ThreadID:   tid,
			AgentPID:   ag.PID,
			MemBytes:   memSum,
			CPU:        cpuSum,
			Top:        top,
			Over:       over,
			Agent:      ag,
			GroupID:    groupID,
			GroupCount: groupCount,
			RSSOnly:    g.rssOnly,
			Wrapper:    wrapper,
			Via:        topVia(byPID, top, ag.PID, allAgents, wrapper, orphanRow, proven, ci, carrierTID[top.PID] == tid),
		})
	}

	// Codex machine-level total (Q-G2 A: no per-chat attribution; sum shared app-server trees).
	if len(codexRoots) > 0 {
		seen := map[int]bool{}
		var memSum uint64
		var cpuSum float64
		for _, root := range codexRoots {
			for _, p := range procs {
				if seen[p.PID] {
					continue
				}
				if p.PID == root.PID || isStrictDescendant(byPID, p.PID, root.PID) {
					seen[p.PID] = true
					memSum += p.MemBytes
					cpuSum += p.CPU
				}
			}
		}
		if memSum > 0 || cpuSum > 0 {
			loads = append(loads, ChatLoad{
				MemBytes: memSum,
				CPU:      cpuSum,
				Over:     memSum > limit,
				RSSOnly:  g.rssOnly,
				Codex:    true,
			})
		}
	}

	sort.Slice(loads, func(i, j int) bool {
		if loads[i].Codex != loads[j].Codex {
			return !loads[i].Codex
		}
		return loads[i].ThreadID < loads[j].ThreadID
	})
	return loads, nil
}

func (l *local) mapDarwinAgents(ctx context.Context, g *guardSampler, cand []Proc) map[int]string {
	g.mu.Lock()
	if g.threadCache == nil {
		g.threadCache = map[pidStart]string{}
	}
	res := map[int]string{}
	var uncached []Proc
	liveKeys := map[pidStart]bool{}
	for _, p := range cand {
		k := pidStart{p.PID, p.Start}
		liveKeys[k] = true
		if tid, ok := g.threadCache[k]; ok {
			res[p.PID] = tid
		} else {
			uncached = append(uncached, p)
		}
	}
	// Evict dead agent pids from cache.
	for k := range g.threadCache {
		if !liveKeys[k] {
			delete(g.threadCache, k)
		}
	}
	g.mu.Unlock()

	if len(uncached) == 0 {
		return res
	}

	pids := make([]int, len(uncached))
	cmds := make(map[int]string, len(uncached))
	for i, p := range uncached {
		pids[i] = p.PID
		cmds[p.PID] = p.Cmd
	}
	runPSEnv := g.runPSEnv
	if runPSEnv == nil {
		runPSEnv = execPSEnv
	}
	envMap := map[int]string{}
	if out, err := runPSEnv(ctx, pids); err == nil {
		envMap, _ = parsePSEnv(out, cmds)
	}

	var needDB []Proc
	for _, p := range uncached {
		if tid := envMap[p.PID]; tid != "" {
			res[p.PID] = tid
			g.mu.Lock()
			g.threadCache[pidStart{p.PID, p.Start}] = tid
			g.mu.Unlock()
		} else {
			needDB = append(needDB, p)
		}
	}

	if len(needDB) > 0 {
		dbMap := l.lookupNativeThreads(ctx, needDB)
		g.mu.Lock()
		for _, p := range needDB {
			if tid := dbMap[p.PID]; tid != "" {
				res[p.PID] = tid
				g.threadCache[pidStart{p.PID, p.Start}] = tid
			}
		}
		g.mu.Unlock()
	}
	return res
}

func (l *local) lookupNativeThreads(ctx context.Context, procs []Proc) map[int]string {
	out := map[int]string{}
	db, err := l.openDB()
	if err != nil {
		return out
	}
	defer db.Close()
	for _, p := range procs {
		sid := extractSessionID(p.Cmd)
		if sid == "" {
			continue
		}
		var tid string
		err := db.QueryRowContext(ctx,
			`select thread_id from orchestration_v2_projection_provider_threads where json_extract(payload_json,'$.nativeThreadRef.nativeId') = ? limit 1`,
			sid).Scan(&tid)
		if err == nil && tid != "" {
			out[p.PID] = tid
		}
	}
	return out
}

func (g *guardSampler) cachedFootprint(ctx context.Context, p Proc, nowT time.Time) (uint64, bool) {
	k := pidStart{p.PID, p.Start}
	g.mu.Lock()
	if g.fpCache == nil {
		g.fpCache = map[pidStart]cachedMem{}
	}
	if c, ok := g.fpCache[k]; ok && nowT.Sub(c.at) < footprintTTL {
		g.mu.Unlock()
		return c.bytes, true
	}
	g.mu.Unlock()

	runFP := g.runFootprint
	if runFP == nil {
		runFP = execFootprint
	}
	out, err := runFP(ctx, p.PID)
	if err != nil {
		return 0, false
	}
	bytes, ok := parseFootprint(out)
	if !ok {
		return 0, false
	}
	g.mu.Lock()
	g.fpCache[k] = cachedMem{bytes: bytes, at: nowT}
	g.mu.Unlock()
	return bytes, true
}

func (g *guardSampler) cachedCwd(ctx context.Context, p Proc, nowT time.Time) string {
	k := pidStart{p.PID, p.Start}
	g.mu.Lock()
	if g.cwdCache == nil {
		g.cwdCache = map[pidStart]cachedStr{}
	}
	if c, ok := g.cwdCache[k]; ok && nowT.Sub(c.at) < cwdTTL {
		g.mu.Unlock()
		return c.val
	}
	g.mu.Unlock()

	runCwd := g.runCwd
	if runCwd == nil {
		if g.osName() == "linux" {
			runCwd = func(_ context.Context, pid int) string {
				root := g.procRoot
				if root == "" {
					root = "/proc"
				}
				dst, err := os.Readlink(filepath.Join(root, strconv.Itoa(pid), "cwd"))
				if err != nil {
					return ""
				}
				return cleanText(dst)
			}
		} else {
			runCwd = execCwdMac
		}
	}
	val := runCwd(ctx, p.PID)
	g.mu.Lock()
	g.cwdCache[k] = cachedStr{val: val, at: nowT}
	g.mu.Unlock()
	return val
}

// ---- Linux cgroup v2 + /proc reader (plan 2.1, 2.2) ----

func (l *local) guardLinux(ctx context.Context, g *guardSampler, limit uint64) ([]ChatLoad, error) {
	cgRoot := g.cgroupRoot
	if cgRoot == "" {
		uid := os.Getuid()
		cgRoot = fmt.Sprintf("/sys/fs/cgroup/user.slice/user-%d.slice/user@%d.service/app.slice", uid, uid)
	}
	procRoot := g.procRoot
	if procRoot == "" {
		procRoot = "/proc"
	}

	if _, err := os.Stat(cgRoot); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	btime := g.readBootTime(procRoot)
	nowT := g.clock()
	me := os.Getpid()
	uid := g.myUID()

	// the remote machine nests the scopes as app-t3code.slice/app-t3code-agents.slice/app-t3code-agents-<id>.slice/t3code-*.scope;
	// walk only T3's slices so a changed nesting is still found.
	// T3 without app-t3code-agents.slice is no chats: systemd may drop that implicit slice once the last chat ends.
	var claudeScopes, codexScopes []string
	err := filepath.WalkDir(cgRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) { // a scope that ended mid-walk
				return nil
			}
			return walkErr
		}
		if !d.IsDir() || path == cgRoot {
			return nil
		}
		name := d.Name()
		switch {
		case strings.HasPrefix(name, "t3code-claude-") && strings.HasSuffix(name, ".scope"):
			claudeScopes = append(claudeScopes, path)
		case strings.HasPrefix(name, "t3code-codex-") && strings.HasSuffix(name, ".scope"):
			codexScopes = append(codexScopes, path)
		case strings.HasPrefix(name, "app-t3code"):
			return nil
		}
		return fs.SkipDir
	})
	if err != nil {
		return nil, err
	}

	var loads []ChatLoad
	for _, scope := range claudeScopes {
		cl, ok := l.readLinuxScope(ctx, g, procRoot, scope, btime, nowT, limit, me, uid)
		if ok {
			loads = append(loads, cl)
		}
	}

	if len(codexScopes) > 0 {
		var memSum uint64
		var cpuSum float64
		for _, scope := range codexScopes {
			mem := readUintFile(filepath.Join(scope, "memory.current")) + readUintFile(filepath.Join(scope, "memory.swap.current"))
			pids, _ := readScopeProcs(scope)
			var cpu float64
			for pid := range pids {
				if p, ticks, ok := readLinuxProc(procRoot, pid, btime); ok {
					cpu += g.linuxCPU(p, ticks, nowT)
				}
			}
			memSum += mem
			cpuSum += cpu
		}
		if memSum > 0 || cpuSum > 0 {
			loads = append(loads, ChatLoad{
				MemBytes: memSum,
				CPU:      cpuSum,
				Over:     memSum > limit,
				Codex:    true,
			})
		}
	}

	sort.Slice(loads, func(i, j int) bool {
		if loads[i].Codex != loads[j].Codex {
			return !loads[i].Codex
		}
		return loads[i].ThreadID < loads[j].ThreadID
	})
	return loads, nil
}

func (l *local) readLinuxScope(ctx context.Context, g *guardSampler, procRoot, scope string, btime int64, nowT time.Time, limit uint64, me, uid int) (ChatLoad, bool) {
	pidSet, err := readScopeProcs(scope)
	if err != nil || len(pidSet) == 0 {
		return ChatLoad{}, false
	}
	memCurrent := readUintFile(filepath.Join(scope, "memory.current"))
	memSwap := readUintFile(filepath.Join(scope, "memory.swap.current"))
	totalMem := memCurrent + memSwap

	byPID := map[int]Proc{}
	comms := map[int]string{}
	var cpuSum float64
	for pid := range pidSet {
		p, ticks, ok := readLinuxProc(procRoot, pid, btime)
		if !ok {
			continue
		}
		p.CPU = g.linuxCPU(p, ticks, nowT)
		cpuSum += p.CPU
		byPID[pid] = p
		comms[pid] = readProcComm(procRoot, pid)
	}
	if len(byPID) == 0 {
		return ChatLoad{}, false
	}

	// Identify AgentPID (plan r6 §2.2 / 2.d): live pid in cgroup.procs whose ppid is outside the scope,
	// preferring comm "claude" if more than one.
	agentPID := 0
	var leaders []int
	for pid, p := range byPID {
		if !pidSet[p.PPID] {
			leaders = append(leaders, pid)
		}
	}
	sort.Ints(leaders)
	for _, pid := range leaders {
		if comms[pid] == "claude" || ProcName(byPID[pid].Cmd) == "claude" {
			agentPID = pid
			break
		}
	}
	if agentPID == 0 && len(leaders) > 0 {
		agentPID = leaders[0]
	}
	if agentPID == 0 {
		return ChatLoad{}, false
	}

	ag := byPID[agentPID]
	tid := readProcEnvironVar(procRoot, agentPID, "T3CODE_THREAD_ID")
	if own := readProcEnvironVar(procRoot, agentPID, "TEC_H_CHAT_ID"); own != "" {
		tid = ownChatPrefix + own
	}
	if tid == "" {
		if m := l.lookupNativeThreads(ctx, []Proc{ag}); m[agentPID] != "" {
			tid = m[agentPID]
		}
	}
	if tid == "" {
		return ChatLoad{}, false
	}

	tree := make([]Proc, 0, len(byPID))
	for _, p := range byPID {
		tree = append(tree, p)
	}
	sort.Slice(tree, func(i, j int) bool { return tree[i].PID < tree[j].PID })
	top := pickTop(tree, agentPID)

	over := totalMem > limit
	if over {
		if top.PID > 0 {
			top.Cwd = g.cachedCwd(ctx, top, nowT)
		} else {
			ag.Cwd = g.cachedCwd(ctx, ag, nowT)
		}
	}

	var groupID, groupCount int
	var via TopVia
	if top.PID > 0 {
		if kind, id, cnt := groupDecision(byPID, agentPID, top.PID, map[int]bool{agentPID: true}, me, uid, pidSet); kind == "group" {
			groupID, groupCount = id, cnt
		}
		if !isStrictDescendant(byPID, top.PID, agentPID) { // re-parented (e.g. to systemd --user), still in the scope
			via = TopVia{Kind: "scope"}
		}
	}

	return ChatLoad{
		ThreadID:   tid,
		AgentPID:   agentPID,
		MemBytes:   totalMem,
		CPU:        cpuSum,
		Top:        top,
		Over:       over,
		Agent:      ag,
		GroupID:    groupID,
		GroupCount: groupCount,
		ScopePath:  scope,
		Via:        via,
	}, true
}

func (g *guardSampler) readBootTime(procRoot string) int64 {
	g.mu.Lock()
	if g.bootTime != 0 {
		bt := g.bootTime
		g.mu.Unlock()
		return bt
	}
	g.mu.Unlock()
	b, err := os.ReadFile(filepath.Join(procRoot, "stat"))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "btime "); ok {
			if v, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64); err == nil {
				g.mu.Lock()
				g.bootTime = v
				g.mu.Unlock()
				return v
			}
		}
	}
	return 0
}

func (g *guardSampler) linuxCPU(p Proc, ticks uint64, nowT time.Time) float64 {
	const clkTck = 100.0
	k := pidStart{p.PID, p.Start}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cpuPrev == nil {
		g.cpuPrev = map[pidStart]cpuSample{}
	}
	prev, ok := g.cpuPrev[k]
	g.cpuPrev[k] = cpuSample{ticks: ticks, at: nowT}
	if !ok || ticks < prev.ticks {
		return 0
	}
	dt := nowT.Sub(prev.at).Seconds()
	if dt <= 0 {
		return 0
	}
	return 100.0 * float64(ticks-prev.ticks) / (clkTck * dt)
}

func readScopeProcs(scope string) (map[int]bool, error) {
	b, err := os.ReadFile(filepath.Join(scope, "cgroup.procs"))
	if err != nil {
		return nil, err
	}
	out := map[int]bool{}
	for _, line := range strings.Fields(string(b)) {
		if pid, err := strconv.Atoi(line); err == nil && pid > 0 {
			out[pid] = true
		}
	}
	return out, nil
}

func readUintFile(path string) uint64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func readLinuxProc(procRoot string, pid int, btime int64) (Proc, uint64, bool) {
	dir := filepath.Join(procRoot, strconv.Itoa(pid))
	statB, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return Proc{}, 0, false
	}
	s := string(statB)
	rp := strings.LastIndexByte(s, ')')
	if rp < 0 || rp+2 >= len(s) {
		return Proc{}, 0, false
	}
	comm := ""
	if lp := strings.IndexByte(s, '('); lp >= 0 && lp < rp {
		comm = s[lp+1 : rp]
	}
	fields := strings.Fields(s[rp+2:])
	if len(fields) < 20 {
		return Proc{}, 0, false
	}
	state := fields[0]
	if strings.HasPrefix(state, "Z") {
		return Proc{}, 0, false
	}
	ppid, _ := strconv.Atoi(fields[1])
	pgid, _ := strconv.Atoi(fields[2])
	utime, _ := strconv.ParseUint(fields[11], 10, 64)
	stime, _ := strconv.ParseUint(fields[12], 10, 64)
	startTicks, _ := strconv.ParseUint(fields[19], 10, 64)

	var start time.Time
	if btime > 0 {
		start = time.Unix(btime+int64(startTicks/100), 0).Local()
	}

	var uid int
	var rssKB, swapKB uint64
	if stB, err := os.ReadFile(filepath.Join(dir, "status")); err == nil {
		for _, line := range strings.Split(string(stB), "\n") {
			switch {
			case strings.HasPrefix(line, "Uid:"):
				if fs := strings.Fields(line); len(fs) >= 2 {
					uid, _ = strconv.Atoi(fs[1])
				}
			case strings.HasPrefix(line, "VmRSS:"):
				if fs := strings.Fields(line); len(fs) >= 2 {
					rssKB, _ = strconv.ParseUint(fs[1], 10, 64)
				}
			case strings.HasPrefix(line, "VmSwap:"):
				if fs := strings.Fields(line); len(fs) >= 2 {
					swapKB, _ = strconv.ParseUint(fs[1], 10, 64)
				}
			}
		}
	}

	cmd := comm
	if cmdB, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil && len(cmdB) > 0 {
		parts := bytes.Split(bytes.TrimRight(cmdB, "\x00"), []byte{0})
		var toks []string
		for _, p := range parts {
			if len(p) > 0 {
				toks = append(toks, string(p))
			}
		}
		if len(toks) > 0 {
			cmd = strings.Join(toks, " ")
		}
	}

	return Proc{
		PID:      pid,
		PPID:     ppid,
		PGID:     pgid,
		UID:      uid,
		Stat:     state,
		Start:    start,
		MemBytes: (rssKB + swapKB) * 1024,
		Cmd:      cleanText(cmd),
	}, utime + stime, true
}

func readProcComm(procRoot string, pid int) string {
	b, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return ""
	}
	s := string(b)
	lp := strings.IndexByte(s, '(')
	rp := strings.LastIndexByte(s, ')')
	if lp >= 0 && rp > lp {
		return s[lp+1 : rp]
	}
	return ""
}

func readProcEnvironVar(procRoot string, pid int, key string) string {
	b, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "environ"))
	if err != nil {
		return ""
	}
	prefix := key + "="
	var entries []string
	if bytes.ContainsRune(b, 0) {
		for _, part := range bytes.Split(b, []byte{0}) {
			entries = append(entries, string(part))
		}
	} else {
		entries = strings.Split(string(b), "\n")
	}
	for _, e := range entries {
		if val, ok := strings.CutPrefix(strings.TrimSpace(e), prefix); ok {
			return val
		}
	}
	return ""
}

// ---- Process tree & Stop rule (plan 2.5, 2.f) ----

func ancestors(procs map[int]Proc, pid int) map[int]bool {
	seen := map[int]bool{}
	for pid > 1 && !seen[pid] {
		seen[pid] = true
		p, ok := procs[pid]
		if !ok {
			break
		}
		pid = p.PPID
	}
	seen[pid] = true
	return seen
}

func isStrictDescendant(procs map[int]Proc, pid, agent int) bool {
	if pid == agent {
		return false
	}
	p, ok := procs[pid]
	if !ok {
		return false
	}
	return ancestors(procs, p.PPID)[agent]
}

// isStrictDescendantExcluding checks whether pid is a strict descendant of agent without passing through another agent.
func isStrictDescendantExcluding(procs map[int]Proc, pid, agent int, allAgents map[int]bool) bool {
	if pid == agent || allAgents[pid] {
		return false
	}
	seen := map[int]bool{pid: true}
	cur := pid
	for {
		p, ok := procs[cur]
		if !ok || p.PPID <= 1 {
			return false
		}
		if p.PPID == agent {
			return true
		}
		if allAgents[p.PPID] || seen[p.PPID] {
			return false
		}
		seen[p.PPID] = true
		cur = p.PPID
	}
}

func inChatTree(procs map[int]Proc, pid, agent int, linuxScope map[int]bool) bool {
	if pid == agent {
		return false
	}
	p, ok := procs[pid]
	if !ok {
		return false
	}
	if linuxScope != nil {
		return linuxScope[pid]
	}
	if isStrictDescendant(procs, pid, agent) {
		return true
	}
	// Mac: orphan (ppid 1) whose group leader is a live strict descendant of the agent.
	return p.PPID == 1 && isStrictDescendant(procs, p.PGID, agent)
}

func groupMemberValid(procs map[int]Proc, q, agent int, agents map[int]bool, meAnc, agAnc map[int]bool, uid int, linuxScope map[int]bool) bool {
	r, ok := procs[q]
	if !ok || q <= 1 || r.UID != uid || q == agent || agents[q] || agAnc[q] || meAnc[q] {
		return false
	}
	if isT3Watchdog(r.Cmd) || isT3Server(r.Cmd) || isT3App(r.Cmd) || isT3Helper(r.Cmd) { // plan r11 2.5: never a member
		return false
	}
	if linuxScope != nil {
		return linuxScope[q]
	}
	return isStrictDescendant(procs, q, agent) || (r.PPID == 1 && isStrictDescendant(procs, r.PGID, agent))
}

// orphanAncestor returns the first process on pid's ppid chain, pid included, whose ppid is 1; false when the
// chain passes through one of agents or leaves the table first.
func orphanAncestor(procs map[int]Proc, pid int, agents map[int]bool) (int, bool) {
	for n := 0; n <= len(procs); n++ {
		p, ok := procs[pid]
		if !ok || agents[pid] {
			return 0, false
		}
		if p.PPID == 1 {
			return pid, true
		}
		pid = p.PPID
	}
	return 0, false
}

// topVia says how top belongs to chat ci when it is not a strict descendant of the agent (see TopVia): hidden
// holds the hidden-env wrappers counted this tick, proven those that passed the proof (by chat), and carrier
// whether top's own environment names this chat.
func topVia(all map[int]Proc, top Proc, agent int, agents map[int]bool, wrapper Proc, hidden map[int]Proc, proven map[int]int, ci int, carrier bool) TopVia {
	if top.PID == 0 || isStrictDescendant(all, top.PID, agent) {
		return TopVia{}
	}
	for q, n := top.PID, 0; q > 1 && n <= len(all); q, n = all[q].PPID, n+1 {
		if isTmux(all[q]) {
			switch q {
			case top.PID:
				return TopVia{Kind: "tmux_server", PID: q}
			case top.PPID:
				return TopVia{Kind: "tmux_pane", PID: q}
			}
			return TopVia{Kind: "tmux_pane_prog", PID: q}
		}
	}
	o, ok := orphanAncestor(all, top.PID, agents)
	if !ok {
		return TopVia{}
	}
	if w, ok := hidden[o]; ok {
		name := ProcName(w.Cmd)
		i, isProven := proven[o]
		switch {
		case o == top.PID && isProven && i == ci:
			return TopVia{Kind: "wrapper"}
		case o == top.PID:
			return TopVia{Kind: "hidden"}
		case o == wrapper.PID:
			return TopVia{Kind: "pair", PID: o, Name: name}
		case carrier:
			return TopVia{Kind: "unproven", PID: o, Name: name}
		}
		return TopVia{Kind: "noncarrier", PID: o, Name: name}
	}
	switch {
	case o != top.PID:
		return TopVia{Kind: "child", PID: o, Name: ProcName(all[o].Cmd)}
	case isStrictDescendant(all, top.PGID, agent):
		return TopVia{Kind: "orphan22"}
	}
	return TopVia{Kind: "orphan"}
}

// userName is uid's login name, or the number when it has none.
func userName(uid int) string {
	if u, err := user.LookupId(strconv.Itoa(uid)); err == nil && u.Username != "" {
		return u.Username
	}
	return strconv.Itoa(uid)
}

// wrapperProven is plan 2.2b's proof for a hidden-env wrapper w (its uid, ppid 1, tec-h, T3 and tmux checks are the
// caller's): every live strict descendant has a readable environment naming tid, and there is at least one.
func wrapperProven(procs map[int]Proc, w int, tid string, readEnv func(int) (string, bool)) bool {
	n := 0
	for q := range procs {
		if !isStrictDescendant(procs, q, w) {
			continue
		}
		if id, ok := readEnv(q); !ok || id != tid {
			return false
		}
		n++
	}
	return n > 0
}

// t3OnChain reports whether one of T3's processes sits on pid's ppid chain strictly below its orphan ancestor o.
func t3OnChain(procs map[int]Proc, pid, o int) bool {
	for q := procs[pid].PPID; q != o && q > 1; q = procs[q].PPID {
		if isT3Proc(procs[q].Cmd) {
			return true
		}
	}
	return false
}

// groupDecision applies plan 2.5's one signal rule: signal the group only if every live member of target's
// process group passes the target test and the agent is not in the group; otherwise signal target's pid alone.
func groupDecision(procs map[int]Proc, agent, target int, agents map[int]bool, me, uid int, linuxScope map[int]bool) (kind string, id int, count int) {
	p, ok := procs[target]
	if !ok {
		return "", 0, 0
	}
	meAnc := ancestors(procs, me)
	agAnc := ancestors(procs, agent)
	if p.PGID <= 1 {
		return "pid", target, 1
	}
	var members []int
	allOK := true
	for q, r := range procs {
		if r.PGID != p.PGID {
			continue
		}
		members = append(members, q)
		if q == agent || !groupMemberValid(procs, q, agent, agents, meAnc, agAnc, uid, linuxScope) {
			allOK = false
		}
	}
	// A target alone in its group is signalled by pid: the same process, and one that joins later is not hit.
	if allOK && len(members) > 1 {
		return "group", p.PGID, len(members)
	}
	return "pid", target, 1
}

type stopDeps struct {
	me        int
	uid       int
	logPath   string
	readPS    func(context.Context) ([]Proc, error)
	readScope func(string) (map[int]bool, error)
	readEnv   func(int) (tid string, readable bool) // T3CODE_THREAD_ID from a process's own environment; readable false when macOS hides it
	kill      func(int, syscall.Signal) error
	wait      func(context.Context, time.Duration, func() bool)
	now       func() time.Time
}

func defaultStopDeps() stopDeps {
	return stopDeps{
		me:        os.Getpid(),
		uid:       os.Getuid(),
		logPath:   GuardLogPath(),
		readPS:    execPSStop,
		readScope: readScopeProcs,
		readEnv: func(pid int) (string, bool) {
			_, _, env := procArgs(pid)
			return strings.TrimPrefix(threadIDOf(env), ownChatPrefix), len(env) > 0
		},
		kill: syscall.Kill,
		wait: func(ctx context.Context, d time.Duration, gone func() bool) {
			deadline := time.NewTimer(d)
			defer deadline.Stop()
			tick := time.NewTicker(stopPoll)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-deadline.C:
					return
				case <-tick.C:
					if gone() {
						return
					}
				}
			}
		},
		now: now,
	}
}

// Stop executes plan 2.5's pre-signal re-check, SIGTERM, 5 s wait, pre-SIGKILL re-check, SIGKILL, and guard.log write.
func (l *local) Stop(ctx context.Context, req StopRequest) StopResult {
	return stopProcess(ctx, req, defaultStopDeps())
}

func stopProcess(ctx context.Context, req StopRequest, deps stopDeps) StopResult {
	if deps.now == nil {
		deps.now = now
	}
	if deps.logPath == "" {
		deps.logPath = GuardLogPath()
	}

	writeLog := func(sig, to, result string) string {
		line := formatGuardLog(deps.now(), req.Machine, req.ThreadID, req.Target, sig, to, result)
		appendGuardLog(deps.logPath, line)
		return line
	}

	// Defense in depth: refuse inside an agent session (plan global constraint, 2.g).
	if InAgentSession() {
		ll := writeLog("none", "none", "refused: "+StopInAgentMsg)
		return StopResult{
			Refused:    true,
			RefuseKind: "in_agent",
			StatusMsg:  StopInAgentMsg,
			LogLine:    ll,
		}
	}

	agentSet := map[int]bool{}
	for pid := range req.Agents {
		agentSet[pid] = true
	}
	if req.AgentPID > 0 {
		agentSet[req.AgentPID] = true
	}

	readState := func() (map[int]Proc, map[int]bool, error) {
		ps, err := deps.readPS(ctx)
		if err != nil {
			return nil, nil, err
		}
		procs := make(map[int]Proc, len(ps))
		for _, p := range dropZombies(ps) {
			procs[p.PID] = p
		}
		var scope map[int]bool
		if req.ScopePath != "" && deps.readScope != nil {
			scope, err = deps.readScope(req.ScopePath)
			if err != nil {
				return nil, nil, err
			}
		}
		return procs, scope, nil
	}

	// validate re-checks one target (plan 2.5): its signal (kind, id, count) or why it is refused (rk, rd and the
	// pid above it that the reason names).
	validate := func(tg Proc, procs map[int]Proc, scope map[int]bool) (kind string, id, count int, rk, rd string, anc int) {
		t := tg.PID
		p, ok := procs[t]
		if !ok {
			return "", 0, 0, "gone", "", 0
		}
		if t <= 1 {
			return "", 0, 0, "pid1", "", 0
		}
		if p.UID != deps.uid {
			return "", 0, 0, "other_uid", userName(p.UID), 0
		}
		if t == deps.me {
			return "", 0, 0, "tec-h", "", 0
		}
		meAnc := ancestors(procs, deps.me)
		if meAnc[t] {
			return "", 0, 0, "t3c_parent", "", 0
		}
		if t == req.AgentPID {
			return "", 0, 0, "this_agent", "", 0
		}
		if agentSet[t] {
			return "", 0, 0, "other_agent", req.Agents[t], 0
		}
		switch {
		case isT3Server(p.Cmd):
			return "", 0, 0, "t3_server", ProcName(p.Cmd), 0
		case isT3Watchdog(p.Cmd):
			return "", 0, 0, "t3_watchdog", ProcName(p.Cmd), 0
		case isT3Helper(p.Cmd):
			return "", 0, 0, "t3_helper", ProcName(p.Cmd), 0
		case isT3App(p.Cmd):
			return "", 0, 0, "t3_app", ProcName(p.Cmd), 0
		}
		agAnc := ancestors(procs, req.AgentPID)
		if agAnc[t] {
			return "", 0, 0, "not_descendant", "", 0
		}
		if !p.Start.Equal(tg.Start) {
			return "", 0, 0, "start_changed", p.Start.Format("15:04:05"), 0
		}
		// Plan 2.2b (r12): never a tmux server or anything whose ppid chain passes through one.
		for q, n := t, 0; q > 1 && n <= len(procs); q, n = procs[q].PPID, n+1 {
			if isTmux(procs[q]) {
				return "", 0, 0, "tmux", "", q
			}
		}
		if inChatTree(procs, t, req.AgentPID, scope) {
			kind, id, count = groupDecision(procs, req.AgentPID, t, agentSet, deps.me, deps.uid, scope)
			return kind, id, count, "", "", 0
		}
		if scope != nil {
			return "", 0, 0, "not_descendant", "", 0
		}
		// Plan 2.5 (r10-r14, Mac): a strict descendant, reached through no agent, of a counted orphan: a 2.2 orphan
		// (its group leader still a live strict descendant of the agent), or a 2.2b orphan (or the 2.2b orphan
		// itself) whose own environment, re-read now, still names this chat; under a hidden-env orphan, a carrier
		// (its own environment names this chat, no T3 process on its chain) or the wrapper itself with proof. Its
		// pid alone, never its group. Each refusal names what changed (DESIGN-guard.md).
		o := 0
		for q, n := t, 0; n <= len(procs); n++ {
			qp, ok := procs[q]
			if !ok {
				return "", 0, 0, "not_descendant", "", 0
			}
			if q != t && agentSet[q] {
				return "", 0, 0, "chain_agent", req.Agents[q], q
			}
			if qp.PPID == 1 {
				o = q
				break
			}
			q = qp.PPID
		}
		if o == 0 {
			return "", 0, 0, "not_descendant", "", 0
		}
		if inChatTree(procs, o, req.AgentPID, nil) {
			return "pid", t, 1, "", "", 0
		}
		op := procs[o]
		if o != t {
			switch {
			case op.UID != deps.uid:
				return "", 0, 0, "anc_uid", userName(op.UID), o
			case meAnc[o]:
				return "", 0, 0, "anc_t3c", "", o
			case isT3Watchdog(op.Cmd):
				return "", 0, 0, "anc_watchdog", ProcName(op.Cmd), o
			case isT3Proc(op.Cmd):
				return "", 0, 0, "anc_t3", ProcName(op.Cmd), o
			}
		}
		if req.ThreadID == "" || deps.readEnv == nil {
			return "", 0, 0, "not_descendant", "", 0
		}
		program := func(q Proc) string { return cmp.Or(q.Comm, ProcName(q.Cmd)) }
		oid, readable := deps.readEnv(o)
		wrapperTarget := t == o && (req.Via.Kind == "wrapper" || t == req.Wrapper.PID)
		switch {
		case readable && oid == req.ThreadID:
			return "pid", t, 1, "", "", 0
		case readable && t == o:
			return "", 0, 0, "env_other", "", 0
		case readable:
			return "", 0, 0, "anc_env_other", ProcName(op.Cmd), o
		case wrapperTarget:
			live := false
			for q := range procs {
				live = live || isStrictDescendant(procs, q, o)
			}
			if !live {
				return "", 0, 0, "fork_gap", "", o
			}
			if !wrapperProven(procs, o, req.ThreadID, deps.readEnv) {
				return "", 0, 0, "wrapper_proof", "", o
			}
			return "pid", t, 1, "", "", 0
		case t == o:
			return "", 0, 0, "env_hidden", program(op), 0
		case req.Via.Kind == "child":
			return "", 0, 0, "anc_env_hidden", program(op), o
		}
		// A carrier under a hidden-env wrapper: its own environment must name this chat.
		tid, ok := deps.readEnv(t)
		switch {
		case !ok:
			return "", 0, 0, "env_hidden", program(p), 0
		case tid != req.ThreadID:
			return "", 0, 0, "env_other", "", 0
		case t3OnChain(procs, t, o):
			return "", 0, 0, "not_descendant", "", 0
		}
		return "pid", t, 1, "", "", 0
	}

	// Pre-SIGTERM re-check.
	procs, scope, err := readState()
	if err != nil {
		ll := writeLog("none", "none", "error: "+err.Error())
		return StopResult{Refused: true, RefuseKind: "err", RefuseDetail: err.Error(), StatusMsg: StopRefusedMsg, LogLine: ll}
	}
	if req.Wrapper.PID > 0 {
		return stopPair(ctx, req, deps, procs, scope, readState, validate, writeLog)
	}
	kind, id, count, rKind, rDetail, rAnc := validate(req.Target, procs, scope)
	if rKind != "" {
		ll := writeLog("none", "none", fmt.Sprintf("refused: %s (%s)", StopRefusedMsg, rKind))
		return StopResult{
			Refused:      true,
			RefuseKind:   rKind,
			RefuseDetail: rDetail,
			AncPID:       rAnc,
			StatusMsg:    StopRefusedMsg,
			LogLine:      ll,
		}
	}

	sigTarget := id
	if kind == "group" {
		sigTarget = -id
	}
	toStr := fmt.Sprintf("%s %d", kind, id)
	if err := deps.kill(sigTarget, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		ll := writeLog("SIGTERM", toStr, "error: "+err.Error())
		return StopResult{Refused: true, RefuseKind: "err", RefuseDetail: err.Error(), StatusMsg: err.Error(), TargetKind: kind, TargetID: id, GroupCount: count, Signal: "SIGTERM", LogLine: ll}
	}

	// Wait up to 5 s, stopping early if target exits or becomes a zombie.
	deps.wait(ctx, stopWait, func() bool {
		ps2, _, err := readState()
		if err != nil {
			return false
		}
		_, alive := ps2[req.Target.PID]
		return !alive
	})

	// Pre-SIGKILL re-check (plan 2.5).
	procs2, scope2, err := readState()
	if err != nil {
		ll := writeLog("SIGTERM", toStr, "error before SIGKILL: "+err.Error())
		return StopResult{Refused: true, RefuseKind: "err", RefuseDetail: err.Error(), StatusMsg: err.Error(), TargetKind: kind, TargetID: id, GroupCount: count, Signal: "SIGTERM", LogLine: ll}
	}
	if _, alive := procs2[req.Target.PID]; !alive {
		ll := writeLog("SIGTERM", toStr, "stopped")
		return StopResult{
			Stopped:    true,
			TargetKind: kind,
			TargetID:   id,
			GroupCount: count,
			Signal:     "SIGTERM",
			LogLine:    ll,
		}
	}

	kind2, id2, count2, rKind2, rDetail2, _ := validate(req.Target, procs2, scope2)
	if rKind2 != "" {
		msg := fmt.Sprintf("pid %d changed before SIGKILL; nothing more sent", req.Target.PID)
		ll := writeLog("SIGTERM", toStr, msg)
		return StopResult{
			Refused:      true,
			RefuseKind:   "changed_before_kill",
			RefuseDetail: rDetail2,
			StatusMsg:    msg,
			TargetKind:   kind,
			TargetID:     id,
			GroupCount:   count,
			Signal:       "SIGTERM",
			LogLine:      ll,
		}
	}

	sigTarget2 := id2
	if kind2 == "group" {
		sigTarget2 = -id2
	}
	toStr2 := fmt.Sprintf("%s %d", kind2, id2)
	if err := deps.kill(sigTarget2, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		ll := writeLog("SIGKILL", toStr2, "error: "+err.Error())
		return StopResult{Refused: true, RefuseKind: "err", RefuseDetail: err.Error(), StatusMsg: err.Error(), TargetKind: kind2, TargetID: id2, GroupCount: count2, Signal: "SIGKILL", LogLine: ll}
	}
	ll := writeLog("SIGKILL", toStr2, "stopped after SIGKILL")
	return StopResult{
		Stopped:    true,
		UsedKill:   true,
		TargetKind: kind2,
		TargetID:   id2,
		GroupCount: count2,
		Signal:     "SIGKILL",
		LogLine:    ll,
	}
}

// stopPair is plan 2.5's wrapper pair (r14): the proven wrapper, then Top, each signalled by its own pid after
// its own re-check. A refusal before any signal sends nothing ("process changed; nothing stopped"); Top failing
// its re-check after the wrapper's SIGTERM gets no signal and a log line. After 5 s each one still alive is
// re-checked and gets SIGKILL, wrapper first.
func stopPair(ctx context.Context, req StopRequest, deps stopDeps, procs map[int]Proc, scope map[int]bool,
	readState func() (map[int]Proc, map[int]bool, error),
	validate func(Proc, map[int]Proc, map[int]bool) (string, int, int, string, string, int),
	writeLog func(sig, to, result string) string) StopResult {
	pair := []Proc{req.Wrapper, req.Target}
	for i, tg := range pair {
		if _, _, _, rk, rd, anc := validate(tg, procs, scope); rk != "" {
			if i == 0 && rk == "start_changed" { // DESIGN-guard.md: "Nothing stopped: the wrapper changed."
				rk, anc = "wrapper_start", tg.PID
			}
			ll := writeLog("none", "none", fmt.Sprintf("refused: %s (pid %d: %s)", StopRefusedMsg, tg.PID, rk))
			return StopResult{Refused: true, RefuseKind: rk, RefuseDetail: rd, AncPID: anc, StatusMsg: StopRefusedMsg, LogLine: ll}
		}
	}
	var sent []Proc
	var lines []string
	skipped := 0
	for i, tg := range pair {
		if i > 0 {
			p2, s2, err := readState()
			rk := "err"
			if err == nil {
				_, _, _, rk, _, _ = validate(tg, p2, s2)
			}
			if rk != "" {
				lines = append(lines, writeLog("none", "none", fmt.Sprintf("pid %d changed after the wrapper's SIGTERM (%s); not signalled", tg.PID, rk)))
				skipped = tg.PID
				continue
			}
		}
		if err := deps.kill(tg.PID, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			lines = append(lines, writeLog("SIGTERM", fmt.Sprintf("pid %d", tg.PID), "error: "+err.Error()))
			return StopResult{Refused: true, RefuseKind: "err", RefuseDetail: err.Error(), StatusMsg: err.Error(), TargetKind: "pid", TargetID: tg.PID, Signal: "SIGTERM", LogLine: strings.Join(lines, "\n")}
		}
		sent = append(sent, tg)
	}
	deps.wait(ctx, stopWait, func() bool {
		ps, _, err := readState()
		if err != nil {
			return false
		}
		for _, tg := range sent {
			if p, ok := ps[tg.PID]; ok && p.Start.Equal(tg.Start) {
				return false
			}
		}
		return true
	})
	p2, s2, err := readState()
	if err != nil {
		lines = append(lines, writeLog("SIGTERM", "pid", "error before SIGKILL: "+err.Error()))
		return StopResult{Refused: true, RefuseKind: "err", RefuseDetail: err.Error(), StatusMsg: err.Error(), TargetKind: "pid", TargetID: req.Target.PID, Signal: "SIGTERM", LogLine: strings.Join(lines, "\n")}
	}
	var killed []int
	for _, tg := range sent {
		if _, ok := p2[tg.PID]; !ok {
			continue
		}
		if _, _, _, rk, rd, _ := validate(tg, p2, s2); rk != "" {
			msg := fmt.Sprintf("pid %d changed before SIGKILL; nothing more sent", tg.PID)
			lines = append(lines, writeLog("SIGTERM", fmt.Sprintf("pid %d", tg.PID), msg))
			return StopResult{Refused: true, RefuseKind: "changed_before_kill", RefuseDetail: rd, StatusMsg: msg, TargetKind: "pid", TargetID: tg.PID, Signal: "SIGTERM", LogLine: strings.Join(lines, "\n")}
		}
		if err := deps.kill(tg.PID, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			lines = append(lines, writeLog("SIGKILL", fmt.Sprintf("pid %d", tg.PID), "error: "+err.Error()))
			return StopResult{Refused: true, RefuseKind: "err", RefuseDetail: err.Error(), StatusMsg: err.Error(), TargetKind: "pid", TargetID: tg.PID, Signal: "SIGKILL", LogLine: strings.Join(lines, "\n")}
		}
		killed = append(killed, tg.PID)
	}
	used := len(killed) > 0
	sig, result, to := "SIGTERM", "stopped", make([]string, 0, 2)
	for _, tg := range sent {
		to = append(to, fmt.Sprintf("pid %d", tg.PID))
	}
	if used {
		sig, result, to = "SIGKILL", "stopped after SIGKILL", to[:0]
		for _, pid := range killed {
			to = append(to, fmt.Sprintf("pid %d", pid))
		}
	}
	lines = append(lines, writeLog(sig, strings.Join(to, ", "), result))
	return StopResult{Stopped: true, UsedKill: used, Killed: killed, TargetKind: "pid", TargetID: req.Target.PID, Skipped: skipped, Signal: sig, LogLine: strings.Join(lines, "\n")}
}

// GuardLogPath returns ~/.local/state/tec-h/guard.log (respecting XDG_STATE_HOME when set); "" with no home.
func GuardLogPath() string {
	if d := paths.State(); d != "" {
		return filepath.Join(d, "guard.log")
	}
	return ""
}

// LogGuardRefusal records one refusal line for K (plan 2.5): inside an agent session, or a target refused at K.
func LogGuardRefusal(machine, threadID string, target Proc, why string) {
	line := formatGuardLog(now(), machine, threadID, target, "none", "none", "refused: "+why)
	appendGuardLog(GuardLogPath(), line)
}

var guardErrMu sync.Mutex

// LogGuardError records a sampler error line to guard.log when the message changes, and a repeat at most
// once a minute; nil (a good sample) clears it so the next error is logged again. The last error is kept in
// guard.lasterr next to guard.log, because the remote machine runs a fresh `tec-h data` per poll.
func LogGuardError(err error) {
	logPath := GuardLogPath()
	if logPath == "" { // no home: nothing to write, never a relative path
		return
	}
	state := filepath.Join(filepath.Dir(logPath), "guard.lasterr")
	msg := ""
	if err != nil {
		msg = cleanText(err.Error())
	}
	guardErrMu.Lock()
	defer guardErrMu.Unlock()
	if msg == "" {
		os.Remove(state)
		return
	}
	t := now()
	if b, rerr := os.ReadFile(state); rerr == nil {
		at, last, _ := strings.Cut(string(b), " ")
		if sec, perr := strconv.ParseInt(at, 10, 64); perr == nil && last == msg && t.Sub(time.Unix(sec, 0)) < time.Minute {
			return
		}
	}
	appendGuardLog(logPath, fmt.Sprintf("%s sampler error: %s", t.UTC().Format(time.RFC3339), msg))
	os.WriteFile(state, []byte(fmt.Sprintf("%d %s", t.Unix(), msg)), 0o600)
}

func formatGuardLog(ts time.Time, machine, threadID string, target Proc, sig, to, result string) string {
	cmd := head(cleanText(target.Cmd), 60)
	gb := float64(target.MemBytes) / float64(1<<30)
	startStr := "-"
	if !target.Start.IsZero() {
		startStr = target.Start.UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf("%s machine=%q thread=%s pid=%d start=%s gb=%.2f cmd=%q signal=%s to=%q result=%q",
		ts.UTC().Format(time.RFC3339), cleanText(machine), cleanText(threadID), target.PID, startStr, gb, cmd, sig, to, cleanText(result))
}

func appendGuardLog(path, line string) {
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line + "\n")
}
