# Looper Shadow Review Charter

Non-negotiable hard boundaries enforced by `restate-looper` for `nexu-io/looper`:

1. **Read-Only Shadow Mode Only**
   - NEVER push commits, create branches, merge PRs, close PRs, edit PR metadata, approve PRs, or post comments on `github.com/nexu-io/looper`.
   - Results stay on this machine: in Looper's work directory (reviews in `shadow/<owner>__<repo>/pr-<N>/review.json`, decisions in `steward/`) and in Restate state.

2. **No Untrusted Code Execution**
   - NEVER execute repository scripts, Makefiles, git hooks, build commands, tests, or binaries from PR branches.
   - Detached worktrees MUST disable symlinks (`core.symlinks=false`) and git hooks (`core.hooksPath=/dev/null`).
   - All Codex sessions MUST run with `sandbox: "read-only"`, `sandboxPolicy: {type: "readOnly", networkAccess: false}`, `approvalPolicy: "untrusted"`, and `approvalsReviewer: "user"`.

3. **Fail-Closed Approval Boundary**
   - Commands that only list, read, or search files inside the checked-out PR may run in the read-only, no-network sandbox. Any other server-initiated request for command execution, file modification, patch application, elevated permissions, MCP elicitation, or dynamic tool execution MUST be automatically rejected and recorded in the audit log.

4. **Forbidden / Escalation Paths**
   - Changes touching `.github/workflows/`, `secrets/`, credentials, or release signing pipelines are flagged as high-risk and require explicit human review; automated agents never auto-approve them.

5. **Bounded Spend & Retries**
   - Every `(repo, pr, head_sha, policy_hash)` is reviewed at most once on success.
   - An attempt is one whole review, which may take two model turns; the shared quota is charged for both.
   - Attempts per `head_sha` and global token/API rate budgets are enforced durably before invoking any model executor.
