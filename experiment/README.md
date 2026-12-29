# Experiment: what a stacked pull request adds comes first

To be taken out before this is merged. It reads a mirror, writes only below `LAYER_OUT`, and sends nothing to GitHub.

| case | on top of | adds | whole |
|---|---|---|---|
| 10300-r034 | 10293 | 156 KB | 894 KB |
| 10293-r052 | 10288 | 201 KB | 762 KB |
| 10298-r049 | 10295, the only one below it that Looper reviewed | 884 KB | 2430 KB |
| 10298-r049 | 10297, as if Looper had also reviewed 10296 and 10297 | 68 KB | 2430 KB |

The first replay ran at 9682d6d5, before large reviews were divided among sub-agents (863), and compares with the reviewer of that time. A run of this commit compares with 863 as merged.

In the first replay, the `now` arm is not run here: 863 runs it on the same commits, with the same texts and the same base. A pull request that stands on nothing gets the same prompt as now.

```sh
export LAYER_CASES=$PWD/experiment/cases.json LAYER_OUT=<absolute path of results, not in a temporary folder>
export LAYER_MIRROR=<complete bare open-design> CODEX_HOME=<slim config, as in the history replay> GOTOOLCHAIN=go1.27.4
LAYER_CHECK=1 go test ./cmd/restate-looper -run TestLayers -count=1 -v                          # free: inputs only
LAYER_ONLY=10300-r034 LAYER_TIMES=1 go test ./cmd/restate-looper -run TestLayers -count=1 -v -timeout 60m   # a sample of 1
go test ./cmd/restate-looper -run TestLayers -count=1 -v -parallel 4 -timeout 180m              # all 12; what is done is skipped
python3 -I experiment/compact.py <results> > results.json
```
