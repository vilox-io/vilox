import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {Store,id} from '../store.js';
import {ProjectSchema,RuleSchema,type Device} from '../contracts.js';
import {createScenario} from '../scenarios.js';
import {TestWorks} from '../test-work.js';
import {importAppBuild} from '../app-builds.js';
import {freezeBuildSelection,sameBuildSelection} from '../app-build-binding.js';
import {importedBuildFixture,simulatorBundle,simulatorManifest} from './support/selected-build-fixtures.js';
const device:Device={id:'test-device',name:'test phone',platform:'android',kind:'physical',status:'device'};
async function fixture(existing?:Store){
 const store=existing??new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-work-')));if(!existing){await store.init();await store.put('projects','bili',ProjectSchema.parse({id:'bili',name:'Bilibili',appId:'tv.danmaku.bili'}));await store.put('sources','source',{name:'requirements',hash:'source',topics:[],images:{}});}
 const calls:{method:string;input:any;owner?:string}[]=[];
 const works=new TestWorks(store,async(method,input,owner)=>{
  calls.push({method,input,owner});
  if(method==='mission.start'){
   const m={...input,id:id('mission'),createdAt:'now',ownerPid:process.pid,status:input.device?'running':'waiting_device',stage:'understanding',taskIds:[],runIds:[],discoveryRunIds:[],scenarioIds:[],gaps:[],timeline:[],verdict:'inconclusive'};if(m.buildId)await freezeBuildSelection(store,m.id,m);await store.put('missions',m.id,m);return m;
  }
  if(method==='mission.plan.resume'){const original=await store.get<any>('missions',input.missionId),child={...original,status:'running'};await store.put('missions',child.id,child);return child;}
  if(method==='debug.start'){const run={id:id('run'),projectId:input.projectId,device:input.device,status:'running',verdict:'inconclusive',startedAt:'now',results:[]};await store.put('runs',run.id,run);return{run};}
  if(method==='session.cancel'){const run=await store.get<any>('runs',input.runId);run.status='cancelled';await store.put('runs',run.id,run);return run;}
  if(method==='mission.cancel'){const m=await store.get<any>('missions',input.missionId);m.status='cancelled';await store.put('missions',m.id,m);return m;}
  throw Error('unexpected '+method);
 });return{store,calls,works};
}
test('one work owns full material planning and later execution, including offline preparation',async()=>{
 const {store,works,calls}=await fixture();const w=await works.create({projectId:'bili',goal:'Verify every requirement',sourceIds:['source'],authorizeTaskTools:true});
 assert.equal(w.status,'waiting_device');assert.equal(w.entries.length,1);assert.equal(calls[0]!.method,'mission.start');assert.equal(calls[0]!.input.completeSource,true);assert.equal(calls[0]!.owner,w.id);assert.equal(w.verdict,'inconclusive');assert.equal((await works.list()).length,1);
 await assert.rejects(works.create({projectId:'bili',goal:'',authorizeTaskTools:true}),/描述/);
 assert.equal((await store.list('test-works')).length,1);
});
test('iOS and Harmony create UI-only Bilibili work without silently enabling network input',async()=>{
 const {store,works,calls}=await fixture();
 for(const [platform,appId] of [['ios','com.bilibili.bilianime'],['harmony','yylx.danmaku.bili']] as const){
  const projectId='bili-'+platform,selected:Device={id:'device-'+platform,name:platform,platform,kind:'simulator',status:'device'};
  await store.put('projects',projectId,ProjectSchema.parse({id:projectId,name:platform,appId,platform}));
  await assert.rejects(works.create({projectId,goal:'verify',device:selected,captureNetwork:true,authorizeTaskTools:true}),/无抓包/);
  await assert.rejects(works.create({projectId,kind:'mock',device:selected,authorizeTaskTools:true}),/Android/);
  await assert.rejects(works.create({projectId,goal:'verify',captureNetwork:false,seedScenarioIds:['missing'],authorizeTaskTools:true}),/Mock/);
  const work=await works.create({projectId,goal:'检查首页标题',device:selected,authorizeTaskTools:true});
  assert.equal(work.current.device.platform,platform);
  assert.equal(calls.at(-1)!.input.captureNetwork,false);
  assert.equal(calls.at(-1)!.input.autoData,false);
  await assert.rejects(works.takeover(work.id),/Android/);
  assert.equal((await works.get(work.id)).current.status,'running','unsupported takeover must not stop the active run');
  await assert.rejects(works.continue(work.id,{device}),/平台/);
 }
 assert.equal((await store.list('test-works')).length,2);
});
test('iOS build preparation requires an explicit Simulator and preserves the UI-only mission contract',{skip:process.platform!=='darwin'},async()=>{
 const {store,works,calls}=await fixture();await store.put('projects','ios',ProjectSchema.parse({id:'ios',name:'Synthetic iOS fixture',appId:simulatorManifest.CFBundleIdentifier,platform:'ios'}));
 const build=await importAppBuild(store,'ios',await simulatorBundle(store.root));
 const input={projectId:'ios',goal:'版本对照',buildId:build.id,planOnly:true,authorizeTaskTools:true};
 await assert.rejects(works.create(input),/明确选择/);
 await assert.rejects(works.create({...input,device:{...device,platform:'ios'}}),/模拟器/);
 const work=await works.create({...input,device:{...device,platform:'ios',kind:'simulator'}});
 assert.equal(work.current.status,'running');assert.equal(work.buildId,build.id);
 assert.equal(calls[0]!.input.captureNetwork,false);assert.equal(calls[0]!.input.fullSourcePlan,true);
 assert.equal(calls[0]!.owner,work.id);
});
test('TestWorks.continue retains a bound external planning owner and rejects tampering before child calls or saved work changes',async()=>{
 const f=await importedBuildFixture();try{
  const {store,works,calls}=await fixture(f.store),work=await works.create({projectId:f.project.id,buildId:f.build.id,device,goal:'Resume the original fixed plan',executionMode:'external',captureNetwork:false,planOnly:true,authorizeTaskTools:true});
  const original=await store.get<any>('test-works',work.id),mission={...await store.get<any>('missions',work.entries[0]!.id),status:'blocked'};await store.put('missions',mission.id,mission);
  sameBuildSelection(original,f.selected);sameBuildSelection(mission,f.selected);assert.equal(mission.fullSourcePlan,true);assert.equal(mission.suiteId,undefined);assert.equal(calls.length,1);
  for(const [folder,key,owner] of [['test-works',original.id,original],['missions',mission.id,mission]] as const){
   const tampered={...owner,...f.candidate};await store.put(folder,key,tampered);await assert.rejects(works.continue(work.id),/binding is missing or changed/);
   assert.equal(calls.length,1);assert.deepEqual(await store.get(folder,key),tampered);if(folder==='missions')assert.deepEqual(await store.get('test-works',work.id),original);await store.put(folder,key,owner);
  }
  await assert.rejects(works.continue(work.id,{executionMode:'managed'}),/cannot change/);assert.equal(calls.length,1);assert.deepEqual(await store.get('test-works',work.id),original);
  const resumed=await works.continue(work.id);assert.equal(calls.length,2);assert.deepEqual(calls[1],{method:'mission.plan.resume',input:{executionMode:'external',missionId:mission.id},owner:work.id});
  sameBuildSelection(calls[0]!.input,f.selected);assert.equal(calls[0]!.input.executionMode,'external');sameBuildSelection(resumed,f.selected);sameBuildSelection(resumed.current,f.selected);
  assert.equal(resumed.current.executionMode,'external');assert.equal(resumed.current.id,mission.id);assert.equal(resumed.current.request,mission.request);assert.deepEqual(resumed.entries,original.entries);
  assert.deepEqual(await store.get('missions',mission.id),{...mission,status:'running'});assert.deepEqual(await store.get('build-selections',work.id),f.selected);assert.deepEqual(await store.get('build-selections',mission.id),f.selected);
 }finally{await f.close();}
});

