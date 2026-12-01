// Run this program under cmd/ in the original upstream module to access its internal embedding.
package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/Mag1cFall/AIStudio2API/internal/waa/mozjs"
)

func main() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	source, err := os.ReadFile(os.Args[1])
	check(err)
	start := time.Now()
	context, err := mozjs.NewContext(mozjs.Options{Locale: "en-US"})
	check(err)
	defer context.Close()
	global, err := context.NewGlobal(0, "UTC")
	check(err)
	functions := map[string]mozjs.NativeFunc{
		"hostStep": func(call *mozjs.Call) error {
			call.Return(mozjs.Number(call.ArgNumber(0) + 1))
			return nil
		},
		"hostClock": func(call *mozjs.Call) error {
			call.Return(mozjs.Number(float64(time.Since(start).Microseconds()) / 1000))
			return nil
		},
	}
	for name, callback := range functions {
		fn, err := context.NewFunction(global, name, 1, callback)
		check(err)
		check(context.Set(global, name, mozjs.Object(fn)))
	}
	boot := float64(time.Since(start).Microseconds()) / 1000
	_, err = context.Evaluate(global, strings.Replace(string(source), "export async function", "async function", 1)+
		"\nrunContract().then(result => globalThis.labResult = JSON.stringify(result), error => globalThis.labResult = JSON.stringify({error:String(error)}));", "fixture.js", 1)
	check(err)
	context.RunJobs()
	result, err := context.Get(global, "labResult")
	check(err)
	if !strings.HasPrefix(result.String, "{") {
		panic("fixture microtasks did not settle")
	}
	fmt.Printf("{\"bootMs\":%.3f,\"result\":%s}\n", boot, result.String)
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
