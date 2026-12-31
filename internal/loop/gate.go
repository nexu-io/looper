package loop

import (
	"context"
	"errors"
	"fmt"
	"math"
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
	// Hear puts what people did lately on GitHub into the ledger, for when no event has told it yet.
	Hear(ctx context.Context, m ledger.Matter, since time.Time) error
	// State is asked again right before acting.
	State(ctx context.Context, m ledger.Matter) (State, error)
	// CanAct says where public steps are allowed.
	CanAct(repo string) bool
	// Agreed says whether a person approves merging this commit, after a review left it to one.
	Agreed(ctx context.Context, m ledger.Matter, head string, since time.Time) (bool, error)
	// Needs says what a public step needs, or that it is not allowed at all.
	Needs(m ledger.Matter, step Step) (ghclient.Needs, error)
	// Before describes what the step will change and GitHub will not remember, so it can be undone.
	Before(ctx context.Context, m ledger.Matter, step Step) (string, error)
	// Act carries out a public step. now is the state it was checked against. A merge asks still
	// right before it is submitted.
	Act(ctx context.Context, m ledger.Matter, now State, step Step, still func() error) (string, error)
}

// State is what a step depends on.
type State struct {
	ghclient.Status
	MayMerge bool     // Looper may approve and merge into this pull request's branch
	Can      []string // the abilities that can be used on it
}

// finish carries out the steps of the last judgment that have no outcome yet. This is the only
// place where Looper changes anything outside.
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
		if len(open) == 0 {
			return nil
		}
		i := open[0]
		if err := l.carryOut(m, st, stepID(st.lastAt.ID, i), st.last.Steps[i]); err != nil {
			return err
		}
	}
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
			return l.do(m, st, id, step)
		}); err != nil {
			return err
		}
		f.Quiet = f.Kind != kindMovedOn
	}
	f.ID, f.Text = id, step.Action+": "+f.Text
	if f.Kind == kindRefused {
		// The model can often put it right once it reads why. The same answer again changes nothing, and
		// neither does another failed try of an ability: its errors differ in names and times, and each is paid for.
		_, ability := l.Abilities[step.Action]
		before, err := l.facts(m, kindRefused)
		if err != nil {
			return err
		}
		f.Quiet = slices.ContainsFunc(before, func(b ledger.Fact) bool {
			return b.Text == ledger.HideSecrets(f.Text) || ability && strings.HasPrefix(b.Text, step.Action+": ")
		})
	}
	return l.record(m, f)
}

func notDone(format string, a ...any) ledger.Fact {
	return ledger.Fact{Kind: kindNotDone, Text: fmt.Sprintf(format, a...)}
}

func refused(err error) ledger.Fact {
	return ledger.Fact{Kind: kindRefused, Text: fmt.Sprintf("failed: %v", err)}
}

// do is the gate. It returns the outcome as a fact. An error means there is no outcome yet: the
// step stays open and is tried again later.
func (l *Loop) do(m ledger.Matter, st *state, id string, step Step) (ledger.Fact, error) {
	needs := ghclient.Nothing
	ability, isAbility := l.Abilities[step.Action]
	switch step.Action {
	case "tell":
		if l.Tell == nil {
			return notDone("only recorded as a proposal"), nil
		}
		if strings.TrimSpace(step.Text) == "" || step.To != "" || step.Request != nil {
			return refused(errors.New("tell needs text only")), nil
		}
		if err := l.Tell(l.ctx, fingerprint(m.Repo)+"-"+id, m.String()+"\n"+step.Text); err != nil {
			// The command's error may contain the private message.
			return refused(errors.New("message not sent: lark-cli failed")), nil
		}
		return ledger.Fact{Kind: "did-tell", Text: "sent privately"}, nil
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
			return refused(err), nil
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
			return l.actInPublic(m, id, State{}, step, l.PublicPerDay)
		}
	default:
		if !isAbility {
			return notDone("only recorded as a proposal"), nil
		}
	}
	now, err := l.World.State(l.ctx, m)
	switch {
	case errors.Is(err, ErrFinal):
		return notDone("could not read the current state: %v", err), nil
	case err != nil:
		return ledger.Fact{}, err
	case l.outside(m, now.Base):
		return notDone("it goes into %q, and Looper only looks after %q here", now.Base, l.Bases[m.Repo]), nil
	case now.Head != st.last.Head:
		return ledger.Fact{Kind: kindMovedOn, Text: "not done: new commits arrived after this was decided"}, nil
	case !now.Open && (step.Action == "review" || isAbility):
		return notDone("it is no longer open"), nil
	case step.Action == "review":
		return l.askReview(m, now)
	case isAbility:
		if now.Shared && slices.ContainsFunc(st.entries, func(e ledger.Entry) bool {
			if e.Kind == kindNotDone || e.Kind == kindRefused {
				for i, earlier := range st.last.Steps {
					if e.ID == stepID(st.lastAt.ID, i) {
						return earlier.Action != "tell"
					}
				}
			}
			return false
		}) {
			return notDone("this is somebody else's work, and a step before did not happen, which may have told them"), nil
		}
		if now.Shared && !now.Conflict && !st.told(m) {
			return ledger.Fact{Kind: kindRefused, Text: "this is somebody else's work, and no comment posted in a step before told them"}, nil
		}
		return l.use(ability, m, id, now, step)
	case needs >= ghclient.Branch && !now.MayMerge:
		return notDone("only recorded as a proposal: people merge into this branch"), nil
	case needs == ghclient.Harmless:
		_, o, err := l.reviewOf(m, now)
		if err != nil {
			return ledger.Fact{}, err
		}
		if o == nil || !o.SafeToRun {
			return notDone("no independent review of this commit says it is safe to run"), nil
		}
	case needs == ghclient.Reviewed && now.Draft:
		return notDone("it is a draft"), nil
	case needs == ghclient.Branch: // taking a merge back must never wait for tomorrow
		return l.actInPublic(m, id, now, step, math.MaxInt)
	case needs == ghclient.Reviewed:
		if err := l.mayStillMerge(m, now); errors.Is(err, ErrFinal) {
			return notDone("%v", err), nil
		} else if err != nil {
			return ledger.Fact{}, err
		}
	}
	return l.actInPublic(m, id, now, step, l.PublicPerDay)
}

