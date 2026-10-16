import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,rm,writeFile,readFile} from 'node:fs/promises';
import {stripTypeScriptTypes} from 'node:module';
import os from 'node:os';
import path from 'node:path';
import {DevicePool,FrameSourcePool,UnknownActionOutcomeError,DeviceBusyError,type Device,type Driver,type DeviceFrameSource,type Observation} from '@vilox/device/integration';
import {FrameRecording} from '../../packages/device/dist/frame-recording.js';
import {CaseExecutor,CaseSchema,CheckSchema,EvidenceCollector,ProjectSchema,RunSpecSchema,TestPlanSchema,ReportBuilder,VerdictEngine,WrightCorePolicy,RunCoordinator,testDefinitionHash,createScenario,RuleSchema,type ExplorationModel} from '@vilox/wright';
import {Store} from '../store.js';
import {Service} from '../service.js';
import {NetworkWorker,type NetworkWorkerOptions} from '../network.js';
import {request as httpRequest} from 'node:http';
import {reportTrace} from '../report-trace.js';

const now=()=>new Date().toISOString(),tick=()=>new Promise<void>(resolve=>setImmediate(resolve));
const deferred=<T=void>()=>{let resolve!:(value:T)=>void;const promise=new Promise<T>(r=>resolve=r);return{promise,resolve};};
const appId='dev.vilox.final',device=(index:number):Device=>({id:'final_'+index,name:'Fixture '+index,kind:'simulator',platform:'android',status:'device'});
const png=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aZxkAAAAASUVORK5CYII=','base64');
async function workspace(){const root=await mkdtemp(path.join(os.tmpdir(),'vilox-final-')),store=new Store(root);await store.init();return{root,store,close:async()=>{store.close();await rm(root,{recursive:true,force:true});}};}
const frame=(sequence:number)=>({sequence,receivedAt:now(),mimeType:'image/png' as const,bytes:png});

await test('frame leases track each consumer independently even when preview reads every producer frame',async()=>{
 const pool=new FrameSourcePool();let sequence=1,closes=0;
 const source:DeviceFrameSource={deviceId:'frames',source:'fixture',mode:'continuous',latest:()=>frame(sequence),next:async()=>frame(sequence),droppedFrames:()=>0,close:async()=>{closes++;}};
 const preview=await pool.open(()=>source),recording=await pool.open(()=>source);
 preview.latest();await recording.next();for(sequence=2;sequence<=6;sequence++)preview.latest();sequence=6;await recording.next();
 assert.deepEqual(preview.quality!(),{deliveredFrames:6,skippedFrames:0,lastSequence:6,sourceDroppedFrames:0});
 assert.deepEqual(recording.quality!(),{deliveredFrames:2,skippedFrames:4,lastSequence:6,sourceDroppedFrames:0});
 recording.latest();assert.equal(recording.quality!().deliveredFrames,2);sequence=5;assert.throws(()=>recording.latest(),/regressing/);
 await preview.close();assert.equal(closes,0);await recording.close();assert.equal(closes,1);assert.equal(recording.quality!().skippedFrames,4);
});
for(const method of ['next','captureFresh'] as const)await test(`closed consumer cannot accept a late ${method} while another lease stays live`,async()=>{
 const pool=new FrameSourcePool(),read=deferred<ReturnType<typeof frame>>();let closes=0;
 const source:DeviceFrameSource={deviceId:'frames',source:'fixture',mode:'continuous',latest:()=>undefined,next:()=>read.promise,captureFresh:()=>read.promise,close:async()=>{closes++;}};
 const first=await pool.open(()=>source),other=await pool.open(()=>source),pending=first[method]!();await first.close();read.resolve(frame(1));await assert.rejects(pending,/lease closed/);
 assert.equal(first.quality!().deliveredFrames,0);assert.equal(closes,0);await other.close();assert.equal(closes,1);
});

