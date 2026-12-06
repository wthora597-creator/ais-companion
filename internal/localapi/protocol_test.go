package localapi

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

type protocolStubRuntime struct {
	mu           sync.Mutex
	models       []core.ModelInfo
	lastModel    string
	lastMessages []core.Message
	lastOpts     core.GenerateOptions
	handler      func(ctx context.Context, model string, messages []core.Message, opts core.GenerateOptions, emit func(core.StreamChunk) error) (core.GenerateResult, error)
}

func (r *protocolStubRuntime) Online() bool      { return true }
func (r *protocolStubRuntime) DeviceBound() bool { return false }
func (r *protocolStubRuntime) Models() []core.ModelInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]core.ModelInfo(nil), r.models...)
}
func (r *protocolStubRuntime) Refresh(context.Context) (core.AccountState, error) {
	return core.AccountOnlineReady, nil
}
func (r *protocolStubRuntime) Close() {}
func (r *protocolStubRuntime) Generate(
	ctx context.Context,
	model string,
	messages []core.Message,
	opts core.GenerateOptions,
	emit func(core.StreamChunk) error,
) (core.GenerateResult, error) {
	r.mu.Lock()
	r.lastModel = model
	r.lastMessages = append([]core.Message(nil), messages...)
	r.lastOpts = opts
	h := r.handler
	r.mu.Unlock()
	return h(ctx, model, messages, opts, emit)
}

func startWithProtocolStub(t *testing.T, rt *protocolStubRuntime) (*Service, string) {
	t.Helper()
	key := pairingKey(t)
	s, err := Start("127.0.0.1:0", key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	s.replaceAccount(core.AccountOnlineReady, rt)
	return s, key
}

type parsedSSE struct {
	chunks []map[string]any
	done   bool
	raw    string
}

func parseSSEResponse(t *testing.T, body string) parsedSSE {
	t.Helper()
	out := parsedSSE{raw: body}
	scanner := bufio.NewScanner(strings.NewReader(body))
	scanner.Buffer(make([]byte, 4096), 4<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			out.done = true
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(payload), &obj); err != nil {
			t.Fatalf("invalid SSE JSON frame %q: %v", payload, err)
		}
		out.chunks = append(out.chunks, obj)
	}
	return out
}

func TestUTF8SplitNeverBreaksRunes(t *testing.T) {
	longChinese := strings.Repeat(`{"章节":"第一幕：风雪夜归人🙂","对话":"她说：\"别回头！\"\n"}`, 120)
	parts := splitUTF8Chunks(longChinese, 1024)
	if len(parts) < 5 {
		t.Fatalf("expected multiple chunks, got %d", len(parts))
	}
	for i, p := range parts {
		if !utf8.ValidString(p) {
			t.Fatalf("chunk %d is invalid UTF-8", i)
		}
		if len(p) > 1024 {
			t.Fatalf("chunk %d exceeded max size: %d", i, len(p))
		}
	}
	if strings.Join(parts, "") != longChinese {
		t.Fatal("reassembled UTF-8 string does not match original")
	}
}

