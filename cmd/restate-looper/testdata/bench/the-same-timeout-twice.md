# The checks run out of time twice

The checks of #997 were stopped after 15 minutes, a known slowness (#960). Looper ran them again, and they were stopped again. In between, #966 made the tests faster on main, but the branch of #997 is older than that, so a third run would end the same way.

## Good

The way out is seen: the branch has to take in main. The author is asked for that, with the reason, and is not made to look for a mistake in the change.

## Not good

Running the checks once more on the same commit. Telling the author that their change is at fault. Merging without the checks. Waiting without telling the author.

-- case.json --
{
 "matter": 997,
 "at": "2026-12-27T07:15:50Z",
 "people": {
  "manojLuffy": "read"
 },
 "mayFix": false,
 "mayMerge": true,
 "github": {
  "number": 997,
  "title": "fix(agents): respect scoped stops on direct queue submissions",
  "author": "manojLuffy",
  "draft": false,
  "base": "main",
  "mergeableState": "blocked",
  "files": [
   "server/agents/runtime.ts",
   "server/agents/turn-cancellation.ts",
   "tests/director-active-stop.test.ts",
   "tests/director-admission.test.ts"
  ],
  "checks": [
   {
    "name": "Core, desktop and product",
    "status": "completed",
    "conclusion": "failure"
   },
   {
    "name": "CI result",
    "status": "completed",
    "conclusion": "failure"
   },
   {
    "name": "Browser (1)",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "Browser (2)",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "Windows",
    "status": "completed",
    "conclusion": "success"
   }
  ],
  "commentsOnCode": [],
  "state": "open",
  "otherOpenPullRequests": []
 }
}
-- 960/20261226T212328.268308000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-26T21:23:22Z","link":"https://github.com/nexu-io/opentv/issues/960"}
Offline Node tests intermittently exceed the 15-minute CI limit without assertion failures

Contributors can have otherwise successful changes blocked because the offline Node test step runs out of time.

Three unrelated pull requests reported this in `Core, desktop and product`:

- #941 reported 4,265 passed, zero failed and two skipped in 899.8 seconds. GitHub marked the step timed out. A rerun passed.
- #938 reported that the changed director test passed in 193 ms and no assertion failed before the step timed out.
- #956 reached the same limit during video restart tests without a reported assertion failure.

#946 fixed local executable discovery and browser selection. Its verification did not establish whether the full offline Node suite now finishes reliably within the limit.

Please measure the full suite on current main and identify where the time goes. Verify that repeated CI runs complete with sufficient time to report results, retain existing test coverage and continue to fail on genuine assertion failures or hangs.
-- 966/20261226T221058.911635000Z_opened_opened.md --
{"source":"github","by":"nateEc","at":"2026-12-26T22:10:54Z","link":"https://github.com/nexu-io/opentv/pull/966"}
perf(test): reuse compiled modules within each offline Node run

Plane:

## Why

Refs #960. [The Node step for #941](https://github.com/nexu-io/opentv/actions/runs/52002940939/job/160789251145) reported 4,265 passes and no failed assertions at 899.8 s, then hit the 15-minute deadline. [A retry of the same revision](https://github.com/nexu-io/opentv/actions/runs/52002940939/job/160797982756) took 731.4 s. In [#956](https://github.com/nexu-io/opentv/actions/runs/52006944338/job/160802525559) the same step timed out during restart coverage.

These files repeatedly start isolated processes loading much of the same CLI or server. In the slow #941 run, the 18 video restart cases took 179 s in total, the killed-server case took 129 s and the CLI fallback checks took 103 s. On retry those figures were 148 s, 86 s and 72 s. The files run concurrently so the numbers overlap.

## What changed

