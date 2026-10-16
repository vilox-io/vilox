import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {request as httpRequest} from 'node:http';
import {collectObservation,provesApplicationTree,hasAlignedImage,ObservationUnavailableError,UnknownActionOutcomeError,encodePng,type Driver} from '@vilox/device/integration';
import {type Observation} from '@vilox/device/protocol';
import {RunCoordinator,RunSpecSchema,TestPlanner,WrightCorePolicy,ProjectSchema,TestRequestSchema,RunAttemptSchema,ReportBuilder,EvidenceCollector,RuntimeBindingSchema,verifyRuntimeBinding,testDefinitionHash,verifyTestDefinition,evaluate,CheckSchema,createScenario,RuleSchema,waitForLocators,BatchPreparationScope,StepActionSchema,CaseExecutor,CaseSchema,VerdictEngine} from '@vilox/wright';
import {BudgetExceededError} from '../../packages/wright/dist/budget.js';
import {digest} from '../../packages/wright/dist/identity.js';
import {androidInstalledApkIdentity} from '../../packages/device/dist/android-app-identity.js';
import {Store} from '../store.js';
import {Service} from '../service.js';
import {NetworkWorker} from '../network.js';
import {ProxyService,NetworkSession} from '../network-session.js';
import {localMachineIdentity,parseLocalMachineIdentity} from '../local-machine.js';

const appId='dev.vilox.foundation';
const device={id:'foundation-fixture',name:'Foundation fixture',platform:'android' as const,kind:'simulator' as const,status:'device' as const};
const project=ProjectSchema.parse({id:'foundation',name:'Foundation',platform:'android',appId,updatedAt:new Date().toISOString()});
const frame=():Observation=>({id:'obs_current',deviceId:device.id,appId,at:new Date().toISOString(),width:200,height:300,tree:'{}',treeComplete:true,treeScope:'all-unfiltered-windows',elements:[{id:'root',nativeId:'native_root',resourceId:'root',text:'',description:'',clickable:false,className:'View',bounds:[0,0,200,300],enabled:true,visible:true},{id:'child',parentId:'root',nativeId:'native_child',resourceId:'result',className:'Text',text:'Ready',description:'',clickable:true,bounds:[20,20,100,80],enabled:true,visible:true}]});
async function localStore(){const root=await mkdtemp(path.join(os.tmpdir(),'vilox-foundation-')),store=new Store(root);await store.init();return{store,close:async()=>{store.close();await rm(root,{recursive:true,force:true});}};}
async function plan(purpose:'unspecified'|'capture'|'probe'|'business'='business'){
 const cases=['ui','billing'].map(id=>({id,title:id,goal:id,steps:[{id:'observe',title:'Observe',action:{type:'observe',screenshot:false,tree:true}}],checks:[{id:'ready',kind:'foreground',description:'Current native App',expected:appId}]}));
 return new TestPlanner(new WrightCorePolicy()).plan(project,TestRequestSchema.parse({id:'request_fixture',projectId:project.id,title:'Declared coverage',goal:'Explicit coverage',purpose,requirements:purpose==='business'?cases.map(c=>({id:c.id,description:c.goal,caseId:c.id,checkIds:['ready']})):[],cases,createdAt:new Date().toISOString()}));
}

