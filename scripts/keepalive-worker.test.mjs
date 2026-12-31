import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';

const key = 'ais_companion_keepalive_state_v1';
const canary = 'ais-canary-not-real';
const cookie = { name: 'SID', value: canary, domain: '.google.com' };
function worker(browser, { fail = false, unmatched = false } = {}) {
  const code = readFileSync(new URL('../extensions/' + browser + '/background.js', import.meta.url), 'utf8');
  const saved = { [key]: {
    instanceId: 'br_0123456789abcdef', endpoint: 'http://127.0.0.1:42100',
    lastPassiveFingerprint: canary, unmatchedCoreAnchor: canary, lastSyncSummary: canary,
    intervalMinutes: 42, enabled: true,
  } };
  const writes = [], posts = [];
  const event = { addListener() {} };
  const ext = {
    runtime: { getURL: () => browser === 'firefox' ? 'moz-extension://test/' : 'chrome-extension://test/', onMessage: event },
    storage: { local: {
      get: async () => structuredClone(saved),
      set: async data => {
        if (fail) throw new Error('disk unavailable');
        writes.push(JSON.stringify(data));
        Object.assign(saved, structuredClone(data));
      },
    } },
    alarms: { get: async () => null, create() {}, onAlarm: event },
    cookies: { onChanged: event, getAllCookieStores: async () => [],
      getAll: async () => [cookie, { ...cookie, name: 'other', domain: 'mail.google.com' }] },
  };
  const context = {
    browser: ext, URL, URLSearchParams, AbortController, crypto: globalThis.crypto,
    setTimeout: () => 1, clearTimeout() {},
    fetch: async (url, options) => {
      if (url.startsWith('https://')) return { ok: false };
      if (options.method !== 'POST') return new Promise(() => {});
      posts.push({ url, options });
      return { ok: true, json: async () => ({ ok: true, skipped_unmatched: unmatched, message: canary }) };
    },
  };
  const api = runInNewContext(code + '\n;({ensureHydrated, executeCookieSync, executeImportAllStores})', context);
  return { api, saved, writes, posts };
}

for (const browser of ['chrome-edge', 'firefox']) {
  for (const unmatched of [true, false]) {
    test(browser + ' removes legacy secrets before sync and deduplicates in memory, unmatched=' + unmatched, async () => {
      const { api, saved, writes, posts } = worker(browser, { unmatched });
      await api.ensureHydrated();
      assert.ok(writes.length);
      assert.equal(JSON.stringify(saved).includes(canary), false);
      assert.equal(saved[key].intervalMinutes, 42);
      assert.equal(saved[key].instanceId, 'br_0123456789abcdef');
      await api.executeCookieSync({ passive: true });
      await api.executeCookieSync({ passive: true });
      assert.equal(posts.length, 1);
      assert.equal(posts[0].url, 'http://127.0.0.1:42100/companion/extension/sync');
      assert.equal(posts[0].options.redirect, 'error');
      assert.deepEqual(JSON.parse(posts[0].options.body).cookies.map(c => c.name), ['SID']);
      await api.executeImportAllStores();
      assert.equal(posts.length, 2);
      assert.equal(writes.some(s => s.includes(canary)), false);
      assert.equal('lastPassiveFingerprint' in saved[key], false);
      assert.equal('unmatchedCoreAnchor' in saved[key], false);
    });
  }
  test(browser + ' cannot continue if migration fails', async () => {
    const { api, posts } = worker(browser, { fail: true });
    await assert.rejects(api.executeCookieSync(), /存储/);
    assert.equal(posts.length, 0);
  });
}
