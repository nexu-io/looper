package restateobj

import (
	"fmt"
	"strings"
)

// CharterConfig defines hard programmatic safety boundaries enforced by CharterGuard
// before any LLM review or external action is permitted.
type CharterConfig struct {
	MaxAttemptsPerSHA int   `json:"maxAttemptsPerSha"`
	MaxBudgetMicros   int64 `json:"maxBudgetMicros"`
	ShadowModeOnly    bool  `json:"shadowModeOnly"`
}

// DefaultCharterConfig returns conservative read-only shadow defaults.
func DefaultCharterConfig() CharterConfig {
	return CharterConfig{
		MaxAttemptsPerSHA: 3,
		MaxBudgetMicros:   5_000_000, // $5.00 in microdollars
		ShadowModeOnly:    true,
	}
}

// CharterCheckInput provides the runtime context inspected by CharterGuard.
type CharterCheckInput struct {
	Action         string
	HeadSHA        string
	AttemptsForSHA int
	SpentMicros    int64
	RequestedWrite bool
}

// CharterDecision is the deterministic allow/deny output of CharterGuard.
type CharterDecision struct {
	Allowed bool   `json:"allowed"`
	Code    string `json:"code"`
	Reason  string `json:"reason"`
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
//
// What a change touches is not checked here: the reviewer judges that.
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
