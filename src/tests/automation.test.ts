import assert from 'node:assert/strict';
import test from 'node:test';
import {access,mkdtemp,rm,writeFile,mkdir} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {ObservationUnavailableError,TargetChangedError, type Driver} from '@vilox/device/integration';
import type {Action, Device, Element, Observation} from '@vilox/device/protocol';
import {WrightCorePolicy, RunCoordinator, type DeviceAllocator, type TrafficProvider} from '@vilox/wright';
import {ProjectSchema, RunSpecSchema, TestPlanSchema, CheckSchema, type NetworkObservation} from '@vilox/wright';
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
async function workspace() { const root = await mkdtemp(path.join(os.tmpdir(), 'vilox-run-')); const store = new Store(root); await store.init(); return {root, store}; }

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
 const {scrollRect,resolveScroll}=await import('@vilox/device/integration');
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

await test('semantic admission, navigation and waiting do not require pixels from an animated App',async()=>{
 const {root,store}=await workspace();
 class AnimatedDriver extends FakeDriver{
  pixelRequests=0;
  override async observe(options:{screenshot?:boolean}={}){if(options.screenshot!==false){this.pixelRequests++;throw new ObservationUnavailableError('Animated pixels are not aligned');}return super.observe();}
 }
 const driver=new AnimatedDriver(),base=plan({type:'open_url',url:'example://search'}, {id:'visible',kind:'ui_locator',description:'Native target is visible',elementSelector:{resourceId:'go'},locatorProperty:'visible',expected:true});
 const testPlan=TestPlanSchema.parse({...base,cases:base.cases.map(testCase=>({...testCase,steps:[...testCase.steps,{id:'settle',title:'Wait for network',action:{type:'wait',milliseconds:1}}]}))});
 try{
  const report=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver)}).run(spec(testPlan),project,testPlan);
  assert.equal(report.verdict,'passed');assert.deepEqual(driver.actions.map(action=>action.type),['open_url']);assert.equal(driver.pixelRequests,0);
 }finally{store.close();await rm(root,{recursive:true,force:true});}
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
 const {root,store}=await workspace(),text='a'.repeat(3998)+'👩‍🚀'+'b'.repeat(5997);let value='';
 class LongInputDriver extends FakeDriver{
  override async observe(){const frame=await super.observe();frame.elements=[{id:'input',nativeId:'input',text:value,textAvailable:true,description:'',resourceId:'input',className:'EditText',role:'textbox',clickable:true,editable:true,focused:true,visible:true,enabled:true,bounds:[0,0,800,120]}];return frame;}
  override async act(action:Action){this.acts++;this.actions.push(action);if(action.type==='fill')value=action.text;else if(action.type==='append')value+=action.text;}
 }
 const driver=new LongInputDriver(),testPlan=plan({type:'fill',selector:{resourceId:'input'},text,timeoutMs:30000},{id:'text',kind:'ui_locator',description:'exact long text',elementSelector:{resourceId:'input'},locatorProperty:'text',expected:text,operator:'equals'});
 try{const report=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver)}).run(spec(testPlan),project,testPlan);assert.equal(report.verdict,'passed',JSON.stringify(report));assert.equal(value,text);assert.deepEqual(driver.actions.map(action=>action.type),['fill','append','append']);assert.ok(driver.actions.every(action=>!('text'in action)||action.text.length<=4000));assert.equal(driver.actions.map(action=>'text'in action?action.text:'').join(''),text);}
 finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('iOS Unicode fill uses native-sized chunks and the declared whole-input deadline',async()=>{
 const {root,store}=await workspace(),selected:Device={...device,platform:'ios'},text='a'.repeat(3998)+'👩‍🚀'+'b'.repeat(5997);let value='';
 class NativeSizedInput extends FakeDriver{
  override readonly device=selected;
  override async observe(){const frame=await super.observe();frame.elements=[{id:'input',nativeId:'input',text:value,textAvailable:true,description:'',resourceId:'input',className:'TextField',role:'textbox',clickable:true,editable:true,focused:true,visible:true,enabled:true,bounds:[0,0,800,120]}];return frame;}
  override async act(action:Action){if(!('text'in action)||action.text.length>400)throw new Error('Native request exceeds the reliable typing window');this.actions.push(action);this.acts++;if(action.type==='fill')value=action.text;else if(action.type==='append')value+=action.text;}
 }
 const driver=new NativeSizedInput(),iosProject=ProjectSchema.parse({...project,platform:'ios',caseMaxActions:40}),base=plan({type:'fill',selector:{resourceId:'input'},text},{id:'text',kind:'ui_locator',description:'exact input',elementSelector:{resourceId:'input'},locatorProperty:'text',expected:text,operator:'equals'}),testPlan=TestPlanSchema.parse({...base,project:{appId:project.appId,platform:'ios'}}),run=RunSpecSchema.parse({...spec(testPlan),platform:'ios',caseMaxActions:40});
 const allocator:DeviceAllocator={list:async()=>[selected],open:()=>driver,acquire:async()=>async()=>{}};
 try{const report=await new RunCoordinator(store,profile,{deviceAllocator:allocator}).run(run,iosProject,testPlan);assert.equal(report.verdict,'passed',JSON.stringify(report));assert.equal(value,text);assert.equal(driver.actions[0]!.type,'fill');assert.ok(driver.actions.slice(1).every(action=>action.type==='append'));assert.ok(driver.actions.length<=26);assert.equal(driver.actions.map(action=>'text'in action?action.text:'').join(''),text);assert.equal((testPlan.cases[0]!.steps[0]!.action as {timeoutMs:number}).timeoutMs,300000);}
 finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('long input stops after prefix drift, unknown native outcome or its explicit deadline without replaying accepted text',async()=>{
 for(const mode of ['prefix_drift','transport_unknown','deadline'] as const){
  const {root,store}=await workspace(),selected:Device={...device,platform:'ios'},text='x'.repeat(1600);let value='',releases=0;
  class InterruptedInput extends FakeDriver{
   override readonly device=selected;
   override async observe(){const frame=await super.observe();frame.elements=[{id:'input',nativeId:'input',text:mode==='prefix_drift'&&this.actions.length===1?value+'external-change':value,textAvailable:true,description:'',resourceId:'input',className:'TextField',role:'textbox',clickable:true,editable:true,focused:true,visible:true,enabled:true,bounds:[0,0,800,120]}];return frame;}
   override async act(action:Action){this.actions.push(action);this.acts++;if(mode==='transport_unknown'&&this.actions.length===2)throw new Error('Bridge disconnected during input');if(mode==='deadline'&&this.actions.length===2)await new Promise(resolve=>setTimeout(resolve,1500));if(action.type==='fill')value=action.text;else if(action.type==='append')value+=action.text;}
  }
  const driver=new InterruptedInput(),iosProject=ProjectSchema.parse({...project,platform:'ios'}),base=plan({type:'fill',selector:{resourceId:'input'},text,timeoutMs:1000},{id:'text',kind:'ui_locator',description:'whole input',elementSelector:{resourceId:'input'},locatorProperty:'text',expected:text,operator:'equals'}),testPlan=TestPlanSchema.parse({...base,project:{appId:project.appId,platform:'ios'}}),run=RunSpecSchema.parse({...spec(testPlan),platform:'ios'});
  const allocator:DeviceAllocator={list:async()=>[selected],open:()=>driver,acquire:async()=>async()=>{releases++;}};
  try{const report=await new RunCoordinator(store,profile,{deviceAllocator:allocator}).run(run,iosProject,testPlan);assert.notEqual(report.verdict,'passed');assert.equal(driver.actions[0]!.type,'fill');assert.equal(driver.actions.length,mode==='prefix_drift'?1:2,'No suffix or accepted prefix is replayed');assert.ok(driver.actions.slice(1).every(action=>action.type==='append'));assert.equal(releases,1);assert.equal((await store.get<any>('run-attempts',report.attemptId)).cleanup.status,'complete');if(mode==='transport_unknown'||mode==='deadline')assert.equal(report.caseResults[0]!.outcome,'action_unknown');}
  finally{store.close();await rm(root,{recursive:true,force:true});}
 }
});

await test('network assertions are scoped to each case instead of reusing a previous case flow',async()=>{
  const {root,store}=await workspace(),driver=new FakeDriver(),devices=new FakeDevices(driver),flow={id:'flow_one',scenarioId:'scenario',method:'GET',url:'https://api.example.test/items',startedAt:now(),endedAt:now(),status:200,complete:true};let snapshots=0;
  const traffic:TrafficProvider={start:async()=>{},close:async()=>{},snapshot:async()=>({flows:++snapshots>=2?[flow]:[],inflight:0,droppedFlows:0,observedRequestsComplete:true})};
  const first=plan({type:'observe',screenshot:false,tree:true},{id:'first_network',kind:'network_count',description:'first case sees one request',target:'api.example.test/items',expected:1,operator:'equals'});
  const testPlan=TestPlanSchema.parse({...first,cases:[first.cases[0]!,{...first.cases[0]!,id:'case_two',checks:[{...first.cases[0]!.checks[0]!,id:'second_network',description:'second case starts with no request',expected:0}]}]});
  try{const report=await new RunCoordinator(store,profile,{deviceAllocator:devices,trafficFactory:()=>traffic}).run(spec(testPlan,true),project,testPlan);assert.deepEqual(report.caseResults.map(result=>result.verdict),['passed','passed']);}
  finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('text checks reject ambiguous or empty comparison definitions before execution',()=>{
 for(const kind of ['ui_text','foreground'] as const){
  const base={id:'text',kind,description:'Declared text comparison'};
  for(const check of [{},{operator:'equals',expected:''},{operator:'contains',target:' '},{operator:'absent',expected:'Missing'},{operator:'absent',target:'Missing',expected:'Other'}])assert.equal(CheckSchema.safeParse({...base,...check}).success,false);
  for(const check of [{expected:'Visible'},{target:'Visible'},{operator:'contains',expected:'Visible'},{operator:'absent',target:'Missing'},{operator:'absent',target:'Missing',expected:'Missing'}])assert.equal(CheckSchema.safeParse({...base,...check}).success,true);
 }
});
await test('positive Locator checks use fresh exposed semantics while absence requires complete native scope',async()=>{
 for(const absent of [false,true]){
  const {root,store}=await workspace();let completeReads=0,normalReads=0;
  class ScopedReads extends FakeDriver{
   override async observe(options?:{completeTree?:boolean}){const frame=await super.observe();if(options?.completeTree){completeReads++;if(!absent)throw new Error('Unnecessary full native capture');}else normalReads++;frame.treeComplete=options?.completeTree===true;return frame;}
  }
  const driver=new ScopedReads(),testPlan=plan({type:'observe',screenshot:false,tree:true},{id:'scope',kind:'ui_locator',description:absent?'prove target absence':'prove visible exposed control',elementSelector:{resourceId:absent?'missing':'go'},locatorProperty:absent?'present':'visible',expected:!absent,operator:'equals',timeoutMs:1000});
  try{const report=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver)}).run(spec(testPlan),project,testPlan);assert.equal(report.verdict,'passed',JSON.stringify(report));assert.ok(normalReads>0);assert.equal(completeReads,absent?1:0);}
  finally{store.close();await rm(root,{recursive:true,force:true});}
 }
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
 const target:any={nativeId:'window:field',resourceId:'input',packageName:'dev.vilox.demo',className:'TextInput',text:'',bounds:[0,0,100,50]};
 const control=new HarmonyCliControl('fixture',async(_serial:string,args:string[])=>{if(args[1]==='--version')return'5.1.1.1';calls.push(args);return'';},async()=>Buffer.from(JSON.stringify({attributes:{bundleName:'dev.vilox.demo',focused:++observations>=2?'true':'false'},children:[{attributes:{hashcode:'window:field',id:'input',type:'TextInput',focused:observations>=3?'true':'false',enabled:'true',text:'',bounds:'[0,100][100,150]'}}]})));
 await control.inputText(target,10,10,'Vilox');assert.equal(observations,3);assert.deepEqual(calls.map(args=>args[2]),['click','text']);
});

await test('Harmony reuses isolated capture artifacts until its driver session closes',async()=>{
 const {HarmonyArtifactCapture}=await import(process.cwd()+'/packages/device/dist/harmony-official.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-harmony-capture-test-')),shellCalls:string[][]=[],receiveCalls:string[][]=[],removed:Array<{file:string;recursive:boolean}>=[];let directories=0;
 const png=Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),Buffer.alloc(16)]);
 let remoteImage:Buffer|undefined,nextImage=Buffer.concat([png,Buffer.alloc(64,1)]);
 const capture=new HarmonyArtifactCapture('fixture',{
  createId:()=> 'session-one',temporaryRoot:()=>root,
  makeTempDirectory:async(prefix:string)=>{directories++;return mkdtemp(prefix);},
  shell:async(_serial:string,args:string[])=>{shellCalls.push(args);if(args[0]==='rm'&&args.includes('/data/local/tmp/vilox-session-one.png'))remoteImage=undefined;if(args[1]==='screenCap'){const previous=remoteImage??Buffer.alloc(0);remoteImage=Buffer.concat([nextImage,previous.subarray(nextImage.length)]);}return'';},
  receive:async(_serial:string,args:string[])=>{receiveCalls.push(args);await writeFile(args[3]!,args[2]!.endsWith('.png')?remoteImage!:Buffer.from('{"round":1}'));return'';},
  remove:async(file:string,options:{recursive?:boolean;force?:boolean})=>{removed.push({file,recursive:options.recursive===true});await rm(file,options);},
 });
 try{
  assert.equal((await capture.capture('json')).toString(),'{"round":1}');await capture.capture('json');assert.deepEqual(await capture.capture('png'),nextImage);
  nextImage=png;assert.deepEqual(await capture.capture('png'),png,'A smaller native image must not keep the previous file tail');
  assert.equal(directories,1);assert.equal(new Set(receiveCalls.filter(call=>call[2]!.endsWith('.json')).map(call=>call[2])).size,1);assert.equal(new Set(receiveCalls.map(call=>path.dirname(call[3]!))).size,1);
  assert.deepEqual(shellCalls.slice(-2),[['rm','-f','/data/local/tmp/vilox-session-one.png'],['uitest','screenCap','-p','/data/local/tmp/vilox-session-one.png']]);
  await capture.close();await capture.close();assert.equal(shellCalls.filter(call=>call[0]==='rm').length,3);assert.equal(removed.filter(call=>call.recursive).length,1);await assert.rejects(access(path.dirname(receiveCalls[0]![3]!)));
  await assert.rejects(capture.capture('json'),/closed/);
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('Harmony capture failure remains separate from final artifact cleanup',async()=>{
 const {HarmonyArtifactCapture}=await import(process.cwd()+'/packages/device/dist/harmony-official.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-harmony-capture-failure-'));let cleanup=0;
 const capture=new HarmonyArtifactCapture('fixture',{
  createId:()=> 'session-failure',temporaryRoot:()=>root,
  shell:async(_serial:string,args:string[])=>{if(args[0]==='rm'){cleanup++;if(cleanup===1)throw Error('fixture cleanup failure');return'';}return'[Fail] fixture capture failure';},
  receive:async()=>{throw Error('receive must not run');},
 });
 try{await assert.rejects(capture.capture('json'),/fixture capture failure/);await assert.rejects(capture.close(),/artifact cleanup failed/);await capture.close();await capture.close();assert.equal(cleanup,2);}
 finally{await rm(root,{recursive:true,force:true});}
});

