package data

import (
	"context"
	"errors"
	"time"

	runner "github.com/ServiceWare20/tec-h/internal/own"
	"github.com/ServiceWare20/tec-h/internal/worktree"
)

var errWorktreeBusy = errors.New("A chat is running in this worktree. Stop it first.") //nolint:staticcheck // exact UI copy

var (
	_ WorktreeRemover = (*local)(nil)
	_ WorktreeRemover = (*ownBackend)(nil)
)

// RemoveWorktree checks this machine's own chats too: the T3 and own entries list the same worktrees.
func (l *local) RemoveWorktree(ctx context.Context, path string, force bool) ([]string, error) {
	return removeWorktree(ctx, path, force, l, ownOf(l))
}

// ownOf is this machine's own entry as the T3 entry sees it; tests replace it.
var ownOf = liveOwn

// liveOwn never starts serve: one that is not running has no runs.
func liveOwn(l *local) Backend {
	c := ownClient()
	c.Cmd = nil
	return &ownBackend{call: c.Call, l: l}
}

// RemoveWorktree checks this machine's T3 chats too.
func (o *ownBackend) RemoveWorktree(ctx context.Context, path string, force bool) ([]string, error) {
	bes := []Backend{o}
	if o.l != nil && o.l.hasT3() {
		bes = append(bes, o.l)
	}
	return removeWorktree(ctx, path, force, bes...)
}

// removeWorktree refuses while a chat of bes runs in path. Without force, a tree with changes or untracked
// files is kept and its files come back with worktree.ErrDirty, for the second confirm.
func removeWorktree(ctx context.Context, path string, force bool, bes ...Backend) ([]string, error) {
	for _, be := range bes {
		if err := worktreeBusy(ctx, be, path); err != nil {
			return nil, err
		}
	}
	err := worktree.Remove(ctx, path, force)
	if err == nil {
		for _, be := range bes {
			if o, ok := be.(*ownBackend); ok { // serve lets go of idle agents left in the folder; best effort
				rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_ = o.call(rctx, runner.Query{Op: "release"}, nil)
				cancel()
			}
		}
	}
	if !errors.Is(err, worktree.ErrDirty) {
		return nil, err
	}
	changed, cerr := worktree.Changed(ctx, path)
	if cerr != nil {
		return nil, cerr
	}
	return changed, err
}

// worktreeBusy is errWorktreeBusy when a chat of be with an open run works in path. A failed list refuses
// too, except a serve that is not up: it has no runs.
// shortcut: reads every project's chats (one t3 call each); fine for a rare user action, query by folder if it gets slow.
func worktreeBusy(ctx context.Context, be Backend, path string) error {
	ps, err := be.Projects(ctx)
	if serveDown(err) {
		return nil
	}
	if err != nil {
		return err
	}
	same := realPaths{}
	for _, p := range ps {
		ts, err := be.Threads(ctx, p.Path)
		if err != nil {
			return err
		}
		for _, t := range ts {
			open := t.ActiveRunID != "" || t.Status == "running" || t.Status == "waiting"
			if open && t.Worktree != "" && same.same(t.Worktree, path) {
				return errWorktreeBusy
			}
		}
	}
	return nil
}
