package core

import (
	"encoding/json"
	"testing"
)

func TestThoughtSignatureStoreAndCanonicalJSON(t *testing.T) {
	store := NewThoughtSignatureStore()
	store.Remember("model-a", []ToolCall{
		{
			ID:               "call_1",
			Name:             "update_scene",
			Arguments:        `{"b": 2, "a": "中文"}`,
			ThoughtSignature: "sig_001",
		},
	})
	// Key order and whitespace differences must still match.
	if got := store.Lookup("model-a", ToolCall{ID: "call_1", Name: "update_scene", Arguments: `{"a":"中文","b":2}`}); got != "sig_001" {
		t.Fatalf("expected sig_001 by call key, got %q", got)
	}
	call := ToolCall{ID: "rewritten_id", Name: "update_scene", Arguments: `{"a":"中文","b":2}`}
	if got := store.Lookup("model-a", call); got != "" {
		t.Fatalf("rewritten ID matched an unrelated signature: %q", got)
	}
	call.ID = "call_1"
	if got := store.Lookup("model-b", call); got != "" {
		t.Fatalf("another model matched the signature: %q", got)
	}
	call.ID = ""
	if got := store.Lookup("model-a", call); got != "sig_001" {
		t.Fatalf("legacy function_call did not match the fallback: %q", got)
	}
	store.Clear()
	if got := store.Lookup("model-a", ToolCall{ID: "call_1", Name: "update_scene", Arguments: `{"a":"中文","b":2}`}); got != "" {
		t.Fatalf("expected empty after Clear, got %q", got)
	}
}

func TestNormalizeToolPayloads(t *testing.T) {
	if got := string(NormalizeToolArguments("")); got != "{}" {
		t.Fatalf("empty args got %s", got)
	}
	if got := string(NormalizeToolArguments(`{"city":"东京"}`)); got != `{"city":"东京"}` {
		t.Fatalf("object args got %s", got)
	}
	raw := NormalizeToolArguments("not-json")
	var obj map[string]string
	if err := json.Unmarshal(raw, &obj); err != nil || obj["_raw"] != "not-json" {
		t.Fatalf("invalid args fallback got %s (%v)", raw, err)
	}

	if got := string(NormalizeToolResultContent(` { "ok": true } `)); got != `{"ok":true}` {
		t.Fatalf("object result got %s", got)
	}
	plain := NormalizeToolResultContent("晴天 22℃")
	var plainObj map[string]string
	if err := json.Unmarshal(plain, &plainObj); err != nil || plainObj["result"] != "晴天 22℃" {
		t.Fatalf("plain result got %s (%v)", plain, err)
	}
}
