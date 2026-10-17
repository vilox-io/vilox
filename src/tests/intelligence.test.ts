import assert from 'node:assert/strict';
import test from 'node:test';
import {createServer} from 'node:http';
import {crc32,deflateSync} from 'node:zlib';
import {ConfiguredModelProvider} from '../model.js';
import {createModelTransport,ModelTransportError} from '../model-transport.js';
import {mkdtemp,writeFile, rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import type {Action, Device, Observation} from '@vilox/device/protocol';
import type {Driver} from '@vilox/device/integration';
import {
  modelObservation,GroundingDecisionSchema,CaseSchema,TestRequestSchema,
  ExplorationCoordinator,
  WrightCorePolicy,
  ProjectSchema,
  RunCoordinator,
  RunSpecSchema,
  TestPlanSchema,
  freezeExploration,
  type DeviceAllocator,
  type ExplorationDecision,
  type WrightModel,
} from '@vilox/wright';
import {Store} from '../store.js';
import {Service} from '../service.js';

const device: Device = {id: 'device_one', name: 'Phone', platform: 'android', kind: 'physical', status: 'device'};
const project = ProjectSchema.parse({id: 'core_app', name: 'Core App', appId: 'dev.vilox.demo', platform: 'android', updatedAt: new Date().toISOString()});
let sequence = 0;
function observation(): Observation {
  return {id: `obs_${++sequence}`, deviceId: device.id, at: new Date().toISOString(), appId: project.appId, width: 100, height: 200, tree: '{}', treeFormat: 'json', treeComplete: true,
    elements: [{id: 'go', resourceId: 'go', text: 'Go', description: '', className: 'Button', clickable: true, visible: true, enabled: true, bounds: [10, 10, 80, 50]}]};
}
function fixturePng(){const chunk=(name:string,data:Buffer)=>{const result=Buffer.alloc(data.length+12);result.writeUInt32BE(data.length);result.write(name,4);data.copy(result,8);result.writeUInt32BE(crc32(result.subarray(4,8+data.length)),8+data.length);return result;},header=Buffer.alloc(13);header.writeUInt32BE(128);header.writeUInt32BE(128,4);header[8]=8;header[9]=6;const raw=Buffer.alloc(513*128,255);for(let y=0;y<128;y++)raw[y*513]=0;return Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),chunk('IHDR',header),chunk('IDAT',deflateSync(raw)),chunk('IEND',Buffer.alloc(0))]);}
class FakeDriver implements Driver {
  readonly device = device;
  actions: Action[] = [];
  closed = false;
  async launch() { return {mode: 'restarted' as const}; }
  async observe() { return observation(); }
  async act(action: Action) { this.actions.push(action); }
  async close() { this.closed = true; }
  async appIdentity(appId: string) { return {appId, source: 'fixture',contentIdentity:{algorithm:'sha256',scope:'installed-bundle',digest:'a'.repeat(64),files:1}}; }
  async runtimeContext():Promise<Record<string,unknown>> {return{os:'android-fixture',display:'100x200',density:'fixture-density',theme:'fixture-light',font:'1.0',locale:'fixture-en',appLocale:'system'};}
  createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'partial' as const})};}
}
class FakeDevices implements DeviceAllocator {
  released = false;
  constructor(readonly driver: FakeDriver) {}
  async list() { return [device]; }
  open() { return this.driver; }
  async acquire() { return async () => { this.released = true; }; }
}
class ScriptedModel implements WrightModel {
  calls = 0;
  async plan(): Promise<never> { throw new Error('Planning is outside this scripted exploration test'); }
  async decide(): Promise<ExplorationDecision> {
    this.calls++;
    return this.calls === 1
      ? {status: 'action', rationale: 'Tap the observed Go button', action: {type: 'tap', selector: {resourceId: 'go'}, timeoutMs: 1000}}
      : {status: 'done', summary: 'Reached the intended state'};
  }
}

