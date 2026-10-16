import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,readdir,readFile,rm} from 'node:fs/promises';
import {spawn} from 'node:child_process';
import {pathToFileURL} from 'node:url';
import os from 'node:os';
import path from 'node:path';
import {DeviceLock} from '@vilox/device/integration';

test('a worker exiting before its lease write never publishes an empty device owner',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-lease-publication-')),locks=path.join(root,'machine'),previous=process.env.VILOX_DEVICE_LOCK_ROOT;
 const source=`import fs from 'node:fs';import {syncBuiltinESMExports} from 'node:module';
const original=fs.promises.open;fs.promises.open=async(...args)=>{const handle=await original(...args);if(String(args[0]).startsWith(${JSON.stringify(locks)}))return new Proxy(handle,{get:(target,key)=>key==='writeFile'?()=>process.exit(77):typeof target[key]==='function'?target[key].bind(target):target[key]});return handle;};syncBuiltinESMExports();
const {DeviceLock}=await import(${JSON.stringify(pathToFileURL(path.resolve('packages/device/dist/lease.js')).href)});await new DeviceLock({globalOnly:true}).acquire({file:(...parts)=>${JSON.stringify(root)}+'/'+parts.join('/')},'publication-fixture');`;
 try{
  const child=spawn(process.execPath,['--input-type=module','-e',source],{env:{...process.env,VILOX_DEVICE_LOCK_ROOT:locks},stdio:['ignore','ignore','pipe']});let error='';child.stderr.on('data',b=>error+=b);
  const code=await new Promise<number|null>((resolve,reject)=>{child.once('error',reject);child.once('close',resolve);});assert.equal(code,77,error);
  assert.equal((await readdir(locks)).filter(name=>name.endsWith('.json')).length,0,'No incomplete owner may become visible');
  process.env.VILOX_DEVICE_LOCK_ROOT=locks;const lock=new DeviceLock({globalOnly:true});await lock.acquire({file:(...parts)=>path.join(root,...parts)},'publication-fixture');
  try{const name=(await readdir(locks)).find(name=>name.endsWith('.json'))!;const owner=JSON.parse(await readFile(path.join(locks,name),'utf8'));assert.equal(owner.deviceId,'publication-fixture');assert.equal(owner.pid,process.pid);}finally{await lock.release();}
 }finally{if(previous===undefined)delete process.env.VILOX_DEVICE_LOCK_ROOT;else process.env.VILOX_DEVICE_LOCK_ROOT=previous;await rm(root,{recursive:true,force:true});}
});
