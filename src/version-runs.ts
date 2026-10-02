import {ExecutionModeSchema,executionMode,type ExecutionMode} from './external-host.js';
import {resolveBuildSelection,freezeBuildSelection,validateOwnerBuild,readBuildSelection,sameBuildSelection,assertRunBuild,type BuildSelection} from './app-build-binding.js';
import {RegressionDevicesSchema} from './regression-devices.js';
import {z} from 'zod';
import {CodexVisualReviewer} from './visual-review.js';
import {installAppBuild} from './app-builds.js';
import {readFile} from 'node:fs/promises';
import {Store,id,digest,bytesHash} from './store.js';
import {type Device,type Project,type RunRecord,type CheckResult} from './contracts.js';
import {readExecution} from './execution-package.js';
import type {Mission} from './mission-contract.js';
import type {Missions} from './missions.js';
import type {HostSessions} from './sessions.js';
import {recordReplay,runReplay,replayOutcome,canReplanUnstartedReplay} from './verified-replay.js';

export interface VersionRun extends BuildSelection {
 id:string;workId:string;projectId:string;executionMode?:ExecutionMode;referenceMissionId:string;devices:Device[];candidateBuildId?:string;gaps:string[];
 createdAt:string;endedAt?:string;status:'running'|'completed'|'blocked'|'cancelled';
 stage:string;verdict:string;summary?:string;missionIds:string[];rows:any[];
}
async function snapshots(store:Store,missionId:string,expected?:BuildSelection){
 const m=await store.get<Mission>('missions',missionId);if(!m.executionPackageId)throw Error('参考任务还没有固定用例和数据');
 const selected=await validateOwnerBuild(store,m);if(expected)sameBuildSelection(selected,expected);
 const pkg=await readExecution(store,m.executionPackageId),rows=[],allRuns=await Promise.all(m.runIds.map(k=>store.get<RunRecord>('runs',k)));
 for(const run of allRuns){
  if(run.projectId!==m.projectId)throw Error('Mission run App build project mismatch');
  await assertRunBuild(store,selected,run,await store.get(`runs/${run.id}`,'contract'),!run.results.length);
 }
 for(const caseDef of pkg.suite.cases){
  const variants=pkg.scenarios.filter(s=>s.caseIds.includes(caseDef.id));
  for(const scenario of variants.length?variants:[undefined]){
   const runs=allRuns.filter(r=>r.caseId===caseDef.id||r.results.some(x=>x.caseId===caseDef.id));
   const attempts=[];
   for(const run of runs){
    const contract=await store.get<any>(`runs/${run.id}`,'contract');
    if(digest(contract)!==run.contractHash||digest(contract.case)!==digest(caseDef))throw Error('运行的检查或合同已改变');
    if(scenario?contract.scenario?.id!==scenario.id:contract.scenario?.rules?.length)continue;
    const events=await store.events(run.id),observations=events.filter(e=>e.type==='observation').map(e=>({eventId:e.id,...e.data as any}));
    const checks=[];
    for(const definition of caseDef.checks){
     const recorded=run.results.flatMap(r=>r.checks).filter(c=>c.checkId===definition.id);
     const result=recorded.find(c=>c.verdict==='failed')??recorded.at(-1);
     const frames=[];
     // Only images cited by this checkpoint are comparable; never substitute the last screen.
     for(const obs of observations.filter(o=>result?.evidenceIds.some(ref=>ref===o.id||ref===o.eventId))){
      if(!obs.screenshot)continue;
      if(!new RegExp('^runs/'+run.id+'/[A-Za-z0-9_.-]+\\.png$').test(obs.screenshot))throw Error('检查点图片越过本次运行');
      frames.push({path:obs.screenshot,hash:bytesHash(await readFile(store.file(obs.screenshot))),observationId:obs.id,width:obs.screenshotWidth??obs.width,height:obs.screenshotHeight??obs.height,appId:obs.appId});
     }
     const sequence=definition.window&&definition.kind==='visual'?events.filter(e=>e.type==='visual_window'&&(e.data as any)?.checkId===definition.id).at(-1)?.data as any:undefined;
     checks.push({definition,result,frames,sequence});
    }
    attempts.push({runId:run.id,at:run.startedAt,status:run.status,verdict:run.verdict,checks,environment:contract.runtimeContext,app:contract.appIdentity});
   }
   rows.push({key:caseDef.id+'|'+digest(scenario?.rules??[]),caseId:caseDef.id,title:caseDef.title,caseHash:digest(caseDef),scenarioName:scenario?.name,attempts});
  }
 }
 return{mission:m,package:pkg,rows};
}
export async function compareMissionRuns(store:Store,referenceMissionId:string,candidateIds:string[],candidateSelection?:BuildSelection){
 const reference=await snapshots(store,referenceMissionId),candidates=await Promise.all(candidateIds.map(k=>snapshots(store,k,candidateSelection)));
 const rows=[];
 for(const old of reference.rows){
  const matches=candidates.flatMap(c=>c.rows.filter(row=>row.key===old.key&&row.caseHash===old.caseHash));
  const attempts=matches.flatMap(r=>r.attempts),prior=old.attempts.at(-1),current=attempts.at(-1),reasons=[];
  if(!prior)reasons.push('参考版本没有完成此检查');
  if(!current)reasons.push('待测版本尚未执行');
  if(prior&&current){
   if(!prior.environment||!current.environment||Object.values(prior.environment).some(v=>v===null||v==='')||Object.values(current.environment).some(v=>v===null||v==='')||digest(prior.environment)!==digest(current.environment))reasons.push('系统、显示或语言条件不完整或不同');
   if(!prior.app?.versionCode||!current.app?.versionCode)reasons.push('缺少实际安装版本');
   if(prior.status!=='completed')reasons.push('参考执行未完成');
  }
  const checkpoints=(current?.checks??prior?.checks??[]).map(check=>{
   const before=prior?.checks.find(c=>c.definition.id===check.definition.id),after=current?.checks.find(c=>c.definition.id===check.definition.id);
   const previousFrame=before?.frames.at(-1),frame=after?.frames.at(-1);
   const temporal=check.definition.kind==='visual'&&!!check.definition.window;
   const visual=check.definition.kind==='visual'&&!temporal;
   if(temporal&&(!before?.sequence?.frames?.length||!after?.sequence?.frames?.length))reasons.push('时序检查缺少对应版本的采样证据：'+check.definition.id);
   const comparable=!reasons.length&&(!visual||!!previousFrame&&!!frame&&previousFrame.width===frame.width&&previousFrame.height===frame.height&&previousFrame.appId===frame.appId);
   return{checkId:check.definition.id,description:check.definition.description,expected:check.definition.expected,reference:before?.result,candidate:after?.result,referenceFrame:previousFrame,candidateFrame:frame,temporal,referenceSequence:before?.sequence,candidateSequence:after?.sequence,visual,comparable,changed:visual&&comparable?previousFrame!.hash!==frame!.hash:undefined};
  });
  const failed=attempts.some(a=>a.verdict==='failed'||a.checks.some(c=>c.result?.verdict==='failed'));
  const complete=!!current&&current.status==='completed'&&current.verdict==='passed'&&checkpoints.length>0&&checkpoints.every(c=>c.candidate?.verdict==='passed');
  const status=failed?'failed':!complete?'inconclusive':reasons.length?'not_comparable':checkpoints.some(c=>c.visual&&(!c.comparable||c.changed))?'review_required':'passed';
  rows.push({caseId:old.caseId,title:old.title,scenarioName:old.scenarioName,status,reasons,checkpoints,referenceRunId:prior?.runId,runId:current?.runId,referenceApp:prior?.app,candidateApp:current?.app,attemptRunIds:attempts.map(a=>a.runId)});
 }
 return rows;
}

