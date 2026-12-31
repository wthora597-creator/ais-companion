import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import http from 'node:http';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const REPO_ROOT = path.resolve(__dirname, '..', '..');
const EXTENSION_DIR = path.join(REPO_ROOT, 'extension');
const EXTENSION_JS_PATH = path.join(EXTENSION_DIR, 'index.js');
const EXTENSION_CSS_PATH = path.join(EXTENSION_DIR, 'style.css');
const EXTENSION_MANIFEST_PATH = path.join(EXTENSION_DIR, 'manifest.json');

class FakeEvent {
  constructor(type, init = {}) {
    this.type = String(type);
    this.bubbles = Boolean(init.bubbles);
    this.defaultPrevented = false;
    this.target = null;
    this.currentTarget = null;
  }

  preventDefault() {
    this.defaultPrevented = true;
  }
}

function camelToKebab(name) {
  return String(name).replace(/[A-Z]/g, (m) => `-${m.toLowerCase()}`);
}

function kebabToCamel(name) {
  return String(name).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
}

function matchesSimpleSelector(el, selector) {
  const sel = selector.trim();
  if (!sel) return false;

  // Support comma-separated selectors
  if (sel.includes(',')) {
    return sel.split(',').some((part) => matchesSimpleSelector(el, part));
  }

  // Support simple compound selectors like tag#id.cls[attr="val"]
  let rest = sel;
  const tagMatch = rest.match(/^[a-zA-Z][a-zA-Z0-9-]*/);
  if (tagMatch) {
    if (el.tagName.toLowerCase() !== tagMatch[0].toLowerCase()) return false;
    rest = rest.slice(tagMatch[0].length);
  }

  while (rest.length > 0) {
    if (rest.startsWith('#')) {
      const m = rest.match(/^#([a-zA-Z0-9_-]+)/);
      if (!m) return false;
      if (el.id !== m[1]) return false;
      rest = rest.slice(m[0].length);
    } else if (rest.startsWith('.')) {
      const m = rest.match(/^\.([a-zA-Z0-9_-]+)/);
      if (!m) return false;
      if (!el.classList.contains(m[1])) return false;
      rest = rest.slice(m[0].length);
    } else if (rest.startsWith('[')) {
      const m = rest.match(/^\[([a-zA-Z0-9_-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/);
      if (!m) return false;
      const attrName = m[1];
      const expected = m[2] ?? m[3] ?? m[4];
      if (!el.hasAttribute(attrName)) return false;
      if (expected !== undefined && el.getAttribute(attrName) !== expected) return false;
      rest = rest.slice(m[0].length);
    } else {
      return false;
    }
  }
  return true;
}

class FakeElement {
  constructor(tagName, ownerDocument) {
    this.tagName = String(tagName).toUpperCase();
    this.nodeName = this.tagName;
    this.ownerDocument = ownerDocument;
    this.parentNode = null;
    this.children = [];
    this._text = '';
    this._attributes = new Map();
    this._listeners = new Map();
    this.style = {};
    this.value = '';
    this.checked = false;
    this.disabled = false;
    this.placeholder = '';
    this.options = [];
    this._selected = false;

    const el = this;
    this.classList = {
      add(...tokens) {
        const set = new Set(el.className.split(/\s+/).filter(Boolean));
        for (const t of tokens) {
          if (t) set.add(String(t));
        }
        el.className = Array.from(set).join(' ');
      },
      remove(...tokens) {
        const set = new Set(el.className.split(/\s+/).filter(Boolean));
        for (const t of tokens) {
          set.delete(String(t));
        }
        el.className = Array.from(set).join(' ');
      },
      contains(token) {
        return el.className.split(/\s+/).filter(Boolean).includes(String(token));
      },
      toggle(token, force) {
        if (force === true) {
          this.add(token);
          return true;
        }
        if (force === false) {
          this.remove(token);
          return false;
        }
        if (this.contains(token)) {
          this.remove(token);
          return false;
        }
        this.add(token);
        return true;
      },
    };

    this.dataset = new Proxy(
      {},
      {
        get(_target, prop) {
          if (typeof prop !== 'string') return undefined;
          return el._attributes.get(`data-${camelToKebab(prop)}`);
        },
        set(_target, prop, value) {
          if (typeof prop !== 'string') return false;
          el._attributes.set(`data-${camelToKebab(prop)}`, String(value));
          return true;
        },
        deleteProperty(_target, prop) {
          if (typeof prop !== 'string') return false;
          el._attributes.delete(`data-${camelToKebab(prop)}`);
          return true;
        },
        has(_target, prop) {
          if (typeof prop !== 'string') return false;
          return el._attributes.has(`data-${camelToKebab(prop)}`);
        },
        ownKeys() {
          const keys = [];
          for (const k of el._attributes.keys()) {
            if (k.startsWith('data-')) keys.push(kebabToCamel(k.slice(5)));
          }
          return keys;
        },
        getOwnPropertyDescriptor(_target, prop) {
          if (typeof prop !== 'string') return undefined;
          const attr = `data-${camelToKebab(prop)}`;
          if (!el._attributes.has(attr)) return undefined;
          return { enumerable: true, configurable: true, value: el._attributes.get(attr) };
        },
      },
    );
  }

  get id() {
    return this._attributes.get('id') || '';
  }
  set id(v) {
    this._attributes.set('id', String(v));
  }

  get className() {
    return this._attributes.get('class') || '';
  }
  set className(v) {
    this._attributes.set('class', String(v));
  }

  get href() {
    return this._attributes.get('href') || '';
  }
  set href(v) {
    this._attributes.set('href', String(v));
  }

  get target() {
    return this._attributes.get('target') || '';
  }
  set target(v) {
    this._attributes.set('target', String(v));
  }

  get rel() {
    return this._attributes.get('rel') || '';
  }
  set rel(v) {
    this._attributes.set('rel', String(v));
  }

  get type() {
    return this._attributes.get('type') || '';
  }
  set type(v) {
    this._attributes.set('type', String(v));
  }

  get htmlFor() {
    return this._attributes.get('for') || '';
  }
  set htmlFor(v) {
    this._attributes.set('for', String(v));
  }

  get min() {
    return this._attributes.get('min') || '';
  }
  set min(v) {
    this._attributes.set('min', String(v));
  }

  get max() {
    return this._attributes.get('max') || '';
  }
  set max(v) {
    this._attributes.set('max', String(v));
  }

  get offsetWidth() {
    return 0;
  }

  get textContent() {
    if (this.children.length === 0) return this._text;
    return this._text + this.children.map((c) => c.textContent).join('');
  }
  set textContent(v) {
    for (const c of this.children) c.parentNode = null;
    this.children = [];
    this._text = v == null ? '' : String(v);
  }

  setAttribute(name, value) {
    const key = String(name);
    this._attributes.set(key, String(value));
  }

  getAttribute(name) {
    const key = String(name);
    return this._attributes.has(key) ? this._attributes.get(key) : null;
  }

  hasAttribute(name) {
    return this._attributes.has(String(name));
  }

  removeAttribute(name) {
    this._attributes.delete(String(name));
  }

  appendChild(node) {
    if (node.parentNode) node.remove();
    node.parentNode = this;
    this.children.push(node);
    if (this.tagName === 'SELECT' && node.tagName === 'OPTION') {
      this.options.push(node);
    }
    return node;
  }

  append(...nodes) {
    for (const node of nodes) {
      if (typeof node === 'string') {
        this._text += node;
      } else if (node && typeof node === 'object') {
        this.appendChild(node);
      }
    }
  }

  replaceChildren(...nodes) {
    for (const c of this.children) c.parentNode = null;
    this.children = [];
    this._text = '';
    this.append(...nodes);
  }

  remove() {
    if (!this.parentNode) return;
    const idx = this.parentNode.children.indexOf(this);
    if (idx >= 0) this.parentNode.children.splice(idx, 1);
    this.parentNode = null;
  }

  focus() {
    if (this.ownerDocument) this.ownerDocument.activeElement = this;
  }

  select() {
    this._selected = true;
    if (this.ownerDocument) this.ownerDocument._selectedElement = this;
  }

  setSelectionRange() {
    this._selected = true;
    if (this.ownerDocument) this.ownerDocument._selectedElement = this;
  }

  addEventListener(type, listener) {
    const key = String(type);
    if (!this._listeners.has(key)) this._listeners.set(key, []);
    this._listeners.get(key).push(listener);
  }

  removeEventListener(type, listener) {
    const list = this._listeners.get(String(type));
    if (!list) return;
    const idx = list.indexOf(listener);
    if (idx >= 0) list.splice(idx, 1);
  }

  dispatchEvent(event) {
    if (!event.target) event.target = this;
    let node = this;
    while (node) {
      event.currentTarget = node;
      const list = node._listeners.get(event.type);
      if (list) {
        for (const fn of [...list]) {
          fn.call(node, event);
        }
      }
      if (!event.bubbles) break;
      node = node.parentNode;
    }
    return !event.defaultPrevented;
  }

  click() {
    if (this.disabled) return;
    this.dispatchEvent(new FakeEvent('click', { bubbles: true }));
  }

  querySelectorAll(selector) {
    const matches = [];
    const walk = (node) => {
      for (const child of node.children) {
        if (matchesSimpleSelector(child, selector)) matches.push(child);
        walk(child);
      }
    };
    walk(this);
    return matches;
  }

  querySelector(selector) {
    return this.querySelectorAll(selector)[0] || null;
  }
}

class FakeDocument {
  constructor() {
    this.readyState = 'complete';
    this.body = new FakeElement('body', this);
    this.activeElement = null;
    this._selectedElement = null;
    this._listeners = new Map();
    this.execCommandCalls = [];
    this.execCommandHandler = null;
  }

  createElement(tag) {
    return new FakeElement(tag, this);
  }

  createElementNS(_ns, tag) {
    return new FakeElement(tag, this);
  }

  getElementById(id) {
    const target = String(id);
    const walk = (node) => {
      if (node.id === target) return node;
      for (const child of node.children) {
        const hit = walk(child);
        if (hit) return hit;
      }
      return null;
    };
    return walk(this.body);
  }

  querySelector(selector) {
    return this.body.querySelector(selector);
  }

  querySelectorAll(selector) {
    return this.body.querySelectorAll(selector);
  }

  addEventListener(type, fn) {
    const key = String(type);
    if (!this._listeners.has(key)) this._listeners.set(key, []);
    this._listeners.get(key).push(fn);
  }

  execCommand(command) {
    const selectedValue = this._selectedElement?.value ?? '';
    this.execCommandCalls.push({ command, selectedValue });
    if (typeof this.execCommandHandler === 'function') {
      return Boolean(this.execCommandHandler(command, selectedValue));
    }
    return command === 'copy' && selectedValue.length > 0;
  }
}

function createFakeStorage() {
  const store = new Map();
  return {
    getItem(k) {
      return store.has(String(k)) ? store.get(String(k)) : null;
    },
    setItem(k, v) {
      store.set(String(k), String(v));
    },
    removeItem(k) {
      store.delete(String(k));
    },
    clear() {
      store.clear();
    },
  };
}

async function startHttpServer(handler) {
  const server = http.createServer(handler);
  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', resolve);
  });
  const addr = server.address();
  const port = typeof addr === 'object' && addr ? addr.port : 0;
  return {
    server,
    port,
    origin: `http://127.0.0.1:${port}`,
    close: () =>
      new Promise((resolve) => {
        server.closeAllConnections?.();
        server.close(() => resolve());
      }),
  };
}

function readJsonRequest(req) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      try {
        resolve(JSON.parse(Buffer.concat(chunks).toString('utf8')));
      } catch (err) {
        reject(err);
      }
    });
    req.on('error', reject);
  });
}

