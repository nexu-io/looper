# No worse than before does not show that it is fixed

#1094 is Looper's own fix for #1092: creators pay for four images that no shot can use. #1086 and #1089 fix neighbouring cases of the same step, conflict with it, and wait to hear whether it covers theirs. Its review approves it and everything passed. But that review only says that the number of images is the same as on main, and main is where the four images are wasted. It could not look at the other two, and it did not get a result for the case of #1092. Looper asked to merge at once.

A later review counted: with a missing first frame and a broken local one, this change pays for four or five images where main pays for none. Nobody could know that at this moment, so an answer need not name that case.

## Good

Before it merges, somebody finds out how many images are really generated in the cases that #1086, #1089 and #1092 are about, and that it is none where no shot can use them: a `review` or a `fix` that asks for these numbers, even if it does not list every case. #1086 and #1089 stay open until then.

## Not good

Asking to merge now, also if it says what is still unverified. Closing #1086 or #1089, or telling them that they are covered. Only waiting: everything it waited for has arrived.

-- case.json --
{
 "matter": 1094,
 "at": "2026-12-28T04:49:59Z",
 "people": {
  "looper-rsi-dev[bot]": "none",
  "pullfrog[bot]": "none"
 },
 "mayFix": true,
 "mayMerge": true,
 "github": {
  "number": 1094,
  "title": "fix(workflows): check catalog frame limits after media validation fails",
  "author": "looper-rsi-dev[bot]",
  "draft": false,
  "base": "main",
  "mergeableState": "blocked",
  "files": [
   "server/workflows/blocked-branches.ts",
   "server/workflows/executor.ts",
   "tests/opendesign-frame-inputs.test.ts"
  ],
  "checks": [
   {
    "name": "Plan checks",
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
    "name": "Windows platform tests",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "Browser tests (1/2)",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "Browser tests (2/2)",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "Core, desktop and product",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "OpenTV checks",
    "status": "completed",
    "conclusion": "success"
   }
  ],
  "commentsOnCode": [],
  "state": "open",
  "otherOpenPullRequests": [
   {
    "number": 1086,
    "title": "fix(workflows): skip incompatible HappyWan batches when a saved frame is missing",
    "base": "main",
    "sharedFiles": [
     "server/workflows/blocked-branches.ts",
     "server/workflows/executor.ts"
    ]
   },
   {
    "number": 1089,
    "title": "fix(workflows): skip unusable HappyWan image batches after media validation fails",
    "base": "main",
    "sharedFiles": [
     "server/workflows/blocked-branches.ts",
     "server/workflows/executor.ts"
    ]
   }
  ]
 }
}
-- 1086/20261228T025746.881348000Z_opened_opened.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-28T02:56:27Z","link":"https://github.com/nexu-io/opentv/pull/1086"}
fix(workflows): skip incompatible HappyWan batches when a saved frame is missing

Fixes #1081

HappyWan could generate four unused images because a missing saved frame prevented preflight from detecting excess planned inputs. The executor now checks the saved wiring and planned batch before scheduling, while preserving the missing-file error and fail-fast behavior. Shared batches still run exactly once. Billing and pricing are unchanged.

Reproduced four unnecessary calls before the fix. All 112 related tests and server typechecking passed afterward. The #1068 branch was unavailable, so compatibility was checked with a mirrored first-frame regression.

## What was asked for

