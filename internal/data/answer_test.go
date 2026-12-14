package data

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

const fullScope = "orchestration:read orchestration:operate settings:write source-control:write"

type grant struct{ challenge, redirect, client string }

type mcpCall struct {
	header http.Header
	body   map[string]any
}

// fakeT3 is T3's OAuth and /mcp endpoints on 127.0.0.1; its URL is the origin in server-runtime.json.
// It keeps the list the fake `t3 auth session list` prints and adds a row for every token it issues, as T3 does.
type fakeT3 struct {
	t        *testing.T
	origin   string
	sessions string

	mu        sync.Mutex
	n         int
	calls     []string
	clients   map[string]string // client_id -> client_name (the session label)
	grants    map[string]grant  // authorization code -> what it was issued for
	tokens    map[string]string // token -> label
	codes     []string          // authorization codes issued
	rows      []map[string]any
	decision  map[string]any
	tokenForm url.Values
	mcp       []mcpCall

	decisionStatus int
	registerStatus int
	redirectTo     func(redirect string, q url.Values) string
	scope          string
	mcpStatus      int
	respondErr     string
	hang           chan struct{}
}

func fakeT3Server(t *testing.T) *fakeT3 {
	t.Helper()
	f := &fakeT3{t: t, clients: map[string]string{}, grants: map[string]grant{}, tokens: map[string]string{}, scope: fullScope}
	must(t, json.Unmarshal([]byte(readFile(t, "../../testdata/sessions.json")), &f.rows))
	f.sessions = filepath.Join(t.TempDir(), "sessions.json")
	f.writeRows()
	t.Setenv("FAKE_T3_SESSIONS", f.sessions)
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	f.origin = srv.URL
	f.setOrigin(f.origin)
	return f
}

func (f *fakeT3) setOrigin(origin string) {
	ud := filepath.Join(os.Getenv("HOME"), ".t3", "userdata")
	must(f.t, os.MkdirAll(ud, 0o755))
	must(f.t, os.WriteFile(filepath.Join(ud, "server-runtime.json"), []byte(`{"origin":"`+origin+`","pid":1}`), 0o644))
}

func (f *fakeT3) writeRows() {
	b, err := json.Marshal(f.rows)
	must(f.t, err)
	must(f.t, os.WriteFile(f.sessions, b, 0o600))
}

func (f *fakeT3) setLabels(labels ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = nil
	for _, l := range labels {
		f.rows = append(f.rows, map[string]any{"sessionId": "s-" + l, "subject": "mcp-client", "client": map[string]any{"label": l}})
	}
	f.writeRows()
}

func secret(prefix string) string {
	b := make([]byte, 32)
	rand.Read(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

func (f *fakeT3) grant(challenge, redirect, client string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	code := secret("ac")
	f.grants[code] = grant{challenge, redirect, client}
	f.codes = append(f.codes, code)
	return code
}

// issue makes a session as T3 does at the token call: a token and a session row labelled with the client's name.
func (f *fakeT3) issue(label string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	tok := secret("eyJ2IjoxLCJraW5kIjoic2Vzc2lvbiJ9.")
	f.tokens[tok] = label
	f.rows = append(f.rows, map[string]any{"sessionId": fmt.Sprintf("s-new-%d", f.n), "subject": "mcp-client", "client": map[string]any{"label": label}})
	f.writeRows()
	return tok
}

func (f *fakeT3) rowID(label string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rows {
		if r["client"].(map[string]any)["label"] == label {
			return r["sessionId"].(string)
		}
	}
	return ""
}

func (f *fakeT3) called(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.calls, path)
}

func (f *fakeT3) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeT3) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls = append(f.calls, r.URL.Path)
	f.mu.Unlock()
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	switch r.URL.Path {
	case "/oauth/mcp/register":
		f.mu.Lock()
		status := f.registerStatus
		f.mu.Unlock()
		if status != 0 {
			reply(status, map[string]string{"error": "server_error"})
			return
		}
		var b struct {
			ClientName   string   `json:"client_name"`
			RedirectURIs []string `json:"redirect_uris"`
		}
		json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		id := fmt.Sprintf("client-%d", len(f.clients)+1)
		f.clients[id] = b.ClientName
		f.mu.Unlock()
		reply(201, map[string]any{"client_id": id, "client_name": b.ClientName, "redirect_uris": b.RedirectURIs})
	case "/oauth/mcp/decision":
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		f.mu.Lock()
		f.decision = b
		hang, status, redirectTo := f.hang, f.decisionStatus, f.redirectTo
		f.mu.Unlock()
		if hang != nil {
			select {
			case <-hang:
			case <-r.Context().Done():
				return
			}
		}
		if status != 0 {
			reply(status, map[string]string{"error": "invalid_request", "message": "SERVER-SECRET-MSG: that pairing code is not valid"})
			return
		}
		auth, _ := b["authorization"].(map[string]any)
		str := func(k string) string { s, _ := auth[k].(string); return s }
		q := url.Values{"code": {f.grant(str("code_challenge"), str("redirect_uri"), str("client_id"))}, "state": {str("state")}, "iss": {f.origin}}
		to := str("redirect_uri") + "?" + q.Encode()
		if redirectTo != nil {
			to = redirectTo(str("redirect_uri"), q)
		}
		reply(200, map[string]string{"redirectTo": to})
	case "/oauth/mcp/token":
		r.ParseForm()
		f.mu.Lock()
		f.tokenForm = r.PostForm
		g, ok := f.grants[r.PostForm.Get("code")]
		delete(f.grants, r.PostForm.Get("code"))
		label, scope := f.clients[g.client], f.scope
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge || r.PostForm.Get("redirect_uri") != g.redirect ||
			r.PostForm.Get("client_id") != g.client || r.PostForm.Get("grant_type") != "authorization_code" {
			reply(400, map[string]string{"error": "invalid_grant"})
			return
		}
		reply(200, map[string]any{"access_token": f.issue(label), "token_type": "Bearer", "expires_in": 2592000, "scope": scope})
	case "/mcp":
		f.serveMCP(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeT3) serveMCP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	f.mcp = append(f.mcp, mcpCall{r.Header.Clone(), body})
	_, known := f.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	status, respondErr := f.mcpStatus, f.respondErr
	f.mu.Unlock()
	if status == 0 && !known {
		status = 401
	}
	if status != 0 {
		w.WriteHeader(status)
		fmt.Fprint(w, `{"error":"invalid_mcp_credential","message":"SERVER-SECRET-MSG"}`)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch body["method"] {
	case "initialize":
		w.Header().Set("Mcp-Session-Id", "mcp-session-1")
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": body["id"], "result": map[string]any{"protocolVersion": "2025-06-18"}})
	case "notifications/initialized":
		w.WriteHeader(202)
	default:
		text := `{"sequence":80043}`
		if respondErr != "" {
			text = `{"_tag":"OrchestratorMcpFailure","code":"` + respondErr + `","message":"Child runtime mode full-access is broader than parent mode approval-required."}`
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": body["id"],
			"result": map[string]any{"isError": respondErr != "", "content": []any{map[string]any{"type": "text", "text": text}}}})
	}
}

