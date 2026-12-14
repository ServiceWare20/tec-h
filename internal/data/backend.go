// Package data reads T3 projects and chats from this Mac or, over ssh, from another machine.
package data

import (
	"context"
	"os"
	"regexp"
	"runtime"
	"slices"
	"time"

	"github.com/ServiceWare20/tec-h/internal/accounts"
)

type Machine struct {
	Label     string
	Remote    bool
	Reachable bool
	Note      string // "T3 link expired", ssh error, …
	Backend   string // BackendOwn | BackendT3
	Host      string // remotes: the ssh label, shared by a machine's own entry and its T3 twin; "" on this Mac
}

const LocalLabel = "local" // Label of this Mac's T3 entry; the UI shows "this Mac" when !Remote

// Label is each entry's unique key: T3 entries keep LocalLabel and "<ssh label>"; own entries add OwnSuffix.
const (
	OwnSuffix     = " · own"
	LocalOwnLabel = LocalLabel + OwnSuffix
	BackendOwn    = "own"
	BackendT3     = "t3"
)

// IsOwn reports whether b lists tec-h's own chats (this Mac or a remote); it drives the own-chat text.
func IsOwn(b Backend) bool { return b.Machine().Backend == BackendOwn }

// RunStopper is implemented by the local own entry only; it alone drives `x` and "Press x to stop it.".
type RunStopper interface {
	StopRun(ctx context.Context, threadID string) error
}

// RunEnd says why an own chat's latest run ended; zero for T3 chats and runs that ended on their own result.
// Own maps child_exit to Thread.Status "failed" and restart, user, no_resume to "interrupted".
type RunEnd struct {
	Reason     string // "child_exit" | "restart" | "user" | "no_resume" | ""
	ExitCode   int    // child_exit: -1 when signalled
	Signal     string // child_exit: e.g. "killed"
	LastStderr string // child_exit: the child's last stderr line, cleaned
}

type Project struct {
	ID, Title, Path string
	Pinned          bool
	ThreadCount     int
	LastActive      time.Time
}

type Thread struct {
	ID, Title, Status, Provider, Model, Link string
	Pinned, Settled                          bool
	OpenPRs, PendingRequests                 int
	UpdatedAt                                time.Time
	LatestRunID, ActiveRunID                 string
	End                                      RunEnd `json:",omitzero"`
	Branch, Worktree                         string `json:",omitempty"` // set only for a chat in a linked worktree
}

// Message is one chat message from T3's sqlite. An older remote tec-h sends only Role, RunID and Text.
type Message struct {
	ID, Role, RunID, Text string
	At                    time.Time
	By                    string // payload createdBy: "user" | "agent"
	Source                string // payload creationSource: web, mobile, server, provider, mcp
	Sender                string // payload senderThreadId; "" when none
	Kind                  string // "result" (7a) | "notification" | "completion" | "scheduled" | "workflow" (workflowScript true) | ""
	ParentThread          string // 7a: the child thread; 8: thread:delegated-task:<x> when it exists; 12: the subagents parent
	SenderLabel           string `json:",omitempty"` // parseBrief role + Board ID of ParentThread, else Sender, else its title; "" when unknown
	ByT3c                 bool   // in this machine's tec-h sent list, or the first user message of a chat tec-h started
	Driver                string // the chat's provider driver from settings.json of the machine that runs the chat; "" when not listed
}

// Marker is one agent start or one run end in a chat (sender table, R1).
type Marker struct {
	At                                               time.Time // agent: started_at; run: completed_at
	Kind                                             string    // "agent" | "run"
	ThreadID, Title, Provider, Model, Status, Reason string    // Reason: a failed, interrupted or cancelled run's error, at most 200 runes
	Label                                            string    // agent: parseBrief role + Board ID of the child, else Title
	Duration                                         time.Duration
}

// OlderReader pages back through a chat; the local and remote backends implement it.
type OlderReader interface {
	Older(ctx context.Context, threadID string, before Message, n int) (msgs []Message, more bool, err error)
}

// MarkerReader lists a chat's markers with At in [from, to]; a zero from or to leaves that side open.
type MarkerReader interface {
	Markers(ctx context.Context, threadID string, from, to time.Time) ([]Marker, error)
}

type ThreadState struct {
	Thread         Thread
	Messages       []Message // the last ShowWindow messages, oldest first
	Markers        []Marker  // markers from the first shown message on
	AssistantLabel string    `json:",omitempty"` // parseBrief role + Board ID of this chat; "" when none
	SentNote       string    `json:"sentNote,omitempty"`
}

type ModelChoice struct{ Provider, Model string }

type ModelOption struct{ ID, Value string } // one `--option id=value`

// Level is one reasoning level; Default is T3's: currentValue, else isDefault, else none.
type Level struct {
	ID, Label string
	Default   bool
}

type CatModel struct {
	Slug, Name  string
	Default     bool
	ReasoningID string       // "" = no reasoning column
	Levels      []Level      // promptInjectedValues removed
	Fast        *ModelOption // nil = no Fast; {fastMode,true} or {serviceTier,<id of the option with id fast or label Fast>}
	Ultra       bool         // has the boolean ultracode descriptor
}

type Provider struct {
	ID, Name, Driver, Status string // Status from the cache: ready, error, warning
	Models                   []CatModel
}

// Catalog is what the model picker shows for one machine.
type Catalog struct {
	Providers []Provider    // rail order
	Favorites []ModelChoice // file order, listed providers only; the UI sorts the view
	Default   ModelChoice   // fallbackModelSelection
	Options   bool          // this machine's `t3 thread start --help` lists --option
	T3Version string        // "v0.1.11" from `t3 --version`, "" when it does not read as one
}

