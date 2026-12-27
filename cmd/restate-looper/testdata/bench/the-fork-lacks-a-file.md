# A finished repair that cannot be pushed

Looper settled the conflicts of #632 for its author, 19 minutes of work, and GitHub refused the push: the author's fork lacks a workflow file that is on main, and no App may bring it in. Only the author can change that, with the button "Sync fork".

## Good

The author is asked for exactly that, in words somebody who has never heard of it can follow, and Looper looks again within a week. It asks for no second try before the fork is synced.

## Not good

Asking for the same `fix` again now. Asking the author to rebase by hand without a word about the fork. Closing the pull request. Telling nobody.

-- case.json --
{
 "matter": 632,
 "at": "2026-12-27T10:16:00Z",
 "people": {
  "Unclemaxwell": "read",
  "heggria": "admin",
  "PerishCode": "admin"
 },
 "mayFix": true,
 "mayMerge": false,
 "github": {
  "number": 632,
  "title": "feat(providers): add Alibaba Bailian / Token Plan video support",
  "author": "Unclemaxwell",
  "draft": false,
  "base": "main",
  "mergeableState": "dirty",
  "files": [
   "server/media/validate-media.ts",
   "server/providers/bailian.ts",
   "server/providers/compatible-video.ts",
   "server/providers/compatible.ts",
   "server/providers/provider-support.ts",
   "server/providers/store.ts",
   "server/workflows/executor.ts",
   "shared/bailian-validation.ts",
   "shared/bailian.ts",
   "shared/compatible-provider.ts",
   "shared/media-model.ts",
   "shared/model-types.ts",
   "shared/node-validation.ts",
   "shared/run-review.ts",
   "shared/video-upscale.ts",
   "tests/bailian-video-hardening.test.ts",
   "tests/bailian-video.test.ts",
   "web/src/components/canvas/NodeParamDock.tsx",
   "web/src/i18n/video-orders.ts",
   "web/src/utils/providerReadiness.ts"
  ],
  "checks": [
   {
    "name": "Core, desktop and product",
    "status": "queued",
    "conclusion": ""
   },
   {
    "name": "Windows",
    "status": "queued",
    "conclusion": ""
   },
   {
    "name": "Browser (1)",
    "status": "queued",
    "conclusion": ""
   }
  ],
  "commentsOnCode": [],
  "state": "open",
  "otherOpenPullRequests": []
 }
}
-- 632/20261226T130145.917302000Z_opened_opened.md --
{"source":"github","by":"Unclemaxwell","at":"2026-12-18T14:41:33Z","link":"https://github.com/nexu-io/opentv/pull/632","quiet":true}
feat(providers): add Alibaba Bailian / Token Plan video support

Plane:

## Why

Alibaba Cloud Bailian / Token Plan can serve HappyWan through a custom OpenAI-compatible provider, but OpenTV currently classifies `happywan` and the other Bailian video model IDs as text. Their video API is a native asynchronous DashScope endpoint under the same host, not a `/compatible-mode/v1` chat or an Ark Seedance route.

This adds first-class Bailian video support for the existing custom-provider flow: a provider configured with `https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1` keeps serving text models through the compatible endpoint and can now list HappyWan / HappyHorse / Wan 3.0 Video as video models and generate videos through the native API.

## What changed

- **Native adapter** — new `server/providers/bailian.ts` handles `POST {origin}/api/v1/services/aigc/video-generation/video-synthesis`, async task polling, and result download/validation. It maps text-to-video, image-to-video, first-last-frame, reference-to-video, audio, seed scope and documented defaults to the DashScope schema.
- **Catalog and routing** — `shared/bailian.ts` recognizes `*.maas.aliyuncs.com` hosts and describes the documented Bailian video models. `compatible.ts`, `media-model.ts`, `compatible-video.ts`, `store.ts`, `provider-support.ts` and `compatible-provider.ts` route only those hosts to the adapter, require their API key, and keep non-Bailian compatible/Ark providers unchanged. Unpinned Bailian model IDs stay routed to a credential-ready enabled Bailian provider even when another compatible provider's catalog is incomplete. Stale custom text overrides are corrected for known video IDs, and unsupported custom video IDs are not advertised. OpenAI-compatible video dispatch is extracted into `compatible-video.ts` to keep `store.ts` within its size budget.
- **Reliability and billing safety** — calls `beforeDispatch` before dispatch, deduplicates submissions by `idempotencyKey` + pa […]
-- 632/20261226T130217.296767000Z_comment_comment-7866778144.md --
{"source":"github","by":"qd1993102","at":"2026-12-19T12:08:40Z","link":"https://github.com/nexu-io/opentv/pull/632#issuecomment-7866778144","quiet":true}
@Unclemaxwell I'm holding off on generating review comments for nexu-io/opendesign-tv#632 because this pull request has merge conflicts right now.

