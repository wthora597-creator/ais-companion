import { runContract } from './contract.mjs';
globalThis.hostStep = value => value + 1;
console.log(JSON.stringify(await runContract()));
