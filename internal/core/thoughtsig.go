package core

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
)

const thoughtSignatureCapacity = 4096

// ThoughtSignatureStore retains thought signatures issued on assistant tool
// calls within the current process lifetime so OpenAI clients that omit
// extra_content.google.thought_signature on subsequent turns still succeed.
type ThoughtSignatureStore struct {
	mu           sync.Mutex
	byCallKey    map[string]string
	callOrder    []string
	byNameArgKey map[string]string
	nameArgOrder []string
}

func NewThoughtSignatureStore() *ThoughtSignatureStore {
	return &ThoughtSignatureStore{
		byCallKey:    make(map[string]string),
		byNameArgKey: make(map[string]string),
	}
}

// Remember records non-empty thought signatures from emitted tool calls.
func (s *ThoughtSignatureStore) Remember(model string, calls []ToolCall) {
	if s == nil || len(calls) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, call := range calls {
		if call.ThoughtSignature == "" || call.Name == "" {
			continue
		}
		fallback := thoughtSignatureKey(model, call)
		if call.ID != "" {
			key := call.ID + "\x00" + fallback
			if _, exists := s.byCallKey[key]; !exists {
				s.callOrder = append(s.callOrder, key)
			}
			s.byCallKey[key] = call.ThoughtSignature
		}
		if _, exists := s.byNameArgKey[fallback]; !exists {
			s.nameArgOrder = append(s.nameArgOrder, fallback)
		}
		s.byNameArgKey[fallback] = call.ThoughtSignature
	}
	for len(s.callOrder) > thoughtSignatureCapacity {
		delete(s.byCallKey, s.callOrder[0])
		s.callOrder[0] = ""
		s.callOrder = s.callOrder[1:]
	}
	for len(s.nameArgOrder) > thoughtSignatureCapacity {
		delete(s.byNameArgKey, s.nameArgOrder[0])
		s.nameArgOrder[0] = ""
		s.nameArgOrder = s.nameArgOrder[1:]
	}
}

// Lookup finds a previously remembered thought signature for a tool call.
func (s *ThoughtSignatureStore) Lookup(model string, call ToolCall) string {
	if s == nil || call.Name == "" {
		return ""
	}
	key := thoughtSignatureKey(model, call)
	s.mu.Lock()
	defer s.mu.Unlock()
	if call.ID != "" {
		return s.byCallKey[call.ID+"\x00"+key]
	}
	return s.byNameArgKey[key]
}

func thoughtSignatureKey(model string, call ToolCall) string {
	digest := sha256.Sum256([]byte(CanonicalJSON(call.Arguments)))
	return model + "\x00" + call.Name + "\x00" + hex.EncodeToString(digest[:])
}

// Clear wipes all retained thought signatures (e.g. on account logout/close).
func (s *ThoughtSignatureStore) Clear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.byCallKey)
	clear(s.byNameArgKey)
	s.callOrder = nil
	s.nameArgOrder = nil
}
