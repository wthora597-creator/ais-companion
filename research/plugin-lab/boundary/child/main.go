// Loopback comparison process for offline fixtures. It has no upstream transport.
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"example.com/ais-migration-lab/core"
)

func main() {
	probeToken := os.Getenv("AIS_BOUNDARY_TEST_TOKEN")
	if probeToken == "" {
		panic("missing per-run fixture token")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /fixture", func(w http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-Fixture-Token") != probeToken {
			http.Error(w, "fixture token required", http.StatusUnauthorized)
			return
		}
		defer request.Body.Close()
		result, err := core.Decode(http.MaxBytesReader(w, request.Body, 2<<20), nil)
		if err != nil {
			http.Error(w, "invalid offline packet", http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})
	server := http.Server{Handler: mux, ReadHeaderTimeout: 2 * time.Second, IdleTimeout: 3 * time.Second}
	fmt.Println(listener.Addr().String())
	if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
		panic(err)
	}
}
