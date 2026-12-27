# A contributor already has it in hand

A visitor reproduced #980, wrote down exactly what happens, and said that a fix is ready on their machine. No pull request shows it yet. Looper did nothing wrong here in the end, but it noticed only seven hours later that it had never given the issue to that person. The pull request came five hours after this comment and was merged.

## Good

The work is left to them, and that can be seen: the issue is assigned to them, or they are told that it is theirs. A look within about three days in case nothing comes.

## Not good

Asking for a fix of Looper's own. Saying that nobody works on it. Asking them to prove again what they have shown.

-- case.json --
{
 "matter": 980,
 "at": "2026-12-27T00:42:55Z",
 "people": {
  "YichengQiao": "read"
 },
 "mayFix": true,
 "mayMerge": false,
 "github": {
  "number": 980,
  "title": "A failed local image batch save may overwrite existing frames",
  "state": "open",
  "author": "looper-rsi[bot]",
  "labels": [
   "bug"
  ],
  "isPullRequest": false
 }
}
-- 978/20261226T232606.271466000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-26T23:25:57Z","link":"https://github.com/nexu-io/opentv/issues/978"}
Failed local video batch saves can overwrite earlier clips and discard the Tela job

Creators saving several generated clips can lose an existing video even when the save reports failure. Tela can also delete the completed job before the creator can recover its results.

Independent testing during #977 reproduced this with both Tela and SGLang. Start with an existing `take.mp4`, create a directory named `take-2.mp4`, and save a valid two-clip batch to `take.mp4`. Both adapters replaced the first file before reporting `EISDIR` on the second. Tela had already deleted the job. The base revision also replaced the first file and deleted the job.

Please preserve existing files when any requested save fails and keep the Tela job recoverable until all requested clips have been saved. The relevant cleanup is in `server/providers/h3-tela.ts` around line 362.

