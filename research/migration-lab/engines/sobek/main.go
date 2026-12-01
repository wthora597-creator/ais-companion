package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	js "github.com/grafana/sobek"
)

func main() {
	source, err := os.ReadFile(os.Args[1])
	check(err)
	start := time.Now()
	vm := js.New()
	check(vm.Set("hostStep", func(value int) int { return value + 1 }))
	check(vm.Set("hostClock", func() float64 { return float64(time.Since(start).Microseconds()) / 1000 }))
	boot := float64(time.Since(start).Microseconds()) / 1000
	_, err = vm.RunString(strings.Replace(string(source), "export async function", "async function", 1) +
		"\nrunContract().then(result => globalThis.labResult = JSON.stringify(result), error => globalThis.labResult = JSON.stringify({ error: String(error) }));")
	check(err)
	result := vm.Get("labResult")
	if result == nil || !strings.HasPrefix(result.String(), "{") {
		panic("fixture microtasks did not settle")
	}
	fmt.Printf("{\"bootMs\":%.3f,\"result\":%s}\n", boot, result.String())
}
func check(err error) {
	if err != nil {
		panic(err)
	}
}
