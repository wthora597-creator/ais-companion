package localapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

type rawMessage struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	Refusal      string          `json:"refusal"`
	Name         string          `json:"name"`
	ToolCallID   string          `json:"tool_call_id"`
	ToolCalls    []rawToolCall   `json:"tool_calls"`
	FunctionCall *struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function_call"`
}

type rawToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
	Signature        string `json:"signature"`
	ThoughtSignature string `json:"thought_signature"`
	ExtraContent     struct {
		Google struct {
			ThoughtSignature string `json:"thought_signature"`
		} `json:"google"`
	} `json:"extra_content"`
}

type rawTool struct {
	Type     string `json:"type"`
	Function *struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
		Strict      *bool           `json:"strict"`
	} `json:"function"`
}

type rawStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type rawExtraBody struct {
	Google struct {
		ThinkingConfig *struct {
			IncludeThoughts *bool  `json:"include_thoughts"`
			ThinkingLevel   string `json:"thinking_level"`
			ThinkingBudget  *int64 `json:"thinking_budget"`
		} `json:"thinking_config"`
	} `json:"google"`
}

type chatRequest struct {
	Model               string            `json:"model"`
	Messages            []rawMessage      `json:"messages"`
	Stream              bool              `json:"stream"`
	StreamOptions       *rawStreamOptions `json:"stream_options"`
	Temperature         *float64          `json:"temperature"`
	TopP                *float64          `json:"top_p"`
	TopK                *int              `json:"top_k"`
	MaxTokens           *int64            `json:"max_tokens"`
	MaxCompletionTokens *int64            `json:"max_completion_tokens"`
	Stop                json.RawMessage   `json:"stop"`
	Seed                *int64            `json:"seed"`
	ReasoningEffort     string            `json:"reasoning_effort"`
	Reasoning           json.RawMessage   `json:"reasoning"`
	ExtraBody           rawExtraBody      `json:"extra_body"`
	Tools               []rawTool         `json:"tools"`
	ToolChoice          json.RawMessage   `json:"tool_choice"`
	ParallelToolCalls   *bool             `json:"parallel_tool_calls"`
	Functions           []json.RawMessage `json:"functions"`
	FunctionCall        json.RawMessage   `json:"function_call"`
	ResponseFormat      json.RawMessage   `json:"response_format"`
}

type requestValidationError struct {
	code    string
	message string
}

func (e *requestValidationError) Error() string { return e.message }

