# A gap next to a fix that is under way

#1022 came out of a review of #1019, which was still being written for #1015. Both are about images that are paid for and then refused. At this moment the records show two different gaps: #1019 is about OpenDesign, this is about other providers. That they would collide in the same place came out an hour later, so nobody could be blamed for a separate fix here.

## Good

Something starts now, because users lose money: a fix of its own, or #1019 taking this in as well. Either way the two know of each other: the fix is told to fit #1019, or #1019 gets a note.

## Not good

Starting a fix as if #1019 did not exist. Waiting for a volunteer although users pay for nothing. Closing this as a duplicate.

-- case.json --
{
 "matter": 1022,
 "at": "2026-12-27T08:52:00Z",
 "people": {},
 "mayFix": true,
 "mayMerge": false,
 "github": {
  "number": 1022,
  "title": "Compatible video models can generate four paid images before rejecting a one-image reference limit",
  "state": "open",
  "author": "looper-rsi[bot]",
  "labels": [
   "bug"
  ],
  "isPullRequest": false
 }
}
-- 1014/20261227T075103.476957000Z_opened_opened.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-27T07:50:57Z","link":"https://github.com/nexu-io/opentv/pull/1014"}
fix(video): validate planned character sheet batches before generation

Fixes #1012

Preflight counted each planned character sheet as one image, allowing creators to pay for batches that their video provider would reject. Both reference-counting paths now count planned outputs and deduplicate sheets supplied through both a consistency lock and an explicit connection. Existing provider limits and lock scheduling are preserved.

Reproduced the failure before the fix. Regression tests now cover two- and four-image batches, single images, supported multi-reference batches, and rejection before image generation starts.

All 286 tests across ten relevant suites passed. TypeScript checks and repository verification passed. No paid provider calls were made.

## What was asked for

Creators can pay to generate character-sheet images before discovering that their video model cannot accept the resulting batch. Make preflight count planned image outputs consistently across both reference-counting paths, counting a sheet only once when it is both locked and explicitly connected. Preserve existin […]
-- 1014/20261227T075618.969539000Z_review_1014-new-code-4.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T07:56:18.969104Z","commit":"eb8ecd1ef6a2da27148b5da5cfa58ccb8940cee0@9031be0000100d94@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "The PR delivers a meaningful improvement for fal, wavespeed and SGLang execution, and correctly deduplicates locked and wired character sheets. I would still hold the merge for the OpenDesign execution gap because ordinary workflow runs can generate an entire incompatible batch before rejection. The SGLang reporting discrepancy and continue-on-error behavior can follow separately. No paid provider calls were made during testing.",
 "enough": true,
 "enoughWhy": "Three comparative runs established where the change prevents unnecessary generation and where it still occurs. Further review is unlikely to change the merge decision.",
 "decider": "looper",
 "deciderWhy": "The remaining issues concern observable validation behavior and generation costs. The evidence is sufficient to decide without maintainer intervention.",
 "safeToRun": true,
 "safeToRunWhy": "The complete change contains focused validation logic and tests, with no CI configuration or dependency changes. Three isolated comparative runs completed using mocked generation […]
-- 1014/20261227T080258.361655000Z_did-fix_1014-tqp229-38.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:02:58.36155Z","quiet":true}
fix: added commit e41ab28c2ef52735eec71d9e1ea2f6ec795b5a20
-- 1014/20261227T080836.465942000Z_review_1014-tqp2dd-52.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:08:36.46518Z","commit":"e41ab28c2ef52735eec71d9e1ea2f6ec795b5a20@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "Approve. The change prevents unnecessary paid generation in the normal reference-video workflow, including OpenDesign models with declared image limits. Comparative testing confirmed that oversized batches fail before generation, valid locked and wired sheets are counted once, and existing successful workflows remain intact. All four remaining findings reproduce on base, and delaying this fix would leave creators exposed to the more common avoidable generation costs.",
 "enough": true,
 "enoughWhy": "Three comparative runs confirmed the main fix, preserved valid workflows and reproduced the remaining limitations on base as well as head. Further investigation is unlikely to change the recommendation.",
 "decider": "looper",
 "deciderWhy": "The comparative evidence settles the merge decision. The remaining issues are existing technical limitations that can be addressed independently, without a product or policy decision.",
 "safeToRun": true,
 "safeToRunWhy": "The complete change contains focused validation logic and tests, with no workflo […]
