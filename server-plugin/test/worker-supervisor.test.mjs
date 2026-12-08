import test from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { EncryptedStore } from '../src/storage.mjs';
import { EngineManager } from '../src/engine-manager.mjs';
import { WakeLockController } from '../src/wakelock.mjs';
import { WorkerSupervisor } from '../src/worker-supervisor.mjs';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const PLUGIN_DIR = path.resolve(__dirname, '..');
const REPO_ROOT = path.resolve(PLUGIN_DIR, '..');
const REAL_SERVICE_CANDIDATES = [
  path.join(REPO_ROOT, 'dist', 'windows-1.1.0', 'ais-service.exe'),
  path.join(REPO_ROOT, 'dist', 'windows-1.0.0', 'ais-service.exe'),
];

async function resolveRealServiceExe() {
  for (const candidate of REAL_SERVICE_CANDIDATES) {
    if (await fileExists(candidate)) {
      return candidate;
    }
  }
  return null;
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function waitFor(predicate, { timeoutMs = 4000, intervalMs = 15, label = 'condition' } = {}) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) {
      return;
    }
    await sleep(intervalMs);
  }
  assert.fail(`Timed out after ${timeoutMs}ms waiting for ${label}`);
}

async function makeTempDir(prefix = 'ais-task3-test-') {
  return fs.mkdtemp(path.join(os.tmpdir(), prefix));
}

async function fileExists(targetPath) {
  try {
    const st = await fs.stat(targetPath);
    return st.isFile();
  } catch {
    return false;
  }
}

/**
 * Create a controllable mock Node worker script mimicking `cmd/service/main.go`.
 * Behavior is controlled via a JSON config file path passed via env var `MOCK_WORKER_CFG`.
 */
async function createMockWorkerScript(dir) {
  const scriptPath = path.join(dir, 'mock-ais-service.mjs');
  const script = `
import fs from 'node:fs';
import readline from 'node:readline';

const args = process.argv.slice(2);
const cfgPath = process.env.MOCK_WORKER_CFG || '';
const cfg = cfgPath && fs.existsSync(cfgPath) ? JSON.parse(fs.readFileSync(cfgPath, 'utf8')) : {};

if (args.length === 1 && args[0] === '--check-account') {
  const chunks = [];
  process.stdin.on('data', (c) => chunks.push(c));
  process.stdin.on('end', () => {
    const raw = Buffer.concat(chunks).toString('utf8');
    if (raw.includes('DEVICE_BOUND_OK')) {
      process.stdout.write('stored_offline bound\\n');
    } else if (raw.includes('VALID_OK')) {
      process.stdout.write('stored_offline\\n');
    } else {
      process.stdout.write('invalid\\n');
    }
    process.exit(0);
  });
  process.stdin.resume();
} else if (args.length === 1 && args[0] === '--validate-proxy') {
  const chunks = [];
  process.stdin.on('data', (c) => chunks.push(c));
  process.stdin.on('end', () => {
    try {
      const parsed = JSON.parse(Buffer.concat(chunks).toString('utf8'));
      if (parsed && (parsed.mode === 'direct' || parsed.mode === 'system')) {
        process.stdout.write('ok\\n');
      } else if (parsed && parsed.mode === 'http' && parsed.host && parsed.port > 0) {
        process.stdout.write('ok\\n');
      } else {
        process.stdout.write('invalid\\n');
      }
    } catch {
      process.stdout.write('invalid\\n');
    }
    process.exit(0);
  });
  process.stdin.resume();
} else {
  const spawnIndexFile = cfg.spawnIndexFile || '';
  let spawnNum = 1;
  if (spawnIndexFile) {
    try {
      spawnNum = Number(fs.readFileSync(spawnIndexFile, 'utf8')) + 1;
    } catch {
      spawnNum = 1;
    }
    fs.writeFileSync(spawnIndexFile, String(spawnNum), 'utf8');
  }

  let seq = 0;
  let started = false;
  let capturedStartup = null;
  let lastFixtureExpiry = 0;
  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });

  function emit(line) {
    process.stdout.write(line + '\\n');
  }

  function emitEvent(type, payload) {
    seq += 1;
    emit('ctrl_event ' + JSON.stringify({
      seq,
      type,
      timestamp_ms: Date.now(),
      payload,
    }));
  }

  rl.on('line', (line) => {
    if (!started) {
      started = true;
      try {
        capturedStartup = JSON.parse(line);
      } catch {
        process.stderr.write('start_error invalid_settings\\n');
        process.exit(1);
        return;
      }

      if (cfg.recordStartupFile) {
        fs.writeFileSync(cfg.recordStartupFile, JSON.stringify({
          spawnNum,
          startup: capturedStartup,
        }), 'utf8');
      }

      if (cfg.startError || (cfg.startErrorOnSpawn && Number(cfg.startErrorOnSpawn) === spawnNum)) {
        process.stderr.write('start_error ' + (cfg.startError || cfg.startErrorCode || 'port_unavailable') + '\\n');
        process.exit(1);
        return;
      }

      if (cfg.neverReady) {
        return;
      }

      const startupDelayMs = Number(cfg.startupDelayMs || 0);
      setTimeout(() => {
        const port = 43000 + spawnNum;
        emit('ready http://127.0.0.1:' + port + '/v1');

        if (cfg.crashAfterReadyMs && (!cfg.crashMaxSpawns || spawnNum <= cfg.crashMaxSpawns)) {
          setTimeout(() => {
            process.exit(cfg.crashExitCode ?? 1);
          }, Number(cfg.crashAfterReadyMs));
        }

        if (cfg.emitReauthAfterMs) {
          setTimeout(() => {
            emitEvent('account_state_changed', {
              account_id: 'acct_reauth',
              state: 'expired',
              model_count: 0,
              online: false,
              device_bound: false,
              last_error: 'account_auth_expired',
            });
            emitEvent('service_state_changed', {
              state: 'reauth_required',
              reason: 'account_auth_expired',
            });
            if (cfg.crashAfterReauthMs) {
              setTimeout(() => process.exit(1), Number(cfg.crashAfterReauthMs));
            }
          }, Number(cfg.emitReauthAfterMs));
        }
      }, startupDelayMs);
      return;
    }

    if (line.startsWith('fixture_session ')) {
      lastFixtureExpiry = Number(line.slice('fixture_session '.length).trim()) || 0;
      emitEvent('config_changed', { fixture_session_expiry: lastFixtureExpiry });
      return;
    }

    if (line.startsWith('ctrl ')) {
      const req = JSON.parse(line.slice(5));
      if (req.method === 'service.status') {
        emit('ctrl_reply ' + JSON.stringify({
          id: req.id,
          ok: true,
          result: {
            state: 'running',
            service_state: 'running',
            engine: 'mock-engine',
            mode: 'offline-fixture',
            listen_port: 43000 + spawnNum,
            fixture_expiry: lastFixtureExpiry,
          },
        }));
      } else if (req.method === 'test.slow') {
        const delay = Number(req.params?.delayMs || 50);
        setTimeout(() => {
          emit('ctrl_reply ' + JSON.stringify({
            id: req.id,
            ok: true,
            result: { tag: req.params?.tag || 'slow', spawnNum },
          }));
        }, delay);
      } else if (req.method === 'test.hang') {
        // Intentionally never replies so stop() cancellation can be verified.
      } else if (req.method === 'test.burst_events') {
        const count = Number(req.params?.count || 135);
        for (let i = 1; i <= count; i += 1) {
          emitEvent('model_state_changed', { index: i });
        }
        emit('ctrl_reply ' + JSON.stringify({
          id: req.id,
          ok: true,
          result: { emitted: count },
        }));
      } else if (req.method === 'test.account_status_line') {
        emit('account_status online_ready 7 1');
        emit('ctrl_reply ' + JSON.stringify({ id: req.id, ok: true, result: { ok: true } }));
      } else if (req.method === 'test.emit_events') {
        const events = Array.isArray(req.params?.events) ? req.params.events : [];
        for (const item of events) {
          emitEvent(item.type, item.payload);
        }
        emit('ctrl_reply ' + JSON.stringify({ id: req.id, ok: true, result: { emitted: events.length } }));
      } else if (req.method === 'network.changed') {
        emit('ctrl_reply ' + JSON.stringify({
          id: req.id,
          ok: true,
          result: { state: 'running', reason: req.params?.reason || '' },
        }));
      } else if (req.method === 'account.set_active') {
        if (cfg.recordAccountSetFile) {
          fs.writeFileSync(cfg.recordAccountSetFile, JSON.stringify({
            account_id: req.params?.account_id,
            display_name: req.params?.display_name,
            has_credentials: Boolean(req.params?.credentials_base64),
            decoded: Buffer.from(req.params?.credentials_base64 || '', 'base64').toString('utf8'),
            force_cancel: Boolean(req.params?.force_cancel),
          }), 'utf8');
        }
        const initialState = cfg.accountInitialState || 'online_ready';
        emit('ctrl_reply ' + JSON.stringify({
          id: req.id,
          ok: true,
          result: {
            account_id: req.params?.account_id,
            display_name: req.params?.display_name,
            state: initialState,
            model_count: initialState === 'online_ready' ? 4 : 0,
            online: initialState === 'online_ready',
            device_bound: Boolean(cfg.accountDeviceBound),
            last_error: '',
          },
        }));
        if (initialState === 'verifying' && cfg.accountSettleDelayMs > 0) {
          setTimeout(() => {
            const finalState = cfg.accountFinalState || 'online_ready';
            emitEvent('account_state_changed', {
              account_id: req.params?.account_id,
              display_name: req.params?.display_name,
              state: finalState,
              model_count: finalState === 'online_ready' ? 5 : 0,
              online: finalState === 'online_ready',
              device_bound: Boolean(cfg.accountDeviceBound),
              last_verified_ms: Date.now(),
              last_error: '',
            });
          }, Number(cfg.accountSettleDelayMs));
        }
      } else if (req.method === 'account.clear_active') {
        emit('ctrl_reply ' + JSON.stringify({
          id: req.id,
          ok: true,
          result: { state: 'empty', model_count: 0, online: false, device_bound: false },
        }));
      } else {
        emit('ctrl_reply ' + JSON.stringify({
          id: req.id,
          ok: false,
          error_code: 'not_found',
          error: 'Unknown method',
        }));
      }
    }
  });

  rl.on('close', () => {
    if (!cfg.ignoreStdinClose) {
      process.exit(0);
    }
  });
}
`;
  await fs.writeFile(scriptPath, script, 'utf8');
  return scriptPath;
}

