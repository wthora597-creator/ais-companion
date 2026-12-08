import test from 'node:test';
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs/promises';
import http from 'node:http';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { PluginController } from '../src/controller.mjs';
import { mountRoutes } from '../src/routes.mjs';
import { WebPluginBridge, host } from '../../desktop-ui/src/bridge/host.ts';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const PLUGIN_DIR = path.resolve(__dirname, '..');
const REPO_ROOT = path.resolve(PLUGIN_DIR, '..');
const HOST_TS_PATH = path.join(REPO_ROOT, 'desktop-ui', 'src', 'bridge', 'host.ts');
const DIST_HTML_PATH = path.join(REPO_ROOT, 'desktop-ui', 'dist', 'index.html');
const PLUGIN_UI_HTML_PATH = path.join(PLUGIN_DIR, 'ui', 'index.html');

const BROWSER_ONLY_ACTIONS = new Set([
  'accounts.import_file',
  'clipboard.copy_endpoint',
  'clipboard.copy_pairing_key',
  'shell.open_url',
  'shell.open_diagnostics_dir',
]);

async function allocateFreePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.once('error', reject);
    srv.listen(0, '127.0.0.1', () => {
      const addr = srv.address();
      const port = typeof addr === 'object' && addr ? addr.port : 0;
      srv.close((err) => (err ? reject(err) : resolve(port)));
    });
  });
}

function createMinimalExpressRouter() {
  const routes = [];
  return {
    get(routePath, ...handlers) {
      routes.push({ method: 'GET', path: routePath, handlers });
      return this;
    },
    post(routePath, ...handlers) {
      routes.push({ method: 'POST', path: routePath, handlers });
      return this;
    },
    handle(req, res, subPath) {
      const method = (req.method || 'GET').toUpperCase();
      const match = routes.find((r) => r.method === method && r.path === subPath);
      if (!match) {
        res.writeHead(404, { 'Content-Type': 'application/json; charset=utf-8' });
        res.end(JSON.stringify({ ok: false, error_code: 'not_found', error: 'Not found' }));
        return;
      }
      let idx = 0;
      const next = (err) => {
        if (err) {
          if (!res.headersSent) {
            res.writeHead(500, { 'Content-Type': 'application/json; charset=utf-8' });
            res.end(JSON.stringify({ ok: false, error_code: 'internal_error', error: err.message }));
          }
          return;
        }
        const fn = match.handlers[idx++];
        if (!fn) return;
        Promise.resolve(fn(req, res, next)).catch(next);
      };
      next();
    },
  };
}

function sha256Buffer(buf) {
  return crypto.createHash('sha256').update(buf).digest('hex');
}

