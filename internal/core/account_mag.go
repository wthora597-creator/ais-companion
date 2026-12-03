//go:build mag

package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Mag1cFall/AIStudio2API/internal/aistudio"
	"github.com/Mag1cFall/AIStudio2API/internal/camoufoxnative"
)

const mockAccountID = "companion-mock-account"
const onlineAccountID = "companion-online-account"

// ConnectOnlineHook can be set by unit tests to intercept live network startup.
var ConnectOnlineHook func(context.Context, []byte, RuntimeConfig) (AccountState, AccountRuntime)

func CheckAccount(input []byte) AccountState {
	state, _, _ := parseAccount(input)
	return state
}

// CheckAccountDetail validates input and reports whether it carries a
// device-bound Google session cookie (__Secure-1PSIDRTS).
func CheckAccountDetail(input []byte) (AccountState, bool) {
	state, _, deviceBound := parseAccount(input)
	return state, deviceBound
}

// IsDeviceBoundAccount reports whether valid Google session input contains a
// device-bound session cookie (__Secure-1PSIDRTS).
func IsDeviceBoundAccount(input []byte) bool {
	state, _, deviceBound := parseAccount(input)
	return state == AccountStored && deviceBound
}

// PrepareAccount validates input synchronously. Mock sessions become active
// immediately; valid Google sessions return AccountVerifying so the caller can
// launch ConnectOnlineAccount asynchronously without blocking UI threads.
func PrepareAccount(input []byte) (AccountState, AccountRuntime) {
	state, storage, _ := parseAccount(input)
	switch state {
	case AccountMockReady:
		return state, openMockRuntime(storage)
	case AccountStored:
		return AccountVerifying, nil
	default:
		return state, nil
	}
}

// OpenAccount keeps compatibility for synchronous mock opening; for real Google
// sessions it returns AccountVerifying and requires ConnectOnlineAccount.
func OpenAccount(input []byte) (AccountState, AccountRuntime) {
	return PrepareAccount(input)
}

func openMockRuntime(storage aistudio.StorageState) AccountRuntime {
	account := &aistudio.Account{
		ID:           mockAccountID,
		Config:       aistudio.DefaultAccountConfig(mockAccountID),
		StorageState: storage,
		Models:       []aistudio.Model{{ID: AccountModel}},
		State:        aistudio.AccountReady,
	}
	pool := aistudio.NewAccountPool([]*aistudio.Account{account}, 1)
	wire := transport{accountID: mockAccountID, mockAuth: true}
	client := aistudio.NewClient(aistudio.ClientOptions{Transport: wire, Protected: wire})
	client.CompanionSetOfflineModel(account.ID, AccountModel)
	return &mockAccountRuntime{account: account, pool: pool, client: client, thoughtSigs: NewThoughtSignatureStore()}
}

