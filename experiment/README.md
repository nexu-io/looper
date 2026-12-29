# Experiment: how a review is given the diff

Not to be merged. It reads a mirror, writes only below `SWARM_OUT`, and sends nothing to GitHub.

Three arms, same model, same commit, same text:

- `now`: as it is live, the first 120 KB of the diff in the prompt
- `files`: only the list of changed files; the reviewer reads what it wants in `.looper.diff`
- `swarm`: the list, and it is asked to divide a large change among sub-agents

```sh
SWARM_CASES=$PWD/experiment/cases.json SWARM_OUT=<absolute path of results, not in a temporary folder> SWARM_MIRROR=<complete bare open-design> \
CODEX_HOME=<slim config, as in the history replay> GOTOOLCHAIN=go1.27.4 \
go test ./cmd/restate-looper -run TestSwarm -count=1 -v -parallel 4 -timeout 180m
python3 -I experiment/compact.py <results> > results.json
```

6 commits x 3 arms x 2 = 36 reviews. What is done is skipped, so the same command resumes. An attempt that failed keeps its own record and its cost. `SWARM_ONLY=10329-r023 SWARM_TIMES=1` is a sample.
The mirror needs `refs/heads/next` and the heads in `cases.json` (also under `refs/pull/*/head`).
