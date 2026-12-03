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
	"sync/atomic"
	"time"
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
		PairingKey           string           `json:"pairingKey"`
		Listen               string           `json:"listen"`
		ListenPort           int              `json:"listenPort"`
		FixtureSessionExpiry int64            `json:"fixtureSessionExpiry"`
		CacheDir             string           `json:"cacheDir"`
		Proxy                string           `json:"proxy"`
		ProxyConfig          core.ProxyConfig `json:"proxyConfig"`
		MaxQueueSize         *int             `json:"maxQueueSize"`
		QueueTimeoutMs       *int64           `json:"queueTimeoutMs"`
		EventsSubscribe      bool             `json:"eventsSubscribe"`
	}
	owner := bufio.NewReader(os.Stdin)
	line, err := owner.ReadSlice('\n')
	if err != nil || json.Unmarshal(line, &settings) != nil {
		fmt.Fprintln(os.Stderr, "start_error invalid_settings")
		os.Exit(1)
	}
	if settings.Listen == "" {
		if settings.ListenPort > 0 {
			settings.Listen = fmt.Sprintf("127.0.0.1:%d", settings.ListenPort)
		} else {
			settings.Listen = core.Address
		}
	}

	schedCfg := localapi.DefaultSchedulerConfig()
	if settings.MaxQueueSize != nil {
		schedCfg.MaxQueueSize = *settings.MaxQueueSize
	}
	if settings.QueueTimeoutMs != nil && *settings.QueueTimeoutMs > 0 {
		schedCfg.QueueTimeout = time.Duration(*settings.QueueTimeoutMs) * time.Millisecond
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

	var readyEmitted atomic.Bool
	var eventCh chan string
	var eventDone chan struct{}
	var pendingDrops atomic.Uint64
	var srvRef atomic.Pointer[localapi.Service]
	if settings.EventsSubscribe {
		eventCh = make(chan string, 128)
		eventDone = make(chan struct{})
		go func() {
			defer close(eventDone)
			for msg := range eventCh {
				if dropped := pendingDrops.Swap(0); dropped > 0 {
					var latestSeq uint64
					if sv := srvRef.Load(); sv != nil {
						if v, ok := sv.EventStreamStatus()["latest_seq"].(uint64); ok {
							latestSeq = v
						}
					}
					overflowEvt := localapi.ControlEvent{
						Type:        localapi.EventOverflowResync,
						TimestampMs: time.Now().UnixMilli(),
						Payload: map[string]any{
							"dropped_count":   dropped,
							"resync_required": true,
							"latest_seq":      latestSeq,
						},
					}
					if body, merr := json.Marshal(overflowEvt); merr == nil {
						emitLine("ctrl_event %s", body)
					}
				}
				emitLine("%s", msg)
			}
		}()
	}
	enqueueEvent := func(line string) {
		if eventCh == nil || !readyEmitted.Load() {
			return
		}
		select {
		case eventCh <- line:
		default:
			// Never block request scheduling or core state transitions when UI
			// is slow or unsubscribed; track drops and trigger resync notice.
			pendingDrops.Add(1)
			if sv := srvRef.Load(); sv != nil {
				sv.RecordDroppedEvents(1)
			}
		}
	}

	server, err := localapi.StartWithOptions(settings.Listen, settings.PairingKey, localapi.Options{
		FixtureSessionExpiry: settings.FixtureSessionExpiry,
		Runtime: core.RuntimeConfig{
			CacheDir:    settings.CacheDir,
			Proxy:       settings.Proxy,
			ProxyConfig: settings.ProxyConfig,
		},
		Scheduler: schedCfg,
		OnAccountChange: func(snap localapi.AccountSnapshot) {
			if !readyEmitted.Load() {
				return
			}
			emitLine("account_status %s %d %d", snap.State, snap.ModelCount, boolFlag(snap.DeviceBound))
		},
		OnEvent: func(evt localapi.ControlEvent) {
			if !settings.EventsSubscribe || !readyEmitted.Load() {
				return
			}
			if body, merr := json.Marshal(evt); merr == nil {
				enqueueEvent("ctrl_event " + string(body))
			}
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "start_error", localapi.StartErrorCode(err))
		os.Exit(1)
	}
	srvRef.Store(server)
	emitLine("ready %s", server.BaseURL())
	readyEmitted.Store(true)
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
		commands.Buffer(make([]byte, 4096), base64.StdEncoding.EncodedLen(core.MaxAccountBytes)+4096)
		for commands.Scan() {
			line := commands.Bytes()
			switch {
			case bytes.HasPrefix(line, []byte("ctrl ")):
				raw := append([]byte(nil), line[len("ctrl "):]...)
				resp := server.HandleControl(raw)
				clear(raw)
				clear(line)
				if body, merr := json.Marshal(resp); merr == nil {
					emitLine("ctrl_reply %s", body)
				}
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
	readyEmitted.Store(false)
	if eventCh != nil {
		close(eventCh)
		<-eventDone
	}
	emitDiagnostic()
}
