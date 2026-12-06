package receive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

type Summary struct {
	TextBytes int    `json:"textBytes"`
	Deltas    int    `json:"deltas"`
	Finish    string `json:"finish"`
}

type textInput struct {
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
}

// Fixture produces only synthetic receive-side frames. It cannot contact a service.
func Fixture(frames int) []byte {
	var result strings.Builder
	result.WriteString("[[")
	part := []any{nil, "你好🙂 scripted response"}
	content := []any{[]any{part}, "model"}
	frame, _ := json.Marshal([]any{[]any{[]any{content}}})
	for i := 0; i < frames; i++ {
		if i > 0 {
			result.WriteByte(',')
		}
		result.Write(frame)
	}
	result.WriteString(`,[[[null,1]]]],[0]]`)
	return []byte(result.String())
}

func Input(size int) []byte {
	count := size / 14
	if count < 0 {
		count = 0
	}
	text := strings.Repeat("语料📚abc.", count)
	encoded, _ := json.Marshal(map[string]any{
		"messages": []map[string]string{{"role": "user", "content": text}},
	})
	return encoded
}

// Decode calls the unchanged receive functions selected by the source extractor.
func Decode(source io.Reader, onDelta func(string) error) (Summary, error) {
	var result Summary
	decoder := NewFrameDecoder()
	err := DecodeGenerateStream(source, decoder, func(event Event) error {
		switch event.Kind {
		case EventText:
			result.TextBytes += len(event.Text)
			result.Deltas++
			if onDelta != nil {
				return onDelta(event.Text)
			}
		case EventFinish:
			result.Finish = event.FinishReason
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	return result, decoder.End()
}

func ParseInput(data []byte) error {
	var input textInput
	if err := json.Unmarshal(data, &input); err != nil {
		return err
	}
	if len(input.Messages) != 1 || input.Messages[0].Role != "user" || input.Messages[0].Content == "" {
		return errors.New("invalid fixture input")
	}
	return nil
}

func TestStatus(err error) int {
	var rpc *RPCError
	if errors.As(err, &rpc) {
		return rpc.HTTPStatus()
	}
	return 0
}

func SyntheticStop() error {
	matcher := newStopSequenceMatcher([]string{"结束"})
	before, found := matcher.write("正文结")
	if before != "正文" || found != "" {
		return fmt.Errorf("first chunk %q / %q", before, found)
	}
	after, found := matcher.write("束ignored")
	if after != "" || found != "结束" {
		return fmt.Errorf("second chunk %q / %q", after, found)
	}
	return nil
}

// DecodeContext owns this reader for the duration of one receive operation.
func DecodeContext(ctx context.Context, source io.ReadCloser, onDelta func(string) error) (Summary, error) {
	stop := context.AfterFunc(ctx, func() { _ = source.Close() })
	defer stop()
	defer source.Close()
	result, err := Decode(source, onDelta)
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	return result, err
}
