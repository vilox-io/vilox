import test from 'node:test';
import assert from 'node:assert/strict';
import {execFile} from 'node:child_process';
import {mkdtemp,readFile,rm} from 'node:fs/promises';
import {createServer} from 'node:http';
import os from 'node:os';
import path from 'node:path';
import {promisify} from 'node:util';
import {Store} from '../store.js';
const exec=promisify(execFile);
const entries=['dist/cli.js','packages/cli/bin/vela.mjs'];
for(const entry of entries){
 test(`${entry}: leading workspace options preserve device and case command routing`,async()=>{
  for(const option of [['--home','/tmp/vela routing fixture'],['--home=/tmp/vela routing fixture']]){
   for(const command of [['device','--help'],['case','validate','--help'],['test','--help']]){
    const before=await exec(process.execPath,[entry,...option,...command]);
    const after=await exec(process.execPath,[entry,...command,...option]);
    assert.equal(before.stdout,after.stdout);assert.equal(before.stderr,'');
    assert.match(before.stdout,command[0]==='device'?/Vela Device/:/vela test/);
   }
  }
 });
 test(`${entry}: missing workspace value rejects without running a command`,async()=>{
  await assert.rejects(exec(process.execPath,[entry,'--home']),error=>{
   assert.match((error as any).stderr,/--home requires a path/);assert.equal((error as any).code,1);return true;
  });
 });
}
test('vela task starts and closes its own local service when the desktop is not open',async()=>{
 const home=await mkdtemp(path.join(os.tmpdir(),'vela-standalone-task-'));
 await assert.rejects(exec(process.execPath,['dist/cli.js','--home',home,'task','']),error=>{
  assert.match((error as any).stderr,/请描述要验证的行为/);return true;
 });
 await assert.rejects(exec(process.execPath,['dist/cli.js','--home',home,'work','missing']),error=>{
  assert.match((error as any).stderr,/ENOENT/);
  assert.doesNotMatch((error as any).stderr,/service.*already|lease.*owned/i);
  return true;
 });
});
test('vela work recovers a refused stale endpoint and releases its local workspace lease',async()=>{
 const home=await mkdtemp(path.join(os.tmpdir(),'vela-stale-work-service-')),store=new Store(home);
 const server=createServer();
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));
 const url=`http://127.0.0.1:${(server.address() as import('node:net').AddressInfo).port}`;
 await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));
 try{
  await store.put('runtime','service',{url,token:'test-stale-endpoint'});
  await assert.rejects(exec(process.execPath,['dist/cli.js','--home',home,'work','missing']),error=>{
   assert.match((error as any).stderr,/ENOENT/);return true;
  });
  assert.notEqual((await store.get<any>('runtime','service')).url,url);
  await assert.rejects(readFile(store.file('runtime','owner.json')),error=>(error as any).code==='ENOENT');
 }finally{await rm(home,{recursive:true,force:true});}
});
test('vela work preserves an uncertain existing service instead of starting another service',async()=>{
 const home=await mkdtemp(path.join(os.tmpdir(),'vela-uncertain-work-service-')),store=new Store(home);
 const server=createServer((_request,response)=>response.destroy());
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));
 const endpoint={url:`http://127.0.0.1:${(server.address() as import('node:net').AddressInfo).port}`,token:'test-uncertain-endpoint'};
 try{
  await store.put('runtime','service',endpoint);
  await assert.rejects(exec(process.execPath,['dist/cli.js','--home',home,'work','missing']),error=>{
   assert.match((error as any).stderr,/现有 Vela 服务状态无法确认/);return true;
  });
  assert.deepEqual(await store.get('runtime','service'),endpoint);
  await assert.rejects(readFile(store.file('runtime','owner.json')),error=>(error as any).code==='ENOENT');
 }finally{
  await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));
  await rm(home,{recursive:true,force:true});
 }
});
