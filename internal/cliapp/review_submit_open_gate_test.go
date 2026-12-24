package cliapp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/forge"
	githubinfra "github.com/nexu-io/looper/internal/infra/github"
	"github.com/nexu-io/looper/internal/storage"
	"github.com/spf13/cobra"
)

// Contract regression for P1-2b: `looper review submit` must unconditionally
// enforce OPEN PR state for Forgejo (both on initial PR read and on pre-publish
// freshness re-read) so ghost reviews are never published onto closed/merged PRs.
func TestForgejoReviewSubmitRejectsClosedPRUnconditionally(t *testing.T) {
	// t.Setenv is incompatible with t.Parallel.
	tokenEnv := "LOOPER_TEST_FORGEJO_OPEN_GATE_TOKEN"
	t.Setenv(tokenEnv, "test-token")

	for _, tc := range []struct {
		name             string
		firstState       string
		secondState      string
		wantPostCalls    int32
		wantErrSubstring string
	}{
		{
			name:             "closed_before_first_read",
			firstState:       "closed",
			secondState:      "closed",
			wantPostCalls:    0,
			wantErrSubstring: "pull request is closed (must be OPEN)",
		},
		{
			name:             "closed_between_first_read_and_publish",
			firstState:       "open",
			secondState:      "closed",
			wantPostCalls:    0,
			wantErrSubstring: "pull request is closed (must be OPEN)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repoDir := t.TempDir()
			baseSHA, headSHA, targetLine := seedReviewSubmitLargeRepo(t, repoDir)
			var prViews atomic.Int32
			var reviewPosts atomic.Int32

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/swagger.v1.json":
					_, _ = w.Write([]byte(`{"paths":{"/repos/{owner}/{repo}/pulls/{index}/reviews":{"get":{},"post":{}},"/repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments":{"get":{}}}}`))
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/user":
					_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "login": "reviewer-bot"})
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42":
					n := prViews.Add(1)
					state := tc.firstState
					if n >= 2 {
						state = tc.secondState
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"number":              42,
						"title":               "Closed Forgejo PR",
						"body":                "Body",
						"state":               state,
						"draft":               false,
						"user":                map[string]any{"login": "alice"},
						"head":                map[string]any{"ref": "feature", "sha": headSHA},
						"base":                map[string]any{"ref": "main", "sha": baseSHA},
						"requested_reviewers": []any{map[string]any{"id": 7, "login": "reviewer-bot"}},
					})
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/acme/looper/pulls/42/reviews":
					reviewPosts.Add(1)
					_ = json.NewEncoder(w).Encode(map[string]any{"id": 99, "state": "COMMENT"})
				default:
					t.Errorf("unexpected Forgejo request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			cfgDir := t.TempDir()
			cfgPath := filepath.Join(cfgDir, "config.json")
			cfg, err := config.DefaultConfig(cfgDir)
			if err != nil {
				t.Fatal(err)
			}
			cfg.Providers = []config.ProviderConfig{{
				ID:       "fj",
				Kind:     config.ProviderKindForgejo,
				BaseURL:  server.URL,
				Auth:     config.ProviderAuthTokenEnv,
				TokenEnv: &tokenEnv,
			}}
			cfg.Projects = []config.ProjectRefConfig{{
				ID:       "forgejo-proj",
				Name:     "Forgejo Proj",
				RepoPath: repoDir,
				Provider: "fj",
				Repo:     "acme/looper",
			}}
			cfg.Roles.Reviewer.Discovery.Triggers.RequireReviewRequest = false
			cfgRaw, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfgPath, cfgRaw, 0o600); err != nil {
				t.Fatal(err)
			}

			payload := map[string]any{
				"body": "Actionable review\n<!-- looper:review id=review-fj-closed head=" + headSHA + " outcome=non_blocking -->",
				"comments": []map[string]any{
					reviewSubmitMustFixComment("real finding", "target/late.go", targetLine, "RIGHT"),
				},
			}
			payloadRaw, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			payloadPath := filepath.Join(cfgDir, "payload.json")
			if err := os.WriteFile(payloadPath, payloadRaw, 0o600); err != nil {
				t.Fatal(err)
			}

			stdout := &bytes.Buffer{}
			stderr := &bytes.Buffer{}
			runtime := newCommandRuntime(New(Deps{
				Stdout: stdout,
				Stderr: stderr,
				Getwd:  func() (string, error) { return repoDir, nil },
			}), []string{"--config", cfgPath})

			cmd := newReviewSubmitTestCommand(stdout, stderr)
			cmd.SetContext(context.Background())
			f, err := os.Open(payloadPath)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			cmd.SetIn(f)
			if err := cmd.Flags().Set("event", "COMMENT"); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Flags().Set("commit-id", headSHA); err != nil {
				t.Fatal(err)
			}

			err = runtime.reviewSubmit(cmd, []string{"acme/looper#42"})
			if err == nil || !strings.Contains(err.Error(), tc.wantErrSubstring) {
				t.Fatalf("reviewSubmit() error = %v, want substring %q", err, tc.wantErrSubstring)
			}
			if got := reviewPosts.Load(); got != tc.wantPostCalls {
				t.Fatalf("Forgejo POST /reviews calls = %d, want %d", got, tc.wantPostCalls)
			}
		})
	}
}

