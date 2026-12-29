package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// rule is one permission: a kind of request Looper may make. What no rule names is impossible.
// Paths are relative to the repository. {n} is the issue or pull request Looper is looking after
// and nothing else, {id} GitHub's number for a comment, review, reaction or run, {issue} another
// issue's number.
type rule struct {
	on           string // issue, pull, both, or repo for the one who sees the whole repository
	method, path string
	fields       string // what the body may have
	about        string // for the model: what GitHub's documentation does not say

	before string                             // what to read for an undo, and for check; several, separated by spaces
	check  func(*call, context.Context) error // is it about this issue or pull request?
	needs  Needs

	// Not sent as it is, because GitHub has no such request or we do it more carefully.
	mutation string
	instead  func(*call, context.Context) (string, error)

	regexp *regexp.Regexp
}

// Needs is what must be true before a request is made.
type Needs int

const (
	Nothing  Needs = iota
	Harmless       // an independent review of this commit found it safe to run
	Branch         // Looper may merge into the target branch
	Reviewed       // and an independent review approves this commit
)

const (
	anIssue    = "issues/{n}"
	aPull      = "pulls/{n}"
	aComment   = "issues/comments/{id}"
	aLine      = "pulls/comments/{id}"
	aLabel     = "labels/{label} issues?state=all&labels={label}"
	aMilestone = "milestones/{id} issues?state=all&milestone={id}"
)

var rules []rule

