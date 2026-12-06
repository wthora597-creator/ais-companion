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
	Locale      string
	Timezone    string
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

// IdleConnectionCloser is optionally implemented by an AccountRuntime to drop
// stale keep-alive HTTP/TLS connections after sleep, Doze, or network switches.
type IdleConnectionCloser interface {
	CloseIdleConnections()
}

// RuntimeHealthReporter is optionally implemented by an AccountRuntime to
// report whether its local worker/SpiderMonkey runtime is healthy without
// sending any upstream generation request.
type RuntimeHealthReporter interface {
	RuntimeHealthy() (bool, string)
}

// EnvironmentSnapshot records the sanitized locale/timezone currently applied
// to the active online SpiderMonkey WAA runtime (strictly free of exit IPs,
// hostnames, or credentials).
type EnvironmentSnapshot struct {
	Locale         string `json:"locale,omitempty"`
	Timezone       string `json:"timezone,omitempty"`
	TimezoneSource string `json:"timezone_source,omitempty"`
	LocaleSource   string `json:"locale_source,omitempty"`
}

// RuntimeEnvironmentReporter is optionally implemented by an AccountRuntime to
// expose its active sanitized locale/timezone and resolution sources.
type RuntimeEnvironmentReporter interface {
	RuntimeEnvironment() EnvironmentSnapshot
}

var transientPermissionBackoffs = []time.Duration{
	500 * time.Millisecond,
}

// retryTransientPermissionDenied keeps backward compatibility for existing tests
// by delegating to the unified bounded retry engine.
func retryTransientPermissionDenied(
	ctx context.Context,
	backoffs []time.Duration,
	emit func(StreamChunk) error,
	attempt func(func(StreamChunk) error) (GenerateResult, error),
) (GenerateResult, error) {
	policy := RetryPolicy{
		MaxTransientPermissionRetries: len(backoffs),
		MaxTransientNetworkRetries:    0,
		Backoffs:                      backoffs,
	}
	var lastOrigErr error
	res, _, err := ExecuteWithBoundedRetry(ctx, policy, nil, emit, func(wrapped func(StreamChunk) error) (GenerateResult, error) {
		r, aerr := attempt(wrapped)
		lastOrigErr = aerr
		if errors.Is(aerr, ErrModelPermissionDenied) {
			return r, ErrTransientPermissionDenied
		}
		return r, aerr
	})
	if errors.Is(err, ErrTransientPermissionDenied) && lastOrigErr != nil {
		return res, lastOrigErr
	}
	return res, err
}
