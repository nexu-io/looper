// Package ledger keeps what happened. Facts are only ever added, one file each, so what
// Looper knows is always worked out from them and never stored a second time.
//
//	<dir>/<owner>__<repo>/<matter>/<time>_<kind>_<id>.md
//
// A matter is "repo" for the repository itself, or the number of an issue or pull request.
package ledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kinds of facts that the loop writes and what is built around it reads or writes too.
const (
	Judging  = "judging" // written before paying for a judgment
	Judgment = "judgment"
	Note     = "note"
	NotDone  = "not-done"
	Refused  = "refused" // by the rules or by GitHub; judged again, once for each reason

	// From channels: there is code to read.
	Opened   = "opened"
	Reopened = "reopened"
	Pushed   = "pull-request.synchronize"
	Ready    = "pull-request.ready-for-review"
)

// Matter is the address of one thing Looper looks after.
type Matter struct {
	Repo   string // lowercase owner/repo
	Number int    // 0 is the repository itself
}

func (m Matter) String() string {
	if m.Number == 0 {
		return m.Repo
	}
	return fmt.Sprintf("%s#%d", m.Repo, m.Number)
}

func (m Matter) folder() string {
	if m.Number == 0 {
		return "repo"
	}
	return strconv.Itoa(m.Number)
}

// Fact is one thing that happened. The ID and Kind are part of the file name.
type Fact struct {
	ID     string    `json:"-"` // the same event always has the same ID, so it is kept once
	Kind   string    `json:"-"` // such as comment, judgment, review
	Seen   time.Time `json:"-"` // when it was recorded; the order of facts within a matter
	Source string    `json:"source"`
	By     string    `json:"by,omitempty"`
	At     time.Time `json:"at"` // when it happened
	Link   string    `json:"link,omitempty"`
	Commit string    `json:"commit,omitempty"`
	Policy string    `json:"policy,omitempty"`
	Tokens int64     `json:"tokens,omitempty"`
	Quiet  bool      `json:"quiet,omitempty"` // nobody needs to look at the matter because of it
	Text   string    `json:"-"`               // the original words
}

// Entry is a fact's file name taken apart. Reading it costs no file access.
type Entry struct {
	Name, Kind, ID string
	Seen           time.Time
}

// Ledger is safe for concurrent use by one process.
type Ledger struct {
	dir string
	mu  sync.Mutex
	// Write puts one file on disk. Tests replace it to pull the plug.
	Write func(path string, raw []byte) error
}

const nameTime = "20060102T150405.000000000Z"

var kindPattern = regexp.MustCompile(`^[a-z][a-z0-9.-]*$`) // no "_": it separates the parts of a name

func Open(dir string) (*Ledger, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	leftovers, err := filepath.Glob(filepath.Join(dir, ".new-*"))
	if err != nil {
		return nil, err
	}
	for _, f := range leftovers { // never became facts
		if err := os.Remove(f); err != nil {
			return nil, err
		}
	}
	l := &Ledger{dir: dir}
	l.Write = l.writeFile
	return l, nil
}

// RepoDir is the folder with everything about one repository.
func (l *Ledger) RepoDir(repo string) string {
	return filepath.Join(l.dir, strings.ReplaceAll(strings.ToLower(repo), "/", "__"))
}

func (l *Ledger) matterDir(m Matter) string { return filepath.Join(l.RepoDir(m.Repo), m.folder()) }

// Trace is where the model's work on the call with this ID is kept: beside the ledger, so that no model reads it.
func (l *Ledger) Trace(m Matter, id string) string {
	return filepath.Join(filepath.Dir(l.dir), "traces", filepath.Base(l.RepoDir(m.Repo)), m.folder(), url.PathEscape(id)+".jsonl.gz")
}

