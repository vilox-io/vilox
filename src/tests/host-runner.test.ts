import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,writeFile,chmod,rm,access} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {Store} from '../store.js';
import {HostRunner as ProductHostRunner} from '../host-runner.js';
import {spawn,type ChildProcess} from 'node:child_process';
import {Service} from '../service.js';

// Process-lifecycle fixtures do not query an installed coding host.
class HostRunner extends ProductHostRunner {
 constructor(...[store,cleanup,options]:ConstructorParameters<typeof ProductHostRunner>){
  super(store,cleanup,{checkDependency:async()=>{},...options});
 }
}

test('missing OOPS blocks managed execution before workspace creation or spawn',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-oops-')),store=new Store(root);await store.init();
 await store.put('tasks','task',{id:'task',kind:'plan',status:'pending'});
 let spawns=0;
 const host=new HostRunner(store,undefined,{checkDependency:async()=>{throw Error('VELA_OOPS_REQUIRED');},spawn:()=>{spawns++;throw Error('must not spawn');}});
 try{
  await assert.rejects(host.start('task'),/VELA_OOPS_REQUIRED/);
  assert.equal(spawns,0);assert.equal((await store.get<any>('tasks','task')).status,'pending');
  await assert.rejects(access(store.file('host-workspace')),{code:'ENOENT'});
 }finally{await host.close();await rm(root,{recursive:true,force:true});}
});

test('executor cleanup failure is reported and cannot leave a task running after process exit',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-exit-')),store=new Store(root);await store.init();
 const script=path.join(root,'fixture-executor');await writeFile(script,'#!/usr/bin/env node\nprocess.stdin.resume();process.stdin.on("end",()=>process.exit(0));\n');await chmod(script,0o700);
 const previous=process.env.MTEST_CODEX_PATH;process.env.MTEST_CODEX_PATH=script;
 let fail=true;const host=new HostRunner(store,async()=>{if(fail)throw Error('fixture proxy restore failed')});
 await store.put('tasks','task',{id:'task',kind:'run',status:'pending'});
 try{
  await host.start('task');await assert.rejects(host.wait('task'),/proxy restore failed/);
  const task=await store.get<any>('tasks','task');assert.equal(task.status,'blocked');assert.match(task.error,/proxy restore failed/);
 }finally{fail=false;await host.close();if(previous===undefined)delete process.env.MTEST_CODEX_PATH;else process.env.MTEST_CODEX_PATH=previous;await rm(root,{recursive:true,force:true})}
});

async function processFixture(code:string,options:ConstructorParameters<typeof HostRunner>[2]={},cleanup?:()=>Promise<void>){
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-child-')),store=new Store(root);await store.init();
 await store.put('tasks','task',{id:'task',kind:'run',status:'pending'});
 let child:ChildProcess|undefined,ready!:()=>void,notReady!:(error:Error)=>void;const readyPromise=new Promise<void>((resolve,reject)=>{ready=resolve;notReady=reject});void readyPromise.catch(()=>{});
 const host=new HostRunner(store,cleanup,{terminateTimeoutMs:80,killTimeoutMs:500,...options,spawn:(_binary,_args,spawnOptions)=>{
  child=spawn(process.execPath,['-e',code],spawnOptions);child.stdout?.once('data',ready);child.once('error',notReady);child.once('close',(code,signal)=>notReady(new Error(`Fixture exited before readiness: ${code??signal}`)));return child;
 }});
 return{store,host,ready:readyPromise,get child(){return child!},async close(){await host.close();await rm(root,{recursive:true,force:true})}};
}
const stubborn='process.stdin.resume();process.on("SIGTERM",()=>{});console.log(JSON.stringify({type:"ready"}));setInterval(()=>{},1000);';

