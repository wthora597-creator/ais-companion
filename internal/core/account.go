package core

import (
	"context"
	"errors"
)

const MaxAccountBytes = 256 << 10
const AccountModel = "ais-account-mock"

type AccountState string

const (
	AccountEmpty        AccountState = "empty"
	AccountInvalid      AccountState = "invalid"
	AccountUnsupported  AccountState = "unsupported"
	AccountStored       AccountState = "stored_offline"
	AccountVerifying    AccountState = "verifying"
	AccountOnlineReady  AccountState = "online_ready"
	AccountMockReady    AccountState = "mock_ready"
	AccountExpired      AccountState = "expired"
	AccountRestricted   AccountState = "restricted"
	AccountNetworkError AccountState = "network_error"
)

var (
	ErrAccountExpired    = errors.New("account authentication expired")
	ErrAccountRestricted = errors.New("account restricted by provider")
)

type RuntimeConfig struct {
	CacheDir string
	Proxy    string
}

type ModelInfo struct {
	ID            string
	OwnedBy       string
	SupportsTools bool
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
