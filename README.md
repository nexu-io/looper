# restate-looper

A GitHub App that looks after repositories. A model decides what needs doing. Code only records what happens, wakes the model, and enforces safety limits.

The name is historical: it no longer uses Restate.

## Architecture

```
channel ──► ledger ──► wake ──► model ──► gate ──► the outside world
              ▲                   │         │              │
              └── judgments, outcomes, and what changes ───┘
```

- **Ledger** (`internal/ledger`): every event, judgment and outcome is a fact. Facts are only added, one file each, in `<work-dir>/ledger/<owner>__<repo>/<number or "repo">/`. Everything Looper knows is worked out from them; there is no second record of state, no queue and no timer table. Code and models read the same files.
- **Matter**: a repository, a pull request or an issue. It is a folder in the ledger. All of them run through the same code and the same policy (`policies/looper.md`).
- **Wake and judge** (`internal/loop/loop.go`): a matter is looked at when a new fact arrives or at the time its last judgment picked. The model gets the matter's own facts and its state on GitHub now, and can read the rest of the repository's ledger, read-only.
- **Gate** (`internal/loop/gate.go`): the only place that changes anything outside. It checks the current state, permission and limits, acts, and records the outcome. The model never holds a key.
- **Review** (`internal/loop/review.go`): a second model, which does not see what the first one thinks, judges the code of one commit. New code on a pull request that is not a draft is reviewed at once, while the first model looks at the rest: it can decide what to do if the review approves and finds nothing, and the gate does that when the review ends so. A new push stops the review of the code it replaces; whoever pushes again within two minutes is given 20 seconds of quiet first.
- **Channel** (`cmd/restate-looper/events.go`): turns what GitHub reports into facts, without a model. The first start reads the repository's whole history quietly; once a day it reads what changed, in case an event was missed. Review summaries are only known from events, because GitHub cannot list them for a whole repository.
- **Own errors** (`cmd/restate-looper/own_errors.go`): when the instance looks after Looper's own repository, its failures and crashes are facts there too, without the names of other repositories or the home directory. The same error is kept once an hour and wakes the repository when it is new that day.

**After a crash** Looper reads the ledger again: steps without an outcome are carried out (or judged again if more than an hour has passed), requested reviews without a result are run, and alarms are set. Comments carry a hidden key, so one that was posted but not recorded is not posted twice. `TestPowerCutAnywhere` stops the process at every write and every call to the outside.

One process per work directory. Back up `<work-dir>/ledger`: GitHub's facts can be read again, Looper's own judgments cannot.

## Safety Boundaries