test('all platform scopes use the same explicit image and completeness contract',async t=>{
 for(const [platform,scope] of [['android','all-unfiltered-windows'],['ios','target-app-xctest-snapshot'],['harmony','all-unfiltered-windows']] as const)await t.test(platform,async()=>{
  const native={...frame(),treeScope:scope};
  const app=await collectObservation({request:{tree:{scope:'app',completeness:'complete'},image:'none'}},async()=>native);
  assert.equal(app.coverage!.satisfied,true);assert.equal(provesApplicationTree(app),true);
  const all=await collectObservation({request:{tree:{scope:'all-windows',completeness:'complete'},image:'none'}},async()=>native);
  assert.equal(all.coverage!.satisfied,platform!=='ios');
  await assert.rejects(collectObservation({request:{tree:{scope:'app',completeness:'complete'},image:'aligned'}},async()=>native),ObservationUnavailableError);
  await assert.rejects(collectObservation({request:{tree:{scope:'app',completeness:'available'},image:'aligned'}},async()=>({...native,screenshot:'pixels',tree:'',treeError:'native tree failed'})),error=>error instanceof ObservationUnavailableError&&Boolean((error as any).observationAttempt.durationMs>=0));
  const context=await collectObservation({request:{image:'context'}},async()=>({...native,screenshot:'pixels',tree:'',elements:[]}));assert.equal(context.coverage!.image.state,'satisfied');assert.equal(hasAlignedImage(context),false);
 });
});

test('a complete subtree cannot establish App-wide exact count or absence',async()=>{
 const scoped=await collectObservation({request:{tree:{scope:'subtree',rootId:'native_child',completeness:'complete'},image:'none'}},async()=>frame());
 assert.equal(scoped.coverage!.tree.complete,true);assert.deepEqual(scoped.elements.map(n=>n.id),['child']);assert.equal(provesApplicationTree(scoped),false);
 const check=CheckSchema.parse({id:'count',kind:'ui_locator',description:'Exact whole-App count',elementSelector:{resourceId:'result'},locatorProperty:'count',expected:1});
 assert.equal(evaluate(check,scoped,undefined).verdict,'inconclusive');
 const missing=await collectObservation({request:{tree:{scope:'subtree',rootId:'missing',completeness:'available'},image:'none'}},async()=>frame());assert.equal(missing.coverage!.satisfied,false);assert.equal(missing.coverage!.tree.state,'unavailable');assert.deepEqual(missing.elements,[]);
 const unknown=await collectObservation({request:{tree:{scope:'app',completeness:'complete'},image:'none'}},async()=>({...frame(),treeScope:'unknown'}));assert.equal(provesApplicationTree(unknown),false);
});

test('planned observations preserve explicit request semantics rather than legacy image defaults',async()=>{
 const request={tree:{scope:'app' as const,completeness:'complete' as const},image:'context' as const};
 const step=StepActionSchema.parse({type:'observe',screenshot:false,tree:false,request});assert.equal(step.type,'observe');if(step.type!=='observe')throw Error('Unexpected action');assert.deepEqual(step.request,request);
 assert.equal(StepActionSchema.safeParse({type:'observe',request:{image:'none'}}).success,false);assert.equal(StepActionSchema.safeParse({type:'observe',request:{image:'aligned'}}).success,false);
 const f=await localStore();let captured=false,reads=0;
 try{
  const driver={device,launch:async()=>{},observe:async(options:any)=>{const current={...frame(),id:'obs_context_'+(++reads)};if(options.request){assert.deepEqual(options.request,request);captured=true;return collectObservation(options,async()=>({...current,screenshot:encodePng(200,300,Buffer.alloc(200*300*4)).toString('base64')}));}return current;},act:async()=>{throw Error('No mutations permitted');},close:async()=>{},createRecording:()=>{throw Error('Unused');}} as Driver;
  const frozen=await new TestPlanner(new WrightCorePolicy()).plan(project,TestRequestSchema.parse({id:'request_context',projectId:project.id,title:'Context contract',goal:'Explicit context evidence',purpose:'probe',createdAt:new Date().toISOString(),cases:[{id:'one',title:'One',goal:'Observe',steps:[{id:'read',title:'Read',action:step}],checks:[{id:'foreground',kind:'foreground',description:'Current App',expected:appId}]}]}));
  const spec=RunSpecSchema.parse({id:'spec_context',projectId:project.id,planId:frozen.id,caseIds:['one'],deviceId:device.id,appId,platform:'android',createdAt:new Date().toISOString()});
  const report=await new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:{list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{}}}).run(spec,project,frozen);assert.equal(captured,true);assert.equal(report.verdict,'passed');assert.equal(report.acceptance!.status,'not_business');
 }finally{await f.close();}
});