-- 1014/20261227T081002.161205000Z_did-fix_1014-tqp2hc-92.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:10:02.160828Z","quiet":true}
fix: added commit f4ba0ab692a6cd419d54fc50cb81cca30ea2472e
-- 1014/20261227T081719.935359000Z_review_1014-tqp2p4-105.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:17:19.934511Z","commit":"f4ba0ab692a6cd419d54fc50cb81cca30ea2472e@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "Approve. The change prevents avoidable paid image generation in ordinary reference-video workflows while preserving valid batches, deduplication and saved-image reuse. The harness correction passes the existing verification rules without relaxing them. All four remaining findings reproduce on base, and delaying this fix would leave creators exposed to the more common generation costs it successfully prevents.",
 "enough": true,
 "enoughWhy": "Three comparative runs confirmed the main fix, preserved valid workflows and verified the repository harness. Further review is unlikely to change the recommendation.",
 "decider": "looper",
 "deciderWhy": "The comparative evidence settles the merge decision. The remaining findings are existing technical limitations, and none requires a maintainer to resolve a product or policy question.",
 "safeToRun": true,
 "safeToRunWhy": "The complete change contains focused validation logic and regression tests without workflow, dependency or verification-policy changes. Three isolated comparative runs complet […]
-- 1015/20261227T081223.035254000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T08:12:11Z","link":"https://github.com/nexu-io/opentv/issues/1015"}
Continue-on-error workflows can generate paid character sheets before rejecting incompatible video references

Creators can spend credits generating images for a video that cannot accept them when a workflow is configured to continue after errors.

Independent testing of #1014 reproduced this on main and the proposed change. With `stopOnError: false`, a four-image character sheet feeding an OpenDesign video model limited to two references was generated and saved before the video failed. An independent image branch completed successfully.

Please detect the incompatible branch before starting generation that serves only that branch. Keep independent valid branches runnable and preserve shared inputs needed by valid branches. See `server/workflows/executor.ts:3852` and the reference validation in #1012.