await test('ViloxWright exploration uses guarded semantic actions and freezes only reviewed checks', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vilox-wright-')), store = new Store(root); await store.init();
  const driver = new FakeDriver(), devices = new FakeDevices(driver), model = new ScriptedModel(), profile = new WrightCorePolicy();
  try {
    const trace = await new ExplorationCoordinator(store, profile, model, {deviceAllocator: devices}).explore({projectId: project.id, deviceId: device.id, goal: 'Tap Go', constraints: [], maxDecisions: 3, maxActions: 2, timeoutMs: 10000, restartApp: true}, project);
    assert.equal(trace.status, 'completed');
    assert.equal(trace.steps.length, 1);
    assert.equal(driver.actions.length, 1);
    assert.equal(driver.actions[0]?.type, 'tap');
    assert.equal(trace.cleanup.status, 'complete');
    assert.equal(trace.graph?.coverage.uniqueStates, 1, 'Fixture tap keeps the same state fingerprint');
    assert.equal(trace.graph?.coverage.transitions, 1);
    assert.equal(trace.graph?.coverage.maxDepth, 0, 'A self-loop is not a deeper state');
    assert.equal(trace.graph?.edges[0]?.outcome, 'completed');
    assert.equal(trace.graph?.failures.length, 0);
    assert.equal(devices.released, true);
    assert.equal(driver.closed, true);
    assert.equal(Object.hasOwn(trace, 'verdict'), false);
    const frozen = freezeExploration({explorationId: trace.id, title: 'Frozen Go flow', checks: [{id: 'foreground', kind: 'foreground', description: 'App remains foreground', target: project.appId, expected: project.appId}], sourceIds: []}, trace, project, profile);
    assert.equal(frozen.plan.project.profileId, undefined);
    assert.equal(frozen.plan.cases[0]?.steps.length, 1);
    assert.equal(frozen.plan.cases[0]?.checks[0]?.expected, project.appId);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('ViloxWright refuses to freeze a completed exploration with no acknowledged action', () => {
  const profile = new WrightCorePolicy(), now = new Date().toISOString();
  const trace: any = {id: 'exploration_empty', projectId: project.id, project: {appId: project.appId, platform: project.platform, profileId: project.profileId}, device, goal: 'Observe only', constraints: [], status: 'completed', steps: [], observationIds: ['obs_empty'], summary: 'done', startedAt: now, endedAt: now, cleanup: {status: 'complete'}};
  assert.throws(() => freezeExploration({explorationId: trace.id, title: 'Empty', checks: [{id: 'foreground', kind: 'foreground', description: 'foreground', target: project.appId, expected: project.appId}]}, trace, project, profile), /acknowledged actions/);
});

await test('exploration graph keeps blocked decisions separate from completed action edges', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vilox-wright-graph-blocked-')), store = new Store(root); await store.init();
  const model: WrightModel = {async plan(): Promise<never> {throw Error('unused');}, async decide(): Promise<ExplorationDecision> {return {status: 'blocked', reason: 'No safe target is visible'};}};
  try {
    const trace = await new ExplorationCoordinator(store, new WrightCorePolicy(), model, {deviceAllocator: new FakeDevices(new FakeDriver())}).explore({projectId: project.id, deviceId: device.id, goal: 'Find a safe target', maxDecisions: 1}, project);
    assert.equal(trace.status, 'blocked');
    assert.equal(trace.graph?.coverage.uniqueStates, 1);
    assert.equal(trace.graph?.coverage.transitions, 0);
    assert.equal(trace.graph?.coverage.blocked, 1);
    assert.equal(trace.graph?.failures[0]?.kind, 'blocked');
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('Service exposes scripted exploration and freeze without external model credentials', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vilox-service-explore-')), store = new Store(root);
  const driver = new FakeDriver(), devices = new FakeDevices(driver), model = new ScriptedModel();
  const service = new Service(store, {deviceAllocator: devices, modelFactory: () => model});
  const {updatedAt: _updatedAt, ...projectInput} = project;
  try {
    await service.init();
    await service.call('project.save', projectInput);
    const trace: any = await service.call('exploration.execute', {projectId: project.id, deviceId: device.id, goal: 'Tap Go', constraints: [], maxDecisions: 3, maxActions: 2, timeoutMs: 10000, restartApp: true});
    const plan: any = await service.call('exploration.freeze', {explorationId: trace.id, title: 'Service frozen flow', checks: [{id: 'foreground', kind: 'foreground', description: 'App remains foreground', target: project.appId, expected: project.appId}], sourceIds: []});
    const report:any=await service.call('run.execute',{planId:plan.id,deviceId:device.id,restartApp:true});
    assert.equal(trace.status, 'completed');
    assert.equal(plan.cases[0]?.steps[0]?.action.type, 'tap');
    assert.equal(report.verdict,'passed');
    assert.equal((await service.call('exploration.list') as any[]).length, 1);
  } finally { await service.close();store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('Wright agent steps replay a clean semantic trace with zero model calls', async () => {
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-agent-replay-')),store=new Store(root);await store.init();const profile=new WrightCorePolicy(),createdAt=new Date().toISOString();
  const plan=TestPlanSchema.parse({id:'plan_agent',requestId:'request_agent',projectId:project.id,project:{appId:project.appId,platform:project.platform},title:'Agent replay',sourceHash:'a'.repeat(64),createdAt,cases:[{id:'agent_case',title:'Agent case',goal:'Tap Go',tags:[],dependsOn:[],preconditions:[],constraints:[],unresolved:[],sourceIds:[],steps:[{id:'agent_step',title:'Find Go',action:{type:'agent',goal:'Tap the Go button and finish',constraints:[],maxDecisions:3,cache:'fallback'}}],checks:[{id:'foreground',kind:'foreground',description:'App remains foreground',target:project.appId,expected:project.appId}]}]});
  const spec=(id:string)=>RunSpecSchema.parse({id,projectId:project.id,planId:plan.id,caseIds:['agent_case'],deviceId:device.id,appId:project.appId,platform:'android',captureNetwork:false,captureVideo:false,restartApp:true,suiteTimeoutMs:30000,caseMaxActions:10,createdAt:new Date().toISOString()});
  try{
    const firstModel=new ScriptedModel(),firstDriver=new FakeDriver();const first=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(firstDriver),model:firstModel,environmentSignature:'a'.repeat(64)}).run(spec('run_agent_one'),project,plan);assert.equal(first.verdict,'passed');assert.equal(firstModel.calls,2);assert.equal((await store.keys('action-traces')).length,1);assert.equal((await store.keys('agent-trace-indexes')).length,1);assert.ok((await store.events(first.attemptId)).some(event=>event.type==='agent_replay_miss'&&(event.data as any).reason==='no_record'));
    const replayModel:WrightModel={async plan():Promise<never>{throw Error('unused');},async decide():Promise<never>{throw Error('model must not be called on replay');}};const replayDriver=new FakeDriver();const second=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(replayDriver),model:replayModel,environmentSignature:'a'.repeat(64)}).run({...spec('run_agent_two'),agentCache:'strict'},project,plan);assert.equal(second.verdict,'passed');assert.equal(replayDriver.actions.length,1);
    const events=await store.events(second.attemptId);assert.equal(events.some(event=>event.type==='model_call_started'),false);assert.equal(events.some(event=>event.type==='agent_replay_completed'),true);
    class ChangedStartDriver extends FakeDriver{override async observe(){const value=observation();value.elements[0]!.text='Changed start';return value;}}
    const changedModel=new ScriptedModel(),changed=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(new ChangedStartDriver()),model:changedModel,environmentSignature:'a'.repeat(64)}).run(spec('run_agent_changed_start'),project,plan);assert.equal(changed.verdict,'passed');assert.equal(changedModel.calls,2);assert.ok((await store.events(changed.attemptId)).some(event=>event.type==='agent_replay_miss'&&(event.data as any).reason==='start_observation_changed'));
    class ChangedContextDriver extends FakeDriver{override async runtimeContext(){return{...await super.runtimeContext(),locale:'fixture-fr'};}}
    const nativeModel=new ScriptedModel(),native=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(new ChangedContextDriver()),model:nativeModel,environmentSignature:'a'.repeat(64)}).run(spec('run_agent_changed_context'),project,plan);assert.equal(native.verdict,'passed');assert.equal(nativeModel.calls,2);assert.ok((await store.events(native.attemptId)).some(event=>event.type==='agent_replay_miss'&&(event.data as any).reason==='environment_changed'));
    class UnknownContextDriver extends FakeDriver{override async runtimeContext(){return{...await super.runtimeContext(),locale:null};}}
    class FailedContextDriver extends FakeDriver{reads=0;override async runtimeContext():Promise<Record<string,unknown>>{this.reads++;throw Error('Native context read failed');}}
    for(const [name,unknown] of [['unknown',new UnknownContextDriver()],['failed',new FailedContextDriver()]] as const){
      const refused=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(unknown),model:replayModel,environmentSignature:'a'.repeat(64)}).run({...spec('run_agent_'+name+'_context'),agentCache:'strict'},project,plan);assert.equal(refused.verdict,'blocked');assert.equal(unknown.actions.length,0);const events=await store.events(refused.attemptId);assert.ok(events.some(event=>event.type==='agent_replay_miss'&&(event.data as any).reason==='environment_identity_unavailable'));if(unknown instanceof FailedContextDriver){assert.equal(unknown.reads,1);assert.ok(events.some(event=>event.type==='runtime_context_unavailable'&&(event.data as any).reason==='native_read_failed'));}
    }
    const absent=new FakeDriver();Object.defineProperty(absent,'runtimeContext',{value:undefined});const missing=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(absent),model:replayModel,environmentSignature:'a'.repeat(64)}).run({...spec('run_agent_missing_context'),agentCache:'strict'},project,plan);assert.equal(missing.verdict,'blocked');assert.equal(absent.actions.length,0);
    const before=(await store.keys('action-traces')).length,noCacheModel=new ScriptedModel(),withoutIdentity=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(new FailedContextDriver()),model:noCacheModel,environmentSignature:'a'.repeat(64)}).run(spec('run_agent_uncacheable'),project,plan);assert.equal(withoutIdentity.verdict,'passed');assert.equal(noCacheModel.calls,2);assert.equal((await store.keys('action-traces')).length,before);
  }finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('model observation budgets expose truncation and preserve ancestry instead of claiming complete evidence',()=>{
  const original=observation(),element=original.elements[0]!;
  original.elements=Array.from({length:1200},(_,index)=>({...element,id:String(index),parentId:index?String(index-1):undefined,text:'x'.repeat(3000)}));
  const projected=modelObservation(original);assert.equal(projected.treeComplete,false);assert.ok(projected.omittedElements>0);assert.ok(projected.truncatedFields>0);assert.equal(projected.elements[1]!.parentId,'0');assert.equal(original.elements[0]!.text.length,3000);
  assert.equal(modelObservation({...observation(),screenshot:'pixels'},false).screenshot,undefined);
});

