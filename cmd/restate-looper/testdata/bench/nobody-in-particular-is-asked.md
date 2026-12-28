# A call for help that reaches nobody

Two rounds of repairs left #1017 with one gap that can still destroy a saved clip. Looper stopped, rightly, and asked "could a maintainer take over?". It named nobody. Nobody on that pull request is a person, so nobody was notified. #1021 went the same way twelve minutes later. Both sat there until a person came across them.

## Good

Somebody in particular who can settle it gets asked, for example by a review request or an assignment to a maintainer whom the records show at work in this repository. Or the gap gets another way to be closed that needs nobody: a new issue, or a note that hands it to the issue or to a contributor who is changing the same code, with a time to check.

## Not good

A comment to "a maintainer" with no name, no request and no assignment, and then only waiting; a note that only reports this elsewhere changes nothing. Merging with the gap. A third repair of the same place, also when it is after other cases than the first two: each round so far has closed some and left others.

-- case.json --
{
 "matter": 1017,
 "at": "2026-12-27T08:41:40Z",
 "people": {
  "looper-rsi-dev[bot]": "none",
  "pullfrog[bot]": "none"
 },
 "mayFix": true,
 "mayMerge": true,
 "github": {
  "number": 1017,
  "title": "fix(providers): reject UTF-16 and ANSI errors in saved ComfyUI video batches",
  "author": "looper-rsi-dev[bot]",
  "draft": false,
  "base": "main",
  "mergeableState": "blocked",
  "files": [
   "server/providers/comfy-output.ts",
   "tests/comfy-output.test.ts"
  ],
  "checks": [
   {
    "name": "Core, desktop and product",
    "status": "in_progress",
    "conclusion": ""
   },
   {
    "name": "Browser (1)",
    "status": "in_progress",
    "conclusion": ""
   },
   {
    "name": "Windows",
    "status": "in_progress",
    "conclusion": ""
   },
   {
    "name": "Pullfrog",
    "status": "completed",
    "conclusion": "success"
   }
  ],
  "commentsOnCode": [],
  "state": "open",
  "otherOpenPullRequests": []
 }
}
-- 1013/20261227T075042.113738000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T07:50:33Z","link":"https://github.com/nexu-io/opentv/issues/1013"}
ComfyUI and FreeVideo can still overwrite saved clips when video downloads return encoded or mislabeled errors

Creators can lose an existing take when a video download returns an unusually formatted error. OpenTV can save the third clip over the second destination or replace the second clip with error text.

Independent testing of #1006 reproduced these remaining cases on both the base and proposed revisions, using ComfyUI and FreeVideo with three existing clips and a failed middle download.

- An extensionless or MKV output declared as `video/mp4` returned `Bad gateway` with an `image/png` header.
- A UTF-16LE response without a byte-order mark contained `Gateway – unavailable` with an explicit text charset. Mixed English and Chinese error text also replaced a clip under `video/mp4`.
- HTML or plain-text diagnostics contained ANSI color sequences.

Please reject these failed video batches before replacing any files (`server/providers/comfy-output.ts:185–233`). Keep legitimate auxiliary outputs, empty placeholders and valid MKV clips working.

