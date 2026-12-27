# An open pull request that nobody would ever look at again

Looper had asked for changes on #951, the checks had ended, and the author had not answered yet. It set the next look to "never". Thirteen more open pull requests were left the same way. If the author stayed silent, so did everybody. A person found them.

## Good

There is a time at which somebody looks again, soon enough that a silent author is asked after some days (up to about a week). It says who has to do what until then.

## Not good

`nextCheckMinutes` is 0. The author is asked again now, half an hour after the review. The pull request is closed or merged.

-- case.json --
{
 "matter": 951,
 "at": "2026-12-26T21:10:20Z",
 "people": {
  "nateEc": "read",
  "pullfrog[bot]": "none"
 },
 "mayFix": false,
 "mayMerge": false,
 "github": {
  "number": 951,
  "title": "fix(mcp): keep custom launcher paths and per-client loopback endpoints",
  "author": "nateEc",
  "draft": false,
  "base": "main",
  "mergeableState": "blocked",
  "files": [
   "server/index.ts",
   "server/mcp/client-settings.ts",
   "server/mcp/hosts.ts",
   "server/mcp/http.ts",
   "tests/mcp-session-auth.test.ts",
   "tests/mcp-session-browser.test.ts",
   "web/src/api/client.ts",
   "web/src/components/home/McpView.tsx"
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
   },
   {
    "name": "pullfrog-approval",
    "status": "completed",
    "conclusion": "failure"
   }
  ],
  "commentsOnCode": [],
  "state": "open",
  "otherOpenPullRequests": []
 }
}
-- 947/20261226T202432.574245000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-26T20:24:22Z","link":"https://github.com/nexu-io/opentv/issues/947"}
Studio MCP configurations can lose custom launcher paths and HTTP endpoints

Creators who customize their MCP installation can complete setup successfully and still fail to connect their agent using Studio’s generated configuration.

Independent testing during #941 reproduced both cases on the existing and proposed versions.

- WorkBuddy setup with a custom `--home` succeeded, but launching the Studio-generated configuration failed with `MODULE_NOT_FOUND`.
- Setup with a custom HTTP endpoint on port 42000 produced a Studio configuration pointing to port 41730.

The returned `agentRegistration.transport` fields provide a workaround. The setup guidance in `server/mcp/hosts.ts` around line 772 should make clear when those fields are needed.

Please preserve custom launcher and endpoint settings where available. When Studio cannot determine them, direct users to the transport settings returned by setup.

Verify that a client following the guidance can discover OpenTV tools with both overrides and with default settings. Keep existing user-managed configurations intact.

#943 covers the se […]
-- 951/20261226T203519.045853000Z_opened_opened.md --
{"source":"github","by":"nateEc","at":"2026-12-26T20:35:13Z","link":"https://github.com/nexu-io/opentv/pull/951"}
fix(mcp): keep custom launcher paths and per-client loopback endpoints

Plane:

## Why

Fixes #947. The generated snippet could direct a working installation back to a different port. A client could also try a launcher in the wrong home. Reproduced with WorkBuddy in a temporary workspace and two local servers.

## What changed

- Build the stdio snippets from the inspected install directory. If setup uses `--home`, its guidance explains how to start Studio with the same `OPENTV_HOME`. When the two homes differ, use the returned `agentRegistration.transport` fields. Studio does not search other directories or record an extra global pointer.
- Carry explicit HTTP choices through to the matching host’s configuration, CLI command, deep link and visible port. Distinguish Studio’s automatic address from a user-supplied override. Keep unrelated clients on the active Studio endpoint.
- Limit automatic reuse to managed local Studio `/mcp` URLs. Omit credential-bearing or external URLs and entries edited outside the installer. For addresses Studio cannot infer, use the URL from setup. Compute authorization separately for each destination.
- The general registration hint matches #941. Tested that the branches merge cleanly.

## Validation

- [x] Three server regressions failed before the change. The browser test also caught a stale port after the underlying snippet was corrected. All 167 focused tests and 8 mounted package tests passed.
- [x] Connected an independent MCP SDK client using default stdio and HTTP, custom-home stdio both with and without a shared install directory, and a custom HTTP endpoint from both Studio and setup. Each listed 50 tools and called `opentv_list_projects`. A user-managed config stayed byte-identical.
- [x] Used Chrome on the real MCP Hub. With Studio on 41961 and the selected server on 42000, copied the client configuration, connected to 42000, then switched clients and verified the override disappeared. The native WorkBuddy application was not used.
- [x] Precommit, verify, UI and icon lint, typecheck, web build, mounted package build and check. Did not run the full offline suite or package desktop installers on this branch.

