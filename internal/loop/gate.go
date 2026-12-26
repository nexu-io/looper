package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"restate-looper/internal/codexrpc"
	ghclient "restate-looper/internal/github"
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
	// Needs says what a public step needs, or that it is not allowed at all.
	Needs(m ledger.Matter, step Step) (ghclient.Needs, error)
	// Before describes what the step will change and GitHub will not remember, so it can be undone.
	Before(ctx context.Context, m ledger.Matter, step Step) (string, error)
	// Act carries out a public step. now is the state it was checked against.
	Act(ctx context.Context, m ledger.Matter, now State, step Step) (string, error)
}

// State is what a step depends on.
type State struct {
	ghclient.Status
	MayMerge bool // Looper may approve and merge into this pull request's branch
}

// finish carries out the steps of the last judgment that have no outcome yet. This is the only
// place where Looper changes anything outside. Steps that wait for a review stay open.
func (l *Loop) finish(m ledger.Matter) error {
	for {
		if l.ctx.Err() != nil {
			return l.ctx.Err() // shutting down: the rest is done, or decided again, after the restart
		}
		st, err := l.load(m) // a review may have ended, or something else happened, since the last step
		if err != nil {
			return err
		}
		open := st.unfinished()
		if len(open) == 0 || st.waiting() {
			return nil
		}
		i := open[0]
		if err := l.carryOut(m, st, stepID(st.lastAt.ID, i), st.last.Steps[i]); err != nil {
			return err
		}
	}
}

const overtaken = "something else happened before the review ended"

// waiting says whether the next step is for after a review that is still running.
func (st *state) waiting() bool {
	open := st.unfinished()
	return len(open) > 0 && st.last.Steps[open[0]].AfterReview && len(st.openReviews()) > 0
}

// unconfirmed says why a step that was decided before the review ended must be decided again. It
// need not wake anybody: whatever is in the way is news itself.
func (st *state) unconfirmed() string {
	var result *ledger.Fact
	for i, f := range st.news {
		switch {
		case f.Kind == kindReview || f.Kind == kindReviewFailed:
			result = &st.news[i]
		case st.wakes(f) || f.Kind == "ci-failed" && f.Commit == st.last.Head:
			return overtaken
		}
	}
	if result == nil {
		if slices.ContainsFunc(st.entries, func(e ledger.Entry) bool { return e.Kind == kindReview && e.Name <= st.last.Through }) {
			return "" // it knew the review; whether that is enough is checked like for any other step
		}
		return "no review was running"
	}
	var o codexrpc.Opinion
	head, _, _ := strings.Cut(result.Commit, "@")
	if result.Kind != kindReview || head != st.last.Head || json.Unmarshal([]byte(result.Text), &o) != nil ||
		o.Verdict != "approve_advisory" || !o.Enough || o.Decider != "looper" || len(o.Findings) > 0 {
		return "read what the review says first"
	}
	return ""
}

// justReleased says whether an earlier step that waited for the review was carried out a moment
// ago. After a restart that is no longer so.
func (st *state) justReleased() bool {
	return slices.ContainsFunc(st.entries, func(e ledger.Entry) bool {
		id, i, _ := strings.Cut(e.ID, ".")
		n, err := strconv.Atoi(i)
		return id == st.lastAt.ID && err == nil && time.Since(e.Seen) < time.Minute && strings.HasPrefix(e.Kind, "did-") && st.last.Steps[n].AfterReview
	})
}

// held says why a step that was decided before the review ended must not happen now.
func (l *Loop) held(m ledger.Matter, id string) (string, error) {
	st, err := l.load(m) // something may have happened since the last try
	if err != nil {
		return "", err
	}
	if tried, _, err := l.before(m, st, id); err != nil || tried {
		return "", err // it may have happened already, which the gate handles
	}
	if why := st.unconfirmed(); why != "" {
		return why, nil
	}
	// Somebody may have spoken without it being reported yet. What Looper does itself moves the
	// time too, so the steps that follow the first one at once are not held against it.
	if st.justReleased() {
		return "", nil
	}
	now, err := l.World.State(l.ctx, m)
	if err == nil && !now.Updated.Equal(st.last.Updated) {
		return overtaken, nil
	}
	return "", err
}

