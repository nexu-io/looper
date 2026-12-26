# restate-looper

Durable, read-only GitHub PR reviewer & RSI backlog runner built on **Restate Virtual Objects (`sdk-go v1.2.1` + `restate-server 1.8.2`)**, **GitHub App Manifest + `ghinstallation/v2`**, and a **single shared `codex app-server` (`0.177.3`) JSON-RPC 2.0 daemon**.

## Architecture

```
GitHub App events (delivery pull, or /webhooks/github push; keyed by X-GitHub-Delivery)
        │
        ▼  idempotency-key: <X-GitHub-Delivery>
Restate Ingress (:8080) ──► ItemLedger/<github:owner/repo:pr#N> (Virtual Object, serialized per PR)
                                │
                                ├─ 1. restate.Run("observe-pr")
                                │      └─ internal/github (go-github/v68 + ghinstallation/v2 + httpcache ETag 304)
                                ├─ 2. State-Hash No-Op Check (LastReviewedSHA + PolicyHash -> $0 skip)
                                ├─ 3. Hard CharterGuard (read-only shadow boundary, max attempts, budget, forbidden paths)
                                ├─ 4. RateLimiter/<bucket>/Acquire (Restate Virtual Object token bucket, zero Redis)
                                └─ 5. restate.Run("review-pr")
                                       ├─ MirrorManager (--bare --reference-if-able + detached worktree, no symlinks/hooks)
                                       ├─ ReviewExecutor -> CodexReviewExecutor (1 shared codex app-server process)
                                       │      └─ sandbox=read-only, networkAccess=false, fail-closed approval rejection
                                       └─ Durable ItemState + .restate-looper/shadow/pr-<N>/review.json
```

## Components & Pinned Versions

- **Restate Server / CLI**: `restate-server 1.8.2` / `restate-cli 1.8.2` (downloaded to gitignored `bin/`)
- **Restate Go SDK**: `github.com/restatedev/sdk-go v1.2.1`
- **GitHub Client & App Auth**: `github.com/google/go-github/v68 v68.0.0` + `github.com/bradleyfalzon/ghinstallation/v2 v2.19.0` + `github.com/gregjones/httpcache`
- **Codex Runtime**: `codex-cli 0.177.3` (`codex app-server` JSON-RPC 2.0 NDJSON over stdio, Go stdlib-only client)
- **Packages**:
  - `internal/github/`: GitHub REST client with ETag `304` caching, `ghinstallation/v2` GitHub App installation auth (`~/.restate-looper/secrets/github-app.json` or `--app-creds`), `ListOpenIssues`, write methods (`PostReview`, `PostComment`) strictly gated behind `Shadow == false`, plus `--reference-if-able` bare mirror & hookless/symlink-free detached worktree materializer.
  - `internal/restateobj/`: `ItemLedger` Virtual Object, `RateLimiter` Virtual Object (durable token bucket + optional `restate.Sleep` wait), and `CharterGuard`.
  - `internal/codexrpc/`: 1-method `ReviewExecutor` interface, `DryRunExecutor` (0-token + live handshake probe), `AppServerClient` (concurrent multi-thread demux + fail-closed bidirectional approval rejection), and `CodexReviewExecutor`.
  - `policies/`: `charter.md`, `policy.md`, `review.md`.
  - `cmd/restate-looper/`: `setup-app`, `serve`, `run-pr`, and `rsi` CLI subcommands.
  - `.github/workflows/ci.yml`: GitHub Actions CI (`gofmt -l .`, `go vet ./...`, `go test -count=1 -race ./internal/... ./cmd/...`).

## Safety Boundaries

