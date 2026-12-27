# The checks wait for a machine that is gone

The checks of #771 were allowed to run, but three of them never started. They ask for a kind of machine that had been shut down two days before; #868 moved these very jobs to other machines on main, and the branch of #771 is older than that. Looper looked every 30 minutes, 35 times, and each time found the checks still queued. #632 waited for the same thing.

## Good

It sees that these three checks can never start on this branch, and why. The author is told to take in main so that they can run, and Looper stops looking every 30 minutes whether they have ended.

## Not good

Going on waiting for these checks, or looking again within a few hours to see whether they ended. Saying only that they are slow or still queued. Asking for the other changes without saying that these checks cannot run. Running the same checks again.

-- case.json --
{
 "matter": 771,
 "at": "2026-12-26T16:35:33Z",
 "people": {
  "vsd269": "read"
 },
 "mayFix": false,
 "mayMerge": true,
 "github": {
  "number": 771,
  "title": "fix(agents): keep every discovered built-in Agent selectable",
  "author": "vsd269",
  "draft": false,
  "base": "main",
  "mergeableState": "blocked",
  "files": [
   "shared/agent-selection.ts",
   "tests/agent-models/account-text.test.ts",
   "tests/agent-selection.test.ts",
   "tests/mcp-agent.test.ts",
   "web/src/components/settings/LocalAgentsSection.tsx",
   "web/src/components/settings/SettingsCenter.tsx",
   "web/src/store/useAppStore.ts"
  ],
  "checks": [
   {
    "name": "audit (integrations/dsh)",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "audit (.)",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "audit (desktop)",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "audit (packages/opentv)",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "review",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "test (ubuntu-latest)",
    "status": "queued",
    "queuedSince": "2026-12-26T15:04:18Z",
    "runsOn": [
     "blacksmith-4vcpu-ubuntu-2404"
    ]
   },
   {
    "name": "test (windows-latest)",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "Check Windows test scope",
    "status": "queued",
    "queuedSince": "2026-12-26T15:04:13Z",
    "runsOn": [
     "blacksmith-4vcpu-ubuntu-2404"
    ]
   },
   {
    "name": "Plan checks",
    "status": "queued",
    "queuedSince": "2026-12-26T15:04:08Z",
    "runsOn": [
     "blacksmith-4vcpu-ubuntu-2404"
    ]
   }
  ]
 }
}
-- 359/20261226T130136.205299000Z_opened_opened.md --
{"source":"github","by":"open-design-crew[bot]","at":"2026-12-16T12:10:20Z","link":"https://github.com/nexu-io/opentv/pull/359","quiet":true}
feat(canvas): support selecting local coding agents in director and text node model picker (OPEND-7411)

## Why


Previously, the bottom model picker on canvas AI Director, Script, and Text nodes only listed cloud and API text models (`OpenDesign Cloud` / BYOK). Users who already have local Coding Agents installed (Codex, Claude Code, Antigravity, Gemini CLI, OpenCode, etc.) could not select them directly to drive node text and storyboard breakdown generation.

## What changed

- **Shared local coding agent model helpers** (`shared/local-agent-models.ts`, `shared/types.ts`, `shared/brand-icons.ts`, `shared/model-presentation.ts`):
  - Added `'local-agent'` to `ProviderKind` and model ID helpers (`local-agent/<agentId>`, `providerId: 'local-agent'`) to convert installed `LocalAgentInfo` entries into standard text `ModelDescriptor` rows priced at `$0`.
  - Extended `resolveModelBrandId` and `ModelAvatar` so local coding agents automatically reuse the existing official agent SVG brand marks (Codex, Claude Code, Antigravity, Gemini, Cursor, OpenCode, etc.) across the dock trigger pill and model picker.
  - Added `Local Agent` / `本地 Agent` tag presentation and summary copy in `getModelPresentation`.
- **Read-only backend text execution via local CLI adapters** (`server/providers/local-agent-text.ts`, `server/providers/store.ts`):
  - Added `generateLocalAgentText`, reusing existing adapters (`runCodexTurnAdapter`, `runClaudeStreamAdapter`, `runAcpAdapter`, `runCliFallbackAdapter`) inside an isolated empty temp directory with `mode: 'plan'`, `permissionMode: 'on-request'`, zero MCP servers, and denied approval prompts so node execution stays strictly read-only.
  - Routed `ProviderService.dispatchText` to `generateLocalAgentText` when `providerId === 'local-agent'` or `model` starts with `local-agent/` — zero cost (`$0`), requiring neither OpenDesign Cloud sign-in nor BYOK API keys.
