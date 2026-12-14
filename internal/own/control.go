package own

// R2 own-runner wiring (plan R2.W): every chat start writes its hook settings, a run end with a usage limit
// (and a 30 s pass) runs Fallback, and the same pass checks the tool-use-id heartbeat and the watched files.
// All of it runs only inside `tec-h serve`, through the R3 seam (OnStart, OnServe, OnRunEnd, RegisterHealth).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ServiceWare20/tec-h/internal/control"
	"github.com/ServiceWare20/tec-h/internal/paths"
)

func init() {
	OnStart(controlStart)
	OnServe(controlServe)
	OnRunEnd(controlRunEnd)
	RegisterHealth("control", controlHealth)
}

const (
	controlEvery = 30 * time.Second // the OnServe pass
	stuckAfter   = 2 * time.Minute  // a usage-limited chat with consent and no move by then raises "stuck"
	hookTimeout  = 10               // seconds, every pre-tool entry (G.1.1)
)

// FallbackCopyVersion is the version of the consent text tec-h shows now (set by the settings screen, R2.U).
// Empty never counts as consent.
var FallbackCopyVersion string

// ctl is the wiring's memory. Nothing in it is needed after a restart: settings files are rewritten at every
// start, baselines live in watch.json, Fallback's record is fallback.log.
var ctl struct {
	mu         sync.Mutex
	st         *Store                // serve's store, from controlServe's ctx
	client     *Client               // serve's own socket, from controlServe's ctx
	exe        string                // this binary, for the hook command lines
	chats      map[string]*chatWatch // chats started in this serve
	moving     map[string]bool       // idemKeys tried in this serve; never cleared, so a pass that read fallback.log before the try's line was written cannot try again
	limited    map[string]time.Time  // chat → when its usage-limit run end was seen (stuck alarm)
	outside    []string              // watched files changed outside tec-h
	rootMoved  []string              // chats whose rules root changed
	binary     string                // info line: the tec-h binary changed
	binHash    string
	confirm    bool                 // the binary changed while a run was open: ask the owner
	guard      control.GuardLogScan // hook p95 and T3 root changes, from the last pass
	check      string               // the fallback check's Ready/Not ready line
	checkAt    time.Time            // when the last fallback check started (zero = never)
	serveStart time.Time            // Guard log decisions before it are not this serve's

	waits        map[string]Wait      // limited chats not moved yet: limit time and the last decision's rule
	outsideAt    map[string]time.Time // outside file → the first pass that saw it
	rootMoves    []control.RootMove   // own chats' rules root changes (old → new)
	confirmChats []string             // chats with a run open when the binary changed
}

// checkEvery spaces the fallback check: it runs each step's CLI sign-in status.
const checkEvery = 10 * time.Minute

// fallbackCheck is control.FallbackCheck; tests swap it so no test runs a real CLI.
var fallbackCheck = control.FallbackCheck

// runEnds tracks controlRunEnd's goroutines (tests wait on it).
var runEnds sync.WaitGroup

// chatWatch is one started chat: its root, its start time and the transcript heartbeat.
type chatWatch struct {
	provider, account, root string
	started                 time.Time
	beatMu                  sync.Mutex // one heartbeat per chat at a time: the pass and a run end share beat
	beat                    *control.Beat
	guardOff, modesOff      bool
}

