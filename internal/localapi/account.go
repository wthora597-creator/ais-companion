package localapi

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

var (
	ErrAccountBusy = errors.New("active account has running or queued requests")
)

const defaultLegacyAccountID = "acct_default"

// AccountSnapshot represents the safe, credential-free runtime status of the
// currently active account.
type AccountSnapshot struct {
	AccountID       string            `json:"account_id,omitempty"`
	DisplayName     string            `json:"display_name,omitempty"`
	State           core.AccountState `json:"state"`
	ModelCount      int               `json:"model_count"`
	Online          bool              `json:"online"`
	DeviceBound     bool              `json:"device_bound"`
	SessionRiskHint string            `json:"session_risk_hint,omitempty"`
	LastVerifiedMs  int64             `json:"last_verified_ms,omitempty"`
	LastUsedMs      int64             `json:"last_used_ms,omitempty"`
	LastError       string            `json:"last_error,omitempty"`
}

// AccountVerifyResult is returned when verifying an arbitrary (active or
// non-active) account without disturbing the active runtime.
type AccountVerifyResult struct {
	AccountID       string            `json:"account_id"`
	State           core.AccountState `json:"state"`
	DeviceBound     bool              `json:"device_bound"`
	SessionRiskHint string            `json:"session_risk_hint,omitempty"`
	ModelCount      int               `json:"model_count"`
	Models          []core.ModelInfo  `json:"models,omitempty"`
	VerifiedAtMs    int64             `json:"verified_at_ms"`
	LastError       string            `json:"last_error,omitempty"`
}

type managedAccount struct {
	update         sync.Mutex
	mu             sync.Mutex
	accountID      string
	displayName    string
	state          core.AccountState
	deviceBound    bool
	lastVerifiedMs int64
	lastUsedMs     int64
	lastError      string
	bound          *accountBinding
	verifyGen      uint64
	verifyCancel   context.CancelFunc
	verifyDone     chan struct{}
	retryInput     []byte
	onChange       func(AccountSnapshot)
}

type accountBinding struct {
	accountID string
	ctx       context.Context
	cancel    context.CancelFunc
	requests  sync.WaitGroup
	mu        sync.RWMutex
	models    []core.ModelInfo
	runtime   core.AccountRuntime
	closeOnce sync.Once
}

func (b *accountBinding) close() { b.closeOnce.Do(b.runtime.Close) }

func (b *accountBinding) snapshotModels() []core.ModelInfo {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return append([]core.ModelInfo(nil), b.models...)
}

func (b *accountBinding) setModels(models []core.ModelInfo) {
	b.mu.Lock()
	b.models = append([]core.ModelInfo(nil), models...)
	b.mu.Unlock()
}

func (b *accountBinding) hasModel(id string) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, m := range b.models {
		if m.ID == id {
			return true
		}
	}
	return false
}

func sessionRiskHint(deviceBound bool) string {
	if deviceBound {
		return "device_bound_session_may_expire"
	}
	return ""
}

// ActiveAccountBusy reports whether the active account currently has running
// or queued requests.
func (s *Service) ActiveAccountBusy() bool {
	if s.scheduler == nil {
		return false
	}
	s.account.mu.Lock()
	acctID := s.account.accountID
	s.account.mu.Unlock()
	if acctID == "" {
		return false
	}
	return s.scheduler.BusyForAccount(acctID)
}

// SetAccount is the v0.5.2-compatible owner entry point for loading the active
// account. It delegates to SetActiveAccount with forceCancel=true.
func (s *Service) SetAccount(data []byte) core.AccountState {
	snap, _ := s.SetActiveAccount(defaultLegacyAccountID, "", data, true)
	return snap.State
}

// SetActiveAccount activates accountID with credential bytes under an explicit
// transaction boundary. If the current active account has running or queued
// requests and forceCancel is false, it returns ErrAccountBusy without
// disturbing the running request. If forceCancel is true, queued requests for
// the previous account are rejected and the previous runtime is drained and
// closed before the new account starts.
func (s *Service) SetActiveAccount(accountID, displayName string, data []byte, forceCancel bool) (AccountSnapshot, error) {
	if accountID == "" {
		accountID = defaultLegacyAccountID
	}
	state, runtime := core.PrepareAccount(data)
	if state == core.AccountInvalid || state == core.AccountUnsupported {
		return AccountSnapshot{AccountID: accountID, DisplayName: displayName, State: state}, nil
	}

	a := &s.account
	a.update.Lock()
	defer a.update.Unlock()

	if !forceCancel && s.hasActiveAccountTrafficLocked() {
		if runtime != nil {
			runtime.Close()
		}
		return s.AccountInfo(), ErrAccountBusy
	}

	return s.applyActiveAccountLocked(accountID, displayName, data, state, runtime), nil
}

