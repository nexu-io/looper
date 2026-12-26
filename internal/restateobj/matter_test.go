package restateobj

import "testing"

func TestAppendSignalDropsOnlyOldChecks(t *testing.T) {
	t.Parallel()
	var p []Signal
	p = appendSignal(p, Signal{Event: "issue_comment", Text: "please"})
	for range 3 * maxPending {
		p = appendSignal(p, Signal{Event: "check_run"})
	}
	if len(p) != maxPending || p[0].Text != "please" {
		t.Fatalf("len=%d first=%+v", len(p), p[0])
	}
	var c []Signal
	for range maxPending + 5 {
		c = appendSignal(c, Signal{Event: "issue_comment"})
	}
	if len(c) != maxPending+5 {
		t.Fatalf("comments were dropped: %d left", len(c))
	}
}
