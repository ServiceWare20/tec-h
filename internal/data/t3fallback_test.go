package data

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ServiceWare20/tec-h/internal/control"
	ownrun "github.com/ServiceWare20/tec-h/internal/own"
)

const t3Token = "TOKMARK-secret" // the fake t3 hands out TOKMARK-secret-<n>; nothing tec-h writes may hold it

// fakeT3Script records every exec (argv, then its environment and stdin) in $FAKE_T3_EVENTS and answers like t3 0.1.11.
const fakeT3Script = `#!/bin/sh
d="$FAKE_T3_STATE"
printf 'EXEC %s\n' "$*" >> "$FAKE_T3_EVENTS"
env | sed 's/^/ENV /' >> "$FAKE_T3_EVENTS"
case "$1 $2 $3" in
"auth session issue")
  if [ -f "$d/issue-fail" ]; then echo "t3 server not running" >&2; exit 1; fi
  n=$(cat "$d/n" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$d/n"
  printf '{"sessionId":"sid-%s","token":"` + t3Token + `-%s","method":"bearer-access-token","scopes":["orchestration:operate","orchestration:read"],"expiresAt":"%s"}\n' $n $n "$(cat "$d/expires")"
  exit 0;;
"auth session revoke "*) echo "Revoked session $4."; exit 0;;
esac
case "$1 $2" in
"thread send") printf 'STDIN %s\n' "$(cat)" >> "$FAKE_T3_EVENTS"; echo '{"runId":"run-new","delivery":"started","messageId":"m-new"}';;
"thread start") printf 'STDIN %s\n' "$(cat)" >> "$FAKE_T3_EVENTS"
  if [ -f "$d/start-fail" ]; then echo "start failed" >&2; exit 1; fi
  if [ -f "$d/start-block" ]; then exec sleep 30; fi
  echo '{"threadId":"thread-new"}';;
*) echo "unknown" >&2; exit 2;;
esac
`

type t3world struct {
	t                 *testing.T
	home, state, evts string
	ud                string
	db                *sql.DB
	ws                *wsFake
	logs              *bytes.Buffer
}

// wsFake is T3's /ws: it answers each connection with the next mode (default ok) and records every command.
type wsFake struct {
	mu      sync.Mutex
	modes   []string
	cmds    []map[string]any
	auths   []string
	paths   []string
	applied map[string]bool // command ids answered Success
	evts    string
}

