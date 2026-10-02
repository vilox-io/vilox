import {resolveBuildSelection,freezeBuildSelection,validateOwnerBuild,readBuildSelection,sameBuildSelection,assertRunBuild,type BuildSelection,type AppBuildBinding} from './app-build-binding.js';
import {ExecutionModeSchema,executionMode,assertExecutionMode,type ExecutionMode} from './external-host.js';
import {RegressionDevicesSchema} from './regression-devices.js';
import {z} from 'zod';
import {workPresentation} from './work-state.js';
import {installAppBuild} from './app-builds.js';
import {Store,id,digest} from './store.js';
import {DeviceSchema,type Device,type Project,type RunRecord,type Scenario} from './contracts.js';
import {requireBilibili} from './bilibili-workspace.js';
import {missionReview} from './mission-review.js';
import type {Mission} from './mission-contract.js';

export interface TestWork {
 id:string;projectId:string;title:string;kind:'verify'|'mock'|'regression';goal:string;executionMode?:ExecutionMode;
 createdAt:string;updatedAt:string;control:'automatic'|'manual'|'paused'|'finished';
 device?:Device;buildId?:string;buildBinding?:AppBuildBinding;candidateBuildId?:string;candidateBuildBinding?:AppBuildBinding;referenceMissionId?:string;definitionStart?:string;sourceIds:string[];sampleIds:string[];seedScenarioIds:string[];captureNetwork:boolean;allowAccountActions:boolean;
 entries:{kind:'mission'|'debug'|'regression';id:string;at:string;label:string}[];
 error?:string;events:{at:string;message:string}[];
}
type Call=(method:string,input:any,workId?:string)=>Promise<any>;
const NewWork=z.object({projectId:z.string(),executionMode:ExecutionModeSchema.default('managed'),kind:z.enum(['verify','mock','regression']).default('verify'),goal:z.string().max(24000).default(''),device:DeviceSchema.optional(),sourceIds:z.array(z.string()).max(12).default([]),sampleIds:z.array(z.string()).max(500).default([]),seedScenarioIds:z.array(z.string()).max(500).default([]),captureNetwork:z.boolean().optional(),allowAccountActions:z.boolean().default(false),buildId:z.string().optional(),candidateBuildId:z.string().optional(),planOnly:z.boolean().default(false),authorizeTaskTools:z.literal(true)}).strict();