test('native dispatch validation replaces only the duplicate core stabilization read',async()=>{
 let reads=0;const read=async()=>{reads++;return frame();};
 await waitForLocators(read,[{resourceId:'result'}],{timeoutMs:500,actionable:true,appId,nativeRevalidation:true});assert.equal(reads,1);
 reads=0;await waitForLocators(read,[{resourceId:'result'}],{timeoutMs:500,actionable:true,appId});assert.equal(reads,2);
 reads=0;await waitForLocators(async()=>{reads++;return{...frame(),elements:frame().elements.map(e=>({...e,nativeId:undefined}))};},[{resourceId:'result'}],{timeoutMs:500,actionable:true,appId,nativeRevalidation:true});assert.equal(reads,2);
});

test('an explicit context image request cannot re-enable pixels after secret exposure',async()=>{
 const f=await localStore();let reads=0,explicit=false;
 try{
  const collector=new EvidenceCollector(f.store,'attempt_secret_context');collector.secrets.protect('private');
  const driver={device,launch:async()=>{},observe:async(options:any)=>{assert.equal(options.screenshot,false);if(options.request){explicit=true;assert.equal(options.request.image,'none');}return collectObservation(options,async()=>({...frame(),id:'obs_secret_context_'+(++reads)}));},act:async()=>{throw Error('No mutations');},close:async()=>{},createRecording:()=>{throw Error('Unused');}} as Driver;
  const spec=RunSpecSchema.parse({id:'spec_secret_context',projectId:project.id,planId:'plan_secret_context',caseIds:['one'],deviceId:device.id,appId,platform:'android',createdAt:new Date().toISOString()});
  const testCase=CaseSchema.parse({id:'one',title:'Secret policy',goal:'No pixels',steps:[{id:'read',title:'Context request',action:{type:'observe',request:{tree:{scope:'app',completeness:'complete'},image:'context'}}}],checks:[{id:'foreground',kind:'foreground',description:'Current App',expected:appId}]});
  const result=await new CaseExecutor(driver,collector,new VerdictEngine(new WrightCorePolicy()),spec).execute(testCase);assert.equal(result.verdict,'passed');assert.equal(explicit,true);assert.deepEqual(Object.keys(collector.screenshots),[]);
 }finally{await f.close();}
});

test('RuntimeBinding changes routing without relabeling the reviewed definition',async()=>{
 const frozen=await plan(),definition=verifyTestDefinition(frozen),route={host:'127.0.0.1',port:8899,mode:'app-proxy' as const};
 const content={id:'binding_fixture',planId:frozen.id,definitionHash:definition,runtimeId:'a'.repeat(64),deviceId:device.id,projectSnapshot:{...frozen.projectSnapshot!,networkRoute:route},createdAt:new Date().toISOString()};
 const binding=RuntimeBindingSchema.parse({...content,hash:digest(content)});assert.equal(verifyRuntimeBinding(binding,frozen,content.runtimeId).definitionHash,definition);
 assert.equal(testDefinitionHash({...frozen,projectSnapshot:binding.projectSnapshot},frozen.definition!.purpose,frozen.definition!.requirements),definition);
 assert.throws(()=>verifyRuntimeBinding({...binding,deviceId:'changed'},frozen,content.runtimeId),/identity/);
 assert.throws(()=>verifyRuntimeBinding(binding,frozen,'b'.repeat(64)),/runtime/);
 const changed={...content,projectSnapshot:{...content.projectSnapshot,appId:'another.app'}};assert.throws(()=>verifyRuntimeBinding({...changed,hash:digest(changed)},frozen,content.runtimeId),/business/);
 assert.throws(()=>verifyTestDefinition({...frozen,cases:frozen.cases.map(c=>({...c,goal:'changed'}))}),/TestDefinition/);
});

