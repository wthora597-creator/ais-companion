package localapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

type gatedEngine struct {
	mu      sync.Mutex
	order   []string
	active  atomic.Int32
	maxSeen atomic.Int32
	gates   map[string]chan struct{}
	entered chan string
}

func newGatedEngine() *gatedEngine {
	return &gatedEngine{
		gates:   make(map[string]chan struct{}),
		entered: make(chan string, 32),
	}
}

func (e *gatedEngine) Name() string { return "gated-engine" }
func (e *gatedEngine) Close()       {}

func (e *gatedEngine) setGate(tag string) chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	ch := make(chan struct{})
	e.gates[tag] = ch
	return ch
}

func (e *gatedEngine) Generate(ctx context.Context, messages []core.Message, emit func(string) error) (string, error) {
	cur := e.active.Add(1)
	defer e.active.Add(-1)
	for {
		prev := e.maxSeen.Load()
		if cur <= prev || e.maxSeen.CompareAndSwap(prev, cur) {
			break
		}
	}
	tag := strings.TrimSpace(messages[len(messages)-1].Content)
	e.mu.Lock()
	e.order = append(e.order, tag)
	gate := e.gates[tag]
	e.mu.Unlock()

	select {
	case e.entered <- tag:
	default:
	}

	if tag == "fail" {
		return "", core.ErrNetwork
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if err := emit("ok:" + tag); err != nil {
		return "", err
	}
	return "stop", nil
}

func TestSchedulerFIFOQueueFullTimeoutAndCancel(t *testing.T) {
	eng := newGatedEngine()
	gate1 := eng.setGate("req1")
	key := pairingKey(t)

	s, err := startWithOptions("127.0.0.1:0", key, func() (core.Generator, error) { return eng, nil }, Options{
		Scheduler: SchedulerConfig{MaxQueueSize: 2, QueueTimeout: 2 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	post := func(ctx context.Context, tag string) (int, string, error) {
		body := fmt.Sprintf(`{"model":"ais-offline","stream":false,"messages":[{"role":"user","content":%q}]}`, tag)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.BaseURL()+"/chat/completions", strings.NewReader(body))
		if err != nil {
			return 0, "", err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		raw, rerr := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw), rerr
	}

	// Start req1 which holds the single execution slot.
	var wg sync.WaitGroup
	var res1Status int
	var res1Body string
	wg.Add(1)
	go func() {
		defer wg.Done()
		res1Status, res1Body, _ = post(context.Background(), "req1")
	}()
	if entered := <-eng.entered; entered != "req1" {
		t.Fatalf("expected req1 to enter first, got %s", entered)
	}

	// Queue req2 (normal), req3 (will be cancelled while queued), then req4 (should get 429 queue_full).
	var res2Status int
	var res2Body string
	wg.Add(1)
	go func() {
		defer wg.Done()
		res2Status, res2Body, _ = post(context.Background(), "req2")
	}()

	waitQueue := func(want int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if s.SchedulerSnapshot().Queued == want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("expected queued=%d, got %d", want, s.SchedulerSnapshot().Queued)
	}
	waitQueue(1)

	ctx3, cancel3 := context.WithCancel(context.Background())
	var err3 error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _, err3 = post(ctx3, "req3")
	}()
	waitQueue(2)

	// 4th request exceeds MaxQueueSize=2 -> immediate 429 queue_full.
	st4, body4, err4 := post(context.Background(), "req4")
	if err4 != nil || st4 != http.StatusTooManyRequests || !strings.Contains(body4, "queue_full") {
		t.Fatalf("expected 429 queue_full, got %d %s (%v)", st4, body4, err4)
	}

	// Cancel req3 while queued -> immediately leaves queue without waiting for req1.
	cancel3()
	waitQueue(1)

	// Queue a failing request ("fail") and a follow-up ("req5") to verify queue continues after upstream error.
	var stFail int
	wg.Add(1)
	go func() {
		defer wg.Done()
		stFail, _, _ = post(context.Background(), "fail")
	}()
	waitQueue(2)

	// Release req1 -> req2 runs, then fail runs.
	close(gate1)
	wg.Wait()

	if res1Status != 200 || !strings.Contains(res1Body, "ok:req1") {
		t.Fatalf("req1 failed: %d %s", res1Status, res1Body)
	}
	if res2Status != 200 || !strings.Contains(res2Body, "ok:req2") {
		t.Fatalf("req2 failed: %d %s", res2Status, res2Body)
	}
	if err3 == nil {
		t.Fatal("expected cancelled req3 to fail on client side")
	}
	if stFail != http.StatusBadGateway {
		t.Fatalf("expected fail request 502, got %d", stFail)
	}

	// Follow-up request succeeds cleanly after upstream error.
	st5, body5, err5 := post(context.Background(), "req5")
	if err5 != nil || st5 != 200 || !strings.Contains(body5, "ok:req5") {
		t.Fatalf("req5 after error failed: %d %s (%v)", st5, body5, err5)
	}

	// Verify strict single upstream concurrency.
	if eng.maxSeen.Load() != 1 {
		t.Fatalf("upstream concurrency exceeded 1: %d", eng.maxSeen.Load())
	}
	eng.mu.Lock()
	order := append([]string(nil), eng.order...)
	eng.mu.Unlock()
	if strings.Join(order, ",") != "req1,req2,fail,req5" {
		t.Fatalf("unexpected FIFO execution order: %v", order)
	}

	// Queue timeout check (short timeout 1s).
	s.UpdateSchedulerConfig(SchedulerConfig{MaxQueueSize: 2, QueueTimeout: 1 * time.Second})
	gateHold := eng.setGate("hold-timeout")
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _, _ = post(context.Background(), "hold-timeout")
	}()
	for got := ""; got != "hold-timeout"; {
		got = <-eng.entered
	}

	stTimeout, bodyTimeout, errTimeout := post(context.Background(), "will-timeout")
	close(gateHold)
	wg.Wait()
	if errTimeout != nil || stTimeout != http.StatusGatewayTimeout || !strings.Contains(bodyTimeout, "queue_timeout") {
		t.Fatalf("expected 504 queue_timeout, got %d %s (%v)", stTimeout, bodyTimeout, errTimeout)
	}

	qSnap := s.SchedulerSnapshot()
	if qSnap.RejectedFull < 1 || qSnap.TimedOut < 1 || qSnap.Cancelled < 1 || qSnap.Completed < 4 {
		t.Fatalf("unexpected scheduler counters: %#v", qSnap)
	}
}

func TestCancelActiveDuringQueueHandoff(t *testing.T) {
	queued := make(chan struct{})
	resume := make(chan struct{})
	rs := newRequestScheduler(DefaultSchedulerConfig(), func(snap QueueSnapshot) {
		if snap.Queued == 1 {
			close(queued)
			<-resume
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	first, _, err := rs.Acquire(ctx, "first", "", "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		next, _, err := rs.Acquire(ctx, "next", "", "")
		if err == nil {
			err = next.Ctx.Err()
			next.Release("cancelled")
		}
		done <- err
	}()
	select {
	case <-queued:
	case <-ctx.Done():
		close(resume)
		first.Release("cancelled")
		t.Fatal("second request did not queue")
	}
	first.Release("completed")
	cancelled := rs.CancelActive()
	close(resume)
	if err := <-done; !cancelled || !errors.Is(err, context.Canceled) {
		t.Fatalf("handed-off lease was not cancelled: cancelled=%v err=%v", cancelled, err)
	}
}

func TestPortRebindAndRollback(t *testing.T) {
	key := pairingKey(t)
	s, err := Start("127.0.0.1:0", key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	oldPort := s.Port()
	oldURL := s.BaseURL()

	// Occupy a port to verify rollback on conflict.
	blocker, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	occupiedPort := blocker.Addr().(*net.TCPAddr).Port

	if err := s.RebindPort(occupiedPort); !errors.Is(err, ErrPortUnavailable) {
		t.Fatalf("expected ErrPortUnavailable on occupied port, got %v", err)
	}
	if s.Port() != oldPort || s.BaseURL() != oldURL {
		t.Fatalf("port changed despite conflict: %d vs %d", s.Port(), oldPort)
	}
	// Old port still serves.
	res := send(t, http.MethodGet, oldURL+"/models", key, "", "", "")
	if res.StatusCode != 200 {
		t.Fatalf("old port stopped working after failed rebind: %d", res.StatusCode)
	}

	// Pick a free port, release it, and rebind to it.
	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	newPort := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()

	if err := s.RebindPort(newPort); err != nil {
		t.Fatalf("rebind to free port %d failed: %v", newPort, err)
	}
	if s.Port() != newPort || s.BaseURL() != fmt.Sprintf("http://127.0.0.1:%d/v1", newPort) {
		t.Fatalf("unexpected new endpoint: %d %s", s.Port(), s.BaseURL())
	}

	// New port serves and enforces Host header for new port.
	res = send(t, http.MethodGet, s.BaseURL()+"/models", key, "", "", "")
	if res.StatusCode != 200 {
		t.Fatalf("new port failed: %d", res.StatusCode)
	}
	res = send(t, http.MethodGet, s.BaseURL()+"/models", key, fmt.Sprintf("127.0.0.1:%d", oldPort), "", "")
	if res.StatusCode != 403 {
		t.Fatalf("expected 403 for stale Host header after rebind, got %d", res.StatusCode)
	}

	// Invalid ports rejected.
	if err := s.RebindPort(80); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("expected invalid port error for 80, got %v", err)
	}
}

type mockMultiAccountRuntime struct {
	id         string
	models     []core.ModelInfo
	cacheWiped atomic.Bool
	closed     atomic.Bool
	holdCh     chan struct{}
	releaseCh  chan struct{}
}

func (r *mockMultiAccountRuntime) Online() bool      { return true }
func (r *mockMultiAccountRuntime) DeviceBound() bool { return false }
func (r *mockMultiAccountRuntime) Models() []core.ModelInfo {
	return append([]core.ModelInfo(nil), r.models...)
}
func (r *mockMultiAccountRuntime) Refresh(context.Context) (core.AccountState, error) {
	return core.AccountOnlineReady, nil
}
func (r *mockMultiAccountRuntime) ClearSessionCache() {
	r.cacheWiped.Store(true)
}
func (r *mockMultiAccountRuntime) Close() {
	r.closed.Store(true)
}
func (r *mockMultiAccountRuntime) Generate(
	ctx context.Context,
	model string,
	messages []core.Message,
	_ core.GenerateOptions,
	emit func(core.StreamChunk) error,
) (core.GenerateResult, error) {
	prompt := strings.TrimSpace(messages[len(messages)-1].Content)
	switch prompt {
	case "perm-denied":
		return core.GenerateResult{}, &core.UpstreamError{
			Cause:   core.ErrModelPermissionDenied,
			Code:    "model_permission_denied",
			Message: "model permission denied",
		}
	case "quota":
		return core.GenerateResult{}, core.ErrQuota
	case "hold":
		if r.holdCh != nil {
			select {
			case r.holdCh <- struct{}{}:
			default:
			}
		}
		if r.releaseCh != nil {
			select {
			case <-r.releaseCh:
			case <-ctx.Done():
				return core.GenerateResult{}, ctx.Err()
			}
		} else {
			<-ctx.Done()
			return core.GenerateResult{}, ctx.Err()
		}
	}
	if err := emit(core.StreamChunk{Text: "from:" + r.id + ":" + model}); err != nil {
		return core.GenerateResult{}, err
	}
	return core.GenerateResult{
		FinishReason: "stop",
		Usage: &core.Usage{
			PromptTokens:     10,
			CompletionTokens: 5,
			TotalTokens:      15,
			Source:           core.UsageSourceUpstream,
		},
	}, nil
}

func TestModelAvailabilityIsolationAndAccountSwitchTransaction(t *testing.T) {
	key := pairingKey(t)
	s, err := Start("127.0.0.1:0", key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	rtA := &mockMultiAccountRuntime{
		id: "acct_a",
		models: []core.ModelInfo{
			{ID: "gemini-flash-latest", DisplayName: "Gemini Flash Latest", OwnedBy: "google", SupportsTools: true, Capabilities: core.ModelCapabilities{Tools: true, StructuredOutput: true, Thinking: true}},
			{ID: "gemini-restricted-model", DisplayName: "Restricted Model", OwnedBy: "google", SupportsTools: true, Capabilities: core.ModelCapabilities{Tools: true, StructuredOutput: true}},
		},
		holdCh:    make(chan struct{}, 1),
		releaseCh: make(chan struct{}),
	}
	s.account.update.Lock()
	s.replaceAccountLocked("acct_a", "Account A", core.AccountOnlineReady, rtA, "")
	s.account.update.Unlock()

	// Model named *-latest must NOT be blocked by name heuristics.
	res := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "",
		`{"model":"gemini-flash-latest","stream":false,"messages":[{"role":"user","content":"hello"}]}`)
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || !strings.Contains(string(raw), "from:acct_a:gemini-flash-latest") {
		t.Fatalf("latest model failed: %d %s", res.StatusCode, raw)
	}

	// Single-model PERMISSION_DENIED marks ONLY that model permission_denied;
	// account remains online_ready and other models stay callable!
	res = send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "",
		`{"model":"gemini-restricted-model","stream":false,"messages":[{"role":"user","content":"perm-denied"}]}`)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 model_permission_denied, got %d", res.StatusCode)
	}
	if s.AccountStatus() != core.AccountOnlineReady {
		t.Fatalf("single-model permission_denied must NOT invalidate account, got %s", s.AccountStatus())
	}
	models := s.ModelRecords("acct_a")
	byID := map[string]ModelRecord{}
	for _, m := range models {
		byID[m.ID] = m
	}
	if byID["gemini-flash-latest"].Status != ModelStatusAvailable {
		t.Fatalf("expected gemini-flash-latest available, got %#v", byID["gemini-flash-latest"])
	}
	if byID["gemini-restricted-model"].Status != ModelStatusPermissionDenied {
		t.Fatalf("expected gemini-restricted-model permission_denied, got %#v", byID["gemini-restricted-model"])
	}

	// User hides gemini-restricted-model -> excluded from /v1/models, then unhide restores it.
	if !s.SetModelHidden("acct_a", "gemini-restricted-model", true) {
		t.Fatal("failed to hide model")
	}
	res = send(t, http.MethodGet, s.BaseURL()+"/models", key, "", "", "")
	mBody, _ := io.ReadAll(res.Body)
	if strings.Contains(string(mBody), "gemini-restricted-model") {
		t.Fatalf("hidden model still listed in /v1/models: %s", mBody)
	}
	s.ResetModelStates("acct_a", true)
	res = send(t, http.MethodGet, s.BaseURL()+"/models", key, "", "", "")
	mBody, _ = io.ReadAll(res.Body)
	if !strings.Contains(string(mBody), "gemini-restricted-model") {
		t.Fatalf("reset model states did not unhide model: %s", mBody)
	}

	// ClearAccountCache wipes runtime session cache.
	if !s.ClearAccountCache("acct_a") || !rtA.cacheWiped.Load() {
		t.Fatal("ClearAccountCache did not wipe runtime session cache")
	}

	// Busy check & transaction boundary during active generation + queued request.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		r := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "",
			`{"model":"gemini-flash-latest","stream":false,"messages":[{"role":"user","content":"hold"}]}`)
		_, _ = io.Copy(io.Discard, r.Body)
	}()
	<-rtA.holdCh

	// Enqueue a second request bound to acct_a.
	var queuedStatus int
	var queuedBody string
	wg.Add(1)
	go func() {
		defer wg.Done()
		r := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "",
			`{"model":"gemini-flash-latest","stream":false,"messages":[{"role":"user","content":"queued-a"}]}`)
		queuedStatus = r.StatusCode
		b, _ := io.ReadAll(r.Body)
		queuedBody = string(b)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && s.SchedulerSnapshot().Queued < 1 {
		time.Sleep(5 * time.Millisecond)
	}

	if !s.ActiveAccountBusy() {
		t.Fatal("expected ActiveAccountBusy() == true while request running")
	}
	// Non-forced clear fails with ErrAccountBusy and leaves active account intact.
	if err := s.ClearActiveAccount(false); !errors.Is(err, ErrAccountBusy) {
		t.Fatalf("expected ErrAccountBusy on non-forced clear, got %v", err)
	}

	// Forced clear cancels queued acct_a request (zero cross-account leak!) and closes rtA.
	if err := s.ClearActiveAccount(true); err != nil {
		t.Fatalf("forced clear failed: %v", err)
	}
	wg.Wait()
	if !rtA.closed.Load() {
		t.Fatal("expected rtA to be closed after forced clear")
	}
	if queuedStatus != http.StatusForbidden || !strings.Contains(queuedBody, "account_session_ended") {
		t.Fatalf("queued request should be rejected on account switch, got %d %s", queuedStatus, queuedBody)
	}
}

