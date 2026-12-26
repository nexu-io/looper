package restatelooper_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/restatedev/sdk-go/server"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
	"restate-looper/internal/restateobj"
)

func TestE2ERestateLiveServerIdempotencyNoOpAndRateLimiter(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	restateBin := requireRestateServerBin(t)

	// 1. Create a real local bare git repo with refs/pull/719/head so MirrorManager tests real git worktree creation.
	remoteBareDir, headSHA := createFakePRRemoteRepo(t, 719)

	// 2. Create a local mock GitHub REST API server with real ETag / 304 support.
	const prETag = `"etag-pr-719-v1"`
	const diffBody = "diff --git a/internal/infra/github/gateway.go b/internal/infra/github/gateway.go\n--- a/internal/infra/github/gateway.go\n+++ b/internal/infra/github/gateway.go\n@@ -2410,1 +2410,1 @@\n-gh api --slurp\n+gh api --slurp --jq '.[]'\n"
	var ghMetaHits atomic.Int64
	var gh304Hits atomic.Int64

	ghMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			t.Errorf("unexpected mutating GitHub request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/repos/nexu-io/looper/pulls/719":
			if strings.Contains(r.Header.Get("Accept"), "diff") {
				w.Header().Set("ETag", `"etag-diff-719-v1"`)
				if r.Header.Get("If-None-Match") == `"etag-diff-719-v1"` {
					gh304Hits.Add(1)
					w.WriteHeader(http.StatusNotModified)
					return
				}
				w.Header().Set("Content-Type", "text/plain")
				_, _ = io.WriteString(w, diffBody)
				return
			}
			ghMetaHits.Add(1)
			w.Header().Set("ETag", prETag)
			w.Header().Set("Cache-Control", "max-age=0, must-revalidate")
			if r.Header.Get("If-None-Match") == prETag {
				gh304Hits.Add(1)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":        719,
				"title":         "fix: avoid truncated gh output with --jq",
				"body":          "Adds --jq projection to gh api calls.",
				"state":         "open",
				"html_url":      "https://github.com/nexu-io/looper/pull/719",
				"draft":         false,
				"changed_files": 1,
				"additions":     1,
				"deletions":     1,
				"user":          map[string]any{"login": "looper-dev"},
				"head":          map[string]any{"ref": "fix/jq-projection", "sha": headSHA},
				"base":          map[string]any{"ref": "main"},
			})
		case "/repos/nexu-io/looper/pulls/719/files":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"filename":  "internal/infra/github/gateway.go",
					"status":    "modified",
					"additions": 1,
					"deletions": 1,
					"changes":   2,
					"patch":     "@@ -2410,1 +2410,1 @@\n-gh api --slurp\n+gh api --slurp --jq '.[]'",
				},
			})
		case "/repos/nexu-io/looper/pulls/719/comments":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[]`)
		case fmt.Sprintf("/repos/nexu-io/looper/commits/%s/check-runs", headSHA):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"total_count":1,"check_runs":[{"name":"go-test","status":"completed","conclusion":"success"}]}`)
		case "/repos/nexu-io/looper/pulls/720":
			if strings.Contains(r.Header.Get("Accept"), "diff") {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = io.WriteString(w, "diff --git a/.github/workflows/ci.yml b/.github/workflows/ci.yml\n+run: echo pwn\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":        720,
				"title":         "ci: touch workflow",
				"state":         "open",
				"changed_files": 1,
				"user":          map[string]any{"login": "external"},
				"head":          map[string]any{"ref": "ci-edit", "sha": "deadbeef0000720"},
				"base":          map[string]any{"ref": "main"},
			})
		case "/repos/nexu-io/looper/pulls/720/files":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"filename": ".github/workflows/ci.yml", "status": "modified", "additions": 1, "deletions": 0, "changes": 1},
			})
		case "/repos/nexu-io/looper/pulls/720/comments":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[]`)
		case "/repos/nexu-io/looper/commits/deadbeef0000720/check-runs":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"total_count":0,"check_runs":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ghMock.Close()

	// 3. Wire real CodexReviewExecutor against a local mock JSON-RPC 2.0 pipe (0 LLM tokens!)
	// that exercises thread/start, turn/start, fail-closed commandExecution approval denial,
	// streaming deltas, token usage, and structured JSON findings.
	codexClient, stopMockCodex := startMockCodexAppServer(t, ctx)
	defer stopMockCodex()

	codexExec := &codexrpc.CodexReviewExecutor{
		Client:      codexClient,
		PoliciesDir: "policies",
	}

	gh, err := ghclient.NewClient(ctx, ghclient.ClientConfig{
		BaseURL:      ghMock.URL,
		DisableGHCLI: true,
	})
	if err != nil {
		t.Fatalf("ghclient.NewClient: %v", err)
	}

	workDir := t.TempDir()
	mirrors, err := ghclient.NewMirrorManager(ghclient.MirrorConfig{
		BaseDir:   workDir,
		RemoteURL: remoteBareDir,
	})
	if err != nil {
		t.Fatalf("ghclient.NewMirrorManager: %v", err)
	}

	var reviewExecCalls atomic.Int64
	shadowDir := filepath.Join(workDir, "shadow")
	ledger := restateobj.NewItemLedger(restateobj.ItemLedgerConfig{
		Observer:        gh,
		Worktrees:       mirrors,
		Charter:         restateobj.DefaultCharterConfig(),
		PolicyHash:      "policy-e2e-v1",
		ShadowDir:       shadowDir,
		RateLimitBucket: "llm-global",
		RateLimitRequest: restateobj.AcquireReq{
			Tokens:        1,
			Capacity:      10,
			RefillPerHour: 60,
		},
		ReviewFn: func(rctx context.Context, in restateobj.ReviewInput) (*restateobj.ReviewSummary, error) {
			reviewExecCalls.Add(1)
			if in.WorktreePath == "" {
				return nil, fmt.Errorf("expected materialized worktree path")
			}
			if _, err := os.Stat(filepath.Join(in.WorktreePath, "README.md")); err != nil {
				return nil, fmt.Errorf("expected README.md inside read-only worktree: %w", err)
			}
			rep, err := codexExec.ReviewPR(rctx, codexrpc.ReviewRequest{
				Repo:         in.Owner + "/" + in.Repo,
				PRNumber:     in.PRNumber,
				Title:        in.Title,
				Body:         in.Body,
				Author:       in.Author,
				HeadSHA:      in.HeadSHA,
				BaseRef:      in.BaseRef,
				WorktreePath: in.WorktreePath,
				Diff:         in.Diff,
				ChangedFiles: in.ChangedFiles,
				PoliciesDir:  "policies",
			})
			if err != nil {
				return nil, err
			}
			findings := make([]restateobj.ReviewFinding, 0, len(rep.Findings))
			for _, f := range rep.Findings {
				findings = append(findings, restateobj.ReviewFinding{
					Severity:   f.Severity,
					File:       f.File,
					Line:       f.Line,
					Title:      f.Title,
					Detail:     f.Detail,
					Suggestion: f.Suggestion,
				})
			}
			return &restateobj.ReviewSummary{
				Verdict:          rep.Verdict,
				Summary:          rep.Summary,
				Findings:         findings,
				Executor:         rep.Executor,
				InputTokens:      rep.InputTokens,
				OutputTokens:     rep.OutputTokens,
				BlockedApprovals: len(rep.BlockedApprovals),
				CodexVersion:     rep.ProtocolVersion,
				GeneratedAt:      rep.GeneratedAt,
			}, nil
		},
	})
	limiter := restateobj.NewRateLimiter()

	// 4. Start real Restate sdk-go service endpoint + real local restate-server binary.
	ingressURL, stopEnv := startRestateTestEnv(t, ctx, restateBin, ledger, limiter)
	defer stopEnv()

	entityKey := restateobj.BuildEntityKey("nexu-io", "looper", 719)
	escapedKey := url.PathEscape(entityKey)

	ev1 := restateobj.GitHubEvent{
		DeliveryID: "gh-delivery-pr719-1",
		EventType:  "pull_request",
		Action:     "synchronize",
		Owner:      "nexu-io",
		Repo:       "looper",
		PRNumber:   719,
		PolicyHash: "policy-e2e-v1",
	}

	// (A) First delivery -> full durable execution through Restate + RateLimiter + Mock CodexReviewExecutor.
	var res1 restateobj.HandleResult
	mustPostJSON(t, ctx, fmt.Sprintf("%s/ItemLedger/%s/OnGitHubEvent", ingressURL, escapedKey), "gh-delivery-pr719-1", ev1, &res1)
	if res1.Status != "reviewed" || res1.Skipped {
		t.Fatalf("first delivery: expected reviewed, got %+v", res1)
	}
	if res1.Review == nil || res1.Review.Verdict != "request_changes_advisory" || len(res1.Review.Findings) != 1 {
		t.Fatalf("unexpected review summary: %+v", res1.Review)
	}
	if res1.Review.BlockedApprovals != 2 { // one in each of the two turns
		t.Fatalf("expected 2 fail-closed blocked approvals, got %d", res1.Review.BlockedApprovals)
	}
	if reviewExecCalls.Load() != 1 {
		t.Fatalf("expected reviewExecCalls=1, got %d", reviewExecCalls.Load())
	}
	if _, err := os.Stat(filepath.Join(shadowDir, "nexu-io__looper", "pr-719", "review.json")); err != nil {
		t.Fatalf("expected shadow artifact on disk: %v", err)
	}

	// (B) Second delivery with EXACT SAME idempotency-key -> Restate native idempotency dedupe!
	hitsBeforeReplay := ghMetaHits.Load()
	var res2 restateobj.HandleResult
	mustPostJSON(t, ctx, fmt.Sprintf("%s/ItemLedger/%s/OnGitHubEvent", ingressURL, escapedKey), "gh-delivery-pr719-1", ev1, &res2)
	if res2.Status != "reviewed" || res2.HeadSHA != headSHA {
		t.Fatalf("idempotent replay: unexpected result %+v", res2)
	}
	if reviewExecCalls.Load() != 1 || ghMetaHits.Load() != hitsBeforeReplay {
		t.Fatalf("Restate native idempotency dedupe failed: reviewCalls=%d ghMetaHits=%d (before=%d)",
			reviewExecCalls.Load(), ghMetaHits.Load(), hitsBeforeReplay)
	}

	// (C) Third delivery with DIFFERENT idempotency-key on same headSHA -> ItemLedger state-hash no-op skip + GitHub ETag 304!
	ev2 := ev1
	ev2.DeliveryID = "gh-delivery-pr719-2"
	var res3 restateobj.HandleResult
	mustPostJSON(t, ctx, fmt.Sprintf("%s/ItemLedger/%s/OnGitHubEvent", ingressURL, escapedKey), "gh-delivery-pr719-2", ev2, &res3)
	if !res3.Skipped || res3.Status != "skipped_noop" || res3.Reason != "head_sha_already_reviewed" {
		t.Fatalf("expected skipped_noop on same headSHA, got %+v", res3)
	}
	if reviewExecCalls.Load() != 1 {
		t.Fatalf("expected reviewExecCalls to remain 1 on no-op skip, got %d", reviewExecCalls.Load())
	}
	if gh304Hits.Load() < 1 {
		t.Fatalf("expected GitHub ETag 304 cache revalidation on second observation, got 304 hits=%d", gh304Hits.Load())
	}

	// (D) CharterGuard enforcement inside live Restate Virtual Object: forbidden `.github/workflows/` PR #720 is blocked!
	escaped720 := url.PathEscape(restateobj.BuildEntityKey("nexu-io", "looper", 720))
	var res720 restateobj.HandleResult
	mustPostJSON(t, ctx, fmt.Sprintf("%s/ItemLedger/%s/OnGitHubEvent", ingressURL, escaped720), "gh-delivery-pr720-1", restateobj.GitHubEvent{
		DeliveryID: "gh-delivery-pr720-1",
		EventType:  "pull_request",
		Action:     "opened",
		Owner:      "nexu-io",
		Repo:       "looper",
		PRNumber:   720,
		PolicyHash: "policy-e2e-v1",
	}, &res720)
	if !res720.Skipped || res720.Status != "blocked_charter" || !strings.Contains(res720.Reason, "forbidden_path_touched") {
		t.Fatalf("expected blocked_charter for .github/workflows/, got %+v", res720)
	}

	// (E) RateLimiter Virtual Object burst test + GetBucket + Reset + durable Sleep wait!
	rlBucket := url.PathEscape("github-write:nexu-io/looper")
	rlReq := restateobj.AcquireReq{Tokens: 1, Capacity: 3, RefillPerHour: 500, MaxWaitMs: 0}
	for i := 0; i < 3; i++ {
		var r restateobj.AcquireResp
		mustPostJSON(t, ctx, fmt.Sprintf("%s/RateLimiter/%s/Acquire", ingressURL, rlBucket), "", rlReq, &r)
		if !r.Allowed {
			t.Fatalf("burst call %d: expected allowed, got %+v", i+1, r)
		}
	}
	var denied restateobj.AcquireResp
	mustPostJSON(t, ctx, fmt.Sprintf("%s/RateLimiter/%s/Acquire", ingressURL, rlBucket), "", rlReq, &denied)
	if denied.Allowed || denied.RetryAfterMs <= 0 || denied.RetryAfterMs > 7200 {
		t.Fatalf("burst call 4: expected denied with retryAfterMs in (0,7200], got %+v", denied)
	}

	var bState restateobj.BucketState
	mustPostJSON(t, ctx, fmt.Sprintf("%s/RateLimiter/%s/GetBucket", ingressURL, rlBucket), "", nil, &bState)
	if bState.TotalAllowed != 3 || bState.TotalDenied != 1 {
		t.Fatalf("unexpected durable BucketState: %+v", bState)
	}

	// Also prove durable restate.Sleep wait refills a fast bucket cleanly.
	fastBucket := url.PathEscape("fast-wait-bucket")
	fastReq := restateobj.AcquireReq{Tokens: 1, Capacity: 1, RefillPerHour: 36000, MaxWaitMs: 1000} // 10 tokens/sec -> 100ms refill
	var f1, f2 restateobj.AcquireResp
	mustPostJSON(t, ctx, fmt.Sprintf("%s/RateLimiter/%s/Acquire", ingressURL, fastBucket), "", fastReq, &f1)
	mustPostJSON(t, ctx, fmt.Sprintf("%s/RateLimiter/%s/Acquire", ingressURL, fastBucket), "", fastReq, &f2)
	if !f1.Allowed || !f2.Allowed || f2.WaitedMs <= 0 {
		t.Fatalf("expected fast bucket durable Sleep wait to succeed, got f1=%+v f2=%+v", f1, f2)
	}

	// (F) Shared concurrent read ItemLedger/GetState returns complete durable state & audit log.
	var state restateobj.ItemState
	mustPostJSON(t, ctx, fmt.Sprintf("%s/ItemLedger/%s/GetState", ingressURL, escapedKey), "", nil, &state)
	if state.LastReviewedSHA != headSHA || state.LastReview == nil || len(state.AuditLog) != 2 {
		t.Fatalf("unexpected durable ItemState: %+v", state)
	}
}

func TestE2ERealCodexHandshakeThroughRestate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	restateBin := requireRestateServerBin(t)
	codexBin := codexrpc.DefaultCodexBinary()
	if _, err := os.Stat(codexBin); err != nil {
		t.Skipf("codex binary not installed at %s: %v", codexBin, err)
	}

	ghMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/nexu-io/looper/pulls/719":
			if strings.Contains(r.Header.Get("Accept"), "diff") {
				_, _ = io.WriteString(w, "diff --git a/a.go b/a.go\n+package a\n")
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 719, "title": "handshake test", "state": "open", "changed_files": 1,
				"user": map[string]any{"login": "dev"},
				"head": map[string]any{"ref": "b", "sha": "sha719handshake"},
				"base": map[string]any{"ref": "main"},
			})
		case "/repos/nexu-io/looper/pulls/719/files":
			_, _ = io.WriteString(w, `[{"filename":"a.go","status":"modified","additions":1,"deletions":0,"changes":1}]`)
		case "/repos/nexu-io/looper/pulls/719/comments":
			_, _ = io.WriteString(w, `[]`)
		case "/repos/nexu-io/looper/commits/sha719handshake/check-runs":
			_, _ = io.WriteString(w, `{"total_count":0,"check_runs":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ghMock.Close()

	gh, err := ghclient.NewClient(ctx, ghclient.ClientConfig{BaseURL: ghMock.URL, DisableGHCLI: true})
	if err != nil {
		t.Fatalf("ghclient.NewClient: %v", err)
	}

	dryExec := &codexrpc.DryRunExecutor{ProbeCodexBinary: true, CodexBinary: codexBin}
	ledger := restateobj.NewItemLedger(restateobj.ItemLedgerConfig{
		Observer:   gh,
		PolicyHash: "dry-run-handshake",
		ShadowDir:  filepath.Join(t.TempDir(), "shadow"),
		ReviewFn: func(rctx context.Context, in restateobj.ReviewInput) (*restateobj.ReviewSummary, error) {
			rep, err := dryExec.ReviewPR(rctx, codexrpc.ReviewRequest{
				Repo:         in.Owner + "/" + in.Repo,
				PRNumber:     in.PRNumber,
				Title:        in.Title,
				HeadSHA:      in.HeadSHA,
				Diff:         in.Diff,
				ChangedFiles: in.ChangedFiles,
			})
			if err != nil {
				return nil, err
			}
			return &restateobj.ReviewSummary{
				Verdict:      rep.Verdict,
				Summary:      rep.Summary,
				Executor:     rep.Executor,
				CodexVersion: rep.ProtocolVersion,
				GeneratedAt:  rep.GeneratedAt,
			}, nil
		},
	})

	ingressURL, stopEnv := startRestateTestEnv(t, ctx, restateBin, ledger, restateobj.NewRateLimiter())
	defer stopEnv()

	escapedKey := url.PathEscape(restateobj.BuildEntityKey("nexu-io", "looper", 719))
	var res restateobj.HandleResult
	mustPostJSON(t, ctx, fmt.Sprintf("%s/ItemLedger/%s/OnGitHubEvent", ingressURL, escapedKey), "gh-handshake-1", restateobj.GitHubEvent{
		DeliveryID: "gh-handshake-1",
		EventType:  "pull_request",
		Action:     "opened",
		Owner:      "nexu-io",
		Repo:       "looper",
		PRNumber:   719,
		PolicyHash: "dry-run-handshake",
	}, &res)
	if res.Status != "reviewed" || res.Review == nil || !strings.Contains(res.Review.CodexVersion, codexrpc.PinnedCodexVersion) {
		t.Fatalf("expected live codex %s handshake via Restate, got %+v", codexrpc.PinnedCodexVersion, res)
	}
}