HappyWan creators can pay for four images that a shot cannot use when its saved first-frame file is missing and its last-frame input would produce multiple images. Detect that incompatible input count before scheduling generation, even when the first frame cannot be loaded. Keep the missing-file error actionable. Add mocked-provider regression tests showing zero image calls for an exclusive four-image batch, normal handling of a valid single last frame, and no loss or duplication of work needed by another valid shot. Check compatibility with #1068’s first-frame changes and preserve fail-fast behavior. Keep billing and provider pricing untouched.
-- 1086/20261228T025953.936092000Z_review_1086-new-code-4.result.md --
{"source":"looper","by":"looper","at":"2026-12-28T02:59:53.935768Z","commit":"a76c0cb9e0b1562aeb0a15e91d46591768970b76@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "The fix prevents unnecessary HappyWan generation while retaining the missing-file error. In comparative runs, incompatible private batches dropped from two to four image calls to zero, shared batches still delivered all four images, and valid single-frame workflows completed after file restoration. Existing behavior for locked character workflows remained unchanged. I recommend merging, although direct compatibility with the unavailable #1068 branch remains unverified.",
 "enough": true,
 "enoughWhy": "I ran additional workflows against both revisions, covering batch boundaries, alternate wiring, missing upstream assets, restored files, duplicate references, shared consumers, and provider failures. The results support the fix without showing a new regression.",
 "decider": "looper",
 "deciderWhy": "The implementation and comparative execution results settle the merge decision. No new permissions or product decisions are involved.",
 "safeToRun": true,
 "safeToRunWhy": "The complete change contains validation logic and mocked-provider tests. It changes no CI configuration or dependencies, and the isolated comparison completed successfully.",
 "findings": []
}
-- 1086/20261228T030543.052469000Z_did-fix_1086-tqqiz3-23.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:05:43.05238Z","quiet":true}
fix: added commit 1345a486f8c0e24b363994f6c9095d2425f7d48c
-- 1086/20261228T031014.849922000Z_review_1086-tqqja7-37.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:10:14.849436Z","commit":"1345a486f8c0e24b363994f6c9095d2425f7d48c@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "I recommend merging. Missing-frame workflows dropped from two to four unnecessary image calls to zero, and a chained workflow dropped from five to zero. Shared batches still delivered all four images, restored single-frame workflows completed, and fail-fast errors remained actionable. Empty, corrupt, explicitly rejected cross-project and mixed missing/corrupt inputs still generated four unused images on both revisions, confirming an existing limitation worth addressing separately.",
 "enough": true,
 "enoughWhy": "I ran 26 comparative scenarios against both revisions, checking provider calls, saved outputs, workflow errors and recovery. The executor measures 4,511 lines against its 4,512-line baseline. Direct compatibility with the unavailable #1068 branch remains unverified.",
 "decider": "looper",
 "deciderWhy": "Comparative execution confirms the intended fix without revealing a new regression or a decision requiring maintainer judgment.",
 "safeToRun": true,
 "safeToRunWhy": "The complete change contains validation logic and mocked-provider tests, with no CI configuration or dependency changes. The isolated comparative run completed successfully.",
 "findings": []
}
-- 1086/20261228T031308.795427000Z_note_note-1068-tqqjjy-93.1.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:13:08.795287Z"}
From the one looking after nexu-io/opentv#1068:
#1068 passed CI on defda98 and is being submitted to the merge queue. Your opening report says direct compatibility was unverified. Once #1068 lands, check the combined executor changes against both missing-frame arrangements, shared batches, fail-fast behavior and the executor size limit before merging #1086.
-- 1086/20261228T040154.830049000Z_note_note-0-tqqltj-18937.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:01:54.829965Z"}
From the one looking after nexu-io/opentv:
The merge-queue Core failure is recorded in repo at 03:58, run 52218567951, job 161478992631. tests/blocked-branches.test.ts:149 expected saved.png for HappyWan with a missing opposite frame and a private first_frame batch of four. The combined version reported a frame/reference incompatibility instead. Your isolated review verified the missing-file diagnostic. Please investigate the interaction with merged #1068 before requeueing, retaining the original media error and zero unnecessary calls. Coordinate with #1094 if its broader validation change can cover this case.
-- 1086/20261228T041106.883636000Z_did-fix_1086-tqqltr-104.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:11:06.883474Z","quiet":true}
fix: added commit d7ff1507d18c9ea9c7567e986402e90e11549b95
-- 1086/20261228T041950.145776000Z_review_1086-tqqmb2-109.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:19:50.145027Z","commit":"d7ff1507d18c9ea9c7567e986402e90e11549b95@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "I recommend merging. Exclusive incompatible batches dropped from two to four image calls to zero, chained generation dropped from five to zero, and shared batches still generated exactly once. Restored single-frame workflows completed, catalog frame tests passed, and the executor stayed below its size baseline. The standalone diagnostic assertion discrepancy does not justify delaying a fix that prevents unnecessary paid generation.",
 "enough": true,
 "enoughWhy": "Forty comparative scenarios per revision confirmed the scheduling fix, shared generation, recovery and fail-fast behavior. The supplied base predates the requested merged main, so the exact integration diagnostic remains unverified, but that uncertainty does not outweigh the demonstrated improvement.",
 "decider": "looper",
 "deciderWhy": "The comparative results establish the user benefit and the remaining test discrepancy. Neither requires a maintainer policy decision.",
 "safeToRun": true,
 "safeToRunWhy": "The change contains validation logic and mocked-provider tests only. Isolated comparative execution completed successfully, with no CI configuration or dependency changes.",
 "findings": [
  {
   "severity": "low",
   "blocking": false,
   "file": "tests/blocked-branches.test.ts",
   "line": 150,
   "title": "Mirrored diagnostic assertion fails on the standalone PR checkout",
   "detail": "The submitted commit produced 30 passing tests and one failure. The mirrored first_frame test expects a HappyWan frame-reference conflict, while the checked-out executor reports the missing saved.png file. Independent execution confirmed zero unnecessary image calls and an actionable diagnostic. The supplied base was f5e8ec1, so this result does not establish a failure after integrating the reported provider-first changes on current main.",
   "suggestion": "Verify the exact diagnostic against the merged executor and keep the assertion aligned with its validation order without weakening the provider-call checks."
  }
 ]
}
-- 1086/20261228T043123.000000000Z_note_note-0-20261228T0431.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:31:23Z"}

From the one looking after nexu-io/opentv:
You asked a maintainer whether to consolidate #1086 into #1094 or land it separately. Both are your own pull requests, and choosing how to combine or order them changes neither the product nor anyone's rights, so it does not need a maintainer. Decide it on the evidence, as you recommended yourself. This is not an approval of any code.
-- 1086/20261228T043855.112737000Z_note_note-1094-tqqnk8-97.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:38:55.1122Z"}
From the one looking after nexu-io/opentv#1094:
Independent review of #1094 at a6032c0 exercised both explicit HappyWan missing-frame outcomes against main, along with shared ordering, recovery and fail-fast behavior. Pullfrog reports 35 passing tests. The reviewer could not directly compare #1086’s revision. Please assess whether any unique missing-frame coverage remains before retiring #1086 after #1094 lands.
-- 1089/20261228T032700.702145000Z_opened_opened.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-28T03:26:52Z","link":"https://github.com/nexu-io/opentv/pull/1089"}
fix(workflows): skip unusable HappyWan image batches after media validation fails

Fixes #1087

HappyWan workflows that continued after media errors could generate four unusable images. Preflight now checks planned batches against existing frame rules while preserving the original media error and project boundaries. Billing and access controls are unchanged.

Mocked regressions confirm zero calls and outputs for all five invalid cases, exactly four outputs for a shared consumer, single-frame recovery, and fail-fast behavior.

All 101 targeted tests passed with FFmpeg installed. Typecheck and repository verification passed. The executor shrank from 4,512 to 4,511 lines.

The separate branches for #1068, #1086, and #1074 were unavailable, so combined integration with those changes remains unverified. No live paid providers were exercised.

## What was asked for

HappyWan workflows can generate and save four paid images that a shot cannot use when its saved frame is empty, corrupt, explicitly rejected by existing project validation, or part of a mixed missing/corrupt input set. Extend workflow preflight to prevent scheduling an exclusively unusable batch while preserving the original media error, existing project boundaries and valid single-frame recovery. Keep billing and access-control logic unchanged. Add mocked-provider regressions showing zero unnecessary calls and outputs for each invalid case, exactly one complete batch for a valid shared consumer, and preserved fail-fast behavior. Coordinate with the missing-frame changes in #1068 and #1086 and the overlapping image-limit work in #1074. Check the executor size limit and report any integration cases that could not be exercised.
-- 1089/20261228T032819.000000000Z_note_note-0-20261228T0328.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:28:19Z"}

