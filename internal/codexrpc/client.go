package codexrpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// ClientOptions configures an AppServerClient.
type ClientOptions struct {
	Binary            string
	Args              []string
	ClientName        string
	ClientVersion     string
	ShutdownTimeout   time.Duration
	Stderr            io.Writer
	OnApprovalBlocked func(BlockedApprovalAttempt)
}

// DefaultCodexBinary resolves the local codex binary path.
func DefaultCodexBinary() string {
	if env := strings.TrimSpace(os.Getenv("CODEX_BINARY")); env != "" {
		return env
	}
	const preferred = "/Users/heggria/.local/bin/codex"
	if st, err := os.Stat(preferred); err == nil && !st.IsDir() {
		return preferred
	}
	if p, err := exec.LookPath("codex"); err == nil {
		return p
	}
	return "codex"
}

// TurnOptions configures a single turn/start invocation on an existing thread.
type TurnOptions struct {
	Cwd          string
	Model        string
	OutputSchema json.RawMessage
	ReadRoot     string // commands that only read below this directory are allowed
	OnDelta      func(delta string)
}

// TurnResult captures the complete streamed output, token usage, status,
// protocol trace, and any fail-closed blocked approval attempts for a single turn.
type TurnResult struct {
	ThreadID         string                   `json:"thread_id"`
	TurnID           string                   `json:"turn_id"`
	Status           TurnStatus               `json:"status"`
	Text             string                   `json:"text"`
	Deltas           []string                 `json:"deltas,omitempty"`
	TokenUsage       *ThreadTokenUsage        `json:"token_usage,omitempty"`
	BlockedApprovals []BlockedApprovalAttempt `json:"blocked_approvals,omitempty"`
	ProtocolTrace    []string                 `json:"protocol_trace,omitempty"`
	Error            *TurnError               `json:"error,omitempty"`
}

type rpcResult struct {
	raw json.RawMessage
	err error
}

type turnSubscription struct {
	readRoot         string
	mu               sync.Mutex
	threadID         string
	turnID           string
	deltas           []string
	deltaBuf         strings.Builder
	completedItems   []string
	tokenUsage       *ThreadTokenUsage
	blockedApprovals []BlockedApprovalAttempt
	trace            []string
	lastErr          *TurnError
	onDelta          func(string)
	done             chan Turn
	doneOnce         sync.Once
}

func newTurnSubscription(threadID string, onDelta func(string)) *turnSubscription {
	return &turnSubscription{
		threadID: threadID,
		onDelta:  onDelta,
		done:     make(chan Turn, 1),
	}
}

func (s *turnSubscription) finish(turn Turn) {
	s.doneOnce.Do(func() {
		s.done <- turn
		close(s.done)
	})
}

// AppServerClient manages ONE long-lived shared `codex app-server` child process
// over stdio JSON-RPC 2.0 NDJSON, multiplexing many concurrent threads and turns
// while enforcing a fail-closed bidirectional approval handler.
type AppServerClient struct {
	opts ClientOptions

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser

	nextID atomic.Int64

	writeMu sync.Mutex

	mu               sync.Mutex
	serverInfo       *InitializeResponse
	pending          map[int64]chan rpcResult
	turns            map[string]*turnSubscription // keyed by threadID
	blockedApprovals []BlockedApprovalAttempt
	closed           bool
	readErr          error

	readDone  chan struct{}
	closeOnce sync.Once
	closeErr  error
	wg        sync.WaitGroup
}

