import type {EvidenceBundle,RunAttempt,RunSpec,RunEvent,TestReport} from '@vilox/wright';
import type {Store} from './store.js';
import {readdir} from 'node:fs/promises';
import path from 'node:path';
import {verifyFrozenNetworkSchema} from './network-schema.js';
import {recordedEvidenceHashes} from './report-evidence.js';
import {createHash} from 'node:crypto';
import {createReadStream} from 'node:fs';
import {AgentTerminalSchema,ConditionWaitSummarySchema,ObservationSessionSummarySchema,ExecutionReceiptSchema,RuntimeBindingSchema,verifyRuntimeBinding,verifyTestDefinition,type TestPlan} from '@vilox/wright';
import {buildAcceptanceCapsule} from './acceptance-capsule.js';

/** Details overlap enclosing phases; never present their sum as wall time. */
export function executionTimings(events:RunEvent[]){
 const values=new Map<string,{name:string;milliseconds:number;samples:number}>(),intents=new Map<string,string>();
 const add=(key:string,name:string,milliseconds:unknown)=>{if(typeof milliseconds!=='number'||!Number.isFinite(milliseconds)||milliseconds<0)return;const prior=values.get(key)??{name,milliseconds:0,samples:0};prior.milliseconds+=milliseconds;prior.samples++;values.set(key,prior);};
 for(const event of events){const data=event.data as any;
  if(event.type==='phase_completed'||event.type==='phase_failed')add('phase:'+data?.phase,({allocation:'设备分配',setup:'环境准备',cleanup:'清理'} as Record<string,string>)[data?.phase]??data?.phase,data?.durationMs);
  if(event.type==='observation')add('observation','设备采集',data?.timings?.contractTotalMs??data?.timings?.totalMs);
  if(event.type==='mock_activated')add('mock','Mock 激活',data?.durationMs);
  if(event.type==='observation_session'){const parsed=ObservationSessionSummarySchema.safeParse(data?.session);if(parsed.success){add('session:acquisition','会话采集',parsed.data.timings.acquisitionMs);if(parsed.data.recognitions)add('session:screen-text','会话 OCR 与识别存证',parsed.data.timings.screenTextMs);}}
  if(['condition_wait','screen_text_conditions','screenshot_comparison','assertion_samples'].includes(event.type)){const parsed=ConditionWaitSummarySchema.safeParse(data?.polling);if(parsed.success){const polling=parsed.data;add('condition_wait:'+polling.source,({native:'原生',ocr:'OCR',pixels:'像素',visual:'视觉',network:'网络'} as Record<string,string>)[polling.source]+'条件调度等待',polling.waitingMs);}}
  if(event.type==='model_call_completed'||event.type==='model_call_failed')add('model:'+data?.role,({insight:'视觉定位／提取',reviewer:'模型验收',actor:'Agent 决策',planner:'Agent 准备'} as Record<string,string>)[data?.role]??'模型',data?.durationMs);
  if(event.type==='action_intent')intents.set(event.id,event.at);
  if((event.type==='action_completed'||event.type==='action_failed')&&intents.has(data?.intentId))add('action','输入与派发复核',Date.parse(event.at)-Date.parse(intents.get(data.intentId)!));
  if(event.type==='wait_completed')add('wait','显式等待',data?.durationMs);
  if(event.type==='target_route_fallback')add('native-locate','转视觉前的原生定位',data?.durationMs);
 }
 return{phases:[...values].filter(([key])=>key.startsWith('phase:')).map(([key,value])=>({key,...value})),details:[...values].filter(([key])=>!key.startsWith('phase:')).map(([key,value])=>({key,...value})),overlap:true,scope:'engine-recorded; external Agent preparation and human report review are not included'};
}

