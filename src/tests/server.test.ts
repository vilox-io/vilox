import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {Store} from '../store.js';
import { startServer } from '../server.js';

test('local service requires token, rejects foreign origins and preserves source coverage',async()=>{
 const app=await startServer(await mkdtemp(path.join(os.tmpdir(),'mtest-api-')));
 try{
  const raw=(body:unknown,headers:Record<string,string>={})=>fetch(app.url+'/api/call',{method:'POST',headers:{'Content-Type':'application/json',...headers},body:JSON.stringify(body)});
  assert.equal((await raw({method:'state'})).status,401);
  assert.equal((await raw({method:'state'},{Authorization:'Bearer '+app.token,Origin:'https://unrelated.example'})).status,403);
  const call=async(method:string,input:unknown={})=>{const r=await raw({method,input},{Authorization:'Bearer '+app.token});return{status:r.status,data:await r.json() as any};};
  assert.equal((await call('project.save',{id:'p',name:'test',appId:'app.test'})).status,200);
  const source=(await call('source.import',{name:'case.txt',base64:Buffer.from('打开页面，显示标题').toString('base64')})).data;
  const catalog=(await call('campaign.sources')).data;
  assert.deepEqual(catalog.find((entry:any)=>entry.sourceId===source.sourceId).topicIds,source.topics.map((topic:any)=>topic.id));
  const suite={id:'s',title:'s',projectId:'p',sourceHash:source.hash,sourceName:source.name,createdAt:new Date().toISOString(),cases:[{id:'c',title:'c',goal:'open',steps:['open'],sourceIds:['text'],checks:[{id:'check',kind:'ui_text',description:'show title'}]}],coverage:[]};
  assert.equal((await call('suite.import',{sourceId:source.sourceId,suite})).status,400);
  suite.coverage=[{sourceId:'text',caseIds:['c'],reason:'mapped'}] as any;
  assert.equal((await call('suite.import',{sourceId:source.sourceId,suite})).status,200);
  assert.equal((await call('suite.import',{sourceId:source.sourceId,suite})).status,400);
 }finally{await app.close();}
});

test('task completion requires every selected mock and case pair',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'mtest-matrix-'));const app=await startServer(root),store=new Store(root);
 try{
  const api=app.service;await api.call('project.save',{id:'p',name:'p',appId:'app.test'});
  const source=await api.call('source.import',{name:'case.txt',base64:Buffer.from('show').toString('base64')});
  await api.call('suite.import',{sourceId:source.sourceId,suite:{id:'s',title:'s',projectId:'p',sourceHash:source.hash,sourceName:source.name,createdAt:new Date().toISOString(),cases:[{id:'c',title:'c',goal:'show',steps:['show'],sourceIds:['text'],checks:[{id:'v',kind:'ui_text',description:'show'}]}],coverage:[{sourceId:'text',caseIds:['c'],reason:'mapped'}]}});
  const a=await api.call('scenario.create',{projectId:'p',name:'a',rules:[],caseIds:['c']});
  const b=await api.call('scenario.create',{projectId:'p',name:'b',rules:[],caseIds:['c']});
  const device={id:'fake',platform:'android',kind:'simulator',name:'fake',status:'device'};
  await assert.rejects(api.call('host.prepare',{projectId:'p',kind:'run',suiteId:'s',device,scenarioIds:[a.id]}),/代理/);
  const task=await api.call('host.prepare',{projectId:'p',kind:'run',suiteId:'s',device,scenarioIds:[a.id,b.id],captureNetwork:true,configureDeviceProxy:true});
  await store.put('runs','a',{id:'a',projectId:'p',suiteId:'s',device,status:'completed',verdict:'passed',results:[{caseId:'c',scenarioId:a.id,checks:[],verdict:'passed'}]});
  await assert.rejects(api.call('host.complete',{taskId:task.id,runIds:['a'],summary:'done'}),/仍有 Mock/);
  await store.put('tasks',task.id,{...task,ownedRunIds:['a','previous-failure']});
  await assert.rejects(api.call('host.complete',{taskId:task.id,runIds:['a'],summary:'done'}),/不得遗漏/);
 }finally{await app.close();}
});
