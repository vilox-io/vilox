import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,mkdir,readdir,readFile,writeFile,rm} from 'node:fs/promises';
import {spawn} from 'node:child_process';
import os from 'node:os';
import path from 'node:path';
import {AndroidForwardOwner,AndroidForwardOwnershipError} from '../../packages/device/dist/android-forwards.js';
import {AndroidDriver} from '@vela/device/integration';
import {AndroidWebViews} from '../../packages/device/dist/webview.js';
import {bytesHash,id} from '../../packages/device/dist/identity.js';

async function fixture(){
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-forward-owner-')),serial=id('fixture'),prior=process.env.MTEST_DEVICE_LOCK_ROOT;
 process.env.MTEST_DEVICE_LOCK_ROOT=path.join(root,'locks');
 const directory=path.join(root,'records',bytesHash(Buffer.from(serial))),calls:string[][]=[],allocationIntents:unknown[]=[];
 let mappings:string[][]=[],removeFails=false,allocateFails=false;
 const owner=new AndroidForwardOwner(serial,async args=>{
  calls.push(args);
  if(args[1]==='tcp:0'){const records=await readdir(directory);allocationIntents.push(JSON.parse(await readFile(path.join(directory,records.find(name=>name.endsWith('.json'))!),'utf8')));if(allocateFails)throw Error('ADB acknowledgement lost');mappings.push([serial,'tcp:43210',args[2]!]);return Buffer.from('43210\n');}
  if(args[1]==='--list')return Buffer.from(mappings.map(row=>row.join(' ')).join('\n'));
  if(args[1]==='--remove'){if(removeFails)throw Error('ADB remove failed');mappings=mappings.filter(row=>row[1]!==args[2]);return Buffer.alloc(0);}
  throw Error('Unexpected fixture command');
 },path.join(root,'records'));
 const close=async()=>{if(prior===undefined)delete process.env.MTEST_DEVICE_LOCK_ROOT;else process.env.MTEST_DEVICE_LOCK_ROOT=prior;await rm(root,{recursive:true,force:true});};
 const exited=async()=>{
  const child=spawn(process.execPath,['-e','process.exit(0)'],{stdio:'ignore'});
  await new Promise<void>((resolve,reject)=>{child.once('error',reject);child.once('close',code=>code===0?resolve():reject(Error('Fixture exit failed')));});
  assert.throws(()=>process.kill(child.pid!,0),{code:'ESRCH'});return child.pid!;
 };
 return{root,serial,directory,owner,calls,allocationIntents,close,exited,setMappings:(rows:string[][])=>{mappings=rows;},setRemoveFailure:(value:boolean)=>{removeFails=value;},setAllocateFailure:(value:boolean)=>{allocateFails=value;}};
}

test('forward intent is durable before ADB and confirmed ownership is removed on close',async()=>{
 const f=await fixture();try{
  const port=await f.owner.allocate('localabstract:mtest_a11y_v1');assert.equal(port.toString(),'43210\n');
  assert.equal((f.allocationIntents[0] as any).state,'allocating');assert.equal((f.allocationIntents[0] as any).local,undefined);
  const files=await readdir(f.directory);assert.equal(files.filter(name=>name.endsWith('.json')).length,1);
  const record=JSON.parse(await readFile(path.join(f.directory,files[0]!),'utf8'));assert.equal(record.pid,process.pid);assert.equal(record.state,'owned');assert.equal(record.local,'tcp:43210');
  await assert.rejects(f.owner.release('tcp:9999'),/not owned/);await f.owner.close();assert.deepEqual(await readdir(f.directory),[]);assert.equal(f.calls.filter(args=>args[1]==='--remove').length,1);await f.owner.close();
 }finally{await f.close();}
});

test('dead-owner recovery removes only exact tuples and retains foreign or replaced forwards',async()=>{
 const f=await fixture();try{
  const pid=await f.exited();await mkdir(f.directory,{recursive:true});
  const records=[{local:'tcp:42001',remote:'localabstract:mtest_a11y_v1'},{local:'tcp:42002',remote:'localabstract:webview_devtools_remote_12'}];
  for(const value of records){const record={version:1,id:id('forward'),serial:f.serial,pid,state:'owned',...value};await writeFile(path.join(f.directory,record.id+'.json'),JSON.stringify(record));}
  f.setMappings([[f.serial,'tcp:42001','localabstract:mtest_a11y_v1'],[f.serial,'tcp:42002','localabstract:foreign'],['other-device','tcp:42003','localabstract:mtest_a11y_v1']]);
  await f.owner.allocate('localabstract:mtest_a11y_v1');assert.deepEqual(f.calls.filter(args=>args[1]==='--remove'),[['forward','--remove','tcp:42001']]);await f.owner.close();
 }finally{await f.close();}
});