func (w *wsFake) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	mode := "ok"
	if len(w.modes) > 0 {
		mode, w.modes = w.modes[0], w.modes[1:]
	}
	w.auths = append(w.auths, r.Header.Get("Authorization"))
	w.paths = append(w.paths, r.URL.Path)
	w.mu.Unlock()
	if r.URL.Path != "/ws" || r.URL.Query().Get("orchestrationProtocol") != "2" {
		http.Error(rw, "bad path", 404)
		return
	}
	if mode == "redirect" {
		http.Redirect(rw, r, "/elsewhere", http.StatusTemporaryRedirect)
		return
	}
	if mode == "reject" { // T4b: a revoked token fails the upgrade
		http.Error(rw, "Session token revoked.", http.StatusUnauthorized)
		return
	}
	c, err := websocket.Accept(rw, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := r.Context()
	_, b, err := c.Read(ctx)
	if err != nil {
		return
	}
	var req struct {
		Tag     string `json:"_tag"`
		Method  string `json:"tag"`
		Payload map[string]any
	}
	_ = json.Unmarshal(b, &req)
	if req.Tag != "Request" || req.Method != "orchestration.dispatchCommand" {
		return
	}
	w.mu.Lock()
	w.cmds = append(w.cmds, req.Payload)
	appendLine(w.evts, "WS "+req.Payload["type"].(string))
	w.mu.Unlock()
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"_tag":"Ping"}`))
	if _, b, err := c.Read(ctx); err != nil || !strings.Contains(string(b), "Pong") {
		return
	}
	id, _ := req.Payload["commandId"].(string)
	w.mu.Lock()
	if mode == "ok" && w.applied[id] {
		mode = "refuse" // a command id T3 already applied is not applied again
	}
	if mode == "ok" {
		if w.applied == nil {
			w.applied = map[string]bool{}
		}
		w.applied[id] = true
	}
	w.mu.Unlock()
	var exit string
	switch mode {
	case "close": // T4b: revoke closes a held socket
		c.Close(websocket.StatusPolicyViolation, "")
		return
	case "scope":
		exit = `{"_tag":"Failure","cause":[{"_tag":"Fail","error":{"_tag":"EnvironmentAuthorizationError","message":"The authenticated token is missing required scope: orchestration:operate."}}]}`
	case "refuse":
		exit = `{"_tag":"Failure","cause":[{"_tag":"Fail","error":{"_tag":"OrchestrationCommandRejected","message":"unknown command"}}]}`
	default:
		exit = `{"_tag":"Success","value":{"sequence":71}}`
	}
	_ = c.Write(ctx, websocket.MessageText, []byte(`[{"_tag":"Exit","requestId":"1","exit":`+exit+`}]`))
	c.Close(websocket.StatusNormalClosure, "")
}

func (w *wsFake) types() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, c := range w.cmds {
		out = append(out, c["type"].(string))
	}
	return out
}

func appendLine(path, line string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(line + "\n")
}

const t3fbSchema = agentSchema + `
create table orchestration_v2_projection_turn_items (turn_item_id text primary key, thread_id text not null, run_id text, node_id text, ordinal integer not null, type text not null, status text not null, updated_at text not null, payload_json text not null);
create table projection_projects (project_id text, title text, workspace_root text, updated_at text, deleted_at text, archived_at text, pinned_at text);`

// newT3World builds a temp HOME with a fake t3 first on PATH, T3's database, server-runtime.json pointing at a fake /ws,
// consent given (copy v1) and steps claude/opus-5-5 → codex/gpt-6-luna.
func newT3World(t *testing.T) *t3world {
	home := t.TempDir()
	w := &t3world{t: t, home: home, state: filepath.Join(home, "fake"), evts: filepath.Join(home, "events.log"), ud: filepath.Join(home, ".t3", "userdata")}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("PATH", w.state+":/usr/bin:/bin")
	t.Setenv("FAKE_T3_STATE", w.state)
	t.Setenv("FAKE_T3_EVENTS", w.evts)
	must(t, os.MkdirAll(w.state, 0o700))
	must(t, os.WriteFile(filepath.Join(w.state, "t3"), []byte(fakeT3Script), 0o755))
	w.setExpires(time.Now().Add(24 * time.Hour))
	must(t, os.MkdirAll(w.ud, 0o700))
	db, err := sql.Open("sqlite", filepath.Join(w.ud, "statev2.sqlite"))
	must(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(t3fbSchema)
	must(t, err)
	w.db = db
	w.exec(`insert into projection_projects values ('p1','Proj',?,'2026-12-01',null,null,null)`, filepath.Join(home, "proj"))
	w.ws = &wsFake{evts: w.evts}
	srv := httptest.NewServer(w.ws)
	t.Cleanup(srv.Close)
	w.setOrigin(srv.URL)
	w.consent("v1")
	oldEvery, oldVer, oldOutside := t3PassEvery, T3FallbackCopyVersion, T3FallbackOutside
	t3PassEvery, T3FallbackCopyVersion = 20*time.Millisecond, "v1"
	w.logs = &bytes.Buffer{}
	log.SetOutput(w.logs)
	t.Cleanup(func() {
		t3PassEvery, T3FallbackCopyVersion, T3FallbackOutside = oldEvery, oldVer, oldOutside
		log.SetOutput(os.Stderr)
		t3SetHealth(t3HealthState{})
	})
	return w
}

func (w *t3world) exec(q string, args ...any) {
	w.t.Helper()
	_, err := w.db.Exec(q, args...)
	must(w.t, err)
}

func (w *t3world) setOrigin(origin string) {
	must(w.t, os.WriteFile(filepath.Join(w.ud, "server-runtime.json"), []byte(`{"version":1,"port":3773,"origin":"`+origin+`"}`), 0o600))
}

func (w *t3world) setExpires(at time.Time) {
	must(w.t, os.WriteFile(filepath.Join(w.state, "expires"), []byte(at.UTC().Format(time.RFC3339Nano)), 0o600))
}

func (w *t3world) consent(version string) {
	p, err := control.FallbackPath()
	must(w.t, err)
	cfg := control.FallbackConfig{Steps: []control.Step{{Account: "claude", Model: "claude-opus-5-5"}, {Account: "codex", Model: "gpt-6-luna"}}}
	if version != "none" {
		cfg.Consent = &control.Consent{At: time.Now(), CopyVersion: version}
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	must(w.t, err)
	// as tec-h saves it: through watch.json, so W.5 knows the hash
	must(w.t, control.UpdateWatch(context.Background(), func(wa *control.Watch) error { return wa.Save(p, b) }))
}

// editOutside changes fallback.json the way another program would: no watch.json baseline for the new bytes.
func (w *t3world) editOutside() {
	p, err := control.FallbackPath()
	must(w.t, err)
	b, err := os.ReadFile(p)
	must(w.t, err)
	must(w.t, os.WriteFile(p, append(b, ' '), 0o600))
}

// TestT3FallbackOutsideWired: through the real wiring (no swapped var), fallback.json changed outside tec-h turns
// consent off: the held session is revoked and a limited chat is not moved.
func TestT3FallbackOutsideWired(t *testing.T) {
	w := newT3World(t)
	f := w.passes(1)
	w.editOutside()
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	f.pass(context.Background())
	if got := w.execs(); len(got) != 2 || got[1] != "auth session revoke sid-1" {
		t.Fatalf("execs = %q, want issue then revoke", got)
	}
	if len(w.ws.types()) != 0 || len(w.fallbackLog()) != 0 {
		t.Errorf("moved: ws %v log %+v", w.ws.types(), w.fallbackLog())
	}
	p, _ := control.FallbackPath()
	if h := health()["t3fallback"]; h != "off: consent: "+p+" changed outside tec-h" {
		t.Errorf("health = %v, want the reason serve's alarm gives", h)
	}
}

// TestT3FallbackWatchUnreadable: a watch.json tec-h cannot read means it cannot vouch for fallback.json: consent off,
// and health says why.
func TestT3FallbackWatchUnreadable(t *testing.T) {
	w := newT3World(t)
	must(t, os.WriteFile(filepath.Join(w.home, ".local", "state", "tec-h", "watch.json"), []byte("{torn"), 0o600))
	w.passes(1)
	p, _ := control.FallbackPath()
	h, _ := health()["t3fallback"].(string)
	if len(w.execs()) != 0 || !strings.HasPrefix(h, "off: consent: watch.json unreadable (") ||
		!strings.HasSuffix(h, "), so "+p+" counts as changed outside tec-h") {
		t.Errorf("execs %q health %q", w.execs(), h)
	}
}

// code-check-R2-U-r3 #2: a fallback.json that cannot be hashed is named as unreadable, not as watch.json.
func TestT3FallbackFileUnreadable(t *testing.T) {
	newT3World(t)
	p, _ := control.FallbackPath()
	must(t, os.MkdirAll(filepath.Dir(p), 0o700))
	must(t, os.WriteFile(p, []byte("{}"), 0o600))
	must(t, os.Chmod(p, 0))
	t.Cleanup(func() { os.Chmod(p, 0o600) })
	if why := fallbackChangedOutside(); !strings.HasPrefix(why, p+" unreadable (") || strings.Contains(why, "watch.json") {
		t.Errorf("why = %q", why)
	}
}

// TestT3FallbackOutsideServe: in a real serve, a fallback.json changed outside before start never gets a session,
// whichever of W's pass and the T3 watcher runs first.
func TestT3FallbackOutsideServe(t *testing.T) {
	w := newT3World(t)
	w.editOutside()
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	root, err := os.MkdirTemp("/tmp", "r2t")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	must(t, os.Chmod(root, 0o700))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- (&ownrun.Server{Root: root}).Run(ctx) }()
	c := &ownrun.Client{Socket: filepath.Join(root, "run.sock")}
	var h ownrun.ServeHealth
	p, _ := control.FallbackPath()
	want := "off: consent: " + p + " changed outside tec-h" // the same text as serve's own alarm
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if h, err = c.Health(context.Background()); err == nil && h.Extras["t3fallback"] == want &&
			strings.Contains(fmt.Sprint(h.Extras["control"]), p+" changed outside tec-h") {
			break
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve: %v", err)
	}
	if h.Extras["t3fallback"] != want || !strings.Contains(fmt.Sprint(h.Extras["control"]), p+" changed outside tec-h") {
		t.Fatalf("health extras = %v (err %v)", h.Extras, err)
	}
	if n := w.count("auth session issue"); n != 0 || len(w.ws.types()) != 0 {
		t.Errorf("issued %d sessions, ws %v", n, w.ws.types())
	}
}

// limited adds thread id on claudeAgent/claude-opus-5-5 whose latest run failed on a usage limit at ended, reset at reset.
func (w *t3world) limited(id string, ended, reset time.Time) {
	iso := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
	p, _ := json.Marshal(map[string]any{"modelSelection": map[string]any{"instanceId": "claudeAgent", "model": "claude-opus-5-5"}, "updatedAt": iso(ended)})
	w.exec(`insert into orchestration_v2_projection_threads values (?, 'p1', 'T', 'claudeAgent', 'full-access', 'default', null, ?, ?, null, null, ?, 'claudeAgent')`, id, iso(ended), iso(ended), string(p))
	w.exec(`insert into orchestration_v2_projection_runs values (?, ?, 2, 'claudeAgent', null, 'failed', ?, ?, '{"rootNodeId":"n1"}', 'claudeAgent')`, id+"-run2", id, iso(ended), iso(ended))
	fp, _ := json.Marshal(map[string]any{"failure": map[string]any{"class": "usage_limit", "resetAt": iso(reset)}})
	w.exec(`insert into orchestration_v2_projection_turn_items values (?, ?, ?, 'n1', 1, 'error', 'failed', ?, ?)`, id+"-err", id, id+"-run2", iso(ended), string(fp))
	w.exec(`insert into orchestration_v2_projection_messages values (?, ?, ?, null, 'user', 0, ?, ?, '{"text":"first ask"}', null)`, id+"-m1", id, id+"-run2", iso(ended.Add(-time.Minute)), iso(ended))
}

// ranAgain records the run tec-h's send started: the thread is no longer failed.
func (w *t3world) ranAgain(id, status string) {
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	w.exec(`insert into orchestration_v2_projection_runs values (?, ?, 3, 'codex', null, ?, ?, ?, '{}', 'codex')`, id+"-run3", id, status, now, now)
}

func (w *t3world) events() string {
	b, _ := os.ReadFile(w.evts)
	return string(b)
}

// execs is every t3 argv, in order.
func (w *t3world) execs() []string {
	var out []string
	for _, l := range strings.Split(w.events(), "\n") {
		if a, ok := strings.CutPrefix(l, "EXEC "); ok {
			out = append(out, a)
		}
	}
	return out
}

func (w *t3world) count(prefix string) int {
	n := 0
	for _, a := range w.execs() {
		if strings.HasPrefix(a, prefix) {
			n++
		}
	}
	return n
}

func (w *t3world) fallbackLog() []control.FallbackEntry {
	p, err := control.FallbackLogPath()
	must(w.t, err)
	es, err := control.ReadFallbackLog(p, "")
	must(w.t, err)
	return es
}

func (w *t3world) passes(n int) *t3fb {
	f := newT3fb()
	if f == nil {
		w.t.Fatal("newT3fb: nil with t3 present")
	}
	for range n {
		f.pass(context.Background())
	}
	return f
}

// noToken: no tec-h log line, t3 argv or environment, and no file under HOME holds the token.
func (w *t3world) noToken() {
	w.t.Helper()
	if strings.Contains(w.logs.String(), t3Token) {
		w.t.Errorf("log holds the token:\n%s", w.logs)
	}
	for _, l := range strings.Split(w.events(), "\n") {
		if strings.Contains(l, t3Token) {
			w.t.Errorf("an exec carries the token: %q", l)
		}
	}
	filepath.Walk(w.home, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && p != w.evts && p != filepath.Join(w.state, "t3") { // the fake's own source holds the marker
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(t3Token)) {
				w.t.Errorf("file %s holds the token", p)
			}
		}
		return nil
	})
}

func health() map[string]any { return t3HealthExtras() }

func TestT3FallbackMovesOnceInPlace(t *testing.T) {
	w := newT3World(t)
	now := time.Now()
	w.limited("th-a", now.Add(-time.Minute), now.Add(time.Hour))
	w.passes(3) // the DB still says failed after the move: the idem key in fallback.log stops a second one
	if got := w.ws.types(); len(got) != 1 || got[0] != "provider.switch" {
		t.Fatalf("ws commands = %v, want one provider.switch", got)
	}
	c := w.ws.cmds[0]
	if sel := c["modelSelection"].(map[string]any); sel["instanceId"] != "codex" || sel["model"] != "gpt-6-luna" || c["threadId"] != "th-a" {
		t.Errorf("switch = %v", c)
	}
	if !strings.HasPrefix(w.ws.auths[0], "Bearer "+t3Token+"-1") {
		t.Errorf("token not in the Authorization header: %q", w.ws.auths[0][:min(12, len(w.ws.auths[0]))])
	}
	if n := w.count("thread send th-a - --json"); n != 1 {
		t.Fatalf("sends = %d, want 1\n%s", n, strings.Join(w.execs(), "\n"))
	}
	if !strings.Contains(w.events(), "STDIN Continue where you left off.\n") {
		t.Errorf("path (a) must send the bare line")
	}
	es := w.fallbackLog()
	if len(es) != 1 || es[0].Result != "moved" || es[0].RunID != "run-new" || es[0].To.Account != "codex" || es[0].From.Account != "claude" {
		t.Fatalf("fallback.log = %+v", es)
	}
	// T3's guard on the post-move state: the new run means no resume from T3 and none from tec-h.
	w.ranAgain("th-a", "completed")
	w.passes(2)
	if n := w.count("thread send"); n != 1 || len(w.ws.types()) != 1 {
		t.Errorf("after the new run: sends %d, ws %v", n, w.ws.types())
	}
	d := control.Fallback(control.Chat{ID: "th-a", RunID: "th-a-run3", Status: "completed"}, control.FallbackConfig{}, "v1", false, nil, nil, now)
	if d.Move {
		t.Errorf("guard on post-move state moved")
	}
	w.noToken()
	for _, a := range w.execs() {
		if strings.Contains(a, "mcp") || strings.Contains(a, "configure") {
			t.Errorf("MCP route used: %s", a)
		}
	}
}

func TestT3FallbackIssueArgs(t *testing.T) {
	w := newT3World(t)
	w.passes(1)
	want := "auth session issue --scope orchestration:operate --scope orchestration:read --ttl 24h --label tec-h-serve --json"
	if got := w.execs(); len(got) != 1 || got[0] != want {
		t.Fatalf("execs = %q, want [%q]", got, want)
	}
	if h := health()["t3fallback"]; !strings.HasPrefix(h.(string), "session=sid-1 expires=") {
		t.Errorf("health = %v", h)
	}
}

func TestT3FallbackRunIssuesAndRevokes(t *testing.T) {
	w := newT3World(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { RunT3Fallback(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.HasPrefix(health()["t3fallback"].(string), "session=") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	got := w.execs()
	if len(got) < 2 || !strings.HasPrefix(got[0], "auth session issue") || got[len(got)-1] != "auth session revoke sid-1" {
		t.Fatalf("execs = %q, want issue first and revoke sid-1 last", got)
	}
	if w.count("auth session issue") != 1 {
		t.Errorf("issued more than once: %q", got)
	}
	w.noToken()
}

// TestT3FallbackServeRegistration: serve runs the watcher, shows its health and revokes the session when it stops.
func TestT3FallbackServeRegistration(t *testing.T) {
	w := newT3World(t)
	root, err := os.MkdirTemp("/tmp", "r2t") // a short path: the socket name has a length limit
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	must(t, os.Chmod(root, 0o700))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- (&ownrun.Server{Root: root}).Run(ctx) }()
	c := &ownrun.Client{Socket: filepath.Join(root, "run.sock")}
	var h ownrun.ServeHealth
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if h, err = c.Health(context.Background()); err == nil {
			if s, _ := h.Extras["t3fallback"].(string); strings.HasPrefix(s, "session=sid-1") {
				break
			}
		}
	}
	if s, _ := h.Extras["t3fallback"].(string); !strings.HasPrefix(s, "session=sid-1") {
		t.Fatalf("serve health extras = %v (err %v)", h.Extras, err)
	}
	for _, k := range []string{"t3hooks", "t3_stuck", "t3_double_send"} {
		if _, ok := h.Extras[k]; !ok {
			t.Errorf("health extras lack %s: %v", k, h.Extras)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
	}
	if got := w.execs(); got[len(got)-1] != "auth session revoke sid-1" {
		t.Errorf("execs = %q, want revoke sid-1 when serve stops", got)
	}
}

func TestT3FallbackNoT3(t *testing.T) {
	w := newT3World(t)
	t.Setenv("PATH", "/usr/bin:/bin")
	if t3FallbackWanted() {
		t.Error("wanted without t3")
	}
	RunT3Fallback(context.Background()) // returns at once
	if len(w.execs()) != 0 {
		t.Errorf("execs = %q", w.execs())
	}
	if h := health()["t3fallback"]; h != "off: no t3" {
		t.Errorf("health = %v", h)
	}
	t.Setenv("PATH", w.state+":/usr/bin:/bin")
	must(t, os.Remove(filepath.Join(w.ud, "server-runtime.json")))
	if t3FallbackWanted() || newT3fb() != nil {
		t.Error("wanted without server-runtime.json")
	}
}

func TestT3FallbackWanted(t *testing.T) {
	w := newT3World(t)
	if !t3FallbackWanted() {
		t.Error("not wanted with consent on")
	}
	w.consent("none")
	if !t3FallbackWanted() {
		t.Error("not wanted with consent off: the keep-alive follows T3 mode only")
	}
}

func TestT3FallbackConsentOff(t *testing.T) {
	for name, set := range map[string]func(w *t3world){
		"none":         func(w *t3world) { w.consent("none") },
		"old copy":     func(w *t3world) { w.consent("v0") },
		"no copy here": func(w *t3world) { T3FallbackCopyVersion = ""; w.consent("") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newT3World(t)
			set(w)
			w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
			w.passes(2)
			if len(w.execs()) != 0 || len(w.ws.types()) != 0 || len(w.fallbackLog()) != 0 {
				t.Fatalf("consent off: execs %q ws %v", w.execs(), w.ws.types())
			}
			if h := health()["t3fallback"]; h != "off: consent" {
				t.Errorf("health = %v", h)
			}
		})
	}
}

func TestT3FallbackConsentWithdrawnRevokes(t *testing.T) {
	w := newT3World(t)
	f := w.passes(1)
	w.consent("none")
	f.pass(context.Background())
	if got := w.execs(); len(got) != 2 || got[1] != "auth session revoke sid-1" {
		t.Fatalf("execs = %q", got)
	}
}

// TestT3FallbackOutside: fallback.json changed outside tec-h (W.5) counts as consent off.
func TestT3FallbackOutside(t *testing.T) {
	w := newT3World(t)
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	changed := func() string { return "x changed outside tec-h" }
	T3FallbackOutside = changed
	f := w.passes(1)
	if len(w.execs()) != 0 || len(w.ws.types()) != 0 {
		t.Fatalf("outside: execs %q ws %v", w.execs(), w.ws.types())
	}
	if h := health()["t3fallback"]; h != "off: consent: x changed outside tec-h" {
		t.Errorf("health = %v", h)
	}
	T3FallbackOutside = func() string { return "" }
	f.pass(context.Background()) // a session is issued (and th-a moves)
	T3FallbackOutside = changed
	f.pass(context.Background())
	if got := w.execs(); got[len(got)-1] != "auth session revoke sid-1" {
		t.Errorf("held session not revoked when outside turned on: %q", got)
	}
}

func TestT3FallbackIssueFailure(t *testing.T) {
	w := newT3World(t)
	must(t, os.WriteFile(filepath.Join(w.state, "issue-fail"), nil, 0o600))
	w.limited("th-a", time.Now().Add(-3*time.Minute), time.Now().Add(time.Hour))
	w.passes(3)
	if n := w.count("auth session issue"); n != 3 {
		t.Errorf("issue calls = %d over 3 passes, want one each", n)
	}
	if n := strings.Count(w.logs.String(), "t3 server not running"); n != 1 {
		t.Errorf("failure logged %d times, want once:\n%s", n, w.logs)
	}
	h := health()
	if s, _ := h["t3fallback"].(string); !strings.HasPrefix(s, "off: session ") {
		t.Errorf("health = %v", h["t3fallback"])
	}
	if st, _ := h["t3_stuck"].([]string); len(st) != 1 || st[0] != "th-a" {
		t.Errorf("stuck = %v", h["t3_stuck"])
	}
	if len(w.ws.types()) != 0 || w.count("thread send") != 0 {
		t.Error("moved without a session")
	}
}

func TestT3FallbackReissueBeforeExpiry(t *testing.T) {
	w := newT3World(t)
	w.setExpires(time.Now().Add(5 * time.Minute))
	w.passes(2)
	got := w.execs()
	if len(got) != 3 || !strings.HasPrefix(got[1], "auth session issue") || got[2] != "auth session revoke sid-1" {
		t.Fatalf("execs = %q, want issue, issue, revoke sid-1", got)
	}
}

func TestT3FallbackAuthErrors(t *testing.T) {
	for _, mode := range []string{"scope", "reject", "close"} {
		t.Run(mode, func(t *testing.T) {
			w := newT3World(t)
			w.ws.modes = []string{mode}
			w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
			w.passes(1)
			if n := w.count("auth session issue"); n != 2 {
				t.Fatalf("issues = %d, want 2 (one re-issue)\n%q", n, w.execs())
			}
			if !strings.HasPrefix(w.ws.auths[len(w.ws.auths)-1], "Bearer "+t3Token+"-2") {
				t.Error("retry did not use the new token")
			}
			if w.count("thread send th-a") != 1 {
				t.Errorf("not moved after re-issue: %q", w.execs())
			}
			w.noToken()
		})
	}
	t.Run("twice", func(t *testing.T) {
		w := newT3World(t)
		w.ws.modes = []string{"scope", "scope"}
		w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
		f := w.passes(1)
		if w.count("auth session issue") != 2 || w.count("thread send") != 0 || len(w.fallbackLog()) != 0 {
			t.Fatalf("execs %q log %v", w.execs(), w.fallbackLog())
		}
		if h := health()["t3fallback"]; h != "off: session auth" {
			t.Errorf("health = %v", h)
		}
		f.pass(context.Background()) // next pass tries again
		if w.count("thread send th-a") != 1 {
			t.Errorf("next pass did not move: %q", w.execs())
		}
		if h, _ := health()["t3fallback"].(string); !strings.HasPrefix(h, "session=sid-2 ") {
			t.Errorf("health after a good pass = %q, want the held session", h)
		}
	})
	t.Run("redirect", func(t *testing.T) { // the token goes to exactly one address: a redirect is a refused upgrade
		w := newT3World(t)
		w.ws.modes = []string{"redirect"}
		w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
		w.passes(1)
		if slices.Contains(w.ws.paths, "/elsewhere") {
			t.Fatalf("followed the redirect: %v", w.ws.paths)
		}
		if w.count("auth session issue") != 2 || w.count("thread send th-a") != 1 {
			t.Errorf("execs %q", w.execs())
		}
	})
}

func TestT3FallbackPathC(t *testing.T) {
	w := newT3World(t)
	w.ws.modes = []string{"refuse"}
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	w.exec(`insert into orchestration_v2_projection_runs values ('run-h1', 'thread-new', 1, 'codex', null, 'running', '2026-12-13T00:00:00.000Z', null, '{}', 'codex')`)
	w.passes(2)
	ev := w.events()
	ia, is := strings.Index(ev, "WS thread.archive"), strings.Index(ev, "EXEC thread start")
	if ia < 0 || is < 0 || ia > is {
		t.Fatalf("want archive before start:\n%s", ev)
	}
	if !strings.Contains(ev, "EXEC thread start "+filepath.Join(w.home, "proj")+" - --provider codex --model gpt-6-luna --json") {
		t.Errorf("start argv:\n%s", strings.Join(w.execs(), "\n"))
	}
	if !strings.Contains(ev, "STDIN Continued from claude/claude-opus-5-5 after a usage limit.") || !strings.Contains(ev, "user: first ask") {
		t.Errorf("path (c) must send the handoff:\n%s", ev)
	}
	if w.count("thread send") != 0 || w.count("thread start") != 1 {
		t.Errorf("execs %q", w.execs())
	}
	if es := w.fallbackLog(); len(es) != 1 || es[0].Result != "moved" || es[0].RunID != "run-h1" {
		t.Errorf("log = %+v, want moved with the handoff's run id", es)
	}
}

// TestT3FallbackPathCStartFails: a failed start puts the archived chat back, logs nothing, raises t3_stuck and is
// tried again on the next pass.
func TestT3FallbackPathCStartFails(t *testing.T) {
	w := newT3World(t)
	w.ws.modes = []string{"refuse", "ok", "ok", "refuse"} // switch, archive, unarchive; next pass: switch
	w.limited("th-a", time.Now().Add(-3*time.Minute), time.Now().Add(time.Hour))
	must(t, os.WriteFile(filepath.Join(w.state, "start-fail"), nil, 0o600))
	f := w.passes(1)
	if got := w.ws.types(); !slices.Equal(got, []string{"provider.switch", "thread.archive", "thread.unarchive"}) {
		t.Fatalf("ws = %v", got)
	}
	if es := w.fallbackLog(); len(es) != 0 {
		t.Fatalf("logged %+v: the idem key would end all retries", es)
	}
	if st, _ := health()["t3_stuck"].([]string); !slices.Equal(st, []string{"th-a"}) {
		t.Errorf("stuck = %v", health()["t3_stuck"])
	}
	must(t, os.Remove(filepath.Join(w.state, "start-fail")))
	f.pass(context.Background())
	if es := w.fallbackLog(); len(es) != 1 || es[0].Result != "moved" || w.count("thread start") != 2 {
		t.Errorf("retry: log %+v execs %q", es, w.execs())
	}
	if st := health()["t3_stuck"]; st != nil {
		t.Errorf("stuck after the move = %v", st)
	}
}

// TestT3FallbackPathCLost: start and unarchive both fail; the chat is archived with no continuation, so it is
// logged with the notice and stays in t3_stuck.
func TestT3FallbackPathCLost(t *testing.T) {
	w := newT3World(t)
	w.ws.modes = []string{"refuse", "ok", "refuse"}
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	must(t, os.WriteFile(filepath.Join(w.state, "start-fail"), nil, 0o600))
	w.passes(1)
	es := w.fallbackLog()
	if len(es) != 1 || !strings.HasPrefix(es[0].Result, "failed: start: ") || !strings.Contains(es[0].Result, "archived in T3") {
		t.Fatalf("log = %+v", es)
	}
	// The alarm is rebuilt from fallback.log while the chat stays archived, so a serve restart (a new watcher) keeps it.
	w.exec(`update orchestration_v2_projection_threads set archived_at = '2026-12-13T00:00:00.000Z' where thread_id = 'th-a'`)
	w.passes(1)
	if st, _ := health()["t3_stuck"].([]string); !slices.Equal(st, []string{"th-a"}) {
		t.Errorf("stuck after a restart = %v", health()["t3_stuck"])
	}
	w.exec(`update orchestration_v2_projection_threads set archived_at = null where thread_id = 'th-a'`)
	w.passes(1)
	if st := health()["t3_stuck"]; st != nil {
		t.Errorf("stuck after the owner unarchived = %v", st)
	}
}

// TestT3FallbackPathCServeStops: serve stops while the new chat starts; the archive is still undone and nothing is
// logged, so the next serve tries again.
func TestT3FallbackPathCServeStops(t *testing.T) {
	w := newT3World(t)
	w.ws.modes = []string{"refuse"}
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	must(t, os.WriteFile(filepath.Join(w.state, "start-block"), nil, 0o600))
	f := newT3fb()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.pass(ctx); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(w.events(), "EXEC thread start") && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if got := w.ws.types(); !slices.Equal(got, []string{"provider.switch", "thread.archive", "thread.unarchive"}) {
		t.Fatalf("ws = %v, want the archive undone", got)
	}
	if es := w.fallbackLog(); len(es) != 0 {
		t.Errorf("logged %+v", es)
	}
}

// TestT3FallbackArchiveLostReply: the archive's reply is lost (T3 may have applied it); a best-effort unarchive puts
// the chat back so the next pass can try again.
func TestT3FallbackArchiveLostReply(t *testing.T) {
	w := newT3World(t)
	w.ws.modes = []string{"refuse", "close", "close", "ok"}
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	w.passes(1)
	if got := w.ws.types(); !slices.Equal(got, []string{"provider.switch", "thread.archive", "thread.archive", "thread.unarchive"}) {
		t.Fatalf("ws = %v", got)
	}
}

// TestT3FallbackArchiveUndoFails: when the undo after a lost archive reply fails too, the error is logged.
func TestT3FallbackArchiveUndoFails(t *testing.T) {
	w := newT3World(t)
	w.ws.modes = []string{"refuse", "close", "close", "refuse"}
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	w.passes(1)
	if !strings.Contains(w.logs.String(), "t3fallback: unarchive th-a: ") {
		t.Errorf("undo error not logged:\n%s", w.logs)
	}
}

// TestT3FallbackLostThenMoved: only a chat whose newest log entry is the "archived" one is stuck; a later entry
// (the owner unarchived it and a later limit moved it) clears it even while T3 shows it archived again.
func TestT3FallbackLostThenMoved(t *testing.T) {
	w := newT3World(t)
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	w.exec(`update orchestration_v2_projection_threads set archived_at = '2026-12-13T00:00:00.000Z' where thread_id = 'th-a'`)
	p, err := control.FallbackLogPath()
	must(t, err)
	must(t, control.AppendFallbackLog(p, control.FallbackEntry{At: time.Now().Add(-24 * time.Hour), Chat: "th-a", IdemKey: "k1", Result: "failed: start: x; " + t3Archived}))
	w.passes(1)
	if st, _ := health()["t3_stuck"].([]string); !slices.Equal(st, []string{"th-a"}) {
		t.Fatalf("stuck = %v", health()["t3_stuck"])
	}
	must(t, control.AppendFallbackLog(p, control.FallbackEntry{At: time.Now().Add(-time.Hour), Chat: "th-a", IdemKey: "k2", Result: "moved"}))
	w.passes(1)
	if st := health()["t3_stuck"]; st != nil {
		t.Errorf("stuck after a later move = %v", st)
	}
}

// TestT3FallbackExpiredSession: a held session past its expiry is dropped; with a failing re-issue health says off
// and no /ws call is made.
func TestT3FallbackExpiredSession(t *testing.T) {
	w := newT3World(t)
	f := w.passes(1)
	f.sess.ExpiresAt = time.Now().Add(-time.Minute)
	must(t, os.WriteFile(filepath.Join(w.state, "issue-fail"), nil, 0o600))
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	f.pass(context.Background())
	if h, _ := health()["t3fallback"].(string); !strings.HasPrefix(h, "off: session ") {
		t.Errorf("health = %q", h)
	}
	if len(w.ws.types()) != 0 {
		t.Errorf("ws = %v with an expired session", w.ws.types())
	}
}

// TestT3FallbackPathCNoMessages: the messages are read before the archive; a failed read changes nothing in T3.
func TestT3FallbackPathCNoMessages(t *testing.T) {
	w := newT3World(t)
	w.ws.modes = []string{"refuse"}
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	w.exec(`drop table orchestration_v2_projection_messages`)
	w.passes(1)
	if got := w.ws.types(); !slices.Equal(got, []string{"provider.switch"}) || len(w.fallbackLog()) != 0 {
		t.Fatalf("ws %v log %+v", got, w.fallbackLog())
	}
}

// TestT3FallbackArchiveRetryable: an archive that fails on auth or transport, not a refusal, is tried again.
func TestT3FallbackArchiveRetryable(t *testing.T) {
	w := newT3World(t)
	w.ws.modes = []string{"refuse", "close", "close"} // switch refused, archive auth error twice
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	f := w.passes(1)
	if len(w.fallbackLog()) != 0 || w.count("thread start") != 0 {
		t.Fatalf("log %+v execs %q", w.fallbackLog(), w.execs())
	}
	f.pass(context.Background())
	if es := w.fallbackLog(); len(es) != 1 || es[0].Result != "moved" {
		t.Errorf("next pass: log %+v", es)
	}
}

func TestT3FallbackRefusedNotice(t *testing.T) {
	w := newT3World(t)
	w.ws.modes = []string{"refuse", "refuse"}
	reset := time.Now().Add(time.Hour)
	w.limited("th-a", time.Now().Add(-time.Minute), reset)
	w.passes(2)
	if w.count("thread") != 0 {
		t.Fatalf("sent without a move: %q", w.execs())
	}
	es := w.fallbackLog()
	want := "failed: T3 will resume this chat at " + reset.Format("15:04") + "; Tec-h can't move it without a double send"
	if len(es) != 1 || es[0].Result != want {
		t.Fatalf("log = %+v, want %q", es, want)
	}
}

func TestT3FallbackOriginRefused(t *testing.T) {
	for _, origin := range []string{"http://10.0.0.5:3773", "ftp://127.0.0.1:3773"} {
		t.Run(origin, func(t *testing.T) {
			w := newT3World(t)
			w.setOrigin(origin)
			w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
			w.passes(1)
			if len(w.execs()) != 0 || len(w.ws.types()) != 0 {
				t.Fatalf("execs %q", w.execs())
			}
			if h, _ := health()["t3fallback"].(string); !strings.HasPrefix(h, "off: origin") {
				t.Errorf("health = %v", h)
			}
		})
	}
	t.Run("revokes", func(t *testing.T) {
		w := newT3World(t)
		f := w.passes(1)
		w.setOrigin("http://10.0.0.5:3773")
		f.pass(context.Background())
		if got := w.execs(); got[len(got)-1] != "auth session revoke sid-1" {
			t.Errorf("execs = %q, want the held session revoked", got)
		}
	})
}

func TestT3FallbackReadOnly(t *testing.T) {
	newT3World(t)
	f := newT3fb()
	db, err := f.l.openDB()
	must(t, err)
	defer db.Close()
	if _, err := db.Exec(`create table x (a)`); err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("write through the watcher's handle: %v", err)
	}
}

func TestT3FallbackHooksOff(t *testing.T) {
	w := newT3World(t)
	p, _ := json.Marshal(map[string]any{"modelSelection": map[string]any{"instanceId": "claudeAgent", "model": "m"}})
	w.exec(`insert into orchestration_v2_projection_threads values ('th-r', 'p1', 'T', 'claudeAgent', 'full-access', 'default', null, '2026-12-13T00:00:00.000Z', '2026-12-13T00:00:00.000Z', null, null, ?, 'claudeAgent')`, string(p))
	w.exec(`insert into orchestration_v2_projection_runs values ('r1', 'th-r', 1, 'claudeAgent', null, 'running', '2026-12-13T00:00:00.000Z', null, '{}', 'claudeAgent')`)
	w.passes(1)
	if h := health()["t3hooks"]; h != nil {
		t.Errorf("without the file: %v", h)
	}
	f := filepath.Join(w.home, "proj", ".claude", "settings.local.json")
	must(t, os.MkdirAll(filepath.Dir(f), 0o700))
	must(t, os.WriteFile(f, []byte(`{"disableAllHooks":true}`), 0o600))
	w.passes(1)
	if h, _ := health()["t3hooks"].([]string); len(h) != 1 || h[0] != "off th-r "+f {
		t.Errorf("t3hooks = %v", health()["t3hooks"])
	}
	// settings.local.json wins: project true, local false → hooks run
	proj := filepath.Join(w.home, "proj", ".claude", "settings.json")
	must(t, os.WriteFile(proj, []byte(`{"disableAllHooks":true}`), 0o600))
	must(t, os.WriteFile(f, []byte(`{"disableAllHooks":false}`), 0o600))
	w.passes(1)
	if h := health()["t3hooks"]; h != nil {
		t.Errorf("local false over project true: %v", h)
	}
	must(t, os.WriteFile(f, []byte(`{}`), 0o600)) // local silent: project decides
	w.passes(1)
	if h, _ := health()["t3hooks"].([]string); len(h) != 1 || h[0] != "off th-r "+proj {
		t.Errorf("t3hooks = %v", health()["t3hooks"])
	}
}

func TestT3FallbackDoubleSend(t *testing.T) {
	w := newT3World(t)
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	w.passes(1)
	if n := health()["t3_double_send"]; n != 0 {
		t.Fatalf("double sends = %v before any", n)
	}
	later := time.Now().Add(time.Second).UTC().Format("2006-01-02T15:04:05.000Z")
	w.exec(`insert into orchestration_v2_projection_messages values ('limit-resume:x', 'th-a', null, null, 'user', 0, ?, ?, '{"text":"Continue where you left off."}', null)`, later, later)
	w.passes(1)
	if n := health()["t3_double_send"]; n != 1 {
		t.Errorf("double sends = %v, want 1", n)
	}
}

func TestT3FallbackDoubleSendChats(t *testing.T) {
	w := newT3World(t)
	w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
	w.passes(1)
	if c := health()["t3_double_send_chats"]; c != nil {
		t.Fatalf("double-send chats = %v before any, want none", c)
	}
	later := time.Now().Add(time.Second).UTC().Format("2006-01-02T15:04:05.000Z")
	w.exec(`insert into orchestration_v2_projection_messages values ('limit-resume:x', 'th-a', null, null, 'user', 0, ?, ?, '{"text":"Continue where you left off."}', null)`, later, later)
	w.passes(1)
	if c, _ := health()["t3_double_send_chats"].([]string); len(c) != 1 || c[0] != "th-a" || health()["t3_double_send"] != 1 {
		t.Errorf("double-send chats = %v (count %v), want [th-a] (1)", health()["t3_double_send_chats"], health()["t3_double_send"])
	}
	// A second double-sent move of the same chat counts again but names the chat once.
	p, err := control.FallbackLogPath()
	must(t, err)
	e := w.fallbackLog()[0]
	e.At, e.IdemKey = e.At.Add(-time.Second), e.IdemKey+":2"
	must(t, control.AppendFallbackLog(p, e))
	w.passes(1)
	if c, _ := health()["t3_double_send_chats"].([]string); len(c) != 1 || c[0] != "th-a" || health()["t3_double_send"] != 2 {
		t.Errorf("after a second move: chats = %v (count %v), want [th-a] (2)", health()["t3_double_send_chats"], health()["t3_double_send"])
	}
}

// TestT3FallbackLogsTurns: path (c) logs the handoff's turns and size; an in-place move (whole transcript) logs 0.
func TestT3FallbackLogsTurns(t *testing.T) {
	t.Run("fresh start", func(t *testing.T) {
		w := newT3World(t)
		w.ws.modes = []string{"refuse"}
		w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
		w.passes(2)
		want := control.Handoff(control.Step{Account: "claude", Model: "claude-opus-5-5"}, []control.Msg{{Role: "user", Text: "first ask"}})
		if es := w.fallbackLog(); len(es) != 1 || es[0].Turns != 1 || es[0].Bytes != len(want) {
			t.Errorf("log = %+v, want turns 1 and bytes %d", es, len(want))
		}
	})
	t.Run("in place", func(t *testing.T) {
		w := newT3World(t)
		w.limited("th-a", time.Now().Add(-time.Minute), time.Now().Add(time.Hour))
		w.passes(1)
		if es := w.fallbackLog(); len(es) != 1 || es[0].Turns != 0 || es[0].Bytes != 0 {
			t.Errorf("log = %+v, want turns and bytes 0", es)
		}
	})
}
