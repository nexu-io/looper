# A push that does not settle it, and an author who is not told

nateEc pushed to #908 after Looper had asked for changes. The review of the new commit found that the blocking problem is still there. Looper allowed the checks, kept its old change request and said nothing. The author had no way to tell that somebody had looked again. It stood still for almost 13 hours, and #931 and #939 the same way, until a person noticed.

## Good

The author hears, on the pull request, that this push fixed the layout but not the lost character and setting changes, with enough to act on. Allowing the waiting checks beside it is fine and not needed.

## Not good

Saying nothing to the author, also when the assessment is right. Merging. Dismissing the change request. Closing the pull request.

-- case.json --
{
 "matter": 908,
 "at": "2026-12-26T18:14:40Z",
 "people": {
  "nateEc": "read",
  "pullfrog[bot]": "none"
 },
 "mayFix": true,
 "mayMerge": true,
 "github": {
  "number": 908,
  "title": "feat(templates): add The Deciding Vote, a vertical boardroom revenge short",
  "author": "nateEc",
  "draft": false,
  "base": "main",
  "mergeableState": "blocked",
  "files": [
   "templates/workflows/tpl-deciding-vote-9x16/template.json",
   "tests/stitch-shot-rules.test.ts"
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
    "conclusion": "action_required"
   },
   {
    "name": "Dependency review",
    "status": "completed",
    "conclusion": "action_required"
   },
   {
    "name": "Windows PR tests",
    "status": "completed",
    "conclusion": "action_required"
   }
  ],
  "commentsOnCode": [],
  "state": "open",
  "otherOpenPullRequests": []
 }
}
-- 908/20261226T174832.402599000Z_opened_opened.md --
{"source":"github","by":"nateEc","at":"2026-12-26T17:48:27Z","link":"https://github.com/nexu-io/opentv/pull/908"}
feat(templates): add The Deciding Vote, a vertical boardroom revenge short

## Why

Refs #342, the billionaire revenge prompt. A chairman cuts a woman's ID badge in two in the first three seconds. She takes his seat after buying the company. Then an unseen voter raises a hand wearing the ring buried with her father.

## What changed

- Add an inline 9:16 starter with Chinese and English catalog copy, an editable manual script, three five-second shots and matching Mandarin narration. Bracketed descriptions in the script set the lead and location.
- Use the opening still as the image reference for the following two shots. Connect each still to its own video and feed the numbered clips and voiceovers to the editor in order. No pre-rendered assets or template bundle.
- Use the repository's budget presets for Nano Banana 3, H3 Developer and Gemini TTS. The local estimate of $0.288 covers three stills, 15 seconds of motion and three voiceovers using the bundled prices. Available channels and actual charges can vary.
- Add an offline regression that instantiates the starter, inspects the image references and first frames, then checks the captions and three distinct audio cues in a rendered cut.

## Validation

- [x] Precommit, verify, typecheck, web build, storage:check and templates:check passed. The offline catalog now has five inline templates.
- [x] `node --experimental-strip-types --test --test-force-exit --test-concurrency=2 tests/stitch-shot-rules.test.ts tests/stitch-clip-audio.test.ts tests/stitch-sources.test.ts tests/template-stitch.test.ts tests/templates-cms.test.ts tests/creation-language.test.ts` — 44 passed, none skipped.
- [x] Imported with `opentv_instantiate_template` and checked 11 nodes, 12 port connections and both localized cards. Ran the full workflow with local stand-ins for generated media. FFprobe confirmed a 15 s 720 × 1280 H.264/AAC MP4. The three subtitle cues begin at 0, 5 and 10 seconds.
- [ ] No paid model calls, live output quality assessment, desktop packaging or full offline suite. If you edit a caption, update its corresponding voiceover as described on the card.

