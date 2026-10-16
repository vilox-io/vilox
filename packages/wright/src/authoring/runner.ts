import {readdir} from 'node:fs/promises';
import path from 'node:path';
import {pathToFileURL} from 'node:url';
import {summarizeModelUsage} from '../model-context.js';
import {z} from 'zod';
import type {Device,TestCase,TestReport,RunAttempt,EvidenceBundle,RunEvent} from '../contracts.js';
import type {DeviceCriteria,DeviceReservation,DeviceOwnership} from '@vilox/device/integration';
import {withAbort,type CodeExecutor} from '../execution.js';
import {MockAdmissionResultSchema,type MockAdmissionInput,type MockAdmissionResult} from '../network-admission.js';
import {digest} from '../identity.js';
import {orderTestCases} from '../runtime.js';
import {collectDefinitions,type TestDefinition} from './dsl.js';
import type {SourceBundle} from './bundle.js';
import {collectWorker,CodeWorker} from './worker-client.js';
import {loadConfig,type ViloxConfig} from './config.js';
import {wrightVersion} from '../version.js';
import {SuiteReportSchema,finalSuiteAttempts,reportText,writeReports,type SuiteAttempt,type SuiteReport} from './report.js';

export interface ViloxConnection {call<T=unknown>(method:string,input?:unknown):Promise<T>}
export const RunSelectionSchema=z.object({agentCache:z.enum(['strict','fallback','semantic','off']).optional(),grep:z.string().optional(),tags:z.array(z.string()).optional(),shard:z.object({index:z.number().int().positive(),total:z.number().int().positive()}).refine(value=>value.index<=value.total).optional(),variables:z.record(z.string(),z.string()).optional()}).strict();
export type RunSelection=z.infer<typeof RunSelectionSchema>;
export interface RunOutput {report:SuiteReport;written:string[];text:string}
export interface SuiteHost extends ViloxConnection {admitMock?(input:MockAdmissionInput,signal:AbortSignal):Promise<MockAdmissionResult>;allocate(criteria:DeviceCriteria,signal:AbortSignal,timeoutMs:number):Promise<DeviceReservation>;executeCode(input:unknown,execute:CodeExecutor,signal:AbortSignal,reservation:DeviceReservation):Promise<TestReport>}
async function files(root:string,patterns:string[],base=root):Promise<string[]>{
  const result:string[]=[];
  for(const entry of await readdir(root,{withFileTypes:true})){
    const full=path.join(root,entry.name);
    if(entry.isDirectory()&&entry.name!=='node_modules'&&!entry.name.startsWith('.'))result.push(...await files(full,patterns,base));
    else if(entry.isFile()&&patterns.some(pattern=>path.matchesGlob(path.relative(base,full).split(path.sep).join('/'),pattern)))result.push(full);
  }
  return result.sort();
}
function selected(definitions:TestDefinition[],selection:RunSelection){
  const pattern=selection.grep?new RegExp(selection.grep,'i'):undefined;
  const focused=definitions.some(definition=>definition.selection.only);
  const byId=new Map(definitions.map(d=>[d.testCase.id,d]));
  const chosen=new Set(definitions.filter(({testCase:c,selection:flags})=>(!focused||flags.only)&&(!pattern||pattern.test(c.title+' '+c.goal))&&(!selection.tags?.length||selection.tags.every(tag=>c.tags.includes(tag)))&&(!selection.shard||parseInt(digest(c.execution?.serialGroup??c.id).slice(0,8),16)%selection.shard.total===selection.shard.index-1)).map(d=>d.testCase.id));
  const visiting=new Set<string>(),visited=new Set<string>();
  const include=(id:string)=>{if(visiting.has(id))throw new Error('Cyclic test dependency');if(visited.has(id))return;const d=byId.get(id);if(!d)throw new Error(`Unknown test dependency ${id}`);visiting.add(id);for(const dep of d.testCase.dependsOn){chosen.add(dep);include(dep);}visiting.delete(id);visited.add(id);};
  for(let previous=-1;previous!==chosen.size;){previous=chosen.size;for(const id of [...chosen]){include(id);const group=byId.get(id)!.testCase.execution?.serialGroup;if(group)for(const candidate of definitions)if(candidate.testCase.execution?.serialGroup===group)chosen.add(candidate.testCase.id);}}
  return definitions.filter(d=>chosen.has(d.testCase.id));
}
export async function collectLocal(configFile:string,raw:RunSelection,sourceBundle:SourceBundle){
  const selection=RunSelectionSchema.parse(raw),loaded=await loadConfig(configFile),testDir=path.resolve(loaded.root,loaded.config.testDir),testFiles=await files(testDir,loaded.config.testMatch);
  sourceBundle.declareInputs(loaded.root,loaded.config.inputs);
  if(!testFiles.length)throw new Error(`No matching test files under ${testDir}`);
  const collected:TestDefinition[]=[];
  for(const file of testFiles)collected.push(...await collectDefinitions(loaded.root,async()=>{
    await import(pathToFileURL(file).href+`?vilox=${crypto.randomUUID()}`);
  }));
  const ids=new Set<string>();
  for(const definition of collected){if(ids.has(definition.testCase.id))throw new Error(`Duplicate test ID: ${definition.testCase.id}`);ids.add(definition.testCase.id);}
  if(loaded.config.forbidOnly&&collected.some(definition=>definition.selection.only))throw new Error('Focused tests are forbidden by this configuration');
  for(const reporter of loaded.config.reporters)if(typeof reporter!=='string'&&reporter.type==='custom')await import(pathToFileURL(path.resolve(loaded.root,reporter.module)).href);
  const serialRetries=new Map<string,number>();for(const definition of collected){const options=definition.testCase.execution;if(options?.serialGroup){const retries=options.retries??loaded.config.retries;if(serialRetries.has(options.serialGroup)&&serialRetries.get(options.serialGroup)!==retries)throw new Error('Tests in a serial group must inherit the same retry budget');serialRetries.set(options.serialGroup,retries);}}
  const definitions=selected(collected,selection);
  if(!definitions.length)throw new Error('No tests selected');
  const {agentCache:_runtimeReplayPolicy,...collectionSelection}=selection;
  const bundle=sourceBundle.seal(loaded.root,{config:loaded.config,selection:collectionSelection},testFiles);
  for(const definition of definitions)definition.testCase.codeHash=bundle.hash;
  return{bundle,config:loaded.config,root:loaded.root,cases:definitions.map(d=>d.testCase),definitions};
}
type CollectedTests=Omit<Awaited<ReturnType<typeof collectLocal>>,'definitions'>&{definitions:Pick<TestDefinition,'testCase'|'titlePath'|'selection'>[]};
export function collectFromConfig(configFile:string,selection:RunSelection={},signal?:AbortSignal):Promise<CollectedTests>{
  return collectWorker({config:path.resolve(configFile),selection:RunSelectionSchema.parse(selection)},30000,signal);
}
function executionGroups(cases:TestCase[],parallel:boolean){
  const parent=new Map(cases.map(test=>[test.id,test.id]));
  const find=(id:string):string=>{const p=parent.get(id)!;if(p===id)return id;const root=find(p);parent.set(id,root);return root;};
  const defaultCases=cases.filter(c=>!parallel&&!c.execution?.parallel);for(const c of defaultCases.slice(1))parent.set(find(c.id),find(defaultCases[0]!.id));
  const serialGroups=new Map<string,string>();for(const test of cases)if(test.execution?.serialGroup){const first=serialGroups.get(test.execution.serialGroup);if(first)parent.set(find(test.id),find(first));else serialGroups.set(test.execution.serialGroup,test.id);}
  for(const test of cases)for(const dependency of test.dependsOn)if(parent.has(dependency))parent.set(find(test.id),find(dependency));
  const groups=new Map<string,TestCase[]>();for(const test of cases){const root=find(test.id),group=groups.get(root)??[];group.push(test);groups.set(root,group);}return[...groups.values()];
}
const noModel=()=>summarizeModelUsage(0,[]);
const unknownModel=():SuiteAttempt['model']=>({usageStatus:'unavailable'});
function attemptRecord(target:ViloxConfig['targets'][number],device:Device,report:TestReport,attempt:RunAttempt,events:RunEvent[],artifacts:SuiteAttempt['artifacts']):SuiteAttempt{
  const finished=events.filter(e=>['model_call_completed','model_call_failed'].includes(e.type)).map(e=>e.data as Record<string,unknown>),appIdentity=events.findLast(e=>e.type==='app_identity')?.data;
  return{target:target.name,platform:device.platform,deviceId:device.id,deviceModel:device.model,osVersion:device.osVersion,reportId:report.id,attemptId:attempt.id,verdict:report.verdict,status:attempt.status,startedAt:attempt.startedAt,endedAt:attempt.endedAt,durationMs:attempt.endedAt?Date.parse(attempt.endedAt)-Date.parse(attempt.startedAt):undefined,cleanup:attempt.cleanup?.status??'unknown',model:summarizeModelUsage(events.filter(e=>e.type==='model_call_started').length,finished),appIdentity:appIdentity&&typeof appIdentity==='object'&&!Array.isArray(appIdentity)?appIdentity as Record<string,unknown>:undefined,checks:[],artifacts,error:attempt.error};
}

