package localapi

import (
	"bytes"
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
	"sync/atomic"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

const (
	maxBody            = 4 << 20
	offlineTimeout     = 30 * time.Second
	onlineIdleTimeout  = 180 * time.Second
	onlineTotalTimeout = 15 * time.Minute
)

var (
	ErrInvalidSettings    = errors.New("invalid local endpoint or pairing token")
	ErrPortUnavailable    = errors.New("local port unavailable")
	ErrCoreInitialization = errors.New("offline core initialization failed")
)

type Options struct {
	FixtureSessionExpiry int64
	Runtime              core.RuntimeConfig
	OnAccountChange      func(AccountSnapshot)
}

type Service struct {
	listener      net.Listener
	server        *http.Server
	engine        core.Generator
	lifetime      context.Context
	cancel        context.CancelFunc
	done          chan struct{}
	stop          func()
	key           [sha256.Size]byte
	active        chan struct{}
	diagMu        sync.Mutex
	diag          Diagnostic
	session       fixtureSession
	account       managedAccount
	runtimeConfig core.RuntimeConfig
}

func Start(address, token string) (*Service, error) {
	return startWithOptions(address, token, core.New, Options{})
}

func StartWithFixtureSession(address, token string, expiresAtMillis int64) (*Service, error) {
	return startWithOptions(address, token, core.New, Options{FixtureSessionExpiry: expiresAtMillis})
}

func StartWithOptions(address, token string, opts Options) (*Service, error) {
	return startWithOptions(address, token, core.New, opts)
}

func start(address, token string, factory func() (core.Generator, error)) (*Service, error) {
	return startWithOptions(address, token, factory, Options{})
}

func startWithOptions(address, token string, factory func() (core.Generator, error), opts Options) (*Service, error) {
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
		runtimeConfig: opts.Runtime,
	}
	s.account.onChange = opts.OnAccountChange
	s.server = &http.Server{
		Handler: s, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	s.stop = sync.OnceFunc(s.stopAndDrain)
	s.SetFixtureSession(opts.FixtureSessionExpiry)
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
	s.ClearAccount()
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
		s.listModels(w)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
		s.chat(w, r)
	default:
		writeError(w, http.StatusNotFound, "not_found", "Available routes are /v1/models and /v1/chat/completions.")
	}
}

func (s *Service) listModels(w http.ResponseWriter) {
	accountModels := s.accountModels()
	models := make([]map[string]string, 0, len(accountModels)+2)
	// List online Google models first so tavern dropdowns show real models at the top.
	for _, m := range accountModels {
		if m.OwnedBy == "google" {
			models = append(models, map[string]string{"id": m.ID, "object": "model", "owned_by": m.OwnedBy})
		}
	}
	models = append(models, map[string]string{"id": core.Model, "object": "model", "owned_by": "local-fixture"})
	if s.fixtureSessionContext() != nil {
		models = append(models, map[string]string{"id": core.SessionFixtureModel, "object": "model", "owned_by": "local-fixture"})
	}
	for _, m := range accountModels {
		if m.OwnedBy != "google" {
			models = append(models, map[string]string{"id": m.ID, "object": "model", "owned_by": m.OwnedBy})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": models})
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
	acct := s.AccountInfo()
	mode := "offline-fixture"
	onlineModels := 0
	if acct.Online {
		mode = "online"
		onlineModels = acct.ModelCount
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"service":              "ais-companion",
		"version":              core.Version,
		"mode":                 mode,
		"protocol":             1,
		"engine":               s.engine.Name(),
		"account_state":        string(acct.State),
		"account_device_bound": acct.DeviceBound,
		"online_models":        onlineModels,
	})
}

type rawMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	Name    string          `json:"name"`
}

type chatRequest struct {
	Model               string          `json:"model"`
	Messages            []rawMessage    `json:"messages"`
	Stream              bool            `json:"stream"`
	Temperature         *float64        `json:"temperature"`
	TopP                *float64        `json:"top_p"`
	TopK                *int            `json:"top_k"`
	MaxTokens           *int64          `json:"max_tokens"`
	MaxCompletionTokens *int64          `json:"max_completion_tokens"`
	Stop                json.RawMessage `json:"stop"`
	ReasoningEffort     string          `json:"reasoning_effort"`
}

func parseMessages(raw []rawMessage) ([]core.Message, bool) {
	if len(raw) == 0 || len(raw) > 1024 {
		return nil, false
	}
	messages := make([]core.Message, 0, len(raw))
	hasTurn := false
	for _, m := range raw {
		switch m.Role {
		case "user", "assistant":
			hasTurn = true
		case "system", "developer":
		default:
			return nil, false
		}
		text, ok := extractMessageText(m.Content)
		if !ok {
			return nil, false
		}
		messages = append(messages, core.Message{Role: m.Role, Content: text, Name: m.Name})
	}
	return messages, hasTurn
}