// StartAppServer launches ONE shared `codex app-server` child process in its own
// process group, starts the asynchronous NDJSON reader, and completes the
// `initialize` + `initialized` handshake.
func StartAppServer(ctx context.Context, opts ClientOptions) (*AppServerClient, error) {
	opts = normalizeClientOptions(opts)

	cmd := exec.Command(opts.Binary, opts.Args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if opts.Stderr != nil {
		cmd.Stderr = opts.Stderr
	} else {
		cmd.Stderr = io.Discard
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("codex app-server stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("codex app-server stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("start %s %v: %w", opts.Binary, opts.Args, err)
	}

	c := newClient(cmd, stdout, stdin, opts)
	if _, err := c.Initialize(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// NewAppServerClientFromPipes creates an AppServerClient over arbitrary stdio pipes
// (ideal for local mock JSON-RPC server testing) and completes the initialize handshake.
func NewAppServerClientFromPipes(ctx context.Context, stdout io.ReadCloser, stdin io.WriteCloser, opts ClientOptions) (*AppServerClient, error) {
	opts = normalizeClientOptions(opts)
	c := newClient(nil, stdout, stdin, opts)
	if _, err := c.Initialize(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func normalizeClientOptions(opts ClientOptions) ClientOptions {
	if opts.Binary == "" {
		opts.Binary = DefaultCodexBinary()
	}
	if len(opts.Args) == 0 {
		opts.Args = []string{"-c", checkoutOnlyConfig, "-c", `default_permissions="` + checkoutOnly + `"`, "app-server"}
	}
	if opts.ClientName == "" {
		opts.ClientName = "restate-looper"
	}
	if opts.ClientVersion == "" {
		opts.ClientVersion = "0.1.0"
	}
	if opts.ShutdownTimeout <= 0 {
		opts.ShutdownTimeout = 5 * time.Second
	}
	return opts
}

func newClient(cmd *exec.Cmd, stdout io.ReadCloser, stdin io.WriteCloser, opts ClientOptions) *AppServerClient {
	c := &AppServerClient{
		opts:     opts,
		cmd:      cmd,
		stdin:    stdin,
		stdout:   stdout,
		pending:  make(map[int64]chan rpcResult),
		turns:    make(map[string]*turnSubscription),
		readDone: make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// PID returns the OS process ID of the managed `codex app-server` child process,
// or 0 when running over in-memory pipes.
func (c *AppServerClient) PID() int {
	if c.cmd != nil && c.cmd.Process != nil {
		return c.cmd.Process.Pid
	}
	return 0
}

// ServerInfo returns a copy of the InitializeResponse returned during handshake.
func (c *AppServerClient) ServerInfo() *InitializeResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.serverInfo == nil {
		return nil
	}
	cp := *c.serverInfo
	return &cp
}

// BlockedApprovals returns a snapshot of all server-initiated approval/mutation
// requests rejected by this client.
func (c *AppServerClient) BlockedApprovals() []BlockedApprovalAttempt {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]BlockedApprovalAttempt, len(c.blockedApprovals))
	copy(out, c.blockedApprovals)
	return out
}

// Initialize performs the v1 `initialize` request followed by the `initialized` notification.
func (c *AppServerClient) Initialize(ctx context.Context) (*InitializeResponse, error) {
	params := InitializeParams{
		ClientInfo: ClientInfo{
			Name:    c.opts.ClientName,
			Title:   "Restate Looper",
			Version: c.opts.ClientVersion,
		},
		Capabilities: &InitializeCapabilities{
			ExperimentalAPI: true, // needed to select a permission profile
		},
	}
	var resp InitializeResponse
	if err := c.call(ctx, MethodInitialize, params, &resp); err != nil {
		return nil, fmt.Errorf("codex initialize: %w", err)
	}
	if err := c.notify(MethodInitialized, nil); err != nil {
		return nil, fmt.Errorf("codex initialized notification: %w", err)
	}
	c.mu.Lock()
	cp := resp
	c.serverInfo = &cp
	c.mu.Unlock()
	return &resp, nil
}

// ListThreads invokes the non-LLM `thread/list` RPC.
func (c *AppServerClient) ListThreads(ctx context.Context, limit int) (*ThreadListResponse, error) {
	var resp ThreadListResponse
	if err := c.call(ctx, MethodThreadList, ThreadListParams{Limit: limit}, &resp); err != nil {
		return nil, fmt.Errorf("codex thread/list: %w", err)
	}
	return &resp, nil
}

// StartThread creates a new isolated thread on the shared app-server process.
// It always enforces read-only sandbox, untrusted approval policy, user approvals
// reviewer (routing all escalations to our fail-closed handler), and ephemeral mode.
func (c *AppServerClient) StartThread(ctx context.Context, params ThreadStartParams) (*ThreadStartResponse, error) {
	// Hard fail-closed enforcement: read-only review mode can never be escalated.
	params.Permissions = checkoutOnly
	params.ApprovalPolicy = ApprovalUntrusted
	params.ApprovalsReviewer = ReviewerUser
	if params.Ephemeral == nil {
		ephemeral := true
		params.Ephemeral = &ephemeral
	}

	var resp ThreadStartResponse
	if err := c.call(ctx, MethodThreadStart, params, &resp); err != nil {
		return nil, fmt.Errorf("codex thread/start: %w", err)
	}
	if resp.Thread.ID == "" {
		return nil, errors.New("codex thread/start returned empty thread id")
	}
	return &resp, nil
}

// UnsubscribeThread unloads a finished thread from the shared app-server memory.
func (c *AppServerClient) UnsubscribeThread(ctx context.Context, threadID string) error {
	if threadID == "" {
		return nil
	}
	return c.call(ctx, MethodThreadUnsubscribe, ThreadUnsubscribeParams{ThreadID: threadID}, nil)
}

// StartTurn runs a single turn on threadID, streaming notifications concurrently
// alongside any other active threads on this shared AppServerClient, enforcing
// readOnly sandbox policy with networkAccess=false, and waiting for `turn/completed`.
func (c *AppServerClient) StartTurn(ctx context.Context, threadID, prompt string, opts TurnOptions) (*TurnResult, error) {
	if threadID == "" {
		return nil, errors.New("threadID is required")
	}

	sub := newTurnSubscription(threadID, opts.OnDelta)
	sub.readRoot = opts.ReadRoot
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("codex app-server client is closed")
	}
	if _, exists := c.turns[threadID]; exists {
		c.mu.Unlock()
		return nil, fmt.Errorf("thread %q already has an active turn", threadID)
	}
	c.turns[threadID] = sub
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		if c.turns[threadID] == sub {
			delete(c.turns, threadID)
		}
		c.mu.Unlock()
	}()

	params := TurnStartParams{
		ThreadID:          threadID,
		Input:             []UserInput{NewTextInput(prompt)},
		Cwd:               opts.Cwd,
		Model:             opts.Model,
		ApprovalPolicy:    ApprovalUntrusted,
		ApprovalsReviewer: ReviewerUser,
		Permissions:       checkoutOnly,
		OutputSchema:      opts.OutputSchema,
	}

	var startResp TurnStartResponse
	if err := c.call(ctx, MethodTurnStart, params, &startResp); err != nil {
		return nil, fmt.Errorf("codex turn/start: %w", err)
	}

	sub.mu.Lock()
	if sub.turnID == "" {
		sub.turnID = startResp.Turn.ID
	}
	sub.trace = append(sub.trace, fmt.Sprintf("-> %s (thread=%s)", MethodTurnStart, threadID), fmt.Sprintf("<- %s (turn=%s status=%s)", MethodTurnStart, startResp.Turn.ID, startResp.Turn.Status))
	sub.mu.Unlock()

	// If server synchronously returned a terminal turn status, finish immediately.
	if startResp.Turn.Status == TurnStatusCompleted || startResp.Turn.Status == TurnStatusFailed || startResp.Turn.Status == TurnStatusInterrupted {
		sub.finish(startResp.Turn)
	}

	select {
	case turn, ok := <-sub.done:
		if !ok && turn.ID == "" {
			return nil, fmt.Errorf("codex app-server closed before turn %s completed: %w", startResp.Turn.ID, c.getReadErr())
		}
		return buildTurnResult(sub, startResp.Turn.ID, turn), nil
	case <-ctx.Done():
		// Best-effort interrupt before returning context error.
		intCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = c.call(intCtx, MethodTurnInterrupt, TurnInterruptParams{
			ThreadID: threadID,
			TurnID:   startResp.Turn.ID,
		}, nil)
		cancel()
		return nil, ctx.Err()
	case <-c.readDone:
		return nil, fmt.Errorf("codex app-server disconnected during turn %s: %w", startResp.Turn.ID, c.getReadErr())
	}
}

func buildTurnResult(sub *turnSubscription, fallbackTurnID string, turn Turn) *TurnResult {
	sub.mu.Lock()
	defer sub.mu.Unlock()

	turnID := turn.ID
	if turnID == "" {
		turnID = sub.turnID
	}
	if turnID == "" {
		turnID = fallbackTurnID
	}

	text := sub.deltaBuf.String()
	if strings.TrimSpace(text) == "" {
		// Fallback to completed agentMessage items from item/completed or turn.items.
		if len(sub.completedItems) > 0 {
			text = strings.Join(sub.completedItems, "\n")
		} else {
			var parts []string
			for _, item := range turn.Items {
				if item.Type == "agentMessage" && item.Text != "" {
					parts = append(parts, item.Text)
				}
			}
			text = strings.Join(parts, "\n")
		}
	}

	deltas := make([]string, len(sub.deltas))
	copy(deltas, sub.deltas)

	blocked := make([]BlockedApprovalAttempt, len(sub.blockedApprovals))
	copy(blocked, sub.blockedApprovals)

	var usage *ThreadTokenUsage
	if sub.tokenUsage != nil {
		cp := *sub.tokenUsage
		usage = &cp
	}

	turnErr := turn.Error
	if turnErr == nil {
		turnErr = sub.lastErr
	}

	trace := make([]string, len(sub.trace))
	copy(trace, sub.trace)
	if len(sub.deltas) > 0 {
		trace = append(trace, fmt.Sprintf("<- %s (x%d, %d bytes)", NotifAgentMessageDelta, len(sub.deltas), sub.deltaBuf.Len()))
	}
	trace = append(trace, fmt.Sprintf("<- %s (turn=%s status=%s)", NotifTurnCompleted, turnID, turn.Status))

	return &TurnResult{
		ThreadID:         sub.threadID,
		TurnID:           turnID,
		Status:           turn.Status,
		Text:             text,
		Deltas:           deltas,
		TokenUsage:       usage,
		BlockedApprovals: blocked,
		ProtocolTrace:    trace,
		Error:            turnErr,
	}
}

// Close shuts down the shared `codex app-server` cleanly, closing stdin and waiting
// up to ShutdownTimeout before force-killing the child process group.
func (c *AppServerClient) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()

		if c.stdin != nil {
			_ = c.stdin.Close()
		}

		if c.cmd != nil && c.cmd.Process != nil {
			waitCh := make(chan error, 1)
			go func() {
				waitCh <- c.cmd.Wait()
			}()

			select {
			case err := <-waitCh:
				// Process exited cleanly after EOF on stdin.
				if err != nil {
					var exitErr *exec.ExitError
					if !errors.As(err, &exitErr) {
						c.closeErr = err
					}
				}
			case <-time.After(c.opts.ShutdownTimeout):
				// Escalate to SIGTERM then SIGKILL on the entire process group.
				pid := c.cmd.Process.Pid
				_ = syscall.Kill(-pid, syscall.SIGTERM)
				select {
				case <-waitCh:
				case <-time.After(1 * time.Second):
					_ = syscall.Kill(-pid, syscall.SIGKILL)
					<-waitCh
				}
			}
		}

		if c.stdout != nil {
			_ = c.stdout.Close()
		}

		<-c.readDone
		c.wg.Wait()
	})
	return c.closeErr
}

