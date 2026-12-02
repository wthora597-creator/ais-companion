package localapi

import (
	"errors"
	"runtime"
	"runtime/metrics"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

func StartErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrInvalidSettings):
		return "invalid_settings"
	case errors.Is(err, ErrPortUnavailable):
		return "port_unavailable"
	default:
		return "core_initialization_failed"
	}
}

// Diagnostic is an allowlist. Request content, credentials, and underlying
// error strings must never be added to this snapshot.
type Diagnostic struct {
	Service              string            `json:"service"`
	Version              string            `json:"version"`
	CoreVersion          string            `json:"core_version"`
	ABI                  string            `json:"abi"`
	Engine               string            `json:"engine"`
	Mode                 string            `json:"mode"`
	State                string            `json:"state"`
	SpiderMonkey         string            `json:"spidermonkey"`
	RequestPath          string            `json:"request_path"`
	Successful           uint64            `json:"successful"`
	Failed               uint64            `json:"failed"`
	Cancelled            uint64            `json:"cancelled"`
	Active               bool              `json:"active"`
	LastError            string            `json:"last_error"`
	LastUsageSource      string            `json:"last_usage_source,omitempty"`
	LastSchemaMode       string            `json:"last_schema_mode,omitempty"`
	Cleanup              string            `json:"cleanup"`
	FixtureSessionActive bool              `json:"fixture_session_active"`
	AccountState         string            `json:"account_state"`
	AccountDeviceBound   bool              `json:"account_device_bound"`
	OnlineModels         int               `json:"online_models"`
	Memory               map[string]uint64 `json:"memory,omitempty"`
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
		ABI: abi, Engine: core.EngineName, Mode: "offline-fixture", State: "stopped", SpiderMonkey: spiderMonkey,
		RequestPath: "none", Cleanup: "not_started", AccountState: string(core.AccountEmpty),
	}
}

func (s *Service) Diagnostics() Diagnostic {
	s.diagMu.Lock()
	snapshot := s.diag
	s.diagMu.Unlock()
	snapshot.FixtureSessionActive = s.fixtureSessionContext() != nil
	acct := s.AccountInfo()
	snapshot.AccountState = string(acct.State)
	snapshot.AccountDeviceBound = acct.DeviceBound
	if acct.Online {
		snapshot.OnlineModels = acct.ModelCount
		snapshot.Mode = "online"
	} else {
		snapshot.OnlineModels = 0
		snapshot.Mode = "offline-fixture"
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

func (s *Service) recordCompletion(code string, release bool) {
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
	if release {
		s.diag.Active = false
		if s.diag.State == "running" {
			s.diag.Cleanup = "request_drained"
		}
	}
	s.diagMu.Unlock()
	if release {
		<-s.active
	}
}
