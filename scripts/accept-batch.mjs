import {startServer} from '../dist/server.js';import {Store} from '../dist/store.js';import {writeFile} from 'node:fs/promises';import assert from 'node:assert/strict';
const root=process.env.MTEST_HOME,serial=process.env.MTEST_DEVICE;if(!root||!serial)throw new Error('Set MTEST_HOME and MTEST_DEVICE explicitly');
const store=new Store(root),previous=await store.get('runtime','service').catch(()=>null),app=await startServer(root);
let runId,finished=false;
try{
 const prior=await store.get('workflows','workflow_3538d77b96e3427d');
 const suite=await store.get('suites',prior.suiteIds[0]);assert.equal(suite.cases.length,1);
 const started=performance.now();
 const session=await app.service.call('session.case',{suiteId:suite.id,caseId:suite.cases[0].id,device:{id:serial,platform:'android',kind:'physical',name:'Vivo acceptance',status:'device'},scenarioId:prior.scenarioIds[0],coldStart:true,captureNetwork:true,configureDeviceProxy:true});runId=session.run.id;
 const setupMs=Math.round(performance.now()-started);console.log(JSON.stringify({runId,setupMs}));
 // Exact target identity was observed in the previous accepted run; never an old coordinate.
 const search={description:'打开搜索页，以当前默认搜索词作为预填词进入搜索页，activity://main/stardust-search',className:'android.view.View'};
 const result=await app.service.call('session.batch',{runId,steps:[{type:'wait_for',selector:search,timeoutMs:10000},{type:'observe',screenshot:true},{type:'check',checkId:'setup_foreground'},{type:'tap',selector:search,timeoutMs:3000},{type:'wait_for',selector:{text:'搜索发现'},timeoutMs:10000}],finish:true});
 finished=!!result.run;
 const summary={at:new Date().toISOString(),runId,suiteId:suite.id,scenarioId:prior.scenarioIds[0],setupMs,totalMs:Math.round(performance.now()-started),status:result.status,verdict:result.run?.verdict,reason:result.reason,completedSteps:result.completedSteps,scope:'Known-path deterministic batch using previously observed selector; not an autonomous new-task timing'};
 await writeFile('artifacts/batch-acceptance.json',JSON.stringify(summary,null,2));console.log(JSON.stringify(summary));
 assert.equal(result.status,'completed');assert.equal(result.run?.verdict,'passed');
}finally{if(runId&&!finished)await app.service.sessions.cancel(runId).catch(()=>{});await app.close();const current=await store.get('runtime','service').catch(()=>null);if(previous&&current?.pid===process.pid)await store.put('runtime','service',previous);}
