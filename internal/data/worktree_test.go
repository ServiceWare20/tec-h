package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	runner "github.com/ServiceWare20/tec-h/internal/own"
	"github.com/ServiceWare20/tec-h/internal/worktree"
)

// wtRepo is a repo with one commit and a tec-h worktree of it on branch wt.
func wtRepo(t *testing.T, e env) (repo, wt string) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", filepath.Join(e.home, "data"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo = gitRepo(t)
	wtGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	info, err := worktree.Add(context.Background(), repo, "wt")
	must(t, err)
	return repo, info.Path
}

func wtGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// t3Worktree points T3 thread id's payload at folder wt.
func t3Worktree(t *testing.T, e env, id, wt string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(e.home, ".t3", "userdata", "statev2.sqlite"))
	must(t, err)
	defer db.Close()
	_, err = db.Exec(`create table if not exists orchestration_v2_projection_threads (thread_id text primary key, payload_json text not null)`)
	must(t, err)
	p, _ := json.Marshal(map[string]string{"branch": "wt", "worktreePath": wt})
	_, err = db.Exec(`insert or replace into orchestration_v2_projection_threads values (?, ?)`, id, string(p))
	must(t, err)
}

// fakeOwn is an own backend whose serve has one project at repo with the given chats.
func fakeOwn(repo string, chats ...map[string]any) *ownBackend {
	if r, err := filepath.EvalSymlinks(repo); err == nil {
		repo = r // serve stores projects resolved
	}
	return &ownBackend{l: newLocal(), call: func(_ context.Context, q runner.Query, out any) error {
		r := map[string]any{"Projects": []map[string]any{{"ID": "p", "Path": repo}}}
		if q.ProjectID == "p" {
			r["Chats"] = chats
		}
		b, _ := json.Marshal(r)
		return json.Unmarshal(b, out)
	}}
}

func TestRemoveWorktreeRunningChat(t *testing.T) {
	const busy = "A chat is running in this worktree. Stop it first."
	ctx := context.Background()

	t.Run("t3", func(t *testing.T) {
		e := setup(t)
		_, wt := wtRepo(t, e)
		link := filepath.Join(t.TempDir(), "link") // the chat names the folder through a symlink: compared resolved
		must(t, os.Symlink(wt, link))
		t3Worktree(t, e, "t-run", link) // t-run is "running" in the fixture list
		be := machine(t, LocalLabel).(WorktreeRemover)
		if _, err := be.RemoveWorktree(ctx, wt, true); err == nil || err.Error() != busy {
			t.Fatalf("running t3 chat: %v", err)
		}
		if !exists(wt) {
			t.Fatal("folder removed under a running chat")
		}
		// The own entry checks this machine's T3 chats too: both list the same worktrees.
		if _, err := fakeOwn(t.TempDir()).RemoveWorktree(ctx, wt, true); err == nil || err.Error() != busy {
			t.Fatalf("own entry, running t3 chat: %v", err)
		}
		t3Worktree(t, e, "t-run", filepath.Join(e.home, "elsewhere"))
		if _, err := be.RemoveWorktree(ctx, wt, false); err != nil || exists(wt) {
			t.Fatalf("chat moved away: %v, folder kept %v", err, exists(wt))
		}
	})

	t.Run("own", func(t *testing.T) {
		e := setup(t)
		repo, wt := wtRepo(t, e)
		running := map[string]any{"ID": "c1", "Worktree": wt, "ActiveRunID": "r1"} // an open run, whatever the status says
		if _, err := fakeOwn(repo, running).RemoveWorktree(ctx, wt, true); err == nil || err.Error() != busy {
			t.Fatalf("running own chat: %v", err)
		}
		// The T3 entry checks this machine's own chats too.
		ownOf = func(*local) Backend { return fakeOwn(repo, running) }
		t.Cleanup(func() { ownOf = liveOwn })
		if _, err := machine(t, LocalLabel).(WorktreeRemover).RemoveWorktree(ctx, wt, true); err == nil || err.Error() != busy {
			t.Fatalf("t3 entry, running own chat: %v", err)
		}
		if !exists(wt) {
			t.Fatal("folder removed under a running chat")
		}
		idle := map[string]any{"ID": "c1", "Worktree": wt}
		if _, err := fakeOwn(repo, idle).RemoveWorktree(ctx, wt, false); err != nil || exists(wt) {
			t.Fatalf("idle own chat: %v, folder kept %v", err, exists(wt))
		}
	})
}

