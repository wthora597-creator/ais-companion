package localapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

const (
	EventAccountStateChanged = "account_state_changed"
	EventModelStateChanged   = "model_state_changed"
	EventQueueStateChanged   = "queue_state_changed"
	EventServiceStateChanged = "service_state_changed"
	EventConfigChanged       = "config_changed"
)

// ControlEvent is pushed over the private owner IPC / JNI channel (never over
// the public OpenAI HTTP API) so UI layers can react to state transitions.
type ControlEvent struct {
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
			"state":       diag.State,
			"version":     diag.Version,
			"base_url":    diag.BaseURL,
			"listen_port": diag.ListenPort,
			"mode":        diag.Mode,
			"engine":      diag.Engine,
			"account":     s.AccountInfo(),
			"queue":       s.SchedulerSnapshot(),
			"proxy":       s.ProxySnapshot(),
		})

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

	case "config.update_proxy":
		var p struct {
			Proxy             core.ProxyConfig `json:"proxy"`
			CredentialsBase64 string           `json:"credentials_base64,omitempty"`
			ForceCancel       bool             `json:"force_cancel,omitempty"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return ctrlError(req.ID, "proxy_config_error", "Invalid proxy configuration JSON.")
		}
		redacted, err := s.UpdateProxyConfig(p.Proxy)
		if err != nil {
			return ctrlError(req.ID, "proxy_config_error", err.Error())
		}
		var acct AccountSnapshot
		if p.CredentialsBase64 != "" {
			creds, derr := base64.StdEncoding.DecodeString(p.CredentialsBase64)
			if derr == nil {
				defer clear(creds)
				acct, err = s.RebuildActiveOnlineRuntime(creds, p.ForceCancel)
				if errors.Is(err, ErrAccountBusy) {
					return ctrlError(req.ID, "busy", "Active request in progress; cancel or wait before rebuilding proxy runtime.")
				}
			}
		} else {
			acct = s.AccountInfo()
		}
		return ctrlOK(req.ID, map[string]any{
			"proxy":   redacted,
			"account": acct,
		})

	case "config.reset_proxy":
		redacted, err := s.UpdateProxyConfig(core.DefaultProxyConfig())
		if err != nil {
			return ctrlError(req.ID, "proxy_config_error", err.Error())
		}
		return ctrlOK(req.ID, map[string]any{"proxy": redacted})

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
		snap, serr := s.SetActiveAccount(p.AccountID, p.DisplayName, creds, p.ForceCancel)
		if errors.Is(serr, ErrAccountBusy) {
			return ctrlError(req.ID, "busy", "Active account has running or queued requests.")
		}
		return ctrlOK(req.ID, snap)

	case "account.verify":
		var p struct {
			AccountID         string `json:"account_id"`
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
		return ctrlOK(req.ID, s.VerifyAccount(s.lifetime, p.AccountID, creds))

	case "account.refresh":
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
