import assert from 'node:assert/strict';
import test from 'node:test';
import {access,mkdtemp,rm,writeFile,mkdir} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {ObservationUnavailableError,TargetChangedError, type Driver} from '@vela/device/integration';
import type {Action, Device, Element, Observation} from '@vela/device/protocol';
import {WrightCorePolicy, RunCoordinator, type DeviceAllocator, type TrafficProvider} from '@vela/wright';
import {ProjectSchema, RunSpecSchema, TestPlanSchema, CheckSchema, type NetworkObservation} from '@vela/wright';
import {Store} from '../store.js';
import {reportTrace} from '../report-trace.js';

const device: Device = {id: 'android_physical', name: 'Android phone', platform: 'android', kind: 'physical', status: 'device'};
const now = () => new Date().toISOString();
function observation(sequence: number): Observation {
  return {id: `obs_${sequence}`, deviceId: device.id, at: now(), width: 1080, height: 2400, appId: 'com.example.demo', screenshot: Buffer.from(`png-${sequence}`).toString('base64'), tree: '<tree/>', treeFormat: 'xml', treeComplete: true, treeSource: 'fixture', elements: [{id: 'button', text: 'Go', description: '', resourceId: 'go', className: 'Button', clickable: true, visible: true, enabled: true, bounds: [100, 100, 400, 300]}]};
}
class FakeDriver implements Driver {
  readonly device = device;
  observations = 0;
  acts = 0;
  actions:Action[]=[];
  launches = 0;
  closes = 0;
  webviews: any[] = [];
  constructor(private readonly failAction = false, private pendingObservations = 0) {}
  async launch() { this.launches++; return {mode: 'restarted' as const}; }
  async observe() { if (this.pendingObservations-- > 0) throw new ObservationUnavailableError('launch pending'); return observation(++this.observations); }
  async act(action: Action) { this.acts++;this.actions.push(action); if (this.failAction) throw new Error('transport outcome unknown'); }
  async webview(_appId: string, action: any) { this.webviews.push(action); return action.type === 'list' ? {targets: [{id: 'runtime-target', title: 'fixture', url: 'https://example.test/page'}]} : {dispatched: true}; }
  async close() { this.closes++; }
  createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'partial' as const})};}
}
class FakeDevices implements DeviceAllocator {
  acquired = 0;
  released = 0;
  constructor(readonly driver: FakeDriver) {}
  async list() { return [device]; }
  open() { return this.driver; }
  async acquire() { this.acquired++; return async () => { this.released++; }; }
}
class FakeTraffic implements TrafficProvider {
  started = 0;
  closed = 0;
  constructor(readonly value: NetworkObservation) {}
  async start() { this.started++; }
  async snapshot() { return this.value; }
  async close() { this.closed++; }
}
const profile = new WrightCorePolicy();
const project = ProjectSchema.parse({id: 'core_android', name: 'Core App', appId: 'com.example.demo', platform:'android',caseMaxActions:10,caseTimeoutMs:60000, updatedAt: now()});
function plan(action: any, check: any) {
  return TestPlanSchema.parse({id: 'plan_one', requestId: 'request_one', projectId: project.id, project: {appId: project.appId, platform: project.platform, profileId: project.profileId}, title: 'Plan', sourceHash: 'a'.repeat(64), createdAt: now(), cases: [{id: 'case_one', title: 'Case', goal: 'Goal', preconditions: [], constraints: [], unresolved: [], sourceIds: [], steps: [{id: 'step_one', title: 'Step', action}], checks: [check]}]});
}
function spec(testPlan: ReturnType<typeof plan>, network = false) {
  return RunSpecSchema.parse({id: 'run_one', projectId: project.id, planId: testPlan.id, caseIds: testPlan.cases.map(testCase => testCase.id), deviceId: device.id, appId: project.appId, platform: 'android', captureNetwork: network, restartApp: true, captureVideo: false, suiteTimeoutMs: 60000, caseMaxActions: 10, createdAt: now()});
}
async function workspace() { const root = await mkdtemp(path.join(os.tmpdir(), 'vela-run-')); const store = new Store(root); await store.init(); return {root, store}; }

