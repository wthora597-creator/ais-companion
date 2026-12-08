import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import crypto from 'node:crypto';
import { fileURLToPath } from 'node:url';

import {
  SUPPORTED_PLATFORMS,
  detectPlatform,
  resolveDataDir,
  ensureExecutable,
} from '../src/platform.mjs';
import {
  MAX_ACCOUNT_BYTES,
  DEFAULT_SETTINGS,
  EncryptedStore,
} from '../src/storage.mjs';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const PLUGIN_DIR = path.resolve(__dirname, '..');

async function makeTempDir(prefix = 'ais-plugin-test-') {
  return fs.mkdtemp(path.join(os.tmpdir(), prefix));
}

test('package.json and engine-manifest.json match exact v1.1.0 zero-dependency contract', async () => {
  const pkg = JSON.parse(await fs.readFile(path.join(PLUGIN_DIR, 'package.json'), 'utf8'));
  assert.equal(pkg.name, 'ais-companion-st-server-plugin');
  assert.equal(pkg.version, '1.1.0');
  assert.equal(pkg.type, 'module');
  assert.equal(pkg.main, 'index.mjs');
  assert.equal(pkg.engines?.node, '>=18.18.0');
  assert.equal('dependencies' in pkg, false, 'package.json must not declare runtime dependencies');

  const manifest = JSON.parse(
    await fs.readFile(path.join(PLUGIN_DIR, 'engine-manifest.json'), 'utf8'),
  );
  assert.equal(manifest.version, '1.1.0');
  assert.equal(manifest.releaseRepo, 'wthora597-creator/ais-companion');
  assert.equal(manifest.releaseTag, 'v1.1.0');
  assert.equal(manifest.checksumsAsset, 'SHA256SUMS-1.1.0');

  const expectedPlatforms = {
    'android-arm64': {
      binaryName: 'ais-service-android-arm64',
      assetName: 'ais-service-android-arm64-1.1.0.gz',
    },
    'android-x86_64': {
      binaryName: 'ais-service-android-x86_64',
      assetName: 'ais-service-android-x86_64-1.1.0.gz',
    },
    'windows-amd64': {
      binaryName: 'ais-service-windows-amd64.exe',
      assetName: 'ais-service-windows-amd64-1.1.0.gz',
    },
    'linux-amd64': {
      binaryName: 'ais-service-linux-amd64',
      assetName: 'ais-service-linux-amd64-1.1.0.gz',
    },
    'linux-arm64': {
      binaryName: 'ais-service-linux-arm64',
      assetName: 'ais-service-linux-arm64-1.1.0.gz',
    },
    'darwin-arm64': {
      binaryName: 'ais-service-darwin-arm64',
      assetName: 'ais-service-darwin-arm64-1.1.0.gz',
    },
    'darwin-amd64': {
      binaryName: 'ais-service-darwin-amd64',
      assetName: 'ais-service-darwin-amd64-1.1.0.gz',
    },
  };
  assert.deepEqual(Object.keys(manifest.platforms).sort(), Object.keys(expectedPlatforms).sort());
  for (const [platformId, expected] of Object.entries(expectedPlatforms)) {
    const entry = manifest.platforms[platformId];
    assert.deepEqual(Object.keys(entry).sort(), ['assetName', 'binaryName', 'sha256']);
    assert.equal(entry.binaryName, expected.binaryName);
    assert.equal(entry.assetName, expected.assetName);
    assert.equal(typeof entry.sha256, 'string');
    assert.match(
      entry.sha256,
      /^(?:[0-9a-f]{64})?$/,
      `platform ${platformId} sha256 must be empty or 64 lowercase hex chars`,
    );
  }
});

test('SUPPORTED_PLATFORMS contains all 7 frozen platform specs', () => {
  const ids = Object.keys(SUPPORTED_PLATFORMS).sort();
  assert.deepEqual(ids, [
    'android-arm64',
    'android-x86_64',
    'darwin-amd64',
    'darwin-arm64',
    'linux-amd64',
    'linux-arm64',
    'windows-amd64',
  ]);
  assert.equal(Object.isFrozen(SUPPORTED_PLATFORMS), true);
  for (const id of ids) {
    const spec = SUPPORTED_PLATFORMS[id];
    assert.equal(Object.isFrozen(spec), true);
    assert.equal(spec.platformId, id);
    assert.equal(typeof spec.binaryName, 'string');
    assert.ok(spec.binaryName.length > 0);
    assert.equal(typeof spec.osLabel, 'string');
    assert.ok(spec.osLabel.length > 0);
  }
});