test('probe/capture and a selected business subset never become complete business acceptance',async()=>{
 const f=await localStore();try{
  for(const purpose of ['probe','capture','business'] as const){
   const frozen=await plan(purpose),collector=new EvidenceCollector(f.store,'attempt_fixture_'+purpose);
   await collector.observation({id:'obs_current',deviceId:device.id,appId:project.appId,at:new Date().toISOString(),width:100,height:100,tree:'{}',elements:[]});
   const evidence=collector.bundle(undefined,'not_requested');
   const result=(caseId:string)=>({caseId,scenarioId:null,status:'completed',verdict:'passed',checks:[{checkId:'ready',description:'Current App',reason:'Current native observation proves identity',verdict:'passed',evidenceIds:['obs_current']}]});
   const attempt=RunAttemptSchema.parse({id:'attempt_fixture_'+purpose,specId:'spec_fixture',projectId:project.id,planId:frozen.id,device,status:'completed',verdict:'passed',results:[result('ui')],cleanup:{status:'complete',updatedAt:new Date().toISOString()},startedAt:new Date().toISOString()});
   const report=new ReportBuilder().build(attempt,evidence,undefined,frozen);assert.equal(report.verdict,'passed');assert.equal(report.acceptance!.status,purpose==='business'?'partial':'not_business');
   if(purpose==='business'){assert.equal(report.acceptance!.requirements[1]!.status,'uncovered');const all=new ReportBuilder().build({...attempt,results:[result('ui'),result('billing')] as any},evidence,undefined,frozen);assert.equal(all.acceptance!.status,'complete');const dirty=new ReportBuilder().build({...attempt,results:all.caseResults,cleanup:{status:'failed',reason:'unsettled',updatedAt:new Date().toISOString()}},evidence,undefined,frozen);assert.notEqual(dirty.acceptance!.status,'complete');}
  }
 }finally{await f.close();}
});

test('fresh nanosecond installation guards permit byte reuse and invalidate equal-version replacements',async()=>{
 let stamp='123456789',hash='a',hashReads=0;
 const shell=async(args:string[])=>{if(args[0]==='am')return Buffer.from('0');if(args[0]==='dumpsys')return Buffer.from('versionCode=1\nversionName=1\nlastUpdateTime=2026-10-11\nUser 0: installed=true\n');if(args[0]==='pm')return Buffer.from('package:/data/app/fixture/base.apk');if(args[0]==='stat')return Buffer.from(args[2]!.includes('%y')?`1:2:33:2026-10-11 12:00:00.${stamp} +0000:2026-10-11 12:00:00.${stamp} +0000`:'1:2:33:44:55');if(args[0]==='sha256sum'){hashReads++;return Buffer.from(hash.repeat(64)+'  '+args[1]);}throw Error('Unexpected identity read');};
 const first=await androidInstalledApkIdentity(shell,appId),second=await androidInstalledApkIdentity(shell,appId,first);assert.equal(second.contentReused,true);assert.equal(hashReads,1);
 stamp='123456790';hash='b';const changed=await androidInstalledApkIdentity(shell,appId,second);assert.equal(changed.contentReused,false);assert.equal(hashReads,2);assert.notEqual(changed.contentIdentity.digest,first.contentIdentity.digest);
});

test('batch setup reuse requires exact native identity and stops on externally changed context',async()=>{
 let prepares=0,generation='one';const driver={prepare:async()=>{prepares++;},preparationIdentity:async()=>({instance:generation})} as unknown as Driver;
 const scope=new BatchPreparationScope('batch_fixture',{id:'session_fixture',trackedDriver:driver} as any);
 assert.equal((await scope.prepare()).reused,false);assert.equal((await scope.prepare()).reused,true);assert.equal(prepares,1);
 scope.verify('app', {contentIdentity:{digest:'a'}},{locale:'zh'});scope.verify('app',{contentIdentity:{digest:'a'},contentReused:true},{locale:'zh'});
 assert.throws(()=>scope.verify('app',{contentIdentity:{digest:'b'}},{locale:'zh'}),/Installed App/);assert.equal(scope.failed,true);await assert.rejects(scope.prepare(),/unsettled/);
 const fresh=new BatchPreparationScope('batch_fixture',{id:'session_fixture',trackedDriver:driver} as any);await fresh.prepare();generation='two';await assert.rejects(fresh.prepare(),/identity changed/);assert.equal(fresh.failed,true);
});

