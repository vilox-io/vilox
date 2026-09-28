import {coldStartForCase} from '../dist/case-startup.js';
import {readFile,writeFile} from 'node:fs/promises';import {performance} from 'node:perf_hooks';import {Store} from '../dist/store.js';import {devices} from '../dist/devices.js';import {startServer} from '../dist/server.js';
const root=process.env.MTEST_HOME,serial=process.env.MTEST_DEVICE;if(!root||!serial)throw new Error('Explicit home and device required');
const plan=JSON.parse(await readFile(process.env.MTEST_FULL_PLAN_PATH||'artifacts/pegasus-full-plan.json','utf8'));const result=structuredClone(plan);result.status='running';result.executionStartedAt=new Date().toISOString();const save=()=>writeFile(process.env.MTEST_FULL_RESULTS_PATH||'artifacts/pegasus-full-results.json',JSON.stringify(result,null,2));await save();
const device=(await devices()).find(d=>d.id===serial&&d.platform==='android'&&d.status==='device');if(!device)throw new Error('Selected Android device is not ready');
const store=new Store(root),previous=await store.get('runtime','service').catch(()=>null),app=await startServer(root);const api=app.service;
let stopping=false,infraFailures=0;const requestStop=()=>{stopping=true;};process.on('SIGINT',requestStop);process.on('SIGTERM',requestStop);
// Source-directed dwell needs no intermediate device observation. The following
// action/check/finish already observes afresh; cancellation never restarts a run.
async function sourceWait(runId,milliseconds){
 if(!Number.isFinite(milliseconds)||milliseconds<0||milliseconds>120000)throw new Error('Source wait outside bounded execution contract');
 api.sessions.get(runId);await store.event(runId,'source_wait_started',{milliseconds});
 const deadline=performance.now()+milliseconds;while(performance.now()<deadline){if(stopping)throw Error('Execution stopped by operator');await new Promise(resolve=>setTimeout(resolve,Math.min(100,deadline-performance.now())));}
 api.sessions.get(runId);await store.event(runId,'source_wait_finished',{milliseconds});
}
try{
 for(const [i,entry] of result.cases.entries()){
  if(stopping){result.reason='Stopped by operator; remaining cases not executed';break;}
  if(entry.status!=='ready')continue;
  const p=entry.plan;let runId,finished=false;const start=performance.now();entry.status='starting';await save();
  try{
   const frozenSuite=await store.get('suites',p.suiteId),frozenCase=frozenSuite.cases.find(c=>c.id===p.caseId);if(!frozenCase)throw Error('Frozen case missing');
   const coldStart=coldStartForCase(frozenCase,{requested:p.coldStart===true,legacyColdStart:p.coldStart??true});
   const session=await api.call('session.case',{suiteId:p.suiteId,caseId:p.caseId,device,scenarioId:p.sceneId,coldStart,captureNetwork:true,configureDeviceProxy:true});runId=session.run.id;entry.runId=runId;entry.status='running';await save();
   // Establish the executor's read channel before starting source action timeouts.
   // No input is dispatched and failed readiness remains an infrastructure blocker.
   const readinessStarted=performance.now();let readiness,readinessAttempts=0;
   do{
    if(stopping)throw Error('Execution stopped by operator');
    readinessAttempts++;readiness=await api.call('session.observe',{runId,screenshot:false});
    if(readiness.appId!=='tv.danmaku.bili')throw Error('Cold-start readiness: unexpected foreground App');
    if(!readiness.treeError)break;
   }while(readinessAttempts<3&&performance.now()-readinessStarted<20000);
   await store.event(runId,'executor_readiness',{elapsedMs:Math.round(performance.now()-readinessStarted),attempts:readinessAttempts,observationId:readiness.id,error:readiness.treeError??null});
   if(readiness.treeError||performance.now()-readinessStarted>20000)throw Error('Tree unavailable during cold-start readiness: '+(readiness.treeError??'readiness deadline exceeded'));

   if(p.kind==='existing'){
    if(p.uiReadyText){const ready=await api.call('session.batch',{runId,steps:[{type:'wait_for',selector:{text:p.uiReadyText},timeoutMs:10000}]});if(ready.status!=='completed')throw new Error(ready.reason);}
    await sourceWait(runId,p.waitMs);
   }else{
    const suite=await store.get('suites',p.suiteId);
    for(const step of p.steps){
     if(stopping)throw Error('Execution stopped by operator');
     if(step.type==='wait'){await sourceWait(runId,step.milliseconds);}
     else if(step.type==='back'){const obs=await api.call('session.observe',{runId,screenshot:false});await api.call('session.act',{runId,action:{type:'back',observationId:obs.id}});}
     else if(step.type==='check'){
      const check=suite.cases[0].checks.find(c=>c.id===step.checkId);
      if(check.kind==='ui_text'||(check.kind==='ui_element'&&check.expected===true)){
       const selector=check.elementSelector??{text:check.expected};
       await api.call('session.batch',{runId,steps:[{type:'wait_for',selector,timeoutMs:7000}]});
      }
      const checkResult=await api.call('session.check',{runId,checkId:step.checkId});if(checkResult.verdict!=='passed')throw new Error('原始断言未通过：'+step.checkId+' / '+checkResult.reason);
     }else{const batch=await api.call('session.batch',{runId,steps:[step]});if(batch.status!=='completed')throw new Error(batch.reason);}
    }
   }
   const run=await api.call('session.finish',{runId});finished=true;entry.status=run.status;entry.verdict=run.verdict;entry.checks=run.results.flatMap(r=>r.checks).map(c=>({id:c.checkId,verdict:c.verdict,reason:c.reason,actual:c.actual,evidenceIds:c.evidenceIds}));
  }catch(e){entry.status='blocked';entry.verdict='blocked';entry.reason=e.message;}
  finally{
   if(runId&&!finished){const run=await api.sessions.cancel(runId,'用例步骤或断言阻塞').catch(()=>null);if(run){entry.verdict=run.verdict;entry.checks=run.results.flatMap(r=>r.checks).map(c=>({id:c.checkId,verdict:c.verdict,reason:c.reason,actual:c.actual,evidenceIds:c.evidenceIds}));}}
   entry.elapsedMs=Math.round(performance.now()-start);await save();
  }
  console.log(JSON.stringify({index:i+1,name:entry.name,status:entry.status,verdict:entry.verdict,elapsedMs:entry.elapsedMs,runId:entry.runId}));
  infraFailures=/Tree unavailable|helper.*timeout|READ_TIMEOUT|READ_BUSY/i.test(entry.reason??'')?infraFailures+1:0;
  if(infraFailures>=2){
   const health=await api.call('helper.status',{device}).catch(error=>({ready:false,healthError:error.message}));
   (result.infrastructureChecks??=[]).push({at:new Date().toISOString(),afterCase:entry.name,ready:health.ready,systemFrozen:health.systemFrozen,healthError:health.healthError,health:health.health});await save();
   if(!health.ready){result.reason='Repeated infrastructure failures and helper not ready; remaining cases not executed';break;}
   infraFailures=0;
  }
  if(!(await devices()).some(d=>d.id===serial&&d.status==='device')){result.reason='Device disconnected; remaining cases not executed';break;}
 }
 result.status=stopping||infraFailures>=2?'interrupted':'finished_with_blockers';result.executionEndedAt=new Date().toISOString();await save();
}finally{process.off('SIGINT',requestStop);process.off('SIGTERM',requestStop);await app.close();const current=await store.get('runtime','service').catch(()=>null);if(previous&&current?.pid===process.pid)await store.put('runtime','service',previous);}
