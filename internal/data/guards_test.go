package data

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

// S3.C r1 #2: esc on a devbox sign-in cancels the caller's context; call gives back context.Canceled, not ssh's "signal: killed".
func TestRemoteSignInCancel(t *testing.T) {
	newWorld(t)
	devboxConfig(t)
	fakeT3Server(t)
	t.Setenv("FAKE_SSH_SLEEP", "5")
	b := machine(t, "devbox")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	_, err := b.(SignInner).SignIn(ctx, "FULL-ABCDEFGHJKMN")
	if !errors.Is(err, context.Canceled) || !b.Machine().Reachable {
		t.Fatalf("err %v, machine %+v", err, b.Machine())
	}
}

// wrapT3 puts a handler in front of the fake T3 server; next is the fake. The origin moves to the wrapper.
func wrapT3(t *testing.T, f *fakeT3, h func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc)) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h(w, r, f.serve) }))
	t.Cleanup(srv.Close)
	f.origin = srv.URL
	f.setOrigin(srv.URL)
}

// S3.C r1 #3 (M14): a redirect from /mcp is never followed, so the bearer token goes nowhere else.
func TestAnswerNeverFollowsRedirect(t *testing.T) {
	w := newWorld(t)
	xdg(t)
	f := fakeT3Server(t)
	var stolen atomic.Int32
	wrapT3(t, f, func(rw http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		switch r.URL.Path {
		case "/mcp":
			http.Redirect(rw, r, "/elsewhere", http.StatusTemporaryRedirect)
		case "/elsewhere":
			stolen.Add(1)
		default:
			next(rw, r)
		}
	})
	writeSession(t, f, "tec-h-abc123")
	if err := newLocal().Answer(context.Background(), "t1", "rq1", waitingQuestions(w)); err == nil {
		t.Fatal("a redirected /mcp answer counts as sent")
	}
	if stolen.Load() != 0 {
		t.Fatalf("the redirect was followed %d times", stolen.Load())
	}
}

// S3.C r1 #3 (M24): a token that is not a Bearer token is wrong access: no file, the new session revoked.
func TestSignInRefusesNonBearerToken(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	wrapT3(t, f, func(rw http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.URL.Path != "/oauth/mcp/token" {
			next(rw, r)
			return
		}
		rec := httptest.NewRecorder()
		next(rec, r)
		var tok map[string]any
		must(t, json.Unmarshal(rec.Body.Bytes(), &tok))
		tok["token_type"] = "mac"
		rw.WriteHeader(rec.Code)
		json.NewEncoder(rw).Encode(tok)
	})
	_, err := newLocal().SignIn(context.Background(), "FULL-ABCDEFGHJKMN")
	label := f.clients["client-1"]
	if err == nil || err.Error() != "T3 gave tec-h the wrong access. Make a Full access code and sign in again." {
		t.Fatalf("got %v", err)
	}
	if exists(sessionFile(t)) {
		t.Fatal("a session file was written")
	}
	if got := revokes(t); !reflect.DeepEqual(got, []string{f.rowID(label)}) {
		t.Fatalf("want one revoke of the new %s, got %v", label, got)
	}
}

// S3.C r1 #3 (M18): when the session file cannot be saved, the new session is revoked, so no live token is left unused.
func TestSignInRevokesWhenSaveFails(t *testing.T) {
	setup(t)
	xdg(t)
	f := fakeT3Server(t)
	p := sessionFile(t)
	must(t, os.MkdirAll(filepath.Join(p, "blocked"), 0o700)) // a folder where the file goes: the rename fails
	_, err := newLocal().SignIn(context.Background(), "FULL-ABCDEFGHJKMN")
	label := f.clients["client-1"]
	if err == nil {
		t.Fatal("SignIn says signed in with no file")
	}
	if got := revokes(t); !reflect.DeepEqual(got, []string{f.rowID(label)}) {
		t.Fatalf("want one revoke of the new %s, got %v", label, got)
	}
}
