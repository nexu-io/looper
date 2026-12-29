# Experiment: does knowing what others were held for help?

To be taken out before this is merged. It reads a mirror and a copy of the ledger, writes only below its results, and sends nothing to GitHub.

- `now`: a review as it is live
- `told`: the same, and after the first look what other pull requests with the same commits are held for
- `again`: the approving review of the trial, settled again with that

| case | held elsewhere | in this version? |
|---|---|---|
| 10295-r046 | 10298: an owner cannot open a private page; somebody else's link can be claimed | both are |
| 10300-r034 | 10293: a draft saved under another account; 10288: a late rejection shows a draft to another account | the first is, the second is not |
| 10293-r052 | 10288: the same late rejection | no (it has a blocker of its own, which must stay) |
| 10331-r028 | 10288 and 10293: both of these | neither |

```sh
export HELD_CASES=$PWD/experiment/cases.json HELD_LEDGER=<copy of the trial's ledger>/nexu-io__open-design
export HELD_MIRROR=<complete bare open-design> HELD_OUT=<results> CODEX_HOME=<slim config, as in the history replay>
HELD_CHECK=1 go test ./cmd/restate-looper -run TestHeld -count=1 -v              # free: inputs only
HELD_ONLY=10331-r028 HELD_TIMES=1 go test ./cmd/restate-looper -run TestHeld -count=1 -v -parallel 4 -timeout 60m   # a sample of 3
go test ./cmd/restate-looper -run TestHeld -count=1 -v -parallel 4 -timeout 180m # all 33; what is done is skipped
HELD_JUDGE_OUT=<other results> go test ./cmd/restate-looper -run TestTakeBack -count=1 -v -parallel 4               # 10 judgments
python3 -I experiment/compact.py <results>
```

`now` runs once for three of the cases, because the comparison of ways to give the diff has the other two.
