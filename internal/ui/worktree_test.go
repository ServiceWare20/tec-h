package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ServiceWare20/tec-h/internal/data"
	"github.com/ServiceWare20/tec-h/internal/keys"
	"github.com/ServiceWare20/tec-h/internal/worktree"
)

// wtBE is a machine that starts chats in worktrees and removes them (data.WorktreeStarter, data.WorktreeRemover).
type wtBE struct {
	fakeMacBE
	mu       *sync.Mutex
	startErr error
	branches *[]string // the branch of each StartInWorktree call
	removes  *[]string // "path force=<bool>" per RemoveWorktree call
	rmErr    func(force bool) ([]string, error)
}

func (b wtBE) StartInWorktree(ctx context.Context, path, text string, m data.ModelChoice, opts []data.ModelOption, branch string) (data.StartResult, error) {
	b.mu.Lock()
	*b.branches = append(*b.branches, branch)
	b.mu.Unlock()
	if b.startErr != nil {
		return data.StartResult{}, b.startErr
	}
	return b.fakeBE.Start(ctx, path, text, m, opts)
}

func (b wtBE) RemoveWorktree(ctx context.Context, path string, force bool) ([]string, error) {
	b.mu.Lock()
	*b.removes = append(*b.removes, fmt.Sprintf("%s force=%v", path, force))
	b.mu.Unlock()
	if b.rmErr == nil {
		return nil, nil
	}
	return b.rmErr(force)
}

// rmCalls is the RemoveWorktree call log, read under the lock (a removal may still run in its goroutine).
func (b *wtBE) rmCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), *b.removes...)
}

// wtHarness runs the Mac fixture as a wtBE, with the worktree root under the fixture home.
func wtHarness(t *testing.T, w, h int, f *fakeBE, set func(*wtBE)) (*harness, *wtBE) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", "/Users/x/.local/share")
	be := &wtBE{fakeMacBE: fakeMacBE{fakeAgentBE{f}}, mu: &sync.Mutex{}, branches: &[]string{}, removes: &[]string{}}
	if set != nil {
		set(be)
	}
	hn := newHarness(t, w, h, Options{Machines: []data.Backend{be}})
	return hn, be
}

const wtPath = "/Users/x/.local/share/tec-h/worktrees/GAMMA-1a2b3c/feat-login"

// wtThreads puts a chat running in a worktree first in GAMMA's list.
func wtThreads(f *fakeBE, branch, path string) {
	p := "/Users/x/Work/GitHub_Repo/GAMMA"
	f.threads[p] = append([]data.Thread{{ID: "w1", Title: "Login form", Status: "completed", Provider: "claudeAgent", Model: "claude-opus-5-5",
		UpdatedAt: t0, Branch: branch, Worktree: path}}, f.threads[p]...)
	f.show = func(id string, n int) (data.ThreadState, error) {
		return data.ThreadState{Thread: data.Thread{ID: id, Title: "Login form", Status: "completed", Provider: "claudeAgent", Model: "claude-opus-5-5"},
			Messages: []data.Message{{ID: "m1", Role: "user", Text: "add a login form", At: t0}}}, nil
	}
}

// liveWorktree is an existing folder named feat-login.
func liveWorktree(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "feat-login")
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// openGamma loads GAMMA (the second project) and focuses its chats.
func openGamma(hn *harness) { hn.press("2", "j", "enter") }

// openChat opens the chat with id from the Chats panel.
func openChat(hn *harness, id string) {
	hn.t.Helper()
	hn.press("3")
	for _, k := range []string{"k", "k", "j", "j"} {
		if it, ok := hn.m.chats.SelectedItem().(chatItem); ok && it.t.ID == id {
			hn.press("enter")
			return
		}
		hn.press(k)
	}
	hn.t.Fatalf("no chat %s", id)
}

