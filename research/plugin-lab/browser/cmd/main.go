//go:build js && wasm

package main

import (
	"bytes"
	"encoding/json"
	"syscall/js"

	"example.com/ais-migration-lab/core"
)

func main() {
	decode := js.FuncOf(func(_ js.Value, args []js.Value) any {
		data := make([]byte, args[0].Get("byteLength").Int())
		js.CopyBytesToGo(data, args[0])
		result, err := core.Decode(bytes.NewReader(data), nil)
		if err != nil {
			return ""
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return ""
		}
		return string(raw)
	})
	js.Global().Set("decodeFixture", decode)
	js.Global().Call("fixtureReady")
	select {}
}
