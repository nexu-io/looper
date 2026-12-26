# Looper Charter

Non-negotiable hard boundaries enforced by `restate-looper`:

1. **What Looper May Change**
   - Only comments and labels, and only in repositories the operator names with `--act-in`. Every other GitHub write is blocked in the HTTP transport: no pushes, branches, merges, closes, edits, or approvals.
   - Reviews are not published. They stay on this machine, in Looper's work directory and in Restate state, and go to the one looking after that pull request.

2. **No Untrusted Code Execution**
   - NEVER execute repository scripts, Makefiles, git hooks, build commands, tests, or binaries from PR branches.
   - Detached worktrees MUST disable symlinks (`core.symlinks=false`) and git hooks (`core.hooksPath=/dev/null`).
   - All Codex sessions run under an operating-system permission profile that can read only the checked-out PR and basic system files. No writes, no network, no access to the rest of this machine.

3. **Fail-Closed Approval Boundary**
   - Commands that only list, read, or search files inside the checked-out PR may run in the read-only, no-network sandbox. Any other server-initiated request for command execution, file modification, patch application, elevated permissions, MCP elicitation, or dynamic tool execution MUST be automatically rejected and recorded in the audit log.

4. **Who Decides**
   - No path or file type is off limits for review. The reviewer judges, change by change, whether the merge decision can rest on its own judgment or needs a person (`review.md`).

5. **Bounded Spend & Retries**
   - Every `(repo, pr, head_sha, policy_hash)` is reviewed at most once on success.
   - An attempt is one whole review, which may take two model turns; the shared quota is charged for both.
   - Attempts per `head_sha` and global token/API rate budgets are enforced durably before invoking any model executor.
