//go:build mag

package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/fixture"
	"github.com/Mag1cFall/AIStudio2API/internal/aistudio"
	"github.com/Mag1cFall/AIStudio2API/internal/waa/mozjs"
)

const account = "offline-companion"
const VersionDescription = "Mag v0.3.16 / SpiderMonkey v158.0.1-aistudio2api.2"
const EngineName = "mag-client-spidermonkey-fixture"
const OnlineEngineName = "mag-client-spidermonkey-online"
const HasSpiderMonkey = true

type transport struct {
	accountID string
	mockAuth  bool
}

func (transport) Do(context.Context, aistudio.RPCRequest) (*aistudio.RPCResponse, error) {
	return nil, errors.New("unexpected fixture RPC")
}

func (t transport) DoProtected(ctx context.Context, input aistudio.GenerateRequest, wire aistudio.RPCRequest) (*aistudio.RPCResponse, error) {
	if input.AccountID != t.accountID || wire.Method != "GenerateContent" || !wire.Streaming {
		return nil, errors.New("unexpected fixture generation")
	}
	prompt := ""
	if len(input.Contents) > 0 {
		last := input.Contents[len(input.Contents)-1]
		if len(last.Parts) > 0 {
			prompt = last.Parts[len(last.Parts)-1].Text
		}
	}
	if t.mockAuth && strings.TrimSpace(prompt) == "[ais-test:auth-expired]" {
		return &aistudio.RPCResponse{
			StatusCode: http.StatusUnauthorized,
			Header:     http.Header{"Content-Type": []string{aistudio.JSONProtobufContentType}},
			Body:       io.NopCloser(strings.NewReader(`[16,"mock session expired"]`)),
		}, nil
	}
	mode := fixture.Mode(prompt)
	if mode == "quota" {
		return &aistudio.RPCResponse{
			StatusCode: http.StatusTooManyRequests,
			Header:     http.Header{"Content-Type": []string{aistudio.JSONProtobufContentType}},
			Body:       io.NopCloser(strings.NewReader(fixture.QuotaWire)),
		}, nil
	}
	return &aistudio.RPCResponse{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{aistudio.JSONProtobufContentType}},
		Body:       fixture.Stream(ctx, mode),
	}, nil
}

type magFixture struct {
	client  *aistudio.Client
	closeVM func()
}

func New() (Generator, error) {
	closeVM, err := startVM()
	if err != nil {
		return nil, err
	}
	wire := transport{accountID: account}
	client := aistudio.NewClient(aistudio.ClientOptions{Transport: wire, Protected: wire})
	client.CompanionSetOfflineModel(account, Model)
	return &magFixture{client: client, closeVM: closeVM}, nil
}

func (e *magFixture) Name() string { return EngineName }
func (e *magFixture) Close()       { e.closeVM() }

func (e *magFixture) Generate(ctx context.Context, messages []Message, emit func(string) error) (string, error) {
	res, err := generateMag(ctx, e.client, account, Model, messages, GenerateOptions{}, false, nil, func(chunk StreamChunk) error {
		if chunk.Text == "" {
			return nil
		}
		return emit(chunk.Text)
	})
	return res.FinishReason, err
}

