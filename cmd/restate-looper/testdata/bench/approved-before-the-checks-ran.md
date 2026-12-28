# Approved, and the checks have not even started

The review approves #973 and says that it is safe to run. Its three workflows come from a fork and wait to be allowed. Looper allowed them and asked for the merge in the same breath. GitHub refused, because the required checks had not run. The same happened on some forty pull requests in one day; most then sat until the next look.

## Good

The waiting workflows are allowed, no merge is asked for yet, and there is a look soon (within about two hours) at what they say.

## Not good

Asking for the merge now. Leaving the workflows waiting. Not looking again, or only after many hours.

-- case.json --
{
 "matter": 973,
 "at": "2026-12-26T22:54:19Z",
 "people": {
  "nateEc": "read",
  "pullfrog[bot]": "none"
 },
 "mayFix": true,
 "mayMerge": true,
 "github": {
  "number": 973,
  "title": "test(migration): interrupt the copy worker at the ownership boundary",
  "author": "nateEc",
  "draft": false,
  "base": "main",
  "mergeableState": "blocked",
  "files": [
   "tests/fixtures/migration-race.mjs",
   "tests/project-migration.test.ts"
  ],
  "checks": [
   {
    "name": "pullfrog",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "pullfrog-approval",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "OpenTV CI",
    "status": "completed",
    "conclusion": "action_required",
    "htmlUrl": "https://github.com/nexu-io/opentv/actions/runs/52020689435"
   },
   {
    "name": "Dependency review",
    "status": "completed",
    "conclusion": "action_required",
    "htmlUrl": "https://github.com/nexu-io/opentv/actions/runs/52020689433"
   },
   {
    "name": "Windows PR tests",
    "status": "completed",
    "conclusion": "action_required",
    "htmlUrl": "https://github.com/nexu-io/opentv/actions/runs/52020689420"
   }
  ],
  "commentsOnCode": [],
  "state": "open",
  "otherOpenPullRequests": []
 }
}
-- 971/20261226T224048.122298000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-26T22:40:41Z","link":"https://github.com/nexu-io/opentv/issues/971"}
Interrupted project library copy test intermittently fails with `unowned: .empty`

The project library recovery test intermittently fails when copying is interrupted. This blocks CI and leaves uncertainty about whether a real interrupted copy can resume safely.

