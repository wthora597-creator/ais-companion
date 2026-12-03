const DEFAULT_PORT = 41891;
const PORT_STORAGE_KEY = 'ais_companion_port';
const fallbackModel = 'ais-offline';
const isLoopback = ['127.0.0.1', 'localhost', '[::1]'].includes(location.hostname);

function readSavedPort() {
    try {
        const raw = localStorage.getItem(PORT_STORAGE_KEY);
        const parsed = Number.parseInt(raw || '', 10);
        if (Number.isInteger(parsed) && parsed >= 1024 && parsed <= 65535) return parsed;
    } catch { /* ignore storage errors */ }
    return DEFAULT_PORT;
}

function savePort(port) {
    try { localStorage.setItem(PORT_STORAGE_KEY, String(port)); } catch { /* ignore */ }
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

function applyLocalConnection(apiURL) {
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
    const existingUrl = settings.custom_url?.trim() || '';
    const isExistingAis = /^http:\/\/127\.0\.0\.1:\d{4,5}\/v1$/.test(existingUrl);
    if (existingUrl && existingUrl !== apiURL && !isExistingAis ||
        ['custom_include_headers', 'custom_include_body', 'custom_exclude_body'].some(key => settings[key]?.trim())) {
        return '当前 Custom 配置已有其他端点或自定义参数。请先保存原配置，再在 API 连接面板手动设置 AIS。';
    }
    const switching = api.value !== 'openai' || source.value !== 'custom';
    if (keyInput.value || (switching || (url.value !== apiURL && !isExistingAis)) && keyInput.placeholder !== missingKey) {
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
    make('label', '本地端口：', portRow);
    const portInput = make('input', '', portRow);
    portInput.type = 'number';
    portInput.min = '1024';
    portInput.max = '65535';
    portInput.value = String(port);
    portInput.style.width = '90px';
    const applyPort = make('button', '应用端口', portRow);
    applyPort.type = 'button';

    const codeEl = make('code', currentApiURL(port), panel);
    applyPort.addEventListener('click', () => {
        const parsed = Number.parseInt(portInput.value.trim(), 10);
        if (!Number.isInteger(parsed) || parsed < 1024 || parsed > 65535) {
            state.textContent = '端口无效：请填写 1024 到 65535 之间的整数。';
            return;
        }
        port = parsed;
        savePort(port);
        codeEl.textContent = currentApiURL(port);
        state.textContent = '已切换目标端点为 ' + currentApiURL(port) + '，请点击「检测服务」或「配置本地连接」。';
    });

    const configure = make('button', '配置本地连接', panel);
    configure.type = 'button';
    configure.addEventListener('click', () => { state.textContent = applyLocalConnection(currentApiURL(port)); });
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
        check.disabled = true;
        try {
            const result = await fetch(currentEndpoint(port) + '/health', {
                credentials: 'omit', cache: 'no-store', redirect: 'error',
                signal: AbortSignal.timeout(2500),
            });
            if (!result.ok) {
                state.textContent = '本地健康检查失败（HTTP ' + result.status + '）。';
                return;
            }
            const health = await result.json();
            if (health.service !== 'ais-companion' || health.protocol !== 1 ||
                (health.mode !== 'online' && health.mode !== 'offline-fixture')) {
                state.textContent = '发现其他服务或版本不匹配';
                return;
            }
            const engine = {
                'mag-client-spidermonkey-fixture': 'Mag Client + SpiderMonkey',
                'mag-receive-fixture': '接收侧夹具',
            }[health.engine] || '本地伴侣';
            const queueSuffix = typeof health.queue_waiting === 'number' && health.queue_waiting > 0
                ? ` · 排队 ${health.queue_waiting}/${health.queue_capacity || 4}`
                : '';
            if (health.mode === 'online' && health.online_models > 0) {
                state.textContent = `伴侣已在线就绪（${engine}，共 ${health.online_models} 个真实模型${queueSuffix}）`;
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
        } catch (error) {
            state.textContent = error.name === 'TimeoutError'
                ? '连接超时。请确认伴侣服务已启动，并检查本地端口与浏览器本地网络权限。'
                : '伴侣不可达（端口 ' + port + '）。请检查服务、监听端口和浏览器本地网络权限。';
        } finally {
            check.disabled = false;
        }
    }
    check.addEventListener('click', detect);
}
if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', mount);
else mount();