test('existing ProxyService sessions restore configuration without stopping borrowed infrastructure',async()=>{
 const f=await localStore(),worker=new NetworkWorker(f.store,'fixture_owner',{captureArchive:false,upstreamEnv:async()=>({})});let service:ProxyService|undefined;
 try{
  const info=await worker.start(),port=Number(info.proxy.split(':').at(-1)),bound=ProjectSchema.parse({...project,networkRoute:{host:'127.0.0.1',port,mode:'app-proxy',clientIp:'127.0.0.1',service:{kind:'existing',workerId:worker.id,storePath:f.store.root}}});
  const registered:any=await f.store.get('network-workers',worker.id);await f.store.put('network-workers',worker.id,{...registered,ownerHost:'192.168.1.11'});
  await worker.call('/activate',{id:'baseline',profileId:'core',rules:[{id:'search',host:'fixture.invalid',path:'/search',method:'GET',protocol:'json',body:{value:'baseline'}}]});
  service=new ProxyService(f.store,'batch_owner',bound);const session=service.session('127.0.0.1',device.id),preset=createScenario(project.id,'Private',[RuleSchema.parse({id:'search',host:'fixture.invalid',path:'/search',method:'GET',body:{value:'private'}})],[],['ui']);await session.activate(preset,'core');
  const body=await new Promise<string>((resolve,reject)=>{const req=httpRequest({host:'127.0.0.1',port,path:'http://fixture.invalid/search'},res=>{let body='';res.on('data',b=>body+=b);res.on('end',()=>resolve(body));res.on('error',reject);});req.on('error',reject);req.end();});assert.equal(JSON.parse(body).value,'private');assert.equal((await session.snapshot()).flows.length,1);
  await assert.rejects(service.close(),/release remains/);await session.close();await service.close();assert.equal((await worker.call<any>('/health')).ready,true);assert.equal((await worker.call<any>('/health')).status.scenarioId,'baseline');
  await f.store.put('network-workers',worker.id,{...registered,ownerMachineId:'f'.repeat(64)});const foreign=new ProxyService(f.store,'foreign',bound);await assert.rejects(foreign.open(),/ownerMachineId/);await foreign.close();await f.store.put('network-workers',worker.id,registered);
 }finally{await worker.stop();await f.close();}
});

test('released session recovery rejects mismatched saved ownership proof',async()=>{
 const f=await localStore();try{
  const id='network_session_'+'1'.repeat(24),record={id,ownerPid:9999999,ownerHost:os.hostname(),ownerMachineId:await localMachineIdentity(),ownerId:'owner_fixture',deviceId:device.id,client:'127.0.0.1',token:'1'.repeat(64),state:'released',schemaHash:'',baselineHash:'a'.repeat(64),service:{workerId:'network_'+'1'.repeat(32),admin:'127.0.0.1:12345',proxy:'127.0.0.1:8899',token:'2'.repeat(64),ownership:'existing'},release:{sessionId:id,ownerId:'foreign',client:'127.0.0.1',state:'released',schemaHash:'',configurationRevision:1,baselineHash:'a'.repeat(64),restoredHash:'a'.repeat(64)}};await f.store.put('network-sessions',id,record);await assert.rejects(NetworkSession.restoreAbandoned(f.store,id,record.ownerPid,device.id),/proof differs/);
 }finally{await f.close();}
});

