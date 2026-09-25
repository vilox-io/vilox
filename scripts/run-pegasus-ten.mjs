import {startServer} from '../dist/server.js';import {Store} from '../dist/store.js';import {devices} from '../dist/devices.js';import {readFile,writeFile} from 'node:fs/promises';
const root=process.env.MTEST_HOME,serial=process.env.MTEST_DEVICE;if(!root||!serial)throw new Error('Set explicit MTEST_HOME and MTEST_DEVICE');
const plan=JSON.parse(await readFile('artifacts/pegasus-ten-plan.json','utf8'));
const result={suiteId:plan.suiteId,deviceId:serial,startedAt:new Date().toISOString(),status:'running',results:plan.records.map(r=>({caseId:r.caseId,title:r.name,status:'not_started',verdict:null}))};
const save=()=>writeFile('artifacts/pegasus-ten-results.json',JSON.stringify(result,null,2));await save();
const device=(await devices()).find(d=>d.id===serial&&d.platform==='android'&&d.status==='device');
if(!device){result.status='blocked';result.reason='指定手机未连接，十条均未开始；没有真机结果';result.endedAt=new Date().toISOString();await save();console.log(JSON.stringify({status:result.status,executed:0,total:10,reason:result.reason}));process.exitCode=2;}
else{
 const store=new Store(root),previous=await store.get('runtime','service').catch(()=>null),app=await startServer(root);
 try{
  for(const [index,entry] of plan.records.entries()){
   let runId,finished=false;const item=result.results[index],started=performance.now();
   try{
    const session=await app.service.call('session.case',{suiteId:plan.suiteId,caseId:entry.caseId,device,scenarioId:entry.sceneId,coldStart:true,captureNetwork:true,configureDeviceProxy:true});runId=session.run.id;item.runId=runId;item.status='running';await save();
    if(entry.uiReadyText){const ready=await app.service.call('session.batch',{runId,steps:[{type:'wait_for',selector:{text:entry.uiReadyText},timeoutMs:10000}]});if(ready.status!=='completed')throw new Error('原 case 的 UI 前提未达到：'+ready.reason);}
    await app.service.call('session.act',{runId,action:{type:'wait',milliseconds:entry.waitMs}});
    const run=await app.service.call('session.finish',{runId});finished=true;item.status=run.status;item.verdict=run.verdict;item.checks=run.results.flatMap(r=>r.checks).map(c=>({id:c.checkId,verdict:c.verdict,reason:c.reason,actual:c.actual,evidenceIds:c.evidenceIds}));
    const traffic=await app.service.call('run.traffic',{runId});item.capturedRequests=traffic.total;
   }catch(e){item.status='blocked';item.verdict='blocked';item.error=e.message;}
   finally{if(runId&&!finished){const interrupted=await app.service.sessions.cancel(runId,'测试用例前提或执行过程阻塞').catch(()=>null);if(interrupted?.verdict==='failed')item.verdict='failed';}item.elapsedMs=Math.round(performance.now()-started);await save();}
   console.log(JSON.stringify({index:index+1,title:item.title,status:item.status,verdict:item.verdict,runId:item.runId,elapsedMs:item.elapsedMs}));
   if(!(await devices()).some(d=>d.id===serial&&d.status==='device')){result.status='blocked';result.reason='手机中途断开，剩余用例未执行；须检查代理恢复状态';break;}
  }
  if(result.status==='running')result.status='completed';result.endedAt=new Date().toISOString();await save();
 }finally{await app.close();const current=await store.get('runtime','service').catch(()=>null);if(previous&&current?.pid===process.pid)await store.put('runtime','service',previous);}
}
