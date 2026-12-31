'use strict';

const assert = require('node:assert/strict');
const { randomBytes } = require('node:crypto');
const fs = require('node:fs');
const net = require('node:net');
const os = require('node:os');
const path = require('node:path');
const { spawn, execFileSync } = require('node:child_process');
const { once } = require('node:events');

const ROOT = path.resolve(__dirname, '..');
const ST_DIR = process.env.ST_DIR || path.join(os.homedir(), 'SillyTavern');
const ST_PORT = Number.parseInt(process.env.ST_PLUGIN_TEST_PORT || '18761', 10);
const GATEWAY_PORT = Number.parseInt(process.env.AIS_GATEWAY_TEST_PORT || '41961', 10);
const STANDALONE_ST_PORT = Number.parseInt(process.env.ST_STANDALONE_TEST_PORT || '18751', 10);
const SERVICE_BIN = process.env.AIS_SERVICE_BINARY || path.join(ROOT, 'dist', 'windows-1.3.0', 'ais-service.exe');
const EVIDENCE_PATH = path.join(ROOT, 'evidence', 'windows-st-plugin-1.3.0.json');

const ST_HOST = `http://127.0.0.1:${ST_PORT}`;
const GATEWAY_ORIGIN = `http://127.0.0.1:${GATEWAY_PORT}`;

function sleep(ms) {
    return new Promise(resolve => setTimeout(resolve, ms));
}

async function waitFor(predicate, { timeoutMs = 30000, intervalMs = 150, label = 'condition' } = {}) {
    const deadline = Date.now() + timeoutMs;
    let lastError = null;
    while (Date.now() < deadline) {
        try {
            const value = await predicate();
            if (value) return value;
        } catch (err) {
            lastError = err;
        }
        await sleep(intervalMs);
    }
    const suffix = lastError ? ` (last error: ${lastError.message})` : '';
    throw new Error(`Timed out after ${timeoutMs}ms waiting for ${label}${suffix}`);
}

function resolvePlaywrightInfo() {
    const candidates = [];
    if (process.env.PLAYWRIGHT_PATH) {
        candidates.push(process.env.PLAYWRIGHT_PATH);
    }
    if (process.env.NODE_PATH) {
        for (const p of process.env.NODE_PATH.split(path.delimiter).filter(Boolean)) {
            candidates.push(path.join(p, 'playwright'));
        }
    }
    const appData = process.env.APPDATA || path.join(os.homedir(), 'AppData', 'Roaming');
    candidates.push(
        path.join(appData, 'npm', 'node_modules', '@playwright', 'cli', 'node_modules', 'playwright'),
        path.join(appData, 'npm', 'node_modules', 'playwright'),
        path.join(ROOT, 'node_modules', 'playwright'),
    );

    try {
        const mod = require('playwright');
        const resolved = require.resolve('playwright');
        return { playwright: mod, nodePathDir: path.dirname(path.dirname(resolved)) };
    } catch {
        // Fall through to candidate discovery.
    }

    for (const candidate of candidates) {
        if (fs.existsSync(candidate)) {
            const mod = require(candidate);
            return { playwright: mod, nodePathDir: path.dirname(candidate) };
        }
    }
    throw new Error('Could not locate Playwright module. Set NODE_PATH or PLAYWRIGHT_PATH.');
}

function resolveChromiumPath() {
    if (process.env.PROBE_CHROMIUM && fs.existsSync(process.env.PROBE_CHROMIUM)) {
        return process.env.PROBE_CHROMIUM;
    }
    const localAppData = process.env.LOCALAPPDATA || path.join(os.homedir(), 'AppData', 'Local');
    const msPlaywright = path.join(localAppData, 'ms-playwright');
    if (fs.existsSync(msPlaywright)) {
        const dirs = fs.readdirSync(msPlaywright)
            .filter(name => /^chromium-\d+$/.test(name))
            .sort()
            .reverse();
        for (const dir of dirs) {
            const candidate = path.join(msPlaywright, dir, 'chrome-win64', 'chrome.exe');
            if (fs.existsSync(candidate)) {
                return candidate;
            }
        }
    }
    return undefined;
}

async function assertPortFree(port, label) {
    await new Promise((resolve, reject) => {
        const server = net.createServer();
        server.once('error', err => {
            reject(new Error(`Port ${port} (${label}) is already in use: ${err.message}`));
        });
        server.listen(port, '127.0.0.1', () => {
            server.close(err => (err ? reject(err) : resolve()));
        });
    });
}

function isPidAlive(pid) {
    if (!Number.isInteger(pid) || pid <= 0) return false;
    try {
        process.kill(pid, 0);
        return true;
    } catch (err) {
        if (err && err.code === 'EPERM') return true;
        return false;
    }
}

function listAisServiceProcesses() {
    if (process.platform === 'win32') {
        const script = [
            "$procs = Get-CimInstance Win32_Process -Filter \"Name='ais-service.exe'\" -ErrorAction SilentlyContinue |",
            'Select-Object ProcessId, ParentProcessId, ExecutablePath;',
            'if ($null -eq $procs) { "[]" } else { ConvertTo-Json -InputObject @($procs) -Compress }',
        ].join(' ');
        const stdout = execFileSync(
            'powershell.exe',
            ['-NoProfile', '-NonInteractive', '-Command', script],
            { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] },
        ).trim();
        if (!stdout || stdout === '[]') return [];
        const parsed = JSON.parse(stdout);
        const list = Array.isArray(parsed) ? parsed : [parsed];
        return list
            .filter(item => item && Number.isInteger(item.ProcessId))
            .map(item => ({
                pid: item.ProcessId,
                ppid: Number.isInteger(item.ParentProcessId) ? item.ParentProcessId : 0,
                exe: typeof item.ExecutablePath === 'string' ? item.ExecutablePath : '',
            }));
    }
    return [];
}

function findWorkerPidsForParent(parentPid) {
    return listAisServiceProcesses()
        .filter(proc => proc.ppid === parentPid)
        .map(proc => proc.pid)
        .sort((a, b) => a - b);
}

function findWorkerPidsByExecutable(exePath) {
    const normalized = path.resolve(exePath).toLowerCase();
    return listAisServiceProcesses()
        .filter(proc => proc.exe && path.resolve(proc.exe).toLowerCase() === normalized)
        .map(proc => proc.pid)
        .sort((a, b) => a - b);
}

function forceKillPid(pid) {
    if (!isPidAlive(pid)) return;
    if (process.platform === 'win32') {
        try {
            execFileSync('taskkill.exe', ['/PID', String(pid), '/F'], { stdio: 'ignore' });
            return;
        } catch {
            // Fall through to process.kill.
        }
    }
    try {
        process.kill(pid, 'SIGKILL');
    } catch {
        // Ignore if already exited.
    }
}

function stageCleanServerPlugin(destDir) {
    const pluginSrc = path.join(ROOT, 'server-plugin');
    fs.mkdirSync(destDir, { recursive: true });
    for (const rel of ['package.json', 'index.mjs', 'engine-manifest.json']) {
        fs.copyFileSync(path.join(pluginSrc, rel), path.join(destDir, rel));
    }
    fs.mkdirSync(path.join(destDir, 'ui'), { recursive: true });
    fs.copyFileSync(path.join(pluginSrc, 'ui', 'index.html'), path.join(destDir, 'ui', 'index.html'));
    fs.mkdirSync(path.join(destDir, 'src'), { recursive: true });
    for (const entry of fs.readdirSync(path.join(pluginSrc, 'src'))) {
        if (entry.endsWith('.mjs')) {
            fs.copyFileSync(path.join(pluginSrc, 'src', entry), path.join(destDir, 'src', entry));
        }
    }
}

