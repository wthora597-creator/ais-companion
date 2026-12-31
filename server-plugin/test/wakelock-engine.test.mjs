import test from 'node:test';
import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import EventEmitter from 'node:events';
import fs from 'node:fs/promises';
import http from 'node:http';
import https from 'node:https';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import zlib from 'node:zlib';
import { fileURLToPath } from 'node:url';

import { WakeLockController } from '../src/wakelock.mjs';
import { EngineManager } from '../src/engine-manager.mjs';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const PLUGIN_DIR = path.resolve(__dirname, '..');

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function makeTempDir(prefix = 'ais-task2-test-') {
  return fs.mkdtemp(path.join(os.tmpdir(), prefix));
}

function sha256Hex(buf) {
  return crypto.createHash('sha256').update(buf).digest('hex');
}

const SERVER_SOCKETS = new WeakMap();

async function startServer(server, host = '127.0.0.1', protocol = 'http') {
  const sockets = new Set();
  SERVER_SOCKETS.set(server, sockets);
  server.on('connection', (sock) => {
    sockets.add(sock);
    sock.once('close', () => sockets.delete(sock));
  });
  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, host, () => {
      server.removeListener('error', reject);
      resolve();
    });
  });
  const addr = server.address();
  const hostAuthority = host.includes(':') ? `[${host}]` : host;
  return { port: addr.port, baseUrl: `${protocol}://${hostAuthority}:${addr.port}` };
}

function derLen(len) {
  if (len < 0x80) return Buffer.from([len]);
  const bytes = [];
  let n = len;
  while (n > 0) {
    bytes.unshift(n & 0xff);
    n >>= 8;
  }
  return Buffer.from([0x80 | bytes.length, ...bytes]);
}

function derTag(tag, content) {
  const buf = Buffer.isBuffer(content) ? content : Buffer.concat(content);
  return Buffer.concat([Buffer.from([tag]), derLen(buf.length), buf]);
}

function derSeq(items) {
  return derTag(0x30, items);
}

function derSet(items) {
  return derTag(0x31, items);
}

function derOid(dotStr) {
  const parts = dotStr.split('.').map(Number);
  const out = [parts[0] * 40 + parts[1]];
  for (let i = 2; i < parts.length; i += 1) {
    let val = parts[i];
    const enc = [val & 0x7f];
    val >>= 7;
    while (val > 0) {
      enc.unshift((val & 0x7f) | 0x80);
      val >>= 7;
    }
    out.push(...enc);
  }
  return derTag(0x06, Buffer.from(out));
}

function derInt(buf) {
  let b = Buffer.isBuffer(buf) ? buf : Buffer.from([buf]);
  if (b[0] & 0x80) {
    b = Buffer.concat([Buffer.from([0x00]), b]);
  }
  return derTag(0x02, b);
}

function derUtcTime(date) {
  const pad = (n) => String(n).padStart(2, '0');
  const str =
    pad(date.getUTCFullYear() % 100) +
    pad(date.getUTCMonth() + 1) +
    pad(date.getUTCDate()) +
    pad(date.getUTCHours()) +
    pad(date.getUTCMinutes()) +
    pad(date.getUTCSeconds()) +
    'Z';
  return derTag(0x17, Buffer.from(str, 'ascii'));
}

function generateSelfSignedLoopbackCert() {
  const { privateKey, publicKey } = crypto.generateKeyPairSync('rsa', { modulusLength: 2048 });
  const spkiDer = publicKey.export({ type: 'spki', format: 'der' });
  const keyPem = privateKey.export({ type: 'pkcs8', format: 'pem' });

  const sha256WithRsaAlg = derSeq([derOid('1.2.840.113549.1.1.11'), Buffer.from([0x05, 0x00])]);
  const commonName = derSeq([
    derSet([derSeq([derOid('2.5.4.3'), derTag(0x0c, Buffer.from('127.0.0.1', 'utf8'))])]),
  ]);

  const now = Date.now();
  const validity = derSeq([
    derUtcTime(new Date(now - 24 * 60 * 60 * 1000)),
    derUtcTime(new Date(now + 7 * 24 * 60 * 60 * 1000)),
  ]);

  const basicConstraintsExt = derSeq([
    derOid('2.5.29.19'),
    Buffer.from([0x01, 0x01, 0xff]), // critical: TRUE
    derTag(0x04, derSeq([Buffer.from([0x01, 0x01, 0xff])])), // CA: TRUE
  ]);
  const keyUsageExt = derSeq([
    derOid('2.5.29.15'),
    Buffer.from([0x01, 0x01, 0xff]), // critical: TRUE
    derTag(0x04, derTag(0x03, Buffer.from([0x02, 0xa4]))), // digitalSignature | keyEncipherment | keyCertSign
  ]);
  const sanExt = derSeq([
    derOid('2.5.29.17'),
    derTag(
      0x04,
      derSeq([
        // Intentionally ONLY IP SAN 127.0.0.1 (no DNS localhost) so TLS checkServerIdentity
        // strictly verifies `host: bareTargetHost` on IP-literal HTTPS targets.
        derTag(0x87, Buffer.from([127, 0, 0, 1])), // iPAddress 127.0.0.1
      ]),
    ),
  ]);

  const serial = crypto.randomBytes(8);
  serial[0] &= 0x7f;
  serial[0] |= 0x01;

  const tbs = derSeq([
    derTag(0xa0, derInt(2)), // v3
    derInt(serial),
    sha256WithRsaAlg,
    commonName,
    validity,
    commonName,
    spkiDer,
    derTag(0xa3, derSeq([basicConstraintsExt, keyUsageExt, sanExt])),
  ]);

  const signature = crypto.sign('sha256', tbs, privateKey);
  const certDer = derSeq([
    tbs,
    sha256WithRsaAlg,
    derTag(0x03, Buffer.concat([Buffer.from([0x00]), signature])),
  ]);

  const b64 = certDer.toString('base64').match(/.{1,64}/g).join('\n');
  const certPem = `-----BEGIN CERTIFICATE-----\n${b64}\n-----END CERTIFICATE-----\n`;
  return { key: keyPem, cert: certPem };
}

async function closeServer(server) {
  if (!server) return;
  if (typeof server.closeAllConnections === 'function') {
    server.closeAllConnections();
  }
  const tracked = SERVER_SOCKETS.get(server);
  if (tracked) {
    for (const sock of tracked) {
      if (!sock.destroyed) {
        sock.destroy();
      }
    }
    tracked.clear();
  }
  await new Promise((resolve) => server.close(() => resolve()));
}

async function writeManifest(dir, overrides = {}) {
  const manifest = {
    version: '1.2.0',
    releaseRepo: 'wthora597-creator/ais-companion',
    releaseTag: 'v1.2.0',
    checksumsAsset: 'SHA256SUMS-1.2.0',
    platforms: {
      'linux-amd64': {
        binaryName: 'ais-service-linux-amd64',
        assetName: 'ais-service-linux-amd64-1.2.0.gz',
        sha256: '',
      },
      'windows-amd64': {
        binaryName: 'ais-service-windows-amd64.exe',
        assetName: 'ais-service-windows-amd64-1.2.0.gz',
        sha256: '',
      },
    },
    ...overrides,
  };
  const manifestPath = path.join(dir, 'engine-manifest.json');
  await fs.writeFile(manifestPath, JSON.stringify(manifest, null, 2), 'utf8');
  return manifestPath;
}

const TEST_PLATFORM = Object.freeze({
  platformId: 'linux-amd64',
  supported: true,
  isTermux: false,
  binaryName: 'ais-service-linux-amd64',
  osLabel: 'Linux (x64)',
});

// ============================================================================
// WakeLockController Tests
// ============================================================================

test('WakeLockController: non-Termux is unsupported and never invokes external commands', () => {
  const spawnCalls = [];
  let existsCalled = 0;

  const ctrl = new WakeLockController({
    isTermux: false,
    mode: 'auto',
    releaseDelayMs: 20,
    maxHoldMs: 100,
    commandExistsFn: () => {
      existsCalled += 1;
      return true;
    },
    spawnFn: (cmd) => {
      spawnCalls.push(cmd);
    },
  });

  assert.deepEqual(ctrl.getStatus(), {
    supported: false,
    mode: 'auto',
    held: false,
    activeRequests: 0,
  });
  assert.equal(existsCalled, 0);

  const rel = ctrl.beginRequest();
  assert.equal(ctrl.getStatus().activeRequests, 1);
  assert.equal(ctrl.getStatus().held, false);
  rel();
  rel(); // idempotent
  assert.equal(ctrl.getStatus().activeRequests, 0);

  ctrl.setMode('always');
  ctrl.onServiceRunning(true);
  assert.equal(ctrl.getStatus().held, false);
  ctrl.dispose();

  assert.deepEqual(spawnCalls, []);
});

test('WakeLockController: Termux without termux-wake-lock binaries reports supported=false', () => {
  const spawnCalls = [];
  const ctrl = new WakeLockController({
    isTermux: true,
    mode: 'auto',
    commandExistsFn: (cmd) => cmd === 'termux-wake-lock', // missing unlock
    spawnFn: (cmd) => spawnCalls.push(cmd),
  });

  assert.equal(ctrl.getStatus().supported, false);
  const rel = ctrl.beginRequest();
  rel();
  ctrl.dispose();
  assert.deepEqual(spawnCalls, []);
});

