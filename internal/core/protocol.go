package core

import (
	"bytes"
	"encoding/json"
	"strings"
)

// UsageSource distinguishes authoritative upstream token counts from local
// tokenizer estimates or unavailable usage statistics.
type UsageSource string

const (
	UsageSourceUnavailable UsageSource = "unavailable"
	UsageSourceUpstream    UsageSource = "upstream"
	UsageSourceEstimated   UsageSource = "estimated"
)

// NormalizeUsageSource returns "upstream", "estimated", or "unavailable".
func NormalizeUsageSource(src UsageSource) string {
	switch src {
	case UsageSourceUpstream:
		return string(UsageSourceUpstream)
	case UsageSourceEstimated:
		return string(UsageSourceEstimated)
	default:
		return string(UsageSourceUnavailable)
	}
}

// SchemaMode describes how a structured-output response_format is enforced.
type SchemaMode string

const (
	SchemaModeNone       SchemaMode = ""
	SchemaModeJSONObject SchemaMode = "json_object"
	SchemaModeNative     SchemaMode = "native"
	SchemaModeGuided     SchemaMode = "guided"
)

// Usage holds token accounting for a single completion.
type Usage struct {
	PromptTokens     int64       `json:"prompt_tokens"`
	CompletionTokens int64       `json:"completion_tokens"`
	TotalTokens      int64       `json:"total_tokens"`
	ReasoningTokens  int64       `json:"reasoning_tokens,omitempty"`
	CachedTokens     int64       `json:"cached_tokens,omitempty"`
	Source           UsageSource `json:"-"`
}

// ToolCall represents a single model-issued function call.
type ToolCall struct {
	ID               string `json:"id"`
	Type             string `json:"type"`
	Name             string `json:"name"`
	Arguments        string `json:"arguments"`
	ThoughtSignature string `json:"thought_signature,omitempty"`
}

// FunctionDef defines a callable function tool in OpenAI format.
type FunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Strict      bool            `json:"strict,omitempty"`
}

// ToolDef represents a tool entry supplied by an OpenAI client.
type ToolDef struct {
	Type     string       `json:"type"`
	Function *FunctionDef `json:"function,omitempty"`
	Legacy   bool         `json:"-"`
}

// ToolChoice specifies how the model may select tools for a request.
type ToolChoice struct {
	Mode         string   `json:"mode,omitempty"`
	AllowedNames []string `json:"allowed_names,omitempty"`
}

// ResponseFormat specifies OpenAI structured output constraints.
type ResponseFormat struct {
	Type        string          `json:"type"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
}

// Message is a normalized OpenAI Chat Completions turn.
type Message struct {
	Role         string     `json:"role"`
	Content      string     `json:"content"`
	Refusal      string     `json:"refusal,omitempty"`
	Name         string     `json:"name,omitempty"`
	ToolCallID   string     `json:"tool_call_id,omitempty"`
	ToolCalls    []ToolCall `json:"tool_calls,omitempty"`
	FunctionCall *ToolCall  `json:"function_call,omitempty"`
}

// GenerateOptions carries generation, tool, thinking, and structured-output
// settings forwarded from /v1/chat/completions to the generation core.
type GenerateOptions struct {
	Temperature       *float64
	TopP              *float64
	TopK              *int
	MaxTokens         *int64
	Stop              []string
	Seed              *int64
	ReasoningEffort   string
	ThinkingBudget    *int64
	HideThinking      bool
	Tools             []ToolDef
	ToolChoice        ToolChoice
	ParallelToolCalls *bool
	LegacyFunctions   bool
	ResponseFormat    *ResponseFormat
	IncludeUsage      bool
}

// StreamChunk represents one incremental output item emitted by the engine.
type StreamChunk struct {
	Text      string
	Reasoning string
	ToolCall  *ToolCall
}

// GenerateResult summarizes the terminal outcome of a generation call.
type GenerateResult struct {
	FinishReason         string
	ProviderFinishReason string
	Usage                *Usage
	ToolCallCount        int
	SchemaMode           SchemaMode
	Retry                *RetryTelemetry
}

// CanonicalJSON returns a key-sorted compact JSON representation for hashing
// and signature matching, falling back to trimmed text for non-JSON input.
func CanonicalJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}"
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return trimmed
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return trimmed
	}
	return string(encoded)
}

// NormalizeToolArguments converts a tool-call arguments string into a valid
// JSON object payload suitable for upstream functionCall encoding.
func NormalizeToolArguments(raw string) json.RawMessage {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return json.RawMessage(`{}`)
	}
	if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	encoded, _ := json.Marshal(map[string]string{"_raw": raw})
	return encoded
}

// NormalizeToolResultContent converts a tool message's text content into a
// valid JSON object payload suitable for upstream functionResponse encoding.
func NormalizeToolResultContent(text string) json.RawMessage {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return json.RawMessage(`{"result":""}`)
	}
	if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
		var obj map[string]json.RawMessage
		if json.Unmarshal([]byte(trimmed), &obj) == nil && obj != nil {
			var compact bytes.Buffer
			if json.Compact(&compact, []byte(trimmed)) == nil {
				return json.RawMessage(compact.Bytes())
			}
			return json.RawMessage(trimmed)
		}
	}
	encoded, _ := json.Marshal(map[string]string{"result": text})
	return encoded
}
