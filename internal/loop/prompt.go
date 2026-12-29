package loop

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"restate-looper/internal/ledger"
)

// Present is a matter as GitHub shows it now.
type Present struct {
	Goals  string            // LOOPER.md, or what stands in for it
	You    string            // the account Looper posts as
	People map[string]string // login -> repository permission
	Now    any               // shown as JSON
	Head   string            // the current commit of a pull request

	Requests  []string // what may be done to it on GitHub
	Proposals []string // what is only recorded
	MayFix    bool     // whether a change can be written for it
}

const (
	promptFacts = 60_000 // bytes of facts put in front of the model; it can look up the rest
	promptFact  = 6_000  // bytes of one fact

	looksInVain = 2 // looks in a row that found nothing new, from which on the model is told
)

// prompt shows the matter's facts, oldest first so that most of it stays the same from one look
// to the next, and then the present.
func (l *Loop) prompt(m ledger.Matter, st *state) (text string, present Present, err error) {
	isNew := map[string]bool{}
	for _, f := range st.news {
		isNew[f.ID] = true
	}
	var shown, who []string
	room, left := promptFacts, 0
	for _, e := range slices.Backward(st.entries) {
		// New words and the last judgment are never dropped. CI results are, because the present shows them.
		must := isNew[e.ID] && !isCI(e.Kind) || st.last != nil && e.ID == st.lastAt.ID
		if e.Kind == "ci-progress" || e.Kind == kindJudging || e.Kind == kindActing || e.Kind == KindCause || (room <= 0 && !must) {
			left++
			continue
		}
		f, err := l.Ledger.Read(m, e)
		if err != nil {
			return "", present, err
		}
		s := render(f, isNew[f.ID])
		room -= len(s)
		shown = append(shown, s)
		if f.By != "looper" && !slices.Contains(who, f.By) {
			who = append(who, f.By)
		}
	}
	slices.Reverse(shown)
	present, err = l.World.Present(l.ctx, m, who)
	if err != nil {
		return "", present, err
	}
	if err := l.writeIndex(m.Repo); err != nil {
		return "", present, err
	}

	folder := "repo"
	if m.Number != 0 {
		folder = fmt.Sprint(m.Number)
	}
	acts := []string{"note"}
	if l.Tell != nil {
		acts = append(acts, "tell")
	}
	if m.Number != 0 {
		acts = append(acts, "review")
	}
	if present.MayFix {
		acts = append(acts, "fix")
	}
	if len(present.Requests) > 0 {
		acts = append(acts, "github")
	}
	now, err := json.Marshal(map[string]any{"you": present.You, "people": present.People, "actionsThatHappen": acts, "github": present.Now})
	if err != nil {
		return "", present, err
	}
	looks, since := l.inVain(m, st)
	present.Goals = strings.TrimSpace(present.Goals)
	var b strings.Builder
	fmt.Fprintf(&b, "You are looking after %s. Its facts are in the folder %s/.\n\n# Goals of the repository\n\n%s\n\n# Facts\n\n", m, folder, present.Goals)
	if left > 0 {
		fmt.Fprintf(&b, "(%d facts, older ones, CI progress or bookkeeping, are only in the folder.)\n\n", left)
	}
	fmt.Fprintf(&b, "%s\n# Now\n\nIt is %s. Facts marked NEW arrived since your last judgment.\n\n%s\n", strings.Join(shown, "\n"), time.Now().UTC().Format(time.RFC3339), now)
	if looks >= looksInVain {
		fmt.Fprintf(&b, "\nThis is look number %d in a row with nothing new: since %s no fact arrived here that needs attention, and you did nothing.\n", looks, since.UTC().Format("2006-01-02 15:04"))
	}
	if len(present.Requests) > 0 {
		fmt.Fprintf(&b, "\n# Requests you can make\n\n%s\n", strings.Join(present.Requests, "\n"))
	}
	if len(present.Proposals) > 0 {
		fmt.Fprintf(&b, "\n# Requests that are only recorded\n\nThese are not carried out here, and nobody sees them. If you would make one, add it as a `github` step all the same: it shows what you would do if you could. It changes nothing, so what people need to know still has to be said with the requests above.\n\n%s\n", strings.Join(present.Proposals, "\n"))
	}
	return b.String(), present, nil
}

// inVain counts the looks in a row, with the one that starts now, that found nothing new after a
// judgment without steps, and says when that judgment was. An old fact that cannot be read ends the count.
func (l *Loop) inVain(m ledger.Matter, st *state) (looks int, since time.Time) {
	if len(st.news) > 0 {
		return 0, since
	}
	var through string // what the oldest counted judgment could know of
	var next time.Time // the judgment after that one
	for _, e := range slices.Backward(st.entries) {
		f, err := l.Ledger.Read(m, e)
		if err != nil {
			break
		}
		if !f.Quiet {
			if looks > 0 && e.Name > through { // it came while that judgment was thinking, so the next one saw it first
				looks, since = looks-1, next
			}
			break
		}
		if e.Kind != kindJudgment {
			continue
		}
		j, err := l.readJudgment(m, e)
		if err != nil || len(j.Steps) > 0 {
			break
		}
		looks, next, since, through = looks+1, since, e.Seen, j.Through
	}
	return looks, since
}

func render(f ledger.Fact, isNew bool) string {
	mark := ""
	if isNew {
		mark = "NEW "
	}
	text := f.Text
	if len(text) > promptFact {
		text = strings.ToValidUTF8(text[:promptFact], "") + " …[the rest is in the file]"
	}
	head := fmt.Sprintf("## %s%s %s by %s", mark, f.At.UTC().Format("2006-01-02 15:04"), f.Kind, f.By)
	if f.Link != "" {
		head += " " + f.Link
	}
	return head + "\n" + text + "\n"
}

// writeIndex makes one line per issue and pull request, so the model can see what exists. It is
// written fresh each time and never read by code.
func (l *Loop) writeIndex(repo string) error {
	l.waking.Lock()
	defer l.waking.Unlock()
	matters, err := l.Ledger.Matters(repo)
	if err != nil {
		return err
	}
	var b strings.Builder
	for _, m := range matters {
		entries, err := l.Ledger.Entries(m)
		if err != nil {
			return err
		}
		if m.Number == 0 || len(entries) == 0 {
			continue
		}
		line, err := l.line(m, entries)
		if err != nil {
			return err
		}
		b.WriteString(line)
	}
	path := filepath.Join(l.Ledger.RepoDir(repo), "index.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// line says what an issue or pull request is.
func (l *Loop) line(m ledger.Matter, entries []ledger.Entry) (string, error) {
	title, state := entries[0], "open"
	for _, e := range entries {
		switch e.Kind {
		case "opened":
			title = e
		case "closed", "merged":
			state = e.Kind
		case "reopened":
			state = "open"
		}
	}
	f, err := l.Ledger.Read(m, title)
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(f.Text, "\n")
	return fmt.Sprintf("#%d %s %s | %s | %d facts\n", m.Number, f.At.UTC().Format(time.DateOnly), state, first, len(entries)), nil
}
