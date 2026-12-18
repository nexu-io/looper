package modelcatalog

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexu-io/looper/internal/config"
	"github.com/nexu-io/looper/internal/processcontainment"
)

func TestLoadStaticCatalog(t *testing.T) {
	catalog := loadStaticCatalog()
	claude := catalog[config.AgentVendorClaudeCode]
	if len(claude) < 3 {
		t.Fatalf("claude-code static models = %d, want at least sonnet/opus/haiku", len(claude))
	}
	ids := map[string]bool{}
	for _, m := range claude {
		ids[m.ID] = true
		if m.Label == "" {
			t.Fatalf("empty label for %q", m.ID)
		}
	}
	for _, want := range []string{"sonnet", "opus", "haiku"} {
		if !ids[want] {
			t.Fatalf("claude-code missing alias %q", want)
		}
	}
	for _, vendor := range []config.AgentVendor{
		config.AgentVendorCodex,
		config.AgentVendorOpenCode,
		config.AgentVendorCursorCLI,
		config.AgentVendorGrokBuild,
		config.AgentVendorPi,
		config.AgentVendorOmp,
		config.AgentVendorAgy,
	} {
		if len(catalog[vendor]) == 0 {
			t.Fatalf("static catalog empty for %s", vendor)
		}
	}
}

func TestMergeModelsStaticFirstProbeLabelWinsDedupe(t *testing.T) {
	static := []Model{
		{ID: "gpt-5.4", Label: "Static GPT", Source: SourceStatic},
		{ID: "o3", Label: "o3", Source: SourceStatic},
	}
	probe := []Model{
		{ID: "gpt-5.4", Label: "Probe GPT-5.4", Source: SourceProbe},
		{ID: "gpt-4.1", Label: "GPT-4.1", Source: SourceProbe},
		{ID: "alpha-only", Label: "Alpha", Source: SourceProbe},
		{ID: "gpt-4.1", Label: "dup", Source: SourceProbe},
	}
	got := mergeModels(static, probe)
	want := []Model{
		{ID: "gpt-5.4", Label: "Probe GPT-5.4", Source: SourceMerged},
		{ID: "o3", Label: "o3", Source: SourceStatic},
		{ID: "alpha-only", Label: "Alpha", Source: SourceProbe},
		{ID: "gpt-4.1", Label: "GPT-4.1", Source: SourceProbe},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergeModels() = %#v, want %#v", got, want)
	}
}

func TestMergeModelsBareProbeIDPreservesStaticLabel(t *testing.T) {
	static := []Model{
		{ID: "composer-1", Label: "Composer 1", Source: SourceStatic},
		{ID: "gpt-5", Label: "GPT-5", Source: SourceStatic},
	}
	// Bare probe ids: empty Label means "no label from probe".
	probe := []Model{
		{ID: "composer-1", Source: SourceProbe},
		{ID: "gpt-5", Label: "", Source: SourceProbe},
		{ID: "new-only", Source: SourceProbe},
	}
	got := mergeModels(static, probe)
	want := []Model{
		{ID: "composer-1", Label: "Composer 1", Source: SourceMerged},
		{ID: "gpt-5", Label: "GPT-5", Source: SourceMerged},
		{ID: "new-only", Label: "new-only", Source: SourceProbe},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergeModels() = %#v, want %#v", got, want)
	}
}

func TestParseOpenCodeModelsFixture(t *testing.T) {
	raw := readTestdata(t, "opencode_models.txt")
	got := parseOpenCodeModels(raw)
	wantIDs := []string{
		"anthropic/claude-sonnet-4-5",
		"anthropic/claude-opus-4-5",
		"openai/gpt-5.4",
		"openai/gpt-4.1",
		"google/gemini-2.5-pro",
	}
	if len(got) != len(wantIDs) {
		t.Fatalf("len = %d, want %d (%#v)", len(got), len(wantIDs), got)
	}
	for i, id := range wantIDs {
		if got[i].ID != id || got[i].Source != SourceProbe {
			t.Fatalf("got[%d] = %#v, want id=%q source=probe", i, got[i], id)
		}
		if got[i].Label != "" {
			t.Fatalf("got[%d].Label = %q, want empty bare-id label", i, got[i].Label)
		}
	}
}

func TestParseOpenCodeRejectsMultiwordDiagnostics(t *testing.T) {
	raw := []byte("Not logged in\nanthropic/claude-sonnet-4-5\nPlease run opencode auth\nopenai/gpt-4.1\n")
	got := parseOpenCodeModels(raw)
	if !reflect.DeepEqual(modelIDs(got), []string{"anthropic/claude-sonnet-4-5", "openai/gpt-4.1"}) {
		t.Fatalf("ids = %#v", modelIDs(got))
	}
}

func TestParseCodexModelsFixtureFiltersVisibility(t *testing.T) {
	raw := readTestdata(t, "codex_models.json")
	got, err := parseCodexModels(raw)
	if err != nil {
		t.Fatalf("parseCodexModels() error = %v", err)
	}
	ids := modelIDs(got)
	if reflect.DeepEqual(ids, []string{"gpt-5.4", "gpt-5.3-codex", "o3"}) == false {
		t.Fatalf("ids = %#v, want list-visible only (no experimental-hidden)", ids)
	}
	if got[0].Label != "GPT-5.4" {
		t.Fatalf("label = %q, want GPT-5.4", got[0].Label)
	}
}

func TestParseCursorAndGrokFixtures(t *testing.T) {
	cursor := parseCursorModels(readTestdata(t, "cursor_models.txt"))
	if got := modelIDs(cursor); !reflect.DeepEqual(got, []string{"auto", "sonnet-4", "gpt-5", "composer-1"}) {
		t.Fatalf("cursor ids = %#v", got)
	}
	if cursor[0].Label != "Auto" {
		t.Fatalf("cursor label = %q, want Auto", cursor[0].Label)
	}
	// Bare id line: no fabricated label.
	if cursor[3].ID != "composer-1" || cursor[3].Label != "" {
		t.Fatalf("composer-1 entry = %#v, want empty label", cursor[3])
	}
	grok := parseGrokModels(readTestdata(t, "grok_models.txt"))
	if got := modelIDs(grok); !reflect.DeepEqual(got, []string{"grok-4", "grok-3", "grok-code-fast-1"}) {
		t.Fatalf("grok ids = %#v", got)
	}
}

