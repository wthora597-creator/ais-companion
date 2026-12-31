'use strict';

/**
 * AIS Companion Browser Keepalive Extension (v1.3.0)
 * Zero-tab session ticket renewal, multi-store account discovery, and local loopback sync.
 */

const EXTENSION_VERSION = '1.3.0';
const DEFAULT_PORT = 41891;
const DEFAULT_ENDPOINT = `http://127.0.0.1:${DEFAULT_PORT}`;
const STORAGE_KEY = 'ais_companion_keepalive_state_v1';
const ALARM_WATCHDOG = 'ais-companion:watchdog';
const ALARM_RENEW = 'ais-companion:silent-renew';

const DEFAULT_INTERVAL_MIN = 30;
const MIN_INTERVAL_MIN = 5;
const MAX_INTERVAL_MIN = 240;
const LONG_POLL_TIMEOUT_SEC = 25;
const PASSIVE_DEBOUNCE_MS = 4_000;
const PASSIVE_COOLDOWN_MS = 60_000;

const AI_STUDIO_SILENT_URL = 'https://aistudio.google.com/prompts/new_chat?temporary=true';
const OGS_ACCOUNT_WIDGET_URL = 'https://ogs.google.com/u/0/widget/account';

const CORE_AUTH_NAMES = new Set(['SAPISID', '__Secure-1PSID', 'SID']);
const WATCHED_COOKIE_ORDER = [
  'SID', 'SAPISID', '__Secure-1PSID', '__Secure-3PSID',
  '__Secure-1PSIDTS', '__Secure-3PSIDTS', 'SIDCC', '__Secure-1PSIDCC', '__Secure-3PSIDCC',
];
const WATCHED_COOKIE_NAMES = new Set(WATCHED_COOKIE_ORDER);

const ext = globalThis.browser ?? globalThis.chrome;
const msgBus = (globalThis.chrome ?? globalThis.browser).runtime.onMessage;
const BROWSER_IDENTITY = detectBrowserIdentity();

const state = {
  hydrated: false, instanceId: '', endpoint: DEFAULT_ENDPOINT,
  enabled: true, intervalMinutes: DEFAULT_INTERVAL_MIN, connected: false,
  lastSeenAt: 0, lastSyncAt: 0, lastSyncOk: false, lastSyncSummary: '', lastError: '',
  lastPassiveSyncAt: 0, lastPassiveFingerprint: '', unmatchedCoreAnchor: '',
};

let hydratePromise = null;
let syncChain = Promise.resolve();
let passiveTimerId = null;
let pollLoopRunning = false;
let pollAbortCtrl = null;
let pollRestartRequested = false;

function detectBrowserIdentity() {
  const base = String(ext?.runtime?.getURL?.('') ?? '').toLowerCase();
  const ua = String(globalThis.navigator?.userAgent ?? '');
  if (base.startsWith('moz-extension:') || /Firefox\//i.test(ua)) {
    const v = /Firefox\/(\d+)/i.exec(ua)?.[1];
    return { hint: 'firefox', label: v ? `Firefox ${v}` : 'Mozilla Firefox' };
  }
  if (/Edg\//i.test(ua)) {
    const v = /Edg\/(\d+)/i.exec(ua)?.[1];
    return { hint: 'edge', label: v ? `Edge ${v}` : 'Microsoft Edge' };
  }
  const v = /Chrome\/(\d+)/i.exec(ua)?.[1];
  return { hint: 'chrome', label: v ? `Chrome ${v}` : 'Google Chrome' };
}

function generateInstanceId() {
  const buf = new Uint8Array(8);
  globalThis.crypto.getRandomValues(buf);
  return `br_${Array.from(buf, (b) => b.toString(16).padStart(2, '0')).join('')}`;
}

function clampInterval(val) {
  const n = Number.parseInt(String(val ?? ''), 10);
  return Number.isFinite(n) ? Math.min(MAX_INTERVAL_MIN, Math.max(MIN_INTERVAL_MIN, n)) : DEFAULT_INTERVAL_MIN;
}

