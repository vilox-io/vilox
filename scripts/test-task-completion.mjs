import assert from 'node:assert/strict';
import {execFile as callback} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {Store} from '../dist/store.js';
import {Service} from '../dist/service.js';

// Production session/check/completion path on an explicit emulator; no model or physical device.
const serial=process.argv[2];
if(!/^emulator-\d+$/.test(serial??''))throw Error('Usage: node scripts/test-task-completion.mjs emulator-N');
const exec=promisify(callback),adb=process.env.ANDROID_HOME?path.join(process.env.ANDROID_HOME,'platform-tools/adb'):'/Users/aeatho/Android/sdk/platform-tools/adb';
const command=async args=>(await exec(adb,['-s',serial,...args],{timeout:15000})).stdout.trim();
assert.equal(await command(['get-state']),'device');assert.equal(await command(['shell','getprop','ro.kernel.qemu']),'1');
assert.match(await command(['shell','pm','list','packages','dev.vela.demo']),/^package:dev\.vela\.demo$/m);
const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const output=path.join(repo,'../work/vela-enterprise-goal/task-completion',`run-${Date.now()}`);
await mkdir(output,{recursive:true});
const store=new Store(path.join(output,'store'));await store.init();const api=new Service(store);
const report={serial,scope:'Controlled Demo, production scoped session and completion APIs; no autonomous model or Bilibili business acceptance',checks:[],passed:false};
let failure;
try{
 await api.call('project.save',{id:'diagnostic',name:'Completion acceptance fixture',appId:'dev.vela.demo',platform:'android'});
 const source=await api.call('source.import',{name:'completion-fixture.txt',base64:Buffer.from('诊断面板点击后显示点击成功。负控故意期待不存在的文本。').toString('base64')});
 const suite={id:'completion-suite',projectId:'diagnostic',title:'positive and negative controls',sourceHash:source.hash,sourceName:source.name,createdAt:new Date().toISOString(),cases:['positive','negative'].map(id=>({id,title:id,goal:'verify independent text verdict',execution:{launch:'restart',reason:'Controlled positive/negative fixture requires the initial Demo page',sourceIds:['text']},steps:['open diagnostic panel','click test button'],sourceIds:['text'],checks:[{id:'text',kind:'ui_text',description:'frozen text',expected:id==='positive'?'点击成功':'VELA_NEGATIVE_CONTROL_NOT_PRESENT',sourceIds:['text']}]})),coverage:[{sourceId:'text',caseIds:['positive','negative'],reason:'controlled acceptance fixture'}]};
 await api.call('suite.import',{sourceId:source.sourceId,suite});
 const device={id:serial,name:'Android emulator',platform:'android',kind:'simulator',status:'device'};
 const task=await api.call('host.prepare',{projectId:'diagnostic',sourceId:source.sourceId,suiteId:suite.id,device,kind:'run',captureNetwork:false});
 // Fixture executor replaces only the model process; tool ownership and device execution remain production code.
 await store.put('tasks',task.id,{...task,status:'running'});
 const scoped=(method,input)=>api.call(method,{...input,_taskId:task.id});
 const runIds=[];
 for(const caseId of ['positive','negative']){
  const start=performance.now();
  const opened=await scoped('session.case',{suiteId:suite.id,caseId,device});const runId=opened.run.id;runIds.push(runId);
  const batch=await scoped('session.batch',{runId,steps:[{type:'tap',selector:{text:'设备诊断面板'},timeoutMs:5000},{type:'wait_for',selector:{text:'点击验证'},timeoutMs:5000},{type:'tap',selector:{text:'点击验证'},timeoutMs:5000},{type:'wait_for',selector:{text:'点击成功'},timeoutMs:5000}]});
  assert.equal(batch.status,'completed');
  const run=await scoped('session.finish',{runId});
  assert.equal(run.verdict,caseId==='positive'?'passed':'failed');assert.equal(run.cleanup.status,'complete');
  report.checks.push({caseId,runId,verdict:run.verdict,check:run.results[0].checks[0],elapsedMs:performance.now()-start,cleanup:run.cleanup});
 }
 const done=await scoped('host.complete',{runIds,summary:'Controlled emulator positive and negative acceptance'});
 assert.equal(done.status,'completed');assert.equal(done.verdict,'failed');
 report.task={id:done.id,status:done.status,verdict:done.verdict,runIds:done.runIds};report.passed=true;
}catch(error){failure=error;report.error=String(error.stack??error)}finally{
 try{await api.close();report.serviceClosed=true}catch(error){report.passed=false;report.cleanupError=String(error);failure??=error}
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n');
 console.log(JSON.stringify({report:path.join(output,'report.json'),passed:report.passed,error:report.error}));
}
if(failure)process.exitCode=1;