func (s *Service) applyActiveAccountLocked(accountID, displayName string, data []byte, state core.AccountState, runtime core.AccountRuntime) AccountSnapshot {
	// Cancel queued requests belonging to the previous account so they never
	// execute under the new identity.
	if s.scheduler != nil {
		s.scheduler.CancelQueuedForAccount("*", ErrAccountSwitched)
	}

	if state == core.AccountVerifying {
		return s.startOnlineVerificationLocked(accountID, displayName, data)
	}
	s.replaceAccountLocked(accountID, displayName, state, runtime, "")
	return s.AccountInfo()
}

// SwitchAccount clears or replaces the active account cleanly. When data is
// empty, the active account is deactivated cleanly (e.g. deleted).
func (s *Service) SwitchAccount(accountID, displayName string, data []byte, forceCancel bool) (AccountSnapshot, error) {
	if len(data) == 0 {
		err := s.ClearActiveAccount(forceCancel)
		return s.AccountInfo(), err
	}
	return s.SetActiveAccount(accountID, displayName, data, forceCancel)
}

// ClearAccount clears the active account (force-cancelling active/queued
// requests for backward compatibility).
func (s *Service) ClearAccount() core.AccountState {
	_ = s.ClearActiveAccount(true)
	return s.AccountStatus()
}

// ClearActiveAccount stops the active account runtime, wipes all isolated
// session state (thought signatures, turn history, cookies), and cleans up
// queued requests belonging to that account.
func (s *Service) ClearActiveAccount(forceCancel bool) error {
	a := &s.account
	a.update.Lock()
	defer a.update.Unlock()
	if !forceCancel && s.hasActiveAccountTrafficLocked() {
		return ErrAccountBusy
	}
	if s.scheduler != nil {
		s.scheduler.CancelQueuedForAccount("*", ErrAccountSwitched)
	}
	a.mu.Lock()
	prevID := a.accountID
	a.mu.Unlock()
	s.stopAccountLocked()
	if prevID != "" && s.models != nil {
		s.models.ClearAccount(prevID)
	}
	s.notifyAccountChange()
	return nil
}

// ClearAccountCache wipes per-account thought signatures, modelTurnHistory,
// turnToken, and resets transient model failure states for accountID.
func (s *Service) ClearAccountCache(accountID string) bool {
	a := &s.account
	a.mu.Lock()
	bound := a.bound
	activeID := a.accountID
	a.mu.Unlock()

	cleared := false
	if bound != nil && (accountID == "" || activeID == accountID) {
		if clearer, ok := bound.runtime.(core.SessionCacheClearer); ok {
			clearer.ClearSessionCache()
		}
		cleared = true
	}
	targetID := accountID
	if targetID == "" {
		targetID = activeID
	}
	if targetID != "" && s.models != nil {
		s.models.ResetStates(targetID, false, time.Now())
		cleared = true
	}
	return cleared
}

// VerifyAccount verifies credentials for a specific account (even a non-active
// account) without disturbing the currently running active account. If the
// account is non-active, an ephemeral runtime is created, verified, and closed
// immediately so inactive accounts consume zero persistent memory/CPU.
func (s *Service) VerifyAccount(ctx context.Context, accountID string, data []byte) AccountVerifyResult {
	now := time.Now()
	state, deviceBound := core.CheckAccountDetail(data)
	res := AccountVerifyResult{
		AccountID:       accountID,
		State:           state,
		DeviceBound:     deviceBound,
		SessionRiskHint: sessionRiskHint(deviceBound),
		VerifiedAtMs:    now.UnixMilli(),
	}
	switch state {
	case core.AccountMockReady:
		_, rt := core.PrepareAccount(data)
		if rt != nil {
			models := rt.Models()
			res.Models = models
			res.ModelCount = len(models)
			rt.Close()
		}
		return res
	case core.AccountStored:
		verifyCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		rtCfg := s.currentRuntimeConfig()
		nextState, rt := core.ConnectOnlineAccount(verifyCtx, data, rtCfg)
		res.State = nextState
		res.VerifiedAtMs = time.Now().UnixMilli()
		if rt != nil {
			res.DeviceBound = res.DeviceBound || rt.DeviceBound()
			res.SessionRiskHint = sessionRiskHint(res.DeviceBound)
			models := rt.Models()
			res.Models = models
			res.ModelCount = len(models)
			rt.Close()
		}
		if nextState != core.AccountOnlineReady {
			res.LastError = accountStateToErrorCode(nextState)
		}
		return res
	default:
		res.LastError = accountStateToErrorCode(state)
		return res
	}
}

