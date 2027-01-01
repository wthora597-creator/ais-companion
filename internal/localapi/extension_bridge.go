package localapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

const (
	officialChromeExtensionOrigin = "chrome-extension://fcfaijebhjnofkikoamkedmabfmmfgam"

	EventExtensionCookiesSynced        = "extension_cookies_synced"
	EventExtensionImportAccounts       = "extension_import_accounts"
	EventExtensionStatusChanged        = "extension_status_changed"
	EventExtensionWakeBrowserRequested = "extension_wake_browser_requested"
	EventQuotaFailoverRequested        = "quota_failover_requested"

	extensionInstanceOnlineTTL     = 50 * time.Second
	defaultBrowserWakeWaitTimeout  = 16 * time.Second
	defaultBrowserWakePollInterval = 200 * time.Millisecond
	stage1RecoveryCooldown         = 2 * time.Minute
	stage2RecoveryCooldown         = 5 * time.Minute
	needsLoginCircuitDuration      = 5 * time.Minute
)

// KeepaliveAccountAnchor is synced from the Windows C# ManagedAccountVault so
// the Go extension bridge can match incoming browser cookies by session anchor
// and orchestrate session-sticky 429 multi-account failover without decrypting
// inactive credentials until needed.
type KeepaliveAccountAnchor struct {
	AccountID         string `json:"account_id"`
	DisplayName       string `json:"display_name"`
	Email             string `json:"email,omitempty"`
	AuthUser          int    `json:"auth_user"`
	BenefitTier       string `json:"benefit_tier,omitempty"`
	SessionAnchor     string `json:"session_anchor"`
	State             string `json:"state,omitempty"`
	OwnerInstanceID   string `json:"owner_instance_id,omitempty"`
	OwnerBrowserLabel string `json:"owner_browser_label,omitempty"`
	Active            bool   `json:"active"`
	Enabled           *bool  `json:"enabled,omitempty"`
}

func (a KeepaliveAccountAnchor) IsEnabled() bool {
	return a.Enabled == nil || *a.Enabled
}

// QuotaFailoverSupply carries the decrypted credentials for a target account
// supplied by the C# ManagedAccountVault (or in-process test hook) during 429 failover.
type QuotaFailoverSupply struct {
	RequestID   string
	OK          bool
	AccountID   string
	DisplayName string
	AuthUser    int
	Credentials []byte
	TestRuntime core.AccountRuntime
}

func BoolPtr(v bool) *bool { return &v }

type KeepaliveConfig struct {
	Enabled             bool  `json:"enabled"`
	SyncIntervalMinutes int   `json:"sync_interval_minutes"`
	AutoSwitchOnQuota   *bool `json:"auto_switch_on_quota,omitempty"`
	HostWakeSupported   bool  `json:"host_wake_supported,omitempty"`
}

func (c KeepaliveConfig) AutoSwitchEnabled() bool {
	if c.AutoSwitchOnQuota == nil {
		return true
	}
	return *c.AutoSwitchOnQuota
}

func DefaultKeepaliveConfig() KeepaliveConfig {
	return KeepaliveConfig{
		Enabled:             true,
		SyncIntervalMinutes: 30,
		AutoSwitchOnQuota:   BoolPtr(true),
	}
}

type ExtensionInstanceSnapshot struct {
	InstanceID       string `json:"instance_id"`
	BrowserHint      string `json:"browser_hint"`
	BrowserLabel     string `json:"browser_label"`
	ExtensionVersion string `json:"extension_version"`
	Connected        bool   `json:"connected"`
	LastSeenMs       int64  `json:"last_seen_ms"`
	LastSyncMs       int64  `json:"last_sync_ms,omitempty"`
}

type ExtensionBridgeStatus struct {
	Enabled             bool                        `json:"enabled"`
	SyncIntervalMinutes int                         `json:"sync_interval_minutes"`
	AutoSwitchOnQuota   bool                        `json:"auto_switch_on_quota"`
	QuotaExhaustedIds   []string                    `json:"quota_exhausted_ids,omitempty"`
	Connected           bool                        `json:"connected"`
	ConnectedCount      int                         `json:"connected_count"`
	Instances           []ExtensionInstanceSnapshot `json:"instances"`
	LastSyncMs          int64                       `json:"last_sync_ms,omitempty"`
	LastSyncSummary     string                      `json:"last_sync_summary,omitempty"`
}

type extensionInstanceState struct {
	instanceID       string
	browserHint      string
	browserLabel     string
	extensionVersion string
	callerOrigin     string
	lastSeen         time.Time
	lastSyncMs       int64
	activeWaiters    int
	pendingCmds      []map[string]any
	notifyCh         chan struct{}
}

func (inst *extensionInstanceState) isOnlineAt(now time.Time) bool {
	if inst == nil {
		return false
	}
	return inst.activeWaiters > 0 || (!inst.lastSeen.IsZero() && now.Sub(inst.lastSeen) <= extensionInstanceOnlineTTL)
}

func normalizeBrowserFamilyHint(hint, label string) string {
	for _, raw := range []string{hint, label} {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		if strings.Contains(s, "firefox") || strings.Contains(s, "火狐") {
			return "firefox"
		}
		if strings.Contains(s, "edge") || strings.Contains(s, "edg") {
			return "edge"
		}
		if strings.Contains(s, "chrome") || strings.Contains(s, "chromium") {
			return "chrome"
		}
	}
	return ""
}

type pendingRefreshWaiter struct {
	doneCh chan extensionRefreshOutcome
}

type extensionRefreshOutcome struct {
	ok           bool
	updatedCount int
	changed      bool
	needsLogin   bool
	errMessage   string
}

type extensionBridge struct {
	svc *Service

	mu              sync.Mutex
	cfg             KeepaliveConfig
	accounts        map[string]KeepaliveAccountAnchor
	accountOrder    []string
	quotaExhausted  map[string]bool
	failoverWaiters map[string]chan QuotaFailoverSupply
	instances       map[string]*extensionInstanceState
	fingerprints    map[string]string // sessionAnchor -> last fingerprint
	waiters         map[string]*pendingRefreshWaiter
	lastSyncMs      int64
	lastSyncSummary string

	recoveryMu       sync.Mutex // single-flight 401 session recovery lock
	failoverMu       sync.Mutex // single-flight 429 quota failover lock
	lastStage1At     map[string]time.Time
	lastStage2At     map[string]time.Time
	needsLoginUntil  map[string]time.Time
	keepaliveWakeCh  chan struct{}
	wakeWaitTimeout  time.Duration
	wakePollInterval time.Duration
}

func newExtensionBridge(svc *Service) *extensionBridge {
	b := &extensionBridge{
		svc:             svc,
		cfg:             DefaultKeepaliveConfig(),
		accounts:        make(map[string]KeepaliveAccountAnchor),
		quotaExhausted:  make(map[string]bool),
		failoverWaiters: make(map[string]chan QuotaFailoverSupply),
		instances:       make(map[string]*extensionInstanceState),
		fingerprints:    make(map[string]string),
		waiters:         make(map[string]*pendingRefreshWaiter),
		lastStage1At:    make(map[string]time.Time),
		lastStage2At:    make(map[string]time.Time),
		needsLoginUntil: make(map[string]time.Time),
		keepaliveWakeCh: make(chan struct{}, 1),
	}
	go b.keepaliveLoop()
	return b
}

func newExtensionRequestID() string {
	var raw [6]byte
	_, _ = rand.Read(raw[:])
	return "extreq_" + hex.EncodeToString(raw[:])
}

