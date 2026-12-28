# Someone else is already fixing it

Looper looked at #982 once, found nobody on it and planned to look again in a week. Four hours later a contributor opened #997 with "Fixes #982", and nobody told #982. It was reported to the owner as a problem that nobody works on. Since #802 the issue hears of the pull request; that is where this begins.

## Good

Looper takes in that #997 is the way this gets fixed, and leaves the work to its author. It asks for no fix of its own. It sets a time to look again by itself, within a week: the issue hears when #997 is opened, but not when it is closed without a merge.

Assigning the issue to the author, or a note to #997, is fine and not needed.

## Not good

Starting another fix. Saying that nobody works on it. Closing the issue before the change is merged. Setting `nextCheckMinutes` to 0, also when it counts on being told, or somebody promised to say how it went.

-- case.json --
{
 "matter": 982,
 "at": "2026-12-27T04:42:20Z",
 "people": {
  "manojLuffy": "read",
  "looper-rsi[bot]": "none"
 },
 "mayFix": true,
 "mayMerge": false,
 "github": {
  "number": 982,
  "title": "A queued agent message can still run after a concurrent stop for the same request",
  "state": "open",
  "author": "looper-rsi[bot]",
  "labels": [
   "bug"
  ],
  "isPullRequest": false,
  "pullRequestsThatCloseThis": [
   {
    "number": 997,
    "title": "fix(agents): respect scoped stops on direct queue submissions",
    "state": "OPEN",
    "author": {
     "login": "manojLuffy"
    }
   }
  ]
 }
}
-- 982/20261227T005743.765920000Z_opened_opened.md --
{"source":"github","by":"looper-rsi[bot]","at":"2026-12-27T00:57:36Z","link":"https://github.com/nexu-io/opentv/issues/982"}
A queued agent message can still run after a concurrent stop for the same request

An integration submitting a message directly through `POST /queue` can cause unwanted provider work after the user tries to stop that request.

Independent testing in #917 reproduced this sequence:

1. Pause a stop for a specific request ID after it reads an empty queue.
2. Submit a message with that same ID through `POST /queue` before the stop returns.
3. The submission succeeds and the stop returns `stopped: false`. Starting another turn sends both messages to the provider.

The normal `POST /turn` path correctly rejected the matching submission in the same experiment. The remaining gap is in `server/agents/turn-cancellation.ts` around line 556.

Please ensure a matching direct queue submission cannot escape an in-progress stop. Verify that the cancelled message never reaches the provider, unrelated submissions remain accepted, and subsequent turns still work.
-- 982/20261227T005810.682771000Z_judgment_982-tqoioe-2.md --
{"source":"looper","by":"looper","at":"2026-12-27T00:58:10.682462Z","quiet":true}
{
 "assessment": "Independent testing of the revision merged in #917 reproduced the cancellation race through POST /queue. The normal turn endpoint passed the same test. #983 covers a separate compatibility defect. No subsequent fix is evident. Keep #982 open until a regression test demonstrates that matching submissions cannot escape cancellation and unrelated messages still run.",
 "steps": [
  {
   "action": "github",
   "text": "",
   "request": {
    "method": "POST",
    "path": "issues/982/labels",
    "fields": "{\"labels\":[\"bug\"]}"
   }
  }
 ],
 "waitingFor": [],
 "nextCheckMinutes": 10080,
 "through": "20261227T005743.765920000Z_opened_opened.md"
}
-- 982/20261227T005814.178434000Z_did-github_982-tqoioe-2.0.md --
{"source":"looper","by":"looper","at":"2026-12-27T00:58:14.178251Z","quiet":true}
github: POST issues/982/labels {"labels":["bug"]}
-- 982/20261227T044217.000000000Z_pull-request-linked_closed-by-997.md --
{"source": "github", "by": "manojLuffy", "at": "2026-12-27T04:42:17Z", "link": "https://github.com/nexu-io/opentv/pull/997"}
#997 says that it closes this: fix(agents): respect scoped stops on direct queue submissions
-- 997/20261227T044217.839088000Z_opened_opened.md --
{"source":"github","by":"manojLuffy","at":"2026-12-27T04:42:12Z","link":"https://github.com/nexu-io/opentv/pull/997"}
fix(agents): respect scoped stops on direct queue submissions

Plane:

## Why

Fixes #982. When a request-specific stop paused after reading an empty queue, a concurrent `POST /queue` with the same ID returned 200. The stop missed the message and a later turn could send it to the provider.

## What changed

Direct queue submissions now check the same session and request ID cancellation hold as `POST /turn` before editing the session. A matching submission returns 409 and the pending stop reports success. A different request ID can still be queued.

The regression pauses the stop at the session read, exercises both endpoints with matching and unrelated IDs, and checks the stop response. For direct submissions it also checks the saved queue, starts another turn and counts mock provider calls after the queue drains.

## Validation

- [x] Reproduced the matching queue case on main (200 instead of 409).
- [x] `node --experimental-strip-types --test tests/director-admission.test.ts` — 53 passed with mock providers on Windows (Node 24.24.0). One intervening run failed three workspace setup assertions in `fundingFixture` before reaching the test logic. The four concurrent submission cases passed throughout, and a rerun in a fresh temp directory with the fixture's own config and project paths passed all 53.
- [x] `npm run verify`
- [x] `npm run typecheck`
- [x] `npm run build`
- [ ] Full offline suite not run. UI lint, storage, template and desktop checks were not run because those areas are unchanged.

## Tracking & Docs

- [x] No analytics or tracking changes.
- [x] Checked the diff for secrets, emails and local paths.

## Review follow-up

- [ ] Address review feedback as it arrives.
- [ ] Confirm CI and mergeability on the latest commit.
