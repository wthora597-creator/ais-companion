package core

import (
	"context"
	"encoding/base64"
	"errors"
)

const Model = "ais-offline"
const SessionFixtureModel = "ais-session-fixture"
const Address = "127.0.0.1:41891"
const Version = "0.5.0"

var (
	ErrQuota           = errors.New("upstream quota exceeded")
	ErrNetwork         = errors.New("upstream network error")
	ErrContextOverflow = errors.New("input exceeds model context limit")
	ErrModelNotFound   = errors.New("model not available in catalog")
	ErrUpstream        = errors.New("upstream generation error")
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Name    string `json:"name,omitempty"`
}

type GenerateOptions struct {
	Temperature     *float64
	TopP            *float64
	TopK            *int
	MaxTokens       *int64
	Stop            []string
	ReasoningEffort string
}

type StreamChunk struct {
	Text      string
	Reasoning string
}

type Generator interface {
	Name() string
	Generate(context.Context, []Message, func(string) error) (string, error)
	Close()
}

func ValidToken(value string) bool {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(value)
	return err == nil && len(raw) == 32
}
