import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';
import path from 'node:path';
import test from 'node:test';

const tt = process.env.TT_SOURCE;
if (!tt) throw new Error('Set TT_SOURCE to the pinned TauriTavern checkout');
async function load(file) {
    return import(pathToFileURL(path.join(tt, file)).href);
}
const { installHostIdentity } = await load('tests/helpers/host-identity.mjs');
const { createRouteRegistry } = await load('src/tauri/main/router.js');
const { createInterceptors } = await load('src/tauri/main/interceptors.js');
const { registerCorsProxyRoutes } = await load('src/tauri/main/routes/cors-proxy-routes.js');
const { registerAiRoutes } = await load('src/tauri/main/routes/ai-routes.js');
const { jsonResponse } = await load('src/tauri/main/http-utils.js');

globalThis.window = { location: { origin: 'http://tauri.localhost' } };
globalThis.localStorage = { getItem: () => null };

const upstream = 'https://fixture.invalid/reply?q=offline';
const proxy = '/proxy/' + encodeURIComponent(upstream);
const noNetwork = () => { throw new Error('No network access is part of this test'); };

function routeFixture(t, invoke) {
    t.after(installHostIdentity());
    const origin = 'http://tauri.localhost';
    const frame = { location: { origin, href: origin + '/' }, fetch: noNetwork };
    const calls = [];
    const router = createRouteRegistry();
    registerCorsProxyRoutes(router, {
        async invokeTransport(command, args, options) {
            calls.push({ command, args, options });
            return invoke(command, args, options);
        },
    });
    function routeRequest(url, input, init) {
        return router.handle({ url, path: url.pathname, method: init.method ?? 'GET', input, init });
    }
    createInterceptors({
        originalFetch: noNetwork,
        canHandleRequest: (url, _input, init) => router.canHandle(init.method ?? 'GET', url.pathname),
        toUrl: (input, base) => new URL(input, base),
        routeRequest,
    }).patchFetch(frame);
    return { fetch: frame.fetch, calls };
}

function byteResult(rid) {
    return { status: 200, statusText: 'OK', headers: [['content-type', 'application/octet-stream']], rid };
}

test('ordinary fetch aborts before headers, but proxy transport has no early cancel command', async t => {
    const started = Promise.withResolvers();
    const delayedHeaders = Promise.withResolvers();
    const closed = Promise.withResolvers();
    const { fetch, calls } = routeFixture(t, (command) => {
        if (command === 'send_cors_proxy_request') {
            started.resolve();
            return delayedHeaders.promise;
        }
        if (command === 'read_bytes') return new ArrayBuffer(0);
        if (command === 'plugin:resources|close') return closed.resolve();
        throw new Error('Unexpected command ' + command);
    });
    const abort = new AbortController();
    const result = fetch(proxy, { method: 'POST', headers: { 'X-Fixture': 'demo' }, body: new Uint8Array([0, 255]), signal: abort.signal });
    await started.promise;
    abort.abort();
    await assert.rejects(result, { name: 'AbortError' });

    assert.deepEqual(calls.map(x => x.command), ['send_cors_proxy_request']);
    const request = calls[0];
    assert.deepEqual([...request.args], [0, 255]);
    assert.equal(request.options.signal, undefined);
    const metadata = JSON.parse(decodeURIComponent(request.options.headers['cors-proxy-request']));
    assert.equal(metadata.url, upstream);
    assert.deepEqual(metadata.headers, [['x-fixture', 'demo']]);
    delayedHeaders.resolve(byteResult(17));
    await closed.promise;
    assert.equal(calls.filter(x => x.command === 'plugin:resources|close').length, 1);
});

test('ordinary fetch cancellation stops a blocked read after the first bytes', async t => {
    const blocked = Promise.withResolvers();
    const readPending = Promise.withResolvers();
    const closed = Promise.withResolvers();
    let reads = 0;
    const { fetch, calls } = routeFixture(t, (command) => {
        if (command === 'send_cors_proxy_request') return byteResult(18);
        if (command === 'read_bytes') {
            if (++reads === 1) return Uint8Array.from([0, 255]).buffer;
            blocked.resolve();
            return readPending.promise;
        }
        if (command === 'plugin:resources|close') {
            readPending.reject(new Error('fixture native reader closed'));
            closed.resolve();
            return null;
        }
        throw new Error('Unexpected command ' + command);
    });
    const abort = new AbortController();
    const response = await fetch(proxy, { signal: abort.signal });
    const reader = response.body.getReader();
    assert.deepEqual([...(await reader.read()).value], [0, 255]);
    const next = reader.read();
    await blocked.promise;
    abort.abort();
    await assert.rejects(next, { name: 'AbortError' });
    await closed.promise;
    assert.deepEqual(calls.at(-1).args, { rid: 18 });
});

test('normal chat route keeps its existing generation dispatch and no per-provider callback', async t => {
    t.after(installHostIdentity());
    const router = createRouteRegistry();
    const calls = [];
    const expected = new Response('synthetic generation');
    registerAiRoutes(router, {
        async safeInvoke(command, payload) { calls.push({ command, payload }); },
    }, { jsonResponse }, {
        async generate(args) {
            assert.equal(args.payload.chat_completion_source, 'custom');
            assert.equal(args.signal, signal);
            await args.startStream('fixture-stream');
            return expected;
        },
    });
    const signal = new AbortController().signal;
    const url = new URL('http://tauri.localhost/api/backends/chat-completions/generate');
    const result = await router.handle({
        url, path: url.pathname, method: 'POST', input: url.href,
        body: { source: 'fixture-extension', chat_completion_source: 'custom', stream: true, messages: [] },
        init: { method: 'POST', signal },
    });
    assert.equal(result, expected);
    assert.equal(calls[0].command, 'start_chat_completion_stream');
    assert.equal(calls[0].payload.streamId, 'fixture-stream');
});
