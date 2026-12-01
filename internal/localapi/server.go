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

type Service struct {
	listener net.Listener
	server   *http.Server
	engine   core.Generator
	cancel   context.CancelFunc
	done     chan struct{}
	stop     func()
	key      [sha256.Size]byte
	active   chan struct{}
}

func Start(address, token string) (*Service, error) { return start(address, token, core.New) }

func start(address, token string, factory func() (core.Generator, error)) (*Service, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" || !core.ValidToken(token) {
		return nil, errors.New("invalid local endpoint or pairing token")
	}
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		return nil, errors.New("local port unavailable")
	}
	engine, err := factory()
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		listener: listener, engine: engine, cancel: cancel, done: make(chan struct{}),
		key: sha256.Sum256([]byte(token)), active: make(chan struct{}, 1),
	}
	s.server = &http.Server{
		Handler: s, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 8 * time.Second,
		IdleTimeout: 15 * time.Second, MaxHeaderBytes: 16 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	s.stop = sync.OnceFunc(s.stopAndDrain)
	go func() { defer close(s.done); _ = s.server.Serve(listener) }()
	return s, nil
}

func (s *Service) BaseURL() string { return "http://" + s.listener.Addr().String() + "/v1" }
func (s *Service) Stop()           { s.stop() }

func (s *Service) stopAndDrain() {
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
	case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
		writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": []map[string]string{
			{"id": core.Model, "object": "model", "owned_by": "local-fixture"},
		}})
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
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	var input request
	err := decoder.Decode(&input)
	if err == nil && decoder.Decode(new(any)) != io.EOF {
		err = errors.New("extra data")
	}
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "The request exceeds 4 MiB.")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "Provide a JSON Chat Completions request.")
		return
	}
	if !validInput(input) {
		writeError(w, http.StatusBadRequest, "invalid_input", "Choose ais-offline and send text messages.")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	select {
	case s.active <- struct{}{}:
		defer func() { <-s.active }()
	default:
		writeError(w, http.StatusTooManyRequests, "busy", "A generation is already running.")
		return
	}
	if ctx.Err() != nil {
		return
	}

	id := fmt.Sprintf("chatcmpl-%x", time.Now().UnixNano())
	base := func(object string, choice map[string]any) map[string]any {
		return map[string]any{
			"id": id, "object": object, "created": time.Now().Unix(), "model": core.Model,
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
	finish, err := s.engine.Generate(ctx, input.Messages, func(text string) error {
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
		return streaming(delta, nil)
	})
	if ctx.Err() != nil {
		return
	}
	if err != nil || finish == "" {
		if started {
			_ = sendEvent(w, errorBody("generation_failed", "The fixture stream ended early. Retry the request."))
		} else if errors.Is(err, core.ErrQuota) {
			writeError(w, http.StatusTooManyRequests, "quota", "The configured fixture returned a quota error.")
		} else {
			writeError(w, http.StatusBadGateway, "generation_failed", "The fixture generation failed.")
		}
		return
	}
	if input.Stream {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		if streaming(map[string]string{}, finish) == nil {
			_ = flushFrame(w, []byte("[DONE]"))
		}
		return
	}
	writeJSON(w, http.StatusOK, base("chat.completion", map[string]any{
		"index": 0, "finish_reason": finish,
		"message": map[string]string{"role": "assistant", "content": combined.String()},
	}))
}

func validInput(input request) bool {
	if input.Model != core.Model || len(input.Messages) == 0 || len(input.Messages) > 1024 {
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

func writeJSON(w http.ResponseWriter, status int, value any) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(3 * time.Second))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
