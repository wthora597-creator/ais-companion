const assert = require('node:assert/strict');
const { randomBytes } = require('node:crypto');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const path = require('node:path');
const { chromium } = require('playwright');

async function test() {
    const key = randomBytes(32).toString('base64url');
    const endpoint = 'http://127.0.0.1:41893/v1';
    const worker = spawn(path.join(__dirname,'../dist/windows/ais-service.exe'), { stdio:['pipe','pipe','inherit'] });
    const exited = once(worker,'exit');
    worker.stdin.write(JSON.stringify({ pairingKey:key, listen:'127.0.0.1:41893' }) + '\n');
    let browser;
    try {
        const [ready] = await once(worker.stdout, 'data');
        assert.equal(ready.toString().trim(),'ready '+endpoint);
        browser = await chromium.connectOverCDP('http://127.0.0.1:19235');
        const page = browser.contexts()[0].pages()[0];
        await page.waitForFunction(() => globalThis.SillyTavern?.getContext);
        const result = await page.evaluate(async ({key,endpoint}) => {
            const ctx = globalThis.SillyTavern.getContext();
            const post = (name, data, signal) => fetch('/api/' + name, {
                method:'POST', headers: ctx.getRequestHeaders(), body:JSON.stringify(data), signal,
            });
            const save = await post('secrets/write', { key:'api_key_custom', value:key, label:'AIS fixture' });
            if (!save.ok) throw new Error('TT fixture secret rejected: ' + save.status);
            const { id } = await save.json();
            const custom = { chat_completion_source:'custom', custom_url:endpoint, secret_id:id };
            const status = async () => (await post('backends/chat-completions/status', custom)).json();
            const auth = await status();  // The native consent dialog remains in the normal path.
            if (!auth.data?.some(model => model.id === 'ais-offline')) {
                return { stage:'native-consent-or-model-list', status:auth };
            }
            const run = (prompt, signal) => post('backends/chat-completions/generate', {
                ...custom, model:'ais-offline', stream:true, temperature:0.7, max_tokens:120,
                messages:[{ role:'user', content:prompt }],
            }, signal);
            const read = async (response) => {
                const raw = await response.text();
                const packets = raw.split('\n').filter(line => line.startsWith('data: ') && !line.includes('[DONE]'));
                const text = packets.map(line => {
                    try { return JSON.parse(line.slice(6)).choices?.[0]?.delta?.content || ''; }
                    catch { return ''; }
                }).join('');
                return { status:response.status, done:raw.includes('[DONE]'), text };
            };
            const normal = await read(await run('离线验证'));
            const stop = new AbortController();
            const response = await run('[ais-test:hold]',stop.signal);
            const reader = response.body.getReader();
            const first = new TextDecoder().decode((await reader.read()).value);
            stop.abort();
            let cancelled = false;
            try { cancelled = (await reader.read()).done; }
            catch (error) { cancelled = error.name === 'AbortError'; }
            const recovered = await read(await run('恢复验证'));
            const quota = await read(await run('[ais-test:quota]'));
            return { model:'ais-offline',normal,firstText:first.includes('本地'),cancelled,recovered,quota };
        }, {key,endpoint});
        console.log(JSON.stringify(result));
        assert.equal(result.model,'ais-offline');
        assert.equal(result.normal.text,'本地响应🙂');
        assert.equal(result.firstText,true);
        assert.equal(result.cancelled,true);
        assert.equal(result.recovered.text,'本地响应🙂');
    } finally {
        await browser?.close();
        worker.stdin.end();
        await exited;
    }
}
test().catch(error => { console.error(error.message); process.exitCode = 1; });
