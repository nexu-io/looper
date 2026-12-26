package github

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	gh "github.com/google/go-github/v68/github"
)

// CheckName is the check a protected branch requires from Looper's App. Nobody else can set it,
// so nothing gets into the branch without Looper's approval, whoever presses the button. It names
// the branch because an approval for one branch says nothing about another.
func CheckName(branch string) string { return "Looper: into " + branch }

var checkPath = regexp.MustCompile(`^/repos/([^/]+/[^/]+)/check-runs$`)

// queueRef is the branch GitHub makes to test a pull request in the merge queue.
var queueRef = regexp.MustCompile(`^refs/heads/gh-readonly-queue/(.+)/pr-[0-9]+-[0-9a-f]+$`)

func (c *Client) setCheck(ctx context.Context, owner, repo, branch, sha string, approved bool) error {
	conclusion, title := "success", "Looper approves this commit"
	if !approved {
		conclusion, title = "action_required", "Looper took its merge back"
	}
	_, _, err := c.writeGH.Checks.CreateCheckRun(ctx, owner, repo, gh.CreateCheckRunOptions{
		Name: CheckName(branch), HeadSHA: sha, Status: gh.Ptr("completed"), Conclusion: &conclusion,
		Output: &gh.CheckRunOutput{Title: &title, Summary: gh.Ptr("Set for each commit and target branch. Only Looper can set it.")},
	})
	if err != nil {
		return fmt.Errorf("set check: %w", err)
	}
	return nil
}

// Queued passes the check on to what the merge queue tests: the approved commit together with the
// branch. A pull request only gets into the queue with the check. sender must come from GitHub's
// own event; anyone who can push can make a branch with such a name.
func (c *Client) Queued(ctx context.Context, slug, ref, sha, sender string) error {
	m := queueRef.FindStringSubmatch(ref)
	if m == nil || sender != "github-merge-queue[bot]" || strings.Trim(sha, "0") == "" || !c.MayMerge(slug, m[1]) {
		return nil
	}
	owner, repo, _ := strings.Cut(slug, "/")
	return c.setCheck(ctx, owner, repo, m[1], sha, true)
}

func (t *actGuardTransport) mayCheck(req *http.Request) bool {
	m := checkPath.FindStringSubmatch(req.URL.EscapedPath())
	return m != nil && req.Method == http.MethodPost && t.mayMergeIn(m[1])
}

// IsQueueRef reports whether a push was only the merge queue at work.
func IsQueueRef(ref string) bool { return strings.HasPrefix(ref, "refs/heads/gh-readonly-queue/") }