func mapUpstreamError(err error) error {
	if err == nil {
		return nil
	}
	var ue *UpstreamError
	if errors.As(err, &ue) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if aistudio.CompanionIsAuthError(err) {
		return ErrAccountExpired
	}
	if aistudio.CompanionIsRestrictedError(err) {
		return ErrAccountRestricted
	}
	if aistudio.CompanionIsTransientPermissionError(err) {
		return &UpstreamError{
			Cause:   ErrTransientPermissionDenied,
			Code:    "transient_permission_403",
			Message: "上游返回瞬态权限拒绝（403/RPC 7），将在未输出内容前执行有限同账户重试。",
		}
	}
	if aistudio.CompanionIsModelPermissionError(err) {
		return &UpstreamError{
			Cause:   ErrModelPermissionDenied,
			Code:    "model_permission_denied",
			Message: "当前账户无权访问所选模型（PERMISSION_DENIED），该模型暂不可用，不影响账户其他模型。",
		}
	}
	if aistudio.CompanionIsWAARuntimeError(err) {
		return &UpstreamError{
			Cause:   ErrUpstreamRuntime,
			Code:    "upstream_waa_runtime",
			Message: "上游运行时会话状态已过期，正在尝试恢复运行时。",
		}
	}
	if aistudio.CompanionIsQuotaError(err) {
		return ErrQuota
	}
	if aistudio.CompanionIsContextOverflow(err) {
		return ErrContextOverflow
	}
	if errors.Is(err, aistudio.ErrModelNotFound) {
		return ErrModelNotFound
	}
	if reason, _, ok := aistudio.CompanionContentBlockReason(err); ok {
		return &UpstreamError{
			Cause:   ErrContentBlocked,
			Code:    "upstream_blocked_" + reason,
			Message: "The request or output was blocked by the provider content policy.",
		}
	}
	if aistudio.CompanionIsInvalidArgument(err) {
		return &UpstreamError{
			Cause:   ErrInvalidInput,
			Code:    "upstream_invalid_argument",
			Message: "The request parameters, tools, or schema are invalid for the selected model.",
		}
	}
	if aistudio.CompanionIsProxyError(err) {
		return &UpstreamError{
			Cause:   ErrProxyConnect,
			Code:    "proxy_connect_error",
			Message: "无法通过当前代理连接 Google AI Studio，请检查代理地址、端口及认证设置。",
		}
	}
	if aistudio.CompanionIsStreamInterrupted(err) {
		return &UpstreamError{
			Cause:   ErrStreamInterrupted,
			Code:    "upstream_stream_interrupted",
			Message: "The upstream stream ended before completion.",
		}
	}
	if reason, ok := aistudio.CompanionAbnormalFinishReason(err); ok {
		return &UpstreamError{
			Cause:   ErrAbnormalFinish,
			Code:    "upstream_abnormal_" + reason,
			Message: "The upstream model ended abnormally without producing a valid completion.",
		}
	}
	if aistudio.CompanionIsTransientServerError(err) {
		detail := aistudio.CompanionUpstreamErrorCode(err)
		if detail == "" {
			detail = "upstream_transient_5xx"
		}
		return &UpstreamError{
			Cause:   ErrTransientServer,
			Code:    detail,
			Message: "Google AI Studio 上游服务暂时异常，请稍后重试。",
		}
	}
	if aistudio.CompanionIsNetworkError(err) {
		return ErrNetwork
	}
	if detail := aistudio.CompanionUpstreamErrorCode(err); detail != "" {
		return &UpstreamError{Code: detail}
	}
	return ErrUpstream
}

func normalizeFinishReason(reason string, toolCallCount int, legacyFunctions bool) (string, string) {
	lower := strings.ToLower(strings.TrimSpace(reason))
	switch lower {
	case "":
		return "", ""
	case "max_tokens", "continuation", "length":
		return "length", ""
	case "safety", "recitation", "blocklist", "prohibited_content", "spii",
		"content_filter", "image_safety", "image_prohibited_content", "image_recitation":
		return "content_filter", ""
	case "malformed_function_call", "unexpected_tool_call", "malformed_response":
		return "", lower
	case "stop", "stop_sequence":
		if toolCallCount > 0 {
			if legacyFunctions {
				return "function_call", ""
			}
			return "tool_calls", ""
		}
		return "stop", ""
	default:
		if strings.HasPrefix(lower, "provider_") {
			return "content_filter", lower
		}
		if toolCallCount > 0 {
			if legacyFunctions {
				return "function_call", ""
			}
			return "tool_calls", ""
		}
		return "stop", ""
	}
}

func newCallIDPrefix() string {
	var raw [6]byte
	_, _ = rand.Read(raw[:])
	return "call_" + hex.EncodeToString(raw[:])
}

func marshalToolArgs(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "{}"
	}
	return trimmed
}

func convertUsage(u *aistudio.Usage, authoritative bool) *Usage {
	if u == nil {
		return nil
	}
	prompt := u.InputTokens + u.ToolTokens
	completion := u.OutputTokens + u.ReasoningTokens
	total := u.TotalTokens
	if total == 0 && (prompt > 0 || completion > 0) {
		total = prompt + completion
	}
	// Do not fabricate usage when upstream reported all-zero synthetic placeholders.
	if prompt == 0 && completion == 0 && total == 0 {
		return &Usage{Source: UsageSourceUnavailable}
	}
	src := UsageSourceEstimated
	if authoritative {
		src = UsageSourceUpstream
	}
	return &Usage{
		PromptTokens:     prompt,
		CompletionTokens: completion,
		TotalTokens:      total,
		ReasoningTokens:  u.ReasoningTokens,
		CachedTokens:     u.CachedTokens,
		Source:           src,
	}
}

