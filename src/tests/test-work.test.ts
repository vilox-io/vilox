import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {Store,id} from '../store.js';
import {ProjectSchema,RuleSchema,type Device} from '../contracts.js';
import {createScenario} from '../scenarios.js';
import {TestWorks} from '../test-work.js';
const device:Device={id:'test-device',name:'test phone',platform:'android',kind:'physical',status:'device'};
async function fixture(){
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-work-')));await store.init();await store.put('projects','bili',ProjectSchema.parse({id:'bili',name:'Bilibili',appId:'tv.danmaku.bili'}));await store.put('sources','source',{name:'requirements',hash:'source',topics:[],images:{}});
 const calls:{method:string;input:any;owner?:string}[]=[];
 const works=new TestWorks(store,async(method,input,owner)=>{
  calls.push({method,input,owner});
  if(method==='mission.start'){
   const m={...input,id:id('mission'),createdAt:'now',ownerPid:process.pid,status:input.device?'running':'waiting_device',stage:'understanding',taskIds:[],runIds:[],discoveryRunIds:[],scenarioIds:[],gaps:[],timeline:[],verdict:'inconclusive'};await store.put('missions',m.id,m);return m;
  }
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