await test('Wright waits for an independent parent touch region and reports child blockers without dispatch',async()=>{
 const {root,store}=await workspace();
 class CoveredDriver extends FakeDriver{
  override async observe(){const value=await super.observe();Object.assign(value.elements[0]!,{checkable:true,checked:true});value.elements.push({...value.elements[0]!,id:'child',parentId:'button',resourceId:'child'});return value;}
 }
 const driver=new CoveredDriver(),testPlan=plan({type:'tap',selector:{resourceId:'go'},timeoutMs:30},{id:'foreground',kind:'foreground',description:'foreground',expected:project.appId});
 try{
  const report=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver)}).run(spec(testPlan),project,testPlan);assert.equal(report.verdict,'blocked');assert.equal(driver.acts,0);
  assert.match(report.caseResults[0]!.error!,/occluded; blocked by child/);
  assert.equal((await store.events(report.attemptId)).some(event=>event.type==='action_intent'),false);
  for(const checked of [true,false]){
   const checkedPlan=TestPlanSchema.parse({...plan({type:'set_checked',selector:{resourceId:'go'},checked,timeoutMs:500},{id:'foreground',kind:'foreground',description:'foreground',expected:project.appId}),id:'plan_checked_'+checked});
   const checkedReport=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver)}).run({...spec(checkedPlan),id:'run_checked_'+checked},project,checkedPlan);assert.equal(checkedReport.verdict,checked?'passed':'blocked');assert.equal(driver.acts,0,'An already satisfied checked state requires no touch');
  }
 }finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('scoped scroll searches only its owner and refuses ambiguous containers before dispatch',async()=>{
 const {scrollContainer}=await import('../../packages/wright/dist/scroll.js');
 const {scrollRect,resolveScroll}=await import('@vela/device/integration');
 const element=(id:string,bounds:Element['bounds'],extra:Partial<Element>={}):Element=>({id,nativeId:id,resourceId:id,text:'',description:'',className:'View',packageName:'com.example.demo',enabled:true,visible:true,clickable:false,bounds,...extra});
 const frame:Observation={...observation(1),width:1000,height:1000,elements:[element('outer',[0,0,1000,1000],{scrollable:true}),element('left',[20,200,480,700],{parentId:'outer',scrollable:true}),element('right',[520,200,980,700],{parentId:'outer',scrollable:true})]};
 const selector={kind:'descendant' as const,ancestor:{resourceId:'left'},locator:{text:'Repeated row 20'}};
 assert.equal(scrollContainer(frame,selector).id,'left');assert.throws(()=>scrollContainer(frame,{text:'Repeated row 20'}),/one scroll container/);
 const outer=scrollRect(frame.elements[0]!,frame)!;for(const child of frame.elements.slice(1))assert.ok(outer[2]<=child.bounds[0]||outer[0]>=child.bounds[2]||outer[3]<=child.bounds[1]||outer[1]>=child.bounds[3],'A drag on the outer container must avoid both inner scroll surfaces');
 const gesture=resolveScroll({type:'scroll',observationId:frame.id,elementId:'left',direction:'up',durationMs:350},frame,{...frame,id:'fresh'});
 assert.ok(gesture.fromX<.48&&gesture.fromY<.7&&gesture.toY>.2);
 const moved=structuredClone(frame);moved.elements[1]!.bounds=[520,200,980,700];assert.throws(()=>resolveScroll({type:'scroll',observationId:frame.id,elementId:'left',direction:'up',durationMs:350},frame,moved),/Target moved/);
 class ScrollDriver extends FakeDriver{
  requests=0;
  override async act(action:Action){if(++this.requests===1)throw new TargetChangedError('Container changed before native dispatch');await super.act(action);}
  override async observe(){const current={...frame,id:'scoped_'+ ++this.observations,at:now(),elements:[...frame.elements]};if(this.actions.length)current.elements.push(element('goal',[40,250,400,310],{parentId:'left',text:'Repeated row 20'}));return current;}
 }
 const {root,store}=await workspace(),driver=new ScrollDriver(),devices=new FakeDevices(driver),testPlan=plan({type:'scroll_to',selector,timeoutMs:5000,maxSwipes:1},{id:'foreground',kind:'foreground',description:'foreground',expected:project.appId});
 try{const report=await new RunCoordinator(store,profile,{deviceAllocator:devices}).run(spec(testPlan),project,testPlan);assert.equal(report.verdict,'passed');assert.equal(driver.requests,2);assert.deepEqual(driver.actions.map(a=>a.type==='scroll'?a.elementId:a.type),['left']);}
 finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('actions reveal a clipped target through its proven owner and preserve dispatch guards',async()=>{
 const {root,store}=await workspace();
 const node=(id:string,bounds:Element['bounds'],extra:Partial<Element>={}):Element=>({id,nativeId:id,resourceId:id,text:'',description:'',className:'View',packageName:project.appId,enabled:true,visible:true,clickable:false,bounds,...extra});
 class ClippedDriver extends FakeDriver{
  override async observe(){const value=await super.observe(),revealed=this.actions.some(action=>action.type==='scroll');value.elements=this.observations<3?[]:[node('list',[0,200,1080,1600],{scrollable:true}),node('input',revealed?[100,400,500,500]:[100,-200,500,-100],{parentId:'list',className:'EditText',role:'textbox',editable:true,clickable:true})];return value;}
 }
 const driver=new ClippedDriver(),testPlan=plan({type:'fill',selector:{resourceId:'input',within:{resourceId:'list'}},text:'replacement',timeoutMs:2000},{id:'foreground',kind:'foreground',description:'foreground',expected:project.appId});
 try{
  const report=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver)}).run(spec(testPlan),project,testPlan);
  assert.equal(report.verdict,'passed');assert.deepEqual(driver.actions.map(action=>action.type),['scroll','fill']);
  assert.equal((driver.actions[0] as Extract<Action,{type:'scroll'}>).direction,'down');assert.equal((driver.actions[0] as any).elementId,'list');
  const {actionScroll}=await import('../../packages/wright/dist/scroll.js'),frame=await driver.observe();
  const field=frame.elements[1]!;field.bounds=[100,300,500,400];field.visible=false;
  assert.equal(actionScroll(frame,{resourceId:'input'},field),undefined,'Logical hiding must not cause a gesture');
  field.bounds=[100,-200,500,-100];field.visible=true;
  frame.elements.push(node('dialog',[0,200,1080,1000],{clickable:true}));
  assert.equal(actionScroll(frame,{resourceId:'input'},field),undefined,'Modal obstruction must not cause a background scroll');
  frame.elements.pop();field.enabled=false;
  assert.equal(actionScroll(frame,{resourceId:'input'},field),undefined);
 }finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('RunCoordinator produces a passing report and releases every owned resource', async () => {
  const {root, store} = await workspace();
  const driver = new FakeDriver(); const devices = new FakeDevices(driver);
  const testPlan = plan({type: 'observe', screenshot: true, tree: true}, {id: 'foreground', kind: 'foreground', description: 'foreground', target: project.appId, expected: project.appId});
  try {
    const report = await new RunCoordinator(store, profile, {deviceAllocator: devices}).run(spec(testPlan), project, testPlan);
    assert.equal(report.verdict, 'passed');
    assert.equal(devices.acquired, 1); assert.equal(devices.released, 1); assert.equal(driver.closes, 1);
    const attempt: any = await store.get('run-attempts', report.attemptId);
    assert.equal(attempt.cleanup.status, 'complete');
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('launch readiness retries observation only and does not dispatch an action', async () => {
  const {root, store} = await workspace();
  const driver = new FakeDriver(false, 2); const devices = new FakeDevices(driver);
  const testPlan = plan({type: 'observe', screenshot: true, tree: true}, {id: 'foreground', kind: 'foreground', description: 'foreground', target: project.appId, expected: project.appId});
  try {
    const report = await new RunCoordinator(store, profile, {deviceAllocator: devices}).run(spec(testPlan), project, testPlan);
    assert.equal(report.verdict, 'passed');
    assert.equal(driver.acts, 0);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('post-action UI transitions wait for a fresh read without redispatching the acknowledged mutation',async()=>{
 const {root,store}=await workspace();
 class TransitionDriver extends FakeDriver{transitions=0;override async act(action:Action){await super.act(action);this.transitions=2;}override async observe(){if(this.transitions>0){if(this.transitions===2)await new Promise(resolve=>setTimeout(resolve,2100));this.transitions--;throw new ObservationUnavailableError('keyboard is changing');}return super.observe();}}
 const driver=new TransitionDriver(),testPlan=plan({type:'tap',selector:{resourceId:'go'},timeoutMs:5000},{id:'foreground',kind:'foreground',description:'foreground',expected:project.appId});
 try{const report=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver)}).run(spec(testPlan),project,testPlan);assert.equal(report.verdict,'passed');assert.equal(driver.acts,1);const events=await store.events(report.attemptId);assert.equal(events.filter(event=>event.type==='observation_unavailable').length,2);}
 finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('semantic action readback does not require pixels while visual checks still require aligned evidence',async()=>{
 for(const visual of [false,true]){
  const {root,store}=await workspace();
  class AnimatedDriver extends FakeDriver{
   override async observe(options:{screenshot?:boolean}={}){if(this.acts&&options.screenshot!==false)throw new ObservationUnavailableError('Animated pixels are not aligned');return super.observe();}
  }
  const driver=new AnimatedDriver(),check=CheckSchema.parse(visual?{id:'visual',kind:'visual',description:'Visual result',expected:'Aligned screen',timeoutMs:10}:{id:'foreground',kind:'foreground',description:'foreground',expected:project.appId});
  const testPlan=plan({type:'tap',selector:{resourceId:'go'},timeoutMs:1000},check);
  try{
   const report=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver)}).run(spec(testPlan),project,testPlan);
   assert.equal(report.verdict,visual?'inconclusive':'passed');assert.equal(driver.acts,1);
   assert.equal((await store.events(report.attemptId)).filter(event=>event.type==='action_completed').length,1);
  }finally{store.close();await rm(root,{recursive:true,force:true});}
 }
});

await test('drag resolves both targets in shared snapshots and refuses an ambiguous destination before dispatch',async()=>{
 for(const ambiguous of [false,true]){
  const {root,store}=await workspace();
  class DragDriver extends FakeDriver{
   override async observe(){const value=await super.observe();value.elements.push({...value.elements[0]!,id:'destination',resourceId:'drop',bounds:[600,100,900,300]});if(ambiguous)value.elements.push({...value.elements[1]!,id:'duplicate'});return value;}
   override async act(action:Action){assert.ok(action.type==='drag');assert.equal(action.observationId,'obs_'+this.observations);assert.equal(this.observations,2,'Source and destination must share the same two snapshots');await super.act(action);}
  }
  const driver=new DragDriver(),testPlan=plan({type:'drag',selector:{resourceId:'go'},target:{resourceId:'drop'},timeoutMs:1000,durationMs:700},{id:'foreground',kind:'foreground',description:'foreground',expected:project.appId});
  try{
   const report=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver)}).run(spec(testPlan),project,testPlan);
   assert.equal(report.verdict,ambiguous?'blocked':'passed');assert.equal(driver.acts,ambiguous?0:1);
   if(!ambiguous)assert.deepEqual(driver.actions.map(action=>action.type==='drag'?[action.elementId,action.targetId]:action.type),[['button','destination']]);
  }finally{store.close();await rm(root,{recursive:true,force:true});}
 }
});

