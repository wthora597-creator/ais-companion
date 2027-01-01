package localapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

func TestExtensionBridgeOriginGuardAndSyncMatch(t *testing.T) {
	token := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	var mu sync.Mutex
	var events []ControlEvent
	svc, err := StartWithOptions("127.0.0.1:0", token, Options{
		OnEvent: func(evt ControlEvent) {
			mu.Lock()
			events = append(events, evt)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartWithOptions failed: %v", err)
	}
	defer svc.Stop()

	// 1. Block normal web page Origin (CSRF protection)
	badReq := httptest.NewRequest(http.MethodGet, "http://"+svc.currentAddr()+"/companion/extension/config", nil)
	badReq.Host = svc.currentAddr()
	badReq.RemoteAddr = "127.0.0.1:54321"
	badReq.Header.Set("Origin", "https://evil.example.com")
	badRec := httptest.NewRecorder()
	svc.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for web origin, got %d", badRec.Code)
	}

	// 2. Allow Firefox moz-extension:// Origin on loopback
	ffOrigin := "moz-extension://12345678-abcd-ef01-2345-6789abcdef01"
	cfgReq := httptest.NewRequest(http.MethodGet, "http://"+svc.currentAddr()+"/companion/extension/config", nil)
	cfgReq.Host = svc.currentAddr()
	cfgReq.RemoteAddr = "127.0.0.1:54322"
	cfgReq.Header.Set("Origin", ffOrigin)
	cfgRec := httptest.NewRecorder()
	svc.ServeHTTP(cfgRec, cfgReq)
	if cfgRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for Firefox extension origin, got %d: %s", cfgRec.Code, cfgRec.Body.String())
	}

	// 3. Register sibling u/0 and u/1 accounts sharing one SessionAnchor and verify /companion/extension/sync updates both!
	sampleCookies := []core.ExtensionCookieItem{
		{Domain: ".google.com", Name: "SAPISID", Value: "ais-canary-sapisid-firefox", Path: "/", Secure: true},
		{Domain: ".google.com", Name: "__Secure-1PSID", Value: "ais-canary-1psid-firefox", Path: "/", Secure: true, HTTPOnly: true},
		{Domain: ".google.com", Name: "__Secure-1PSIDTS", Value: "ais-canary-1psidts-rot1", Path: "/", Secure: true, HTTPOnly: true},
	}
	_, anchor, _, ok := core.NormalizeExtensionCookies(sampleCookies)
	if !ok {
		t.Fatalf("NormalizeExtensionCookies failed")
	}

	svc.extBridge.SyncAccountAnchors([]KeepaliveAccountAnchor{
		{
			AccountID:     "acct_ff_u0",
			DisplayName:   "alice@gmail.com",
			Email:         "alice@gmail.com",
			AuthUser:      0,
			SessionAnchor: anchor,
			Active:        true,
		},
		{
			AccountID:     "acct_ff_u1",
			DisplayName:   "bob@gmail.com",
			Email:         "bob@gmail.com",
			AuthUser:      1,
			SessionAnchor: anchor,
			Active:        false,
		},
	})

	syncBody, _ := json.Marshal(map[string]any{
		"cookies":           sampleCookies,
		"reason":            "alarm",
		"extension_version": "1.2.1",
		"browser_hint":      "firefox",
		"instance_id":       "br_ffdev001",
		"browser_label":     "Firefox Developer Edition",
	})
	syncReq := httptest.NewRequest(http.MethodPost, "http://"+svc.currentAddr()+"/companion/extension/sync", bytes.NewReader(syncBody))
	syncReq.Host = svc.currentAddr()
	syncReq.RemoteAddr = "127.0.0.1:54323"
	syncReq.Header.Set("Origin", ffOrigin)
	syncReq.Header.Set("Content-Type", "application/json")
	syncRec := httptest.NewRecorder()
	svc.ServeHTTP(syncRec, syncReq)
	if syncRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /companion/extension/sync, got %d: %s", syncRec.Code, syncRec.Body.String())
	}

	var syncResp struct {
		OK           bool `json:"ok"`
		UpdatedCount int  `json:"updated_count"`
	}
	if err := json.Unmarshal(syncRec.Body.Bytes(), &syncResp); err != nil || !syncResp.OK || syncResp.UpdatedCount != 2 {
		t.Fatalf("expected both u/0 and u/1 sibling accounts synced (updated_count=2), got: %s", syncRec.Body.String())
	}

	mu.Lock()
	syncEventsCount := 0
	for _, e := range events {
		if e.Type == EventExtensionCookiesSynced {
			syncEventsCount++
		}
	}
	mu.Unlock()
	if syncEventsCount != 2 {
		t.Fatalf("expected 2 EventExtensionCookiesSynced events for sibling accounts, got %d", syncEventsCount)
	}
}

