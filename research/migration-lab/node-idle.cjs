if (process.env.AIS_FIXTURE_ADDON) {
    const addon = require(process.env.AIS_FIXTURE_ADDON);
    const content = [[[null, '你好🙂 typed host']], 'model'];
    const data = Buffer.from(JSON.stringify([[[[[content]]], [[[null, 1]]]], [0]]));
    const parsed = addon.decode(data);
    if (parsed.deltas !== 1) throw new Error('bad fixture');
}
console.log('ready');
setTimeout(() => {}, 4500);
