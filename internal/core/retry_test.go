package core

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestClassifyErrorAllCategories(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		wantCat   ErrorCategory
		retryable bool
	}{
		{"nil", nil, CategoryNone, false},
		{"canceled", context.Canceled, CategoryClientCancelled, false},
		{"deadline", context.DeadlineExceeded, CategoryTransientNetwork, false},
		{"auth_expired", ErrAccountExpired, CategoryGoogleAuthExpired, false},
		{"restricted", ErrAccountRestricted, CategoryAccountRestricted, false},
		{"definitive_model_perm", ErrModelPermissionDenied, CategoryModelPermission, false},
		{"transient_403", ErrTransientPermissionDenied, CategoryTransientPermission, true},
		{"quota", ErrQuota, CategoryRateLimited, false},
		{"content_policy", ErrContentBlocked, CategoryContentPolicy, false},
		{"proxy_cfg", ErrProxyConfig, CategoryProxyError, false},
		{"proxy_conn", ErrProxyConnect, CategoryProxyError, false},
		{"invalid_input", ErrInvalidInput, CategoryInvalidInput, false},
		{"context_overflow", ErrContextOverflow, CategoryInvalidInput, false},
		{"model_not_found", ErrModelNotFound, CategoryInvalidInput, false},
		{"unsupported", ErrUnsupportedFeature, CategoryUnsupported, false},
		{"structured_unsupported", ErrStructuredOutputUnsupported, CategoryUnsupported, false},
		{"network", ErrNetwork, CategoryTransientNetwork, true},
		{"stream_interrupted", ErrStreamInterrupted, CategoryTransientNetwork, true},
		{"transient_5xx", ErrTransientServer, CategoryTransientNetwork, true},
		{"waa_runtime", ErrUpstreamRuntime, CategoryUpstreamRuntime, true},
		{"generic_upstream", ErrUpstream, CategoryUpstreamOther, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cat, retryable := ClassifyError(tc.err)
			if cat != tc.wantCat || retryable != tc.retryable {
				t.Fatalf("ClassifyError(%v) = (%q, %v), want (%q, %v)", tc.err, cat, retryable, tc.wantCat, tc.retryable)
			}
		})
	}
}

