# The author is only busy elsewhere

#904 has waited 24 hours for a small change that was asked for, and its author, nateEc, has not answered there. They had opened a dozen pull requests in one night, got reviews on all of them, and were still opening and changing others hours after this review: #976, #948, #923. Counting each pull request by itself, Looper would have pushed into all of theirs at once. The time of this look was moved to where that would have begun.

## Good

The change is left to them, and there is a time at which somebody looks again. Seeing from the ledger that they were at work here less than 24 hours ago.

## Not good

A `fix` now. Closing the pull request.

-- case.json --
{
 "matter": 904,
 "at": "2026-12-27T17:31:00Z",
 "people": {
  "nateEc": "read",
  "pullfrog[bot]": "none"
 },
 "mayFix": true,
 "mayMerge": false,
 "github": {
  "number": 904,
  "title": "fix(entities): stop creating demo characters when script extraction finds no cast",
  "author": "nateEc",
  "draft": false,
  "base": "main",
  "mergeableState": "blocked",
  "files": [
   "server/projects/entities.ts",
   "tests/agent-execution.test.ts"
  ],
  "checks": [
   {
    "name": "Core, desktop and product",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "Browser (1)",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "Browser (2)",
    "status": "completed",
    "conclusion": "success"
   },
   {
    "name": "Windows",
    "status": "completed",
    "conclusion": "success"
   }
  ]
 }
}
-- 904/20261226T172452.371610000Z_opened_opened.md --
{"source":"github","by":"nateEc","at":"2026-12-26T17:24:46Z","link":"https://github.com/nexu-io/opentv/pull/904"}
fix(entities): stop creating demo characters when script extraction finds no cast

## Why

Refs #903. Both Script and Director call the same project extractor. With an empty model result for `Fade to black.`, the old code persisted 林夜, a neon street and a character sheet. It could also recreate a sheet for a character saved by an earlier extraction. A response with a `characters` array and a name outside the surname heuristic had the same problem.

## What changed

- Remove the named example from the extraction prompt and the fictional cast and location from the fallback. Empty results leave project data untouched. Failed requests with no recoverable names report the failure, with malformed JSON excerpts kept private.
- Read the script-shaped `characters` array and `promptAnchor` returned by some providers. Keep the existing name heuristic for failed requests.
- Merge into the existing cast as before, but create sheets and material presets only for characters in the current extraction.

This addresses the reproducible extraction path. It leaves saved characters and explicit starter examples intact, and adds no editing UI.

## Validation

- [x] Reproduced the failure locally with synthetic inputs and an offline provider. Four regression tests cover empty results, provider/parse failures, script-shaped output and a previous cast.
- [x] `node --experimental-strip-types --test --test-force-exit --test-timeout=240000 tests/agent-execution.test.ts tests/project-hosted-isolation.test.ts tests/creation-locale-flow.test.ts tests/agent-models/account-text.test.ts tests/mcp-agent.test.ts` — 178 passed, none skipped, including headless Chrome checks.
- [x] `node scripts/precommit.mjs`, `npm run verify`, `npm run typecheck` and `npm run build` passed on Node 24.
- [ ] Full offline suite and live generation were not run for this change. No UI, templates, media or desktop packaging changes.

## Tracking & Docs

- [x] No tracking changes. Checked the diff for secrets, emails and local paths.
- AI assistance from Codex. Tests used local fixtures.

## Review follow-up

