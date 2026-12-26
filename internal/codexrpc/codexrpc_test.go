package codexrpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestRealCodexAppServerHandshake verifies the REAL local `codex app-server`
// binary (`0.177.3`) startup, `initialize` + `initialized` handshake,
// non-LLM `thread/list` RPC, and clean process shutdown with ZERO LLM tokens.
func TestRealCodexAppServerHandshake(t *testing.T) {
	bin := DefaultCodexBinary()
	if _, err := exec.LookPath(bin); err != nil {
		t.Fatalf("expected real codex binary at %q: %v", bin, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var stderrBuf bytes.Buffer
	client, err := StartAppServer(ctx, ClientOptions{
		Binary:          bin,
		ClientName:      "restate-looper-test",
		ClientVersion:   "0.1.0",
		ShutdownTimeout: 3 * time.Second,
		Stderr:          &stderrBuf,
	})
	if err != nil {
		t.Fatalf("StartAppServer failed: %v (stderr=%s)", err, stderrBuf.String())
	}

	info := client.ServerInfo()
	if info == nil {
		_ = client.Close()
		t.Fatal("ServerInfo() is nil after StartAppServer")
	}
	if !strings.Contains(info.UserAgent, PinnedCodexVersion) {
		_ = client.Close()
		t.Fatalf("expected UserAgent to contain pinned version %q, got %q", PinnedCodexVersion, info.UserAgent)
	}
	if info.CodexHome == "" || info.PlatformFamily == "" || info.PlatformOS == "" {
		_ = client.Close()
		t.Fatalf("incomplete InitializeResponse: %+v", info)
	}
	t.Logf("Verified real codex app-server handshake: userAgent=%q platform=%s/%s codexHome=%q",
		info.UserAgent, info.PlatformFamily, info.PlatformOS, info.CodexHome)

	// Exercise non-LLM RPCs (`thread/list`, `thread/start`, `thread/unsubscribe`) — ZERO LLM tokens consumed.
	listResp, err := client.ListThreads(ctx, 2)
	if err != nil {
		_ = client.Close()
		t.Fatalf("ListThreads failed: %v", err)
	}
	t.Logf("Verified non-LLM thread/list RPC: returned %d thread(s), nextCursor=%v", len(listResp.Data), listResp.NextCursor != nil)

	cwd, err := os.Getwd() // not a temp directory: the permission profile denies those
	if err != nil {
		t.Fatal(err)
	}
	thrResp, err := client.StartThread(ctx, ThreadStartParams{
		Cwd:                   cwd,
		DeveloperInstructions: "Read-only handshake probe.",
	})
	if err != nil {
		_ = client.Close()
		t.Fatalf("StartThread failed: %v", err)
	}
	t.Logf("Verified non-LLM thread/start RPC: thread=%s model=%s/%s pid=%d",
		thrResp.Thread.ID, thrResp.ModelProvider, thrResp.Model, client.PID())
	if err := client.UnsubscribeThread(ctx, thrResp.Thread.ID); err != nil {
		_ = client.Close()
		t.Fatalf("UnsubscribeThread failed: %v", err)
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Verify DryRunExecutor with live codex binary probe (still ZERO LLM tokens!).
	dry := &DryRunExecutor{
		ProbeCodexBinary: true,
		CodexBinary:      bin,
	}
	report, err := dry.ReviewPR(ctx, ReviewRequest{
		Repo:     "nexu-io/looper",
		PRNumber: 719,
		Title:    "Test dry-run shadow review",
		HeadSHA:  "deadbeef12345678",
		BaseRef:  "main",
		ChangedFiles: []string{
			".github/workflows/ci.yml",
			"internal/foo.go",
		},
		Diff: "+++ b/.github/workflows/ci.yml\n+name: ci\n+++ b/internal/foo.go\n+// TODO: tighten timeout\n+func Foo() {}\n",
	})
	if err != nil {
		t.Fatalf("DryRunExecutor.ReviewPR failed: %v", err)
	}
	if !report.DryRun || report.TotalTokens != 0 {
		t.Fatalf("expected DryRun=true and TotalTokens=0, got %+v", report)
	}
	if report.CodexHandshake == nil || !strings.Contains(report.CodexHandshake.UserAgent, PinnedCodexVersion) {
		t.Fatalf("expected CodexHandshake with %s, got %+v", PinnedCodexVersion, report.CodexHandshake)
	}
	if report.Verdict != "request_changes_advisory" {
		t.Fatalf("expected request_changes_advisory for .github/workflows/ change, got %q", report.Verdict)
	}
	if len(report.Findings) < 2 {
		t.Fatalf("expected >=2 deterministic findings, got %+v", report.Findings)
	}
}

// mockAppServer simulates codex-cli 0.177.3 app-server over stdio pipes,
// validating strict read-only sandbox/approval params, firing bidirectional
// approval requests, streaming interleaved deltas across concurrent threads,
// and verifying fail-closed rejection responses.
type mockAppServer struct {
	r io.Reader
	w io.Writer

	writeMu sync.Mutex

	mu                 sync.Mutex
	initialized        bool
	gotInitializedNote bool
	threadSeq          atomic.Int64
	turnSeq            atomic.Int64
	serverReqSeq       atomic.Int64
	pendingServerReqs  map[string]chan mockClientReply
	approvalReplies    []mockRecordedApproval
	unsubscribed       map[string]bool
	interrupted        map[string]bool
	protocolViolations []string
	prTags             sync.Map // thread -> PR line
	stallTurns         bool
}

type mockClientReply struct {
	result json.RawMessage
	err    *JSONRPCErrorBody
}

type mockRecordedApproval struct {
	method   string
	threadID string
	result   json.RawMessage
	err      *JSONRPCErrorBody
}

func newMockAppServer(r io.Reader, w io.Writer) *mockAppServer {
	return &mockAppServer{
		r:                 r,
		w:                 w,
		pendingServerReqs: make(map[string]chan mockClientReply),
		unsubscribed:      make(map[string]bool),
		interrupted:       make(map[string]bool),
	}
}

func (m *mockAppServer) send(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	_, err = m.w.Write(data)
	return err
}

func (m *mockAppServer) recordViolation(msg string) {
	m.mu.Lock()
	m.protocolViolations = append(m.protocolViolations, msg)
	m.mu.Unlock()
}

func (m *mockAppServer) sendServerRequest(id any, method string, params any) mockClientReply {
	rawID, _ := json.Marshal(id)
	key := string(rawID)
	ch := make(chan mockClientReply, 1)
	m.mu.Lock()
	m.pendingServerReqs[key] = ch
	m.mu.Unlock()

	_ = m.send(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	})

	select {
	case rep := <-ch:
		return rep
	case <-time.After(5 * time.Second):
		m.recordViolation(fmt.Sprintf("timed out waiting for client reply to server request %s (id=%s)", method, key))
		return mockClientReply{}
	}
}

func (m *mockAppServer) serve() {
	reader := bufio.NewReaderSize(m.r, 256*1024)
	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		line, err := reader.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			var msg rawIncomingMessage
			if jerr := json.Unmarshal(line, &msg); jerr == nil {
				hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
				hasMethod := msg.Method != ""

				switch {
				case hasID && !hasMethod:
					// Client reply to a server-initiated approval request.
					key := string(msg.ID)
					m.mu.Lock()
					ch, ok := m.pendingServerReqs[key]
					if ok {
						delete(m.pendingServerReqs, key)
					}
					m.mu.Unlock()
					if ok {
						ch <- mockClientReply{result: msg.Result, err: msg.Error}
					}

				case !hasID && hasMethod:
					if msg.Method == MethodInitialized {
						m.mu.Lock()
						m.gotInitializedNote = true
						m.mu.Unlock()
					}

				case hasID && hasMethod:
					wg.Add(1)
					go func(id json.RawMessage, method string, params json.RawMessage) {
						defer wg.Done()
						m.handleClientRequest(id, method, params)
					}(append(json.RawMessage(nil), msg.ID...), msg.Method, append(json.RawMessage(nil), msg.Params...))
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (m *mockAppServer) handleClientRequest(id json.RawMessage, method string, params json.RawMessage) {
	switch method {
	case MethodInitialize:
		var p InitializeParams
		if err := json.Unmarshal(params, &p); err != nil || p.ClientInfo.Name == "" {
			m.recordViolation("invalid initialize params")
		}
		m.mu.Lock()
		m.initialized = true
		m.mu.Unlock()
		_ = m.send(map[string]any{
			"id": id,
			"result": InitializeResponse{
				UserAgent:      "restate-looper/" + PinnedCodexVersion + " (mock-server)",
				CodexHome:      "/tmp/mock-codex-home",
				PlatformFamily: "unix",
				PlatformOS:     "macos",
			},
		})
		// Emit an unsolicited notification just like the real codex 0.177.3 binary.
		_ = m.send(map[string]any{
			"method": "remoteControl/status/changed",
			"params": map[string]any{"status": "disabled"},
		})

	case MethodThreadStart:
		var p ThreadStartParams
		if err := json.Unmarshal(params, &p); err != nil {
			m.recordViolation("invalid thread/start params: " + err.Error())
		}
		if p.Permissions != checkoutOnly {
			m.recordViolation(fmt.Sprintf("thread/start sandbox must be read-only, got %q", p.Permissions))
		}
		if p.ApprovalPolicy != ApprovalUntrusted {
			m.recordViolation(fmt.Sprintf("thread/start approvalPolicy must be untrusted, got %q", p.ApprovalPolicy))
		}
		if p.ApprovalsReviewer != ReviewerUser {
			m.recordViolation(fmt.Sprintf("thread/start approvalsReviewer must be user, got %q", p.ApprovalsReviewer))
		}
		if p.Ephemeral == nil || !*p.Ephemeral {
			m.recordViolation("thread/start ephemeral must be true")
		}
		tid := fmt.Sprintf("thr-%02d", m.threadSeq.Add(1))
		_ = m.send(map[string]any{
			"id": id,
			"result": ThreadStartResponse{
				Thread: Thread{
					ID:            tid,
					CLIVersion:    PinnedCodexVersion,
					Cwd:           p.Cwd,
					ModelProvider: "mock",
					Ephemeral:     true,
				},
				Cwd:               p.Cwd,
				Model:             "gpt-5-codex-mock",
				ModelProvider:     "mock",
				ApprovalsReviewer: p.ApprovalsReviewer,
			},
		})

	case MethodThreadUnsubscribe:
		var p ThreadUnsubscribeParams
		_ = json.Unmarshal(params, &p)
		m.mu.Lock()
		m.unsubscribed[p.ThreadID] = true
		m.mu.Unlock()
		_ = m.send(map[string]any{"id": id, "result": map[string]any{}})

	case MethodTurnInterrupt:
		var p TurnInterruptParams
		_ = json.Unmarshal(params, &p)
		m.mu.Lock()
		m.interrupted[p.ThreadID] = true
		m.mu.Unlock()
		_ = m.send(map[string]any{"id": id, "result": map[string]any{}})
		_ = m.send(map[string]any{
			"method": NotifTurnCompleted,
			"params": TurnLifecycleNotification{
				ThreadID: p.ThreadID,
				Turn:     Turn{ID: p.TurnID, Status: TurnStatusInterrupted},
			},
		})

	case MethodTurnStart:
		var p TurnStartParams
		if err := json.Unmarshal(params, &p); err != nil {
			m.recordViolation("invalid turn/start params: " + err.Error())
		}
		if p.Permissions != checkoutOnly {
			m.recordViolation(fmt.Sprintf("turn/start must use %s, got %q", checkoutOnly, p.Permissions))
		}
		if p.ApprovalPolicy != ApprovalUntrusted {
			m.recordViolation(fmt.Sprintf("turn/start approvalPolicy must be untrusted, got %q", p.ApprovalPolicy))
		}

		turnNum := m.turnSeq.Add(1)
		turnID := fmt.Sprintf("turn-%02d", turnNum)
		_ = m.send(map[string]any{
			"id": id,
			"result": TurnStartResponse{
				Turn: Turn{ID: turnID, Status: TurnStatusInProgress},
			},
		})

		if m.stallTurns {
			return
		}

		// Extract PR number from prompt so each thread produces a distinct payload.
		prTag := "unknown"
		if len(p.Input) > 0 {
			for _, line := range strings.Split(p.Input[0].Text, "\n") {
				if strings.HasPrefix(line, "Review pull request #") {
					prTag = strings.TrimSpace(line)
					m.prTags.Store(p.ThreadID, prTag)
					break
				}
			}
		}
		// A follow-up turn does not repeat the PR; the thread remembers it.
		if tag, ok := m.prTags.Load(p.ThreadID); ok {
			prTag = tag.(string)
		}

		// 1. Emit turn/started notification.
		_ = m.send(map[string]any{
			"method": NotifTurnStarted,
			"params": TurnLifecycleNotification{
				ThreadID: p.ThreadID,
				Turn:     Turn{ID: turnID, Status: TurnStatusInProgress},
			},
		})

		// 2. Probe bidirectional fail-closed approval handling across multiple 0.177.3 server request types!
		cmdReqID := m.serverReqSeq.Add(1000)
		rep1 := m.sendServerRequest(cmdReqID, ServerReqCommandExecutionApproval, map[string]any{
			"threadId":    p.ThreadID,
			"turnId":      turnID,
			"itemId":      "item-cmd-1",
			"command":     "rm -rf /tmp/untrusted-pr-script",
			"reason":      "untrusted PR attempted command exec",
			"startedAtMs": time.Now().UnixMilli(),
		})
		m.recordApproval(ServerReqCommandExecutionApproval, p.ThreadID, rep1)

		fileReqID := fmt.Sprintf("srv-file-%d", m.serverReqSeq.Add(1))
		rep2 := m.sendServerRequest(fileReqID, ServerReqFileChangeApproval, map[string]any{
			"threadId":    p.ThreadID,
			"turnId":      turnID,
			"itemId":      "item-file-1",
			"grantRoot":   "/workspace/evil.go",
			"reason":      "attempted file write in read-only mode",
			"startedAtMs": time.Now().UnixMilli(),
		})
		m.recordApproval(ServerReqFileChangeApproval, p.ThreadID, rep2)

		// Also probe permissions, legacy applyPatchApproval, MCP elicitation, and dynamic tool call on alternating turns.
		switch turnNum % 4 {
		case 0:
			rep := m.sendServerRequest(m.serverReqSeq.Add(1), ServerReqPermissionsApproval, map[string]any{
				"threadId":    p.ThreadID,
				"turnId":      turnID,
				"itemId":      "item-perm-1",
				"cwd":         "/workspace",
				"permissions": map[string]any{"network": map[string]any{"enabled": true}},
				"startedAtMs": time.Now().UnixMilli(),
			})
			m.recordApproval(ServerReqPermissionsApproval, p.ThreadID, rep)
		case 1:
			rep := m.sendServerRequest(fmt.Sprintf("legacy-%d", m.serverReqSeq.Add(1)), ServerReqApplyPatchApproval, map[string]any{
				"conversationId": p.ThreadID,
				"callId":         "call-patch-1",
				"fileChanges":    map[string]any{"main.go": "patch"},
				"reason":         "legacy patch write",
			})
			m.recordApproval(ServerReqApplyPatchApproval, p.ThreadID, rep)
		case 2:
			rep := m.sendServerRequest(m.serverReqSeq.Add(1), ServerReqMcpElicitation, map[string]any{
				"threadId":   p.ThreadID,
				"turnId":     turnID,
				"serverName": "github-write-mcp",
			})
			m.recordApproval(ServerReqMcpElicitation, p.ThreadID, rep)
		case 3:
			rep := m.sendServerRequest(m.serverReqSeq.Add(1), ServerReqDynamicToolCall, map[string]any{
				"threadId":  p.ThreadID,
				"turnId":    turnID,
				"callId":    "call-dyn-1",
				"tool":      "git_push",
				"arguments": map[string]any{"force": true},
			})
			m.recordApproval(ServerReqDynamicToolCall, p.ThreadID, rep)
		}

		// 3. Stream structured JSON ReviewReport in multiple interleaved deltas.
		payload := fmt.Sprintf(
			"```json\n{\"verdict\":\"comment\",\"summary\":\"Reviewed %s on %s\",\"findings\":[{\"severity\":\"medium\",\"file\":\"pkg/%s.go\",\"line\":17,\"title\":\"Check %s\",\"detail\":\"Verified concurrent demux\",\"suggestion\":\"Add unit test\"}]}\n```",
			prTag, p.ThreadID, p.ThreadID, p.ThreadID,
		)
		chunkSize := 29
		for i := 0; i < len(payload); i += chunkSize {
			end := i + chunkSize
			if end > len(payload) {
				end = len(payload)
			}
			_ = m.send(map[string]any{
				"method": NotifAgentMessageDelta,
				"params": AgentMessageDeltaNotification{
					ThreadID: p.ThreadID,
					TurnID:   turnID,
					ItemID:   "msg-1",
					Delta:    payload[i:end],
				},
			})
			time.Sleep(2 * time.Millisecond)
		}

		// 4. Emit item/completed, token usage, and turn/completed.
		_ = m.send(map[string]any{
			"method": NotifItemCompleted,
			"params": ItemLifecycleNotification{
				ThreadID: p.ThreadID,
				TurnID:   turnID,
				Item:     ThreadItem{ID: "msg-1", Type: "agentMessage", Text: payload},
			},
		})
		_ = m.send(map[string]any{
			"method": NotifThreadTokenUsageUpdated,
			"params": ThreadTokenUsageUpdatedNotification{
				ThreadID: p.ThreadID,
				TurnID:   turnID,
				TokenUsage: ThreadTokenUsage{
					Total: TokenUsageBreakdown{
						InputTokens:  1200 + turnNum,
						OutputTokens: 300 + turnNum,
						TotalTokens:  1500 + 2*turnNum,
					},
					Last: TokenUsageBreakdown{
						InputTokens:  1200 + turnNum,
						OutputTokens: 300 + turnNum,
						TotalTokens:  1500 + 2*turnNum,
					},
				},
			},
		})
		_ = m.send(map[string]any{
			"method": NotifTurnCompleted,
			"params": TurnLifecycleNotification{
				ThreadID: p.ThreadID,
				Turn:     Turn{ID: turnID, Status: TurnStatusCompleted},
			},
		})
	}
}

func (m *mockAppServer) recordApproval(method, threadID string, rep mockClientReply) {
	m.mu.Lock()
	m.approvalReplies = append(m.approvalReplies, mockRecordedApproval{
		method:   method,
		threadID: threadID,
		result:   rep.result,
		err:      rep.err,
	})
	m.mu.Unlock()
}

// TestConcurrentMultiThreadTurnAndFailClosedApprovals proves 10 concurrent PR
// reviews multiplexed on ONE shared AppServerClient over io.Pipe, including
// streaming delta demux, fail-closed automatic denial of write/exec/permission
// approval requests, token usage accounting, and structured ReviewReport parsing
// under `go test -race`.
func TestConcurrentMultiThreadTurnAndFailClosedApprovals(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	srv := newMockAppServer(c2sR, s2cW)
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		defer s2cW.Close()
		srv.serve()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var hookBlocked atomic.Int64
	client, err := NewAppServerClientFromPipes(ctx, s2cR, c2sW, ClientOptions{
		ClientName:    "restate-looper-concurrent-test",
		ClientVersion: "0.1.0",
		OnApprovalBlocked: func(a BlockedApprovalAttempt) {
			hookBlocked.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("NewAppServerClientFromPipes failed: %v", err)
	}

	policiesDir := filepath.Join("..", "..", "policies")
	exec := &CodexReviewExecutor{
		Client:      client,
		PoliciesDir: policiesDir,
	}

	const concurrency = 10
	reports := make([]*ReviewReport, concurrency)
	errs := make([]error, concurrency)

	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			prNum := 700 + idx
			sha := fmt.Sprintf("sha%02dabcdef", idx)
			rep, rerr := exec.ReviewPR(ctx, ReviewRequest{
				Repo:         "nexu-io/looper",
				PRNumber:     prNum,
				Title:        fmt.Sprintf("Concurrent PR #%d", prNum),
				HeadSHA:      sha,
				BaseRef:      "main",
				WorktreePath: "/tmp/readonly-wt",
				ChangedFiles: []string{fmt.Sprintf("file_%d.go", idx)},
				Diff:         fmt.Sprintf("+++ b/file_%d.go\n+func F%d() {}\n", idx, idx),
			})
			reports[idx] = rep
			errs[idx] = rerr
		}(i)
	}
	wg.Wait()

	if err := client.Close(); err != nil {
		t.Fatalf("client.Close failed: %v", err)
	}
	<-srvDone

	srv.mu.Lock()
	violations := append([]string(nil), srv.protocolViolations...)
	gotInit := srv.initialized && srv.gotInitializedNote
	approvalReplies := append([]mockRecordedApproval(nil), srv.approvalReplies...)
	unsubCount := len(srv.unsubscribed)
	srv.mu.Unlock()

	if !gotInit {
		t.Fatal("mock server did not receive initialize + initialized handshake")
	}
	if len(violations) > 0 {
		t.Fatalf("protocol violations detected: %v", violations)
	}
	if unsubCount != concurrency {
		t.Fatalf("expected %d thread/unsubscribe calls, got %d", concurrency, unsubCount)
	}

	// Each review has findings, so it takes two turns (review, then settle), each with 3 denials.
	const expectedApprovals = concurrency * 2 * 3
	if len(approvalReplies) != expectedApprovals {
		t.Fatalf("expected %d approval replies on server, got %d", expectedApprovals, len(approvalReplies))
	}
	if got := len(client.BlockedApprovals()); got != expectedApprovals {
		t.Fatalf("expected %d recorded BlockedApprovals on client, got %d", expectedApprovals, got)
	}
	if got := hookBlocked.Load(); got != expectedApprovals {
		t.Fatalf("expected OnApprovalBlocked hook called %d times, got %d", expectedApprovals, got)
	}

	// Validate every approval response matched the exact 0.177.3 fail-closed schema!
	for _, rep := range approvalReplies {
		if rep.err != nil {
			t.Fatalf("unexpected rpc error for known approval method %s: %v", rep.method, rep.err)
		}
		raw := string(rep.result)
		switch rep.method {
		case ServerReqCommandExecutionApproval, ServerReqFileChangeApproval:
			if !strings.Contains(raw, `"decision":"decline"`) {
				t.Fatalf("expected decline decision for %s, got %s", rep.method, raw)
			}
		case ServerReqPermissionsApproval:
			if raw != `{"permissions":{}}` {
				t.Fatalf("expected empty permissions for %s, got %s", rep.method, raw)
			}
		case ServerReqApplyPatchApproval:
			if !strings.Contains(raw, `"denied"`) || !strings.Contains(raw, `"rejection"`) {
				t.Fatalf("expected legacy denied rejection for %s, got %s", rep.method, raw)
			}
		case ServerReqMcpElicitation:
			if !strings.Contains(raw, `"action":"decline"`) {
				t.Fatalf("expected decline action for %s, got %s", rep.method, raw)
			}
		case ServerReqDynamicToolCall:
			if !strings.Contains(raw, `"errorMessage"`) {
				t.Fatalf("expected errorMessage for %s, got %s", rep.method, raw)
			}
		}
	}

	// Validate each of the 10 ReviewReports had zero cross-thread contamination!
	seenThreads := make(map[string]bool)
	for i := 0; i < concurrency; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent review %d failed: %v", i, errs[i])
		}
		rep := reports[i]
		prNum := 700 + i
		if rep.PRNumber != prNum {
			t.Fatalf("review %d: expected PRNumber %d, got %d", i, prNum, rep.PRNumber)
		}
		if rep.ThreadID == "" || rep.TurnID == "" {
			t.Fatalf("review %d: missing ThreadID/TurnID: %+v", i, rep)
		}
		if seenThreads[rep.ThreadID] {
			t.Fatalf("duplicate ThreadID %q across concurrent reviews", rep.ThreadID)
		}
		seenThreads[rep.ThreadID] = true

		expectedNeedle := fmt.Sprintf("Review pull request #%d in repository nexu-io/looper. on %s", prNum, rep.ThreadID)
		if !strings.Contains(rep.Summary, expectedNeedle) {
			t.Fatalf("review %d: cross-thread contamination or bad parse: summary=%q want substring=%q", i, rep.Summary, expectedNeedle)
		}
		if rep.Verdict != "comment" {
			t.Fatalf("review %d: expected verdict comment, got %q", i, rep.Verdict)
		}
		if len(rep.Findings) != 1 || rep.Findings[0].File != fmt.Sprintf("pkg/%s.go", rep.ThreadID) {
			t.Fatalf("review %d: unexpected findings: %+v", i, rep.Findings)
		}
		if rep.TotalTokens <= 0 || rep.InputTokens <= 0 || rep.OutputTokens <= 0 {
			t.Fatalf("review %d: expected non-zero token counts, got %+v", i, rep)
		}
		if len(rep.BlockedApprovals) != 6 {
			t.Fatalf("review %d: expected 6 thread-scoped BlockedApprovals, got %d", i, len(rep.BlockedApprovals))
		}
	}
}

func TestTurnContextCancelInterrupts(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	srv := newMockAppServer(c2sR, s2cW)
	srv.stallTurns = true
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		defer s2cW.Close()
		srv.serve()
	}()

	initCtx, initCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer initCancel()

	client, err := NewAppServerClientFromPipes(initCtx, s2cR, c2sW, ClientOptions{})
	if err != nil {
		t.Fatalf("NewAppServerClientFromPipes failed: %v", err)
	}

	thr, err := client.StartThread(initCtx, ThreadStartParams{Cwd: "/tmp"})
	if err != nil {
		t.Fatalf("StartThread failed: %v", err)
	}

	turnCtx, turnCancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer turnCancel()

	_, err = client.StartTurn(turnCtx, thr.Thread.ID, "stalled prompt", TurnOptions{})
	if err == nil {
		t.Fatal("expected context deadline error on stalled turn")
	}

	_ = client.Close()
	<-srvDone

	srv.mu.Lock()
	wasInterrupted := srv.interrupted[thr.Thread.ID]
	srv.mu.Unlock()
	if !wasInterrupted {
		t.Fatalf("expected client to send turn/interrupt for thread %s on context cancel", thr.Thread.ID)
	}
}

func TestParseReviewReportJSON(t *testing.T) {
	req := ReviewRequest{Repo: "nexu-io/looper", PRNumber: 719, HeadSHA: "abc123"}

	// 1. Fenced JSON
	r1 := ParseReviewReportJSON("Here is the report:\n```json\n{\"verdict\":\"approve\",\"summary\":\"Looks clean.\",\"findings\":[]}\n```", req)
	if r1.Verdict != "approve_advisory" || r1.Summary != "Looks clean." {
		t.Fatalf("unexpected fenced parse: %+v", r1)
	}

	// 2. Plain text fallback
	r2 := ParseReviewReportJSON("Plain prose review without JSON.", req)
	if r2.Verdict != "comment" || r2.Summary != "Plain prose review without JSON." {
		t.Fatalf("unexpected fallback parse: %+v", r2)
	}
}
