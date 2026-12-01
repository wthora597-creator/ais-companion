package localapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

const maxBody = 4 << 20

var (
	ErrInvalidSettings    = errors.New("invalid local endpoint or pairing token")
	ErrPortUnavailable    = errors.New("local port unavailable")
	ErrCoreInitialization = errors.New("offline core initialization failed")
)

type Service struct {
	listener net.Listener
	server   *http.Server
	engine   core.Generator
	lifetime context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	stop     func()
	key      [sha256.Size]byte
	active   chan struct{}
	diagMu   sync.Mutex
	diag     Diagnostic
	session  fixtureSession
}

func Start(address, token string) (*Service, error) { return start(address, token, core.New) }

func StartWithFixtureSession(address, token string, expiresAtMillis int64) (*Service, error) {
	return startWithFixtureSession(address, token, core.New, expiresAtMillis)
}

func start(address, token string, factory func() (core.Generator, error)) (*Service, error) {
	return startWithFixtureSession(address, token, factory, 0)
}

func startWithFixtureSession(address, token string, factory func() (core.Generator, error), expiresAtMillis int64) (*Service, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" || !core.ValidToken(token) {
		return nil, ErrInvalidSettings
	}
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		return nil, ErrPortUnavailable
	}
	engine, err := factory()
	if err != nil {
		_ = listener.Close()
		return nil, ErrCoreInitialization
	}
	ctx, cancel := context.WithCancel(context.Background())
	diag := IdleDiagnostics()
	diag.State = "running"
	diag.Engine = engine.Name()
	diag.Cleanup = "ready"
	diag.SpiderMonkey = "not_in_build"
	if core.HasSpiderMonkey && diag.Engine == core.EngineName {
		diag.SpiderMonkey = "initialized"
	}
	s := &Service{
		listener: listener, engine: engine, lifetime: ctx, cancel: cancel, done: make(chan struct{}),
		key: sha256.Sum256([]byte(token)), active: make(chan struct{}, 1), diag: diag,
	}
	s.server = &http.Server{
		Handler: s, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 8 * time.Second,
		IdleTimeout: 15 * time.Second, MaxHeaderBytes: 16 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	s.stop = sync.OnceFunc(s.stopAndDrain)
	s.SetFixtureSession(expiresAtMillis)
	go func() { defer close(s.done); _ = s.server.Serve(listener) }()
	return s, nil
}

func (s *Service) BaseURL() string { return "http://" + s.listener.Addr().String() + "/v1" }
func (s *Service) Stop()           { s.stop() }

func (s *Service) stopAndDrain() {
	s.diagMu.Lock()
	s.diag.State = "stopping"
	s.diag.Cleanup = "stopping"
	s.diagMu.Unlock()
	s.cancel()
	// Close is also safe before Serve registers this listener.
	_ = s.listener.Close()
	// No new users can acquire the engine after cancellation. Acquire the slot
	// before teardown so that any generation already inside it has drained.
	s.active <- struct{}{}
	s.engine.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.server.Shutdown(ctx); err != nil {
		_ = s.server.Close()
	}
	<-s.done
	s.diagMu.Lock()
	s.diag.State = "stopped"
	s.diag.Cleanup = "engine_released"
	if s.diag.SpiderMonkey == "initialized" {
		s.diag.SpiderMonkey = "context_closed"
	}
	s.diagMu.Unlock()
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Host != s.listener.Addr().String() {
		writeError(w, http.StatusForbidden, "host_forbidden", "Use the companion endpoint shown in the app.")
		return
	}
	if r.URL.Path == "/health" {
		s.health(w, r)
		return
	}
	auth := r.Header.Get("Authorization")
	provided, bearer := strings.CutPrefix(auth, "Bearer ")
	hash := sha256.Sum256([]byte(provided))
	if r.Header.Get("Origin") != "" || !bearer || !core.ValidToken(provided) || subtle.ConstantTimeCompare(hash[:], s.key[:]) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "unauthorized", "Use the companion pairing key.")
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/diagnostics":
		writeJSON(w, http.StatusOK, s.Diagnostics())
	case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
		models := []map[string]string{
			{"id": core.Model, "object": "model", "owned_by": "local-fixture"},
		}
		if s.fixtureSessionContext() != nil {
			models = append(models, map[string]string{"id": core.SessionFixtureModel, "object": "model", "owned_by": "local-fixture"})
		}
		writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": models})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
		s.chat(w, r)
	default:
		writeError(w, http.StatusNotFound, "not_found", "Available routes are /v1/models and /v1/chat/completions.")
	}
}

func (s *Service) health(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Vary", "Origin")
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" ||
			u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" && u.Hostname() != "::1" ||
			u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
	}
	if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") == http.MethodGet {
		w.Header().Set("Access-Control-Allow-Methods", "GET")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET, OPTIONS")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"service": "ais-companion", "mode": "offline-fixture", "protocol": 1, "engine": s.engine.Name(),
	})
}

type request struct {
	Model    string         `json:"model"`
	Messages []core.Message `json:"messages"`
	Stream   bool           `json:"stream"`
}

