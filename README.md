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
- **Review** (`internal/loop/review.go`): a second model, which does not see what the first one thinks, judges the code of one commit. New code on a pull request that is not a draft is reviewed at once, while the first model looks at the rest. A new push stops the review of the code it replaces; whoever pushes again within two minutes is given 20 seconds of quiet first.
- **Channel** (`cmd/restate-looper/events.go`): turns what GitHub reports into facts, without a model. The first start reads the repository's whole history quietly; once a day it reads what changed, in case an event was missed. Review summaries are only known from events, because GitHub cannot list them for a whole repository.
- **Own errors** (`cmd/restate-looper/own_errors.go`): when the instance looks after Looper's own repository, its failures and crashes are facts there too, without the names of other repositories or the home directory. The same error is kept once an hour and wakes the repository when it is new that day.

**Keep it running** with something that starts it again when it ends, such as launchd. Looper also ends, with an error, when Codex does.

**After a crash** Looper reads the ledger again: steps without an outcome are carried out (or judged again if more than an hour has passed), requested reviews without a result are run, and alarms are set. Comments carry a hidden key, so one that was posted but not recorded is not posted twice. `TestPowerCutAnywhere` stops the process at every write and every call to the outside.

One process per work directory. Back up `<work-dir>/ledger`: GitHub's facts can be read again, Looper's own judgments cannot.

## Safety Boundaries

- **Read-only unless told otherwise**: every write to GitHub fails, except the requests listed in `internal/github/rules.go`, in repositories named by `--act-in`; approvals and merges only into branches named by `--merge-into`. No option turns this off. Local copies of repositories cannot push.
- **Identity**: Looper only runs as its GitHub App and never uses a person's token. Pull requests are checked out without signing in, so for now only public repositories can be reviewed.
- **Acting (`--act-in owner/repo`)**: off by default. It grants every request in `internal/github/rules.go`, so read what changed there before you upgrade. Everything Looper changes on GitHub goes one way, the step `github`: the model writes a request itself. It must match a line of `internal/github/rules.go` and concern the issue or pull request being looked after; one line there is one permission. Before it is sent, how things were (for a label or milestone also the numbers of everything that has it) is written to the ledger (`acting` facts), so it can be undone. A request without an answer is not repeated, except taking a merge back: after ten minutes, whatever happens meanwhile, the model looks again and decides. Only the repository matter opens issues and edits the repository's lists of labels and milestones, so there is one place that sees everything. Rerunning CI, and letting the CI of a pull request from a fork run, need the App permission "Actions: write". The gate lets CI run only on a commit whose stored review, under the current policy, says it is `safeToRun`; a new push needs a new review. If another pull request has the same branch and commit, GitHub does not say whose run it is, and a person has to allow it. At most 1000 public steps a day (UTC) per repository, except that a merge can always be taken back. `--reserved-labels` names prefixes it must leave alone. What Looper itself caused is recorded but wakes nobody, except a new issue, which is looked after like any other, and the end of a merge.
- **Approvals and merges (`--merge-into owner/repo:branch`)**: off by default. The gate asks for a stored review of exactly this commit and target branch, under the current policy, that approves it without a blocking finding. If the review leaves the decision to a person, someone with write access must approve that commit on GitHub. Looper asks them for a review. Nobody can approve their own pull request, so an author with write access answers in a comment after the review instead, and the model reads what they say. Right before approving, and again right before the merge is submitted, the gate reads the latest comments and reviews from GitHub itself, so an objection counts even if its event is late. Looper merges only through the merge queue, with the commit pinned; a branch without one gets nothing. GitHub therefore enforces what the branch requires. Protect such a branch with: CI required, one approval, approvals dismissed on new commits, merge queue, and the check `Looper: into <branch>` from Looper's App (needs "Checks: write" and the event "Push"). Only Looper can set that check, on a commit it approved, so nothing gets into the branch without it. Do not use "restrict who can push" for this: GitHub then refuses every merge from the queue. CI must run on `merge_group`. GitHub lets an App merge changes to `.github/workflows` only if it has the "Workflows: write" permission, so give it that too. In an emergency an administrator takes the check out of the ruleset and puts it back afterwards.
- **Fixes (`--fix-into owner/repo:branch`)**: off by default. When the model asks for a `fix` of an issue, another session writes it (`policies/fix.md`). Issues are written by strangers, so that session has nothing to lose: it can change its own checkout and nothing else, without network or keys, and it tries its change with `run`, on GitHub's throwaway machine. What it hands in is a diff. Code refuses it if it touches `.github`, or holds links or files that are not text, and opens it as a pull request that goes through review, CI and the merge queue like anybody's. The App that opens it (`--fix-as`, made with `setup-app --fixer`) is not Looper, because nobody can approve their own pull request; it can only add branches `looper/…`, add commits to them, open pull requests, and settle conflicts. On a pull request it opened, the model can ask for a `fix` again: the writer then gets the change so far and its review, and adds a commit, until the model decides that another round leads nowhere and says so there. When a pull request does not go together with its target branch, and it is its own or its author allows edits by maintainers, a `fix` merges the target branch and settles the conflict. That merge is pushed to the author's branch, never by force, and gets a new review. GitHub refuses it if it brings a workflow file that no branch of the fork has yet; then the author has to sync the fork. What it pushes starts the repository's own CI before any review, as a branch in the repository and not as a fork. So turn it on only where no workflow that runs on `pull_request`, or on a `push` to a branch `looper/…`, gives secrets or write access to the code it runs. Without `--fix-as` the fix is only written to the ledger, to be looked at. Either way `run` sends the change so far to the `--run-in` repository, and if that is public, so are its logs.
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

**How good are its decisions?** `cmd/restate-looper/testdata/bench` has one file for each situation where Looper really got something wrong, or easily could: the ledger at that moment, and what a good outcome is. `LOOPER_BENCH=3 go test ./cmd/restate-looper -run TestBench -count=1 -v` asks the model about each three times and has the answers graded, which takes about three minutes and spends model calls. Compare before and after a change to `policies/looper.md`; one answer proves little. When Looper gets something wrong, add a file, judged by what could be known then and without anything private.

**How events arrive.** GitHub records every webhook event for the App, even when the App's webhook URL is unreachable. `serve` pulls those records every 5s (`--poll-deliveries`) with the App's own key, so it needs no public URL, tunnel, or `gh` extension. The position is saved in `<work-dir>/delivery-cursor`; after downtime it catches up on whatever GitHub still keeps (3 days). The App webhook must stay **active** with a URL set, otherwise GitHub records nothing.

**Goals.** A `LOOPER.md` on the repository's default branch sets the goals (until then, `<work-dir>/goals/<owner>__<repo>.md`). Every judgment reads it, so rules that must always hold belong there.

**What wakes a matter.** Events are gathered for 3 seconds. CI results wake a matter only if its last judgment said it was waiting for them; everything else always does. GitHub does not say which pull request a fork's CI belongs to, so those results go to the repository.

**When a review is finished.** The reviewer answers "would merging this now leave the repository better?", sees its own previous review, and then looks again as the maintainer (`policies/settle.md`) to decide which findings are worth holding the merge for. It says when it has seen `enough`; no round limit is involved.

**Run Looper with its own `CODEX_HOME`.** Otherwise your personal Codex instructions, plugins and MCP servers become part of its judgment.
