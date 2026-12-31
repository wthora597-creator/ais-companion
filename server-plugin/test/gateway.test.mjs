import test from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import fs from 'node:fs/promises';
import http from 'node:http';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { EncryptedStore } from '../src/storage.mjs';
import { WakeLockController } from '../src/wakelock.mjs';
import { WorkerSupervisor } from '../src/worker-supervisor.mjs';
import { LoopbackGateway } from '../src/gateway.mjs';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const REPO_ROOT = path.resolve(__dirname, '..', '..');
const REAL_SERVICE_CANDIDATES = [
  path.join(REPO_ROOT, 'dist', 'windows-1.3.0', 'ais-service.exe'),
  path.join(REPO_ROOT, 'dist', 'windows-1.0.0', 'ais-service.exe'),
];

async function resolveRealServiceExe() {
  if (process.env.AIS_TEST_SERVICE_BINARY && (await fileExists(process.env.AIS_TEST_SERVICE_BINARY))) {
    return process.env.AIS_TEST_SERVICE_BINARY;
  }
  for (const candidate of REAL_SERVICE_CANDIDATES) {
    if (await fileExists(candidate)) {
      return candidate;
    }
  }
  return null;
}

async function fileExists(targetPath) {
  try {
    const st = await fs.stat(targetPath);
    return st.isFile();
  } catch {
    return false;
  }
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function waitFor(predicate, { timeoutMs = 2000, intervalMs = 15, label = 'condition' } = {}) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) {
      return;
    }
    await sleep(intervalMs);
  }
  assert.fail(`Timed out after ${timeoutMs}ms waiting for ${label}`);
}

async function allocateFreePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.once('error', reject);
    srv.listen(0, '127.0.0.1', () => {
      const addr = srv.address();
      const port = typeof addr === 'object' && addr ? addr.port : 0;
      srv.close((err) => {
        if (err) reject(err);
        else resolve(port);
      });
    });
  });
}

async function startMockServer(handler) {
  const server = http.createServer(handler);
  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => resolve());
  });
  const addr = server.address();
  const port = typeof addr === 'object' && addr ? addr.port : 0;
  return {
    server,
    port,
    async close() {
      await new Promise((resolve) => {
        server.close(() => resolve());
        server.closeIdleConnections?.();
        server.closeAllConnections?.();
      });
    },
  };
}

function rawHttpRequest({ port, method = 'GET', path: reqPath = '/', headers = {}, body = null }) {
  return new Promise((resolve, reject) => {
    const req = http.request(
      {
        hostname: '127.0.0.1',
        port,
        method,
        path: reqPath,
        headers,
        agent: false,
      },
      (res) => {
        const chunks = [];
        res.on('data', (c) => chunks.push(c));
        res.on('end', () => {
          const raw = Buffer.concat(chunks).toString('utf8');
          let json = null;
          try {
            json = raw ? JSON.parse(raw) : null;
          } catch {
            json = null;
          }
          resolve({
            statusCode: res.statusCode,
            headers: res.headers,
            text: raw,
            json,
          });
        });
      },
    );
    req.once('error', reject);
    if (body !== null && body !== undefined) {
      req.write(body);
    }
    req.end();
  });
}

function createFakeStore({
  pairingKey = 'test-pairing-key-super-secret-0123456789',
  settings = {},
} = {}) {
  let currentKey = pairingKey;
  let currentSettings = {
    listenPort: 41891,
    queueMaxSize: 4,
    queueTimeoutSec: 60,
    autoStartService: true,
    lazyWakeEnabled: true,
    idleSleepMinutes: 0,
    wakeLockMode: 'auto',
    ...settings,
  };
  return {
    getPairingKey: () => currentKey,
    setPairingKey: (k) => {
      currentKey = k;
    },
    getSettings: () => ({ ...currentSettings }),
    patchSettings: (patch) => {
      currentSettings = { ...currentSettings, ...patch };
    },
  };
}

function createFakeSupervisor(initial = {}) {
  const state = {
    state: 'stopped',
    service_state: 'stopped',
    internalBaseUrl: '',
    internalPort: 0,
    uptimeMs: 0,
    sleeping: false,
    manuallyStopped: false,
    recoveryAttempt: 0,
    maxRecoveryAttempts: 3,
    lastError: '',
    lastErrorCode: '',
    accountSnapshot: { state: 'empty', model_count: 0, online: false, device_bound: false },
    latestEventSeq: 0,
    droppedEvents: 0,
    engine: 'mag-client-spidermonkey-fixture',
    mode: 'offline-fixture',
    ...initial,
  };

  const calls = {
    ensureRunning: [],
    notifyActivity: 0,
    activeRequestCounts: [],
    notifyNetworkChanged: [],
  };

  let ensureImpl = async () => ({
    ok: true,
    state: state.state,
    internalBaseUrl: state.internalBaseUrl,
    internalPort: state.internalPort,
  });

  return {
    _state: state,
    calls,
    setState(patch) {
      Object.assign(state, patch);
      if (patch.state && !patch.service_state) {
        state.service_state = patch.state;
      }
    },
    setEnsureRunningImpl(fn) {
      ensureImpl = fn;
    },
    getState() {
      return {
        ...state,
        accountSnapshot: state.accountSnapshot ? { ...state.accountSnapshot } : null,
      };
    },
    async ensureRunning(opts = {}) {
      calls.ensureRunning.push(opts);
      return ensureImpl(opts);
    },
    notifyActivity() {
      calls.notifyActivity += 1;
    },
    setActiveRequestCount(n) {
      calls.activeRequestCounts.push(n);
    },
    async notifyNetworkChanged(reason) {
      calls.notifyNetworkChanged.push(reason);
      return { ok: true };
    },
  };
}

function createSpyWakeLock() {
  let beginCount = 0;
  let activeRequests = 0;
  return {
    get beginCount() {
      return beginCount;
    },
    getStatus() {
      return {
        supported: true,
        mode: 'auto',
        held: activeRequests > 0,
        activeRequests,
      };
    },
    beginRequest() {
      beginCount += 1;
      activeRequests += 1;
      let released = false;
      return () => {
        if (released) return;
        released = true;
        activeRequests = Math.max(0, activeRequests - 1);
      };
    },
  };
}

function createFakeEngineManager(installed = true) {
  let isInstalled = installed;
  return {
    setInstalled(val) {
      isInstalled = Boolean(val);
    },
    getStatus() {
      return {
        installed: isInstalled,
        binaryPath: isInstalled ? '/fake/ais-service' : '',
        source: isInstalled ? 'plugin-bin' : '',
        platformId: 'linux-amd64',
        supported: true,
      };
    },
  };
}