function parseLoopbackEndpoint(rawInput) {
  const text = String(rawInput ?? '').trim();
  if (!text) return null;
  try {
    const url = new URL(text);
    if (url.protocol !== 'http:' || url.username || url.password) return null;
    const host = url.hostname.toLowerCase();
    if (host !== '127.0.0.1' && host !== 'localhost' && host !== '[::1]') return null;
    const port = url.port ? Number(url.port) : 80;
    return Number.isInteger(port) && port >= 1 && port <= 65535 ? url.origin : null;
  } catch {
    return null;
  }
}

function extractEndpointPort(endpointUrl) {
  try {
    const p = Number(new URL(endpointUrl).port);
    return Number.isInteger(p) && p > 0 ? p : DEFAULT_PORT;
  } catch {
    return DEFAULT_PORT;
  }
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

function markOnline() {
  const now = Date.now();
  state.connected = true;
  state.lastSeenAt = now;
  state.lastError = '';
  return now;
}

async function ensureHydrated() {
  if (state.hydrated) return;
  if (hydratePromise) return hydratePromise;
  hydratePromise = (async () => {
    try {
      const saved = (await ext.storage.local.get(STORAGE_KEY))?.[STORAGE_KEY];
      if (saved && typeof saved === 'object') {
        state.endpoint = parseLoopbackEndpoint(saved.endpoint) ?? DEFAULT_ENDPOINT;
        if (typeof saved.instanceId === 'string' && saved.instanceId.startsWith('br_')) {
          state.instanceId = saved.instanceId.slice(0, 48);
        }
        if (typeof saved.enabled === 'boolean') state.enabled = saved.enabled;
        if (saved.intervalMinutes !== undefined) state.intervalMinutes = clampInterval(saved.intervalMinutes);
        if (typeof saved.lastSyncAt === 'number') state.lastSyncAt = saved.lastSyncAt;
        if (typeof saved.lastPassiveSyncAt === 'number') state.lastPassiveSyncAt = saved.lastPassiveSyncAt;
        if (typeof saved.lastSyncOk === 'boolean') state.lastSyncOk = saved.lastSyncOk;
      }
      if (!state.instanceId) state.instanceId = generateInstanceId();
      // Overwrite the whole v1 record before networking, also when offline.
      await persistState();
      state.hydrated = true;
    } catch {
      throw new Error('扩展存储不可用，已暂停同步。请检查浏览器存储权限后重试。');
    }
  })();
  try {
    await hydratePromise;
  } finally {
    hydratePromise = null;
  }
}

async function persistState() {
  // Only persist typed settings and counters. Cookie comparisons and server
  // messages must stay in worker memory, including unmatched sessions.
  const { instanceId, endpoint, enabled, intervalMinutes, lastSyncAt, lastSyncOk, lastPassiveSyncAt } = state;
  await ext.storage.local.set({
    [STORAGE_KEY]: { instanceId, endpoint, enabled, intervalMinutes, lastSyncAt, lastSyncOk, lastPassiveSyncAt },
  });
}

async function requestLoopback(path, { method = 'GET', body, timeoutMs = 15_000, externalSignal } = {}) {
  const origin = parseLoopbackEndpoint(state.endpoint);
  if (!origin) throw new Error('回环地址不合法，仅允许 http://127.0.0.1、localhost 或 [::1]');
  const ctrl = new AbortController();
  const abortLink = () => ctrl.abort();
  if (externalSignal?.aborted) ctrl.abort();
  else externalSignal?.addEventListener('abort', abortLink, { once: true });
  const timer = setTimeout(() => ctrl.abort(), timeoutMs);
  try {
    const headers = { 'X-AIS-Extension': '1' };
    const init = { method, headers, cache: 'no-store', credentials: 'omit', redirect: 'error', signal: ctrl.signal };
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
      init.body = JSON.stringify(body);
    }
    const res = await fetch(`${origin}${path}`, init);
    const data = await res.json().catch(() => null);
    if (!res.ok) throw new Error(data?.error?.message || data?.message || `HTTP ${res.status}`);
    return data ?? {};
  } finally {
    clearTimeout(timer);
    externalSignal?.removeEventListener('abort', abortLink);
  }
}

