const fs = require('node:fs');
const { performance } = require('node:perf_hooks');
const vm = require('node:vm');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname, 'text-workload.js'), 'utf8') + '\nbenchTextWorkload()';
const engine = process.argv[2];
const mode = (bootMs) => ({ engine, bootMs, maxRssKiB: process.resourceUsage().maxRSS });
(async () => {
    if (engine === 'node') {
        const started = performance.now();
        const context = vm.createContext({});
        const bootMs = performance.now() - started;
        console.log(JSON.stringify({ ...JSON.parse(vm.runInContext(source, context)), ...mode(bootMs) }));
    } else if (engine === 'wasm') {
        const started = performance.now();
        const { getQuickJS } = require(process.env.QUICKJS_PROBE_PACKAGE || 'quickjs-emscripten');
        const core = await getQuickJS();
        const context = core.newContext();
        const bootMs = performance.now() - started;
        try {
            const result = context.unwrapResult(context.evalCode(source));
            try { console.log(JSON.stringify({ ...JSON.parse(context.getString(result)), ...mode(bootMs) })); }
            finally { result.dispose(); }
        } finally { context.dispose(); }
    } else {
        throw new Error('Use node or wasm');
    }
})().catch(error => { console.error(error); process.exitCode = 1; });
