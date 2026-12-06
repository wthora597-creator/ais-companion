//go:build mag

package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Mag1cFall/AIStudio2API/internal/aistudio"
)

// buildGenerateRequest translates normalized OpenAI messages and options into a
// Mag aistudio.GenerateRequest. It preserves mid-conversation system/developer
// notes without breaking assistant(tool_calls)->tool(results) adjacency, merges
// consecutive tool result messages into a single tool turn, restores remembered
// thought signatures, and detects how structured output schemas will be enforced.
func buildGenerateRequest(
	accountID, model string,
	messages []Message,
	opts GenerateOptions,
	online bool,
	sigs *ThoughtSignatureStore,
) (aistudio.GenerateRequest, SchemaMode, error) {
	input := aistudio.GenerateRequest{
		ID:        fmt.Sprintf("ais-%x", time.Now().UnixNano()),
		Model:     model,
		AccountID: accountID,
		Contents:  make([]aistudio.Content, 0, len(messages)),
		Config: aistudio.GenerationConfig{
			Temperature:     opts.Temperature,
			TopP:            opts.TopP,
			TopK:            opts.TopK,
			MaxOutputTokens: opts.MaxTokens,
			StopSequences:   opts.Stop,
			Seed:            opts.Seed,
			ReasoningEffort: opts.ReasoningEffort,
			ThinkingBudget:  opts.ThinkingBudget,
			HideThinking:    opts.HideThinking,
		},
	}

	var system []string
	var reminders []aistudio.Part

	for _, message := range messages {
		if message.Role == "system" || message.Role == "developer" {
			text := message.Content
			if message.Name != "" && text != "" {
				text = message.Name + ": " + text
			}
			if text == "" {
				continue
			}
			if len(input.Contents) == 0 || !online {
				system = append(system, text)
			} else {
				reminders = addSystemReminder(input.Contents, reminders, text)
			}
			continue
		}

		content, err := buildContentTurn(model, message, sigs)
		if err != nil {
			return aistudio.GenerateRequest{}, SchemaModeNone, err
		}
		if len(content.Parts) == 0 {
			continue
		}

		// Merge consecutive same-role turns so parallel tool responses stay
		// together and adjacent user/assistant messages never emit duplicate roles.
		if len(input.Contents) > 0 && input.Contents[len(input.Contents)-1].Role == content.Role {
			if content.Role == aistudio.RoleUser && len(reminders) > 0 {
				content.Parts = slices.Concat(reminders, content.Parts)
				reminders = nil
			}
			last := &input.Contents[len(input.Contents)-1]
			last.Parts = append(last.Parts, content.Parts...)
			continue
		}

		input.Contents, reminders = appendWithReminders(input.Contents, content, reminders)
	}

	if len(reminders) > 0 {
		if last := len(input.Contents) - 1; last >= 0 &&
			(input.Contents[last].Role == aistudio.RoleUser || input.Contents[last].Role == aistudio.RoleTool) {
			input.Contents[last].Parts = append(input.Contents[last].Parts, reminders...)
		} else {
			input.Contents = append(input.Contents, aistudio.Content{
				Role:  aistudio.RoleUser,
				Parts: reminders,
			})
		}
	}
	if len(system) > 0 {
		input.System = []string{strings.Join(system, "\n")}
	}

	tools, err := buildTools(opts)
	if err != nil {
		return aistudio.GenerateRequest{}, SchemaModeNone, err
	}
	input.Tools = tools

	schemaMode, err := applyResponseFormat(&input.Config, opts.ResponseFormat)
	if err != nil {
		return aistudio.GenerateRequest{}, SchemaModeNone, err
	}

	if online {
		input = aistudio.CompanionPrepareOnlineRequest(input)
	}
	return input, schemaMode, nil
}