func TestRemoveWorktreeDirtyReturnsFiles(t *testing.T) {
	e := setup(t)
	repo, wt := wtRepo(t, e)
	wtGit(t, repo, "config", "status.showUntrackedFiles", "no") // must not hide untracked files
	must(t, os.MkdirAll(filepath.Join(wt, "sub"), 0o755))
	for _, f := range []string{"a.txt", "b.txt", "sub/c.txt"} {
		must(t, os.WriteFile(filepath.Join(wt, f), []byte("x"), 0o644))
	}
	be := machine(t, LocalLabel).(WorktreeRemover)
	changed, err := be.RemoveWorktree(context.Background(), wt, false)
	slices.Sort(changed)
	if !errors.Is(err, worktree.ErrDirty) || !slices.Equal(changed, []string{"a.txt", "b.txt", "sub/c.txt"}) {
		t.Fatalf("dirty: %q %v", changed, err)
	}
	if !exists(filepath.Join(wt, "sub", "c.txt")) {
		t.Fatal("dirty worktree not kept")
	}
	if changed, err := be.RemoveWorktree(context.Background(), wt, true); err != nil || changed != nil || exists(wt) {
		t.Fatalf("force: %q %v, folder kept %v", changed, err, exists(wt))
	}
	wtGit(t, repo, "rev-parse", "--verify", "refs/heads/wt") // the branch stays
}

// A removal through the own entry tells serve to let go of agents left in removed worktrees (op release);
// a refused removal does not.
func TestRemoveWorktreeReleasesOwn(t *testing.T) {
	e := setup(t)
	_, wt := wtRepo(t, e)
	var ops []string
	o := fakeOwn(t.TempDir())
	call := o.call
	o.call = func(ctx context.Context, q runner.Query, out any) error {
		ops = append(ops, q.Op)
		return call(ctx, q, out)
	}
	o.l = nil
	must(t, os.WriteFile(filepath.Join(wt, "new"), nil, 0o600))
	if _, err := o.RemoveWorktree(context.Background(), wt, false); !errors.Is(err, worktree.ErrDirty) || slices.Contains(ops, "release") {
		t.Fatalf("dirty: %v, ops %v", err, ops)
	}
	if _, err := o.RemoveWorktree(context.Background(), wt, true); err != nil || !slices.Contains(ops, "release") {
		t.Fatalf("forced: %v, ops %v", err, ops)
	}
}

func TestRemoveWorktreeClean(t *testing.T) {
	e := setup(t)
	repo, wt := wtRepo(t, e)
	changed, err := machine(t, LocalLabel).(WorktreeRemover).RemoveWorktree(context.Background(), wt, false)
	if err != nil || changed != nil || exists(wt) {
		t.Fatalf("clean: %q %v, folder kept %v", changed, err, exists(wt))
	}
	wtGit(t, repo, "rev-parse", "--verify", "refs/heads/wt")
	if _, ok := Backend(&remote{}).(WorktreeRemover); ok {
		t.Fatal("remote removes worktrees: the UI must send the user to that machine")
	}
	// The main checkout is never removed.
	if _, err := machine(t, LocalLabel).(WorktreeRemover).RemoveWorktree(context.Background(), repo, true); err == nil || err.Error() != "Can't remove the main checkout." || !exists(repo) {
		t.Fatalf("main checkout: %v", err)
	}
}