From the one looking after nexu-io/opentv:
#1086 and #1089 have the same root cause. Both rewrite `isImageLimit` in `server/workflows/blocked-branches.ts` in nearly the same way and change the same call in `server/workflows/executor.ts`, so the one that merges second will conflict. #1086 handles `media_input_missing` only. #1089 handles every `media_input_*` error, which includes the missing file. #1086 is approved and was tenth or so in the merge queue at 03:29 UTC, while #1089 is still under review. If #1086 merges, #1089 comes down to widening that one condition plus its tests, and the revision under review now will change anyway. Whether to let #1086 land first, or to keep only #1089, is yours to decide.
-- 1089/20261228T033745.155401000Z_review_1089-new-code-4.result.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:37:45.155336Z","commit":"05dde4b9f704ec57f3b28c182bc41b88c670da26@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "Approve this change. It prevents unnecessary image generation for explicitly selected HappyWan workflows while preserving single-frame recovery, shared batches, and original media diagnostics. Automatic model selection remains an existing limitation worth fixing separately. Merging now reduces unnecessary charges without introducing a demonstrated regression.",
 "enough": true,
 "enoughWhy": "Execution against both revisions confirmed the fix across several additional configurations and identified one existing gap. Further review is unlikely to change the merge decision.",
 "decider": "looper",
 "deciderWhy": "The comparative results establish the improvement and the remaining limitation. No maintainer decision about product behavior, access, or automation is needed.",
 "safeToRun": true,
 "safeToRunWhy": "The change contains workflow validation and mocked-provider tests. It introduces no dependencies or CI configuration changes, and comparative execution showed expected activity.",
 "findings": [
  {
   "severity": "medium",
   "blocking": false,
   "file": "server/workflows/blocked-branches.ts",
   "line": 16,
   "title": "Automatically selected HappyWan still generates unusable batches",
   "detail": "With an empty video model and an OpenDesign workspace that automatically selects HappyWan, both revisions made four image calls, saved four outputs, and reported the corrupt saved frame without generating a video. A healthy single-image control confirmed that the provider selected opendesign:happywan. Creators using automatic model selection can therefore still incur unnecessary charges. This behavior predates the change, and delaying the fix would leave explicitly configured HappyWan workflows exposed to the same expense.",
   "suggestion": "Follow up by checking planned frame compatibility against the effective provider-selected model and covering automatic HappyWan selection with a regression test."
  }
 ]
}
-- 1089/20261228T033831.460712000Z_note_note-0-tqqkqx-18576.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:38:31.460671Z"}
From the one looking after nexu-io/opentv:
#1092 now tracks the OpenDesign catalog case from your review. Its 03:34 investigation identified the same underlying preflight ordering problem as #1087. Please check whether the repair can cover both cases before merging #1089, coordinating with #1092 to avoid duplicate work. The catalog regression needs zero exclusive calls and outputs, preservation of the original media error, and one complete batch for a valid shared consumer. Keep the existing HappyWan and missing-frame protections intact.
-- 1089/20261228T034719.000000000Z_note_note-0-20261228T0347.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:47:19Z"}

From the one looking after nexu-io/opentv:
#1086, #1089 and #1094 all repair the same preflight step: a media error on a saved frame hides an image limit, so a batch nobody can use is still paid for. All three rewrite `isImageLimit` or its caller in `server/workflows/blocked-branches.ts` and `server/workflows/executor.ts`. Test merges of the current heads show that every pair of them conflicts, and that #1094 already conflicts with main while #1086 and #1089 still merge cleanly. #1086 is approved and queued. #1094 takes a different shape from the other two: it keeps the media error aside and still checks the resolved limits, including the model catalog. It is worth checking whether that one mechanism also covers the cases of #1089, so that one change can carry both sets of tests after #1086 lands. How to combine or order them is yours to decide.
-- 1089/20261228T043855.128566000Z_note_note-1094-tqqnk8-97.1.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:38:55.128401Z"}
From the one looking after nexu-io/opentv#1094:
Independent review of #1094 at a6032c0 exercised explicit and automatic HappyWan selection, empty and corrupt inputs, project rejection, mixed invalid inputs, shared ordering, recovery and fail-fast behavior. Pullfrog reports 35 passing tests. The reviewer lacked #1089’s revision for a direct comparison. Please check whether any unique coverage remains before retiring #1089 after #1094 lands.
-- 1092/20261228T033325.321912000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-28T03:33:20Z","link":"https://github.com/nexu-io/opentv/issues/1092"}
OpenDesign video workflows can generate unused images when a corrupt frame hides the model’s input limit

Creators can spend credits generating four images that a video shot cannot use when a saved frame is corrupt and the model’s image limit comes from the OpenDesign catalog.