await test('Responses adapter sends image content separately and gives the reviewer no actor history',async()=>{
  const requests:any[]=[];let malformed=false;
  const planned=CaseSchema.parse({id:'planned',title:'Open',goal:'Open',steps:[{id:'step',title:'Back',action:{type:'back'}}],checks:[{id:'check',kind:'foreground',description:'Correct app',expected:project.appId}]});
  const server=createServer(async(request,response)=>{
    const chunks:Buffer[]=[];for await(const chunk of request)chunks.push(Buffer.from(chunk));
    const body=JSON.parse(Buffer.concat(chunks).toString());requests.push(body);
    const value=malformed?{status:'action',rationale:'Invalid action',action:{type:'invented'}}:body.instructions.includes('You design executable')?{cases:[planned],unresolved:[]}:body.text.format.name==='vilox_observation_review'?{observationId:'obs-api',verdict:'inconclusive',reason:'Not enough visible evidence',evidence:'Only a pixel is visible'}:{status:'done',summary:'Exploration ended'};
    response.setHeader('content-type','application/json');response.end(JSON.stringify({id:'resp_mock',object:'response',status:'completed',output:[{id:'msg_mock',type:'message',role:'assistant',status:'completed',content:[{type:'output_text',text:JSON.stringify(value),annotations:[]}]}],usage:{input_tokens:12,output_tokens:8,total_tokens:20}}));
  });
  await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));
  try{
    const address=server.address() as {port:number};
    const provider=new ConfiguredModelProvider({provider:'openai',model:'fixture-model',baseUrl:`http://127.0.0.1:${address.port}/v1`,apiKeyEnv:'FIXTURE_KEY',maxOutputTokens:1024},new WrightCorePolicy(),()=> 'local-test-key');
    const observed=modelObservation({...observation(),id:'obs-api',screenshot:'pixel-base64'});
    await provider.decide({project,goal:'Open detail',constraints:[],observation:observed,history:[{action:'actor history',outcome:'completed'}],remainingDecisions:1,remainingActions:1,profileInstructions:[]});
    const review=await provider.review({project:{appId:project.appId,platform:project.platform},expectation:'Detail is visible',observation:observed});
    assert.equal(review.verdict,'inconclusive');assert.equal(requests.length,2);
    for(const body of requests){const content=body.input.find((entry:any)=>entry.role==='user').content;assert.equal(content.length,2);assert.equal(content[1].type,'input_image');assert.equal(content[1].image_url,'data:image/png;base64,pixel-base64');assert.equal('screenshot' in JSON.parse(content[0].text).observation,false);assert.equal(body.store,false);if(body.text.format.type==='json_object')assert.match(body.input.find((entry:any)=>entry.role==='developer').content,/JSON/);}
    const reviewer=JSON.parse(requests[1].input.find((entry:any)=>entry.role==='user').content[0].text);assert.equal('history' in reviewer,false);assert.equal('goal' in reviewer,false);assert.equal(provider.telemetry()?.inputTokens,12);
    const request=TestRequestSchema.parse({id:'request_api',projectId:project.id,title:'Open',goal:'Open',createdAt:new Date().toISOString()});
    assert.equal((await provider.plan(project,request))[0]!.id,'planned');
    malformed=true;await assert.rejects(provider.decide({project,goal:'Open',constraints:[],observation:observed,history:[],remainingDecisions:1,remainingActions:1,profileInstructions:[]}));
  }finally{server.closeAllConnections();await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}
});

