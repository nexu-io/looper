package githubcontract

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexu-io/looper/internal/e2e/harness"
	githubinfra "github.com/nexu-io/looper/internal/infra/github"
)

type fakeGHState struct {
	Routes       map[string]json.RawMessage       `json:"routes,omitempty"`
	GraphQL      map[string]json.RawMessage       `json:"graphql,omitempty"`
	PullRequests map[string]harness.GHPullRequest `json:"pullRequests,omitempty"`
}

func TestInvariantGatewayUsesSupportedGHJSONFields(t *testing.T) {
	bins := harness.MustBinaries(t)
	schema := loadFixtureSchema(t)
	fakeGH := harness.NewFakeGH(t, bins, schema)
	writeFakeState(t, fakeGH.StatePath, fakeGHState{
		Routes: map[string]json.RawMessage{
			"repos/acme/looper/issues/7":          json.RawMessage(`{"number":7,"title":"Issue title","body":"body","html_url":"https://github.com/acme/looper/issues/7","state":"open","state_reason":"completed","updated_at":"2026-05-12T00:00:00Z","user":{"login":"octocat"},"author_association":"COLLABORATOR","assignees":[{"login":"octocat"}],"labels":[{"name":"bug"}]}`),
			"repos/acme/looper/issues/7/comments": json.RawMessage(`[]`),
		},
		GraphQL: map[string]json.RawMessage{
			"default":             json.RawMessage(`{"data":{"node":{"id":"thread-1","isResolved":false,"path":"foo.go","line":7,"comments":{"nodes":[{"id":"comment-1","body":"please fix","author":{"login":"octocat"},"createdAt":"2026-05-12T00:00:00Z","updatedAt":"2026-05-12T00:00:00Z","path":"foo.go","line":7,"originalCommit":{"oid":"base-head"},"commit":{"oid":"head-1"},"url":"https://example.test/thread-1"}],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`),
			"resolveReviewThread": json.RawMessage(`{"data":{"resolveReviewThread":{"thread":{"id":"thread-1","isResolved":true}}}}`),
		},
	})
	root := t.TempDir()
	for key, value := range fakeGH.EnvMap() {
		t.Setenv(key, value)
	}
	t.Setenv("HOME", root)
	gateway := githubinfra.New(githubinfra.Options{GHPath: fakeGH.Path, CWD: root})

	ctx := context.Background()
	issues, err := gateway.ListOpenIssues(ctx, githubinfra.ListOpenIssuesInput{Repo: "acme/looper", CWD: root, Limit: 5, Assignee: "reviewer", Label: "phase-1"})
	if err != nil {
		t.Fatalf("ListOpenIssues() error = %v", err)
	}
	if len(issues) != 1 {
		t.Fatalf("ListOpenIssues() len = %d, want 1", len(issues))
	}
	if issues[0].AuthorAssociation != "" {
		t.Fatalf("issues[0].AuthorAssociation = %q, want empty unsupported field", issues[0].AuthorAssociation)
	}
	prs, err := gateway.ListOpenPullRequests(ctx, githubinfra.ListOpenPullRequestsInput{Repo: "acme/looper", CWD: root, Limit: 5})
	if err != nil {
		t.Fatalf("ListOpenPullRequests() error = %v", err)
	}
	if len(prs) != 1 {
		t.Fatalf("ListOpenPullRequests() len = %d, want 1", len(prs))
	}
	if prs[0].AuthorAssociation != "" {
		t.Fatalf("prs[0].AuthorAssociation = %q, want empty unsupported field", prs[0].AuthorAssociation)
	}
	issue, err := gateway.ViewIssue(ctx, githubinfra.ViewIssueInput{Repo: "acme/looper", IssueNumber: 7, CWD: root})
	if err != nil {
		t.Fatalf("ViewIssue() error = %v", err)
	}
	if issue.AuthorAssociation != "COLLABORATOR" {
		t.Fatalf("issue.AuthorAssociation = %q, want COLLABORATOR", issue.AuthorAssociation)
	}
	if issue.StateReason != "completed" {
		t.Fatalf("issue.StateReason = %q, want completed", issue.StateReason)
	}
	if err := gateway.ResolveReviewThread(ctx, githubinfra.ResolveReviewThreadInput{Repo: "acme/looper", ThreadID: "thread-1", CWD: root}); err != nil {
		t.Fatalf("ResolveReviewThread() error = %v", err)
	}
	invocations := readInvocationsForContract(t, fakeGH.InvocationLog)
	assertInvocationHasJSONFields(t, invocations, "issue", "list", []string{"number", "title", "body", "url", "state", "updatedAt", "author", "assignees", "labels"})
	assertInvocationMissingJSONField(t, invocations, "issue", "list", "authorAssociation")
	assertInvocationHasJSONFields(t, invocations, "pr", "list", []string{"number", "title", "url", "state", "updatedAt", "isDraft", "reviewDecision", "labels", "headRefName", "baseRefName", "headRefOid", "baseRefOid", "author", "reviewRequests", "reviews", "mergeStateStatus"})
	assertInvocationMissingJSONField(t, invocations, "pr", "list", "authorAssociation")
	assertInvocationContains(t, invocations, []string{"api", "repos/acme/looper/issues/7"})
	assertInvocationContains(t, invocations, []string{"api", "graphql"})
}

