import test from 'node:test';
import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {mkdtemp,rm,readdir,readFile,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {DeviceLock} from '../devices.js';
import {Store} from '../store.js';

test('separate processes and workspaces exclude the same device until its owner releases',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-process-lease-'));
 const prior=process.env.MTEST_DEVICE_LOCK_ROOT;process.env.MTEST_DEVICE_LOCK_ROOT=path.join(root,'global');
 const serial='synthetic-device',owner=new DeviceLock(),store=new Store(path.join(root,'parent'));
 const moduleUrl=import.meta.resolve('@vela/device/integration');
 const attempt=()=>new Promise<{code:number|null;stdout:string;stderr:string}>((resolve,reject)=>{
  const source=`import {DeviceLock} from ${JSON.stringify(moduleUrl)};import path from 'node:path';const lock=new DeviceLock();try{await lock.acquire({file:(...parts)=>path.join(process.env.TEST_WORKSPACE,...parts)},'synthetic-device');await lock.release();console.log('acquired-and-released')}catch(error){console.error(error.message);process.exitCode=2}`;
  const child=spawn(process.execPath,['--input-type=module','-e',source],{env:{...process.env,TEST_WORKSPACE:path.join(root,'child')},stdio:['ignore','pipe','pipe']});
  let stdout='',stderr='';child.stdout.on('data',value=>stdout+=value);child.stderr.on('data',value=>stderr+=value);child.on('error',reject);child.on('close',code=>resolve({code,stdout,stderr}));
 });
 try{
  await owner.acquire(store,serial);
  const denied=await attempt();assert.equal(denied.code,2);assert.match(denied.stderr,/owned by another run/);
  // Failed acquisition in the child must not remove the parent's lock.
  const stillDenied=await attempt();assert.equal(stillDenied.code,2);
  await owner.release();
  const allowed=await attempt();assert.equal(allowed.code,0,allowed.stderr);assert.match(allowed.stdout,/acquired-and-released/);
  await owner.acquire(store,serial);await owner.release();
 }finally{
  await owner.release();if(prior===undefined)delete process.env.MTEST_DEVICE_LOCK_ROOT;else process.env.MTEST_DEVICE_LOCK_ROOT=prior;
  await rm(root,{recursive:true,force:true});
 }
});

test('an exited process leaves recoverable lock evidence in both global and local scopes',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-abandoned-lease-'));
 const prior=process.env.MTEST_DEVICE_LOCK_ROOT;process.env.MTEST_DEVICE_LOCK_ROOT=path.join(root,'global');
 const store=new Store(path.join(root,'workspace')),owner=new DeviceLock();
 try{
  const source=`import {DeviceLock} from ${JSON.stringify(import.meta.resolve('@vela/device/integration'))};import path from 'node:path';await new DeviceLock().acquire({file:(...parts)=>path.join(process.env.TEST_WORKSPACE,...parts)},'abandoned-device');process.exit(0)`;
  const exited=await new Promise<number|null>((resolve,reject)=>{
   const child=spawn(process.execPath,['--input-type=module','-e',source],{env:{...process.env,TEST_WORKSPACE:path.join(root,'workspace')},stdio:'ignore'});
   child.on('error',reject);child.on('close',resolve);
  });assert.equal(exited,0);
  const global=path.join(root,'global'),local=store.file('locks');
  const original=JSON.parse(await readFile(path.join(global,(await readdir(global))[0]!),'utf8'));
  assert.throws(()=>process.kill(original.pid,0),{code:'ESRCH'});
  await owner.acquire(store,'abandoned-device');
  for(const directory of [global,local]){
   const names=await readdir(directory),archived=names.filter(name=>name.includes('.abandoned-'));
   assert.equal(archived.length,1);
   const old=JSON.parse(await readFile(path.join(directory,archived[0]!),'utf8'));
   assert.equal(old.pid,original.pid);
   const live=JSON.parse(await readFile(path.join(directory,names.find(name=>name.endsWith('.json'))!),'utf8'));
   assert.equal(live.pid,process.pid);assert.equal(live.recoveredFrom,old.token);
  }
  await owner.release();
  for(const directory of [global,local])assert.equal((await readdir(directory)).filter(name=>name.endsWith('.json')).length,0);
 }finally{await owner.release();if(prior===undefined)delete process.env.MTEST_DEVICE_LOCK_ROOT;else process.env.MTEST_DEVICE_LOCK_ROOT=prior;await rm(root,{recursive:true,force:true})}
});

test('release refuses a replaced ownership token and keeps the global exclusion until repaired',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-changed-lease-'));
 const prior=process.env.MTEST_DEVICE_LOCK_ROOT;process.env.MTEST_DEVICE_LOCK_ROOT=path.join(root,'global');
 const store=new Store(path.join(root,'workspace')),owner=new DeviceLock();let file='',original='';
 try{
  await owner.acquire(store,'changed-device');
  file=store.file('locks',(await readdir(store.file('locks')))[0]!);original=await readFile(file,'utf8');
  await writeFile(file,JSON.stringify({...JSON.parse(original),token:'replacement-owner'}));
  await assert.rejects(owner.release(),/ownership changed/);
  assert.equal(JSON.parse(await readFile(file,'utf8')).token,'replacement-owner');
  await assert.rejects(new DeviceLock().acquire(new Store(path.join(root,'other')),'changed-device'),/owned by another run/);
  await writeFile(file,original);await owner.release();
 }finally{if(file&&original)await writeFile(file,original);await owner.release();if(prior===undefined)delete process.env.MTEST_DEVICE_LOCK_ROOT;else process.env.MTEST_DEVICE_LOCK_ROOT=prior;await rm(root,{recursive:true,force:true})}
});