await test('recording reports partial when its own writes skip sequences, despite source-wide zero loss',async()=>{
 const f=await workspace(),prior=process.env.VILOX_FFMPEG_PATH;let second!:()=>void,reads=0;
 const received=deferred();const executable=path.join(f.root,'encoder.cjs');
 await writeFile(executable,'#!/usr/bin/env node\nrequire("node:fs").writeFileSync(process.argv.at(-1),Buffer.alloc(64));process.stdin.resume();\n',{mode:0o700});process.env.VILOX_FFMPEG_PATH=executable;
 const source:DeviceFrameSource={deviceId:'record',source:'fixture',mode:'continuous',latest:()=>undefined,next:async request=>{if(++reads===1)return frame(1);if(reads===2)return frame(4);received.resolve();return new Promise((_resolve,reject)=>{second=()=>reject(request?.signal?.reason);request?.signal?.addEventListener('abort',second,{once:true});});},quality:()=>({deliveredFrames:4,skippedFrames:0,lastSequence:4}),close:async()=>{}};
 try{const recording=new FrameRecording(f.store,'record-run',async()=>source);await recording.start();await received.promise;const result=await recording.stop();assert.equal(result.completeness,'partial');assert.equal(result.quality?.skippedFrames,2);assert.equal(result.quality?.deliveredFrames,2);assert.match(result.reason!,/skipped 2/);const saved=JSON.parse(await readFile(f.store.file(result.artifacts.find(p=>p.endsWith('.json'))!),'utf8'));assert.equal(saved.quality.skippedFrames,2);}
 finally{if(prior===undefined)delete process.env.VILOX_FFMPEG_PATH;else process.env.VILOX_FFMPEG_PATH=prior;await f.close();}
});

await test('preview publishes wait/activity status without pixels and rejects stale same-stream frames',async()=>{
 const {ScreenPreview}=await import('data:text/javascript;base64,'+Buffer.from(stripTypeScriptTypes(await readFile(new URL('../../web/src/screen-preview.ts',import.meta.url),'utf8'))).toString('base64'));
 const scheduled:(()=>void)[]=[],status:any[]=[],pixels:any[]=[],errors:string[]=[];let reads=0;
 const preview=new ScreenPreview({request:async(input:any)=>({sessionId:'session',streamId:'stream',paused:false,stopped:false,quality:{deliveredFrames:1,skippedFrames:2},activity:{pendingWork:1,requiresObservation:true,outcomeUnknown:false,cleanupPending:false,semanticObservationAt:now()},...(input.action==='frame'?(++reads===1?{waiting:{code:'FRAME_WAIT_TIMEOUT',afterSequence:0,timeoutMs:10}}:{frame:{sequence:1,screenshot:'pixels',mimeType:'image/png'}}):{})}),pixels:(v:any)=>pixels.push(v),status:(v:any)=>status.push(v),error:(e:string)=>errors.push(e),schedule:(f:()=>void)=>{scheduled.push(f);return scheduled.length;},cancel:()=>{}});
 await preview.configure('session',true);scheduled.shift()!();await tick();assert.equal(status.at(-1).waiting.code,'FRAME_WAIT_TIMEOUT');assert.equal(status.at(-1).activity.pendingWork,1);assert.equal(pixels.some(v=>v?.frame),false);
 scheduled.shift()!();await tick();assert.equal(pixels.at(-1).frame.sequence,1);scheduled.shift()!();await tick();assert.match(errors.at(-1)!,/stale/);assert.equal(pixels.at(-1),undefined);await preview.configure(undefined,false);
});

for(const count of [4,5,6,8])await test(`${count} device acquisitions overlap; one stalled device does not block the other ${count-1}`,{timeout:5000},async()=>{
 const f=await workspace(),devices=Array.from({length:count},(_,i)=>device(i)),gate=deferred(),started=new Set<string>(),released=new Set<string>();
 const pool=new DevicePool({list:async()=>devices,open:()=>{throw Error('unused');},acquire:async(_store,id)=>{assert.equal(started.has(id),false);started.add(id);if(id===devices[0]!.id)await gate.promise;return async()=>{released.add(id);};}});
 const pending=devices.map(d=>pool.reserve(f.store,{id:d.id},{timeoutMs:3000}));let firstDone=false;void pending[0]!.then(()=>{firstDone=true;});
 try{const ready=await Promise.all(pending.slice(1));assert.equal(started.size,count);assert.equal(firstDone,false);assert.equal(pool.inventory.length,count-1);gate.resolve();const first=await pending[0]!;assert.equal(new Set([first,...ready].map(r=>r.sessionId)).size,count);await Promise.all([first,...ready].map(r=>r.releaseUnclaimed()));assert.equal(released.size,count);}
 finally{gate.resolve();pool.close();await Promise.allSettled(pending);await pool.closeReservations();await f.close();}
});

