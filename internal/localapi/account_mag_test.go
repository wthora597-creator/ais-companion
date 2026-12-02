//go:build mag

package localapi

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

const mockSession = `{"cookies":[{"name":"ais_mock_session","value":"valid","domain":"ais-companion.invalid","path":"/","expires":-1}],"origins":[]}`
const fakeGoogleCookies = "SAPISID=ais-canary-01; __Secure-1PAPISID=ais-canary-02; __Secure-3PAPISID=ais-canary-03; __Secure-1PSID=ais-canary-04"

type stubOnlineRuntime struct {
	mu           sync.Mutex
	models       []core.ModelInfo
	deviceBound  bool
	lastMessages []core.Message
	lastOpts     core.GenerateOptions
	closed       atomic.Bool
	holdCh       chan struct{}
	canceledCh   chan struct{}
	refreshCount atomic.Int32
}

func (r *stubOnlineRuntime) Online() bool      { return true }
func (r *stubOnlineRuntime) DeviceBound() bool { return r.deviceBound }

func (r *stubOnlineRuntime) Models() []core.ModelInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]core.ModelInfo(nil), r.models...)
}

func (r *stubOnlineRuntime) Generate(
	ctx context.Context,
	_ string,
	messages []core.Message,
	opts core.GenerateOptions,
	emit func(core.StreamChunk) error,
) (core.GenerateResult, error) {
	r.mu.Lock()
	r.lastMessages = append([]core.Message(nil), messages...)
	r.lastOpts = opts
	r.mu.Unlock()
	last := messages[len(messages)-1].Content
	switch strings.TrimSpace(last) {
	case "[online:quota]":
		return core.GenerateResult{}, core.ErrQuota
	case "[online:network]":
		return core.GenerateResult{}, core.ErrNetwork
	case "[online:expired]":
		return core.GenerateResult{}, core.ErrAccountExpired
	case "[online:restricted]":
		return core.GenerateResult{}, core.ErrAccountRestricted
	case "[online:rpc3]":
		return core.GenerateResult{}, &core.UpstreamError{Code: "upstream_rpc_3"}
	case "[online:hold]":
		if err := emit(core.StreamChunk{Reasoning: "thinking..."}); err != nil {
			return core.GenerateResult{}, err
		}
		if err := emit(core.StreamChunk{Text: "首片"}); err != nil {
			return core.GenerateResult{}, err
		}
		if r.holdCh != nil {
			select {
			case r.holdCh <- struct{}{}:
			default:
			}
		}
		<-ctx.Done()
		if r.canceledCh != nil {
			select {
			case r.canceledCh <- struct{}{}:
			default:
			}
		}
		return core.GenerateResult{}, ctx.Err()
	default:
		if err := emit(core.StreamChunk{Reasoning: "先思考一下"}); err != nil {
			return core.GenerateResult{}, err
		}
		if err := emit(core.StreamChunk{Text: "在线回复："}); err != nil {
			return core.GenerateResult{}, err
		}
		if err := emit(core.StreamChunk{Text: last}); err != nil {
			return core.GenerateResult{}, err
		}
		return core.GenerateResult{FinishReason: "stop"}, nil
	}
}

func (r *stubOnlineRuntime) Refresh(_ context.Context) (core.AccountState, error) {
	r.refreshCount.Add(1)
	r.mu.Lock()
	r.models = []core.ModelInfo{
		{ID: "gemini-2.5-pro", OwnedBy: "google"},
		{ID: "gemini-2.5-flash", OwnedBy: "google"},
		{ID: "gemini-3-flash-preview", OwnedBy: "google"},
	}
	r.mu.Unlock()
	return core.AccountOnlineReady, nil
}

func (r *stubOnlineRuntime) Close() {
	r.closed.Store(true)
}

func waitAccountState(t *testing.T, s *Service, want core.AccountState) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s.AccountStatus() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for account state %q, got %q", want, s.AccountStatus())
}

