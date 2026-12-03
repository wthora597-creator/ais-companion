package core

import (
	"context"
	"errors"
	"time"
)

// ErrorCategory provides a strict, sanitized classification of every failure so
// retry, recovery, and diagnostic layers agree on exact semantics.
type ErrorCategory string

const (
	CategoryNone                ErrorCategory = "none"
	CategoryLocalAuth           ErrorCategory = "local_auth_failed"
	CategoryGoogleAuthExpired   ErrorCategory = "google_session_expired"
	CategoryAccountRestricted   ErrorCategory = "account_restricted"
	CategoryModelPermission     ErrorCategory = "model_permission_denied"
	CategoryTransientPermission ErrorCategory = "transient_permission_403"
	CategoryTransientNetwork    ErrorCategory = "upstream_transient_network"
	CategoryProxyError          ErrorCategory = "proxy_error"
	CategoryRateLimited         ErrorCategory = "upstream_rate_limited"
	CategoryUpstreamRuntime     ErrorCategory = "upstream_runtime_error"
	CategoryContentPolicy       ErrorCategory = "content_policy_blocked"
	CategoryClientCancelled     ErrorCategory = "client_cancelled"
	CategoryQueueTimeout        ErrorCategory = "queue_timeout"
	CategoryInvalidInput        ErrorCategory = "invalid_input"
	CategoryUnsupported         ErrorCategory = "unsupported_feature"
	CategoryUpstreamOther       ErrorCategory = "upstream_error"
)

// RetryOutcome records the sanitized final disposition of a bounded retry loop.
type RetryOutcome string

const (
	RetryOutcomeNone               RetryOutcome = "none"
	RetryOutcomeRecovered          RetryOutcome = "recovered"
	RetryOutcomeExhausted          RetryOutcome = "exhausted"
	RetryOutcomeNonRetryable       RetryOutcome = "non_retryable"
	RetryOutcomeAbortedAfterOutput RetryOutcome = "aborted_after_output"
	RetryOutcomeBudgetExceeded     RetryOutcome = "budget_exceeded"
	RetryOutcomeCancelled          RetryOutcome = "cancelled"
)

// RetryTelemetry is attached to GenerateResult, diagnostics, and request
// history so operators can distinguish single-attempt successes from bounded
// internal recoveries without ever exposing raw upstream text or credentials.
type RetryTelemetry struct {
	RawErrorCategory string `json:"raw_error_category,omitempty"`
	Retried          bool   `json:"retried"`
	Attempts         int    `json:"attempts"`
	RecoveryOutcome  string `json:"recovery_outcome,omitempty"`
	FinalErrorCode   string `json:"final_error_code,omitempty"`
}

// RetryPolicy centralizes all retry counts, backoffs, and total retry budget
// in one place so transport, runtime, scheduler, and probes never multiply retries.
type RetryPolicy struct {
	// MaxTransientNetworkRetries caps pre-output retries for transient network,
	// stream-before-output, and 5xx errors (default 2).
	MaxTransientNetworkRetries int
	// MaxTransientPermissionRetries caps pre-output retries for verified transient
	// 403/RPC-7 rejections (default 1, matching upstream AI Studio behavior).
	MaxTransientPermissionRetries int
	// Backoffs defines the delay before retry #1, #2, ...
	Backoffs []time.Duration
	// MaxTotalBudget bounds cumulative time spent across retry attempts and
	// backoff sleeps so retries cannot stall the single-slot scheduler.
	MaxTotalBudget time.Duration
}

// DefaultRetryPolicy returns the canonical v0.5.4 bounded retry configuration.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxTransientNetworkRetries:    2,
		MaxTransientPermissionRetries: 1,
		Backoffs: []time.Duration{
			500 * time.Millisecond,
			1200 * time.Millisecond,
		},
		MaxTotalBudget: 6 * time.Second,
	}
}

// ClassifyError maps a core error into a strict ErrorCategory and reports
// whether it is eligible for bounded pre-output retry under policy.
func ClassifyError(err error) (ErrorCategory, bool) {
	if err == nil {
		return CategoryNone, false
	}
	switch {
	case errors.Is(err, context.Canceled):
		return CategoryClientCancelled, false
	case errors.Is(err, context.DeadlineExceeded):
		return CategoryTransientNetwork, false
	case errors.Is(err, ErrAccountExpired):
		return CategoryGoogleAuthExpired, false
	case errors.Is(err, ErrAccountRestricted):
		return CategoryAccountRestricted, false
	case errors.Is(err, ErrTransientPermissionDenied):
		return CategoryTransientPermission, true
	case errors.Is(err, ErrModelPermissionDenied):
		return CategoryModelPermission, false
	case errors.Is(err, ErrQuota):
		return CategoryRateLimited, false
	case errors.Is(err, ErrContentBlocked):
		return CategoryContentPolicy, false
	case errors.Is(err, ErrProxyConfig), errors.Is(err, ErrProxyConnect):
		return CategoryProxyError, false
	case errors.Is(err, ErrInvalidInput), errors.Is(err, ErrContextOverflow), errors.Is(err, ErrModelNotFound):
		return CategoryInvalidInput, false
	case errors.Is(err, ErrUnsupportedFeature), errors.Is(err, ErrStructuredOutputUnsupported):
		return CategoryUnsupported, false
	case errors.Is(err, ErrNetwork), errors.Is(err, ErrStreamInterrupted), errors.Is(err, ErrTransientServer):
		return CategoryTransientNetwork, true
	case errors.Is(err, ErrUpstreamRuntime):
		return CategoryUpstreamRuntime, true
	default:
		return CategoryUpstreamOther, false
	}
}