await test('same-device requests stay FIFO while other-device cancellation settles independently',async()=>{
 const f=await workspace(),gate=deferred(),entered=deferred(),abort=new AbortController();let lateRelease=0;const order:string[]=[];
 const pool=new DevicePool({list:async()=>[device(0),device(1)],open:()=>{throw Error('unused');},acquire:async(_s,id,session)=>{order.push(session!);if(id===device(1).id){entered.resolve();await gate.promise;}return async()=>{if(id===device(1).id)lateRelease++;};}});
 const first=await pool.reserve(f.store,{id:device(0).id},{sessionId:'first'}),second=pool.reserve(f.store,{id:device(0).id},{sessionId:'second'}),third=pool.reserve(f.store,{id:device(0).id},{sessionId:'third'}),late=pool.reserve(f.store,{id:device(1).id},{signal:abort.signal,sessionId:'late'});let settled=false;void late.catch(()=>{settled=true;});
 try{await entered.promise;abort.abort(Error('cancel late'));await tick();assert.equal(settled,false);await first.releaseUnclaimed();const next=await second;assert.equal(next.sessionId,'second');assert.equal(order.includes('third'),false);await next.releaseUnclaimed();await(await third).releaseUnclaimed();gate.resolve();await assert.rejects(late,/cancel late/);assert.equal(lateRelease,1);assert.deepEqual(order.filter(s=>s!=='late'),['first','second','third']);}
 finally{gate.resolve();pool.close();await pool.closeReservations();await f.close();}
});

await test('an external device conflict may choose another matching device without retry polling',async()=>{
 const f=await workspace();const calls:string[]=[];
 const pool=new DevicePool({list:async()=>[device(0),device(1)],open:()=>{throw Error('unused');},acquire:async(_s,id)=>{calls.push(id);if(id===device(0).id)throw new DeviceBusyError('foreign lease');return async()=>{};}});
 try{const lease=await pool.reserve(f.store,{platform:'android'});assert.equal(lease.device.id,device(1).id);assert.deepEqual(calls,[device(0).id,device(1).id]);await lease.releaseUnclaimed();}
 finally{pool.close();await pool.closeReservations();await f.close();}
});

const project=ProjectSchema.parse({id:'final-project',name:'Final',appId,platform:'android',updatedAt:now()});
class FixtureDriver implements Driver {
 reads=0;actions=0;closes=0;unknown=false;failClose=false;
 constructor(readonly device:Device){}
 async launch(){}async close(){this.closes++;if(this.failClose)throw Error('cleanup unavailable');}
 async observe():Promise<Observation>{return{id:this.device.id+'_obs_'+ ++this.reads,deviceId:this.device.id,at:now(),appId,width:100,height:100,tree:'{}',treeComplete:true,screenshot:png.toString('base64'),elements:[]};}
 async act(){this.actions++;if(this.unknown)throw new UnknownActionOutcomeError('ACK unknown');}
 createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'complete' as const})};}
}
const check={id:'foreground',kind:'foreground',description:'Independent foreground',expected:appId};
function plan(action:unknown,purpose:'business'|'capture'='business'){
 const p=TestPlanSchema.parse({id:'final-plan',projectId:project.id,requestId:'final-request',project:{appId,platform:'android',profileId:project.profileId},title:'Final',sourceHash:'a'.repeat(64),cases:[{id:'case',title:'Case',goal:'Independent proof',steps:[{id:'agent',title:'Act',action}],checks:[check]}],createdAt:now()});const requirements=purpose==='business'?[{id:'requirement',description:'Foreground proved independently',caseId:'case',checkIds:['foreground']}]:[];return {...p,definition:{hash:testDefinitionHash(p,purpose,requirements),purpose,requirements}};
}
function spec(p:ReturnType<typeof plan>,id='final-run',deviceId=device(0).id){return RunSpecSchema.parse({id,projectId:project.id,planId:p.id,deviceId,platform:'android',appId,caseIds:['case'],caseTimeoutMs:3000,suiteTimeoutMs:5000,caseMaxActions:5,captureVideo:false,captureNetwork:false,createdAt:now()});}
const agentAction={type:'agent',goal:'Return to foreground',cache:'off',maxDecisions:4,maxModelCalls:8};
async function agentCase(model:ExplorationModel,unknown=false){const f=await workspace(),p=plan(agentAction),driver=new FixtureDriver(device(0));driver.unknown=unknown;const s=spec(p),collector=new EvidenceCollector(f.store,s.id),executor=new CaseExecutor(driver,collector,new VerdictEngine(new WrightCorePolicy()),s,undefined,undefined,project,new WrightCorePolicy(),model);return{...f,p,s,driver,collector,executor};}