func TestMagManagedAccountLifecycle(t *testing.T) {
	key := pairingKey(t)
	service := func() *Service {
		t.Helper()
		s, err := Start("127.0.0.1:0", key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Stop)
		return s
	}
	s := service()
	read := func(method, path, token, body string, want int) string {
		t.Helper()
		result := send(t, method, s.BaseURL()+path, token, "", "", body)
		defer result.Body.Close()
		data, err := io.ReadAll(result.Body)
		if err != nil || result.StatusCode != want {
			t.Fatalf("unexpected account response status %d (want %d): %v %s", result.StatusCode, want, err, data)
		}
		if strings.Contains(string(data), "ais-canary-") || strings.Contains(string(data), "ais_mock_session") {
			t.Fatal("account material escaped through the paired API")
		}
		return string(data)
	}
	hasMock := func() bool {
		return strings.Contains(read("GET", "/models", key, "", 200), core.AccountModel)
	}
	mockRequest := strings.Replace(stream, core.Model, core.AccountModel, 1)
	if got, bound := core.CheckAccountDetail([]byte(fakeGoogleCookies)); got != core.AccountStored || bound {
		t.Fatalf("expected normal Google cookie check to return stored_offline non-bound, got %s bound=%v", got, bound)
	}
	if got, bound := core.CheckAccountDetail([]byte(fakeGoogleCookies + "; __Secure-1PSIDRTS=ais-canary-bound")); got != core.AccountStored || !bound {
		t.Fatalf("expected device-bound Google cookie to be accepted with warning flag, got %s bound=%v", got, bound)
	}
	if got := core.CheckAccount([]byte(`{"cookies":[{"name":"SAPISID","value":"ais-canary-01","domain":".google.com","path":"/","expires":-1}],"origins":[],"aistudio2api":{"chrome_oauth":"present"}}`)); got != core.AccountUnsupported {
		t.Fatalf("expected auth extension payload to remain unsupported, got %s", got)
	}
	read("GET", "/diagnostics", key, "", 200)
	read("POST", "/account_load", key, mockSession, 404)
	read("GET", "/models", "", "", 401)

	if got := s.SetAccount([]byte(mockSession)); got != core.AccountMockReady || !hasMock() {
		t.Fatalf("mock account startup failed: %s", got)
	}
	if got := s.SetAccount([]byte("malformed-canary")); got != core.AccountInvalid || !hasMock() {
		t.Fatalf("invalid replacement disturbed the active account: %s", got)
	}
	if output := read("POST", "/chat/completions", key, mockRequest, 200); !strings.Contains(output, "[DONE]") || !strings.Contains(output, "响应🙂") {
		t.Fatal("Mag account runtime did not complete the stream")
	}
	rejected := strings.Replace(mockRequest, "测试", "[ais-test:auth-expired]", 1)
	if output := read("POST", "/chat/completions", key, rejected, 403); !strings.Contains(output, "account_auth_expired") ||
		s.AccountStatus() != core.AccountExpired || hasMock() {
		t.Fatal("mock authentication rejection did not close the session")
	}
	if output := read("POST", "/chat/completions", key, stream, 200); !strings.Contains(output, "[DONE]") {
		t.Fatal("offline model did not survive account expiration")
	}

	s.Stop()
	s = service()
	if hasMock() {
		t.Fatal("account runtime persisted outside the platform owner")
	}
	if got := s.SetAccount([]byte(mockSession)); got != core.AccountMockReady {
		t.Fatalf("failed to restore the platform-provided mock account: %s", got)
	}
	held := strings.Replace(mockRequest, "测试", "[ais-test:hold]", 1)
	res := send(t, "POST", s.BaseURL()+"/chat/completions", key, "", "", held)
	reader := bufio.NewReader(res.Body)
	if frame, err := reader.ReadString('\n'); err != nil || !strings.Contains(frame, "本地") {
		t.Fatalf("failed to reach streamed account generation: %v", err)
	}
	if got := s.ClearAccount(); got != core.AccountEmpty || hasMock() || s.Diagnostics().Active {
		t.Fatalf("account logout did not drain generation: %s", got)
	}
	tail, err := io.ReadAll(reader)
	res.Body.Close()
	if err != nil || !strings.Contains(string(tail), "account_session_ended") || strings.Contains(string(tail), "[DONE]") {
		t.Fatalf("unexpected stream termination after logout: %v", err)
	}
	read("POST", "/chat/completions", key, stream, 200)
}

