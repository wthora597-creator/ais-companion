// Fixed local workload. This module never looks up or runs service-provided code.
export async function runContract() {
    const types = {};
    for (const name of ['Intl', 'WebAssembly', 'Promise', 'Proxy', 'WeakRef', 'URL',
        'TextEncoder', 'fetch', 'crypto', 'queueMicrotask', 'setTimeout', 'MessageChannel',
        'document', 'performance', 'structuredClone']) {
        types[name] = typeof globalThis[name];
    }

    let intlValue = null;
    if (types.Intl === 'object') {
        intlValue = new Intl.DateTimeFormat('fr-FR', {
            timeZone: 'Asia/Tokyo', hour: 'numeric', month: 'long',
        }).format(new Date('2026-01-01T00:00:00Z'));
    }
    const object = {};
    Object.defineProperty(object, 'fixed', { value: true, enumerable: false });
    const descriptor = Object.getOwnPropertyDescriptor(object, 'fixed');
    if (Object.keys(object).length !== 0 || !descriptor.value || descriptor.writable) {
        throw new Error('descriptor contract');
    }
    const record = new Proxy(new Map(), { get: (target, field) => field === 'view' ? target : undefined });
    if (record.view.size !== 0 || Number(2n ** 8n) !== 256) throw new Error('language contract');

    const tasks = [];
    const mark = Promise.resolve().then(() => tasks.push(2));
    tasks.push(1);
    await mark;
    if (tasks.join(',') !== '1,2') throw new Error('Promise ordering contract');
    const frames = Array.from({ length: 256 }, (_, i) => JSON.stringify({ chunk: '中文🙂 ' + i, seq: i }));
    const histories = Array.from({ length: 32 }, () => ({
        role: 'user', content: '中文🙂 local replay. '.repeat(300),
    }));
    const request = JSON.stringify(histories);
    let checksum = 0;
    const durations = [];
    const now = globalThis.hostClock || Date.now;
    for (let pass = 0; pass < 12; pass++) {
        const start = now();
        for (let iteration = 0; iteration < 8; iteration++) {
            const parsed = JSON.parse(request);
            const view = new Uint8Array(256);
            for (const frame of frames) {
                const delta = JSON.parse(frame);
                view[delta.seq] = delta.chunk.length;
                checksum += await Promise.resolve(globalThis.hostStep(view[delta.seq]));
            }
            checksum += parsed.length;
        }
        if (pass >= 3) durations.push((now() - start) / 8);
    }
    durations.sort((a, b) => a - b);
    return { types, intlValue, checksum, requestCodeUnits: request.length,
        frames: frames.length, p50Ms: durations[4], sampleMaxMs: durations[8] };
}