func (b *extensionBridge) keepaliveLoop() {
	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()

	for {
		select {
		case <-b.svc.lifetime.Done():
			return
		case <-b.keepaliveWakeCh:
		case <-timer.C:
			cfg := b.GetConfig()
			if cfg.Enabled {
				if cfg.HostWakeSupported {
					wakeCtx, cancelWake := context.WithTimeout(b.svc.lifetime, 20*time.Second)
					_ = b.requestHostBrowserWakeIfBound(wakeCtx, "", "periodic_keepalive")
					cancelWake()
				}
				if b.IsConnected() {
					ctx, cancel := context.WithTimeout(b.svc.lifetime, 18*time.Second)
					_, _ = b.RequestRefresh(ctx, "", true, "periodic_silent_keepalive")
					cancel()
				}
			}
		}

		cfg := b.GetConfig()
		interval := time.Duration(cfg.SyncIntervalMinutes) * time.Minute
		if !cfg.Enabled || interval < time.Minute {
			interval = 5 * time.Minute
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(interval)
	}
}

func (b *extensionBridge) GetConfig() KeepaliveConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

func (b *extensionBridge) UpdateConfig(next KeepaliveConfig) ExtensionBridgeStatus {
	if next.SyncIntervalMinutes < 5 {
		next.SyncIntervalMinutes = 5
	}
	if next.SyncIntervalMinutes > 240 {
		next.SyncIntervalMinutes = 240
	}
	b.mu.Lock()
	autoSwitch := b.cfg.AutoSwitchEnabled()
	if next.AutoSwitchOnQuota != nil {
		autoSwitch = *next.AutoSwitchOnQuota
	}
	next.AutoSwitchOnQuota = BoolPtr(autoSwitch)
	intervalOrEnableChanged := b.cfg.Enabled != next.Enabled || b.cfg.SyncIntervalMinutes != next.SyncIntervalMinutes
	changed := intervalOrEnableChanged || b.cfg.AutoSwitchEnabled() != autoSwitch || b.cfg.HostWakeSupported != next.HostWakeSupported
	b.cfg = next
	if intervalOrEnableChanged {
		for _, inst := range b.instances {
			b.enqueueCommandLocked(inst, map[string]any{
				"config_updated": true,
			})
		}
	}
	b.mu.Unlock()
	if intervalOrEnableChanged {
		select {
		case b.keepaliveWakeCh <- struct{}{}:
		default:
		}
	}
	if changed {
		b.emitStatusChanged()
	}
	return b.Status()
}

func (b *extensionBridge) ClearQuotaExhausted(accountID string) {
	if accountID == "" {
		return
	}
	b.mu.Lock()
	_, existed := b.quotaExhausted[accountID]
	delete(b.quotaExhausted, accountID)
	b.mu.Unlock()
	if existed {
		b.emitStatusChanged()
	}
}

func (b *extensionBridge) SupplyQuotaFailover(supply QuotaFailoverSupply) bool {
	if supply.RequestID == "" {
		clear(supply.Credentials)
		return false
	}
	b.mu.Lock()
	ch := b.failoverWaiters[supply.RequestID]
	delete(b.failoverWaiters, supply.RequestID)
	b.mu.Unlock()
	if ch == nil {
		clear(supply.Credentials)
		return false
	}
	select {
	case ch <- supply:
		return true
	default:
		clear(supply.Credentials)
		return false
	}
}

func (b *extensionBridge) SyncAccountAnchors(list []KeepaliveAccountAnchor) {
	b.mu.Lock()
	next := make(map[string]KeepaliveAccountAnchor, len(list))
	order := make([]string, 0, len(list))
	for _, item := range list {
		if item.AccountID == "" {
			continue
		}
		if _, seen := next[item.AccountID]; !seen {
			order = append(order, item.AccountID)
		}
		next[item.AccountID] = item
	}
	b.accounts = next
	b.accountOrder = order
	for id := range b.quotaExhausted {
		if _, stillExists := next[id]; !stillExists {
			delete(b.quotaExhausted, id)
		}
	}
	b.mu.Unlock()
}

func (b *extensionBridge) upsertActiveAnchor(accountID, displayName string, rawCreds []byte) {
	b.upsertActiveAnchorWithSlot(accountID, displayName, 0, rawCreds)
}

func (b *extensionBridge) upsertActiveAnchorWithSlot(accountID, displayName string, authUser int, rawCreds []byte) {
	if accountID == "" || len(rawCreds) == 0 {
		return
	}
	anchor := core.ComputeSessionAnchor(rawCreds)
	if anchor == "" {
		return
	}
	b.mu.Lock()
	prev, existed := b.accounts[accountID]
	prev.AccountID = accountID
	if displayName != "" {
		prev.DisplayName = displayName
	}
	if authUser >= 0 {
		prev.AuthUser = authUser
	}
	prev.SessionAnchor = anchor
	prev.Active = true
	prev.Enabled = BoolPtr(true)
	for id, entry := range b.accounts {
		if id != accountID && entry.Active {
			entry.Active = false
			b.accounts[id] = entry
		}
	}
	b.accounts[accountID] = prev
	if !existed {
		b.accountOrder = append(b.accountOrder, accountID)
	}
	b.mu.Unlock()
}

func (b *extensionBridge) IsConnected() bool {
	return b.Status().Connected
}

func (b *extensionBridge) Status() ExtensionBridgeStatus {
	now := time.Now()
	b.mu.Lock()
	instances := make([]ExtensionInstanceSnapshot, 0, len(b.instances))
	connectedCount := 0
	for _, inst := range b.instances {
		online := inst.isOnlineAt(now)
		if online {
			connectedCount++
		}
		var lastSeenMs int64
		if !inst.lastSeen.IsZero() {
			lastSeenMs = inst.lastSeen.UnixMilli()
		}
		instances = append(instances, ExtensionInstanceSnapshot{
			InstanceID:       inst.instanceID,
			BrowserHint:      inst.browserHint,
			BrowserLabel:     inst.browserLabel,
			ExtensionVersion: inst.extensionVersion,
			Connected:        online,
			LastSeenMs:       lastSeenMs,
			LastSyncMs:       inst.lastSyncMs,
		})
	}
	cfg := b.cfg
	lastSyncMs := b.lastSyncMs
	lastSummary := b.lastSyncSummary
	var exhaustedIDs []string
	for _, id := range b.accountOrder {
		if b.quotaExhausted[id] {
			exhaustedIDs = append(exhaustedIDs, id)
		}
	}
	b.mu.Unlock()

	sort.Slice(instances, func(i, j int) bool {
		// Sort connected Firefox instances first, matching Firefox-primary UX.
		if instances[i].Connected != instances[j].Connected {
			return instances[i].Connected
		}
		iFF := normalizeBrowserFamilyHint(instances[i].BrowserHint, instances[i].BrowserLabel) == "firefox"
		jFF := normalizeBrowserFamilyHint(instances[j].BrowserHint, instances[j].BrowserLabel) == "firefox"
		if iFF != jFF {
			return iFF
		}
		return instances[i].InstanceID < instances[j].InstanceID
	})

	return ExtensionBridgeStatus{
		Enabled:             cfg.Enabled,
		SyncIntervalMinutes: cfg.SyncIntervalMinutes,
		AutoSwitchOnQuota:   cfg.AutoSwitchEnabled(),
		QuotaExhaustedIds:   exhaustedIDs,
		Connected:           connectedCount > 0,
		ConnectedCount:      connectedCount,
		Instances:           instances,
		LastSyncMs:          lastSyncMs,
		LastSyncSummary:     lastSummary,
	}
}

// SyncLiveBrowsers immediately backdates lastSeen past extensionInstanceOnlineTTL
// for any zero-waiter extension instance whose normalized browser family is not
// currently open on the desktop, giving 0-second offline detection on browser close.
func (b *extensionBridge) SyncLiveBrowsers(openFamilies []string) ExtensionBridgeStatus {
	openSet := make(map[string]bool, len(openFamilies))
	for _, f := range openFamilies {
		norm := normalizeBrowserFamilyHint(f, "")
		if norm == "" {
			norm = strings.ToLower(strings.TrimSpace(f))
		}
		if norm != "" {
			openSet[norm] = true
		}
	}

	now := time.Now()
	expiredSeen := now.Add(-extensionInstanceOnlineTTL - time.Second)
	changed := false

	b.mu.Lock()
	for _, inst := range b.instances {
		if inst.activeWaiters > 0 {
			continue
		}
		fam := normalizeBrowserFamilyHint(inst.browserHint, inst.browserLabel)
		if fam != "" && openSet[fam] {
			continue
		}
		if inst.isOnlineAt(now) {
			inst.lastSeen = expiredSeen
			changed = true
		}
	}
	b.mu.Unlock()

	if changed {
		b.emitStatusChanged()
	}
	return b.Status()
}

func (b *extensionBridge) emitStatusChanged() {
	b.svc.emitEvent(ControlEvent{
		Type:        EventExtensionStatusChanged,
		TimestampMs: time.Now().UnixMilli(),
		Payload:     b.Status(),
	})
}

func (b *extensionBridge) enqueueCommandLocked(inst *extensionInstanceState, cmd map[string]any) {
	if len(inst.pendingCmds) >= 16 {
		inst.pendingCmds = inst.pendingCmds[1:]
	}
	inst.pendingCmds = append(inst.pendingCmds, cmd)
	select {
	case inst.notifyCh <- struct{}{}:
	default:
	}
}

func sortExtensionTargets(targets []*extensionInstanceState) {
	sort.Slice(targets, func(i, j int) bool {
		iFF := normalizeBrowserFamilyHint(targets[i].browserHint, targets[i].browserLabel) == "firefox"
		jFF := normalizeBrowserFamilyHint(targets[j].browserHint, targets[j].browserLabel) == "firefox"
		if iFF != jFF {
			return iFF
		}
		if !targets[i].lastSeen.Equal(targets[j].lastSeen) {
			return targets[i].lastSeen.After(targets[j].lastSeen)
		}
		return targets[i].instanceID < targets[j].instanceID
	})
}

func (b *extensionBridge) accountBrowserFamilyLocked(acc KeepaliveAccountAnchor) string {
	if fam := normalizeBrowserFamilyHint("", acc.OwnerBrowserLabel); fam != "" {
		return fam
	}
	if acc.OwnerInstanceID != "" {
		if inst, ok := b.instances[acc.OwnerInstanceID]; ok && inst != nil {
			if fam := normalizeBrowserFamilyHint(inst.browserHint, inst.browserLabel); fam != "" {
				return fam
			}
		}
	}
	return ""
}

func (b *extensionBridge) selectRefreshTargetsLocked(now time.Time, accountID string) []*extensionInstanceState {
	var targets []*extensionInstanceState

	if accountID != "" {
		if acc, hasAcc := b.accounts[accountID]; hasAcc && (acc.OwnerInstanceID != "" || acc.OwnerBrowserLabel != "") {
			if acc.OwnerInstanceID != "" {
				if inst, ok := b.instances[acc.OwnerInstanceID]; ok && inst.isOnlineAt(now) {
					return []*extensionInstanceState{inst}
				}
			}
			if ownerFam := b.accountBrowserFamilyLocked(acc); ownerFam != "" {
				for _, inst := range b.instances {
					if inst.isOnlineAt(now) && normalizeBrowserFamilyHint(inst.browserHint, inst.browserLabel) == ownerFam {
						targets = append(targets, inst)
					}
				}
				sortExtensionTargets(targets)
			}
			return targets
		}
	} else {
		collectBindings := func(onlyEnabled bool) (bool, map[string]bool, map[string]bool) {
			hasExplicit := false
			boundInst := make(map[string]bool)
			reqFams := make(map[string]bool)
			for _, id := range b.accountOrder {
				acc := b.accounts[id]
				if onlyEnabled && !acc.IsEnabled() {
					continue
				}
				if acc.OwnerInstanceID != "" || acc.OwnerBrowserLabel != "" {
					hasExplicit = true
					if acc.OwnerInstanceID != "" {
						boundInst[acc.OwnerInstanceID] = true
					}
					if fam := b.accountBrowserFamilyLocked(acc); fam != "" {
						reqFams[fam] = true
					}
				}
			}
			return hasExplicit, boundInst, reqFams
		}

		hasExplicitBindings, boundInstances, requiredFamilies := collectBindings(true)
		if !hasExplicitBindings {
			hasExplicitBindings, boundInstances, requiredFamilies = collectBindings(false)
		}
		if hasExplicitBindings {
			for _, inst := range b.instances {
				if !inst.isOnlineAt(now) {
					continue
				}
				fam := normalizeBrowserFamilyHint(inst.browserHint, inst.browserLabel)
				if boundInstances[inst.instanceID] || (fam != "" && requiredFamilies[fam]) {
					targets = append(targets, inst)
				}
			}
			sortExtensionTargets(targets)
			return targets
		}
	}

	for _, inst := range b.instances {
		if inst.isOnlineAt(now) {
			targets = append(targets, inst)
		}
	}
	sortExtensionTargets(targets)
	return targets
}

func (b *extensionBridge) hasOnlineTargetForAccount(accountID string) bool {
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.selectRefreshTargetsLocked(now, accountID)) > 0
}