// xdg points the session file at a fresh config folder, never the real ~/.config/tec-h.
func xdg(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", d)
	return d
}

func sessionFile(t *testing.T) string {
	t.Helper()
	p, err := sessionPath()
	must(t, err)
	return p
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// t3Cmds is every fake `t3` call so far, each as one space-joined line.
func t3Cmds(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "t3.log"))
	if os.IsNotExist(err) {
		return nil
	}
	must(t, err)
	var cmds []string
	for _, c := range strings.Split(string(b), "--\n") {
		if c = strings.TrimSpace(c); c != "" {
			cmds = append(cmds, strings.ReplaceAll(c, "\n", " "))
		}
	}
	return cmds
}

func revokes(t *testing.T) []string {
	t.Helper()
	var ids []string
	for _, c := range t3Cmds(t) {
		if id, ok := strings.CutPrefix(c, "auth session revoke "); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

func clearT3Log(t *testing.T) {
	t.Helper()
	if err := os.Remove(filepath.Join(os.Getenv("HOME"), "t3.log")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// writeSession stores a valid session for label, as SignIn would, and returns its token.
func writeSession(t *testing.T, f *fakeT3, label string) string {
	t.Helper()
	tok := f.issue(label)
	p := sessionFile(t)
	must(t, os.MkdirAll(filepath.Dir(p), 0o700))
	b, _ := json.Marshal(map[string]any{"origin": f.origin, "label": label, "token": tok, "expiresAt": time.Now().Add(30 * 24 * time.Hour)})
	must(t, os.WriteFile(p, b, 0o600))
	return tok
}

// waitingQuestions adds request rq1 on t1 with a single-select, a multi-select and a free-text question.
func waitingQuestions(w *world) map[string]Answer {
	w.runtimeRequest("rq1", "t1", "user_input", "pending", 1)
	w.item("t1", "user_input_request", "waiting", 1, map[string]any{"requestId": "rq1", "questions": []any{
		question("Which DB?", "DB", false, "Postgres", "SQLite"),
		question("Which parts?", "Parts", true, "API", "UI", "Docs"),
		question("Name it", "Name", false, "x", "y"),
		question("Why", "Why", false, "Speed", "Cost"),
	}})
	return map[string]Answer{
		"Which DB?":    {Picks: []string{"Postgres"}},
		"Which parts?": {Picks: []string{"API", "UI"}},
		"Name it":      {Other: "my own name"},
		"Why":          {Picks: []string{"Cost"}, Other: "and it is simple"},
	}
}

func TestAnswerRefusesEmptyQuestions(t *testing.T) {
	w := newWorld(t)
	xdg(t)
	f := fakeT3Server(t)
	writeSession(t, f, "tec-h-abc123")
	clearT3Log(t)
	w.runtimeRequest("rq0", "t1", "user_input", "pending", 1)
	err := newLocal().Answer(context.Background(), "t1", "rq0", map[string]Answer{})
	if !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("a question request with no questions: want ErrNoAnswer, got %v", err)
	}
	if f.callCount() != 0 || len(t3Cmds(t)) != 0 {
		t.Fatalf("nothing may be sent: http %v, t3 %v", f.calls, t3Cmds(t))
	}
}

func TestAnswerNoSessionAsksSignIn(t *testing.T) {
	w := newWorld(t)
	xdg(t)
	f := fakeT3Server(t)
	ans := waitingQuestions(w)
	if err := newLocal().Answer(context.Background(), "t1", "rq1", ans); !errors.Is(err, ErrSignIn) {
		t.Fatalf("want ErrSignIn, got %v", err)
	}
	if f.callCount() != 0 || len(t3Cmds(t)) != 0 {
		t.Fatalf("no call before sign-in: http %v, t3 %v", f.calls, t3Cmds(t))
	}
}

func TestSessionFileRefused(t *testing.T) {
	w := newWorld(t)
	xdg(t)
	f := fakeT3Server(t)
	ans := waitingQuestions(w)
	good := func() map[string]any {
		return map[string]any{"origin": f.origin, "label": "tec-h-abc123", "token": "tok", "expiresAt": time.Now().Add(time.Hour).Format(time.RFC3339)}
	}
	for name, c := range map[string]struct {
		mode os.FileMode
		edit func(map[string]any)
		raw  string
	}{
		"mode 0644":       {mode: 0o644},
		"mode 0640":       {mode: 0o640},
		"not JSON":        {mode: 0o600, raw: "{not json"},
		"token missing":   {mode: 0o600, edit: func(m map[string]any) { delete(m, "token") }},
		"another origin":  {mode: 0o600, edit: func(m map[string]any) { m["origin"] = "http://127.0.0.1:1" }},
		"expired":         {mode: 0o600, edit: func(m map[string]any) { m["expiresAt"] = time.Now().Add(-time.Hour).Format(time.RFC3339) }},
		"expires in 30 s": {mode: 0o600, edit: func(m map[string]any) { m["expiresAt"] = time.Now().Add(30 * time.Second).Format(time.RFC3339) }},
	} {
		m := good()
		if c.edit != nil {
			c.edit(m)
		}
		b, _ := json.Marshal(m)
		if c.raw != "" {
			b = []byte(c.raw)
		}
		p := sessionFile(t)
		must(t, os.MkdirAll(filepath.Dir(p), 0o700))
		must(t, os.WriteFile(p, b, 0o600))
		must(t, os.Chmod(p, c.mode))
		if err := newLocal().Answer(context.Background(), "t1", "rq1", ans); !errors.Is(err, ErrSignIn) {
			t.Errorf("%s: want ErrSignIn, got %v", name, err)
		}
		if exists(p) {
			t.Errorf("%s: the file must be removed", name)
		}
		if f.callCount() != 0 {
			t.Errorf("%s: no HTTP call, got %v", name, f.calls)
		}
	}
}

func TestAnswer401DeletesSession(t *testing.T) {
	w := newWorld(t)
	xdg(t)
	f := fakeT3Server(t)
	writeSession(t, f, "tec-h-abc123")
	f.mcpStatus = 401
	if err := newLocal().Answer(context.Background(), "t1", "rq1", waitingQuestions(w)); !errors.Is(err, ErrSignIn) {
		t.Fatalf("want ErrSignIn, got %v", err)
	}
	if exists(sessionFile(t)) {
		t.Fatal("a 401 removes the session file")
	}
}

func TestAnswerKeepsSessionOnError(t *testing.T) {
	w := newWorld(t)
	xdg(t)
	f := fakeT3Server(t)
	tok := writeSession(t, f, "tec-h-abc123")
	ans := waitingQuestions(w)
	clearT3Log(t)
	f.mcpStatus = 500
	err := newLocal().Answer(context.Background(), "t1", "rq1", ans)
	if err == nil || !strings.Contains(err.Error(), "initialize") || !strings.Contains(err.Error(), "500") {
		t.Fatalf("want an error naming the step and 500, got %v", err)
	}
	if strings.Contains(err.Error(), tok) || strings.Contains(err.Error(), "SERVER-SECRET-MSG") {
		t.Fatalf("the error carries the token or the body: %v", err)
	}
	if !exists(sessionFile(t)) {
		t.Fatal("a 500 keeps the session")
	}
	if len(t3Cmds(t)) != 0 {
		t.Fatalf("no t3 call: %v", t3Cmds(t))
	}
	f.mcpStatus, f.respondErr = 0, "runtime_mode_escalation_denied"
	err = newLocal().Answer(context.Background(), "t1", "rq1", ans)
	if err == nil || !strings.Contains(err.Error(), "respond") || !strings.Contains(err.Error(), "runtime_mode_escalation_denied") {
		t.Fatalf("a refused respond names the step and T3's code: %v", err)
	}
	if strings.Contains(err.Error(), "broader") || !exists(sessionFile(t)) {
		t.Fatalf("no server message in the error; session kept: %v", err)
	}
}

func TestAnswerRefusesNonLoopbackOrigin(t *testing.T) {
	w := newWorld(t)
	xdg(t)
	f := fakeT3Server(t)
	ans := waitingQuestions(w)
	writeSession(t, f, "tec-h-abc123")
	f.setOrigin("http://10.0.0.5:3773")
	if err := newLocal().Answer(context.Background(), "t1", "rq1", ans); err == nil || errors.Is(err, ErrSignIn) {
		t.Fatalf("Answer: want the loopback refusal, got %v", err)
	}
	if _, err := newLocal().SignIn(context.Background(), "FULL-ABCDEFGHJKMN"); err == nil {
		t.Fatal("SignIn: want the loopback refusal")
	}
	if f.callCount() != 0 {
		t.Fatalf("no HTTP call: %v", f.calls)
	}
	f.setOrigin("http://localhost:3773")
	if _, err := newLocal().origin(); err != nil {
		t.Fatalf("localhost is loopback: %v", err)
	}
	must(t, os.Remove(filepath.Join(os.Getenv("HOME"), ".t3", "userdata", "server-runtime.json")))
	if err := newLocal().Answer(context.Background(), "t1", "rq1", ans); err == nil || !strings.HasPrefix(err.Error(), "T3 is not running on ") {
		t.Fatalf("missing server-runtime.json: %v", err)
	}
}

// The S0.T2 wire record (run 2c): Bearer, Accept json + event-stream, the Mcp-Session-Id from initialize sent back,
// MCP-Protocol-Version after initialize, answers keyed by question id with a label string for one pick.
func TestAnswerWireForm(t *testing.T) {
	w := newWorld(t)
	xdg(t)
	f := fakeT3Server(t)
	tok := writeSession(t, f, "tec-h-abc123")
	must(t, newLocal().Answer(context.Background(), "t1", "rq1", waitingQuestions(w)))
	if len(f.mcp) != 3 {
		t.Fatalf("want initialize, initialized, tools/call; got %d calls", len(f.mcp))
	}
	for i, c := range f.mcp {
		h := c.header
		if h.Get("Authorization") != "Bearer "+tok || h.Get("Accept") != "application/json, text/event-stream" || h.Get("Content-Type") != "application/json" {
			t.Fatalf("call %d headers: %v", i, h)
		}
		if want := map[bool]string{true: "", false: "mcp-session-1"}[i == 0]; h.Get("Mcp-Session-Id") != want {
			t.Fatalf("call %d Mcp-Session-Id %q, want %q", i, h.Get("Mcp-Session-Id"), want)
		}
		if want := map[bool]string{true: "", false: "2025-06-18"}[i == 0]; h.Get("MCP-Protocol-Version") != want {
			t.Fatalf("call %d MCP-Protocol-Version %q", i, h.Get("MCP-Protocol-Version"))
		}
	}
	init := f.mcp[0].body
	if init["method"] != "initialize" || init["params"].(map[string]any)["protocolVersion"] != "2025-06-18" || init["id"] == nil {
		t.Fatalf("initialize: %v", init)
	}
	if n := f.mcp[1].body; n["method"] != "notifications/initialized" || n["id"] != nil {
		t.Fatalf("initialized is a notification: %v", n)
	}
	call := f.mcp[2].body
	want := map[string]any{"name": "t3_pending_request", "arguments": map[string]any{"action": "respond", "threadId": "t1", "requestId": "rq1",
		"answers": map[string]any{
			"Which DB?":    "Postgres",
			"Which parts?": []any{"API", "UI"},
			"Name it":      "my own name",
			"Why":          []any{"Cost", "and it is simple"},
		}}}
	if call["method"] != "tools/call" || !reflect.DeepEqual(call["params"], want) {
		t.Fatalf("tools/call:\n%v\nwant\n%v", call["params"], want)
	}
	if !exists(sessionFile(t)) {
		t.Fatal("the session is kept after an answer")
	}
}

func checkCode(t *testing.T, raw, want string) {
	t.Helper()
	got, err := parseCode(raw)
	if err != nil || got != want {
		t.Errorf("%q: got %q %v, want %q", raw, got, err, want)
	}
}

func TestSignInCodeForms(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	checkCode(t, "FULL-ABCDEFGHJKMN", "FULL-ABCDEFGHJKMN")
	checkCode(t, "full-abcdefghjkmn", "FULL-ABCDEFGHJKMN")
	checkCode(t, "  full-abcd efgh jkmn \n", "FULL-ABCDEFGHJKMN")
	checkCode(t, "FULL-ABCD-EFGH-JKMN", "FULL-ABCDEFGHJKMN")
	checkCode(t, "ABCD-EFGH-JKMN", "ABCDEFGHJKMN")
	checkCode(t, "23456789wxyz", "23456789WXYZ")
	for raw, want := range map[string]string{
		"SUPERVISED-ABCDEFGHJKMN": "This is a Supervised code. Make a Full access code.",
		"auto-ABCDEFGHJKMN":       "This is an Auto code. Make a Full access code.",
		"EDITS-ABCDEFGHJKMN":      "This is an Auto-accept edits code. Make a Full access code.",
		"READ-ABCDEFGHJKMN":       "This is a Read-only code. Make a Full access code.",
		"hello":                   "That is not a T3 code.",
		"":                        "That is not a T3 code.",
		"SUPERVISED-ABC":          "That is not a T3 code.",
		"FULL-ABCDEFGHJKM":        "That is not a T3 code.",
		"ABCDEFGHJKM0":            "That is not a T3 code.",
		"ABCDEFGHJKM1":            "That is not a T3 code.",
		"ABCDEFGHJKMI":            "That is not a T3 code.",
		"ABCDEFGHJKMO":            "That is not a T3 code.",
		"PAIR-ABCDEFGHJKMN":       "That is not a T3 code.",
	} {
		_, err := newLocal().SignIn(context.Background(), raw)
		if err == nil || err.Error() != want {
			t.Errorf("%q: got %v, want %q", raw, err, want)
		}
	}
	if f.callCount() != 0 {
		t.Fatalf("a refused code makes no HTTP call: %v", f.calls)
	}
}

// signedInFile checks the stored session: mode 0600 in a 0700 folder, exactly the four keys, expiresAt = now + expires_in.
func signedInFile(t *testing.T, f *fakeT3, res SignInResult) {
	t.Helper()
	p := sessionFile(t)
	if fi, err := os.Stat(filepath.Dir(p)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("config folder: %v %v", fi.Mode(), err)
	}
	fi, err := os.Stat(p)
	must(t, err)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("session file mode %v", fi.Mode())
	}
	var m map[string]any
	must(t, json.Unmarshal([]byte(readFile(t, p)), &m))
	keys := slices.Sorted(func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	})
	if !reflect.DeepEqual(keys, []string{"expiresAt", "label", "origin", "token"}) {
		t.Fatalf("file keys %v", keys)
	}
	exp, err := time.Parse(time.RFC3339, m["expiresAt"].(string))
	must(t, err)
	if d := time.Until(exp) - 30*24*time.Hour; d > 5*time.Second || d < -5*time.Second || !exp.Equal(res.ExpiresAt) {
		t.Fatalf("expiresAt %v (result %v)", exp, res.ExpiresAt)
	}
	if m["origin"] != f.origin || m["label"] != res.Label || f.tokens[m["token"].(string)] != res.Label {
		t.Fatalf("file %v, result %+v", m, res)
	}
	if !regexp.MustCompile(`^tec-h-[0-9a-f]{6}$`).MatchString(res.Label) {
		t.Fatalf("label %q", res.Label)
	}
}

func TestSignInFlow(t *testing.T) {
	setup(t)
	cfg := xdg(t)
	must(t, os.MkdirAll(filepath.Join(cfg, "tec-h"), 0o755))
	must(t, os.Chmod(filepath.Join(cfg, "tec-h"), 0o755))
	state := filepath.Join(cfg, "tec-h", "state.json")
	must(t, os.WriteFile(state, []byte(`{"views":{"live":true}}`), 0o600))
	f := fakeT3Server(t)

	res, err := newLocal().SignIn(context.Background(), "full-abcd efgh jkmn")
	must(t, err)
	auth := f.decision["authorization"].(map[string]any)
	if d := f.decision["decision"].(map[string]any); !reflect.DeepEqual(d, map[string]any{"_tag": "pairing-code", "access": "full-access", "code": "FULL-ABCDEFGHJKMN"}) {
		t.Fatalf("decision %v", d)
	}
	ch, _ := auth["code_challenge"].(string)
	if auth["response_type"] != "code" || auth["redirect_uri"] != "http://127.0.0.1/tec-h-callback" || len(ch) != 43 ||
		auth["code_challenge_method"] != "S256" || auth["state"] == "" || auth["resource"] != f.origin+"/mcp" || auth["client_id"] != "client-1" {
		t.Fatalf("authorization %v", auth)
	}
	sum := sha256.Sum256([]byte(f.tokenForm.Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != ch || f.tokenForm.Get("resource") != f.origin+"/mcp" {
		t.Fatalf("token call %v", f.tokenForm)
	}
	signedInFile(t, f, res)
	if res.Warning != "" || readFile(t, state) != `{"views":{"live":true}}` {
		t.Fatalf("warning %q, state.json %q", res.Warning, readFile(t, state))
	}
	if fi, _ := os.Stat(state); fi.Mode().Perm() != 0o600 {
		t.Fatalf("state.json mode %v", fi.Mode())
	}
	if got := revokes(t); !reflect.DeepEqual(got, []string{"s-old"}) {
		t.Fatalf("only t3c-old (the old prefix) is revoked, got %v", got) // alias: t3c
	}

	for _, c := range []struct {
		name, scope string
		revokeFails bool
	}{
		{"supervised scopes", "orchestration:read orchestration:operate", false},
		{"read-only scope", "orchestration:read", false},
		{"extra scope", fullScope + " providers:manage", false},
		{"revoke fails", "orchestration:read orchestration:operate", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := os.Remove(sessionFile(t)); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			clearT3Log(t)
			if c.revokeFails {
				t.Setenv("FAKE_T3_REVOKE_FAIL", "1")
			}
			f.scope = c.scope
			_, err := newLocal().SignIn(context.Background(), "FULL-ABCDEFGHJKMN")
			label := f.clients[fmt.Sprintf("client-%d", len(f.clients))]
			want := "T3 gave tec-h the wrong access. Make a Full access code and sign in again."
			if c.revokeFails {
				want += " Revoke " + label + " in T3 Settings → Connections."
			}
			if err == nil || err.Error() != want {
				t.Fatalf("got %v, want %q", err, want)
			}
			if exists(sessionFile(t)) {
				t.Fatal("no file on wrong access")
			}
			if got := revokes(t); !reflect.DeepEqual(got, []string{f.rowID(label)}) {
				t.Fatalf("exactly one revoke, of the new %s: %v", label, got)
			}
		})
	}
}

func TestSignInCodeNotTaken(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	f.decisionStatus = 400
	_, err := newLocal().SignIn(context.Background(), "FULL-ABCDEFGHJKMN")
	if err == nil || err.Error() != "T3 did not take that code (wrong, used or expired). Make a new Full access code." {
		t.Fatalf("%v", err)
	}
	if f.called("/oauth/mcp/token") || exists(sessionFile(t)) {
		t.Fatal("no token call and no file")
	}
}

func TestSignInRefusesBadRedirect(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	const mismatch = "T3 sign-in answer did not match; try again"
	with := func(set map[string]string, drop ...string) func(string, url.Values) string {
		return func(redirect string, q url.Values) string {
			for k, v := range set {
				q.Set(k, v)
			}
			for _, k := range drop {
				q.Del(k)
			}
			return redirect + "?" + q.Encode()
		}
	}
	for name, c := range map[string]struct {
		to   func(string, url.Values) string
		want string
	}{
		"wrong state":                {with(map[string]string{"state": "x"}), mismatch},
		"wrong iss":                  {with(map[string]string{"iss": "http://127.0.0.1:1"}), mismatch},
		"no state":                   {with(nil, "state"), mismatch},
		"another prefix":             {func(_ string, q url.Values) string { return "http://127.0.0.1/tec-h-callbackX?" + q.Encode() }, mismatch},
		"no query":                   {func(redirect string, _ url.Values) string { return redirect }, mismatch},
		"access_denied, wrong state": {with(map[string]string{"error": "access_denied", "state": "x"}, "code"), mismatch},
		"invalid_request":            {with(map[string]string{"error": "invalid_request"}, "code"), "T3 sign-in failed (invalid_request)"},
		"script error":               {with(map[string]string{"error": "<script>"}, "code"), "T3 sign-in failed (unknown)"},
		"no code":                    {with(nil, "code"), "T3 sign-in failed (no code)"},
		"access_denied, right state": {with(map[string]string{"error": "access_denied"}, "code"), "T3 sign-in was declined"},
		"error beats code":           {with(map[string]string{"error": "server_error"}), "T3 sign-in failed (server_error)"},
	} {
		f.redirectTo = c.to
		_, err := newLocal().SignIn(context.Background(), "FULL-ABCDEFGHJKMN")
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
		if f.called("/oauth/mcp/token") || exists(sessionFile(t)) {
			t.Fatalf("%s: no token call and no file", name)
		}
	}
}

func TestSessionPathFollowsXDG(t *testing.T) {
	setup(t)
	f := fakeT3Server(t)
	d := xdg(t)
	if p, err := sessionPath(); err != nil || p != filepath.Join(d, "tec-h", "t3-mcp.json") {
		t.Fatalf("XDG set: %q %v", p, err)
	}
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	if p, err := sessionPath(); err != nil || p != filepath.Join(home, ".config", "tec-h", "t3-mcp.json") {
		t.Fatalf("XDG unset: %q %v", p, err)
	}
	t.Setenv("HOME", "")
	if p, err := sessionPath(); err == nil || p != "" {
		t.Fatalf("no home: want an error and no path, got %q %v", p, err)
	}
	const want = "tec-h cannot find your home folder; the T3 sign-in needs it"
	if _, err := newLocal().SignIn(context.Background(), "FULL-ABCDEFGHJKMN"); err == nil || err.Error() != want {
		t.Fatalf("SignIn: %v", err)
	}
	if err := newLocal().Answer(context.Background(), "t1", "rq1", nil); err == nil || err.Error() != want {
		t.Fatalf("Answer: %v", err)
	}
	if _, err := newLocal().SignOut(context.Background()); err == nil || err.Error() != want {
		t.Fatalf("SignOut: %v", err)
	}
	if f.callCount() != 0 || exists(filepath.Join(".config", "tec-h")) {
		t.Fatal("no HTTP call and no relative config folder")
	}
}

func TestSignInOlderRevokeFails(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	t.Setenv("FAKE_T3_REVOKE_FAIL", "1")
	res, err := newLocal().SignIn(context.Background(), "FULL-ABCDEFGHJKMN")
	must(t, err)
	if res.Warning != "Revoke old t3c-old in T3 Settings → Connections" || !exists(sessionFile(t)) { // alias: t3c
		t.Fatalf("one failure: %+v", res)
	}
	f.setLabels("tec-h-a", "t3c-b", "T3 Code · Mac") // alias: t3c (the old prefix is revoked too)
	res, err = newLocal().SignIn(context.Background(), "FULL-ABCDEFGHJKMN")
	must(t, err)
	if res.Warning != "Revoke old tec-h-a (+1 more) in T3 Settings → Connections" {
		t.Fatalf("two failures: %q", res.Warning)
	}
	signedInFile(t, f, res)
}

func TestSignInCancel(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	f.hang = make(chan struct{})
	defer close(f.hang)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err := newLocal().SignIn(ctx, "FULL-ABCDEFGHJKMN")
	if !errors.Is(err, context.Canceled) || time.Since(start) > time.Second {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
	if f.called("/oauth/mcp/token") || exists(sessionFile(t)) {
		t.Fatal("no token call and no file")
	}
}

// browser replaces openBrowser for one test: it hands the URL to play, run as the browser, and returns the last URL opened.
func browser(t *testing.T, play func(u *url.URL)) func() *url.URL {
	t.Helper()
	old := openBrowser
	t.Cleanup(func() { openBrowser = old })
	var mu sync.Mutex
	var last *url.URL
	openBrowser = func(_ context.Context, raw string) error {
		u, err := url.Parse(raw)
		if err != nil {
			return err
		}
		mu.Lock()
		last = u
		mu.Unlock()
		go play(u)
		return nil
	}
	return func() *url.URL {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
}

// callback GETs the redirect URI with q and returns the status and page.
func callback(u *url.URL, path string, q url.Values) (int, string) {
	ru, _ := url.Parse(u.Query().Get("redirect_uri"))
	resp, err := http.Get("http://" + ru.Host + path + "?" + q.Encode())
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func portClosed(t *testing.T, u *url.URL) {
	t.Helper()
	ru, _ := url.Parse(u.Query().Get("redirect_uri"))
	if c, err := net.DialTimeout("tcp", ru.Host, time.Second); err == nil {
		c.Close()
		t.Fatalf("the listener on %s is still open", ru.Host)
	}
}

func TestSignInBrowserFlow(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	page := make(chan string, 1)
	opened := browser(t, func(u *url.URL) {
		q := u.Query()
		code := f.grant(q.Get("code_challenge"), q.Get("redirect_uri"), q.Get("client_id"))
		_, body := callback(u, "/tec-h-callback", url.Values{"code": {code}, "state": {q.Get("state")}, "iss": {f.origin}})
		page <- body
	})
	res, err := macLocal{newLocal()}.SignInBrowser(context.Background())
	must(t, err)
	seen := opened()
	q := seen.Query()
	if seen.Scheme+"://"+seen.Host != f.origin || seen.Path != "/oauth/mcp/authorize" || q.Get("response_type") != "code" || q.Get("client_id") != "client-1" ||
		!regexp.MustCompile(`^http://127\.0\.0\.1:\d+/tec-h-callback$`).MatchString(q.Get("redirect_uri")) || len(q.Get("code_challenge")) != 43 ||
		q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("resource") != f.origin+"/mcp" || q.Has("access") {
		t.Fatalf("authorize URL %v", seen)
	}
	if p := <-page; p != "tec-h is signed in to T3. You can close this tab." {
		t.Fatalf("page %q", p)
	}
	signedInFile(t, f, res)
	if got := revokes(t); !reflect.DeepEqual(got, []string{"s-old"}) {
		t.Fatalf("only t3c-old (the old prefix) is revoked, got %v", got) // alias: t3c
	}
	portClosed(t, seen)

	f.scope = "orchestration:read orchestration:operate"
	_, err = macLocal{newLocal()}.SignInBrowser(context.Background())
	if err == nil || err.Error() != "T3 gave tec-h the wrong access. Sign in again and choose Full access." {
		t.Fatalf("browser wrong access: %v", err)
	}
}

func TestSignInBrowserRefusesBadCallback(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	const mismatch = "T3 sign-in answer did not match; try again"
	// each case is the callback's query: state "ok" is the flow's own state, iss "ok" is T3's origin
	for name, c := range map[string]struct {
		state, iss, error, code string
		want                    string
	}{
		"wrong state":                {"x", "ok", "", "c", mismatch},
		"wrong iss":                  {"ok", "http://x", "", "c", mismatch},
		"access_denied":              {"ok", "ok", "access_denied", "", "T3 sign-in was declined"},
		"invalid_request":            {"ok", "ok", "invalid_request", "", "T3 sign-in failed (invalid_request)"},
		"script":                     {"ok", "ok", "<script>", "", "T3 sign-in failed (unknown)"},
		"no code":                    {"ok", "ok", "", "", "T3 sign-in failed (no code)"},
		"access_denied, wrong state": {"x", "ok", "access_denied", "", mismatch},
	} {
		page := make(chan string, 1)
		opened := browser(t, func(u *url.URL) {
			q := url.Values{"state": {c.state}, "iss": {c.iss}}
			if c.state == "ok" {
				q.Set("state", u.Query().Get("state"))
			}
			if c.iss == "ok" {
				q.Set("iss", f.origin)
			}
			if c.error != "" {
				q.Set("error", c.error)
			}
			if c.code != "" {
				q.Set("code", c.code)
			}
			_, body := callback(u, "/tec-h-callback", q)
			page <- body
		})
		_, err := macLocal{newLocal()}.SignInBrowser(context.Background())
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
		if p := <-page; p != c.want || strings.Contains(p, "<script>") {
			t.Errorf("%s: page %q", name, p)
		}
		if f.called("/oauth/mcp/token") || exists(sessionFile(t)) {
			t.Fatalf("%s: no token call and no file", name)
		}
		portClosed(t, opened())
	}

	// another path is a 404 and the wait goes on, until the real callback comes
	browser(t, func(u *url.URL) {
		q := u.Query()
		if st, _ := callback(u, "/other", url.Values{"code": {"c"}, "state": {q.Get("state")}, "iss": {f.origin}}); st != 404 {
			t.Errorf("another path: status %d", st)
		}
		code := f.grant(q.Get("code_challenge"), q.Get("redirect_uri"), q.Get("client_id"))
		callback(u, "/tec-h-callback", url.Values{"code": {code}, "state": {q.Get("state")}, "iss": {f.origin}})
	})
	if _, err := (macLocal{newLocal()}).SignInBrowser(context.Background()); err != nil {
		t.Fatalf("the wait goes on after a 404: %v", err)
	}
}

func TestSignInBrowserCancel(t *testing.T) {
	setup(t)
	xdg(t)
	fakeT3Server(t)
	opened := browser(t, func(*url.URL) {})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err := macLocal{newLocal()}.SignInBrowser(ctx)
	if !errors.Is(err, context.Canceled) || time.Since(start) > time.Second || exists(sessionFile(t)) {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
	portClosed(t, opened())

	old := browserWait
	browserWait = 50 * time.Millisecond
	defer func() { browserWait = old }()
	if _, err := (macLocal{newLocal()}).SignInBrowser(context.Background()); err == nil || err.Error() != "T3 sign-in timed out after 15 minutes" {
		t.Fatalf("past the limit: %v", err)
	}
	portClosed(t, opened())
}

func TestSignOutOldLabel(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	writeSession(t, f, "t3c-0be11e") // alias: t3c
	f.setLabels("t3c-0be11e")        // alias: t3c
	clearT3Log(t)
	msg, err := newLocal().SignOut(context.Background())
	if err != nil || msg != "Signed out of T3 (t3c-0be11e)" { // alias: t3c
		t.Fatalf("%q %v", msg, err)
	}
}

func TestSignOut(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	writeSession(t, f, "tec-h-0be11e")
	f.setLabels("tec-h-other", "T3 Code · Mac", "tec-h-0be11e")
	clearT3Log(t)
	msg, err := newLocal().SignOut(context.Background())
	if err != nil || msg != "Signed out of T3 (tec-h-0be11e)" {
		t.Fatalf("%q %v", msg, err)
	}
	if got := revokes(t); !reflect.DeepEqual(got, []string{"s-tec-h-0be11e"}) {
		t.Fatalf("only the stored label is revoked: %v", got)
	}
	if exists(sessionFile(t)) {
		t.Fatal("the file is gone")
	}
	clearT3Log(t)
	msg, err = newLocal().SignOut(context.Background())
	if err != nil || msg != "tec-h is not signed in to T3" || len(t3Cmds(t)) != 0 {
		t.Fatalf("no file: %q %v, t3 %v", msg, err, t3Cmds(t))
	}
}

// devbox gives the remote side its own config folder; it returns the Mac's and devbox's.
func devboxConfig(t *testing.T) (mac, devbox string) {
	t.Helper()
	mac, devbox = xdg(t), t.TempDir()
	t.Setenv("FAKE_SSH_XDG", devbox)
	return mac, devbox
}

func TestNoSecretInArgv(t *testing.T) {
	w := newWorld(t)
	devboxConfig(t)
	f := fakeT3Server(t)
	ans := waitingQuestions(w)
	l := newLocal()
	ctx := context.Background()
	var errs []string
	note := func(err error) {
		if err != nil {
			errs = append(errs, err.Error())
		}
	}
	_, err := l.SignIn(ctx, "FULL-ABCDEFGHJKMN")
	must(t, err)
	must(t, l.Answer(ctx, "t1", "rq1", ans))
	_, err = l.SignOut(ctx)
	must(t, err)
	browser(t, func(u *url.URL) {
		q := u.Query()
		code := f.grant(q.Get("code_challenge"), q.Get("redirect_uri"), q.Get("client_id"))
		callback(u, "/tec-h-callback", url.Values{"code": {code}, "state": {q.Get("state")}, "iss": {f.origin}})
	})
	_, err = macLocal{l}.SignInBrowser(ctx)
	must(t, err)
	devbox := machine(t, "devbox").(SignInner)
	_, err = devbox.SignIn(ctx, "FULL-ABCDEFGHJKMN")
	must(t, err)
	f.scope = "orchestration:read"
	_, err = l.SignIn(ctx, "FULL-ABCDEFGHJKMN")
	note(err)
	f.decisionStatus = 400
	_, err = devbox.SignIn(ctx, "FULL-ABCDEFGHJKMN")
	note(err)
	if len(errs) != 2 {
		t.Fatalf("want two errors, got %v", errs)
	}

	needles := []string{"ABCDEFGHJKMN"}
	for tok := range f.tokens {
		needles = append(needles, tok, strings.SplitN(tok, ".", 2)[1])
	}
	needles = append(needles, f.codes...)
	for _, c := range f.mcp {
		needles = append(needles, strings.TrimPrefix(c.header.Get("Authorization"), "Bearer "))
	}
	if v := f.tokenForm.Get("code_verifier"); v != "" {
		needles = append(needles, v)
	}
	haystack := strings.Join(t3Cmds(t), "\n") + "\n" + readFile(t, w.e.sshLog) + "\n" + strings.Join(errs, "\n")
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			t.Fatalf("a secret reached argv or an error: %q", n)
		}
	}
}

func TestRunCommandNoTokenOut(t *testing.T) {
	w := newWorld(t)
	xdg(t)
	f := fakeT3Server(t)
	ans := waitingQuestions(w)
	run := func(req any) (int, string) {
		b, _ := json.Marshal(req)
		var out strings.Builder
		code := RunCommand(strings.NewReader(string(b)), &out)
		return code, out.String()
	}
	clean := func(what, out string) {
		t.Helper()
		for tok := range f.tokens {
			if strings.Contains(out, tok) || strings.Contains(out, strings.SplitN(tok, ".", 2)[1]) {
				t.Fatalf("%s: the token is in the output %q", what, out)
			}
		}
		if v := f.tokenForm.Get("code_verifier"); strings.Contains(out, "ABCDEFGHJKMN") || v != "" && strings.Contains(out, v) {
			t.Fatalf("%s: the code or verifier is in the output %q", what, out)
		}
	}
	code, out := run(map[string]any{"verb": "signin", "code": "FULL-ABCDEFGHJKMN"})
	var m map[string]any
	must(t, json.Unmarshal([]byte(out), &m))
	keys := []string{}
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if code != 0 || !reflect.DeepEqual(keys, []string{"expiresAt", "label", "warning"}) || m["warning"] != "" {
		t.Fatalf("signin: %d %q", code, out)
	}
	clean("signin", out)
	code, out = run(map[string]any{"verb": "answer", "thread": "t1", "request": "rq1", "answers": ans})
	if code != 0 {
		t.Fatalf("answer: %d %q", code, out)
	}
	clean("answer", out)
	code, out = run(map[string]any{"verb": "signout"})
	if code != 0 || !strings.Contains(out, "Signed out of T3 (tec-h-") {
		t.Fatalf("signout: %d %q", code, out)
	}
	clean("signout", out)
	f.decisionStatus = 400
	code, out = run(map[string]any{"verb": "signin", "code": "FULL-ABCDEFGHJKMN"})
	if code == 0 || !strings.Contains(out, "did not take that code") {
		t.Fatalf("error reply: %d %q", code, out)
	}
	clean("signin error", out)
}

func TestRemoteSignInNoTokenBack(t *testing.T) {
	setup(t)
	mac, devbox := devboxConfig(t)
	f := fakeT3Server(t)
	res, err := machine(t, "devbox").(SignInner).SignIn(context.Background(), "FULL-ABCDEFGHJKMN")
	must(t, err)
	if des, _ := os.ReadDir(mac); len(des) != 0 {
		t.Fatalf("the Mac wrote under its config folder: %v", des)
	}
	if !exists(filepath.Join(devbox, "tec-h", "t3-mcp.json")) || f.tokens[func() string {
		var m map[string]string
		json.Unmarshal([]byte(readFile(t, filepath.Join(devbox, "tec-h", "t3-mcp.json"))), &m)
		return m["token"]
	}()] != res.Label {
		t.Fatalf("devbox keeps its own session for %s", res.Label)
	}
}

func TestRemoteSignInDeadline(t *testing.T) {
	w := newWorld(t)
	devboxConfig(t)
	fakeT3Server(t)
	ans := waitingQuestions(w)
	// 5 s, not the plan's 1 s: under -race the helper's start and the sign-in add over 0.5 s to the delay
	remoteTimeout, remoteSignInTimeout = 200*time.Millisecond, 5*time.Second
	defer func() { remoteTimeout, remoteSignInTimeout = 8*time.Second, 30*time.Second }()
	t.Setenv("FAKE_SSH_DELAY", "0.5")
	b := machine(t, "devbox")
	res, err := b.(SignInner).SignIn(context.Background(), "FULL-ABCDEFGHJKMN")
	if err != nil || !strings.HasPrefix(res.Label, "tec-h-") {
		t.Fatalf("a slow sign-in within its own deadline: %+v %v", res, err)
	}
	if err := b.(RequestReader).Answer(context.Background(), "t1", "rq1", ans); err == nil || b.Machine().Reachable {
		t.Fatalf("an answer as slow times out and marks devbox unreachable: %v %+v", err, b.Machine())
	}
}

func TestRemoteSignInTimeoutKeepsReachable(t *testing.T) {
	newWorld(t)
	devboxConfig(t)
	fakeT3Server(t)
	remoteTimeout, remoteSignInTimeout = 200*time.Millisecond, time.Second
	defer func() { remoteTimeout, remoteSignInTimeout = 8*time.Second, 30*time.Second }()
	t.Setenv("FAKE_SSH_SLEEP", "1.5")
	b := machine(t, "devbox")
	_, err := b.(SignInner).SignIn(context.Background(), "FULL-ABCDEFGHJKMN")
	if err == nil || err.Error() != "devbox did not finish signing in within 1 s" || !b.Machine().Reachable {
		t.Fatalf("%v %+v", err, b.Machine())
	}
	t.Setenv("FAKE_SSH_SLEEP", "")
	remoteTimeout = 8 * time.Second
	if _, err := b.(RequestReader).Requests(context.Background(), "t1"); err != nil || !b.Machine().Reachable {
		t.Fatalf("the next call is made normally: %v %+v", err, b.Machine())
	}
}

func TestRemoteErrSignInMaps(t *testing.T) {
	w := newWorld(t)
	devboxConfig(t)
	fakeT3Server(t)
	err := machine(t, "devbox").(RequestReader).Answer(context.Background(), "t1", "rq1", waitingQuestions(w))
	if err != ErrSignIn {
		t.Fatalf("devbox's sign-in text maps to ErrSignIn: %v", err)
	}
	w.runtimeRequest("rq-perm", "t1", "permission", "pending", 2)
	if err := machine(t, "devbox").(RequestReader).Answer(context.Background(), "t1", "rq-perm", nil); err != ErrNoAnswer {
		t.Fatalf("devbox's read-only text maps to ErrNoAnswer: %v", err)
	}
}

func TestRemoteOldBinary(t *testing.T) {
	setup(t)
	xdg(t)
	t.Setenv("FAKE_SSH_EXIT", "1")
	b := machine(t, "devbox")
	ctx := context.Background()
	for verb, call := range map[string]func() error{
		"answer":  func() error { return b.(RequestReader).Answer(ctx, "t1", "rq1", nil) },
		"signin":  func() error { _, err := b.(SignInner).SignIn(ctx, "FULL-ABCDEFGHJKMN"); return err },
		"signout": func() error { _, err := b.(SignInner).SignOut(ctx); return err },
	} {
		t.Setenv("FAKE_SSH_ERR", "unknown verb "+verb)
		err := call()
		if !errors.Is(err, ErrOldRemote) || !strings.HasPrefix(err.Error(), "devbox runs an older tec-h. Install the new one there: ") || !b.Machine().Reachable {
			t.Errorf("%s: %v", verb, err)
		}
	}
}

func TestRemoteNoBrowser(t *testing.T) {
	setup(t)
	if _, ok := machine(t, "devbox").(BrowserSignInner); ok {
		t.Fatal("devbox has no browser sign-in")
	}
	if _, ok := machine(t, "devbox").(SignInner); !ok {
		t.Fatal("devbox signs in with a code")
	}
	if _, ok := machine(t, LocalLabel).(BrowserSignInner); ok != (runtime.GOOS == "darwin") {
		t.Fatalf("the local backend offers the browser only on macOS (GOOS %s)", runtime.GOOS)
	}
	if _, ok := any(newLocal()).(BrowserSignInner); ok {
		t.Fatal("the plain local backend (tec-h on devbox) has no browser")
	}
}

// tester-ready 2.4: macOS opens links with open, Linux with xdg-open.
func TestOpenCommand(t *testing.T) {
	for goos, want := range map[string]string{"darwin": "open", "linux": "xdg-open", "freebsd": "xdg-open"} {
		if got := openCommand(goos); got != want {
			t.Errorf("openCommand(%q) = %q, want %q", goos, got, want)
		}
	}
	if OpenCommand() != openCommand(runtime.GOOS) {
		t.Error("OpenCommand does not follow this system")
	}
}