func TestExtensionImportAllSplitsMultiLoginSubAccounts(t *testing.T) {
	mockGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/u/0/widget/account"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<div data-au="0" data-email="alice@gmail.com"></div><div data-au="1" data-email="blocked@corp.com"></div><div data-au="2" data-email="bob@gmail.com"></div>`))
		case strings.HasSuffix(r.URL.Path, "/ListModels"):
			switch r.Header.Get("X-Goog-AuthUser") {
			case "0", "2":
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`[]`))
			case "1":
				w.WriteHeader(http.StatusForbidden)
			default:
				w.WriteHeader(http.StatusUnauthorized)
			}
		case strings.HasSuffix(r.URL.Path, "/GetAiStudioBenefitTier"):
			if r.Header.Get("X-Goog-AuthUser") == "2" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`[1,null,1]`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[0]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockGoogle.Close()

	token := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	var mu sync.Mutex
	var importedPayload map[string]any
	svc, err := StartWithOptions("127.0.0.1:0", token, Options{
		OnEvent: func(evt ControlEvent) {
			if evt.Type == EventExtensionImportAccounts {
				mu.Lock()
				if m, ok := evt.Payload.(map[string]any); ok {
					importedPayload = m
				}
				mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatalf("StartWithOptions failed: %v", err)
	}
	defer svc.Stop()

	svc.ProbeEndpointsOverride = &core.ProbeSubAccountsOptions{
		OGSBaseURL:        mockGoogle.URL,
		AIStudioOrigin:    mockGoogle.URL,
		MakerSuiteRPCBase: mockGoogle.URL,
		MaxConsecutive401: 1,
	}

	storeCookies := []core.ExtensionCookieItem{
		{Domain: ".google.com", Name: "SAPISID", Value: "ais-canary-sapisid-split", Path: "/", Secure: true},
		{Domain: ".google.com", Name: "__Secure-1PSID", Value: "ais-canary-psid-split", Path: "/", Secure: true, HTTPOnly: true},
	}
	importBody, _ := json.Marshal(map[string]any{
		"stores":        [][]core.ExtensionCookieItem{storeCookies},
		"browser_hint":  "firefox",
		"instance_id":   "br_ffdev_multi",
		"browser_label": "Firefox Developer Edition",
	})
	req := httptest.NewRequest(http.MethodPost, "http://"+svc.currentAddr()+"/companion/extension/import-all", bytes.NewReader(importBody))
	req.Host = svc.currentAddr()
	req.RemoteAddr = "127.0.0.1:54329"
	req.Header.Set("Origin", "moz-extension://12345678-abcd-ef01-2345-6789abcdef01")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if importedPayload == nil {
		t.Fatalf("expected EventExtensionImportAccounts payload")
	}
	list, ok := importedPayload["accounts"].([]map[string]any)
	if !ok || len(list) != 2 {
		t.Fatalf("expected 2 split accounts (u/0 and u/2), got %#v", importedPayload["accounts"])
	}
	if list[0]["email"] != "alice@gmail.com" || list[0]["auth_user"] != 0 || list[0]["benefit_tier"] != "Free" {
		t.Fatalf("unexpected split account[0]: %#v", list[0])
	}
	if list[1]["email"] != "bob@gmail.com" || list[1]["auth_user"] != 2 || list[1]["benefit_tier"] != "Pro" {
		t.Fatalf("unexpected split account[1]: %#v", list[1])
	}
	if list[0]["session_anchor"] == "" || list[0]["session_anchor"] != list[1]["session_anchor"] {
		t.Fatalf("expected sibling accounts to share session_anchor, got %#v vs %#v", list[0]["session_anchor"], list[1]["session_anchor"])
	}
}

type quotaFailoverTestRuntime struct {
	mu         sync.Mutex
	id         string
	quotaCount int
	calls      int
	models     []core.ModelInfo
}

func (r *quotaFailoverTestRuntime) setQuotaCount(n int) {
	r.mu.Lock()
	r.quotaCount = n
	r.mu.Unlock()
}

func (r *quotaFailoverTestRuntime) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *quotaFailoverTestRuntime) Online() bool             { return true }
func (r *quotaFailoverTestRuntime) DeviceBound() bool        { return false }
func (r *quotaFailoverTestRuntime) Models() []core.ModelInfo { return r.models }
func (r *quotaFailoverTestRuntime) Refresh(context.Context) (core.AccountState, error) {
	return core.AccountOnlineReady, nil
}
func (r *quotaFailoverTestRuntime) Close() {}
func (r *quotaFailoverTestRuntime) Generate(
	_ context.Context,
	model string,
	_ []core.Message,
	_ core.GenerateOptions,
	emit func(core.StreamChunk) error,
) (core.GenerateResult, error) {
	r.mu.Lock()
	r.calls++
	exhausted := r.quotaCount > 0
	if exhausted {
		r.quotaCount--
	}
	r.mu.Unlock()
	if exhausted {
		return core.GenerateResult{}, core.ErrQuota
	}
	_ = emit(core.StreamChunk{Text: "ok:" + r.id + ":" + model})
	return core.GenerateResult{FinishReason: "stop"}, nil
}

func TestQuota429AutoFailoverStickySessionAndManualReset(t *testing.T) {
	key := pairingKey(t)
	svc, err := Start("127.0.0.1:0", key)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()

	models := []core.ModelInfo{
		{ID: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro", OwnedBy: "google", SupportsTools: true},
	}
	runtimes := map[string]*quotaFailoverTestRuntime{
		"acct_u0": {id: "acct_u0", quotaCount: 5, models: models}, // Always 429
		"acct_u1": {id: "acct_u1", quotaCount: 5, models: models}, // Always 429
		"acct_u2": {id: "acct_u2", quotaCount: 0, models: models}, // Healthy!
	}

	svc.extBridge.SyncAccountAnchors([]KeepaliveAccountAnchor{
		{AccountID: "acct_u0", DisplayName: "u0@gmail.com", AuthUser: 0, SessionAnchor: "anc1", Active: true},
		{AccountID: "acct_u1", DisplayName: "u1@gmail.com", AuthUser: 1, SessionAnchor: "anc1"},
		{AccountID: "acct_u2", DisplayName: "u2@gmail.com", AuthUser: 2, SessionAnchor: "anc1"},
	})
	svc.QuotaFailoverHook = func(_ context.Context, targetID string) (QuotaFailoverSupply, bool) {
		rt, exists := runtimes[targetID]
		if !exists {
			return QuotaFailoverSupply{}, false
		}
		return QuotaFailoverSupply{
			OK:          true,
			AccountID:   targetID,
			DisplayName: targetID + "@gmail.com",
			TestRuntime: rt,
		}, true
	}

	// Start with acct_u0 active (which will return 429)
	svc.account.update.Lock()
	svc.replaceAccountWithSlotLocked("acct_u0", "u0@gmail.com", 0, core.AccountOnlineReady, runtimes["acct_u0"], "")
	svc.account.update.Unlock()

	// Single chat request must transparently hop acct_u0 (429) -> acct_u1 (429) -> acct_u2 (200 OK)!
	res := send(t, http.MethodPost, svc.BaseURL()+"/chat/completions", key, "", "",
		`{"model":"gemini-2.5-pro","stream":false,"messages":[{"role":"user","content":"hi"}]}`)
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(raw), "ok:acct_u2:gemini-2.5-pro") {
		t.Fatalf("expected transparent 429 failover to acct_u2, got status=%d body=%s", res.StatusCode, raw)
	}
	if svc.AccountInfo().AccountID != "acct_u2" {
		t.Fatalf("expected active account switched to acct_u2, got %s", svc.AccountInfo().AccountID)
	}

	st := svc.ExtensionStatus()
	if len(st.QuotaExhaustedIds) != 2 {
		t.Fatalf("expected acct_u0 and acct_u1 marked exhausted in session, got %v", st.QuotaExhaustedIds)
	}

	if _, found := svc.extBridge.pickNextFailoverCandidate("acct_u2", map[string]bool{"acct_u2": true}); found {
		t.Fatal("exhausted accounts must not be retried on subsequent requests")
	}

	// Manual re-enable clears session exhausted mark
	svc.extBridge.ClearQuotaExhausted("acct_u0")
	stAfter := svc.ExtensionStatus()
	if len(stAfter.QuotaExhaustedIds) != 1 || stAfter.QuotaExhaustedIds[0] != "acct_u1" {
		t.Fatalf("expected manual reset to clear acct_u0, got %v", stAfter.QuotaExhaustedIds)
	}
}

func TestQuota429AutoFailoverRespectsPerAccountEnabledSwitch(t *testing.T) {
	key := pairingKey(t)
	var evtMu sync.Mutex
	var syncedAccountIDs []string
	svc, err := StartWithOptions("127.0.0.1:0", key, Options{
		OnEvent: func(evt ControlEvent) {
			if evt.Type == EventExtensionCookiesSynced {
				if payload, ok := evt.Payload.(map[string]any); ok {
					if id, ok := payload["account_id"].(string); ok {
						evtMu.Lock()
						syncedAccountIDs = append(syncedAccountIDs, id)
						evtMu.Unlock()
					}
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()

	sampleCookies := []core.ExtensionCookieItem{
		{Domain: ".google.com", Name: "SAPISID", Value: "ais-canary-sapisid-peracct", Path: "/", Secure: true},
		{Domain: ".google.com", Name: "__Secure-1PSID", Value: "ais-canary-1psid-peracct", Path: "/", Secure: true, HTTPOnly: true},
		{Domain: ".google.com", Name: "__Secure-1PSIDTS", Value: "ais-canary-1psidts-peracct", Path: "/", Secure: true, HTTPOnly: true},
	}
	_, anchor, _, ok := core.NormalizeExtensionCookies(sampleCookies)
	if !ok {
		t.Fatalf("NormalizeExtensionCookies failed")
	}

	models := []core.ModelInfo{
		{ID: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro", OwnedBy: "google", SupportsTools: true},
	}
	runtimes := map[string]*quotaFailoverTestRuntime{
		"acct_u0": {id: "acct_u0", quotaCount: 10, models: models}, // Enabled + returns 429
		"acct_u1": {id: "acct_u1", quotaCount: 0, models: models},  // Disabled + healthy (must never be touched)
		"acct_u2": {id: "acct_u2", quotaCount: 0, models: models},  // Enabled + healthy
		"acct_u3": {id: "acct_u3", quotaCount: 0, models: models},  // Disabled + healthy (must never be touched)
	}
	authUsers := map[string]int{"acct_u0": 0, "acct_u1": 1, "acct_u2": 2, "acct_u3": 3}

	svc.extBridge.SyncAccountAnchors([]KeepaliveAccountAnchor{
		{AccountID: "acct_u0", DisplayName: "u0@gmail.com", AuthUser: 0, SessionAnchor: anchor, Active: true}, // nil Enabled => default true
		{AccountID: "acct_u1", DisplayName: "u1@gmail.com", AuthUser: 1, SessionAnchor: anchor, Enabled: BoolPtr(false)},
		{AccountID: "acct_u2", DisplayName: "u2@gmail.com", AuthUser: 2, SessionAnchor: anchor, Enabled: BoolPtr(true)},
		{AccountID: "acct_u3", DisplayName: "u3@gmail.com", AuthUser: 3, SessionAnchor: anchor, Enabled: BoolPtr(false)},
	})

	var hookMu sync.Mutex
	var hookTargets []string
	svc.QuotaFailoverHook = func(_ context.Context, targetID string) (QuotaFailoverSupply, bool) {
		hookMu.Lock()
		hookTargets = append(hookTargets, targetID)
		hookMu.Unlock()
		rt, exists := runtimes[targetID]
		if !exists {
			return QuotaFailoverSupply{}, false
		}
		return QuotaFailoverSupply{
			OK:          true,
			AccountID:   targetID,
			DisplayName: targetID + "@gmail.com",
			AuthUser:    authUsers[targetID],
			TestRuntime: rt,
		}, true
	}

	// Start with acct_u0 active (returns 429)
	svc.account.update.Lock()
	svc.replaceAccountWithSlotLocked("acct_u0", "u0@gmail.com", 0, core.AccountOnlineReady, runtimes["acct_u0"], "")
	svc.account.update.Unlock()

	// 1. Request on acct_u0 must skip disabled acct_u1 and fail over directly to enabled acct_u2!
	res1 := send(t, http.MethodPost, svc.BaseURL()+"/chat/completions", key, "", "",
		`{"model":"gemini-2.5-pro","stream":false,"messages":[{"role":"user","content":"hi"}]}`)
	raw1, _ := io.ReadAll(res1.Body)
	if res1.StatusCode != http.StatusOK || !strings.Contains(string(raw1), "ok:acct_u2:gemini-2.5-pro") {
		t.Fatalf("expected failover skipping disabled acct_u1 directly to acct_u2, got status=%d body=%s", res1.StatusCode, raw1)
	}
	if svc.AccountInfo().AccountID != "acct_u2" {
		t.Fatalf("expected active account switched to acct_u2, got %s", svc.AccountInfo().AccountID)
	}
	if runtimes["acct_u1"].callCount() != 0 || runtimes["acct_u3"].callCount() != 0 {
		t.Fatalf("expected disabled accounts never called, got u1=%d u3=%d", runtimes["acct_u1"].callCount(), runtimes["acct_u3"].callCount())
	}

	// 2. When acct_u2 also returns 429 while acct_u1 and acct_u3 remain disabled, return 429 without touching acct_u1 or acct_u3!
	runtimes["acct_u2"].setQuotaCount(10)
	res2 := send(t, http.MethodPost, svc.BaseURL()+"/chat/completions", key, "", "",
		`{"model":"gemini-2.5-pro","stream":false,"messages":[{"role":"user","content":"hi again"}]}`)
	raw2, _ := io.ReadAll(res2.Body)
	if res2.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when all enabled accounts are quota-exhausted, got status=%d body=%s", res2.StatusCode, raw2)
	}
	if runtimes["acct_u1"].callCount() != 0 || runtimes["acct_u3"].callCount() != 0 {
		t.Fatalf("expected disabled accounts never touched even when all enabled accounts hit 429, got u1=%d u3=%d",
			runtimes["acct_u1"].callCount(), runtimes["acct_u3"].callCount())
	}
	hookMu.Lock()
	for _, target := range hookTargets {
		if target == "acct_u1" || target == "acct_u3" {
			hookMu.Unlock()
			t.Fatalf("QuotaFailoverHook must never request disabled account %s (targets=%v)", target, hookTargets)
		}
	}
	hookMu.Unlock()

	// 3. When all non-active accounts are disabled, canAttemptQuotaFailover() is false,
	// yet /companion/extension/sync still updates all 4 sibling accounts while disabled.
	curActive := svc.AccountInfo().AccountID
	svc.extBridge.SyncAccountAnchors([]KeepaliveAccountAnchor{
		{AccountID: "acct_u0", DisplayName: "u0@gmail.com", AuthUser: 0, SessionAnchor: anchor, Active: curActive == "acct_u0", Enabled: BoolPtr(curActive == "acct_u0")},
		{AccountID: "acct_u1", DisplayName: "u1@gmail.com", AuthUser: 1, SessionAnchor: anchor, Active: curActive == "acct_u1", Enabled: BoolPtr(curActive == "acct_u1")},
		{AccountID: "acct_u2", DisplayName: "u2@gmail.com", AuthUser: 2, SessionAnchor: anchor, Active: curActive == "acct_u2", Enabled: BoolPtr(curActive == "acct_u2")},
		{AccountID: "acct_u3", DisplayName: "u3@gmail.com", AuthUser: 3, SessionAnchor: anchor, Active: curActive == "acct_u3", Enabled: BoolPtr(curActive == "acct_u3")},
	})
	if svc.canAttemptQuotaFailover() {
		t.Fatalf("expected canAttemptQuotaFailover() == false when all other accounts are disabled")
	}

	syncBody, _ := json.Marshal(map[string]any{
		"cookies":           sampleCookies,
		"reason":            "alarm",
		"extension_version": "1.2.1",
		"browser_hint":      "firefox",
		"instance_id":       "br_ffdev_peracct",
		"browser_label":     "Firefox Developer Edition",
	})
	syncReq := httptest.NewRequest(http.MethodPost, "http://"+svc.currentAddr()+"/companion/extension/sync", bytes.NewReader(syncBody))
	syncReq.Host = svc.currentAddr()
	syncReq.RemoteAddr = "127.0.0.1:54330"
	syncReq.Header.Set("Origin", "moz-extension://12345678-abcd-ef01-2345-6789abcdef01")
	syncReq.Header.Set("Content-Type", "application/json")
	syncRec := httptest.NewRecorder()
	svc.ServeHTTP(syncRec, syncReq)
	if syncRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /companion/extension/sync, got %d: %s", syncRec.Code, syncRec.Body.String())
	}
	var syncResp struct {
		OK           bool `json:"ok"`
		UpdatedCount int  `json:"updated_count"`
	}
	if err := json.Unmarshal(syncRec.Body.Bytes(), &syncResp); err != nil || !syncResp.OK || syncResp.UpdatedCount != 4 {
		t.Fatalf("expected all 4 accounts (including disabled ones) synced, got: %s", syncRec.Body.String())
	}
	evtMu.Lock()
	gotSynced := len(syncedAccountIDs)
	evtMu.Unlock()
	if gotSynced != 4 {
		t.Fatalf("expected 4 EventExtensionCookiesSynced events across enabled+disabled accounts, got %d", gotSynced)
	}
}

func TestBridgeHostIsolationAndInputLimits(t *testing.T) {
	for _, disabled := range []bool{true, false} {
		svc, err := StartWithOptions("127.0.0.1:0", strings.Repeat("A", 43), Options{DisableBrowserBridge: disabled})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Stop()
		post := func(route, body, origin string) int {
			r := httptest.NewRequest("POST", "http://"+svc.currentAddr()+"/companion/extension/"+route, strings.NewReader(body))
			r.RemoteAddr = "127.0.0.1:32123"
			r.Header.Set("Origin", origin)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			svc.ServeHTTP(w, r)
			return w.Code
		}
		firefox := "moz-extension://12345678-abcd-ef01-2345-6789abcdef01"
		if disabled {
			if svc.extBridge != nil || post("report", "{}", firefox) != 404 {
				t.Fatal("non-desktop host exposes bridge")
			}
			continue
		}
		if post("report", "{", firefox) != 400 {
			t.Fatal("broken report accepted")
		}
		if post("report", "{}", firefox+"/path") != 403 {
			t.Fatal("non-origin accepted")
		}
		if post("report", "{}"+strings.Repeat(" ", 16384), firefox) != 413 {
			t.Fatal("truncated report accepted")
		}
		b := svc.extBridge
		b.mu.Lock()
		b.touchInstanceLocked("br_test", "", "", "", firefox)
		b.mu.Unlock()
		body, _ := json.Marshal(map[string]any{"instance_id": "br_test", "cookies": []core.ExtensionCookieItem{{Domain: "google.com", Name: "SAPISID", Value: "ais-canary-test"}}})
		for _, route := range []string{"sync", "import-all"} {
			if got := post(route, string(body), officialChromeExtensionOrigin); got != 403 {
				t.Errorf("%s origin mismatch: %d", route, got)
			}
		}
	}
}

func TestExtensionSyncLiveBrowsersInstantOffline(t *testing.T) {
	// 1. Verify DisableBrowserBridge host handles extension.sync_live_browsers safely.
	disabledSvc, err := StartWithOptions("127.0.0.1:0", pairingKey(t), Options{DisableBrowserBridge: true})
	if err != nil {
		t.Fatal(err)
	}
	defer disabledSvc.Stop()
	disabledReply := disabledSvc.HandleControl([]byte(`{"id":"d1","method":"extension.sync_live_browsers","params":{"open_families":["firefox"]}}`))
	if !disabledReply.OK {
		t.Fatalf("expected OK on disabled bridge sync_live_browsers, got %#v", disabledReply)
	}

	// 2. Verify instant 0-second offline transition when browser closes.
	var evtMu sync.Mutex
	statusEvents := 0
	svc, err := StartWithOptions("127.0.0.1:0", pairingKey(t), Options{
		OnEvent: func(evt ControlEvent) {
			if evt.Type == EventExtensionStatusChanged {
				evtMu.Lock()
				statusEvents++
				evtMu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()

	// Partial extension.update_config must preserve HostWakeSupported when omitted.
	r1 := svc.HandleControl([]byte(`{"id":"cfg1","method":"extension.update_config","params":{"enabled":true,"sync_interval_minutes":30,"host_wake_supported":true}}`))
	if !r1.OK || !svc.extBridge.GetConfig().HostWakeSupported {
		t.Fatalf("expected HostWakeSupported=true, got %#v", r1)
	}
	r2 := svc.HandleControl([]byte(`{"id":"cfg2","method":"extension.update_config","params":{"enabled":true,"sync_interval_minutes":15}}`))
	if !r2.OK || !svc.extBridge.GetConfig().HostWakeSupported {
		t.Fatalf("expected partial extension.update_config to preserve HostWakeSupported=true")
	}

	ffOrigin := "moz-extension://12345678-abcd-ef01-2345-6789abcdef01"
	b := svc.extBridge
	b.mu.Lock()
	_, _ = b.touchInstanceLocked("br_ff_open", "firefox", "Firefox 136", "1.3.0", ffOrigin)
	_, _ = b.touchInstanceLocked("br_edge_closed", "edge", "Microsoft Edge", "1.3.0", officialChromeExtensionOrigin)
	chromeWaiterInst, _ := b.touchInstanceLocked("br_chrome_waiter", "chrome", "Google Chrome", "1.3.0", officialChromeExtensionOrigin)
	chromeWaiterInst.activeWaiters = 1
	b.mu.Unlock()

	if st := svc.ExtensionStatus(); st.ConnectedCount != 3 {
		t.Fatalf("expected 3 online instances before sync_live_browsers, got %d", st.ConnectedCount)
	}

	evtMu.Lock()
	beforeEvts := statusEvents
	evtMu.Unlock()

	syncReply := svc.HandleControl([]byte(`{"id":"s1","method":"extension.sync_live_browsers","params":{"open_families":["firefox"]}}`))
	if !syncReply.OK {
		t.Fatalf("extension.sync_live_browsers failed: %#v", syncReply)
	}

	stAfter := svc.ExtensionStatus()
	if stAfter.ConnectedCount != 2 {
		t.Fatalf("expected 2 online instances (open Firefox + active-waiter Chrome), got %d (%#v)", stAfter.ConnectedCount, stAfter.Instances)
	}
	for _, inst := range stAfter.Instances {
		switch inst.InstanceID {
		case "br_edge_closed":
			if inst.Connected {
				t.Fatalf("expected closed Edge instance to transition offline immediately (0s TTL lag)")
			}
		case "br_ff_open", "br_chrome_waiter":
			if !inst.Connected {
				t.Fatalf("expected %s to remain online", inst.InstanceID)
			}
		}
	}

	evtMu.Lock()
	afterEvts := statusEvents
	evtMu.Unlock()
	if afterEvts <= beforeEvts {
		t.Fatalf("expected EventExtensionStatusChanged emitted on instant offline transition")
	}

	b.mu.Lock()
	chromeWaiterInst.activeWaiters = 0
	b.mu.Unlock()
}

func TestExtensionPerBrowserWakeupIsolation(t *testing.T) {
	key := pairingKey(t)
	edgeCookies := []core.ExtensionCookieItem{
		{Domain: ".google.com", Name: "SAPISID", Value: "ais-edge-iso-sapisid", Path: "/", Secure: true},
		{Domain: ".google.com", Name: "__Secure-1PSID", Value: "ais-edge-iso-1psid", Path: "/", Secure: true, HTTPOnly: true},
		{Domain: ".google.com", Name: "__Secure-1PSIDTS", Value: "ais-edge-iso-ts2", Path: "/", Secure: true, HTTPOnly: true},
	}
	_, edgeAnchor, _, ok := core.NormalizeExtensionCookies(edgeCookies)
	if !ok {
		t.Fatalf("NormalizeExtensionCookies failed")
	}

	var wakeMu sync.Mutex
	var wakePayloads []map[string]any
	var svcRef *Service

	svc, err := StartWithOptions("127.0.0.1:0", key, Options{
		OnEvent: func(evt ControlEvent) {
			if evt.Type != EventExtensionWakeBrowserRequested {
				return
			}
			payload, _ := evt.Payload.(map[string]any)
			wakeMu.Lock()
			wakePayloads = append(wakePayloads, payload)
			s := svcRef
			wakeMu.Unlock()
			if s == nil {
				return
			}
			// Simulate host waking Edge without touching Firefox.
			go func(targetSvc *Service) {
				time.Sleep(30 * time.Millisecond)
				targetSvc.extBridge.mu.Lock()
				_, _ = targetSvc.extBridge.touchInstanceLocked("br_edge_reopened", "edge", "Microsoft Edge", "1.3.0", officialChromeExtensionOrigin)
				targetSvc.extBridge.mu.Unlock()
			}(s)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()

	wakeMu.Lock()
	svcRef = svc
	wakeMu.Unlock()

	b := svc.extBridge
	b.SyncAccountAnchors([]KeepaliveAccountAnchor{
		{
			AccountID:         "acct_edge_iso",
			DisplayName:       "edge-only@gmail.com",
			SessionAnchor:     edgeAnchor,
			OwnerInstanceID:   "br_edge_old_closed",
			OwnerBrowserLabel: "Edge 135",
			Active:            true,
		},
	})

	// Only Firefox is online; Edge is offline.
	ffOrigin := "moz-extension://12345678-abcd-ef01-2345-6789abcdef01"
	b.mu.Lock()
	ffInst, _ := b.touchInstanceLocked("br_ff_online", "firefox", "Firefox 136", "1.3.0", ffOrigin)
	b.wakeWaitTimeout = 2 * time.Second
	b.wakePollInterval = 15 * time.Millisecond
	b.mu.Unlock()

	ctxShort, cancelShort := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelShort()

	// 1. Both targeted RequestRefresh("acct_edge_iso") and global RequestRefresh("") MUST NOT fall back to Firefox!
	outSpecific, _ := b.RequestRefresh(ctxShort, "acct_edge_iso", true, "test_isolation_specific")
	if outSpecific.ok || outSpecific.errMessage != "extension_offline" {
		t.Fatalf("expected extension_offline for Edge account when only Firefox is online, got %#v", outSpecific)
	}
	outGlobal, _ := b.RequestRefresh(ctxShort, "", true, "test_isolation_global")
	if outGlobal.ok || outGlobal.errMessage != "extension_offline" {
		t.Fatalf("expected extension_offline for global refresh of Edge-bound account when only Firefox is online, got %#v", outGlobal)
	}
	b.mu.Lock()
	ffCmds := len(ffInst.pendingCmds)
	b.mu.Unlock()
	if ffCmds != 0 {
		t.Fatalf("expected 0 refresh commands queued on unrelated Firefox instance, got %d", ffCmds)
	}

	// 2. Enable HostWakeSupported: waking must request ["edge"], wait for Edge to connect, and refresh Edge without touching Firefox.
	b.UpdateConfig(KeepaliveConfig{
		Enabled:             true,
		SyncIntervalMinutes: 30,
		HostWakeSupported:   true,
	})

	if !b.requestHostBrowserWakeIfBound(ctxShort, "", "periodic_keepalive") {
		t.Fatalf("expected requestHostBrowserWakeIfBound to wake missing Edge family")
	}

	wakeMu.Lock()
	if len(wakePayloads) != 1 {
		wakeMu.Unlock()
		t.Fatalf("expected 1 wake event, got %d", len(wakePayloads))
	}
	fams, _ := wakePayloads[0]["browser_families"].([]string)
	wakeMu.Unlock()
	if len(fams) != 1 || fams[0] != "edge" {
		t.Fatalf("expected wake event strictly for [edge], got %#v", fams)
	}

	// Serve Edge's /wait + /sync in background while RequestRefresh runs.
	go func() {
		addr := svc.currentAddr()
		waitReq := httptest.NewRequest(
			http.MethodGet,
			"http://"+addr+"/companion/extension/wait?instance_id=br_edge_reopened&browser=edge&browser_label=Microsoft+Edge&version=1.3.0&timeout=5",
			nil,
		)
		waitReq.Host = addr
		waitReq.RemoteAddr = "127.0.0.1:54410"
		waitReq.Header.Set("Origin", officialChromeExtensionOrigin)
		waitRec := httptest.NewRecorder()
		svc.ServeHTTP(waitRec, waitReq)
		if waitRec.Code != http.StatusOK {
			return
		}
		var cmd map[string]any
		_ = json.Unmarshal(waitRec.Body.Bytes(), &cmd)
		reqID, _ := cmd["request_id"].(string)

		syncBody, _ := json.Marshal(map[string]any{
			"cookies":           edgeCookies,
			"reason":            "periodic_silent_keepalive",
			"request_id":        reqID,
			"extension_version": "1.3.0",
			"browser_hint":      "edge",
			"instance_id":       "br_edge_reopened",
			"browser_label":     "Microsoft Edge",
		})
		syncReq := httptest.NewRequest(http.MethodPost, "http://"+addr+"/companion/extension/sync", bytes.NewReader(syncBody))
		syncReq.Host = addr
		syncReq.RemoteAddr = "127.0.0.1:54411"
		syncReq.Header.Set("Origin", officialChromeExtensionOrigin)
		syncReq.Header.Set("Content-Type", "application/json")
		syncRec := httptest.NewRecorder()
		svc.ServeHTTP(syncRec, syncReq)
	}()

	outWoken, err := b.RequestRefresh(ctxShort, "acct_edge_iso", true, "periodic_silent_keepalive")
	if err != nil || !outWoken.ok || outWoken.updatedCount != 1 {
		t.Fatalf("expected Edge refresh to succeed once Edge woke up, got out=%#v err=%v", outWoken, err)
	}

	b.mu.Lock()
	ffCmdsAfter := len(ffInst.pendingCmds)
	b.mu.Unlock()
	if ffCmdsAfter != 0 {
		t.Fatalf("expected unrelated Firefox instance to remain completely untouched, got %d cmds", ffCmdsAfter)
	}
}

type expiredWakeRecoverRuntime struct {
	mu        sync.Mutex
	refreshed bool
	models    []core.ModelInfo
}

func (r *expiredWakeRecoverRuntime) Online() bool             { return true }
func (r *expiredWakeRecoverRuntime) DeviceBound() bool        { return false }
func (r *expiredWakeRecoverRuntime) Models() []core.ModelInfo { return r.models }
func (r *expiredWakeRecoverRuntime) Close()                   {}
func (r *expiredWakeRecoverRuntime) Refresh(context.Context) (core.AccountState, error) {
	r.mu.Lock()
	r.refreshed = true
	r.mu.Unlock()
	return core.AccountOnlineReady, nil
}
func (r *expiredWakeRecoverRuntime) Generate(
	_ context.Context,
	model string,
	_ []core.Message,
	_ core.GenerateOptions,
	emit func(core.StreamChunk) error,
) (core.GenerateResult, error) {
	r.mu.Lock()
	ok := r.refreshed
	r.mu.Unlock()
	if !ok {
		return core.GenerateResult{}, core.ErrAccountExpired
	}
	_ = emit(core.StreamChunk{Text: "woken-recovered:" + model})
	return core.GenerateResult{FinishReason: "stop"}, nil
}

func TestExtensionHostWakeBrowserOn401Recovery(t *testing.T) {
	key := pairingKey(t)

	initialCookies := []core.ExtensionCookieItem{
		{Domain: ".google.com", Name: "SAPISID", Value: "ais-wake-sapisid", Path: "/", Secure: true},
		{Domain: ".google.com", Name: "__Secure-1PSID", Value: "ais-wake-1psid", Path: "/", Secure: true, HTTPOnly: true},
		{Domain: ".google.com", Name: "__Secure-1PSIDTS", Value: "ais-wake-ts-old", Path: "/", Secure: true, HTTPOnly: true},
	}
	rotatedCookies := []core.ExtensionCookieItem{
		{Domain: ".google.com", Name: "SAPISID", Value: "ais-wake-sapisid", Path: "/", Secure: true},
		{Domain: ".google.com", Name: "__Secure-1PSID", Value: "ais-wake-1psid", Path: "/", Secure: true, HTTPOnly: true},
		{Domain: ".google.com", Name: "__Secure-1PSIDTS", Value: "ais-wake-ts-new", Path: "/", Secure: true, HTTPOnly: true},
	}
	_, anchor, _, ok := core.NormalizeExtensionCookies(initialCookies)
	if !ok {
		t.Fatalf("NormalizeExtensionCookies failed")
	}

	var wakeMu sync.Mutex
	var wakeEvents []map[string]any
	var svcRef *Service

	svc, err := StartWithOptions("127.0.0.1:0", key, Options{
		Keepalive: &KeepaliveConfig{
			Enabled:             true,
			SyncIntervalMinutes: 30,
			HostWakeSupported:   true,
		},
		OnEvent: func(evt ControlEvent) {
			if evt.Type != EventExtensionWakeBrowserRequested {
				return
			}
			payload, _ := evt.Payload.(map[string]any)
			wakeMu.Lock()
			wakeEvents = append(wakeEvents, payload)
			first := len(wakeEvents) == 1
			s := svcRef
			wakeMu.Unlock()
			if !first || s == nil {
				return
			}

			// Simulate Windows host launching closed Edge and Edge extension polling /wait then syncing rotated cookies.
			go func(targetSvc *Service) {
				addr := targetSvc.currentAddr()
				waitReq := httptest.NewRequest(
					http.MethodGet,
					"http://"+addr+"/companion/extension/wait?instance_id=br_edge_woken&browser=edge&browser_label=Edge+135&version=1.3.0&timeout=5",
					nil,
				)
				waitReq.Host = addr
				waitReq.RemoteAddr = "127.0.0.1:54420"
				waitReq.Header.Set("Origin", officialChromeExtensionOrigin)
				waitRec := httptest.NewRecorder()
				targetSvc.ServeHTTP(waitRec, waitReq)
				if waitRec.Code != http.StatusOK {
					return
				}
				var cmd map[string]any
				_ = json.Unmarshal(waitRec.Body.Bytes(), &cmd)
				reqID, _ := cmd["request_id"].(string)

				syncBody, _ := json.Marshal(map[string]any{
					"cookies":           rotatedCookies,
					"reason":            "recover_401",
					"request_id":        reqID,
					"extension_version": "1.3.0",
					"browser_hint":      "edge",
					"instance_id":       "br_edge_woken",
					"browser_label":     "Edge 135",
				})
				syncReq := httptest.NewRequest(http.MethodPost, "http://"+addr+"/companion/extension/sync", bytes.NewReader(syncBody))
				syncReq.Host = addr
				syncReq.RemoteAddr = "127.0.0.1:54421"
				syncReq.Header.Set("Origin", officialChromeExtensionOrigin)
				syncReq.Header.Set("Content-Type", "application/json")
				syncRec := httptest.NewRecorder()
				targetSvc.ServeHTTP(syncRec, syncReq)
			}(s)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()

	wakeMu.Lock()
	svcRef = svc
	wakeMu.Unlock()

	if svc.extBridge.IsConnected() {
		t.Fatalf("expected 0 connected browsers initially")
	}

	svc.extBridge.mu.Lock()
	svc.extBridge.wakeWaitTimeout = 3 * time.Second
	svc.extBridge.wakePollInterval = 15 * time.Millisecond
	svc.extBridge.fingerprints[anchor] = core.ComputeCookieFingerprint(initialCookies)
	svc.extBridge.mu.Unlock()
	svc.extBridge.SyncAccountAnchors([]KeepaliveAccountAnchor{
		{
			AccountID:         "acct_edge_wake",
			DisplayName:       "wake-edge@gmail.com",
			SessionAnchor:     anchor,
			OwnerInstanceID:   "br_edge_closed",
			OwnerBrowserLabel: "Edge 135",
			Active:            true,
		},
	})

	rt := &expiredWakeRecoverRuntime{
		models: []core.ModelInfo{
			{ID: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro", OwnedBy: "google"},
		},
	}
	svc.account.update.Lock()
	svc.replaceAccountWithSlotLocked("acct_edge_wake", "wake-edge@gmail.com", 0, core.AccountOnlineReady, rt, "")
	svc.account.update.Unlock()

	res := send(t, http.MethodPost, svc.BaseURL()+"/chat/completions", key, "", "",
		`{"model":"gemini-2.5-pro","stream":false,"messages":[{"role":"user","content":"ping"}]}`)
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(raw), "woken-recovered:gemini-2.5-pro") {
		t.Fatalf("expected 401 host-wake recovery to succeed with 200, got status=%d body=%s", res.StatusCode, raw)
	}

	wakeMu.Lock()
	defer wakeMu.Unlock()
	if len(wakeEvents) != 1 {
		t.Fatalf("expected 1 EventExtensionWakeBrowserRequested event, got %d", len(wakeEvents))
	}
	if wakeEvents[0]["reason"] != "recover_401" || wakeEvents[0]["account_id"] != "acct_edge_wake" {
		t.Fatalf("unexpected wake event payload: %#v", wakeEvents[0])
	}
	fams, _ := wakeEvents[0]["browser_families"].([]string)
	if len(fams) != 1 || fams[0] != "edge" {
		t.Fatalf("expected browser_families=[edge], got %#v", wakeEvents[0]["browser_families"])
	}
}

func TestExtensionTriggerImportAllMultiBrowser(t *testing.T) {
	mockGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isEdgeStore := strings.Contains(r.Header.Get("Cookie"), "ais-edge-dual-psid")
		switch {
		case strings.HasPrefix(r.URL.Path, "/u/0/widget/account"):
			w.WriteHeader(http.StatusOK)
			if isEdgeStore {
				_, _ = w.Write([]byte(`<div data-au="0" data-email="edge-user@gmail.com"></div>`))
			} else {
				_, _ = w.Write([]byte(`<div data-au="0" data-email="ff-u0@gmail.com"></div><div data-au="1" data-email="ff-u1@gmail.com"></div>`))
			}
		case strings.HasSuffix(r.URL.Path, "/ListModels"):
			au := r.Header.Get("X-Goog-AuthUser")
			if isEdgeStore && au == "0" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`[]`))
				return
			}
			if !isEdgeStore && (au == "0" || au == "1") {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`[]`))
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
		case strings.HasSuffix(r.URL.Path, "/GetAiStudioBenefitTier"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[0]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockGoogle.Close()

	var importMu sync.Mutex
	var importPayloads []map[string]any
	svc, err := StartWithOptions("127.0.0.1:0", pairingKey(t), Options{
		OnEvent: func(evt ControlEvent) {
			if evt.Type == EventExtensionImportAccounts {
				if m, ok := evt.Payload.(map[string]any); ok {
					importMu.Lock()
					importPayloads = append(importPayloads, m)
					importMu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()

	svc.ProbeEndpointsOverride = &core.ProbeSubAccountsOptions{
		OGSBaseURL:        mockGoogle.URL,
		AIStudioOrigin:    mockGoogle.URL,
		MakerSuiteRPCBase: mockGoogle.URL,
		MaxConsecutive401: 1,
	}

	ffOrigin := "moz-extension://12345678-abcd-ef01-2345-6789abcdef01"
	ffCookies := []core.ExtensionCookieItem{
		{Domain: ".google.com", Name: "SAPISID", Value: "ais-ff-dual-sapisid", Path: "/", Secure: true},
		{Domain: ".google.com", Name: "__Secure-1PSID", Value: "ais-ff-dual-psid", Path: "/", Secure: true, HTTPOnly: true},
	}
	edgeCookies := []core.ExtensionCookieItem{
		{Domain: ".google.com", Name: "SAPISID", Value: "ais-edge-dual-sapisid", Path: "/", Secure: true},
		{Domain: ".google.com", Name: "__Secure-1PSID", Value: "ais-edge-dual-psid", Path: "/", Secure: true, HTTPOnly: true},
	}

	// Pre-register both Firefox and Edge as online instances.
	svc.extBridge.mu.Lock()
	_, _ = svc.extBridge.touchInstanceLocked("br_ff_dual", "firefox", "Firefox 136", "1.3.0", ffOrigin)
	_, _ = svc.extBridge.touchInstanceLocked("br_edge_dual", "edge", "Microsoft Edge", "1.3.0", officialChromeExtensionOrigin)
	svc.extBridge.mu.Unlock()

	serveOneBrowserImport := func(instanceID, browserHint, browserLabel, origin string, cookies []core.ExtensionCookieItem) {
		addr := svc.currentAddr()
		waitURL := "http://" + addr + "/companion/extension/wait?instance_id=" + instanceID +
			"&browser=" + browserHint + "&version=1.3.0&timeout=5"
		waitReq := httptest.NewRequest(http.MethodGet, waitURL, nil)
		waitReq.Host = addr
		waitReq.RemoteAddr = "127.0.0.1:54430"
		waitReq.Header.Set("Origin", origin)
		waitRec := httptest.NewRecorder()
		svc.ServeHTTP(waitRec, waitReq)
		if waitRec.Code != http.StatusOK {
			return
		}
		var cmd map[string]any
		_ = json.Unmarshal(waitRec.Body.Bytes(), &cmd)
		if cmd["mode"] != "import_all" {
			return
		}
		reqID, _ := cmd["request_id"].(string)
		body, _ := json.Marshal(map[string]any{
			"stores":            [][]core.ExtensionCookieItem{cookies},
			"request_id":        reqID,
			"extension_version": "1.3.0",
			"browser_hint":      browserHint,
			"instance_id":       instanceID,
			"browser_label":     browserLabel,
		})
		impReq := httptest.NewRequest(http.MethodPost, "http://"+addr+"/companion/extension/import-all", bytes.NewReader(body))
		impReq.Host = addr
		impReq.RemoteAddr = "127.0.0.1:54431"
		impReq.Header.Set("Origin", origin)
		impReq.Header.Set("Content-Type", "application/json")
		impRec := httptest.NewRecorder()
		svc.ServeHTTP(impRec, impReq)
	}

	// Both Firefox and Edge poll /wait and answer import_all concurrently.
	go serveOneBrowserImport("br_ff_dual", "firefox", "Firefox 136", ffOrigin, ffCookies)
	go serveOneBrowserImport("br_edge_dual", "edge", "Microsoft Edge", officialChromeExtensionOrigin, edgeCookies)

	reply := svc.HandleControl([]byte(`{"id":"imp_all","method":"extension.trigger_import","params":{}}`))
	if !reply.OK {
		t.Fatalf("extension.trigger_import failed: %#v", reply)
	}
	resMap, ok := reply.Result.(map[string]any)
	if !ok {
		t.Fatalf("unexpected trigger_import result type: %#v", reply.Result)
	}
	if okVal, _ := resMap["ok"].(bool); !okVal {
		t.Fatalf("expected multi-browser import ok=true, got %#v", resMap)
	}
	if resMap["updated_count"] != 3 {
		t.Fatalf("expected aggregated updated_count=3 (2 Firefox + 1 Edge), got %#v", resMap)
	}

	importMu.Lock()
	gotEvents := len(importPayloads)
	importMu.Unlock()
	if gotEvents != 2 {
		t.Fatalf("expected 2 EventExtensionImportAccounts events (one per browser), got %d", gotEvents)
	}

	// Also verify optional browser_hint="edge" imports strictly from Edge (updated_count=1).
	go serveOneBrowserImport("br_edge_dual", "edge", "Microsoft Edge", officialChromeExtensionOrigin, edgeCookies)
	edgeOnlyReply := svc.HandleControl([]byte(`{"id":"imp_edge","method":"extension.trigger_import","params":{"browser_hint":"edge"}}`))
	if !edgeOnlyReply.OK {
		t.Fatalf("targeted extension.trigger_import failed: %#v", edgeOnlyReply)
	}
	edgeResMap, _ := edgeOnlyReply.Result.(map[string]any)
	if okVal, _ := edgeResMap["ok"].(bool); !okVal || edgeResMap["updated_count"] != 1 {
		t.Fatalf("expected targeted Edge import updated_count=1, got %#v", edgeResMap)
	}
}