func buildContentTurn(model string, message Message, sigs *ThoughtSignatureStore) (aistudio.Content, error) {
	switch message.Role {
	case "tool", "function":
		return aistudio.Content{
			Role: aistudio.RoleTool,
			Parts: []aistudio.Part{{
				FunctionResult: &aistudio.FunctionResult{
					ID:      message.ToolCallID,
					Name:    message.Name,
					Content: NormalizeToolResultContent(message.Content),
				},
			}},
		}, nil

	case "assistant":
		parts := make([]aistudio.Part, 0, len(message.ToolCalls)+2)
		text := message.Content
		if message.Name != "" && text != "" {
			text = message.Name + ": " + text
		}
		if text != "" {
			parts = append(parts, aistudio.Part{Text: text})
		}
		if message.Refusal != "" {
			parts = append(parts, aistudio.Part{Text: message.Refusal})
		}
		for _, call := range message.ToolCalls {
			sig := call.ThoughtSignature
			if sig == "" && sigs != nil {
				sig = sigs.Lookup(model, call)
			}
			parts = append(parts, aistudio.Part{
				FunctionCall: &aistudio.FunctionCall{
					ID:               call.ID,
					Name:             call.Name,
					Arguments:        NormalizeToolArguments(call.Arguments),
					ThoughtSignature: sig,
				},
				ThoughtSignature: sig,
			})
		}
		if message.FunctionCall != nil {
			sig := message.FunctionCall.ThoughtSignature
			if sig == "" && sigs != nil {
				sig = sigs.Lookup(model, *message.FunctionCall)
			}
			parts = append(parts, aistudio.Part{
				FunctionCall: &aistudio.FunctionCall{
					ID:               message.FunctionCall.ID,
					Name:             message.FunctionCall.Name,
					Arguments:        NormalizeToolArguments(message.FunctionCall.Arguments),
					ThoughtSignature: sig,
				},
				ThoughtSignature: sig,
			})
		}
		return aistudio.Content{Role: aistudio.RoleAssistant, Parts: parts}, nil

	case "user":
		text := message.Content
		if message.Name != "" && text != "" {
			text = message.Name + ": " + text
		}
		if text == "" {
			return aistudio.Content{Role: aistudio.RoleUser, Parts: []aistudio.Part{{Text: " "}}}, nil
		}
		return aistudio.Content{
			Role:  aistudio.RoleUser,
			Parts: []aistudio.Part{{Text: text}},
		}, nil

	default:
		return aistudio.Content{}, &UpstreamError{
			Cause:   ErrInvalidInput,
			Code:    "invalid_role",
			Message: "Unsupported message role.",
		}
	}
}

