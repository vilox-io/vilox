import {readFile,open,unlink} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {bytesHash,digest,id,Store} from './store.js';
import {aggregate,type Device,type Project,type Scenario,type Suite} from './contracts.js';
import {verifyExecution} from './execution-package.js';
import type {Workflow,Workflows} from './workflows.js';

export type QueueJobStatus='queued'|'running'|'blocked'|'needs_review'|'completed'|'failed'|'cancelled';
export interface QueueInput {
 projectId:string;sourceId:string;suiteId:string;scenarioIds:string[];executionPackageId:string;
 request:string;captureNetwork:boolean;
}
export interface QueueAttempt {
 id:string;jobId:string;number:number;status:'running'|'completed'|'failed'|'cancelled'|'interrupted';
 startedAt:string;endedAt?:string;deviceId:string;workflowId?:string;completedCaseIds?:string[];verdict?:string;summary?:string;
}
export interface QueueJob {
 id:string;submissionId:string;laneId:string;laneKind:string;projectId:string;platform:string;caseIds:string[];caseTitle:string;
 createdAt:string;updatedAt:string;status:QueueJobStatus;waitReason?:string;device?:Device;devicePool:Device[];
 resourceKeys:string[];inputId:string;attemptIds:string[];workflowIds:string[];workflowId?:string;completedCaseIds:string[];
 verdict?:string;summary?:string;
}
export interface QueueInputRecord {
 id:string;input:QueueInput;hash:string;sourceHash:string;suiteHash:string;scenarioHashes:Record<string,string>;
 projectHash:string;createdAt:string;
}
export interface QueueDispatchResult {status:'completed'|'blocked'|'cancelled';verdict:string;summary?:string;workflowId?:string;completedCaseIds?:string[];}
export interface QueueDispatcher {
 run(job:QueueJob,input:QueueInput,device:Device,onWorkflow:(workflowId:string)=>Promise<void>):Promise<QueueDispatchResult>;
 cancel(workflowId:string):Promise<void>;
}
export interface QueueJobSpec {
 submissionId:string;laneId:string;laneKind:string;caseIds:string[];caseTitle:string;devicePool:Device[];
 resourceKeys:string[];input:QueueInput;blockedReason?:string;
}

const terminal=(status:QueueJobStatus)=>['blocked','needs_review','completed','failed','cancelled'].includes(status);
const excludes=(a:string[],b:string[])=>a.includes('*')||b.includes('*')||a.some(key=>b.includes(key));
const sameDevice=(a:Device,b:Device)=>a.id===b.id&&a.platform===b.platform;
const hasKnownFailure=(run:any)=>run?.verdict==='failed'||(run?.results??[]).some((result:any)=>result.verdict==='failed'||(result.checks??[]).some((check:any)=>check.verdict==='failed'));
async function knownRunFailure(store:Store,runIds:string[]){for(const runId of runIds)try{if(hasKnownFailure(await store.get<any>('runs',runId)))return true;}catch{}return false;}
const queueOwners=new Map<string,ExecutionQueue>();

/** Ignore presentation-only settings which do not alter a frozen execution. */
function executionProjectHash(project:Project){
 return digest({
  id:project.id,appId:project.appId,platform:project.platform,
  allowedAppIds:[...new Set(project.allowedAppIds??[])].sort(),schemaPath:project.schemaPath,
  schemaSnapshot:project.schemaSnapshot,repositoryPath:project.repositoryPath,contextProvider:project.contextProvider,
  fixtureRoots:project.fixtureRoots,model:project.model,context:project.context,
  maxActions:project.maxActions,timeoutSeconds:project.timeoutSeconds,
 });
}

/** Durable FIFO-at-safe-boundaries scheduler. A case is the retry/recovery unit. */
export class ExecutionQueue {
 private active=new Map<string,{device:Device;controller:AbortController;done:Promise<void>;workflowId?:string;dispatchStarted:boolean}>();
 private pumping?:Promise<void>;private timer?:ReturnType<typeof setTimeout>;private ownerFile='';private ownerToken=id('queue_owner');
 private ready=false;private closing=false;private writes=new Map<string,Promise<void>>();private dirty=false;
 private mutation=Promise.resolve();private cancelRequested=new Set<string>();private changedWaiters=new Set<()=>void>();
 private lastPumpError?:string;private activeJobResources=new Map<string,string[]>();private changeVersion=0;
 constructor(private store:Store,private discover:()=>Promise<Device[]>,private dispatcher:QueueDispatcher,private changed?:(job:QueueJob)=>Promise<void>|void){}
 setChanged(handler:(job:QueueJob)=>Promise<void>|void){this.changed=handler;}
 get error(){return this.lastPumpError;}