// ConnectOnlineAccount verifies real Google credentials against AI Studio using
// Mag's SpiderMonkey WAA runtime, fetches the real model catalog, and keeps
// StorageState strictly in memory (never writing plaintext cookies to disk).
func ConnectOnlineAccount(ctx context.Context, input []byte, cfg RuntimeConfig) (AccountState, AccountRuntime) {
	if hook := ConnectOnlineHook; hook != nil {
		return hook(ctx, input, cfg)
	}
	state, parsed, deviceBound := parseAccount(input)
	if state != AccountStored {
		return state, nil
	}
	cacheRoot := strings.TrimSpace(cfg.CacheDir)
	if cacheRoot == "" {
		cacheRoot = filepath.Join(os.TempDir(), "ais-companion-cache")
	}
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	accountDir := filepath.Join(cacheRoot, "acct-"+hex.EncodeToString(suffix[:]))
	if err := os.MkdirAll(accountDir, 0o700); err != nil {
		return AccountNetworkError, nil
	}
	storagePath := filepath.Join(accountDir, aistudio.StorageStateName)
	aistudio.CompanionRegisterMemoryStorage(storagePath, parsed)

	cleanupPartial := func() {
		aistudio.CompanionUnregisterMemoryStorage(storagePath)
		_ = os.RemoveAll(accountDir)
	}

	proxyURL, err := ResolveRuntimeProxy(cfg)
	if err != nil {
		cleanupPartial()
		return AccountNetworkError, nil
	}
	runtimeAccountID := onlineAccountID + "-" + hex.EncodeToString(suffix[:])
	accCfg := aistudio.DefaultAccountConfig(runtimeAccountID)
	accCfg.Proxy = proxyURL
	accCfg.Locale = "en-US"
	accCfg.Timezone = "UTC"

	account := &aistudio.Account{
		ID:           runtimeAccountID,
		Config:       accCfg,
		StoragePath:  storagePath,
		StorageState: parsed,
		State:        aistudio.AccountReady,
	}
	pool := aistudio.NewAccountPool([]*aistudio.Account{account}, 1)

	provider := &singleWorkerProvider{
		accountID:   runtimeAccountID,
		storagePath: storagePath,
		proxy:       proxyURL,
		locale:      accCfg.Locale,
		timezone:    accCfg.Timezone,
	}

	httpTransport, err := aistudio.NewMakerSuiteHTTPTransport(aistudio.HTTPTransportOptions{
		Pool:        pool,
		Signer:      aistudio.NewSigner(),
		Headers:     provider,
		GlobalProxy: proxyURL,
	})
	if err != nil {
		cleanupPartial()
		return AccountNetworkError, nil
	}
	protectedTransport := aistudio.NewWorkerProtectedTransport(aistudio.WorkerProtectedTransportOptions{
		Transport:    httpTransport,
		Workers:      provider,
		SetupTimeout: 90 * time.Second,
	})
	client := aistudio.NewClient(aistudio.ClientOptions{
		Transport:       httpTransport,
		Protected:       protectedTransport,
		ContextProvider: aistudio.NewPoolRequestContextProvider(pool),
		Pages:           provider,
		Static:          httpTransport,
	})

	initCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	worker, err := provider.start(initCtx, aistudio.CompanionBootstrapModel())
	if err != nil {
		httpTransport.CloseIdleConnections()
		cleanupPartial()
		return classifyVerifyError(ctx, err), nil
	}

	models, err := applyLiveCatalog(initCtx, pool, client, account, worker)
	if err != nil {
		provider.close()
		httpTransport.CloseIdleConnections()
		cleanupPartial()
		return classifyVerifyError(ctx, err), nil
	}
	if len(models) == 0 {
		provider.close()
		httpTransport.CloseIdleConnections()
		cleanupPartial()
		return AccountNetworkError, nil
	}

	rt := &onlineAccountRuntime{
		account:       account,
		pool:          pool,
		client:        client,
		httpTransport: httpTransport,
		provider:      provider,
		storagePath:   storagePath,
		accountDir:    accountDir,
		models:        models,
		deviceBound:   deviceBound,
		thoughtSigs:   NewThoughtSignatureStore(),
	}
	return AccountOnlineReady, rt
}

func applyLiveCatalog(
	ctx context.Context,
	pool *aistudio.AccountPool,
	client *aistudio.Client,
	account *aistudio.Account,
	worker *aistudio.NativeWorker,
) ([]ModelInfo, error) {
	lease, err := pool.AcquireAccount(ctx, account.ID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lease.Release() }()
	tier, rawModels, err := client.ApplyPageCatalog(aistudio.ContextWithAccountLease(ctx, lease), account.ID, worker.PageCatalog())
	if err != nil {
		return nil, err
	}
	chatModels := aistudio.CompanionFilterChatModels(rawModels)
	if len(chatModels) == 0 {
		chatModels = rawModels
	}
	account.BenefitTier = tier
	account.Models = chatModels
	list := make([]ModelInfo, 0, len(chatModels))
	for _, m := range chatModels {
		supportsTools := aistudio.CompanionModelSupportsTools(m)
		supportsStructured := aistudio.CompanionModelSupportsStructuredOutput(m)
		supportsThinking := aistudio.CompanionModelSupportsThinking(m)
		list = append(list, ModelInfo{
			ID:            m.ID,
			DisplayName:   aistudio.CompanionModelDisplayName(m),
			OwnedBy:       "google",
			SupportsTools: supportsTools,
			Capabilities: ModelCapabilities{
				Tools:            supportsTools,
				StructuredOutput: supportsStructured,
				Thinking:         supportsThinking,
			},
		})
	}
	return list, nil
}

func classifyVerifyError(parentCtx context.Context, err error) AccountState {
	if parentCtx != nil && parentCtx.Err() != nil {
		return AccountEmpty
	}
	if aistudio.CompanionIsAuthError(err) {
		return AccountExpired
	}
	if aistudio.CompanionIsRestrictedError(err) {
		return AccountRestricted
	}
	if aistudio.CompanionIsQuotaError(err) {
		return AccountRateLimited
	}
	return AccountNetworkError
}

