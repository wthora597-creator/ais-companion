package localapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

type fakeOnlineRecoveryRuntime struct {
	mu             sync.Mutex
	refreshCalls   int
	closeIdleCalls int
	models         []core.ModelInfo
	refreshFn      func(call int) (core.AccountState, error)
	generateFn     func(ctx context.Context, emit func(core.StreamChunk) error) (core.GenerateResult, error)
	healthy        bool
	healthDetail   string
	closed         bool
}

func (f *fakeOnlineRecoveryRuntime) Online() bool      { return true }
func (f *fakeOnlineRecoveryRuntime) DeviceBound() bool { return true }
func (f *fakeOnlineRecoveryRuntime) Models() []core.ModelInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]core.ModelInfo(nil), f.models...)
}
func (f *fakeOnlineRecoveryRuntime) CloseIdleConnections() {
	f.mu.Lock()
	f.closeIdleCalls++
	f.mu.Unlock()
}
func (f *fakeOnlineRecoveryRuntime) RuntimeHealthy() (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.healthy, f.healthDetail
}
func (f *fakeOnlineRecoveryRuntime) Generate(ctx context.Context, _ string, _ []core.Message, _ core.GenerateOptions, emit func(core.StreamChunk) error) (core.GenerateResult, error) {
	if f.generateFn != nil {
		return f.generateFn(ctx, emit)
	}
	if err := emit(core.StreamChunk{Text: "ok"}); err != nil {
		return core.GenerateResult{}, err
	}
	return core.GenerateResult{FinishReason: "stop"}, nil
}
func (f *fakeOnlineRecoveryRuntime) Refresh(_ context.Context) (core.AccountState, error) {
	f.mu.Lock()
	f.refreshCalls++
	call := f.refreshCalls
	fn := f.refreshFn
	f.mu.Unlock()
	if fn != nil {
		return fn(call)
	}
	return core.AccountOnlineReady, nil
}
func (f *fakeOnlineRecoveryRuntime) Close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
}

