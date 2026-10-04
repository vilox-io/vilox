import {readdir} from 'node:fs/promises';
import path from 'node:path';
import {pathToFileURL} from 'node:url';
import type {Device,TestCase,TestReport} from '../contracts.js';
import {digest} from '../identity.js';
import {collectCases,listDefinitions,resetTests} from './dsl.js';
import {loadConfig,type VelaConfig} from './config.js';
import {SuiteReportSchema,finalSuiteAttempts,reportText,writeReports,type SuiteAttempt,type SuiteReport} from './report.js';

export interface VelaConnection {call<T=unknown>(method:string,input?:unknown):Promise<T>}
export interface RunSelection {grep?:string;tags?:string[];shard?:{index:number;total:number};variables?:Record<string,string>}
export interface RunOutput {report:SuiteReport;written:string[];text:string}
const extensions=new Set(['.ts','.js','.mjs']);
async function files(root:string,patterns:string[],base=root){const result:string[]=[];for(const entry of await readdir(root,{withFileTypes:true}).catch(()=>[])){const full=path.join(root,entry.name);if(entry.isDirectory())result.push(...await files(full,patterns,base));else{const relative=path.relative(base,full).split(path.sep).join('/');if(extensions.has(path.extname(entry.name))&&patterns.some(pattern=>path.matchesGlob(relative,pattern)))result.push(full);}}return result.sort();}
function selected(cases:TestCase[],selection:RunSelection){const selectedIds=new Set(cases.filter(testCase=>{
  if(selection.grep&&!new RegExp(selection.grep,'i').test(testCase.title+' '+testCase.goal))return false;
  if(selection.tags?.length&&!selection.tags.every(tag=>testCase.tags.includes(tag)))return false;
  if(selection.shard&&parseInt(digest(testCase.id).slice(0,8),16)%selection.shard.total!==selection.shard.index-1)return false;
  return true;
}).map(testCase=>testCase.id)),byId=new Map(cases.map(testCase=>[testCase.id,testCase]));
 const include=(id:string)=>{const testCase=byId.get(id);if(!testCase)throw new Error(`Selected test depends on unknown case ${id}`);for(const dependency of testCase.dependsOn)if(!selectedIds.has(dependency)){selectedIds.add(dependency);include(dependency);}};
 for(const id of [...selectedIds])include(id);return cases.filter(testCase=>selectedIds.has(testCase.id));}
async function importTests(testFiles:string[]){resetTests();for(const file of testFiles)await import(pathToFileURL(file).href+`?vela=${Date.now()}-${Math.random()}`);}
function resolveDevice(devices:Device[],target:VelaConfig['targets'][number]){const matches=devices.filter(device=>device.status==='device'&&device.platform===target.project.platform&&(!target.device.id||device.id===target.device.id)&&(!target.device.kind||device.kind===target.device.kind)&&(!target.device.name||device.name.includes(target.device.name)));if(!matches.length)throw new Error(`No ready ${target.project.platform} device matches target ${target.name}`);if(matches.length>1)throw new Error(`Target ${target.name} matches multiple ready devices; set device.id: ${matches.map(device=>device.id).join(', ')}`);return matches[0]!;}
function attemptRecord(target:VelaConfig['targets'][number],device:Device,report:TestReport,attempt:any,evidence:any,events:any[],artifacts:any[]):SuiteAttempt{const completed=events.filter(event=>event.type==='model_call_completed').map(event=>event.data??{}),finished=events.filter(event=>event.type==='model_call_completed'||event.type==='model_call_failed').map(event=>event.data??{}),appIdentity=events.findLast(event=>event.type==='app_identity')?.data;return{target:target.name,platform:device.platform,deviceId:device.id,deviceModel:device.model,osVersion:device.osVersion,reportId:report.id,attemptId:attempt.id,verdict:report.verdict,status:attempt.status,startedAt:attempt.startedAt,endedAt:attempt.endedAt,durationMs:attempt.endedAt?Date.parse(attempt.endedAt)-Date.parse(attempt.startedAt):undefined,cleanup:attempt.cleanup?.status??'unknown',model:{calls:events.filter(event=>event.type==='model_call_started').length,inputTokens:completed.reduce((sum,event)=>sum+Number(event.inputTokens??0),0),outputTokens:completed.reduce((sum,event)=>sum+Number(event.outputTokens??0),0),durationMs:finished.reduce((sum,event)=>sum+Number(event.durationMs??0),0)},appIdentity:appIdentity&&typeof appIdentity==='object'&&!Array.isArray(appIdentity)?appIdentity:undefined,checks:[],artifacts,error:attempt.error};}

export async function collectFromConfig(configFile:string,selection:RunSelection={}):Promise<{config:VelaConfig;root:string;cases:TestCase[];definitions:ReturnType<typeof listDefinitions>}>{const loaded=await loadConfig(configFile),testDir=path.resolve(loaded.root,loaded.config.testDir),testFiles=await files(testDir,loaded.config.testMatch);if(!testFiles.length)throw new Error(`No tests matching ${loaded.config.testMatch.join(', ')} found under ${testDir}`);await importTests(testFiles);const cases=selected(await collectCases({...loaded.config.variables,...selection.variables}),selection);if(!cases.length)throw new Error('No tests selected');return{config:loaded.config,root:loaded.root,cases,definitions:listDefinitions()};}