test('LoopbackGateway: enforces strict Host allowlist (403) and route allowlist (404) before auth/wake', async () => {
  const store = createFakeStore();
  const supervisor = createFakeSupervisor({ state: 'stopped', sleeping: true });
  const wakeLock = createSpyWakeLock();
  const engineManager = createFakeEngineManager(true);

  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: supervisor,
    wakeLock,
    engineManager,
    platformId: 'windows-amd64',
  });

  const port = await allocateFreePort();
  const started = await gateway.start(port);
  assert.equal(started.port, port);
  assert.equal(started.baseUrl, `http://127.0.0.1:${port}/v1`);

  try {
    // Disallowed Host headers -> 403 forbidden_host
    const badHosts = [
      `evil.com:${port}`,
      `127.0.0.1:${port === 65535 ? 65534 : port + 1}`,
      '127.0.0.1',
      'localhost',
      `localhost.evil.com:${port}`,
      `0.0.0.0:${port}`,
    ];
    for (const host of badHosts) {
      const res = await rawHttpRequest({
        port,
        method: 'GET',
        path: '/health',
        headers: { Host: host },
      });
      assert.equal(res.statusCode, 403, `Expected 403 for Host: ${host}`);
      assert.equal(res.json?.error?.code, 'forbidden_host');
      assert.equal(res.json?.error?.type, 'invalid_request_error');
    }

    // Allowed Host headers -> 200 on /health
    for (const host of [`127.0.0.1:${port}`, `localhost:${port}`, `LOCALHOST:${port}`, `[::1]:${port}`]) {
      const res = await rawHttpRequest({
        port,
        method: 'GET',
        path: '/health',
        headers: { Host: host },
      });
      assert.equal(res.statusCode, 200, `Expected 200 for Host: ${host}`);
      assert.equal(res.json?.ok, true);
    }

    // Unknown routes / disallowed methods -> 404 not_found
    const unknownCases = [
      { method: 'GET', path: '/rpc' },
      { method: 'POST', path: '/rpc' },
      { method: 'GET', path: '/' },
      { method: 'GET', path: '/v1/embeddings' },
      { method: 'POST', path: '/v1/models' },
      { method: 'GET', path: '/v1/chat/completions' },
      { method: 'POST', path: '/v1/diagnostics' },
      { method: 'GET', path: '/v1/../v1/models' },
    ];
    for (const tc of unknownCases) {
      const res = await rawHttpRequest({
        port,
        method: tc.method,
        path: tc.path,
        headers: {
          Host: `127.0.0.1:${port}`,
          Authorization: `Bearer ${store.getPairingKey()}`,
        },
      });
      assert.equal(res.statusCode, 404, `Expected 404 for ${tc.method} ${tc.path}`);
      assert.equal(res.json?.error?.code, 'not_found');
      assert.equal(res.json?.error?.type, 'invalid_request_error');
    }

    assert.equal(supervisor.calls.ensureRunning.length, 0);
    assert.equal(wakeLock.beginCount, 0);
  } finally {
    await gateway.stop();
  }
});

test('LoopbackGateway (Review Focus #2): unauthorized requests return 401 and NEVER wake worker or acquire WakeLock', async () => {
  const secretKey = 'pairing-secret-key-do-not-leak-99999';
  const store = createFakeStore({ pairingKey: secretKey });
  const supervisor = createFakeSupervisor({ state: 'stopped', sleeping: true });
  const wakeLock = createSpyWakeLock();
  const engineManager = createFakeEngineManager(true);

  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: supervisor,
    wakeLock,
    engineManager,
  });

  const { port } = await gateway.start(0, { allowEphemeral: true });

  try {
    const authFailureCases = [
      { label: 'missing auth on /v1/models', method: 'GET', path: '/v1/models', headers: {} },
      {
        label: 'wrong bearer on /v1/models',
        method: 'GET',
        path: '/v1/models',
        headers: { Authorization: 'Bearer wrong-key-123' },
      },
      {
        label: 'wrong scheme on /v1/chat/completions',
        method: 'POST',
        path: '/v1/chat/completions',
        headers: { Authorization: `Basic ${secretKey}` },
        body: '{"model":"ais-offline","messages":[]}',
      },
      {
        label: 'empty bearer on /v1/chat/completions',
        method: 'POST',
        path: '/v1/chat/completions',
        headers: { Authorization: 'Bearer ' },
        body: '{"model":"ais-offline","messages":[]}',
      },
      {
        label: 'missing auth on /v1/chat/completions',
        method: 'POST',
        path: '/v1/chat/completions',
        headers: {},
        body: '{"model":"ais-offline","messages":[]}',
      },
      {
        label: 'wrong bearer on /v1/diagnostics',
        method: 'GET',
        path: '/v1/diagnostics',
        headers: { Authorization: 'Bearer nope' },
      },
      {
        label: 'valid key with browser Origin header on /v1/models',
        method: 'GET',
        path: '/v1/models',
        headers: {
          Authorization: `Bearer ${secretKey}`,
          Origin: 'http://127.0.0.1:8000',
        },
      },
    ];

    for (const tc of authFailureCases) {
      const res = await rawHttpRequest({
        port,
        method: tc.method,
        path: tc.path,
        headers: {
          Host: `127.0.0.1:${port}`,
          ...tc.headers,
        },
        body: tc.body ?? null,
      });
      assert.equal(res.statusCode, 401, `Expected 401 for ${tc.label}`);
      assert.equal(res.json?.error?.code, 'unauthorized');
      assert.equal(res.json?.error?.type, 'authentication_error');
      assert.equal(res.headers['www-authenticate'], 'Bearer');
      assert.equal(res.text.includes(secretKey), false, 'Pairing key must never appear in error response');
    }

    assert.equal(supervisor.calls.ensureRunning.length, 0, 'Unauthorized request must NEVER call ensureRunning()');
    assert.equal(wakeLock.beginCount, 0, 'Unauthorized request must NEVER call wakeLock.beginRequest()');
    assert.equal(wakeLock.getStatus().activeRequests, 0);
    assert.equal(gateway.getListenInfo().activeProxyRequests, 0);
  } finally {
    await gateway.stop();
  }
});