// RefreshAccount refreshes the live model catalog for the active online account,
// or retries online verification after a transient error. Duplicate concurrent
// refreshes while already verifying are ignored (preventing duplicate tasks).
func (s *Service) RefreshAccount() core.AccountState {
	a := &s.account
	a.update.Lock()
	defer a.update.Unlock()
	if s.lifetime.Err() != nil {
		return core.AccountEmpty
	}
	a.mu.Lock()
	state := a.state
	bound := a.bound
	acctID := a.accountID
	displayName := a.displayName
	if state == core.AccountVerifying {
		a.mu.Unlock()
		return core.AccountVerifying
	}
	var retryCopy []byte
	if (state == core.AccountNetworkError || state == core.AccountRateLimited || state == core.AccountRuntimeError) &&
		len(a.retryInput) > 0 {
		retryCopy = append([]byte(nil), a.retryInput...)
	}
	a.mu.Unlock()

	if len(retryCopy) > 0 {
		defer clear(retryCopy)
		return s.startOnlineVerificationLocked(acctID, displayName, retryCopy).State
	}
	if bound != nil && bound.runtime.Online() && bound.ctx.Err() == nil &&
		(state == core.AccountOnlineReady || state == core.AccountRateLimited || state == core.AccountNetworkError) {
		return s.startOnlineRefreshLocked(bound)
	}
	return s.AccountStatus()
}

func (s *Service) clearStaleAccountError(accountID string) {
	a := &s.account
	a.mu.Lock()
	if a.accountID == "" || (accountID != "" && a.accountID != accountID) ||
		a.state != core.AccountOnlineReady || a.lastError == "" {
		a.mu.Unlock()
		return
	}
	a.lastError = ""
	a.mu.Unlock()
	s.notifyAccountChange()
}

func (s *Service) hasActiveAccountTrafficLocked() bool {
	if s.scheduler == nil {
		return false
	}
	s.account.mu.Lock()
	acctID := s.account.accountID
	bound := s.account.bound
	s.account.mu.Unlock()
	if bound == nil || acctID == "" {
		return false
	}
	return s.scheduler.BusyForAccount(acctID)
}

func (s *Service) startOnlineVerificationLocked(accountID, displayName string, data []byte) AccountSnapshot {
	a := &s.account
	s.stopAccountLocked()
	if s.lifetime.Err() != nil {
		return s.AccountInfo()
	}
	payload := append([]byte(nil), data...)
	deviceBound := core.IsDeviceBoundAccount(payload)
	ctx, cancel := context.WithCancel(s.lifetime)
	done := make(chan struct{})
	rtCfg := s.currentRuntimeConfig()

	a.mu.Lock()
	a.verifyGen++
	gen := a.verifyGen
	a.accountID = accountID
	a.displayName = displayName
	a.verifyCancel = cancel
	a.verifyDone = done
	a.state = core.AccountVerifying
	a.deviceBound = deviceBound
	a.lastError = ""
	clear(a.retryInput)
	a.retryInput = nil
	a.mu.Unlock()
	s.notifyAccountChange()
	started := s.AccountInfo()

	go func() {
		defer close(done)
		defer cancel()
		nextState, nextRuntime := core.ConnectOnlineAccount(ctx, payload, rtCfg)
		now := time.Now()
		a.mu.Lock()
		superseded := a.verifyGen != gen || s.lifetime.Err() != nil
		if superseded {
			a.mu.Unlock()
			clear(payload)
			if nextRuntime != nil {
				nextRuntime.Close()
			}
			return
		}
		var syncedModels []core.ModelInfo
		if nextState == core.AccountOnlineReady && nextRuntime != nil {
			clear(payload)
			clear(a.retryInput)
			a.retryInput = nil
			bctx, bcancel := context.WithCancel(s.lifetime)
			syncedModels = nextRuntime.Models()
			a.bound = &accountBinding{
				accountID: accountID,
				ctx:       bctx,
				cancel:    bcancel,
				runtime:   nextRuntime,
				models:    syncedModels,
			}
			a.state = core.AccountOnlineReady
			a.deviceBound = a.deviceBound || nextRuntime.DeviceBound()
			a.lastVerifiedMs = now.UnixMilli()
			a.lastError = ""
		} else {
			if nextRuntime != nil {
				nextRuntime.Close()
			}
			if nextState == "" {
				nextState = core.AccountNetworkError
			}
			if nextState == core.AccountNetworkError || nextState == core.AccountRateLimited || nextState == core.AccountRuntimeError {
				clear(a.retryInput)
				a.retryInput = payload
			} else {
				clear(payload)
				clear(a.retryInput)
				a.retryInput = nil
			}
			a.state = nextState
			a.lastError = accountStateToErrorCode(nextState)
		}
		a.mu.Unlock()
		if len(syncedModels) > 0 && s.models != nil {
			s.models.SyncCatalog(accountID, syncedModels, now)
		}
		s.notifyAccountChange()
	}()
	return started
}

