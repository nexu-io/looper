package restateobj

import (
	"fmt"
	"path"
	"strings"
)

// CharterConfig defines hard programmatic safety boundaries enforced by CharterGuard
// before any LLM review or external action is permitted.
type CharterConfig struct {
	MaxAttemptsPerSHA     int      `json:"maxAttemptsPerSha"`
	MaxBudgetMicros       int64    `json:"maxBudgetMicros"`
	ForbiddenPathPrefixes []string `json:"forbiddenPathPrefixes"`
	ShadowModeOnly        bool     `json:"shadowModeOnly"`
}

// DefaultCharterConfig returns conservative read-only shadow defaults.
func DefaultCharterConfig() CharterConfig {
	return CharterConfig{
		MaxAttemptsPerSHA:     3,
		MaxBudgetMicros:       5_000_000, // $5.00 in microdollars
		ForbiddenPathPrefixes: []string{".github/workflows/", ".github/actions/"},
		ShadowModeOnly:        true,
	}
}

// CharterCheckInput provides the runtime context inspected by CharterGuard.
type CharterCheckInput struct {
	Action         string
	HeadSHA        string
	AttemptsForSHA int
	SpentMicros    int64
	ChangedPaths   []string
	RequestedWrite bool
}

// CharterDecision is the deterministic allow/deny output of CharterGuard.
type CharterDecision struct {
	Allowed      bool     `json:"allowed"`
	Code         string   `json:"code"`
	Reason       string   `json:"reason"`
	MatchedPaths []string `json:"matchedPaths,omitempty"`
}

var mutatingActions = map[string]struct{}{
	"merge":          {},
	"auto_merge":     {},
	"close":          {},
	"push":           {},
	"force_push":     {},
	"comment":        {},
	"review_submit":  {},
	"approve":        {},
	"commit":         {},
	"edit":           {},
	"label":          {},
	"delete_branch":  {},
	"dispatch":       {},
	"workflow_write": {},
}

// EvaluateCharter enforces all hard safety invariants:
// 1. Read-only shadow boundary (blocks any merge/close/push/write action when ShadowModeOnly=true)
// 2. Max attempts per HeadSHA
// 3. Global microdollar budget cap
// 4. Forbidden path prefixes (e.g., .github/workflows/)
func EvaluateCharter(cfg CharterConfig, in CharterCheckInput) CharterDecision {
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if cfg.ShadowModeOnly {
		if in.RequestedWrite || isMutatingAction(action) {
			return CharterDecision{
				Allowed: false,
				Code:    "shadow_boundary_violation",
				Reason:  fmt.Sprintf("read-only shadow mode forbids mutating action %q (requestedWrite=%v)", in.Action, in.RequestedWrite),
			}
		}
	}

	if cfg.MaxAttemptsPerSHA > 0 && in.AttemptsForSHA >= cfg.MaxAttemptsPerSHA {
		return CharterDecision{
			Allowed: false,
			Code:    "max_attempts_exceeded",
			Reason:  fmt.Sprintf("head SHA %s reached max attempts (%d/%d)", in.HeadSHA, in.AttemptsForSHA, cfg.MaxAttemptsPerSHA),
		}
	}

	if cfg.MaxBudgetMicros > 0 && in.SpentMicros >= cfg.MaxBudgetMicros {
		return CharterDecision{
			Allowed: false,
			Code:    "budget_exceeded",
			Reason:  fmt.Sprintf("spent budget %d micros reached limit %d micros", in.SpentMicros, cfg.MaxBudgetMicros),
		}
	}

	if len(cfg.ForbiddenPathPrefixes) > 0 && len(in.ChangedPaths) > 0 {
		var matched []string
		for _, raw := range in.ChangedPaths {
			cleaned := normalizeRepoPath(raw)
			if cleaned == "" {
				continue
			}
			for _, prefix := range cfg.ForbiddenPathPrefixes {
				normPrefix := normalizePrefix(prefix)
				if normPrefix == "" {
					continue
				}
				if strings.HasPrefix(cleaned, normPrefix) || cleaned == strings.TrimSuffix(normPrefix, "/") {
					matched = append(matched, cleaned)
					break
				}
			}
		}
		if len(matched) > 0 {
			return CharterDecision{
				Allowed:      false,
				Code:         "forbidden_path_touched",
				Reason:       fmt.Sprintf("PR touches forbidden path(s): %s", strings.Join(matched, ", ")),
				MatchedPaths: matched,
			}
		}
	}

	return CharterDecision{
		Allowed: true,
		Code:    "ok",
		Reason:  "all charter guardrails satisfied",
	}
}

func isMutatingAction(action string) bool {
	if action == "" {
		return false
	}
	_, blocked := mutatingActions[action]
	return blocked
}

func normalizeRepoPath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	p = strings.TrimLeft(p, "/")
	if p == "" {
		return ""
	}
	cleaned := path.Clean("/" + p)
	return strings.TrimLeft(cleaned, "/")
}

func normalizePrefix(prefix string) string {
	hadSlash := strings.HasSuffix(strings.TrimSpace(prefix), "/")
	norm := normalizeRepoPath(prefix)
	if norm == "" {
		return ""
	}
	if hadSlash {
		return norm + "/"
	}
	return norm
}
