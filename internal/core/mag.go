//go:build mag

package core

import (
	"context"
	"errors"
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
const HasSpiderMonkey = true

type transport struct{}

func (transport) Do(context.Context, aistudio.RPCRequest) (*aistudio.RPCResponse, error) {
	return nil, errors.New("unexpected fixture RPC")
}

func (transport) DoProtected(ctx context.Context, input aistudio.GenerateRequest, wire aistudio.RPCRequest) (*aistudio.RPCResponse, error) {
	if input.AccountID != account || wire.Method != "GenerateContent" || !wire.Streaming {
		return nil, errors.New("unexpected fixture generation")
	}
	last := input.Contents[len(input.Contents)-1]
	mode := fixture.Mode(last.Parts[len(last.Parts)-1].Text)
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
	client := aistudio.NewClient(aistudio.ClientOptions{Transport: transport{}, Protected: transport{}})
	client.CompanionSetOfflineModel(account, Model)
	return &magFixture{client: client, closeVM: closeVM}, nil
}

func (e *magFixture) Name() string { return EngineName }
func (e *magFixture) Close()       { e.closeVM() }

func (e *magFixture) Generate(ctx context.Context, messages []Message, emit func(string) error) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	input := aistudio.GenerateRequest{
		Model: Model, AccountID: account, Contents: make([]aistudio.Content, 0, len(messages)),
	}
	for _, message := range messages {
		if message.Role == "system" {
			input.System = append(input.System, message.Content)
			continue
		}
		role := aistudio.RoleUser
		if message.Role == "assistant" {
			role = aistudio.RoleAssistant
		}
		input.Contents = append(input.Contents, aistudio.Content{Role: role, Parts: []aistudio.Part{{Text: message.Content}}})
	}
	events, err := e.client.Generate(ctx, input)
	if err != nil {
		var rpcErr *aistudio.RPCError
		if errors.As(err, &rpcErr) && rpcErr.HTTPStatus() == http.StatusTooManyRequests {
			return "", ErrQuota
		}
		return "", err
	}
	var finish string
	for event := range events {
		if err != nil {
			continue
		} // Drain the upstream producer before releasing the engine.
		switch event.Kind {
		case aistudio.EventError:
			err = event.Err
			if err == nil {
				err = errors.New("fixture stream failed")
			}
		case aistudio.EventText:
			err = emit(event.Text)
		case aistudio.EventFinish:
			finish = event.FinishReason
		}
		if err != nil {
			cancel()
		}
	}
	if err != nil {
		return "", err
	}
	if finish == "" {
		return "", ctx.Err()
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