func TestHistoryBoundsRedactionAndControlRPC(t *testing.T) {
	key := pairingKey(t)
	s, err := StartWithOptions("127.0.0.1:0", key, Options{HistoryLimit: 100})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	const secretPrompt = "MY-SUPER-SECRET-PROMPT-999"
	for i := 0; i < 115; i++ {
		payload := fmt.Sprintf(`{"model":"ais-offline","stream":false,"messages":[{"role":"user","content":"%s-%d"}]}`, secretPrompt, i)
		res := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "", payload)
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("req %d failed: %d", i, res.StatusCode)
		}
	}

	history := s.RequestHistory(0)
	if len(history) != 100 {
		t.Fatalf("expected bounded history of 100 entries, got %d", len(history))
	}
	export := s.ExportRedactedDiagnostics()
	rawExport, err := json.Marshal(export)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawExport, []byte(secretPrompt)) || bytes.Contains(rawExport, []byte(key)) {
		t.Fatal("sensitive prompt or pairing key leaked into diagnostic export")
	}

	// Verify Control RPC commands.
	callCtrl := func(method string, params any) ControlResponse {
		t.Helper()
		rawParams, _ := json.Marshal(params)
		reqBytes, _ := json.Marshal(ControlRequest{ID: "1", Method: method, Params: rawParams})
		return s.HandleControl(reqBytes)
	}

	if resp := callCtrl("service.status", nil); !resp.OK {
		t.Fatalf("service.status failed: %#v", resp)
	}
	if resp := callCtrl("errors.catalog", nil); !resp.OK {
		t.Fatalf("errors.catalog failed: %#v", resp)
	}
	if resp := callCtrl("errors.explain", map[string]string{"code": "model_permission_denied"}); !resp.OK {
		t.Fatalf("errors.explain failed: %#v", resp)
	}
	if resp := callCtrl("config.update_proxy", map[string]any{
		"proxy": core.ProxyConfig{
			Mode:     core.ProxyModeHTTP,
			Scheme:   "http",
			Host:     "127.0.0.1",
			Port:     7890,
			Username: "u1",
			Password: "proxy-secret-password",
		},
	}); !resp.OK {
		t.Fatalf("config.update_proxy failed: %#v", resp)
	} else {
		b, _ := json.Marshal(resp)
		if bytes.Contains(b, []byte("proxy-secret-password")) {
			t.Fatal("proxy password leaked in control response")
		}
	}
	if resp := callCtrl("history.clear", nil); !resp.OK || len(s.RequestHistory(0)) != 0 {
		t.Fatalf("history.clear failed: %#v", resp)
	}

	// High-contention -race check across chat, diagnostics, scheduler status, history, and control.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.BaseURL()+"/chat/completions",
				strings.NewReader(`{"model":"ais-offline","stream":false,"messages":[{"role":"user","content":"race"}]}`))
			req.Header.Set("Authorization", "Bearer "+key)
			if r, err := http.DefaultClient.Do(req); err == nil {
				_, _ = io.Copy(io.Discard, r.Body)
				r.Body.Close()
			}
			_ = s.Diagnostics()
			_ = s.SchedulerSnapshot()
			_ = s.RequestHistory(10)
			_ = callCtrl("queue.status", nil)
			_ = base64.StdEncoding.EncodeToString([]byte("noop"))
		}(i)
	}
	wg.Wait()
}