func (b *extensionBridge) areWakeTargetsOnline(accountID string, requiredFamilies []string) bool {
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()

	onlineFamilies := make(map[string]bool, len(b.instances))
	onlineInstances := make(map[string]bool, len(b.instances))
	for _, inst := range b.instances {
		if !inst.isOnlineAt(now) {
			continue
		}
		onlineInstances[inst.instanceID] = true
		if fam := normalizeBrowserFamilyHint(inst.browserHint, inst.browserLabel); fam != "" {
			onlineFamilies[fam] = true
		}
	}

	if accountID != "" {
		acc, ok := b.accounts[accountID]
		if !ok {
			return false
		}
		if acc.OwnerInstanceID != "" && onlineInstances[acc.OwnerInstanceID] {
			return true
		}
		if fam := b.accountBrowserFamilyLocked(acc); fam != "" && onlineFamilies[fam] {
			return true
		}
		if len(requiredFamilies) > 0 {
			for _, f := range requiredFamilies {
				if !onlineFamilies[f] {
					return false
				}
			}
			return true
		}
		return false
	}

	if len(requiredFamilies) == 0 {
		return len(onlineInstances) > 0
	}
	for _, f := range requiredFamilies {
		if !onlineFamilies[f] {
			return false
		}
	}
	return true
}

func (b *extensionBridge) requestHostBrowserWakeIfBound(ctx context.Context, accountID string, reason string) bool {
	if b == nil || b.svc == nil || !b.GetConfig().HostWakeSupported {
		return false
	}

	now := time.Now()
	b.mu.Lock()
	onlineFamilies := make(map[string]bool, len(b.instances))
	onlineInstances := make(map[string]bool, len(b.instances))
	for _, inst := range b.instances {
		if !inst.isOnlineAt(now) {
			continue
		}
		onlineInstances[inst.instanceID] = true
		if fam := normalizeBrowserFamilyHint(inst.browserHint, inst.browserLabel); fam != "" {
			onlineFamilies[fam] = true
		}
	}

	missingFamilies := make([]string, 0, 2)
	var payload map[string]any

	if accountID != "" {
		acc, ok := b.accounts[accountID]
		if !ok || (acc.OwnerInstanceID == "" && acc.OwnerBrowserLabel == "") {
			b.mu.Unlock()
			return false
		}
		if acc.OwnerInstanceID != "" && onlineInstances[acc.OwnerInstanceID] {
			b.mu.Unlock()
			return true
		}
		fam := b.accountBrowserFamilyLocked(acc)
		if fam != "" && onlineFamilies[fam] {
			b.mu.Unlock()
			return true
		}
		if fam != "" {
			missingFamilies = append(missingFamilies, fam)
		}
		payload = map[string]any{
			"account_id":          accountID,
			"owner_instance_id":   acc.OwnerInstanceID,
			"owner_browser_label": acc.OwnerBrowserLabel,
			"browser_families":    missingFamilies,
			"reason":              reason,
		}
	} else {
		seenMissing := make(map[string]bool, 3)
		for _, id := range b.accountOrder {
			acc := b.accounts[id]
			if !acc.IsEnabled() {
				continue
			}
			if acc.OwnerInstanceID == "" && acc.OwnerBrowserLabel == "" {
				continue
			}
			if acc.OwnerInstanceID != "" && onlineInstances[acc.OwnerInstanceID] {
				continue
			}
			fam := b.accountBrowserFamilyLocked(acc)
			if fam != "" && !onlineFamilies[fam] && !seenMissing[fam] {
				seenMissing[fam] = true
				missingFamilies = append(missingFamilies, fam)
			}
		}
		if len(missingFamilies) == 0 {
			b.mu.Unlock()
			return false
		}
		payload = map[string]any{
			"account_id":          "",
			"owner_browser_label": "",
			"browser_families":    missingFamilies,
			"reason":              reason,
		}
	}

	timeout := b.wakeWaitTimeout
	if timeout <= 0 {
		timeout = defaultBrowserWakeWaitTimeout
	}
	pollInterval := b.wakePollInterval
	if pollInterval <= 0 {
		pollInterval = defaultBrowserWakePollInterval
	}
	b.mu.Unlock()

	b.svc.emitEvent(ControlEvent{
		Type:        EventExtensionWakeBrowserRequested,
		TimestampMs: time.Now().UnixMilli(),
		Payload:     payload,
	})

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		if b.areWakeTargetsOnline(accountID, missingFamilies) {
			return true
		}
		select {
		case <-waitCtx.Done():
			return b.areWakeTargetsOnline(accountID, missingFamilies)
		case <-b.svc.lifetime.Done():
			return false
		case <-ticker.C:
		}
	}
}

