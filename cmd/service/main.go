package main

import (
	"bufio"
	"bytes"
	"context"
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

	if len(os.Args) == 2 && os.Args[1] == "--validate-proxy" {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 65537))
		defer clear(raw)
		var cfg core.ProxyConfig
		if err != nil || len(raw) > 65536 || json.Unmarshal(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")), &cfg) != nil || core.ValidateProxyConfig(cfg) != nil {
			fmt.Println("invalid")
		} else {
			fmt.Println("ok")
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--check-account" {
		payload, err := io.ReadAll(io.LimitReader(os.Stdin, core.MaxAccountBytes+1))
		defer clear(payload)
		if err != nil {
			fmt.Println(core.AccountInvalid)
		} else {
			state, deviceBound := core.CheckAccountDetail(bytes.TrimPrefix(payload, []byte("\xef\xbb\xbf")))
			if state == core.AccountStored && deviceBound {
				fmt.Printf("%s bound\n", state)
			} else {
				fmt.Println(state)
			}
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--probe-subaccounts" {
		rawIn, err := io.ReadAll(io.LimitReader(os.Stdin, int64(base64.StdEncoding.EncodedLen(core.MaxAccountBytes)+8192)))
		defer clear(rawIn)
		var req struct {
			CredentialsBase64 string           `json:"credentials_base64"`
			ProxyConfig       core.ProxyConfig `json:"proxy_config"`
		}
		if err != nil || json.Unmarshal(bytes.TrimPrefix(rawIn, []byte("\xef\xbb\xbf")), &req) != nil {
			fmt.Println(`{"state":"invalid"}`)
			return
		}
		creds, derr := base64.StdEncoding.DecodeString(req.CredentialsBase64)
		defer clear(creds)
		if derr != nil {
			fmt.Println(`{"state":"invalid"}`)
			return
		}
		state, deviceBound := core.CheckAccountDetail(creds)
		if state != core.AccountStored && state != core.AccountMockReady {
			out, _ := json.Marshal(map[string]any{"state": state, "device_bound": deviceBound})
			fmt.Println(string(out))
			return
		}
		proxyURL, _ := core.ResolveProxyConfig(req.ProxyConfig)
		ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
		probed, _ := core.ProbeGoogleSubAccounts(ctx, creds, core.ProbeSubAccountsOptions{
			ProxyURL:          proxyURL,
			MaxAccounts:       15,
			MaxConsecutive401: 2,
		})
		cancel()
		out, _ := json.Marshal(map[string]any{
			"state":           state,
			"device_bound":    deviceBound || probed.DeviceBound,
			"session_anchor":  probed.SessionAnchor,
			"probe_reachable": probed.ProbeReachable,
			"skipped_403":     probed.Skipped403,
			"sub_accounts":    probed.SubAccounts,
		})
		fmt.Println(string(out))
		return
	}

	var settings struct {
		PairingKey           string                    `json:"pairingKey"`
		Listen               string                    `json:"listen"`
		ListenPort           int                       `json:"listenPort"`
		FixtureSessionExpiry int64                     `json:"fixtureSessionExpiry"`
		CacheDir             string                    `json:"cacheDir"`
		Proxy                string                    `json:"proxy"`
		ProxyConfig          core.ProxyConfig          `json:"proxyConfig"`
		Locale               string                    `json:"locale"`
		Timezone             string                    `json:"timezone"`
		MaxQueueSize         *int                      `json:"maxQueueSize"`
		QueueTimeoutMs       *int64                    `json:"queueTimeoutMs"`
		UpdateConfig         localapi.UpdateConfig     `json:"updateConfig"`
		KeepaliveConfig      *localapi.KeepaliveConfig `json:"keepaliveConfig,omitempty"`
		EventsSubscribe      bool                      `json:"eventsSubscribe"`
	}
	owner := bufio.NewReaderSize(os.Stdin, 64*1024)
	line, err := owner.ReadSlice('\n')
	if err != nil || json.Unmarshal(bytes.TrimPrefix(line, []byte("\xef\xbb\xbf")), &settings) != nil {
		fmt.Fprintln(os.Stderr, "start_error invalid_settings")
		os.Exit(1)
	}
	clear(line)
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
	var eventMu sync.Mutex
	var eventCh chan localapi.ControlEvent
	var eventDone chan struct{}
	var pendingDrops atomic.Uint64
	var srvRef atomic.Pointer[localapi.Service]
	if settings.EventsSubscribe {
		eventCh = make(chan localapi.ControlEvent, 128)
		eventDone = make(chan struct{})
		go func() {
			defer close(eventDone)
			for evt := range eventCh {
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
				if body, err := json.Marshal(evt); err == nil {
					emitLine("ctrl_event %s", body)
				}
			}
		}()
	}
	enqueueEvent := func(evt localapi.ControlEvent) {
		eventMu.Lock()
		defer eventMu.Unlock()
		if eventCh == nil || !readyEmitted.Load() {
			return
		}
		select {
		case eventCh <- evt:
		default:
			// Preserve the newest event. The writer may already have made room.
			select {
			case <-eventCh:
				pendingDrops.Add(1)
				if sv := srvRef.Load(); sv != nil {
					sv.RecordDroppedEvents(1)
				}
			default:
			}
			eventCh <- evt
		}
	}

	server, err := localapi.StartWithOptions(settings.Listen, settings.PairingKey, localapi.Options{
		DisableBrowserBridge: settings.KeepaliveConfig == nil,
		FixtureSessionExpiry: settings.FixtureSessionExpiry,
		Runtime: core.RuntimeConfig{
			CacheDir:    settings.CacheDir,
			Proxy:       settings.Proxy,
			ProxyConfig: settings.ProxyConfig,
			Locale:      settings.Locale,
			Timezone:    settings.Timezone,
		},
		Scheduler: schedCfg,
		Update:    settings.UpdateConfig,
		Keepalive: settings.KeepaliveConfig,
		OnAccountChange: func(snap localapi.AccountSnapshot) {
			if !readyEmitted.Load() {
				return
			}
			emitLine("account_status %s %d %d", snap.State, snap.ModelCount, boolFlag(snap.DeviceBound))
		},
		OnEvent: enqueueEvent,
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

	emitReply := func(resp localapi.ControlResponse) {
		if resp.ErrorCode != "" && resp.Explanation == nil {
			explanation := localapi.ExplainError(resp.ErrorCode)
			resp.Explanation = &explanation
		}
		if body, err := json.Marshal(resp); err == nil {
			emitLine("ctrl_reply %s", body)
		}
	}
	var commandsMu sync.Mutex
	var slowCommands sync.WaitGroup
	probeSlots := make(chan struct{}, 4)
	mutationSlot := make(chan struct{}, 1)
	updateCancelSlot := make(chan struct{}, 1)
	shuttingDown := false
	ownerClosed := make(chan struct{})
	go func() {
		defer close(ownerClosed)
		maxCommand := base64.StdEncoding.EncodedLen(core.MaxAccountBytes) + 4096
		for {
			line, oversized, id, err := readCommand(owner, maxCommand)
			if oversized {
				switch {
				case bytes.HasPrefix(line, []byte("account_load ")):
					emitLine("account_result %s", core.AccountInvalid)
				case bytes.HasPrefix(line, []byte("ctrl ")):
					emitReply(localapi.ControlResponse{ID: id, ErrorCode: "invalid_input", Error: "Control command exceeds the size limit."})
				}
				clear(line)
				if err != nil {
					return
				}
				continue
			}
			if len(line) == 0 && err != nil {
				return
			}
			line = bytes.TrimRight(line, "\r\n")
			switch {
			case bytes.HasPrefix(line, []byte("ctrl ")):
				raw := append([]byte(nil), line[len("ctrl "):]...)
				clear(line)
				var req struct{ ID, Method string }
				_ = json.Unmarshal(raw, &req)
				var slots chan struct{}
				switch req.Method {
				case "account.verify", "account.probe_subaccounts", "config.test_proxy", "service.health_check", "update.check", "extension.trigger_refresh", "extension.trigger_import":
					slots = probeSlots
				case "account.set_active", "account.clear_active", "account.refresh", "config.update_proxy", "config.reset_proxy":
					slots = mutationSlot
				case "update.cancel":
					slots = updateCancelSlot
				}
				if slots != nil {
					commandsMu.Lock()
					if shuttingDown {
						commandsMu.Unlock()
						clear(raw)
						return
					}
					select {
					case slots <- struct{}{}:
						slowCommands.Add(1)
						go func() {
							defer slowCommands.Done()
							defer func() { <-slots }()
							defer clear(raw)
							emitReply(server.HandleControl(raw))
						}()
					default:
						clear(raw)
						emitReply(localapi.ControlResponse{ID: req.ID, ErrorCode: "busy", Error: "A control operation of this kind is already running at capacity."})
					}
					commandsMu.Unlock()
				} else {
					emitReply(server.HandleControl(raw))
					clear(raw)
				}
			case bytes.HasPrefix(line, []byte("account_load ")):
				raw := line[len("account_load "):]
				payload := make([]byte, base64.StdEncoding.DecodedLen(len(raw)))
				size, err := base64.StdEncoding.Strict().Decode(payload, raw)
				state := core.AccountInvalid
				if err == nil && size <= core.MaxAccountBytes {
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
			clear(line)
			if err != nil {
				return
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
	commandsMu.Lock()
	shuttingDown = true
	commandsMu.Unlock()
	server.Stop()
	slowCommands.Wait()
	eventMu.Lock()
	readyEmitted.Store(false)
	if eventCh != nil {
		close(eventCh)
	}
	eventMu.Unlock()
	if eventDone != nil {
		<-eventDone
	}
	emitDiagnostic()
}

// readCommand drains oversized lines, retaining only their bounded prefix and
// the top-level control ID, which may follow a large params value.
func readCommand(input *bufio.Reader, limit int) (line []byte, oversized bool, id string, err error) {
	var scanner *controlIDScanner
	for {
		fragment, err := input.ReadSlice('\n')
		if !oversized {
			remaining := limit - len(line)
			if len(fragment) > remaining {
				line = append(line, fragment[:remaining]...)
				clear(fragment[:remaining])
				fragment = fragment[remaining:]
				oversized = true
				if raw, ok := bytes.CutPrefix(line, []byte("ctrl ")); ok {
					scanner = &controlIDScanner{}
					scanner.scan(raw)
				}
			} else {
				line = append(line, fragment...)
			}
		}
		if scanner != nil {
			scanner.scan(fragment)
		}
		clear(fragment)
		if err != bufio.ErrBufferFull {
			if scanner != nil {
				id = scanner.id
			}
			return line, oversized, id, err
		}
	}
}

type controlIDScanner struct {
	depth    int
	inString bool
	escaped  bool
	key      bool
	idValue  bool
	capture  bool
	// An ID can contain up to 256 decoded bytes, with six bytes per escape.
	token [256*6 + 2]byte
	size  int
	id    string
}

func (s *controlIDScanner) scan(fragment []byte) {
	for _, b := range fragment {
		if s.inString {
			if s.capture && s.size <= len(s.token) {
				if s.size < len(s.token) {
					s.token[s.size] = b
				}
				s.size++
			}
			switch {
			case s.escaped:
				s.escaped = false
			case b == '\\':
				s.escaped = true
			case b == '"':
				s.inString = false
				if s.capture {
					s.finishString()
				}
			}
			continue
		}
		switch b {
		case '"':
			s.inString = true
			s.capture = s.depth == 1 && (s.key || s.idValue)
			s.size = 1
			s.token[0] = '"'
		case '{', '[':
			s.depth++
			if s.depth == 1 {
				s.key = b == '{'
			}
		case '}', ']':
			s.depth--
			if s.depth <= 0 {
				return
			}
		case ',':
			if s.depth == 1 {
				s.key = true
				s.idValue = false
			}
		}
	}
}

func (s *controlIDScanner) finishString() {
	var value string
	valid := s.size <= len(s.token) && json.Unmarshal(s.token[:s.size], &value) == nil
	clear(s.token[:])
	if s.key {
		s.key = false
		s.idValue = valid && strings.EqualFold(value, "id")
	} else {
		if valid && len(value) <= 256 {
			s.id = value
		}
		s.idValue = false
	}
}