function createFakeEngineManager({ installed = true, binaryPath = '/mock/ais-service' } = {}) {
  let state = {
    platformId: 'windows-amd64',
    supported: true,
    installed,
    source: installed ? 'env' : 'none',
    binaryPath: installed ? binaryPath : '',
    expectedBinaryName: 'ais-service-windows-amd64.exe',
  };
  let rescanCalls = 0;
  return {
    getStatus: () => ({ ...state }),
    rescan: async () => {
      rescanCalls += 1;
      return { ...state };
    },
    setInstalled: (nextInstalled, nextPath = binaryPath) => {
      state = {
        ...state,
        installed: nextInstalled,
        source: nextInstalled ? 'env' : 'none',
        binaryPath: nextInstalled ? nextPath : '',
      };
    },
    getRescanCalls: () => rescanCalls,
  };
}

function createMockSpawn(scriptPath, cfgPath) {
  const spawns = [];
  const spawnFn = (binaryPath, args = [], opts = {}) => {
    spawns.push({ binaryPath, args: [...args], opts });
    return spawn(process.execPath, [scriptPath, ...args], {
      ...opts,
      env: {
        ...process.env,
        MOCK_WORKER_CFG: cfgPath,
      },
    });
  };
  return { spawnFn, spawns };
}

test('WorkerSupervisor: passes listen=127.0.0.1:0 and explicit cacheDir, handles RPC correlation, fixture session, network.changed, account sync & waitForAccountMs', async (t) => {
  const tmpDir = await makeTempDir();
  t.after(async () => fs.rm(tmpDir, { recursive: true, force: true }));

  const dataDir = path.join(tmpDir, 'data');
  const store = new EncryptedStore(dataDir);
  await store.init();
  await store.updateSettings({ queueMaxSize: 7, queueTimeoutSec: 45 });
  const futureExpiry = Date.now() + 600_000;
  await store.setOfflineSession(futureExpiry);
  const acct = await store.addAccount('Primary Acct', Buffer.from('FAKE_CRED_TOKEN_123', 'utf8'), true);

  const scriptPath = await createMockWorkerScript(tmpDir);
  const recordStartupFile = path.join(tmpDir, 'startup.json');
  const recordAccountSetFile = path.join(tmpDir, 'acct-set.json');
  const cfgPath = path.join(tmpDir, 'worker-cfg.json');
  await fs.writeFile(cfgPath, JSON.stringify({
    recordStartupFile,
    recordAccountSetFile,
    accountInitialState: 'verifying',
    accountSettleDelayMs: 40,
    accountFinalState: 'online_ready',
    accountDeviceBound: true,
  }), 'utf8');

  const wakeCalls = [];
  const wakeLock = { onServiceRunning: (v) => wakeCalls.push(v) };
  const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
  const { spawnFn } = createMockSpawn(scriptPath, cfgPath);

  const supervisor = new WorkerSupervisor({
    store,
    engineManager,
    wakeLock,
    spawnFn,
  });
  t.after(async () => supervisor.dispose());

  // Before start: not_started & sendControl returns service_not_running
  assert.equal(supervisor.getState().state, 'not_started');
  assert.equal(supervisor.getState().service_state, 'not_started');
  const stoppedRpc = await supervisor.sendControl('service.status');
  assert.equal(stoppedRpc.ok, false);
  assert.equal(stoppedRpc.error_code, 'service_not_running');

  // Start with waitForAccountMs so verifying -> online_ready settles
  const startRes = await supervisor.start({ reason: 'manual_start', waitForAccountMs: 1000 });
  assert.equal(startRes.ok, true);
  assert.equal(startRes.state, 'running');
  assert.match(startRes.internalBaseUrl, /^http:\/\/127\.0\.0\.1:\d+\/v1$/);
  assert.ok(startRes.internalPort > 0);

  // Review Focus #1: verify listen="127.0.0.1:0" and explicit cacheDir=store.getCacheDir()
  const recorded = JSON.parse(await fs.readFile(recordStartupFile, 'utf8'));
  assert.equal(recorded.startup.listen, '127.0.0.1:0');
  assert.equal(recorded.startup.cacheDir, store.getCacheDir());
  assert.equal(recorded.startup.pairingKey, store.getPairingKey());
  assert.equal(recorded.startup.eventsSubscribe, true);
  assert.equal(recorded.startup.maxQueueSize, 7);
  assert.equal(recorded.startup.queueTimeoutMs, 45000);
  assert.equal(recorded.startup.fixtureSessionExpiry, futureExpiry);
  assert.equal(recorded.startup.proxyConfig.mode, 'system');

  // Verify active account synced with credentials and force_cancel=true
  const acctRecorded = JSON.parse(await fs.readFile(recordAccountSetFile, 'utf8'));
  assert.equal(acctRecorded.account_id, acct.id);
  assert.equal(acctRecorded.display_name, 'Primary Acct');
  assert.equal(acctRecorded.decoded, 'FAKE_CRED_TOKEN_123');
  assert.equal(acctRecorded.force_cancel, true);

  // Verify account settled to online_ready and persisted back to store
  assert.equal(supervisor.getState().accountSnapshot.state, 'online_ready');
  assert.equal(supervisor.getState().accountSnapshot.model_count, 5);
  assert.equal(supervisor.getState().mode, 'online');
  await waitFor(() => store.getActiveAccount()?.state === 'online_ready', {
    label: 'store runtime meta persistence',
  });
  assert.equal(store.getActiveAccount().modelCount, 5);
  assert.equal(store.getActiveAccount().deviceBound, true);

  // Out-of-order concurrent RPC correlation
  const [slowA, fastB] = await Promise.all([
    supervisor.sendControl('test.slow', { delayMs: 60, tag: 'A' }),
    supervisor.sendControl('test.slow', { delayMs: 10, tag: 'B' }),
  ]);
  assert.equal(slowA.ok, true);
  assert.equal(slowA.result.tag, 'A');
  assert.equal(fastB.ok, true);
  assert.equal(fastB.result.tag, 'B');

  // Fixture session update & network.changed forwarding
  const nextExpiry = Date.now() + 900_000;
  await supervisor.sendFixtureSession(nextExpiry);
  const statusAfterFixture = await supervisor.sendControl('service.status');
  assert.equal(statusAfterFixture.ok, true);
  assert.equal(statusAfterFixture.result.fixture_expiry, nextExpiry);

  const netRes = await supervisor.notifyNetworkChanged('gateway_error');
  assert.equal(netRes.ok, true);
  assert.equal(netRes.result.reason, 'gateway_error');

  // account_status line handling
  await supervisor.sendControl('test.account_status_line');
  await waitFor(() => supervisor.getState().accountSnapshot?.model_count === 7, {
    label: 'account_status update',
  });
  assert.equal(supervisor.getState().accountSnapshot.device_bound, true);

  // Pending RPC settles immediately with service_not_running on stop()
  const hangingRpc = supervisor.sendControl('test.hang', {}, 30000);
  await sleep(20);
  await supervisor.stop({ manual: true });
  const hangResult = await hangingRpc;
  assert.equal(hangResult.ok, false);
  assert.equal(hangResult.error_code, 'service_not_running');

  assert.equal(supervisor.getState().state, 'stopped');
  assert.equal(supervisor.getState().manuallyStopped, true);
  assert.deepEqual(wakeCalls, [true, false]);
});