test('LoopbackGateway: /health returns compatible metadata when stopped/sleeping and merges live worker health + loopback CORS', async () => {
  const store = createFakeStore({
    settings: { queueMaxSize: 6, lazyWakeEnabled: true },
  });
  const supervisor = createFakeSupervisor({
    state: 'stopped',
    sleeping: true,
    accountSnapshot: { state: 'saved', model_count: 0, online: false, device_bound: false },
  });
  const wakeLock = createSpyWakeLock();
  const engineManager = createFakeEngineManager(true);

  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: supervisor,
    wakeLock,
    engineManager,
    version: '1.2.0',
    platformId: 'android-arm64',
  });

  const { port } = await gateway.start(0, { allowEphemeral: true });

  const workerServer = await startMockServer((req, res) => {
    if (req.url === '/health') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(
        JSON.stringify({
          service: 'ais-companion',
          version: '1.2.0',
          mode: 'online',
          service_state: 'running',
          protocol: 1,
          engine: 'mag-client-spidermonkey-online',
          base_url: `http://127.0.0.1:${workerServer.port}/v1`,
          listen_port: workerServer.port,
          account_state: 'online_ready',
          online_models: 5,
          queue_running: 1,
          queue_waiting: 2,
          queue_capacity: 6,
        }),
      );
      return;
    }
    res.writeHead(404);
    res.end();
  });

  try {
    // 1. Worker sleeping/stopped -> still 200 with plugin metadata
    const sleepingRes = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/health',
      headers: { Host: `127.0.0.1:${port}` },
    });
    assert.equal(sleepingRes.statusCode, 200);
    assert.equal(sleepingRes.headers['access-control-allow-origin'], undefined);
    assert.equal(sleepingRes.headers['vary'], 'Origin');
    assert.equal(sleepingRes.json.ok, true);
    assert.equal(sleepingRes.json.service, 'ais-companion');
    assert.equal(sleepingRes.json.protocol, 1);
    assert.equal(sleepingRes.json.version, '1.2.0');
    assert.equal(sleepingRes.json.host_mode, 'st-server-plugin');
    assert.equal(sleepingRes.json.platform_id, 'android-arm64');
    assert.equal(sleepingRes.json.worker_alive, false);
    assert.equal(sleepingRes.json.sleeping, true);
    assert.equal(sleepingRes.json.lazy_wake_enabled, true);
    assert.equal(sleepingRes.json.engine_ready, true);
    assert.equal(sleepingRes.json.mode, 'offline-fixture');
    assert.equal(sleepingRes.json.service_state, 'stopped');
    assert.equal(sleepingRes.json.account_state, 'saved');
    assert.equal(sleepingRes.json.queue_capacity, 6);
    assert.equal(sleepingRes.json.listen_port, port);

    // 2. Worker alive -> queries internal /health and merges while preserving gateway listen_port/base_url
    supervisor.setState({
      state: 'running',
      sleeping: false,
      internalPort: workerServer.port,
      internalBaseUrl: `http://127.0.0.1:${workerServer.port}/v1`,
    });

    const liveRes = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/health',
      headers: {
        Host: `127.0.0.1:${port}`,
        Origin: 'http://127.0.0.1:8000',
      },
    });
    assert.equal(liveRes.statusCode, 200);
    assert.equal(liveRes.headers['access-control-allow-origin'], 'http://127.0.0.1:8000');
    assert.equal(liveRes.json.worker_alive, true);
    assert.equal(liveRes.json.sleeping, false);
    assert.equal(liveRes.json.mode, 'online');
    assert.equal(liveRes.json.engine, 'mag-client-spidermonkey-online');
    assert.equal(liveRes.json.account_state, 'online_ready');
    assert.equal(liveRes.json.online_models, 5);
    assert.equal(liveRes.json.queue_waiting, 2);
    assert.equal(liveRes.json.listen_port, port, 'Must expose gateway port, not internal ephemeral port');
    assert.equal(liveRes.json.base_url, `http://127.0.0.1:${port}/v1`);

    // 3. CORS loopback Origin checks & OPTIONS preflight
    for (const origin of ['http://localhost:8000', 'http://[::1]:8000', 'http://127.0.0.1']) {
      const optRes = await rawHttpRequest({
        port,
        method: 'OPTIONS',
        path: '/health',
        headers: {
          Host: `127.0.0.1:${port}`,
          Origin: origin,
          'Access-Control-Request-Method': 'GET',
        },
      });
      assert.equal(optRes.statusCode, 204, `Expected 204 preflight for ${origin}`);
      assert.equal(optRes.headers['access-control-allow-origin'], origin);
    }

    const evilGet = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/health',
      headers: {
        Host: `127.0.0.1:${port}`,
        Origin: 'http://evil.example:8000',
      },
    });
    assert.equal(evilGet.statusCode, 403);
    assert.equal(evilGet.headers['access-control-allow-origin'], undefined);

    const evilOpt = await rawHttpRequest({
      port,
      method: 'OPTIONS',
      path: '/health',
      headers: {
        Host: `127.0.0.1:${port}`,
        Origin: 'http://evil.example',
        'Access-Control-Request-Method': 'GET',
      },
    });
    assert.equal(evilOpt.statusCode, 403);
    assert.equal(evilOpt.headers['access-control-allow-origin'], undefined);

    const noOriginOpt = await rawHttpRequest({
      port,
      method: 'OPTIONS',
      path: '/health',
      headers: {
        Host: `127.0.0.1:${port}`,
      },
    });
    assert.equal(noOriginOpt.statusCode, 403);

    assert.equal(supervisor.calls.ensureRunning.length, 0);
  } finally {
    await workerServer.close();
    await gateway.stop();
  }
});