/** One user-visible job; execution artifacts remain immutable and independently inspectable. */
export class TestWorks {
 private mutations=new Set<string>();
 private closing=false;
 stopFollowing(){this.closing=true;}
 private reservations=new Map<string,string>();
 constructor(private store:Store,private call:Call){}
 reserved(deviceId:string,owner?:string){const work=this.reservations.get(deviceId);return !!work&&work!==owner;}
 private async save(work:TestWork,message?:string){work.updatedAt=new Date().toISOString();if(message)work.events.push({at:work.updatedAt,message});await this.store.put('test-works',work.id,work);}
 private async change<T>(key:string,fn:(work:TestWork)=>Promise<T>):Promise<T>{
  if(this.mutations.has(key))throw Error('这项工作正在交接，请等待当前操作完成');
  this.mutations.add(key);
  try{return await fn(await this.store.get<TestWork>('test-works',key));}finally{this.mutations.delete(key);}
 }
 private async reserve(work:TestWork){
  if(!work.device)return;
  if(this.reserved(work.device.id,work.id))throw Error('设备正由另一项工作使用');
  // A terminal verdict does not prove that its device resources have been released.
  for(const other of await this.store.list<TestWork>('test-works'))if(other.id!==work.id){
   const current=await this.current(other);
   const usesDevice=other.device?.id===work.device.id||(other.entries.at(-1)?.kind==='regression'&&current?.devices?.some((device:Device)=>device.id===work.device!.id));
   if(!usesDevice)continue;
   if(current?.status==='running'||(await this.cleanupIssues(other,current)).length)throw Error('设备正由「'+other.title+'」使用或仍有资源待清理，请先恢复清理');
  }
  this.reservations.set(work.device.id,work.id);
 }
 private release(work:TestWork){if(work.device&&this.reservations.get(work.device.id)===work.id)this.reservations.delete(work.device.id);}
 private async current(work:TestWork):Promise<any>{
  const entry=work.entries.at(-1);if(!entry)return;
  return this.store.get(entry.kind==='mission'?'missions':entry.kind==='debug'?'runs':'version-runs',entry.id);
 }
 private async cleanupIssues(work:TestWork,current?:any):Promise<{runId:string;reason:string}[]>{
  const entry=work.entries.at(-1);if(!entry)return[];
  const runIds=new Set<string>();
  if(entry.kind==='debug')runIds.add(entry.id);
  const owners=[current];
  if(entry.kind==='regression')for(const missionId of current?.missionIds??[])owners.push(await this.store.get<Mission>('missions',missionId));
  for(const owner of owners){
   for(const ids of [owner?.runIds,owner?.discoveryRunIds])if(Array.isArray(ids))for(const id of ids)if(typeof id==='string')runIds.add(id);
   for(const taskId of new Set([...(owner?.taskIds??[]),...(typeof owner?.activeTaskId==='string'?[owner.activeTaskId]:[])])){
    try{const task=await this.store.get<any>('tasks',taskId);for(const id of Array.isArray(task.ownedRunIds)?task.ownedRunIds:[])if(typeof id==='string')runIds.add(id);}
    catch(error:any){if(error.code!=='ENOENT')throw error;}
   }
  }
  const issues:{runId:string;reason:string}[]=[];
  for(const runId of runIds){
   let run:any;try{run=await this.store.get('runs',runId);}catch(error:any){if(error.code==='ENOENT')continue;throw error;}
   if(run.cleanup?.status==='failed')issues.push({runId,reason:run.cleanup.reason??'resource cleanup remains incomplete'});
  }
  return issues;
 }
 async create(input:unknown){
  const v=NewWork.parse(input),project=requireBilibili(await this.store.get<Project>('projects',v.projectId));
  const captureNetwork=v.captureNetwork??project.platform==='android';
  if(v.kind==='mock'&&v.captureNetwork===false)throw Error('日常 Mock 必须开启本次抓包与代理');
  if(project.platform!=='android'){
   if(v.kind==='mock')throw Error('当前仅 Android 支持实时抓包与 Mock 现场');
   if(captureNetwork||v.seedScenarioIds.length||v.sampleIds.length)throw Error(`${project.platform} 当前仅支持无抓包、无 Mock 的界面验证；请移除测试数据并关闭网络采集`);
   if((v.buildId||v.candidateBuildId)&&(project.platform!=='ios'||v.device?.kind!=='simulator'))throw Error('测试包安装只支持 Android 或明确选择的 iOS 模拟器');
  }
  if(v.device?.platform&&v.device.platform!==project.platform)throw Error('设备平台不匹配');
  if(v.kind!=='mock'&&!v.goal.trim()&&!v.sourceIds.length)throw Error('请描述要验证的行为，或添加需求材料');
  if(v.allowAccountActions&&!v.device)throw Error('账号操作需要明确的测试设备');
  for(const key of v.sourceIds)await this.store.get('sources',key);
  for(const key of v.sampleIds)if((await this.store.get<any>('samples',key)).projectId!==v.projectId)throw Error('样本不属于当前环境');
  for(const key of v.seedScenarioIds)if((await this.store.get<Scenario>('scenarios',key)).projectId!==v.projectId)throw Error('数据不属于当前环境');
  const selected=await resolveBuildSelection(this.store,project,v.buildId),candidate=await resolveBuildSelection(this.store,project,v.candidateBuildId);
  const now=new Date().toISOString(),goal=v.goal.trim()||(v.kind==='mock'?'哔哩哔哩日常调试':'验证附件中的全部要求');
  const work:TestWork={id:id('work'),executionMode:v.executionMode,projectId:v.projectId,title:goal.split(/[\n。]/)[0]!.slice(0,64),kind:v.kind,goal,createdAt:now,updatedAt:now,control:v.kind==='mock'?'manual':'automatic',device:v.device,...selected,candidateBuildId:v.candidateBuildId,candidateBuildBinding:candidate.buildBinding,sourceIds:v.sourceIds,sampleIds:v.sampleIds,seedScenarioIds:v.seedScenarioIds,captureNetwork,allowAccountActions:v.allowAccountActions,entries:[],events:[]};
  await freezeBuildSelection(this.store,work.id,work);await freezeBuildSelection(this.store,work.id+'_candidate',candidate);
  await this.store.put('test-works',work.id,work,true);
  try{if(v.kind==='mock')await this.openDebug(work);else await this.launch(work,v.planOnly);}
  catch(e){work.control='paused';work.error=e instanceof Error?e.message:String(e);await this.save(work,'启动受阻，目标与材料已保留');}
  return this.get(work.id);
 }
 private async validateBuilds(work:TestWork){
  const selected=await validateOwnerBuild(this.store,work);
  await readBuildSelection(this.store,{id:work.id+'_candidate',buildId:work.candidateBuildId,buildBinding:work.candidateBuildBinding});
  if(work.candidateBuildId)await resolveBuildSelection(this.store,await this.store.get<Project>('projects',work.projectId),work.candidateBuildId,work.candidateBuildBinding);
  return selected;
 }
 private async launch(work:TestWork,planOnly=false,evidenceRunIds:string[]=[]){
  const selected=await this.validateBuilds(work);await this.reserve(work);
  try{
   if(work.buildId&&work.device&&!planOnly)await installAppBuild(this.store,work.buildId,work.projectId,work.device);
   const m=await this.call('mission.start',{...selected,executionMode:executionMode(work.executionMode),projectId:work.projectId,request:work.goal,sourceIds:work.sourceIds,sampleIds:work.sampleIds,seedScenarioIds:work.seedScenarioIds,device:work.device,completeSource:work.sourceIds.length>0&&!planOnly,fullSourcePlan:planOnly,captureNetwork:work.captureNetwork,autoData:work.captureNetwork,allowAccountActions:work.allowAccountActions,maxCases:24,evidenceRunIds,authorizeTaskTools:true},work.id);
   work.entries.push({kind:'mission',id:m.id,at:new Date().toISOString(),label:evidenceRunIds.length?'由调试继续验证':planOnly?'仅设计':'自动验证'});work.control='automatic';delete work.error;await this.save(work,'系统接手准备、执行与判定');if(work.candidateBuildId)this.follow(work.id,m.id);
  }finally{this.release(work);}
 }
 private follow(workId:string,missionId:string){
  void (async()=>{
   await this.call('mission.wait',{missionId},workId);
   if(this.closing)return;
   const latest=await this.store.get<TestWork>('test-works',workId),m=await this.store.get<Mission>('missions',missionId);await this.validateBuilds(latest);
   if(!latest.candidateBuildId||latest.control!=='automatic'||latest.entries.at(-1)?.id!==missionId||!['completed','partial'].includes(m.status)||!m.executionPackageId||!latest.device)return;
   await this.change(workId,async w=>{if(this.closing||w.control!=='automatic'||w.entries.at(-1)?.id!==missionId)return;await this.validateBuilds(w);const next=await this.call('version.run.start',{executionMode:executionMode(w.executionMode),workId,referenceMissionId:missionId,devices:[w.device],candidateBuildId:w.candidateBuildId,allowAccountActions:w.allowAccountActions},workId);w.entries.push({kind:'regression',id:next.id,at:new Date().toISOString(),label:'安装待测版本并自动对照'});w.kind='regression';w.referenceMissionId=missionId;await this.save(w,'参考版本已验证，继续待测版本');});
  })().catch(async error=>{const w=await this.store.get<TestWork>('test-works',workId);w.error=String(error);await this.save(w,'自动衔接受阻，原始运行已保留');});
 }
 private async openDebug(work:TestWork){
  const selected=await this.validateBuilds(work);
  if(!work.device)throw Error('开始抓包前请选择设备');
  await this.reserve(work);
  try{
   if(selected.buildId)await installAppBuild(this.store,selected.buildId,work.projectId,work.device);
   const session=await this.call('debug.start',{...selected,executionMode:executionMode(work.executionMode),projectId:work.projectId,device:work.device,configureDeviceProxy:true},work.id);
   work.entries.push({kind:'debug',id:session.run.id,at:new Date().toISOString(),label:'手动现场'});work.control='manual';work.captureNetwork=true;delete work.error;await this.save(work,'已交接为手动操作，流量保存在同一项工作');
  }catch(error){
   const runId=(error as any)?.runId??/\[runId: (session_[a-f0-9]+)\]/.exec(String(error))?.[1];
   if(runId&&!work.entries.some(entry=>entry.kind==='debug'&&entry.id===runId)){work.entries.push({kind:'debug',id:runId,at:new Date().toISOString(),label:'启动失败后的资源恢复'});work.control='paused';work.error=String(error);await this.save(work,'启动未完成；保留可恢复的会话资源所有权');}
   throw error;
  }finally{this.release(work);}
 }
 async list(projectId?:string){
  const rows=await this.store.list<TestWork>('test-works');
  return Promise.all(rows.filter(w=>!projectId||w.projectId===projectId).sort((a,b)=>b.updatedAt.localeCompare(a.updatedAt)).map(async w=>{
   const current=await this.current(w);return{...w,status:w.control==='paused'?'paused':current?.status??'draft',verdict:current?.verdict??'inconclusive',stage:current?.stage,summary:w.error??current?.summary,currentId:current?.id};
  }));
 }
 async get(key:string){
  const work=await this.store.get<TestWork>('test-works',key),current=await this.current(work),entry=work.entries.at(-1);
  if(current?.activeTaskId){
   try{
    const task=await this.store.get<any>('tasks',current.activeTaskId);
    // Live runs are registered before mission completion. Only expose this work's task.
    if(entry?.kind==='mission'&&task.missionId===current.id&&task.workId===work.id&&task.projectId===work.projectId){
     current.liveRunIds=[];
     for(const runId of task.ownedRunIds??[]){
      try{const run=await this.store.get<RunRecord>('runs',runId);if(run.projectId===work.projectId&&run.device.id===work.device?.id)current.liveRunIds.push(runId);}
      catch(e:any){if(e.code!=='ENOENT')throw e;}
     }
     try{current.activity=await this.store.get('task-progress',current.activeTaskId)}catch(e:any){if(e.code!=='ENOENT')throw e;}
    }
   }catch(e:any){if(e.code!=='ENOENT')throw e;}
  }
  const review=entry?.kind==='mission'?await missionReview(this.store,entry.id):undefined;
  const previousFailures=[];
  const compatibleReviews=[];
  const definitionIndex=work.definitionStart?work.entries.findIndex(e=>e.id===work.definitionStart):0;
  for(const old of work.entries.slice(0,-1).filter(e=>e.kind==='mission')){
   const previous=await missionReview(this.store,old.id);
   if(review&&previous.mission.sourceId===review.mission.sourceId&&work.entries.indexOf(old)>=definitionIndex)compatibleReviews.push(previous);
   for(const item of previous.items.filter(i=>i.state==='failed'))previousFailures.push({missionId:old.id,caseId:item.caseId,title:item.title,runIds:item.attempts.filter(a=>a.state==='failed').map(a=>a.runId)});
  }
  if(review&&compatibleReviews.length){
   const combined=new Map<string,any>();
   for(const history of [...compatibleReviews,review])for(const item of history.items){
    const scene=item.scenario?await this.store.get<Scenario>('scenarios',item.scenario.id):undefined;
    const key=digest({case:item.testCase,rules:scene?.rules??[]}),before=combined.get(key);
    const attempts=[...(before?.attempts??[]),...item.attempts].filter((a,i,all)=>all.findIndex(v=>v.runId===a.runId&&v.resultIndex===a.resultIndex)===i);
    combined.set(key,{...item,attempts,historicalFailure:attempts.some(a=>a.state==='failed'),latestMissionId:history.mission.id});
   }
   review.items=[...combined.values()];
   review.counts={passed:0,failed:0,blocked:0,inconclusive:0,running:0,not_run:0};for(const item of review.items)review.counts[item.state]++;
  }
  let coverage:any;
  const baseReview=compatibleReviews[0]??review;
  if(baseReview?.mission.suiteId){const suite=await this.store.get<any>('suites',baseReview.mission.suiteId),source=await this.store.get<any>('sources',baseReview.mission.sourceId);coverage={total:suite.coverage.length,covered:suite.coverage.filter((r:any)=>r.disposition==='covered').length,excluded:suite.coverage.filter((r:any)=>r.disposition==='not_applicable').length,deferred:suite.coverage.filter((r:any)=>r.disposition==='deferred'||!r.disposition).map((r:any)=>({...r,text:source.topics.find((t:any)=>t.id===r.sourceId)?.path?.join(' / ')??r.sourceId}))};}
  return{...work,status:work.control==='paused'?'paused':current?.status??'draft',verdict:current?.verdict??'inconclusive',presentation:workPresentation(work,current),current,review,coverage,previousFailures};
 }
 private async stop(work:TestWork){
  let current=await this.current(work);const entry=work.entries.at(-1);
  if(current?.status==='running'&&entry){
   if(entry.kind==='mission')await this.call('mission.cancel',{missionId:entry.id},work.id);
   else if(entry.kind==='debug')await this.call('session.cancel',{runId:entry.id},work.id);
   else await this.call('version.run.cancel',{id:entry.id},work.id);
  }
  current=await this.current(work);
  let issues=await this.cleanupIssues(work,current);
  for(const issue of issues){
   if(entry?.kind==='debug')await this.call('session.cancel',{runId:issue.runId},work.id);
   else await this.call('run.cancel',{runId:issue.runId},work.id);
  }
  current=await this.current(work);issues=await this.cleanupIssues(work,current);
  if(current?.status==='running'||issues.length)throw new Error(`Cannot release work ${work.id}; lifecycle cleanup is incomplete${issues.length?`: ${issues.map(i=>`${i.runId}: ${i.reason}`).join('; ')}`:''}`);
 }
 async pause(key:string){return this.change(key,async w=>{await this.stop(w);w.control='paused';await this.save(w,'已暂停并释放设备；原数据和证据保留');return this.get(key);});}
 async takeover(key:string){return this.change(key,async w=>{await this.validateBuilds(w);if(w.device?.platform!=='android')throw Error('当前仅 Android 支持手动抓包接管');await this.stop(w);
  const stopped=await this.current(w);let scene:Scenario|undefined;
  if(w.entries.at(-1)?.kind==='mission'&&stopped?.runIds?.length){const runId=stopped.runIds.at(-1);const contract=await this.store.get<any>(`runs/${runId}`,'contract');if(contract.scenario?.rules?.length){scene=await this.store.get<Scenario>('scenarios',contract.scenario.id);}}
  w.control='paused';await this.save(w,'正在交接设备');try{await this.openDebug(w);if(scene){await this.call('debug.apply',{runId:w.entries.at(-1)!.id,scenarioId:scene.id},w.id);w.seedScenarioIds=[scene.id];await this.save(w,'继续使用刚才的测试数据');}}catch(e){w.error=String(e);await this.save(w);throw e;}return this.get(key);});}
 async finish(key:string){return this.change(key,async w=>{await this.stop(w);w.control='finished';delete w.error;await this.save(w,'本次工作已结束');return this.get(key);});}
 async verify(key:string,input:any){return this.change(key,async w=>{
  await this.validateBuilds(w);
  assertExecutionMode(input.executionMode,w.executionMode);
  const goal=z.string().trim().min(1).max(24000).parse(input.goal);
  const seeds=z.array(z.string()).max(30).parse(input.seedScenarioIds??w.seedScenarioIds);
  if((await this.store.get<Project>('projects',w.projectId)).platform!=='android'&&seeds.length)throw Error('该平台尚未接通 Mock；不能将规则当作已激活数据验证');
  for(const id of seeds)if((await this.store.get<Scenario>('scenarios',id)).projectId!==w.projectId)throw Error('数据不属于当前工作');
  const evidence=w.entries.filter(e=>e.kind==='debug').map(e=>e.id);
  await this.stop(w);w.goal=goal;w.seedScenarioIds=seeds;await this.save(w,'补充目标已保存，原运行保持可查');await this.launch(w,false,evidence);return this.get(key);
 });}
 async continue(key:string,input:any={}){return this.change(key,async w=>{
  await this.validateBuilds(w);
  assertExecutionMode(input.executionMode,w.executionMode);
  if(input.device){const selected=DeviceSchema.parse(input.device),project=await this.store.get<Project>('projects',w.projectId);if(selected.platform!==project.platform)throw Error('设备平台与当前哔哩哔哩客户端不匹配');if(w.allowAccountActions&&w.device?.id!==selected.id)throw Error('不能把测试账号授权转移到其他设备');w.device=selected;}
  let current=await this.current(w);const entry=w.entries.at(-1);
  if(!w.device)throw Error('请选择测试设备');
  if(current?.status==='running')throw Error('工作仍在运行');
  if((await this.cleanupIssues(w,current)).length){await this.stop(w);current=await this.current(w);}
  if(entry?.kind==='mission')sameBuildSelection(await validateOwnerBuild(this.store,current),w);
  await this.reserve(w);
  try{
   if(entry?.kind==='mission'&&current?.status==='waiting_device'){if(w.buildId)await installAppBuild(this.store,w.buildId,w.projectId,w.device);await this.call('mission.resume',{executionMode:executionMode(w.executionMode),missionId:entry.id,device:w.device},w.id);}
   else if(entry?.kind==='mission'&&current?.fullSourcePlan&&!current?.suiteId&&['cancelled','blocked'].includes(current.status))await this.call('mission.plan.resume',{executionMode:executionMode(w.executionMode),missionId:entry.id},w.id);
   else if(entry?.kind==='mission'&&current?.status==='planned'){
    sameBuildSelection(current,w);if(w.buildId)await installAppBuild(this.store,w.buildId,w.projectId,w.device);
    const next=await this.call('mission.plan.execute',{executionMode:executionMode(w.executionMode),missionId:entry.id,device:w.device,captureNetwork:w.captureNetwork,autoData:w.captureNetwork,allowAccountActions:w.allowAccountActions,authorizeTaskTools:true},w.id);
    w.entries.push({kind:'mission',id:next.id,at:new Date().toISOString(),label:'执行已准备条件'});
   }else if(entry?.kind==='mission'&&current?.executionPackageId){
    const review=await missionReview(this.store,entry.id);
    const pending=[...new Set(review.items.filter(i=>!['passed','failed'].includes(i.state)).map(i=>i.caseId))];
    if(!pending.length)throw Error('所有检查已有结果；需要重验时请选择复测');
    if(w.allowAccountActions&&review.items.some(i=>pending.includes(i.caseId)&&i.attempts.length))throw Error('中断用例包含账号状态操作，请先接管核对实际状态，再明确选择该用例复测');
    if(w.buildId)await installAppBuild(this.store,w.buildId,w.projectId,w.device);
    const next=await this.call('mission.replay',{executionMode:executionMode(w.executionMode),missionId:entry.id,device:w.device,caseIds:pending,allowAccountActions:w.allowAccountActions,authorizeTaskTools:true},w.id);
    w.entries.push({kind:'mission',id:next.id,at:new Date().toISOString(),label:'继续未完成检查'});
   }else if(entry?.kind==='regression'){
    const referenceMissionId=w.referenceMissionId??current.referenceMissionId,reference=await this.store.get<Mission>('missions',referenceMissionId);
    sameBuildSelection(await validateOwnerBuild(this.store,reference),w);
    const next=await this.call('version.run.start',{executionMode:executionMode(w.executionMode),workId:w.id,referenceMissionId,devices:input.device?[w.device]:current.devices,candidateBuildId:w.candidateBuildId,allowAccountActions:w.allowAccountActions},w.id);
    w.referenceMissionId=referenceMissionId;w.entries.push({kind:'regression',id:next.id,at:new Date().toISOString(),label:'继续原条件版本回归'});
   }else if(w.kind==='mock'){await this.openDebug(w);return this.get(key);}
   else{await this.launch(w);return this.get(key);}
   w.control='automatic';delete w.error;await this.save(w,'继续执行，历史失败不覆盖');const nextEntry=w.entries.at(-1);if(w.candidateBuildId&&nextEntry?.kind==='mission')this.follow(w.id,nextEntry.id);return this.get(key);
  }finally{this.release(w);}
 });}
 async rerun(key:string,input:any){return this.change(key,async w=>{
  await this.validateBuilds(w);
  assertExecutionMode(input.executionMode,w.executionMode);
  const requested=input.missionId===undefined?undefined:z.string().parse(input.missionId);const entry=requested?w.entries.find(e=>e.kind==='mission'&&e.id===requested):[...w.entries].reverse().find(e=>e.kind==='mission');if(!entry||!w.device)throw Error('当前没有可复测的用例或设备');
  const current=await this.current(w);if(current?.status==='running')throw Error('请先暂停当前设备操作');
  if((await this.cleanupIssues(w,current)).length)await this.stop(w);
  const caseIds=input.caseIds===undefined?undefined:z.array(z.string()).min(1).parse(input.caseIds);
  sameBuildSelection(await validateOwnerBuild(this.store,await this.store.get<Mission>('missions',entry.id)),w);
  await this.reserve(w);try{if(w.buildId)await installAppBuild(this.store,w.buildId,w.projectId,w.device);const next=await this.call('mission.replay',{executionMode:executionMode(w.executionMode),missionId:entry.id,device:w.device,caseIds,allowAccountActions:w.allowAccountActions,authorizeTaskTools:true},w.id);w.entries.push({kind:'mission',id:next.id,at:new Date().toISOString(),label:'原条件复测'});w.control='automatic';delete w.error;await this.save(w,'新一次复测已启动');if(w.candidateBuildId)this.follow(w.id,next.id);return this.get(key);}finally{this.release(w);}
 });}
 async ownSession(key:string,runId:string){const w=await this.store.get<TestWork>('test-works',key);if(w.entries.at(-1)?.kind!=='debug'||w.entries.at(-1)?.id!==runId||w.control!=='manual')throw Error('该手动会话不属于当前工作');return w;}
 async openCapture(runId:string){
  const run=await this.store.get<RunRecord>('runs',runId),contract=await this.store.get<any>(`runs/${runId}`,'contract');
  requireBilibili(await this.store.get<Project>('projects',run.projectId));
  if(run.status==='running'||!contract.debug||digest(contract)!==run.contractHash)throw Error('请选择完整归档的日常抓包；活动会话从原工作继续');
  const selected=await validateOwnerBuild(this.store,run as RunRecord&BuildSelection);await assertRunBuild(this.store,selected,run,contract,!run.results.length);
  const existing=(await this.store.list<TestWork>('test-works')).find(w=>w.entries.some(e=>e.kind==='debug'&&e.id===run.id));if(existing){await this.validateBuilds(existing);sameBuildSelection(existing,selected);return this.get(existing.id);}
  const now=new Date().toISOString(),work:TestWork={id:id('work'),executionMode:executionMode(contract.hostExecutionMode),buildId:contract.buildId,buildBinding:contract.buildBinding,projectId:run.projectId,kind:'mock',title:'抓包回看 · '+new Date(run.startedAt).toLocaleDateString(),goal:'从已保存流量继续调试和验证',createdAt:now,updatedAt:now,control:'finished',device:run.device,sourceIds:[],sampleIds:[],seedScenarioIds:[],captureNetwork:true,allowAccountActions:false,entries:[{kind:'debug',id:run.id,at:run.startedAt,label:'已归档的日常抓包'}],events:[]};
  await freezeBuildSelection(this.store,work.id,work);await freezeBuildSelection(this.store,work.id+'_candidate',{});await this.store.put('test-works',work.id,work,true);return this.get(work.id);
 }
 async reprepare(key:string){return this.change(key,async w=>{
  await this.validateBuilds(w);await this.stop(w);const entry=[...w.entries].reverse().find(e=>e.kind==='mission');
  if(!entry){await this.launch(w);return this.get(key);}
  sameBuildSelection(await validateOwnerBuild(this.store,await this.store.get<Mission>('missions',entry.id)),w);
  await this.reserve(w);try{
  if(w.buildId&&w.device)await installAppBuild(this.store,w.buildId,w.projectId,w.device);
  const next=await this.call('mission.reprepare',{executionMode:executionMode(w.executionMode),missionId:entry.id,device:w.device,captureNetwork:w.captureNetwork,allowAccountActions:w.allowAccountActions},w.id);
  w.entries.push({kind:'mission',id:next.id,at:new Date().toISOString(),label:'重新准备原始要求'});w.definitionStart=next.id;w.control='automatic';delete w.error;await this.save(w,'重新准备当前要求；旧设计与结果保留在历史中');if(w.candidateBuildId)this.follow(w.id,next.id);return this.get(key);
  }finally{this.release(w);}
 });}
 async regress(input:any){
  const v=z.object({executionMode:ExecutionModeSchema.optional(),referenceMissionId:z.string(),candidateBuildId:z.string().optional(),devices:RegressionDevicesSchema,allowAccountActions:z.boolean().default(false),authorizeTaskTools:z.literal(true)}).strict().parse(input);
  const m=await this.store.get<Mission>('missions',v.referenceMissionId);
  requireBilibili(await this.store.get<Project>('projects',m.projectId));
  if(!m.executionPackageId)throw Error('请先选一项已完成数据准备的验证任务');
  const project=await this.store.get<Project>('projects',m.projectId);
  if(v.candidateBuildId&&project.platform!=='android'&&(project.platform!=='ios'||v.devices.some(device=>device.platform!=='ios'||device.kind!=='simulator')))throw Error('测试包安装只支持 Android 或明确选择的 iOS 模拟器');
  const selected=await validateOwnerBuild(this.store,m),candidate=await resolveBuildSelection(this.store,project,v.candidateBuildId);
  const now=new Date().toISOString(),work:TestWork={id:id('work'),...selected,referenceMissionId:m.id,candidateBuildId:v.candidateBuildId,candidateBuildBinding:candidate.buildBinding,executionMode:executionMode(v.executionMode,m.executionMode),projectId:m.projectId,title:'回归 · '+m.request.slice(0,48),goal:m.request,kind:'regression',createdAt:now,updatedAt:now,control:'automatic',device:v.devices[0],sourceIds:m.attachmentSourceIds??[],sampleIds:m.sampleIds??[],seedScenarioIds:m.scenarioIds,captureNetwork:m.captureNetwork,allowAccountActions:v.allowAccountActions,entries:[],events:[]};
  await freezeBuildSelection(this.store,work.id,work);await freezeBuildSelection(this.store,work.id+'_candidate',candidate);await this.store.put('test-works',work.id,work,true);
  try{const next=await this.call('version.run.start',{executionMode:executionMode(work.executionMode),workId:work.id,referenceMissionId:m.id,devices:v.devices,candidateBuildId:v.candidateBuildId,allowAccountActions:v.allowAccountActions},work.id);work.entries.push({kind:'regression',id:next.id,at:now,label:'原条件版本回归'});await this.save(work,'自动复用原要求与数据，按检查点比较新结果');}
  catch(e){work.control='paused';work.error=e instanceof Error?e.message:String(e);await this.save(work);}
  return this.get(work.id);
 }
 async attachVersion(key:string,runId:string){return this.change(key,async w=>{await this.validateBuilds(w);if((await this.current(w))?.status==='running')throw Error('请先结束当前执行');const record=await this.store.get<any>('version-runs',runId);if(record.workId!==w.id||record.projectId!==w.projectId)throw Error('版本运行不属于当前工作');sameBuildSelection(await validateOwnerBuild(this.store,await this.store.get<Mission>('missions',record.referenceMissionId)),w);sameBuildSelection(await validateOwnerBuild(this.store,record),{buildId:w.candidateBuildId,buildBinding:w.candidateBuildBinding});w.kind='regression';w.referenceMissionId=record.referenceMissionId;w.control='automatic';w.entries.push({kind:'regression',id:runId,at:new Date().toISOString(),label:'版本回归'});await this.save(w);return this.get(key);});}
}