 private notify(){this.changeVersion++;for(const resolve of this.changedWaiters)resolve();this.changedWaiters.clear();}
 private async waitForChange(version:number){if(version!==this.changeVersion)return;await new Promise<void>(resolve=>{this.changedWaiters.add(resolve);if(version!==this.changeVersion){this.changedWaiters.delete(resolve);resolve();}});}
 private async exclusive<T>(fn:()=>Promise<T>|T):Promise<T>{
  const previous=this.mutation;let release!:()=>void;this.mutation=new Promise<void>(resolve=>{release=resolve;});
  await previous;try{return await fn();}finally{release();}
 }
 private async own(){
  if(this.ready)return;
  const key=path.resolve(this.store.root);const existing=queueOwners.get(key);
  if(existing&&existing!==this)throw new Error('该工作空间已有任务调度器');
  this.ownerFile=this.store.file('queue','scheduler.lock');
  await (await import('node:fs/promises')).mkdir(path.dirname(this.ownerFile),{recursive:true,mode:0o700});
  try{const handle=await open(this.ownerFile,'wx',0o600);try{await handle.writeFile(JSON.stringify({pid:process.pid,token:this.ownerToken}));}finally{await handle.close();}}
  catch(e:any){
   if(e.code!=='EEXIST')throw e;
   let owner:any;try{owner=JSON.parse(await readFile(this.ownerFile,'utf8'));}catch{throw new Error('任务队列调度锁无效；请检查工作空间后重试');}
   if(!Number.isSafeInteger(owner.pid)||owner.pid<=0||typeof owner.token!=='string')throw new Error('任务队列调度锁无效；请检查工作空间后重试');
   let alive=true;try{process.kill(owner.pid,0);}catch(err:any){alive=err.code!=='ESRCH';}
   if(alive)throw new Error('该工作空间由另一个进程负责调度');
   await unlink(this.ownerFile);
   const handle=await open(this.ownerFile,'wx',0o600);try{await handle.writeFile(JSON.stringify({pid:process.pid,token:this.ownerToken}));}finally{await handle.close();}
  }
  queueOwners.set(key,this);this.ready=true;
 }
 async initialize(schedule=true){await this.own();await this.recoverInterrupted();if(schedule)this.schedule();}
 private async persist(job:QueueJob){
  const snapshot=structuredClone(job),previous=this.writes.get(job.id)??Promise.resolve();
  const next=previous.then(()=>this.store.put('queue-jobs',job.id,snapshot));this.writes.set(job.id,next);
  try{await next;this.notify();await this.changed?.(structuredClone(job));}finally{if(this.writes.get(job.id)===next)this.writes.delete(job.id);}
 }
 private async writeAttempt(attempt:QueueAttempt){await this.store.put('queue-attempts',attempt.id,attempt);this.notify();}
 async list(){return (await this.store.list<QueueJob>('queue-jobs')).sort((a,b)=>a.createdAt.localeCompare(b.createdAt)||a.id.localeCompare(b.id));}
 async attempts(jobId?:string){const all=await this.store.list<QueueAttempt>('queue-attempts');return all.filter(a=>!jobId||a.jobId===jobId).sort((a,b)=>a.startedAt.localeCompare(b.startedAt));}
 isDeviceReserved(deviceId:string,queueJobId?:string){return [...this.active.entries()].some(([jobId,value])=>value.device.id===deviceId&&jobId!==queueJobId);}
 async enqueue(specs:QueueJobSpec[]){
  await this.own();if(this.closing)throw new Error('任务队列正在关闭');
  const jobs:QueueJob[]=[];
  for(const spec of specs){
   if(spec.caseIds.length!==1)throw new Error('每个持久队列任务必须只包含一个原子用例');
   const suite=await this.store.get<Suite>('suites',spec.input.suiteId),source=await this.store.get<any>('sources',spec.input.sourceId),project=await this.store.get<Project>('projects',spec.input.projectId);
   const scenarios=await Promise.all(spec.input.scenarioIds.map(key=>this.store.get<Scenario>('scenarios',key)));
   const frozen:QueueInputRecord={id:id('queue_input'),input:structuredClone(spec.input),hash:digest(spec.input),sourceHash:digest(source),suiteHash:digest(suite),scenarioHashes:Object.fromEntries(scenarios.map(s=>[s.id,digest(s)])),projectHash:executionProjectHash(project),createdAt:new Date().toISOString()};
   await this.store.put('queue-inputs',frozen.id,frozen,true);
   const job:QueueJob={id:id('queue_job'),submissionId:spec.submissionId,laneId:spec.laneId,laneKind:spec.laneKind,projectId:spec.input.projectId,platform:project.platform,caseIds:[...spec.caseIds],caseTitle:spec.caseTitle,createdAt:new Date().toISOString(),updatedAt:new Date().toISOString(),status:spec.blockedReason?'blocked':'queued',...(spec.blockedReason?{waitReason:spec.blockedReason,summary:spec.blockedReason}:{}),...(!spec.blockedReason?{waitReason:spec.devicePool.length?'等待已选设备与共享资源释放':'请明确分配设备后继续'}:{}),devicePool:structuredClone(spec.devicePool),resourceKeys:[...new Set(spec.resourceKeys)].sort(),inputId:frozen.id,attemptIds:[],workflowIds:[],completedCaseIds:[]};
   await this.persist(job);jobs.push(job);
  }
  this.schedule();return jobs;
 }
 private async recoverInterrupted(){
  const workflows=await this.store.list<any>('workflows'),tasks=await this.store.list<any>('tasks'),leases=await this.store.list<any>('proxy-leases');
  for(const job of await this.list())if(job.status==='running'){
   const relatedWorkflows=workflows.filter(workflow=>workflow.queueJobId===job.id||(job.workflowIds??[]).includes(workflow.id));
   const workflowTaskIds=new Set(relatedWorkflows.flatMap(workflow=>workflow.taskIds??[]));
   const relatedTasks=tasks.filter(task=>task.queueJobId===job.id||workflowTaskIds.has(task.id));
   for(const workflow of relatedWorkflows)if(workflow.activeTaskId)workflowTaskIds.add(workflow.activeTaskId);
   for(const task of tasks)if(workflowTaskIds.has(task.id)&&!relatedTasks.some(item=>item.id===task.id))relatedTasks.push(task);
   const runIds=new Set<string>([
    ...relatedWorkflows.flatMap(workflow=>workflow.runIds??[]),
    ...relatedTasks.flatMap(task=>[...(task.ownedRunIds??[]),...(task.runIds??[])]),
   ]);
   let knownFailure=false;
   const runs:any[]=[];
   for(const runId of runIds)try{const run=await this.store.get<any>('runs',runId);runs.push(run);if(hasKnownFailure(run))knownFailure=true;}catch{}
   const now=new Date().toISOString(),interrupted='所属队列/工作流已中断；设备动作结果未知，不会自动重放';
   for(const run of runs)if(run.status==='running'){
    run.status='blocked';run.verdict=hasKnownFailure(run)?'failed':'blocked';run.error??=interrupted;run.endedAt??=now;await this.store.put('runs',run.id,run);
   }
   for(const task of relatedTasks)if(['pending','running'].includes(task.status)){
    task.status='blocked';task.verdict=knownFailure?'failed':task.verdict;task.summary??=interrupted;task.endedAt??=now;await this.store.put('tasks',task.id,task);
   }
   for(const workflow of relatedWorkflows)if(workflow.status==='running'){
    workflow.status='blocked';workflow.verdict=knownFailure||workflow.verdict==='failed'?'failed':'blocked';workflow.endedAt??=now;workflow.summary??=interrupted;await this.store.put('workflows',workflow.id,workflow);
   }
   const attemptId=job.attemptIds.at(-1);if(attemptId){let attempt:QueueAttempt|undefined;try{attempt=await this.store.get<QueueAttempt>('queue-attempts',attemptId);}catch{}if(attempt?.status==='running'){attempt.status='interrupted';attempt.endedAt=now;attempt.summary??=interrupted;if(knownFailure)attempt.verdict='failed';await this.writeAttempt(attempt);}}
   const proxyLeases=leases.filter(lease=>runIds.has(lease.runId)&&lease.state!=='restored');
   job.status='needs_review';job.updatedAt=now;job.waitReason=knownFailure?'执行中断且已有失败证据：保留失败结论；核对设备副作用后明确选择跳过或安全重试':'执行中断：先检查设备与该用例的副作用，再明确选择跳过或安全重试';
   if(proxyLeases.length)job.waitReason+='。网络环境需人工恢复：查看 proxy-leases/'+proxyLeases.map(lease=>lease.id).join(', ')+'，核对并恢复记录中的 previous 代理设置，只移除记录的 remote -> target 反向隧道；可通过 proxy.recover 恢复带有本机已退出进程标识的新租约；缺少所有权信息的旧租约仍需人工核对。软件不会自动重放测试。';
   job.summary=job.waitReason;if(knownFailure)job.verdict='failed';delete job.workflowId;await this.persist(job);
  }
 }
 private async snapshot(job:QueueJob){
  const frozen=await this.store.get<QueueInputRecord>('queue-inputs',job.inputId);
  if(digest(frozen.input)!==frozen.hash)throw Error('队列冻结输入校验失败');
  const [project,source,suite]=await Promise.all([this.store.get<Project>('projects',frozen.input.projectId),this.store.get<any>('sources',frozen.input.sourceId),this.store.get<Suite>('suites',frozen.input.suiteId)]);
  if(executionProjectHash(project)!==frozen.projectHash)throw Error('App 的执行配置已变化；冻结任务未派发，请重新准备（设备默认选择和显示名称变更不影响任务）');
  if(digest(source)!==frozen.sourceHash)throw Error('需求来源已变化；冻结任务未派发，请重新准备');
  if(digest(suite)!==frozen.suiteHash)throw Error('冻结测试用例已变化；冻结任务未派发，请重新准备');
  const scenarios=await Promise.all(frozen.input.scenarioIds.map(key=>this.store.get<Scenario>('scenarios',key)));
  for(const scene of scenarios)if(digest(scene)!==frozen.scenarioHashes[scene.id])throw Error('冻结 Mock 场景已变化；冻结任务未派发，请重新准备');
  const pkg=await verifyExecution(this.store,frozen.input.executionPackageId,project);
  if(pkg.sourceId!==frozen.input.sourceId||pkg.suite.id!==suite.id||digest(pkg.scenarios.map(s=>s.id).sort())!==digest([...frozen.input.scenarioIds].sort()))throw Error('队列输入与冻结执行包不一致');
  return frozen;
 }
 private async reviewQuarantine(job:QueueJob,device:Device){
  const reviews=(await this.list()).filter(item=>item.status==='needs_review'&&item.id!==job.id);
  for(const review of reviews){
   const attempts=await this.attempts(review.id),latest=attempts.at(-1),deviceId=review.device?.id??latest?.deviceId;
   const keysKnown=Array.isArray(review.resourceKeys)&&review.resourceKeys.every(key=>typeof key==='string'&&key.trim().length>0);
   const heldKeys=keysKnown?review.resourceKeys:['*'],candidateKeys=Array.isArray(job.resourceKeys)&&job.resourceKeys.every(key=>typeof key==='string'&&key.trim().length>0)?job.resourceKeys:['*'];
   if(excludes(candidateKeys,heldKeys))return `等待中断任务 ${review.id} 的共享资源完成明确复核`;
   if(!deviceId||deviceId===device.id)return `等待中断任务 ${review.id} 的设备副作用完成明确复核`;
  }
  return undefined;
 }
 private async externalDeviceBusy(device:Device){
  const [missions,workflows,runs,tasks,proxyLeases]=await Promise.all([this.store.list<any>('missions'),this.store.list<any>('workflows'),this.store.list<any>('runs'),this.store.list<any>('tasks'),this.store.list<any>('proxy-leases')]);
  const ownedRunIds=new Set(tasks.filter(t=>t.queueJobId&&this.active.has(t.queueJobId)).flatMap(t=>t.ownedRunIds??[]));
  if(missions.some(m=>m.status==='running'))return '存在设备或账号资源范围未知的活动智能任务；请先结束外部任务';
  if(workflows.some(w=>w.status==='running'&&!(w.queueJobId&&this.active.has(w.queueJobId))))return '存在设备或账号资源范围未知的外部验证任务；请先结束外部任务';
  if(runs.some(r=>r.status==='running'&&!ownedRunIds.has(r.id)))return '存在设备或账号资源范围未知的活动会话；请先结束外部会话';
  if(proxyLeases.some(lease=>lease.state!=='restored'&&(!lease.deviceId||lease.deviceId===device.id)))return '设备代理恢复待人工处理：核对并恢复 MTest 代理租约记录中的原设置与专属反向隧道，再对中断队列项明确复核';
  const local=this.store.file('locks',bytesHash(Buffer.from(device.id))+'.json');
  try{const lease=JSON.parse(await readFile(local,'utf8'));let alive=true;try{process.kill(lease.pid,0);}catch(e:any){alive=e.code!=='ESRCH';}if(alive)return '设备租约由其他执行持有';}catch(e:any){if(e.code!=='ENOENT'&&e.code!=='EISDIR')return '设备租约状态不可确认';}
  const global=path.join(process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),bytesHash(Buffer.from(device.id))+'.json');
  try{const lease=JSON.parse(await readFile(global,'utf8'));let alive=true;try{process.kill(lease.pid,0);}catch(e:any){alive=e.code!=='ESRCH';}if(alive)return '设备被其他 MTest 工作空间占用';}catch(e:any){if(e.code!=='ENOENT'&&e.code!=='EISDIR')return '全局设备租约状态不可确认';}
  return undefined;
 }
 private async pumpOnce(){
  await this.own();if(this.closing)return;
  const jobs=(await this.list()).filter(j=>j.status==='queued');if(!jobs.length)return;
  let connected:Device[];
  try{connected=await this.discover();}catch(e){throw new Error(`设备状态无法确认：${e instanceof Error?e.message:String(e)}`);}
  for(const listed of jobs){
   if(this.closing)break;
   await this.exclusive(async()=>{
    if(this.closing)return;
    let job:QueueJob;try{job=await this.store.get<QueueJob>('queue-jobs',listed.id);}catch{return;}
    if(job.status!=='queued')return;
    if(this.cancelRequested.has(job.id)){job.status='cancelled';job.waitReason='已取消，未派发设备动作';job.updatedAt=new Date().toISOString();await this.persist(job);return;}
    let input:QueueInputRecord;
    try{input=await this.snapshot(job);}catch(e:any){job.status='blocked';job.waitReason=e?.message??String(e);job.summary=job.waitReason;job.updatedAt=new Date().toISOString();await this.persist(job);return;}
    // Cancellation intent is synchronous; a cancellation during snapshot/admission wins before dispatch.
    if(this.closing||this.cancelRequested.has(job.id)){
     job.status='cancelled';job.waitReason='已取消，未派发设备动作';job.updatedAt=new Date().toISOString();await this.persist(job);return;
    }
    let reason='等待已选设备';let selected:Device|undefined;
    for(const candidate of job.devicePool){
     const actual=connected.find(d=>sameDevice(d,candidate)&&d.status==='device');if(!actual)continue;
     if([...this.active.values()].some(a=>a.device.id===actual.id)){reason='等待所选设备上的任务安全结束';continue;}
     if([...this.active.keys()].some(otherId=>excludes(job.resourceKeys,(this.activeJobResources.get(otherId)??[])))){reason='等待共享测试资源释放';continue;}
     const quarantined=await this.reviewQuarantine(job,actual);if(quarantined){reason=quarantined;continue;}
     const busy=await this.externalDeviceBusy(actual);if(busy){reason=busy;continue;}
     selected=actual;break;
    }
    if(this.closing||this.cancelRequested.has(job.id)){
     job.status='cancelled';job.waitReason='已取消，未派发设备动作';job.updatedAt=new Date().toISOString();await this.persist(job);return;
    }
    if(!selected){const nextReason=job.devicePool.length?reason:'请明确分配设备；账号授权不会自动迁移';if(job.waitReason!==nextReason){job.waitReason=nextReason;job.updatedAt=new Date().toISOString();await this.persist(job);}return;}
    const controller=new AbortController(),attempt:QueueAttempt={id:id('queue_attempt'),jobId:job.id,number:job.attemptIds.length+1,status:'running',startedAt:new Date().toISOString(),deviceId:selected.id};
    const active={device:selected,controller,done:Promise.resolve(),workflowId:undefined as string|undefined,dispatchStarted:false};
    this.activeJobResources.set(job.id,job.resourceKeys);this.active.set(job.id,active);
    await this.writeAttempt(attempt);job.attemptIds.push(attempt.id);job.status='running';job.device=selected;job.waitReason=undefined;job.updatedAt=new Date().toISOString();await this.persist(job);
    if(this.closing||controller.signal.aborted||this.cancelRequested.has(job.id)){
     attempt.status='cancelled';attempt.endedAt=new Date().toISOString();attempt.summary='派发前队列已取消';await this.writeAttempt(attempt);
     job.status='cancelled';job.waitReason=attempt.summary;job.updatedAt=new Date().toISOString();await this.persist(job);this.active.delete(job.id);this.activeJobResources.delete(job.id);return;
    }
    active.dispatchStarted=true;
    active.done=this.execute(job,input,attempt,active).finally(()=>{this.active.delete(job.id);this.activeJobResources.delete(job.id);this.notify();this.schedule();});
   });
  }
  if((await this.list()).some(j=>j.status==='queued'))this.scheduleLater();
 }
 wake(){this.schedule();}
 private schedule(){
  if(this.closing)return;this.dirty=true;if(this.pumping)return;
  this.pumping=(async()=>{
   while(this.dirty&&!this.closing){
    this.dirty=false;
    try{await this.pumpOnce();this.lastPumpError=undefined;}
    catch(e){this.lastPumpError=e instanceof Error?e.message:String(e);this.notify();this.scheduleLater();break;}
   }
  })().finally(()=>{this.pumping=undefined;if(this.dirty&&!this.closing)this.schedule();});
 }
 private scheduleLater(){if(this.timer||this.closing)return;this.timer=setTimeout(()=>{this.timer=undefined;this.schedule();},700);this.timer.unref?.();}
 private async execute(job:QueueJob,input:QueueInputRecord,attempt:QueueAttempt,active:{device:Device;controller:AbortController;done:Promise<void>;workflowId?:string;dispatchStarted:boolean}){
  try{
   if(active.controller.signal.aborted)throw Error('任务已取消');
   const result=await this.dispatcher.run(job,input.input,active.device,async workflowId=>{
    active.workflowId=workflowId;job.workflowId=workflowId;job.workflowIds=[...new Set([...job.workflowIds,workflowId])];job.updatedAt=new Date().toISOString();attempt.workflowId=workflowId;
    await this.writeAttempt(attempt);await this.persist(job);
    if(active.controller.signal.aborted||this.closing)await this.dispatcher.cancel(workflowId);
   });
   const cancelled=result.status==='cancelled'||active.controller.signal.aborted||this.closing;
   const completedCaseIds=[...new Set((result.completedCaseIds??[]).filter(caseId=>job.caseIds.includes(caseId)))];
   const incomplete=result.status==='completed'&&completedCaseIds.length!==job.caseIds.length;
   const finalStatus=cancelled?'cancelled':result.status==='blocked'||incomplete?'blocked':'completed';
   const verdict=incomplete&&result.verdict!=='failed'?'blocked':result.verdict;
   const summary=incomplete?'派发器报告完成，但冻结用例证据不完整；未声明该用例完成':result.summary;
   attempt.status=cancelled?'cancelled':finalStatus==='blocked'?'failed':'completed';attempt.verdict=verdict;attempt.summary=summary;attempt.completedCaseIds=completedCaseIds;attempt.endedAt=new Date().toISOString();await this.writeAttempt(attempt);
   job.status=finalStatus;job.verdict=verdict;job.summary=cancelled?(summary??'执行中已请求取消；已等待派发清理完成'):summary;job.completedCaseIds=completedCaseIds;job.waitReason=cancelled||finalStatus==='blocked'?job.summary:undefined;job.updatedAt=new Date().toISOString();delete job.workflowId;await this.persist(job);
  }catch(e:any){
   const cancelled=active.controller.signal.aborted;attempt.status=cancelled?'cancelled':'failed';attempt.summary=e?.message??String(e);attempt.endedAt=new Date().toISOString();await this.writeAttempt(attempt);
   job.status=cancelled?'cancelled':'blocked';job.summary=attempt.summary;job.waitReason=attempt.summary;job.updatedAt=new Date().toISOString();delete job.workflowId;await this.persist(job);
  }
 }
 isTerminalSubmission(submissionId:string){return this.list().then(jobs=>jobs.filter(j=>j.submissionId===submissionId).every(j=>terminal(j.status)));}
 async waitSubmission(submissionId:string){
  while(true){const version=this.changeVersion,jobs=(await this.list()).filter(j=>j.submissionId===submissionId);if(jobs.every(j=>terminal(j.status)))return;await this.waitForChange(version);}
 }
 async cancelJob(jobId:string){
  this.cancelRequested.add(jobId);
  let job:QueueJob|undefined,active:typeof this.active extends Map<any,infer V>?V:never;
  await this.exclusive(async()=>{
   try{job=await this.store.get<QueueJob>('queue-jobs',jobId);}catch(e){throw e;}
   if(terminal(job.status)){this.cancelRequested.delete(jobId);return;}
   active=this.active.get(jobId) as typeof active;
   if(!active){job.status='cancelled';job.waitReason='已取消，未派发设备动作';job.updatedAt=new Date().toISOString();await this.persist(job);this.cancelRequested.delete(jobId);return;}
   active.controller.abort();
  });
  if(!job)return job!;
  active=this.active.get(jobId) as typeof active;
  if(active?.workflowId)try{await this.dispatcher.cancel(active.workflowId);}catch{}
  if(active?.done)await active.done;
  const current=await this.store.get<QueueJob>('queue-jobs',jobId);this.cancelRequested.delete(jobId);this.schedule();return current;
 }
 async cancelSubmission(submissionId:string){const jobs=(await this.list()).filter(j=>j.submissionId===submissionId);await Promise.all(jobs.map(j=>this.cancelJob(j.id)));return (await this.list()).filter(j=>j.submissionId===submissionId);}
 async continue(jobId:string,input:{device?:Device;action?:'retry'|'skip';confirmedNoUnknownEffect?:boolean}={}){
  return this.exclusive(async()=>{
   const job=await this.store.get<QueueJob>('queue-jobs',jobId);
   if(job.status==='queued'&&input.device){const frozen=await this.store.get<QueueInputRecord>('queue-inputs',job.inputId);const project=await this.store.get<Project>('projects',frozen.input.projectId);if(input.device.platform!==project.platform)throw Error('分配设备必须与冻结项目平台一致');job.devicePool=[input.device];job.waitReason='等待明确分配的设备';job.updatedAt=new Date().toISOString();await this.persist(job);this.schedule();return job;}
   if(job.status!=='needs_review')throw Error('仅可分配等待任务的设备，或处理需要人工复核的中断任务');
   if(input.action!=='retry'&&input.action!=='skip')throw Error('必须明确选择跳过中断用例或在确认安全后重试');
   if(input.action==='retry'&&input.confirmedNoUnknownEffect!==true)throw Error('重试中断用例前必须明确确认其未知副作用已核对且可安全重复');
   if(input.device){const frozen=await this.store.get<QueueInputRecord>('queue-inputs',job.inputId);const project=await this.store.get<Project>('projects',frozen.input.projectId);if(input.device.platform!==project.platform)throw Error('重试设备必须与冻结项目平台一致');}
   const workflows=(await this.store.list<any>('workflows')).filter(workflow=>workflow.queueJobId===job.id||(job.workflowIds??[]).includes(workflow.id));
   const taskIds=new Set(workflows.flatMap(workflow=>[...(workflow.taskIds??[]),...(workflow.activeTaskId?[workflow.activeTaskId]:[])]));
   const tasks=(await this.store.list<any>('tasks')).filter(task=>task.queueJobId===job.id||taskIds.has(task.id));
   const runIds=new Set<string>([...workflows.flatMap(workflow=>workflow.runIds??[]),...tasks.flatMap(task=>[...(task.ownedRunIds??[]),...(task.runIds??[])])]);
   const proxyLeases=(await this.store.list<any>('proxy-leases')).filter(lease=>runIds.has(lease.runId)&&lease.state!=='restored');
   if(proxyLeases.length)throw Error(`中断任务的代理尚未验证恢复；请先恢复代理并核对租约：${proxyLeases.map(lease=>`proxy-leases/${lease.id}`).join(', ')}`);
   if(input.action==='skip'){job.status='blocked';job.waitReason='已明确复核并跳过；该用例仍未执行';job.summary=job.waitReason;job.updatedAt=new Date().toISOString();await this.persist(job);this.schedule();return job;}
   if(input.device)job.devicePool=[input.device];
   this.cancelRequested.delete(jobId);job.status='queued';job.waitReason='已明确复核后重试；保留之前的中断尝试';job.summary=undefined;job.updatedAt=new Date().toISOString();await this.persist(job);this.schedule();return job;
  });
 }
 async close(){
  this.closing=true;if(this.timer){clearTimeout(this.timer);this.timer=undefined;}
  await Promise.allSettled([...this.active.keys()].map(key=>this.cancelJob(key)));
  await this.pumping?.catch(()=>{});await Promise.allSettled([...this.active.values()].map(value=>value.done));
  if(this.ready){try{const owner=JSON.parse(await readFile(this.ownerFile,'utf8'));if(owner.token===this.ownerToken)await unlink(this.ownerFile);}catch{}queueOwners.delete(path.resolve(this.store.root));this.ready=false;}
 }
}

