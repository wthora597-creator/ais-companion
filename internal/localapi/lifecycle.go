package localapi

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

// ServiceState represents the unified, observable service lifecycle state
// shared across Go core, Windows host, Android ForegroundService, and UI.
type ServiceState string

const (
	StateNotStarted        ServiceState = "not_started"
	StateStarting          ServiceState = "starting"
	StateRunning           ServiceState = "running"
	StateNetworkRecovering ServiceState = "network_recovering"
	StateRuntimeRecovering ServiceState = "runtime_recovering"
	StateStopping          ServiceState = "stopping"
	StateStopped           ServiceState = "stopped"
	StateReauthRequired    ServiceState = "reauth_required"
	StateFatalError        ServiceState = "fatal_error"
)

// HealthSnapshot separates local listener, Go core, control channel, upstream
// network, account authentication, and generation runtime health so local
// liveness is never mistaken for verified live upstream generation.
type HealthSnapshot struct {
	ServiceState         ServiceState `json:"service_state"`
	LocalListener        string       `json:"local_listener"`
	GoCore               string       `json:"go_core"`
	ControlChannel       string       `json:"control_channel"`
	UpstreamNetwork      string       `json:"upstream_network"`
	ActiveAccountAuth    string       `json:"active_account_auth"`
	GenerationRuntime    string       `json:"generation_runtime"`
	UpstreamVerifiedLive bool         `json:"upstream_verified_live"`
	NetworkAvailable     bool         `json:"network_available"`
	UptimeMs             int64        `json:"uptime_ms"`
	CheckedAtMs          int64        `json:"checked_at_ms"`
	Detail               string       `json:"detail,omitempty"`
}

// RecoverySnapshot exposes the current debounced recovery status without any
// sensitive credentials or URLs.
type RecoverySnapshot struct {
	State               ServiceState `json:"state"`
	InProgress          bool         `json:"in_progress"`
	NetworkAvailable    bool         `json:"network_available"`
	Reason              string       `json:"reason,omitempty"`
	Attempt             int          `json:"attempt"`
	MaxAttempts         int          `json:"max_attempts"`
	Sequence            uint64       `json:"sequence"`
	CompletedSequence   uint64       `json:"completed_sequence"`
	LastStartedMs       int64        `json:"last_started_ms,omitempty"`
	LastCompletedMs     int64        `json:"last_completed_ms,omitempty"`
	LastOutcome         string       `json:"last_outcome,omitempty"`
	LastError           string       `json:"last_error,omitempty"`
	EffectiveProxy      string       `json:"effective_proxy,omitempty"`
	RebuildRecommended  bool         `json:"rebuild_recommended,omitempty"`
	ConsecutiveFailures int          `json:"consecutive_failures"`
}

const (
	defaultRecoveryDebounce    = 600 * time.Millisecond
	defaultRecoveryMaxAttempts = 3
)

var defaultRecoveryBackoffs = []time.Duration{
	1 * time.Second,
	3 * time.Second,
	8 * time.Second,
}

type pendingRecoveryRequest struct {
	sequence        uint64
	reason          string
	networkAvail    bool
	hasNetworkAvail bool
	systemProxyHint string
	hasProxyHint    bool
	forceRebuild    bool
}

type recoveryCoordinator struct {
	mu             sync.Mutex
	service        *Service
	debounce       time.Duration
	maxAttempts    int
	backoffs       []time.Duration
	timer          *time.Timer
	timerGen       uint64
	running        bool
	pending        *pendingRecoveryRequest
	activeCancel   context.CancelFunc
	done           chan struct{}
	closed         bool
	snap           RecoverySnapshot
	lastProxyExpr  string
	pendingRebuild bool
}

