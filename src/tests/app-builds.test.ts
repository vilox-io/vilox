import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,mkdir,writeFile,readFile,chmod,symlink,rm} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {Store} from '../store.js';
import {ProjectSchema} from '../contracts.js';
import {importAppBuild,installAppBuild,parseApkManifest,parseSimulatorAppManifest,simulatorAppHash} from '../app-builds.js';

const manifest={CFBundleIdentifier:'com.bilibili.bilianime',CFBundleVersion:'123',CFBundleShortVersionString:'1.2.3',CFBundleExecutable:'Fixture',CFBundleSupportedPlatforms:['iPhoneSimulator'],DTPlatformName:'iphonesimulator'};
test('App imports retain APK identity parsing and require explicit Simulator manifest identity',()=>{
 assert.deepEqual(parseApkManifest("package: name='tv.danmaku.bili' versionCode='42' versionName='1.2'"),{appId:'tv.danmaku.bili',versionCode:'42',versionName:'1.2'});
 assert.equal(parseSimulatorAppManifest(manifest).versionCode,'123');
 for(const extra of [{CFBundleVersion:123},{CFBundleExecutable:'../outside'},{CFBundleExecutable:'a\\b'},{CFBundleSupportedPlatforms:['iPhoneOS']},{CFBundleSupportedPlatforms:['iPhoneSimulator','iPhoneOS']},{DTPlatformName:'macosx'},{CFBundleShortVersionString:''}])assert.throws(()=>parseSimulatorAppManifest({...manifest,...extra}));
});

// Real Mach-O header and LC_BUILD_VERSION; lipo/vtool, not mocked parsers,
// decide whether this bounded fixture declares a supported simulator target.
async function bundle(root:string,info=manifest,platform=7){
 const app=path.join(root,'Fixture.app');await mkdir(app,{mode:0o755});
 const binary=Buffer.alloc(56);[0xfeedfacf,0x100000c,0,2,1,24,0,0,0x32,24,platform,0x100000,0x100000,0].forEach((value,index)=>binary.writeUInt32LE(value,index*4));
 await writeFile(path.join(app,'Fixture'),binary,{mode:0o755});await writeFile(path.join(app,'Info.plist'),JSON.stringify(info),{mode:0o644});return app;
}
test('Simulator content fingerprints cover bytes, permissions, empty directories and reject links',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-app-hash-'));
 try{const app=await bundle(root),first=await simulatorAppHash(app),file=path.join(app,'Fixture');
  await mkdir(path.join(app,'empty'));assert.notEqual(await simulatorAppHash(app),first);await rm(path.join(app,'empty'),{recursive:true});assert.equal(await simulatorAppHash(app),first);
  await chmod(file,0o644);assert.notEqual(await simulatorAppHash(app),first);await chmod(file,0o755);assert.equal(await simulatorAppHash(app),first);
  await symlink(file,path.join(app,'link'));await assert.rejects(simulatorAppHash(app),/链接/);await rm(path.join(app,'link'));
  await writeFile(file,Buffer.from('changed'));assert.notEqual(await simulatorAppHash(app),first);
 }finally{await rm(root,{recursive:true,force:true});}
});
test('actual system tools import independent immutable Simulator builds and reject wrong targets', {skip:process.platform!=='darwin'},async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-app-import-')),store=new Store(path.join(root,'home'));await store.init();
 await store.put('projects','ios',ProjectSchema.parse({id:'ios',name:'Bilibili',platform:'ios',appId:manifest.CFBundleIdentifier}));
 try{const app=await bundle(root),[first,again]=await Promise.all([importAppBuild(store,'ios',app),importAppBuild(store,'ios',app)]);
  assert.equal(first.id,again.id);assert.equal(first.hash,await simulatorAppHash(first.path));assert.equal(first.format,'simulator-app');assert.deepEqual(first.architectures,['arm64']);
  const original=await readFile(path.join(first.path,'Fixture'));await writeFile(path.join(app,'Fixture'),Buffer.from('source changed'));assert.deepEqual(await readFile(path.join(first.path,'Fixture')),original);
  const physical=path.join(root,'physical');await mkdir(physical);await assert.rejects(importAppBuild(store,'ios',await bundle(physical,manifest,2)),/Simulator/);
  const foreign=path.join(root,'foreign');await mkdir(foreign);await assert.rejects(importAppBuild(store,'ios',await bundle(foreign,{...manifest,CFBundleIdentifier:'other.app'})),/不属于/);
  await symlink(first.path,path.join(root,'Linked.app'));await assert.rejects(importAppBuild(store,'ios',path.join(root,'Linked.app')),/目录/);
  await assert.rejects(installAppBuild(store,first.id,'ios',{id:'never-use-physical',platform:'ios',kind:'physical',name:'fixture',status:'device'}),/模拟器/);
  await writeFile(path.join(first.path,'Fixture'),Buffer.from('staged tamper'));
  await assert.rejects(installAppBuild(store,first.id,'ios',{id:'never-dispatch',platform:'ios',kind:'simulator',name:'fixture',status:'device'}),/内容/);
 }finally{await rm(root,{recursive:true,force:true});}
});