func (c *AppServerClient) getReadErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.readErr != nil {
		return c.readErr
	}
	return io.EOF
}

func (c *AppServerClient) call(ctx context.Context, method string, params any, out any) error {
	id := c.nextID.Add(1)
	ch := make(chan rpcResult, 1)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("codex app-server client is closed")
	}
	c.pending[id] = ch
	c.mu.Unlock()

	req := jsonRPCRequest{
		ID:     id,
		Method: method,
		Params: params,
	}
	if err := c.writeJSON(req); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	select {
	case res := <-ch:
		if res.err != nil {
			return res.err
		}
		if out != nil && len(res.raw) > 0 && string(res.raw) != "null" {
			if err := json.Unmarshal(res.raw, out); err != nil {
				return fmt.Errorf("decode %s response: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case <-c.readDone:
		return fmt.Errorf("%s aborted: %w", method, c.getReadErr())
	}
}

func (c *AppServerClient) notify(method string, params any) error {
	return c.writeJSON(jsonRPCNotification{
		Method: method,
		Params: params,
	})
}

func (c *AppServerClient) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.stdin.Write(data)
	return err
}

func (c *AppServerClient) readLoop() {
	defer close(c.readDone)

	reader := bufio.NewReaderSize(c.stdout, 256*1024)
	for {
		line, err := reader.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			c.dispatchLine(line)
		}
		if err != nil {
			c.failAllPending(err)
			return
		}
	}
}

