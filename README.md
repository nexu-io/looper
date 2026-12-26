# restate-looper

A GitHub App that maintains repositories. The model decides what needs doing; code only delivers events, keeps state and enforces safety limits. It can comment and label where you allow it; everything else on GitHub is read-only.

## Architecture

```
GitHub App events (delivery pull, or /webhooks/github push)
        │  deduplicated by X-GitHub-Delivery
        ├──────────────── everything else ───────────────┐
        ▼ events of a pull request                       ▼
Matter/<owner/repo#n>    one per pull request    Steward/<owner/repo>    one per repository
        │  handles what concerns only itself             │  decides what matters most
        ├── latest state (no model call) ───────────────►│
        ├── a report, or its ending (wakes it) ─────────►│
        │◄── the brief, read on every wake-up ───────────┤
        │◄── follow: a note that wakes it ───────────────┤
        ▼
Review                   independent: sees the code and its own last review, not the matter's memory
```

Both are the same loop, a *matter*: wake up, look, let the model decide, act, wait. A repository never ends; a pull request's matter ends with it. All model calls share one `RateLimiter` quota.

## Components & Pinned Versions

- **Restate Server / CLI**: `restate-server 1.8.2` / `restate-cli 1.8.2` (downloaded to gitignored `bin/`)
- **Restate Go SDK**: `github.com/restatedev/sdk-go v1.2.1`
- **GitHub Client & App Auth**: `github.com/google/go-github/v68 v68.0.0` + `github.com/bradleyfalzon/ghinstallation/v2 v2.19.0` + `github.com/gregjones/httpcache`
- **Codex Runtime**: `codex-cli 0.177.3` (`codex app-server` JSON-RPC 2.0 NDJSON over stdio, Go stdlib-only client)
- **Packages**:
  - `internal/github/`: GitHub REST client with ETag `304` caching, `ghinstallation/v2` GitHub App installation auth (`~/.restate-looper/secrets/github-app.json` or `--app-creds`), `ListOpenIssues`, write methods (`PostReview`, `PostComment`) strictly gated behind `Shadow == false`, plus `--reference-if-able` bare mirror & hookless/symlink-free detached worktree materializer.
  - `internal/restateobj/`: the matter loop (`matter.go`), reviews (`review.go`) and `RateLimiter`, a durable token bucket.
  - `internal/codexrpc/`: `AppServerClient` (concurrent multi-thread demux + fail-closed bidirectional approval rejection), and `CodexReviewExecutor`.
  - `policies/`: what the model is told; `steward.md` (repository), `pull-request.md`, `common.md` (both) and `review.md`.
  - `cmd/restate-looper/`: the `setup-app` and `serve` commands.
  - `.github/workflows/ci.yml`: GitHub Actions CI (`gofmt -l .`, `go vet ./...`, `go test -count=1 -race ./internal/... ./cmd/...`).

## Safety Boundaries

- **Shadow Mode Default (`--shadow=true`)**: All mutating GitHub API methods (`PostReview`, `PostComment`) and non-`GET`/`HEAD` requests fail closed with `ErrWriteBlocked`, except comments and labels in repositories named by `--act-in`. Bare mirrors hard-disable push (`no_push`).
- **Comments and labels (`--act-in owner/repo`)**: Off by default, and it refuses to start without GitHub App credentials, so Looper never speaks as a person. In the listed repositories Looper may post comments and change existing labels, at most 30 a day (UTC) per repository, however many pull requests it has. `--reserved-labels` names prefixes it must leave alone. The write client blocks every other request. Looper ignores events it caused itself.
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

Whenever `~/.restate-looper/secrets/github-app.json` exists (or `--app-creds` is passed), `serve` automatically authenticates as the `looper-rsi` GitHub App via `ghinstallation/v2`, and uses its `webhook_secret` for HMAC-SHA256 verification on `/webhooks/github`.

### 2. Run the long-lived service (`serve`)

```bash
./bin/restate-server --listen-mode tcp &
go run ./cmd/restate-looper serve --repos nexu-io/looper --shadow=true
```

`serve` registers itself with Restate on startup.

**How events arrive.** GitHub records every webhook event for the App, even when the App's webhook URL is unreachable. `serve` pulls those records every 15s (`--poll-deliveries`) with the App's own key, so it needs no public URL, tunnel, or `gh` extension. The position is saved in `<work-dir>/delivery-cursor`; after downtime it catches up on whatever GitHub still keeps (3 days). The App webhook must stay **active** with a URL set, otherwise GitHub records nothing.

Push still works: point the App webhook URL at `/webhooks/github` on `--webhook-listen`. Both paths use the delivery GUID as the Restate idempotency key, so running both does not run an event twice.

**Who decides what to do.** An event goes to the matter it belongs to. The matter gathers events for 20s, shows the model the current facts, its own memory and its recent decisions, and the model picks the next steps and when to wake up again. CI results wake it only if it said it was waiting for them; everything else always does. GitHub does not say which pull request a fork's CI belongs to, so those results are seen at the next wake-up instead. A pull request reports to the repository only when other work might have to change; its ending is always reported. After that nothing more happens on it; what people still write there goes to the repository. A `LOOPER.md` on the repository's default branch sets the goals (until then, `<work-dir>/goals/<owner>__<repo>.md`).

**When a review is finished.** The reviewer answers "would merging this now leave the repository better?", sees its own previous review, and then looks again as the maintainer (`policies/settle.md`) to decide which findings are worth holding the merge for. It says when it has seen `enough`; no round limit is involved.

**Run Looper with its own `CODEX_HOME`.** Otherwise your personal Codex instructions, plugins and MCP servers become part of its judgment. Set `project_doc_max_bytes = 0` there so files in a reviewed repository are not read as instructions.

Code keeps only the hard limits. A pull request's matter acts only on itself; the repository acts on open issues and only sends notes to pull requests. One commit is reviewed once per review policy. Comments and labels happen only with `--act-in`; other steps are recorded as proposals. Each matter takes at most 150 decisions a day. Decisions are written to `<work-dir>/steward/`.
