package loop

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"restate-looper/internal/ledger"
)

const (
	kindPatrol = "patrol" // what a look at all matters together found; quiet, like the notes it leaves

	patrolEvery  = 4 * time.Hour
	patrolWindow = 24 * time.Hour // how far back it looks
)

// PatrolNote is something that several matters share, for those where somebody can use it.
type PatrolNote struct {
	To   []int  `json:"to"`
	Text string `json:"text"`
}

// patrol has a model read what all matters of a repository concluded lately, side by side: whoever looks
// after one does not see what many share. It follows a look at the repository, at most every four
// hours and only if there is something new. All it can do is leave notes. They wake nobody and stop no merge.
func (l *Loop) patrol(repo ledger.Matter, st *state) error {
	now, last, saw := time.Now(), time.Time{}, time.Time{} // last ended then, and knows what came before saw
	var said strings.Builder
	for _, e := range st.entries {
		if e.Kind != kindPatrol {
			continue
		}
		f, err := l.Ledger.Read(repo, e)
		if err != nil {
			return err
		}
		last, saw = e.Seen, f.At
		if now.Sub(last) < patrolWindow {
			fmt.Fprintf(&said, "%s\n%s\n", e.Seen.Format("01-02 15:04"), f.Text)
		}
	}
	if now.Sub(last) < patrolEvery {
		return nil
	}
	matters, err := l.Ledger.Matters(repo.Repo)
	if err != nil {
		return err
	}
	var list strings.Builder
	listed, news := map[int]bool{}, false
	for _, m := range matters[1:] {
		entries, err := l.Ledger.Entries(m)
		if err != nil {
			return err
		}
		about, judged, err := l.concluded(m, entries, now.Add(-patrolWindow))
		if err != nil {
			return err
		}
		if about != "" {
			if err := l.checkBase(m); errors.Is(err, errOutside) {
				continue
			} else if err != nil {
				return err
			}
			list.WriteString(about)
			listed[m.Number], news = true, news || judged.After(saw)
		}
	}
	if !news || len(listed) < 2 {
		return nil
	}
	id := fmt.Sprintf("patrol-%d", now.Unix())
	if ok, err := l.payFor(repo, ledger.Fact{ID: id + ".call", Kind: kindJudging}); err != nil || !ok {
		return err
	}
	notes, tokens, err := l.Patrol(l.ctx, repo, fmt.Sprintf("It is %s.\n\n# What each concluded last\n\n%s\n# What you already said\n\n%s", now.UTC().Format(time.RFC3339), &list, &said))
	if err != nil {
		return fmt.Errorf("patrol: %w", err)
	}
	var found strings.Builder
	left := 0
	for i, n := range notes {
		slices.Sort(n.To)
		var at []string
		for _, number := range slices.Compact(n.To) {
			if !listed[number] {
				continue
			}
			m := ledger.Matter{Repo: repo.Repo, Number: number}
			if failed := l.checkBase(m); failed != nil {
				if !errors.Is(failed, errOutside) {
					err = errors.Join(err, failed)
				}
				continue
			}
			if failed := l.record(m, ledger.Fact{ID: fmt.Sprintf("note-%s.%d", id, i), Kind: kindNote, Quiet: true,
				Text: "From a look at what all matters concluded, which knows no more than that:\n" + n.Text}); failed != nil {
				err = errors.Join(err, failed)
				continue
			}
			at = append(at, fmt.Sprintf("#%d", number))
		}
		if len(at) > 0 {
			left++
			fmt.Fprintf(&found, "- at %s: %s\n", strings.Join(at, ", "), n.Text)
		}
	}
	fmt.Printf("[loop] %s: patrol of %d matters -> %d findings, %d tokens\n", repo, len(listed), left, tokens)
	return errors.Join(err, l.record(repo, ledger.Fact{ID: id, Kind: kindPatrol, At: now.UTC(), Quiet: true, Text: fmt.Sprintf("%d matters, %d tokens\n%s", len(listed), tokens, &found)}))
}

// concluded is what the last judgment of a matter says, shortened, and the last thing that went wrong.
// It is empty if nobody looked since then.
func (l *Loop) concluded(m ledger.Matter, entries []ledger.Entry, since time.Time) (about string, at time.Time, err error) {
	wrong := ""
	for _, e := range slices.Backward(entries) {
		if e.Seen.Before(since) {
			break
		}
		switch e.Kind {
		case kindJudgment:
			if about != "" {
				continue
			}
			j, err := l.readJudgment(m, e)
			if err != nil {
				return "", at, err
			}
			line, err := l.line(m, entries)
			if err != nil {
				return "", at, err
			}
			at = e.Seen
			about = fmt.Sprintf("%s  %s, next look in %d minutes: %s\n", line, at.Format("01-02 15:04"), j.NextCheckMinutes, short(j.Assessment, 400))
		case "ci-failed", kindNotDone, kindRefused:
			if wrong != "" {
				continue
			}
			f, err := l.Ledger.Read(m, e)
			if err != nil {
				return "", at, err
			}
			wrong = fmt.Sprintf("  %s %s: %s\n", e.Seen.Format("01-02 15:04"), e.Kind, short(f.Text, 200))
		}
	}
	if about == "" {
		return "", at, nil
	}
	return about + wrong, at, nil
}

// short puts the beginning of a text on one line.
func short(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}
