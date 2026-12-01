const fs = require('node:fs');
const path = require('node:path');
const http = require('node:http');
const assert = require('node:assert/strict');
const { chromium } = require('playwright');

const host = process.env.ST_PROBE_URL || 'http://127.0.0.1:18751';
const profile = process.env.ST_PROBE_DATA;
if (!profile) throw new Error('Set ST_PROBE_DATA to an isolated SillyTavern data root');
const extension = path.join(profile, 'default-user', 'extensions', 'ais-local-probe');
fs.mkdirSync(extension, { recursive: true });
fs.writeFileSync(path.join(extension, 'manifest.json'), JSON.stringify({
    display_name: 'AIS local probe', version: '0.0.1', author: 'Local validation',
    loading_order: 100, js: 'index.js', requires: [], optional: [],
}));
fs.writeFileSync(path.join(extension, 'index.js'), `
    import { marker } from './marker.js';
    const ctx = globalThis.SillyTavern.getContext();
    ctx.eventSource.on(ctx.eventTypes.CHAT_COMPLETION_SETTINGS_READY, () => {
        globalThis.aisProbeSettingsEvents = (globalThis.aisProbeSettingsEvents || 0) + 1;
    });
    globalThis.aisProbeLoaded = marker;
`);
fs.writeFileSync(path.join(extension, 'marker.js'), 'export const marker = "esm-loaded";');

const secret = 'fixture-sentinel-no-google-key';
let cancelBeforeEnd;
let resolveCancel;
const cancellation = new Promise(resolve => { resolveCancel = resolve; });
const service = http.createServer(async (req, res) => {
    if (req.headers.authorization !== 'Bearer ' + secret) {
        res.writeHead(401).end();
        return;
    }
    if (req.method === 'GET' && req.url === '/v1/models') {
        res.setHeader('content-type', 'application/json');
        res.end(JSON.stringify({ data: [{ id: 'probe-model', object: 'model' }] }));
        return;
    }
    if (req.method !== 'POST' || req.url !== '/v1/chat/completions') {
        res.writeHead(404).end();
        return;
    }
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const body = JSON.parse(Buffer.concat(chunks));
    const prompt = body.messages.at(-1).content;
    if (prompt === 'quota') {
        res.writeHead(429, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ error: { message: 'fixture quota', type: 'rate_limit_error' } }));
        return;
    }
    const delayed = prompt === 'cancel';
    const latencySample = prompt.startsWith('latency:');
    let finished = false;
    const frame = (content, finish_reason = null) => 'data: ' + JSON.stringify({
        id: 'probe', object: 'chat.completion.chunk', created: 1, model: 'probe-model',
        choices: [{ index: 0, delta: content ? { content } : {}, finish_reason }],
    }) + '\n\n';
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    if (latencySample) {
        res.end(frame('你') + frame('', 'stop') + 'data: [DONE]\n\n');
        return;
    }
    const first = Buffer.from(frame('你'));
    const split = first.indexOf(Buffer.from('你')) + 1;
    res.write(first.subarray(0, split));
    const frameTimer = setTimeout(() => res.write(first.subarray(split)), 10);
    const endTimer = setTimeout(() => {
        finished = true;
        res.end(frame('好') + frame('', 'stop') + 'data: [DONE]\n\n');
    }, delayed ? 5000 : 55);
    res.once('close', () => {
        clearTimeout(frameTimer);
        clearTimeout(endTimer);
        if (delayed) {
            cancelBeforeEnd = !finished;
            resolveCancel();
        }
    });
});