function extractHostCallActions(sourceText) {
  const actions = new Set();
  const re = /this\.call(?:<[^()]*>)?\(\s*['"]([a-z0-9_.]+)['"]/g;
  let match;
  while ((match = re.exec(sourceText)) !== null) {
    actions.add(match[1]);
  }
  return Array.from(actions).sort();
}

test('Contract: every this.call(...) server action in desktop-ui/src/bridge/host.ts is handled by PluginController.dispatchRpc()', async (t) => {
  const hostSource = await fs.readFile(HOST_TS_PATH, 'utf8');
  const allActions = extractHostCallActions(hostSource);

  assert.ok(allActions.length >= 45, `Expected >=45 RPC actions in host.ts, found ${allActions.length}`);
  for (const required of [
    'host.bootstrap',
    'engine.status',
    'engine.download',
    'engine.cancel_download',
    'engine.rescan',
    'config.update_plugin_keepalive',
    'diagnostics.save',
  ]) {
    assert.ok(allActions.includes(required), `host.ts must call action ${required}`);
  }

  for (const browserAction of BROWSER_ONLY_ACTIONS) {
    assert.ok(allActions.includes(browserAction), `Expected browser-native action ${browserAction} in host.ts`);
    assert.ok(
      hostSource.includes(`action === '${browserAction}'`),
      `WebPluginBridge must explicitly intercept ${browserAction}`,
    );
  }

  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-web-contract-'));
  const dataDir = path.join(tmpDir, 'data');

  // Local ephemeral release server so engine.download never makes outbound internet requests.
  const stubReleaseServer = http.createServer((_req, res) => {
    res.writeHead(404, { 'Content-Type': 'text/plain' });
    res.end('not found');
  });
  await new Promise((resolve) => stubReleaseServer.listen(0, '127.0.0.1', resolve));
  const stubReleasePort = stubReleaseServer.address().port;

  const listenPort = await allocateFreePort();
  const controller = new PluginController({
    pluginDir: PLUGIN_DIR,
    dataDir,
    envVars: {
      ...process.env,
      AIS_SERVICE_BINARY: '',
      AIS_ENGINE_RELEASE_BASE: `http://127.0.0.1:${stubReleasePort}`,
    },
  });

  t.after(async () => {
    await controller.dispose();
    await new Promise((resolve) => stubReleaseServer.close(() => resolve()));
    await fs.rm(tmpDir, { recursive: true, force: true }).catch(() => {});
  });

  await controller.init();
  // Ensure test gateway listens on an ephemeral port instead of colliding with 41891.
  await controller.dispatchRpc('config.update_port', { port: listenPort });

  // Sanity check: unknown action MUST return not_found so the assertion below is non-vacuous.
  const unknownReply = await controller.dispatchRpc('__unknown_contract_probe__', {});
  assert.equal(unknownReply.ok, false);
  assert.equal(unknownReply.error_code, 'not_found');

  const serverActions = allActions.filter((a) => !BROWSER_ONLY_ACTIONS.has(a));
  for (const action of serverActions) {
    const sampleParams =
      action === 'config.update_port'
        ? { port: listenPort }
        : action === 'config.update_scheduler'
          ? { maxQueueSize: 4, queueTimeoutSec: 60 }
          : action === 'config.update_plugin_keepalive'
            ? { autoStartService: true, lazyWakeEnabled: true, idleSleepMinutes: 15, wakeLockMode: 'auto' }
            : action === 'errors.explain'
              ? { code: 'engine_not_installed' }
              : {};

    const reply = await controller.dispatchRpc(action, sampleParams);
    assert.equal(typeof reply, 'object', `dispatchRpc(${action}) must return an object`);
    assert.equal(typeof reply.ok, 'boolean', `dispatchRpc(${action}) must include boolean ok`);
    assert.notEqual(
      reply.error_code,
      'not_found',
      `Server action '${action}' returned not_found from PluginController.dispatchRpc()`,
    );
  }
});

test('Contract: host.bootstrap output conforms to BootstrapPayload + HostCapabilities and keepalive persists', async (t) => {
  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-bootstrap-contract-'));
  const dataDir = path.join(tmpDir, 'data');
  const listenPort = await allocateFreePort();

  const controller = new PluginController({
    pluginDir: PLUGIN_DIR,
    dataDir,
    envVars: {
      ...process.env,
      AIS_SERVICE_BINARY: '',
    },
  });

  t.after(async () => {
    await controller.dispose();
    await fs.rm(tmpDir, { recursive: true, force: true }).catch(() => {});
  });

  await controller.init();
  await controller.dispatchRpc('config.update_port', { port: listenPort });

  const bootRes = await controller.dispatchRpc('host.bootstrap', {});
  assert.equal(bootRes.ok, true);
  const payload = bootRes.result;

  // BootstrapPayload top-level fields
  assert.equal(typeof payload.version, 'string');
  assert.ok(payload.version.length > 0);
  assert.equal(typeof payload.serviceStatus, 'object');
  assert.equal(typeof payload.serviceStatus.state, 'string');
  assert.equal(payload.serviceStatus.listen_port, listenPort);
  assert.equal(payload.serviceStatus.base_url, `http://127.0.0.1:${listenPort}/v1`);
  assert.ok(Array.isArray(payload.accounts));
  assert.equal(typeof payload.indexUnreadable, 'boolean');
  assert.equal(typeof payload.migrationError, 'string');
  assert.equal(typeof payload.appSettings, 'object');
  assert.equal(payload.appSettings.listenPort, listenPort);
  assert.equal(typeof payload.proxy, 'object');
  assert.equal(typeof payload.offlineSession, 'object');
  assert.equal(typeof payload.diagnostics, 'object');

  // HostCapabilities contract
  const caps = payload.hostCapabilities;
  assert.ok(caps && typeof caps === 'object', 'hostCapabilities must be present');
  assert.equal(caps.kind, 'st-server-plugin');
  assert.equal(caps.supportsTray, false);
  assert.equal(caps.supportsAutoLaunch, false);
  assert.equal(caps.supportsAppUpdater, false);
  assert.equal(caps.supportsOpenDiagnosticsDir, false);
  assert.equal(typeof caps.isTermux, 'boolean');
  assert.equal(typeof caps.wakeLockSupported, 'boolean');

  // EngineStatusSnapshot contract
  const engine = caps.engine;
  assert.ok(engine && typeof engine === 'object');
  assert.equal(typeof engine.supported, 'boolean');
  assert.equal(typeof engine.installed, 'boolean');
  assert.equal(typeof engine.source, 'string');
  assert.equal(typeof engine.binaryPath, 'string');
  assert.equal(typeof engine.expectedBinaryName, 'string');
  assert.equal(typeof engine.manualBinDir, 'string');
  assert.ok(engine.manualBinDir.length > 0);
  assert.equal(typeof engine.version, 'string');
  assert.equal(typeof engine.downloadState, 'string');

  // PluginKeepaliveSettings contract
  const keepalive = caps.keepalive;
  assert.ok(keepalive && typeof keepalive === 'object');
  assert.equal(typeof keepalive.autoStartService, 'boolean');
  assert.equal(typeof keepalive.lazyWakeEnabled, 'boolean');
  assert.equal(typeof keepalive.idleSleepMinutes, 'number');
  assert.equal(typeof keepalive.wakeLockMode, 'string');
  assert.ok(keepalive.wakeLockStatus && typeof keepalive.wakeLockStatus === 'object');
  assert.equal(typeof keepalive.wakeLockStatus.supported, 'boolean');
  assert.equal(typeof keepalive.wakeLockStatus.mode, 'string');
  assert.equal(typeof keepalive.wakeLockStatus.held, 'boolean');
  assert.equal(typeof keepalive.wakeLockStatus.activeRequests, 'number');

  // Keepalive update round-trip
  const updRes = await controller.dispatchRpc('config.update_plugin_keepalive', {
    autoStartService: false,
    lazyWakeEnabled: true,
    idleSleepMinutes: 30,
    wakeLockMode: 'off',
  });
  assert.equal(updRes.ok, true);
  assert.equal(updRes.result.autoStartService, false);
  assert.equal(updRes.result.lazyWakeEnabled, true);
  assert.equal(updRes.result.idleSleepMinutes, 30);
  assert.equal(updRes.result.wakeLockMode, 'off');

  const bootRes2 = await controller.dispatchRpc('host.bootstrap', {});
  assert.equal(bootRes2.ok, true);
  assert.equal(bootRes2.result.hostCapabilities.keepalive.autoStartService, false);
  assert.equal(bootRes2.result.hostCapabilities.keepalive.idleSleepMinutes, 30);
  assert.equal(bootRes2.result.hostCapabilities.keepalive.wakeLockMode, 'off');
});

test('Contract: server-plugin/ui/index.html exists, is byte-identical (SHA-256) to desktop-ui/dist/index.html, and is served on GET /ui', async (t) => {
  const [distBuf, pluginUiBuf] = await Promise.all([
    fs.readFile(DIST_HTML_PATH),
    fs.readFile(PLUGIN_UI_HTML_PATH),
  ]);

  assert.ok(distBuf.length > 50_000, 'desktop-ui/dist/index.html should be a built single-file bundle');
  assert.equal(
    sha256Buffer(pluginUiBuf),
    sha256Buffer(distBuf),
    'server-plugin/ui/index.html must be byte-identical (SHA-256) to desktop-ui/dist/index.html',
  );

  const html = pluginUiBuf.toString('utf8');
  assert.match(html, /^<!doctype html>/i);
  assert.ok(!/<script[^>]+src=/i.test(html), 'Single-file bundle must not reference external script src');
  assert.ok(!/<link[^>]+rel=["']stylesheet["']/i.test(html), 'Single-file bundle must inline stylesheets');
  assert.ok(html.includes('/csrf-token'), 'Bundle must include CSRF token endpoint');
  assert.ok(html.includes('X-CSRF-Token'), 'Bundle must send X-CSRF-Token header');
  assert.ok(html.includes('/diagnostics/download'), 'Bundle must include diagnostics download path');
  assert.ok(html.includes('engine_state_changed'), 'Bundle must subscribe to engine_state_changed SSE events');

  // Verify GET /ui serves the exact file with strict CSP headers
  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-ui-serve-'));
  const controller = new PluginController({
    pluginDir: PLUGIN_DIR,
    dataDir: path.join(tmpDir, 'data'),
    envVars: { ...process.env, AIS_SERVICE_BINARY: '' },
  });
  const router = createMinimalExpressRouter();
  mountRoutes(router, controller);

  const server = http.createServer((req, res) => {
    const pathname = new URL(req.url || '/', 'http://127.0.0.1').pathname;
    const prefix = '/api/plugins/ais-companion';
    const subPath = pathname.startsWith(prefix) ? pathname.slice(prefix.length) || '/' : pathname;
    router.handle(req, res, subPath);
  });

  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const { port } = server.address();

  t.after(async () => {
    await new Promise((resolve) => server.close(() => resolve()));
    await controller.dispose();
    await fs.rm(tmpDir, { recursive: true, force: true }).catch(() => {});
  });

  const uiRes = await fetch(`http://127.0.0.1:${port}/api/plugins/ais-companion/ui`);
  assert.equal(uiRes.status, 200);
  assert.ok((uiRes.headers.get('content-security-policy') || '').includes("default-src 'self'"));
  assert.equal(uiRes.headers.get('cache-control'), 'no-store');
  const servedBuf = Buffer.from(await uiRes.arrayBuffer());
  assert.equal(sha256Buffer(servedBuf), sha256Buffer(pluginUiBuf));
});

test('Review Focus #5 & Browser Overrides: WebPluginBridge handles CSRF 403 single-retry, SSE reconnect resync, file size/cancel, clipboard, download, and host detection', async (t) => {
  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-bridge-live-'));
  const listenPort = await allocateFreePort();
  const controller = new PluginController({
    pluginDir: PLUGIN_DIR,
    dataDir: path.join(tmpDir, 'data'),
    envVars: { ...process.env, AIS_SERVICE_BINARY: '' },
  });
  await controller.init();
  await controller.dispatchRpc('config.update_port', { port: listenPort });

  const router = createMinimalExpressRouter();
  mountRoutes(router, controller, { heartbeatMs: 100 });

  let currentCsrf = 'csrf-token-v1';
  let csrfFetchCount = 0;
  let rpcAttempts = 0;
  let forceNonAdminForbidden = false;

  const server = http.createServer((req, res) => {
    const url = new URL(req.url || '/', 'http://127.0.0.1');
    if (req.method === 'GET' && url.pathname === '/csrf-token') {
      csrfFetchCount += 1;
      res.writeHead(200, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' });
      res.end(JSON.stringify({ token: currentCsrf }));
      return;
    }

    const prefix = '/api/plugins/ais-companion';
    if (!url.pathname.startsWith(prefix)) {
      res.writeHead(404);
      res.end();
      return;
    }
    const subPath = url.pathname.slice(prefix.length) || '/';

    if (req.method === 'POST' && subPath === '/rpc') {
      rpcAttempts += 1;
      if (forceNonAdminForbidden) {
        req.user = { profile: { admin: false } };
      } else {
        const sentToken = req.headers['x-csrf-token'];
        if (sentToken !== currentCsrf) {
          res.writeHead(403, { 'Content-Type': 'text/plain; charset=utf-8' });
          res.end('Forbidden: invalid csrf token');
          return;
        }
      }
    }

    router.handle(req, res, subPath);
  });

  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const { port } = server.address();
  const base = `http://127.0.0.1:${port}/api/plugins/ais-companion`;

  const origWindow = globalThis.window;
  const origDocument = globalThis.document;
  const origNavigator = globalThis.navigator;
  const origEventSource = globalThis.EventSource;

  const openedUrls = [];
  const createdAnchors = [];
  const winListeners = new Map();
  let clipboardText = '';
  let lastCreatedInput = null;
  let lastEventSource = null;

  class MockEventSource {
    static CLOSED = 2;
    constructor(url, opts) {
      this.url = url;
      this.opts = opts;
      this.readyState = 1;
      this.onopen = null;
      this.onerror = null;
      this.onmessage = null;
      this.closed = false;
      lastEventSource = this;
    }
    close() {
      this.closed = true;
      this.readyState = 2;
    }
  }

  globalThis.EventSource = MockEventSource;
  globalThis.window = {
    __AIS_PLUGIN_BASE__: base,
    location: { pathname: '/api/plugins/ais-companion/ui', search: '' },
    setTimeout: globalThis.setTimeout.bind(globalThis),
    clearTimeout: globalThis.clearTimeout.bind(globalThis),
    addEventListener(type, fn) {
      if (!winListeners.has(type)) winListeners.set(type, new Set());
      winListeners.get(type).add(fn);
    },
    removeEventListener(type, fn) {
      winListeners.get(type)?.delete(fn);
    },
    open(url, target, features) {
      openedUrls.push({ url, target, features });
      return null;
    },
  };
  Object.defineProperty(globalThis, 'navigator', {
    configurable: true,
    value: {
      clipboard: {
        async writeText(val) {
          clipboardText = val;
        },
        async readText() {
          return clipboardText;
        },
      },
    },
  });
  globalThis.document = {
    hasFocus: () => true,
    body: {
      appendChild(el) {
        return el;
      },
    },
    createElement(tag) {
      const listeners = new Map();
      const attrs = new Map();
      const el = {
        tagName: tag.toUpperCase(),
        style: {},
        files: [],
        href: '',
        setAttribute(k, v) {
          attrs.set(k, v);
        },
        getAttribute(k) {
          return attrs.get(k);
        },
        addEventListener(type, fn) {
          if (!listeners.has(type)) listeners.set(type, new Set());
          listeners.get(type).add(fn);
        },
        removeEventListener(type, fn) {
          listeners.get(type)?.delete(fn);
        },
        dispatch(type) {
          for (const fn of Array.from(listeners.get(type) || [])) {
            fn({ target: el });
          }
        },
        click() {
          el.clicked = true;
        },
        remove() {
          el.removed = true;
        },
      };
      if (tag === 'a') createdAnchors.push(el);
      if (tag === 'input') lastCreatedInput = el;
      return el;
    },
  };

  t.after(async () => {
    // Trigger unload cleanup so timers/SSE references clear cleanly
    for (const fn of Array.from(winListeners.get('beforeunload') || [])) fn();
    if (origWindow === undefined) delete globalThis.window;
    else globalThis.window = origWindow;
    if (origDocument === undefined) delete globalThis.document;
    else globalThis.document = origDocument;
    if (origNavigator === undefined) delete globalThis.navigator;
    else Object.defineProperty(globalThis, 'navigator', { configurable: true, value: origNavigator });
    if (origEventSource === undefined) delete globalThis.EventSource;
    else globalThis.EventSource = origEventSource;

    await new Promise((resolve) => server.close(() => resolve()));
    await controller.dispose();
    await fs.rm(tmpDir, { recursive: true, force: true }).catch(() => {});
  });

  // 1. Host detection
  assert.equal(host.hostKind, 'st-server-plugin');
  assert.equal(host.isServerPlugin, true);
  assert.equal(host.isNative, false);

  const bridge = new WebPluginBridge();

  // 2. Initial RPC fetches /csrf-token once and caches it
  const boot1 = await bridge.call('host.bootstrap');
  assert.equal(boot1.ok, true);
  assert.equal(csrfFetchCount, 1);
  assert.equal(rpcAttempts, 1);

  // Second call reuses cached CSRF token
  const st1 = await bridge.call('engine.status');
  assert.equal(st1.ok, true);
  assert.equal(csrfFetchCount, 1);
  assert.equal(rpcAttempts, 2);

  // 3. Review Focus #5: Rotate server CSRF token -> first POST gets 403 -> bridge invalidates, re-fetches /csrf-token, retries ONCE -> succeeds!
  currentCsrf = 'csrf-token-v2';
  const beforeCsrfFetches = csrfFetchCount;
  const beforeRpcAttempts = rpcAttempts;
  const rescanRes = await bridge.call('engine.rescan');
  assert.equal(rescanRes.ok, true);
  assert.equal(csrfFetchCount, beforeCsrfFetches + 1, 'Must re-fetch /csrf-token once on 403');
  assert.equal(rpcAttempts, beforeRpcAttempts + 2, 'Must fail once with 403 and transparently retry ONCE');

  // 4. Persistent non-admin 403 must stop after 1 retry (never infinite loop) and return forbidden
  forceNonAdminForbidden = true;
  const beforeForbiddenAttempts = rpcAttempts;
  const forbiddenRes = await bridge.call('engine.status');
  assert.equal(forbiddenRes.ok, false);
  assert.equal(forbiddenRes.error_code, 'forbidden');
  assert.equal(rpcAttempts, beforeForbiddenAttempts + 2, 'Persistent 403 must retry at most ONCE');
  forceNonAdminForbidden = false;

  // 5. SSE attach + event fanout + reconnect triggers synthetic events_overflow resync
  const receivedEvents = [];
  bridge.ensureAttached((evt) => receivedEvents.push(evt));
  assert.ok(lastEventSource, 'EventSource must be created');
  assert.equal(lastEventSource.url, `${base}/events`);
  assert.deepEqual(lastEventSource.opts, { withCredentials: true });
  lastEventSource.onopen?.();
  assert.equal(receivedEvents.length, 0, 'Initial open should not emit synthetic overflow');
  lastEventSource.onmessage?.({
    data: JSON.stringify({
      seq: 7,
      type: 'engine_state_changed',
      timestamp_ms: Date.now(),
      payload: { downloadState: 'downloading', progressPercent: 42 },
    }),
  });
  assert.equal(receivedEvents.length, 1);
  assert.equal(receivedEvents[0].type, 'engine_state_changed');
  assert.equal(receivedEvents[0].payload.progressPercent, 42);

  // Simulate transient disconnect + reconnect -> emits synthetic events_overflow
  lastEventSource.onerror?.();
  lastEventSource.onopen?.();
  assert.equal(receivedEvents.length, 2);
  assert.equal(receivedEvents[1].type, 'events_overflow');
  assert.equal(receivedEvents[1].seq, 0);
  assert.deepEqual(receivedEvents[1].payload, { resync_required: true });

  // Simulate mobile browser bfcache suspend (pagehide) and restore (pageshow persisted=true) -> reopens SSE + resyncs
  const prevEs = lastEventSource;
  for (const fn of Array.from(winListeners.get('pagehide') || [])) fn({ persisted: true });
  assert.equal(prevEs.closed, true, 'pagehide must close active EventSource');
  for (const fn of Array.from(winListeners.get('pageshow') || [])) fn({ persisted: true });
  assert.notEqual(lastEventSource, prevEs, 'bfcache pageshow must reopen EventSource');
  lastEventSource.onopen?.();
  assert.equal(receivedEvents.length, 3);
  assert.equal(receivedEvents[2].type, 'events_overflow');
  assert.deepEqual(receivedEvents[2].payload, { resync_required: true });

  // 6. Browser diagnostics.save triggers <a href="<base>/diagnostics/download" download>
  const diagSaveRes = await bridge.call('diagnostics.save');
  assert.equal(diagSaveRes.ok, true);
  assert.equal(createdAnchors.length, 1);
  assert.equal(createdAnchors[0].href, `${base}/diagnostics/download`);
  assert.equal(createdAnchors[0].getAttribute('download'), '');
  assert.equal(createdAnchors[0].clicked, true);

  // Verify the download URL itself actually serves a valid JSON attachment
  const dlResp = await fetch(createdAnchors[0].href);
  assert.equal(dlResp.status, 200);
  assert.match(dlResp.headers.get('content-disposition') || '', /attachment; filename="ais-companion-diagnostics-/);
  const dlJson = await dlResp.json();
  assert.equal(dlJson.host_mode, 'st-server-plugin');

  // 7. Browser clipboard overrides (endpoint & pairing key)
  const copyEpRes = await bridge.call('clipboard.copy_endpoint');
  assert.equal(copyEpRes.ok, true);
  assert.equal(clipboardText, `http://127.0.0.1:${listenPort}/v1`);

  const copyKeyRes = await bridge.call('clipboard.copy_pairing_key');
  assert.equal(copyKeyRes.ok, true);
  assert.equal(copyKeyRes.result.expiresInSec, 60);
  assert.ok(clipboardText.length >= 16);

  // 8. Browser accounts.import_file: cancel, >256 KiB rejection, and valid UTF-8 forward to accounts.import_text
  const cancelPromise = bridge.call('accounts.import_file', { addAsNew: true, displayName: '' });
  assert.ok(lastCreatedInput);
  assert.equal(lastCreatedInput.accept, '.json,.txt');
  lastCreatedInput.dispatch('cancel');
  const cancelRes = await cancelPromise;
  assert.deepEqual(cancelRes, { ok: true, result: { cancelled: true } });

  const oversizePromise = bridge.call('accounts.import_file', { addAsNew: true, displayName: '' });
  lastCreatedInput.files = [{ size: 262145, async text() { return ''; } }];
  lastCreatedInput.dispatch('change');
  const oversizeRes = await oversizePromise;
  assert.equal(oversizeRes.ok, false);
  assert.equal(oversizeRes.error_code, 'invalid_input');

  const validImportPromise = bridge.call('accounts.import_file', { addAsNew: true, displayName: 'Browser Upload' });
  lastCreatedInput.files = [
    {
      size: 64,
      async text() {
        return JSON.stringify({ cookies: [{ name: '__Secure-1PSID', value: 'demo_sid_value_123' }] });
      },
    },
  ];
  lastCreatedInput.dispatch('change');
  const validImportRes = await validImportPromise;
  assert.equal(validImportRes.ok, true);
  assert.equal(validImportRes.result.account.displayName, 'Browser Upload');

  // 9. Browser shell.open_url validates protocol
  const badUrlRes = await bridge.call('shell.open_url', { url: 'javascript:alert(1)' });
  assert.equal(badUrlRes.ok, false);
  assert.equal(badUrlRes.error_code, 'invalid_input');
  assert.equal(openedUrls.length, 0);

  const okUrlRes = await bridge.call('shell.open_url', { url: 'https://aistudio.google.com/' });
  assert.equal(okUrlRes.ok, true);
  assert.equal(openedUrls.length, 1);
  assert.equal(openedUrls[0].url, 'https://aistudio.google.com/');
  assert.equal(openedUrls[0].features, 'noopener,noreferrer');

  // 10. Windows WebView2 detection takes precedence when chrome.webview.postMessage exists
  globalThis.window.chrome = {
    webview: {
      postMessage() {},
      addEventListener() {},
      removeEventListener() {},
    },
  };
  assert.equal(host.hostKind, 'webview2');
  assert.equal(host.isNative, true);
  assert.equal(host.isServerPlugin, false);
});
