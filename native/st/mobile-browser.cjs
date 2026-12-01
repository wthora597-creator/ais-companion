// Run against original ST on Termux and Chrome in an isolated Android AVD.
const assert = require('node:assert/strict');
const { execFileSync } = require('node:child_process');
const { setTimeout: wait } = require('node:timers/promises');
const { chromium } = require('playwright');

const serial = process.env.AIS_ANDROID_SERIAL;
const cdp = process.env.AIS_MOBILE_CHROME_CDP;
const url = 'http://127.0.0.1:18751/';
const app = 'app.ais.local.companion/.MainActivity';
const chrome = 'com.android.chrome/com.google.android.apps.chrome.Main';

function adb(...args) {
    return execFileSync('adb', ['-s', serial, ...args], { encoding:'utf8', timeout:15000 }).trim();
}

function tapAndroid(label) {
    const dump = adb('exec-out', 'uiautomator', 'dump', '/dev/tty');
    const node = dump.match(/<node [^>]*>/g)?.find(item => item.includes(`text="${label}"`));
    const bounds = node?.match(/bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"/);
    assert(bounds, 'Companion control is unavailable: ' + label);
    const [left, top, right, bottom] = bounds.slice(1).map(Number);
    adb('shell', 'input', 'tap', String((left + right) >> 1), String((top + bottom) >> 1));
}

async function test() {
    assert(/^emulator-\d+$/.test(serial), 'Set AIS_ANDROID_SERIAL to the isolated Android emulator');
    assert(/^http:\/\/127\.0\.0\.1:\d+$/.test(cdp), 'Set AIS_MOBILE_CHROME_CDP to the adb-forwarded Chrome port');
    if (process.env.AIS_ANDROID_START === '1') {
        adb('shell', 'am', 'start', '-W', '-n', app);
        tapAndroid('启动服务');
    }
    adb('shell', 'am', 'start', '-W', '-n', chrome, '-d', url);
    let browser;
    for (let attempt = 0; attempt < 10; attempt++) {
        try {
            browser = await chromium.connectOverCDP(cdp, { timeout:1500 });
            break;
        } catch (error) {
            if (attempt === 9) throw error;
            await wait(500);
        }
    }
    try {
        const context = browser.contexts()[0];
        const page = context.pages().findLast(tab => tab.url().startsWith(url)) ?? await context.newPage();
        await page.bringToFront();
        await page.route('**/*', route => ['http://127.0.0.1:18751', 'http://127.0.0.1:41891'].includes(new URL(route.request().url()).origin)
            ? route.continue() : route.abort());
        await page.goto(url);
        const devtools = await context.newCDPSession(page);
        const tap = async locator => {
            await locator.scrollIntoViewIfNeeded({ timeout:7000 }).catch(() => {
                throw new Error(`Android Chrome touch target is unavailable: ${locator}`);
            });
            const rect = await locator.boundingBox();
            assert(rect, 'Android Chrome touch target is unavailable');
            const touchPoints = [{ x:rect.x + rect.width / 2, y:rect.y + rect.height / 2 }];
            await devtools.send('Input.dispatchTouchEvent', { type:'touchStart', touchPoints });
            await devtools.send('Input.dispatchTouchEvent', { type:'touchEnd', touchPoints:[] });
        };
        const panel = page.locator('#ais-companion-settings');
        await panel.waitFor({ state:'attached', timeout:30000 });
        const welcome = page.locator('dialog[open]').filter({ hasText:/Welcome to SillyTavern|欢迎来到 SillyTavern/ });
        const onboarding = await welcome.waitFor({ timeout:2500 }).then(() => true, error => {
            if (error.name !== 'TimeoutError') throw error;
            return false;
        });
        if (onboarding) {
            await welcome.locator('.popup-input').fill('AIS Android fixture');
            await tap(welcome.locator('.popup-button-ok'));
        }
        if (!await panel.isVisible()) await tap(page.locator('#extensions-settings-button .drawer-toggle'));
        if (!await panel.evaluate(element => element.open)) await tap(panel.locator('summary'));
        await tap(panel.getByRole('button', { name:'检测服务' }));
        await panel.getByRole('status').filter({ hasText:/Mag Client \+ SpiderMonkey/ }).waitFor();
        await tap(panel.getByRole('button', { name:'配置本地连接' }));
        await panel.getByRole('status').filter({ hasText:/已填写本地连接/ }).waitFor();
        assert.equal(await page.locator('#custom_api_url_text').inputValue(), 'http://127.0.0.1:41891/v1');
        assert.equal(await page.locator('#custom_model_id').inputValue(), 'ais-offline');
        assert(await page.locator('#stream_toggle').isChecked());
        if (process.env.AIS_MOBILE_SETUP_ONLY === '1') {
            console.log(JSON.stringify({environment:'Android API 35 emulator, native Chrome touch, stock Termux ST',
                extension:'0.2.0', host:'ST 1.19.1', companion:'0.2.0 x86_64 Mag', health:true, autoConfigured:true}));
            return;
        }
        await tap(page.locator('#sys-settings-button .drawer-toggle'));

        adb('shell', 'am', 'start', '-W', '-n', app);
        tapAndroid('复制配对密钥');
        adb('shell', 'am', 'start', '-W', '-n', chrome);
        await page.bringToFront();
        const key = page.locator('#api_key_custom');
        await tap(key);
        adb('shell', 'input', 'keyevent', '279');
        await page.waitForFunction(() => document.getElementById('api_key_custom').value.length === 43, null, { timeout:4000 });
        await tap(page.locator('#api_button_openai'));
        await page.locator('#model_custom_select option[value="ais-offline"]').waitFor({ state:'attached' });
        const traffic = await page.evaluate(async () => {
            const { sendOpenAIRequest } = await import('/scripts/openai.js');
            const run = async (messages, signal) => (await sendOpenAIRequest('normal', messages, signal))();
            const user = content => ({ role:'user', content });
            const text = async messages => {
                const deltas = [];
                for await (const frame of await run(messages)) deltas.push(frame.text);
                return deltas;
            };
            const unicode = await text([user('移动 浏览器 🌏 café 日本語 العربية')]);
            const controller = new AbortController();
            const held = await run([user('[ais-test:hold]')], controller.signal);
            const first = (await held.next()).value.text;
            controller.abort();
            let cancel;
            try { await held.next(); } catch (error) { cancel = error.name; }
            const recovered = await text([user('第一轮'), { role:'assistant', content:unicode.at(-1) }, user('第二轮')]);
            const long = await text([user('x'.repeat(1024 * 1024))]);
            let quota;
            try { await run([user('[ais-test:quota]')]); } catch (error) { quota = error.message; }
            return { unicode, first, cancel, recovered:recovered.at(-1), long:long.at(-1), quota };
        });
        assert.equal(traffic.unicode.at(-1), '本地响应🙂');
        assert.equal(traffic.first, '本地');
        assert.equal(traffic.cancel, 'AbortError');
        assert.equal(traffic.recovered, '本地响应🙂');
        assert.equal(traffic.long, '本地响应🙂');
        assert.match(traffic.quota, /429/);
        console.log(JSON.stringify({ environment:'Android API 35 emulator, native Chrome touch, stock Termux ST',
            extension:'0.2.0', host:'ST 1.19.1', model:'ais-offline', companion:'0.2.0 x86_64 Mag',
            health:true, autoConfigured:true, savedThroughNativeCustom:true, ...traffic }));
    } finally {
        await browser.close();
    }
}

test().catch(error => { console.error(error.message); process.exitCode = 1; });