export async function runConfig(connection:VelaConnection,configFile:string,selection:RunSelection={}):Promise<RunOutput>{
  const startedAt=new Date().toISOString(),{config,root,cases,definitions}=await collectFromConfig(configFile,selection),devices=await connection.call<Device[]>('devices');
  const definitionById=new Map(definitions.map(definition=>[definition.id,definition])),tests=new Map(cases.map(testCase=>[testCase.id,{id:testCase.id,title:testCase.title,titlePath:definitionById.get(testCase.id)?.titlePath??[testCase.title],tags:testCase.tags,source:testCase.source,attempts:[]}])) as Map<string,any>;
  const jobs=config.targets.map(target=>({target,device:resolveDevice(devices,target)})),queues=new Map<string,Promise<void>>();let cursor=0;
  const runJob=async(job:typeof jobs[number])=>{const previous=queues.get(job.device.id)??Promise.resolve();let release!:()=>void;const own=new Promise<void>(resolve=>{release=resolve});queues.set(job.device.id,previous.then(()=>own));await previous;try{
    const platformCases=cases.filter(testCase=>!testCase.platform||testCase.platform===job.target.project.platform);if(!platformCases.length)return;const platformIds=new Set(platformCases.map(testCase=>testCase.id));for(const testCase of platformCases)for(const dependency of testCase.dependsOn)if(!platformIds.has(dependency))throw new Error(`Test ${testCase.id} depends on ${dependency}, which cannot run on ${job.target.project.platform}`);
    const plan:any=await connection.call('plan.create',{project:{...job.target.project,timeoutSeconds:Math.ceil(config.timeoutMs/1000)},request:{projectId:job.target.project.id,title:`${job.target.name} suite`,goal:'Execute collected Vela tests',constraints:[],sourceIds:[],cases:platformCases}});
    let selectedIds=platformCases.map(testCase=>testCase.id);
    for(let retry=0;retry<=config.retries;retry++){
      const report=await connection.call<TestReport>('run.execute',{planId:plan.id,deviceId:job.device.id,caseIds:selectedIds,scenarioId:job.target.scenarioId,captureNetwork:job.target.captureNetwork,captureVideo:job.target.captureVideo,restartApp:true});
      const attempt:any=await connection.call('run.get',{id:report.attemptId}),evidence:any=await connection.call('evidence.get',{id:report.evidenceBundleId}),events:any[]=await connection.call('run.events',{id:report.attemptId});
      const artifacts:any[]=evidence.artifacts.length?await connection.call('artifact.describe',{paths:evidence.artifacts}):[],record=attemptRecord(job.target,job.device,report,attempt,evidence,events,artifacts);
      for(const result of report.caseResults){const entry=tests.get(result.caseId);if(entry)entry.attempts.push({...record,verdict:result.verdict,status:result.status,checks:result.checks,error:result.error??record.error,outcome:result.outcome});}
      if(report.verdict==='passed'||report.caseResults.some(result=>result.outcome==='action_unknown'))break;
      const retryIds=new Set(report.caseResults.filter(result=>result.verdict!=='passed').map(result=>result.caseId));
      const byId=new Map(platformCases.map(testCase=>[testCase.id,testCase]));
      const includeDependencies=(caseId:string)=>{for(const dependency of byId.get(caseId)?.dependsOn??[])if(!retryIds.has(dependency)){retryIds.add(dependency);includeDependencies(dependency);}};
      for(const caseId of [...retryIds])includeDependencies(caseId);selectedIds=platformCases.filter(testCase=>retryIds.has(testCase.id)).map(testCase=>testCase.id);
      if(!selectedIds.length)break;
    }
  }finally{release();}};
  const workers=Array.from({length:Math.min(config.workers,jobs.length)},async()=>{while(cursor<jobs.length){const job=jobs[cursor++];if(job)await runJob(job);}});await Promise.all(workers);
  const testList=[...tests.values()],finalAttempts=finalSuiteAttempts(testList),summary={total:finalAttempts.length,passed:finalAttempts.filter(attempt=>attempt.verdict==='passed').length,failed:finalAttempts.filter(attempt=>attempt.verdict==='failed').length,inconclusive:finalAttempts.filter(attempt=>!['passed','failed'].includes(attempt.verdict)).length};const status=summary.failed?'failed':summary.inconclusive?'inconclusive':'passed',report=SuiteReportSchema.parse({schemaVersion:'vela-suite-report-1',runner:{name:'vela',version:'1.0.0'},startedAt,finishedAt:new Date().toISOString(),status,exitCode:status==='passed'?0:status==='failed'?1:2,tests:testList,summary}),outputDir=path.resolve(root,config.outputDir),written=await writeReports(report,config.reporters,outputDir);return{report,written,text:reportText(report)};
}