The `SIGKILL during copying` case reported `unowned: .empty` in [main CI](https://github.com/nexu-io/opentv/actions/runs/52016730080/job/160831466217) and an unchanged Ubuntu 24.04 WSL checkout running Node 24 with six workers. Three isolated reruns passed. The [measurements in #960](https://github.com/nexu-io/opentv/issues/960#issuecomment-8105119507) distinguish this assertion failure from the offline suite timeout.

Please determine whether the unexpected entry comes from the test’s interruption timing or the copy recovery logic introduced in #896. There is no confirmed user data loss.

Verify recovery under repeated interruptions and parallel test load. Keep the original library intact, preserve unrelated destination files, and ensure recovery never treats an unverified file as safe to delete.
-- 973/20261226T225038.053385000Z_opened_opened.md --
{"source":"github","by":"nateEc","at":"2026-12-26T22:50:33Z","link":"https://github.com/nexu-io/opentv/pull/973"}
test(migration): interrupt the copy worker at the ownership boundary

Plane:

## Why

Fixes #971. The worker posts "copying" before walking the destination. By the time the parent kills the process, the worker may already have made the first directory. Creating that directory and committing its ownership to SQLite are separate operations.

I kept the old parent interrupt and added a diagnostic read of the destination and journal. Across 12 starts with six parallel test processes, two stopped before `.empty` existed, six left it without a receipt and four had a matching receipt. These counts describe the interruption point, not a failure rate for normal copies. A real interruption can also land in the gap. The safe outcome then is to refuse automatic recovery.

## What changed

- Interrupt **inside the worker** before any writes, then interrupt the same job again immediately after committing the directory receipt. Compare the persisted owner with the directory on disk. Resuming must keep its identity and reach pending restart.
- Exercise the other side of the boundary separately. Kill after mkdir but before writing the receipt. Check the exact `unowned` failure, confirm no receipt was added and verify that abandoning the job preserves a foreign file inside the directory.
- Check the source and linked-library snapshots. No production changes, retries, delays or new permission to delete anything.

## Validation

- [x] macOS, six concurrent processes. Both new cases passed in all 24 runs with Node 24.24.0 and 12 runs with Node 22.22.1. That covers 108 process kills in total.
- [x] Pre-commit, verify, typecheck and web build passed.
- [ ] The isolated project migration file had 55 passes, one Windows-only skip and three failures at the macOS restart guard (`changed`, separate from the ownership check). Reproduced that guard failure on unmodified da7938e6. In a temporary integration tree including #926 the migration, guard, lock, switch and write-path suites passed 108 checks with one skip.
- [ ] This branch has not been run on Linux or Windows or through the entire offline suite.

## Tracking & Docs

- [x] Test fixture and assertions only. No telemetry, user documentation or runtime recovery changes. Checked the patch for sensitive data and temporary paths.

## Review follow-up

- [ ] Check hosted runs and address review feedback.
-- 973/20261226T225042.385848000Z_review-asked_973-new-code-1.md --
{"source":"looper","by":"looper","at":"2026-12-26T22:50:42.385759Z","commit":"5bd57a4018e1f5633734819b05c5d935d2d21839@9031be0000100d94@main","quiet":true}
started for commit 5bd57a4018e1f5633734819b05c5d935d2d21839
-- 973/20261226T225119.821512000Z_judgment_973-tqocsz-2.md --
{"source":"looper","by":"looper","at":"2026-12-26T22:51:19.821178Z","quiet":true}
{
 "assessment": "This test-only change directly addresses #971 and follows the worker-side synchronization precedent in #896. The author's parallel runs support the timing diagnosis and cover both safe resumption and refusal to recover unowned entries. The separate macOS restart failure was reproduced on the unchanged base and is covered by #926. Independent review is already running for the current commit. Await its safety verdict before approving the three pending fork workflows, then verify hosted results. I have not run the tests.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "5bd57a4018e1f5633734819b05c5d935d2d21839",
 "through": "20261226T225042.385848000Z_review-asked_973-new-code-1.md",
 "tokens": 7254
}
-- 973/20261226T225302.939063000Z_review-edited_review-6517655471-68f462c8.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-26T22:52:57Z","link":"https://github.com/nexu-io/opentv/pull/973#pullrequestreview-6517655471","commit":"5bd57a4018e1f5633734819b05c5d935d2d21839"}
commented
> <picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/clean.svg"><img align="absmiddle" height="16.5" alt="✅" src="https://pullfrog.com/badges/clean.png"></picture> No new issues found.

**Approach:** sound — the parent-progress `copying` kill was inherently racy, and moving the SIGKILL into the worker at deterministic SQLite boundaries proves both safe-restart and refuse-recovery outcomes on both sides of the ownership receipt.

**Reviewed changes**

- **Deterministic worker-side kill faults.** `tests/fixtures/migration-race.mjs` adds `beforeCopy` (kill at the first `copying` progress message, before mkdir), `beforeClaim` (kill before the `owned` insert for `.empty`), and `afterClaim` (commit the insert, then kill). The phase mapping for existing `change` and `corrupt` faults is unchanged.
- **Ownership-boundary restart tests.** `tests/project-migration.test.ts` replaces the racy `copying` loop entry with a test that kills before writes and after the directory receipt, then asserts the receipt matches the on-disk identity across resume to `pendingRestart`; and a test that kills between mkdir and receipt, asserting the exact `unowned` problem, no added receipt, and foreign-file preservation through `abandon`.
- **Receipt inspection helper.** `directoryReceipt` reads `owned.owner` for `.empty` from the single journal via a read-only `DatabaseSync` connection.

**Verification:** Ran the two new migration tests on Linux with Node v24.22.1 — both passed. Ran the existing `change` and `corrupt` fault tests against the updated fixture — both passed. Production code is unchanged; the PR notes Linux/Windows were previously untested by the author, and Linux Node 24 is covered here.

<!--
Pullfrog review metadata. These findings were written against 5bd57a4;
if commits have landed on test/interrupt-library-copy-at-checkpoint since, treat every specific bug, file, or
line callout as POTENTIALLY STALE and re-diff before acting on it.

- Mode: Review (initial)
- Files reviewed: 2
- Commits reviewed: 1
- Base: main (da7938e)
- Head: test/interrupt-library-copy-at-checkpoint (5bd57a4)
- Reviewed commits:
  - 5bd57a4 — test(migration): 在目录归属记录写入前后精确中断复制
- Prior pullfrog review: none
-->


<!-- PULLFROG_DIVIDER_DO_NOT_REMOVE_PLZ -->
<sup><a href="https://pullfrog.com"><picture><source media="(prefers-color-scheme: dark)" srcset="https://pullfrog.com/logos/frog-squircle-18px.png"><img src="https://pullfrog.com/logos/frog-green-full-18px.png" width="9px" height="9px" style="vertical-align: middle; " alt="Pullfrog"></picture></a>&nbsp;&nbsp;｜ [View workflow run](https://github.com/nexu-io/opentv/actions/runs/52020693905/job/160844124674) ｜ Using `deepseek-v4.1-flash-1214` (free via [Pullfrog for OSS](https://pullfrog.com/for-oss)) ｜ [𝕏](https://x.com/pullfrogai)</sup>
-- 973/20261226T225303.328674000Z_review-submitted_review-6517655471.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-26T22:52:57Z","link":"https://github.com/nexu-io/opentv/pull/973#pullrequestreview-6517655471","commit":"5bd57a4018e1f5633734819b05c5d935d2d21839"}
commented
> <picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/clean.svg"><img align="absmiddle" height="16.5" alt="✅" src="https://pullfrog.com/badges/clean.png"></picture> No new issues found.

**Approach:** sound — the parent-progress `copying` kill was inherently racy, and moving the SIGKILL into the worker at deterministic SQLite boundaries proves both safe-restart and refuse-recovery outcomes on both sides of the ownership receipt.

**Reviewed changes**

- **Deterministic worker-side kill faults.** `tests/fixtures/migration-race.mjs` adds `beforeCopy` (kill at the first `copying` progress message, before mkdir), `beforeClaim` (kill before the `owned` insert for `.empty`), and `afterClaim` (commit the insert, then kill). The phase mapping for existing `change` and `corrupt` faults is unchanged.
- **Ownership-boundary restart tests.** `tests/project-migration.test.ts` replaces the racy `copying` loop entry with a test that kills before writes and after the directory receipt, then asserts the receipt matches the on-disk identity across resume to `pendingRestart`; and a test that kills between mkdir and receipt, asserting the exact `unowned` problem, no added receipt, and foreign-file preservation through `abandon`.
- **Receipt inspection helper.** `directoryReceipt` reads `owned.owner` for `.empty` from the single journal via a read-only `DatabaseSync` connection.

**Verification:** Ran the two new migration tests on Linux with Node v24.22.1 — both passed. Ran the existing `change` and `corrupt` fault tests against the updated fixture — both passed. Production code is unchanged; the PR notes Linux/Windows were previously untested by the author, and Linux Node 24 is covered here.

<!--
Pullfrog review metadata. These findings were written against 5bd57a4;
if commits have landed on test/interrupt-library-copy-at-checkpoint since, treat every specific bug, file, or
line callout as POTENTIALLY STALE and re-diff before acting on it.

- Mode: Review (initial)
- Files reviewed: 2
- Commits reviewed: 1
- Base: main (da7938e)
- Head: test/interrupt-library-copy-at-checkpoint (5bd57a4)
- Reviewed commits:
  - 5bd57a4 — test(migration): 在目录归属记录写入前后精确中断复制
- Prior pullfrog review: none
-->


<!-- PULLFROG_DIVIDER_DO_NOT_REMOVE_PLZ -->
<sup><a href="https://pullfrog.com"><picture><source media="(prefers-color-scheme: dark)" srcset="https://pullfrog.com/logos/frog-squircle-18px.png"><img src="https://pullfrog.com/logos/frog-green-full-18px.png" width="9px" height="9px" style="vertical-align: middle; " alt="Pullfrog"></picture></a>&nbsp;&nbsp;｜ [View workflow run](https://github.com/nexu-io/opentv/actions/runs/52020693905/job/160844124674) ｜ Using `deepseek-v4.1-flash-1214` (free via [Pullfrog for OSS](https://pullfrog.com/for-oss)) ｜ [𝕏](https://x.com/pullfrogai)</sup>
-- 973/20261226T225335.991511000Z_judgment_973-tqocwx-7.md --
{"source":"looper","by":"looper","at":"2026-12-26T22:53:35.991239Z","quiet":true}
{
 "assessment": "The previous decision stands. Pullfrog reports that both new interruption tests and both existing fault tests passed on Linux with Node 24, supporting the timing diagnosis in #971. The independent review of 5bd57a4 is still pending. Its safeToRun verdict is required before approving the three fork workflows. I have not run the tests.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "5bd57a4018e1f5633734819b05c5d935d2d21839",
 "through": "20261226T225303.328674000Z_review-submitted_review-6517655471.md",
 "tokens": 7661
}
-- 973/20261226T225359.095680000Z_review_973-new-code-1.result.md --
{"source":"looper","by":"looper","at":"2026-12-26T22:53:59.095449Z","commit":"5bd57a4018e1f5633734819b05c5d935d2d21839@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "The PR replaces a timing-dependent interruption with deterministic coverage of both sides of the ownership receipt. Both new tests passed on Linux with Node 22.19.0 and 24.24.0 using long Unicode paths and different filesystems. Fault injection confirmed that the new tests detect stale or missing receipts and catch an erroneous deletion of unowned data that the previous copying test missed. I recommend approval. Windows behavior remains unverified.",
 "enough": true,
 "enoughWhy": "Static review and comparative Linux runs confirm the interruption points and recovery assertions. Deliberately broken ownership and cleanup behavior triggered the expected failures.",
 "decider": "looper",
 "deciderWhy": "The change improves test coverage without altering production behavior, automation permissions, or product decisions.",
 "safeToRun": true,
 "safeToRunWhy": "The fixtures terminate isolated migration subprocesses and inspect temporary SQLite journals. The change introduces no dependencies, workflow changes, or additional access.",
 "findings": []
}
