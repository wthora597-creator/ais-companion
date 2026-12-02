package localapi

import (
	"context"
	"sync"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

type AccountSnapshot struct {
	State       core.AccountState
	ModelCount  int
	Online      bool
	DeviceBound bool
}

type managedAccount struct {
	update       sync.Mutex
	mu           sync.Mutex
	state        core.AccountState
	deviceBound  bool
	bound        *accountBinding
	verifyGen    uint64
	verifyCancel context.CancelFunc
	verifyDone   chan struct{}
	retryInput   []byte
	onChange     func(AccountSnapshot)
}

type accountBinding struct {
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

// SetAccount is only reachable from the platform owner channel.
// Mock sessions activate synchronously; real Google sessions verify and fetch
// their live model catalog asynchronously so UI callers never block.
func (s *Service) SetAccount(data []byte) core.AccountState {
	state, runtime := core.PrepareAccount(data)
	if state == core.AccountInvalid || state == core.AccountUnsupported {
		return state
	}
	if state == core.AccountVerifying {
		return s.startOnlineVerification(data)
	}
	return s.replaceAccount(state, runtime)
}

// RefreshAccount refreshes the live model catalog for an active online account,
// or retries online verification after a transient network error.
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
	var retryCopy []byte
	if state == core.AccountNetworkError && len(a.retryInput) > 0 {
		retryCopy = append([]byte(nil), a.retryInput...)
	}
	a.mu.Unlock()

	if len(retryCopy) > 0 {
		defer clear(retryCopy)
		return s.startOnlineVerificationLocked(retryCopy)
	}
	if bound != nil && bound.runtime.Online() && bound.ctx.Err() == nil && state == core.AccountOnlineReady {
		return s.startOnlineRefreshLocked(bound)
	}
	return s.AccountStatus()
}

func (s *Service) ClearAccount() core.AccountState {
	return s.replaceAccount(core.AccountEmpty, nil)
}

func (s *Service) startOnlineVerification(data []byte) core.AccountState {
	a := &s.account
	a.update.Lock()
	defer a.update.Unlock()
	return s.startOnlineVerificationLocked(data)
}

func (s *Service) startOnlineVerificationLocked(data []byte) core.AccountState {
	a := &s.account
	s.stopAccountLocked()
	if s.lifetime.Err() != nil {
		return core.AccountEmpty
	}
	payload := append([]byte(nil), data...)
	deviceBound := core.IsDeviceBoundAccount(payload)
	ctx, cancel := context.WithCancel(s.lifetime)
	done := make(chan struct{})
	a.mu.Lock()
	a.verifyGen++
	gen := a.verifyGen
	a.verifyCancel = cancel
	a.verifyDone = done
	a.state = core.AccountVerifying
	a.deviceBound = deviceBound
	clear(a.retryInput)
	a.retryInput = nil
	a.mu.Unlock()
	s.notifyAccountChange()

	go func() {
		defer close(done)
		defer cancel()
		nextState, nextRuntime := core.ConnectOnlineAccount(ctx, payload, s.runtimeConfig)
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
		if nextState == core.AccountOnlineReady && nextRuntime != nil {
			clear(payload)
			clear(a.retryInput)
			a.retryInput = nil
			bctx, bcancel := context.WithCancel(s.lifetime)
			a.bound = &accountBinding{
				ctx:     bctx,
				cancel:  bcancel,
				runtime: nextRuntime,
				models:  nextRuntime.Models(),
			}
			a.state = core.AccountOnlineReady
		} else {
			if nextRuntime != nil {
				nextRuntime.Close()
			}
			if nextState == core.AccountNetworkError {
				clear(a.retryInput)
				a.retryInput = payload
			} else {
				clear(payload)
				clear(a.retryInput)
				a.retryInput = nil
			}
			if nextState == "" {
				nextState = core.AccountNetworkError
			}
			a.state = nextState
		}
		a.mu.Unlock()
		s.notifyAccountChange()
	}()
	return core.AccountVerifying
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
		var closeRemoved *accountBinding
		a.mu.Lock()
		if a.verifyGen == gen && a.bound == bound && s.lifetime.Err() == nil {
			switch {
			case err == nil && nextState == core.AccountOnlineReady:
				bound.setModels(bound.runtime.Models())
				a.state = core.AccountOnlineReady
			case nextState == core.AccountExpired || nextState == core.AccountRestricted:
				a.state = nextState
				a.bound = nil
				bound.cancel()
				closeRemoved = bound
			default:
				// Preserve the existing online session if a refresh hits a transient network error.
				if len(bound.snapshotModels()) > 0 {
					a.state = core.AccountOnlineReady
				} else {
					a.state = core.AccountNetworkError
				}
			}
		}
		a.mu.Unlock()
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
	a.state = core.AccountEmpty
	a.deviceBound = false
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
	s.stopAccountLocked()
	if s.lifetime.Err() != nil {
		if runtime != nil {
			runtime.Close()
		}
		return core.AccountEmpty
	}
	a.mu.Lock()
	if runtime != nil {
		ctx, cancel := context.WithCancel(s.lifetime)
		a.bound = &accountBinding{ctx: ctx, cancel: cancel, runtime: runtime, models: runtime.Models()}
	}
	a.state = state
	a.mu.Unlock()
	s.notifyAccountChange()
	return state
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
	snap := AccountSnapshot{State: state, DeviceBound: s.account.deviceBound}
	if bound := s.account.bound; bound != nil && bound.ctx.Err() == nil {
		snap.ModelCount = len(bound.snapshotModels())
		snap.Online = bound.runtime.Online()
		snap.DeviceBound = snap.DeviceBound || bound.runtime.DeviceBound()
	}
	return snap
}

func (s *Service) notifyAccountChange() {
	cb := s.account.onChange
	if cb == nil {
		return
	}
	cb(s.AccountInfo())
}

func (s *Service) accountModels() []core.ModelInfo {
	s.account.mu.Lock()
	bound := s.account.bound
	s.account.mu.Unlock()
	if bound != nil && bound.ctx.Err() == nil {
		return bound.snapshotModels()
	}
	return nil
}

func (s *Service) acquireAccount(model string) (*accountBinding, core.AccountState, bool) {
	s.account.mu.Lock()
	defer s.account.mu.Unlock()
	bound := s.account.bound
	fromCatalog := bound != nil && bound.hasModel(model)
	if !fromCatalog || bound.ctx.Err() != nil {
		return nil, s.account.state, fromCatalog || model == core.AccountModel
	}
	bound.requests.Add(1)
	return bound, s.account.state, true
}

func (s *Service) expireAccount(bound *accountBinding) {
	s.invalidateAccount(bound, core.AccountExpired)
}

func (s *Service) restrictAccount(bound *accountBinding) {
	s.invalidateAccount(bound, core.AccountRestricted)
}

func (s *Service) invalidateAccount(bound *accountBinding, nextState core.AccountState) {
	matched := false
	s.account.mu.Lock()
	if s.account.bound == bound {
		s.account.state = nextState
		s.account.bound = nil
		clear(s.account.retryInput)
		s.account.retryInput = nil
		bound.cancel()
		matched = true
	}
	s.account.mu.Unlock()
	if matched {
		go func(b *accountBinding) {
			b.requests.Wait()
			b.close()
		}(bound)
		s.notifyAccountChange()
	}
}