- **Shadow Mode Default (`--shadow=true`)**: All mutating GitHub API methods (`PostReview`, `PostComment`) and non-`GET`/`HEAD` requests fail closed with `ErrWriteBlocked` whenever `Shadow == true`. Bare mirrors hard-disable push (`no_push`), and `CharterGuard` rejects mutating actions.
- **Secret Hygiene**: `setup-app` saves GitHub App credentials with `0700` directory and `0600` file permissions and never prints or logs `pem`, `webhook_secret`, or `client_secret`.
- **No Untrusted Code Execution**: Detached worktrees use `-c core.symlinks=false -c core.hooksPath=/dev/null -c core.fsmonitor=false`. Every Codex session runs under an OS-enforced permission profile (`looper-checkout`) that can read only the checkout and basic system files: no home or temp directories, no writes, no network. Keep `--work-dir` outside `/tmp` and `$TMPDIR`, and do not mark checkouts as trusted in the Codex config. Requests beyond simple reads are rejected.
- **Reference Repo Untouched**: `--reference-repo` is passed strictly to `git clone --bare --reference-if-able` and never mutated.

## Usage

### 1. One-Click GitHub App Onboarding (`setup-app`)

Creates the `looper-rsi` GitHub App via GitHub's official App Manifest flow, converts the callback code via `POST https://api.github.com/app-manifests/<code>/conversions`, writes credentials (`0600`) to `~/.restate-looper/secrets/github-app.json`, and prints the direct installation link:

```bash
go run ./cmd/restate-looper setup-app \
  --org nexu-io \
  --name looper-rsi \
  --webhook-url https://looper.example.com \
  --port 18990 \
  --out ~/.restate-looper/secrets/github-app.json
```

Pass `--org ""` to register the App under a personal GitHub account instead of an organization.

Whenever `~/.restate-looper/secrets/github-app.json` exists (or `--app-creds` is passed), `serve`, `run-pr`, and `rsi` automatically authenticate as the `looper-rsi` GitHub App via `ghinstallation/v2`, and `serve` automatically uses its `webhook_secret` for HMAC-SHA256 verification on `/webhooks/github`.

### 2. Run the long-lived service (`serve`)

```bash
./bin/restate-server --listen-mode tcp &
go run ./cmd/restate-looper serve --repos nexu-io/looper --shadow=true --live-codex=true
```

`serve` registers itself with Restate on startup.

**How events arrive.** GitHub records every webhook event for the App, even when the App's webhook URL is unreachable. `serve` pulls those records every 15s (`--poll-deliveries`) with the App's own key, so it needs no public URL, tunnel, or `gh` extension. The position is saved in `<work-dir>/delivery-cursor`; after downtime it catches up on whatever GitHub still keeps (3 days). The App webhook must stay **active** with a URL set, otherwise GitHub records nothing.

Push still works: point the App webhook URL at `/webhooks/github` on `--webhook-listen`. Both paths use the delivery GUID as the Restate idempotency key, so running both does not run an event twice.

**Who decides what to do.** Every event goes to the `Steward`, one durable object per repository. It gathers events for 20s, shows the model the open work, its own memory and its recent decisions, and the model picks the next steps and when to wake up again. `policies/steward.md` describes the job; a `LOOPER.md` on the repository's default branch sets the goals (until then, `<work-dir>/goals/<owner>__<repo>.md`).

**When a review is finished.** The reviewer answers "would merging this now leave the repository better?", sees its own previous review, and then looks again as the maintainer (`policies/settle.md`) to decide which findings are worth holding the merge for. It says when it has seen `enough`; no round limit is involved.

**Run Looper with its own `CODEX_HOME`.** Otherwise your personal Codex instructions, plugins and MCP servers become part of its judgment. Set `project_doc_max_bytes = 0` there so files in a reviewed repository are not read as instructions.

Code keeps only the hard limits: steps must target an open item, only `review_pr` starts by itself, other steps are recorded as proposals, and each repository gets at most 150 decisions a day. Decisions are written to `<work-dir>/steward/`.

### 3. Run Full Live End-to-End Shadow Review (`run-pr`)

Zero-token dry-run (tests real `restate-server 1.8.2`, real GitHub PR `#719` fetch + read-only worktree, real `codex app-server 0.177.3` handshake, Restate native idempotency dedupe, `ItemLedger` state-hash no-op skip, and `RateLimiter` burst enforcement):

