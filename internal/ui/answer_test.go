package ui

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// 0.h: `tec-h <id> --read-only` opens the chat read-only, transcript focused, and send refuses.
func TestReadOnlyStart(t *testing.T) {
	f := mac()
	h := newHarness(t, 200, 50, Options{OpenID: "t1", OpenReadOnly: true}, f)
	if h.m.focus != pTranscript {
		t.Errorf("focus %v, want the transcript", h.m.focus)
	}
	h.mustHave("read-only: agent thread")
	if !strings.Contains(stripPlain(h.m.headerLine(100)), "read-only") {
		t.Errorf("header %q lacks read-only", stripPlain(h.m.headerLine(100)))
	}
	h.press("i")
	h.typeText("hi")
	h.press("enter")
	h.mustHave("agent threads are read-only")
	if len(f.sends) != 0 {
		t.Errorf("sent %v", f.sends)
	}
}

func oneQ() data.Request {
	return data.Request{ID: "r1", Kind: "question", Questions: []data.Question{{ID: "q1", Header: "Pick a colour", Text: "Which colour should the button be?",
		Options: []data.Option{{Label: "Red", Desc: "warm"}, {Label: "Blue", Desc: "cool"}, {Label: "Green", Desc: "calm"}}}}}
}

func threeQ() data.Request {
	return data.Request{ID: "r3", Kind: "question", Questions: []data.Question{
		{ID: "q1", Header: "Checks", Text: "Which checks should run?", Multi: true, Options: []data.Option{{Label: "Unit"}, {Label: "Vet"}, {Label: "Race"}}},
		{ID: "q2", Header: "Branch", Text: "Which branch?", Options: []data.Option{{Label: "main"}, {Label: "dev"}}},
		{ID: "q3", Header: "Push", Text: "Push after?", Options: []data.Option{{Label: "Yes"}, {Label: "No"}}},
	}}
}

// askFake is mac() whose chats with a request are waiting; every chat has an https link.
func askFake(rs map[string][]data.Request) *fakeBE { return asking(mac(), rs) }

// asking makes f's chats with a request waiting; every chat has an https link.
func asking(f *fakeBE, rs map[string][]data.Request) *fakeBE {
	f.reqs = rs
	for _, ts := range f.threads {
		for i := range ts {
			ts[i].Link = "https://example.com/" + ts[i].ID
			if len(rs[ts[i].ID]) > 0 {
				ts[i].Status, ts[i].PendingRequests = "waiting", 1
			}
		}
	}
	base := f.show
	f.show = func(id string, n int) (data.ThreadState, error) {
		st, err := base(id, n)
		for _, ts := range f.threads {
			for _, t := range ts {
				if t.ID == id {
					st.Thread.Title = t.Title
				}
			}
		}
		if len(rs[id]) > 0 {
			st.Thread.Status, st.Thread.PendingRequests = "waiting", 1
		}
		return st, err
	}
	return f
}

// openChat opens chat id from the Chats panel and leaves the box for the transcript.
func (h *harness) openChat(id string) {
	h.t.Helper()
	h.selectChat(id)
	h.press("enter", "esc")
}

// selectChat focuses Chats and highlights chat id.
func (h *harness) selectChat(id string) {
	h.t.Helper()
	h.press("3", "g")
	for i := 0; i < 10; i++ {
		if it, ok := h.m.chats.SelectedItem().(chatItem); ok && it.t.ID == id {
			return
		}
		h.press("j")
	}
	h.t.Fatalf("no chat %s", id)
}

func TestAnswerPanelSingle(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {oneQ()}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R")
	h.mustHave("Question from Precomputes Sample Previews on CPU")
	h.mustHave("Which colour should the button be?")
	h.press("down", "enter")
	h.mustHave("Send answers")
	h.press("enter")
	want := []map[string]data.Answer{{"q1": {Picks: []string{"Blue"}}}}
	if !reflect.DeepEqual(f.answers, want) {
		t.Errorf("answers %+v, want %+v", f.answers, want)
	}
	if h.m.overlay != ovNone {
		t.Error("the panel stayed open after a send")
	}
}

func TestAnswerPanelMultiAndOther(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {threeQ()}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R")
	h.mustHave("1 of 3  choose any")
	h.press(" ", "down", " ", "tab")
	h.mustHave("2 of 3  one choice")
	h.press("down", "down", "enter")
	h.typeText("hi")
	h.press("enter", "tab", "enter")
	h.mustHave("Send answers")
	h.press("enter")
	want := []map[string]data.Answer{{"q1": {Picks: []string{"Unit", "Vet"}}, "q2": {Other: "hi"}, "q3": {Picks: []string{"Yes"}}}}
	if !reflect.DeepEqual(f.answers, want) {
		t.Errorf("answers %+v, want %+v", f.answers, want)
	}
}

// Send with a question left jumps to it and sends nothing.
func TestAnswerSendJumpsToUnanswered(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {threeQ()}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R", "tab", "tab")
	h.mustHave("3 questions left")
	h.press("enter")
	h.mustHave("2 questions left")
	h.press("enter")
	h.mustHave("1 of 3")
	if len(f.answers) != 0 {
		t.Errorf("sent %v", f.answers)
	}
}

