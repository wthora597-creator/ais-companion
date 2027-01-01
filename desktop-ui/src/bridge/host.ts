import type {
  AccountRecord,
  AppSettings,
  BootstrapPayload,
  ControlEventMessage,
  DesktopKeepaliveSnapshot,
  DiagnosticReport,
  EngineStatusSnapshot,
  ErrorExplanation,
  HealthSnapshot,
  ModelRecord,
  OfflineSessionStatus,
  PluginKeepaliveSettings,
  RedactedProxyConfig,
  RequestHistoryEntry,
  RpcResult,
  UpdateStatusSnapshot,
} from './types';

declare global {
  interface Window {
    __AIS_PLUGIN_BASE__?: string;
    chrome?: {
      webview?: {
        postMessage: (msg: unknown) => void;
        addEventListener: (type: 'message', listener: (ev: { data: unknown }) => void) => void;
        removeEventListener: (type: 'message', listener: (ev: { data: unknown }) => void) => void;
      };
    };
  }
}

export type HostKind = 'webview2' | 'st-server-plugin' | 'preview';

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

const MAX_ACCOUNT_FILE_BYTES = 262144; // 256 KiB
const PLUGIN_PATH_MARKER = '/api/plugins/ais-companion';

function detectHostKind(): HostKind {
  if (typeof window === 'undefined') return 'preview';
  if (window.chrome?.webview?.postMessage) return 'webview2';
  if (Boolean(window.__AIS_PLUGIN_BASE__) || window.location.pathname.includes(PLUGIN_PATH_MARKER)) {
    return 'st-server-plugin';
  }
  return 'preview';
}

function resolvePluginBase(): string {
  if (typeof window !== 'undefined') {
    const injected = typeof window.__AIS_PLUGIN_BASE__ === 'string' ? window.__AIS_PLUGIN_BASE__.trim() : '';
    if (injected) {
      return injected.replace(/\/+$/, '') || PLUGIN_PATH_MARKER;
    }
    const idx = window.location.pathname.indexOf(PLUGIN_PATH_MARKER);
    if (idx >= 0) {
      return window.location.pathname.slice(0, idx + PLUGIN_PATH_MARKER.length);
    }
  }
  return PLUGIN_PATH_MARKER;
}

function resolveCsrfUrl(pluginBase: string): string {
  const apiMarker = '/api/plugins/';
  const idx = pluginBase.indexOf(apiMarker);
  if (idx > 0) {
    return `${pluginBase.slice(0, idx)}/csrf-token`;
  }
  return '/csrf-token';
}

async function copyTextToClipboard(text: string): Promise<boolean> {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall through to execCommand fallback (e.g. non-HTTPS LAN origins on mobile).
    }
  }

  if (typeof document === 'undefined' || !document.body) {
    return false;
  }

  const ta = document.createElement('textarea');
  ta.value = text;
  ta.setAttribute('readonly', '');
  ta.style.position = 'fixed';
  ta.style.top = '-9999px';
  ta.style.left = '-9999px';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  try {
    ta.focus();
    ta.select();
    ta.setSelectionRange(0, text.length);
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    ta.remove();
  }
}

function readFileAsText(file: File): Promise<string> {
  if (typeof file.text === 'function') {
    return file.text();
  }
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(typeof reader.result === 'string' ? reader.result : '');
    reader.onerror = () => reject(reader.error ?? new Error('读取本地文件失败。'));
    reader.readAsText(file, 'utf-8');
  });
}

function normalizeRpcResponse<T>(raw: unknown, fallbackStatus?: number): RpcResult<T> {
  if (raw && typeof raw === 'object' && !Array.isArray(raw)) {
    const obj = raw as Record<string, unknown>;
    if ('ok' in obj) {
      return {
        ok: Boolean(obj.ok),
        result: obj.result as T | undefined,
        error_code: typeof obj.error_code === 'string' ? obj.error_code : undefined,
        error: typeof obj.error === 'string' ? obj.error : undefined,
        explanation: (obj.explanation as ErrorExplanation | null | undefined) ?? null,
      };
    }
    if (typeof obj.error === 'string') {
      return {
        ok: false,
        error_code: typeof obj.error_code === 'string' ? obj.error_code : fallbackStatus === 403 ? 'forbidden' : 'http_error',
        error: obj.error,
      };
    }
  }
  if (fallbackStatus === 403) {
    return {
      ok: false,
      error_code: 'forbidden',
      error: 'CSRF 校验失败或无管理员权限（HTTP 403），请刷新页面后重试。',
    };
  }
  return {
    ok: false,
    error_code: 'http_error',
    error: fallbackStatus ? `插件接口返回异常状态（HTTP ${fallbackStatus}）。` : '插件接口返回了无法解析的响应。',
  };
}

