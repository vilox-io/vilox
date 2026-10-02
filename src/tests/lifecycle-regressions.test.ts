import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,readFile,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import vm from 'node:vm';
import {createRequire} from 'node:module';
import {Store,id} from '../store.js';
import {HostSessions} from '../sessions.js';
import {AndroidProxyLease,type ProxyTransport} from '../proxy-lease.js';
import {NetworkWorker} from '../network.js';
import {Engine} from '../engine.js';
import {ModelGateway} from '../model.js';
import {Service} from '../service.js';
import {TestWorks} from '../test-work.js';
import {startServer} from '../server.js';
import {acquireServiceLease} from '../service-lease.js';
import {ProjectSchema,CheckSchema,type Device} from '../contracts.js';
import type {Driver} from '../devices.js';

async function fixture(prefix='lifecycle-regression-'){const root=await mkdtemp(path.join(os.tmpdir(),prefix)),store=new Store(root);await store.init();return{root,store};}
const device:Device={id:'synthetic-device',name:'Synthetic device',platform:'android',kind:'simulator',status:'device'};
const project=()=>ProjectSchema.parse({id:'project',name:'Lifecycle fixture',appId:'app.test'});
function driverFor(overrides:Partial<Driver>={}):Driver{
 return{device,launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:200,tree:'',elements:[]}),act:async()=>{},startCapture:async()=>async()=>[],close:async()=>{},...overrides};
}

test('debug activation readback reconciles a lost reply without replay and keeps final traffic identity valid',async()=>{
 const {store}=await fixture();const {createScenario}=await import('../scenarios.js');
 const first=createScenario('project','first',[]),second=createScenario('project','second',[]);
 let actual='',calls=0,readbacks=0;
 const network={info:{proxy:'127.0.0.1:41000'},activate:async(scene:any)=>{calls++;actual=scene.id;if(calls>1)throw Error('reply lost');},
  flows:async()=>{readbacks++;return{scenarioId:actual,flows:[],inflight:0,droppedFlows:0};},
  snapshot:async()=>({scenarioId:actual,flows:[],inflight:0,droppedFlows:0,observedRequestsComplete:true}),stop:async()=>{}} as unknown as NetworkWorker;
 const proxy={attach:async()=>{},verify:async()=>{},restore:async()=>{}} as unknown as AndroidProxyLease;
 const sessions=new HostSessions(store,undefined,()=>driverFor(),()=>network,()=>proxy);
 try{
  const {run}=await sessions.create(project(),device,[],undefined,{scenario:first,configureDeviceProxy:true},false,true);
  await assert.rejects(sessions.applyDebug(run.id,second),/reply lost/);
  assert.equal(calls,2);assert.equal(readbacks,1);assert.equal(sessions.get(run.id).scenario?.id,second.id);
  assert.equal((await sessions.debugInputState(run.id)).scenarioId,second.id);
  const finished=await sessions.finish(run.id);assert.equal(finished.status,'completed');assert.equal(finished.results[0]?.scenarioId,second.id);
  assert.equal(calls,2,'cleanup and readback must not activate again');
 }finally{await sessions.close();}
});

// The create path uses the real proxy lease with an in-memory transport; no device or network proxy is touched.
test('session create carries the frozen scenario through its synthetic proxy-transport lifecycle',async()=>{
 const {store}=await fixture();let setting=':0',mapping='',activated='',networkStops=0;
 const transport:ProxyTransport={shell:async(args:string[])=>{if(args[1]==='get')return Buffer.from(setting);if(args[1]==='put')setting=args[4]!;if(args[1]==='delete')setting=':0';return Buffer.alloc(0);},adb:async(args:string[])=>{if(args[1]==='tcp:0'){mapping='device tcp:38111 tcp:41000';return Buffer.from('38111');}if(args[1]==='--list')return Buffer.from(mapping);if(args[1]==='--remove')mapping='';return Buffer.alloc(0);}};
 const scene=(await import('../scenarios.js')).createScenario('project','bound scenario',[]);let activationScenario='';
 const network={info:{proxy:'127.0.0.1:41000',admin:'127.0.0.1:41001',ca:'/tmp/synthetic-ca.pem'},activate:async(value:any)=>{activationScenario=value.id;},snapshot:async()=>({scenarioId:scene.id,flows:[],inflight:0,droppedFlows:0,observedRequestsComplete:true}),stop:async()=>{networkStops++;}} as unknown as NetworkWorker;
 const sessions=new HostSessions(store,undefined,()=>driverFor(),()=>network,(_s,d)=>new AndroidProxyLease(store,d,transport));
 try{
  const created=await sessions.create(project(),device,[],undefined,{scenario:scene,configureDeviceProxy:true});
  assert.equal(activationScenario,scene.id);assert.equal(sessions.get(created.run.id).scenario?.id,scene.id);assert.equal(setting,'127.0.0.1:38111');
  const finished=await sessions.finish(created.run.id);assert.equal(finished.status,'completed');assert.equal(finished.results[0]?.scenarioId,scene.id);assert.equal(setting,':0');assert.equal(networkStops,1);
 }finally{await sessions.close();}
});