func TestInvariantFixerDiscoveryUsesBoundedIssueCommentProjection(t *testing.T) {
	bins := harness.MustBinaries(t)
	fakeGH := harness.NewFakeGH(t, bins, loadFixtureSchema(t))
	writeFakeState(t, fakeGH.StatePath, fakeGHState{
		Routes: map[string]json.RawMessage{
			"repos/acme/looper/issues/42/comments": json.RawMessage(`[{"id":202,"body":"<!-- looper:fixer-round head=head-42 -->","html_url":"https://example.test/pull/42#issuecomment-202","user":{"login":"looper"}}]`),
		},
		GraphQL: map[string]json.RawMessage{
			"default": json.RawMessage(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`),
		},
		PullRequests: map[string]harness.GHPullRequest{
			"acme/looper#42": {Number: 42, Repo: "acme/looper", State: "OPEN", HeadSHA: "head-42", BaseSHA: "base-42", HeadRefName: "feature", BaseRefName: "main"},
		},
	})
	root := t.TempDir()
	for key, value := range fakeGH.EnvMap() {
		t.Setenv(key, value)
	}
	t.Setenv("HOME", root)
	gateway := githubinfra.New(githubinfra.Options{GHPath: fakeGH.Path, CWD: root})

	detail, err := gateway.ViewPullRequestForFixer(context.Background(), githubinfra.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 42, CWD: root})
	if err != nil {
		t.Fatalf("ViewPullRequestForFixer() error = %v", err)
	}
	if len(detail.IssueComments) != 1 || detail.IssueComments[0].ID != 202 {
		t.Fatalf("IssueComments = %#v, want projected automation comment", detail.IssueComments)
	}

	invocations := readInvocationsForContract(t, fakeGH.InvocationLog)
	for _, invocation := range invocations {
		argv := argvStrings(invocation)
		if !containsOrdered(argv, []string{"api", "--paginate", "repos/acme/looper/issues/42/comments", "--jq"}) {
			continue
		}
		if containsOrdered(argv, []string{"--slurp"}) {
			t.Fatalf("comment invocation = %v, want page-wise output without --slurp", argv)
		}
		filter := argv[len(argv)-1]
		for _, required := range []string{"looper:forgejo-reviewer-summary", "looper:fixer-round", "looper:conflict-notice", "looper:reviewer:automerge-refused", "looper:forgejo-fixer-summary", "{id,body,html_url,updated_at,user:{login:.user.login}}"} {
			if !strings.Contains(filter, required) {
				t.Fatalf("comment projection = %q, want %q", filter, required)
			}
		}
		if strings.Contains(filter, `contains("looper:")`) || strings.Contains(filter, "looper:stamp") {
			t.Fatalf("comment projection = %q, want only consumed protocol markers", filter)
		}
		return
	}
	t.Fatalf("missing bounded issue-comment projection in %#v", invocations)
}

func TestInvariantReviewerDiscoveryUsesBoundedPRViewProjection(t *testing.T) {
	bins := harness.MustBinaries(t)
	fakeGH := harness.NewFakeGH(t, bins, loadFixtureSchema(t))
	reviews := []map[string]any{
		{
			"id":     "PRR_bot",
			"author": map[string]any{"login": "coderabbitai[bot]"},
			"commit": map[string]any{"oid": "old-head"},
			"state":  "CHANGES_REQUESTED",
		},
		{
			"id":     "PRR_looper",
			"author": map[string]any{"login": "looper"},
			"commit": map[string]any{"oid": "old-head"},
			"state":  "CHANGES_REQUESTED",
			"body":   "<!-- looper:review id=reviewer:loop-685 head=old-head outcome=blocking -->",
		},
	}
	writeFakeState(t, fakeGH.StatePath, fakeGHState{
		GraphQL: map[string]json.RawMessage{
			"default": json.RawMessage(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`),
		},
		PullRequests: map[string]harness.GHPullRequest{
			"acme/looper#1146": {
				Number:            1146,
				Repo:              "acme/looper",
				State:             "OPEN",
				HeadSHA:           "head-1146",
				BaseSHA:           "base-1146",
				HeadRefName:       "feature",
				BaseRefName:       "main",
				Reviews:           reviews,
				StatusCheckRollup: []map[string]any{{"conclusion": "SUCCESS", "name": "ci"}},
			},
		},
	})
	root := t.TempDir()
	for key, value := range fakeGH.EnvMap() {
		t.Setenv(key, value)
	}
	t.Setenv("HOME", root)
	gateway := githubinfra.New(githubinfra.Options{GHPath: fakeGH.Path, CWD: root})

	detail, err := gateway.ViewPullRequestForReviewer(context.Background(), githubinfra.ViewPullRequestInput{Repo: "acme/looper", PRNumber: 1146, CWD: root})
	if err != nil {
		t.Fatalf("ViewPullRequestForReviewer() error = %v", err)
	}
	if detail.Number != 1146 || len(detail.Reviews) != 2 {
		t.Fatalf("ViewPullRequestForReviewer() = number=%d reviews=%d, want 1146 and 2", detail.Number, len(detail.Reviews))
	}

	invocations := readInvocationsForContract(t, fakeGH.InvocationLog)
	sawPRViewJQ := false
	sawReviewThreadsJQ := false
	for _, invocation := range invocations {
		argv := argvStrings(invocation)
		if containsOrdered(argv, []string{"pr", "view", "1146", "--repo", "acme/looper", "--json"}) && containsOrdered(argv, []string{"--jq"}) {
			for index, arg := range argv {
				if arg == "--jq" && index+1 < len(argv) {
					jqExpr := argv[index+1]
					if strings.Contains(jqExpr, "looper:review") && strings.Contains(jqExpr, "statusCheckRollup") && strings.Contains(jqExpr, "conclusion") {
						sawPRViewJQ = true
					}
				}
			}
		}
		if containsOrdered(argv, []string{"api", "graphql"}) && containsOrdered(argv, []string{"--jq"}) {
			for index, arg := range argv {
				if arg == "--jq" && index+1 < len(argv) && strings.Contains(argv[index+1], "looper-fixer-reply") {
					sawReviewThreadsJQ = true
				}
			}
		}
	}
	if !sawPRViewJQ {
		t.Fatalf("missing bounded pr view --jq projection in %#v", invocations)
	}
	if !sawReviewThreadsJQ {
		t.Fatalf("missing bounded reviewThreads --jq projection in %#v", invocations)
	}
}