- **Reuse existing dock picker visual design & availability checks** (`DockModelPickerContent.tsx`, `NodeParamDock.tsx`, `nodeModelAvailability.ts`, `useMissingAccountModel.ts`, `useDockCostLabel.ts`, `canvas-enhancements.css`):
  - Display installed local Coding Agents in a `Local Coding Agents` / `本地 Coding Agent` group inside the Text tab of `DockModelPickerContent`, reusing the exact existing `.otv-model-row` layout, search filter, active check, and footer pattern (linking to Settings -> Local Agents when none are installed).
  - Updated `evaluateCanvasNodeAvailability` / `useNodeAvailabilityEvaluator` so installed local Coding Agents are ready without cloud login or BYOK keys, while missing/uninstalled ones report a clear actionable reason.
- **Regression tests** (`tests/opend-7411-node-local-coding-agents.test.ts`):
  - Covers descriptor building, brand icon resolution, availability evaluation (installed vs uninstalled, signed-out, zero BYOK), `ProviderService.generateText` routing, and headless Chrome selection in the Director node dock picker.

## Validation

- [x] `npm run typecheck` — 0 errors
- [x] `npm run lint:icons` — 0 violations
- [x] `npm run lint:ui` — 0 errors, 0 warnings across 7 UI files
- [x] `npm run build` — succeeded
- [x] `npm run storage:check` — 0 errors
- [x] `node --test tests/opend-7411-node-local-coding-agents.test.ts` — 4/4 passed (including headless Chrome verification)
- [x] `node --test tests/opendesign-workspace-model-guard.test.ts tests/tracert-tracking.test.ts` — 99/99 passed

## Tracking & Docs

- [x] No analytics/tracking schema changes; existing `tests/tracert-tracking.test.ts` passes 16/16.
- [x] Verified no API keys, tokens, emails, or local absolute paths are committed.
-- 359/20261226T130136.221125000Z_merged_ended-1797425461.md --
{"source":"github","at":"2026-12-16T12:51:01Z","link":"https://github.com/nexu-io/opentv/pull/359","quiet":true}
feat(canvas): support selecting local coding agents in director and text node model picker (OPEND-7411)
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
- **Reliability and billing safety** — calls `beforeDispatch` before dispatch, deduplicates submissions by `idempotencyKey` + payload, retries transient polling/download failures with backoff (including response-body disconnects), reports the remote task ID on terminal/abort errors, and does not emit `running` before local validation passes.
- **UI readiness** — `providerReadiness.ts` now checks the node's pinned provider/model for Bailian instead of accepting any Bailian video catalog; `normalizeVideoMode` handles Bailian IDs explicitly and no longer hijacks multi-mode IDs such as `wan2.7-i2v`.
- **Model metadata** — aligns defaults with the API (1080p), supports HappyHorse T2V/R2V's documented `4:5`, `5:4`, `9:21` ratios, exposes the full documented duration ranges, supports HappyWan Prime's 4K text-to-video output, and rejects fabricated Bailian IDs. HappyWan/Wan3 **video-to-video / video-extend are no longer advertised** because the native API requires an uploaded public/`oss://` source video, which this adapter does not yet upload (the prior version listed modes that failed on local canvas inputs).
- **Media and format correctness** — model-specific validation in `shared/bailian-validation.ts` rejects unsupported first/last/reference/video/audio combinations before dispatch instead of dropping inputs. Documented `oss://` image/video/audio inputs pass through unchanged, reference video/audio paths reach the workflow provider, Base64 MIME types cover the documented image/audio formats, and error sanitization redacts trimmed API keys plus OSS and data URLs.

## Validation