type extensionTargetDispatch struct {
	reqID  string
	waiter *pendingRefreshWaiter
}

// TriggerImportAll asks all currently connected browser extensions (or strictly
// matching preferredBrowserHint when specified) to silently push all logged-in
// Google AI Studio cookie stores to the companion, aggregating results across browsers.
func (b *extensionBridge) TriggerImportAll(ctx context.Context, preferredBrowserHint ...string) (map[string]any, error) {
	rawPref := ""
	if len(preferredBrowserHint) > 0 {
		rawPref = strings.TrimSpace(preferredBrowserHint[0])
	}
	targetFamily := normalizeBrowserFamilyHint(rawPref, "")

	now := time.Now()
	b.mu.Lock()
	var targets []*extensionInstanceState
	for _, inst := range b.instances {
		if !inst.isOnlineAt(now) {
			continue
		}
		if rawPref != "" {
			if inst.instanceID == rawPref {
				targets = append(targets, inst)
				continue
			}
			if targetFamily == "" || normalizeBrowserFamilyHint(inst.browserHint, inst.browserLabel) != targetFamily {
				continue
			}
		}
		targets = append(targets, inst)
	}
	sortExtensionTargets(targets)
	if len(targets) == 0 {
		b.mu.Unlock()
		if rawPref != "" {
			return map[string]any{
				"ok":    false,
				"error": "未检测到对应浏览器的在线保活扩展，请确认该浏览器已安装并启用保活扩展。",
			}, nil
		}
		return map[string]any{
			"ok":    false,
			"error": "未检测到在线的 Firefox 或 Chrome/Edge 保活扩展，请先打开已安装扩展的浏览器。",
		}, nil
	}

	dispatches := make([]extensionTargetDispatch, 0, len(targets))
	for _, inst := range targets {
		reqID := newExtensionRequestID()
		waiter := &pendingRefreshWaiter{doneCh: make(chan extensionRefreshOutcome, 1)}
		b.waiters[reqID] = waiter
		b.enqueueCommandLocked(inst, map[string]any{
			"refresh_requested": true,
			"mode":              "import_all",
			"reason":            "desktop_ui_import",
			"request_id":        reqID,
		})
		dispatches = append(dispatches, extensionTargetDispatch{reqID: reqID, waiter: waiter})
	}
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		for _, d := range dispatches {
			delete(b.waiters, d.reqID)
		}
		b.mu.Unlock()
	}()

	var outcomes []extensionRefreshOutcome
	timedOut := false
	for i, d := range dispatches {
		select {
		case outcome := <-d.waiter.doneCh:
			outcomes = append(outcomes, outcome)
		case <-ctx.Done():
			timedOut = true
			for _, rem := range dispatches[i+1:] {
				select {
				case outcome := <-rem.waiter.doneCh:
					outcomes = append(outcomes, outcome)
				default:
				}
			}
		}
		if timedOut {
			break
		}
	}

	if len(outcomes) == 0 {
		return map[string]any{
			"ok":    false,
			"error": "等待浏览器扩展响应超时，请确认浏览器已登录 Google AI Studio。",
		}, nil
	}

	okBrowsers := 0
	totalUpdated := 0
	allNeedsLogin := true
	firstOKSummary := ""
	firstNonLoginErr := ""
	firstErr := ""

	for _, o := range outcomes {
		if o.ok {
			okBrowsers++
			totalUpdated += o.updatedCount
			allNeedsLogin = false
			if firstOKSummary == "" && o.errMessage != "" {
				firstOKSummary = o.errMessage
			}
			continue
		}
		if !o.needsLogin {
			allNeedsLogin = false
			if firstNonLoginErr == "" && o.errMessage != "" {
				firstNonLoginErr = o.errMessage
			}
		}
		if firstErr == "" && o.errMessage != "" {
			firstErr = o.errMessage
		}
	}

	if okBrowsers > 0 {
		summary := firstOKSummary
		if okBrowsers > 1 {
			summary = "已从 " + strconv.Itoa(okBrowsers) + " 个浏览器自动识别并导入/同步 " + strconv.Itoa(totalUpdated) + " 个子账号"
			b.mu.Lock()
			b.lastSyncSummary = summary
			b.mu.Unlock()
			b.emitStatusChanged()
		}
		return map[string]any{
			"ok":            true,
			"updated_count": totalUpdated,
			"needs_login":   false,
			"error":         summary,
		}, nil
	}

	if timedOut {
		return map[string]any{
			"ok":    false,
			"error": "等待浏览器扩展响应超时，请确认浏览器已登录 Google AI Studio。",
		}, nil
	}

	errMsg := firstNonLoginErr
	if errMsg == "" {
		errMsg = firstErr
	}
	if errMsg == "" {
		errMsg = "未读取到已登录的 Google AI Studio Cookie"
	}
	return map[string]any{
		"ok":            false,
		"updated_count": 0,
		"needs_login":   allNeedsLogin,
		"error":         errMsg,
	}, nil
}

// RequestRefresh dispatches a zero-tab silent refresh command strictly to the
// owner browser instance/family when bound (never falling back across browser
// families) and waits for the extension(s) to push updated cookies or report needs_login.
func (b *extensionBridge) RequestRefresh(
	ctx context.Context,
	accountID string,
	silentFetch bool,
	reason string,
) (extensionRefreshOutcome, error) {
	now := time.Now()
	b.mu.Lock()
	targets := b.selectRefreshTargetsLocked(now, accountID)
	if len(targets) == 0 {
		b.mu.Unlock()
		return extensionRefreshOutcome{ok: false, errMessage: "extension_offline"}, nil
	}
	dispatches := make([]extensionTargetDispatch, 0, len(targets))
	for _, inst := range targets {
		reqID := newExtensionRequestID()
		waiter := &pendingRefreshWaiter{doneCh: make(chan extensionRefreshOutcome, 1)}
		b.waiters[reqID] = waiter
		b.enqueueCommandLocked(inst, map[string]any{
			"refresh_requested": true,
			"silent_fetch":      silentFetch,
			"force_tab":         false, // Strictly zero web pages opened
			"reason":            reason,
			"request_id":        reqID,
		})
		dispatches = append(dispatches, extensionTargetDispatch{reqID: reqID, waiter: waiter})
	}
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		for _, d := range dispatches {
			delete(b.waiters, d.reqID)
		}
		b.mu.Unlock()
	}()

	var outcomes []extensionRefreshOutcome
	timedOut := false
	for i, d := range dispatches {
		select {
		case outcome := <-d.waiter.doneCh:
			outcomes = append(outcomes, outcome)
		case <-ctx.Done():
			timedOut = true
			for _, rem := range dispatches[i+1:] {
				select {
				case outcome := <-rem.waiter.doneCh:
					outcomes = append(outcomes, outcome)
				default:
				}
			}
		}
		if timedOut {
			break
		}
	}

	anyOK := false
	totalUpdated := 0
	anyChanged := false
	allNeedsLogin := len(outcomes) > 0
	firstErr := ""
	for _, o := range outcomes {
		if o.ok {
			anyOK = true
			totalUpdated += o.updatedCount
			if o.changed {
				anyChanged = true
			}
			allNeedsLogin = false
		} else {
			if !o.needsLogin {
				allNeedsLogin = false
			}
			if firstErr == "" && o.errMessage != "" {
				firstErr = o.errMessage
			}
		}
	}

	if anyOK {
		return extensionRefreshOutcome{
			ok:           true,
			updatedCount: totalUpdated,
			changed:      anyChanged,
		}, nil
	}
	if timedOut {
		return extensionRefreshOutcome{ok: false, errMessage: "refresh_timeout"}, ctx.Err()
	}
	return extensionRefreshOutcome{
		ok:         false,
		needsLogin: allNeedsLogin,
		errMessage: firstErr,
	}, nil
}