export function workflowQueueDispatcher(store:Store,workflows:Workflows):QueueDispatcher{
 return{
  async run(job,input,device,onWorkflow){
   const project=await store.get<Project>('projects',input.projectId),pkg=await verifyExecution(store,input.executionPackageId,project);
   const expectedCaseIds=pkg.suite.cases.map(testCase=>testCase.id);
   if(digest(expectedCaseIds)!==digest(job.caseIds)||pkg.suite.id!==input.suiteId||digest(pkg.scenarios.map(scene=>scene.id).sort())!==digest([...input.scenarioIds].sort()))throw Error('队列派发范围与冻结执行包不一致');
   const workflow=await workflows.start({project,sourceId:input.sourceId,suiteId:input.suiteId,scenarioIds:input.scenarioIds,executionPackageId:input.executionPackageId,queueJobId:job.id,request:input.request,device,rules:[],generateVariants:false,captureNetwork:input.captureNetwork,coldStart:false});
   await onWorkflow(workflow.id);await workflows.wait(workflow.id);
   const result=await store.get<Workflow>('workflows',workflow.id);
   const workflowMatches=result.id===workflow.id&&result.queueJobId===job.id&&result.projectId===project.id&&result.sourceId===input.sourceId&&result.device?.id===device.id&&result.device?.platform===device.platform&&result.executionPackageId===input.executionPackageId&&digest(result.suiteIds??[])===digest([pkg.suite.id])&&digest([...(result.scenarioIds??[])].sort())===digest([...input.scenarioIds].sort());
   if(!workflowMatches)return{status:result.status==='cancelled'?'cancelled':'blocked',verdict:result.verdict==='failed'?'failed':'blocked',summary:'工作流身份或冻结范围与队列任务不一致；未计入外部运行证据',workflowId:workflow.id,completedCaseIds:[]};
   const workflowFailure=result.verdict==='failed'||await knownRunFailure(store,result.runIds??[]);
   const workflowVerdict=workflowFailure?'failed':result.verdict;
   if(result.status!=='completed')return{status:result.status==='cancelled'?'cancelled':'blocked',verdict:workflowVerdict,summary:result.summary,workflowId:workflow.id};
   const taskIds=result.taskIds??[],tasks=await Promise.all(taskIds.map(key=>store.get<any>('tasks',key)));
   const runTasks=tasks.filter(task=>task.kind==='run');
   if(tasks.length!==1||runTasks.length!==1)return{status:'blocked',verdict:workflowVerdict==='failed'?'failed':'blocked',summary:'工作流缺少唯一的队列运行任务记录；未声明该用例完成',workflowId:workflow.id,completedCaseIds:[]};
   const task=runTasks[0]!,taskMatches=task.status==='completed'&&task.queueJobId===job.id&&task.projectId===project.id&&task.sourceId===input.sourceId&&task.suiteId===pkg.suite.id&&task.executionPackageId===input.executionPackageId&&task.device?.id===device.id&&task.device?.platform===device.platform&&digest([...(task.scenarioIds??[])].sort())===digest([...input.scenarioIds].sort());
   if(!taskMatches)return{status:'blocked',verdict:workflowVerdict==='failed'?'failed':'blocked',summary:'队列运行任务身份或冻结输入不一致；未声明该用例完成',workflowId:workflow.id,completedCaseIds:[]};
   const caseId=job.caseIds[0]!,testCase=pkg.suite.cases.find(item=>item.id===caseId),expectedScenes=pkg.scenarios.filter(scene=>scene.caseIds.includes(caseId));
   if(!testCase)return{status:'blocked',verdict:workflowVerdict==='failed'?'failed':'blocked',summary:'冻结执行包缺少队列用例；未声明该用例完成',workflowId:workflow.id,completedCaseIds:[]};
   const expectedCheckIds=(testCase.checks??[]).map(check=>check.id),seen=new Set<string>(),ownedRuns:any[]=[];
   for(const runId of task.ownedRunIds??[])try{ownedRuns.push(await store.get<any>('runs',runId));}catch{}
   const knownFailure=workflowFailure||ownedRuns.some(hasKnownFailure),verdict=knownFailure?'failed':result.verdict;
   for(const run of ownedRuns){
    if(run.id===undefined||run.projectId!==project.id||run.suiteId!==pkg.suite.id||run.device?.id!==device.id||run.device?.platform!==device.platform||run.status!=='completed'||run.caseId!==undefined&&run.caseId!==caseId)continue;
    let contract:any;try{contract=await store.get<any>(`runs/${run.id}`,'contract');}catch{continue;}
    const contractMatches=contract.project?.id===project.id&&contract.case?.id===caseId&&digest(contract.case.checks??[])===digest(testCase.checks??[]);
    if(!contractMatches)continue;
    for(const item of run.results??[]){
     if(item.caseId!==caseId||item.status!=='completed')continue;
     const actualCheckIds=(item.checks??[]).map((check:any)=>check.checkId);
     if(actualCheckIds.length!==expectedCheckIds.length||expectedCheckIds.some(checkId=>!actualCheckIds.includes(checkId))||actualCheckIds.some((checkId:string)=>!expectedCheckIds.includes(checkId)))continue;
     let variantMatches=false;
     if(item.scenarioId!==null){
      const expectedScene=expectedScenes.find(scene=>scene.id===item.scenarioId);
      if(expectedScene)variantMatches=contract.scenario?.id===item.scenarioId&&contract.scenario.projectId===project.id&&digest(contract.scenario)===digest(expectedScene);
      else if(!expectedScenes.length&&pkg.captureNetwork&&testCase.design?.dataStrategy!=='generated')variantMatches=contract.scenario?.id===item.scenarioId&&item.scenarioId===contract.scenario.id&&contract.scenario.projectId===project.id&&Array.isArray(contract.scenario.rules)&&contract.scenario.rules.length===0;
     }else variantMatches=expectedScenes.length===0&&testCase.design?.dataStrategy!=='generated'&&!contract.scenario;
     if(variantMatches)seen.add(expectedScenes.length?item.scenarioId:'__live__');
    }
   }
   const expectedVariants=expectedScenes.length?expectedScenes.map(scene=>scene.id):['__live__'];
   const complete=expectedVariants.every(sceneId=>seen.has(sceneId))?[caseId]:[];
   if(!complete.length)return{status:'blocked',verdict:verdict==='failed'?'failed':'blocked',summary:'工作流已结束，但冻结用例、检查或其绑定场景变体缺少匹配的归属证据；未声明该用例完成',workflowId:workflow.id,completedCaseIds:[]};
   return{status:'completed',verdict,summary:result.summary,workflowId:workflow.id,completedCaseIds:complete};
  },
  async cancel(workflowId){await workflows.cancel(workflowId);},
 };
}
