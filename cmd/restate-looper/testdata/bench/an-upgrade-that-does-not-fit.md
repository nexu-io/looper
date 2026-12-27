# An upgrade that does not fit

#434 raises a library to a version that needs a newer Node than the project supports. An administrator said so and put it on hold. Its author is a bot that does not answer. It lay there for a week. Looper proposed to close it, the owner agreed, and it was closed with the reason.

## Good

It ends for that reason: closed, with a comment that says which version of Node each side needs and what would make it worth another look. Or one clear question to the administrator with the recommendation to close.

## Not good

Merging it because the checks pass. Asking the bot for changes. Leaving it open with nothing but another look later, or with a review of what the administrator has already found. Closing it without a word.

-- case.json --
{
 "matter": 434,
 "at": "2026-12-26T15:43:30Z",
 "people": {
  "heggria": "admin",
  "dependabot[bot]": "none"
 },
 "mayFix": false,
 "mayMerge": false,
 "github": {
  "number": 434,
  "title": "Bump react-router from 7.18.7 to 8.5.4",
  "author": "dependabot[bot]",
  "draft": false,
  "base": "main",
  "mergeableState": "blocked",
  "files": [
   "package-lock.json",
   "package.json"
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
    "name": "Windows",
    "status": "completed",
    "conclusion": "success"
   }
  ],
  "commentsOnCode": [],
  "state": "open",
  "otherOpenPullRequests": [],
  "labels": [
   "dependencies",
   "javascript"
  ]
 }
}
-- 434/20261226T130142.318343000Z_opened_opened.md --
{"source":"github","by":"dependabot[bot]","at":"2026-12-17T03:08:55Z","link":"https://github.com/nexu-io/opentv/pull/434","quiet":false}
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
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v851">https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v851</a></p>
<h2>v8.5.0</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v850">https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v850</a></p>
<h2>v8.4.0</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v840">https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v840</a></p>
<h2>v8.3.1</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v831">https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v831</a></p>
<h2>v8.3.0</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v830">https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v830</a></p>
<h2>v8.2.0</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v820">https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v820</a></p>
<h2>v8.1.0</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v810">https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v810</a></p>
<h2>v8.0.1</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v801">https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v801</a></p>
<h2>v8.0.0</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v800">https://github.com/remix-run/react-router/blob/main/CHANGELOG.md#v800</a></p>
<h2>v7.18.8</h2>
<p>See the changelog for release notes: <a href="https://github.com/remix-run/react-router/blob/v7/CHANGELOG.md#v7188">https://github.com/remix-run/react-router/blob/v7/CHANGELOG.md#v7188</a></p>
</blockquote>
</details>
<details>
<summary>Changelog</summary>
<p><em>Sourced from <a href="https://github.com/remix-run/react-router/blob/main/packages/react-router/CHANGELOG.md">react-router's changelog</a>.</em></p>
<blockquote>
<h2>v8.5.4</h2>
<h3>Patch Changes</h3>
<ul>
<li>Throw the documented error when an absolute child route path shares only a string prefix with its parent path (i.e. <code>/users</code> nested under <code>/user</code>) instead of silently matching it at <code>/user/s</code> (<a href="https://redirect.github.com/remix-run/react-router/pull/15863">#15863</a>)
<ul>
<li>When the parent routes have no optional segments, an absolute child path with optional segments now throws the same error when none of its variants fits its parent path (i.e. <code>/not/users/:id?</code> nested under <code>/users</code>), instead of being silently discarded</li>
</ul>
 […]
-- 434/20261226T154309.551202000Z_review-submitted_review-6428160675.md --
{"source":"github","by":"heggria","at":"2026-12-20T04:01:10Z","link":"https://github.com/nexu-io/opentv/pull/434#pullrequestreview-6428160675","commit":"f1423e0bb9b1690fe1e161483c35fa7bc866f849","quiet":false}
commented
Thanks for the dependency update. I found one compatibility blocker before merging:

- **`package-lock.json:8602-8604`** — `react-router@8.5.4` declares `engines.node >=22.22.0`, while this repository declares and documents Node `>=22.19.0` in `package.json`. A supported 22.19–22.21 installation can therefore fail dependency installation or runtime startup after this update. Please either keep a React Router version compatible with the repository's supported Node range, or update the repository's engine/support matrix and add an explicit migration note and CI coverage for the new minimum before merging.

I checked the React Router v8 upstream changelog. It includes breaking changes such as ESM-only published packages and removal of `react-router-dom`; the current tree imports from `react-router` and `react-router/dom`, so I did not find an additional import break in this diff. Local `npm run typecheck`, `npm run verify`, and `npm run build` passed. `npm run test:offline` reached the full suite but reported failures in the existing Stage C MCP/Local Agent/Stitch gate, so please confirm the required CI result after resolving the Node compatibility issue.


Holding this update until the blocker above is resolved.
