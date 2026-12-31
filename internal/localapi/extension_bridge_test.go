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