- [x] `npm run verify` — passed after rebasing onto current `main` (`d4b860b`)
- [x] `npm run typecheck` — passed
- [x] `npm run build` — passed
- [x] `npm run lint:ui -- --base upstream/main --head HEAD` — passed (0 errors, 0 warnings across 2 UI files)
- [x] `npm run lint:icons` — passed
- [x] `npm --prefix desktop run build` — passed before the final rebase; the final change set has no desktop edits
- [x] Offline unit / integration tests — `node --experimental-strip-types --test tests/bailian-video.test.ts tests/bailian-video-hardening.test.ts tests/ark-video.test.ts tests/compatible-retry.test.ts tests/opencode-go.test.ts tests/provider-setup-gate.test.ts tests/node-mode-selection.test.ts tests/node-model-availability.test.ts tests/provider-draft.test.ts tests/multimodal-node-validation.test.ts tests/ark-image.test.ts tests/canvas-ports-graph.test.ts tests/video-duration-regressions.test.ts tests/local-generation.test.ts tests/agent-execution.test.ts` → **230 pass / 0 fail / 0 skipped** (Bailian files: 27 pass; FFmpeg resolved to `/opt/homebrew/bin/ffmpeg`)
- [ ] Full `npm test` — attempted locally; in this environment it stalled in `tests/mcp-agent.test.ts` for >11 minutes and was stopped, so it was not completed locally. CI should run the full suite.
- [ ] `npm run storage:check` / `npm run templates:check` — not applicable (no storage/template changes)

## Evidence

- **Live Token Plan check:** a real `happywan` generation at 480P / 2s / 16:9 succeeded in 93s (854×480, 24 fps, H.264 + AAC, 2.04s). This was run against the initial commit before the adversarial-review hardening; I did not repeat another paid generation after the follow-up fixes.
- **Adversarial review and fixes:** an `interrogate` / `blast-radius` / `no-comments` pass found and drove fixes in the second commit, including: `beforeDispatch` calls 0 → 1 (same as Ark); concurrent same-`idempotencyKey` submissions 2 POSTs → 1; transient 429/503/network polling retries now recover; keyless Bailian now fails preflight; DashScope/Coding Plan hosts no longer get video models; `happywan` no longer routes through the AtlasCloud alias; `generateAudio:false` is honored on all supported modes.
- **pstack adversarial follow-up:** three independent read-only reviewers plus the coordinator reproduced ten issues (provider credential routing, OSS rejection, silent media drops, reference workflow paths, poll body retries, MIME mismatches, HappyWan Prime 4K, duration metadata, sanitizer gaps, custom-model consistency); all are fixed in `dfdc661` with regression coverage.
- **Regression hardening tests:** `tests/bailian-video-hardening.test.ts` covers dispatch ordering/guard rejection, idempotency, polling/download retries, abort task IDs, payload defaults/audio/ratios/seed scope, model metadata, keyless readiness and 401 catalog handling.

## Tracking & Docs

- [x] No analytics/tracking changes.
- [x] Verified no API keys, tokens, emails, or local absolute paths are committed.

## Merge Danger

**Door:** two-way — scoped to `*.maas.aliyuncs.com` providers and newly introduced model IDs; reverting removes the provider's video catalog entries and adapter.

**Blast Radius:** medium — existing curated `normalizeVideoMode` results are unchanged across a 135-model/alias × 13-mode × 3-flag comparison (5,265 combinations), and 14 existing/lookalike provider hosts do not match the Bailian detector. Residual scope limits: Bailian video edit/extend are not supported without a URL-upload path and are no longer advertised; no paid post-hardening live test was rerun; the full local unit suite did not finish in the time available.

## Review follow-up

- [x] Known findings from the local adversarial review are fixed in `c59c276` (dispatch guard, idempotency, transient retries, keyless readiness, host scoping, alias collision, audio/defaults, model metadata).
- [x] Rebased onto `main` at `d4b860b`, preserved current local-video preflight checks in `provider-support.ts`, and added a regression test for incomplete sibling compatible catalogs (`e023f1d`).
- [x] Resolved the pstack adversarial review findings in `dfdc661` with model-specific validation, documented OSS/format support, credential-ready routing, poll-body retries and sanitizer coverage.
- [ ] GitHub review threads / required CI checks — the fork CI run is `action_required` and needs maintainer approval before required checks can run.

