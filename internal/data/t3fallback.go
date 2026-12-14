package data

// R2.T: Fallback for T3 chats. A 30 s watcher reads T3's database read-only, runs control.Fallback (T3's own
// guards) on each usage-limited chat and moves it in place over T3's /ws (trial T4.a), then sends the bare
// continue line; T3's own resume then skips the chat because it is no longer failed (T4.b).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ServiceWare20/tec-h/internal/control"
	ownrun "github.com/ServiceWare20/tec-h/internal/own" // data already has a type named own
)

// init registers the watcher with serve: it runs while serve runs, keeps serve up in T3 mode, and adds its
// health.extras keys. Hooks run only inside serve.
func init() {
	ownrun.OnServe(RunT3Fallback)
	ownrun.KeepAlive(t3FallbackWanted)
	for _, k := range []string{"t3fallback", "t3hooks", "t3_stuck", "t3_double_send", "t3_double_send_chats"} {
		ownrun.RegisterHealth(k, func() any { return t3HealthExtras()[k] })
	}
}

var (
	t3PassEvery     = 30 * time.Second
	t3ReissueBefore = 10 * time.Minute
	// T3FallbackCopyVersion is the version of the consent text tec-h shows now (set by the settings screen, R2.U).
	// Empty never counts as consent.
	T3FallbackCopyVersion string
	// T3FallbackOutside says why fallback.json counts as changed outside tec-h (W.5), "" when it does not; then
	// consent counts as off.
	T3FallbackOutside = fallbackChangedOutside
)

// fallbackChangedOutside is W.5's check (control.Outside against watch.json, as own.FallbackOutside's source) for
// fallback.json alone, read on each call: own.FallbackOutside is refreshed only by W's 30 s pass, so at serve start the
// watcher could run first and see "not changed". It clears the same way, when tec-h saves the file again.
// An unreadable watch.json counts as changed.
// It returns why ("" = unchanged), worded as serve's changed-outside alarm.
func fallbackChangedOutside() string {
	p, err := control.FallbackPath()
	if err != nil {
		return "" // no home: LoadFallback fails the same way and consent is off
	}
	w, err := control.LoadWatch()
	if err != nil {
		return "watch.json unreadable (" + err.Error() + "), so " + p + " counts as changed outside tec-h"
	}
	out, err := control.Outside([]string{p}, w.Baseline, w.Pending)
	switch {
	case err != nil: // fallback.json itself could not be hashed (code-check-R2-U-r3 #2)
		return p + " unreadable (" + err.Error() + "), so it counts as changed outside tec-h"
	case len(out) == 0:
		return ""
	}
	return p + " changed outside tec-h"
}

const t3Continue = "Continue where you left off."

var errT3Auth = errors.New("auth")

// t3Refused is a /ws command T3 answered with a non-auth Failure.
type t3Refused struct{ msg string }

func (e t3Refused) Error() string { return "t3 refused: " + e.msg }

type t3Bearer struct {
	ID        string    `json:"sessionId"`
	Token     string    `json:"token"` // memory only: sent in the Authorization header, never logged, written or put on argv
	ExpiresAt time.Time `json:"expiresAt"`
}

type t3fb struct {
	l        *local
	sess     *t3Bearer
	authStop bool   // a second auth error this pass
	logged   string // the last off reason logged, so one reason logs once
}

type t3HealthState struct {
	fallback string
	hooks    []string
	stuck    []string
	doubles  int
	dchats   []string
}

var t3Health struct {
	mu sync.Mutex
	t3HealthState
}

func t3SetHealth(s t3HealthState) {
	t3Health.mu.Lock()
	t3Health.t3HealthState = s
	t3Health.mu.Unlock()
}

func t3Update(f func(*t3HealthState)) {
	t3Health.mu.Lock()
	f(&t3Health.t3HealthState)
	t3Health.mu.Unlock()
}

// t3HealthExtras is the health.extras entries: t3fallback (session or off reason), t3hooks (chats whose project
// settings turn hooks off, G.1.5), t3_stuck (limited chats not moved within 2 min), t3_double_send (moved chats T3
// also resumed within 10 min; alarm at > 0), t3_double_send_chats (their chat ids, one per such move).
func t3HealthExtras() map[string]any {
	t3Health.mu.Lock()
	defer t3Health.mu.Unlock()
	h := t3Health.t3HealthState
	m := map[string]any{"t3fallback": h.fallback, "t3_double_send": h.doubles}
	if h.dchats != nil {
		m["t3_double_send_chats"] = h.dchats
	}
	if h.hooks != nil {
		m["t3hooks"] = h.hooks
	}
	if h.stuck != nil {
		m["t3_stuck"] = h.stuck
	}
	return m
}