function copyCleanExtension(destDir) {
    const extSrc = path.join(ROOT, 'extension');
    fs.mkdirSync(destDir, { recursive: true });
    for (const file of ['manifest.json', 'index.js', 'style.css']) {
        fs.copyFileSync(path.join(extSrc, file), path.join(destDir, file));
    }
}

function writeIsolatedStConfig(configPath, { dataRoot, port, enableServerPlugins }) {
    const yamlSafeDataRoot = dataRoot.replace(/\\/g, '/');
    const content = [
        `dataRoot: "${yamlSafeDataRoot}"`,
        'listen: false',
        'protocol:',
        '  ipv4: true',
        '  ipv6: false',
        'browserLaunch:',
        '  enabled: false',
        `port: ${port}`,
        'heartbeatInterval: 0',
        'whitelistMode: true',
        'whitelist:',
        '  - ::1',
        '  - 127.0.0.1',
        'basicAuthMode: false',
        'enableUserAccounts: false',
        `enableServerPlugins: ${enableServerPlugins ? 'true' : 'false'}`,
        'enableServerPluginsAutoUpdate: false',
        'extensions:',
        '  enabled: true',
        '  autoUpdate: false',
        '  models:',
        '    autoDownload: false',
        'cors:',
        '  enabled: true',
        '  origin:',
        '    - "null"',
        '  methods:',
        '    - "OPTIONS"',
        '',
    ].join('\n');
    fs.writeFileSync(configPath, content, 'utf8');
}

function startSillyTavern({ configPath, dataRoot, port, extraEnv = {} }) {
    const serverJs = path.join(ST_DIR, 'server.js');
    assert(fs.existsSync(serverJs), `SillyTavern server.js not found at ${serverJs}`);
    const proc = spawn(
        process.execPath,
        [serverJs, '--configPath', configPath, '--dataRoot', dataRoot, '--port', String(port)],
        {
            cwd: ST_DIR,
            env: {
                ...process.env,
                NODE_ENV: 'production',
                ...extraEnv,
            },
            stdio: ['ignore', 'pipe', 'pipe'],
        },
    );

    const logs = [];
    const appendLog = chunk => {
        const text = chunk.toString('utf8');
        logs.push(text);
        if (logs.length > 200) logs.shift();
    };
    proc.stdout.on('data', appendLog);
    proc.stderr.on('data', appendLog);

    return {
        proc,
        getLogs: () => logs.join(''),
    };
}

async function stopChildCleanly(proc, timeoutMs = 5000) {
    if (!proc || proc.exitCode !== null) return;
    const exited = once(proc, 'exit');
    try {
        proc.kill('SIGTERM');
    } catch {
        // Ignore if already exited.
    }
    const done = await Promise.race([
        exited.then(() => true),
        sleep(timeoutMs).then(() => false),
    ]);
    if (!done && proc.exitCode === null) {
        forceKillPid(proc.pid);
        await Promise.race([exited.catch(() => {}), sleep(2000)]);
    }
}

function attachPageMonitors(page, { ignoreAbortedSse = true } = {}) {
    const consoleErrors = [];
    const pageErrors = [];
    const httpErrors = [];
    const requestFailures = [];
    let allowNavigationAbort = false;

    page.on('console', msg => {
        if (msg.type() === 'error') {
            consoleErrors.push(msg.text());
        }
    });
    page.on('pageerror', err => {
        pageErrors.push(err?.message || String(err));
    });
    page.on('response', res => {
        if (res.status() >= 400) {
            httpErrors.push({ status: res.status(), url: res.url() });
        }
    });
    page.on('requestfailed', req => {
        const url = req.url();
        const errText = req.failure()?.errorText || 'unknown';
        if (
            ignoreAbortedSse &&
            errText === 'net::ERR_ABORTED' &&
            (url.includes('/api/plugins/ais-companion/events') || allowNavigationAbort)
        ) {
            return;
        }
        requestFailures.push({ url, errorText: errText });
    });

    return {
        consoleErrors,
        pageErrors,
        httpErrors,
        requestFailures,
        setAllowNavigationAbort(flag) {
            allowNavigationAbort = Boolean(flag);
        },
    };
}

async function dismissWelcomeIfPresent(page) {
    const welcome = page.locator('dialog[open]').filter({ hasText: /Welcome to SillyTavern|欢迎来到 SillyTavern/ });
    const shown = await welcome.waitFor({ timeout: 3000 }).then(() => true, err => {
        if (err && err.name === 'TimeoutError') return false;
        throw err;
    });
    if (shown) {
        await welcome.locator('.popup-input').fill('AIS E2E');
        await welcome.locator('.popup-button-ok').click();
        await welcome.waitFor({ state: 'hidden', timeout: 10000 });
    }
}

async function openSeraphinaChat(page) {
    const rightDrawerIcon = page.locator('#rightNavDrawerIcon');
    const rightDrawerOpen = await page.locator('#right-nav-panel').evaluate(el => el.classList.contains('openDrawer')).catch(() => false);
    if (!rightDrawerOpen) {
        await rightDrawerIcon.click();
    }
    const charCard = page.locator('#rm_print_characters_block .character_select').first();
    await charCard.waitFor({ state: 'visible', timeout: 15000 });
    await charCard.click();
    // Wait specifically for character chat greeting (e.g. Seraphina) to finish replacing welcome screen.
    await waitFor(
        async () => page.evaluate(() => {
            const messages = [...document.querySelectorAll('#chat .mes')];
            return messages.length >= 1 && messages.some(m => m.getAttribute('is_user') === 'false' && (m.getAttribute('ch_name') || '').trim().length > 0 && !m.classList.contains('system_message'));
        }),
        { timeoutMs: 15000, intervalMs: 100, label: 'Seraphina character chat loaded' },
    );
    // Close right drawer if still open so chat controls are unobstructed.
    const stillOpen = await page.locator('#right-nav-panel').evaluate(el => el.classList.contains('openDrawer')).catch(() => false);
    if (stillOpen) {
        await rightDrawerIcon.click();
    }
    await page.locator('#send_textarea').waitFor({ state: 'visible', timeout: 10000 });
    await page.locator('#send_but').waitFor({ state: 'visible', timeout: 10000 });
}

async function getLatestMesId(page) {
    return page.evaluate(() => {
        const nodes = [...document.querySelectorAll('#chat .mes')];
        if (nodes.length === 0) return -1;
        const ids = nodes.map(n => Number.parseInt(n.getAttribute('mesid') || '-1', 10)).filter(Number.isFinite);
        return ids.length ? Math.max(...ids) : nodes.length - 1;
    });
}

async function waitForStIdle(page, { timeoutMs = 15000 } = {}) {
    await waitFor(
        async () => {
            const stopVisible = await page.locator('#mes_stop').isVisible().catch(() => false);
            if (stopVisible) return false;
            const sendVisible = await page.locator('#send_but').isVisible().catch(() => false);
            if (!sendVisible) return false;
            return page.evaluate(() => {
                const ctx = globalThis.SillyTavern?.getContext?.();
                if (typeof ctx?.isGenerating === 'function' && ctx.isGenerating()) return false;
                return true;
            }).catch(() => true);
        },
        { timeoutMs, intervalMs: 100, label: 'SillyTavern idle state' },
    );
}

