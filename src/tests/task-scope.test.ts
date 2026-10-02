import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {Store} from '../store.js';import {authorizeTask} from '../task-scope.js';
import {Service} from '../service.js';
import {ProjectSchema} from '../contracts.js';

test('task scope rejects foreign devices, runs and unapproved proxy changes',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-scope-')));await store.init();
 await store.put('projects','p',ProjectSchema.parse({id:'p',name:'Synthetic task owner',appId:'app.fixture'}));
 const device={id:'phone-a',platform:'android'};
 await store.put('tasks','task',{id:'task',status:'running',kind:'run',projectId:'p',suiteId:'suite',device,captureNetwork:false,configureDeviceProxy:false,coldStart:false,ownedRunIds:['own']});
 await store.put('runs','foreign',{id:'foreign',projectId:'p'});
 await assert.rejects(authorizeTask(store,'task','session.case',{suiteId:'suite',device:{id:'phone-b'}}),/设备/);
 await assert.rejects(authorizeTask(store,'task','session.act',{runId:'foreign'}),/运行/);
 await assert.rejects(authorizeTask(store,'task','host.complete',{runIds:['foreign']}),/运行/);
 await assert.rejects(authorizeTask(store,'task','network.certificate',{}),/授权范围/);
 const input:any={suiteId:'suite',device,captureNetwork:true,configureDeviceProxy:true,coldStart:true};
 await authorizeTask(store,'task','session.case',input);assert.equal(input.captureNetwork,false);assert.equal(input.configureDeviceProxy,false);assert.equal(input.coldStart,false);
 await store.put('tasks','task',{id:'task',status:'completed'});
 await assert.rejects(authorizeTask(store,'task','state',{}),/结束/);
});

test('scoped state hides unrelated projects, tasks and run evidence',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-state-scope-')));await store.init();
 const service=new Service(store);
 await service.call('project.save',{id:'p',name:'own',appId:'app.own'});
 await service.call('project.save',{id:'other',name:'other',appId:'app.other'});
 await store.put('tasks','task',{id:'task',status:'running',kind:'run',projectId:'p',suiteId:'suite',ownedRunIds:['own'],scenarioIds:['scene']});
 await store.put('tasks','other',{id:'other',status:'running',projectId:'other'});
 await store.put('suites','suite',{id:'suite',projectId:'p',cases:[{id:'case'}]});
 await store.put('scenarios','scene',{id:'scene',projectId:'p',name:'assigned',hash:'hash',caseIds:['case'],rules:[{id:'rule',body:{payload:'x'.repeat(20000)}}]});
 await store.put('runs','own',{id:'own',startedAt:'2026-09-23'});
 await store.put('runs','foreign',{id:'foreign',startedAt:'2026-09-23'});
 const result=await service.call('state',{_taskId:'task'});
 assert.deepEqual(result.projects.map((p:any)=>p.id),['p']);
 assert.deepEqual(result.runs.map((r:any)=>r.id),['own']);
 assert.deepEqual(result.tasks.map((t:any)=>t.id),['task']);
 assert.deepEqual(result.scenarios[0].caseIds,['case']);
 assert.equal(result.scenarios[0].ruleCount,1);
 assert.equal(JSON.stringify(result).includes('x'.repeat(20000)),false);
 assert.deepEqual(result.suites[0].cases.map((c:any)=>c.id),['case']);
 assert.equal(result.network,null);
});

test('suite-driven variants cannot bind missing or unrelated cases',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-variant-scope-')));await store.init();
 await store.put('tasks','task',{id:'task',status:'running',kind:'variants',projectId:'p',suiteId:'s',rules:[{id:'baseline'}]});
 await store.put('suites','s',{id:'s',cases:[{id:'c'}]});
 await assert.rejects(authorizeTask(store,'task','scenario.create',{projectId:'p',caseIds:[]}),/绑定/);
 await assert.rejects(authorizeTask(store,'task','scenario.create',{projectId:'p',caseIds:['other']}),/绑定/);
 const input:any={projectId:'p',caseIds:['c'],rules:[{id:'changed'}]};await authorizeTask(store,'task','scenario.create',input);assert.deepEqual(input.rules,[{id:'baseline'}]);
 await authorizeTask(store,'task','research.snapshot',{});
 await assert.rejects(authorizeTask(store,'task','context.route',{operation:'route',query:'框下'}),/授权范围/);
 await assert.rejects(authorizeTask(store,'task','research.save',{analysis:{}}),/授权范围/);
 await assert.rejects(authorizeTask(store,'task','session.act',{runId:'foreign'}),/授权范围/);
});

test('queue mutation requires the current attempt, workflow and active task',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-queue-scope-')));await store.init();
 await store.put('projects','p',ProjectSchema.parse({id:'p',name:'Synthetic queue owner',appId:'app.fixture'}));
 const device={id:'phone-a',platform:'android'},startedAt='2026-09-26T10:00:00.000Z';
 const task={id:'task',status:'running',kind:'run',projectId:'p',suiteId:'suite',device,queueJobId:'job',ownedRunIds:[]};
 const job={id:'job',status:'running',device,attemptIds:['attempt'],workflowId:'workflow'};
 const workflow={id:'workflow',status:'running',queueJobId:'job',activeTaskId:'task',taskIds:['task'],device,projectId:'p',createdAt:startedAt};
 await store.put('tasks','task',task);await store.put('queue-jobs','job',job);
 await store.put('queue-attempts','attempt',{id:'attempt',jobId:'job',status:'running',number:1,deviceId:device.id,startedAt,workflowId:'workflow'});
 await store.put('workflows','workflow',workflow);
 const invoke=()=>authorizeTask(store,'task','session.case',{suiteId:'suite',device});
 await invoke();
 for(const status of ['needs_review','cancelled','queued']){
  await store.put('queue-jobs','job',{...job,status});await assert.rejects(invoke(),/活动尝试/);
 }
 await store.put('queue-jobs','job',job);
 await store.put('workflows','workflow',{...workflow,activeTaskId:'new-task'});await assert.rejects(invoke(),/活动任务/);
 await store.put('workflows','workflow',workflow);
 await store.put('queue-attempts','new-attempt',{id:'new-attempt',jobId:'job',status:'running',number:2,deviceId:device.id,startedAt:'2026-09-26T11:00:00.000Z'});
 await store.put('queue-jobs','job',{...job,workflowId:undefined,attemptIds:['attempt','new-attempt']});await assert.rejects(invoke(),/活动任务/);
});