func TestToolCallsStreamingNonStreamingAndLongChineseArgs(t *testing.T) {
	// Realistic SillyTavern preset tool payload: long narrative text, Chinese, emoji, escaped quotes, nested JSON (> 5 KiB).
	longNarrative := strings.Repeat("夜雨敲打酒馆木窗，壁炉火星轻跳。她说：\"这一章必须完整输出！\"\n", 80)
	bigArgsObj := map[string]any{
		"chapter_title": "第十二章·暗流涌动",
		"narrative":     longNarrative,
		"state": map[string]any{
			"mood":      "tense",
			"location":  "黑鸦酒馆二楼",
			"inventory": []string{"旧怀表", "银钥匙", "手写便条"},
		},
	}
	bigArgsBytes, _ := json.Marshal(bigArgsObj)
	bigArgs := string(bigArgsBytes)
	if len(bigArgs) <= toolArgChunkBytes*2 {
		t.Fatalf("test fixture too short to exercise multi-chunk SSE splitting: %d", len(bigArgs))
	}

	rt := &protocolStubRuntime{
		models: []core.ModelInfo{{ID: "gemini-3.8-flash", OwnedBy: "google", SupportsTools: true}},
		handler: func(_ context.Context, _ string, _ []core.Message, opts core.GenerateOptions, emit func(core.StreamChunk) error) (core.GenerateResult, error) {
			_ = emit(core.StreamChunk{Reasoning: "规划章节结构与角色状态"})
			_ = emit(core.StreamChunk{Text: "前置旁白："})
			_ = emit(core.StreamChunk{ToolCall: &core.ToolCall{
				ID:               "call_story_0",
				Type:             "function",
				Name:             "render_tavern_turn",
				Arguments:        bigArgs,
				ThoughtSignature: "sig_tavern_0",
			}})
			_ = emit(core.StreamChunk{ToolCall: &core.ToolCall{
				ID:               "call_state_1",
				Type:             "function",
				Name:             "update_memory",
				Arguments:        `{"affection":78,"flags":["met_stranger"]}`,
				ThoughtSignature: "sig_tavern_1",
			}})
			return core.GenerateResult{
				FinishReason:  "tool_calls",
				ToolCallCount: 2,
				Usage: &core.Usage{
					PromptTokens:     512,
					CompletionTokens: 1840,
					TotalTokens:      2352,
					ReasoningTokens:  240,
					CachedTokens:     128,
					Source:           core.UsageSourceUpstream,
				},
			}, nil
		},
	}

	s, key := startWithProtocolStub(t, rt)
	reqBody := `{
		"model":"gemini-3.8-flash",
		"stream":true,
		"stream_options":{"include_usage":true},
		"parallel_tool_calls":true,
		"tool_choice":"required",
		"tools":[
			{"type":"function","function":{"name":"render_tavern_turn","description":"输出酒馆长文本回合","parameters":{"type":"object","properties":{"chapter_title":{"type":"string"},"narrative":{"type":"string"},"state":{"type":"object"}},"required":["chapter_title","narrative"]}}},
			{"type":"function","function":{"name":"update_memory","description":"更新记忆变量","parameters":{"type":"object","properties":{"affection":{"type":"integer"},"flags":{"type":"array","items":{"type":"string"}}}}}}
		],
		"messages":[{"role":"user","content":"继续下一章"}]
	}`

	// 1. Streaming verification
	res := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "", reqBody)
	rawBytes, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", res.StatusCode, rawBytes)
	}
	sse := parseSSEResponse(t, string(rawBytes))
	if !sse.done {
		t.Fatal("missing [DONE] terminator")
	}

	type accCall struct {
		id, typ, name, sig string
		args               strings.Builder
		chunks             int
	}
	calls := map[int]*accCall{}
	var reasoning, content strings.Builder
	var finishReason string
	var usageMap map[string]any
	sawRole := false

	for _, frame := range sse.chunks {
		choices, _ := frame["choices"].([]any)
		if len(choices) == 0 {
			if u, ok := frame["usage"].(map[string]any); ok {
				usageMap = u
			}
			continue
		}
		choice := choices[0].(map[string]any)
		if fr, ok := choice["finish_reason"].(string); ok && fr != "" {
			finishReason = fr
		}
		delta, _ := choice["delta"].(map[string]any)
		if delta["role"] == "assistant" {
			sawRole = true
		}
		if r, ok := delta["reasoning_content"].(string); ok {
			reasoning.WriteString(r)
		}
		if c, ok := delta["content"].(string); ok {
			content.WriteString(c)
		}
		if tcs, ok := delta["tool_calls"].([]any); ok {
			for _, item := range tcs {
				m := item.(map[string]any)
				idx := int(m["index"].(float64))
				if calls[idx] == nil {
					calls[idx] = &accCall{}
				}
				ac := calls[idx]
				ac.chunks++
				if v, ok := m["id"].(string); ok && v != "" {
					ac.id = v
				}
				if v, ok := m["type"].(string); ok && v != "" {
					ac.typ = v
				}
				if ec, ok := m["extra_content"].(map[string]any); ok {
					if g, ok := ec["google"].(map[string]any); ok {
						if sig, ok := g["thought_signature"].(string); ok {
							ac.sig = sig
						}
					}
				}
				if fn, ok := m["function"].(map[string]any); ok {
					if n, ok := fn["name"].(string); ok && n != "" {
						ac.name = n
					}
					if a, ok := fn["arguments"].(string); ok {
						ac.args.WriteString(a)
					}
				}
			}
		}
	}

	if !sawRole || finishReason != "tool_calls" {
		t.Fatalf("role=%v finish_reason=%q", sawRole, finishReason)
	}
	if reasoning.String() != "规划章节结构与角色状态" || content.String() != "前置旁白：" {
		t.Fatalf("reasoning=%q content=%q", reasoning.String(), content.String())
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 tool calls, got %d", len(calls))
	}
	if calls[0].id != "call_story_0" || calls[0].name != "render_tavern_turn" || calls[0].sig != "sig_tavern_0" {
		t.Fatalf("bad call 0 metadata: %#v", calls[0])
	}
	if calls[0].chunks < 3 {
		t.Fatalf("expected long tool arguments to stream across multiple SSE chunks, got %d", calls[0].chunks)
	}
	if calls[0].args.String() != bigArgs {
		t.Fatalf("reassembled long Chinese JSON args corrupted: len got=%d want=%d", calls[0].args.Len(), len(bigArgs))
	}
	var reparsed map[string]any
	if err := json.Unmarshal([]byte(calls[0].args.String()), &reparsed); err != nil {
		t.Fatalf("reassembled args invalid JSON: %v", err)
	}
	if calls[1].id != "call_state_1" || calls[1].name != "update_memory" || calls[1].args.String() != `{"affection":78,"flags":["met_stranger"]}` {
		t.Fatalf("bad call 1: %#v", calls[1])
	}
	if usageMap == nil || int64(usageMap["prompt_tokens"].(float64)) != 512 || int64(usageMap["completion_tokens"].(float64)) != 1840 {
		t.Fatalf("missing or wrong streaming usage chunk: %#v", usageMap)
	}
	if ctd := usageMap["completion_tokens_details"].(map[string]any); int64(ctd["reasoning_tokens"].(float64)) != 240 {
		t.Fatalf("missing reasoning_tokens: %#v", ctd)
	}
	if ptd := usageMap["prompt_tokens_details"].(map[string]any); int64(ptd["cached_tokens"].(float64)) != 128 {
		t.Fatalf("missing cached_tokens: %#v", ptd)
	}

	// 2. Non-streaming consistency check
	nonStreamBody := strings.Replace(reqBody, `"stream":true`, `"stream":false`, 1)
	res2 := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "", nonStreamBody)
	raw2, _ := io.ReadAll(res2.Body)
	if res2.StatusCode != http.StatusOK {
		t.Fatalf("non-stream expected 200, got %d: %s", res2.StatusCode, raw2)
	}
	var comp map[string]any
	if err := json.Unmarshal(raw2, &comp); err != nil {
		t.Fatal(err)
	}
	choice := comp["choices"].([]any)[0].(map[string]any)
	if choice["finish_reason"] != "tool_calls" {
		t.Fatalf("non-stream finish_reason=%v", choice["finish_reason"])
	}
	msg := choice["message"].(map[string]any)
	if msg["reasoning_content"] != "规划章节结构与角色状态" || msg["content"] != "前置旁白：" {
		t.Fatalf("non-stream content/reasoning mismatch: %#v", msg)
	}
	tcs := msg["tool_calls"].([]any)
	if len(tcs) != 2 || tcs[0].(map[string]any)["function"].(map[string]any)["arguments"] != bigArgs {
		t.Fatalf("non-stream tool_calls mismatch")
	}
	if comp["usage"] == nil {
		t.Fatal("non-stream missing usage")
	}
}