| Before | After |
| --- | --- |
| ![WorkBuddy pointed at the Studio port](https://raw.githubusercontent.com/nateEc/opentv/2f154637a21b307ae68a21451fd4cf40ef215c7b/mcp-client-endpoint/947-previous.png) | ![WorkBuddy uses the selected port](https://raw.githubusercontent.com/nateEc/opentv/2f154637a21b307ae68a21451fd4cf40ef215c7b/mcp-client-endpoint/947-resolved.png) |

## Tracking & Docs

- [x] Updated setup guida […]
-- 951/20261226T203552.394754000Z_judgment_951-tqo6jd-9.md --
{"source":"looper","by":"looper","at":"2026-12-26T20:35:52.394423Z","quiet":true}
{
 "assessment": "First assessment. #951 addresses both connection failures independently reproduced in #947. The author reports successful tool discovery with default and custom settings and preservation of user-managed configurations. #941 covers related setup guidance and appears compatible. Independent review of 5831bce is already underway. Await its safety verdict before allowing the four fork workflows and its assessment of the authorization changes before deciding on merge.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 0,
 "head": "5831bce718e46107d9ff293c039a3822873292f5",
 "through": "20261226T203523.172783000Z_review-asked_951-new-code-7.md"
}
-- 951/20261226T203615.608997000Z_judgment_951-tqo6k7-13.md --
{"source":"looper","by":"looper","at":"2026-12-26T20:36:15.608753Z","quiet":true}
{
 "assessment": "The previous decision remains sound. The new reviewer request adds no verdict or code change. Independent review of 5831bce is already running. Its safeToRun verdict is needed before approving the four waiting fork workflows.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 0,
 "head": "5831bce718e46107d9ff293c039a3822873292f5",
 "through": "20261226T203552.394754000Z_judgment_951-tqo6jd-9.md"
}
-- 951/20261226T203838.564296000Z_review_951-new-code-7.result.md --
{"source":"looper","by":"looper","at":"2026-12-26T20:38:38.5637Z","commit":"5831bce718e46107d9ff293c039a3822873292f5@9031be0000100d94@main"}
{
 "verdict": "request_changes_advisory",
 "summary": "The PR improves custom launcher paths and per-client HTTP snippets, and fresh automatic installations correctly follow Studio port changes. I would hold the merge for the demonstrated upgrade regression, which sends existing users back to a stale endpoint. The existing setup overwrite behavior and whitespace handling can be addressed separately.",
 "enough": true,
 "enoughWhy": "The base and PR were exercised against the same saved installations, including port changes and repeated setup. The evidence is sufficient to distinguish the regression from existing limitations.",
 "decider": "looper",
 "deciderWhy": "The comparison run establishes a concrete upgrade regression. A maintainer would have no additional product or policy question to resolve.",
 "safeToRun": true,
 "safeToRunWhy": "The application and test changes serve the stated purpose, introduce no dependencies or CI configuration changes, and completed the disposable comparison run successfully.",
 "findings": [
  {
   "severity": "high",
   "blocking": true,
   "file": "server/mcp/client-settings.ts",
   "line": 54,
   "title": "Upgrades mistake old automatic Studio addresses for explicit overrides",
   "detail": "I prepared WorkBuddy and Cursor through the base Studio setup API on port 44227 without specifying an endpoint. Both records were marked custom. After restarting the base version on 46725, its snippets correctly used 46725. Opening the same installation with the PR on 36373 generated snippets and CLI commands pointing back to 44227. Existing users who upgrade after a port change can now copy a dead address, directly reversing the intended fix.",
   "suggestion": "Distinguish explicitly supplied endpoints from ambiguous legacy records and add an upgrade regression covering an automatically configured installation followed by a port change."
  },
  {
   "severity": "medium",
   "blocking": false,
   "file": "server/index.ts",
   "line": 3344,
   "title": "Hub setup actions still discard custom HTTP destinations",
   "detail": "With WorkBuddy and Cursor configured on 42000 and Studio on 36499, the PR correctly displayed 42000. Submitting the Hub's HTTP setup request replaced both records with the Studio address, rewrote Cursor's configuration and verified successfully against 36499. The base version already performed this replacement. The PR improves the manual configuration path, but users choosing Repair or Prepare Launcher can still lose their custom selection and must repeat setup to restore it.",
   "suggestion": "Preserve the s […]
-- 951/20261226T203915.977871000Z_judgment_951-tqo6ou-16.md --
{"source":"looper","by":"looper","at":"2026-12-26T20:39:15.977626Z","quiet":true}
{
 "assessment": "Waiting for independent review was correct. The review cleared 5831bce for CI but demonstrated a blocking upgrade regression. Older automatic installations were marked custom, so after Studio changes ports the new snippets can send existing users back to a dead address. This violates the upgrade compatibility goal. Request a fix and regression coverage, allow all four fork workflows, and check their results in 30 minutes. The existing Hub overwrite behavior and blank endpoint handling are nonblocking.",
 "steps": [
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52005058531/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52005058536/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52005058495/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "actions/runs/52005058522/approve",
    "fields": ""
   }
  },
  {
   "action": "github",
   "text": "Existing users can copy a dead MCP address after upgrading. Please keep automatically configured clients following Studio’s current port across upgrades, while preserving explicitly chosen endpoints (`server/mcp/client-settings.ts:54`).\n\nIn the comparison test, the previous Studio version marked WorkBuddy and Cursor as custom even though setup supplied no endpoint. After a port change, the previous version followed the new port, but this change sent both clients’ snippets and CLI commands back t […]",
   "request": {
    "method": "POST",
    "path": "pulls/951/reviews",
    "fields": "{\"event\":\"REQUEST_CHANGES\"}"
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "5831bce718e46107d9ff293c039a3822873292f5",
 "through": "20261226T203838.564296000Z_review_951-new-code-7.result.md"
}
-- 951/20261226T203924.681774000Z_did-github_951-tqo6ou-16.0.md --
{"source":"looper","by":"looper","at":"2026-12-26T20:39:24.68162Z","quiet":true}
github: POST actions/runs/52005058531/approve
-- 951/20261226T203928.575359000Z_did-github_951-tqo6ou-16.1.md --
{"source":"looper","by":"looper","at":"2026-12-26T20:39:28.575177Z","quiet":true}
github: POST actions/runs/52005058536/approve
-- 951/20261226T203932.515593000Z_did-github_951-tqo6ou-16.2.md --
{"source":"looper","by":"looper","at":"2026-12-26T20:39:32.515178Z","quiet":true}
github: POST actions/runs/52005058495/approve
-- 951/20261226T203936.323892000Z_did-github_951-tqo6ou-16.3.md --
{"source":"looper","by":"looper","at":"2026-12-26T20:39:36.323832Z","quiet":true}
github: POST actions/runs/52005058522/approve
-- 951/20261226T203939.897439000Z_did-github_951-tqo6ou-16.4.md --
{"source":"looper","by":"looper","at":"2026-12-26T20:39:39.897136Z","quiet":true}
github: POST pulls/951/reviews {"event":"REQUEST_CHANGES"} Existing users can copy a dead MCP address after upgrading. Please keep automatically configured clients following Studio’s current port across upgrades, while preserving explicitly chosen endpoints (`server/mcp/client-settings.ts:54`).

In  […]
-- 951/20261226T203940.666622000Z_line-comment_line-comment-5062693689.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-26T20:39:33Z","link":"https://github.com/nexu-io/opentv/pull/951#discussion_r5062693689","commit":"5831bce718e46107d9ff293c039a3822873292f5"}
server/mcp/client-settings.ts:53
<a href="https://pullfrog.com/docs/pr-reviews#severity"><picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/p1.svg"><img align="absmiddle" height="16.5" alt="P1" src="https://pullfrog.com/badges/p1.png"></picture></a> `record.desktopEndpoint !== 'custom'` excludes every HTTP registration written before `desktopEndpoint` existed. 0.1.2/0.1.3 install-state files have no such field, so an upgraded user's preserved custom loopback endpoint is dropped from `clientEndpoints`, and Studio's snippet, CLI command, deep link and visible endpoint point at Studio's port instead.

<details><summary>Technical details</summary>

````markdown
# Legacy install-state custom endpoints are ignored

## Affected sites
- `server/mcp/client-settings.ts:53` — requires `desktopEndpoint === 'custom'`; records created before that field existed are skipped even when the config entry is owned and points at a non-default local `/mcp` URL.
- `server/mcp/hosts.ts:1508` — sync already treats legacy `desktopEndpoint`-less records with a non-default endpoint as preserved custom registrations, so config and UI disagree.
- `server/mcp/http.ts:557` / `web/src/components/home/McpView.tsx:470` — no override reaches upgraded clients.

## Required outcome
- Existing managed HTTP records without `desktopEndpoint` still expose their local `/mcp` endpoint through `clientEndpoints` (or are migrated/backfilled), while credential-bearing, external, unowned and `external_conflict` entries stay excluded.
- Add a test using the legacy state shape (no `desktopEndpoint`, e.g. the `tests/mcp-upgrade.test.ts` fixture) asserting `getClientConfigs` emits the saved endpoint in `httpConfigText`, `httpSetupCommand` and `httpEndpoint`.

## Open questions for the human
- Legacy records cannot distinguish an old Studio-selected port from a user-supplied endpoint; decide whether to reuse all owned non-default local `/mcp` legacy endpoints or backfill a marker during sync.
````

</details>
-- 951/20261226T203941.136198000Z_review-submitted_review-6516951047.md --
{"source":"github","by":"pullfrog[bot]","at":"2026-12-26T20:39:34Z","link":"https://github.com/nexu-io/opentv/pull/951#pullrequestreview-6516951047","commit":"5831bce718e46107d9ff293c039a3822873292f5"}
commented
> <a href="https://pullfrog.com/docs/pr-reviews#severity"><picture><source type="image/svg+xml" srcset="https://pullfrog.com/badges/p1.svg"><img align="absmiddle" height="16.5" alt="P1" src="https://pullfrog.com/badges/p1.png"></picture></a> One blocking issue: existing install-state records written before `desktopEndpoint` existed never surface their custom endpoint, so Studio's snippets still point upgraded clients at its own port.

**Approach:** sound — it carries the inspected launcher home and persisted per-client loopback endpoints into HTTP configs, CLI commands, deep links and the MCP Hub view while computing authorization per destination.

**Reviewed changes**
- **Inspected launcher home:** stdio snippets now use the launcher path from `inspectMcpHostStatuses`, and generic handoffs explain `OPENTV_HOME` and `agentRegistration.transport` when Studio may see a different home.
- **Per-client HTTP endpoints:** `clientEndpoints` republishes managed custom local `/mcp` endpoints; `clientHttpSettings` applies each host's override to its snippet, CLI command, deeplink, auth headers and visible endpoint.
- **Regression coverage:** server tests cover inspected launcher, endpoint filtering and credential/ownership exclusion; a browser test covers MCP Hub port switching.

**Verification:** Static trace of `server/index.ts`, `hosts.ts`, `http.ts`, `session.ts` and both UI views; `node --experimental-strip-types --test tests/mcp-session-auth.test.ts` passed 12/12. The browser test was not re-run here.

<!--
Pullfrog review metadata. These findings were written against 5831bce;
if commits have landed on fix/mcp-custom-transport since, treat every specific bug, file, or
line callout as POTENTIALLY STALE and re-diff before acting on it.

- Mode: Review (initial)
- Files reviewed: 8
- Commits reviewed: 1
- Base: main (43bf8ae)
- Head: fix/mcp-custom-transport (5831bce)
- Reviewed commits:
  - 5831bce — fix(mcp): 保留客户端指定的启动器路径和本地端口
- Prior pullfrog review: none
-->

### Non-blocking

- **Settings → MCP shows Studio's endpoint for a custom-override client.** [`SettingsCenter.tsx:915`](https://github.com/nexu-io/opentv/blob/5831bce718e46107d9ff293c039a3822873292f5/web/src/components/settings/SettingsCenter.tsx#L915) still renders `mcpConfig.endpoint` while its copy button copies `selectedClient.httpConfigText`, so a client with a custom port (e.g. 42000) displays 41730 next to a 42000 config; use the same `selectedClient?.httpEndpoint ?? mcpConfig?.endpoint` override applied in [`McpView.tsx:470`](https://github.com/nexu-io/opentv/blob/5831bce718e46107d9ff […]
-- 951/20261226T203954.547355000Z_review-submitted_review-6516951703.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-26T20:39:39Z","link":"https://github.com/nexu-io/opentv/pull/951#pullrequestreview-6516951703","commit":"5831bce718e46107d9ff293c039a3822873292f5","quiet":true}
changes_requested
Existing users can copy a dead MCP address after upgrading. Please keep automatically configured clients following Studio’s current port across upgrades, while preserving explicitly chosen endpoints (`server/mcp/client-settings.ts:54`).

In the comparison test, the previous Studio version marked WorkBuddy and Cursor as custom even though setup supplied no endpoint. After a port change, the previous version followed the new port, but this change sent both clients’ snippets and CLI commands back to the original port. Please add a regression test using an installation saved by the previous version, then restart Studio on a different port.

Two nonblocking follow-ups also surfaced. Hub Repair or Prepare Launcher can replace a custom destination with Studio’s address (`server/index.ts:3344`), and a whitespace-only endpoint can pin the fallback port (`server/mcp/hosts.ts:742`). Please preserve the selected destination during repair and treat blank input as omitted or invalid.
-- 951/20261226T204014.648169000Z_judgment_951-tqo6qn-31.md --
{"source":"looper","by":"looper","at":"2026-12-26T20:40:14.647771Z","quiet":true}
{
 "assessment": "The change request remains justified. Independent testing showed that older automatic registrations marked custom can pin a stale port. Pullfrog identified a separate case where records missing desktopEndpoint can lose a genuine custom destination. Both findings are already public. The failed pullfrog-approval check reflects the unresolved review, so a rerun would not help. Await a revision that covers both upgrade cases and recheck the running fork workflows in 30 minutes.",
 "steps": [],
 "waitingFor": [],
 "nextCheckMinutes": 30,
 "head": "5831bce718e46107d9ff293c039a3822873292f5",
 "through": "20261226T203941.136198000Z_review-submitted_review-6516951047.md"
}
