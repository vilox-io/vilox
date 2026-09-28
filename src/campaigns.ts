import {deviceCapabilities} from './device-kit/capabilities.js';
import {aggregate,type Device,type MockRule,type Project,type Scenario,type Suite,type Verdict} from './contracts.js';
import {createScenario} from './scenarios.js';
import {freezeExecution} from './execution-package.js';
import {Store,id,digest} from './store.js';
import {ExecutionQueue,workflowQueueDispatcher,type QueueJob,type QueueJobSpec} from './queue.js';
import type {Workflow,Workflows} from './workflows.js';

export type CampaignLaneKind='android_regression'|'ios_regression'|'harmony_regression'|'daily_mock';
export interface CampaignLaneInput {
 captureNetwork?:boolean;kind:CampaignLaneKind;projectId:string;sourceId:string;request:string;
 device?:Device;devices?:Device[];suiteIds?:string[];expectedCaseIds?:string[];rules?:MockRule[];scenarioId?:string;scenarioIds?:string[];
}
export interface CampaignLane extends CampaignLaneInput {
 status:'queued'|'running'|'waiting_device'|'waiting_driver'|'needs_review'|'completed'|'partial'|'blocked'|'cancelled';
 workflowIds:string[];batchSuiteIds:string[];queueJobIds:string[];completedCaseIds:string[];
 workers:{deviceId:string;workflowIds:string[];completedCaseIds:string[]}[];missingDeviceIds:string[];
 verdict:Verdict;summary?:string;startedAt?:string;endedAt?:string;
}
export interface Campaign {
 id:string;createdAt:string;endedAt?:string;ownerPid:number;
 status:'queued'|'running'|'partial'|'completed'|'blocked'|'cancelled';verdict:Verdict;lanes:CampaignLane[];
}
const regressionPlatform=(kind:CampaignLaneKind)=>kind==='android_regression'?'android':kind==='ios_regression'?'ios':kind==='harmony_regression'?'harmony':undefined;
const caseResources=(testCase:Suite['cases'][number])=>testCase.resourceKeys===undefined?['*']:[...new Set(testCase.resourceKeys)].sort();
const availableState=(device:Device)=>device.status==='device';

