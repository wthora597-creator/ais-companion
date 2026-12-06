const DEFAULT_PORT = 41891;
const PORT_STORAGE_KEY = 'ais_companion_port';
const VERIFIED_PORT_KEY = 'ais_companion_verified_port';
const CONFIGURED_PORT_KEY = 'ais_companion_configured_port';
let configuredPort = DEFAULT_PORT;
const fallbackModel = 'ais-offline';
const isLoopback = ['127.0.0.1', 'localhost', '[::1]'].includes(location.hostname);

function readSavedPort() {
    try {
        const raw = localStorage.getItem(PORT_STORAGE_KEY);
        const parsed = /^\d{4,5}$/.test(raw || '') ? Number(raw) : NaN;
        if (Number.isInteger(parsed) && parsed >= 1024 && parsed <= 65535) return parsed;
    } catch { /* ignore storage errors */ }
    return DEFAULT_PORT;
}

function savePort(port) {
    try { localStorage.setItem(PORT_STORAGE_KEY, String(port)); } catch { /* ignore */ }
}

function readKnownPort(key) {
    const fallback = key === CONFIGURED_PORT_KEY ? configuredPort : DEFAULT_PORT;
    try {
        const raw = localStorage.getItem(key);
        const value = /^\d{4,5}$/.test(raw || '') ? Number(raw) : fallback;
        if (value >= 1024 && value <= 65535) return value;
    } catch { /* ignore storage errors */ }
    return fallback;
}

function rememberPort(key, port) {
    if (key === CONFIGURED_PORT_KEY) configuredPort = port;
    try { localStorage.setItem(key, String(port)); } catch { /* ignore storage errors */ }
}

function currentEndpoint(port) {
    return 'http://127.0.0.1:' + port;
}

function currentApiURL(port) {
    return currentEndpoint(port) + '/v1';
}

function make(tag, text, parent) {
    const node = document.createElement(tag);
    if (text) node.textContent = text;
    parent.append(node);
    return node;
}

function applyLocalConnection(port) {
    const apiURL = currentApiURL(port);
    const context = globalThis.SillyTavern?.getContext?.();
    const settings = context?.chatCompletionSettings;
    const controls = ['main_api', 'chat_completion_source', 'custom_api_url_text', 'custom_model_id', 'stream_toggle']
        .map(id => document.getElementById(id));
    const [api, source, url, modelInput, stream] = controls;
    const keyInput = document.getElementById('api_key_custom');
    const missingKey = document.getElementById('viewSecrets')?.getAttribute('missing_key_text');
    if (!settings || controls.some(control => !control) || !keyInput || !missingKey ||
        ![...api.options].some(option => option.value === 'openai') ||
        ![...source.options].some(option => option.value === 'custom')) {
        return '此 ST 版本无法自动配置。请在 API 连接面板手动填写。';
    }
    const hasSetting = value => typeof value === 'string' ? value.trim() !== '' : value != null;
    const existingUrl = typeof settings.custom_url === 'string' ? settings.custom_url.trim() : '';
    const isExistingAis = [DEFAULT_PORT, readKnownPort(VERIFIED_PORT_KEY), readKnownPort(CONFIGURED_PORT_KEY)]
        .some(known => currentApiURL(known) === existingUrl);
    if ((hasSetting(settings.custom_url) && existingUrl !== apiURL && !isExistingAis) ||
        ['custom_include_headers', 'custom_include_body', 'custom_exclude_body'].some(key => hasSetting(settings[key]))) {
        return '当前 Custom 配置已有其他端点或自定义参数。请先保存原配置，再在 API 连接面板手动设置 AIS。';
    }
    const switching = api.value !== 'openai' || source.value !== 'custom';
    if (keyInput.value || (switching || (url.value.trim() !== apiURL && !isExistingAis)) && keyInput.placeholder !== missingKey) {
        return '当前 Custom 栏位已有密钥或正在编辑。请在 API 连接面板核对端点及配对密钥后手动连接。';
    }

    // Stage the loopback URL before changing sources. ST may connect as soon as a source changes.
    url.value = apiURL;
    url.dispatchEvent(new Event('input', { bubbles: true }));
    if (source.value !== 'custom') {
        source.value = 'custom';
        source.dispatchEvent(new Event('change', { bubbles: true }));
    }
    if (api.value !== 'openai') {
        api.value = 'openai';
        api.dispatchEvent(new Event('change', { bubbles: true }));
    }
    if (!modelInput.value?.trim()) {
        modelInput.value = fallbackModel;
        modelInput.dispatchEvent(new Event('input', { bubbles: true }));
    }
    stream.checked = true;
    stream.dispatchEvent(new Event('change', { bubbles: true }));
    if (settings.custom_url !== apiURL || settings.chat_completion_source !== 'custom' ||
        !settings.stream_openai || globalThis.SillyTavern.getContext().mainApi !== 'openai') {
        return 'ST 未确认全部设置。请在 API 连接面板核对。';
    }
    rememberPort(CONFIGURED_PORT_KEY, port);
    return '已填写本地连接（' + apiURL + '）。请在 API 连接面板粘贴伴侣配对密钥，点击连接后选择真实模型。';
}

