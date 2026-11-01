import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, writeFile, mkdir, symlink, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { collect } from "../dist/runner.js";

const sdk = fileURLToPath(new URL("../", import.meta.url));
async function author(files) {
  const root = await mkdtemp(join(tmpdir(), "vilox-asset-closure-"));
  await mkdir(join(root, "node_modules/@vilox"), { recursive: true });
  await symlink(sdk, join(root, "node_modules/@vilox/test"));
  for (const [path, text] of Object.entries(files)) {
    await mkdir(resolve(root, path, ".."), { recursive: true });
    await writeFile(join(root, path), text);
  }
  return root;
}
async function freeze(root, config = {}) {
  const input = join(root, "input.json"), output = join(root, "snapshot-" + randomUUID() + ".json");
  await writeFile(input, JSON.stringify({ root, entryPoints: ["case.vilox.ts"], config }));
  await collect(input, output);
  const raw = await readFile(output, "utf8");
  await writeFile(join(root, "snapshot.json"), raw);
  return JSON.parse(raw);
}
function attempt(root, snapshot) {
  const result = spawnSync(process.execPath, [join(sdk, "dist/runner.js"), "attempt", join(root, "snapshot.json"), snapshot.manifest[0].testId], { encoding: "utf8", env: { ...process.env, VILOX_DEVICE_ID: "test-device" } });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(JSON.parse(result.stdout.trim()).status, "completed");
}

test("shared helper and reexport aliases freeze assets before execution and never reread changed cwd bytes", async () => {
  const root = await author({
    "barrel.ts": "export { data as rows, asset as bytes, asset as extraBytes } from '@vilox/test';\n",
    "helper.ts": "import * as Author from './barrel'; const { rows } = Author; const read = rows.json; const file = 'payload' + '.json'; export function value() { return read(file); } export async function unusedAsset() { await Author.extraBytes('second.json'); }\n",
    "case.vilox.ts": "import { test } from '@vilox/test'; import { value } from './helper'; test('helper', {requires:{}}, async()=> { if(value().frozen!=='expected') throw new Error('cwd data escaped snapshot'); });\n",
    "payload.json": '{"frozen":"expected"}',
    "second.json": '{"payload":"second"}',
  });
  try {
    const snapshot = await freeze(root);
    assert.deepEqual(Object.keys(snapshot.assets).sort(), ["payload.json", "second.json"]);
    assert.ok(Object.keys(snapshot.sourceGraph).includes("helper.ts"));
    await writeFile(join(root, "payload.json"), '{"frozen":"changed"}');
    attempt(root, snapshot);
    const changed = await freeze(root);
    assert.notEqual(changed.hash, snapshot.hash, "recollection must bind the newly changed asset bytes");
    changed.assets["payload.json"].base64 = Buffer.from('{"frozen":"tampered"}').toString("base64");
    await writeFile(join(root, "snapshot.json"), JSON.stringify(changed));
    const rejected = spawnSync(process.execPath, [join(sdk, "dist/runner.js"), "attempt", join(root, "snapshot.json"), changed.manifest[0].testId], { encoding: "utf8", env: { ...process.env, VILOX_DEVICE_ID: "test-device" } });
    assert.equal(rejected.status, 65, rejected.stdout + rejected.stderr);
    assert.equal(JSON.parse(rejected.stdout.trim()).error, "DEFINITION_MISMATCH");
  } finally { await rm(root, { recursive: true, force: true }); }
});