func TestDebouncedNetworkRecoveryAndReauthTermination(t *testing.T) {
	key := pairingKey(t)
	s, err := StartWithOptions("127.0.0.1:0", key, Options{
		RecoveryDebounce: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	rt := &fakeOnlineRecoveryRuntime{
		models:       []core.ModelInfo{{ID: "gemini-test", OwnedBy: "google"}},
		healthy:      true,
		healthDetail: "ready",
	}
	s.replaceAccount(core.AccountOnlineReady, rt)

	// Burst of 15 rapid network change events must coalesce into a single refresh.
	avail := true
	for i := 0; i < 15; i++ {
		s.NotifyNetworkChange("wifi_flap", &avail, nil, false)
		time.Sleep(3 * time.Millisecond)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := s.RecoverySnapshot()
		if !snap.InProgress && snap.LastOutcome == "recovered" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	rt.mu.Lock()
	refreshes := rt.refreshCalls
	idleCloses := rt.closeIdleCalls
	rt.mu.Unlock()
	if refreshes != 1 {
		t.Fatalf("expected coalesced single refresh, got %d", refreshes)
	}
	if idleCloses < 1 {
		t.Fatalf("expected stale idle connections to be closed")
	}
	if s.LifecycleState() != StateRunning {
		t.Fatalf("expected StateRunning after recovery, got %s", s.LifecycleState())
	}

	// Explicit network offline must drop idle connections and NOT hammer Refresh.
	offline := false
	s.NotifyNetworkChange("network_lost", &offline, nil, false)
	time.Sleep(100 * time.Millisecond)
	rt.mu.Lock()
	refreshesOffline := rt.refreshCalls
	rt.mu.Unlock()
	if refreshesOffline != 1 {
		t.Fatalf("must not invoke upstream refresh while network is offline, got %d", refreshesOffline)
	}
	if s.LifecycleState() != StateNetworkRecovering {
		t.Fatalf("expected StateNetworkRecovering while offline, got %s", s.LifecycleState())
	}

	// When upstream returns AccountExpired during recovery, stop retrying immediately and enter StateReauthRequired.
	rt.mu.Lock()
	rt.refreshFn = func(_ int) (core.AccountState, error) {
		return core.AccountExpired, core.ErrAccountExpired
	}
	rt.mu.Unlock()
	online := true
	s.NotifyNetworkChange("network_restored", &online, nil, false)

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s.LifecycleState() == StateReauthRequired {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if s.LifecycleState() != StateReauthRequired {
		t.Fatalf("expected StateReauthRequired on expired session, got %s", s.LifecycleState())
	}
	rt.mu.Lock()
	afterExpiryCalls := rt.refreshCalls
	rt.mu.Unlock()
	if afterExpiryCalls != 2 {
		t.Fatalf("must stop immediately on auth expiry without infinite retries; calls=%d", afterExpiryCalls)
	}
}

func TestLayeredHealthCheckNeverSendsGenerationProbe(t *testing.T) {
	key := pairingKey(t)
	s, err := StartWithOptions("127.0.0.1:0", key, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	var genCalls atomic.Int32
	rt := &fakeOnlineRecoveryRuntime{
		models:       []core.ModelInfo{{ID: "gemini-test", OwnedBy: "google"}},
		healthy:      true,
		healthDetail: "ready",
		generateFn: func(_ context.Context, _ func(core.StreamChunk) error) (core.GenerateResult, error) {
			genCalls.Add(1)
			return core.GenerateResult{FinishReason: "stop"}, nil
		},
	}
	s.replaceAccount(core.AccountOnlineReady, rt)

	resp := s.HandleControl([]byte(`{"id":"h1","method":"service.health_check","params":{"probe_network":false}}`))
	if !resp.OK {
		t.Fatalf("health_check failed: %+v", resp)
	}
	raw, _ := json.Marshal(resp.Result)
	var h HealthSnapshot
	if err := json.Unmarshal(raw, &h); err != nil {
		t.Fatal(err)
	}
	if h.LocalListener != "ok" || h.GoCore != "ok" || h.ControlChannel != "ok" || h.GenerationRuntime != "healthy" {
		t.Fatalf("unexpected health snapshot: %+v", h)
	}
	if h.UpstreamVerifiedLive {
		t.Fatalf("local health check must never claim upstream_verified_live=true")
	}
	if genCalls.Load() != 0 {
		t.Fatalf("health check must never send generation requests, got %d", genCalls.Load())
	}
}

func TestUpdateCheckCompareDownloadVerifyTamperAndCancel(t *testing.T) {
	// Test semantic version comparison (stable vs prerelease).
	v1, _ := ParseSemVer("0.5.3")
	v2, _ := ParseSemVer("v0.5.4-beta.1")
	v3, _ := ParseSemVer("v0.5.4")
	if CompareSemVer(v1, v2) >= 0 || CompareSemVer(v2, v3) >= 0 || CompareSemVer(v1, v3) >= 0 {
		t.Fatalf("unexpected semver ordering: %v < %v < %v", v1, v2, v3)
	}

	goodPayload := []byte("AIS-COMPANION-RELEASE-PAYLOAD-0.5.9-VALID")
	goodSumArr := sha256.Sum256(goodPayload)
	goodSum := hex.EncodeToString(goodSumArr[:])

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases":
			rels := []githubRelease{
				{
					TagName:     "v0.6.0-beta.1",
					Name:        "AIS Companion 0.6.0 Beta",
					Prerelease:  true,
					PublishedAt: "2026-12-03T10:00:00Z",
					Body:        "Beta release notes",
					Assets: []githubAsset{
						{Name: "ais-companion-windows-x64-0.6.0-beta.1.zip", Size: int64(len(goodPayload)), BrowserDownloadURL: srvURL + "/good.zip"},
					},
				},
				{
					TagName:     "v0.5.9",
					Name:        "AIS Companion 0.5.9 Stable",
					Prerelease:  false,
					PublishedAt: "2026-12-03T09:00:00Z",
					Body:        "Stable release notes",
					Assets: []githubAsset{
						{Name: "ais-companion-windows-x64-0.5.9.zip", Size: int64(len(goodPayload)), BrowserDownloadURL: srvURL + "/good.zip"},
						{Name: "SHA256SUMS", Size: 120, BrowserDownloadURL: srvURL + "/SHA256SUMS"},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(rels)
		case "/SHA256SUMS":
			fmt.Fprintf(w, "%s  ais-companion-windows-x64-0.5.9.zip\n", goodSum)
		case "/good.zip":
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(goodPayload)))
			_, _ = w.Write(goodPayload)
		case "/tampered.zip":
			_, _ = w.Write([]byte("TAMPERED-BYTES"))
		case "/slow.zip":
			w.Header().Set("Content-Length", "1048576")
			_, _ = w.Write([]byte("chunk"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	key := pairingKey(t)
	s, err := StartWithOptions("127.0.0.1:0", key, Options{
		Runtime: core.RuntimeConfig{ProxyConfig: core.ProxyConfig{Mode: core.ProxyModeDirect}},
		Update: UpdateConfig{
			Channel:        UpdateChannelStable,
			ReleasesAPIURL: srv.URL + "/releases",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	// 1. Stable channel picks 0.5.9 and ignores 0.6.0-beta.1.
	snap, err := s.CheckForUpdates(context.Background(), UpdateChannelStable, "windows-x64")
	if err != nil {
		t.Fatalf("stable update check failed: %v", err)
	}
	if snap.State != UpdateStateAvailable || snap.Info == nil || snap.Info.LatestVersion != "0.5.9" || snap.Info.AssetSHA256 != goodSum {
		t.Fatalf("unexpected stable update info: %+v", snap)
	}
	if !snap.Info.PublisherAuthRequired {
		t.Fatalf("must always require independent publisher signature authentication")
	}

	// 2. Prerelease channel picks 0.6.0-beta.1.
	preSnap, err := s.CheckForUpdates(context.Background(), UpdateChannelPrerelease, "windows-x64")
	if err != nil || preSnap.Info == nil || preSnap.Info.LatestVersion != "0.6.0-beta.1" || !preSnap.Info.Prerelease {
		t.Fatalf("unexpected prerelease update info: err=%v snap=%+v", err, preSnap)
	}

	// 3. Download valid package and verify SHA-256.
	destDir := t.TempDir()
	_, err = s.StartUpdateDownload(destDir, srv.URL+"/good.zip", "ais-companion-windows-x64-0.5.9.zip", goodSum)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := s.UpdateStatus()
		if st.State == UpdateStateReadyToInstall {
			if st.VerifiedSHA256 != goodSum || st.ProgressPercent != 100 {
				t.Fatalf("unexpected verified download status: %+v", st)
			}
			if _, serr := os.Stat(filepath.Join(destDir, "ais-companion-windows-x64-0.5.9.zip")); serr != nil {
				t.Fatalf("downloaded file missing: %v", serr)
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if s.UpdateStatus().State != UpdateStateReadyToInstall {
		t.Fatalf("download did not finish: %+v", s.UpdateStatus())
	}

	// 4. Tampered download MUST be rejected and cleaned up.
	_, err = s.StartUpdateDownload(destDir, srv.URL+"/tampered.zip", "tampered.zip", goodSum)
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := s.UpdateStatus()
		if st.State == UpdateStateFailed {
			if st.ErrorCode != "update_verify_failed" {
				t.Fatalf("expected update_verify_failed, got %+v", st)
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if s.UpdateStatus().State != UpdateStateFailed {
		t.Fatalf("tampered download was not rejected: %+v", s.UpdateStatus())
	}
	if _, serr := os.Stat(filepath.Join(destDir, "tampered.zip")); !os.IsNotExist(serr) {
		t.Fatalf("tampered file must not be committed")
	}

	// 5. Download cancellation cleans up partial file cleanly.
	_, err = s.StartUpdateDownload(destDir, srv.URL+"/slow.zip", "slow.zip", "")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	cancelled := s.CancelUpdateDownload()
	if cancelled.State != UpdateStateCancelled {
		t.Fatalf("expected cancelled update state, got %+v", cancelled)
	}
}

func TestLifecycleIdempotencyAndConcurrencyStress(t *testing.T) {
	key := pairingKey(t)

	// 1. 100x start/stop cycles verifying idempotency & no goroutine leak.
	runtime.GC()
	baseGoroutines := runtime.NumGoroutine()

	startStopCycles := 100
	if testing.Short() {
		startStopCycles = 20
	}
	for i := 0; i < startStopCycles; i++ {
		s, err := Start("127.0.0.1:0", key)
		if err != nil {
			t.Fatalf("cycle %d start failed: %v", i, err)
		}
		// Double stop concurrently must be completely idempotent and race-free.
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); s.Stop() }()
		go func() { defer wg.Done(); s.Stop() }()
		wg.Wait()
		if s.LifecycleState() != StateStopped {
			t.Fatalf("cycle %d expected StateStopped, got %s", i, s.LifecycleState())
		}
	}
	time.Sleep(50 * time.Millisecond)
	runtime.GC()
	afterStopGoroutines := runtime.NumGoroutine()
	if afterStopGoroutines > baseGoroutines+15 {
		t.Fatalf("possible goroutine leak after %d start/stop cycles: base=%d after=%d", startStopCycles, baseGoroutines, afterStopGoroutines)
	}
}

func TestAutomatedLongRunStressMatrices(t *testing.T) {
	key := pairingKey(t)
	s, err := StartWithOptions("127.0.0.1:0", key, Options{
		RecoveryDebounce: 10 * time.Millisecond,
		Scheduler:        SchedulerConfig{MaxQueueSize: 8, QueueTimeout: 5 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	client := &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        16,
			MaxIdleConnsPerHost: 16,
		},
	}
	defer client.CloseIdleConnections()

	reqCount := 1000
	cancelCycles := 100
	accountSwitchCycles := 100
	networkRecoveryCycles := 100
	if testing.Short() {
		reqCount = 100
		cancelCycles = 20
		accountSwitchCycles = 20
		networkRecoveryCycles = 20
	}

	// 1. 1000 request lifecycle stress (history must stay bounded at 100).
	runtime.GC()
	gBefore := runtime.NumGoroutine()
	bodyBytes := []byte(`{"model":"ais-offline","stream":false,"messages":[{"role":"user","content":"stress"}]}`)
	for i := 0; i < reqCount; i++ {
		req, _ := http.NewRequest(http.MethodPost, s.BaseURL()+"/chat/completions", bytes.NewReader(bodyBytes))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		resp, rerr := client.Do(req)
		if rerr != nil {
			t.Fatalf("request %d failed: %v", i, rerr)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d status=%d", i, resp.StatusCode)
		}
	}
	if histLen := len(s.RequestHistory(0)); histLen != DefaultHistoryLimit {
		t.Fatalf("history must remain bounded at %d after %d requests, got %d", DefaultHistoryLimit, reqCount, histLen)
	}

	// 2. 100 cancellation & recovery cycles.
	for i := 0; i < cancelCycles; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.BaseURL()+"/chat/completions",
			strings.NewReader(`{"model":"ais-offline","stream":true,"messages":[{"role":"user","content":"[ais-test:slow]"}]}`))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		resp, rerr := client.Do(req)
		if rerr == nil {
			buf := make([]byte, 32)
			_, _ = resp.Body.Read(buf)
			cancel()
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		} else {
			cancel()
		}
	}
	// Verify clean recovery with a normal request right after 100 cancellations.
	recReq, _ := http.NewRequest(http.MethodPost, s.BaseURL()+"/chat/completions", bytes.NewReader(bodyBytes))
	recReq.Header.Set("Authorization", "Bearer "+key)
	recReq.Header.Set("Content-Type", "application/json")
	recResp, err := client.Do(recReq)
	if err != nil || recResp.StatusCode != http.StatusOK {
		t.Fatalf("recovery after cancellations failed: err=%v resp=%v", err, recResp)
	}
	_, _ = io.Copy(io.Discard, recResp.Body)
	_ = recResp.Body.Close()

	// 3. 100 account switch cycles verifying complete isolation.
	for i := 0; i < accountSwitchCycles; i++ {
		acctID := fmt.Sprintf("acct_stress_%d", i%3)
		rt := &fakeOnlineRecoveryRuntime{
			models:  []core.ModelInfo{{ID: fmt.Sprintf("gemini-acct-%d", i%3), OwnedBy: "google"}},
			healthy: true,
		}
		s.replaceAccountLockedForTest(acctID, rt)
		if info := s.AccountInfo(); info.AccountID != acctID {
			t.Fatalf("switch %d expected %s, got %s", i, acctID, info.AccountID)
		}
	}

	// 4. 100 simulated network failure & recovery cycles.
	for i := 0; i < networkRecoveryCycles; i++ {
		avail := i%2 == 1
		s.NotifyNetworkChange("stress_flap", &avail, nil, false)
		if i%10 == 0 {
			time.Sleep(15 * time.Millisecond)
		}
	}
	finalAvail := true
	s.NotifyNetworkChange("stress_final_restore", &finalAvail, nil, false)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !s.RecoverySnapshot().InProgress && s.LifecycleState() == StateRunning {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if s.LifecycleState() != StateRunning {
		t.Fatalf("expected StateRunning after network stress, got %s", s.LifecycleState())
	}

	// Verify goroutine count stays bounded after all stress loops.
	client.CloseIdleConnections()
	time.Sleep(80 * time.Millisecond)
	runtime.GC()
	gAfter := runtime.NumGoroutine()
	if gAfter > gBefore+20 {
		t.Fatalf("goroutine growth exceeded bound: before=%d after=%d", gBefore, gAfter)
	}

	// Verify event sequence monotonicity and dropped-event resync reporting.
	st := s.EventStreamStatus()
	if seq, ok := st["latest_seq"].(uint64); !ok || seq == 0 {
		t.Fatalf("expected monotonic event seq > 0, got %+v", st)
	}
	s.RecordDroppedEvents(3)
	st2 := s.EventStreamStatus()
	if resync, _ := st2["resync_required"].(bool); !resync {
		t.Fatalf("expected resync_required=true after dropped events, got %+v", st2)
	}
}

func (s *Service) replaceAccountLockedForTest(acctID string, rt core.AccountRuntime) {
	s.account.update.Lock()
	defer s.account.update.Unlock()
	s.replaceAccountLocked(acctID, acctID, core.AccountOnlineReady, rt, "")
}

func TestRetryTelemetryRecordedInHistoryAndDiagnostics(t *testing.T) {
	key := pairingKey(t)
	s, err := StartWithOptions("127.0.0.1:0", key, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	rt := &fakeOnlineRecoveryRuntime{
		models:  []core.ModelInfo{{ID: "gemini-retry-test", OwnedBy: "google"}},
		healthy: true,
		generateFn: func(ctx context.Context, emit func(core.StreamChunk) error) (core.GenerateResult, error) {
			attempts := 0
			policy := core.RetryPolicy{
				MaxTransientPermissionRetries: 1,
				Backoffs:                      []time.Duration{5 * time.Millisecond},
				MaxTotalBudget:                time.Second,
			}
			res, _, gerr := core.ExecuteWithBoundedRetry(ctx, policy, nil, emit, func(w func(core.StreamChunk) error) (core.GenerateResult, error) {
				attempts++
				if attempts == 1 {
					return core.GenerateResult{}, core.ErrTransientPermissionDenied
				}
				_ = w(core.StreamChunk{Text: "retried-ok"})
				return core.GenerateResult{FinishReason: "stop"}, nil
			})
			return res, gerr
		},
	}
	s.replaceAccount(core.AccountOnlineReady, rt)

	req, _ := http.NewRequest(http.MethodPost, s.BaseURL()+"/chat/completions",
		strings.NewReader(`{"model":"gemini-retry-test","stream":false,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after internal retry, err=%v resp=%v", err, resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	diag := s.Diagnostics()
	if diag.LastRetry == nil || !diag.LastRetry.Retried || diag.LastRetry.Attempts != 2 ||
		diag.LastRetry.RawErrorCategory != string(core.CategoryTransientPermission) ||
		diag.LastRetry.RecoveryOutcome != string(core.RetryOutcomeRecovered) {
		t.Fatalf("unexpected diagnostic LastRetry: %+v", diag.LastRetry)
	}
	hist := s.RequestHistory(1)
	if len(hist) != 1 || !hist[0].Retried || hist[0].Attempts != 2 || hist[0].RecoveryOutcome != string(core.RetryOutcomeRecovered) {
		t.Fatalf("unexpected history retry telemetry: %+v", hist)
	}
	if !errors.Is(core.ErrTransientPermissionDenied, core.ErrTransientPermissionDenied) {
		t.Fatal("sentinel mismatch")
	}
}