await test('zero action timeout executes ready targets under the enclosing bounded case',async()=>{
 const examples=[
  {type:'tap',selector:{resourceId:'go'},inputs:1},
  {type:'wait_for',selector:{resourceId:'go'},state:'attached',inputs:0},
  {type:'set_checked',selector:{resourceId:'go'},checked:true,inputs:0},
  {type:'scroll',selector:{resourceId:'list'},direction:'up',inputs:1},
  {type:'scroll_to',selector:{resourceId:'go'},container:{resourceId:'list'},maxSwipes:1,inputs:0},
  {type:'pinch',selector:{resourceId:'go'},scale:.8,inputs:1},
  {type:'drag',selector:{resourceId:'go'},target:{resourceId:'destination'},inputs:1},
 ];
 for(const example of examples){
  const {root,store}=await workspace();
  class ReadyTargets extends FakeDriver{
   override async observe(){const frame=await super.observe();frame.elements=[
    {id:'list',nativeId:'list',text:'',description:'',resourceId:'list',className:'RecyclerView',role:'list',clickable:false,scrollable:true,visible:true,enabled:true,bounds:[0,0,1080,2400]},
    {...frame.elements[0]!,nativeId:'go',parentId:'list',checkable:true,checked:true},
    {id:'destination',nativeId:'destination',parentId:'list',text:'Destination',description:'',resourceId:'destination',className:'Button',clickable:true,visible:true,enabled:true,bounds:[600,100,900,300]},
   ];return frame;}
  }
  const driver=new ReadyTargets(),{inputs,...action}=example,testPlan=plan({...action,timeoutMs:0},{id:'foreground',kind:'foreground',description:'same App',expected:project.appId}),bounded=RunSpecSchema.parse({...spec(testPlan),caseTimeoutMs:1000});
  try{
   const report=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver)}).run(bounded,project,testPlan);
   assert.equal(report.verdict,'passed',`${example.type}: ${JSON.stringify(report.caseResults)}`);assert.equal(driver.acts,inputs,`${example.type} must preserve its native dispatch semantics`);
  }finally{store.close();await rm(root,{recursive:true,force:true});}
 }
});

