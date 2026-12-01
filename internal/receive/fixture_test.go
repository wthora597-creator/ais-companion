package receive

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type limitedReader struct {
	source io.Reader
	size   int
}

func (r limitedReader) Read(p []byte) (int, error) {
	return r.source.Read(p[:min(len(p), r.size)])
}

func TestReceive(t *testing.T) {
	input := Fixture(256)
	for _, width := range []int{1, 7, 4096} {
		result, err := Decode(limitedReader{bytes.NewReader(input), width}, nil)
		if err != nil || result.Deltas != 256 || result.Finish != "stop" || result.TextBytes != len("你好🙂 scripted response")*256 {
			t.Fatalf("width %d: %#v %v", width, result, err)
		}
	}
	result, err := Decode(strings.NewReader(`[[],[8,"synthetic quota"]]`), nil)
	if TestStatus(err) != 429 || result.Deltas != 0 {
		t.Fatalf("quota %#v %v", result, err)
	}
	_, err = Decode(strings.NewReader(`[[],[0]]`), nil)
	if !errors.Is(err, errMissingFinishFrame) {
		t.Fatalf("missing terminal frame: %v", err)
	}
	_, err = Decode(strings.NewReader(`[[[null[`), nil)
	if err == nil {
		t.Fatal("malformed frame passed")
	}
	if err := SyntheticStop(); err != nil {
		t.Fatal(err)
	}
}

func TestCancelWhileSourceIsWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	defer writer.Close()
	defer reader.Close()
	written := make(chan error, 1)
	frame := Fixture(1)
	end := bytes.Index(frame, []byte(`,[[[null,1]]]`))
	if end < 0 {
		t.Fatal("fixture is missing final frame")
	}
	go func() {
		_, err := writer.Write(frame[:end+1])
		written <- err
	}()
	result := make(chan error, 1)
	cancelFromDelta := make(chan struct{})
	go func() {
		_, err := DecodeContext(ctx, reader, func(text string) error {
			if text != "你好🙂 scripted response" {
				return errors.New("unexpected delta: " + text)
			}
			close(cancelFromDelta)
			return nil
		})
		result <- err
	}()
	select {
	case <-cancelFromDelta:
	case <-time.After(time.Second):
		t.Fatal("first delta took too long")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("decode blocked after cancel")
	}
	select {
	case err := <-written:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("synthetic upstream writer blocked")
	}
}