test('WorkerSupervisor: 128-entry event ring buffer overflow emits events_overflow and isolates subscriber errors', async (t) => {
  const tmpDir = await makeTempDir();
  t.after(async () => fs.rm(tmpDir, { recursive: true, force: true }));

  const store = new EncryptedStore(path.join(tmpDir, 'data'));
  await store.init();
  const scriptPath = await createMockWorkerScript(tmpDir);
  const cfgPath = path.join(tmpDir, 'worker-cfg.json');
  await fs.writeFile(cfgPath, JSON.stringify({}), 'utf8');

  const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
  const { spawnFn } = createMockSpawn(scriptPath, cfgPath);

  const supervisor = new WorkerSupervisor({ store, engineManager, spawnFn });
  t.after(async () => supervisor.dispose());

  const received = [];
  const unsubThrowing = supervisor.subscribeEvents(() => {
    throw new Error('boom from faulty subscriber');
  });
  const unsub = supervisor.subscribeEvents((evt) => {
    received.push(evt);
  });

  const startRes = await supervisor.start({ reason: 'manual_start' });
  assert.equal(startRes.ok, true);

  // Burst 135 worker events + 5 synthetic events -> > 128 entries
  const burstRes = await supervisor.sendControl('test.burst_events', { count: 135 });
  assert.equal(burstRes.ok, true);

  for (let i = 0; i < 5; i += 1) {
    supervisor.emitSyntheticEvent('engine_state_changed', { step: i });
  }

  await waitFor(() => received.some((e) => e.type === 'engine_state_changed' && e.payload?.step === 4), {
    label: 'all burst and synthetic events delivered',
  });

  const buffered = supervisor.getBufferedEvents();
  assert.equal(buffered.length, 128);

  const streamStatus = supervisor.getEventStreamStatus();
  assert.equal(streamStatus.resync_required, true);
  assert.ok(streamStatus.dropped_events >= 12, `Expected >= 12 dropped events, got ${streamStatus.dropped_events}`);
  assert.equal(streamStatus.latest_seq, supervisor.getState().latestEventSeq);
  assert.equal(streamStatus.dropped_events, supervisor.getState().droppedEvents);

  // Verify events_overflow was delivered to subscribers
  const overflowEvents = received.filter((e) => e.type === 'events_overflow');
  assert.ok(overflowEvents.length >= 1, 'Expected at least one events_overflow event');
  assert.equal(overflowEvents[0].payload.resync_required, true);

  // Verify strict monotonic seq across ALL delivered events
  for (let i = 1; i < received.length; i += 1) {
    assert.ok(
      received[i].seq > received[i - 1].seq,
      `Event seq not strictly monotonic at index ${i}: ${received[i - 1].seq} -> ${received[i].seq}`,
    );
  }

  // Verify unsubscribe stops further delivery
  const countBeforeUnsub = received.length;
  unsub();
  unsubThrowing();
  supervisor.emitSyntheticEvent('engine_state_changed', { afterUnsub: true });
  assert.equal(received.length, countBeforeUnsub);
});