async function scheduleKeepaliveAlarms() {
  try {
    const wd = await ext.alarms.get(ALARM_WATCHDOG);
    if (!wd || wd.periodInMinutes !== 1) ext.alarms.create(ALARM_WATCHDOG, { periodInMinutes: 1 });
    if (!state.enabled) {
      await ext.alarms.clear(ALARM_RENEW);
      return;
    }
    const period = clampInterval(state.intervalMinutes);
    const cur = await ext.alarms.get(ALARM_RENEW);
    if (!cur || Math.round(cur.periodInMinutes || 0) !== period) {
      ext.alarms.create(ALARM_RENEW, { periodInMinutes: period });
    }
  } catch { /* non-fatal */ }
}

async function fetchRemoteConfig() {
  await ensureHydrated();
  const data = await requestLoopback('/companion/extension/config', { timeoutMs: 8_000 });
  markOnline();
  if (data?.config && typeof data.config === 'object') {
    if (typeof data.config.enabled === 'boolean') state.enabled = data.config.enabled;
    if (data.config.extension_interval_minutes !== undefined) {
      state.intervalMinutes = clampInterval(data.config.extension_interval_minutes);
    }
  }
  await persistState();
  await scheduleKeepaliveAlarms();
  return data;
}

const isGoogleDomain = (d) => {
  const clean = String(d ?? '').trim().toLowerCase().replace(/^\./, '');
  return clean === 'google.com' || clean === 'aistudio.google.com';
};

const isIncognitoStore = (storeId) => {
  const id = String(storeId ?? '').toLowerCase();
  return id ? (BROWSER_IDENTITY.hint === 'firefox' ? id.includes('private') : id !== '0') : false;
};

async function listNonIncognitoStoreIds() {
  const ordered = [BROWSER_IDENTITY.hint === 'firefox' ? 'firefox-default' : '0'];
  try {
    for (const st of (await ext.cookies.getAllCookieStores()) ?? []) {
      const id = String(st?.id ?? '').trim();
      if (id && !isIncognitoStore(id) && !ordered.includes(id)) ordered.push(id);
    }
  } catch { /* keep default store */ }
  return ordered;
}

function formatCookieItem(c) {
  const item = {
    domain: c.domain, hostOnly: Boolean(c.hostOnly), httpOnly: Boolean(c.httpOnly),
    name: c.name, path: c.path || '/', secure: Boolean(c.secure),
    session: Boolean(c.session), storeId: c.storeId || '', value: c.value,
  };
  if (typeof c.expirationDate === 'number' && Number.isFinite(c.expirationDate)) {
    item.expirationDate = c.expirationDate;
  }
  return item;
}

async function collectStoreGoogleCookies(storeId) {
  const raw = await ext.cookies.getAll({ domain: 'google.com', storeId }).catch(
    () => [],
  );
  return (raw ?? [])
    .filter((c) => c?.name && c?.value && isGoogleDomain(c.domain) && !(c.storeId && isIncognitoStore(c.storeId)))
    .map(formatCookieItem);
}

const hasCoreAuth = (cookies) => cookies.some((c) => CORE_AUTH_NAMES.has(c.name) && String(c.value).trim() !== '');

function computeCoreAnchor(cookies) {
  const map = new Map();
  for (const c of cookies) if (!map.has(c.name) && c.value) map.set(c.name, c.value);
  const s = map.get('SAPISID') || '', sid = map.get('SID') || '', psid = map.get('__Secure-1PSID') || '';
  return s || sid || psid ? `SAPISID=${s}|SID=${sid}|1PSID=${psid}` : '';
}