export class WebPluginBridge {
  private csrfToken: string | null = null;
  private csrfPromise: Promise<string> | null = null;
  private sse: EventSource | null = null;
  private sseAttached = false;
  private sseHadError = false;
  private reconnectTimer: number | null = null;
  private unloadBound = false;
  private emitFn: EventListenerFn | null = null;
  private hasListenersFn: (() => boolean) | null = null;
  private lastEndpoint = '';
  private clipClearTimer: number | null = null;

  get pluginBase(): string {
    return resolvePluginBase();
  }

  get csrfUrl(): string {
    return resolveCsrfUrl(this.pluginBase);
  }

  private async fetchCsrfToken(forceRefresh = false): Promise<string> {
    if (!forceRefresh && this.csrfToken) {
      return this.csrfToken;
    }
    if (!forceRefresh && this.csrfPromise) {
      return this.csrfPromise;
    }

    const req = (async () => {
      try {
        const res = await fetch(this.csrfUrl, {
          method: 'GET',
          credentials: 'same-origin',
          cache: 'no-store',
        });
        if (!res.ok) {
          return '';
        }
        const data = (await res.json()) as { token?: unknown } | null;
        const token = typeof data?.token === 'string' ? data.token.trim() : '';
        if (token) {
          this.csrfToken = token;
        }
        return token;
      } catch {
        return '';
      }
    })();

    this.csrfPromise = req;
    try {
      return await req;
    } finally {
      if (this.csrfPromise === req) {
        this.csrfPromise = null;
      }
    }
  }

  private captureEndpointFromResult(action: string, result: unknown): void {
    if (!result || typeof result !== 'object') return;
    const obj = result as Record<string, unknown>;
    if (action === 'host.bootstrap') {
      const svc = obj.serviceStatus as Record<string, unknown> | undefined;
      if (typeof svc?.base_url === 'string' && svc.base_url) {
        this.lastEndpoint = svc.base_url;
      }
    } else if (
      (action === 'service.status' || action === 'service.start' || action === 'config.update_port') &&
      typeof obj.base_url === 'string' &&
      obj.base_url
    ) {
      this.lastEndpoint = obj.base_url;
    }
  }