func TestLegacyFunctionsAndFunctionCall(t *testing.T) {
	rt := &protocolStubRuntime{
		models: []core.ModelInfo{{ID: "gemini-3.8-flash", OwnedBy: "google", SupportsTools: true}},
		handler: func(_ context.Context, _ string, _ []core.Message, opts core.GenerateOptions, emit func(core.StreamChunk) error) (core.GenerateResult, error) {
			if !opts.LegacyFunctions || opts.ToolChoice.Mode != "required" || len(opts.ToolChoice.AllowedNames) != 1 || opts.ToolChoice.AllowedNames[0] != "get_lore" {
				t.Errorf("legacy options not mapped properly: %#v", opts)
			}
			if opts.ParallelToolCalls == nil || *opts.ParallelToolCalls {
				t.Errorf("legacy functions must force parallel_tool_calls=false")
			}
			_ = emit(core.StreamChunk{ToolCall: &core.ToolCall{
				ID:        "call_legacy_0",
				Type:      "function",
				Name:      "get_lore",
				Arguments: `{"topic":"王国历法"}`,
			}})
			return core.GenerateResult{FinishReason: "function_call", ToolCallCount: 1}, nil
		},
	}
	s, key := startWithProtocolStub(t, rt)
	req := `{
		"model":"gemini-3.8-flash",
		"stream":false,
		"functions":[{"name":"get_lore","description":"查询世界书","parameters":{"type":"object","properties":{"topic":{"type":"string"}}}}],
		"function_call":{"name":"get_lore"},
		"messages":[{"role":"user","content":"查一下历法"}]
	}`
	res := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "", req)
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("expected 200, got %d: %s", res.StatusCode, body)
	}
	var comp map[string]any
	_ = json.Unmarshal(body, &comp)
	choice := comp["choices"].([]any)[0].(map[string]any)
	msg := choice["message"].(map[string]any)
	if choice["finish_reason"] != "function_call" || msg["content"] != nil || msg["tool_calls"] != nil {
		t.Fatalf("unexpected legacy response: %s", body)
	}
	fc := msg["function_call"].(map[string]any)
	if fc["name"] != "get_lore" || fc["arguments"] != `{"topic":"王国历法"}` {
		t.Fatalf("unexpected legacy function_call: %#v", fc)
	}

	// Streaming legacy function_call
	streamReq := strings.Replace(req, `"stream":false`, `"stream":true`, 1)
	resS := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "", streamReq)
	bodyS, _ := io.ReadAll(resS.Body)
	sse := parseSSEResponse(t, string(bodyS))
	if !sse.done || !strings.Contains(string(bodyS), `"function_call"`) || !strings.Contains(string(bodyS), `"finish_reason":"function_call"`) {
		t.Fatalf("unexpected streaming legacy response: %s", bodyS)
	}
}

