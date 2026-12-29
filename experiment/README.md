# Experiment: what a stacked pull request adds comes first

To be taken out before this is merged. It reads a mirror, writes only below `LAYER_OUT`, and sends nothing to GitHub.

| case | on top of | adds | whole |
|---|---|---|---|
| 10300-r034 | 10293 | 156 KB | 894 KB |
| 10293-r052 | 10288 | 201 KB | 762 KB |
| 10298-r049 | 10295, the only one below it that Looper reviewed | 884 KB | 2430 KB |
| 10298-r049 | 10297, as if Looper had also reviewed 10296 and 10297 | 68 KB | 2430 KB |

`now` is the reviewer as merged in #863, run here on the same inputs. An earlier sample at 9682d6d5 (one review of 10300) compared with the reviewer before #863 and was stopped there, because that reviewer is gone.

The two 10298 cases are not run for now. The comparison is 10293 and 10300, both arms, two reviews each: 8. A problem counts as added if its line is in a hunk of `.looper.own.diff`, as inherited if it is only in `.looper.diff`, and as added if it needs both. Results go to a new folder for each commit of this branch. The report must have all 8; token counts with a sub-agent that reported none are marked as partial.

```sh
export LAYER_CASES=$PWD/experiment/cases.json LAYER_OUT=<absolute path of results, not in a temporary folder>
export LAYER_MIRROR=<complete bare open-design> CODEX_HOME=<slim config, as in the history replay> GOTOOLCHAIN=go1.27.4
LAYER_CHECK=1 go test ./cmd/restate-looper -run TestLayers -count=1 -v                          # free: inputs only
export LAYER_ONLY=10293-r052,10300-r034
LAYER_TIMES=1 go test ./cmd/restate-looper -run TestLayers -count=1 -v -parallel 2 -timeout 60m      # the first 4
LAYER_TIMES=1,2 go test ./cmd/restate-looper -run TestLayers -count=1 -v -parallel 2 -timeout 120m   # all 8; what is done is skipped
python3 -I experiment/compact.py <results> > results.json
```