test('WorkerSupervisor: Single-Flight ensureRunning() merges 3 concurrent callers into exactly 1 spawn', async (t) => {
  const tmpDir = await makeTempDir();
  t.after(async () => fs.rm(tmpDir, { recursive: true, force: true }));

  const store = new EncryptedStore(path.join(tmpDir, 'data'));
  await store.init();
  const scriptPath = await createMockWorkerScript(tmpDir);
  const cfgPath = path.join(tmpDir, 'worker-cfg.json');
  await fs.writeFile(cfgPath, JSON.stringify({ startupDelayMs: 60 }), 'utf8');

  const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
  const { spawnFn, spawns } = createMockSpawn(scriptPath, cfgPath);

  const supervisor = new WorkerSupervisor({ store, engineManager, spawnFn });
  t.after(async () => supervisor.dispose());

  const results = await Promise.all([
    supervisor.ensureRunning(),
    supervisor.ensureRunning(),
    supervisor.ensureRunning(),
  ]);

  assert.equal(spawns.length, 1, `Expected exactly 1 spawn, got ${spawns.length}`);
  for (const res of results) {
    assert.equal(res.ok, true);
    assert.equal(res.state, 'running');
    assert.equal(res.internalPort, results[0].internalPort);
    assert.equal(res.internalBaseUrl, results[0].internalBaseUrl);
  }

  // Subsequent ensureRunning while already running reuses worker without spawning
  const fourth = await supervisor.ensureRunning();
  assert.equal(fourth.ok, true);
  assert.equal(spawns.length, 1);
});

test('WorkerSupervisor: unexpected exit triggers finite [15, 25, 35]ms backoff up to 3 attempts then transitions to fatal_error', async (t) => {
  const tmpDir = await makeTempDir();
  t.after(async () => fs.rm(tmpDir, { recursive: true, force: true }));

  const store = new EncryptedStore(path.join(tmpDir, 'data'));
  await store.init();
  const scriptPath = await createMockWorkerScript(tmpDir);
  const spawnIndexFile = path.join(tmpDir, 'spawn-idx.txt');
  const cfgPath = path.join(tmpDir, 'worker-cfg.json');
  await fs.writeFile(cfgPath, JSON.stringify({
    spawnIndexFile,
    crashAfterReadyMs: 25,
    crashExitCode: 1,
  }), 'utf8');

  const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
  const { spawnFn, spawns } = createMockSpawn(scriptPath, cfgPath);

  const supervisor = new WorkerSupervisor({
    store,
    engineManager,
    spawnFn,
    backoffMs: [15, 25, 35],
    stableResetMs: 5000,
  });
  t.after(async () => supervisor.dispose());

  const stateEvents = [];
  supervisor.subscribeEvents((evt) => {
    if (evt.type === 'service_state_changed') {
      stateEvents.push(evt.payload);
    }
  });

  const startRes = await supervisor.start({ reason: 'manual_start' });
  assert.equal(startRes.ok, true);

  await waitFor(() => supervisor.getState().state === 'fatal_error', {
    timeoutMs: 4000,
    label: 'fatal_error after 3 backoff attempts',
  });

  // Give extra time to ensure no 5th spawn happens after fatal_error
  await sleep(120);
  assert.equal(spawns.length, 4, `Expected 1 initial + 3 recovery spawns = 4, got ${spawns.length}`);

  const recoveringEvents = stateEvents.filter((p) => p?.state === 'runtime_recovering');
  assert.equal(recoveringEvents.length, 3);
  assert.deepEqual(
    recoveringEvents.map((p) => ({ attempt: p.attempt, max_attempts: p.max_attempts })),
    [
      { attempt: 1, max_attempts: 3 },
      { attempt: 2, max_attempts: 3 },
      { attempt: 3, max_attempts: 3 },
    ],
  );

  // ensureRunning must NOT restart from fatal_error
  const wakeRes = await supervisor.ensureRunning();
  assert.equal(wakeRes.ok, false);
  assert.equal(wakeRes.state, 'fatal_error');
  assert.equal(wakeRes.error_code, 'fatal_error');
  assert.equal(spawns.length, 4);
});

test('WorkerSupervisor: stable running for stableResetMs resets recoveryAttempt to 0', async (t) => {
  const tmpDir = await makeTempDir();
  t.after(async () => fs.rm(tmpDir, { recursive: true, force: true }));

  const store = new EncryptedStore(path.join(tmpDir, 'data'));
  await store.init();
  const scriptPath = await createMockWorkerScript(tmpDir);
  const spawnIndexFile = path.join(tmpDir, 'spawn-idx.txt');
  const cfgPath = path.join(tmpDir, 'worker-cfg.json');
  // Crash only on spawn #1; spawn #2 stays stable
  await fs.writeFile(cfgPath, JSON.stringify({
    spawnIndexFile,
    crashAfterReadyMs: 25,
    crashMaxSpawns: 1,
    crashExitCode: 1,
  }), 'utf8');

  const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
  const { spawnFn, spawns } = createMockSpawn(scriptPath, cfgPath);

  const supervisor = new WorkerSupervisor({
    store,
    engineManager,
    spawnFn,
    backoffMs: [15, 25, 35],
    stableResetMs: 90,
  });
  t.after(async () => supervisor.dispose());

  await supervisor.start();
  await waitFor(() => spawns.length === 2 && supervisor.getState().state === 'running', {
    label: 'recovery spawn #2 running',
  });
  assert.equal(supervisor.getState().recoveryAttempt, 1);

  await waitFor(() => supervisor.getState().recoveryAttempt === 0, {
    timeoutMs: 1000,
    label: 'recoveryAttempt reset after stableResetMs',
  });
  assert.equal(supervisor.getState().state, 'running');
});