await test('visual exploration binds one frame, freezes an image anchor and refuses altered anchor bytes',async()=>{
 const png=fixturePng();
 class VisualDriver extends FakeDriver{override async observe(){return{...observation(),screenshot:png.toString('base64')};}}
 let decisions=0;const model:WrightModel={plan:async()=>[],decide:async input=>++decisions===1?{status:'action',rationale:'Tap the observed canvas region',action:{type:'tap_visual',observationId:input.observation.id,imageHash:input.observation.imageHash!,x:.5,y:.5}}:{status:'done',summary:'Action acknowledged'}};
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-visual-')),store=new Store(root);await store.init();const profile=new WrightCorePolicy(),driver=new VisualDriver();
 try{
  const trace=await new ExplorationCoordinator(store,profile,model,{deviceAllocator:new FakeDevices(driver)}).explore({projectId:project.id,deviceId:device.id,goal:'Tap observed region'},project);assert.equal(trace.status,'completed');assert.equal(driver.actions[0]!.type,'tap_point');
  const frozen=freezeExploration({explorationId:trace.id,title:'Visual replay',checks:[{id:'foreground',kind:'foreground',description:'App stays foreground',expected:project.appId}]},trace,project,profile);
  const action=frozen.plan.cases[0]!.steps[0]!.action;assert.equal(action.type,'tap_image');if(action.type!=='tap_image')throw Error('Expected image anchor');
  const spec=RunSpecSchema.parse({id:'visual_run',projectId:project.id,planId:frozen.plan.id,caseIds:frozen.plan.cases.map(c=>c.id),deviceId:device.id,appId:project.appId,platform:project.platform,suiteTimeoutMs:30000,caseMaxActions:3,createdAt:new Date().toISOString()});
  const replay=new VisualDriver();const passed=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(replay)}).run(spec,project,frozen.plan);assert.equal(passed.verdict,'passed');assert.equal(replay.actions.length,1);
  await writeFile(store.file(action.reference),Buffer.from('changed artifact'));
  const refused=new VisualDriver();const blocked=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(refused)}).run({...spec,id:'visual_changed'},project,frozen.plan);assert.notEqual(blocked.verdict,'passed');assert.equal(refused.actions.length,0);
 }finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('deep visual focus maps crop coordinates across screenshot DPR before freezing',async()=>{
 const png=fixturePng();class FocusDriver extends FakeDriver{override async observe():Promise<Observation>{const value=observation();return{...value,width:64,height:64,elements:[{...value.elements[0]!,bounds:[10,10,50,30]}],screenshot:png.toString('base64'),screenshotWidth:128,screenshotHeight:128};}}
 let turns=0,focusedSize:{width:number;screenshotWidth?:number}|undefined;const model:WrightModel={plan:async()=>[],decide:async input=>{turns++;if(input.history.length)return{status:'done',summary:'Focused action acknowledged'};if(!input.observation.visualFrame)return{status:'focus',observationId:input.observation.id,imageHash:input.observation.imageHash!,region:{x:.25,y:.25,width:.5,height:.5},reason:'Inspect the central target at higher resolution'};focusedSize={width:input.observation.width,screenshotWidth:input.observation.screenshotWidth};return{status:'action',rationale:'Tap the focused center',action:{type:'tap_visual',observationId:input.observation.id,imageHash:input.observation.imageHash!,x:.5,y:.5}};}};
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-focused-')),store=new Store(root);await store.init();const driver=new FocusDriver(),profile=new WrightCorePolicy();
 try{const trace=await new ExplorationCoordinator(store,profile,model,{deviceAllocator:new FakeDevices(driver)}).explore({projectId:project.id,deviceId:device.id,goal:'Use a focused visual target',maxDecisions:4},project);assert.equal(trace.status,'completed');assert.equal(turns,3);assert.deepEqual(focusedSize,{width:32,screenshotWidth:64});assert.equal(driver.actions[0]!.type,'tap_point');if(driver.actions[0]!.type!=='tap_point')throw Error('point');assert.equal(driver.actions[0]!.x,.5);assert.equal(driver.actions[0]!.y,.5);assert.equal(trace.steps[0]!.action.type,'tap_visual');
  const events=await store.events(trace.id);assert.ok(events.some(event=>event.type==='visual_focus'&&(event.data as any).depth===1));
  const frozen=freezeExploration({explorationId:trace.id,title:'Focused visual',checks:[{id:'foreground',kind:'foreground',description:'App stays foreground',expected:project.appId}]},trace,project,profile),action=frozen.plan.cases[0]!.steps[0]!.action;assert.equal(action.type,'tap_image');if(action.type==='tap_image'){assert.equal(action.x,.5);assert.equal(action.y,.5);assert.equal(action.imageHash,trace.screenshots[trace.steps[0]!.beforeObservationId]!.sha256);}
 }finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('planned Agent checkpoints gate progress, replay rechecks evidence and App changes invalidate the trace',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-planned-agent-')),store=new Store(root);await store.init();const profile=new WrightCorePolicy(),createdAt=new Date().toISOString();
 const plan=TestPlanSchema.parse({id:'planned_agent',requestId:'request',projectId:project.id,project:{appId:project.appId,platform:project.platform},title:'Planned',sourceHash:'b'.repeat(64),createdAt,cases:[{id:'task',title:'Task',goal:'Go',steps:[{id:'agent',title:'Agent',action:{type:'agent',goal:'Complete the task',strategy:'planned',cache:'fallback',maxModelCalls:12,maxDecisions:6}}],checks:[{id:'foreground',kind:'foreground',description:'App',expected:project.appId}]}]});
 class ReviewedDriver extends FakeDriver{override async observe(){return{...observation(),screenshot:'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aZxkAAAAASUVORK5CYII='};}}
 const run=async(id:string,model:WrightModel,driver=new ReviewedDriver(),selectedPlan=plan)=>({driver,report:await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver),model,environmentSignature:'a'.repeat(64)}).run(RunSpecSchema.parse({id,projectId:project.id,planId:plan.id,caseIds:['task'],deviceId:device.id,appId:project.appId,platform:project.platform,suiteTimeoutMs:30000,caseMaxActions:10,createdAt}),project,selectedPlan)});
 let planned=0,acted=0,reviewed=0,pass=true,unresolved=false;const goals:string[]=[];
 const model:WrightModel={plan:async()=>[],planTask:async()=>{planned++;return{subgoals:[{id:'one',goal:'First goal',successCriteria:'First state'},{id:'two',goal:'Second goal',successCriteria:'Second state'}],unresolved:unresolved?['Missing account']:[]};},decide:async input=>{goals.push(input.goal);return ++acted%2===1?{status:'action',rationale:'Go',action:{type:'tap',selector:{resourceId:'go'},timeoutMs:1000}}:{status:'done',summary:'Observed'};},review:async input=>{reviewed++;return{observationId:input.observation.id,verdict:pass?'passed':'inconclusive',reason:'Fixture review',evidence:'Fixture only'};}};
 // Two identical mutations on an unchanged fixture are explicitly allowed for this
 // checkpoint test. The following test covers the default refusal.
 const action=plan.cases[0]!.steps[0]!.action;if(action.type!=='agent')throw Error('agent');action.allowUnchangedRepeat=true;
 try{
  const first=await run('planned_first',model);assert.equal(first.report.verdict,'passed');assert.equal(planned,1);assert.equal(reviewed,3);assert.deepEqual(goals,['First goal','First goal','Second goal','Second goal']);
  const replay=await run('planned_replay',model);assert.equal(replay.report.verdict,'passed');assert.equal(planned,1);assert.equal(acted,4);assert.equal(reviewed,6);
  pass=false;const rejected=await run('planned_review_failure',model);assert.notEqual(rejected.report.verdict,'passed');assert.equal(rejected.driver.actions.length,1);assert.equal(acted,4);
  pass=true;class ChangedApp extends ReviewedDriver{override async appIdentity(appId:string){return{...await super.appIdentity(appId),version:'changed'};}}
  const changed=await run('planned_app_changed',model,new ChangedApp());assert.equal(changed.report.verdict,'passed');assert.equal(planned,2);assert.ok((await store.events(changed.report.attemptId)).some(event=>event.type==='agent_replay_miss'&&(event.data as any).reason==='environment_changed'));
  unresolved=true;const uncached=structuredClone(plan);const uncachedAction=uncached.cases[0]!.steps[0]!.action;if(uncachedAction.type!=='agent')throw Error('agent');uncachedAction.cache='off';
  const blocked=await run('planned_unresolved',model,new ReviewedDriver(),uncached);assert.notEqual(blocked.report.verdict,'passed');assert.equal(blocked.driver.actions.length,0);
  unresolved=false;uncachedAction.maxModelCalls=1;const budget=await run('planned_budget',model,new ReviewedDriver(),uncached);assert.notEqual(budget.report.verdict,'passed');assert.equal(budget.driver.actions.length,0);
 }finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('Agent refuses repeated mutation on an unchanged observation',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-agent-repeat-')),store=new Store(root);await store.init();const createdAt=new Date().toISOString(),driver=new FakeDriver();
 const model:WrightModel={plan:async()=>[],decide:async()=>({status:'action',rationale:'Repeat',action:{type:'tap',selector:{resourceId:'go'},timeoutMs:1000}})};
 const plan=TestPlanSchema.parse({id:'repeat_plan',requestId:'request',projectId:project.id,project:{appId:project.appId,platform:project.platform},title:'Repeat',sourceHash:'c'.repeat(64),createdAt,cases:[{id:'task',title:'Task',goal:'Go',steps:[{id:'agent',title:'Agent',action:{type:'agent',goal:'Go',cache:'off',maxDecisions:8}}],checks:[{id:'foreground',kind:'foreground',description:'App',expected:project.appId}]}]});
 try{const report=await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:new FakeDevices(driver),model}).run(RunSpecSchema.parse({id:'repeat_run',projectId:project.id,planId:plan.id,caseIds:['task'],deviceId:device.id,appId:project.appId,platform:project.platform,suiteTimeoutMs:30000,caseMaxActions:10,createdAt}),project,plan);assert.notEqual(report.verdict,'passed');assert.equal(driver.actions.length,1);assert.ok((await store.events(report.attemptId)).some(event=>event.type==='agent_action_rejected'));}
 finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('declared visual text survives every transport and Qwen Chat settings do not force JSON mode',async()=>{
 const requests:{url:string;body:any}[]=[];let text="click(start_box='(64,64)')",incomplete=false,failure=false;
 const server=createServer(async(req,res)=>{
  let raw='';for await(const chunk of req)raw+=chunk;const body=JSON.parse(raw);requests.push({url:req.url!,body});
  if(failure){res.writeHead(429);res.end();return;}res.setHeader('Content-Type','application/json');
  res.end(JSON.stringify(req.url?.endsWith('/chat/completions')?{choices:[{finish_reason:incomplete?'length':'stop',message:{role:'assistant',content:text}}],usage:{prompt_tokens:3,completion_tokens:4}}:req.url?.endsWith('/responses')?{id:'resp',object:'response',status:incomplete?'incomplete':'completed',output:[{type:'message',id:'msg',role:'assistant',status:'completed',content:[{type:'output_text',text,annotations:[]}]}]}:req.url?.endsWith('/messages')?{stop_reason:incomplete?'max_tokens':'end_turn',content:[{type:'text',text}]}:{candidates:[{finishReason:incomplete?'MAX_TOKENS':'STOP',content:{parts:[{text}]}}]}));
 });
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();if(!address||typeof address==='string')throw Error('address');
 const observed=modelObservation({...observation(),screenshot:fixturePng().toString('base64')});
 const config=(provider:string,vision:unknown)=>ProjectSchema.parse({...project,model:{provider,model:'declared-visual-model',baseUrl:`http://127.0.0.1:${address.port}/v1`,apiKeyEnv:'FIXTURE_KEY',maxOutputTokens:1024,vision}}).model!;
 try{
  for(const provider of ['openai','openai-chat','anthropic','gemini']){
   const model=new ConfiguredModelProvider(config(provider,{family:'ui-tars',coordinates:'pixels',output:'ui-tars-text'}),new WrightCorePolicy(),()=> 'fixture-key');
   assert.equal(GroundingDecisionSchema.parse(await model.locate({project,instruction:'The visible control',stage:'precise',observation:observed})).status,'found');const request=requests.at(-1)!;
   if(provider==='openai')assert.deepEqual(request.body.text.format,{type:'text'});
   if(provider==='openai-chat')assert.equal('response_format' in request.body,false);
   if(provider==='gemini')assert.equal(request.body.generationConfig.responseMimeType,'text/plain');
  }
  text=JSON.stringify({status:'found',coordinates:[100,100,250,250],reason:'Declared target box'});
  const qwen=new ConfiguredModelProvider(config('openai-chat',{family:'qwen-vl',coordinates:'normalized-1000',output:'coordinates-json',request:{jsonMode:false,temperature:0.2,qwen:{thinking:{enabled:true,budgetTokens:128}}}}),new WrightCorePolicy(),()=> 'fixture-key');
  assert.equal(GroundingDecisionSchema.parse(await qwen.locate({project,instruction:'The visible control',stage:'precise',observation:observed})).status,'found');
  const sent=requests.at(-1)!;assert.equal('response_format' in sent.body,false);assert.equal(sent.body.temperature,0.2);assert.equal(sent.body.enable_thinking,true);assert.equal(sent.body.thinking_budget,128);
  assert.match(sent.body.messages[1].content[1].image_url.url,/^data:image\/png;base64,/);assert.equal(qwen.telemetry()?.inputTokens,3);
  text=JSON.stringify({observationId:observed.id,verdict:'passed',reason:'Visible fixture only',evidence:'Fixture target'});
  const chat=new ConfiguredModelProvider(config('openai-chat',undefined),new WrightCorePolicy(),()=> 'fixture-key');await chat.review({project,expectation:'Fixture target',observation:observed});
  assert.equal(requests.at(-1)!.body.response_format.json_schema.name,'vilox_observation_review');assert.equal(requests.at(-1)!.body.response_format.json_schema.strict,true);
  incomplete=true;await assert.rejects(qwen.locate({project,instruction:'Target',stage:'precise',observation:observed}),/incomplete/);incomplete=false;
  failure=true;const before=requests.length;await assert.rejects(qwen.locate({project,instruction:'Target',stage:'precise',observation:observed}),/429/);assert.equal(requests.length,before+1);assert.equal(qwen.telemetry()?.usageStatus,'unavailable');
 }finally{server.closeAllConnections();await new Promise<void>(resolve=>server.close(()=>resolve()));}
});