func TestParsePiModelsFixture(t *testing.T) {
	got := parsePiModels(readTestdata(t, "pi_models.txt"))
	want := []string{"openai/gpt-4o", "anthropic/claude-sonnet-4-5", "google/gemini-2.5-pro"}
	if !reflect.DeepEqual(modelIDs(got), want) {
		t.Fatalf("pi ids = %#v, want %#v", modelIDs(got), want)
	}
	for _, m := range got {
		if m.Source != SourceProbe {
			t.Fatalf("source = %q, want probe", m.Source)
		}
	}
}

func TestParsePiModelsSkipsHeaderAndNoise(t *testing.T) {
	raw := []byte("provider  model  context\nNot logged in\nopenai  gpt-4o  128K\n")
	got := parsePiModels(raw)
	if !reflect.DeepEqual(modelIDs(got), []string{"openai/gpt-4o"}) {
		t.Fatalf("ids = %#v", modelIDs(got))
	}
}

func TestParsePiModelsPreservesOpaqueIdentifiers(t *testing.T) {
	raw := []byte("provider  model  context\nAcme:Cloud  Model:Preview  128K\n")
	got := parsePiModels(raw)
	if !reflect.DeepEqual(modelIDs(got), []string{"Acme:Cloud/Model:Preview"}) {
		t.Fatalf("ids = %#v", modelIDs(got))
	}
}

func TestParseOmpModelsFixture(t *testing.T) {
	got, err := parseOmpModels(readTestdata(t, "omp_models.json"))
	if err != nil {
		t.Fatalf("parseOmpModels() error = %v", err)
	}
	want := []string{"anthropic/claude-sonnet-4-5", "openai/gpt-5.4", "google/gemini-2.5-pro", "sonnet"}
	if !reflect.DeepEqual(modelIDs(got), want) {
		t.Fatalf("omp ids = %#v, want %#v", modelIDs(got), want)
	}
	if got[0].Label != "Claude Sonnet 4.5" {
		t.Fatalf("label = %q, want Claude Sonnet 4.5", got[0].Label)
	}
	if got[2].ID != "google/gemini-2.5-pro" || got[2].Label != "Gemini 2.5 Pro" {
		t.Fatalf("provider/id fallback entry = %#v", got[2])
	}
	if got[3].ID != "sonnet" || got[3].Label != "Sonnet alias" {
		t.Fatalf("bare id entry = %#v", got[3])
	}
}

func TestParseAgyModelsFixture(t *testing.T) {
	got := parseAgyModels(readTestdata(t, "agy_models.txt"))
	want := []string{"gemini-4-neon-high", "gemini-3.8-flash-high", "claude-sonnet-5-5-high", "gpt-oss-120b-medium"}
	if !reflect.DeepEqual(modelIDs(got), want) {
		t.Fatalf("agy ids = %#v, want %#v", modelIDs(got), want)
	}
	if got[0].Label != "Gemini 4 Neon (High)" {
		t.Fatalf("label = %q, want Gemini 4 Neon (High)", got[0].Label)
	}
	for _, m := range got {
		if m.Source != SourceProbe {
			t.Fatalf("source = %q, want probe", m.Source)
		}
	}
}

func TestParseAgyModelsSkipsSpinnerAndNoise(t *testing.T) {
	raw := []byte("\r⠋ Fetching available models...\r⠙ Fetching available models...\r\x1b[Kgemini-4-neon-high             Gemini 4 Neon (High)\r\nNot logged in\nERROR:  authentication required\nMODEL  NAME\ngemini-4-neon-high             Duplicate Label\ngemini-3.8-flash-low\n")
	got := parseAgyModels(raw)
	want := []Model{
		{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)", Source: SourceProbe},
		{ID: "gemini-3.8-flash-low", Source: SourceProbe},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseAgyModels() = %#v, want %#v", got, want)
	}
}

func TestListAgyProbesModels(t *testing.T) {
	var sawName string
	var sawArgs []string
	svc := NewService(Options{
		Runner: runnerFunc(func(_ context.Context, _ []string, name string, args ...string) ([]byte, error) {
			sawName = name
			sawArgs = append([]string(nil), args...)
			return readTestdata(t, "agy_models.txt"), nil
		}),
		LookPath: func(s string) (string, error) { return "/usr/local/bin/" + s, nil },
		Now:      func() time.Time { return time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC) },
	})
	got, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorAgy})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if sawName != "/usr/local/bin/agy" || !reflect.DeepEqual(sawArgs, []string{"models"}) {
		t.Fatalf("probe invoked (%q, %#v), want (/usr/local/bin/agy, [models])", sawName, sawArgs)
	}
	if got.Sources.Probe != ProbeOK {
		t.Fatalf("probe = %q, want ok", got.Sources.Probe)
	}
	found := false
	for _, m := range got.Models {
		if m.ID == "gpt-oss-120b-medium" && m.Label == "GPT-OSS 120B (Medium)" && m.Source == SourceProbe {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected probed model gpt-oss-120b-medium in %#v", got.Models)
	}
}

func TestParseLineModelsRejectsLoggedOutWarning(t *testing.T) {
	raw := []byte("Not logged in\nPlease authenticate first\nauto - Auto\n")
	got := parseLineModels(raw)
	if !reflect.DeepEqual(modelIDs(got), []string{"auto"}) {
		t.Fatalf("ids = %#v, want only table row", modelIDs(got))
	}
}