test('WorkerSupervisor: reauth_required, manual stop, non-recoverable start_error, and missing engine NEVER auto-restart', async (t) => {
  const tmpDir = await makeTempDir();
  t.after(async () => fs.rm(tmpDir, { recursive: true, force: true }));

  const store = new EncryptedStore(path.join(tmpDir, 'data'));
  await store.init();
  const scriptPath = await createMockWorkerScript(tmpDir);

  // Case 1: missing engine -> returns engine_not_installed without spawning
  {
    const engineManager = createFakeEngineManager({ installed: false });
    const { spawnFn, spawns } = createMockSpawn(scriptPath, '');
    const supervisor = new WorkerSupervisor({ store, engineManager, spawnFn, backoffMs: [15, 25, 35] });
    t.after(async () => supervisor.dispose());

    const res = await supervisor.start();
    assert.equal(res.ok, false);
    assert.equal(res.state, 'stopped');
    assert.equal(res.error_code, 'engine_not_installed');
    assert.equal(engineManager.getRescanCalls(), 1);
    assert.equal(spawns.length, 0);
  }

  // Case 2: non-recoverable start_error (all 4 non-recoverable codes)
  for (const errCode of [
    'port_unavailable',
    'core_initialization_failed',
    'invalid_settings',
    'proxy_config_error',
  ]) {
    const cfgPath = path.join(tmpDir, `cfg-${errCode}.json`);
    await fs.writeFile(cfgPath, JSON.stringify({ startError: errCode }), 'utf8');
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn, spawns } = createMockSpawn(scriptPath, cfgPath);
    const supervisor = new WorkerSupervisor({ store, engineManager, spawnFn, backoffMs: [15, 25, 35] });
    t.after(async () => supervisor.dispose());

    const res = await supervisor.start();
    assert.equal(res.ok, false);
    assert.equal(res.state, 'fatal_error');
    assert.equal(res.error_code, errCode);
    await sleep(90);
    assert.equal(spawns.length, 1, `Should not auto-restart on ${errCode}`);
  }

  // Case 3: reauth_required (even if worker subsequently crashes) -> NO restart & ensureRunning refuses
  {
    const cfgPath = path.join(tmpDir, 'cfg-reauth.json');
    await fs.writeFile(cfgPath, JSON.stringify({
      emitReauthAfterMs: 20,
      crashAfterReauthMs: 30,
    }), 'utf8');
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn, spawns } = createMockSpawn(scriptPath, cfgPath);
    const supervisor = new WorkerSupervisor({ store, engineManager, spawnFn, backoffMs: [15, 25, 35] });
    t.after(async () => supervisor.dispose());

    const res = await supervisor.start();
    assert.equal(res.ok, true);

    await waitFor(() => supervisor.getState().state === 'reauth_required', {
      label: 'reauth_required transition',
    });
    await sleep(120);
    assert.equal(spawns.length, 1, 'Must never auto-restart after reauth_required');
    assert.equal(supervisor.getState().state, 'reauth_required');

    const wakeRes = await supervisor.ensureRunning();
    assert.equal(wakeRes.ok, false);
    assert.equal(wakeRes.state, 'reauth_required');
    assert.equal(wakeRes.error_code, 'reauth_required');
    assert.equal(spawns.length, 1);
  }

  // Case 4: stop({ manual: true }) -> NO restart & ensureRunning respects manuallyStopped
  {
    const cfgPath = path.join(tmpDir, 'cfg-manual.json');
    await fs.writeFile(cfgPath, JSON.stringify({}), 'utf8');
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn, spawns } = createMockSpawn(scriptPath, cfgPath);
    const supervisor = new WorkerSupervisor({ store, engineManager, spawnFn, backoffMs: [15, 25, 35] });
    t.after(async () => supervisor.dispose());

    await supervisor.start();
    assert.equal(spawns.length, 1);
    await supervisor.stop({ manual: true });
    assert.equal(supervisor.getState().state, 'stopped');
    assert.equal(supervisor.getState().manuallyStopped, true);

    const blockedWake = await supervisor.ensureRunning();
    assert.equal(blockedWake.ok, false);
    assert.equal(blockedWake.state, 'stopped');
    assert.equal(blockedWake.error_code, 'service_not_running');
    assert.equal(spawns.length, 1);

    // Explicit allowFromManualStop=true permits wake
    const allowedWake = await supervisor.ensureRunning({ allowFromManualStop: true });
    assert.equal(allowedWake.ok, true);
    assert.equal(allowedWake.state, 'running');
    assert.equal(spawns.length, 2);
  }
});

test('WorkerSupervisor: idle sleep pauses while activeRequestCount > 0, sleeps when idle, and ensureRunning() wakes cleanly', async (t) => {
  const tmpDir = await makeTempDir();
  t.after(async () => fs.rm(tmpDir, { recursive: true, force: true }));

  const store = new EncryptedStore(path.join(tmpDir, 'data'));
  await store.init();
  const scriptPath = await createMockWorkerScript(tmpDir);
  const cfgPath = path.join(tmpDir, 'cfg-idle.json');
  await fs.writeFile(cfgPath, JSON.stringify({}), 'utf8');

  const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
  const { spawnFn, spawns } = createMockSpawn(scriptPath, cfgPath);

  const supervisor = new WorkerSupervisor({
    store,
    engineManager,
    spawnFn,
    idleSleepMsOverride: 60,
  });
  t.after(async () => supervisor.dispose());

  await supervisor.start();
  assert.equal(spawns.length, 1);

  // Active request blocks idle sleep
  supervisor.setActiveRequestCount(1);
  await sleep(130);
  assert.equal(supervisor.getState().state, 'running');
  assert.equal(supervisor.getState().sleeping, false);

  // Finish active request; notifyActivity keeps it awake briefly, then idle triggers sleep
  supervisor.setActiveRequestCount(0);
  await sleep(30);
  supervisor.notifyActivity();
  await sleep(30);
  assert.equal(supervisor.getState().state, 'running');

  await waitFor(() => supervisor.getState().state === 'stopped' && supervisor.getState().sleeping === true, {
    timeoutMs: 1000,
    label: 'idle sleep transition',
  });
  assert.equal(supervisor.getState().manuallyStopped, false);

  // Transparent lazy wake via ensureRunning()
  const wakeRes = await supervisor.ensureRunning();
  assert.equal(wakeRes.ok, true);
  assert.equal(wakeRes.state, 'running');
  assert.equal(supervisor.getState().sleeping, false);
  assert.equal(spawns.length, 2);
});

