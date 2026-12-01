const fs = require('node:fs');
const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { createInterface } = require('node:readline');
const { randomBytes } = require('node:crypto');

function fixture(frames) {
    const content = [[[null, '本地文本🙂']], 'model'];
    return Buffer.from(JSON.stringify([[...Array.from({ length: frames }, () => [[[content]]]), [[[null, 1]]]], [0]]));
}
function pss(pid) {
    const text = fs.readFileSync('/proc/' + pid + '/smaps_rollup', 'utf8');
    return Number(text.match(/^Pss:\s+(\d+)/m)[1]);
}
function pct(xs, q) {
    return xs.toSorted((a, b) => a - b)[Math.ceil(xs.length * q) - 1];
}

(async () => {
    const mode = process.argv[2];
    const start = performance.now();
    const heapBeforeKiB = pss(process.pid);
    let child;
    let decode;
    let fault;
    try {
        if (mode === 'native') {
            const addon = require(process.env.AIS_FIXTURE_ADDON);
            decode = packet => addon.decode(packet);
            fault = () => {
                assert.throws(() => decode(Buffer.from('invalid')), /Invalid offline fixture/);
                return 'native error returned; Node stayed up';
            };
        } else if (mode === 'child') {
            const token = randomBytes(24).toString('hex');
            child = spawn(process.env.AIS_FIXTURE_CHILD, [], {
                env: { ...process.env, AIS_BOUNDARY_TEST_TOKEN: token }, stdio: ['ignore', 'pipe', 'inherit'],
            });
            const lines = createInterface({ input: child.stdout });
            const [address] = await once(lines, 'line');
            lines.close();
            decode = async packet => {
                const response = await fetch('http://' + address + '/fixture', {
                    method: 'POST', body: packet, headers: { 'X-Fixture-Token': token }, signal: AbortSignal.timeout(1500),
                });
                if (!response.ok) throw new Error('fixture HTTP ' + response.status);
                return response.json();
            };
            fault = async () => {
                const ended = once(child, 'exit');
                child.kill();
                await ended;
                await assert.rejects(decode(fixture(1)));
                return 'child exited; parent observed failed request and stayed up';
            };
        } else {
            throw new Error('Use native or child');
        }
        const readyMs = performance.now() - start;
        const warm = [];
        for (const frames of [256, 4096]) {
            const packet = fixture(frames);
            const durations = [];
            for (let i = 0; i < 55; i++) {
                const start = performance.now();
                const output = await decode(packet);
                if (i >= 5) durations.push(performance.now() - start);
                assert.equal(output.deltas, frames);
                assert.equal(output.textBytes, frames * 16);
            }
            warm.push({ frames, wireBytes: packet.length, n: durations.length, p50Ms: pct(durations,.5), p95Ms: pct(durations,.95) });
        }
        const memory = { parentStart: heapBeforeKiB, parentAfter: pss(process.pid), childAfter: child ? pss(child.pid) : 0 };
        const outcome = await fault();
        console.log(JSON.stringify({ mode, readyMs, pssKiB: memory, warm, outcome }));
    } finally {
        if (child && child.exitCode === null && child.signalCode === null) child.kill();
    }
})().catch(error => { console.error(error); process.exitCode = 1; });
