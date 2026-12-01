package core

import (
	"context"
	"encoding/base64"
	"errors"
)

const Model = "ais-offline"
const SessionFixtureModel = "ais-session-fixture"
const Address = "127.0.0.1:41891"
const Version = "0.3.0"

var ErrQuota = errors.New("fixture quota exceeded")

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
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