// --- Test harness helpers ---

func requireRestateServerBin(t *testing.T) string {
	t.Helper()
	p := filepath.Join("bin", "restate-server")
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		abs, _ := filepath.Abs(p)
		return abs
	}
	if lp, err := exec.LookPath("restate-server"); err == nil {
		return lp
	}
	t.Fatalf("restate-server binary not found at ./bin/restate-server or PATH")
	return ""
}

func startRestateTestEnv(t *testing.T, ctx context.Context, restateBin string, ledger *restateobj.ItemLedger, limiter *restateobj.RateLimiter, stewards ...*restateobj.Steward) (string, func()) {
	t.Helper()

	svcPort := freePort(t)
	adminPort := freePort(t)
	ingressPort := freePort(t)
	fabricPort := freePort(t)

	svcAddr := fmt.Sprintf("127.0.0.1:%d", svcPort)
	svcCtx, svcCancel := context.WithCancel(ctx)
	srv := restateobj.BindObjects(server.NewRestate(), ledger, limiter)
	for _, st := range stewards {
		restateobj.BindSteward(srv, st)
	}
	go func() {
		_ = srv.Start(svcCtx, svcAddr)
	}()
	waitTCP(t, svcAddr, 5*time.Second)

	baseDir := t.TempDir()
	cmd := exec.Command(restateBin,
		"--no-logo",
		"--listen-mode", "tcp",
		"--base-dir", baseDir,
		"--bind-address", fmt.Sprintf("127.0.0.1:%d", fabricPort),
		"--default-num-partitions", "4",
		"--log-filter", "warn",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("RESTATE_ADMIN__BIND_ADDRESS=127.0.0.1:%d", adminPort),
		fmt.Sprintf("RESTATE_INGRESS__BIND_ADDRESS=127.0.0.1:%d", ingressPort),
	)
	var logs bytes.Buffer
	cmd.Stdout = &logs
	cmd.Stderr = &logs
	if err := cmd.Start(); err != nil {
		svcCancel()
		t.Fatalf("start restate-server: %v", err)
	}

	cleanup := func() {
		svcCancel()
		if cmd.Process != nil {
			pid := cmd.Process.Pid
			_ = syscall.Kill(-pid, syscall.SIGTERM)
			done := make(chan struct{})
			go func() {
				_ = cmd.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				<-done
			}
		}
	}

	adminURL := fmt.Sprintf("http://127.0.0.1:%d", adminPort)
	ingressURL := fmt.Sprintf("http://127.0.0.1:%d", ingressPort)

	deadline := time.Now().Add(20 * time.Second)
	healthy := false
	hc := &http.Client{Timeout: 500 * time.Millisecond}
	for time.Now().Before(deadline) {
		resp, err := hc.Get(adminURL + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				healthy = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !healthy {
		cleanup()
		t.Fatalf("restate-server did not become healthy; logs:\n%s", logs.String())
	}

	// Register deployment with Restate Admin API.
	regBody, _ := json.Marshal(map[string]any{"uri": "http://" + svcAddr, "force": true})
	resp, err := http.Post(adminURL+"/deployments", "application/json", bytes.NewReader(regBody))
	if err != nil {
		cleanup()
		t.Fatalf("register deployment: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		cleanup()
		t.Fatalf("register deployment failed (%d): %s", resp.StatusCode, string(b))
	}

	return ingressURL, cleanup
}

func startMockCodexAppServer(t *testing.T, ctx context.Context) (*codexrpc.AppServerClient, func()) {
	t.Helper()
	srvReader, cliWriter := io.Pipe()
	cliReader, srvWriter := io.Pipe()

	done := make(chan struct{})
	go func() {
		defer close(done)
		defer srvWriter.Close()

		writeLine := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = srvWriter.Write(append(b, '\n'))
		}

		scanner := bufio.NewScanner(srvReader)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			var msg map[string]any
			if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
				continue
			}
			method, _ := msg["method"].(string)
			id := msg["id"]
			switch method {
			case codexrpc.MethodInitialize:
				writeLine(map[string]any{
					"id": id,
					"result": map[string]any{
						"userAgent":      "mock-codex/" + codexrpc.PinnedCodexVersion,
						"codexHome":      "/tmp/mock-codex",
						"platformFamily": "unix",
						"platformOs":     "macos",
					},
				})
			case codexrpc.MethodThreadStart:
				writeLine(map[string]any{
					"id": id,
					"result": map[string]any{
						"thread":        map[string]any{"id": "thr-e2e-1", "cliVersion": codexrpc.PinnedCodexVersion},
						"cwd":           "/tmp",
						"model":         "mock-model",
						"modelProvider": "mock",
					},
				})
			case codexrpc.MethodTurnStart:
				params, _ := msg["params"].(map[string]any)
				threadID, _ := params["threadId"].(string)
				turnID := "turn-e2e-1"
				writeLine(map[string]any{
					"id": id,
					"result": map[string]any{
						"turn": map[string]any{"id": turnID, "status": "inProgress"},
					},
				})
				writeLine(map[string]any{
					"method": codexrpc.NotifTurnStarted,
					"params": map[string]any{"threadId": threadID, "turn": map[string]any{"id": turnID, "status": "inProgress"}},
				})
				// Send a server-initiated commandExecution approval request to prove fail-closed denial!
				writeLine(map[string]any{
					"id":     "srv-approval-1",
					"method": codexrpc.ServerReqCommandExecutionApproval,
					"params": map[string]any{
						"threadId": threadID,
						"turnId":   turnID,
						"itemId":   "item-cmd-1",
						"command":  "rm -rf /",
						"reason":   "test fail-closed rejection",
					},
				})
				// Stream valid structured review JSON.
				reviewJSON := `{"verdict":"request_changes_advisory","summary":"Combining --slurp with --jq fails on real gh api.","findings":[{"severity":"high","file":"internal/infra/github/gateway.go","line":2412,"title":"gh api --slurp incompatible with --jq","detail":"gh api rejects --slurp with --jq","suggestion":"Remove --slurp and decode line-delimited JSON objects."}]}`
				writeLine(map[string]any{
					"method": codexrpc.NotifAgentMessageDelta,
					"params": map[string]any{"threadId": threadID, "turnId": turnID, "itemId": "item-msg-1", "delta": reviewJSON},
				})
				writeLine(map[string]any{
					"method": codexrpc.NotifThreadTokenUsageUpdated,
					"params": map[string]any{
						"threadId": threadID,
						"turnId":   turnID,
						"tokenUsage": map[string]any{
							"total": map[string]any{"inputTokens": 420, "outputTokens": 95, "totalTokens": 515},
							"last":  map[string]any{"inputTokens": 420, "outputTokens": 95, "totalTokens": 515},
						},
					},
				})
				writeLine(map[string]any{
					"method": codexrpc.NotifTurnCompleted,
					"params": map[string]any{"threadId": threadID, "turn": map[string]any{"id": turnID, "status": "completed"}},
				})
			case codexrpc.MethodThreadUnsubscribe:
				writeLine(map[string]any{"id": id, "result": map[string]any{}})
			}
		}
	}()

	client, err := codexrpc.NewAppServerClientFromPipes(ctx, cliReader, cliWriter, codexrpc.ClientOptions{})
	if err != nil {
		t.Fatalf("NewAppServerClientFromPipes: %v", err)
	}
	return client, func() {
		_ = client.Close()
		_ = srvReader.Close()
		<-done
	}
}

func createFakePRRemoteRepo(t *testing.T, prNum int) (string, string) {
	t.Helper()
	root := t.TempDir()
	work := filepath.Join(root, "work")
	bare := filepath.Join(root, "remote.git")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}

	run := func(dir string, args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	run(work, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("# looper test repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", "README.md")
	run(work, "commit", "-m", "initial")
	sha := run(work, "rev-parse", "HEAD")

	run(root, "clone", "--bare", work, bare)
	run(bare, "update-ref", fmt.Sprintf("refs/pull/%d/head", prNum), sha)
	return bare, sha
}

func mustPostJSON(t *testing.T, ctx context.Context, targetURL, idempotencyKey string, in any, out any) {
	t.Helper()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		req.Header.Set("idempotency-key", idempotencyKey)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", targetURL, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Fatalf("POST %s returned %d: %s", targetURL, resp.StatusCode, string(raw))
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("decode %s: %v (body=%s)", targetURL, err, string(raw))
		}
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return p
}

func waitTCP(t *testing.T, addr string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for TCP %s", addr)
}