test('LoopbackGateway (Review Focus #3): Single-Flight lazy wake merges concurrent requests + enforces state guards', async () => {
  const store = createFakeStore();
  const supervisor = createFakeSupervisor({ state: 'stopped', sleeping: true });
  const wakeLock = createSpyWakeLock();
  const engineManager = createFakeEngineManager(true);

  let workerRequestCount = 0;
  const workerServer = await startMockServer((req, res) => {
    workerRequestCount += 1;
    assert.equal(req.headers.host, `127.0.0.1:${workerServer.port}`);
    assert.equal(req.headers.authorization, `Bearer ${store.getPairingKey()}`);
    if (req.url === '/v1/models') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ object: 'list', data: [{ id: 'ais-offline', object: 'model' }] }));
      return;
    }
    res.writeHead(404);
    res.end();
  });

  let wakeStartCount = 0;
  supervisor.setEnsureRunningImpl(async (opts) => {
    wakeStartCount += 1;
    assert.equal(opts.allowFromManualStop, false);
    assert.equal(opts.waitForAccountMs, 12000);
    await sleep(60);
    supervisor.setState({
      state: 'running',
      sleeping: false,
      internalPort: workerServer.port,
      internalBaseUrl: `http://127.0.0.1:${workerServer.port}/v1`,
    });
    return {
      ok: true,
      state: 'running',
      internalPort: workerServer.port,
      internalBaseUrl: `http://127.0.0.1:${workerServer.port}/v1`,
    };
  });

  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: supervisor,
    wakeLock,
    engineManager,
  });

  const { port } = await gateway.start(0, { allowEphemeral: true });

  try {
    // Fire 2 concurrent authorized /v1/models requests while worker is sleeping
    const [r1, r2] = await Promise.all([
      rawHttpRequest({
        port,
        method: 'GET',
        path: '/v1/models',
        headers: { Host: `127.0.0.1:${port}`, Authorization: `Bearer ${store.getPairingKey()}` },
      }),
      rawHttpRequest({
        port,
        method: 'GET',
        path: '/v1/models',
        headers: { Host: `127.0.0.1:${port}`, Authorization: `Bearer ${store.getPairingKey()}` },
      }),
    ]);

    assert.equal(r1.statusCode, 200);
    assert.equal(r2.statusCode, 200);
    assert.equal(r1.json?.object, 'list');
    assert.equal(r2.json?.object, 'list');
    assert.equal(wakeStartCount, 1, 'Concurrent lazy wake must start worker exactly once');
    assert.equal(workerRequestCount, 2);
    assert.equal(wakeLock.beginCount, 0, '/v1/models does not acquire chat WakeLock');
    assert.equal(gateway.getListenInfo().activeProxyRequests, 0);

    // manuallyStopped -> 503 service_not_running (NO wake)
    supervisor.setState({ state: 'stopped', sleeping: false, manuallyStopped: true, internalPort: 0 });
    const manualRes = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/v1/models',
      headers: { Host: `127.0.0.1:${port}`, Authorization: `Bearer ${store.getPairingKey()}` },
    });
    assert.equal(manualRes.statusCode, 503);
    assert.equal(manualRes.json?.error?.code, 'service_not_running');
    assert.equal(wakeStartCount, 1);

    // reauth_required -> 401 reauth_required (NO wake)
    supervisor.setState({ state: 'reauth_required', manuallyStopped: false, internalPort: 0 });
    const reauthRes = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/v1/models',
      headers: { Host: `127.0.0.1:${port}`, Authorization: `Bearer ${store.getPairingKey()}` },
    });
    assert.equal(reauthRes.statusCode, 401);
    assert.equal(reauthRes.json?.error?.code, 'reauth_required');
    assert.equal(wakeStartCount, 1);

    // fatal_error -> 500 fatal_error (NO wake)
    supervisor.setState({ state: 'fatal_error', internalPort: 0 });
    const fatalRes = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/v1/models',
      headers: { Host: `127.0.0.1:${port}`, Authorization: `Bearer ${store.getPairingKey()}` },
    });
    assert.equal(fatalRes.statusCode, 500);
    assert.equal(fatalRes.json?.error?.code, 'fatal_error');
    assert.equal(wakeStartCount, 1);

    // engine not installed -> 503 engine_not_installed (NO wake)
    supervisor.setState({ state: 'stopped', sleeping: false, manuallyStopped: false, internalPort: 0 });
    engineManager.setInstalled(false);
    const noEngineRes = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/v1/models',
      headers: { Host: `127.0.0.1:${port}`, Authorization: `Bearer ${store.getPairingKey()}` },
    });
    assert.equal(noEngineRes.statusCode, 503);
    assert.equal(noEngineRes.json?.error?.code, 'engine_not_installed');
    assert.equal(wakeStartCount, 1);
    engineManager.setInstalled(true);

    // lazyWakeEnabled === false -> 503 service_not_running (NO wake)
    store.patchSettings({ lazyWakeEnabled: false });
    const noLazyRes = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/v1/models',
      headers: { Host: `127.0.0.1:${port}`, Authorization: `Bearer ${store.getPairingKey()}` },
    });
    assert.equal(noLazyRes.statusCode, 503);
    assert.equal(noLazyRes.json?.error?.code, 'service_not_running');
    assert.equal(wakeStartCount, 1);

    // ensureRunning returning reauth_required during wake -> 401
    store.patchSettings({ lazyWakeEnabled: true });
    supervisor.setEnsureRunningImpl(async () => ({
      ok: false,
      state: 'reauth_required',
      error_code: 'reauth_required',
      error: 'Account expired',
    }));
    const wakeReauthRes = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/v1/models',
      headers: { Host: `127.0.0.1:${port}`, Authorization: `Bearer ${store.getPairingKey()}` },
    });
    assert.equal(wakeReauthRes.statusCode, 401);
    assert.equal(wakeReauthRes.json?.error?.code, 'reauth_required');
  } finally {
    await workerServer.close();
    await gateway.stop();
  }
});

test('LoopbackGateway (Review Focus #3): zero-buffer SSE streaming + mid-stream Abort propagation + WakeLock release', async () => {
  const store = createFakeStore();
  const wakeCommands = [];
  const wakeLock = new WakeLockController({
    isTermux: true,
    mode: 'auto',
    releaseDelayMs: 60,
    maxHoldMs: 5000,
    commandExistsFn: () => true,
    spawnFn: (cmd) => {
      wakeCommands.push(cmd);
      return { on() {}, unref() {} };
    },
  });

  let upstreamClosedAt = 0;
  let resolveUpstreamClosed;
  const upstreamClosedPromise = new Promise((resolve) => {
    resolveUpstreamClosed = resolve;
  });

  const sseServer = await startMockServer((req, res) => {
    if (req.method === 'POST' && req.url === '/v1/chat/completions') {
      const chunks = [];
      req.on('data', (c) => chunks.push(c));
      req.on('end', () => {
        res.writeHead(200, {
          'Content-Type': 'text/event-stream; charset=utf-8',
          'Cache-Control': 'no-store',
        });
        res.flushHeaders();
        res.write('data: {"id":"chatcmpl-1","choices":[{"delta":{"content":"chunk-1"}}]}\n\n');

        // Hold stream open until client aborts!
        const markClosed = () => {
          if (!upstreamClosedAt) {
            upstreamClosedAt = Date.now();
            resolveUpstreamClosed();
          }
        };
        res.once('close', markClosed);
        req.once('close', () => {
          if (!res.writableEnded) {
            markClosed();
          }
        });
      });
      return;
    }
    res.writeHead(404);
    res.end();
  });

  const supervisor = createFakeSupervisor({
    state: 'running',
    internalPort: sseServer.port,
    internalBaseUrl: `http://127.0.0.1:${sseServer.port}/v1`,
  });
  const engineManager = createFakeEngineManager(true);

  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: supervisor,
    wakeLock,
    engineManager,
  });

  const { port } = await gateway.start(0, { allowEphemeral: true });

  try {
    const ac = new AbortController();
    const response = await fetch(`http://127.0.0.1:${port}/v1/chat/completions`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${store.getPairingKey()}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({
        model: 'ais-offline',
        stream: true,
        messages: [{ role: 'user', content: 'hi' }],
      }),
      signal: ac.signal,
    });

    assert.equal(response.status, 200);
    assert.equal(response.headers.get('x-accel-buffering'), 'no');
    assert.ok(response.headers.get('content-type')?.includes('text/event-stream'));

    // Read chunk 1 immediately while upstream holds connection open!
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    const firstRead = await Promise.race([
      reader.read(),
      sleep(1000).then(() => {
        throw new Error('Timed out waiting for zero-buffer SSE chunk 1');
      }),
    ]);
    assert.equal(firstRead.done, false);
    const chunkText = decoder.decode(firstRead.value);
    assert.ok(chunkText.includes('chunk-1'), `Expected chunk-1 in "${chunkText}"`);

    // While streaming is active, WakeLock & activeProxyRequests must be 1
    assert.equal(wakeLock.getStatus().activeRequests, 1);
    assert.equal(wakeLock.getStatus().held, true);
    assert.equal(gateway.getListenInfo().activeProxyRequests, 1);
    assert.ok(wakeCommands.includes('termux-wake-lock'));

    // Abort mid-stream
    const abortTime = Date.now();
    ac.abort();
    await reader.cancel().catch(() => {});

    // Upstream MUST see close within 500ms
    await Promise.race([
      upstreamClosedPromise,
      sleep(500).then(() => {
        throw new Error('Upstream SSE server did not receive close within 500ms after client abort');
      }),
    ]);
    assert.ok(upstreamClosedAt - abortTime < 500, `Upstream close took ${upstreamClosedAt - abortTime}ms`);

    // Cleanup must release WakeLock activeRequests and gateway activeProxyRequests to 0
    await waitFor(
      () => wakeLock.getStatus().activeRequests === 0 && gateway.getListenInfo().activeProxyRequests === 0,
      { timeoutMs: 500, label: 'WakeLock and activeProxyRequests release' },
    );
    assert.equal(supervisor.calls.activeRequestCounts.at(-1), 0);

    // After releaseDelayMs (60ms), WakeLock unlocks
    await waitFor(() => wakeLock.getStatus().held === false, {
      timeoutMs: 500,
      label: 'WakeLock delayed unlock',
    });
    assert.ok(wakeCommands.includes('termux-wake-unlock'));

    // Also verify 413 body_too_large (> 32 MiB) does not wake or leak WakeLock
    const hugeBody = Buffer.alloc(32 * 1024 * 1024 + 1024, 0x61);
    const oversizedRes = await rawHttpRequest({
      port,
      method: 'POST',
      path: '/v1/chat/completions',
      headers: {
        Host: `127.0.0.1:${port}`,
        Authorization: `Bearer ${store.getPairingKey()}`,
        'Content-Type': 'application/json',
        'Content-Length': String(hugeBody.length),
      },
      body: hugeBody,
    });
    assert.equal(oversizedRes.statusCode, 413);
    assert.equal(oversizedRes.json?.error?.code, 'body_too_large');
    assert.equal(wakeLock.getStatus().activeRequests, 0);
    assert.equal(gateway.getListenInfo().activeProxyRequests, 0);
  } finally {
    wakeLock.dispose();
    await sseServer.close();
    await gateway.stop();
  }
});