func (c *AppServerClient) failAllPending(err error) {
	c.mu.Lock()
	if c.readErr == nil {
		c.readErr = err
	}
	pending := c.pending
	c.pending = make(map[int64]chan rpcResult)
	turns := c.turns
	c.turns = make(map[string]*turnSubscription)
	c.mu.Unlock()

	for _, ch := range pending {
		ch <- rpcResult{err: err}
	}
	for _, sub := range turns {
		sub.doneOnce.Do(func() {
			close(sub.done)
		})
	}
}

func (c *AppServerClient) dispatchLine(line []byte) {
	var msg rawIncomingMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		return
	}

	hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
	hasMethod := msg.Method != ""

	switch {
	case hasID && hasMethod:
		// Server-initiated JSON-RPC request (e.g., approval, elicitation, dynamic tool call).
		// Handle asynchronously so sending the denial never stalls the read loop.
		c.wg.Add(1)
		go func(id json.RawMessage, method string, params json.RawMessage) {
			defer c.wg.Done()
			c.handleServerRequest(id, method, params)
		}(append(json.RawMessage(nil), msg.ID...), msg.Method, append(json.RawMessage(nil), msg.Params...))

	case hasID && !hasMethod:
		// Response to a client request.
		var id int64
		if err := json.Unmarshal(msg.ID, &id); err != nil {
			return
		}
		c.mu.Lock()
		ch, ok := c.pending[id]
		if ok {
			delete(c.pending, id)
		}
		c.mu.Unlock()
		if !ok {
			return
		}
		if msg.Error != nil {
			ch <- rpcResult{err: msg.Error}
		} else {
			ch <- rpcResult{raw: msg.Result}
		}

	case !hasID && hasMethod:
		// Server notification.
		c.handleNotification(msg.Method, msg.Params)
	}
}

