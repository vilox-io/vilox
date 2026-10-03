import test from 'node:test';import assert from 'node:assert/strict';import {mkdtemp} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';
import {missionReview} from '../mission-review.js';
import {planningGroups,combinePlanningBatches,validatePlanningBatch} from '../planning.js';
import {ProjectSchema,type SourceDocument} from '../contracts.js';import {Store,id} from '../store.js';import {Missions} from '../missions.js';import {Service} from '../service.js';import {authorizeTask} from '../task-scope.js';
const source:SourceDocument={name:'full source',hash:'frozen-source',images:{},topics:Array.from({length:29},(_,i)=>({id:`r${i}`,text:`requirement ${i}`,path:['full source',String(i)]}))};
function batch(ids:string[]){return{id:id('suite'),projectId:'p',title:'batch',sourceHash:source.hash,sourceName:source.name,createdAt:'now',planningBatch:true,cases:ids.map((key,i)=>({id:`case${i}`,title:key,goal:key,sourceIds:[key],steps:['open'],checks:[{id:'check',kind:'ui_text',description:key,expected:key,sourceIds:[key]}],design:{category:'normal',basis:'requirement',rationale:key,dataStrategy:'live',dataGoal:key}})),coverage:ids.map((key,i)=>({sourceId:key,caseIds:[`case${i}`],disposition:'covered',reason:'requirement'}))};}
test('full planning covers more than 24 cases and does not hide missing or foreign batches',()=>{
 const groups=planningGroups(source),batches=groups.map(batch),combined=combinePlanningBatches(source,'p',batches);
 assert.equal(combined.cases.length,29);assert.equal(new Set(combined.cases.map(c=>c.id)).size,29);assert.deepEqual(combined.coverage.map(c=>c.sourceId),source.topics.map(t=>t.id));
 assert.throws(()=>combinePlanningBatches(source,'p',batches.slice(0,2)),/未完成/);
 assert.throws(()=>validatePlanningBatch(source,groups[0]!,{...batches[0],sourceHash:'changed'},'p'),/来源/);
 assert.throws(()=>validatePlanningBatch(source,groups[0]!,batches[1],'p'),/指定范围/);
 const missing=structuredClone(batches[0]!);missing.coverage.pop();assert.throws(()=>validatePlanningBatch(source,groups[0]!,missing,'p'),/指定范围/);
});
test('metadata-only batch is explicit and cannot manufacture a covered case',()=>{
 const ids=planningGroups(source)[0]!,base=batch(ids),empty={...base,cases:[],coverage:ids.map(sourceId=>({sourceId,caseIds:[],disposition:'not_applicable',reason:'header only'}))};
 assert.equal(validatePlanningBatch(source,ids,empty,'p').cases.length,0);
 assert.throws(()=>validatePlanningBatch(source,ids,{...empty,coverage:empty.coverage.map(c=>({...c,disposition:'covered'}))},'p'),/状态/);
});
test('interrupted full planning resumes only unfinished batches without device operations or verification claims',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-plan-all-')));await store.init();await store.put('sources','source',source);await store.put('projects','p',ProjectSchema.parse({id:'p',name:'fixture',appId:'app.test'}));
 const seen:string[][]=[];let fail=true;
 const missions=new Missions(store,{async prepare(input){const task={...input,id:id('task'),status:'pending'};await store.put('tasks',task.id,task);return task;},async start(key){const task=await store.get<any>('tasks',key);
  if(task.kind==='analyze'){await store.put('analyses','analysis',{id:'analysis',projectId:'p',questions:[]});await store.put('tasks',key,{...task,status:'completed',analysisId:'analysis'});return;}
  assert.equal(task.kind,'plan');seen.push(task.planningSourceIds);
  if(seen.length===2&&fail){await store.put('tasks',key,{...task,status:'blocked',summary:'worker disconnected'});return;}
  const suite=batch(task.planningSourceIds);await store.put('suites',suite.id,suite);await store.put('tasks',key,{...task,status:'completed',suiteIds:[suite.id]});
 },async wait(){},cancel(){},async devices(){throw Error('Full design must not operate or require a device');}});
 const mission=await missions.start({projectId:'p',sourceId:'source',request:'all',fullSourcePlan:true,autoData:false,captureNetwork:false,allowAccountActions:false,maxCases:12});await missions.wait(mission.id);
 const interrupted=await store.get<any>('missions',mission.id);assert.equal(interrupted.status,'blocked');assert.equal(interrupted.planningSuiteIds.length,1);assert.equal(interrupted.planningProcessed,12);
 fail=false;await missions.resumePlanning(mission.id);await missions.wait(mission.id);const result=await store.get<any>('missions',mission.id);
 assert.equal(result.status,'planned');assert.equal(result.verdict,'inconclusive');assert.equal(result.planningProcessed,29);assert.deepEqual(seen.map(ids=>ids[0]),['r0','r12','r12','r24']);assert.equal((await store.get<any>('suites',result.suiteId)).cases.length,29);assert.deepEqual(result.runIds,[]);const review=await missionReview(store,mission.id);assert.equal(review.counts.not_run,29);assert.equal(review.counts.blocked,0);assert.equal(review.counts.passed,0);await missions.close();
});
test('public preparation cannot forge internal batch scope and stale planning tasks cannot save',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-plan-scope-')));await store.init();await store.put('sources','source',source);await store.put('projects','p',ProjectSchema.parse({id:'p',name:'fixture',appId:'app.test'}));const service=new Service(store);
 try{const task=await service.call('host.prepare',{projectId:'p',sourceId:'source',kind:'plan',planningSourceIds:['r0']});assert.equal(task.planningSourceIds,undefined);
 await store.put('tasks','stale',{id:'stale',status:'running',kind:'plan',missionId:'m',projectId:'p',sourceId:'source',planningSourceIds:['r0']});await store.put('missions','m',{id:'m',status:'running',activeTaskId:'current'});
 await assert.rejects(authorizeTask(store,'stale','suite.import',{sourceId:'source',suite:{projectId:'p'}}),/当前活动/);
 }finally{await service.close();}
});

