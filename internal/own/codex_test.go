package own

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/own/codexproto"
)

// TestCodexFakeAppServer is the fake `codex app-server` (the U10 fake_agent pattern): the driver runs this test
// binary through a wrapper script. It replays one script per spawn; a response line waits for the next client
// request and takes its id, a server request line waits for the client's answer, {"fake":"exit"} dies.
// Every spawn and client line is appended to $FAKE_CODEX_LOG.
func TestCodexFakeAppServer(t *testing.T) {
	scripts := os.Getenv("FAKE_CODEX_SCRIPTS")
	if scripts == "" {
		return
	}
	logPath := os.Getenv("FAKE_CODEX_LOG")
	prior, _ := os.ReadFile(logPath)
	spawns := strings.Count(string(prior), "spawn ")
	logf, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(2)
	}
	argv, _ := json.Marshal(os.Args[slices.Index(os.Args, "--")+1:])
	_, chatSet := os.LookupEnv("TEC_H_CHAT_ID")
	fmt.Fprintf(logf, "spawn %s home=%s chat_env=%v pid=%d\n", argv, os.Getenv("CODEX_HOME"), chatSet, os.Getpid())

	list := strings.Split(scripts, ",")
	script, err := os.ReadFile(list[min(spawns, len(list)-1)])
	if err != nil {
		os.Exit(2)
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, codexproto.MaxLine)
	next := func() codexproto.Message {
		for in.Scan() {
			fmt.Fprintf(logf, "in %s\n", in.Bytes())
			var m codexproto.Message
			if json.Unmarshal(in.Bytes(), &m) == nil {
				return m
			}
		}
		os.Exit(0)
		return codexproto.Message{}
	}
	nextRequest := func() json.RawMessage {
		c := next()
		for c.Method == "" || c.ID == nil {
			c = next()
		}
		return c.ID
	}
	var held json.RawMessage // {"fake":"await"} reads a request now; the next response line answers it
	for line := range strings.SplitSeq(strings.TrimSpace(string(script)), "\n") {
		switch line {
		case `{"fake":"exit"}`:
			os.Exit(3)
		case `{"fake":"hang"}`: // alive, never reads stdin again; bounded so a broken Stop leaks it for 30 s at most
			fmt.Fprintln(os.Stderr, "fake app-server: hanging")
			time.Sleep(30 * time.Second)
			os.Exit(4)
		case `{"fake":"huge"}`: // one line over codexproto.MaxLine
			fmt.Println(`{"method":"x","params":"` + strings.Repeat("a", 9<<20) + `"}`)
			continue
		case `{"fake":"await"}`:
			held = nextRequest()
			continue
		}
		var m map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &m) != nil {
			os.Exit(2)
		}
		_, isReq := m["method"]
		switch {
		case !isReq: // a response: answer the next client request with its id
			if m["id"] = held; held == nil {
				m["id"] = nextRequest()
			}
			held = nil
			b, _ := json.Marshal(m)
			line = string(b)
			fmt.Println(line)
		case m["id"] != nil: // a server request: wait for its answer
			fmt.Println(line)
			for c := next(); c.Method != "" || string(c.ID) != string(m["id"]); c = next() {
			}
		default:
			fmt.Println(line)
		}
	}
	for {
		next()
	}
}

type fakeCodex struct {
	d   *codexDriver
	log string
	evs []Event
}

func newFakeCodex(t *testing.T, scripts ...string) *fakeCodex {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	wrapper := "#!/bin/sh\nexec \"$FAKE_CODEX_TESTBIN\" -test.run='^TestCodexFakeAppServer$' -- \"$@\"\n"
	if err := os.WriteFile(bin, []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	for i, s := range scripts {
		scripts[i], _ = filepath.Abs(s)
	}
	f := &fakeCodex{log: filepath.Join(dir, "log")}
	t.Setenv("FAKE_CODEX_TESTBIN", os.Args[0])
	t.Setenv("FAKE_CODEX_SCRIPTS", strings.Join(scripts, ","))
	t.Setenv("FAKE_CODEX_LOG", f.log)
	t.Setenv("TEC_H_CHAT_ID", "leaked") // the daemon scrubs it (1E.8); the driver must not hand it on either
	d, err := NewDriver("codex", Config{Account: "work", Home: filepath.Join(dir, "home"), Bin: bin})
	if err != nil {
		t.Fatal(err)
	}
	f.d = d.(*codexDriver)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = f.d.Stop(ctx)
	})
	return f
}

