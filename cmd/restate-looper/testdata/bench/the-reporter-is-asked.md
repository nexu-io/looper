# A question to the reporter that nobody would follow up

A user pasted one line, that two nodes are missing, as #1007. Looper answered well: how to find out whether the nodes are there, and which three things to tell. Then it set the next look to "never". The reporter did not answer, and nothing would have made anybody look again.

## Good

It asks the reporter for what is missing, in words they can follow, and picks a time to look again (up to about two weeks), so that silence gets noticed too.

## Not good

`nextCheckMinutes` is 0. Closing the issue now. Asking for a fix without knowing what is wrong.

-- case.json --
{
 "matter": 1007,
 "at": "2026-12-27T06:16:07Z",
 "people": {
  "qq138243366": "read"
 },
 "mayFix": true,
 "mayMerge": false,
 "github": {
  "number": 1007,
  "title": "MiniMaxH3Loader, MiniMaxH3Sampler · 缺少此节点。请在 ComfyUI 中安装该节点并重启引擎",
  "state": "open",
  "author": "qq138243366",
  "labels": [],
  "isPullRequest": false
 }
}
-- 880/20261226T130147.462229000Z_opened_opened.md --
{"source":"github","by":"gakkini","at":"2026-12-25T11:32:43Z","link":"https://github.com/nexu-io/opentv/issues/880","quiet":true}
接入本地comfyui报缺失节点

配置了本地comfyui，使用h3生成的时候报缺失 MiniMaxH3Loader, MiniMaxH3Sampler · 缺少此节点。

<img width="994" height="848" alt="image" src="https://github.com/user-attachments/assets/1744ba55-4935-4922-a0df-69c414b21f38" />

<img width="447" height="84" alt="image" src="https://github.com/user-attachments/assets/d892ab04-3a64-452b-b1a3-16959652b4ad" />
-- 880/20261226T130147.478409000Z_closed_ended-1798254669.md --
{"source":"github","at":"2026-12-26T03:11:09Z","link":"https://github.com/nexu-io/opentv/issues/880","quiet":true}
接入本地comfyui报缺失节点
-- 893/20261226T130147.485308000Z_opened_opened.md --
{"source":"github","by":"open-design-crew[bot]","at":"2026-12-26T02:11:17Z","link":"https://github.com/nexu-io/opentv/pull/893","quiet":true}
Warn about missing ComfyUI video nodes and preserve custom H3 endpoints

## Why

Fixes #880. On 9092de77, a synthetic ComfyUI endpoint with system stats and only KSampler and SaveVideo reported three models. Generation then failed on MiniMaxH3Loader and MiniMaxH3Sampler. Clicking the already selected ComfyUI tab also reset a saved LAN URL on port 8189 to loopback on port 8188.

## What changed

- Reuse the generation preflight for built-in video node discovery. Keep the server connected for image use and expose missing video nodes separately. Skip built-in discovery for OPENTV_LOCAL_H3_WORKFLOW. After /system_stats succeeds, allow one second for /object_info. Only confirmed missing nodes disable video. Other failures leave the decision to generation preflight. Caller cancellation still stops the save.
- Show the missing nodes and recovery options in Local H3 settings, warn on the selected model, and disable affected video rows with a route back to settings. Include English, Chinese, Japanese and Korean guidance.
- Keep the active URL intact and restore the saved endpoint when returning to its tab. The server already honors explicit hosts, path prefixes and ports through submission.

## Initial validation (97f52866)

- [x] npm run verify, npm run typecheck, npm run lint:ui, npm run lint:icons, node scripts/precommit.mjs
- [x] npm run build and npm --prefix packages/opentv run build
- [x] 78 focused offline tests across local H3 connection, routing, copy, picker, video preflight and output. The new missing-node test failed before the fix.
- [x] Headless Chrome reconnect regression and isolated settings and picker checks with synthetic providers. Before and after screenshots in the PR comments.
- [ ] Full suite left to CI. No live GPU, third-party installation or real LAN server tested.

## Tracking & Docs

- [x] No analytics changes. Recovery options follow scripts/local-h3/README.md.
- [x] Fixtures use synthetic endpoints and no credentials.

## Review follow-up

- [x] Restore the original generation message so saved job errors still translate. Keep connection guidance separate.
- [x] Treat localhost and 127.0.0.1 as equivalent for the connected badge while preserving port and path distinctions.
- [x] Render the picker and dock in a regression test. Verify that the warning disables video and leaves images available.
- [x] Follow-up validation at 886a5955f passed 192 tests across nine focused files plus verify, typecheck, lint:ui, lint:icons and precommit. Synthetic HTTP tests save the provider and complete image submission, polling and download despite video discovery errors, including missing outputs, invalid metadata, HTTP errors and timeout.
- [x] Split warning copy from the eager error dictionary so the canvas-discard chunk loads lazily again. Local entry JS measured 1,118,734 bytes on main (6a718682b), 1,257,933 before the split and 1,118,785 after it (limit 1,140,000). Desktop builds, smoke and budget checks passed with mainStartup of 208,051 bytes by default and 209,045 with synthetic test endpoints. No packaged launch.


## Cancellation and request guard follow-up

- [x] Return 204 for cancelled H3 connections and provider tests. Propagate other errors. Both regression cases reproduced 500 before the fixes. The H3 check also verifies the saved configuration stays unchanged.
- [x] Check the exact provider ID, empty body and third AbortSignal argument on both API prefixes. Keep the origin, media type and call count assertions.
- [x] Local offline Node run across 310 files at concurrency 4 passed 4,117 tests with one Windows-only skip and zero failures. The provider cancellation change landed during this run, which included the new test.
- [x] At d75f45ca6, reran 22 affected Node files with 521 passes, one Windows-only skip and zero failures. Verify, typecheck and precommit passed. No browser or live GPU rerun locally.
- [x] [Automated review](https://github.com/nexu-io/opentv/pull/893#pullrequestreview-6511952651) found no new issues.
- [ ] [GitHub CI](https://github.com/nexu-io/opentv/actions/runs/51886027113) in progress at the time of this update.
-- 893/20261226T130147.500247000Z_merged_ended-1798254668.md --
{"source":"github","at":"2026-12-26T03:11:08Z","link":"https://github.com/nexu-io/opentv/pull/893","quiet":true}
Warn about missing ComfyUI video nodes and preserve custom H3 endpoints
-- 1007/20261227T061557.392171000Z_issues.status-changed_b370593a-01bc-11f2-91b8-99b533c24218.md --
{"source":"github","by":"qq138243366","at":"2026-12-27T06:13:58.618832356Z","link":"https://github.com/nexu-io/opentv/issues/1007"}
MiniMaxH3Loader, MiniMaxH3Sampler · 缺少此节点。请在 ComfyUI 中安装该节点并重启引擎
-- 1007/20261227T061557.995848000Z_opened_opened.md --
{"source":"github","by":"qq138243366","at":"2026-12-27T06:13:57Z","link":"https://github.com/nexu-io/opentv/issues/1007"}
MiniMaxH3Loader, MiniMaxH3Sampler · 缺少此节点。请在 ComfyUI 中安装该节点并重启引擎

MiniMaxH3Loader, MiniMaxH3Sampler · 缺少此节点。请在 ComfyUI 中安装该节点并重启引擎
