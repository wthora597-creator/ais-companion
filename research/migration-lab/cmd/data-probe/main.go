package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"time"

	"example.com/ais-migration-lab/core"
)

func main() {
	idle := flag.Duration("idle", 0, "keep fresh process open after one decode")
	flag.Parse()
	if *idle > 0 {
		run(core.Input(128<<10), core.Fixture(256))
		fmt.Println("ready")
		time.Sleep(*idle)
		return
	}
	var results []map[string]any
	for _, size := range []int{16 << 10, 128 << 10, 1 << 20} {
		for _, count := range []int{256, 4096} {
			request := core.Input(size)
			response := core.Fixture(count)
			for range 3 {
				run(request, response)
			}
			var elapsed []float64
			for range 30 {
				start := time.Now()
				run(request, response)
				elapsed = append(elapsed, float64(time.Since(start).Microseconds())/1000)
			}
			slices.Sort(elapsed)
			results = append(results, map[string]any{"requestBytes": len(request), "responseBytes": len(response), "frames": count, "p50Ms": elapsed[14], "p95Ms": elapsed[28]})
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(results); err != nil {
		panic(err)
	}
}

func run(input, frames []byte) {
	if err := core.ParseInput(input); err != nil {
		panic(err)
	}
	result, err := core.Decode(bytes.NewReader(frames), nil)
	if err != nil || result.Finish != "stop" {
		panic(fmt.Errorf("decode failed: %#v %w", result, err))
	}
}
