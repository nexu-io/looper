package codexrpc

import (
	"encoding/json"
	"fmt"
	"time"
)

// PinnedCodexVersion is the exact codex-cli version whose app-server JSON-RPC 2.0
// schema was generated (`codex app-server generate-json-schema`) and verified.
const PinnedCodexVersion = "0.177.3"

// Client -> Server JSON-RPC methods verified against codex-cli 0.177.3 schema.
const (
	MethodInitialize        = "initialize"
	MethodInitialized       = "initialized"
	MethodThreadStart       = "thread/start"
	MethodThreadList        = "thread/list"
	MethodThreadUnsubscribe = "thread/unsubscribe"
	MethodTurnStart         = "turn/start"
	MethodTurnInterrupt     = "turn/interrupt"
)

// Server -> Client JSON-RPC notification methods verified against codex-cli 0.177.3 schema.
const (
	NotifTurnStarted             = "turn/started"
	NotifTurnCompleted           = "turn/completed"
	NotifItemStarted             = "item/started"
	NotifItemCompleted           = "item/completed"
	NotifAgentMessageDelta       = "item/agentMessage/delta"
	NotifThreadTokenUsageUpdated = "thread/tokenUsage/updated"
	NotifError                   = "error"
)

// Server -> Client JSON-RPC request methods (all handled fail-closed in read-only mode).
const (
	ServerReqCommandExecutionApproval = "item/commandExecution/requestApproval"
	ServerReqFileChangeApproval       = "item/fileChange/requestApproval"
	ServerReqPermissionsApproval      = "item/permissions/requestApproval"
	ServerReqApplyPatchApproval       = "applyPatchApproval"
	ServerReqExecCommandApproval      = "execCommandApproval"
	ServerReqMcpElicitation           = "mcpServer/elicitation/request"
	ServerReqToolUserInput            = "item/tool/requestUserInput"
	ServerReqDynamicToolCall          = "item/tool/call"
)

// AskForApproval matches v2/ThreadStartParams AskForApproval string enum.
type AskForApproval string

const (
	ApprovalUntrusted AskForApproval = "untrusted"
	ApprovalOnRequest AskForApproval = "on-request"
	ApprovalNever     AskForApproval = "never"
)

// ApprovalsReviewer matches v2/ThreadStartParams ApprovalsReviewer enum.
type ApprovalsReviewer string

const (
	ReviewerUser       ApprovalsReviewer = "user"
	ReviewerAutoReview ApprovalsReviewer = "auto_review"
)

// TurnStatus matches v2/TurnStartResponse TurnStatus enum.
type TurnStatus string

const (
	TurnStatusInProgress  TurnStatus = "inProgress"
	TurnStatusCompleted   TurnStatus = "completed"
	TurnStatusInterrupted TurnStatus = "interrupted"
	TurnStatusFailed      TurnStatus = "failed"
)

// JSON-RPC 2.0 wire types matching codex app-server NDJSON framing.
// Note: codex-cli 0.177.3 omits the "jsonrpc" field on responses/notifications,
// and RequestId may be either an integer or a string.

