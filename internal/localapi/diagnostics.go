package localapi

import (
	"errors"
	"runtime"
	"runtime/metrics"
	"strings"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

func StartErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrInvalidSettings):
		return "invalid_settings"
	case errors.Is(err, ErrPortUnavailable):
		return "port_unavailable"
	case errors.Is(err, core.ErrProxyConfig):
		return "proxy_config_error"
	default:
		return "core_initialization_failed"
	}
}

// Diagnostic is an allowlist. Request content, credentials, and underlying
// error strings must never be added to this snapshot.
type Diagnostic struct {
	Service              string                    `json:"service"`
	Version              string                    `json:"version"`
	CoreVersion          string                    `json:"core_version"`
	ABI                  string                    `json:"abi"`
	Engine               string                    `json:"engine"`
	Mode                 string                    `json:"mode"`
	State                string                    `json:"state"`
	ServiceState         ServiceState              `json:"service_state,omitempty"`
	UptimeMs             int64                     `json:"uptime_ms,omitempty"`
	BaseURL              string                    `json:"base_url,omitempty"`
	ListenPort           int                       `json:"listen_port,omitempty"`
	SpiderMonkey         string                    `json:"spidermonkey"`
	RequestPath          string                    `json:"request_path"`
	Successful           uint64                    `json:"successful"`
	Failed               uint64                    `json:"failed"`
	Cancelled            uint64                    `json:"cancelled"`
	Active               bool                      `json:"active"`
	LastError            string                    `json:"last_error"`
	LastErrorExplanation *ErrorExplanation         `json:"last_error_explanation,omitempty"`
	LastRetry            *core.RetryTelemetry      `json:"last_retry,omitempty"`
	LastUsageSource      string                    `json:"last_usage_source,omitempty"`
	LastSchemaMode       string                    `json:"last_schema_mode,omitempty"`
	Cleanup              string                    `json:"cleanup"`
	FixtureSessionActive bool                      `json:"fixture_session_active"`
	AccountID            string                    `json:"account_id,omitempty"`
	AccountState         string                    `json:"account_state"`
	AccountDeviceBound   bool                      `json:"account_device_bound"`
	AccountEnvironment   *core.EnvironmentSnapshot `json:"account_environment,omitempty"`
	SessionRiskHint      string                    `json:"session_risk_hint,omitempty"`
	OnlineModels         int                       `json:"online_models"`
	Queue                *QueueSnapshot            `json:"queue,omitempty"`
	Proxy                *core.RedactedProxyConfig `json:"proxy,omitempty"`
	Recovery             *RecoverySnapshot         `json:"recovery,omitempty"`
	Health               *HealthSnapshot           `json:"health,omitempty"`
	DroppedEvents        uint64                    `json:"dropped_events,omitempty"`
	HistoryCount         int                       `json:"history_count"`
	Memory               map[string]uint64         `json:"memory,omitempty"`
}

// DiagnosticExport is the full redacted payload returned for user diagnostic
// export (strictly free of prompts, outputs, cookies, tokens, and proxy auth).
type DiagnosticExport struct {
	ExportedAtMs int64                 `json:"exported_at_ms"`
	Diagnostic   Diagnostic            `json:"diagnostic"`
	Models       []ModelRecord         `json:"models,omitempty"`
	History      []RequestHistoryEntry `json:"history,omitempty"`
}

// IdleDiagnostics identifies this build even if the engine has not started.
func IdleDiagnostics() Diagnostic {
	abi := runtime.GOARCH
	if runtime.GOOS == "android" {
		switch abi {
		case "arm64":
			abi = "arm64-v8a"
		case "amd64":
			abi = "x86_64"
		}
	}
	spiderMonkey := "not_in_build"
	if core.HasSpiderMonkey {
		spiderMonkey = "not_started"
	}
	return Diagnostic{
		Service: "ais-companion", Version: core.Version, CoreVersion: core.VersionDescription,
		ABI: abi, Engine: core.EngineName, Mode: "offline-fixture", State: "stopped", ServiceState: StateStopped, SpiderMonkey: spiderMonkey,
		RequestPath: "none", Cleanup: "not_started", AccountState: string(core.AccountEmpty),
		ListenPort: core.DefaultPort, BaseURL: "http://" + core.Address + "/v1",
	}
}