test('local machine ownership derives from declared native identifiers and rejects missing or ambiguous evidence',async()=>{
 const uuid='01234567-89ab-cdef-0123-456789abcdef',mac='"IOPlatformUUID" = "'+uuid+'"';
 assert.equal(parseLocalMachineIdentity('darwin',mac),parseLocalMachineIdentity('darwin',mac.toUpperCase().replace('IOPLATFORMUUID','IOPlatformUUID')));
 for(const [platform,raw] of [['darwin',''],['darwin',mac+'\n'+mac],['linux','0'.repeat(32)],['linux','hostname'],['win32','UNKNOWN'],['freebsd',uuid]] as const)assert.throws(()=>parseLocalMachineIdentity(platform,raw),/identity|ownership/);
 assert.match(parseLocalMachineIdentity('linux','0123456789abcdef0123456789abcdef\n'),/^[a-f0-9]{64}$/);assert.match(parseLocalMachineIdentity('win32',uuid),/^[a-f0-9]{64}$/);assert.equal(await localMachineIdentity(),await localMachineIdentity());
});

test('final network evidence failure preserves the original setup failure and confirmed cleanup',async()=>{
 const f=await localStore();let closes=0;
 try{
  const driver={device,launch:async()=>{},observe:async()=>frame(),act:async()=>{throw Error('No actions');},close:async()=>{},createRecording:()=>{throw Error('Unused');}} as Driver,frozen=await plan('probe');
  const spec=RunSpecSchema.parse({id:'spec_setup_error',projectId:project.id,planId:frozen.id,caseIds:['ui'],deviceId:device.id,appId,platform:'android',captureNetwork:true,createdAt:new Date().toISOString()});
  const traffic={start:async()=>{throw Error('Original setup failure');},snapshot:async()=>{throw Error('Final evidence unavailable');},close:async()=>{closes++;}};
  const report=await new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:{list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{}},trafficFactory:()=>traffic}).run(spec,project,frozen);
  assert.equal(report.verdict,'inconclusive');assert.match(report.caseResults[0]!.error!,/Original setup failure.*Final network evidence unavailable/);assert.equal(closes,1);
 }finally{await f.close();}
});

test('Service emits immutable bindings without acquiring any device',async()=>{
 const f=await localStore(),service=new Service(f.store,{profilePlugins:[],deviceAllocator:{list:async()=>{throw Error('Binding must not discover devices');},open:()=>{throw Error('Binding must not open devices');},acquire:async()=>{throw Error('Binding must not reserve devices');}}});try{
  await service.init();const frozen=await plan();await f.store.put('test-plans',frozen.id,frozen,true);
  const binding:any=await service.call('runtime.bind',{planId:frozen.id,deviceId:device.id,networkRoute:{host:'127.0.0.1',port:8899,mode:'app-proxy' as const}});assert.equal(binding.definitionHash,frozen.definition!.hash);assert.deepEqual(await service.call('runtime.binding',{id:binding.id}),binding);await assert.rejects(f.store.put('runtime-bindings',binding.id,{...binding,deviceId:'changed'},true),/immutable|Immutable/);
 }finally{await service.close();await f.close();}
});


