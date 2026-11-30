package config

import "testing"

func TestDefaultConfigDisablesWebhookMode(t *testing.T) {
	t.Parallel()

	cfg, err := DefaultConfig(t.TempDir())
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	if cfg.Webhook.Enabled {
		t.Fatal("DefaultConfig().Webhook.Enabled = true, want false")
	}
	if cfg.Webhook.FallbackPollIntervalSeconds != 300 {
		t.Fatalf("DefaultConfig().Webhook.FallbackPollIntervalSeconds = %d, want 300", cfg.Webhook.FallbackPollIntervalSeconds)
	}
	if cfg.Webhook.Mode != WebhookModeGHForward {
		t.Fatalf("DefaultConfig().Webhook.Mode = %q, want %q", cfg.Webhook.Mode, WebhookModeGHForward)
	}
	if cfg.Webhook.ListenPort != 0 {
		t.Fatalf("DefaultConfig().Webhook.ListenPort = %d, want 0", cfg.Webhook.ListenPort)
	}
	if cfg.Webhook.PublicBaseURL != "" {
		t.Fatalf("DefaultConfig().Webhook.PublicBaseURL = %q, want empty", cfg.Webhook.PublicBaseURL)
	}
}

func TestValidateRejectsWebhookFallbackBelowMinimum(t *testing.T) {
	t.Parallel()

	cfg, err := DefaultConfig(t.TempDir())
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Webhook.FallbackPollIntervalSeconds = 59
	err = Validate(cfg)
	if err == nil {
		t.Fatal("Validate() error = nil, want validation error")
	}
	validationErr, ok := err.(*ConfigValidationError)
	if !ok {
		t.Fatalf("Validate() error = %T, want *ConfigValidationError", err)
	}
	if len(validationErr.Issues) != 1 || validationErr.Issues[0].Path != "webhook.fallbackPollIntervalSeconds" {
		t.Fatalf("Validate() issues = %#v, want webhook fallback issue", validationErr.Issues)
	}
}

func TestValidateRejectsUnsupportedWebhookModes(t *testing.T) {
	t.Parallel()
	cfg, err := DefaultConfig(t.TempDir())
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Webhook.Mode = WebhookMode("invalid")
	cfg.Projects = []ProjectRefConfig{{ID: "p1", Name: "P1", RepoPath: t.TempDir(), Webhook: ProjectWebhookConfig{Mode: WebhookMode("bad")}}}
	err = Validate(cfg)
	validationErr, ok := err.(*ConfigValidationError)
	if !ok {
		t.Fatalf("Validate() error = %T, want *ConfigValidationError", err)
	}
	if len(validationErr.Issues) != 2 {
		t.Fatalf("Validate() issues = %#v, want 2 mode issues", validationErr.Issues)
	}
}

func TestValidateRequiresTunnelSettingsForGlobalTunnelMode(t *testing.T) {
	t.Parallel()
	cfg, err := DefaultConfig(t.TempDir())
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Webhook.Enabled = true
	cfg.Webhook.Mode = WebhookModeTunnel
	err = Validate(cfg)
	validationErr, ok := err.(*ConfigValidationError)
	if !ok {
		t.Fatalf("Validate() error = %T, want *ConfigValidationError", err)
	}
	if len(validationErr.Issues) != 2 {
		t.Fatalf("Validate() issues = %#v, want tunnel listen/public issues", validationErr.Issues)
	}
}

func TestValidateRequiresTunnelSettingsForProjectTunnelOverride(t *testing.T) {
	t.Parallel()
	cfg, err := DefaultConfig(t.TempDir())
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Webhook.Enabled = true
	cfg.Projects = []ProjectRefConfig{{ID: "p1", Name: "P1", RepoPath: t.TempDir(), Webhook: ProjectWebhookConfig{Mode: WebhookModeTunnel}}}
	err = Validate(cfg)
	validationErr, ok := err.(*ConfigValidationError)
	if !ok {
		t.Fatalf("Validate() error = %T, want *ConfigValidationError", err)
	}
	if len(validationErr.Issues) != 2 {
		t.Fatalf("Validate() issues = %#v, want tunnel listen/public issues", validationErr.Issues)
	}
}

