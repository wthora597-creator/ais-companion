import { expect, onTestFinished, test } from '@rstest/core';
import { createFrontend, captureBrowserErrors } from '../helpers/frontend.mjs';
import { createWebHostFixture } from '../helpers/web-host-fixture.mjs';
import { HOSTS } from '../helpers/host-identity.mjs';

function packet(frames) {
    const content = [[[null, '本地文本🙂']], 'model'];
    return new TextEncoder().encode(JSON.stringify([[...Array.from({ length: frames }, () => [[[content]]]), [[[null, 1]]]], [0]]));
}
function percentile(numbers, p) {
    return numbers.toSorted((a, b) => a - b)[Math.ceil(numbers.length * p) - 1];
}

for (const identity of [HOSTS.windows, HOSTS.android]) {
    test(`third-party Worker on ${identity.platform} browser fixture`, async () => {
        const data = await (await fetch('/__test/frontend-content.json')).json();
        const fixture = createWebHostFixture(data.settings, data.theme, [
            ...data.extensions, { name: 'third-party/ais-wasm-r3', type: 'local' },
        ]);
        const { window, load, startHost, close } = await createFrontend({ identity, fixture });
        onTestFinished(close);
        const { failed, errors } = captureBrowserErrors(window);
        await startHost();
        await load('script.js');
        const { eventSource, event_types } = await load('scripts/events.js');
        const extensions = new Promise(resolve => eventSource.once(event_types.EXTENSION_SETTINGS_LOADED, resolve));
        window.jQuery.holdReady(false);
        await Promise.race([extensions, failed]);

        // Any caller in the same page can name this namespace. The fixture contains no secret.
        const read = await window.__TAURITAVERN__.api.extension.store.getJson({
            namespace: 'ais-worker-fixture', key: 'virtual-state',
        });
        expect(read).toEqual({ tag: 'offline-fixture' });
        const first = window.aisWorkerFixture.start();
        onTestFinished(first.close);
        const cold = await first.ready;
        expect(cold.hasNativeAbi).toBe(false);
        const p95 = {};
        for (const frames of [256, 4096]) {
            const bytes = packet(frames);
            const elapsed = [];
            for (let i = 0; i < 23; i++) {
                const start = performance.now();
                const result = await first.decode(bytes.slice());
                if (i >= 3) elapsed.push(performance.now() - start);
                expect(result.out).toEqual({ textBytes: 16 * frames, deltas: frames, finish: 'stop' });
            }
            p95[frames] = percentile(elapsed, 0.95);
        }
        const pending = first.decode(packet(4096));
        first.close();
        await expect(pending).rejects.toThrow('Fixture closed');
        const second = window.aisWorkerFixture.start();
        onTestFinished(second.close);
        const reopened = await second.ready;
        expect((await second.decode(packet(1))).out).toEqual({ textBytes: 16, deltas: 1, finish: 'stop' });
        await expect(second.decode(new TextEncoder().encode('invalid'))).rejects.toThrow('Invalid offline frame');
        expect((await second.decode(packet(1))).out.deltas).toBe(1);
        expect(errors).toEqual([]);
        console.log('AIS_WORKER_RESULT ' + JSON.stringify({ identity, cold, reopened, p95 }));
    }, 25_000);
}
