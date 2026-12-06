import type {
  AccountRecord,
  AppSettings,
  BootstrapPayload,
  ControlEventMessage,
  DiagnosticReport,
  ErrorExplanation,
  HealthSnapshot,
  ModelRecord,
  OfflineSessionStatus,
  RedactedProxyConfig,
  RequestHistoryEntry,
  RpcResult,
  UpdateStatusSnapshot,
} from './types';

declare global {
  interface Window {
    chrome?: {
      webview?: {
        postMessage: (msg: unknown) => void;
        addEventListener: (type: 'message', listener: (ev: { data: unknown }) => void) => void;
        removeEventListener: (type: 'message', listener: (ev: { data: unknown }) => void) => void;
      };
    };
  }
}

export interface HostProxyPayload {
  mode: string;
  scheme: string;
  host: string;
  port: number;
  username: string;
  password: string;
  preserveExistingCredentials?: boolean;
}

type EventListenerFn = (evt: ControlEventMessage) => void;

class WebViewHostBridge {
  private reqId = 0;
  private pending = new Map<string, { resolve: (r: RpcResult<unknown>) => void; timer: number }>();
  private listeners = new Set<EventListenerFn>();
  private attached = false;

  get isNative(): boolean {
    return Boolean(window.chrome?.webview?.postMessage);
  }

  private ensureAttached(): void {
    if (this.attached || !window.chrome?.webview) return;
    this.attached = true;
    window.chrome.webview.addEventListener('message', (ev) => {
      let msg: Record<string, unknown>;
      if (typeof ev.data === 'string') {
        try {
          msg = JSON.parse(ev.data) as Record<string, unknown>;
        } catch {
          return;
        }
      } else if (ev.data && typeof ev.data === 'object') {
        msg = ev.data as Record<string, unknown>;
      } else {
        return;
      }

      if (msg.kind === 'reply' && typeof msg.id === 'string') {
        const slot = this.pending.get(msg.id);
        if (slot) {
          window.clearTimeout(slot.timer);
          this.pending.delete(msg.id);
          slot.resolve({
            ok: Boolean(msg.ok),
            result: msg.result,
            error_code: typeof msg.error_code === 'string' ? msg.error_code : undefined,
            error: typeof msg.error === 'string' ? msg.error : undefined,
            explanation: (msg.explanation as ErrorExplanation | null | undefined) ?? null,
          });
        }
      } else if (msg.kind === 'event' && msg.event && typeof msg.event === 'object') {
        const evt = msg.event as ControlEventMessage;
        for (const fn of this.listeners) {
          try {
            fn(evt);
          } catch {
            /* isolate subscriber errors */
          }
        }
      }
    });
  }

