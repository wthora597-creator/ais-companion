const { chromium } = require('playwright');
const path = require('node:path');
const fs = require('node:fs');
(async () => {
    const browser = await chromium.launch({ executablePath: process.env.PROBE_CHROMIUM || '/usr/bin/chromium' });
    try {
        const page = await browser.newPage();
        await page.route('http://127.0.0.1:18829/', route => route.fulfill({ contentType: 'text/html', body: '<title>Local fixture</title>' }));
        await page.route('**/*', route => new URL(route.request().url()).origin === 'http://127.0.0.1:18829' ? route.fallback() : route.abort());
        await page.goto('http://127.0.0.1:18829/');
        const moduleCode = fs.readFileSync(path.join(__dirname, 'contract.mjs'), 'utf8').replace('export async function', 'async function');
        const result = await page.evaluate(async source => {
            globalThis.hostStep = value => value + 1;
            globalThis.hostClock = () => performance.now();
            return new Function(source + '\nreturn runContract();')();
        }, moduleCode);
        console.log(JSON.stringify({ engine: 'chromium-page', version: browser.version(), ...result }));
    } finally {
        await browser.close();
    }
})().catch(error => { console.error(error); process.exitCode = 1; });
