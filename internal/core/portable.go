//go:build !mag

package core

import (
	"context"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/fixture"
	"github.com/Mag1cFall/AIStudio2API/companion/internal/receive"
)

type offlineDecoder struct{}

const VersionDescription = "Mag v0.3.16 receive decoder"
const EngineName = "mag-receive-fixture"
const OnlineEngineName = "mag-receive-fixture"
const HasSpiderMonkey = false

func New() (Generator, error)       { return offlineDecoder{}, nil }
func (offlineDecoder) Name() string { return EngineName }
func (offlineDecoder) Close()       {}

func (offlineDecoder) Generate(ctx context.Context, messages []Message, emit func(string) error) (string, error) {
	if len(messages) == 0 {
		return "", ErrInvalidInput
	}
	mode := fixture.Mode(messages[len(messages)-1].Content)
	if mode == "quota" {
		return "", ErrQuota
	}
	result, err := receive.DecodeContext(ctx, fixture.Stream(ctx, mode), emit)
	return result.Finish, err
}