func TestAnswerOtherTakesKeys(t *testing.T) {
	var ghost []string
	o := Options{Opener: Opener{Name: "Ghostty", Open: func(id, m, p, where, after string, ro bool) (string, bool, error) {
		ghost = append(ghost, id)
		return "", false, nil
	}}}
	f := askFake(map[string][]data.Request{"t2": {oneQ()}})
	h := newHarness(t, 200, 50, o, f)
	h.openChat("t2")
	pick := h.m.models[data.LocalLabel].pick
	h.press("R", "down", "down", "down", "enter")
	typed := "Fix 1 * ? F U T q R V P"
	h.typeText(typed)
	h.press("enter")
	if h.m.overlay != ovAnswer || h.m.ans.picks["q1"].Other != typed {
		t.Fatalf("overlay %v, other %q", h.m.overlay, h.m.ans.picks["q1"].Other)
	}
	if len(ghost) != 0 || len(f.stars) != 0 || f.count("start") != 0 || !reflect.DeepEqual(h.m.models[data.LocalLabel].pick, pick) {
		t.Errorf("an action ran: ghostty %v stars %v starts %d", ghost, f.stars, f.count("start"))
	}
	h.press("enter")
	h.typeText("zzz")
	h.press("esc")
	if h.m.overlay != ovAnswer || h.m.ans.editing || h.m.ans.picks["q1"].Other != typed {
		t.Errorf("esc: overlay %v editing %v other %q", h.m.overlay, h.m.ans.editing, h.m.ans.picks["q1"].Other)
	}
	h.mustHave("✓ Other: " + typed)
}

func TestAnswerPanelApprovalReadOnly(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {{ID: "a1", Kind: "approval"}}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R")
	h.mustHave("Approval for Precomputes Sample Previews on CPU")
	h.mustHave("tec-h answers questions only.")
	h.mustHave("answer this in T3 (w)")
	h.press("enter", "j", "enter")
	if f.count("answer") != 0 {
		t.Errorf("sent %v", f.answers)
	}
}

func TestAnswerPanelWebKey(t *testing.T) {
	var links []string
	o := Options{OpenURL: func(u string) error { links = append(links, u); return nil }}
	check := func(name string, want ...string) {
		t.Helper()
		if fmt.Sprint(links) != fmt.Sprint(want) {
			t.Errorf("%s: opened %v, want %v", name, links, want)
		}
		links = nil
	}
	const l1, l2 = "https://example.com/t1", "https://example.com/t2"

	for _, r := range []data.Request{oneQ(), {ID: "a1", Kind: "approval"}} {
		h := newHarness(t, 200, 50, o, askFake(map[string][]data.Request{"t2": {r}}))
		h.openChat("t2")
		h.press("R", "w")
		check(r.Kind+" panel", l2)
	}

	f := askFake(map[string][]data.Request{"t2": {oneQ()}})
	f.answerErr = data.ErrNoAnswer
	h := newHarness(t, 200, 50, o, f)
	h.openChat("t2")
	h.press("R", "enter", "enter")
	h.mustHave("answer this in T3 (w)")
	h.mustNot("Couldn't send")
	h.press("w")
	check("fallback panel", l2)

	h = newHarness(t, 200, 50, o, askFake(map[string][]data.Request{"t2": {oneQ()}}))
	h.openChat("t1")
	h.selectChat("t2")
	h.press("R", "w")
	check("highlighted chat, t1 open", l2)
	if h.m.chat.id != "t1" {
		t.Errorf("open chat %s, want t1", h.m.chat.id)
	}

	h = newHarness(t, 200, 50, o, askFake(map[string][]data.Request{"t2": {oneQ()}}))
	h.selectChat("t2")
	h.press("R", "w")
	check("highlighted chat, none open", l2)

	f = askFake(map[string][]data.Request{"t1": {oneQ()}})
	f.tree = sampleTree()
	h = newHarness(t, 200, 50, o, f)
	h.openChat("t1")
	h.press("a", "enter") // agent thread a1 open, focus on the transcript
	h.press("R")
	h.mustHave("Question from T3 CLI Availability")
	h.press("w")
	check("agent thread open", l1)

	h = newHarness(t, 200, 50, o, askFake(map[string][]data.Request{"t2": {oneQ()}}))
	h.press("M", "w")
	check("model picker")
	if h.m.overlay != ovPicker {
		t.Error("w closed the model picker")
	}
	h.press("esc", "o", "w")
	check("order menu")
	if h.m.overlay != ovPicker || h.m.menu == nil {
		t.Error("w closed the order menu")
	}
}

func TestAnswerErrorKeepsPicks(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {oneQ()}})
	f.answerErr = errors.New("server said no")
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R", "down", "enter", "enter")
	h.mustHave("Couldn't send: server said no")
	h.mustHave("Your picks are kept. enter tries again.")
	h.press("esc")
	h.mustNot("Question from")
	h.press("R")
	h.mustHave("✓ Blue")
}