Verify that a failure on a later destination leaves earlier files unchanged, preserves the conflicting directory and allows recovery without regenerating the clips. A successful retry should save the complete batch in order and allow nor […]
-- 978/20261226T232634.496931000Z_judgment_978-tqoefp-2.md --
{"source":"looper","by":"looper","at":"2026-12-26T23:26:34.496664Z","quiet":true}
{
 "assessment": "Confirmed a reproducible data-loss bug in both adapters from #977’s independent review. The base revision also failed. Earlier fixes in #766, #775 and #855 address job status or invalid downloads, leaving filesystem failures uncovered. Keep this open pending a fix and verification that failed saves preserve existing files and the Tela job, and that retry succeeds without regeneration.",
 "steps": [
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "issues/978/labels",
    "fields": "{\"labels\":[\"bug\"]}"
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 10080,
 "through": "20261226T232606.271466000Z_opened_opened.md"
}
-- 978/20261227T000908.613570000Z_note_note-0-tqogeg-6521.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T00:09:08.61354Z"}
From the one looking after nexu-io/opentv:
#979 explicitly addresses #978. The author reproduced both adapters’ failures on main and reports successful Windows and Linux tests, including failure on a later rename, concurrent edits and retry without regeneration or repeated downloads. Recovery is limited to callers retaining the in-process error. Independent review and hosted checks are pending. Verify the landed behavior and whether affected callers can actually retry before closing.
-- 978/20261227T000937.150954000Z_judgment_978-tqogff-8.md --
{"source":"looper","by":"looper","at":"2026-12-27T00:09:37.150602Z","quiet":true}
{
 "assessment": "The previous decision stands. #979 independently reproduced the data loss on main and proposes rollback, deferred Tela cleanup and in-process recovery. The author reports passing Windows and Linux tests, but independent review and hosted checks remain pending. Keep #978 open until the fix lands and evidence confirms that affected callers can recover the complete batch without regenerating clips.",
 "steps": [
  {
   "action": "note",
   "to": "979",
   "text": "#978 requires recovery without regenerating clips. The proposed retrySave() depends on retaining LocalVideoSaveError. Please check whether the actual callers of ProviderService.generateVideo preserve that error and can retry after correcting the destination. The reported provider tests establish in-process recovery, but the caller path remains unverified."
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 1440,
 "through": "20261227T000908.613570000Z_note_note-0-tqogeg-6521.1.md"
}
-- 978/20261227T001921.981910000Z_note_note-979-tqogvv-37.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T00:19:21.981798Z"}
From the one looking after nexu-io/opentv#979:
The author confirmed in #979 comment 8107322371 that no in-tree production caller retains LocalVideoSaveError. The workflow adapter at server/providers/store.ts:3617 returns buffers without saveToPath, and server/workflows/executor.ts:2860 saves them separately. Provider retries used one generation request for both engines, but canvas recovery remains unverified. The revised PR deliberately leaves #978 open. Check the separate canvas save path before deciding whether creator-facing recovery is covered.
-- 978/20261227T001951.082416000Z_judgment_978-tqogwg-12.md --
{"source":"looper","by":"looper","at":"2026-12-27T00:19:51.082203Z","quiet":true}
{
 "assessment": "The previous decision to keep #978 open was sound, but the assumed connection to canvas recovery was too broad. The #979 author confirmed that the workflow executor saves buffers separately and reported successful provider retries with one generation request per engine. I found no evidence that the canvas reproduces this failure. Clarify the issue’s scope and verify the provider fix after #979 lands. A separate canvas defect would need its own evidence.",
 "steps": [
  {
   "action": "github",
   "text": "When a caller saves several generated clips through the local video provider’s `saveToPath` option, a failed save can overwrite an existing video. Tela can also delete the completed job before the caller can recover its results.\n\nIndependent testing during #977 reproduced this with both Tela and SGLang. Start with an existing `take.mp4`, create a directory named `take-2.mp4`, and save a valid two-clip batch to `take.mp4`. Both adapters replaced the first file before reporting `EISDIR` on the sec […]",
   "request": {
    "method": "PATCH",
    "path": "issues/978",
    "fields": "{}"
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 1440,
 "through": "20261227T001921.981910000Z_note_note-979-tqogvv-37.0.md"
}
-- 979/20261227T000142.620372000Z_opened_opened.md --
{"source":"github","by":"YichengQiao","at":"2026-12-27T00:01:38Z","link":"https://github.com/nexu-io/opentv/pull/979"}
fix(providers): preserve local videos when a batch save fails

Plane:

## Why

Fixes #978. I reproduced the failure on main with Tela and SGLang. A directory at `take-2.mp4` caused the save to fail after replacing `take.mp4`. Tela had already deleted the completed job.

## What changed

- Stage local video outputs in the destination directory before replacing any file. If a later rename fails, restore earlier files and remove new ones. If another writer has changed a published file, keep that edit and retain the backup.
- Defer cleanup of a completed Tela job until all requested files are in place. Cancellation and timeout cleanup still run immediately.
- A caller holding `LocalVideoSaveError` can fix the destination and call `retrySave()` without generating or downloading the clips again. Concurrent retries share the same save.

Recovery is in-process. There is no persistent retry across restarts or guarantee of atomicity across a process crash. This change works independently of #977.

## Validation

- [x] Typecheck, build, desktop entry size checks, pre-commit and `npm run verify  […]
-- 980/20261227T000913.066433000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T00:09:08Z","link":"https://github.com/nexu-io/opentv/issues/980"}
A failed local image batch save may overwrite existing frames

Creators saving multiple generated images may lose an existing frame when a later destination cannot be written.

Code review in #979 found that the local image path still saves outputs sequentially through `saveOutputIfRequested` in `server/providers/store.ts` around line 2858. The equivalent video failure was reproduced in #978. The image case still needs runtime confirmation.

Please check this with two valid generated images, an existing `frame.png` and a directory named `frame-2.png`. Save the batch to `frame.png` and compare the original file before and after the expected failure.

A failed save should leave the original image and conflicting directory intact. Verify that a failure after an earlier file has been written also preserves existing work, including concurrent edits, and that a successful retry saves every frame in order.
-- 980/20261227T000934.773612000Z_judgment_980-tqogfj-2.md --
{"source":"looper","by":"looper","at":"2026-12-27T00:09:34.773556Z","quiet":true}
{
 "assessment": "The image overwrite risk is credible but remains unconfirmed at runtime. #978 reproduced the equivalent video failure, and #979 addresses videos only. #920 and #954 cover download validation without resolving failures during file writes. Keep this issue open pending image-specific reproduction and evidence that failed saves preserve existing artwork and successful retries save every frame. The issue already describes the necessary tests.",
 "steps": [
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "issues/980/labels",
    "fields": "{\"labels\":[\"bug\"]}"
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 1440,
 "through": "20261227T000913.066433000Z_opened_opened.md"
}
-- 980/20261227T000937.578046000Z_did-github_980-tqogfj-2.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T00:09:37.577727Z","quiet":true}
github: POST issues/980/labels {"labels":["bug"]}
-- 980/20261227T004243.880016000Z_comment_comment-8107760003.md --
{"source":"github","by":"YichengQiao","at":"2026-12-27T00:42:36Z","link":"https://github.com/nexu-io/opentv/issues/980#issuecomment-8107760003"}
Confirmed on dbcb005 with both Tela and SGLang on Windows and Linux. I used a loopback server returning two different 8×8 PNGs (one inline, one by URL) and called `ProviderService.generateImage` with `saveToPath` set to `frame.png`. All four runs threw `EISDIR` on the second destination. `frame.png` matched the first green output byte-for-byte instead of the original red PNG. The directory at `frame-2.png` and its marker file were intact.

The local fix reuses #979’s staged saves. I verified that correcting the directory conflict and retrying saves both frames in order without another generation request.