function computeRotatingFingerprint(cookies) {
  const map = new Map();
  for (const c of cookies) if (WATCHED_COOKIE_NAMES.has(c.name) && !map.has(c.name)) map.set(c.name, c.value);
  return WATCHED_COOKIE_ORDER.map((k) => `${k}:${map.get(k) || ''}`).join('|');
}

const isLoginRedirect = (u) => /servicelogin|accounts\.google\.com|\/welcome(?:[/?#]|$)/i.test(String(u ?? ''));

async function performSilentStudioTouch() {
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), 14_000);
  try {
    const res = await fetch(AI_STUDIO_SILENT_URL, {
      method: 'GET', credentials: 'include', cache: 'no-store', redirect: 'manual', signal: ctrl.signal,
    });
    if (res.status === 401) return { redirectedToLogin: true };
    const loc = res.headers?.get?.('location') || '';
    if (loc && isLoginRedirect(loc)) return { redirectedToLogin: true };
    if (res.type === 'opaqueredirect' && !loc) {
      const follow = await fetch(AI_STUDIO_SILENT_URL, {
        method: 'GET', credentials: 'include', cache: 'no-store', redirect: 'follow', signal: ctrl.signal,
      }).catch(() => null);
      if (follow?.url && isLoginRedirect(follow.url)) return { redirectedToLogin: true };
      return { redirectedToLogin: false, networkDegraded: !follow?.ok };
    }
    return { redirectedToLogin: false, networkDegraded: res.type !== 'opaqueredirect' && !res.ok };
  } catch {
    return { redirectedToLogin: false, networkDegraded: true };
  } finally {
    clearTimeout(timer);
  }
}

async function reportLoggedOut(requestId) {
  const message = 'Google 会话未登录';
  state.lastSyncOk = false;
  state.lastSyncSummary = message;
  await persistState();
  await requestLoopback('/companion/extension/report', {
    method: 'POST', timeoutMs: 10_000,
    body: { request_id: requestId || '', ok: false, logged_in: false, message },
  }).catch(() => {});
  return { ok: false, loggedIn: false, updatedCount: 0, message };
}

function enqueueSerial(fn) {
  const next = syncChain.then(fn, fn);
  syncChain = next.catch(() => {});
  return next;
}

function executeCookieSync({ silentFetch = false, reason = 'poll', requestId = '', passive = false } = {}) {
  return enqueueSerial(async () => {
    await ensureHydrated();
    if (silentFetch) {
      const result = await performSilentStudioTouch();
      if (result.redirectedToLogin) return reportLoggedOut(requestId);
      if (result.networkDegraded) throw new Error('无法确认 Google 会话续期，请检查网络后重试。');
    }

    const storeIds = await listNonIncognitoStoreIds();
    const cookies = await collectStoreGoogleCookies(storeIds[0]);
    if (!hasCoreAuth(cookies)) {
      if (silentFetch) return reportLoggedOut(requestId);
      if (passive) return { ok: false, skipped: true, message: '未检测到 Google 登录凭据' };
    }

    const anchor = computeCoreAnchor(cookies);
    const fingerprint = computeRotatingFingerprint(cookies);
    if (state.unmatchedCoreAnchor && state.unmatchedCoreAnchor !== anchor) state.unmatchedCoreAnchor = '';
    if (passive) {
      if (!anchor) return { ok: false, skipped: true };
      if (state.unmatchedCoreAnchor === anchor) return { ok: true, skipped: true, skippedUnmatched: true };
      if (state.lastPassiveFingerprint === fingerprint) return { ok: true, skipped: true };
    }

    const resp = await requestLoopback('/companion/extension/sync', {
      method: 'POST', timeoutMs: 20_000,
      body: {
        cookies, reason: reason || 'poll', request_id: requestId || '',
        extension_version: EXTENSION_VERSION, browser_hint: BROWSER_IDENTITY.hint,
        instance_id: state.instanceId, browser_label: BROWSER_IDENTITY.label,
      },
    });

    const now = markOnline();
    if (resp?.ok) state.lastPassiveFingerprint = fingerprint;
    if (passive) state.lastPassiveSyncAt = now;
    if (resp?.skipped_unmatched) {
      state.unmatchedCoreAnchor = anchor;
      state.lastSyncAt = now;
      state.lastSyncOk = true;
      state.lastSyncSummary = resp.message || '该浏览器账号尚未导入 AIS 本地伴侣';
    } else if (resp?.ok) {
      state.unmatchedCoreAnchor = '';
      state.lastSyncAt = now;
      state.lastSyncOk = true;
      state.lastSyncSummary = `已静默同步更新 ${Number(resp.updated_count ?? 0)} 个已保存账号`;
    } else {
      state.lastSyncOk = false;
      state.lastSyncSummary = resp?.message || '未检测到有效的 Google AI Studio 登录 Cookie';
    }
    await persistState();
    return {
      ok: Boolean(resp?.ok), loggedIn: hasCoreAuth(cookies),
      updatedCount: Number(resp?.updated_count ?? 0),
      skippedUnmatched: Boolean(resp?.skipped_unmatched), message: state.lastSyncSummary,
    };
  });
}