// Add records a fact and reports whether it is new. Once it returns nil the fact survives a power cut.
func (l *Ledger) Add(m Matter, f Fact) (bool, error) {
	if m.Repo == "" || f.ID == "" || !kindPattern.MatchString(f.Kind) {
		return false, fmt.Errorf("ledger: bad fact %q %q for %s", f.Kind, f.ID, m)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	have, err := l.Entries(m)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(have, func(e Entry) bool { return e.ID == f.ID }) {
		return false, nil
	}
	seen := time.Now().UTC()
	if n := len(have); n > 0 && !seen.After(have[n-1].Seen) { // the clock moved back
		seen = have[n-1].Seen.Add(1)
	}
	head, err := json.Marshal(f)
	if err != nil {
		return false, err
	}
	name := seen.Format(nameTime) + "_" + f.Kind + "_" + url.PathEscape(f.ID) + ".md"
	raw := string(head) + "\n" + HideSecrets(f.Text) + "\n"
	return true, l.Write(filepath.Join(l.matterDir(m), name), []byte(raw))
}

// writeFile makes the whole file appear at once.
func (l *Ledger) writeFile(path string, raw []byte) error {
	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		for _, parent := range []string{filepath.Dir(dir), l.dir} {
			if err := syncDir(parent); err != nil {
				return err
			}
		}
	}
	tmp, err := os.CreateTemp(l.dir, ".new-")
	if err != nil {
		return err
	}
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// Entries lists a matter's facts, oldest first.
func (l *Ledger) Entries(m Matter) ([]Entry, error) {
	files, err := os.ReadDir(l.matterDir(m)) // sorted by name, which starts with the time
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(files))
	for _, f := range files {
		parts := strings.SplitN(strings.TrimSuffix(f.Name(), ".md"), "_", 3)
		if len(parts) != 3 {
			continue // not ours, such as .DS_Store
		}
		seen, err := time.Parse(nameTime, parts[0])
		if err != nil {
			continue
		}
		id, err := url.PathUnescape(parts[2])
		if err != nil {
			continue
		}
		out = append(out, Entry{Name: f.Name(), Kind: parts[1], ID: id, Seen: seen})
	}
	return out, nil
}

// Has reports whether the matter has a fact with this ID.
func (l *Ledger) Has(m Matter, id string) (bool, error) {
	have, err := l.Entries(m)
	return slices.ContainsFunc(have, func(e Entry) bool { return e.ID == id }), err
}

// Read loads one fact.
func (l *Ledger) Read(m Matter, e Entry) (Fact, error) {
	raw, err := os.ReadFile(filepath.Join(l.matterDir(m), e.Name))
	if err != nil {
		return Fact{}, err
	}
	head, text, _ := strings.Cut(string(raw), "\n")
	f := Fact{}
	if err := json.Unmarshal([]byte(head), &f); err != nil {
		return Fact{}, fmt.Errorf("ledger: %s in %s: %w", e.Name, m, err)
	}
	f.ID, f.Kind, f.Seen, f.Text = e.ID, e.Kind, e.Seen, strings.TrimSuffix(text, "\n")
	return f, nil
}

// Line says what an issue or pull request is.
func (l *Ledger) Line(m Matter, entries []Entry) (string, error) {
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
	f, err := l.Read(m, title)
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(f.Text, "\n")
	return fmt.Sprintf("#%d %s %s | %s | %d facts\n", m.Number, f.At.UTC().Format(time.DateOnly), state, first, len(entries)), nil
}

// Facts reads those of the given kinds, oldest first.
func (l *Ledger) Facts(m Matter, kinds ...string) (out []Fact, err error) {
	entries, err := l.Entries(m)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if slices.Contains(kinds, e.Kind) {
			f, err := l.Read(m, e)
			if err != nil {
				return nil, err
			}
			out = append(out, f)
		}
	}
	return out, nil
}

// Record adds a fact that Looper itself has to say.
func (l *Ledger) Record(m Matter, f Fact) error {
	f.Source, f.By = "looper", "looper"
	if f.At.IsZero() {
		f.At = time.Now().UTC()
	}
	_, err := l.Add(m, f)
	return err
}

// Matters lists everything a repository has facts about, the repository itself first.
func (l *Ledger) Matters(repo string) ([]Matter, error) {
	dirs, err := os.ReadDir(l.RepoDir(repo))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	out := []Matter{{Repo: strings.ToLower(repo)}}
	for _, d := range dirs {
		if n, err := strconv.Atoi(d.Name()); err == nil && d.IsDir() {
			out = append(out, Matter{Repo: strings.ToLower(repo), Number: n})
		}
	}
	slices.SortFunc(out, func(a, b Matter) int { return a.Number - b.Number })
	return out, nil
}

var secrets = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----(?:[A-Za-z0-9+/=\s:,-]|\\[nrt])*` + // never past a quote, so JSON stays JSON
	`|(\\[nrt]|\\u[0-9a-f]{4}|\b)(?:sk-[A-Za-z0-9_-]{20,}|gh[opsur]_[A-Za-z0-9_.-]{30,}|github_pat_[A-Za-z0-9_]{30,}|xox[abprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,})\b`) // in JSON a new line ends with a letter

// HideSecrets removes well-known key formats: the ledger is kept for good and shown to models.
func HideSecrets(s string) string { return secrets.ReplaceAllString(s, "${1}[secret removed]") }