await test('Locator expectations auto-wait for a later complete observation',async()=>{
  const {root,store}=await workspace();
  class DelayedDriver extends FakeDriver{override async observe(){const value=await super.observe();if(this.observations<4)value.elements=[];return value;}}
  const driver=new DelayedDriver(),devices=new FakeDevices(driver);
  const testPlan=plan({type:'observe',screenshot:false,tree:true},{id:'visible',kind:'ui_locator',description:'button becomes visible',elementSelector:{resourceId:'go'},locatorProperty:'visible',expected:true,timeoutMs:1000});
  try{const report=await new RunCoordinator(store,profile,{deviceAllocator:devices}).run(spec(testPlan),project,testPlan);assert.equal(report.verdict,'passed');assert.ok(driver.observations>=4);}
  finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('secret fill reaches only a confirmed password target and stays out of run events',async()=>{
  const {root,store}=await workspace(),secret='test-only-secret';
  class PasswordDriver extends FakeDriver{override async observe(){const value=await super.observe();value.elements=[{id:'password',text:'',textAvailable:false,description:'',resourceId:'password',className:'EditText',role:'textbox',clickable:true,visible:true,enabled:true,editable:true,password:true,bounds:[100,100,500,220]}];return value;}}
  const driver=new PasswordDriver(),devices=new FakeDevices(driver),testPlan=plan({type:'fill_secret',selector:{resourceId:'password'},secretName:'accountPassword',timeoutMs:1000},{id:'foreground',kind:'foreground',description:'foreground',target:project.appId,expected:project.appId});
  try{const report=await new RunCoordinator(store,profile,{deviceAllocator:devices,secretResolver:()=>secret}).run(spec(testPlan),project,testPlan);assert.equal(report.verdict,'passed');assert.equal((driver.actions[0] as any)?.sensitive,true);assert.equal((driver.actions[0] as any)?.text,secret);const events=await store.events(report.attemptId);assert.doesNotMatch(JSON.stringify(events),new RegExp(secret));const evidence:any=await store.get('evidence-bundles',report.evidenceBundleId);assert.ok(evidence.warnings.some((warning:string)=>warning.includes('without reading')));}
  finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('a frozen plan cannot run after the project App identity changes', async () => {
  const {root, store} = await workspace();
  const driver = new FakeDriver(); const devices = new FakeDevices(driver);
  const testPlan = plan({type: 'observe', screenshot: true, tree: true}, {id: 'foreground', kind: 'foreground', description: 'foreground', target: project.appId, expected: project.appId});
  const changed = ProjectSchema.parse({...project, appId: 'com.example.changed', updatedAt: now()});
  const changedSpec = RunSpecSchema.parse({...spec(testPlan), appId: changed.appId});
  try {
    await assert.rejects(new RunCoordinator(store, profile, {deviceAllocator: devices}).run(changedSpec, changed, testPlan), /Project identity changed/);
    assert.equal(devices.acquired, 0);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('WebView steps resolve a frozen URL to one runtime target before mutation', async () => {
  const {root, store} = await workspace();
  const driver = new FakeDriver(); const devices = new FakeDevices(driver);
  const testPlan = plan({type: 'webview', action: {type: 'click', targetUrl: 'https://example.test/page', expectedUrl: 'https://example.test/page', selector: '#submit'}}, {id: 'foreground', kind: 'foreground', description: 'foreground', target: project.appId, expected: project.appId});
  try {
    const report = await new RunCoordinator(store, profile, {deviceAllocator: devices}).run(spec(testPlan), project, testPlan);
    assert.equal(report.verdict, 'passed');
    const {timeoutMs,...action}=driver.webviews[1] as {timeoutMs:number;[key:string]:unknown};assert.ok(timeoutMs>0&&timeoutMs<=5000,'The native renderer receives only the remaining action budget');
    assert.deepEqual([driver.webviews[0],action], [{type: 'list'}, {type: 'click', expectedUrl: 'https://example.test/page', selector: '#submit', targetId: 'runtime-target'}]);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('unknown action outcome is attempted once and never replayed', async () => {
  const {root, store} = await workspace();
  const driver = new FakeDriver(true); const devices = new FakeDevices(driver);
  const first = plan({type: 'tap', selector: {resourceId: 'go'}, timeoutMs: 1000}, {id: 'visible', kind: 'ui_element', description: 'button exists', elementSelector: {resourceId: 'go'}, expected: true});
  const testPlan = TestPlanSchema.parse({...first, cases: [...first.cases, {...first.cases[0]!, id: 'case_two', steps: [{id: 'observe_two', title: 'Observe', action: {type: 'observe', screenshot: true, tree: true}}]}]});
  try {
    const report = await new RunCoordinator(store, profile, {deviceAllocator: devices}).run(spec(testPlan), project, testPlan);
    assert.equal(driver.acts, 1);
    assert.equal(driver.launches, 1);
    assert.equal(report.verdict, 'inconclusive');
    assert.equal(report.caseResults[1]?.verdict, 'blocked');
    const events = await store.events(report.attemptId);
    assert.equal(events.filter(event => event.type === 'action_intent').length, 1);
    assert.equal(events.filter(event => event.type === 'action_failed').length, 1);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('incomplete network evidence cannot produce a passing verdict', async () => {
  const {root, store} = await workspace();
  const driver = new FakeDriver(); const devices = new FakeDevices(driver);
  const traffic = new FakeTraffic({flows: [], inflight: 1, droppedFlows: 0, observedRequestsComplete: false});
  const testPlan = plan({type: 'observe', screenshot: false, tree: true}, {id: 'network', kind: 'network_count', description: 'one request', target: 'api.example.test/items', expected: 1, operator: 'equals'});
  try {
    const report = await new RunCoordinator(store, profile, {deviceAllocator: devices, trafficFactory: () => traffic}).run(spec(testPlan, true), project, testPlan);
    assert.equal(report.verdict, 'inconclusive');
    const evidence: any = await store.get('evidence-bundles', report.evidenceBundleId);
    assert.equal(evidence.completeness.network, 'partial');
    assert.equal(traffic.started, 1); assert.equal(traffic.closed, 1);
  } finally { store.close(); await rm(root, {recursive: true, force: true}); }
});

await test('one Wright fill accepts 10000 Unicode characters and dispatches bounded confirmed native continuations',async()=>{
 const {root,store}=await workspace(),text='a'.repeat(3998)+'👩‍🚀'+'b'.repeat(4500);let value='';
 class LongInputDriver extends FakeDriver{
  override async observe(){const frame=await super.observe();frame.elements=[{id:'input',nativeId:'input',text:value,textAvailable:true,description:'',resourceId:'input',className:'EditText',role:'textbox',clickable:true,editable:true,focused:true,visible:true,enabled:true,bounds:[0,0,800,120]}];return frame;}
  override async act(action:Action){this.acts++;this.actions.push(action);if(action.type==='fill')value=action.text;else if(action.type==='append')value+=action.text;}
 }
 const driver=new LongInputDriver(),testPlan=plan({type:'fill',selector:{resourceId:'input'},text,timeoutMs:30000},{id:'text',kind:'ui_locator',description:'exact long text',elementSelector:{resourceId:'input'},locatorProperty:'text',expected:text,operator:'equals'});
 try{const report=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver)}).run(spec(testPlan),project,testPlan);assert.equal(report.verdict,'passed',JSON.stringify(report));assert.equal(value,text);assert.deepEqual(driver.actions.map(action=>action.type),['fill','append','append']);assert.ok(driver.actions.every(action=>!('text'in action)||action.text.length<=4000));assert.equal(driver.actions.map(action=>'text'in action?action.text:'').join(''),text);}
 finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('network assertions are scoped to each case instead of reusing a previous case flow',async()=>{
  const {root,store}=await workspace(),driver=new FakeDriver(),devices=new FakeDevices(driver),flow={id:'flow_one',scenarioId:'scenario',method:'GET',url:'https://api.example.test/items',startedAt:now(),endedAt:now(),status:200,complete:true};let snapshots=0;
  const traffic:TrafficProvider={start:async()=>{},close:async()=>{},snapshot:async()=>({flows:++snapshots>=2?[flow]:[],inflight:0,droppedFlows:0,observedRequestsComplete:true})};
  const first=plan({type:'observe',screenshot:false,tree:true},{id:'first_network',kind:'network_count',description:'first case sees one request',target:'api.example.test/items',expected:1,operator:'equals'});
  const testPlan=TestPlanSchema.parse({...first,cases:[first.cases[0]!,{...first.cases[0]!,id:'case_two',checks:[{...first.cases[0]!.checks[0]!,id:'second_network',description:'second case starts with no request',expected:0}]}]});
  try{const report=await new RunCoordinator(store,profile,{deviceAllocator:devices,trafficFactory:()=>traffic}).run(spec(testPlan,true),project,testPlan);assert.deepEqual(report.caseResults.map(result=>result.verdict),['passed','passed']);}
  finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('report traces and exports discover their run-scoped network artifacts',async()=>{
 const {root,store}=await workspace(),driver=new FakeDriver(),flow={id:'b'.repeat(24),scenarioId:'scenario',method:'GET',url:'https://api.example.test/items',startedAt:now(),endedAt:now(),status:200,complete:true},traffic=new FakeTraffic({flows:[flow],inflight:0,droppedFlows:0,observedRequestsComplete:true});
 const testPlan=plan({type:'observe',screenshot:false,tree:true},{id:'network',kind:'network_count',description:'one request',target:'api.example.test/items',expected:1,operator:'equals'});
 try{await store.put('test-plans',testPlan.id,testPlan,true);const report=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver),trafficFactory:()=>traffic}).run(spec(testPlan,true),project,testPlan),directory=store.file('artifacts',report.attemptId,'network');await mkdir(directory,{recursive:true});await writeFile(path.join(directory,`flow_${flow.id}.json`),JSON.stringify(flow));const trace=await reportTrace(store,report.id);assert.ok(trace.artifacts.includes(`artifacts/${report.attemptId}/network/flow_${flow.id}.json`));}
 finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('Harmony waits for observed focus after one acknowledged click without redispatching input',async()=>{
 const {HarmonyCliControl}=await import(process.cwd()+'/packages/device/dist/harmony-cli-control.js');
 let observations=0;const calls:string[][]=[];
 const target:any={nativeId:'window:field',resourceId:'input',packageName:'dev.vela.demo',className:'TextInput',text:'',bounds:[0,0,100,50]};
 const control=new HarmonyCliControl('fixture',async(_serial:string,args:string[])=>{if(args[1]==='--version')return'5.1.1.1';calls.push(args);return'';},async()=>Buffer.from(JSON.stringify({attributes:{bundleName:'dev.vela.demo',focused:++observations>=2?'true':'false'},children:[{attributes:{hashcode:'window:field',id:'input',type:'TextInput',focused:observations>=3?'true':'false',enabled:'true',text:'',bounds:'[0,100][100,150]'}}]})));
 await control.inputText(target,10,10,'Vela');assert.equal(observations,3);assert.deepEqual(calls.map(args=>args[2]),['click','text']);
});

await test('Harmony reuses isolated capture artifacts until its driver session closes',async()=>{
 const {HarmonyArtifactCapture}=await import(process.cwd()+'/packages/device/dist/harmony-official.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-harmony-capture-test-')),shellCalls:string[][]=[],receiveCalls:string[][]=[],removed:Array<{file:string;recursive:boolean}>=[];let directories=0;
 const png=Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),Buffer.alloc(16)]);
 let remoteImage:Buffer|undefined,nextImage=Buffer.concat([png,Buffer.alloc(64,1)]);
 const capture=new HarmonyArtifactCapture('fixture',{
  createId:()=> 'session-one',temporaryRoot:()=>root,
  makeTempDirectory:async(prefix:string)=>{directories++;return mkdtemp(prefix);},
  shell:async(_serial:string,args:string[])=>{shellCalls.push(args);if(args[0]==='rm'&&args.includes('/data/local/tmp/vela-session-one.png'))remoteImage=undefined;if(args[1]==='screenCap'){const previous=remoteImage??Buffer.alloc(0);remoteImage=Buffer.concat([nextImage,previous.subarray(nextImage.length)]);}return'';},
  receive:async(_serial:string,args:string[])=>{receiveCalls.push(args);await writeFile(args[3]!,args[2]!.endsWith('.png')?remoteImage!:Buffer.from('{"round":1}'));return'';},
  remove:async(file:string,options:{recursive?:boolean;force?:boolean})=>{removed.push({file,recursive:options.recursive===true});await rm(file,options);},
 });
 try{
  assert.equal((await capture.capture('json')).toString(),'{"round":1}');await capture.capture('json');assert.deepEqual(await capture.capture('png'),nextImage);
  nextImage=png;assert.deepEqual(await capture.capture('png'),png,'A smaller native image must not keep the previous file tail');
  assert.equal(directories,1);assert.equal(new Set(receiveCalls.filter(call=>call[2]!.endsWith('.json')).map(call=>call[2])).size,1);assert.equal(new Set(receiveCalls.map(call=>path.dirname(call[3]!))).size,1);
  assert.deepEqual(shellCalls.slice(-2),[['rm','-f','/data/local/tmp/vela-session-one.png'],['uitest','screenCap','-p','/data/local/tmp/vela-session-one.png']]);
  await capture.close();await capture.close();assert.equal(shellCalls.filter(call=>call[0]==='rm').length,3);assert.equal(removed.filter(call=>call.recursive).length,1);await assert.rejects(access(path.dirname(receiveCalls[0]![3]!)));
  await assert.rejects(capture.capture('json'),/closed/);
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('Harmony capture failure remains separate from final artifact cleanup',async()=>{
 const {HarmonyArtifactCapture}=await import(process.cwd()+'/packages/device/dist/harmony-official.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-harmony-capture-failure-'));let cleanup=0;
 const capture=new HarmonyArtifactCapture('fixture',{
  createId:()=> 'session-failure',temporaryRoot:()=>root,
  shell:async(_serial:string,args:string[])=>{if(args[0]==='rm'){cleanup++;if(cleanup===1)throw Error('fixture cleanup failure');return'';}return'[Fail] fixture capture failure';},
  receive:async()=>{throw Error('receive must not run');},
 });
 try{await assert.rejects(capture.capture('json'),/fixture capture failure/);await assert.rejects(capture.close(),/artifact cleanup failed/);await capture.close();await capture.close();assert.equal(cleanup,2);}
 finally{await rm(root,{recursive:true,force:true});}
});