test('cancel escalates an unresponsive owned process and waits for exit before cleanup',async()=>{
 let exitedAtCleanup=false;const f=await processFixture(stubborn,{},async()=>{exitedAtCleanup=f.child.exitCode!==null||f.child.signalCode!==null});
 try{await f.host.start('task');await f.ready;const began=performance.now();f.host.cancel('task');await f.host.wait('task');assert.equal(f.child.signalCode,'SIGKILL');assert.equal(exitedAtCleanup,true);assert.ok(performance.now()-began<2500);assert.equal((await f.store.get<any>('tasks','task')).status,'blocked');}finally{await f.close()}
});
test('idle timeout uses the same bounded shutdown and records its cause',async()=>{
 // The idle deadline includes child startup; allow Node to become ready under the full suite's load.
 const f=await processFixture(stubborn,{idleTimeoutMs:1500,idlePollMs:20});
 try{await f.host.start('task');await f.ready;await f.host.wait('task');assert.equal(f.child.signalCode,'SIGKILL');assert.match((await f.store.get<any>('tasks','task')).error,/空闲期限/);}finally{await f.close()}
});
test('task deadline is independent of continuing progress events',async()=>{
 // Startup counts toward the task deadline. Leave time for actual progress under suite load.
 const f=await processFixture(stubborn+'setInterval(()=>console.log(JSON.stringify({type:"tick"})),20);',{taskTimeoutMs:1500,idleTimeoutMs:2000});
 try{await f.host.start('task');await f.ready;await f.host.wait('task');assert.equal(f.child.signalCode,'SIGKILL');assert.match((await f.store.get<any>('tasks','task')).error,/time budget/);assert.ok((await f.store.events('task')).filter(e=>e.type==='host_event'&&(e.data as any).type==='tick').length>=2,'continuing progress must actually precede the task deadline');}finally{await f.close()}
});
test('closing during asynchronous startup prevents a later child spawn',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-start-')),store=new Store(root);await store.init();await store.put('tasks','task',{id:'task',kind:'plan',status:'pending'});
 let entered!:()=>void,release!:()=>void,spawns=0;const reading=new Promise<void>(resolve=>{entered=resolve}),gate=new Promise<void>(resolve=>{release=resolve});const get=store.get.bind(store);let held=false;
 store.get=async(...args:Parameters<typeof store.get>)=>{if(args[0]==='tasks'&&!held){held=true;entered();await gate;}return get(...args)};
 const host=new HostRunner(store,undefined,{spawn:()=>{spawns++;throw Error('must not spawn')}});
 const starting=host.start('task');const rejected=assert.rejects(starting,/启动前已停止/);await reading;const stopping=host.close();assert.strictEqual(host.close(),stopping);release();
 try{await rejected;await stopping;assert.equal(spawns,0);assert.equal((await store.get<any>('tasks','task')).status,'blocked');await assert.rejects(host.start('task'),/关闭/);}finally{await host.close();await rm(root,{recursive:true,force:true})}
});
test('executor events retain split UTF-8 and a final line without newline',async()=>{
 const code='process.stdin.resume();process.stdin.on("end",()=>{const b=Buffer.from(JSON.stringify({type:"message",text:"汉字"}));const at=b.indexOf(Buffer.from("汉"))+1;process.stdout.write(b.subarray(0,at));setTimeout(()=>process.stdout.write(b.subarray(at)),20);});';
 const f=await processFixture(code);
 try{await f.host.start('task');await f.host.wait('task');const events=await f.store.events('task');assert.equal(events.filter(e=>e.type==='host_protocol_error').length,0);assert.equal((events.find(e=>e.type==='host_event')?.data as any).text,'汉字');}finally{await f.close()}
});
test('service cleanup attempts all owned sessions and reports failures instead of swallowing them',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-cleanup-')),store=new Store(root);await store.init();const api=new Service(store);const attempted:string[]=[];
 await store.put('tasks','task',{ownedRunIds:['first','second']});await store.put('runs','second',{status:'completed',cleanup:{status:'complete'}});
 api.sessions.has=()=>true;api.sessions.cancel=async id=>{attempted.push(id);if(id==='first')throw Error('restore rejected');return await store.get('runs',id)};
 try{await assert.rejects((api as any).cleanupHostTask('task'),/restore rejected/);assert.deepEqual(attempted,['first','second']);}finally{await api.close();await rm(root,{recursive:true,force:true})}
});
test('normal submitted results survive cleanup while failed cleanup preserves known test failures',async()=>{
 for(const failedCleanup of [false,true]){
  const f=await processFixture('process.stdin.resume();process.stdin.on("end",()=>process.exit(0));',{},async()=>{
   await f.store.put('tasks','task',{id:'task',status:'completed',verdict:failedCleanup?'failed':'passed'});
   if(failedCleanup)throw Error('cleanup rejected');
  });
  try{await f.host.start('task');if(failedCleanup)await assert.rejects(f.host.wait('task'),/cleanup rejected/);else await f.host.wait('task');const saved=await f.store.get<any>('tasks','task');assert.equal(saved.status,failedCleanup?'blocked':'completed');assert.equal(saved.verdict,failedCleanup?'failed':'passed');assert.equal(saved.executorCleanup.status,failedCleanup?'failed':'complete');}
  finally{if(failedCleanup)(f.host as any).cleanup=undefined;await f.close()}
 }
});
test('an exited executor cannot leave an owned descendant holding its output pipes',async()=>{
 const code='process.stdin.resume();const c=require("node:child_process").spawn(process.execPath,["-e",`process.on("SIGTERM",()=>{});process.send("ready");setInterval(()=>{},1000);`],{stdio:["ignore","inherit","inherit","ipc"]});c.on("message",()=>{console.log(JSON.stringify({type:"descendant",pid:c.pid}));process.exit(0);});';
 const f=await processFixture(code);
 try{
  await f.host.start('task');await f.host.wait('task');const events=await f.store.events('task');const pid=(events.find(e=>e.type==='host_event')?.data as any)?.pid;assert.ok(Number.isInteger(pid));
  let alive=true;for(let attempt=0;attempt<20&&alive;attempt++){try{process.kill(pid,0);await new Promise(resolve=>setTimeout(resolve,20));}catch(error:any){assert.equal(error.code,'ESRCH');alive=false;}}
  assert.equal(alive,false,'owned descendant must actually exit');
 }finally{await f.close()}
});
test('spawn failure closes cleanly and preserves its diagnostic',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-spawn-')),store=new Store(root);await store.init();await store.put('tasks','task',{id:'task',kind:'plan',status:'pending'});
 const host=new HostRunner(store,undefined,{spawn:(_binary,_args,options)=>spawn(path.join(root,'missing-executable'),[],options)});
 try{await host.start('task');await host.wait('task');const saved=await store.get<any>('tasks','task');assert.equal(saved.status,'blocked');assert.match(saved.error,/ENOENT/);}finally{await host.close();await rm(root,{recursive:true,force:true})}
});
test('a synchronous spawn error cannot leave a running task without a child',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-spawn-sync-')),store=new Store(root);await store.init();await store.put('tasks','task',{id:'task',kind:'plan',status:'pending'});
 const host=new HostRunner(store,undefined,{spawn:()=>{throw Error('spawn rejected')}});
 try{await assert.rejects(host.start('task'),/spawn rejected/);const saved=await store.get<any>('tasks','task');assert.equal(saved.status,'blocked');assert.match(saved.error,/spawn rejected/);}finally{await host.close();await rm(root,{recursive:true,force:true})}
});
test('event archive failure stops execution and remains visible after child exit',async()=>{
 const f=await processFixture(stubborn);const event=f.store.event.bind(f.store);
 f.store.event=async()=>{throw Error('disk failure')};
 try{await f.host.start('task');await f.host.wait('task');const saved=await f.store.get<any>('tasks','task');assert.equal(saved.status,'blocked');assert.match(saved.error,/archive failed/);assert.equal(f.child.signalCode,'SIGKILL');}finally{f.store.event=event;await f.close()}
});

test('executor receives the authorized running task snapshot on stdin',async()=>{
 const code='let input="";process.stdin.setEncoding("utf8");process.stdin.on("data",chunk=>input+=chunk);process.stdin.on("end",()=>console.log(JSON.stringify({type:"bootstrap_test",input})));';
 const f=await processFixture(code);
 try{
  await f.store.put('tasks','task',{id:'task',kind:'run',status:'pending',device:{id:'emulator-fixture'},allowAccountActions:false,request:'Only read the test page'});
  await f.host.start('task');await f.host.wait('task');
  const data=(await f.store.events('task')).find(e=>e.type==='host_event'&&(e.data as any).type==='bootstrap_test')?.data as any;
  const payload=data.input.split('<vela_task_data>\n')[1].split('\n</vela_task_data>')[0];
  const task=JSON.parse(payload);assert.equal(task.id,'task');assert.equal(task.status,'running');assert.equal(task.allowAccountActions,false);assert.equal(task.device.id,'emulator-fixture');assert.ok(task.startedAt);
 }finally{await f.close()}
});