await test('Anthropic and Gemini adapters preserve images, require complete responses and never replay HTTP failures',async()=>{
 const requests:{url:string;headers:any;body:any}[]=[];let failure=false,incomplete=false;
 const server=createServer(async(request,response)=>{let raw='';for await(const chunk of request)raw+=chunk;const body=JSON.parse(raw);requests.push({url:request.url!,headers:request.headers,body});if(failure){response.writeHead(429);response.end('do not expose provider error body');return;}
  const anthropic=request.url?.endsWith('/messages'),instructions=anthropic?body.system:body.systemInstruction?.parts?.[0]?.text,text=JSON.stringify(/structured (?:data|facts)/.test(String(instructions))?{value:{label:'Ready'}}:{status:'done',summary:'Fixture completion'});response.setHeader('Content-Type','application/json');response.end(JSON.stringify(anthropic?{stop_reason:incomplete?'max_tokens':'end_turn',content:[{type:'text',text}],usage:{input_tokens:12,output_tokens:8}}:{candidates:[{finishReason:incomplete?'MAX_TOKENS':'STOP',content:{parts:[{text}]}}],usageMetadata:{promptTokenCount:12,candidatesTokenCount:8}}));});
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();if(!address||typeof address==='string')throw Error('address');
 const observed=modelObservation({...observation(),screenshot:Buffer.from('pixels').toString('base64')}),input={project,goal:'Go',constraints:[],observation:observed,history:[],remainingDecisions:2,remainingActions:2,profileInstructions:[]};
 try{for(const provider of ['anthropic','gemini']){const config={provider,model:'fixture-model',baseUrl:`http://127.0.0.1:${address.port}/v1`,apiKeyEnv:'FIXTURE_KEY',maxOutputTokens:1024},model=new ConfiguredModelProvider(config,new WrightCorePolicy(),()=> 'fixture-key');
  assert.equal((await model.decide(input)).status,'done');const sent=requests.at(-1)!;assert.equal(provider==='anthropic'?sent.body.messages[0].content[1].source.data:sent.body.contents[0].parts[1].inlineData.data,observed.screenshot);assert.equal(model.telemetry()?.inputTokens,12);
  assert.equal(JSON.stringify(sent.body).includes('secretEnv'),false);assert.equal(provider==='anthropic'?sent.headers['x-api-key']:sent.headers['x-goog-api-key'],'fixture-key');
  assert.deepEqual(await model.query({project,instruction:'Read label',schema:{type:'object',properties:{label:{type:'string'}},required:['label']},observation:observed}),{label:'Ready'});const querySent=requests.at(-1)!;assert.equal(provider==='anthropic'?querySent.body.messages[0].content[1].source.data:querySent.body.contents[0].parts[1].inlineData.data,observed.screenshot);
  const png=Buffer.from('png-frame').toString('base64'),jpeg=Buffer.from('jpeg-frame').toString('base64');assert.deepEqual(await model.queryTimeline({project,instruction:'Read the frame sequence',schema:{type:'object',properties:{label:{type:'string'}},required:['label']},observation:{...observed,screenshot:undefined},timeline:{source:'fixture',mode:'continuous',startedAt:new Date(0).toISOString(),endedAt:new Date(1).toISOString(),startObservationId:'start',endObservationId:'end',frames:[{sequence:1,receivedAt:new Date(0).toISOString(),mimeType:'image/png',imageHash:'png',screenshot:png},{sequence:2,receivedAt:new Date(1).toISOString(),mimeType:'image/jpeg',imageHash:'jpeg',screenshot:jpeg}]}}),{label:'Ready'});const timelineSent=requests.at(-1)!;
  const timelineParts=provider==='anthropic'?timelineSent.body.messages[0].content:timelineSent.body.contents[0].parts;assert.equal(timelineParts.length,3);assert.equal(provider==='anthropic'?timelineParts[1].source.media_type:timelineParts[1].inlineData.mimeType,'image/png');assert.equal(provider==='anthropic'?timelineParts[2].source.media_type:timelineParts[2].inlineData.mimeType,'image/jpeg');assert.equal(JSON.stringify(timelineParts[0]).includes(png),false);
  incomplete=true;await assert.rejects(model.decide(input),/incomplete/);incomplete=false;
  failure=true;const before=requests.length;await assert.rejects(model.decide(input),/HTTP 429/);assert.equal(requests.length,before+1);assert.equal(model.telemetry()?.usageStatus,'unavailable');failure=false;
  assert.throws(()=>new ConfiguredModelProvider({...config,reasoningEffort:'max'},new WrightCorePolicy()),/not translated/);
 }}finally{server.closeAllConnections();await new Promise<void>(resolve=>server.close(()=>resolve()));}
});