func extractMessageText(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", true
	}
	if trimmed[0] == '"' {
		var text string
		if json.Unmarshal(trimmed, &text) != nil {
			return "", false
		}
		return text, true
	}
	if trimmed[0] == '[' {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &parts) != nil {
			return "", false
		}
		var sb strings.Builder
		for _, part := range parts {
			if part.Type == "" || part.Type == "text" || part.Type == "input_text" || part.Type == "output_text" {
				sb.WriteString(part.Text)
			}
		}
		return sb.String(), true
	}
	return "", false
}

func parseStopSequences(raw json.RawMessage) []string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var single string
		if json.Unmarshal(trimmed, &single) == nil && single != "" {
			return []string{single}
		}
		return nil
	}
	if trimmed[0] == '[' {
		var list []string
		if json.Unmarshal(trimmed, &list) == nil {
			out := make([]string, 0, len(list))
			for _, item := range list {
				if item != "" {
					out = append(out, item)
				}
			}
			return out
		}
	}
	return nil
}

func (s *Service) chat(w http.ResponseWriter, r *http.Request) {
	code := "cancelled"
	acquired := false
	var bound *accountBinding
	defer func() {
		s.recordCompletion(code, acquired)
		if bound != nil {
			bound.requests.Done()
		}
	}()
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	var input chatRequest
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
	messages, ok := parseMessages(input.Messages)
	if input.Model == "" || len(input.Model) > 256 || !ok {
		code = "invalid_input"
		writeError(w, http.StatusBadRequest, code, "Choose a companion model and send text messages.")
		return
	}
	opts := core.GenerateOptions{
		Temperature:     input.Temperature,
		TopP:            input.TopP,
		TopK:            input.TopK,
		MaxTokens:       input.MaxTokens,
		Stop:            parseStopSequences(input.Stop),
		ReasoningEffort: strings.TrimSpace(input.ReasoningEffort),
	}
	if input.MaxCompletionTokens != nil {
		opts.MaxTokens = input.MaxCompletionTokens
	}

	select {
	case s.active <- struct{}{}:
		acquired = true
	default:
		code = "busy"
		writeError(w, http.StatusTooManyRequests, code, "A generation is already running.")
		return
	}
	if r.Context().Err() != nil {
		return
	}

	var session context.Context
	isOnline := false
	requestPath := s.engine.Name()
	generate := func(ctx context.Context, msgs []core.Message, emit func(core.StreamChunk) error) (string, error) {
		return s.engine.Generate(ctx, msgs, func(text string) error {
			return emit(core.StreamChunk{Text: text})
		})
	}
	if input.Model == core.SessionFixtureModel {
		session = s.fixtureSessionContext()
		if session == nil {
			code = "fixture_session_required"
			writeError(w, http.StatusForbidden, code, "Start a valid local test session in the companion app.")
			return
		}
	} else if input.Model != core.Model {
		var state core.AccountState
		var known bool
		bound, state, known = s.acquireAccount(input.Model)
		if bound == nil {
			switch {
			case state == core.AccountVerifying:
				code = "account_verifying"
				writeError(w, http.StatusServiceUnavailable, code, "正在在线验证本机账户并获取模型列表，请稍候片刻再重试。")
			case state == core.AccountExpired && (known || strings.HasPrefix(input.Model, "gemini") || strings.HasPrefix(input.Model, "gemma")):
				code = "account_auth_expired"
				status := http.StatusUnauthorized
				msg := "Google 账户登录状态已失效。请在伴侣中重新导入 Cookie 或会话文件。"
				if input.Model == core.AccountModel {
					status = http.StatusForbidden
					msg = "模拟认证已失效。请在伴侣中重新导入验证材料。"
				}
				writeError(w, status, code, msg)
			case state == core.AccountRestricted && (known || strings.HasPrefix(input.Model, "gemini") || strings.HasPrefix(input.Model, "gemma")):
				code = "account_restricted"
				writeError(w, http.StatusForbidden, code, "当前 Google 账户被 AI Studio 限制访问，请检查账户状态或更换账户。")
			case state == core.AccountNetworkError && (known || strings.HasPrefix(input.Model, "gemini") || strings.HasPrefix(input.Model, "gemma")):
				code = "network_error"
				writeError(w, http.StatusBadGateway, code, "本机账户尚未完成在线连接。请检查网络或代理后在伴侣点击重新验证。")
			case !known:
				code = "invalid_input"
				writeError(w, http.StatusBadRequest, code, "Choose an available companion model.")
			default:
				code = "account_unavailable"
				writeError(w, http.StatusForbidden, code, "该模型需要伴侣中有效的已验证账户会话。")
			}
			return
		}
		session = bound.ctx
		isOnline = bound.runtime.Online()
		if isOnline {
			requestPath = core.OnlineEngineName
		}
		generate = func(ctx context.Context, msgs []core.Message, emit func(core.StreamChunk) error) (string, error) {
			return bound.runtime.Generate(ctx, input.Model, msgs, opts, emit)
		}
	}

	var ctx context.Context
	var cancel context.CancelFunc
	var timedOut atomic.Bool
	var idleTimer *time.Timer
	if isOnline {
		ctx, cancel = context.WithTimeout(r.Context(), onlineTotalTimeout)
		idleTimer = time.AfterFunc(onlineIdleTimeout, func() {
			timedOut.Store(true)
			cancel()
		})
		defer idleTimer.Stop()
	} else {
		ctx, cancel = context.WithTimeout(r.Context(), offlineTimeout)
	}
	defer cancel()

	if session != nil {
		if session.Err() != nil {
			cancel()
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
	var combinedReasoning strings.Builder
	started := false
	writeFailed := false
	s.diagMu.Lock()
	s.diag.Active = true
	s.diag.RequestPath = requestPath
	if s.diag.State == "running" {
		s.diag.Cleanup = "request_active"
	}
	s.diagMu.Unlock()

	finish, err := generate(ctx, messages, func(chunk core.StreamChunk) error {
		if idleTimer != nil {
			idleTimer.Reset(onlineIdleTimeout)
		}
		if session != nil && session.Err() != nil {
			return session.Err()
		}
		if chunk.Text == "" && chunk.Reasoning == "" {
			return nil
		}
		if !input.Stream {
			combined.WriteString(chunk.Text)
			combinedReasoning.WriteString(chunk.Reasoning)
			return nil
		}
		delta := map[string]string{}
		if chunk.Text != "" {
			delta["content"] = chunk.Text
		}
		if chunk.Reasoning != "" {
			delta["reasoning_content"] = chunk.Reasoning
		}
		if !started {
			started = true
			delta["role"] = "assistant"
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.Header().Set("X-Accel-Buffering", "no")
		}
		writeErr := streaming(delta, nil)
		writeFailed = writeErr != nil
		return writeErr
	})

	endedStatus := http.StatusForbidden
	endedMessage := ""
	if bound != nil && errors.Is(err, core.ErrAccountExpired) {
		s.expireAccount(bound)
		code = "account_auth_expired"
		if isOnline {
			endedStatus = http.StatusUnauthorized
			endedMessage = "Google 账户登录状态已失效。请在伴侣中重新导入 Cookie 或会话文件。"
		} else {
			endedStatus = http.StatusForbidden
			endedMessage = "模拟认证已失效。请在伴侣中重新导入验证材料。"
		}
	} else if bound != nil && errors.Is(err, core.ErrAccountRestricted) {
		s.restrictAccount(bound)
		code = "account_restricted"
		endedStatus = http.StatusForbidden
		endedMessage = "当前 Google 账户被 AI Studio 限制访问，请检查账户状态或更换账户。"
	} else if bound != nil && session.Err() != nil {
		code = "account_session_ended"
		endedMessage = "伴侣账户已退出或更换。本次生成已停止。"
	} else if session != nil && session.Err() != nil {
		code = "fixture_session_ended"
		endedMessage = "The local test session ended. Start it again in the companion app."
	}
	if r.Context().Err() != nil {
		return
	}
	if endedMessage != "" {
		if started {
			_ = sendEvent(w, errorBody(code, endedMessage))
		} else {
			writeError(w, endedStatus, code, endedMessage)
		}
		return
	}
	if timedOut.Load() || errors.Is(ctx.Err(), context.DeadlineExceeded) {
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
		status := http.StatusBadGateway
		msg := "The upstream generation failed. Retry the request."
		clientCode := "generation_failed"
		code = "generation_failed"
		switch {
		case errors.Is(err, core.ErrQuota):
			clientCode = "quota"
			code = "quota"
			status = http.StatusTooManyRequests
			if isOnline {
				msg = "上游配额已达上限或触发限流（429），请稍后重试。"
			} else {
				msg = "The configured fixture returned a quota error."
			}
		case errors.Is(err, core.ErrContextOverflow):
			clientCode = "context_length_exceeded"
			code = "context_length_exceeded"
			status = http.StatusBadRequest
			msg = "输入上下文超过所选模型的长度限制，请缩短历史记录后重试。"
		case errors.Is(err, core.ErrModelNotFound):
			clientCode = "model_not_found"
			code = "model_not_found"
			status = http.StatusNotFound
			msg = "当前账户目录中不存在所选模型，请在酒馆刷新模型列表。"
		case errors.Is(err, core.ErrNetwork):
			clientCode = "network_error"
			code = "network_error"
			status = http.StatusBadGateway
			msg = "连接 Google AI Studio 网络异常，请检查网络或代理设置后重试。"
		default:
			if detail := core.UpstreamDiagnosticCode(err); detail != "" {
				code = "generation_failed:" + detail
			}
			if started {
				msg = "The stream ended early due to an upstream error. Retry the request."
			}
		}
		if started {
			_ = sendEvent(w, errorBody(clientCode, msg))
		} else {
			writeError(w, status, clientCode, msg)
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
	msgObj := map[string]string{"role": "assistant", "content": combined.String()}
	if combinedReasoning.Len() > 0 {
		msgObj["reasoning_content"] = combinedReasoning.String()
	}
	err = writeJSON(w, http.StatusOK, base("chat.completion", map[string]any{
		"index": 0, "finish_reason": finish,
		"message": msgObj,
	}))
	if err == nil {
		code = ""
	} else if ctx.Err() == nil {
		code = "client_write_failed"
	}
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
	if err := ctrl.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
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
