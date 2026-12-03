//go:build android && cgo

package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
	_ "time/tzdata"
	"unsafe"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
	"github.com/Mag1cFall/AIStudio2API/companion/internal/localapi"
)

func init() {
	// Never leak upstream internal logs, cookies, or URLs into Android logcat/stderr.
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

const maxBufferedEvents = 128

var owner struct {
	sync.Mutex
	service    *localapi.Service
	lastReport localapi.Diagnostic
}

var activeServicePtr atomic.Pointer[localapi.Service]

var eventBuf struct {
	sync.Mutex
	events       []localapi.ControlEvent
	droppedCount uint64
	lastSeq      uint64
}

func startServiceInternal(key string, expiresAtMillis int64, cachePath, proxyURL string, port int, proxyCfg core.ProxyConfig, maxQueue int, queueTimeoutMs int64) C.int {
	owner.Lock()
	defer owner.Unlock()
	if owner.service != nil {
		// Idempotent start: preserve active service & in-flight requests, update fixture session only.
		owner.service.SetFixtureSession(expiresAtMillis)
		return 0
	}
	listenAddr := core.Address
	if port > 0 {
		listenAddr = fmt.Sprintf("127.0.0.1:%d", port)
	}
	sched := localapi.DefaultSchedulerConfig()
	if maxQueue >= 0 {
		sched.MaxQueueSize = maxQueue
	}
	if queueTimeoutMs > 0 {
		sched.QueueTimeout = time.Duration(queueTimeoutMs) * time.Millisecond
	}
	eventBuf.Lock()
	eventBuf.events = nil
	eventBuf.droppedCount = 0
	eventBuf.lastSeq = 0
	eventBuf.Unlock()

	service, err := localapi.StartWithOptions(listenAddr, key, localapi.Options{
		FixtureSessionExpiry: expiresAtMillis,
		Runtime: core.RuntimeConfig{
			CacheDir:    cachePath,
			Proxy:       proxyURL,
			ProxyConfig: proxyCfg,
		},
		Scheduler: sched,
		OnEvent: func(evt localapi.ControlEvent) {
			eventBuf.Lock()
			if evt.Seq > eventBuf.lastSeq {
				eventBuf.lastSeq = evt.Seq
			}
			overflowed := false
			if len(eventBuf.events) >= maxBufferedEvents {
				copy(eventBuf.events, eventBuf.events[1:])
				eventBuf.events[len(eventBuf.events)-1] = evt
				eventBuf.droppedCount++
				overflowed = true
			} else {
				eventBuf.events = append(eventBuf.events, evt)
			}
			eventBuf.Unlock()
			if overflowed {
				if sv := activeServicePtr.Load(); sv != nil {
					sv.RecordDroppedEvents(1)
				}
			}
		},
	})
	if err != nil {
		owner.lastReport = localapi.IdleDiagnostics()
		owner.lastReport.State = "failed"
		owner.lastReport.ServiceState = localapi.StateFatalError
		owner.lastReport.LastError = localapi.StartErrorCode(err)
		if owner.lastReport.LastError == "core_initialization_failed" {
			owner.lastReport.SpiderMonkey = "initialization_failed"
		}
		return 1
	}
	owner.service = service
	activeServicePtr.Store(service)
	return 0
}

//export aisStart
func aisStart(key *C.char, expiresAtMillis C.longlong, cacheDir *C.char, proxy *C.char) C.int {
	var cachePath, proxyURL string
	if cacheDir != nil {
		cachePath = C.GoString(cacheDir)
	}
	if proxy != nil {
		proxyURL = C.GoString(proxy)
	}
	return startServiceInternal(C.GoString(key), int64(expiresAtMillis), cachePath, proxyURL, core.DefaultPort, core.ProxyConfig{}, localapi.DefaultMaxQueueSize, localapi.DefaultQueueTimeout.Milliseconds())
}

//export aisStartConfig
func aisStartConfig(configJSON *C.char) C.int {
	if configJSON == nil {
		return 1
	}
	var cfg struct {
		PairingKey           string           `json:"pairingKey"`
		ListenPort           int              `json:"listenPort"`
		FixtureSessionExpiry int64            `json:"fixtureSessionExpiry"`
		CacheDir             string           `json:"cacheDir"`
		Proxy                string           `json:"proxy"`
		ProxyConfig          core.ProxyConfig `json:"proxyConfig"`
		MaxQueueSize         *int             `json:"maxQueueSize"`
		QueueTimeoutMs       *int64           `json:"queueTimeoutMs"`
	}
	if err := json.Unmarshal([]byte(C.GoString(configJSON)), &cfg); err != nil {
		owner.Lock()
		owner.lastReport = localapi.IdleDiagnostics()
		owner.lastReport.State = "failed"
		owner.lastReport.LastError = "invalid_settings"
		owner.Unlock()
		return 1
	}
	maxQ := localapi.DefaultMaxQueueSize
	if cfg.MaxQueueSize != nil {
		maxQ = *cfg.MaxQueueSize
	}
	qTimeout := localapi.DefaultQueueTimeout.Milliseconds()
	if cfg.QueueTimeoutMs != nil && *cfg.QueueTimeoutMs > 0 {
		qTimeout = *cfg.QueueTimeoutMs
	}
	return startServiceInternal(cfg.PairingKey, cfg.FixtureSessionExpiry, cfg.CacheDir, cfg.Proxy, cfg.ListenPort, cfg.ProxyConfig, maxQ, qTimeout)
}

//export aisSetFixtureSession
func aisSetFixtureSession(expiresAtMillis C.longlong) {
	owner.Lock()
	defer owner.Unlock()
	if owner.service != nil {
		owner.service.SetFixtureSession(int64(expiresAtMillis))
	}
}

//export aisStop
func aisStop() {
	owner.Lock()
	service := owner.service
	owner.service = nil
	activeServicePtr.Store(nil)
	owner.Unlock()
	if service != nil {
		service.Stop()
		report := service.Diagnostics()
		owner.Lock()
		owner.lastReport = report
		owner.Unlock()
	}
}

//export aisDiagnostics
func aisDiagnostics() *C.char {
	owner.Lock()
	defer owner.Unlock()
	report := owner.lastReport
	if owner.service != nil {
		report = owner.service.Diagnostics()
	} else if report.Service == "" {
		report = localapi.IdleDiagnostics()
	}
	data, _ := json.Marshal(report)
	return C.CString(string(data))
}

//export aisControl
func aisControl(raw unsafe.Pointer, length C.int) *C.char {
	var data []byte
	if raw != nil && length > 0 && length <= core.MaxAccountBytes*2 {
		data = C.GoBytes(raw, length)
		defer clear(data)
	}
	owner.Lock()
	service := owner.service
	owner.Unlock()

	var resp localapi.ControlResponse
	if service == nil {
		// Allow error catalog & proxy validation queries even while service is stopped.
		var req localapi.ControlRequest
		if json.Unmarshal(data, &req) == nil {
			switch req.Method {
			case "errors.catalog":
				resp = localapi.ControlResponse{ID: req.ID, OK: true, Result: localapi.AllErrorCatalog()}
			case "errors.explain":
				var p struct{ Code string `json:"code"` }
				_ = json.Unmarshal(req.Params, &p)
				resp = localapi.ControlResponse{ID: req.ID, OK: true, Result: localapi.ExplainError(p.Code)}
			default:
				exp := localapi.ExplainError("service_not_running")
				resp = localapi.ControlResponse{ID: req.ID, OK: false, ErrorCode: "service_not_running", Error: exp.Message, Explanation: &exp}
			}
		} else {
			exp := localapi.ExplainError("service_not_running")
			resp = localapi.ControlResponse{OK: false, ErrorCode: "service_not_running", Error: exp.Message, Explanation: &exp}
		}
	} else {
		resp = service.HandleControl(data)
	}
	encoded, _ := json.Marshal(resp)
	return C.CString(string(encoded))
}

//export aisPollEvents
func aisPollEvents() *C.char {
	eventBuf.Lock()
	events := eventBuf.events
	eventBuf.events = nil
	dropped := eventBuf.droppedCount
	eventBuf.droppedCount = 0
	latestSeq := eventBuf.lastSeq
	eventBuf.Unlock()

	if dropped > 0 {
		resyncEvt := localapi.ControlEvent{
			Type:        localapi.EventOverflowResync,
			TimestampMs: time.Now().UnixMilli(),
			Payload: map[string]any{
				"dropped_count":   dropped,
				"resync_required": true,
				"latest_seq":      latestSeq,
			},
		}
		events = append([]localapi.ControlEvent{resyncEvt}, events...)
	}
	if events == nil {
		events = []localapi.ControlEvent{}
	}
	encoded, _ := json.Marshal(events)
	return C.CString(string(encoded))
}

//export aisManagedAccount
func aisManagedAccount(action C.int, raw unsafe.Pointer, length C.int) *C.char {
	var data []byte
	if raw != nil && length > 0 && length <= core.MaxAccountBytes {
		data = C.GoBytes(raw, length)
		defer clear(data)
	}
	result := string(core.AccountEmpty)
	if action == 0 {
		state, deviceBound := core.CheckAccountDetail(data)
		if state == core.AccountStored && deviceBound {
			result = fmt.Sprintf("%s bound", state)
		} else {
			result = string(state)
		}
	} else {
		owner.Lock()
		service := owner.service
		owner.Unlock()
		if service != nil {
			switch action {
			case 1:
				result = string(service.SetAccount(data))
			case 2:
				result = string(service.ClearAccount())
			case 3:
				info := service.AccountInfo()
				boundFlag := 0
				if info.DeviceBound {
					boundFlag = 1
				}
				models := 0
				if info.Online && info.ModelCount > 0 {
					models = info.ModelCount
				}
				result = fmt.Sprintf("%s %d %d", info.State, models, boundFlag)
			case 4:
				result = string(service.RefreshAccount())
			}
		}
	}
	return C.CString(result)
}

func main() {}