await test('zero action timeout still reaches the case deadline while a positive timeout stops unresolved targets sooner',async()=>{
 for(const timeoutMs of [0,40]){
  const {root,store}=await workspace();
  class MissingTarget extends FakeDriver{override async observe(){const frame=await super.observe();frame.elements=[];return frame;}}
  const driver=new MissingTarget(),testPlan=plan({type:'wait_for',selector:{resourceId:'missing'},state:'attached',timeoutMs},{id:'foreground',kind:'foreground',description:'same App',expected:project.appId}),bounded=RunSpecSchema.parse({...spec(testPlan),caseTimeoutMs:1000}),started=performance.now();
  try{
   const report=await new RunCoordinator(store,profile,{deviceAllocator:new FakeDevices(driver),signal:AbortSignal.timeout(4000)}).run(bounded,project,testPlan),elapsed=performance.now()-started;
   assert.notEqual(report.verdict,'passed');assert.equal(driver.acts,0);assert.ok(driver.observations>1,'A valid zero timeout must not reject before its first target sample');
   if(timeoutMs===0)assert.ok(elapsed>=500&&elapsed<3500,`Zero must use the one-second enclosing case, elapsed ${elapsed}`);
   else assert.ok(elapsed<900,`The explicit positive target wait must end before the case deadline, elapsed ${elapsed}`);
  }finally{store.close();await rm(root,{recursive:true,force:true});}
 }
});