test('manual to automatic handoff closes its session and passes independent data and captured evidence',async()=>{
 const {store,works,calls}=await fixture();const scene=createScenario('bili','input',[RuleSchema.parse({id:'r',host:'app.bilibili.com',path:'/feed',body:{title:'source data'}})]);await store.put('scenarios',scene.id,scene);
 const w=await works.create({projectId:'bili',kind:'mock',device,goal:'daily',authorizeTaskTools:true});const runId=w.entries[0]!.id;
 const next=await works.verify(w.id,{goal:'Verify text and exposure',seedScenarioIds:[scene.id]});
 assert.deepEqual(calls.map(c=>c.method),['debug.start','session.cancel','mission.start']);assert.equal((await store.get<any>('runs',runId)).status,'cancelled');assert.equal(next.id,w.id);assert.equal(next.entries.length,2);assert.equal(next.control,'automatic');
 assert.deepEqual(calls.at(-1)!.input.seedScenarioIds,[scene.id]);assert.deepEqual(calls.at(-1)!.input.evidenceRunIds,[runId]);assert.deepEqual(await store.get('scenarios',scene.id),scene);
});
test('pause releases active execution and preserves the job and first attempt',async()=>{
 const {works,calls}=await fixture();const w=await works.create({projectId:'bili',device,goal:'verify',authorizeTaskTools:true});const paused=await works.pause(w.id);
 assert.equal(paused.status,'paused');assert.equal(paused.current.status,'cancelled');assert.equal(paused.entries[0]!.id,w.entries[0]!.id);assert.equal(calls.at(-1)!.method,'mission.cancel');
 await works.takeover(w.id);const manual=await works.get(w.id);assert.equal(manual.control,'manual');assert.equal(manual.entries.length,2);assert.equal(manual.current.status,'running');
});
test('another work cannot acquire the same active phone, while its goal is retained',async()=>{
 const {works,calls}=await fixture();const first=await works.create({projectId:'bili',kind:'mock',device,authorizeTaskTools:true});const second=await works.create({projectId:'bili',device,goal:'another work',authorizeTaskTools:true});
 assert.equal(second.status,'paused');assert.match(second.error!,/设备/);assert.equal(second.entries.length,0);assert.equal(calls.length,1);assert.equal((await works.get(first.id)).current.status,'running');
});
test('a JSON sample or scenario from another client cannot enter a new work',async()=>{
 const {works,store,calls}=await fixture();await store.put('samples','other',{id:'other',projectId:'another'});
 await assert.rejects(works.create({projectId:'bili',goal:'verify',sampleIds:['other'],authorizeTaskTools:true}),/样本/);
 assert.equal(calls.length,0);assert.equal((await store.list('test-works')).length,0);
});

