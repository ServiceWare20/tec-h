package data

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ServiceWare20/tec-h/internal/paths"
)

// This file is the only place tec-h signs in to T3, stores the session and uses its token (plan 0.1.c, 0.1.c2).
// The code, the token, the authorization code and the verifier stay in memory or in the 0600 session file:
// never in argv, an error, a log or stdout.

var ErrSignIn = errors.New("sign in to T3 to answer from tec-h")

// SignInResult is what a sign-in gives back; `tec-h data` prints exactly these three keys, never the token.
type SignInResult struct {
	Label     string    `json:"label"`
	ExpiresAt time.Time `json:"expiresAt"`
	Warning   string    `json:"warning"` // an older tec-h session tec-h could not end; the sign-in still counts
}

// SignInner signs this machine's tec-h in to this machine's T3 with a one-use Full access code, and out again.
// Both backends implement it; the remote one runs it on the other machine, so its token never leaves there.
type SignInner interface {
	SignIn(ctx context.Context, code string) (SignInResult, error)
	SignInAuto(ctx context.Context) (SignInResult, error) // the same, with a code this machine's t3 makes: nothing is typed
	SignOut(ctx context.Context) (string, error)          // "Signed out of T3 (<label>)" or "tec-h is not signed in to T3"
}

// BrowserSignInner signs in through T3's approval page in this Mac's browser; only the local backend on macOS has it.
type BrowserSignInner interface {
	SignInBrowser(ctx context.Context) (SignInResult, error)
}

// macLocal is the local backend on macOS: the local backend plus the browser sign-in.
type macLocal struct{ *local }

var (
	errHome     = errors.New("tec-h cannot find your home folder; the T3 sign-in needs it")
	errNotCode  = errors.New("That is not a T3 code.")
	errNoCode   = errors.New("t3 did not give tec-h a code")
	errNotTaken = errors.New("T3 did not take that code (wrong, used or expired). Make a new Full access code.")
	errMismatch = errors.New("T3 sign-in answer did not match; try again")
)

// TypedCodeCannotFix: the sign-in error is about this machine's T3 or home folder, or the remote machine's time, so a typed code would
// fail the same way. It reads the text because a remote error arrives as text.
func TypedCodeCannotFix(err error) bool {
	s := err.Error()
	return s == errHome.Error() || strings.HasPrefix(s, "T3 is not running on ") || strings.HasPrefix(s, "T3's address ") ||
		strings.Contains(s, " did not finish signing in within ")
}

// fullAccess is T3's mcpClientScopes("full-access"), the only scope set tec-h accepts: owner chats run in Full access,
// and T3 refuses an answer from a session whose runtime-mode ceiling is narrower than the chat's.
var fullAccess = []string{"orchestration:read", "orchestration:operate", "settings:write", "source-control:write"}

var (
	levelWords = map[string]string{"READ": "a Read-only", "SUPERVISED": "a Supervised", "EDITS": "an Auto-accept edits", "AUTO": "an Auto"}
	codeRe     = regexp.MustCompile(`^[23456789ABCDEFGHJKLMNPQRSTUVWXYZ]{12}$`)
	errWordRe  = regexp.MustCompile(`^[a-z_]{1,40}$`)
	ownLabelRe = regexp.MustCompile("^(" + labelPrefix + "|" + oldLabelPrefix + ")[0-9a-f]{6}$")
)

const (
	labelPrefix    = "tec-h-"
	oldLabelPrefix = "t3c-" // alias: t3c
	callbackPath   = "/tec-h-callback"
	mcpProtocol    = "2025-06-18"
	maxBody        = 64 << 10
)

// openBrowser opens the approval page; tests replace it.
var openBrowser = func(ctx context.Context, url string) error { return exec.CommandContext(ctx, OpenCommand(), url).Run() }

// OpenCommand is the program that opens a link on this system: open on macOS, xdg-open elsewhere.
func OpenCommand() string { return openCommand(runtime.GOOS) }

func openCommand(goos string) string {
	if goos == "darwin" {
		return "open"
	}
	return "xdg-open"
}

// browserWait is how long the browser sign-in waits for T3's callback; tests shorten it.
var browserWait = 15 * time.Minute

