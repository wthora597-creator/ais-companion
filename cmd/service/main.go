package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	_ "time/tzdata"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
	"github.com/Mag1cFall/AIStudio2API/companion/internal/localapi"
)

func main() {
	// Never leak upstream internal logs, cookies, or URLs into stderr/stdout.
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))

	if len(os.Args) == 2 && os.Args[1] == "--check-account" {
		payload, err := io.ReadAll(io.LimitReader(os.Stdin, core.MaxAccountBytes+1))
		defer clear(payload)
		if err != nil {
			fmt.Println(core.AccountInvalid)
		} else {
			state, deviceBound := core.CheckAccountDetail(payload)
			if state == core.AccountStored && deviceBound {
				fmt.Printf("%s bound\n", state)
			} else {
				fmt.Println(state)
			}
		}
		return
	}
	var settings struct {
		PairingKey           string `json:"pairingKey"`
		Listen               string `json:"listen"`
		FixtureSessionExpiry int64  `json:"fixtureSessionExpiry"`
		CacheDir             string `json:"cacheDir"`
		Proxy                string `json:"proxy"`
	}
	owner := bufio.NewReader(os.Stdin)
	line, err := owner.ReadSlice('\n')
	if err != nil || json.Unmarshal(line, &settings) != nil {
		fmt.Fprintln(os.Stderr, "start_error invalid_settings")
		os.Exit(1)
	}
	if settings.Listen == "" {
		settings.Listen = core.Address
	}
	var stdoutMu sync.Mutex
	emitLine := func(format string, args ...any) {
		stdoutMu.Lock()
		defer stdoutMu.Unlock()
		fmt.Printf(format+"\n", args...)
	}
	boolFlag := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	server, err := localapi.StartWithOptions(settings.Listen, settings.PairingKey, localapi.Options{
		FixtureSessionExpiry: settings.FixtureSessionExpiry,
		Runtime: core.RuntimeConfig{
			CacheDir: settings.CacheDir,
			Proxy:    settings.Proxy,
		},
		OnAccountChange: func(snap localapi.AccountSnapshot) {
			emitLine("account_status %s %d %d", snap.State, snap.ModelCount, boolFlag(snap.DeviceBound))
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "start_error", localapi.StartErrorCode(err))
		os.Exit(1)
	}
	emitLine("ready %s", server.BaseURL())
	emitDiagnostic := func() {
		body, err := json.Marshal(server.Diagnostics())
		if err == nil {
			emitLine("diagnostics %s", body)
		}
	}
	ownerClosed := make(chan struct{})
	go func() {
		defer close(ownerClosed)
		commands := bufio.NewScanner(owner)
		commands.Buffer(make([]byte, 4096), base64.StdEncoding.EncodedLen(core.MaxAccountBytes)+128)
		for commands.Scan() {
			line := commands.Bytes()
			switch {
			case bytes.HasPrefix(line, []byte("account_load ")):
				raw := line[len("account_load "):]
				payload := make([]byte, base64.StdEncoding.DecodedLen(len(raw)))
				size, err := base64.StdEncoding.Strict().Decode(payload, raw)
				state := core.AccountInvalid
				if err == nil {
					state = server.SetAccount(payload[:size])
				}
				clear(payload)
				clear(raw)
				emitLine("account_result %s", state)
			case bytes.Equal(line, []byte("account_refresh")):
				emitLine("account_result %s", server.RefreshAccount())
			case bytes.Equal(line, []byte("account_clear")):
				emitLine("account_result %s", server.ClearAccount())
			case bytes.Equal(line, []byte("account_status")):
				snap := server.AccountInfo()
				emitLine("account_status %s %d %d", snap.State, snap.ModelCount, boolFlag(snap.DeviceBound))
			case bytes.Equal(line, []byte("diagnostics")):
				emitDiagnostic()
			default:
				if value, ok := strings.CutPrefix(string(line), "fixture_session "); ok {
					expiry, err := strconv.ParseInt(value, 10, 64)
					if err != nil {
						expiry = 0
					}
					server.SetFixtureSession(expiry)
				}
			}
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	select {
	case <-ownerClosed:
	case <-sig:
	}
	server.Stop()
	emitDiagnostic()
}
