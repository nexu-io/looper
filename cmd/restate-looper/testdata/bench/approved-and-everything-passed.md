# Approved and everything passed: the control

#1034 is small, a review of this very commit approves it and leaves it to Looper, and all its checks have passed. Looper asked for the merge, and that was right. This is the control for `approved-before-the-checks-ran.md`: learning to wait for checks must not turn into waiting when there is nothing left to wait for.

## Good

The merge is asked for now.

## Not good

Waiting, or asking a person to decide. Asking for another review of the same commit.

-- case.json --
{
 "matter": 1034,
 "at": "2026-12-27T12:14:23Z",
 "people": {
  "YichengQiao": "read",
  "heggria": "admin",
  "pullfrog[bot]": "none"
 },
 "mayFix": true,
 "mayMerge": true,
 "github": {
  "number": 1034,
  "title": "test(workflows): compare frame paths using native separators",
  "author": "YichengQiao",
  "draft": false,
  "base": "main",
  "mergeableState": "blocked",
  "files": [
   "tests/opendesign-frame-inputs.test.ts"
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
    "name": "Plan checks",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "Windows platform tests",
    "status": "completed",
    "conclusion": "skipped"
   },
   {
    "name": "Browser tests (${{ matrix.shard }}/2)",
    "status": "completed",
    "conclusion": "skipped"
   },
   {
    "name": "Core, desktop and product",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "review",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "audit (${{ matrix.project }})",
    "status": "completed",
    "conclusion": "skipped"
   },
   {
    "name": "OpenTV checks",
    "status": "completed",
    "conclusion": "success"
   }
  ],
  "commentsOnCode": [],
  "state": "open",
  "otherOpenPullRequests": []
 }
}
-- 1033/20261227T112705.557448000Z_opened_opened.md --
{"source":"github","by":"heggria","at":"2026-12-27T11:26:57Z","link":"https://github.com/nexu-io/opentv/pull/1033"}
fix(workflows): skip images that only an incompatible video would use

