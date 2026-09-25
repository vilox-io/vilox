import { Store } from './store.js';
import type { RunRecord, Suite } from './contracts.js';

/** Task ownership is enforced by the service, not by a model's promise. */
export async function authorizeTask(store:Store,taskId:string,method:string,input:any){
 const task=await store.get<any>('tasks',taskId);
 if(task.status!=='running')throw new Error('任务已结束或尚未获得执行授权');
 const common=['contracts','state','host.task','host.complete'];
 const deviceOps=['devices','session.observe','session.act','session.batch','session.finish','session.cancel','run.get','run.summary','run.traffic','run.traffic.page','run.ad-exposure','run.feed-ad-exposure','run.flow'];
 const allowed=task.kind==='analyze'?['source.read','context.contract','context.route','context.knowledge','research.snapshot','research.search','research.read','research.save']:
  task.kind==='plan'?['source.read','suite.import']:
  task.kind==='variants'?['source.read','context.contract','context.route','context.knowledge','research.snapshot','research.search','research.read','scenario.create','scenario.underplayer','scenario.feed_ad','scenario.story_ad','fixture.list','fixture.read','baseline.from_flow','baseline.read','run.traffic.page','run.ad-exposure','run.feed-ad-exposure','run.flow']:
  task.kind==='discover'?['source.read','session.start',...deviceOps]:['source.read','session.case','session.check',...deviceOps];
 if(![...common,...allowed].includes(method))throw new Error('该操作不在当前任务授权范围内');
 if(method==='host.task'||method==='host.complete')input.taskId=taskId;
 if((method==='fixture.list'||method==='fixture.read')&&input.projectId!==task.projectId)throw new Error('Fixture catalog does not belong to this task');
 if(method==='host.complete'&&['run','discover'].includes(task.kind)&&(input.runIds??[]).some((id:string)=>!(task.ownedRunIds??[]).includes(id)))throw new Error('结果运行不属于当前任务');
 if(method==='source.read'||method==='suite.import'){
  if(input.sourceId!==task.sourceId)throw new Error('来源不属于当前任务');
  if(method==='suite.import'&&input.suite?.projectId!==task.projectId)throw new Error('用例不属于当前项目');
 }
 if(method==='scenario.create'){
  if(input.projectId!==task.projectId)throw new Error('场景不属于当前项目');
  if(input.baselineIds?.length){
   if(!task.missionId)throw new Error('当前任务未启用实测数据构造');
   const baselines=await Promise.all(input.baselineIds.map((key:string)=>store.get<any>('baselines',key)));
   if(baselines.some(b=>b.taskId!==taskId||b.projectId!==task.projectId))throw new Error('基准不属于当前任务');
   input.rules=baselines.map(b=>b.rule);
  }else input.rules=task.rules;
  if(!input.rules?.length)throw new Error('先从本任务的完整响应保存基准，再生成场景');
  if(task.suiteId){const suite=await store.get<Suite>('suites',task.suiteId);if(!input.caseIds?.length||input.caseIds.some((id:string)=>!suite.cases.some(c=>c.id===id)))throw new Error('变体必须绑定所选计划中的用例');}
 }
 if(method==='scenario.underplayer'||method==='scenario.feed_ad'||method==='scenario.story_ad'){
  if(input.projectId!==task.projectId)throw new Error('Ad fixture is outside this task');
  const baseline=await store.get<any>('baselines',input.baselineId);
  if(baseline.taskId!==taskId||baseline.projectId!==task.projectId)throw new Error('Ad baseline does not belong to this task');
  if(task.suiteId){const suite=await store.get<Suite>('suites',task.suiteId);if(!input.caseIds?.length||input.caseIds.some((id:string)=>!suite.cases.some(c=>c.id===id)))throw new Error('Fixture must bind to the selected suite');}
 }
 if(method==='session.start'){
  if(input.projectId!==task.projectId||input.device?.id!==task.device?.id||input.device?.platform!==task.device?.platform)throw new Error('探索项目或设备不属于当前任务');
  input.device=task.device;input.checks=[];delete input.scenarioId;
  input.captureNetwork=task.captureNetwork;input.configureDeviceProxy=task.configureDeviceProxy;
 }
 if(method==='session.case'){
  if(input.suiteId!==task.suiteId||input.device?.id!==task.device?.id||input.device?.platform!==task.device?.platform)throw new Error('用例或设备不属于当前任务');
  input.device=task.device;input.coldStart=task.coldStart===true;input.captureNetwork=task.captureNetwork;input.configureDeviceProxy=task.configureDeviceProxy;
  if(input.scenarioId&&!task.scenarioIds?.includes(input.scenarioId))throw new Error('Mock 场景不属于当前任务');
 }
 if(input.runId){
  const run=await store.get<RunRecord>('runs',input.runId);
  const evidenceRead=['run.get','run.summary','run.traffic','run.traffic.page','run.ad-exposure','run.feed-ad-exposure','run.flow','baseline.from_flow'].includes(method);
  if(!(task.ownedRunIds??[]).includes(run.id)&&!(evidenceRead&&(task.evidenceRunIds??[]).includes(run.id)))throw new Error('运行不属于当前任务');
 }
 return task;
}