test('busy cancellation rejects on cleanup failure and retry does not re-observe or reopen the driver',async()=>{
 const {store}=await fixture();let enter!:()=>void,release!:()=>void,observations=0,closes=0,stops=0,failRestore=true;
 const entered=new Promise<void>(resolve=>{enter=resolve}),gate=new Promise<void>(resolve=>{release=resolve;});
 const driver=driverFor({observe:async()=>{observations++;return{id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:200,tree:'',elements:[]};},act:async()=>{enter();await gate;},close:async()=>{closes++;},startCapture:async()=>async()=>{stops++;return[];}});
 const sessions=new HostSessions(store,undefined,()=>driver);const created=await sessions.create(project(),device);const session=sessions.get(created.run.id);
 session.proxy={verify:async()=>{},restore:async()=>{if(failRestore)throw Error('synthetic proxy restore failure');}} as any;
 const action=sessions.act(created.run.id,{type:'wait',milliseconds:0});await entered;
 const cancelling=sessions.cancel(created.run.id);release();await action;await assert.rejects(cancelling,/cleanup requires retry/);
 assert.equal((await store.get<any>('runs',created.run.id)).cleanup.status,'failed');assert.equal(closes,1);assert.equal(stops,1);
 const beforeRetry=observations;await assert.rejects(sessions.act(created.run.id,{type:'wait',milliseconds:0}),/no live observation/);
 failRestore=false;const finished=await sessions.finish(created.run.id);assert.equal(finished.status,'cancelled');assert.equal(observations,beforeRetry);assert.equal(closes,1);assert.equal(stops,1);assert.throws(()=>sessions.get(created.run.id),/会话不存在/);
});

test('known final check verdict survives a check-event evidence write failure',async()=>{
 const {store}=await fixture();const check=CheckSchema.parse({id:'missing-label',kind:'ui_text',description:'required text is present',target:'expected label',expected:'expected label'});
 const sessions=new HostSessions(store,undefined,()=>driverFor());const created=await sessions.create(project(),device,[check]);
 const original=store.event.bind(store);store.event=async(runId,type,data)=>{if(type==='check')throw Error('synthetic check evidence failure');return original(runId,type,data);};
 const run=await sessions.finish(created.run.id);store.event=original;
 assert.equal(run.results[0]?.checks[0]?.verdict,'failed');assert.equal(run.verdict,'failed');assert.match(run.cleanup?.evidenceError??'',/synthetic check evidence failure/);
});

test('startup failure retains recoverable ownership without re-observing on cleanup retry',async()=>{
 const {store}=await fixture();let closes=0,observations=0,runId='';
 const driver=driverFor({launch:async()=>{throw Error('synthetic launch failure');},observe:async()=>{observations++;throw Error('must not observe after failed startup');},close:async()=>{closes++;if(closes===1)throw Error('synthetic driver close failure');}});
 const sessions=new HostSessions(store,undefined,()=>driver);
 await assert.rejects(sessions.create(project(),device),error=>{runId=(error as any).runId;return Boolean(runId);});
 assert.equal(sessions.has(runId),true);assert.equal(sessions.get(runId).busy,false);assert.equal(sessions.get(runId).cleanupOnly,true);assert.equal(observations,0);
 const run=await sessions.finish(runId);assert.equal(run.cleanup?.status,'complete');assert.equal(run.status,'blocked');assert.equal(closes,2);assert.equal(observations,0);
});

