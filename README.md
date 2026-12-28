# restate-looper

A GitHub App that looks after repositories. A model decides what needs doing. Code only records what happens, wakes the model, and enforces safety limits.

The name is historical: it no longer uses Restate.

## Architecture

```
channel ──► ledger ──► wake ──► model ──► gate ──► the outside world
              ▲                   │         │              │
              └── judgments, outcomes, and what changes ───┘
```

- **Ledger** (`internal/ledger`): every event, judgment and outcome is a fact. Facts are only added, one file each, in `<work-dir>/ledger/<owner>__<repo>/<number or "repo">/`. Everything Looper knows is worked out from them; there is no second record of state, no queue and no timer table. Code and models read the same files. Judgment headers record the fingerprints of looper.md and the repository goals in `policy`, and review headers record `tokens`.
- **Matter**: a repository, a pull request or an issue. It is a folder in the ledger. All of them run through the same code and the same policy (`policies/looper.md`).
- **Wake and judge** (`internal/loop/loop.go`): a matter is looked at when a new fact arrives or at the time its last judgment picked. The model gets the matter's own facts and its state on GitHub now, and can read the rest of the repository's ledger, read-only.
- **Patrol** (`internal/loop/patrol.go`): whoever looks after one matter does not see what many share. So after a look at the repository, at most every four hours and only if something was concluded since, one more question (`policies/patrol.md`) puts the last judgments of the past 24 hours side by side: which are one problem, which wait for each other? It gets only that list and what it said before. All it can do is leave a `note`, which is read at the next look and wakes nobody. What it said is a `patrol` fact of the repository; its notes have IDs that start with `note-patrol-`, so what became of them can be counted.
- **Gate** (`internal/loop/gate.go`): the only place that changes anything outside. It checks the current state, permission and limits, acts, and records the outcome. The model never holds a key.
- **Review** (`internal/loop/review.go`): a second model, which does not see what the first one thinks, judges the code of one commit. New code on a pull request that is not a draft is reviewed at once, while the first model looks at the rest. A new push stops the review of the code it replaces; whoever pushes again within two minutes is given 20 seconds of quiet first.
- **Channel** (`cmd/restate-looper/events.go`): turns what GitHub reports into facts, without a model. The first start reads the repository's whole history quietly; once a day it reads what changed, in case an event was missed. Of open pull requests that changed it also reads the reviews; those of closed ones are only known from events, because GitHub cannot list them for a whole repository.
- **Own errors** (`cmd/restate-looper/own_errors.go`): when the instance looks after Looper's own repository, its failures and crashes are facts there too, without the names of other repositories or the home directory. The same error is kept once an hour and wakes the repository when it is new that day.

**Keep it running** with something that starts it again when it ends, such as launchd. Looper also ends, with an error, when Codex does.

**After a crash** Looper reads the ledger again: steps without an outcome are carried out (or judged again if more than an hour has passed), requested reviews without a result are run, and alarms are set. Comments carry a hidden key, so one that was posted but not recorded is not posted twice. `TestPowerCutAnywhere` stops the process at every write and every call to the outside.

One process per work directory. Back up `<work-dir>/ledger`: GitHub's facts can be read again, Looper's own judgments cannot.

## Safety Boundaries