// Contract regression for P1-2b: removing the `!forgejo` exemption on sandbox
// target validation enforces saved checkpoint drift checks (draft/base/state)
// for Forgejo nono runs too, and rejects non-OPEN state unconditionally for GitHub.
func TestValidateLatestReviewSubmitEnforcesOpenAndForgejoSandboxDrift(t *testing.T) {
	t.Parallel()

	runtime := &commandRuntime{}
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())

	head := strings.Repeat("a", 40)
	base := strings.Repeat("b", 40)

	// GitHub / generic viewer: CLOSED, MERGED, and empty state are all rejected unconditionally.
	for _, state := range []string{"CLOSED", "MERGED", ""} {
		gh := &reviewSubmitFakePRViewer{detail: githubinfra.PullRequestDetail{
			Number: 42, State: state, HeadSHA: head, BaseSHA: base,
		}}
		if _, err := runtime.validateLatestReviewerReviewSubmitPublication(cmd, gh, config.Config{}, "acme/looper", 42, head, base, false, "", "/repo"); err == nil {
			t.Fatalf("state=%q unexpectedly accepted", state)
		}
	}

	// Forgejo nono run: checkpoint drift (isDraft flipped) is now enforced (no `!forgejo` hole).
	root := t.TempDir()
	dbPath := filepath.Join(root, "looper.sqlite")
	coordinator, err := storage.OpenSQLiteCoordinator(context.Background(), dbPath, storage.SQLiteCoordinatorOptions{
		Migrations: storage.EmbeddedMigrations,
		BackupDir:  filepath.Join(root, "backups"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = coordinator.Close() })
	if _, err := coordinator.MigrationRunner().RunPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	repos := storage.NewRepositories(coordinator.DB())
	now := "2026-12-24T00:00:00.000Z"
	repo := "acme/looper"
	prNum := int64(42)
	if err := repos.Projects.Upsert(context.Background(), storage.ProjectRecord{
		ID: "p1", Name: "P1", RepoPath: root, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := repos.Loops.Upsert(context.Background(), storage.LoopRecord{
		ID: "loop-fj-nono", Seq: 1, ProjectID: "p1", Type: "reviewer", TargetType: "pull_request",
		Repo: &repo, PRNumber: &prNum, Status: "running", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	cpJSON := `{"snapshot":{"headSha":"` + head + `","baseSha":"` + base + `"},"detail":{"baseRefName":"main","isDraft":false}}`
	if err := repos.Runs.Upsert(context.Background(), storage.RunRecord{
		ID: "run-fj-nono", LoopID: "loop-fj-nono", Status: "running", CheckpointJSON: &cpJSON,
		StartedAt: now, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/repos/acme/looper/pulls/42" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 42, "state": "open", "draft": true, // drifted to draft!
				"user": map[string]any{"login": "alice"},
				"head": map[string]any{"ref": "feat", "sha": head},
				"base": map[string]any{"ref": "main", "sha": base},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	client, err := forge.NewForgejoClient(forge.RepositoryRef{
		ProviderID: "fj", Kind: forge.ProviderKindForgejo, BaseURL: server.URL, Repo: "acme/looper",
	}, "token")
	if err != nil {
		t.Fatal(err)
	}
	fjGateway := forgejoReviewSubmitGateway{client: client}
	cfg := config.Config{
		Storage: config.StorageConfig{DBPath: dbPath},
		Roles: config.RoleConfigs{
			Reviewer: config.ReviewerRoleConfig{
				Nono: &config.ReviewerNonoConfig{Profile: "/operator/reviewer-nono.json"},
			},
		},
	}

	_, err = runtime.validateLatestReviewerReviewSubmitPublicationWithOptions(
		cmd, fjGateway, cfg, "acme/looper", 42, head, base, "main", "COMMENT", nil, false, "run-fj-nono", root,
	)
	if err == nil || !strings.Contains(err.Error(), "draft status or base changed") {
		t.Fatalf("Forgejo nono drift validation error = %v, want sandbox draft/base drift rejection", err)
	}
}