func init() {
	rules = []rule{
		{on: "both", method: "POST", path: "issues/{n}/comments", fields: "body", before: anIssue},
		{on: "both", method: "PATCH", path: "issues/{n}", fields: "title body state state_reason milestone type", before: anIssue, about: "milestone is a number or null; body replaces the whole text"},
		{on: "both", method: "POST", path: "issues/{n}/labels", fields: "labels", before: anIssue, check: (*call).knownLabels},
		{on: "both", method: "DELETE", path: "issues/{n}/labels/{label}", before: anIssue, check: (*call).knownLabels},
		{on: "both", method: "POST", path: "issues/{n}/assignees", fields: "assignees", before: anIssue},
		{on: "both", method: "DELETE", path: "issues/{n}/assignees", fields: "assignees", before: anIssue},
		{on: "both", method: "PUT", path: "issues/{n}/lock", fields: "lock_reason", before: anIssue},
		{on: "both", method: "DELETE", path: "issues/{n}/lock", before: anIssue},
		{on: "both", method: "POST", path: "issues/{n}/reactions", fields: "content", before: "issues/{n}/reactions"},
		{on: "both", method: "DELETE", path: "issues/{n}/reactions/{id}", before: "issues/{n}/reactions"},
		{on: "both", method: "PATCH", path: aComment, fields: "body", before: aComment, check: (*call).own, about: "only your own"},
		{on: "both", method: "DELETE", path: aComment, before: aComment, check: (*call).own, about: "only your own"},
		{on: "both", method: "POST", path: aComment + "/reactions", fields: "content", before: aComment, check: (*call).ofThis},
		{on: "both", method: "PUT", path: aComment + "/hidden", fields: "classifier", before: aComment, check: (*call).ofThis, mutation: mutHide},
		{on: "both", method: "DELETE", path: aComment + "/hidden", before: aComment, check: (*call).ofThis, mutation: mutShow},

		{on: "issue", method: "PUT", path: "issues/{n}/pin", before: anIssue, mutation: `mutation($id:ID!){pinIssue(input:{issueId:$id}){clientMutationId}}`},
		{on: "issue", method: "DELETE", path: "issues/{n}/pin", before: anIssue, mutation: `mutation($id:ID!){unpinIssue(input:{issueId:$id}){clientMutationId}}`},
		{on: "issue", method: "POST", path: "issues/{n}/sub_issues", fields: "sub_issue_id", before: "issues/{n}/sub_issues", about: "give the other issue's number, here and in the next three"},
		{on: "issue", method: "DELETE", path: "issues/{n}/sub_issue", fields: "sub_issue_id", before: "issues/{n}/sub_issues"},
		{on: "issue", method: "POST", path: "issues/{n}/dependencies/blocked_by", fields: "issue_id", before: "issues/{n}/dependencies/blocked_by"},
		{on: "issue", method: "DELETE", path: "issues/{n}/dependencies/blocked_by/{issue}", before: "issues/{n}/dependencies/blocked_by"},

		{on: "pull", method: "POST", path: "pulls/{n}/reviews", fields: "event body comments", before: aPull, about: "event is REQUEST_CHANGES or COMMENT; comments have path, line, side and body; always about the current commit"},
		{on: "pull", method: "PUT", path: "pulls/{n}/reviews/{id}/dismissals", fields: "message", before: "pulls/{n}/reviews/{id}", check: (*call).ownReview, about: "only your own"},
		{on: "pull", method: "PUT", path: "pulls/{n}/merge", fields: "body", before: aPull, needs: Reviewed, instead: (*call).merge, about: "approves this commit with body as its words and puts it into the merge queue, which refuses it until the checks have passed"},
		{on: "pull", method: "DELETE", path: "pulls/{n}/merge", before: aPull, needs: Branch, instead: (*call).cancelMerge, about: "takes that back as long as it is not merged"},
		{on: "pull", method: "PATCH", path: "pulls/{n}", fields: "base", before: aPull, check: (*call).notPending, about: "not while a merge is pending; needs a new review afterwards"},
		{on: "pull", method: "PUT", path: "pulls/{n}/draft", before: aPull, mutation: `mutation($id:ID!){convertPullRequestToDraft(input:{pullRequestId:$id}){clientMutationId}}`},
		{on: "pull", method: "DELETE", path: "pulls/{n}/draft", before: aPull, mutation: `mutation($id:ID!){markPullRequestReadyForReview(input:{pullRequestId:$id}){clientMutationId}}`},
		{on: "pull", method: "POST", path: "pulls/{n}/requested_reviewers", fields: "reviewers team_reviewers", before: aPull},
		{on: "pull", method: "DELETE", path: "pulls/{n}/requested_reviewers", fields: "reviewers team_reviewers", before: aPull},
		{on: "pull", method: "POST", path: "pulls/{n}/comments/{id}/replies", fields: "body", before: aLine, check: (*call).ofThis, about: "id is the comment that starts the discussion"},
		{on: "pull", method: "PUT", path: aLine + "/resolved", before: aLine, check: (*call).ofThis, mutation: `mutation($id:ID!){resolveReviewThread(input:{threadId:$id}){clientMutationId}}`},
		{on: "pull", method: "DELETE", path: aLine + "/resolved", before: aLine, check: (*call).ofThis, mutation: `mutation($id:ID!){unresolveReviewThread(input:{threadId:$id}){clientMutationId}}`},
		{on: "pull", method: "PATCH", path: aLine, fields: "body", before: aLine, check: (*call).own, about: "only your own"},
		{on: "pull", method: "DELETE", path: aLine, before: aLine, check: (*call).own, about: "only your own"},
		{on: "pull", method: "POST", path: aLine + "/reactions", fields: "content", before: aLine, check: (*call).ofThis},
		{on: "pull", method: "PUT", path: aLine + "/hidden", fields: "classifier", before: aLine, check: (*call).ofThis, mutation: mutHide},
		{on: "pull", method: "DELETE", path: aLine + "/hidden", before: aLine, check: (*call).ofThis, mutation: mutShow},
		{on: "pull", method: "POST", path: "actions/runs/{id}/rerun", before: "actions/runs/{id}", check: (*call).ownRun, about: "the run is in a check's link"},
		{on: "pull", method: "POST", path: "actions/runs/{id}/rerun-failed-jobs", before: "actions/runs/{id}", check: (*call).ownRun},
		{on: "pull", method: "POST", path: "actions/runs/{id}/approve", before: "actions/runs/{id}", check: (*call).ownRun, needs: Harmless, about: "lets a check run that waits with action_required"},
		{on: "pull", method: "DELETE", path: "git/refs/heads/{branch}", before: "git/ref/heads/{branch}", check: (*call).leftOver, about: "this pull request's branch, once it is merged"},

		{on: "repo", method: "POST", path: "issues", fields: "title body"},
		{on: "repo", method: "POST", path: "labels", fields: "name description color", check: (*call).freeLabels, about: "description at most 100 characters, color six hex digits"},
		{on: "repo", method: "PATCH", path: "labels/{label}", fields: "new_name description color", before: aLabel, check: (*call).freeLabels, about: "everything that has it keeps it"},
		{on: "repo", method: "DELETE", path: "labels/{label}", before: aLabel, check: (*call).freeLabels, about: "takes it off everything, closed work too"},
		{on: "repo", method: "PUT", path: "labels/{label}/merged", fields: "into", before: aLabel + " labels/{into} issues?state=all&labels={into}", check: (*call).knownLabels, instead: (*call).mergeLabel, about: "everything that has it gets the label into instead, then it is removed"},
		{on: "repo", method: "POST", path: "milestones", fields: "title description due_on state", about: "due_on like 2026-01-31T12:00:00Z"},
		{on: "repo", method: "PATCH", path: "milestones/{id}", fields: "title description due_on state", before: aMilestone, about: "id is its number"},
		{on: "repo", method: "DELETE", path: "milestones/{id}", before: aMilestone, about: "takes it off everything; closing it keeps its history"},
	}
	name := regexp.MustCompile(`\\\{(\w+)\\\}`)
	for i := range rules {
		rules[i].regexp = regexp.MustCompile("^" + name.ReplaceAllStringFunc(regexp.QuoteMeta(rules[i].path), func(v string) string {
			v = strings.Trim(v, `\{}`)
			if v == "label" || v == "branch" {
				return "(?P<" + v + ">.+)"
			}
			return "(?P<" + v + ">[1-9][0-9]*)"
		}) + "$")
	}
}

