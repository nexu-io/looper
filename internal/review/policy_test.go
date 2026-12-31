package review

import (
	"testing"

	"restate-looper/internal/ledger"
)

// Adopting it changes nothing for those that have it. The rest follow with their next commit.
func TestPolicyAdopted(t *testing.T) {
	facts, err := ledger.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var trials []Policy
	r := &Reviews{Ledger: facts, Policies: func() ([]Policy, error) { return append([]Policy{{Hash: "p"}}, trials...), nil }}
	pr := ledger.Matter{Repo: "o/r", Number: 7}
	if _, err := facts.Add(pr, ledger.Fact{ID: "b", Kind: Asked, Commit: "A@t@main"}); err != nil {
		t.Fatal(err)
	}
	trials = []Policy{{Dir: "try", Hash: "t", Share: 50}}
	before, err := r.covers(pr, "A", "main")
	if err != nil {
		t.Fatal(err)
	}
	r.Policies = func() ([]Policy, error) { return []Policy{{Hash: "t"}}, nil }
	if after, err := r.covers(pr, "A", "main"); err != nil || after != before {
		t.Fatal(before, after, err)
	}
}

func TestDrawIsFairAndApart(t *testing.T) {
	facts, err := ledger.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var trials []Policy
	r := &Reviews{Ledger: facts, Policies: func() ([]Policy, error) { return append([]Policy{{Hash: "p"}}, trials...), nil }}
	trials = []Policy{{Dir: "a", Hash: "a", Share: 50}, {Dir: "b", Hash: "b", Share: 25}}
	got := map[string]int{}
	for n := range 4000 {
		p, err := r.policy(ledger.Matter{Repo: "o/r", Number: n + 1})
		if err != nil {
			t.Fatal(err)
		}
		got[p.Dir]++
	}
	for dir, want := range map[string]int{"a": 2000, "b": 1000, "": 1000} {
		if got[dir] < want-150 || got[dir] > want+150 {
			t.Errorf("%q got %d of 4000, want about %d", dir, got[dir], want)
		}
	}
}