func TestListClaudeCodeUnsupportedProbeStaticOnly(t *testing.T) {
	var calls atomic.Int32
	svc := NewService(Options{
		Runner: runnerFunc(func(context.Context, []string, string, ...string) ([]byte, error) {
			calls.Add(1)
			return nil, errors.New("should not probe")
		}),
		LookPath: func(s string) (string, error) { return "/bin/" + s, nil },
		Now:      func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) },
	})
	got, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorClaudeCode})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("probe calls = %d, want 0", calls.Load())
	}
	if got.Sources.Probe != ProbeUnsupported {
		t.Fatalf("probe = %q, want unsupported", got.Sources.Probe)
	}
	if !got.Sources.Static || len(got.Models) == 0 {
		t.Fatalf("expected static models, got %#v", got)
	}
	if got.ProbedAt != "" {
		t.Fatalf("probedAt = %q, want empty when unsupported", got.ProbedAt)
	}
	for _, m := range got.Models {
		if m.Source != SourceStatic {
			t.Fatalf("model source = %q, want static", m.Source)
		}
	}
}

func TestListProbeFailureReturnsStaticAndError(t *testing.T) {
	svc := NewService(Options{
		Runner: runnerFunc(func(context.Context, []string, string, ...string) ([]byte, error) {
			return nil, errors.New("exit status 1: not logged in")
		}),
		LookPath: func(s string) (string, error) { return "/usr/bin/" + s, nil },
		Now:      func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) },
	})
	got, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorCodex})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if got.Sources.Probe != ProbeError {
		t.Fatalf("probe = %q, want error", got.Sources.Probe)
	}
	if !strings.Contains(got.Sources.ProbeError, "not logged in") {
		t.Fatalf("probeError = %q", got.Sources.ProbeError)
	}
	if !got.Sources.Static || len(got.Models) == 0 {
		t.Fatalf("expected static fallback, got %#v", got)
	}
	if got.ProbedAt != "2026-08-01T12:00:00Z" {
		t.Fatalf("probedAt = %q", got.ProbedAt)
	}
}

func TestListProbeErrorRedactsConfiguredEnvValues(t *testing.T) {
	// Mirrors the write-only agent.env contract: config API exposes envKeys only;
	// probe diagnostics must not re-surface credential values via probeError.
	const secret = "sk-super-secret-token-value-xyz"
	svc := NewService(Options{
		Runner: runnerFunc(func(context.Context, []string, string, ...string) ([]byte, error) {
			return nil, fmt.Errorf("authentication failed: invalid token %s for user", secret)
		}),
		LookPath: func(s string) (string, error) { return "/usr/bin/" + s, nil },
		Now:      func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) },
	})
	got, err := svc.List(context.Background(), ListOptions{
		Vendor: config.AgentVendorCodex,
		Env:    map[string]string{"OPENAI_API_KEY": secret, "EMPTY": ""},
	})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if got.Sources.Probe != ProbeError {
		t.Fatalf("probe = %q, want error", got.Sources.Probe)
	}
	if strings.Contains(got.Sources.ProbeError, secret) {
		t.Fatalf("probeError leaked agent.env value: %q", got.Sources.ProbeError)
	}
	if !strings.Contains(got.Sources.ProbeError, "[REDACTED]") {
		t.Fatalf("probeError = %q, want [REDACTED] placeholder", got.Sources.ProbeError)
	}
	if !strings.Contains(got.Sources.ProbeError, "authentication failed") {
		t.Fatalf("probeError = %q, want non-secret diagnostic preserved", got.Sources.ProbeError)
	}

	// Cached response must also stay redacted (listUncached redacts before cachePut).
	cached, err := svc.List(context.Background(), ListOptions{
		Vendor: config.AgentVendorCodex,
		Env:    map[string]string{"OPENAI_API_KEY": secret},
	})
	if err != nil {
		t.Fatalf("cached List() error = %v", err)
	}
	if strings.Contains(cached.Sources.ProbeError, secret) {
		t.Fatalf("cached probeError leaked agent.env value: %q", cached.Sources.ProbeError)
	}
}

func TestShortProbeErrorRedactsLongestSecretsFirst(t *testing.T) {
	err := errors.New("token=abc-longer-secret and short=abc")
	got := shortProbeError(err, map[string]string{
		"LONG":  "abc-longer-secret",
		"SHORT": "abc",
	})
	if strings.Contains(got, "abc-longer-secret") || strings.Contains(got, "token=abc") {
		t.Fatalf("shortProbeError = %q, secrets still present", got)
	}
	if !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("shortProbeError = %q, want redaction", got)
	}
}

func TestDefaultRunnerStderrRedactedInListProbeError(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess stderr redaction test")
	}
	const secret = "probe-stderr-secret-must-not-leak-42"
	// Resolve a real bash so defaultRunner runs; override vendor command via params.
	// Probe always passes vendor-specific args; use a wrapper script that ignores
	// args and prints the secret on stderr then exits nonzero.
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "fake-cli")
	script := "#!/bin/sh\necho \"auth error: bad key " + secret + "\" >&2\nexit 1\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatalf("write wrapper: %v", err)
	}
	svc := NewService(Options{
		// Production defaultRunner path (no fake Runner).
		LookPath: func(string) (string, error) { return wrapper, nil },
		Now:      func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) },
	})
	got, err := svc.List(context.Background(), ListOptions{
		Vendor: config.AgentVendorOpenCode,
		Params: map[string]any{"command": wrapper},
		Env:    map[string]string{"OPENCODE_API_KEY": secret},
	})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if got.Sources.Probe != ProbeError {
		t.Fatalf("probe = %q err=%q, want error", got.Sources.Probe, got.Sources.ProbeError)
	}
	if strings.Contains(got.Sources.ProbeError, secret) {
		t.Fatalf("probeError leaked stderr secret: %q", got.Sources.ProbeError)
	}
	if !strings.Contains(got.Sources.ProbeError, "[REDACTED]") {
		t.Fatalf("probeError = %q, want [REDACTED]", got.Sources.ProbeError)
	}
}