test('WakeLockController: Termux auto mode ref-counting, idempotent release, and delayed unlock', async () => {
  const calls = [];
  const ctrl = new WakeLockController({
    isTermux: true,
    mode: 'auto',
    releaseDelayMs: 45,
    maxHoldMs: 5000,
    commandExistsFn: () => true,
    spawnFn: (cmd) => calls.push(cmd),
  });

  try {
    assert.deepEqual(ctrl.getStatus(), {
      supported: true,
      mode: 'auto',
      held: false,
      activeRequests: 0,
    });

    // 2 concurrent requests -> only 1 acquire
    const rel1 = ctrl.beginRequest();
    const rel2 = ctrl.beginRequest();
    assert.deepEqual(calls, ['termux-wake-lock']);
    assert.deepEqual(ctrl.getStatus(), {
      supported: true,
      mode: 'auto',
      held: true,
      activeRequests: 2,
    });

    // 1st release keeps lock held; duplicate calls are idempotent
    rel1();
    rel1();
    rel1();
    assert.equal(ctrl.getStatus().activeRequests, 1);
    assert.equal(ctrl.getStatus().held, true);
    assert.deepEqual(calls, ['termux-wake-lock']);

    // 2nd release drops count to 0 -> stays held during releaseDelayMs
    rel2();
    rel2();
    assert.equal(ctrl.getStatus().activeRequests, 0);
    assert.equal(ctrl.getStatus().held, true);
    assert.deepEqual(calls, ['termux-wake-lock']);

    // Wait past releaseDelayMs -> unlocks once
    await sleep(90);
    assert.equal(ctrl.getStatus().held, false);
    assert.deepEqual(calls, ['termux-wake-lock', 'termux-wake-unlock']);

    // New request cancels pending delayed unlock without double acquire
    const rel3 = ctrl.beginRequest();
    assert.deepEqual(calls, ['termux-wake-lock', 'termux-wake-unlock', 'termux-wake-lock']);
    rel3();
    await sleep(15); // before 45ms delay
    const rel4 = ctrl.beginRequest();
    await sleep(60); // original delay would have elapsed
    assert.equal(ctrl.getStatus().held, true);
    assert.deepEqual(calls, ['termux-wake-lock', 'termux-wake-unlock', 'termux-wake-lock']);

    rel4();
    await sleep(90);
    assert.equal(ctrl.getStatus().held, false);
    assert.deepEqual(calls, [
      'termux-wake-lock',
      'termux-wake-unlock',
      'termux-wake-lock',
      'termux-wake-unlock',
    ]);
  } finally {
    ctrl.dispose();
  }
});

test('WakeLockController: maxHoldMs safety auto-release unlocks orphaned requests', async () => {
  const calls = [];
  const ctrl = new WakeLockController({
    isTermux: true,
    mode: 'auto',
    releaseDelayMs: 20,
    maxHoldMs: 50,
    commandExistsFn: () => true,
    spawnFn: (cmd) => calls.push(cmd),
  });

  try {
    const leakedRelease = ctrl.beginRequest();
    assert.equal(ctrl.getStatus().held, true);
    assert.deepEqual(calls, ['termux-wake-lock']);

    await sleep(100);
    assert.equal(ctrl.getStatus().held, false);
    assert.deepEqual(calls, ['termux-wake-lock', 'termux-wake-unlock']);

    // Late release of orphaned request does not double-unlock or underflow
    leakedRelease();
    assert.equal(ctrl.getStatus().activeRequests, 0);
    assert.deepEqual(calls, ['termux-wake-lock', 'termux-wake-unlock']);

    // Subsequent request re-acquires cleanly
    const relNext = ctrl.beginRequest();
    assert.equal(ctrl.getStatus().held, true);
    assert.deepEqual(calls, ['termux-wake-lock', 'termux-wake-unlock', 'termux-wake-lock']);
    relNext();
  } finally {
    ctrl.dispose();
  }
});

test('WakeLockController: always mode tracks onServiceRunning, off mode never acquires, dispose cleans up', async () => {
  const calls = [];
  const ctrl = new WakeLockController({
    isTermux: true,
    mode: 'always',
    releaseDelayMs: 30,
    maxHoldMs: 5000,
    commandExistsFn: () => true,
    spawnFn: (cmd) => calls.push(cmd),
  });

  // Not running yet -> not held
  assert.equal(ctrl.getStatus().held, false);
  assert.deepEqual(calls, []);

  // Service starts -> acquires immediately
  ctrl.onServiceRunning(true);
  assert.equal(ctrl.getStatus().held, true);
  assert.deepEqual(calls, ['termux-wake-lock']);

  // Duplicate onServiceRunning(true) does not double acquire
  ctrl.onServiceRunning(true);
  assert.deepEqual(calls, ['termux-wake-lock']);

  // Switching to auto while idle releases after delay
  ctrl.setMode('auto');
  assert.equal(ctrl.getStatus().held, true);
  await sleep(75);
  assert.equal(ctrl.getStatus().held, false);
  assert.deepEqual(calls, ['termux-wake-lock', 'termux-wake-unlock']);

  // Switching back to always while serviceRunning=true acquires immediately
  ctrl.setMode('always');
  assert.equal(ctrl.getStatus().held, true);
  assert.deepEqual(calls, ['termux-wake-lock', 'termux-wake-unlock', 'termux-wake-lock']);

  // Switching to off immediately releases
  ctrl.setMode('off');
  assert.equal(ctrl.getStatus().held, false);
  assert.deepEqual(calls, [
    'termux-wake-lock',
    'termux-wake-unlock',
    'termux-wake-lock',
    'termux-wake-unlock',
  ]);

  // Off mode never acquires on request or service start
  const relOff = ctrl.beginRequest();
  ctrl.onServiceRunning(true);
  assert.equal(ctrl.getStatus().held, false);
  relOff();
  assert.equal(calls.length, 4);

  // Back to always and dispose() releases immediately and blocks future acquisitions
  ctrl.setMode('always');
  assert.equal(ctrl.getStatus().held, true);
  assert.equal(calls.length, 5);

  const relBeforeDispose = ctrl.beginRequest();
  assert.equal(ctrl.getStatus().activeRequests, 1);

  ctrl.dispose();
  assert.equal(ctrl.getStatus().held, false);
  assert.equal(ctrl.getStatus().activeRequests, 0);
  assert.equal(calls.length, 6);
  assert.equal(calls[5], 'termux-wake-unlock');

  // Post-dispose operations are safe no-ops
  relBeforeDispose();
  ctrl.onServiceRunning(true);
  const postRel = ctrl.beginRequest();
  postRel();
  ctrl.dispose();
  assert.equal(ctrl.getStatus().held, false);
  assert.equal(ctrl.getStatus().activeRequests, 0);
  assert.equal(calls.length, 6);
});

test('WakeLockController: validates mode and swallows external command errors safely', () => {
  assert.throws(
    () => new WakeLockController({ isTermux: true, mode: 'bogus' }),
    (err) => err && err.code === 'invalid_input',
  );

  // Test synchronous throw, rejected promise, and EventEmitter error
  let attempt = 0;
  const ctrl = new WakeLockController({
    isTermux: true,
    mode: 'always',
    commandExistsFn: () => true,
    spawnFn: () => {
      attempt += 1;
      if (attempt === 1) {
        throw new Error('sync spawn failure');
      }
      if (attempt === 2) {
        const ee = new EventEmitter();
        queueMicrotask(() => ee.emit('error', new Error('async child error')));
        return ee;
      }
      return Promise.reject(new Error('rejected spawn promise'));
    },
  });

  assert.throws(
    () => ctrl.setMode('invalid'),
    (err) => err && err.code === 'invalid_input',
  );

  assert.doesNotThrow(() => ctrl.onServiceRunning(true));
  assert.doesNotThrow(() => ctrl.onServiceRunning(true));
  assert.doesNotThrow(() => ctrl.onServiceRunning(false));
  assert.doesNotThrow(() => ctrl.dispose());
});

// ============================================================================
// EngineManager Tests
// ============================================================================