// tryRecoverExpiredSession runs the two-stage single-flight zero-tab 401 session
// recovery before AIS Companion marks an active account as expired.
func (s *Service) tryRecoverExpiredSession(ctx context.Context, bound *accountBinding) bool {
	if s.extBridge == nil || bound == nil || !bound.runtime.Online() {
		return false
	}
	b := s.extBridge

	b.recoveryMu.Lock()
	defer b.recoveryMu.Unlock()

	// If another concurrent request already refreshed this binding or switched it, verify state.
	acctID := bound.accountID
	now := time.Now()

	b.mu.Lock()
	if until, tripped := b.needsLoginUntil[acctID]; tripped && now.Before(until) {
		b.mu.Unlock()
		return false
	}
	canStage1 := now.Sub(b.lastStage1At[acctID]) >= stage1RecoveryCooldown
	canStage2 := now.Sub(b.lastStage2At[acctID]) >= stage2RecoveryCooldown
	b.mu.Unlock()

	if !canStage1 && !canStage2 {
		return false
	}

	if !b.hasOnlineTargetForAccount(acctID) {
		if cfg := b.GetConfig(); cfg.Enabled && cfg.HostWakeSupported {
			_ = b.requestHostBrowserWakeIfBound(ctx, acctID, "recover_401")
		}
		if !b.hasOnlineTargetForAccount(acctID) {
			return false
		}
	}

	// Stage 1: Zero Google network traffic - pull latest cookies already present in Firefox/Chrome CookieStore.
	if canStage1 {
		b.mu.Lock()
		b.lastStage1At[acctID] = time.Now()
		b.mu.Unlock()

		s1Ctx, cancel1 := context.WithTimeout(ctx, 10*time.Second)
		res1, _ := b.RequestRefresh(s1Ctx, acctID, false, "recover_401_stage1_local")
		cancel1()

		if res1.needsLogin {
			b.mu.Lock()
			b.needsLoginUntil[acctID] = time.Now().Add(needsLoginCircuitDuration)
			b.mu.Unlock()
			return false
		}
		if res1.ok && res1.changed && res1.updatedCount > 0 {
			return s.reloadBoundWorkerAfterCookieRefresh(ctx, bound)
		}
	}

	// Stage 2: Zero-tab background fetch inside the real browser extension to trigger Google Set-Cookie rotation.
	if canStage2 {
		b.mu.Lock()
		b.lastStage2At[acctID] = time.Now()
		b.mu.Unlock()

		s2Ctx, cancel2 := context.WithTimeout(ctx, 20*time.Second)
		res2, _ := b.RequestRefresh(s2Ctx, acctID, true, "recover_401_stage2_silent_fetch")
		cancel2()

		if res2.needsLogin {
			b.mu.Lock()
			b.needsLoginUntil[acctID] = time.Now().Add(needsLoginCircuitDuration)
			b.mu.Unlock()
			return false
		}
		if res2.ok && res2.updatedCount > 0 {
			return s.reloadBoundWorkerAfterCookieRefresh(ctx, bound)
		}
	}

	return false
}

func (s *Service) reloadBoundWorkerAfterCookieRefresh(ctx context.Context, bound *accountBinding) bool {
	if bound == nil || bound.ctx.Err() != nil {
		return false
	}
	// Trigger a worker page reload on the newly updated in-memory StorageState so WAA proof headers
	// and SAPISIDHASH match the freshly rotated session cookies.
	reloadCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	nextState, err := bound.runtime.Refresh(reloadCtx)
	if err == nil && nextState == core.AccountOnlineReady {
		models := bound.runtime.Models()
		if len(models) > 0 {
			bound.setModels(models)
		}
		return true
	}
	return false
}

// --- HTTP Guard & Handlers for /companion/extension/* ---