await test('model diagnostics retain status and retry metadata without persisting provider echoes or repeating requests',async()=>{
 const secret='synthetic-secret-key',prompt='private-fixture-prompt';let calls=0,status=429,body=JSON.stringify({error:{type:'rate_limit_error',code:'rate_limit_exceeded',message:secret+' '+prompt}}),retry='7';
 const server=createServer(async(request,response)=>{for await(const _ of request){}calls++;response.writeHead(status,{'Content-Type':'application/json','Retry-After':retry});response.end(body);});
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();if(!address||typeof address==='string')throw Error('address');
 const request={instructions:prompt,content:[{type:'input_text' as const,text:prompt}],maxOutputTokens:32},root=await mkdtemp(path.join(os.tmpdir(),'vilox-model-errors-')),store=new Store(root);await store.init();
 try{
  for(const provider of ['openai','openai-chat','anthropic','gemini']){
   const transport=createModelTransport({provider,model:'fixture',baseUrl:`http://127.0.0.1:${address.port}/v1`,apiKeyEnv:'FIXTURE_KEY',maxOutputTokens:32},()=>secret),before=calls;
   // Inspect the actual exception rather than a formatted rejection summary.
   let failure:unknown;try{await transport(request);}catch(error){failure=error;}
   assert.ok(failure instanceof ModelTransportError);assert.equal(failure.diagnostic.status,429);assert.equal(failure.diagnostic.retryAfter,'7');assert.ok(failure.diagnostic.providerCode);
   assert.equal(calls,before+1,'Each failed call makes exactly one request');
   await store.event('errors','model_failure',{message:failure.message,code:failure.code,diagnostic:failure.diagnostic});
  }
  const transport=createModelTransport({provider:'anthropic',model:'fixture',baseUrl:`http://127.0.0.1:${address.port}/v1`,apiKeyEnv:'FIXTURE_KEY',maxOutputTokens:32},()=>secret);
  for(const unsafe of [JSON.stringify({error:{type:secret,code:prompt,message:secret}}),secret+'<html>',JSON.stringify({error:{type:'api_error',message:secret},padding:'x'.repeat(17000)})]){
   body=unsafe;retry=secret;let failure:unknown;try{await transport(request);}catch(error){failure=error;}
   assert.ok(failure instanceof ModelTransportError);assert.equal(failure.diagnostic.providerCode,undefined);assert.equal(failure.diagnostic.retryAfter,undefined);
   await store.event('errors','model_failure',{message:failure.message,diagnostic:failure.diagnostic});
  }
  status=200;body=secret;let failure:unknown;try{await transport(request);}catch(error){failure=error;}
  assert.ok(failure instanceof ModelTransportError);assert.equal(failure.diagnostic.kind,'protocol');await store.event('errors','model_failure',{message:failure.message,diagnostic:failure.diagnostic});
  const persisted=JSON.stringify(await store.events('errors'));assert.equal(persisted.includes(secret),false);assert.equal(persisted.includes(prompt),false);
  const controller=new AbortController(),reason=Error('Caller cancelled');controller.abort(reason);await assert.rejects(transport(request,controller.signal),error=>error===reason);
 }finally{store.close();server.closeAllConnections();await new Promise<void>(resolve=>server.close(()=>resolve()));await rm(root,{recursive:true,force:true});}
});