test('WorkerSupervisor: validateAccountRaw and validateProxyRaw invoke CLI validation flags', async (t) => {
  const tmpDir = await makeTempDir();
  t.after(async () => fs.rm(tmpDir, { recursive: true, force: true }));

  const store = new EncryptedStore(path.join(tmpDir, 'data'));
  await store.init();
  const scriptPath = await createMockWorkerScript(tmpDir);
  const cfgPath = path.join(tmpDir, 'cfg-cli.json');
  await fs.writeFile(cfgPath, JSON.stringify({}), 'utf8');

  const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
  const { spawnFn } = createMockSpawn(scriptPath, cfgPath);

  const supervisor = new WorkerSupervisor({ store, engineManager, spawnFn });
  t.after(async () => supervisor.dispose());

  const boundRes = await supervisor.validateAccountRaw(Buffer.from('DEVICE_BOUND_OK', 'utf8'));
  assert.deepEqual(boundRes, { state: 'stored_offline', deviceBound: true });

  const unboundRes = await supervisor.validateAccountRaw(Buffer.from('VALID_OK', 'utf8'));
  assert.deepEqual(unboundRes, { state: 'stored_offline', deviceBound: false });

  const invalidRes = await supervisor.validateAccountRaw(Buffer.from('BAD', 'utf8'));
  assert.deepEqual(invalidRes, { state: 'invalid', deviceBound: false });

  assert.equal(await supervisor.validateProxyRaw({ mode: 'direct' }), true);
  assert.equal(await supervisor.validateProxyRaw({ mode: 'http', host: '127.0.0.1', port: 7890 }), true);
  assert.equal(await supervisor.validateProxyRaw({ mode: 'http', host: '', port: 0 }), false);
});

test('WorkerSupervisor: startupTimeoutMs transitions to fatal_error, shutdownTimeoutMs escalates kill, waitForAccountMs never fails start, and syncActiveAccount recovers from reauth_required', async (t) => {
  const tmpDir = await makeTempDir();
  t.after(async () => fs.rm(tmpDir, { recursive: true, force: true }));

  const store = new EncryptedStore(path.join(tmpDir, 'data'));
  await store.init();
  const scriptPath = await createMockWorkerScript(tmpDir);

  // 1. startupTimeoutMs -> fatal_error with startup_timeout (does not stay stuck in starting)
  {
    const cfgPath = path.join(tmpDir, 'cfg-timeout.json');
    await fs.writeFile(cfgPath, JSON.stringify({ neverReady: true, ignoreStdinClose: true }), 'utf8');
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn } = createMockSpawn(scriptPath, cfgPath);
    const supervisor = new WorkerSupervisor({
      store,
      engineManager,
      spawnFn,
      startupTimeoutMs: 80,
      shutdownTimeoutMs: 120,
    });
    t.after(async () => supervisor.dispose());

    const res = await supervisor.start();
    assert.equal(res.ok, false);
    assert.equal(res.state, 'fatal_error');
    assert.equal(res.error_code, 'startup_timeout');
    assert.equal(supervisor.getState().state, 'fatal_error');
  }

  // 2. shutdownTimeoutMs escalates SIGTERM/SIGKILL when worker ignores stdin close
  {
    const cfgPath = path.join(tmpDir, 'cfg-stubborn.json');
    await fs.writeFile(cfgPath, JSON.stringify({ ignoreStdinClose: true }), 'utf8');
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn } = createMockSpawn(scriptPath, cfgPath);
    const supervisor = new WorkerSupervisor({
      store,
      engineManager,
      spawnFn,
      shutdownTimeoutMs: 150,
    });
    t.after(async () => supervisor.dispose());

    const startRes = await supervisor.start();
    assert.equal(startRes.ok, true);
    const t0 = Date.now();
    await supervisor.stop({ manual: true });
    assert.equal(supervisor.getState().state, 'stopped');
    assert.ok(Date.now() - t0 < 2000, 'Escalated stop should complete promptly');
  }

  // 3. waitForAccountMs timeout resolves start() cleanly without failing when still verifying
  {
    const acctStore = new EncryptedStore(path.join(tmpDir, 'data-verify'));
    await acctStore.init();
    await acctStore.addAccount('Slow Verify', Buffer.from('SLOW_CRED', 'utf8'), true);

    const cfgPath = path.join(tmpDir, 'cfg-slow-verify.json');
    await fs.writeFile(cfgPath, JSON.stringify({
      accountInitialState: 'verifying',
      accountSettleDelayMs: 600,
    }), 'utf8');
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn } = createMockSpawn(scriptPath, cfgPath);
    const supervisor = new WorkerSupervisor({ store: acctStore, engineManager, spawnFn });
    t.after(async () => supervisor.dispose());

    const res = await supervisor.start({ waitForAccountMs: 40 });
    assert.equal(res.ok, true);
    assert.equal(res.state, 'running');
    assert.equal(supervisor.getState().accountSnapshot.state, 'verifying');
  }

  // 4. syncActiveAccount recovers live worker from reauth_required back to running
  {
    const reauthStore = new EncryptedStore(path.join(tmpDir, 'data-reauth-recover'));
    await reauthStore.init();
    await reauthStore.addAccount('Fresh Acct', Buffer.from('FRESH_CRED', 'utf8'), true);

    const cfgPath = path.join(tmpDir, 'cfg-reauth-live.json');
    await fs.writeFile(cfgPath, JSON.stringify({
      emitReauthAfterMs: 25,
      accountInitialState: 'online_ready',
    }), 'utf8');
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn } = createMockSpawn(scriptPath, cfgPath);
    const supervisor = new WorkerSupervisor({ store: reauthStore, engineManager, spawnFn });
    t.after(async () => supervisor.dispose());

    await supervisor.start();
    await waitFor(() => supervisor.getState().state === 'reauth_required', {
      label: 'reauth_required state',
    });

    const syncRes = await supervisor.syncActiveAccount({ forceCancel: true });
    assert.equal(syncRes.ok, true);
    assert.equal(supervisor.getState().state, 'running');
  }
});

