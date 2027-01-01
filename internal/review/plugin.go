package review

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"restate-looper/internal/codexrpc"
	"restate-looper/internal/ledger"
)

// Plugin gives reviews evidence that the code of one commit does not hold. It can do nothing else: the
// reviewer checks what it says, and only new evidence gets an approved commit looked at again. A policy
// names those it uses. One whose code changes gets a new name, because that is what the policy's hash sees.
type Plugin interface {
	About() string // tells the reviewer what the evidence is and how to treat it
	// Evidence is what there is about a commit that was checked out, by an ID without spaces.
	Evidence(ctx context.Context, r *Reviews, m ledger.Matter, commit string) (map[string]string, error)
	// Reaches lists the approved pull requests that a review which holds m may be evidence for.
	Reaches(ctx context.Context, r *Reviews, m ledger.Matter, commit string) ([]ledger.Matter, error)
}

const again = "-again-" // in the ID of a request to look once more at a commit that was approved

// evidence is what the plugins of a pull request's policy have about a commit, without what its finished
// reviews knew if only new evidence counts.
func (r *Reviews) evidence(ctx context.Context, m ledger.Matter, commit string, onlyNew bool) (text string, ids []string, err error) {
	policy, err := r.policy(m)
	if err != nil {
		return "", nil, err
	}
	var texts []string
	for _, name := range policy.Plugins {
		p := r.Plugins[name]
		found, err := p.Evidence(ctx, r, m, commit)
		if err != nil {
			return "", nil, err
		}
		if onlyNew {
			knew, err := r.knew(m, commit)
			if err != nil {
				return "", nil, err
			}
			maps.DeleteFunc(found, func(id, _ string) bool { return knew[id] })
		}
		if len(found) > 0 {
			texts = append(texts, p.About()+"\n\n"+strings.Join(slices.Sorted(maps.Values(found)), "\n\n"))
			ids = append(ids, slices.Sorted(maps.Keys(found))...)
		}
	}
	return strings.Join(texts, "\n\n"), ids, nil
}

// knew finds the evidence that the finished reviews of this commit were told of. Only the last attempt of
// each counts: it is the one that gave the result.
func (r *Reviews) knew(m ledger.Matter, commit string) (map[string]bool, error) {
	facts, err := r.Ledger.Facts(m, Paid, Done)
	told, out := map[string]string{}, map[string]bool{}
	for _, f := range facts {
		if f.Commit != commit {
			continue
		}
		if f.Kind == Paid {
			told[f.ID[:strings.LastIndex(f.ID, ".run")]] = f.Text
			continue
		}
		for _, id := range strings.Fields(told[strings.TrimSuffix(f.ID, ".result")]) {
			out[id] = true
		}
	}
	return out, err
}

// Follow comes after every review. One that holds its pull request can be evidence for others that were
// approved. One that approves may have missed evidence that came up meanwhile.
func (r *Reviews) Follow(ctx context.Context, m ledger.Matter, commit string, o *codexrpc.Opinion) error {
	if approves(o) {
		_, err := r.lookAgain(ctx, m)
		return err
	}
	policies, err := r.Policies()
	if err != nil || takenBack(policies, policyOf(commit)) || !slices.ContainsFunc(o.Findings, isBlocking) {
		return err
	}
	for name, p := range r.Plugins {
		if !slices.ContainsFunc(policies, func(p Policy) bool { return slices.Contains(p.Plugins, name) }) {
			continue
		}
		others, err := p.Reaches(ctx, r, m, commit)
		if err != nil {
			return err
		}
		for _, other := range others {
			if asked, err := r.reach(ctx, other); err != nil {
				r.Report(fmt.Errorf("%s: %w", other, err))
			} else if asked {
				r.Loop.WakeOrRetry(other)
			}
		}
	}
	return nil
}

// reach is lookAgain for a pull request whose approval may be about a commit that is no longer current.
func (r *Reviews) reach(ctx context.Context, m ledger.Matter) (bool, error) {
	last, _, err := r.last(m)
	if err != nil {
		return false, err
	}
	now, err := r.Loop.Now(ctx, m)
	if err != nil || !now.Open {
		return false, err
	}
	if subject, err := r.covers(m, now.Head, now.Base); err != nil || last.Commit != subject {
		return false, err
	}
	return r.lookAgain(ctx, m)
}

// lookAgain asks for one more look if the last review approved its commit and no finished review
// of it knew of some evidence. One at a time is enough: when it ends in approval, Follow finds what came
// up meanwhile. So a late approval never follows a hold, no two spend the same attempt, and no evidence is
// paid for twice.
func (r *Reviews) lookAgain(ctx context.Context, m ledger.Matter) (bool, error) {
	last, o, err := r.last(m)
	if err != nil || o == nil || !approves(o) {
		return false, err
	}
	if _, ids, err := r.evidence(ctx, m, last.Commit, true); err != nil || len(ids) == 0 {
		return false, err
	}

	r.asking.Lock()
	defer r.asking.Unlock()
	// Under a policy that was taken back it is not looked at again. The new one has it reviewed anyway.
	policy, err := r.policy(m)
	if err != nil || policyOf(last.Commit) != policy.Hash {
		return false, err
	}
	entries, err := r.Ledger.Entries(m)
	if err != nil {
		return false, err
	}
	requests, err := r.Ledger.Facts(m, Asked)
	if err != nil {
		return false, err
	}
	asked := 0
	for _, f := range requests {
		ended := slices.ContainsFunc(entries, func(e ledger.Entry) bool { return e.ID == f.ID+".result" })
		if !ended && policyOf(f.Commit) == policy.Hash { // one under a policy taken back is being stopped
			return false, nil
		}
		if f.Commit == last.Commit {
			asked++
		}
	}
	latest := ""
	for _, e := range entries {
		if e.Kind == Done {
			latest = e.ID
		}
	}
	if latest != last.ID || asked >= MaxAttempts {
		return false, nil
	}
	return true, r.Ledger.Record(m, ledger.Fact{ID: fmt.Sprintf("%d%s%d", m.Number, again, len(entries)), Kind: Asked, Commit: last.Commit, Quiet: true, Text: "approved before; there is new evidence since"})
}

// last is the latest review of a pull request, whatever it was about. Nil if there is none.
func (r *Reviews) last(m ledger.Matter) (f ledger.Fact, o *codexrpc.Opinion, err error) {
	reviews, err := r.Ledger.Facts(m, Done)
	if err != nil || len(reviews) == 0 {
		return f, nil, err
	}
	f, o = reviews[len(reviews)-1], &codexrpc.Opinion{}
	return f, o, json.Unmarshal([]byte(f.Text), o)
}

// keepDoubts is for a second look. It was asked about something else, so what the review before it left
// to a person or would not run still stands.
func keepDoubts(previous string, o *codexrpc.Opinion) {
	var before codexrpc.Opinion
	if json.Unmarshal([]byte(previous), &before) != nil {
		return
	}
	if before.Decider == "human" {
		if o.Decider == "human" && !strings.Contains(before.DeciderWhy, o.DeciderWhy) {
			before.DeciderWhy += "\n" + o.DeciderWhy
		}
		o.Decider, o.DeciderWhy = "human", before.DeciderWhy
	}
	if !before.SafeToRun {
		o.SafeToRun, o.SafeWhy = false, before.SafeWhy
	}
}

func isBlocking(f codexrpc.ReviewFinding) bool { return f.Blocking }

func approves(o *codexrpc.Opinion) bool {
	return o.Verdict == "approve_advisory" && !slices.ContainsFunc(o.Findings, isBlocking)
}