test('timed-out observation persistence settles before final report and evidence membership',async()=>{
 const f=await localStore();let release!:()=>void,entered!:()=>void,caseFinished!:()=>void,reads=0;
 const gate=new Promise<void>(resolve=>release=resolve),atPersistence=new Promise<void>(resolve=>entered=resolve),finished=new Promise<void>(resolve=>caseFinished=resolve);
 const blob=f.store.blob.bind(f.store),event=f.store.event.bind(f.store);
 f.store.blob=async(owner,name,bytes)=>{if(reads===1&&name.startsWith('obs_')){entered();await gate;}return blob(owner,name,bytes);};
 f.store.event=async(owner,type,data)=>{const value=await event(owner,type,data);if(type==='case_completed')caseFinished();return value;};
 const driver={device,launch:async()=>{},observe:async()=>{reads++;return{...frame(),id:'obs_'+reads};},act:async()=>{throw Error('No action may be dispatched');},close:async()=>{},createRecording:()=>{throw Error('Unused');}} as Driver;
 const frozen=await new TestPlanner(new WrightCorePolicy()).plan(project,TestRequestSchema.parse({id:'request_persistence',projectId:project.id,title:'Persistence lifetime',goal:'No early final receipt',createdAt:new Date().toISOString(),cases:[{id:'one',title:'One',goal:'Tap',steps:[{id:'tap',title:'Tap',action:{type:'tap',selector:{resourceId:'result'},timeoutMs:50}}],checks:[{id:'foreground',kind:'foreground',description:'Current App',expected:appId}]}]}));
 const input=RunSpecSchema.parse({id:'spec_persistence',caseTimeoutMs:1000,projectId:project.id,planId:frozen.id,caseIds:['one'],deviceId:device.id,appId,platform:'android',createdAt:new Date().toISOString()});
 let completed=false;
 const running=new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:{list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{}}}).run(input,project,frozen).then(report=>{completed=true;return report;});
 try{await atPersistence;await finished;assert.equal(completed,false);assert.equal((await f.store.list('test-reports')).length,0);release();const report=await running;assert.equal(report.verdict,'failed');const evidence:any=await f.store.get('evidence-bundles',report.evidenceBundleId);assert.ok(evidence.observationIds.includes('obs_1'));assert.ok(evidence.artifacts.some((name:string)=>name.endsWith('obs_1.xml')));}
 finally{release();await running;await f.close();}
});


for(const boundary of ['owning-case','assertion-only','unknown'] as const)test(`case timeout classification respects the ${boundary} budget before its abort timer fires`,async()=>{
 const f=await localStore();let executor:CaseExecutor,ownerAbortedBeforeError:boolean|undefined;
 const ownDeadline=Date.now()+(boundary==='assertion-only'?3000:100);
 const driver={device,launch:async()=>{},observe:async()=>{
  if(boundary!=='assertion-only'){const until=performance.now()+125;while(performance.now()<until){/* The synchronous fixture delays timer delivery beyond the owning deadline. */}}
  ownerAbortedBeforeError=(executor as any).caseBudget.signal.aborted;
  if(boundary==='unknown')throw new UnknownActionOutcomeError('Fixture native outcome unavailable');
  throw new BudgetExceededError('Native observation',1);
 },act:async()=>{throw Error('No action may be dispatched');},close:async()=>{},createRecording:()=>{throw Error('Unused');}} as Driver;
 try{
  const spec=RunSpecSchema.parse({id:'budget_boundary',projectId:project.id,planId:'plan',caseIds:['one'],deviceId:device.id,appId,platform:'android',caseTimeoutMs:3000,createdAt:new Date().toISOString()});
  const collector=new EvidenceCollector(f.store,spec.id);collector.action=async(type,data)=>({id:'budget_boundary_event',at:new Date().toISOString(),type,data});
  executor=new CaseExecutor(driver,collector,new VerdictEngine(new WrightCorePolicy()),spec,undefined,undefined,project);
  const testCase=CaseSchema.parse({id:'one',title:'Deadline identity',goal:'Separate child timeout from owning case expiry',steps:[{id:'read',title:'Read only',action:{type:'observe',screenshot:false,tree:true}}],checks:[{id:'foreground',kind:'foreground',description:'Target App',expected:appId}]});
  const result=await executor.execute(testCase,undefined,ownDeadline);
  assert.equal(ownerAbortedBeforeError,false,'Classification must not depend on abort timer callback order');assert.equal(result.verdict,boundary==='owning-case'?'failed':'inconclusive');assert.equal(result.outcome,boundary==='unknown'?'action_unknown':undefined);assert.equal((await f.store.events(spec.id)).filter(event=>event.type==='action_intent').length,0);
 }finally{await f.close();}
});
