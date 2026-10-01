import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,readFile,rm} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {AppLogRequest,AppLogBudget,AppLogCancelledError,captureLogProcess,decodeAppLogs,linuxAppLogIdentity,harmonyAppLogWindow,validateAppLogCapture} from '../../packages/device/dist/app-logs.js';
import {compileDeviceCommand} from '../../packages/device/dist/command.js';
import {runtimeFixture} from './support/device-runtime-fixture.js';

test('recent logs retain exact process/time scope and never claim event-channel completeness',()=>{
 const options=AppLogRequest.parse({maxEntries:1}),capture={raw:Buffer.from('100.001 20 21 I tag: older\n101.001 30 31 I tag: foreign\n101.001 20 21 I tag: first\n102.001 20 21 I tag: latest\n'),startedAt:'start',endedAt:'end',endReason:'source-exit' as const,truncated:false};
 const result=decodeAppLogs(capture,'app.test',20,'android-logcat',101,options);assert.equal(result.entries.length,1);assert.match(result.entries[0]!.text,/latest/);assert.equal(result.excludedLines,2);assert.equal(result.truncated,true);assert.equal(result.complete,false);
 const empty=decodeAppLogs({...capture,raw:Buffer.alloc(0)},'app.test',20,'harmony-hilog',101,options);assert.equal(empty.entries.length,0);assert.equal(empty.complete,false);assert.ok(empty.warnings.length);
});

test('logs reject unknown options and CLI exposes the same bounded contract',async()=>{
 for(const value of [{seconds:0},{seconds:121},{maxBytes:262145},{timeoutMs:0},{global:true},{clear:true}])assert.equal(AppLogRequest.safeParse(value).success,false);
 const command=await compileDeviceCommand(['logs','--session-id','owned','--seconds','20','--max-entries','7']);assert.equal(command.method,'logs');assert.equal(command.params!.input.seconds,20);assert.equal(command.params!.input.maxEntries,7);
 await assert.rejects(compileDeviceCommand(['logs','--device','arbitrary','--seconds','10']));
});

test('finite log process preserves byte bounds and partial UTF-8 is explicitly truncated',async()=>{
 const options=AppLogRequest.parse({maxBytes:1024});const capture=await captureLogProcess(process.execPath,['-e',"process.stdout.write('x'.repeat(2048));setInterval(()=>{},1000)"],options);
 assert.equal(capture.raw.length,1024);assert.equal(capture.endReason,'limit');assert.equal(capture.truncated,true);
 const result=decodeAppLogs({...capture,raw:Buffer.concat([Buffer.from('101.0 20 21 I tag: 中文\n'),Buffer.from([0xe4,0xb8])])},'app.test',20,'android-logcat',100,options);assert.equal(result.truncated,true);assert.equal(result.entries.length,1);
 assert.throws(()=>decodeAppLogs({...capture,raw:Buffer.from([0xff])},'app.test',20,'android-logcat',100,options),/有效 UTF-8/);
 assert.throws(()=>decodeAppLogs({...capture,raw:Buffer.from([0xe0,0x80])},'app.test',20,'android-logcat',100,options),/有效 UTF-8/);
});

test('log cancellation waits for process and its descendant before releasing the caller',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-log-owner-')),ready=path.join(root,'ready.json'),abort=new AbortController();let ids:number[]=[];
 try{
  const script=`const fs=require('node:fs');process.on('SIGTERM',()=>{});const c=require('node:child_process').spawn(process.execPath,['-e',"process.on('SIGTERM',()=>{});setInterval(()=>{},1000)"],{stdio:'ignore'});fs.writeFileSync(${JSON.stringify(ready)},JSON.stringify([process.pid,c.pid]));setInterval(()=>{},1000)`;
  const pending=captureLogProcess(process.execPath,['-e',script],AppLogRequest.parse({timeoutMs:5000}),abort.signal);
  const until=Date.now()+3000;while(Date.now()<until){try{ids=JSON.parse(await readFile(ready,'utf8'));break;}catch{}await new Promise(r=>setTimeout(r,10));}assert.equal(ids.length,2);
  abort.abort();await assert.rejects(pending,AppLogCancelledError);
  for(const pid of ids)assert.throws(()=>process.kill(pid,0));
 }finally{for(const pid of ids)try{process.kill(pid,'SIGKILL');}catch{}await rm(root,{recursive:true,force:true});}
});

test('log timeout does not return a false successful partial capture',async()=>{
 await assert.rejects(captureLogProcess(process.execPath,['-e','setInterval(()=>{},1000)'],AppLogRequest.parse({timeoutMs:200})),/超过预算/);
});