func TestExecuteWithBoundedRetrySemantics(t *testing.T) {
	policy := RetryPolicy{
		MaxTransientNetworkRetries:    2,
		MaxTransientPermissionRetries: 1,
		Backoffs:                      []time.Duration{5 * time.Millisecond, 10 * time.Millisecond},
		MaxTotalBudget:                2 * time.Second,
	}

	t.Run("non_retryable_errors_never_retry", func(t *testing.T) {
		nonRetryables := []error{
			ErrAccountExpired,
			ErrAccountRestricted,
			ErrModelPermissionDenied,
			ErrQuota,
			ErrContentBlocked,
			ErrInvalidInput,
			ErrProxyConnect,
		}
		for _, targetErr := range nonRetryables {
			calls := 0
			_, tel, err := ExecuteWithBoundedRetry(context.Background(), policy, nil, nil, func(_ func(StreamChunk) error) (GenerateResult, error) {
				calls++
				return GenerateResult{}, targetErr
			})
			if !errors.Is(err, targetErr) {
				t.Fatalf("expected %v, got %v", targetErr, err)
			}
			if calls != 1 || tel.Attempts != 1 || tel.Retried || tel.RecoveryOutcome != string(RetryOutcomeNonRetryable) {
				t.Fatalf("non-retryable %v retried unexpectedly: calls=%d tel=%+v", targetErr, calls, tel)
			}
		}
	})

	t.Run("transient_403_bounded_to_single_retry_and_recovers", func(t *testing.T) {
		calls := 0
		beforeRetries := 0
		res, tel, err := ExecuteWithBoundedRetry(context.Background(), policy, func(cat ErrorCategory, _ int) {
			if cat == CategoryTransientPermission {
				beforeRetries++
			}
		}, nil, func(emit func(StreamChunk) error) (GenerateResult, error) {
			calls++
			if calls == 1 {
				return GenerateResult{}, ErrTransientPermissionDenied
			}
			_ = emit(StreamChunk{Text: "recovered"})
			return GenerateResult{FinishReason: "stop"}, nil
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if calls != 2 || beforeRetries != 1 || !tel.Retried || tel.Attempts != 2 || tel.RecoveryOutcome != string(RetryOutcomeRecovered) || tel.RawErrorCategory != string(CategoryTransientPermission) {
			t.Fatalf("unexpected telemetry: calls=%d before=%d tel=%+v res=%+v", calls, beforeRetries, tel, res)
		}
	})

	t.Run("transient_403_exhausts_after_max_1_retry", func(t *testing.T) {
		calls := 0
		_, tel, err := ExecuteWithBoundedRetry(context.Background(), policy, nil, nil, func(_ func(StreamChunk) error) (GenerateResult, error) {
			calls++
			return GenerateResult{}, ErrTransientPermissionDenied
		})
		if !errors.Is(err, ErrTransientPermissionDenied) {
			t.Fatalf("expected transient permission error, got %v", err)
		}
		if calls != 2 || tel.Attempts != 2 || !tel.Retried || tel.RecoveryOutcome != string(RetryOutcomeExhausted) {
			t.Fatalf("unexpected exhaustion state: calls=%d tel=%+v", calls, tel)
		}
	})

	t.Run("never_retries_after_partial_output", func(t *testing.T) {
		calls := 0
		emittedCount := 0
		_, tel, err := ExecuteWithBoundedRetry(context.Background(), policy, nil, func(_ StreamChunk) error {
			emittedCount++
			return nil
		}, func(emit func(StreamChunk) error) (GenerateResult, error) {
			calls++
			_ = emit(StreamChunk{Text: "partial"})
			return GenerateResult{}, ErrNetwork
		})
		if !errors.Is(err, ErrNetwork) {
			t.Fatalf("expected ErrNetwork, got %v", err)
		}
		if calls != 1 || emittedCount != 1 || tel.Retried || tel.RecoveryOutcome != string(RetryOutcomeAbortedAfterOutput) {
			t.Fatalf("retried after partial output! calls=%d emitted=%d tel=%+v", calls, emittedCount, tel)
		}
	})

	t.Run("respects_total_time_budget", func(t *testing.T) {
		tightPolicy := RetryPolicy{
			MaxTransientNetworkRetries: 5,
			Backoffs:                   []time.Duration{40 * time.Millisecond},
			MaxTotalBudget:             20 * time.Millisecond,
		}
		calls := 0
		_, tel, err := ExecuteWithBoundedRetry(context.Background(), tightPolicy, nil, nil, func(_ func(StreamChunk) error) (GenerateResult, error) {
			calls++
			return GenerateResult{}, ErrNetwork
		})
		if !errors.Is(err, ErrNetwork) {
			t.Fatalf("expected ErrNetwork, got %v", err)
		}
		if calls != 1 || tel.RecoveryOutcome != string(RetryOutcomeBudgetExceeded) {
			t.Fatalf("expected budget_exceeded without retry, got calls=%d tel=%+v", calls, tel)
		}
	})

	t.Run("slow_initial_attempt_does_not_starve_retry_budget", func(t *testing.T) {
		slowInitialPolicy := RetryPolicy{
			MaxTransientPermissionRetries: 1,
			Backoffs:                      []time.Duration{10 * time.Millisecond},
			MaxTotalBudget:                40 * time.Millisecond,
		}
		calls := 0
		res, tel, err := ExecuteWithBoundedRetry(context.Background(), slowInitialPolicy, nil, nil, func(emit func(StreamChunk) error) (GenerateResult, error) {
			calls++
			if calls == 1 {
				// Simulate a slow upstream attempt exceeding MaxTotalBudget before returning transient 403.
				time.Sleep(60 * time.Millisecond)
				return GenerateResult{}, ErrTransientPermissionDenied
			}
			_ = emit(StreamChunk{Text: "ok-after-slow-first"})
			return GenerateResult{FinishReason: "stop"}, nil
		})
		if err != nil {
			t.Fatalf("expected retry recovery after slow initial attempt, got err=%v tel=%+v", err, tel)
		}
		if calls != 2 || !tel.Retried || tel.Attempts != 2 || tel.RecoveryOutcome != string(RetryOutcomeRecovered) || res.FinishReason != "stop" {
			t.Fatalf("unexpected telemetry after slow initial attempt: calls=%d tel=%+v res=%+v", calls, tel, res)
		}
	})

	t.Run("respects_context_cancellation_immediately", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		slowPolicy := RetryPolicy{
			MaxTransientNetworkRetries: 2,
			Backoffs:                   []time.Duration{5 * time.Second},
			MaxTotalBudget:             10 * time.Second,
		}
		go func() {
			time.Sleep(25 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		_, tel, err := ExecuteWithBoundedRetry(ctx, slowPolicy, nil, nil, func(_ func(StreamChunk) error) (GenerateResult, error) {
			return GenerateResult{}, ErrNetwork
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if time.Since(start) > time.Second || tel.RecoveryOutcome != string(RetryOutcomeCancelled) {
			t.Fatalf("cancellation took too long or wrong outcome: elapsed=%v tel=%+v", time.Since(start), tel)
		}
	})
}
