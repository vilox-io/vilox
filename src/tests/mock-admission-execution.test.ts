import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,mkdir,rm,writeFile,access} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {pathToFileURL} from 'node:url';
import {createHash} from 'node:crypto';
import type {Driver} from '@vilox/device/integration';
import {ProjectSchema,TestPlanner,TestRequestSchema,RunSpecSchema,RunAttemptSchema,TestReportSchema,ExecutionReceiptSchema,WrightCorePolicy,RunCoordinator,createScenario,RuleSchema,digest,verifyTestDefinition,MockAdmissionResultSchema,verifyMockAdmission,nativeSceneInputHash,executeSuite,type MockAdmissionResult,type TestPlan,type RunSpec} from '@vilox/wright';
import type {SuiteHost} from '../../packages/wright/dist/authoring/runner.js';
import {Store} from '../store.js';

const runtimeId='c'.repeat(64),appId='dev.vilox.admission';
const device={id:'admission-fixture',name:'Admission fixture',platform:'android' as const,kind:'simulator' as const,status:'device' as const};
async function fixture(work:(value:Awaited<ReturnType<typeof setup>>)=>Promise<void>,compiled=false,agent=false){const value=await setup(compiled,agent);try{await work(value);}finally{value.store.close();await rm(value.root,{recursive:true,force:true});}}
async function setup(compiled=false,agent=false){
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-admission-execution-')),store=new Store(root);await store.init();
 const project=ProjectSchema.parse({id:'project',name:'Admission execution',appId,platform:'android',updatedAt:new Date().toISOString(),...(compiled?{schemaPath:path.join(root,'frozen.pb'),schemaSnapshot:{reference:'fixture',hash:'b'.repeat(64),moduleCommits:{},failedModules:{}}}:{})});
 const plan=await new TestPlanner(new WrightCorePolicy()).plan(project,TestRequestSchema.parse({id:'request',projectId:project.id,title:'Bound execution',goal:'Observe',purpose:'probe',createdAt:new Date().toISOString(),cases:[{id:'case',title:'Observe',goal:'Observe',steps:[{id:'read',title:'Read',action:agent?{type:'agent',goal:'Observe the current App'}:{type:'observe',screenshot:false,tree:true}}],checks:[{id:'fg',kind:'foreground',description:'Exact App',expected:appId}]}]}));
 const scenario=createScenario(project.id,'Bound fixture',[RuleSchema.parse({id:'rule',host:'fixture.invalid',path:'/result',method:'GET',body:{value:'private_fixture_body'}})],[],['case']);
 const spec=RunSpecSchema.parse({id:'spec',projectId:project.id,planId:plan.id,caseIds:['case'],deviceId:device.id,appId,platform:'android',scenarioId:scenario.id,captureNetwork:true,caseTimeoutMs:3000,createdAt:new Date().toISOString()});
 return{root,store,project,plan,scenario,spec};
}
type Fixture=Awaited<ReturnType<typeof setup>>;
function signed(content:Record<string,unknown>):MockAdmissionResult{const {hash:_hash,...body}=content;return{...body,hash:digest(body)} as MockAdmissionResult;}
function admission(f:Fixture,patch:Partial<MockAdmissionResult>={}):MockAdmissionResult{
 return signed({protocolVersion:1,scope:'offline_mock_admission',id:'admission',planId:f.plan.id,definitionHash:verifyTestDefinition(f.plan),caseIds:['case'],scenarioId:f.scenario.id,scenarioHash:f.scenario.hash,runtimeId,status:'admitted',schemaMode:f.project.schemaSnapshot?'compiled':'not_required',...(f.project.schemaSnapshot?{schemaHash:f.project.schemaSnapshot.hash}:{}),sceneInputSha256:nativeSceneInputHash(f.scenario,'core'),nativeBinarySha256:'d'.repeat(64),profileId:'core',profileIdentityHash:'e'.repeat(64),startedAt:new Date().toISOString(),finishedAt:new Date().toISOString(),durationMs:1,issues:[],cleanup:{status:'complete'},receipt:{sceneHashNamespace:'vilox.native.scene-input.sha256.v1',profileHashNamespace:'vilox.native.profile.sha256.v1',nativeBinaryHashNamespace:'vilox.native.executable-file.sha256.v1',rules:[{index:0,responseEncoding:'native_encoded',upstreamPatchValidation:'not_applicable'}],runtimePreparationRequired:true,businessAcceptance:'not_evaluated'},...patch});
}
const ref=(result:MockAdmissionResult)=>({id:result.id,hash:result.hash});
function guarded(f:Fixture,result?:MockAdmissionResult){
 let list=0,open=0,acquire=0;
 const forbidden=()=>{throw new Error('Device admission boundary crossed');};
 return{counts:()=>({list,open,acquire}),coordinator:new RunCoordinator(f.store,new WrightCorePolicy(),{environmentSignature:runtimeId,mockAdmission:result,deviceAllocator:{list:async()=>{list++;return forbidden();},open:()=>{open++;return forbidden();},acquire:async()=>{acquire++;return forbidden();}}})};
}
const refusals:Record<string,(f:Fixture,result:MockAdmissionResult)=>{result?:MockAdmissionResult;spec?:RunSpec}>={
 'missing proof':()=>({}),
 'missing reference':(_f,result)=>({result}),
 'changed result hash':(f,result)=>({result:{...result,hash:'a'.repeat(64)},spec:{...f.spec,mockAdmission:ref(result)}}),
 'rejected admission':(f,result)=>{const rejected=signed({...result,status:'rejected',receipt:undefined,issues:[{stage:'scene',code:'scene_rejected',correction:'private_fixture_body'}]});return{result:rejected,spec:{...f.spec,mockAdmission:ref(rejected)}};},
 'failed admission':(f,result)=>{const failed=signed({...result,status:'failed',receipt:undefined,issues:[{stage:'host',code:'spawn_failed',correction:'private_fixture_body'}]});return{result:failed,spec:{...f.spec,mockAdmission:ref(failed)}};},
 'unconfirmed cleanup':(f,result)=>{const changed=signed({...result,cleanup:{status:'pending',resourceId:'admission'}});return{result:changed,spec:{...f.spec,mockAdmission:ref(changed)}};},
 'old runtime':(f,result)=>{const changed=signed({...result,runtimeId:'a'.repeat(64)});return{result:changed,spec:{...f.spec,mockAdmission:ref(changed)}};},
 'wrong cases':(f,result)=>{const changed=signed({...result,caseIds:['other']});return{result:changed,spec:{...f.spec,mockAdmission:ref(changed)}};},
 'wrong plan':(f,result)=>{const changed=signed({...result,planId:'other'});return{result:changed,spec:{...f.spec,mockAdmission:ref(changed)}};},
 'wrong definition':(f,result)=>{const changed=signed({...result,definitionHash:'a'.repeat(64)});return{result:changed,spec:{...f.spec,mockAdmission:ref(changed)}};},
 'wrong Scenario':(f,result)=>{const changed=signed({...result,scenarioId:'other'});return{result:changed,spec:{...f.spec,mockAdmission:ref(changed)}};},
 'wrong Scenario hash':(f,result)=>{const changed=signed({...result,scenarioHash:'a'.repeat(64)});return{result:changed,spec:{...f.spec,mockAdmission:ref(changed)}};},
 'wrong Scene bytes':(f,result)=>{const changed=signed({...result,sceneInputSha256:f.scenario.hash});return{result:changed,spec:{...f.spec,mockAdmission:ref(changed)}};},
 'wrong profile':(f,result)=>{const changed=signed({...result,profileId:'other'});return{result:changed,spec:{...f.spec,mockAdmission:ref(changed)}};},
 'incomplete rule coverage':(f,result)=>{const changed=signed({...result,receipt:{...result.receipt!,rules:[]}});return{result:changed,spec:{...f.spec,mockAdmission:ref(changed)}};},
 'wrong reference id':(f,result)=>({result,spec:{...f.spec,mockAdmission:{...ref(result),id:'other'}}}),
 'wrong reference hash':(f,result)=>({result,spec:{...f.spec,mockAdmission:{...ref(result),hash:'a'.repeat(64)}}}),
};
for(const [name,prepare] of Object.entries(refusals))test('Scenario '+name+' refuses before any device calls',async()=>fixture(async f=>{
 const result=admission(f),changed=prepare(f,result),gate=guarded(f,changed.result),spec=changed.spec??f.spec;
 await assert.rejects(gate.coordinator.run(spec,f.project,f.plan,f.scenario),/admission/i);
 assert.deepEqual(gate.counts(),{list:0,open:0,acquire:0});assert.deepEqual(await f.store.list('run-attempts'),[]);
 assert.deepEqual(await f.store.get('run-specs',spec.id),{...spec,projectSnapshot:f.plan.projectSnapshot});
 const events=await f.store.events(spec.id);assert.equal(events.length,1);assert.equal(events[0]!.type,'mock_admission_rejected');assert.equal(JSON.stringify(events).includes('private_fixture_body'),false);
}));
test('Agent mode also rejects a Scenario without admission before discovery',async()=>fixture(async f=>{const gate=guarded(f);await assert.rejects(gate.coordinator.run(f.spec,f.project,f.plan,f.scenario),/missing_admission/);assert.deepEqual(gate.counts(),{list:0,open:0,acquire:0});},false,true));
test('compiled graph mismatch and missing host runtime refuse before discovery',async()=>fixture(async f=>{
 const original=admission(f),changed=signed({...original,schemaHash:'a'.repeat(64)}),gate=guarded(f,changed);
 await assert.rejects(gate.coordinator.run({...f.spec,mockAdmission:ref(changed)},f.project,f.plan,f.scenario),/schema_binding_mismatch/);assert.deepEqual(gate.counts(),{list:0,open:0,acquire:0});
 let lists=0;const noRuntime=new RunCoordinator(f.store,new WrightCorePolicy(),{mockAdmission:original,deviceAllocator:{list:async()=>{lists++;return[device];},open:()=>{throw Error('No open');},acquire:async()=>{throw Error('No acquire');}}});
 await assert.rejects(noRuntime.run({...f.spec,id:'no_runtime',mockAdmission:ref(original)},f.project,f.plan,f.scenario),/runtime_binding_mismatch/);assert.equal(lists,0);
},true));
test('a non-Scenario run cannot attach an unsolicited Mock receipt',async()=>fixture(async f=>{
 const result=admission(f),gate=guarded(f,result),spec={...f.spec,scenarioId:undefined,captureNetwork:false,mockAdmission:ref(result)};
 await assert.rejects(gate.coordinator.run(spec,f.project,f.plan),/unexpected_admission/);assert.deepEqual(gate.counts(),{list:0,open:0,acquire:0});
}));
test('native Scene input hash uses complete compact wire bytes and cannot replace Scenario.hash',async()=>fixture(async f=>{
 const expected=createHash('sha256').update(JSON.stringify({id:f.scenario.id,profileId:'core',rules:f.scenario.rules,strictHosts:f.scenario.strictHosts})).digest('hex');
 assert.equal(nativeSceneInputHash(f.scenario,'core'),expected);assert.notEqual(expected,f.scenario.hash);
 const result=admission(f);assert.equal(verifyMockAdmission(result,{...f,caseIds:['case'],runtimeId}).hash,result.hash);
 assert.throws(()=>MockAdmissionResultSchema.parse(signed({...result,schemaHash:'a'.repeat(64)})),/schema mode/);
 assert.throws(()=>MockAdmissionResultSchema.parse(signed({...result,schemaMode:'compiled'})),/schema mode/);
}));
test('admitted reference survives spec, attempt events and execution receipt while live preparation still runs',async()=>fixture(async f=>{
 const result=admission(f),reference=ref(result);let lists=0,opens=0,acquires=0,prepares=0,networkStarts=0,reads=0;
 const driver={device,prepare:async()=>{prepares++;},launch:async()=>{},observe:async()=>({id:'obs_'+(++reads),deviceId:device.id,appId,at:new Date().toISOString(),width:100,height:200,tree:'{}',treeComplete:true,treeScope:'all-unfiltered-windows',elements:[]}),act:async()=>{throw Error('No input');},close:async()=>{},createRecording:()=>{throw Error('No recording');}} as Driver;
 const coordinator=new RunCoordinator(f.store,new WrightCorePolicy(),{environmentSignature:runtimeId,mockAdmission:result,deviceAllocator:{list:async()=>{lists++;return[device];},open:()=>{opens++;return driver;},acquire:async()=>{acquires++;return async()=>{};}},trafficFactory:()=>({start:async()=>{networkStarts++;},snapshot:async()=>({flows:[],inflight:0,droppedFlows:0,observedRequestsComplete:true}),close:async()=>{},receipt:()=>({runtimePreparationRequired:true})})});
 const report=await coordinator.run({...f.spec,mockAdmission:reference},f.project,f.plan,f.scenario);assert.equal(report.verdict,'passed');assert.equal(report.acceptance!.status,'not_business');
 assert.deepEqual({lists,opens,acquires,prepares},{lists:1,opens:1,acquires:1,prepares:1});assert.ok(networkStarts>=1);
 const stored=await f.store.get<RunSpec>('run-specs',f.spec.id),attempt=RunAttemptSchema.parse(await f.store.get('run-attempts',report.attemptId)),receipt=ExecutionReceiptSchema.parse(await f.store.get('execution-receipts',report.executionReceiptId!));
 assert.deepEqual(stored.mockAdmission,reference);assert.deepEqual(attempt.mockAdmission,reference);assert.deepEqual(receipt.mockAdmission,reference);assert.equal(receipt.hostRuntime,runtimeId);
 const events=await f.store.events(attempt.id);for(const kind of ['attempt_started','mock_admission_verified','execution_bound'])assert.deepEqual((events.find(event=>event.type===kind)?.data as any)?.mockAdmission,reference);
}));

