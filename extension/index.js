const DEFAULT_PORT = 41891;
const PORT_STORAGE_KEY = 'ais_companion_port';
const VERIFIED_PORT_KEY = 'ais_companion_verified_port';
const CONFIGURED_PORT_KEY = 'ais_companion_configured_port';
let configuredPort = DEFAULT_PORT;
const fallbackModel = 'ais-offline';
const isLoopback = ['127.0.0.1', 'localhost', '[::1]'].includes(location.hostname);

const SVG_NS = 'http://www.w3.org/2000/svg';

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
    try { localStorage.setItem(key, String(port)); } catch { /* ignore */ }
}

function currentEndpoint(port) {
    return 'http://127.0.0.1:' + port;
}

function currentApiURL(port) {
    return currentEndpoint(port) + '/v1';
}

function make(tag, text, parent, className) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text) node.textContent = text;
    if (parent) parent.append(node);
    return node;
}

function createBrandMarkSvg() {
    const svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('viewBox', '0 0 48 48');
    svg.setAttribute('class', 'ais-mb-mark');
    svg.setAttribute('aria-hidden', 'true');
    const specs = [
        ['polygon', { points: '14,4 34,4 44,14 44,34 34,44 14,44 4,34 4,14', fill: 'none', stroke: 'currentColor', 'stroke-width': '2', opacity: '0.7' }],
        ['path', { d: 'M24 39V22 M24 27L14 19V13 M24 27L34 19V13', fill: 'none', stroke: 'currentColor', 'stroke-width': '2.2', 'stroke-linecap': 'square' }],
        ['path', { d: 'M24 22V11', fill: 'none', stroke: '#B39ACB', 'stroke-width': '2.4', 'stroke-linecap': 'square' }],
        ['polygon', { points: '24,18 28,22 24,26 20,22', fill: '#74518F', stroke: '#B39ACB', 'stroke-width': '1.6' }],
        ['circle', { cx: '24', cy: '10', r: '2.6', fill: '#B39ACB' }],
        ['circle', { cx: '14', cy: '12', r: '2.2', fill: 'currentColor' }],
        ['circle', { cx: '34', cy: '12', r: '2.2', fill: 'currentColor' }],
    ];
    for (const [tag, attrs] of specs) {
        const el = document.createElementNS(SVG_NS, tag);
        for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
        svg.append(el);
    }
    return svg;
}

function createChevronSvg() {
    const svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('viewBox', '0 0 16 16');
    svg.setAttribute('class', 'ais-mb-chevron');
    svg.setAttribute('aria-hidden', 'true');
    const poly = document.createElementNS(SVG_NS, 'polyline');
    poly.setAttribute('points', '3.5,6 8,10.5 12.5,6');
    poly.setAttribute('fill', 'none');
    poly.setAttribute('stroke', 'currentColor');
    poly.setAttribute('stroke-width', '1.6');
    svg.append(poly);
    return svg;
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
        return { tone: 'warn', text: '此 ST 版本无法自动配置。请在 API 连接面板手动填写。' };
    }
    const hasSetting = value => typeof value === 'string' ? value.trim() !== '' : value != null;
    const existingUrl = typeof settings.custom_url === 'string' ? settings.custom_url.trim() : '';
    const isExistingAis = [DEFAULT_PORT, readKnownPort(VERIFIED_PORT_KEY), readKnownPort(CONFIGURED_PORT_KEY)]
        .some(known => currentApiURL(known) === existingUrl);
    if ((hasSetting(settings.custom_url) && existingUrl !== apiURL && !isExistingAis) ||
        ['custom_include_headers', 'custom_include_body', 'custom_exclude_body'].some(key => hasSetting(settings[key]))) {
        return { tone: 'warn', text: '当前 Custom 配置已有其他端点或自定义参数。请先保存原配置，再在 API 连接面板手动设置 AIS。' };
    }
    const switching = api.value !== 'openai' || source.value !== 'custom';
    if (keyInput.value || (switching || (url.value.trim() !== apiURL && !isExistingAis)) && keyInput.placeholder !== missingKey) {
        return { tone: 'warn', text: '当前 Custom 栏位已有密钥或正在编辑。请在 API 连接面板核对端点及配对密钥后手动连接。' };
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
        return { tone: 'warn', text: 'ST 未确认全部设置。请在 API 连接面板核对。' };
    }
    rememberPort(CONFIGURED_PORT_KEY, port);
    return { tone: 'ok', text: '已填写本地连接（' + apiURL + '）。请在 API 连接面板粘贴伴侣配对密钥，点击连接后选择真实模型。' };
}