func newRecoveryCoordinator(s *Service, debounce time.Duration) *recoveryCoordinator {
	if debounce <= 0 {
		debounce = defaultRecoveryDebounce
	}
	rc := &recoveryCoordinator{
		service:     s,
		debounce:    debounce,
		maxAttempts: defaultRecoveryMaxAttempts,
		backoffs:    append([]time.Duration(nil), defaultRecoveryBackoffs...),
		snap: RecoverySnapshot{
			State:            StateRunning,
			NetworkAvailable: true,
			MaxAttempts:      defaultRecoveryMaxAttempts,
		},
	}
	resolved, _ := core.ResolveRuntimeProxy(s.currentRuntimeConfig())
	rc.lastProxyExpr = core.RedactProxyURL(resolved)
	rc.snap.EffectiveProxy = rc.lastProxyExpr
	return rc
}

func (rc *recoveryCoordinator) Snapshot() RecoverySnapshot {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.snap
}

func (rc *recoveryCoordinator) SetServiceState(st ServiceState) {
	rc.mu.Lock()
	rc.snap.State = st
	rc.mu.Unlock()
}

// SyncProxyApplied updates the coordinator's observed effective proxy after an
// explicit proxy update/rebuild and clears any sticky pending rebuild flag.
func (rc *recoveryCoordinator) SyncProxyApplied(redactedProxy string) {
	rc.mu.Lock()
	rc.lastProxyExpr = redactedProxy
	rc.snap.EffectiveProxy = redactedProxy
	rc.pendingRebuild = false
	rc.snap.RebuildRecommended = false
	rc.mu.Unlock()
}

// Trigger schedules a debounced, coalesced network/runtime recovery pass.
// Rapid network flaps (Wi-Fi/cellular/VPN/sleep) coalesce into a single run.
func (rc *recoveryCoordinator) Trigger(reason string, networkAvail *bool, systemProxyHint *string, forceRebuild bool) RecoverySnapshot {
	if strings.TrimSpace(reason) == "" {
		reason = "network_change"
	}
	nowMs := time.Now().UnixMilli()

	rc.mu.Lock()
	if rc.closed || rc.service.lifetime.Err() != nil {
		snap := rc.snap
		rc.mu.Unlock()
		return snap
	}

	rc.snap.Sequence++
	req := pendingRecoveryRequest{
		sequence:     rc.snap.Sequence,
		reason:       reason,
		forceRebuild: forceRebuild,
	}
	if networkAvail != nil {
		req.networkAvail = *networkAvail
		req.hasNetworkAvail = true
		rc.snap.NetworkAvailable = *networkAvail
	} else {
		req.networkAvail = rc.snap.NetworkAvailable
	}
	if systemProxyHint != nil {
		req.systemProxyHint = strings.TrimSpace(*systemProxyHint)
		req.hasProxyHint = true
	}

	// Merge into any existing pending request so no forceRebuild or latest state is lost.
	if rc.pending != nil {
		req.forceRebuild = req.forceRebuild || rc.pending.forceRebuild
		if !req.hasProxyHint && rc.pending.hasProxyHint {
			req.systemProxyHint = rc.pending.systemProxyHint
			req.hasProxyHint = true
		}
		if !req.hasNetworkAvail && rc.pending.hasNetworkAvail {
			req.networkAvail = rc.pending.networkAvail
			req.hasNetworkAvail = true
		}
	}
	rc.pending = &req
	rc.snap.Reason = reason
	rc.snap.LastStartedMs = nowMs

	// If network explicitly went offline, drop idle connections immediately and
	// cancel any in-flight reconnect loop rather than hammering upstream.
	if req.hasNetworkAvail && !req.networkAvail {
		if rc.activeCancel != nil {
			rc.activeCancel()
		}
	}

	if rc.timer != nil {
		rc.timer.Stop()
	}
	rc.timerGen++
	gen := rc.timerGen
	if !rc.running {
		rc.timer = time.AfterFunc(rc.debounce, func() { rc.launchIfPending(gen) })
	}
	snap := rc.snap
	rc.mu.Unlock()

	if req.hasNetworkAvail && !req.networkAvail {
		rc.service.closeIdleAccountConnections()
		rc.service.setLifecycleState(StateNetworkRecovering, "network_offline")
		rc.emitRecoveryEvent()
	}
	return snap
}