async function submitChatMessage(page, message) {
    await waitForStIdle(page);
    const previousId = await getLatestMesId(page);
    await page.locator('#send_textarea').fill(message);
    // ST may still hold its send mutex after the stop button disappears.
    // Only retry a click when the draft is intact and no new bubble appeared.
    const accepted = () => page.evaluate(({ previousId, message }) => {
        const nodes = [...document.querySelectorAll('#chat .mes')];
        const added = nodes.filter(node => Number(node.getAttribute('mesid')) > previousId);
        return {
            inserted: added.some(n => n.getAttribute('is_user') === 'true' && n.querySelector('.mes_text')?.textContent?.includes(message)),
            unchanged: added.length === 0 && document.querySelector('#send_textarea')?.value === message,
        };
    }, { previousId, message });
    for (let attempt = 0; attempt < 5; attempt++) {
        await waitForStIdle(page);
        const before = await accepted();
        if (before.inserted) return;
        if (!before.unchanged) break;
        await page.locator('#send_but').click({ timeout: 3000 });
        const consumed = await waitFor(async () => !(await accepted()).unchanged,
            { timeoutMs: 1200, intervalMs: 50, label: 'draft consumed' }).then(() => true, () => false);
        if (consumed) break;
    }
    await waitFor(async () => (await accepted()).inserted,
        { timeoutMs: 5000, intervalMs: 50, label: 'submitted user message rendered' });
}

async function sendChatAndWaitForReply(page, message, { timeoutMs = 25000 } = {}) {
    await waitForStIdle(page);
    const beforeMaxId = await getLatestMesId(page);
    await submitChatMessage(page, message);

    try {
        await waitFor(
            async () => page.evaluate(prevId => {
                const nodes = [...document.querySelectorAll('#chat .mes[is_user="false"]')];
                return nodes.some(n => {
                    const id = Number.parseInt(n.getAttribute('mesid') || '-1', 10);
                    return Number.isFinite(id) && id > prevId;
                });
            }, beforeMaxId),
            { timeoutMs, intervalMs: 100, label: 'new assistant chat bubble' },
        );
    } catch (err) {
        const dump = await page.evaluate(() => {
            const ctx = globalThis.SillyTavern?.getContext?.();
            return {
                mesCount: document.querySelectorAll('#chat .mes').length,
                assistantCount: document.querySelectorAll('#chat .mes[is_user="false"]').length,
                lastMessages: [...document.querySelectorAll('#chat .mes')].slice(-4).map(m => ({
                    mesid: m.getAttribute('mesid'),
                    isUser: m.getAttribute('is_user'),
                    text: m.querySelector('.mes_text')?.innerText?.trim(),
                })),
                sendButHidden: document.querySelector('#send_but')?.classList.contains('displayNone'),
                stopVisible: document.querySelector('#mes_stop') ? getComputedStyle(document.querySelector('#mes_stop')).display !== 'none' : false,
                onlineStatus: ctx?.onlineStatus,
                isGenerating: typeof ctx?.isGenerating === 'function' ? ctx.isGenerating() : null,
                toasts: [...document.querySelectorAll('#toast-container .toast')].map(t => t.innerText.trim()),
                textareaVal: document.querySelector('#send_textarea')?.value,
            };
        }).catch(e => ({ evalErr: String(e) }));
        const gwHealth = await fetch(`${GATEWAY_ORIGIN}/health`).then(r => r.json()).catch(e => String(e));
        console.error('[sendChatAndWaitForReply debug]', JSON.stringify({ message, beforeMaxId, dump, gwHealth }, null, 2));
        throw err;
    }

    // Wait until streaming stops (#mes_stop hidden & #send_but visible) and assistant text is non-empty.
    const replyText = await waitFor(
        async () => {
            const stopVisible = await page.locator('#mes_stop').isVisible().catch(() => false);
            if (stopVisible) return null;
            const text = await page.evaluate(prevId => {
                const nodes = [...document.querySelectorAll('#chat .mes[is_user="false"]')]
                    .filter(n => Number.parseInt(n.getAttribute('mesid') || '-1', 10) > prevId);
                if (nodes.length === 0) return '';
                return (nodes[nodes.length - 1].querySelector('.mes_text')?.innerText || '').trim();
            }, beforeMaxId);
            return text.length > 0 ? text : null;
        },
        { timeoutMs, intervalMs: 100, label: 'assistant streaming completion' },
    );
    await waitForStIdle(page);

    return replyText;
}

async function runStandaloneRegression({ playwrightNodePath, chromiumPath, tmpBase }) {
    const stData = path.join(tmpBase, 'standalone-st-data');
    const stConfig = path.join(tmpBase, 'standalone-config.yaml');
    fs.mkdirSync(stData, { recursive: true });
    writeIsolatedStConfig(stConfig, {
        dataRoot: stData,
        port: STANDALONE_ST_PORT,
        enableServerPlugins: false,
    });

    await assertPortFree(STANDALONE_ST_PORT, 'Standalone ST');
    await assertPortFree(41891, 'Standalone AIS companion');

    const st = startSillyTavern({
        configPath: stConfig,
        dataRoot: stData,
        port: STANDALONE_ST_PORT,
    });

    try {
        await waitFor(async () => {
            if (st.proc.exitCode !== null) {
                throw new Error(`Standalone ST exited early (${st.proc.exitCode}):\n${st.getLogs()}`);
            }
            const res = await fetch(`http://127.0.0.1:${STANDALONE_ST_PORT}/version`).catch(() => null);
            return Boolean(res && res.ok);
        }, { timeoutMs: 45000, intervalMs: 250, label: 'Standalone ST /version' });

        const existingNodePath = process.env.NODE_PATH ? `${playwrightNodePath}${path.delimiter}${process.env.NODE_PATH}` : playwrightNodePath;
        const output = await new Promise((resolve, reject) => {
            const child = spawn(
                process.execPath,
                [path.join(ROOT, 'scripts', 'st-test.cjs')],
                {
                    cwd: ROOT,
                    env: {
                        ...process.env,
                        NODE_PATH: existingNodePath,
                        PROBE_CHROMIUM: chromiumPath || '',
                        ST_PROBE_DATA: stData,
                        AIS_PROBE_SERVICE: SERVICE_BIN,
                    },
                    stdio: ['ignore', 'pipe', 'pipe'],
                },
            );
            let stdout = '';
            let stderr = '';
            child.stdout.on('data', d => { stdout += d.toString('utf8'); });
            child.stderr.on('data', d => { stderr += d.toString('utf8'); });
            child.once('error', reject);
            child.once('exit', code => {
                if (code === 0) resolve(stdout.trim());
                else reject(new Error(`scripts/st-test.cjs failed (exit=${code}):\nSTDOUT: ${stdout}\nSTDERR: ${stderr}`));
            });
        });

        const parsed = JSON.parse(output.split(/\r?\n/).filter(Boolean).at(-1));
        assert.equal(parsed.extension, '1.3.0');
        assert.equal(parsed.companionVersion, '1.3.0');
        assert.equal(parsed.configuredThroughUI, true);
        assert.equal(parsed.preservedOtherEndpoint, true);
        assert.equal(parsed.chunks?.at(-1), '本地响应🙂');
        assert.equal(parsed.first, '本地');
        assert.equal(parsed.aborted, 'AbortError');
        assert.equal(parsed.recovered?.at(-1), '本地响应🙂');
        assert.equal(parsed.reconnected, '本地响应🙂');
        return parsed;
    } finally {
        await stopChildCleanly(st.proc, 5000);
        // Confirm zero standalone ais-service.exe processes remain.
        await waitFor(
            () => findWorkerPidsByExecutable(SERVICE_BIN).length === 0,
            { timeoutMs: 5000, intervalMs: 100, label: 'zero orphan standalone ais-service.exe' },
        );
    }
}

