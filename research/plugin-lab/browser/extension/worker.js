(async () => {
    const start = performance.now();
    const response = await fetch(new URL('./decode.wasm', self.location.href));
    if (!response.ok) throw new Error('Fixture WASM is absent');
    const type = response.headers.get('content-type');
    importScripts(new URL('./wasm_exec.js', self.location.href).href);
    const go = new Go();
    const { instance } = type === 'application/wasm'
        ? await WebAssembly.instantiateStreaming(response, go.importObject)
        : await WebAssembly.instantiate(await response.arrayBuffer(), go.importObject);
    self.fixtureReady = () => self.postMessage({
        ready: true, type, wasmMs: performance.now() - start,
        hasNativeAbi: typeof self.__TAURITAVERN__ !== 'undefined',
    });
    self.onmessage = ({ data: { id, body } }) => {
        const start = performance.now();
        const raw = self.decodeFixture(body);
        if (raw === '') self.postMessage({ id, error: 'Invalid offline frame' });
        else self.postMessage({ id, out: JSON.parse(raw), decodeMs: performance.now() - start });
    };
    await go.run(instance);
})().catch(error => self.postMessage({ error: String(error) }));
