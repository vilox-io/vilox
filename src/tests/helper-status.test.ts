import test from 'node:test';import assert from 'node:assert/strict';import {createServer,type AddressInfo} from 'node:net';import {mkdtemp,writeFile} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';
import {AndroidDriver} from '../devices.js';import {helperStatus,installHelper} from '../helper-install.js';import {Store,bytesHash} from '../store.js';
test('checking an up-to-date helper never reinstalls it, including a busy collector',async t=>{
 const folder=await mkdtemp(path.join(os.tmpdir(),'vela-helper-status-')),apk=Buffer.from('artifact fixture'),hash=bytesHash(apk),old=process.env.VELA_HELPER_APK;
 await writeFile(path.join(folder,'helper.apk'),apk);await writeFile(path.join(folder,'vela-helper.json'),JSON.stringify({package:'dev.vela.helper',protocol:1,collectorRevision:3,version:'test',sha256:hash}));process.env.VELA_HELPER_APK=path.join(folder,'helper.apk');t.after(()=>{if(old===undefined)delete process.env.VELA_HELPER_APK;else process.env.VELA_HELPER_APK=old;});
 let busy=false,frozen=false;const commands:string[][]=[];const server=createServer(socket=>socket.once('data',bytes=>{const req=JSON.parse(bytes.toString());socket.end(JSON.stringify({protocol:1,requestId:req.requestId,ok:true,connected:true,collectorRevision:3,instance:'test',busy,phase:busy?'active-tree':'idle',operationAgeMs:busy?100:0})+'\n');}));await new Promise<void>(r=>server.listen(0,'127.0.0.1',r));const port=(server.address() as AddressInfo).port;t.after(()=>new Promise<void>(r=>server.close(()=>r())));
 t.mock.method(AndroidDriver.prototype,'shell',async(args:string[])=>{commands.push(args);if(args[0]==='am'&&args[1]==='get-current-user')return Buffer.from('0');if(args[0]==='dumpsys')return Buffer.from(frozen?'** this package: dev.vela.helper has been frozen **':'SERVICE active');if(args[0]==='pm')return Buffer.from(args[1]==='list'?'package:dev.vela.helper':'package:/data/app/fixture/base.apk');if(args[0]==='sha256sum')return Buffer.from(hash+'  /data/app/fixture/base.apk');if(args[0]==='settings')return Buffer.from('dev.vela.helper/.TreeService');throw Error('Unexpected mutation '+args.join(' '));});
 t.mock.method(AndroidDriver.prototype,'adb',async(args:string[])=>{commands.push(args);if(args[0]==='forward'&&args[1]==='tcp:0')return Buffer.from(String(port));if(args[1]==='--list')return Buffer.from(`helper-test tcp:${port} localabstract:vela_a11y_v1`);if(args[1]==='--remove')return Buffer.alloc(0);throw Error('Unexpected mutation '+args.join(' '));});
 const device={id:'helper-test',name:'fixture',platform:'android' as const,kind:'physical' as const,status:'device'};
 assert.equal((await helperStatus(device)).ready,true);busy=true;
 const checked=await installHelper(device,new Store(path.join(folder,'workspace')));assert.equal(checked.updated,false);assert.equal(checked.current,true);assert.equal(checked.ready,false);assert.equal(checked.health?.busy,true);
 frozen=true;const before=commands.filter(c=>c[0]==='forward'&&c[1]==='tcp:0').length;const suspended=await helperStatus(device);assert.equal(suspended.systemFrozen,true);assert.equal(suspended.ready,false);assert.match(suspended.instructions,/后台运行/);assert.equal(commands.filter(c=>c[0]==='forward'&&c[1]==='tcp:0').length,before);
 assert.ok(commands.every(c=>!c.includes('install')&&!c.includes('put')&&(c[0]!=='am'||c[1]==='get-current-user')));
});


test('a new helper package installs once without querying an absent package path or enabling accessibility',async t=>{
 const folder=await mkdtemp(path.join(os.tmpdir(),'vela-new-helper-')),apk=Buffer.from('isolated helper fixture'),hash=bytesHash(apk),old=process.env.VELA_HELPER_APK;
 await writeFile(path.join(folder,'helper.apk'),apk);await writeFile(path.join(folder,'vela-helper.json'),JSON.stringify({package:'dev.vela.helper',protocol:1,collectorRevision:24,version:'test',sha256:hash}));process.env.VELA_HELPER_APK=path.join(folder,'helper.apk');t.after(()=>{if(old===undefined)delete process.env.VELA_HELPER_APK;else process.env.VELA_HELPER_APK=old;});
 let installed=false,installs=0,paths=0;const commands:string[][]=[];
 t.mock.method(AndroidDriver.prototype,'shell',async(args:string[])=>{
  commands.push(args);if(args[0]==='am'&&args[1]==='get-current-user')return Buffer.from('10');if(args[0]==='pm'&&args[1]==='list'){assert.deepEqual(args.slice(2,5),['packages','--user','10']);return Buffer.from(installed?'package:dev.vela.helper':'');}
  if(args[0]==='pm'&&args[1]==='path'){assert.deepEqual(args.slice(2,4),['--user','10']);assert.equal(installed,true);paths++;return Buffer.from('package:/data/app/fixture/base.apk');}
  if(args[0]==='sha256sum')return Buffer.from(hash+'  /data/app/fixture/base.apk');
  if(args[0]==='settings')return Buffer.from('');if(args[0]==='dumpsys')return Buffer.from('SERVICE active');if(args[0]==='am')return Buffer.from('Starting helper');throw Error('Unexpected operation');
 });
 t.mock.method(AndroidDriver.prototype,'adb',async(args:string[])=>{if(args[0]==='forward'&&args[1]==='--list')return Buffer.alloc(0);assert.equal(args[0],'install');installs++;installed=true;return Buffer.from('Success');});
 const device={id:'new-helper-fixture',name:'fixture',platform:'android' as const,kind:'physical' as const,status:'device'};
 assert.equal((await helperStatus(device)).installed,false);assert.equal(paths,0);
 const result=await installHelper(device,new Store(path.join(folder,'workspace')));assert.equal(result.updated,true);assert.equal(result.current,true);assert.equal(result.accessibilityEnabled,false);assert.equal(installs,1);assert.equal(paths,1);assert.ok(!commands.some(a=>a[0]==='settings'&&a[1]==='put'));
});