test('LoopbackGateway: 1-time ECONNREFUSED transparent recovery replays request + 502/503 debounced notifyNetworkChanged', async () => {
  const store = createFakeStore();
  const wakeLock = createSpyWakeLock();
  const engineManager = createFakeEngineManager(true);

  // Dead server A: allocate port and immediately close it so it refuses connections
  const deadPort = await allocateFreePort();

  // Recovery server B: started when ensureRunning() is invoked
  let recoveryServer = null;
  let receivedBody = '';
  let nextStatusCode = 200;

  const supervisor = createFakeSupervisor({
    state: 'running',
    internalPort: deadPort,
    internalBaseUrl: `http://127.0.0.1:${deadPort}/v1`,
  });

  supervisor.setEnsureRunningImpl(async () => {
    if (!recoveryServer) {
      recoveryServer = await startMockServer((req, res) => {
        const chunks = [];
        req.on('data', (c) => chunks.push(c));
        req.on('end', () => {
          receivedBody = Buffer.concat(chunks).toString('utf8');
          res.writeHead(nextStatusCode, { 'Content-Type': 'application/json' });
          if (nextStatusCode === 200) {
            res.end(
              JSON.stringify({
                id: 'chatcmpl-recovered',
                object: 'chat.completion',
                choices: [{ index: 0, message: { role: 'assistant', content: 'recovered-ok' } }],
              }),
            );
          } else {
            res.end(
              JSON.stringify({
                error: { message: 'Upstream transient failure', type: 'network_error', code: 'network_error' },
              }),
            );
          }
        });
      });
    }
    supervisor.setState({
      state: 'running',
      internalPort: recoveryServer.port,
      internalBaseUrl: `http://127.0.0.1:${recoveryServer.port}/v1`,
    });
    return {
      ok: true,
      state: 'running',
      internalPort: recoveryServer.port,
      internalBaseUrl: `http://127.0.0.1:${recoveryServer.port}/v1`,
    };
  });

  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: supervisor,
    wakeLock,
    engineManager,
  });

  const { port } = await gateway.start(0, { allowEphemeral: true });

  try {
    const payload = JSON.stringify({
      model: 'ais-offline',
      stream: false,
      messages: [{ role: 'user', content: 'replay me verbatim' }],
    });

    const res = await rawHttpRequest({
      port,
      method: 'POST',
      path: '/v1/chat/completions',
      headers: {
        Host: `127.0.0.1:${port}`,
        Authorization: `Bearer ${store.getPairingKey()}`,
        'Content-Type': 'application/json',
        'Content-Length': String(Buffer.byteLength(payload)),
      },
      body: payload,
    });

    assert.equal(res.statusCode, 200);
    assert.equal(res.json?.id, 'chatcmpl-recovered');
    assert.equal(receivedBody, payload, 'Replayed POST body must match original verbatim');
    assert.equal(supervisor.calls.ensureRunning.length, 1);
    assert.equal(wakeLock.getStatus().activeRequests, 0);
    assert.equal(gateway.getListenInfo().activeProxyRequests, 0);

    // 502/503 triggers debounced notifyNetworkChanged('gateway_upstream_error')
    nextStatusCode = 502;
    const errRes1 = await rawHttpRequest({
      port,
      method: 'POST',
      path: '/v1/chat/completions',
      headers: {
        Host: `127.0.0.1:${port}`,
        Authorization: `Bearer ${store.getPairingKey()}`,
        'Content-Type': 'application/json',
      },
      body: payload,
    });
    assert.equal(errRes1.statusCode, 502);

    nextStatusCode = 503;
    const errRes2 = await rawHttpRequest({
      port,
      method: 'POST',
      path: '/v1/chat/completions',
      headers: {
        Host: `127.0.0.1:${port}`,
        Authorization: `Bearer ${store.getPairingKey()}`,
        'Content-Type': 'application/json',
      },
      body: payload,
    });
    assert.equal(errRes2.statusCode, 503);

    // Debounced to 1 call within 5s window
    assert.deepEqual(supervisor.calls.notifyNetworkChanged, ['gateway_upstream_error']);

    // Persistent ECONNREFUSED even after retry returns 502 without infinite loop
    const deadPort2 = await allocateFreePort();
    supervisor.setState({ state: 'running', internalPort: deadPort2 });
    supervisor.setEnsureRunningImpl(async () => ({
      ok: true,
      state: 'running',
      internalPort: deadPort2,
      internalBaseUrl: `http://127.0.0.1:${deadPort2}/v1`,
    }));

    const failRes = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/v1/diagnostics',
      headers: {
        Host: `127.0.0.1:${port}`,
        Authorization: `Bearer ${store.getPairingKey()}`,
      },
    });
    assert.equal(failRes.statusCode, 502);
    assert.equal(gateway.getListenInfo().activeProxyRequests, 0);
  } finally {
    if (recoveryServer) {
      await recoveryServer.close();
    }
    await gateway.stop();
  }
});