func TestWorktreeNewOpensBranchLine(t *testing.T) {
	hn, _ := wtHarness(t, 120, 40, mac(), nil)
	openGamma(hn)
	hn.press("B")
	c := hn.m.chat
	if c == nil || !c.newChat || c.wt == nil || !c.wt.focus {
		t.Fatalf("B: want a new worktree chat with the branch line focused, got %+v", c)
	}
	if sc := hn.m.scope(); sc.String() != "typing/branch" {
		t.Fatalf("scope %s", sc)
	}
	if b := c.wt.in.Value(); !strings.HasPrefix(b, "tec-h/") || len(b) != len("tec-h/")+6 {
		t.Fatalf("prefilled branch %q", b)
	}
	hn.mustHave("branch  tec-h/")
	hn.mustHave("folder  chosen by T3, under ~/.t3/worktrees")
	hn.mustHave("Keep this name or type your own")
	hn.press("enter")
	if hn.m.focus != pBox || c.wt.focus {
		t.Fatal("enter on the branch line moves to the box")
	}
	if s := strings.Join(hn.m.wtNewLines(300), "\n"); !strings.Contains(s, "It starts a chat on the new branch tec-h/") {
		t.Fatalf("box-focused help:\n%s", s)
	}
	hn.press("shift+tab")
	if !c.wt.focus {
		t.Fatal("shift+tab in the box goes back to the branch line")
	}
}

func TestWorktreeOwnFolderText(t *testing.T) {
	f := mac()
	f.mc.Backend = data.BackendOwn
	hn, _ := wtHarness(t, 80, 24, f, nil)
	if got := hn.m.wtFolderText(hn.m.machines[0], 200); got != "made by tec-h, under ~/.local/share/tec-h/worktrees" {
		t.Fatalf("own folder text %q", got) // from worktree.Root(), so XDG_DATA_HOME moves it
	}
	if got := hn.m.wtFolderText(hn.m.machines[0], 60); !strings.HasSuffix(got, "/worktrees") || rlen(got) > 60 {
		t.Fatalf("cut at 60 keeps worktrees: %q", got)
	}
	f.mc.Remote, f.mc.Label = true, "devbox"
	if got := hn.m.wtFolderText(hn.m.machines[0], 200); got != "made by tec-h on devbox" {
		t.Fatalf("remote own folder text %q", got)
	}
}

func TestWorktreeStartSendsBranch(t *testing.T) {
	hn, be := wtHarness(t, 120, 40, mac(), nil)
	openGamma(hn)
	hn.press("B", "ctrl+u")
	hn.typeText("feat/login")
	hn.press("enter")
	hn.typeText("add a login form")
	hn.press("enter")
	if got := *be.branches; len(got) != 1 || got[0] != "feat/login" {
		t.Fatalf("StartInWorktree branches %v", got)
	}
	if hn.m.chat.newChat || hn.m.chat.wt != nil {
		t.Fatal("a started chat is no longer new")
	}
}

func TestWorktreeEmptyBranchRefused(t *testing.T) {
	hn, be := wtHarness(t, 120, 40, mac(), nil)
	openGamma(hn)
	hn.press("B", "ctrl+u", "enter")
	hn.typeText("hello")
	hn.press("enter")
	if len(*be.branches) != 0 {
		t.Fatal("an empty branch must never reach the backend (own start would use the main checkout)")
	}
	hn.mustHave(`"" is not a valid branch name.`)
	if !hn.m.chat.wt.focus {
		t.Fatal("an invalid name puts focus on the branch line")
	}
}

