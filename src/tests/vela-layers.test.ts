import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,writeFile,readFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {createHash} from 'node:crypto';
import {prepareAndroidDevice} from '@vela/device';
import {DeviceLock} from '@vela/device/integration';
import {DeviceClient} from '@vela/device/client';
import {DeviceSessionClient} from '@vela/device';
import {createPage,expect,AssertionError} from '@vela/wright';
import {startDeviceDaemon} from '../../packages/device/dist/daemon.js';
import {LocalDriver} from './support/device-runtime-fixture.js';
const exec=promisify(execFile);

test('Wright fluent assertions preserve snapshot evidence and uncertainty on incomplete trees',async t=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-page-'));
 const device={id:path.basename(root),name:'local fake',platform:'android' as const,kind:'physical' as const,status:'device'};
 const driver=new LocalDriver(device),daemon=await startDeviceDaemon(root,{discover:async()=>[device],makeDriver:()=>driver}),client=new DeviceClient(root);
 t.after(async()=>{client.close();await daemon.close();});
 const session=new DeviceSessionClient(client,await client.call('open',{deviceId:device.id,appId:driver.appId,owner:'wright-test'})),page=createPage(session);
 const options={source:'independent fixture',timeoutMs:100,stableMs:0};
 const evidence=await expect(page.getByText('下载')).toBeVisible(options);assert.ok(evidence.snapshotId);assert.equal(evidence.source,options.source);
 const original=driver.observe.bind(driver);driver.observe=async()=>({...await original(),treeComplete:false});
 await assert.rejects(expect(page.getByText('missing')).toBeAbsent(options),error=>error instanceof AssertionError&&error.result.verdict==='uncertain');
 assert.equal(driver.actions.length,0);await session.close();
});

test('Android preparation verifies assets and respects active device ownership before installation',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-prepare-fixture-')),log=path.join(root,'calls.jsonl'),adb=path.join(root,'adb');
 const bytes=Buffer.from('test-only APK fixture');
 const manifest={package:'dev.mtest.helper',protocol:1,collectorRevision:10,bytes:bytes.length,sha256:createHash('sha256').update(bytes).digest('hex')};
 await writeFile(path.join(root,'mtest-helper.apk'),bytes);await writeFile(path.join(root,'mtest-helper.json'),JSON.stringify(manifest));
 await writeFile(adb,`#!${process.execPath}\nconst fs=require('node:fs');fs.appendFileSync(${JSON.stringify(log)},JSON.stringify(process.argv.slice(2))+'\\n');console.log(process.argv.includes('install')?'Success':'dev.mtest.helper/.TreeService');`,{mode:0o700});
 const oldAssets=process.env.VELA_DEVICE_ASSETS,oldAdb=process.env.MTEST_ADB_PATH;
 process.env.VELA_DEVICE_ASSETS=root;process.env.MTEST_ADB_PATH=adb;
 try{
  const lock=new DeviceLock(),serial='fake-'+path.basename(root);
  await lock.acquire({file:(...p)=>path.join(root,...p)},serial);
  try{await assert.rejects(prepareAndroidDevice(root,serial),/owned by another run/);await assert.rejects(readFile(log),{code:'ENOENT'});}finally{await lock.release();}
  const result=await prepareAndroidDevice(root,serial);assert.equal(result.status,'installed');assert.equal(result.accessibilityEnabled,true);
  const calls=(await readFile(log,'utf8')).trim().split('\n').map(x=>JSON.parse(x));assert.equal(calls.length,2);assert.deepEqual(calls[0].slice(0,4),['-s',serial,'install','-r']);
  await writeFile(path.join(root,'mtest-helper.apk'),'corrupt');await assert.rejects(prepareAndroidDevice(root,serial),/checksum mismatch/);
  assert.equal((await readFile(log,'utf8')).trim().split('\n').length,2);
 }finally{
  if(oldAssets===undefined)delete process.env.VELA_DEVICE_ASSETS;else process.env.VELA_DEVICE_ASSETS=oldAssets;
  if(oldAdb===undefined)delete process.env.MTEST_ADB_PATH;else process.env.MTEST_ADB_PATH=oldAdb;
 }
});

test('device CLI help and case validation do not import workbench or AI execution',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-import-boundary-'));
 const hook=path.join(root,'boundary.mjs');
 await writeFile(hook,`import {registerHooks} from 'node:module';registerHooks({resolve(s,c,next){if(/workbench-cli|server\\.js|@playwright|openai|strategies\\/jev/.test(s))throw Error('Unwanted dependency: '+s);return next(s,c);}});`);
 const help=await exec(process.execPath,['--import',hook,'dist/cli.js','device','help']);
 assert.match(help.stdout,/vela device/);assert.doesNotMatch(help.stdout,/pilot/i);
 const result=await exec(process.execPath,['--import',hook,'dist/cli.js','case','validate','--file','examples/regression/search-page.json']);
 assert.equal(JSON.parse(result.stdout).valid,true);
});

test('Wright accepts an explicit external strategy without importing the Jev implementation',async t=>{
 const directory=await mkdtemp(path.join(os.tmpdir(),'vela-strategy-boundary-')),root=path.join(directory,'runtime');
 const device={id:path.basename(directory),name:'local fake',platform:'android' as const,kind:'physical' as const,status:'device'};
 const driver=new LocalDriver(device),daemon=await startDeviceDaemon(root,{discover:async()=>[device],makeDriver:()=>driver});t.after(()=>daemon.close());
 const suite=path.join(directory,'suite.json'),factory=path.join(directory,'strategy.mjs'),entry=path.join(directory,'entry.mjs'),output=path.join(directory,'run');
 await writeFile(factory,`export function createStrategy(){return{async decide(){return{status:'done',operation:'DONE',latencyMs:0};}}}`);
 await writeFile(suite,JSON.stringify({schemaVersion:1,kind:'vela.device-regression',id:'strategy',appId:'tv.danmaku.bili',platform:'android',cases:[{id:'one',title:'one',goal:'Verify known fixture',steps:[],checks:[{id:'check',description:'visible',source:'independent fixture',condition:{selector:{text:'下载'},state:'visible',stableMs:0,timeoutMs:100}}]}]}));
 const cli=new URL('../../packages/wright/dist/cli.js',import.meta.url).href;
 await writeFile(entry,`import {regressionMain} from ${JSON.stringify(cli)};await regressionMain(process.argv.slice(2),{strategies:{fixture:{module:${JSON.stringify(new URL('file://'+factory).href)},exportName:'createStrategy'}}});`);
 const result=await exec(process.execPath,[entry,'--file',suite,'--device',device.id,'--home',root,'--output',output,'--agent','fixture'],{timeout:30000});
 const report=JSON.parse(result.stdout);assert.equal(report.verdict,'passed',result.stderr);assert.equal(driver.actions.length,0);
 assert.equal(report.cases[0].result.checks[0].source,'independent fixture');
 assert.equal(daemon.runtime.activeSessionCount,0);
 const saved=JSON.parse(await readFile(path.join(output,'manifest.json'),'utf8'));assert.equal(saved.agentMode,'fixture');
});
