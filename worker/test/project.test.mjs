import test from "node:test";
import assert from "node:assert/strict";
import {mkdtemp,writeFile,readFile,rm} from "node:fs/promises";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {createHash} from "node:crypto";
import {spawn} from "node:child_process";
import {fileURLToPath} from "node:url";
import {collect} from "../dist/runner.js";

async function workspace(run) {
  const root = await mkdtemp(join(tmpdir(),"vilox-project-"));
  let sequence = 0;
  const source = `import {test} from '@vilox/test';
test.beforeEach(async()=>{});
test('defaults',{requires:{}},async()=>{});
test('explicit',{requires:{},retry:0,network:{vars:{explicit:true}},reset:{}},async()=>{});`;
  await writeFile(join(root,"project.vilox.ts"),source);
  async function freeze(projects,selection,extra={}) {
    const configSource = `import {defineConfig} from '@vilox/test';export default defineConfig(${JSON.stringify({projects})});`;
    await writeFile(join(root,"vilox.config.ts"),configSource);
    const input = join(root,`input-${++sequence}.json`), output = join(root,`snapshot-${sequence}.json`);
    const config = {workspaceSnapshot:{apps:{android:"base.app"}},...extra};
    if (selection !== undefined) config.projectSelection = selection;
    await writeFile(input,JSON.stringify({root,entryPoints:["project.vilox.ts"],config}));
    await collect(input,output);
    return {snapshot:JSON.parse(await readFile(output,"utf8")),output,configSource};
  }
  try { await run({root,freeze}); }
  finally { await rm(root,{recursive:true,force:true}); }
}

test("actual config.ts project selection freezes identity, exact source bytes and top-level defaults",async()=>workspace(async({freeze})=>{
  const projects = [
    {name:"android-main",platform:"android",deviceIds:["main"],use:{app:"main.app",retry:12,timeoutMs:86400001,recovery:{max:4,baseline:"beforeEach",timeoutMs:400000},network:{scope:"main",vars:{default:true}},reset:{android:"reinstall"}}},
    {name:"android-other",platform:"android",deviceIds:["other"],use:{app:"other.app",retry:0}},
  ];
  const first = await freeze(projects,"android-main"), second = await freeze(projects,"android-other");
  assert.deepEqual(first.snapshot.config.selectedProject,projects[0]);
  assert.equal(Object.hasOwn(first.snapshot.config,"projectSelection"),false);
  assert.equal(first.snapshot.config.workspaceSnapshot.apps.android,"main.app");
  assert.equal(second.snapshot.config.workspaceSnapshot.apps.android,"other.app");
  assert.notEqual(first.snapshot.hash,second.snapshot.hash);
  assert.equal(first.snapshot.manifest[0].testId,second.snapshot.manifest[0].testId);
  assert.equal(first.snapshot.manifest[0].options.retry,12);
  assert.equal(first.snapshot.manifest[0].options.timeoutMs,86400001);
  assert.deepEqual(first.snapshot.manifest[0].options.network,projects[0].use.network);
  assert.deepEqual(first.snapshot.manifest[1].options.network,{vars:{explicit:true}});
  assert.deepEqual(first.snapshot.manifest[1].options.reset,{});
  assert.equal(first.snapshot.manifest[1].options.retry,0);
  const exact = Buffer.from(first.configSource);
  assert.equal(first.snapshot.sourceFiles["vilox.config.ts"],exact.toString("base64"));
  assert.equal(first.snapshot.sourceGraph["vilox.config.ts"],createHash("sha256").update(exact).digest("hex"));
}));

test("frozen project defaults reproduce registration after live config changes",async()=>workspace(async({root,freeze})=>{
  const project = {name:"frozen",platform:"android",use:{retry:4,network:{scope:"frozen"}}};
  const {snapshot,output} = await freeze([project],"frozen");
  await writeFile(join(root,"vilox.config.ts"),"throw new Error('live config must not run');");
  const child = spawn(process.execPath,[fileURLToPath(new URL("../dist/runner.js",import.meta.url)),"attempt",output,snapshot.manifest[0].testId],{
    env:{...process.env,VILOX_DEVICE_ID:"device",VILOX_DEVICE_PLATFORM:"android"},stdio:["ignore","pipe","pipe"],
  });
  let stdout="",stderr="";
  child.stdout.on("data",chunk=>stdout+=chunk);child.stderr.on("data",chunk=>stderr+=chunk);
  const code = await new Promise((resolve,reject)=>{child.once("error",reject);child.once("close",resolve);});
  assert.equal(code,0,stdout+stderr);
  assert.equal(JSON.parse(stdout.trim()).status,"completed");
}));

test("missing, duplicate, invalid and forged projects never produce a snapshot",async()=>workspace(async({freeze})=>{
  const valid = {name:"declared",platform:"android"};
  for (const [projects,selection,extra,pattern] of [
    [[valid],undefined,{},/PROJECT_SELECTION_REQUIRED/],
    [[valid],"missing",{},/PROJECT_NOT_FOUND/],
    [[valid,valid],"declared",{},/INVALID_PROJECT_CONFIG/],
    [[{...valid,use:null}],"declared",{},/INVALID_PROJECT_CONFIG/],
    [[{...valid,use:{unknown:true}}],"declared",{},/INVALID_PROJECT_CONFIG/],
    [[{...valid,use:{network:{environment:null}}}],"declared",{},/INVALID_PROJECT_CONFIG/],
    [[{...valid,deviceIds:["same","same"]}],"declared",{},/INVALID_PROJECT_CONFIG/],
    [[{...valid,platform:"desktop"}],"declared",{},/INVALID_PROJECT_CONFIG/],
    [[valid],"declared",{selectedProject:valid},/RESERVED_DEFINITION_CONFIG_KEY/],
    [null,"declared",{},/INVALID_PROJECT_CONFIG/],
  ]) await assert.rejects(freeze(projects,selection,extra),pattern);
}));

test("empty use and empty network environment preserve their explicit presence",async()=>workspace(async({freeze})=>{
  for (const use of [{},{network:{environment:{}}}]) {
    const {snapshot}=await freeze([{name:"presence",platform:"android",use}],"presence");
    assert.deepEqual(snapshot.config.selectedProject.use,use);
    if (use.network) assert.deepEqual(snapshot.manifest[0].options.network,use.network);
  }
}));