export class VersionRuns {
 private active=new Map<string,{cancelled:boolean;done:Promise<void>;missions:Set<string>;runs:Set<string>;review?:AbortController}>();
 constructor(private store:Store,private missions:Missions,private sessions?:HostSessions){}
 private async candidateSelection(record:VersionRun){
  const selected=await validateOwnerBuild(this.store,record);
  sameBuildSelection({buildId:record.candidateBuildId,buildBinding:record.buildBinding},selected);
  const work=await this.store.get<any>('test-works',record.workId);
  if(work.projectId!==record.projectId)throw Error('Candidate work/project mismatch');
  const candidate=await validateOwnerBuild(this.store,{id:work.id+'_candidate',projectId:work.projectId,buildId:work.candidateBuildId,buildBinding:work.candidateBuildBinding});
  sameBuildSelection(candidate,selected);return selected;
 }
 async start(input:any,reservedRunId?:string){
  const v=z.object({workId:z.string(),executionMode:ExecutionModeSchema.optional(),referenceMissionId:z.string(),candidateBuildId:z.string().optional(),devices:RegressionDevicesSchema,allowAccountActions:z.boolean().default(false)}).strict().parse(input);
  const reference=await snapshots(this.store,v.referenceMissionId);
  if(['running','waiting_device'].includes(reference.mission.status))throw Error('参考任务仍在执行');
  if(v.devices.some(d=>d.platform!==reference.package.target.platform||d.status!=='device'))throw Error('回归设备的平台或连接状态不匹配');
  if(reference.package.allowAccountActions&&(!v.allowAccountActions||v.devices.some(d=>d.id!==reference.mission.device?.id)))throw Error('账号操作只能在原先授权的测试设备复测');
  const project=await this.store.get<Project>('projects',reference.mission.projectId),selected=await resolveBuildSelection(this.store,project,v.candidateBuildId);
  const work=await this.store.get<any>('test-works',v.workId);
  if(work.projectId!==project.id)throw Error('Version work/project mismatch');
  sameBuildSelection(await validateOwnerBuild(this.store,work),await validateOwnerBuild(this.store,reference.mission));
  sameBuildSelection(selected,await validateOwnerBuild(this.store,{id:work.id+'_candidate',projectId:work.projectId,buildId:work.candidateBuildId,buildBinding:work.candidateBuildBinding}));
  const record:VersionRun={...selected,executionMode:executionMode(v.executionMode,reference.mission.executionMode),id:reservedRunId??id('versions'),workId:v.workId,projectId:reference.mission.projectId,referenceMissionId:v.referenceMissionId,devices:v.devices,candidateBuildId:v.candidateBuildId,gaps:reference.mission.gaps??[],createdAt:new Date().toISOString(),status:'running',stage:'preparing',verdict:'inconclusive',missionIds:[],rows:[]};
  await freezeBuildSelection(this.store,record.id,selected);
  for(let index=0;index<record.devices.length;index++)await freezeBuildSelection(this.store,record.id+'-lane-'+index,selected);
  await this.store.put('version-runs',record.id,record,true);
  const state={cancelled:false,done:Promise.resolve(),missions:new Set<string>(),runs:new Set<string>()};this.active.set(record.id,state);
  state.done=this.execute(record,state,v.allowAccountActions).finally(()=>this.active.delete(record.id));return structuredClone(record);
 }
 private async execute(record:VersionRun,state:{cancelled:boolean;missions:Set<string>;runs:Set<string>;review?:AbortController},allowAccountActions:boolean){
  let writes=Promise.resolve();
  const save=()=>{const snapshot=structuredClone(record);const next=writes.then(()=>this.store.put('version-runs',record.id,snapshot));writes=next.catch(()=>{});return next;};
  try{
   await this.candidateSelection(record);
   const reference=await snapshots(this.store,record.referenceMissionId),cases=reference.package.suite.cases;
   sameBuildSelection(await validateOwnerBuild(this.store,await this.store.get<any>('test-works',record.workId)),await validateOwnerBuild(this.store,reference.mission));
   // Unknown or shared state stays exclusive. Only proven independent cases are distributed.
   const independent=cases.filter(c=>c.resourceKeys?.length===0&&c.resourceBasis),exclusive=cases.filter(c=>!independent.includes(c));
   const execute=async(device:Device,caseIds:string[])=>{
    if(!caseIds.length||state.cancelled)return;
    const candidate=await this.candidateSelection(record);
    await readBuildSelection(this.store,{...candidate,id:record.id+'-lane-'+record.devices.findIndex(d=>d.id===device.id)});
    if(this.sessions&&!allowAccountActions){
     const paths=[];
     for(const row of reference.rows.filter(r=>caseIds.includes(r.caseId))){
      const previous=row.attempts.at(-1);if(!previous||previous.verdict!=='passed')break;
      try{paths.push(await recordReplay(this.store,previous.runId));}catch{break;}
     }
     if(paths.length===reference.rows.filter(r=>caseIds.includes(r.caseId)).length&&paths.length){
      const {buildId:_referenceBuildId,buildBinding:_referenceBuildBinding,...referenceMission}=reference.mission;
      const fast:Mission={...referenceMission,...candidate,executionMode:executionMode(record.executionMode),id:id('mission'),workId:record.workId,ownerPid:process.pid,device,createdAt:new Date().toISOString(),status:'running',stage:'verifying',taskIds:[],discoveryRunIds:[],runIds:[],timeline:[],parentMissionId:reference.mission.id,summary:'直接执行已验证的语义路径，重新核对全部检查',verdict:'inconclusive'};delete fast.endedAt;delete fast.activeTaskId;
      await freezeBuildSelection(this.store,fast.id,candidate);
      record.missionIds.push(fast.id);await this.store.put('missions',fast.id,fast,true);await save();
      let replan=false;
      try{
       for(const replay of paths){
        if(state.cancelled)break;
        const run=await runReplay(this.store,this.sessions,replay.id,device,false,async r=>{state.runs.add(r.id);fast.runIds.push(r.id);await this.store.put('missions',fast.id,fast);if(state.cancelled)throw Error('用户已暂停');},{executionMode:executionMode(record.executionMode),candidateSelection:candidate});state.runs.delete(run.id);
        if(fast.runIds.length===1&&!state.cancelled&&canReplanUnstartedReplay(run,await this.store.events(run.id))){replan=true;await this.store.event(run.id,'replay_handoff',{reason:'初始定位未派发动作，清理完成，转入原冻结用例的智能执行',referenceMissionId:record.referenceMissionId,caseIds});break;}
       }
       const results=await Promise.all(fast.runIds.map(k=>this.store.get<RunRecord>('runs',k)));
       for(const run of results)await assertRunBuild(this.store,candidate,run,await this.store.get(`runs/${run.id}`,'contract'),!run.results.length);
       Object.assign(fast,replayOutcome(results,paths.length,state.cancelled));
      }catch(error){fast.status='blocked';fast.summary='快速路径中断，保留现场：'+String(error);const results=await Promise.all(fast.runIds.map(k=>this.store.get<RunRecord>('runs',k)));fast.verdict=results.some(r=>r.verdict==='failed')?'failed':'inconclusive';}
      finally{if(caseIds.length!==cases.length&&fast.verdict==='passed'){fast.verdict='inconclusive';fast.summary='本设备只执行分配的检查；完整结果见版本回归任务';}fast.endedAt=new Date().toISOString();await this.store.put('missions',fast.id,fast);}
      if(!replan||state.cancelled)return;
     }
    }
    if(state.cancelled)return;
    const child=await this.missions.replay(record.referenceMissionId,device,{executionMode:executionMode(record.executionMode),caseIds,allowAccountActions,workId:record.workId,buildId:candidate.buildId??null});
    // Child creation has already started work. Own it before any fallible
    // receipt/selection validation so the error path can cancel and drain it.
    record.missionIds.push(child.id);state.missions.add(child.id);await save();
    sameBuildSelection(await validateOwnerBuild(this.store,child),candidate);
    if(state.cancelled)await this.missions.cancel(child.id).catch(()=>{});
    await this.missions.wait(child.id);state.missions.delete(child.id);
   };
   if(record.candidateBuildId){record.stage='installing';await save();for(const device of record.devices){if(state.cancelled)break;const busy=(await this.store.list<Mission>('missions')).some(m=>m.status==='running'&&m.device?.id===device.id);if(busy)throw Error('设备仍有其他自动验证，未安装测试包');const candidate=await this.candidateSelection(record);await installAppBuild(this.store,candidate.buildId!,record.projectId,device);}}
   record.stage='executing';await save();
   await execute(record.devices[0]!,exclusive.map(c=>c.id));
   if(!state.cancelled){
    // Independent lanes may finish after a sibling fails. Keep ownership until all settle.
    const outcomes=await Promise.allSettled(record.devices.map((device,index)=>execute(device,independent.filter((_,i)=>i%record.devices.length===index).map(c=>c.id))));
    const failures=outcomes.flatMap((outcome,index)=>outcome.status==='rejected'?[`${record.devices[index]!.id}: ${outcome.reason instanceof Error?outcome.reason.message:String(outcome.reason)}`]:[]);
    if(failures.length)throw Error('回归设备执行失败：'+failures.join('；'));
   }
   record.stage='comparing';record.rows=await compareMissionRuns(this.store,record.referenceMissionId,record.missionIds,await this.candidateSelection(record));await save();
   for(const row of record.rows){
    if(state.cancelled)break;
    if(row.status!=='review_required')continue;
    if(record.executionMode==='external'){
     row.reasons.push('External visual review required; no managed reviewer invoked');
     await save();continue;
    }
    for(const check of row.checkpoints){
     if(state.cancelled)break;
     if(!check.visual||!check.comparable||!check.changed)continue;
     const definition=reference.package.suite.cases.find(c=>c.id===row.caseId)?.checks.find(c=>c.id===check.checkId);
     const observation=(await this.store.events(row.runId)).filter(e=>e.type==='observation').map(e=>e.data as any).find(o=>o.id===check.candidateFrame.observationId);
     if(!definition||!observation)continue;
     state.review=new AbortController();
     check.visualReview=await new CodexVisualReviewer(this.store).judge(row.runId,definition,{...observation,screenshot:(await readFile(this.store.file(check.candidateFrame.path))).toString('base64')},{...check.referenceFrame,label:'旧版本在此检查点的实际表现',approved:false},state.review.signal);
     delete state.review;await save();
    }
    if(row.checkpoints.some((c:any)=>c.visualReview?.verdict==='failed'))row.status='failed';
    else if(row.checkpoints.filter((c:any)=>c.visual).every((c:any)=>c.comparable&&(!c.changed||c.visualReview?.verdict==='passed')))row.status='passed';
    await save();
   }
   record.verdict=record.rows.some(r=>r.status==='failed')?'failed':!record.gaps.length&&record.rows.length&&record.rows.every(r=>r.status==='passed')?'passed':'inconclusive';
   record.status=state.cancelled?'cancelled':'completed';record.summary=`${record.rows.length} 项条件，${record.rows.filter(r=>r.status==='failed').length} 项不符合预期，${record.rows.filter(r=>!['passed','failed'].includes(r.status)).length} 项仍需核对。`;
  }catch(e){
   for(const key of state.missions)await this.missions.cancel(key).catch(()=>{});
   record.status=state.cancelled?'cancelled':'blocked';record.summary=e instanceof Error?e.message:String(e);
   try{record.rows=await compareMissionRuns(this.store,record.referenceMissionId,record.missionIds,await this.candidateSelection(record));if(record.rows.some(r=>r.status==='failed'))record.verdict='failed';}catch{}
  }finally{record.endedAt=new Date().toISOString();record.stage='finished';await save();}
 }
 async cancel(key:string){const state=this.active.get(key);if(!state)throw Error('版本任务已经结束');state.cancelled=true;state.review?.abort();await Promise.all([...state.missions].map(k=>this.missions.cancel(k).catch(()=>{})).concat([...state.runs].map(k=>this.sessions?.cancel(k,'用户停止版本回归').then(()=>{}).catch(()=>{})??Promise.resolve())));await state.done;return this.store.get('version-runs',key);}
 async wait(key:string){await this.active.get(key)?.done;}
 async recover(){for(const record of await this.store.list<VersionRun>('version-runs'))if(record.status==='running'){record.status='blocked';record.summary='执行进程中断，保留全部结果；核对现场后可重新发起回归';record.endedAt=new Date().toISOString();await this.store.put('version-runs',record.id,record);}}
 async close(){await Promise.all([...this.active.keys()].map(k=>this.cancel(k)));}
}