func (p RetryPolicy) maxRetriesFor(cat ErrorCategory) int {
	switch cat {
	case CategoryTransientPermission:
		if p.MaxTransientPermissionRetries < 0 {
			return 0
		}
		return p.MaxTransientPermissionRetries
	case CategoryTransientNetwork:
		if p.MaxTransientNetworkRetries < 0 {
			return 0
		}
		return p.MaxTransientNetworkRetries
	case CategoryUpstreamRuntime:
		if p.MaxTransientNetworkRetries > 0 {
			return 1
		}
		return 0
	default:
		return 0
	}
}

func (p RetryPolicy) backoffFor(retryIndex int) time.Duration {
	if len(p.Backoffs) == 0 {
		return 0
	}
	if retryIndex < 0 {
		return p.Backoffs[0]
	}
	if retryIndex >= len(p.Backoffs) {
		return p.Backoffs[len(p.Backoffs)-1]
	}
	return p.Backoffs[retryIndex]
}

// ExecuteWithBoundedRetry runs attempt under a single, unified, cancellable
// retry budget for the same account. It guarantees:
//   - Never retries after ANY visible content/reasoning/tool-call output has been emitted.
//   - Never retries definitive auth expiry, account restrictions, explicit model
//     permission denials, content policy blocks, rate limits, invalid inputs, or
//     client cancellations.
//   - Never switches accounts.
//   - Respects MaxTotalBudget and ctx cancellation immediately.
func ExecuteWithBoundedRetry(
	ctx context.Context,
	policy RetryPolicy,
	onBeforeRetry func(cat ErrorCategory, attempt int),
	emit func(StreamChunk) error,
	attempt func(func(StreamChunk) error) (GenerateResult, error),
) (GenerateResult, RetryTelemetry, error) {
	start := time.Now()
	telemetry := RetryTelemetry{
		RecoveryOutcome: string(RetryOutcomeNone),
	}
	var (
		res       GenerateResult
		err       error
		firstCat  ErrorCategory
		retryUsed int
	)

	for {
		telemetry.Attempts++
		emitted := false
		wrappedEmit := func(chunk StreamChunk) error {
			if chunk.Text != "" || chunk.Reasoning != "" || chunk.ToolCall != nil {
				emitted = true
			}
			if emit == nil {
				return nil
			}
			return emit(chunk)
		}

		res, err = attempt(wrappedEmit)
		if err == nil {
			if telemetry.Retried {
				telemetry.RecoveryOutcome = string(RetryOutcomeRecovered)
			} else {
				telemetry.RecoveryOutcome = string(RetryOutcomeNone)
			}
			tCopy := telemetry
			res.Retry = &tCopy
			return res, telemetry, nil
		}

		cat, retryable := ClassifyError(err)
		if firstCat == "" {
			firstCat = cat
			telemetry.RawErrorCategory = string(cat)
		}
		if ctx.Err() != nil {
			telemetry.RecoveryOutcome = string(RetryOutcomeCancelled)
			tCopy := telemetry
			res.Retry = &tCopy
			return res, telemetry, ctx.Err()
		}
		if emitted {
			telemetry.RecoveryOutcome = string(RetryOutcomeAbortedAfterOutput)
			tCopy := telemetry
			res.Retry = &tCopy
			return res, telemetry, err
		}
		if !retryable {
			if telemetry.Retried {
				telemetry.RecoveryOutcome = string(RetryOutcomeExhausted)
			} else {
				telemetry.RecoveryOutcome = string(RetryOutcomeNonRetryable)
			}
			tCopy := telemetry
			res.Retry = &tCopy
			return res, telemetry, err
		}

		maxForCat := policy.maxRetriesFor(cat)
		if retryUsed >= maxForCat {
			if telemetry.Retried {
				telemetry.RecoveryOutcome = string(RetryOutcomeExhausted)
			} else {
				telemetry.RecoveryOutcome = string(RetryOutcomeNonRetryable)
			}
			tCopy := telemetry
			res.Retry = &tCopy
			return res, telemetry, err
		}

		delay := policy.backoffFor(retryUsed)
		if policy.MaxTotalBudget > 0 {
			remaining := policy.MaxTotalBudget - time.Since(start)
			if remaining <= 0 || delay >= remaining {
				telemetry.RecoveryOutcome = string(RetryOutcomeBudgetExceeded)
				tCopy := telemetry
				res.Retry = &tCopy
				return res, telemetry, err
			}
		}

		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				telemetry.RecoveryOutcome = string(RetryOutcomeCancelled)
				tCopy := telemetry
				res.Retry = &tCopy
				return GenerateResult{Retry: &tCopy}, telemetry, ctx.Err()
			case <-timer.C:
			}
		} else if ctx.Err() != nil {
			telemetry.RecoveryOutcome = string(RetryOutcomeCancelled)
			tCopy := telemetry
			res.Retry = &tCopy
			return GenerateResult{Retry: &tCopy}, telemetry, ctx.Err()
		}

		retryUsed++
		telemetry.Retried = true
		if onBeforeRetry != nil {
			onBeforeRetry(cat, telemetry.Attempts)
		}
	}
}
