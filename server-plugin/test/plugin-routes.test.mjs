import test from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import fs from 'node:fs/promises';
import http from 'node:http';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import pluginDefault, { info, init, exit } from '../index.mjs';
import { PluginController } from '../src/controller.mjs';
import { explainErrorFallback, buildPluginDiagnosticReport } from '../src/diagnostics.mjs';
import { mountRoutes } from '../src/routes.mjs';
import { EncryptedStore } from '../src/storage.mjs';
import { WakeLockController } from '../src/wakelock.mjs';
import { EngineManager } from '../src/engine-manager.mjs';
import { WorkerSupervisor } from '../src/worker-supervisor.mjs';
import { LoopbackGateway } from '../src/gateway.mjs';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const PLUGIN_DIR = path.resolve(__dirname, '..');

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function waitFor(predicate, { timeoutMs = 4000, intervalMs = 20, label = 'condition' } = {}) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (await predicate()) {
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

function isPortListening(port) {
  return new Promise((resolve) => {
    const sock = net.connect({ host: '127.0.0.1', port });
    sock.once('connect', () => {
      sock.destroy();
      resolve(true);
    });
    sock.once('error', () => {
      sock.destroy();
      resolve(false);
    });
  });
}

function isPidAlive(pid) {
  if (!Number.isInteger(pid) || pid <= 0) return false;
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

/**
 * Minimal Express-compatible router (supports .use/.get/.post + .stack like Express Router)
 * for verifying zero-dependency route mounting without requiring Express to be installed.
 */
function createMinimalExpressRouter() {
  const routes = [];
  const middlewares = [];
  const stack = [];

  const router = {
    stack,
    use(fn) {
      middlewares.push(fn);
      stack.push({ type: 'middleware', fn });
      return router;
    },
    get(routePath, ...handlers) {
      routes.push({ method: 'GET', path: routePath, handlers });
      stack.push({ type: 'route', method: 'GET', path: routePath, handlers });
      return router;
    },
    post(routePath, ...handlers) {
      routes.push({ method: 'POST', path: routePath, handlers });
      stack.push({ type: 'route', method: 'POST', path: routePath, handlers });
      return router;
    },
    handle(req, res) {
      const urlObj = new URL(req.url || '/', 'http://127.0.0.1');
      const pathname = urlObj.pathname;
      const method = (req.method || 'GET').toUpperCase();
      const match = routes.find((r) => r.method === method && r.path === pathname);
      const chain = [...middlewares, ...(match ? match.handlers : [])];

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
        const fn = chain[idx++];
        if (!fn) return;
        try {
          const maybePromise = fn(req, res, next);
          if (maybePromise && typeof maybePromise.catch === 'function') {
            maybePromise.catch(next);
          }
        } catch (syncErr) {
          next(syncErr);
        }
      };
      next();
    },
  };

  return router;
}

async function startRouterServer(router, { userProvider = () => undefined, preParseJson = false } = {}) {
  const server = http.createServer((req, res) => {
    const user = userProvider(req);
    if (user !== undefined) {
      req.user = user;
    }

    if (preParseJson && req.method === 'POST' && String(req.headers['content-type'] || '').includes('application/json')) {
      const chunks = [];
      req.on('data', (c) => chunks.push(c));
      req.on('end', () => {
        try {
          req.body = JSON.parse(Buffer.concat(chunks).toString('utf8'));
        } catch {
          req.body = undefined;
        }
        router.handle(req, res);
      });
      return;
    }

    router.handle(req, res);
  });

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

function httpRequest({ port, method = 'GET', path: reqPath = '/', headers = {}, body = null }) {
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
          const text = Buffer.concat(chunks).toString('utf8');
          let json = null;
          try {
            json = text ? JSON.parse(text) : null;
          } catch {
            json = null;
          }
          resolve({ statusCode: res.statusCode, headers: res.headers, text, json });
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

function rpcCall(port, action, params = {}) {
  const payload = JSON.stringify({ action, params });
  return httpRequest({
    port,
    method: 'POST',
    path: '/rpc',
    headers: {
      'Content-Type': 'application/json',
      'Content-Length': String(Buffer.byteLength(payload, 'utf8')),
    },
    body: payload,
  });
}

/**
 * Create a lightweight fake ais-service Node script that speaks the exact worker stdin/stdout
 * protocol (`ready`, `ctrl`/`ctrl_reply`, `ctrl_event`, `fixture_session`, `--check-account`,
 * `--validate-proxy`) and records child PIDs for orphan detection.
 */
async function createFakeWorkerScript(dir) {
  const scriptPath = path.join(dir, 'fake-ais-worker.mjs');
  const script = `
import http from 'node:http';
import readline from 'node:readline';

const args = process.argv.slice(2);
if (args.includes('--check-account')) {
  const chunks = [];
  process.stdin.on('data', (c) => chunks.push(c));
  process.stdin.on('end', () => {
    const text = Buffer.concat(chunks).toString('utf8');
    if (text.includes('__Secure-1PSID')) {
      const bound = text.includes('__Secure-1PSIDTS') ? 'bound' : 'unbound';
      process.stdout.write('stored_offline ' + bound + '\\n');
      process.exit(0);
    }
    if (text.includes('AIS_MOCK_SESSION')) {
      process.stdout.write('mock_ready unbound\\n');
      process.exit(0);
    }
    process.stdout.write('invalid unbound\\n');
    process.exit(0);
  });
} else if (args.includes('--validate-proxy')) {
  const chunks = [];
  process.stdin.on('data', (c) => chunks.push(c));
  process.stdin.on('end', () => {
    try {
      const cfg = JSON.parse(Buffer.concat(chunks).toString('utf8'));
      if (['system', 'direct', 'http', 'socks5'].includes(cfg.mode)) {
        process.stdout.write('ok\\n');
        process.exit(0);
      }
    } catch {}
    process.stdout.write('invalid\\n');
    process.exit(1);
  });
} else {
  let internalPort = 0;
  let internalBaseUrl = '';
  let startup = null;
  let fixtureExpiry = 0;
  let activeAccount = { state: 'empty', model_count: 0, online: false, device_bound: false };
  let models = [
    { id: 'gemini-2.5-pro', display_name: 'Gemini 2.5 Pro', status: 'available', hidden: false },
    { id: 'gemini-3.8-flash', display_name: 'Gemini 3.8 Flash', status: 'available', hidden: false },
  ];
  let history = [
    { request_id: 'req_1', timestamp_ms: Date.now(), model_id: 'gemini-2.5-pro', request_type: 'stream', queue_wait_ms: 0, first_byte_ms: 100, total_ms: 500, status: 'completed' },
  ];
  let scheduler = { running: 0, queued: 0, max_queue_size: 4, queue_timeout_ms: 60000 };
  let proxyRedacted = { mode: 'system', scheme: '', host: '', port: 0, has_auth: false };
  let eventSeq = 0;

  const server = http.createServer((req, res) => {
    if (req.url === '/health') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({
        ok: true,
        service: 'ais-companion',
        service_state: 'running',
        mode: activeAccount.online ? 'online' : 'offline-fixture',
        engine: 'fake-worker-engine',
        account_state: activeAccount.state,
        online_models: activeAccount.model_count,
      }));
      return;
    }
    res.writeHead(404);
    res.end();
  });

  function emitEvent(type, payload) {
    eventSeq += 1;
    process.stdout.write('ctrl_event ' + JSON.stringify({
      seq: eventSeq,
      type,
      timestamp_ms: Date.now(),
      payload,
    }) + '\\n');
  }

  function reply(id, ok, result, errorCode, error) {
    const obj = { id, ok };
    if (ok) obj.result = result;
    else {
      obj.error_code = errorCode || 'runtime_error';
      obj.error = error || 'error';
    }
    process.stdout.write('ctrl_reply ' + JSON.stringify(obj) + '\\n');
  }

  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  rl.on('line', (rawLine) => {
    const line = rawLine.trim();
    if (!line) return;

    if (!startup) {
      startup = JSON.parse(line);
      fixtureExpiry = startup.fixtureSessionExpiry || 0;
      scheduler.max_queue_size = startup.maxQueueSize ?? 4;
      scheduler.queue_timeout_ms = startup.queueTimeoutMs ?? 60000;
      server.listen(0, '127.0.0.1', () => {
        internalPort = server.address().port;
        internalBaseUrl = 'http://127.0.0.1:' + internalPort + '/v1';
        process.stdout.write('ready ' + internalBaseUrl + '\\n');
      });
      return;
    }

    if (line.startsWith('fixture_session ')) {
      fixtureExpiry = Number(line.slice('fixture_session '.length).trim()) || 0;
      emitEvent('config_changed', { reason: 'fixture_session_updated', fixture_session_active: fixtureExpiry > Date.now() });
      return;
    }

    if (line.startsWith('ctrl ')) {
      const req = JSON.parse(line.slice('ctrl '.length));
      const { id, method, params = {} } = req;
      switch (method) {
        case 'service.status':
          reply(id, true, {
            state: 'running',
            service_state: 'running',
            version: '1.1.0',
            base_url: internalBaseUrl,
            listen_port: internalPort,
            mode: activeAccount.online ? 'online' : 'offline-fixture',
            engine: 'fake-worker-engine',
            uptime_ms: 1234,
            account: activeAccount,
            queue: scheduler,
            proxy: proxyRedacted,
            recovery: { state: 'running', in_progress: false, network_available: true },
            latest_event_seq: eventSeq,
            dropped_events: 0,
          });
          break;
        case 'service.health_check':
          reply(id, true, {
            service_state: 'running',
            local_listener: 'ok',
            go_core: 'ok',
            control_channel: 'ok',
            upstream_network: params.probe_network ? 'verified_ok' : 'assumed_ready',
            active_account_auth: activeAccount.state,
            generation_runtime: 'healthy',
            upstream_verified_live: Boolean(params.probe_network),
            network_available: true,
            uptime_ms: 1234,
            checked_at_ms: Date.now(),
          });
          break;
        case 'service.recover':
          reply(id, true, { state: 'running', reason: params.reason || 'manual_recover', recovered: true });
          break;
        case 'diagnostics.get':
          reply(id, true, {
            service: 'ais-companion',
            version: '1.1.0',
            core_version: 'fake-1.1.0',
            abi: 'amd64',
            engine: 'fake-worker-engine',
            mode: activeAccount.online ? 'online' : 'offline-fixture',
            state: 'running',
            service_state: 'running',
            base_url: internalBaseUrl,
            listen_port: internalPort,
            uptime_ms: 1234,
            fixture_session_active: fixtureExpiry > Date.now(),
            account_id: activeAccount.account_id || '',
            account_state: activeAccount.state,
            account_device_bound: Boolean(activeAccount.device_bound),
            online_models: activeAccount.model_count,
            queue: scheduler,
            proxy: proxyRedacted,
            // Deliberately inject a fake secret key to test defensive redaction!
            password: 'LEAKED_WORKER_PASSWORD_SHOULD_BE_SCRUBBED',
            credentials_base64: 'LEAKED_BASE64_CRED',
          });
          break;
        case 'account.set_active':
          activeAccount = {
            account_id: params.account_id,
            display_name: params.display_name,
            state: 'online_ready',
            device_bound: false,
            model_count: models.length,
            online: true,
          };
          emitEvent('account_state_changed', activeAccount);
          reply(id, true, activeAccount);
          break;
        case 'account.clear_active':
          activeAccount = { state: 'empty', model_count: 0, online: false, device_bound: false };
          emitEvent('account_state_changed', activeAccount);
          reply(id, true, activeAccount);
          break;
        case 'account.verify':
          reply(id, true, { account_id: params.account_id, state: 'online_ready', model_count: models.length, online: true });
          break;
        case 'account.refresh':
          reply(id, true, activeAccount);
          break;
        case 'account.clear_cache':
          reply(id, true, { cleared: true, account_id: params.account_id || '' });
          break;
        case 'models.list':
          reply(id, true, models);
          break;
        case 'models.set_hidden':
          models = models.map((m) => m.id === params.model_id ? { ...m, hidden: Boolean(params.hidden), status: params.hidden ? 'hidden' : 'available' } : m);
          reply(id, true, { updated: true, models });
          break;
        case 'models.reset_states':
          models = models.map((m) => ({ ...m, hidden: params.include_hidden ? false : m.hidden, status: 'available' }));
          reply(id, true, models);
          break;
        case 'queue.cancel_active':
          reply(id, true, { cancelled: false });
          break;
        case 'history.list':
          reply(id, true, history.slice(0, params.limit || 50));
          break;
        case 'history.clear':
          history = [];
          reply(id, true, { cleared: true });
          break;
        case 'config.update_scheduler':
          scheduler = { ...scheduler, max_queue_size: params.max_queue_size, queue_timeout_ms: params.queue_timeout_ms };
          reply(id, true, scheduler);
          break;
        case 'config.update_proxy':
          proxyRedacted = {
            mode: params.proxy?.mode || 'system',
            scheme: params.proxy?.scheme || '',
            host: params.proxy?.host || '',
            port: params.proxy?.port || 0,
            has_auth: Boolean(params.proxy?.username || params.proxy?.password),
          };
          reply(id, true, { proxy: proxyRedacted, account: activeAccount });
          break;
        case 'config.reset_proxy':
          proxyRedacted = { mode: 'system', scheme: '', host: '', port: 0, has_auth: false };
          reply(id, true, { proxy: proxyRedacted, account: activeAccount });
          break;
        case 'config.test_proxy':
          reply(id, true, { ok: true, message: '代理连通测试通过', latency_ms: 42 });
          break;
        case 'errors.explain':
          reply(id, true, { code: params.code || 'ok', http_status: 502, category: 'upstream', title: '工作进程解释', message: '来自核心的解释', suggestion: '重试' });
          break;
        default:
          reply(id, false, null, 'not_found', 'Unknown method: ' + method);
      }
    }
  });

  rl.on('close', () => {
    server.close(() => process.exit(0));
    server.closeAllConnections?.();
  });
}
`;
  await fs.writeFile(scriptPath, script, 'utf8');
  return scriptPath;
}

function createFakeEngineManager(binaryPath, installed = true) {
  let isInstalled = installed;
  let progressFn = null;
  let downloadCancelled = false;
  return {
    setOnProgress(fn) {
      progressFn = fn;
    },
    emitFakeProgress(patch = {}) {
      if (progressFn) progressFn({ ...this.getStatus(), ...patch });
    },
    setInstalled(v) {
      isInstalled = Boolean(v);
    },
    getStatus() {
      return {
        platformId: 'windows-amd64',
        supported: true,
        installed: isInstalled,
        source: isInstalled ? 'env' : 'none',
        binaryPath: isInstalled ? binaryPath : '',
        expectedBinaryName: 'ais-service-windows-amd64.exe',
        manualBinDir: path.dirname(binaryPath),
        version: '1.1.0',
        releaseTag: 'v1.1.0',
        assetName: 'ais-service-windows-amd64-1.1.0.gz',
        downloadState: downloadCancelled ? 'cancelled' : 'idle',
        bytesDownloaded: 0,
        totalBytes: 0,
        progressPercent: 0,
        verifiedSha256: '',
        errorCode: '',
        error: '',
      };
    },
    async rescan() {
      return this.getStatus();
    },
    cancelDownload() {
      downloadCancelled = true;
      return { cancelled: false };
    },
  };
}

test('ST plugin entrypoint exports exact SillyTavern contract (info, init, exit, default)', () => {
  assert.equal(typeof info, 'object');
  assert.equal(info.id, 'ais-companion');
  assert.match(info.id, /^[a-z0-9_-]+$/);
  assert.equal(typeof info.name, 'string');
  assert.ok(info.name.length > 0);
  assert.equal(typeof info.description, 'string');
  assert.ok(info.description.length > 0);
  assert.equal(typeof init, 'function');
  assert.equal(typeof exit, 'function');
  assert.equal(pluginDefault.info, info);
  assert.equal(pluginDefault.init, init);
  assert.equal(pluginDefault.exit, exit);
});

test('diagnostics.mjs: explainErrorFallback covers all required plugin/offline error codes and buildPluginDiagnosticReport scrubs all secrets', () => {
  const requiredCodes = [
    'service_not_running',
    'engine_not_installed',
    'engine_download_failed',
    'engine_verify_failed',
    'port_unavailable',
    'unauthorized',
    'reauth_required',
    'network_recovering',
    'runtime_recovering',
    'fatal_error',
    'invalid_input',
    'proxy_config_error',
    'busy',
    'not_found',
    'vault_corrupted',
    'forbidden',
  ];
  for (const code of requiredCodes) {
    const exp = explainErrorFallback(code);
    assert.equal(exp.code, code);
    assert.equal(typeof exp.http_status, 'number');
    assert.ok(exp.http_status >= 400);
    assert.equal(typeof exp.category, 'string');
    assert.ok(exp.title.length > 0);
    assert.ok(exp.message.length > 0);
    assert.ok(exp.suggestion.length > 0);
  }

  const fakeStore = {
    getSettings: () => ({
      listenPort: 41891,
      autoStartService: true,
      lazyWakeEnabled: true,
      idleSleepMinutes: 15,
      wakeLockMode: 'auto',
    }),
    getRedactedProxyConfig: () => ({
      mode: 'http',
      scheme: 'http',
      host: '127.0.0.1',
      port: 7890,
      has_auth: true,
    }),
    getActiveAccount: () => ({
      id: 'acct_1',
      state: 'online_ready',
      deviceBound: true,
      modelCount: 5,
    }),
  };

  const report = buildPluginDiagnosticReport({
    version: '1.1.0',
    platformInfo: { platformId: 'android-arm64', osLabel: 'Android Termux (ARM64)', isTermux: true },
    store: fakeStore,
    engineManager: {
      getStatus: () => ({
        platformId: 'android-arm64',
        supported: true,
        installed: true,
        source: 'data_bin',
        binaryPath: '/data/data/com.termux/files/home/bin/ais-service-android-arm64',
        expectedBinaryName: 'ais-service-android-arm64',
        version: '1.1.0',
        releaseTag: 'v1.1.0',
        assetName: 'ais-service-android-arm64-1.1.0.gz',
        downloadState: 'idle',
        bytesDownloaded: 0,
        totalBytes: 0,
        progressPercent: 0,
        verifiedSha256: '',
        errorCode: '',
        error: '',
      }),
    },
    wakeLock: {
      getStatus: () => ({ supported: true, mode: 'auto', held: false, activeRequests: 0 }),
    },
    supervisor: {
      getState: () => ({
        state: 'running',
        service_state: 'running',
        internalPort: 59999,
        internalBaseUrl: 'http://127.0.0.1:59999/v1',
        sleeping: false,
        uptimeMs: 5000,
        droppedEvents: 2,
        latestEventSeq: 10,
        accountSnapshot: { state: 'online_ready', model_count: 5, online: true, device_bound: true },
      }),
      getEventStreamStatus: () => ({ latest_seq: 10, dropped_events: 2, resync_required: true }),
    },
    gateway: {
      getListenInfo: () => ({ listening: true, port: 42001, baseUrl: 'http://127.0.0.1:42001/v1', activeProxyRequests: 0 }),
    },
    workerDiag: {
      listen_port: 59999,
      base_url: 'http://127.0.0.1:59999/v1',
      password: 'SECRET_PASSWORD_XYZ',
      username: 'SECRET_USER_XYZ',
      pairingKey: 'SECRET_PAIRING_XYZ',
      credentials_base64: 'SECRET_B64_XYZ',
      cookie: '__Secure-1PSID=SECRET_COOKIE_XYZ',
      cookies: [{ name: '__Secure-1PSID', value: 'SECRET_COOKIE_XYZ' }],
      nested: {
        password: 'NESTED_SECRET_PASSWORD',
        safe_metric: 42,
      },
      online_models: 5,
    },
  });

  assert.equal(report.service, 'ais-companion');
  assert.equal(report.version, '1.1.0');
  assert.equal(report.host_mode, 'st-server-plugin');
  assert.equal(report.platform_id, 'android-arm64');
  assert.equal(report.is_termux, true);
  assert.equal(report.listen_port, 42001);
  assert.equal(report.base_url, 'http://127.0.0.1:42001/v1');
  assert.equal(report.dropped_events, 2);
  assert.equal(report.nested.safe_metric, 42);

  const serialized = JSON.stringify(report);
  assert.ok(!serialized.includes('59999'), 'must not leak worker ephemeral port');
  assert.ok(!serialized.includes('SECRET_PASSWORD_XYZ'));
  assert.ok(!serialized.includes('SECRET_USER_XYZ'));
  assert.ok(!serialized.includes('SECRET_PAIRING_XYZ'));
  assert.ok(!serialized.includes('SECRET_B64_XYZ'));
  assert.ok(!serialized.includes('SECRET_COOKIE_XYZ'));
  assert.ok(!serialized.includes('NESTED_SECRET_PASSWORD'));
});

test('Review Focus #5 (Multi-user admin boundary): non-admin gets 403 on all plugin routes; admin and single-user get 200', async () => {
  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-plugin-admin-'));
  const uiHtmlPath = path.join(tmpDir, 'index.html');
  await fs.writeFile(uiHtmlPath, '<!doctype html><html><body><h1>AIS UI</h1></body></html>', 'utf8');

  const store = new EncryptedStore(path.join(tmpDir, 'data'));
  await store.init();
  const gwPort = await allocateFreePort();
  await store.updateSettings({ listenPort: gwPort, autoStartService: false });

  const wakeLock = new WakeLockController({ isTermux: false, mode: 'off' });
  const engineManager = createFakeEngineManager(path.join(tmpDir, 'missing-bin'), false);
  const supervisor = new WorkerSupervisor({ store, engineManager, wakeLock });
  const gateway = new LoopbackGateway({ store, workerSupervisor: supervisor, wakeLock, engineManager, platformId: 'windows-amd64' });

  const controller = new PluginController({
    pluginDir: PLUGIN_DIR,
    dataDir: path.join(tmpDir, 'data'),
    store,
    engineManager,
    wakeLock,
    supervisor,
    gateway,
  });
  await controller.init();

  let currentUser = { profile: { admin: false } };
  const router = createMinimalExpressRouter();
  mountRoutes(router, controller, { uiHtmlPath, heartbeatMs: 100 });
  const srv = await startRouterServer(router, { userProvider: () => currentUser });

  try {
    // 1. Non-admin -> 403 on ALL sensitive routes
    for (const [method, reqPath, body] of [
      ['GET', '/meta', null],
      ['GET', '/ui', null],
      ['POST', '/rpc', JSON.stringify({ action: 'host.bootstrap', params: {} })],
      ['GET', '/events', null],
      ['GET', '/diagnostics/download', null],
    ]) {
      const headers = body ? { 'Content-Type': 'application/json', 'Content-Length': String(Buffer.byteLength(body)) } : {};
      const res = await httpRequest({ port: srv.port, method, path: reqPath, headers, body });
      assert.equal(res.statusCode, 403, `Expected 403 for non-admin on ${method} ${reqPath}`);
      assert.equal(res.json?.ok, false);
      assert.equal(res.json?.error_code, 'forbidden');
    }

    // 2. User profile missing admin flag -> fail-closed 403
    currentUser = { profile: {} };
    const missingAdminRes = await rpcCall(srv.port, 'host.bootstrap');
    assert.equal(missingAdminRes.statusCode, 403);
    assert.equal(missingAdminRes.json?.error_code, 'forbidden');

    // 3. Admin user -> 200 on all routes
    for (const userVal of [{ profile: { admin: true } }, undefined]) {
      currentUser = userVal;

      const metaRes = await httpRequest({ port: srv.port, method: 'GET', path: '/meta' });
      assert.equal(metaRes.statusCode, 200);
      assert.equal(metaRes.json?.ok, true);
      assert.equal(metaRes.json?.service, 'ais-companion-plugin');
      assert.equal(metaRes.headers['cache-control'], 'no-store');

      const uiRes = await httpRequest({ port: srv.port, method: 'GET', path: '/ui' });
      assert.equal(uiRes.statusCode, 200);
      assert.match(String(uiRes.headers['content-type']), /text\/html/);
      assert.equal(uiRes.headers['cache-control'], 'no-store');
      assert.match(String(uiRes.headers['content-security-policy']), /default-src 'self'/);
      assert.match(String(uiRes.headers['content-security-policy']), /object-src 'none'/);
      assert.match(String(uiRes.headers['content-security-policy']), /frame-ancestors 'self'/);
      assert.ok(uiRes.text.includes('AIS UI'));

      const rpcRes = await rpcCall(srv.port, 'host.bootstrap');
      assert.equal(rpcRes.statusCode, 200);
      assert.equal(rpcRes.json?.ok, true);

      const diagRes = await httpRequest({ port: srv.port, method: 'GET', path: '/diagnostics/download' });
      assert.equal(diagRes.statusCode, 200);
      assert.match(String(diagRes.headers['content-disposition']), /attachment; filename="ais-companion-diagnostics-/);
      assert.equal(diagRes.headers['cache-control'], 'no-store');

      // SSE route opens with 200 and closes cleanly
      await new Promise((resolve, reject) => {
        const req = http.request({ hostname: '127.0.0.1', port: srv.port, path: '/events', method: 'GET', agent: false }, (res) => {
          assert.equal(res.statusCode, 200);
          assert.match(String(res.headers['content-type']), /text\/event-stream/);
          req.destroy();
          resolve();
        });
        req.once('error', (err) => {
          if (err.code === 'ECONNRESET') resolve();
          else reject(err);
        });
        req.end();
      });
    }
  } finally {
    await srv.close();
    await controller.dispose();
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('Full RPC lifecycle, public-vs-internal port isolation, zero secret leaks, SSE events, body limits, and missing UI 503', async () => {
  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-plugin-rpc-'));
  const dataDir = path.join(tmpDir, 'data');
  const fakeWorkerScript = await createFakeWorkerScript(tmpDir);
  const spawnedPids = [];

  const store = new EncryptedStore(dataDir);
  await store.init();
  const gwPort = await allocateFreePort();
  await store.updateSettings({ listenPort: gwPort, autoStartService: false });

  const wakeCalls = [];
  const wakeLock = new WakeLockController({
    isTermux: true,
    mode: 'auto',
    commandExistsFn: () => true,
    spawnFn: (cmd) => {
      wakeCalls.push(cmd);
      return { on() {}, unref() {} };
    },
  });

  const engineManager = createFakeEngineManager(fakeWorkerScript, true);
  const supervisor = new WorkerSupervisor({
    store,
    engineManager,
    wakeLock,
    spawnFn: (binPath, args, opts) => {
      const child = spawn(process.execPath, [binPath, ...args], opts);
      if (child.pid) spawnedPids.push(child.pid);
      return child;
    },
  });
  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: supervisor,
    wakeLock,
    engineManager,
    platformId: 'android-arm64',
  });

  const controller = new PluginController({
    pluginDir: PLUGIN_DIR,
    dataDir,
    version: '1.1.0',
    platformInfo: {
      platformId: 'android-arm64',
      supported: true,
      isTermux: true,
      binaryName: 'ais-service-android-arm64',
      osLabel: 'Android Termux (ARM64)',
    },
    store,
    engineManager,
    wakeLock,
    supervisor,
    gateway,
  });
  await controller.init();

  const router = createMinimalExpressRouter();
  mountRoutes(router, controller, {
    uiHtmlPath: path.join(tmpDir, 'missing-ui.html'),
    maxRpcBodyBytes: 16384,
    heartbeatMs: 80,
  });
  const srv = await startRouterServer(router, { userProvider: () => ({ profile: { admin: true } }) });

  try {
    // Missing UI returns 503 with Chinese HTML guidance
    const missingUi = await httpRequest({ port: srv.port, method: 'GET', path: '/ui' });
    assert.equal(missingUi.statusCode, 503);
    assert.match(String(missingUi.headers['content-type']), /text\/html/);
    assert.ok(missingUi.text.includes('UI'));

    // Start worker via RPC
    const startRes = await rpcCall(srv.port, 'service.start');
    assert.equal(startRes.statusCode, 200);
    assert.equal(startRes.json?.ok, true);
    assert.equal(startRes.json?.result?.state, 'running');

    const internalPort = supervisor.getState().internalPort;
    assert.ok(internalPort > 0, 'worker should be running on an ephemeral internal port');
    assert.notEqual(internalPort, gwPort, 'worker internal port must differ from public gateway port');

    const assertNoInternalPortField = (value, surfaceName) => {
      if (!value || typeof value !== 'object') return;
      if (Array.isArray(value)) {
        for (const item of value) assertNoInternalPortField(item, surfaceName);
        return;
      }
      for (const [k, v] of Object.entries(value)) {
        if (
          (k === 'listen_port' || k === 'internal_port' || k === 'internalPort' || k === 'port') &&
          (v === internalPort || v === String(internalPort))
        ) {
          assert.fail(`Internal worker port ${internalPort} leaked in ${surfaceName}.${k}`);
        }
        assertNoInternalPortField(v, surfaceName);
      }
    };

    // host.bootstrap MUST expose gateway public listen_port & base_url (NEVER worker internal port!)
    const bootRes = await rpcCall(srv.port, 'host.bootstrap');
    assert.equal(bootRes.statusCode, 200);
    assert.equal(bootRes.json?.ok, true);
    const boot = bootRes.json.result;
    assert.equal(boot.serviceStatus.listen_port, gwPort);
    assert.equal(boot.serviceStatus.base_url, `http://127.0.0.1:${gwPort}/v1`);
    assert.equal(boot.diagnostics.listen_port, gwPort);
    assert.equal(boot.diagnostics.base_url, `http://127.0.0.1:${gwPort}/v1`);
    assert.equal(boot.hostCapabilities.kind, 'st-server-plugin');
    assert.equal(boot.hostCapabilities.supportsTray, false);
    assert.equal(boot.hostCapabilities.supportsAutoLaunch, false);
    assert.equal(boot.hostCapabilities.supportsAppUpdater, false);
    assert.equal(boot.hostCapabilities.supportsOpenDiagnosticsDir, false);
    assert.equal(boot.hostCapabilities.isTermux, true);
    assert.equal(boot.hostCapabilities.wakeLockSupported, true);
    const bootText = JSON.stringify(boot);
    assert.ok(!bootText.includes(`127.0.0.1:${internalPort}`), 'host.bootstrap must never leak worker internal URL');
    assert.ok(!bootText.includes(`:${internalPort}`), 'host.bootstrap must never leak worker internal port');
    assertNoInternalPortField(boot, 'host.bootstrap');

    // service.status MUST expose gateway public port
    const statusRes = await rpcCall(srv.port, 'service.status');
    assert.equal(statusRes.json?.ok, true);
    assert.equal(statusRes.json.result.listen_port, gwPort);
    assert.equal(statusRes.json.result.base_url, `http://127.0.0.1:${gwPort}/v1`);

    // GET /meta MUST expose gateway public port and zero secrets
    const metaRes = await httpRequest({ port: srv.port, method: 'GET', path: '/meta' });
    assert.equal(metaRes.statusCode, 200);
    assert.equal(metaRes.json.listen_port, gwPort);
    assert.equal(metaRes.json.base_url, `http://127.0.0.1:${gwPort}/v1`);
    assert.equal(metaRes.json.ui_path, '/api/plugins/ais-companion/ui');
    assert.equal(metaRes.json.gateway_listening, true);

    // Open SSE /events stream and verify live event delivery + heartbeat + clean disconnect
    const sseChunks = [];
    const sseReq = http.request({
      hostname: '127.0.0.1',
      port: srv.port,
      method: 'GET',
      path: '/events',
      agent: false,
    });
    const sseReady = new Promise((resolve, reject) => {
      sseReq.on('response', (res) => {
        assert.equal(res.statusCode, 200);
        assert.match(String(res.headers['content-type']), /text\/event-stream/);
        assert.equal(res.headers['x-accel-buffering'], 'no');
        res.on('data', (chunk) => sseChunks.push(chunk.toString('utf8')));
        resolve(res);
      });
      sseReq.once('error', (err) => {
        if (err.code !== 'ECONNRESET') reject(err);
      });
    });
    sseReq.end();
    await sseReady;

    // config.update_plugin_keepalive updates store, wakeLock mode, and emits config_changed event
    const keepaliveRes = await rpcCall(srv.port, 'config.update_plugin_keepalive', {
      autoStartService: false,
      lazyWakeEnabled: true,
      idleSleepMinutes: 20,
      wakeLockMode: 'always',
    });
    assert.equal(keepaliveRes.json?.ok, true);
    assert.equal(keepaliveRes.json.result.idleSleepMinutes, 20);
    assert.equal(keepaliveRes.json.result.wakeLockMode, 'always');
    assert.equal(wakeLock.getStatus().mode, 'always');
    assert.equal(store.getSettings().idleSleepMinutes, 20);

    // Wait for SSE to receive both the config_changed event and a heartbeat
    await waitFor(
      () => {
        const joined = sseChunks.join('');
        return joined.includes('config_changed') && joined.includes(': heartbeat');
      },
      { timeoutMs: 2000, label: 'SSE config_changed event and heartbeat' },
    );

    const sseJoined = sseChunks.join('');
    assert.match(sseJoined, /id:\s*\d+\ndata:\s*\{/);
    assert.ok(!sseJoined.includes(`127.0.0.1:${internalPort}`), 'SSE events must never leak internal worker URL');
    assert.ok(!sseJoined.includes(`:${internalPort}`), 'SSE events must never leak internal worker port');
    const sseLines = sseJoined.split('\n');
    let auditedSseEvents = 0;
    for (let i = 0; i < sseLines.length; i += 1) {
      const line = sseLines[i];
      if (!line.startsWith('data: ')) continue;
      if (i === sseLines.length - 1 && !sseJoined.endsWith('\n')) continue;
      const parsedEvt = JSON.parse(line.slice('data: '.length));
      assertNoInternalPortField(parsedEvt, 'SSE /events');
      auditedSseEvents += 1;
    }
    assert.ok(auditedSseEvents > 0, 'Expected at least one SSE JSON event to audit');

    // Cleanly disconnect SSE client
    sseReq.destroy();
    await sleep(30);

    // offline.sign_in -> 'valid', offline.sign_out -> 'signed_out', offline.clear -> 'cleared'
    const offIn = await rpcCall(srv.port, 'offline.sign_in');
    assert.equal(offIn.json?.ok, true);
    assert.equal(offIn.json.result.state, 'valid');
    assert.ok(offIn.json.result.expires_at_ms > Date.now());
    assert.equal((await rpcCall(srv.port, 'host.bootstrap')).json?.result?.offlineSession?.state, 'valid');

    const offOut = await rpcCall(srv.port, 'offline.sign_out');
    assert.equal(offOut.json?.ok, true);
    assert.equal(offOut.json.result.state, 'signed_out');
    assert.equal((await rpcCall(srv.port, 'host.bootstrap')).json?.result?.offlineSession?.state, 'signed_out');

    const offClear = await rpcCall(srv.port, 'offline.clear');
    assert.equal(offClear.json?.ok, true);
    assert.equal(offClear.json.result.state, 'cleared');
    assert.equal((await rpcCall(srv.port, 'host.bootstrap')).json?.result?.offlineSession?.state, 'cleared');

    // accounts.import_text + accounts.list + rename + verify + refresh + clear_cache
    const secretCookie = '__Secure-1PSID=ais-canary-top-98765; SAPISID=ANOTHER_SECRET_99';
    const importRes = await rpcCall(srv.port, 'accounts.import_text', {
      text: secretCookie,
      addAsNew: true,
      displayName: '测试账户A',
    });
    assert.equal(importRes.json?.ok, true);
    assert.equal(importRes.json.result.account.displayName, '测试账户A');
    const acctId = importRes.json.result.account.id;

    const listRes = await rpcCall(srv.port, 'accounts.list');
    assert.equal(listRes.json?.ok, true);
    assert.equal(listRes.json.result.accounts.length, 1);
    assert.equal(listRes.json.result.indexUnreadable, false);

    const renameRes = await rpcCall(srv.port, 'accounts.rename', { accountId: acctId, displayName: '测试账户A-改名' });
    assert.equal(renameRes.json?.ok, true);
    assert.equal(renameRes.json.result.displayName, '测试账户A-改名');

    const verifyRes = await rpcCall(srv.port, 'accounts.verify', { accountId: acctId });
    assert.equal(verifyRes.json?.ok, true);

    const refreshRes = await rpcCall(srv.port, 'accounts.refresh');
    assert.equal(refreshRes.json?.ok, true);

    const cacheRes = await rpcCall(srv.port, 'accounts.clear_cache', { accountId: acctId });
    assert.equal(cacheRes.json?.ok, true);
    assert.equal(cacheRes.json.result.cleared, true);

    // config.update_proxy with sensitive credentials + config.test_proxy
    const proxySecretPass = 'SUPER_SECRET_PROXY_PASS_777';
    const proxySecretUser = 'SUPER_SECRET_PROXY_USER_777';
    const proxyRes = await rpcCall(srv.port, 'config.update_proxy', {
      mode: 'http',
      scheme: 'http',
      host: '127.0.0.1',
      port: 7890,
      username: proxySecretUser,
      password: proxySecretPass,
      preserveExistingCredentials: false,
      forceCancel: false,
    });
    assert.equal(proxyRes.json?.ok, true);
    assert.equal(proxyRes.json.result.proxy.has_auth, true);
    assert.ok(!JSON.stringify(proxyRes.json).includes(proxySecretPass));
    assert.ok(!JSON.stringify(proxyRes.json).includes(proxySecretUser));

    const testProxyRes = await rpcCall(srv.port, 'config.test_proxy', {
      mode: 'http',
      scheme: 'http',
      host: '127.0.0.1',
      port: 7890,
      username: '',
      password: '',
      preserveExistingCredentials: true,
    });
    assert.equal(testProxyRes.json?.ok, true);

    // pairing.get returns key explicitly, and diagnostics/meta NEVER leak pairingKey/cookie/proxy password
    const pairingRes = await rpcCall(srv.port, 'pairing.get');
    assert.equal(pairingRes.json?.ok, true);
    const currentPairingKey = pairingRes.json.result.key;
    assert.ok(typeof currentPairingKey === 'string' && currentPairingKey.length >= 20);

    // diagnostics.get & diagnostics.save & GET /diagnostics/download -> ZERO leaks!
    const diagRpc = await rpcCall(srv.port, 'diagnostics.get');
    assert.equal(diagRpc.json?.ok, true);
    assert.equal(diagRpc.json.result.listen_port, gwPort);
    assert.equal(diagRpc.json.result.base_url, `http://127.0.0.1:${gwPort}/v1`);

    const diagSave = await rpcCall(srv.port, 'diagnostics.save');
    assert.equal(diagSave.json?.ok, true);
    assert.equal(diagSave.json.result.downloadUrl, '/api/plugins/ais-companion/diagnostics/download');
    assert.match(diagSave.json.result.filename, /^ais-companion-diagnostics-.*\.json$/);

    const diagDownload = await httpRequest({ port: srv.port, method: 'GET', path: '/diagnostics/download' });
    assert.equal(diagDownload.statusCode, 200);
    assert.match(String(diagDownload.headers['content-type']), /application\/json/);
    assert.match(String(diagDownload.headers['content-disposition']), /attachment; filename="ais-companion-diagnostics-/);
    assert.equal(diagDownload.headers['cache-control'], 'no-store');

    const auditMetaRes = await httpRequest({ port: srv.port, method: 'GET', path: '/meta' });
    const sensitiveTokens = [
      'ais-canary-top-98765',
      'ANOTHER_SECRET_99',
      proxySecretPass,
      proxySecretUser,
      currentPairingKey,
      'LEAKED_WORKER_PASSWORD_SHOULD_BE_SCRUBBED',
      'LEAKED_BASE64_CRED',
      `127.0.0.1:${internalPort}`,
      `:${internalPort}`,
    ];
    const bufferedEvents = controller.getBufferedEvents();
    const surfacesToAudit = [
      ['diagnostics.get', JSON.stringify(diagRpc.json), diagRpc.json],
      ['/diagnostics/download', diagDownload.text, JSON.parse(diagDownload.text)],
      ['/meta', auditMetaRes.text, auditMetaRes.json],
      ['accounts.list', JSON.stringify(listRes.json), listRes.json],
      ['bufferedEvents', JSON.stringify(bufferedEvents), bufferedEvents],
    ];
    for (const [surfaceName, bodyText, parsedSurface] of surfacesToAudit) {
      for (const secret of sensitiveTokens) {
        assert.ok(!bodyText.includes(secret), `Secret '${secret}' leaked in ${surfaceName}`);
      }
      assertNoInternalPortField(parsedSurface, surfaceName);
    }

    // models, queue, history, health_check, recover, errors, scheduler, update stub, unknown action
    assert.equal((await rpcCall(srv.port, 'models.list', { accountId: acctId })).json?.ok, true);
    assert.equal((await rpcCall(srv.port, 'models.set_hidden', { accountId: acctId, modelId: 'gemini-2.5-pro', hidden: true })).json?.ok, true);
    assert.equal((await rpcCall(srv.port, 'models.reset_states', { accountId: acctId, includeHidden: true })).json?.ok, true);
    assert.equal((await rpcCall(srv.port, 'queue.cancel_active')).json?.ok, true);
    assert.equal((await rpcCall(srv.port, 'history.list', { limit: 10 })).json?.ok, true);
    assert.equal((await rpcCall(srv.port, 'history.clear')).json?.ok, true);
    assert.equal((await rpcCall(srv.port, 'service.health_check', { probe_network: false })).json?.ok, true);
    assert.equal((await rpcCall(srv.port, 'service.recover', { reason: 'manual_recover', force_rebuild: false })).json?.ok, true);

    const expPlugin = await rpcCall(srv.port, 'errors.explain', { code: 'engine_not_installed' });
    assert.equal(expPlugin.json?.ok, true);
    assert.equal(expPlugin.json.result.code, 'engine_not_installed');

    const schedRes = await rpcCall(srv.port, 'config.update_scheduler', { maxQueueSize: 8, queueTimeoutSec: 90 });
    assert.equal(schedRes.json?.ok, true);
    assert.equal(store.getSettings().queueMaxSize, 8);
    assert.equal(store.getSettings().queueTimeoutSec, 90);

    const updRes = await rpcCall(srv.port, 'update.status');
    assert.equal(updRes.json?.ok, true);
    assert.equal(updRes.json.result.unsupported, true);
    assert.equal(updRes.json.result.state, 'idle');

    const unknownRes = await rpcCall(srv.port, 'nonexistent.action');
    assert.equal(unknownRes.statusCode, 200);
    assert.equal(unknownRes.json?.ok, false);
    assert.equal(unknownRes.json?.error_code, 'not_found');

    // config.update_port hot-swaps gateway port and persists
    const newGwPort = await allocateFreePort();
    const portRes = await rpcCall(srv.port, 'config.update_port', { port: newGwPort });
    assert.equal(portRes.json?.ok, true);
    assert.equal(portRes.json.result.listen_port, newGwPort);
    assert.equal(portRes.json.result.base_url, `http://127.0.0.1:${newGwPort}/v1`);
    assert.equal(store.getSettings().listenPort, newGwPort);

    // pairing.forget stops worker and rotates key
    const forgetRes = await rpcCall(srv.port, 'pairing.forget');
    assert.equal(forgetRes.json?.ok, true);
    assert.equal(forgetRes.json.result.forgotten, true);
    assert.notEqual(store.getPairingKey(), currentPairingKey);
    assert.equal(supervisor.getState().state, 'stopped');

    // RPC body validation: malformed JSON -> 400; missing action -> 400; oversized body -> 413
    const badJson = await httpRequest({
      port: srv.port,
      method: 'POST',
      path: '/rpc',
      headers: { 'Content-Type': 'application/json' },
      body: '{not-valid-json',
    });
    assert.equal(badJson.statusCode, 400);

    const missingAction = await httpRequest({
      port: srv.port,
      method: 'POST',
      path: '/rpc',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ params: {} }),
    });
    assert.equal(missingAction.statusCode, 400);

    const hugeBody = JSON.stringify({ action: 'host.bootstrap', params: { pad: 'x'.repeat(20000) } });
    const tooLarge = await httpRequest({
      port: srv.port,
      method: 'POST',
      path: '/rpc',
      headers: { 'Content-Type': 'application/json', 'Content-Length': String(Buffer.byteLength(hugeBody)) },
      body: hugeBody,
    });
    assert.equal(tooLarge.statusCode, 413);
    assert.equal(tooLarge.json?.error_code, 'body_too_large');
  } finally {
    await srv.close();
    await controller.dispose();
    for (const pid of spawnedPids) {
      assert.equal(isPidAlive(pid), false, `Worker PID ${pid} must not linger after dispose()`);
    }
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('POST /rpc reuses pre-parsed req.body (Express json middleware compatibility) and accounts.import_text validates offline without engine', async () => {
  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-plugin-express-body-'));
  const dataDir = path.join(tmpDir, 'data');
  const store = new EncryptedStore(dataDir);
  await store.init();
  const gwPort = await allocateFreePort();
  await store.updateSettings({ listenPort: gwPort, autoStartService: false });

  const wakeLock = new WakeLockController({ isTermux: false, mode: 'off' });
  const engineManager = createFakeEngineManager(path.join(tmpDir, 'not-installed'), false);
  const supervisor = new WorkerSupervisor({ store, engineManager, wakeLock });
  const gateway = new LoopbackGateway({ store, workerSupervisor: supervisor, wakeLock, engineManager, platformId: 'windows-amd64' });

  const controller = new PluginController({
    pluginDir: PLUGIN_DIR,
    dataDir,
    store,
    engineManager,
    wakeLock,
    supervisor,
    gateway,
  });
  await controller.init();

  const router = createMinimalExpressRouter();
  mountRoutes(router, controller, { uiHtmlPath: path.join(tmpDir, 'missing.html') });
  const srv = await startRouterServer(router, { preParseJson: true });

  try {
    // Reject garbage cookie text when engine is not installed
    const badImport = await rpcCall(srv.port, 'accounts.import_text', {
      text: 'just random non-cookie text',
      addAsNew: true,
      displayName: 'Bad',
    });
    assert.equal(badImport.statusCode, 200);
    assert.equal(badImport.json?.ok, false);
    assert.equal(badImport.json?.error_code, 'invalid_input');

    // Accept valid Playwright storage_state.json when engine is not installed
    const validStorageState = JSON.stringify({
      cookies: [
        { name: '__Secure-1PSID', value: 'valid_token_abc', domain: '.google.com' },
        { name: '__Secure-1PSIDTS', value: 'bound_token_xyz', domain: '.google.com' },
      ],
    });
    const okImport = await rpcCall(srv.port, 'accounts.import_text', {
      text: validStorageState,
      addAsNew: true,
      displayName: '离线导入账户',
    });
    assert.equal(okImport.statusCode, 200);
    assert.equal(okImport.json?.ok, true);
    assert.equal(okImport.json.result.account.displayName, '离线导入账户');
    assert.equal(okImport.json.result.deviceBound, true);

    // Import second account, test switch, delete, clear_all, reset_proxy, update_background, engine.*, port conflict rollback
    const secondImport = await rpcCall(srv.port, 'accounts.import_text', {
      text: '__Secure-1PSID=ais-canary-second-02',
      addAsNew: true,
      displayName: '备用账户B',
    });
    assert.equal(secondImport.json?.ok, true);
    const id1 = okImport.json.result.account.id;
    const id2 = secondImport.json.result.account.id;

    const swRes = await rpcCall(srv.port, 'accounts.switch', { accountId: id1, forceCancel: false });
    assert.equal(swRes.json?.ok, true);
    assert.equal(store.getActiveAccount()?.id, id1);

    const delRes = await rpcCall(srv.port, 'accounts.delete', { accountId: id2, forceCancel: true });
    assert.equal(delRes.json?.ok, true);
    assert.equal(delRes.json.result.deleted, true);
    assert.equal(store.listAccounts().length, 1);

    const clearRes = await rpcCall(srv.port, 'accounts.clear_all');
    assert.equal(clearRes.json?.ok, true);
    assert.equal(clearRes.json.result.cleared, true);
    assert.equal(store.listAccounts().length, 0);

    // Proxy update offline + reset + background
    const proxyOffline = await rpcCall(srv.port, 'config.update_proxy', {
      mode: 'socks5',
      scheme: 'socks5',
      host: '127.0.0.1',
      port: 1080,
      username: 'u1',
      password: 'p1',
    });
    assert.equal(proxyOffline.json?.ok, true);
    assert.equal(proxyOffline.json.result.proxy.mode, 'socks5');
    assert.equal(proxyOffline.json.result.proxy.has_auth, true);

    const resetProxy = await rpcCall(srv.port, 'config.reset_proxy');
    assert.equal(resetProxy.json?.ok, true);
    assert.equal(resetProxy.json.result.proxy.mode, 'system');
    assert.equal(resetProxy.json.result.proxy.has_auth, false);

    const bgRes = await rpcCall(srv.port, 'config.update_background', {
      minimizeToTray: true,
      closeToTray: true,
      autoStartEnabled: true,
      autoStartService: true,
    });
    assert.equal(bgRes.json?.ok, true);
    assert.equal(bgRes.json.result.autoStartService, true);
    assert.equal(bgRes.json.result.minimizeToTray, false);
    assert.equal(bgRes.json.result.closeToTray, false);
    assert.equal(bgRes.json.result.autoStartEnabled, false);

    // Engine actions + progress callback emits engine_state_changed
    const engStatus = await rpcCall(srv.port, 'engine.status');
    assert.equal(engStatus.json?.ok, true);
    assert.equal(engStatus.json.result.installed, false);
    const engRescan = await rpcCall(srv.port, 'engine.rescan');
    assert.equal(engRescan.json?.ok, true);
    const engCancel = await rpcCall(srv.port, 'engine.cancel_download');
    assert.equal(engCancel.json?.ok, true);

    engineManager.emitFakeProgress({ downloadState: 'downloading', progressPercent: 50 });
    const buffered = controller.getBufferedEvents();
    assert.ok(buffered.some((e) => e.type === 'engine_state_changed' && e.payload?.progressPercent === 50));

    // Port conflict rollback keeps previous listenPort in store
    const blocker = net.createServer();
    await new Promise((resolve, reject) => {
      blocker.once('error', reject);
      blocker.listen(0, '127.0.0.1', () => resolve());
    });
    const occupiedPort = blocker.address().port;
    try {
      const conflictRes = await rpcCall(srv.port, 'config.update_port', { port: occupiedPort });
      assert.equal(conflictRes.json?.ok, false);
      assert.equal(conflictRes.json?.error_code, 'port_unavailable');
      assert.equal(store.getSettings().listenPort, gwPort);
    } finally {
      await new Promise((resolve) => blocker.close(() => resolve()));
    }

    // Express pre-parsed null JSON body must return 400 immediately without hanging
    const nullBodyRes = await httpRequest({
      port: srv.port,
      method: 'POST',
      path: '/rpc',
      headers: { 'Content-Type': 'application/json', 'Content-Length': '4' },
      body: 'null',
    });
    assert.equal(nullBodyRes.statusCode, 400);
    assert.equal(nullBodyRes.json?.error_code, 'invalid_input');

    // SSE Last-Event-ID replay delivers buffered events with seq > Last-Event-ID
    const lastBefore = buffered[buffered.length - 1]?.seq || 1;
    const replayFrom = Math.max(1, lastBefore - 1);
    const replayed = await new Promise((resolve, reject) => {
      let acc = '';
      const req = http.request(
        {
          hostname: '127.0.0.1',
          port: srv.port,
          method: 'GET',
          path: '/events',
          headers: { 'Last-Event-ID': String(replayFrom) },
          agent: false,
        },
        (res) => {
          assert.equal(res.statusCode, 200);
          res.on('data', (chunk) => {
            acc += chunk.toString('utf8');
            if (acc.includes(`id: ${lastBefore}\n`)) {
              req.destroy();
              resolve(acc);
            }
          });
        },
      );
      req.once('error', (err) => {
        if (err.code !== 'ECONNRESET') reject(err);
      });
      req.end();
    });
    assert.ok(replayed.includes(`id: ${lastBefore}\n`));
  } finally {
    await srv.close();
    await controller.dispose();
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('Real ais-service.exe end-to-end smoke test via ST plugin init/routes/exit (when binary exists)', async (t) => {
  const candidates = [
    path.resolve(PLUGIN_DIR, '..', 'dist', 'windows-1.1.0', 'ais-service.exe'),
    path.resolve(PLUGIN_DIR, '..', 'dist', 'windows-1.0.0', 'ais-service.exe'),
  ];
  let realExe = null;
  for (const candidate of candidates) {
    try {
      const st = await fs.stat(candidate);
      if (st.isFile()) {
        realExe = candidate;
        break;
      }
    } catch {
      // Try fallback candidate.
    }
  }
  if (!realExe) {
    t.skip('real ais-service.exe not present');
    return;
  }

  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-plugin-real-smoke-'));
  const dataDir = path.join(tmpDir, 'data');
  const gwPort = await allocateFreePort();

  const preStore = new EncryptedStore(dataDir);
  await preStore.init();
  await preStore.updateSettings({ listenPort: gwPort, autoStartService: false });

  const router = createMinimalExpressRouter();
  await init(router, {
    dataDir,
    envVars: {
      ...process.env,
      AIS_SERVICE_BINARY: realExe,
    },
  });

  const srv = await startRouterServer(router, { userProvider: () => ({ profile: { admin: true } }) });

  try {
    const startRes = await rpcCall(srv.port, 'service.start');
    assert.equal(startRes.statusCode, 200);
    assert.equal(startRes.json?.ok, true);
    assert.equal(startRes.json.result.state, 'running');
    assert.equal(startRes.json.result.listen_port, gwPort);
    assert.equal(startRes.json.result.base_url, `http://127.0.0.1:${gwPort}/v1`);

    const bootRes = await rpcCall(srv.port, 'host.bootstrap');
    assert.equal(bootRes.json?.ok, true);
    assert.equal(bootRes.json.result.serviceStatus.listen_port, gwPort);
    assert.equal(bootRes.json.result.serviceStatus.base_url, `http://127.0.0.1:${gwPort}/v1`);
    assert.equal(bootRes.json.result.diagnostics.listen_port, gwPort);
    assert.equal(bootRes.json.result.diagnostics.base_url, `http://127.0.0.1:${gwPort}/v1`);

    const dlRes = await httpRequest({ port: srv.port, method: 'GET', path: '/diagnostics/download' });
    assert.equal(dlRes.statusCode, 200);
    assert.equal(dlRes.json?.listen_port, gwPort);
    assert.equal(dlRes.json?.base_url, `http://127.0.0.1:${gwPort}/v1`);
    assert.equal(dlRes.json?.host_mode, 'st-server-plugin');
  } finally {
    await srv.close();
    await exit();
    assert.equal(await isPortListening(gwPort), false, 'real smoke test gateway port must close on exit()');
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('init() handles port_unavailable gracefully without crashing ST startup, and exit() cleanly closes gateway, stops worker, and releases WakeLock', async () => {
  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-plugin-lifecycle-'));
  const dataDir = path.join(tmpDir, 'data');
  const fakeWorkerScript = await createFakeWorkerScript(tmpDir);

  // Occupy a port first to prove init() handles port_unavailable gracefully
  const blocker = net.createServer();
  await new Promise((resolve, reject) => {
    blocker.once('error', reject);
    blocker.listen(0, '127.0.0.1', () => resolve());
  });
  const blockedPort = blocker.address().port;

  try {
    const preStore = new EncryptedStore(dataDir);
    await preStore.init();
    await preStore.updateSettings({ listenPort: blockedPort, autoStartService: true, wakeLockMode: 'always' });

    const wakeCommands = [];
    const wakeLock = new WakeLockController({
      isTermux: true,
      mode: 'auto',
      commandExistsFn: () => true,
      spawnFn: (cmd) => {
        wakeCommands.push(cmd);
        return { on() {}, unref() {} };
      },
    });
    const engineManager = createFakeEngineManager(fakeWorkerScript, true);
    const spawnedPids = [];

    const store = new EncryptedStore(dataDir);
    const supervisor = new WorkerSupervisor({
      store,
      engineManager,
      wakeLock,
      spawnFn: (binPath, args, opts) => {
        const child = spawn(process.execPath, [binPath, ...args], opts);
        if (child.pid) spawnedPids.push(child.pid);
        return child;
      },
    });
    const gateway = new LoopbackGateway({
      store,
      workerSupervisor: supervisor,
      wakeLock,
      engineManager,
      platformId: 'android-arm64',
    });

    const router = createMinimalExpressRouter();

    // Test ST plugin entrypoint init(router) directly (with non-blocking autoStartService!)
    const startTs = Date.now();
    await init(router, {
      dataDir,
      store,
      engineManager,
      wakeLock,
      supervisor,
      gateway,
    });
    const initElapsedMs = Date.now() - startTs;
    assert.ok(router.stack.length > 0, 'router must register routes so ST mounts the plugin');
    assert.ok(initElapsedMs < 2000, 'init() must be non-blocking');

    // Gateway failed gracefully on blocked port; switching to a free port succeeds!
    assert.equal(gateway.getListenInfo().listening, false);

    // Wait for background non-blocking auto-start to bring worker to running + hold Termux WakeLock
    await waitFor(() => supervisor.getState().state === 'running', {
      timeoutMs: 4000,
      label: 'background auto-start worker running',
    });
    assert.equal(wakeLock.getStatus().held, true, 'always-mode wakeLock should be held while running');
    assert.ok(wakeCommands.includes('termux-wake-lock'));

    // Switch gateway to a free port so we can verify exit() closes the listening gateway too
    const freePort = await allocateFreePort();
    const sw = await gateway.switchPort(freePort);
    assert.equal(sw.ok, true);
    assert.equal(await isPortListening(freePort), true);

    // Call ST plugin exit() -> must close gateway, stop worker, release WakeLock, zero orphans
    await exit();
    // Second exit() call must be idempotent
    await exit();

    assert.equal(await isPortListening(freePort), false, 'gateway port must be closed after exit()');
    assert.equal(supervisor.getState().state, 'stopped');
    assert.equal(wakeLock.getStatus().held, false, 'wakeLock must be released after exit()');
    assert.ok(wakeCommands.includes('termux-wake-unlock'));
    for (const pid of spawnedPids) {
      assert.equal(isPidAlive(pid), false, `Worker PID ${pid} must exit cleanly on exit()`);
    }
  } finally {
    await new Promise((resolve) => blocker.close(() => resolve()));
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('Review regressions: SSE Last-Event-ID replay close leak, #HttpOnly_ Netscape + PSIDRTS deviceBound, strict int parsing, scheduler rollback, diagnostics scrubbing, init dispose & mountRoutes failure cleanup', async () => {
  const { EventEmitter } = await import('node:events');

  // 1. SSE client closing during Last-Event-ID replay must NOT subscribe or leave active timers/hooks
  let subscribeCalls = 0;
  let disposeHookCalls = 0;
  const fakeCtrl = {
    getMeta: () => ({ ok: true }),
    dispatchRpc: async () => ({ ok: true, result: {} }),
    getRedactedDiagnostics: async () => ({}),
    getBufferedEvents: () => [
      { seq: 2, type: 'config_changed', timestamp_ms: Date.now(), payload: { n: 2 } },
      { seq: 3, type: 'config_changed', timestamp_ms: Date.now(), payload: { n: 3 } },
    ],
    subscribeEvents: () => {
      subscribeCalls += 1;
      return () => {};
    },
    onDispose: () => {
      disposeHookCalls += 1;
      return () => {};
    },
  };

  const sseRouter = createMinimalExpressRouter();
  mountRoutes(sseRouter, fakeCtrl, { heartbeatMs: 25 });

  const mockReq = Object.assign(new EventEmitter(), {
    method: 'GET',
    url: '/events',
    headers: { 'last-event-id': '1' },
  });
  const mockRes = Object.assign(new EventEmitter(), {
    writableEnded: false,
    destroyed: false,
    closed: false,
    headersSent: false,
    writeHead() {
      this.headersSent = true;
    },
    flushHeaders() {},
    write(chunk) {
      // Simulate client socket closing right on first replayed event
      if (String(chunk).includes('id: 2')) {
        this.destroyed = true;
        this.closed = true;
        this.emit('close');
      }
      return true;
    },
    end() {
      this.writableEnded = true;
    },
  });

  sseRouter.handle(mockReq, mockRes);
  await sleep(15);
  assert.equal(subscribeCalls, 0, 'SSE handler must not subscribe if stream closed during Last-Event-ID replay');
  assert.equal(disposeHookCalls, 0, 'SSE handler must not register dispose hook if stream closed during replay');

  // 2. Netscape #HttpOnly_ cookie import + __Secure-1PSIDRTS deviceBound + strict int validation + worker scheduler rollback
  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-plugin-reg-'));
  const dataDir = path.join(tmpDir, 'data');
  const store = new EncryptedStore(dataDir);
  await store.init();
  const gwPort = await allocateFreePort();
  await store.updateSettings({ listenPort: gwPort, autoStartService: false });

  const wakeLock = new WakeLockController({ isTermux: false, mode: 'off' });
  const engineManager = createFakeEngineManager(path.join(tmpDir, 'missing-bin'), false);

  let schedulerShouldFail = false;
  const fakeSupervisor = {
    _state: { state: 'running', service_state: 'running', internalPort: 58888, internalBaseUrl: 'http://127.0.0.1:58888/v1' },
    _events: [],
    getState() {
      return { ...this._state };
    },
    getBufferedEvents() {
      return [...this._events];
    },
    getEventStreamStatus() {
      return { latest_seq: this._events.length, dropped_events: 0, resync_required: false };
    },
    emitSyntheticEvent(type, payload) {
      this._events.push({ seq: this._events.length + 1, type, timestamp_ms: Date.now(), payload });
    },
    subscribeEvents() {
      return () => {};
    },
    async sendControl(method) {
      if (method === 'config.update_scheduler' && schedulerShouldFail) {
        return { ok: false, error_code: 'busy', error: 'worker rejected scheduler update' };
      }
      if (method === 'account.refresh') {
        return { ok: true, result: { state: 'online_ready', password: 'LEAKED_REPLY_PASS', note: 'http://127.0.0.1:58888/v1' } };
      }
      return { ok: true, result: { state: 'online_ready' } };
    },
    async syncActiveAccount() {
      return { ok: true, result: { state: 'online_ready' } };
    },
    async dispose() {},
  };

  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: fakeSupervisor,
    wakeLock,
    engineManager,
    platformId: 'windows-amd64',
  });
  const controller = new PluginController({
    pluginDir: PLUGIN_DIR,
    dataDir,
    store,
    engineManager,
    wakeLock,
    supervisor: fakeSupervisor,
    gateway,
  });
  await controller.init();

  try {
    // Netscape #HttpOnly_ cookies with __Secure-1PSIDRTS must succeed and detect deviceBound: true
    const netscapeCookies = [
      '# Netscape HTTP Cookie File',
      '#HttpOnly_.google.com\tTRUE\t/\tTRUE\t2147483647\t__Secure-1PSID\tnetscape_token_secret_123',
      '#HttpOnly_.google.com\tTRUE\t/\tTRUE\t2147483647\t__Secure-1PSIDRTS\tnetscape_rts_secret_456',
    ].join('\n');

    const netscapeRes = await controller.dispatchRpc('accounts.import_text', {
      text: netscapeCookies,
      addAsNew: true,
      displayName: 'Netscape HttpOnly',
    });
    assert.equal(netscapeRes.ok, true);
    assert.equal(netscapeRes.result.account.displayName, 'Netscape HttpOnly');
    assert.equal(netscapeRes.result.deviceBound, true);

    // Strict numeric validation rejects trailing garbage like "41891abc"
    const badPort = await controller.dispatchRpc('config.update_port', { port: '41891abc' });
    assert.equal(badPort.ok, false);
    assert.equal(badPort.error_code, 'invalid_input');

    const badSched1 = await controller.dispatchRpc('config.update_scheduler', { maxQueueSize: '8abc', queueTimeoutSec: 60 });
    assert.equal(badSched1.ok, false);
    assert.equal(badSched1.error_code, 'invalid_input');

    const badSched2 = await controller.dispatchRpc('config.update_scheduler', { maxQueueSize: 8, queueTimeoutSec: '60sec' });
    assert.equal(badSched2.ok, false);
    assert.equal(badSched2.error_code, 'invalid_input');

    // When worker rejects config.update_scheduler, store is NOT modified and config_changed is NOT emitted
    schedulerShouldFail = true;
    const eventsBefore = fakeSupervisor._events.length;
    const prevQueue = store.getSettings().queueMaxSize;
    const failSched = await controller.dispatchRpc('config.update_scheduler', { maxQueueSize: 12, queueTimeoutSec: 120 });
    assert.equal(failSched.ok, false);
    assert.equal(failSched.error_code, 'busy');
    assert.equal(store.getSettings().queueMaxSize, prevQueue, 'failed scheduler RPC must not persist to store');
    assert.equal(fakeSupervisor._events.length, eventsBefore, 'failed scheduler RPC must not emit config_changed');

    // _normalizeWorkerReply scrubs sensitive keys and internal ephemeral port from worker replies
    const refreshReply = await controller.dispatchRpc('accounts.refresh');
    assert.equal(refreshReply.ok, true);
    assert.equal(refreshReply.result.password, undefined);
    assert.ok(!JSON.stringify(refreshReply.result).includes('LEAKED_REPLY_PASS'));
    assert.ok(!JSON.stringify(refreshReply.result).includes('58888'));

    // Diagnostics scrubbing covers __Secure-1PSIDRTS, __Secure-3PAPISID, SIDCC, scheme://user@host, and preserves workerDiag.last_error_code
    const diagReport = buildPluginDiagnosticReport({
      version: '1.1.0',
      platformInfo: { platformId: 'linux-amd64', osLabel: 'Linux (x64)', isTermux: false },
      store,
      engineManager,
      wakeLock,
      supervisor: {
        getState: () => ({ state: 'running', lastErrorCode: '', internalPort: 58888 }),
        getEventStreamStatus: () => ({ latest_seq: 1, dropped_events: 0 }),
      },
      gateway,
      workerDiag: {
        last_error_code: 'upstream_timeout',
        last_error:
          'proxy=http://secretuseronly@proxy.local:8080 __Secure-1PSIDRTS=rts_secret __Secure-3PAPISID=papisid_secret SIDCC=sidcc_secret',
      },
    });
    assert.equal(diagReport.last_error_code, 'upstream_timeout');
    const diagText = JSON.stringify(diagReport);
    assert.ok(!diagText.includes('secretuseronly'));
    assert.ok(!diagText.includes('rts_secret'));
    assert.ok(!diagText.includes('papisid_secret'));
    assert.ok(!diagText.includes('sidcc_secret'));

    // 3. index.mjs init() disposes controller cleanly when mountRoutes throws on bad router
    const badRouterPort = await allocateFreePort();
    const badDataDir = path.join(tmpDir, 'bad-router-data');
    const badPreStore = new EncryptedStore(badDataDir);
    await badPreStore.init();
    await badPreStore.updateSettings({ listenPort: badRouterPort, autoStartService: false });

    await assert.rejects(
      () =>
        init(
          {}, // invalid router lacking .get() and .post()
          { dataDir: badDataDir, engineManager },
        ),
      /mountRoutes requires/,
    );
    assert.equal(await isPortListening(badRouterPort), false, 'gateway must be closed if mountRoutes throws during init()');

    // 4. PluginController.init() aborts cleanly if dispose() is called mid-init
    let releaseRescan;
    let gwStartCalls = 0;
    const midDisposeCtrl = new PluginController({
      pluginDir: PLUGIN_DIR,
      dataDir: path.join(tmpDir, 'mid-dispose-data'),
      engineManager: {
        getStatus: () => ({ installed: true, supported: true }),
        rescan: () =>
          new Promise((resolve) => {
            releaseRescan = () => resolve({ installed: true, supported: true });
          }),
        cancelDownload: () => ({ cancelled: false }),
      },
      gateway: {
        getListenInfo: () => ({ listening: false, port: 0, baseUrl: '' }),
        start: async () => {
          gwStartCalls += 1;
        },
        stop: async () => {},
      },
      supervisor: {
        getState: () => ({ state: 'stopped' }),
        start: async () => {
          assert.fail('must not start worker after dispose()');
        },
        dispose: async () => {},
      },
    });
    const initPending = midDisposeCtrl.init();
    await waitFor(() => typeof releaseRescan === 'function', { timeoutMs: 1000, label: 'rescan started' });
    const disposePending = midDisposeCtrl.dispose();
    releaseRescan();
    await Promise.all([initPending, disposePending]);
    assert.equal(gwStartCalls, 0, 'must not start gateway if disposed during rescan');
  } finally {
    await controller.dispose();
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('Dead worker in reauth_required unlocks cleanly after credential update/switch/delete/clear_all and allows LoopbackGateway lazy-wake', async () => {
  const tmpDir = await fs.mkdtemp(path.join(os.tmpdir(), 'ais-plugin-reauth-recover-'));
  const dataDir = path.join(tmpDir, 'data');
  const scriptPath = path.join(tmpDir, 'reauth-worker.mjs');
  await fs.writeFile(
    scriptPath,
    `
import http from 'node:http';
import readline from 'node:readline';

const args = process.argv.slice(2);
if (args.includes('--check-account')) {
  const chunks = [];
  process.stdin.on('data', (c) => chunks.push(c));
  process.stdin.on('end', () => {
    const text = Buffer.concat(chunks).toString('utf8');
    if (text.includes('__Secure-1PSID')) {
      process.stdout.write('stored_offline unbound\\n');
    } else {
      process.stdout.write('invalid unbound\\n');
    }
    process.exit(0);
  });
} else {
  let startup = null;
  let internalPort = 0;
  let internalBaseUrl = '';
  let activeAccount = { state: 'empty', model_count: 0, online: false, device_bound: false };
  let eventSeq = 0;

  function emitEvent(type, payload) {
    eventSeq += 1;
    process.stdout.write('ctrl_event ' + JSON.stringify({
      seq: eventSeq,
      type,
      timestamp_ms: Date.now(),
      payload,
    }) + '\\n');
  }

  function reply(id, ok, result, errorCode, error) {
    const obj = { id, ok };
    if (ok) obj.result = result;
    else {
      obj.error_code = errorCode || 'runtime_error';
      obj.error = error || 'error';
    }
    process.stdout.write('ctrl_reply ' + JSON.stringify(obj) + '\\n');
  }

  const server = http.createServer((req, res) => {
    if (req.url === '/health') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({
        ok: true,
        service: 'ais-companion',
        service_state: activeAccount.state === 'expired' ? 'reauth_required' : 'running',
        mode: activeAccount.online ? 'online' : 'offline-fixture',
        engine: 'reauth-test-worker',
        account_state: activeAccount.state,
        online_models: activeAccount.model_count,
      }));
      return;
    }
    if (req.url === '/v1/models') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({
        object: 'list',
        data: [{ id: 'gemini-2.5-pro', object: 'model' }],
      }));
      return;
    }
    res.writeHead(404);
    res.end();
  });

  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  rl.on('line', (rawLine) => {
    const line = rawLine.trim();
    if (!line) return;
    if (!startup) {
      startup = JSON.parse(line);
      server.listen(0, '127.0.0.1', () => {
        internalPort = server.address().port;
        internalBaseUrl = 'http://127.0.0.1:' + internalPort + '/v1';
        process.stdout.write('ready ' + internalBaseUrl + '\\n');
      });
      return;
    }
    if (line.startsWith('ctrl ')) {
      const req = JSON.parse(line.slice('ctrl '.length));
      const { id, method, params = {} } = req;
      if (method === 'account.set_active') {
        const rawCred = Buffer.from(params.credentials_base64 || '', 'base64').toString('utf8');
        if (rawCred.includes('ais-canary-old')) {
          activeAccount = {
            account_id: params.account_id,
            display_name: params.display_name,
            state: 'expired',
            last_error: 'account_auth_expired',
            model_count: 0,
            online: false,
            device_bound: false,
          };
          emitEvent('account_state_changed', activeAccount);
          reply(id, true, activeAccount);
          // Simulate the worker crashing/exiting shortly after entering reauth_required.
          setTimeout(() => {
            server.close(() => process.exit(1));
            server.closeAllConnections?.();
          }, 25);
          return;
        }
        activeAccount = {
          account_id: params.account_id,
          display_name: params.display_name,
          state: 'online_ready',
          model_count: 1,
          online: true,
          device_bound: false,
        };
        emitEvent('account_state_changed', activeAccount);
        reply(id, true, activeAccount);
        return;
      }
      if (method === 'account.clear_active') {
        activeAccount = { state: 'empty', model_count: 0, online: false, device_bound: false };
        emitEvent('account_state_changed', activeAccount);
        reply(id, true, activeAccount);
        return;
      }
      reply(id, true, { state: 'running' });
    }
  });

  rl.on('close', () => {
    server.close(() => process.exit(0));
    server.closeAllConnections?.();
  });
}
`,
    'utf8',
  );

  const spawnedPids = [];
  const store = new EncryptedStore(dataDir);
  await store.init();
  const gwPort = await allocateFreePort();
  await store.updateSettings({ listenPort: gwPort, autoStartService: false, lazyWakeEnabled: true });

  const wakeLock = new WakeLockController({ isTermux: false, mode: 'off' });
  const engineManager = createFakeEngineManager(scriptPath, true);
  const supervisor = new WorkerSupervisor({
    store,
    engineManager,
    wakeLock,
    spawnFn: (binPath, args, opts) => {
      const child = spawn(process.execPath, [binPath, ...args], opts);
      if (child.pid) spawnedPids.push(child.pid);
      return child;
    },
  });
  const gateway = new LoopbackGateway({
    store,
    workerSupervisor: supervisor,
    wakeLock,
    engineManager,
    platformId: 'windows-amd64',
  });
  const controller = new PluginController({
    pluginDir: PLUGIN_DIR,
    dataDir,
    store,
    engineManager,
    wakeLock,
    supervisor,
    gateway,
  });
  await controller.init();

  const router = createMinimalExpressRouter();
  mountRoutes(router, controller, { uiHtmlPath: path.join(tmpDir, 'missing.html') });
  const srv = await startRouterServer(router, { userProvider: () => ({ profile: { admin: true } }) });

  const waitDeadReauth = () =>
    waitFor(
      () => {
        const st = supervisor.getState();
        return st.state === 'reauth_required' && st.internalPort === 0;
      },
      { timeoutMs: 4000, label: 'dead worker stuck in reauth_required' },
    );

  try {
    const pairingKey = store.getPairingKey();

    // 1. Import expired account and start worker -> enters reauth_required -> worker exits
    const importExpired = await rpcCall(srv.port, 'accounts.import_text', {
      text: '__Secure-1PSID=ais-canary-old-01',
      addAsNew: true,
      displayName: 'Expired Account',
    });
    assert.equal(importExpired.json?.ok, true);

    await rpcCall(srv.port, 'service.start');
    await waitDeadReauth();

    // While dead in reauth_required, LoopbackGateway returns 401 reauth_required and ensureRunning() refuses wake
    const blockedReq = await httpRequest({
      port: gwPort,
      method: 'GET',
      path: '/v1/models',
      headers: {
        Host: `127.0.0.1:${gwPort}`,
        Authorization: `Bearer ${pairingKey}`,
      },
    });
    assert.equal(blockedReq.statusCode, 401);
    assert.equal(blockedReq.json?.error?.code, 'reauth_required');

    const blockedEnsure = await supervisor.ensureRunning();
    assert.equal(blockedEnsure.ok, false);
    assert.equal(blockedEnsure.state, 'reauth_required');
    assert.equal(blockedEnsure.error_code, 'reauth_required');

    // 2. Import fresh credentials via accounts.import_text -> clears dead reauth gate cleanly
    const importFresh = await rpcCall(srv.port, 'accounts.import_text', {
      text: '__Secure-1PSID=ais-canary-new-02',
      addAsNew: false,
    });
    assert.equal(importFresh.json?.ok, true);

    const unlockedState = supervisor.getState();
    assert.equal(unlockedState.state, 'stopped');
    assert.equal(unlockedState.manuallyStopped, false);
    assert.equal(unlockedState.sleeping, false);
    assert.equal(unlockedState.lastError, '');
    assert.equal(unlockedState.lastErrorCode, '');
    assert.ok(
      controller
        .getBufferedEvents()
        .some((e) => e.type === 'service_state_changed' && e.payload?.state === 'stopped' && e.payload?.reason === 'credentials_updated'),
      'clearReauthGate must emit service_state_changed { state: stopped, reason: credentials_updated }',
    );

    // service.status now exposes 'stopped' (UI start button unlocked) and saved account state
    const statusAfterImport = await rpcCall(srv.port, 'service.status');
    assert.equal(statusAfterImport.json?.ok, true);
    assert.equal(statusAfterImport.json.result.state, 'stopped');
    assert.equal(statusAfterImport.json.result.account.state, 'saved');

    // 3. LoopbackGateway lazy-wake starts a fresh worker with the new credentials instead of staying stuck at 401
    const lazyWakeModels = await httpRequest({
      port: gwPort,
      method: 'GET',
      path: '/v1/models',
      headers: {
        Host: `127.0.0.1:${gwPort}`,
        Authorization: `Bearer ${pairingKey}`,
      },
    });
    assert.equal(lazyWakeModels.statusCode, 200);
    assert.equal(lazyWakeModels.json?.data?.[0]?.id, 'gemini-2.5-pro');
    assert.equal(supervisor.getState().state, 'running');
    assert.equal(supervisor.clearReauthGate(), false, 'clearReauthGate must return false while worker is alive/running');

    const ensureOk = await supervisor.ensureRunning();
    assert.equal(ensureOk.ok, true);
    assert.equal(ensureOk.state, 'running');

    // 4. Verify accounts.switch, accounts.delete (active vs inactive), and accounts.clear_all on dead reauth_required
    const freshAccountId = store.getActiveAccount().id;
    const addExpiredSecond = await rpcCall(srv.port, 'accounts.import_text', {
      text: '__Secure-1PSID=ais-canary-old-03',
      addAsNew: true,
      displayName: 'Expired Second',
    });
    assert.equal(addExpiredSecond.json?.ok, true);
    const expiredAccountId = addExpiredSecond.json.result.account.id;
    await waitDeadReauth();

    // Switching active account clears dead reauth_required gate
    const switchRes = await rpcCall(srv.port, 'accounts.switch', { accountId: freshAccountId });
    assert.equal(switchRes.json?.ok, true);
    assert.equal(supervisor.getState().state, 'stopped');
    assert.equal(supervisor.getState().manuallyStopped, false);

    // Trigger dead reauth_required again with expired account active
    await rpcCall(srv.port, 'accounts.switch', { accountId: expiredAccountId });
    await rpcCall(srv.port, 'service.start');
    await waitDeadReauth();

    // Deleting INACTIVE account must NOT clear dead reauth_required gate
    const delInactive = await rpcCall(srv.port, 'accounts.delete', { accountId: freshAccountId });
    assert.equal(delInactive.json?.ok, true);
    assert.equal(supervisor.getState().state, 'reauth_required');

    // Deleting ACTIVE account MUST clear dead reauth_required gate
    const delActive = await rpcCall(srv.port, 'accounts.delete', { accountId: expiredAccountId });
    assert.equal(delActive.json?.ok, true);
    assert.equal(supervisor.getState().state, 'stopped');
    assert.equal(supervisor.getState().manuallyStopped, false);

    // Trigger dead reauth_required once more and verify accounts.clear_all unlocks it
    await rpcCall(srv.port, 'accounts.import_text', {
      text: '__Secure-1PSID=ais-canary-old-04',
      addAsNew: true,
      displayName: 'Expired Third',
    });
    await rpcCall(srv.port, 'service.start');
    await waitDeadReauth();

    const clearAllRes = await rpcCall(srv.port, 'accounts.clear_all');
    assert.equal(clearAllRes.json?.ok, true);
    assert.equal(supervisor.getState().state, 'stopped');
    assert.equal(supervisor.getState().manuallyStopped, false);
  } finally {
    await srv.close();
    await controller.dispose();
    for (const pid of spawnedPids) {
      assert.equal(isPidAlive(pid), false, `Worker PID ${pid} must not linger after dispose()`);
    }
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});
