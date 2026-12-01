// Replays the same offline text frames using the existing Mag1cFall receive lab.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"example.com/ais-migration-lab/core"
)

const chunkBytes = 4096

// Match the Python replay's maximum network-fragment size.
type fragmentReader struct{ *bytes.Reader }

func (r fragmentReader) Read(p []byte) (int, error) {
	return r.Reader.Read(p[:min(len(p), chunkBytes)])
}

func readFile(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	return data
}

func replay(request, response []byte, count int) {
	if err := core.ParseInput(request); err != nil {
		panic(err)
	}
	summary, err := core.Decode(fragmentReader{bytes.NewReader(response)}, nil)
	if err != nil || summary.Deltas != count || summary.TextBytes != count*len("你好🙂 scripted response") || summary.Finish != "stop" {
		panic(fmt.Sprintf("unexpected decode summary %+v, error %v", summary, err))
	}
}

func usage() (cpuMS float64, rssKiB int64) {
	var value syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &value); err != nil {
		panic(err)
	}
	return float64(value.Utime.Nano()+value.Stime.Nano()) / 1e6, value.Maxrss
}

func main() {
	folder := os.Args[1]
	var cases []map[string]any
	for _, size := range []int{16 << 10, 128 << 10, 1 << 20} {
		request := readFile(filepath.Join(folder, fmt.Sprintf("request-%d.json", size)))
		for _, count := range []int{256, 4096} {
			response := readFile(filepath.Join(folder, fmt.Sprintf("response-%d.json", count)))
			for range 3 {
				replay(request, response, count)
			}
			var samples []float64
			cpuStart, _ := usage()
			for range 30 {
				start := time.Now()
				replay(request, response, count)
				samples = append(samples, float64(time.Since(start).Nanoseconds())/1e6)
			}
			cpuEnd, _ := usage()
			slices.Sort(samples)
			cases = append(cases, map[string]any{
				"request_bytes": len(request), "response_bytes": len(response), "frames": count,
				"p50_ms": (samples[14] + samples[15]) / 2, "p95_ms": samples[28], "cpu_total_ms": cpuEnd - cpuStart,
			})
		}
	}
	_, rssKiB := usage()
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(map[string]any{"cases": cases, "max_rss_kib": rssKiB}); err != nil {
		panic(err)
	}
}