// httpClient is the one client for every call to T3 here: it never follows a redirect.
var httpClient = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// session is the stored sign-in, <config dir>/t3-mcp.json.
type session struct {
	Origin    string    `json:"origin"`
	Label     string    `json:"label"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// sessionPath is $XDG_CONFIG_HOME/tec-h/t3-mcp.json, else ~/.config/tec-h/t3-mcp.json; with neither, an error (never a relative path).
func sessionPath() (string, error) {
	dir := paths.Config()
	if dir == "" {
		return "", errHome
	}
	return filepath.Join(dir, "t3-mcp.json"), nil
}

func thisMachine() string {
	if runtime.GOOS == "darwin" {
		return "this Mac"
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "this machine"
}

// origin is this machine's T3 address from server-runtime.json; tec-h sends a code or a token only to a loopback address.
func (l *local) origin() (string, error) {
	var rt struct{ Origin string }
	b, err := os.ReadFile(filepath.Join(l.dir, "server-runtime.json"))
	if err != nil || json.Unmarshal(b, &rt) != nil || rt.Origin == "" {
		return "", fmt.Errorf("T3 is not running on %s", thisMachine())
	}
	u, err := url.Parse(rt.Origin)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || !loopback(u.Hostname()) {
		return "", fmt.Errorf("T3's address %s is not on this machine; tec-h sends nothing there", trim(cleanText(rt.Origin)))
	}
	return rt.Origin, nil
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// readSession returns the stored session for origin, or ErrSignIn; a file that cannot be trusted or used is removed.
func readSession(path, origin string) (session, error) {
	f, err := os.Open(path)
	if err != nil {
		return session{}, ErrSignIn
	}
	defer f.Close()
	var s session
	fi, err := f.Stat()
	if err != nil || fi.Mode().Perm()&0o077 != 0 || json.NewDecoder(io.LimitReader(f, maxBody)).Decode(&s) != nil ||
		s.Origin != origin || s.Label == "" || s.Token == "" || time.Until(s.ExpiresAt) < time.Minute {
		os.Remove(path)
		return session{}, ErrSignIn
	}
	return s, nil
}

// saveJSON writes v as JSON atomically, 0600 in a 0700 folder (the folder may already exist as 0755).
func saveJSON(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+"-*.tmp") // CreateTemp makes it 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(v); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// post sends one request with httpClient and reads at most 64 KiB of the answer.
func post(ctx context.Context, url, ctype string, body []byte, h http.Header) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	for k, v := range h {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", ctype)
	resp, err := httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	return resp, b, err
}

// stepErr names the step of a failed call; a cancelled or timed-out context comes back as itself.
func stepErr(what, step string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("T3 %s failed (%s): %w", what, step, err)
}

// Answer validates the answers against the waiting request, then sends them through T3's /mcp tool
// t3_pending_request with the stored session. The session is kept after an answer; a 401 removes it.
func (l *local) Answer(ctx context.Context, threadID, requestID string, answers map[string]Answer) error {
	path, err := sessionPath()
	if err != nil {
		return err
	}
	rs, err := l.Requests(ctx, threadID)
	if err != nil {
		return err
	}
	if err := checkAnswers(rs, requestID, answers); err != nil {
		return err
	}
	origin, err := l.origin()
	if err != nil {
		return err
	}
	s, err := readSession(path, origin)
	if err != nil {
		return err
	}
	r := rs[slices.IndexFunc(rs, func(r Request) bool { return r.ID == requestID })]
	err = respond(ctx, s, threadID, requestID, wireAnswers(r.Questions, answers))
	if errors.Is(err, ErrSignIn) {
		os.Remove(path)
	}
	return err
}

// wireAnswers is the respond form, keyed by question id: one value as a string (the S0.T2 record),
// a multi-select question or several values as an array of strings, picks first, then the typed text.
func wireAnswers(qs []Question, answers map[string]Answer) map[string]any {
	out := map[string]any{}
	for _, q := range qs {
		a := answers[q.ID]
		vals := slices.Clone(a.Picks)
		if a.Other != "" {
			vals = append(vals, a.Other)
		}
		if q.Multi || len(vals) > 1 {
			out[q.ID] = vals
		} else {
			out[q.ID] = vals[0]
		}
	}
	return out
}

// respond is initialize, notifications/initialized and one tools/call, with the headers of the S0.T2 wire record.
func respond(ctx context.Context, s session, threadID, requestID string, answers map[string]any) error {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+s.Token)
	h.Set("Accept", "application/json, text/event-stream")
	rpc := func(step string, body map[string]any) ([]byte, string, error) {
		b, _ := json.Marshal(body)
		resp, data, err := post(ctx, s.Origin+"/mcp", "application/json", b, h)
		switch {
		case err != nil:
			return nil, "", stepErr("answer", step, err)
		case resp.StatusCode == http.StatusUnauthorized:
			return nil, "", ErrSignIn
		case resp.StatusCode >= 300:
			return nil, "", fmt.Errorf("T3 answer failed (%s: HTTP %d)", step, resp.StatusCode)
		}
		if id := resp.Header.Get("Mcp-Session-Id"); id != "" {
			h.Set("Mcp-Session-Id", id)
		}
		return data, resp.Header.Get("Content-Type"), nil
	}
	_, _, err := rpc("initialize", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": mcpProtocol, "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "tec-h", "version": "1"}}})
	if err != nil {
		return err
	}
	h.Set("MCP-Protocol-Version", mcpProtocol)
	if _, _, err := rpc("initialized", map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		return err
	}
	data, ctype, err := rpc("respond", map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{
		"name": "t3_pending_request", "arguments": map[string]any{"action": "respond", "threadId": threadID, "requestId": requestID, "answers": answers}}})
	if err != nil {
		return err
	}
	var res struct {
		Result *struct {
			IsError bool
			Content []struct{ Type, Text string }
		}
		Error *struct{ Code int }
	}
	if json.Unmarshal(rpcBody(ctype, data), &res) != nil || res.Result == nil {
		code := "no result"
		if res.Error != nil {
			code = fmt.Sprintf("error %d", res.Error.Code)
		}
		return fmt.Errorf("T3 answer failed (respond: %s)", code)
	}
	if res.Result.IsError {
		var f struct{ Code string }
		for _, c := range res.Result.Content {
			if c.Type == "text" && json.Unmarshal([]byte(c.Text), &f) == nil {
				break
			}
		}
		if !errWordRe.MatchString(f.Code) {
			f.Code = "unknown"
		}
		return fmt.Errorf("T3 refused the answer (respond: %s)", f.Code)
	}
	return nil
}

// rpcBody is the JSON-RPC message of a JSON answer, or the last data line of an event stream.
func rpcBody(ctype string, data []byte) []byte {
	if !strings.Contains(ctype, "text/event-stream") {
		return data
	}
	var last []byte
	for _, line := range strings.Split(string(data), "\n") {
		if d, ok := strings.CutPrefix(line, "data:"); ok {
			last = []byte(strings.TrimSpace(d))
		}
	}
	return last
}

// parseCode reads a typed code: FULL- and 12 code characters, or the 12 alone (a plain pairing code).
// A code of another level is refused here, before any call, so it is not used up.
func parseCode(raw string) (string, error) {
	s := strings.ToUpper(strings.Join(strings.Fields(raw), ""))
	if level, rest, ok := strings.Cut(s, "-"); ok {
		rest = strings.ReplaceAll(rest, "-", "")
		if what, known := levelWords[level]; known && codeRe.MatchString(rest) {
			return "", fmt.Errorf("This is %s code. Make a Full access code.", what)
		}
		if level == "FULL" && codeRe.MatchString(rest) {
			return "FULL-" + rest, nil
		}
		if _, known := levelWords[level]; known || level == "FULL" {
			return "", errNotCode
		}
	}
	if s = strings.ReplaceAll(s, "-", ""); codeRe.MatchString(s) {
		return s, nil
	}
	return "", errNotCode
}

// flow is one OAuth sign-in: PKCE, state and the label T3 shows the session under.
type flow struct {
	origin, redirect, label, verifier, state, clientID string
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func newFlow(origin, redirect string) *flow {
	return &flow{origin: origin, redirect: redirect, label: labelPrefix + hex.EncodeToString(random(3)),
		verifier: base64.RawURLEncoding.EncodeToString(random(32)), state: base64.RawURLEncoding.EncodeToString(random(16))}
}

func (f *flow) authorization() map[string]string {
	sum := sha256.Sum256([]byte(f.verifier))
	return map[string]string{"response_type": "code", "client_id": f.clientID, "redirect_uri": f.redirect,
		"code_challenge": base64.RawURLEncoding.EncodeToString(sum[:]), "code_challenge_method": "S256", "state": f.state, "resource": f.origin + "/mcp"}
}

func (f *flow) register(ctx context.Context) error {
	b, _ := json.Marshal(map[string]any{"client_name": f.label, "redirect_uris": []string{f.redirect}})
	resp, data, err := post(ctx, f.origin+"/oauth/mcp/register", "application/json", b, nil)
	if err != nil {
		return stepErr("sign-in", "register", err)
	}
	var r struct {
		ClientID string `json:"client_id"`
	}
	if resp.StatusCode >= 300 || json.Unmarshal(data, &r) != nil || r.ClientID == "" {
		return fmt.Errorf("T3 sign-in failed (register: HTTP %d)", resp.StatusCode)
	}
	f.clientID = r.ClientID
	return nil
}

// check reads T3's answer to the approval, in this order: state and iss, then error, then code.
func (f *flow) check(q url.Values) (string, error) {
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(f.state)) != 1 || q.Get("iss") != f.origin {
		return "", errMismatch
	}
	if q.Has("error") {
		e := q.Get("error")
		if e == "access_denied" {
			return "", errors.New("T3 sign-in was declined")
		}
		if !errWordRe.MatchString(e) {
			e = "unknown"
		}
		return "", fmt.Errorf("T3 sign-in failed (%s)", e)
	}
	if q.Get("code") == "" {
		return "", errors.New("T3 sign-in failed (no code)")
	}
	return q.Get("code"), nil
}

// decide approves the sign-in with the code; redirectTo is read, never followed.
func (f *flow) decide(ctx context.Context, code string) (string, error) {
	b, _ := json.Marshal(map[string]any{"authorization": f.authorization(),
		"decision": map[string]string{"_tag": "pairing-code", "access": "full-access", "code": code}})
	resp, data, err := post(ctx, f.origin+"/oauth/mcp/decision", "application/json", b, nil)
	switch {
	case err != nil:
		return "", stepErr("sign-in", "decision", err)
	case resp.StatusCode == http.StatusBadRequest:
		return "", errNotTaken
	case resp.StatusCode >= 300:
		return "", fmt.Errorf("T3 sign-in failed (decision: HTTP %d)", resp.StatusCode)
	}
	var r struct{ RedirectTo string }
	json.Unmarshal(data, &r)
	query, ok := strings.CutPrefix(r.RedirectTo, f.redirect+"?")
	q, err := url.ParseQuery(query)
	if !ok || err != nil {
		return "", errMismatch
	}
	return f.check(q)
}

// t3Session is one row of `t3 auth session list --json`.
type t3Session struct {
	SessionID string `json:"sessionId"`
	Subject   string `json:"subject"`
	Client    struct {
		Label string `json:"label"`
	} `json:"client"`
}

// revokeWhere ends every MCP client session whose label match accepts and returns the labels it could not end.
func (l *local) revokeWhere(ctx context.Context, match func(label string) bool) (found, failed []string, err error) {
	var rows []t3Session
	if err := l.json(ctx, "", &rows, "auth", "session", "list", "--json"); err != nil {
		return nil, nil, err
	}
	for _, r := range rows {
		if r.Subject != "mcp-client" || !match(r.Client.Label) {
			continue
		}
		found = append(found, r.Client.Label)
		if err := flagLike(r.SessionID); err != nil || r.SessionID == "" {
			failed = append(failed, r.Client.Label)
		} else if _, err := l.run(ctx, "", "auth", "session", "revoke", r.SessionID); err != nil {
			failed = append(failed, r.Client.Label)
		}
	}
	return found, failed, nil
}

// revokeLabel ends the sessions with exactly this label; false when one may still be live.
func (l *local) revokeLabel(ctx context.Context, label string) bool {
	found, failed, err := l.revokeWhere(ctx, func(s string) bool { return s == label })
	return err == nil && len(found) > 0 && len(failed) == 0
}

// finish exchanges the authorization code, checks the access, stores the session and ends older tec-h sessions.
func (l *local) finish(ctx context.Context, path string, f *flow, authCode, again string) (SignInResult, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {authCode}, "redirect_uri": {f.redirect},
		"client_id": {f.clientID}, "code_verifier": {f.verifier}, "resource": {f.origin + "/mcp"}}
	resp, data, err := post(ctx, f.origin+"/oauth/mcp/token", "application/x-www-form-urlencoded", []byte(form.Encode()), nil)
	if err != nil {
		return SignInResult{}, stepErr("sign-in", "token", err)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
		Scope       string `json:"scope"`
	}
	if resp.StatusCode >= 300 || json.Unmarshal(data, &tok) != nil || tok.AccessToken == "" {
		return SignInResult{}, fmt.Errorf("T3 sign-in failed (token: HTTP %d)", resp.StatusCode)
	}
	scopes := strings.Fields(tok.Scope)
	slices.Sort(scopes)
	if tok.TokenType != "Bearer" || !slices.Equal(scopes, slices.Sorted(slices.Values(fullAccess))) {
		msg := "T3 gave tec-h the wrong access. " + again
		if !l.revokeLabel(ctx, f.label) {
			msg += " Revoke " + f.label + " in T3 Settings → Connections."
		}
		return SignInResult{}, errors.New(msg)
	}
	res := SignInResult{Label: f.label, ExpiresAt: time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)}
	if err := saveJSON(path, session{Origin: f.origin, Label: f.label, Token: tok.AccessToken, ExpiresAt: res.ExpiresAt}); err != nil {
		l.revokeLabel(ctx, f.label)
		return SignInResult{}, fmt.Errorf("tec-h could not save the T3 sign-in: %w", err)
	}
	_, failed, err := l.revokeWhere(ctx, func(s string) bool {
		return (strings.HasPrefix(s, labelPrefix) || strings.HasPrefix(s, oldLabelPrefix)) && s != f.label
	})
	switch {
	case err != nil:
		res.Warning = "Revoke old tec-h sessions in T3 Settings → Connections"
	case len(failed) == 1:
		res.Warning = "Revoke old " + cleanText(failed[0]) + " in T3 Settings → Connections"
	case len(failed) > 1:
		res.Warning = fmt.Sprintf("Revoke old %s (+%d more) in T3 Settings → Connections", cleanText(failed[0]), len(failed)-1)
	}
	return res, nil
}

// place is where a sign-in goes: the session file and this machine's loopback T3.
func (l *local) place() (path, origin string, err error) {
	if path, err = sessionPath(); err != nil {
		return "", "", err
	}
	origin, err = l.origin()
	return path, origin, err
}

// SignIn signs in with a one-use Full access code typed by the owner: register, decision, token. No browser, no listener.
func (l *local) SignIn(ctx context.Context, raw string) (SignInResult, error) {
	path, origin, err := l.place()
	if err != nil {
		return SignInResult{}, err
	}
	code, err := parseCode(raw)
	if err != nil {
		return SignInResult{}, err
	}
	f := newFlow(origin, "http://127.0.0.1"+callbackPath) // registered for T3's check; never served or followed
	if err := f.register(ctx); err != nil {
		return SignInResult{}, err
	}
	authCode, err := f.decide(ctx, code)
	if err != nil {
		return SignInResult{}, err
	}
	return l.finish(ctx, path, f, authCode, "Make a Full access code and sign in again.")
}

// SignInAuto is SignIn with a code tec-h makes itself: `t3 auth pairing create` on this machine, read from stdout in memory only.
// A made code that T3 never took is revoked, whatever the caller's context says.
func (l *local) SignInAuto(ctx context.Context) (SignInResult, error) {
	if _, err := os.Stat(l.t3); err != nil { // not exec's error: it names the home folder
		return SignInResult{}, fmt.Errorf("tec-h could not make a code on %s: t3 is not installed (not in PATH or ~/.local/bin).", thisMachine())
	}
	path, origin, err := l.place()
	if err != nil {
		return SignInResult{}, err
	}
	f := newFlow(origin, "http://127.0.0.1"+callbackPath)
	id, code, err := l.makeCode(f.label)
	revoke := func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		l.run(rctx, "", "auth", "pairing", "revoke", id)
	}
	if err != nil {
		if id != "" {
			revoke()
		}
		return SignInResult{}, err
	}
	if ctx.Err() != nil {
		revoke()
		return SignInResult{}, ctx.Err()
	}
	if err := f.register(ctx); err != nil {
		revoke()
		return SignInResult{}, err
	}
	authCode, err := f.decide(ctx, code)
	if err != nil {
		revoke()
		return SignInResult{}, err
	}
	return l.finish(ctx, path, f, authCode, "Sign in again.")
}

// makeCode runs `t3 auth pairing create` on its own context, so esc cannot kill t3 after T3 made the code and before tec-h read its id.
// It returns the pairing id whenever one is usable, so the caller can revoke a code it will not use.
func (l *local) makeCode(label string) (id, code string, err error) {
	args := []string{"auth", "pairing", "create"}
	for _, s := range fullAccess {
		args = append(args, "--scope", s)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := l.run(ctx, "", append(args, "--ttl", "2m", "--label", label, "--json")...)
	if err != nil {
		return "", "", fmt.Errorf("tec-h could not make a code on %s: %w", thisMachine(), err)
	}
	var r struct{ ID, Credential string }
	if json.Unmarshal(out, &r) != nil { // never the parse error: it can quote a byte of the output
		return "", "", errNoCode
	}
	if r.ID == "" || flagLike(r.ID) != nil { // t3 takes no `--`, so a flag-like id could not be revoked safely
		return "", "", errNoCode
	}
	if !codeRe.MatchString(r.Credential) {
		return r.ID, "", errNoCode
	}
	return r.ID, r.Credential, nil
}

// SignInBrowser opens T3's approval page in this Mac's browser and waits on a loopback listener for its one callback.
func (m macLocal) SignInBrowser(ctx context.Context) (SignInResult, error) {
	path, origin, err := m.place()
	if err != nil {
		return SignInResult{}, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return SignInResult{}, fmt.Errorf("tec-h could not wait for the browser: %w", err)
	}
	f := newFlow(origin, fmt.Sprintf("http://127.0.0.1:%d%s", ln.Addr().(*net.TCPAddr).Port, callbackPath))
	got := make(chan url.Values, 1)
	var once sync.Once
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first := false
		if r.Method == http.MethodGet && r.URL.Path == callbackPath {
			once.Do(func() { first = true })
		}
		if !first {
			http.NotFound(w, r)
			return
		}
		page := "tec-h is signed in to T3. You can close this tab."
		if _, err := f.check(r.URL.Query()); err != nil {
			page = err.Error()
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, page)
		got <- r.URL.Query()
	})}
	go srv.Serve(ln)
	stop := func() {
		sctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		srv.Shutdown(sctx)
		srv.Close()
	}
	defer stop()
	if err := f.register(ctx); err != nil {
		return SignInResult{}, err
	}
	q := url.Values{}
	for k, v := range f.authorization() {
		q.Set(k, v)
	}
	if err := openBrowser(ctx, origin+"/oauth/mcp/authorize?"+q.Encode()); err != nil {
		return SignInResult{}, fmt.Errorf("tec-h could not open the browser: %w", err)
	}
	timer := time.NewTimer(browserWait)
	defer timer.Stop()
	var cb url.Values
	select {
	case cb = <-got:
	case <-timer.C:
		return SignInResult{}, errors.New("T3 sign-in timed out after 15 minutes")
	case <-ctx.Done():
		return SignInResult{}, ctx.Err()
	}
	stop()
	authCode, err := f.check(cb)
	if err != nil {
		return SignInResult{}, err
	}
	return m.finish(ctx, path, f, authCode, "Sign in again and choose Full access.")
}

// SignOut ends the stored session (only the label tec-h stored) and removes the file.
func (l *local) SignOut(ctx context.Context) (string, error) {
	path, err := sessionPath()
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "tec-h is not signed in to T3", nil
	}
	if err != nil {
		return "", err
	}
	var s session
	if json.Unmarshal(b, &s) != nil || !ownLabelRe.MatchString(s.Label) {
		os.Remove(path)
		return "tec-h is not signed in to T3", nil
	}
	if _, failed, err := l.revokeWhere(ctx, func(label string) bool { return label == s.Label }); err != nil || len(failed) > 0 {
		return "", fmt.Errorf("tec-h could not end %s; revoke it in T3 Settings → Connections", s.Label)
	}
	if err := os.Remove(path); err != nil {
		return "", err
	}
	return "Signed out of T3 (" + s.Label + ")", nil
}
