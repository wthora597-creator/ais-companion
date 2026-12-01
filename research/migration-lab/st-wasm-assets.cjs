const { chromium } = require('playwright');
const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');
(async () => {
    const profile = process.env.AIS_ST_PROFILE;
    if (!profile) throw Error('AIS_ST_PROFILE must be an isolated test profile');
    const host = process.env.AIS_ST_FIXTURE_URL || 'http://127.0.0.1:18827';
    const root = path.join(profile, 'default-user', 'extensions', 'ais-wasm-fixture');
    fs.mkdirSync(root, { recursive: true });
    fs.writeFileSync(path.join(root, 'probe.wasm'), Buffer.from([0,97,115,109,1,0,0,0]));
    const browser = await chromium.launch({ executablePath: process.env.PROBE_CHROMIUM || '/usr/bin/chromium' });
    try {
        const page = await browser.newPage();
        await page.route('**/*', route => new URL(route.request().url()).origin === host ? route.continue() : route.abort());
        await page.goto(host + '/csrf-token');
        const test = await page.evaluate(async () => {
            const response = await fetch('/scripts/extensions/third-party/ais-wasm-fixture/probe.wasm');
            const contentType = response.headers.get('content-type');
            const instance = await WebAssembly.instantiateStreaming(response);
            return { contentType, instantiated: instance.instance instanceof WebAssembly.Instance };
        });
        assert.equal(test.instantiated, true);
        console.log(JSON.stringify(test));
    } finally {
        await browser.close();
    }
})().catch(error => { console.error(error); process.exitCode = 1; });