test('engine reports case cleanup evidence failures as blocked instead of passing',async()=>{
 const {store}=await fixture();const gateway=new ModelGateway();gateway.decide=async()=>({type:'complete',targetId:null,x:null,y:null,toX:null,toY:null,text:null,durationMs:null,message:'synthetic completion',action:undefined});
 const engine=new Engine(store,gateway,()=>driverFor({startCapture:async()=>async()=>[]}));
 const suite:any={id:'suite',title:'evidence failure',projectId:'project',sourceHash:'hash',sourceName:'fixture',createdAt:new Date().toISOString(),coverage:[],cases:[{id:'case',title:'case',goal:'pass',steps:['inspect'],preconditions:[],unresolved:[],checks:[{id:'check',kind:'ui_text',description:'label present',target:'present',expected:'present'}],sourceIds:[]}]};
 const original=store.event.bind(store);store.event=async(runId,type,data)=>{if(type==='capture_finished')throw Error('synthetic capture evidence failure');return original(runId,type,data);};
 const done=new Promise<any>(resolve=>engine.on('event',value=>{if(value.event.type==='run_finished')resolve(value.event.data);}));
 await engine.start(project(),suite,device);const run=await done;store.event=original;
 assert.equal(run.status,'blocked',JSON.stringify(run));assert.equal(run.cleanup?.status,'complete');assert.match(run.cleanup?.evidenceError??'',/synthetic capture evidence failure/);await engine.close();
});

test('authorized host-task cancellation routes to its session owner and rejects foreign runs',async()=>{
 const {store}=await fixture();const service=new Service(store),hostRun='host-session',engineRun='engine-run',foreignRun='foreign-run';
 await store.put('runs',hostRun,{id:hostRun});await store.put('runs',foreignRun,{id:foreignRun});
 await store.put('tasks','task',{id:'task',kind:'discover',ownerPid:process.pid,status:'running',ownedRunIds:[hostRun]});
 const sessionCalls:string[]=[],engineCalls:string[]=[];
 service.sessions.has=(runId:string)=>runId===hostRun;
 service.sessions.cancel=async(runId:string)=>{sessionCalls.push(runId);return{id:runId,owner:'session'} as any;};
 service.engine.cancel=async(runId:string)=>{engineCalls.push(runId);return{id:runId,owner:'engine'} as any;};
 assert.deepEqual(await service.call('run.cancel',{runId:hostRun,_taskId:'task'}),{id:hostRun,owner:'session'});
 await assert.rejects(service.call('run.cancel',{runId:foreignRun,_taskId:'task'}),/不属于当前任务/);
 assert.deepEqual(await service.call('run.cancel',{runId:engineRun}),{id:engineRun,owner:'engine'});
 assert.deepEqual(sessionCalls,[hostRun]);assert.deepEqual(engineCalls,[engineRun]);await service.engine.close();
});

test('TestWorks retries cleanup listed by mission runIds from its task-owned runs',async()=>{
 const {store}=await fixture();const runId='host-session-run';
 await store.put('tasks','task',{id:'task',status:'blocked',ownedRunIds:[runId]});
 await store.put('runs',runId,{id:runId,status:'blocked',cleanup:{status:'failed',reason:'proxy restore pending'}});
 await store.put('missions','mission',{id:'mission',status:'blocked',runIds:[runId]});
 const work:any={id:'work',projectId:'project',entries:[{kind:'mission',id:'mission'}]};let retries=0;
 const works=new TestWorks(store,async(method,input)=>{
  assert.equal(method,'run.cancel');assert.equal(input.runId,runId);retries++;
  const run=await store.get<any>('runs',runId);run.cleanup={status:'complete'};await store.put('runs',runId,run);return run;
 });
 await (works as any).stop(work);assert.equal(retries,1);assert.deepEqual((await store.get<any>('missions','mission')).runIds,(await store.get<any>('tasks','task')).ownedRunIds);
});