(async () => {
    let browser;
    try {
        await new Promise(resolve => service.listen(0, '127.0.0.1', resolve));
        const endpoint = 'http://127.0.0.1:' + service.address().port + '/v1';
        browser = await chromium.launch({ executablePath: process.env.PROBE_CHROMIUM || '/usr/bin/chromium' });
        const page = await browser.newPage();
        await page.route('**/*', route => new URL(route.request().url()).origin === host
            ? route.continue()
            : route.abort());
        await page.goto(host);
        await page.waitForFunction(() => window.aisProbeLoaded === 'esm-loaded', { timeout: 30000 });
        const output = await page.evaluate(async ({ endpoint, secret }) => {
            const ctx = window.SillyTavern.getContext();
            const { oai_settings, sendOpenAIRequest } = await import('/scripts/openai.js');
            const post = (url, data) => fetch(url, { method: 'POST', headers: ctx.getRequestHeaders(), body: JSON.stringify(data) });
            const write = await post('/api/secrets/write', { key: 'api_key_custom', value: secret, label: 'fixture' });
            if (!write.ok) throw Error('secret setup ' + write.status);
            const secretBody = await write.json();
            Object.assign(oai_settings, {
                chat_completion_source: 'custom', custom_url: endpoint, custom_model: 'probe-model',
                stream_openai: true, custom_include_body: '', custom_exclude_body: '', custom_include_headers: '',
            });
            const check = await post('/api/backends/chat-completions/status', {
                chat_completion_source: 'custom', custom_url: endpoint, secret_id: secretBody.id,
            });
            const modelData = await check.json();
            const run = (content, signal) => sendOpenAIRequest('normal', [{ role: 'user', content }], signal);
            const stream = await run('text');
            const text = [];
            for await (const item of stream()) text.push(item.text);
            const controller = new AbortController();
            const stopped = await run('cancel', controller.signal);
            const iterator = stopped();
            const first = (await iterator.next()).value.text;
            controller.abort();
            let abortName;
            try { await iterator.next(); } catch (error) { abortName = error.name; }
            let error;
            try { await run('quota'); } catch (e) { error = e.message; }
            return { model: modelData.data?.[0]?.id, text, first, abortName, error, settingsEvents: window.aisProbeSettingsEvents };
        }, { endpoint, secret });
        const timer = AbortSignal.timeout(2400);
        await Promise.race([cancellation, new Promise((_, reject) => timer.addEventListener('abort', () => reject(Error('upstream did not close promptly'))))]);
        assert.deepEqual(output, {
            model: 'probe-model', text: ['你', '你好', '你好'], first: '你',
            abortName: 'AbortError', error: 'Got response status 429', settingsEvents: 3,
        });
        assert.equal(cancelBeforeEnd, true);
        const storedOutsideVault = fs.readFileSync(path.join(profile, 'default-user', 'secrets.json'), 'utf8').includes(secret);
        assert.equal(storedOutsideVault, true);
        console.log(JSON.stringify({ ...output, cancelBeforeEnd, fixtureSecretStoredInPlainJSON: storedOutsideVault }));
        if (process.env.ST_PROBE_BENCH === '1') {
            const measurements = await page.evaluate(async () => {
                const { sendOpenAIRequest } = await import('/scripts/openai.js');
                const percent = (samples, q) => samples[Math.ceil(samples.length * q) - 1];
                const rows = [];
                for (const promptBytes of [1024, 128 * 1024, 1024 * 1024]) {
                    const text = 'latency:' + 'a'.repeat(promptBytes - 'latency:'.length);
                    const messages = [{ role: 'user', content: text }];
                    const samples = [];
                    for (let i = 0; i < 23; i++) {
                        const begin = performance.now();
                        const stream = await sendOpenAIRequest('normal', messages, new AbortController().signal);
                        const iterator = stream();
                        const first = await iterator.next();
                        if (first.value?.text !== '你') throw Error('unexpected benchmark first fragment');
                        const elapsed = performance.now() - begin;
                        for await (const _ of iterator) { /* drain trailing events between trials */ }
                        if (i >= 3) samples.push(elapsed);
                    }
                    samples.sort((a, b) => a - b);
                    rows.push({ promptBytes, n: samples.length, p50Ms: percent(samples, 0.5), p95Ms: percent(samples, 0.95) });
                }
                return rows;
            });
            console.log(JSON.stringify({ stMockFrontendToFirstYield: measurements }));
        }
    } finally {
        await browser?.close();
        service.closeAllConnections();
        service.close();
    }
})().catch(error => { console.error(error); process.exitCode = 1; });