test('detectPlatform identifies desktop, Android, Termux-as-linux, and unsupported platforms', () => {
  const cases = [
    {
      input: { platform: 'win32', arch: 'x64', envVars: {} },
      expected: {
        platformId: 'windows-amd64',
        supported: true,
        isTermux: false,
        binaryName: 'ais-service-windows-amd64.exe',
      },
    },
    {
      input: { platform: 'linux', arch: 'x64', envVars: {} },
      expected: {
        platformId: 'linux-amd64',
        supported: true,
        isTermux: false,
        binaryName: 'ais-service-linux-amd64',
      },
    },
    {
      input: { platform: 'linux', arch: 'arm64', envVars: {} },
      expected: {
        platformId: 'linux-arm64',
        supported: true,
        isTermux: false,
        binaryName: 'ais-service-linux-arm64',
      },
    },
    {
      input: { platform: 'darwin', arch: 'arm64', envVars: {} },
      expected: {
        platformId: 'darwin-arm64',
        supported: true,
        isTermux: false,
        binaryName: 'ais-service-darwin-arm64',
      },
    },
    {
      input: { platform: 'darwin', arch: 'x64', envVars: {} },
      expected: {
        platformId: 'darwin-amd64',
        supported: true,
        isTermux: false,
        binaryName: 'ais-service-darwin-amd64',
      },
    },
    {
      input: { platform: 'android', arch: 'arm64', envVars: {} },
      expected: {
        platformId: 'android-arm64',
        supported: true,
        isTermux: true,
        binaryName: 'ais-service-android-arm64',
      },
    },
    {
      input: { platform: 'android', arch: 'x64', envVars: {} },
      expected: {
        platformId: 'android-x86_64',
        supported: true,
        isTermux: true,
        binaryName: 'ais-service-android-x86_64',
      },
    },
    // Review Focus #1: Termux Node reporting platform === 'linux' with TERMUX_VERSION
    {
      input: { platform: 'linux', arch: 'arm64', envVars: { TERMUX_VERSION: '0.118.1' } },
      expected: {
        platformId: 'android-arm64',
        supported: true,
        isTermux: true,
        binaryName: 'ais-service-android-arm64',
      },
    },
    // Termux detection via PREFIX containing com.termux
    {
      input: {
        platform: 'linux',
        arch: 'x64',
        envVars: { PREFIX: '/data/data/com.termux/files/usr' },
      },
      expected: {
        platformId: 'android-x86_64',
        supported: true,
        isTermux: true,
        binaryName: 'ais-service-android-x86_64',
      },
    },
    // Unsupported desktop & mobile architectures
    {
      input: { platform: 'win32', arch: 'arm64', envVars: {} },
      expected: {
        platformId: null,
        supported: false,
        isTermux: false,
        binaryName: '',
        osLabel: 'win32/arm64',
      },
    },
    {
      input: { platform: 'android', arch: 'arm', envVars: {} },
      expected: {
        platformId: null,
        supported: false,
        isTermux: true,
        binaryName: '',
        osLabel: 'android/arm',
      },
    },
    {
      input: { platform: 'freebsd', arch: 'x64', envVars: {} },
      expected: {
        platformId: null,
        supported: false,
        isTermux: false,
        binaryName: '',
        osLabel: 'freebsd/x64',
      },
    },
  ];

  for (const { input, expected } of cases) {
    const actual = detectPlatform(input);
    for (const [key, value] of Object.entries(expected)) {
      assert.equal(actual[key], value, `mismatch for ${JSON.stringify(input)} field ${key}`);
    }
    assert.equal(typeof actual.osLabel, 'string');
    assert.ok(actual.osLabel.length > 0);
  }

  // Default call with no arguments uses live process info cleanly
  const live = detectPlatform();
  assert.equal(typeof live.supported, 'boolean');
  assert.equal(typeof live.isTermux, 'boolean');
  assert.equal(typeof live.osLabel, 'string');
});

test('resolveDataDir prefers AIS_PLUGIN_DATA_DIR and falls back to <pluginDir>/.data', () => {
  const pluginDir = path.resolve('/tmp/st-plugins/ais-companion');
  assert.equal(resolveDataDir(pluginDir, {}), path.join(pluginDir, '.data'));
  assert.equal(resolveDataDir(pluginDir, { AIS_PLUGIN_DATA_DIR: '   ' }), path.join(pluginDir, '.data'));
  assert.equal(
    resolveDataDir(pluginDir, { AIS_PLUGIN_DATA_DIR: './custom-data-dir' }),
    path.resolve('./custom-data-dir'),
  );
});