test('TestWorks retries failed discovery cleanup and blocks finish, takeover, and rerun while unresolved',async()=>{
 const {store}=await fixture();const runId='failed-discovery-run';await store.put('projects','project',project());
 await store.put('runs',runId,{id:runId,status:'blocked',cleanup:{status:'failed',reason:'exploration proxy restore pending'}});
 await store.put('missions','mission',{id:'mission',status:'blocked',runIds:[],discoveryRunIds:[runId]});
 await store.put('test-works','work',{id:'work',projectId:'project',title:'cleanup fixture',kind:'verify',goal:'test cleanup',createdAt:'now',updatedAt:'now',control:'automatic',device,sourceIds:[],sampleIds:[],seedScenarioIds:[],captureNetwork:true,allowAccountActions:false,entries:[{kind:'mission',id:'mission',at:'now',label:'fixture'}],events:[]});
 const calls:string[]=[],works=new TestWorks(store,async(method,input)=>{calls.push(method);assert.equal(method,'run.cancel');assert.equal(input.runId,runId);return store.get('runs',runId);});
 await assert.rejects(works.finish('work'),/lifecycle cleanup is incomplete.*failed-discovery-run/);
 await assert.rejects(works.takeover('work'),/lifecycle cleanup is incomplete.*failed-discovery-run/);
 await assert.rejects(works.rerun('work',{}),/lifecycle cleanup is incomplete.*failed-discovery-run/);
 assert.deepEqual(calls,['run.cancel','run.cancel','run.cancel']);assert.equal((await store.get<any>('test-works','work')).control,'automatic');
});

test('TestWorks includes authoritative active task ownedRunIds before mission merge',async()=>{
 const {store}=await fixture();const runId='active-discovery-run';
 await store.put('runs',runId,{id:runId,status:'blocked',cleanup:{status:'failed',reason:'active exploration cleanup pending'}});
 await store.put('tasks','active-task',{id:'active-task',kind:'discover',status:'blocked',ownedRunIds:[runId]});
 await store.put('missions','mission',{id:'mission',status:'blocked',activeTaskId:'active-task',runIds:[],discoveryRunIds:[]});
 const work:any={id:'work',projectId:'project',entries:[{kind:'mission',id:'mission'}]};let retries=0;
 const works=new TestWorks(store,async(method,input)=>{assert.equal(method,'run.cancel');assert.equal(input.runId,runId);retries++;const run=await store.get<any>('runs',runId);run.cleanup={status:'complete'};await store.put('runs',runId,run);return run;});
 await (works as any).stop(work);assert.equal(retries,1);assert.deepEqual((await store.get<any>('missions','mission')).discoveryRunIds,[]);
});

test('invalid server drain timeout rejects before leasing and a valid server can reuse the same root',async()=>{
 const {root}=await fixture('lifecycle-invalid-drain-timeout-');
 await assert.rejects(startServer(root,0,{requestDrainTimeoutMs:0}),/requestDrainTimeoutMs must be a positive finite number/);
 const app=await startServer(root);assert.equal(app.server.listening,true);await app.close();assert.equal(app.server.listening,false);
});

test('server drain timeout preserves listener and lease and allows a later close retry',async()=>{
 const {root}=await fixture('lifecycle-server-drain-');const app=await startServer(root,0,{requestDrainTimeoutMs:60});let enter!:()=>void,release!:()=>void;
 const entered=new Promise<void>(resolve=>{enter=resolve}),gate=new Promise<void>(resolve=>{release=resolve;});
 app.service.call=async()=>{enter();await gate;return{ok:true};};
 const request=fetch(app.url+'/api/call',{method:'POST',headers:{authorization:'Bearer '+app.token,'content-type':'application/json'},body:JSON.stringify({method:'synthetic.hang',input:{}})});await entered;
 await assert.rejects(app.close(),/listener and workspace lease are retained/);assert.equal(app.server.listening,true);
 const second=new Store(root);await second.init();await assert.rejects(acquireServiceLease(second),/已有 MTest 服务正在使用/);
 const ping=await fetch(app.url);assert.notEqual(ping.status,503);
 release();assert.equal((await request).status,200);await app.close();assert.equal(app.server.listening,false);
 const reopened=await startServer(root,0,{requestDrainTimeoutMs:200});await reopened.close();
});

