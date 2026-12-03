package localapi

import (
	"sync"
)

const DefaultHistoryLimit = 100

// RequestHistoryEntry captures safe, metadata-only telemetry for one request.
// It MUST never store prompts, messages, model outputs, reasoning, tool
// arguments, cookies, signatures, or proxy credentials.
type RequestHistoryEntry struct {
	RequestID        string `json:"request_id"`
	TimestampMs      int64  `json:"timestamp_ms"`
	ModelID          string `json:"model_id"`
	AccountID        string `json:"account_id,omitempty"`
	RequestType      string `json:"request_type"`
	QueueWaitMs      int64  `json:"queue_wait_ms"`
	FirstByteMs      int64  `json:"first_byte_ms"`
	TotalMs          int64  `json:"total_ms"`
	Status           string `json:"status"`
	FinishReason     string `json:"finish_reason,omitempty"`
	ErrorCode        string `json:"error_code,omitempty"`
	RawErrorCategory string `json:"raw_error_category,omitempty"`
	Retried          bool   `json:"retried,omitempty"`
	Attempts         int    `json:"attempts,omitempty"`
	RecoveryOutcome  string `json:"recovery_outcome,omitempty"`
	UsageSource      string `json:"usage_source"`
	PromptTokens     int64  `json:"prompt_tokens,omitempty"`
	CompletionTokens int64  `json:"completion_tokens,omitempty"`
	TotalTokens      int64  `json:"total_tokens,omitempty"`
	ReasoningTokens  int64  `json:"reasoning_tokens,omitempty"`
	CachedTokens     int64  `json:"cached_tokens,omitempty"`
}

// requestHistoryStore is a bounded in-memory ring buffer retaining the most
// recent N request metadata records (newest first on List).
type requestHistoryStore struct {
	mu      sync.Mutex
	limit   int
	entries []RequestHistoryEntry
}

func newRequestHistoryStore(limit int) *requestHistoryStore {
	if limit <= 0 {
		limit = DefaultHistoryLimit
	}
	return &requestHistoryStore{
		limit:   limit,
		entries: make([]RequestHistoryEntry, 0, limit),
	}
}

func (h *requestHistoryStore) Add(entry RequestHistoryEntry) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.entries) >= h.limit {
		copy(h.entries, h.entries[1:])
		h.entries[len(h.entries)-1] = entry
		return
	}
	h.entries = append(h.entries, entry)
}

// List returns up to limit (or all if limit <= 0) entries ordered newest-first.
func (h *requestHistoryStore) List(limit int) []RequestHistoryEntry {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(h.entries)
	if n == 0 {
		return []RequestHistoryEntry{}
	}
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]RequestHistoryEntry, 0, n)
	for i := len(h.entries) - 1; i >= len(h.entries)-n; i-- {
		out = append(out, h.entries[i])
	}
	return out
}

func (h *requestHistoryStore) Clear() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.entries = h.entries[:0]
}

func (h *requestHistoryStore) Count() int {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.entries)
}
