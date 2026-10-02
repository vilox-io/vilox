import {randomBytes,timingSafeEqual} from 'node:crypto';
import {readFile,lstat,realpath} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {z} from 'zod';
import {requireOops} from '@vela/cli/oops';
import {Store,id,digest,bytesHash} from './store.js';
import {repairSource} from './repair-source.js';
import {OopsHandoff} from './oops-handoff.js';
import {verifyExecution} from './execution-package.js';
import {missionReview} from './mission-review.js';
import {readBuildSelection} from './app-build-binding.js';
import {validatedAppBuild} from './app-builds.js';
import {RegressionDevicesSchema} from './regression-devices.js';
import type {Project,RunRecord} from './contracts.js';
import type {Mission} from './mission-contract.js';
import type {TestWork} from './test-work.js';

const key=z.string().regex(/^[a-zA-Z0-9_-]+$/),sha=z.string().regex(/^[a-f0-9]{64}$/);
const ref=z.object({path:z.string(),sha256:sha}).strict();
const owned={repairId:key,repairClaimToken:z.string().min(32)};
export const RepairRequest=z.discriminatedUnion('operation',[
 z.object({operation:z.literal('prepare'),workId:key,referenceMissionId:key,authorizeSourceEdits:z.literal(true)}).strict(),
 z.object({operation:z.literal('get'),repairId:key}).strict(),
 z.object({operation:z.literal('record'),...owned,handoff:ref}).strict(),
 z.object({operation:z.literal('verify'),...owned,candidateBuildId:key,buildEvidence:ref,devices:RegressionDevicesSchema,authorizeInstallAndRun:z.literal(true),allowAccountActions:z.boolean().default(false)}).strict(),
]);
const reportSchema=z.object({
 schema:z.literal('vela-repair-report-v1'),repairId:key,ownerSkill:z.literal('ad-cyborg-fix-bug'),oopsVersion:z.string().min(1),
 beforeFingerprint:sha,afterFingerprint:sha,outcome:z.enum(['repaired','blocked','not-applicable']),
 evidenceState:z.enum(['runtime-reproduced','evidence-established','not-reproduced']),
 repairClassification:z.enum(['root-cause-fix','race-mitigation','observability-only','cause-not-established']),
 summary:z.string().min(1).max(8000),checks:z.array(z.string().min(1)).max(100),limitations:z.array(z.string()).max(100),
 review:z.object({reviewer:z.string().min(1),diffSha256:sha,result:z.enum(['passed','changes-required'])}).strict().optional(),
}).strict();
const buildEvidenceSchema=z.object({schema:z.literal('vela-repair-build-v1'),repairId:key,sourceFingerprint:sha,candidateBuildId:key,candidateHash:sha,
 // The host owns build execution/readback. A supplied receipt is an attestation,
 // not cryptographic proof that an APK was compiled from this source.
 producer:z.string().min(1),buildReference:z.string().min(1),sourceEvidence:ref,
}).strict();
type Source=Awaited<ReturnType<typeof repairSource>>;
interface Repair {
 id:string;workId:string;referenceMissionId:string;projectId:string;createdAt:string;tokenHash:string;
 input:{artifact_id:string;content:{ref:string;sha256:string}};before:Source;referenceHash:string;
 oops:Awaited<ReturnType<typeof requireOops>>;state:'prepared'|'recorded'|'blocked'|'dispatched';
 after?:Source;report?:z.infer<typeof reportSchema>;handoffHash?:string;regressionWorkId?:string;regressionRunId?:string;
 candidateBuildId?:string;candidateHash?:string;buildEvidenceHash?:string;dispatchError?:string;
}
async function artifactBytes(value:z.infer<typeof ref>){
 if(!path.isAbsolute(value.path))throw Error('Artifact reference must be an absolute local path');
 const info=await lstat(value.path);if(!info.isFile()||info.size>1024*1024)throw Error('Artifact must be a regular file of at most 1 MiB');
 const bytes=await readFile(value.path);if(bytesHash(bytes)!==value.sha256)throw Error('Artifact digest mismatch');
 return bytes;
}

async function artifact(value:z.infer<typeof ref>){return JSON.parse((await artifactBytes(value)).toString('utf8'));}