test('LoopbackGateway: switchPort hot-swap succeeds, stops old port, and rolls back cleanly on conflict', async () => {
  const store = createFakeStore();
  const supervisor = createFakeSupervisor({ state: 'stopped' });
  const wakeLock = createSpyWakeLock();
  const engineManager = createFakeEngineManager(true);
  const listenEvents = [];

  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: supervisor,
    wakeLock,
    engineManager,
    onListenChanged: (info) => listenEvents.push(info),
  });

  // Invalid port rejected by start()
  await assert.rejects(() => gateway.start(80), (err) => err?.code === 'invalid_input');
  await assert.rejects(() => gateway.start(70000), (err) => err?.code === 'invalid_input');
  await assert.rejects(() => gateway.start(0), (err) => err?.code === 'invalid_input');

  const port1 = await allocateFreePort();
  const started = await gateway.start(port1);
  assert.equal(started.port, port1);

  // Occupy a busy port on 127.0.0.1
  const busyServer = net.createServer();
  await new Promise((resolve, reject) => {
    busyServer.once('error', reject);
    busyServer.listen(0, '127.0.0.1', () => resolve());
  });
  const busyPort = busyServer.address().port;

  try {
    // 1. Same port is a clean no-op
    const sameRes = await gateway.switchPort(port1);
    assert.deepEqual(sameRes, {
      ok: true,
      port: port1,
      baseUrl: `http://127.0.0.1:${port1}/v1`,
    });
    assert.equal(listenEvents.length, 0);

    // 2. Invalid port returns error_code without disrupting port1
    const invalidRes = await gateway.switchPort(443);
    assert.equal(invalidRes.ok, false);
    assert.equal(invalidRes.error_code, 'invalid_input');

    // 3. Conflict rollback: target busyPort occupied -> port_unavailable, old port1 stays serving!
    const conflictRes = await gateway.switchPort(busyPort);
    assert.equal(conflictRes.ok, false);
    assert.equal(conflictRes.error_code, 'port_unavailable');
    assert.equal(gateway.getListenInfo().port, port1);
    assert.equal(listenEvents.length, 0);

    const stillServingRes = await rawHttpRequest({
      port: port1,
      method: 'GET',
      path: '/health',
      headers: { Host: `127.0.0.1:${port1}` },
    });
    assert.equal(stillServingRes.statusCode, 200);
    assert.equal(stillServingRes.json?.listen_port, port1);

    // 4. Successful hot-swap to port2: new port serves, old port stops accepting connections
    const port2 = await allocateFreePort();
    assert.notEqual(port2, port1);

    const swapRes = await gateway.switchPort(port2);
    assert.deepEqual(swapRes, {
      ok: true,
      port: port2,
      baseUrl: `http://127.0.0.1:${port2}/v1`,
      reconfigure_client_hint: true,
    });
    assert.equal(gateway.getListenInfo().port, port2);
    assert.equal(gateway.getListenInfo().baseUrl, `http://127.0.0.1:${port2}/v1`);
    assert.equal(listenEvents.length, 1);
    assert.equal(listenEvents[0].port, port2);

    const newPortRes = await rawHttpRequest({
      port: port2,
      method: 'GET',
      path: '/health',
      headers: { Host: `127.0.0.1:${port2}` },
    });
    assert.equal(newPortRes.statusCode, 200);
    assert.equal(newPortRes.json?.listen_port, port2);

    // Old port1 must refuse new connections
    await assert.rejects(
      () =>
        rawHttpRequest({
          port: port1,
          method: 'GET',
          path: '/health',
          headers: { Host: `127.0.0.1:${port1}` },
        }),
      (err) => err?.code === 'ECONNREFUSED' || err?.code === 'ECONNRESET',
    );
  } finally {
    await new Promise((resolve) => busyServer.close(() => resolve()));
    await gateway.stop();
  }

  // Starting a fresh gateway on an occupied port rejects with port_unavailable
  const blocker = net.createServer();
  await new Promise((resolve, reject) => {
    blocker.once('error', reject);
    blocker.listen(0, '127.0.0.1', () => resolve());
  });
  const blockedPort = blocker.address().port;
  try {
    await assert.rejects(() => gateway.start(blockedPort), (err) => err?.code === 'port_unavailable');
  } finally {
    await new Promise((resolve) => blocker.close(() => resolve()));
  }
});

