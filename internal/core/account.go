package core

import (
	"context"
	"errors"
	"time"
)

const MaxAccountBytes = 256 << 10
const AccountModel = "ais-account-mock"

type AccountState string

const (
	AccountEmpty        AccountState = "empty"
	AccountInvalid      AccountState = "invalid"
	AccountUnsupported  AccountState = "unsupported"
	AccountStored       AccountState = "stored_offline"
	AccountUnverified   AccountState = "unverified"
	AccountVerifying    AccountState = "verifying"
	AccountOnlineReady  AccountState = "online_ready"
	AccountMockReady    AccountState = "mock_ready"
	AccountExpired      AccountState = "expired"
	AccountRestricted   AccountState = "restricted"
	AccountRateLimited  AccountState = "rate_limited"
	AccountNetworkError AccountState = "network_error"
	AccountRuntimeError AccountState = "runtime_error"
	AccountStopped      AccountState = "stopped"
)

var (
	ErrAccountExpired    = errors.New("account authentication expired")
	ErrAccountRestricted = errors.New("account restricted by provider")
)

type RuntimeConfig struct {
	CacheDir    string
	Proxy       string
	ProxyConfig ProxyConfig
}

type ModelCapabilities struct {
	Tools            bool `json:"tools"`
	StructuredOutput bool `json:"structured_output"`
	Thinking         bool `json:"thinking"`
}

type ModelInfo struct {
	ID            string            `json:"id"`
	DisplayName   string            `json:"display_name,omitempty"`
	OwnedBy       string            `json:"owned_by"`
	SupportsTools bool              `json:"supports_tools"`
	Capabilities  ModelCapabilities `json:"capabilities"`
}

// AccountRuntime owns a provider session and its model catalogue. The
// platform owns encrypted persistence. HTTP clients only see model IDs and fixed errors.
type AccountRuntime interface {
	Online() bool
	DeviceBound() bool
	Models() []ModelInfo
	Generate(context.Context, string, []Message, GenerateOptions, func(StreamChunk) error) (GenerateResult, error)
	Refresh(context.Context) (AccountState, error)
	Close()
}

// SessionCacheClearer is optionally implemented by an AccountRuntime to wipe
// per-account thought signatures, modelTurnHistory, and turn tokens on demand.
type SessionCacheClearer interface {
	ClearSessionCache()
}

var transientPermissionBackoffs = []time.Duration{
	500 * time.Millisecond,
	1000 * time.Millisecond,
	1600 * time.Millisecond,
}

// retryTransientPermissionDenied retries a single-account generation when upstream
// Google AI Studio returns a transient HTTP 403 / RPC code 7 (ErrModelPermissionDenied)
// BEFORE any stream output has been emitted. It never switches accounts, never retries
// after partial output, and honors ctx cancellation immediately.
func retryTransientPermissionDenied(
	ctx context.Context,
	backoffs []time.Duration,
	emit func(StreamChunk) error,
	attempt func(func(StreamChunk) error) (GenerateResult, error),
) (GenerateResult, error) {
	var (
		res GenerateResult
		err error
	)
	for i := 0; i <= len(backoffs); i++ {
		emitted := false
		wrappedEmit := func(chunk StreamChunk) error {
			emitted = true
			if emit == nil {
				return nil
			}
			return emit(chunk)
		}
		res, err = attempt(wrappedEmit)
		if err == nil || emitted || !errors.Is(err, ErrModelPermissionDenied) || i == len(backoffs) {
			return res, err
		}
		delay := backoffs[i]
		if delay <= 0 {
			if ctx.Err() != nil {
				return GenerateResult{}, ctx.Err()
			}
			continue
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return GenerateResult{}, ctx.Err()
		case <-timer.C:
		}
	}
	return res, err
}