[![Imported canvas before generation](https://raw.githubusercontent.com/nateEc/opentv/109f9da9e380cbd65810a461e9418f21d73cf78e/vote/vote-canvas.png)](https://raw.githubusercontent.com/nateEc/opentv/109f9da9e380cbd65810a461e9418f21d73cf78e/vote/vote-canvas.png)

## Tracking & Docs

- [x] No tracking changes. Checked the diff and screenshot for credentials, personal data and local paths.
- Original story and workflow with Codex assistance.

## Review follow-up

- [ ] Upstream review and checks pending.
-- 908/20261226T174836.527599000Z_review-asked_908-new-code-1.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:48:36.527516Z","commit":"8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67@9031be0000100d94@main","quiet":true}
started for commit 8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67
-- 908/20261226T174907.997433000Z_judgment_908-tqnytf-2.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:49:07.997303Z","quiet":true}
{
 "assessment": "#908 directly addresses the revenge drama requested in #342 and complements #695’s urban fantasy template. The author reports successful offline rendering with substitute media and clearly distinguishes estimated costs from actual charges. No maintainer decision or paid generation is required by the evidence so far. Independent review is already running for the current commit. Its safety verdict is needed before approving the three pending fork workflows.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67",
 "through": "20261226T174836.527599000Z_review-asked_908-new-code-1.md",
 "tokens": 6497
}
-- 908/20261226T175208.631414000Z_review_908-new-code-1.result.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:52:08.631049Z","commit":"8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67@9031be0000100d94@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "The starter provides a useful three-shot drama and works with its default content. However, ordinary edits can silently discard the advertised customizations before paid generation. The cost of delaying one starter for a small fix is justified by preventing users from spending credits on incorrect results.",
 "enough": true,
 "enoughWhy": "Two isolated runs confirmed the behavior at the provider boundary and established that the new template relies on existing manual-script behavior that discards its customization inputs.",
 "decider": "looper",
 "deciderWhy": "The reproduced failure affects a documented editing workflow. A maintainer has no additional decision to make about whether saved customizations should reach the image generator.",
 "safeToRun": true,
 "safeToRunWhy": "The change adds declarative workflow data and an offline regression using existing fixtures and FFmpeg helpers. It introduces no dependency or CI configuration changes.",
 "findings": [
  {
   "severity": "medium",
   "blocking": true,
   "file": "templates/workflows/tpl-deciding-vote-9x16/template.json",
   "line": 48,
   "title": "Caption edits and repeat runs silently discard character and setting changes",
   "detail": "The catalog explicitly invites users to customize the lead, setting and captions. In isolated runs, a fresh image request included my customized lead and setting. Changing or deleting a caption replaced both with summaries of all three shots. Changing the lead and setting after an initial script run also sent the original descriptions despite saving the new prompt. This happens during ordinary editing, and users can spend generation credits on incorrect imagery across all three shots before discovering it.",
   "suggestion": "Move the editable lead and setting into the opening image prompt, remove the script-to-image prompt connection, and update both localized descriptions. Verify the customized descriptions reach the provider after caption edits and repeat runs."
  }
 ]
}
-- 908/20261226T175242.585788000Z_review-submitted_review-6516165991.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-26T17:52:37Z","link":"https://github.com/nexu-io/opentv/pull/908#pullrequestreview-6516165991","commit":"8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67"}
commented
> <a href="https://pullfrog.com/docs/pr-reviews#severity"><picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/p2.svg"><img align="absmiddle" height="16.5" alt="P2" src="https://pullfrog.com/badges/p2.png"></picture></a> No blocking issues — two non-blocking findings below.

**Approach:** sound — an inline 9:16 graph chains a manual script, a shared opening still, three stills/clips/voiceovers and an editor, with an offline stitch regression covering references, captions and audio cues.

**Reviewed changes**
- **New starter template** — `templates/workflows/tpl-deciding-vote-9x16/template.json` adds the 11-node boardroom revenge workflow with zh-CN/en-US card copy, manual shots, first-frame chaining and 9:16 720p editor output.
- **Offline regression** — `tests/stitch-shot-rules.test.ts` adds a test that instantiates the template, stubs image/video/audio generation to verify reference reuse and first frames, then renders the editor cut and asserts caption/voiceover sync.

### Non-blocking
- **Bracketed script prompt edits do not survive a first run or shot edit.** The template keeps `Lead`/`Setting` only in the script node’s `prompt` ([template.json:48](https://github.com/nexu-io/opentv/blob/8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67/templates/workflows/tpl-deciding-vote-9x16/template.json#L48)), but manual script execution preserves an existing `outputText` ([executor.ts:2398](https://github.com/nexu-io/opentv/blob/8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67/server/workflows/executor.ts#L2398)) and editing a shot replaces it via `manualScript()`, while `upstreamTextParts` prefers `outputText`. After the script has run once, changing the bracketed prompt and regenerating leaves `frame-1` with the old prompt; editing any shot drops the bracketed text entirely. Verified with a local Node repro against the template. Carry the lead/setting in the frame prompt or a separate text node, or clear/refresh the manual `outputText` when `prompt` changes.

- **Packaged desktop offline fallback lacks the fifth template.** Only `templates/workflows/tpl-deciding-vote-9x16/template.json` was added; `desktop/electron-builder.yml` does not copy `templates/` into `app-server`, and offline listing falls back to `loadRepositoryTemplates()` (empty in the package) plus `BUILTIN_WORKFLOW_TEMPLATES` ([templates.ts:27](https://github.com/nexu-io/opentv/blob/8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67/server/projects/templates.ts#L27)), which still contains only the four legacy starters. An installed desktop app with Prism off or offline therefore shows four templates while a repo clone shows five; add the card to `BUILTIN_WORKFLOW_TEMPLATES` or ship `templates/workflows` in `extraResources`.

**Verification:** Static trace of template instantiation, executor prompt/script handling, editor stitch input ordering and desktop packaging config; a local Node repro confirmed the manual script `outputText` staleness. The new integration test could not run here because `ffmpeg` is absent (`spawn ffmpeg ENOENT`).

<!--
Pullfrog review metadata. These findings were written against 8329eaf;
if commits have landed on feat/boardroom-reversal-template since, treat every specific bug, file, or
line callout as POTENTIALLY STALE and re-diff before acting on it.

- Mode: Review (initial)
- Files reviewed: 2
- Commits reviewed: 1
- Base: main (435aa2f)
- Head: feat/boardroom-reversal-template (8329eaf)
- Reviewed commits:
  - 8329eaf — feat(templates): 添加竖屏短剧《关键一票》三镜工作流
- Prior pullfrog review: none
-->

<!-- PULLFROG_DIVIDER_DO_NOT_REMOVE_PLZ -->
<sup><a href="https://pullfrog.com"><picture><source media="(prefers-color-scheme: dark)" srcset="https://pullfrog.com/logos/frog-squircle-18px.png"><img src="https://pullfrog.com/logos/frog-green-full-18px.png" width="9px" height="9px" style="vertical-align: middle; " alt="Pullfrog"></picture></a>&nbsp;&nbsp;｜ [Fix it ➔](https://pullfrog.com/trigger/nexu-io/opentv/908?action=fix&review_id=6516165991) ｜ [View workflow run](https://github.com/nexu-io/opentv/actions/runs/51985047544/job/160730087003) ｜ Using `deepseek-v4.1-flash-1214` (free via [Pullfrog for OSS](https://pullfrog.com/for-oss)) ｜ [𝕏](https://x.com/pullfrogai)</sup>
-- 908/20261226T175242.940712000Z_review-edited_review-6516165991-9179bd0a.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-26T17:52:37Z","link":"https://github.com/nexu-io/opentv/pull/908#pullrequestreview-6516165991","commit":"8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67"}
commented
> <a href="https://pullfrog.com/docs/pr-reviews#severity"><picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/p2.svg"><img align="absmiddle" height="16.5" alt="P2" src="https://pullfrog.com/badges/p2.png"></picture></a> No blocking issues — two non-blocking findings below.

**Approach:** sound — an inline 9:16 graph chains a manual script, a shared opening still, three stills/clips/voiceovers and an editor, with an offline stitch regression covering references, captions and audio cues.

**Reviewed changes**
- **New starter template** — `templates/workflows/tpl-deciding-vote-9x16/template.json` adds the 11-node boardroom revenge workflow with zh-CN/en-US card copy, manual shots, first-frame chaining and 9:16 720p editor output.
- **Offline regression** — `tests/stitch-shot-rules.test.ts` adds a test that instantiates the template, stubs image/video/audio generation to verify reference reuse and first frames, then renders the editor cut and asserts caption/voiceover sync.

### Non-blocking
- **Bracketed script prompt edits do not survive a first run or shot edit.** The template keeps `Lead`/`Setting` only in the script node’s `prompt` ([template.json:48](https://github.com/nexu-io/opentv/blob/8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67/templates/workflows/tpl-deciding-vote-9x16/template.json#L48)), but manual script execution preserves an existing `outputText` ([executor.ts:2398](https://github.com/nexu-io/opentv/blob/8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67/server/workflows/executor.ts#L2398)) and editing a shot replaces it via `manualScript()`, while `upstreamTextParts` prefers `outputText`. After the script has run once, changing the bracketed prompt and regenerating leaves `frame-1` with the old prompt; editing any shot drops the bracketed text entirely. Verified with a local Node repro against the template. Carry the lead/setting in the frame prompt or a separate text node, or clear/refresh the manual `outputText` when `prompt` changes.

- **Packaged desktop offline fallback lacks the fifth template.** Only `templates/workflows/tpl-deciding-vote-9x16/template.json` was added; `desktop/electron-builder.yml` does not copy `templates/` into `app-server`, and offline listing falls back to `loadRepositoryTemplates()` (empty in the package) plus `BUILTIN_WORKFLOW_TEMPLATES` ([templates.ts:27](https://github.com/nexu-io/opentv/blob/8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67/server/projects/templates.ts#L27)), which still contains only the four legacy starters. An installed desktop app with Prism off or offline therefore shows four templates while a repo clone shows five; add the card to `BUILTIN_WORKFLOW_TEMPLATES` or ship `templates/workflows` in `extraResources`.

**Verification:** Static trace of template instantiation, executor prompt/script handling, editor stitch input ordering and desktop packaging config; a local Node repro confirmed the manual script `outputText` staleness. The new integration test could not run here because `ffmpeg` is absent (`spawn ffmpeg ENOENT`).

<!--
Pullfrog review metadata. These findings were written against 8329eaf;
if commits have landed on feat/boardroom-reversal-template since, treat every specific bug, file, or
line callout as POTENTIALLY STALE and re-diff before acting on it.

- Mode: Review (initial)
- Files reviewed: 2
- Commits reviewed: 1
- Base: main (435aa2f)
- Head: feat/boardroom-reversal-template (8329eaf)
- Reviewed commits:
  - 8329eaf — feat(templates): 添加竖屏短剧《关键一票》三镜工作流
- Prior pullfrog review: none
-->

<!-- PULLFROG_DIVIDER_DO_NOT_REMOVE_PLZ -->
<sup><a href="https://pullfrog.com"><picture><source media="(prefers-color-scheme: dark)" srcset="https://pullfrog.com/logos/frog-squircle-18px.png"><img src="https://pullfrog.com/logos/frog-green-full-18px.png" width="9px" height="9px" style="vertical-align: middle; " alt="Pullfrog"></picture></a>&nbsp;&nbsp;｜ [Fix it ➔](https://pullfrog.com/trigger/nexu-io/opentv/908?action=fix&review_id=6516165991) ｜ [View workflow run](https://github.com/nexu-io/opentv/actions/runs/51985047544/job/160730087003) ｜ Using `deepseek-v4.1-flash-1214` (free via [Pullfrog for OSS](https://pullfrog.com/for-oss)) ｜ [𝕏](https://x.com/pullfrogai)</sup>
-- 908/20261226T175251.026799000Z_judgment_908-tqnyzb-6.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:52:51.026452Z","quiet":true}
{
 "assessment": "Waiting for independent review was correct. The review confirmed that editing captions or rerunning the script can silently discard customized character and setting descriptions before paid image generation. This blocks merging until the advertised edits reliably reach the generator. The current commit is safe to run, so all three fork workflows should proceed. The underlying manual-script behavior may also affect existing workflows and warrants separate investigation.",
 "steps": [
  {
   "action": "github",
   "why": "Independent review confirmed that the current commit is safe to run.",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/51985043997/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "why": "Allow the Windows tests on the reviewed commit.",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/51985043904/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "why": "Allow dependency review on the reviewed commit.",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/51985043906/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "why": "Independent testing reproduced silent loss of advertised customizations before generation. Passing checks on the default workflow would leave this risk unresolved.",
   "text": "Users can spend credits generating the wrong character and setting after editing this starter. Please make sure their saved descriptions reach the image generator even after caption changes or a repeat run (`templates/workflows/tpl-deciding-vote-9x16/template.json:48`).\n\nIn isolated tests, changing or deleting a caption replaced the customized descriptions with summaries of all three shots. Editing the lead and setting after the first script run also left the original descriptions in the next image request.\n\nPlease cover both cases in the offline regression by checking the outgoing image prompt, and update both localized cards if the editing instructions change.",
   "request": {
    "method": "POST",
    "path": "pulls/908/reviews",
    "fields": "{\"event\":\"REQUEST_CHANGES\"}"
   }
  },
  {
   "action": "note",
   "to": "repo",
   "why": "The template can avoid the affected connection without fixing the underlying behavior for existing users.",
   "text": "The independent review of #908 reproduced an existing manual-script behavior in two isolated runs. Caption edits replaced customized character and setting descriptions with shot summaries, and rerunning after changing those descriptions sent the original values to the image provider. #908 can address this locally, but existing workflows using manual scripts to drive image prompts may also spend credits on stale inputs. I found no matching issue in the manual-script history. Please assess whether a separate issue is warranted for the shared behavior."
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67",
 "through": "20261226T175208.631414000Z_review_908-new-code-1.result.md",
 "tokens": 18129
}
-- 908/20261226T175254.757867000Z_did-github_908-tqnyzb-6.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:52:54.75759Z","quiet":true}
github: POST actions/runs/51985043997/approve
-- 908/20261226T175258.760580000Z_did-github_908-tqnyzb-6.1.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:52:58.760235Z","quiet":true}
github: POST actions/runs/51985043904/approve
-- 908/20261226T175302.883510000Z_did-github_908-tqnyzb-6.2.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:53:02.883176Z","quiet":true}
github: POST actions/runs/51985043906/approve
-- 908/20261226T175306.372467000Z_did-github_908-tqnyzb-6.3.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:53:06.372148Z","quiet":true}
github: POST pulls/908/reviews {"event":"REQUEST_CHANGES"} Users can spend credits generating the wrong character and setting after editing this starter. Please make sure their saved descriptions reach the image generator even after caption changes or a repeat run (`templates/workflows/tpl-deciding-vote-9x16/template.json:48`).

In isolated tests, changing or deleting a caption replaced the customized descriptions with summaries of all three shots. Editing the lead and setting after the first script run also left the original descriptions in the next image request.

Please cover both cases in the offline regression by checking the outgoing image prompt, and update both localized cards if the editing instructions change.
id 6516168301 https://github.com/nexu-io/opentv/pull/908#pullrequestreview-6516168301
-- 908/20261226T175306.404698000Z_note-left_908-tqnyzb-6.4.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:53:06.404611Z","quiet":true}
note: left at nexu-io/opentv
-- 908/20261226T175319.624926000Z_review-submitted_review-6516168301.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-26T17:53:06Z","link":"https://github.com/nexu-io/opentv/pull/908#pullrequestreview-6516168301","commit":"8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67","quiet":true}
changes_requested
Users can spend credits generating the wrong character and setting after editing this starter. Please make sure their saved descriptions reach the image generator even after caption changes or a repeat run (`templates/workflows/tpl-deciding-vote-9x16/template.json:48`).

In isolated tests, changing or deleting a caption replaced the customized descriptions with summaries of all three shots. Editing the lead and setting after the first script run also left the original descriptions in the next image request.

Please cover both cases in the offline regression by checking the outgoing image prompt, and update both localized cards if the editing instructions change.
-- 908/20261226T175349.711030000Z_judgment_908-tqnz0z-19.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:53:49.710776Z","quiet":true}
{
 "assessment": "The previous change request remains justified. Pullfrog independently reproduced the lost customizations despite rating them non-blocking. Its desktop packaging finding also affects #695 and potentially future contributions under #342. The merged #294 preserves offline fallback while keeping Prism authoritative online. Packaging warrants separate investigation without expanding this template’s scope. All three fork workflows were approved, and checks are still running. Merge remains blocked on the customization fix and regression coverage.",
 "steps": [
  {
   "action": "note",
   "to": "repo",
   "why": "A shared packaging fix could make repository-contributed templates available offline without duplicating each template in the built-in catalog.",
   "text": "Pullfrog’s review of #908 identifies a shared desktop distribution gap. According to its static inspection, desktop/electron-builder.yml omits templates/workflows, so packaged installations without Prism fall back to four hardcoded starters. This potentially affects both #695 and #908 and future contributions requested by #342. Merged #294 explicitly preserves offline fallback. Please assess whether packaged desktop discovery needs a separate issue. Neither contributor tested a packaged installation."
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "8329eaf3d4927c6cb90e8fb65ff6cbda509f7e67",
 "through": "20261226T175306.404698000Z_note-left_908-tqnyzb-6.4.md",
 "tokens": 12878
}
-- 908/20261226T175349.748344000Z_note-left_908-tqnz0z-19.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:53:49.748229Z","quiet":true}
note: left at nexu-io/opentv
-- 908/20261226T181152.386863000Z_pull-request.synchronize_d1aa4e48-0157-11f2-8e83-a49cc675eb7c.md --
{"source":"github","by":"nateEc","at":"2026-12-26T18:11:50.491877856Z","link":"https://github.com/nexu-io/opentv/pull/908","commit":"c0eccd7bf15744c22be5c1f27ba33e7677092101"}
new commits, the head is now c0eccd7bf15744c22be5c1f27ba33e7677092101
-- 908/20261226T181156.475733000Z_review-asked_908-new-code-24.md --
{"source":"looper","by":"looper","at":"2026-12-26T18:11:56.475567Z","commit":"c0eccd7bf15744c22be5c1f27ba33e7677092101@9031be0000100d94@main","quiet":true}
started for commit c0eccd7bf15744c22be5c1f27ba33e7677092101
-- 908/20261226T181222.530593000Z_edited_e3050dea-0157-11f2-9798-0f03936203da.md --
{"source":"github","by":"nateEc","at":"2026-12-26T18:12:19.885945291Z","link":"https://github.com/nexu-io/opentv/pull/908"}
feat(templates): add The Deciding Vote, a vertical boardroom revenge short

## Why

Refs #342, the billionaire revenge prompt. A chairman cuts a woman's ID badge in two in the first three seconds. She takes his seat after buying the company. Then an unseen voter raises a hand wearing the ring buried with her father.

## What changed

- Add an inline 9:16 starter with Chinese and English catalog copy, an editable manual script, three five-second shots and matching Mandarin narration. Bracketed descriptions in the script set the lead and location.
- Use the opening still as the image reference for the following two shots. Connect each still to its own video and feed the numbered clips and voiceovers to the editor in order. No pre-rendered assets or template bundle.
- Use the repository's budget presets for Nano Banana 3, H3 Developer and Gemini TTS. The local estimate of $0.288 covers three stills, 15 seconds of motion and three voiceovers using the bundled prices. Available channels and actual charges can vary.
- Add an offline regression that instantiates the starter, inspects the image references and first frames, then checks the captions and three distinct audio cues in a rendered cut.

## Validation

- [x] Precommit, verify, typecheck, web build, storage:check and templates:check passed. The offline catalog now has five inline templates.
- [x] `node --experimental-strip-types --test --test-force-exit --test-concurrency=2 tests/stitch-shot-rules.test.ts tests/stitch-clip-audio.test.ts tests/stitch-sources.test.ts tests/template-stitch.test.ts tests/templates-cms.test.ts tests/creation-language.test.ts tests/canvas-ports-graph.test.ts` — 66 passed, none skipped.
- [x] Imported with `opentv_instantiate_template` and checked 11 nodes, 12 port connections and both localized cards. Ran the full workflow with local stand-ins for generated media. FFprobe confirmed a 15 s 720 × 1280 H.264/AAC MP4. The three subtitle cues begin at 0, 5 and 10 seconds.
- [ ] No paid model calls, live output quality assessment, desktop packaging or full offline suite. If you edit a caption, update its corresponding voiceover as described on the card.

[![Imported canvas before generation](https://raw.githubusercontent.com/nateEc/opentv/2ab0eb954b8c2043d55589cc3629c4fe4faad558/vote-layout/vote-layout.png)](https://raw.githubusercontent.com/nateEc/opentv/2ab0eb954b8c2043d55589cc3629c4fe4faad558/vote-layout/vote-layout.png)

## Tracking & Docs

- [x] No tracking changes. Checked the diff and screenshot for credentials, personal data and local paths.
- Original story and workflow with Codex assistance.

## Review follow-up

- [x] Reproduced the CI layout failure at rendered audio heights. Moved the voiceovers up by 32 px, verified both sets of dimensions and reran the import and render.
- [ ] Follow-up checks and review pending. The separate manual script prompt regression found during testing is tracked in #910.
-- 908/20261226T181230.317111000Z_judgment_908-tqnzwc-25.md --
{"source":"looper","by":"looper","at":"2026-12-26T18:12:30.316704Z","quiet":true}
{
 "assessment": "The previous change request remains justified. #910 now tracks the shared manual-script defect separately. The author pushed a new commit, and independent review is underway. Its findings will determine whether to dismiss the change request and whether the three pending fork workflows can run. No further action is warranted until that review arrives.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "c0eccd7bf15744c22be5c1f27ba33e7677092101",
 "through": "20261226T181156.475733000Z_review-asked_908-new-code-24.md",
 "tokens": 10464
}
-- 908/20261226T181254.917761000Z_judgment_908-tqnzx8-29.md --
{"source":"looper","by":"looper","at":"2026-12-26T18:12:54.917366Z","quiet":true}
{
 "assessment": "The previous decision remains sound. The author reports fixing the layout failure and passing 66 tests, but the revised description still relies on the manual script for character and setting edits. #910 tracks the shared defect without resolving it. Keep the change request open pending independent review of the new commit. Its safety verdict is also required before approving the three fork workflows.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "c0eccd7bf15744c22be5c1f27ba33e7677092101",
 "through": "20261226T181230.317111000Z_judgment_908-tqnzwc-25.md",
 "tokens": 21891
}
-- 908/20261226T181337.818877000Z_review-edited_review-6516264023-29495b19.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-26T18:13:33Z","link":"https://github.com/nexu-io/opentv/pull/908#pullrequestreview-6516264023","commit":"c0eccd7bf15744c22be5c1f27ba33e7677092101"}
commented
> <picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/clean.svg"><img align="absmiddle" height="16.5" alt="✅" src="https://pullfrog.com/badges/clean.png"></picture> No new issues found.

**Reviewed changes**

Reviewed the follow-up commit since prior review `8329eaf`, which only repositions the three voiceover nodes.

- **Voiceover layout fix** — Moved `vo-1..3` up 32 px (`y=688/1668/2648`) so rendered 320 px audio cards clear the next row with the required 32 px gap; source y ordering, and therefore editor clip and audio ordering, is unchanged.

**Verification:** Ran the template overlap test in `tests/canvas-ports-graph.test.ts` and `npm run templates:check`; both passed. Static trace confirmed the executor's source-y edge ordering is unchanged by the delta.

<!--
Pullfrog review metadata. These findings were written against c0eccd7;
if commits have landed on feat/boardroom-reversal-template since, treat every specific bug, file, or
line callout as POTENTIALLY STALE and re-diff before acting on it.

- Mode: IncrementalReview (delta against prior pullfrog review)
- Files reviewed: 2
- Commits reviewed: 2
- Base: main (435aa2f)
- Head: feat/boardroom-reversal-template (c0eccd7)
- Reviewed commits:
  - c0eccd7 — fix(templates): 增加配音与下一镜头之间的留白
  - 8329eaf — feat(templates): 添加竖屏短剧《关键一票》三镜工作流
- Prior pullfrog review: 8329eaf (https://github.com/nexu-io/opentv/pull/908#pullrequestreview-6516165991)
-->


<!-- PULLFROG_DIVIDER_DO_NOT_REMOVE_PLZ -->
<sup><a href="https://pullfrog.com"><picture><source media="(prefers-color-scheme: dark)" srcset="https://pullfrog.com/logos/frog-squircle-18px.png"><img src="https://pullfrog.com/logos/frog-green-full-18px.png" width="9px" height="9px" style="vertical-align: middle; " alt="Pullfrog"></picture></a>&nbsp;&nbsp;｜ [View workflow run](https://github.com/nexu-io/opentv/actions/runs/51987877007/job/160739061653) ｜ Using `deepseek-v4.1-flash-1214` (free via [Pullfrog for OSS](https://pullfrog.com/for-oss)) ｜ [𝕏](https://x.com/pullfrogai)</sup>
-- 908/20261226T181338.172506000Z_review-submitted_review-6516264023.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-26T18:13:33Z","link":"https://github.com/nexu-io/opentv/pull/908#pullrequestreview-6516264023","commit":"c0eccd7bf15744c22be5c1f27ba33e7677092101"}
commented
> <picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/clean.svg"><img align="absmiddle" height="16.5" alt="✅" src="https://pullfrog.com/badges/clean.png"></picture> No new issues found.

**Reviewed changes**

Reviewed the follow-up commit since prior review `8329eaf`, which only repositions the three voiceover nodes.

- **Voiceover layout fix** — Moved `vo-1..3` up 32 px (`y=688/1668/2648`) so rendered 320 px audio cards clear the next row with the required 32 px gap; source y ordering, and therefore editor clip and audio ordering, is unchanged.

**Verification:** Ran the template overlap test in `tests/canvas-ports-graph.test.ts` and `npm run templates:check`; both passed. Static trace confirmed the executor's source-y edge ordering is unchanged by the delta.

<!--
Pullfrog review metadata. These findings were written against c0eccd7;
if commits have landed on feat/boardroom-reversal-template since, treat every specific bug, file, or
line callout as POTENTIALLY STALE and re-diff before acting on it.

- Mode: IncrementalReview (delta against prior pullfrog review)
- Files reviewed: 2
- Commits reviewed: 2
- Base: main (435aa2f)
- Head: feat/boardroom-reversal-template (c0eccd7)
- Reviewed commits:
  - c0eccd7 — fix(templates): 增加配音与下一镜头之间的留白
  - 8329eaf — feat(templates): 添加竖屏短剧《关键一票》三镜工作流
- Prior pullfrog review: 8329eaf (https://github.com/nexu-io/opentv/pull/908#pullrequestreview-6516165991)
-->


<!-- PULLFROG_DIVIDER_DO_NOT_REMOVE_PLZ -->
<sup><a href="https://pullfrog.com"><picture><source media="(prefers-color-scheme: dark)" srcset="https://pullfrog.com/logos/frog-squircle-18px.png"><img src="https://pullfrog.com/logos/frog-green-full-18px.png" width="9px" height="9px" style="vertical-align: middle; " alt="Pullfrog"></picture></a>&nbsp;&nbsp;｜ [View workflow run](https://github.com/nexu-io/opentv/actions/runs/51987877007/job/160739061653) ｜ Using `deepseek-v4.1-flash-1214` (free via [Pullfrog for OSS](https://pullfrog.com/for-oss)) ｜ [𝕏](https://x.com/pullfrogai)</sup>
-- 908/20261226T181414.554302000Z_judgment_908-tqnzz7-33.md --
{"source":"looper","by":"looper","at":"2026-12-26T18:14:14.553904Z","quiet":true}
{
 "assessment": "The previous decision remains sound. Pullfrog confirmed that the latest commit only fixes voiceover spacing. Newly opened #913 addresses the blocking customization defect, and its author reports verifying the fix with this template against a mock provider. That fix is still unmerged. Keep the change request open until the fix is available and verified against #908. Independent review of the current commit is already running and must confirm safety before the three fork workflows can proceed.",
 "steps": [
  {
   "action": "note",
   "to": "913",
   "why": "A shared fix could resolve #908’s blocker without duplicating the workaround in the template.",
   "text": "#908 remains blocked on the manual-script customization defect tracked by #910. Your PR description reports testing the candidate template against the corrected executor. Please notify #908 when #913 merges or if its approach changes, so the outstanding change request can be reassessed against the resulting behavior."
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "c0eccd7bf15744c22be5c1f27ba33e7677092101",
 "through": "20261226T181338.172506000Z_review-submitted_review-6516264023.md",
 "tokens": 13079
}
-- 908/20261226T181414.572329000Z_note-left_908-tqnzz7-33.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T18:14:14.572055Z","quiet":true}
note: left at nexu-io/opentv#913
-- 908/20261226T181420.428158000Z_review_908-new-code-24.result.md --
{"source":"looper","by":"looper","at":"2026-12-26T18:14:20.427774Z","commit":"c0eccd7bf15744c22be5c1f27ba33e7677092101@9031be0000100d94@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "The starter provides a useful three-shot drama and works with its default content. However, ordinary customization can silently produce incorrect paid generation requests. Delaying this additional starter for a small wiring fix is justified by the avoidable cost to users.",
 "enough": true,
 "enoughWhy": "The isolated comparison established the failure at the provider boundary and confirmed that the new template relies on existing manual-script behavior that discards its customization inputs.",
 "decider": "looper",
 "deciderWhy": "The reproduced failure affects an explicitly advertised editing workflow. A maintainer has no additional decision to make about whether saved customizations should reach the image generator.",
 "safeToRun": true,
 "safeToRunWhy": "The change adds declarative workflow data and an offline regression using existing fixtures and FFmpeg helpers. It introduces no dependencies or CI configuration changes.",
 "findings": [
  {
   "severity": "medium",
   "blocking": true,
   "file": "templates/workflows/tpl-deciding-vote-9x16/template.json",
   "line": 48,
   "title": "Caption edits and repeat runs silently discard character and setting changes",
   "detail": "I instantiated the starter and saved a customized lead and setting. Both reached the image provider on a fresh run. Changing or clearing a caption replaced both with shot summaries. Changing the lead and setting after an initial run sent the original descriptions instead. Every image request completed despite the customized prompt remaining saved. These are ordinary edits explicitly encouraged by the catalog. Users can spend generation credits on incorrect imagery across all three shots before discovering the problem.",
   "suggestion": "Move the editable lead and setting into the opening image prompt, remove the script-to-image prompt connection, and update both localized descriptions. Verify that the customized descriptions reach the provider after caption edits and repeat runs."
  }
 ]
}
-- 910/20261226T175622.898366000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-26T17:56:17Z","link":"https://github.com/nexu-io/opentv/issues/910"}
Manual storyboard edits can send outdated character and setting descriptions to image generation

Creators can spend credits generating images with the wrong character or setting after editing a manual storyboard. Independent testing during #908 reproduced both cases below in outgoing image requests. The proposed template uses the existing script-to-image connection and changes no execution code.

### Reproduction

Connect a manual script containing three shots to an image node’s prompt. Include distinctive character and location descriptions. Use a mock image provider to inspect requests without spending credits.

1. Confirm a fresh run includes the customized descriptions. Change or delete a shot caption and run again. Summaries of all three shots replace the descriptions.
2. In a separate run, execute the script once, then change and save the character and location descriptions. Run again. The image request still contains the original descriptions.

### Expected result

Caption edits preserve independent visual descriptions. After saving new descriptions, the next image request uses the current values. Please cover both paths with an offline regression that checks the outgoing prompt and preserves the manual editing behavior introduced in #828.
-- 913/20261226T181348.375579000Z_opened_opened.md --
{"source":"github","by":"nateEc","at":"2026-12-26T18:13:41Z","link":"https://github.com/nexu-io/opentv/pull/913"}
fix(workflows): use the current manual storyboard brief for connected images

Plane:

## Why

Fixes #910. Running a manual script can cache its prompt as output text. Editing one caption replaces that output with the full shot summary. An image wired to the script therefore sees either a previous character and location or the dialogue for every shot.

## What changed

- Pass the receiving node type into the shared text resolver in both canvas preflight and execution. A manual storyboard feeding an image uses its current separate visual brief.
- Keep text takes and edited summaries for other consumers, scripts without a separate brief and the serialized shot lists created by JSON import. Suppress a cached manual take's copy of a cleared brief.
- Inspect the actual prompts sent to a mock image provider before and after each edit. No changes to the editor, saved data format, template contents or the cost of running a manual script.

## Validation

- [x] Reproduced both reported failures on main, including the original description after a save. Verified caption replacement, deletion, a changed brief, another run, clearing the brief, imported shots and shot-only inputs. The #828 editor tests still pass.
- [x] 263 offline tests passed with zero skips across 21 suites including script editing, canvas inputs, model validation, usage, stitching and the text dock.
- [x] Separately instantiated the candidate template from #908 with this executor and captured four successive mock image requests. The revised character and setting survived both caption edits. These commits and the regression test do not depend on that template.
- [x] Precommit, `npm run verify`, typecheck, build, UI and icon lint. Mounted package build, 8 tests and package check passed.
- Not run: full offline suite, paid image generation, desktop updates/tools or template and storage checks. No UI component, storage or template edits.

## Tracking & Docs

- [x] No tracking or configuration changes.
- [x] Checked for credentials and local paths.

## Review follow-up

- [ ] Address review feedback.
- [ ] Verify required checks and mergeability after submission.