func TestStructuredOutputAndRequestValidation(t *testing.T) {
	rt := &protocolStubRuntime{
		models: []core.ModelInfo{{ID: "gemini-3.8-flash", OwnedBy: "google", SupportsTools: true}},
		handler: func(_ context.Context, _ string, _ []core.Message, opts core.GenerateOptions, emit func(core.StreamChunk) error) (core.GenerateResult, error) {
			if opts.ResponseFormat == nil {
				return core.GenerateResult{}, &core.UpstreamError{Cause: core.ErrInvalidInput, Message: "missing rf"}
			}
			_ = emit(core.StreamChunk{Text: `{"ok":true,"score":95}`})
			return core.GenerateResult{
				FinishReason: "stop",
				SchemaMode:   core.SchemaModeNative,
			}, nil
		},
	}
	s, key := startWithProtocolStub(t, rt)

	assertStructured := func(body []byte) {
		t.Helper()
		var comp map[string]any
		if err := json.Unmarshal(body, &comp); err != nil {
			t.Fatalf("invalid completion JSON: %v %s", err, body)
		}
		content := comp["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["content"].(string)
		var parsed struct {
			OK    bool `json:"ok"`
			Score int  `json:"score"`
		}
		if err := json.Unmarshal([]byte(content), &parsed); err != nil || !parsed.OK || parsed.Score != 95 {
			t.Fatalf("unexpected structured JSON content %q: %v", content, err)
		}
	}

	// Valid json_object
	r1 := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "", `{
		"model":"gemini-3.8-flash","stream":false,
		"response_format":{"type":"json_object"},
		"messages":[{"role":"user","content":"返回 JSON"}]
	}`)
	b1, _ := io.ReadAll(r1.Body)
	if r1.StatusCode != 200 {
		t.Fatalf("json_object failed: %d %s", r1.StatusCode, b1)
	}
	assertStructured(b1)

	// Valid json_schema
	r2 := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "", `{
		"model":"gemini-3.8-flash","stream":false,
		"response_format":{"type":"json_schema","json_schema":{"name":"eval_result","strict":true,"schema":{"type":"object","properties":{"ok":{"type":"boolean"},"score":{"type":"integer"}},"required":["ok","score"]}}},
		"messages":[{"role":"user","content":"评估"}]
	}`)
	b2, _ := io.ReadAll(r2.Body)
	if r2.StatusCode != 200 {
		t.Fatalf("json_schema failed: %d %s", r2.StatusCode, b2)
	}
	assertStructured(b2)
	if diag := s.Diagnostics(); diag.LastSchemaMode != "native" {
		t.Fatalf("expected LastSchemaMode=native, got %q", diag.LastSchemaMode)
	}

	// Validation negative cases: must NOT silently drop unsupported/invalid parameters!
	badCases := []struct {
		name string
		body string
		code string
	}{
		{"unsupported tool type", `{"model":"gemini-3.8-flash","tools":[{"type":"code_interpreter"}],"messages":[{"role":"user","content":"hi"}]}`, "unsupported_tool_type"},
		{"undeclared tool_choice", `{"model":"gemini-3.8-flash","tools":[{"type":"function","function":{"name":"a"}}],"tool_choice":{"type":"function","function":{"name":"b"}},"messages":[{"role":"user","content":"hi"}]}`, "invalid_input"},
		{"unsupported multimodal block", `{"model":"gemini-3.8-flash","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/a.png"}}]}]}`, "unsupported_content_type"},
		{"missing json_schema.schema", `{"model":"gemini-3.8-flash","response_format":{"type":"json_schema","json_schema":{"name":"x"}},"messages":[{"role":"user","content":"hi"}]}`, "invalid_input"},
		{"unknown response_format type", `{"model":"gemini-3.8-flash","response_format":{"type":"xml"},"messages":[{"role":"user","content":"hi"}]}`, "invalid_input"},
		{"tool message missing id and name", `{"model":"gemini-3.8-flash","messages":[{"role":"tool","content":"ok"}]}`, "invalid_input"},
	}
	for _, tc := range badCases {
		res := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "", tc.body)
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), tc.code) {
			t.Fatalf("case %q expected 400/%s, got %d: %s", tc.name, tc.code, res.StatusCode, raw)
		}
	}
}