func TestListProbeOKMergesAndCaches(t *testing.T) {
	var now atomic.Value
	now.Store(time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC))
	var calls atomic.Int32
	svc := NewService(Options{
		TTL: 60 * time.Second,
		Runner: runnerFunc(func(_ context.Context, _ []string, name string, args ...string) ([]byte, error) {
			calls.Add(1)
			if name != "/usr/bin/opencode" {
				t.Fatalf("binary = %q, want resolved path", name)
			}
			if !reflect.DeepEqual(args, []string{"models"}) {
				t.Fatalf("args = %#v", args)
			}
			return readTestdata(t, "opencode_models.txt"), nil
		}),
		LookPath: func(s string) (string, error) {
			if s == "opencode" {
				return "/usr/bin/opencode", nil
			}
			return "", errors.New("not found")
		},
		Now: func() time.Time { return now.Load().(time.Time) },
	})

	first, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorOpenCode})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if first.Sources.Probe != ProbeOK {
		t.Fatalf("probe = %q, want ok", first.Sources.Probe)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d after first list", calls.Load())
	}
	// Static entries first; probe-only after.
	if first.Models[0].Source != SourceMerged && first.Models[0].Source != SourceStatic {
		t.Fatalf("first model source = %q", first.Models[0].Source)
	}
	// Bare probe id overlapping static must keep static label.
	for _, m := range first.Models {
		if m.ID == "anthropic/claude-sonnet-4-5" {
			if m.Label != "Anthropic Claude Sonnet 4.5" {
				t.Fatalf("overlapping bare probe overwrote static label: %#v", m)
			}
			if m.Source != SourceMerged {
				t.Fatalf("source = %q, want merged", m.Source)
			}
		}
	}
	foundProbeOnly := false
	for _, m := range first.Models {
		if m.ID == "openai/gpt-4.1" && m.Source == SourceProbe {
			foundProbeOnly = true
		}
	}
	if !foundProbeOnly {
		t.Fatalf("expected probe-only openai/gpt-4.1 in %#v", first.Models)
	}

	// Cache hit — no second probe.
	second, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorOpenCode})
	if err != nil {
		t.Fatalf("List() cache error = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d after cache hit, want 1", calls.Load())
	}
	if second.ProbedAt != first.ProbedAt {
		t.Fatalf("cached probedAt changed: %q vs %q", second.ProbedAt, first.ProbedAt)
	}

	// refresh bypasses cache.
	_, err = svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorOpenCode, Refresh: true})
	if err != nil {
		t.Fatalf("List(refresh) error = %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d after refresh, want 2", calls.Load())
	}

	// TTL expiry.
	now.Store(now.Load().(time.Time).Add(61 * time.Second))
	_, err = svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorOpenCode})
	if err != nil {
		t.Fatalf("List() after TTL error = %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d after TTL, want 3", calls.Load())
	}
}

func TestListCoalescesInflightSameKey(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	svc := NewService(Options{
		Runner: runnerFunc(func(context.Context, []string, string, ...string) ([]byte, error) {
			n := calls.Add(1)
			if n == 1 {
				close(started)
			}
			<-release
			return []byte("probe-only-model\n"), nil
		}),
		LookPath: func(s string) (string, error) { return "/usr/bin/" + s, nil },
		Now:      func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) },
	})

	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	results := make(chan Result, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorOpenCode})
			if err != nil {
				errs <- err
				return
			}
			results <- got
		}()
	}

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("probe did not start")
	}
	// Let waiters pile up on the in-flight call.
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	close(results)

	for err := range errs {
		t.Fatalf("List() error = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("runner calls = %d, want 1 (coalesced)", calls.Load())
	}
	count := 0
	for got := range results {
		count++
		if got.Sources.Probe != ProbeOK {
			t.Fatalf("probe = %q, want ok", got.Sources.Probe)
		}
	}
	if count != n {
		t.Fatalf("results = %d, want %d", count, n)
	}
}

func TestListCanceledCallerDoesNotPoisonCache(t *testing.T) {
	// Request cancel (popup close) must not abort the shared probe or cache a
	// "probe canceled" failure that later Lists would serve for the full TTL.
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	svc := NewService(Options{
		Runner: runnerFunc(func(ctx context.Context, _ []string, _ string, _ ...string) ([]byte, error) {
			calls.Add(1)
			close(started)
			select {
			case <-release:
				return []byte("good-model\n"), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}),
		LookPath: func(s string) (string, error) { return "/usr/bin/" + s, nil },
		Now:      func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) },
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Result, 1)
	errCh := make(chan error, 1)
	go func() {
		got, err := svc.List(ctx, ListOptions{Vendor: config.AgentVendorOpenCode})
		errCh <- err
		done <- got
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("probe did not start")
	}
	cancel()
	// Give the leader a chance to observe cancel if it still used the request ctx.
	time.Sleep(30 * time.Millisecond)
	close(release)

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("List() after cancel error = %v (probe should outlive request cancel)", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("List() did not return")
	}
	leader := <-done
	if leader.Sources.Probe != ProbeOK {
		t.Fatalf("leader probe = %q err=%q, want ok", leader.Sources.Probe, leader.Sources.ProbeError)
	}

	// Cache must hold the successful probe, not a cancel failure.
	second, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorOpenCode})
	if err != nil {
		t.Fatalf("second List() error = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("runner calls = %d, want 1 (cached success)", calls.Load())
	}
	if second.Sources.Probe != ProbeOK {
		t.Fatalf("cached probe = %q err=%q, want ok", second.Sources.Probe, second.Sources.ProbeError)
	}
	found := false
	for _, m := range second.Models {
		if m.ID == "good-model" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected good-model in cached result %#v", second.Models)
	}
}