test('automatic work exposes registered device runs before mission completion and rejects foreign task ownership',async()=>{
 const {store,works}=await fixture();
 const work=await works.create({projectId:'bili',device,goal:'live evidence',authorizeTaskTools:true});
 const mission=await store.get<any>('missions',work.current.id);
 mission.activeTaskId='live-task';await store.put('missions',mission.id,mission);
 const task={id:'live-task',projectId:'bili',missionId:mission.id,workId:work.id,ownedRunIds:['own','other-project','other-device','missing']};
 await store.put('tasks',task.id,task);await store.put('task-progress',task.id,{summary:'observing'});
 for(const run of [{id:'own',projectId:'bili',device},{id:'other-project',projectId:'elsewhere',device},{id:'other-device',projectId:'bili',device:{...device,id:'elsewhere'}}])await store.put('runs',run.id,{...run,results:[],status:'running',verdict:'inconclusive'});
 const live=await works.get(work.id);assert.deepEqual(live.current.liveRunIds,['own']);assert.equal(live.current.activity.summary,'observing');assert.deepEqual(live.current.runIds,[]);
 assert.equal((await store.get<any>('missions',mission.id)).liveRunIds,undefined);
 for(const field of ['projectId','workId','missionId']){
  await store.put('tasks',task.id,{...task,[field]:'foreign'});
  const other=await works.get(work.id);assert.equal(other.current.liveRunIds,undefined);assert.equal(other.current.activity,undefined);
 }
});

test('pausing completed version regression refuses release while a child run still has failed cleanup',async()=>{
 const {store,works,calls}=await fixture();
 await store.put('runs','dirty-run',{id:'dirty-run',status:'completed',cleanup:{status:'failed',reason:'proxy restore failed'}});
 await store.put('missions','child',{id:'child',runIds:['dirty-run'],discoveryRunIds:[]});
 await store.put('version-runs','versions',{id:'versions',status:'completed',missionIds:['child']});
 await store.put('test-works','regression',{id:'regression',projectId:'bili',kind:'regression',title:'regression',goal:'verify',control:'automatic',entries:[{kind:'regression',id:'versions',at:'now'}],events:[]});
 await assert.rejects(works.pause('regression'),/unexpected run.cancel/);
 assert.deepEqual(calls.map(c=>c.method),['run.cancel']);
 assert.equal(calls[0]?.input.runId,'dirty-run');
 assert.equal((await store.get<any>('test-works','regression')).control,'automatic');
 const repairing=new TestWorks(store,async(method,input)=>{
  assert.equal(method,'run.cancel');assert.equal(input.runId,'dirty-run');
  await store.put('runs','dirty-run',{id:'dirty-run',status:'completed',cleanup:{status:'complete'}});
 });
 const paused=await repairing.pause('regression');assert.equal(paused.control,'paused');
});

test('secondary regression device stays unavailable until regression and descendant cleanup finish',async()=>{
 const {store,works,calls}=await fixture();
 const primary={...device,id:'primary'},secondary={...device,id:'secondary'};
 const version={id:'pool',status:'running',devices:[primary,secondary],missionIds:['child']};
 await store.put('missions','child',{id:'child',runIds:['residual'],discoveryRunIds:[]});
 await store.put('runs','residual',{id:'residual',cleanup:{status:'complete'}});
 await store.put('version-runs','pool',version);
 await store.put('test-works','pool-work',{id:'pool-work',projectId:'bili',device:primary,title:'pool regression',entries:[{kind:'regression',id:'pool'}],events:[]});
 const attempt=()=>works.create({projectId:'bili',kind:'mock',device:secondary,authorizeTaskTools:true});
 const running=await attempt();assert.equal(running.status,'paused');assert.equal(calls.length,0);
 await store.put('version-runs','pool',{...version,status:'completed'});
 await store.put('runs','residual',{id:'residual',cleanup:{status:'failed',reason:'proxy not restored'}});
 const dirty=await attempt();assert.equal(dirty.status,'paused');assert.equal(calls.length,0);
 await store.put('runs','residual',{id:'residual',cleanup:{status:'complete'}});
 const ready=await attempt();assert.equal(ready.current.status,'running');assert.deepEqual(calls.map(c=>c.method),['debug.start']);
});