test('unconfirmed dead-owner allocation blocks before any new ADB command',async()=>{
 const f=await fixture();try{
  const record={version:1,id:id('forward'),serial:f.serial,pid:await f.exited(),state:'allocating',remote:'localabstract:mtest_a11y_v1'};
  await mkdir(f.directory,{recursive:true});await writeFile(path.join(f.directory,record.id+'.json'),JSON.stringify(record));
  await assert.rejects(f.owner.allocate(record.remote),/unconfirmed allocation/);assert.deepEqual(f.calls,[]);assert.deepEqual(JSON.parse(await readFile(path.join(f.directory,record.id+'.json'),'utf8')),record);
 }finally{await f.close();}
});

test('live foreign owner is never cleaned up and malformed ownership prevents dispatch',async()=>{
 const f=await fixture();try{
  const record={version:1,id:id('forward'),serial:f.serial,pid:process.pid,state:'owned',local:'tcp:42001',remote:'localabstract:mtest_a11y_v1'};
  await mkdir(f.directory,{recursive:true});await writeFile(path.join(f.directory,record.id+'.json'),JSON.stringify(record));f.setMappings([[f.serial,record.local,record.remote]]);
  await f.owner.allocate(record.remote);assert.equal(f.calls.filter(args=>args[1]==='--remove').length,0);await f.owner.close();
  const originalCalls=f.calls.length;await writeFile(path.join(f.directory,record.id+'.json'),JSON.stringify({...record,serial:'other-device'}));
  await assert.rejects(f.owner.allocate(record.remote),/does not match/);assert.equal(f.calls.length,originalCalls);
 }finally{await f.close();}
});

test('failed removal retains ownership and a later close retries cleanup only',async()=>{
 const f=await fixture();try{
  await f.owner.allocate('localabstract:mtest_a11y_v1');f.setRemoveFailure(true);await assert.rejects(f.owner.close(),/remove failed/);assert.equal((await readdir(f.directory)).length,1);
  f.setRemoveFailure(false);await f.owner.close();assert.deepEqual(await readdir(f.directory),[]);assert.equal(f.calls.filter(args=>args[1]==='tcp:0').length,1);
 }finally{await f.close();}
});

test('uncertain allocation acknowledgement blocks close and further allocation without guessing',async()=>{
 const f=await fixture();try{
  f.setAllocateFailure(true);await assert.rejects(f.owner.allocate('localabstract:mtest_a11y_v1'),/acknowledgement lost/);
  const record=JSON.parse(await readFile(path.join(f.directory,(await readdir(f.directory))[0]!),'utf8'));assert.equal(record.state,'allocating');assert.equal(record.local,undefined);
  await assert.rejects(f.owner.close(),/allocation result is unknown/);await assert.rejects(f.owner.allocate(record.remote),/unconfirmed allocation/);assert.equal(f.calls.length,1);
 }finally{await f.close();}
});

test('changed durable ownership blocks cleanup without removing the current forward',async()=>{
 const f=await fixture();try{
  await f.owner.allocate('localabstract:mtest_a11y_v1');const file=path.join(f.directory,(await readdir(f.directory))[0]!),original=await readFile(file,'utf8'),count=f.calls.length;
  await writeFile(file,JSON.stringify({...JSON.parse(original),remote:'localabstract:replacement'}));
  await assert.rejects(f.owner.close(),/durable ownership changed/);assert.equal(f.calls.length,count);
  await writeFile(file,original);await f.owner.close();assert.equal(f.calls.filter(args=>args[1]==='--remove').length,1);
 }finally{await f.close();}
});

test('ownership failures bypass tree fallbacks and remain actionable in native and WebView consumers',async()=>{
 const failure=new AndroidForwardOwnershipError('unconfirmed allocation requires explicit recovery');
 for(const backend of ['helper','legacy-system'] as const){
  const driver=new AndroidDriver({id:id('fixture'),platform:'android',kind:'simulator',name:'No device fixture',status:'device'},backend),commands:string[][]=[];
  driver.screenState=async()=>({locked:false});
  driver.shell=async args=>{commands.push(args);if(args[0]==='pm')return Buffer.from('package:dev.mtest.helper');if(args[0]==='settings')return Buffer.from('dev.mtest.helper/.TreeService');throw Error('No fallback or extra observation expected');};
  driver.adb=async args=>{commands.push(args);throw failure;};
  await assert.rejects(driver.observe({screenshot:false}),error=>error===failure);assert.deepEqual(commands.map(args=>args[0]),['pm','settings','forward']);
 }
 const commands:string[][]=[];
 const webviews=new AndroidWebViews({shell:async args=>Buffer.from(args[0]==='pidof'?'12':args[0]==='ps'?'12 u0_a12 app.test':'@webview_devtools_remote_12'),adb:async args=>{commands.push(args);throw failure;}},'fixture');
 await assert.rejects(webviews.execute('app.test',{type:'list'}),error=>error===failure);assert.deepEqual(commands,[['forward','tcp:0','localabstract:webview_devtools_remote_12']]);
});