/** Repair handoffs belong to the current coding host. This class never edits
 * source, launches a model, or extends a verification task's permissions. */
export class RepairWorks {
 private active=new Set<string>();
 private pending=new Set<Promise<unknown>>();private stopping=false;
 constructor(private store:Store,private regress:(input:any,workId:string,versionRunId:string)=>Promise<any>,private getWork:(id:string)=>Promise<any>,
  private dependencies={oops:requireOops,build:validatedAppBuild}){}
 private async reference(workId:string,missionId:string){
  const work=await this.store.get<TestWork>('test-works',workId),allowed=new Set(work.entries.filter(e=>e.kind==='mission').map(e=>e.id));
  for(const entry of work.entries.filter(e=>e.kind==='regression'))for(const key of (await this.store.get<any>('version-runs',entry.id)).missionIds??[])allowed.add(key);
  if(!allowed.has(missionId))throw Error('Repair reference does not belong to this work');
  const mission=await this.store.get<Mission>('missions',missionId),project=await this.store.get<Project>('projects',work.projectId);
  if(mission.projectId!==project.id||['running','waiting_device'].includes(mission.status)||!mission.executionPackageId)throw Error('Repair needs a settled reference with frozen checks');
  const pkg=await verifyExecution(this.store,mission.executionPackageId,project);
  const runs=await Promise.all(mission.runIds.map(key=>this.store.get<RunRecord>('runs',key)));
  if(runs.some(run=>run.status==='running'||run.cleanup?.status!=='complete'))throw Error('Reference execution cleanup must be confirmed before repair');
  const contracts=[];
  for(const run of runs){
   const contract=await this.store.get<any>(`runs/${run.id}`,'contract'),testCase=pkg.suite.cases.find(c=>c.id===contract.case?.id);
   if(run.projectId!==project.id||run.suiteId!==pkg.suite.id||digest(contract)!==run.contractHash||!testCase||digest(contract.case)!==digest(testCase))throw Error('Failed run contract does not match the frozen reference');
   contracts.push({runId:run.id,hash:digest(contract)});
  }
  const review=await missionReview(this.store,mission.id);
  if(!review.counts.failed)throw Error('No established failed checkpoint in the selected reference');
  const reference={workId,missionId,projectId:project.id,appId:project.appId,platform:project.platform,executionPackageId:pkg.id,executionHash:pkg.hash,missionHash:digest(mission),runs:runs.map(run=>({id:run.id,hash:digest(run)})),contracts};
  if(!project.repositoryPath)throw Error('Configure the exact source repository before repair');
  return{project,mission,reference,hash:digest(reference)};
 }
 stopAdmission(){this.stopping=true;}
 async close(){this.stopAdmission();await Promise.allSettled([...this.pending]);}
 handle(input:unknown){
  if(this.stopping)return Promise.reject(Error('Repair service is closing'));
  const pending=this.handleOwned(input);this.pending.add(pending);
  void pending.then(()=>this.pending.delete(pending),()=>this.pending.delete(pending));return pending;
 }
 private async handleOwned(input:unknown){
  const v=RepairRequest.parse(input);
  if(v.operation==='prepare'){
   const {project,reference,hash}=await this.reference(v.workId,v.referenceMissionId),oops=await this.dependencies.oops(),before=await repairSource(project.repositoryPath!);
   const repairId=id('repair'),token=randomBytes(32).toString('base64url');
   if(this.store.root===before.root||this.store.root.startsWith(before.root+path.sep))throw Error('Keep the Vela workspace outside the repair source checkout');
   const body={repairId,reference,source:before,authorization:{sourceEdits:true,executor:'current-host',gitDelivery:false,installation:false},oops};
   await this.store.put('repair-inputs',repairId,body,true);
   const file=this.store.file('repair-inputs',repairId+'.json');
   const repair:Repair={id:repairId,workId:v.workId,referenceMissionId:v.referenceMissionId,projectId:project.id,createdAt:new Date().toISOString(),tokenHash:bytesHash(Buffer.from(token)),input:{artifact_id:repairId,content:{ref:file,sha256:bytesHash(await readFile(file))}},before,referenceHash:hash,oops,state:'prepared'};
   await this.store.put('work-repairs',repairId,repair,true);
   return{...await this.get(repairId),repairClaimToken:token,contracts:{report:z.toJSONSchema(reportSchema),buildEvidence:z.toJSONSchema(buildEvidenceSchema)},dispatch:{host:'current',skill:'ad-cyborg-oops:ad-cyborg-fix-bug',stages:['diagnose','repair','verify'],instructions:'Load the exact installed OOPS fix-bug SKILL.md and its selected workflow; follow it in this coding conversation. Preserve user authorization and source scope. Do not launch another executor, change fixed expectations or use test claims to edit source. After causal diagnosis and the required final diff review, write the digest-bound repair report and OOPS Artifact Handoff, then record it. A blocked or non-product diagnosis is a valid terminal report. See docs/OOPS_REPAIR.md for the report contract.'}};
  }
  if(v.operation==='get')return this.get(v.repairId);
  if(this.active.has(v.repairId))throw Error('Repair handoff is already being updated');
  this.active.add(v.repairId);
  try{
   const repair=await this.store.get<Repair>('work-repairs',v.repairId),actual=Buffer.from(bytesHash(Buffer.from(v.repairClaimToken)),'hex'),expected=Buffer.from(repair.tokenHash,'hex');
   if(actual.length!==expected.length||!timingSafeEqual(actual,expected))throw Error('Invalid repair claim token');
   const current=await this.reference(repair.workId,repair.referenceMissionId);
   if(current.hash!==repair.referenceHash||await realpath(current.project.repositoryPath!)!==repair.before.root)throw Error('Repair reference or source repository changed');
   if(v.operation==='record'){
    if(repair.state!=='prepared')throw Error('Repair report is already recorded; use the original record');
    const handoff=OopsHandoff.parse(await artifact(v.handoff)),after=await repairSource(repair.before.root);
    if(handoff.producer.stage!=='fix-bug'||handoff.decision.semantic_scope!=='fix-bug/repair'||!['approved','not-required'].includes(handoff.decision.state)||!handoff.input_refs.some(r=>r.artifact_id===repair.id&&r.content_sha256===repair.input.content.sha256)||!handoff.platform_scope.includes(current.project.platform))throw Error('OOPS repair handoff scope or input binding mismatch');
    const report=reportSchema.parse(await artifact({path:handoff.content.ref,sha256:sha.parse(handoff.content.sha256)}));
    if(report.repairId!==repair.id||report.oopsVersion!==repair.oops.version||report.beforeFingerprint!==repair.before.fingerprint||report.afterFingerprint!==after.fingerprint)throw Error('Repair report source binding mismatch');
    if(report.outcome==='repaired'&&(report.evidenceState==='not-reproduced'||report.repairClassification==='cause-not-established'||!report.checks.length||report.review?.result!=='passed'||report.review.diffSha256!==after.diffSha256||after.fingerprint===repair.before.fingerprint))throw Error('Repair requires established cause, changed source, checks and final diff review');
    repair.after=after;repair.report=report;repair.handoffHash=v.handoff.sha256;repair.state=report.outcome==='repaired'?'recorded':'blocked';
    try{await this.store.put('repair-reports',repair.id,{handoff,report},true);}catch(error:any){if(error.code!=='EEXIST'||digest(await this.store.get('repair-reports',repair.id))!==digest({handoff,report}))throw error;}
    await this.store.put('work-repairs',repair.id,repair);
    return this.get(repair.id);
   }
   if(repair.state==='dispatched')return this.get(repair.id); // Never repeat an uncertain installation/run.
   if(repair.state!=='recorded'||!repair.after)throw Error('Record the reviewed repair before regression');
   if((await repairSource(repair.before.root)).fingerprint!==repair.after.fingerprint)throw Error('Source drift after repair; this report cannot verify another revision');
   const {build}=await this.dependencies.build(this.store,v.candidateBuildId,current.project),proof=buildEvidenceSchema.parse(await artifact(v.buildEvidence));
   if(proof.repairId!==repair.id||proof.sourceFingerprint!==repair.after.fingerprint||proof.candidateBuildId!==build.id||proof.candidateHash!==build.hash)throw Error('Build receipt does not bind this repair and candidate');
   await artifactBytes(proof.sourceEvidence);
   if(v.devices.some(device=>device.platform!==current.project.platform||device.status!=='device'))throw Error('Regression device project/platform mismatch');
   if((await repairSource(repair.before.root)).fingerprint!==repair.after.fingerprint)throw Error('Source drift during build validation');
   if(this.stopping)throw Error('Repair service is closing; regression was not dispatched');
   try{await this.store.put('repair-builds',repair.id,proof,true);}catch(error:any){if(error.code!=='EEXIST'||digest(await this.store.get('repair-builds',repair.id))!==digest(proof))throw error;}
   repair.state='dispatched';repair.regressionWorkId=id('work');repair.regressionRunId=id('versions');repair.candidateBuildId=build.id;repair.candidateHash=build.hash;repair.buildEvidenceHash=v.buildEvidence.sha256;
   await this.store.put('work-repairs',repair.id,repair);
   try{await this.regress({executionMode:'external',referenceMissionId:repair.referenceMissionId,candidateBuildId:build.id,devices:v.devices,allowAccountActions:v.allowAccountActions,authorizeTaskTools:true},repair.regressionWorkId,repair.regressionRunId);}
   catch(error){repair.dispatchError=error instanceof Error?error.message:String(error);await this.store.put('work-repairs',repair.id,repair);}
   return this.get(repair.id);
  }finally{this.active.delete(v.repairId);}
 }
 async get(key:string){
  const {tokenHash:_,...repair}=await this.store.get<Repair>('work-repairs',key);
  let regression:any;
  if(repair.regressionWorkId)try{regression=await this.getWork(repair.regressionWorkId);}catch(error:any){if(error.code!=='ENOENT')throw error;}
  let version:any;
  if(repair.regressionRunId)try{version=await this.store.get<any>('version-runs',repair.regressionRunId);}catch(error:any){if(error.code!=='ENOENT')throw error;}
  let verdict='not-verified';
  if(version){
   const reference=await this.reference(repair.workId,repair.referenceMissionId),selection=await readBuildSelection(this.store,version);
   if(version.id!==repair.regressionRunId||version.workId!==repair.regressionWorkId||version.projectId!==repair.projectId||version.referenceMissionId!==repair.referenceMissionId||version.candidateBuildId!==repair.candidateBuildId||selection.buildId!==repair.candidateBuildId||selection.buildBinding?.artifactSha256!==repair.candidateHash||reference.hash!==repair.referenceHash)throw Error('Repair regression identity or frozen reference changed');
   verdict=version.verdict==='passed'&&version.status!=='completed'?'not-verified':version.verdict;
   if(verdict==='passed'){
    if(!version.missionIds?.length||!version.rows?.length||version.gaps?.length||version.rows.some((row:any)=>row.status!=='passed'))throw Error('Repair regression has incomplete checkpoint evidence');
    for(const missionId of version.missionIds){
     const mission=await this.store.get<Mission>('missions',missionId);
     if(mission.projectId!==repair.projectId||mission.status!=='completed'||!mission.runIds.length)throw Error('Repair candidate mission is incomplete');
     for(const runId of mission.runIds){const run=await this.store.get<RunRecord>('runs',runId);if(run.projectId!==repair.projectId||run.cleanup?.status!=='complete'||run.status!=='completed'||run.verdict!=='passed')throw Error('Repair candidate evidence or cleanup is incomplete');}
    }
   }
  }
  const current=await repairSource(repair.before.root);
  const sourceMatches=!!repair.after&&current.fingerprint===repair.after.fingerprint;
  return{...repair,guidePath:fileURLToPath(new URL('../docs/OOPS_REPAIR.md',import.meta.url)),currentSource:current,artifactDirectory:this.store.file('repair-host',repair.id),sourceMatches,regression,version,buildProvenance:repair.buildEvidenceHash?'host-attested':'not-supplied',
   verification:repair.after&&!sourceMatches?'source-drift':verdict==='passed'?'runtime-passed-with-host-attested-build':verdict};
 }
}
