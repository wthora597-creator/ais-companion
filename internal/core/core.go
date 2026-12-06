package core

import (
	"context"
	"encoding/base64"
	"errors"
)

const Model = "ais-offline"
const SessionFixtureModel = "ais-session-fixture"
const DefaultPort = 41891
const Address = "127.0.0.1:41891"
const Version = "1.0.0"

var (
	ErrQuota                       = errors.New("upstream quota exceeded")
	ErrNetwork                     = errors.New("upstream network error")
	ErrContextOverflow             = errors.New("input exceeds model context limit")
	ErrModelNotFound               = errors.New("model not available in catalog")
	ErrModelPermissionDenied       = errors.New("model permission denied")
	ErrTransientPermissionDenied   = errors.New("transient upstream permission rejection")
	ErrTransientServer             = errors.New("transient upstream server error")
	ErrUpstreamRuntime             = errors.New("upstream waa runtime failure")
	ErrUpstream                    = errors.New("upstream generation error")
	ErrInvalidInput                = errors.New("invalid protocol input")
	ErrUnsupportedFeature          = errors.New("unsupported protocol feature")
	ErrStructuredOutputUnsupported = errors.New("structured output not supported")
	ErrToolCall                    = errors.New("tool call execution error")
	ErrContentBlocked              = errors.New("content blocked by upstream policy")
	ErrStreamInterrupted           = errors.New("upstream stream interrupted")
	ErrAbnormalFinish              = errors.New("upstream abnormal generation finish")
	ErrProxyConfig                 = errors.New("invalid proxy configuration")
	ErrProxyConnect                = errors.New("proxy connection failed")
)

// UpstreamError wraps ErrUpstream (or a more specific sentinel) with a strictly
// sanitized diagnostic code (such as "upstream_rpc_3" or "upstream_http_500"),
// never raw upstream error text.
type UpstreamError struct {
	Code    string
	Message string
	Cause   error
}

func (e *UpstreamError) Error() string {
	if e == nil {
		return ErrUpstream.Error()
	}
	base := ErrUpstream
	if e.Cause != nil {
		base = e.Cause
	}
	if e.Code == "" {
		return base.Error()
	}
	return base.Error() + ": " + e.Code
}

func (e *UpstreamError) Unwrap() error {
	if e != nil && e.Cause != nil {
		return e.Cause
	}
	return ErrUpstream
}

// UpstreamDiagnosticCode returns the sanitized detail code if err wraps UpstreamError.
func UpstreamDiagnosticCode(err error) string {
	var ue *UpstreamError
	if errors.As(err, &ue) {
		return ue.Code
	}
	return ""
}

// ProtocolErrorMessage returns a safe, user-facing explanation carried by an
// UpstreamError when explicitly set by companion validation logic.
func ProtocolErrorMessage(err error) string {
	var ue *UpstreamError
	if errors.As(err, &ue) {
		return ue.Message
	}
	return ""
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
