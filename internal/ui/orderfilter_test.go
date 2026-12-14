package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"

	"github.com/charmbracelet/bubbles/list"
)

// sixChats is the OF.b fixture: 2 waiting, 2 running, 2 idle, fixed UpdatedAt.
func sixChats() *fakeBE {
	f := mac()
	f.threads["/Users/x/.t3/scratch"] = []data.Thread{
		{ID: "w1", Title: "Wait one", Status: "idle", PendingRequests: 1, UpdatedAt: t0.Add(-time.Hour)},
		{ID: "w2", Title: "wait two", Status: "waiting", UpdatedAt: t0.Add(-3 * time.Hour)},
		{ID: "r1", Title: "Run one", Status: "running", UpdatedAt: t0.Add(-2 * time.Hour)},
		{ID: "r2", Title: "run two", Status: "running", UpdatedAt: t0},
		{ID: "i1", Title: "Idle one", Status: "completed", UpdatedAt: t0.Add(-30 * time.Minute)},
		{ID: "i2", Title: "idle two", Status: "idle", UpdatedAt: t0.Add(-5 * time.Hour)},
		{ID: "s1", Title: "settled one", Status: "completed", Settled: true, UpdatedAt: t0.Add(-9 * time.Hour)},
	}
	return f
}

func chatIDs(h *harness) []string {
	var out []string
	for _, it := range h.m.chats.VisibleItems() {
		out = append(out, it.(chatItem).t.ID)
	}
	return out
}

func agentIDs(h *harness) []string {
	var out []string
	for _, it := range h.m.agents.VisibleItems() {
		out = append(out, it.(agentItem).a.ThreadID)
	}
	return out
}

func TestChatOrders(t *testing.T) {
	for _, c := range []struct {
		order string
		dir   int
		want  string
	}{
		{"status", 0, "w1 w2 r2 r1 i1 i2"},
		{"status", 1, "i1 i2 w1 w2 r2 r1"},
		{"recent", 0, "r2 i1 w1 r1 w2 i2"},
		{"recent", 1, "i2 w2 r1 w1 i1 r2"},
		{"title", 0, "i1 i2 r1 r2 w1 w2"},
		{"title", 1, "w2 w1 r2 r1 i2 i1"},
	} {
		h := newHarness(t, 200, 50, Options{}, sixChats())
		h.m.ordChats = listOrd{Order: c.order, Dir: c.dir}
		h.m.rebuildChats()
		if got := strings.Join(chatIDs(h), " "); got != c.want {
			t.Errorf("%s dir %d: %s, want %s", c.order, c.dir, got, c.want)
		}
	}
}

func TestChatShowFilters(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, sixChats())
	for show, want := range map[string]string{"all": "w1 w2 r2 r1 i1 i2", "running": "r2 r1", "waiting": "w1 w2", "not": "i1 i2"} {
		h.m.ordChats = listOrd{Show: show}
		h.m.rebuildChats()
		if got := strings.Join(chatIDs(h), " "); got != want {
			t.Errorf("show %s: %s, want %s", show, got, want)
		}
	}
	h.press("s") // settled rows obey Show
	for show, want := range map[string]string{"running": "r2 r1", "not": "i1 i2 s1"} {
		h.m.ordChats = listOrd{Show: show}
		h.m.rebuildChats()
		if got := strings.Join(chatIDs(h), " "); got != want {
			t.Errorf("settled shown, show %s: %s, want %s", show, got, want)
		}
	}
}

func TestChatTextFilterKeepsOrder(t *testing.T) {
	h := newHarness(t, 200, 50, Options{}, sixChats())
	h.m.ordChats = listOrd{Order: "title"}
	h.m.rebuildChats()
	h.press("3", "/")
	if sc := h.m.scope(); sc.Mode != "typing" || sc.Panel != "filter" {
		t.Fatalf("scope while filtering chats: %v", sc)
	}
	h.typeText("two")
	h.press("enter")
	if got := strings.Join(chatIDs(h), " "); got != "i2 r2 w2" {
		t.Errorf("filtered: %s, want i2 r2 w2 in title order", got)
	}
	h.mustHave("/ two")
	h.mustHave("3 of 6")
	h.press("esc")
	if got := len(chatIDs(h)); got != 6 {
		t.Errorf("after esc %d rows, want 6", got)
	}
}