test('EngineManager: binary lookup priority AIS_SERVICE_BINARY > plugin/bin > data/bin', async () => {
  const tmpRoot = await makeTempDir('ais-engine-priority-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(path.join(pluginDir, 'bin'), { recursive: true });
  await fs.mkdir(path.join(dataDir, 'bin'), { recursive: true });
  const manifestPath = await writeManifest(pluginDir);

  const envBin = path.join(tmpRoot, 'custom-ais-service');
  const pluginBin = path.join(pluginDir, 'bin', TEST_PLATFORM.binaryName);
  const dataBin = path.join(dataDir, 'bin', TEST_PLATFORM.binaryName);

  try {
    // 0. None present
    let manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      envVars: {},
    });
    let st = await manager.rescan();
    assert.equal(st.installed, false);
    assert.equal(st.source, 'none');
    assert.equal(st.binaryPath, '');
    assert.equal(st.expectedBinaryName, TEST_PLATFORM.binaryName);
    assert.equal(st.manualBinDir, path.join(dataDir, 'bin'));
    assert.equal(st.version, '1.2.0');
    assert.equal(st.releaseTag, 'v1.2.0');
    assert.equal(st.assetName, 'ais-service-linux-amd64-1.2.0.gz');

    // 1. Only data/bin present
    await fs.writeFile(dataBin, 'data-bin');
    st = await manager.rescan();
    assert.equal(st.installed, true);
    assert.equal(st.source, 'data_bin');
    assert.equal(st.binaryPath, dataBin);

    // 2. plugin/bin overrides data/bin
    await fs.writeFile(pluginBin, 'plugin-bin');
    st = await manager.rescan();
    assert.equal(st.installed, true);
    assert.equal(st.source, 'plugin_bin');
    assert.equal(st.binaryPath, pluginBin);

    // 3. AIS_SERVICE_BINARY overrides plugin/bin & data/bin
    await fs.writeFile(envBin, 'env-bin');
    manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      envVars: { AIS_SERVICE_BINARY: envBin },
    });
    st = await manager.rescan();
    assert.equal(st.installed, true);
    assert.equal(st.source, 'env');
    assert.equal(st.binaryPath, envBin);

    // 4. Non-existent AIS_SERVICE_BINARY falls back to plugin_bin
    manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      envVars: { AIS_SERVICE_BINARY: path.join(tmpRoot, 'does-not-exist') },
    });
    st = await manager.rescan();
    assert.equal(st.installed, true);
    assert.equal(st.source, 'plugin_bin');
    assert.equal(st.binaryPath, pluginBin);
  } finally {
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: downloads valid .gz via local release server, verifies SHA256SUMS, gunzips, and installs atomically', async () => {
  const tmpRoot = await makeTempDir('ais-engine-ok-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });
  const manifestPath = await writeManifest(pluginDir);

  const rawBinary = Buffer.concat([
    Buffer.from('#!/bin/sh\necho "ais-engine-v1.2.0"\n', 'utf8'),
    crypto.randomBytes(64 * 1024),
  ]);
  const gzPayload = zlib.gzipSync(rawBinary);
  const expectedSha = sha256Hex(gzPayload);
  const assetName = 'ais-service-linux-amd64-1.2.0.gz';

  const server = http.createServer((req, res) => {
    if (req.url === '/SHA256SUMS-1.2.0') {
      res.writeHead(200, { 'Content-Type': 'text/plain' });
      res.end(`${expectedSha}  ${assetName}\n`);
      return;
    }
    if (req.url === `/${assetName}`) {
      // Redirect once to verify redirect following
      res.writeHead(302, { Location: `/cdn/${assetName}` });
      res.end();
      return;
    }
    if (req.url === `/cdn/${assetName}`) {
      res.writeHead(200, {
        'Content-Type': 'application/gzip',
        'Content-Length': String(gzPayload.length),
      });
      res.end(gzPayload);
      return;
    }
    res.writeHead(404);
    res.end('not found');
  });

  const { baseUrl } = await startServer(server);
  const progressEvents = [];

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({ mode: 'direct', scheme: '', host: '', port: 0, username: '', password: '' }),
      onProgress: (snap) => progressEvents.push(snap),
      envVars: {},
    });

    const result = await manager.downloadEngine({ releaseBaseUrl: baseUrl });
    assert.equal(result.installed, true);
    assert.equal(result.source, 'data_bin');
    assert.equal(result.downloadState, 'ready');
    assert.equal(result.verifiedSha256, expectedSha);
    assert.equal(result.progressPercent, 100);
    assert.equal(result.bytesDownloaded, gzPayload.length);
    assert.equal(result.totalBytes, gzPayload.length);
    assert.equal(result.errorCode, '');
    assert.equal(result.error, '');

    const installedPath = path.join(dataDir, 'bin', TEST_PLATFORM.binaryName);
    assert.equal(result.binaryPath, installedPath);
    const installedBytes = await fs.readFile(installedPath);
    assert.deepEqual(installedBytes, rawBinary);

    // Ensure progress callbacks saw downloading -> verifying -> ready
    const states = progressEvents.map((e) => e.downloadState);
    assert.ok(states.includes('downloading'), `expected downloading in ${JSON.stringify(states)}`);
    assert.ok(states.includes('verifying'), `expected verifying in ${JSON.stringify(states)}`);
    assert.equal(states[states.length - 1], 'ready');

    // No temp files left behind
    const binEntries = await fs.readdir(path.join(dataDir, 'bin'));
    assert.deepEqual(binEntries, [TEST_PLATFORM.binaryName]);
  } finally {
    await closeServer(server);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: tampered .gz (SHA-256 mismatch) fails with engine_verify_failed, cleans temps, preserves existing binary', async () => {
  const tmpRoot = await makeTempDir('ais-engine-tampered-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(path.join(dataDir, 'bin'), { recursive: true });
  const manifestPath = await writeManifest(pluginDir);

  const existingBinaryPath = path.join(dataDir, 'bin', TEST_PLATFORM.binaryName);
  const originalContent = Buffer.from('ORIGINAL-WORKING-BINARY-DO-NOT-CLOBBER', 'utf8');
  await fs.writeFile(existingBinaryPath, originalContent);

  const legitGz = zlib.gzipSync(Buffer.from('legit-engine-binary'));
  const tamperedGz = zlib.gzipSync(Buffer.from('evil-tampered-binary'));
  const expectedSha = sha256Hex(legitGz);
  const assetName = 'ais-service-linux-amd64-1.2.0.gz';

  const server = http.createServer((req, res) => {
    if (req.url === '/SHA256SUMS-1.2.0') {
      res.writeHead(200, { 'Content-Type': 'text/plain' });
      res.end(`${expectedSha}  ${assetName}\n`);
      return;
    }
    if (req.url === `/${assetName}`) {
      res.writeHead(200, { 'Content-Length': String(tamperedGz.length) });
      res.end(tamperedGz);
      return;
    }
    res.writeHead(404);
    res.end();
  });

  const { baseUrl } = await startServer(server);

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({ mode: 'direct', scheme: '', host: '', port: 0, username: '', password: '' }),
      envVars: {},
    });

    await assert.rejects(
      () => manager.downloadEngine({ releaseBaseUrl: baseUrl }),
      (err) => err && err.code === 'engine_verify_failed',
    );

    const status = manager.getStatus();
    assert.equal(status.downloadState, 'failed');
    assert.equal(status.errorCode, 'engine_verify_failed');

    // Existing binary untouched & zero leftover temp files
    const remainingEntries = await fs.readdir(path.join(dataDir, 'bin'));
    assert.deepEqual(remainingEntries, [TEST_PLATFORM.binaryName]);
    assert.deepEqual(await fs.readFile(existingBinaryPath), originalContent);
  } finally {
    await closeServer(server);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: non-gzip garbage with matching SHA-256 fails cleanly, cleans temps, preserves existing binary', async () => {
  const tmpRoot = await makeTempDir('ais-engine-nongz-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(path.join(dataDir, 'bin'), { recursive: true });
  const manifestPath = await writeManifest(pluginDir);

  const existingBinaryPath = path.join(dataDir, 'bin', TEST_PLATFORM.binaryName);
  const originalContent = Buffer.from('KEEP-ME-INTACT', 'utf8');
  await fs.writeFile(existingBinaryPath, originalContent);

  const garbagePayload = Buffer.from('this-is-definitely-not-a-gzip-stream-1234567890', 'utf8');
  const matchingSha = sha256Hex(garbagePayload);
  const assetName = 'ais-service-linux-amd64-1.2.0.gz';

  const server = http.createServer((req, res) => {
    if (req.url === '/SHA256SUMS-1.2.0') {
      res.writeHead(200, { 'Content-Type': 'text/plain' });
      res.end(`${matchingSha}  ${assetName}\n`);
      return;
    }
    if (req.url === `/${assetName}`) {
      res.writeHead(200, { 'Content-Length': String(garbagePayload.length) });
      res.end(garbagePayload);
      return;
    }
    res.writeHead(404);
    res.end();
  });

  const { baseUrl } = await startServer(server);

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({ mode: 'direct', scheme: '', host: '', port: 0, username: '', password: '' }),
      envVars: {},
    });

    await assert.rejects(
      () => manager.downloadEngine({ releaseBaseUrl: baseUrl }),
      (err) => err && err.code === 'engine_verify_failed',
    );

    const status = manager.getStatus();
    assert.equal(status.downloadState, 'failed');
    assert.equal(status.errorCode, 'engine_verify_failed');

    const remainingEntries = await fs.readdir(path.join(dataDir, 'bin'));
    assert.deepEqual(remainingEntries, [TEST_PLATFORM.binaryName]);
    assert.deepEqual(await fs.readFile(existingBinaryPath), originalContent);
  } finally {
    await closeServer(server);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: missing SHA-256 (empty manifest hash + 404 checksums) refuses install with engine_verify_failed', async () => {
  const tmpRoot = await makeTempDir('ais-engine-nosha-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });
  const manifestPath = await writeManifest(pluginDir);

  const gzPayload = zlib.gzipSync(Buffer.from('valid-gz-but-no-sha'));
  const assetName = 'ais-service-linux-amd64-1.2.0.gz';
  let assetRequested = false;

  const server = http.createServer((req, res) => {
    if (req.url === '/SHA256SUMS-1.2.0') {
      res.writeHead(404);
      res.end('not found');
      return;
    }
    if (req.url === `/${assetName}`) {
      assetRequested = true;
      res.writeHead(200, { 'Content-Length': String(gzPayload.length) });
      res.end(gzPayload);
      return;
    }
    res.writeHead(404);
    res.end();
  });

  const { baseUrl } = await startServer(server);

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({ mode: 'direct', scheme: '', host: '', port: 0, username: '', password: '' }),
      envVars: {},
    });

    await assert.rejects(
      () => manager.downloadEngine({ releaseBaseUrl: baseUrl }),
      (err) => err && err.code === 'engine_verify_failed',
    );

    assert.equal(assetRequested, false, 'must fail before downloading asset when checksum is missing');
    assert.equal(manager.getStatus().downloadState, 'failed');
    assert.equal(manager.getStatus().errorCode, 'engine_verify_failed');
  } finally {
    await closeServer(server);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: rejects path traversal in manifest binaryName / assetName with invalid_input', async () => {
  const tmpRoot = await makeTempDir('ais-engine-traversal-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });

  try {
    // 1. Traversal in binaryName
    const badBinaryManifest = await writeManifest(pluginDir, {
      platforms: {
        'linux-amd64': {
          binaryName: '../evil',
          assetName: 'ais-service-linux-amd64-1.2.0.gz',
          sha256: 'a'.repeat(64),
        },
      },
    });
    const m1 = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath: badBinaryManifest,
      platformInfo: TEST_PLATFORM,
      envVars: {},
    });
    await assert.rejects(() => m1.rescan(), (err) => err && err.code === 'invalid_input');
    await assert.rejects(
      () => m1.downloadEngine({ releaseBaseUrl: 'http://127.0.0.1:9' }),
      (err) => err && err.code === 'invalid_input',
    );

    // 2. Traversal in assetName
    const badAssetManifest = await writeManifest(pluginDir, {
      platforms: {
        'linux-amd64': {
          binaryName: 'ais-service-linux-amd64',
          assetName: '..\\evil.gz',
          sha256: 'a'.repeat(64),
        },
      },
    });
    const m2 = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath: badAssetManifest,
      platformInfo: TEST_PLATFORM,
      envVars: {},
    });
    await assert.rejects(() => m2.rescan(), (err) => err && err.code === 'invalid_input');
    await assert.rejects(
      () => m2.downloadEngine({ releaseBaseUrl: 'http://127.0.0.1:9' }),
      (err) => err && err.code === 'invalid_input',
    );
  } finally {
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: cancelDownload() aborts mid-download, sets cancelled, cleans temp files, and enforces single-flight busy guard', async () => {
  const tmpRoot = await makeTempDir('ais-engine-cancel-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });

  const fullGz = zlib.gzipSync(crypto.randomBytes(32 * 1024));
  const manifestPath = await writeManifest(pluginDir, {
    platforms: {
      'linux-amd64': {
        binaryName: 'ais-service-linux-amd64',
        assetName: 'ais-service-linux-amd64-1.2.0.gz',
        sha256: sha256Hex(fullGz),
      },
    },
  });

  let resolveFirstChunkSent;
  const firstChunkSent = new Promise((r) => {
    resolveFirstChunkSent = r;
  });

  const server = http.createServer((req, res) => {
    res.writeHead(200, { 'Content-Length': String(fullGz.length) });
    res.write(fullGz.subarray(0, 1024));
    resolveFirstChunkSent();
    // Hold connection open until client aborts
  });

  const { baseUrl } = await startServer(server);

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({ mode: 'direct', scheme: '', host: '', port: 0, username: '', password: '' }),
      envVars: {},
    });

    // Idle cancel returns { cancelled: false }
    assert.deepEqual(manager.cancelDownload(), { cancelled: false });

    const downloadPromise = manager.downloadEngine({ releaseBaseUrl: baseUrl });
    await firstChunkSent;
    await sleep(30); // let first chunk hit disk

    // Concurrent second download must reject with 'busy'
    await assert.rejects(
      () => manager.downloadEngine({ releaseBaseUrl: baseUrl }),
      (err) => err && err.code === 'busy',
    );

    const cancelRes = manager.cancelDownload();
    assert.deepEqual(cancelRes, { cancelled: true });

    await assert.rejects(
      () => downloadPromise,
      (err) => err && err.code === 'cancelled',
    );

    assert.equal(manager.getStatus().downloadState, 'cancelled');

    // All .download temp files must be cleaned up
    const binDir = path.join(dataDir, 'bin');
    const entries = await fs.readdir(binDir);
    assert.deepEqual(entries, []);
  } finally {
    await closeServer(server);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: downloads successfully through configured HTTP proxy with Basic auth', async () => {
  const tmpRoot = await makeTempDir('ais-engine-http-proxy-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });

  const rawBinary = Buffer.from('BINARY-VIA-HTTP-PROXY-1.2.0', 'utf8');
  const gzPayload = zlib.gzipSync(rawBinary);
  const expectedSha = sha256Hex(gzPayload);
  const assetName = 'ais-service-linux-amd64-1.2.0.gz';
  const manifestPath = await writeManifest(pluginDir);

  const originServer = http.createServer((req, res) => {
    if (req.url === '/SHA256SUMS-1.2.0') {
      res.writeHead(200, { 'Content-Type': 'text/plain' });
      res.end(`${expectedSha}  ${assetName}\n`);
      return;
    }
    if (req.url === `/${assetName}`) {
      res.writeHead(200, { 'Content-Length': String(gzPayload.length) });
      res.end(gzPayload);
      return;
    }
    res.writeHead(404);
    res.end();
  });

  const proxiedUrls = [];
  const expectedAuth = `Basic ${Buffer.from('proxyuser:proxypass').toString('base64')}`;

  const proxyServer = http.createServer((req, res) => {
    if (req.headers['proxy-authorization'] !== expectedAuth) {
      res.writeHead(407, { 'Proxy-Authenticate': 'Basic realm="test"' });
      res.end('Proxy auth required');
      return;
    }
    proxiedUrls.push(req.url);
    const target = new URL(req.url);
    const upstreamReq = http.request(
      {
        hostname: target.hostname,
        port: target.port,
        path: `${target.pathname}${target.search}`,
        method: req.method,
        agent: false,
      },
      (upstreamRes) => {
        res.writeHead(upstreamRes.statusCode, upstreamRes.headers);
        upstreamRes.pipe(res);
      },
    );
    upstreamReq.on('error', (err) => {
      res.writeHead(502);
      res.end(err.message);
    });
    req.pipe(upstreamReq);
  });

  const origin = await startServer(originServer);
  const proxy = await startServer(proxyServer);

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({
        mode: 'http',
        scheme: 'http',
        host: '127.0.0.1',
        port: proxy.port,
        username: 'proxyuser',
        password: 'proxypass',
      }),
      envVars: {},
    });

    const status = await manager.downloadEngine({ releaseBaseUrl: origin.baseUrl });
    assert.equal(status.installed, true);
    assert.equal(status.downloadState, 'ready');
    assert.equal(status.verifiedSha256, expectedSha);
    assert.equal(proxiedUrls.length, 2);
    assert.ok(proxiedUrls[0].endsWith('/SHA256SUMS-1.2.0'));
    assert.ok(proxiedUrls[1].endsWith(`/${assetName}`));

    const installedBytes = await fs.readFile(path.join(dataDir, 'bin', TEST_PLATFORM.binaryName));
    assert.deepEqual(installedBytes, rawBinary);
  } finally {
    await closeServer(proxyServer);
    await closeServer(originServer);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: downloads successfully through configured SOCKS5 proxy with RFC 1929 auth (no bypass)', async () => {
  const tmpRoot = await makeTempDir('ais-engine-socks5-proxy-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });

  const rawBinary = Buffer.from('BINARY-VIA-SOCKS5-PROXY-1.2.0', 'utf8');
  const gzPayload = zlib.gzipSync(rawBinary);
  const expectedSha = sha256Hex(gzPayload);
  const assetName = 'ais-service-linux-amd64-1.2.0.gz';
  const manifestPath = await writeManifest(pluginDir, {
    platforms: {
      'linux-amd64': {
        binaryName: 'ais-service-linux-amd64',
        assetName,
        sha256: expectedSha, // also tests inline manifest sha256
      },
    },
  });

  const allowedProxyLocalPorts = new Set();
  let directBypassAttempts = 0;
  let originServed = 0;

  const originServer = http.createServer((req, res) => {
    if (!allowedProxyLocalPorts.has(req.socket.remotePort)) {
      directBypassAttempts += 1;
      res.writeHead(403);
      res.end('direct connection forbidden');
      return;
    }
    if (req.url === `/${assetName}`) {
      originServed += 1;
      res.writeHead(200, { 'Content-Length': String(gzPayload.length) });
      res.end(gzPayload);
      return;
    }
    res.writeHead(404);
    res.end();
  });

  let socksConnections = 0;
  let forwardedClientToOriginBytes = 0;
  let forwardedOriginToClientBytes = 0;

  const socksServer = net.createServer((clientSocket) => {
    socksConnections += 1;
    let stage = 'greeting';
    let buf = Buffer.alloc(0);
    let upstream = null;

    const cleanup = () => {
      if (upstream && !upstream.destroyed) upstream.destroy();
      if (!clientSocket.destroyed) clientSocket.destroy();
    };
    clientSocket.on('error', cleanup);

    const onData = (chunk) => {
      buf = Buffer.concat([buf, chunk]);
      while (true) {
        if (stage === 'greeting') {
          if (buf.length < 2) return;
          const nmethods = buf[1];
          if (buf.length < 2 + nmethods) return;
          const methods = buf.subarray(2, 2 + nmethods);
          buf = buf.subarray(2 + nmethods);
          if (methods.includes(0x02)) {
            clientSocket.write(Buffer.from([0x05, 0x02]));
            stage = 'auth';
          } else {
            clientSocket.write(Buffer.from([0x05, 0xff]));
            cleanup();
            return;
          }
        } else if (stage === 'auth') {
          if (buf.length < 2) return;
          const ulen = buf[1];
          if (buf.length < 2 + ulen + 1) return;
          const plen = buf[2 + ulen];
          if (buf.length < 2 + ulen + 1 + plen) return;
          const user = buf.subarray(2, 2 + ulen).toString('utf8');
          const pass = buf.subarray(3 + ulen, 3 + ulen + plen).toString('utf8');
          buf = buf.subarray(3 + ulen + plen);
          if (user === 's5user' && pass === 's5pass') {
            clientSocket.write(Buffer.from([0x01, 0x00]));
            stage = 'request';
          } else {
            clientSocket.write(Buffer.from([0x01, 0x01]));
            cleanup();
            return;
          }
        } else if (stage === 'request') {
          if (buf.length < 4) return;
          const atyp = buf[3];
          let host = '';
          let offset = 4;
          if (atyp === 0x01) {
            if (buf.length < offset + 6) return;
            host = `${buf[offset]}.${buf[offset + 1]}.${buf[offset + 2]}.${buf[offset + 3]}`;
            offset += 4;
          } else if (atyp === 0x03) {
            if (buf.length < offset + 1) return;
            const dlen = buf[offset];
            if (buf.length < offset + 1 + dlen + 2) return;
            host = buf.subarray(offset + 1, offset + 1 + dlen).toString('utf8');
            offset += 1 + dlen;
          } else {
            cleanup();
            return;
          }
          const port = buf.readUInt16BE(offset);
          const remaining = buf.subarray(offset + 2);
          buf = Buffer.alloc(0);
          stage = 'tunnel';
          clientSocket.removeListener('data', onData);

          upstream = net.connect({ host, port }, () => {
            allowedProxyLocalPorts.add(upstream.localPort);
            clientSocket.write(Buffer.from([0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0]));
            if (remaining.length > 0) {
              forwardedClientToOriginBytes += remaining.length;
              upstream.write(remaining);
            }
            clientSocket.on('data', (d) => {
              forwardedClientToOriginBytes += d.length;
            });
            upstream.on('data', (d) => {
              forwardedOriginToClientBytes += d.length;
            });
            clientSocket.pipe(upstream);
            upstream.pipe(clientSocket);
          });
          upstream.on('error', cleanup);
          upstream.on('close', () => {
            if (!clientSocket.destroyed) {
              clientSocket.resume();
              clientSocket.end();
            }
          });
          clientSocket.on('close', () => {
            if (upstream && !upstream.destroyed) upstream.destroy();
          });
          return;
        } else {
          return;
        }
      }
    };

    clientSocket.on('data', onData);
  });

  const origin = await startServer(originServer);
  const socks = await startServer(socksServer);

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({
        mode: 'socks5',
        scheme: 'socks5',
        host: '127.0.0.1',
        port: socks.port,
        username: 's5user',
        password: 's5pass',
      }),
      envVars: {},
    });

    const status = await manager.downloadEngine({ releaseBaseUrl: origin.baseUrl });
    assert.equal(status.installed, true);
    assert.equal(status.downloadState, 'ready');
    assert.equal(status.verifiedSha256, expectedSha);
    assert.equal(directBypassAttempts, 0, 'traffic must never bypass SOCKS5 proxy');
    assert.equal(originServed, 1);
    assert.equal(socksConnections, 1);
    assert.ok(forwardedClientToOriginBytes > 0, 'client HTTP request bytes must traverse SOCKS5 tunnel');
    assert.ok(
      forwardedOriginToClientBytes >= gzPayload.length,
      'origin response bytes must traverse SOCKS5 tunnel',
    );

    const installedBytes = await fs.readFile(path.join(dataDir, 'bin', TEST_PLATFORM.binaryName));
    assert.deepEqual(installedBytes, rawBinary);
  } finally {
    await closeServer(socksServer);
    await closeServer(originServer);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: system proxy mode honors HTTP_PROXY env var', async () => {
  const tmpRoot = await makeTempDir('ais-engine-sys-proxy-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });

  const rawBinary = Buffer.from('BINARY-VIA-SYSTEM-HTTP-PROXY', 'utf8');
  const gzPayload = zlib.gzipSync(rawBinary);
  const expectedSha = sha256Hex(gzPayload);
  const assetName = 'ais-service-linux-amd64-1.2.0.gz';
  const manifestPath = await writeManifest(pluginDir, {
    platforms: {
      'linux-amd64': {
        binaryName: 'ais-service-linux-amd64',
        assetName,
        sha256: expectedSha,
      },
    },
  });

  const originServer = http.createServer((req, res) => {
    res.writeHead(200, { 'Content-Length': String(gzPayload.length) });
    res.end(gzPayload);
  });

  let proxyHits = 0;
  const proxyServer = http.createServer((req, res) => {
    proxyHits += 1;
    const target = new URL(req.url);
    const up = http.request(
      {
        hostname: target.hostname,
        port: target.port,
        path: `${target.pathname}${target.search}`,
        method: req.method,
        agent: false,
      },
      (upRes) => {
        res.writeHead(upRes.statusCode, upRes.headers);
        upRes.pipe(res);
      },
    );
    up.on('error', (err) => {
      res.writeHead(502);
      res.end(err.message);
    });
    req.pipe(up);
  });

  const origin = await startServer(originServer);
  const proxy = await startServer(proxyServer);

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({ mode: 'system', scheme: '', host: '', port: 0, username: '', password: '' }),
      envVars: { HTTP_PROXY: `http://127.0.0.1:${proxy.port}` },
    });

    const status = await manager.downloadEngine({ releaseBaseUrl: origin.baseUrl });
    assert.equal(status.installed, true);
    assert.equal(proxyHits, 1);
    assert.deepEqual(
      await fs.readFile(path.join(dataDir, 'bin', TEST_PLATFORM.binaryName)),
      rawBinary,
    );
  } finally {
    await closeServer(proxyServer);
    await closeServer(originServer);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: mid-download network drop fails with engine_download_failed, cleans temps, preserves existing binary', async () => {
  const tmpRoot = await makeTempDir('ais-engine-netdrop-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(path.join(dataDir, 'bin'), { recursive: true });

  const existingBinaryPath = path.join(dataDir, 'bin', TEST_PLATFORM.binaryName);
  const originalContent = Buffer.from('WORKING-BINARY-SURVIVES-NETWORK-DROP', 'utf8');
  await fs.writeFile(existingBinaryPath, originalContent);

  const fullGz = zlib.gzipSync(crypto.randomBytes(32 * 1024));
  const manifestPath = await writeManifest(pluginDir, {
    platforms: {
      'linux-amd64': {
        binaryName: 'ais-service-linux-amd64',
        assetName: 'ais-service-linux-amd64-1.2.0.gz',
        sha256: sha256Hex(fullGz),
      },
    },
  });

  const server = http.createServer((req, res) => {
    res.writeHead(200, { 'Content-Length': String(fullGz.length) });
    res.write(fullGz.subarray(0, 512));
    // Abruptly sever the TCP connection mid-download
    setTimeout(() => res.destroy(), 15);
  });

  const { baseUrl } = await startServer(server);

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({ mode: 'direct', scheme: '', host: '', port: 0, username: '', password: '' }),
      envVars: {},
    });

    await assert.rejects(
      () => manager.downloadEngine({ releaseBaseUrl: baseUrl }),
      (err) => err && err.code === 'engine_download_failed',
    );

    const status = manager.getStatus();
    assert.equal(status.downloadState, 'failed');
    assert.equal(status.errorCode, 'engine_download_failed');

    const entries = await fs.readdir(path.join(dataDir, 'bin'));
    assert.deepEqual(entries, [TEST_PLATFORM.binaryName]);
    assert.deepEqual(await fs.readFile(existingBinaryPath), originalContent);
  } finally {
    await closeServer(server);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: rejects disallowed redirect scheme and excessive redirect hops', async () => {
  const tmpRoot = await makeTempDir('ais-engine-redirect-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });

  const manifestPath = await writeManifest(pluginDir, {
    platforms: {
      'linux-amd64': {
        binaryName: 'ais-service-linux-amd64',
        assetName: 'ais-service-linux-amd64-1.2.0.gz',
        sha256: 'b'.repeat(64),
      },
    },
  });

  let mode = 'file-scheme';
  const server = http.createServer((req, res) => {
    if (mode === 'file-scheme') {
      res.writeHead(302, { Location: 'file:///etc/passwd' });
      res.end();
      return;
    }
    res.writeHead(302, { Location: '/loop' });
    res.end();
  });

  const { baseUrl } = await startServer(server);

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({ mode: 'direct', scheme: '', host: '', port: 0, username: '', password: '' }),
      envVars: {},
    });

    await assert.rejects(
      () => manager.downloadEngine({ releaseBaseUrl: baseUrl }),
      (err) => err && err.code === 'engine_download_failed',
    );

    mode = 'loop';
    await assert.rejects(
      () => manager.downloadEngine({ releaseBaseUrl: baseUrl }),
      (err) => err && err.code === 'engine_download_failed',
    );
  } finally {
    await closeServer(server);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: loads default engine-manifest.json and respects NO_PROXY in system mode', async () => {
  const tmpRoot = await makeTempDir('ais-engine-default-');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(dataDir, { recursive: true });

  const rawBinary = Buffer.from('DEFAULT-MANIFEST-BINARY', 'utf8');
  const gzPayload = zlib.gzipSync(rawBinary);
  const expectedSha = sha256Hex(gzPayload);

  try {
    // 1. Validate loading the real shipped engine-manifest.json directly.
    const realManager = new EngineManager({
      pluginDir: PLUGIN_DIR,
      dataDir,
      getProxyConfig: () => ({ mode: 'system', scheme: '', host: '', port: 0, username: '', password: '' }),
      envVars: {
        HTTP_PROXY: 'http://127.0.0.1:1',
        NO_PROXY: '127.0.0.1,localhost',
      },
    });
    const realInitial = await realManager.rescan();
    assert.equal(realInitial.supported, true);
    assert.equal(realInitial.version, '1.3.0');
    assert.equal(realInitial.releaseTag, 'v1.3.0');
    assert.ok(realInitial.assetName.endsWith('-1.3.0.gz'));

    // 2. Clone the real manifest with cleared sha256 entries to exercise remote SHA256SUMS fallback + NO_PROXY bypass
    //    even after engine-manifest.json is populated with release hashes.
    const clonedManifest = JSON.parse(
      await fs.readFile(path.join(PLUGIN_DIR, 'engine-manifest.json'), 'utf8'),
    );
    for (const entry of Object.values(clonedManifest.platforms || {})) {
      entry.sha256 = '';
    }
    const fallbackManifestPath = path.join(tmpRoot, 'engine-manifest-fallback.json');
    await fs.writeFile(fallbackManifestPath, JSON.stringify(clonedManifest, null, 2), 'utf8');

    const manager = new EngineManager({
      pluginDir: PLUGIN_DIR,
      dataDir,
      manifestPath: fallbackManifestPath,
      getProxyConfig: () => ({ mode: 'system', scheme: '', host: '', port: 0, username: '', password: '' }),
      envVars: {
        // Point HTTP_PROXY to a closed port; NO_PROXY must bypass it cleanly
        HTTP_PROXY: 'http://127.0.0.1:1',
        NO_PROXY: '127.0.0.1,localhost',
      },
    });

    const initial = await manager.rescan();
    assert.equal(initial.supported, true);
    assert.equal(initial.version, '1.3.0');
    assert.equal(initial.releaseTag, 'v1.3.0');
    assert.ok(initial.assetName.endsWith('-1.3.0.gz'));

    const server = http.createServer((req, res) => {
      if (req.url === '/SHA256SUMS-1.3.0') {
        res.writeHead(200, { 'Content-Type': 'text/plain' });
        res.end(`${expectedSha}  ${initial.assetName}\n`);
        return;
      }
      if (req.url === `/${initial.assetName}`) {
        res.writeHead(200, { 'Content-Length': String(gzPayload.length) });
        res.end(gzPayload);
        return;
      }
      res.writeHead(404);
      res.end();
    });

    const { baseUrl } = await startServer(server);
    try {
      const done = await manager.downloadEngine({ releaseBaseUrl: baseUrl });
      assert.equal(done.installed, true);
      assert.equal(done.source, 'data_bin');
      assert.equal(done.downloadState, 'ready');
      assert.equal(done.verifiedSha256, expectedSha);
      assert.deepEqual(await fs.readFile(done.binaryPath), rawBinary);
    } finally {
      await closeServer(server);
    }
  } finally {
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: SOCKS5 preserves coalesced leftover bytes sent with CONNECT reply', async () => {
  const tmpRoot = await makeTempDir('ais-engine-socks5-leftover-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });

  const rawBinary = Buffer.from('BINARY-FROM-COALESCED-SOCKS5-REPLY-BYTES', 'utf8');
  const gzPayload = zlib.gzipSync(rawBinary);
  const expectedSha = sha256Hex(gzPayload);
  const assetName = 'ais-service-linux-amd64-1.2.0.gz';
  const manifestPath = await writeManifest(pluginDir, {
    platforms: {
      'linux-amd64': {
        binaryName: 'ais-service-linux-amd64',
        assetName,
        sha256: expectedSha,
      },
    },
  });

  const httpHeader = Buffer.from(
    `HTTP/1.1 200 OK\r\nContent-Length: ${gzPayload.length}\r\nConnection: close\r\n\r\n`,
    'ascii',
  );
  const fullHttpResponse = Buffer.concat([httpHeader, gzPayload]);
  const socksReply = Buffer.from([0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0]);

  let coalescedWrites = 0;
  const socksServer = net.createServer((clientSocket) => {
    let stage = 'greeting';
    let buf = Buffer.alloc(0);
    clientSocket.on('error', () => clientSocket.destroy());
    clientSocket.on('data', (chunk) => {
      buf = Buffer.concat([buf, chunk]);
      if (stage === 'greeting') {
        if (buf.length < 3) return;
        buf = buf.subarray(2 + buf[1]);
        clientSocket.write(Buffer.from([0x05, 0x00]));
        stage = 'request';
      } else if (stage === 'request') {
        if (buf.length < 10) return;
        stage = 'done';
        coalescedWrites += 1;
        // Write SOCKS5 CONNECT reply and HTTP response coalesced in a SINGLE write.
        // Without pause() before unshift(), post-handshake bytes would drain across the async boundary.
        // Defer FIN until the HTTP request arrives so Node >=22.24 pre-flush EOF checks do not abort before reading the unshifted response.
        clientSocket.write(Buffer.concat([socksReply, fullHttpResponse]));
      } else if (stage === 'done') {
        clientSocket.end();
      }
    });
  });

  const socks = await startServer(socksServer);

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({
        mode: 'socks5',
        scheme: 'socks5',
        host: '127.0.0.1',
        port: socks.port,
        username: '',
        password: '',
      }),
      envVars: {},
    });

    // Unreachable origin port: only works if traffic truly goes through SOCKS5 tunnel!
    const status = await manager.downloadEngine({ releaseBaseUrl: 'http://127.0.0.1:1' });
    assert.equal(status.installed, true);
    assert.equal(status.downloadState, 'ready');
    assert.equal(status.verifiedSha256, expectedSha);
    assert.equal(coalescedWrites, 1);
    assert.deepEqual(
      await fs.readFile(path.join(dataDir, 'bin', TEST_PLATFORM.binaryName)),
      rawBinary,
    );
  } finally {
    await closeServer(socksServer);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: HTTPS over HTTP CONNECT proxy verifies auth, TLS IP identity, and tunnels without bypass', async () => {
  const tmpRoot = await makeTempDir('ais-engine-https-connect-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });

  const { key, cert } = generateSelfSignedLoopbackCert();
  const rawBinary = Buffer.from('HTTPS-BINARY-VIA-CONNECT-TUNNEL-1.2.0', 'utf8');
  const gzPayload = zlib.gzipSync(rawBinary);
  const expectedSha = sha256Hex(gzPayload);
  const assetName = 'ais-service-linux-amd64-1.2.0.gz';
  const manifestPath = await writeManifest(pluginDir);

  const allowedProxyLocalPorts = new Set();
  let directBypassAttempts = 0;
  let originServed = 0;

  const httpsOrigin = https.createServer({ key, cert }, (req, res) => {
    if (!allowedProxyLocalPorts.has(req.socket.remotePort)) {
      directBypassAttempts += 1;
      res.writeHead(403);
      res.end('direct connection forbidden');
      return;
    }
    originServed += 1;
    if (req.url === '/SHA256SUMS-1.2.0') {
      res.writeHead(200, { 'Content-Type': 'text/plain' });
      res.end(`${expectedSha}  ${assetName}\n`);
      return;
    }
    if (req.url === `/${assetName}`) {
      res.writeHead(200, { 'Content-Length': String(gzPayload.length) });
      res.end(gzPayload);
      return;
    }
    res.writeHead(404);
    res.end();
  });

  const expectedAuth = `Basic ${Buffer.from('connuser:connpass').toString('base64')}`;
  const connectTargets = [];
  let sawTlsClientHello = false;
  let clientToOriginBytes = 0;
  let originToClientBytes = 0;

  const proxyServer = http.createServer((req, res) => {
    res.writeHead(405);
    res.end('CONNECT only');
  });

  proxyServer.on('connect', (req, clientSocket, head) => {
    if (req.headers['proxy-authorization'] !== expectedAuth) {
      clientSocket.end('HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm="test"\r\n\r\n');
      return;
    }
    connectTargets.push(req.url);
    const [host, portStr] = req.url.split(':');
    const upstream = net.connect({ host, port: Number(portStr) }, () => {
      allowedProxyLocalPorts.add(upstream.localPort);
      clientSocket.write('HTTP/1.1 200 Connection Established\r\n\r\n');
      if (head && head.length > 0) {
        if (head[0] === 0x16 && head[1] === 0x03) sawTlsClientHello = true;
        clientToOriginBytes += head.length;
        upstream.write(head);
      }
      clientSocket.on('data', (chunk) => {
        if (chunk.length >= 2 && chunk[0] === 0x16 && chunk[1] === 0x03) {
          sawTlsClientHello = true;
        }
        clientToOriginBytes += chunk.length;
      });
      upstream.on('data', (chunk) => {
        originToClientBytes += chunk.length;
      });
      clientSocket.pipe(upstream);
      upstream.pipe(clientSocket);
    });
    const cleanup = () => {
      if (!upstream.destroyed) upstream.destroy();
      if (!clientSocket.destroyed) clientSocket.destroy();
    };
    upstream.on('error', cleanup);
    clientSocket.on('error', cleanup);
    upstream.on('close', () => {
      if (!clientSocket.destroyed) {
        clientSocket.resume();
        clientSocket.end();
      }
    });
    clientSocket.on('end', () => {
      if (!clientSocket.destroyed && clientSocket.writableEnded) {
        clientSocket.destroy();
      }
    });
    clientSocket.on('close', () => {
      if (!upstream.destroyed) upstream.destroy();
    });
  });

  const origin = await startServer(httpsOrigin, '127.0.0.1', 'https');
  const proxy = await startServer(proxyServer);

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({
        mode: 'http',
        scheme: 'http',
        host: '127.0.0.1',
        port: proxy.port,
        username: 'connuser',
        password: 'connpass',
      }),
      envVars: {},
    });

    // 1. Trusted CA + strict TLS identity check for IP literal 127.0.0.1 succeeds through CONNECT tunnel
    const status = await manager.downloadEngine({ releaseBaseUrl: origin.baseUrl, ca: cert });
    assert.equal(status.installed, true);
    assert.equal(status.downloadState, 'ready');
    assert.equal(status.verifiedSha256, expectedSha);
    assert.equal(directBypassAttempts, 0, 'HTTPS traffic must never bypass CONNECT proxy');
    assert.equal(originServed, 2);
    assert.deepEqual(connectTargets, [`127.0.0.1:${origin.port}`, `127.0.0.1:${origin.port}`]);
    assert.equal(sawTlsClientHello, true, 'TLS ClientHello must traverse CONNECT tunnel');
    assert.ok(clientToOriginBytes > 0);
    assert.ok(originToClientBytes > gzPayload.length);
    assert.deepEqual(
      await fs.readFile(path.join(dataDir, 'bin', TEST_PLATFORM.binaryName)),
      rawBinary,
    );

    // 2. Without custom CA, TLS verification remains strictly enforced even through CONNECT proxy
    await assert.rejects(
      () => manager.downloadEngine({ releaseBaseUrl: origin.baseUrl }),
      (err) => err && (err.code === 'engine_verify_failed' || err.code === 'engine_download_failed'),
    );
    assert.equal(connectTargets.length, 3, 'untrusted TLS attempt still went through CONNECT proxy');
    assert.equal(directBypassAttempts, 0);
  } finally {
    await closeServer(proxyServer);
    await closeServer(httpsOrigin);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: HTTPS over SOCKS5 proxy verifies RFC 1929 auth, TLS IP identity, and tunnels without bypass', async () => {
  const tmpRoot = await makeTempDir('ais-engine-https-socks5-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });

  const { key, cert } = generateSelfSignedLoopbackCert();
  const rawBinary = Buffer.from('HTTPS-BINARY-VIA-SOCKS5-TUNNEL-1.2.0', 'utf8');
  const gzPayload = zlib.gzipSync(rawBinary);
  const expectedSha = sha256Hex(gzPayload);
  const assetName = 'ais-service-linux-amd64-1.2.0.gz';
  const manifestPath = await writeManifest(pluginDir, {
    platforms: {
      'linux-amd64': {
        binaryName: 'ais-service-linux-amd64',
        assetName,
        sha256: expectedSha,
      },
    },
  });

  const allowedProxyLocalPorts = new Set();
  let directBypassAttempts = 0;
  let originServed = 0;

  const httpsOrigin = https.createServer({ key, cert }, (req, res) => {
    if (!allowedProxyLocalPorts.has(req.socket.remotePort)) {
      directBypassAttempts += 1;
      res.writeHead(403);
      res.end('direct connection forbidden');
      return;
    }
    originServed += 1;
    res.writeHead(200, { 'Content-Length': String(gzPayload.length) });
    res.end(gzPayload);
  });

  let socksConnections = 0;
  let sawTlsClientHello = false;
  let clientToOriginBytes = 0;
  let originToClientBytes = 0;

  const socksServer = net.createServer((clientSocket) => {
    socksConnections += 1;
    let stage = 'greeting';
    let buf = Buffer.alloc(0);
    let upstream = null;

    const cleanup = () => {
      if (upstream && !upstream.destroyed) upstream.destroy();
      if (!clientSocket.destroyed) clientSocket.destroy();
    };
    clientSocket.on('error', cleanup);

    const onData = (chunk) => {
      buf = Buffer.concat([buf, chunk]);
      while (true) {
        if (stage === 'greeting') {
          if (buf.length < 2) return;
          const nmethods = buf[1];
          if (buf.length < 2 + nmethods) return;
          const methods = buf.subarray(2, 2 + nmethods);
          buf = buf.subarray(2 + nmethods);
          if (methods.includes(0x02)) {
            clientSocket.write(Buffer.from([0x05, 0x02]));
            stage = 'auth';
          } else {
            clientSocket.write(Buffer.from([0x05, 0xff]));
            cleanup();
            return;
          }
        } else if (stage === 'auth') {
          if (buf.length < 2) return;
          const ulen = buf[1];
          if (buf.length < 2 + ulen + 1) return;
          const plen = buf[2 + ulen];
          if (buf.length < 2 + ulen + 1 + plen) return;
          const user = buf.subarray(2, 2 + ulen).toString('utf8');
          const pass = buf.subarray(3 + ulen, 3 + ulen + plen).toString('utf8');
          buf = buf.subarray(3 + ulen + plen);
          if (user === 'tlsuser' && pass === 'tlspass') {
            clientSocket.write(Buffer.from([0x01, 0x00]));
            stage = 'request';
          } else {
            clientSocket.write(Buffer.from([0x01, 0x01]));
            cleanup();
            return;
          }
        } else if (stage === 'request') {
          if (buf.length < 10) return;
          const atyp = buf[3];
          if (atyp !== 0x01) {
            cleanup();
            return;
          }
          const host = `${buf[4]}.${buf[5]}.${buf[6]}.${buf[7]}`;
          const port = buf.readUInt16BE(8);
          const remaining = buf.subarray(10);
          buf = Buffer.alloc(0);
          stage = 'tunnel';
          clientSocket.removeListener('data', onData);

          upstream = net.connect({ host, port }, () => {
            allowedProxyLocalPorts.add(upstream.localPort);
            clientSocket.write(Buffer.from([0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0]));
            if (remaining.length > 0) {
              if (remaining.length >= 2 && remaining[0] === 0x16 && remaining[1] === 0x03) {
                sawTlsClientHello = true;
              }
              clientToOriginBytes += remaining.length;
              upstream.write(remaining);
            }
            clientSocket.on('data', (d) => {
              if (d.length >= 2 && d[0] === 0x16 && d[1] === 0x03) {
                sawTlsClientHello = true;
              }
              clientToOriginBytes += d.length;
            });
            upstream.on('data', (d) => {
              originToClientBytes += d.length;
            });
            clientSocket.pipe(upstream);
            upstream.pipe(clientSocket);
          });
          upstream.on('error', cleanup);
          upstream.on('close', () => {
            if (!clientSocket.destroyed) {
              clientSocket.resume();
              clientSocket.end();
            }
          });
          clientSocket.on('close', () => {
            if (upstream && !upstream.destroyed) upstream.destroy();
          });
          return;
        } else {
          return;
        }
      }
    };

    clientSocket.on('data', onData);
  });

  const origin = await startServer(httpsOrigin, '127.0.0.1', 'https');
  const socks = await startServer(socksServer);

  try {
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({
        mode: 'socks5',
        scheme: 'socks5',
        host: '127.0.0.1',
        port: socks.port,
        username: 'tlsuser',
        password: 'tlspass',
      }),
      envVars: {},
    });

    const status = await manager.downloadEngine({ releaseBaseUrl: origin.baseUrl, ca: cert });
    assert.equal(status.installed, true);
    assert.equal(status.downloadState, 'ready');
    assert.equal(status.verifiedSha256, expectedSha);
    assert.equal(directBypassAttempts, 0, 'HTTPS traffic must never bypass SOCKS5 proxy');
    assert.equal(originServed, 1);
    assert.equal(socksConnections, 1);
    assert.equal(sawTlsClientHello, true, 'TLS ClientHello must traverse SOCKS5 tunnel');
    assert.ok(clientToOriginBytes > 0);
    assert.ok(originToClientBytes > gzPayload.length);
    assert.deepEqual(
      await fs.readFile(path.join(dataDir, 'bin', TEST_PLATFORM.binaryName)),
      rawBinary,
    );

    // Without custom CA, default TLS verification remains strictly enforced over SOCKS5
    await assert.rejects(
      () => manager.downloadEngine({ releaseBaseUrl: origin.baseUrl }),
      (err) => err && err.code === 'engine_download_failed',
    );
    assert.equal(socksConnections, 2, 'untrusted TLS attempt still went through SOCKS5 proxy');
    assert.equal(directBypassAttempts, 0);
  } finally {
    await closeServer(socksServer);
    await closeServer(httpsOrigin);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: handles IPv6 NO_PROXY, malformed proxy percent-encoding, and redacts timeout URL query', async () => {
  const tmpRoot = await makeTempDir('ais-engine-hardening-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });

  const rawBinary = Buffer.from('HARDENING-BINARY-1.2.0', 'utf8');
  const gzPayload = zlib.gzipSync(rawBinary);
  const expectedSha = sha256Hex(gzPayload);
  const assetName = 'ais-service-linux-amd64-1.2.0.gz';
  const manifestPath = await writeManifest(pluginDir, {
    platforms: {
      'linux-amd64': {
        binaryName: 'ais-service-linux-amd64',
        assetName,
        sha256: expectedSha,
      },
    },
  });

  // 1. Malformed percent-encoding in HTTP_PROXY credentials does not throw URIError
  const originServer = http.createServer((req, res) => {
    res.writeHead(200, { 'Content-Length': String(gzPayload.length) });
    res.end(gzPayload);
  });
  let receivedAuth = '';
  const proxyServer = http.createServer((req, res) => {
    receivedAuth = req.headers['proxy-authorization'] || '';
    const target = new URL(req.url);
    const up = http.request(
      {
        hostname: target.hostname,
        port: target.port,
        path: `${target.pathname}${target.search}`,
        method: req.method,
        agent: false,
      },
      (upRes) => {
        res.writeHead(upRes.statusCode, upRes.headers);
        upRes.pipe(res);
      },
    );
    up.on('error', (err) => {
      res.writeHead(502);
      res.end(err.message);
    });
    req.pipe(up);
  });

  // 2. Stalling server that redirects to a query-string URL and hangs before response headers
  const stallServer = http.createServer((req, res) => {
    if (req.url === `/${assetName}`) {
      res.writeHead(302, { Location: '/slow?token=super-secret-query-token' });
      res.end();
      return;
    }
    // Intentionally never write headers -> trigger req.setTimeout
  });

  const origin = await startServer(originServer);
  const proxy = await startServer(proxyServer);
  const stall = await startServer(stallServer);

  try {
    const mBadPct = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({ mode: 'system', scheme: '', host: '', port: 0, username: '', password: '' }),
      envVars: { HTTP_PROXY: `http://user%ZZ:pass%GG@127.0.0.1:${proxy.port}` },
    });
    const st1 = await mBadPct.downloadEngine({ releaseBaseUrl: origin.baseUrl });
    assert.equal(st1.installed, true);
    assert.equal(
      receivedAuth,
      `Basic ${Buffer.from('user%ZZ:pass%GG').toString('base64')}`,
    );

    // 3. Timeout error redacts query string from targetUrl
    const mTimeout = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({ mode: 'direct', scheme: '', host: '', port: 0, username: '', password: '' }),
      envVars: {},
    });
    let caughtTimeoutErr = null;
    try {
      await mTimeout.downloadEngine({ releaseBaseUrl: stall.baseUrl, timeoutMs: 60 });
    } catch (err) {
      caughtTimeoutErr = err;
    }
    assert.ok(caughtTimeoutErr, 'expected timeout error');
    assert.equal(caughtTimeoutErr.code, 'engine_download_failed');
    assert.equal(
      caughtTimeoutErr.message.includes('super-secret-query-token'),
      false,
      `timeout error must redact query string, got: ${caughtTimeoutErr.message}`,
    );

    // 4. IPv6 NO_PROXY ('::1') bypasses broken HTTP_PROXY cleanly when loopback IPv6 is available
    let ipv6Origin = null;
    try {
      ipv6Origin = http.createServer((req, res) => {
        res.writeHead(200, { 'Content-Length': String(gzPayload.length) });
        res.end(gzPayload);
      });
      const v6 = await startServer(ipv6Origin, '::1', 'http');
      const mV6 = new EngineManager({
        pluginDir,
        dataDir,
        manifestPath,
        platformInfo: TEST_PLATFORM,
        getProxyConfig: () => ({ mode: 'system', scheme: '', host: '', port: 0, username: '', password: '' }),
        envVars: {
          HTTP_PROXY: 'http://127.0.0.1:1',
          NO_PROXY: '::1',
        },
      });
      const stV6 = await mV6.downloadEngine({ releaseBaseUrl: v6.baseUrl });
      assert.equal(stV6.installed, true);
    } finally {
      await closeServer(ipv6Origin);
    }
  } finally {
    await closeServer(stallServer);
    await closeServer(proxyServer);
    await closeServer(originServer);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});