func (s *Service) chat(w http.ResponseWriter, r *http.Request) {
	code := "cancelled"
	acquired := false
	defer func() { s.recordCompletion(code, acquired) }()
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	var input request
	err := decoder.Decode(&input)
	if err == nil {
		err = decoder.Decode(new(json.RawMessage))
		if err == io.EOF {
			err = nil
		} else if err == nil {
			err = errors.New("extra data")
		}
	}
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			code = "body_too_large"
			writeError(w, http.StatusRequestEntityTooLarge, code, "The request exceeds 4 MiB.")
			return
		}
		if r.Context().Err() != nil {
			return
		}
		code = "invalid_json"
		writeError(w, http.StatusBadRequest, code, "Provide a JSON Chat Completions request.")
		return
	}
	if !validInput(input) {
		code = "invalid_input"
		writeError(w, http.StatusBadRequest, code, "Choose a companion model and send text messages.")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	select {
	case s.active <- struct{}{}:
		acquired = true
	default:
		code = "busy"
		writeError(w, http.StatusTooManyRequests, code, "A generation is already running.")
		return
	}
	if ctx.Err() != nil {
		return
	}
	var session context.Context
	if input.Model == core.SessionFixtureModel {
		session = s.fixtureSessionContext()
		if session == nil {
			code = "fixture_session_required"
			writeError(w, http.StatusForbidden, code, "Start a valid local test session in the companion app.")
			return
		}
		stopOnSessionEnd := context.AfterFunc(session, cancel)
		defer stopOnSessionEnd()
	}

	id := fmt.Sprintf("chatcmpl-%x", time.Now().UnixNano())
	base := func(object string, choice map[string]any) map[string]any {
		return map[string]any{
			"id": id, "object": object, "created": time.Now().Unix(), "model": input.Model,
			"choices": []any{choice},
		}
	}
	streaming := func(delta map[string]string, finish any) error {
		return sendEvent(w, base("chat.completion.chunk", map[string]any{
			"index": 0, "delta": delta, "finish_reason": finish,
		}))
	}
	var combined strings.Builder
	started := false
	writeFailed := false
	s.diagMu.Lock()
	s.diag.Active = true
	s.diag.RequestPath = s.diag.Engine
	if s.diag.State == "running" {
		s.diag.Cleanup = "request_active"
	}
	s.diagMu.Unlock()
	finish, err := s.engine.Generate(ctx, input.Messages, func(text string) error {
		if session != nil && session.Err() != nil {
			return session.Err()
		}
		if !input.Stream {
			combined.WriteString(text)
			return nil
		}
		delta := map[string]string{"content": text}
		if !started {
			started = true
			delta["role"] = "assistant"
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		}
		err := streaming(delta, nil)
		writeFailed = err != nil
		return err
	})
	if r.Context().Err() != nil {
		return
	}
	if session != nil && session.Err() != nil {
		code = "fixture_session_ended"
		const message = "The local test session ended. Start it again in the companion app."
		if started {
			_ = sendEvent(w, errorBody(code, message))
		} else {
			writeError(w, http.StatusForbidden, code, message)
		}
		return
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		code = "request_timeout"
		if started {
			_ = sendEvent(w, errorBody(code, "The request timed out. Retry the request."))
		} else {
			writeError(w, http.StatusGatewayTimeout, code, "The request timed out. Retry the request.")
		}
		return
	}
	if ctx.Err() != nil {
		return
	}
	if writeFailed {
		code = "client_write_failed"
		return
	}
	if err != nil || finish == "" {
		code = "generation_failed"
		if started {
			_ = sendEvent(w, errorBody(code, "The fixture stream ended early. Retry the request."))
		} else if errors.Is(err, core.ErrQuota) {
			code = "quota"
			writeError(w, http.StatusTooManyRequests, code, "The configured fixture returned a quota error.")
		} else {
			writeError(w, http.StatusBadGateway, code, "The fixture generation failed.")
		}
		return
	}
	if input.Stream {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		if streaming(map[string]string{}, finish) == nil && flushFrame(w, []byte("[DONE]")) == nil {
			code = ""
		} else if ctx.Err() == nil {
			code = "client_write_failed"
		}
		return
	}
	err = writeJSON(w, http.StatusOK, base("chat.completion", map[string]any{
		"index": 0, "finish_reason": finish,
		"message": map[string]string{"role": "assistant", "content": combined.String()},
	}))
	if err == nil {
		code = ""
	} else if ctx.Err() == nil {
		code = "client_write_failed"
	}
}

func validInput(input request) bool {
	if (input.Model != core.Model && input.Model != core.SessionFixtureModel) || len(input.Messages) == 0 || len(input.Messages) > 1024 {
		return false
	}
	hasUser := false
	for _, message := range input.Messages {
		switch message.Role {
		case "user":
			hasUser = true
		case "system", "assistant":
		default:
			return false
		}
	}
	return hasUser
}

func sendEvent(w http.ResponseWriter, value any) error {
	frame, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return flushFrame(w, frame)
}

func flushFrame(w http.ResponseWriter, frame []byte) error {
	ctrl := http.NewResponseController(w)
	if err := ctrl.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", frame); err != nil {
		return err
	}
	return ctrl.Flush()
}

func errorBody(code, message string) map[string]any {
	return map[string]any{"error": map[string]string{"type": code, "code": code, "message": message}}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody(code, message))
}

func writeJSON(w http.ResponseWriter, status int, value any) error {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(3 * time.Second))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(value)
}