async function scrapeDefaultStoreEmailsMap() {
  const emailsMap = {};
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), 8_000);
  try {
    const res = await fetch(OGS_ACCOUNT_WIDGET_URL, {
      method: 'GET', credentials: 'include', cache: 'no-store', signal: ctrl.signal,
    });
    if (res.ok) {
      const html = await res.text();
      for (const [tag] of html.matchAll(/<[a-zA-Z0-9:-]+\b[^>]*>/g)) {
        if (!tag.includes('data-au') || !tag.includes('data-email')) continue;
        const au = /\bdata-au\s*=\s*["']?(\d+)["']?/i.exec(tag)?.[1];
        const email = /\bdata-email\s*=\s*["']([^"'<>]+)["']/i.exec(tag)?.[1]?.trim().toLowerCase();
        if (au !== undefined && email?.includes('@') && !emailsMap[au]) emailsMap[au] = email;
      }
    }
  } catch { /* best-effort OGS lookup */ } finally {
    clearTimeout(timer);
  }
  return emailsMap;
}

function executeImportAllStores({ requestId = '' } = {}) {
  return enqueueSerial(async () => {
    await ensureHydrated();
    const candidateIds = await listNonIncognitoStoreIds();
    const stores = [], storeIds = [];
    for (let i = 0; i < candidateIds.length; i += 1) {
      const jar = await collectStoreGoogleCookies(candidateIds[i]);
      if (i === 0 || jar.length > 0) {
        stores.push(jar);
        storeIds.push(candidateIds[i]);
      }
    }

    const emailsMap = stores[0]?.length ? await scrapeDefaultStoreEmailsMap() : {};
    const resp = await requestLoopback('/companion/extension/import-all', {
      method: 'POST', timeoutMs: 60_000,
      body: {
        stores, store_ids: storeIds, request_id: requestId || '',
        extension_version: EXTENSION_VERSION, browser_hint: BROWSER_IDENTITY.hint,
        instance_id: state.instanceId, browser_label: BROWSER_IDENTITY.label,
        emails_map: emailsMap, emails_map_store_index: 0,
      },
    });

    const now = markOnline();
    if (resp?.ok) {
      state.unmatchedCoreAnchor = '';
      state.lastPassiveFingerprint = '';
      state.lastSyncAt = now;
      state.lastSyncOk = true;
      state.lastSyncSummary = resp.message || `已识别并导入 ${resp.imported_count ?? 0} 个子账号`;
    } else {
      state.lastSyncOk = false;
      state.lastSyncSummary = resp?.message || '未读取到已登录的 Google AI Studio Cookie';
    }
    await persistState();
    return {
      ok: Boolean(resp?.ok), importedCount: Number(resp?.imported_count ?? 0),
      skipped403: Number(resp?.skipped_403 ?? 0), message: state.lastSyncSummary,
    };
  });
}