test('ensureExecutable validates regular file existence and rejects missing files or directories', async () => {
  const tmpDir = await makeTempDir();
  try {
    const binPath = path.join(tmpDir, 'fake-engine');
    await fs.writeFile(binPath, '#!/bin/sh\necho ok\n', 'utf8');

    await ensureExecutable(binPath, 'win32');
    await ensureExecutable(binPath, 'linux');
    if (process.platform !== 'win32') {
      const mode = (await fs.stat(binPath)).mode & 0o777;
      assert.equal(mode, 0o755);
    }

    await assert.rejects(
      () => ensureExecutable(path.join(tmpDir, 'does-not-exist')),
      /ENOENT|not found|does-not-exist/i,
    );
    await assert.rejects(
      () => ensureExecutable(tmpDir),
      /not a regular file|file/i,
    );
  } finally {
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('EncryptedStore encrypts secrets at rest, never leaks plaintext, and reloads cleanly', async () => {
  assert.equal(MAX_ACCOUNT_BYTES, 262144);
  assert.deepEqual(DEFAULT_SETTINGS, {
    listenPort: 41891,
    queueMaxSize: 4,
    queueTimeoutSec: 60,
    autoStartService: true,
    lazyWakeEnabled: true,
    idleSleepMinutes: 0,
    wakeLockMode: 'auto',
    minimizeToTray: false,
    closeToTray: false,
    autoStartEnabled: false,
    updateChannel: 'stable',
    autoCheckUpdates: false,
    updateCheckIntervalHours: 24,
  });

  const tmpDir = await makeTempDir();
  const dataDir = path.join(tmpDir, 'plugin-data');
  try {
    const store = new EncryptedStore(dataDir);
    await store.init();

    assert.equal(store.getCacheDir(), path.join(dataDir, 'cache'));
    const cacheStat = await fs.stat(store.getCacheDir());
    assert.equal(cacheStat.isDirectory(), true);

    const pairingKey = store.getPairingKey();
    assert.equal(typeof pairingKey, 'string');
    assert.equal(Buffer.from(pairingKey, 'base64url').length, 32);

    const masterKeyRaw = (await fs.readFile(path.join(dataDir, 'master.key'), 'utf8')).trim();
    const masterKeyBytes = /^[0-9a-f]{64}$/i.test(masterKeyRaw)
      ? Buffer.from(masterKeyRaw, 'hex')
      : Buffer.from(masterKeyRaw, 'base64');
    assert.equal(masterKeyBytes.length, 32, 'master.key must decode to 32 bytes');

    if (process.platform !== 'win32') {
      assert.equal((await fs.stat(dataDir)).mode & 0o777, 0o700);
      assert.equal((await fs.stat(store.getCacheDir())).mode & 0o777, 0o700);
      assert.equal((await fs.stat(path.join(dataDir, 'master.key'))).mode & 0o777, 0o600);
      assert.equal((await fs.stat(path.join(dataDir, 'vault.enc.json'))).mode & 0o777, 0o600);
    }

    const cookieSecret = '__Secure-1PSID=ais-canary-alpha-9981';
    const proxyUser = 'proxy_user_secret_771';
    const proxyPass = 'proxy_pass_secret_442';

    const acct = await store.addAccount(
      'Primary Test Account',
      Buffer.from(JSON.stringify({ cookie: cookieSecret }), 'utf8'),
      true,
      { state: 'verified', deviceBound: true },
    );
    assert.match(acct.id, /^acct_[0-9a-f]{12}$/);
    assert.equal(acct.displayName, 'Primary Test Account');
    assert.equal(acct.active, true);
    assert.equal(acct.state, 'verified');
    assert.equal(acct.deviceBound, true);

    const redactedProxy = await store.updateProxyConfig({
      mode: 'http',
      scheme: 'http',
      host: '127.0.0.1',
      port: 7890,
      username: proxyUser,
      password: proxyPass,
    });
    assert.deepEqual(redactedProxy, {
      mode: 'http',
      scheme: 'http',
      host: '127.0.0.1',
      port: 7890,
      has_auth: true,
    });
    assert.equal('username' in redactedProxy, false);
    assert.equal('password' in redactedProxy, false);

    // Zero plaintext on disk across all files
    const vaultRaw = await fs.readFile(path.join(dataDir, 'vault.enc.json'), 'utf8');
    const settingsRaw = await fs.readFile(path.join(dataDir, 'settings.json'), 'utf8');
    for (const secret of [cookieSecret, proxyUser, proxyPass, pairingKey]) {
      assert.equal(vaultRaw.includes(secret), false, `vault.enc.json must not contain plaintext ${secret}`);
      assert.equal(settingsRaw.includes(secret), false, `settings.json must not contain plaintext ${secret}`);
      assert.equal(masterKeyRaw.includes(secret), false, `master.key must not contain plaintext ${secret}`);
    }

    // Verify AES-256-GCM envelope structure and fresh IV on rewrite
    const vaultEnv1 = JSON.parse(vaultRaw);
    assert.equal(vaultEnv1.alg, 'aes-256-gcm');
    assert.equal(Buffer.from(vaultEnv1.iv, 'base64').length, 12);
    assert.equal(Buffer.from(vaultEnv1.tag, 'base64').length, 16);

    const rotatedKey = await store.rotatePairingKey();
    assert.notEqual(rotatedKey, pairingKey);
    assert.equal(Buffer.from(rotatedKey, 'base64url').length, 32);

    const vaultEnv2 = JSON.parse(await fs.readFile(path.join(dataDir, 'vault.enc.json'), 'utf8'));
    assert.notEqual(vaultEnv2.iv, vaultEnv1.iv, 'every vault save must use a fresh random IV');

    // Reload from disk in a fresh instance
    const reloaded = new EncryptedStore(dataDir);
    await reloaded.init();
    assert.equal(reloaded.getPairingKey(), rotatedKey);
    assert.deepEqual(reloaded.getProxyConfig(), {
      mode: 'http',
      scheme: 'http',
      host: '127.0.0.1',
      port: 7890,
      username: proxyUser,
      password: proxyPass,
    });
    assert.deepEqual(reloaded.getRedactedProxyConfig(), {
      mode: 'http',
      scheme: 'http',
      host: '127.0.0.1',
      port: 7890,
      has_auth: true,
    });
    assert.equal(reloaded.listAccounts().length, 1);
    assert.equal(reloaded.getActiveAccount()?.id, acct.id);

    const credCopy1 = reloaded.getAccountCredential(acct.id);
    assert.ok(Buffer.isBuffer(credCopy1));
    assert.equal(credCopy1.toString('utf8'), JSON.stringify({ cookie: cookieSecret }));
    // Mutating returned buffer must not affect store's internal buffer
    credCopy1.fill(0);
    const credCopy2 = reloaded.getAccountCredential(acct.id);
    assert.equal(credCopy2.toString('utf8'), JSON.stringify({ cookie: cookieSecret }));

    // Ensure no temp files left behind
    const entries = await fs.readdir(dataDir);
    assert.equal(entries.some((f) => f.includes('.tmp.')), false);
  } finally {
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('EncryptedStore detects tampered ciphertext, authTag, iv, malformed JSON, wrong key, or missing key without overwriting vault', async () => {
  const cases = ['ciphertext', 'tag', 'iv', 'malformed', 'wrong_key', 'missing_key'];

  for (const mode of cases) {
    const tmpDir = await makeTempDir(`ais-tamper-${mode}-`);
    try {
      const store = new EncryptedStore(tmpDir);
      await store.init();
      await store.addAccount('Safe Account', Buffer.from('secret-bytes-123', 'utf8'));

      const vaultPath = path.join(tmpDir, 'vault.enc.json');
      const keyPath = path.join(tmpDir, 'master.key');
      const originalVault = await fs.readFile(vaultPath, 'utf8');
      let mutatedVault = originalVault;

      if (mode === 'ciphertext' || mode === 'tag' || mode === 'iv') {
        const parsed = JSON.parse(originalVault);
        const buf = Buffer.from(parsed[mode], 'base64');
        buf[0] ^= 0xff;
        parsed[mode] = buf.toString('base64');
        mutatedVault = JSON.stringify(parsed, null, 2);
        await fs.writeFile(vaultPath, mutatedVault, 'utf8');
      } else if (mode === 'malformed') {
        mutatedVault = '{not-valid-json';
        await fs.writeFile(vaultPath, mutatedVault, 'utf8');
      } else if (mode === 'wrong_key') {
        await fs.writeFile(keyPath, crypto.randomBytes(32).toString('base64'), 'utf8');
      } else if (mode === 'missing_key') {
        await fs.unlink(keyPath);
      }

      const reloaded = new EncryptedStore(tmpDir);
      await assert.rejects(
        () => reloaded.init(),
        (err) => err instanceof Error && err.code === 'vault_corrupted',
        `expected vault_corrupted for tamper mode: ${mode}`,
      );

      // Must never silently overwrite corrupted vault
      const afterVault = await fs.readFile(vaultPath, 'utf8');
      assert.equal(afterVault, mutatedVault, `corrupted vault must remain untouched (${mode})`);
    } finally {
      await fs.rm(tmpDir, { recursive: true, force: true });
    }
  }
});

test('EncryptedStore validates settings, proxy credential preservation/reset, and offline session', async () => {
  const tmpDir = await makeTempDir();
  try {
    const store = new EncryptedStore(tmpDir);
    await store.init();

    // Settings clone & validation
    const s0 = store.getSettings();
    s0.listenPort = 9999;
    assert.equal(store.getSettings().listenPort, 41891);

    const updated = await store.updateSettings({
      listenPort: 42000,
      queueMaxSize: 8,
      queueTimeoutSec: 120,
      idleSleepMinutes: 30,
      wakeLockMode: 'always',
      lazyWakeEnabled: false,
      autoStartService: false,
    });
    assert.equal(updated.listenPort, 42000);
    assert.equal(updated.queueMaxSize, 8);
    assert.equal(updated.queueTimeoutSec, 120);
    assert.equal(updated.idleSleepMinutes, 30);
    assert.equal(updated.wakeLockMode, 'always');
    assert.equal(updated.lazyWakeEnabled, false);
    assert.equal(updated.autoStartService, false);

    const invalidPatches = [
      { listenPort: 1023 },
      { listenPort: 65536 },
      { listenPort: 41891.5 },
      { queueMaxSize: -1 },
      { queueMaxSize: 33 },
      { queueTimeoutSec: 0 },
      { queueTimeoutSec: 301 },
      { idleSleepMinutes: -1 },
      { idleSleepMinutes: 1441 },
      { wakeLockMode: 'never' },
    ];
    for (const bad of invalidPatches) {
      await assert.rejects(
        () => store.updateSettings(bad),
        (err) => err instanceof Error && err.code === 'invalid_input',
        `expected invalid_input for ${JSON.stringify(bad)}`,
      );
    }
    assert.equal(store.getSettings().listenPort, 42000, 'failed updates must not mutate settings');

    // Proxy config preservation & reset
    assert.deepEqual(store.getProxyConfig(), {
      mode: 'system',
      scheme: '',
      host: '',
      port: 0,
      username: '',
      password: '',
    });
    assert.deepEqual(store.getRedactedProxyConfig(), {
      mode: 'system',
      scheme: '',
      host: '',
      port: 0,
      has_auth: false,
    });

    await store.updateProxyConfig({
      mode: 'http',
      scheme: 'http',
      host: 'proxy.local',
      port: 8080,
      username: 'alice',
      password: 'secret-password',
    });

    // Preserve existing encrypted credentials when incoming username/password are both empty
    const preserved = await store.updateProxyConfig(
      {
        mode: 'http',
        scheme: 'https',
        host: 'proxy2.local',
        port: 8443,
        username: '',
        password: '',
      },
      true,
    );
    assert.deepEqual(preserved, {
      mode: 'http',
      scheme: 'https',
      host: 'proxy2.local',
      port: 8443,
      has_auth: true,
    });
    assert.equal(store.getProxyConfig().username, 'alice');
    assert.equal(store.getProxyConfig().password, 'secret-password');

    // Overwrite credentials when preserveExistingCredentials is false
    const cleared = await store.updateProxyConfig(
      {
        mode: 'socks5',
        host: '127.0.0.1',
        port: 1080,
        username: '',
        password: '',
      },
      false,
    );
    assert.deepEqual(cleared, {
      mode: 'socks5',
      scheme: 'socks5',
      host: '127.0.0.1',
      port: 1080,
      has_auth: false,
    });
    assert.equal(store.getProxyConfig().username, '');
    assert.equal(store.getProxyConfig().password, '');

    // Invalid proxy configs
    for (const badProxy of [
      { mode: 'ftp', host: '127.0.0.1', port: 21 },
      { mode: 'http', host: '', port: 8080 },
      { mode: 'http', host: 'bad host/path', port: 8080 },
      { mode: 'http', host: '127.0.0.1', port: 0 },
      { mode: 'socks5', host: '127.0.0.1', port: 70000 },
      { mode: 'http', host: '127.0.0.1', port: 8080, username: 'bad\r\nuser' },
    ]) {
      await assert.rejects(
        () => store.updateProxyConfig(badProxy),
        (err) => err instanceof Error && err.code === 'invalid_input',
        `expected invalid_input for proxy ${JSON.stringify(badProxy)}`,
      );
    }

    // Direct mode clears endpoint and credentials cleanly
    const direct = await store.updateProxyConfig({ mode: 'direct' });
    assert.deepEqual(direct, {
      mode: 'direct',
      scheme: '',
      host: '',
      port: 0,
      has_auth: false,
    });

    // Reset proxy config
    await store.updateProxyConfig({
      mode: 'http',
      host: '127.0.0.1',
      port: 8080,
      username: 'bob',
      password: 'pw',
    });
    const reset = await store.resetProxyConfig();
    assert.deepEqual(reset, {
      mode: 'system',
      scheme: '',
      host: '',
      port: 0,
      has_auth: false,
    });
    assert.deepEqual(store.getProxyConfig(), {
      mode: 'system',
      scheme: '',
      host: '',
      port: 0,
      username: '',
      password: '',
    });

    // Offline session
    assert.deepEqual(store.getOfflineSession(), { state: 'none', expires_at_ms: 0 });
    const futureMs = Date.now() + 60_000;
    assert.deepEqual(await store.setOfflineSession(futureMs), {
      state: 'active',
      expires_at_ms: futureMs,
    });
    const reloaded = new EncryptedStore(tmpDir);
    await reloaded.init();
    assert.deepEqual(reloaded.getOfflineSession(), {
      state: 'active',
      expires_at_ms: futureMs,
    });
    const pastMs = Date.now() - 10_000;
    assert.deepEqual(await store.setOfflineSession(pastMs), {
      state: 'expired',
      expires_at_ms: pastMs,
    });
    assert.deepEqual(await store.setOfflineSession(0), {
      state: 'none',
      expires_at_ms: 0,
    });
  } finally {
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('EncryptedStore multi-account CRUD, boundary validation, active promotion, and clearAllAccounts', async () => {
  const tmpDir = await makeTempDir();
  try {
    const store = new EncryptedStore(tmpDir);
    await store.init();

    // Validation boundaries
    await assert.rejects(
      () => store.addAccount('Bad Type', 'not-a-buffer'),
      (err) => err instanceof Error && err.code === 'invalid_input',
    );
    await assert.rejects(
      () => store.addAccount('Empty', Buffer.alloc(0)),
      (err) => err instanceof Error && err.code === 'invalid_input',
    );
    await assert.rejects(
      () => store.addAccount('Too Big', Buffer.alloc(MAX_ACCOUNT_BYTES + 1, 0x41)),
      (err) => err instanceof Error && err.code === 'invalid_input',
    );

    // Exact MAX_ACCOUNT_BYTES succeeds
    const maxBuf = Buffer.alloc(MAX_ACCOUNT_BYTES, 0x42);
    const a1 = await store.addAccount('Account One', maxBuf, true);
    assert.equal(a1.active, true);
    assert.equal(store.getAccountCredential(a1.id)?.length, MAX_ACCOUNT_BYTES);

    // Add second account inactive
    const a2 = await store.addAccount('Account Two', Buffer.from('cred-2', 'utf8'), false);
    assert.equal(a2.active, false);
    assert.equal(store.getActiveAccount()?.id, a1.id);

    // Add third account active -> exclusively active
    const a3 = await store.addAccount('Account Three', Buffer.from('cred-3', 'utf8'), true);
    assert.equal(a3.active, true);
    assert.equal(store.listAccounts().filter((a) => a.active).length, 1);
    assert.equal(store.getActiveAccount()?.id, a3.id);

    // Update credentials for existing & missing account
    const updatedCred = await store.updateAccountCredentials(
      a2.id,
      Buffer.from('cred-2-v2', 'utf8'),
      { state: 'verified', deviceBound: true },
    );
    assert.equal(updatedCred.state, 'verified');
    assert.equal(updatedCred.deviceBound, true);
    assert.equal(store.getAccountCredential(a2.id)?.toString('utf8'), 'cred-2-v2');

    await assert.rejects(
      () => store.updateAccountCredentials('acct_000000000000', Buffer.from('x')),
      (err) => err instanceof Error && err.code === 'not_found',
    );

    // Update runtime metadata
    const now = Date.now();
    const metaUpdated = await store.updateAccountRuntimeMeta(a2.id, {
      state: 'online_ready',
      deviceBound: false,
      lastError: '',
      modelCount: 12,
      lastVerifiedAtMs: now,
      lastUsedAtMs: now + 1,
    });
    assert.equal(metaUpdated?.state, 'online_ready');
    assert.equal(metaUpdated?.deviceBound, false);
    assert.equal(metaUpdated?.modelCount, 12);
    assert.equal(metaUpdated?.lastVerifiedAtMs, now);
    assert.equal(metaUpdated?.lastUsedAtMs, now + 1);
    assert.equal(await store.updateAccountRuntimeMeta('acct_missing00000', { modelCount: 1 }), null);

    // setActiveAccount updates exclusive active flag & lastUsedAtMs
    const switched = await store.setActiveAccount(a2.id);
    assert.equal(switched?.id, a2.id);
    assert.equal(switched?.active, true);
    assert.ok((switched?.lastUsedAtMs ?? 0) > 0);
    assert.equal(store.getActiveAccount()?.id, a2.id);
    assert.equal(store.listAccounts().filter((a) => a.active).length, 1);
    assert.equal(await store.setActiveAccount('acct_missing00000'), null);

    // renameAccount
    const renamed = await store.renameAccount(a2.id, '  Renamed Two  ');
    assert.equal(renamed?.displayName, 'Renamed Two');
    assert.equal(await store.renameAccount('acct_missing00000', 'X'), null);
    await assert.rejects(
      () => store.renameAccount(a2.id, '   '),
      (err) => err instanceof Error && err.code === 'invalid_input',
    );

    // deleteAccount promotes first remaining when active is deleted
    assert.equal(await store.deleteAccount('acct_missing00000'), false);
    assert.equal(await store.deleteAccount(a2.id), true);
    assert.equal(store.getAccountCredential(a2.id), null);
    assert.equal(store.listAccounts().length, 2);
    assert.equal(store.getActiveAccount()?.id, a1.id);

    // Reload verifies deleted account is gone from both index and encrypted vault
    const reloaded = new EncryptedStore(tmpDir);
    await reloaded.init();
    assert.equal(reloaded.listAccounts().length, 2);
    assert.equal(reloaded.getAccountCredential(a2.id), null);
    assert.equal(reloaded.getActiveAccount()?.id, a1.id);

    // clearAllAccounts
    await reloaded.clearAllAccounts();
    assert.deepEqual(reloaded.listAccounts(), []);
    assert.equal(reloaded.getActiveAccount(), null);
    assert.equal(reloaded.getAccountCredential(a1.id), null);
    assert.equal(reloaded.getAccountCredential(a3.id), null);

    // Concurrent writes serialize cleanly without lost updates or orphan temp files
    const [c1, c2, cSettings] = await Promise.all([
      reloaded.addAccount('Concurrent 1', Buffer.from('c1'), false),
      reloaded.addAccount('Concurrent 2', Buffer.from('c2'), false),
      reloaded.updateSettings({ queueMaxSize: 10 }),
    ]);
    assert.equal(cSettings.queueMaxSize, 10);
    assert.equal(reloaded.listAccounts().length, 2);
    assert.equal(reloaded.getAccountCredential(c1.id)?.toString('utf8'), 'c1');
    assert.equal(reloaded.getAccountCredential(c2.id)?.toString('utf8'), 'c2');
    const filesAfter = await fs.readdir(tmpDir);
    assert.equal(filesAfter.some((f) => f.includes('.tmp.')), false);
  } finally {
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('EncryptedStore guards all getters before init() and leaves zero state after failed init()', async () => {
  const tmpDir = await makeTempDir('ais-uninit-');
  try {
    const uninit = new EncryptedStore(tmpDir);
    assert.equal(uninit.getCacheDir(), path.join(path.resolve(tmpDir), 'cache'));

    const assertAllGettersThrow = (instance) => {
      const getters = [
        () => instance.getPairingKey(),
        () => instance.getProxyConfig(),
        () => instance.getRedactedProxyConfig(),
        () => instance.getAccountCredential('acct_000000000000'),
        () => instance.listAccounts(),
        () => instance.getActiveAccount(),
        () => instance.getSettings(),
        () => instance.getOfflineSession(),
      ];
      for (const fn of getters) {
        assert.throws(
          fn,
          (err) => err instanceof Error && err.code === 'store_not_initialized',
        );
      }
    };

    assertAllGettersThrow(uninit);

    // Initialize valid store, then corrupt settings.json and try loading into a fresh instance
    const seeded = new EncryptedStore(tmpDir);
    await seeded.init();
    await seeded.addAccount('Seeded', Buffer.from('secret-cookie-xyz', 'utf8'));
    await fs.writeFile(path.join(tmpDir, 'settings.json'), '{broken-json', 'utf8');

    const failedInit = new EncryptedStore(tmpDir);
    await assert.rejects(
      () => failedInit.init(),
      (err) => err instanceof Error && err.code === 'settings_corrupted',
    );
    assert.equal(failedInit._masterKey, null);
    assertAllGettersThrow(failedInit);
  } finally {
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('EncryptedStore enforces dual-write ordering and rolls back both memory and disk on partial write failure', async () => {
  const tmpDir = await makeTempDir('ais-dualwrite-');
  try {
    const store = new EncryptedStore(tmpDir);
    await store.init();

    // Track write order across vault-first and settings-first operations
    const ops = [];
    const origPersistVault = store._persistVault.bind(store);
    const origPersistSettings = store._persistSettings.bind(store);
    store._persistVault = async () => {
      ops.push('vault');
      return origPersistVault();
    };
    store._persistSettings = async () => {
      ops.push('settings');
      return origPersistSettings();
    };

    const a1 = await store.addAccount('Alpha', Buffer.from('cred-alpha', 'utf8'));
    assert.deepEqual(ops.splice(0), ['vault', 'settings'], 'addAccount must persist vault before settings');

    const a2 = await store.addAccount('Beta', Buffer.from('cred-beta', 'utf8'), false);
    ops.length = 0;

    await store.deleteAccount(a2.id);
    assert.deepEqual(ops.splice(0), ['settings', 'vault'], 'deleteAccount must persist settings before vault');

    await store.addAccount('Gamma', Buffer.from('cred-gamma', 'utf8'), false);
    ops.length = 0;

    await store.clearAllAccounts();
    assert.deepEqual(ops.splice(0), ['settings', 'vault'], 'clearAllAccounts must persist settings before vault');

    await store.updateProxyConfig({
      mode: 'http',
      host: '127.0.0.1',
      port: 8080,
      username: 'u',
      password: 'p',
    });
    ops.length = 0;

    await store.resetProxyConfig();
    assert.deepEqual(ops.splice(0), ['settings', 'vault'], 'resetProxyConfig must persist settings before vault');

    // Seed clean state for rollback tests
    store._persistVault = origPersistVault;
    store._persistSettings = origPersistSettings;
    const kept = await store.addAccount('Kept', Buffer.from('cred-kept', 'utf8'));

    // 1. Vault-first partial failure: addAccount fails on _persistSettings -> rolls back memory & vault.enc.json
    let failOnce = true;
    store._persistSettings = async () => {
      if (failOnce) {
        failOnce = false;
        const err = new Error('simulated settings write failure');
        err.code = 'EIO';
        throw err;
      }
      return origPersistSettings();
    };

    await assert.rejects(
      () => store.addAccount('Should Rollback', Buffer.from('orphan-secret', 'utf8')),
      (err) => err instanceof Error && err.code === 'EIO',
    );
    store._persistSettings = origPersistSettings;

    assert.deepEqual(store.listAccounts().map((a) => a.id), [kept.id]);
    const reloadedAfterAddFail = new EncryptedStore(tmpDir);
    await reloadedAfterAddFail.init();
    assert.deepEqual(reloadedAfterAddFail.listAccounts().map((a) => a.id), [kept.id]);
    assert.equal(Object.keys(reloadedAfterAddFail._vault.accounts).length, 1);
    assert.equal(reloadedAfterAddFail.getAccountCredential(kept.id)?.toString('utf8'), 'cred-kept');

    // 2. Settings-first partial failure: deleteAccount fails on _persistVault -> rolls back memory & settings.json
    failOnce = true;
    store._persistVault = async () => {
      if (failOnce) {
        failOnce = false;
        const err = new Error('simulated vault write failure');
        err.code = 'EIO';
        throw err;
      }
      return origPersistVault();
    };

    await assert.rejects(
      () => store.deleteAccount(kept.id),
      (err) => err instanceof Error && err.code === 'EIO',
    );
    store._persistVault = origPersistVault;

    assert.equal(store.getActiveAccount()?.id, kept.id);
    assert.equal(store.getAccountCredential(kept.id)?.toString('utf8'), 'cred-kept');

    const reloadedAfterDeleteFail = new EncryptedStore(tmpDir);
    await reloadedAfterDeleteFail.init();
    assert.equal(reloadedAfterDeleteFail.getActiveAccount()?.id, kept.id);
    assert.equal(reloadedAfterDeleteFail.getAccountCredential(kept.id)?.toString('utf8'), 'cred-kept');

    // 3. Settings-first partial failure on clearAllAccounts
    failOnce = true;
    store._persistVault = async () => {
      if (failOnce) {
        failOnce = false;
        const err = new Error('simulated vault write failure on clear');
        err.code = 'EIO';
        throw err;
      }
      return origPersistVault();
    };

    await assert.rejects(
      () => store.clearAllAccounts(),
      (err) => err instanceof Error && err.code === 'EIO',
    );
    store._persistVault = origPersistVault;

    const reloadedAfterClearFail = new EncryptedStore(tmpDir);
    await reloadedAfterClearFail.init();
    assert.equal(reloadedAfterClearFail.getActiveAccount()?.id, kept.id);
    assert.equal(reloadedAfterClearFail.getAccountCredential(kept.id)?.toString('utf8'), 'cred-kept');
  } finally {
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});

test('EncryptedStore strictly validates proxy port/host control chars and boolean deviceBound', async () => {
  const tmpDir = await makeTempDir('ais-strict-val-');
  try {
    const store = new EncryptedStore(tmpDir);
    await store.init();

    // Numeric string port is accepted; booleans, null, empty, arrays, non-numeric strings rejected
    const okNumericStr = await store.updateProxyConfig({
      mode: 'http',
      host: '127.0.0.1',
      port: '8080',
    });
    assert.equal(okNumericStr.port, 8080);

    for (const badPort of [true, false, null, undefined, '', '   ', '8080abc', '80.5', [8080], {}]) {
      await assert.rejects(
        () => store.updateProxyConfig({ mode: 'http', host: '127.0.0.1', port: badPort }),
        (err) => err instanceof Error && err.code === 'invalid_input',
        `expected invalid_input for port ${JSON.stringify(badPort)}`,
      );
    }

    for (const badHost of ['127.0.0.1\x00', 'proxy\x1f.local', 'proxy\x7f.local', 'proxy.local\r\n']) {
      await assert.rejects(
        () => store.updateProxyConfig({ mode: 'http', host: badHost, port: 8080 }),
        (err) => err instanceof Error && err.code === 'invalid_input',
        `expected invalid_input for host ${JSON.stringify(badHost)}`,
      );
    }

    const acct = await store.addAccount('Strict Meta', Buffer.from('cred-1', 'utf8'));
    for (const badBound of ['false', 'true', 1, 0, null]) {
      await assert.rejects(
        () => store.updateAccountRuntimeMeta(acct.id, { deviceBound: badBound }),
        (err) => err instanceof Error && err.code === 'invalid_input',
        `expected invalid_input for deviceBound ${JSON.stringify(badBound)}`,
      );
    }
    assert.equal(store.getActiveAccount()?.deviceBound, false);
  } finally {
    await fs.rm(tmpDir, { recursive: true, force: true });
  }
});
