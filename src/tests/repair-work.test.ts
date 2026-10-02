import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,mkdir,writeFile,readFile,rm} from 'node:fs/promises';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import path from 'node:path';
import os from 'node:os';
import {Store,bytesHash,digest} from '../store.js';
import {ProjectSchema,SuiteSchema} from '../contracts.js';
import {freezeExecution} from '../execution-package.js';
import {repairSource} from '../repair-source.js';
import {RepairWorks} from '../repair-work.js';
import {OopsHandoff} from '../oops-handoff.js';
import {taskMethods} from '../task-methods.js';

const exec=promisify(execFile),now=()=>new Date().toISOString();
async function fixture(){
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-repair-')),repo=path.join(root,'repo');await mkdir(repo);
 const git=(...args:string[])=>exec('git',['-C',repo,...args]);await git('init','--quiet');await writeFile(path.join(repo,'app.txt'),'old\n');await git('add','app.txt');await git('-c','user.name=Fixture','-c','user.email=fixture@example.invalid','commit','--quiet','-m','Fixture');
 const store=new Store(path.join(root,'home'));await store.init();
 const project=ProjectSchema.parse({id:'p',name:'Project',appId:'example.app',repositoryPath:repo});await store.put('projects','p',project);
 await store.put('sources','source',{hash:'source-hash',topics:[{id:'requirement',path:['Show result'],text:'Show result'}]});
 const suite=SuiteSchema.parse({id:'suite',projectId:'p',title:'Result',sourceName:'Request',sourceHash:'source-hash',createdAt:now(),coverage:[{sourceId:'requirement',caseIds:['case'],reason:'Required'}],cases:[{id:'case',title:'Result',goal:'Show result',sourceIds:['requirement'],steps:['Observe'],checks:[{id:'check',kind:'ui_text',description:'Result exists',expected:'result',target:'result',sourceIds:['requirement']}]}]});
 await store.put('suites','suite',suite);const pkg=await freezeExecution(store,project,'source',suite,[],false,false);
 const device={id:'fixture',kind:'simulator',platform:'android',status:'device',name:'Fixture'};
 const contract={project,case:suite.cases[0],checks:suite.cases[0]!.checks};
 await store.put('runs','run',{id:'run',projectId:'p',suiteId:'suite',device,contractHash:digest(contract),status:'completed',verdict:'failed',caseId:'case',cleanup:{status:'complete'},results:[{caseId:'case',scenarioId:null,status:'completed',verdict:'failed',checks:[{checkId:'check',verdict:'failed'}]}]});await store.put('runs/run','contract',contract);
 const mission={id:'mission',projectId:'p',sourceId:'source',status:'completed',stage:'report',request:'Show result',executionMode:'external',verdict:'failed',suiteId:'suite',executionSuiteId:'suite',executionPackageId:pkg.id,runIds:['run'],discoveryRunIds:[],taskIds:[],scenarioIds:[],gaps:[],captureNetwork:false,allowAccountActions:false};await store.put('missions','mission',mission);
 await store.put('test-works','work',{id:'work',projectId:'p',entries:[{kind:'mission',id:'mission'}]});
 const build={id:'candidate',projectId:'p',appId:'example.app',hash:'a'.repeat(64),name:'candidate.apk',versionCode:'2',versionName:'2',path:'/fixture/candidate.apk',createdAt:now()};
 let launches=0,failDispatch=false;const launched:any[]=[];const results=new Map<string,any>();
 const repairs=new RepairWorks(store,async(input,key,versionKey)=>{launches++;launched.push({input,key,versionKey});if(failDispatch)throw Error('Unknown dispatch outcome');
  const buildBinding={version:1,buildId:build.id,projectId:'p',appId:project.appId,platform:'android',artifactSha256:build.hash,receiptHash:'b'.repeat(64),versionCode:'2',versionName:'2',binary:{kind:'apk-sha256',sha256:build.hash}};
  await store.put('build-selections',versionKey,{buildId:build.id,buildBinding},true);
  await store.put('version-runs',versionKey,{id:versionKey,workId:key,projectId:'p',referenceMissionId:'mission',candidateBuildId:build.id,buildId:build.id,buildBinding,status:'running',verdict:'inconclusive',missionIds:[],rows:[],gaps:[]});
  const result={id:key,verdict:'running',status:'running'};results.set(key,result);return result;}
 ,async key=>{if(!results.has(key))throw Object.assign(Error('Missing'),{code:'ENOENT'});return results.get(key);},{oops:async()=>({host:'codex',pluginId:'ad-cyborg-oops@personal',version:'2.1.1'}),build:async()=>({build,platform:'android',binarySha256:build.hash,receiptHash:'b'.repeat(64)})});
 const json=async(name:string,value:any)=>{const file=path.join(root,name);await writeFile(file,JSON.stringify(value));return{path:file,sha256:bytesHash(await readFile(file))};};
 const prepare=()=>repairs.handle({operation:'prepare',workId:'work',referenceMissionId:'mission',authorizeSourceEdits:true});
 const report=async(prepared:any,outcome='repaired')=>{
  const after=await repairSource(repo),body={schema:'vela-repair-report-v1',repairId:prepared.id,ownerSkill:'ad-cyborg-fix-bug',oopsVersion:'2.1.1',beforeFingerprint:prepared.before.fingerprint,afterFingerprint:after.fingerprint,outcome,evidenceState:'evidence-established',repairClassification:'root-cause-fix',summary:'Fixture source repair',checks:['Focused check passed'],limitations:['Synthetic host, no model or device'],review:{reviewer:'fixture-parent',diffSha256:after.diffSha256,result:'passed'}};
  const content=await json('report.json',body),handoff={contract_type:'artifact-handoff',schema_version:1,artifact_id:'repair-report',artifact_kind:'patch',revision:1,content:{ref:content.path,sha256:content.sha256,media_type:'application/json'},producer:{task_id:'current',stage:'fix-bug',role:'current-host'},input_refs:[{artifact_id:prepared.id,content_sha256:prepared.input.content.sha256}],platform_scope:['android'],decision:{state:'not-required',content_sha256:content.sha256,semantic_scope:'fix-bug/repair'},created_at:now(),updated_at:now()};
  return{body,handoff,ref:await json('handoff.json',handoff)};
 };
 const recorded=async()=>{const prepared:any=await prepare();await writeFile(path.join(repo,'app.txt'),'fixed\n');const value=await report(prepared);await repairs.handle({operation:'record',repairId:prepared.id,repairClaimToken:prepared.repairClaimToken,handoff:value.ref});return prepared;};
 const verify=async(prepared:any)=>({operation:'verify',repairId:prepared.id,repairClaimToken:prepared.repairClaimToken,candidateBuildId:build.id,devices:[device],authorizeInstallAndRun:true,buildEvidence:await json('build.json',{schema:'vela-repair-build-v1',repairId:prepared.id,sourceFingerprint:(await repairSource(repo)).fingerprint,candidateBuildId:build.id,candidateHash:build.hash,producer:'fixture build host',buildReference:'fixture://build/1',sourceEvidence:await json('build-log.json',{source:'fixture',result:'success'})})});
 return{root,repo,store,repairs,prepare,report,recorded,verify,json,git,results,launched,get launches(){return launches},set failDispatch(v:boolean){failDispatch=v},async close(){await rm(root,{recursive:true,force:true});}};
}