func generateMag(
	ctx context.Context,
	client *aistudio.Client,
	accountID, model string,
	messages []Message,
	opts GenerateOptions,
	online bool,
	sigs *ThoughtSignatureStore,
	emit func(StreamChunk) error,
) (GenerateResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	input, schemaMode, err := buildGenerateRequest(accountID, model, messages, opts, online, sigs)
	if err != nil {
		return GenerateResult{}, err
	}

	events, err := client.Generate(aistudio.CompanionSingleAttempt(ctx), input)
	if err != nil {
		return GenerateResult{}, mapUpstreamError(err)
	}

	callPrefix := newCallIDPrefix()
	var (
		rawFinish        string
		streamErr        error
		emittedAny       bool
		toolCalls        []ToolCall
		sawUpstreamUsage bool
		latestUsage      *aistudio.Usage
	)

	for event := range events {
		if streamErr != nil {
			continue
		} // Drain the upstream producer before releasing the engine.
		if event.FrameUsage != nil {
			sawUpstreamUsage = true
			u := *event.FrameUsage
			latestUsage = &u
		}
		switch event.Kind {
		case aistudio.EventError:
			if event.Err != nil {
				// If upstream content-filtered AFTER output was already emitted,
				// preserve partial output and terminate cleanly with finish_reason="content_filter"
				// rather than faking "stop" or erasing emitted content.
				if _, inputBlocked, blocked := aistudio.CompanionContentBlockReason(event.Err); blocked && !inputBlocked && emittedAny {
					rawFinish = "content_filter"
					continue
				}
				streamErr = mapUpstreamError(event.Err)
			} else {
				streamErr = ErrUpstream
			}
		case aistudio.EventText:
			if event.Text != "" {
				emittedAny = true
				streamErr = emit(StreamChunk{Text: event.Text})
			}
		case aistudio.EventReasoning:
			if event.Text != "" {
				emittedAny = true
				streamErr = emit(StreamChunk{Reasoning: event.Text})
			}
		case aistudio.EventToolCall:
			if event.FunctionCall != nil {
				call := *event.FunctionCall
				id := strings.TrimSpace(call.ID)
				if id == "" {
					id = fmt.Sprintf("%s_%d", callPrefix, len(toolCalls))
				}
				sig := call.ThoughtSignature
				if sig == "" {
					sig = event.ThoughtSignature
				}
				tc := ToolCall{
					ID:               id,
					Type:             "function",
					Name:             call.Name,
					Arguments:        marshalToolArgs(call.Arguments),
					ThoughtSignature: sig,
				}
				toolCalls = append(toolCalls, tc)
				emittedAny = true
				tcCopy := tc
				streamErr = emit(StreamChunk{ToolCall: &tcCopy})
			}
		case aistudio.EventUsage:
			if event.Usage != nil {
				u := *event.Usage
				latestUsage = &u
			}
		case aistudio.EventFinish:
			rawFinish = event.FinishReason
		}
		if streamErr != nil {
			cancel()
		}
	}

	if sigs != nil && len(toolCalls) > 0 {
		sigs.Remember(model, toolCalls)
	}

	if streamErr != nil {
		return GenerateResult{}, streamErr
	}
	if rawFinish == "" {
		if ctx.Err() != nil {
			return GenerateResult{}, ctx.Err()
		}
		return GenerateResult{}, &UpstreamError{
			Cause:   ErrStreamInterrupted,
			Code:    "upstream_stream_interrupted",
			Message: "The upstream stream ended without a completion finish frame.",
		}
	}

	finish, providerReason := normalizeFinishReason(rawFinish, len(toolCalls), opts.LegacyFunctions)
	var usage *Usage
	if online {
		usage = convertUsage(latestUsage, sawUpstreamUsage)
	}
	return GenerateResult{
		FinishReason:         finish,
		ProviderFinishReason: providerReason,
		Usage:                usage,
		ToolCallCount:        len(toolCalls),
		SchemaMode:           schemaMode,
	}, nil
}

func startVM() (func(), error) {
	ready := make(chan error, 1)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		vm, err := mozjs.NewContext(mozjs.Options{Locale: "en-US"})
		if err != nil {
			ready <- err
			return
		}
		defer vm.Close()
		global, err := vm.NewGlobal(0, "UTC")
		if err != nil {
			ready <- err
			return
		}
		_, err = vm.Evaluate(global, "Promise.resolve(7).then(value => { globalThis.ready = value })", "companion-fixture.js", 1)
		if err != nil {
			ready <- err
			return
		}
		vm.RunJobs()
		value, err := vm.Get(global, "ready")
		if err == nil && value.Number != 7 {
			err = errors.New("SpiderMonkey fixture did not run")
		}
		ready <- err
		if err == nil {
			<-stop
		}
	}()
	if err := <-ready; err != nil {
		<-done
		return nil, err
	}
	return sync.OnceFunc(func() { close(stop); <-done }), nil
}
