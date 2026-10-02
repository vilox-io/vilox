import {resolveBuildSelection,freezeBuildSelection,validateOwnerBuild} from './app-build-binding.js';
import {executionMode,assertExecutionMode,type ExecutionMode} from './external-host.js';
import {requirementGaps,subsetRequirementCoverage} from './requirement-coverage.js';
import {needsNetworkEvidence} from './evidence-capabilities.js';
import {planningGroups,combinePlanningBatches,validatePlanningBatch} from './planning.js';
import type {SourceDocument} from './contracts.js';
import {Store,id,digest} from './store.js';
import {freezeExecution,verifyExecution} from './execution-package.js';
import {aggregate,type Device,type Suite,type Project,type Scenario,type RunRecord} from './contracts.js';
import type {Analysis} from './research.js';
import type {Mission} from './mission-contract.js';
export type {Mission} from './mission-contract.js';

interface Executor {prepare(input:any):Promise<any>;start(id:string):Promise<any>;wait(id:string):Promise<void>;cancel(id:string):void|Promise<void>;devices():Promise<Device[]>;}
export class Missions {
 private active=new Map<string,{cancelled:boolean;done:Promise<void>;taskId?:string}>();
 private starting=new Set<string>();
 constructor(private store:Store,private executor:Executor,private deviceReserved:(deviceId:string,workId?:string)=>boolean=()=>false){}
 async recover(){for(const m of await this.store.list<Mission>('missions'))if(m.status==='running'){
  if(m.executionMode==='external'){
   // Collect authoritative task ownership before revoking the interrupted phase.
   const taskIds=new Set([...m.taskIds,...(m.activeTaskId?[m.activeTaskId]:[])]);
   let failed=m.verdict==='failed';
   for(const taskId of taskIds){
    let task:any;try{task=await this.store.get('tasks',taskId);}catch(error:any){if(error.code==='ENOENT')continue;throw error;}
    if(task.missionId!==m.id||task.projectId!==m.projectId)continue;
    const field=task.kind==='discover'?'discoveryRunIds':'runIds';m[field]=[...new Set([...m[field],...(task.ownedRunIds??[])])];failed ||= task.verdict==='failed';
   }
   for(const runId of [...m.runIds,...m.discoveryRunIds])try{const run=await this.store.get<RunRecord>('runs',runId);failed ||= run.verdict==='failed'||run.results.some(r=>r.verdict==='failed'||r.checks.some(c=>c.verdict==='failed'));}catch(error:any){if(error.code!=='ENOENT')throw error;}
   m.status='blocked';m.verdict=failed?'failed':'blocked';m.summary='External owner interrupted; previous claim revoked, evidence and cleanup ownership retained';delete m.activeTaskId;await this.save(m);
  }
  else if(m.ownerPid!==process.pid){try{process.kill(m.ownerPid,0);}catch(e:any){if(e.code==='ESRCH'){m.status='blocked';m.summary='执行进程中断，已有证据保留；未声明通过。';await this.save(m);}}}
 }}
 async start(input:Omit<Mission,'id'|'createdAt'|'ownerPid'|'status'|'stage'|'taskIds'|'discoveryRunIds'|'runIds'|'scenarioIds'|'verdict'|'gaps'|'timeline'>){
  const project=await this.store.get<Project>('projects',input.projectId);
  const selected=await resolveBuildSelection(this.store,project,input.buildId,input.buildBinding);
  if(project.model.kind!=='host')throw new Error('智能任务使用已接入的编码入口，请将项目执行方式设为 Codex');
  if(input.device&&input.device.platform!==project.platform)throw new Error('任务 App 与设备平台不一致');
  if(input.device&&this.deviceReserved(input.device.id,input.workId))throw new Error('设备已由其他任务预留，请排队或选择其他设备');
  if(project.platform!=='android'&&(input.autoData||input.captureNetwork||input.seedScenarioIds?.length||input.sampleIds?.length))throw new Error(`${project.platform} 当前仅支持无网络采集、无 Mock 的界面用例`);
  if(input.device&&this.starting.has(input.device.id))throw new Error('设备任务正在启动');
  if(input.device)this.starting.add(input.device.id);
  try{
   if(input.device&&(await this.store.list<Mission>('missions')).some(m=>m.status==='running'&&m.device?.id===input.device!.id))throw new Error('设备已有智能测试任务');
   const m:Mission={...input,...selected,executionMode:executionMode(input.executionMode),id:id('mission'),createdAt:new Date().toISOString(),ownerPid:process.pid,status:'running',stage:'understanding',taskIds:[],discoveryRunIds:[...(input.initialEvidenceRunIds??[])],runIds:[],scenarioIds:[],verdict:'inconclusive',gaps:[...(input.inheritedGaps??[])],timeline:[]};
   await freezeBuildSelection(this.store,m.id,m);await this.store.put('missions',m.id,m,true);this.launch(m);return structuredClone(m);
  }finally{if(input.device)this.starting.delete(input.device.id);}
 }
 async executePlan(key:string,device:Device,options:{executionMode?:ExecutionMode;captureNetwork:boolean;autoData:boolean;allowAccountActions:boolean}){
  const previous=await this.store.get<Mission>('missions',key);const selected=await validateOwnerBuild(this.store,previous);
  if(previous.status!=='planned'||!previous.fullSourcePlan||!previous.suiteId||!previous.analysisId)throw Error('仅可执行已保存完成的全量设计');
  const suite=await this.store.get<Suite>('suites',previous.suiteId),source=await this.store.get<SourceDocument>('sources',previous.sourceId);
  if(suite.projectId!==previous.projectId||suite.sourceHash!==source.hash)throw Error('计划与原始项目或来源不一致');
  if(options.autoData&&!options.captureNetwork)throw Error('自动准备 Mock 需要开启本次网络采集');
  return this.start({...selected,workId:previous.workId,executionMode:assertExecutionMode(options.executionMode,previous.executionMode),projectId:previous.projectId,sourceId:previous.sourceId,request:previous.request,device,
   inheritedGaps:previous.gaps,seedScenarioIds:previous.seedScenarioIds,fullSourcePlan:false,autoData:options.autoData&&suite.cases.some(c=>c.design?.dataStrategy==='generated'),captureNetwork:options.captureNetwork,allowAccountActions:options.allowAccountActions,
   maxCases:suite.cases.length,analysisId:previous.analysisId,suiteId:suite.id,parentMissionId:previous.id,parentRelation:'plan',attachmentSourceIds:previous.attachmentSourceIds});
 }
 async replay(key:string,device:Device,options:{executionMode?:ExecutionMode;caseIds?:string[];allowAccountActions?:boolean;workId?:string;buildId?:string|null}={}){
  const previous=await this.store.get<Mission>('missions',key),originalSelection=await validateOwnerBuild(this.store,previous);
  // null explicitly selects an unbound candidate; undefined preserves a continuation.
  const selected=options.buildId===undefined?originalSelection:await resolveBuildSelection(this.store,await this.store.get<Project>('projects',previous.projectId),options.buildId??undefined);
  if(this.deviceReserved(device.id,options.workId??previous.workId))throw new Error('设备已由其他任务预留，请排队或选择其他设备');
  if(previous.device?.platform!==device.platform)throw new Error('复测设备与原任务平台不一致');
  if(previous.device?.id!==device.id&&(!options.workId||previous.allowAccountActions))throw new Error('需要原任务设备；跨设备回归仅允许已授权工作中的独立状态用例');
  if(previous.executionPackageId){
   if(['running','waiting_device'].includes(previous.status))throw Error('原任务尚未结束');
   const project=await this.store.get<Project>('projects',previous.projectId);
   const original=await verifyExecution(this.store,previous.executionPackageId,project);
   if(original.sourceId!==previous.sourceId||original.suite.id!==previous.executionSuiteId)throw Error('执行包不属于原任务的冻结范围');
   if(original.allowAccountActions&&options.allowAccountActions!==true)throw Error('本次复测包含账号操作，请确认当前测试账号与操作条件');
   const keys=options.caseIds??original.suite.cases.map(c=>c.id);
   if(!keys.length||new Set(keys).size!==keys.length||keys.some(k=>!original.suite.cases.some(c=>c.id===k)))throw Error('复测用例不属于原冻结执行范围');
   const suite:Suite={...original.suite,id:id('suite'),createdAt:new Date().toISOString(),title:original.suite.title+' · 复测',cases:original.suite.cases.filter(c=>keys.includes(c.id)),requirementCoverage:subsetRequirementCoverage(original.suite,keys),coverage:original.suite.coverage.map(c=>({...c,caseIds:c.caseIds.filter(k=>keys.includes(k)),...(c.caseIds.some(k=>!keys.includes(k))?{disposition:'deferred' as const,reason:'本次仅复测所选用例，其余范围保留在原任务'}:{})}))};
   const scenes:Scenario[]=[];
   for(const s of original.scenarios){const caseIds=s.caseIds.filter(k=>keys.includes(k));if(!caseIds.length)continue;if(caseIds.length===s.caseIds.length){scenes.push(s);continue;}
    const scene={...s,id:id('scene'),caseIds,createdAt:new Date().toISOString(),notes:s.notes+'\n复测绑定源场景：'+s.id};
    const {projectId,baselineHash,rules,patches,strictHosts}=scene;scene.hash=digest({projectId,baselineHash,rules,patches,caseIds,strictHosts});await this.store.put('scenarios',scene.id,scene,true);scenes.push(scene);
   }
   await this.store.put('suites',suite.id,suite,true);
   const pkg=await freezeExecution(this.store,project,original.sourceId,suite,scenes,original.captureNetwork,original.allowAccountActions,original.id);
   return this.start({...selected,executionMode:executionMode(options.executionMode,previous.executionMode),workId:options.workId??previous.workId,inheritedGaps:previous.gaps,projectId:previous.projectId,sourceId:original.sourceId,request:previous.request,device,autoData:false,captureNetwork:pkg.captureNetwork,allowAccountActions:pkg.allowAccountActions,maxCases:suite.cases.length,analysisId:previous.analysisId,suiteId:suite.id,executionSuiteId:suite.id,executionPackageId:pkg.id,parentMissionId:previous.id,replayCaseIds:keys,attachmentSourceIds:previous.attachmentSourceIds});
  }
  if(previous.status!=='completed'||!previous.analysisId||!previous.suiteId||!previous.executionSuiteId)throw new Error('原任务没有可复测的完整冻结用例');
  if(previous.autoData||previous.captureNetwork||previous.allowAccountActions||previous.scenarioIds.length)throw new Error('历史任务未保存冻结执行包，不能直接复用；请按原目标重新准备一次');
  if(options.caseIds)throw Error('历史任务仅支持整套界面用例复测');
  return this.start({...selected,workId:options.workId??previous.workId,executionMode:executionMode(options.executionMode,previous.executionMode),projectId:previous.projectId,sourceId:previous.sourceId,request:previous.request,device,autoData:false,captureNetwork:false,allowAccountActions:false,maxCases:previous.maxCases,analysisId:previous.analysisId,suiteId:previous.suiteId,executionSuiteId:previous.executionSuiteId,parentMissionId:previous.id,attachmentSourceIds:previous.attachmentSourceIds});
 }
 private launch(m:Mission){const state={cancelled:false,done:Promise.resolve(),taskId:undefined as string|undefined};this.active.set(m.id,state);state.done=this.execute(m,state).finally(()=>this.active.delete(m.id));}
 private save(m:Mission){return this.store.put('missions',m.id,m);}
 private async stage(m:Mission,stage:Mission['stage'],message:string){m.stage=stage;m.timeline.push({stage,at:new Date().toISOString(),message});await this.save(m);}
 async resumePlanning(key:string){
  if(this.starting.has('plan:'+key)||this.active.has(key))throw Error('全量规划正在执行');this.starting.add('plan:'+key);
  try{
   const m=await this.store.get<Mission>('missions',key);await validateOwnerBuild(this.store,m);
   if(!m.fullSourcePlan||!['blocked','cancelled'].includes(m.status))throw Error('只能继续中断的全量规划');
   for(const taskId of m.taskIds){const task=await this.store.get<any>('tasks',taskId);if(['pending','running'].includes(task.status)){task.status='blocked';task.summary='规划继续前已撤销旧执行者';await this.store.put('tasks',taskId,task);}}
   m.status='running';m.ownerPid=process.pid;delete m.endedAt;delete m.activeTaskId;await this.save(m);this.launch(m);return m;
  }finally{this.starting.delete('plan:'+key);}
 }
 async resume(key:string,device:Device){
  if(this.starting.has('resume:'+key)||this.starting.has(device.id))throw new Error('任务或设备正在恢复');this.starting.add('resume:'+key);this.starting.add(device.id);
  try{
  const m=await this.store.get<Mission>('missions',key);await validateOwnerBuild(this.store,m);if(this.active.has(key)||m.status!=='waiting_device')throw new Error('仅等待设备的任务可以继续');
  const project=await this.store.get<Project>('projects',m.projectId);if(project.platform!==device.platform)throw new Error('任务 App 与设备平台不一致');if(this.deviceReserved(device.id,m.workId))throw new Error('设备已由任务队列预留，请排队或选择其他设备');
  const connected=(await this.executor.devices()).find(d=>d.id===device.id&&d.status==='device'&&d.platform===device.platform);if(!connected)throw new Error('所选设备未连接或驱动未就绪');if(m.device?.platform&&m.device.platform!==connected.platform)throw new Error('任务平台与设备不匹配');if(connected.platform!=='android'&&(m.autoData||m.captureNetwork||m.seedScenarioIds?.length))throw new Error(`${connected.platform} 当前不支持网络采集与 Mock`);if(m.allowAccountActions&&m.device?.id!==connected.id)throw new Error('账号操作授权绑定原测试设备，不能自动转移到另一台手机；请为新设备单独建立任务范围');
  if((await this.store.list<Mission>('missions')).some(x=>x.id!==key&&x.status==='running'&&x.device?.id===connected.id))throw new Error('设备已有智能测试任务');
  m.device=connected;m.status='running';m.ownerPid=process.pid;delete m.endedAt;await this.save(m);this.launch(m);return m;
  }finally{this.starting.delete('resume:'+key);this.starting.delete(device.id);}
 }
 private async execute(m:Mission,state:{cancelled:boolean;taskId?:string}){
  const guard=()=>{if(state.cancelled)throw new Error('用户停止了本次测试');};
  const phase=async(kind:string,request:string,extra:any={})=>{
   guard();const seedData=await Promise.all((m.seedScenarioIds??[]).map(k=>this.store.get<Scenario>('scenarios',k)));if(seedData.some(s=>s.projectId!==m.projectId))throw Error('保存数据越过当前环境');const t=await this.executor.prepare({buildId:m.buildId,buildBinding:m.buildBinding,executionMode:executionMode(m.executionMode),workId:m.workId,sampleIds:m.sampleIds,seedScenarioIds:m.seedScenarioIds,rules:seedData.length===1?seedData[0]!.rules:[],projectId:m.projectId,sourceId:m.sourceId,missionId:m.id,device:m.device,captureNetwork:m.captureNetwork,configureDeviceProxy:m.captureNetwork,kind,request,analysisId:m.analysisId,maxCases:m.maxCases,allowAccountActions:m.allowAccountActions,startupPolicy:'case',coldStart:false,...extra});
   if(kind==='run'&&t.executionPackageId)m.executionPackageId=t.executionPackageId;
   m.taskIds.push(t.id);m.activeTaskId=t.id;state.taskId=t.id;await this.save(m);if(state.cancelled){try{await this.executor.cancel(t.id);}catch{}await this.store.put('tasks',t.id,{...await this.store.get<any>('tasks',t.id),status:'blocked',summary:'任务在启动前已取消',endedAt:new Date().toISOString()});guard();}await this.executor.start(t.id);if(state.cancelled)this.executor.cancel(t.id);await this.executor.wait(t.id);
   const result=await this.store.get<any>('tasks',t.id);
   if(kind==='discover')m.discoveryRunIds.push(...(result.ownedRunIds??[]));if(kind==='run')m.runIds.push(...(result.ownedRunIds??[]));
   delete m.activeTaskId;delete state.taskId;await this.save(m);guard();if(result.status!=='completed')throw new Error(result.summary||result.error||'执行阶段没有提交结果');return result;
  };
  try{
   if(m.parentMissionId&&m.executionPackageId){
    const pkg=await verifyExecution(this.store,m.executionPackageId,await this.store.get<Project>('projects',m.projectId));
    m.scenarioIds=pkg.scenarios.map(s=>s.id);
    m.gaps=[...new Set([...m.gaps,...requirementGaps(pkg.suite)])];
    const connected=(await this.executor.devices()).find(d=>d.id===m.device?.id&&d.platform===m.device?.platform&&d.status==='device');
    if(!connected)throw Error('原复测设备已离线；冻结数据保留，请重新连接后复测');
    await this.stage(m,'verifying','复用冻结用例与独立数据，重新核对现场并保存新证据');
    const done=await phase('run',m.request+'\n这是原数据复测。保持冻结预期与场景，不重新规划或生成 Mock。先核对前置状态，不盲目重复已发生的账号操作。',{suiteId:pkg.suite.id,scenarioIds:m.scenarioIds,executionPackageId:pkg.id,captureNetwork:pkg.captureNetwork,configureDeviceProxy:pkg.captureNetwork,coldStart:false});
    await this.stage(m,'report','本次复测独立归档，原任务及首次失败保持可查');m.verdict=done.verdict??'inconclusive';if(m.gaps.length&&m.verdict==='passed')m.verdict='inconclusive';m.status=m.gaps.length?'partial':'completed';m.summary=done.summary;return;
   }
   if(!m.analysisId){await this.stage(m,'understanding','阅读需求与所选代码，区分明确要求、测试风险和待确认问题');const t=await phase('analyze',m.request);m.analysisId=t.analysisId;await this.save(m);}
   const analysis=await this.store.get<Analysis>('analyses',m.analysisId!);
   if(m.fullSourcePlan&&!m.suiteId){
    const source=await this.store.get<SourceDocument>('sources',m.sourceId),groups=planningGroups(source,m.planningBatchSize??12);
    m.planningSuiteIds??=[];m.planningTotal=source.topics.length;
    if(m.planningSuiteIds.length>groups.length)throw Error('已保存规划批次超出当前来源范围');
    m.planningCaseCount=0;for(const [index,key] of m.planningSuiteIds.entries())m.planningCaseCount+=validatePlanningBatch(source,groups[index]!,await this.store.get('suites',key),m.projectId).cases.length;
    for(let index=m.planningSuiteIds.length;index<groups.length;index++){
     guard();await this.stage(m,'designing',`全量设计 ${index+1}/${groups.length} 批；已处理 ${groups.slice(0,index).flat().length}/${source.topics.length} 个来源条目`);
     const done=await phase('plan',m.request+'\n逐项处理 task.planningSourceIds；task.planningContext 包含当前条目及祖先路径，task.analysis 保存全局要求。先使用这两者，歧义再读原始来源中的关联分支；不必每批重复读取整份文档。读取 contracts.planningBatch，保存 planningBatch:true 的一份计划。纯标题可说明不适用；无法确认的功能必须记为 deferred，不得假装已覆盖。每批独立保存，不操作设备。',{maxCases:48,planningSourceIds:groups[index],planningContext:source.topics.filter(t=>groups[index]!.includes(t.id))});
     if(done.suiteIds?.length!==1)throw Error('每个全量规划批次需要一份来源明确的设计');
     const savedBatch=validatePlanningBatch(source,groups[index]!,await this.store.get('suites',done.suiteIds[0]),m.projectId);m.planningCaseCount+=savedBatch.cases.length;m.planningCaseTitles=savedBatch.cases.slice(-8).map(c=>c.title);
     m.planningSuiteIds.push(done.suiteIds[0]);m.planningProcessed=groups.slice(0,index+1).flat().length;await this.save(m);
    }
    const batches=await Promise.all(m.planningSuiteIds.map(key=>this.store.get('suites',key)));
    const suite=combinePlanningBatches(source,m.projectId,batches,m.planningBatchSize??12);await this.store.put('suites',suite.id,suite,true);m.suiteId=suite.id;
    const deferred=suite.coverage.filter(row=>row.disposition==='deferred');
    m.gaps=[...requirementGaps(suite),...deferred.map(row=>row.sourceId+'：'+row.reason),...analysis.questions.map(q=>q.question),...suite.cases.flatMap(c=>c.unresolved.map(reason=>c.title+'：'+reason))];m.verdict='inconclusive';m.status='planned';
    await this.stage(m,'report',`已逐项处理 ${source.topics.length} 个来源，生成 ${suite.cases.length} 个用例；${deferred.length} 项仍待补充。尚未执行设备验证。`);
    m.summary='全量设计已保存；规划完成不等于业务验收通过。';
    if(m.autoExecute){m.status='running';await this.save(m);}
    else{if(m.executeAfterPlan){guard();await this.save(m);const child=await this.executePlan(m.id,m.executeAfterPlan.device,m.executeAfterPlan);m.executionMissionId=child.id;m.summary='完整计划已保存，正在准备与执行固定用例。';await this.save(m);if(state.cancelled){await this.cancel(child.id).catch(()=>{});guard();}}return;}
   }
   if(!m.suiteId){
    await this.stage(m,'designing','从需求设计正常、边界、异常和状态切换测试；为每项检查保留依据');
    const t=await phase('plan',`${m.request}\n分析已完成。结合 task.analysis 设计至多 ${m.maxCases} 个有价值的用例。不是改写现有脚本。用 design 标记分类、依据及 live/generated 数据策略。推测预期保持 unresolved。接口和 Mock 的发现属于后续阶段，不应因尚无 Mock 而阻塞。`);
    if(t.suiteIds?.length!==1)throw new Error('需要一个完整、来源可追溯的测试设计');m.suiteId=t.suiteIds[0];await this.save(m);
   }
   const suite=await this.store.get<Suite>('suites',m.suiteId!);
   const project=await this.store.get<Project>('projects',m.projectId);
   const ready=suite.cases.filter(c=>!c.unresolved.length&&!c.preconditions.length&&c.design?.basis!=='hypothesis'&&(project.platform==='android'||!c.checks.some(needsNetworkEvidence)));
   const deferred=suite.coverage.filter(c=>c.disposition==='deferred');
   m.gaps=[...requirementGaps(suite),...(m.inheritedGaps??[]),...(deferred.length?['本轮未覆盖：'+deferred.length+' 个来源节点，完整范围清单保留在测试设计中。']:[]),...analysis.questions.map(q=>q.question),...suite.cases.filter(c=>!ready.includes(c)).map(c=>c.title+'：'+[...c.unresolved,...c.preconditions,c.design?.basis==='hypothesis'?'验收预期仍是假设':'',project.platform!=='android'&&c.checks.some(needsNetworkEvidence)?`${project.platform} 尚未接通网络证据`:'' ].filter(Boolean).join('；'))];
   if(!ready.length){const unsupported=project.platform!=='android'&&suite.cases.some(c=>c.checks.some(needsNetworkEvidence));m.status=unsupported?'blocked':'needs_input';m.summary=unsupported?`已完成测试设计；${project.platform} 的网络证据与 Mock 尚未接通，当前没有可执行的界面用例。`:'已完成测试设计；目前没有验收依据完整的用例。请补充待确认要求。';return;}
   if(!m.executionSuiteId){
    const execution={...suite,id:id('suite'),title:suite.title+' · 可执行部分',cases:ready,requirementCoverage:subsetRequirementCoverage(suite,ready.map(c=>c.id)),coverage:suite.coverage.map(c=>({...c,caseIds:c.caseIds.filter(k=>ready.some(r=>r.id===k)),reason:c.caseIds.some(k=>!ready.some(r=>r.id===k))?'部分要求待确认；完整设计保留在 '+suite.id:c.reason}))};
    await this.store.put('suites',execution.id,execution,true);m.executionSuiteId=execution.id;
   }
   const connected=m.device?(await this.executor.devices()).find(d=>d.id===m.device!.id&&d.status==='device'&&d.platform===m.device!.platform):undefined;
   if(!connected){m.status='waiting_device';m.summary=`已设计 ${suite.cases.length} 项测试，其中 ${ready.length} 项可进入执行准备。连接对应平台设备后继续探索、准备数据和验证。`;await this.save(m);return;}
   m.device=connected;
   const seedScenes=await Promise.all((m.seedScenarioIds??[]).map(k=>this.store.get<Scenario>('scenarios',k)));
   if(seedScenes.some(s=>s.projectId!==m.projectId))throw Error('保存数据的客户端身份不一致');
   const seedRules=seedScenes.flatMap(s=>s.rules);
   const unambiguousSeedRules=seedScenes.length===1?seedRules:[];
   if(m.autoData&&!m.discoveryRunIds.length&&!seedScenes.length){
    await this.stage(m,'exploring','探索实际功能，观察页面与接口，采集构造测试数据所需的真实响应');
    await phase('discover',m.request+'\n围绕可执行设计探索一条代表性路径，记录真实页面、请求和响应。用 vela_session_start 开始无验收结论的探索会话，最多 20 次操作。不要将当前实现当作预期。结束所有会话并提交 runIds。',{suiteId:m.executionSuiteId,captureNetwork:m.captureNetwork,configureDeviceProxy:m.captureNetwork});
   }
   const generated=ready.filter(c=>c.design?.dataStrategy==='generated');
   if(generated.length&&!m.scenarioIds.length){
    if(!m.captureNetwork||(!m.discoveryRunIds.length&&!seedScenes.length))m.gaps.push('边界数据尚未准备：需要本任务的实测响应基准');
    else{
     await this.stage(m,'data','从实测响应提取基准，按字段依赖生成独立数据；正常流程保留真实请求');
     try{
      const t=await phase('variants',seedScenes.length?m.request+'\n本任务已有 task.seedInputs。不要把不同变体的规则拼成一个场景；按每个用例选择适用输入，用 vela_read_seed 查看所需字段，再用 vela_scenario_from_seed 为它生成独立场景。互补接口可组合，无需重新抓取或等待线上广告。也可根据固定用例和来源字段依据，用 vela_create_scenario 为 generated 用例生成独立变体并绑定 caseIds；不得修改冻结预期。PB 保留原规则描述符和字段补丁语义；无法证明兼容时记录缺口。live 用例不绑定场景。':m.request+'\n仅为 design.dataStrategy=generated 的用例生成场景。读取探索流量，调用 vela_baseline_from_flow 固定实际响应，再用 vela_read_baseline 查看相关字段。播放页 View/AIRelateAsync 只在完整 gRPC 请求、成功响应、已绑定描述符及明确视频身份时支持 PB 字段补丁；场景保留上游原始 PB 的其他字段。广告位无需刷线上广告：框下无广告 View 用 vela_underplayer_fixture 注入具备字段来源的 PB 卡；天马已抓到的 feed 请求用 vela_feed_ad_fixture 在无广告卡位注入单卡并保留当前分页 idx；Story 已抓到的 pull=1、aid/cid 视频身份请求用 vela_story_ad_fixture 在无广告 item 注入，不伪造 idx。每个字段变体独立成场景，绑定冻结用例；暂停、结束半屏、搜索、热门、动态、评论主列表、空间、PGC、Story 优选/子卡、已触发的 UGC 弹幕和已捕获的直播 banner_v1 请先读取 contracts.placementRecipes，再按范围调用 vela_placement_fixture。开屏/TopView 使用 vela_splash_fixture 配对同一次探索的 list/show 数据，明确测试订单 ID 和秒级窗口；不要假装已处理素材下载或本地频控。其他场景不能用无依据的补丁冒充已支持。无法证明字段关系或缺少合格素材时记录具体缺口。live 用例不要绑定场景。',{suiteId:m.executionSuiteId,evidenceRunIds:m.discoveryRunIds,rules:unambiguousSeedRules});
      m.scenarioIds=t.scenarioIds??[];
     }catch(e:any){guard();m.gaps.push('数据准备受阻：'+e.message);}
    }
   }
   const scenes=await Promise.all(m.scenarioIds.map(k=>this.store.get<Scenario>('scenarios',k)));
   const executable=ready.filter(c=>c.design?.dataStrategy!=='generated'||scenes.some(s=>s.caseIds.includes(c.id)));
   for(const c of ready.filter(c=>!executable.includes(c)))m.gaps.push(c.title+'：未准备出符合契约的数据，本轮未执行');
   if(!executable.length){m.status='blocked';m.verdict='blocked';m.summary='测试设计已保存，所需数据尚未准备完成。';return;}
   if(executable.length!==ready.length){
    const partial={...suite,id:id('suite'),title:suite.title+' · 已具备执行条件',cases:executable,requirementCoverage:subsetRequirementCoverage(suite,executable.map(c=>c.id)),coverage:suite.coverage.map(c=>({...c,caseIds:c.caseIds.filter(k=>executable.some(r=>r.id===k)),reason:c.caseIds.some(k=>!executable.some(r=>r.id===k))?'原设计保留；部分数据准备受阻':c.reason}))};
    await this.store.put('suites',partial.id,partial,true);m.executionSuiteId=partial.id;await this.save(m);
   }
   await this.stage(m,'verifying','执行冻结要求；在界面、请求与事件之间交叉检查，异常保留原始证据');
   const done=await phase('run',m.request+'\n执行所有可执行用例和生成场景。有歧义时重新观察并基于当前证据恢复，不重复未知结果的账号操作。缺少基准图不妨碍检查明确的文案、遮挡、截断和功能要求；不猜测精确设计参数。',{suiteId:m.executionSuiteId,scenarioIds:m.scenarioIds,evidenceRunIds:m.discoveryRunIds,captureNetwork:m.captureNetwork,configureDeviceProxy:m.captureNetwork,coldStart:false});
   await this.stage(m,'report','汇总测试覆盖、问题、未决条件及可复现证据');
   m.verdict=done.verdict??'inconclusive';if(m.gaps.length&&m.verdict==='passed')m.verdict='inconclusive';m.status=m.gaps.length?'partial':'completed';m.summary=done.summary;
  }catch(e:any){m.status=state.cancelled?'cancelled':'blocked';m.summary=e.message??String(e);m.verdict='blocked';
   if(m.activeTaskId){const t=await this.store.get<any>('tasks',m.activeTaskId);const ids=t.ownedRunIds??[];if(t.kind==='discover')m.discoveryRunIds=[...new Set([...m.discoveryRunIds,...ids])];else m.runIds=[...new Set([...m.runIds,...ids])];}
   const runs=await Promise.all(m.runIds.map(k=>this.store.get<RunRecord>('runs',k)));if(aggregate(runs)==='failed')m.verdict='failed';
  }finally{if(m.status!=='waiting_device')m.endedAt=new Date().toISOString();delete m.activeTaskId;await this.save(m);}
 }
 async cancel(key:string){const state=this.active.get(key);if(!state)throw new Error('该任务没有正在运行的执行者');state.cancelled=true;if(state.taskId)try{await this.executor.cancel(state.taskId);}catch{}await state.done;return this.store.get<Mission>('missions',key);}
 async wait(key:string){await this.active.get(key)?.done;}
 async close(){await Promise.all([...this.active.keys()].map(k=>this.cancel(k)));}
}