// wait reads events until one matches, failing after 10 s.
func (f *fakeCodex) wait(t *testing.T, what string, match func(Event) bool) Event {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case e, ok := <-f.d.Events():
			if !ok {
				t.Fatalf("events closed waiting for %s; saw %+v", what, f.evs)
			}
			f.evs = append(f.evs, e)
			if match(e) {
				return e
			}
		case <-timeout:
			t.Fatalf("no %s; saw %+v", what, f.evs)
		}
	}
}

// sent returns the params of every client line with method, in order.
func (f *fakeCodex) sent(t *testing.T, method string) []json.RawMessage {
	t.Helper()
	b, _ := os.ReadFile(f.log)
	var out []json.RawMessage
	for line := range strings.SplitSeq(string(b), "\n") {
		var m codexproto.Message
		if l, ok := strings.CutPrefix(line, "in "); ok && json.Unmarshal([]byte(l), &m) == nil && m.Method == method {
			out = append(out, m.Params)
		}
	}
	return out
}

func (f *fakeCodex) logText() string { b, _ := os.ReadFile(f.log); return string(b) }

// pids lists the pid of every spawn so far, waiting up to 5 s for the first.
func (f *fakeCodex) pids(t *testing.T) []int {
	t.Helper()
	for range 500 {
		var out []int
		for line := range strings.SplitSeq(f.logText(), "\n") {
			if _, p, ok := strings.Cut(line, " pid="); ok && strings.HasPrefix(line, "spawn ") {
				n, _ := strconv.Atoi(p)
				out = append(out, n)
			}
		}
		if len(out) > 0 {
			return out
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no spawn")
	return nil
}

func gone(pid int) bool { return syscall.Kill(pid, 0) == syscall.ESRCH }

// stopWithin runs Stop with a 1 s ctx and fails unless it returns, and Events closes, within 3 s.
func (f *fakeCodex) stopWithin(t *testing.T) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		done <- f.d.Stop(ctx)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not return within its ctx + 2 s")
	}
	for range f.d.Events() {
	}
}

func codexKind(k EventKind, chatID string) func(Event) bool {
	return func(e Event) bool { return e.Kind == k && (chatID == "" || e.ChatID == chatID) }
}