func parseAccount(input []byte) (AccountState, aistudio.StorageState, bool) {
	var state aistudio.StorageState
	if len(input) == 0 || len(input) > MaxAccountBytes {
		return AccountInvalid, state, false
	}
	text := bytes.TrimSpace(bytes.TrimPrefix(input, []byte("\xef\xbb\xbf")))
	if len(text) == 0 {
		return AccountInvalid, state, false
	}
	deviceBound := false
	if text[0] == '{' {
		if json.Unmarshal(text, &state) != nil {
			return AccountInvalid, aistudio.StorageState{}, false
		}
		if _, exists, _ := state.AuthExtension(); exists {
			return AccountUnsupported, aistudio.StorageState{}, false
		}
		deviceBound = state.HasBoundCookie()
		if mockStorage(state) {
			if state.Cookies[0].Value == "expired" {
				return AccountExpired, aistudio.StorageState{}, false
			}
			return AccountMockReady, state, false
		}
		for _, cookie := range state.Cookies {
			if !googleDomain(cookie.Domain) {
				return AccountInvalid, aistudio.StorageState{}, false
			}
		}
	}
	parsed, err := aistudio.ParseCookieText(string(text))
	if err != nil || len(parsed.Cookies) == 0 {
		return AccountInvalid, aistudio.StorageState{}, false
	}
	deviceBound = deviceBound || parsed.HasBoundCookie()
	for _, origin := range parsed.Origins {
		u, err := url.Parse(origin.Origin)
		if err != nil || u.Scheme != "https" || u.User != nil || !googleDomain(u.Hostname()) {
			return AccountInvalid, aistudio.StorageState{}, false
		}
	}
	return AccountStored, parsed, deviceBound
}

func googleDomain(domain string) bool {
	domain = strings.TrimPrefix(strings.ToLower(domain), ".")
	return domain == "google.com" || strings.HasSuffix(domain, ".google.com")
}

func mockStorage(state aistudio.StorageState) bool {
	if len(state.Cookies) != 1 || len(state.Origins) != 0 || state.Validate() != nil {
		return false
	}
	cookie := state.Cookies[0]
	return cookie.Domain == "ais-companion.invalid" && cookie.Name == "ais_mock_session" &&
		cookie.Path == "/" && cookie.Expires == -1 &&
		(cookie.Value == "valid" || cookie.Value == "expired")
}

// singleWorkerProvider adapts one SpiderMonkey NativeWorker to Mag's
// ProtectedPreparerProvider, ProtocolHeaderProvider, and PageCatalogProvider.
type singleWorkerProvider struct {
	mu          sync.Mutex
	accountID   string
	storagePath string
	proxy       string
	locale      string
	timezone    string
	worker      *aistudio.NativeWorker
	closed      bool
}

func (p *singleWorkerProvider) start(ctx context.Context, model string) (*aistudio.NativeWorker, error) {
	options := camoufoxnative.Options{
		StorageStatePath: p.storagePath,
		Proxy:            p.proxy,
		Locale:           p.locale,
		Timezone:         p.timezone,
		Model:            model,
	}
	worker, err := aistudio.NewSpiderMonkeyWorker(ctx, p.accountID, options)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = worker.Close()
		return nil, context.Canceled
	}
	p.worker = worker
	p.mu.Unlock()
	return worker, nil
}

func (p *singleWorkerProvider) current() (*aistudio.NativeWorker, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.worker == nil {
		return nil, errors.New("online worker closed")
	}
	return p.worker, nil
}

func (p *singleWorkerProvider) reload(ctx context.Context) (*aistudio.NativeWorker, error) {
	worker, err := p.current()
	if err != nil {
		return nil, err
	}
	if err := worker.Reload(ctx); err != nil {
		return nil, err
	}
	return worker, nil
}

func (p *singleWorkerProvider) Worker(_ context.Context, _ string, _ string) (aistudio.ProtectedPreparer, error) {
	return p.current()
}

func (p *singleWorkerProvider) ProtocolHeaders(ctx context.Context, accountID string) (http.Header, error) {
	worker, err := p.current()
	if err != nil {
		return nil, err
	}
	return worker.ProtocolHeaders(ctx, accountID)
}

func (p *singleWorkerProvider) PageCatalog(ctx context.Context, _ string, reload bool) (camoufoxnative.PageCatalog, error) {
	worker, err := p.current()
	if err != nil {
		return camoufoxnative.PageCatalog{}, err
	}
	if reload {
		if err := worker.Reload(ctx); err != nil {
			return camoufoxnative.PageCatalog{}, err
		}
	}
	return worker.PageCatalog(), nil
}

