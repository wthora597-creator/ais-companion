function textWorkload() {
    const turn = '用户 asks about the plot 📚. '.repeat(100);
    const messages = Array.from({ length: 64 }, (_, i) => ({
        role: i % 2 === 0 ? 'user' : 'assistant', content: turn,
    }));
    const request = JSON.stringify({ model: 'fixture-text', messages, stream: true });
    const upstream = Array.from({ length: 256 }, (_, i) => JSON.stringify({
        candidates: [{ content: { parts: [{ text: '答' + i + ' 🙂' }] } }],
    }));
    return { request, upstream };
}

function runTextWorkload(fixture) {
    const request = JSON.parse(fixture.request);
    let final = '';
    for (const s of fixture.upstream) {
        const text = JSON.parse(s).candidates[0].content.parts[0].text;
        const normalized = JSON.stringify({ choices: [{ index: 0, delta: { content: text } }] });
        final += JSON.parse(normalized).choices[0].delta.content;
    }
    return request.messages.length + final.length;
}

function benchTextWorkload() {
    const fixture = textWorkload();
    const times = [];
    const now = typeof __benchNow === "function" ? __benchNow : Date.now;
    let sum = 0;
    for (let warmup = 0; warmup < 3; warmup++) runTextWorkload(fixture);
    for (let sample = 0; sample < 9; sample++) {
        const started = now();
        for (let i = 0; i < 24; i++) sum += runTextWorkload(fixture);
        times.push((now() - started) / 24);
    }
    times.sort((a, b) => a - b);
    return JSON.stringify({
        requestCodeUnits: fixture.request.length,
        frames: fixture.upstream.length,
        medianMs: times[4],
        minMs: times[0],
        maxMs: times[8],
        checksum: sum,
        intl: typeof Intl,
        wasm: typeof WebAssembly,
    });
}