test('current-host repair preserves failure/expectations and dispatches one external regression',async()=>{
 const f=await fixture();try{
  const before=digest(await f.store.get('missions','mission')),prepared=await f.recorded();assert.equal(prepared.dispatch.host,'current');assert.ok(prepared.repairClaimToken);assert.equal(prepared.tokenHash,undefined);
  const request=await f.verify(prepared),result:any=await f.repairs.handle(request);assert.equal(f.launches,1);assert.equal(result.buildProvenance,'host-attested');assert.equal(f.launched[0].input.executionMode,'external');assert.equal(f.launched[0].input.referenceMissionId,'mission');assert.equal(result.regressionWorkId,f.launched[0].key);
  await f.repairs.handle(request);assert.equal(f.launches,1);assert.equal(digest(await f.store.get('missions','mission')),before);
  f.results.set(result.regressionWorkId,{id:result.regressionWorkId,verdict:'passed'});
  assert.equal((await f.repairs.get(prepared.id)).verification,'inconclusive','a different latest work result cannot pass the pinned version');
  const version:any=await f.store.get('version-runs',result.regressionRunId);version.verdict='passed';version.status='completed';version.missionIds=['candidate-mission'];version.rows=[{status:'passed'}];
  await f.store.put('runs','candidate-run',{projectId:'p',status:'completed',verdict:'passed',cleanup:{status:'complete'}});await f.store.put('missions','candidate-mission',{projectId:'p',status:'completed',runIds:['candidate-run']});await f.store.put('version-runs',version.id,version);
  assert.equal((await f.repairs.get(prepared.id)).verification,'runtime-passed-with-host-attested-build');
  await f.store.put('version-runs',version.id,{...version,referenceMissionId:'unrelated'});await assert.rejects(f.repairs.get(prepared.id),/identity or frozen reference/);await f.store.put('version-runs',version.id,version);
  await writeFile(path.join(f.repo,'app.txt'),'later change\n');assert.equal((await f.repairs.get(prepared.id)).verification,'source-drift');
 }finally{await f.close();}
});
test('authorization, ownership and established failure are required; task claims cannot repair',async()=>{
 const f=await fixture();try{
  await assert.rejects(f.repairs.handle({operation:'prepare',workId:'work',referenceMissionId:'mission'}));
  await assert.rejects(f.repairs.handle({operation:'prepare',workId:'work',referenceMissionId:'foreign',authorizeSourceEdits:true}),/belong/);
  const prepared:any=await f.prepare();const value=await f.report(prepared);
  await assert.rejects(f.repairs.handle({operation:'record',repairId:prepared.id,repairClaimToken:'wrong'.repeat(12),handoff:value.ref}),/claim token/);
  for(const phase of ['analyze','plan','run','discover','variants'])assert.equal(taskMethods(phase).has('work.repair'),false);
  const run:any=await f.store.get('runs','run');run.verdict='passed';run.results[0].verdict='passed';run.results[0].checks[0].verdict='passed';await f.store.put('runs','run',run);await assert.rejects(f.prepare(),/failed checkpoint/);
 }finally{await f.close();}
});
test('standard OOPS handoff binds exact input and reviewed after-source; malformed claims are rejected',async()=>{
 const f=await fixture();try{
  const p:any=await f.prepare();await writeFile(path.join(f.repo,'app.txt'),'fixed\n');const value=await f.report(p);OopsHandoff.parse(value.handoff);
  const record=(handoff:any)=>f.repairs.handle({operation:'record',repairId:p.id,repairClaimToken:p.repairClaimToken,handoff});
  await assert.rejects(record({...value.ref,sha256:'0'.repeat(64)}),/digest/);
  const wrong=structuredClone(value.handoff);wrong.input_refs[0]!.content_sha256='0'.repeat(64);await assert.rejects(record(await f.json('wrong.json',wrong)),/scope or input/);
  const malformed:any=structuredClone(value.handoff);delete malformed.artifact_id;await assert.rejects(record(await f.json('malformed.json',malformed)));
  await writeFile(path.join(f.repo,'app.txt'),'concurrent edit\n');await assert.rejects(record(value.ref),/source binding/);
 }finally{await f.close();}
});
test('blocked diagnosis requires no fake edit and cannot trigger regression',async()=>{
 const f=await fixture();try{const p:any=await f.prepare(),value=await f.report(p,'not-applicable');const result:any=await f.repairs.handle({operation:'record',repairId:p.id,repairClaimToken:p.repairClaimToken,handoff:value.ref});assert.equal(result.state,'blocked');await assert.rejects(f.repairs.handle(await f.verify(p)),/reviewed repair/);assert.equal(f.launches,0);}finally{await f.close();}
});
test('source drift and candidate provenance mismatch prevent installation; unknown dispatch is not replayed',async()=>{
 const f=await fixture();try{const p=await f.recorded(),request=await f.verify(p);await writeFile(path.join(f.repo,'new.ts'),'unrelated change');await assert.rejects(f.repairs.handle(request),/Source drift/);await rm(path.join(f.repo,'new.ts'));
  const proof=JSON.parse(await readFile(request.buildEvidence.path,'utf8'));proof.candidateHash='0'.repeat(64);await assert.rejects(f.repairs.handle({...request,buildEvidence:await f.json('wrong-build.json',proof)}),/Build receipt/);assert.equal(f.launches,0);
  f.failDispatch=true;const result:any=await f.repairs.handle(request);assert.match(result.dispatchError,/Unknown/);assert.ok(result.regressionWorkId);await f.repairs.handle(request);assert.equal(f.launches,1);assert.equal((await f.repairs.get(p.id)).verification,'not-verified');
 }finally{await f.close();}
});
test('snapshot detects staged and untracked content, and rejects a repository subdirectory',async()=>{
 const f=await fixture();try{const a=await repairSource(f.repo);await writeFile(path.join(f.repo,'new.ts'),'one');const b=await repairSource(f.repo);await writeFile(path.join(f.repo,'new.ts'),'two');const c=await repairSource(f.repo);assert.notEqual(a.fingerprint,b.fingerprint);assert.notEqual(b.fingerprint,c.fingerprint);await f.git('add','new.ts');assert.notEqual(c.fingerprint,(await repairSource(f.repo)).fingerprint);await mkdir(path.join(f.repo,'sub'));await assert.rejects(repairSource(path.join(f.repo,'sub')),/exact Git/);}finally{await f.close();}
});