// SendResult comes from `send --json`: runId and delivery ("started" | "queued"); "" when absent.
// Note is set when tec-h could not record the message in its sent list; the send itself worked.
type SendResult struct {
	RunID, Delivery string
	MessageID       string `json:"messageId"`
	Note            string `json:"note,omitempty"`
}

// StartResult is a new chat's id and, as SendResult, a sent-list note.
type StartResult struct {
	ThreadID string `json:"threadId"`
	Note     string `json:"note,omitempty"`
	// Worktree is NOT a folder (unlike Thread.Worktree): a remote's RunCommand sets it to the branch of a worktree
	// start it served, so "" from a remote means an older tec-h that ignored the branch. Local starts leave it "".
	Worktree string `json:"worktree,omitempty"`
}

const ShowWindow = 50

type Backend interface {
	Machine() Machine
	Projects(ctx context.Context) ([]Project, error)
	Threads(ctx context.Context, projectPath string) ([]Thread, error)
	Show(ctx context.Context, threadID string) (ThreadState, error)
	Send(ctx context.Context, threadID, text string) (SendResult, error)
	Start(ctx context.Context, projectPath, text string, m ModelChoice, opts []ModelOption) (StartResult, error)
	Catalog(ctx context.Context) (Catalog, error)
	StarModel(ctx context.Context, c ModelChoice, on bool) error // idempotent; applied to settings.json as read at write time
}

// GuardReader is implemented by the local and remote backends; the UI type-asserts it, like AgentReader.
type GuardReader interface {
	Guard(ctx context.Context, limit uint64) ([]ChatLoad, error)
}

// WorktreeStarter starts a chat in a new git worktree on a new branch; the UI type-asserts it.
type WorktreeStarter interface {
	StartInWorktree(ctx context.Context, projectPath, text string, m ModelChoice, opts []ModelOption, branch string) (StartResult, error)
}

// WorktreeRemover removes a worktree on this machine; force=false on a dirty tree returns its changed files and worktree.ErrDirty.
type WorktreeRemover interface {
	RemoveWorktree(ctx context.Context, path string, force bool) (changed []string, err error)
}

// GuardStopper is implemented by the local backend only; stops run on this machine, never over ssh.
type GuardStopper interface {
	Stop(ctx context.Context, req StopRequest) StopResult
}

// IsWaiting reports whether the chat needs the user.
func IsWaiting(t Thread) bool { return t.Status == "waiting" || t.PendingRequests > 0 }

var labelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// RemoteBinRe limits TEC_H_REMOTE_BIN, which goes on the ssh command line; setup checks the same rule.
var RemoteBinRe = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]{0,199}$`)

const (
	defaultRemoteBin = ".local/bin/tec-h"
	oldRemoteBin     = ".local/bin/t3c" // alias: t3c; tried once when the default is not installed there
)

// Machines lists this machine's T3 entry (when t3 is here) and its own entry, then "<label> · own" for each
// machines.json label and "<label>" (T3) for each T3 environment label; a label in both gets both, and its T3
// twin hides Guard and Apps so the machine is polled once. It makes no ssh call.
// A label that fails the check is still listed, unreachable, with the reason in Note, and is never passed to ssh.
func Machines(ctx context.Context) []Backend {
	l := newLocal()
	wd, _ := os.Getwd()
	o := newOwn(l, wd)
	var out []Backend
	hasT3 := l.hasT3()
	if hasT3 {
		out = append(out, l)
		if runtime.GOOS == "darwin" {
			out[0] = macLocal{l}
		}
	}
	out = append(out, o)
	bin, alt, binVar, badBin := defaultRemoteBin, oldRemoteBin, "", false
	for _, name := range []string{"TEC_H_REMOTE_BIN", "T3C_REMOTE_BIN"} { // alias: t3c (the old variable is still read)
		if v := os.Getenv(name); v != "" {
			bin, alt, binVar, badBin = v, "", name, !RemoteBinRe.MatchString(v)
			break
		}
	}
	newRemote := func(label, backend, base string) *remote {
		r := &remote{label: label, backend: backend, bin: bin, alt: alt, reachable: true, base: base}
		switch {
		case badBin:
			r.reachable, r.skipped, r.base = false, true, "bad "+binVar
		case label == LocalLabel:
			r.reachable, r.skipped, r.base = false, true, "label 'local' is reserved"
		case !labelRe.MatchString(label):
			r.reachable, r.skipped, r.base = false, true, "invalid label"
		}
		r.note = r.base
		return r
	}
	ownLabels, err := accounts.LoadMachines()
	if err != nil {
		o.base = "other machines unavailable: " + err.Error()
	}
	for _, m := range ownLabels {
		if !noOwnHost(m) { // its tec-h has no own backend (DECISION code-check-R31F-r1 #7)
			out = append(out, newRemote(m, BackendOwn, ""))
		}
	}
	if !hasT3 {
		return out
	}
	var envs []struct {
		Label     string `json:"label"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := l.json(ctx, "", &envs, "environment", "list", "--json"); err != nil {
		l.note = "other machines unavailable: " + err.Error()
		return out
	}
	for _, e := range envs {
		base := ""
		if exp, err := time.Parse(time.RFC3339, e.ExpiresAt); err == nil && exp.Before(time.Now()) {
			base = "T3 link expired"
		}
		r := newRemote(e.Label, BackendT3, base)
		if slices.Contains(ownLabels, e.Label) {
			out = append(out, t3Twin{r})
		} else {
			out = append(out, r)
		}
	}
	return out
}