test('LoopbackGateway: end-to-end integration with real EncryptedStore + WorkerSupervisor + WakeLockController', async () => {
  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-gateway-e2e-'));
  const store = new EncryptedStore(tmpDir);
  await store.init();

  const workerScript = path.join(tmpDir, 'mini-worker.mjs');
  await fs.writeFile(
    workerScript,
    `
import http from 'node:http';
import readline from 'node:readline';

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
let server = null;
let pairingKey = '';

rl.on('line', (line) => {
  if (!server) {
    const cfg = JSON.parse(line);
    pairingKey = cfg.pairingKey;
    server = http.createServer((req, res) => {
      if (req.url === '/health') {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({
          service: 'ais-companion',
          version: '1.2.0',
          mode: 'offline-fixture',
          service_state: 'running',
          protocol: 1,
          engine: 'mini-worker-fixture',
          account_state: 'empty',
          online_models: 0,
          queue_waiting: 0,
          queue_capacity: 4,
        }));
        return;
      }
      if (req.headers.authorization !== 'Bearer ' + pairingKey) {
        res.writeHead(401, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ error: { message: 'unauthorized', type: 'unauthorized', code: 'unauthorized' } }));
        return;
      }
      if (req.method === 'GET' && req.url === '/v1/models') {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ object: 'list', data: [{ id: 'ais-offline', object: 'model', owned_by: 'local-fixture' }] }));
        return;
      }
      if (req.method === 'GET' && req.url === '/v1/diagnostics') {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ state: 'running', engine: 'mini-worker-fixture' }));
        return;
      }
      res.writeHead(404);
      res.end();
    });
    server.listen(0, '127.0.0.1', () => {
      const p = server.address().port;
      process.stdout.write('ready http://127.0.0.1:' + p + '/v1\\n');
    });
  }
});
rl.on('close', () => {
  if (server) {
    server.close(() => process.exit(0));
    server.closeAllConnections?.();
  } else {
    process.exit(0);
  }
});
`,
    'utf8',
  );

  let spawnCount = 0;
  const engineManager = {
    getStatus: () => ({ installed: true, binaryPath: workerScript }),
    rescan: async () => ({ installed: true, binaryPath: workerScript }),
  };
  const wakeLock = new WakeLockController({ isTermux: false, mode: 'auto' });
  const supervisor = new WorkerSupervisor({
    store,
    engineManager,
    wakeLock,
    spawnFn: (bin, args, opts) => {
      spawnCount += 1;
      return spawn(process.execPath, [bin, ...args], opts);
    },
  });

  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: supervisor,
    wakeLock,
    engineManager,
    platformId: 'windows-amd64',
  });

  const { port } = await gateway.start(0, { allowEphemeral: true });

  try {
    // 1. Unauthorized request does not spawn worker
    const unauth = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/v1/models',
      headers: { Host: `127.0.0.1:${port}` },
    });
    assert.equal(unauth.statusCode, 401);
    assert.equal(spawnCount, 0);
    assert.equal(supervisor.getState().state, 'not_started');

    // 2. Two concurrent authorized requests trigger Single-Flight lazy wake (1 spawn)
    const [m1, m2] = await Promise.all([
      rawHttpRequest({
        port,
        method: 'GET',
        path: '/v1/models',
        headers: { Host: `127.0.0.1:${port}`, Authorization: `Bearer ${store.getPairingKey()}` },
      }),
      rawHttpRequest({
        port,
        method: 'GET',
        path: '/v1/diagnostics',
        headers: { Host: `127.0.0.1:${port}`, Authorization: `Bearer ${store.getPairingKey()}` },
      }),
    ]);

    assert.equal(m1.statusCode, 200);
    assert.equal(m1.json?.data?.[0]?.id, 'ais-offline');
    assert.equal(m2.statusCode, 200);
    assert.equal(m2.json?.engine, 'mini-worker-fixture');
    assert.equal(spawnCount, 1);

    // 3. /health now reports worker_alive: true
    const health = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/health',
      headers: { Host: `127.0.0.1:${port}` },
    });
    assert.equal(health.statusCode, 200);
    assert.equal(health.json.worker_alive, true);
    assert.equal(health.json.engine, 'mini-worker-fixture');
    assert.equal(health.json.listen_port, port);
  } finally {
    await gateway.stop();
    await supervisor.dispose();
    wakeLock.dispose();
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('LoopbackGateway: edge-case resilience (abort during wake, upstream mid-SSE crash, chunked >32MiB, cookie strip)', async () => {
  const store = createFakeStore();
  const wakeLock = createSpyWakeLock();
  const engineManager = createFakeEngineManager(true);

  let receivedCookieHeader = 'UNSET';
  let crashMidStream = false;

  const workerServer = await startMockServer((req, res) => {
    receivedCookieHeader = req.headers.cookie;
    if (req.url === '/v1/chat/completions') {
      req.resume();
      req.on('end', () => {
        if (crashMidStream) {
          res.writeHead(200, { 'Content-Type': 'text/event-stream; charset=utf-8' });
          res.flushHeaders();
          res.write('data: {"choices":[{"delta":{"content":"partial"}}]}\n\n');
          setTimeout(() => {
            res.socket?.destroy();
          }, 25);
          return;
        }
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ id: 'ok', choices: [] }));
      });
      return;
    }
    res.writeHead(404);
    res.end();
  });

  const supervisor = createFakeSupervisor({ state: 'stopped', sleeping: true });
  let resolveWakeGate;
  supervisor.setEnsureRunningImpl(async () => {
    await new Promise((r) => {
      resolveWakeGate = r;
    });
    supervisor.setState({
      state: 'running',
      sleeping: false,
      internalPort: workerServer.port,
      internalBaseUrl: `http://127.0.0.1:${workerServer.port}/v1`,
    });
    return {
      ok: true,
      state: 'running',
      internalPort: workerServer.port,
      internalBaseUrl: `http://127.0.0.1:${workerServer.port}/v1`,
    };
  });

  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: supervisor,
    wakeLock,
    engineManager,
  });
  const { port } = await gateway.start(0, { allowEphemeral: true });

  try {
    // 1. Client aborts DURING async lazy wake -> zero WakeLock / activeProxyRequests leak
    const ac = new AbortController();
    const abortedFetch = fetch(`http://127.0.0.1:${port}/v1/chat/completions`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${store.getPairingKey()}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({ model: 'ais-offline', messages: [{ role: 'user', content: 'abort-during-wake' }] }),
      signal: ac.signal,
    }).catch(() => null);

    await waitFor(() => typeof resolveWakeGate === 'function', {
      timeoutMs: 1000,
      label: 'ensureRunning entered',
    });
    ac.abort();
    await abortedFetch;
    await sleep(30);
    resolveWakeGate();
    await sleep(30);

    assert.equal(wakeLock.beginCount, 0, 'Client aborted during wake must NOT acquire WakeLock');
    assert.equal(wakeLock.getStatus().activeRequests, 0);
    assert.equal(gateway.getListenInfo().activeProxyRequests, 0);

    // 2. Cookie header is stripped before proxying to internal worker
    const cookieRes = await rawHttpRequest({
      port,
      method: 'POST',
      path: '/v1/chat/completions',
      headers: {
        Host: `127.0.0.1:${port}`,
        Authorization: `Bearer ${store.getPairingKey()}`,
        'Content-Type': 'application/json',
        Cookie: 'SID=sensitive-cookie-must-never-forward',
      },
      body: JSON.stringify({ model: 'ais-offline', messages: [{ role: 'user', content: 'cookie-check' }] }),
    });
    assert.equal(cookieRes.statusCode, 200);
    assert.equal(receivedCookieHeader, undefined, 'Client Cookie header must be stripped on proxy hop');

    // 3. Upstream SSE worker crashes mid-stream -> client terminates promptly & cleans up WakeLock
    crashMidStream = true;
    const crashResp = await fetch(`http://127.0.0.1:${port}/v1/chat/completions`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${store.getPairingKey()}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({ model: 'ais-offline', stream: true, messages: [{ role: 'user', content: 'crash' }] }),
    });
    assert.equal(crashResp.status, 200);
    const crashReader = crashResp.body.getReader();
    const first = await crashReader.read();
    assert.equal(first.done, false);
    assert.ok(new TextDecoder().decode(first.value).includes('partial'));
    // Next read should either throw or finish promptly (NOT hang!)
    await Promise.race([
      crashReader.read().catch(() => ({ done: true })),
      sleep(1000).then(() => {
        throw new Error('Client stream hung after upstream mid-stream crash');
      }),
    ]);
    await waitFor(
      () => wakeLock.getStatus().activeRequests === 0 && gateway.getListenInfo().activeProxyRequests === 0,
      { timeoutMs: 500, label: 'cleanup after upstream mid-stream crash' },
    );

    // 3b. > 8 MiB (9 MiB) multimodal image payload passes through cleanly under 32 MiB limit
    crashMidStream = false;
    const mediumBody = Buffer.from(
      JSON.stringify({
        model: 'ais-offline',
        stream: false,
        messages: [{ role: 'user', content: 'x'.repeat(9 * 1024 * 1024) }],
      }),
    );
    const mediumRes = await rawHttpRequest({
      port,
      method: 'POST',
      path: '/v1/chat/completions',
      headers: {
        Host: `127.0.0.1:${port}`,
        Authorization: `Bearer ${store.getPairingKey()}`,
        'Content-Type': 'application/json',
        'Content-Length': String(mediumBody.length),
      },
      body: mediumBody,
    });
    assert.equal(mediumRes.statusCode, 200);

    // 4. Chunked transfer encoding > 32 MiB (no Content-Length) -> 413 body_too_large
    const chunkedRes = await new Promise((resolve, reject) => {
      const req = http.request(
        {
          hostname: '127.0.0.1',
          port,
          method: 'POST',
          path: '/v1/chat/completions',
          headers: {
            Host: `127.0.0.1:${port}`,
            Authorization: `Bearer ${store.getPairingKey()}`,
            'Content-Type': 'application/json',
            'Transfer-Encoding': 'chunked',
          },
          agent: false,
        },
        (res) => {
          const bufs = [];
          res.on('data', (c) => bufs.push(c));
          res.on('end', () => {
            const raw = Buffer.concat(bufs).toString('utf8');
            resolve({ statusCode: res.statusCode, json: JSON.parse(raw) });
          });
        },
      );
      req.on('error', reject);
      const chunk = Buffer.alloc(1024 * 1024, 0x62);
      for (let i = 0; i < 33; i += 1) {
        req.write(chunk);
      }
      req.end();
    });
    assert.equal(chunkedRes.statusCode, 413);
    assert.equal(chunkedRes.json?.error?.code, 'body_too_large');
    assert.equal(wakeLock.getStatus().activeRequests, 0);
    assert.equal(gateway.getListenInfo().activeProxyRequests, 0);
  } finally {
    await workerServer.close();
    await gateway.stop();
  }
});

