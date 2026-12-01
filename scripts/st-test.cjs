const assert = require('node:assert/strict');
const { randomBytes } = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { chromium } = require('playwright');

const root = path.resolve(__dirname, '..');
const host = 'http://127.0.0.1:18751';
const companion = 'http://127.0.0.1:41891';

async function test() {
    const profile = process.env.ST_PROBE_DATA;
    assert(profile, 'Set ST_PROBE_DATA to an isolated test profile');
    const key = randomBytes(32).toString('base64url');
    const worker = spawn(path.join(root, 'dist/windows/ais-service.exe'), { stdio: ['pipe', 'pipe', 'inherit'] });
    const exited = once(worker, 'exit');
    worker.stdin.write(JSON.stringify({ pairingKey: key }) + '\n');
    let browser;
    try {
        const [ready] = await once(worker.stdout, 'data');
        assert.equal(ready.toString().trim(), 'ready ' + companion + '/v1');
        fs.cpSync(path.join(root, 'extension'), path.join(profile, 'default-user/extensions/ais-companion'), { recursive: true });
        browser = await chromium.launch({ executablePath: process.env.PROBE_CHROMIUM });
        const page = await browser.newPage();
        await page.route('**/*', route => [host,companion].includes(new URL(route.request().url()).origin)
            ? route.continue() : route.abort());
        await page.goto(host);
        const panel = page.locator('#ais-companion-settings');
        await panel.waitFor({ state: 'attached', timeout: 30000 });
        await panel.evaluate(element => { element.open = true; element.querySelector('button').click(); });
        await panel.getByText('离线伴侣已运行', { exact:true }).waitFor({ state:'attached' });
        const result = await page.evaluate(async ({ key, companion }) => {
            const ctx = globalThis.SillyTavern.getContext();
            const { oai_settings, sendOpenAIRequest } = await import('/scripts/openai.js');
            const endpoint = companion + '/v1';
            const post = (url, body) => fetch(url, { method:'POST', headers:ctx.getRequestHeaders(), body:JSON.stringify(body) });
            const credential = await post('/api/secrets/write', { key:'api_key_custom', value:key, label:'AIS fixture' });
            if (!credential.ok) throw new Error('Fixture secret setup failed: ' + credential.status);
            const { id } = await credential.json();
            const settings = {
                chat_completion_source:'custom', custom_url:endpoint, custom_model:'ais-offline', stream_openai:true,
                custom_include_body:'', custom_exclude_body:'', custom_include_headers:'',
            };
            Object.assign(oai_settings, settings);
            const models = await post('/api/backends/chat-completions/status', { ...settings, secret_id:id });
            const model = (await models.json()).data?.[0]?.id;
            const run = (content, signal) => sendOpenAIRequest('normal', [{ role:'user',content }], signal);
            const stream = await run('离线验证');
            const chunks = [];
            for await (const value of stream()) chunks.push(value.text);
            const stop = new AbortController();
            const iterator = (await run('[ais-test:hold]',stop.signal))();
            const first = (await iterator.next()).value.text;
            stop.abort();
            let aborted;
            try { await iterator.next(); } catch (error) { aborted = error.name; }
            const recovered = [];
            for await (const value of (await run('恢复验证'))()) recovered.push(value.text);
            let quota;
            try { await run('[ais-test:quota]'); } catch (error) { quota = error.message; }
            return { model, chunks, first, aborted, recovered, quota };
        }, { key, companion });
        assert.equal(result.model,'ais-offline');
        assert.equal(result.chunks.at(-1),'本地响应🙂');
        assert.equal(result.first,'本地');
        assert.equal(result.aborted,'AbortError');
        assert.equal(result.recovered.at(-1),'本地响应🙂');
        assert.match(result.quota, /429/);
        const fixtureSecretStoredInPlainJSON = fs.readFileSync(path.join(profile,'default-user/secrets.json'),'utf8').includes(key);
        console.log(JSON.stringify({ extension: 'verified in actual ST', ...result, fixtureSecretStoredInPlainJSON }));
    } finally {
        await browser?.close();
        worker.stdin.end();
        await exited;
    }
}
test().catch(error => { console.error(error.message); process.exitCode = 1; });