// newT3fb is the watcher, or nil when T3 mode is off: no t3 on PATH or no server-runtime.json.
func newT3fb() *t3fb {
	t3, err := exec.LookPath("t3")
	if err != nil {
		return nil
	}
	l := newLocal()
	if _, err := os.Stat(filepath.Join(l.dir, "server-runtime.json")); err != nil {
		return nil
	}
	l.t3 = t3
	return &t3fb{l: l}
}

// t3FallbackWanted is the serve keep-alive: true whenever T3 mode is on, consent or not.
func t3FallbackWanted() bool { return newT3fb() != nil }

// RunT3Fallback runs the watcher until ctx ends, then revokes its T3 session.
func RunT3Fallback(ctx context.Context) {
	f := newT3fb()
	if f == nil {
		t3SetHealth(t3HealthState{fallback: "off: no t3"})
		log.Print("t3fallback: off: no t3")
		return
	}
	defer f.endSession()
	t := time.NewTicker(t3PassEvery)
	defer t.Stop()
	for {
		f.pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (f *t3fb) off(reason string) {
	t3Update(func(h *t3HealthState) { h.fallback = "off: " + reason })
	if reason != f.logged {
		f.logged = reason
		log.Printf("t3fallback: off: %s", reason)
	}
}

func (f *t3fb) endSession() {
	if f.sess == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f.revoke(ctx, f.sess.ID)
	f.sess = nil
}

func (f *t3fb) revoke(ctx context.Context, id string) {
	if flagLike(id) != nil {
		return
	}
	if _, err := f.l.run(ctx, "", "auth", "session", "revoke", id); err != nil {
		log.Printf("t3fallback: revoke session=%s: %v", id, err)
	}
}

// issue gets a new narrow session (T4b: operate + read is enough) and revokes the one it replaces.
func (f *t3fb) issue(ctx context.Context) error {
	var s t3Bearer
	if err := f.l.json(ctx, "", &s, "auth", "session", "issue", "--scope", "orchestration:operate",
		"--scope", "orchestration:read", "--ttl", "24h", "--label", "tec-h-serve", "--json"); err != nil {
		return err
	}
	if s.ID == "" || s.Token == "" || s.ExpiresAt.IsZero() {
		return errors.New("no session in t3's answer")
	}
	old := f.sess
	f.sess = &s
	if old != nil {
		f.revoke(ctx, old.ID)
	}
	f.showSession()
	log.Printf("t3fallback: session=%s issued, expires %s", s.ID, s.ExpiresAt.Format(time.RFC3339))
	return nil
}

func (f *t3fb) showSession() {
	f.logged = ""
	line := "session=" + f.sess.ID + " expires=" + f.sess.ExpiresAt.Format(time.RFC3339)
	t3Update(func(h *t3HealthState) { h.fallback = line })
}

// origin is T3's /ws origin from server-runtime.json, refused unless it is on this machine.
func (f *t3fb) origin() (string, error) {
	b, err := os.ReadFile(filepath.Join(f.l.dir, "server-runtime.json"))
	if err != nil {
		return "", err
	}
	var rt struct{ Origin string }
	if err := json.Unmarshal(b, &rt); err != nil {
		return "", err
	}
	u, err := url.Parse(rt.Origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("origin %q is not http", rt.Origin)
	}
	switch u.Hostname() {
	case "127.0.0.1", "::1", "localhost":
		return rt.Origin, nil
	}
	return "", fmt.Errorf("origin %s is not this machine", u.Host)
}

// t3Row is one T3 chat the watcher looks at: usage-limited (failed) or running.
type t3Row struct {
	id, instance, model, root, project string
	archived, settled, pending         bool
	runID, status, errClass            string
	resetAt, runEnd                    time.Time
}

// t3RowsQuery picks each chat's latest executed run as T3's getLimitRecoveryCandidates does, for chats with a
// usage-limit error item or a running run. shortcut: the error class comes from the run's error item only, not T3's
// session lastError fallback; add it if a limit ever shows only there.
const t3RowsQuery = `
select t.thread_id,
  coalesce(json_extract(t.payload_json, '$.modelSelection.instanceId'), t.provider_instance_id, ''),
  coalesce(json_extract(t.payload_json, '$.modelSelection.model'), ''),
  coalesce(json_extract(t.payload_json, '$.worktreePath'), p.workspace_root, ''), coalesce(p.workspace_root, ''),
  t.archived_at is not null, coalesce(json_extract(t.payload_json, '$.settledOverride'), '') = 'settled',
  exists(select 1 from orchestration_v2_projection_runtime_requests q where q.thread_id = t.thread_id and q.status = 'pending'),
  r.run_id, r.status, coalesce(r.completed_at, json_extract(t.payload_json, '$.updatedAt'), t.updated_at),
  coalesce((select json_extract(i.payload_json, '$.failure.class') || char(9) || coalesce(json_extract(i.payload_json, '$.failure.resetAt'), '')
    from orchestration_v2_projection_turn_items i where i.thread_id = t.thread_id and i.run_id = r.run_id
    and i.type = 'error' and i.status = 'failed' and json_valid(i.payload_json)
    order by i.updated_at desc, i.ordinal desc limit 1), '')
from orchestration_v2_projection_threads t
left join projection_projects p on p.project_id = t.project_id
join orchestration_v2_projection_runs r on r.run_id = (select x.run_id from orchestration_v2_projection_runs x
  where x.thread_id = t.thread_id and x.status <> 'queued'
  and not (x.status = 'cancelled' and json_extract(x.payload_json, '$.startedAt') is null)
  order by x.completed_at is null desc, x.completed_at desc, x.ordinal desc, x.run_id desc limit 1)
where t.deleted_at is null and json_valid(t.payload_json) and (r.status in ('preparing', 'starting', 'running', 'waiting')
  or t.thread_id in (select e.thread_id from orchestration_v2_projection_turn_items e where e.type = 'error' and e.status = 'failed'
    and case when json_valid(e.payload_json) then json_extract(e.payload_json, '$.failure.class') = 'usage_limit' else 0 end))`

func (f *t3fb) rows(ctx context.Context) ([]t3Row, error) {
	db, err := f.l.openDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rs, err := db.QueryContext(ctx, t3RowsQuery)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []t3Row
	for rs.Next() {
		var r t3Row
		var end, failure string
		if err := rs.Scan(&r.id, &r.instance, &r.model, &r.root, &r.project, &r.archived, &r.settled, &r.pending,
			&r.runID, &r.status, &end, &failure); err != nil {
			return nil, err
		}
		r.runEnd, _ = time.Parse(time.RFC3339Nano, end)
		class, reset, _ := strings.Cut(failure, "\t")
		r.errClass = class
		r.resetAt, _ = time.Parse(time.RFC3339Nano, reset)
		out = append(out, r)
	}
	return out, rs.Err()
}

// t3Instance is the T3 provider instance of a Fallback account: claude → claudeAgent, codex → codex, and
// "<provider>:<name>" → T3's custom instance <name>.
func t3Instance(account string) string {
	if _, name, ok := strings.Cut(account, ":"); ok {
		return name
	}
	if account == "claude" {
		return "claudeAgent"
	}
	return account
}

// t3On is the step a T3 chat runs on: the configured step on its instance and model, else one named after the instance.
func t3On(r t3Row, cfg control.FallbackConfig) control.Step {
	steps := cfg.Steps
	if s, ok := cfg.Chats[r.id]; ok {
		steps = s
	}
	for _, s := range steps {
		if t3Instance(s.Account) == r.instance && s.Model == r.model {
			return s
		}
	}
	acct := r.instance
	if acct == "claudeAgent" {
		acct = "claude"
	}
	return control.Step{Account: acct, Model: r.model}
}

func (f *t3fb) pass(ctx context.Context) {
	now := time.Now()
	f.authStop = false
	rows, err := f.rows(ctx)
	if err != nil {
		log.Printf("t3fallback: read T3 database: %v", err)
	}
	f.checkHooks(rows)
	cfgPath, err := control.FallbackPath()
	var cfg control.FallbackConfig
	if err == nil {
		cfg, err = control.LoadFallback(cfgPath)
	}
	why := T3FallbackOutside()
	outside := why != ""
	if err != nil || cfg.Consent == nil || T3FallbackCopyVersion == "" || cfg.Consent.CopyVersion != T3FallbackCopyVersion || outside {
		f.endSession()
		t3Update(func(h *t3HealthState) { h.stuck = nil })
		if outside {
			why = ": " + why
		}
		f.off("consent" + why)
		return
	}
	logPath, err := control.FallbackLogPath()
	if err != nil {
		f.off(err.Error())
		return
	}
	origin, err := f.origin()
	if err != nil {
		f.endSession()
		f.off(err.Error())
		return
	}
	if f.sess == nil || now.After(f.sess.ExpiresAt.Add(-t3ReissueBefore)) {
		if err := f.issue(ctx); err != nil {
			f.off("session " + err.Error())
		}
	}
	if f.sess != nil && !now.Before(f.sess.ExpiresAt) {
		f.sess = nil // expired: T3 refuses it, and there is nothing to revoke
	}
	if f.sess != nil {
		f.showSession() // a held, valid session clears an off line left by an earlier pass
	}
	used, _ := control.ReadFallbackLog(logPath, "")
	limits := map[string]time.Time{}
	for _, r := range rows {
		if r.status == "failed" && r.errClass == "usage_limit" && r.resetAt.After(limits[t3On(r, cfg).Account]) {
			limits[t3On(r, cfg).Account] = r.resetAt
		}
	}
	lost := map[string]bool{}
	for _, e := range used { // oldest first: a chat's newest entry decides
		lost[e.Chat] = strings.HasSuffix(e.Result, t3Archived)
	}
	var stuck []string
	for _, r := range rows {
		if r.archived && lost[r.id] {
			stuck = append(stuck, r.id)
			continue
		}
		c := control.Chat{ID: r.id, RunID: r.runID, Status: r.status, ErrorClass: r.errClass, ResetAt: r.resetAt, RunEnd: r.runEnd,
			Archived: r.archived, Settled: r.settled, Pending: r.pending, On: t3On(r, cfg)}
		d := control.Fallback(c, cfg, T3FallbackCopyVersion, outside, limits, used, now)
		if !d.Move {
			continue
		}
		if f.sess == nil || f.authStop || !f.move(ctx, origin, logPath, r, c.On, d) {
			if now.Sub(r.runEnd) >= 2*time.Minute {
				stuck = append(stuck, r.id)
			}
		}
	}
	doubles, dchats := f.doubles(ctx, logPath, now)
	t3Update(func(h *t3HealthState) { h.stuck, h.doubles, h.dchats = stuck, doubles, dchats })
}

// move switches chat r to d.To and continues it; false when nothing changed in T3 (the next pass tries again).
func (f *t3fb) move(ctx context.Context, origin, logPath string, r t3Row, from control.Step, d control.FallbackDecision) bool {
	inst := t3Instance(d.To.Account)
	typ := "provider.switch" // T3's shared/model.ts: the instance changes
	if inst == r.instance {
		typ = "thread.model-selection.set"
	}
	e := control.FallbackEntry{At: time.Now(), Chat: r.id, From: from, To: d.To, Rule: d.Rule, ResetAt: r.resetAt, IdemKey: d.IdemKey}
	err := f.do(ctx, origin, map[string]any{"type": typ, "commandId": "tec-h-move:" + d.IdemKey, "threadId": r.id,
		"modelSelection": map[string]any{"instanceId": inst, "model": d.To.Model}})
	var refused t3Refused
	switch {
	case err == nil:
		sr, serr := f.l.Send(ctx, r.id, t3Continue)
		e.RunID, e.Result = sr.RunID, "moved"
		if serr != nil {
			e.Result = "failed: send: " + serr.Error()
		}
	case errors.As(err, &refused):
		if !f.moveNew(ctx, origin, r, from, d, inst, &e) {
			return false
		}
	default:
		log.Printf("t3fallback: move %s: %v", r.id, err)
		return false
	}
	if err := control.AppendFallbackLog(logPath, e); err != nil {
		log.Printf("t3fallback: fallback.log: %v", err)
	}
	log.Printf("t3fallback: %s %s → %s/%s: %s", r.id, from.Account, d.To.Account, d.To.Model, e.Result)
	return true
}

// moveNew is path (c): archive the old chat so T3's resume skips it (T4.c), then start a new one with the handoff,
// filling e. False when T3 is left as it was (nothing to log, the next pass tries again): the messages could not be
// read, the archive failed on auth or transport, or the start failed and the archive was undone.
func (f *t3fb) moveNew(ctx context.Context, origin string, r t3Row, from control.Step, d control.FallbackDecision, inst string, e *control.FallbackEntry) bool {
	msgs, err := f.messages(ctx, r.id) // before the archive, so a failed read changes nothing in T3
	if err != nil {
		log.Printf("t3fallback: read messages of %s: %v", r.id, err)
		return false
	}
	// A retry after an undone archive must not reuse a command id T3 has already applied.
	// shortcut: whether T3 v0.1.11 dedups a reused commandId and whether thread.unarchive re-arms its limit resume
	// are untrialled (T4 tried archive and settle only); the owner-login live check covers both.
	attempt := d.IdemKey + ":" + strconv.FormatInt(time.Now().UnixNano(), 36)
	// The undo runs on a context that outlives serve's, so a stop mid-move still puts the chat back.
	undo := func() error {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return f.do(uctx, origin, map[string]any{"type": "thread.unarchive", "commandId": "tec-h-unarchive:" + attempt, "threadId": r.id})
	}
	err = f.do(ctx, origin, map[string]any{"type": "thread.archive", "commandId": "tec-h-archive:" + attempt, "threadId": r.id})
	var refused t3Refused
	if errors.As(err, &refused) {
		e.Result = "failed: T3 will resume this chat at " + r.resetAt.Local().Format("15:04") + "; Tec-h can't move it without a double send"
		return true
	}
	if err != nil {
		log.Printf("t3fallback: archive %s: %v", r.id, err)
		if err := undo(); err != nil { // T3 may have applied the archive before its reply was lost
			log.Printf("t3fallback: unarchive %s: %v", r.id, err)
		}
		return false
	}
	text, turns := control.HandoffParts(from, msgs)
	res, err := f.l.Start(ctx, r.project, text, ModelChoice{Provider: inst, Model: d.To.Model}, nil)
	if err == nil {
		e.Result, e.RunID, e.Turns, e.Bytes = "moved", f.latestRun(ctx, res.ThreadID), turns, len(text)
		log.Printf("t3fallback: %s continued in %s", r.id, res.ThreadID)
		return true
	}
	log.Printf("t3fallback: start for %s: %v", r.id, err)
	if undo() == nil {
		return false
	}
	e.Result = "failed: start: " + err.Error() + "; " + t3Archived
	return true
}

// t3Archived ends the fallback.log result of a chat path (c) archived with no new chat; each pass raises t3_stuck for
// such a chat while T3 still shows it archived.
const t3Archived = "the chat is archived in T3: unarchive it there to go on"

// latestRun is the newest run of a chat ("" if T3 has not recorded one yet): path (c)'s handoff send, for fallback.log.
func (f *t3fb) latestRun(ctx context.Context, thread string) string {
	db, err := f.l.openDB()
	if err != nil {
		return ""
	}
	defer db.Close()
	var id string
	_ = db.QueryRowContext(ctx, `select run_id from orchestration_v2_projection_runs where thread_id = ?
		order by ordinal desc limit 1`, thread).Scan(&id)
	return id
}

func (f *t3fb) messages(ctx context.Context, id string) ([]control.Msg, error) {
	db, err := f.l.openDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rs, err := db.QueryContext(ctx, `select role, coalesce(json_extract(payload_json, '$.text'), '')
		from orchestration_v2_projection_messages where thread_id = ? and json_valid(payload_json)
		order by created_at, message_id`, id)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []control.Msg
	for rs.Next() {
		var m control.Msg
		if err := rs.Scan(&m.Role, &m.Text); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rs.Err()
}

// do sends one /ws command; on an auth error it re-issues the session once and retries. A second auth error stops
// moves for this pass.
func (f *t3fb) do(ctx context.Context, origin string, cmd map[string]any) error {
	err := f.dispatch(ctx, origin, cmd)
	if !errors.Is(err, errT3Auth) {
		return err
	}
	if ierr := f.issue(ctx); ierr != nil {
		f.authStop = true
		f.off("session " + ierr.Error())
		return err
	}
	if err = f.dispatch(ctx, origin, cmd); errors.Is(err, errT3Auth) {
		f.authStop = true
		f.off("session auth")
	}
	return err
}

// t3NoRedirect sends the token to exactly one address: a redirect comes back as a refused upgrade.
var t3NoRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// dispatch sends cmd as one orchestration.dispatchCommand RPC (Effect RPC over JSON, as T3's web client) and waits
// for its Exit. Auth errors (T4b): a refused upgrade, a socket the server closes, or an EnvironmentAuthorizationError.
func (f *t3fb) dispatch(ctx context.Context, origin string, cmd map[string]any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(origin, "http")+"/ws?orchestrationProtocol=2",
		&websocket.DialOptions{HTTPClient: t3NoRedirect, HTTPHeader: http.Header{"Authorization": {"Bearer " + f.sess.Token}}})
	if err != nil {
		if resp != nil {
			return errT3Auth
		}
		return err
	}
	defer c.CloseNow()
	req, _ := json.Marshal(map[string]any{"_tag": "Request", "id": "1", "tag": "orchestration.dispatchCommand", "payload": cmd, "headers": []any{}})
	if err := c.Write(ctx, websocket.MessageText, req); err != nil {
		return err
	}
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) != -1 || errors.Is(err, io.EOF) {
				return errT3Auth
			}
			return err
		}
		var msgs []struct {
			Tag  string `json:"_tag"`
			Exit struct {
				Tag string `json:"_tag"`
			}
		}
		if len(b) > 0 && b[0] != '[' {
			b = append(append([]byte{'['}, b...), ']')
		}
		if err := json.Unmarshal(b, &msgs); err != nil {
			return fmt.Errorf("t3 /ws: %w", err)
		}
		for _, m := range msgs {
			switch m.Tag {
			case "Ping":
				if err := c.Write(ctx, websocket.MessageText, []byte(`{"_tag":"Pong"}`)); err != nil {
					return err
				}
			case "Exit":
				if m.Exit.Tag == "Success" {
					c.Close(websocket.StatusNormalClosure, "")
					return nil
				}
				if strings.Contains(string(b), "EnvironmentAuthorizationError") {
					return errT3Auth
				}
				return t3Refused{head(string(b), 300)}
			case "Defect", "ClientProtocolError":
				return t3Refused{head(string(b), 300)}
			}
		}
	}
}