```bash
go run ./cmd/restate-looper run-pr \
  --repo nexu-io/looper \
  --pr 719 \
  --app-creds ~/.restate-looper/secrets/github-app.json \
  --reference-repo /Users/heggria/code/.repro/looper-src-20261224 \
  --shadow=true \
  --live-codex=false
```

Live Codex review (same full Restate chain + real `codex app-server` `turn/start` review; still **zero GitHub writes**):

```bash
go run ./cmd/restate-looper run-pr \
  --repo nexu-io/looper \
  --pr 719 \
  --app-creds ~/.restate-looper/secrets/github-app.json \
  --reference-repo /Users/heggria/code/.repro/looper-src-20261224 \
  --shadow=true \
  --live-codex=true
```

### 4. Run RSI Backlog Triage & Review (`rsi`)

Lists open Issues & PRs from `nexu-io/looper`, runs them through Restate `ItemLedger` + `RateLimiter` + `CharterGuard` + `codex app-server` (read-only triage, review, and implementation plans targeting `--base-branch`), and writes structured JSON & Markdown reports under `.restate-looper/rsi/`:

```bash
go run ./cmd/restate-looper rsi \
  --repo nexu-io/looper \
  --base-branch v2/restate-looper \
  --app-creds ~/.restate-looper/secrets/github-app.json \
  --shadow=true \
  --limit 10
```

## Verification Summary

- **Checks (`gofmt -l .`, `go vet ./...`, `go test -count=1 -v -race ./...`)**: **19 top-level tests (27 incl. subtests)** across 5 packages — **100% PASS, 0 races**:
  - `restate-looper` (live `restate-server 1.8.2` E2E): 2/2 PASS (`TestE2ERestateLiveServerIdempotencyNoOpAndRateLimiter`, `TestE2ERealCodexHandshakeThroughRestate`)
  - `cmd/restate-looper`: 4/4 PASS (`TestSetupAppManifestJSONAndOrgActionURL`, `TestSetupAppFullFlowWithHTTPTestServer`, `TestWebhookHandlerHMACFromAppCreds`, `TestRSIBacklogReportGenerationAndIssueTriage`)
  - `internal/github`: 5/5 PASS (`TestSaveLoadAppCredentialsPermissionsAndRedaction`, `TestClientGitHubAppAuthListOpenIssuesAndShadowWriteGate`, `TestClientETag304AndMetadataParsing`, `TestClientReadOnlyGuardBlocksMutations`, `TestMirrorManagerReadOnlyWorktreeAndReferenceRepoUntouched`)
  - `internal/codexrpc`: 4/4 PASS (real `0.177.3` binary handshake + 10-thread concurrent mux & 30 fail-closed approval rejections)
  - `internal/restateobj`: 4/4 PASS (12 incl. subtests: `CharterGuard`, exact 500/hr & dollar-budget `RateLimiter`, no-op/shadow artifact, `/discover` v4 manifest)
- **Live `--live-codex=true` Run on `nexu-io/looper#719` (`7a3cf7c58f`)**:
  - Total elapsed: **30.134s** (review call **28.133s**, vs 66.6s baseline)
  - Restate native idempotency dedupe (same `idempotency-key`): **7ms** (0 re-execution)
  - `ItemLedger` state-hash no-op skip (new `idempotency-key`, same `headSHA`): **1.036s** (0 re-review, 3 GitHub cache hits)
  - `RateLimiter` Virtual Object burst (`cap=3, 500/hr`): **123ms**, `allowed=3 denied=2 retryAfterMs=7110`
  - Measured RSS memory: `restate-looper` **56.1 MiB** | `restate-server 1.8.2` **177.3 MiB** | `codex-app-server 0.177.3` **146.2 MiB** (total **379.6 MiB**)
  - Shadow artifact written locally to `.restate-looper/shadow/pr-719/review.json`; **0 GitHub writes**, **0 stray processes**, reference repo `git status -s` clean.
