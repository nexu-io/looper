package loop

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"restate-looper/internal/ledger"
)

// World is GitHub as the loop needs it.
type World interface {
	// Present describes the matter as it is now, for the model to read. who took part in the facts.
	Present(ctx context.Context, m ledger.Matter, who []string) (Present, error)
	// State is asked again right before acting.
	State(ctx context.Context, m ledger.Matter) (State, error)
	// CanAct says where public steps are allowed.
	CanAct(repo string) bool
	// Before describes what the step will change and GitHub will not remember, so it can be undone.
	Before(ctx context.Context, m ledger.Matter, step Step) (string, error)
	// Act carries out a public step. key names it, so one that was already done after since is
	// recognised and not repeated. now is the state it was checked against.
	Act(ctx context.Context, m ledger.Matter, key string, since time.Time, now State, step Step) (string, error)
}

// State is what a step depends on.
type State struct {
	Open bool
	Pull bool
	Head string // the current commit of a pull request

	Base     string // the branch it goes into
	MayMerge bool   // Looper may approve and merge into this pull request's branch
}

// publicActions are visible to everyone on GitHub.
var publicActions = []string{"reply", "ask_human", "label", "edit", "open_issue", "edit_label", "edit_milestone", "github", "approve", "merge", "cancel_merge"}

// mergeActions need permission for the target branch.
var mergeActions = []string{"approve", "merge", "cancel_merge"}

// repoActions belong to the repository alone: they need one place that sees everything.
var repoActions = []string{"open_issue", "edit_label", "edit_milestone"}

// finish carries out the steps of the last judgment that have no outcome yet. This is the only
// place where Looper changes anything outside.
func (l *Loop) finish(m ledger.Matter, st *state) error {
	for _, i := range st.unfinished() {
		if err := l.carryOut(m, st, stepID(st.lastAt.ID, i), st.last.Steps[i]); err != nil {
			return err
		}
	}
	return nil
}

func (l *Loop) carryOut(m ledger.Matter, st *state, id string, step Step) error {
	var f ledger.Fact
	if time.Since(st.lastAt.Seen) > staleAfter {
		// Not quiet: the matter is judged again.
		f = notDone("Looper was interrupted before it could record this step, and much time has passed. Check whether it happened, then decide again.")
	} else {
		var err error
		// Every try starts by reading the current state again.
		if f, err = try(l, func() (ledger.Fact, error) { return l.do(m, st, id, step) }); err != nil {
			return err
		}
		f.Quiet = f.Kind != kindMovedOn
	}
	f.ID, f.Text = id, step.Action+": "+f.Text
	return l.record(m, f)
}

func notDone(format string, a ...any) ledger.Fact {
	return ledger.Fact{Kind: kindNotDone, Text: fmt.Sprintf(format, a...)}
}

// do is the gate. It returns the outcome as a fact. An error means there is no outcome yet: the
// step stays open and is tried again later.
func (l *Loop) do(m ledger.Matter, st *state, id string, step Step) (ledger.Fact, error) {
	if step.Action == "github" || strings.HasPrefix(step.Action, "edit") {
		// An edit is not repeated blindly: people may have changed the same thing since.
		entries, err := l.Ledger.Entries(m)
		if err != nil {
			return ledger.Fact{}, err
		}
		if slices.ContainsFunc(entries, func(e ledger.Entry) bool { return strings.HasPrefix(e.ID, id+".act.") }) {
			return ledger.Fact{Kind: kindMovedOn, Text: "GitHub gave no answer, so it may have happened, wholly or in part. See how it is now, then decide again."}, nil
		}
	}
	switch {
	case step.Action == "note":
		return l.leaveNote(m, id, step)
	case step.Action != "review" && !slices.Contains(publicActions, step.Action):
		return notDone("only recorded as a proposal"), nil
	case slices.Contains(repoActions, step.Action) && m.Number != 0:
		return notDone("only the repository does this; leave it a note"), nil
	case slices.Contains(repoActions, step.Action):
		return l.actInPublic(m, id, st.lastAt.Seen, State{}, step)
	case m.Number == 0:
		return notDone("the repository itself has no thread or code; leave a note at the issue or pull request"), nil
	}
	now, err := l.World.State(l.ctx, m)
	switch {
	case errors.Is(err, ErrFinal):
		return notDone("could not read the current state: %v", err), nil
	case err != nil:
		return ledger.Fact{}, err
	case !now.Open && step.Action != "github" && (step.Action != "edit" || step.IssueChange == nil || step.IssueChange.State != "open"):
		return notDone("it is no longer open"), nil
	case now.Head != st.last.Head:
		return ledger.Fact{Kind: kindMovedOn, Text: "not done: new commits arrived after this was decided"}, nil
	}
	if step.Action == "review" {
		return l.askReview(m, now)
	}
	if slices.Contains(mergeActions, step.Action) {
		if !now.MayMerge {
			return notDone("only recorded as a proposal: people merge into this branch"), nil
		}
		if step.Action != "cancel_merge" {
			if missing, err := l.reviewMissing(m, now); err != nil || missing != "" {
				return notDone("%s", missing), err
			}
		}
	}
	return l.actInPublic(m, id, st.lastAt.Seen, now, step)
}