for(const stop of ['model_blocked','decision_budget','no_progress','action_unknown','done'] as const)await test(`Agent persists a typed ${stop} terminal through CaseExecutor without claiming business acceptance`,async()=>{
 let decisions=0;const model:ExplorationModel={decide:async()=>{decisions++;return stop==='model_blocked'?{status:'blocked',reason:'User prerequisite required'}:stop==='decision_budget'?{status:'observe',screenshot:false,reason:'Read once'}:stop==='done'?{status:'done',summary:'Actor done'}:{status:'action',action:{type:'back'},rationale:'Back once'};}};
 const f=await agentCase(model,stop==='action_unknown');try{const result=await f.executor.execute(f.p.cases[0]!,undefined,Date.now()+2500),events=await f.store.events(f.s.id),event=events.find(e=>e.type==='agent_terminal');assert.ok(event);const terminal=(event.data as any).terminal;assert.equal(terminal.reason,stop);assert.equal(terminal.retryInput,false);assert.equal(terminal.businessAcceptance,'not_evaluated');assert.equal(terminal.cleanup,'not_evaluated');assert.equal(terminal.nextAction.operation,'report.trace');assert.ok(decisions<=4);if(stop==='action_unknown'){assert.equal(result.outcome,'action_unknown');assert.equal(f.driver.actions,1);}if(stop==='no_progress')assert.equal(f.driver.actions,1);if(stop==='done'){assert.equal(terminal.status,'actor_completed');assert.equal(result.verdict,'passed');}}
 finally{await f.close();}
});

await test('falsy model errors cannot become actor completion',async()=>{
 const f=await agentCase({decide:async()=>{throw undefined;}});try{await f.executor.execute(f.p.cases[0]!,undefined,Date.now()+2000);const event=(await f.store.events(f.s.id)).find(e=>e.type==='agent_terminal')!;assert.equal((event.data as any).terminal.reason,'execution_failed');assert.equal(f.driver.actions,0);}finally{await f.close();}
});

await test('real coordinator report separates Actor done from required independent check, and trace retains terminal',async()=>{
 const f=await workspace(),driver=new FixtureDriver(device(0)),p=plan(agentAction),s=spec(p);
 try{await f.store.put('test-plans',p.id,p);const report=await new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:{list:async()=>[driver.device],open:()=>driver,acquire:async()=>async()=>{}},model:{decide:async()=>({status:'done',summary:'done'})}}).run(s,project,p);
 assert.equal(report.acceptance?.status,'complete');assert.equal(driver.actions,0);const trace=await reportTrace(f.store,report.id);assert.equal(trace.agentTerminals[0]!.status,'actor_completed');assert.equal(trace.agentTerminals[0]!.businessAcceptance,'not_evaluated');assert.ok(trace.checks[0]!.evidenceIds.length);assert.equal(driver.closes,1);
 const attempt=await f.store.get<any>('run-attempts',report.attemptId),evidence=await f.store.get<any>('evidence-bundles',report.evidenceBundleId),builder=new ReportBuilder();
 for(const mutation of ['no-evidence','foreign-evidence','duplicate-case','duplicate-check','cancelled','failed-cleanup','review-required','actor-only'] as const){const changed=structuredClone(attempt);const result=changed.results[0];if(mutation==='no-evidence')result.checks[0].evidenceIds=[];if(mutation==='foreign-evidence')result.checks[0].evidenceIds=['foreign-observation'];if(mutation==='duplicate-case')changed.results.push(structuredClone(result));if(mutation==='duplicate-check')result.checks.push(structuredClone(result.checks[0]));if(mutation==='cancelled')result.status='cancelled';if(mutation==='failed-cleanup')changed.cleanup.status='failed';if(mutation==='review-required')result.checks[0].reviewRequired=true;if(mutation==='actor-only')result.checks=[];assert.notEqual(builder.build(changed,evidence,undefined,p).acceptance?.status,'complete',mutation);}
 const capture=builder.build(attempt,evidence,undefined,{...p,definition:{...p.definition!,purpose:'capture'}});assert.equal(capture.acceptance?.status,'not_business');assert.throws(()=>builder.build(attempt,{...evidence,attemptId:'foreign'},undefined,p),/another attempt/);
 }finally{await f.close();}
});