test('service accepts only an owned current batch, including explicit metadata-only scope',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-plan-import-')));await store.init();await store.put('sources','source',source);await store.put('projects','p',ProjectSchema.parse({id:'p',name:'fixture',appId:'app.test'}));const service=new Service(store);
 const ids=planningGroups(source)[0]!,suite=batch(ids),task={id:'plan',kind:'plan',status:'running',missionId:'m',projectId:'p',sourceId:'source',planningSourceIds:ids,maxCases:24};
 await store.put('missions','m',{id:'m',projectId:'p',status:'running',activeTaskId:'plan'});await store.put('tasks','plan',task);
 try{
  await assert.rejects(service.call('suite.import',{_taskId:'plan',sourceId:'source',suite:{...suite,coverage:suite.coverage.slice(1)}}),/指定范围/);
  await service.call('suite.import',{_taskId:'plan',sourceId:'source',suite});
  await assert.rejects(service.call('host.complete',{_taskId:'plan',suiteIds:['unowned'],summary:'done'}));
  const result=await service.call('host.complete',{_taskId:'plan',suiteIds:[suite.id],summary:'one batch'});assert.equal(result.status,'completed');
  assert.equal((await service.state()).suites.length,0);
 }finally{await service.close();}
});

test('saved full design starts a new execution without replanning or mutating original requirements',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-plan-execute-')));await store.init();await store.put('sources','source',source);await store.put('projects','p',ProjectSchema.parse({id:'p',name:'fixture',appId:'app.test'}));await store.put('analyses','a',{id:'a',projectId:'p',questions:[]});
 const suite=combinePlanningBatches(source,'p',planningGroups(source).map(batch));await store.put('suites',suite.id,suite,true);
 const original={id:'original-plan',status:'planned',fullSourcePlan:true,projectId:'p',sourceId:'source',suiteId:suite.id,analysisId:'a',request:'preserve every requirement',runIds:[],scenarioIds:[],taskIds:[],gaps:[],timeline:[]};await store.put('missions',original.id,original);
 const device={id:'fixture',platform:'android' as const,name:'unit-test phone',kind:'physical' as const,status:'device'},phases:string[]=[];
 const missions=new Missions(store,{async prepare(input){phases.push(input.kind);const t={...input,id:id('task'),status:'pending'};await store.put('tasks',t.id,t);return t;},async start(key){const t=await store.get<any>('tasks',key);assert.equal(t.kind,'run');assert.equal(t.allowAccountActions,false);assert.equal(t.captureNetwork,false);const saved=await store.get<any>('suites',t.suiteId);assert.deepEqual(saved.cases,suite.cases);await store.put('tasks',key,{...t,status:'completed',verdict:'inconclusive',summary:'unit executor, no device evidence',ownedRunIds:[]});},async wait(){},cancel(){},async devices(){return[device];}});
 const options={captureNetwork:false,autoData:false,allowAccountActions:false};
 await assert.rejects(missions.executePlan(original.id,device,{...options,autoData:true}),/Mock/);
 const next=await missions.executePlan(original.id,device,options);await missions.wait(next.id);
 const result=await store.get<any>('missions',next.id);assert.equal(result.parentMissionId,original.id);assert.equal(result.parentRelation,'plan');assert.equal(result.fullSourcePlan,false);assert.deepEqual(phases,['run']);assert.equal(result.verdict,'inconclusive');assert.deepEqual(await store.get('missions',original.id),original);assert.deepEqual(await store.get('suites',suite.id),suite);
 await store.put('missions','incomplete',{...original,id:'incomplete',status:'blocked'});await assert.rejects(missions.executePlan('incomplete',device,options),/完成/);
 await missions.close();
});

test('full-material execution carries deferred coverage into the child result',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-plan-gaps-')));await store.init();await store.put('sources','source',source);await store.put('projects','p',ProjectSchema.parse({id:'p',name:'fixture',appId:'app.test'}));await store.put('analyses','a',{id:'a',projectId:'p',questions:[]});
 const suite=combinePlanningBatches(source,'p',planningGroups(source).map(batch));await store.put('suites',suite.id,suite,true);await store.put('missions','plan',{id:'plan',status:'planned',fullSourcePlan:true,projectId:'p',sourceId:'source',suiteId:suite.id,analysisId:'a',request:'all',gaps:['一项来源仍待确认'],runIds:[],scenarioIds:[],taskIds:[],timeline:[]});
 const device={id:'fixture',platform:'android' as const,name:'fixture',kind:'physical' as const,status:'device'};
 const missions=new Missions(store,{prepare:async input=>{const t={...input,id:id('task')};await store.put('tasks',t.id,t);return t},start:async key=>{const t=await store.get<any>('tasks',key);await store.put('tasks',key,{...t,status:'completed',verdict:'passed',ownedRunIds:[]})},wait:async()=>{},cancel:()=>{},devices:async()=>[device]});
 const child=await missions.executePlan('plan',device,{captureNetwork:false,autoData:false,allowAccountActions:false});await missions.wait(child.id);const saved=await store.get<any>('missions',child.id);assert.equal(saved.status,'partial');assert.equal(saved.verdict,'inconclusive');assert.ok(saved.gaps.includes('一项来源仍待确认'));await missions.close();
});