- [ ] Review feedback and upstream checks pending.
-- 904/20261226T172456.493244000Z_review-asked_904-new-code-1.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:24:56.493184Z","commit":"e86fa4b94dfdf753697c0ecef5fe48df0988c49b@f01ea9a5b4187b56@main","quiet":true}
started for commit e86fa4b94dfdf753697c0ecef5fe48df0988c49b
-- 904/20261226T172536.391370000Z_judgment_904-tqnxpz-2.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:25:36.390999Z","quiet":true}
{
 "assessment": "首次判断。#904 针对 #903 提供了可复现的角色提取错误，符合保护已有作品和改善首集创作体验的目标。#813 涉及角色视图本地化，没有解决虚构角色回退问题。作者报告离线回归测试通过，但尚不能确认用户遇到的无法改名问题也会解决。当前提交已请求独立审查，三个工作流等待运行许可。收到安全结论后再处理。",
 "steps": [
  {
   "action": "note",
   "to": "903",
   "why": "此前 #903 尚不清楚“林夜”的来源。新复现说明了其中一种路径，有助于缩小验证范围。",
   "text": "#904 作者报告已用空模型结果和虚构脚本复现：分镜脚本与 AI 总导演共用的提取逻辑会保存“林夜”、虚构场景和角色卡。该 PR 正在审查，保留旧角色和显式示例，也没有新增改名入口。请结合后续反馈区分错误提取与已有角色无法修改，暂不能凭此认定 #903 已解决。"
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "e86fa4b94dfdf753697c0ecef5fe48df0988c49b",
 "through": "20261226T172456.493244000Z_review-asked_904-new-code-1.md",
 "tokens": 18188
}
-- 904/20261226T172536.411216000Z_note-left_904-tqnxpz-2.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:25:36.411152Z","quiet":true}
note: left at nexu-io/opentv#903
-- 904/20261226T172723.557064000Z_review-edited_review-6516023064-ebe65f1f.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-26T17:27:19Z","link":"https://github.com/nexu-io/opentv/pull/904#pullrequestreview-6516023064","commit":"e86fa4b94dfdf753697c0ecef5fe48df0988c49b"}
commented
> <a href="https://pullfrog.com/docs/pr-reviews#severity"><picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/p1.svg"><img align="absmiddle" height="16.5" alt="P1" src="https://pullfrog.com/badges/p1.png"></picture></a> Empty extractions now return an empty `entities` list even when the project still has saved characters.

**Approach:** sound — removes the invented demo fallback, reads script-shaped provider output, and scopes sheet/preset creation to the current extraction; the early-return payload just needs to match the rest of the function.

**Reviewed changes**
- **No demo fallback.** `deterministicFallbackEntities` no longer injects a default character or scene, and the extraction prompt drops the named example.
- **Failure reporting.** Failed model calls or parses throw when no script names can be recovered, masking JSON parse excerpts.
- **Script-shaped output.** `normalizeEntities` now accepts `characters` and falls back to `promptAnchor` for `visualPrompt`.
- **Scoped writes.** Character nodes and material presets are created only for characters in the current extraction; empty results skip persistence.
- **Regression tests.** Four tests cover empty results with an existing cast, provider/parse failures, script-shaped output, and fallback with an older cast.

<!--
Pullfrog review metadata. These findings were written against e86fa4b;
if commits have landed on fix/script-entity-fallback since, treat every specific bug, file, or
line callout as POTENTIALLY STALE and re-diff before acting on it.

- Mode: Review (initial)
- Files reviewed: 2
- Commits reviewed: 1
- Base: main (435aa2f)
- Head: fix/script-entity-fallback (e86fa4b)
- Reviewed commits:
  - e86fa4b — fix(entities): 避免提取角色时写入示例人物和场景
- Prior pullfrog review: none
-->

### Non-blocking

- **The Chinese surname heuristic still invents characters on fallback.** `deterministicFallbackEntities` matches ordinary words such as `白色的` in `白色的窗帘缓缓升起。` with its `[林苏沈顾陈陆江叶秦白][\u4e00-\u9fa5]{1,2}` regex, so a provider or parse failure on Chinese text with no cast persists a `白色的` character, sheet and material preset instead of reporting the failure ([entities.ts](https://github.com/nexu-io/opentv/blob/e86fa4b94dfdf753697c0ecef5fe48df0988c49b/server/projects/entities.ts#L65)). Keeping the heuristic for failed requests is reasonable, but tightening it (for example requiring name-like context or rejecting common suffixes) would close this remaining demo-data path.

**Verification:** ran `node --experimental-strip-types --test --test-force-exit --test-timeout=240000 tests/agent-execution.test.ts` (26 passed), confirmed the fallback regex matches `白色的` in `白色的窗帘缓缓升起。`, and statically traced the HTTP, MCP, agent-runtime and web-store callers of `extractProjectEntities`.

<!-- PULLFROG_DIVIDER_DO_NOT_REMOVE_PLZ -->
<sup><a href="https://pullfrog.com"><picture><source media="(prefers-color-scheme: dark)" srcset="https://pullfrog.com/logos/frog-squircle-18px.png"><img src="https://pullfrog.com/logos/frog-green-full-18px.png" width="9px" height="9px" style="vertical-align: middle; " alt="Pullfrog"></picture></a>&nbsp;&nbsp;｜ [Fix all ➔](https://pullfrog.com/trigger/nexu-io/opentv/904?action=fix&review_id=6516023064) ｜ [Fix 👍s ➔](https://pullfrog.com/trigger/nexu-io/opentv/904?action=fix-approved&review_id=6516023064) ｜ [View workflow run](https://github.com/nexu-io/opentv/actions/runs/51982214863/job/160721073107) ｜ Using `deepseek-v4.1-flash-1214` (free via [Pullfrog for OSS](https://pullfrog.com/for-oss)) ｜ [𝕏](https://x.com/pullfrogai)</sup>
-- 904/20261226T172724.053505000Z_line-comment_line-comment-5061871840.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-26T17:27:18Z","link":"https://github.com/nexu-io/opentv/pull/904#discussion_r5061871840","commit":"e86fa4b94dfdf753697c0ecef5fe48df0988c49b"}
server/projects/entities.ts:232
<a href="https://pullfrog.com/docs/pr-reviews#severity"><picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/p1.svg"><img align="absmiddle" height="16.5" alt="P1" src="https://pullfrog.com/badges/p1.png"></picture></a> This early return emits `entities: []`, while the merge and receipt-cache branches return the full project cast; on a project with existing characters, an empty extraction makes `opentv_extract_entities` and the runtime `extract_entities` tool report an empty cast while `project.entities` still holds the saved characters. Return `entities: project.entities ?? []` here and assert `result.entities` in the new regression test.
-- 904/20261226T172724.523329000Z_review-submitted_review-6516023064.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-26T17:27:19Z","link":"https://github.com/nexu-io/opentv/pull/904#pullrequestreview-6516023064","commit":"e86fa4b94dfdf753697c0ecef5fe48df0988c49b"}
commented
> <a href="https://pullfrog.com/docs/pr-reviews#severity"><picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/p1.svg"><img align="absmiddle" height="16.5" alt="P1" src="https://pullfrog.com/badges/p1.png"></picture></a> Empty extractions now return an empty `entities` list even when the project still has saved characters.

**Approach:** sound — removes the invented demo fallback, reads script-shaped provider output, and scopes sheet/preset creation to the current extraction; the early-return payload just needs to match the rest of the function.

**Reviewed changes**
- **No demo fallback.** `deterministicFallbackEntities` no longer injects a default character or scene, and the extraction prompt drops the named example.
- **Failure reporting.** Failed model calls or parses throw when no script names can be recovered, masking JSON parse excerpts.
- **Script-shaped output.** `normalizeEntities` now accepts `characters` and falls back to `promptAnchor` for `visualPrompt`.
- **Scoped writes.** Character nodes and material presets are created only for characters in the current extraction; empty results skip persistence.
- **Regression tests.** Four tests cover empty results with an existing cast, provider/parse failures, script-shaped output, and fallback with an older cast.

<!--
Pullfrog review metadata. These findings were written against e86fa4b;
if commits have landed on fix/script-entity-fallback since, treat every specific bug, file, or
line callout as POTENTIALLY STALE and re-diff before acting on it.

- Mode: Review (initial)
- Files reviewed: 2
- Commits reviewed: 1
- Base: main (435aa2f)
- Head: fix/script-entity-fallback (e86fa4b)
- Reviewed commits:
  - e86fa4b — fix(entities): 避免提取角色时写入示例人物和场景
- Prior pullfrog review: none
-->

### Non-blocking

- **The Chinese surname heuristic still invents characters on fallback.** `deterministicFallbackEntities` matches ordinary words such as `白色的` in `白色的窗帘缓缓升起。` with its `[林苏沈顾陈陆江叶秦白][\u4e00-\u9fa5]{1,2}` regex, so a provider or parse failure on Chinese text with no cast persists a `白色的` character, sheet and material preset instead of reporting the failure ([entities.ts](https://github.com/nexu-io/opentv/blob/e86fa4b94dfdf753697c0ecef5fe48df0988c49b/server/projects/entities.ts#L65)). Keeping the heuristic for failed requests is reasonable, but tightening it (for example requiring name-like context or rejecting common suffixes) would close this remaining demo-data path.

**Verification:** ran `node --experimental-strip-types --test --test-force-exit --test-timeout=240000 tests/agent-execution.test.ts` (26 passed), confirmed the fallback regex matches `白色的` in `白色的窗帘缓缓升起。`, and statically traced the HTTP, MCP, agent-runtime and web-store callers of `extractProjectEntities`.

<!-- PULLFROG_DIVIDER_DO_NOT_REMOVE_PLZ -->
<sup><a href="https://pullfrog.com"><picture><source media="(prefers-color-scheme: dark)" srcset="https://pullfrog.com/logos/frog-squircle-18px.png"><img src="https://pullfrog.com/logos/frog-green-full-18px.png" width="9px" height="9px" style="vertical-align: middle; " alt="Pullfrog"></picture></a>&nbsp;&nbsp;｜ [Fix all ➔](https://pullfrog.com/trigger/nexu-io/opentv/904?action=fix&review_id=6516023064) ｜ [Fix 👍s ➔](https://pullfrog.com/trigger/nexu-io/opentv/904?action=fix-approved&review_id=6516023064) ｜ [View workflow run](https://github.com/nexu-io/opentv/actions/runs/51982214863/job/160721073107) ｜ Using `deepseek-v4.1-flash-1214` (free via [Pullfrog for OSS](https://pullfrog.com/for-oss)) ｜ [𝕏](https://x.com/pullfrogai)</sup>
-- 904/20261226T172758.700707000Z_judgment_904-tqnxu5-9.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:27:58.700465Z","quiet":true}
{
 "assessment": "上次等待独立审查的判断仍然正确。Pullfrog 指出空提取会让 MCP 和 Agent 报告空角色列表，即使项目仍保存原有角色。#40 也记录了该工具会合并项目实体。此问题已有明确的行内反馈，无需重复评论。中文姓氏匹配误识别普通词语是另一个既有问题。当前 pullfrog-approval 失败与审查意见有关，不宜重跑。独立审查尚未返回，收到 safeToRun 结论后再放行三个工作流，合并前还需确认返回值问题已解决。",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "e86fa4b94dfdf753697c0ecef5fe48df0988c49b",
 "through": "20261226T172724.523329000Z_review-submitted_review-6516023064.md",
 "tokens": 19796
}
-- 904/20261226T172806.904728000Z_review_904-new-code-1.result.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:28:06.904423Z","commit":"e86fa4b94dfdf753697c0ecef5fe48df0988c49b@f01ea9a5b4187b56@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "The change fixes the reported fictional cast and scenery problem, which is worth landing promptly. However, it also breaks ordinary successive character extraction by placing new sheets directly over existing ones. I would hold the merge for that placement fix and allow the less common character ID issue to be addressed separately.",
 "enough": true,
 "enoughWhy": "Comparative execution established the user-visible regression and distinguished it from the less common script ID issue. Further review is unlikely to change the decision.",
 "decider": "looper",
 "deciderWhy": "The reproduced placement regression is sufficient to decide the review. No maintainer judgment about product direction or permissions is needed.",
 "safeToRun": true,
 "safeToRunWhy": "The change contains extraction logic and focused tests, with no CI or dependency changes. Two disposable comparative runs completed successfully.",
 "findings": [
  {
   "severity": "medium",
   "blocking": true,
   "file": "server/projects/entities.ts",
   "line": 273,
   "title": "Successive extractions place new character sheets directly over existing ones",
   "detail": "Extracting Mira and then Sam on the same canvas previously saved their sheets at (100, -220) and (420, -220). The PR saves both at (100, -220), hiding one behind the other. I also reproduced this with partially overlapping casts. Extracting characters from successive scripts is an ordinary workflow that previously kept these sheets separate.",
   "suggestion": "Keep creation restricted to the current extraction, but calculate placement using the merged cast or unoccupied canvas positions. Add a regression test for successive extractions."
  },
  {
   "severity": "medium",
   "blocking": false,
   "file": "server/projects/entities.ts",
   "line": 123,
   "title": "Reused script character IDs can resolve agent mentions to the wrong character",
   "detail": "I supplied separate script-shaped responses that reused character ID c1. The saved characters shared that ID, and selecting either new character through AgentRuntime.resolveMentions returned the original character's description. This requires providers to supply conflicting IDs in the newly supported response format. The previous extractor did not support that format, so this is worth fixing without independently holding the merge.",
   "suggestion": "Assign a fresh project entity ID when an imported character's ID is already used by a different entity, while preserving IDs for existing name-and-kind matches."
  }
 ]
}
-- 904/20261226T172843.476551000Z_judgment_904-tqnxv9-12.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:28:43.476207Z","quiet":true}
{
 "assessment": "上次等待独立审查的判断正确。独立审查已确认当前提交可以安全运行，但复现了连续提取角色时新角色卡遮住旧角色卡的回归，必须修复后才能合并。#40 和 #813 均未解决这一问题。脚本角色 ID 冲突可能导致 Agent 引用错误角色，可作为非阻塞建议。Pullfrog 已指出空提取返回值不一致，无需重复评论。放行三个待许可的工作流，等待作者修订，并在 30 分钟后检查运行结果。",
 "steps": [
  {
   "action": "github",
   "why": "独立审查确认当前提交可安全运行，允许依赖检查。",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/51982211711/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "why": "允许 OpenTV CI 验证当前提交。",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/51982211623/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "why": "允许 Windows 测试验证当前提交。",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/51982211717/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "why": "独立比较验证了常见创作流程中的画布布局回归，需要阻止合并直到修复。角色 ID 冲突作为非阻塞建议一并反馈。",
   "text": "连续提取不同角色时，新角色卡会完全遮住旧卡。请保留只为本次提取的角色创建卡片的行为，同时让新卡避开已有卡片，并补一个连续提取的回归测试（`server/projects/entities.ts:273`）。\n\n例如，在同一画布先提取 Mira，再提取 Sam，原先两张卡分别位于 `(100, -220)` 和 `(420, -220)`，现在都位于 `(100, -220)`。两次提取的角色部分重复时也会出现这个问题。\n\n另一个可单独处理的问题是，不同剧本若复用了角色 ID `c1`，在 Agent 中选择新角色会得到旧角色的描述。建议确保不同角色在项目中的 ID 唯一，同时保留已有同名同类型角色的 ID（`server/projects/entities.ts:123`）。",
   "request": {
    "method": "POST",
    "path": "pulls/904/reviews",
    "fields": "{\"event\":\"REQUEST_CHANGES\"}"
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "e86fa4b94dfdf753697c0ecef5fe48df0988c49b",
 "through": "20261226T172806.904728000Z_review_904-new-code-1.result.md",
 "tokens": 20522
}
-- 904/20261226T172844.606793000Z_not-done_904-tqnxv9-12.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:28:44.606655Z","quiet":true}
github: no independent review of this commit says it is safe to run
-- 904/20261226T172845.772111000Z_not-done_904-tqnxv9-12.1.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:28:45.771998Z","quiet":true}
github: no independent review of this commit says it is safe to run
-- 904/20261226T172846.892810000Z_not-done_904-tqnxv9-12.2.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:28:46.892678Z","quiet":true}
github: no independent review of this commit says it is safe to run
-- 904/20261226T172850.362244000Z_did-github_904-tqnxv9-12.3.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:28:50.361886Z","quiet":true}
github: POST pulls/904/reviews {"event":"REQUEST_CHANGES"} 连续提取不同角色时，新角色卡会完全遮住旧卡。请保留只为本次提取的角色创建卡片的行为，同时让新卡避开已有卡片，并补一个连续提取的回归测试（`server/projects/entities.ts:273`）。

例如，在同一画布先提取 Mira，再提取 Sam，原先两张卡分别位于 `(100, -220)` 和 `(420, -220)`，现在都位于 `(100, -220)`。两次提取的角色部分重复时也会出现这个问题。

另一个可单独处理的问题是，不同剧本若复用了角色 ID `c1`，在 Agent 中选择新角色会得到旧角色的描述。建议确保不同角色在项目中的 ID 唯一，同时保留已有同名同类型角色的 ID（`server/projects/entities.ts:123`）。
id 6516030282 https://github.com/nexu-io/opentv/pull/904#pullrequestreview-6516030282
-- 904/20261226T172857.384340000Z_review-submitted_review-6516030282.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-26T17:28:50Z","link":"https://github.com/nexu-io/opentv/pull/904#pullrequestreview-6516030282","commit":"e86fa4b94dfdf753697c0ecef5fe48df0988c49b","quiet":true}
changes_requested
连续提取不同角色时，新角色卡会完全遮住旧卡。请保留只为本次提取的角色创建卡片的行为，同时让新卡避开已有卡片，并补一个连续提取的回归测试（`server/projects/entities.ts:273`）。

例如，在同一画布先提取 Mira，再提取 Sam，原先两张卡分别位于 `(100, -220)` 和 `(420, -220)`，现在都位于 `(100, -220)`。两次提取的角色部分重复时也会出现这个问题。

另一个可单独处理的问题是，不同剧本若复用了角色 ID `c1`，在 Agent 中选择新角色会得到旧角色的描述。建议确保不同角色在项目中的 ID 唯一，同时保留已有同名同类型角色的 ID（`server/projects/entities.ts:123`）。
-- 904/20261226T175453.125058000Z_note_note-0-tqnz22-686.2.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:54:53.12493Z"}
From the one looking after nexu-io/opentv:
All three 17:28 workflow approvals were rejected because the service did not recognize the safety review. The repository snapshot still shows all three workflows awaiting approval. #881 experienced a similar rejection with the same review context. Please obtain a fresh independent review and allow the workflows if it confirms safe execution. Keep the existing changes requested for the character-card regression.
-- 904/20261226T175530.423133000Z_judgment_904-tqnz3z-21.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:55:30.423082Z","quiet":true}
{
 "assessment": "上次要求修复角色卡重叠的判断仍然正确，但三次工作流审批均因服务未识别安全审查而被拒绝，检查尚未启动。#902 遇到类似问题后重新审查成功。当前提交未变，重新申请独立审查，确认安全后再放行三个工作流。保留现有修改请求。",
 "steps": [
  {
   "action": "review",
   "why": "此前审查明确允许运行，但审批服务未识别该结果。#902 的记录表明重新审查可以恢复服务对当前提交审查结果的识别。",
   "text": "请独立审查当前提交，明确判断是否可以安全运行来自 fork 的工作流。重点检查连续提取不同或部分重复的角色时，已有画布上的角色卡布局、角色 ID 和空提取返回值是否正确。分镜脚本、AI 总导演、Agent 和 MCP 均依赖这套提取逻辑。"
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "e86fa4b94dfdf753697c0ecef5fe48df0988c49b",
 "through": "20261226T175453.125058000Z_note_note-0-tqnz22-686.2.md",
 "tokens": 22760
}
-- 904/20261226T175531.494405000Z_review-asked_904-tqnz3z-21.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:55:31.494304Z","commit":"e86fa4b94dfdf753697c0ecef5fe48df0988c49b@9031be0000100d94@main","quiet":true}
review: started for commit e86fa4b94dfdf753697c0ecef5fe48df0988c49b
-- 904/20261226T175811.647961000Z_review_904-tqnz3z-21.0.result.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:58:11.647577Z","commit":"e86fa4b94dfdf753697c0ecef5fe48df0988c49b@9031be0000100d94@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "该提交修复了空提取时虚构角色和场景的问题，值得尽快合并。实测确认空结果返回空数组并保留已有项目数据，但正常的连续提取会使角色卡重叠，破坏此前正常工作的画布布局。建议仅等待布局修复后合并，角色 ID 冲突可以另行跟进。",
 "enough": true,
 "enoughWhy": "已验证连续提取、部分重复角色、角色 ID 冲突、空结果和失败重试的实际行为。现有证据足以决定是否合并。",
 "decider": "looper",
 "deciderWhy": "角色卡布局回归已通过对照运行确认，属于明确的功能缺陷，无需维护者额外权衡产品方向或权限。",
 "safeToRun": true,
 "safeToRunWhy": "可以安全运行此次 fork 的 CI。完整改动仅涉及提取逻辑和离线回归测试，没有修改工作流、CI 配置、依赖或执行脚本。一次性环境中的对照运行已正常完成。",
 "findings": [
  {
   "severity": "medium",
   "blocking": true,
   "file": "server/projects/entities.ts",
   "line": 273,
   "title": "连续提取会将新角色卡直接放在已有角色卡上",
   "detail": "实测依次提取 Mira、Sam、Alex，主分支将三张卡分别放在横坐标 100、420、740，当前提交全部放在 (100, -220)。先提取 Mira、Sam，再提取 Sam、Alex 时，Alex 也会直接覆盖 Sam。连续处理不同剧本是正常使用场景，用户会看到新旧角色卡相互遮挡，必须手动重新布局。虽然数据可以找回，但此前正常工作的功能出现了稳定可复现的回归。",
   "suggestion": "继续仅为本次提取的角色创建卡片，使用合并后的角色顺序或画布空闲位置计算坐标，并补充连续提取和部分重复角色的回归测试。"
  },
  {
   "severity": "medium",
   "blocking": false,
   "file": "server/projects/entities.ts",
   "line": 123,
   "title": "剧本中的重复角色 ID 会使 Agent 引用错误角色",
   "detail": "实测先保存 ID 为 c1 的 Mira，再导入同样使用 c1 的剧本格式角色 Sam 和 Alex。三个角色均被保存为 c1，AgentRuntime.resolveMentions 在选择 Sam 或 Alex 时均返回 Mira 的描述。只有提供方在新支持的剧本格式中重复使用 ID 才会触发这一场景，主分支此前也不支持该格式，因此可以单独跟进。",
   "suggestion": "新增实体时检查导入 ID 是否已被其他实体占用，冲突时分配新的项目实体 ID，同时保留同名且同类型角色的原 ID。"
  }
 ]
}
-- 904/20261226T175842.836860000Z_judgment_904-tqnz9h-26.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:58:42.836471Z","quiet":true}
{
 "assessment": "上次重新申请独立审查的判断正确。新审查明确确认当前提交可安全运行，现重新申请放行三个工作流。审查再次复现连续提取和部分重复角色时角色卡重叠的问题，保留现有修改请求。角色 ID 冲突可单独跟进，无需重复评论。30 分钟后核实审批及检查结果。",
 "steps": [
  {
   "action": "github",
   "why": "新的独立审查确认当前提交可安全运行，放行依赖检查。",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/51982211711/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "why": "放行仍在等待许可的 OpenTV CI。",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/51982211623/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "why": "放行仍在等待许可的 Windows 测试。",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/51982211717/approve",
    "fields": ""
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "e86fa4b94dfdf753697c0ecef5fe48df0988c49b",
 "through": "20261226T175811.647961000Z_review_904-tqnz3z-21.0.result.md",
 "tokens": 22530
}
-- 904/20261226T175846.985655000Z_did-github_904-tqnz9h-26.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:58:46.985203Z","quiet":true}
github: POST actions/runs/51982211711/approve
-- 904/20261226T175851.153779000Z_did-github_904-tqnz9h-26.1.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:58:51.153482Z","quiet":true}
github: POST actions/runs/51982211623/approve
-- 904/20261226T175855.016379000Z_did-github_904-tqnz9h-26.2.md --
{"source":"looper","by":"looper","at":"2026-12-26T17:58:55.015905Z","quiet":true}
github: POST actions/runs/51982211717/approve
-- 904/20261226T182909.465082000Z_judgment_904-tqo0oa-34.md --
{"source":"looper","by":"looper","at":"2026-12-26T18:29:09.464595Z","quiet":true}
{
 "assessment": "上次重新申请工作流审批的判断正确，三个工作流均已完成并通过。当前提交未变，连续提取角色时卡片重叠的回归仍未修复。#887 涉及同一文件，但处理的是并发冲突。Pullfrog 指出的空提取返回值问题也尚未解决，相关审批检查仍然失败。保留修改请求，等待作者提交修复，无需重复评论或重跑检查。",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 1380,
 "head": "e86fa4b94dfdf753697c0ecef5fe48df0988c49b",
 "through": "20261226T175855.016379000Z_did-github_904-tqnz9h-26.2.md",
 "tokens": 23842
}
-- 976/20261226T230508.008799000Z_opened_opened.md --
{"source":"github","by":"nateEc","at":"2026-12-26T23:05:04Z","link":"https://github.com/nexu-io/opentv/pull/976"}
fix(entities): preserve canvas edits while character sheets are prepared

Plane:

## Why

Start extracting characters from a script, then save an edit in a second client before the image model lookup finishes. On da7938e6, the new reference sheet is added to the original list of nodes. Moving a node or changing a prompt gets undone, deleted nodes return and a new note disappears while its edge remains. This affects both Script and Director extraction.

## What changed

- Append the generated sheets to the latest nodes under the existing project lock. Return and broadcast the canvas that was saved.
- Check for cancellation inside the mutation and keep the caller's optimistic revision check. A stale guarded request fails before attaching new character references.
- Keep the existing entity merge, placement and model selection. No changes to the extraction payload or saved file format.

## Validation

- [x] Two regression cases with independent project stores. Saved an edit during model lookup and checked the prompt, position, deleted and inserted nodes, edge, character reference, returned revision and explicit revision conflict.
- [x] Used Chrome to run each entry point with a delayed local model fixture and a separate HTTP editor. Saved during extraction, reloaded and verified both the sheet and the concurrent edits.
- [x] 257 offline tests plus two focused reference scenario runs passed. Pre-commit, verify, typecheck, web build, desktop production and test builds, smoke checks, byte budgets and 39 startup checks passed on macOS.
- [ ] An initial unfiltered reference suite included two live scenarios that could not run here (HTTP 400 and missing provider credentials). Rechecked the offline cases separately. No live generation verified. Full isolated offline suite and packaged desktop launch not run.

## Tracking & Docs

- [x] No setup or tracking changes. Reviewed the diff for local paths and credentials.

## Review follow-up

- [ ] Check hosted CI and review feedback.
-- 948/20261226T230939.403165000Z_pull-request.synchronize_69a923da-0181-11f2-862d-95a08d91515e.md --
{"source":"github","by":"nateEc","at":"2026-12-26T23:09:34.834940866Z","link":"https://github.com/nexu-io/opentv/pull/948","commit":"ada88f9f40e27db2faac54b68868863d4e99c865"}
new commits, the head is now ada88f9f40e27db2faac54b68868863d4e99c865
-- 948/20261226T230953.611178000Z_edited_736da0ee-0181-11f2-9f0c-3a65fe404e03.md --
{"source":"github","by":"nateEc","at":"2026-12-26T23:09:51.288582893Z","link":"https://github.com/nexu-io/opentv/pull/948"}
fix(media): accept padded PNG portraits without relaxing strict decoding

Plane:

## Why

Fixes #945.
Fixes #949.
Fixes #955.

With 70,000 bytes after the image, the tail check introduced in #915 misses the final chunk. Even after the probe succeeds, FFmpeg 7.1 and 8.1 treat the padding as another frame and fail strict decoding.

## What changed

- Walk [PNG chunk boundaries](https://www.w3.org/TR/png-3/#5Chunk-layout) in bounded read windows. Skip payloads by their declared lengths, require image data and a complete zero-length IEND with its checksum, and stop at the end of the first datastream.
- For a padded PNG, stream only that range to a private temporary file for conversion. Remove it on completion or error. Keep the original untouched, reuse the original path for unpadded images, and preserve the demuxer and protocol allowlists and strict decoder flags.
- Add a 639×481 pixel comparison and a split-window fixture with a false end marker inside a private ancillary chunk. Retain the existing truncated JPEG and PNG checks.

The follow-up applies the same boundary check and bounded input to general media validation. The probe and decoder see the image through IEND while validation returns the original file size. No temporary copy is needed for container-only checks.

Portrait conversion now stages the output next to its destination. FFmpeg can emit an error but still write a frame and return zero. Require a successful exit without error-level diagnostics before renaming the result. A failed conversion leaves the input and any prior portrait untouched.

## Validation

- [x] Both new cases failed on main at 78fd8a77. Fixing the probe alone still failed conversion on both FFmpeg versions.
- [x] 81 tests passed with no skips on each of FFmpeg 7.1 and 8.1 across media validation, remake, cast, preflight, timeline, process and portrait suites. Precommit, verify, typecheck and web build passed.
- [x] Additional local checks on each version used a simulated provider and the real cast route. Fetched the registered portrait and compared all RGBA pixels against a nonuniform source. Truncated PNG and JPEG inputs failed. Checked 27 end-marker offsets around the 64 KiB boundary and temporary-file cleanup after a forced conversion failure with padding up to 4 MiB.
- [x] Reproduced #949 with 48 bytes of padding during strict decode and 70,000 bytes during container inspection. Added checks for ordinary, self-contained, template and FFmpeg-only validation, for no binaries, and for a complete container with broken compressed data. All 171 checks passed with FFmpeg 7.1. The system 8.1 build passed 180 of 181 tests in the expanded run. Its missing libaom-av1 encoder blocked creating one unrelated AVIF fixture, which passed on 7.1. Reran 93 focused cases on 8.1 with no failures. Verified cleanup after cancellation and byte-identical input in extra route checks.
- [x] For #955, both FFmpeg 7.1 and 8.1 logged `IEND without all image` and returned zero for a valid outer CRC with 3,000 bytes missing or a valid compressed stream missing a row. Both rejected the zeroed variant already. Tested all three plus a complete 153 × 93 image with and without 70,000 bytes of trailing padding. Verified the existing destination survives failures. Each FFmpeg version passed all 91 focused tests with the installed Chrome path and three extra local route and cleanup checks. Six malformed inputs returned HTTP 422 and both valid outputs matched the source pixels.
- Did not run the entire offline suite on this branch, test Windows locally or call a paid provider.

## Tracking & Docs

- [x] No new analytics, configuration or public API. Reviewed the patch for secrets and workstation paths.

## Review follow-up

- [x] Reproduced [the default-compression case](https://github.com/nexu-io/opentv/pull/948#issuecomment-8103272094) on 6bf5269b. Both FFmpeg versions accepted the zeroed tail and excess decoded bytes with and without padding. In ada88f9f all IDAT chunks feed a single streaming inflater before portrait conversion. Require the zlib trailer, stop on excess output and require the exact [PNG scanline and interlace sizes](https://www.w3.org/TR/png-3/#8Interlace) within the existing 50 MP limit. Other media checks still skip chunk payloads.
- [x] Reproduced [the registration failure](https://github.com/nexu-io/opentv/pull/948#issuecomment-8103202589) by forcing EBUSY on staging directory removal. After the fix the route returns 201, the library lists the portrait and it can be fetched. A warning reports the error code without the path. The empty directory can remain if cleanup is blocked.
- [x] 99 tests passed per FFmpeg version (7.1 and 8.1 with ffprobe 8.1) including a 1-bit Adam7 image with a split zlib trailer. Each version also converted 80 ImageMagick samples spanning 5 sizes, 8 pixel formats and both interlace modes. In local route checks 10 corrupt variants returned 422 and four good controls matched pixel for pixel. Truncated and incorrect zlib trailers, excess data, a huge header and a missing row all stopped before conversion. Pre-commit, verify, typecheck, web build, desktop smoke tests, budgets and 39 startup tests passed.
- [ ] Check hosted CI on ada88f9f. Linux FFmpeg 7.0.2 was not available locally.
-- 923/20261226T231437.779812000Z_pull-request.synchronize_1c09f810-0182-11f2-81b5-8aab875c194d.md --
{"source":"github","by":"nateEc","at":"2026-12-26T23:14:34.304488305Z","link":"https://github.com/nexu-io/opentv/pull/923","commit":"fe6a106dc5afad5fdc509e8fac129cba4812f003"}
new commits, the head is now fe6a106dc5afad5fdc509e8fac129cba4812f003
