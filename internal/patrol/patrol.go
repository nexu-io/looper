// Package patrol looks for what several matters of a repository share.
package patrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"restate-looper/internal/codexrpc"
	"restate-looper/internal/ledger"
)

const (
	Kind = "patrol" // what a look at all matters together found; quiet, unlike the notes it leaves

	Every  = 4 * time.Hour
	window = 24 * time.Hour // how far back it looks
)

// Note is something that several matters share, for those where somebody can use it.
type Note struct {
	To   []int  `json:"to"`
	Text string `json:"text"`
}

// Patrol is what it needs of the loop, and a model to ask.
type Patrol struct {
	Ledger *ledger.Ledger
	Pay    func(m ledger.Matter, f ledger.Fact) (bool, error) // records a model call, if there is room for it
	Wake   func(m ledger.Matter) error
	Ask    func(ctx context.Context, repo ledger.Matter, list string) ([]Note, int64, error)
}

var schema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["notes"],"properties":{"notes":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["to","text"],"properties":{"to":{"type":"array","items":{"type":"integer"}},"text":{"type":"string"}}}}}}`)

// Asker asks Codex what the matters share, with patrol.md read each time.
func Asker(codex *codexrpc.Client, facts *ledger.Ledger, policiesDir, model string) func(context.Context, ledger.Matter, string) ([]Note, int64, error) {
	return func(ctx context.Context, repo ledger.Matter, list string) ([]Note, int64, error) {
		policy, err := os.ReadFile(filepath.Join(policiesDir, "patrol.md"))
		if err != nil {
			return nil, 0, err
		}
		dir, err := filepath.Abs(facts.RepoDir(repo.Repo))
		if err != nil {
			return nil, 0, err
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		var out struct{ Notes []Note }
		tokens, err := codex.Ask(ctx, codexrpc.Question{Instructions: string(policy), Prompt: list, Dir: dir, Model: model, Schema: schema}, &out)
		return out.Notes, tokens, err
	}
}

// After has a model read what all matters of a repository concluded lately, side by side: whoever looks
// after one does not see what many share. It follows a look at the repository, at most every four
// hours and only if there is something new. All it can do is leave notes, which are read at once.
func (p Patrol) After(ctx context.Context, repo ledger.Matter) error {
	if repo.Number != 0 {
		return nil
	}
	own, err := p.Ledger.Entries(repo)
	if err != nil {
		return err
	}
	now, last, saw := time.Now(), time.Time{}, time.Time{} // last ended then, and knows what came before saw
	var said strings.Builder
	for _, e := range own {
		if e.Kind != Kind {
			continue
		}
		f, err := p.Ledger.Read(repo, e)
		if err != nil {
			return err
		}
		last, saw = e.Seen, f.At
		if now.Sub(last) < window {
			fmt.Fprintf(&said, "%s\n%s\n", e.Seen.Format("01-02 15:04"), f.Text)
		}
	}
	if now.Sub(last) < Every {
		return nil
	}
	matters, err := p.Ledger.Matters(repo.Repo)
	if err != nil {
		return err
	}
	var list strings.Builder
	listed, news := map[int]bool{}, false
	for _, m := range matters[1:] {
		entries, err := p.Ledger.Entries(m)
		if err != nil {
			return err
		}
		about, judged, err := p.concluded(m, entries, now.Add(-window))
		if err != nil {
			return err
		}
		if about != "" {
			list.WriteString(about)
			listed[m.Number], news = true, news || judged.After(saw)
		}
	}
	if !news || len(listed) < 2 {
		return nil
	}
	id := fmt.Sprintf("patrol-%d", now.Unix())
	if ok, err := p.Pay(repo, ledger.Fact{ID: id + ".call", Kind: ledger.Judging}); err != nil || !ok {
		return err
	}
	notes, tokens, err := p.Ask(codexrpc.Traced(ctx, p.Ledger.Trace(repo, id)), repo, fmt.Sprintf("It is %s.\n\n# What each concluded last\n\n%s\n# What you already said\n\n%s", now.UTC().Format(time.RFC3339), &list, &said))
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
			if failed := p.record(m, ledger.Fact{ID: fmt.Sprintf("note-%s.%d", id, i), Kind: ledger.Note,
				Text: "From a look at what all matters concluded, which knows no more than that:\n" + n.Text}); failed != nil {
				err = errors.Join(err, failed)
				continue
			}
			at, err = append(at, fmt.Sprintf("#%d", number)), errors.Join(err, p.Wake(m))
		}
		if len(at) > 0 {
			left++
			fmt.Fprintf(&found, "- at %s: %s\n", strings.Join(at, ", "), n.Text)
		}
	}
	fmt.Printf("[loop] %s: patrol of %d matters -> %d findings, %d tokens\n", repo, len(listed), left, tokens)
	return errors.Join(err, p.record(repo, ledger.Fact{ID: id, Kind: Kind, At: now.UTC(), Quiet: true, Text: fmt.Sprintf("%d matters, %d tokens\n%s", len(listed), tokens, &found)}))
}

// concluded is what the last judgment of a matter says, shortened, and the last thing that went wrong.
// It is empty if nobody looked since then.
func (p Patrol) concluded(m ledger.Matter, entries []ledger.Entry, since time.Time) (about string, at time.Time, err error) {
	wrong := ""
	for _, e := range slices.Backward(entries) {
		if e.Seen.Before(since) {
			break
		}
		switch e.Kind {
		case ledger.Judgment:
			if about != "" {
				continue
			}
			f, err := p.Ledger.Read(m, e)
			if err != nil {
				return "", at, err
			}
			var j struct {
				Assessment       string
				NextCheckMinutes int
			}
			if err := json.Unmarshal([]byte(f.Text), &j); err != nil {
				return "", at, fmt.Errorf("%s: %w", e.Name, err)
			}
			line, err := p.Ledger.Line(m, entries)
			if err != nil {
				return "", at, err
			}
			at = e.Seen
			about = fmt.Sprintf("%s  %s, next look in %d minutes: %s\n", line, at.Format("01-02 15:04"), j.NextCheckMinutes, short(j.Assessment, 400))
		case "ci-failed", ledger.NotDone, ledger.Refused:
			if wrong != "" {
				continue
			}
			f, err := p.Ledger.Read(m, e)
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

func (p Patrol) record(m ledger.Matter, f ledger.Fact) error {
	f.Source, f.By = "looper", "looper"
	if f.At.IsZero() {
		f.At = time.Now().UTC()
	}
	_, err := p.Ledger.Add(m, f)
	return err
}

// short puts the beginning of a text on one line.
func short(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}