test('a byte limit remains the first stop reason while SIGTERM cleanup exceeds the deadline',async()=>{
 const capture=await captureLogProcess(process.execPath,['-e',"process.on('SIGTERM',()=>{});process.stdout.write('x'.repeat(2048));setInterval(()=>{},1000)"],AppLogRequest.parse({maxBytes:1024,timeoutMs:200}));
 assert.equal(capture.endReason,'limit');assert.equal(capture.raw.length,1024);
});

test('whole-operation budget owns an in-flight probe until it settles and starts no later probe',async()=>{
 const budget=new AppLogBudget(100);let release!:()=>void,returned=false;
 try{
  const pending=budget.read(async()=>{await new Promise<void>(r=>{release=r;});returned=true;return 'late';});
  await new Promise(r=>setTimeout(r,120));assert.equal(budget.controller.signal.aborted,true);assert.equal(returned,false);
  release();await assert.rejects(pending,/整次读取超过预算/);
  let dispatched=false;await assert.rejects(budget.read(async()=>{dispatched=true;}),/超过预算/);assert.equal(dispatched,false);
 }finally{budget.close();}
});

test('cancellation remains the first budget stop reason during slow cleanup',async()=>{
 const abort=new AbortController(),budget=new AppLogBudget(100,abort.signal);
 try{
  const reading=budget.read(async()=>{abort.abort();await new Promise(r=>setTimeout(r,120));});
  await assert.rejects(reading,AppLogCancelledError);
 }finally{budget.close();}
});

test('capture contract refuses foreign identity, altered bytes and malformed extension results',()=>{
 const options=AppLogRequest.parse({}),at=new Date().toISOString();
 const capture=decodeAppLogs({raw:Buffer.from('101.0 20 21 I tag: valid\n'),startedAt:at,endedAt:at,endReason:'source-exit',truncated:false},'app.test',20,'android-logcat',100,options);
 assert.deepEqual(validateAppLogCapture(capture,'app.test','android',options),capture);
 for(const changed of [{appId:'foreign'},{pid:21},{bytes:1},{sha256:'0'.repeat(64)},{complete:true},{extra:true},{source:'harmony-hilog'}])assert.throws(()=>validateAppLogCapture({...capture,...changed},'app.test','android',options));
});

test('native timeout aborts logs but retains cancellation ownership and lease until driver settlement',async()=>{
 const {runtime,driver,session}=await runtimeFixture(100);let release!:()=>void;
 try{
  let signal!:AbortSignal;(driver as any).logs=async(_app:string,_options:any,owned:AbortSignal)=>{signal=owned;await new Promise<void>(r=>{release=r;});throw new AppLogCancelledError('stopped');};
  const receipt=await runtime.execute(session.id,'pending-logs','logs',{});assert.equal(receipt.errorCode,'NATIVE_TIMEOUT');assert.equal(signal.aborted,true);assert.ok(runtime.session(session.id).readAbort);
  await assert.rejects(runtime.close(session.id),/尚未结束/);assert.equal(driver.closed,false);
  release();await new Promise(r=>setTimeout(r,0));assert.equal(runtime.session(session.id).readAbort,undefined);
  await runtime.close(session.id);assert.equal(driver.closed,true);
 }finally{release?.();await runtime.shutdown();}
});

test('session close aborts an active log read and waits for its cleanup',async()=>{
 const {runtime,driver,session}=await runtimeFixture(5000);let entered!:()=>void;const started=new Promise<void>(r=>{entered=r;});let stopped=false;
 try{
  (driver as any).logs=async(_app:string,_options:any,signal:AbortSignal)=>{entered();await new Promise<void>(r=>signal.addEventListener('abort',()=>r(),{once:true}));await new Promise(r=>setTimeout(r,20));stopped=true;throw new AppLogCancelledError('stopped');};
  const reading=runtime.execute(session.id,'close-logs','logs',{});await started;await runtime.close(session.id);assert.equal(stopped,true);assert.equal((await reading).status,'cancelled');assert.equal(driver.closed,true);
 }finally{await runtime.shutdown();}
});

test('process lookup never silently selects a global or foreign App log source',async()=>{
 await assert.rejects(linuxAppLogIdentity(async()=>'', 'app.test',true),/主进程不可用/);
 await assert.rejects(linuxAppLogIdentity(async args=>args[0]==='pidof'?'42':args[0]==='am'?'0':args[1]?.endsWith('cmdline')?'foreign\0':'', 'app.test',true),/缺失或不唯一/);
});