await test('positive action timeout retains admitted native ownership and blocks later inputs until settlement',async()=>{
 const {root,store}=await workspace();let admit!:()=>void,finish!:()=>void,caseFinished!:()=>void,cleanupStarted=false;
 const admitted=new Promise<void>(resolve=>{admit=resolve;}),native=new Promise<void>(resolve=>{finish=resolve;}),caseBoundary=new Promise<void>(resolve=>{caseFinished=resolve;});
 class HeldNativeInput extends FakeDriver{override async act(action:Action){this.acts++;this.actions.push(action);admit();await native;}}
 const driver=new HeldNativeInput(),devices=new FakeDevices(driver),first=plan({type:'tap',selector:{resourceId:'go'},timeoutMs:1000},{id:'foreground',kind:'foreground',description:'same App',expected:project.appId}),testPlan=TestPlanSchema.parse({...first,cases:[...first.cases,{...first.cases[0]!,id:'case_after_timeout',title:'Later input'}]}),event=store.event.bind(store);
 store.event=async(owner,type,data)=>{const result=await event(owner,type,data);if(type==='case_completed'&&(data as {caseId?:string})?.caseId==='case_one')caseFinished();if(type==='phase_started'&&(data as {phase?:string})?.phase==='cleanup')cleanupStarted=true;return result;};
 const executing=new RunCoordinator(store,profile,{deviceAllocator:devices,signal:AbortSignal.timeout(5000)}).run(RunSpecSchema.parse({...spec(testPlan),caseTimeoutMs:5000}),project,testPlan);
 try{
  await Promise.race([admitted,executing.then(report=>{throw new Error('Expected native input admission: '+JSON.stringify(report.caseResults));})]);
  await caseBoundary;await new Promise(resolve=>setImmediate(resolve));assert.equal(cleanupStarted,true,'The coordinator has entered cleanup while native input remains pending');
  assert.equal(devices.released,0,'A timeout cannot release the lease of an admitted native input');assert.equal(driver.closes,0);assert.equal(driver.acts,1);
  const attempts=await store.list<any>('run-attempts'),events=await store.events(attempts[0].id),failure=events.find(entry=>entry.type==='action_failed')!.data as {dispatched:string;error:string};
  assert.equal(failure.dispatched,'unknown');const nativeBudget=/Native action exceeded its (\d+) ms budget/.exec(failure.error);assert.ok(nativeBudget,'The explicit input timer must stop waiting before the enclosing case timer');assert.ok(Number(nativeBudget[1])<=1000);
  finish();const report=await executing;assert.equal(report.caseResults[0]!.outcome,'action_unknown');assert.equal(report.caseResults[1]!.status,'blocked');assert.equal(driver.acts,1);assert.equal(devices.released,1);assert.equal(driver.closes,1);
 }finally{finish();await executing;store.close();await rm(root,{recursive:true,force:true});}
});
