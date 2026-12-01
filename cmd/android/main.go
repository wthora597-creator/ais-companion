//go:build android && cgo

package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"sync"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
	"github.com/Mag1cFall/AIStudio2API/companion/internal/localapi"
)

var owner struct {
	sync.Mutex
	service    *localapi.Service
	lastReport localapi.Diagnostic
}

//export aisStart
func aisStart(key *C.char, expiresAtMillis C.longlong) C.int {
	owner.Lock()
	defer owner.Unlock()
	if owner.service != nil {
		owner.service.SetFixtureSession(int64(expiresAtMillis))
		return 0
	}
	service, err := localapi.StartWithFixtureSession(core.Address, C.GoString(key), int64(expiresAtMillis))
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

func main() {}