func TestWorktreeRefusalFocus(t *testing.T) {
	for _, tc := range []struct {
		err, next string
		branch    bool
	}{
		{"branch feat/x already exists", "Type another name, then press enter.", true},
		{"folder feat-x already exists", "Type another name, then press enter.", true},
		{`"a b" is not a valid branch name.`, `Branch names can't have spaces, ".." or a leading "-".`, true},
		{"this machine's t3 cannot start a chat in a worktree", "Update T3 on this Mac, or press esc, then n for a chat in the main checkout.", false},
		{"Not a git repository.", "GAMMA is not kept in git, so it has no branches. Press esc, then n for a normal chat.", false},
	} {
		t.Run(tc.err, func(t *testing.T) {
			hn, _ := wtHarness(t, 120, 40, mac(), func(b *wtBE) { b.startErr = errors.New(tc.err) })
			openGamma(hn)
			hn.press("B", "enter")
			hn.typeText("hello")
			hn.press("enter")
			hn.mustHave(tc.err)
			if s := strings.Join(hn.m.wtNewLines(200), "\n"); !strings.Contains(s, tc.next) {
				t.Fatalf("next step %q missing:\n%s", tc.next, s)
			}
			if hn.m.chat.wt.focus != tc.branch {
				t.Fatalf("branch line focus %v, want %v", hn.m.chat.wt.focus, tc.branch)
			}
			if hn.m.box.Value() != "hello" {
				t.Fatalf("the message goes back into the box, got %q", hn.m.box.Value())
			}
		})
	}
}

func TestWorktreeNotRepoKnownBefore(t *testing.T) {
	f := mac()
	f.gs.log = data.GitLog{NotRepo: true}
	hn, _ := wtHarness(t, 120, 40, f, nil)
	openGamma(hn)
	hn.press("@", "B")
	if hn.m.chat != nil && hn.m.chat.newChat {
		t.Fatal("a project known not to be in git opens no new chat")
	}
	hn.mustHave("GAMMA is not a git repository.")
}

func TestHeaderWorktreeTag(t *testing.T) {
	f := mac()
	wtThreads(f, "feat/login", liveWorktree(t))
	hn, _ := wtHarness(t, 120, 40, f, nil)
	openGamma(hn)
	openChat(hn, "w1")
	hn.mustHave("feat/login · feat-login")
	// a chat in the main checkout shows nothing
	hn2, _ := wtHarness(t, 120, 40, mac(), nil)
	openGamma(hn2)
	openChat(hn2, "g1")
	if strings.Contains(hn2.m.headerLine(100), "·  ") || strings.Contains(hn2.view(), "worktree") {
		t.Fatalf("main-checkout chat shows a worktree tag:\n%s", hn2.view())
	}
}

func TestHeaderWorktreeRemoved(t *testing.T) {
	f := mac()
	wtThreads(f, "feat/login", wtPath) // wtPath does not exist on this machine
	hn, _ := wtHarness(t, 120, 40, f, nil)
	openGamma(hn)
	openChat(hn, "w1")
	hn.mustHave("feat/login · worktree removed")
}

// The "worktree removed" stat is for this machine's folders only, and runs once per folder, never per poll.
func TestHeaderWorktreeStatRules(t *testing.T) {
	t.Run("remote chat never stats here", func(t *testing.T) {
		f := mac()
		f.mc.Remote, f.mc.Label = true, "devbox"
		wtThreads(f, "feat/login", wtPath) // missing on this Mac
		hn, _ := wtHarness(t, 120, 40, f, nil)
		openGamma(hn)
		openChat(hn, "w1")
		hn.mustHave("feat/login · feat-login")
		hn.mustNot("worktree removed")
	})
	t.Run("once per folder", func(t *testing.T) {
		f := mac()
		p := liveWorktree(t)
		wtThreads(f, "feat/login", p)
		hn, _ := wtHarness(t, 120, 40, f, nil)
		openGamma(hn)
		openChat(hn, "w1")
		hn.mustHave("feat/login · feat-login")
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		n := f.count("show")
		hn.press("esc", "r")
		if f.count("show") <= n {
			t.Fatal("refresh did not show the chat again")
		}
		hn.mustHave("feat/login · feat-login") // the folder is checked when the chat loads, not on every poll
		hn.mustNot("worktree removed")
	})
}