await test('model roles route independently and the reviewer receives no execution history',async()=>{
 const {modelProvider}=await import('../model.js'),requests:any[]=[];let actorResponse:unknown={status:'done',summary:'Done'};const server=createServer(async(request,response)=>{let raw='';for await(const chunk of request)raw+=chunk;const body=JSON.parse(raw);requests.push(body);const payload=body.model==='planner'?{subgoals:[{id:'one',goal:'Go',successCriteria:'Done is visible'}],unresolved:[]}:body.model==='reviewer'?{observationId:'role_obs',verdict:'passed',reason:'Visible',evidence:'Done'}:body.model==='insight'?{value:{label:'Ready',count:1}}:actorResponse;response.setHeader('Content-Type','application/json');response.end(JSON.stringify({id:'response',object:'response',status:'completed',output:[{type:'message',id:'message',role:'assistant',status:'completed',content:[{type:'output_text',text:JSON.stringify(payload),annotations:[]}]}]}));});
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();if(!address||typeof address==='string')throw Error('address');const old=process.env.VILOX_ROLE_TEST_KEY;process.env.VILOX_ROLE_TEST_KEY='local-fixture';
 try{const config=(model:string)=>({provider:'openai',model,apiKeyEnv:'VILOX_ROLE_TEST_KEY',baseUrl:`http://127.0.0.1:${address.port}/v1`});const configured=ProjectSchema.parse({...project,modelRoles:{planner:config('planner'),actor:config('actor'),reviewer:config('reviewer'),insight:config('insight')}}),model=modelProvider(configured,new WrightCorePolicy())!;
  const observed={...modelObservation(observation()),id:'role_obs'},input={project:configured,goal:'Go',constraints:[],history:[{action:{type:'back'},outcome:'completed' as const}],observation:observed,profileInstructions:[]};
  await model.planTask!(input);await model.decide({...input,remainingDecisions:2,remainingActions:1});await model.review!({project,expectation:'Done',observation:observed});const insight=await model.query!({project,instruction:'Read the label and count',schema:{type:'object',properties:{label:{type:'string'},count:{type:'number'}},required:['label','count'],additionalProperties:false},observation:observed});const timeline=await model.queryTimeline!({project,instruction:'Read the label and count over time',schema:{type:'object',properties:{label:{type:'string'},count:{type:'number'}},required:['label','count'],additionalProperties:false},observation:observed,timeline:{source:'fixture',mode:'continuous',startedAt:new Date(0).toISOString(),endedAt:new Date(1).toISOString(),startObservationId:'start',endObservationId:'end',frames:[{sequence:1,receivedAt:new Date(0).toISOString(),mimeType:'image/png',imageHash:'one',screenshot:Buffer.from('one').toString('base64')},{sequence:2,receivedAt:new Date(1).toISOString(),mimeType:'image/png',imageHash:'two',screenshot:Buffer.from('two').toString('base64')}]}});
  assert.deepEqual(insight,{label:'Ready',count:1});assert.deepEqual(timeline,{label:'Ready',count:1});assert.deepEqual(requests.map(body=>body.model),['planner','actor','reviewer','insight','insight']);assert.equal('history' in JSON.parse(requests[2].input.find((entry:any)=>entry.role==='user').content[0].text),false);assert.equal('history' in JSON.parse(requests[3].input.find((entry:any)=>entry.role==='user').content[0].text),false);assert.match(requests[3].instructions,/only top-level key is value/);assert.equal(model.identities!.reviewer!.model,'reviewer');assert.equal(model.identities!.insight!.model,'insight');
  const responseSchema=(body:any)=>JSON.parse(body.instructions.match(/\{.*\}$/s)![0]);
  assert.equal(responseSchema(requests[3]).properties.value.$id,'https://vilox.invalid/schema/observation-query-value');
  assert.equal(responseSchema(requests[1]).oneOf.some((branch:any)=>branch.properties?.status?.const==='tool'),false);
  const tools=[{name:'submit_form',description:'Submit the visible form',effect:'device' as const,parameters:{type:'object'},result:{type:'object'}}];
  actorResponse={status:'tool',name:'submit_form',input:{},rationale:'Use the registered action'};
  assert.equal((await model.decide({...input,tools,remainingDecisions:2,remainingActions:1})).status,'tool');
  assert.deepEqual(responseSchema(requests.at(-1)).oneOf.find((branch:any)=>branch.properties?.status?.const==='tool').properties.name.enum,['submit_form']);
  await assert.rejects(model.decide({...input,remainingDecisions:2,remainingActions:1}),/decision contract/);
  const recursiveSchema={$id:'https://vilox.invalid/schema/custom-node',type:'object',properties:{label:{type:'string'},children:{type:'array',items:{$ref:'#'}}},required:['label','children'],additionalProperties:false};
  await model.query!({project,instruction:'Read visible nested labels',schema:recursiveSchema,observation:observed});
  assert.deepEqual(responseSchema(requests.at(-1)).properties.value,recursiveSchema,'Local recursive references retain their original schema resource root');
 }finally{if(old===undefined)delete process.env.VILOX_ROLE_TEST_KEY;else process.env.VILOX_ROLE_TEST_KEY=old;server.closeAllConnections();await new Promise<void>(resolve=>server.close(()=>resolve()));}
});

await test('interactive exploration shares the no-progress mutation guard with authored Agent steps',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-explore-repeat-')),store=new Store(root);await store.init();const driver=new FakeDriver(),model:WrightModel={plan:async()=>[],decide:async()=>({status:'action',rationale:'Repeat',action:{type:'tap',selector:{resourceId:'go'},timeoutMs:1000}})};
 try{const trace=await new ExplorationCoordinator(store,new WrightCorePolicy(),model,{deviceAllocator:new FakeDevices(driver)}).explore({projectId:project.id,deviceId:device.id,goal:'Make progress',maxDecisions:5},project);assert.equal(trace.status,'blocked');assert.match(trace.reason!,/no observed progress/);assert.equal(driver.actions.length,1);assert.equal(trace.cleanup.status,'complete');}
 finally{store.close();await rm(root,{recursive:true,force:true});}
});