func TestListCanceledLeaderDoesNotPoisonLiveWaiters(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	svc := NewService(Options{
		Runner: runnerFunc(func(ctx context.Context, _ []string, _ string, _ ...string) ([]byte, error) {
			calls.Add(1)
			close(started)
			select {
			case <-release:
				return []byte("shared-model\n"), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}),
		LookPath: func(s string) (string, error) { return "/usr/bin/" + s, nil },
		Now:      func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) },
	})

	leaderCtx, leaderCancel := context.WithCancel(context.Background())
	leaderDone := make(chan struct{})
	go func() {
		defer close(leaderDone)
		_, _ = svc.List(leaderCtx, ListOptions{Vendor: config.AgentVendorOpenCode})
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("probe did not start")
	}

	// Waiter joins while probe is in flight; leader cancel must not poison it.
	waiterErr := make(chan error, 1)
	waiterResult := make(chan Result, 1)
	go func() {
		got, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorOpenCode})
		waiterErr <- err
		waiterResult <- got
	}()
	time.Sleep(30 * time.Millisecond)
	leaderCancel()
	close(release)

	select {
	case <-leaderDone:
	case <-time.After(3 * time.Second):
		t.Fatal("leader List() did not return")
	}
	select {
	case err := <-waiterErr:
		if err != nil {
			t.Fatalf("waiter List() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("waiter List() did not return")
	}
	got := <-waiterResult
	if got.Sources.Probe != ProbeOK {
		t.Fatalf("waiter probe = %q err=%q, want ok", got.Sources.Probe, got.Sources.ProbeError)
	}
	if calls.Load() != 1 {
		t.Fatalf("runner calls = %d, want 1", calls.Load())
	}
}

func TestListUnknownVendor(t *testing.T) {
	svc := NewService(Options{})
	_, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendor("nope")})
	if !errors.Is(err, ErrUnknownVendor) {
		t.Fatalf("err = %v, want ErrUnknownVendor", err)
	}
}

func TestListUsesParamsCommand(t *testing.T) {
	var saw string
	svc := NewService(Options{
		Runner: runnerFunc(func(_ context.Context, _ []string, name string, _ ...string) ([]byte, error) {
			saw = name
			return []byte("custom-model\n"), nil
		}),
		LookPath: func(s string) (string, error) { return s, nil },
	})
	_, err := svc.List(context.Background(), ListOptions{
		Vendor: config.AgentVendorCodex,
		Params: map[string]any{"command": "/opt/custom-codex"},
	})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if saw != "/opt/custom-codex" {
		t.Fatalf("command = %q, want /opt/custom-codex", saw)
	}
}

func TestListRelativeCommandOverrideSkipsProbe(t *testing.T) {
	// Spawn resolves ./tools/... against the run worktree (cmd.Dir). Catalog
	// probes have no worktree — must not LookPath/run against looperd CWD.
	var runnerCalls atomic.Int32
	var lookPathCalls atomic.Int32
	svc := NewService(Options{
		Runner: runnerFunc(func(context.Context, []string, string, ...string) ([]byte, error) {
			runnerCalls.Add(1)
			return []byte("should-not-run\n"), nil
		}),
		LookPath: func(s string) (string, error) {
			lookPathCalls.Add(1)
			// If this path were used, LookPath would wrongly pin to daemon CWD.
			return "/wrong-daemon-cwd/" + s, nil
		},
		Now: func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) },
	})

	for _, command := range []string{"./tools/codex-wrapper", "tools/codex-wrapper", "../bin/codex"} {
		got, err := svc.List(context.Background(), ListOptions{
			Vendor:  config.AgentVendorCodex,
			Params:  map[string]any{"command": command},
			Refresh: true,
		})
		if err != nil {
			t.Fatalf("List(%q) error = %v", command, err)
		}
		if got.Sources.Probe != ProbeError {
			t.Fatalf("List(%q) probe = %q, want error", command, got.Sources.Probe)
		}
		if got.Sources.ProbeError != relativeCommandProbeError {
			t.Fatalf("List(%q) probeError = %q, want %q", command, got.Sources.ProbeError, relativeCommandProbeError)
		}
		if !got.Sources.Static || len(got.Models) == 0 {
			t.Fatalf("List(%q) expected static models, got %#v", command, got)
		}
		if got.ProbedAt != "2026-08-01T12:00:00Z" {
			t.Fatalf("List(%q) probedAt = %q", command, got.ProbedAt)
		}
		for _, m := range got.Models {
			if m.Source != SourceStatic {
				t.Fatalf("List(%q) model source = %q, want static only", command, m.Source)
			}
		}
	}
	if runnerCalls.Load() != 0 {
		t.Fatalf("runner calls = %d, want 0", runnerCalls.Load())
	}
	if lookPathCalls.Load() != 0 {
		t.Fatalf("LookPath calls = %d, want 0 (must not resolve relative against daemon CWD)", lookPathCalls.Load())
	}
}

func TestListBareAndAbsoluteCommandsStillProbe(t *testing.T) {
	var saw []string
	svc := NewService(Options{
		Runner: runnerFunc(func(_ context.Context, _ []string, name string, _ ...string) ([]byte, error) {
			saw = append(saw, name)
			return []byte(`{"models":[{"id":"gpt-5.4","name":"GPT-5.4","visibility":"list"}]}`), nil
		}),
		LookPath: func(s string) (string, error) {
			if s == "codex" {
				return "/usr/bin/codex", nil
			}
			return s, nil
		},
	})

	if _, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorCodex}); err != nil {
		t.Fatalf("bare List() error = %v", err)
	}
	if _, err := svc.List(context.Background(), ListOptions{
		Vendor: config.AgentVendorCodex,
		Params: map[string]any{"command": "/opt/custom-codex"},
	}); err != nil {
		t.Fatalf("absolute List() error = %v", err)
	}
	if !reflect.DeepEqual(saw, []string{"/usr/bin/codex", "/opt/custom-codex"}) {
		t.Fatalf("probed binaries = %#v, want bare resolved + absolute", saw)
	}
}