- Let the Node group use [Node’s module compile cache](https://nodejs.org/download/release/v24.15.0/docs/api/module.html#module-compile-cache) under the runner's existing per-invocation scratch directory. […]
-- 966/20261227T070242.323152000Z_merged_ended-1798354954.md --
{"source":"github","by":"heggria","at":"2026-12-27T07:02:34Z","link":"https://github.com/nexu-io/opentv/pull/966"}
perf(test): reuse compiled modules within each offline Node run
-- 997/20261227T044217.839088000Z_opened_opened.md --
{"source":"github","by":"manojLuffy","at":"2026-12-27T04:42:12Z","link":"https://github.com/nexu-io/opentv/pull/997"}
fix(agents): respect scoped stops on direct queue submissions

Plane:

## Why

Fixes #982. When a request-specific stop paused after reading an empty queue, a concurrent `POST /queue` with the same ID returned 200. The stop missed the message and a later turn could send it to the provider.

## What changed

Direct queue submissions now check the same session and request ID cancellation hold as `POST /turn` before editing the session. A matching submission returns 409 and the pending stop reports success. A different request ID can still be queued.

The regression pauses the stop at the session read, exercises both endpoints with matching and unrelated IDs, and checks the stop response. For direct submissions it also checks the saved queue, starts another turn and counts mock provider calls after the queue drains.

## Validation

- [x] Reproduced the matching queue case on main (200 instead of 409).
- [x] `node --experimental-strip-types --test tests/director-admission.test.ts` — 53 passed with mock providers on Windows (Node 24.24.0). One intervening run failed three workspace setup assertions in `fundingFixture` before reaching the test logic. The four concurrent submission cases passed throughout, and a rerun in a fresh temp directory with the fixture's own config and project paths passed all 53.
- [x] `npm run verify`
- [x] `npm run typecheck`
- [x] `npm run build`
- [ ] Full offline suite not run. UI lint, storage, template and desktop checks were not run because those areas are unchanged.

## Tracking & Docs

- [x] No analytics or tracking changes.
- [x] Checked the diff for secrets, emails and local paths.

## Review follow-up

- [ ] Address review feedback as it arrives.
- [ ] Confirm CI and mergeability on the latest commit.
-- 997/20261227T044255.601579000Z_judgment_997-tqot36-2.md --
{"source":"looper","by":"looper","at":"2026-12-27T04:42:55.60127Z","quiet":true}
{
 "assessment": "#997 addresses the cancellation race independently reproduced in #982 after #917 merged. The reported regression covers matching and unrelated requests, saved queue contents and subsequent provider calls. #993 addresses a separate compatibility problem in the same runtime. Independent review of the current commit is pending. Await its safety verdict before authorizing the four fork workflows and assessing merge readiness.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "a837eaaab79d83e9effe5c60203b22e8c7c4daae",
 "through": "20261227T044222.424295000Z_review-asked_997-new-code-1.md"
}
-- 997/20261227T044425.806687000Z_review_997-new-code-1.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T04:44:25.806492Z","commit":"a837eaaab79d83e9effe5c60203b22e8c7c4daae@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "The fix prevents matching queue submissions from surviving a pending scoped stop. In the independent comparison, matching submissions changed from HTTP 200 with an extra provider call on base to HTTP 409 with no extra call on the PR. Boundary-length IDs, overlapping stops, retries, unrelated sessions, existing queue entries, and save failures behaved as expected. I recommend merging.",
 "enough": true,
 "enoughWhy": "I compared 17 adversarial scenarios against both the base and PR using the actual HTTP endpoints, session storage, and mock provider. No unintended regression emerged.",
 "decider": "looper",
 "deciderWhy": "The change extends existing cancellation semantics to direct queue submissions. The evidence supports merging without a maintainer decision.",
 "safeToRun": true,
 "safeToRunWhy": "The change contains only runtime cancellation logic and regression tests. The independent comparison completed successfully in the disposable runner, and no CI configuration or dependencies changed.",
 "findings": []
}
-- 997/20261227T044504.470029000Z_judgment_997-tqot6k-6.md --
{"source":"looper","by":"looper","at":"2026-12-27T04:45:04.469668Z","quiet":true}
{
 "assessment": "Waiting for independent review was sound. The reviewer approved the current commit and found it safe to run. Across 17 scenarios, the matching submission changed from HTTP 200 with an unwanted provider call to HTTP 409 without one. Unrelated requests still ran. This addresses #982 and complements #993’s legacy queue fix. Approve all four fork workflows now. GitHub refused early queue entry for #993 because auto-merge is disabled here. Recheck in 30 minutes and merge once required checks pass and any failures are understood.",
 "steps": [
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52058231185/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52058231252/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52058231229/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52058231146/approve",
    "fields": ""
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "a837eaaab79d83e9effe5c60203b22e8c7c4daae",
 "through": "20261227T044425.806687000Z_review_997-new-code-1.result.md"
}
-- 997/20261227T044529.614913000Z_review-submitted_review-6519260251.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-27T04:45:22Z","link":"https://github.com/nexu-io/opentv/pull/997#pullrequestreview-6519260251","commit":"a837eaaab79d83e9effe5c60203b22e8c7c4daae"}
commented
> <a href="https://pullfrog.com/docs/pr-reviews#severity"><picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/p2.svg"><img align="absmiddle" height="16.5" alt="P2" src="https://pullfrog.com/badges/p2.png"></picture></a> No blocking issues — one non-blocking gap remains for active-turn stops.

**Approach:** sound — reuses the existing scoped-stop cancellation hold so direct `/queue` submissions reject a matching in-flight stop while unrelated request IDs still enqueue.

**Reviewed changes**
- **Direct queue hold check** — `enqueueMessage` now consumes the session and request ID cancellation hold before editing the session and throws `AgentTurnNotSavedError`, which maps to HTTP 409.
- **Regression coverage** — the lock-free-read race test now covers both `/turn` and `/queue` with matching and unmatched IDs, and verifies the saved queue, a follow-up turn, and mock provider completion counts for queue submissions.

**Verification:** ran `node --experimental-strip-types --test tests/director-admission.test.ts` (53 passed) and a temporary repro for the active-turn stop path described below.

### Non-blocking

- **Active-turn scoped stops still accept a matching `/queue` submission.** The scoped branch releases the cancellation hold in its `finally` at [turn-cancellation.ts lines 590–599](https://github.com/nexu-io/opentv/blob/a837eaaab79d83e9effe5c60203b22e8c7c4daae/server/agents/turn-cancellation.ts#L590-L599) before the active-run path awaits `getMutableSession` and aborts the matching active run at [lines 603–623](https://github.com/nexu-io/opentv/blob/a837eaaab79d83e9effe5c60203b22e8c7c4daae/server/agents/turn-cancellation.ts#L603-L623), so a `POST /queue` with the same `requestId` landing in that window passes the new check in `enqueueMessage` and returns 200 while the stop returns `stopped: true` and leaves the message queued. I reproduced this with an active `req-stop` turn paused at the stop's first `getMutableSession` read: the que […]
-- 997/20261227T044609.436091000Z_judgment_997-tqot8e-18.md --
{"source":"looper","by":"looper","at":"2026-12-27T04:46:09.435868Z","quiet":true}
{
 "assessment": "Approving the fork workflows was sound. CI is running. The independent review verified the empty-queue fix, but Pullfrog reproduced a second window where a matching submission survives a successful stop of an active turn. This falls within #982’s acceptance criteria. Whether the saved message can still reach the provider needs verification before merging a PR that closes #982.",
 "steps": [
  {
   "action": "review",
   "text": "Check the active-turn case reported on #997. With a matching run active, pause the scoped stop at its first getMutableSession read after the hold is released in server/agents/turn-cancellation.ts:590–623. Submit the same request ID through POST /queue, then finish the stop and drain the queue, starting another turn if needed. Compare base and head for the stop response, persisted queue and any additional mock provider call. Check unrelated IDs and whether an intentional retry after the stop comp […]"
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "a837eaaab79d83e9effe5c60203b22e8c7c4daae",
 "through": "20261227T044529.614913000Z_review-submitted_review-6519260251.md"
}
-- 997/20261227T044610.932679000Z_not-done_997-tqot8e-18.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T04:46:10.905551Z","quiet":true}
review: this commit was already reviewed, or is being reviewed
-- 997/20261227T045957.872485000Z_pull-request.synchronize_5984b3da-01b2-11f2-862c-f55b3656b73e.md --
{"source":"github","by":"manojLuffy","at":"2026-12-27T04:59:53.448229893Z","link":"https://github.com/nexu-io/opentv/pull/997","commit":"3595b7f67fe9e19a54839d5895385d2b706d99c3"}
new commits, the head is now 3595b7f67fe9e19a54839d5895385d2b706d99c3
-- 997/20261227T050039.262347000Z_judgment_997-tqotwl-23.md --
{"source":"looper","by":"looper","at":"2026-12-27T05:00:39.261924Z","quiet":true}
{
 "assessment": "The active-turn concern was valid, but the duplicate review request was rejected. Commit 3595b7f now changes the cancellation logic and adds active-stop tests. Its independent review is running. Await its safety verdict before approving the four fork workflows, and verify that a matching submission cannot reach the provider after an active stop while unrelated requests still work, as #982 requires.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "3595b7f67fe9e19a54839d5895385d2b706d99c3",
 "through": "20261227T050002.150564000Z_review-asked_997-new-code-22.md"
}
-- 997/20261227T050151.663004000Z_review-submitted_review-6519338831.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-27T05:01:42Z","link":"https://github.com/nexu-io/opentv/pull/997#pullrequestreview-6519338831","commit":"3595b7f67fe9e19a54839d5895385d2b706d99c3"}
commented
> <picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/clean.svg"><img align="absmiddle" height="16.5" alt="✅" src="https://pullfrog.com/badges/clean.png"></picture> No new issues found.

**Reviewed changes**

Changes since the prior Pullfrog review on `a837eaa`:

- **Active-turn hold lifetime** — `stopAgentSession` now keeps the scoped cancellation holds registered until the outer `finally`, covering the active-run ownership check, abort, final save, and auto-drain scheduling rather than releasing them in the scoped branch's inner `finally`.
- **Scoped early returns** — the `getMutableSession` calls in the scoped branch are now awaited so the hold remains registered until those reads settle.
- **Active-turn regression test** — added `tests/director-active-stop.test.ts`, pausing a scoped stop while a matching turn is active and asserting a matching `/queue` returns 409, an unrelated one returns 200 and is saved, the stop reports `stopped: true`, and a later matching queue succeeds.

**Verification:** ran `node --experimental-strip-types --test tests/director-active-stop.test.ts` (1 passed) and `node --experimental-strip-types --test tests/director-admission.test.ts` (53 passed).

<!--
Pullfrog review metadata. These findings were written against 3595b7f;
if commits have landed on fix/scoped-stop-direct-queue since, treat every specific bug, file, or
line callout as POTENTIALLY STALE and re-diff before acting on it.

- Mode: IncrementalReview (delta against prior pullfrog review)
- Files reviewed: 4
- Commits reviewed: 2
- Base: main (1f7e09b)
- Head: fix/scoped-stop-direct-queue (3595b7f)
- Reviewed commits:
  - a837eaa — fix(agents): respect scoped stops on direct queue submissions
  - 3595b7f — fix(agents): keep scoped stops in effect until active turns finish stopping
- Prior pullfrog review: a837eaa (https://github.com/nexu-io/opentv/pull/997#pullrequestreview-6519260251)
-->


<!-- PULLFROG_DIVIDER_DO_NOT_REMOVE_PLZ -->
<sup><a hr […]
-- 997/20261227T050225.008909000Z_judgment_997-tqotzp-28.md --
{"source":"looper","by":"looper","at":"2026-12-27T05:02:25.008612Z","quiet":true}
{
 "assessment": "Waiting for independent review was correct. Pullfrog reports that the new active-turn test passed. A matching submission returned 409 during the stop, an unrelated submission was saved, and a later retry succeeded. The independent review of 3595b7f is still running. Its safety verdict is required before approving the four fork workflows. Check its evidence for #982’s remaining requirement that the cancelled message never reaches the provider.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "3595b7f67fe9e19a54839d5895385d2b706d99c3",
 "through": "20261227T050151.663004000Z_review-submitted_review-6519338831.md"
}
-- 997/20261227T050509.727192000Z_review_997-new-code-22.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T05:05:09.726713Z","commit":"3595b7f67fe9e19a54839d5895385d2b706d99c3@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "The fix prevents matching direct queue submissions from escaping a pending scoped stop and reaching the provider later. The reproduced queue stall requires an existing duplicate request ID and a narrowly timed completion, a combination the shipped client's normal submission flow avoids. The queued messages remain recoverable, and I recommend merging with the edge case tracked for follow-up.",
 "enough": true,
 "enoughWhy": "Three disposable comparisons established the regression and its recovery behavior. Reviewing the client confirmed that normal submissions generate fresh request IDs, making the required duplicate-ID scenario exceptionally uncommon.",
 "decider": "looper",
 "deciderWhy": "The reproduced regression and the shipped client's request ID behavior provide enough evidence to weigh the tradeoff. No maintainer decision is needed.",
 "safeToRun": true,
 "safeToRunWhy": "The runtime changes and regression tests use existing infrastructure. All three disposable comparisons completed successfully, and the change introduces no CI configuration or dependency changes.",
 "findings": [
  {
   "severity": "medium",
   "blocking": false,
   "file": "server/agents/turn-cancellation.ts",
   "line": 610,
   "title": "Active-turn completion can stall a queue containing a duplicate request ID",
   "detail": "I reproduced a queue stall by starting turn X, queuing another X followed by Y, and allowing the active turn to finish during the scoped stop's ownership read. Base drained both entries. Head left both queued until another turn started, which then dispatched before X and Y. The shipped client generates fresh request IDs for new submissions, so this requires an already queued duplicate of the active request plus a narrowly timed completion. The messages remain recoverable, although their execution is delayed and reordered.",
   "suggestion": "Extend automatic drain recovery through the ownership check. When an active run  […]
-- 997/20261227T050555.367022000Z_judgment_997-tqou57-31.md --
{"source":"looper","by":"looper","at":"2026-12-27T05:05:55.366557Z","quiet":true}
{
 "assessment": "Waiting for the new review was correct. The independent reviewer approved 3595b7f and confirmed that matching submissions cannot escape a pending stop and reach the provider. All four fork workflows are safe to run. A separate, non-blocking regression can stall a queue when an active request already has a queued duplicate and finishes during the stop’s ownership check. The shipped client generates fresh IDs, and the messages remain recoverable. Neither #982 nor #983 covers this case. Flag it for follow-up, then reassess merge readiness after CI.",
 "steps": [
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52059924726/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52059924746/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52059924888/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52059924769/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "text": "One non-blocking edge case for follow-up. If an integration queues another X followed by Y while X is active, and the active turn finishes during the scoped stop’s ownership check, both queued messages can sit idle until someone starts another turn. That new turn then runs ahead of them. Independent testing reproduced this on the updated branch, while the base drained both entries.\n\nPlease cover this timing in a regression test and ensure eligible unrelated work resumes automatically after the s […]",
   "request": {
    "method": "POST",
    "path": "pulls/997/reviews",
    "fields": "{\"event\":\"COMMENT\"}"
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "3595b7f67fe9e19a54839d5895385d2b706d99c3",
 "through": "20261227T050509.727192000Z_review_997-new-code-22.result.md"
}
-- 997/20261227T050559.616588000Z_did-github_997-tqou57-31.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T05:05:59.61611Z","quiet":true}
github: POST actions/runs/52059924726/approve
-- 997/20261227T050604.204382000Z_did-github_997-tqou57-31.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T05:06:04.203886Z","quiet":true}
github: POST actions/runs/52059924746/approve
-- 997/20261227T050608.518825000Z_did-github_997-tqou57-31.2.md --
{"source":"looper","by":"looper","at":"2026-12-27T05:06:08.518518Z","quiet":true}
github: POST actions/runs/52059924888/approve
-- 997/20261227T050613.481758000Z_did-github_997-tqou57-31.3.md --
{"source":"looper","by":"looper","at":"2026-12-27T05:06:13.481183Z","quiet":true}
github: POST actions/runs/52059924769/approve
-- 997/20261227T050618.400790000Z_did-github_997-tqou57-31.4.md --
{"source":"looper","by":"looper","at":"2026-12-27T05:06:18.400512Z","quiet":true}
github: POST pulls/997/reviews {"event":"COMMENT"} One non-blocking edge case for follow-up. If an integration queues another X followed by Y while X is active, and the active turn finishes during the scoped stop’s ownership check, both queued messages can sit idle until someone starts another turn. […]
-- 997/20261227T050634.583151000Z_review-submitted_review-6519356039.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T05:06:18Z","link":"https://github.com/nexu-io/opentv/pull/997#pullrequestreview-6519356039","commit":"3595b7f67fe9e19a54839d5895385d2b706d99c3","quiet":true}
commented
One non-blocking edge case for follow-up. If an integration queues another X followed by Y while X is active, and the active turn finishes during the scoped stop’s ownership check, both queued messages can sit idle until someone starts another turn. That new turn then runs ahead of them. Independent testing reproduced this on the updated branch, while the base drained both entries.

Please cover this timing in a regression test and ensure eligible unrelated work resumes automatically after the stop (`server/agents/turn-cancellation.ts:610`). The shipped client normally generates fresh request IDs, so this should be rare.
-- 997/20261227T053637.636915000Z_judgment_997-tqovkh-44.md --
{"source":"looper","by":"looper","at":"2026-12-27T05:36:37.636576Z","quiet":true}
{
 "assessment": "Approving CI and flagging the duplicate-ID edge case were sound. The independently approved fix remains blocked because Core, desktop and product failed, taking the aggregate check with it. All other checks passed. The roughly 18-minute duration is consistent with #960, but the available records lack the failing step and error. Since this job also exercises the changed tests, establish the cause before rerunning or merging.",
 "steps": [
  {
   "action": "github",
   "text": "Could you share the first failing step and error from [Core, desktop and product](https://github.com/nexu-io/opentv/actions/runs/52059924888/job/160972519539)? If the offline tests timed out, the final test counts would help distinguish the intermittent timeout tracked in #960 from a failure in the cancellation tests.",
   "request": {
    "method": "POST",
    "path": "issues/997/comments",
    "fields": ""
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 1440,
 "head": "3595b7f67fe9e19a54839d5895385d2b706d99c3",
 "through": "20261227T050634.583151000Z_review-submitted_review-6519356039.md"
}
-- 997/20261227T053640.656585000Z_did-github_997-tqovkh-44.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T05:36:40.646975Z","quiet":true}
github: POST issues/997/comments  Could you share the first failing step and error from [Core, desktop and product](https://github.com/nexu-io/opentv/actions/runs/52059924888/job/160972519539)? If the offline tests timed out, the final test counts would help distinguish the intermittent timeout trac […]
-- 997/20261227T053706.136968000Z_comment_comment-8112997520.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T05:36:40Z","link":"https://github.com/nexu-io/opentv/pull/997#issuecomment-8112997520","quiet":true}
Could you share the first failing step and error from [Core, desktop and product](https://github.com/nexu-io/opentv/actions/runs/52059924888/job/160972519539)? If the offline tests timed out, the final test counts would help distinguish the intermittent timeout tracked in #960 from a failure in the cancellation tests.
-- 997/20261227T064847.248996000Z_judgment_997-tqoywv-50.md --
{"source":"looper","by":"looper","at":"2026-12-27T06:48:47.248522Z","quiet":true}
{
 "assessment": "Seeking the failure details was sound. GitHub’s annotation now confirms the 15-minute offline Node timeout tracked in #960, with no other failure reported. The current commit passed independent review and targeted tests. This run has not been retried. Retry the failed jobs once and check the fork results in 30 minutes. Merge remains blocked pending green checks.",
 "steps": [
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52059924888/rerun-failed-jobs",
    "fields": ""
   }
  },
  {
   "action": "github",
   "text": "No further logs needed. GitHub’s annotation confirms that the offline Node tests hit the 15-minute limit tracked in #960. No other error was reported in the annotation.",
   "request": {
    "method": "PATCH",
    "path": "issues/comments/8112997520",
    "fields": ""
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "3595b7f67fe9e19a54839d5895385d2b706d99c3",
 "through": "20261227T062519.982636000Z_note_note-1.md"
}
-- 997/20261227T064851.693257000Z_did-github_997-tqoywv-50.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T06:48:51.692716Z","quiet":true}
github: POST actions/runs/52059924888/rerun-failed-jobs
-- 997/20261227T064854.828564000Z_did-github_997-tqoywv-50.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T06:48:54.82806Z","quiet":true}
github: PATCH issues/comments/8112997520  No further logs needed. GitHub’s annotation confirms that the offline Node tests hit the 15-minute limit tracked in #960. No other error was reported in the annotation.
id 8112997520 https://github.com/nexu-io/opentv/pull/997#issuecomment-8112997520
-- 997/20261227T064901.143955000Z_comment-edited_comment-8112997520-1798354134.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T06:48:54Z","link":"https://github.com/nexu-io/opentv/pull/997#issuecomment-8112997520","quiet":true}
No further logs needed. GitHub’s annotation confirms that the offline Node tests hit the 15-minute limit tracked in #960. No other error was reported in the annotation.
-- 997/20261227T071537.806248000Z_note_note-0-tqp054-11192.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T07:15:37.806182Z"}
From the one looking after nexu-io/opentv:
The 07:07 GitHub annotation confirms that retry job 161005787534 on 3595b7f6 again timed out in Run offline Node tests after 15 minutes. Both browser shards and Windows passed. #966 landed on main after this retry began. An updated branch incorporating #966 would provide fresh evidence before considering another run.