func TestFocusBoxOfWaitingChatKeepsPanelClosed(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, askFake(map[string][]data.Request{"t2": {oneQ()}}))
	h.openChat("t2")
	h.press("i")
	if h.m.focus != pBox || h.m.overlay != ovNone {
		t.Errorf("focus %v overlay %v", h.m.focus, h.m.overlay)
	}
}

func TestPickerKeysInertInNewOverlays(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {oneQ()}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R", "down")
	before := *h.m.ans
	calls := len(f.calls)
	h.press("1", "*", "F", "U", "T")
	if h.m.overlay != ovAnswer || h.m.ans.cur != before.cur || h.m.ans.q != before.q || !reflect.DeepEqual(h.m.ans.picks, before.picks) {
		t.Errorf("panel changed: overlay %v cur %d q %d picks %v", h.m.overlay, h.m.ans.cur, h.m.ans.q, h.m.ans.picks)
	}
	if len(f.calls) != calls || len(f.stars) != 0 {
		t.Errorf("calls %v", f.calls[calls:])
	}
}

// R on a chat with nothing waiting says so and opens nothing.
func TestAnswerNothingWaiting(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, askFake(nil))
	h.openChat("t1")
	h.press("R")
	h.mustHave("No question waiting in this chat.")
	if h.m.overlay != ovNone {
		t.Error("a panel opened")
	}
}

// The panel closes when the request is answered elsewhere.
func TestAnswerPanelClosedByT3(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {oneQ()}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R")
	f.mu.Lock()
	f.reqs = map[string][]data.Request{}
	f.mu.Unlock()
	h.tick(tkChat)
	if h.m.overlay != ovNone {
		t.Fatal("the panel stayed open")
	}
	h.mustHave("Answered in T3.")
}

// A send that failed because the request is gone keeps its error and picks until esc (plan R7d).
func TestAnswerPanelKeepsStaleSendError(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {oneQ()}})
	f.answerErr = errors.New("request is stale")
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R", "down", "enter", "enter")
	h.mustHave("Couldn't send: request is stale")
	f.mu.Lock()
	f.reqs = map[string][]data.Request{}
	f.mu.Unlock()
	h.tick(tkChat)
	if h.m.overlay != ovAnswer {
		t.Fatal("the panel closed over a send error")
	}
	h.mustHave("Couldn't send: request is stale")
	h.mustHave("✓ Blue")
	h.press("esc")
	if h.m.overlay != ovNone {
		t.Error("esc left the panel open")
	}
}

// A poll that finds the request gone must not close the panel while a send is in flight or after its error,
// first send or retry; the late error and the picks are then still on screen until esc.
func TestAnswerPanelPollDuringSend(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {oneQ()}})
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	hold := func() {
		f.mu.Lock()
		f.answerGate = make(chan struct{})
		f.mu.Unlock()
		t.Cleanup(func() { close(f.answerGate) })
	}
	gone := func() {
		f.mu.Lock()
		f.reqs = map[string][]data.Request{}
		f.mu.Unlock()
		h.tick(tkChat)
		if h.m.overlay != ovAnswer {
			t.Fatal("a poll closed the panel")
		}
	}
	fail := func() {
		h.send(answerMsg{h.m.ans, errors.New("this request is no longer waiting")})
		h.mustHave("Couldn't send: this request is no longer waiting")
		h.mustHave("✓ Blue")
		if h.m.ansKept == nil && h.m.ans == nil {
			t.Fatal("picks dropped")
		}
	}
	hold()
	h.press("R", "down", "enter", "enter")
	h.mustHave("Sending…")
	gone()
	h.mustHave("Sending…")
	fail()
	gone()

	h.press("enter") // retry; the first Answer still holds the gate
	h.mustHave("Sending…")
	gone()
	fail()
	h.press("esc")
	if h.m.overlay != ovNone {
		t.Error("esc left the panel open")
	}
}

// With an error showing, a new request in the chat does not switch the panel: esc then R opens it fresh.
func TestAnswerPanelErrorOverNewRequest(t *testing.T) {
	f := askFake(map[string][]data.Request{"t2": {oneQ()}})
	f.answerErr = errors.New("server said no")
	h := newHarness(t, 200, 50, Options{}, f)
	h.openChat("t2")
	h.press("R", "down", "enter", "enter")
	h.mustHave("Couldn't send: server said no")
	next := oneQ()
	next.ID = "r2"
	f.mu.Lock()
	f.reqs = map[string][]data.Request{"t2": {next}}
	f.mu.Unlock()
	h.tick(tkChat)
	if h.m.overlay != ovAnswer || h.m.ans.req.ID != "r1" {
		t.Fatalf("panel moved: overlay %v", h.m.overlay)
	}
	h.mustHave("Couldn't send: server said no")
	h.press("esc", "R")
	if h.m.overlay != ovAnswer || h.m.ans.req.ID != "r2" || len(h.m.ans.picks) != 0 {
		t.Errorf("new request not opened fresh: %+v", h.m.ans)
	}
	h.mustNot("Couldn't send")
}