/** All test source executes in the Service owning the devices, never during discovery. */
export function runConfig(connection:ViloxConnection,configFile:string,selection:RunSelection={}):Promise<RunOutput>{
  return connection.call<RunOutput>('suite.execute',{config:path.resolve(configFile),selection:RunSelectionSchema.parse(selection)});
}
export async function executeSuite(host:SuiteHost,configFile:string,selection:RunSelection={},signal?:AbortSignal):Promise<RunOutput>{
  signal?.throwIfAborted();
  const startedAt=new Date().toISOString(),{config,root,cases,definitions,bundle}=await collectFromConfig(configFile,selection,signal);
  signal=config.suiteTimeoutMs===undefined?(signal??new AbortController().signal):AbortSignal.any([...(signal?[signal]:[]),AbortSignal.timeout(config.suiteTimeoutMs)]);
  const variables={...config.variables,...selection.variables},byId=new Map(definitions.map(d=>[d.testCase.id,d]));
  const tests=new Map<string,SuiteReport['tests'][number]>(definitions.map(d=>[d.testCase.id,{id:d.testCase.id,title:d.testCase.title,titlePath:d.titlePath,tags:d.testCase.tags,source:d.testCase.source,attempts:[]}]));
  let cursor=0,failures=0;
  const unavailable=new Map(definitions.filter(d=>d.selection.skip).map(d=>[d.testCase.id,{skipped:true,reason:d.selection.skip!}]));
  for(let changed=true;changed;){changed=false;for(const c of cases)if(!unavailable.has(c.id)&&c.dependsOn.some(id=>unavailable.has(id))){unavailable.set(c.id,{skipped:false,reason:'A required test was skipped: '+c.dependsOn.filter(id=>unavailable.has(id)).join(', ')});changed=true;}}
  const targets=config.targets.map(target=>{
    const applicable=cases.filter(c=>!c.platform||c.platform===target.project.platform);
    for(const c of applicable){const reason=unavailable.get(c.id);if(reason)tests.get(c.id)!.attempts.push({target:target.name,platform:target.project.platform,deviceId:target.device.id??'unallocated',verdict:reason.skipped?'skipped':'blocked',status:reason.skipped?'skipped':'blocked',cleanup:'not_required',model:noModel(),checks:[],artifacts:[],error:reason.reason});}
    return{target,groups:executionGroups(applicable.filter(c=>!unavailable.has(c.id)),config.fullyParallel).filter(group=>group.length)};
  });
  const jobs:{target:ViloxConfig['targets'][number];cases:TestCase[]}[]=[];
  for(let index=0;targets.some(target=>target.groups[index]);index++)for(const target of targets)if(target.groups[index])jobs.push({target:target.target,cases:target.groups[index]!});
  if(!jobs.length&&![...tests.values()].some(test=>test.attempts.length))throw new Error('Selected tests do not match any configured target platform');
  const runJob=async(job:typeof jobs[number])=>{
    let reservation:DeviceReservation|undefined,worker:CodeWorker|undefined;
    let selectedIds=job.cases.map(c=>c.id);
    let execution:{device:Device;caseIds:string[];report?:TestReport;attempt?:RunAttempt;events?:RunEvent[];artifacts:SuiteAttempt['artifacts']}|undefined;
    const recordFailure=(error:unknown,cleanupFailed=false)=>{
      const message=error instanceof Error?error.message:String(error),report=execution?.report,attempt=execution?.attempt,events=execution?.events;
      for(const caseId of selectedIds){
        const attempts=tests.get(caseId)!.attempts,existing=report?attempts.findLast(candidate=>candidate.target===job.target.name&&candidate.attemptId===report.attemptId):undefined;
        if(existing){existing.error=[existing.error,message].filter(Boolean).join('; ');if(existing.verdict==='passed')existing.verdict='inconclusive';if(cleanupFailed)existing.cleanup='unknown';continue;}
        const result=report?.caseResults.find(candidate=>candidate.caseId===caseId),start=events?.findIndex(event=>event.type==='case_started'&&(event.data as any)?.caseId===caseId)??-1,end=events?.findIndex(event=>event.type==='case_completed'&&(event.data as any)?.caseId===caseId)??-1;
        const caseEvents=events&&start>=0&&end>=start?events.slice(start,end+1):undefined;
        const appIdentity=events?.findLast(event=>event.type==='app_identity')?.data;
        const model=caseEvents?summarizeModelUsage(caseEvents.filter(event=>event.type==='model_call_started').length,caseEvents.filter(event=>['model_call_completed','model_call_failed'].includes(event.type)).map(event=>event.data as Record<string,unknown>)):execution?unknownModel():noModel();
        attempts.push({target:job.target.name,platform:execution?.device.platform??job.target.project.platform,deviceId:execution?.device.id??job.target.device.id??'unallocated',deviceModel:execution?.device.model,osVersion:execution?.device.osVersion,reportId:report?.id,attemptId:report?.attemptId,verdict:result?.verdict==='failed'?'failed':'inconclusive',status:result?.status??attempt?.status??'blocked',cleanup:cleanupFailed?'unknown':attempt?.cleanup?.status??'unknown',model,checks:result?.checks??[],outcome:result?.outcome,codeCleanup:result?.codeCleanup,startedAt:caseEvents?.[0]?.at??attempt?.startedAt,endedAt:caseEvents?.at(-1)?.at??attempt?.endedAt,durationMs:caseEvents?.length?Date.parse(caseEvents.at(-1)!.at)-Date.parse(caseEvents[0]!.at):undefined,appIdentity:appIdentity&&typeof appIdentity==='object'&&!Array.isArray(appIdentity)?appIdentity as Record<string,unknown>:undefined,artifacts:execution?.artifacts??[],error:[result?.error,attempt?.error,message].filter(Boolean).join('; ')});
      }
    };
    try{
      signal?.throwIfAborted();
      const ids=new Set(job.cases.map(c=>c.id));for(const c of job.cases)for(const dep of c.dependsOn)if(!ids.has(dep))throw new Error(`Dependency ${dep} cannot execute on ${job.target.project.platform}`);
      job.cases=orderTestCases(job.cases);
      const plan=await host.call<{id:string}>('plan.create',{project:job.target.project,request:{projectId:job.target.project.id,title:`${job.target.name} suite`,goal:'Run code tests',cases:job.cases}});signal?.throwIfAborted();
      selectedIds=job.cases.map(c=>c.id);
      const maxRetries=Math.max(...job.cases.map(c=>c.execution?.retries??config.retries));
      for(let retry=0;retry<=maxRetries;retry++){
        execution=undefined;signal?.throwIfAborted();
        let mockAdmission:MockAdmissionResult|undefined;
        if(job.target.scenarioId){
          if(!host.admitMock)throw new Error('Scenario code tests require the owning host offline Mock admission provider');
          const request={planId:plan.id,scenarioId:job.target.scenarioId,caseIds:[...selectedIds]};
          mockAdmission=MockAdmissionResultSchema.parse(await withAbort(host.admitMock(request,signal!),signal!));
          signal?.throwIfAborted();
          if(mockAdmission.planId!==request.planId||mockAdmission.scenarioId!==request.scenarioId||digest(mockAdmission.caseIds)!==digest(request.caseIds))throw new Error('Mock admission differs from the requested code-test plan, Scenario or cases');
          if(mockAdmission.status!=='admitted')throw new Error('Offline Mock admission '+mockAdmission.status+'; no device was reserved');
        }
        signal?.throwIfAborted();
        reservation=await host.allocate({...job.target.device,platform:job.target.project.platform},signal!,config.allocationTimeoutMs);const device=reservation.device;execution={device,caseIds:[...selectedIds],artifacts:[]};
        const workerFor=async(ownership?:DeviceOwnership,workerSignal?:AbortSignal)=>{workerSignal?.throwIfAborted();if(!worker?.reusable){await worker?.close();workerSignal?.throwIfAborted();worker=new CodeWorker({bundle,config:path.resolve(configFile),selection,variables,teardownTimeoutMs:config.teardownTimeoutMs,workerInfo:{workerId:crypto.randomUUID(),target:job.target.name}},ownership);}return worker;};
        const execute:CodeExecutor=async(c,runtime)=>{
          const definition=byId.get(c.id);if(!definition||c.codeHash!==definition.testCase.codeHash)throw new Error('Code test identity changed');
          await(await workerFor(runtime.workerOwnership,runtime.signal)).execute(c.id,c.codeHash!,runtime,c.id===selectedIds.at(-1));
        };
        execute.prepare=async(ownership,setupSignal)=>{await withAbort((await workerFor(ownership,setupSignal)).prepare(),setupSignal);};
        const report=execution.report=await host.executeCode({planId:plan.id,deviceId:device.id,environment:job.target.environment,diagnostics:job.target.diagnostics,caseIds:selectedIds,scenarioId:job.target.scenarioId,mockAdmissionId:mockAdmission?.id,captureNetwork:job.target.captureNetwork,captureVideo:job.target.captureVideo,restartApp:job.target.restartApp,allocationTimeoutMs:config.allocationTimeoutMs,setupTimeoutMs:config.setupTimeoutMs,cleanupTimeoutMs:config.cleanupTimeoutMs,caseTimeoutMs:config.caseTimeoutMs,caseMaxActions:job.target.project.caseMaxActions,agentCache:selection.agentCache},execute,signal!,reservation);
        await worker?.close();worker=undefined;
        await reservation.releaseUnclaimed();reservation=undefined;
        const attempt=execution.attempt=await host.call<RunAttempt>('run.get',{id:report.attemptId});
        const events=execution.events=await host.call<RunEvent[]>('run.events',{id:report.attemptId});
        const evidence=await host.call<EvidenceBundle>('evidence.get',{id:report.evidenceBundleId});
        const artifacts=execution.artifacts;
        for(let offset=0;offset<evidence.artifacts.length;offset+=500)artifacts.push(...await host.call<SuiteAttempt['artifacts']>('artifact.describe',{paths:evidence.artifacts.slice(offset,offset+500)}));
        const record=attemptRecord(job.target,device,report,attempt,events,artifacts);
        for(const caseId of selectedIds){
          const result=report.caseResults.find(r=>r.caseId===caseId),infrastructureFailed=Boolean(attempt.error)||attempt.cleanup?.status!=='complete';
          const caseStart=events.findIndex(event=>event.type==='case_started'&&(event.data as any)?.caseId===caseId),caseEnd=events.findIndex(event=>event.type==='case_completed'&&(event.data as any)?.caseId===caseId);
          const caseEvents=caseStart>=0&&caseEnd>=caseStart?events.slice(caseStart,caseEnd+1):[],timed=attemptRecord(job.target,device,report,attempt,caseEvents,artifacts);
          const caseTimes=caseEvents.length?{startedAt:caseEvents[0]!.at,endedAt:caseEvents.at(-1)!.at,durationMs:Date.parse(caseEvents.at(-1)!.at)-Date.parse(caseEvents[0]!.at)}:{startedAt:undefined,endedAt:undefined,durationMs:undefined};
          tests.get(caseId)!.attempts.push({...record,...caseTimes,model:caseEvents.length?timed.model:unknownModel(),verdict:!result?'inconclusive':result.verdict==='passed'&&infrastructureFailed?'inconclusive':result.verdict,status:result?.status??'blocked',checks:result?.checks??[],outcome:result?.outcome,codeCleanup:result?.codeCleanup,error:result?.error??record.error??(!result?'Runner returned no result for the selected case':attempt.cleanup?.status!=='complete'?attempt.cleanup?.reason:undefined)});
        }
        if(signal?.aborted||attempt.cleanup?.status!=='complete'||report.caseResults.some(r=>r.outcome==='action_unknown'||r.codeCleanup==='failed'||r.codeCleanup==='unknown')||report.verdict!=='failed')break;
        const retryIds=new Set(report.caseResults.filter(r=>r.verdict==='failed'&&retry<(byId.get(r.caseId)!.testCase.execution?.retries??config.retries)).map(r=>r.caseId));
        const include=(id:string)=>{for(const dep of byId.get(id)!.testCase.dependsOn)if(!retryIds.has(dep)){retryIds.add(dep);include(dep);}};
        let expanded=true;while(expanded){const size=retryIds.size;for(const id of [...retryIds]){include(id);const group=byId.get(id)!.testCase.execution?.serialGroup;if(group)for(const c of job.cases)if(c.execution?.serialGroup===group)retryIds.add(c.id);}for(const c of job.cases)if(report.caseResults.some(r=>r.caseId===c.id&&r.status==='blocked')&&c.dependsOn.some(dep=>retryIds.has(dep)))retryIds.add(c.id);expanded=retryIds.size!==size;}
        selectedIds=job.cases.filter(c=>retryIds.has(c.id)).map(c=>c.id);if(!selectedIds.length)break;
      }
    }catch(error){recordFailure(error);}
    finally{try{await worker?.close();}catch(error){recordFailure(error,true);}try{await reservation?.releaseUnclaimed();}catch(error){recordFailure(error,true);}}
  };
  await Promise.allSettled(Array.from({length:Math.min(config.workers,jobs.length)},async()=>{while(cursor<jobs.length&&!signal?.aborted&&(!config.maxFailures||failures<config.maxFailures)){const job=jobs[cursor++];if(job){await runJob(job);failures+=finalSuiteAttempts(job.cases.map(c=>({attempts:tests.get(c.id)!.attempts.filter(a=>a.target===job.target.name)}))).filter(a=>a.verdict==='failed').length;}}}));
  for(const job of jobs.slice(cursor))for(const c of job.cases)tests.get(c.id)!.attempts.push({target:job.target.name,platform:job.target.project.platform,deviceId:job.target.device.id??'unallocated',verdict:'blocked',status:'blocked',cleanup:'not_required',model:noModel(),checks:[],artifacts:[],error:signal?.aborted?'Suite cancelled before scheduling':'Suite maxFailures threshold reached before scheduling'});
  const testList=[...tests.values()],attempts=finalSuiteAttempts(testList),summary={total:attempts.length,passed:attempts.filter(a=>a.verdict==='passed').length,failed:attempts.filter(a=>a.verdict==='failed').length,inconclusive:attempts.filter(a=>!['passed','failed','skipped'].includes(a.verdict)).length,skipped:attempts.filter(a=>a.verdict==='skipped').length};
  const status=summary.failed?'failed':summary.inconclusive||!summary.total?'inconclusive':summary.skipped===summary.total?'skipped':'passed';
  const report=SuiteReportSchema.parse({schemaVersion:'vilox-suite-report-1',sourceHash:bundle.hash,runner:{name:'vilox',version:wrightVersion},startedAt,finishedAt:new Date().toISOString(),status,exitCode:status==='passed'||status==='skipped'?0:status==='failed'?1:2,tests:testList,summary});
  return{report,written:await writeReports(report,config.reporters,path.resolve(root,config.outputDir),{root,bundle}),text:reportText(report)};
}