test('LoopbackGateway: real ais-service.exe smoke test (lazy wake + /v1/models + zero-buffer SSE streaming)', async (t) => {
  const realServiceExe = process.platform === 'win32' ? await resolveRealServiceExe() : null;
  if (!realServiceExe) {
    t.skip('Real ais-service.exe not present in dist/windows-1.3.0 or dist/windows-1.0.0');
    return;
  }

  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-gateway-real-'));
  const store = new EncryptedStore(tmpDir);
  await store.init();

  const engineManager = {
    getStatus: () => ({ installed: true, binaryPath: realServiceExe }),
    rescan: async () => ({ installed: true, binaryPath: realServiceExe }),
  };
  const wakeLock = new WakeLockController({ isTermux: false, mode: 'auto' });
  const supervisor = new WorkerSupervisor({ store, engineManager, wakeLock });
  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: supervisor,
    wakeLock,
    engineManager,
    platformId: 'windows-amd64',
  });

  const { port } = await gateway.start(0, { allowEphemeral: true });

  try {
    // Before wake: /health returns 200 with worker_alive: false
    const preHealth = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/health',
      headers: { Host: `127.0.0.1:${port}` },
    });
    assert.equal(preHealth.statusCode, 200);
    assert.equal(preHealth.json.worker_alive, false);

    // Authorized /v1/models lazy-wakes real ais-service.exe
    const modelsRes = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/v1/models',
      headers: {
        Host: `127.0.0.1:${port}`,
        Authorization: `Bearer ${store.getPairingKey()}`,
      },
    });
    assert.equal(modelsRes.statusCode, 200);
    assert.equal(modelsRes.json?.object, 'list');
    assert.ok(modelsRes.json?.data?.some((m) => m.id === 'ais-offline'));

    // Real SSE streaming chat completion via gateway -> ais-service.exe
    const sseResp = await fetch(`http://127.0.0.1:${port}/v1/chat/completions`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${store.getPairingKey()}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({
        model: 'ais-offline',
        stream: true,
        messages: [{ role: 'user', content: 'hello gateway' }],
      }),
    });
    assert.equal(sseResp.status, 200);
    assert.equal(sseResp.headers.get('x-accel-buffering'), 'no');
    assert.ok(sseResp.headers.get('content-type')?.includes('text/event-stream'));
    const fullSse = await sseResp.text();
    assert.ok(fullSse.includes('data: '), 'Expected SSE data frames');
    assert.ok(fullSse.includes('[DONE]'), 'Expected SSE [DONE] terminator');

    // Real base64 image input via gateway -> ais-service.exe (and remote URL 400 rejection)
    const pngB64 = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
    const visionResp = await fetch(`http://127.0.0.1:${port}/v1/chat/completions`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${store.getPairingKey()}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({
        model: 'ais-offline',
        stream: false,
        messages: [
          {
            role: 'user',
            content: [
              { type: 'text', text: 'gateway vision' },
              { type: 'image_url', image_url: { url: `data:image/png;base64,${pngB64}`, detail: 'high' } },
            ],
          },
        ],
      }),
    });
    assert.equal(visionResp.status, 200);
    const visionJson = await visionResp.json();
    assert.ok(visionJson?.choices?.[0]?.message?.content?.includes('本地响应'));

    const remoteImgResp = await fetch(`http://127.0.0.1:${port}/v1/chat/completions`, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${store.getPairingKey()}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({
        model: 'ais-offline',
        stream: false,
        messages: [
          {
            role: 'user',
            content: [{ type: 'image_url', image_url: { url: 'https://example.invalid/a.png' } }],
          },
        ],
      }),
    });
    assert.equal(remoteImgResp.status, 400);
    const remoteImgJson = await remoteImgResp.json();
    assert.equal(remoteImgJson?.error?.code, 'unsupported_image_url');

    // /health now reflects real running ais-service.exe
    const postHealth = await rawHttpRequest({
      port,
      method: 'GET',
      path: '/health',
      headers: { Host: `127.0.0.1:${port}` },
    });
    assert.equal(postHealth.statusCode, 200);
    assert.equal(postHealth.json.worker_alive, true);
    assert.equal(postHealth.json.listen_port, port);
    assert.equal(gateway.getListenInfo().activeProxyRequests, 0);
  } finally {
    await gateway.stop();
    await supervisor.dispose();
    wakeLock.dispose();
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});