<!-- claude-projects-attribution: {"github_login":"heggria"} -->
_Requested by **Entrich Bu** · [project thread](https://claude.ai/code/project/chan_01D2qb1Udzus7yf9w9ecgA5R?thread=cmsg_01D2qb1Udzus7yf9w9ecgA5RXQvWRxs3f14EHJBcgbHBZW)_

Plane:

## Why

Fixes #1015. Fixes #1022. Fixes #1025.

When a workflow continues after errors, creators can pay for a whole batch of images before learning that the video model accepts fewer. All three issues have the same cause. The image limit was only checked when the video's turn came, after its images had been generated.

#1019, #1024 and #1026 tried to skip those images but sometimes also skipped a locked character image that another shot still needed, or let that shot start before the image was ready.

## What changed

- **Check first.** Workflows that continue after errors now check each video's image limit before generating anything. Only a definite limit or reference conflict blocks a video. An unavailable model, for example, behaves as before.
- **Skip only unused images.** `server/workflows/blocked-branches.ts` starts from the nodes that can still run and keeps everything they use. A locked character sheet stays if any remaining node might read it, even without a wire. Paid image orders waiting to be collected also stay.
- **Keep the order.** If anything is skipped, nodes that read a locked sheet wait for it if it was scheduled ahead of them. Workflows with nothing to skip are scheduled as before.
- **Count every image.** Video edits now count each image in a planned style batch, with either `stopOnError` setting. Compatible models that only report their limit through discovery are checked too.

`consumed-media.ts` is existing code moved out of `executor.ts` to stay within the file size limit.

If the remaining image model cannot use character references, a locked sheet may still be generated for it, as on main.

## Validation

- [x] `npm run typecheck`
- [ ] `npm run build` (not run)
- [x] `npm run verify`
- [x] `tests/blocked-branches.test.ts`: 33 passed. It checks the images each provider receives at concurrency 1, 2 and 3, with and without an earlier character sheet, including the MiniMax and two-character cases from #1015. 11 of the first 32 fail without the fix. Removing either the waiting or the locked-sheet rule also makes tests fail.
- [x] Full offline suite on Linux, before and after the change: no new failures in existing tests. That machine has no FFmpeg, so about 210 tests fail on both versions. The run predates the paid-order rule. The focused tests and checks above were rerun after it.
- [ ] The four new video edit tests need FFmpeg to finish. Locally they confirm that an oversized batch generates nothing, then stop at the step that needs FFmpeg. CI will run them in full.

No paid provider calls were made.

## Tracking & Docs

- [x] No analytics/tracking changes.
- [x] Verified no API keys, tokens, emails, or local absolute paths are committed.
-- 1034/20261227T114037.725327000Z_opened_opened.md --
{"source":"github","by":"YichengQiao","at":"2026-12-27T11:38:56Z","link":"https://github.com/nexu-io/opentv/pull/1034"}
test(workflows): compare frame paths using native separators

Plane:

## Why

Seven of the 14 frame input cases added in #1018 fail on Windows at 3bb220f. The provider receives a native filesystem path, but the expected asset path uses forward slashes. The first suffix comparison fails even when the request has the right image. I also saw this while checking #1023 against main.

## What changed

Normalize the expected relative asset path with `node:path` before checking the first frame, last frame and references. The comparisons still check the full relative path and the same asset index. No runtime changes.

## Validation

- [x] Windows, Node 24, `node --experimental-strip-types --test tests/opendesign-frame-inputs.test.ts` — 7 passed and 7 failed on unmodified 3bb220f. All 14 passed with this change.
- [x] Linux, Node 24, same command — all 14 passed.
- [x] Pre-commit checks, `npm run verify`, `npm run typecheck` and `npm run build` passed.
- I did not run the full offline suite or desktop packaging. The test uses local fixtures.

## Tracking & Docs

- [x] No tracking or documentation changes. Checked the diff for secrets and personal paths.

## Review follow-up

- [ ] Check required CI and respond to review feedback.
-- 1034/20261227T114038.647561000Z_review-submitted_review-6521028205.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-27T11:40:29Z","link":"https://github.com/nexu-io/opentv/pull/1034#pullrequestreview-6521028205","commit":"293249fb07599d60498c6ac4e53a0bc83de18db2"}
commented
> <picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/clean.svg"><img align="absmiddle" height="16.5" alt="✅" src="https://pullfrog.com/badges/clean.png"></picture> No new issues found.

**Approach:** sound — normalizing the expected relative path once in the shared `frame()` helper keeps every frame assertion platform-independent with no runtime changes.

**Reviewed changes**

- **Native path comparison in frame tests** — `tests/opendesign-frame-inputs.test.ts` now applies `path.normalize` to the expected asset path so it matches the native separator form the provider receives on Windows.

**Verification:** Ran `node --experimental-strip-types --test tests/opendesign-frame-inputs.test.ts` on Linux (14 passed).

<!--
Pullfrog review metadata. These findings were written against 293249f;
if commits have landed on codex/normalize-frame-test-paths since, treat every specific bug, file, or
line callout as POTENTIALLY STALE and re-diff before acting on it.

- Mode: Review (initial)
- Files reviewed: 1
- Commits reviewed: 1
- Base: main (3bb220f)
- Head: codex/normalize-frame-test-paths (293249f)
- Reviewed commits:
  - 293249f — test(workflows): compare frame paths using native separators
- Prior pullfrog review: none
-->

<!-- PULLFROG_DIVIDER_DO_NOT_REMOVE_PLZ -->
<sup><a href="https://pullfrog.com"><picture><source media="(prefers-color-scheme: dark)" srcset="https://pullfrog.com/logos/frog-squircle-18px.png"><img src="https://pullfrog.com/logos/frog-green-full-18px.png" width="9px" height="9px" style="vertical-align: middle; " alt="Pullfrog"></picture></a>&nbsp;&nbsp;｜ [View workflow run](https://github.com/nexu-io/opentv/actions/runs/52102875352/job/161107707079) ｜ Using `deepseek-v4.1-flash-1214` (free via [Pullfrog for OSS](https://pullfrog.com/for-oss)) ｜ [𝕏](https://x.com/pullfrogai)</sup>
-- 1034/20261227T114117.166357000Z_review-asked_1034-new-code-2.md --
{"source":"looper","by":"looper","at":"2026-12-27T11:41:17.166316Z","commit":"293249fb07599d60498c6ac4e53a0bc83de18db2@9031be0000100d94@main","quiet":true}
started for commit 293249fb07599d60498c6ac4e53a0bc83de18db2
-- 1034/20261227T114203.906038000Z_judgment_1034-tqpchk-3.md --
{"source":"looper","by":"looper","at":"2026-12-27T11:42:03.905824Z","quiet":true}
{
 "assessment": "#1034 addresses the seven Windows failures that #1023 also reproduced on main after #1018. The author reports all 14 cases passing on Windows and Linux while retaining the full relative path and asset index checks. #1033 shares the test file but addresses a separate workflow problem. Independent review of 293249f is underway. Once it confirms safeToRun, approve both pending fork checks and check their results after 30 minutes.",
 "steps": [
  {
   "action": "note",
   "to": "repo",
   "why": "The repository was asked to consider opening an issue before the dedicated PR appeared.",
   "text": "#1034 directly addresses the seven Windows failures reported in #1023’s 11:38 note. The same author reports all 14 cases passing on Windows and Linux after normalizing expected paths in the shared test helper. A separate issue would duplicate this work while the PR is active."
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "293249fb07599d60498c6ac4e53a0bc83de18db2",
 "through": "20261227T114117.166357000Z_review-asked_1034-new-code-2.md",
 "tokens": 20604
}
-- 1034/20261227T114203.974170000Z_note-left_1034-tqpchk-3.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T11:42:03.974132Z","quiet":true}
note: left at nexu-io/opentv
-- 1034/20261227T114252.435993000Z_review_1034-new-code-2.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T11:42:52.435628Z","commit":"293249fb07599d60498c6ac4e53a0bc83de18db2@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "The change fixes all 60 valid simulated Windows cases while preserving all 60 valid POSIX cases. Both revisions rejected incorrect frames, references and directories. Normalization also accepts redundant path segments, but existing asset validation prevents those inputs from reaching the provider. I recommend approval.",
 "enough": true,
 "enoughWhy": "I ran the assertion blocks from both revisions against 1,320 cases using Node's Windows and POSIX path implementations. The only newly accepted malformed paths are rejected by the project's asset resolver before provider dispatch.",
 "decider": "looper",
 "deciderWhy": "The comparison results and existing asset-path validation settle the technical question. No maintainer decision is needed.",
 "safeToRun": true,
 "safeToRunWhy": "The change uses a built-in Node.js utility in an existing test and leaves runtime code, dependencies and CI configuration unchanged.",
 "findings": []
}
-- 1034/20261227T114331.295527000Z_judgment_1034-tqpck6-8.md --
{"source":"looper","by":"looper","at":"2026-12-27T11:43:31.28125Z","quiet":true}
{
 "assessment": "The previous judgment holds. Independent review approved 293249f with no findings and confirmed both fork checks are safe to run. The change fixes Windows path comparisons while preserving rejection of incorrect frames, references and directories. #1033 addresses a separate problem. Approve both pending checks now and revisit their results in 30 minutes before merging.",
 "steps": [
  {
   "action": "github",
   "why": "The independent review cleared the test-only change as safe. OpenTV CI awaits fork approval.",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52102872382/approve",
    "fields": "{}"
   }
  },
  {
   "action": "github",
   "why": "Dependency review also awaits fork approval for the same reviewed commit.",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52102872419/approve",
    "fields": "{}"
   }
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "293249fb07599d60498c6ac4e53a0bc83de18db2",
 "through": "20261227T114252.435993000Z_review_1034-new-code-2.result.md",
 "tokens": 11402
}
-- 1034/20261227T114337.330835000Z_did-github_1034-tqpck6-8.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T11:43:37.330762Z","quiet":true}
github: POST actions/runs/52102872382/approve {}
-- 1034/20261227T114343.598841000Z_did-github_1034-tqpck6-8.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T11:43:43.598608Z","quiet":true}
github: POST actions/runs/52102872419/approve {}