function schedulePassiveCookieSync() {
  if (passiveTimerId !== null) clearTimeout(passiveTimerId);
  const delay = Math.max(PASSIVE_DEBOUNCE_MS, PASSIVE_COOLDOWN_MS - (Date.now() - state.lastPassiveSyncAt));
  passiveTimerId = setTimeout(async () => {
    passiveTimerId = null;
    try { await ensureHydrated(); } catch { return; }
    if (state.enabled) {
      await executeCookieSync({ silentFetch: false, reason: 'cookie_onchanged', passive: true }).catch(() => {});
    }
  }, delay);
}

async function dispatchWaitCommand(cmd) {
  if (!cmd || typeof cmd !== 'object' || cmd.noop) return;
  if (cmd.config_updated) await fetchRemoteConfig().catch(() => {});
  if (cmd.refresh_requested && cmd.mode === 'import_all') {
    await executeImportAllStores({ requestId: cmd.request_id || '' });
  } else if (cmd.refresh_requested) {
    await executeCookieSync({
      silentFetch: Boolean(cmd.silent_fetch), reason: cmd.reason || 'poll', requestId: cmd.request_id || '',
    });
  }
}

async function ensureLongPollLoop() {
  if (pollLoopRunning) return;
  pollLoopRunning = true;
  let offlineStreak = 0;
  try {
    await ensureHydrated();
    while (true) {
      pollRestartRequested = false;
      pollAbortCtrl = new AbortController();
      const qs = new URLSearchParams({
        instance_id: state.instanceId, browser: BROWSER_IDENTITY.hint,
        browser_label: BROWSER_IDENTITY.label, version: EXTENSION_VERSION,
        timeout: String(LONG_POLL_TIMEOUT_SEC),
      });
      try {
        const wasOnline = state.connected;
        const cmd = await requestLoopback(`/companion/extension/wait?${qs.toString()}`, {
          timeoutMs: (LONG_POLL_TIMEOUT_SEC + 8) * 1_000, externalSignal: pollAbortCtrl.signal,
        });
        offlineStreak = 0;
        markOnline();
        if (!wasOnline) await fetchRemoteConfig().catch(() => {});
        await dispatchWaitCommand(cmd).catch((err) => { state.lastError = String(err?.message || err); });
      } catch (err) {
        if (pollRestartRequested) {
          offlineStreak = 0;
          continue;
        }
        state.connected = false;
        state.lastError = String(err?.message || '本地伴侣服务未连接');
        offlineStreak = Math.min(offlineStreak + 1, 7);
        await sleep(Math.min(20_000, Math.round(1_800 * (1.6 ** (offlineStreak - 1)))));
      }
    }
  } finally {
    pollLoopRunning = false;
  }
}

async function buildUiStateSnapshot() {
  await ensureHydrated();
  if (!state.connected) await fetchRemoteConfig().catch(() => {});
  ensureLongPollLoop();
  const storeIds = await listNonIncognitoStoreIds();
  const primaryCookies = await collectStoreGoogleCookies(storeIds[0]);
  return {
    ok: true, version: EXTENSION_VERSION, endpoint: state.endpoint, defaultEndpoint: DEFAULT_ENDPOINT,
    port: extractEndpointPort(state.endpoint), instanceId: state.instanceId,
    browserHint: BROWSER_IDENTITY.hint, browserLabel: BROWSER_IDENTITY.label,
    connected: state.connected, enabled: state.enabled, intervalMinutes: state.intervalMinutes,
    googleLoggedIn: hasCoreAuth(primaryCookies), googleCookieCount: primaryCookies.length,
    storeCount: storeIds.length, lastSyncAt: state.lastSyncAt, lastSyncOk: state.lastSyncOk,
    lastSyncSummary: state.lastSyncSummary, lastError: state.lastError,
  };
}

