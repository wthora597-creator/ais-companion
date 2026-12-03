package localapi

import (
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

// toolArgChunkBytes caps each SSE delta.tool_calls[].function.arguments slice
// while strictly preserving UTF-8 rune boundaries.
const toolArgChunkBytes = 2048

// splitUTF8Chunks divides s into chunks of at most maxBytes bytes without ever
// splitting a multi-byte UTF-8 rune.
func splitUTF8Chunks(s string, maxBytes int) []string {
	if s == "" {
		return nil
	}
	if maxBytes <= 0 || len(s) <= maxBytes {
		return []string{s}
	}
	chunks := make([]string, 0, (len(s)/maxBytes)+1)
	for len(s) > 0 {
		if len(s) <= maxBytes {
			chunks = append(chunks, s)
			break
		}
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		if cut == 0 {
			_, size := utf8.DecodeRuneInString(s)
			cut = size
		}
		chunks = append(chunks, s[:cut])
		s = s[cut:]
	}
	return chunks
}

func openAIUsageObject(u *core.Usage) map[string]any {
	if u == nil || u.Source == "" || u.Source == core.UsageSourceUnavailable {
		return nil
	}
	return map[string]any{
		"prompt_tokens":     u.PromptTokens,
		"completion_tokens": u.CompletionTokens,
		"total_tokens":      u.TotalTokens,
		"prompt_tokens_details": map[string]any{
			"cached_tokens": u.CachedTokens,
		},
		"completion_tokens_details": map[string]any{
			"reasoning_tokens": u.ReasoningTokens,
		},
	}
}

func openAIToolCallObject(call core.ToolCall) map[string]any {
	args := call.Arguments
	if args == "" {
		args = "{}"
	}
	item := map[string]any{
		"id":   call.ID,
		"type": "function",
		"function": map[string]any{
			"name":      call.Name,
			"arguments": args,
		},
	}
	if call.ThoughtSignature != "" {
		item["extra_content"] = map[string]any{
			"google": map[string]string{
				"thought_signature": call.ThoughtSignature,
			},
		}
	}
	return item
}

func buildNonStreamResponse(
	id string,
	created int64,
	model string,
	text string,
	reasoning string,
	toolCalls []core.ToolCall,
	legacyFunctions bool,
	res core.GenerateResult,
) map[string]any {
	var content any = text
	if text == "" && len(toolCalls) > 0 {
		content = nil
	}
	msg := map[string]any{
		"role":    "assistant",
		"content": content,
	}
	if reasoning != "" {
		msg["reasoning_content"] = reasoning
	}
	if len(toolCalls) > 0 {
		if legacyFunctions {
			args := toolCalls[0].Arguments
			if args == "" {
				args = "{}"
			}
			msg["function_call"] = map[string]any{
				"name":      toolCalls[0].Name,
				"arguments": args,
			}
		} else {
			items := make([]map[string]any, 0, len(toolCalls))
			for _, tc := range toolCalls {
				items = append(items, openAIToolCallObject(tc))
			}
			msg["tool_calls"] = items
		}
	}

	choice := map[string]any{
		"index":         0,
		"message":       msg,
		"finish_reason": res.FinishReason,
	}
	if res.ProviderFinishReason != "" {
		choice["provider_finish_reason"] = res.ProviderFinishReason
	}

	resp := map[string]any{
		"id":      id,
		"object":  "chat.completion",
		"created": created,
		"model":   model,
		"choices": []any{choice},
	}
	if usage := openAIUsageObject(res.Usage); usage != nil {
		resp["usage"] = usage
	}
	return resp
}

type sseStreamWriter struct {
	w               http.ResponseWriter
	id              string
	created         int64
	model           string
	includeUsage    bool
	legacyFunctions bool
	started         bool
	toolIndex       int
	legacySent      bool
}

func newSSEStreamWriter(w http.ResponseWriter, id, model string, includeUsage, legacyFunctions bool) *sseStreamWriter {
	return &sseStreamWriter{
		w:               w,
		id:              id,
		created:         time.Now().Unix(),
		model:           model,
		includeUsage:    includeUsage,
		legacyFunctions: legacyFunctions,
	}
}

func (sw *sseStreamWriter) ensureHeaders() {
	if !sw.started {
		sw.started = true
		sw.w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		sw.w.Header().Set("X-Accel-Buffering", "no")
	}
}

func (sw *sseStreamWriter) sendDelta(delta map[string]any, finish any, providerReason string) error {
	first := !sw.started
	sw.ensureHeaders()
	if first && finish == nil {
		delta["role"] = "assistant"
	}
	choice := map[string]any{
		"index":         0,
		"delta":         delta,
		"finish_reason": finish,
	}
	if providerReason != "" {
		choice["provider_finish_reason"] = providerReason
	}
	payload := map[string]any{
		"id":      sw.id,
		"object":  "chat.completion.chunk",
		"created": sw.created,
		"model":   sw.model,
		"choices": []any{choice},
	}
	if sw.includeUsage {
		payload["usage"] = nil
	}
	return sendEvent(sw.w, payload)
}

func (sw *sseStreamWriter) emitChunk(chunk core.StreamChunk) error {
	if chunk.Reasoning != "" {
		if err := sw.sendDelta(map[string]any{"reasoning_content": chunk.Reasoning}, nil, ""); err != nil {
			return err
		}
	}
	if chunk.Text != "" {
		if err := sw.sendDelta(map[string]any{"content": chunk.Text}, nil, ""); err != nil {
			return err
		}
	}
	if chunk.ToolCall != nil {
		return sw.emitToolCall(*chunk.ToolCall)
	}
	return nil
}

func (sw *sseStreamWriter) emitToolCall(call core.ToolCall) error {
	args := call.Arguments
	if args == "" {
		args = "{}"
	}
	argParts := splitUTF8Chunks(args, toolArgChunkBytes)

	if sw.legacyFunctions {
		if sw.legacySent {
			return nil
		}
		sw.legacySent = true
		if err := sw.sendDelta(map[string]any{
			"function_call": map[string]any{
				"name":      call.Name,
				"arguments": "",
			},
		}, nil, ""); err != nil {
			return err
		}
		for _, part := range argParts {
			if err := sw.sendDelta(map[string]any{
				"function_call": map[string]any{
					"arguments": part,
				},
			}, nil, ""); err != nil {
				return err
			}
		}
		return nil
	}

	idx := sw.toolIndex
	sw.toolIndex++

	header := map[string]any{
		"index": idx,
		"id":    call.ID,
		"type":  "function",
		"function": map[string]any{
			"name":      call.Name,
			"arguments": "",
		},
	}
	if call.ThoughtSignature != "" {
		header["extra_content"] = map[string]any{
			"google": map[string]string{
				"thought_signature": call.ThoughtSignature,
			},
		}
	}
	if err := sw.sendDelta(map[string]any{"tool_calls": []any{header}}, nil, ""); err != nil {
		return err
	}
	for _, part := range argParts {
		argDelta := map[string]any{
			"index": idx,
			"function": map[string]any{
				"arguments": part,
			},
		}
		if err := sw.sendDelta(map[string]any{"tool_calls": []any{argDelta}}, nil, ""); err != nil {
			return err
		}
	}
	return nil
}

func (sw *sseStreamWriter) finish(res core.GenerateResult) error {
	if err := sw.sendDelta(map[string]any{}, res.FinishReason, res.ProviderFinishReason); err != nil {
		return err
	}
	if sw.includeUsage {
		if usage := openAIUsageObject(res.Usage); usage != nil {
			usageChunk := map[string]any{
				"id":      sw.id,
				"object":  "chat.completion.chunk",
				"created": sw.created,
				"model":   sw.model,
				"choices": []any{},
				"usage":   usage,
			}
			if err := sendEvent(sw.w, usageChunk); err != nil {
				return err
			}
		}
	}
	return flushFrame(sw.w, []byte("[DONE]"))
}