export function assembleTrace(report:TestReport,attempt:RunAttempt,evidence:EvidenceBundle,events:RunEvent[]){
 if(report.attemptId!==attempt.id||evidence.attemptId!==attempt.id||report.evidenceBundleId!==evidence.id)throw new Error('Report evidence ownership differs');
 const owned=new Set(evidence.artifacts),observations=new Map<string,{eventId:string;screenshot?:string;tree?:string}>();
 const artifact=(value:unknown)=>typeof value==='string'&&owned.has(value)?value:undefined;
 for(const event of events){const data=event.data as any;if(event.type==='observation'&&typeof data?.id==='string')observations.set(data.id,{eventId:event.id,screenshot:artifact(data.artifacts?.screenshot),tree:artifact(data.artifacts?.tree)});}
 const rows=events.map(event=>{
  const data=event.data as any,observationId=event.type==='observation'?data?.id:data?.action?.observationId??data?.observationId;
  const category=event.type==='observation'||event.type==='observation_session'?'observation':/diagnostic/.test(event.type)?'diagnostic':/check|assert|screenshot_comparison/.test(event.type)?'assertion':/model|agent_plan/.test(event.type)?'model':/network|traffic|fixture/.test(event.type)?'protocol':/cleanup|closed|release/.test(event.type)?'cleanup':/attachment/.test(event.type)?'attachment':/action|step|operation|target_/.test(event.type)?'action':'lifecycle';
  const referenced=typeof observationId==='string'?observations.get(observationId):undefined;
  return{...event,category,observationId,...referenced,attachment:artifact(data?.path),...(event.type==='screenshot_comparison'?{baseline:artifact(data?.baseline),diff:artifact(data?.diff)}:{})};
 });
 const agentTerminals=events.filter(event=>event.type==='agent_terminal').map(event=>{
  const data=event.data as {caseId?:unknown;stepId?:unknown;terminal?:unknown};
  return{eventId:event.id,at:event.at,caseId:data?.caseId,stepId:data?.stepId,...AgentTerminalSchema.parse(data?.terminal)};
 });
 const eventIds=new Set(events.map(event=>event.id));
 const checks=report.caseResults.flatMap(result=>result.checks.map(check=>({...check,caseId:result.caseId,evidence:check.evidenceIds.map(id=>({id,...(eventIds.has(id)?{eventId:id}:{}),...observations.get(id),network:evidence.networkFlowIds.includes(id)}))})));
 return{report,attempt,evidence,rows,checks,agentTerminals,timings:executionTimings(events),networkFlowIds:evidence.networkFlowIds,artifacts:evidence.artifacts};
}
export async function reportTrace(store:Store,id:string){
 const report=await store.get<TestReport>('test-reports',id);
 const [attempt,evidence,events,plan]=await Promise.all([store.get<RunAttempt>('run-attempts',report.attemptId),store.get<EvidenceBundle>('evidence-bundles',report.evidenceBundleId),store.events(report.attemptId),store.get('test-plans',report.planId)]);
 const spec=await store.get<RunSpec>('run-specs',attempt.specId);
 if(spec.id!==attempt.specId||spec.planId!==report.planId||spec.projectId!==report.projectId)throw new Error('Report execution configuration ownership differs');
 const executionReceipt=report.executionReceiptId?ExecutionReceiptSchema.parse(await store.get('execution-receipts',report.executionReceiptId)):undefined;
 const binding=spec.runtimeBindingId?RuntimeBindingSchema.parse(await store.get('runtime-bindings',spec.runtimeBindingId)):undefined;
 if(binding){verifyRuntimeBinding(binding,plan as TestPlan,binding.runtimeId);if(binding.hash!==spec.runtimeBindingHash||binding.deviceId!==spec.deviceId)throw new Error('Report runtime binding differs');}
 if(executionReceipt&&(executionReceipt.id!==report.executionReceiptId||executionReceipt.attemptId!==attempt.id||executionReceipt.definitionHash!==verifyTestDefinition(plan as TestPlan)||executionReceipt.deviceId!==spec.deviceId||executionReceipt.runtimeBindingId!==spec.runtimeBindingId||executionReceipt.runtimeBindingHash!==spec.runtimeBindingHash||binding&&executionReceipt.hostRuntime!==binding.runtimeId))throw new Error('Report execution receipt differs from its bound attempt');
 const trace=assembleTrace(report,attempt,evidence,events),networkNames=new Set(evidence.networkFlowIds.map(networkId=>`flow_${networkId}.json`));
 try{for(const name of await readdir(store.file('artifacts',attempt.id,'network')))if(/^intercept_[a-f0-9]{24}\.json$/.test(name))networkNames.add(name);}catch(error:any){if(error.code!=='ENOENT')throw error;}
 const networkArtifacts:string[]=[];for(const name of networkNames){const relative=`artifacts/${attempt.id}/network/${name}`;try{await store.ownedArtifact(relative);networkArtifacts.push(relative);}catch(error:any){if(error.code!=='ENOENT')throw error;}}
 let frozenSchema:{source:string;sha256:string}|undefined;
 if(spec.projectSnapshot?.schemaPath){
   const snapshot=spec.projectSnapshot.schemaSnapshot;
   if(!snapshot)throw new Error('Report has no frozen network schema identity');
   await verifyFrozenNetworkSchema(store,spec.projectSnapshot.schemaPath,snapshot.hash);
   const source=path.relative(store.root,spec.projectSnapshot.schemaPath).split(path.sep).join('/');
   frozenSchema={source,sha256:snapshot.hash};networkArtifacts.push(source);
 }
 const assembled={...trace,artifacts:[...new Set([...trace.artifacts,...networkArtifacts])],plan,spec,frozenSchema,executionReceipt,binding};
 const acceptanceCapsule=buildAcceptanceCapsule({report,attempt,evidence,executionReceipt,binding,rows:assembled.rows});
 // Declarative checks may borrow an existing owned baseline. Its recorded
 // identity still requires bytes in the portable report, alongside actual/diff.
 const references=recordedEvidenceHashes(assembled);
 for(const [source,expected] of references){
  if(source!==frozenSchema?.source){
   const owned=await store.ownedArtifact(source),hash=createHash('sha256');for await(const bytes of createReadStream(owned.path))hash.update(bytes);
   if(hash.digest('hex')!==expected)throw Error('Report artifact bytes differ from the recorded evidence hash: '+source);
  }
  if(!assembled.artifacts.includes(source))assembled.artifacts.push(source);
 }
 for(const row of assembled.rows)if(row.type==='screenshot_comparison'){
  const data=row.data as Record<string,unknown>;
  if(typeof data.baseline==='string'&&references.has(data.baseline))row.baseline=data.baseline;
  if(typeof data.actual==='string'&&references.has(data.actual))row.screenshot=data.actual;
  if(typeof data.diff==='string'&&references.has(data.diff))row.diff=data.diff;
 }
 return {...assembled,acceptanceCapsule};
}