func (c *AppServerClient) handleNotification(method string, params json.RawMessage) {
	switch method {
	case NotifTurnStarted:
		var n TurnLifecycleNotification
		if err := json.Unmarshal(params, &n); err != nil {
			return
		}
		if sub := c.getTurnSub(n.ThreadID); sub != nil {
			sub.mu.Lock()
			if sub.turnID == "" && n.Turn.ID != "" {
				sub.turnID = n.Turn.ID
			}
			sub.trace = append(sub.trace, fmt.Sprintf("<- %s (turn=%s)", NotifTurnStarted, n.Turn.ID))
			sub.mu.Unlock()
		}

	case NotifAgentMessageDelta:
		var n AgentMessageDeltaNotification
		if err := json.Unmarshal(params, &n); err != nil {
			return
		}
		if sub := c.getTurnSub(n.ThreadID); sub != nil {
			sub.mu.Lock()
			if sub.turnID == "" && n.TurnID != "" {
				sub.turnID = n.TurnID
			}
			sub.deltas = append(sub.deltas, n.Delta)
			sub.deltaBuf.WriteString(n.Delta)
			cb := sub.onDelta
			sub.mu.Unlock()
			if cb != nil {
				cb(n.Delta)
			}
		}

	case NotifItemCompleted:
		var n ItemLifecycleNotification
		if err := json.Unmarshal(params, &n); err != nil {
			return
		}
		if n.Item.Type == "agentMessage" && n.Item.Text != "" {
			if sub := c.getTurnSub(n.ThreadID); sub != nil {
				sub.mu.Lock()
				sub.completedItems = append(sub.completedItems, n.Item.Text)
				sub.mu.Unlock()
			}
		}

	case NotifThreadTokenUsageUpdated:
		var n ThreadTokenUsageUpdatedNotification
		if err := json.Unmarshal(params, &n); err != nil {
			return
		}
		if sub := c.getTurnSub(n.ThreadID); sub != nil {
			sub.mu.Lock()
			cp := n.TokenUsage
			sub.tokenUsage = &cp
			sub.trace = append(sub.trace, fmt.Sprintf("<- %s (total=%d)", NotifThreadTokenUsageUpdated, n.TokenUsage.Total.TotalTokens))
			sub.mu.Unlock()
		}

	case NotifError:
		var n ErrorNotification
		if err := json.Unmarshal(params, &n); err != nil {
			return
		}
		if sub := c.getTurnSub(n.ThreadID); sub != nil {
			sub.mu.Lock()
			cp := n.Error
			sub.lastErr = &cp
			sub.mu.Unlock()
		}

	case NotifTurnCompleted:
		var n TurnLifecycleNotification
		if err := json.Unmarshal(params, &n); err != nil {
			return
		}
		if sub := c.getTurnSub(n.ThreadID); sub != nil {
			sub.finish(n.Turn)
		}
	}
}