test('WorkerSupervisor regressions: live recovery preservation, old-session cleanup on failed restart, Go-ordered error clear, mkdir error guard, and consistent first-wake reauth_required', async (t) => {
  const tmpDir = await makeTempDir('ais-task3-reg-');
  t.after(async () => fs.rm(tmpDir, { recursive: true, force: true }));

  const scriptPath = await createMockWorkerScript(tmpDir);

  // (a1) Live network_recovering / Go-emitted runtime_recovering: ensureRunning() & start() MUST NOT kill/respawn
  {
    const store = new EncryptedStore(path.join(tmpDir, 'data-live-rec'));
    await store.init();
    const cfgPath = path.join(tmpDir, 'cfg-live-rec.json');
    await fs.writeFile(cfgPath, JSON.stringify({}), 'utf8');
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn, spawns } = createMockSpawn(scriptPath, cfgPath);
    const supervisor = new WorkerSupervisor({ store, engineManager, spawnFn });
    t.after(async () => supervisor.dispose());

    const initial = await supervisor.start();
    assert.equal(initial.ok, true);
    assert.equal(spawns.length, 1);

    for (const liveState of ['network_recovering', 'runtime_recovering']) {
      await supervisor.sendControl('test.emit_events', {
        events: [{ type: 'service_state_changed', payload: { state: liveState, reason: 'go_internal' } }],
      });
      await waitFor(() => supervisor.getState().state === liveState, {
        label: `live ${liveState}`,
      });

      const ensured = await supervisor.ensureRunning();
      assert.equal(ensured.ok, true);
      assert.equal(ensured.state, liveState);
      assert.equal(ensured.internalPort, initial.internalPort);
      assert.equal(ensured.internalBaseUrl, initial.internalBaseUrl);

      const startedAgain = await supervisor.start();
      assert.equal(startedAgain.ok, true);
      assert.equal(startedAgain.state, liveState);
      assert.equal(spawns.length, 1, `Must not kill/respawn live worker during ${liveState}`);
    }
  }

  // (a2) Dead-worker runtime_recovering: ensureRunning() does NOT reset _recoveryAttempt so 3-attempt cap holds
  {
    const store = new EncryptedStore(path.join(tmpDir, 'data-dead-rec'));
    await store.init();
    const spawnIndexFile = path.join(tmpDir, 'spawn-dead-rec.txt');
    const cfgPath = path.join(tmpDir, 'cfg-dead-rec.json');
    await fs.writeFile(cfgPath, JSON.stringify({
      spawnIndexFile,
      crashAfterReadyMs: 25,
      crashExitCode: 1,
    }), 'utf8');
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn, spawns } = createMockSpawn(scriptPath, cfgPath);
    const supervisor = new WorkerSupervisor({
      store,
      engineManager,
      spawnFn,
      backoffMs: [200, 200, 200],
      stableResetMs: 5000,
    });
    t.after(async () => supervisor.dispose());

    await supervisor.start();
    // Wait for crash #1 -> enters dead-worker runtime_recovering (attempt 1) waiting 200ms
    await waitFor(() => supervisor.getState().state === 'runtime_recovering' && supervisor.getState().recoveryAttempt === 1, {
      label: 'dead-worker runtime_recovering attempt 1',
    });

    // Wake early via ensureRunning() -> must preserve recoveryAttempt=1 (NOT reset to 0!)
    const earlyWake = await supervisor.ensureRunning();
    assert.equal(earlyWake.ok, true);
    assert.equal(supervisor.getState().recoveryAttempt, 1);

    // Wait for attempt 2 & 3 -> must still hit fatal_error at 4 total spawns
    await waitFor(() => supervisor.getState().state === 'fatal_error', {
      timeoutMs: 3000,
      label: 'fatal_error without bypassing 3-attempt limit',
    });
    assert.equal(spawns.length, 4);
  }

  // (b) Restarting over live reauth_required session whose replacement fails startup clears WakeLock, port, URL, and pending RPCs
  {
    const store = new EncryptedStore(path.join(tmpDir, 'data-restart-fail'));
    await store.init();
    const spawnIndexFile = path.join(tmpDir, 'spawn-restart-fail.txt');
    const cfgPath = path.join(tmpDir, 'cfg-restart-fail.json');
    await fs.writeFile(cfgPath, JSON.stringify({
      spawnIndexFile,
      startErrorOnSpawn: 2,
      startErrorCode: 'port_unavailable',
    }), 'utf8');

    const wakeCalls = [];
    const wakeLock = { onServiceRunning: (v) => wakeCalls.push(v) };
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn } = createMockSpawn(scriptPath, cfgPath);
    const supervisor = new WorkerSupervisor({ store, engineManager, wakeLock, spawnFn });
    t.after(async () => supervisor.dispose());

    const first = await supervisor.start();
    assert.equal(first.ok, true);
    assert.ok(first.internalPort > 0);
    assert.deepEqual(wakeCalls, [true]);

    // Move live worker into reauth_required
    await supervisor.sendControl('test.emit_events', {
      events: [{ type: 'service_state_changed', payload: { state: 'reauth_required', reason: 'account_auth_expired' } }],
    });
    await waitFor(() => supervisor.getState().state === 'reauth_required', {
      label: 'live reauth_required',
    });

    // Start an in-flight RPC that will never reply, then call start() whose replacement fails
    const pendingRpc = supervisor.sendControl('test.hang', {}, 30000);
    await sleep(15);

    const restartRes = await supervisor.start({ reason: 'manual_restart' });
    assert.equal(restartRes.ok, false);
    assert.equal(restartRes.state, 'fatal_error');
    assert.equal(restartRes.error_code, 'port_unavailable');

    // Pending RPC must have settled cleanly with service_not_running
    const rpcOutcome = await pendingRpc;
    assert.equal(rpcOutcome.ok, false);
    assert.equal(rpcOutcome.error_code, 'service_not_running');

    // Runtime session state and WakeLock must be completely cleared
    const st = supervisor.getState();
    assert.equal(st.internalPort, 0);
    assert.equal(st.internalBaseUrl, '');
    assert.equal(st.uptimeMs, 0);
    assert.equal(wakeCalls[wakeCalls.length - 1], false, 'WakeLock must be released on failed replacement startup');
  }

  // (c) Go-ordered service_state_changed { state: 'running' } before account_state_changed { state: 'online_ready' } clears lastError/lastErrorCode
  {
    const store = new EncryptedStore(path.join(tmpDir, 'data-go-order'));
    await store.init();
    const cfgPath = path.join(tmpDir, 'cfg-go-order.json');
    await fs.writeFile(cfgPath, JSON.stringify({}), 'utf8');
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn } = createMockSpawn(scriptPath, cfgPath);
    const supervisor = new WorkerSupervisor({
      store,
      engineManager,
      spawnFn,
      idleSleepMsOverride: 80,
    });
    t.after(async () => supervisor.dispose());

    await supervisor.start();
    // Emit recovery_state_changed -> reauth_required (should clear idle timer so it does NOT sleep)
    await supervisor.sendControl('test.emit_events', {
      events: [
        { type: 'recovery_state_changed', payload: { state: 'reauth_required', last_error: 'account_auth_expired' } },
      ],
    });
    await waitFor(() => supervisor.getState().state === 'reauth_required', {
      label: 'recovery_state_changed reauth_required',
    });
    assert.equal(supervisor.getState().lastErrorCode, 'account_auth_expired');
    await sleep(120);
    assert.equal(supervisor.getState().state, 'reauth_required', 'Idle timer must not sleep while in reauth_required');

    // Now emit Go order: service_state_changed(running) FIRST, then account_state_changed(online_ready)
    await supervisor.sendControl('test.emit_events', {
      events: [
        { type: 'service_state_changed', payload: { state: 'running', reason: '' } },
        {
          type: 'account_state_changed',
          payload: {
            account_id: 'acct_1',
            state: 'online_ready',
            model_count: 3,
            online: true,
            device_bound: false,
            last_error: '',
          },
        },
      ],
    });
    await waitFor(() => supervisor.getState().state === 'running' && supervisor.getState().mode === 'online', {
      label: 'Go-ordered running + online_ready',
    });
    assert.equal(supervisor.getState().lastError, '');
    assert.equal(supervisor.getState().lastErrorCode, '');
  }

  // (d) ensureRunning() returns { ok: false, state: 'reauth_required', error_code: 'reauth_required' } consistently on FIRST wake and subsequent wakes (and coalesced callers)
  {
    const store = new EncryptedStore(path.join(tmpDir, 'data-first-reauth'));
    await store.init();
    await store.addAccount('Expired Acct', Buffer.from('EXPIRED_CRED', 'utf8'), true);

    const cfgPath = path.join(tmpDir, 'cfg-first-reauth.json');
    await fs.writeFile(cfgPath, JSON.stringify({
      startupDelayMs: 30,
      accountInitialState: 'verifying',
      accountSettleDelayMs: 30,
      accountFinalState: 'expired',
    }), 'utf8');
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn, spawns } = createMockSpawn(scriptPath, cfgPath);
    const supervisor = new WorkerSupervisor({ store, engineManager, spawnFn });
    t.after(async () => supervisor.dispose());

    // Two concurrent callers (one direct, one coalesced) both waiting for account settlement
    const [firstWake, coalescedWake] = await Promise.all([
      supervisor.ensureRunning({ waitForAccountMs: 500 }),
      supervisor.ensureRunning({ waitForAccountMs: 500 }),
    ]);
    assert.equal(spawns.length, 1);
    assert.equal(firstWake.ok, false);
    assert.equal(firstWake.state, 'reauth_required');
    assert.equal(firstWake.error_code, 'reauth_required');
    assert.equal(coalescedWake.ok, false);
    assert.equal(coalescedWake.state, 'reauth_required');
    assert.equal(coalescedWake.error_code, 'reauth_required');

    // Subsequent wake must have identical contract and NOT respawn
    const secondWake = await supervisor.ensureRunning();
    assert.equal(secondWake.ok, false);
    assert.equal(secondWake.state, 'reauth_required');
    assert.equal(secondWake.error_code, 'reauth_required');
    assert.equal(spawns.length, 1);
  }

  // (e) Startup config / mkdir failure transitions cleanly to fatal_error without unhandled rejection
  {
    const store = new EncryptedStore(path.join(tmpDir, 'data-bad-cache'));
    await store.init();
    const blockingFile = path.join(tmpDir, 'not-a-directory');
    await fs.writeFile(blockingFile, 'blocker', 'utf8');
    const badCacheStore = {
      getCacheDir: () => path.join(blockingFile, 'subcache'),
      getPairingKey: () => store.getPairingKey(),
      getSettings: () => store.getSettings(),
      getProxyConfig: () => store.getProxyConfig(),
      getOfflineSession: () => store.getOfflineSession(),
      getActiveAccount: () => null,
      getAccountCredential: () => null,
      updateAccountRuntimeMeta: async () => null,
    };
    const engineManager = createFakeEngineManager({ installed: true, binaryPath: scriptPath });
    const { spawnFn, spawns } = createMockSpawn(scriptPath, '');
    const supervisor = new WorkerSupervisor({ store: badCacheStore, engineManager, spawnFn });
    t.after(async () => supervisor.dispose());

    const res = await supervisor.start();
    assert.equal(res.ok, false);
    assert.equal(res.state, 'fatal_error');
    assert.ok(res.error_code);
    assert.equal(supervisor.getState().state, 'fatal_error');
    assert.equal(spawns.length, 0);
  }
});