test("ordinary same-name helpers and lexical shadows do not invent asset dependencies", async () => {
  const root = await author({
    "helper.ts": `import { data, asset } from '@vilox/test';
      export function ordinary() { const data={json:(x)=>x}; const asset=(x)=>x; const flow=(x)=>x; return data.json('missing-data.json')+asset('missing-asset')+flow('missing-flow'); }
      export function parameter(data) { return data.json('missing-parameter.json'); }
      export function hoisted() { if(false) data.json('missing-hoisted.json'); var data={json:(x)=>x}; }
      export function caught() { try{throw {json:(x)=>x}}catch(data){data.json('missing-catch.json')} }
      export function className() { return class asset { method(){return asset('missing-class.json')} }; }
    `,
    "case.vilox.ts": "import { test } from '@vilox/test'; import {ordinary} from './helper'; test('ordinary',{requires:{}},async()=>{ordinary()});\n",
  });
  try { const snapshot = await freeze(root); assert.deepEqual(snapshot.assets, {}); attempt(root, snapshot); }
  finally { await rm(root, { recursive: true, force: true }); }
});

test("dynamic SDK asset paths require an explicit validated closure during collection", async () => {
  const root = await author({
    "helper.ts": "import {data as rows} from '@vilox/test'; export function value(path:string){return rows.json(path)}\n",
    "case.vilox.ts": "import {test} from '@vilox/test';import {value} from './helper';test('dynamic',{requires:{}},async()=>{if(value('payload.json').ok!==true)throw new Error('asset absent')});\n",
    "payload.json": '{"ok":true}',
  });
  try {
    await assert.rejects(freeze(root), /DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS/);
    const cliRejected = spawnSync(process.execPath, [join(sdk, "dist/runner.js"), "collect", join(root, "input.json"), join(root, "rejected.json")], { encoding: "utf8" });
    assert.equal(cliRejected.status, 65, cliRejected.stdout + cliRejected.stderr);
    assert.equal(JSON.parse(cliRejected.stdout.trim()).error, "DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS");
    await assert.rejects(freeze(root, { assets: ["absent.json"] }), /ENOENT/);
    await assert.rejects(freeze(root, { assets: ["../escape.json"] }), /inside workspace/);
    const snapshot = await freeze(root, { assets: ["payload.json"] });
    attempt(root, snapshot);
  } finally { await rm(root, { recursive: true, force: true }); }
});

test("reusable author packages in the local module graph also freeze their SDK assets", async () => {
  const root = await author({
    "node_modules/shared-author/package.json": '{"type":"module","exports":"./index.js"}',
    "node_modules/shared-author/index.js": "import {data} from '@vilox/test';export function value(){class Scope {static{var data={};}} return data.json('payload.json')}\n",
    "case.vilox.ts": "import {test} from '@vilox/test';import {value} from 'shared-author';test('package helper',{requires:{}},async()=>{value()});\n",
    "payload.json": '{}',
  });
  try { const snapshot = await freeze(root); assert.ok(snapshot.assets["payload.json"]); attempt(root, snapshot); }
  finally { await rm(root, { recursive: true, force: true }); }
});

test("local reexport cycles terminate and still resolve the SDK binding", async () => {
  const root = await author({
    "a.ts": "export * from './b'; export {data} from '@vilox/test';\n",
    "b.ts": "export * from './a';\n",
    "helper.ts": "import {data} from './b';export function value(){return data.json('payload.json')}\n",
    "case.vilox.ts": "import {test} from '@vilox/test';import {value} from './helper';test('cycle',{requires:{}},async()=>{value()});\n",
    "payload.json": '{}',
  });
  try { const snapshot = await freeze(root); assert.ok(snapshot.assets["payload.json"]); attempt(root, snapshot); }
  finally { await rm(root, { recursive: true, force: true }); }
});

test("passing an SDK reader into ordinary user code requires an explicit asset closure", async () => {
  const root = await author({
    "helper.ts": "import {asset} from '@vilox/test';function run(read){return JSON.parse(read('payload.json').toString())}export function value(){return run(asset)}\n",
    "case.vilox.ts": "import {test} from '@vilox/test';import {value} from './helper';test('escaped reader',{requires:{}},async()=>{value()});\n",
    "payload.json": '{}',
  });
  try {
    await assert.rejects(freeze(root), /DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS/);
    const snapshot = await freeze(root, { assets: ["payload.json"] });
    attempt(root, snapshot);
  } finally { await rm(root, { recursive: true, force: true }); }
});