func TestInvariantGatewayDependencyWrappersUseSupportedRoutes(t *testing.T) {
	bins := harness.MustBinaries(t)
	fakeGH := harness.NewFakeGH(t, bins, loadFixtureSchema(t))
	writeFakeState(t, fakeGH.StatePath, fakeGHState{
		Routes: map[string]json.RawMessage{
			"repos/acme/looper/issues/22/dependencies/blocked_by": json.RawMessage(`[{"id":101,"number":101,"title":"blocked by","url":"https://api.example.test/issues/101","html_url":"https://example.test/issues/101","repository_url":"https://api.example.test/repos/acme/looper","state":"open","state_reason":"","repository":{"name":"looper","full_name":"acme/looper","url":"https://api.example.test/repos/acme/looper","html_url":"https://example.test/acme/looper"}}]`),
			"repos/acme/looper/issues/22/dependencies/blocking":   json.RawMessage(`[{"id":102,"number":102,"title":"blocking","url":"https://api.example.test/issues/102","html_url":"https://example.test/issues/102","repository_url":"https://api.example.test/repos/acme/looper","state":"closed","state_reason":"completed","repository":{"name":"looper","full_name":"acme/looper","url":"https://api.example.test/repos/acme/looper","html_url":"https://example.test/acme/looper"}}]`),
			"repos/acme/looper/issues/22/sub_issues":              json.RawMessage(`[{"id":103,"number":103,"title":"sub issue","url":"https://api.example.test/issues/103","html_url":"https://example.test/issues/103","repository_url":"https://api.example.test/repos/acme/looper","state":"open","state_reason":"","repository":{"name":"looper","full_name":"acme/looper","url":"https://api.example.test/repos/acme/looper","html_url":"https://example.test/acme/looper"}}]`),
		},
	})
	root := t.TempDir()
	for key, value := range fakeGH.EnvMap() {
		t.Setenv(key, value)
	}
	t.Setenv("HOME", root)
	gateway := githubinfra.New(githubinfra.Options{GHPath: fakeGH.Path, CWD: root})

	blockedBy, err := gateway.ListBlockedByIssues(context.Background(), githubinfra.ViewIssueInput{Repo: "acme/looper", IssueNumber: 22, CWD: root})
	if err != nil {
		t.Fatalf("ListBlockedByIssues() error = %v", err)
	}
	blocking, err := gateway.ListBlockingIssues(context.Background(), githubinfra.ViewIssueInput{Repo: "acme/looper", IssueNumber: 22, CWD: root})
	if err != nil {
		t.Fatalf("ListBlockingIssues() error = %v", err)
	}
	subIssues, err := gateway.ListSubIssues(context.Background(), githubinfra.ViewIssueInput{Repo: "acme/looper", IssueNumber: 22, CWD: root})
	if err != nil {
		t.Fatalf("ListSubIssues() error = %v", err)
	}
	if len(blockedBy) != 1 || blockedBy[0].Number != 101 || blockedBy[0].Repository.FullName != "acme/looper" {
		t.Fatalf("blockedBy = %#v, want parsed blocked-by route", blockedBy)
	}
	if len(blocking) != 1 || blocking[0].Number != 102 || blocking[0].StateReason != "completed" {
		t.Fatalf("blocking = %#v, want parsed blocking route", blocking)
	}
	if len(subIssues) != 1 || subIssues[0].Number != 103 {
		t.Fatalf("subIssues = %#v, want parsed sub-issue route", subIssues)
	}
	invocations := readInvocationsForContract(t, fakeGH.InvocationLog)
	assertInvocationContains(t, invocations, []string{"api", "--paginate", "--slurp", "repos/acme/looper/issues/22/dependencies/blocked_by"})
	assertInvocationContains(t, invocations, []string{"api", "--paginate", "--slurp", "repos/acme/looper/issues/22/dependencies/blocking"})
	assertInvocationContains(t, invocations, []string{"api", "--paginate", "--slurp", "repos/acme/looper/issues/22/sub_issues"})
}

