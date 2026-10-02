import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {Store} from '../store.js';
import {ProjectSchema,SuiteSchema} from '../contracts.js';
import {freezeExecution} from '../execution-package.js';
import {VersionRuns} from '../version-runs.js';
import {seedVersionWork} from './support/selected-build-fixtures.js';
const gate=()=>{let release!:()=>void;const promise=new Promise<void>(resolve=>{release=resolve});return{promise,release}};
async function fixture(){
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-version-lifecycle-')),store=new Store(root);
 await store.init();
 const project=ProjectSchema.parse({id:'p',name:'test',appId:'tv.danmaku.bili'});
 await store.put('projects','p',project);
 await store.put('sources','s',{name:'req',hash:'h',topics:[{id:'r',text:'show title'}],images:{}});
 const suite=SuiteSchema.parse({id:'suite',projectId:'p',title:'test',sourceHash:'h',sourceName:'req',createdAt:'now',coverage:[{sourceId:'r',caseIds:['a','b'],reason:'both'}],cases:['a','b'].map(id=>({id,title:id,goal:'show title',steps:['show title'],sourceIds:['r'],resourceKeys:[],resourceBasis:'read-only independent local display',checks:[{id:'title',kind:'ui_text',description:'title',expected:'title',phase:'after_step',stepIndex:0}]}))});
 const pkg=await freezeExecution(store,project,'s',suite,[],false,false);
 const reference={id:'reference',projectId:'p',executionPackageId:pkg.id,runIds:[],status:'completed',gaps:[]};
 await store.put('missions','reference',reference);
 await seedVersionWork(store,'w',project.id);
 return{root,store,reference};
}
test('a failed lane cannot finish the regression while another independent lane still owns work',async()=>{
 const {root,store,reference}=await fixture();
 const failed=gate(),started=gate(),finish=gate();let finished=false;
 const missions={replay:async(_key:string,device:any)=>{
  if(device.id==='sim-a'){failed.release();throw Error('first lane failure')}
  const child={...reference,id:'child'};await store.put('missions','child',child);return child;
 },wait:async()=>{started.release();await finish.promise;finished=true},cancel:async()=>{finish.release()}};
 const versions=new VersionRuns(store,missions as any);
 try{
  const record=await versions.start({workId:'w',referenceMissionId:'reference',devices:['sim-a','sim-b'].map(id=>({id,name:id,platform:'android',kind:'simulator',status:'device'}))});
  await Promise.all([failed.promise,started.promise]);
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal((await store.get<any>('version-runs',record.id)).status,'running');
  let returned=false;const waiting=versions.wait(record.id).then(()=>{returned=true});
  await new Promise(resolve=>setImmediate(resolve));assert.equal(returned,false);
  finish.release();await waiting;
  assert.equal(finished,true);
  const final=await store.get<any>('version-runs',record.id);
  assert.equal(final.status,'blocked');assert.match(final.summary,/sim-a: first lane failure/);
  assert.ok(final.endedAt);assert.deepEqual(final.missionIds,['child']);
 }finally{finish.release();await versions.close();await rm(root,{recursive:true,force:true})}
});

test('stop during child creation waits for registration and child cleanup before returning',async()=>{
 const {root,store,reference}=await fixture();
 const launching=gate(),launch=gate(),cancelling=gate(),cleanup=gate();let cancelCalls=0;
 const missions={replay:async()=>{
  launching.release();await launch.promise;
  const child={...reference,id:'late-child',status:'running'};await store.put('missions','late-child',child);return child;
 },cancel:async(key:string)=>{assert.equal(key,'late-child');cancelCalls++;cancelling.release();await cleanup.promise;await store.put('missions','late-child',{...reference,id:'late-child',status:'cancelled'})},wait:async()=>{await cleanup.promise}};
 const versions=new VersionRuns(store,missions as any);
 try{
  const record=await versions.start({workId:'w',referenceMissionId:'reference',devices:[{id:'sim',name:'test',platform:'android',kind:'simulator',status:'device'}]});
  await launching.promise;
  let stopped=false;const stopping=versions.cancel(record.id).then(value=>{stopped=true;return value});
  await new Promise(resolve=>setImmediate(resolve));assert.equal(stopped,false);
  launch.release();await cancelling.promise;
  assert.equal(stopped,false);
  assert.equal((await store.get<any>('version-runs',record.id)).status,'running');
  cleanup.release();const result=await stopping as any;
  assert.equal(result.status,'cancelled');assert.equal(cancelCalls,1);
  assert.deepEqual(result.missionIds,['late-child']);
  assert.equal((await store.get<any>('missions','late-child')).status,'cancelled');
 }finally{launch.release();cleanup.release();await versions.close();await rm(root,{recursive:true,force:true})}
});
