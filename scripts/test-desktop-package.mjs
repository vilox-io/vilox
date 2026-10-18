import assert from 'node:assert/strict';
import {createHash} from 'node:crypto';
import {execFile as callback} from 'node:child_process';
import {promisify,parseArgs} from 'node:util';
import {lstat, readdir, readFile, writeFile, mkdir, mkdtemp, rm, access} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {fileURLToPath,pathToFileURL} from 'node:url';
import * as asar from '@electron/asar';
import {releaseProfile,assertSafePackageFiles,artifactIdentity} from './pack-product.mjs';

const execFile = promisify(callback);
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const output = path.resolve(root, 'build/desktop');
const {values,positionals}=parseArgs({allowPositionals:true,options:{profile:{type:'string',default:'core'},'staged-product':{type:'string'}}});
const selectedProfile=releaseProfile(values.profile),stagedProduct=values['staged-product']?path.resolve(values['staged-product']):undefined;
const reportPath = process.env.VILOX_DESKTOP_PACKAGE_REPORT ? path.resolve(process.env.VILOX_DESKTOP_PACKAGE_REPORT) : path.join(output, 'desktop-package-acceptance.json');
const sha256 = bytes => createHash('sha256').update(bytes).digest('hex');
async function apps(directory, depth = 0) {
  if (depth > 4) return [];
  const result = [];
  for (const entry of await readdir(directory, {withFileTypes: true}).catch(() => [])) {
    if (!entry.isDirectory() || entry.isSymbolicLink()) continue;
    const full = path.join(directory, entry.name);
    if (entry.name.endsWith('.app')) result.push(full);
    else result.push(...await apps(full, depth + 1));
  }
  return result;
}
async function files(directory, relative = '') {
  const result = [];
  for (const entry of await readdir(directory, {withFileTypes: true})) {
    const child = relative ? `${relative}/${entry.name}` : entry.name;
    const full = path.join(directory, entry.name), info = await lstat(full);
    assert.equal(info.isSymbolicLink(), false, `symlink in package: ${child}`);
    if (info.isDirectory()) result.push(...await files(full, child));
    else { const data = await readFile(full); result.push({path: child, bytes: data.length, sha256: sha256(data)}); }
  }
  return result.sort((a, b) => a.path.localeCompare(b.path));
}