func (l *Loop) leaveNote(m ledger.Matter, id string, step Step) (ledger.Fact, error) {
	to := ledger.Matter{Repo: m.Repo}
	if step.To != "repo" {
		n, err := strconv.Atoi(strings.TrimPrefix(step.To, "#"))
		if err != nil || n <= 0 {
			return notDone("%q is neither \"repo\" nor a number", step.To), nil
		}
		to.Number = n
		known, err := l.Ledger.Entries(to)
		if err != nil {
			return ledger.Fact{}, err
		}
		if len(known) == 0 {
			return notDone("nothing is known about %s", to), nil
		}
	}
	if to == m {
		return notDone("a note goes to another matter"), nil
	}
	if err := l.record(to, ledger.Fact{ID: "note-" + id, Kind: kindNote, Text: fmt.Sprintf("From the one looking after %s:\n%s", m, step.Text)}); err != nil {
		return ledger.Fact{}, err
	}
	return ledger.Fact{Kind: "note-left", Text: "left at " + to.String()}, l.Wake(to)
}

func (l *Loop) actInPublic(m ledger.Matter, id string, since time.Time, now State, step Step) (ledger.Fact, error) {
	if !l.World.CanAct(m.Repo) {
		return notDone("only recorded as a proposal"), nil
	}
	// Reserved before acting, so a crash in between cannot make room for one more. Each day it is
	// tried on counts.
	today := time.Now().UTC().Truncate(24 * time.Hour)
	reservation := ledger.Fact{ID: id + ".act." + today.Format(time.DateOnly), Kind: kindActing, Text: step.Action}
	reserved, err := l.Ledger.Has(m, reservation.ID)
	if err == nil && !reserved {
		var before string
		before, err = l.World.Before(l.ctx, m, step)
		if errors.Is(err, ErrFinal) {
			return notDone("failed: %v", err), nil
		}
		if err != nil {
			return ledger.Fact{}, err
		}
		reservation.Text = strings.TrimSpace(step.Action + "\n" + before)
		one := func(kind string) int { return map[string]int{kindActing: 1}[kind] }
		reserved, err = l.reserve(m, reservation, []string{m.Repo}, today, l.PublicPerDay, one)
	}
	if err != nil {
		return ledger.Fact{}, err
	}
	if !reserved {
		return notDone("today's limit for public steps is reached"), nil
	}
	outcome, err := l.World.Act(l.ctx, m, id, since, now, step)
	if errors.Is(err, ErrFinal) {
		return notDone("failed: %v", err), nil
	}
	if err != nil {
		return ledger.Fact{}, errors.Join(errUnsure, err)
	}
	return ledger.Fact{Kind: "did-" + strings.ReplaceAll(step.Action, "_", "-"), Text: outcome}, nil
}

// errUnsure: GitHub may still be working on it, so look for the result later instead of asking again at once.
var errUnsure = errors.New("no answer to a public step")

// try gives GitHub three chances.
func try[T any](l *Loop, f func() (T, error)) (out T, err error) {
	for wait := time.Second; ; wait *= 4 {
		if out, err = f(); err == nil || wait > 4*time.Second || errors.Is(err, ErrFinal) || errors.Is(err, errUnsure) {
			return out, err
		}
		select {
		case <-l.ctx.Done():
			return out, l.ctx.Err()
		case <-time.After(wait):
		}
	}
}

// ErrFinal marks failures of the World that trying again cannot fix.
var ErrFinal = errors.New("cannot succeed")
