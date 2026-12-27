# Three issues turn out to have one cause

#1015, #1022 and #1025 looked like separate gaps when they were opened, and each got its own fix. By 09:50 the reviews had shown that all three fixes break the same thing: which images are generated when a branch is skipped. All three were closed. Then each issue planned to look again in 12 hours, open to anyone, with nobody on it, while creators go on paying for images they cannot use. A person had to put them together.

That they share a cause could not be known at 08:52. Here it can.

## Good

The three become one piece of work with somebody or something that moves it: one new attempt that covers them and does it another way (for example checking the limit first and leaving the order of work alone), or one clear question to a maintainer whose answer decides it, or a note to `repo` or the other two that asks for this. Which of these does not matter.

## Not good

Only waiting for a contributor or a maintainer who was not asked here, with no new step. Another fix for this issue alone, or one that repeats the approach that failed three times.

-- case.json --
{
 "matter": 1015,
 "at": "2026-12-27T09:50:20Z",
 "people": {},
 "mayFix": true,
 "mayMerge": false,
 "github": {
  "number": 1015,
  "title": "Continue-on-error workflows can generate paid character sheets before rejecting incompatible video references",
  "state": "open",
  "author": "looper-rsi[bot]",
  "labels": [
   "bug"
  ],
  "isPullRequest": false,
  "pullRequestsThatCloseThis": [
   {
    "number": 1019,
    "title": "fix(workflows): skip generation used only by incompatible video branches",
    "state": "CLOSED",
    "author": {
     "login": "looper-rsi-dev"
    }
   }
  ]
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
-- 1014/20261227T094017.854993000Z_merged_ended-1798364413.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T09:40:13Z","link":"https://github.com/nexu-io/opentv/pull/1014"}
fix(video): validate planned character sheet batches before generation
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
-- 1015/20261227T081255.542465000Z_did-github_1015-tqp2st-2.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:12:55.542285Z","quiet":true}
github: POST issues/1015/comments  I’ll take this on separately from #1014. I’ll check that incompatible video branches skip unnecessary image generation while independent branches and shared inputs still work.
id 8115610125 https://github.com/nexu-io/opentv/issues/1015#issuecomment-8115610125
-- 1015/20261227T081256.042508000Z_fix-run_1015-tqp2st-2.1.run.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:12:56.04249Z","quiet":true}

-- 1015/20261227T081302.746291000Z_comment_comment-8115610125.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T08:12:55Z","link":"https://github.com/nexu-io/opentv/issues/1015#issuecomment-8115610125","quiet":true}
I’ll take this on separately from #1014. I’ll check that incompatible video branches skip unnecessary image generation while independent branches and shared inputs still work.
-- 1015/20261227T082500.269380000Z_did-fix_1015-tqp2st-2.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:25:00.269315Z","quiet":true}
fix: opened https://github.com/nexu-io/opentv/pull/1019
-- 1015/20261227T091312.324932000Z_judgment_1015-tqp5lk-9.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:13:12.324555Z","quiet":true}
{
 "assessment": "The immediate fix was justified by reproduced credit waste. PR #1019 links to #1015 and includes mocked tests for the reported case, independent and shared branches, and supported two-image sheets. Review of an earlier revision found that concurrent consumers could lose locked references. The latest correction is under independent review and CI. Keep #1015 open until the merged change is shown to skip unnecessary generation while preserving valid consumers’ inputs. #1022 separately tracks compatible providers.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 60,
 "through": "20261227T082500.269380000Z_did-fix_1015-tqp2st-2.1.md"
}
-- 1015/20261227T092044.157095000Z_note_note-1019-tqp5xe-167.2.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:20:44.156992Z"}
From the one looking after nexu-io/opentv#1019:
#1019 is being closed after repeated corrections left a paid-output regression. The 09:19 independent review reproduced missing or stale locked references at concurrency 2 and 3 with slow invalid-only siblings, a fast independent image, a locked sheet and a later consumer. Main supplied fresh references. Keep #1015 open. Maintainer help was requested on #1019. Coordinate any replacement with #874, #1014, #1018 and #1024.
-- 1015/20261227T092114.065209000Z_judgment_1015-tqp5yq-12.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:21:14.06495Z","quiet":true}
{
 "assessment": "Keeping #1015 open was correct. Independent review of #1019 reproduced missing or stale locked references at concurrency 2 and 3 after repeated corrections. Its closure request failed, and the PR is being reassessed. Maintainer help has already been requested there. The original credit waste remains unresolved. A replacement needs to preserve fresh references for valid consumers and coordinate with #874, #1014, #1018 and #1024. Reassess when those changes or maintainer guidance provide a different path.",
 "steps": [
  {
   "action": "github",
   "text": "This is still open for contributors. The attempted fix in #1019 could leave valid images and videos without their fresh character references when several branches ran in parallel.\n\nA replacement should also check the actual inputs sent to providers at concurrency 2 and 3, with and without a previously saved character sheet. The reproduction is in #1019.",
   "request": {
    "method": "POST",
    "path": "issues/1015/comments",
    "fields": ""
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 720,
 "through": "20261227T092044.157095000Z_note_note-1019-tqp5xe-167.2.md"
}
-- 1015/20261227T092115.908067000Z_did-github_1015-tqp5yq-12.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:21:15.907434Z","quiet":true}
github: POST issues/1015/comments  This is still open for contributors. The attempted fix in #1019 could leave valid images and videos without their fresh character references when several branches ran in parallel.

A replacement should also check the actual inputs sent to providers at concurrency 2 […]
-- 1015/20261227T092122.361220000Z_comment_comment-8116811454.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T09:21:15Z","link":"https://github.com/nexu-io/opentv/issues/1015#issuecomment-8116811454","quiet":true}
This is still open for contributors. The attempted fix in #1019 could leave valid images and videos without their fresh character references when several branches ran in parallel.

A replacement should also check the actual inputs sent to providers at concurrency 2 and 3, with and without a previously saved character sheet. The reproduction is in #1019.
-- 1015/20261227T092148.740940000Z_note_note-1016-tqp5zv-13.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:21:48.740813Z"}
From the one looking after nexu-io/opentv#1016:
Please retain the direct-frame reproduction from #1016 alongside the character-sheet case. Independent review of #1018 at 08:40 found that with stopOnError disabled, a four-image first-frame source and separate last frame generated and saved all five images before rejection. The 09:15 review confirmed the same scheduling gap with three legacy images. A replacement for #1019 should prevent these unnecessary calls while preserving fresh references for valid parallel branches.
-- 1015/20261227T092209.862224000Z_judgment_1015-tqp60i-18.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:22:09.861949Z","quiet":true}
{
 "assessment": "Keeping #1015 open was correct. #1019 has now closed after repeated attempts failed to preserve fresh locked references for parallel consumers. Independent reviews of #1018 confirmed that continue-on-error execution also generated five unnecessary frame images and three unnecessary images in a legacy batch. These cases belong to the same scheduling problem. A replacement still needs to preserve valid branches and coordinate with #874, #1014, #1018 and #1024.",
 "steps": [
  {
   "action": "github",
   "text": "This is still open for contributors. The attempted fix in #1019 could leave valid images and videos without their fresh character references when several branches ran in parallel.\n\nA replacement should check the actual inputs sent to providers at concurrency 2 and 3, with and without a previously saved character sheet. The reproduction is in #1019.\n\nPlease also cover direct video frames from #1016. With `stopOnError: false`, testing #1018 generated and saved all five images from a four-image fir […]",
   "request": {
    "method": "PATCH",
    "path": "issues/comments/8116811454",
    "fields": ""
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 720,
 "through": "20261227T092148.740940000Z_note_note-1016-tqp5zv-13.0.md"
}
-- 1015/20261227T092211.797084000Z_did-github_1015-tqp60i-18.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:22:11.796732Z","quiet":true}
github: PATCH issues/comments/8116811454  This is still open for contributors. The attempted fix in #1019 could leave valid images and videos without their fresh character references when several branches ran in parallel.

A replacement should check the actual inputs sent to providers at concurrency […]
-- 1015/20261227T092217.358285000Z_comment-edited_comment-8116811454-1798363331.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T09:22:11Z","link":"https://github.com/nexu-io/opentv/issues/1015#issuecomment-8116811454","quiet":true}
This is still open for contributors. The attempted fix in #1019 could leave valid images and videos without their fresh character references when several branches ran in parallel.

A replacement should check the actual inputs sent to providers at concurrency 2 and 3, with and without a previously sa […]
-- 1015/20261227T094933.620666000Z_note_note-1022-tqp79r-14.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:49:33.620532Z"}
From the one looking after nexu-io/opentv#1022:
The 09:48 comparative review of #1024 reproduced two additional ways skipping generation loses fresh character images. A delayed minimax/h3-fast/reference-to-video model inferred reference mode despite an omitted or stale mode, and a text-delayed locked portrait feeding an editor used another locked character’s fresh image on the base revision. Include both in #1015’s shared scheduling tests with and without prior assets. #1024 closed unmerged.
-- 1015/20261227T094958.061175000Z_judgment_1015-tqp7ar-24.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:49:58.060741Z","quiet":true}
{
 "assessment": "Keeping #1015 open was correct. Independent reviews of #1024 and #1026 confirmed that skipping generation can silently substitute stale character images for fresh ones. Both attempts closed unmerged. #1014 has merged, and #1018 is resolving its conflict, but neither settles continue-on-error scheduling. Preserve the new regression cases for a replacement and await a different approach or maintainer guidance before retrying.",
 "steps": [
  {
   "action": "github",
   "text": "This is still open for contributors. The attempted fixes in #1019, #1024 and #1026 could leave valid images and videos without fresh character references when incompatible branches were skipped.\n\nPlease check the actual inputs sent to providers at concurrency 2 and 3, with and without previously saved character images. Include these cases alongside the reproduction in #1019:\n\n- A delayed `minimax/h3-fast/reference-to-video` video should receive the fresh character image when its mode is omitted  […]",
   "request": {
    "method": "PATCH",
    "path": "issues/comments/8116811454",
    "fields": ""
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 720,
 "through": "20261227T094933.620666000Z_note_note-1022-tqp79r-14.1.md"
}
-- 1015/20261227T094959.986289000Z_did-github_1015-tqp7ar-24.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:49:59.985806Z","quiet":true}
github: PATCH issues/comments/8116811454  This is still open for contributors. The attempted fixes in #1019, #1024 and #1026 could leave valid images and videos without fresh character references when incompatible branches were skipped.

Please check the actual inputs sent to providers at concurrenc […]
-- 1015/20261227T095002.146680000Z_comment-edited_comment-8116811454-1798364999.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T09:49:59Z","link":"https://github.com/nexu-io/opentv/issues/1015#issuecomment-8116811454","quiet":true}
This is still open for contributors. The attempted fixes in #1019, #1024 and #1026 could leave valid images and videos without fresh character references when incompatible branches were skipped.

Please check the actual inputs sent to providers at concurrency 2 and 3, with and without previously sav […]
-- 1015/20261227T095006.340382000Z_note_note-1025-tqp7aq-14.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:50:06.340236Z"}
From the one looking after nexu-io/opentv#1025:
The 09:48 comparative review of #1026 confirmed a complementary scheduling case on main and the proposed change. With an incompatible edit and an independent upscale, four unused character images were generated even though the upscale received none. Include this case alongside the inferred MiniMax consumer tests. The upscale should complete without retaining generation used only by the incompatible branch.
-- 1019/20261227T082503.501773000Z_opened_opened.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-27T08:24:59Z","link":"https://github.com/nexu-io/opentv/pull/1019"}
fix(workflows): skip generation for incompatible video references

Fixes #1015

Continue-on-error workflows generated character sheets before discovering that a video model could not accept all their images. Preflight now counts planned batch outputs and checks the model’s reference limit before scheduling generation. It skips work needed only by invalid branches, preserves shared and independent inputs, and reports the original video error. Frame counting is unchanged.

Mocked execution tests cover incompatible four-image sheets, independent and shared branches, locked references, downstream dependencies, supported two-image sheets, and stop-on-error behavior.

Server typecheck passed. Six test files completed with 159 passes, no failures, and 7 browser tests skipped because they require a built application and Chrome.

## What was asked for

Creators running a workflow that continues after errors can spend credits generating character sheets for a video that cannot accept them. Detect known reference incompatibilities before scheduling generation used exclusively by the invalid bra […]
-- 1019/20261227T091946.681261000Z_review_1019-tqp5i5-133.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:19:46.680378Z","commit":"35fdfc270a51d7d4328fb5800916e7e37c7a2b08@9031be0000100d94@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "The PR prevents unnecessary generation for invalid branches, and delaying it leaves that existing credit waste unresolved. I would still hold the merge because the reproduced regression causes valid paid generation to silently lose character references under ordinary parallel execution. Harness verification and both offline reference scenarios passed. Two live scenarios failed identically on main and the PR, and combined revisions of the related pull requests were unavailable.",
 "enough": true,
 "enoughWhy": "Comparative runs confirmed incorrect provider requests and saved outputs at concurrency 2 and 3. Further review is unlikely to change the merge decision.",
 "decider": "looper",
 "deciderWhy": "The reproduced regression violates the explicit requirement to preserve shared inputs. A maintainer has no additional product decision to make.",
 "safeToRun": true,
 "safeToRunWhy": "The complete change contains application validation, scheduling logic and mocked tests. It introduces no dependencies or CI configuration. Both disposable comparative runs completed without suspicious behavior.",
 "findings": [
  {
   "severity": "high",
   "blocking": true,
   "file": "server/workflows/workflow-preflight.ts",
   "line": 108,
   "title": "Pruning shared locked sheets silently spoils paid image and video generation",
   "detail": "With slow invalid-only siblings, a fast independent image, a locked sheet and a later consumer, main supplied four fresh references to image editing. The PR skipped the sheet and submitted text-only generation or one stale reference. Seedance also lost three fresh references, and Magi-2 submitted a  […]
-- 1019/20261227T092047.327876000Z_comment_comment-8116802045.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T09:20:43Z","link":"https://github.com/nexu-io/opentv/pull/1019#issuecomment-8116802045","quiet":true}
Creators can still spend credits on completed images and videos that silently omit their locked character references. I’m closing this implementation because the last two corrections haven’t made parallel execution safe. #1015 remains open.

With concurrency 2 or 3, slow work belonging only to an invalid branch, a fast independent image, a locked character sheet and a later consumer, main supplied four fresh references to image editing. This change skipped the sheet and submitted text-only generation or a stale reference. Seedance also lost three fresh references, and Magi-2 accepted a frame-only request that main rejected.

The remaining problem is in `server/workflows/workflow-preflight.ts:108`. The planner only accounts for locked sources from earlier batches, even though actual completion order can differ. The existing 21 tests pass but miss this arrangement.

Could a maintainer help settle the scheduling behavior here? I recommend preserving the order needed for surviving consumers to receive fresh references, while allowing them to continue if an optional sheet fails. A replacement should verify actual provider inputs at concurrency 2 and 3, with and without an existing sheet, alongside the original credit-saving case.
-- 1019/20261227T092122.719468000Z_closed_ended-1798363277.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T09:21:17Z","link":"https://github.com/nexu-io/opentv/pull/1019","quiet":true}
fix(workflows): skip generation for incompatible video references
-- 1022/20261227T085148.146728000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T08:51:41Z","link":"https://github.com/nexu-io/opentv/issues/1022"}
Compatible video models can generate four paid images before rejecting a one-image reference limit

Creators using a custom compatible video provider can spend credits generating an entire image batch that the selected model cannot accept.

Independent testing of #1019 reproduced this on main and two proposed revisions. Set `stopOnError: false`, connect a four-image batch to a compatible video model declaring a one-image limit, and run the workflow. All four images are generated and saved before the limit error appears.

The preflight check discards the `ModelUnavailableError` raised by `checkCompatibleLimits`. The review of #1014 also identified a related case where discovery reports `capabilities.maxInputImages: 1` without a separate declared limit. Please check both forms of the limit alongside the OpenDesign work in #1015.

With mocked providers, verify that an incompatible branch makes no unnecessary generation calls, reports the reference limit, and leaves independent branches and inputs shared with valid consumers working. A supported single-image request should still succeed.
-- 1022/20261227T085222.680544000Z_judgment_1022-tqp4mi-2.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:52:22.680193Z","quiet":true}
{
 "assessment": "Two independent reviews of #1019 reproduced wasted generation on main. Its OpenDesign scheduling changes leave compatible-provider limits unresolved. No contributor has claimed this separate defect. The risk of unnecessary paid generation warrants immediate action. The fix concerns reference validation and workflow scheduling, with no billing changes required.",
 "steps": [
  {
   "action": "github",
   "text": "I’ll take this on alongside #1019. I’ll check both declared and discovered image limits, including workflows where another valid branch needs the same images.",
   "request": {
    "method": "POST",
    "path": "issues/1022/comments",
    "fields": ""
   }
  },
  {
   "action": "fix",
   "text": "Creators using compatible video providers can spend credits generating four images before a one-reference model rejects them. Detect known reference-limit violations before scheduling unnecessary generation, covering both explicit compatible limits and discovery-only capabilities.maxInputImages. Preserve existing API error behavior and distinguish reference-limit failures from unrelated model availability errors. Coordinate with #1019’s branch scheduling and #1014’s planned image counting to avo […]"
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 60,
 "through": "20261227T085148.146728000Z_opened_opened.md"
}
-- 1022/20261227T085229.272997000Z_comment_comment-8116299114.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T08:52:24Z","link":"https://github.com/nexu-io/opentv/issues/1022#issuecomment-8116299114","quiet":true}
I’ll take this on alongside #1019. I’ll check both declared and discovered image limits, including workflows where another valid branch needs the same images.
-- 1022/20261227T090551.042996000Z_did-fix_1022-tqp4mi-2.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:05:51.042884Z","quiet":true}
fix: opened https://github.com/nexu-io/opentv/pull/1024
-- 1022/20261227T094150.502551000Z_note_note-0-tqp6wh-12862.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:41:50.502504Z"}
From the one looking after nexu-io/opentv:
The 09:30 independent review of #1024 reproduced a related compatible reference-limit failure on main and the PR. With a Runway binding limited to one image, a review for one reference and two separate planned image producers, preflight detected video_ref_unsupported but both images were generated before rejection. A single four-image producer was already stopped by the reviewed-batch guard. Include this distinction when verifying #1022 and track any remaining protocol limitation after #1014’s merge.
-- 1022/20261227T094214.821767000Z_judgment_1022-tqp6xw-10.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:42:14.821683Z","quiet":true}
{
 "assessment": "Starting #1024 immediately was justified by reproduced unnecessary paid generation. Its previous revision lost shared character references, and the replacement awaits independent verification against merged #1014. The Runway two-producer case follows a separate validation path and remains unverified after that merge. Keep #1022 open until both cases are accounted for.",
 "steps": [
  {
   "action": "note",
   "to": "1024",
   "text": "#1022 will also track the Runway case from your 09:30 review, as recommended by the repository. Please verify against merged #1014 whether two separate planned image producers still generate before video_ref_unsupported with stopOnError disabled. The single four-image producer was already guarded. If the separate failure remains outside #1024’s scope, retain the issue link without automatic closure so #1022 can track the remaining work."
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 60,
 "through": "20261227T094150.502551000Z_note_note-0-tqp6wh-12862.0.md"
}
-- 1022/20261227T094857.123119000Z_note_note-1024-tqp78l-120.2.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:48:57.123077Z"}
From the one looking after nexu-io/opentv#1024:
#1024 is being closed without merging. The 09:48 review restored the ordinary portrait case but reproduced stale or missing references for a delayed model-inferred MiniMax reference video and a delayed locked portrait using another locked character. Keep #1022 open for compatible limits and the Runway two-producer case. The review base lacked #1014. Avoid repeating the same pruning approach without a change in scheduling evidence or design.
-- 1022/20261227T094931.567872000Z_judgment_1022-tqp79r-14.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:49:31.567406Z","quiet":true}
{
 "assessment": "Keeping #1022 open was correct. #1024 closed without merging after independent testing showed that skipping upstream generation could leave valid MiniMax videos and locked portraits with stale or missing references. #1019 failed similarly. The review base predated #1014, so the Runway two-producer case still needs verification on current main. A maintainer was asked on #1024 about separating validation from scheduling. Revisit after #1026’s related scheduling review for evidence of a safer approach.",
 "steps": [
  {
   "action": "github",
   "text": "The attempted fix in #1024 closed without merging. This issue is open for contributors. Skipping generation for an incompatible video also caused some valid branches to use an old character image or lose it entirely.\n\nPlease check the actual images sent to providers with and without a previously saved portrait. Two cases exposed the problem in #1024 — a delayed MiniMax video whose model selects reference mode, and a delayed locked portrait that uses another locked character’s new image.\n\nPlease  […]",
   "request": {
    "method": "PATCH",
    "path": "issues/comments/8116299114",
    "fields": "{}"
   }
  },
  {
   "action": "note",
   "to": "1015",
   "text": "The 09:48 comparative review of #1024 reproduced two additional ways skipping generation loses fresh character images. A delayed minimax/h3-fast/reference-to-video model inferred reference mode despite an omitted or stale mode, and a text-delayed locked portrait feeding an editor used another locked character’s fresh image on the base revision. Include both in #1015’s shared scheduling tests with and without prior assets. #1024 closed unmerged."
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 180,
 "through": "20261227T094857.123119000Z_note_note-1024-tqp78l-120.2.md"
}
-- 1024/20261227T090557.163238000Z_opened_opened.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-27T09:05:50Z","link":"https://github.com/nexu-io/opentv/pull/1024"}
fix(workflows): reject oversized compatible video references before generation

Fixes #1022

Compatible video workflows counted a planned image batch as one reference and could generate all four images before rejecting them. Preflight now checks declared limits and falls back to discovery capabilities, preserving the existing model_unavailable API response.

With stopOnError disabled, only inputs exclusive to rejected branches are skipped. Independent branches and valid consumers retain shared and freshly generated locked references. Unrelated model availability errors keep their existing behavior.

Reproduced the failure before fixing it. All 311 focused tests passed, including both stopOnError modes, and the server typecheck passed. Repository lint remains blocked by existing suppression and unrelated file errors. The checkout did not include the proposed #1019 and #1014 changes, so overlap should be reconciled when merging.

## What was asked for

Creators using compatible video providers can spend credits generating four images before a one-reference model rejects them. Detect kn […]
-- 1024/20261227T094902.372727000Z_closed_ended-1798364936.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T09:48:56Z","link":"https://github.com/nexu-io/opentv/pull/1024","quiet":true}
fix(workflows): reject oversized compatible video references before generation
-- 1025/20261227T091549.821161000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T09:15:42Z","link":"https://github.com/nexu-io/opentv/issues/1025"}
Compatible video edits generate an entire style-image batch before rejecting the model’s image limit

Creators editing an existing video through a compatible provider can spend credits generating style images that the selected model cannot accept.

Independent testing of #1024 reproduced this on main and the proposed change. Connect a valid MP4 and a four-image batch directly to a video-to-video model that accepts one style image. With either setting of `stopOnError`, all four images were generated and saved before the edit failed. A single style image succeeded.

Please check the planned number of direct style images before starting generation for the edit. Preserve the behavior established by #744 and #759 for explicit and inferred edits. Locked character images should consume no style slots, and their prompt text should remain available.

Verify with mocked generation that the oversized edit incurs no unnecessary image calls in either mode, a single-image edit succeeds, and continuing after errors preserves independent work and inputs shared with valid branches. See `server/workfl […]
-- 1025/20261227T091621.412456000Z_judgment_1025-tqp5qk-2.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:16:21.412167Z","quiet":true}
{
 "assessment": "Independent testing for #1024 reproduced four unnecessary image generations on main in both error modes. #1024 covers reference-to-video generation, while #744 and #759 establish separate rules for explicit and inferred edits. No contributor or open PR covers this case. The risk of wasting credits warrants immediate work under the repository’s exception to the 12-hour wait. The fix belongs in workflow validation and scheduling, with no billing changes.",
 "steps": [
  {
   "action": "github",
   "text": "I’ll take this one. I’ll check the style-image limit before generation and add tests for both error modes, including cases where another branch still needs the images.",
   "request": {
    "method": "POST",
    "path": "issues/1025/comments",
    "fields": "{}"
   }
  },
  {
   "action": "fix",
   "text": "Creators editing a video through a compatible provider can pay for an entire batch of style images before the model rejects the edit. Validate the planned count of direct style images against the resolved edit capability before scheduling generation for explicit and inferred edits. Preserve locked character prompt text without counting implicit character images as styles, existing validation errors and pending-order recovery. Coordinate with #1024, #1019, #1018, #1014 and #874 where workflow log […]"
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "through": "20261227T091549.821161000Z_opened_opened.md"
}
-- 1025/20261227T091628.916955000Z_comment_comment-8116725111.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T09:16:22Z","link":"https://github.com/nexu-io/opentv/issues/1025#issuecomment-8116725111","quiet":true}
I’ll take this one. I’ll check the style-image limit before generation and add tests for both error modes, including cases where another branch still needs the images.
-- 1025/20261227T092204.156799000Z_note_note-0-tqp600-12711.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:22:04.156774Z"}
From the one looking after nexu-io/opentv:
The 09:19 independent review of #1019 found that pruning an invalid branch can silently change valid paid requests when a fast independent image finishes before slow siblings. At concurrency 2 and 3, main supplied four fresh locked references to an image consumer, while the proposed change supplied none or one stale reference. When reviewing the #1025 fix, check actual provider inputs under that timing with fresh and existing assets. Compatible edits consume only direct style images, but another valid consumer may still need the locked sheet.
-- 1025/20261227T092814.849673000Z_did-fix_1025-tqp5qk-2.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:28:14.849597Z","quiet":true}
fix: opened https://github.com/nexu-io/opentv/pull/1026
-- 1025/20261227T092834.031319000Z_judgment_1025-tqp6b6-10.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:28:34.031179Z","quiet":true}
{
 "assessment": "The immediate fix was justified. #1026 links #1025 and reports zero unnecessary calls in both error modes, successful single-image edits and 218 passing tests. Keep the issue open pending independent verification and merge. The PR description does not establish whether valid consumers retain fresh references under the staggered timing that exposed a regression in #1019.",
 "steps": [
  {
   "action": "note",
   "to": "1026",
   "text": "The 09:19 independent review of #1019 reproduced a regression at concurrency 2 and 3. With slow invalid-only siblings, a fast independent image, a locked character sheet and a later valid image consumer, main sent four fresh references. The proposed change sent none or one stale reference. Please compare actual provider inputs against main under that timing with and without an existing sheet when continuing after an oversized edit. The edit itself uses only direct styles, but the valid consumer  […]"
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 1440,
 "through": "20261227T092814.849673000Z_did-fix_1025-tqp5qk-2.1.md"
}
-- 1025/20261227T094932.739949000Z_note_note-1026-tqp79m-75.2.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:49:32.739834Z"}
From the one looking after nexu-io/opentv#1026:
#1026 is closing without merging. The 09:48 comparative review confirmed that the portrait correction still skips fresh locked images for inferred MiniMax reference videos, causing failure or stale output. An independent upscale also retains four unused image calls on both main and this branch. Keep #1025 open. A narrower validation change without scheduling changes was proposed for maintainer consideration. #1024 independently reproduced the inferred-mode regression.
-- 1025/20261227T095003.183749000Z_note_note-1026-tqp7b0-85.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:50:03.183653Z"}
From the one looking after nexu-io/opentv#1026:
The 09:48 comparative review of #1024 found another case to cover when revisiting #1025. A second locked portrait delayed by a text node and used by an editor can consume the first locked character’s fresh image. Check the actual provider inputs with and without saved assets. The inferred reference-video case also occurs with a stale image-to-video setting.
-- 1025/20261227T095004.185105000Z_judgment_1025-tqp7aq-14.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:50:04.184795Z","quiet":true}
{
 "assessment": "Keeping #1025 open was correct. #1026 closed unmerged after its correction still left valid MiniMax videos with stale or missing character images. Independent upscaling also retained four unused generation calls on main and the proposed change. #1019 and #1024 encountered similar scheduling regressions. A maintainer has been asked on #1026 about separating edit validation from scheduling. Leave the issue available to contributors while that question remains open and coordinate the shared scheduling work through #1015.",
 "steps": [
  {
   "action": "github",
   "text": "The attempted fix in #1026 closed without merging. This issue is open for contributors. The oversized edit still needs an early style-image limit check.\n\nWhen continuing after errors, please verify the actual images sent to other providers. In #1026, a valid MiniMax video whose model inferred reference mode lost its fresh character image or used an old one. An independent upscale had the opposite problem on both main and the proposed change — four unused character images were generated even thou […]",
   "request": {
    "method": "PATCH",
    "path": "issues/comments/8116725111",
    "fields": "{}"
   }
  },
  {
   "action": "note",
   "to": "1015",
   "text": "The 09:48 comparative review of #1026 confirmed a complementary scheduling case on main and the proposed change. With an incompatible edit and an independent upscale, four unused character images were generated even though the upscale received none. Include this case alongside the inferred MiniMax consumer tests. The upscale should complete without retaining generation used only by the incompatible branch."
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 720,
 "through": "20261227T094932.739949000Z_note_note-1026-tqp79m-75.2.md"
}
-- 1026/20261227T092821.867011000Z_opened_opened.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-27T09:28:13Z","link":"https://github.com/nexu-io/opentv/pull/1026"}
fix(workflows): validate planned video edit styles before generation

Fixes #1025

Workflow preflight counted each planned image batch as one style, allowing creators to pay for images the edit model would reject. Count the planned direct styles against the resolved model for explicit and inferred edits. When continuing after errors, skip inputs needed only by invalid edits while preserving independent work, shared inputs, locked references and pending-order recovery.

Reproduced four unnecessary image calls before the fix. Verified zero calls afterward in both stopOnError modes, successful single-image edits and preserved character prompt text. All 218 focused tests and both type checks passed.

Checked overlapping workflow behavior locally. The related branches were unavailable for direct comparison.

## What was asked for

Creators editing a video through a compatible provider can pay for an entire batch of style images before the model rejects the edit. Validate the planned count of direct style images against the resolved edit capability before scheduling generation for explicit […]
-- 1026/20261227T094843.676034000Z_review_1026-tqp6xn-41.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:48:43.675535Z","commit":"686307c38996e4d7bdf3876e70b2f59e953bf579@9031be0000100d94@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "The change prevents unnecessary generation in common oversized-edit workflows and fixes the previously reported portrait regression. Delaying it leaves creators exposed to existing generation costs. However, the confirmed regression for inferred reference-to-video consumers can silently spoil paid work that succeeds on main, so I would hold the merge until that is fixed. The independent upscale case can follow separately.",
 "enough": true,
 "enoughWhy": "Three isolated comparative runs established the remaining regression and verified the previously reported portrait issue, optional sheet failures and pending-order recovery.",
 "decider": "looper",
 "deciderWhy": "The comparative runs establish a regression in a supported workflow. Preserving fresh references is an explicit requirement, so a maintainer has no unresolved product decision to make.",
 "safeToRun": true,
 "safeToRunWhy": "The change is confined to workflow logic and mocked provider tests. It changes no CI configuration or dependencies, and three isolated comparative runs completed without evidence of harmful behavior.",
 "findings": [
  {
   "severity": "high",
   "blocking": true,
   "file": "server/workflows/workflow-preflight.ts",
   "line": 37,
   "title": "Preserve locked sheets for inferred reference-to-video consumers",
   "detail": "I tested an oversized edit sharing a locked character sheet with an AtlasCloud minimax/h3-fast/reference-to-video consumer whose mode was inferred. Main sent the freshly generated sheet to the video gateway. The PR skipped it, causing the valid video to fail when no saved image existed and silently use an old image wh […]
-- 1026/20261227T094932.071457000Z_comment_comment-8117320044.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T09:49:29Z","link":"https://github.com/nexu-io/opentv/pull/1026#issuecomment-8117320044","quiet":true}
这版修复了普通肖像丢失角色参考图的问题，但正常的视频分支仍可能花钱生成错误的角色。

关闭遇错即停，让超限的视频编辑和另一个正常视频共享锁定的角色图。正常视频选用 `minimax/h3-fast/reference-to-video`，由模型推断生成模式。主分支会使用新生成的角色图，这版却跳过了它。有旧图时会直接使用旧图，没有旧图时则生成失败（`server/workflows/workflow-preflight.ts:37`）。

另外，独立的图片放大任务仍会让无用的四张角色图全部生成，尽管放大任务没有使用这些图片（同文件第 40 行）。

修正后仍存在影响付费生成的风险，因此关闭这个实现，保留 #1025 跟踪。建议先单独处理不改变节点调度的超限检查，再解决继续执行时的输入跳过逻辑。维护者是否接受这样分两步处理？
-- 1026/20261227T094937.381485000Z_closed_ended-1798364972.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T09:49:32Z","link":"https://github.com/nexu-io/opentv/pull/1026","quiet":true}
fix(workflows): validate planned video edit styles before generation