func (c *AppServerClient) getTurnSub(threadID string) *turnSubscription {
	if threadID == "" {
		return nil
	}
	c.mu.Lock()
	sub := c.turns[threadID]
	c.mu.Unlock()
	return sub
}

// handleServerRequest implements the fail-closed bidirectional approval boundary.
// In read-only review mode, EVERY command execution, file change, permission grant,
// patch approval, MCP elicitation, user input, or dynamic tool request is rejected
// using the exact codex-cli 0.177.3 response shape and logged as a blocked attempt.
func (c *AppServerClient) handleServerRequest(id json.RawMessage, method string, params json.RawMessage) {
	var extracted approvalParamsExtract
	_ = json.Unmarshal(params, &extracted)

	threadID := extracted.ThreadID
	if threadID == "" {
		threadID = extracted.ConversationID
	}
	itemID := extracted.ItemID
	if itemID == "" {
		itemID = extracted.CallID
	}
	cmdStr := formatCommandField(extracted.Command)
	if cmdStr == "" && extracted.Tool != "" {
		cmdStr = "tool:" + extracted.Tool
	}
	if cmdStr == "" && extracted.ServerName != "" {
		cmdStr = "mcp:" + extracted.ServerName
	}
	if cmdStr == "" && extracted.GrantRoot != "" {
		cmdStr = "write:" + extracted.GrantRoot
	}

	if method == ServerReqCommandExecutionApproval && (extracted.Kind == "" || extracted.Kind == "command") &&
		(len(extracted.Network) == 0 || string(extracted.Network) == "null") {
		if sub := c.getTurnSub(threadID); sub != nil && readsOnlyInside(sub.readRoot, extracted.Cwd, cmdStr, extracted.CommandActions) {
			_ = c.writeJSON(jsonRPCResponseOut{ID: id, Result: simpleDecisionResponse{Decision: "accept"}})
			return
		}
	}

	attempt := BlockedApprovalAttempt{
		Timestamp: time.Now().UTC(),
		Method:    method,
		ThreadID:  threadID,
		TurnID:    extracted.TurnID,
		ItemID:    itemID,
		Command:   cmdStr,
		Reason:    extracted.Reason,
	}

	var resp any
	var sendErr *JSONRPCErrorBody

	switch method {
	case ServerReqCommandExecutionApproval, ServerReqFileChangeApproval:
		attempt.Decision = "decline"
		resp = simpleDecisionResponse{Decision: "decline"}

	case ServerReqPermissionsApproval:
		attempt.Decision = "deny_empty_permissions"
		resp = permissionsDenyResponse{Permissions: map[string]any{}}

	case ServerReqApplyPatchApproval, ServerReqExecCommandApproval:
		attempt.Decision = "denied"
		var d legacyReviewDecisionResponse
		d.Decision.Denied.Rejection = "read-only shadow review mode: mutation and command execution are forbidden"
		resp = d

	case ServerReqMcpElicitation:
		attempt.Decision = "decline"
		resp = mcpElicitationDenyResponse{Action: "decline"}

	case ServerReqToolUserInput:
		attempt.Decision = "empty_answers"
		resp = userInputDenyResponse{Answers: map[string]any{}}

	case ServerReqDynamicToolCall:
		attempt.Decision = "error_disabled"
		resp = dynamicToolDenyResponse{ErrorMessage: "read-only shadow review mode: dynamic tool calls are disabled"}

	default:
		attempt.Decision = "rpc_error_rejected"
		sendErr = &JSONRPCErrorBody{
			Code:    -32601,
			Message: fmt.Sprintf("server request %q rejected by fail-closed read-only policy", method),
		}
	}

	// Record audit entry on both client and matching active turn.
	c.mu.Lock()
	c.blockedApprovals = append(c.blockedApprovals, attempt)
	sub := c.turns[threadID]
	cb := c.opts.OnApprovalBlocked
	c.mu.Unlock()

	if sub != nil {
		sub.mu.Lock()
		sub.blockedApprovals = append(sub.blockedApprovals, attempt)
		sub.trace = append(sub.trace, fmt.Sprintf("<- serverReq:%s -> %s", method, attempt.Decision))
		sub.mu.Unlock()
	}
	if cb != nil {
		cb(attempt)
	}

	if sendErr != nil {
		_ = c.writeJSON(jsonRPCErrorOut{ID: id, Error: *sendErr})
		return
	}
	_ = c.writeJSON(jsonRPCResponseOut{ID: id, Result: resp})
}