async function applyLoopbackOrigin(nextOrigin, successMessage) {
  state.endpoint = nextOrigin;
  state.connected = false;
  state.lastError = '';
  await persistState();
  pollRestartRequested = true;
  pollAbortCtrl?.abort();
  await fetchRemoteConfig().catch((err) => { state.lastError = String(err?.message || '本地伴侣暂未响应'); });
  ensureLongPollLoop();
  return { ok: true, message: successMessage, state: await buildUiStateSnapshot() };
}

async function runPopupAction(actionFn) {
  try {
    const res = await actionFn();
    return { ...res, state: await buildUiStateSnapshot() };
  } catch (err) {
    state.connected = false;
    state.lastError = String(err?.message || err);
    return { ok: false, error: state.lastError, state: await buildUiStateSnapshot() };
  }
}

async function handleRuntimeMessage(msg) {
  switch (String(msg?.type ?? '')) {
    case 'companion:getState':
      return buildUiStateSnapshot();
    case 'companion:syncActive':
      return runPopupAction(() => executeCookieSync({ silentFetch: false, reason: 'manual_popup_sync' }));
    case 'companion:silentRenew':
    case 'companion:renewAndSync':
      return runPopupAction(() => executeCookieSync({ silentFetch: true, reason: 'manual_silent_renew' }));
    case 'companion:importStores':
      return runPopupAction(() => executeImportAllStores({ requestId: '' }));
    case 'companion:saveEndpoint': {
      await ensureHydrated();
      const raw = String(msg?.endpoint ?? '').trim();
      const normalized = raw ? parseLoopbackEndpoint(raw) : DEFAULT_ENDPOINT;
      if (!normalized) {
        return {
          ok: false, error: '仅支持本机 http://127.0.0.1、localhost 或 [::1] 回环地址',
          state: await buildUiStateSnapshot(),
        };
      }
      return applyLoopbackOrigin(normalized, `回环地址已更新为 ${normalized}`);
    }
    case 'companion:setPort': {
      await ensureHydrated();
      const rawPort = String(msg?.port ?? '').trim();
      const portNum = rawPort ? Number.parseInt(rawPort, 10) : DEFAULT_PORT;
      if (!Number.isInteger(portNum) || portNum < 1024 || portNum > 65535) {
        return { ok: false, error: '请输入 1024–65535 之间的本地端口号', state: await buildUiStateSnapshot() };
      }
      return applyLoopbackOrigin(`http://127.0.0.1:${portNum}`, `本地伴侣端口已更新为 127.0.0.1:${portNum}`);
    }
    default:
      return { ok: false, error: `未知指令: ${String(msg?.type ?? '')}` };
  }
}

ext.cookies.onChanged.addListener((info) => {
  if (!info || info.cause === 'overwrite') return;
  const c = info.cookie;
  if (!c || isIncognitoStore(c.storeId) || !isGoogleDomain(c.domain) || !WATCHED_COOKIE_NAMES.has(c.name)) return;
  schedulePassiveCookieSync();
});

ext.alarms.onAlarm.addListener((alarm) => {
  void (async () => {
    await ensureHydrated();
    ensureLongPollLoop();
    if (alarm?.name === ALARM_RENEW && state.enabled) {
      await executeCookieSync({ silentFetch: true, reason: 'periodic_alarm_renew' }).catch(() => {});
    }
  })().catch(() => {});
});

msgBus.addListener((message, _sender, sendResponse) => {
  handleRuntimeMessage(message).then(
    (res) => sendResponse(res),
    (err) => sendResponse({ ok: false, error: String(err?.message || err) }),
  );
  return true;
});

async function bootstrap() {
  await ensureHydrated();
  await scheduleKeepaliveAlarms();
  fetchRemoteConfig().catch(() => {});
  ensureLongPollLoop();
}

ext.runtime.onInstalled?.addListener(() => { void bootstrap().catch(() => {}); });
ext.runtime.onStartup?.addListener(() => { void bootstrap().catch(() => {}); });
void bootstrap().catch(() => {});