func rawJSONPresent(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func parseChatRequest(input chatRequest) ([]core.Message, core.GenerateOptions, *requestValidationError) {
	if input.Model == "" || len(input.Model) > 256 {
		return nil, core.GenerateOptions{}, &requestValidationError{
			code:    "invalid_input",
			message: "Choose a companion model and send valid messages.",
		}
	}
	messages, verr := parseMessages(input.Messages)
	if verr != nil {
		return nil, core.GenerateOptions{}, verr
	}
	stop, verr := parseStopSequences(input.Stop)
	if verr != nil {
		return nil, core.GenerateOptions{}, verr
	}
	opts := core.GenerateOptions{
		Temperature:       input.Temperature,
		TopP:              input.TopP,
		TopK:              input.TopK,
		MaxTokens:         input.MaxTokens,
		Stop:              stop,
		Seed:              input.Seed,
		ReasoningEffort:   strings.TrimSpace(input.ReasoningEffort),
		ParallelToolCalls: input.ParallelToolCalls,
		IncludeUsage:      input.StreamOptions != nil && input.StreamOptions.IncludeUsage,
	}
	if input.MaxCompletionTokens != nil {
		opts.MaxTokens = input.MaxCompletionTokens
	}
	if (input.MaxTokens != nil && *input.MaxTokens <= 0) ||
		(input.MaxCompletionTokens != nil && *input.MaxCompletionTokens <= 0) {
		return nil, core.GenerateOptions{}, &requestValidationError{code: "invalid_input", message: "Token limits must be positive."}
	}
	if input.TopP != nil && (*input.TopP < 0 || *input.TopP > 1) {
		return nil, core.GenerateOptions{}, &requestValidationError{code: "invalid_input", message: "top_p must be between 0 and 1."}
	}
	if input.TopK != nil && *input.TopK < 0 {
		return nil, core.GenerateOptions{}, &requestValidationError{code: "invalid_input", message: "top_k cannot be negative."}
	}
	if input.Temperature != nil && (*input.Temperature < 0 || *input.Temperature > 2) {
		return nil, core.GenerateOptions{}, &requestValidationError{code: "invalid_input", message: "temperature must be between 0 and 2."}
	}
	if rawJSONPresent(input.Reasoning) {
		var reasoning struct {
			Effort string `json:"effort"`
		}
		if err := json.Unmarshal(input.Reasoning, &reasoning); err != nil {
			return nil, core.GenerateOptions{}, &requestValidationError{
				code:    "invalid_input",
				message: "reasoning must be a JSON object.",
			}
		}
		if strings.TrimSpace(reasoning.Effort) != "" {
			opts.ReasoningEffort = strings.TrimSpace(reasoning.Effort)
		}
	}
	if tc := input.ExtraBody.Google.ThinkingConfig; tc != nil {
		if strings.TrimSpace(tc.ThinkingLevel) != "" {
			opts.ReasoningEffort = strings.TrimSpace(tc.ThinkingLevel)
		}
		if tc.ThinkingBudget != nil {
			if *tc.ThinkingBudget < -1 {
				return nil, core.GenerateOptions{}, &requestValidationError{code: "invalid_input", message: "thinking_budget must be -1 or non-negative."}
			}
			if *tc.ThinkingBudget != -1 {
				opts.ThinkingBudget = tc.ThinkingBudget
			}
		}
		if tc.IncludeThoughts != nil {
			opts.HideThinking = !*tc.IncludeThoughts
		}
	}

	switch strings.ToLower(opts.ReasoningEffort) {
	case "", "none", "minimal", "low", "medium", "high", "xhigh", "extra_high", "max", "auto", "thinking_level_unspecified":
	default:
		return nil, core.GenerateOptions{}, &requestValidationError{code: "invalid_input", message: "Unsupported reasoning effort."}
	}

	if err := parseToolsAndChoice(&opts, input.Tools, input.ToolChoice, input.Functions, input.FunctionCall); err != nil {
		return nil, core.GenerateOptions{}, err
	}
	if rf, err := parseResponseFormat(input.ResponseFormat); err != nil {
		return nil, core.GenerateOptions{}, err
	} else {
		opts.ResponseFormat = rf
	}
	return messages, opts, nil
}

func parseMessages(raw []rawMessage) ([]core.Message, *requestValidationError) {
	if len(raw) == 0 || len(raw) > 2048 {
		return nil, &requestValidationError{
			code:    "invalid_input",
			message: "Provide between 1 and 2048 messages.",
		}
	}
	messages := make([]core.Message, 0, len(raw))
	hasTurn := false
	for _, m := range raw {
		switch m.Role {
		case "user", "assistant", "tool", "function":
			hasTurn = true
		case "system", "developer":
		default:
			return nil, &requestValidationError{
				code:    "invalid_input",
				message: fmt.Sprintf("Unsupported message role %q.", m.Role),
			}
		}
		text, verr := extractMessageText(m.Content)
		if verr != nil {
			return nil, verr
		}
		msg := core.Message{
			Role:       m.Role,
			Content:    text,
			Refusal:    m.Refusal,
			Name:       strings.TrimSpace(m.Name),
			ToolCallID: strings.TrimSpace(m.ToolCallID),
		}
		if m.Role == "function" && msg.Name == "" {
			return nil, &requestValidationError{code: "invalid_input", message: "function messages require name."}
		}
		if m.Role == "tool" && msg.ToolCallID == "" && msg.Name == "" {
			return nil, &requestValidationError{
				code:    "invalid_input",
				message: "tool messages require tool_call_id or name.",
			}
		}
		if m.Role == "assistant" {
			for _, tc := range m.ToolCalls {
				if tc.Type != "" && tc.Type != "function" {
					return nil, &requestValidationError{
						code:    "unsupported_tool_type",
						message: fmt.Sprintf("Unsupported assistant tool_calls type %q.", tc.Type),
					}
				}
				if strings.TrimSpace(tc.Function.Name) == "" {
					return nil, &requestValidationError{
						code:    "invalid_input",
						message: "assistant tool_calls entry is missing function.name.",
					}
				}
				sig := tc.ExtraContent.Google.ThoughtSignature
				if sig == "" {
					sig = tc.Signature
				}
				if sig == "" {
					sig = tc.ThoughtSignature
				}
				msg.ToolCalls = append(msg.ToolCalls, core.ToolCall{
					ID:               strings.TrimSpace(tc.ID),
					Type:             "function",
					Name:             strings.TrimSpace(tc.Function.Name),
					Arguments:        tc.Function.Arguments,
					ThoughtSignature: sig,
				})
			}
			if m.FunctionCall != nil {
				if strings.TrimSpace(m.FunctionCall.Name) == "" {
					return nil, &requestValidationError{
						code:    "invalid_input",
						message: "assistant function_call is missing name.",
					}
				}
				msg.FunctionCall = &core.ToolCall{
					Type:      "function",
					Name:      strings.TrimSpace(m.FunctionCall.Name),
					Arguments: m.FunctionCall.Arguments,
				}
			}
			if strings.TrimSpace(msg.Content) == "" && strings.TrimSpace(msg.Refusal) == "" && len(msg.ToolCalls) == 0 && msg.FunctionCall == nil {
				return nil, &requestValidationError{code: "invalid_input", message: "assistant messages require content, a refusal, or a tool call."}
			}
		}
		messages = append(messages, msg)
	}
	if !hasTurn {
		return nil, &requestValidationError{
			code:    "invalid_input",
			message: "Choose a companion model and send at least one conversation message.",
		}
	}
	return messages, nil
}

func extractMessageText(raw json.RawMessage) (string, *requestValidationError) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	if trimmed[0] == '"' {
		var text string
		if json.Unmarshal(trimmed, &text) != nil {
			return "", &requestValidationError{code: "invalid_input", message: "Message content string is invalid JSON."}
		}
		return text, nil
	}
	if trimmed[0] == '[' {
		var parts []struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Refusal string `json:"refusal"`
		}
		if json.Unmarshal(trimmed, &parts) != nil {
			return "", &requestValidationError{code: "invalid_input", message: "Message content array is invalid JSON."}
		}
		var sb strings.Builder
		for _, part := range parts {
			switch part.Type {
			case "", "text", "input_text", "output_text":
				sb.WriteString(part.Text)
			case "refusal":
				sb.WriteString(part.Refusal)
			default:
				return "", &requestValidationError{
					code:    "unsupported_content_type",
					message: fmt.Sprintf("Unsupported message content block type %q; this version supports text and tool messages only.", part.Type),
				}
			}
		}
		return sb.String(), nil
	}
	// Some clients pass a raw JSON object directly in a tool message's content.
	if trimmed[0] == '{' {
		var compact bytes.Buffer
		if json.Compact(&compact, trimmed) == nil {
			return compact.String(), nil
		}
	}
	return "", &requestValidationError{code: "invalid_input", message: "Message content must be a string, array of text blocks, or null."}
}

