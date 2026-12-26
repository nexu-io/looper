package restateobj

import "testing"

func TestAppendSignalDropsOnlyOldChecks(t *testing.T) {
	t.Parallel()
	var p []Signal
	p = appendSignal(p, Signal{Event: "issue_comment", Text: "please"})
	for range 3 * stewardMaxPending {
		p = appendSignal(p, Signal{Event: "check_run"})
	}
	if len(p) != stewardMaxPending || p[0].Text != "please" {
		t.Fatalf("len=%d first=%+v", len(p), p[0])
	}
	var c []Signal
	for range stewardMaxPending + 5 {
		c = appendSignal(c, Signal{Event: "issue_comment"})
	}
	if len(c) != stewardMaxPending+5 {
		t.Fatalf("comments were dropped: %d left", len(c))
	}
}