func TestOnlineAccountVerificationStreamingAndErrors(t *testing.T) {
	stub := &stubOnlineRuntime{
		models: []core.ModelInfo{
			{ID: "gemini-2.5-pro", OwnedBy: "google"},
			{ID: "gemini-2.5-flash", OwnedBy: "google"},
		},
		holdCh:     make(chan struct{}, 1),
		canceledCh: make(chan struct{}, 1),
	}
	var failFirst atomic.Bool
	failFirst.Store(true)
	prevHook := core.ConnectOnlineHook
	core.ConnectOnlineHook = func(_ context.Context, _ []byte, _ core.RuntimeConfig) (core.AccountState, core.AccountRuntime) {
		if failFirst.Swap(false) {
			return core.AccountNetworkError, nil
		}
		return core.AccountOnlineReady, stub
	}
	t.Cleanup(func() { core.ConnectOnlineHook = prevHook })

	key := pairingKey(t)
	s, err := Start("127.0.0.1:0", key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	read := func(method, path, body string, want int) string {
		t.Helper()
		res := send(t, method, s.BaseURL()+path, key, "", "", body)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s %s expected %d got %d: %v %s", method, path, want, res.StatusCode, err, data)
		}
		if strings.Contains(string(data), "ais-canary-") {
			t.Fatal("Google cookie canary leaked into HTTP response")
		}
		return string(data)
	}

	// 1. Initial network error -> RefreshAccount retries without re-importing.
	if got := s.SetAccount([]byte(fakeGoogleCookies)); got != core.AccountVerifying {
		t.Fatalf("expected verifying, got %s", got)
	}
	waitAccountState(t, s, core.AccountNetworkError)
	if got := s.RefreshAccount(); got != core.AccountVerifying {
		t.Fatalf("expected verifying on retry, got %s", got)
	}
	waitAccountState(t, s, core.AccountOnlineReady)

	// 2. Real models appear first in /v1/models and /health shows online mode.
	modelsJSON := read("GET", "/models", "", 200)
	if !strings.Contains(modelsJSON, "gemini-2.5-pro") || !strings.Contains(modelsJSON, `"owned_by":"google"`) {
		t.Fatalf("missing online models: %s", modelsJSON)
	}
	healthRes := send(t, "GET", strings.TrimSuffix(s.BaseURL(), "/v1")+"/health", "", "", "http://127.0.0.1:8000", "")
	healthBody, _ := io.ReadAll(healthRes.Body)
	healthRes.Body.Close()
	if !strings.Contains(string(healthBody), `"mode":"online"`) || !strings.Contains(string(healthBody), `"online_models":2`) {
		t.Fatalf("unexpected online health payload: %s", healthBody)
	}

	// 3. Multi-turn conversation with array content, developer role, and sampling params.
	multiTurn := `{
		"model":"gemini-2.5-pro",
		"stream":true,
		"temperature":0.7,
		"top_p":0.9,
		"max_tokens":512,
		"stop":["END"],
		"reasoning_effort":"medium",
		"messages":[
			{"role":"developer","content":"你是一位助手"},
			{"role":"user","content":"第一轮你好"},
			{"role":"assistant","content":"你好！"},
			{"role":"user","content":[{"type":"text","text":"第二轮"},{"type":"text","text":"继续聊天"}]}
		]
	}`
	streamOut := read("POST", "/chat/completions", multiTurn, 200)
	if !strings.Contains(streamOut, `"reasoning_content":"先思考一下"`) ||
		!strings.Contains(streamOut, `"content":"在线回复："`) ||
		!strings.Contains(streamOut, `"content":"第二轮继续聊天"`) ||
		!strings.Contains(streamOut, `"finish_reason":"stop"`) ||
		!strings.Contains(streamOut, "data: [DONE]") {
		t.Fatalf("unexpected online SSE output: %s", streamOut)
	}
	stub.mu.Lock()
	if len(stub.lastMessages) != 4 || stub.lastOpts.Temperature == nil || *stub.lastOpts.Temperature != 0.7 ||
		stub.lastOpts.MaxTokens == nil || *stub.lastOpts.MaxTokens != 512 ||
		len(stub.lastOpts.Stop) != 1 || stub.lastOpts.Stop[0] != "END" {
		stub.mu.Unlock()
		t.Fatalf("multi-turn messages or options not forwarded: %#v %#v", stub.lastMessages, stub.lastOpts)
	}
	stub.mu.Unlock()

	// Verify diagnostics report online path and zero leaked secrets.
	diagJSON := read("GET", "/diagnostics", "", 200)
	var diag Diagnostic
	if err := json.Unmarshal([]byte(diagJSON), &diag); err != nil {
		t.Fatal(err)
	}
	if diag.Mode != "online" || diag.AccountState != "online_ready" || diag.OnlineModels != 2 ||
		diag.RequestPath != core.OnlineEngineName {
		t.Fatalf("unexpected online diagnostics: %#v", diag)
	}

	// 4. Mid-stream cancel frees the slot immediately.
	holdReq := `{"model":"gemini-2.5-pro","stream":true,"messages":[{"role":"user","content":"[online:hold]"}]}`
	heldRes := send(t, "POST", s.BaseURL()+"/chat/completions", key, "", "", holdReq)
	<-stub.holdCh
	heldRes.Body.Close()
	select {
	case <-stub.canceledCh:
	case <-time.After(2 * time.Second):
		t.Fatal("online generation did not cancel when client disconnected")
	}

	// 5. RefreshAccount updates real model list.
	if got := s.RefreshAccount(); got != core.AccountVerifying {
		t.Fatalf("expected verifying on refresh, got %s", got)
	}
	waitAccountState(t, s, core.AccountOnlineReady)
	if !strings.Contains(read("GET", "/models", "", 200), "gemini-3-flash-preview") {
		t.Fatal("refreshed online model catalog not exposed")
	}

	// 6. 429 quota and network errors do NOT invalidate the account.
	read("POST", "/chat/completions", `{"model":"gemini-2.5-pro","stream":true,"messages":[{"role":"user","content":"[online:quota]"}]}`, 429)
	read("POST", "/chat/completions", `{"model":"gemini-2.5-pro","stream":true,"messages":[{"role":"user","content":"[online:network]"}]}`, 502)
	if s.AccountStatus() != core.AccountOnlineReady {
		t.Fatalf("transient 429/network error should keep account ready, got %s", s.AccountStatus())
	}

	// 7. 401 auth expiry invalidates account, removes online models, keeps ais-offline alive.
	expOut := read("POST", "/chat/completions", `{"model":"gemini-2.5-pro","stream":true,"messages":[{"role":"user","content":"[online:expired]"}]}`, 401)
	if !strings.Contains(expOut, "account_auth_expired") || s.AccountStatus() != core.AccountExpired {
		t.Fatalf("expected account expiry on 401: %s (state=%s)", expOut, s.AccountStatus())
	}
	if strings.Contains(read("GET", "/models", "", 200), "gemini-2.5-pro") {
		t.Fatal("expired online models remained in /v1/models")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !stub.closed.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !stub.closed.Load() {
		t.Fatal("expired online runtime was not closed")
	}
	read("POST", "/chat/completions", stream, 200)
}

func TestOnlineDeviceBoundAndUpstreamDiagnostics(t *testing.T) {
	key := pairingKey(t)
	s, err := start("127.0.0.1:0", key, func() (core.Generator, error) { return core.New() })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	stub := &stubOnlineRuntime{
		models:      []core.ModelInfo{{ID: "gemini-3.8-flash", OwnedBy: "google"}},
		deviceBound: true,
	}
	prevHook := core.ConnectOnlineHook
	core.ConnectOnlineHook = func(_ context.Context, input []byte, _ core.RuntimeConfig) (core.AccountState, core.AccountRuntime) {
		if !core.IsDeviceBoundAccount(input) {
			t.Errorf("expected device-bound input inside ConnectOnlineHook")
		}
		return core.AccountOnlineReady, stub
	}
	defer func() { core.ConnectOnlineHook = prevHook }()

	boundCookie := fakeGoogleCookies + "; __Secure-1PSIDRTS=ais-canary-bound"
	if got := s.SetAccount([]byte(boundCookie)); got != core.AccountVerifying {
		t.Fatalf("expected verifying for device-bound cookie, got %s", got)
	}
	waitAccountState(t, s, core.AccountOnlineReady)

	info := s.AccountInfo()
	if !info.DeviceBound || !info.Online || info.ModelCount != 1 {
		t.Fatalf("unexpected AccountInfo for device-bound session: %#v", info)
	}

	// /health exposes account_device_bound=true without leaking cookie content.
	hRes := send(t, "GET", strings.TrimSuffix(s.BaseURL(), "/v1")+"/health", "", "", "", "")
	hBytes, _ := io.ReadAll(hRes.Body)
	hRes.Body.Close()
	if hRes.StatusCode != 200 || !strings.Contains(string(hBytes), `"account_device_bound":true`) {
		t.Fatalf("unexpected /health payload: %d %s", hRes.StatusCode, string(hBytes))
	}

	// UpstreamError returns stable generation_failed to client and sanitized detail to diagnostics.
	cRes := send(t, "POST", s.BaseURL()+"/chat/completions", key, "", "",
		`{"model":"gemini-3.8-flash","stream":true,"messages":[{"role":"user","content":"[online:rpc3]"}]}`)
	cBytes, _ := io.ReadAll(cRes.Body)
	cRes.Body.Close()
	if cRes.StatusCode != 502 || !strings.Contains(string(cBytes), `"code":"generation_failed"`) {
		t.Fatalf("unexpected upstream error response: %d %s", cRes.StatusCode, string(cBytes))
	}
	diag := s.Diagnostics()
	if !diag.AccountDeviceBound || diag.LastError != "generation_failed:upstream_rpc_3" {
		t.Fatalf("unexpected diagnostics: device_bound=%v last_error=%q", diag.AccountDeviceBound, diag.LastError)
	}

	// Clear resets device-bound flag.
	if got := s.ClearAccount(); got != core.AccountEmpty {
		t.Fatalf("expected empty after clear, got %s", got)
	}
	if s.AccountInfo().DeviceBound {
		t.Fatal("device-bound flag should clear after ClearAccount")
	}
}
