package loop

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"restate-looper/internal/codexrpc"
	"restate-looper/internal/ledger"
)

// Approving and merging rest on an independent review of exactly this commit.
func TestMergingNeedsAReviewThatAllowsIt(t *testing.T) {
	good := codexrpc.Opinion{Verdict: "approve_advisory", Decider: "looper", Findings: []codexrpc.ReviewFinding{{Severity: "low"}}}
	blocked, person, unsure := good, good, good
	blocked.Findings = []codexrpc.ReviewFinding{{Blocking: true}}
	person.Decider = "human"
	unsure.Verdict = "comment"
	for _, c := range []struct {
		name    string
		opinion codexrpc.Opinion
		after   func(*fake) // between the review and the merge
		action  string
		acted   []string
		want    string
	}{
		{"merge", good, nil, "merge", []string{"merge@A"}, "merge: done"},
		{"approve", good, nil, "approve", []string{"approve@A"}, "approve: done"},
		{"blocking finding", blocked, nil, "merge", nil, "does not approve"},
		{"blocking finding, approve", blocked, nil, "approve", nil, "does not approve"},
		{"no verdict", unsure, nil, "merge", nil, "does not approve"},
		{"left to a person: whether they agreed is for the model to read", person, nil, "merge", []string{"merge@A"}, "merge: done"},
		{"new commit", good, func(f *fake) { f.head = "B" }, "merge", nil, "no independent review"},
		{"new review policy", good, func(f *fake) { f.policy = "2" }, "merge", nil, "no independent review"},
		{"new target branch", good, func(f *fake) { f.base = "v3" }, "merge", nil, "no independent review"},
		{"other branch", good, func(f *fake) { f.noMerge = true }, "merge", nil, "people merge"},
		{"taking it back needs no review", blocked, nil, "cancel_merge", []string{"cancel_merge@A"}, "done"},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(t)
				quietRepo(f)
				f.review = func() (*codexrpc.Opinion, error) { return &c.opinion, nil }
				merge := false
				f.judge = func(m ledger.Matter, _ int, _ string) (Judgment, error) {
					if m == home {
						return Judgment{}, nil
					}
					f.mu.Lock()
					defer f.mu.Unlock()
					if merge {
						return Judgment{Steps: []Step{{Action: c.action}}}, nil
					}
					return Judgment{Steps: []Step{{Action: "review"}}}, nil
				}
				l, stop := f.run()
				defer stop()
				f.add(l, pr, "c", "comment", "")
				pass(time.Minute)
				f.mu.Lock()
				merge = true
				if c.after != nil {
					c.after(f)
				}
				f.mu.Unlock()
				f.add(l, pr, "d", "comment", "")
				pass(time.Minute)
				es, _ := f.l.Entries(pr)
				last, err := f.l.Read(pr, es[len(es)-1])
				f.mu.Lock()
				defer f.mu.Unlock()
				if err != nil || !slices.Equal(f.acted, c.acted) || !strings.Contains(last.Text, c.want) {
					t.Fatalf("%v, %q %v", f.acted, last.Text, err)
				}
			})
		})
	}
}
