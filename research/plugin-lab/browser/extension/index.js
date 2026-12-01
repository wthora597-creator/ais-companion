const path = new URL('./worker.js', import.meta.url);
const namespace = 'ais-worker-fixture';
const store = globalThis.__TAURITAVERN__.api.extension.store;
await store.setJson({ namespace, key: 'virtual-state', value: { tag: 'offline-fixture' } });

globalThis.aisWorkerFixture = {
    start() {
        const start = performance.now();
        const worker = new Worker(path);
        let id = 0;
        const pending = new Map();
        const ready = Promise.withResolvers();
        worker.onmessage = ({ data }) => {
            if (data.error) {
                const error = new Error(data.error);
                if (data.id === undefined) ready.reject(error);
                else pending.get(data.id)?.reject(error);
                pending.delete(data.id);
                return;
            }
            if (data.ready) {
                ready.resolve({ ...data, startMs: performance.now() - start });
                return;
            }
            pending.get(data.id)?.resolve(data);
            pending.delete(data.id);
        };
        worker.onerror = ({ message }) => {
            const error = new Error(message);
            ready.reject(error);
            for (const call of pending.values()) call.reject(error);
            pending.clear();
        };
        return {
            ready: ready.promise,
            decode(body) {
                const call = Promise.withResolvers();
                const key = ++id;
                pending.set(key, call);
                worker.postMessage({ id: key, body }, [body.buffer]);
                return call.promise;
            },
            close() {
                worker.terminate();
                for (const call of pending.values()) call.reject(new Error('Fixture closed'));
                pending.clear();
            },
        };
    },
};