func buildTools(opts GenerateOptions) (aistudio.Tools, error) {
	if len(opts.Tools) == 0 && opts.ToolChoice.Mode == "" && len(opts.ToolChoice.AllowedNames) == 0 {
		return aistudio.Tools{}, nil
	}
	var mapped aistudio.Tools
	seen := make(map[string]bool, len(opts.Tools))
	for _, tool := range opts.Tools {
		if tool.Type != "function" || tool.Function == nil {
			return aistudio.Tools{}, &UpstreamError{
				Cause:   ErrUnsupportedFeature,
				Code:    "unsupported_tool_type",
				Message: "Only function tools are supported.",
			}
		}
		name := strings.TrimSpace(tool.Function.Name)
		if name == "" {
			return aistudio.Tools{}, &UpstreamError{
				Cause:   ErrInvalidInput,
				Code:    "invalid_tool_name",
				Message: "Function tool name is required.",
			}
		}
		if seen[name] {
			return aistudio.Tools{}, &UpstreamError{
				Cause:   ErrInvalidInput,
				Code:    "duplicate_tool_name",
				Message: fmt.Sprintf("Duplicate function tool name %q.", name),
			}
		}
		seen[name] = true
		params := tool.Function.Parameters
		if len(bytes.TrimSpace(params)) == 0 || bytes.Equal(bytes.TrimSpace(params), []byte("null")) {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		if err := aistudio.CompanionValidateFunctionSchema(params); err != nil {
			return aistudio.Tools{}, &UpstreamError{
				Cause:   ErrInvalidInput,
				Code:    "invalid_tool_schema",
				Message: fmt.Sprintf("Function %q has an invalid parameters JSON Schema.", name),
			}
		}
		mapped.Functions = append(mapped.Functions, aistudio.FunctionDeclaration{
			Name:        name,
			Description: tool.Function.Description,
			Parameters:  params,
			Strict:      tool.Function.Strict,
		})
	}

	mode := opts.ToolChoice.Mode
	if mode == "" && len(mapped.Functions) > 0 {
		mode = "auto"
	}
	allowed := append([]string(nil), opts.ToolChoice.AllowedNames...)
	if mode != "none" && len(allowed) > 0 {
		for _, name := range allowed {
			if !seen[name] {
				return aistudio.Tools{}, &UpstreamError{
					Cause:   ErrInvalidInput,
					Code:    "unknown_tool_choice",
					Message: fmt.Sprintf("tool_choice references undeclared function %q.", name),
				}
			}
		}
	}
	if mode == "required" && len(mapped.Functions) == 0 {
		return aistudio.Tools{}, &UpstreamError{
			Cause:   ErrInvalidInput,
			Code:    "tool_choice_without_tools",
			Message: "tool_choice requires at least one declared function tool.",
		}
	}
	mapped.ToolConfig = aistudio.ToolConfig{
		Mode:                 mode,
		AllowedFunctionNames: allowed,
		ParallelCalls:        opts.ParallelToolCalls,
	}
	return mapped, nil
}

func applyResponseFormat(config *aistudio.GenerationConfig, rf *ResponseFormat) (SchemaMode, error) {
	if rf == nil || rf.Type == "" || rf.Type == "text" {
		return SchemaModeNone, nil
	}
	switch rf.Type {
	case "json_object":
		config.ResponseMIMEType = "application/json"
		return SchemaModeJSONObject, nil
	case "json_schema":
		trimmed := bytes.TrimSpace(rf.Schema)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return SchemaModeNone, &UpstreamError{
				Cause:   ErrInvalidInput,
				Code:    "invalid_response_schema",
				Message: "response_format json_schema requires a schema object.",
			}
		}
		described, err := describeResponseSchema(trimmed, rf.Name, rf.Description)
		if err != nil {
			return SchemaModeNone, &UpstreamError{
				Cause:   ErrInvalidInput,
				Code:    "invalid_response_schema",
				Message: "response_format json_schema.schema must be a valid JSON Schema object.",
			}
		}
		config.ResponseMIMEType = "application/json"
		config.ResponseJSONSchema = described
		mode, err := aistudio.CompanionResponseSchemaMode(*config)
		if err != nil {
			return SchemaModeNone, &UpstreamError{
				Cause:   ErrInvalidInput,
				Code:    "invalid_response_schema",
				Message: "response_format json_schema contains an invalid or unsatisfiable schema.",
			}
		}
		if mode == "guided" {
			return SchemaModeGuided, nil
		}
		return SchemaModeNative, nil
	default:
		return SchemaModeNone, &UpstreamError{
			Cause:   ErrInvalidInput,
			Code:    "unsupported_response_format",
			Message: fmt.Sprintf("Unsupported response_format type %q.", rf.Type),
		}
	}
}

func describeResponseSchema(schema json.RawMessage, name, description string) (json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(schema, &object); err != nil || object == nil {
		return nil, fmt.Errorf("schema must be a JSON object")
	}
	prefix := strings.TrimSpace(description)
	if name = strings.TrimSpace(name); name != "" && prefix == "" {
		// Preserve schema name as gentle context only if no explicit description was provided.
		prefix = "Schema: " + name
	}
	if prefix == "" {
		return schema, nil
	}
	var own string
	if raw, ok := object["description"]; ok && json.Unmarshal(raw, &own) == nil && own != "" {
		prefix += "\n\n" + own
	}
	object["description"], _ = json.Marshal(prefix)
	return json.Marshal(object)
}

func addSystemReminder(contents []aistudio.Content, pending []aistudio.Part, text string) []aistudio.Part {
	part := aistudio.Part{Text: "<system-reminder>\n" + text + "\n</system-reminder>"}
	if last := len(contents) - 1; last >= 0 && contents[last].Role == aistudio.RoleUser {
		contents[last].Parts = append(contents[last].Parts, part)
		return pending
	}
	return append(pending, part)
}

func appendWithReminders(contents []aistudio.Content, content aistudio.Content, reminders []aistudio.Part) ([]aistudio.Content, []aistudio.Part) {
	if content.Role == aistudio.RoleUser && len(reminders) > 0 {
		results := 0
		for index, part := range content.Parts {
			if part.FunctionResult != nil {
				results = index + 1
			}
		}
		content.Parts = slices.Concat(content.Parts[:results], reminders, content.Parts[results:])
		reminders = nil
	}
	return append(contents, content), reminders
}
