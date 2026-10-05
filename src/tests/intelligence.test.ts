import assert from 'node:assert/strict';
import test from 'node:test';
import {createServer} from 'node:http';
import {OpenAIModelProvider} from '../model.js';
import {mkdtemp, rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import type {Action, Device, Observation} from '@vela/device/protocol';
import type {Driver} from '@vela/device/integration';
import {
  modelObservation,CaseSchema,TestRequestSchema,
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
} from '@vela/wright';
import {Store} from '../store.js';
import {Service} from '../service.js';

const device: Device = {id: 'device_one', name: 'Phone', platform: 'android', kind: 'physical', status: 'device'};
const project = ProjectSchema.parse({id: 'core_app', name: 'Core App', appId: 'dev.vela.demo', platform: 'android', updatedAt: new Date().toISOString()});
let sequence = 0;
function observation(): Observation {
  return {id: `obs_${++sequence}`, deviceId: device.id, at: new Date().toISOString(), appId: project.appId, width: 100, height: 200, tree: '{}', treeFormat: 'json', treeComplete: true,
    elements: [{id: 'go', resourceId: 'go', text: 'Go', description: '', className: 'Button', clickable: true, visible: true, enabled: true, bounds: [10, 10, 80, 50]}]};
}
class FakeDriver implements Driver {
  readonly device = device;
  actions: Action[] = [];
  closed = false;
  async launch() { return {mode: 'restarted' as const}; }
  async observe() { return observation(); }
  async act(action: Action) { this.actions.push(action); }
  async close() { this.closed = true; }
  async appIdentity(appId: string) { return {appId, source: 'fixture'}; }
  async startCapture() { return async () => []; }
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

await test('VelaWright exploration uses guarded semantic actions and freezes only reviewed checks', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-wright-')), store = new Store(root); await store.init();
  const driver = new FakeDriver(), devices = new FakeDevices(driver), model = new ScriptedModel(), profile = new WrightCorePolicy();
  try {
    const trace = await new ExplorationCoordinator(store, profile, model, {deviceAllocator: devices}).explore({projectId: project.id, deviceId: device.id, goal: 'Tap Go', constraints: [], maxDecisions: 3, maxActions: 2, timeoutMs: 10000, restartApp: true}, project);
    assert.equal(trace.status, 'completed');
    assert.equal(trace.steps.length, 1);
    assert.equal(driver.actions.length, 1);
    assert.equal(driver.actions[0]?.type, 'tap');
    assert.equal(trace.cleanup.status, 'complete');
    assert.equal(devices.released, true);
    assert.equal(driver.closed, true);
    assert.equal(Object.hasOwn(trace, 'verdict'), false);
    const frozen = freezeExploration({explorationId: trace.id, title: 'Frozen Go flow', checks: [{id: 'foreground', kind: 'foreground', description: 'App remains foreground', target: project.appId, expected: project.appId}], sourceIds: []}, trace, project, profile);
    assert.equal(frozen.plan.project.profileId, undefined);
    assert.equal(frozen.plan.cases[0]?.steps.length, 1);
    assert.equal(frozen.plan.cases[0]?.checks[0]?.expected, project.appId);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('VelaWright refuses to freeze a completed exploration with no acknowledged action', () => {
  const profile = new WrightCorePolicy(), now = new Date().toISOString();
  const trace: any = {id: 'exploration_empty', projectId: project.id, project: {appId: project.appId, platform: project.platform, profileId: project.profileId}, device, goal: 'Observe only', constraints: [], status: 'completed', steps: [], observationIds: ['obs_empty'], summary: 'done', startedAt: now, endedAt: now, cleanup: {status: 'complete'}};
  assert.throws(() => freezeExploration({explorationId: trace.id, title: 'Empty', checks: [{id: 'foreground', kind: 'foreground', description: 'foreground', target: project.appId, expected: project.appId}]}, trace, project, profile), /acknowledged actions/);
});

await test('Service exposes scripted exploration and freeze without external model credentials', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-service-explore-')), store = new Store(root);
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
  } finally { await service.close(); await rm(root, {recursive: true, force: true}); }
});

await test('Wright agent steps replay a clean semantic trace with zero model calls', async () => {
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-agent-replay-')),store=new Store(root);await store.init();const profile=new WrightCorePolicy(),createdAt=new Date().toISOString();
  const plan=TestPlanSchema.parse({id:'plan_agent',requestId:'request_agent',projectId:project.id,project:{appId:project.appId,platform:project.platform},title:'Agent replay',sourceHash:'a'.repeat(64),createdAt,cases:[{id:'agent_case',title:'Agent case',goal:'Tap Go',tags:[],dependsOn:[],preconditions:[],constraints:[],unresolved:[],sourceIds:[],steps:[{id:'agent_step',title:'Find Go',action:{type:'agent',goal:'Tap the Go button and finish',constraints:[],maxDecisions:3,cache:'fallback'}}],checks:[{id:'foreground',kind:'foreground',description:'App remains foreground',target:project.appId,expected:project.appId}]}]});
  const spec=(id:string)=>RunSpecSchema.parse({id,projectId:project.id,planId:plan.id,caseIds:['agent_case'],deviceId:device.id,appId:project.appId,platform:'android',captureNetwork:false,captureVideo:false,restartApp:true,timeoutMs:30000,maxActions:10,createdAt:new Date().toISOString()});
  try{
    const firstModel=new ScriptedModel(),firstDriver=new FakeDriver();const first=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(firstDriver),model:firstModel}).run(spec('run_agent_one'),project,plan);assert.equal(first.verdict,'passed');assert.equal(firstModel.calls,2);assert.equal((await store.keys('action-traces')).length,1);
    const replayModel:WrightModel={async plan():Promise<never>{throw Error('unused');},async decide():Promise<never>{throw Error('model must not be called on replay');}};const replayDriver=new FakeDriver();const second=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(replayDriver),model:replayModel}).run(spec('run_agent_two'),project,plan);assert.equal(second.verdict,'passed');assert.equal(replayDriver.actions.length,1);
    const events=await store.events(second.attemptId);assert.equal(events.some(event=>event.type==='model_call_started'),false);assert.equal(events.some(event=>event.type==='agent_replay_completed'),true);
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
    const value=malformed?{status:'action',rationale:'Invalid action',action:{type:'invented'}}:body.instructions.includes('You design executable')?{cases:[planned],unresolved:[]}:body.text.format.name==='vela_observation_review'?{observationId:'obs-api',verdict:'inconclusive',reason:'Not enough visible evidence',evidence:'Only a pixel is visible'}:{status:'done',summary:'Exploration ended'};
    response.setHeader('content-type','application/json');response.end(JSON.stringify({id:'resp_mock',object:'response',status:'completed',output:[{id:'msg_mock',type:'message',role:'assistant',status:'completed',content:[{type:'output_text',text:JSON.stringify(value),annotations:[]}]}],usage:{input_tokens:12,output_tokens:8,total_tokens:20}}));
  });
  await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));
  try{
    const address=server.address() as {port:number};
    const provider=new OpenAIModelProvider({provider:'openai',model:'fixture-model',baseUrl:`http://127.0.0.1:${address.port}/v1`,apiKeyEnv:'FIXTURE_KEY',maxOutputTokens:1024},new WrightCorePolicy(),()=> 'local-test-key');
    const observed=modelObservation({...observation(),id:'obs-api',screenshot:'pixel-base64'});
    await provider.decide({project,goal:'Open detail',constraints:[],observation:observed,history:[{action:'actor history',outcome:'completed'}],remainingDecisions:1,remainingActions:1,profileInstructions:[]});
    const review=await provider.review({project:{appId:project.appId,platform:project.platform},expectation:'Detail is visible',observation:observed});
    assert.equal(review.verdict,'inconclusive');assert.equal(requests.length,2);
    for(const body of requests){const content=body.input[0].content;assert.equal(content.length,2);assert.equal(content[1].type,'input_image');assert.equal(content[1].image_url,'data:image/png;base64,pixel-base64');assert.equal('screenshot' in JSON.parse(content[0].text).observation,false);assert.equal(body.store,false);}
    const reviewer=JSON.parse(requests[1].input[0].content[0].text);assert.equal('history' in reviewer,false);assert.equal('goal' in reviewer,false);assert.equal(provider.telemetry()?.inputTokens,12);
    const request=TestRequestSchema.parse({id:'request_api',projectId:project.id,title:'Open',goal:'Open',createdAt:new Date().toISOString()});
    assert.equal((await provider.plan(project,request))[0]!.id,'planned');
    malformed=true;await assert.rejects(provider.decide({project,goal:'Open',constraints:[],observation:observed,history:[],remainingDecisions:1,remainingActions:1,profileInstructions:[]}));
  }finally{server.closeAllConnections();await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}
});
