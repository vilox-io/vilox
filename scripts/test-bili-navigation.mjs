import assert from 'node:assert/strict';
import {execFile} from 'node:child_process';import {promisify} from 'node:util';
import {mkdir,writeFile,readFile} from 'node:fs/promises';import path from 'node:path';import {fileURLToPath} from 'node:url';
import {Service} from '../dist/service.js';import {Store} from '../dist/store.js';import {SuiteSchema} from '../dist/contracts.js';import {adbPath} from '../packages/device/dist/index.js';
const serial=process.argv[2],suitePath=process.argv[3];assert.match(serial??'',/^emulator-\d+$/,'explicit emulator required');assert.ok(suitePath,'Provide the frozen suite JSON');
const exec=promisify(execFile),adb=await adbPath();assert.equal((await exec(adb,['-s',serial,'shell','getprop','ro.kernel.qemu'])).stdout.trim(),'1');
const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),output=path.join(repo,'../work/vela-enterprise-goal/check-observation',`navigation-${Date.now()}`);await mkdir(output,{recursive:true});
const store=new Store(path.join(output,'store'));await store.init();const service=new Service(store);
const report={scope:'Deterministic Bilibili search round-trip through public sessions/batch/frozen checks; no model, Mock, account or content actions',serial,runs:[],passed:false};let failure;
const start=performance.now();
try{
 const suite=SuiteSchema.parse(JSON.parse(await readFile(suitePath,'utf8')));assert.equal(suite.cases.length,1);assert.equal(suite.cases[0].checks.length,3);
 const testCase=suite.cases[0],visible=testCase.checks.find(c=>c.elementState==='visible'&&c.elementSelector?.role==='textbox'),editable=testCase.checks.find(c=>c.elementState==='editable'),home=testCase.checks.find(c=>c.elementSelector?.text==='For You');
 assert.ok(visible&&editable&&home);assert.equal(home.phase,'final');
 await service.call('project.save',{id:suite.projectId,name:'Bilibili navigation',appId:'tv.danmaku.bili',platform:'android'});await store.put('suites',suite.id,suite,true);
 const device={id:serial,name:'API33 emulator',platform:'android',kind:'simulator',status:'device'};
 for(let iteration=0;iteration<3;iteration++){
  const began=performance.now(),opened=await service.call('session.case',{suiteId:suite.id,caseId:testCase.id,device});const runId=opened.run.id;
  assert.ok(opened.observation.elements.some(e=>e.resourceId==='tv.danmaku.bili:id/expand_search'),'Current home must expose the independently observed search entry');
  const first=await service.call('session.batch',{runId,steps:[{type:'tap',selector:{resourceId:'tv.danmaku.bili:id/expand_search'},timeoutMs:5000},{type:'wait_for',selector:{role:'textbox'},timeoutMs:5000},{type:'check',checkId:visible.id},{type:'check',checkId:editable.id},{type:'back'}]});
  assert.equal(first.status,'completed',first.reason);
  const observation=first.observation;
  if(!observation.elements.some(e=>e.text==='For You')){
   assert.equal(observation.appId,'tv.danmaku.bili');assert.ok(observation.elements.some(e=>e.role==='textbox'),'second back requires a fresh search-page observation');
   const back=await service.call('session.batch',{runId,steps:[{type:'back'}]});assert.equal(back.status,'completed',back.reason);
  }
  const finished=await service.call('session.batch',{runId,steps:[{type:'wait_for',selector:{text:'For You'},timeoutMs:5000}],finish:true});assert.equal(finished.status,'completed',finished.reason);
  const run=finished.run,events=await store.events(runId),checks=run.results[0].checks;
  report.runs.push({runId,elapsedMs:performance.now()-began,verdict:run.verdict,cleanup:run.cleanup,checks,observations:events.filter(e=>e.type==='observation').map(e=>({id:e.data.id,treeError:e.data.treeError,timings:e.data.timings,screenshot:!!e.data.screenshot})),context:events.find(e=>e.type==='final_context')?.data});
  console.log(JSON.stringify({iteration,runId,ms:report.runs.at(-1).elapsedMs,verdict:run.verdict}));assert.equal(run.verdict,'passed');assert.equal(run.cleanup.status,'complete');
  const context=events.find(e=>e.type==='final_context');assert.ok(context);assert.ok(checks.every(c=>!c.evidenceIds.includes(context.data.observationId)));
 }
 report.passed=true;
}catch(error){failure=error;report.error=String(error.stack??error)}finally{
 try{await service.close();report.closed=true}catch(e){failure??=e;report.cleanupError=String(e);report.passed=false}
 report.elapsedMs=performance.now()-start;await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2));console.log(JSON.stringify({output,passed:report.passed,error:report.error}));
}
if(failure)process.exitCode=1;