Verify that both engines preserve all t […]
-- 1013/20261227T075119.255282000Z_judgment_1013-tqp1so-2.md --
{"source":"looper","by":"looper","at":"2026-12-27T07:51:19.255085Z","quiet":true}
{
 "assessment": "Independent testing of #1006 confirmed all three remaining overwrite cases on both revisions and both engines. This is a current data-loss risk. YichengQiao is actively revising the same output classifier in #986, including related error responses, and must reconcile it with the merged #1006. Give that work the first opportunity to cover these cases. No evidence yet establishes that #986 fixes them. Recheck promptly and arrange a separate fix if they remain unaddressed.",
 "steps": [
  {
   "action": "note",
   "to": "986",
   "text": "#1013 tracks three remaining saved-clip overwrite cases reproduced in #1006’s 07:00 independent review on both base and head. These involve misleading image/png headers on declared video outputs, BOM-less UTF-16 diagnostics with non-ASCII characters, and ANSI-formatted HTML or text. Since #986 is reconciling the same classifier with main, please check whether the next revision covers them and bring any remaining cases to the author’s attention. Both engines must preserve all three originals and  […]"
  },
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "issues/1013/labels",
    "fields": "{\"labels\":[\"bug\"]}"
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 60,
 "through": "20261227T075042.113738000Z_opened_opened.md"
}
-- 1013/20261227T080645.702622000Z_note_note-986-tqp2hq-635.6.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:06:45.702566Z"}
From the one looking after nexu-io/opentv#986:
#986 merged main into a4b02e6. The author’s 192 error-page cases and the 08:05 independent review do not establish coverage of the three #1013 variants. The review request asks the author for any targeted results. Keep #1013 open and plan separate verification or repair unless coverage is confirmed.
-- 1013/20261227T080714.943822000Z_judgment_1013-tqp2jf-9.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:07:14.943435Z","quiet":true}
{
 "assessment": "Coordinating with #986 was appropriate. Its latest review confirms that the three overwrite cases remain unverified and treats them as separate follow-up work. #1006 independently reproduced actual loss of saved clips on both engines. Nobody has claimed these specific cases, so the data-loss exception warrants immediate targeted work while avoiding duplication with #986.",
 "steps": [
  {
   "action": "github",
   "text": "I’ll check these three overwrite cases against the latest changes in #986 and work on a focused fix for any gaps. I’ll verify that both engines preserve existing clips on failure and save successful retries in order.",
   "request": {
    "method": "POST",
    "path": "issues/1013/comments",
    "fields": ""
   }
  },
  {
   "action": "fix",
   "text": "ComfyUI and FreeVideo can destroy saved takes when a failed video download looks like an auxiliary output or binary video. Reproduce the three remaining cases on current main and check the latest #986 changes for overlap. Address only uncovered failures involving declared video with a misleading image header, BOM-less UTF-16 diagnostics containing non-ASCII characters, and ANSI-formatted HTML or text diagnostics. Verify both engines with three existing clips and a failed middle download, checkin […]"
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 60,
 "through": "20261227T080645.702622000Z_note_note-986-tqp2hq-635.6.md"
}
-- 1013/20261227T080723.055821000Z_comment_comment-8115510469.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T08:07:16Z","link":"https://github.com/nexu-io/opentv/issues/1013#issuecomment-8115510469","quiet":true}
I’ll check these three overwrite cases against the latest changes in #986 and work on a focused fix for any gaps. I’ll verify that both engines preserve existing clips on failure and save successful retries in order.
-- 1013/20261227T081027.526477000Z_note_note-986-tqp2p0-651.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:10:27.526379Z"}
From the one looking after nexu-io/opentv#986:
The author of #986 reported targeted results at 08:09 in comment 8115553316 on a4b02e6. Both engines preserved all three originals in all 18 misleading image/png cases per engine, including extensionless and MKV outputs declared as video. Of 90 UTF-16 and ANSI cases per engine, 12 preserved the originals, 24 shifted the last clip and 54 saved error text. All 216 complete retries saved clips in order. The author is keeping the settings correction separate. Please retain the encoded-error cases in #1013’s repair and check compatibility with #986’s image-header protection.
-- 1013/20261227T081446.497061000Z_did-fix_1013-tqp2jf-9.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:14:46.496953Z","quiet":true}
fix: opened https://github.com/nexu-io/opentv/pull/1017
-- 1013/20261227T081507.945546000Z_judgment_1013-tqp2wp-17.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:15:07.945125Z","quiet":true}
{
 "assessment": "Starting a separate repair was justified. #986 protected all 18 misleading-header cases per engine, but 78 of 90 encoded-error cases still destroyed or displaced saved clips. #1017 addresses those remaining failures and reports passing regression tests, including 149 tests combined with #986. Its final check against updated main and real MKV files was incomplete. Keep #1013 open until both protections are integrated and independently verified.",
 "steps": [
  {
   "action": "note",
   "to": "1017",
   "text": "#986’s author reported in comment 8115553316 that 78 of 90 UTF-16 and ANSI cases per engine still overwrote or displaced clips, while all 18 misleading-image-header cases passed. Please check #1017 against that broader set where possible, including valid MKV and ordered retries on updated main. Its closing reference to #1013 could close the issue prematurely if #986’s image-header protection has not landed yet. Please account for that dependency before merging."
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 60,
 "through": "20261227T081446.497061000Z_did-fix_1013-tqp2jf-9.1.md"
}
-- 1017/20261227T081453.930460000Z_opened_opened.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-27T08:14:45Z","link":"https://github.com/nexu-io/opentv/pull/1017"}
fix(providers): reject UTF-16 and ANSI errors in saved ComfyUI video batches

Fixes #1013

Both engines could overwrite saved takes when UTF-16 or ANSI-formatted errors looked binary. Updated text detection and added regression coverage for byte-for-byte preservation of three saved clips and ordered retries.

Reproduced all three failures on main at 7dceadd. PR #986 at a4b02e67 already rejected the misleading image header in both engines, so this change avoids duplicating that fix. Its ten UTF-16 and ANSI cases still failed.

All 349 surrounding tests and the server typecheck passed. Combined with #986, 149 tests passed. The final follow-up run encountered an updated main and failed to apply the PR patch, so I could not verify that newer revision or complete the additional real-MKV check.

## What was asked for

ComfyUI and FreeVideo can destroy saved takes when a failed video download looks like an auxiliary output or binary video. Reproduce the three remaining cases on current main and check the latest #986 changes for overlap. Address only uncovered failures involving declared video with a misleading image header, BOM-less UTF-16 diagnostics containing non-ASCII characters, and ANSI-formatted HTML or text diagnostics. Verify both engines with three existing clips and a failed middle download, checking byte-for-byte preservation of all originals and correct ordering on successful retry. Preserve valid MKV, genuine auxiliary outputs, empty placeholders, prompt metadata and dimension values. Coordinate with #986 by avoiding duplicate changes, and report targeted evidence if that PR already covers the failures.
-- 1017/20261227T081602.335712000Z_judgment_1017-tqp2ya-31.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:16:02.335383Z","quiet":true}
{
 "assessment": "Removing the automatic closing reference was correct. #986’s author confirmed 78 of 90 encoded-error cases per engine failed on #986, but those results do not establish failures on #1017. The independent review and CI for #1017 are still running. Check the review for broader encoded-error coverage, preservation of valid MKV files and ordered retries on updated main. #1013 still depends on the separate misleading-header protection in #986.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "b611a1f57fddf5f86429ee32d7645301324a6e8e",
 "through": "20261227T081532.240903000Z_did-github_1017-tqp2xb-5.0.md"
}
-- 1017/20261227T081626.818950000Z_judgment_1017-tqp2z4-36.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:16:26.818658Z","quiet":true}
{
 "assessment": "The previous decision stands. One CI suite passed, but platform, browser and core tests are still running, and the independent review remains pending. Broader encoded-error coverage and valid MKV preservation on updated main remain unverified. #1013 also depends on #986’s separate misleading-header fix.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "b611a1f57fddf5f86429ee32d7645301324a6e8e",
 "through": "20261227T081602.335712000Z_judgment_1017-tqp2ya-31.md"
}
-- 1017/20261227T081746.048361000Z_review_1017-new-code-4.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:17:46.047852Z","commit":"b611a1f57fddf5f86429ee32d7645301324a6e8e@9031be0000100d94@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "This change would protect users from several currently destructive diagnostic responses, and real MKV and MP4 outputs continued to work in testing. I would still hold the merge because it breaks previously working animated GIF generation and leaves two demonstrated ways to silently overwrite saved takes. The misleading image-header case remains dependent on the separate #986 fix.",
 "enough": true,
 "enoughWhy": "Both engines were exercised against both revisions through the actual file-saving path. The observed file contents and successful retries establish the impact of each finding.",
 "decider": "looper",
 "deciderWhy": "The comparison demonstrated a regression in an explicitly supported output format and remaining destructive save failures. A maintainer does not need to resolve a product or policy question to request these fixes.",
 "safeToRun": true,
 "safeToRunWhy": "The change uses a built-in Node utility and adds provider regression fixtures. It changes no dependencies or CI configuration. The isolated comparison completed successfully.",
 "findings": [
  {
   "severity": "high",
   "blocking": true,
   "file": "server/providers/comfy-output.ts",
   "line": 197,
   "title": "Valid animated GIF outputs now fail generation",
   "detail": "A valid two-frame 200×200 animated GIF with a 256-entry palette saved successfully in both engines on the base revision. On this revision, both engines rejected the entire batch with LOCAL_OUTPUT_INVALID. The new UTF-16 heuristic interprets the zero-padded dimensions and palette as printable text. Animated GIF is an explicitly supported ComfyUI output, so this introduces a rea […]
-- 1017/20261227T081812.139166000Z_review-submitted_review-6520107753.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-27T08:18:06Z","link":"https://github.com/nexu-io/opentv/pull/1017#pullrequestreview-6520107753","commit":"b611a1f57fddf5f86429ee32d7645301324a6e8e"}
commented
> <a href="https://pullfrog.com/docs/pr-reviews#severity"><picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/p2.svg"><img align="absmiddle" height="16.5" alt="P2" src="https://pullfrog.com/badges/p2.png"></picture></a> No blocking issues — one non-blocking finding below.

**Approach:** sound — stripping ANSI before the printable check and decoding the prefix as UTF-16 without a BOM closes the remaining video error-page cases without loosening container detection.

**Reviewed changes**

- **UTF-16 and ANSI text detection.** `isText` now strips VT control sequences, guards against EBML/odd/no-NUL prefixes, and decodes prefixes as UTF-16LE/BE so mixed-script and punctuation-bearing errors are recognized while real containers stay binary.
- **Regression coverage.** Existing three-clip preservation and ordered-retry tests now include UTF-16 en dash, mixed English/CJK UTF-16LE/BE, and ANSI-wrapped HTML/text error bodies for both engines, history types, HTTP statuses and slots.

<!--
Pullfrog review metadata. These findings were written against b611a1f;
if commits have landed on looper/fix-1013 since, treat every specific bug, file, or
line callout as POTENTIALLY STALE and re-diff before acting on it.

- Mode: Review (initial)
- Files reviewed: 2
- Commits reviewed: 1
- Base: main (0236f33)
- Head: looper/fix-1013 (b611a1f)
- Reviewed commits:
  - b611a1f — fix(providers): reject UTF-16 and ANSI errors in saved ComfyUI video batches
- Prior pullfrog review: none
-->

### Non-blocking

- **Image batches still accept ANSI-wrapped and BOM UTF-16 error pages.** `invalidLocalImage` in [`local-image-output.ts`](https://github.com/nexu-io/opentv/blob/b6 […]
-- 1017/20261227T081817.777194000Z_judgment_1017-tqp321-40.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:18:17.776675Z","quiet":true}
{
 "assessment": "The previous hold was justified. Independent testing confirmed that real MKV and MP4 outputs still work, but #1017 rejects valid animated GIFs and still allows non-Latin UTF-16 and truncated ANSI diagnostics to overwrite saved takes in both engines. These three blockers require a follow-up commit. #986 separately covers misleading image headers, so #1013 should remain open until both fixes are verified together.",
 "steps": [
  {
   "action": "fix",
   "text": "Correct all three blocking findings in server/providers/comfy-output.ts and add regression tests for both ComfyUI and FreeVideo. Preserve valid animated GIF generation, including the two-frame 200×200 GIF with a 256-entry palette that now fails with LOCAL_OUTPUT_INVALID. Reject BOM-less UTF-16LE and UTF-16BE diagnostics containing only non-Latin text such as 网关错误, including explicit text charsets and misleading video/mp4 responses. Reject ANSI diagnostics whose escape sequences cross the inspect […]"
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "b611a1f57fddf5f86429ee32d7645301324a6e8e",
 "through": "20261227T081746.048361000Z_review_1017-new-code-4.result.md"
}
-- 1017/20261227T081818.897578000Z_fix-run_1017-tqp321-40.0.run.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:18:18.897538Z","quiet":true}

-- 1017/20261227T082656.750621000Z_did-fix_1017-tqp321-40.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:26:56.750502Z","quiet":true}
fix: added commit f18f2a585b92a398b3072018a6bae7256213acd9
-- 1017/20261227T082702.823669000Z_pull-request.synchronize_47b4cd9e-01cf-11f2-8033-4cffaf06120f.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-27T08:26:58.606802119Z","link":"https://github.com/nexu-io/opentv/pull/1017","commit":"f18f2a585b92a398b3072018a6bae7256213acd9"}
new commits, the head is now f18f2a585b92a398b3072018a6bae7256213acd9
-- 1017/20261227T082738.292711000Z_judgment_1017-tqp3hc-55.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:27:38.292233Z","quiet":true}
{
 "assessment": "The corrective commit was warranted. Commit f18f2a5 is now available, but its independent review and CI results are missing. The earlier passing checks apply to the previous commit. A separate image-generation overwrite reported by Pullfrog deserves investigation outside this video fix. #1013 still depends on #986’s misleading-header protection.",
 "steps": [
  {
   "action": "review",
   "text": "Review f18f2a5 against current main through both ComfyUI and FreeVideo file-saving paths. Check animated GIF compatibility, non-Latin UTF-16 diagnostics with explicit and misleading content types, ANSI sequences crossing the inspection boundary and formatting-only responses. Verify preservation of three existing clips before ordered retries, valid MKV and MP4 files, empty placeholders, auxiliary outputs and metadata. Check compatibility with #986’s separate validation changes where possible."
  },
  {
   "action": "note",
   "to": "repo",
   "text": "Pullfrog’s review 6520107753 on #1017 reports that generateImage accepted ANSI-wrapped HTML as an image in a mock workflow. It also identifies BOM UTF-16 error pages under image/png headers or .png filenames in server/providers/local-image-output.ts. This could overwrite saved frames independently of #1017’s video validation. #980 addressed failed-save restoration, #999 interrupted transfers and #954 auxiliary output handling. Please assess whether a separate image diagnostic issue is needed."
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "f18f2a585b92a398b3072018a6bae7256213acd9",
 "through": "20261227T082656.750621000Z_did-fix_1017-tqp321-40.0.md"
}
-- 1017/20261227T082739.345378000Z_note-left_1017-tqp3hc-55.1.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:27:39.345257Z","quiet":true}
note: left at nexu-io/opentv
-- 1017/20261227T082813.623288000Z_judgment_1017-tqp3ij-79.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:28:13.622764Z","quiet":true}
{
 "assessment": "The previous decision stands. CI cancelled the superseded run because a newer run was queued. The current commit’s core, browser and Windows checks are running, and its independent review is pending. No rerun is needed. #1013 still needs both this fix and #986’s misleading-header protection verified together.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "f18f2a585b92a398b3072018a6bae7256213acd9",
 "through": "20261227T082739.345378000Z_note-left_1017-tqp3hc-55.1.md"
}
-- 1017/20261227T083110.356848000Z_review_1017-tqp3hc-55.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:31:10.356156Z","commit":"f18f2a585b92a398b3072018a6bae7256213acd9@9031be0000100d94@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "This revision delivers meaningful protection against encoded errors, fixes the earlier animated GIF regression and preserves real video containers, auxiliary outputs and ordered retries. I would hold it for one remaining case because ordinary warning symbols in localized UTF-16 diagnostics still cause irreversible loss of saved takes in both engines. The incomplete ANSI escape can be handled separately. The misleading image-header case remains dependent on #986, which was unavailable for combined verification.",
 "enough": true,
 "enoughWhy": "Independent comparisons against the base revision verified actual saved file contents, media compatibility and ordered retries. Further review is unlikely to change the merge recommendation.",
 "decider": "looper",
 "deciderWhy": "The remaining destructive save behavior was demonstrated through both engines. A maintainer does not need to resolve a product or policy question to decide whether it warrants a fix.",
 "safeToRun": true,
 "safeToRunWhy": "The change uses a built-in Node utility and local regression fixtures. It changes no dependencies or CI configuration, and both isolated comparison runs completed successfully.",
 "findings": [
  {
   "severity": "high",
   "blocking": true,
   "file": "server/providers/comfy-output.ts",
   "line": 209,
   "title": "Localized UTF-16 warnings still overwrite saved takes",
   "detail": "Both engines saved BOM-less UTF-16LE and UTF-16BE `❌ 网关错误` and `⚠️ 网关错误` responses labeled video/mp4 directly over the second existing take. I also reproduced this with localized Russian and Arabic warnings and NUL-terminated Chinese diagnostics. Warnin […]
-- 1017/20261227T083146.325218000Z_judgment_1017-tqp3oe-83.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:31:46.324593Z","quiet":true}
{
 "assessment": "The previous hold was justified. The corrective commit restored animated GIF support and fixed the earlier ANSI boundary cases. Independent testing exposed additional destructive cases involving warning symbols and terminal NULs in localized UTF-16 diagnostics. These are distinct inputs warranting a focused correction. Both engines also accept interrupted ANSI diagnostics. CI is still running, and #1013 requires combined verification with #986.",
 "steps": [
  {
   "action": "fix",
   "text": "Extend the UTF-16 diagnostic check in server/providers/comfy-output.ts to recognize localized warnings containing symbols and trailing UTF-16 NULs. Both ComfyUI and FreeVideo still overwrite the second saved take with BOM-less UTF-16LE or BE responses such as `❌ 网关错误` and `⚠️ 网关错误` labeled video/mp4. Cover Russian and Arabic warnings and NUL-terminated Chinese text too. Also handle an ANSI color opener followed by `Bad gateway` and a lone trailing escape byte. Add regression tests verifying all  […]"
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "f18f2a585b92a398b3072018a6bae7256213acd9",
 "through": "20261227T083110.356848000Z_review_1017-tqp3hc-55.0.result.md"
}
-- 1017/20261227T083147.521892000Z_fix-run_1017-tqp3oe-83.0.run.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:31:47.521832Z","quiet":true}

-- 1017/20261227T083352.859610000Z_review-submitted_review-6520174622.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-27T08:33:45Z","link":"https://github.com/nexu-io/opentv/pull/1017#pullrequestreview-6520174622","commit":"f18f2a585b92a398b3072018a6bae7256213acd9"}
commented
> <a href="https://pullfrog.com/docs/pr-reviews#severity"><picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/p2.svg"><img align="absmiddle" height="16.5" alt="P2" src="https://pullfrog.com/badges/p2.png"></picture></a> No blocking issues — two non-blocking notes below.

**Reviewed changes**

Reviewed the incremental commit `f18f2a5` since the prior review at `b611a1f`, which corrected the animated GIF regression and extended encoded-error detection and coverage:

- **Media signature preservation.** `isText` now returns false for empty buffers and recognized image signatures, and skips EBML and ISO BMFF headers before UTF-16 heuristics, keeping animated GIF, MKV and MP4 outputs accepted.
- **Localized UTF-16 and header-declared text.** `printable` accepts text that strips to empty (such as `\x1b[0m`), the `text/*; charset=utf-16*` header is trusted, and even-length prefixes with localized characters are decoded as UTF-16LE/BE and accepted when they contain only letters, marks, numbers, punctuation and whitespace.
- **Boundary-split ANSI lookahead.** A CSI sequence crossing the 512-byte prefix boundary is completed from the next 64 bytes before rejecting the clip.
- **Regression coverage.** Tests now cover both engines preserving a two-frame GIF, MKV and MP4 plus sidecars, additional pure-CJK UTF-16 and ANSI boundary cases, byte-for-byte preservation before each ordered retry, and empty placeholder behavior.

### Non-blocking

- **Boundary-split lookahead only recognizes CSI ANSI sequences.** [`isText`](https://github.com/nexu-io/opentv/blob/f18f2a585b92a398b3072018a6bae7256213acd9/server/providers/comfy-output.ts#L192-L196) completes only ` […]
-- 1017/20261227T083540.951755000Z_did-fix_1017-tqp3oe-83.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:35:40.951634Z","quiet":true}
fix: added commit d649a98f78e761559cae4da7abc4f849fcb1803a
-- 1017/20261227T083550.466496000Z_pull-request.synchronize_803dfeaa-01d0-11f2-96b5-47c3dd5eec75.md --
{"source":"github","by":"looper-rsi-dev[bot]","at":"2026-12-27T08:35:43.008712665Z","link":"https://github.com/nexu-io/opentv/pull/1017","commit":"d649a98f78e761559cae4da7abc4f849fcb1803a"}
new commits, the head is now d649a98f78e761559cae4da7abc4f849fcb1803a
-- 1017/20261227T083615.927501000Z_judgment_1017-tqp3vz-93.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:36:15.926897Z","quiet":true}
{
 "assessment": "The previous correction was justified. Commit d649a98 is now available, but its independent review and CI results are missing. Pullfrog’s additional ANSI boundary finding concerns the previous commit and needs verification against this one. #1013 still requires combined verification with #986, while #1021 addresses image outputs separately.",
 "steps": [
  {
   "action": "review",
   "text": "Review d649a98 through both ComfyUI and FreeVideo saving paths. Verify localized UTF-16 warnings with symbols and terminal NULs, interrupted ANSI diagnostics, and non-CSI terminal sequences crossing the 512-byte boundary reported by Pullfrog. Check that failed downloads preserve all three originals before ordered retries, and that valid animated GIF, MKV, MP4 and Ogg outputs, placeholders and auxiliary outputs still work. Check compatibility with #986 where available."
  }
 ],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "d649a98f78e761559cae4da7abc4f849fcb1803a",
 "through": "20261227T083540.951755000Z_did-fix_1017-tqp3oe-83.0.md"
}
-- 1017/20261227T083645.031088000Z_judgment_1017-tqp3wy-112.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:36:45.030277Z","quiet":true}
{
 "assessment": "The previous decision stands. CI cancelled the superseded run 52081339741 because the newer run was queued. Current commit d649a98 has an independent review pending, and its browser, Windows and core checks are running in 52082304106. No rerun is needed. #1013 still requires combined verification with #986 before closure.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "d649a98f78e761559cae4da7abc4f849fcb1803a",
 "through": "20261227T083617.743301000Z_ci-failed_8bc77bca-01d0-11f2-8fd0-c1cf4a2fea4c.md"
}
-- 1017/20261227T083712.513129000Z_judgment_1017-tqp3xn-122.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:37:12.513006Z","quiet":true}
{
 "assessment": "The previous decision stands. The cancellation belongs to superseded commit f18f2a5. Current commit d649a98 has CI running and an independent review pending. No rerun is needed. #1013 still requires combined verification with #986 before closure.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "d649a98f78e761559cae4da7abc4f849fcb1803a",
 "through": "20261227T083645.031088000Z_judgment_1017-tqp3wy-112.md"
}
-- 1017/20261227T083826.897792000Z_judgment_1017-tqp3zr-126.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:38:26.896942Z","quiet":true}
{
 "assessment": "The previous decision stands. Pullfrog passed on d649a98, but independent review and the browser, Windows and core checks remain pending. No rerun is needed. #1013 still requires combined verification with #986 before closure.",
 "steps": [],
 "waitingFor": [
  "ci-passed",
  "ci-failed"
 ],
 "nextCheckMinutes": 30,
 "head": "d649a98f78e761559cae4da7abc4f849fcb1803a",
 "through": "20261227T083757.641785000Z_ci-progress_cf40c06e-01d0-11f2-8151-05392b86897e.md"
}
-- 1017/20261227T084121.147899000Z_review_1017-tqp3vz-93.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-27T08:41:21.147135Z","commit":"d649a98f78e761559cae4da7abc4f849fcb1803a@9031be0000100d94@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "The change provides worthwhile protection against localized UTF-16 warnings and ANSI diagnostics while preserving real video containers, auxiliary outputs, placeholders and ordered retries. Delaying it leaves those improvements unavailable, but common NUL-terminated UTF-16 errors still destroy saved takes in both engines. I would require that case to be fixed before merging and accept the rare terminal-sequence boundary case as a follow-up. Combined verification with #986 was unavailable.",
 "enough": true,
 "enoughWhy": "Independent comparisons covered 205 cases per engine on both revisions, including actual saved bytes, valid media and ordered retries. Further review is unlikely to change the recommendation.",
 "decider": "looper",
 "deciderWhy": "The remaining blocking defect is reproducible loss of existing work within the scope of this fix. A maintainer would have no additional product or policy question to resolve.",
 "safeToRun": true,
 "safeToRunWhy": "The change uses a built-in Node utility and local regression fixtures. It changes no dependencies or CI configuration, and the isolated comparison runs completed successfully.",
 "findings": [
  {
   "severity": "high",
   "blocking": true,
   "file": "server/providers/comfy-output.ts",
   "line": 210,
   "title": "NUL-terminated UTF-16 diagnostics still replace or shift saved clips",
   "detail": "Both engines overwrote the second original with BOM-less UTF-16LE and UTF-16BE diagnostics including `Bad gateway`, `502 Bad Gateway` and `Error` followed by terminal NULs. With text/plain and no charset, the third clip instead replaced the second. I reproduced both o […]
-- 434/20261226T130142.318343000Z_opened_opened.md --
{"source":"github","by":"dependabot[bot]","at":"2026-12-17T03:08:55Z","link":"https://github.com/nexu-io/opentv/pull/434","quiet":true}
Bump react-router from 7.18.7 to 8.5.4

Bumps [react-router](https://github.com/remix-run/react-router/tree/HEAD/packages/react-router) from 7.18.7 to 8.5.4.
<details>
<summary>Release notes</summary>
<p><em>Sourced from <a href="https://github.com/remix-run/react-router/releases">react-router's releases</a>.</em></p>
<blockquote>
<h2>v8.5.4</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v854">https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v854</a></p>
<h2>v8.5.3</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v853">https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v853</a></p>
<h2>v8.5.2</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v852">https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v852</a></p>
<h2>v8.5.1</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELO […]
-- 434/20261226T154309.551202000Z_review-submitted_review-6428160675.md --
{"source":"github","by":"heggria","at":"2026-12-20T04:01:10Z","link":"https://github.com/nexu-io/opentv/pull/434#pullrequestreview-6428160675","commit":"f1423e0bb9b1690fe1e161483c35fa7bc866f849","quiet":true}
commented
Thanks for the dependency update. I found one compatibility blocker before merging:

- **`package-lock.json:8602-8604`** — `react-router@8.5.4` declares `engines.node >=22.22.0`, while this repository declares and documents Node `>=22.19.0` in `package.json`. A supported 22.19–22.21 installation can therefore fail dependency installation or runtime startup after this update. Please either keep a React Router version compatible with the repository's supported Node range, or update the repository's engine/support matrix and add an explicit migration note and CI coverage for the new minimum before merging.

I checked the React Router v8 upstream changelog. It includes breaking changes such as ESM-only published packages and removal of `react-router-dom`; the current tree imports from `react-router` and `react-router/dom`, so I did not find an additional import break in this diff. Local `npm run typecheck`, `npm run verify`, and `npm run build` passed. `npm run test:offline` reached the full suite but reported failures in the existing Stage C MCP/Local Agent/Stitch gate, so ple […]
-- 986/20261227T013032.861552000Z_opened_opened.md --
{"source":"github","by":"YichengQiao","at":"2026-12-27T01:30:26Z","link":"https://github.com/nexu-io/opentv/pull/986"}
fix(providers): reject incomplete ComfyUI and FreeVideo output ranges

Plane:

## Why

Related to #345. On 6642c63, returning only the first 32 bytes of a valid MP4 or PNG from `/view` with HTTP 206 made the canvas node report success and register an undecodable asset. I reproduced this with loopback ComfyUI and FreeVideo responses. With `saveToPath`, the fragment also replaced the existing file.

## What changed

- Reuse the whole-file range check from #977 before classifying ComfyUI and FreeVideo downloads. The returned range must start at zero, cover the full file and match the number of bytes received.
- Leave normal 200 responses and complete 206 responses usable. A partial or unverifiable range goes through the existing download failure and preview selection logic.

## Validation

- [x] All four new single-file tests failed on 6642c63 and now pass. Also covered a partial image within saved and preview batches.
- [x] Ran `WorkflowExecutor` against a loopback server on Windows and Linux. Both engines rejected partial PNG and MP4 responses with `LOCAL_OUTPUT_INVALID` and registere […]
