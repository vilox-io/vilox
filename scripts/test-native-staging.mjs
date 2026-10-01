import assert from 'node:assert/strict';
import {createHash} from 'node:crypto';
import {execFile as execFileCallback} from 'node:child_process';
import {cp,copyFile,lstat,mkdtemp,mkdir,readdir,readFile,realpath,rename,rm,writeFile,symlink,chmod} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {promisify} from 'node:util';
import {fileURLToPath} from 'node:url';
import test from 'node:test';

const execFile=promisify(execFileCallback);
const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const hash=bytes=>createHash('sha256').update(bytes).digest('hex');
const manifests=['bin/mtest-helper.json','bin/ios-wda/simulator/manifest.json','bin/app-files/manifest.json'];
const noticeSources=['third_party/artemis/LICENSE','agents/android/PROVENANCE.md','vendor/WebDriverAgent/LICENSE','vendor/WebDriverAgent/MTEST_PATCHES.md'];

async function copyRelative(sourceRoot,destinationRoot,relative){
  const source=path.join(sourceRoot,...relative.split('/')),destination=path.join(destinationRoot,...relative.split('/'));
  await mkdir(path.dirname(destination),{recursive:true});
  await copyFile(source,destination);
}
async function makeFixture(directory){
  const fixture=path.join(directory,'fixture');
  await mkdir(path.join(fixture,'scripts'),{recursive:true});
  await mkdir(path.join(fixture,'node_modules'),{recursive:true});
  await copyFile(path.join(root,'scripts/stage-device-assets.mjs'),path.join(fixture,'scripts/stage-device-assets.mjs'));
  for(const relative of ['bin/mtest-helper.apk','bin/mtest-helper.json'])await copyRelative(root,fixture,relative);
  await cp(path.join(root,'bin/ios-wda/simulator'),path.join(fixture,'bin/ios-wda/simulator'),{recursive:true});
  await cp(path.resolve(process.env.VELA_FILES_NATIVE_ASSETS??path.join(root,'bin/app-files')),path.join(fixture,'bin/app-files'),{recursive:true});
  const sourceFiles=new Set();
  for(const relative of manifests){
    const manifest=JSON.parse(await readFile(path.join(fixture,...relative.split('/')),'utf8'));
    for(const source of Object.keys(manifest.sourceFiles??{}))sourceFiles.add(source);
  }
  for(const relative of sourceFiles)await copyRelative(root,fixture,relative);
  for(const relative of noticeSources)await copyRelative(root,fixture,relative);
  return{root:fixture,packageDir:path.join(fixture,'packages/device'),assets:path.join(fixture,'packages/device/assets')};
}
async function snapshotTree(directory){
  const files=[];
  async function visit(current,relative=''){
    for(const entry of await readdir(current,{withFileTypes:true})){
      const child=relative?`${relative}/${entry.name}`:entry.name,full=path.join(current,entry.name),info=await lstat(full);
      assert.equal(info.isSymbolicLink(),false,`unexpected symlink in fixture snapshot: ${child}`);
      if(info.isDirectory())await visit(full,child);
      else {assert.equal(info.isFile(),true,`unexpected file kind: ${child}`);const bytes=await readFile(full);files.push({path:child,bytes:bytes.length,sha256:hash(bytes)});}
    }
  }
  await visit(directory);return files.sort((a,b)=>a.path.localeCompare(b.path));
}
async function stage(fixture,{faultMode,legacyHarmonyFlag=false}={}){
  const script=path.join(fixture.root,'scripts/stage-device-assets.mjs');
  const args=[];
  let env={...process.env};
  if(legacyHarmonyFlag)env.VELA_INCLUDE_HARMONY_TESTKIT='1';
  if(faultMode){
    const shim=path.join(path.dirname(fixture.root),`rename-fault-${faultMode}.mjs`);
    await writeFile(shim,`import fs from 'node:fs';\nconst original=fs.promises.rename.bind(fs.promises);\nconst target=process.env.NATIVE_STAGING_TEST_TARGET;\nconst mode=process.env.NATIVE_STAGING_TEST_FAULT;\nfs.promises.rename=async(source,destination)=>{\n const from=String(source),to=String(destination);\n if(from.includes('.native-assets-stage-')&&to===target)throw Object.assign(new Error('isolated replacement EIO'),{code:'EIO'});\n if(mode==='replace-and-restore'&&from.includes('.native-assets-backup-')&&to===target)throw Object.assign(new Error('isolated rollback EIO'),{code:'EIO'});\n return original(source,destination);\n};\n`,{flag:'wx'});
    args.push('--import',shim);
    env={...env,NATIVE_STAGING_TEST_TARGET:await realpath(fixture.assets),NATIVE_STAGING_TEST_FAULT:faultMode};
  }
  args.push(script);
  try{
    const result=await execFile(process.execPath,args,{cwd:fixture.root,env,timeout:120000,maxBuffer:8*1024*1024});
    return{status:0,stdout:result.stdout,stderr:result.stderr};
  }catch(error){return{status:typeof error.code==='number'?error.code:1,stdout:error.stdout??'',stderr:error.stderr??'',error};}
}
async function assertPriorAssets(fixture,expected){
  assert.deepEqual(await snapshotTree(fixture.assets),expected,'failed staging changed the previously staged assets');
}
async function runRejected(fixture,expected,pattern,options={}){
  const result=await stage(fixture,options);
  assert.notEqual(result.status,0,`staging unexpectedly succeeded: ${result.stdout}`);
  assert.match(`${result.stderr}\n${result.error?.message??''}`,pattern);
  await assertPriorAssets(fixture,expected);
}