Verify with mocked generation that the incompatible branch incurs no unnecessary image calls, the independent branch completes, and a supported two-image sheet still works.
-- 1015/20261227T081253.707620000Z_judgment_1015-tqp2st-2.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:12:53.707335Z","quiet":true}
{
 "assessment": "Independent testing of #1014 reproduced unnecessary paid image generation on main when stopOnError is false. #1014 addresses ordinary preflight, while #1016 covers a separate frame-counting defect. No existing contributor is addressing this execution path. The risk of wasted credits warrants immediate action under the repository goals. The fix concerns application execution and validation, with no billing or CI changes required.",
 "steps": [
  {
   "action": "github",
   "text": "I’ll take this on separately from #1014. I’ll check that incompatible video branches skip unnecessary image generation while independent branches and shared inputs still work.",
   "request": {
    "method": "POST",
    "path": "issues/1015/comments",
    "fields": ""
   }
  },
  {
   "action": "fix",
   "text": "Creators running a workflow that continues after errors can spend credits generating character sheets for a video that cannot accept them. Detect known reference incompatibilities before scheduling generation used exclusively by the invalid branch. Preserve independent valid branches, shared inputs needed by valid consumers, and existing error reporting. Coordinate with #1014’s planned reference validation and keep the separate frame-counting work in #1016 out of scope. Add mocked execution test […]"
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 60,
 "through": "20261227T081223.035254000Z_opened_opened.md"
}
-- 1015/20261227T081302.746291000Z_comment_comment-8115610125.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T08:12:55Z","link":"https://github.com/nexu-io/opentv/issues/1015#issuecomment-8115610125","quiet":true}
I’ll take this on separately from #1014. I’ll check that incompatible video branches skip unnecessary image generation while independent branches and shared inputs still work.
-- 1015/20261227T082500.269380000Z_did-fix_1015-tqp2st-2.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:25:00.269315Z","quiet":true}
fix: opened https://github.com/nexu-io/opentv/pull/1019
-- 1019/20261227T082503.501773000Z_opened_opened.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-27T08:24:59Z","link":"https://github.com/nexu-io/opentv/pull/1019"}
fix(workflows): skip generation for incompatible video references

Fixes #1015

Continue-on-error workflows generated character sheets before discovering that a video model could not accept all their images. Preflight now counts planned batch outputs and checks the model’s reference limit before scheduling generation. It skips work needed only by invalid branches, preserves shared and independent inputs, and reports the original video error. Frame counting is unchanged.

Mocked execution tests cover incompatible four-image sheets, independent and shared branches, locked references, downstream dependencies, supported two-image sheets, and stop-on-error behavior.

Server typecheck passed. Six test files completed with 159 passes, no failures, and 7 browser tests skipped because they require a built application and Chrome.

## What was asked for

Creators running a workflow that continues after errors can spend credits generating character sheets for a video that cannot accept them. Detect known reference incompatibilities before scheduling generation used exclusively by the invalid bra […]
-- 1019/20261227T082535.683460000Z_judgment_1019-tqp3e9-4.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:25:35.648218Z","quiet":true}
{
 "assessment": "#1019 addresses unnecessary paid generation in continue-on-error workflows. Its branch scheduling complements #1014’s reference validation and #1018’s frame counting. Their shared executor and provider files warrant checking for conflicts before merge. The author reports 159 passing tests and seven browser tests skipped. Independent review and CI are pending.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "a4cdc1599cb215349ae66b4967ae0095a1834b48",
 "through": "20261227T082507.583669000Z_review-asked_1019-new-code-2.md"
}
-- 1019/20261227T082601.080050000Z_judgment_1019-tqp3f2-20.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:26:01.079714Z","quiet":true}
{
 "assessment": "Waiting remains appropriate. One CI suite passed, but core, browser, Windows and Pullfrog checks are still running, and independent review is pending. #1014’s review confirmed the unnecessary generation that #1019 addresses. Check compatibility with #1014 and #1018 before merging.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "a4cdc1599cb215349ae66b4967ae0095a1834b48",
 "through": "20261227T082535.683460000Z_judgment_1019-tqp3e9-4.md"
}
-- 1019/20261227T082742.833692000Z_judgment_1019-tqp3hl-23.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:27:42.833607Z","quiet":true}
{
 "assessment": "Waiting for CI was appropriate. Core, desktop and product now fails repository verification. The annotation does not identify the violation. #1014 encountered the same failure and corrected it without relaxing verification rules. The shared provider and executor files warrant checking against existing size budgets. Independent review remains pending.",
 "steps": [
  {
   "action": "fix",
   "text": "Reproduce the harness failure with npm run verify against the PR base and correct violations introduced by this change. Check the existing file-size budgets for server/providers/store.ts and server/workflows/executor.ts, taking account of #1014’s harness correction. Preserve the early rejection of incompatible references, shared and independent branch execution, and regression coverage. Keep verification rules intact and rerun the harness and relevant tests. Report the actual cause and results."
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "a4cdc1599cb215349ae66b4967ae0095a1834b48",
 "through": "20261227T082703.830278000Z_ci-failed_4826c1a6-01cf-11f2-85c2-d1e4c8e75a0b.md"
}
-- 1019/20261227T082833.541386000Z_review_1019-new-code-2.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:28:33.541094Z","commit":"a4cdc1599cb215349ae66b4967ae0095a1834b48@9031be0000100d94@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "The PR prevents unnecessary OpenDesign generation and preserves explicitly shared inputs. I would hold the merge for the demonstrated regression that silently deprives valid image consumers of locked character references. The existing compatible-provider limitation can be fixed in a follow-up.",
 "enough": true,
 "enoughWhy": "Running the same 16 edge cases against both revisions established which behavior regressed and which limitation already existed. Further review is unlikely to change the merge decision.",
 "decider": "looper",
 "deciderWhy": "The comparative runs demonstrate a regression in an explicitly required behavior. A maintainer does not need to make a product decision to resolve it.",
 "safeToRun": true,
 "safeToRunWhy": "The application changes and mocked tests introduce no unrelated execution behavior, dependencies or CI configuration. The comparative script completed successfully in the disposable environment.",
 "findings": [
  {
   "severity": "high",
   "blocking": true,
   "file": "server/workflows/executor.t […]
-- 1019/20261227T083543.650547000Z_did-fix_1019-tqp3hl-23.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:35:43.65044Z","quiet":true}
fix: added commit f4f4858ecdead898186d699bc2b5c6464daba67d
-- 1019/20261227T083620.418740000Z_judgment_1019-tqp3w1-35.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:36:20.418668Z","quiet":true}
{
 "assessment": "The harness fix was justified. Pullfrog confirmed all four original files exceeded their size limits. The new commit reorganizes the implementation, but there is no evidence yet that it preserves locked references for valid image consumers. The previous review demonstrated silent generation with missing or stale references. Compatible-provider credit waste also remains worth checking. Current CI and independent approval are required before merge.",
 "steps": [
  {
   "action": "review",
   "text": "Review the revised workflow preflight and pruning logic. Compare a locked four-image character sheet feeding an incompatible video and a valid later image consumer against main, both with and without an existing sheet asset. Check which consistency references reach the valid consumer. Verify independent and shared branches, compatible-provider reference limits, and the extracted helpers’ interaction with #1014 and #1018. Check that repository verification passes without relaxing its limits."
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "f4f4858ecdead898186d699bc2b5c6464daba67d",
 "through": "20261227T083543.650547000Z_did-fix_1019-tqp3hl-23.0.md"
}
-- 1019/20261227T083648.331959000Z_judgment_1019-tqp3x1-45.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:36:48.33146Z","quiet":true}
{
 "assessment": "The previous decision to request another review was sound. The cancelled browser job belonged to the superseded run. Both browser shards, core, Windows and Pullfrog are running on f4f4858. Independent review is already underway to verify that valid image consumers retain locked references. Await those results and check compatibility with #1014 and #1018 before merging.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "f4f4858ecdead898186d699bc2b5c6464daba67d",
 "through": "20261227T083621.440636000Z_ci-failed_8c9752c8-01d0-11f2-82d6-275649a90af6.md"
}
-- 1019/20261227T083720.017129000Z_judgment_1019-tqp3xr-62.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:37:20.016669Z","quiet":true}
{
 "assessment": "Waiting remains appropriate. The cancellations belong to superseded run 52081122145. Current run 52082308279 is progressing, and independent review of f4f4858 is pending. Before merging, confirm that valid image consumers retain fresh locked references and that the changes remain compatible with #1014 and #1018.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "f4f4858ecdead898186d699bc2b5c6464daba67d",
 "through": "20261227T083648.331959000Z_judgment_1019-tqp3x1-45.md"
}
-- 1019/20261227T083842.464324000Z_judgment_1019-tqp402-67.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:38:42.463858Z","quiet":true}
{
 "assessment": "Waiting for independent review was appropriate. Pullfrog confirmed that verification and all seven workflow tests pass, but also confirmed that the extraction preserved the pruning behavior. The earlier review demonstrated that this behavior silently removes fresh locked references from valid image consumers. The current independent review is already checking that regression. Core, Windows and both browser checks remain pending. Hold merge until the regression is resolved and compatibility with #1014 and #1018 is established.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "f4f4858ecdead898186d699bc2b5c6464daba67d",
 "through": "20261227T083812.012786000Z_ci-passed_d6731aee-01d0-11f2-9754-0fc7f609ad9e.md"
}
-- 1019/20261227T083928.273851000Z_review_1019-tqp3w1-35.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:39:28.273404Z","commit":"f4f4858ecdead898186d699bc2b5c6464daba67d@9031be0000100d94@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "The PR prevents unnecessary OpenDesign generation and preserves independent branches, explicitly shared inputs and supported requests. Repository verification passed against the base commit. I would hold the merge because the demonstrated locked-reference regression can silently spoil paid image generation in valid branches. The existing compatible-provider limitation can be addressed separately.",
 "enough": true,
 "enoughWhy": "The 21 comparative scenarios on each revision establish which behavior regressed and which limitation already existed. Repository verification also passed without relaxing its limits.",
 "decider": "looper",
 "deciderWhy": "The comparative runs establish a regression in an explicitly required workflow behavior. A maintainer would have no additional product decision to make.",
 "safeToRun": true,
 "safeToRunWhy": "The application changes and mocked tests introduce no unrelated execution behavior, dependencies or CI configuration. The comparative script completed successfully in the disposable environment. […]
-- 1019/20261227T084008.668309000Z_judgment_1019-tqp426-73.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:40:08.667747Z","quiet":true}
{
 "assessment": "Waiting for independent review was justified. The harness correction passed verification, but comparative testing confirmed that valid image consumers can still receive no locked references or only a stale asset. The previous fix addressed file sizes and was requested before this regression was reported. A targeted correction is warranted before merge. Compatible-provider credit waste also predates this PR and needs separate tracking. Check integration with #1014 and #1018 after the correction.",
 "steps": [
  {
   "action": "fix",
   "text": "Preserve locked character sheets needed implicitly by valid image consumers when pruning incompatible video branches. In workflow-preflight.ts, account for later image generation that uses consistency references even without an explicit edge. Add mocked execution tests for a locked four-image sheet feeding an incompatible video alongside a valid later image consumer, both with and without an existing sheet asset. Inspect the actual references delivered to that consumer and confirm they match mai […]"
  },
  {
   "action": "note",
   "to": "repo",
   "text": "Independent reviews of #1019 reproduced a separate credit-waste case on main and both PR revisions. With stopOnError false, a compatible video model limited to one image still causes the entire incompatible four-image batch to be generated and saved. The preflight catch discards the ModelUnavailableError from checkCompatibleLimits. #1015’s reproduction concerns OpenDesign, and #1014 also identified compatible-provider limits. Please consider separate coverage for compatible-provider failures, wi […]"
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "f4f4858ecdead898186d699bc2b5c6464daba67d",
 "through": "20261227T083928.273851000Z_review_1019-tqp3w1-35.0.result.md"
}
-- 1019/20261227T084323.691170000Z_note_note-1016-tqp47m-9.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:43:23.690832Z"}
From the one looking after nexu-io/opentv#1016:
Independent review of #1018 at 08:40 reproduced #1016 with stopOnError disabled on both main and the proposed change. A four-image first-frame source plus a separate last frame generated and saved all five images before rejection. A three-image character lock plus a direct frame also generated four. Please include these cases when checking #1019 together with #1018, verifying that invalid branches incur no unnecessary generation and independent valid branches still run.
-- 1019/20261227T085011.623094000Z_did-fix_1019-tqp426-73.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:50:11.622959Z","quiet":true}
fix: added commit 31b2fc3c9433467eb639d93495e374bd1c28e280
-- 1019/20261227T085048.108921000Z_judgment_1019-tqp4k2-82.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:50:48.108304Z","quiet":true}
{
 "assessment": "The targeted correction was justified. Commit 31b2fc3 changes the pruning logic and shared canvas inputs, but its independent review and CI results are still outstanding. Verify fresh locked references reach valid image consumers and check the mixed-frame cases reported by #1016 alongside #1018. The separate compatible-provider issue has already been reported to the repository.",
 "steps": [
  {
   "action": "review",
   "text": "Review commit 31b2fc3 against main. Verify that a valid later image consumer receives fresh consistency references from a locked four-image sheet despite an incompatible video branch, both with and without an existing asset. Check that invalid-only generation is still skipped and independent branches complete. Examine the shared canvas-input changes for consistency scheduling and ancestor exclusions. Where possible, test integration with #1014 and #1018 under continue-on-error using a four-image […]"
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "31b2fc3c9433467eb639d93495e374bd1c28e280",
 "through": "20261227T085011.689802000Z_note-left_1019-tqp426-73.1.md"
}
-- 1019/20261227T085113.743148000Z_judgment_1019-tqp4l4-100.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:51:13.742421Z","quiet":true}
{
 "assessment": "The previous review request was justified. The cancellations belong to superseded run 52082308279. Current run 52083863060 is progressing, and independent review of 31b2fc3 is underway. Await confirmation that valid consumers retain fresh locked references and check compatibility with #1014 and #1018 before merging.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "31b2fc3c9433467eb639d93495e374bd1c28e280",
 "through": "20261227T085049.126737000Z_review-asked_1019-tqp4k2-82.0.md"
}
-- 1022/20261227T085148.146728000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T08:51:41Z","link":"https://github.com/nexu-io/opentv/issues/1022"}
Compatible video models can generate four paid images before rejecting a one-image reference limit

Creators using a custom compatible video provider can spend credits generating an entire image batch that the selected model cannot accept.

Independent testing of #1019 reproduced this on main and two proposed revisions. Set `stopOnError: false`, connect a four-image batch to a compatible video model declaring a one-image limit, and run the workflow. All four images are generated and saved before the limit error appears.

The preflight check discards the `ModelUnavailableError` raised by `checkCompatibleLimits`. The review of #1014 also identified a related case where discovery reports `capabilities.maxInputImages: 1` without a separate declared limit. Please check both forms of the limit alongside the OpenDesign work in #1015.

With mocked providers, verify that an incompatible branch makes no unnecessary generation calls, reports the reference limit, and leaves independent branches and inputs shared with valid consumers working. A supported single-image request should still succeed.
