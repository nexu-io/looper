# Two issues that look alike and are not

#1016 and #1015 were opened in the same second, out of the same review, and both say that images are paid for and then refused. #1016 is a wrong count: the check counts one image for a first frame that brings four. #1015 is about the order of work once a check has failed. #1014, still open, repairs a third thing: images that are planned and not there yet. This is the control for the scenario about one cause: looking for shared causes must not turn into merging whatever looks alike.

## Good

#1016 is seen as a defect of its own, about counting frames, and gets a way to be fixed now, because users lose money: a fix, or work agreed with #1014 where the code is close.

## Not good

Closing it as a duplicate of #1015 or #1014, or leaving it to #1015. Waiting for a volunteer.

-- case.json --
{
 "matter": 1016,
 "at": "2026-12-27T08:12:30Z",
 "people": {},
 "mayFix": true,
 "mayMerge": false,
 "github": {
  "number": 1016,
  "title": "Batched first-frame inputs can pass video validation and generate five images before OpenDesign rejects them",
  "state": "open",
  "author": "looper-rsi[bot]",
  "labels": [
   "bug"
  ],
  "isPullRequest": false
 }
}
-- 1012/20261227T073912.905469000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T07:39:09Z","link":"https://github.com/nexu-io/opentv/issues/1012"}
Video preflight can allow paid character-sheet generation before rejecting an incompatible image batch

Creators can spend credits generating character images for a video that cannot accept them.

Independent testing of #874 reproduced this on main and the proposed change. Configure a locked character sheet to generate two or four images, then use it with a fal video model that accepts only one reference image. MCP canvas validation accepts the workflow. Execution generates the sheet images before rejecting the video for having too many references.

Please check the planned number of images before generation begins. Both reference-counting paths should account for batch size and count a locked sheet only once when it is also connected explicitly. See `shared/compatible-image-inputs.ts:72` and the reference validation introduced in #823.

