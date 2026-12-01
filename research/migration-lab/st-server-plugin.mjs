import { createRequire } from 'node:module';
const require = createRequire(import.meta.url);
const path = process.env.AIS_FIXTURE_ADDON;
if (!path) throw new Error('Missing lab addon path');
const addon = require(path);

export const info = {
    id: 'ais-fixture',
    name: 'AIS offline native fixture',
    description: 'Decode synthetic receive frames in the existing Node process',
};

export function init(router) {
    router.post('/decode', (req, res) => {
        if (typeof req.body?.frames !== 'string' || Buffer.byteLength(req.body.frames) > 128 * 1024) {
            return res.status(400).json({ error: 'Invalid offline fixture' });
        }
        try {
            res.json({ pid: process.pid, ...addon.decode(Buffer.from(req.body.frames)) });
        } catch {
            res.status(422).json({ error: 'Invalid offline response' });
        }
    });
}