- **Shadow mode by default (`--shadow=true`)**: every write to GitHub fails, except the requests listed in `internal/github/rules.go`, in repositories named by `--act-in`; approvals and merges only into branches named by `--merge-into`. Bare mirrors cannot push.
- **Acting (`--act-in owner/repo`)**: off by default, and refused without GitHub App credentials, so Looper never speaks as a person. It grants every request in `internal/github/rules.go`, so read what changed there before you upgrade. Everything Looper changes on GitHub goes one way, the step `github`: the model writes a request itself. It must match a line of `internal/github/rules.go` and concern the issue or pull request being looked after; one line there is one permission. Before it is sent, how things were (for a label or milestone also the numbers of everything that has it) is written to the ledger (`acting` facts), so it can be undone. A request without an answer is not repeated, except taking a merge back: the model looks again and decides. Only the repository matter opens issues and edits the repository's lists of labels and milestones, so there is one place that sees everything. Rerunning CI needs the App permission "Actions: write". At most 1000 public steps a day (UTC) per repository. `--reserved-labels` names prefixes it must leave alone. What Looper itself caused is recorded but wakes nobody, except a new issue, which is looked after like any other, and the end of a merge.
- **Approvals and merges (`--merge-into owner/repo:branch`)**: off by default. The gate asks for a stored review of exactly this commit and target branch, under the current policy, that approves it without a blocking finding. If the review leaves a question to a person, the model reads whether a maintainer has answered it. Looper never merges directly: it uses the merge queue, or else auto-merge, with the commit pinned. GitHub therefore enforces what the branch requires. Protect such a branch with: CI required, one approval, approvals dismissed on new commits, merge queue, and the check `Looper: into <branch>` from Looper's App (needs "Checks: write" and the event "Push"). Only Looper can set that check, on a commit it approved, so nothing gets into the branch without it. Do not use "restrict who can push" for this: GitHub then refuses every merge from the queue. Without required checks GitHub refuses auto-merge and nothing is merged. CI must run on `merge_group`. GitHub lets an App merge changes to `.github/workflows` only if it has the "Workflows: write" permission, so give it that too. In an emergency an administrator takes the check out of the ruleset and puts it back afterwards.
- **Cost**: `--calls-per-hour` (2000) bounds the model calls of all repositories together (a review counts twice). In each pull request a commit is reviewed once per review policy, with at most 100 attempts, ten minutes apart. `--at-once` (40) bounds how many judgments and reviews run together. Calls and public steps are recorded before they are made, so a crash cannot make room for more.
- **Secrets**: `setup-app` saves credentials with `0600` permissions and never prints them. Known key formats are removed before a fact is stored.
- **Sandbox**: checkouts have no symlinks, hooks or fsmonitor. Every Codex session runs under an OS-enforced permission profile (`looper-checkout`) that can read only its own folder and basic system files: no home or temp directories, no writes, no network. Keep `--work-dir` outside `/tmp` and `$TMPDIR`, and do not mark checkouts as trusted in the Codex config. Inside it the model may use any command; nothing can be approved to run outside it, and commands do not see the service's environment variables.

## Usage

### 1. One-Click GitHub App Onboarding (`setup-app`)

Creates the `looper-rsi` GitHub App via GitHub's official App Manifest flow, converts the callback code via `POST https://api.github.com/app-manifests/<code>/conversions`, writes credentials (`0600`) to `~/.restate-looper/secrets/github-app.json`, and prints the direct installation link:

```bash
go run ./cmd/restate-looper setup-app \
  --org nexu-io \
  --name looper-rsi \
  --webhook-url https://looper.example.com \
  --port 18990 \
  --out ~/.restate-looper/secrets/github-app.json
```

Pass `--org ""` to register the App under a personal GitHub account instead of an organization.

Whenever `~/.restate-looper/secrets/github-app.json` exists (or `--app-creds` is passed), `serve` automatically authenticates as the `looper-rsi` GitHub App via `ghinstallation/v2`.

### 2. Run the long-lived service (`serve`)

```bash
go run ./cmd/restate-looper serve --repos nexu-io/looper --shadow=true
```

**How events arrive.** GitHub records every webhook event for the App, even when the App's webhook URL is unreachable. `serve` pulls those records every 5s (`--poll-deliveries`) with the App's own key, so it needs no public URL, tunnel, or `gh` extension. The position is saved in `<work-dir>/delivery-cursor`; after downtime it catches up on whatever GitHub still keeps (3 days). The App webhook must stay **active** with a URL set, otherwise GitHub records nothing.

**Goals.** A `LOOPER.md` on the repository's default branch sets the goals (until then, `<work-dir>/goals/<owner>__<repo>.md`). Every judgment reads it, so rules that must always hold belong there.

**What wakes a matter.** Events are gathered for 20s. CI results wake a matter only if its last judgment said it was waiting for them; everything else always does. GitHub does not say which pull request a fork's CI belongs to, so those results go to the repository.

**When a review is finished.** The reviewer answers "would merging this now leave the repository better?", sees its own previous review, and then looks again as the maintainer (`policies/settle.md`) to decide which findings are worth holding the merge for. It says when it has seen `enough`; no round limit is involved.

**Run Looper with its own `CODEX_HOME`.** Otherwise your personal Codex instructions, plugins and MCP servers become part of its judgment. Set `project_doc_max_bytes = 0` there so files in a reviewed repository are not read as instructions.