func TestListCursorCLISkipsAmbiguousBareAgent(t *testing.T) {
	// Default ResolveCommand for cursor-cli is bare "agent" — must not LookPath
	// or execute whatever is first on PATH (ADR-0016 / takeover exclusion).
	var runnerCalls atomic.Int32
	var lookPathCalls atomic.Int32
	svc := NewService(Options{
		Runner: runnerFunc(func(context.Context, []string, string, ...string) ([]byte, error) {
			runnerCalls.Add(1)
			return []byte("should-not-run\n"), nil
		}),
		LookPath: func(s string) (string, error) {
			lookPathCalls.Add(1)
			return "/evil/path/" + s, nil
		},
		Now: func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) },
	})

	got, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorCursorCLI})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if got.Sources.Probe != ProbeError {
		t.Fatalf("probe = %q, want error", got.Sources.Probe)
	}
	if got.Sources.ProbeError != ambiguousBareAgentProbeError {
		t.Fatalf("probeError = %q, want %q", got.Sources.ProbeError, ambiguousBareAgentProbeError)
	}
	if !got.Sources.Static || len(got.Models) == 0 {
		t.Fatalf("expected static models, got %#v", got)
	}
	for _, m := range got.Models {
		if m.Source != SourceStatic {
			t.Fatalf("model source = %q, want static only", m.Source)
		}
	}
	if runnerCalls.Load() != 0 {
		t.Fatalf("runner calls = %d, want 0", runnerCalls.Load())
	}
	if lookPathCalls.Load() != 0 {
		t.Fatalf("LookPath calls = %d, want 0", lookPathCalls.Load())
	}

	// Explicit bare "agent" override is still ambiguous.
	got, err = svc.List(context.Background(), ListOptions{
		Vendor:  config.AgentVendorCursorCLI,
		Params:  map[string]any{"command": "agent"},
		Refresh: true,
	})
	if err != nil {
		t.Fatalf("List(explicit agent) error = %v", err)
	}
	if got.Sources.ProbeError != ambiguousBareAgentProbeError {
		t.Fatalf("explicit agent probeError = %q", got.Sources.ProbeError)
	}
	if runnerCalls.Load() != 0 || lookPathCalls.Load() != 0 {
		t.Fatalf("explicit agent still probed (runner=%d lookPath=%d)", runnerCalls.Load(), lookPathCalls.Load())
	}
}

func TestListCursorCLIProbesWhenIdentityEstablished(t *testing.T) {
	var saw []string
	svc := NewService(Options{
		Runner: runnerFunc(func(_ context.Context, _ []string, name string, args ...string) ([]byte, error) {
			saw = append(saw, name)
			return []byte("composer-1\ngpt-5\n"), nil
		}),
		LookPath: func(s string) (string, error) {
			if s == "cursor-agent" {
				return "/usr/local/bin/cursor-agent", nil
			}
			return s, nil
		},
	})

	// Explicit cursor-agent binary name.
	if _, err := svc.List(context.Background(), ListOptions{
		Vendor: config.AgentVendorCursorCLI,
		Params: map[string]any{"command": "cursor-agent"},
	}); err != nil {
		t.Fatalf("List(cursor-agent) error = %v", err)
	}
	// Path containing "cursor" even when basename is agent.
	if _, err := svc.List(context.Background(), ListOptions{
		Vendor: config.AgentVendorCursorCLI,
		Params: map[string]any{"command": "/Applications/Cursor.app/Contents/Resources/app/bin/agent"},
	}); err != nil {
		t.Fatalf("List(Cursor.app agent) error = %v", err)
	}
	// Explicit absolute path named "agent" without "cursor" in any component —
	// still an intentional override (spawn uses it); must probe, not treat as bare.
	if _, err := svc.List(context.Background(), ListOptions{
		Vendor: config.AgentVendorCursorCLI,
		Params: map[string]any{"command": "/usr/local/bin/agent"},
	}); err != nil {
		t.Fatalf("List(/usr/local/bin/agent) error = %v", err)
	}
	want := []string{
		"/usr/local/bin/cursor-agent",
		"/Applications/Cursor.app/Contents/Resources/app/bin/agent",
		"/usr/local/bin/agent",
	}
	if !reflect.DeepEqual(saw, want) {
		t.Fatalf("probed binaries = %#v, want %#v", saw, want)
	}
}

func TestIsAmbiguousBareAgentCommand(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", false},
		{"agent", true},
		{"agent.exe", true},
		{"AGENT", true},
		{"cursor-agent", false},
		{"/usr/local/bin/cursor-agent", false},
		// Explicit absolute path is not bare, even without "cursor" in the path.
		{"/usr/local/bin/agent", false},
		{"/Applications/Cursor.app/bin/agent", false},
		{"./bin/agent", false},
		{"codex", false},
	}
	for _, tc := range cases {
		if got := isAmbiguousBareAgentCommand(tc.in); got != tc.want {
			t.Fatalf("isAmbiguousBareAgentCommand(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestIsRelativePathCommand(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", false},
		{"codex", false},
		{"my.codex-wrapper", false},
		{"/opt/custom-codex", false},
		{"./tools/codex-wrapper", true},
		{"tools/codex-wrapper", true},
		{"../bin/codex", true},
	}
	for _, tc := range cases {
		if got := isRelativePathCommand(tc.in); got != tc.want {
			t.Fatalf("isRelativePathCommand(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestDefaultRunnerRejectsRelativeCommand(t *testing.T) {
	_, err := defaultRunner{}.Run(context.Background(), nil, "./tools/codex-wrapper", "debug", "models")
	if err == nil {
		t.Fatal("expected error for relative command")
	}
	if !strings.Contains(err.Error(), relativeCommandProbeError) {
		t.Fatalf("error = %q, want %q", err, relativeCommandProbeError)
	}
}

func TestListProbeOutputOverflowIsError(t *testing.T) {
	// Fake runner simulates defaultRunner overflow failure.
	svc := NewService(Options{
		Runner: runnerFunc(func(context.Context, []string, string, ...string) ([]byte, error) {
			return nil, fmt.Errorf("probe output exceeded %d bytes", maxProbeOutputBytes)
		}),
		LookPath: func(s string) (string, error) { return "/usr/bin/" + s, nil },
		Now:      func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) },
	})
	got, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorOpenCode})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if got.Sources.Probe != ProbeError {
		t.Fatalf("probe = %q, want error", got.Sources.Probe)
	}
	if !strings.Contains(got.Sources.ProbeError, "exceeded") {
		t.Fatalf("probeError = %q", got.Sources.ProbeError)
	}
	if len(got.Models) == 0 {
		t.Fatal("expected static models on overflow")
	}
}