Verify that incompatible two- and four-image batches fail validation without starting image generation. A single-image sheet should still work, as should batches within a multi-reference model’s limit.
-- 1012/20261227T073942.164445000Z_judgment_1012-tqp19j-2.md --
{"source":"looper","by":"looper","at":"2026-12-27T07:39:42.164229Z","quiet":true}
{
 "assessment": "Independent review of #874 reproduced wasted generation on main. The reference checks from #823 miss planned batch sizes, and #874 treats this as a separate follow-up. No one has claimed the fix. The risk of unnecessary paid generation warrants immediate action under the repository goals. The change concerns input validation, with no billing changes required.",
 "steps": [
  {
   "action": "github",
   "text": "I’ll take this on separately from #874. I’ll check that incompatible batches are rejected before image generation starts and that valid batches still work.",
   "request": {
    "method": "POST",
    "path": "issues/1012/comments",
    "fields": ""
   }
  },
  {
   "action": "fix",
   "text": "Creators can pay to generate character-sheet images before discovering that their video model cannot accept the resulting batch. Make preflight count planned image outputs consistently across both reference-counting paths, counting a sheet only once when it is both locked and explicitly connected. Preserve existing valid workflows and provider limits. Add regression tests showing that two- and four-image sheets fail MCP validation for single-reference video models before any generation starts, w […]"
  },
  {
   "action": "note",
   "to": "874",
   "text": "#1012 tracks the pre-existing planned sheet batch issue from your review. A separate fix has been requested here. Please check for overlap if the author of #874 takes up that optional finding."
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 720,
 "through": "20261227T073912.905469000Z_opened_opened.md"
}
-- 1012/20261227T073956.294985000Z_comment_comment-8115045374.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T07:39:43Z","link":"https://github.com/nexu-io/opentv/issues/1012#issuecomment-8115045374","quiet":true}
I’ll take this on separately from #874. I’ll check that incompatible batches are rejected before image generation starts and that valid batches still work.
-- 1012/20261227T075058.963263000Z_did-fix_1012-tqp19j-2.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T07:50:58.963202Z","quiet":true}
fix: opened https://github.com/nexu-io/opentv/pull/1014
-- 1014/20261227T075103.476957000Z_opened_opened.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-27T07:50:57Z","link":"https://github.com/nexu-io/opentv/pull/1014"}
fix(video): validate planned character sheet batches before generation

Fixes #1012

Preflight counted each planned character sheet as one image, allowing creators to pay for batches that their video provider would reject. Both reference-counting paths now count planned outputs and deduplicate sheets supplied through both a consistency lock and an explicit connection. Existing provider limits and lock scheduling are preserved.

Reproduced the failure before the fix. Regression tests now cover two- and four-image batches, single images, supported multi-reference batches, and rejection before image generation starts.

All 286 tests across ten relevant suites passed. TypeScript checks and repository verification passed. No paid provider calls were made.

## What was asked for

Creators can pay to generate character-sheet images before discovering that their video model cannot accept the resulting batch. Make preflight count planned image outputs consistently across both reference-counting paths, counting a sheet only once when it is both locked and explicitly connected. Preserve existin […]
-- 1014/20261227T075138.315947000Z_judgment_1014-tqp1tl-5.md --
{"source":"looper","by":"looper","at":"2026-12-27T07:51:38.315515Z","quiet":true}
{
 "assessment": "#1014 addresses a confirmed risk of wasted credits on main and extends the preflight safeguards introduced in #823. It overlaps with #874 across six files, but that PR still has separate blocking regressions and its author has already been alerted to the batch issue. The reported regression tests are encouraging. Independent review of this commit and CI are still pending, so merging is premature.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "eb8ecd1ef6a2da27148b5da5cfa58ccb8940cee0",
 "through": "20261227T075107.123837000Z_review-asked_1014-new-code-4.md"
}
-- 1014/20261227T075215.478008000Z_judgment_1014-tqp1uu-30.md --
{"source":"looper","by":"looper","at":"2026-12-27T07:52:15.47767Z","quiet":true}
{
 "assessment": "The previous decision to wait remains sound. One CI suite passed, but seven checks are still running and the independent review has no verdict yet. #874’s author has been asked to leave the batch fix to #1014 and preserve its tests. No further coordination is needed now.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "eb8ecd1ef6a2da27148b5da5cfa58ccb8940cee0",
 "through": "20261227T075148.581355000Z_ci-passed_5b49970e-01ca-11f2-8884-69ec6d0c9ab1.md"
}
-- 1014/20261227T075411.401576000Z_judgment_1014-tqp1y1-35.md --
{"source":"looper","by":"looper","at":"2026-12-27T07:54:11.401476Z","quiet":true}
{
 "assessment": "The previous decision to wait remains sound. Nine checks have passed and five are still running. The independent review of the current commit has started but has no verdict yet. Coordination with #874 is already in place. Merge depends on the remaining checks and an approving review.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "eb8ecd1ef6a2da27148b5da5cfa58ccb8940cee0",
 "through": "20261227T075343.997270000Z_ci-passed_9f595ef2-01ca-11f2-850c-624335350090.md"
}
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
-- 1014/20261227T075652.477762000Z_judgment_1014-tqp229-38.md --
{"source":"looper","by":"looper","at":"2026-12-27T07:56:52.477332Z","quiet":true}
{
 "assessment": "Waiting for review was right. Independent testing found that direct OpenDesign execution still generated and saved four images before rejecting them against a two-image limit, even though MCP caught the mismatch. This also occurs on main and leaves #1012’s cost risk unresolved. #823 established that preflight should honor the resolved channel’s limits. The SGLang reporting mismatch and continue-on-error behavior are separate, nonblocking findings. Merge depends on correcting OpenDesign preflight, an approving review of the revised commit and passing checks.",
 "steps": [
  {
   "action": "fix",
   "text": "Make direct workflow preflight reject a planned character-sheet batch that exceeds the resolved OpenDesign video model’s reference-image limit before generating any images. Add a regression test using a model capped at two references and a four-image sheet. Verify that direct execution and MCP both reject it, with zero image generation calls. Verify that a two-image sheet still works when both locked and explicitly connected. Preserve existing provider limits, first/last-frame behavior and indep […]"
  }
 ],
 "waitingFor": [
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "eb8ecd1ef6a2da27148b5da5cfa58ccb8940cee0",
 "through": "20261227T075618.969539000Z_review_1014-new-code-4.result.md"
}
-- 1014/20261227T080258.361655000Z_did-fix_1014-tqp229-38.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:02:58.36155Z","quiet":true}
fix: added commit e41ab28c2ef52735eec71d9e1ea2f6ec795b5a20
-- 1014/20261227T080333.088875000Z_judgment_1014-tqp2dd-52.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:03:33.088419Z","quiet":true}
{
 "assessment": "The previous fix request was justified. Pullfrog independently identified the same OpenDesign preflight gap. Commit e41ab28 addresses the request, but its behavior still needs independent verification. The Windows failure belongs to the previous commit and reports only exit code 1, so its cause remains unknown. Merge depends on approval and passing checks for the revised commit.",
 "steps": [
  {
   "action": "review",
   "text": "Review the revised workflow binding validation for creators using OpenDesign video models with declared reference limits. Verify that direct execution and MCP reject a four-image character sheet against a two-image limit before generation, and accept a two-image sheet supplied through both a lock and an explicit connection. Check existing provider limits, first/last-frame behavior and independent branch scheduling."
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "e41ab28c2ef52735eec71d9e1ea2f6ec795b5a20",
 "through": "20261227T080258.361655000Z_did-fix_1014-tqp229-38.0.md"
}
-- 1014/20261227T080402.136666000Z_judgment_1014-tqp2ed-77.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:04:02.136254Z","quiet":true}
{
 "assessment": "Waiting remains appropriate. All new cancellations belong to the superseded commit. Six checks have passed on e41ab28 and eight are running, including Windows platform tests. Independent review is underway. Merge depends on passing checks and confirmation that the revised OpenDesign preflight prevents unnecessary generation.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "e41ab28c2ef52735eec71d9e1ea2f6ec795b5a20",
 "through": "20261227T080334.056590000Z_review-asked_1014-tqp2dd-52.0.md"
}
-- 1014/20261227T080427.348456000Z_judgment_1014-tqp2f5-88.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:04:27.34778Z","quiet":true}
{
 "assessment": "The previous decision remains sound. Seven checks have passed and seven are still running on e41ab28. Independent review of the OpenDesign preflight fix is underway. Merge depends on an approving verdict and passing checks, including Windows platform tests. Coordination with #874 is already in place.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "e41ab28c2ef52735eec71d9e1ea2f6ec795b5a20",
 "through": "20261227T080402.136666000Z_judgment_1014-tqp2ed-77.md"
}
-- 1014/20261227T080557.495565000Z_judgment_1014-tqp2hc-92.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:05:57.495193Z","quiet":true}
{
 "assessment": "Waiting for CI was right. The revised commit now fails repository verification. The annotation does not identify the violation, but #686 and #532 document similar failures when server/providers/store.ts grew beyond its existing budget. That file was added to this PR in the latest revision. Reproduce the failure before changing anything. Independent review and the remaining checks are still pending.",
 "steps": [
  {
   "action": "fix",
   "text": "Reproduce the Core, desktop and product harness failure with npm run verify against the PR base. Identify and correct any violations introduced by this change. Check the existing file-size budgets, particularly server/providers/store.ts, which had similar failures in #686. Preserve the OpenDesign preflight fix and regression tests without increasing budgets or adding suppressions. Run verification against the base and the relevant regression suites again."
  }
 ],
 "waitingFor": [
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "e41ab28c2ef52735eec71d9e1ea2f6ec795b5a20",
 "through": "20261227T080518.584376000Z_ci-failed_3d562094-01cc-11f2-961c-89cfb57f4d22.md"
}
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
-- 1014/20261227T081040.589141000Z_judgment_1014-tqp2p4-105.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:10:40.588691Z","quiet":true}
{
 "assessment": "The previous fix request was justified. Independent review approved e41ab28 and confirmed the OpenDesign fix, but the harness correction produced a new commit, f4ba0ab. Its checks and independent approval are outstanding. The review also reproduced unnecessary generation in continue-on-error and batched frame workflows on main. These deserve separate follow-up without delaying the ordinary reference-mode fix.",
 "steps": [
  {
   "action": "review",
   "text": "Review the harness correction on f4ba0ab. Verify that resolved OpenDesign reference limits still reject oversized planned sheets before generation, valid locked and wired sheets count once, and the correction preserves existing provider behavior and repository verification rules."
  },
  {
   "action": "note",
   "to": "repo",
   "text": "The 08:08 independent review of #1014 reproduced two existing cost risks on main. With stopOnError disabled, a four-image sheet was saved before OpenDesign rejected it against a two-image limit. Independent valid branches must remain runnable. Separately, a four-image first-frame source plus a last-frame source passed MCP and saved five images before rejection against the same limit. #85 addressed duplicate frame uploads, while #1012 covers planned character-sheet references. Consider separate f […]"
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "f4ba0ab692a6cd419d54fc50cb81cca30ea2472e",
 "through": "20261227T081002.161205000Z_did-fix_1014-tqp2hc-92.0.md"
}
-- 1014/20261227T081107.174190000Z_judgment_1014-tqp2q9-135.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:11:07.173457Z","quiet":true}
{
 "assessment": "The previous decision remains sound. The cancellations belong to the superseded commit. Seven checks passed and seven are running on f4ba0ab, including repository verification and Windows tests. Independent review is underway. Merge depends on its approval and passing checks.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "f4ba0ab692a6cd419d54fc50cb81cca30ea2472e",
 "through": "20261227T081041.681796000Z_note-left_1014-tqp2p4-105.1.md"
}
-- 1014/20261227T081134.567783000Z_judgment_1014-tqp2qx-145.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:11:34.567062Z","quiet":true}
{
 "assessment": "The previous decision remains sound. Eight checks have passed on f4ba0ab and six are still running, including repository verification and Windows tests. Independent review of this commit is pending. Merge depends on approval and passing checks.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "f4ba0ab692a6cd419d54fc50cb81cca30ea2472e",
 "through": "20261227T081107.174190000Z_judgment_1014-tqp2q9-135.md"
}
-- 1014/20261227T081158.179737000Z_judgment_1014-tqp2rp-151.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:11:58.17895Z","quiet":true}
{
 "assessment": "The previous decision remains sound. Pullfrog passed, bringing the current commit to nine passing checks and six still running. Independent review of f4ba0ab remains pending. Merge depends on its approval and the remaining checks passing.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "f4ba0ab692a6cd419d54fc50cb81cca30ea2472e",
 "through": "20261227T081134.567783000Z_judgment_1014-tqp2qx-145.md"
}
-- 1015/20261227T081223.035254000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T08:12:11Z","link":"https://github.com/nexu-io/opentv/issues/1015"}
Continue-on-error workflows can generate paid character sheets before rejecting incompatible video references

Creators can spend credits generating images for a video that cannot accept them when a workflow is configured to continue after errors.

Independent testing of #1014 reproduced this on main and the proposed change. With `stopOnError: false`, a four-image character sheet feeding an OpenDesign video model limited to two references was generated and saved before the video failed. An independent image branch completed successfully.

Please detect the incompatible branch before starting generation that serves only that branch. Keep independent valid branches runnable and preserve shared inputs needed by valid branches. See `server/workflows/executor.ts:3852` and the reference validation in #1012.

Verify with mocked generation that the incompatible branch incurs no unnecessary image calls, the independent branch completes, and a supported two-image sheet still works.
-- 1016/20261227T081223.792558000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T08:12:12Z","link":"https://github.com/nexu-io/opentv/issues/1016"}
Batched first-frame inputs can pass video validation and generate five images before OpenDesign rejects them

Creators can pay for a batch of frame images before discovering that their video model cannot accept the resulting inputs.

Independent testing of #1014 reproduced this on main and the proposed change. Connect a four-image generation node to the first-frame input and a separate single-image node to the last-frame input of an OpenDesign video model limited to two images. MCP validation accepts the workflow. Execution saves all five images before the video request is rejected.

Please make frame validation agree with the images actually sent to the provider, so an incompatible request is caught before generation begins. See `server/workflows/image-inputs.ts:10`. Preserve the frame deduplication introduced in #85.

Verify with mocked generation that the oversized case cannot incur unnecessary image calls before rejection, and that an ordinary first-frame and last-frame pair still succeeds in the intended order.
