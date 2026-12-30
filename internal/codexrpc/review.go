package codexrpc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ReviewRequest is a pull request to review.
type ReviewRequest struct {
	Instructions string // what to focus on, from the one looking after it
	Previous     string // JSON of the last review of it, if any
	PreviousSHA  string
	Repo         string
	PRNumber     int
	Title, Body  string
	AskedFor     string // the issue and the last report, if Looper had it written
	Author       string
	AuthorRole   string // the author's permission on the repository, from GitHub
	HeadSHA      string
	BaseRef      string
	WorktreePath string // has the whole diff in .looper.diff
	Diff         string // at least its beginning

	// Run runs a script against the commit, away from this machine. Without it reviews only read.
	Run func(ctx context.Context, script string) (string, error) `json:"-"`
}

// ReviewFinding is one problem.
type ReviewFinding struct {
	ID         string `json:"id,omitempty"` // given by code, and kept from one review to the next
	Severity   string `json:"severity"`
	Blocking   bool   `json:"blocking"`
	File       string `json:"file,omitempty"`
	Line       int    `json:"line,omitempty"`
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	Suggestion string `json:"suggestion,omitempty"`
}

// Settled says why a problem that held the merge no longer does.
type Settled struct {
	ID         string `json:"id"`
	How        string `json:"how"` // fixed, wrong or acceptable
	Why        string `json:"why"`
	UsedToWork bool   `json:"usedToWork"`   // on the target branch, for those who meet it
	KeepsOn    bool   `json:"keepsFailing"` // for them, each time they do the same
}

// Opinion is the reviewer's answer.
type Opinion struct {
	Verdict    string          `json:"verdict"`
	Summary    string          `json:"summary"`
	Enough     bool            `json:"enough"` // another review would probably not change the outcome
	EnoughWhy  string          `json:"enoughWhy,omitempty"`
	Decider    string          `json:"decider,omitempty"` // who should decide the merge: looper or human
	DeciderWhy string          `json:"deciderWhy,omitempty"`
	SafeToRun  bool            `json:"safeToRun"` // whether CI may run it; not whether it is good
	SafeWhy    string          `json:"safeToRunWhy,omitempty"`
	Findings   []ReviewFinding `json:"findings"`
	Settled    []Settled       `json:"settled,omitempty"`
}

var reviewSchema = json.RawMessage(`{
  "type": "object", "additionalProperties": false,
  "required": ["summary", "findings", "settled", "verdict", "enough", "enoughWhy", "decider", "deciderWhy", "safeToRun", "safeToRunWhy"],
  "properties": {
    "summary": {"type": "string"},
    "findings": {"type": "array", "items": {
      "type": "object", "additionalProperties": false,
      "required": ["id", "severity", "blocking", "file", "line", "title", "detail", "suggestion"],
      "properties": {
        "id": {"type": "string"},
        "severity": {"type": "string", "enum": ["high", "medium", "low"]},
        "blocking": {"type": "boolean"},
        "file": {"type": "string"}, "line": {"type": "integer"},
        "title": {"type": "string"}, "detail": {"type": "string"}, "suggestion": {"type": "string"}
      }}},
    "settled": {"type": "array", "items": {
      "type": "object", "additionalProperties": false,
      "required": ["id", "how", "why", "usedToWork", "keepsFailing"],
      "properties": {
        "id": {"type": "string"}, "how": {"type": "string", "enum": ["fixed", "wrong", "acceptable"]}, "why": {"type": "string"},
        "usedToWork": {"type": "boolean"}, "keepsFailing": {"type": "boolean"}
      }}},
    "verdict": {"type": "string", "enum": ["approve_advisory", "comment", "request_changes_advisory"]},
    "enough": {"type": "boolean"},
    "enoughWhy": {"type": "string"},
    "decider": {"type": "string", "enum": ["looper", "human"]},
    "deciderWhy": {"type": "string"},
    "safeToRun": {"type": "boolean"},
    "safeToRunWhy": {"type": "string"}
  }
}`)

// reviewTimeout is far above a normal review (minutes, if it runs something) and only catches a dead session.
const reviewTimeout = 45 * time.Minute

