package localapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

const (
	EventAccountStateChanged  = "account_state_changed"
	EventModelStateChanged    = "model_state_changed"
	EventQueueStateChanged    = "queue_state_changed"
	EventServiceStateChanged  = "service_state_changed"
	EventConfigChanged        = "config_changed"
	EventRecoveryStateChanged = "recovery_state_changed"
	EventUpdateStateChanged   = "update_state_changed"
	EventHealthChanged        = "health_changed"
	EventOverflowResync       = "events_overflow"
)

// ControlEvent is pushed over the private owner IPC / JNI channel (never over
// the public OpenAI HTTP API) so UI layers can react to state transitions.
type ControlEvent struct {
	Seq         uint64 `json:"seq,omitempty"`
	Type        string `json:"type"`
	TimestampMs int64  `json:"timestamp_ms"`
	Payload     any    `json:"payload"`
}

// ControlRequest is the unified private owner JSON RPC envelope shared by
// Windows stdin/stdout IPC and Android JNI.
type ControlRequest struct {
	ID     string          `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// ControlResponse is the unified private owner JSON RPC response.
type ControlResponse struct {
	ID          string            `json:"id,omitempty"`
	OK          bool              `json:"ok"`
	Result      any               `json:"result,omitempty"`
	ErrorCode   string            `json:"error_code,omitempty"`
	Error       string            `json:"error,omitempty"`
	Explanation *ErrorExplanation `json:"explanation,omitempty"`
}

func (s *Service) emitEvent(evt ControlEvent) {
	s.eventMu.Lock()
	defer s.eventMu.Unlock()
	if evt.Type == EventQueueStateChanged {
		evt.Payload = s.scheduler.Snapshot()
	}
	if evt.Seq == 0 {
		evt.Seq = s.eventSeq.Add(1)
	}
	if s.onEvent != nil {
		s.onEvent(evt)
	}
}

// HandleControl executes one owner-only business command and returns a JSON
// ControlResponse. Sensitive credential bytes (when present) are wiped before
// returning.
func (s *Service) HandleControl(raw []byte) ControlResponse {
	var req ControlRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return ctrlError("", "invalid_json", "Invalid control command JSON.")
	}
	switch req.Method {
	case "service.status":
		diag := s.Diagnostics()
		return ctrlOK(req.ID, map[string]any{
			"state":            diag.State,
			"service_state":    string(diag.ServiceState),
			"version":          diag.Version,
			"base_url":         diag.BaseURL,
			"listen_port":      diag.ListenPort,
			"mode":             diag.Mode,
			"engine":           diag.Engine,
			"uptime_ms":        diag.UptimeMs,
			"account":          s.AccountInfo(),
			"queue":            s.SchedulerSnapshot(),
			"proxy":            s.ProxySnapshot(),
			"recovery":         s.RecoverySnapshot(),
			"update":           s.UpdateStatus(),
			"extension":        s.ExtensionStatus(),
			"latest_event_seq": s.eventSeq.Load(),
			"dropped_events":   s.droppedEvents.Load(),
		})

	case "service.health_check":
		var p struct {
			ProbeNetwork bool `json:"probe_network"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ctx, cancel := context.WithTimeout(s.lifetime, 5*time.Second)
		defer cancel()
		return ctrlOK(req.ID, s.HealthCheck(ctx, p.ProbeNetwork))

	case "service.recover":
		var p struct {
			Reason       string `json:"reason"`
			ForceRebuild bool   `json:"force_rebuild"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Reason == "" {
			p.Reason = "manual_recover"
		}
		return ctrlOK(req.ID, s.RecoverNow(p.Reason, p.ForceRebuild))

	case "network.changed":
		var p struct {
			Available       *bool   `json:"available"`
			Reason          string  `json:"reason"`
			SystemProxyHint *string `json:"system_proxy_hint"`
			ForceRebuild    bool    `json:"force_rebuild"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Reason == "" {
			p.Reason = "network_changed"
		}
		return ctrlOK(req.ID, s.NotifyNetworkChange(p.Reason, p.Available, p.SystemProxyHint, p.ForceRebuild))

	case "events.status":
		return ctrlOK(req.ID, s.EventStreamStatus())

	case "update.status":
		return ctrlOK(req.ID, s.UpdateStatus())

	case "update.config":
		var p struct {
			Channel            string `json:"channel"`
			AutoCheckEnabled   bool   `json:"auto_check_enabled"`
			CheckIntervalHours int    `json:"check_interval_hours"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return ctrlError(req.ID, "invalid_input", "Invalid update config JSON.")
		}
		return ctrlOK(req.ID, s.ConfigureUpdates(UpdateConfig{
			Channel:            UpdateChannel(p.Channel),
			AutoCheckEnabled:   p.AutoCheckEnabled,
			CheckIntervalHours: p.CheckIntervalHours,
		}))

	case "update.check":
		var p struct {
			Channel  string `json:"channel"`
			Platform string `json:"platform"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ctx, cancel := context.WithTimeout(s.lifetime, 25*time.Second)
		defer cancel()
		snap, err := s.CheckForUpdates(ctx, UpdateChannel(p.Channel), p.Platform)
		if err != nil {
			code := snap.ErrorCode
			if code == "" {
				code = "update_check_failed"
			}
			return ctrlError(req.ID, code, snap.Error)
		}
		return ctrlOK(req.ID, snap)

	case "update.download":
		var p struct {
			DestDir        string `json:"dest_dir"`
			URL            string `json:"url"`
			AssetName      string `json:"asset_name"`
			ExpectedSHA256 string `json:"expected_sha256"`
		}
		_ = json.Unmarshal(req.Params, &p)
		snap, err := s.StartUpdateDownload(p.DestDir, p.URL, p.AssetName, p.ExpectedSHA256)
		if err != nil {
			code := snap.ErrorCode
			if code == "" {
				code = "update_download_failed"
			}
			return ctrlError(req.ID, code, snap.Error)
		}
		return ctrlOK(req.ID, snap)

	case "update.cancel":
		return ctrlOK(req.ID, s.CancelUpdateDownload())

	case "config.get":
		return ctrlOK(req.ID, map[string]any{
			"listen_port": s.Port(),
			"base_url":    s.BaseURL(),
			"proxy":       s.ProxySnapshot(),
			"scheduler":   s.SchedulerSnapshot(),
		})

	case "config.update_port":
		var p struct {
			Port int `json:"port"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return ctrlError(req.ID, "invalid_input", "Invalid port parameter.")
		}
		if err := s.RebindPort(p.Port); err != nil {
			if errors.Is(err, ErrPortUnavailable) {
				return ctrlError(req.ID, "port_unavailable", "Target port is already in use; previous port preserved.")
			}
			return ctrlError(req.ID, "invalid_input", "Port must be between 1024 and 65535.")
		}
		return ctrlOK(req.ID, map[string]any{
			"listen_port":             s.Port(),
			"base_url":                s.BaseURL(),
			"reconfigure_client_hint": true,
		})

	case "config.validate_proxy":
		return ValidateProxyControl(req)

	case "config.update_proxy", "config.reset_proxy":
		var p struct {
			Proxy             *core.ProxyConfig `json:"proxy"`
			CredentialsBase64 string            `json:"credentials_base64,omitempty"`
			ForceCancel       bool              `json:"force_cancel,omitempty"`
		}
		if len(req.Params) != 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return ctrlError(req.ID, "proxy_config_error", "Invalid proxy configuration JSON.")
			}
		}
		proxy := core.DefaultProxyConfig()
		if req.Method == "config.update_proxy" {
			if p.Proxy == nil {
				return ctrlError(req.ID, "proxy_config_error", "Missing proxy configuration.")
			}
			proxy = *p.Proxy
		}
		var creds []byte
		if p.CredentialsBase64 != "" {
			var err error
			creds, err = base64.StdEncoding.DecodeString(p.CredentialsBase64)
			defer clear(creds)
			if err != nil {
				return ctrlError(req.ID, "invalid_input", "Invalid Base64 account credentials.")
			}
		}
		if err := core.ValidateProxyConfig(proxy); err != nil {
			return ctrlError(req.ID, "proxy_config_error", err.Error())
		}
		redacted, acct, err := s.updateProxyForAccount(proxy, creds, p.ForceCancel)
		if errors.Is(err, ErrAccountBusy) {
			return ctrlError(req.ID, "busy", "Active request in progress; cancel or wait before rebuilding proxy runtime.")
		}
		if errors.Is(err, errProxyCredentialsRequired) {
			return ctrlError(req.ID, "invalid_input", "Account credentials are required to rebuild the online proxy runtime.")
		}
		if err != nil {
			return ctrlError(req.ID, "proxy_config_error", err.Error())
		}
		if acct.State == core.AccountInvalid || acct.State == core.AccountUnsupported {
			return ctrlError(req.ID, "invalid_input", "Account credentials cannot be used to rebuild the proxy runtime.")
		}
		return ctrlOK(req.ID, map[string]any{
			"proxy":   redacted,
			"account": acct,
		})

	case "config.test_proxy":
		var p struct {
			Proxy core.ProxyConfig `json:"proxy"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return ctrlError(req.ID, "proxy_config_error", "Invalid proxy configuration JSON.")
		}
		ctx, cancel := context.WithTimeout(s.lifetime, 6*time.Second)
		defer cancel()
		return ctrlOK(req.ID, core.TestProxyConnection(ctx, p.Proxy))

	case "config.update_scheduler":
		var p struct {
			MaxQueueSize   int   `json:"max_queue_size"`
			QueueTimeoutMs int64 `json:"queue_timeout_ms"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return ctrlError(req.ID, "invalid_input", "Invalid scheduler configuration JSON.")
		}
		snap := s.UpdateSchedulerConfig(SchedulerConfig{
			MaxQueueSize: p.MaxQueueSize,
			QueueTimeout: time.Duration(p.QueueTimeoutMs) * time.Millisecond,
		})
		return ctrlOK(req.ID, snap)

	case "account.set_active":
		var p struct {
			AccountID         string `json:"account_id"`
			DisplayName       string `json:"display_name"`
			AuthUser          int    `json:"auth_user"`
			CredentialsBase64 string `json:"credentials_base64"`
			ForceCancel       bool   `json:"force_cancel"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return ctrlError(req.ID, "invalid_input", "Invalid account_set_active parameters.")
		}
		creds, err := base64.StdEncoding.DecodeString(p.CredentialsBase64)
		if err != nil {
			return ctrlError(req.ID, "invalid_input", "Invalid base64 credentials.")
		}
		defer clear(creds)
		if s.extBridge != nil {
			s.extBridge.ClearQuotaExhausted(p.AccountID)
		}
		snap, serr := s.SetActiveAccountWithSlot(p.AccountID, p.DisplayName, p.AuthUser, creds, p.ForceCancel)
		if errors.Is(serr, ErrAccountBusy) {
			return ctrlError(req.ID, "busy", "Active account has running or queued requests.")
		}
		return ctrlOK(req.ID, snap)

	case "account.verify":
		var p struct {
			AccountID         string `json:"account_id"`
			AuthUser          int    `json:"auth_user"`
			CredentialsBase64 string `json:"credentials_base64"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return ctrlError(req.ID, "invalid_input", "Invalid account_verify parameters.")
		}
		creds, err := base64.StdEncoding.DecodeString(p.CredentialsBase64)
		if err != nil {
			return ctrlError(req.ID, "invalid_input", "Invalid base64 credentials.")
		}
		defer clear(creds)
		return ctrlOK(req.ID, s.VerifyAccountWithSlot(s.lifetime, p.AccountID, p.AuthUser, creds))

	case "account.probe_subaccounts":
		var p struct {
			CredentialsBase64 string `json:"credentials_base64"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return ctrlError(req.ID, "invalid_input", "Invalid probe_subaccounts parameters.")
		}
		creds, err := base64.StdEncoding.DecodeString(p.CredentialsBase64)
		if err != nil {
			return ctrlError(req.ID, "invalid_input", "Invalid base64 credentials.")
		}
		defer clear(creds)
		state, deviceBound := core.CheckAccountDetail(creds)
		if state != core.AccountStored && state != core.AccountMockReady {
			return ctrlOK(req.ID, map[string]any{
				"state":        state,
				"device_bound": deviceBound,
			})
		}
		probeOpts := core.ProbeSubAccountsOptions{MaxAccounts: 15, MaxConsecutive401: 2}
		if s.extBridge != nil {
			probeOpts = s.extBridge.currentProbeOptions()
		}
		probeCtx, cancel := context.WithTimeout(s.lifetime, 18*time.Second)
		defer cancel()
		probed, _ := core.ProbeGoogleSubAccounts(probeCtx, creds, probeOpts)
		return ctrlOK(req.ID, map[string]any{
			"state":           state,
			"device_bound":    deviceBound || probed.DeviceBound,
			"session_anchor":  probed.SessionAnchor,
			"probe_reachable": probed.ProbeReachable,
			"skipped_403":     probed.Skipped403,
			"sub_accounts":    probed.SubAccounts,
		})

	case "account.quota_failover_supply":
		var p struct {
			RequestID         string `json:"request_id"`
			OK                bool   `json:"ok"`
			AccountID         string `json:"account_id"`
			DisplayName       string `json:"display_name"`
			AuthUser          int    `json:"auth_user"`
			CredentialsBase64 string `json:"credentials_base64"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return ctrlError(req.ID, "invalid_input", "Invalid quota_failover_supply JSON.")
		}
		var creds []byte
		if p.OK && p.CredentialsBase64 != "" {
			decoded, err := base64.StdEncoding.DecodeString(p.CredentialsBase64)
			if err != nil {
				return ctrlError(req.ID, "invalid_input", "Invalid base64 credentials.")
			}
			creds = decoded
		}
		delivered := false
		if s.extBridge != nil {
			delivered = s.extBridge.SupplyQuotaFailover(QuotaFailoverSupply{
				RequestID:   p.RequestID,
				OK:          p.OK,
				AccountID:   p.AccountID,
				DisplayName: p.DisplayName,
				AuthUser:    p.AuthUser,
				Credentials: creds,
			})
		} else {
			clear(creds)
		}
		return ctrlOK(req.ID, map[string]any{"delivered": delivered})

	case "account.refresh":
		if acct := s.AccountInfo(); acct.State == core.AccountOnlineReady && s.scheduler != nil && s.scheduler.BusyForAccount(acct.AccountID) {
			return ctrlError(req.ID, "busy", "Active account has running or queued requests.")
		}
		state := s.RefreshAccount()
		snap := s.AccountInfo()
		snap.State = state
		return ctrlOK(req.ID, snap)

	case "account.clear_active":
		var p struct {
			ForceCancel bool `json:"force_cancel"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if err := s.ClearActiveAccount(p.ForceCancel); errors.Is(err, ErrAccountBusy) {
			return ctrlError(req.ID, "busy", "Active account has running or queued requests.")
		}
		return ctrlOK(req.ID, s.AccountInfo())

	case "account.clear_cache":
		var p struct {
			AccountID string `json:"account_id"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return ctrlOK(req.ID, map[string]any{"cleared": s.ClearAccountCache(p.AccountID)})

	case "account.status":
		return ctrlOK(req.ID, s.AccountInfo())

	case "account.busy":
		return ctrlOK(req.ID, map[string]any{"busy": s.ActiveAccountBusy()})

	case "models.list":
		var p struct {
			AccountID string `json:"account_id"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return ctrlOK(req.ID, s.ModelRecords(p.AccountID))

	case "models.set_hidden":
		var p struct {
			AccountID string `json:"account_id"`
			ModelID   string `json:"model_id"`
			Hidden    bool   `json:"hidden"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.ModelID == "" {
			return ctrlError(req.ID, "invalid_input", "model_id is required.")
		}
		ok := s.SetModelHidden(p.AccountID, p.ModelID, p.Hidden)
		return ctrlOK(req.ID, map[string]any{"updated": ok, "models": s.ModelRecords(p.AccountID)})

	case "models.reset_states":
		var p struct {
			AccountID     string `json:"account_id"`
			IncludeHidden bool   `json:"include_hidden"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return ctrlOK(req.ID, s.ResetModelStates(p.AccountID, p.IncludeHidden))

	case "queue.status":
		return ctrlOK(req.ID, s.SchedulerSnapshot())

	case "queue.cancel_active":
		return ctrlOK(req.ID, map[string]any{"cancelled": s.CancelActiveRequest()})

	case "queue.cancel_queued":
		var p struct {
			RequestID string `json:"request_id"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return ctrlOK(req.ID, map[string]any{"cancelled_count": s.CancelQueuedRequest(p.RequestID)})

	case "history.list":
		var p struct {
			Limit int `json:"limit"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return ctrlOK(req.ID, s.RequestHistory(p.Limit))

	case "history.clear":
		s.ClearRequestHistory()
		return ctrlOK(req.ID, map[string]any{"cleared": true})

	case "errors.catalog":
		return ctrlOK(req.ID, AllErrorCatalog())

	case "errors.explain":
		var p struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return ctrlOK(req.ID, ExplainError(p.Code))

	case "diagnostics.get":
		return ctrlOK(req.ID, s.Diagnostics())

	case "diagnostics.export":
		return ctrlOK(req.ID, s.ExportRedactedDiagnostics())

	case "extension.status":
		return ctrlOK(req.ID, s.ExtensionStatus())

	case "extension.update_config":
		var p struct {
			Enabled             bool  `json:"enabled"`
			SyncIntervalMinutes int   `json:"sync_interval_minutes"`
			AutoSwitchOnQuota   *bool `json:"auto_switch_on_quota,omitempty"`
			HostWakeSupported   *bool `json:"host_wake_supported,omitempty"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return ctrlError(req.ID, "invalid_input", "Invalid keepalive config JSON.")
		}
		if s.extBridge == nil {
			return ctrlError(req.ID, "runtime_error", "Extension bridge unavailable.")
		}
		hostWake := s.extBridge.GetConfig().HostWakeSupported
		if p.HostWakeSupported != nil {
			hostWake = *p.HostWakeSupported
		}
		return ctrlOK(req.ID, s.extBridge.UpdateConfig(KeepaliveConfig{
			Enabled:             p.Enabled,
			SyncIntervalMinutes: p.SyncIntervalMinutes,
			AutoSwitchOnQuota:   p.AutoSwitchOnQuota,
			HostWakeSupported:   hostWake,
		}))

	case "extension.sync_live_browsers":
		var p struct {
			OpenFamilies []string `json:"open_families"`
		}
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return ctrlError(req.ID, "invalid_input", "Invalid sync_live_browsers parameters.")
			}
		}
		if s.extBridge == nil {
			return ctrlOK(req.ID, s.ExtensionStatus())
		}
		return ctrlOK(req.ID, s.extBridge.SyncLiveBrowsers(p.OpenFamilies))

	case "extension.sync_anchors":
		var p struct {
			Accounts []KeepaliveAccountAnchor `json:"accounts"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return ctrlError(req.ID, "invalid_input", "Invalid account anchor list JSON.")
		}
		if s.extBridge != nil {
			s.extBridge.SyncAccountAnchors(p.Accounts)
		}
		return ctrlOK(req.ID, map[string]any{"synced": len(p.Accounts)})

	case "extension.trigger_refresh":
		var p struct {
			AccountID   string `json:"account_id"`
			SilentFetch bool   `json:"silent_fetch"`
		}
		p.SilentFetch = true
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &p)
		}
		if s.extBridge == nil {
			return ctrlError(req.ID, "extension_offline", "未检测到在线的浏览器保活扩展，请先打开已安装扩展的 Firefox 或 Chrome/Edge。")
		}
		ctx, cancel := context.WithTimeout(s.lifetime, 22*time.Second)
		defer cancel()
		if !s.extBridge.hasOnlineTargetForAccount(p.AccountID) && s.extBridge.GetConfig().HostWakeSupported {
			_ = s.extBridge.requestHostBrowserWakeIfBound(ctx, p.AccountID, "desktop_manual_refresh")
		}
		if !s.extBridge.IsConnected() {
			return ctrlError(req.ID, "extension_offline", "未检测到在线的浏览器保活扩展，请先打开已安装扩展的 Firefox 或 Chrome/Edge。")
		}
		out, _ := s.extBridge.RequestRefresh(ctx, p.AccountID, p.SilentFetch, "desktop_manual_refresh")
		errMsg := out.errMessage
		if !out.ok && errMsg == "extension_offline" {
			errMsg = "未检测到对应浏览器的在线保活扩展，请确认账号所属浏览器已安装并启用保活扩展。"
		}
		return ctrlOK(req.ID, map[string]any{
			"ok":            out.ok,
			"updated_count": out.updatedCount,
			"changed":       out.changed,
			"needs_login":   out.needsLogin,
			"error":         errMsg,
			"status":        s.ExtensionStatus(),
		})

	case "extension.trigger_import":
		var p struct {
			BrowserHint string `json:"browser_hint"`
		}
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return ctrlError(req.ID, "invalid_input", "Invalid trigger_import parameters.")
			}
		}
		targetHint := strings.TrimSpace(p.BrowserHint)
		if s.extBridge == nil || (targetHint == "" && !s.extBridge.IsConnected()) {
			return ctrlError(req.ID, "extension_offline", "未检测到在线的浏览器保活扩展，请先打开已安装扩展的 Firefox 或 Chrome/Edge。")
		}
		ctx, cancel := context.WithTimeout(s.lifetime, 28*time.Second)
		defer cancel()
		res, _ := s.extBridge.TriggerImportAll(ctx, targetHint)
		return ctrlOK(req.ID, res)

	default:
		return ctrlError(req.ID, "not_found", "Unknown control method.")
	}
}

func ctrlOK(id string, result any) ControlResponse {
	return ControlResponse{ID: id, OK: true, Result: result}
}

func ctrlError(id, code, message string) ControlResponse {
	exp := ExplainError(code)
	return ControlResponse{
		ID:          id,
		OK:          false,
		ErrorCode:   code,
		Error:       message,
		Explanation: &exp,
	}
}

// ExtensionStatus returns the current snapshot of connected browser keepalive extensions.
func (s *Service) ExtensionStatus() ExtensionBridgeStatus {
	if s.extBridge == nil {
		return ExtensionBridgeStatus{Instances: []ExtensionInstanceSnapshot{}}
	}
	return s.extBridge.Status()
}

// ValidateProxyControl validates the same configuration for stopped and running hosts.
func ValidateProxyControl(req ControlRequest) ControlResponse {
	var p struct {
		Proxy *core.ProxyConfig `json:"proxy"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Proxy == nil {
		return ctrlError(req.ID, "proxy_config_error", "Invalid proxy configuration JSON.")
	}
	if err := core.ValidateProxyConfig(*p.Proxy); err != nil {
		return ctrlError(req.ID, "proxy_config_error", err.Error())
	}
	return ctrlOK(req.ID, core.RedactProxyConfig(*p.Proxy))
}