func (s *Service) Diagnostics() Diagnostic {
	s.diagMu.Lock()
	snapshot := s.diag
	if s.diag.LastRetry != nil {
		rCopy := *s.diag.LastRetry
		snapshot.LastRetry = &rCopy
	}
	s.diagMu.Unlock()

	snapshot.ServiceState = s.LifecycleState()
	if !s.startedAt.IsZero() {
		snapshot.UptimeMs = time.Since(s.startedAt).Milliseconds()
	}
	snapshot.DroppedEvents = s.droppedEvents.Load()
	snapshot.BaseURL = s.BaseURL()
	snapshot.ListenPort = s.Port()
	snapshot.FixtureSessionActive = s.fixtureSessionContext() != nil
	acct := s.AccountInfo()
	snapshot.AccountID = acct.AccountID
	snapshot.AccountState = string(acct.State)
	snapshot.AccountDeviceBound = acct.DeviceBound
	snapshot.SessionRiskHint = acct.SessionRiskHint
	if acct.Online {
		snapshot.OnlineModels = acct.ModelCount
		snapshot.Mode = "online"
	} else {
		snapshot.OnlineModels = 0
		snapshot.Mode = "offline-fixture"
	}
	s.account.mu.Lock()
	bound := s.account.bound
	s.account.mu.Unlock()
	if bound != nil && bound.ctx.Err() == nil {
		if reporter, ok := bound.runtime.(core.RuntimeEnvironmentReporter); ok {
			env := reporter.RuntimeEnvironment()
			if env.Locale != "" || env.Timezone != "" {
				snapshot.AccountEnvironment = &env
			}
		}
	}
	if s.scheduler != nil {
		q := s.scheduler.Snapshot()
		snapshot.Queue = &q
		snapshot.Active = q.Running > 0
	}
	rtCfg := s.currentRuntimeConfig()
	proxySnap := core.RedactProxyConfig(effectiveProxyConfig(rtCfg))
	snapshot.Proxy = &proxySnap
	if s.recovery != nil {
		rSnap := s.recovery.Snapshot()
		snapshot.Recovery = &rSnap
	}
	if s.history != nil {
		snapshot.HistoryCount = s.history.Count()
	}
	if snapshot.LastError != "" {
		exp := ExplainError(snapshot.LastError)
		snapshot.LastErrorExplanation = &exp
	}

	samples := []metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/heap/free:bytes"},
		{Name: "/memory/classes/heap/unused:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/gc/heap/live:bytes"},
		{Name: "/gc/cycles/total:gc-cycles"},
		{Name: "/sched/goroutines:goroutines"},
	}
	keys := [...]string{"go_heap_objects_bytes", "go_heap_free_bytes", "go_heap_unused_bytes",
		"go_heap_released_bytes", "go_mapped_bytes", "go_last_gc_live_bytes", "go_gc_cycles", "go_goroutines"}
	metrics.Read(samples)
	snapshot.Memory = make(map[string]uint64, len(samples))
	for index, sample := range samples {
		if sample.Value.Kind() == metrics.KindUint64 {
			snapshot.Memory[keys[index]] = sample.Value.Uint64()
		}
	}
	return snapshot
}

// ExportRedactedDiagnostics returns a credential-free export bundle containing
// current diagnostics, model statuses, and recent metadata-only request history.
func (s *Service) ExportRedactedDiagnostics() DiagnosticExport {
	diag := s.Diagnostics()
	var models []ModelRecord
	if s.models != nil && diag.AccountID != "" {
		models = s.models.List(diag.AccountID, time.Now())
	}
	var history []RequestHistoryEntry
	if s.history != nil {
		history = s.history.List(DefaultHistoryLimit)
	}
	return DiagnosticExport{
		ExportedAtMs: time.Now().UnixMilli(),
		Diagnostic:   diag,
		Models:       models,
		History:      history,
	}
}

func (s *Service) recordCompletion(code string, hadLease bool) {
	s.diagMu.Lock()
	switch code {
	case "":
		s.diag.Successful++
	case "cancelled":
		s.diag.Cancelled++
	default:
		s.diag.Failed++
		s.diag.LastError = code
	}
	if hadLease {
		s.diag.Active = false
		if s.diag.State == "running" {
			s.diag.Cleanup = "request_drained"
		}
	}
	s.diagMu.Unlock()
}

func effectiveProxyConfig(rt core.RuntimeConfig) core.ProxyConfig {
	if rt.ProxyConfig.Mode != "" || rt.ProxyConfig.Scheme != "" || rt.ProxyConfig.Host != "" ||
		rt.ProxyConfig.Port != 0 || rt.ProxyConfig.Username != "" || rt.ProxyConfig.Password != "" ||
		rt.ProxyConfig.SystemProxyHint != "" {
		return rt.ProxyConfig.Normalized()
	}
	if strings.EqualFold(strings.TrimSpace(rt.Proxy), "direct") {
		return core.ProxyConfig{Mode: core.ProxyModeDirect}
	}
	if rt.Proxy != "" {
		if parsed, err := core.ParseProxyURL(rt.Proxy); err == nil {
			return parsed
		}
	}
	return core.DefaultProxyConfig()
}