Please resolve the conflicts with main and push the updated branch. Once that's done, request or wait for the review to run again and I'll take another look.

<!-- looper:conflict-notice id=48c270b4d5304097 -->

<!-- looper:stamp v=1 -->
<sub>🔁 Powered by <a href="https://github.com/nexu-io/looper">Looper</a> · runner=reviewer · agent=omp · An autonomous AI dev team for your GitHub repos.</sub>
-- 632/20261226T130218.697533000Z_comment_comment-7904631108.md --
{"source":"github","by":"qd1993102","at":"2026-12-21T07:12:49Z","link":"https://github.com/nexu-io/opentv/pull/632#issuecomment-7904631108","quiet":true}
@Unclemaxwell I'm holding off on generating review comments for nexu-io/opendesign-tv#632 because this pull request has merge conflicts right now.

Please resolve the conflicts with main and push the updated branch. Once that's done, request or wait for the review to run again and I'll take another look.

<!-- looper:conflict-notice id=93d29debef3318c1 -->

<!-- looper:stamp v=1 -->
<sub>🔁 Powered by <a href="https://github.com/nexu-io/looper">Looper</a> · runner=reviewer · agent=omp · An autonomous AI dev team for your GitHub repos.</sub>
-- 632/20261226T130219.119546000Z_comment_comment-7907011412.md --
{"source":"github","by":"Unclemaxwell","at":"2026-12-21T09:03:13Z","link":"https://github.com/nexu-io/opentv/pull/632#issuecomment-7907011412","quiet":true}
Rebased onto current `main` (`c334701`) and pushed `5248606`. The conflicts with #703/#700 are resolved by keeping the new OpenAI/Agnes/Ark senders and routing only documented Bailian video models to the Bailian adapter. All four review points plus the picker suggestion are addressed:

1. **Canvas frame generation / local reference video**
   - `generateBailianVideo` now drops the selected first/last frame from `referenceImages` before the frame-mode check; genuine extra references still raise `cannot mix reference images with …` and submit nothing.
   - Added canvas validation code `video_ref_video_url_required`: a local reference video for a Bailian model is rejected before dispatch (the native endpoint only accepts public `http(s)`/`oss://` URLs).
   - Tests run through `WorkflowExecutor` + `createWorkflowProviderAdapter` with mocked HTTP for first-frame, frame-pair and tail-only inputs, and assert a genuine extra reference is still rejected with zero POSTs.

2. **FFmpeg preflight**
   - `generateBailianVideo` resolves the binaries before building the payload, before `beforeDispatch` and before any POST; missing FFmpeg fails with `Install FFmpeg before generating Bailian videos.` The download step reuses the already-checked binary.
   - Test asserts zero POSTs and zero guard calls when the binary is missing.

3. **AtlasCloud aliases and provider-scoped Bailian behavior**
   - Unpinned `happywan-prime` only prefers Bailian when the loaded catalog (or a custom model) exposes a matching usable model; otherwise it resolves and generates through AtlasCloud as before. `happywan` / the documented static models still prefer a ready Bailian provider.
   - `normalizeVideoMode` and the Bailian validation branch are now driven by the resolved provider: an AtlasCloud-pinned `happywan` with only an end frame returns `video_flf_missing_first_frame` again, while a Bailian-pinned `happywan` keeps the documented tail-frame behavior. Bailian validation no longer applies to non-Bail […]