// controlStart writes the chat's hook settings (Claude: a --settings file; Codex: the thread config). The
// answer depends only on StartInfo, as OnStart requires: the file is rewritten from memory each start.
func controlStart(i StartInfo) StartExtras {
	if i.Spawn || i.ChatID == "" {
		return StartExtras{}
	}
	exe, err := executable()
	if err != nil {
		return StartExtras{}
	}
	hooks := hookEntries(exe, i.ChatID, i.Project, i.Provider == "codex")
	cw := rememberStart(i)
	codex := i.Provider == "codex"
	var file string
	var b []byte
	if !codex {
		if file, err = settingsPath(i.ChatID); err == nil {
			b, err = json.MarshalIndent(map[string]any{"disableAllHooks": false, "hooks": hooks}, "", "  ")
		}
	}
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = control.UpdateWatch(ctx, func(w *control.Watch) error {
			if r, ok := w.Roots[i.ChatID]; ok && r != i.Project {
				ctl.mu.Lock()
				ctl.rootMoved = appendNew(ctl.rootMoved, i.ChatID)
				ctl.rootMoves = slices.DeleteFunc(ctl.rootMoves, func(m control.RootMove) bool { return m.Chat == i.ChatID })
				ctl.rootMoves = append(ctl.rootMoves, control.RootMove{Chat: i.ChatID, From: r, To: i.Project})
				ctl.mu.Unlock()
			} else if !ok {
				w.Roots[i.ChatID] = i.Project
			}
			if codex {
				return nil
			}
			return w.Save(file, b)
		})
	}
	if codex { // the hooks go in the thread config, whatever watch.json says
		return StartExtras{ThreadConfig: map[string]any{"features": map[string]any{"hooks": true},
			"bypass_hook_trust": true, "hooks": hooks}}
	}
	if err != nil { // no settings file: the chat runs with no Guard hook, so health names it from the start
		ctl.mu.Lock()
		cw.guardOff = true
		ctl.mu.Unlock()
		return StartExtras{}
	}
	ctl.mu.Lock()
	ctl.outside = slices.DeleteFunc(ctl.outside, func(f string) bool { return f == file })
	delete(ctl.outsideAt, file)
	ctl.mu.Unlock()
	return StartExtras{Args: []string{"--settings", file}}
}

// hookEntries is the hooks table for one chat: pre-tool fails closed, modes and alerts fail open.
func hookEntries(exe, chat, root string, codex bool) map[string]any {
	entry := func(verb string, mode control.HookMode, args ...string) map[string]any {
		return map[string]any{"type": "command", "command": control.HookCommand(exe, verb, mode, args...)}
	}
	pre := entry("pre-tool", control.FailClosed, "--chat", chat, "--root", root)
	pre["timeout"] = hookTimeout
	if codex {
		pre["onFailure"] = "block" // covers what the wrapper cannot: a killed or missing hook (trial T2.d)
	}
	modes := entry("modes", control.FailOpen, "--chat", chat, "--root", root)
	alerts := entry("alerts", control.FailOpen, "--chat", chat)
	group := func(hs ...map[string]any) []any { return []any{map[string]any{"matcher": "*", "hooks": hs}} }
	return map[string]any{
		"PreToolUse":       group(pre),
		"SessionStart":     group(modes),
		"SubagentStart":    group(modes),
		"UserPromptSubmit": group(alerts, modes),
		"PostToolUse":      group(alerts, modes),
	}
}

func rememberStart(i StartInfo) *chatWatch {
	ctl.mu.Lock()
	defer ctl.mu.Unlock()
	if ctl.chats == nil {
		ctl.chats = map[string]*chatWatch{}
	}
	cw := &chatWatch{provider: i.Provider, account: i.Account, root: i.Project, started: time.Now()}
	ctl.chats[i.ChatID] = cw
	return cw
}

func executable() (string, error) {
	ctl.mu.Lock()
	defer ctl.mu.Unlock()
	if ctl.exe == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		if ctl.exe, err = filepath.EvalSymlinks(exe); err != nil {
			return "", err
		}
	}
	return ctl.exe, nil
}