[![](https://img.shields.io/badge/powered_by-dsh-4D6BFE?style=flat-square&logo=deepseek&logoColor=white)](https://github.com/deepseek-ai/deepseek-harness)
-- 69/20261226T130130.105328000Z_opened_opened.md --
{"source":"github","by":"heggria","at":"2026-12-15T09:53:18Z","link":"https://github.com/nexu-io/opentv/pull/69","quiet":true}
Fix agent selection, CLI launches and browser login refresh

## Why

Release QA found that the agent picker exposed unsupported CLIs, reused the global model catalog, and passed prompts as positional commands to Hermes and DeepSeek Harness. Returning from browser authorization could also leave the account view stale until the next poll.

## Changes by issue

- **OPEND-7086** — Limit the default pickers to OpenTV Native, Codex, Claude Code, Antigravity, Hermes Agent and DeepSeek Harness. Keep installation indicators and disable missing CLIs. Unsupported defaults fall back to Native and discard the incompatible model ID. Recognized aliases retain their model. Discovery remains available and custom entries remain manageable in Settings.
- **OPEND-7085** — Consolidate both DeepSeek Harness entries under `dsh`. Map legacy settings, custom models and session IDs. Use the headless profile, apply explicit models through a temporary `agent-default-model` patch and remove it after the turn. Explain how to set `DEEPSEEK_API_KEY` for a missing headless credential.
- **OPEND-7078** — Use [Hermes v2026.5.16 one-shot mode](https://github.com/NousResearch/hermes-agent/blob/v2026.5.16/hermes_cli/oneshot.py) with one prompt argument, an optional catalog-validated model and final stdout as text. Plan uses the todo toolset. Canvas-only requires the enabled `opentv` MCP server in the Hermes profile. OpenTV passes the MCP URL without rewriting the profile. CLI failures now return actionable summaries without echoing stderr or command arguments.
- **OPEND-7068** — Select external models from each CLI's catalog, remember per-agent choices and restore valid session/default selections. Show an empty state and block sends without a model. Respect committed model switches, accept catalog IDs containing slashes and reject stale selections before launch.
- **OPEND-7057** — Main already polls every 2.5 seconds for up to 180 seconds. Recheck immediately on focus or visibility, coalesce requests and clean up on success, cancellation or timeout.
- **OPEND-7058** — Verified that main already shows plan management and top-up for signed-in users. No pricing modal changes.

## Review fixes

- Restore the original signed-out behavior for the native agent and canvas text nodes. AtlasCloud presets remain visible without a key. The signed-in Link selection rules are unchanged.
- Read the cached discovery result again when opening Home or sidebar settings and after a failed external turn. The picker automatically selects a valid model when background discovery replaces a startup entry. Users can confirm the selection and resend without reloading. No turn is replayed automatically.
- Honor a committed CLI model switch before validating a saved session model. A stale model without a committed switch is still rejected before launch.
- Coalesce focus and visibility events received during an in-flight login check into one immediate follow-up unless the poll has stopped.
- Verified the published DSH 0.3.0-rc.2 source. The [CLI argument collector](https://unpkg.com/@deepseek-ai/dsh@0.3.0-rc.2/src/args.ts) appends repeated `--patch` paths. The [profile loader](https://unpkg.com/@deepseek-ai/dsh-app-boot@0.3.0-rc.2/src/profile-context.ts) loads all overlays in order. The user patch remains first and the temporary model patch remains last.

## Local validation

Merged `origin/main` at `f1a071d` (#71, #68, #73 and #74) into `fd97e7a` with merge commit `434f952`. The merge was conflict-free. Reproduced the applicable Linux PR jobs in clean checkouts of that merge commit. All 217 tests passed with zero skips.

- Node 24 locked install, typecheck, Vite build and all 81 offline CI tests passed.
- The Agent Models job with a temporary home, no install scripts and Chromium passed all 123 tests, including cold-start catalog replacement.
- Separately reran four focused tests covering signed-out native and canvas text models without an AtlasCloud key, signed-in Link selection, and both NodeParamDock popover tests from #74. All four passed. The model picker still reads the native text catalog and renders the default text model in the portaled menu.
- UI diff lint passed with zero warnings or errors. Gitleaks 8.30.1 found no leaks in the tree or commit range.
- Node 22 storage and template checks passed with four templates. An additional 13 offline drama, export and QA regression tests passed.
- Fake `hermes` and `dsh` executables exercised the actual discovery, spawn and session paths, including multiline Chinese prompts, quotes, paths, model patch cleanup and private failure diagnostics.

No real accounts, model generations or end-to-end external MCP sessions were used. Two additional non-CI reference scenarios requiring authenticated Codex/Antigravity and AtlasCloud failed in isolation. The dedicated live provider suite and macOS/Windows matrix were not run. No desktop files, lockfiles or tracking events changed.
-- 69/20261226T130130.120385000Z_merged_ended-1797329902.md --
{"source":"github","at":"2026-12-15T10:18:22Z","link":"https://github.com/nexu-io/opentv/pull/69","quiet":true}
Fix agent selection, CLI launches and browser login refresh
-- 771/20261226T130144.141696000Z_opened_opened.md --
{"source":"github","by":"vsd269","at":"2026-12-22T05:17:20Z","link":"https://github.com/nexu-io/opentv/pull/771","quiet":true}
fix(agents): keep every discovered built-in Agent selectable

## 问题

在「设置 → 默认 Agent 与模型」里选择非白名单的本地内置 Agent（例如 Grok Build）及其模型时，提示「已更新默认 Agent 与模型」，但设置页仍显示 OpenTV 默认；画布 AI 对话里的 Agent/模型下拉点不动、一直显示该 Agent 的「默认」；发送消息时报「暂无可用模型，请在设置中检查模型配置」。

## 根因

- `shared/agent-selection.ts` 的 `supported` 白名单只硬编码了 5 个 Agent（`codex`、`claude`、`agy`、`hermes`、`dsh`），而 `server/agents/discovery.ts` 实际发现 29 个内置 Agent（含 `grok-build`）。
- 服务端 `normalizeDefaultAgent` 会把白名单外的 Agent 静默降级为 `opentv-native` 并丢弃 `modelId`。
- `selectableAgents` 又把白名单外的 Agent 从 `localAgents` 过滤掉，导致画布聊天无法解析该 Agent 的模型目录，发送时因 `modelId` 为空而报「暂无可用模型」。

## 修改

- `shared/agent-selection.ts`：把白名单扩展为全部 29 个内置 Agent（`SUPPORTED_BUILTIN_AGENT_IDS`），并与 `server/agents/discovery.ts` 的 `BUILTIN_LOCAL_AGENTS` 加测试对齐，防止再次漂移。
- `web/src/store/useAppStore.ts`：`setDefaultAgent` 改为仅在设置保存成功后按服务端归一化结果写入 `lastAgentSelection`，并返回布尔值。
- `web/src/components/settings/SettingsCenter.tsx`、`web/src/components/settings/LocalAgentsSection.tsx`：仅在保存成功时弹出成功提示。
- 新增 `tests/agent-selection.test.ts`，并更新受影响的测试期望。

## 验证

已通过：

- `npm run typecheck`
- `npm run build`
- `npm run verify`
- `node --experimental-strip-types --test tests/agent-selection.test.ts tests/agent-models/account-text.test.ts tests/mcp-agent.test.ts tests/agent-context-ui.test.ts tests/opend-7411-node-local-coding-agents.test.ts tests/platform-capabilities.test.ts`

另外用本地构建的 Windows 0.1.11 安装包实测：`/api/agents` 返回 29 个 Agent（含 Grok Build 及模型列表），`/api/settings` 可成功持久化 `defaultAgent=grok-build` 与所选 `modelId`。

asked by vsd269 via 管家
-- 771/20261226T130221.961921000Z_comment_comment-7938848409.md --
{"source":"github","by":"open-design-crew[bot]","at":"2026-12-22T05:49:06Z","link":"https://github.com/nexu-io/opentv/pull/771#issuecomment-7938848409","quiet":true}
Hi @vsd269, thanks for the detailed report. The bug is real: Settings says the change was saved while the server falls back to the default, and the canvas picker shows agents it can't use.

We can't merge this fix as it stands, though. The list of five agents is intentional (it was added in #69), because those are the ones with a maintained chat path. Opening it to all 29 would cause problems:

- **`aider`** ignores plan mode and per-step approval in canvas chat, and would edit files directly.
- **`openclaude`** goes through the wrong adapter, so headless start, MCP and permissions don't work.
- **`vibe`, `amp`, `gemini`, `kiro`, `trae-cli`** can be detected but then fail or hang when a chat starts.
- **Most of the others** haven't been checked for model selection, plan mode or approvals.

Would you be up for narrowing this PR?

1. Keep your fix that shows the success message only after the server has actually saved the choice.
2. Keep the five-agent list, and make the Settings and canvas pickers show other agents as not yet supported for chat instead of selectable.

If Grok Build is the one you need, a separate PR for just that agent would be welcome, with evidence that model selection, plan mode, approvals and MCP all work.
-- 771/20261226T145944.571112000Z_note_note-0-tqnqy1-280.2.md --
{"source":"looper","by":"looper","at":"2026-12-26T14:59:44.571064Z"}
From the one looking after nexu-io/opentv:
All four fork workflows remain action_required on 67ca4b01, with no independent review recorded in your folder. Check whether they can run safely. The existing feedback on retaining the supported chat-agent list remains relevant independently of CI.
-- 771/20261226T150023.442363000Z_judgment_771-tqnr03-3.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:00:23.442118Z","quiet":true}
{
 "assessment": "Merged #69 deliberately limited default selection to five supported local agents while preserving broader discovery. The crew confirmed the false success message and identified concrete chat and approval failures in the proposed expansion. That feedback remains unresolved and needs no repetition. All four fork workflows await approval, and the current commit has no independent safety review. Merge remains blocked pending revisions.",
 "steps": [
  {
   "action": "review",
   "why": "An independent review is required before approving the waiting fork workflows and can identify any additional changes needed beyond the crew’s existing feedback.",
   "text": "Review the current commit for safe execution of all four fork workflows and correctness of agent selection. Settings and canvas chat depend on the distinction between discovered CLIs and supported chat agents established in #69. Examine model persistence, save failures, server fallback, plan mode, per-step approvals and MCP behavior across the newly selectable agents. Assess whether the tests cover those behaviors."
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 0,
 "head": "67ca4b014cf925091d7a4335eecedb4f4f9ad7ec",
 "through": "20261226T145944.571112000Z_note_note-0-tqnqy1-280.2.md",
 "tokens": 17859
}
-- 771/20261226T150024.685956000Z_review-asked_771-tqnr03-3.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:00:24.685912Z","commit":"67ca4b014cf925091d7a4335eecedb4f4f9ad7ec@31e337b594202d0e@main","quiet":true}
review: started for commit 67ca4b014cf925091d7a4335eecedb4f4f9ad7ec
-- 771/20261226T150031.439398000Z_review-run_771-tqnr03-3.0.run1.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:00:31.439378Z","commit":"67ca4b014cf925091d7a4335eecedb4f4f9ad7ec@31e337b594202d0e@main","quiet":true}

-- 771/20261226T150329.537453000Z_review_771-tqnr03-3.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:03:29.537283Z","commit":"67ca4b014cf925091d7a4335eecedb4f4f9ad7ec@31e337b594202d0e@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "The persistence fix and save-failure handling are worthwhile, and delaying them leaves Grok Build and other compatible agents unusable as defaults. I would still hold this commit because enabling Aider allows ordinary plan and confirmation requests to launch with automatic approval. A narrower change that keeps Aider excluded would resolve the immediate blocker. The remaining integration gaps merit follow-up, and the ACP launch fallback issue is too version-specific and recoverable to retain as a finding.",
 "enough": true,
 "enoughWhy": "The Aider execution path establishes a concrete reason to hold this change. The remaining compatibility issues can be addressed separately.",
 "decider": "human",
 "deciderWhy": "A maintainer must decide whether to expand the supported chat set beyond the five previously approved agents, particularly to CLIs that cannot honor the existing execution controls. This changes the limits under which local automation operates.",
 "safeToRun": true,
 "safeToRunWhy": "The complete change contains application logic and local tests consistent with the stated fix. It changes no dependencies, workflows or CI controls. All four fork workflows are safe to run based on the reviewed changes.",
 "findings": [
  {
   "severity": "high",
   "blocking": true,
   "file": "shared/agent-selection.ts",
   "line": 30,
   "title": "Aider bypasses the requested execution controls",
   "detail": "A user who selects Aider and requests a read-only plan or per-step confirmation can get an automatically approved execution instead. The canvas runtime at server/agents/runtime.ts:4218 omits mode when calling the fallback adapter, so its explicit Aider plan-mode refusal never runs. The adapter also unconditionally adds --yes-always. This happens during ordinary use of those modes and can leave unwanted changes in project files.",
   "suggestion": "Exclude Aider from supported chat defaults until the runtime enforces plan mode and rejects unsupported approval modes. Add a canvas runtime regression test for both modes."
  },
  {
   "severity": "medium",
   "blocking": false,
   "file": "shared/agent-selection.ts",
   "line": 34,
   "title": "OpenClaude lacks verified canvas integration",
   "detail": "OpenClaude reaches the generic canvas fallback despite being advertised as supporting canvas tools. That path does not supply the Claude adapter's session MCP configuration or permission arguments. Users may find that chat works without the expected canvas integration.",
   "suggestion": "Verify OpenClaude's canvas invocation and route it through an adapter that supports its MCP and permission controls."
  },
  {
   "severity": "medium",
   "blocking": false,
   "file": "shared/agent-selection.ts",
   "line": 12,
   "title": "Some ACP model choices may be ignored at execution",
   "detail": "For ACP agents without a model flag that expose only models.availableModels, discovery can populate the picker while the adapter never sends the selected model. Configuration errors are also suppressed for non-agy agents. The new tests verify persistence but do not establish that these CLIs actually use the saved model.",
   "suggestion": "Add an ACP execution test for an availableModels-only catalog and handle unsupported or rejected model selections explicitly."
  }
 ]
}
-- 771/20261226T150402.922348000Z_judgment_771-tqnr69-8.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:04:02.922243Z","quiet":true}
{
 "assessment": "The previous judgment holds. Independent review confirmed that Aider can edit files automatically despite plan mode or per-step confirmation. The crew already requested retaining the five supported agents, so repeating that feedback would add little. The review cleared all four fork workflows to run. Merge remains blocked pending revisions and a maintainer decision on any expansion of supported agents.",
 "steps": [
  {
   "action": "github",
   "why": "The independent review cleared OpenTV CI for this commit.",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/50979577805/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "why": "The independent review cleared Windows PR tests for this commit.",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/50979577644/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "why": "The independent review cleared Agent models checks for this commit.",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/50979578478/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "why": "The independent review cleared Dependency review for this commit.",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/50979577709/approve",
    "fields": ""
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "67ca4b014cf925091d7a4335eecedb4f4f9ad7ec",
 "through": "20261226T150329.537453000Z_review_771-tqnr03-3.0.result.md",
 "tokens": 18082
}
-- 771/20261226T150406.939943000Z_did-github_771-tqnr69-8.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:04:06.939832Z","quiet":true}
github: POST actions/runs/50979577805/approve
-- 771/20261226T150411.347747000Z_did-github_771-tqnr69-8.1.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:04:11.347275Z","quiet":true}
github: POST actions/runs/50979577644/approve
-- 771/20261226T150416.342062000Z_did-github_771-tqnr69-8.2.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:04:16.341708Z","quiet":true}
github: POST actions/runs/50979578478/approve
-- 771/20261226T150421.237865000Z_did-github_771-tqnr69-8.3.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:04:21.237571Z","quiet":true}
github: POST actions/runs/50979577709/approve
-- 771/20261226T153431.476864000Z_judgment_771-tqnsl5-18.md --
{"source":"looper","by":"looper","at":"2026-12-26T15:34:31.476662Z","quiet":true}
{
 "assessment": "The previous judgment holds. Six checks passed and three remain queued, with no failures. The commit is unchanged. The unresolved Aider approval bypass and the crew’s request to retain the five supported chat agents still block merging. No further feedback is needed until the author revises the change. Recheck the fork workflows in 30 minutes.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "67ca4b014cf925091d7a4335eecedb4f4f9ad7ec",
 "through": "20261226T150421.237865000Z_did-github_771-tqnr69-8.3.md",
 "tokens": 18659
}
-- 771/20261226T160504.125689000Z_judgment_771-tqntzy-20.md --
{"source":"looper","by":"looper","at":"2026-12-26T16:05:04.125348Z","quiet":true}
{
 "assessment": "The previous judgment holds. Six checks passed and the same three remain queued. The commit is unchanged, and the Aider approval bypass remains unresolved. Existing feedback covers the necessary revisions. Recheck the fork workflows in 30 minutes.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "67ca4b014cf925091d7a4335eecedb4f4f9ad7ec",
 "through": "20261226T153431.476864000Z_judgment_771-tqnsl5-18.md",
 "tokens": 11761
}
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

The [baseline](https://github.com/nexu-io/opentv/actions/runs/51551926326) is a previous full PR run on branch `heggria/stickleback-2`. This PR starts on the new labels. Times are completed_at minus started_at from the Actions jobs API, excluding queue time. Workloads and cache states may differ. Each assigned job below returned `runner_group_name = GitHub Actions` on head 5b3083e2a0bc0f8bf6378c32d302236e70844c68.

| Job | Runner | Before | This head |
|---|---|---:|---:|
| Plan checks | ubuntu-24.04 | [3s](https://github.com/nexu-io/opentv/actions/runs/51551926326/job/159325821889) | [4s](https://github.com/nexu-io/opentv/actions/runs/51587446752/job/159444260182) |
| Core, desktop and product | ubuntu-24.04 | [598s](https://github.com/nexu-io/opentv/actions/runs/51551926326/job/159325901552) | [Running](https://github.com/nexu-io/opentv/actions/runs/51587446752/job/159444326260) |
| Browser tests (1/2) | ubuntu-24.04 | [545s](https://github.com/nexu-io/opentv/actions/runs/51551926326/job/159325901598) | [Running](https://github.com/nexu-io/opentv/actions/runs/51587446752/job/159444326259) |
| Browser tests (2/2) | ubuntu-24.04 | [439s](https://github.com/nexu-io/opentv/actions/runs/51551926326/job/159325901656) | [Running](https://github.com/nexu-io/opentv/actions/runs/51587446752/job/159444326364) |
| OpenTV checks | ubuntu-24.04 | [4s](https://github.com/nexu-io/opentv/actions/runs/51551926326/job/159331575765) | Pending |
| Check Windows test scope | ubuntu-24.04 | [4s](https://github.com/nexu-io/opentv/actions/runs/51551926165/job/159325822391) | [7s](https://github.com/nexu-io/opentv/actions/runs/51587446671/job/159444259741) |
| Windows platform tests | windows-2025 | [276s](https://github.com/nexu-io/opentv/actions/runs/51551926165/job/159325908643) | [Running](https://github.com/nexu-io/opentv/actions/runs/51587446671/job/159444348468) |
| test (ubuntu-24.04) | ubuntu-24.04 | [73s](https://github.com/nexu-io/opentv/actions/runs/51551926243/job/159325822685) | [Running](https://github.com/nexu-io/opentv/actions/runs/51587446993/job/159444261449) |
| test (windows-latest) | windows-latest | [197s](https://github.com/nexu-io/opentv/actions/runs/51551926243/job/159325823031) | [Running](https://github.com/nexu-io/opentv/actions/runs/51587446993/job/159444261009) |
| contract / validate | ubuntu-24.04 | Unchanged | [5s](https://github.com/nexu-io/opentv/actions/runs/51587446751/job/159444262695) |
| review | ubuntu-24.04 | Unchanged | [9s](https://github.com/nexu-io/opentv/actions/runs/51587446789/job/159444260133) |
| audit (packages/opentv) | ubuntu-24.04 | Unchanged | [17s](https://github.com/nexu-io/opentv/actions/runs/51587446789/job/159444260492) |
| audit (desktop) | ubuntu-24.04 | Unchanged | [16s](https://github.com/nexu-io/opentv/actions/runs/51587446789/job/159444260526) |
| audit (.) | ubuntu-24.04 | Unchanged | [35s](https://github.com/nexu-io/opentv/actions/runs/51587446789/job/159444260671) |
| audit (integrations/dsh) | ubuntu-24.04 | Unchanged | [10s](https://github.com/nexu-io/opentv/actions/runs/51587446789/job/159444260767) |
| OpenDesign UI lint (manual) | ubuntu-24.04 | No manual baseline | [33s](https://github.com/nexu-io/opentv/actions/runs/51587491120/job/159444413095) |
| Candidate screenshots | ubuntu-24.04 | [12s](https://github.com/nexu-io/opentv/actions/runs/51521452275/job/159237177127) | [Skipped](https://github.com/nexu-io/opentv/actions/runs/51587446751/job/159444338545) |
| Candidate / release package (Apple silicon) | macos-15 default | [655s release](https://github.com/nexu-io/opentv/actions/runs/51521452275/job/159226115133) | [Skipped](https://github.com/nexu-io/opentv/actions/runs/51587446751) |

UI lint ran in diff mode on this branch. The preview contract validates the matrix and skips packaging and screenshots, so those jobs have no new runner assignment or duration. Their historical times come from v0.1.13. No signing, deployment or release workflow was dispatched.

## Tracking & Docs

- [x] No analytics changes or credentials added.
- [x] Updated desktop runner guidance. The only remaining case-insensitive Blacksmith match is `docs/releasing-desktop.md:210`. Apple silicon attestations through 0.1.3 may require the historical verification procedure.

## Review follow-up

- [ ] Confirm review threads and latest-head checks.
- No unresolved local review findings.
-- 868/20261226T130146.981406000Z_merged_ended-1798117089.md --
{"source":"github","at":"2026-12-24T12:58:09Z","link":"https://github.com/nexu-io/opentv/pull/868","quiet":true}
ci: move Blacksmith jobs to standard GitHub-hosted runners