func isDirectLoopbackRequest(r *http.Request) bool {
	for _, fwd := range []string{
		"X-Forwarded-For",
		"X-Real-Ip",
		"Forwarded",
		"Cf-Connecting-Ip",
		"X-Forwarded-Host",
	} {
		if len(r.Header.Values(fwd)) != 0 {
			return false
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

func isAllowedLocalHostHeader(hostHeader string, listenPort int) bool {
	portStr := strconv.Itoa(listenPort)
	h := strings.ToLower(strings.TrimSpace(hostHeader))
	return h == "127.0.0.1:"+portStr || h == "localhost:"+portStr || h == "[::1]:"+portStr
}

var firefoxOrigin = regexp.MustCompile("^moz-extension://[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

func isAllowedExtensionOrigin(origin string) bool {
	norm := strings.ToLower(strings.TrimSpace(origin))
	if norm == "" {
		return false
	}
	if norm == officialChromeExtensionOrigin {
		return true
	}
	return firefoxOrigin.MatchString(norm)
}

func (s *Service) serveExtensionHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Add("Vary", "Origin")

	if !isDirectLoopbackRequest(r) || !isAllowedLocalHostHeader(r.Host, s.Port()) {
		writeError(w, http.StatusForbidden, "loopback_only", "Extension bridge is strictly restricted to local 127.0.0.1 loopback.")
		return
	}

	origin := strings.TrimSpace(r.Header.Get("Origin"))
	// Browser MV3 background fetches either attach moz-extension:// / chrome-extension:// Origin,
	// or omit Origin on same-host GETs while carrying X-AIS-Extension header (never http:// or https:// web pages!).
	if origin != "" {
		if !isAllowedExtensionOrigin(origin) {
			writeError(w, http.StatusForbidden, "extension_origin_forbidden", "Only the companion browser extension may access this endpoint.")
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-AIS-Extension")
		w.Header().Set("Access-Control-Max-Age", "600")
	} else {
		secSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
		if secSite == "cross-site" || r.Header.Get("X-AIS-Extension") != "1" {
			writeError(w, http.StatusForbidden, "extension_header_required", "Only the companion browser extension may access this endpoint.")
			return
		}
	}

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if s.extBridge == nil {
		writeError(w, http.StatusServiceUnavailable, "bridge_unavailable", "Extension bridge not initialized.")
		return
	}

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/companion/extension/config":
		s.extBridge.handleConfig(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/companion/extension/wait":
		s.extBridge.handleWait(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/companion/extension/sync":
		s.extBridge.handleSync(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/companion/extension/import-all":
		s.extBridge.handleImportAll(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/companion/extension/report":
		s.extBridge.handleReport(w, r)
	default:
		writeError(w, http.StatusNotFound, "not_found", "Unknown extension endpoint.")
	}
}

func (b *extensionBridge) touchInstanceLocked(instanceID, browserHint, browserLabel, version, callerOrigin string) (*extensionInstanceState, bool) {
	if instanceID == "" {
		instanceID = "br_default"
	}
	if len(instanceID) > 48 {
		instanceID = instanceID[:48]
	}
	inst, exists := b.instances[instanceID]
	wasOnline := false
	now := time.Now()
	if !exists {
		if len(b.instances) >= 64 {
			for id, old := range b.instances {
				if old.activeWaiters == 0 && now.Sub(old.lastSeen) > extensionInstanceOnlineTTL {
					delete(b.instances, id)
				}
			}
			if len(b.instances) >= 64 {
				return nil, false
			}
		}
		inst = &extensionInstanceState{
			instanceID:   instanceID,
			callerOrigin: callerOrigin,
			notifyCh:     make(chan struct{}, 1),
		}
		b.instances[instanceID] = inst
	} else {
		wasOnline = inst.isOnlineAt(now)
		if inst.callerOrigin != "" && callerOrigin != "" && inst.callerOrigin != callerOrigin {
			// Prevent cross-extension instance_id hijacking
			return nil, false
		}
		if inst.callerOrigin == "" && callerOrigin != "" {
			inst.callerOrigin = callerOrigin
		}
	}
	if browserHint != "" {
		inst.browserHint = browserHint
	}
	if browserLabel != "" {
		inst.browserLabel = browserLabel
	}
	if version != "" {
		inst.extensionVersion = version
	}
	inst.lastSeen = now
	return inst, !wasOnline
}

func (b *extensionBridge) handleConfig(w http.ResponseWriter, _ *http.Request) {
	cfg := b.GetConfig()
	_ = writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"config": map[string]any{
			"enabled":                    cfg.Enabled,
			"extension_interval_minutes": cfg.SyncIntervalMinutes,
		},
	})
}

func (b *extensionBridge) handleWait(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	instanceID := strings.TrimSpace(q.Get("instance_id"))
	browserHint := strings.TrimSpace(q.Get("browser"))
	browserLabel := strings.TrimSpace(q.Get("browser_label"))
	version := strings.TrimSpace(q.Get("version"))
	timeoutSec, _ := strconv.Atoi(q.Get("timeout"))
	if timeoutSec < 5 || timeoutSec > 30 {
		timeoutSec = 25
	}
	callerOrigin := strings.ToLower(strings.TrimSpace(r.Header.Get("Origin")))

	b.mu.Lock()
	inst, newlyOnline := b.touchInstanceLocked(instanceID, browserHint, browserLabel, version, callerOrigin)
	if inst == nil {
		b.mu.Unlock()
		writeError(w, http.StatusForbidden, "extension_instance_mismatch", "Instance ID already bound to another extension origin.")
		return
	}
	if len(inst.pendingCmds) > 0 {
		cmd := inst.pendingCmds[0]
		inst.pendingCmds = inst.pendingCmds[1:]
		b.mu.Unlock()
		if newlyOnline {
			b.emitStatusChanged()
		}
		_ = writeJSON(w, http.StatusOK, cmd)
		return
	}
	inst.activeWaiters++
	notifyCh := inst.notifyCh
	b.mu.Unlock()

	if newlyOnline {
		b.emitStatusChanged()
	}

	defer func() {
		b.mu.Lock()
		inst.activeWaiters--
		inst.lastSeen = time.Now()
		b.mu.Unlock()
	}()

	timer := time.NewTimer(time.Duration(timeoutSec) * time.Second)
	defer timer.Stop()

	select {
	case <-notifyCh:
		b.mu.Lock()
		var cmd map[string]any
		if len(inst.pendingCmds) > 0 {
			cmd = inst.pendingCmds[0]
			inst.pendingCmds = inst.pendingCmds[1:]
		}
		b.mu.Unlock()
		if cmd == nil {
			cmd = map[string]any{"noop": true}
		}
		_ = writeJSON(w, http.StatusOK, cmd)
	case <-timer.C:
		_ = writeJSON(w, http.StatusOK, map[string]any{"noop": true})
	case <-r.Context().Done():
	case <-b.svc.lifetime.Done():
		_ = writeJSON(w, http.StatusOK, map[string]any{"noop": true})
	}
}

func (b *extensionBridge) handleSync(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, core.MaxAccountBytes*2+1))
	defer clear(body)
	if len(body) > core.MaxAccountBytes*2 {
		writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Extension payload too large.")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Failed to read sync payload.")
		return
	}

	var payload struct {
		Cookies          []core.ExtensionCookieItem `json:"cookies"`
		Reason           string                     `json:"reason"`
		RequestID        string                     `json:"request_id"`
		ExtensionVersion string                     `json:"extension_version"`
		BrowserHint      string                     `json:"browser_hint"`
		InstanceID       string                     `json:"instance_id"`
		BrowserLabel     string                     `json:"browser_label"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "Invalid extension sync JSON.")
		return
	}

	normalizedJSON, anchor, deviceBound, ok := core.NormalizeExtensionCookies(payload.Cookies)
	if !ok || anchor == "" {
		b.finishWaiter(payload.RequestID, extensionRefreshOutcome{
			ok:         false,
			needsLogin: true,
			errMessage: "浏览器未检测到有效的 Google 登录 Cookie",
		})
		_ = writeJSON(w, http.StatusOK, map[string]any{
			"ok":            false,
			"updated_count": 0,
			"message":       "未检测到有效的 Google AI Studio 登录 Cookie",
		})
		return
	}
	defer clear(normalizedJSON)

	fp := core.ComputeCookieFingerprint(payload.Cookies)
	callerOrigin := strings.ToLower(strings.TrimSpace(r.Header.Get("Origin")))
	nowMs := time.Now().UnixMilli()

	b.mu.Lock()
	inst, _ := b.touchInstanceLocked(payload.InstanceID, payload.BrowserHint, payload.BrowserLabel, payload.ExtensionVersion, callerOrigin)
	if inst == nil {
		b.mu.Unlock()
		writeError(w, http.StatusForbidden, "extension_instance_mismatch", "Extension instance rejected.")
		return
	}
	inst.lastSyncMs = nowMs
	changed := b.fingerprints[anchor] != fp

	// Strictly update-only: match existing saved accounts by sessionAnchor (including
	// disabled/paused accounts so they keep receiving silent background Cookie renewals).
	var matched []KeepaliveAccountAnchor
	for _, acc := range b.accounts {
		if acc.SessionAnchor != "" && acc.SessionAnchor == anchor {
			acc.OwnerInstanceID = payload.InstanceID
			acc.OwnerBrowserLabel = payload.BrowserLabel
			b.accounts[acc.AccountID] = acc
			matched = append(matched, acc)
		}
	}
	if len(matched) > 0 {
		b.fingerprints[anchor] = fp
	}
	b.mu.Unlock()

	if len(matched) == 0 {
		b.finishWaiter(payload.RequestID, extensionRefreshOutcome{
			ok:           true,
			updatedCount: 0,
			changed:      false,
		})
		_ = writeJSON(w, http.StatusOK, map[string]any{
			"ok":                true,
			"updated_count":     0,
			"skipped_unmatched": true,
			"reason":            "no_matching_account",
			"message":           "该浏览器账号尚未导入 AIS 本地伴侣",
		})
		return
	}

	credsB64 := base64.StdEncoding.EncodeToString(normalizedJSON)
	matchedList := make([]map[string]any, 0, len(matched))
	for _, acc := range matched {
		b.mu.Lock()
		delete(b.needsLoginUntil, acc.AccountID)
		b.mu.Unlock()

		// Hot-update in-memory active runtime if this account is currently active!
		b.svc.hotUpdateActiveAccountCookies(acc.AccountID, acc.DisplayName, normalizedJSON, deviceBound)

		// Notify C# ManagedAccountVault over private stdout IPC to persist updated DPAPI file!
		b.svc.emitEvent(ControlEvent{
			Type:        EventExtensionCookiesSynced,
			TimestampMs: nowMs,
			Payload: map[string]any{
				"account_id":         acc.AccountID,
				"credentials_base64": credsB64,
				"session_anchor":     anchor,
				"device_bound":       deviceBound,
				"instance_id":        payload.InstanceID,
				"browser_label":      payload.BrowserLabel,
				"synced_at_ms":       nowMs,
			},
		})
		matchedList = append(matchedList, map[string]any{
			"id":   acc.AccountID,
			"name": acc.DisplayName,
		})
	}

	b.mu.Lock()
	b.lastSyncMs = nowMs
	b.lastSyncSummary = "已静默同步更新 " + strconv.Itoa(len(matched)) + " 个已保存账号"
	b.mu.Unlock()
	b.emitStatusChanged()

	b.finishWaiter(payload.RequestID, extensionRefreshOutcome{
		ok:           true,
		updatedCount: len(matched),
		changed:      changed,
	})

	_ = writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"updated_count":    len(matched),
		"changed":          changed,
		"matched_accounts": matchedList,
	})
}

func (b *extensionBridge) handleImportAll(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, core.MaxAccountBytes*4+1))
	defer clear(body)
	if len(body) > core.MaxAccountBytes*4 {
		writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Extension payload too large.")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Failed to read import payload.")
		return
	}

	var payload struct {
		Stores              [][]core.ExtensionCookieItem `json:"stores"`
		StoreIDs            []string                     `json:"store_ids"`
		NamePrefix          string                       `json:"name_prefix"`
		RequestID           string                       `json:"request_id"`
		ExtensionVersion    string                       `json:"extension_version"`
		BrowserHint         string                       `json:"browser_hint"`
		InstanceID          string                       `json:"instance_id"`
		BrowserLabel        string                       `json:"browser_label"`
		EmailsMap           map[string]string            `json:"emails_map"`
		EmailsMapStoreIndex *int                         `json:"emails_map_store_index"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "Invalid import-all JSON.")
		return
	}

	callerOrigin := strings.ToLower(strings.TrimSpace(r.Header.Get("Origin")))
	nowMs := time.Now().UnixMilli()
	b.mu.Lock()
	inst, _ := b.touchInstanceLocked(payload.InstanceID, payload.BrowserHint, payload.BrowserLabel, payload.ExtensionVersion, callerOrigin)
	if inst == nil {
		b.mu.Unlock()
		writeError(w, http.StatusForbidden, "extension_instance_mismatch", "Extension instance rejected.")
		return
	}
	inst.lastSyncMs = nowMs
	b.mu.Unlock()

	customPrefix := strings.TrimSpace(payload.NamePrefix)
	defaultLabel := strings.TrimSpace(payload.BrowserLabel)
	if defaultLabel == "" {
		defaultLabel = "Firefox 账号"
	}

	probeBaseOpts := b.currentProbeOptions()
	seenAnchors := make(map[string]struct{})
	var itemsToImport []map[string]any
	totalSkipped403 := 0
	probeDegraded := false

	for idx, storeCookies := range payload.Stores {
		normBytes, anchor, deviceBound, ok := core.NormalizeExtensionCookies(storeCookies)
		if !ok || anchor == "" {
			continue
		}
		if _, dup := seenAnchors[anchor]; dup {
			clear(normBytes)
			continue
		}
		seenAnchors[anchor] = struct{}{}

		var storeEmails map[string]string
		targetStoreIdx := 0
		if payload.EmailsMapStoreIndex != nil {
			targetStoreIdx = *payload.EmailsMapStoreIndex
		}
		if payload.EmailsMap != nil && idx == targetStoreIdx {
			storeEmails = payload.EmailsMap
		}

		pOpts := probeBaseOpts
		pOpts.FallbackEmailsMap = storeEmails
		probeCtx, cancelProbe := context.WithTimeout(r.Context(), 22*time.Second)
		probed, probeErr := core.ProbeGoogleSubAccounts(probeCtx, normBytes, pOpts)
		cancelProbe()

		credsB64 := base64.StdEncoding.EncodeToString(normBytes)
		totalSkipped403 += probed.Skipped403

		if probeErr == nil && len(probed.SubAccounts) > 0 {
			for _, sub := range probed.SubAccounts {
				displayName := formatProbedDisplayName(sub, customPrefix, defaultLabel, len(probed.SubAccounts), len(payload.Stores), idx)
				itemsToImport = append(itemsToImport, map[string]any{
					"display_name":       displayName,
					"email":              sub.Email,
					"auth_user":          sub.AuthUser,
					"benefit_tier":       formatBenefitTierBadge(sub.BenefitTier, sub.IsTrial),
					"credentials_base64": credsB64,
					"session_anchor":     anchor,
					"device_bound":       deviceBound,
					"instance_id":        payload.InstanceID,
					"browser_label":      payload.BrowserLabel,
				})
			}
		} else if !probed.ProbeReachable {
			// Network/proxy temporarily unreachable during import: degrade gracefully to u/0 so credentials are not lost.
			probeDegraded = true
			fallbackEmail := ""
			if storeEmails != nil {
				fallbackEmail = strings.ToLower(strings.TrimSpace(storeEmails["0"]))
			}
			displayName := fallbackEmail
			if displayName == "" {
				base := customPrefix
				if base == "" {
					base = defaultLabel
				}
				if len(payload.Stores) > 1 {
					displayName = base + " #" + strconv.Itoa(idx+1)
				} else {
					displayName = base
				}
			} else if customPrefix != "" && !strings.EqualFold(customPrefix, defaultLabel) {
				displayName = customPrefix + " (" + fallbackEmail + ")"
			}
			itemsToImport = append(itemsToImport, map[string]any{
				"display_name":       displayName,
				"email":              fallbackEmail,
				"auth_user":          0,
				"benefit_tier":       "Free",
				"credentials_base64": credsB64,
				"session_anchor":     anchor,
				"device_bound":       deviceBound,
				"instance_id":        payload.InstanceID,
				"browser_label":      payload.BrowserLabel,
			})
		}
		clear(normBytes)
	}

	if len(itemsToImport) == 0 {
		errMsg := "未读取到已登录的 Google AI Studio Cookie"
		if totalSkipped403 > 0 {
			errMsg = "检测到 Google 登录，但全部子账号均未开通 AI Studio 权限（HTTP 403 已自动跳过）"
		}
		b.finishWaiter(payload.RequestID, extensionRefreshOutcome{
			ok:         false,
			needsLogin: totalSkipped403 == 0,
			errMessage: errMsg,
		})
		_ = writeJSON(w, http.StatusOK, map[string]any{
			"ok":             false,
			"imported_count": 0,
			"message":        errMsg,
		})
		return
	}

	// Push to C# ManagedAccountVault to create or update by email / (session_anchor, auth_user) in DPAPI storage!
	b.svc.emitEvent(ControlEvent{
		Type:        EventExtensionImportAccounts,
		TimestampMs: nowMs,
		Payload: map[string]any{
			"accounts":      itemsToImport,
			"instance_id":   payload.InstanceID,
			"browser_label": payload.BrowserLabel,
			"imported_at":   nowMs,
		},
	})

	summary := "已从浏览器自动识别并导入/同步 " + strconv.Itoa(len(itemsToImport)) + " 个子账号"
	if totalSkipped403 > 0 {
		summary += "（已跳过 " + strconv.Itoa(totalSkipped403) + " 个无 AI Studio 权限子号）"
	}
	if probeDegraded {
		summary += "（当前代理未连通，已按默认 u/0 降级保存）"
	}

	b.mu.Lock()
	b.lastSyncMs = nowMs
	b.lastSyncSummary = summary
	b.mu.Unlock()
	b.emitStatusChanged()

	b.finishWaiter(payload.RequestID, extensionRefreshOutcome{
		ok:           true,
		updatedCount: len(itemsToImport),
		changed:      true,
		errMessage:   summary,
	})

	_ = writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"imported_count": len(itemsToImport),
		"skipped_403":    totalSkipped403,
		"message":        summary,
	})
}