await test('native asset staging validates the simulator WDA product and preserves recoverable assets', {timeout:300000}, async t=>{
  const temporary=await mkdtemp(path.join(os.tmpdir(),'vela-native-staging-regression-'));
  try{
    const fixture=await makeFixture(temporary);
    const wdaRoot=path.join(fixture.root,'bin/ios-wda/simulator/Products/Debug-iphonesimulator');
    const wdaTest=path.join(wdaRoot,'WebDriverAgentRunner-Runner.app/PlugIns/WebDriverAgentRunner.xctest');
    const wdaPluginExecutable=path.join(wdaTest,'WebDriverAgentRunner');
    const wdaPluginPlist=path.join(wdaTest,'Info.plist');
    const wdaRun=path.join(fixture.root,'bin/ios-wda/simulator/Products/WebDriverAgentRunner_iphonesimulator27.0-arm64-x86_64.xctestrun');
    await mkdir(path.join(fixture.assets,'ios-helper'),{recursive:true});
    await writeFile(path.join(fixture.assets,'ios-helper/legacy.json'),'{}\n');
    await mkdir(path.join(fixture.assets,'harmony-runner'),{recursive:true});
    await writeFile(path.join(fixture.assets,'harmony-runner/legacy.json'),'{}\n');

    await t.test('base package removes retired Harmony HAP assets',async()=>{
      const result=await stage(fixture);
      assert.equal(result.status,0,result.stderr||result.error?.message);
      const inventory=JSON.parse(await readFile(path.join(fixture.assets,'inventory.json'),'utf8'));
      assert.equal(inventory.files.some(file=>file.path.startsWith('harmony-runner/')||file.path==='notices/HYPIUM-LICENSE'),false);
      await assert.rejects(lstat(path.join(fixture.assets,'harmony-runner')),{code:'ENOENT'});
    });
    await t.test('obsolete HAP package flag is rejected without changing staged assets',async()=>{
      const prior=await snapshotTree(fixture.assets);
      await runRejected(fixture,prior,/Harmony TestKit HAP is not a product asset/,{legacyHarmonyFlag:true});
    });
    await t.test('authoritative sources and packages stage deterministically',async()=>{
      const first=await stage(fixture);
      assert.equal(first.status,0,first.stderr||first.error?.message);
      const firstInventory=await readFile(path.join(fixture.assets,'inventory.json'),'utf8');
      const parsed=JSON.parse(firstInventory);
      assert.equal(parsed.kind,'vela-native-assets');
      for(const key of ['darwin-arm64','linux-arm64','linux-amd64'])assert.ok(parsed.files.some(file=>file.path==='app-files/'+key+'/vela-app-files'));
      assert.ok(parsed.files.some(file=>file.path==='ios-wda/simulator/Products/Debug-iphonesimulator/WebDriverAgentRunner-Runner.app/PlugIns/WebDriverAgentRunner.xctest/WebDriverAgentRunner'));
      assert.equal(parsed.files.some(file=>file.path.startsWith('ios-helper/')),false);
      await assert.rejects(lstat(path.join(fixture.assets,'ios-helper')),{code:'ENOENT'});
      const second=await stage(fixture);
      assert.equal(second.status,0,second.stderr||second.error?.message);
      assert.equal(await readFile(path.join(fixture.assets,'inventory.json'),'utf8'),firstInventory,'staged inventory is not deterministic');
    });

    const prior=await snapshotTree(fixture.assets);
    const filesManifestPath=path.join(fixture.root,'bin/app-files/manifest.json');
    async function damageFilesManifest(change,pattern){
      const original=await readFile(filesManifestPath,'utf8'),manifest=JSON.parse(original);change(manifest);await writeFile(filesManifestPath,JSON.stringify(manifest)+'\n');
      try{await runRejected(fixture,prior,pattern);}finally{await writeFile(filesManifestPath,original);}
    }
    await t.test('obsolete gate protocol and incomplete native target/source provenance refuse without replacing assets',async()=>{
      await damageFilesManifest(manifest=>{delete manifest.gateProtocol;},/unsupported protocol, gate or compiler/);
      await damageFilesManifest(manifest=>{delete manifest.mutationProtocol;},/unsupported protocol, gate or compiler/);
      await damageFilesManifest(manifest=>{delete manifest.transferProtocol;},/unsupported protocol, gate or compiler/);
      await damageFilesManifest(manifest=>{delete manifest.pushProtocol;},/unsupported protocol, gate or compiler/);
      await damageFilesManifest(manifest=>{delete manifest.protectionProtocol;},/unsupported protocol, gate or compiler/);
      await damageFilesManifest(manifest=>{delete manifest.targets['linux-amd64'];},/App files targets inventory mismatch/);
      await damageFilesManifest(manifest=>{delete manifest.sourceFiles['packages/device/native/app-files/gate.go'];},/App files source provenance inventory mismatch/);
      await damageFilesManifest(manifest=>{manifest.sourceFiles['packages/device/native/app-files/gate.go']='0'.repeat(64);},/source is stale/);
    });
    await t.test('native bytes, ABI and execute permission refuse even with self-consistent metadata',async()=>{
      const binary=path.join(fixture.root,'bin/app-files/linux-arm64/vela-app-files'),original=await readFile(binary),info=await lstat(binary);
      const damaged=Buffer.from(original);damaged[damaged.length-1]^=1;await writeFile(binary,damaged);
      try{await runRejected(fixture,prior,/checksum\/size mismatch/);}finally{await writeFile(binary,original);}
      damaged.writeUInt16LE(62,18);await writeFile(binary,damaged);
      try{await damageFilesManifest(manifest=>{manifest.targets['linux-arm64'].sha256=hash(damaged);},/binary format\/ABI does not match target/);}finally{await writeFile(binary,original);}
      await chmod(binary,0o644);try{await runRejected(fixture,prior,/target is not executable/);}finally{await chmod(binary,info.mode&0o777);}
    });
    await t.test('extra native files and symlinks refuse without replacing assets',async()=>{
      const extra=path.join(fixture.root,'bin/app-files/extra');await writeFile(extra,'unowned');try{await runRejected(fixture,prior,/App files source files inventory mismatch/);}finally{await rm(extra);}
      const binary=path.join(fixture.root,'bin/app-files/linux-amd64/vela-app-files'),moved=binary+'.outside';await rename(binary,moved);await symlink(moved,binary);
      try{await runRejected(fixture,prior,/contains a symbolic link/);}finally{await rm(binary);await rename(moved,binary);}
    });
    await t.test('missing WDA testbundle executable fails without replacing prior assets',async()=>{
      const displaced=`${wdaPluginExecutable}.isolated-missing`;await rename(wdaPluginExecutable,displaced);
      try{await runRejected(fixture,prior,/required simulator WDA target is missing|executable named by Info\.plist is missing/);}
      finally{await rename(displaced,wdaPluginExecutable);}
    });
    await t.test('missing WDA testbundle plist fails without replacing prior assets',async()=>{
      const bytes=await readFile(wdaPluginPlist);await rm(wdaPluginPlist);
      try{await runRejected(fixture,prior,/required simulator WDA target is missing|Info\.plist/);}
      finally{await writeFile(wdaPluginPlist,bytes);}
    });
    await t.test('missing WDA framework plist fails without replacing prior assets',async()=>{
      const file=path.join(wdaRoot,'WebDriverAgentLib.framework/Info.plist'),bytes=await readFile(file);await rm(file);
      try{await runRejected(fixture,prior,/required simulator WDA target is missing|Info\.plist/);}
      finally{await writeFile(file,bytes);}
    });
    await t.test('missing WDA framework executable fails without replacing prior assets',async()=>{
      const file=path.join(wdaRoot,'WebDriverAgentLib.framework/WebDriverAgentLib'),displaced=`${file}.isolated-missing`;
      await rename(file,displaced);
      try{await runRejected(fixture,prior,/required simulator WDA target is missing|executable named by Info\.plist is missing/);}
      finally{await rename(displaced,file);}
    });
    await t.test('WDA xctestrun must reference the actual test bundle and host products',async()=>{
      const bytes=await readFile(wdaRun),damaged=bytes.toString('utf8').replace('__TESTHOST__/PlugIns/WebDriverAgentRunner.xctest','__TESTHOST__/PlugIns/Missing.xctest');
      assert.notEqual(damaged,bytes.toString('utf8'));
      await writeFile(wdaRun,damaged);
      try{await runRejected(fixture,prior,/wrong test bundle|missing dependent product/);}
      finally{await writeFile(wdaRun,bytes);}
    });
    await t.test('stale source hashes and unsafe manifest paths fail without replacing prior assets',async()=>{
      const manifestPath=path.join(fixture.root,'bin/ios-wda/simulator/manifest.json'),original=await readFile(manifestPath,'utf8'),manifest=JSON.parse(original);
      const source=Object.keys(manifest.sourceFiles)[0];
      manifest.sourceFiles[source]='0'.repeat(64);await writeFile(manifestPath,JSON.stringify(manifest,null,2)+'\n');
      try{await runRejected(fixture,prior,/source is stale/);}
      finally{await writeFile(manifestPath,original);}
      const valid=JSON.parse(original),entry=Object.entries(valid.sourceFiles)[0];
      delete valid.sourceFiles[entry[0]];valid.sourceFiles['../outside-source']='a'.repeat(64);
      await writeFile(manifestPath,JSON.stringify(valid,null,2)+'\n');
      try{await runRejected(fixture,prior,/unsafe simulator WDA source path/);}
      finally{await writeFile(manifestPath,original);}
    });
    await t.test('failed replacement with successful rollback preserves original assets',async()=>{
      const result=await stage(fixture,{faultMode:'replace-only'});
      assert.notEqual(result.status,0,`injected replacement did not fail: ${result.stdout} ${result.stderr}`);
      assert.match(`${result.stderr}\n${result.error?.message??''}`,/isolated replacement EIO/);
      await assertPriorAssets(fixture,prior);
      const names=await readdir(fixture.packageDir);
      assert.equal(names.some(name=>name.startsWith('.native-assets-backup-')),false,'successful rollback left a stale backup');
      assert.equal(names.some(name=>name.startsWith('.native-assets-stage-')),false,'failed stage left a temporary directory');
    });
    await t.test('failed replacement and failed rollback retain and report the recoverable backup',async()=>{
      const result=await stage(fixture,{faultMode:'replace-and-restore'});
      assert.notEqual(result.status,0,`injected replacement and rollback did not fail: ${result.stdout} ${result.stderr}`);
      const message=`${result.stderr}\n${result.error?.message??''}`;
      assert.match(message,/isolated replacement EIO/);
      assert.match(message,/isolated rollback EIO/);
      const reported=[...message.matchAll(/Recoverable original assets remain at ([^\r\n]+)/g)].map(match=>match[1]).find(value=>path.basename(value).startsWith('.native-assets-backup-'));
      assert.ok(reported,'staging failure did not report the recoverable backup path');
      const backup=path.resolve(reported);
      assert.equal(await realpath(path.dirname(backup)),await realpath(fixture.packageDir));
      assert.match(path.basename(backup),/^\.native-assets-backup-/);
      assert.deepEqual(await snapshotTree(backup),prior,'recoverable backup differs from original staged assets');
      await assert.rejects(lstat(fixture.assets),{code:'ENOENT'});
      const names=await readdir(fixture.packageDir);
      assert.equal(names.filter(name=>name.startsWith('.native-assets-backup-')).length,1);
      assert.equal(names.some(name=>name.startsWith('.native-assets-stage-')),false,'failed stage left a temporary directory');
    });
  }finally{await rm(temporary,{recursive:true,force:true});}
});