func TestValidateRejectsHostlessTunnelPublicBaseURL(t *testing.T) {
	t.Parallel()

	cfg, err := DefaultConfig(t.TempDir())
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Webhook.Enabled = true
	cfg.Webhook.Mode = WebhookModeTunnel
	cfg.Webhook.ListenPort = 8443
	cfg.Webhook.PublicBaseURL = "https://"

	err = Validate(cfg)
	validationErr, ok := err.(*ConfigValidationError)
	if !ok {
		t.Fatalf("Validate() error = %T, want *ConfigValidationError", err)
	}
	if len(validationErr.Issues) != 1 || validationErr.Issues[0].Path != "webhook.publicBaseUrl" {
		t.Fatalf("Validate() issues = %#v, want webhook publicBaseUrl issue", validationErr.Issues)
	}
}

func TestValidateRejectsTunnelPublicBaseURLWithQueryOrFragment(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		baseURL string
	}{
		{name: "query", baseURL: "https://hooks.example.test?t=dev"},
		{name: "fragment", baseURL: "https://hooks.example.test#dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := DefaultConfig(t.TempDir())
			if err != nil {
				t.Fatalf("DefaultConfig() error = %v", err)
			}
			cfg.Webhook.Enabled = true
			cfg.Webhook.Mode = WebhookModeTunnel
			cfg.Webhook.ListenPort = 8443
			cfg.Webhook.PublicBaseURL = tc.baseURL

			err = Validate(cfg)
			validationErr, ok := err.(*ConfigValidationError)
			if !ok {
				t.Fatalf("Validate() error = %T, want *ConfigValidationError", err)
			}
			if len(validationErr.Issues) != 1 || validationErr.Issues[0].Path != "webhook.publicBaseUrl" {
				t.Fatalf("Validate() issues = %#v, want webhook publicBaseUrl issue", validationErr.Issues)
			}
		})
	}
}

func TestNormalizeMergesPartialWebhookTunnelFields(t *testing.T) {
	t.Parallel()
	mode := WebhookModeTunnel
	port := 8443
	baseURL := "https://hooks.example.test"
	projectMode := WebhookModeTunnel
	callbackBase := "https://relay.example.test/proxy"
	partial := PartialConfig{
		Webhook: &PartialWebhookConfig{Mode: &mode, ListenPort: &port, PublicBaseURL: &baseURL},
		Projects: &[]PartialProjectRefConfig{
			{ID: "p1", Name: "P1", RepoPath: "/tmp/repo", Webhook: &PartialProjectWebhookConfig{Mode: &projectMode, CallbackBaseURL: callbackBase}},
		},
	}
	raw, err := MarshalConfigFile("config.toml", partial)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodePartialConfigFile("config.toml", raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Normalize(t.TempDir(), decoded)
	if err != nil {
		t.Fatalf("Normalize() error = %v", err)
	}
	if cfg.Webhook.Mode != WebhookModeTunnel || cfg.Webhook.ListenPort != 8443 || cfg.Webhook.PublicBaseURL != baseURL {
		t.Fatalf("Normalize() webhook = %#v", cfg.Webhook)
	}
	if len(cfg.Projects) != 1 || cfg.Projects[0].Webhook.Mode != WebhookModeTunnel || cfg.Projects[0].Webhook.CallbackBaseURL != callbackBase {
		t.Fatalf("Normalize() projects = %#v", cfg.Projects)
	}
}

func TestValidateProjectWebhookCallbackBaseURL(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cfg, err := DefaultConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Webhook.Enabled = true
	cfg.Webhook.Mode = WebhookModeTunnel
	cfg.Webhook.ListenPort = 8443
	cfg.Webhook.PublicBaseURL = "https://hooks.example.test/base"
	const path = "projects[0].webhook.callbackBaseUrl"
	for _, tc := range []struct {
		name string
		url  string
		mode WebhookMode
	}{
		{"http", "http://relay.example.test", WebhookModeTunnel},
		{"credentials", "https://user@relay.example.test", WebhookModeTunnel},
		{"query", "https://relay.example.test?example=1", WebhookModeTunnel},
		{"fragment", "https://relay.example.test#", WebhookModeTunnel},
		{"forwarder", "https://relay.example.test", WebhookModeGHForward},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := cfg
			candidate.Projects = []ProjectRefConfig{{
				ID: "p1", Name: "P1", RepoPath: root, Repo: "owner/repo",
				Webhook: ProjectWebhookConfig{Mode: tc.mode, CallbackBaseURL: tc.url},
			}}
			validationErr, ok := Validate(candidate).(*ConfigValidationError)
			if !ok || len(validationErr.Issues) != 1 || validationErr.Issues[0].Path != path {
				t.Fatalf("Validate() error = %v, want a validation issue at %s", validationErr, path)
			}
		})
	}
}