  private async postRpc<T>(
    action: string,
    params: Record<string, unknown> | undefined,
    timeoutMs: number
  ): Promise<RpcResult<T>> {
    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), timeoutMs);
    const rpcUrl = `${this.pluginBase}/rpc`;
    const bodyText = JSON.stringify({ action, params: params ?? {} });

    try {
      for (let attempt = 0; attempt < 2; attempt += 1) {
        const token = await this.fetchCsrfToken(attempt > 0);
        const headers: Record<string, string> = {
          'Content-Type': 'application/json',
        };
        if (token) {
          headers['X-CSRF-Token'] = token;
        }

        const res = await fetch(rpcUrl, {
          method: 'POST',
          credentials: 'same-origin',
          cache: 'no-store',
          headers,
          body: bodyText,
          signal: controller.signal,
        });

        // Review Focus #5: On HTTP 403 (stale/rotated ST CSRF token), invalidate cache,
        // re-fetch /csrf-token, and transparently retry ONCE.
        if (res.status === 403 && attempt === 0) {
          if (!token || this.csrfToken === token) {
            this.csrfToken = null;
          }
          continue;
        }

        let parsed: unknown = null;
        try {
          parsed = await res.json();
        } catch {
          parsed = null;
        }

        const normalized = normalizeRpcResponse<T>(parsed, res.status);
        if (normalized.ok) {
          this.captureEndpointFromResult(action, normalized.result);
        }
        return normalized;
      }

      return {
        ok: false,
        error_code: 'forbidden',
        error: 'CSRF 校验失败或无管理员权限（HTTP 403），请刷新页面后重试。',
      };
    } catch (err) {
      if (err instanceof DOMException && err.name === 'AbortError') {
        return {
          ok: false,
          error_code: 'request_timeout',
          error: '插件服务响应超时，请稍后重试。',
        };
      }
      return {
        ok: false,
        error_code: 'network_error',
        error: '无法连接 SillyTavern 插件服务，请确认服务端正在运行。',
      };
    } finally {
      window.clearTimeout(timer);
    }
  }

  private openEventSource(): void {
    if (typeof EventSource === 'undefined' || this.sse) return;
    const eventsUrl = `${this.pluginBase}/events`;
    const es = new EventSource(eventsUrl, { withCredentials: true });
    this.sse = es;

    es.onopen = () => {
      if (this.sseHadError) {
        this.sseHadError = false;
        this.emitFn?.({
          seq: 0,
          type: 'events_overflow',
          timestamp_ms: Date.now(),
          payload: { resync_required: true },
        });
      }
    };

    es.onerror = () => {
      this.sseHadError = true;
      if (es.readyState === EventSource.CLOSED) {
        es.close();
        if (this.sse === es) {
          this.sse = null;
        }
        if (this.reconnectTimer === null) {
          this.reconnectTimer = window.setTimeout(() => {
            this.reconnectTimer = null;
            if (this.sseAttached) {
              this.openEventSource();
            }
          }, 3000);
        }
      }
    };

    es.onmessage = (ev) => {
      if (typeof ev.data !== 'string' || !ev.data) return;
      try {
        const evt = JSON.parse(ev.data) as ControlEventMessage;
        if (evt && typeof evt === 'object' && typeof evt.type === 'string') {
          const payload = evt.payload as Record<string, unknown> | null;
          if (payload && typeof payload.base_url === 'string' && payload.base_url) {
            this.lastEndpoint = payload.base_url;
          }
          this.emitFn?.(evt);
        }
      } catch {
        // Ignore malformed SSE frames.
      }
    };
  }

  dispose(): void {
    this.sseAttached = false;
    if (this.reconnectTimer !== null) {
      window.clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.clipClearTimer !== null) {
      window.clearTimeout(this.clipClearTimer);
      this.clipClearTimer = null;
    }
    if (this.sse) {
      this.sse.close();
      this.sse = null;
    }
  }

  ensureAttached(emit: EventListenerFn, hasListeners?: () => boolean): void {
    this.emitFn = emit;
    if (hasListeners) {
      this.hasListenersFn = hasListeners;
    }
    if (this.sseAttached) return;
    this.sseAttached = true;
    this.openEventSource();

    if (!this.unloadBound && typeof window !== 'undefined') {
      this.unloadBound = true;
      const closeStream = () => this.dispose();
      const onPageShow = (ev: Event) => {
        const persisted = Boolean((ev as PageTransitionEvent | undefined)?.persisted);
        if (!persisted || this.sseAttached || !this.emitFn) return;
        if (this.hasListenersFn && !this.hasListenersFn()) return;
        this.sseHadError = true;
        this.ensureAttached(this.emitFn, this.hasListenersFn ?? undefined);
      };
      window.addEventListener('beforeunload', closeStream);
      window.addEventListener('pagehide', closeStream);
      window.addEventListener('pageshow', onPageShow);
    }
  }

  private pickAndImportAccountFile<T>(
    params: Record<string, unknown> | undefined,
    timeoutMs: number
  ): Promise<RpcResult<T>> {
    if (typeof document === 'undefined' || !document.body) {
      return Promise.resolve({
        ok: false,
        error_code: 'unsupported',
        error: '当前浏览器环境不支持本地文件选择。',
      });
    }

    const addAsNew = params?.addAsNew === undefined ? true : Boolean(params.addAsNew);
    const displayName = typeof params?.displayName === 'string' ? params.displayName : '';

    return new Promise<RpcResult<T>>((resolve) => {
      const input = document.createElement('input');
      input.type = 'file';
      input.accept = '.json,.txt';
      input.style.position = 'fixed';
      input.style.left = '-9999px';
      input.style.opacity = '0';

      let settled = false;
      let focusTimer: number | null = null;

      const cleanup = () => {
        if (focusTimer !== null) {
          window.clearTimeout(focusTimer);
          focusTimer = null;
        }
        input.removeEventListener('change', onChange);
        input.removeEventListener('cancel', onCancel);
        window.removeEventListener('focus', onWindowFocus);
        input.remove();
      };

      const finish = (result: RpcResult<T>) => {
        if (settled) return;
        settled = true;
        cleanup();
        resolve(result);
      };

      const onCancel = () => {
        finish({ ok: true, result: { cancelled: true } as T });
      };

      const onWindowFocus = () => {
        if (settled) return;
        if (focusTimer !== null) window.clearTimeout(focusTimer);
        focusTimer = window.setTimeout(() => {
          if (settled) return;
          if (!input.files || input.files.length === 0) {
            finish({ ok: true, result: { cancelled: true } as T });
          }
        }, 500);
      };

      const onChange = () => {
        if (settled) return;
        const file = input.files?.[0];
        if (!file) {
          finish({ ok: true, result: { cancelled: true } as T });
          return;
        }
        if (file.size === 0) {
          finish({
            ok: false,
            error_code: 'invalid_input',
            error: '所选文件为空，请选择有效的 Cookie 或会话 JSON 文件。',
          });
          return;
        }
        if (file.size > MAX_ACCOUNT_FILE_BYTES) {
          finish({
            ok: false,
            error_code: 'invalid_input',
            error: '所选文件超过 256 KiB 安全上限，请确认选择的是 Cookie 或会话导出文件。',
          });
          return;
        }

        settled = true;
        cleanup();
        void readFileAsText(file)
          .then((text) =>
            this.postRpc<T>(
              'accounts.import_text',
              { text, addAsNew, displayName },
              timeoutMs
            )
          )
          .then(resolve)
          .catch(() =>
            resolve({
              ok: false,
              error_code: 'invalid_input',
              error: '读取所选会话文件失败，请确认文件为 UTF-8 文本格式。',
            })
          );
      };

      input.addEventListener('change', onChange);
      input.addEventListener('cancel', onCancel);
      window.addEventListener('focus', onWindowFocus);
      document.body.appendChild(input);
      input.click();
    });
  }

  private async handleCopyEndpoint<T>(timeoutMs: number): Promise<RpcResult<T>> {
    let endpoint = this.lastEndpoint;
    if (!endpoint) {
      const statusRes = await this.postRpc<BootstrapPayload['serviceStatus']>('service.status', {}, timeoutMs);
      endpoint = statusRes.result?.base_url || '';
      if (endpoint) {
        this.lastEndpoint = endpoint;
      }
    }
    if (!endpoint) {
      return {
        ok: false,
        error_code: 'service_not_running',
        error: '无法读取本地 API 端点地址。',
      };
    }
    const copied = await copyTextToClipboard(endpoint);
    if (!copied) {
      return {
        ok: false,
        error_code: 'clipboard_error',
        error: '浏览器拒绝写入剪贴板，请手动选中端点地址复制。',
      };
    }
    return { ok: true, result: { copied: true } as T };
  }

  private async handleCopyPairingKey<T>(timeoutMs: number): Promise<RpcResult<T>> {
    const keyRes = await this.postRpc<{ key: string }>('pairing.get', {}, timeoutMs);
    const secret = keyRes.result?.key || '';
    if (!keyRes.ok || !secret) {
      return {
        ok: false,
        error_code: keyRes.error_code || 'runtime_error',
        error: keyRes.error || '无法读取配对密钥。',
        explanation: keyRes.explanation ?? null,
      };
    }

    const copied = await copyTextToClipboard(secret);
    if (!copied) {
      return {
        ok: false,
        error_code: 'clipboard_error',
        error: '浏览器拒绝自动复制，请点击显示按钮后手动复制配对密钥。',
      };
    }

    if (this.clipClearTimer !== null) {
      window.clearTimeout(this.clipClearTimer);
      this.clipClearTimer = null;
    }
    const copiedSecret = secret;
    this.clipClearTimer = window.setTimeout(() => {
      this.clipClearTimer = null;
      if (typeof document === 'undefined' || !document.hasFocus()) return;
      if (!navigator.clipboard?.readText || !navigator.clipboard?.writeText) return;
      void navigator.clipboard
        .readText()
        .then((current) => {
          if (current === copiedSecret) {
            return navigator.clipboard.writeText('');
          }
          return undefined;
        })
        .catch(() => {
          // Silently ignore clipboard read/write permission errors in browser environments.
        });
    }, 60000);

    return { ok: true, result: { copied: true, expiresInSec: 60 } as T };
  }

  private handleSaveDiagnostics<T>(): RpcResult<T> {
    if (typeof document === 'undefined' || !document.body) {
      return {
        ok: false,
        error_code: 'unsupported',
        error: '当前浏览器环境不支持触发文件下载。',
      };
    }
    const downloadUrl = `${this.pluginBase}/diagnostics/download`;
    const anchor = document.createElement('a');
    anchor.href = downloadUrl;
    anchor.setAttribute('download', '');
    anchor.style.display = 'none';
    document.body.appendChild(anchor);
    try {
      anchor.click();
    } finally {
      anchor.remove();
    }
    return {
      ok: true,
      result: { path: '浏览器已开始下载脱敏诊断 JSON' } as T,
    };
  }

  private handleOpenExternal<T>(params: Record<string, unknown> | undefined): RpcResult<T> {
    const rawUrl = typeof params?.url === 'string' ? params.url.trim() : '';
    try {
      const parsed = new URL(rawUrl);
      if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
        return {
          ok: false,
          error_code: 'invalid_input',
          error: '仅允许打开 http:// 或 https:// 链接。',
        };
      }
      window.open(parsed.toString(), '_blank', 'noopener,noreferrer');
      return { ok: true, result: { opened: true } as T };
    } catch {
      return {
        ok: false,
        error_code: 'invalid_input',
        error: '无效的外部链接地址。',
      };
    }
  }

  call<T = unknown>(action: string, params?: Record<string, unknown>, timeoutMs = 100000): Promise<RpcResult<T>> {
    // Keep file picker synchronous within click gesture before any await.
    if (action === 'accounts.import_file') {
      return this.pickAndImportAccountFile<T>(params, timeoutMs);
    }
    if (action === 'clipboard.copy_endpoint') {
      return this.handleCopyEndpoint<T>(timeoutMs);
    }
    if (action === 'clipboard.copy_pairing_key') {
      return this.handleCopyPairingKey<T>(timeoutMs);
    }
    if (action === 'diagnostics.save') {
      return Promise.resolve(this.handleSaveDiagnostics<T>());
    }
    if (action === 'shell.open_url') {
      return Promise.resolve(this.handleOpenExternal<T>(params));
    }
    if (action === 'shell.open_diagnostics_dir') {
      return Promise.resolve({
        ok: false,
        error_code: 'unsupported',
        error: 'ST 服务端插件模式不支持直接打开服务端本地文件夹。',
      });
    }
    return this.postRpc<T>(action, params, timeoutMs);
  }
}

