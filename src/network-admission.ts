import {spawn,type ChildProcess} from 'node:child_process';
import {createHash} from 'node:crypto';
import {lstat,open} from 'node:fs/promises';
import {lstatSync,openSync,readFileSync,fstatSync,closeSync} from 'node:fs';
import path from 'node:path';
import {performance} from 'node:perf_hooks';
import {z} from 'zod';
import {OwnedNativeProcess,type NativeSpawn} from '@vilox/device/integration';
import {MockAdmissionResultSchema,digest,verifyTestDefinition,validateScenario,type MockAdmissionResult,type TestPlan,type Scenario} from '@vilox/wright';
import {verifyFrozenNetworkSchema} from './network-schema.js';
import {networkBinary} from './native-assets.js';
import {id,type Store} from './store.js';

const sha=z.string().regex(/^[a-f0-9]{64}$/),MAX_BINARY=512*1024*1024,MAX_INPUT=16*1024*1024,MAX_OUTPUT=1024*1024;
const NativeIdentity=z.object({schemaMode:z.enum(['compiled','not_required']).optional(),schemaHash:sha.optional(),descriptorBytesSha256:sha.optional(),sceneInputSha256:sha.optional(),nativeBinarySha256:sha.optional(),profileId:z.string().min(1).max(256).optional(),profileIdentityHash:sha.optional()}).strict();
const stages=['input','scene_identity','descriptor','native_identity','scene','profile','rule_identity','body_json','patch_json','profile_rule','mode','schema_identity','endpoint','query_identity','response_parameters','response_encoding','request_identity','rule_conflict','internal'] as const;
const codes=['invalid_envelope','input_limit_or_io','scene_hash_mismatch','invalid_scene','compiled_graph_required','descriptor_unavailable','invalid_descriptor_graph','schema_hash_mismatch','binary_unavailable','binary_hash_mismatch','profile_identity_unavailable','scene_rejected','admission_failed'] as const;
const NativeResult=z.object({protocolVersion:z.literal(1),status:z.enum(['admitted','rejected']),scope:z.literal('offline_mock_admission'),measured:NativeIdentity,issues:z.array(z.object({stage:z.enum(stages),code:z.enum(codes),ruleIndex:z.number().int().nonnegative().optional(),correction:z.string().max(300)}).strict()).max(20),receipt:NativeIdentity.extend({sceneHashNamespace:z.literal('vilox.native.scene-input.sha256.v1'),profileHashNamespace:z.literal('vilox.native.profile.sha256.v1'),nativeBinaryHashNamespace:z.literal('vilox.native.executable-file.sha256.v1'),rules:z.array(z.object({index:z.number().int().nonnegative(),responseEncoding:z.enum(['native_encoded','not_applicable']),upstreamPatchValidation:z.enum(['required','not_applicable'])}).strict()).max(10000),runtimePreparationRequired:z.literal(true),businessAcceptance:z.literal('not_evaluated')}).strict().nullable()}).strict();
function fingerprint(info:{dev:bigint;ino:bigint;size:bigint;mtimeNs:bigint;ctimeNs:bigint;mode:bigint}){return[info.dev,info.ino,info.size,info.mtimeNs,info.ctimeNs,info.mode].map(String).join(':');}
function regular(info:{isFile():boolean;size:bigint;mode:bigint}){if(!info.isFile()||info.size<1n||info.size>BigInt(MAX_BINARY)||!(info.mode&0o111n))throw new AdmissionFailure('binary_unavailable','Use a readable regular native admission executable');}
async function binaryIdentity(file:string){
 const before=await lstat(file,{bigint:true});regular(before);const handle=await open(file,'r');
 try{const opened=await handle.stat({bigint:true});if(fingerprint(opened)!==fingerprint(before))throw new Error('changed');const bytes=await handle.readFile();if(bytes.length!==Number(before.size)||fingerprint(await handle.stat({bigint:true}))!==fingerprint(before)||fingerprint(await lstat(file,{bigint:true}))!==fingerprint(before))throw new Error('changed');return{hash:createHash('sha256').update(bytes).digest('hex'),guard:fingerprint(before)};}finally{await handle.close();}
}
export async function admissionBinarySha256(binary?:string){return(await binaryIdentity(path.resolve(binary??networkBinary()))).hash;}
function assertBinaryBeforeSpawn(file:string,pinned:{hash:string;guard:string}){
 const before=lstatSync(file,{bigint:true});regular(before);if(fingerprint(before)!==pinned.guard)throw new Error('changed');const fd=openSync(file,'r');
 try{if(fingerprint(fstatSync(fd,{bigint:true}))!==pinned.guard)throw new Error('changed');const bytes=readFileSync(fd);if(createHash('sha256').update(bytes).digest('hex')!==pinned.hash||fingerprint(fstatSync(fd,{bigint:true}))!==pinned.guard||fingerprint(lstatSync(file,{bigint:true}))!==pinned.guard)throw new Error('changed');}finally{closeSync(fd);}
}
class AdmissionFailure extends Error{constructor(readonly code:string,readonly correction:string,readonly status:MockAdmissionResult['status']='failed'){super(code);}}
export interface MockAdmissionOptions{binary?:string;spawn?:NativeSpawn;cleanupGraceMs?:number;retain:(id:string,cleanup:()=>Promise<void>)=>void;release?:(id:string)=>void}
export async function admitNativeMock(store:Store,input:{plan:TestPlan;scenario:Scenario;caseIds:string[];runtimeId:string;timeoutMs:number;operationId?:string},options:MockAdmissionOptions,signal?:AbortSignal):Promise<MockAdmissionResult>{
 input={...input,plan:structuredClone(input.plan),scenario:structuredClone(input.scenario),caseIds:[...input.caseIds]};
 const operationId=input.operationId??id('admission'),startedAt=new Date().toISOString(),start=performance.now(),deadline=start+input.timeoutMs;
 const definitionHash=verifyTestDefinition(input.plan);validateScenario(input.scenario);
 const base={protocolVersion:1 as const,scope:'offline_mock_admission' as const,id:operationId,planId:input.plan.id,definitionHash,caseIds:input.caseIds,scenarioId:input.scenario.id,scenarioHash:input.scenario.hash,runtimeId:input.runtimeId,startedAt};
 let identity:{schemaMode?:'compiled'|'not_required';schemaHash?:string;sceneInputSha256?:string;nativeBinarySha256?:string;profileId?:string;profileIdentityHash?:string}={},status:MockAdmissionResult['status']='failed',issues:MockAdmissionResult['issues']=[],receipt:MockAdmissionResult['receipt'],retained:(()=>Promise<void>)|undefined;
 let owned:OwnedNativeProcess|undefined,timer:ReturnType<typeof setTimeout>|undefined,abortListener:(()=>void)|undefined;
 const assertBudget=()=>{if(signal?.aborted)throw new AdmissionFailure('cancelled','Create a new admission when ready; no device action was dispatched','cancelled');if(performance.now()>=deadline)throw new AdmissionFailure('deadline_exceeded','Run a new bounded offline admission; no device action was dispatched','timed_out');};
 try{
  assertBudget();if(typeof options?.retain!=='function')throw new AdmissionFailure('retention_required','Register the exact validator process cleanup with its owning Service before admission');const project=input.plan.projectSnapshot;
  if(!project||Boolean(project.schemaPath)!==Boolean(project.schemaSnapshot))throw new AdmissionFailure('frozen_graph_required','Prepare a plan with its owned frozen compiled descriptor');
  if(project.id!==input.scenario.projectId||project.id!==input.plan.projectId)throw new AdmissionFailure('binding_mismatch','Bind the Scenario to the exact frozen plan project');
  if(project.schemaPath)await verifyFrozenNetworkSchema(store,project.schemaPath,project.schemaSnapshot!.hash);assertBudget();
  const file=path.resolve(options.binary??networkBinary()),pinned=await binaryIdentity(file);assertBudget();
  const profileId=project.profileId??'core',scene={id:input.scenario.id,profileId,rules:input.scenario.rules,strictHosts:input.scenario.strictHosts};
  const sceneInputSha256=createHash('sha256').update(JSON.stringify(scene)).digest('hex'),schemaMode=project.schemaPath?'compiled':'not_required';identity={schemaMode,...(project.schemaSnapshot?{schemaHash:project.schemaSnapshot.hash}:{}),sceneInputSha256,nativeBinarySha256:pinned.hash,profileId};
  // The compact whole envelope preserves the exact raw Scene hash at the Go boundary.
  const envelope=JSON.stringify({protocolVersion:1,...(project.schemaPath?{compiledDescriptorPath:project.schemaPath,schemaHash:project.schemaSnapshot!.hash}:{}),scene,sceneInputSha256,expectedNativeBinarySha256:pinned.hash});
  if(Buffer.byteLength(envelope)>MAX_INPUT)throw new AdmissionFailure('input_limit','Keep the native Scene envelope within 16 MiB');
  const chunks:Buffer[]=[];let bytes=0,stderrBytes=0,exitCode:number|null=null,exitSignal:NodeJS.Signals|null=null;
  let resolveClosed!:()=>void,rejectClosed!:(error:unknown)=>void;const closed=new Promise<void>((resolve,reject)=>{resolveClosed=resolve;rejectClosed=reject;});void closed.catch(()=>{});
  const observe=(child:ChildProcess)=>{
   child.once('error',()=>rejectClosed(new AdmissionFailure('spawn_failed','Check the shipped native admission executable')));
   child.stdout!.on('data',(chunk:Buffer)=>{bytes+=chunk.length;if(bytes>MAX_OUTPUT){rejectClosed(new AdmissionFailure('output_limit','Inspect native admission output limits'));return;}chunks.push(Buffer.from(chunk));});
   child.stdout!.once('error',()=>rejectClosed(new AdmissionFailure('output_io','Inspect native admission output transport')));
   child.stderr!.on('data',(chunk:Buffer)=>{stderrBytes+=chunk.length;if(stderrBytes>16384)rejectClosed(new AdmissionFailure('stderr_limit','Inspect native admission diagnostics; output is withheld'));});child.stderr!.once('error',()=>rejectClosed(new AdmissionFailure('output_io','Inspect native admission output transport')));
   child.stdin!.once('error',()=>rejectClosed(new AdmissionFailure('input_io','Inspect native admission input transport')));
   child.once('close',(code,kind)=>{exitCode=code;exitSignal=kind;resolveClosed();});
  };
  const guardedSpawn:NativeSpawn=(binary,args,spawnOptions)=>{assertBudget();try{assertBinaryBeforeSpawn(file,pinned);}catch{throw new AdmissionFailure('binary_changed','Re-admit using the current stable executable');}assertBudget();return(options.spawn??spawn)(binary,args,spawnOptions);};
  owned=await OwnedNativeProcess.start(file,['--validate-scene'],{stdio:['pipe','pipe','pipe']},{sessionId:operationId,store,retainProcess:async(_reference,cleanup)=>{retained=async()=>{if(owned)await owned.stop('SIGTERM',options.cleanupGraceMs??3000,options.cleanupGraceMs??2000);else await cleanup();};options.retain(operationId,retained);}},'mock-admission',observe,['--validate-scene'],guardedSpawn);
  assertBudget();owned.child.stdin!.end(envelope);
  const interrupted=new Promise<never>((_resolve,reject)=>{timer=setTimeout(()=>reject(new AdmissionFailure('deadline_exceeded','Run a new bounded offline admission; no device action was dispatched','timed_out')),Math.max(0,deadline-performance.now()));abortListener=()=>reject(new AdmissionFailure('cancelled','Create a new admission when ready; no device action was dispatched','cancelled'));signal?.addEventListener('abort',abortListener,{once:true});if(signal?.aborted)abortListener();});
  await Promise.race([closed,interrupted]);assertBudget();
  const after=await binaryIdentity(file);if(after.hash!==pinned.hash||after.guard!==pinned.guard)throw new AdmissionFailure('binary_changed','Re-admit using the current stable executable');
  if(project.schemaPath)await verifyFrozenNetworkSchema(store,project.schemaPath,project.schemaSnapshot!.hash);assertBudget();
  let result:z.infer<typeof NativeResult>;try{result=NativeResult.parse(JSON.parse(new TextDecoder('utf-8',{fatal:true}).decode(Buffer.concat(chunks))));}catch{throw new AdmissionFailure('invalid_output','Inspect the native version 1 admission response');}
  if(exitSignal!==null||exitCode!==(result.status==='admitted'?0:1))throw new AdmissionFailure('exit_mismatch','Inspect the native admission exit acknowledgement');
  if(result.status==='admitted'){
   for(const [key,expected] of Object.entries({schemaMode,schemaHash:identity.schemaHash,descriptorBytesSha256:identity.schemaHash,sceneInputSha256,nativeBinarySha256:pinned.hash,profileId}))if((result.measured as Record<string,unknown>)[key]!==expected)throw new AdmissionFailure('identity_mismatch','Re-admit the exact graph, Scene, profile and executable');
   const native=result.receipt;if(!native||result.issues.length||!result.measured.profileIdentityHash||digest({...native,sceneHashNamespace:undefined,profileHashNamespace:undefined,nativeBinaryHashNamespace:undefined,rules:undefined,runtimePreparationRequired:undefined,businessAcceptance:undefined})!==digest(result.measured))throw new AdmissionFailure('invalid_receipt','Inspect the native admission identity and receipt');
   if(Object.values(result.measured).length!==(schemaMode==='compiled'?7:5)||native.rules.length!==scene.rules.length||native.rules.some((rule,index)=>rule.index!==index))throw new AdmissionFailure('invalid_receipt','Inspect native rule coverage and bound identity');
   identity.profileIdentityHash=result.measured.profileIdentityHash;
   receipt={sceneHashNamespace:native.sceneHashNamespace,profileHashNamespace:native.profileHashNamespace,nativeBinaryHashNamespace:native.nativeBinaryHashNamespace,rules:native.rules,runtimePreparationRequired:true,businessAcceptance:'not_evaluated'};status='admitted';
  }else{
   if(result.receipt||!result.issues.length)throw new AdmissionFailure('invalid_receipt','A rejected native admission must retain issues without a receipt');
   status='rejected';issues=result.issues.map(issue=>({stage:issue.stage,code:issue.code,...(issue.ruleIndex===undefined?{}:{ruleIndex:issue.ruleIndex}),correction:issue.stage==='response_encoding'?'Correct the response fields and scalar values against the frozen native descriptor':issue.stage==='request_identity'?'Correct non-root JSON Pointers and scalar request matchers':issue.stage==='profile'?'Select a profile registered in this native build':'Correct the native Scene constraint at '+issue.stage}));
  }
 }catch(error){const detail=error instanceof AdmissionFailure?error:new AdmissionFailure('admission_failed','Inspect the frozen graph and native admission executable');status=detail.status;receipt=undefined;issues=[{stage:'host',code:detail.code,correction:detail.correction}];}
 finally{clearTimeout(timer);if(abortListener)signal?.removeEventListener('abort',abortListener);}
 let cleanup:MockAdmissionResult['cleanup']={status:'complete'};
 try{if(retained)await retained();else if(owned)await owned.stop('SIGTERM',options.cleanupGraceMs??3000,options.cleanupGraceMs??2000);options.release?.(operationId);}
 catch{cleanup={status:'pending',resourceId:operationId};status='failed';receipt=undefined;issues=[...issues.slice(0,19),{stage:'cleanup',code:'cleanup_unconfirmed',correction:'Retry this owned admission cleanup; no admission receipt was issued'}];}
 if(cleanup.status==='complete'&&(signal?.aborted||performance.now()>=deadline)){status=signal?.aborted?'cancelled':'timed_out';receipt=undefined;issues=[...issues.slice(0,19),{stage:'host',code:'late_result',correction:'Run a new bounded offline admission; the late result was refused'}];}
 const content={...base,...identity,status,issues,cleanup,...(receipt?{receipt}:{}),finishedAt:new Date().toISOString(),durationMs:performance.now()-start};
 const result=MockAdmissionResultSchema.parse({...content,hash:digest(content)});await store.put('mock-admissions',operationId,result,true);return result;
}
