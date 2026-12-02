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
	_ "time/tzdata"
	"unsafe"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
	"github.com/Mag1cFall/AIStudio2API/companion/internal/localapi"
)

func init() {
	// Never leak upstream internal logs, cookies, or URLs into Android logcat/stderr.
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

var owner struct {
	sync.Mutex
	service    *localapi.Service
	lastReport localapi.Diagnostic
}

//export aisStart
func aisStart(key *C.char, expiresAtMillis C.longlong, cacheDir *C.char, proxy *C.char) C.int {
	owner.Lock()
	defer owner.Unlock()
	if owner.service != nil {
		owner.service.SetFixtureSession(int64(expiresAtMillis))
		return 0
	}
	var cachePath, proxyURL string
	if cacheDir != nil {
		cachePath = C.GoString(cacheDir)
	}
	if proxy != nil {
		proxyURL = C.GoString(proxy)
	}
	service, err := localapi.StartWithOptions(core.Address, C.GoString(key), localapi.Options{
		FixtureSessionExpiry: int64(expiresAtMillis),
		Runtime: core.RuntimeConfig{
			CacheDir: cachePath,
			Proxy:    proxyURL,
		},
	})
	if err != nil {
		owner.lastReport = localapi.IdleDiagnostics()
		owner.lastReport.State = "failed"
		owner.lastReport.LastError = localapi.StartErrorCode(err)
		if owner.lastReport.LastError == "core_initialization_failed" {
			owner.lastReport.SpiderMonkey = "initialization_failed"
		}
		return 1
	}
	owner.service = service
	return 0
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
	defer owner.Unlock()
	if owner.service != nil {
		owner.service.Stop()
		owner.lastReport = owner.service.Diagnostics()
		owner.service = nil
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
