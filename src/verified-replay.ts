import {executionMode,type ExecutionMode} from './external-host.js';
import {taskBuildSelection,validateOwnerBuild,resolveBuildSelection,freezeBuildSelection,assertRunBuild,type BuildSelection} from './app-build-binding.js';
import {Store,id,digest} from './store.js';
import {BatchStepsSchema,type BatchStep} from './batch.js';
import {suggestSelector} from '@vela/device/selectors';
import {readExecution,verifyExecution} from './execution-package.js';
import {coldStartForCase} from './case-startup.js';
import type {Device,Project,RunRecord} from './contracts.js';
import type {HostSessions} from './sessions.js';
export async function recordReplay(store:Store,runId:string){
 const run=await store.get<RunRecord>('runs',runId),contract=await store.get<any>(`runs/${runId}`,'contract');
 if(run.status!=='completed'||run.verdict!=='passed'||contract.debug||!contract.case||digest(contract)!==run.contractHash)throw Error('只能从完整通过、来源未变化的固定用例生成回放');
 const owners=(await store.list<any>('tasks')).filter(t=>t.kind==='run'&&t.executionPackageId&&t.ownedRunIds?.includes(runId));if(owners.length!==1)throw Error('回放需要唯一的冻结执行包和操作授权');
 const selected=await taskBuildSelection(store,owners[0]);await assertRunBuild(store,selected,run,contract);
 const pkg=await readExecution(store,owners[0].executionPackageId),testCase=pkg.suite.cases.find(c=>c.id===run.caseId);
 if(!testCase||digest(testCase)!==digest(contract.case))throw Error('用例与原执行包不一致');
 const events=await store.events(runId),observations=new Map(events.filter(e=>e.type==='observation').map(e=>[(e.data as any).id,e.data as any]));const steps:any[]=[];const recordedChecks=new Set<string>();let batch:any[]|undefined;
 for(const event of events){const d=event.data as any;
  if(['action_error','batch_paused','webview_intent'].includes(event.type))throw Error('运行包含不确定操作或尚未支持的回放类型');
  if(event.type==='batch_started'){if(batch)throw Error('批次记录嵌套');batch=BatchStepsSchema.parse(d.steps);continue}
  if(event.type==='batch_completed'){if(!batch)throw Error('批次记录不完整');if(d.completedSteps!==batch.length)throw Error('批次完成步数与记录不一致，不能生成回放');if(batch.some(step=>step.type==='tap_visual'||step.type==='wait_for_visual'))throw Error('视觉锚点仅在原会话有效，不能作为跨运行回放保存');steps.push(...batch);for(const step of batch)if(step.type==='check')recordedChecks.add(step.checkId);batch=undefined;continue}
  if(batch)continue;
  if(event.type==='action'&&d.status==='dispatched'){
   const a=d.action,o=observations.get(a.observationId);
   if(['tap','fill','long_press','double_tap'].includes(a.type)){
    const element=o?.elements.find((e:any)=>e.id===a.elementId),selector=element?suggestSelector(element,o.elements):undefined;if(!selector)throw Error('操作无法提取唯一语义定位器');
    steps.push({type:a.type,selector,...(a.text!==undefined?{text:a.text}:{}),...(a.durationMs!==undefined?{durationMs:a.durationMs}:{})});
   }else if(a.type==='swipe'){const {observationId,...step}=a;steps.push(step)}
   else if(a.type==='back')steps.push({type:'back'});
   else if(a.type==='wait'||a.type==='background')steps.push({type:a.type,milliseconds:a.milliseconds});
   else throw Error('操作 '+a.type+' 需要重新规划，不能机械回放');
  }
  if(event.type==='check'&&!recordedChecks.has(d.checkId)&&testCase.checks.some(c=>c.id===d.checkId&&c.phase==='after_step')){steps.push({type:'check',checkId:d.checkId});recordedChecks.add(d.checkId);}
 }
 if(batch)throw Error('批次缺少完成记录');if(!steps.length)steps.push({type:'observe',screenshot:false});
 for(let i=0;i<steps.length;i+=12)BatchStepsSchema.parse(steps.slice(i,i+12));
 const value={...selected,version:1,executionMode:executionMode(owners[0].executionMode),name:testCase.title,sourceRunId:runId,sourceContractHash:run.contractHash,executionPackageId:pkg.id,executionHash:pkg.hash,projectId:run.projectId,caseId:testCase.id,scenarioId:contract.scenario?.id,steps,allowAccountActions:pkg.allowAccountActions};const replay={...value,id:id('replay'),hash:digest(value),createdAt:new Date().toISOString()};await freezeBuildSelection(store,replay.id,selected);await store.put('verified-replays',replay.id,replay,true);return replay;
}
export async function runReplay(store:Store,sessions:HostSessions,key:string,device:Device,allowAccountActions=false,onStart?:(run:RunRecord)=>Promise<void>,options:{executionMode?:ExecutionMode;candidateSelection?:BuildSelection}={}){
 const replay=await store.get<any>('verified-replays',key),{id:_,hash,createdAt,...value}=replay;if(digest(value)!==hash)throw Error('回放记录校验失败');
 const originalSelection=await validateOwnerBuild(store,replay);
 const sourceRun=await store.get<RunRecord>('runs',replay.sourceRunId),sourceContract=await store.get<any>(`runs/${sourceRun.id}`,'contract');
 if(sourceRun.projectId!==replay.projectId||sourceRun.contractHash!==replay.sourceContractHash||digest(sourceContract)!==replay.sourceContractHash||sourceRun.status!=='completed'||sourceRun.verdict!=='passed')throw Error('原回放运行或冻结合同改变');
 await assertRunBuild(store,originalSelection,sourceRun,sourceContract);
 const project=await store.get<Project>('projects',replay.projectId),pkg=await verifyExecution(store,replay.executionPackageId,project);if(pkg.hash!==replay.executionHash)throw Error('原执行包改变');
 // Candidate selection is an internal, separate channel. An explicitly empty
 // candidate must not inherit the source/reference build through a spread.
 const selected=options.candidateSelection===undefined?originalSelection:await resolveBuildSelection(store,project,options.candidateSelection.buildId,options.candidateSelection.buildBinding);
 if(pkg.allowAccountActions&&!allowAccountActions)throw Error('本次回放包含账号操作，需要当前设备的明确授权');
 const testCase=pkg.suite.cases.find(c=>c.id===replay.caseId);if(!testCase)throw Error('用例不存在');const scenario=pkg.scenarios.find(s=>s.id===replay.scenarioId);
 if(replay.scenarioId&&!scenario)throw Error('原始数据版本不在执行包中');
 // Validate the entire saved path before opening an App or attaching a proxy.
 // Per-batch validation alone can discover a bad later chunk after earlier actions.
 if(!Array.isArray(replay.steps)||!replay.steps.length)throw Error('回放步骤为空或格式无效');
 const steps:BatchStep[]=[];
 for(let i=0;i<replay.steps.length;i+=12)steps.push(...BatchStepsSchema.parse(replay.steps.slice(i,i+12)));
 if(steps.some(step=>step.type==='tap_visual'||step.type==='wait_for_visual'))throw Error('视觉锚点仅在原会话有效，必须重新观察定位');
 for(const step of steps)if(step.type==='check'&&!testCase.checks.some(c=>c.id===step.checkId&&c.phase==='after_step'))throw Error('回放步骤引用了不属于原用例的步骤检查');
 let session:Awaited<ReturnType<HostSessions['create']>>;
 try{session=await sessions.create(project,device,testCase.checks,{suiteId:pkg.suite.id,testCase},pkg.captureNetwork?{scenario,configureDeviceProxy:true}:undefined,coldStartForCase(testCase,{scoped:true}),false,{...selected,executionMode:executionMode(options.executionMode,replay.executionMode)});}
 catch(error){
  const runId=(error as any)?.runId;
  if(runId&&onStart)try{const failedRun=(error as any)?.run;await onStart(failedRun?.id===runId?failedRun:await store.get<RunRecord>('runs',runId));}catch(ownershipError){throw Object.assign(new AggregateError([error,ownershipError],`Failed replay run ownership could not be persisted: ${runId}`),{runId});}
  throw error;
 }
 const validateResult=async(run:RunRecord)=>{await assertRunBuild(store,selected,run,await store.get(`runs/${run.id}`,'contract'),!run.results.length);return run;};
 try{await onStart?.(session.run);for(let i=0;i<steps.length;i+=12){const result=await sessions.batch(session.run.id,steps.slice(i,i+12));if(result.status!=='completed'){
   // A failed resolution can follow successful mutations in this batch. Keep
   // the absolute cursor and original diagnostics; never replay the batch.
   await store.event(session.run.id,'replay_paused',{replayId:replay.id,sourceRunId:replay.sourceRunId,batchOffset:i,completedSteps:i+result.completedSteps,totalSteps:replay.steps.length,reason:result.reason,failure:result.failure,observationId:result.observation?.id});
   await sessions.cancel(session.run.id,'语义回放受阻：'+result.reason+'；未重复已执行或结果不确定的操作');
   return validateResult(await store.get<RunRecord>('runs',session.run.id));
  }}return await validateResult(await sessions.finish(session.run.id))}catch(error){await sessions.cancel(session.run.id,'回放中断：'+String(error)).catch(()=>{});throw Object.assign(error instanceof Error?error:new Error(String(error)),{runId:session.run.id})}
}