// told says whether a step of the last judgment surely put a comment on it.
func (st *state) told(m ledger.Matter) bool {
	comments := fmt.Sprintf("issues/%d/comments", m.Number)
	return slices.ContainsFunc(st.entries, func(e ledger.Entry) bool {
		for i, s := range st.last.Steps {
			if e.ID == stepID(st.lastAt.ID, i) && e.Kind == "did-github" && s.Request.Method == "POST" && strings.Trim(s.Request.Path, "/") == comments {
				return true
			}
		}
		return false
	})
}

// mayStillMerge is asked before approving and again before submitting the merge: somebody may have
// objected since this was decided, even a moment ago.
func (l *Loop) mayStillMerge(m ledger.Matter, now State) error {
	st, err := l.load(m)
	if err != nil {
		return err
	}
	if err := l.World.Hear(l.ctx, m, st.lastAt.Seen.Add(-time.Hour)); err != nil {
		return fmt.Errorf("read what people said: %w", err)
	}
	if st, err = l.load(m); err != nil {
		return err
	}
	if slices.ContainsFunc(st.news, st.wakes) { // which wakes the model already
		return fmt.Errorf("%w: something else happened since this was decided", ErrFinal)
	}
	missing, err := l.reviewMissing(m, now)
	if err == nil && missing != "" {
		err = fmt.Errorf("%w: %s", ErrFinal, missing)
	}
	return err
}

// use does what an ability is for. Whatever goes wrong is an outcome: trying again by itself would pay again.
// The model reads the first failure at once, and later ones at its next look.
func (l *Loop) use(a Ability, m ledger.Matter, id string, now State, step Step) (ledger.Fact, error) {
	if !slices.Contains(now.Can, step.Action) {
		return notDone("only recorded as a proposal"), nil
	}
	if tried, err := l.Ledger.Has(m, id+".run"); err != nil {
		return ledger.Fact{}, err
	} else if tried { // it may have changed something, such as opened a pull request
		return ledger.Fact{Kind: kindMovedOn, Text: "Looper was interrupted while this was being written. See what is there, then decide again."}, nil
	}
	if ok, err := l.Pay(m, ledger.Fact{ID: id + ".run", Kind: a.Paid}); err != nil {
		return ledger.Fact{}, err
	} else if !ok {
		return notDone("%v", errNoCalls), nil
	}
	review, _, err := l.reviewOf(m, now)
	if err != nil {
		return ledger.Fact{}, err
	}
	done, result, err := a.Do(codexrpc.Traced(l.ctx, l.Ledger.Trace(m, id)), m, now, step.Text, review.Text)
	switch {
	case l.ctx.Err() != nil:
		return ledger.Fact{}, l.ctx.Err()
	case err != nil:
		return refused(err), nil
	case !done: // what now is for the model to say
		return ledger.Fact{Kind: kindMovedOn, Text: result}, nil
	}
	return ledger.Fact{Kind: "did-" + step.Action, Text: result}, nil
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

func (l *Loop) actInPublic(m ledger.Matter, id string, now State, step Step, limit int) (ledger.Fact, error) {
	// Reserved before acting, so a crash in between cannot make room for one more. Each day it is
	// tried on counts.
	today := time.Now().UTC().Truncate(24 * time.Hour)
	reservation := ledger.Fact{ID: id + ".act." + today.Format(time.DateOnly), Kind: kindActing}
	reserved, err := l.Ledger.Has(m, reservation.ID)
	if err == nil && !reserved {
		var before string
		before, err = l.World.Before(l.ctx, m, step)
		if errors.Is(err, ErrFinal) {
			return refused(err), nil
		}
		if err != nil {
			return ledger.Fact{}, err
		}
		reservation.Text = before
		one := func(kind string) int { return map[string]int{kindActing: 1}[kind] }
		reserved, err = l.reserve(m, reservation, []string{m.Repo}, today, limit, one)
	}
	if err != nil {
		return ledger.Fact{}, err
	}
	if !reserved {
		return notDone("today's limit for public steps is reached"), nil
	}
	outcome, err := l.World.Act(l.ctx, m, now, step, func() error { return l.mayStillMerge(m, now) })
	if errors.Is(err, ErrFinal) {
		return refused(err), nil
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