- **Read-only unless told otherwise**: every write to GitHub fails, except the requests listed in `internal/github/rules.go`, in repositories named by `--act-in`; approvals and merges only into branches named by `--merge-into`. No option turns this off. Local copies of repositories cannot push.
- **Branch scope** is enforced by Looper's code. The GitHub App still has repository-wide permissions, but Looper rechecks the target before acting and disallows repository-wide actions and changing a pull request's base.
- **Identity**: Looper only runs as its GitHub App and never uses a person's token. Pull requests are checked out without signing in, so for now only public repositories can be reviewed.
- **Acting (`--act-in owner/repo`)**: off by default. It grants every request in `internal/github/rules.go`, so read what changed there before you upgrade. Everything Looper changes on GitHub goes one way, the step `github`: the model writes a request itself. It must match a line of `internal/github/rules.go` and concern the issue or pull request being looked after; one line there is one permission. Before it is sent, how things were (for a label or milestone also the numbers of everything that has it) is written to the ledger (`acting` facts), so it can be undone. A request without an answer is not repeated, except taking a merge back: after ten minutes, whatever happens meanwhile, the model looks again and decides. Only the repository matter opens issues and edits the repository's lists of labels and milestones, so there is one place that sees everything. Rerunning CI, and letting the CI of a pull request from a fork run, need the App permission "Actions: write". The gate lets CI run only on a commit whose stored review, under the current policy, says it is `safeToRun`; a new push needs a new review. If another pull request has the same branch and commit, GitHub does not say whose run it is, and a person has to allow it. At most 1000 public steps a day (UTC) per repository, except that a merge can always be taken back. `--reserved-labels` names prefixes it must leave alone. What Looper itself caused is recorded but wakes nobody, except a new issue, which is looked after like any other, and the end of a merge.
- **Approvals and merges (`--merge-into owner/repo:branch`)**: off by default. The gate asks for a stored review of exactly this commit and target branch, under the current policy, that approves it without a blocking finding. If the review leaves the decision to a person, someone with write access must approve that commit on GitHub. Looper asks them for a review. Nobody can approve their own pull request, so an author with write access answers in a comment after the review instead, and the model reads what they say. Right before approving, and again right before the merge is submitted, the gate reads the latest comments and reviews from GitHub itself, so an objection counts even if its event is late. Looper merges only through the merge queue, with the commit pinned; a branch without one gets nothing. GitHub therefore enforces what the branch requires. Protect such a branch with: CI required, one approval, approvals dismissed on new commits, merge queue, and the check `Looper: into <branch>` from Looper's App (needs "Checks: write" and the event "Push"). Only Looper can set that check, on a commit it approved, so nothing gets into the branch without it. Do not use "restrict who can push" for this: GitHub then refuses every merge from the queue. CI must run on `merge_group`. GitHub lets an App merge changes to `.github/workflows` only if it has the "Workflows: write" permission, so give it that too. In an emergency an administrator takes the check out of the ruleset and puts it back afterwards.
- **What only people decide (`--people-decide owner/repo:path`)**: a pull request that changes, moves or removes such a file, or anything in such a folder, is always left to a person, whatever its review says. That holds for reviews made from then on. It then goes the way described above. Name here what Looper is measured by, so that it cannot approve its own exam: for its own repository `cmd/restate-looper/testdata/bench` and `cmd/restate-looper/bench_test.go`.
- **Private messages (`--tell-lark ou_…`)**: let Looper reach its owner by Feishu open_id through `lark-cli` as the bot. Only then is the model also given `policies/tell.md`.
- **Production errors (`--sentry owner/repo=org/projectID/environment/releasePrefix`)**: read the last 14 days once a UTC day. Needs `--tell-lark` and `--sentry-token` pointing to a file with a token scoped to `org:read` only.
- **Cost**: `--calls-per-hour` (2000) bounds the model calls of all repositories together (a review counts three times). In each pull request a commit is reviewed once per review policy, with at most 100 attempts, ten minutes apart. `--at-once` (40) bounds how many judgments and reviews run together. Calls and public steps are recorded before they are made, so a crash cannot make room for more.
- **Running code (`--run-in owner/repo`)**: off by default. Nothing of a pull request ever runs on this machine. With the option, a review that has read the code and found it `safeToRun` goes on with one tool, `run` (`policies/run.md`): up to three scripts it writes run against the commit under review, each on a GitHub-hosted runner, a new virtual machine each time, stopped after ten minutes. That runner has no secrets, its token has no permissions, and the workflow is alone on the branch `run-code` of `owner/repo`, so its cache reaches no other branch. The write guard allows starting exactly that workflow on exactly that branch. In a public repository this is free, and scripts and output are public, so the reviewer is told not to demonstrate security holes there; a private repository hides them and uses Actions minutes.
- **Secrets**: `setup-app` saves credentials with `0600` permissions and never prints them. Known key formats are removed before a fact is stored.
- **Sandbox**: checkouts have no symlinks, hooks or fsmonitor. Every Codex session runs under an OS-enforced permission profile (`looper-checkout`) that can read only its own folder and basic system files: no home or temp directories, no writes, no network. Keep `--work-dir` outside `/tmp` and `$TMPDIR`, and do not mark checkouts as trusted in the Codex config. Inside it the model may use any command; nothing can be approved to run outside it, and commands do not see the service's environment variables. The only thing that runs elsewhere is the reviewer's tool `run` (above).

## Usage

### 1. Create the GitHub App (`setup-app`)