/** Completion and verdict are separate: a stopped replay is not a finished test. */
export function replayOutcome(runs:Pick<RunRecord,'status'|'verdict'|'error'>[],expected:number,cancelled:boolean){
 const failed=runs.some(r=>r.verdict==='failed');
 const complete=runs.length===expected&&expected>0&&runs.every(r=>r.status==='completed'&&['passed','failed'].includes(r.verdict));
 const verdict=failed?'failed':!cancelled&&complete&&runs.every(r=>r.verdict==='passed')?'passed':'inconclusive';
 const status=cancelled?'cancelled':complete?'completed':'blocked';
 const reason=runs.find(r=>r.status!=='completed'||!['passed','failed'].includes(r.verdict))?.error;
 const summary=cancelled?'用户已取消，保留已完成检查与现场':!complete?'快速复测未完成：'+(reason||'部分用例未执行或检查证据不足'):failed?'快速复测已结束，存在未通过的检查':'快速复测已完成，全部冻结检查通过';
 return{status:status as 'cancelled'|'completed'|'blocked',verdict,summary};
}

/** A fresh planner may start only when the fast path never dispatched an action. */
export function canReplanUnstartedReplay(run:Pick<RunRecord,'status'|'verdict'|'cleanup'>,events:Awaited<ReturnType<Store['events']>>){
 if(run.status!=='cancelled'||run.verdict!=='blocked'||run.cleanup?.status!=='complete')return false;
 if(events.some(e=>['action','action_intent','action_error'].includes(e.type)))return false;
 const pauses=events.filter(e=>e.type==='replay_paused');if(pauses.length!==1)return false;
 const pause=pauses[0]!.data as any;
 return pause.completedSteps===0&&pause.batchOffset===0&&pause.failure?.code==='TARGET_NOT_READY'&&pause.failure.dispatched===false;
}