const report = {schema: 1, status: 'running', profile:selectedProfile, host:{platform:process.platform,arch:process.arch,node:process.version}, startedAt: new Date().toISOString(), checks: [], limitations: []};
try {
  assert.ok(positionals.length<=1,'Expected at most one .app path');
  const candidates = positionals[0] ? [path.resolve(positionals[0])] : await apps(output);
  assert.equal(candidates.length, 1, `expected one .app, found ${candidates.length}`);
  const app = candidates[0];
  const resources = path.join(app, 'Contents/Resources');
  const archive = path.join(resources, 'app.asar');
  const native = path.join(resources, 'native-assets');
  const network = path.join(resources, 'bin/vilox-network');
  const sourceInventory = JSON.parse(await readFile(stagedProduct?path.join(stagedProduct,'node_modules/@vilox/device/assets/inventory.json'):path.join(root, 'packages/device/assets/inventory.json'), 'utf8'));
  const packaged = await files(native);
  assert.deepEqual(packaged.filter(item => item.path !== 'inventory.json'), sourceInventory.files);
  assert.deepEqual(JSON.parse(await readFile(path.join(native,'inventory.json'),'utf8')),sourceInventory);
  assertSafePackageFiles(packaged.map(item=>item.path));
  assert.ok(packaged.some(item=>item.path==='ios-wda/source/scripts/build-ios-wda.mjs'),'Installed iPhone setup has no build entrypoint');
  assert.ok(packaged.some(item=>item.path==='harmony-runner/source/scripts/build-harmony-runner.mjs'),'Installed Harmony setup has no build entrypoint');
  report.checks.push({name: 'native-assets', status: 'passed', files: packaged.length});

  const archiveEntries = asar.listPackage(archive).map(value => value.replace(/^\//, ''));
  assertSafePackageFiles(archiveEntries);
  for (const required of ['dist/cli.js', 'dist/mcp.js', 'dist/service.js', 'electron/main.cjs', 'skills/vilox-testing/SKILL.md', 'skills/vilox-testing/assets/vilox-icon.png', 'LICENSE', 'NOTICE', 'node_modules/@vilox/device/package.json', 'node_modules/@vilox/device/dist/index.js', 'node_modules/@vilox/wright/package.json', 'node_modules/@vilox/wright/dist/index.js', 'node_modules/@vilox/wright/schema/suite-report.schema.json']) assert.ok(archiveEntries.includes(required), `missing ${required}`);
  const product=JSON.parse(asar.extractFile(archive,'package.json').toString('utf8'));
  assert.equal(product.viloxDistribution,selectedProfile);
  if(stagedProduct){
   const expected=JSON.parse(await readFile(path.join(stagedProduct,'package.json'),'utf8'));
   assert.equal(product.version,expected.version);assert.deepEqual(product.viloxProfiles,expected.viloxProfiles);assert.deepEqual(product.optionalDependencies,expected.optionalDependencies);
  }
  const manifest = JSON.parse(asar.extractFile(archive, 'node_modules/@vilox/device/package.json').toString('utf8'));
  assert.equal(manifest.version, product.dependencies['@vilox/device']);
  assert.deepEqual(Object.keys(manifest.exports).sort(), ['.', './integration', './protocol']);
  const wright = JSON.parse(asar.extractFile(archive, 'node_modules/@vilox/wright/package.json').toString('utf8'));
  assert.equal(wright.version, product.dependencies['@vilox/wright']);
  assert.deepEqual(Object.keys(wright.exports).sort(), ['.', './contracts', './inspector', './intelligence', './locator', './project', './schema/suite-report']);
  if(selectedProfile==='bilibili'){
   assert.ok(product.viloxProfiles?.bilibili);assert.ok(archiveEntries.includes('dist/profile-bilibili-plugin.js'));assert.ok(archiveEntries.includes('node_modules/@vilox/profile-bilibili/dist/index.js'));
   const profile = JSON.parse(asar.extractFile(archive, 'node_modules/@vilox/profile-bilibili/package.json').toString('utf8'));
   assert.equal(profile.version, product.optionalDependencies['@vilox/profile-bilibili']);assert.deepEqual(Object.keys(profile.exports).sort(), ['.']);
  }else{
   assert.equal(product.viloxProfiles,undefined);assert.equal(product.optionalDependencies?.['@vilox/profile-bilibili'],undefined);
   assert.equal(archiveEntries.some(file=>file.startsWith('node_modules/@vilox/profile-bilibili')||file.startsWith('dist/profile-bilibili-plugin.')||file==='docs/BILIBILI_AUTOMATION.md'||file==='skills/vilox-testing/references/bilibili.md'),false,'Core Desktop includes business-only resources');
  }
  report.checks.push({name: 'asar-current-surface', status: 'passed', entries: archiveEntries.length});

  const executable = path.join(app, 'Contents/MacOS', path.basename(app, '.app'));
  const {stdout} = await execFile(executable, [path.join(archive, 'dist/cli.js'), 'help'], {env: {...process.env, ELECTRON_RUN_AS_NODE: '1'}, timeout: 30000});
  assert.match(stdout, /vilox plan/);
  assert.match(stdout, /vilox mcp/);
  const health = await execFile(network, ['--help'], {timeout: 10000});
  assert.match(health.stdout+health.stderr,/-proxy/);
  report.checks.push({name: 'packaged-cli-and-network', status: 'passed'});
  const environment={...process.env,ELECTRON_RUN_AS_NODE:'1'};
  for(const key of ['VILOX_DEVICE_ASSETS','VILOX_IOS_WDA_ROOT','VILOX_HELPER_APK','VILOX_NETWORK_BINARY','VILOX_DISABLE_PROFILES','NODE_PATH'])delete environment[key];
  const module=pathToFileURL(path.join(archive,'dist/native-assets.js')).href,helperModule=pathToFileURL(path.join(archive,'dist/helper-install.js')).href;
  const resolutionRoot=await mkdtemp(path.join(os.tmpdir(),'vilox-packaged-startup-'));
  try{
    const cliModule=pathToFileURL(path.join(archive,'dist/workbench-cli.js')).href,deviceModule=pathToFileURL(path.join(archive,'node_modules/@vilox/device/dist/integration.js')).href;
    const code='import {networkBinary} from '+JSON.stringify(module)+';import {helperArtifact} from '+JSON.stringify(helperModule)+';import {main} from '+JSON.stringify(cliModule)+';import {wdaAvailable} from '+JSON.stringify(deviceModule)+';await main(["status","--home",'+JSON.stringify(resolutionRoot)+']);console.log(JSON.stringify({network:networkBinary(),helper:await helperArtifact(),simulator:await wdaAvailable("simulator")}));';
    const result=await execFile(executable,['--input-type=module','-e',code],{env:environment,timeout:30000});
    const resolved=JSON.parse(result.stdout.trim().split('\n').at(-1));
    assert.equal(resolved.network,network);
    assert.equal(resolved.helper.apk,path.join(native,'vilox-helper.apk'));
    assert.equal(resolved.helper.sha256,sourceInventory.files.find(file=>file.path==='vilox-helper.apk').sha256);
    assert.equal(resolved.simulator,true);
    const profiles=JSON.parse((await execFile(executable,[path.join(archive,'dist/cli.js'),'profiles','--home',resolutionRoot],{env:environment,timeout:30000})).stdout);
    assert.deepEqual(profiles.map(profile=>profile.id),selectedProfile==='bilibili'?['bilibili']:[]);
    report.profiles=profiles.map(profile=>profile.id);
    const runtimeModule=pathToFileURL(path.join(archive,'dist/runtime-identity.js')).href;
    report.runtimeId=(await execFile(executable,['--input-type=module','-e','import {runtimeIdentity} from '+JSON.stringify(runtimeModule)+';console.log(await runtimeIdentity());'],{env:environment,timeout:30000})).stdout.trim();
    assert.match(report.runtimeId,/^[a-f0-9]{64}$/);
    const prepared=await execFile(executable,[path.join(archive,'dist/cli.js'),'setup','harmony','--prepare','--output',path.join(resolutionRoot,'harmony-prepare')],{env:environment,timeout:30000});
    const setup=JSON.parse(prepared.stdout.trim().split('\n').at(-1));
    assert.equal(setup.prepared,true);assert.equal(setup.bundleId,'dev.vilox.helper');
    await access(path.join(setup.project,'entry/src/ohosTest/ets/test/Capture.test.ets'));
    assert.equal(await access(path.join(resolutionRoot,'runtime/owner.json')).then(()=>true,()=>false),true,'Packaged CLI must detach from its shared Service');
    const stopped=JSON.parse((await execFile(executable,[path.join(archive,'dist/cli.js'),'service','stop','--home',resolutionRoot],{env:environment,timeout:40000})).stdout);
    assert.equal(stopped.state,'stopped');assert.equal(stopped.leaseReleased,true);
    assert.equal(await access(path.join(resolutionRoot,'runtime/owner.json')).then(()=>true,()=>false),false);
    report.checks.push({name:'packaged-native-resolution-after-cli-startup',status:'passed'});
  }finally{if(await access(path.join(resolutionRoot,'runtime/owner.json')).then(()=>true,()=>false))await execFile(executable,[path.join(archive,'dist/cli.js'),'service','stop','--home',resolutionRoot],{env:environment,timeout:40000});await rm(resolutionRoot,{recursive:true,force:true});}
  const relocationRoot=await mkdtemp(path.join(os.tmpdir(),'vilox-desktop-relocation-')),relocated=path.join(relocationRoot,'Vilox.app'),relocatedExecutable=path.join(relocated,'Contents/MacOS/Vilox'),relocatedArchive=path.join(relocated,'Contents/Resources/app.asar'),relocatedHome=path.join(relocationRoot,'workspace');
  try{
    await execFile('/usr/bin/ditto',[app,relocated],{timeout:120000});
    assert.equal(sha256(await readFile(relocatedArchive)),sha256(await readFile(archive)));
    const runtimeModule=pathToFileURL(path.join(relocatedArchive,'dist/runtime-identity.js')).href;
    const relocatedRuntime=(await execFile(relocatedExecutable,['--input-type=module','-e','import {runtimeIdentity} from '+JSON.stringify(runtimeModule)+';console.log(await runtimeIdentity());'],{env:environment,timeout:30000})).stdout.trim();
    assert.equal(relocatedRuntime,report.runtimeId,'Moving the same App outside the repository must preserve its runtime identity');
    await execFile(relocatedExecutable,[path.join(relocatedArchive,'dist/cli.js'),'status','--home',relocatedHome],{env:environment,timeout:30000});
    const status=JSON.parse((await execFile(relocatedExecutable,[path.join(relocatedArchive,'dist/cli.js'),'service','status','--home',relocatedHome],{env:environment,timeout:30000})).stdout);
    assert.equal(status.state,'available');assert.equal(status.buildId,report.runtimeId);
    const stopped=JSON.parse((await execFile(relocatedExecutable,[path.join(relocatedArchive,'dist/cli.js'),'service','stop','--home',relocatedHome],{env:environment,timeout:40000})).stdout);assert.equal(stopped.state,'stopped');assert.equal(stopped.leaseReleased,true);
    report.checks.push({name:'packaged-runtime-relocation',status:'passed',runtimeId:relocatedRuntime,managedOwnerMatches:true});
  }finally{if(await access(path.join(relocatedHome,'runtime/owner.json')).then(()=>true,()=>false))await execFile(relocatedExecutable,[path.join(relocatedArchive,'dist/cli.js'),'service','stop','--home',relocatedHome],{env:environment,timeout:40000});await rm(relocationRoot,{recursive:true,force:true});}
  const testRoot=await mkdtemp(path.join(os.tmpdir(),'vilox-packaged-worker-'));
  try{
    const config=path.join(testRoot,'vilox.config.mjs'),module=pathToFileURL(path.join(archive,'node_modules/@vilox/wright/dist/index.js')).href;
    await writeFile(config,`export default {testDir:'.',targets:[{name:'fixture',project:{id:'fixture',name:'Fixture',platform:'android',appId:'dev.example'}}]};`);
    await writeFile(path.join(testRoot,'packaged.vilox.mjs'),`import {test} from ${JSON.stringify(module)};test('packaged worker collection',async()=>{throw new Error('Collection must not execute the test');});`);
    const workspace=path.join(testRoot,'workspace');
    const result=await execFile(executable,[path.join(archive,'dist/cli.js'),'list','--config',config,'--home',workspace],{cwd:testRoot,env:environment,timeout:30000});
    const tests=JSON.parse(result.stdout);assert.equal(tests.length,1);assert.equal(tests[0].title,'packaged worker collection');
    assert.equal(await access(path.join(workspace,'runtime/owner.json')).then(()=>true,()=>false),false,'Packaged worker collection left its owned service lease');
    report.checks.push({name:'packaged-code-worker',status:'passed'});
  }finally{await rm(testRoot,{recursive:true,force:true});}

  report.artifacts=await Promise.all([archive,network,path.join(native,'inventory.json'),executable].map(artifactIdentity));
  report.limitations.push('Same-host package layout and startup only; this does not prove clean-machine setup, physical-device, model or business acceptance.');
  report.status = 'passed';
  report.finishedAt = new Date().toISOString();
  report.artifact = app;
  await mkdir(path.dirname(reportPath), {recursive: true});
  await writeFile(reportPath, JSON.stringify(report, null, 2) + '\n');
  console.log(JSON.stringify({report: reportPath, status: report.status, checks: report.checks.length}, null, 2));
} catch (error) {
  report.status = 'failed';
  report.finishedAt = new Date().toISOString();
  report.failure = error instanceof Error ? error.stack : String(error);
  await mkdir(path.dirname(reportPath), {recursive: true});
  await writeFile(reportPath, JSON.stringify(report, null, 2) + '\n');
  console.error(report.failure);
  process.exitCode = 1;
}