func (rc *recoveryCoordinator) launchIfPending(expectedGen uint64) {
	rc.mu.Lock()
	if rc.closed || rc.running || rc.pending == nil || rc.service.lifetime.Err() != nil {
		rc.mu.Unlock()
		return
	}
	if expectedGen != 0 && expectedGen != rc.timerGen {
		rc.mu.Unlock()
		return
	}
	req := *rc.pending
	rc.pending = nil
	rc.running = true
	execCtx, execCancel := context.WithCancel(rc.service.lifetime)
	rc.activeCancel = execCancel
	done := make(chan struct{})
	rc.done = done
	rc.mu.Unlock()

	go func() {
		defer func() {
			execCancel()
			rc.mu.Lock()
			rc.running = false
			rc.activeCancel = nil
			close(done)
			hasMore := !rc.closed && rc.pending != nil && rc.service.lifetime.Err() == nil
			if hasMore {
				rc.timerGen++
				nextGen := rc.timerGen
				delay := rc.debounce
				// If a pending offline event interrupted the previous run, settle it immediately.
				if rc.pending.hasNetworkAvail && !rc.pending.networkAvail {
					delay = 0
				}
				rc.timer = time.AfterFunc(delay, func() { rc.launchIfPending(nextGen) })
			}
			rc.mu.Unlock()
		}()
		rc.execute(execCtx, req)
	}()
}

