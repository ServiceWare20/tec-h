package ui

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// frameCase is one golden frame: a harness driven to a state.
type frameCase struct {
	name string
	w, h int
	make func(t *testing.T) *harness
	// edges are the frame columns that must hold frame glyphs on every body row
	edges []int
}

func agentsOpen(f *fakeBE, w, h int, keys ...string) func(t *testing.T) *harness {
	return func(t *testing.T) *harness {
		f.tree = sampleTree()
		hn := newHarness(t, w, h, Options{}, f)
		hn.press("enter", "esc", "a")
		hn.press(keys...)
		return hn
	}
}

func plainHarness(w, h int, keys ...string) func(t *testing.T) *harness {
	return func(t *testing.T) *harness {
		hn := newHarness(t, w, h, Options{}, mac())
		hn.press(keys...)
		return hn
	}
}

// allHarness starts on All machines with mac7 and fed4; fed changes devbox first.
func allHarness(w, h int, fed func(*fakeBE), keys ...string) func(t *testing.T) *harness {
	return func(t *testing.T) *harness {
		f := fed4()
		if fed != nil {
			fed(f)
		}
		hn := newHarness(t, w, h, Options{}, mac7(), f)
		hn.press(keys...)
		return hn
	}
}

// ofHarness is the order-and-filter fixture (sixChats) with keys pressed.
func ofHarness(w, h int, keys ...string) func(t *testing.T) *harness {
	return func(t *testing.T) *harness {
		hn := newHarness(t, w, h, Options{}, sixChats())
		hn.press(keys...)
		return hn
	}
}

