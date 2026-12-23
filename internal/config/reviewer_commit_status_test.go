package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultConfigReviewerCommitStatusDefaults(t *testing.T) {
	t.Parallel()
	cfg, err := DefaultConfig(t.TempDir())
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	status := cfg.Roles.Reviewer.Behavior.CommitStatus
	if status.Enabled {
		t.Fatal("DefaultConfig() reviewer commitStatus.enabled = true, want false")
	}
	if status.Context != "looper/review" {
		t.Fatalf("DefaultConfig() reviewer commitStatus.context = %q, want looper/review", status.Context)
	}
}

func TestProjectRoleConfigsMergesReviewerCommitStatusOverrides(t *testing.T) {
	t.Parallel()
	cfg, err := DefaultConfig(t.TempDir())
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	enabled := true
	context := "ci/looper"
	cfg.Projects = []ProjectRefConfig{
		{ID: "demo", Name: "Demo", RepoPath: "/tmp/demo", Roles: &PartialRoleConfigs{Reviewer: &PartialReviewerRoleConfig{Behavior: &PartialReviewerConfig{CommitStatus: &PartialReviewerCommitStatusConfig{Enabled: &enabled, Context: &context}}}}},
		{ID: "enabled-only", Name: "Enabled only", RepoPath: "/tmp/enabled-only", Roles: &PartialRoleConfigs{Reviewer: &PartialReviewerRoleConfig{Behavior: &PartialReviewerConfig{CommitStatus: &PartialReviewerCommitStatusConfig{Enabled: &enabled}}}}},
	}
	if got := ProjectRoleConfigs(cfg, "demo").Reviewer.Behavior.CommitStatus; !got.Enabled || got.Context != "ci/looper" {
		t.Fatalf("ProjectRoleConfigs(demo) commitStatus = %#v, want enabled ci/looper", got)
	}
	if got := ProjectRoleConfigs(cfg, "enabled-only").Reviewer.Behavior.CommitStatus; !got.Enabled || got.Context != "looper/review" {
		t.Fatalf("ProjectRoleConfigs(enabled-only) commitStatus = %#v, want enabled with the default context", got)
	}
}

func TestValidateRejectsBadReviewerCommitStatusContext(t *testing.T) {
	t.Parallel()
	cfg, err := DefaultConfig(t.TempDir())
	if err != nil {
		t.Fatalf("DefaultConfig() error = %v", err)
	}
	cfg.Roles.Reviewer.Behavior.CommitStatus.Context = "  "
	long := strings.Repeat("x", 256)
	cfg.Projects = []ProjectRefConfig{{
		ID: "demo", Name: "Demo", RepoPath: t.TempDir(),
		Roles: &PartialRoleConfigs{Reviewer: &PartialReviewerRoleConfig{Behavior: &PartialReviewerConfig{CommitStatus: &PartialReviewerCommitStatusConfig{Context: &long}}}},
	}}
	err = ValidateWithOptions(cfg, ValidateOptions{DefaultWorktreeRoot: t.TempDir()})
	var validationErr *ConfigValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("Validate() error = %v, want ConfigValidationError", err)
	}
	assertValidationIssue(t, validationErr, "roles.reviewer.behavior.commitStatus.context", "must be a non-empty string")
	assertValidationIssue(t, validationErr, "projects[0].roles.reviewer.behavior.commitStatus.context", "must be at most 255 characters")
}

func TestLoadFileReadsReviewerCommitStatusFromTOML(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	configPath := filepath.Join(cwd, "config.toml")
	contents := "[roles.reviewer.behavior.commitStatus]\nenabled = true\ncontext = \"ci/looper\"\n"
	if err := os.WriteFile(configPath, []byte(contents), 0o644); err != nil {
		t.Fatalf("os.WriteFile() error = %v", err)
	}
	lookPath := fakeLookPath(map[string]string{"git": "/git", "gh": "/gh", "osascript": "/osascript"})
	loaded, err := LoadFile(LoadFileOptions{CWD: cwd, ConfigPath: configPath, LookupEnv: emptyEnvLookup, LookPath: lookPath})
	if err != nil {
		t.Fatalf("LoadFile() error = %v", err)
	}
	if got := loaded.Config.Roles.Reviewer.Behavior.CommitStatus; !got.Enabled || got.Context != "ci/looper" {
		t.Fatalf("LoadFile() reviewer commitStatus = %#v, want enabled ci/looper", got)
	}
}