const (
	mutHide = `mutation($id:ID!,$classifier:ReportedContentClassifiers!){minimizeComment(input:{subjectId:$id,classifier:$classifier}){clientMutationId}}`
	mutShow = `mutation($id:ID!){unminimizeComment(input:{subjectId:$id}){clientMutationId}}`
)

const queryClosers = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){issue(number:$number){
closedBy:closedByPullRequestsReferences(last:20,includeClosedPrs:true){nodes{number title state author{login}}}}}}`

const queryThreads = `query($owner:String!,$repo:String!,$number:Int!,$after:String){repository(owner:$owner,name:$repo){pullRequest(number:$number){
reviewThreads(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{id isResolved comments(first:1){nodes{fullDatabaseId}}}}}}}`

// beyondBranch says whether it changes more than pull requests into one branch.
func (r rule) beyondBranch() bool {
	return r.on == "repo" || r.method == "PATCH" && r.path == aPull // moves it to another branch
}

// comments says whether all it does is say something, or change what Looper itself said.
func (r rule) comments() bool {
	return slices.Contains([]string{"issues/{n}/comments", "pulls/{n}/reviews", "pulls/{n}/comments/{id}/replies", aComment, aLine}, r.path)
}

// approves says whether it gives or takes back an approval, where a merge is no more than that.
func (r rule) approves() bool {
	return r.method == "PUT" && (r.path == "pulls/{n}/merge" || r.path == "pulls/{n}/reviews/{id}/dismissals")
}

// anyIn says whether one of these owner/repo:branch is in this lowercase repository.
func anyIn(targets []string, slug string) bool {
	return slices.ContainsFunc(targets, func(b string) bool { return strings.HasPrefix(b, slug+":") })
}

// concerns says whether a rule is about what is looked after in this repository.
func (c *Client) concerns(slug string, r rule) bool {
	return c.bases[strings.ToLower(slug)] == "" || !r.beyondBranch()
}

// here says whether a rule holds in this repository, for what is looked after there.
func (c *Client) here(slug string, r rule) bool {
	slug = strings.ToLower(slug)
	return c.concerns(slug, r) && (!c.OnlyComments(slug) || r.comments() || r.approves() && anyIn(c.approveInto, slug))
}

// Requests lists for the model what it may do in this repository, like the function of that name.
func (c *Client) Requests(slug string, number int, pull, merge bool) []string {
	out := requests(number, pull, merge, func(r rule) bool { return c.here(slug, r) })
	if c.OnlyComments(slug) {
		for i := range out {
			out[i] = strings.NewReplacer("event is REQUEST_CHANGES or COMMENT", "event is COMMENT",
				"and puts it into the merge queue, which refuses it until the checks have passed", "and does not merge it, which people do here; not while GitHub would then merge it by itself").Replace(out[i])
		}
	}
	return out
}

// Proposals lists, where Looper only comments, what it could do elsewhere. Such a request is only recorded,
// to see what Looper would do if it were allowed to.
func (c *Client) Proposals(slug string, number int, pull bool) []string {
	if !c.OnlyComments(slug) {
		return nil
	}
	out := requests(number, pull, true, func(r rule) bool { return c.concerns(slug, r) && !c.here(slug, r) })
	for i := range out { // there may be no queue here
		out[i] = strings.Replace(out[i], "and puts it into the merge queue, which refuses it until the checks have passed", "and merges it", 1)
	}
	if pull {
		out = append(out, fmt.Sprintf("POST pulls/%d/reviews (event, body, comments): event is REQUEST_CHANGES", number))
	}
	return out
}

// Requests lists for the model what it may do about one issue, pull request (pull) or, for
// number 0, the repository. merge says whether that includes merging, and oneBranch that it looks
// after no more than that of the repository.
func Requests(number int, pull, merge, oneBranch bool) []string {
	return requests(number, pull, merge, func(r rule) bool { return !oneBranch || !r.beyondBranch() })
}

func requests(number int, pull, merge bool, here func(rule) bool) (out []string) {
	kind := "issue"
	if number == 0 {
		kind = "repo"
	} else if pull {
		kind = "pull"
	}
	for _, r := range rules {
		if !here(r) || r.on != kind && (r.on != "both" || number == 0) || r.needs >= Branch && !merge {
			continue
		}
		s := r.method + " " + strings.ReplaceAll(r.path, "{n}", fmt.Sprint(number))
		if r.fields != "" {
			s += " (" + strings.ReplaceAll(r.fields, " ", ", ") + ")"
		} else {
			s += " (no fields)"
		}
		if r.about != "" {
			s += ": " + r.about
		}
		out = append(out, s)
	}
	return out
}

// Request is a GitHub API request the model wrote itself, relative to the repository.
type Request struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Fields string `json:"fields"`         // a JSON object, or empty
	Text   string `json:"text,omitempty"` // the field body, which people read

	// Still is asked by a merge at the last moment: does what allowed it still hold?
	Still func() error `json:"-"`
}

// call is a request that a rule allows.
type call struct {
	rule
	*Client
	owner, repo string
	number      int
	asked       *Request
	vars        map[string]string
	body        map[string]any
	pin         string // the commit the model meant, if it said so
	head, base  string // what it was checked against
	was         []any  // what the before paths gave
}

func (c *Client) plan(slug string, number int, r *Request) (*call, error) {
	if !c.CanAct(slug) {
		return nil, fmt.Errorf("%w: %s", ErrWriteBlocked, slug)
	}
	if r == nil {
		return nil, fmt.Errorf("%w: there is no request", ErrRefused)
	}
	p := &call{Client: c, number: number, asked: r, vars: map[string]string{}}
	p.owner, p.repo, _ = strings.Cut(slug, "/")
	path := strings.Trim(r.Path, "/")
	i := slices.IndexFunc(rules, func(x rule) bool {
		return c.concerns(slug, x) && x.method == r.Method && (x.on == "repo") == (number == 0) && x.regexp.MatchString(path)
	})
	if i < 0 {
		return nil, fmt.Errorf("%w: %s %s is not among the requests you can make here", ErrRefused, r.Method, r.Path)
	}
	p.rule = rules[i]
	for i, v := range p.regexp.FindStringSubmatch(path)[1:] {
		v, err := url.PathUnescape(v)
		if err != nil || slices.ContainsFunc(strings.Split(v, "/"), func(s string) bool { return s == "" || s == "." || s == ".." }) {
			return nil, fmt.Errorf("%w: %s is not a usable path", ErrRefused, r.Path)
		}
		p.vars[p.regexp.SubexpNames()[i+1]] = v
	}
	if n, ok := p.vars["n"]; ok && n != fmt.Sprint(number) {
		return nil, fmt.Errorf("%w: this is #%d, leave #%s a note", ErrRefused, number, n)
	}
	if strings.TrimSpace(r.Fields) != "" {
		d := json.NewDecoder(strings.NewReader(r.Fields))
		d.UseNumber()
		if err := d.Decode(&p.body); err != nil {
			return nil, fmt.Errorf("%w: fields is not a JSON object: %v", ErrRefused, err)
		}
	}
	allowed := strings.Fields(p.fields)
	if r.Text != "" && slices.Contains(allowed, "body") {
		if p.body == nil {
			p.body = map[string]any{}
		}
		p.body["body"] = r.Text
	}
	for _, field := range []string{"sha", "commit_id"} { // as GitHub documents them
		if v, given := p.body[field]; given {
			p.pin = fmt.Sprint(v)
			delete(p.body, field)
		}
	}
	for field := range p.body {
		if !slices.Contains(allowed, field) {
			return nil, fmt.Errorf("%w: %s cannot be given with %s %s", ErrRefused, field, p.method, p.path)
		}
	}
	if len(allowed) > 0 && len(p.body) == 0 && p.method != http.MethodPut {
		return nil, fmt.Errorf("%w: nothing is given of %s", ErrRefused, p.fields)
	}
	if p.path == "labels/{label}/merged" {
		p.vars["into"], _ = p.body["into"].(string)
		if into := p.vars["into"]; into == "" || strings.Trim(into, ".") == "" || strings.EqualFold(into, p.vars["label"]) {
			return nil, fmt.Errorf("%w: into must name another label", ErrRefused)
		}
	}
	if p.path == "pulls/{n}/reviews" {
		e := p.body["event"]
		if e != "REQUEST_CHANGES" && e != "COMMENT" {
			return nil, fmt.Errorf("%w: event must be REQUEST_CHANGES or COMMENT", ErrRefused)
		}
		if e != "COMMENT" && c.OnlyComments(slug) {
			return nil, ErrProposal
		}
	}
	if !c.here(slug, p.rule) {
		return nil, ErrProposal
	}
	return p, nil
}

// RequestNeeds says what a request needs, or that no rule allows it. It does not ask GitHub.
func (c *Client) RequestNeeds(slug string, number int, r *Request) (Needs, error) {
	p, err := c.plan(slug, number, r)
	if err != nil {
		return Nothing, err
	}
	return p.needs, nil
}

func (p *call) expand(template string) string {
	for name, value := range p.vars {
		value = url.PathEscape(value)
		if name == "branch" { // GitHub wants its slashes as they are
			value = strings.ReplaceAll(value, "%2F", "/")
		}
		if _, query, ok := strings.Cut(template, "?"); ok && strings.Contains(query, "{"+name+"}") {
			value = url.QueryEscape(p.vars[name])
		}
		template = strings.ReplaceAll(template, "{"+name+"}", value)
	}
	return template
}

// CanAct reports whether Looper may change anything in owner/repo.
func (c *Client) CanAct(slug string) bool {
	return slices.Contains(c.actIn, strings.ToLower(slug)) || c.OnlyComments(slug)
}

// OnlyComments reports whether all Looper may do in owner/repo is comment.
func (c *Client) OnlyComments(slug string) bool {
	return slices.Contains(c.commentIn, strings.ToLower(slug))
}

// MayMerge reports whether Looper may approve and merge pull requests into this branch.
func (c *Client) MayMerge(slug, branch string) bool {
	slug = strings.ToLower(slug)
	if base := c.bases[slug]; base != "" && base != branch {
		return false
	}
	return c.CanAct(slug) && slices.Contains(c.mergeInto, slug+":"+branch)
}

// MayApprove reports whether Looper may at least approve pull requests into this branch.
func (c *Client) MayApprove(slug, branch string) bool {
	slug = strings.ToLower(slug)
	base := c.bases[slug]
	return c.MayMerge(slug, branch) || (base == "" || base == branch) && slices.Contains(c.approveInto, slug+":"+branch)
}

// reads are the GraphQL queries that change nothing.
var reads = []string{queryThreads, queryClosers, queryUses, queryMerge, queryAgreed}

// actGuardTransport is the last line: whatever calls it, only what a rule sends gets through, and
// only for the listed repositories.
type actGuardTransport struct {
	repos   []string // lowercase owner/repo
	comment []string // the same, for comments only
	approve []string // lowercase owner/repo:branch
	merge   []string // the same
	runIn   string   // lowercase owner/repo
	next    http.RoundTripper
}

type cancelRunKey struct{}

var requestPath = regexp.MustCompile(`^/repos/([^/]+/[^/]+)/(.+)$`)

func (t *actGuardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead && !t.allows(req) {
		return nil, fmt.Errorf("%w: %s %s", ErrWriteBlocked, req.Method, req.URL.Path)
	}
	return t.next.RoundTrip(req)
}

func (t *actGuardTransport) allows(req *http.Request) bool {
	in, slug, path := peek(req), graphQLRepo(req.Context()), ""
	if req.URL.EscapedPath() != graphQLPath {
		m := requestPath.FindStringSubmatch(req.URL.EscapedPath())
		if m == nil {
			return false
		}
		slug, path = m[1], m[2]
	}
	slug = strings.ToLower(slug)
	mayMerge, mayApprove := anyIn(t.merge, slug), anyIn(t.approve, slug)
	cancelID, _ := req.Context().Value(cancelRunKey{}).(int64)
	switch {
	case cancelID > 0:
		return req.Method == http.MethodPost && slug == t.runIn && path == fmt.Sprintf("actions/runs/%d/cancel", cancelID)
	case path == runCodePath: // only on the branch that has nothing to take
		return req.Method == http.MethodPost && slug == t.runIn && in.Ref == RunCode
	case slices.Contains(t.comment, slug):
		return path == "" && req.Method == http.MethodPost && slices.Contains(reads, in.Query) || slices.ContainsFunc(rules, func(r rule) bool {
			return (r.comments() || mayApprove && r.approves() && r.instead == nil) && r.method == req.Method && r.regexp.MatchString(path) &&
				(r.path != "pulls/{n}/reviews" || in.Event == "COMMENT" || mayApprove && in.Event == "APPROVE")
		})
	case !slices.Contains(t.repos, slug):
		return false
	case path == "": // GraphQL, only in these exact words
		return req.Method == http.MethodPost && (slices.Contains(reads, in.Query) ||
			mayMerge && slices.Contains([]string{mutEnqueue, mutDequeue, mutNoAuto}, in.Query) ||
			slices.ContainsFunc(rules, func(r rule) bool { return r.mutation != "" && r.mutation == in.Query }))
	case path == "check-runs":
		return req.Method == http.MethodPost && mayMerge
	}
	return slices.ContainsFunc(rules, func(r rule) bool {
		if r.path == "pulls/{n}/reviews" && !mayMerge && in.Event != "REQUEST_CHANGES" && in.Event != "COMMENT" {
			return false
		}
		return r.mutation == "" && r.instead == nil && r.method == req.Method && r.regexp.MatchString(path)
	})
}

// peek reads the body of a request and puts it back.
func peek(req *http.Request) (in struct{ Query, Event, Ref string }) {
	if req.Body == nil {
		return in
	}
	raw, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	req.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil || json.Unmarshal(raw, &in) != nil {
		return struct{ Query, Event, Ref string }{}
	}
	return in
}
