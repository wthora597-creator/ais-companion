const endpoint = 'http://127.0.0.1:41891';
const isLoopback = ['127.0.0.1', 'localhost', '[::1]'].includes(location.hostname);

function make(tag, text, parent) {
    const node = document.createElement(tag);
    if (text) node.textContent = text;
    parent.append(node);
    return node;
}

function mount() {
    const settings = document.getElementById('extensions_settings2');
    if (!settings || document.getElementById('ais-companion-settings')) return;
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
    make('p', '在 API 连接面板选择 Chat Completion → Custom (OpenAI-compatible)，从伴侣程序复制配对密钥，连接后选择 ais-offline。', panel);
    make('code', endpoint + '/v1', panel);
    const copy = make('button', '复制端点', panel);
    copy.type = 'button';
    copy.addEventListener('click', async () => {
        try {
            await navigator.clipboard.writeText(endpoint + '/v1');
            state.textContent = '端点已复制';
        } catch {
            state.textContent = '可手动复制上面显示的端点';
        }
    });
    async function detect() {
        check.disabled = true;
        try {
            const result = await fetch(endpoint + '/health', {
                credentials: 'omit', cache: 'no-store', redirect: 'error',
                signal: AbortSignal.timeout(2500),
            });
            if (!result.ok) throw new Error();
            const health = await result.json();
            if (health.service !== 'ais-companion' || health.protocol !== 1 || health.mode !== 'offline-fixture') {
                state.textContent = '发现其他服务或版本不匹配';
                return;
            }
            state.textContent = '离线伴侣已运行';
        } catch {
            state.textContent = '无法连接，检查伴侣进程、端口和浏览器本地网络权限。';
        } finally {
            check.disabled = false;
        }
    }
    check.addEventListener('click', detect);
}
if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', mount);
else mount();