async function suiteFixture(work:(value:{root:string;config:string;body:string})=>Promise<void>){
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-code-admission-')),config=path.join(root,'vilox.config.mjs'),body=path.join(root,'body-ran'),api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;
 try{await mkdir(path.join(root,'tests'));await writeFile(config,'export default '+JSON.stringify({targets:[{name:'fixture',project:{id:'project',name:'Fixture',appId,platform:'android'},scenarioId:'scene',captureNetwork:true}],retries:1,reporters:[],outputDir:'results'}));
 await writeFile(path.join(root,'tests/admission.vilox.mjs'),`import {test} from ${JSON.stringify(api)};import {writeFile} from 'node:fs/promises';test('Admitted source',async()=>{await writeFile(${JSON.stringify(body)},'ran');});`);
 await work({root,config,body});
 }finally{await rm(root,{recursive:true,force:true});}
}
function suiteAdmission(request:{planId:string;scenarioId:string;caseIds?:string[]},id='suite_admission'):MockAdmissionResult{
 return signed({protocolVersion:1,scope:'offline_mock_admission',id,planId:request.planId,definitionHash:'a'.repeat(64),caseIds:request.caseIds,scenarioId:request.scenarioId,scenarioHash:'b'.repeat(64),runtimeId,status:'admitted',schemaMode:'not_required',sceneInputSha256:'c'.repeat(64),nativeBinarySha256:'d'.repeat(64),profileId:'core',profileIdentityHash:'e'.repeat(64),startedAt:new Date().toISOString(),finishedAt:new Date().toISOString(),durationMs:1,issues:[],cleanup:{status:'complete'},receipt:{sceneHashNamespace:'vilox.native.scene-input.sha256.v1',profileHashNamespace:'vilox.native.profile.sha256.v1',nativeBinaryHashNamespace:'vilox.native.executable-file.sha256.v1',rules:[],runtimePreparationRequired:true,businessAcceptance:'not_evaluated'}});
}
for(const mode of ['missing','rejected','wrong_plan','wrong_scenario','wrong_cases','cancelled'] as const)test('code-suite '+mode+' admission creates zero reservation or execution worker',async()=>suiteFixture(async f=>{
 let reservations=0,executions=0,admissions=0;const controller=new AbortController();
 const host:SuiteHost={call:async<T>(method:string)=>{assert.equal(method,'plan.create');return{id:'suite_plan'} as T;},allocate:async()=>{reservations++;throw Error('No reservation');},executeCode:async()=>{executions++;throw Error('No worker');}};
 if(mode!=='missing')host.admitMock=async(request,signal)=>{admissions++;assert.equal(signal,controller.signal);signal.throwIfAborted();let result=suiteAdmission(request);if(mode==='rejected')result=signed({...result,status:'rejected',receipt:undefined,issues:[{stage:'scene',code:'scene_rejected',correction:'Correct fixture'}]});if(mode==='wrong_plan')result=signed({...result,planId:'another_plan'});if(mode==='wrong_scenario')result=signed({...result,scenarioId:'another_scene'});if(mode==='wrong_cases')result=signed({...result,caseIds:['another_case']});if(mode==='cancelled')controller.abort();return result;};
 const output=await executeSuite(host,f.config,{},controller.signal);assert.equal(output.report.status,'inconclusive');assert.deepEqual({reservations,executions,admissions},{reservations:0,executions:0,admissions:mode==='missing'?0:1});await assert.rejects(access(f.body));
}));
test('code-suite retry consumes a new exact admission before each reservation and passes its id',async()=>suiteFixture(async f=>{
 const sequence:string[]=[],selected:string[][]=[];let execution=0;
 const host:SuiteHost={
  admitMock:async(request,signal)=>{signal.throwIfAborted();const id='suite_admission_'+(selected.length+1);sequence.push('admit:'+id);selected.push([...request.caseIds!]);return suiteAdmission(request,id);},
  allocate:async(_criteria,signal)=>{signal.throwIfAborted();sequence.push('reserve');return{device,releaseUnclaimed:async()=>{sequence.push('release');}} as any;},
  executeCode:async(input:any,_execute,signal)=>{signal.throwIfAborted();execution++;assert.equal(input.mockAdmissionId,'suite_admission_'+execution);assert.deepEqual(input.caseIds,selected[execution-1]);sequence.push('execute:'+input.mockAdmissionId);const verdict=execution===1?'failed':'passed';return TestReportSchema.parse({id:'report_'+execution,attemptId:'attempt_'+execution,projectId:'project',planId:'suite_plan',verdict,caseResults:input.caseIds.map((caseId:string)=>({caseId,scenarioId:'scene',status:'completed',verdict,checks:[],codeCleanup:'complete'})),evidenceBundleId:'evidence_'+execution,summary:{total:input.caseIds.length,passed:verdict==='passed'?input.caseIds.length:0,failed:verdict==='failed'?input.caseIds.length:0,blocked:0,inconclusive:0},createdAt:new Date().toISOString()});},
  call:async<T>(method:string,input:any)=>{if(method==='plan.create')return{id:'suite_plan'} as T;if(method==='run.get')return{id:input.id,status:'completed',cleanup:{status:'complete'},startedAt:new Date().toISOString(),endedAt:new Date().toISOString()} as T;if(method==='run.events')return[] as T;if(method==='evidence.get')return{artifacts:[]} as T;throw Error('Unexpected suite read');},
 };
 const output=await executeSuite(host,f.config);assert.equal(output.report.status,'passed');assert.equal(execution,2);assert.deepEqual(selected[0],selected[1]);assert.deepEqual(sequence,['admit:suite_admission_1','reserve','execute:suite_admission_1','release','admit:suite_admission_2','reserve','execute:suite_admission_2','release']);await assert.rejects(access(f.body));
}));