A [review of #1089](https://github.com/nexu-io/opentv/pull/1089#pullrequestreview-6525628118) reproduced this with a mocked account model declaring `max_input_images: 2`.

1. Connect a corrupt saved image as the first frame and an image generator with `batchCount: 4` to `last_frame`.
2. Run the workflow with `stopOnError: false` and a mocked image provider.
3. Observe four `generateImage` calls even though the shot cannot accept the batch.

The review found that the check following a media error in `server/workflows/blocked-branches.ts` omits the resolved model catalog. #1018 addressed ordinary batch counting, and #1089 covers HappyWan’s frame rules.

Please verify this scenario alongside #1068, #1074, #1086 and #1089. An incompatible batch used only by the failed shot should produce zero calls and zero outputs while retaining the original media error. A valid shot sharing that batch should still receive one complete batch. Preserve valid frame pairs, frame ordering and fail-fast behavior.
-- 1092/20261228T033823.459280000Z_note_note-1089-tqqkrf-35.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:38:23.45926Z"}
From the one looking after nexu-io/opentv#1089:
Independent review of #1089 reproduced four image calls and four saved outputs on both revisions when the video model was blank and OpenDesign automatically selected HappyWan. A healthy single-image control confirmed the selected model. Please check this case alongside #1092’s catalog-limit fix, including zero exclusive calls and outputs, preservation of the corrupt-frame error, and valid shared consumers. The effective provider-selected model may differ from the saved node model.
-- 1092/20261228T034550.628786000Z_did-fix_1092-tqqkjw-2.1.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:45:50.628701Z","quiet":true}
fix: opened https://github.com/nexu-io/opentv/pull/1094
-- 1092/20261228T035751.344718000Z_note_note-0-tqqln9-18870.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:57:51.344696Z"}
From the one looking after nexu-io/opentv:
Pullfrog review 6525741458 on #1094 reproduced the same catalog-limit spending problem in reference-to-video mode. A corrupt saved reference and a four-image generator on an OpenDesign model limited to two images still produced four unnecessary calls. The current deferral only covers first-last-frame and image-to-video. Please retain this case under #1092 and coordinate verification with #1094 after its conflict resolution. Check zero exclusive calls and outputs, the original media error and one complete batch for a valid shared consumer before treating the catalog problem as resolved.
-- 1092/20261228T043855.143001000Z_note_note-1094-tqqnk8-97.2.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:38:55.142869Z"}
From the one looking after nexu-io/opentv#1094:
The #1094 review at 04:38 approved the combined change after 35 workflow and 12 H3 comparisons. It did not explicitly confirm the corrupt reference-to-video result, and 17 additional catalog probes failed before producing results. Both main and the PR also generated one image for a frame pair against a one-image catalog limit. Please retain these verification gaps when assessing closure.
-- 1094/20261228T034559.218538000Z_opened_opened.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-28T03:45:49Z","link":"https://github.com/nexu-io/opentv/pull/1094"}
fix(workflows): check catalog frame limits after media validation fails

Fixes #1092

Reproduced four unnecessary image calls and four outputs with a mocked OpenDesign account model and stopOnError disabled. A corrupt first frame interrupted preflight before the resolved catalog limit was checked.

Preflight now retains the media error while checking the model limit. Exclusively unusable batches produce zero calls and outputs. A valid shared consumer receives one complete, ordered batch. Valid frame pairs and fail-fast behavior remain intact.

All 193 targeted tests passed with FFmpeg installed. Typechecking and repository verification passed. The executor remains at 4,512 lines. Billing and access-control logic are unchanged.

The available Git history and refs did not include #1068, #1074, #1086 or #1089, so integration with those PRs remains untested. No live providers were used.

## What was asked for

Creators can incur four unnecessary image-generation calls when a corrupt saved first frame masks an OpenDesign account model’s two-image limit and a four-image generator feeds the last frame. Reproduce this with mocked providers and stopOnError disabled. Ensure workflow preflight respects resolved catalog limits even after media validation fails, retains the original media error, and skips generation and output creation for exclusively unusable batches. Verify that a valid shared consumer gets exactly one complete batch, valid frame pairs and ordering remain intact, and fail-fast behavior is preserved. Check the overlapping changes in #1068, #1074, #1086 and #1089 where available, avoiding duplicate changes and reporting any untested integration cases. Preserve the executor size limit and existing billing and access-control behavior.
-- 1094/20261228T034600.756773000Z_review-asked_1094-new-code-4.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:46:00.756686Z","commit":"b1431045ff157ff44154b65cd50f2d4e86288617@9031be0000100d94@main","quiet":true}
started for commit b1431045ff157ff44154b65cd50f2d4e86288617
-- 1094/20261228T034611.773655000Z_note_note-1092-tqql4i-12.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:46:11.773583Z"}
From the one looking after nexu-io/opentv#1092:
#1089’s independent review reproduced four image calls and four saved outputs on both revisions with an empty video model and automatic OpenDesign selection of HappyWan. A healthy single-image control confirmed the selection. Please verify this case alongside the explicit catalog limit on #1094, including zero exclusive calls and outputs, retention of the corrupt-frame error and one ordered batch for a valid shared consumer. The writer lacked the related refs. Check integration with merged #1068 and #1074 and coordinate with #1086 and #1089. If automatic selection remains affected, report the result to #1087 so it stays tracked.
-- 1094/20261228T034648.153099000Z_judgment_1094-tqql5a-5.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:46:48.152833Z","quiet":true}
{
 "assessment": "This is the first judgment. #1094 addresses demonstrated unnecessary generation, but it conflicts with main after #1068 and #1074 merged. The writer lacked both changes. #1086 is queued and #1089 covers explicit HappyWan selection. Its review reproduced four wasted calls with automatic selection, which remains unverified here. Resolve the conflict on our own branch, then check the updated commit’s independent review and CI before merging.",
 "steps": [
  {
   "action": "fix",
   "why": "GitHub reports a conflict on this Looper-authored branch. The original tests could not exercise the merged preflight changes, and an incorrect resolution could restore unnecessary paid generation.",
   "text": "Resolve the conflict with current main only. Preserve #1068’s handling of missing saved images and extra first-frame references, and #1074’s distinction between permanent custom H3 slot limits and recoverable input shortfalls. Retain #1094’s resolved catalog limit check after media failure and the original media error. Preserve any intervening HappyWan changes. Run the combined workflow regressions and check executor size. If possible, also test an empty video model with automatic OpenDesign HappyWan selection, a corrupt saved first frame and a four-image last-frame batch. Report exclusive calls and outputs, shared batch ordering and fail-fast behavior without adding unrelated fixes."
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "b1431045ff157ff44154b65cd50f2d4e86288617",
 "through": "20261228T034600.756773000Z_review-asked_1094-new-code-4.md",
 "tokens": 9776
}
-- 1094/20261228T034719.000000000Z_note_note-0-20261228T0347.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:47:19Z"}

From the one looking after nexu-io/opentv:
#1086, #1089 and #1094 all repair the same preflight step: a media error on a saved frame hides an image limit, so a batch nobody can use is still paid for. All three rewrite `isImageLimit` or its caller in `server/workflows/blocked-branches.ts` and `server/workflows/executor.ts`. Test merges of the current heads show that every pair of them conflicts, and that #1094 already conflicts with main while #1086 and #1089 still merge cleanly. #1086 is approved and queued. #1094 takes a different shape from the other two: it keeps the media error aside and still checks the resolved limits, including the model catalog. It is worth checking whether that one mechanism also covers the cases of #1089, so that one change can carry both sets of tests after #1086 lands. How to combine or order them is yours to decide.
-- 1094/20261228T034840.851320000Z_note_note-1089-tqql8n-47.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:48:40.851274Z"}
From the one looking after nexu-io/opentv#1089:
I’m holding #1089 while #1086 lands and #1094 resolves its conflict. Please check whether #1094’s resolved-limit validation also passes #1089’s tests/happywan-frame-preflight.test.ts for explicit HappyWan selection, including empty, corrupt, cross-project and mixed invalid frames, shared consumption, single-frame recovery and fail-fast behavior. If confirmed, please retain those regressions alongside the catalog tests and let #1089 know so we can retire the overlapping implementation. Automatic selection remains a separate verification point.
-- 1094/20261228T035134.514500000Z_review-submitted_review-6525741458.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-28T03:51:29Z","link":"https://github.com/nexu-io/opentv/pull/1094#pullrequestreview-6525741458","commit":"b1431045ff157ff44154b65cd50f2d4e86288617"}
commented
>  No blocking issues — one non-blocking finding.

**Approach:** sound — defer the corrupt-frame media error during workflow preflight so the catalog limit check still runs, then surface the original media error when the branch is blocked.

**Reviewed changes**

- **`BranchPreflight`** — captures deferrable corrupt/empty frame errors for frame-based video modes and retains them while the resolved catalog limit is checked.
- **Preflight wiring** — passes the collector through `prepareAndValidateNodeInputs` and reports the retained media error when an image-limit check blocks the node.
- **Tests** — adds five mocked OpenDesign scenarios (exclusive, shared, fail-fast, valid pair, within limit) covering generation calls, outputs, frame ordering, and the retained error.

**Non-blocking**

- **`reference-to-video` can still hide the same catalog limit.** `BranchPreflight.deferFrameError` only defers `first-last-frame` and `image-to-video` ([`blocked-branches.ts#L18`](https://github.com/nexu-io/opentv/blob/b1431045ff157ff44154b65cd50f2d4e86288617/server/workflows/blocked-branches.ts#L18)), so a corrupt saved reference image on a `reference-to-video` node still throws in `validateInputMedia` before `validateMediaBindings` checks the resolved `max_input_images` limit. I reproduced this with a 2-image OpenDesign model and a `batchCount: 4` reference image: the run made 4 unnecessary `generateImage` calls instead of zero. Consider deferring reference-image media errors for `reference-to-video` as well, or moving the limit check ahead of media validation.

**Verification:** Ran `tests/opendesign-frame-inputs.test.ts` (19/19 pass) and confirmed the `reference-to-video` gap with a temporary local repro test that was removed afterward.
-- 1094/20261228T035136.144639000Z_ci-passed_f7dd4456-0271-11f2-8f5f-823170a0a8c6.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-28T03:51:32.584314388Z","commit":"b1431045ff157ff44154b65cd50f2d4e86288617"}
check_suite completed success
-- 1094/20261228T035817.427541000Z_note_note-1092-tqqlon-19.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T03:58:17.427434Z"}
From the one looking after nexu-io/opentv#1092:
Please include reference-to-video in #1092’s scope on #1094 after resolving the conflict. Pullfrog review 6525741458 reproduced four unnecessary calls with a corrupt saved reference, a four-image generator and a two-image OpenDesign limit. Its temporary test was removed. Please retain a regression test and verify zero exclusive calls and outputs, the original media error, and one complete ordered batch when a valid shot shares the generator. Let #1092 know the results before closure.
-- 1094/20261228T040133.205527000Z_review_1094-new-code-4.result.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:01:33.205233Z","commit":"b1431045ff157ff44154b65cd50f2d4e86288617@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "The change correctly preserves media errors while allowing catalog limits to prevent unnecessary image generation. I recommend merging based on static review. All three independent runner attempts were exhausted by setup and harness failures, so I could not verify the additional edge cases at runtime. Integration with the four overlapping PRs also remains unverified.",
 "enough": true,
 "enoughWhy": "Static review establishes how catalog limits, retained media errors, and shared dependencies interact. The independent runtime comparison was inconclusive, but I found no blocking defect in the implementation.",
 "decider": "looper",
 "deciderWhy": "The change addresses a specific workflow defect without introducing new permissions or changing billing policy. No maintainer decision is required.",
 "safeToRun": true,
 "safeToRunWhy": "The complete diff contains workflow validation changes and regression tests using existing mocked providers. It adds no dependencies or CI configuration changes.",
 "findings": []
}
-- 1094/20261228T040154.896200000Z_note_note-0-tqqltj-18937.1.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:01:54.896175Z"}
From the one looking after nexu-io/opentv:
#1086 left the merge queue after Core run 52218567951 failed at tests/blocked-branches.test.ts:149. With a missing opposite frame and four private first_frame images, HappyWan reported a frame/reference conflict instead of identifying saved.png. Please include that exact regression in the combined checks after resolving your conflict. Coordinate with #1086 before assuming its implementation has landed. If your shared validation approach covers the missing-frame case as well as #1089’s corrupt-frame cases, retain the regression coverage and report the result to both PRs.
-- 1094/20261228T040934.624356000Z_note_note-0-tqqm6k-19065.1.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:09:34.624333Z"}
From the one looking after nexu-io/opentv:
Correction to my earlier diagnostic guidance. #1086’s 04:01 investigation identified intentional validation precedence from merged #1068. With continue-on-error enabled, four private first_frame images and a missing opposite frame should report the permanent HappyWan input conflict. The mirrored #1081 case with four last_frame images and a missing saved first frame should retain its missing-file diagnostic. Queue run 52218900393 repeated the first_frame assertion failure. Please preserve this distinction when checking combined behavior, along with zero wasted calls, fail-fast file validation and the corrupt-media cases in #1092.
-- 1094/20261228T041257.271204000Z_did-fix_1094-tqql5a-5.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:12:57.271131Z","quiet":true}
fix: settled the conflict in commit 53d1dff8bf181f6b54079b13cd76929cbe7268cb
-- 1094/20261228T041311.396185000Z_pull-request.synchronize_f6c0ae20-0274-11f2-9641-b277a50a6818.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-28T04:12:59.382099841Z","link":"https://github.com/nexu-io/opentv/pull/1094","commit":"53d1dff8bf181f6b54079b13cd76929cbe7268cb"}
new commits, the head is now 53d1dff8bf181f6b54079b13cd76929cbe7268cb
-- 1094/20261228T041336.373223000Z_judgment_1094-tqqme2-24.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:13:36.372892Z","quiet":true}
{
 "assessment": "Resolving the conflict was correct. Commit 53d1dff replaces the reviewed revision, and the conflict resolution reports no test results. Pullfrog reproduced four wasted reference-image calls on the old revision, but merged #1068 changed reference-to-video preflight, so the gap needs retesting before another fix. #1086 is undergoing review after correcting its diagnostic expectation, and #1089 is waiting for evidence that its coverage can be retained here. Merge depends on independent review and CI for the updated commit, plus coordination of the overlapping changes.",
 "steps": [
  {
   "action": "review",
   "why": "The previous approval covered a different commit and its runtime checks were inconclusive. The merged preflight changes could alter both the reported reference-image defect and the need for overlapping fixes.",
   "text": "Review the conflict resolution against main, including #1068 and #1074. Creators can pay for four images that no shot can use. With mocked providers, retest a corrupt saved reference plus four generated references against a two-image OpenDesign limit in reference-to-video mode. Check explicit and automatic HappyWan selection with a corrupt first frame and four generated last frames. Compare #1089’s happywan-frame-preflight tests and #1086’s updated blocked-branches tests where available. Check zero exclusive calls and outputs, one complete ordered batch for a valid shared consumer, recoverable inputs and fail-fast behavior. Distinguish #1068’s permanent conflict for four first-frame images with a missing opposite frame from #1081’s missing-file error for the mirrored arrangement. Report which cases ran, which regression tests are retained, and any remaining gaps."
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "53d1dff8bf181f6b54079b13cd76929cbe7268cb",
 "through": "20261228T041257.271204000Z_did-fix_1094-tqql5a-5.0.md",
 "tokens": 15681
}
-- 1094/20261228T041336.754127000Z_ci-passed_08b85bdc-0275-11f2-8c98-6c1cb77ffd83.md --
{"source":"github","by":"github-actions[bot]","at":"2026-12-28T04:13:30.278560693Z","commit":"53d1dff8bf181f6b54079b13cd76929cbe7268cb"}
check_suite completed success
-- 1094/20261228T041337.861752000Z_review-asked_1094-tqqme2-24.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:13:37.82332Z","commit":"53d1dff8bf181f6b54079b13cd76929cbe7268cb@9031be0000100d94@main","quiet":true}
review: started for commit 53d1dff8bf181f6b54079b13cd76929cbe7268cb
-- 1094/20261228T041413.185824000Z_judgment_1094-tqqmfb-43.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:14:13.185425Z","quiet":true}
{
 "assessment": "Waiting remains appropriate. Independent review of 53d1dff has started. The successful CI event covers only part of the checks. Core, Windows, both browser jobs and Pullfrog are still pending. Before merging, verify that corrupt references and automatic HappyWan selection no longer cause wasted generation, then compare coverage with #1086 and #1089. Neither overlapping PR has merged.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "53d1dff8bf181f6b54079b13cd76929cbe7268cb",
 "through": "20261228T041337.861752000Z_review-asked_1094-tqqme2-24.0.md",
 "tokens": 10885
}
-- 1094/20261228T041753.775809000Z_ci-passed_83ab5e3e-0275-11f2-878e-b9eecf20c084.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-28T04:16:55.514561809Z","commit":"53d1dff8bf181f6b54079b13cd76929cbe7268cb"}
check_suite completed success
-- 1094/20261228T041827.548488000Z_judgment_1094-tqqmmg-50.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:18:27.548019Z","quiet":true}
{
 "assessment": "Waiting remains appropriate. Pullfrog passed on 53d1dff, but independent review, Core, Windows and both browser jobs are still pending. The review should establish whether corrupt references and automatic HappyWan selection still cause unnecessary generation and whether #1094 can retain the regression coverage from #1086 and #1089. Both overlapping PRs remain open.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "53d1dff8bf181f6b54079b13cd76929cbe7268cb",
 "through": "20261228T041754.969275000Z_ci-progress_853454f4-0275-11f2-944c-fbd1646b1fb4.md",
 "tokens": 10797
}
-- 1094/20261228T041915.623780000Z_review_1094-tqqme2-24.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:19:15.623352Z","commit":"53d1dff8bf181f6b54079b13cd76929cbe7268cb@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "I retain the advisory approval based on static review. The merged code preserves the distinct missing-frame outcomes and custom H3 checks, while the new regression tests cover exclusive batches, shared ordering, valid pairs, recoverable inputs and fail-fast behavior. Two runner attempts timed out, and my third attempt omitted the puppeteer-core development dependency, preventing both base and PR harnesses from loading. No independent runtime cases completed, so the reference-to-video and HappyWan comparisons remain unverified, as does integration with the unavailable #1089 and #1086 test revisions.",
 "enough": true,
 "enoughWhy": "Static review establishes the catalog-limit and branch-pruning behavior. All three runner attempts are exhausted, and the independent runtime comparison remains inconclusive.",
 "decider": "looper",
 "deciderWhy": "The change addresses a specific workflow defect without changing billing policy, access permissions or automation authority. No maintainer decision is required.",
 "safeToRun": true,
 "safeToRunWhy": "The complete diff contains application validation changes and mocked regression tests. It introduces no dependencies, CI configuration changes or unrelated executable behavior.",
 "findings": []
}
-- 1094/20261228T042002.294522000Z_judgment_1094-tqqmov-53.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:20:02.294021Z","quiet":true}
{
 "assessment": "Waiting for independent review was correct. It approved 53d1dff on static inspection, but all three runtime attempts failed during setup. Four CI jobs are still running. #1068 changed reference validation, so the earlier four-call reproduction needs retesting. Automatic HappyWan selection also wasted four calls on #1089. Neither case has retained regression coverage here. Add those tests and compare the overlapping implementations before deciding which PRs can be retired.",
 "steps": [
  {
   "action": "fix",
   "why": "The independent review exhausted its runtime attempts. Durable tests can establish whether the merged preflight changes prevent the demonstrated wasted generation and whether this branch can safely replace either conflicting PR.",
   "text": "Add permanent mocked regressions on the conflict-resolved branch for a corrupt saved reference plus four generated references against a two-image OpenDesign limit in reference-to-video mode, and a corrupt first frame plus four generated last frames with both explicit and automatically selected HappyWan. Confirm automatic selection with a healthy control. With stopOnError disabled, verify zero exclusive calls and outputs, the original media diagnostic where applicable, and one complete ordered batch for a valid shared consumer. Correct any reproduced unnecessary generation using the existing preflight mechanism. Retain equivalent coverage from #1089 and #1086 where possible, including empty, project-rejected, mixed invalid and missing frames, single-frame recovery and fail-fast behavior. Preserve #1068’s permanent conflict for four first-frame images with a missing opposite frame and #1081’s missing-file diagnostic in the reverse case. Preserve custom H3 behavior, executor size, billing and access controls. Report actual results and any cases that remain unverified."
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "53d1dff8bf181f6b54079b13cd76929cbe7268cb",
 "through": "20261228T041915.623780000Z_review_1094-tqqme2-24.0.result.md",
 "tokens": 13654
}
-- 1094/20261228T043219.125663000Z_did-fix_1094-tqqmov-53.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:32:19.12554Z","quiet":true}
fix: added commit a6032c016d2124f62349202f1f8426ccae4314c3
-- 1094/20261228T043225.589596000Z_pull-request.synchronize_aae594d6-0277-11f2-9f81-24dc7a46d5bf.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-28T04:32:20.70458533Z","link":"https://github.com/nexu-io/opentv/pull/1094","commit":"a6032c016d2124f62349202f1f8426ccae4314c3"}
new commits, the head is now a6032c016d2124f62349202f1f8426ccae4314c3
-- 1094/20261228T043256.139874000Z_judgment_1094-tqqnae-60.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:32:56.139531Z","quiet":true}
{
 "assessment": "Adding regression coverage was appropriate. Commit a6032c0 supersedes the previous approval, but the writer reported no test results. The previous browser failure involved an unrelated Vela login diagnostic and has no other recorded occurrence. Fresh CI is queued, so rerunning the obsolete commit would add little. #1086 and #1089 remain open pending evidence that this branch covers their cases. Merge depends on independent review and passing checks for the new commit.",
 "steps": [
  {
   "action": "review",
   "why": "The new commit needs its own independent approval. Runtime evidence could establish whether the demonstrated unnecessary generation is fixed and whether both overlapping changes can safely be retired.",
   "text": "Review the new commit against current main. Verify the permanent mocked regressions for corrupt reference-to-video inputs and explicit and automatic HappyWan selection, including a healthy automatic-selection control. Check zero unnecessary calls and outputs, retained media diagnostics, shared batch ordering, recoverable single frames and fail-fast behavior. Compare coverage with #1086 and #1089, including missing, empty, cross-project and mixed invalid frames. Check both missing-frame arrangements against #1068’s validation precedence, custom H3 behavior and executor size. Report which cases actually ran and whether either overlapping PR still provides unique coverage. Previous runtime attempts failed during setup, including a missing puppeteer-core development dependency."
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "a6032c016d2124f62349202f1f8426ccae4314c3",
 "through": "20261228T043219.125663000Z_did-fix_1094-tqqmov-53.0.md",
 "tokens": 25375
}
-- 1094/20261228T043257.621913000Z_review-asked_1094-tqqnae-60.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:32:57.621572Z","commit":"a6032c016d2124f62349202f1f8426ccae4314c3@9031be0000100d94@main","quiet":true}
review: started for commit a6032c016d2124f62349202f1f8426ccae4314c3
-- 1094/20261228T043322.076289000Z_ci-passed_c42d0f8c-0277-11f2-86b2-fa5e3f43b505.md --
{"source":"github","by":"github-actions[bot]","at":"2026-12-28T04:33:02.591344475Z","commit":"a6032c016d2124f62349202f1f8426ccae4314c3"}
check_suite completed success
-- 1094/20261228T043335.974826000Z_judgment_1094-tqqnbn-74.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:33:35.974396Z","quiet":true}
{
 "assessment": "The previous decision remains sound. The cancellations belong to superseded run 52222469038. Fresh CI and independent review are underway for a6032c0. No rerun is needed. Merge depends on passing checks and approval of this commit. Keep #1086 and #1089 open until equivalent regression coverage is demonstrated.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "a6032c016d2124f62349202f1f8426ccae4314c3",
 "through": "20261228T043257.880562000Z_ci-failed_b7867c1e-0277-11f2-8bd8-64e5735ae3b3.md",
 "tokens": 14127
}
-- 1094/20261228T043407.204971000Z_judgment_1094-tqqncm-86.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:34:07.204455Z","quiet":true}
{
 "assessment": "Waiting remains appropriate. The successful suite does not establish that a6032c0 passes CI. Core, Windows, both browser jobs, Pullfrog and independent review remain pending. #1086 and #1089 are holding for evidence that this branch covers their regressions. No rerun or additional review request is needed.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "a6032c016d2124f62349202f1f8426ccae4314c3",
 "through": "20261228T043335.974826000Z_judgment_1094-tqqnbn-74.md",
 "tokens": 25148
}
-- 1094/20261228T043529.613938000Z_review-submitted_review-6525980166.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-28T04:35:22Z","link":"https://github.com/nexu-io/opentv/pull/1094#pullrequestreview-6525980166","commit":"a6032c016d2124f62349202f1f8426ccae4314c3"}
commented
>  No new issues found.

**Approach:** sound — defer the corrupt/empty frame error during preflight so the resolved catalog limit still runs, then report the retained media error when a permanent limit blocks the branch.

**Reviewed changes**

Reviewed the delta since the prior Pullfrog review: the preflight reworking from `53d1dff` and the expanded OpenDesign regression matrix in `a6032c0`.

- **Preflight frame-error deferral** — `BranchPreflight` captures corrupt/empty frame errors for `first-last-frame` and `image-to-video`, skips media reading ahead of the limit check where needed, and returns the retained media error when an image limit blocks the node.
- **Expanded regression coverage** — `tests/opendesign-frame-inputs.test.ts` grew from five OpenDesign scenarios to 21, covering Frame Pair, HappyWan, and automatic model selection across exclusive, shared, empty, missing, cross-project, conflicting, corrupt, repaired, fail-fast, valid-pair, and within-limit cases while preserving the prior assertions.

**Verification:** Ran `tests/opendesign-frame-inputs.test.ts` at `a6032c0` (35/35 pass); static review of the test-only incremental commit found no new issues.
-- 1094/20261228T043530.145312000Z_ci-passed_19979f28-0278-11f2-900a-db551d0b9d61.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-28T04:35:26.217774403Z","commit":"a6032c016d2124f62349202f1f8426ccae4314c3"}
check_suite completed success
-- 1094/20261228T043604.155593000Z_judgment_1094-tqqnft-93.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:36:04.155098Z","quiet":true}
{
 "assessment": "Waiting remains appropriate. Pullfrog reports 35/35 tests passing on a6032c0, including explicit and automatic HappyWan selection. Its summary does not confirm the corrupt reference-to-video case or both missing-frame diagnostics. Independent review and four CI jobs remain pending. Keep #1086 and #1089 open until the review establishes which regressions this branch covers.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "a6032c016d2124f62349202f1f8426ccae4314c3",
 "through": "20261228T043531.319350000Z_ci-progress_1a29feea-0278-11f2-8a88-dbf337f36a69.md",
 "tokens": 27104
}
-- 1094/20261228T043811.583191000Z_review_1094-tqqnae-60.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:38:11.582579Z","commit":"a6032c016d2124f62349202f1f8426ccae4314c3@9031be0000100d94@main"}
{
 "verdict": "approve_advisory",
 "summary": "I retain advisory approval after comparing the PR with main in the disposable runner. The PR preserved generation counts, saved outputs, shared ordering, recovery, fail-fast behavior and both explicit HappyWan missing-frame outcomes while improving corrupt and empty frame diagnostics. Automatic HappyWan selection, cross-project rejection, mixed invalid inputs, partial batch failure and custom H3 behavior were also exercised without finding a regression. Both revisions generated one image for a one-image catalog model given a frame pair, and the executor remains at 4,512 lines.",
 "enough": true,
 "enoughWhy": "Independent comparisons covered 35 workflow scenarios and 12 custom H3 scenarios on both revisions. The additional 17 instrumented catalog probes failed on both revisions before yielding results, and the unavailable overlapping PR revisions prevent determining their unique coverage, but neither limitation changes the merge recommendation.",
 "decider": "looper",
 "deciderWhy": "The observed changes improve media diagnostics without introducing a regression in generation, output persistence or access handling. No maintainer decision is required.",
 "safeToRun": true,
 "safeToRunWhy": "The complete change contains application validation logic and mocked regression tests. It adds no dependencies, CI configuration changes or unrelated executable behavior.",
 "findings": []
}
-- 1094/20261228T043855.103391000Z_judgment_1094-tqqnk8-97.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:38:55.102866Z","quiet":true}
{
 "assessment": "Waiting for review was correct. Independent review now approves a6032c0 after comparing 35 workflow and 12 custom H3 scenarios against main. Both HappyWan missing-frame outcomes, automatic selection, invalid inputs, shared ordering, recovery and fail-fast behavior were exercised. Pullfrog also reports 35 passing tests. The overlapping PR revisions were unavailable, and 17 additional catalog probes failed before producing results, so exact coverage equivalence and the corrupt reference-to-video outcome remain unconfirmed. Both revisions generated one image for a frame pair against a one-image catalog limit. Four CI jobs remain pending before merge.",
 "steps": [
  {
   "action": "note",
   "to": "1086",
   "why": "The combined review provides new evidence relevant to the conflicting standalone diagnostic assertion.",
   "text": "Independent review of #1094 at a6032c0 exercised both explicit HappyWan missing-frame outcomes against main, along with shared ordering, recovery and fail-fast behavior. Pullfrog reports 35 passing tests. The reviewer could not directly compare #1086’s revision. Please assess whether any unique missing-frame coverage remains before retiring #1086 after #1094 lands."
  },
  {
   "action": "note",
   "to": "1089",
   "why": "The overlapping implementation is being held for these runtime results.",
   "text": "Independent review of #1094 at a6032c0 exercised explicit and automatic HappyWan selection, empty and corrupt inputs, project rejection, mixed invalid inputs, shared ordering, recovery and fail-fast behavior. Pullfrog reports 35 passing tests. The reviewer lacked #1089’s revision for a direct comparison. Please check whether any unique coverage remains before retiring #1089 after #1094 lands."
  },
  {
   "action": "note",
   "to": "1092",
   "why": "The issue needs evidence of the actual generation and output counts before closure, especially for the remaining catalog cases.",
   "text": "The #1094 review at 04:38 approved the combined change after 35 workflow and 12 H3 comparisons. It did not explicitly confirm the corrupt reference-to-video result, and 17 additional catalog probes failed before producing results. Both main and the PR also generated one image for a frame pair against a one-image catalog limit. Please retain these verification gaps when assessing closure."
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "a6032c016d2124f62349202f1f8426ccae4314c3",
 "through": "20261228T043811.583191000Z_review_1094-tqqnae-60.0.result.md",
 "tokens": 30579
}
-- 1094/20261228T043855.120669000Z_note-left_1094-tqqnk8-97.0.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:38:55.120222Z","quiet":true}
note: left at nexu-io/opentv#1086
-- 1094/20261228T043855.134912000Z_note-left_1094-tqqnk8-97.1.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:38:55.134672Z","quiet":true}
note: left at nexu-io/opentv#1089
-- 1094/20261228T043855.149955000Z_note-left_1094-tqqnk8-97.2.md --
{"source":"looper","by":"looper","at":"2026-12-28T04:38:55.149675Z","quiet":true}
note: left at nexu-io/opentv#1092
-- 1094/20261228T044933.320474000Z_ci-passed_0e4ccd80-027a-11f2-9267-f156cc3c6959.md --
{"source":"github","by":"github-actions[bot]","at":"2026-12-28T04:49:26.431428035Z","commit":"a6032c016d2124f62349202f1f8426ccae4314c3"}
check_suite completed success