func (p *singleWorkerProvider) close() {
	p.mu.Lock()
	p.closed = true
	worker := p.worker
	p.worker = nil
	p.mu.Unlock()
	if worker != nil {
		_ = worker.Close()
	}
}

type onlineAccountRuntime struct {
	mu            sync.RWMutex
	account       *aistudio.Account
	pool          *aistudio.AccountPool
	client        *aistudio.Client
	httpTransport *aistudio.MakerSuiteHTTPTransport
	provider      *singleWorkerProvider
	storagePath   string
	accountDir    string
	models        []ModelInfo
	deviceBound   bool
	thoughtSigs   *ThoughtSignatureStore
	closeOnce     sync.Once
}

func (r *onlineAccountRuntime) Online() bool      { return true }
func (r *onlineAccountRuntime) DeviceBound() bool { return r.deviceBound }

func (r *onlineAccountRuntime) Models() []ModelInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]ModelInfo(nil), r.models...)
}

func (r *onlineAccountRuntime) modelSupportsTools(modelID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, m := range r.models {
		if m.ID == modelID {
			return m.SupportsTools
		}
	}
	return true
}

func (r *onlineAccountRuntime) modelSupportsStructuredOutput(modelID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, m := range r.models {
		if m.ID == modelID {
			return m.Capabilities.StructuredOutput
		}
	}
	return true
}

func (r *onlineAccountRuntime) Generate(
	ctx context.Context,
	model string,
	messages []Message,
	opts GenerateOptions,
	emit func(StreamChunk) error,
) (GenerateResult, error) {
	if len(opts.Tools) > 0 && opts.ToolChoice.Mode != "none" && !r.modelSupportsTools(model) {
		return GenerateResult{}, &UpstreamError{
			Cause:   ErrUnsupportedFeature,
			Code:    "model_tools_unsupported",
			Message: "所选模型在 Google AI Studio 中不支持函数工具调用（function_declarations），请切换支持工具调用的模型。",
		}
	}
	if opts.ResponseFormat != nil && opts.ResponseFormat.Type != "" && opts.ResponseFormat.Type != "text" && !r.modelSupportsStructuredOutput(model) {
		return GenerateResult{}, &UpstreamError{
			Cause:   ErrStructuredOutputUnsupported,
			Code:    "structured_output_unsupported",
			Message: "所选模型不支持结构化输出（response_format），请切换支持结构化输出的模型。",
		}
	}
	lease, err := r.pool.AcquireAccount(ctx, r.account.ID)
	if err != nil {
		return GenerateResult{}, mapUpstreamError(err)
	}
	defer func() { _ = lease.Release() }()
	leaseCtx := aistudio.ContextWithAccountLease(ctx, lease)
	onBeforeRetry := func(cat ErrorCategory, _ int) {
		if r.httpTransport != nil {
			r.httpTransport.CloseIdleConnections()
		}
		if cat == CategoryUpstreamRuntime {
			if worker, werr := r.provider.current(); werr == nil {
				reloadCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				_ = worker.Reload(reloadCtx)
				cancel()
			}
		}
	}
	res, telemetry, err := ExecuteWithBoundedRetry(leaseCtx, DefaultRetryPolicy(), onBeforeRetry, emit, func(wrappedEmit func(StreamChunk) error) (GenerateResult, error) {
		return generateMag(leaseCtx, r.client, lease.Account().ID, model, messages, opts, true, r.thoughtSigs, wrappedEmit)
	})
	// If a verified transient 403/RPC-7 exhausted its bounded retry budget, expose
	// it as model_permission_denied while preserving the raw retry telemetry.
	if errors.Is(err, ErrTransientPermissionDenied) {
		err = &UpstreamError{
			Cause:   ErrModelPermissionDenied,
			Code:    "model_permission_denied",
			Message: "当前账户无权访问所选模型（PERMISSION_DENIED），重试后仍被拒绝，不影响账户其他模型。",
		}
	}
	if res.Retry == nil {
		tCopy := telemetry
		res.Retry = &tCopy
	}
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
		!errors.Is(err, ErrAccountExpired) && !errors.Is(err, ErrAccountRestricted) &&
		!errors.Is(err, ErrModelPermissionDenied) && !errors.Is(err, ErrProxyConnect) &&
		!errors.Is(err, ErrQuota) && !errors.Is(err, ErrContextOverflow) &&
		!errors.Is(err, ErrInvalidInput) && !errors.Is(err, ErrUnsupportedFeature) &&
		!errors.Is(err, ErrStructuredOutputUnsupported) && !errors.Is(err, ErrContentBlocked) {
		if worker, werr := r.provider.current(); werr == nil && worker.State().Phase == aistudio.WorkerFailed {
			reloadCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
			_ = worker.Reload(reloadCtx)
			cancel()
		}
	}
	return res, err
}

