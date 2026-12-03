package localapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

func pairingKey(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

const stream = `{"model":"ais-offline","stream":true,"messages":[{"role":"user","content":"测试"}]}`

func send(t *testing.T, method, url, key, host, origin, body string) *http.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func TestLoopbackAndStream(t *testing.T) {
	key := pairingKey(t)
	if unexpected, err := Start("0.0.0.0:0", key); err == nil {
		unexpected.Stop()
		t.Fatal("accepted non-loopback bind")
	}
	s, err := Start("127.0.0.1:0", key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	health := strings.TrimSuffix(s.BaseURL(), "/v1") + "/health"
	for _, test := range []struct {
		path, token, host, origin string
		status                    int
		cors                      string
	}{
		{health, "", "", "http://127.0.0.1:8000", 200, "http://127.0.0.1:8000"},
		{health, "", "", "https://example.com", 403, ""},
		{health, "", "attacker.invalid", "", 403, ""},
		{s.BaseURL() + "/models", "", "", "", 401, ""},
		{s.BaseURL() + "/models", pairingKey(t), "", "", 401, ""},
		{s.BaseURL() + "/models", key, "", "http://127.0.0.1:8000", 401, ""},
		{s.BaseURL() + "/models", key, "", "", 200, ""},
		{s.BaseURL() + "/diagnostics", "", "", "", 401, ""},
		{s.BaseURL() + "/diagnostics", key, "", "http://127.0.0.1:8000", 401, ""},
	} {
		res := send(t, http.MethodGet, test.path, test.token, test.host, test.origin, "")
		if res.StatusCode != test.status || res.Header.Get("Access-Control-Allow-Origin") != test.cors {
			t.Fatalf("expected %d/%q, got %d/%q", test.status, test.cors, res.StatusCode, res.Header.Get("Access-Control-Allow-Origin"))
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
	base := s.BaseURL() + "/chat/completions"
	res := send(t, "POST", base, key, "", "", stream)
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || !bytes.Contains(body, []byte("本地")) ||
		!bytes.Contains(body, []byte("响应🙂")) || !bytes.Contains(body, []byte(`"finish_reason":"stop"`)) ||
		bytes.Count(body, []byte("data: [DONE]")) != 1 {
		t.Fatalf("bad stream (%v): %s", err, body)
	}
	res = send(t, "POST", base, key, "", "", strings.Replace(stream, "true", "false", 1))
	body, err = io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || !bytes.Contains(body, []byte("本地响应🙂")) {
		t.Fatalf("bad completion (%v): %s", err, body)
	}
}

func TestDiagnosticsRedactionAndCounters(t *testing.T) {
	key := pairingKey(t)
	s, err := Start("127.0.0.1:0", key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if initial := s.Diagnostics(); initial.RequestPath != "none" || initial.State != "running" ||
		initial.Engine != core.EngineName || initial.Successful != 0 {
		t.Fatalf("unexpected initial status: %#v", initial)
	}
	base := s.BaseURL()
	const private = "private test conversation"
	for _, tc := range []struct {
		text   string
		status int
	}{{private, 200}, {"[ais-test:quota]", 429}} {
		payload := strings.Replace(stream, "测试", tc.text, 1)
		res := send(t, http.MethodPost, base+"/chat/completions", key, "", "", payload)
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != tc.status {
			t.Fatalf("expected %d, got %d", tc.status, res.StatusCode)
		}
	}
	res := send(t, http.MethodGet, base+"/diagnostics", key, "", "", "")
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || bytes.Contains(data, []byte(private)) || bytes.Contains(data, []byte(key)) {
		t.Fatal("diagnostics unavailable or includes sensitive data")
	}
	var report Diagnostic
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Successful != 1 || report.Failed != 1 || report.LastError != "quota" || report.Active ||
		report.Cleanup != "request_drained" || report.RequestPath != report.Engine || len(report.Memory) == 0 {
		t.Fatalf("unexpected request status: %#v", report)
	}
	s.Stop()
	if final := s.Diagnostics(); final.State != "stopped" || final.Cleanup != "engine_released" || final.Active {
		t.Fatalf("unexpected stopped status: %#v", final)
	}
}

func TestFixtureSessionLifecycle(t *testing.T) {
	key := pairingKey(t)
	s, err := Start("127.0.0.1:0", key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	base := s.BaseURL()
	read := func(method, path, payload string) (int, string) {
		t.Helper()
		res := send(t, method, base+path, key, "", "", payload)
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, string(body)
	}
	assertDiscovery := func(want bool) {
		t.Helper()
		status, models := read(http.MethodGet, "/models", "")
		if status != 200 || !strings.Contains(models, core.Model) || strings.Contains(models, core.SessionFixtureModel) != want {
			t.Fatalf("unexpected discovery: %d %s", status, models)
		}
	}
	payload := strings.Replace(stream, core.Model, core.SessionFixtureModel, 1)
	assertDiscovery(false)
	if status, _ := read(http.MethodPost, "/session", `{"fixtureSessionExpiry":123}`); status != 404 {
		t.Fatalf("HTTP caller could access a session control route: %d", status)
	}
	if status, body := read(http.MethodPost, "/chat/completions", payload); status != 403 || !strings.Contains(body, "fixture_session_required") {
		t.Fatalf("expected a test-session error: %d %s", status, body)
	}
	s.SetFixtureSession(time.Now().Add(time.Hour).UnixMilli())
	assertDiscovery(true)
	if status, body := read(http.MethodPost, "/chat/completions", payload); status != 200 ||
		!strings.Contains(body, core.SessionFixtureModel) || !strings.Contains(body, "[DONE]") {
		t.Fatalf("expected the session model to stream: %d %s", status, body)
	}
	held := send(t, http.MethodPost, base+"/chat/completions", key, "", "", strings.Replace(payload, "测试", "[ais-test:hold]", 1))
	streamed := bufio.NewReader(held.Body)
	if line, err := streamed.ReadString('\n'); err != nil || !strings.Contains(line, "本地") {
		t.Fatalf("expected first token: %q %v", line, err)
	}
	s.SetFixtureSession(0)
	remaining, err := io.ReadAll(streamed)
	_ = held.Body.Close()
	if err != nil || !bytes.Contains(remaining, []byte("fixture_session_ended")) || bytes.Contains(remaining, []byte("[DONE]")) {
		t.Fatalf("revoked stream did not end cleanly: %q %v", remaining, err)
	}
	assertDiscovery(false)
	if status, body := read(http.MethodPost, "/chat/completions", stream); status != 200 || !strings.Contains(body, "[DONE]") {
		t.Fatalf("offline model was affected by account logout: %d %s", status, body)
	}
	s.SetFixtureSession(time.Now().Add(100 * time.Millisecond).UnixMilli())
	for deadline := time.Now().Add(2 * time.Second); s.Diagnostics().FixtureSessionActive; {
		if time.Now().After(deadline) {
			t.Fatal("test session remained active after expiry")
		}
		time.Sleep(10 * time.Millisecond)
	}
	assertDiscovery(false)
}

type heldEngine struct{ exit, close chan struct{} }

func (e *heldEngine) Name() string { return "held-engine" }
func (e *heldEngine) Close()       { close(e.close) }
func (e *heldEngine) Generate(ctx context.Context, _ []core.Message, emit func(string) error) (string, error) {
	if err := emit("first"); err != nil {
		return "", err
	}
	<-ctx.Done()
	e.exit <- struct{}{}
	return "", ctx.Err()
}

func TestCancelAndStopDrain(t *testing.T) {
	engine := &heldEngine{exit: make(chan struct{}, 2), close: make(chan struct{})}
	key := pairingKey(t)
	factory := func() (core.Generator, error) { return engine, nil }
	s, err := startWithOptions("127.0.0.1:0", key, factory, Options{
		Scheduler: SchedulerConfig{MaxQueueSize: 0, QueueTimeout: 5 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	base := s.BaseURL() + "/chat/completions"
	res := send(t, "POST", base, key, "", "", stream)
	reader := bufio.NewReader(res.Body)
	if line, err := reader.ReadString('\n'); err != nil || !strings.Contains(line, "first") {
		t.Fatalf("missing first delta %q: %v", line, err)
	}
	busy := send(t, "POST", base, key, "", "", stream)
	if busy.StatusCode != 429 {
		t.Fatalf("concurrent request expected 429, got %d", busy.StatusCode)
	}
	res.Body.Close()
	select {
	case <-engine.exit:
	case <-time.After(time.Second):
		t.Fatal("upstream still waiting after disconnect")
	}
	for deadline := time.Now().Add(time.Second); ; {
		res = send(t, "POST", base, key, "", "", stream)
		if res.StatusCode != 429 {
			break
		}
		res.Body.Close()
		if time.Now().After(deadline) {
			t.Fatal("request slot not released")
		}
		time.Sleep(time.Millisecond)
	}
	s.Stop()
	<-engine.exit
	<-engine.close
	if got := s.Diagnostics(); got.Cancelled != 2 || got.Active || got.Cleanup != "engine_released" {
		t.Fatalf("unexpected cancellation diagnostics: %#v", got)
	}
}

type errorEngine struct{ afterFirst bool }

func (errorEngine) Name() string { return "error-engine" }
func (errorEngine) Close()       {}
func (e errorEngine) Generate(_ context.Context, _ []core.Message, emit func(string) error) (string, error) {
	if e.afterFirst {
		_ = emit("first")
		return "", errors.New("private internal debug text")
	}
	return "", core.ErrQuota
}

func TestErrorTerminal(t *testing.T) {
	for _, partial := range []bool{false, true} {
		key := pairingKey(t)
		s, err := start("127.0.0.1:0", key, func() (core.Generator, error) { return errorEngine{afterFirst: partial}, nil })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Stop)
		res := send(t, "POST", s.BaseURL()+"/chat/completions", key, "", "", stream)
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if partial && (bytes.Count(body, []byte(`"type":"generation_failed"`)) != 1 || bytes.Contains(body, []byte("[DONE]"))) {
			t.Fatalf("invalid SSE terminal: %s", body)
		}
		if !partial && res.StatusCode != 429 {
			t.Fatalf("expected 429, got %d", res.StatusCode)
		}
		if bytes.Contains(body, []byte("private internal")) {
			t.Fatal("internal diagnostics leaked")
		}
	}
}