// checkHooks finds running chats whose project settings say "disableAllHooks": true (T3b: no hook runs there, so
// no hook can report it).
func (f *t3fb) checkHooks(rows []t3Row) {
	var off []string
	for _, r := range rows {
		if r.status == "failed" || r.root == "" {
			continue
		}
		// Claude's precedence: settings.local.json, when it sets the key, wins over settings.json.
		for _, name := range []string{"settings.local.json", "settings.json"} {
			p := filepath.Join(r.root, ".claude", name)
			b, err := os.ReadFile(p)
			var s struct{ DisableAllHooks *bool }
			if err != nil || json.Unmarshal(b, &s) != nil || s.DisableAllHooks == nil {
				continue
			}
			if *s.DisableAllHooks {
				off = append(off, "off "+r.id+" "+p)
			}
			break
		}
	}
	t3Update(func(h *t3HealthState) { h.hooks = off })
}

// doubles counts tec-h moves of the last 24 h that T3 also resumed (a limit-resume message) within 10 min, and
// lists their chats once each.
func (f *t3fb) doubles(ctx context.Context, logPath string, now time.Time) (n int, chats []string) {
	es, err := control.ReadFallbackLog(logPath, "")
	if err != nil {
		return 0, nil
	}
	db, err := f.l.openDB()
	if err != nil {
		return 0, nil
	}
	defer db.Close()
	const iso = "2006-01-02T15:04:05.000Z"
	for _, e := range es {
		if e.Result != "moved" || now.Sub(e.At) > 24*time.Hour {
			continue
		}
		var c int
		_ = db.QueryRowContext(ctx, `select count(*) from orchestration_v2_projection_messages where thread_id = ?
			and message_id like 'limit-resume:%' and created_at > ? and created_at <= ?`,
			e.Chat, e.At.UTC().Format(iso), e.At.Add(10*time.Minute).UTC().Format(iso)).Scan(&c)
		if c > 0 {
			n++
			if !slices.Contains(chats, e.Chat) {
				chats = append(chats, e.Chat)
			}
		}
	}
	return n, chats
}