func (b *extensionBridge) handleReport(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024+1))
	defer clear(body)
	if len(body) > 16*1024 {
		writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Extension payload too large.")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Failed to read report.")
		return
	}
	var payload struct {
		RequestID string `json:"request_id"`
		OK        bool   `json:"ok"`
		LoggedIn  bool   `json:"logged_in"`
		Message   string `json:"message"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "Invalid extension report.")
		return
	}
	b.finishWaiter(payload.RequestID, extensionRefreshOutcome{
		ok:         payload.OK,
		needsLogin: !payload.LoggedIn,
		errMessage: payload.Message,
	})
	_ = writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (b *extensionBridge) finishWaiter(reqID string, outcome extensionRefreshOutcome) {
	if reqID == "" {
		return
	}
	b.mu.Lock()
	waiter := b.waiters[reqID]
	delete(b.waiters, reqID)
	b.mu.Unlock()
	if waiter != nil {
		select {
		case waiter.doneCh <- outcome:
		default:
		}
	}
}

// hotUpdateActiveAccountCookies refreshes the currently active online runtime's
// in-memory cookies without interrupting chats, or automatically re-activates
// an active account that had previously entered AccountExpired / reauth_required!
func (s *Service) hotUpdateActiveAccountCookies(accountID, displayName string, rawCreds []byte, deviceBound bool) {
	a := &s.account
	a.mu.Lock()
	isActive := a.accountID == accountID
	bound := a.bound
	curState := a.state
	curAuthUser := a.authUser
	if isActive {
		a.deviceBound = deviceBound
	}
	a.mu.Unlock()

	if !isActive {
		return
	}
	if bound != nil && bound.ctx.Err() == nil {
		if updater, ok := bound.runtime.(core.CookieHotUpdater); ok {
			_, _ = updater.UpdateCookies(s.lifetime, rawCreds, false)
			s.clearStaleAccountError(accountID)
			return
		}
	}
	// If the active account had previously expired (reauth_required), seamlessly bring it back online!
	if curState == core.AccountExpired || curState == core.AccountNetworkError || curState == core.AccountRuntimeError {
		credsCopy := append([]byte(nil), rawCreds...)
		go func() {
			defer clear(credsCopy)
			_, _ = s.SetActiveAccountWithSlot(accountID, displayName, curAuthUser, credsCopy, false)
		}()
	}
}

func (b *extensionBridge) currentProbeOptions() core.ProbeSubAccountsOptions {
	var opts core.ProbeSubAccountsOptions
	if b.svc != nil {
		if b.svc.ProbeEndpointsOverride != nil {
			opts = *b.svc.ProbeEndpointsOverride
		}
		if opts.ProxyURL == "" {
			if proxyURL, err := core.ResolveRuntimeProxy(b.svc.currentRuntimeConfig()); err == nil {
				opts.ProxyURL = proxyURL
			}
		}
	}
	if opts.MaxAccounts <= 0 {
		opts.MaxAccounts = 15
	}
	if opts.MaxConsecutive401 <= 0 {
		opts.MaxConsecutive401 = 2
	}
	return opts
}

func formatBenefitTierBadge(tier string, isTrial bool) string {
	clean := strings.TrimSpace(tier)
	if clean == "" {
		clean = "Free"
	}
	if isTrial && (clean == "Pro" || clean == "Ultra") {
		return clean + " (试用)"
	}
	return clean
}

func formatProbedDisplayName(sub core.ProbedSubAccount, customPrefix, defaultLabel string, subCount, storeCount, storeIdx int) string {
	email := strings.TrimSpace(sub.Email)
	hasCustom := customPrefix != "" && !strings.EqualFold(customPrefix, defaultLabel)
	if email != "" {
		if hasCustom {
			return customPrefix + " (" + email + ")"
		}
		return email
	}
	base := customPrefix
	if base == "" {
		base = defaultLabel
	}
	if storeCount > 1 {
		base = base + " #" + strconv.Itoa(storeIdx+1)
	}
	if subCount > 1 || sub.AuthUser > 0 {
		return base + " (u/" + strconv.Itoa(sub.AuthUser) + ")"
	}
	return base
}

func (s *Service) canAttemptQuotaFailover() bool {
	if s.extBridge == nil {
		return false
	}
	s.account.mu.Lock()
	activeID := s.account.accountID
	s.account.mu.Unlock()

	b := s.extBridge
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.cfg.AutoSwitchEnabled() || len(b.accountOrder) <= 1 {
		return false
	}
	for _, id := range b.accountOrder {
		acc := b.accounts[id]
		isActive := (activeID != "" && id == activeID) || (activeID == "" && acc.Active)
		if !isActive && acc.IsEnabled() {
			return true
		}
	}
	return false
}

// tryFailoverOnQuota picks the next non-exhausted saved account (skipping accounts
// that already hit 429 in this session unless all accounts are full), obtains its
// credentials via C# DPAPI IPC (or QuotaFailoverHook in tests), activates its
// runtime, and binds it for immediate transparent request retry.
func (s *Service) tryFailoverOnQuota(
	ctx context.Context,
	requestID, failedAccountID, model string,
	triedInRequest map[string]bool,
) (*accountBinding, string, bool) {
	if s.extBridge == nil {
		return nil, "", false
	}
	b := s.extBridge
	if !b.GetConfig().AutoSwitchEnabled() {
		return nil, "", false
	}

	b.failoverMu.Lock()
	defer b.failoverMu.Unlock()

	if failedAccountID != "" {
		triedInRequest[failedAccountID] = true
		b.mu.Lock()
		b.quotaExhausted[failedAccountID] = true
		b.mu.Unlock()
		b.emitStatusChanged()
	}

	for ctx.Err() == nil {
		target, found := b.pickNextFailoverCandidate(failedAccountID, triedInRequest)
		if !found {
			return nil, "", false
		}
		triedInRequest[target.AccountID] = true

		supply, ok := b.requestFailoverCredentials(ctx, failedAccountID, target)
		b.mu.Lock()
		current, present := b.accounts[target.AccountID]
		b.mu.Unlock()
		if !ok || !supply.OK || !present || !current.IsEnabled() || supply.AccountID != target.AccountID ||
			(supply.TestRuntime == nil && (len(supply.Credentials) == 0 || supply.AuthUser != current.AuthUser)) {
			clear(supply.Credentials)
			continue
		}

		dispName := supply.DisplayName
		if dispName == "" {
			dispName = target.DisplayName
		}
		var snap AccountSnapshot
		if supply.TestRuntime != nil {
			b.mu.Lock()
			for id, entry := range b.accounts {
				isTarget := id == target.AccountID
				if entry.Active != isTarget {
					entry.Active = isTarget
					b.accounts[id] = entry
				}
			}
			b.mu.Unlock()
			s.account.update.Lock()
			s.replaceAccountWithSlotLocked(target.AccountID, dispName, supply.AuthUser, core.AccountOnlineReady, supply.TestRuntime, "")
			s.account.mu.Lock()
			if failedAccountID != "" {
				if s.account.failoverReplaced == nil {
					s.account.failoverReplaced = make(map[string]bool)
				}
				s.account.failoverReplaced[failedAccountID] = true
			}
			s.account.mu.Unlock()
			s.account.update.Unlock()
			snap = s.AccountInfo()
		} else {
			snap = s.activateQuotaFailoverAccount(ctx, failedAccountID, target.AccountID, dispName, supply.AuthUser, supply.Credentials)
		}
		clear(supply.Credentials)

		if snap.State != core.AccountOnlineReady && snap.State != core.AccountMockReady {
			if snap.State == core.AccountRateLimited {
				b.mu.Lock()
				b.quotaExhausted[target.AccountID] = true
				b.mu.Unlock()
				b.emitStatusChanged()
			} else if snap.State == core.AccountExpired || snap.State == core.AccountRestricted {
				b.mu.Lock()
				if entry, exists := b.accounts[target.AccountID]; exists {
					entry.State = string(snap.State)
					b.accounts[target.AccountID] = entry
				}
				b.mu.Unlock()
			}
			failedAccountID = target.AccountID
			continue
		}

		nextBound, nextID, _, modelOK := s.inspectAccountModel(model)
		if !modelOK || nextBound == nil || !s.bindAccountForExecution(nextBound, nextID) {
			failedAccountID = target.AccountID
			continue
		}
		if s.scheduler != nil {
			s.scheduler.RebindActiveAccount(requestID, failedAccountID, nextID)
		}
		s.emitEvent(ControlEvent{
			Type: "quota_failover_activated", TimestampMs: time.Now().UnixMilli(),
			Payload: map[string]any{"account_id": nextID},
		})
		return nextBound, nextID, true
	}
	return nil, "", false
}

func (b *extensionBridge) pickNextFailoverCandidate(currentID string, triedInRequest map[string]bool) (KeepaliveAccountAnchor, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	n := len(b.accountOrder)
	if n <= 1 {
		return KeepaliveAccountAnchor{}, false
	}
	startIdx := 0
	for i, id := range b.accountOrder {
		if id == currentID {
			startIdx = (i + 1) % n
			break
		}
	}

	isEligible := func(acc KeepaliveAccountAnchor) bool {
		if acc.AccountID == "" || triedInRequest[acc.AccountID] {
			return false
		}
		if !acc.IsEnabled() {
			return false
		}
		if acc.State == string(core.AccountExpired) || acc.State == string(core.AccountRestricted) {
			return false
		}
		return true
	}

	// Pass 1: strictly skip accounts that have already hit 429 in this session.
	for step := 0; step < n; step++ {
		id := b.accountOrder[(startIdx+step)%n]
		acc := b.accounts[id]
		if isEligible(acc) && !b.quotaExhausted[id] {
			return acc, true
		}
	}

	// Keep quota marks sticky until manual re-enable or session restart.
	return KeepaliveAccountAnchor{}, false
}

func (b *extensionBridge) requestFailoverCredentials(
	ctx context.Context,
	failedAccountID string,
	target KeepaliveAccountAnchor,
) (QuotaFailoverSupply, bool) {
	if b.svc != nil && b.svc.QuotaFailoverHook != nil {
		return b.svc.QuotaFailoverHook(ctx, target.AccountID)
	}

	reqID := newExtensionRequestID()
	ch := make(chan QuotaFailoverSupply, 1)
	b.mu.Lock()
	b.failoverWaiters[reqID] = ch
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.failoverWaiters, reqID)
		b.mu.Unlock()
	}()

	b.svc.emitEvent(ControlEvent{
		Type:        EventQuotaFailoverRequested,
		TimestampMs: time.Now().UnixMilli(),
		Payload: map[string]any{
			"request_id":        reqID,
			"failed_account_id": failedAccountID,
			"target_account_id": target.AccountID,
		},
	})

	waitCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	select {
	case supply := <-ch:
		return supply, true
	case <-waitCtx.Done():
		return QuotaFailoverSupply{}, false
	}
}