func TestInvariantGatewaySupportsRepoForms(t *testing.T) {
	bins := harness.MustBinaries(t)
	fakeGH := harness.NewFakeGH(t, bins, loadFixtureSchema(t))
	writeFakeState(t, fakeGH.StatePath, fakeGHState{
		Routes: map[string]json.RawMessage{
			"repos/acme/looper/issues/11":          json.RawMessage(`{"number":11,"title":"Issue title","body":"body","html_url":"https://example.test/acme/looper/issues/11","state":"open","updated_at":"2026-05-12T00:00:00Z","user":{"login":"octocat"}}`),
			"repos/acme/looper/issues/11/comments": json.RawMessage(`[]`),
		},
	})
	root := t.TempDir()
	for key, value := range fakeGH.EnvMap() {
		t.Setenv(key, value)
	}
	t.Setenv("HOME", root)
	gateway := githubinfra.New(githubinfra.Options{GHPath: fakeGH.Path, CWD: root})
	for _, repo := range []string{"acme/looper", "github.com/acme/looper", "ghe.example.com/acme/looper"} {
		if _, err := gateway.ViewIssue(context.Background(), githubinfra.ViewIssueInput{Repo: repo, IssueNumber: 11, CWD: root}); err != nil {
			t.Fatalf("ViewIssue(%q) error = %v", repo, err)
		}
	}
	invocations := readInvocationsForContract(t, fakeGH.InvocationLog)
	assertInvocationContains(t, invocations, []string{"api", "repos/acme/looper/issues/11"})
	assertInvocationContains(t, invocations, []string{"api", "repos/acme/looper/issues/11", "--hostname", "github.com"})
	assertInvocationContains(t, invocations, []string{"api", "repos/acme/looper/issues/11", "--hostname", "ghe.example.com"})
}

func TestFakeGHFixtureRejectsUnsupportedJSONField(t *testing.T) {
	t.Parallel()
	bins := harness.MustBinaries(t)
	fakeGH := harness.NewFakeGH(t, bins, loadFixtureSchema(t))
	cmd := exec.Command(fakeGH.Path, "pr", "list", "--json", "number,authorAssociation")
	cmd.Env = append(os.Environ(), flattenEnv(fakeGH.EnvMap())...)
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected unsupported field failure")
	}
	if !strings.Contains(string(output), `unknown JSON field: "authorAssociation"`) {
		t.Fatalf("output = %s, want unsupported-field error", string(output))
	}
}