func TestRemoveWhileRemovingOpensNoBox(t *testing.T) {
	gate := make(chan struct{})
	hn, be := branchesHarness(t, 120, 40, func(b *wtBE) {
		b.rmErr = func(bool) ([]string, error) { <-gate; return nil, nil }
	})
	hn.selectBranch("feat/login")
	hn.press("D", "enter", "esc") // removing, box hidden
	hn.press("D")
	if hn.m.overlay != ovNone || len(be.rmCalls()) != 1 {
		t.Fatalf("a second D while removing: overlay %v, calls %v", hn.m.overlay, be.rmCalls())
	}
	hn.mustHave("Still removing the worktree feat-login.")
	close(gate)
	hn.settle()
	hn.mustHave("Removed worktree feat-login. Branch feat/login kept.")
}

func TestRemoveHiddenDirtyUnderOtherOverlay(t *testing.T) {
	gate := make(chan struct{})
	hn, _ := branchesHarness(t, 120, 40, func(b *wtBE) {
		b.rmErr = func(bool) ([]string, error) { <-gate; return []string{"a.go", "b.go"}, worktree.ErrDirty }
	})
	hn.selectBranch("feat/login")
	hn.press("D", "enter", "esc", "?") // hidden, then Help open
	close(gate)
	hn.settle()
	if hn.m.statusMsg != "Worktree feat-login has 2 uncommitted or untracked files. Press D again to choose." {
		t.Fatalf("flash %q", hn.m.statusMsg)
	}
	gate1 := make(chan struct{})
	hn1, _ := branchesHarness(t, 120, 40, func(b *wtBE) {
		b.rmErr = func(bool) ([]string, error) { <-gate1; return []string{"a.go"}, worktree.ErrDirty }
	})
	hn1.selectBranch("feat/login")
	hn1.press("D", "enter", "esc", "?")
	close(gate1)
	hn1.settle()
	if hn1.m.statusMsg != "Worktree feat-login has 1 uncommitted or untracked file. Press D again to choose." {
		t.Fatalf("one file: flash %q", hn1.m.statusMsg)
	}
}

// After "Still removing…", a removal that ends dirty reopens the second confirm and clears that flash.
func TestRemoveStillRemovingFlashClears(t *testing.T) {
	gate := make(chan struct{})
	hn, _ := branchesHarness(t, 120, 40, func(b *wtBE) {
		b.rmErr = func(bool) ([]string, error) { <-gate; return []string{"a.go"}, worktree.ErrDirty }
	})
	hn.selectBranch("feat/login")
	hn.press("D", "enter", "esc", "D")
	hn.mustHave("Still removing the worktree")
	close(gate)
	hn.settle()
	if hn.m.overlay != ovWorktree {
		t.Fatal("the second confirm reopens")
	}
	hn.mustNot("Still removing")
}

func TestRemoveHiddenOutcomes(t *testing.T) {
	t.Run("failed: status bar says so", func(t *testing.T) {
		gate := make(chan struct{})
		hn, _ := branchesHarness(t, 120, 40, func(b *wtBE) {
			b.rmErr = func(bool) ([]string, error) { <-gate; return nil, errors.New("Worktree is locked.") }
		})
		hn.selectBranch("feat/login")
		hn.press("D", "enter", "esc")
		close(gate)
		hn.settle()
		if hn.m.statusMsg != "Couldn't remove the worktree: Worktree is locked." || !hn.m.statusErr || hn.m.overlay != ovNone {
			t.Fatalf("flash %q err %v overlay %v", hn.m.statusMsg, hn.m.statusErr, hn.m.overlay)
		}
	})
	t.Run("dirty: the second confirm comes back", func(t *testing.T) {
		gate := make(chan struct{})
		hn, be := branchesHarness(t, 120, 40, func(b *wtBE) {
			b.rmErr = func(force bool) ([]string, error) {
				if force {
					return nil, nil
				}
				<-gate
				return []string{"a.go"}, worktree.ErrDirty
			}
		})
		hn.selectBranch("feat/login")
		hn.press("D", "enter", "esc")
		close(gate)
		hn.settle()
		if hn.m.overlay != ovWorktree || hn.m.wt.box.st != wbDirty || hn.m.wt.box.cur != 1 {
			t.Fatal("a hidden removal that ends dirty reopens on the second confirm, Cancel first")
		}
		hn.mustHave("1 file will be lost.")
		hn.press("k", "enter")
		if got := be.rmCalls(); len(got) != 2 || !strings.HasSuffix(got[1], "force=true") {
			t.Fatalf("calls %v", got)
		}
	})
}

