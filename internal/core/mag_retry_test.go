//go:build mag

package core

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Mag1cFall/AIStudio2API/internal/aistudio"
	"github.com/Mag1cFall/AIStudio2API/internal/camoufoxnative"
)

func TestMag403AndUpstreamErrorClassification(t *testing.T) {
	// 1. Region not supported MUST be AccountRestricted (never retried as transient 403).
	regionErr := &aistudio.RPCError{
		Method:     "GenerateContent",
		StatusCode: http.StatusForbidden,
		Code:       7,
		Message:    "Region not supported.",
	}
	if mapped := mapUpstreamError(regionErr); !errors.Is(mapped, ErrAccountRestricted) {
		t.Fatalf("Region not supported mapped to %v, want ErrAccountRestricted", mapped)
	}
	if _, retryable := ClassifyError(mapUpstreamError(regionErr)); retryable {
		t.Fatalf("Region not supported must never be retryable")
	}

	// 2. Page-level AccessDenial RegionNotSupported MUST also be AccountRestricted.
	pageDenial := &camoufoxnative.AccessDenial{Err: camoufoxnative.ErrRegionNotSupported}
	if mapped := mapUpstreamError(pageDenial); !errors.Is(mapped, ErrAccountRestricted) {
		t.Fatalf("Page AccessDenial mapped to %v, want ErrAccountRestricted", mapped)
	}

	// 3. Explicit permanent model permission denial MUST map to ErrModelPermissionDenied (non-retryable).
	permModelErr := &aistudio.RPCError{
		Method:     "GenerateContent",
		StatusCode: http.StatusForbidden,
		Code:       7,
		Message:    "The caller does not have permission to access model gemini-private-preview (not allowlisted).",
	}
	mappedPerm := mapUpstreamError(permModelErr)
	if !errors.Is(mappedPerm, ErrModelPermissionDenied) {
		t.Fatalf("Explicit model permission error mapped to %v, want ErrModelPermissionDenied", mappedPerm)
	}
	if cat, retryable := ClassifyError(mappedPerm); cat != CategoryModelPermission || retryable {
		t.Fatalf("Explicit model permission must not be retryable: cat=%q retryable=%v", cat, retryable)
	}

	// 4. Generic transient AI Studio 403 / RPC 7 MUST map to ErrTransientPermissionDenied (bounded single retry).
	transientErr := &aistudio.RPCError{
		Method:     "GenerateContent",
		StatusCode: http.StatusForbidden,
		Code:       7,
		Message:    "The caller does not have permission",
	}
	mappedTransient := mapUpstreamError(transientErr)
	if !errors.Is(mappedTransient, ErrTransientPermissionDenied) {
		t.Fatalf("Transient RPC 7 mapped to %v, want ErrTransientPermissionDenied", mappedTransient)
	}
	if cat, retryable := ClassifyError(mappedTransient); cat != CategoryTransientPermission || !retryable {
		t.Fatalf("Transient RPC 7 classification mismatch: cat=%q retryable=%v", cat, retryable)
	}

	// 5. Upstream 503 maps to ErrTransientServer (retryable before output).
	srv503 := &aistudio.RPCError{
		Method:     "GenerateContent",
		StatusCode: http.StatusServiceUnavailable,
		Code:       14,
		Message:    "Service temporarily unavailable",
	}
	mapped503 := mapUpstreamError(srv503)
	if !errors.Is(mapped503, ErrTransientServer) {
		t.Fatalf("503 mapped to %v, want ErrTransientServer", mapped503)
	}
	if _, retryable := ClassifyError(mapped503); !retryable {
		t.Fatalf("503 should be retryable before output")
	}

	// 6. Rate limit 429 MUST map to ErrQuota (never retried blindly).
	quotaErr := &aistudio.RPCError{
		Method:     "GenerateContent",
		StatusCode: http.StatusTooManyRequests,
		Code:       8,
		Message:    "Resource exhausted",
	}
	if mapped := mapUpstreamError(quotaErr); !errors.Is(mapped, ErrQuota) {
		t.Fatalf("429 mapped to %v, want ErrQuota", mapped)
	}
	if _, retryable := ClassifyError(mapUpstreamError(quotaErr)); retryable {
		t.Fatalf("429 quota must not be auto-retried blindly")
	}
}