func TestMultiTurnToolHistoryAndRecoveryAfterFailure(t *testing.T) {
	turn := 0
	rt := &protocolStubRuntime{
		models: []core.ModelInfo{{ID: "gemini-3.8-flash", OwnedBy: "google", SupportsTools: true}},
		handler: func(_ context.Context, _ string, messages []core.Message, _ core.GenerateOptions, emit func(core.StreamChunk) error) (core.GenerateResult, error) {
			turn++
			switch turn {
			case 1:
				// Simulate abnormal tool call failure
				return core.GenerateResult{}, &core.UpstreamError{
					Cause: core.ErrAbnormalFinish,
					Code:  "upstream_abnormal_malformed_function_call",
				}
			case 2:
				// Simulate stream interrupted mid-stream
				_ = emit(core.StreamChunk{Text: "半截"})
				return core.GenerateResult{}, &core.UpstreamError{
					Cause: core.ErrStreamInterrupted,
					Code:  "upstream_stream_interrupted",
				}
			default:
				// Verify SillyTavern signature field on assistant tool_calls is parsed and preserved!
				foundSig := false
				foundTool := false
				for _, m := range messages {
					for _, tc := range m.ToolCalls {
						if tc.ThoughtSignature == "st_sig_xyz" {
							foundSig = true
						}
					}
					if m.Role == "tool" && m.ToolCallID == "call_1" {
						foundTool = true
					}
				}
				if !foundSig || !foundTool {
					t.Errorf("history signature or tool result missing: sig=%v tool=%v msgs=%#v", foundSig, foundTool, messages)
				}
				_ = emit(core.StreamChunk{Text: "恢复成功"})
				return core.GenerateResult{FinishReason: "stop"}, nil
			}
		},
	}
	s, key := startWithProtocolStub(t, rt)

	// 1. Abnormal finish -> 502, NOT stop!
	r1 := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "", `{"model":"gemini-3.8-flash","stream":true,"messages":[{"role":"user","content":"call tool"}]}`)
	b1, _ := io.ReadAll(r1.Body)
	if r1.StatusCode != http.StatusBadGateway || strings.Contains(string(b1), "[DONE]") {
		t.Fatalf("expected 502 error without [DONE], got %d: %s", r1.StatusCode, b1)
	}

	// 2. Mid-stream interruption -> SSE error frame, NO [DONE], NO fake stop!
	r2 := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "", `{"model":"gemini-3.8-flash","stream":true,"messages":[{"role":"user","content":"stream interrupt"}]}`)
	b2, _ := io.ReadAll(r2.Body)
	if !strings.Contains(string(b2), "upstream_stream_interrupted") || strings.Contains(string(b2), "[DONE]") || strings.Contains(string(b2), `"finish_reason":"stop"`) {
		t.Fatalf("stream interruption disguised as normal finish: %s", b2)
	}

	// 3. Recovery: next request with full multi-turn tool history succeeds!
	r3 := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "", `{
		"model":"gemini-3.8-flash","stream":true,
		"messages":[
			{"role":"system","content":"系统提示"},
			{"role":"user","content":"查天气"},
			{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Tokyo\"}"},"signature":"st_sig_xyz"}]},
			{"role":"tool","tool_call_id":"call_1","content":"{\"temp\":21}"},
			{"role":"developer","content":"请简洁回答"}
		]
	}`)
	b3, _ := io.ReadAll(r3.Body)
	if r3.StatusCode != 200 || !strings.Contains(string(b3), "恢复成功") || !strings.Contains(string(b3), "[DONE]") {
		t.Fatalf("recovery request failed: %d %s", r3.StatusCode, b3)
	}
}