func (l *Loop) carryOut(m ledger.Matter, st *state, id string, step Step) error {
	var f ledger.Fact
	if time.Since(st.lastAt.Seen) > staleAfter {
		// Not quiet: the matter is judged again.
		f = notDone("Looper was interrupted before it could record this step, and much time has passed. Check whether it happened, then decide again.")
	} else {
		var err error
		// Every try starts by reading the current state again.
		if f, err = try(l, func() (ledger.Fact, error) {
			st, err := l.load(m)
			if err != nil {
				return ledger.Fact{}, err
			}
			if step.AfterReview {
				why, err := l.held(m, id)
				if errors.Is(err, ErrFinal) {
					return notDone("could not read the current state: %v", err), nil
				}
				if err != nil || why != "" {
					return notDone("%s", why), err
				}
			}
			return l.do(m, st, id, step)
		}); err != nil {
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
	needs := ghclient.Nothing
	switch step.Action {
	case "note":
		return l.leaveNote(m, id, step)
	case "review":
		if m.Number == 0 {
			return notDone("the repository itself has no code to review; leave a note at the pull request"), nil
		}
	case "github":
		if !l.World.CanAct(m.Repo) {
			return notDone("only recorded as a proposal"), nil
		}
		var err error
		if needs, err = l.World.Needs(m, step); err != nil {
			return notDone("%v", err), nil
		}
		tried, unclear, err := l.before(m, st, id)
		if err != nil {
			return ledger.Fact{}, err
		}
		if unclear && needs != ghclient.Branch { // taking a merge back is always right to do
			return ledger.Fact{Kind: kindMovedOn, Text: "not done: it is unclear what became of an earlier step"}, nil
		}
		if tried && needs != ghclient.Branch {
			// Not repeated blindly: it may have happened, and people may have changed the same thing since.
			return ledger.Fact{Kind: kindMovedOn, Text: "GitHub gave no answer, so it may have happened, wholly or in part. See how it is now, then decide again."}, nil
		}
		if m.Number == 0 {
			return l.actInPublic(m, id, State{}, step)
		}
	default:
		return notDone("only recorded as a proposal"), nil
	}
	now, err := l.World.State(l.ctx, m)
	switch {
	case errors.Is(err, ErrFinal):
		return notDone("could not read the current state: %v", err), nil
	case err != nil:
		return ledger.Fact{}, err
	case now.Head != st.last.Head:
		return ledger.Fact{Kind: kindMovedOn, Text: "not done: new commits arrived after this was decided"}, nil
	case step.Action == "review" && !now.Open:
		return notDone("it is no longer open"), nil
	case step.Action == "review":
		return l.askReview(m, now)
	case needs != ghclient.Nothing && !now.MayMerge:
		return notDone("only recorded as a proposal: people merge into this branch"), nil
	case needs == ghclient.Reviewed && !step.AfterReview && slices.ContainsFunc(st.news, st.wakes):
		return notDone("something else happened since this was decided"), nil // which wakes the model already
	case needs == ghclient.Reviewed:
		if missing, err := l.reviewMissing(m, now); err != nil || missing != "" {
			return notDone("%s", missing), err
		}
	}
	return l.actInPublic(m, id, now, step)
}

// before reports whether a public step was already sent, on whatever day, and whether another step
// of the same judgment has to be looked at first.
func (l *Loop) before(m ledger.Matter, st *state, id string) (tried, unclear bool, err error) {
	entries, err := l.Ledger.Entries(m)
	for _, e := range entries {
		tried = tried || strings.HasPrefix(e.ID, id+".act.")
		unclear = unclear || e.Kind == kindMovedOn && strings.HasPrefix(e.ID, st.lastAt.ID+".")
	}
	return tried, unclear, err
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

func (l *Loop) actInPublic(m ledger.Matter, id string, now State, step Step) (ledger.Fact, error) {
	// Reserved before acting, so a crash in between cannot make room for one more. Each day it is
	// tried on counts.
	today := time.Now().UTC().Truncate(24 * time.Hour)
	reservation := ledger.Fact{ID: id + ".act." + today.Format(time.DateOnly), Kind: kindActing}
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
		reservation.Text = before
		one := func(kind string) int { return map[string]int{kindActing: 1}[kind] }
		reserved, err = l.reserve(m, reservation, []string{m.Repo}, today, l.PublicPerDay, one)
	}
	if err != nil {
		return ledger.Fact{}, err
	}
	if !reserved {
		return notDone("today's limit for public steps is reached"), nil
	}
	outcome, err := l.World.Act(l.ctx, m, now, step)
	if errors.Is(err, ErrFinal) {
		return notDone("failed: %v", err), nil
	}
	if err != nil {
		return ledger.Fact{}, errors.Join(errUnsure, err)
	}
	return ledger.Fact{Kind: "did-" + step.Action, Text: outcome}, nil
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