test('WorkerSupervisor: real ais-service.exe smoke test (start on 127.0.0.1:0, service.status, service.health_check, CLI validators, clean dispose)', async (t) => {
  const realServiceExe = await resolveRealServiceExe();
  if (!realServiceExe) {
    t.skip(`Real binary not found in ${REAL_SERVICE_CANDIDATES.join(' or ')}`);
    return;
  }

  const tmpDir = await makeTempDir('ais-real-smoke-');
  t.after(async () => fs.rm(tmpDir, { recursive: true, force: true }));

  const dataDir = path.join(tmpDir, 'data');
  const store = new EncryptedStore(dataDir);
  await store.init();

  const engineManager = new EngineManager({
    pluginDir: PLUGIN_DIR,
    dataDir,
    envVars: { ...process.env, AIS_SERVICE_BINARY: realServiceExe },
  });
  const wakeLock = new WakeLockController({ isTermux: false, mode: 'auto' });

  const supervisor = new WorkerSupervisor({
    store,
    engineManager,
    wakeLock,
  });
  t.after(async () => {
    await supervisor.dispose();
    wakeLock.dispose();
  });

  const startRes = await supervisor.start({ reason: 'smoke_test' });
  assert.equal(startRes.ok, true, `Real ais-service.exe failed to start: ${JSON.stringify(startRes)}`);
  assert.equal(startRes.state, 'running');
  assert.match(startRes.internalBaseUrl, /^http:\/\/127\.0\.0\.1:\d+\/v1$/);
  assert.ok(startRes.internalPort > 0);

  const statusRes = await supervisor.sendControl('service.status');
  assert.equal(statusRes.ok, true);
  assert.equal(statusRes.result.state, 'running');
  assert.equal(statusRes.result.listen_port, startRes.internalPort);
  assert.equal(statusRes.result.base_url, startRes.internalBaseUrl);

  const healthRes = await supervisor.sendControl('service.health_check', { probe_network: false });
  assert.equal(healthRes.ok, true);
  assert.equal(healthRes.result.local_listener, 'ok');
  assert.equal(healthRes.result.go_core, 'ok');
  assert.equal(healthRes.result.control_channel, 'ok');

  // Real CLI validation subcommands
  const acctCheck = await supervisor.validateAccountRaw(Buffer.from('not-a-valid-cookie-json', 'utf8'));
  assert.equal(acctCheck.state, 'invalid');
  assert.equal(acctCheck.deviceBound, false);

  assert.equal(await supervisor.validateProxyRaw({ mode: 'direct' }), true);
  assert.equal(await supervisor.validateProxyRaw({ mode: 'http', host: '', port: 0 }), false);

  await supervisor.dispose();
  assert.equal(supervisor.getState().state, 'stopped');
  assert.equal(supervisor.getState().internalPort, 0);
});