class WebViewHostBridge {
  private reqId = 0;
  private pending = new Map<string, { resolve: (r: RpcResult<unknown>) => void; timer: number }>();
  private listeners = new Set<EventListenerFn>();
  private attached = false;
  private webPlugin = new WebPluginBridge();

  get hostKind(): HostKind {
    return detectHostKind();
  }

  get isNative(): boolean {
    return this.hostKind === 'webview2';
  }

  get isServerPlugin(): boolean {
    return this.hostKind === 'st-server-plugin';
  }

  syncNativeTheme(resolved: 'dark' | 'light', preference: 'system' | 'dark' | 'light'): void {
    if (!this.isNative || !window.chrome?.webview) return;
    try {
      window.chrome.webview.postMessage(
        JSON.stringify({
          id: 'theme_sync',
          action: 'ui.theme_changed',
          params: { resolved, preference },
        })
      );
    } catch {
      /* ignore native bridge errors during unload */
    }
  }

  private emitToListeners(evt: ControlEventMessage): void {
    for (const fn of this.listeners) {
      try {
        fn(evt);
      } catch {
        /* isolate subscriber errors */
      }
    }
  }

  private ensureAttached(): void {
    if (this.hostKind === 'st-server-plugin') {
      this.webPlugin.ensureAttached(
        (evt) => this.emitToListeners(evt),
        () => this.listeners.size > 0
      );
      return;
    }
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
        this.emitToListeners(evt);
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
    const kind = this.hostKind;
    if (kind === 'st-server-plugin') {
      this.ensureAttached();
      return this.webPlugin.call<T>(action, params, timeoutMs);
    }
    if (kind !== 'webview2') {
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
  importAccountFile(
    addAsNew: boolean,
    displayName = ''
  ): Promise<
    RpcResult<{
      cancelled?: boolean;
      account?: AccountRecord;
      accounts?: AccountRecord[];
      importedCount?: number;
      updatedCount?: number;
      totalSplitCount?: number;
      skipped403?: number;
      deviceBound?: boolean;
      state?: string;
    }>
  > {
    return this.call('accounts.import_file', { addAsNew, displayName });
  }
  importAccountText(
    text: string,
    addAsNew: boolean,
    displayName = ''
  ): Promise<
    RpcResult<{
      account?: AccountRecord;
      accounts?: AccountRecord[];
      importedCount?: number;
      updatedCount?: number;
      totalSplitCount?: number;
      skipped403?: number;
      deviceBound?: boolean;
      state?: string;
    }>
  > {
    return this.call('accounts.import_text', { text, addAsNew, displayName });
  }
  switchAccount(accountId: string, forceCancel = false): Promise<RpcResult<unknown>> {
    return this.call('accounts.switch', { accountId, forceCancel });
  }
  setAccountEnabled(
    accountId: string,
    enabled: boolean,
    forceCancel = true
  ): Promise<
    RpcResult<{
      account?: AccountRecord;
      activeAccountId?: string;
      switchedToNext?: boolean;
      allDisabled?: boolean;
    }>
  > {
    return this.call('accounts.set_enabled', { accountId, enabled, forceCancel });
  }
  batchSetAccountsEnabled(
    enabled: boolean,
    forceCancel = true
  ): Promise<RpcResult<{ enabled?: boolean; activeAccountId?: string; count?: number }>> {
    return this.call('accounts.batch_set_enabled', { enabled, forceCancel });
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
  updatePluginKeepalive(patch: Partial<PluginKeepaliveSettings>): Promise<RpcResult<PluginKeepaliveSettings>> {
    return this.call('config.update_plugin_keepalive', patch as Record<string, unknown>);
  }

  // Engine Management (ST Server Plugin)
  getEngineStatus(): Promise<RpcResult<EngineStatusSnapshot>> {
    return this.call('engine.status');
  }
  downloadEngine(): Promise<RpcResult<EngineStatusSnapshot>> {
    return this.call('engine.download', {}, 600000);
  }
  cancelEngineDownload(): Promise<RpcResult<{ cancelled: boolean }>> {
    return this.call('engine.cancel_download');
  }
  rescanEngine(): Promise<RpcResult<EngineStatusSnapshot>> {
    return this.call('engine.rescan');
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

  // Browser Extension Keepalive (Windows x64 Desktop Only)
  getKeepaliveStatus(): Promise<RpcResult<DesktopKeepaliveSnapshot>> {
    return this.call('keepalive.status');
  }
  updateKeepaliveConfig(params: {
    enabled: boolean;
    syncIntervalMinutes: number;
    autoLaunchBrowserOnStartup: boolean;
    autoLaunchProfileKeys: string[];
    autoSwitchOnQuota: boolean;
  }): Promise<RpcResult<DesktopKeepaliveSnapshot>> {
    return this.call('keepalive.update_config', params as Record<string, unknown>);
  }
  triggerExtensionRefresh(): Promise<
    RpcResult<{ ok?: boolean; updated_count?: number; changed?: boolean; needs_login?: boolean; error?: string }>
  > {
    return this.call('keepalive.trigger_refresh');
  }
  triggerExtensionImport(): Promise<
    RpcResult<{ ok?: boolean; updated_count?: number; needs_login?: boolean; error?: string }>
  > {
    return this.call('keepalive.trigger_import');
  }
  launchKeepaliveBrowsers(openAiStudioPage = false): Promise<
    RpcResult<{ ok?: boolean; launched?: string[]; alreadyOpen?: string[]; errors?: string[] }>
  > {
    return this.call('keepalive.launch_browsers', { openAiStudioPage });
  }
  openExtensionGuide(browser: 'firefox' | 'chrome-edge'): Promise<
    RpcResult<{ ok?: boolean; browser?: string; directory?: string; xpiPath?: string; clipboardText?: string }>
  > {
    return this.call('keepalive.open_guide', { browser });
  }
}

export const host = new WebViewHostBridge();

// Strictly gated preview-only handler (only active in standalone browser preview with ?preview=1;
// never used when hosted inside WebView2 or ST Server Plugin).
const previewState = {
  running: true,
  port: 41891,
  engineInstalled: false,
  keepalive: {
    autoStartService: true,
    lazyWakeEnabled: true,
    idleSleepMinutes: 15,
    wakeLockMode: 'auto',
    wakeLockStatus: {
      supported: false,
      mode: 'auto',
      held: false,
      activeRequests: 0,
    },
  } as PluginKeepaliveSettings,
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

function buildPreviewEngineStatus(): EngineStatusSnapshot {
  return {
    platformId: 'android-arm64',
    supported: true,
    installed: previewState.engineInstalled,
    source: previewState.engineInstalled ? 'data_bin' : 'none',
    binaryPath: previewState.engineInstalled ? '/data/data/com.termux/files/home/.ais-companion/bin/ais-service' : '',
    expectedBinaryName: 'ais-service',
    manualBinDir: '/data/data/com.termux/files/home/.ais-companion/bin',
    version: '1.3.0',
    releaseTag: 'v1.3.0',
    assetName: 'ais-service-android-arm64.gz',
    downloadState: previewState.engineInstalled ? 'ready' : 'idle',
    bytesDownloaded: 0,
    totalBytes: 0,
    progressPercent: previewState.engineInstalled ? 100 : 0,
    verifiedSha256: '',
    errorCode: '',
    error: '',
  };
}

async function previewHandle<T>(action: string, params?: Record<string, unknown>): Promise<RpcResult<T>> {
  const search = new URLSearchParams(window.location.search);
  const allowPreview = search.get('preview') === '1';
  if (!allowPreview) {
    return { ok: false, error_code: 'host_unavailable', error: '未连接到 AIS Companion 本地桌面宿主。' };
  }
  const previewPluginMode = search.get('host') === 'plugin';
  if (action === 'host.bootstrap') {
    const payload: BootstrapPayload = {
      version: '1.3.0',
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
        update: { state: 'up_to_date', channel: 'stable', auto_check_enabled: false, check_interval_hours: 24, current_version: '1.0.0' },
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
        minimizeToTray: !previewPluginMode,
        closeToTray: !previewPluginMode,
        autoStartEnabled: false,
        autoStartService: previewState.keepalive.autoStartService,
        queueMaxSize: 4,
        queueTimeoutSec: 60,
        updateChannel: 'stable',
        autoCheckUpdates: false,
        updateCheckIntervalHours: 24,
      },
      proxy: { mode: 'system', scheme: 'http', host: '', port: 0, has_auth: false },
      offlineSession: { state: 'cleared', expires_at_ms: 0 },
      diagnostics: {
        version: '1.3.0',
        core_version: '0.3.16',
        abi: previewPluginMode ? 'arm64' : 'amd64',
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
      ...(previewPluginMode
        ? {
            hostCapabilities: {
              kind: 'st-server-plugin' as const,
              platformId: 'android-arm64',
              osLabel: 'Android / Termux (arm64)',
              isTermux: true,
              wakeLockSupported: false,
              supportsTray: false,
              supportsAutoLaunch: false,
              supportsAppUpdater: false,
              supportsOpenDiagnosticsDir: false,
              gatewayListening: true,
              gatewayError: null,
              engine: buildPreviewEngineStatus(),
              keepalive: { ...previewState.keepalive },
            },
          }
        : {}),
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
  if (action === 'engine.status' || action === 'engine.rescan') {
    return { ok: true, result: buildPreviewEngineStatus() as T };
  }
  if (action === 'engine.download') {
    previewState.engineInstalled = true;
    return { ok: true, result: buildPreviewEngineStatus() as T };
  }
  if (action === 'engine.cancel_download') {
    return { ok: true, result: { cancelled: false } as T };
  }
  if (action === 'config.update_plugin_keepalive') {
    previewState.keepalive = {
      ...previewState.keepalive,
      ...(params as Partial<PluginKeepaliveSettings>),
    };
    return { ok: true, result: { ...previewState.keepalive } as T };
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