test('Harmony elapsed start bound accounts for sysinfo rounding and refuses malformed PID/time output',async()=>{
 const shell=(output:string)=>async(args:string[])=>args[0]==='date'?'10000.5':output;
 assert.equal(await harmonyAppLogWindow(shell(' 20 00:10\n'),20,120),9991.5);
 assert.equal(await harmonyAppLogWindow(shell('20 01:00:00'),20,120),9880.5);
 assert.equal(await harmonyAppLogWindow(shell('20 1-02:03:04'),20,120),9880.5);
 for(const output of ['21 00:10','20 00:60','20 1-24:00:00','20 1-00:10','20 00:10\n21 00:11','Permission denied',''])await assert.rejects(harmonyAppLogWindow(shell(output),20,120),/证据不可用/);
});

test('Runtime logs share ownership, cancellation and receipts without sending UI actions',async()=>{
 const {runtime,driver,session}=await runtimeFixture(5000);
 try{
  assert.equal((await runtime.execute(session.id,'unsupported','logs',{})).status,'rejected');
  let entered!:()=>void;const started=new Promise<void>(r=>{entered=r;});let stopped=false;
  (driver as any).logs=async(appId:string,options:any,signal:AbortSignal)=>{assert.equal(appId,driver.appId);entered();await new Promise<void>(resolve=>signal.addEventListener('abort',()=>{stopped=true;resolve();},{once:true}));throw new AppLogCancelledError('cancelled after stopping');};
  const reading=runtime.execute(session.id,'owned-logs','logs',{});await started;runtime.cancel(session.id);const result=await reading;assert.equal(result.status,'cancelled');assert.equal(stopped,true);assert.equal(driver.actions.length,0);
  await runtime.close(session.id);await assert.rejects(runtime.execute(session.id,'closed-logs','logs',{}),/closed|结束|会话/);
 }finally{await runtime.shutdown();}
});

test('follow owns a real continuous child for its duration and refuses early EOF or invalid budgets',async()=>{
 const captureId='logs_'+'4'.repeat(32),options=AppLogRequest.parse({mode:'follow',captureId,durationMs:1000,timeoutMs:3000});
 for(const bad of [{mode:'follow'},{mode:'follow',captureId,durationMs:1000,timeoutMs:1000},{mode:'recent',durationMs:1000},{captureId:'foreign'}])assert.equal(AppLogRequest.safeParse(bad).success,false);
 const before=performance.now(),capture=await captureLogProcess(process.execPath,['-e',"process.stdout.write('101.0 20 21 I tag: begun\\n');setInterval(()=>{},1000)"],options);
 assert.equal(capture.endReason,'duration');assert.ok(performance.now()-before>=1000);assert.equal(capture.truncated,false);
 const result=decodeAppLogs(capture,'app.test',20,'android-logcat',100,options);assert.equal(validateAppLogCapture(result,'app.test','android',options).captureId,captureId);assert.equal(result.complete,false);
 assert.throws(()=>validateAppLogCapture({...result,captureId:'logs_'+'5'.repeat(32)},'app.test','android',options));
 await assert.rejects(captureLogProcess(process.execPath,['-e','process.exit()'],options),/提前结束/);
});

test('exact log cancellation rejects a different capture without touching the owned read',async()=>{
 const {runtime,driver,session}=await runtimeFixture(5000),captureId='logs_'+'6'.repeat(32);let entered!:()=>void;const started=new Promise<void>(r=>{entered=r;});let signal!:AbortSignal;
 try{(driver as any).logs=async(_app:string,_options:any,owned:AbortSignal)=>{signal=owned;entered();await new Promise<void>(r=>owned.addEventListener('abort',()=>r(),{once:true}));throw new AppLogCancelledError('exact capture stopped');};
  const pending=runtime.execute(session.id,'owned-follow','logs',{mode:'follow',captureId,durationMs:1000,timeoutMs:4000});await started;
  assert.throws(()=>runtime.cancelLogs(session.id,'logs_'+'7'.repeat(32)),/没有活跃日志采集/);assert.equal(signal.aborted,false);
  assert.equal(runtime.cancelLogs(session.id,captureId).cancelRequested,true);assert.equal((await pending).status,'cancelled');assert.throws(()=>runtime.cancelLogs(session.id,captureId),/没有活跃日志采集/);await runtime.close(session.id);
 }finally{await runtime.shutdown();}
});

test('follow duration remains the first stop reason when a terminating child emits more output',async()=>{
 const options=AppLogRequest.parse({mode:'follow',captureId:'logs_'+'8'.repeat(32),durationMs:1000,timeoutMs:3000,maxBytes:1024});
 const capture=await captureLogProcess(process.execPath,['-e',"process.on('SIGTERM',()=>{process.stdout.write('x'.repeat(2048));process.exit(0)});setInterval(()=>{},1000)"],options);
 assert.equal(capture.endReason,'duration');assert.equal(capture.truncated,false);assert.equal(capture.raw.length,0);
});