async function electronHarness(close:()=>Promise<void>){
 const source=await readFile(path.resolve(process.cwd(),'electron/main.cjs'),'utf8');const handlers=new Map<string,(event:any)=>void>();let quits=0,allowed=0,errors=0,shows=0;
 const app={setName:()=>{},isPackaged:false,whenReady:()=>new Promise<void>(()=>{}),on:(name:string,callback:(event:any)=>void)=>handlers.set(name,callback),quit:()=>{quits++;let prevented=false;handlers.get('before-quit')?.({preventDefault:()=>{prevented=true;}});if(!prevented)allowed++;}};
 const electron={app,BrowserWindow:class{},ipcMain:{handle:()=>{}},dialog:{showErrorBox:()=>{errors++;},showOpenDialog:async()=>({canceled:true,filePaths:[]})},shell:{openExternal:async()=>{}}};
 const realRequire=createRequire(path.resolve(process.cwd(),'electron/main.cjs')),fakeProcess={platform:'linux',env:{...process.env}};const context=vm.createContext({require:(name:string)=>name==='electron'?electron:realRequire(name),process:fakeProcess,__dirname:path.resolve(process.cwd(),'electron'),console,mockBackend:{close},mockWindow:{isDestroyed:()=>false,show:()=>{shows++;}},setTimeout,clearTimeout});
 vm.runInContext(source,context,{filename:'electron/main.cjs'});vm.runInContext('backend = mockBackend; window = mockWindow;',context);
 const windowClose=vm.runInContext('handleWindowClose',context) as (event:any)=>void;
 return{handlers,windowClose,exportGate:(abort:AbortController,done:Promise<void>)=>{(context as any).mockExport={abort,done};vm.runInContext("fileExports.set('fixture',mockExport)",context);},stats:()=>({quits,allowed,errors,shows})};
}

test('Electron prevents every window close while cleanup is pending and retries a failed close',async()=>{
 let resolveClose!:(value?:void)=>void;let calls=0;const gate=new Promise<void>(resolve=>{resolveClose=resolve;});
 const first=await electronHarness(()=>{calls++;return gate;});let prevented=0;
 first.windowClose({preventDefault:()=>prevented++});first.windowClose({preventDefault:()=>prevented++});
 assert.equal(prevented,2);assert.equal(first.stats().quits,1);await Promise.resolve();assert.equal(calls,1);
 resolveClose();await new Promise(resolve=>setImmediate(resolve));assert.equal(calls,1);assert.deepEqual(first.stats(),{quits:2,allowed:1,errors:0,shows:0});
 let failures=0;const retry=await electronHarness(async()=>{failures++;if(failures===1)throw Error('temporary cleanup failure');});
 const closeWindow=()=>{let prevented=0;retry.windowClose({preventDefault:()=>prevented++});return prevented;};
 assert.equal(closeWindow(),1);await new Promise(resolve=>setImmediate(resolve));assert.equal(retry.stats().errors,1);
 assert.equal(closeWindow(),1);await new Promise(resolve=>setImmediate(resolve));assert.equal(failures,2);assert.equal(retry.stats().allowed,1);
 let allowedClosePrevented=0;retry.windowClose({preventDefault:()=>allowedClosePrevented++});assert.equal(allowedClosePrevented,0);
});
test('Electron aborts exports and waits for their actual settlement before closing backend or quitting',async()=>{
 let closeCalls=0,release!:()=>void;const held=new Promise<void>(resolve=>{release=resolve;}),abort=new AbortController(),fixture=await electronHarness(async()=>{closeCalls++;});
 fixture.exportGate(abort,held);fixture.windowClose({preventDefault:()=>{}});await new Promise(resolve=>setImmediate(resolve));
 assert.equal(abort.signal.aborted,true);assert.equal(closeCalls,0);assert.equal(fixture.stats().allowed,0);release();await new Promise(resolve=>setImmediate(resolve));assert.equal(closeCalls,1);assert.equal(fixture.stats().allowed,1);
});