  onEvent(listener: EventListenerFn): () => void {
    this.ensureAttached();
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  call<T = unknown>(action: string, params?: Record<string, unknown>, timeoutMs = 100000): Promise<RpcResult<T>> {
    if (!this.isNative) {
      return previewHandle<T>(action, params);
    }
    this.ensureAttached();
    const id = `ui_${++this.reqId}`;
    return new Promise<RpcResult<T>>((resolve) => {
      const timer = window.setTimeout(() => {
        this.pending.delete(id);
        resolve({ ok: false, error_code: 'request_timeout', error: '本地宿主响应超时，请稍后重试。' });
      }, timeoutMs);
      this.pending.set(id, {
        resolve: resolve as (r: RpcResult<unknown>) => void,
        timer,
      });
      window.chrome!.webview!.postMessage(JSON.stringify({ id, action, params: params ?? {} }));
    });
  }

  bootstrap(): Promise<RpcResult<BootstrapPayload>> {
    return this.call<BootstrapPayload>('host.bootstrap');
  }
  startService(): Promise<RpcResult<unknown>> {
    return this.call('service.start');
  }
  stopService(): Promise<RpcResult<unknown>> {
    return this.call('service.stop');
  }
  getServiceStatus(): Promise<RpcResult<BootstrapPayload['serviceStatus']>> {
    return this.call('service.status');
  }
  healthCheck(probeNetwork: boolean): Promise<RpcResult<HealthSnapshot>> {
    return this.call('service.health_check', { probe_network: probeNetwork });
  }
  recoverService(reason = 'manual_recover', forceRebuild = false): Promise<RpcResult<unknown>> {
    return this.call('service.recover', { reason, force_rebuild: forceRebuild });
  }
  copyEndpoint(): Promise<RpcResult<{ copied: boolean }>> {
    return this.call('clipboard.copy_endpoint');
  }
  copyPairingKey(): Promise<RpcResult<{ copied: boolean; expiresInSec: number }>> {
    return this.call('clipboard.copy_pairing_key');
  }
  getPairingKey(): Promise<RpcResult<{ key: string }>> {
    return this.call('pairing.get');
  }
  forgetPairing(): Promise<RpcResult<{ forgotten: boolean }>> {
    return this.call('pairing.forget');
  }
  openExternal(url: string): Promise<RpcResult<unknown>> {
    return this.call('shell.open_url', { url });
  }
  openDiagnosticsFolder(): Promise<RpcResult<unknown>> {
    return this.call('shell.open_diagnostics_dir');
  }

  // Offline Test Session
  signInOffline(): Promise<RpcResult<OfflineSessionStatus>> {
    return this.call('offline.sign_in');
  }
  signOutOffline(): Promise<RpcResult<OfflineSessionStatus>> {
    return this.call('offline.sign_out');
  }
  clearOffline(): Promise<RpcResult<OfflineSessionStatus>> {
    return this.call('offline.clear');
  }

  // Accounts
  listAccounts(): Promise<RpcResult<{ accounts: AccountRecord[]; indexUnreadable: boolean }>> {
    return this.call('accounts.list');
  }
  importAccountFile(addAsNew: boolean, displayName = ''): Promise<RpcResult<{ cancelled?: boolean; account?: AccountRecord; deviceBound?: boolean; state?: string }>> {
    return this.call('accounts.import_file', { addAsNew, displayName });
  }
  importAccountText(text: string, addAsNew: boolean, displayName = ''): Promise<RpcResult<{ account?: AccountRecord; deviceBound?: boolean; state?: string }>> {
    return this.call('accounts.import_text', { text, addAsNew, displayName });
  }
  switchAccount(accountId: string, forceCancel = false): Promise<RpcResult<unknown>> {
    return this.call('accounts.switch', { accountId, forceCancel });
  }
  renameAccount(accountId: string, displayName: string): Promise<RpcResult<AccountRecord>> {
    return this.call('accounts.rename', { accountId, displayName });
  }
  deleteAccount(accountId: string, forceCancel = true): Promise<RpcResult<{ deleted: boolean }>> {
    return this.call('accounts.delete', { accountId, forceCancel });
  }
  clearAllAccounts(): Promise<RpcResult<{ cleared: boolean }>> {
    return this.call('accounts.clear_all');
  }
  verifyAccount(accountId: string): Promise<RpcResult<unknown>> {
    return this.call('accounts.verify', { accountId });
  }
  refreshActiveAccount(): Promise<RpcResult<unknown>> {
    return this.call('accounts.refresh');
  }
  clearAccountCache(accountId: string): Promise<RpcResult<{ cleared: boolean }>> {
    return this.call('accounts.clear_cache', { accountId });
  }

  // Models
  listModels(accountId = ''): Promise<RpcResult<ModelRecord[]>> {
    return this.call('models.list', { accountId });
  }
  setModelHidden(accountId: string, modelId: string, hidden: boolean): Promise<RpcResult<{ updated: boolean; models?: ModelRecord[] }>> {
    return this.call('models.set_hidden', { accountId, modelId, hidden });
  }
  resetModelStates(accountId: string, includeHidden: boolean): Promise<RpcResult<ModelRecord[]>> {
    return this.call('models.reset_states', { accountId, includeHidden });
  }

  // Queue & History & Errors & Diagnostics
  cancelActiveRequest(): Promise<RpcResult<{ cancelled: boolean }>> {
    return this.call('queue.cancel_active');
  }
  listHistory(limit = 50): Promise<RpcResult<RequestHistoryEntry[]>> {
    return this.call('history.list', { limit });
  }
  clearHistory(): Promise<RpcResult<{ cleared: boolean }>> {
    return this.call('history.clear');
  }
  explainError(code: string): Promise<RpcResult<ErrorExplanation>> {
    return this.call('errors.explain', { code });
  }
  getDiagnostics(): Promise<RpcResult<DiagnosticReport>> {
    return this.call('diagnostics.get');
  }
  saveDiagnostics(): Promise<RpcResult<{ path: string }>> {
    return this.call('diagnostics.save');
  }

  // Config
  updateListenPort(port: number): Promise<RpcResult<{ listen_port: number; base_url: string; reconfigure_client_hint?: boolean }>> {
    return this.call('config.update_port', { port });
  }
  updateScheduler(maxQueueSize: number, queueTimeoutSec: number): Promise<RpcResult<unknown>> {
    return this.call('config.update_scheduler', { maxQueueSize, queueTimeoutSec });
  }
  updateProxy(proxy: HostProxyPayload, forceCancel = false): Promise<RpcResult<{ proxy?: RedactedProxyConfig }>> {
    return this.call('config.update_proxy', { ...proxy, forceCancel });
  }
  testProxy(proxy: HostProxyPayload): Promise<RpcResult<{ ok?: boolean; message?: string; latency_ms?: number }>> {
    return this.call('config.test_proxy', { ...proxy });
  }
  resetProxy(): Promise<RpcResult<unknown>> {
    return this.call('config.reset_proxy');
  }
  updateBackground(settings: Pick<AppSettings, 'minimizeToTray' | 'closeToTray' | 'autoStartEnabled' | 'autoStartService'>): Promise<RpcResult<AppSettings>> {
    return this.call('config.update_background', settings);
  }

  // Updates
  getUpdateStatus(): Promise<RpcResult<UpdateStatusSnapshot>> {
    return this.call('update.status');
  }
  configureUpdates(channel: string, autoCheckEnabled: boolean, checkIntervalHours: number): Promise<RpcResult<unknown>> {
    return this.call('update.config', { channel, autoCheckEnabled, checkIntervalHours });
  }
  checkUpdates(channel: string): Promise<RpcResult<UpdateStatusSnapshot>> {
    return this.call('update.check', { channel });
  }
  downloadUpdate(url: string, assetName: string, expectedSha256: string): Promise<RpcResult<UpdateStatusSnapshot>> {
    return this.call('update.download', { url, assetName, expectedSha256 });
  }
  cancelUpdateDownload(): Promise<RpcResult<UpdateStatusSnapshot>> {
    return this.call('update.cancel');
  }
}

export const host = new WebViewHostBridge();

// Strictly gated preview-only handler (only active in standalone browser preview with ?preview=1;
// never used when hosted inside WebView2).
const previewState = {
  running: true,
  port: 41891,
  models: [
    {
      id: 'gemini-3.8-flash',
      display_name: 'Gemini 3.8 Flash',
      owned_by: 'google-aistudio',
      account_id: 'acct_demo01',
      capabilities: { streaming: true, tools: true, vision: true, thinking: true, structured_output: true },
      status: 'available',
      hidden: false,
    },
    {
      id: 'gemini-4-hydrogen',
      display_name: 'Gemini 4 Hydrogen',
      owned_by: 'google-aistudio',
      account_id: 'acct_demo01',
      capabilities: { streaming: true, tools: true, vision: true, thinking: true },
      status: 'available',
      hidden: false,
    },
    {
      id: 'gemini-2.5-pro',
      display_name: 'Gemini 2.5 Pro',
      owned_by: 'google-aistudio',
      account_id: 'acct_demo01',
      capabilities: { streaming: true, tools: true, vision: true, thinking: true },
      status: 'rate_limited',
      cooldown_until_ms: Date.now() + 42000,
      hidden: false,
    },
    {
      id: 'gemini-flash-latest',
      display_name: 'Gemini Flash Latest',
      owned_by: 'google-aistudio',
      account_id: 'acct_demo01',
      capabilities: { streaming: true, tools: true, json_mode: true },
      status: 'hidden',
      hidden: true,
    },
  ] as ModelRecord[],
};

async function previewHandle<T>(action: string, params?: Record<string, unknown>): Promise<RpcResult<T>> {
  const allowPreview = new URLSearchParams(window.location.search).get('preview') === '1';
  if (!allowPreview) {
    return { ok: false, error_code: 'host_unavailable', error: '未连接到 AIS Companion 本地桌面宿主。' };
  }
  if (action === 'host.bootstrap') {
    const payload: BootstrapPayload = {
      version: '0.5.5',
      serviceStatus: {
        state: previewState.running ? 'running' : 'stopped',
        service_state: previewState.running ? 'running' : 'stopped',
        listen_port: previewState.port,
        base_url: `http://127.0.0.1:${previewState.port}/v1`,
        mode: 'online',
        engine: 'mag-client-spidermonkey-fixture',
        uptime_ms: 4820000,
        account: {
          account_id: 'acct_demo01',
          display_name: '主工作台账户',
          state: 'online_ready',
          device_bound: true,
          model_count: 22,
          online: true,
        },
        queue: { running: 0, queued: 0, max_queue_size: 4, queue_timeout_ms: 60000, completed: 18, cancelled: 1 },
        proxy: { mode: 'system', scheme: 'http', host: '', port: 0, has_auth: false },
        recovery: { state: 'running', in_progress: false, network_available: true, last_outcome: 'recovered' },
        update: { state: 'up_to_date', channel: 'stable', auto_check_enabled: false, check_interval_hours: 24, current_version: '0.5.5' },
        latest_event_seq: 14,
        dropped_events: 0,
      },
      accounts: [
        {
          id: 'acct_demo01',
          displayName: '主工作台账户',
          createdAtMs: Date.now() - 86400000 * 3,
          lastUsedAtMs: Date.now() - 120000,
          lastVerifiedAtMs: Date.now() - 300000,
          state: 'online_ready',
          deviceBound: true,
          lastError: '',
          modelCount: 22,
          active: true,
        },
        {
          id: 'acct_demo02',
          displayName: '备用长效会话 (Firefox)',
          createdAtMs: Date.now() - 86400000 * 9,
          lastUsedAtMs: Date.now() - 3600000 * 12,
          lastVerifiedAtMs: Date.now() - 3600000 * 6,
          state: 'saved',
          deviceBound: false,
          lastError: '',
          modelCount: 19,
          active: false,
        },
      ],
      indexUnreadable: false,
      migrationError: '',
      appSettings: {
        listenPort: previewState.port,
        minimizeToTray: true,
        closeToTray: true,
        autoStartEnabled: false,
        autoStartService: true,
        queueMaxSize: 4,
        queueTimeoutSec: 60,
        updateChannel: 'stable',
        autoCheckUpdates: false,
        updateCheckIntervalHours: 24,
      },
      proxy: { mode: 'system', scheme: 'http', host: '', port: 0, has_auth: false },
      offlineSession: { state: 'cleared', expires_at_ms: 0 },
      diagnostics: {
        version: '0.5.5',
        core_version: '0.3.16',
        abi: 'amd64',
        mode: 'online',
        state: previewState.running ? 'running' : 'stopped',
        spidermonkey: 'v158.0.1-aistudio2api.2',
        request_path: 'mag-client-spidermonkey-online',
        successful: 18,
        failed: 1,
        cancelled: 1,
        active: false,
        last_error: '',
        cleanup: 'clean',
        account_state: 'online_ready',
        account_device_bound: true,
        online_models: 22,
        account_environment: {
          timezone: 'Asia/Tokyo',
          locale: 'ja-JP',
          timezone_source: 'egress',
          locale_source: 'egress',
        },
        health: {
          service_state: 'running',
          local_listener: 'ok',
          go_core: 'ok',
          control_channel: 'ok',
          upstream_network: 'assumed_ready',
          active_account_auth: 'online_ready',
          generation_runtime: 'healthy',
          upstream_verified_live: false,
          network_available: true,
          uptime_ms: 4820000,
          checked_at_ms: Date.now(),
        },
        memory: { go_heap_objects_bytes: 2740000, go_goroutines: 46, go_gc_cycles: 14 },
      },
    };
    return { ok: true, result: payload as T };
  }
  if (action === 'service.start') {
    previewState.running = true;
    return { ok: true, result: { state: 'running' } as T };
  }
  if (action === 'service.stop') {
    previewState.running = false;
    return { ok: true, result: { state: 'stopped' } as T };
  }
  if (action === 'models.list') {
    return { ok: true, result: previewState.models as T };
  }
  if (action === 'models.set_hidden') {
    const id = String(params?.modelId ?? '');
    const hidden = Boolean(params?.hidden);
    previewState.models = previewState.models.map((m) =>
      m.id === id ? { ...m, hidden, status: hidden ? 'hidden' : 'available' } : m
    );
    return { ok: true, result: { updated: true, models: previewState.models } as T };
  }
  if (action === 'history.list') {
    const entries: RequestHistoryEntry[] = [
      {
        request_id: 'req_9f2a',
        timestamp_ms: Date.now() - 48000,
        model_id: 'gemini-3.8-flash',
        request_type: 'stream',
        queue_wait_ms: 2,
        first_byte_ms: 612,
        total_ms: 3420,
        status: 'completed',
        finish_reason: 'stop',
        attempts: 1,
        retried: false,
        usage_source: 'upstream',
        prompt_tokens: 1840,
        completion_tokens: 412,
        total_tokens: 2252,
      },
      {
        request_id: 'req_8d11',
        timestamp_ms: Date.now() - 290000,
        model_id: 'gemini-4-hydrogen',
        request_type: 'stream',
        queue_wait_ms: 0,
        first_byte_ms: 1180,
        total_ms: 5240,
        status: 'completed',
        finish_reason: 'stop',
        attempts: 2,
        retried: true,
        raw_error_category: 'transient_permission_403',
        recovery_outcome: 'recovered',
        usage_source: 'upstream',
        prompt_tokens: 3120,
        completion_tokens: 685,
        total_tokens: 3805,
      },
    ];
    return { ok: true, result: entries as T };
  }
  if (action === 'service.health_check') {
    return {
      ok: true,
      result: {
        service_state: previewState.running ? 'running' : 'stopped',
        local_listener: previewState.running ? 'ok' : 'stopped',
        go_core: previewState.running ? 'ok' : 'stopped',
        control_channel: previewState.running ? 'ok' : 'stopped',
        upstream_network: 'assumed_ready',
        active_account_auth: 'online_ready',
        generation_runtime: 'healthy',
        upstream_verified_live: false,
        network_available: true,
        uptime_ms: 4820000,
        checked_at_ms: Date.now(),
      } as T,
    };
  }
  if (action === 'diagnostics.get') {
    const boot = await previewHandle<BootstrapPayload>('host.bootstrap');
    return { ok: true, result: boot.result?.diagnostics as T };
  }
  if (action === 'clipboard.copy_pairing_key') {
    return { ok: true, result: { copied: true, expiresInSec: 60 } as T };
  }
  if (action === 'pairing.get') {
    return { ok: true, result: { key: 'preview_only_redacted_token_placeholder' } as T };
  }
  return { ok: true, result: {} as T };
}