// QA r1 #2: enter on a text that matches nothing keeps the filter, and the list says so.
func TestNoMatchTextFilterIsKeptOnEnter(t *testing.T) {
	f := mac()
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("3", "/")
	h.typeText("zzz")
	h.press("enter")
	if h.m.chats.FilterState() != list.FilterApplied || h.m.ordChats.Text != "zzz" {
		t.Fatalf("chats filter %v, kept text %q", h.m.chats.FilterState(), h.m.ordChats.Text)
	}
	h.mustHave(`No chats match "zzz".`)
	h.mustHave("Press esc to clear the text.")
	h.press("esc")
	if h.m.chats.FilterState() != list.Unfiltered || h.m.ordChats.Text != "" {
		t.Errorf("esc: filter %v, kept text %q", h.m.chats.FilterState(), h.m.ordChats.Text)
	}
	h.press("enter", "esc", "a", "/")
	h.typeText("lint")
	h.press("enter")
	if h.m.agents.FilterState() != list.FilterApplied {
		t.Fatalf("agents filter %v after enter", h.m.agents.FilterState())
	}
	h.mustHave(`No agents match "lint".`)
}

// QA r1 #3: an order or Show change puts the cursor on the first row.
func TestOrderChangeMovesCursorToFirstRow(t *testing.T) {
	f := mac()
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "a", "G")
	if h.m.agents.Index() == 0 {
		t.Fatal("setup: cursor already on the first row")
	}
	h.press("o", "j", "enter") // Order by: Status
	if i := h.m.agents.Index(); i != 0 {
		t.Errorf("agents cursor on row %d after an order change, want 0", i)
	}
	h.press("tab", "j", "enter", "esc") // Show: Running only
	if i := h.m.agents.Index(); i != 0 {
		t.Errorf("agents cursor on row %d after a Show change, want 0", i)
	}
	h2 := newHarness(t, 200, 50, Options{}, sixChats())
	h2.press("3", "G", "o", "j", "enter")
	if i := h2.m.chats.Index(); i != 0 {
		t.Errorf("chats cursor on row %d after an order change, want 0", i)
	}
}

func TestAgentOrdersAndFilters(t *testing.T) {
	f := mac()
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("enter", "esc", "a")
	for _, it := range h.m.agents.Items() {
		if it.(agentItem).lines == "" {
			t.Fatal("the default order is not the tree")
		}
	}
	for _, c := range []struct {
		ord  listOrd
		want string
	}{
		{listOrd{Show: "running"}, "a2 a3 a7 a8 a10"},
		{listOrd{Show: "waiting"}, "a6"},
		{listOrd{Show: "not"}, "a1 a4 a5 a9"},
		{listOrd{Order: "work"}, "a7 a8 a1 a9 a2 a10 a6 a3 a5 a4"},
		{listOrd{Order: "work", Dir: 1}, "a4 a5 a3 a6 a10 a2 a9 a1 a8 a7"},
	} {
		h.m.ordAgents = c.ord
		h.m.syncAgents()
		if got := strings.Join(agentIDs(h), " "); got != c.want {
			t.Errorf("%+v: %s, want %s", c.ord, got, c.want)
		}
		for _, it := range h.m.agents.Items() {
			if a := it.(agentItem); a.lines != "" || a.mark != "" {
				t.Errorf("%+v: row %s has tree lines in a flat list", c.ord, a.a.ThreadID)
			}
		}
	}
	h.m.ordAgents = listOrd{}
	h.m.syncAgents()
	if it := h.m.agents.Items()[0].(agentItem); it.lines == "" {
		t.Error("Tree with Show All did not bring the tree back")
	}
}

