package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestForgejoWebhookModeAndIdentity(t *testing.T) {
	t.Parallel()
	cfg, err := Normalize(t.TempDir(), PartialConfig{
		Providers: &[]PartialProviderConfig{{ID: "fj", Kind: providerKindPtr(ProviderKindForgejo), BaseURL: stringPtr("https://code.example/team"), TokenEnv: stringPtr("FORGEJO_TOKEN")}},
		Projects:  &[]PartialProjectRefConfig{{ID: "fj", Name: "Forgejo", Provider: stringPtr("fj"), Repo: stringPtr("Acme/App"), RepoPath: "/tmp/fj"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := ProjectWebhookMode(cfg, cfg.Projects[0]); got != "" || WebhookNeedsGHForward(cfg) {
		t.Fatalf("Forgejo inherits polling from gh-forward, got %q", got)
	}
	if key := WebhookRepositoryKey(cfg, cfg.Projects[0]); key != "https://code.example/team/acme/app" {
		t.Fatalf("repository key = %q", key)
	}
	cfg.Webhook.Enabled = true
	cfg.Webhook.ListenPort = 8443
	cfg.Webhook.PublicBaseURL = "https://hooks.example/base"
	for _, global := range []bool{false, true} {
		candidate := cfg
		candidate.Projects = append([]ProjectRefConfig(nil), cfg.Projects...)
		if global {
			candidate.Webhook.Mode = WebhookModeTunnel
		} else {
			candidate.Projects[0].Webhook.Mode = WebhookModeTunnel
		}
		if err := Validate(candidate); err != nil {
			t.Fatalf("global=%t: %v", global, err)
		}
		if ProjectWebhookMode(candidate, candidate.Projects[0]) != WebhookModeTunnel || WebhookNeedsGHForward(candidate) {
			t.Fatalf("Forgejo tunnel must not need gh: %#v", candidate.Webhook)
		}
		candidate.Webhook.PublicBaseURL = ""
		if err := Validate(candidate); err == nil {
			t.Fatal("tunnel without public URL accepted")
		}
	}
	cfg.Projects[0].Webhook.Mode = WebhookModeGHForward
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "GitHub-only") {
		t.Fatalf("explicit gh-forward error = %v", err)
	}
}

func TestForgejoWarpWebhookConfig(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	tokenFile := filepath.Join(root, "warp-token")
	mode := WebhookModeTunnel
	partial := PartialConfig{
		Webhook: &PartialWebhookConfig{Enabled: fixtureBoolPtr(true), Mode: &mode, ListenPort: fixtureIntPtr(8765), PublicBaseURL: stringPtr("https://hooks.example")},
		Providers: &[]PartialProviderConfig{
			{ID: "fj", Kind: providerKindPtr(ProviderKindForgejo), BaseURL: stringPtr("https://code.example"), TokenEnv: stringPtr("FORGEJO_TOKEN")},
		},
		Projects: &[]PartialProjectRefConfig{
			{ID: "fj", Name: "Forgejo", Provider: stringPtr("fj"), Repo: stringPtr("acme/app"), RepoPath: root,
				Webhook: &PartialProjectWebhookConfig{WarpRuleURL: "https://warp.example/w/pilot", WarpTokenFile: tokenFile}},
		},
	}
	raw, err := MarshalConfigFile("config.toml", partial)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := DecodePartialConfigFile("config.toml", raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Normalize(root, loaded)
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(cfg); err != nil {
		t.Fatal(err)
	}
	project := cfg.Projects[0]
	if want := (ProjectWebhookConfig{WarpRuleURL: "https://warp.example/w/pilot", WarpTokenFile: tokenFile}); project.Webhook != want {
		t.Fatalf("project webhook = %#v, want %#v", project.Webhook, want)
	}

	for _, tc := range []struct {
		name       string
		url        string
		file       string
		provider   ProviderKind
		tunnelMode WebhookMode
		wantPath   string
	}{
		{"http", "http://warp.example/w/pilot", tokenFile, ProviderKindForgejo, WebhookModeTunnel, ".warpRuleUrl"},
		{"userinfo", "https://user@warp.example/w/pilot", tokenFile, ProviderKindForgejo, WebhookModeTunnel, ".warpRuleUrl"},
		{"query", "https://warp.example/w/pilot?warp_token=inline", tokenFile, ProviderKindForgejo, WebhookModeTunnel, ".warpRuleUrl"},
		{"fragment", "https://warp.example/w/pilot#", tokenFile, ProviderKindForgejo, WebhookModeTunnel, ".warpRuleUrl"},
		{"extra path", "https://warp.example/w/pilot/webhook", tokenFile, ProviderKindForgejo, WebhookModeTunnel, ".warpRuleUrl"},
		{"missing file", "https://warp.example/w/pilot", "", ProviderKindForgejo, WebhookModeTunnel, ".warpTokenFile"},
		{"relative file", "https://warp.example/w/pilot", "relative/token", ProviderKindForgejo, WebhookModeTunnel, ".warpTokenFile"},
		{"missing rule", "", tokenFile, ProviderKindForgejo, WebhookModeTunnel, ".warpRuleUrl"},
		{"polling", "https://warp.example/w/pilot", tokenFile, ProviderKindForgejo, WebhookModeGHForward, ""},
		{"github", "https://warp.example/w/pilot", tokenFile, ProviderKindGitHub, WebhookModeTunnel, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var issues []ValidationIssue
			candidate := project
			candidate.Webhook = ProjectWebhookConfig{WarpRuleURL: tc.url, WarpTokenFile: tc.file}
			global := cfg
			global.Webhook.Mode = tc.tunnelMode
			validateProjectWarpWebhook(global, candidate, tc.provider, "projects[0].webhook", &issues)
			want := "projects[0].webhook" + tc.wantPath
			if len(issues) != 1 || issues[0].Path != want {
				t.Fatalf("issues = %#v, want one at %s", issues, want)
			}
		})
	}
}
