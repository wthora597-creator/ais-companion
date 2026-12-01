package fixture

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"
)

func Mode(prompt string) string {
	if mode, ok := strings.CutPrefix(strings.TrimSpace(prompt), "[ais-test:"); ok {
		switch mode {
		case "hold]", "quota]", "truncate]":
			return strings.TrimSuffix(mode, "]")
		}
	}
	return "normal"
}

const QuotaWire = `[8,"offline fixture quota"]`

var firstFrame = "[[" + frame("本地") + ","

// Synthetic usage belongs to the synthetic response. A complete usage frame
// keeps Mag from loading the tokenizer and caching segments of the chat.
var lastFrame = frame("响应🙂") + ",[[[null,1]],null,[0,0,0]]],[0]]"

// Stream produces two synthetic Mag wire frames. The delay makes live flush and
// cancellation observable. It represents the fixture, not core processing time.
func Stream(ctx context.Context, mode string) io.ReadCloser {
	ctx, cancel := context.WithCancel(ctx)
	delay := 25 * time.Millisecond
	switch mode {
	case "truncate":
		delay = 0
	case "hold":
		delay = 5 * time.Second
	}
	s := &stream{ctx: ctx, cancel: cancel, delay: delay}
	s.frame.Reset(firstFrame)
	return s
}

type stream struct {
	ctx    context.Context
	cancel context.CancelFunc
	frame  strings.Reader
	delay  time.Duration
}

func (s *stream) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if s.frame.Len() > 0 || s.delay == 0 {
		return s.frame.Read(p)
	}
	timer := time.NewTimer(s.delay)
	defer timer.Stop()
	select {
	case <-s.ctx.Done():
		return 0, s.ctx.Err()
	case <-timer.C:
		s.delay = 0
		s.frame.Reset(lastFrame)
		return s.frame.Read(p)
	}
}

func (s *stream) Close() error {
	s.cancel()
	return nil
}

func frame(text string) string {
	content := []any{[]any{[]any{nil, text}}, "model"}
	wire, _ := json.Marshal([]any{[]any{[]any{content}}})
	return string(wire)
}