func (s *Service) startOnlineRefreshLocked(bound *accountBinding) core.AccountState {
	a := &s.account
	a.mu.Lock()
	if a.verifyCancel != nil {
		a.verifyCancel()
	}
	prevDone := a.verifyDone
	a.mu.Unlock()
	if prevDone != nil {
		<-prevDone
	}
	ctx, cancel := context.WithCancel(bound.ctx)
	done := make(chan struct{})
	a.mu.Lock()
	if a.bound != bound || s.lifetime.Err() != nil {
		a.mu.Unlock()
		cancel()
		return s.AccountStatus()
	}
	a.verifyGen++
	gen := a.verifyGen
	a.verifyCancel = cancel
	a.verifyDone = done
	a.state = core.AccountVerifying
	bound.requests.Add(1)
	a.mu.Unlock()
	s.notifyAccountChange()

	go func() {
		defer close(done)
		defer cancel()
		defer bound.requests.Done()
		nextState, err := bound.runtime.Refresh(ctx)
		now := time.Now()
		var closeRemoved *accountBinding
		var refreshedModels []core.ModelInfo
		a.mu.Lock()
		if a.verifyGen == gen && a.bound == bound && s.lifetime.Err() == nil {
			switch {
			case err == nil && nextState == core.AccountOnlineReady:
				refreshedModels = bound.runtime.Models()
				bound.setModels(refreshedModels)
				a.state = core.AccountOnlineReady
				a.lastVerifiedMs = now.UnixMilli()
				a.lastError = ""
			case nextState == core.AccountExpired || nextState == core.AccountRestricted:
				a.state = nextState
				a.lastError = accountStateToErrorCode(nextState)
				a.bound = nil
				bound.cancel()
				closeRemoved = bound
			default:
				// Preserve the existing online session if a refresh hits a transient error.
				if len(bound.snapshotModels()) > 0 {
					a.state = core.AccountOnlineReady
				} else {
					a.state = core.AccountNetworkError
				}
				a.lastError = accountStateToErrorCode(nextState)
				if a.lastError == "" {
					a.lastError = "network_error"
				}
			}
		}
		a.mu.Unlock()
		if len(refreshedModels) > 0 && s.models != nil {
			s.models.SyncCatalog(bound.accountID, refreshedModels, now)
		}
		if closeRemoved != nil {
			go func(b *accountBinding) {
				b.requests.Wait()
				b.close()
			}(closeRemoved)
		}
		s.notifyAccountChange()
	}()
	return core.AccountVerifying
}

func (s *Service) stopAccountLocked() {
	a := &s.account
	a.mu.Lock()
	a.verifyGen++
	verifyCancel := a.verifyCancel
	verifyDone := a.verifyDone
	a.verifyCancel = nil
	a.verifyDone = nil
	previous := a.bound
	a.bound = nil
	a.accountID = ""
	a.displayName = ""
	a.state = core.AccountEmpty
	a.deviceBound = false
	a.lastError = ""
	clear(a.retryInput)
	a.retryInput = nil
	if verifyCancel != nil {
		verifyCancel()
	}
	if previous != nil {
		previous.cancel()
	}
	a.mu.Unlock()
	if verifyDone != nil {
		<-verifyDone
	}
	if previous != nil {
		previous.requests.Wait()
		previous.close()
	}
}

func (s *Service) replaceAccount(state core.AccountState, runtime core.AccountRuntime) core.AccountState {
	a := &s.account
	a.update.Lock()
	defer a.update.Unlock()
	return s.replaceAccountLocked(defaultLegacyAccountID, "", state, runtime, "")
}

