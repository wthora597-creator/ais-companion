//go:build mag

package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Mag1cFall/AIStudio2API/internal/aistudio"
)

type captureTransport struct {
	mu      sync.Mutex
	bodies  [][]byte
	inputs  []aistudio.GenerateRequest
	respond func(callIndex int, input aistudio.GenerateRequest, body []byte) (*aistudio.RPCResponse, error)
}

func (c *captureTransport) Do(context.Context, aistudio.RPCRequest) (*aistudio.RPCResponse, error) {
	return nil, errors.New("unexpected Do")
}

func (c *captureTransport) DoProtected(_ context.Context, input aistudio.GenerateRequest, wire aistudio.RPCRequest) (*aistudio.RPCResponse, error) {
	c.mu.Lock()
	idx := len(c.bodies)
	c.bodies = append(c.bodies, append([]byte(nil), wire.Body...))
	c.inputs = append(c.inputs, input)
	c.mu.Unlock()
	return c.respond(idx, input, wire.Body)
}

func wireOK(body string) *aistudio.RPCResponse {
	return &aistudio.RPCResponse{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{aistudio.JSONProtobufContentType}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func makeWirePartText(text string, thought bool, sig string) []any {
	part := make([]any, 15)
	part[1] = text
	if thought {
		part[12] = true
	}
	if sig != "" {
		part[14] = sig
	}
	return part
}

func makeWireStruct(fields map[string]any) []any {
	entries := make([]any, 0, len(fields))
	for k, v := range fields {
		entries = append(entries, []any{k, makeWireVal(v)})
	}
	return []any{entries}
}

func makeWireVal(v any) []any {
	switch tv := v.(type) {
	case nil:
		return []any{0}
	case float64:
		return []any{nil, tv}
	case int:
		return []any{nil, float64(tv)}
	case string:
		return []any{nil, nil, tv}
	case bool:
		return []any{nil, nil, nil, tv}
	case map[string]any:
		return []any{nil, nil, nil, nil, makeWireStruct(tv)}
	case []any:
		items := make([]any, 0, len(tv))
		for _, it := range tv {
			items = append(items, makeWireVal(it))
		}
		return []any{nil, nil, nil, nil, nil, []any{items}}
	default:
		panic("unsupported test value")
	}
}

func makeWirePartCall(name string, args map[string]any, id, sig string) []any {
	call := []any{name, makeWireStruct(args)}
	if id != "" {
		call = append(call, id)
	}
	part := make([]any, 15)
	part[10] = call
	if sig != "" {
		part[14] = sig
	}
	return part
}

func makeWireStream(frames ...[]any) string {
	raw, _ := json.Marshal([]any{frames, []any{0}})
	return string(raw)
}

func makeFrame(parts []any, finishCode any, usage []any, turnToken string) []any {
	var candContent any
	if len(parts) > 0 {
		candContent = []any{parts, "model"}
	}
	candidate := []any{candContent, finishCode}
	frame := make([]any, 8)
	frame[0] = []any{candidate}
	if usage != nil {
		frame[2] = usage
	}
	if turnToken != "" {
		frame[7] = turnToken
	}
	return frame
}

func newTestMagClient(t *testing.T, modelID string, tr *captureTransport) *aistudio.Client {
	t.Helper()
	client := aistudio.NewClient(aistudio.ClientOptions{Transport: tr, Protected: tr})
	client.CompanionSetOfflineModel("test-acct", modelID)
	return client
}

func TestMagToolCallMultiTurnSignatureAndUsage(t *testing.T) {
	const modelID = "gemini-test-tools"
	tr := &captureTransport{}
	tr.respond = func(idx int, _ aistudio.GenerateRequest, _ []byte) (*aistudio.RPCResponse, error) {
		switch idx {
		case 0:
			// Turn 1: reasoning + 2 parallel function calls (one with empty ID, one with ID) + usage + turnToken
			f1 := makeFrame([]any{makeWirePartText("思考中：需要同时查询两个角色状态", true, "")}, nil, nil, "v1_turn_token_1")
			f2 := makeFrame([]any{
				makeWirePartCall("update_story_state", map[string]any{
					"scene":   "夜晚酒馆",
					"summary": "主角推开木门，说：\"你好！\"\n准备点单。",
					"tags":    []any{"tavern", "dialogue"},
				}, "", "sig-alpha-001"),
				makeWirePartCall("roll_dice", map[string]any{
					"sides": 20,
					"count": 2,
				}, "upstream_call_2", "sig-beta-002"),
			}, 1, []any{120, 45, 195, 30, nil, nil, nil, 10, nil, 20}, "v1_turn_token_1")
			return wireOK(makeWireStream(f1, f2)), nil
		case 1:
			// Turn 2: final text after receiving both tool results
			f1 := makeFrame([]any{makeWirePartText("已更新场景并掷骰完成。", false, "")}, 1, []any{240, 15, 255, 100}, "v1_turn_token_2")
			return wireOK(makeWireStream(f1)), nil
		default:
			return nil, errors.New("unexpected third call")
		}
	}

	client := newTestMagClient(t, modelID, tr)
	sigs := NewThoughtSignatureStore()

	tools := []ToolDef{
		{
			Type: "function",
			Function: &FunctionDef{
				Name:        "update_story_state",
				Description: "更新当前酒馆剧情状态与长文本摘要",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"scene":{"type":"string"},
						"summary":{"type":"string"},
						"tags":{"type":"array","items":{"type":"string"}}
					},
					"required":["scene","summary"]
				}`),
			},
		},
		{
			Type: "function",
			Function: &FunctionDef{
				Name:        "roll_dice",
				Description: "掷骰子",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"sides":{"type":"integer","minimum":2},
						"count":{"type":"integer","minimum":1}
					},
					"required":["sides"]
				}`),
			},
		},
	}

	var gotReasoning strings.Builder
	var gotCalls []ToolCall
	res1, err := generateMag(context.Background(), client, "test-acct", modelID, []Message{
		{Role: "system", Content: "你是一个严格遵循工具协议的酒馆主持人。"},
		{Role: "user", Content: "推进剧情并掷骰子。"},
	}, GenerateOptions{
		Tools:      tools,
		ToolChoice: ToolChoice{Mode: "auto"},
	}, true, sigs, func(chunk StreamChunk) error {
		gotReasoning.WriteString(chunk.Reasoning)
		if chunk.ToolCall != nil {
			gotCalls = append(gotCalls, *chunk.ToolCall)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("turn 1 failed: %v", err)
	}
	if res1.FinishReason != "tool_calls" || res1.ToolCallCount != 2 || len(gotCalls) != 2 {
		t.Fatalf("unexpected turn 1 result: %#v calls=%#v", res1, gotCalls)
	}
	if gotReasoning.String() != "思考中：需要同时查询两个角色状态" {
		t.Fatalf("unexpected reasoning: %q", gotReasoning.String())
	}
	if gotCalls[0].ID == "" || !strings.HasPrefix(gotCalls[0].ID, "call_") {
		t.Fatalf("expected generated non-empty call ID when upstream omitted it, got %q", gotCalls[0].ID)
	}
	if gotCalls[1].ID != "upstream_call_2" {
		t.Fatalf("expected preserved upstream ID, got %q", gotCalls[1].ID)
	}
	if gotCalls[0].ThoughtSignature != "sig-alpha-001" || gotCalls[1].ThoughtSignature != "sig-beta-002" {
		t.Fatalf("thought signatures lost: %#v", gotCalls)
	}
	if res1.Usage == nil || res1.Usage.Source != UsageSourceUpstream {
		t.Fatalf("expected authoritative upstream usage, got %#v", res1.Usage)
	}
	// prompt_tokens = input(120) + tool(10) - systemRole(1) = 129, completion = 45 + 20 = 65, total = 195 - 1 = 194, cached = 30, reasoning = 20
	if res1.Usage.ReasoningTokens != 20 || res1.Usage.CachedTokens != 30 || res1.Usage.CompletionTokens != 65 {
		t.Fatalf("unexpected usage breakdown: %#v", res1.Usage)
	}

	// Turn 2: client echoes back assistant tool_calls WITHOUT thought_signature, plus TWO separate role=tool messages,
	// plus a mid-conversation developer note (must not split assistant->tool!).
	turn2Msgs := []Message{
		{Role: "system", Content: "你是一个严格遵循工具协议的酒馆主持人。"},
		{Role: "user", Content: "推进剧情并掷骰子。"},
		{
			Role: "assistant",
			ToolCalls: []ToolCall{
				{ID: gotCalls[0].ID, Type: "function", Name: gotCalls[0].Name, Arguments: gotCalls[0].Arguments},
				{ID: gotCalls[1].ID, Type: "function", Name: gotCalls[1].Name, Arguments: gotCalls[1].Arguments},
			},
		},
		{Role: "tool", ToolCallID: gotCalls[0].ID, Content: `{"ok":true,"scene":"夜晚酒馆"}`},
		{Role: "tool", ToolCallID: gotCalls[1].ID, Content: "掷出 18 与 12"},
		{Role: "developer", Content: "作者注释：保持紧张氛围。"},
	}

	var turn2Text strings.Builder
	res2, err := generateMag(context.Background(), client, "test-acct", modelID, turn2Msgs, GenerateOptions{
		Tools:      tools,
		ToolChoice: ToolChoice{Mode: "auto"},
	}, true, sigs, func(chunk StreamChunk) error {
		turn2Text.WriteString(chunk.Text)
		return nil
	})
	if err != nil {
		t.Fatalf("turn 2 failed: %v", err)
	}
	if res2.FinishReason != "stop" || turn2Text.String() != "已更新场景并掷骰完成。" {
		t.Fatalf("unexpected turn 2 result: %#v text=%q", res2, turn2Text.String())
	}

	// Inspect the actual wire JSON sent to Google AI Studio on Turn 2:
	// 1. Both thought signatures must be restored.
	// 2. Both functionResponses must be merged into one user turn immediately after the model turn.
	// 3. The developer reminder follows both tool results without introducing a second user-role wire turn.
	wire2 := string(tr.bodies[1])
	if !strings.Contains(wire2, "sig-alpha-001") || !strings.Contains(wire2, "sig-beta-002") {
		t.Fatalf("thought signatures were not restored on wire: %s", wire2)
	}
	if !strings.Contains(wire2, "v1_turn_token_1") {
		t.Fatalf("turnToken was not restored by modelTurnHistory on wire: %s", wire2)
	}
	if len(tr.inputs[1].Contents) < 3 {
		t.Fatalf("unexpected content turn count: %#v", tr.inputs[1].Contents)
	}
	if tr.inputs[1].Contents[1].Role != aistudio.RoleAssistant || tr.inputs[1].Contents[2].Role != aistudio.RoleTool {
		t.Fatalf("assistant->tool adjacency violated: %#v", tr.inputs[1].Contents)
	}
	toolParts := tr.inputs[1].Contents[2].Parts
	if len(tr.inputs[1].Contents) != 3 || len(toolParts) != 3 {
		t.Fatalf("expected one tool turn with two results followed by a reminder: %#v", tr.inputs[1].Contents)
	}
	for i, call := range gotCalls {
		result := toolParts[i].FunctionResult
		if result == nil || result.ID != call.ID {
			t.Fatalf("tool result %d is out of order or missing: %#v", i, toolParts[i])
		}
	}
	if got := toolParts[2].Text; got != "<system-reminder>\n作者注释：保持紧张氛围。\n</system-reminder>" {
		t.Fatalf("developer reminder did not follow the tool results: %q", got)
	}
}

func TestMagStructuredOutputSchemaModesAndRefs(t *testing.T) {
	const modelID = "gemini-test-schema"
	tr := &captureTransport{}
	tr.respond = func(_ int, _ aistudio.GenerateRequest, _ []byte) (*aistudio.RPCResponse, error) {
		f := makeFrame([]any{makeWirePartText(`{"character":{"name":"艾琳","hp":100}}`, false, "")}, 1, []any{50, 12, 62}, "")
		return wireOK(makeWireStream(f)), nil
	}
	client := newTestMagClient(t, modelID, tr)

	// Case 1: JSON Schema with $defs/$ref -> resolved and encoded natively on Playground!
	strict := true
	nativeSchema := json.RawMessage(`{
		"type":"object",
		"$defs":{
			"Hero":{
				"type":"object",
				"properties":{"name":{"type":"string"},"hp":{"type":"integer"}},
				"required":["name","hp"]
			}
		},
		"properties":{"character":{"$ref":"#/$defs/Hero"}},
		"required":["character"]
	}`)
	res, err := generateMag(context.Background(), client, "test-acct", modelID, []Message{
		{Role: "user", Content: "生成角色卡"},
	}, GenerateOptions{
		ResponseFormat: &ResponseFormat{
			Type:   "json_schema",
			Name:   "hero_card",
			Schema: nativeSchema,
			Strict: &strict,
		},
	}, true, nil, func(StreamChunk) error { return nil })
	if err != nil {
		t.Fatalf("native $ref json_schema failed: %v", err)
	}
	if res.SchemaMode != SchemaModeNative {
		t.Fatalf("expected native schema mode after $defs/$ref inlining, got %q", res.SchemaMode)
	}
	if !strings.Contains(string(tr.bodies[0]), `"application/json"`) {
		t.Fatalf("expected application/json in wire request: %s", tr.bodies[0])
	}

	// Case 2: JSON Schema with Playground-unsupported keyword (prefixItems) -> accurately classified as guided!
	guidedSchema := json.RawMessage(`{
		"type":"object",
		"properties":{
			"coords":{"type":"array","prefixItems":[{"type":"number"},{"type":"number"}]}
		},
		"required":["coords"]
	}`)
	res2, err := generateMag(context.Background(), client, "test-acct", modelID, []Message{
		{Role: "user", Content: "生成坐标"},
	}, GenerateOptions{
		ResponseFormat: &ResponseFormat{
			Type:   "json_schema",
			Name:   "coords",
			Schema: guidedSchema,
		},
	}, true, nil, func(StreamChunk) error { return nil })
	if err != nil {
		t.Fatalf("guided json_schema failed: %v", err)
	}
	if res2.SchemaMode != SchemaModeGuided {
		t.Fatalf("expected guided schema mode for prefixItems, got %q", res2.SchemaMode)
	}
}

func TestMagFinishReasonsAndAbnormalErrors(t *testing.T) {
	const modelID = "gemini-test-finish"

	t.Run("max_tokens maps to length", func(t *testing.T) {
		tr := &captureTransport{respond: func(int, aistudio.GenerateRequest, []byte) (*aistudio.RPCResponse, error) {
			return wireOK(makeWireStream(makeFrame([]any{makeWirePartText("截断文本", false, "")}, 2, []any{10, 5, 15}, ""))), nil
		}}
		res, err := generateMag(context.Background(), newTestMagClient(t, modelID, tr), "test-acct", modelID,
			[]Message{{Role: "user", Content: "长文"}}, GenerateOptions{}, true, nil, func(StreamChunk) error { return nil })
		if err != nil || res.FinishReason != "length" {
			t.Fatalf("expected finish_reason=length, got res=%#v err=%v", res, err)
		}
	})

	t.Run("stream interrupted without finish frame never fakes stop", func(t *testing.T) {
		tr := &captureTransport{respond: func(int, aistudio.GenerateRequest, []byte) (*aistudio.RPCResponse, error) {
			// Frame with text but NO finish code at all
			return wireOK(makeWireStream(makeFrame([]any{makeWirePartText("半截内容", false, "")}, nil, nil, ""))), nil
		}}
		_, err := generateMag(context.Background(), newTestMagClient(t, modelID, tr), "test-acct", modelID,
			[]Message{{Role: "user", Content: "测试中断"}}, GenerateOptions{}, true, nil, func(StreamChunk) error { return nil })
		if !errors.Is(err, ErrStreamInterrupted) {
			t.Fatalf("expected ErrStreamInterrupted, got %v", err)
		}
	})

	t.Run("mid-stream safety block maps to content_filter", func(t *testing.T) {
		tr := &captureTransport{respond: func(int, aistudio.GenerateRequest, []byte) (*aistudio.RPCResponse, error) {
			f1 := makeFrame([]any{makeWirePartText("部分正文", false, "")}, nil, nil, "")
			f2 := makeFrame(nil, 3, []any{10, 4, 14}, "")
			return wireOK(makeWireStream(f1, f2)), nil
		}}
		res, err := generateMag(context.Background(), newTestMagClient(t, modelID, tr), "test-acct", modelID,
			[]Message{{Role: "user", Content: "测试安全"}}, GenerateOptions{}, true, nil, func(StreamChunk) error { return nil })
		if err != nil || res.FinishReason != "content_filter" {
			t.Fatalf("expected content_filter after partial output, got res=%#v err=%v", res, err)
		}
	})

	t.Run("zero-output safety block returns ErrContentBlocked", func(t *testing.T) {
		tr := &captureTransport{respond: func(int, aistudio.GenerateRequest, []byte) (*aistudio.RPCResponse, error) {
			return wireOK(makeWireStream(makeFrame(nil, 3, []any{10, 0, 10}, ""))), nil
		}}
		_, err := generateMag(context.Background(), newTestMagClient(t, modelID, tr), "test-acct", modelID,
			[]Message{{Role: "user", Content: "测试拦截"}}, GenerateOptions{}, true, nil, func(StreamChunk) error { return nil })
		if !errors.Is(err, ErrContentBlocked) {
			t.Fatalf("expected ErrContentBlocked, got %v", err)
		}
	})

	t.Run("malformed_function_call returns ErrAbnormalFinish", func(t *testing.T) {
		tr := &captureTransport{respond: func(int, aistudio.GenerateRequest, []byte) (*aistudio.RPCResponse, error) {
			return wireOK(makeWireStream(makeFrame(nil, 10, []any{10, 0, 10}, ""))), nil
		}}
		_, err := generateMag(context.Background(), newTestMagClient(t, modelID, tr), "test-acct", modelID,
			[]Message{{Role: "user", Content: "测试工具异常"}}, GenerateOptions{}, true, nil, func(StreamChunk) error { return nil })
		if !errors.Is(err, ErrAbnormalFinish) {
			t.Fatalf("expected ErrAbnormalFinish, got %v", err)
		}
	})

	t.Run("tool_choice none strips tools from wire", func(t *testing.T) {
		tr := &captureTransport{respond: func(int, aistudio.GenerateRequest, []byte) (*aistudio.RPCResponse, error) {
			return wireOK(makeWireStream(makeFrame([]any{makeWirePartText("纯文本回答", false, "")}, 1, []any{10, 5, 15}, ""))), nil
		}}
		res, err := generateMag(context.Background(), newTestMagClient(t, modelID, tr), "test-acct", modelID,
			[]Message{{Role: "user", Content: "不要调用工具"}},
			GenerateOptions{
				Tools:      []ToolDef{{Type: "function", Function: &FunctionDef{Name: "get_time"}}},
				ToolChoice: ToolChoice{Mode: "none"},
			}, true, nil, func(StreamChunk) error { return nil })
		if err != nil || res.FinishReason != "stop" {
			t.Fatalf("tool_choice=none failed: %#v %v", res, err)
		}
		if strings.Contains(string(tr.bodies[0]), `"get_time"`) {
			t.Fatalf("tool_choice=none leaked function declaration onto wire: %s", tr.bodies[0])
		}
	})
}

func TestMagContentPolicyAndNestedSchema(t *testing.T) {
	err := mapUpstreamError(&aistudio.PromptFeedbackError{Reason: "safety"})
	if !errors.Is(err, ErrContentBlocked) {
		t.Fatalf("provider safety result was not mapped to a content block: %v", err)
	}
	for _, property := range []string{
		`{"anyOf":[{"type":["string","null"]},{"type":"integer"}]}`,
		`{"anyOf":[{"type":["string","null"],"minLength":1},{"type":["string","null"],"maxLength":5}]}`,
		`{"oneOf":[{"type":["string","null"],"minLength":1},{"type":["string","null"],"maxLength":5}]}`,
		`{"allOf":[{"type":["string","null"],"minLength":1}]}`,
	} {
		cfg := aistudio.GenerationConfig{}
		_, err := applyResponseFormat(&cfg, &ResponseFormat{
			Type:   "json_schema",
			Name:   "nested",
			Schema: json.RawMessage(`{"type":"object","properties":{"value":` + property + `}}`),
		})
		if err != nil {
			t.Errorf("valid nested property %s was rejected: %v", property, err)
		}
	}
}

type magBrokenStream struct{}

func (magBrokenStream) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestMagUsesOneRetryBudgetAndKeepsReasoningSingle(t *testing.T) {
	const model = "gemini-2.5-pro"
	thought, _ := json.Marshal(makeFrame([]any{makeWirePartText("thinking", true, "")}, nil, nil, ""))
	for _, tc := range []struct {
		name, prefix        string
		attempts, reasoning int
	}{
		{"before output", "[[", 3, 0},
		{"after reasoning", "[[" + string(thought) + ",", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &captureTransport{respond: func(int, aistudio.GenerateRequest, []byte) (*aistudio.RPCResponse, error) {
				res := wireOK("")
				res.Body = io.NopCloser(io.MultiReader(strings.NewReader(tc.prefix), magBrokenStream{}))
				return res, nil
			}}
			client := newTestMagClient(t, model, tr)
			count := 0
			policy := DefaultRetryPolicy()
			policy.Backoffs = nil
			ctx := context.Background()
			_, telemetry, err := ExecuteWithBoundedRetry(ctx, policy, nil, func(chunk StreamChunk) error {
				if chunk.Reasoning != "" {
					count++
				}
				return nil
			}, func(emit func(StreamChunk) error) (GenerateResult, error) {
				return generateMag(ctx, client, "test-acct", model, []Message{{Role: "user", Content: "hello"}}, GenerateOptions{}, true, nil, emit)
			})
			if !errors.Is(err, ErrStreamInterrupted) || telemetry.Attempts != tc.attempts || len(tr.inputs) != tc.attempts || count != tc.reasoning {
				t.Fatalf("err=%v upstream=%d reasoning=%d telemetry=%+v", err, len(tr.inputs), count, telemetry)
			}
		})
	}
}
