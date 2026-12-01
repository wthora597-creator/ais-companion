import assert from 'node:assert/strict';

const host = 'http://127.0.0.1:18751';
const companion = 'http://127.0.0.1:41891';
const chunks = [];
for await (const chunk of process.stdin) chunks.push(chunk);
const key = Buffer.concat(chunks).toString().trim();
assert(/^[A-Za-z0-9_-]{43}$/.test(key), 'Expected the emulator pairing key on stdin');

const csrfResponse = await fetch(host + '/csrf-token');
assert(csrfResponse.ok);
const cookies = csrfResponse.headers.getSetCookie().map(value => value.split(';',1)[0]).join('; ');
const csrf = (await csrfResponse.json()).token;
const post = (path,body,signal) => fetch(host + '/api/' + path, {
    method:'POST', headers:{'Content-Type':'application/json','X-CSRF-Token':csrf,Cookie:cookies},
    body:JSON.stringify(body), signal,
});

const health = await fetch(companion + '/health');
const engine = (await health.json()).engine;
assert.equal(engine, process.argv[2] || 'mag-receive-fixture');
const manifest = await fetch(host + '/scripts/extensions/third-party/ais-companion/manifest.json', {headers:{Cookie:cookies}});
assert.equal((await manifest.json()).display_name, 'AIS 本地伴侣');

const created = await post('secrets/write',{key:'api_key_custom',value:key,label:'AIS emulator fixture'});
assert(created.ok);
const secret = await created.json();
const custom = { chat_completion_source:'custom',custom_url:companion + '/v1',secret_id:secret.id };
const discovered = await post('backends/chat-completions/status',custom);
assert.equal((await discovered.json()).data[0].id,'ais-offline');
const run = (text,signal) => post('backends/chat-completions/generate', {
    ...custom, model:'ais-offline', stream:true,
    messages:[{role:'user',content:text}],
},signal);
const output = async response => {
    const body = await response.text();
    assert(response.ok);
    assert(body.includes('[DONE]'));
    return body.split('\n').filter(line => line.startsWith('data: ') && !line.includes('[DONE]'))
        .map(line => JSON.parse(line.slice(6)).choices?.[0]?.delta?.content || '').join('');
};
assert.equal(await output(await run('emulator validation')),'本地响应🙂');
const stop = new AbortController();
const held = await run('[ais-test:hold]',stop.signal);
const reader = held.body.getReader();
const first = new TextDecoder().decode((await reader.read()).value);
assert(first.includes('本地'));
stop.abort();
await assert.rejects(reader.read(), {name:'AbortError'});
await new Promise(resolve => setTimeout(resolve,200));
assert.equal(await output(await run('after cancel')),'本地响应🙂');
const quota = await run('[ais-test:quota]');
const quotaText = await quota.text();
assert(quota.status === 429 || quotaText.includes('429') || quotaText.includes('quota'));
console.log(JSON.stringify({
    environment:'Android emulator Termux server', engine,
    model:'ais-offline', extensionManifest:'served', stream:'本地响应🙂',
    firstDelta:'本地', cancelled:true, recovered:true, quotaStatus:quota.status,
}));