// TestWorktreeKeysNoClash: no other action or reserved key holds a new row's default key where that row works.
func TestWorktreeKeysNoClash(t *testing.T) {
	specs := Specs(Actions())
	defaults := keys.Bindings{}
	for _, s := range specs {
		defaults[s.ID] = s.Default
	}
	for _, a := range Actions() {
		switch a.ID {
		case "worktree.new", "worktree.remove", "branch.next", "box.leave":
			for _, k := range a.Default {
				if who, sc, _, ok := keys.Clash(defaults, specs, Reserved(), a.ID, k); ok {
					t.Errorf("%s: %q is also %s in %s", a.ID, k, who, sc)
				}
			}
		}
	}
}

// branchesHarness opens Git › Branches on GAMMA; feat/login has a linked worktree (missing when gone).
// The harness home is a temp folder holding the worktree, so the frames show it as ~/... on every run.
func branchesHarness(t *testing.T, w, h int, set func(*wtBE)) (*harness, *wtBE) {
	return branchesHarnessGone(t, w, h, false, set)
}

func branchesHarnessGone(t *testing.T, w, h int, gone bool, set func(*wtBE)) (*harness, *wtBE) {
	t.Helper()
	home := t.TempDir()
	wt := filepath.Join(home, ".local/share/tec-h/worktrees/GAMMA-1a2b3c/feat-login")
	if !gone {
		if err := os.MkdirAll(wt, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f := mac()
	f.gs.log = data.GitLog{Head: "aaaa", Commits: []data.Commit{
		{Hash: "bbbb", Parents: []string{"aaaa"}, Author: "Example", When: t0, Refs: []string{"feat/login"}, Subject: "Login form"},
		{Hash: "aaaa", Author: "Example", When: t0, Refs: []string{"HEAD -> main"}, Subject: "Base"},
	}, Branches: []data.Branch{
		{Name: "main", Head: true, Worktree: "/Users/x/Work/GitHub_Repo/GAMMA", Hash: "aaaa", Subject: "Base", When: t0},
		{Name: "feat/login", Worktree: wt, Hash: "bbbb", Subject: "Login form", When: t0},
		{Name: "old", Hash: "cccc", Subject: "Old work", When: t0},
	}}
	t.Setenv("XDG_DATA_HOME", "/Users/x/.local/share")
	be := &wtBE{fakeMacBE: fakeMacBE{fakeAgentBE{f}}, mu: &sync.Mutex{}, branches: &[]string{}, removes: &[]string{}}
	if set != nil {
		set(be)
	}
	hn := newHarness(t, w, h, Options{Machines: []data.Backend{be}, Home: home})
	openGamma(hn)
	hn.press("@", "}")
	return hn, be
}

// wtNewAt opens a new worktree chat on GAMMA with a fixed branch name (NewBranch is random).
func wtNewAt(t *testing.T, w, h int, set func(*wtBE), keys ...string) *harness {
	hn, _ := wtHarness(t, w, h, mac(), set)
	openGamma(hn)
	hn.press("B")
	hn.m.chat.wt.in.SetValue("tec-h/3f9a1c")
	hn.press(keys...)
	return hn
}

func wtStartErr(msg string) func(*wtBE) {
	return func(b *wtBE) { b.startErr = errors.New(msg) }
}

func wtRmErr(msg string) func(*wtBE) {
	return func(b *wtBE) { b.rmErr = func(bool) ([]string, error) { return nil, errors.New(msg) } }
}

func wtChat(t *testing.T, w, h int, branch, path string) *harness {
	f := mac()
	wtThreads(f, branch, path)
	hn, _ := wtHarness(t, w, h, f, nil)
	openGamma(hn)
	openChat(hn, "w1")
	return hn
}

func wtBranches(t *testing.T, w, h int, gone bool, set func(*wtBE), keys ...string) *harness {
	hn, _ := branchesHarnessGone(t, w, h, gone, set)
	hn.selectBranch("feat/login")
	hn.press(keys...)
	return hn
}

func TestWorktreeGoldens(t *testing.T) {
	dirty := func(b *wtBE) {
		b.rmErr = func(force bool) ([]string, error) {
			return []string{"src/login.go", "src/login_test.go", "web/form.tsx", "web/form.css", "notes.md", "tmp/a", "tmp/b"}, worktree.ErrDirty
		}
	}
	type fr struct {
		name string
		make func(t *testing.T, w, h int) *harness
	}
	frames := []fr{
		{"new", func(t *testing.T, w, h int) *harness { return wtNewAt(t, w, h, nil) }},
		{"new-box", func(t *testing.T, w, h int) *harness { return wtNewAt(t, w, h, nil, "enter") }},
		{"exists", func(t *testing.T, w, h int) *harness {
			return wtNewAt(t, w, h, wtStartErr("branch tec-h/3f9a1c already exists"), "enter", "h", "i", "enter")
		}},
		{"invalid", func(t *testing.T, w, h int) *harness {
			hn := wtNewAt(t, w, h, wtStartErr(`"has space" is not a valid branch name.`))
			hn.m.chat.wt.in.SetValue("has space") // the refused name stays on the branch line
			hn.press("enter", "h", "i", "enter")
			return hn
		}},
		{"t3-old", func(t *testing.T, w, h int) *harness {
			return wtNewAt(t, w, h, wtStartErr("this machine's t3 cannot start a chat in a worktree"), "enter", "h", "i", "enter")
		}},
		{"notgit-start", func(t *testing.T, w, h int) *harness {
			return wtNewAt(t, w, h, wtStartErr("Not a git repository."), "enter", "h", "i", "enter")
		}},
		{"notgit", func(t *testing.T, w, h int) *harness {
			f := mac()
			f.gs.log = data.GitLog{NotRepo: true}
			hn, _ := wtHarness(t, w, h, f, nil)
			openGamma(hn)
			hn.press("@", "B")
			return hn
		}},
		{"header", func(t *testing.T, w, h int) *harness { return wtChat(t, w, h, "feat/login", liveWorktree(t)) }},
		{"header-long", func(t *testing.T, w, h int) *harness {
			return wtChat(t, w, h, "feature/a-much-longer-branch-name-for-the-login-form", liveWorktree(t))
		}},
		{"removed", func(t *testing.T, w, h int) *harness { return wtChat(t, w, h, "feat/login", wtPath) }},
		{"branches", func(t *testing.T, w, h int) *harness { return wtBranches(t, w, h, false, nil) }},
		{"confirm", func(t *testing.T, w, h int) *harness { return wtBranches(t, w, h, false, nil, "D") }},
		{"dirty", func(t *testing.T, w, h int) *harness { return wtBranches(t, w, h, false, dirty, "D", "enter") }},
		{"removing", func(t *testing.T, w, h int) *harness {
			gate := make(chan struct{})
			t.Cleanup(func() { close(gate) })
			return wtBranches(t, w, h, false, func(b *wtBE) {
				b.rmErr = func(bool) ([]string, error) { <-gate; return nil, nil }
			}, "D", "enter")
		}},
		{"kept", func(t *testing.T, w, h int) *harness {
			return wtBranches(t, w, h, false, func(b *wtBE) {
				b.rmErr = func(bool) ([]string, error) { // git no longer lists the worktree: the row stays, its cell empties
					b.fakeBE.mu.Lock()
					b.fakeBE.gs.log.Branches[1].Worktree = ""
					b.fakeBE.mu.Unlock()
					return nil, nil
				}
			}, "D", "enter")
		}},
		{"new-own", func(t *testing.T, w, h int) *harness {
			f := mac()
			f.mc.Backend = data.BackendOwn
			hn, _ := wtHarness(t, w, h, f, nil)
			openGamma(hn)
			hn.press("B")
			hn.m.chat.wt.in.SetValue("tec-h/3f9a1c")
			return hn
		}},
		{"locked", func(t *testing.T, w, h int) *harness {
			return wtBranches(t, w, h, false, wtRmErr("Worktree is locked: a build is using it"), "D", "enter")
		}},
		{"locked-noreason", func(t *testing.T, w, h int) *harness {
			return wtBranches(t, w, h, false, wtRmErr("Worktree is locked."), "D", "enter")
		}},
		{"gone", func(t *testing.T, w, h int) *harness { return wtBranches(t, w, h, true, nil, "D") }},
		{"gone-t3", func(t *testing.T, w, h int) *harness {
			const t3wt = "/Users/x/.t3/worktrees/GAMMA/t3-08b2d921-a7eec3e33fbb7791" // a T3 folder, missing here
			return wtBranches(t, w, h, true, func(b *wtBE) {
				b.fakeBE.gs.log.Branches[1].Worktree = t3wt
				wtRmErr("worktree folder " + t3wt + " is gone and its repository is unknown")(b)
			}, "D", "enter")
		}},
		{"running", func(t *testing.T, w, h int) *harness {
			return wtBranches(t, w, h, false, wtRmErr(wtRunning), "D", "enter")
		}},
		{"error", func(t *testing.T, w, h int) *harness {
			return wtBranches(t, w, h, false, wtRmErr("git worktree: error: failed to delete '/Users/x/.local/share/tec-h/worktrees/GAMMA-1a2b3c/feat-login/node_modules/.cache/build/index.pack': Permission denied"), "D", "enter")
		}},
	}
	for _, f := range frames {
		for _, sz := range [][2]int{{80, 24}, {120, 40}} {
			name := fmt.Sprintf("worktree-%s-%d", f.name, sz[0])
			t.Run(name, func(t *testing.T) {
				v := f.make(t, sz[0], sz[1]).view()
				assertGrid(t, name, v, sz[0], sz[1])
				if bad := foreignGlyphs(v, ""); len(bad) > 0 {
					t.Errorf("glyphs outside DESIGN.md section 5: %q", string(bad))
				}
				golden(t, name, v)
			})
		}
	}
	t.Run("worktree-branches-wide-120", func(t *testing.T) {
		v := wtBranches(t, 120, 40, false, nil, "z").view()
		assertGrid(t, "worktree-branches-wide-120", v, 120, 40)
		golden(t, "worktree-branches-wide-120", v)
	})
}

func (h *harness) selectBranch(name string) {
	h.t.Helper()
	for range 10 {
		if b, ok := h.m.selBranch(); ok && b.Name == name {
			return
		}
		h.press("j")
	}
	h.t.Fatalf("no branch %s", name)
}

func TestRemoveFlowDirtyNeedsSecondConfirm(t *testing.T) {
	hn, be := branchesHarness(t, 120, 40, func(b *wtBE) {
		b.rmErr = func(force bool) ([]string, error) {
			if force {
				return nil, nil
			}
			return []string{"a.go", "b.go", "c.go", "d.go", "e.go", "f.go", "g.go"}, worktree.ErrDirty
		}
	})
	hn.selectBranch("feat/login")
	hn.mustHave("D remove")
	hn.press("D")
	hn.mustHave("Removes this folder from disk.")
	hn.press("enter")
	if got := be.rmCalls(); len(got) != 1 || !strings.HasSuffix(got[0], "force=false") {
		t.Fatalf("first call %v", got)
	}
	hn.mustHave("7 files will be lost.")
	hn.mustHave("and 2 more")
	if hn.m.wt.box.cur != 1 {
		t.Fatal("the second confirm starts on Cancel")
	}
	hn.press("enter") // Cancel
	if len(be.rmCalls()) != 1 || hn.m.overlay != ovNone {
		t.Fatalf("Cancel: no force call, box closed; calls %v", be.rmCalls())
	}
	hn.press("D", "enter", "k", "enter")
	if got := be.rmCalls(); len(got) != 3 || !strings.HasSuffix(got[2], "force=true") {
		t.Fatalf("force only after the second confirm: %v", got)
	}
	hn.mustHave("Removed worktree ")
	if hn.m.statusStyle().GetForeground() != sFg.GetForeground() {
		t.Fatal("the Removed flash is fg")
	}
}

func TestRemoveRefusalsBeforeBox(t *testing.T) {
	hn, be := branchesHarness(t, 120, 40, nil)
	hn.selectBranch("main")
	hn.mustNot("D remove")
	hn.press("D")
	hn.mustHave("Can't remove the main checkout.")
	hn.selectBranch("old")
	hn.press("D")
	hn.mustHave("This branch has no worktree.")
	if len(be.rmCalls()) != 0 || hn.m.overlay != ovNone {
		t.Fatal("no box and no call")
	}
}

func TestRemoveErrorsInBox(t *testing.T) {
	for _, tc := range []struct{ err, want, next string }{
		{"Worktree is locked: in use", "Worktree is locked: in use", "Nothing was removed. Unlock it with git worktree unlock"},
		{"A chat is running in this worktree. Stop it first.", "A chat is running in this worktree. Stop it first.", "Nothing was removed."},
		{"git worktree: fatal: Permission denied", "Couldn't remove the worktree.", "esc closes. Then press r to see what is left."},
	} {
		t.Run(tc.want, func(t *testing.T) {
			hn, _ := branchesHarness(t, 120, 40, func(b *wtBE) {
				b.rmErr = func(bool) ([]string, error) { return nil, errors.New(tc.err) }
			})
			hn.selectBranch("feat/login")
			hn.press("D", "enter")
			hn.mustHave(tc.want)
			hn.mustHave(tc.next)
			hn.press("esc")
			if hn.m.overlay != ovNone || hn.m.wt.box != nil {
				t.Fatal("esc closes")
			}
		})
	}
}

func TestWtTwoLines(t *testing.T) {
	long := "git worktree: fatal: '" + strings.Repeat("/very/long/path", 10) + "' Permission denied"
	ls := twoLines(long, 40)
	if len(ls) != 2 || !strings.HasPrefix(ls[0], "git worktree: …") || !strings.HasSuffix(ls[1], "Permission denied") {
		t.Fatalf("%q", ls)
	}
	for _, l := range ls {
		if rlen(l) > 40 {
			t.Fatalf("line over 40: %q", l)
		}
	}
	if ls := twoLines("short", 40); len(ls) != 1 {
		t.Fatalf("%q", ls)
	}
}

func TestWorktreeRowTag(t *testing.T) {
	th := data.Thread{Branch: "feature/very-long-branch", Worktree: wtPath}
	if c, ok := wtRowTag(th, 30); !ok || c.w != 9 || c.t != " …g-branch" && rlen(c.t) != 9 {
		t.Fatalf("narrow tag %+v", c)
	}
	if c, _ := wtRowTag(data.Thread{Branch: "fix", Worktree: wtPath}, 40); c.w != 4 || c.t != " fix" {
		t.Fatalf("short tag %+v", c)
	}
	if _, ok := wtRowTag(data.Thread{}, 40); ok {
		t.Fatal("a main-checkout chat has no tag")
	}
}