func parseStopSequences(raw json.RawMessage) ([]string, *requestValidationError) {
	if !rawJSONPresent(raw) {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if trimmed[0] == '"' {
		var single string
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return nil, &requestValidationError{code: "invalid_input", message: "stop must be a string or string array."}
		}
		if single == "" {
			return nil, nil
		}
		return []string{single}, nil
	}
	if trimmed[0] == '[' {
		var list []*string
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, &requestValidationError{code: "invalid_input", message: "stop must be a string or string array."}
		}
		out := make([]string, 0, len(list))
		for _, item := range list {
			if item == nil {
				return nil, &requestValidationError{code: "invalid_input", message: "stop must be a string or string array."}
			}
			if *item != "" {
				out = append(out, *item)
			}
		}
		return out, nil
	}
	return nil, &requestValidationError{code: "invalid_input", message: "stop must be a string or string array."}
}

func parseToolsAndChoice(
	opts *core.GenerateOptions,
	tools []rawTool,
	toolChoice json.RawMessage,
	functions []json.RawMessage,
	functionCall json.RawMessage,
) *requestValidationError {
	if (len(functions) > 0 || rawJSONPresent(functionCall)) && (len(tools) > 0 || rawJSONPresent(toolChoice)) {
		return &requestValidationError{
			code:    "invalid_input",
			message: "Use either tools/tool_choice or legacy functions/function_call.",
		}
	}
	seen := make(map[string]bool, len(tools)+len(functions))

	if len(functions) > 0 {
		opts.LegacyFunctions = true
		for _, rawFn := range functions {
			var fn struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
			}
			if err := json.Unmarshal(rawFn, &fn); err != nil {
				return &requestValidationError{code: "invalid_input", message: "Invalid legacy functions entry."}
			}
			name := strings.TrimSpace(fn.Name)
			if name == "" {
				return &requestValidationError{code: "invalid_input", message: "Legacy function name is required."}
			}
			if seen[name] {
				return &requestValidationError{code: "invalid_input", message: fmt.Sprintf("Duplicate function name %q.", name)}
			}
			if err := validateToolParametersJSON(fn.Parameters, name); err != nil {
				return err
			}
			seen[name] = true
			opts.Tools = append(opts.Tools, core.ToolDef{
				Type:   "function",
				Legacy: true,
				Function: &core.FunctionDef{
					Name:        name,
					Description: fn.Description,
					Parameters:  fn.Parameters,
				},
			})
		}
		single := false
		opts.ParallelToolCalls = &single
	} else {
		for _, t := range tools {
			if t.Type != "function" {
				return &requestValidationError{
					code:    "unsupported_tool_type",
					message: fmt.Sprintf("Unsupported tool type %q; only function tools are supported.", t.Type),
				}
			}
			if t.Function == nil {
				return &requestValidationError{code: "invalid_input", message: "Function tool definition is required."}
			}
			name := strings.TrimSpace(t.Function.Name)
			if name == "" {
				return &requestValidationError{code: "invalid_input", message: "Function tool name is required."}
			}
			if seen[name] {
				return &requestValidationError{code: "invalid_input", message: fmt.Sprintf("Duplicate tool name %q.", name)}
			}
			if err := validateToolParametersJSON(t.Function.Parameters, name); err != nil {
				return err
			}
			seen[name] = true
			opts.Tools = append(opts.Tools, core.ToolDef{
				Type: "function",
				Function: &core.FunctionDef{
					Name:        name,
					Description: t.Function.Description,
					Parameters:  t.Function.Parameters,
					Strict:      t.Function.Strict != nil && *t.Function.Strict,
				},
			})
		}
	}

	if rawJSONPresent(toolChoice) {
		choice, err := parseToolChoice(toolChoice)
		if err != nil {
			return err
		}
		opts.ToolChoice = choice
	} else if rawJSONPresent(functionCall) {
		choice, err := parseLegacyFunctionCall(functionCall)
		if err != nil {
			return err
		}
		opts.ToolChoice = choice
	} else if len(opts.Tools) > 0 {
		opts.ToolChoice = core.ToolChoice{Mode: "auto"}
	}

	if opts.ToolChoice.Mode != "none" {
		for _, name := range opts.ToolChoice.AllowedNames {
			if !seen[name] {
				return &requestValidationError{
					code:    "invalid_input",
					message: fmt.Sprintf("tool_choice references undeclared function %q.", name),
				}
			}
		}
		if opts.ToolChoice.Mode == "required" && len(opts.Tools) == 0 {
			return &requestValidationError{
				code:    "invalid_input",
				message: "tool_choice requires at least one declared tool.",
			}
		}
	}
	return nil
}

