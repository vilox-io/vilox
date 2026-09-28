import { Store } from './store.js';
import type { RunRecord, Suite } from './contracts.js';

const readonlyMethods=new Set(['contracts','state','host.task','devices','run.get','run.inspector','run.preview','run.metrics','run.summary','run.traffic','run.traffic.page','run.ad-exposure','run.feed-ad-exposure','run.flow']);

async function assertCurrentQueueTask(store:Store,taskId:string,task:any){
 const job=await store.get<any>('queue-jobs',task.queueJobId);
 if(job.status!=='running'||!Array.isArray(job.attemptIds)||!job.attemptIds.length)throw new Error('队列任务不再处于当前活动尝试');
 const attemptId=job.attemptIds.at(-1),attempt=await store.get<any>('queue-attempts',attemptId);
 if(attempt.id!==attemptId||attempt.jobId!==job.id||attempt.status!=='running'||attempt.number!==job.attemptIds.length)throw new Error('队列任务不再处于当前活动尝试');
 if(!task.device?.id||task.device.id!==job.device?.id||task.device.platform!==job.device?.platform||attempt.deviceId!==task.device.id)throw new Error('队列任务设备与当前活动尝试不匹配');
 const workflows=await store.list<any>('workflows');
 const currentWorkflowId=job.workflowId??attempt.workflowId;
 if(job.workflowId&&attempt.workflowId&&job.workflowId!==attempt.workflowId)throw new Error('队列任务工作流与当前尝试不匹配');
 const candidates=workflows.filter(workflow=>workflow.status==='running'&&workflow.queueJobId===job.id&&workflow.activeTaskId===taskId&&(workflow.taskIds??[]).includes(taskId)&&workflow.device?.id===task.device.id&&workflow.device?.platform===task.device.platform&&workflow.projectId===task.projectId&&(!currentWorkflowId||workflow.id===currentWorkflowId)&&Date.parse(workflow.createdAt)>=Date.parse(attempt.startedAt));
 if(candidates.length!==1)throw new Error('任务不是队列当前活动工作流中的活动任务');
}

/** Task ownership is enforced by the service, not by a model's promise. */
export async function authorizeTask(store:Store,taskId:string,method:string,input:any){
 const task=await store.get<any>('tasks',taskId);
 if(task.ownerPid!==undefined&&task.ownerPid!==process.pid&&!readonlyMethods.has(method))throw Error('执行任务不属于当前服务，不能恢复旧进程中的设备操作');
 if(task.status!=='running')throw new Error('任务已结束或尚未获得执行授权');
 if(task.planningSourceIds&&!readonlyMethods.has(method)){
  const mission=await store.get<any>('missions',task.missionId);
  if(mission.status!=='running'||mission.activeTaskId!==task.id)throw Error('规划任务不是当前活动执行者');
 }
 if(task.queueJobId&&!readonlyMethods.has(method))await assertCurrentQueueTask(store,taskId,task);
 const common=['contracts','state','host.task','host.complete'];
 const deviceOps=['devices','session.observe','session.act','session.batch','session.webview','session.recover','session.finish','session.cancel','run.get','run.inspector','run.preview','run.metrics','run.summary','run.traffic','run.traffic.page','run.ad-exposure','run.feed-ad-exposure','run.flow'];
 const allowed=task.kind==='analyze'?['seed.read','protocol.describe','sample.read','source.read','context.contract','context.route','context.knowledge','research.snapshot','research.search','research.read','research.save']:
  task.kind==='plan'?['seed.read','protocol.describe','sample.read','source.read','suite.import','context.contract','context.route','context.knowledge','research.snapshot','research.search','research.read']:
  task.kind==='variants'?['seed.read','scenario.seed','protocol.describe','scenario.sample','sample.read','source.read','context.contract','context.route','context.knowledge','research.snapshot','research.search','research.read','scenario.create','scenario.underplayer','scenario.feed_ad','scenario.story_ad','scenario.placement','scenario.splash','fixture.list','fixture.read','baseline.from_flow','baseline.read','run.traffic.page','run.ad-exposure','run.feed-ad-exposure','run.flow']:
  task.kind==='discover'?['source.read','session.start',...deviceOps]:['source.read','session.case','session.check',...deviceOps];
 if(['analyze','plan','variants'].includes(task.kind))allowed.push('input.fields');
 if(task.kind==='variants')allowed.push('input.variants');
 if(![...common,...allowed].includes(method))throw new Error('该操作不在当前任务授权范围内');
 if(method==='input.fields'){
  if(!['sample','seed'].includes(input.source)||!(input.source==='sample'?task.sampleIds:task.seedScenarioIds)?.includes(input.id))throw Error('输入不属于当前任务');
 }
 if(method==='input.variants'&&!task.seedScenarioIds?.includes(input.seedId))throw Error('输入不属于当前任务');
 if(method==='seed.read'&&!(task.seedScenarioIds??[]).includes(input.id))throw Error('输入场景不属于当前任务');
 if(method==='scenario.seed'){if(input.projectId!==task.projectId||input.seedScenarioIds?.some((id:string)=>!(task.seedScenarioIds??[]).includes(id)))throw Error('输入场景不属于当前任务');const suite=await store.get<Suite>('suites',task.suiteId);if(!input.caseIds?.length||input.caseIds.some((id:string)=>!suite.cases.some(c=>c.id===id)))throw Error('场景没有绑定当前用例');}
 if(method==='scenario.sample'){if(input.projectId!==task.projectId||!(task.sampleIds??[]).includes(input.sampleId))throw Error('样本不属于当前任务');const suite=await store.get<Suite>('suites',task.suiteId);if(!input.caseIds?.length||input.caseIds.some((id:string)=>!suite.cases.some(c=>c.id===id)))throw Error('样本变体没有绑定当前用例');}
 if(method==='sample.read'&&!(task.sampleIds??[]).includes(input.id))throw Error('样本不属于当前任务');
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
 if(method==='scenario.splash'){
  if(input.projectId!==task.projectId)throw Error('开屏数据不属于当前任务');
  for(const key of [input.listBaselineId,input.showBaselineId]){const baseline=await store.get<any>('baselines',key);if(baseline.taskId!==taskId||baseline.projectId!==task.projectId)throw Error('开屏基准不属于当前任务');}
  if(task.suiteId){const suite=await store.get<Suite>('suites',task.suiteId);if(!input.caseIds?.length||input.caseIds.some((key:string)=>!suite.cases.some(c=>c.id===key)))throw Error('开屏数据必须绑定所选用例');}
 }
 if(method==='scenario.underplayer'||method==='scenario.feed_ad'||method==='scenario.story_ad'||method==='scenario.placement'){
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
  const evidenceRead=['run.get','run.inspector','run.preview','run.metrics','run.summary','run.traffic','run.traffic.page','run.ad-exposure','run.feed-ad-exposure','run.flow','baseline.from_flow','scenario.sample'].includes(method);
  if(!(task.ownedRunIds??[]).includes(run.id)&&!(evidenceRead&&(task.evidenceRunIds??[]).includes(run.id)))throw new Error('运行不属于当前任务');
 }
 return task;
}