// settingsPath is ~/.local/state/tec-h/run/<chat>/settings.json.
func settingsPath(chat string) (string, error) {
	if paths.State() == "" || chat == "" || strings.ContainsAny(chat, `/\`) || chat == "." || chat == ".." {
		return "", errors.New("no state folder or a bad chat id")
	}
	return filepath.Join(paths.State(), "run", chat, "settings.json"), nil
}

func appendNew(s []string, v string) []string {
	if slices.Contains(s, v) {
		return s
	}
	return append(s, v)
}

// controlServe takes serve's store, checks the watched files before any chat starts, then runs the 30 s pass.
func controlServe(ctx context.Context) {
	st := ServeStore(ctx)
	if st == nil {
		return
	}
	ctl.mu.Lock()
	ctl.st, ctl.client, ctl.serveStart = st, ServeClient(ctx), time.Now()
	ctl.mu.Unlock()
	defer func() {
		ctl.mu.Lock()
		ctl.st, ctl.client = nil, nil
		ctl.mu.Unlock()
	}()
	t := time.NewTicker(controlEvery)
	defer t.Stop()
	for {
		controlPass(ctx, st, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// controlPass is one check: watched files, every started chat's heartbeat, and Fallback for limited chats.
func controlPass(ctx context.Context, st *Store, now time.Time) {
	checkWatched(ctx, st)
	if gl, err := control.GuardLogPath(); err == nil {
		ctl.mu.Lock()
		since := ctl.serveStart
		ctl.mu.Unlock()
		if s, err := control.ScanGuardLog(gl, since); err == nil {
			ctl.mu.Lock()
			ctl.guard = s
			ctl.mu.Unlock()
		}
	}
	ctl.mu.Lock()
	ids := slices.Collect(maps.Keys(ctl.chats))
	runCheck := now.Sub(ctl.checkAt) >= checkEvery
	if runCheck {
		ctl.checkAt = now
	}
	ctl.mu.Unlock()
	if runCheck { // off the pass: each step's sign-in check may take up to 10 s
		go func() {
			_, s, err := fallbackCheck(io.Discard)
			if err != nil {
				s = "fallback check failed: " + err.Error()
			}
			ctl.mu.Lock()
			ctl.check = s
			ctl.mu.Unlock()
		}()
	}
	for _, id := range ids {
		heartbeat(ctx, st, id, false)
		if r, ok, err := st.LatestRun(ctx, id); err == nil && ok && r.Status == RunError && r.ErrorClass == ErrorUsageLimit {
			runFallback(ctx, st, id, r, now)
		} else if err == nil {
			ctl.mu.Lock()
			delete(ctl.limited, id) // a later run: no longer waiting on a limit
			delete(ctl.waits, id)
			ctl.mu.Unlock()
		}
	}
}

// FallbackOutside reports that fallback.json changed outside tec-h (W.5): consent counts as off until the owner
// re-confirms in settings. The T3 backend runs the same check itself on each pass (data.fallbackChangedOutside).
func FallbackOutside() bool {
	ctl.mu.Lock()
	defer ctl.mu.Unlock()
	return slices.ContainsFunc(ctl.outside, func(f string) bool { return filepath.Base(f) == "fallback.json" })
}

// controlRunEnd judges the run's remaining tool calls and starts Fallback on a usage limit, both in a goroutine:
// OnRunEnd runs on the account's event loop and must return at once.
func controlRunEnd(e RunEnd) {
	ctl.mu.Lock()
	st := ctl.st
	ctl.mu.Unlock()
	if st == nil {
		return
	}
	runEnds.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		heartbeat(ctx, st, e.ChatID, true)
		if e.Status == RunError && e.ErrorClass == ErrorUsageLimit {
			if r, ok, err := st.LatestRun(ctx, e.ChatID); err == nil && ok && r.ID == e.RunID {
				checkWatched(ctx, st) // W.5: fallback.json may have changed since the last pass
				runFallback(ctx, st, e.ChatID, r, time.Now())
			}
		}
	})
}

// heartbeat reads the chat's transcript from where it stopped; a judged tool call with no Guard decision
// sets "Guard rules not active", and a session start or compact with no modes record sets "modes not active".
func heartbeat(ctx context.Context, st *Store, chat string, runEnd bool) {
	ctl.mu.Lock()
	cw := ctl.chats[chat]
	ctl.mu.Unlock()
	if cw == nil {
		return
	}
	cw.beatMu.Lock()
	defer cw.beatMu.Unlock()
	if cw.beat == nil {
		c, err := st.ChatByID(ctx, chat)
		if err != nil || c.NativeID == "" {
			return
		}
		path, err := transcript(cw.provider, cw.account, c.NativeID)
		if err != nil {
			return
		}
		cw.beat = &control.Beat{Provider: cw.provider, Path: path}
	}
	ids, err := cw.beat.Read(runEnd)
	if err != nil {
		return
	}
	var miss []string
	log, err := control.GuardLogPath()
	if err == nil {
		miss, err = control.Undecided(log, chat, ids)
	}
	since := cw.started
	if cw.beat.LastCompact.After(since) {
		since = cw.beat.LastCompact
	}
	modesOn := control.ModesActive(chat, cw.root, since, time.Now())
	ctl.mu.Lock()
	// The ids are read once (Beat moved past them): when the log can't be read they count as undecided.
	cw.guardOff = cw.guardOff || len(ids) > 0 && err != nil || len(miss) > 0
	cw.modesOff = !modesOn
	ctl.mu.Unlock()
}

// homeOf is the account's CLI home; the default account's is $HOME/.claude or $HOME/.codex, as serve's children
// run it (claudeEnv and the app-server env drop CLAUDE_CONFIG_DIR and CODEX_HOME for it).
var homeOf = func(provider, account string) (string, error) {
	c, err := AccountConfig(provider, account)
	if err != nil || c.Home != "" {
		return c.Home, err
	}
	dir := ".claude"
	if provider == "codex" {
		dir = ".codex"
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, dir), nil
}

// transcript finds the chat's own transcript file: Claude <home>/projects/<slug>/<id>.jsonl, Codex
// <home>/sessions/YYYY/MM/DD/rollout-<ts>-<id>.jsonl (trial T1). Only these globs are read.
func transcript(provider, account, native string) (string, error) {
	home, err := homeOf(provider, account)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(native, `/\*?[`) {
		return "", fmt.Errorf("bad native id %q", native)
	}
	pat := filepath.Join(home, "projects", "*", native+".jsonl")
	if provider == "codex" {
		pat = filepath.Join(home, "sessions", "*", "*", "*", "rollout-*-"+native+".jsonl")
	}
	m, _ := filepath.Glob(pat)
	if len(m) != 1 {
		return "", fmt.Errorf("%d transcripts match %s", len(m), native)
	}
	return m[0], nil
}

// stepOf maps a chat's provider and account to a Fallback account id ("claude", "claude:work").
func stepOf(provider, account, model string) control.Step {
	if account == "" {
		return control.Step{Account: provider, Model: model}
	}
	return control.Step{Account: provider + ":" + account, Model: model}
}

// MoveRequest is one Fallback move for the daemon: the chat continues on Account/Model, resuming NativeID
// ("" = a fresh session), with Text as its next prompt.
type MoveRequest struct {
	ChatID, Provider, Account, Model, NativeID, Text string
}

// mover hands a move to the `move` op of the serve W runs in (its own socket, from W's goroutine) and returns
// the run id of tec-h's own send.
var mover = func(ctx context.Context, m MoveRequest) (string, error) {
	ctl.mu.Lock()
	c := ctl.client
	ctl.mu.Unlock()
	if c == nil {
		return "", errors.New("no serve to move the chat in")
	}
	var r SendReply
	err := c.do(ctx, Query{Op: "move", ChatID: m.ChatID, Provider: m.Provider, Account: m.Account, Model: m.Model,
		NativeID: m.NativeID, Text: m.Text}, &r, false) // never starts a serve: this runs inside one
	return r.RunID, err
}

// moved reports that fallback.log already has chat's move for the limit event of run (e.g. before a restart).
func moved(used []control.FallbackEntry, chat, run string) bool {
	return slices.ContainsFunc(used, func(e control.FallbackEntry) bool {
		return e.Chat == chat && strings.HasPrefix(e.IdemKey, chat+":"+run+":") && e.Result == "moved"
	})
}

// runFallback decides and, on Move, moves the chat once per limit event (idemKey, kept in fallback.log).
func runFallback(ctx context.Context, st *Store, chat string, r Run, now time.Time) {
	outside := FallbackOutside()
	cfgPath, err := control.FallbackPath()
	if err != nil {
		return
	}
	logPath, err := control.FallbackLogPath()
	if err != nil {
		return
	}
	cfg, err := control.LoadFallback(cfgPath)
	if err != nil {
		return
	}
	if cfg.Consent != nil && cfg.Consent.CopyVersion == FallbackCopyVersion && !outside {
		ctl.mu.Lock() // consent on: from now a chat left waiting raises the stuck alarm
		if ctl.limited == nil {
			ctl.limited = map[string]time.Time{}
		}
		if _, ok := ctl.limited[chat]; !ok {
			ctl.limited[chat] = now
		}
		ctl.mu.Unlock()
	}
	used, err := control.ReadFallbackLog(logPath, "")
	if err != nil {
		return
	}
	// A move serve refused because the chat was running (no idemKey) used no step: it neither ends the limit event
	// nor counts as a bounce inside the window.
	used = slices.DeleteFunc(used, func(e control.FallbackEntry) bool { return e.IdemKey == "" })
	c, err := st.ChatByID(ctx, chat)
	if err != nil {
		return
	}
	limits := map[string]time.Time{}
	if ls, err := st.Limits(ctx); err == nil {
		for _, l := range ls {
			if a := stepOf(l.Provider, l.Account, "").Account; l.ResetsAt.After(limits[a]) {
				limits[a] = l.ResetsAt
			}
		}
	}
	mine := control.Chat{ID: chat, RunID: r.ID, Status: "failed", ErrorClass: r.ErrorClass, ResetAt: r.ResetAt,
		RunEnd: r.EndedAt, Settled: c.Settled, Pending: c.PendingRequests > 0,
		On: control.Current(chat, stepOf(c.Provider, c.Account, c.Model), used)}
	d := control.Fallback(mine, cfg, FallbackCopyVersion, outside, limits, used, now)
	ctl.mu.Lock()
	switch {
	case d.Rule == "done" && moved(used, chat, r.ID): // this limit event was handled: not stuck
		delete(ctl.limited, chat)
		delete(ctl.waits, chat)
	case d.Rule == "not_limit" || d.Rule == "expired" || d.Rule == "window_over": // nothing to wait for
		delete(ctl.waits, chat)
	default:
		if ctl.waits == nil {
			ctl.waits = map[string]Wait{}
		}
		// Always from r: a new limit run can arrive (run end) with no pass in between to clear the old one.
		w, ok := ctl.waits[chat]
		if !r.EndedAt.IsZero() {
			w.Since = r.EndedAt
		} else if !ok {
			w.Since = now
		}
		w.Chat, w.ResetAt, w.Rule = chat, r.ResetAt, d.Rule
		ctl.waits[chat] = w
	}
	ctl.mu.Unlock()
	if !d.Move {
		return
	}
	ctl.mu.Lock()
	if ctl.moving == nil {
		ctl.moving = map[string]bool{}
	}
	busy := ctl.moving[d.IdemKey]
	ctl.moving[d.IdemKey] = true
	ctl.mu.Unlock()
	if busy {
		return // the run-end goroutine and the 30 s pass saw the same limit event
	}
	runID, turns, size, err := move(ctx, st, c, mine.On, d.To)
	e := control.FallbackEntry{At: now, Chat: chat, From: mine.On, To: d.To, Rule: d.Rule, ResetAt: r.ResetAt,
		IdemKey: d.IdemKey, Result: "moved", RunID: runID, Turns: turns, Bytes: size}
	// Serve refused because the chat is running (the user sent, or a start is in flight): nothing was sent, so the
	// next limit pass tries again (plan W.2). The line carries no idemKey, which F's guard would count as a try,
	// and the chat is not stuck.
	running := errors.Is(err, ErrChatBusy)
	if err != nil {
		e.Result = "failed: " + err.Error()
	}
	if running {
		e.IdemKey = ""
	}
	control.AppendFallbackLog(logPath, e)
	ctl.mu.Lock()
	if running {
		delete(ctl.moving, d.IdemKey)
	}
	if err == nil || running {
		delete(ctl.limited, chat)
		delete(ctl.waits, chat)
	}
	ctl.mu.Unlock()
}

// move continues chat c on step to. Same provider: its transcript is copied to the same relative path in the new
// home and resumed by its native id; when that fails, or across providers, a fresh session gets the handoff text.
// turns and size are the handoff's messages and bytes, 0 for a resume (the whole transcript moved).
func move(ctx context.Context, st *Store, c Chat, from, to control.Step) (runID string, turns, size int, err error) {
	provider, account, _ := strings.Cut(to.Account, ":")
	// accounts.json is not watched (DECISION manager): the step's account must exist for its provider now.
	if _, err := AccountConfig(provider, account); err != nil {
		return "", 0, 0, err
	}
	if provider == c.Provider && c.NativeID != "" {
		if err := copyTranscript(c.Provider, c.Account, account, c.NativeID); err == nil {
			id, err := mover(ctx, MoveRequest{c.ID, provider, account, to.Model, c.NativeID, "continue"})
			if err == nil || errors.Is(err, ErrChatBusy) {
				return id, 0, 0, err // busy: nothing was sent; the next pass resumes again
			}
		}
	}
	// shortcut: the handoff reads the newest 500 messages; its first user message is the oldest of those.
	ms, _, err := st.Messages(ctx, c.ID, 0, 500)
	if err != nil {
		return "", 0, 0, err
	}
	msgs := make([]control.Msg, len(ms))
	for i, m := range ms {
		msgs[i] = control.Msg{Role: m.Role, Text: m.Text}
	}
	text, turns := control.HandoffParts(from, msgs)
	runID, err = mover(ctx, MoveRequest{c.ID, provider, account, to.Model, "", text})
	return runID, turns, len(text), err
}

// copyTranscript copies only the chat's transcript file to the same path under the other account's home. A Codex
// thread with no turn has no rollout: then there is nothing to resume and the move starts fresh.
func copyTranscript(provider, fromAccount, toAccount, native string) error {
	src, err := transcript(provider, fromAccount, native)
	if err != nil {
		return err
	}
	fromHome, err := homeOf(provider, fromAccount)
	if err != nil {
		return err
	}
	toHome, err := homeOf(provider, toAccount)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(fromHome, src)
	if err != nil {
		return err
	}
	dst := filepath.Join(toHome, rel)
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) { // an earlier try (e.g. refused as busy) copied it: resume only if unchanged
		a, err1 := os.ReadFile(src)
		b, err2 := os.ReadFile(dst)
		if err1 == nil && err2 == nil && bytes.Equal(a, b) {
			return nil
		}
		if err1 == nil && err2 == nil && bytes.HasPrefix(a, b) {
			os.Remove(dst) // our stale copy (the chat ran on since): never resumed, never left behind
		}
	}
	if err != nil {
		return err // an existing file is never overwritten
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// watchedFiles are the files W.5 hashes: tec-h's config files and every run-dir settings file.
func watchedFiles() []string {
	var fs []string
	if dir := paths.Config(); dir != "" {
		for _, n := range []string{"fallback.json", "modes.json", "rules-confirmed.json"} {
			fs = append(fs, filepath.Join(dir, n))
		}
	}
	if dir := paths.State(); dir != "" {
		m, _ := filepath.Glob(filepath.Join(dir, "run", "*", "settings.json"))
		fs = append(fs, m...)
	}
	return fs
}

// checkWatched compares the watched files with watch.json's baselines and the binary with its last hash.
func checkWatched(ctx context.Context, st *Store) {
	w, err := control.LoadWatch()
	if err != nil {
		return
	}
	out, err := control.Outside(watchedFiles(), w.Baseline, w.Pending)
	if err != nil {
		return
	}
	exe, _ := executable()
	h, _ := control.FileHash(exe)
	ctl.mu.Lock()
	ctl.outside = out
	at := map[string]time.Time{}
	for _, f := range out {
		if at[f] = ctl.outsideAt[f]; at[f].IsZero() {
			at[f] = time.Now()
		}
	}
	ctl.outsideAt = at
	old := ctl.binHash
	ctl.binHash = h
	ctl.mu.Unlock()
	if old == "" || h == "" || h == old {
		return
	}
	var running []string
	if ps, err := st.Projects(ctx); err == nil {
		for _, p := range ps {
			cs, _ := st.Chats(ctx, p.ID)
			for _, c := range cs {
				if c.ActiveRunID != "" {
					running = append(running, c.ID)
				}
			}
		}
	}
	ctl.mu.Lock()
	ctl.binary = fmt.Sprintf("%s tec-h binary changed: %.12s → %.12s", time.Now().Format(time.RFC3339), old, h)
	ctl.confirm = ctl.confirm || len(running) > 0
	for _, id := range running {
		ctl.confirmChats = appendNew(ctl.confirmChats, id)
	}
	ctl.mu.Unlock()
}

// ControlHealth is health.extras.control.
type ControlHealth struct {
	Stuck          []string `json:"stuck,omitempty"`            // usage-limited past 2 min with consent and no move
	GuardNotActive []string `json:"guard_not_active,omitempty"` // a tool call with no Guard decision
	ModesNotActive []string `json:"modes_not_active,omitempty"`
	ChangedOutside []string `json:"changed_outside,omitempty"` // "<file> changed outside tec-h"
	RootChanged    []string `json:"root_changed,omitempty"`    // chats whose rules root changed
	Binary         string   `json:"binary,omitempty"`          // info: the tec-h binary changed
	ConfirmBinary  bool     `json:"confirm_binary,omitempty"`  // it changed while a chat had a turn running
	FallbackCheck  string   `json:"fallback_check,omitempty"`  // `tec-h fallback check`'s Ready/Not ready line
	HookP95ms      int64    `json:"hook_p95_ms"`               // Guard pre-tool hook time, newest 1000 decisions

	// R2.X item 2 (plan-r2x.md): the data behind the §7.24 states. Older serves send none of these.
	Waiting      []Wait               `json:"waiting,omitempty"`       // usage-limited chats not moved yet
	OutsideAt    map[string]time.Time `json:"outside_at,omitempty"`    // file → when a pass first saw it changed outside
	RootMoves    []control.RootMove   `json:"root_moves,omitempty"`    // own chats', then T3 threads' root changes
	ConfirmChats []string             `json:"confirm_chats,omitempty"` // chats with a run open when the binary changed
	HookChecks   int                  `json:"hook_checks,omitempty"`   // Guard decisions since local midnight
}

// Wait is one usage-limited chat not moved yet: its limit time and the last Fallback decision's rule
// ("no_step", "no_consent"; "usage_limit" or "done" while a move is tried or after one failed).
type Wait struct {
	Chat    string    `json:"chat"`
	Since   time.Time `json:"since"`
	Rule    string    `json:"rule,omitempty"`
	ResetAt time.Time `json:"reset_at,omitzero"` // when the limit resets
}

func controlHealth() any {
	ctl.mu.Lock()
	defer ctl.mu.Unlock()
	h := ControlHealth{Binary: ctl.binary, ConfirmBinary: ctl.confirm, FallbackCheck: ctl.check, HookP95ms: ctl.guard.P95ms,
		RootMoves: append(slices.Clone(ctl.rootMoves), ctl.guard.T3RootMoves...), ConfirmChats: slices.Clone(ctl.confirmChats),
		HookChecks: ctl.guard.Checks}
	if len(ctl.outsideAt) > 0 {
		h.OutsideAt = maps.Clone(ctl.outsideAt)
	}
	for _, w := range ctl.waits {
		h.Waiting = append(h.Waiting, w)
	}
	slices.SortFunc(h.Waiting, func(a, b Wait) int { return strings.Compare(a.Chat, b.Chat) })
	for _, id := range append(slices.Clone(ctl.rootMoved), ctl.guard.T3RootChanged...) {
		h.RootChanged = appendNew(h.RootChanged, id)
	}
	for _, f := range ctl.outside {
		h.ChangedOutside = append(h.ChangedOutside, f+" changed outside tec-h")
	}
	for id, cw := range ctl.chats {
		if cw.guardOff {
			h.GuardNotActive = append(h.GuardNotActive, id)
		}
		if cw.modesOff {
			h.ModesNotActive = append(h.ModesNotActive, id)
		}
	}
	for id, at := range ctl.limited {
		// A known wait (no free step, no consent) is shown as such, never as a stuck move (qa-R2X-Q1-r1 #1).
		if r := ctl.waits[id].Rule; r == "no_step" || r == "no_consent" {
			continue
		}
		if time.Since(at) >= stuckAfter {
			h.Stuck = append(h.Stuck, id)
		}
	}
	slices.Sort(h.GuardNotActive)
	slices.Sort(h.ModesNotActive)
	slices.Sort(h.Stuck)
	return h
}
