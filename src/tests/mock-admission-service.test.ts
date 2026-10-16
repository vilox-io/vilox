import assert from 'node:assert/strict';
import test from 'node:test';
import {EventEmitter} from 'node:events';
import {PassThrough} from 'node:stream';
import {mkdtemp,mkdir,rm,writeFile,readFile,chmod,access} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import {pathToFileURL} from 'node:url';
import os from 'node:os';
import path from 'node:path';
import {ProjectSchema,TestPlanner,TestRequestSchema,WrightCorePolicy,RuleSchema,createScenario,MockAdmissionResultSchema,digest,toProjectInput,type MockAdmissionResult,type RunSpec,type RunAttempt,type TestPlan} from '@vilox/wright';
import type {NativeSpawn,Driver} from '@vilox/device/integration';
import {Store} from '../store.js';
import {Service} from '../service.js';

const appId='dev.vilox.serviceadmission';
const device={id:'service-admission-fixture',name:'Service admission fixture',platform:'android' as const,kind:'simulator' as const,status:'device' as const};
const sha=(bytes:Uint8Array|string)=>createHash('sha256').update(bytes).digest('hex');
type Mode='admitted'|'rejected'|'hang';
function deferred(){let resolve!:()=>void;const promise=new Promise<void>(done=>{resolve=done;});return{promise,resolve};}
type Controls={mode:(index:number)=>Mode;starts:number;sequence:string[];entered:ReturnType<typeof deferred>};
function nativeTransport(file:string,controls:Controls):NativeSpawn{return(_binary,args)=>{
 assert.deepEqual(args,['--validate-scene']);const ordinal=++controls.starts;controls.sequence.push('native_spawn');
 const child=new EventEmitter() as any;Object.assign(child,{pid:undefined,exitCode:null,signalCode:null,stdin:new PassThrough(),stdout:new PassThrough(),stderr:new PassThrough()});let finished=false;
 const finish=(code:number|null=0,signal:NodeJS.Signals|null=null)=>{if(finished)return;finished=true;child.exitCode=code;child.signalCode=signal;controls.sequence.push('native_close');child.emit('close',code,signal);};
 child.kill=(signal:NodeJS.Signals)=>{queueMicrotask(()=>finish(null,signal));return true;};queueMicrotask(()=>child.emit('spawn'));
 const chunks:Buffer[]=[];child.stdin.on('data',(chunk:Buffer)=>chunks.push(Buffer.from(chunk)));
 child.stdin.on('finish',()=>{void(async()=>{
  controls.entered.resolve();const mode=controls.mode(ordinal);if(mode==='hang')return;
  const input=JSON.parse(Buffer.concat(chunks).toString('utf8')),measured={schemaMode:input.compiledDescriptorPath?'compiled':'not_required',...(input.schemaHash?{schemaHash:input.schemaHash,descriptorBytesSha256:input.schemaHash}:{}),sceneInputSha256:input.sceneInputSha256,nativeBinarySha256:sha(await readFile(file)),profileId:input.scene.profileId,profileIdentityHash:'d'.repeat(64)};
  child.stdout.write(JSON.stringify({protocolVersion:1,status:mode,scope:'offline_mock_admission',measured,issues:mode==='rejected'?[{stage:'response_encoding',code:'scene_rejected',correction:'private_fixture_body'}]:[],receipt:mode==='rejected'?null:{...measured,sceneHashNamespace:'vilox.native.scene-input.sha256.v1',profileHashNamespace:'vilox.native.profile.sha256.v1',nativeBinaryHashNamespace:'vilox.native.executable-file.sha256.v1',rules:input.scene.rules.map((_:unknown,index:number)=>({index,responseEncoding:'native_encoded',upstreamPatchValidation:'not_applicable'})),runtimePreparationRequired:true,businessAcceptance:'not_evaluated'}}));finish(mode==='rejected'?1:0);
 })().catch(()=>finish(9));});return child;
};}
async function setup(options:{mode?:(index:number)=>Mode;ready?:boolean;binary?:string}={}){
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-service-admission-')),store=new Store(root);await store.init();
 const file=options.binary??path.join(root,'validator');if(!options.binary){await writeFile(file,'#!/bin/sh\nexit 0\n');await chmod(file,0o755);}
 const controls:Controls={mode:options.mode??(()=> 'admitted'),starts:0,sequence:[],entered:deferred()},calls={list:0,open:0,acquire:0,release:0,prepare:0};
 const project=ProjectSchema.parse({id:'service_fixture',name:'Service fixture',platform:'android',appId,updatedAt:new Date().toISOString()});
 const request=(title:string)=>TestRequestSchema.parse({id:'request',projectId:project.id,title,goal:'Observe',purpose:'probe',createdAt:new Date().toISOString(),cases:['case','second'].map(id=>({id,title:id,goal:'Observe',steps:[{id:'read',title:'Read',action:{type:'observe',screenshot:false,tree:true}}],checks:[{id:'fg',kind:'foreground',description:'Exact App',expected:appId}]}))});
 const plan=await new TestPlanner(new WrightCorePolicy()).plan(project,request('Service fixture'));
 const scenario=createScenario(project.id,'Fixture',[RuleSchema.parse({id:'rule',host:'fixture.invalid',path:'/result',method:'GET',body:{value:'private_fixture_body'}})],[],['case','second']);
 const driver={device,prepare:async()=>{calls.prepare++;controls.sequence.push('driver_prepare');throw Error('Fixture stops before live network or code execution');},launch:async()=>{throw Error('No App launch');},observe:async()=>{throw Error('No capture');},act:async()=>{throw Error('No UI input');},close:async()=>{},createRecording:()=>{throw Error('No recording');}} as Driver;
 const service=new Service(store,{profilePlugins:[],admission:{binary:file,...(options.binary?{}:{spawn:nativeTransport(file,controls)}),cleanupGraceMs:5},deviceAllocator:{
  list:async()=>{calls.list++;controls.sequence.push('device_list');if(!options.ready)throw Error('Fixture stopped at device discovery');return[device];},
  open:()=>{calls.open++;controls.sequence.push('device_open');return driver;},
  acquire:async()=>{calls.acquire++;controls.sequence.push('device_acquire');return async()=>{calls.release++;controls.sequence.push('device_release');};},
 }});
 await service.init();await store.put('projects',project.id,project);await store.put('test-plans',plan.id,plan,true);await store.put('scenarios',scenario.id,scenario,true);
 const input={planId:plan.id,deviceId:device.id,caseIds:['case'],scenarioId:scenario.id,captureNetwork:true};
 return{root,store,file,project,plan,scenario,request,service,input,controls,calls,close:async()=>{await service.close();store.close();await rm(root,{recursive:true,force:true});}};
}
type Fixture=Awaited<ReturnType<typeof setup>>;
async function fixture(work:(value:Fixture)=>Promise<void>,options:Parameters<typeof setup>[0]={}){const f=await setup(options);try{await work(f);}finally{await f.close();}}
const noDevices=(f:Fixture)=>assert.deepEqual(f.calls,{list:0,open:0,acquire:0,release:0,prepare:0});
async function failureEvidence(f:Fixture,status:string){
 const admissions=await f.store.list<MockAdmissionResult>('mock-admissions');assert.equal(admissions.length,1);const result=MockAdmissionResultSchema.parse(admissions[0]);assert.equal(result.status,status);
 assert.equal(result.receipt,undefined);assert.equal(result.cleanup.status,'complete');assert.equal(JSON.stringify(result).includes('private_fixture_body'),false);
 const specs=await f.store.list<RunSpec>('run-specs');assert.equal(specs.length,1);const events=await f.store.events(specs[0]!.id),rejected=events.find(event=>event.type==='mock_admission_rejected');
 assert.ok(rejected);assert.deepEqual((rejected.data as any).mockAdmission,{id:result.id,hash:result.hash});assert.equal(JSON.stringify(events).includes('private_fixture_body'),false);
 assert.deepEqual(await f.store.list('run-attempts'),[]);assert.equal((await f.store.list<any>('native-processes')).every(entry=>entry.state==='closed'),true);
 assert.deepEqual((await f.service.call<any>('workspace.state')).activeOperations,[]);noDevices(f);return result;
}
test('Service run rejects native admission before device discovery and retains its safe reference',async()=>fixture(async f=>{
 await assert.rejects(f.service.call('run.execute',f.input),/admission_rejected/);await failureEvidence(f,'rejected');assert.equal(f.controls.starts,1);
},{mode:()=> 'rejected'}));
test('Service public run cancellation during native admission dispatches zero devices',async()=>fixture(async f=>{
 const execution=f.service.call('run.execute',f.input);
 await Promise.race([f.controls.entered.promise,execution.then(()=>{throw Error('Run ended before admission cancellation');})]);
 const state=await f.service.call<any>('workspace.state'),run=state.activeOperations.find((operation:any)=>operation.kind==='run');assert.ok(run);
 assert.deepEqual(await f.service.call('operation.cancel',{id:run.id}),{id:run.id,cancellationRequested:true});
 await assert.rejects(execution,/admission_cancelled/);await failureEvidence(f,'cancelled');assert.equal(f.controls.starts,1);
},{mode:()=> 'hang'}));
test('Service overall run deadline covers native admission and dispatches zero devices',async()=>fixture(async f=>{
 await assert.rejects(f.service.call('run.execute',{...f.input,suiteTimeoutMs:1000}),/admission_cancelled|exceeded/);await failureEvidence(f,'cancelled');assert.equal(f.controls.starts,1);
},{mode:()=> 'hang'}));
test('Service saved receipt is refused after its native binary bytes change without another spawn',async()=>fixture(async f=>{
 const result=await f.service.call<MockAdmissionResult>('scenario.admit',{planId:f.plan.id,scenarioId:f.scenario.id,caseIds:['case']});assert.equal(result.status,'admitted');
 await writeFile(f.file,'#!/bin/sh\nexit 2\n');
 await assert.rejects(f.service.call('run.execute',{...f.input,mockAdmissionId:result.id}),/binary_binding_mismatch/);noDevices(f);assert.equal(f.controls.starts,1);assert.deepEqual(await f.service.call('scenario.admission',{id:result.id}),result);assert.deepEqual(await f.store.list('run-attempts'),[]);
 const spec=(await f.store.list<RunSpec>('run-specs'))[0]!,event=(await f.store.events(spec.id)).find(event=>event.type==='mock_admission_rejected');assert.deepEqual((event!.data as any).mockAdmission,{id:result.id,hash:result.hash});
}));
test('Service batch validates the complete matrix before discovering any device',async()=>fixture(async f=>{
 const result=await f.service.call<any>('run.batch',{runs:[f.input,{...f.input,deviceId:'second-service-fixture'}],timeoutMs:5000,cleanupTimeoutMs:100});
 assert.equal(result.status,'failed');assert.equal(result.cleanup.status,'complete');assert.match(result.error,/admission_rejected/);assert.deepEqual(result.reports,[]);assert.equal(result.unexecuted.length,2);
 const admissions=await f.store.list<MockAdmissionResult>('mock-admissions');assert.equal(admissions.length,2);assert.deepEqual(admissions.map(row=>row.status).sort(),['admitted','rejected']);assert.equal(f.controls.starts,2);noDevices(f);assert.deepEqual(await f.store.list('run-attempts'),[]);
 assert.equal((await f.store.list<any>('native-processes')).every(entry=>entry.state==='closed'),true);
},{mode:index=>index===1?'admitted':'rejected'}));
for(const mismatch of ['plan','scenario','cases','runtime'] as const)test('Service public saved admission id rejects another '+mismatch+' binding before discovery',async()=>fixture(async f=>{
 const original=await f.service.call<MockAdmissionResult>('scenario.admit',{planId:f.plan.id,scenarioId:f.scenario.id,caseIds:['case']});assert.equal(original.status,'admitted');let input={...f.input,mockAdmissionId:original.id};
 if(mismatch==='plan'){const plan=await new TestPlanner(new WrightCorePolicy()).plan(f.project,f.request('Different frozen plan'));await f.store.put('test-plans',plan.id,plan,true);input.planId=plan.id;}
 if(mismatch==='scenario'){const scenario=createScenario(f.project.id,'Different fixture',[RuleSchema.parse({...f.scenario.rules[0]!,body:{value:'different'}})],[],['case','second']);await f.store.put('scenarios',scenario.id,scenario,true);input.scenarioId=scenario.id;}
 if(mismatch==='cases')input.caseIds=['second'];
 if(mismatch==='runtime'){const {hash:_hash,...content}={...original,id:'saved_wrong_runtime',runtimeId:'0'.repeat(64)},changed=MockAdmissionResultSchema.parse({...content,hash:digest(content)});await f.store.put('mock-admissions',changed.id,changed,true);input.mockAdmissionId=changed.id;}
 const code={plan:'definition_binding_mismatch',scenario:'scenario_binding_mismatch',cases:'case_binding_mismatch',runtime:'runtime_binding_mismatch'}[mismatch];
 await assert.rejects(f.service.call('run.execute',input),new RegExp(code));noDevices(f);assert.equal(f.controls.starts,1);assert.deepEqual(await f.store.list('run-attempts'),[]);assert.deepEqual(await f.service.call('scenario.admission',{id:original.id}),original);
}));
test('Service Scenario code-suite admits before reservation and consumes its saved id without another native spawn',async()=>fixture(async f=>{
 const tests=path.join(f.root,'tests'),config=path.join(f.root,'vilox.config.mjs'),body=path.join(f.root,'code-body-ran'),api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;await mkdir(tests);
 await writeFile(config,'export default '+JSON.stringify({targets:[{name:'fixture',project:toProjectInput(f.project),device:{id:device.id},scenarioId:'suite_scene_fixture',captureNetwork:true}],reporters:[],outputDir:'results'}));
 await writeFile(path.join(tests,'admission.vilox.mjs'),`import {test} from ${JSON.stringify(api)};import {writeFile} from 'node:fs/promises';test('Native admission first',async()=>{await writeFile(${JSON.stringify(body)},'ran');});`);
 const collected=await f.service.call<{id:string}[]>('suite.collect',{config});assert.equal(collected.length,1);
 const scenario={...createScenario(f.project.id,'Code fixture',f.scenario.rules,[],collected.map(row=>row.id)),id:'suite_scene_fixture'};await f.store.put('scenarios',scenario.id,scenario,true);
 const put=f.store.put.bind(f.store);f.store.put=async(kind,key,value,immutable)=>{await put(kind,key,value,immutable);if(kind==='mock-admissions')f.controls.sequence.push('admission_saved');};
 const output=await f.service.call<any>('suite.execute',{config});assert.equal(output.report.status,'inconclusive');assert.equal(f.controls.starts,1);
 const admissions=await f.store.list<MockAdmissionResult>('mock-admissions');assert.equal(admissions.length,1);assert.equal(admissions[0]!.status,'admitted');assert.deepEqual(admissions[0]!.caseIds,collected.map(row=>row.id));
 const reference={id:admissions[0]!.id,hash:admissions[0]!.hash},specs=await f.store.list<RunSpec>('run-specs'),attempts=await f.store.list<RunAttempt>('run-attempts');assert.equal(specs.length,1);assert.equal(attempts.length,1);assert.deepEqual(specs[0]!.mockAdmission,reference);assert.deepEqual(attempts[0]!.mockAdmission,reference);
 assert.ok(f.controls.sequence.indexOf('native_close')<f.controls.sequence.indexOf('admission_saved'));assert.ok(f.controls.sequence.indexOf('admission_saved')<f.controls.sequence.indexOf('device_list'));assert.ok(f.controls.sequence.indexOf('device_list')<f.controls.sequence.indexOf('device_acquire'));
 assert.equal(f.calls.acquire,1);assert.equal(f.calls.release,1);assert.equal(f.calls.open,1);assert.equal(f.calls.prepare,1);await assert.rejects(access(body));
 assert.deepEqual(await f.store.list('network-workers'),[]);const nativeProcesses=await f.store.list<any>('native-processes');assert.equal(nativeProcesses.length,1);assert.equal(nativeProcesses[0].role,'mock-admission');assert.equal(nativeProcesses[0].state,'closed');
},{ready:true}));
test('Service automatic admission uses the actual isolated native JSON validator before discovery',{skip:!process.env.VILOX_ADMISSION_TEST_BINARY},async()=>fixture(async f=>{
 await assert.rejects(f.service.call('run.execute',f.input),/Fixture stopped at device discovery/);
 const admissions=await f.store.list<MockAdmissionResult>('mock-admissions');assert.equal(admissions.length,1);const result=MockAdmissionResultSchema.parse(admissions[0]);assert.equal(result.status,'admitted',JSON.stringify(result.issues));assert.equal(result.schemaMode,'not_required');assert.equal(result.schemaHash,undefined);assert.equal(result.nativeBinarySha256,sha(await readFile(f.file)));
 assert.deepEqual(f.calls,{list:1,open:0,acquire:0,release:0,prepare:0});assert.deepEqual(await f.store.list('run-attempts'),[]);assert.equal((await f.store.list<any>('native-processes')).every(entry=>entry.state==='closed'),true);
},{binary:process.env.VILOX_ADMISSION_TEST_BINARY}));