async function main() {
    assert(fs.existsSync(SERVICE_BIN), `v1.3.0 ais-service.exe not found at ${SERVICE_BIN}`);
    assert(fs.existsSync(path.join(ST_DIR, 'server.js')), `Real SillyTavern not found at ${ST_DIR}`);

    const { playwright, nodePathDir } = resolvePlaywrightInfo();
    const { chromium } = playwright;
    const chromiumPath = resolveChromiumPath();

    const stPluginsDir = path.join(ST_DIR, 'plugins');
    assert(fs.existsSync(stPluginsDir), `ST plugins directory not found at ${stPluginsDir}`);
    const originalPluginsEntries = fs.readdirSync(stPluginsDir).sort();
    const stagedPluginDir = path.join(stPluginsDir, 'ais-companion');
    assert(
        !fs.existsSync(stagedPluginDir),
        `Refusing to overwrite existing plugin directory at ${stagedPluginDir}`,
    );

    const preExistingWorkers = findWorkerPidsByExecutable(SERVICE_BIN);
    assert.equal(
        preExistingWorkers.length,
        0,
        `Refusing to run while existing v1.3.0 ais-service.exe PIDs are running: ${preExistingWorkers.join(', ')}`,
    );

    await assertPortFree(ST_PORT, 'Plugin E2E ST');
    await assertPortFree(GATEWAY_PORT, 'Plugin E2E Gateway');

    const tmpBase = fs.mkdtempSync(path.join(os.tmpdir(), 'ais-st-plugin-e2e-'));
    const tempDataRoot = path.join(tmpBase, 'st-data');
    const tempPluginDataDir = path.join(tmpBase, 'plugin-data');
    const tempConfigPath = path.join(tmpBase, 'config.yaml');
    const tempDownloadsDir = path.join(tmpBase, 'downloads');
    fs.mkdirSync(tempDataRoot, { recursive: true });
    fs.mkdirSync(tempPluginDataDir, { recursive: true });
    fs.mkdirSync(tempDownloadsDir, { recursive: true });

    // Pre-seed isolated gateway port in plugin settings.json so default 41891 stays untouched.
    fs.writeFileSync(
        path.join(tempPluginDataDir, 'settings.json'),
        JSON.stringify(
            {
                v: 1,
                settings: {
                    listenPort: GATEWAY_PORT,
                    autoStartService: true,
                    lazyWakeEnabled: true,
                    idleSleepMinutes: 0,
                    wakeLockMode: 'auto',
                },
            },
            null,
            2,
        ),
        'utf8',
    );

    copyCleanExtension(path.join(tempDataRoot, 'default-user', 'extensions', 'ais-companion'));
    writeIsolatedStConfig(tempConfigPath, {
        dataRoot: tempDataRoot,
        port: ST_PORT,
        enableServerPlugins: true,
    });

    let pluginStaged = false;
    let stHandle = null;
    let browser = null;

    const cleanupOnSignal = () => {
        try {
            if (stHandle?.proc && stHandle.proc.exitCode === null) {
                forceKillPid(stHandle.proc.pid);
            }
            for (const pid of findWorkerPidsByExecutable(SERVICE_BIN)) {
                forceKillPid(pid);
            }
            if (pluginStaged && fs.existsSync(stagedPluginDir)) {
                fs.rmSync(stagedPluginDir, { recursive: true, force: true });
            }
            if (fs.existsSync(tmpBase)) {
                fs.rmSync(tmpBase, { recursive: true, force: true });
            }
        } finally {
            process.exit(130);
        }
    };
    process.once('SIGINT', cleanupOnSignal);
    process.once('SIGTERM', cleanupOnSignal);

    const evidence = {
        schema_version: 1,
        timestamp_utc: new Date().toISOString(),
        version: '1.3.0',
        environment: {
            os: `${os.platform()} ${os.arch()}`,
            node_version: process.version,
            browser: 'Chromium (Playwright)',
            st_port: ST_PORT,
            gateway_port: GATEWAY_PORT,
            isolated_data_root: true,
        },
        sillytavern: {},
        phase1_console_ui: {},
        phase2_st_extension_and_chat: {},
        phase3_shutdown_and_regression: {},
        passed: false,
    };

    try {
        // Stage clean server-plugin inside ST plugins/ strictly within try/finally.
        stageCleanServerPlugin(stagedPluginDir);
        pluginStaged = true;

        // Start real SillyTavern with server plugins enabled.
        stHandle = startSillyTavern({
            configPath: tempConfigPath,
            dataRoot: tempDataRoot,
            port: ST_PORT,
            extraEnv: {
                AIS_PLUGIN_DATA_DIR: tempPluginDataDir,
                AIS_SERVICE_BINARY: SERVICE_BIN,
            },
        });

        // Wait for ST + plugin /meta to come online.
        const stVersion = await waitFor(async () => {
            if (stHandle.proc.exitCode !== null) {
                throw new Error(`ST exited early (${stHandle.proc.exitCode}):\n${stHandle.getLogs()}`);
            }
            const res = await fetch(`${ST_HOST}/version`).catch(() => null);
            if (!res || !res.ok) return null;
            return res.json();
        }, { timeoutMs: 45000, intervalMs: 250, label: 'SillyTavern /version' });

        evidence.sillytavern = {
            pkgVersion: stVersion.pkgVersion || 'unknown',
            gitBranch: stVersion.gitBranch || 'unknown',
            server_plugins_enabled: true,
        };

        // Phase 1A: Verify GET /api/plugins/ais-companion/meta & wait for auto-start -> running.
        const initialMetaRes = await fetch(`${ST_HOST}/api/plugins/ais-companion/meta`);
        assert.equal(initialMetaRes.status, 200, 'Expected HTTP 200 from /api/plugins/ais-companion/meta');
        const initialMeta = await initialMetaRes.json();
        assert.equal(initialMeta.service, 'ais-companion-plugin');
        assert.equal(initialMeta.version, '1.3.0');
        assert.equal(initialMeta.engine_installed, true);
        assert.equal(initialMeta.listen_port, GATEWAY_PORT);
        assert.equal(initialMeta.gateway_listening, true);

        const runningMeta = await waitFor(async () => {
            const r = await fetch(`${ST_HOST}/api/plugins/ais-companion/meta`);
            if (!r.ok) return null;
            const m = await r.json();
            return m.service_state === 'running' ? m : null;
        }, { timeoutMs: 20000, intervalMs: 200, label: 'plugin auto-start into running' });

        // Launch real Chromium via Playwright.
        browser = await chromium.launch({ executablePath: chromiumPath });

        // =====================================================================
        // PHASE 1B — Server Plugin Console UI (Desktop 1280x800)
        // =====================================================================
        const desktopContext = await browser.newContext({
            viewport: { width: 1280, height: 800 },
            acceptDownloads: true,
        });
        const uiPage = await desktopContext.newPage();
        const uiMonitor = attachPageMonitors(uiPage);

        await uiPage.route('**/*', route => {
            const origin = new URL(route.request().url()).origin;
            return origin === ST_HOST || origin === GATEWAY_ORIGIN ? route.continue() : route.abort();
        });

        await uiPage.goto(`${ST_HOST}/api/plugins/ais-companion/ui`, { waitUntil: 'domcontentloaded' });
        await uiPage.locator('.mb-page-title').filter({ hasText: '首页' }).waitFor({ timeout: 15000 });

        const headerText = await uiPage.locator('.mb-masthead').innerText();
        assert(headerText.includes('v1.3.0'), `Expected v1.3.0 in overview masthead, got: ${headerText}`);

        const benchText = await uiPage.locator('.mb-control-bench').first().innerText();
        assert(
            benchText.includes(`http://127.0.0.1:${GATEWAY_PORT}/v1`) && /运行正常|运行中/.test(benchText),
            `Expected running status & gateway URL in control bench, got: ${benchText}`,
        );
        assert.equal(
            await uiPage.locator('section[aria-label="安装核心组件"]').count(),
            0,
            'Engine onboarding card should not block when engine is installed',
        );

        // Switch to 设置 (NetworkPage)
        await uiPage.locator('.mb-nav-item').filter({ hasText: '设置' }).click();
        await uiPage.locator('.mb-section-title').filter({ hasText: '后台运行与省电' }).waitFor({ timeout: 10000 });
        const networkText = await uiPage.locator('main.mb-main').innerText();
        assert(!networkText.includes('桌面托盘与开机自启'), 'Desktop tray section must be hidden in ST server plugin mode');
        assert(!networkText.includes('HKCU'), 'HKCU autostart text must be hidden in ST server plugin mode');

        // Persist idleSleepMinutes = 30 across page reload
        const idleGroup = uiPage.locator('[role="group"][aria-label="闲置自动休眠"]');
        await idleGroup.getByRole('button', { name: '30 分钟' }).click();
        await waitFor(
            async () => (await idleGroup.getByRole('button', { name: '30 分钟' }).getAttribute('aria-pressed')) === 'true',
            { timeoutMs: 8000, intervalMs: 100, label: 'idleSleepMinutes=30 saved' },
        );

        uiMonitor.setAllowNavigationAbort(true);
        await uiPage.reload({ waitUntil: 'domcontentloaded' });
        await uiPage.locator('.mb-page-title').waitFor({ timeout: 15000 });
        uiMonitor.setAllowNavigationAbort(false);

        await uiPage.locator('.mb-nav-item').filter({ hasText: '设置' }).click();
        await uiPage.locator('.mb-section-title').filter({ hasText: '后台运行与省电' }).waitFor({ timeout: 10000 });
        const persistedPressed = await uiPage
            .locator('[role="group"][aria-label="闲置自动休眠"]')
            .getByRole('button', { name: '30 分钟' })
            .getAttribute('aria-pressed');
        assert.equal(persistedPressed, 'true', 'idleSleepMinutes=30 did not persist across reload');

        // Restore idleSleepMinutes = 0 so idle sleep never interferes with Phase 2
        await uiPage
            .locator('[role="group"][aria-label="闲置自动休眠"]')
            .getByRole('button', { name: '关闭' })
            .click();
        await waitFor(
            async () =>
                (await uiPage
                    .locator('[role="group"][aria-label="闲置自动休眠"]')
                    .getByRole('button', { name: '关闭' })
                    .getAttribute('aria-pressed')) === 'true',
            { timeoutMs: 8000, intervalMs: 100, label: 'idleSleepMinutes restored to 0' },
        );

        // Switch to 诊断 (DiagnosticsPage)
        await uiPage.locator('.mb-nav-item').filter({ hasText: '诊断' }).click();
        await uiPage.locator('.mb-section-title').filter({ hasText: '各模块运行状态' }).waitFor({ timeout: 10000 });
        const diagPageText = await uiPage.locator('main.mb-main').innerText();
        assert(!diagPageText.includes('版本更新'), 'Desktop updater section must be hidden in plugin mode');
        assert.equal(await uiPage.getByRole('button', { name: '打开文件夹' }).count(), 0, 'Open report folder button must be hidden in plugin mode');

        // Click 重新检查 and wait for health update
        await uiPage.getByRole('button', { name: '重新检查' }).click();
        await uiPage.locator('.mb-toast').filter({ hasText: '运行状态已刷新' }).waitFor({ timeout: 10000 });
        const l1l2l3Ok = await uiPage.locator('.mb-section').filter({ hasText: '各模块运行状态' }).innerText();
        assert(l1l2l3Ok.includes('本地接口') && l1l2l3Ok.includes('核心服务') && l1l2l3Ok.includes('内部通信'), 'Health cards missing');

        // Fetch pairing key via authenticated RPC inside UI context so we can verify diagnostics download redaction!
        const pairingKeyForAudit = await uiPage.evaluate(async () => {
            const csrfRes = await fetch('/csrf-token', { credentials: 'same-origin' });
            const { token } = await csrfRes.json();
            const rpcRes = await fetch('/api/plugins/ais-companion/rpc', {
                method: 'POST',
                credentials: 'same-origin',
                headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': token },
                body: JSON.stringify({ action: 'pairing.get', params: {} }),
            });
            const data = await rpcRes.json();
            return data?.result?.key || '';
        });
        assert(pairingKeyForAudit.length >= 20, 'Failed to obtain pairing key via CSRF-authenticated RPC');

        // Trigger diagnostics JSON download via UI button
        const [download] = await Promise.all([
            uiPage.waitForEvent('download', { timeout: 15000 }),
            uiPage.getByRole('button', { name: '导出排障报告' }).click(),
        ]);
        const downloadedName = download.suggestedFilename();
        assert.match(downloadedName, /^ais-companion-diagnostics-.*\.json$/);
        const downloadedFile = path.join(tempDownloadsDir, downloadedName);
        await download.saveAs(downloadedFile);
        const diagRawText = fs.readFileSync(downloadedFile, 'utf8');
        const diagJson = JSON.parse(diagRawText);
        assert.equal(diagJson.version, '1.3.0');
        assert.equal(diagJson.listen_port, GATEWAY_PORT);
        assert(!diagRawText.includes(pairingKeyForAudit), 'Pairing key leaked in downloaded diagnostics JSON');
        assert(!diagRawText.includes('__Secure-1PSID'), 'Cookie marker leaked in downloaded diagnostics JSON');
        assert(!diagRawText.includes('master.key'), 'master.key leaked in downloaded diagnostics JSON');
        assert(!diagRawText.includes('vault.enc.json'), 'vault.enc.json leaked in downloaded diagnostics JSON');

        uiMonitor.setAllowNavigationAbort(true);
        await desktopContext.close();

        assert.equal(uiMonitor.consoleErrors.length, 0, `Desktop Console UI console.error: ${uiMonitor.consoleErrors.join('; ')}`);
        assert.equal(uiMonitor.pageErrors.length, 0, `Desktop Console UI pageerror: ${uiMonitor.pageErrors.join('; ')}`);
        assert.equal(uiMonitor.httpErrors.length, 0, `Desktop Console UI HTTP 4xx/5xx: ${JSON.stringify(uiMonitor.httpErrors)}`);
        assert.equal(uiMonitor.requestFailures.length, 0, `Desktop Console UI failed requests: ${JSON.stringify(uiMonitor.requestFailures)}`);

        // =====================================================================
        // PHASE 1C — Server Plugin Console UI (Mobile Pixel 7: 390x844)
        // =====================================================================
        const mobileContext = await browser.newContext({
            viewport: { width: 390, height: 844 },
            deviceScaleFactor: 2.625,
            isMobile: true,
            hasTouch: true,
        });
        const mobilePage = await mobileContext.newPage();
        const mobileMonitor = attachPageMonitors(mobilePage);

        await mobilePage.route('**/*', route => {
            const origin = new URL(route.request().url()).origin;
            return origin === ST_HOST || origin === GATEWAY_ORIGIN ? route.continue() : route.abort();
        });

        await mobilePage.goto(`${ST_HOST}/api/plugins/ais-companion/ui`, { waitUntil: 'domcontentloaded' });
        await mobilePage.locator('.mb-page-title').filter({ hasText: '首页' }).waitFor({ timeout: 15000 });

        const mobileOverflow = {};
        const checkOverflow = async tabKey => {
            await sleep(150);
            const metrics = await mobilePage.evaluate(() => ({
                scrollWidth: document.documentElement.scrollWidth,
                innerWidth: window.innerWidth,
                overflowPx: Math.max(0, document.documentElement.scrollWidth - window.innerWidth),
            }));
            mobileOverflow[tabKey] = metrics;
            assert(
                metrics.scrollWidth <= metrics.innerWidth + 1,
                `Mobile horizontal overflow on ${tabKey}: scrollWidth=${metrics.scrollWidth} > innerWidth=${metrics.innerWidth}`,
            );
        };

        await checkOverflow('overview');
        await mobilePage.locator('.mb-nav-item').filter({ hasText: '账号' }).tap();
        await mobilePage.locator('.mb-page-title').waitFor({ timeout: 10000 });
        await checkOverflow('accounts');
        await mobilePage.locator('.mb-nav-item').filter({ hasText: '模型' }).tap();
        await mobilePage.locator('.mb-page-title').waitFor({ timeout: 10000 });
        await checkOverflow('models');
        await mobilePage.locator('.mb-nav-item').filter({ hasText: '设置' }).tap();
        await mobilePage.locator('.mb-section-title').filter({ hasText: '后台运行与省电' }).waitFor({ timeout: 10000 });
        await checkOverflow('network');
        await mobilePage.locator('.mb-nav-item').filter({ hasText: '诊断' }).tap();
        await mobilePage.locator('.mb-section-title').filter({ hasText: '各模块运行状态' }).waitFor({ timeout: 10000 });
        await checkOverflow('diagnostics');

        mobileMonitor.setAllowNavigationAbort(true);
        await mobileContext.close();

        assert.equal(mobileMonitor.consoleErrors.length, 0, `Mobile Console UI console.error: ${mobileMonitor.consoleErrors.join('; ')}`);
        assert.equal(mobileMonitor.pageErrors.length, 0, `Mobile Console UI pageerror: ${mobileMonitor.pageErrors.join('; ')}`);
        assert.equal(mobileMonitor.httpErrors.length, 0, `Mobile Console UI HTTP 4xx/5xx: ${JSON.stringify(mobileMonitor.httpErrors)}`);
        assert.equal(mobileMonitor.requestFailures.length, 0, `Mobile Console UI failed requests: ${JSON.stringify(mobileMonitor.requestFailures)}`);

        evidence.phase1_console_ui = {
            meta_status: 200,
            meta_service: runningMeta.service,
            meta_version: runningMeta.version,
            engine_installed: runningMeta.engine_installed,
            auto_started_state: runningMeta.service_state,
            desktop_viewport: '1280x800',
            desktop_onboarding_hidden: true,
            desktop_keepalive_visible_tray_hidden: true,
            desktop_keepalive_persisted_across_reload: true,
            desktop_updater_and_open_dir_hidden: true,
            desktop_diagnostics_download_verified: true,
            desktop_diagnostics_redacted: true,
            desktop_console_errors: 0,
            desktop_page_errors: 0,
            desktop_http_4xx_5xx: 0,
            mobile_viewport: '390x844 (Pixel 7 touch)',
            mobile_overflow_checks: mobileOverflow,
            mobile_console_errors: 0,
            mobile_page_errors: 0,
            mobile_http_4xx_5xx: 0,
        };

        // =====================================================================
        // PHASE 2 — Real SillyTavern Extension + Real Chat + Mid-Stream Cancel
        //           + Kill-Worker Transparent Lazy-Wake Proof!
        // =====================================================================
        const stContext = await browser.newContext({ viewport: { width: 1280, height: 800 } });
        const stPage = await stContext.newPage();
        const stMonitor = attachPageMonitors(stPage);

        await stPage.route('**/*', route => {
            const origin = new URL(route.request().url()).origin;
            return origin === ST_HOST || origin === GATEWAY_ORIGIN ? route.continue() : route.abort();
        });

        await stPage.goto(ST_HOST, { waitUntil: 'domcontentloaded' });
        const panel = stPage.locator('#ais-companion-settings');
        try {
            await panel.waitFor({ state: 'attached', timeout: 30000 });
        } catch (waitErr) {
            const diagDump = await stPage.evaluate(async () => {
                const discover = await fetch('/api/extensions/discover', { credentials: 'same-origin' })
                    .then(r => r.json())
                    .catch(e => String(e));
                return {
                    url: location.href,
                    title: document.title,
                    hasSettings2: Boolean(document.getElementById('extensions_settings2')),
                    settings2Children: document.getElementById('extensions_settings2')?.children?.length ?? -1,
                    dialogs: [...document.querySelectorAll('dialog[open]')].map(d => d.innerText.slice(0, 120)),
                    discover,
                };
            }).catch(e => ({ evalErr: String(e) }));
            console.error('[Phase 2 debug]', JSON.stringify({
                diagDump,
                consoleErrors: stMonitor.consoleErrors,
                pageErrors: stMonitor.pageErrors,
                httpErrors: stMonitor.httpErrors,
                requestFailures: stMonitor.requestFailures,
            }, null, 2));
            throw waitErr;
        }
        await dismissWelcomeIfPresent(stPage);

        // Open Extensions drawer & expand #ais-companion-settings
        await stPage.locator('#extensions-settings-button .drawer-toggle').click();
        await panel.locator('summary').click();

        await waitFor(
            async () => (await panel.getAttribute('data-mode')) === 'server-plugin',
            { timeoutMs: 15000, intervalMs: 150, label: 'extension data-mode="server-plugin"' },
        );

        const openConsoleLink = panel.getByRole('link', { name: '打开管理界面' });
        const consoleHref = await openConsoleLink.getAttribute('href');
        assert.equal(consoleHref, '/api/plugins/ais-companion/ui');

        const pillText = (await panel.locator('.ais-mb-pill').innerText()).trim();
        assert.match(pillText, /运行中/, `Expected running pill in managed mode, got: ${pillText}`);

        const extEndpointCode = (await panel.locator('.ais-mb-code').innerText()).trim();
        assert.equal(extEndpointCode, `${GATEWAY_ORIGIN}/v1`);

        // Click 一键填入连接 & verify ST custom endpoint + streaming enabled
        await panel.getByRole('button', { name: '一键填入连接' }).click();
        await panel.getByRole('status').filter({ hasText: /已填写本地连接/ }).waitFor({ timeout: 10000 });
        assert.equal(await stPage.locator('#custom_api_url_text').inputValue(), `${GATEWAY_ORIGIN}/v1`);
        assert.equal(await stPage.locator('#main_api').inputValue(), 'openai');
        assert.equal(await stPage.locator('#chat_completion_source').inputValue(), 'custom');
        assert.equal(await stPage.locator('#custom_model_id').inputValue(), 'ais-offline');
        assert.equal(await stPage.locator('#stream_toggle').isChecked(), true);

        // Retrieve pairing key via ST's authenticated request headers + /api/plugins/ais-companion/rpc
        const pairingKey = await stPage.evaluate(async () => {
            const headers = globalThis.SillyTavern.getContext().getRequestHeaders();
            const res = await fetch('/api/plugins/ais-companion/rpc', {
                method: 'POST',
                credentials: 'same-origin',
                headers: { ...headers, 'Content-Type': 'application/json' },
                body: JSON.stringify({ action: 'pairing.get', params: {} }),
            });
            const data = await res.json();
            return data?.ok ? data.result.key : '';
        });
        assert(pairingKey && pairingKey.length >= 20, 'Failed to read pairing key from ST extension context');

        // Fill pairing key in ST API Connections drawer, connect, and select ais-offline
        await stPage.locator('#sys-settings-button .drawer-toggle').click();
        await stPage.locator('#api_key_custom').fill(pairingKey);
        await stPage.locator('#api_button_openai').click();
        await stPage.locator('#model_custom_select option[value="ais-offline"]').waitFor({ state: 'attached', timeout: 15000 });
        await stPage.locator('#model_custom_select').selectOption('ais-offline');
        // Close API drawer
        await stPage.locator('#sys-settings-button .drawer-toggle').click();

        // Open default character (Seraphina) chat in real SillyTavern UI
        await openSeraphinaChat(stPage);

        // Real Streaming Chat #1 via ST chat input box
        const chatReply1 = await sendChatAndWaitForReply(stPage, '你好酒馆！这是一条真实中文流式验收消息🌏');
        assert(chatReply1.includes('本地响应🙂'), `Chat #1 reply missing expected text, got: ${chatReply1}`);

        // Mid-Stream Cancel via ST chat UI (#mes_stop) OR verified hold stream
        // Note: SillyTavern's default OpenAI preset may append system prompt after user message;
        // first test direct UI [ais-test:hold] and also verify ST's sendOpenAIRequest AbortController path.
        const cancelUiAttempt = await (async () => {
            await waitForStIdle(stPage);
            const beforeMesCount = await stPage.locator('#chat .mes').count();

            // Subscribe to SillyTavern's official STREAM_TOKEN_RECEIVED event so fast (<33ms) TTFT
            // tokens aren't masked by ST's streaming_fps Stopwatch DOM throttle during the 5s hold.
            await stPage.evaluate(() => {
                const ctx = globalThis.SillyTavern?.getContext?.();
                globalThis.__aisHoldTokens = [];
                if (ctx?.eventSource && ctx?.eventTypes?.STREAM_TOKEN_RECEIVED) {
                    const handler = text => {
                        globalThis.__aisHoldTokens.push(String(text || ''));
                    };
                    globalThis.__aisHoldCleanup = () => ctx.eventSource.removeListener(ctx.eventTypes.STREAM_TOKEN_RECEIVED, handler);
                    ctx.eventSource.on(ctx.eventTypes.STREAM_TOKEN_RECEIVED, handler);
                }
            });

            try {
                await submitChatMessage(stPage, '[ais-test:hold]');

                let stoppedViaUiButton = false;
                let streamedTokenBeforeStop = '';
                const deadline = Date.now() + 4500;
                while (Date.now() < deadline) {
                    const tokens = await stPage.evaluate(() => globalThis.__aisHoldTokens || []);
                    const stopVisible = await stPage.locator('#mes_stop').isVisible().catch(() => false);
                    const latestToken = tokens.length > 0 ? tokens[tokens.length - 1] : '';
                    if (stopVisible && latestToken.includes('本地') && !latestToken.includes('响应🙂')) {
                        streamedTokenBeforeStop = latestToken;
                        await stPage.locator('#mes_stop').click();
                        stoppedViaUiButton = true;
                        break;
                    }
                    await sleep(40);
                }
                assert.equal(
                    stoppedViaUiButton,
                    true,
                    'Expected to click ST #mes_stop mid-stream after receiving initial token "本地"',
                );
                await waitForStIdle(stPage);
                const settledText = await stPage.evaluate(prevCount => {
                    const all = [...document.querySelectorAll('#chat .mes')];
                    if (all.length <= prevCount + 1) return '';
                    const last = all[all.length - 1];
                    if (last.getAttribute('is_user') !== 'false') return '';
                    return (last.querySelector('.mes_text')?.innerText || '').trim();
                }, beforeMesCount);
                assert(
                    !settledText.includes('响应🙂'),
                    `Aborted stream should not have received final suffix, got: ${settledText}`,
                );
                return { stoppedViaUiButton, partialText: streamedTokenBeforeStop, settledText };
            } finally {
                await stPage.evaluate(() => {
                    globalThis.__aisHoldCleanup?.();
                    delete globalThis.__aisHoldCleanup;
                    delete globalThis.__aisHoldTokens;
                }).catch(() => {});
            }
        })();

        // Also explicitly verify mid-stream SSE abort via ST's sendOpenAIRequest (exact hold + AbortError)
        const streamCancelCheck = await stPage.evaluate(async () => {
            const { sendOpenAIRequest } = await import('/scripts/openai.js');
            const controller = new AbortController();
            const iter = (await sendOpenAIRequest('normal', [{ role: 'user', content: '[ais-test:hold]' }], controller.signal))();
            const firstChunk = (await iter.next()).value?.text || '';
            controller.abort();
            let abortErrorName = '';
            try {
                await iter.next();
            } catch (err) {
                abortErrorName = err?.name || String(err);
            }
            return { firstChunk, abortErrorName };
        });
        assert.equal(streamCancelCheck.firstChunk, '本地');
        assert.equal(streamCancelCheck.abortErrorName, 'AbortError');

        // Send normal recovery message in ST chat UI after cancel
        const postCancelReply = await sendChatAndWaitForReply(stPage, '流式取消后恢复验证🙂');
        assert(postCancelReply.includes('本地响应🙂'), `Post-cancel chat reply missing expected text, got: ${postCancelReply}`);

        // =====================================================================
        // KILL-WORKER TRANSPARENT LAZY-WAKE TEST (KEY KEEPALIVE PROOF!)
        // =====================================================================
        const initialWorkerPids = findWorkerPidsForParent(stHandle.proc.pid);
        assert.equal(
            initialWorkerPids.length,
            1,
            `Expected exactly 1 child ais-service.exe under ST PID ${stHandle.proc.pid}, found: ${initialWorkerPids.join(', ')}`,
        );
        const killedWorkerPid = initialWorkerPids[0];
        assert.equal(isPidAlive(killedWorkerPid), true, `Worker PID ${killedWorkerPid} was not alive before kill`);

        // Force-kill the worker child process!
        forceKillPid(killedWorkerPid);
        await waitFor(() => !isPidAlive(killedWorkerPid), {
            timeoutMs: 3000,
            intervalMs: 50,
            label: `killed worker PID ${killedWorkerPid} exit`,
        });

        // Wait ~200ms (well under 1000ms auto-recovery backoff) so supervisor registers exit
        // and verify worker is NOT yet respawned and we click ZERO restart buttons!
        await sleep(200);
        const postKillMeta = await (await fetch(`${ST_HOST}/api/plugins/ais-companion/meta`)).json();
        const pidsRightAfterKill = findWorkerPidsForParent(stHandle.proc.pid);
        assert(!pidsRightAfterKill.includes(killedWorkerPid), 'Killed worker PID still listed');
        assert.notEqual(
            postKillMeta.service_state,
            'running',
            `Expected non-running state right after force-kill, got: ${postKillMeta.service_state}`,
        );

        // Immediately send another chat message directly in ST's chat input box (ZERO manual restart!)
        const lazyWakeStartMs = Date.now();
        const lazyWakeReply = await sendChatAndWaitForReply(stPage, '核心被强杀后的透明懒唤醒对话实测！');
        const lazyWakeElapsedMs = Date.now() - lazyWakeStartMs;
        assert(
            lazyWakeReply.includes('本地响应🙂'),
            `Lazy-wake chat reply missing expected text, got: ${lazyWakeReply}`,
        );

        // Verify a BRAND NEW ais-service.exe PID was transparently woken!
        const postWakePids = findWorkerPidsForParent(stHandle.proc.pid);
        assert.equal(
            postWakePids.length,
            1,
            `Expected 1 newly woken ais-service.exe under ST PID ${stHandle.proc.pid}, found: ${postWakePids.join(', ')}`,
        );
        const wokenWorkerPid = postWakePids[0];
        assert.notEqual(
            wokenWorkerPid,
            killedWorkerPid,
            `Expected brand new worker PID different from killed PID ${killedWorkerPid}`,
        );
        assert.equal(isPidAlive(wokenWorkerPid), true, `Woken worker PID ${wokenWorkerPid} is not alive`);

        const postWakeMeta = await (await fetch(`${ST_HOST}/api/plugins/ais-companion/meta`)).json();
        assert.equal(postWakeMeta.service_state, 'running', `Expected running state after lazy wake, got: ${postWakeMeta.service_state}`);

        // Audit ST page plugin/gateway errors (exclude unrelated external aborted routes)
        const pluginOrGatewayHttpErrors = stMonitor.httpErrors.filter(
            e => e.url.includes('/api/plugins/ais-companion') || e.url.startsWith(GATEWAY_ORIGIN),
        );
        assert.equal(
            pluginOrGatewayHttpErrors.length,
            0,
            `ST page had plugin/gateway 4xx/5xx: ${JSON.stringify(pluginOrGatewayHttpErrors)}`,
        );
        assert.equal(
            stMonitor.pageErrors.length,
            0,
            `ST page uncaught pageerror: ${stMonitor.pageErrors.join('; ')}`,
        );

        evidence.phase2_st_extension_and_chat = {
            extension_mode: 'server-plugin',
            console_link_href: consoleHref,
            extension_status_pill: pillText,
            configured_endpoint: `${GATEWAY_ORIGIN}/v1`,
            streaming_enabled: true,
            model_selected: 'ais-offline',
            chat_1_reply: chatReply1,
            mid_stream_cancel: {
                ui_stop_button_clicked: cancelUiAttempt.stoppedViaUiButton,
                ui_partial_text: cancelUiAttempt.partialText,
                ui_settled_text: cancelUiAttempt.settledText,
                openai_stream_first_chunk: streamCancelCheck.firstChunk,
                openai_stream_abort_error: streamCancelCheck.abortErrorName,
                post_cancel_recovery_reply: postCancelReply,
            },
            kill_worker_lazy_wake: {
                killed_worker_pid: killedWorkerPid,
                state_after_kill: postKillMeta.service_state,
                pids_right_after_kill: pidsRightAfterKill.length,
                manual_restart_clicked: false,
                woken_worker_pid: wokenWorkerPid,
                pid_changed: wokenWorkerPid !== killedWorkerPid,
                lazy_wake_reply: lazyWakeReply,
                lazy_wake_roundtrip_ms: lazyWakeElapsedMs,
                state_after_wake: postWakeMeta.service_state,
            },
            st_page_errors: stMonitor.pageErrors.length,
            st_plugin_gateway_http_4xx_5xx: pluginOrGatewayHttpErrors.length,
        };

        stMonitor.setAllowNavigationAbort(true);
        await stContext.close();
        await browser.close();
        browser = null;

        // =====================================================================
        // PHASE 3A — Clean Shutdown & Zero Orphan Processes
        // =====================================================================
        const stPid = stHandle.proc.pid;
        const shutdownStartMs = Date.now();
        await stopChildCleanly(stHandle.proc, 5000);

        await waitFor(
            () => !isPidAlive(wokenWorkerPid) && findWorkerPidsForParent(stPid).length === 0 && findWorkerPidsByExecutable(SERVICE_BIN).length === 0,
            { timeoutMs: 5000, intervalMs: 100, label: 'zero orphan ais-service.exe after ST shutdown' },
        );
        const orphanCleanupMs = Date.now() - shutdownStartMs;
        const remainingOrphans = findWorkerPidsByExecutable(SERVICE_BIN).length;
        assert.equal(remainingOrphans, 0, `Orphan ais-service.exe processes remained after shutdown`);

        // Remove staged plugin BEFORE running standalone regression and verify ST plugins/ restored!
        fs.rmSync(stagedPluginDir, { recursive: true, force: true });
        pluginStaged = false;
        const restoredPluginsEntries = fs.readdirSync(stPluginsDir).sort();
        assert.deepEqual(
            restoredPluginsEntries,
            originalPluginsEntries,
            `ST plugins/ directory not restored to original state! Expected ${JSON.stringify(originalPluginsEntries)}, got ${JSON.stringify(restoredPluginsEntries)}`,
        );

        // =====================================================================
        // PHASE 3B — Standalone Mode Regression (scripts/st-test.cjs + v1.3.0 EXE)
        // =====================================================================
        const standaloneResult = await runStandaloneRegression({
            playwrightNodePath: nodePathDir,
            chromiumPath,
            tmpBase,
        });

        evidence.phase3_shutdown_and_regression = {
            woken_worker_exited_cleanly: true,
            orphan_cleanup_ms: orphanCleanupMs,
            remaining_orphan_ais_service_count: remainingOrphans,
            st_plugins_dir_restored: true,
            standalone_mode_regression: {
                passed: true,
                extension_version: standaloneResult.extension,
                companion_version: standaloneResult.companionVersion,
                engine: standaloneResult.engine,
                configured_through_ui: standaloneResult.configuredThroughUI,
                preserved_other_endpoint: standaloneResult.preservedOtherEndpoint,
                chat_reply: standaloneResult.chunks?.at(-1),
                mid_stream_abort: standaloneResult.aborted,
                recovered_reply: standaloneResult.recovered?.at(-1),
                reconnected_reply: standaloneResult.reconnected,
                tool_parse_count: standaloneResult.stToolParse?.count,
            },
        };

        evidence.passed = true;

        // Sanity-check redacted evidence contains zero secrets or personal path leaks.
        const evidenceJson = JSON.stringify(evidence, null, 2) + '\n';
        assert(!evidenceJson.includes(pairingKey), 'Pairing key leaked into evidence JSON!');
        assert(!evidenceJson.includes(pairingKeyForAudit), 'Audit pairing key leaked into evidence JSON!');
        const username = os.userInfo().username;
        if (username && username.length >= 2) {
            assert(
                !evidenceJson.toLowerCase().includes(`users\\${username.toLowerCase()}`) &&
                    !evidenceJson.toLowerCase().includes(`users/${username.toLowerCase()}`),
                'Personal home directory path leaked into evidence JSON!',
            );
        }

        fs.mkdirSync(path.dirname(EVIDENCE_PATH), { recursive: true });
        fs.writeFileSync(EVIDENCE_PATH, evidenceJson, 'utf8');
        console.log(evidenceJson);
    } finally {
        process.removeListener('SIGINT', cleanupOnSignal);
        process.removeListener('SIGTERM', cleanupOnSignal);
        if (browser) {
            await browser.close().catch(() => {});
        }
        if (stHandle?.proc && stHandle.proc.exitCode === null) {
            await stopChildCleanly(stHandle.proc, 5000).catch(() => {});
        }
        for (const pid of findWorkerPidsByExecutable(SERVICE_BIN)) {
            forceKillPid(pid);
        }
        if (pluginStaged && fs.existsSync(stagedPluginDir)) {
            fs.rmSync(stagedPluginDir, { recursive: true, force: true });
        }
        if (fs.existsSync(tmpBase)) {
            fs.rmSync(tmpBase, { recursive: true, force: true });
        }
    }
}

main().catch(err => {
    console.error('[st-plugin-test] FAILED:', err?.stack || err?.message || err);
    process.exitCode = 1;
});
