package own

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"
)

// Status words shared by the drivers, the daemon and the store (plan §4 1E: done, error, interrupted, usage_limit).
const (
	RunRunning     = "running"
	RunDone        = "done"
	RunError       = "error"
	RunInterrupted = "interrupted"

	ErrorUsageLimit = "usage_limit" // runs.error_class of a RunError that hit a provider limit; ResetAt says when it lifts

	ChatIdle    = "idle"
	ChatRunning = "running"
	ChatWaiting = "waiting" // data.IsWaiting's word

	RequestPending  = "pending"
	RequestAnswered = "answered"
	RequestExpired  = "expired" // its run ended before an answer
)

// Driver runs the chats of one account of one provider (Claude stream-json, Codex app-server, ACP).
// Each driver file registers itself with Register from init, so the daemon never names a driver.
//
// Every ctx bounds only its call, never a child process: a chat's process outlives the socket
// request that started it, and only the driver itself (e.g. an idle chat's exit) or Stop ends it.
type Driver interface {
	// Start begins a chat (or resumes it when StartOpts.Resume is set) and sends its first prompt.
	Start(ctx context.Context, o StartOpts) error
	// Send adds a user turn to a running or idle chat.
	Send(ctx context.Context, chatID, text string) error
	// Answer replies to a request the driver raised with an EventRequest; the store refuses a second answer first.
	Answer(ctx context.Context, chatID, requestID string, answer json.RawMessage) error
	// Interrupt stops the chat's current turn; the chat stays resumable.
	Interrupt(ctx context.Context, chatID string) error
	// Events is the one stream of everything the driver's chats report; it is closed once Stop returns.
	Events() <-chan Event
	// Stop interrupts every turn, waits for the children until ctx ends, then kills their process groups,
	// and closes Events. The daemon calls it at shutdown (SIGTERM, idle exit) with a 5 s ctx.
	Stop(ctx context.Context) error
}

// Config is one account of one provider, from accounts.json.
type Config struct {
	Account string // label
	Home    string // CLAUDE_CONFIG_DIR / CODEX_HOME; "" = the CLI's default home
	Bin     string // "" = the provider's binary name looked up on PATH
}

// StartOpts starts one chat. ExtraArgs and ThreadConfig are set only by in-process code
// (the daemon's OnStart hooks), never copied from a socket request.
type StartOpts struct {
	ChatID       string // tec-h chat id
	Cwd          string // project path
	Model        string
	Resume       string // native session/thread id; "" = new
	Prompt       string
	ExtraArgs    []string       // appended to the CLI argv (Claude, ACP) or the app-server argv (Codex)
	ThreadConfig map[string]any // Codex thread/start `config`; ignored by the other drivers
}

type EventKind string

const (
	EventSession  EventKind = "session"  // NativeID known
	EventSubagent EventKind = "subagent" // ChatID is a new child of ParentChatID
	EventMessage  EventKind = "message"  // Role, Text
	EventTool     EventKind = "tool"     // Tool ("" = idle), CtxUsed, CtxMax
	EventRequest  EventKind = "request"  // RequestID, RequestKind, Payload
	EventRunStart EventKind = "run_start"
	EventRunEnd   EventKind = "run_end" // Status, ErrorClass, ResetAt
	EventLimit    EventKind = "limit"   // Limit
	EventError    EventKind = "error"   // Text; the chat's process died or refused
)

// Event is one thing a chat reported; only the fields its Kind names are set.
// A sub-agent's EventRequest carries the ChatID of the chat that owns the run (the parent chat), and is
// stored there, so EndRun of that run expires it.
type Event struct {
	Kind         EventKind
	ChatID       string
	At           time.Time
	NativeID     string // EventSession; EventRequest raised by a sub-agent: the sub-agent's chat id
	ParentChatID string
	Title        string // EventSubagent; EventRequest raised by a sub-agent (ChatID stays the parent): its chat title
	Role, Text   string
	Tool         string
	CtxUsed      int
	CtxMax       int
	RequestID    string // unique within the chat; the driver maps it back to the native id
	RequestKind  string // approval | question
	Payload      json.RawMessage
	Status       string // run end: RunDone | RunError | RunInterrupted
	ErrorClass   string // run end with RunError: ErrorUsageLimit | …
	ResetAt      time.Time
	ExitCode     int    // run end when the child process exited: its exit code (-1 when killed by a signal)
	Signal       string // run end when the child process exited: the signal that killed it, else ""
	Stderr       string // run end when the child process exited: last 4 KiB of its stderr
	Limit        *Limit
}

var (
	driversMu sync.Mutex
	drivers   = map[string]func(Config) Driver{}
)

// Register makes provider's driver available; a second Register of the same provider panics (as database/sql does).
func Register(provider string, f func(Config) Driver) {
	driversMu.Lock()
	defer driversMu.Unlock()
	if _, dup := drivers[provider]; dup {
		panic("own: Register called twice for " + provider)
	}
	drivers[provider] = f
}

// NewDriver builds the registered driver for provider.
func NewDriver(provider string, c Config) (Driver, error) {
	driversMu.Lock()
	f := drivers[provider]
	driversMu.Unlock()
	if f == nil {
		return nil, fmt.Errorf("own: no driver for provider %q", provider)
	}
	return f(c), nil
}

// Providers lists the registered providers, sorted (health output).
func Providers() []string {
	driversMu.Lock()
	defer driversMu.Unlock()
	ps := make([]string, 0, len(drivers))
	for p := range drivers {
		ps = append(ps, p)
	}
	slices.Sort(ps)
	return ps
}
