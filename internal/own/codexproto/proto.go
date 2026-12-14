// Package codexproto holds the hand-written `codex app-server` JSON-RPC types the tec-h Codex driver uses,
// only the fields it sets or reads. TestCodexTypesMatchSchema checks them against the schema files
// `codex app-server generate-json-schema` wrote for Version (committed under ../testdata).
package codexproto

import "encoding/json"

// Version is the one codex-cli version these types are proven against; the driver refuses any other.
const Version = "0.177.1"

// MaxLine caps one JSON-RPC line read from the app-server (8 MiB, as codex-sdk-go's DefaultMaxMessageBytes).
const MaxLine = 8 << 20

// Client requests and notifications.
const (
	MethodInitialize    = "initialize"
	MethodThreadStart   = "thread/start"
	MethodThreadResume  = "thread/resume"
	MethodTurnStart     = "turn/start"
	MethodTurnInterrupt = "turn/interrupt"
	NotifyInitialized   = "initialized"

	MethodThreadCompactStart = "thread/compact/start"
)

// Server requests.
const (
	MethodCommandApproval     = "item/commandExecution/requestApproval"
	MethodFileChangeApproval  = "item/fileChange/requestApproval"
	MethodPermissionsApproval = "item/permissions/requestApproval"
	MethodUserInput           = "item/tool/requestUserInput"
	MethodAuthTokensRefresh   = "account/chatgptAuthTokens/refresh" // always refused (never-list)
)

// Server notifications.
const (
	NotifyTurnStarted   = "turn/started"
	NotifyTurnCompleted = "turn/completed"
	NotifyItemStarted   = "item/started"
	NotifyItemCompleted = "item/completed"
	NotifyRateLimits    = "account/rateLimits/updated"
	NotifyTokenUsage    = "thread/tokenUsage/updated"
)

// Turn statuses other than "completed".
const (
	TurnInterrupted = "interrupted"
	TurnFailed      = "failed"
)

// Message is one JSON-RPC line either way: a request (ID+Method), a notification (Method), or a response (ID+Result|Error).
type Message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
}

type RPCError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type InitializeParams struct {
	ClientInfo ClientInfo `json:"clientInfo"`
}

// InitializeResponse.UserAgent reads "<client>/<codex version> (…)".
type InitializeResponse struct {
	UserAgent string `json:"userAgent"`
}

type ThreadStartParams struct {
	Cwd    string         `json:"cwd,omitempty"`
	Model  string         `json:"model,omitempty"`
	Config map[string]any `json:"config,omitempty"`
}

type ThreadResumeParams struct {
	ThreadID string         `json:"threadId"`
	Cwd      string         `json:"cwd,omitempty"`
	Model    string         `json:"model,omitempty"`
	Config   map[string]any `json:"config,omitempty"`
}

// ThreadResponse is the result of both thread/start and thread/resume.
type ThreadResponse struct {
	Thread struct {
		ID string `json:"id"`
	} `json:"thread"`
}

type UserInput struct {
	Type string `json:"type"` // "text"
	Text string `json:"text"`
}

type TurnStartParams struct {
	ThreadID string      `json:"threadId"`
	Input    []UserInput `json:"input"`
}

// ThreadCompactStartParams starts a compaction turn; its result is not read.
type ThreadCompactStartParams struct {
	ThreadID string `json:"threadId"`
}

type TurnStartResponse struct {
	Turn Turn `json:"turn"`
}

type TurnInterruptParams struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

type Turn struct {
	ID     string     `json:"id"`
	Status string     `json:"status"`
	Error  *TurnError `json:"error"`
}

// TurnError.CodexErrorInfo is a string ("usageLimitExceeded") or a one-key object ({"httpConnectionFailed":{"httpStatusCode":429}}).
type TurnError struct {
	Message        string          `json:"message"`
	CodexErrorInfo json.RawMessage `json:"codexErrorInfo"`
}

// TurnNotification is turn/started and turn/completed.
type TurnNotification struct {
	ThreadID string `json:"threadId"`
	Turn     Turn   `json:"turn"`
}

// ItemNotification is item/started and item/completed.
type ItemNotification struct {
	ThreadID string `json:"threadId"`
	Item     Item   `json:"item"`
}

// Item is the union ThreadItem; only the fields of the types the driver maps.
type Item struct {
	Type          string `json:"type"` // agentMessage, commandExecution, fileChange, subAgentActivity, …
	ID            string `json:"id"`
	Text          string `json:"text"`          // agentMessage
	Kind          string `json:"kind"`          // subAgentActivity: started | completed
	AgentThreadID string `json:"agentThreadId"` // subAgentActivity
	AgentPath     string `json:"agentPath"`     // subAgentActivity
}

// RequestParams is the field of the four approval/input server requests the driver reads.
type RequestParams struct {
	ThreadID string `json:"threadId"`
}

type RateLimitsNotification struct {
	RateLimits RateLimitSnapshot `json:"rateLimits"`
}

type RateLimitSnapshot struct {
	LimitID   string     `json:"limitId"`
	Primary   *RateLimit `json:"primary"`
	Secondary *RateLimit `json:"secondary"`
}

type RateLimit struct {
	UsedPercent float64 `json:"usedPercent"`
	ResetsAt    int64   `json:"resetsAt"` // unix seconds
}

type TokenUsageNotification struct {
	ThreadID   string `json:"threadId"`
	TokenUsage struct {
		Last struct {
			TotalTokens int `json:"totalTokens"`
		} `json:"last"`
		ModelContextWindow int `json:"modelContextWindow"`
	} `json:"tokenUsage"`
}
