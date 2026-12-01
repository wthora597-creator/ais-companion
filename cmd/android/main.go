//go:build android && cgo

package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"sync"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
	"github.com/Mag1cFall/AIStudio2API/companion/internal/localapi"
)

var owner struct {
	sync.Mutex
	service *localapi.Service
}

//export aisStart
func aisStart(key *C.char) C.int {
	owner.Lock()
	defer owner.Unlock()
	if owner.service != nil {
		return 0
	}
	service, err := localapi.Start(core.Address, C.GoString(key))
	if err != nil {
		return 1
	}
	owner.service = service
	return 0
}

//export aisStop
func aisStop() {
	owner.Lock()
	defer owner.Unlock()
	if owner.service != nil {
		owner.service.Stop()
		owner.service = nil
	}
}

func main() {}
