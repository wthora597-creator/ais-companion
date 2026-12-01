// Offline ABI probe. The entire caller-supplied buffer contains synthetic response frames.
package main

/*
#include <stdint.h>
*/
import "C"

import (
	"bytes"
	"unsafe"

	"example.com/ais-migration-lab/core"
)

//export ais_fixture_decode
func ais_fixture_decode(data *C.char, size C.int, deltaCount *C.int, textBytes *C.int) C.int {
	if data == nil || size <= 0 || size > 2<<20 || deltaCount == nil || textBytes == nil {
		return -1
	}
	input := unsafe.Slice((*byte)(unsafe.Pointer(data)), int(size))
	result, err := core.Decode(bytes.NewReader(input), nil)
	if err != nil {
		return C.int(core.TestStatus(err) + 1000)
	}
	*deltaCount = C.int(result.Deltas)
	*textBytes = C.int(result.TextBytes)
	return 0
}

func main() {}
