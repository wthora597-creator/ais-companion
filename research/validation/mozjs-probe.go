package main

import (
	"encoding/json"
	"os"
	"runtime"
	"time"

	"github.com/Mag1cFall/AIStudio2API/internal/waa/mozjs"
)

func main() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	source, err := os.ReadFile(os.Args[1])
	must(err)
	start := time.Now()
	ctx, err := mozjs.NewContext(mozjs.Options{Locale: "en-US"})
	must(err)
	defer ctx.Close()
	global, err := ctx.NewGlobal(0, "UTC")
	must(err)
	bootMs := float64(time.Since(start).Microseconds()) / 1000
	tick := time.Now()
	clock, err := ctx.NewFunction(global, "__benchNow", 0, func(call *mozjs.Call) error {
		call.Return(mozjs.Number(float64(time.Since(tick).Microseconds()) / 1000))
        return nil
	})
	must(err)
	must(ctx.Set(global, "__benchNow", mozjs.Object(clock)))
	result, err := ctx.Evaluate(global, string(source)+"\nbenchTextWorkload()", "text-workload.js", 1)
	must(err)
	var output map[string]any
	must(json.Unmarshal([]byte(result.String), &output))
	output["engine"] = "SpiderMonkey"
	output["bootMs"] = bootMs
	must(json.NewEncoder(os.Stdout).Encode(output))
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