/** Campaigns are submissions into the durable workspace queue, not scheduler owners. */
export class Campaigns {
 readonly queue:ExecutionQueue;private starting=false;private writes=new Map<string,Promise<void>>();private refreshing=new Map<string,Promise<void>>();
 constructor(private store:Store,private workflows:Workflows,private discover:()=>Promise<Device[]>,queue?:ExecutionQueue){
  this.queue=queue??new ExecutionQueue(store,discover,workflowQueueDispatcher(store,workflows));
  this.queue.setChanged(job=>this.queueChanged(job));
 }
 async recover(){
  await this.queue.initialize();
  for(const campaign of await this.store.list<Campaign>('campaigns'))await this.refreshCampaign(campaign.id);
 }
 async start(inputs:CampaignLaneInput[]):Promise<Campaign>{
  if(this.starting)throw new Error('任务正在提交，请稍后重试');this.starting=true;
  try{
   if(!inputs.length||inputs.length>32)throw new Error('一次最多提交 32 个测试范围；可在已有任务执行时继续提交');
   const chosen=inputs.flatMap(x=>(x.devices??(x.device?[x.device]:[])).map(d=>d.id));
   if(new Set(chosen).size!==chosen.length)throw new Error('同一设备不能在同一提交中的多个测试范围重复分配；不同提交会在队列中等待设备释放');
   const lanes:CampaignLane[]=[],specs:QueueJobSpec[]=[],submissionId=id('campaign');
   for(const [index,input] of inputs.entries()){
    const project=await this.store.get<Project>('projects',input.projectId);
    if(project.model.kind!=='host')throw new Error('并发测试需要已接入的编码入口');
    const platform=regressionPlatform(input.kind);
    if(platform&&project.platform!==platform)throw new Error(`${input.kind} 的项目平台不匹配`);
    const selected=input.devices??(input.device?[input.device]:[]);
    if(selected.some(d=>project.platform!==d.platform))throw new Error('项目与设备平台不匹配');
    if(input.kind==='daily_mock'&&selected.length>1)throw new Error('一份日常 Mock 只绑定一台设备');
    const source=await this.store.get<{hash:string;topics:{id:string}[]}>('sources',input.sourceId);
    const suiteIds=input.suiteIds??[];
    if(platform&&!suiteIds.length)throw new Error('全量回归必须指定冻结的测试套件');
    if(input.kind==='daily_mock'&&suiteIds.length>1)throw new Error('日常 Mock 一次只能选择一个测试套件');
    const suites=await Promise.all(suiteIds.map(key=>this.store.get<Suite>('suites',key)));
    if(suites.some(s=>s.projectId!==project.id||s.sourceHash!==source.hash))throw new Error('测试套件与项目或需求版本不匹配');
    if(suites.some(s=>s.campaignBatchOf))throw new Error('回归执行产物不能再次作为全量来源');
    const actualIds=suites.flatMap(s=>s.cases.map(c=>c.id));
    if(new Set(actualIds).size!==actualIds.length)throw new Error('回归套件中有重复用例 ID');
    const scenarioIds=[...new Set([...(input.scenarioIds??[]),...(input.scenarioId?[input.scenarioId]:[])])];
    const boundScenes=await Promise.all(scenarioIds.map(key=>this.store.get<Scenario>('scenarios',key)));
    if(boundScenes.some(scene=>scene.projectId!==project.id||!suiteIds.length||!scene.caseIds.length||scene.caseIds.some(key=>!actualIds.includes(key))))throw new Error('Mock 场景必须绑定本次冻结用例');
    if(input.kind==='daily_mock'&&boundScenes.length&& (boundScenes.length!==1||boundScenes[0]!.caseIds.length!==actualIds.length||boundScenes[0]!.caseIds.some(key=>!actualIds.includes(key))))throw new Error('日常 Mock 场景必须恰好绑定本次冻结的全部用例');
    const rules=input.kind==='daily_mock'?(boundScenes[0]?.rules??input.rules??[]):boundScenes.flatMap(scene=>scene.rules);
    const generatedCases=suites.flatMap(s=>s.cases).filter(testCase=>testCase.design?.dataStrategy==='generated');
    if(platform&&generatedCases.some(testCase=>!testCase.fieldBindings?.some(binding=>binding.platform===platform)))throw new Error('生成数据用例缺少该平台有来源的字段消费映射');
    if(platform&&generatedCases.some(testCase=>!boundScenes.some(scene=>scene.caseIds.includes(testCase.id))))throw new Error('全量回归需要先准备并绑定逐用例 Mock 数据；请先准备测试数据，再提交冻结场景');
    if(platform&&input.rules?.length&&!boundScenes.length)throw new Error('全量回归不能把原始规则套用到所有用例；请先准备数据并绑定逐用例冻结场景');
    if(platform&&input.rules?.length&&boundScenes.length)throw new Error('全量回归请仅使用已准备并冻结的场景，不要同时提交原始 Mock 规则');
    if(platform){
     const expected=input.expectedCaseIds??[];
     if(!expected.length||new Set(expected).size!==expected.length||expected.some(key=>!actualIds.includes(key))||actualIds.some(key=>!expected.includes(key)))throw new Error('全量回归需提供与套件完全一致的冻结用例清单');
     const coverage=suites.flatMap(s=>s.coverage),caseSources=new Map(suites.flatMap(s=>s.cases.map(c=>[c.id,new Set(c.sourceIds)] as const)));
     const covered=new Set(coverage.filter(entry=>entry.disposition==='covered'&&entry.caseIds.some(key=>caseSources.get(key)?.has(entry.sourceId))).map(entry=>entry.sourceId));
     if(source.topics.some(topic=>!covered.has(topic.id)))throw new Error('原始测试范围仍有未覆盖节点，不能启动全量回归');
    }
    const dailyRules=rules;
    if(input.kind==='daily_mock'&&(!suiteIds.length||!dailyRules.length))throw new Error('日常 Mock 需要冻结用例和已保存的独立场景');
    if(input.kind==='daily_mock'&&!selected.length)throw new Error('日常 Mock 需要明确选择一台设备；分配不会自动迁移账号授权');
    const needsNetwork=rules.length>0||boundScenes.length>0||suites.some(s=>s.cases.some(c=>c.checks.some(check=>!['ui_text','ui_element','foreground','visual'].includes(check.kind))));
    if(project.platform==='ios'&&(needsNetwork||input.captureNetwork===true))throw new Error('iOS 模拟器仅支持无网络采集的界面用例；网络、Mock 与代理尚未接通');
    if(input.captureNetwork===false&&needsNetwork)throw new Error('用例需要网络证据，不能关闭网络采集');
    const captureNetwork=input.captureNetwork??(needsNetwork||project.platform==='android');
    const scene=boundScenes[0]??(input.kind==='daily_mock'&&dailyRules.length?createScenario(project.id,'队列冻结 Mock',dailyRules,[],actualIds):undefined);
    const scenes=scene&&!boundScenes.length?[scene]:boundScenes;
    if(scene&&!boundScenes.length)await this.store.put('scenarios',scene.id,scene,true);
    const connected=await this.discover();
    const missingDeviceIds=selected.filter(d=>!connected.some(actual=>actual.id===d.id&&actual.platform===d.platform&&availableState(actual))).map(d=>d.id);
    const capable=selected.length>0&&selected.some(d=>{const actual=connected.find(x=>x.id===d.id&&x.platform===d.platform);if(!actual)return true;const caps=deviceCapabilities(actual);return caps.actions&&(!captureNetwork||caps.network)&&(!rules.length||caps.mock);});
    const driverBlock=selected.length>0&&selected.every(d=>{const actual=connected.find(x=>x.id===d.id&&x.platform===d.platform);if(!actual)return false;const caps=deviceCapabilities(actual);return !caps.actions||(captureNetwork&&!caps.network)||(rules.length>0&&!caps.mock);})?`${project.platform} 设备驱动或网络/Mock 能力尚未接通`:undefined;
    const laneId=`${submissionId}:lane:${index}`;
    const lane:CampaignLane={...input,captureNetwork,device:undefined,devices:structuredClone(selected),suiteIds,expectedCaseIds:input.expectedCaseIds??[],rules,scenarioId:scene?.id,status:!selected.length?'waiting_device':!capable?'waiting_driver':'queued',workflowIds:[],batchSuiteIds:[],queueJobIds:[],completedCaseIds:[],workers:selected.map(device=>({deviceId:device.id,workflowIds:[],completedCaseIds:[]})),missingDeviceIds,verdict:'inconclusive',summary:!selected.length?'请在队列中明确分配设备':!capable?`${project.platform} 驱动或网络/Mock 能力尚未接通；不计为通过`:missingDeviceIds.length?`${missingDeviceIds.length} 台指定设备暂不可用，任务将在原设备上线后派发`:undefined};
    lanes.push(lane);
    const allCases=suites.flatMap(s=>s.cases);
    for(const [caseIndex,testCase] of allCases.entries()){
     const base=suites.find(s=>s.cases.some(candidate=>candidate.id===testCase.id))??suites[0]!;
     const coverageBySource=new Map<string,Suite['coverage'][number]>();
     for(const entry of suites.flatMap(s=>s.coverage)){
      const old=coverageBySource.get(entry.sourceId),caseIds=[...new Set([...(old?.caseIds??[]),...entry.caseIds.filter(key=>key===testCase.id)])];
      coverageBySource.set(entry.sourceId,{sourceId:entry.sourceId,caseIds,disposition:caseIds.length?'covered':entry.disposition==='not_applicable'?'not_applicable':'deferred',reason:caseIds.length?'本队列项中的固定用例':entry.reason});
     }
     const caseSuite:Suite={...base,id:id('suite'),campaignBatchOf:base.id,title:`${base.title} · ${testCase.title}`,cases:[testCase],coverage:[...coverageBySource.values()]};
     await this.store.put('suites',caseSuite.id,caseSuite,true);lane.batchSuiteIds.push(caseSuite.id);
     const caseScenes:Scenario[]=[];
     for(const frozen of scenes){if(!frozen.caseIds.includes(testCase.id))continue;const caseIds=[testCase.id],content={projectId:frozen.projectId,baselineHash:frozen.baselineHash,rules:frozen.rules,patches:frozen.patches,caseIds,strictHosts:frozen.strictHosts};const scenarioCopy:Scenario={...frozen,id:id('scene'),caseIds,createdAt:new Date().toISOString(),hash:digest(content)};await this.store.put('scenarios',scenarioCopy.id,scenarioCopy,true);caseScenes.push(scenarioCopy);}
     const pack=await freezeExecution(this.store,project,input.sourceId,caseSuite,caseScenes,captureNetwork,false);
     const resourceKeys=caseResources(testCase);
     const shardSafe=testCase.resourceKeys!==undefined&&testCase.resourceKeys.length===0;
     const candidatePool=shardSafe&&selected.length>1?[selected[caseIndex%selected.length]!]:selected.slice(0,1);
     specs.push({submissionId,laneId,laneKind:input.kind,caseIds:[testCase.id],caseTitle:testCase.title,devicePool:structuredClone(candidatePool),resourceKeys,...(driverBlock?{blockedReason:driverBlock}:{}),input:{projectId:project.id,sourceId:input.sourceId,suiteId:caseSuite.id,scenarioIds:caseScenes.map(s=>s.id),executionPackageId:pack.id,request:input.request,captureNetwork}});
    }
   }
   const campaign:Campaign={id:submissionId,createdAt:new Date().toISOString(),ownerPid:process.pid,status:lanes.some(l=>l.status==='waiting_driver')?'partial':lanes.some(l=>l.status==='queued')?'queued':'running',verdict:'inconclusive',lanes};
   await this.store.put('campaigns',campaign.id,campaign,true);
   await this.queue.enqueue(specs);await this.refreshCampaign(campaign.id);
   return structuredClone(await this.store.get<Campaign>('campaigns',campaign.id));
  }finally{this.starting=false;}
 }
 private async save(campaign:Campaign){
  const snapshot=structuredClone(campaign),previous=this.writes.get(campaign.id)??Promise.resolve();const next=previous.then(()=>this.store.put('campaigns',campaign.id,snapshot));this.writes.set(campaign.id,next);
  try{await next;}finally{if(this.writes.get(campaign.id)===next)this.writes.delete(campaign.id);}
 }
 private async queueChanged(_job:QueueJob){await this.refreshCampaign(_job.submissionId);}
 private async refreshCampaign(id:string){
  const previous=this.refreshing.get(id)??Promise.resolve(),next=previous.then(()=>this.refreshCampaignNow(id));this.refreshing.set(id,next);
  try{await next;}finally{if(this.refreshing.get(id)===next)this.refreshing.delete(id);}
 }
 private async refreshCampaignNow(id:string){
  let campaign:Campaign;try{campaign=await this.store.get<Campaign>('campaigns',id);}catch(e:any){if(e.code==='ENOENT')return;throw e;}
  let all:QueueJob[];try{all=await this.queue.list();}catch{return;}
  if(!Array.isArray(campaign.lanes))campaign.lanes=[];
  const legacy=campaign.lanes.filter(lane=>!Array.isArray(lane.queueJobIds));
  if(legacy.length){
   const interrupted=legacy.filter(lane=>lane.status==='running');
   if(interrupted.length){
    const knownFailure=campaign.verdict==='failed'||campaign.lanes.some(lane=>lane.verdict==='failed');
    for(const lane of interrupted){lane.status='blocked';lane.verdict=lane.verdict==='failed'?'failed':'blocked';lane.summary='历史执行在进行中时中断且没有持久队列记录；保留已知失败结论，需检查原始证据后重新提交。';lane.endedAt??=new Date().toISOString();}
    campaign.status='blocked';campaign.verdict=knownFailure?'failed':'blocked';campaign.endedAt??=new Date().toISOString();await this.save(campaign);
   }
   return;
  }
  for(const [index,lane] of campaign.lanes.entries()){
   const laneId=`${campaign.id}:lane:${index}`,jobs=all.filter(job=>job.laneId===laneId);if(!jobs.length)continue;
   lane.queueJobIds=jobs.map(job=>job.id);lane.completedCaseIds=[...new Set(jobs.flatMap(job=>job.completedCaseIds))];
   lane.workflowIds=[...new Set(jobs.flatMap(job=>job.workflowIds))];
   const running=jobs.filter(job=>job.status==='running'),queued=jobs.filter(job=>job.status==='queued'),reviews=jobs.filter(job=>job.status==='needs_review'),blocked=jobs.filter(job=>job.status==='blocked'||job.status==='failed');
   const passed=jobs.filter(job=>job.completedCaseIds.length&&job.verdict==='passed').length,failed=jobs.filter(job=>job.verdict==='failed').length;
   for(const worker of lane.workers){const owned=jobs.filter(job=>job.device?.id===worker.deviceId);worker.workflowIds=[...new Set(owned.flatMap(job=>job.workflowIds))];worker.completedCaseIds=[...new Set(owned.flatMap(job=>job.completedCaseIds))];}
   const knownFailure=jobs.some(job=>job.verdict==='failed');
   if(reviews.length){lane.status='needs_review';lane.verdict=knownFailure?'failed':'blocked';lane.summary=`${reviews.length} 项执行中断，需要逐项复核；未完成用例不会自动重放`;}
   else if(running.length){lane.status='running';lane.startedAt??=running[0]!.createdAt;lane.verdict=knownFailure?'failed':'inconclusive';lane.summary=`已执行 ${lane.completedCaseIds.length}/${jobs.length} 项；通过 ${passed}，失败 ${failed}；其余等待资源或设备`;}
   else if(queued.length){lane.status='queued';lane.verdict=knownFailure?'failed':'inconclusive';lane.summary=`已执行 ${lane.completedCaseIds.length}/${jobs.length} 项；通过 ${passed}，失败 ${failed}；${queued[0]!.waitReason??`等待 ${queued.length} 项安全派发`}`;}
   else if(blocked.length){lane.status=lane.completedCaseIds.length?'partial':lane.devices?.length&&blocked[0]!.waitReason?.includes('驱动')?'waiting_driver':lane.devices?.length?'blocked':'waiting_driver';lane.verdict=lane.status==='waiting_driver'?'inconclusive':knownFailure?'failed':'blocked';lane.summary=`已执行 ${lane.completedCaseIds.length}/${jobs.length} 项；通过 ${passed}，失败 ${failed}；${blocked.length} 项受阻：${blocked[0]!.waitReason??blocked[0]!.summary??'检查设备和冻结输入'}`;}
   else if(jobs.every(job=>job.status==='cancelled')){lane.status='cancelled';lane.verdict='blocked';lane.summary='队列中的测试项已取消；全部范围均未执行';}
   else if(jobs.some(job=>job.status==='cancelled')){lane.status=lane.completedCaseIds.length?'partial':'cancelled';lane.verdict=aggregate(jobs.map(job=>({verdict:job.verdict==='failed'?'failed':job.verdict==='blocked'?'blocked':job.verdict==='passed'?'passed':'blocked'})));lane.summary=`已执行 ${lane.completedCaseIds.length}/${jobs.length} 项；通过 ${passed}，失败 ${failed}；${jobs.filter(job=>job.status==='cancelled').length} 项已取消并保留为未执行`;}
   else{lane.status='completed';lane.verdict=aggregate(jobs.map(job=>({verdict:job.verdict==='failed'?'failed':job.verdict==='blocked'?'blocked':job.verdict==='passed'?'passed':'inconclusive'})));lane.summary=`实际执行 ${lane.completedCaseIds.length}/${jobs.length} 项；通过 ${passed}，失败 ${failed}；结论 ${lane.verdict}`;}
   if(['running','queued'].includes(lane.status))delete lane.endedAt;else lane.endedAt=new Date().toISOString();
  }
  const statuses=campaign.lanes.map(l=>l.status);
  campaign.status=statuses.some(s=>s==='running')?'running':statuses.some(s=>s==='queued'||s==='waiting_device')?'queued':statuses.every(s=>s==='completed')?'completed':statuses.every(s=>s==='cancelled')?'cancelled':statuses.some(s=>s==='partial'||s==='completed'||s==='waiting_driver')?'partial':statuses.some(s=>s==='needs_review'||s==='blocked')?'blocked':'partial';
  campaign.verdict=aggregate(campaign.lanes.map(l=>({verdict:['queued','running','waiting_device'].includes(l.status)&&l.verdict!=='failed'?'inconclusive':l.verdict})));
  if(['queued','running'].includes(campaign.status))delete campaign.endedAt;else campaign.endedAt=new Date().toISOString();
  await this.save(campaign);
 }
 async cancel(key:string){await this.queue.cancelSubmission(key);await this.refreshCampaign(key);return this.store.get<Campaign>('campaigns',key);}
 async wait(key:string){await this.queue.waitSubmission(key);await this.refreshCampaign(key);}
 async close(){await this.queue.close();}
}
