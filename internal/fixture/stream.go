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

// Stream produces two synthetic Mag wire frames. The delay makes live flush and
// cancellation observable. It represents the fixture, not core processing time.
func Stream(ctx context.Context, mode string) io.ReadCloser {
	reader, writer := io.Pipe()
	go func() {
		defer writer.Close()
		if _, err := io.WriteString(writer, "[["+frame("本地")+","); err != nil {
			return
		}
		if mode == "truncate" {
			return
		}
		delay := 25 * time.Millisecond
		if mode == "hold" {
			delay = 5 * time.Second
		}
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			_ = writer.CloseWithError(ctx.Err())
		case <-timer.C:
			_, _ = io.WriteString(writer, frame("响应🙂")+",[[[null,1]]]],[0]]")
		}
	}()
	return reader
}

func frame(text string) string {
	content := []any{[]any{[]any{nil, text}}, "model"}
	wire, _ := json.Marshal([]any{[]any{[]any{content}}})
	return string(wire)
}
