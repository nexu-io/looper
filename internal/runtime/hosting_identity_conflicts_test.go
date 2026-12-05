package runtime

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/forge"
	"github.com/nexu-io/looper/internal/hostingidentity"
)

func TestHostingIdentityForgejoConflictInspectionUsesLocalGit(t *testing.T) {
	t.Parallel()
	cwd, base, conflict, clean := forgejoConflictRepo(t)
	manager := hostingidentity.NewManager(hostingidentity.Options{LookupEnv: func(string) (string, bool) {
		t.Error("local merge inspection attempted to acquire a hosting credential")
		return "", false
	}})
	ctx, err := hostingidentity.BindResolved(hostingidentity.WithManager(context.Background(), manager), config.ResolvedHostingIdentity{
		Name: "conflict-bot", ProjectID: "project", Role: "fixer",
		Definition: config.HostingIdentityConfig{Kind: config.HostingIdentityForgejoToken, BaseURL: "https://forge.example", TokenEnv: "UNAVAILABLE_CONFLICT_BOT_TOKEN"},
		Target:     config.RepositoryIdentity{Kind: config.ProviderKindForgejo, BaseURL: "https://forge.example", Repo: "acme/looper"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, head string
		want       bool
	}{{"conflicted", conflict, true}, {"clean", clean, false}} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := forgejoHasMergeConflicts(ctx, "git", cwd, base, tc.head)
			if err != nil || got != tc.want {
				t.Fatalf("bot-bound merge inspection = %v, %v; want %v, nil", got, err, tc.want)
			}
		})
	}
}

func TestHostingIdentityForgejoConflictInspectionCompletesShallowHistory(t *testing.T) {
	source, base, conflict, clean := forgejoConflictRepo(t)
	root := t.TempDir()
	bare := filepath.Join(root, "acme", "looper.git")
	forgejoMergeTestMustMkdirAll(t, filepath.Dir(bare))
	forgejoMergeTestRunGit(t, source, "clone", "--bare", source, bare)
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	backend := &cgi.Handler{Path: gitPath, Args: []string{"http-backend"}, Dir: root, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}}
	const token = "selected-conflict-test-token"
	var gitRequests atomic.Int64
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/acme/looper.git/") {
			login, password, ok := r.BasicAuth()
			if !ok || login != "conflict-bot" || password != token {
				t.Error("Git did not use selected hosting identity")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			gitRequests.Add(1)
			backend.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("Authorization") != "token "+token {
			t.Error("credential lookup did not use selected token")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/user":
			_, _ = w.Write([]byte(`{"id":42,"login":"conflict-bot","email":"bot@example.com"}`))
		case "/api/v1/repos/acme/looper":
			_, _ = w.Write([]byte(`{"full_name":"acme/looper"}`))
		default:
			t.Errorf("unexpected identity request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	certificate := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(certificate, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", certificate)
	manager := hostingidentity.NewManager(hostingidentity.Options{HTTPClient: server.Client(), LookupEnv: func(name string) (string, bool) { return token, name == "CONFLICT_BOT_TOKEN" }})
	for _, role := range []string{"fixer", "reviewer"} {
		for _, tc := range []struct {
			name, head string
			want       bool
		}{{"conflict", conflict, true}, {"clean", clean, false}} {
			t.Run(role+"/"+tc.name, func(t *testing.T) {
				cwd := filepath.Join(t.TempDir(), "caller")
				forgejoMergeTestRunGit(t, source, "clone", "--depth=1", "--no-single-branch", "file://"+source, cwd)
				forgejoMergeTestRunGit(t, cwd, "remote", "set-url", "origin", server.URL+"/acme/looper.git")
				forgejoMergeTestWriteFile(t, filepath.Join(cwd, "README.md"), "staged work\n")
				forgejoMergeTestRunGit(t, cwd, "add", "README.md")
				forgejoMergeTestWriteFile(t, filepath.Join(cwd, "README.md"), "unstaged work\n")
				forgejoMergeTestWriteFile(t, filepath.Join(cwd, "untracked.txt"), "keep me\n")
				forgejoMergeTestWriteFile(t, filepath.Join(cwd, ".git", "FETCH_HEAD"), "keep fetch marker\n")
				before := mergeConflictCallerSnapshot(t, cwd)
				ctx, err := hostingidentity.BindResolved(hostingidentity.WithManager(context.Background(), manager), config.ResolvedHostingIdentity{
					Name: "conflict-bot", ProjectID: "project", Role: role,
					Definition: config.HostingIdentityConfig{Kind: config.HostingIdentityForgejoToken, BaseURL: server.URL, TokenEnv: "CONFLICT_BOT_TOKEN"},
					Target:     config.RepositoryIdentity{Kind: config.ProviderKindForgejo, BaseURL: server.URL, Repo: "acme/looper"},
				})
				if err != nil {
					t.Fatal(err)
				}
				mergeable := false
				pr := forge.PullRequest{Number: 42, State: "open", Mergeable: &mergeable}
				pr.Base.SHA, pr.Head.SHA = base, tc.head
				requestsBefore := gitRequests.Load()
				got, err := forgejoPullRequestHasConflicts(ctx, nil, "acme/looper", cwd, pr)
				if err != nil || got != tc.want {
					t.Fatalf("identity-bound shallow inspection = %v, %v; want %v", got, err, tc.want)
				}
				if gitRequests.Load() == requestsBefore {
					t.Fatal("shallow inspection never reached authenticated Git transport")
				}
				if shallow := strings.TrimSpace(forgejoMergeTestRunGit(t, cwd, "rev-parse", "--is-shallow-repository")); shallow != "false" {
					t.Fatalf("history remains shallow: %s", shallow)
				}
				if after := mergeConflictCallerSnapshot(t, cwd); after != before {
					t.Fatalf("bound shallow inspection changed caller: before=%s after=%s", before, after)
				}
			})
		}
	}
}
