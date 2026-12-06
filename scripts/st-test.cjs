const assert = require('node:assert/strict');
const { randomBytes } = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { chromium, devices } = require('playwright');

const root = path.resolve(__dirname, '..');
const host = 'http://127.0.0.1:18751';
const companion = 'http://127.0.0.1:41891';
const managed = process.env.AIS_PROBE_ACCOUNT === '1';
const model = managed ? 'ais-account-mock' : 'ais-offline';

async function startWorker(key) {
    const worker = spawn(process.env.AIS_PROBE_SERVICE || path.join(root, 'dist/windows-0.5.5/ais-service.exe'),
        { stdio: ['pipe', 'pipe', 'inherit'] });
    const exited = once(worker, 'exit');
    worker.stdin.write(JSON.stringify({ pairingKey: key }) + '\n');
    const [ready] = await once(worker.stdout, 'data');
    assert.equal(ready.toString().trim(), 'ready ' + companion + '/v1');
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
    const profile = process.env.ST_PROBE_DATA;
    assert(profile, 'Set ST_PROBE_DATA to a new isolated test profile');
    const mobile = process.env.ST_PROBE_MOBILE === '1';
    const key = randomBytes(32).toString('base64url');
    let stopWorker = await startWorker(key);
    let browser;
    try {
        fs.cpSync(path.join(root, 'extension'), path.join(profile, 'default-user/extensions/ais-companion'), { recursive: true });
        browser = await chromium.launch({ executablePath: process.env.PROBE_CHROMIUM });
        const page = await browser.newPage(mobile ? devices['Pixel 7'] : {});
        await page.route('**/*', route => [host,companion].includes(new URL(route.request().url()).origin)
            ? route.continue() : route.abort());
        await page.goto(host);
        const panel = page.locator('#ais-companion-settings');
        await panel.waitFor({ state: 'attached', timeout: 30000 });
        const act = locator => mobile ? locator.tap() : locator.click();
        const extensionDrawer = page.locator('#extensions-settings-button .drawer-toggle');
        const apiDrawer = page.locator('#sys-settings-button .drawer-toggle');
        const welcome = page.locator('dialog[open]').filter({ hasText:/Welcome to SillyTavern|欢迎来到 SillyTavern/ });
        const onboarding = await welcome.waitFor({ timeout:2500 }).then(() => true, error => {
            if (error.name !== 'TimeoutError') throw error;
            return false;
        });
        if (onboarding) {
            await welcome.locator('.popup-input').fill('AIS fixture');
            await act(welcome.locator('.popup-button-ok'));
        }
        await act(extensionDrawer);
        await act(panel.locator('summary'));
        const detect = panel.getByRole('button', { name:'检测服务' });
        const configure = panel.getByRole('button', { name:'配置本地连接' });
        const state = panel.getByRole('status');
        await act(detect);
        await state.filter({ hasText:/伴侣已运行|伴侣已在线就绪/ }).waitFor();

        // Set an unrelated URL through ST's own input handler and ensure the extension preserves it.
        const url = page.locator('#custom_api_url_text');
        const originalURL = await url.inputValue();
        const setURL = value => url.evaluate((element, next) => {
            element.value = next;
            element.dispatchEvent(new Event('input', { bubbles: true }));
        }, value);
        await setURL('http://unused.example.invalid/v1');
        await act(configure);
        await state.filter({ hasText:/已有其他端点/ }).waitFor();
        assert.equal(await url.inputValue(), 'http://unused.example.invalid/v1');
        await setURL(originalURL === companion + '/v1' ? originalURL : '');

        await act(configure);
        await state.filter({ hasText:/已填写本地连接/ }).waitFor();
        assert.equal(await url.inputValue(), companion + '/v1');
        assert.equal(await page.locator('#main_api').inputValue(), 'openai');
        assert.equal(await page.locator('#chat_completion_source').inputValue(), 'custom');
        assert.equal(await page.locator('#custom_model_id').inputValue(), 'ais-offline');
        assert(await page.locator('#stream_toggle').isChecked());
        await act(apiDrawer);
        await page.locator('#api_key_custom').fill(key);
        await act(page.locator('#api_button_openai'));
        await page.locator(`#model_custom_select option[value="${model}"]`).waitFor({ state:'attached' });
        if (managed) await page.locator('#model_custom_select').selectOption(model);
        const result = await page.evaluate(async () => {
            const { sendOpenAIRequest } = await import('/scripts/openai.js');
            const run = (prompt, signal) => sendOpenAIRequest('normal', typeof prompt === 'string'
                ? [{ role:'user', content:prompt }] : prompt, signal);
            async function text(messages) {
                const chunks = [];
                for await (const value of (await run(messages))()) chunks.push(value.text);
                return chunks;
            }
            const chunks = await text('离线验证🌏 café 日本語 العربية');
            const stop = new AbortController();
            const iterator = (await run('[ais-test:hold]',stop.signal))();
            const first = (await iterator.next()).value.text;
            stop.abort();
            let aborted;
            try { await iterator.next(); } catch (error) { aborted = error.name; }
            const recovered = await text('恢复验证');
            const history = [
                { role:'system', content:'fixture' },
                { role:'user', content:'第一轮🙂' },
                { role:'assistant', content:chunks.at(-1) },
                { role:'user', content:'第二轮' },
            ];
            const continued = await text(history);
            const long = await text([...history.slice(0, -1), { role:'user', content:'x'.repeat(1024 * 1024) }]);
            let quota;
            try { await run('[ais-test:quota]'); } catch (error) { quota = error.message; }
            return { chunks, first, aborted, recovered, continued:continued.at(-1),
                longContextBytes:1024 * 1024, longContextResult:long.at(-1), quota };
        });
        assert.equal(result.chunks.at(-1),'本地响应🙂');
        assert.equal(result.first,'本地');
        assert.equal(result.aborted,'AbortError');
        assert.equal(result.recovered.at(-1),'本地响应🙂');
        assert.equal(result.continued,'本地响应🙂');
        assert.equal(result.longContextResult,'本地响应🙂');
        assert.match(result.quota, /429/);

        await stopWorker();
        stopWorker = null;
        if (!await panel.isVisible()) await act(extensionDrawer);
        await act(detect);
        await state.filter({ hasText:/不可达/ }).waitFor();
        stopWorker = await startWorker(key);
        await act(detect);
        await state.filter({ hasText:/伴侣已运行|伴侣已在线就绪/ }).waitFor();
        const reconnected = await page.evaluate(async () => {
            const { sendOpenAIRequest } = await import('/scripts/openai.js');
            const stream = await sendOpenAIRequest('normal', [{ role:'user',content:'重启复连' }]);
            let text;
            for await (const value of stream()) text = value.text;
            return text;
        });
        assert.equal(reconnected, '本地响应🙂');
        let authenticationFailure = false;
        if (managed) {
            authenticationFailure = await page.evaluate(async () => {
                const { sendOpenAIRequest } = await import('/scripts/openai.js');
                try {
                    await sendOpenAIRequest('normal', [{ role: 'user', content: '[ais-test:auth-expired]' }]);
                    return false;
                } catch (error) {
                    return /403|模拟认证已失效/.test(error.message);
                }
            });
            assert(authenticationFailure, 'ST did not return an explicit authentication failure');
        }
        const extVersion = JSON.parse(fs.readFileSync(path.join(root, 'extension/manifest.json'), 'utf8')).version;
        const stToolParse = await page.evaluate(async () => {
            const { ToolManager } = await import('/scripts/tool-calling.js');
            const origSupported = ToolManager.isToolCallingSupported;
            ToolManager.isToolCallingSupported = () => true;
            try {
                const acc = [];
                const frames = [
                    { choices: [{ index: 0, delta: { role: 'assistant', tool_calls: [{ index: 0, id: 'call_st_0', type: 'function', function: { name: 'render_tavern_scene', arguments: '' }, extra_content: { google: { thought_signature: 'sig_st_0' } } }] }, finish_reason: null }] },
                    { choices: [{ index: 0, delta: { tool_calls: [{ index: 0, function: { arguments: '{"scene":"雨夜酒馆","narrative":"' } }] }, finish_reason: null }] },
                    { choices: [{ index: 0, delta: { tool_calls: [{ index: 0, function: { arguments: '她说：\\"你好！\\"\\n壁炉微光。"}' } }] }, finish_reason: null }] },
                    { choices: [{ index: 0, delta: { tool_calls: [{ index: 1, id: 'call_st_1', type: 'function', function: { name: 'roll_dice', arguments: '' } }] }, finish_reason: null }] },
                    { choices: [{ index: 0, delta: { tool_calls: [{ index: 1, function: { arguments: '{"sides":20}' } }] }, finish_reason: null }] },
                ];
                for (const frame of frames) ToolManager.parseToolCalls(acc, frame);
                return {
                    count: acc[0]?.length || 0,
                    firstId: acc[0]?.[0]?.id,
                    firstName: acc[0]?.[0]?.function?.name,
                    firstScene: JSON.parse(acc[0]?.[0]?.function?.arguments || '{}').scene,
                    firstSig: acc[0]?.[0]?.extra_content?.google?.thought_signature,
                    secondId: acc[0]?.[1]?.id,
                    secondSides: JSON.parse(acc[0]?.[1]?.function?.arguments || '{}').sides,
                };
            } finally {
                ToolManager.isToolCallingSupported = origSupported;
            }
        });
        assert.equal(stToolParse.count, 2);
        assert.equal(stToolParse.firstId, 'call_st_0');
        assert.equal(stToolParse.firstName, 'render_tavern_scene');
        assert.equal(stToolParse.firstScene, '雨夜酒馆');
        assert.equal(stToolParse.firstSig, 'sig_st_0');
        assert.equal(stToolParse.secondId, 'call_st_1');
        assert.equal(stToolParse.secondSides, 20);
        const fixtureSecretStoredInPlainJSON = fs.readFileSync(path.join(profile,'default-user/secrets.json'),'utf8').includes(key);
        const diagnostics = await fetch(companion + '/v1/diagnostics', { headers:{ Authorization:`Bearer ${key}` } });
        const report = diagnostics.ok ? await diagnostics.json() : {};
        console.log(JSON.stringify({ environment:mobile ? 'Windows Chromium mobile viewport and touch' : 'Windows Chromium',
            extension:extVersion, host:'ST 1.19.1', model, preservedOtherEndpoint:true, authenticationFailure,
            configuredThroughUI:true, ...result, stToolParse, unavailableDetected:true, reconnected, fixtureSecretStoredInPlainJSON,
            companionVersion:report.version, coreVersion:report.core_version, engine:report.engine }));
    } finally {
        await browser?.close();
        await stopWorker?.();
    }
}
test().catch(error => { console.error(error.message); process.exitCode = 1; });