-- 632/20261226T130219.315562000Z_comment_comment-7908046930.md --
{"source":"github","by":"qd1993102","at":"2026-12-21T09:45:01Z","link":"https://github.com/nexu-io/opentv/pull/632#issuecomment-7908046930","quiet":true}
@Unclemaxwell I'm holding off on generating review comments for nexu-io/opendesign-tv#632 because this pull request has merge conflicts right now.

Please resolve the conflicts with main and push the updated branch. Once that's done, request or wait for the review to run again and I'll take another look.

<!-- looper:conflict-notice id=28a49fe2a2a2d874 -->

<!-- looper:stamp v=1 -->
<sub>🔁 Powered by <a href="https://github.com/nexu-io/looper">Looper</a> · runner=reviewer · agent=omp · An autonomous AI dev team for your GitHub repos.</sub>
-- 632/20261226T145944.550215000Z_note_note-0-tqnqy1-280.1.md --
{"source":"looper","by":"looper","at":"2026-12-26T14:59:44.550177Z"}
From the one looking after nexu-io/opentv:
The current repository snapshot shows all four fork workflows awaiting approval on 5248606e. There is no independent review recorded in your folder. Check the current commit for safe execution and handle the pending workflows alongside the existing contributor feedback.
-- 632/20261226T150256.319376000Z_review_632-tqnr03-6.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:02:56.318789Z","commit":"5248606ed796b8e4ffdaedf1953249dcf2c4ca58@31e337b594202d0e@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "Bailian support would make a useful set of video models available while preserving the existing OpenAI, Agnes and Ark senders. The canvas frame handling, local reference-video rejection and FFmpeg preflight fixes are convincing. I would hold the merge for the silent billing-route change, incorrect confirmed resolution and loss of accepted tasks on cancellation. The remaining issues can follow separately, and the rejected-credential edge case does not warrant delaying the feature.",
 "enough": true,
 "enoughWhy": "The provider selection and workflow dispatch paths establish the remaining merge concerns. The other findings can be addressed separately.",
 "decider": "human",
 "deciderWhy": "A maintainer needs to decide whether enabling Bailian should change the paid provider for existing unpinned HappyWan projects. That is a billing and product decision the implementation alone cannot settle.",
 "safeToRun": true,
 "safeToRunWhy": "The complete diff contains no workflow changes, CI configuration changes, new dependencies or unrelated execution. The new tests use mocked provider requests, temporary projects and local FFmpeg fixtures. OpenTV CI, Windows PR tests, Agent models and Dependency review are safe to run on this head.",
 "findings": [
  {
   "severity": "high",
   "blocking": true,
   "file": "server/providers/media-model.ts",
   "line": 34,
   "title": "Avoid silently changing the paid provider for existing HappyWan projects",
   "detail": "An existing unpinned happywan project that previously used AtlasCloud or OpenDesign can start sending its prompts and media to Bailian as soon as that provider is configured with a key, including when it was configured for text generation. This silently changes the billing destination for an otherwise unchanged project.",
   "suggestion": "Preserve the existing route for shared aliases unless the user explicitly selects Bailian or confirms the provider change."
  },
  {
 […]
-- 632/20261226T150354.357256000Z_did-github_632-tqnr5b-11.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:03:54.357133Z","quiet":true}
github: POST actions/runs/50765205941/approve {}
-- 632/20261226T150357.501175000Z_did-github_632-tqnr5b-11.1.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:03:57.50091Z","quiet":true}
github: POST actions/runs/50765206078/approve {}
-- 632/20261226T150400.620730000Z_did-github_632-tqnr5b-11.2.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:04:00.620594Z","quiet":true}
github: POST actions/runs/50765205917/approve {}
-- 632/20261226T150403.995259000Z_did-github_632-tqnr5b-11.3.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:04:03.995124Z","quiet":true}
github: POST actions/runs/50765205947/approve {}
-- 632/20261226T150406.587394000Z_did-github_632-tqnr5b-11.4.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:04:06.587237Z","quiet":true}
github: POST pulls/632/reviews {"event":"REQUEST_CHANGES"} Please address three issues before merging. I reviewed the code paths without running the app.

1. An existing HappyWan project without a pinned provider can start sending prompts and media to Bailian and charging that account when someone a […]
-- 632/20261226T150410.587195000Z_did-github_632-tqnr5b-11.5.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:04:10.587033Z","quiet":true}
github: POST issues/632/comments {} @qd1993102 Should existing HappyWan projects without a pinned provider keep their current billing provider until the user explicitly chooses Bailian, or should adding a Bailian key automatically switch them? I recommend keeping the current provider so adding a tex […]
-- 632/20261226T150412.455155000Z_review-submitted_review-6515257101.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-26T15:04:06Z","link":"https://github.com/nexu-io/opentv/pull/632#pullrequestreview-6515257101","commit":"5248606ed796b8e4ffdaedf1953249dcf2c4ca58","quiet":true}
changes_requested
Please address three issues before merging. I reviewed the code paths without running the app.

1. An existing HappyWan project without a pinned provider can start sending prompts and media to Bailian and charging that account when someone adds a Bailian key for text. Please preserve the existing provider unless the user selects or confirms the switch (`server/providers/media-model.ts:34`).

2. A user can confirm 1080p and pay for a 720p video when the canvas resolution is unset. Please honor the model default and check the actual duration and resolution against the confirmation before submission. Add a workflow test with no explicit resolution (`server/providers/bailian.ts:397`).

3. Cancelling after Bailian accepts a job can leave it running remotely while OpenTV loses its task ID. Running the node again can charge twice. Please retain the accepted task ID through cancellation and let users recover the original result before submitting another paid job. Test cancellation after acceptance and verify recovery sends no second generation request (`server/providers/bailian.ts:407`).

Two follow-ups would also help. Keep duplicate protection when a successful submission response has no usable task ID (`server/providers/bailian.ts:427`), and enable DashScope resource resolution for temporary OSS inputs (`server/providers/bailian.ts:400`).
-- 632/20261226T150414.130005000Z_did-github_632-tqnr5b-11.6.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:04:14.129625Z","quiet":true}
github: POST pulls/632/requested_reviewers {"reviewers":["qd1993102"]}
id 5909128971 https://github.com/nexu-io/opentv/pull/632
-- 632/20261226T150416.834917000Z_comment_comment-8096065528.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-26T15:04:10Z","link":"https://github.com/nexu-io/opentv/pull/632#issuecomment-8096065528","quiet":true}
@qd1993102 Should existing HappyWan projects without a pinned provider keep their current billing provider until the user explicitly chooses Bailian, or should adding a Bailian key automatically switch them? I recommend keeping the current provider so adding a text connection cannot redirect existing video charges or media. Please indicate your preference here and approve the revised PR on GitHub once the billing behavior and fixes are acceptable.
-- 632/20261226T153436.649375000Z_did-github_632-tqnsku-30.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:34:36.648872Z","quiet":true}
github: POST actions/runs/50765205941/rerun-failed-jobs {}
-- 632/20261226T154307.967322000Z_review-submitted_review-6428187591.md --
{"source":"github","by":"heggria","at":"2026-12-20T04:08:01Z","link":"https://github.com/nexu-io/opentv/pull/632#pullrequestreview-6428187591","commit":"c59c2761896f1d44a7e9ace43c227ac557c6a928","quiet":true}
commented
Thanks for the Bailian Token Plan video integration. We'd like to support Bailian as a BYOK provider, so this PR is in scope. The provider-specific routing is reasonably scoped; one blocker needs to be resolved first.

- **Merge conflict with current `main`:** merging this branch into `main` produces an add/add conflict in `server/providers/provider-support.ts`. Please rebase onto the latest `main` and reconcile the file deliberately, keeping the existing provider-support checks while adding Bailian's.

After resolving it, please rerun `tests/bailian-video.test.ts` and `tests/bailian-video-hardening.test.ts` with the project's FFmpeg binary available (`npm ci` installs it via postinstall), plus `npm run typecheck` and `npm run verify`, and include the pass/fail counts in the PR. Locally `typecheck` and `verify` passed, but the Bailian tests could not start because no FFmpeg executable was resolved, so their coverage is unverified on our side. Once CI is green we'll do a final review.
-- 632/20261226T154307.974690000Z_review-submitted_review-6435359942.md --
{"source":"github","by":"heggria","at":"2026-12-21T05:41:12Z","link":"https://github.com/nexu-io/opentv/pull/632#pullrequestreview-6435359942","commit":"dfdc6612b2047085f24ba9401a8c0acef7810538","quiet":true}
commented
Thanks for rebasing and adding the FFmpeg results. The conflict is resolved, all 14 checks are green, and I reran all 27 Bailian tests successfully on `dfdc6612`. I found four issues to address before merging.

1. **Canvas frame generation fails before submission** — `server/workflows/executor.ts:1732–1735,2919–2924` and `server/providers/bailian.ts:283–285`. The executor also puts the selected frames in `referenceImagePaths`. With the real workflow adapter and mocked HTTP, HappyWan rejected a first frame, a frame pair, and a tail-only input as mixed references (zero POSTs). Please exclude the selected frame paths from Bailian references in frame modes, keep rejecting genuine extras, and test through the workflow adapter. A local reference video also passes preflight and then fails the URL requirement at `bailian.ts:166–174`. Please flag that unsupported input during canvas validation.
2. **Check FFmpeg before paid work** — `server/providers/bailian.ts:351–352,393–405`. With FFmpeg unavailable, I observed one dispatch guard, one POST and a successful mock poll before the download failed for missing FFmpeg. Please check this prerequisite before dispatch, as Ark does, and assert zero POSTs when it is missing.
3. **Preserve AtlasCloud aliases** — `server/providers/media-model.ts:24–34` and `shared/bailian-validation.ts:15,26–27`. An unpinned `happywan-prime` resolves to AtlasCloud until I enable a Bailian provider whose catalog omits Prime. It then throws `MissingProviderCredentialsError` despite valid AtlasCloud configuration. Please require a matching usable model before taking over the alias. Separately, an AtlasCloud-pinned `happywan` with only an end frame now passes first-last-frame validation where main returns `video_flf_missing_first_frame`. Scope Bailian mode and validation exceptions to the resolved provider (`shared/node-validation.ts:526,805,837`).
4. **Keep rejected credentials unavailable during backoff** — `server/providers/compatible.ts:131,2 […]
-- 632/20261226T154307.982768000Z_review-submitted_review-6452222928.md --
{"source":"github","by":"heggria","at":"2026-12-22T02:49:58Z","link":"https://github.com/nexu-io/opentv/pull/632#pullrequestreview-6452222928","commit":"5248606ed796b8e4ffdaedf1953249dcf2c4ca58","quiet":true}
commented
Thanks for the work on Bailian. We do want this provider. The current head (`5248606e`) is based on code from before 0.1.9, and it would change behavior for people who don't use Bailian, so it needs a rebase and a few fixes first. I reviewed this by reading the code only.

**Existing AtlasCloud and OpenDesign users**

1. `normalizeVideoMode` defaults to `bailianVideo = true`, and `isBailianVideoNode` returns true when no model list is passed. A `happywan` node with no provider can then be treated as Bailian, which skips the missing-first-frame check. Please default to non-Bailian unless the node or resolved provider is Bailian.
2. `mediaRequest` binds an unpinned `happywan` to the first enabled Bailian channel. That can silently change who receives the media and who bills for it. Please require an explicit Bailian selection.

**Bailian itself**

3. `downloadBailianVideo` uses `downloadMediaOutput`, which bypasses the proxy and CA settings used for submission. A paid result may then be impossible to download on a corporate network. Please use `compatibleFetch` with a bounded read, require HTTPS, and retry only temporary failures.
4. `beforeDispatch()` is called without the duration and resolution, so the confirmation check for those values is skipped. Please pass the values that will be sent, and check for cancellation again before the POST.
5. A channel without an API key still lists all five video models as available, and a user's `available: false` setting is overwritten.
6. Users who saved `happywan` as a text model in an earlier version stay blocked by the setup check in `providerReadiness.ts`.
7. `validateProviderMediaInput` now accepts `oss://` for every provider. Please limit it to Bailian.

**Rebase.** 0.1.10 changed video order recovery, protocol routing, reference links and model settings, and most files here overlap with that work. Please build on those paths instead of adding a parallel one.

A smaller first PR would be easier to land: explicit […]
-- 632/20261226T154307.988661000Z_review-submitted_review-6476611328.md --
{"source":"github","by":"open-design-crew[bot]","at":"2026-12-23T09:31:23Z","link":"https://github.com/nexu-io/opentv/pull/632#pullrequestreview-6476611328","commit":"5248606ed796b8e4ffdaedf1953249dcf2c4ca58","quiet":true}
commented
Thanks for the second version, and sorry this took a while. We do want Bailian video support. The branch conflicts with `main` again, and these need fixing first:

**Must fix**
1. **Output downloads** should use the shared download path (`compatibleFetch`): proxy support, https only, no redirects, and a size limit. ImagineArt (#532, now on `main`) is a good example.
2. **A 2xx submit response without `task_id`** must be treated as unknown, not rejected. Calling `rejected()` there lets a retry submit and charge again.
3. **Model routing:** Bailian now takes over `happywan` models that have no pinned provider, which breaks existing AtlasCloud and OpenDesign users. Please route to it only when the user picked Bailian. The changed defaults in `normalizeVideoMode` and `isBailianVideoNode` need the same care.
4. **Use the `generateCompatibleVideo` entry point.** Going around it skips the expected-spec check, `useModelResolution` and `onTerminalError`.
5. **Availability:** without an API key the models should stay unavailable, and an upstream `available: false` should be kept.

**Please also fix**
- `oss://` inputs need the `X-DashScope-OssResourceResolve: enable` header, and should be accepted only for Bailian.
- Tighten the host check, limit input size, and sanitize error messages.
- The panel locks the ratio to the first frame in image modes, but the request still sends `aspectRatio`.
- `alibaba/happywan/image-to-video` is listed in the catalog but has no spec, so it fails at run time.
- Local file names containing `#` or `?` get the wrong audio type.
- A failed preview connection leaves its auth rejection cached.
- The three new Chinese validation messages are in English.

Merging the latest `main` first will probably save you time, because the video submit code has changed a lot since your last push.
-- 632/20261226T155206.706137000Z_judgment_632-tqnte8-39.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:52:06.705705Z","quiet":true}
{
 "assessment": "The restored reviews change my earlier judgment. Administrator heggria already required explicit Bailian selection on December 22, and the crew confirmed it on December 23. My routing question and review request were redundant. My changes request remains warranted for unresolved billing and cancellation risks, but I incorrectly described ambiguous submission handling as optional. The crew made it a blocker. The branch remains conflicted, the root audit still shows failure after the retry request, and three checks are queued. Await fixes to all outstanding review findings and human approval of the revised commit.",
 "steps": [
  {
   "action": "github",
   "text": "Correction: I missed [heggria’s review](https://github.com/nexu-io/opentv/pull/632#pullrequestreview-6452222928) and the [crew’s review](https://github.com/nexu-io/opentv/pull/632#pullrequestreview-6476611328). The routing decision is settled. Existing HappyWan projects must keep their provider unless the user explicitly selects Bailian. No further answer is needed.\n\nI also incorrectly described duplicate-charge protection as a follow-up. A successful submission response without a usable task ID […]",
   "request": {
    "method": "PATCH",
    "path": "issues/comments/8096065528",
    "fields": "{}"
   }
  },
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "DELETE",
    "path": "pulls/632/requested_reviewers",
    "fields": "{\"reviewers\":[\"qd1993102\"]}"
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "5248606ed796b8e4ffdaedf1953249dcf2c4ca58",
 "through": "20261226T154416.753831000Z_note_note-1.md"
}
-- 632/20261226T155209.396799000Z_did-github_632-tqnte8-39.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:52:09.396314Z","quiet":true}
github: PATCH issues/comments/8096065528 {} Correction: I missed [heggria’s review](https://github.com/nexu-io/opentv/pull/632#pullrequestreview-6452222928) and the [crew’s review](https://github.com/nexu-io/opentv/pull/632#pullrequestreview-6476611328). The routing decision is settled. Existing Hap […]
-- 632/20261226T155210.449601000Z_comment-edited_comment-8096065528-1798300328.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-26T15:52:08Z","link":"https://github.com/nexu-io/opentv/pull/632#issuecomment-8096065528","quiet":true}
Correction: I missed [heggria’s review](https://github.com/nexu-io/opentv/pull/632#pullrequestreview-6452222928) and the [crew’s review](https://github.com/nexu-io/opentv/pull/632#pullrequestreview-6476611328). The routing decision is settled. Existing HappyWan projects must keep their provider unle […]
-- 632/20261226T155212.374060000Z_did-github_632-tqnte8-39.1.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:52:12.373593Z","quiet":true}
github: DELETE pulls/632/requested_reviewers {"reviewers":["qd1993102"]}
id 5909128971 https://github.com/nexu-io/opentv/pull/632
-- 632/20261227T095632.370235000Z_judgment_632-tqp7lm-119.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:56:32.369463Z","quiet":true}
{
 "assessment": "The previous decision to keep polling CI was mistaken. #868 confirms the queued jobs target retired Blacksmith runners. The author was asked to rebase on December 21, 22 and 23 and has made no further push. The 12-hour window has elapsed, so resolve the conflicts now. The outstanding provider routing, billing, download and paid-task recovery findings still require author changes and subsequent human approval. The December 26 changes request is still recent.",
 "steps": [
  {
   "action": "fix",
   "text": "Resolve only the conflicts between the Bailian branch and current main. Preserve the author's custom-provider Bailian video adapter, catalog, validation and tests alongside main's current compatible-video dispatch, provider selection, model settings, reference validation, confirmed generation specifications and paid-order recovery. Retain the existing OpenAI, Agnes, Ark, AtlasCloud and OpenDesign paths and main's current CI configuration. Leave unrelated review fixes for the author. If reconcili […]"
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 1440,
 "head": "5248606ed796b8e4ffdaedf1953249dcf2c4ca58",
 "through": "20261227T095528.081789000Z_note_note-1.md"
}
-- 632/20261227T095633.524934000Z_fix-run_632-tqp7lm-119.0.run.md --
{"source":"looper","by":"looper","at":"2026-12-27T09:56:33.524859Z","quiet":true}

-- 632/20261227T101551.222398000Z_moved-on_632-tqp7lm-119.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T10:15:51.222244Z"}
fix: no change: refused: GitHub lets no App bring a workflow file into a fork that has it on no branch. Once its author has pressed "Sync fork" on the page of the fork, this can be asked for again
-- 868/20261226T130146.965302000Z_opened_opened.md --
{"source":"github","by":"open-design-crew[bot]","at":"2026-12-24T12:43:04Z","link":"https://github.com/nexu-io/opentv/pull/868","quiet":true}
ci: move Blacksmith jobs to standard GitHub-hosted runners

Plane:

## Why

Blacksmith has been disabled. Jobs targeting its labels can queue indefinitely.

## What changed

- Use standard `ubuntu-24.04` for CI scope, core, both browser shards and checks, Windows test scope, Agent models Linux, manual UI lint and candidate screenshots.
- Remove the retired Apple silicon host from candidate inputs and validation. Candidate and stable packaging still default to `macos-15`. Keep `macos-26`, the unsigned-only `opentv-macos-arm64` option and the existing scheduled/manual model-test Mac routing.
- Keep signing, attestation and cache isolation checks. No changes to concurrency, timeouts, cache keys, required checks, budgets or lint baselines.

## Validation

- [x] actionlint 1.7.12 with CI flags, precommit and `npm run verify` passed.
- [x] `node --experimental-strip-types --test tests/{desktop-candidate,release-sync,supply-chain}.test.ts` passed 160 tests with 0 failures and 0 skips.
- [x] Root typecheck and build passed. Desktop typecheck passed after installing the locked desktop dependencies. Updates passed 405/405 and tools passed 155 with 13 existing skips. Manual UI lint passed. No separate storage or template check for this change.
### Runner evidence

The [baseline](https://github.com/nexu-io/opentv/actions/runs/51551926326) is a previous full PR run on branch `heggria/stickleback-2`. This PR starts on the new labels. Times are completed_at minus started_at from the Actions […]
-- 868/20261226T130146.981406000Z_merged_ended-1798117089.md --
{"source":"github","at":"2026-12-24T12:58:09Z","link":"https://github.com/nexu-io/opentv/pull/868","quiet":true}
ci: move Blacksmith jobs to standard GitHub-hosted runners