function mount() {
    const settings = document.getElementById('extensions_settings2');
    if (!settings || document.getElementById('ais-companion-settings')) return;
    let port = readSavedPort();

    const panel = make('details', '', settings);
    panel.id = 'ais-companion-settings';

    const summary = make('summary', '', panel);
    const sumLeft = make('span', '', summary, 'ais-mb-sum-left');
    sumLeft.append(createBrandMarkSvg());
    make('span', 'AIS 本地伴侣', sumLeft);

    const sumRight = make('span', '', summary, 'ais-mb-sum-right');
    const pill = make('span', '', sumRight, 'ais-mb-pill');
    pill.dataset.tone = 'idle';
    make('span', '', pill, 'ais-mb-dot');
    const pillLabel = make('span', isLoopback ? '待检测' : '仅本机', pill);
    sumRight.append(createChevronSvg());

    const body = make('div', '', panel, 'ais-mb-body');
    if (!isLoopback) {
        const notice = make('p', '本扩展需要在本机环回地址打开 SillyTavern。远程酒馆无法使用设备上的本地端点。', body, 'ais-mb-status');
        notice.dataset.tone = 'warn';
        return;
    }

    const state = make('p', '尚未检测服务', body, 'ais-mb-status');
    state.setAttribute('role', 'status');
    state.dataset.tone = 'idle';

    function setStatus(text, tone, shortBadge, flash = false) {
        state.textContent = text;
        state.dataset.tone = tone;
        pill.dataset.tone = tone;
        if (shortBadge) pillLabel.textContent = shortBadge;
        if (flash) {
            state.classList.remove('ais-mb-gleam');
            void state.offsetWidth;
            state.classList.add('ais-mb-gleam');
        }
    }

    const endpointBox = make('div', '', body, 'ais-mb-endpoint-box');
    const codeEl = make('code', currentApiURL(port), endpointBox, 'ais-mb-code');

    const portRow = make('div', '', endpointBox, 'ais-mb-port-row');
    const portLabel = make('label', '本地端口', portRow);
    portLabel.htmlFor = 'ais_companion_port_input';
    const portInput = make('input', '', portRow);
    portInput.id = 'ais_companion_port_input';
    portInput.type = 'number';
    portInput.min = '1024';
    portInput.max = '65535';
    portInput.value = String(port);
    const applyPort = make('button', '应用端口', portRow, 'ais-mb-btn--compact');
    applyPort.type = 'button';

    let checkGeneration = 0;
    let activeCheck;

    applyPort.addEventListener('click', () => {
        const input = portInput.value.trim();
        const parsed = /^\d{4,5}$/.test(input) ? Number(input) : NaN;
        if (!Number.isInteger(parsed) || parsed < 1024 || parsed > 65535) {
            setStatus('端口无效：请填写 1024 到 65535 之间的整数。', 'error', '端口无效');
            return;
        }
        checkGeneration++;
        activeCheck?.abort();
        check.disabled = false;
        port = parsed;
        savePort(port);
        codeEl.textContent = currentApiURL(port);
        setStatus('已切换目标端点为 ' + currentApiURL(port) + '，请点击「检测服务」或「配置本地连接」。', 'brand', '已切端口', true);
    });

    const actions = make('div', '', body, 'ais-mb-actions');
    const check = make('button', '检测服务', actions, 'ais-mb-btn--primary');
    check.type = 'button';
    const configure = make('button', '配置本地连接', actions);
    configure.type = 'button';
    const copy = make('button', '复制端点', actions);
    copy.type = 'button';
    const open = make('a', '打开伴侣程序', actions, 'ais-mb-btn');
    open.href = 'ais-companion://open';

    configure.addEventListener('click', () => {
        const res = applyLocalConnection(port);
        setStatus(res.text, res.tone, res.tone === 'ok' ? '已配置' : undefined, true);
    });

    copy.addEventListener('click', async () => {
        try {
            await navigator.clipboard.writeText(currentApiURL(port));
            setStatus('端点已复制', 'ok', undefined, true);
        } catch {
            setStatus('可手动复制上面显示的端点', 'warn');
        }
    });

    make(
        'p',
        '配置当前 ST 的本地 Custom 连接后，在 API 连接面板粘贴伴侣配对密钥并刷新模型。若在伴侣中修改了端口，请在此同步后重新配置。',
        body,
        'ais-mb-hint'
    );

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
                setStatus('本地健康检查失败（HTTP ' + result.status + '）。', 'error', '异常');
                return;
            }
            const health = await result.json().catch(error => {
                if (request.signal.aborted) throw error;
                return null;
            });
            if (generation !== checkGeneration) return;
            if (!health || typeof health !== 'object' || health.service !== 'ais-companion' || health.protocol !== 1 ||
                (health.mode !== 'online' && health.mode !== 'offline-fixture')) {
                setStatus('发现其他服务或版本不匹配', 'error', '不匹配');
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
                not_started: ['伴侣尚未启动。', 'idle', '未启动'],
                starting: ['伴侣正在启动…', 'warn', '启动中'],
                network_recovering: ['伴侣网络恢复中…', 'warn', '恢复中'],
                runtime_recovering: ['伴侣核心恢复中…', 'warn', '恢复中'],
                reauth_required: ['伴侣账户需要重新认证，请回伴侣重新导入。', 'error', '需重登'],
                stopping: ['伴侣正在停止…', 'warn', '停止中'],
                stopped: ['伴侣已停止。', 'idle', '已停止'],
                failed: ['伴侣启动失败，请回伴侣检查诊断。', 'error', '故障'],
                fatal_error: ['伴侣核心发生严重错误，请回伴侣检查诊断。', 'error', '故障'],
            };
            if (Object.prototype.hasOwnProperty.call(lifecycleMessages, health.service_state)) {
                const [msg, tone, badge] = lifecycleMessages[health.service_state];
                setStatus(msg, tone, badge, true);
            } else if (health.mode === 'online' && health.online_models > 0) {
                setStatus(`伴侣已在线就绪（${engine}，共 ${health.online_models} 个真实模型${queueSuffix}）`, 'ok', `${health.online_models} 模型`, true);
            } else if (health.account_state === 'online_ready') {
                setStatus(`伴侣已在线就绪（${engine}，当前可见模型数为 0，请在伴侣检查模型显示设置${queueSuffix}）`, 'warn', '0 可见', true);
            } else if (health.account_state === 'verifying') {
                setStatus(`伴侣已运行（${engine}），正在验证本机 Google 账户…`, 'warn', '验证中');
            } else if (health.account_state === 'expired') {
                setStatus(`伴侣已运行（${engine}），本机账户登录已失效，请回伴侣重新导入。`, 'error', '已失效');
            } else if (health.account_state === 'restricted') {
                setStatus(`伴侣已运行（${engine}），本机账户被 AI Studio 限制访问。`, 'error', '受限');
            } else if (health.account_state === 'rate_limited') {
                setStatus(`伴侣已运行（${engine}），当前账户触发上游临时限流（429），请稍后重试。`, 'warn', '限流');
            } else if (health.account_state === 'network_error') {
                setStatus(`伴侣已运行（${engine}），在线验证网络异常，请在伴侣重试。`, 'warn', '网络异常');
            } else if (health.account_state === 'runtime_error') {
                setStatus(`伴侣已运行（${engine}），核心运行时异常，请回伴侣检查诊断。`, 'error', '运行异常');
            } else {
                setStatus(`伴侣已运行（${engine}，尚未连接在线账户${queueSuffix}）`, 'brand', '离线就绪', true);
            }
        } catch {
            if (generation !== checkGeneration) return;
            setStatus(
                timedOut
                    ? '连接超时。请确认伴侣服务已启动，并检查本地端口与浏览器本地网络权限。'
                    : '伴侣不可达（端口 ' + targetPort + '）。请检查服务、监听端口和浏览器本地网络权限。',
                'idle',
                '不可达'
            );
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