func TestRealGHReadOnlySmoke(t *testing.T) {
	if os.Getenv("LOOPER_E2E_REAL_GH") == "" {
		t.Skip("set LOOPER_E2E_REAL_GH=1 to run real-gh smoke")
	}
	ghPath, err := exec.LookPath("gh")
	if err != nil {
		t.Skipf("gh not available: %v", err)
	}
	root := t.TempDir()
	gateway := githubinfra.New(githubinfra.Options{GHPath: ghPath, CWD: root})
	if _, err := gateway.ListOpenPullRequests(context.Background(), githubinfra.ListOpenPullRequestsInput{Repo: "nexu-io/looper", CWD: root, Limit: 1}); err != nil {
		t.Fatalf("real-gh pr list smoke failed; fixture may be stale: %v", err)
	}
}

func loadFixtureSchema(tb testing.TB) harness.GHSchema {
	tb.Helper()
	path := filepath.Join("testdata", "gh-schema", "schema.json")
	payload, err := os.ReadFile(path)
	if err != nil {
		tb.Fatalf("read gh schema fixture: %v", err)
	}
	var schema harness.GHSchema
	if err := json.Unmarshal(payload, &schema); err != nil {
		tb.Fatalf("decode gh schema fixture: %v", err)
	}
	return schema
}

func writeFakeState(tb testing.TB, path string, state fakeGHState) {
	tb.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		tb.Fatalf("mkdir fake-gh state dir: %v", err)
	}
	payload, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		tb.Fatalf("marshal fake-gh state: %v", err)
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		tb.Fatalf("write fake-gh state: %v", err)
	}
}

func flattenEnv(env map[string]string) []string {
	items := make([]string, 0, len(env))
	for key, value := range env {
		items = append(items, key+"="+value)
	}
	return items
}

func readInvocationsForContract(tb testing.TB, path string) []map[string]any {
	tb.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		tb.Fatalf("read invocation log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(payload)), "\n")
	out := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var item map[string]any
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			tb.Fatalf("decode invocation line %q: %v", line, err)
		}
		out = append(out, item)
	}
	return out
}

func assertInvocationContains(tb testing.TB, invocations []map[string]any, want []string) {
	tb.Helper()
	for _, invocation := range invocations {
		argv, _ := invocation["argv"].([]any)
		parts := make([]string, 0, len(argv))
		for _, part := range argv {
			parts = append(parts, part.(string))
		}
		if containsOrdered(parts, want) {
			return
		}
	}
	tb.Fatalf("did not find invocation containing %v in %#v", want, invocations)
}

func assertInvocationHasJSONFields(tb testing.TB, invocations []map[string]any, noun string, verb string, want []string) {
	tb.Helper()
	for _, invocation := range invocations {
		argv := argvStrings(invocation)
		if len(argv) < 2 || argv[0] != noun || argv[1] != verb {
			continue
		}
		for index, arg := range argv {
			if arg == "--json" && index+1 < len(argv) {
				got := strings.Split(argv[index+1], ",")
				if strings.Join(got, ",") != strings.Join(want, ",") {
					tb.Fatalf("%s %s json fields = %v, want %v", noun, verb, got, want)
				}
				return
			}
		}
	}
	tb.Fatalf("no %s %s invocation found", noun, verb)
}

func assertInvocationMissingJSONField(tb testing.TB, invocations []map[string]any, noun string, verb string, field string) {
	tb.Helper()
	for _, invocation := range invocations {
		argv := argvStrings(invocation)
		if len(argv) < 2 || argv[0] != noun || argv[1] != verb {
			continue
		}
		for index, arg := range argv {
			if arg == "--json" && index+1 < len(argv) && strings.Contains(argv[index+1], field) {
				tb.Fatalf("%s %s unexpectedly requested %s: %v", noun, verb, field, argv)
			}
		}
	}
}

func argvStrings(invocation map[string]any) []string {
	argv, _ := invocation["argv"].([]any)
	parts := make([]string, 0, len(argv))
	for _, part := range argv {
		parts = append(parts, part.(string))
	}
	return parts
}

func containsOrdered(haystack []string, needle []string) bool {
	if len(needle) == 0 {
		return true
	}
	start := 0
	for _, want := range needle {
		found := false
		for start < len(haystack) {
			if haystack[start] == want {
				found = true
				start++
				break
			}
			start++
		}
		if !found {
			return false
		}
	}
	return true
}
