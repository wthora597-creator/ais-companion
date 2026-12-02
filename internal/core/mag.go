//go:build mag

package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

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
	last := input.Contents[len(input.Contents)-1]
	prompt := last.Parts[len(last.Parts)-1].Text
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
	return generateMag(ctx, e.client, account, Model, messages, GenerateOptions{}, false, func(chunk StreamChunk) error {
		if chunk.Text == "" {
			return nil
		}
		return emit(chunk.Text)
	})
}

func buildGenerateRequest(accountID, model string, messages []Message, opts GenerateOptions, online bool) aistudio.GenerateRequest {
	input := aistudio.GenerateRequest{
		ID:        fmt.Sprintf("ais-%x", time.Now().UnixNano()),
		Model:     model,
		AccountID: accountID,
		Contents:  make([]aistudio.Content, 0, len(messages)),
		Config: aistudio.GenerationConfig{
			Temperature:     opts.Temperature,
			TopP:            opts.TopP,
			TopK:            opts.TopK,
			MaxOutputTokens: opts.MaxTokens,
			StopSequences:   opts.Stop,
			ReasoningEffort: opts.ReasoningEffort,
		},
	}
	for _, message := range messages {
		text := message.Content
		if message.Name != "" && text != "" {
			text = message.Name + ": " + text
		}
		if message.Role == "system" || message.Role == "developer" {
			if len(input.Contents) == 0 || !online {
				if text != "" {
					input.System = append(input.System, text)
				}
			} else if text != "" {
				// Mid-conversation system/developer notes (e.g. SillyTavern Author's Note)
				// are attached as user context so upstream preserves their position.
				input.Contents = append(input.Contents, aistudio.Content{
					Role:  aistudio.RoleUser,
					Parts: []aistudio.Part{{Text: text}},
				})
			}
			continue
		}
		role := aistudio.RoleUser
		if message.Role == "assistant" {
			role = aistudio.RoleAssistant
		}
		input.Contents = append(input.Contents, aistudio.Content{
			Role:  role,
			Parts: []aistudio.Part{{Text: text}},
		})
	}
	if online {
		input = aistudio.CompanionPrepareOnlineRequest(input)
	}
	return input
}

func mapUpstreamError(err error) error {
	if err == nil {
		return nil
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
	if aistudio.CompanionIsQuotaError(err) {
		return ErrQuota
	}
	if aistudio.CompanionIsContextOverflow(err) {
		return ErrContextOverflow
	}
	if errors.Is(err, aistudio.ErrModelNotFound) {
		return ErrModelNotFound
	}
	if aistudio.CompanionIsNetworkError(err) {
		return ErrNetwork
	}
	if detail := aistudio.CompanionUpstreamErrorCode(err); detail != "" {
		return &UpstreamError{Code: detail}
	}
	return ErrUpstream
}

func normalizeFinishReason(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "":
		return ""
	case "max_tokens", "continuation", "length":
		return "length"
	case "safety", "recitation", "blocklist", "prohibited_content", "spii", "content_filter":
		return "content_filter"
	default:
		if strings.HasPrefix(strings.ToLower(reason), "provider_") {
			return "content_filter"
		}
		return "stop"
	}
}

func generateMag(
	ctx context.Context,
	client *aistudio.Client,
	accountID, model string,
	messages []Message,
	opts GenerateOptions,
	online bool,
	emit func(StreamChunk) error,
) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	input := buildGenerateRequest(accountID, model, messages, opts, online)
	events, err := client.Generate(ctx, input)
	if err != nil {
		return "", mapUpstreamError(err)
	}
	var finish string
	var streamErr error
	for event := range events {
		if streamErr != nil {
			continue
		} // Drain the upstream producer before releasing the engine.
		switch event.Kind {
		case aistudio.EventError:
			if event.Err != nil {
				streamErr = mapUpstreamError(event.Err)
			} else {
				streamErr = ErrUpstream
			}
		case aistudio.EventText:
			if event.Text != "" {
				streamErr = emit(StreamChunk{Text: event.Text})
			}
		case aistudio.EventReasoning:
			if event.Text != "" {
				streamErr = emit(StreamChunk{Reasoning: event.Text})
			}
		case aistudio.EventFinish:
			finish = normalizeFinishReason(event.FinishReason)
		}
		if streamErr != nil {
			cancel()
		}
	}
	if streamErr != nil {
		return "", streamErr
	}
	if finish == "" {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", ErrUpstream
	}
	return finish, nil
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