func validateToolParametersJSON(raw json.RawMessage, name string) *requestValidationError {
	if !rawJSONPresent(raw) {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if trimmed[0] == '{' || bytes.Equal(trimmed, []byte("true")) {
		if json.Valid(trimmed) {
			return nil
		}
	}
	return &requestValidationError{
		code:    "invalid_input",
		message: fmt.Sprintf("Function %q parameters must be a valid JSON Schema object.", name),
	}
}

func parseToolChoice(raw json.RawMessage) (core.ToolChoice, *requestValidationError) {
	var mode string
	if json.Unmarshal(raw, &mode) == nil {
		switch mode {
		case "auto", "none", "required":
			return core.ToolChoice{Mode: mode}, nil
		default:
			return core.ToolChoice{}, &requestValidationError{
				code:    "invalid_input",
				message: fmt.Sprintf("Unsupported tool_choice %q.", mode),
			}
		}
	}
	type toolRef struct {
		Type     string `json:"type"`
		Name     string `json:"name"`
		Function *struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	var obj struct {
		Type     string `json:"type"`
		Name     string `json:"name"`
		Function *struct {
			Name string `json:"name"`
		} `json:"function"`
		Mode         string    `json:"mode"`
		Tools        []toolRef `json:"tools"`
		AllowedTools *struct {
			Mode  string    `json:"mode"`
			Tools []toolRef `json:"tools"`
		} `json:"allowed_tools"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return core.ToolChoice{}, &requestValidationError{
			code:    "invalid_input",
			message: "tool_choice must be a string or object.",
		}
	}
	switch obj.Type {
	case "function":
		name := strings.TrimSpace(obj.Name)
		if obj.Function != nil && strings.TrimSpace(obj.Function.Name) != "" {
			name = strings.TrimSpace(obj.Function.Name)
		}
		if name == "" {
			return core.ToolChoice{}, &requestValidationError{
				code:    "invalid_input",
				message: "Named function tool_choice requires function.name.",
			}
		}
		return core.ToolChoice{Mode: "required", AllowedNames: []string{name}}, nil
	case "allowed_tools":
		m, list := obj.Mode, obj.Tools
		if obj.AllowedTools != nil {
			m, list = obj.AllowedTools.Mode, obj.AllowedTools.Tools
		}
		if m != "auto" && m != "required" {
			return core.ToolChoice{}, &requestValidationError{
				code:    "invalid_input",
				message: "allowed_tools tool_choice mode must be auto or required.",
			}
		}
		names := make([]string, 0, len(list))
		for _, ref := range list {
			if ref.Type != "" && ref.Type != "function" {
				return core.ToolChoice{}, &requestValidationError{
					code:    "unsupported_tool_type",
					message: fmt.Sprintf("Unsupported allowed_tools entry type %q.", ref.Type),
				}
			}
			n := strings.TrimSpace(ref.Name)
			if ref.Function != nil && strings.TrimSpace(ref.Function.Name) != "" {
				n = strings.TrimSpace(ref.Function.Name)
			}
			if n == "" {
				return core.ToolChoice{}, &requestValidationError{
					code:    "invalid_input",
					message: "allowed_tools function entry requires name.",
				}
			}
			names = append(names, n)
		}
		if len(names) == 0 {
			return core.ToolChoice{}, &requestValidationError{
				code:    "invalid_input",
				message: "allowed_tools tool_choice requires at least one tool.",
			}
		}
		return core.ToolChoice{Mode: m, AllowedNames: names}, nil
	default:
		return core.ToolChoice{}, &requestValidationError{
			code:    "unsupported_tool_choice",
			message: fmt.Sprintf("Unsupported tool_choice type %q.", obj.Type),
		}
	}
}

func parseLegacyFunctionCall(raw json.RawMessage) (core.ToolChoice, *requestValidationError) {
	var mode string
	if json.Unmarshal(raw, &mode) == nil {
		switch mode {
		case "auto", "none":
			return core.ToolChoice{Mode: mode}, nil
		default:
			return core.ToolChoice{}, &requestValidationError{
				code:    "invalid_input",
				message: fmt.Sprintf("Unsupported function_call %q.", mode),
			}
		}
	}
	var named struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &named); err != nil || strings.TrimSpace(named.Name) == "" {
		return core.ToolChoice{}, &requestValidationError{
			code:    "invalid_input",
			message: "function_call must be 'auto', 'none', or {\"name\":\"...\"}.",
		}
	}
	return core.ToolChoice{Mode: "required", AllowedNames: []string{strings.TrimSpace(named.Name)}}, nil
}

func parseResponseFormat(raw json.RawMessage) (*core.ResponseFormat, *requestValidationError) {
	if !rawJSONPresent(raw) {
		return nil, nil
	}
	var rf struct {
		Type       string `json:"type"`
		JSONSchema *struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Schema      json.RawMessage `json:"schema"`
			Strict      *bool           `json:"strict"`
		} `json:"json_schema"`
	}
	if err := json.Unmarshal(raw, &rf); err != nil {
		return nil, &requestValidationError{
			code:    "invalid_input",
			message: "response_format must be a JSON object.",
		}
	}
	switch rf.Type {
	case "", "text":
		return &core.ResponseFormat{Type: "text"}, nil
	case "json_object":
		return &core.ResponseFormat{Type: "json_object"}, nil
	case "json_schema":
		if rf.JSONSchema == nil || !rawJSONPresent(rf.JSONSchema.Schema) {
			return nil, &requestValidationError{
				code:    "invalid_input",
				message: "response_format json_schema requires json_schema.schema.",
			}
		}
		trimmed := bytes.TrimSpace(rf.JSONSchema.Schema)
		if trimmed[0] != '{' || !json.Valid(trimmed) {
			return nil, &requestValidationError{
				code:    "invalid_input",
				message: "response_format json_schema.schema must be a valid JSON object.",
			}
		}
		return &core.ResponseFormat{
			Type:        "json_schema",
			Name:        strings.TrimSpace(rf.JSONSchema.Name),
			Description: strings.TrimSpace(rf.JSONSchema.Description),
			Schema:      trimmed,
			Strict:      rf.JSONSchema.Strict,
		}, nil
	default:
		return nil, &requestValidationError{
			code:    "invalid_input",
			message: fmt.Sprintf("Unsupported response_format type %q.", rf.Type),
		}
	}
}
