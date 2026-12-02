const assert = require('node:assert/strict');
const { randomBytes } = require('node:crypto');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const path = require('node:path');
const { chromium } = require('playwright');
const managed = process.env.AIS_PROBE_ACCOUNT === '1';
const model = managed ? 'ais-account-mock' : 'ais-offline';

async function startWorker(key, endpoint) {
    const service = process.env.AIS_PROBE_SERVICE || path.join(__dirname,'../dist/windows-0.2.0/ais-service.exe');
    const worker = spawn(service, { stdio:['pipe','pipe','inherit'] });
    const exited = once(worker,'exit');
    worker.stdin.write(JSON.stringify({ pairingKey:key, listen:new URL(endpoint).host }) + '\n');
    const [ready] = await once(worker.stdout, 'data');
    assert.equal(ready.toString().trim(),'ready '+endpoint);
    if (managed) {
        const sample = JSON.stringify({
            cookies: [{ name: 'ais_mock_session', value: 'valid', domain: 'ais-companion.invalid', path: '/', expires: -1 }],
            origins: [],
        });
        let buf = '';
        const waited = new Promise((resolve, reject) => {
            const onData = chunk => {
                buf += chunk.toString();
                if (buf.split(/\r?\n/).some(line => line.trim() === 'account_result mock_ready')) {
                    worker.stdout.off('data', onData);
                    resolve();
                }
            };
            worker.stdout.on('data', onData);
            worker.once('exit', code => reject(new Error('worker exited early: ' + code)));
        });
        worker.stdin.write('account_load ' + Buffer.from(sample).toString('base64') + '\n');
        await waited;
    }
    return async () => { worker.stdin.end(); await exited; };
}

async function test() {
    const key = randomBytes(32).toString('base64url');
    const endpoint = 'http://127.0.0.1:41893/v1';
    let stopWorker = await startWorker(key, endpoint);
    let browser;
    try {
        browser = await chromium.connectOverCDP('http://127.0.0.1:19235');
        const page = browser.contexts()[0].pages()[0];
        await page.waitForFunction(() => globalThis.SillyTavern?.getContext);
        const result = await page.evaluate(async ({key,endpoint,model,managed}) => {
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
            if (!Array.isArray(auth.data) || !auth.data.some(item => item.id === model)) {
                return { stage:'native-consent-or-model-list' };
            }
            const run = (prompt, signal) => post('backends/chat-completions/generate', {
                ...custom, model, stream:true, temperature:0.7, max_tokens:120,
                messages:typeof prompt === 'string' ? [{ role:'user', content:prompt }] : prompt,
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
            const normal = await read(await run('离线验证🌏 café 日本語 العربية'));
            const stop = new AbortController();
            const response = await run('[ais-test:hold]',stop.signal);
            const reader = response.body.getReader();
            const first = new TextDecoder().decode((await reader.read()).value);
            stop.abort();
            let cancelled = false;
            try { cancelled = (await reader.read()).done; }
            catch (error) { cancelled = error.name === 'AbortError'; }
            const recovered = await read(await run('恢复验证'));
            const history = [
                { role:'user', content:'第一轮🙂' },
                { role:'assistant', content:normal.text },
                { role:'user', content:'第二轮' },
            ];
            const continued = await read(await run(history));
            const long = await read(await run([...history.slice(0, -1), { role:'user', content:'x'.repeat(1024 * 1024) }]));
            const quota = await read(await run('[ais-test:quota]'));
            const authError = managed ? await (await run('[ais-test:auth-expired]')).text() : '';
            // Keep the synthetic secret ID in test memory only until the restart check completes.
            return { model,normal,firstText:first.includes('本地'),cancelled,recovered,continued,
                longContextBytes:1024 * 1024,long,quota,authenticationFailure:/403|模拟认证已失效/.test(authError),secretId:id };
        }, {key,endpoint,model,managed});
        assert.equal(result.model,model,result.stage);
        assert.equal(result.normal.text,'本地响应🙂');
        assert(result.normal.done);
        assert.equal(result.firstText,true);
        assert.equal(result.cancelled,true);
        assert.equal(result.recovered.text,'本地响应🙂');
        assert.equal(result.continued.text,'本地响应🙂');
        assert.equal(result.long.text,'本地响应🙂');
        assert.match(result.quota.text,/429/);
        if (managed) assert(result.authenticationFailure, 'TT did not return an explicit authentication failure');
        const { secretId, ...evidence } = result;
        const reconnect = () => page.evaluate(async ({ endpoint, secretId, model }) => {
            const prefix = '/api/backends/chat-completions/status';
            const reply = await fetch(prefix, { method:'POST', headers:globalThis.SillyTavern.getContext().getRequestHeaders(),
                body:JSON.stringify({ chat_completion_source:'custom', custom_url:endpoint, secret_id:secretId }) });
            const status = await reply.json();
            return { http:reply.status, found:Array.isArray(status.data) && status.data.some(item => item.id === model) };
        }, { endpoint, secretId, model });
        await stopWorker();
        stopWorker = null;
        const unavailable = await reconnect();
        assert(!unavailable.found);
        stopWorker = await startWorker(key, endpoint);
        const reconnected = await reconnect();
        assert(reconnected.found);
        const diagnost = await fetch(new URL(endpoint).origin + '/v1/diagnostics', { headers:{ Authorization:`Bearer ${key}` } });
        const report = diagnost.ok ? await diagnost.json() : {};
        console.log(JSON.stringify({ environment:'Windows WebView2',host:'TT 2.5.1 portable', ...evidence, unavailable,reconnected,
            companionVersion:report.version,coreVersion:report.core_version,engine:report.engine }));
    } finally {
        await browser?.close();
        await stopWorker?.();
    }
}
test().catch(error => { console.error(error.message); process.exitCode = 1; });