func (s *Service) replaceAccountLocked(
	accountID, displayName string,
	state core.AccountState,
	runtime core.AccountRuntime,
	errCode string,
) core.AccountState {
	s.stopAccountLocked()
	if s.lifetime.Err() != nil {
		if runtime != nil {
			runtime.Close()
		}
		return core.AccountEmpty
	}
	now := time.Now()
	var models []core.ModelInfo
	a := &s.account
	a.mu.Lock()
	a.accountID = accountID
	a.displayName = displayName
	if runtime != nil {
		ctx, cancel := context.WithCancel(s.lifetime)
		models = runtime.Models()
		a.bound = &accountBinding{
			accountID: accountID,
			ctx:       ctx,
			cancel:    cancel,
			runtime:   runtime,
			models:    models,
		}
		a.deviceBound = runtime.DeviceBound()
		a.lastVerifiedMs = now.UnixMilli()
	}
	a.state = state
	a.lastError = errCode
	a.mu.Unlock()
	if len(models) > 0 && s.models != nil {
		s.models.SyncCatalog(accountID, models, now)
	}
	s.notifyAccountChange()
	return state
}

var errProxyCredentialsRequired = errors.New("account credentials required for proxy change")

// updateProxyForAccount commits proxy settings only after the active account can
// accept the change, then rebuilds its runtime with that configuration.
func (s *Service) updateProxyForAccount(cfg core.ProxyConfig, credentials []byte, forceCancel bool) (core.RedactedProxyConfig, AccountSnapshot, error) {
	a := &s.account
	a.update.Lock()
	defer a.update.Unlock()

	a.mu.Lock()
	acctID := a.accountID
	displayName := a.displayName
	bound := a.bound
	verifying := a.state == core.AccountVerifying
	a.mu.Unlock()
	if acctID == "" || (bound != nil && !bound.runtime.Online()) {
		redacted, err := s.UpdateProxyConfig(cfg)
		return redacted, s.AccountInfo(), err
	}
	if !forceCancel && s.hasActiveAccountTrafficLocked() {
		return core.RedactedProxyConfig{}, s.AccountInfo(), ErrAccountBusy
	}

	if len(credentials) == 0 {
		if bound == nil && !verifying {
			redacted, err := s.UpdateProxyConfig(cfg)
			return redacted, s.AccountInfo(), err
		}
		return core.RedactedProxyConfig{}, s.AccountInfo(), errProxyCredentialsRequired
	}
	state, runtime := core.PrepareAccount(credentials)
	if state == core.AccountInvalid || state == core.AccountUnsupported {
		return core.RedactedProxyConfig{}, AccountSnapshot{AccountID: acctID, DisplayName: displayName, State: state}, nil
	}
	redacted, err := s.UpdateProxyConfig(cfg)
	if err != nil {
		if runtime != nil {
			runtime.Close()
		}
		return redacted, s.AccountInfo(), err
	}
	return redacted, s.applyActiveAccountLocked(acctID, displayName, credentials, state, runtime), nil
}

func (s *Service) AccountStatus() core.AccountState {
	s.account.mu.Lock()
	defer s.account.mu.Unlock()
	if s.account.state == "" {
		return core.AccountEmpty
	}
	return s.account.state
}

func (s *Service) AccountInfo() AccountSnapshot {
	s.account.mu.Lock()
	defer s.account.mu.Unlock()
	state := s.account.state
	if state == "" {
		state = core.AccountEmpty
	}
	snap := AccountSnapshot{
		AccountID:      s.account.accountID,
		DisplayName:    s.account.displayName,
		State:          state,
		DeviceBound:    s.account.deviceBound,
		LastVerifiedMs: s.account.lastVerifiedMs,
		LastUsedMs:     s.account.lastUsedMs,
		LastError:      s.account.lastError,
	}
	if bound := s.account.bound; bound != nil && bound.ctx.Err() == nil {
		snap.ModelCount = len(bound.snapshotModels())
		snap.Online = bound.runtime.Online()
		snap.DeviceBound = snap.DeviceBound || bound.runtime.DeviceBound()
	}
	snap.SessionRiskHint = sessionRiskHint(snap.DeviceBound)
	return snap
}