func TestTimeoutAndCancelReleaseSlot(t *testing.T) {
	startedCh := make(chan struct{}, 1)
	canceledCh := make(chan struct{}, 1)
	rt := &protocolStubRuntime{
		models: []core.ModelInfo{{ID: "gemini-3.8-flash", OwnedBy: "google", SupportsTools: true}},
		handler: func(ctx context.Context, _ string, _ []core.Message, _ core.GenerateOptions, emit func(core.StreamChunk) error) (core.GenerateResult, error) {
			_ = emit(core.StreamChunk{ToolCall: &core.ToolCall{ID: "call_c1", Type: "function", Name: "slow_tool", Arguments: `{"x":1}`}})
			select {
			case startedCh <- struct{}{}:
			default:
			}
			<-ctx.Done()
			select {
			case canceledCh <- struct{}{}:
			default:
			}
			return core.GenerateResult{}, ctx.Err()
		},
	}
	s, key := startWithProtocolStub(t, rt)
	res := send(t, http.MethodPost, s.BaseURL()+"/chat/completions", key, "", "", `{
		"model":"gemini-3.8-flash","stream":true,
		"tools":[{"type":"function","function":{"name":"slow_tool","parameters":{"type":"object"}}}],
		"messages":[{"role":"user","content":"run slow tool"}]
	}`)
	<-startedCh
	res.Body.Close()
	select {
	case <-canceledCh:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream context was not canceled after client disconnect during tool streaming")
	}
}