func TestOrderMenuKeys(t *testing.T) {
	f := mac()
	f.tree = sampleTree()
	h := newHarness(t, 200, 50, Options{}, f)
	h.press("o")
	h.mustHave("Order and filter chats")
	h.press("j", "enter") // Order by: Last active
	if h.m.ordChats.Order != "recent" {
		t.Errorf("order %q after enter on row 2", h.m.ordChats.Order)
	}
	h.press("tab", "j", "enter") // Direction: Oldest first
	if h.m.ordChats.Dir != 1 {
		t.Errorf("dir %d", h.m.ordChats.Dir)
	}
	h.press("tab", "j", "enter") // Show: Running only
	if h.m.ordChats.Show != "running" {
		t.Errorf("show %q", h.m.ordChats.Show)
	}
	h.press("1", "*", "F", "U", "T") // picker keys do nothing in the menu
	if h.m.overlay != ovPicker || h.m.menu == nil {
		t.Fatal("a picker key closed the menu")
	}
	h.press("esc")
	if h.m.overlay != ovNone {
		t.Error("esc did not close the menu")
	}
	h.press("2", "o")
	if h.m.overlay != ovNone {
		t.Error("o opened a menu in Projects")
	}
	h.press("3", "enter", "esc", "a", "o")
	h.mustHave("Order and filter agents")
	h.press("esc", "ctrl+p")
	h.typeText("order")
	h.mustHave("order.menu")
}

func TestEmptyFilterResult(t *testing.T) {
	f := mac()
	f.tree = sampleTree()
	h := newHarness(t, 80, 24, Options{}, f)
	h.m.ordChats = listOrd{Show: "waiting"}
	h.m.rebuildChats()
	h.mustHave("No chats match Waiting for") // wrapped at SW 32: "me." is on the next line
	h.mustHave("Press o to change Show.")
	golden(t, "chats-empty-filter-80", h.view())

	h2 := newHarness(t, 200, 50, Options{}, f)
	h2.press("enter", "esc", "a")
	h2.m.ordAgents = listOrd{Show: "waiting", Text: "lint"}
	h2.m.agents.SetFilterText("lint")
	h2.m.syncAgents()
	h2.mustHave(`No agents match Waiting for me and "lint".`)
	h2.mustHave("Press esc to clear the text, or o to change Show.")
	golden(t, "agents-empty-filter-200", h2.view())
}

func TestStateRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	h := newHarness(t, 200, 50, Options{StatePath: p}, sixChats())
	h.press("o", "j", "enter", "esc") // Order by: Last active, saved
	h.press("enter", "esc", "a", ">") // pane width, saved
	s, ok := loadState(p)
	if !ok || s.Chats.Order != "recent" || s.Pct != 45 {
		t.Fatalf("after save: %+v ok %v", s, ok)
	}
	h2 := newHarness(t, 200, 50, Options{StatePath: p}, sixChats())
	if h2.m.ordChats.Order != "recent" || h2.m.pct != 45 {
		t.Errorf("restart: order %q pct %d", h2.m.ordChats.Order, h2.m.pct)
	}
	if got := strings.Join(chatIDs(h2), " "); got != "r2 i1 w1 r1 w2 i2" {
		t.Errorf("restart rows %s", got)
	}
}

func TestStateBadFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	for name, c := range map[string]struct {
		body   string
		notice bool
		want   appState
	}{
		"not json":  {"not json", true, appState{Pct: 40, Views: views{Motion: true}}}, // motion is on by default (S4, owner M1)
		"5 KiB":     {`{"agentPanePct": 50, "pad": "` + strings.Repeat("x", 5000) + `"}`, true, appState{Pct: 40, Views: views{Motion: true}}},
		"bad show":  {`{"agentPanePct": 50, "chats": {"order": "title", "dir": 1, "show": "x"}}`, false, appState{Pct: 50, Chats: listOrd{Order: "title", Dir: 1}, Views: views{Motion: true}}},
		"bad order": {`{"agents": {"order": "recent", "dir": 7, "show": "waiting", "text": 3}}`, false, appState{Pct: 40, Agents: listOrd{Show: "waiting"}, Views: views{Motion: true}}},
	} {
		os.WriteFile(p, []byte(c.body), 0o600)
		s, ok := loadState(p)
		if ok == c.notice || !reflect.DeepEqual(s, c.want) {
			t.Errorf("%s: %+v ok %v, want %+v notice %v", name, s, ok, c.want, c.notice)
		}
		h := newHarness(t, 200, 50, Options{StatePath: p}, mac())
		if got := h.has("state.json unreadable, using default order and pane width"); got != c.notice {
			t.Errorf("%s: notice shown %v", name, got)
		}
	}
}
