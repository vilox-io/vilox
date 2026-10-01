import assert from 'node:assert/strict';
import {spawn,execFile as callback} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {Store} from '../dist/store.js';
import {Service} from '../dist/service.js';

const serial=process.argv[2];if(!/^emulator-\d+$/.test(serial??''))throw Error('Provide an explicit Android emulator serial');
const exec=promisify(callback),adb=process.env.ANDROID_HOME?path.join(process.env.ANDROID_HOME,'platform-tools/adb'):'/Users/aeatho/Android/sdk/platform-tools/adb';
const command=async args=>(await exec(adb,['-s',serial,...args],{timeout:15000})).stdout.trim();
assert.equal(await command(['get-state']),'device');assert.equal(await command(['shell','getprop','ro.kernel.qemu']),'1');
assert.match(await command(['shell','pm','list','packages','dev.vela.demo']),/^package:dev\.vela\.demo$/m);
const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),output=path.join(repo,'../work/vela-enterprise-goal/host-shutdown',`run-${Date.now()}`);
await mkdir(output,{recursive:true});const store=new Store(path.join(output,'store'));await store.init();const api=new Service(store);
const networkState=async()=>({proxy:await command(['shell','settings','get','global','http_proxy']),reverse:await command(['reverse','--list'])});
const report={serial,scope:'Real HostRunner + scoped emulator session/proxy; fixture child deliberately ignores SIGTERM, no model inference',before:await networkState(),passed:false};
let failure,child,ready;const readyPromise=new Promise(resolve=>{ready=resolve});
api.host.options={terminateTimeoutMs:100,killTimeoutMs:1000,spawn:(_binary,_args,options)=>{
 child=spawn(process.execPath,['-e','process.stdin.resume();process.on("SIGTERM",()=>{});console.log(JSON.stringify({type:"ready"}));setInterval(()=>{},1000);'],options);child.stdout.once('data',ready);return child;
}};
try{
 await api.call('project.save',{id:'diagnostic',name:'Shutdown acceptance fixture',appId:'dev.vela.demo',platform:'android'});
 const source=await api.call('source.import',{name:'fixture.txt',base64:Buffer.from('诊断 App 在前台').toString('base64')});
 await api.call('suite.import',{sourceId:source.sourceId,suite:{id:'suite',projectId:'diagnostic',title:'shutdown fixture',sourceHash:source.hash,sourceName:source.name,createdAt:new Date().toISOString(),cases:[{id:'case',title:'foreground',goal:'test cancellation',steps:['open'],sourceIds:['text'],checks:[{id:'foreground',kind:'foreground',description:'diagnostic foreground',expected:'dev.vela.demo'}]}],coverage:[{sourceId:'text',caseIds:['case'],reason:'controlled fixture'}]}});
 const device={id:serial,name:'Android emulator',platform:'android',kind:'simulator',status:'device'};
 const task=await api.call('host.prepare',{projectId:'diagnostic',sourceId:source.sourceId,suiteId:'suite',device,kind:'run',captureNetwork:true,configureDeviceProxy:true});
 await api.call('host.start',{taskId:task.id,authorizeTaskTools:true});await readyPromise;
 const opened=await api.call('session.case',{_taskId:task.id,suiteId:'suite',caseId:'case',device});
 report.active=await networkState();assert.notDeepEqual(report.active,report.before);
 const began=performance.now();await api.call('host.cancel',{taskId:task.id});await api.host.wait(task.id);report.stopMs=performance.now()-began;
 const ended=await store.get('tasks',task.id),run=await store.get('runs',opened.run.id);
 assert.equal(child.signalCode,'SIGKILL');assert.equal(ended.status,'blocked');assert.equal(ended.executorCleanup.status,'complete');assert.equal(run.status,'cancelled');assert.equal(run.cleanup.status,'complete');assert.equal(api.sessions.has(run.id),false);
 report.task=ended;report.run=run;report.childSignal=child.signalCode;
 await assert.rejects(api.call('session.observe',{_taskId:task.id,runId:run.id}),/任务已结束/);
 report.after=await networkState();assert.deepEqual(report.after,report.before);report.passed=true;
}catch(error){failure=error;report.error=String(error.stack??error)}finally{
 try{await api.close();report.serviceClosed=true}catch(error){report.passed=false;report.cleanupError=String(error);failure??=error}
 report.finalNetwork=await networkState();if(JSON.stringify(report.finalNetwork)!==JSON.stringify(report.before)){report.passed=false;failure??=Error('Network state was not restored');}
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n');console.log(JSON.stringify({report:path.join(output,'report.json'),passed:report.passed,error:report.error}));
}
if(failure)process.exitCode=1;