func (rc *recoveryCoordinator) execute(ctx context.Context, req pendingRecoveryRequest) {
	s := rc.service
	if s.lifetime.Err() != nil {
		return
	}

	// Update system proxy hint when in system proxy mode.
	proxyChanged := false
	if req.hasProxyHint {
		s.configMu.Lock()
		if s.runtimeCfg.ProxyConfig.Mode == "" || s.runtimeCfg.ProxyConfig.Mode == core.ProxyModeSystem {
			if s.runtimeCfg.ProxyConfig.SystemProxyHint != req.systemProxyHint {
				s.runtimeCfg.ProxyConfig.Mode = core.ProxyModeSystem
				s.runtimeCfg.ProxyConfig.SystemProxyHint = req.systemProxyHint
				proxyChanged = true
			}
		}
		s.configMu.Unlock()
	}

	resolved, _ := core.ResolveRuntimeProxy(s.currentRuntimeConfig())
	redactedProxy := core.RedactProxyURL(resolved)
	rc.mu.Lock()
	if redactedProxy != rc.lastProxyExpr {
		proxyChanged = true
		rc.lastProxyExpr = redactedProxy
	}
	if proxyChanged || req.forceRebuild {
		rc.pendingRebuild = true
	}
	needRebuild := rc.pendingRebuild
	rc.snap.EffectiveProxy = redactedProxy
	rc.mu.Unlock()

	// Always clear stale idle connections after sleep/network/proxy changes.
	s.closeIdleAccountConnections()

	// Honor the current connectivity state even if the event omitted available.
	if !req.networkAvail {
		rc.mu.Lock()
		rc.snap.InProgress = false
		rc.snap.NetworkAvailable = false
		rc.snap.State = StateNetworkRecovering
		rc.snap.LastOutcome = "waiting_for_network"
		rc.snap.LastCompletedMs = time.Now().UnixMilli()
		rc.snap.CompletedSequence = req.sequence
		rc.snap.RebuildRecommended = rc.pendingRebuild
		rc.mu.Unlock()
		s.setLifecycleState(StateNetworkRecovering, "network_offline")
		rc.emitRecoveryEvent()
		return
	}

	acct := s.AccountInfo()
	// Never loop infinitely on definitive auth/restriction states or when no online account exists.
	if acct.State == core.AccountExpired || acct.State == core.AccountRestricted {
		rc.mu.Lock()
		rc.snap.InProgress = false
		rc.snap.State = StateReauthRequired
		rc.snap.LastOutcome = "reauth_required"
		rc.snap.LastError = acct.LastError
		rc.snap.LastCompletedMs = time.Now().UnixMilli()
		rc.snap.CompletedSequence = req.sequence
		rc.snap.RebuildRecommended = rc.pendingRebuild
		rc.mu.Unlock()
		s.setLifecycleState(StateReauthRequired, acct.LastError)
		rc.emitRecoveryEvent()
		return
	}
	if acct.AccountID == "" || acct.State == core.AccountEmpty || acct.State == core.AccountMockReady {
		rc.mu.Lock()
		rc.snap.InProgress = false
		rc.snap.State = StateRunning
		rc.snap.LastOutcome = "idle_no_online_account"
		rc.snap.LastError = ""
		rc.snap.ConsecutiveFailures = 0
		rc.pendingRebuild = false
		rc.snap.RebuildRecommended = false
		rc.snap.LastCompletedMs = time.Now().UnixMilli()
		rc.snap.CompletedSequence = req.sequence
		rc.mu.Unlock()
		s.setLifecycleState(StateRunning, "")
		rc.emitRecoveryEvent()
		return
	}

	// If a live generation currently holds the single account slot and the
	// account is already online_ready, never preempt it with a blocking Refresh
	// that would time out after 90s and pollute account/recovery errors.
	if acct.State == core.AccountOnlineReady && s.scheduler != nil && s.scheduler.BusyForAccount(acct.AccountID) {
		rc.mu.Lock()
		rc.snap.InProgress = false
		rc.snap.State = StateRunning
		rc.snap.LastOutcome = "deferred_busy"
		rc.snap.LastError = ""
		rc.snap.RebuildRecommended = needRebuild
		rc.snap.LastCompletedMs = time.Now().UnixMilli()
		rc.snap.CompletedSequence = req.sequence
		rc.mu.Unlock()
		s.setLifecycleState(StateRunning, "")
		rc.emitRecoveryEvent()
		return
	}

	targetState := StateNetworkRecovering
	if strings.Contains(req.reason, "runtime") || strings.Contains(req.reason, "worker") || needRebuild {
		targetState = StateRuntimeRecovering
	}
	s.setLifecycleState(targetState, req.reason)
	rc.mu.Lock()
	rc.snap.InProgress = true
	rc.snap.State = targetState
	rc.snap.Attempt = 0
	rc.snap.RebuildRecommended = needRebuild
	maxAttempts := rc.maxAttempts
	backoffs := append([]time.Duration(nil), rc.backoffs...)
	rc.mu.Unlock()
	rc.emitRecoveryEvent()

	var finalOutcome string
	var finalErr string

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if ctx.Err() != nil {
			finalOutcome = "cancelled"
			break
		}
		rc.mu.Lock()
		rc.snap.Attempt = attempt
		rc.mu.Unlock()
		rc.emitRecoveryEvent()

		// Wait briefly if a generation request became active before refreshing.
		if s.scheduler != nil && s.scheduler.BusyForAccount(acct.AccountID) {
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				finalOutcome = "cancelled"
				break
			case <-timer.C:
			}
			if ctx.Err() != nil {
				finalOutcome = "cancelled"
				break
			}
			if s.scheduler.BusyForAccount(acct.AccountID) && s.AccountInfo().State == core.AccountOnlineReady {
				finalOutcome = "deferred_busy"
				finalErr = ""
				break
			}
		}

		// Perform metadata-only catalog refresh / retryInput reconnection (never sends generation probes).
		nextState := s.RefreshAccount()
		// Wait for asynchronous verify/refresh completion bounded by ctx.
		account := s.waitForAccountSettled(ctx)
		settled := account.State
		if ctx.Err() != nil {
			finalOutcome = "cancelled"
			break
		}
		if settled == core.AccountOnlineReady && account.LastError == "" {
			finalOutcome = "recovered"
			finalErr = ""
			rc.mu.Lock()
			rc.snap.InProgress = false
			rc.snap.State = StateRunning
			rc.snap.LastOutcome = finalOutcome
			rc.snap.LastError = ""
			rc.snap.ConsecutiveFailures = 0
			rc.snap.RebuildRecommended = rc.pendingRebuild
			rc.snap.LastCompletedMs = time.Now().UnixMilli()
			rc.snap.CompletedSequence = req.sequence
			rc.mu.Unlock()
			s.setLifecycleState(StateRunning, "")
			rc.emitRecoveryEvent()
			return
		}
		if settled == core.AccountExpired || settled == core.AccountRestricted {
			finalOutcome = "reauth_required"
			finalErr = accountStateToErrorCode(settled)
			rc.mu.Lock()
			rc.snap.InProgress = false
			rc.snap.State = StateReauthRequired
			rc.snap.LastOutcome = finalOutcome
			rc.snap.LastError = finalErr
			rc.snap.RebuildRecommended = rc.pendingRebuild
			rc.snap.LastCompletedMs = time.Now().UnixMilli()
			rc.snap.CompletedSequence = req.sequence
			rc.mu.Unlock()
			s.setLifecycleState(StateReauthRequired, finalErr)
			rc.emitRecoveryEvent()
			return
		}
		if nextState == core.AccountEmpty || settled == core.AccountEmpty {
			finalOutcome = "account_cleared"
			break
		}

		finalErr = account.LastError
		if finalErr == "" {
			finalErr = accountStateToErrorCode(settled)
		}
		if finalErr == "" {
			finalErr = "network_error"
		}
		finalOutcome = "exhausted"

		if attempt < maxAttempts {
			delay := backoffs[len(backoffs)-1]
			if attempt-1 < len(backoffs) {
				delay = backoffs[attempt-1]
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				finalOutcome = "cancelled"
				attempt = maxAttempts
			case <-timer.C:
			}
		}
	}

	currentAcct := s.AccountInfo()
	rc.mu.Lock()
	rc.snap.InProgress = false
	rc.snap.LastOutcome = finalOutcome
	rc.snap.LastError = finalErr
	rc.snap.LastCompletedMs = time.Now().UnixMilli()
	rc.snap.CompletedSequence = req.sequence
	rc.snap.RebuildRecommended = rc.pendingRebuild
	if finalOutcome == "exhausted" {
		rc.snap.ConsecutiveFailures++
	}
	// Preserve offline/reauth/stopping states when recovery exits early or is cancelled.
	nextSvcState := StateRunning
	switch {
	case s.lifetime.Err() != nil:
		nextSvcState = StateStopping
	case !rc.snap.NetworkAvailable || (rc.pending != nil && rc.pending.hasNetworkAvail && !rc.pending.networkAvail):
		nextSvcState = StateNetworkRecovering
	case currentAcct.State == core.AccountExpired || currentAcct.State == core.AccountRestricted:
		nextSvcState = StateReauthRequired
	}
	rc.snap.State = nextSvcState
	rc.mu.Unlock()
	if s.lifetime.Err() == nil && nextSvcState != StateNetworkRecovering {
		s.setLifecycleState(nextSvcState, finalErr)
	}
	rc.emitRecoveryEvent()
}