func (s *Service) notifyAccountChange() {
	snap := s.AccountInfo()
	if s.lifetime.Err() == nil {
		switch snap.State {
		case core.AccountExpired, core.AccountRestricted:
			s.setLifecycleState(StateReauthRequired, snap.LastError)
		case core.AccountOnlineReady, core.AccountMockReady, core.AccountEmpty,
			core.AccountVerifying, core.AccountNetworkError, core.AccountRateLimited, core.AccountRuntimeError:
			if s.LifecycleState() == StateReauthRequired {
				s.setLifecycleState(StateRunning, "")
			}
		}
	}
	if cb := s.account.onChange; cb != nil {
		cb(snap)
	}
	s.emitEvent(ControlEvent{
		Type:        EventAccountStateChanged,
		TimestampMs: time.Now().UnixMilli(),
		Payload:     snap,
	})
}

func (s *Service) closeIdleAccountConnections() {
	s.account.mu.Lock()
	bound := s.account.bound
	s.account.mu.Unlock()
	if bound != nil && bound.ctx.Err() == nil {
		if closer, ok := bound.runtime.(core.IdleConnectionCloser); ok {
			closer.CloseIdleConnections()
		}
	}
}

func (s *Service) waitForAccountSettled(ctx context.Context) AccountSnapshot {
	s.account.mu.Lock()
	done := s.account.verifyDone
	s.account.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
	return s.AccountInfo()
}

func (s *Service) accountModels() []core.ModelInfo {
	s.account.mu.Lock()
	bound := s.account.bound
	s.account.mu.Unlock()
	if bound != nil && bound.ctx.Err() == nil {
		all := bound.snapshotModels()
		if s.models == nil {
			return all
		}
		visible := make([]core.ModelInfo, 0, len(all))
		for _, m := range all {
			if !s.models.IsHidden(bound.accountID, m.ID) {
				visible = append(visible, m)
			}
		}
		return visible
	}
	return nil
}

// inspectAccountModel checks active account availability and returns the bound
// runtime snapshot + account ID without incrementing in-flight WaitGroup yet.
func (s *Service) inspectAccountModel(model string) (*accountBinding, string, core.AccountState, bool) {
	s.account.mu.Lock()
	defer s.account.mu.Unlock()
	bound := s.account.bound
	fromCatalog := bound != nil && bound.hasModel(model)
	if !fromCatalog || bound.ctx.Err() != nil {
		return nil, s.account.accountID, s.account.state, fromCatalog || model == core.AccountModel
	}
	return bound, bound.accountID, s.account.state, true
}

// bindAccountForExecution verifies that expectedBound is still the active
// binding (preventing cross-account leakage across queue wait) and increments
// its WaitGroup.
func (s *Service) bindAccountForExecution(expectedBound *accountBinding, expectedAccountID string) bool {
	s.account.mu.Lock()
	defer s.account.mu.Unlock()
	if s.account.bound == nil || s.account.bound != expectedBound ||
		s.account.bound.accountID != expectedAccountID || s.account.bound.ctx.Err() != nil {
		return false
	}
	s.account.bound.requests.Add(1)
	s.account.lastUsedMs = time.Now().UnixMilli()
	return true
}

func (s *Service) expireAccount(bound *accountBinding) {
	s.invalidateAccount(bound, core.AccountExpired, "account_auth_expired")
}

func (s *Service) restrictAccount(bound *accountBinding) {
	s.invalidateAccount(bound, core.AccountRestricted, "account_restricted")
}

func (s *Service) invalidateAccount(bound *accountBinding, nextState core.AccountState, errCode string) {
	matched := false
	s.account.mu.Lock()
	if s.account.bound == bound {
		s.account.state = nextState
		s.account.lastError = errCode
		s.account.bound = nil
		clear(s.account.retryInput)
		s.account.retryInput = nil
		bound.cancel()
		matched = true
	}
	s.account.mu.Unlock()
	if matched {
		if s.scheduler != nil {
			s.scheduler.CancelQueuedForAccount(bound.accountID, ErrAccountSwitched)
		}
		go func(b *accountBinding) {
			b.requests.Wait()
			b.close()
		}(bound)
		s.notifyAccountChange()
	}
}

func accountStateToErrorCode(state core.AccountState) string {
	switch state {
	case core.AccountExpired:
		return "account_auth_expired"
	case core.AccountRestricted:
		return "account_restricted"
	case core.AccountRateLimited:
		return "quota"
	case core.AccountNetworkError:
		return "network_error"
	case core.AccountRuntimeError:
		return "core_initialization_failed"
	case core.AccountInvalid:
		return "invalid_input"
	case core.AccountUnsupported:
		return "unsupported_feature"
	default:
		return ""
	}
}