for(const count of [4,5,6,8])await test(`${count} concurrent coordinator runs keep evidence, unknown input and cleanup in their own device scopes`,{timeout:7000},async()=>{
 const f=await workspace(),devices=Array.from({length:count},(_,i)=>device(i)),drivers=new Map(devices.map(d=>[d.id,new FixtureDriver(d)])),gate=deferred(),started=new Set<string>(),released=new Set<string>();
 const pool=new DevicePool({list:async()=>devices,open:d=>drivers.get(d.id)!,acquire:async(_s,id)=>{started.add(id);if(started.size===count)gate.resolve();await gate.promise;return async()=>{released.add(id);};}}),p=plan({type:'back'});
 drivers.get(devices[0]!.id)!.unknown=true;
 try{await f.store.put('test-plans',p.id,p);const reports=await Promise.all(devices.map((d,i)=>new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:pool.asAllocator()}).run(spec(p,'concurrent_'+i,d.id),project,p)));assert.equal(reports.length,count);assert.notEqual(reports[0]!.acceptance?.status,'complete');assert.equal(reports[0]!.caseResults[0]!.outcome,'action_unknown');
 const allEvidence=new Set<string>();for(const [i,report] of reports.entries()){const attempt=await f.store.get<any>('run-attempts',report.attemptId),evidence=await f.store.get<any>('evidence-bundles',report.evidenceBundleId);assert.equal(attempt.device.id,devices[i]!.id);for(const id of evidence.observationIds){assert.ok(id.startsWith(devices[i]!.id+'_obs_'));assert.equal(allEvidence.has(id),false);allEvidence.add(id);}assert.equal(drivers.get(devices[i]!.id)!.actions,1);if(i>0)assert.equal(report.acceptance?.status,'complete');}
 assert.equal(released.size,count);assert.equal(pool.inventory.length,0);
 }finally{gate.resolve();pool.close();await pool.closeReservations();await f.close();}
});