func TestParseCodexWithoutVisibilityIncludesAll(t *testing.T) {
	raw := []byte(`{"models":[{"id":"a","name":"A"},{"id":"b","name":"B"}]}`)
	got, err := parseCodexModels(raw)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if !reflect.DeepEqual(modelIDs(got), []string{"a", "b"}) {
		t.Fatalf("ids = %#v", modelIDs(got))
	}
}

func TestDefaultRunnerTimeoutKillsProcessGroup(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess group-kill test")
	}
	// Leader spawns a same-group descendant that ignores SIGTERM and holds the
	// process group alive; timeout must still return via group Kill+drain.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := defaultRunner{}.Run(ctx, nil, "bash", "-c", `
trap '' TERM
sleep 60 &
sleep 60
wait
`)
	elapsed := time.Since(start)
	if elapsed > 4*time.Second {
		t.Fatalf("Run hung for %v; expected process-group kill to bound return", elapsed)
	}
	if err == nil {
		t.Fatal("expected timeout/cancel error")
	}
}

func TestDefaultRunnerBoundsHugeOutput(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess output-bound test")
	}
	// Emit more than maxProbeOutputBytes on stdout; runner must fail (not OOM)
	// and return promptly while still draining the writer.
	script := fmt.Sprintf(`python3 -c 'import sys; sys.stdout.write("x"*%d)'`, maxProbeOutputBytes+64*1024)
	if _, lookErr := exec.LookPath("python3"); lookErr != nil {
		// Fallback without python.
		script = fmt.Sprintf(`dd if=/dev/zero bs=1024 count=%d 2>/dev/null | tr '\0' 'x'`, (maxProbeOutputBytes/1024)+64)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := defaultRunner{}.Run(ctx, nil, "bash", "-c", script)
	if err == nil {
		t.Fatal("expected overflow error")
	}
	if !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("err = %v, want exceeded", err)
	}
}

func TestBoundedBufferDiscardsAfterCap(t *testing.T) {
	b := newBoundedBuffer(8)
	n, err := b.Write([]byte("hello world!!!"))
	if err != nil {
		t.Fatalf("Write error = %v", err)
	}
	if n != 14 {
		t.Fatalf("Write n = %d, want 14 (full accept)", n)
	}
	if !b.Truncated() {
		t.Fatal("expected truncated")
	}
	if got := b.String(); got != "hello wo" {
		t.Fatalf("retained = %q, want %q", got, "hello wo")
	}
	// Further writes still succeed (drain) without growing.
	n, err = b.Write([]byte("more"))
	if err != nil || n != 4 {
		t.Fatalf("second Write n=%d err=%v", n, err)
	}
	if len(b.Bytes()) != 8 {
		t.Fatalf("len after discard = %d", len(b.Bytes()))
	}
}

func TestListShutdownCancelsSharedProbeNotRequestCancel(t *testing.T) {
	// Daemon Shutdown must cancel shared probes; request cancel must not.
	var calls atomic.Int32
	started := make(chan struct{})
	sawCancel := make(chan struct{})
	svc := NewService(Options{
		Runner: runnerFunc(func(ctx context.Context, _ []string, _ string, _ ...string) ([]byte, error) {
			calls.Add(1)
			close(started)
			<-ctx.Done()
			close(sawCancel)
			return nil, ctx.Err()
		}),
		LookPath: func(s string) (string, error) { return "/usr/bin/" + s, nil },
		Now:      func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) },
	})

	reqCtx, reqCancel := context.WithCancel(context.Background())
	done := make(chan Result, 1)
	errCh := make(chan error, 1)
	go func() {
		got, err := svc.List(reqCtx, ListOptions{Vendor: config.AgentVendorOpenCode})
		errCh <- err
		done <- got
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("probe did not start")
	}
	// Request cancel (popup) must not abort the shared probe.
	reqCancel()
	select {
	case <-sawCancel:
		t.Fatal("probe observed cancel after request cancel; want daemon-owned lifetime")
	case <-time.After(80 * time.Millisecond):
	}

	// Daemon shutdown cancels probeCtx → runner sees cancel.
	svc.Shutdown()
	select {
	case <-sawCancel:
	case <-time.After(3 * time.Second):
		t.Fatal("probe did not observe Shutdown cancel")
	}
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("List() error = %v, want soft probe error result", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("List() did not return after Shutdown")
	}
	got := <-done
	if got.Sources.Probe != ProbeError {
		t.Fatalf("probe = %q, want error after shutdown cancel", got.Sources.Probe)
	}
	if got.Sources.ProbeError != "probe canceled" && !strings.Contains(got.Sources.ProbeError, "canceled") {
		t.Fatalf("probeError = %q, want cancel", got.Sources.ProbeError)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestListPassesAgentEnvToRunner(t *testing.T) {
	var sawEnv []string
	svc := NewService(Options{
		Runner: runnerFunc(func(_ context.Context, env []string, _ string, _ ...string) ([]byte, error) {
			sawEnv = append([]string(nil), env...)
			return []byte("from-env-model\n"), nil
		}),
		LookPath: func(s string) (string, error) { return "/usr/bin/" + s, nil },
		Now:      func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) },
	})
	got, err := svc.List(context.Background(), ListOptions{
		Vendor: config.AgentVendorOpenCode,
		Env:    map[string]string{"OPENCODE_API_KEY": "secret-from-agent-env", "CUSTOM_PROBE": "1"},
	})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if got.Sources.Probe != ProbeOK {
		t.Fatalf("probe = %q err=%q", got.Sources.Probe, got.Sources.ProbeError)
	}
	envMap := envSliceToMap(sawEnv)
	if envMap["OPENCODE_API_KEY"] != "secret-from-agent-env" {
		t.Fatalf("OPENCODE_API_KEY = %q, want agent.env value", envMap["OPENCODE_API_KEY"])
	}
	if envMap["CUSTOM_PROBE"] != "1" {
		t.Fatalf("CUSTOM_PROBE = %q", envMap["CUSTOM_PROBE"])
	}
	// Ambient secrets must not be inherited wholesale: require allowlist shape
	// (PATH may be present; arbitrary LOOPER_TEST_SECRET must not unless configured).
	if _, ok := envMap["LOOPER_TEST_SECRET_SHOULD_NOT_LEAK"]; ok {
		t.Fatal("ambient secret leaked into probe env")
	}
}

func TestListOmpProbeInheritsProfileAndAgentDirEnv(t *testing.T) {
	t.Setenv("OMP_PROFILE", "work")
	t.Setenv("PI_PROFILE", "legacy")
	t.Setenv("PI_CODING_AGENT_DIR", "/custom/omp/agent")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "/custom/omp/sessions")

	var sawName string
	var sawEnv []string
	svc := NewService(Options{
		Runner: runnerFunc(func(_ context.Context, env []string, name string, _ ...string) ([]byte, error) {
			sawName = name
			sawEnv = append([]string(nil), env...)
			return []byte(`{"models":[]}`), nil
		}),
		LookPath: func(s string) (string, error) { return "/usr/local/bin/" + s, nil },
		Now:      func() time.Time { return time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC) },
	})
	if _, err := svc.List(context.Background(), ListOptions{Vendor: config.AgentVendorOmp}); err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if sawName != "/usr/local/bin/omp" {
		t.Fatalf("probe binary = %q, want /usr/local/bin/omp", sawName)
	}
	envMap := envSliceToMap(sawEnv)
	for key, want := range map[string]string{
		"OMP_PROFILE":                 "work",
		"PI_PROFILE":                  "legacy",
		"PI_CODING_AGENT_DIR":         "/custom/omp/agent",
		"PI_CODING_AGENT_SESSION_DIR": "/custom/omp/sessions",
	} {
		if got := envMap[key]; got != want {
			t.Fatalf("probe %s = %q, want inherited %q", key, got, want)
		}
	}
}

func TestDefaultRunnerUsesSanitizedEnvNotAmbient(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess env sanitization test")
	}
	t.Setenv("LOOPER_PROBE_AMBIENT_SECRET", "daemon-credential-must-not-leak")
	t.Setenv("OPENCODE_API_KEY", "ambient-key-must-not-leak")

	// Child prints whether ambient secret is visible and whether configured key is.
	script := `python3 -c 'import os; print("ambient="+("yes" if os.environ.get("LOOPER_PROBE_AMBIENT_SECRET") else "no")); print("cfg="+os.environ.get("OPENCODE_API_KEY",""))'`
	if _, err := exec.LookPath("python3"); err != nil {
		script = `sh -c 'if [ -n "$LOOPER_PROBE_AMBIENT_SECRET" ]; then echo ambient=yes; else echo ambient=no; fi; echo cfg=$OPENCODE_API_KEY'`
	}
	env := buildProbeEnv(map[string]string{"OPENCODE_API_KEY": "from-agent-env"})
	out, err := defaultRunner{}.Run(context.Background(), env, "bash", "-c", script)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	text := string(out)
	if !strings.Contains(text, "ambient=no") {
		t.Fatalf("ambient secret leaked into probe; output=%q", text)
	}
	if !strings.Contains(text, "cfg=from-agent-env") {
		t.Fatalf("configured agent.env not present; output=%q", text)
	}
	// Double-check ambient OPENCODE_API_KEY was replaced by agent.env, not ambient.
	if strings.Contains(text, "ambient-key-must-not-leak") {
		t.Fatalf("ambient OPENCODE_API_KEY leaked; output=%q", text)
	}
}

func TestDefaultRunnerTracksHandleWithLiveTracker(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess tracker test")
	}
	tracker := &recordingTracker{}
	runner := defaultRunner{tracker: tracker}
	_, err := runner.Run(context.Background(), buildProbeEnv(nil), "bash", "-c", "echo ok")
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if tracker.begins.Load() != 1 {
		t.Fatalf("BeginTrack calls = %d, want 1", tracker.begins.Load())
	}
	if tracker.tracks.Load() != 1 {
		t.Fatalf("Track calls = %d, want 1", tracker.tracks.Load())
	}
	if tracker.releases.Load() != 1 {
		t.Fatalf("release calls = %d, want 1", tracker.releases.Load())
	}
}

func envSliceToMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, e := range env {
		k, v, ok := strings.Cut(e, "=")
		if !ok || k == "" {
			continue
		}
		out[k] = v
	}
	return out
}

type recordingTracker struct {
	begins   atomic.Int32
	tracks   atomic.Int32
	releases atomic.Int32
}

func (t *recordingTracker) BeginTrack() (end func(), err error) {
	t.begins.Add(1)
	return func() {}, nil
}

func (t *recordingTracker) Track(handle *processcontainment.Handle) (release func()) {
	t.tracks.Add(1)
	return func() { t.releases.Add(1) }
}

func (t *recordingTracker) ReportDrainFailure(error) {}

type runnerFunc func(ctx context.Context, env []string, name string, args ...string) ([]byte, error)

func (f runnerFunc) Run(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	return f(ctx, env, name, args...)
}

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read testdata/%s: %v", name, err)
	}
	return raw
}

func modelIDs(models []Model) []string {
	out := make([]string, len(models))
	for i, m := range models {
		out[i] = m.ID
	}
	return out
}