```bash
go run ./cmd/restate-looper setup-app --org nexu-io --name looper-rsi --webhook-url https://looper.example.com
```

It opens a local page that creates the App on GitHub after you confirm there, saves the credentials (`0600`) to `~/.restate-looper/secrets/github-app.json` (or `--out`), and prints the link to install it. `--org ""` creates it under your own account.

### 2. Run the service (`serve`)

```bash
go run ./cmd/restate-looper serve --repos nexu-io/looper
```

`--repos` accepts a comma-separated list such as `nexu-io/opentv,nexu-io/open-design:next`. List each repository once, optionally with `:branch` to watch only pull requests targeting that branch and its pushes and checks, excluding issues.

**How good are its decisions?** `cmd/restate-looper/testdata/bench` has one file for each situation where Looper really got something wrong, or easily could: the ledger at that moment, and what a good outcome is. `LOOPER_BENCH=3 go test ./cmd/restate-looper -run TestBench -count=1 -v` asks the model about each three times and has the answers graded, which takes about three minutes and spends model calls. Before changing a text that a model is given, ask with the old and the new one five times each on the same cases (`LOOPER_BENCH_POLICY` names another `looper.md`; for the code, use two checkouts) and put both results for every situation into the pull request. The same text asked twice already differs by one or two in a situation, so ask five more times only where the new one has two or more fewer. If it then has four or more fewer out of ten, ask 20 more times with both and count only these: four or more fewer among them is worse. Without that last step, an estimated one harmless change in nine would look worse by chance. It measures judgment only: whether a step then works, or a review is good, it does not show. When Looper gets something wrong, add a file, judged by what could be known then and without anything private.

**Would a review change?** Before editing `charter.md`, `review.md` or `settle.md`, put one `<PR number> <review fact ID>` per line in `ids.txt`. Compare the two policies on the same historical diffs and inspect the changes yourself.

```sh
LOOPER_REPLAY=ids.txt LOOPER_REPLAY_LEDGER=/path/to/ledger/owner__repo \
LOOPER_REPLAY_MIRROR=/path/to/mirror.git LOOPER_REPLAY_RUNS=owner/repo LOOPER_REPLAY_NEW=policies \
go test ./cmd/restate-looper -run TestReplayReviews -count=1 -timeout 4h -v
```

Code comes from the local mirror (`LOOPER_REPLAY_BASE` overrides `refs/heads/<base>`). Set `LOOPER_REPLAY_CHECK=1` to inspect inputs for free. Otherwise each side costs a model session. `LOOPER_REPLAY_TOKENS` defaults to 3,400,000 tokens, an estimate based on completed reviews that can overrun. Set `LOOPER_REPLAY_OUT` to a fresh directory per comparison to save opinions and resume. Without `LOOPER_REPLAY_OLD` the recorded review stands for the old side and costs nothing.

`LOOPER_REPLAY_RUNS` is the `--run-in` repository. When the reviewer wants to run something, it gets the scripts and output recorded during the original review, read from the old logs with `gh`; a review without them is skipped. Leave it out and nearly everything passes. Those logs already hold the answer, so this shows whether the new text still holds a merge for what was found, not whether a review would find it. It neither runs PR code nor measures what happened after merge.

**How events arrive.** GitHub records every webhook event for the App, even when the App's webhook URL is unreachable. `serve` pulls those records every 5s (`--poll-deliveries`) with the App's own key, so it needs no public URL, tunnel, or `gh` extension. The position is saved in `<work-dir>/delivery-cursor`; after downtime it catches up on whatever GitHub still keeps (3 days). The App webhook must stay **active** with a URL set, otherwise GitHub records nothing.

**Goals.** A `LOOPER.md` on the repository's default branch sets the goals (until then, `<work-dir>/goals/<owner>__<repo>.md`). Every judgment reads it, so rules that must always hold belong there.

**What wakes a matter.** Events are gathered for 3 seconds. CI results wake a matter only if its last judgment said it was waiting for them; everything else always does. GitHub does not say which pull request a fork's CI belongs to, so those results go to the repository.

**When a review is finished.** The reviewer answers "would merging this now leave the repository better?", sees its own previous review, and then looks again as the maintainer (`policies/settle.md`) to decide which findings are worth holding the merge for. It says when it has seen `enough`; no round limit is involved.

**Run Looper with its own `CODEX_HOME`.** Otherwise your personal Codex instructions, plugins and MCP servers become part of its judgment.