func frameCases() []frameCase {
	long := mac()
	long.threads["/Users/x/.t3/scratch"] = []data.Thread{
		{ID: "t1", Title: "A very long chat title that cannot possibly fit in the sidebar of an eighty column terminal", Status: "waiting", Provider: "hermes", Model: "openrouter:deepseek/deepseek-v4-pro", UpdatedAt: t0},
	}
	long.show = func(id string, n int) (data.ThreadState, error) {
		return data.ThreadState{Thread: data.Thread{ID: id, Title: "A very long chat title that cannot possibly fit in the sidebar of an eighty column terminal", Status: "waiting", Provider: "hermes", Model: "openrouter:deepseek/deepseek-v4-pro", Link: "https://x/y"},
			Messages: []data.Message{{Role: "user", Text: "word_that_is_much_longer_than_the_width_of_the_transcript_pane_and_must_be_broken_by_the_wrapper_into_pieces_without_overflowing"}}}, nil
	}
	errP := mac()
	errP.projErr = errors.New("unable to open database file")
	fed := func() (*fakeBE, *fakeBE) {
		return mac(), &fakeBE{mc: data.Machine{Label: "devbox", Remote: true, Reachable: false, Note: "ssh: connect to host devbox port 22: Operation timed out"}}
	}
	q := mac()
	q.show = func(id string, n int) (data.ThreadState, error) {
		return data.ThreadState{Thread: thread("r1"), Messages: []data.Message{{Role: "user", RunID: "r1", Text: "go"}, {Role: "assistant", RunID: "r1", Text: "working on it"}}}, nil
	}
	q.send = func(id, text string) (data.SendResult, error) {
		return data.SendResult{RunID: "r2", Delivery: "queued"}, nil
	}
	failed := mac()
	failed.show = func(id string, n int) (data.ThreadState, error) {
		return data.ThreadState{Thread: data.Thread{ID: id, Title: "Failing run", Status: "failed", Provider: "claudeAgent", Model: "claude-opus-5-5"}, Messages: []data.Message{{Role: "assistant", Text: "it broke"}}}, nil
	}
	many := mac()
	for i := 0; i < 30; i++ {
		many.threads["/Users/x/.t3/scratch"] = append(many.threads["/Users/x/.t3/scratch"], data.Thread{ID: "m", Title: "chat number", Status: "completed", UpdatedAt: t0.Add(-time.Duration(i) * time.Hour)})
	}
	cases := []frameCase{
		{"many-chats-80", 80, 24, func(t *testing.T) *harness { return newHarness(t, 80, 24, Options{}, many) }, []int{0, 31, 32, 79}},
		{"start-80", 80, 24, plainHarness(80, 24), []int{0, 31, 32, 79}},
		{"start-200", 200, 50, plainHarness(200, 50), []int{0, 63, 64, 199}},
		{"chat-200", 200, 50, plainHarness(200, 50, "enter"), []int{0, 63, 64, 199}},
		{"chat-collapsed-80", 80, 24, plainHarness(80, 24, "enter"), []int{0, 79}},
		{"chat-collapsed-60", 60, 24, plainHarness(60, 24, "enter"), []int{0, 59}},
		{"swapped-60", 60, 24, plainHarness(60, 24, "z"), []int{0, 59}},
		{"chats-focus-80", 80, 24, plainHarness(80, 24, "s"), []int{0, 31, 32, 79}},
		{"projects-filter-80", 80, 24, plainHarness(80, 24, "2", "/", "g"), []int{0, 31, 32, 79}},
		{"machine-focus-200", 200, 50, plainHarness(200, 50, "1"), []int{0, 63, 64, 199}},
		{"picker-80", 80, 24, plainHarness(80, 24, "M"), nil},
		{"picker-200", 200, 50, plainHarness(200, 50, "M"), nil},
		{"picker-collapsed-60", 60, 24, plainHarness(60, 24, "M"), nil},
		{"palette-80", 80, 24, plainHarness(80, 24, "ctrl+p"), nil},
		{"palette-filtered-80", 80, 24, plainHarness(80, 24, "ctrl+p", "g", "h", "o"), nil},
		{"palette-none-200", 200, 50, plainHarness(200, 50, "ctrl+p", "z", "z", "z"), nil},
		{"help-80", 80, 24, plainHarness(80, 24, "?"), nil},
		{"help-scrolled-80", 80, 24, plainHarness(80, 24, "?", "pgdown", "pgdown", "j"), nil},
		{"help-200", 200, 50, plainHarness(200, 50, "?"), nil},
		{"agents-split-200", 200, 50, agentsOpen(mac(), 200, 50), []int{0, 63, 64, 199}},
		{"agents-narrow-80", 80, 24, agentsOpen(mac(), 80, 24), []int{0, 79}},
		{"agents-folded-200", 200, 50, agentsOpen(mac(), 200, 50, "j", "h"), []int{0, 63, 64, 199}},
		{"agents-thread-split-200", 200, 50, agentsOpen(mac(), 200, 50, "j", "enter"), []int{0, 63, 64, 199}},
		{"agents-thread-narrow-80", 80, 24, agentsOpen(mac(), 80, 24, "j", "enter"), []int{0, 79}},
		{"agents-wide-120", 120, 40, agentsOpen(mac(), 120, 40), []int{0, 37, 38, 119}},
		{"agents-error-200", 200, 50, func(t *testing.T) *harness {
			f := mac()
			f.treeErr = errors.New("devbox answered: unknown verb agents")
			hn := newHarness(t, 200, 50, Options{}, f)
			hn.press("enter", "esc", "a")
			return hn
		}, []int{0, 63, 64, 199}},
		{"agents-empty-80", 80, 24, func(t *testing.T) *harness {
			hn := newHarness(t, 80, 24, Options{}, mac())
			hn.press("enter", "esc", "a")
			return hn
		}, []int{0, 79}},
		{"long-text-80", 80, 24, func(t *testing.T) *harness {
			hn := newHarness(t, 80, 24, Options{}, long)
			hn.press("enter", "esc")
			return hn
		}, []int{0, 79}},
		{"long-text-expanded-80", 80, 24, func(t *testing.T) *harness {
			hn := newHarness(t, 80, 24, Options{}, long)
			hn.press("enter", "esc")
			return hn
		}, []int{0, 31, 32, 79}},
		{"sqlite-error-80", 80, 24, func(t *testing.T) *harness { return newHarness(t, 80, 24, Options{}, errP) }, []int{0, 31, 32, 79}},
		{"machine-unreachable-200", 200, 50, func(t *testing.T) *harness {
			a, b := fed()
			hn := newHarness(t, 200, 50, Options{}, a, b)
			hn.press("1", "j", "j", "enter") // row 0 is All machines
			return hn
		}, []int{0, 63, 64, 199}},
		{"machine-note-80", 80, 24, func(t *testing.T) *harness {
			a, b := fed()
			b.mc.Reachable, b.mc.Note = true, "T3 link expired"
			hn := newHarness(t, 80, 24, Options{}, a, b)
			hn.press("1", "j", "j")
			return hn
		}, []int{0, 31, 32, 79}},
		{"queued-200", 200, 50, func(t *testing.T) *harness {
			hn := newHarness(t, 200, 50, Options{}, q)
			hn.press("enter")
			hn.typeText("Once it is green, post the dev URL.")
			hn.press("enter")
			return hn
		}, []int{0, 63, 64, 199}},
		{"queued-collapsed-60", 60, 24, func(t *testing.T) *harness {
			hn := newHarness(t, 60, 24, Options{}, q)
			hn.press("enter")
			hn.typeText("Once it is green")
			hn.press("enter")
			return hn
		}, []int{0, 59}},
		{"failed-80", 80, 24, func(t *testing.T) *harness {
			hn := newHarness(t, 80, 24, Options{}, failed)
			hn.press("enter", "esc")
			return hn
		}, []int{0, 79}},
		{"new-chat-80", 80, 24, plainHarness(80, 24, "n"), []int{0, 31, 32, 79}},
		{"box-three-lines-80", 80, 24, func(t *testing.T) *harness {
			hn := newHarness(t, 80, 24, Options{}, mac())
			hn.press("enter")
			hn.typeText("one")
			hn.press("ctrl+j")
			hn.typeText("two")
			hn.press("ctrl+j")
			hn.typeText("three")
			hn.press("ctrl+j")
			hn.typeText("four")
			return hn
		}, []int{0, 79}},
		{"keys-notice-80", 80, 24, func(t *testing.T) *harness {
			o, _ := withKeys("agents.toggle = ctrl+t\nweb.open = ctrl+i\nagent.toggle = A\n")
			return newHarness(t, 80, 24, o, mac())
		}, []int{0, 31, 32, 79}},
		{"keys-help-80", 80, 24, func(t *testing.T) *harness {
			o, _ := withKeys("agents.toggle = ctrl+t\nweb.open = ctrl+i\nagent.toggle = A\n")
			hn := newHarness(t, 80, 24, o, mac())
			hn.press("?")
			return hn
		}, nil},
		{"too-small-40x10", 40, 10, plainHarness(40, 10), nil},
		{"all-start-80", 80, 24, allHarness(80, 24, nil), []int{0, 31, 32, 79}},
		{"all-start-200", 200, 50, allHarness(200, 50, nil), []int{0, 63, 64, 199}},
		{"all-cursor-80", 80, 24, allHarness(80, 24, nil, "1", "j", "j"), []int{0, 31, 32, 79}},
		{"all-filter-200", 200, 50, allHarness(200, 50, nil, "2", "/", "g", "e", "o"), []int{0, 63, 64, 199}},
		{"all-fedchat-200", 200, 50, func(t *testing.T) *harness {
			hn := allHarness(200, 50, nil)(t)
			hn.toDevboxProject()
			hn.press("enter", "esc")
			return hn
		}, []int{0, 63, 64, 199}},
		{"all-unreachable-80", 80, 24, allHarness(80, 24, func(f *fakeBE) {
			f.projErr = errors.New("ssh: connect to host devbox port 22: Operation timed out")
			f.onProjects = func() { f.mc.Reachable, f.mc.Note = false, "ssh: connect to host devbox port 22: Operation timed out" }
		}, "1", "j", "j"), []int{0, 31, 32, 79}},
		{"all-unreachable-200", 200, 50, allHarness(200, 50, func(f *fakeBE) {
			f.projErr = errors.New("ssh: connect to host devbox port 22: Operation timed out")
			f.onProjects = func() { f.mc.Reachable, f.mc.Note = false, "ssh: connect to host devbox port 22: Operation timed out" }
		}), []int{0, 63, 64, 199}},
		{"of-menu-80", 80, 24, ofHarness(80, 24, "o"), []int{0, 31}}, // the menu takes the chat pane
		{"of-menu-200", 200, 50, ofHarness(200, 50, "o", "tab", "j", "enter"), []int{0, 63}},
		{"of-last-80", 80, 24, ofHarness(80, 24, "o", "tab", "j", "enter", "esc"), []int{0, 31, 32, 79}},
		{"of-running-200", 200, 50, ofHarness(200, 50, "o", "tab", "tab", "j", "enter", "esc"), []int{0, 63, 64, 199}},
		{"of-text-80", 80, 24, ofHarness(80, 24, "/", "t", "w", "o"), []int{0, 31, 32, 79}},
		{"of-text-show-200", 200, 50, ofHarness(200, 50, "o", "tab", "tab", "j", "j", "j", "enter", "esc", "/", "o", "n", "e", "enter"), []int{0, 63, 64, 199}},
		{"of-ag-menu-200", 200, 50, agentsOpen(mac(), 200, 50, "o", "j", "j", "j", "enter"), []int{0, 63, 199}}, // the menu covers the transcript; the tree stays
		{"of-ag-menu-80", 80, 24, agentsOpen(mac(), 80, 24, "o"), nil},
		{"of-ag-work-200", 200, 50, agentsOpen(mac(), 200, 50, "o", "j", "j", "j", "enter", "esc"), []int{0, 63, 64, 199}},
		{"of-ag-running-80", 80, 24, agentsOpen(mac(), 80, 24, "o", "tab", "j", "enter", "esc"), []int{0, 79}},
		{"of-ag-text-200", 200, 50, agentsOpen(mac(), 200, 50, "/", "d", "e", "s", "i", "g", "n"), []int{0, 63, 64, 199}},
		{"state-notice-80", 80, 24, func(t *testing.T) *harness {
			p := t.TempDir() + "/state.json"
			os.WriteFile(p, []byte("not json"), 0o600)
			return newHarness(t, 80, 24, Options{StatePath: p}, mac())
		}, []int{0, 31, 32, 79}},
		{"all-loading-80", 80, 24, allHarness(80, 24, func(f *fakeBE) { f.gate = make(chan struct{}) }), []int{0, 31, 32, 79}},
	}
	// the model picker states of DESIGN.md 7.12 (plan 1.1.f), each at 80 x 24 and 200 x 50
	type mpState struct {
		name   string
		fed    func(*fakeBE) // nil: a Mac project
		setup  func(mac, fed *fakeBE)
		keys   []string
		pickUp bool // the picker has closed: the panels show
	}
	noOpts := func(f *fakeBE) { f.cat = fedCat(false) }
	for _, s := range []mpState{
		{name: "mp-fav", keys: []string{"M"}},
		{name: "mp-reason", keys: []string{"M", "tab", "j", "F", "U"}},
		{name: "mp-codex", keys: []string{"M", "shift+tab", "j", "tab"}},
		{name: "mp-noreason", keys: []string{"M", "shift+tab", "j", "j", "tab", "j", "j", "j"}},
		{name: "mp-search", keys: []string{"M", "/", "s", "o", "n"}},
		{name: "mp-nomatch", keys: []string{"M", "/", "z", "z", "z"}},
		{name: "mp-star", keys: []string{"M", "shift+tab", "j", "j", "tab", "j", "j", "*"}},
		{name: "mp-starfail", setup: func(m, _ *fakeBE) { m.starErr = errors.New("settings.json kept changing; try again") }, keys: []string{"M", "shift+tab", "j", "j", "tab", "j", "j", "*"}},
		{name: "mp-loading", fed: func(f *fakeBE) { f.cat = fedCat(false); f.catGate = make(chan struct{}) }, keys: []string{"M"}},
		{name: "mp-fed", fed: noOpts, keys: []string{"M"}},
		{name: "mp-confirm", fed: noOpts, keys: []string{"M", "T"}},
		{name: "mp-updated", fed: noOpts, keys: []string{"M", "T", "T"}, pickUp: true},
		{name: "mp-older", fed: func(f *fakeBE) { f.catErr = errors.New("devbox answered: unknown verb catalog") }, keys: []string{"M"}},
		{name: "mp-same", fed: func(f *fakeBE) {
			f.cat = fedCat(false)
			second := f.cat.Providers[1]
			second.ID = "claudeAgent_2"
			f.cat.Providers = append(f.cat.Providers, second)
		}, keys: []string{"M", "shift+tab"}},
		{name: "mp-newchat", keys: []string{"M", "tab", "j", "F", "U", "enter", "n"}, pickUp: true},
	} {
		for _, sz := range [][2]int{{80, 24}, {200, 50}} {
			edges := []int(nil)
			if s.pickUp {
				edges = map[int][]int{80: {0, 31, 32, 79}, 200: {0, 63, 64, 199}}[sz[0]]
			}
			cases = append(cases, frameCase{fmt.Sprintf("%s-%d", s.name, sz[0]), sz[0], sz[1], func(t *testing.T) *harness {
				mc, fd := catMac(), fed4()
				if s.fed != nil {
					s.fed(fd)
				}
				if s.setup != nil {
					s.setup(mc, fd)
				}
				hn := newHarness(t, sz[0], sz[1], Options{}, mc, fd)
				if s.fed != nil {
					hn.toDevboxProject()
				}
				hn.press(s.keys...)
				return hn
			}, edges})
		}
	}
	// Guard golden frames (plan R1.S2 check 2.i).
	guardMake := func(w, h int, opts Options, fn func(t *testing.T) (*harness, []string)) func(t *testing.T) *harness {
		return func(t *testing.T) *harness {
			clearAgentEnv(t)
			hn, ks := fn(t)
			hn.press(ks...)
			return hn
		}
	}
	cases = append(cases,
		frameCase{"guard-row-alarm-80", 80, 24, guardMake(80, 24, Options{}, func(t *testing.T) (*harness, []string) {
			_, gb := sampleGuardMac(t)
			return guardHarness(t, 80, 24, Options{}, gb), []string{"enter", "esc"}
		}), []int{0, 31, 32, 79}},
		frameCase{"guard-row-alarm-200", 200, 50, guardMake(200, 50, Options{}, func(t *testing.T) (*harness, []string) {
			_, gb := sampleGuardMac(t)
			return guardHarness(t, 200, 50, Options{}, gb), []string{"enter", "esc"}
		}), []int{0, 63, 64, 199}},
		frameCase{"guard-live-200", 200, 50, guardMake(200, 50, Options{}, func(t *testing.T) (*harness, []string) {
			_, gb := sampleGuardMac(t)
			return guardHarness(t, 200, 50, Options{StatePath: viewsState(t, `"live": true`)}, gb), []string{"enter", "esc"}
		}), []int{0, 63, 64, 199}},
		frameCase{"guard-stop-confirm-200", 200, 50, guardMake(200, 50, Options{}, func(t *testing.T) (*harness, []string) {
			_, gb := sampleGuardMac(t)
			return guardHarness(t, 200, 50, Options{}, gb), []string{"enter", "esc", "K"}
		}), nil},
		frameCase{"guard-stop-confirm-wrapper-80", 80, 24, guardMake(80, 24, Options{}, func(t *testing.T) (*harness, []string) {
			_, gb := sampleGuardMac(t)
			gb.loads[0].Wrapper = sampleWrapper()
			return guardHarness(t, 80, 24, Options{}, gb), []string{"enter", "esc", "K"}
		}), nil},
		frameCase{"guard-stop-confirm-wrapper-200", 200, 50, guardMake(200, 50, Options{}, func(t *testing.T) (*harness, []string) {
			_, gb := sampleGuardMac(t)
			gb.loads[0].Wrapper = sampleWrapper()
			return guardHarness(t, 200, 50, Options{}, gb), []string{"enter", "esc", "K"}
		}), nil},
		frameCase{"guard-stop-remote-200", 200, 50, guardMake(200, 50, Options{}, func(t *testing.T) (*harness, []string) {
			_, gb := sampleGuardMac(t)
			fedFB := fed4()
			fedFB.threads["/home/x/.t3/scratch"][0].Status = "running"
			fedG := &fakeGuardBE{
				fakeAgentBE: fakeAgentBE{fedFB},
				loads: []data.ChatLoad{{
					ThreadID: "ft1",
					AgentPID: 40001,
					MemBytes: 23 << 30,
					CPU:      310,
					Top:      data.Proc{PID: 40002, Cmd: "podman", MemBytes: 22 << 30, Start: t0.Add(-2 * time.Minute)},
					Over:     true,
				}},
			}
			hn := guardHarness(t, 200, 50, Options{}, gb, fedG)
			hn.toDevboxProject()
			return hn, []string{"K"}
		}), []int{0, 63, 64, 199}},
		frameCase{"guard-refused-200", 200, 50, guardMake(200, 50, Options{}, func(t *testing.T) (*harness, []string) {
			_, gb := sampleGuardMac(t)
			gb.stopFn = func(req data.StopRequest) data.StopResult {
				return data.StopResult{
					Refused:      true,
					RefuseKind:   "t3_helper",
					RefuseDetail: "T3 Code (Beta) Helper (Renderer)",
					StatusMsg:    data.StopRefusedMsg,
				}
			}
			return guardHarness(t, 200, 50, Options{}, gb), []string{"enter", "esc", "K", "enter"}
		}), nil},
	)
	return cases
}

func TestGoldenFramesHoldTheGridRule(t *testing.T) {
	for _, c := range frameCases() {
		t.Run(c.name, func(t *testing.T) {
			h := c.make(t)
			v := h.view()
			assertGrid(t, c.name, v, c.w, c.h, c.edges...)
			if bad := foreignGlyphs(v, ""); len(bad) > 0 {
				t.Errorf("glyphs outside DESIGN.md section 5: %q", string(bad))
			}
			if strings.ContainsAny(v, "\x1b") {
				t.Error("escape byte in a frame")
			}
			golden(t, c.name, v)
		})
	}
}

var _ = time.Second