func (rc *recoveryCoordinator) emitRecoveryEvent() {
	snap := rc.Snapshot()
	rc.service.emitEvent(ControlEvent{
		Type:        EventRecoveryStateChanged,
		TimestampMs: time.Now().UnixMilli(),
		Payload:     snap,
	})
}

func (rc *recoveryCoordinator) Shutdown() {
	rc.mu.Lock()
	rc.closed = true
	rc.pending = nil
	if rc.timer != nil {
		rc.timer.Stop()
		rc.timer = nil
	}
	if rc.activeCancel != nil {
		rc.activeCancel()
	}
	done := rc.done
	running := rc.running
	rc.mu.Unlock()
	if running && done != nil {
		<-done
	}
}

// HealthCheck inspects each layer independently without sending any model
// generation request. When probeNetwork is true, it performs a lightweight
// outbound connectivity check (proxy check or TCP dial) bounded to 3 seconds.
func (s *Service) HealthCheck(ctx context.Context, probeNetwork bool) HealthSnapshot {
	now := time.Now()
	svcState := s.LifecycleState()
	acct := s.AccountInfo()

	snap := HealthSnapshot{
		ServiceState:         svcState,
		LocalListener:        "ok",
		GoCore:               "ok",
		ControlChannel:       "ok",
		UpstreamNetwork:      "unknown",
		ActiveAccountAuth:    string(acct.State),
		GenerationRuntime:    "inactive",
		UpstreamVerifiedLive: false,
		NetworkAvailable:     true,
		UptimeMs:             now.Sub(s.startedAt).Milliseconds(),
		CheckedAtMs:          now.UnixMilli(),
	}

	if s.lifetime.Err() != nil {
		snap.LocalListener = "stopped"
		snap.GoCore = "stopped"
		return snap
	}

	// Verify local loopback listener is bound and accepting TCP connections.
	addr := s.currentAddr()
	if addr == "" {
		snap.LocalListener = "unbound"
	} else {
		conn, err := net.DialTimeout("tcp4", addr, 250*time.Millisecond)
		if err != nil {
			snap.LocalListener = "unreachable"
		} else {
			_ = conn.Close()
			snap.LocalListener = "ok"
		}
	}

	if s.recovery != nil {
		rsnap := s.recovery.Snapshot()
		snap.NetworkAvailable = rsnap.NetworkAvailable
		if !rsnap.NetworkAvailable {
			snap.UpstreamNetwork = "offline"
		} else if rsnap.InProgress {
			snap.UpstreamNetwork = "recovering"
		}
	}

	if svcState == StateNetworkRecovering || svcState == StateRuntimeRecovering {
		snap.GoCore = "recovering"
	}

	// Inspect generation runtime without invoking upstream generation.
	s.account.mu.Lock()
	bound := s.account.bound
	s.account.mu.Unlock()
	if bound != nil && bound.ctx.Err() == nil {
		if reporter, ok := bound.runtime.(core.RuntimeHealthReporter); ok {
			healthy, detail := reporter.RuntimeHealthy()
			if healthy {
				snap.GenerationRuntime = "healthy"
			} else {
				snap.GenerationRuntime = "degraded"
				snap.Detail = detail
			}
		} else {
			snap.GenerationRuntime = "healthy"
		}
		if bound.runtime.Online() && acct.State == core.AccountOnlineReady {
			if snap.UpstreamNetwork == "unknown" {
				snap.UpstreamNetwork = "assumed_ready"
			}
		}
	} else if acct.State == core.AccountVerifying {
		snap.GenerationRuntime = "initializing"
	} else if acct.State == core.AccountRuntimeError {
		snap.GenerationRuntime = "failed"
	}

	if acct.State == core.AccountExpired {
		snap.ActiveAccountAuth = "reauth_required"
	} else if acct.State == core.AccountRestricted {
		snap.ActiveAccountAuth = "restricted"
	}

	if probeNetwork && snap.NetworkAvailable {
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		rtCfg := s.currentRuntimeConfig()
		effProxy := effectiveProxyConfig(rtCfg)
		if effProxy.Mode == core.ProxyModeHTTP || effProxy.Mode == core.ProxyModeSOCKS5 ||
			(effProxy.Mode == core.ProxyModeSystem && core.RedactProxyConfig(effProxy).EffectiveMode != "direct") {
			res := core.TestProxyConnection(probeCtx, effProxy)
			if res.OK {
				snap.UpstreamNetwork = "proxy_reachable"
			} else {
				snap.UpstreamNetwork = "proxy_unreachable"
				snap.Detail = res.ErrorCode
			}
		} else {
			// Lightweight DNS/TCP probe to upstream host:443 without sending any RPC/generation request.
			var d net.Dialer
			conn, err := d.DialContext(probeCtx, "tcp", "aistudio.google.com:443")
			if err != nil {
				snap.UpstreamNetwork = "unreachable"
				snap.Detail = "tcp_dial_failed"
			} else {
				_ = conn.Close()
				snap.UpstreamNetwork = "tcp_reachable"
			}
		}
	}

	return snap
}
