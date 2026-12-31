// Run with Playwright and its bundled Chromium. No existing profile or actual login.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const ext = path.resolve(process.argv[2] || 'extensions/chrome-edge');
const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'ais-130-browser-'));
async function run(seed) {
  const ctx = await chromium.launchPersistentContext(profile, {
    channel: 'chromium', headless: true, offline: true,
    args: ['--disable-extensions-except=' + ext, '--load-extension=' + ext, '--disable-background-networking'],
  });
  try {
    const worker = ctx.serviceWorkers()[0] || await ctx.waitForEvent('serviceworker', { timeout: 12000 });
    assert.equal(worker.url(), 'chrome-extension://fcfaijebhjnofkikoamkedmabfmmfgam/background.js');
    const result = await worker.evaluate(async seed => {
      await ensureHydrated();
      const key = 'ais_companion_keepalive_state_v1';
      if (seed) await chrome.storage.local.set({ [key]: {
        endpoint: 'http://127.0.0.1:42885', instanceId: 'br_0011223344556677',
        intervalMinutes: 49, lastPassiveFingerprint: 'ais-canary-legacy',
        unmatchedCoreAnchor: 'ais-canary-legacy', lastSyncSummary: 'ais-canary-legacy',
      } });
      return (await chrome.storage.local.get(key))[key];
    }, seed);
    assert.equal(JSON.stringify(result).includes('ais-canary-legacy'), seed);
    assert.equal(result.instanceId, 'br_0011223344556677');
    assert.equal(result.intervalMinutes, 49);
    if (!seed) {
      assert.equal('lastPassiveFingerprint' in result, false);
      assert.equal('unmatchedCoreAnchor' in result, false);
    }
  } finally { await ctx.close(); }
}
(async () => {
  try { await run(true); await run(false); console.log('PASS Chromium restart: synthetic legacy storage removed, configuration retained'); }
  finally { fs.rmSync(profile, { recursive: true, force: true }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