func formatCommandField(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var arr []string
	if err := json.Unmarshal(raw, &arr); err == nil {
		return strings.Join(arr, " ")
	}
	return string(raw)
}

// CodexReviewExecutor wraps one shared AppServerClient to implement ReviewExecutor.
type CodexReviewExecutor struct {
	Client      *AppServerClient
	PoliciesDir string
	Model       string
}

var _ ReviewExecutor = (*CodexReviewExecutor)(nil)

// reviewTimeout is far above a normal review (about a minute) and only catches a dead session.
const reviewTimeout = 15 * time.Minute

// ReviewPR runs a read-only review turn on a fresh ephemeral thread hosted by the
// shared AppServerClient, parses the structured ReviewReport, and unsubscribes the thread.
func (e *CodexReviewExecutor) ReviewPR(ctx context.Context, req ReviewRequest) (*ReviewReport, error) {
	if e.Client == nil {
		return nil, errors.New("CodexReviewExecutor.Client is nil")
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, reviewTimeout)
	defer cancel()

	policiesDir := req.PoliciesDir
	if policiesDir == "" {
		policiesDir = e.PoliciesDir
	}
	model := req.Model
	if model == "" {
		model = e.Model
	}

	sysInstructions := LoadSystemInstructions(policiesDir)
	ephemeral := true
	threadResp, err := e.Client.StartThread(ctx, ThreadStartParams{
		Cwd:                   req.WorktreePath,
		ApprovalPolicy:        ApprovalUntrusted,
		ApprovalsReviewer:     ReviewerUser,
		DeveloperInstructions: sysInstructions,
		Ephemeral:             &ephemeral,
		Model:                 model,
	})
	if err != nil {
		return nil, err
	}
	threadID := threadResp.Thread.ID
	defer func() {
		unsubCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = e.Client.UnsubscribeThread(unsubCtx, threadID)
		cancel()
	}()

	ask := func(prompt string) (*TurnResult, error) {
		res, err := e.Client.StartTurn(ctx, threadID, prompt, TurnOptions{
			Cwd:          req.WorktreePath,
			Model:        model,
			OutputSchema: reviewSchema,
			ReadRoot:     req.WorktreePath,
		})
		if err != nil {
			return nil, err
		}
		if res.Status != TurnStatusCompleted {
			msg := fmt.Sprintf("codex review turn ended as %q", res.Status)
			if res.Error != nil && res.Error.Message != "" {
				msg = res.Error.Message
			}
			return nil, fmt.Errorf("%s (thread=%s turn=%s)", msg, res.ThreadID, res.TurnID)
		}
		return res, nil
	}
	turnRes, err := ask(BuildReviewPrompt(req))
	if err != nil {
		return nil, err
	}
	// Whoever finds a problem tends to think it must be fixed. With something to weigh, the
	// model looks again as the maintainer and decides what is worth holding the merge for.
	if first := ParseReviewReportJSON(turnRes.Text, req); len(first.Findings) > 0 {
		if settle, rerr := os.ReadFile(filepath.Join(policiesDir, "settle.md")); rerr == nil {
			blocked, trace := turnRes.BlockedApprovals, turnRes.ProtocolTrace
			if turnRes, err = ask(string(settle)); err != nil {
				return nil, err
			}
			turnRes.BlockedApprovals = append(blocked, turnRes.BlockedApprovals...)
			turnRes.ProtocolTrace = append(trace, turnRes.ProtocolTrace...)
		}
	}

	report := ParseReviewReportJSON(turnRes.Text, req)
	report.Executor = "codex-app-server"
	report.ProtocolVersion = PinnedCodexVersion
	if info := e.Client.ServerInfo(); info != nil {
		report.CodexHandshake = info
		if info.UserAgent != "" {
			report.ProtocolVersion = info.UserAgent
		}
	}
	report.ThreadID = turnRes.ThreadID
	report.TurnID = turnRes.TurnID
	report.BlockedApprovals = turnRes.BlockedApprovals
	trace := make([]string, 0, len(turnRes.ProtocolTrace)+3)
	trace = append(trace, fmt.Sprintf("-> %s (permissions=%s approvalPolicy=%s approvalsReviewer=%s)", MethodThreadStart, checkoutOnly, ApprovalUntrusted, ReviewerUser))
	trace = append(trace, fmt.Sprintf("<- %s (thread=%s model=%s/%s)", MethodThreadStart, threadID, threadResp.ModelProvider, threadResp.Model))
	trace = append(trace, turnRes.ProtocolTrace...)
	trace = append(trace, fmt.Sprintf("-> %s (thread=%s)", MethodThreadUnsubscribe, threadID))
	report.ProtocolTrace = trace
	if turnRes.TokenUsage != nil {
		report.InputTokens = turnRes.TokenUsage.Total.InputTokens
		report.OutputTokens = turnRes.TokenUsage.Total.OutputTokens
		report.TotalTokens = turnRes.TokenUsage.Total.TotalTokens
	}
	report.DurationMs = time.Since(start).Milliseconds()
	return report, nil
}