test('EngineManager: keeps single-flight busy guard active across rescan() and clears it before final ready progress', async () => {
  const tmpRoot = await makeTempDir('ais-engine-rescan-guard-');
  const pluginDir = path.join(tmpRoot, 'plugin');
  const dataDir = path.join(tmpRoot, 'data');
  await fs.mkdir(pluginDir, { recursive: true });
  await fs.mkdir(dataDir, { recursive: true });

  const rawBinary = Buffer.from('RESCAN-GUARD-BINARY-1.2.0', 'utf8');
  const gzPayload = zlib.gzipSync(rawBinary);
  const expectedSha = sha256Hex(gzPayload);
  const assetName = 'ais-service-linux-amd64-1.2.0.gz';
  const manifestPath = await writeManifest(pluginDir, {
    platforms: {
      'linux-amd64': {
        binaryName: 'ais-service-linux-amd64',
        assetName,
        sha256: expectedSha,
      },
    },
  });

  const server = http.createServer((req, res) => {
    if (req.url === `/${assetName}`) {
      res.writeHead(200, { 'Content-Length': String(gzPayload.length) });
      res.end(gzPayload);
      return;
    }
    res.writeHead(404);
    res.end();
  });

  const { baseUrl } = await startServer(server);

  try {
    let resolveRescanEntered;
    const rescanEntered = new Promise((r) => {
      resolveRescanEntered = r;
    });
    let releaseRescan;
    const allowRescanFinish = new Promise((r) => {
      releaseRescan = r;
    });

    let cancelDuringReadyProgress = null;
    const manager = new EngineManager({
      pluginDir,
      dataDir,
      manifestPath,
      platformInfo: TEST_PLATFORM,
      getProxyConfig: () => ({ mode: 'direct', scheme: '', host: '', port: 0, username: '', password: '' }),
      onProgress: (snap) => {
        if (snap.downloadState === 'ready') {
          // By the time final 'ready' progress emits, activeDownload must already be cleared
          cancelDuringReadyProgress = manager.cancelDownload();
        }
      },
      envVars: {},
    });

    const origRescan = manager.rescan.bind(manager);
    manager.rescan = async () => {
      resolveRescanEntered();
      await allowRescanFinish;
      return origRescan();
    };

    const firstDownload = manager.downloadEngine({ releaseBaseUrl: baseUrl });
    await rescanEntered;

    // While rescan() is still pending, concurrent downloadEngine() must reject with 'busy'
    await assert.rejects(
      () => manager.downloadEngine({ releaseBaseUrl: baseUrl }),
      (err) => err && err.code === 'busy',
    );

    releaseRescan();
    const status = await firstDownload;
    assert.equal(status.downloadState, 'ready');
    assert.equal(status.installed, true);
    assert.deepEqual(cancelDuringReadyProgress, { cancelled: false });
  } finally {
    await closeServer(server);
    await fs.rm(tmpRoot, { recursive: true, force: true });
  }
});
