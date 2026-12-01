import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import vm from 'node:vm';
const require = createRequire(import.meta.url);
const code = readFileSync(new URL('./contract.mjs', import.meta.url), 'utf8').replace('export async function', 'async function');
const mode = process.argv[2];
const start = performance.now();
if (mode === 'v8') {
    const context = vm.createContext({ hostClock: () => performance.now(), hostStep: n => n + 1 });
    const bootMs = performance.now() - start;
    const result = await vm.runInContext(code + '\nrunContract()', context);
    console.log(JSON.stringify({ engine: mode, bootMs, ...result }));
} else if (mode === 'quickjs-wasm') {
    const { getQuickJS } = require(process.env.QUICKJS_PROBE_PACKAGE || 'quickjs-emscripten');
    const wasm = await getQuickJS();
    const runtime = wasm.newRuntime();
    const context = runtime.newContext();
    function expose(name, callback) {
        const handle = context.newFunction(name, callback);
        context.setProp(context.global, name, handle);
        handle.dispose();
    }
    expose('hostStep', value => context.newNumber(context.getNumber(value) + 1));
    expose('hostClock', () => context.newNumber(performance.now()));
    const bootMs = performance.now() - start;
    const value = context.unwrapResult(context.evalCode(code + '\nrunContract().then(result => globalThis.labResult = JSON.stringify(result), error => globalThis.labResult = JSON.stringify({ error: String(error) }));'));
    value.dispose();
    context.unwrapResult(runtime.executePendingJobs());
    const raw = context.getProp(context.global, 'labResult');
    const parsed = JSON.parse(context.getString(raw));
    console.log(JSON.stringify({ engine: mode, bootMs, ...parsed }));
    raw.dispose();
    context.dispose();
    runtime.dispose();
} else {
    throw new Error('Unknown fixture mode');
}