async function waitFor(predicate, { timeoutMs = 2500, intervalMs = 15, label = 'condition' } = {}) {
  const deadline = Date.now() + timeoutMs;
  let lastError = null;
  while (Date.now() < deadline) {
    try {
      const value = predicate();
      if (value) return value;
      lastError = null;
    } catch (err) {
      lastError = err;
    }
    await new Promise((r) => setTimeout(r, intervalMs));
  }
  if (lastError) throw lastError;
  throw new Error(`Timed out after ${timeoutMs}ms waiting for ${label}`);
}

async function loadExtensionSandbox({
  stOrigin,
  hostname = '127.0.0.1',
  csrfToken = 'st-csrf-token-test-001',
  initialSettings = {},
  initialMainApi = 'openai',
  initialCustomSource = 'openai',
  initialApiKeyValue = '',
  initialApiKeyPlaceholder = 'No key set',
  missingKeyText = 'No key set',
  clipboardMode = 'async', // 'async' | 'reject' | 'unavailable'
} = {}) {
  const doc = new FakeDocument();
  const extContainer = doc.createElement('div');
  extContainer.id = 'extensions_settings2';
  doc.body.appendChild(extContainer);

  const chatCompletionSettings = {
    custom_url: '',
    chat_completion_source: initialCustomSource,
    stream_openai: false,
    custom_include_headers: '',
    custom_include_body: '',
    custom_exclude_body: '',
    ...initialSettings,
  };

  const stContext = {
    mainApi: initialMainApi,
    chatCompletionSettings,
    getRequestHeaders() {
      return {
        'Content-Type': 'application/json',
        'X-CSRF-Token': csrfToken,
      };
    },
  };

  const mainApiSelect = doc.createElement('select');
  mainApiSelect.id = 'main_api';
  for (const val of ['openai', 'textgenerationwebui']) {
    const opt = doc.createElement('option');
    opt.value = val;
    mainApiSelect.appendChild(opt);
  }
  mainApiSelect.value = initialMainApi;
  mainApiSelect.addEventListener('change', () => {
    stContext.mainApi = mainApiSelect.value;
  });
  doc.body.appendChild(mainApiSelect);

  const sourceSelect = doc.createElement('select');
  sourceSelect.id = 'chat_completion_source';
  for (const val of ['openai', 'custom']) {
    const opt = doc.createElement('option');
    opt.value = val;
    sourceSelect.appendChild(opt);
  }
  sourceSelect.value = initialCustomSource;
  sourceSelect.addEventListener('change', () => {
    chatCompletionSettings.chat_completion_source = sourceSelect.value;
  });
  doc.body.appendChild(sourceSelect);

  const customUrlInput = doc.createElement('input');
  customUrlInput.id = 'custom_api_url_text';
  customUrlInput.value = chatCompletionSettings.custom_url || '';
  customUrlInput.addEventListener('input', () => {
    chatCompletionSettings.custom_url = customUrlInput.value;
  });
  doc.body.appendChild(customUrlInput);

  const customModelInput = doc.createElement('input');
  customModelInput.id = 'custom_model_id';
  customModelInput.value = '';
  doc.body.appendChild(customModelInput);

  const streamToggle = doc.createElement('input');
  streamToggle.id = 'stream_toggle';
  streamToggle.type = 'checkbox';
  streamToggle.checked = Boolean(chatCompletionSettings.stream_openai);
  streamToggle.addEventListener('change', () => {
    chatCompletionSettings.stream_openai = Boolean(streamToggle.checked);
  });
  doc.body.appendChild(streamToggle);

  const apiKeyInput = doc.createElement('input');
  apiKeyInput.id = 'api_key_custom';
  apiKeyInput.value = initialApiKeyValue;
  apiKeyInput.placeholder = initialApiKeyPlaceholder;
  doc.body.appendChild(apiKeyInput);

  const viewSecrets = doc.createElement('button');
  viewSecrets.id = 'viewSecrets';
  viewSecrets.setAttribute('missing_key_text', missingKeyText);
  doc.body.appendChild(viewSecrets);

  const clipboardWrites = [];
  const fakeNavigator = {};
  if (clipboardMode === 'async') {
    fakeNavigator.clipboard = {
      async writeText(text) {
        clipboardWrites.push(String(text));
      },
    };
  } else if (clipboardMode === 'reject') {
    fakeNavigator.clipboard = {
      async writeText() {
        throw new Error('Clipboard write blocked on insecure origin');
      },
    };
  }

  const fetchLog = [];
  const sandboxFetch = (input, init = {}) => {
    const rawUrl = String(input);
    const resolved = rawUrl.startsWith('/') ? `${stOrigin}${rawUrl}` : rawUrl;
    fetchLog.push({ rawUrl, resolved, method: (init.method || 'GET').toUpperCase(), init });
    return globalThis.fetch(resolved, init);
  };

  const sandbox = {
    document: doc,
    location: {
      hostname,
      origin: `http://${hostname}:8000`,
      href: `http://${hostname}:8000/`,
      pathname: '/',
    },
    localStorage: createFakeStorage(),
    navigator: fakeNavigator,
    SillyTavern: {
      getContext: () => stContext,
    },
    fetch: sandboxFetch,
    Event: FakeEvent,
    AbortController,
    AbortSignal,
    URL,
    Headers,
    setTimeout,
    clearTimeout,
    console,
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;

  const initialSandboxKeys = new Set(Object.keys(sandbox));
  const code = await fs.readFile(EXTENSION_JS_PATH, 'utf8');
  const context = vm.createContext(sandbox);
  vm.runInContext(code, context, { filename: 'extension/index.js' });

  const addedGlobalKeys = Object.keys(sandbox).filter((k) => !initialSandboxKeys.has(k));

  return {
    doc,
    sandbox,
    stContext,
    clipboardWrites,
    fetchLog,
    addedGlobalKeys,
    findButton(panel, label) {
      return panel.querySelectorAll('button').find((b) => b.textContent.trim() === label) || null;
    },
    findLink(panel, label) {
      return panel.querySelectorAll('a').find((a) => a.textContent.trim() === label) || null;
    },
    getStatus(panel) {
      return panel.querySelector('[role="status"]');
    },
    getPill(panel) {
      return panel.querySelector('.ais-mb-pill');
    },
  };
}

test('Managed Mode on non-loopback LAN hostname: probe /meta, start/stop RPC with CSRF, configure ST, secure clipboard copy (both async & execCommand fallback)', async (t) => {
  let metaState = {
    ok: true,
    service: 'ais-companion-plugin',
    protocol: 1,
    version: '1.2.0',
    host_mode: 'st-server-plugin',
    platform_id: 'linux-arm64',
    os_label: 'Linux (arm64)',
    is_termux: false,
    listen_port: 41905,
    base_url: 'http://127.0.0.1:41905/v1',
    gateway_listening: true,
    service_state: 'stopped',
    sleeping: false,
    engine_installed: true,
    engine_status: { state: 'installed', installed: true },
    account_state: 'saved',
    online_models: 0,
    wakelock_supported: false,
    ui_path: '/api/plugins/ais-companion/ui',
  };

  const pairingSecret = 'ais-pairing-secret-DO-NOT-EXPOSE-9876543210';
  const rpcCalls = [];
  const metaHeadersSeen = [];

  const mockSt = await startHttpServer(async (req, res) => {
    if (req.method === 'GET' && req.url === '/api/plugins/ais-companion/meta') {
      metaHeadersSeen.push({ ...req.headers });
      res.writeHead(200, { 'Content-Type': 'application/json; charset=utf-8' });
      res.end(JSON.stringify(metaState));
      return;
    }
    if (req.method === 'POST' && req.url === '/api/plugins/ais-companion/rpc') {
      const body = await readJsonRequest(req);
      rpcCalls.push({ headers: { ...req.headers }, body });

      if (body.action === 'service.start') {
        metaState = {
          ...metaState,
          service_state: 'running',
          sleeping: false,
          account_state: 'online_ready',
          online_models: 4,
        };
        res.writeHead(200, { 'Content-Type': 'application/json; charset=utf-8' });
        res.end(JSON.stringify({ ok: true, result: { state: 'running', listen_port: metaState.listen_port } }));
        return;
      }
      if (body.action === 'service.stop') {
        metaState = {
          ...metaState,
          service_state: 'stopped',
          sleeping: false,
          online_models: 0,
        };
        res.writeHead(200, { 'Content-Type': 'application/json; charset=utf-8' });
        res.end(JSON.stringify({ ok: true, result: { state: 'stopped' } }));
        return;
      }
      if (body.action === 'pairing.get') {
        res.writeHead(200, { 'Content-Type': 'application/json; charset=utf-8' });
        res.end(JSON.stringify({ ok: true, result: { key: pairingSecret } }));
        return;
      }
    }
    res.writeHead(404, { 'Content-Type': 'application/json; charset=utf-8' });
    res.end(JSON.stringify({ ok: false, error: 'not found' }));
  });
  t.after(() => mockSt.close());

  const env = await loadExtensionSandbox({
    stOrigin: mockSt.origin,
    hostname: '192.168.1.50',
    csrfToken: 'csrf-lan-token-777',
    clipboardMode: 'async',
  });

  // Zero global window pollution
  assert.deepEqual(env.addedGlobalKeys, [], `Extension must not pollute global window: ${env.addedGlobalKeys.join(', ')}`);

  const panel = env.doc.getElementById('ais-companion-settings');
  assert.ok(panel, 'Panel #ais-companion-settings must mount immediately');

  // Wait for /meta probe to switch into Managed Plugin Mode
  await waitFor(() => panel.dataset.mode === 'server-plugin', { label: 'managed server-plugin mode' });

  // Verify /meta used ST request headers (X-CSRF-Token) and stripped Content-Type on bodyless GET
  assert.equal(metaHeadersSeen[0]['x-csrf-token'], 'csrf-lan-token-777');
  assert.equal(metaHeadersSeen[0]['content-type'], undefined, 'Bodyless GET /meta must not send Content-Type');

  // Must NOT show loopback-only block on non-loopback LAN IP
  assert.doesNotMatch(panel.textContent, /本机环回地址|仅本机/);

  // Console link, platform strip, endpoint with plugin listen_port
  const consoleLink = env.findLink(panel, '打开管理界面');
  assert.ok(consoleLink, 'Must render 「打开管理界面」 link');
  assert.equal(consoleLink.href, '/api/plugins/ais-companion/ui');
  assert.equal(consoleLink.target, '_blank');
  assert.match(consoleLink.rel, /noopener/);
  assert.match(consoleLink.rel, /noreferrer/);

  assert.match(panel.textContent, /插件模式 · linux-arm64/);
  assert.match(panel.textContent, /http:\/\/127\.0\.0\.1:41905\/v1/);
  assert.match(env.getPill(panel).textContent, /已停止/);

  // Click 「启动服务」 -> POST /rpc with X-CSRF-Token & { action: 'service.start' }
  const startBtn = env.findButton(panel, '启动服务');
  assert.ok(startBtn, 'Must render 「启动服务」 when stopped');
  startBtn.click();

  await waitFor(() => rpcCalls.some((c) => c.body.action === 'service.start') && env.getPill(panel).textContent.includes('4 模型'), {
    label: 'service.start RPC and /meta refresh',
  });

  const startCall = rpcCalls.find((c) => c.body.action === 'service.start');
  assert.equal(startCall.headers['x-csrf-token'], 'csrf-lan-token-777');
  assert.match(startCall.headers['content-type'], /application\/json/i);
  assert.equal(startCall.body.action, 'service.start');
  assert.match(env.getPill(panel).textContent, /运行中 \/ 4 模型/);
  const stopBtn = env.findButton(panel, '停止服务');
  assert.ok(stopBtn, 'Toggle button should switch to 「停止服务」 while running');

  // Click 「停止服务」 -> POST /rpc with X-CSRF-Token & { action: 'service.stop' }
  stopBtn.click();
  await waitFor(() => rpcCalls.some((c) => c.body.action === 'service.stop') && env.getPill(panel).textContent.includes('已停止'), {
    label: 'service.stop RPC and /meta refresh',
  });
  const stopCall = rpcCalls.find((c) => c.body.action === 'service.stop');
  assert.equal(stopCall.headers['x-csrf-token'], 'csrf-lan-token-777');
  assert.equal(stopCall.body.action, 'service.stop');
  assert.ok(env.findButton(panel, '启动服务'), 'Toggle button should switch back to 「启动服务」 after stop');

  // Click 「一键填入连接」 -> updates ST controls to plugin listen_port (41905) and enables streaming
  const configBtn = env.findButton(panel, '一键填入连接');
  assert.ok(configBtn, 'Must render 「一键填入连接」');
  configBtn.click();

  assert.equal(env.doc.getElementById('custom_api_url_text').value, 'http://127.0.0.1:41905/v1');
  assert.equal(env.doc.getElementById('chat_completion_source').value, 'custom');
  assert.equal(env.doc.getElementById('main_api').value, 'openai');
  assert.equal(env.doc.getElementById('stream_toggle').checked, true);
  assert.equal(env.stContext.chatCompletionSettings.custom_url, 'http://127.0.0.1:41905/v1');
  assert.equal(env.stContext.chatCompletionSettings.stream_openai, true);
  assert.match(env.getStatus(panel).textContent, /已填写本地连接/);

  // Click 「复制密钥」 -> calls pairing.get, copies to clipboard, NEVER displays secret in DOM
  const copyKeyBtn = env.findButton(panel, '复制密钥');
  assert.ok(copyKeyBtn, 'Must render 「复制密钥」');
  copyKeyBtn.click();

  await waitFor(() => env.clipboardWrites.includes(pairingSecret), { label: 'pairing key copied to clipboard' });
  const pairingCall = rpcCalls.find((c) => c.body.action === 'pairing.get');
  assert.equal(pairingCall.headers['x-csrf-token'], 'csrf-lan-token-777');
  assert.ok(!panel.textContent.includes(pairingSecret), 'Pairing key plaintext must NEVER appear in panel DOM');
  assert.ok(!env.getStatus(panel).textContent.includes(pairingSecret), 'Pairing key plaintext must NEVER appear in status');
  assert.match(env.getStatus(panel).textContent, /密钥/);

  // Click 「复制地址」 -> copies endpoint URL
  const copyEndpointBtn = env.findButton(panel, '复制地址');
  assert.ok(copyEndpointBtn, 'Must render 「复制地址」');
  copyEndpointBtn.click();
  await waitFor(() => env.clipboardWrites.includes('http://127.0.0.1:41905/v1'), { label: 'endpoint copied' });

  // Click 「刷新状态」 after port changes & worker enters idle sleep -> updates endpoint & pill
  metaState = {
    ...metaState,
    listen_port: 41911,
    base_url: 'http://127.0.0.1:41911/v1',
    sleeping: true,
    service_state: 'stopped',
    online_models: 0,
  };
  const detectBtn = env.findButton(panel, '刷新状态');
  assert.ok(detectBtn, 'Must render 「刷新状态」');
  detectBtn.click();

  await waitFor(() => panel.textContent.includes('http://127.0.0.1:41911/v1') && env.getPill(panel).textContent.includes('休眠中'), {
    label: 'detect refreshes /meta port and sleeping pill',
  });

  // Also test non-HTTPS LAN fallback (navigator.clipboard unavailable -> textarea + execCommand('copy'))
  const fallbackEnv = await loadExtensionSandbox({
    stOrigin: mockSt.origin,
    hostname: '192.168.1.50',
    csrfToken: 'csrf-lan-fallback',
    clipboardMode: 'unavailable',
  });
  const fallbackPanel = fallbackEnv.doc.getElementById('ais-companion-settings');
  await waitFor(() => fallbackPanel.dataset.mode === 'server-plugin', { label: 'fallback env managed mode' });

  fallbackEnv.findButton(fallbackPanel, '复制密钥').click();
  await waitFor(() => fallbackEnv.doc.execCommandCalls.some((c) => c.command === 'copy'), {
    label: 'execCommand copy fallback invoked',
  });
  assert.equal(fallbackEnv.doc.execCommandCalls[0].selectedValue, pairingSecret);
  assert.equal(fallbackEnv.doc.querySelectorAll('textarea').length, 0, 'Temporary textarea must be removed after copy');
  assert.ok(!fallbackPanel.textContent.includes(pairingSecret), 'Secret must never remain in DOM after fallback copy');

  // Test navigator.clipboard.writeText rejection -> falls back to execCommand('copy')
  const rejectEnv = await loadExtensionSandbox({
    stOrigin: mockSt.origin,
    hostname: '192.168.1.50',
    csrfToken: 'csrf-lan-reject',
    clipboardMode: 'reject',
  });
  const rejectPanel = rejectEnv.doc.getElementById('ais-companion-settings');
  await waitFor(() => rejectPanel.dataset.mode === 'server-plugin', { label: 'reject env managed mode' });

  rejectEnv.findButton(rejectPanel, '复制密钥').click();
  await waitFor(() => rejectEnv.doc.execCommandCalls.some((c) => c.command === 'copy'), {
    label: 'rejected clipboard falls back to execCommand copy',
  });
  assert.equal(rejectEnv.doc.execCommandCalls[0].selectedValue, pairingSecret);
  assert.equal(rejectEnv.doc.querySelectorAll('textarea').length, 0, 'Temporary textarea must be removed after reject fallback');
  assert.equal(rejectEnv.getStatus(rejectPanel).dataset.tone, 'ok');
  assert.ok(!rejectPanel.textContent.includes(pairingSecret), 'Secret must never appear in DOM after reject fallback');

  // Test both clipboard.writeText rejecting AND execCommand returning false -> warns safely without leaking secret
  rejectEnv.doc.execCommandHandler = () => false;
  rejectEnv.findButton(rejectPanel, '复制密钥').click();
  await waitFor(() => rejectEnv.getStatus(rejectPanel).dataset.tone === 'warn', {
    label: 'failed execCommand renders warning status',
  });
  assert.match(rejectEnv.getStatus(rejectPanel).textContent, /打开管理界面/);
  assert.equal(rejectEnv.doc.querySelectorAll('textarea').length, 0, 'Temporary textarea must be removed even when copy fails');
  assert.ok(!rejectPanel.textContent.includes(pairingSecret), 'Secret must NEVER leak in DOM when all clipboard APIs fail');
});

test('Managed Mode missing engine: invokes service.start RPC for disk rescan, handles engine_not_installed, and starts immediately once installed without reload', async (t) => {
  let engineInstalled = false;
  let running = false;
  const rpcCalls = [];
  const mockSt = await startHttpServer(async (req, res) => {
    if (req.method === 'GET' && req.url === '/api/plugins/ais-companion/meta') {
      res.writeHead(200, { 'Content-Type': 'application/json; charset=utf-8' });
      res.end(
        JSON.stringify({
          ok: true,
          service: 'ais-companion-plugin',
          protocol: 1,
          version: '1.2.0',
          host_mode: 'st-server-plugin',
          platform_id: 'android-arm64',
          os_label: 'Android Termux (arm64)',
          is_termux: true,
          listen_port: 41891,
          base_url: 'http://127.0.0.1:41891/v1',
          gateway_listening: true,
          service_state: running ? 'running' : 'not_started',
          sleeping: false,
          engine_installed: engineInstalled,
          engine_status: { state: engineInstalled ? 'installed' : 'missing', installed: engineInstalled },
          account_state: running ? 'online_ready' : 'empty',
          online_models: running ? 2 : 0,
          wakelock_supported: true,
          ui_path: '/api/plugins/ais-companion/ui',
        }),
      );
      return;
    }
    if (req.method === 'POST' && req.url === '/api/plugins/ais-companion/rpc') {
      const body = await readJsonRequest(req);
      rpcCalls.push(body);
      res.writeHead(200, { 'Content-Type': 'application/json; charset=utf-8' });
      if (!engineInstalled) {
        res.end(JSON.stringify({ ok: false, error_code: 'engine_not_installed', error: '引擎未安装' }));
      } else {
        running = true;
        res.end(JSON.stringify({ ok: true, result: { state: 'running', listen_port: 41891 } }));
      }
      return;
    }
    res.writeHead(404);
    res.end();
  });
  t.after(() => mockSt.close());

  const env = await loadExtensionSandbox({ stOrigin: mockSt.origin, hostname: '100.64.0.12' });
  const panel = env.doc.getElementById('ais-companion-settings');
  await waitFor(() => panel.dataset.mode === 'server-plugin', { label: 'managed mode with missing engine' });

  assert.match(env.getPill(panel).textContent, /待安装/);
  assert.match(panel.textContent, /插件模式 · android-arm64/);

  // 1) Engine still missing on disk: clicking 「启动服务」 invokes service.start RPC and renders engine_not_installed guidance
  const startBtn = env.findButton(panel, '启动服务');
  assert.ok(startBtn, 'Start button should be present');
  startBtn.click();

  await waitFor(
    () =>
      rpcCalls.length === 1 &&
      !startBtn.disabled &&
      env.getStatus(panel).textContent.includes('打开管理界面'),
    { label: 'server-returned engine_not_installed guidance' },
  );
  assert.equal(rpcCalls[0].action, 'service.start');
  assert.equal(env.getStatus(panel).dataset.tone, 'warn');
  assert.match(env.getPill(panel).textContent, /待安装/);

  // 2) Engine installed in console tab without reloading ST: clicking 「启动服务」 again succeeds immediately!
  engineInstalled = true;
  startBtn.click();

  await waitFor(
    () =>
      rpcCalls.length === 2 &&
      env.getPill(panel).textContent.includes('运行中 / 2 模型') &&
      Boolean(env.findButton(panel, '停止服务')),
    { label: 'subsequent start succeeds after engine installed without reload' },
  );
  assert.equal(rpcCalls[1].action, 'service.start');
  assert.equal(env.getStatus(panel).dataset.tone, 'ok');
});

test('Managed Mode safety guard: refuses to overwrite non-AIS Custom URL, custom headers/body, or existing API key', async (t) => {
  const mockSt = await startHttpServer((req, res) => {
    if (req.method === 'GET' && req.url === '/api/plugins/ais-companion/meta') {
      res.writeHead(200, { 'Content-Type': 'application/json; charset=utf-8' });
      res.end(
        JSON.stringify({
          ok: true,
          service: 'ais-companion-plugin',
          protocol: 1,
          version: '1.2.0',
          host_mode: 'st-server-plugin',
          platform_id: 'linux-x64',
          listen_port: 41905,
          base_url: 'http://127.0.0.1:41905/v1',
          gateway_listening: true,
          service_state: 'running',
          sleeping: false,
          engine_installed: true,
          account_state: 'online_ready',
          online_models: 2,
          ui_path: '/api/plugins/ais-companion/ui',
        }),
      );
      return;
    }
    res.writeHead(404);
    res.end();
  });
  t.after(() => mockSt.close());

  // Case 1: existing non-AIS custom_url
  const env = await loadExtensionSandbox({
    stOrigin: mockSt.origin,
    hostname: '192.168.1.50',
    initialSettings: {
      custom_url: 'https://api.example.com/v1',
      chat_completion_source: 'custom',
    },
    initialCustomSource: 'custom',
  });
  const panel = env.doc.getElementById('ais-companion-settings');
  await waitFor(() => panel.dataset.mode === 'server-plugin', { label: 'managed mode safety guard' });

  env.findButton(panel, '一键填入连接').click();

  assert.equal(env.doc.getElementById('custom_api_url_text').value, 'https://api.example.com/v1');
  assert.equal(env.stContext.chatCompletionSettings.custom_url, 'https://api.example.com/v1');
  assert.equal(env.getStatus(panel).dataset.tone, 'warn');
  assert.match(env.getStatus(panel).textContent, /已有其他端点/);

  // Case 2: non-empty api_key_custom being edited
  const env2 = await loadExtensionSandbox({
    stOrigin: mockSt.origin,
    hostname: '192.168.1.50',
    initialApiKeyValue: 'sk-other-provider-key',
  });
  const panel2 = env2.doc.getElementById('ais-companion-settings');
  await waitFor(() => panel2.dataset.mode === 'server-plugin', { label: 'managed mode key guard' });

  env2.findButton(panel2, '一键填入连接').click();
  assert.equal(env2.doc.getElementById('custom_api_url_text').value, '');
  assert.equal(env2.getStatus(panel2).dataset.tone, 'warn');
  assert.match(env2.getStatus(panel2).textContent, /已有密钥或正在编辑/);

  // Case 3: custom_include_headers configured
  const env3 = await loadExtensionSandbox({
    stOrigin: mockSt.origin,
    hostname: '192.168.1.50',
    initialSettings: {
      custom_include_headers: 'X-Custom: 1',
    },
  });
  const panel3 = env3.doc.getElementById('ais-companion-settings');
  await waitFor(() => panel3.dataset.mode === 'server-plugin', { label: 'managed mode custom headers guard' });

  env3.findButton(panel3, '一键填入连接').click();
  assert.equal(env3.doc.getElementById('custom_api_url_text').value, '');
  assert.equal(env3.getStatus(panel3).dataset.tone, 'warn');
  assert.match(env3.getStatus(panel3).textContent, /已有其他端点或自定义参数/);
});

test('Managed Mode 403 non-admin: displays clear Chinese admin-only notice without exposing controls', async (t) => {
  const mockSt = await startHttpServer((req, res) => {
    if (req.method === 'GET' && req.url === '/api/plugins/ais-companion/meta') {
      res.writeHead(403, { 'Content-Type': 'application/json; charset=utf-8' });
      res.end(
        JSON.stringify({
          ok: false,
          error_code: 'forbidden',
          error: '仅 SillyTavern 管理员可访问 AIS 本地伴侣控制面板。',
        }),
      );
      return;
    }
    res.writeHead(404);
    res.end();
  });
  t.after(() => mockSt.close());

  const env = await loadExtensionSandbox({
    stOrigin: mockSt.origin,
    hostname: '192.168.1.50',
  });
  const panel = env.doc.getElementById('ais-companion-settings');

  await waitFor(
    () => env.getStatus(panel)?.textContent.includes('当前账号无权访问 AIS 服务端插件（仅 SillyTavern 管理员可用）。'),
    { label: '403 admin-only message' },
  );

  assert.equal(env.findButton(panel, '启动服务'), null, 'Non-admin view must not render start button');
  assert.equal(env.findLink(panel, '打开管理界面'), null, 'Non-admin view must not render console link');
});

test('Standalone Mode fallback (404 on /meta): non-loopback warning & loopback full standalone compatibility', async (t) => {
  const mockSt = await startHttpServer((_req, res) => {
    res.writeHead(404, { 'Content-Type': 'application/json; charset=utf-8' });
    res.end(JSON.stringify({ error: 'Not Found' }));
  });
  t.after(() => mockSt.close());

  // 1) Non-loopback hostname -> original loopback-only warning
  const lanEnv = await loadExtensionSandbox({
    stOrigin: mockSt.origin,
    hostname: '192.168.1.88',
  });
  const lanPanel = lanEnv.doc.getElementById('ais-companion-settings');
  await waitFor(
    () =>
      lanPanel.dataset.mode === 'standalone' &&
      lanPanel.textContent.includes('本扩展需要在本机环回地址打开 SillyTavern。远程酒馆无法使用设备上的本地端点。'),
    { label: 'standalone non-loopback warning' },
  );
  assert.match(lanEnv.getPill(lanPanel).textContent, /仅本机/);
  assert.equal(lanEnv.findLink(lanPanel, '打开管理界面'), null);

  // 2) Loopback hostname -> original standalone controls & real /health probe
  const mockCompanion = await startHttpServer((req, res) => {
    if (req.method === 'GET' && req.url === '/health') {
      res.writeHead(200, { 'Content-Type': 'application/json; charset=utf-8' });
      res.end(
        JSON.stringify({
          service: 'ais-companion',
          protocol: 1,
          mode: 'online',
          engine: 'mag-client-spidermonkey-fixture',
          service_state: 'running',
          account_state: 'online_ready',
          online_models: 6,
          queue_waiting: 0,
          queue_capacity: 4,
        }),
      );
      return;
    }
    res.writeHead(404);
    res.end();
  });
  t.after(() => mockCompanion.close());

  const localEnv = await loadExtensionSandbox({
    stOrigin: mockSt.origin,
    hostname: '127.0.0.1',
  });
  const localPanel = localEnv.doc.getElementById('ais-companion-settings');
  assert.ok(localPanel, 'Standalone panel mounts synchronously on loopback');

  // Wait for 404 probe to settle and verify standalone mode preserved
  await waitFor(() => localEnv.fetchLog.some((f) => f.rawUrl === '/api/plugins/ais-companion/meta'), {
    label: 'meta probe attempted',
  });
  await new Promise((r) => setTimeout(r, 30));

  assert.equal(localPanel.dataset.mode, 'standalone');
  const portInput = localEnv.doc.getElementById('ais_companion_port_input');
  const applyPortBtn = localEnv.findButton(localPanel, '应用端口');
  const detectBtn = localEnv.findButton(localPanel, '刷新状态');
  const configureBtn = localEnv.findButton(localPanel, '一键填入连接');
  const copyBtn = localEnv.findButton(localPanel, '复制地址');
  const openCompanionLink = localEnv.findLink(localPanel, '打开伴侣程序');
  const statusEl = localEnv.getStatus(localPanel);

  assert.ok(portInput, 'Standalone port input preserved');
  assert.ok(applyPortBtn, 'Standalone 「应用端口」 button preserved');
  assert.ok(detectBtn, 'Standalone 「刷新状态」 button preserved');
  assert.ok(configureBtn, 'Standalone 「一键填入连接」 button preserved');
  assert.ok(copyBtn, 'Standalone 「复制地址」 button preserved');
  assert.ok(openCompanionLink, 'Standalone 「打开伴侣程序」 link preserved');
  assert.equal(openCompanionLink.href, 'ais-companion://open');
  assert.ok(statusEl, 'Standalone [role="status"] preserved');

  // Switch port to ephemeral mock companion port & detect /health
  portInput.value = String(mockCompanion.port);
  applyPortBtn.click();
  detectBtn.click();

  await waitFor(() => statusEl.textContent.includes('共 6 个真实模型'), {
    label: 'standalone /health probe reports model count',
  });
  assert.match(localEnv.getPill(localPanel).textContent, /6 模型/);

  // Configure local connection in standalone mode
  configureBtn.click();
  assert.equal(localEnv.doc.getElementById('custom_api_url_text').value, `http://127.0.0.1:${mockCompanion.port}/v1`);
  assert.equal(localEnv.doc.getElementById('stream_toggle').checked, true);
  assert.match(statusEl.textContent, /已填写本地连接/);
});

test('Managed Mode state badges and loopback transition: covers 需重登 / 启动中 / 恢复中 / 故障 and transitions cleanly on 127.0.0.1', async (t) => {
  let currentMeta = {
    ok: true,
    service: 'ais-companion-plugin',
    protocol: 1,
    version: '1.2.0',
    host_mode: 'st-server-plugin',
    platform_id: 'win32-x64',
    listen_port: 41891,
    base_url: 'http://127.0.0.1:41891/v1',
    gateway_listening: true,
    service_state: 'reauth_required',
    sleeping: false,
    engine_installed: true,
    account_state: 'expired',
    online_models: 0,
    ui_path: '/api/plugins/ais-companion/ui',
  };

  const mockSt = await startHttpServer((req, res) => {
    if (req.method === 'GET' && req.url === '/api/plugins/ais-companion/meta') {
      res.writeHead(200, { 'Content-Type': 'application/json; charset=utf-8' });
      res.end(JSON.stringify(currentMeta));
      return;
    }
    res.writeHead(404);
    res.end();
  });
  t.after(() => mockSt.close());

  // On 127.0.0.1, panel mounts immediately in standalone then switches cleanly into Managed Mode
  const env = await loadExtensionSandbox({ stOrigin: mockSt.origin, hostname: '127.0.0.1' });
  const panel = env.doc.getElementById('ais-companion-settings');
  await waitFor(() => panel.dataset.mode === 'server-plugin', { label: 'loopback switches to server-plugin' });
  assert.match(env.getPill(panel).textContent, /需重登/);

  const detectBtn = env.findButton(panel, '刷新状态');
  for (const [patch, expectedBadge] of [
    [{ service_state: 'starting', account_state: 'saved' }, '启动中'],
    [{ service_state: 'network_recovering', account_state: 'saved' }, '恢复中'],
    [{ service_state: 'failed', account_state: 'saved' }, '故障'],
  ]) {
    currentMeta = { ...currentMeta, ...patch };
    detectBtn.click();
    await waitFor(() => env.getPill(panel).textContent.includes(expectedBadge), {
      label: `badge updates to ${expectedBadge}`,
    });
  }
});

test('Non-matching /meta payload falls back to Standalone Mode safely', async (t) => {
  const mockSt = await startHttpServer((req, res) => {
    if (req.method === 'GET' && req.url === '/api/plugins/ais-companion/meta') {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end('<html><body>Login</body></html>');
      return;
    }
    res.writeHead(404);
    res.end();
  });
  t.after(() => mockSt.close());

  const env = await loadExtensionSandbox({ stOrigin: mockSt.origin, hostname: '192.168.1.99' });
  const panel = env.doc.getElementById('ais-companion-settings');
  await waitFor(() => panel.dataset.mode === 'standalone', { label: 'non-json /meta falls back to standalone' });
  assert.match(panel.textContent, /本机环回地址/);
});

function extractCssSelectors(cssText) {
  const stripped = cssText.replace(/\/\*[\s\S]*?\*\//g, '');
  const selectors = [];
  let i = 0;

  function parseBlock(insideKeyframes = false) {
    let prelude = '';
    while (i < stripped.length) {
      const ch = stripped[i++];
      if (ch === '}') {
        return;
      }
      if (ch === ';') {
        prelude = '';
        continue;
      }
      if (ch === '{') {
        const header = prelude.trim();
        prelude = '';
        if (header.startsWith('@keyframes')) {
          parseBlock(true);
        } else if (header.startsWith('@')) {
          // Nested at-rule like @media or @container: recursively inspect inner rules
          parseBlock(false);
        } else {
          if (!insideKeyframes && header) {
            for (const part of header.split(',')) {
              const sel = part.trim();
              if (sel) selectors.push(sel);
            }
          }
          // Skip declaration block body
          let depth = 1;
          while (i < stripped.length && depth > 0) {
            if (stripped[i] === '{') depth++;
            else if (stripped[i] === '}') depth--;
            i++;
          }
        }
        continue;
      }
      prelude += ch;
    }
  }

  parseBlock(false);
  return selectors;
}

test('Extension manifest version 1.3.0 and strict CSS scoping under #ais-companion-settings', async () => {
  const manifest = JSON.parse(await fs.readFile(EXTENSION_MANIFEST_PATH, 'utf8'));
  assert.equal(manifest.version, '1.3.0');
  assert.equal(manifest.js, 'index.js');
  assert.equal(manifest.css, 'style.css');

  const css = await fs.readFile(EXTENSION_CSS_PATH, 'utf8');
  const allSelectors = extractCssSelectors(css);
  assert.ok(allSelectors.length > 20, `Expected CSS selectors to be parsed, got ${allSelectors.length}`);
  const unscoped = allSelectors.filter(
    (sel) => !sel.startsWith('#ais-companion-settings') && !sel.startsWith('#ais_companion_port_input'),
  );
  assert.deepEqual(unscoped, [], `Found unscoped global CSS selectors: ${unscoped.join(', ')}`);
  assert.match(css, /a\.ais-mb-btn--primary/, 'Primary button style must also apply to <a> console button');
  assert.match(css, /#ais-companion-settings\[data-theme="dark"\]/, 'CSS must define Obsidian Ceramic dark theme');
  assert.match(css, /#ais-companion-settings\[data-theme="light"\]/, 'CSS must define Porcelain Quartzite light theme');
  assert.match(
    css,
    /#ais-companion-settings\[data-theme="system"\]\[data-resolved-theme="light"\]/,
    'CSS must define host-adaptive light mineral pigments',
  );
});

test('Extension Dual-Kiln theme switcher: defaults to system, switches between Porcelain light & Obsidian dark, persists to shared ais_companion_theme key', async (t) => {
  const mockSt = await startHttpServer((_req, res) => {
    res.writeHead(404, { 'Content-Type': 'application/json; charset=utf-8' });
    res.end(JSON.stringify({ error: 'Not Found' }));
  });
  t.after(() => mockSt.close());

  const env = await loadExtensionSandbox({ stOrigin: mockSt.origin, hostname: '127.0.0.1' });
  assert.deepEqual(env.addedGlobalKeys, [], 'Theme switcher must not pollute global window');
  const panel = env.doc.getElementById('ais-companion-settings');
  assert.equal(panel.dataset.theme, 'system');

  const lightBtn = env.findButton(panel, '浅色');
  const darkBtn = env.findButton(panel, '深色');
  const autoBtn = env.findButton(panel, '自动');
  assert.ok(lightBtn && darkBtn && autoBtn, 'Must render 浅色 / 深色 / 自动 theme buttons');
  assert.equal(autoBtn.getAttribute('aria-pressed'), 'true');

  lightBtn.click();
  assert.equal(panel.dataset.theme, 'light');
  assert.equal(panel.dataset.resolvedTheme, 'light');
  assert.equal(lightBtn.getAttribute('aria-pressed'), 'true');
  assert.equal(darkBtn.getAttribute('aria-pressed'), 'false');
  assert.equal(env.sandbox.localStorage.getItem('ais_companion_theme'), 'light');

  darkBtn.click();
  assert.equal(panel.dataset.theme, 'dark');
  assert.equal(panel.dataset.resolvedTheme, 'dark');
  assert.equal(darkBtn.getAttribute('aria-pressed'), 'true');
  assert.equal(lightBtn.getAttribute('aria-pressed'), 'false');
  assert.equal(env.sandbox.localStorage.getItem('ais_companion_theme'), 'dark');

  autoBtn.click();
  assert.equal(panel.dataset.theme, 'system');
  assert.equal(autoBtn.getAttribute('aria-pressed'), 'true');
  assert.equal(env.sandbox.localStorage.getItem('ais_companion_theme'), 'system');
});