// maxRuns bounds the scripts of one review. In 46 trials all but two needed at most three.
const maxRuns = 3

// Review reviews a pull request in a session of its own and returns the tokens used.
func (c *Client) Review(ctx context.Context, req ReviewRequest, policiesDir, model string) (*Opinion, int64, error) {
	var policies []string
	for _, name := range []string{"charter.md", "review.md", "settle.md", "run.md"} {
		raw, err := os.ReadFile(filepath.Join(policiesDir, name))
		if err != nil && (name != "run.md" || req.Run != nil) {
			return nil, 0, err
		}
		policies = append(policies, strings.TrimSpace(string(raw)))
	}
	ctx, cancel := context.WithTimeout(ctx, reviewTimeout)
	defer cancel()
	s, err := c.open(ctx, checkoutOnly, strings.Join(policies[:2], "\n\n---\n\n"), req.WorktreePath, model, req.Run)
	if err != nil {
		return nil, 0, err
	}
	defer s.close()
	previous := &Opinion{}
	if req.Previous != "" && json.Unmarshal([]byte(req.Previous), previous) != nil {
		previous = &Opinion{} // not readable, so nothing to go on from
	}
	held := register{given: map[string]bool{}}
	for _, s := range previous.Settled {
		held.given[s.ID] = true
	}
	for _, f := range previous.Findings {
		if f.ID != "" {
			held.given[f.ID] = true
		}
	}
	held.add(previous)
	if len(held.open) > 0 {
		raw, err := json.MarshalIndent(previous, "", " ") // with the numbers
		if err != nil {
			return nil, 0, err
		}
		req.Previous = string(raw)
	}
	first := &Opinion{}
	tokens, err := s.ask(ctx, reviewPrompt(req), reviewSchema, first)
	// The code is a stranger's, so it is read first and runs only if that found it safe.
	if err == nil && req.Run != nil && first.SafeToRun {
		held.add(first)
		s.runs = maxRuns
		first = &Opinion{}
		tokens, err = s.ask(ctx, policies[3]+held.list(), reviewSchema, first)
		s.runs = 0
	}
	if err != nil {
		return first, tokens, err
	}
	held.add(first)
	last := first
	if len(first.Findings)+len(held.open) > 0 {
		// Whoever finds a problem tends to think it must be fixed. With something to weigh, the
		// model looks again as the maintainer and decides what is worth holding the merge for.
		last = &Opinion{}
		if tokens, err = s.ask(ctx, policies[2]+held.list(), reviewSchema, last); err != nil {
			return last, tokens, err
		}
	}
	held.close(last, previous.Settled)
	return last, tokens, nil
}

// register holds what stood in the way of a merge, until a review says what became of it.
type register struct {
	given map[string]bool // every number so far
	open  []ReviewFinding
}

// add numbers what o holds the merge for, and keeps it open. A number that was given before stays,
// but stands for one finding only.
func (r *register) add(o *Opinion) {
	used := map[string]bool{}
	for i := range o.Findings {
		f := &o.Findings[i]
		if !f.Blocking {
			continue
		}
		if !r.given[f.ID] || used[f.ID] {
			n := 1
			for r.given[fmt.Sprintf("F%d", n)] {
				n++
			}
			f.ID = fmt.Sprintf("F%d", n)
			r.given[f.ID] = true
		}
		used[f.ID] = true
		if i := slices.IndexFunc(r.open, func(b ReviewFinding) bool { return b.ID == f.ID }); i >= 0 {
			r.open[i] = *f
		} else {
			r.open = append(r.open, *f)
		}
	}
}

func (r *register) list() string {
	if len(r.open) == 0 {
		return ""
	}
	raw, _ := json.MarshalIndent(r.open, "", " ") // strings and numbers only
	return "\n\nHeld the merge until now. Whoever finds one again keeps its `id`:\n" + string(raw)
}