function mount() {
    const settings = document.getElementById('extensions_settings2');
    if (!settings || document.getElementById('ais-companion-settings')) return;
    let port = readSavedPort();

    const panel = make('details', '', settings);
    panel.id = 'ais-companion-settings';
    make('summary', 'AIS 本地伴侣', panel);
    if (!isLoopback) {
        make('p', '本扩展需要在本机环回地址打开 SillyTavern。远程酒馆无法使用设备上的本地端点。', panel);
        return;
    }
    const state = make('p', '尚未检测服务', panel);
    state.setAttribute('role', 'status');
    const check = make('button', '检测服务', panel);
    check.type = 'button';
    const open = make('a', '打开伴侣程序', panel);
    open.href = 'ais-companion://open';
    make('p', '配置当前 ST 的本地 Custom 连接，然后在 API 连接面板粘贴伴侣配对密钥并刷新模型。若在伴侣中修改了监听端口，请在此同步端口后重新配置。', panel);

    const portRow = make('div', '', panel);
    const portLabel = make('label', '本地端口：', portRow);
    portLabel.htmlFor = 'ais_companion_port_input';
    const portInput = make('input', '', portRow);
    portInput.id = 'ais_companion_port_input';
    portInput.type = 'number';
    portInput.min = '1024';
    portInput.max = '65535';
    portInput.value = String(port);
    const applyPort = make('button', '应用端口', portRow);
    applyPort.type = 'button';

    let checkGeneration = 0;
    let activeCheck;
    const codeEl = make('code', currentApiURL(port), panel);
    applyPort.addEventListener('click', () => {
        const input = portInput.value.trim();
        const parsed = /^\d{4,5}$/.test(input) ? Number(input) : NaN;
        if (!Number.isInteger(parsed) || parsed < 1024 || parsed > 65535) {
            state.textContent = '端口无效：请填写 1024 到 65535 之间的整数。';
            return;
        }
        checkGeneration++;
        activeCheck?.abort();
        check.disabled = false;
        port = parsed;
        savePort(port);
        codeEl.textContent = currentApiURL(port);
        state.textContent = '已切换目标端点为 ' + currentApiURL(port) + '，请点击「检测服务」或「配置本地连接」。';
    });

    const configure = make('button', '配置本地连接', panel);
    configure.type = 'button';
    configure.addEventListener('click', () => { state.textContent = applyLocalConnection(port); });
    const copy = make('button', '复制端点', panel);
    copy.type = 'button';
    copy.addEventListener('click', async () => {
        try {
            await navigator.clipboard.writeText(currentApiURL(port));
            state.textContent = '端点已复制';
        } catch {
            state.textContent = '可手动复制上面显示的端点';
        }
    });

    async function detect() {
        const generation = ++checkGeneration;
        const targetPort = port;
        activeCheck?.abort();
        const request = new AbortController();
        activeCheck = request;
        let timedOut = false;
        const timeout = setTimeout(() => {
            timedOut = true;
            request.abort();
        }, 2500);
        check.disabled = true;
        try {
            const result = await fetch(currentEndpoint(targetPort) + '/health', {
                credentials: 'omit', cache: 'no-store', redirect: 'error',
                signal: request.signal,
            });
            if (generation !== checkGeneration) return;
            if (!result.ok) {
                state.textContent = '本地健康检查失败（HTTP ' + result.status + '）。';
                return;
            }
            const health = await result.json().catch(error => {
                if (request.signal.aborted) throw error;
                return null;
            });
            if (generation !== checkGeneration) return;
            if (!health || typeof health !== 'object' || health.service !== 'ais-companion' || health.protocol !== 1 ||
                (health.mode !== 'online' && health.mode !== 'offline-fixture')) {
                state.textContent = '发现其他服务或版本不匹配';
                return;
            }
            rememberPort(VERIFIED_PORT_KEY, targetPort);
            const engine = new Map([
                ['mag-client-spidermonkey-fixture', 'Mag Client + SpiderMonkey'],
                ['mag-receive-fixture', '接收侧夹具'],
            ]).get(health.engine) || '本地伴侣';
            const queueSuffix = typeof health.queue_waiting === 'number' && health.queue_waiting > 0
                ? ` · 排队 ${health.queue_waiting}/${health.queue_capacity ?? 4}`
                : '';
            const lifecycleMessages = {
                not_started: '伴侣尚未启动。',
                starting: '伴侣正在启动…',
                network_recovering: '伴侣网络恢复中…',
                runtime_recovering: '伴侣核心恢复中…',
                reauth_required: '伴侣账户需要重新认证，请回伴侣重新导入。',
                stopping: '伴侣正在停止…',
                stopped: '伴侣已停止。',
                failed: '伴侣启动失败，请回伴侣检查诊断。',
                fatal_error: '伴侣核心发生严重错误，请回伴侣检查诊断。',
            };
            if (Object.prototype.hasOwnProperty.call(lifecycleMessages, health.service_state)) {
                state.textContent = lifecycleMessages[health.service_state];
            } else if (health.mode === 'online' && health.online_models > 0) {
                state.textContent = `伴侣已在线就绪（${engine}，共 ${health.online_models} 个真实模型${queueSuffix}）`;
            } else if (health.account_state === 'online_ready') {
                state.textContent = `伴侣已在线就绪（${engine}，当前可见模型数为 0，请在伴侣检查模型显示设置${queueSuffix}）`;
            } else if (health.account_state === 'verifying') {
                state.textContent = `伴侣已运行（${engine}），正在验证本机 Google 账户…`;
            } else if (health.account_state === 'expired') {
                state.textContent = `伴侣已运行（${engine}），本机账户登录已失效，请回伴侣重新导入。`;
            } else if (health.account_state === 'restricted') {
                state.textContent = `伴侣已运行（${engine}），本机账户被 AI Studio 限制访问。`;
            } else if (health.account_state === 'rate_limited') {
                state.textContent = `伴侣已运行（${engine}），当前账户触发上游临时限流（429），请稍后重试。`;
            } else if (health.account_state === 'network_error') {
                state.textContent = `伴侣已运行（${engine}），在线验证网络异常，请在伴侣重试。`;
            } else if (health.account_state === 'runtime_error') {
                state.textContent = `伴侣已运行（${engine}），核心运行时异常，请回伴侣检查诊断。`;
            } else {
                state.textContent = `伴侣已运行（${engine}，尚未连接在线账户${queueSuffix}）`;
            }
        } catch {
            if (generation !== checkGeneration) return;
            state.textContent = timedOut
                ? '连接超时。请确认伴侣服务已启动，并检查本地端口与浏览器本地网络权限。'
                : '伴侣不可达（端口 ' + targetPort + '）。请检查服务、监听端口和浏览器本地网络权限。';
        } finally {
            clearTimeout(timeout);
            if (generation === checkGeneration) {
                activeCheck = undefined;
                check.disabled = false;
            }
        }
    }
    check.addEventListener('click', detect);
}
if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', mount);
else mount();