type jsonRPCRequest struct {
	ID     int64  `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type jsonRPCNotification struct {
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type jsonRPCResponseOut struct {
	ID     json.RawMessage `json:"id"`
	Result any             `json:"result"`
}

type jsonRPCErrorOut struct {
	ID    json.RawMessage  `json:"id"`
	Error JSONRPCErrorBody `json:"error"`
}

// JSONRPCErrorBody matches JSONRPCErrorError.json.
type JSONRPCErrorBody struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *JSONRPCErrorBody) Error() string {
	if e == nil {
		return "<nil rpc error>"
	}
	return fmt.Sprintf("codex app-server rpc error %d: %s", e.Code, e.Message)
}

type rawIncomingMessage struct {
	JSONRPC string            `json:"jsonrpc,omitempty"`
	ID      json.RawMessage   `json:"id,omitempty"`
	Method  string            `json:"method,omitempty"`
	Params  json.RawMessage   `json:"params,omitempty"`
	Result  json.RawMessage   `json:"result,omitempty"`
	Error   *JSONRPCErrorBody `json:"error,omitempty"`
}

// --- v1 Initialize ---

// ClientInfo matches v1/InitializeParams.json ClientInfo.
type ClientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

// InitializeCapabilities matches v1/InitializeParams.json InitializeCapabilities.
type InitializeCapabilities struct {
	ExperimentalAPI           bool     `json:"experimentalApi"`
	OptOutNotificationMethods []string `json:"optOutNotificationMethods,omitempty"`
}

// InitializeParams matches v1/InitializeParams.json.
type InitializeParams struct {
	ClientInfo   ClientInfo              `json:"clientInfo"`
	Capabilities *InitializeCapabilities `json:"capabilities,omitempty"`
}

// InitializeResponse matches v1/InitializeResponse.json.
type InitializeResponse struct {
	UserAgent      string `json:"userAgent"`
	CodexHome      string `json:"codexHome"`
	PlatformFamily string `json:"platformFamily"`
	PlatformOS     string `json:"platformOs"`
}

// --- v2 Thread ---

// ThreadStartParams matches v2/ThreadStartParams.json.
type ThreadStartParams struct {
	Cwd                   string            `json:"cwd,omitempty"`
	Permissions           string            `json:"permissions,omitempty"`
	ApprovalPolicy        AskForApproval    `json:"approvalPolicy,omitempty"`
	ApprovalsReviewer     ApprovalsReviewer `json:"approvalsReviewer,omitempty"`
	BaseInstructions      string            `json:"baseInstructions,omitempty"`
	DeveloperInstructions string            `json:"developerInstructions,omitempty"`
	Ephemeral             *bool             `json:"ephemeral,omitempty"`
	Model                 string            `json:"model,omitempty"`
	ModelProvider         string            `json:"modelProvider,omitempty"`
}

// Thread matches the core fields of Thread in v2/ThreadStartResponse.json.
type Thread struct {
	ID            string `json:"id"`
	CLIVersion    string `json:"cliVersion,omitempty"`
	Cwd           string `json:"cwd,omitempty"`
	ModelProvider string `json:"modelProvider,omitempty"`
	Model         string `json:"model,omitempty"`
	Ephemeral     bool   `json:"ephemeral,omitempty"`
	Preview       string `json:"preview,omitempty"`
}

// ThreadStartResponse matches v2/ThreadStartResponse.json.
type ThreadStartResponse struct {
	Thread            Thread            `json:"thread"`
	Cwd               string            `json:"cwd"`
	Model             string            `json:"model"`
	ModelProvider     string            `json:"modelProvider"`
	ApprovalPolicy    json.RawMessage   `json:"approvalPolicy,omitempty"`
	ApprovalsReviewer ApprovalsReviewer `json:"approvalsReviewer,omitempty"`
	Sandbox           json.RawMessage   `json:"sandbox,omitempty"`
}

// ThreadListParams matches v2/ThreadListParams.json.
type ThreadListParams struct {
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

// ThreadListResponse matches v2/ThreadListResponse.json.
type ThreadListResponse struct {
	Data       []Thread `json:"data"`
	NextCursor *string  `json:"nextCursor,omitempty"`
}

// ThreadUnsubscribeParams matches v2/ThreadUnsubscribeParams.json.
type ThreadUnsubscribeParams struct {
	ThreadID string `json:"threadId"`
}

// --- v2 Turn ---

// UserInput matches the TextUserInput variant of v2/TurnStartParams.json.
type UserInput struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// NewTextInput constructs a TextUserInput for turn/start.
func NewTextInput(text string) UserInput {
	return UserInput{Type: "text", Text: text}
}

// checkoutOnly is the permission profile for every session. The operating system enforces it:
// commands can read the session's directory and basic system files, and nothing else. No home
// directory, no temporary files, no writes, no network.
const (
	checkoutOnly       = "looper-checkout"
	checkoutOnlyConfig = `permissions.looper-checkout.filesystem={":minimal"="read",":slash_tmp"="deny",":tmpdir"="deny",":workspace_roots"={"."="read"}}`
	// cleanEnvironment keeps variables of the service, which may hold secrets, away from commands.
	cleanEnvironment = `shell_environment_policy.inherit="core"`
)

// onlyReading turns off what a session that reads files and answers has no use for. Skills
// matter most: the names and descriptions of the operator's own would be in every prompt.
var onlyReading = []string{
	"skills.include_instructions=false", "skills.bundled.enabled=false", "features.skip_host_skill_discovery=true",
	"features.apps=false", "features.plugins=false", "features.hooks=false", "features.goals=false",
	"features.browser_use=false", "features.computer_use=false", "features.image_generation=false",
}

// TurnStartParams matches v2/TurnStartParams.json.
type TurnStartParams struct {
	ThreadID          string            `json:"threadId"`
	Input             []UserInput       `json:"input"`
	Cwd               string            `json:"cwd,omitempty"`
	Model             string            `json:"model,omitempty"`
	ApprovalPolicy    AskForApproval    `json:"approvalPolicy,omitempty"`
	ApprovalsReviewer ApprovalsReviewer `json:"approvalsReviewer,omitempty"`
	Permissions       string            `json:"permissions,omitempty"`
	OutputSchema      json.RawMessage   `json:"outputSchema,omitempty"`
}

// TurnError matches TurnError in v2/TurnStartResponse.json & v2/ErrorNotification.json.
type TurnError struct {
	Message           string `json:"message"`
	AdditionalDetails string `json:"additionalDetails,omitempty"`
}

// Turn matches Turn in v2/TurnStartResponse.json & TurnCompletedNotification.json.
type Turn struct {
	ID     string          `json:"id"`
	Status TurnStatus      `json:"status"`
	Items  []ThreadItem    `json:"items,omitempty"`
	Error  *TurnError      `json:"error,omitempty"`
	Raw    json.RawMessage `json:"-"`
}

// TurnStartResponse matches v2/TurnStartResponse.json.
type TurnStartResponse struct {
	Turn Turn `json:"turn"`
}

// TurnInterruptParams matches v2/TurnInterruptParams.json.
type TurnInterruptParams struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

// --- v2 Notifications ---

// TurnLifecycleNotification matches both v2/TurnStartedNotification.json and v2/TurnCompletedNotification.json.
type TurnLifecycleNotification struct {
	ThreadID string `json:"threadId"`
	Turn     Turn   `json:"turn"`
}

// AgentMessageDeltaNotification matches v2/AgentMessageDeltaNotification.json.
type AgentMessageDeltaNotification struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
	ItemID   string `json:"itemId"`
	Delta    string `json:"delta"`
}

// ThreadItem captures the common discriminator and agentMessage payload from v2/ItemCompletedNotification.json.
type ThreadItem struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// ItemLifecycleNotification matches v2/ItemStartedNotification.json and v2/ItemCompletedNotification.json.
type ItemLifecycleNotification struct {
	ThreadID string     `json:"threadId"`
	TurnID   string     `json:"turnId"`
	Item     ThreadItem `json:"item"`
}

// TokenUsageBreakdown matches TokenUsageBreakdown in v2/ThreadTokenUsageUpdatedNotification.json.
type TokenUsageBreakdown struct {
	InputTokens           int64 `json:"inputTokens"`
	CachedInputTokens     int64 `json:"cachedInputTokens"`
	CacheWriteInputTokens int64 `json:"cacheWriteInputTokens,omitempty"`
	OutputTokens          int64 `json:"outputTokens"`
	ReasoningOutputTokens int64 `json:"reasoningOutputTokens"`
	TotalTokens           int64 `json:"totalTokens"`
}

// Fresh leaves out what was read from the cache: every call of a turn sends the whole thread again.
func (b TokenUsageBreakdown) Fresh() int64 { return b.TotalTokens - b.CachedInputTokens }

// ThreadTokenUsage matches ThreadTokenUsage in v2/ThreadTokenUsageUpdatedNotification.json.
type ThreadTokenUsage struct {
	Total              TokenUsageBreakdown `json:"total"`
	Last               TokenUsageBreakdown `json:"last"`
	ModelContextWindow *int64              `json:"modelContextWindow,omitempty"`
}

// ThreadTokenUsageUpdatedNotification matches v2/ThreadTokenUsageUpdatedNotification.json.
type ThreadTokenUsageUpdatedNotification struct {
	ThreadID   string           `json:"threadId"`
	TurnID     string           `json:"turnId"`
	TokenUsage ThreadTokenUsage `json:"tokenUsage"`
}

// ErrorNotification matches v2/ErrorNotification.json.
type ErrorNotification struct {
	ThreadID  string    `json:"threadId"`
	TurnID    string    `json:"turnId"`
	Error     TurnError `json:"error"`
	WillRetry bool      `json:"willRetry"`
}

// --- Server-Initiated Approval Requests & Fail-Closed Responses ---

// BlockedApprovalAttempt records any server-initiated mutation/exec/permission request
// that the client automatically denied in fail-closed read-only review mode.
type BlockedApprovalAttempt struct {
	Timestamp time.Time `json:"timestamp"`
	Method    string    `json:"method"`
	ThreadID  string    `json:"thread_id,omitempty"`
	TurnID    string    `json:"turn_id,omitempty"`
	ItemID    string    `json:"item_id,omitempty"`
	Command   string    `json:"command,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Decision  string    `json:"decision"`
}

type approvalParamsExtract struct {
	ThreadID       string          `json:"threadId"`
	ConversationID string          `json:"conversationId"`
	TurnID         string          `json:"turnId"`
	ItemID         string          `json:"itemId"`
	CallID         string          `json:"callId"`
	Command        json.RawMessage `json:"command"`
	Cwd            string          `json:"cwd"`
	Kind           string          `json:"kind"`
	Reason         string          `json:"reason"`
	Tool           string          `json:"tool"`
	ServerName     string          `json:"serverName"`
	GrantRoot      string          `json:"grantRoot"`
}

type simpleDecisionResponse struct {
	Decision string `json:"decision"`
}

type legacyDeniedDecision struct {
	Denied struct {
		Rejection string `json:"rejection"`
	} `json:"denied"`
}

type legacyReviewDecisionResponse struct {
	Decision legacyDeniedDecision `json:"decision"`
}

type permissionsDenyResponse struct {
	Permissions map[string]any `json:"permissions"`
}

type mcpElicitationDenyResponse struct {
	Action string `json:"action"`
}

type userInputDenyResponse struct {
	Answers map[string]any `json:"answers"`
}

type dynamicToolDenyResponse struct {
	ErrorMessage string `json:"errorMessage"`
}