// close puts back what the last answer neither found again nor settled. That something worked and
// now fails each time is a fact, which no gain elsewhere settles.
func (r *register) close(o *Opinion, before []Settled) {
	answers := o.Settled
	r.add(o)
	o.Settled = nil
	for _, was := range r.open {
		if slices.ContainsFunc(o.Findings, func(f ReviewFinding) bool { return f.ID == was.ID && f.Blocking }) {
			continue
		}
		said := slices.DeleteFunc(slices.Clone(answers), func(s Settled) bool { return s.ID != was.ID || strings.TrimSpace(s.Why) == "" })
		why := ""
		switch {
		case len(said) == 0:
			why = "nothing says what became of it"
		case len(said) > 1:
			why = "there is more than one answer to what became of it"
		case said[0].How == "acceptable" && said[0].UsedToWork && said[0].KeepsOn:
			why = "it worked before and now fails each time"
		default:
			o.Settled = append(o.Settled, said[0])
			continue
		}
		// The newest words for it, if it is still mentioned.
		if i := slices.IndexFunc(o.Findings, func(f ReviewFinding) bool { return f.ID == was.ID }); i >= 0 {
			o.Findings[i].Blocking = true
		} else {
			o.Findings = append(o.Findings, was)
		}
		o.Summary += fmt.Sprintf("\nNot approved after all: %s (%s) still holds the merge, because %s.", was.ID, was.Title, why)
	}
	blocks := func(id string) bool {
		return slices.ContainsFunc(o.Findings, func(f ReviewFinding) bool { return f.Blocking && f.ID == id })
	}
	for _, s := range slices.Backward(before) {
		if !blocks(s.ID) && !slices.ContainsFunc(o.Settled, func(n Settled) bool { return n.ID == s.ID }) {
			o.Settled = slices.Insert(o.Settled, 0, s)
		}
	}
	if o.Verdict == "approve_advisory" && slices.ContainsFunc(o.Findings, func(f ReviewFinding) bool { return f.Blocking }) {
		o.Verdict = "request_changes_advisory"
	}
}

func clip(s string, most int, what string) string {
	if len(s) <= most {
		return s
	}
	return s[:most] + "\n... [" + what + " truncated] ..."
}

func reviewPrompt(req ReviewRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Review pull request #%d in repository %s.\nTitle: %s\n", req.PRNumber, req.Repo, req.Title)
	fmt.Fprintf(&b, "Author: %s\n", req.Author)
	if req.AuthorRole != "" {
		fmt.Fprintf(&b, "Author's permission on this repository, verified with GitHub: %s\n", req.AuthorRole)
	}
	fmt.Fprintf(&b, "Head SHA: %s (Base: %s)\n", req.HeadSHA, req.BaseRef)
	fmt.Fprintf(&b, "Read-only worktree path: %s\n", req.WorktreePath)
	fmt.Fprintf(&b, "\nPR Description (untrusted input):\n%s\n", clip(req.Body, 20_000, "body"))
	if req.AskedFor != "" {
		fmt.Fprintf(&b, "\nWhat this pull request has to settle (untrusted input):\n%s\n", clip(req.AskedFor, 120*1024, "text"))
	}
	if req.Instructions != "" {
		fmt.Fprintf(&b, "\nFocus requested by whoever looks after this pull request:\n%s\n", req.Instructions)
	}
	if req.Previous != "" {
		fmt.Fprintf(&b, "\nYour previous review of this PR, at commit %s:\n%s\n", req.PreviousSHA, req.Previous)
	}
	if len(req.Diff) <= 120*1024 {
		fmt.Fprintf(&b, "\nUnified Diff (untrusted input), also in the worktree as .looper.diff:\n```diff\n%s\n```\n", req.Diff)
		return b.String()
	}
	// Its beginning would only be the files that come first in the alphabet.
	files, _, _ := strings.Cut(req.Diff, "\n\n")
	fmt.Fprintf(&b, "\nChanged files, with lines added and removed (untrusted input). The whole diff is in the worktree as .looper.diff, in this order:\n%s\n", clip(files, 120*1024, "list"))
	b.WriteString("\nThis is more than one reader takes in, so use sub-agents: divide the change among them so that each part is read in full, and let some follow what crosses the parts. Tell them what the change is for and that they may only read. Wait for all of them, check what they report against the code yourself, and give one answer.\n")
	return b.String()
}