func TestCodexLiveTurn(t *testing.T) {
	f := newFakeCodex(t, "testdata/live/codex-0.177.1/stdout.jsonl")
	ctx := context.Background()
	err := f.d.Start(ctx, StartOpts{ChatID: "c1", Cwd: "/tmp/project", Prompt: "hi",
		ExtraArgs: []string{"-c", "model_reasoning_effort=low"}, ThreadConfig: map[string]any{"rule": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if e := f.wait(t, "session", codexKind(EventSession, "c1")); e.NativeID != "00000000-0000-4000-8000-000000000214" {
		t.Fatalf("session = %+v", e)
	}
	var sub Event
	for range 4 {
		e := f.wait(t, "request", func(e Event) bool { return e.Kind == EventRequest || e.Kind == EventSubagent })
		if e.Kind == EventSubagent {
			sub = e
			e = f.wait(t, "request", codexKind(EventRequest, ""))
		}
		// the sub-agent's approval (id 3) is stored under the chat that owns the run (manager DECISION 01:49:40Z)
		if e.ChatID != "c1" || e.RequestKind != "approval" || !json.Valid(e.Payload) {
			t.Fatalf("request = %+v", e)
		}
		// DECISION 02:07:32Z (a): a sub-agent's request names the sub-agent chat; the root's names none
		fromSub := strings.Contains(string(e.Payload), `"threadId":"00000000-0000-4000-8000-000000000219"`)
		if fromSub != (e.NativeID != "") || fromSub && (e.NativeID != sub.ChatID || e.Title != "read_readme") {
			t.Fatalf("request = %+v (sub %+v)", e, sub)
		}
		// the live server offers accept, acceptWithExecpolicyAmendment and cancel: no decline, and no lasting rule from tec-h
		for _, bad := range []string{`"accept"`, `{"decision":"decline"}`, `{"decision":"acceptForSession"}`,
			`{"decision":{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["cat"]}}}`, `{}`} {
			if err := f.d.Answer(ctx, "c1", e.RequestID, json.RawMessage(bad)); err == nil {
				t.Fatalf("answer %s accepted", bad)
			}
		}
		if err := f.d.Answer(ctx, "c1", e.RequestID, json.RawMessage(`{"decision":"accept","extra":1}`)); err != nil {
			t.Fatal(err)
		}
	}
	if sub.NativeID != "00000000-0000-4000-8000-000000000219" || sub.ParentChatID != "c1" || sub.Title != "read_readme" || sub.ChatID == "" {
		t.Fatalf("subagent = %+v", sub)
	}
	end := f.wait(t, "sub-agent run end", codexKind(EventRunEnd, sub.ChatID))
	if end.Status != RunDone {
		t.Fatalf("sub-agent run end = %+v", end)
	}
	if !slices.ContainsFunc(f.evs, func(e Event) bool {
		return e.Kind == EventMessage && e.ChatID == sub.ChatID && strings.Contains(e.Text, "A sample project for test fixtures.")
	}) {
		t.Fatal("no sub-agent message")
	}
	if !slices.ContainsFunc(f.evs, func(e Event) bool {
		return e.Kind == EventLimit && e.Limit.Account == "work" && e.Limit.Window == "primary" && e.Limit.ResetsAt.Unix() == 1797129565
	}) {
		t.Fatal("no primary limit event")
	}
	if !slices.ContainsFunc(f.evs, func(e Event) bool { return e.Kind == EventRunStart && e.ChatID == "c1" }) {
		t.Fatal("no root run start")
	}

	log := f.logText()
	home := filepath.Join(filepath.Dir(f.log), "home")
	if !strings.Contains(log, `spawn ["app-server","-c","model_reasoning_effort=low"] home=`+home+` chat_env=false pid=`) {
		t.Fatalf("spawn line: %s", log)
	}
	if st := f.sent(t, codexproto.MethodThreadStart); len(st) != 1 || !strings.Contains(string(st[0]), `"config":{"rule":"x"}`) {
		t.Fatalf("thread/start = %s", st)
	}
	if n := strings.Count(log, `"result":{"decision":"accept"}`); n != 4 {
		t.Fatalf("%d answers sent, want 4", n)
	}
	if err := f.d.Answer(ctx, "c1", sub.ChatID, json.RawMessage(`{}`)); err == nil {
		t.Fatal("answer to an unknown request succeeded")
	}
}

// The live capture ends before the root turn does; this hand fixture has the root turn/completed.
func TestCodexRootTurnEnd(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/root-turn.jsonl")
	ctx := context.Background()
	if err := f.d.Start(ctx, StartOpts{ChatID: "c1", Cwd: "/tmp/project", Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	f.wait(t, "run start", codexKind(EventRunStart, "c1"))
	if e := f.wait(t, "tool", codexKind(EventTool, "c1")); e.Tool != "fileChange" {
		t.Fatalf("tool = %+v", e)
	}
	req := f.wait(t, "request", codexKind(EventRequest, "c1"))
	if req.RequestKind != "approval" || !strings.Contains(string(req.Payload), `"itemId":"patch-1"`) {
		t.Fatalf("request = %+v", req)
	}
	if err := f.d.Answer(ctx, "c1", req.RequestID, json.RawMessage(`{"decision":"acceptForSession"}`)); err == nil {
		t.Fatal("acceptForSession accepted")
	}
	if err := f.d.Answer(ctx, "c1", req.RequestID, json.RawMessage(`{"decision":"decline"}`)); err != nil {
		t.Fatal(err)
	}
	if e := f.wait(t, "ctx usage", func(e Event) bool { return e.Kind == EventTool && e.CtxMax > 0 }); e.CtxUsed != 13000 || e.CtxMax != 258400 {
		t.Fatalf("ctx = %+v", e)
	}
	if e := f.wait(t, "message", codexKind(EventMessage, "c1")); e.Role != "assistant" || e.Text != "Created hello.txt." {
		t.Fatalf("message = %+v", e)
	}
	if e := f.wait(t, "run end", codexKind(EventRunEnd, "c1")); e.Status != RunDone {
		t.Fatalf("run end = %+v", e)
	}
	if err := f.d.Answer(ctx, "c1", req.RequestID, json.RawMessage(`{"decision":"accept"}`)); err == nil {
		t.Fatal("second answer to one request succeeded")
	}
	if !strings.Contains(f.logText(), `in {"id":0,"result":{"decision":"decline"}}`) {
		t.Fatalf("fileChange answer:\n%s", f.logText())
	}
}

// A turn that completed before its turn/start response arrived leaves nothing to interrupt.
func TestCodexFastTurnLeavesNoStaleTurn(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/fast-turn.jsonl")
	ctx := context.Background()
	if err := f.d.Start(ctx, StartOpts{ChatID: "c1", Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	f.wait(t, "run end", codexKind(EventRunEnd, "c1"))
	ictx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := f.d.Interrupt(ictx, "c1"); err != nil || len(f.sent(t, codexproto.MethodTurnInterrupt)) != 0 {
		t.Fatalf("Interrupt after the turn ended: %v, sent %s", err, f.sent(t, codexproto.MethodTurnInterrupt))
	}
}

// compactScript is fast-turn.jsonl with an empty result for the request under test (thread/compact/start's
// result is not in the 0.177.1 schema; tec-h reads none of it).
func compactScript(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/hand/codex/fast-turn.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	lines[len(lines)-1] = `{"id":3,"result":{}}`
	p := filepath.Join(t.TempDir(), "compact.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// `/compact` alone asks the app-server to compact the thread; the turn it runs reports start and end as any turn.
func TestCodexCompactCallsCompact(t *testing.T) {
	f := newFakeCodex(t, compactScript(t))
	if err := f.d.Start(context.Background(), StartOpts{ChatID: "c1", Prompt: " /compact\n"}); err != nil {
		t.Fatal(err)
	}
	if e := f.wait(t, "user message", codexKind(EventMessage, "c1")); e.Role != "user" || e.Text != " /compact\n" {
		t.Fatalf("message = %+v", e)
	}
	if !slices.ContainsFunc(f.evs, codexKind(EventRunStart, "c1")) {
		t.Fatalf("no run start before the message; saw %+v", f.evs)
	}
	if !slices.ContainsFunc(f.evs, codexKind(EventRunEnd, "c1")) { // the script ends the turn before answering
		f.wait(t, "run end", codexKind(EventRunEnd, "c1"))
	}
	if got := f.sent(t, codexproto.MethodThreadCompactStart); len(got) != 1 || string(got[0]) != `{"threadId":"thr-1"}` {
		t.Fatalf("compact sent %s", got)
	}
	if got := f.sent(t, codexproto.MethodTurnStart); len(got) != 0 {
		t.Fatalf("turn/start sent %s", got)
	}
}

// Text around /compact is a prompt, not the command.
func TestCodexCompactWithTextIsATurn(t *testing.T) {
	for _, text := range []string{"/compact now", "please /compact"} {
		f := newFakeCodex(t, "testdata/hand/codex/fast-turn.jsonl")
		if err := f.d.Start(context.Background(), StartOpts{ChatID: "c1", Prompt: text}); err != nil {
			t.Fatal(err)
		}
		f.wait(t, "run end", codexKind(EventRunEnd, "c1"))
		if len(f.sent(t, codexproto.MethodTurnStart)) != 1 || len(f.sent(t, codexproto.MethodThreadCompactStart)) != 0 {
			t.Fatalf("%q: turn/start %s, compact %s", text, f.sent(t, codexproto.MethodTurnStart), f.sent(t, codexproto.MethodThreadCompactStart))
		}
	}
}

// ThreadCompactStartParams and its method match the 0.177.1 schema (the request's params live only in ClientRequest.json).
func TestCodexCompactMatchesSchema(t *testing.T) {
	b, err := os.ReadFile("testdata/codex-schema-0.177.1/ClientRequest.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		OneOf []struct {
			Properties struct {
				Method struct{ Enum []string }
				Params struct {
					Ref string `json:"$ref"`
				}
			}
		}
		Definitions map[string]struct {
			Properties map[string]json.RawMessage
			Required   []string
		}
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	var ref string
	for _, r := range s.OneOf {
		if slices.Contains(r.Properties.Method.Enum, codexproto.MethodThreadCompactStart) {
			ref = r.Properties.Params.Ref
		}
	}
	def, ok := s.Definitions[strings.TrimPrefix(ref, "#/definitions/")]
	got, _ := json.Marshal(codexproto.ThreadCompactStartParams{ThreadID: "x"})
	if !ok || !slices.Equal(def.Required, []string{"threadId"}) || len(def.Properties) != 1 || string(got) != `{"threadId":"x"}` {
		t.Fatalf("schema ref %q def %+v, params %s", ref, def, got)
	}
}

// Permissions and user-input answers keep only the keys the schema gives, with scope "turn" at most.
func TestCodexAnswerShapes(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/answers.jsonl")
	ctx := context.Background()
	if err := f.d.Start(ctx, StartOpts{ChatID: "c1", Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	perm := f.wait(t, "permissions request", codexKind(EventRequest, "c1"))
	for _, bad := range []string{`{"decision":"accept"}`, `{"permissions":{},"scope":"session"}`, `{"permissions":[]}`, `[]`} {
		if err := f.d.Answer(ctx, "c1", perm.RequestID, json.RawMessage(bad)); err == nil {
			t.Fatalf("permissions answer %s accepted", bad)
		}
	}
	if err := f.d.Answer(ctx, "c1", perm.RequestID, json.RawMessage(`{"permissions":{"network":{"enabled":true}},"strictAutoReview":false}`)); err != nil {
		t.Fatal(err)
	}
	q := f.wait(t, "question", codexKind(EventRequest, "c1"))
	if q.RequestKind != "question" {
		t.Fatalf("question = %+v", q)
	}
	for _, bad := range []string{`{"answers":"yes"}`, `{"answers":{"q1":"yes"}}`, `{}`} {
		if err := f.d.Answer(ctx, "c1", q.RequestID, json.RawMessage(bad)); err == nil {
			t.Fatalf("user-input answer %s accepted", bad)
		}
	}
	if err := f.d.Answer(ctx, "c1", q.RequestID, json.RawMessage(`{"answers":{"q1":{"answers":["yes"]}},"extra":1}`)); err != nil {
		t.Fatal(err)
	}
	f.wait(t, "run end", codexKind(EventRunEnd, "c1"))
	log := f.logText()
	for _, want := range []string{
		`in {"id":0,"result":{"permissions":{"network":{"enabled":true}},"scope":"turn"}}`,
		`in {"id":1,"result":{"answers":{"q1":{"answers":["yes"]}}}}`,
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("no %s in:\n%s", want, log)
		}
	}
}

func TestCodexUsageLimit(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/usage-limit.jsonl")
	if err := f.d.Start(context.Background(), StartOpts{ChatID: "c1", Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	e := f.wait(t, "run end", codexKind(EventRunEnd, "c1"))
	if e.Status != RunError || e.ErrorClass != ErrorUsageLimit || e.ResetAt.Unix() != 1797129565 {
		t.Fatalf("run end = %+v", e)
	}
}

// No codex window is exhausted, so the reset comes from the message text; the exhausted window of another
// limitId is not the account's allowance and must neither be reported nor used.
func TestCodexUsageLimitFromText(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/usage-text.jsonl")
	if err := f.d.Start(context.Background(), StartOpts{ChatID: "c1", Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	e := f.wait(t, "run end", codexKind(EventRunEnd, "c1"))
	if want := time.Date(2036, 12, 20, 12, 6, 0, 0, time.Local); e.ErrorClass != ErrorUsageLimit || !e.ResetAt.Equal(want) {
		t.Fatalf("run end = %+v, want reset %v", e, want)
	}
	for _, l := range f.evs {
		if l.Kind == EventLimit && l.Limit.UsedPct == 100 {
			t.Fatalf("limit of another limitId reported: %+v", l.Limit)
		}
	}
}

func TestCodexLimitReset(t *testing.T) {
	w := func(pct float64, at int64) *codexproto.RateLimit {
		return &codexproto.RateLimit{UsedPercent: pct, ResetsAt: at}
	}
	for name, c := range map[string]struct {
		s    codexproto.RateLimitSnapshot
		want int64
	}{
		"both exhausted: the later":     {codexproto.RateLimitSnapshot{Primary: w(100, 200), Secondary: w(100, 900)}, 900},
		"later first":                   {codexproto.RateLimitSnapshot{Primary: w(100, 900), Secondary: w(100, 200)}, 900},
		"one exhausted":                 {codexproto.RateLimitSnapshot{Primary: w(40, 900), Secondary: w(100, 200)}, 200},
		"exhausted without reset: zero": {codexproto.RateLimitSnapshot{Primary: w(100, 0), Secondary: w(100, 900)}, 0},
		"none exhausted: zero":          {codexproto.RateLimitSnapshot{Primary: w(99, 200), Secondary: w(10, 900)}, 0},
	} {
		got := codexLimitReset(c.s)
		if (c.want == 0) != got.IsZero() || c.want != 0 && got.Unix() != c.want {
			t.Errorf("%s: codexLimitReset = %v, want %d", name, got, c.want)
		}
	}
}

func TestCodexUsageLimitClass(t *testing.T) {
	for info, want := range map[string]bool{
		`"usageLimitExceeded"`: true,
		`"rateLimitExceeded"`:  true,
		`{"responseTooManyFailedAttempts":{"httpStatusCode":429}}`: true,
		`{"httpConnectionFailed":{"httpStatusCode":500}}`:          false,
		`"contextWindowExceeded"`:                                  false,
		`null`:                                                     false,
	} {
		if got := codexUsageLimit(json.RawMessage(info)); got != want {
			t.Errorf("codexUsageLimit(%s) = %v", info, got)
		}
	}
}

func TestCodexResetFromText(t *testing.T) {
	loc := time.FixedZone("X", 2*3600)
	failed := time.Date(2026, 12, 13, 3, 0, 0, 0, loc)
	for msg, want := range map[string]time.Time{
		"You've hit your usage limit. Try again at 4:40 AM.":   time.Date(2026, 12, 13, 4, 41, 0, 0, loc),
		"Limit reached; try again at Dec 20th, 2026 12:05 PM.": time.Date(2026, 12, 20, 12, 6, 0, 0, loc),
		"You've hit your usage limit. Try again at 2:00 AM.":   {}, // already past
		"You've hit your usage limit.":                         {},
		"Limit reached; try again at Foo 20th, 2026 12:05 PM.": {},
	} {
		if got := codexResetFromText(msg, failed); !got.Equal(want) {
			t.Errorf("codexResetFromText(%q) = %v, want %v", msg, got, want)
		}
	}
}

func TestCodexRefusals(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/refusals.jsonl")
	if err := f.d.Start(context.Background(), StartOpts{ChatID: "c1", Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	f.wait(t, "run end", codexKind(EventRunEnd, "c1"))
	log := f.logText()
	for _, id := range []string{"7", "8"} {
		if !strings.Contains(log, `in {"id":`+id+`,"error":{"code":-32601,"message":"unsupported by tec-h"}}`) {
			t.Fatalf("no error reply to request %s:\n%s", id, log)
		}
	}
	if slices.ContainsFunc(f.evs, codexKind(EventRequest, "")) {
		t.Fatal("a refused request reached the store")
	}
	if h := f.d.Health(); h["refused_auth"] != 1 || h["unsupported_requests"] != 1 {
		t.Fatalf("health = %v", h)
	}
}

func TestCodexRefusesOtherVersion(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/version.jsonl")
	err := f.d.Start(context.Background(), StartOpts{ChatID: "c1", Prompt: "hi"})
	var uv ErrUnsupportedVersion
	if !errors.As(err, &uv) || uv != (ErrUnsupportedVersion{Provider: "Codex", Version: "0.178.0"}) {
		t.Fatalf("Start = %v", err)
	}
	if n := strings.Count(f.logText(), "in "); n != 1 || len(f.sent(t, codexproto.MethodInitialize)) != 1 {
		t.Fatalf("sent more than initialize:\n%s", f.logText())
	}
	if h := f.d.Health(); h["refused_versions"] != 1 {
		t.Fatalf("health = %v", h)
	}
}

func TestCodexCrashThenResume(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/crash.jsonl", "testdata/hand/codex/resume.jsonl")
	ctx := context.Background()
	cfg := map[string]any{"rule": "x"}
	if err := f.d.Start(ctx, StartOpts{ChatID: "c1", Cwd: "/tmp/project", Prompt: "hi", ThreadConfig: cfg}); err != nil {
		t.Fatal(err)
	}
	f.wait(t, "run start", codexKind(EventRunStart, "c1"))
	if err := f.d.Interrupt(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	if in := f.sent(t, codexproto.MethodTurnInterrupt); len(in) != 1 || string(in[0]) != `{"threadId":"thr-1","turnId":"turn-1"}` {
		t.Fatalf("turn/interrupt = %s", in)
	}
	if e := f.wait(t, "crash run end", codexKind(EventRunEnd, "c1")); e.Status != RunInterrupted {
		t.Fatalf("run end = %+v", e)
	}

	if err := f.d.Send(ctx, "c1", "again"); err != nil {
		t.Fatal(err)
	}
	rs := f.sent(t, codexproto.MethodThreadResume)
	if len(rs) != 1 || string(rs[0]) != `{"threadId":"thr-1","cwd":"/tmp/project","config":{"rule":"x"}}` {
		t.Fatalf("thread/resume = %s", rs)
	}
	if e := f.wait(t, "run end", codexKind(EventRunEnd, "c1")); e.Status != RunDone {
		t.Fatalf("run end = %+v", e)
	}
	if h := f.d.Health(); h["restarts"] != 1 {
		t.Fatalf("health = %v", h)
	}
}

func TestCodexStopClosesEvents(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/resume.jsonl")
	if err := f.d.Start(context.Background(), StartOpts{ChatID: "c1", Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := f.d.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	for range f.d.Events() {
	}
	if err := f.d.Send(context.Background(), "c1", "x"); err == nil {
		t.Fatal("Send after Stop succeeded")
	}
}

// A line over MaxLine kills the app-server and ends its runs as errors; the next Send respawns.
func TestCodexOversizeLine(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/huge.jsonl", "testdata/hand/codex/resume.jsonl")
	ctx := context.Background()
	if err := f.d.Start(ctx, StartOpts{ChatID: "c1", Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	if e := f.wait(t, "run end", codexKind(EventRunEnd, "c1")); e.Status != RunError || e.Signal != "killed" || e.ExitCode != -1 {
		t.Fatalf("run end = %+v", e)
	}
	if !slices.ContainsFunc(f.evs, func(e Event) bool {
		return e.Kind == EventError && e.ChatID == "c1" && e.Text == "codex app-server output unreadable: bufio.Scanner: token too long"
	}) {
		t.Fatalf("no error event saying why; saw %+v", f.evs)
	}
	if pid := f.pids(t)[0]; !gone(pid) {
		t.Fatalf("app-server %d still alive", pid)
	}
	if h := f.d.Health(); h["scan_errors"] != 1 {
		t.Fatalf("health = %v", h)
	}
	if err := f.d.Send(ctx, "c1", "again"); err != nil {
		t.Fatal(err)
	}
	if e := f.wait(t, "run end", codexKind(EventRunEnd, "c1")); e.Status != RunDone {
		t.Fatalf("run end = %+v", e)
	}
}

// A spawn after Stop opens no pipe it would leave open.
func TestCodexSpawnAfterStopLeaksNoFD(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/resume.jsonl")
	f.stopWithin(t)
	fds := func() (n int) { // os.ReadDir("/dev/fd") fails on darwin, so probe each fd
		var st syscall.Stat_t
		for fd := range 4096 {
			if syscall.Fstat(fd, &st) == nil {
				n++
			}
		}
		return n
	}
	before := fds()
	for range 20 {
		if _, err := f.d.spawn(); !errors.Is(err, errCodexStopped) {
			t.Fatalf("spawn after Stop = %v", err)
		}
	}
	if after := fds(); after != before {
		t.Fatalf("open fds %d -> %d", before, after)
	}
}

// Stop returns by its ctx even while a Start waits on an initialize that never comes.
func TestCodexStopDuringHungInitialize(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/hang.jsonl")
	started := make(chan error, 1)
	go func() { started <- f.d.Start(context.Background(), StartOpts{ChatID: "c1", Prompt: "hi"}) }()
	pid := f.pids(t)[0]
	f.stopWithin(t)
	if err := <-started; err == nil {
		t.Fatal("Start succeeded")
	}
	if !gone(pid) {
		t.Fatalf("app-server %d still alive", pid)
	}
}

// Stop returns by its ctx even while a Send is stuck writing to an app-server that stopped reading.
func TestCodexStopDuringBlockedSend(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/hang-turn.jsonl")
	if err := f.d.Start(context.Background(), StartOpts{ChatID: "c1", Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	f.wait(t, "run start", codexKind(EventRunStart, "c1"))
	sent := make(chan error, 1)
	go func() { sent <- f.d.Send(context.Background(), "c1", strings.Repeat("x", 1<<20)) }()
	time.Sleep(200 * time.Millisecond) // let the write fill the pipe
	f.stopWithin(t)
	if err := <-sent; err == nil {
		t.Fatal("Send succeeded")
	}
	if pid := f.pids(t)[0]; !gone(pid) {
		t.Fatalf("app-server %d still alive", pid)
	}
}

// An app-server killed mid-run ends the run with its exit code, signal and stderr tail (DECISION (b), as TestClaudeKilledMidRun).
func TestCodexKilledMidRun(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/hang-turn.jsonl")
	if err := f.d.Start(context.Background(), StartOpts{ChatID: "c1", Prompt: "hi"}); err != nil {
		t.Fatal(err)
	}
	f.wait(t, "run start", codexKind(EventRunStart, "c1"))
	time.Sleep(100 * time.Millisecond) // let the stderr line arrive
	if err := syscall.Kill(f.pids(t)[0], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	e := f.wait(t, "run end", codexKind(EventRunEnd, "c1"))
	if e.Status != RunInterrupted || e.Signal != "killed" || e.ExitCode != -1 || e.Stderr != "fake app-server: hanging\n" {
		t.Fatalf("run end = %+v", e)
	}
}

// ExtraArgs come from the Start that first spawns the app-server and are kept for every respawn.
func TestCodexExtraArgsKept(t *testing.T) {
	f := newFakeCodex(t, "testdata/hand/codex/crash.jsonl", "testdata/hand/codex/resume.jsonl")
	ctx := context.Background()
	if err := f.d.Start(ctx, StartOpts{ChatID: "c1", Prompt: "hi", ExtraArgs: []string{"-c", "a=1"}}); err != nil {
		t.Fatal(err)
	}
	f.wait(t, "run start", codexKind(EventRunStart, "c1"))
	if err := f.d.Interrupt(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	f.wait(t, "crash run end", codexKind(EventRunEnd, "c1"))
	if err := f.d.Start(ctx, StartOpts{ChatID: "c2", Prompt: "hi", ExtraArgs: []string{"-c", "b=2"}}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(f.logText(), `spawn ["app-server","-c","a=1"]`); n != 2 {
		t.Fatalf("%d spawns with the first ExtraArgs, want 2:\n%s", n, f.logText())
	}
}