func (r *onlineAccountRuntime) CloseIdleConnections() {
	if r.httpTransport != nil {
		r.httpTransport.CloseIdleConnections()
	}
}

func (r *onlineAccountRuntime) RuntimeHealthy() (bool, string) {
	if r.provider == nil {
		return false, "provider_missing"
	}
	worker, err := r.provider.current()
	if err != nil {
		return false, "worker_closed"
	}
	phase := worker.State().Phase
	if phase == aistudio.WorkerFailed {
		return false, "worker_failed"
	}
	return true, "ready"
}

func (r *onlineAccountRuntime) Refresh(ctx context.Context) (AccountState, error) {
	refreshCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	worker, err := r.provider.reload(refreshCtx)
	if err != nil {
		state := classifyVerifyError(ctx, err)
		return state, mapUpstreamError(err)
	}
	models, err := applyLiveCatalog(refreshCtx, r.pool, r.client, r.account, worker)
	if err != nil {
		state := classifyVerifyError(ctx, err)
		return state, mapUpstreamError(err)
	}
	if len(models) == 0 {
		return AccountNetworkError, ErrNetwork
	}
	r.mu.Lock()
	r.models = models
	r.mu.Unlock()
	return AccountOnlineReady, nil
}

func (r *onlineAccountRuntime) ClearSessionCache() {
	if r.thoughtSigs != nil {
		r.thoughtSigs.Clear()
	}
	if r.client != nil {
		aistudio.CompanionClearModelTurns(r.client)
	}
}

func (r *onlineAccountRuntime) Close() {
	r.closeOnce.Do(func() {
		r.provider.close()
		if r.httpTransport != nil {
			r.httpTransport.CloseIdleConnections()
		}
		r.ClearSessionCache()
		aistudio.CompanionUnregisterMemoryStorage(r.storagePath)
		if r.account != nil {
			r.account.StorageState = aistudio.StorageState{}
		}
		if r.accountDir != "" {
			_ = os.RemoveAll(r.accountDir)
		}
	})
}

type mockAccountRuntime struct {
	account     *aistudio.Account
	pool        *aistudio.AccountPool
	client      *aistudio.Client
	thoughtSigs *ThoughtSignatureStore
}

func (s *mockAccountRuntime) Online() bool      { return false }
func (s *mockAccountRuntime) DeviceBound() bool { return false }

func (s *mockAccountRuntime) Models() []ModelInfo {
	return []ModelInfo{{
		ID:            s.account.Models[0].ID,
		DisplayName:   "Mock Account Model",
		OwnedBy:       "local-mock",
		SupportsTools: true,
		Capabilities: ModelCapabilities{
			Tools:            true,
			StructuredOutput: true,
			Thinking:         false,
		},
	}}
}

func (s *mockAccountRuntime) ClearSessionCache() {
	if s.thoughtSigs != nil {
		s.thoughtSigs.Clear()
	}
	if s.client != nil {
		aistudio.CompanionClearModelTurns(s.client)
	}
}

func (s *mockAccountRuntime) Generate(
	ctx context.Context,
	model string,
	messages []Message,
	opts GenerateOptions,
	emit func(StreamChunk) error,
) (GenerateResult, error) {
	lease, err := s.pool.AcquireAccount(ctx, s.account.ID)
	if err != nil {
		return GenerateResult{}, err
	}
	defer func() { _ = lease.Release() }()
	return generateMag(ctx, s.client, lease.Account().ID, model, messages, opts, false, s.thoughtSigs, emit)
}

func (s *mockAccountRuntime) Refresh(_ context.Context) (AccountState, error) {
	return AccountMockReady, nil
}

func (s *mockAccountRuntime) Close() {
	s.ClearSessionCache()
	if s.account != nil {
		s.account.StorageState = aistudio.StorageState{}
	}
	s.account, s.pool, s.client = nil, nil, nil
}
