import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, writeFile, mkdir, symlink, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import {createHash} from "node:crypto";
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
  const result = spawnSync(process.execPath, [join(sdk, "dist/runner.js"), "attempt", join(root, "snapshot.json"), snapshot.manifest[0].testId], { encoding: "utf8", env: { ...process.env, VILOX_DEVICE_ID: "test-device", VILOX_DEVICE_PLATFORM: "android" } });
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
    assert.equal(Buffer.from(snapshot.sourceFiles["helper.ts"],"base64").toString(),await readFile(join(root,"helper.ts"),"utf8"));
    await writeFile(join(root, "payload.json"), '{"frozen":"changed"}');
    attempt(root, snapshot);
    const changed = await freeze(root);
    assert.notEqual(changed.hash, snapshot.hash, "recollection must bind the newly changed asset bytes");
    changed.assets["payload.json"].base64 = Buffer.from('{"frozen":"tampered"}').toString("base64");
    await writeFile(join(root, "snapshot.json"), JSON.stringify(changed));
    const rejected = spawnSync(process.execPath, [join(sdk, "dist/runner.js"), "attempt", join(root, "snapshot.json"), changed.manifest[0].testId], { encoding: "utf8", env: { ...process.env, VILOX_DEVICE_ID: "test-device", VILOX_DEVICE_PLATFORM: "android" } });
    assert.equal(rejected.status, 65, rejected.stdout + rejected.stderr);
    assert.equal(JSON.parse(rejected.stdout.trim()).error, "DEFINITION_MISMATCH");
  } finally { await rm(root, { recursive: true, force: true }); }
});

test("network replay follows actual author context bindings and freezes literal archives",async()=>{
 const root=await author({
  "case.vilox.ts":`import {test as scenario} from '@vilox/test';
    scenario.beforeEach(async ({net})=>{await net.replay('fixtures/'+'setup.json')});
    scenario.each([1])('replay',{requires:{}},async (context)=>{const {net}=context;const {replay:play}=net;await play('fixtures/body.json')});
    function ordinary(context){return context.net.replay('missing-ordinary.json')}
    function replay(value){return value} replay('missing-helper.json');`,
  "fixtures/setup.json":"{}","fixtures/body.json":"{}",
 });
 try{
  const snapshot=await freeze(root);
  assert.deepEqual(Object.keys(snapshot.assets).sort(),["fixtures/body.json","fixtures/setup.json"]);
  await writeFile(join(root,"case.vilox.ts"),`import {test} from '@vilox/test';test('dynamic',{requires:{}},async ({net})=>{const path=String(Date.now());await net.replay(path)});`);
  await assert.rejects(freeze(root),/DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS/);
  const explicit=await freeze(root,{assets:["fixtures/body.json"]});
  assert.deepEqual(Object.keys(explicit.assets),["fixtures/body.json"]);
 }finally{await rm(root,{recursive:true,force:true})}
});

test("passing context through known local helpers follows replay and does not invent other assets",async()=>{
 const root=await author({
  "helper.ts":`export async function readProxy(ctx){await ctx.net.proxy()};export async function play(ctx){await ctx.net.replay('archive.json')}`,
  "case.vilox.ts":`import {test} from '@vilox/test';import {readProxy} from './helper';test('network',{requires:{}},async ctx=>{await readProxy(ctx)});`,
  "archive.json":"{}",
 });
 try{
  assert.deepEqual((await freeze(root)).assets,{});
  await writeFile(join(root,"case.vilox.ts"),`import {test} from '@vilox/test';import {play} from './helper';test('network',{requires:{}},async ctx=>{await play(ctx)});`);
  assert.deepEqual(Object.keys((await freeze(root)).assets),["archive.json"]);
 }finally{await rm(root,{recursive:true,force:true})}
});

test("collection source proof retains the exact compiler input even if registration changes its workspace file",async()=>{
 const source=`import {test,runtime} from '@vilox/test';import {writeFileSync} from 'node:fs';import value from './value.json';writeFileSync(runtime().root+'/case.vilox.ts','changed after compilation');test('source bytes',{requires:{}},async()=>{if(value.original!=='作者🙂')throw Error('wrong bundle')});`;
 const json='{"original":"作者🙂"}';
 const root=await author({"case.vilox.ts":source,"value.json":json});
 try{
  const snapshot=await freeze(root);
  assert.equal(await readFile(join(root,"case.vilox.ts"),"utf8"),"changed after compilation");
  for(const [path,original] of [["case.vilox.ts",source],["value.json",json]]){
   assert.equal(Buffer.from(snapshot.sourceFiles[path],"base64").toString(),original);
   assert.equal(snapshot.sourceGraph[path],createHash("sha256").update(original).digest("hex"));
  }
 }finally{await rm(root,{recursive:true,force:true})}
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

test("decoder context paths freeze only declared assets and dynamic paths need an explicit closure",async()=>{
 const root=await author({
  "case.vilox.ts":`import {test} from '@vilox/test';const decoder={pluginId:'decoder',pluginVersion:'1',decoderId:'details',contextAsset:'schema.json'};test('decode',{requires:{}},async ({net})=>{await net.decode('flow',decoder)});`,
  "schema.json":'{"schema":"original"}',
 });
 try{
  assert.deepEqual(Object.keys((await freeze(root)).assets),["schema.json"]);
  await writeFile(join(root,"case.vilox.ts"),`import {test} from '@vilox/test';test('dynamic',{requires:{}},async ({net})=>{await net.decode('flow',{pluginId:'decoder',pluginVersion:'1',decoderId:'details',contextAsset:String(Date.now())})});`);
  await assert.rejects(freeze(root),/DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS/);
  assert.deepEqual(Object.keys((await freeze(root,{assets:["schema.json"]})).assets),["schema.json"]);
  await writeFile(join(root,"case.vilox.ts"),`import {test} from '@vilox/test';test('no context',{requires:{}},async ({net})=>{await net.decode('flow',{pluginId:'decoder',pluginVersion:'1',decoderId:'details'})});`);
  assert.deepEqual((await freeze(root)).assets,{});
 }finally{await rm(root,{recursive:true,force:true})}
});

test("network environment presence preserves inheritance and explicit clearing while null is rejected at collection",async()=>{
 const root=await author({"case.vilox.ts":`import {test} from '@vilox/test';test('inherit',{requires:{},network:{}},async()=>{});test('clear',{requires:{},network:{environment:{}}},async()=>{});test('override',{requires:{},network:{environment:{hostsOverrides:{'example.test':'127.0.0.1'},requestHeaderOverrides:{'x-test':['original']}}}},async()=>{});`});
 try{
  const snapshot=await freeze(root);
  const [inherit,clear,override]=snapshot.manifest;
  assert.equal(Object.hasOwn(inherit.options.network,'environment'),false);
  assert.deepEqual(clear.options.network.environment,{});
  assert.deepEqual(override.options.network.environment,{hostsOverrides:{'example.test':'127.0.0.1'},requestHeaderOverrides:{'x-test':['original']}});
  await writeFile(join(root,'case.vilox.ts'),`import {test} from '@vilox/test';test('invalid',{requires:{},network:{environment:null}},async()=>{});`);
  await assert.rejects(freeze(root),/INVALID_AUTHOR_TEST_OPTIONS/);
 }finally{await rm(root,{recursive:true,force:true})}
});