await test('eight Service batch groups run real isolated network Mock scopes and independent report checks', {timeout:30000},async()=>{
 const f=await workspace(),devices=Array.from({length:8},(_,i)=>device(i)),entered=new Set<string>(),barrier=deferred(),workers:NetworkWorker[]=[];
 class MockDriver extends FixtureDriver {
  async prepare(){}
  proxy=':0';target='';received:number[]=[];
  async appIdentity(){return{appId,contentIdentity:{algorithm:'sha256',scope:'installed-bundle',digest:'a'.repeat(64),files:1}};}
  platformTransport={platform:'android' as const,shell:async(args:string[])=>{if(args.join(' ')==='settings get global http_proxy')return Buffer.from(this.proxy);if(args.slice(0,4).join(' ')==='settings put global http_proxy'){this.proxy=args[4]!;return Buffer.alloc(0);}throw Error('Unexpected shell '+args.join(' '));},adb:async(args:string[])=>{if(args.slice(0,2).join(' ')==='reverse tcp:0'){this.target=args[2]!;return Buffer.from('45111');}if(args.join(' ')==='reverse --list')return Buffer.from(this.target?'fixture tcp:45111 '+this.target:'');if(args.join(' ')==='reverse --remove tcp:45111'){this.target='';return Buffer.alloc(0);}throw Error('Unexpected ADB '+args.join(' '));}};
  override async act(){this.actions++;entered.add(this.device.id);if(entered.size===devices.length)barrier.resolve();await barrier.promise;
   const wire=await new Promise<Buffer>((resolve,reject)=>{const request=httpRequest({host:'127.0.0.1',port:this.target.slice(4),path:'http://fixture.invalid/search',headers:{Connection:'close'}},response=>{const chunks:Buffer[]=[];response.on('data',chunk=>chunks.push(Buffer.from(chunk)));response.on('error',reject);response.on('end',()=>resolve(Buffer.concat(chunks)));});request.on('error',reject);request.setTimeout(5000,()=>request.destroy(Error('Mock fixture deadline')));request.end();});this.received.push(JSON.parse(wire.toString()).preset);
  }
 }
 const drivers=new Map(devices.map(d=>[d.id,new MockDriver(d)])),held=new Set<string>(),released=new Set<string>();
 const service=new Service(f.store,{profilePlugins:[],modelFactory:()=>undefined,deviceAllocator:{list:async()=>devices,open:d=>drivers.get(d.id)!,acquire:async(_s,id)=>{assert.equal(held.has(id),false);held.add(id);return async()=>{held.delete(id);released.add(id);};}}});
 (service as any).createNetworkWorker=(runId?:string,options?:NetworkWorkerOptions)=>{const worker=new NetworkWorker(f.store,runId,{...options,upstreamEnv:async()=>({})});workers.push(worker);return worker;};
 try{await service.init();const p=await service.call<any>('plan.create',{project:{id:'multi-mock',name:'Multi',platform:'android',appId},request:{projectId:'multi-mock',purpose:'business',requirements:[{id:'mocked',description:'Independent scoped response',caseId:'case',checkIds:['app','mock']}],title:'N devices',goal:'Run each preset in its device scope',cases:[{id:'case',title:'Search',goal:'Response',steps:[{id:'input',title:'Request',action:{type:'back'}}],checks:[{...check,id:'app'},{id:'mock',kind:'mock_hit',description:'Scoped hit',target:'search',ruleId:'search',expected:1,operator:'equals'}]}]}});
 const scenes=devices.map((_,i)=>createScenario('multi-mock','Preset '+i,[RuleSchema.parse({id:'search',host:'fixture.invalid',path:'/search',method:'GET',body:{preset:i}})],[],['case']));for(const scene of scenes)await service.call('scenario.save',scene);
 const batch=await service.call<any>('run.batch',{runs:devices.map((d,i)=>({planId:p.id,deviceId:d.id,scenarioId:scenes[i]!.id})),timeoutMs:15000});
 assert.equal(batch.reports.length,8,JSON.stringify(batch));assert.equal(batch.verdict,'passed',JSON.stringify(batch));assert.equal(entered.size,8);const flows=new Set<string>();
 for(let i=0;i<devices.length;i++){const d=drivers.get(devices[i]!.id)!;assert.deepEqual(d.received,[i]);assert.equal(d.proxy,':0');assert.equal(d.target,'');const ref=batch.reports.find((r:any)=>r.deviceId===d.device.id);const trace=await reportTrace(f.store,ref.reportId);assert.equal(trace.report.acceptance?.status,'complete');assert.equal(trace.attempt.device.id,d.device.id);assert.equal(trace.networkFlowIds.length,1);for(const flow of trace.networkFlowIds){assert.equal(flows.has(flow),false);flows.add(flow);}assert.ok(trace.checks.every((c:any)=>c.evidenceIds.length));}
 assert.equal(flows.size,8);assert.equal(released.size,8);assert.equal(held.size,0);
 }finally{barrier.resolve();await service.close();for(const worker of workers)await worker.stop();await f.close();}
});

await test('zero network count retains its complete evaluated observation window as evidence',async()=>{
 const f=await workspace(),driver=new FixtureDriver(device(0)),p0=plan({type:'observe',screenshot:false,tree:true}),c=CheckSchema.parse({id:'zero',kind:'network_count' as const,description:'No request in declared window',target:'https://fixture.invalid/none',expected:0,operator:'equals' as const});
 const p={...p0,cases:[{...p0.cases[0]!,checks:[c]}]};p.definition={purpose:'business',requirements:[{id:'zero',description:'Absent request',caseId:'case',checkIds:['zero']}],hash:''};p.definition.hash=testDefinitionHash(p,p.definition.purpose,p.definition.requirements);
 try{await f.store.put('test-plans',p.id,p);const report=await new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:{list:async()=>[driver.device],open:()=>driver,acquire:async()=>async()=>{}},trafficFactory:()=>({start:async()=>{},snapshot:async()=>({flows:[],startedAt:now(),observedRequestsComplete:true,inflight:0,droppedFlows:0}),close:async()=>{}})}).run({...spec(p),captureNetwork:true},project,p);
 assert.equal(report.acceptance?.status,'complete',JSON.stringify(report));const trace=await reportTrace(f.store,report.id);assert.ok(trace.rows.some(e=>e.type==='network_assertion_snapshot'));assert.equal(report.caseResults[0]!.checks[0]!.evidenceIds.length,1);
 }finally{await f.close();}
});

for(const stop of ['model_budget','prerequisite','deadline','cancelled','action_budget'] as const)await test(`Agent stops with ${stop} at the existing budget or cancellation boundary`,async()=>{
 const f=await workspace(),driver=new FixtureDriver(device(0)),p=plan({...agentAction,maxModelCalls:stop==='model_budget'?1:8}),controller=new AbortController();let decisions=0;
 const model:ExplorationModel={decide:async(_input,signal)=>{decisions++;if(stop==='deadline'||stop==='cancelled'){if(stop==='cancelled')controller.abort(Error('User cancelled'));return new Promise((_resolve,reject)=>{const abort=()=>reject(signal?.reason);signal?.addEventListener('abort',abort,{once:true});if(signal?.aborted)abort();});}return stop==='action_budget'?{status:'action',action:{type:'back'},rationale:'Back'}:{status:'observe',screenshot:false,reason:'Read'};}};
 const s={...spec(p),caseMaxActions:stop==='action_budget'?1:5},collector=new EvidenceCollector(f.store,s.id),executor=new CaseExecutor(driver,collector,new VerdictEngine(new WrightCorePolicy()),s,undefined,undefined,stop==='prerequisite'?undefined:project,new WrightCorePolicy(),model,undefined,controller.signal);
 try{const result=await executor.execute(p.cases[0]!,undefined,Date.now()+(stop==='deadline'?50:2000)),events=await f.store.events(s.id),terminal=(events.find(e=>e.type==='agent_terminal')?.data as any)?.terminal;assert.equal(terminal?.reason,stop,JSON.stringify({result,events}));assert.equal(terminal?.retryInput,false);assert.ok(decisions<=(stop==='action_budget'?2:1));assert.equal(driver.actions,stop==='action_budget'?1:0);}
 finally{await f.close();}
});

await test('typed Agent stop guidance is visible without matching error text',async()=>{
 const {agentDiagnostic}=await import('data:text/javascript;base64,'+Buffer.from(stripTypeScriptTypes(await readFile(new URL('../../web/src/agent-diagnostic.ts',import.meta.url),'utf8'))).toString('base64'));
 assert.match(agentDiagnostic({type:'agent_terminal',data:{terminal:{reason:'action_unknown',outcomeUnknown:true}}}).guidance,/不要重复操作/);
 assert.match(agentDiagnostic({type:'agent_terminal',data:{terminal:{reason:'done',outcomeUnknown:false}}}).reason,/动作阶段完成/);
 assert.equal(agentDiagnostic({type:'model_call_failed',data:{error:'action_unknown'}}),undefined);
});

await test('Agent may observe and finish after exactly consuming its native action budget',async()=>{
 const f=await workspace(),driver=new FixtureDriver(device(0)),p=plan(agentAction),s={...spec(p),caseMaxActions:1},collector=new EvidenceCollector(f.store,s.id);let decisions=0;
 const executor=new CaseExecutor(driver,collector,new VerdictEngine(new WrightCorePolicy()),s,undefined,undefined,project,new WrightCorePolicy(),{decide:async()=>++decisions===1?{status:'action',action:{type:'back'},rationale:'One action'}:decisions===2?{status:'observe',screenshot:false,reason:'Read back'}:{status:'done',summary:'One acknowledged action and readback'}});
 try{const result=await executor.execute(p.cases[0]!,undefined,Date.now()+2000),terminal=((await f.store.events(s.id)).find(e=>e.type==='agent_terminal')!.data as any).terminal;assert.equal(result.verdict,'passed');assert.equal(terminal.reason,'done');assert.equal(terminal.nativeActions,1);assert.equal(driver.actions,1);assert.equal(decisions,3);}
 finally{await f.close();}
});
