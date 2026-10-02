import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,rm,writeFile} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {promisify} from 'node:util';import {execFile} from 'node:child_process';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {Store,digest} from '../store.js';
import {ProjectSchema,SuiteSchema,DeviceSchema} from '../contracts.js';
import {freezeExecution} from '../execution-package.js';
import {VersionRuns} from '../version-runs.js';
import {CodexVisualReviewer} from '../visual-review.js';
import {recordReplay,runReplay} from '../verified-replay.js';
import {startServer} from '../server.js';
import {seedVersionWork} from './support/selected-build-fixtures.js';

async function reference(){
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-stage2-regression-')),store=new Store(root);await store.init();
 const project=ProjectSchema.parse({id:'p',name:'Fixture',appId:'tv.danmaku.bili'}),device=DeviceSchema.parse({id:'fixture',platform:'android',kind:'simulator',name:'Fixture',status:'device'});
 const suite=SuiteSchema.parse({id:'suite',title:'Visual',projectId:'p',sourceHash:'source-hash',sourceName:'Fixture',createdAt:'now',cases:[{id:'case',title:'Visual',goal:'No clipping',steps:['Observe'],sourceIds:['request'],checks:[{id:'visual',kind:'visual',description:'No clipping',expected:'No clipping',sourceIds:['request']}]}],coverage:[{sourceId:'request',disposition:'covered',reason:'Explicit request',caseIds:['case']}]});
 await store.put('projects','p',project);await store.put('sources','source',{name:'Fixture',hash:'source-hash',topics:[{id:'request',text:'No clipping',path:[]}],images:{}});await store.put('suites',suite.id,suite);
 const pkg=await freezeExecution(store,project,'source',suite,[],false,false);
 const contract={project,case:suite.cases[0],checks:suite.cases[0]!.checks,appIdentity:{versionCode:'1'},runtimeContext:{os:'Fixture',display:'100x100',locale:'fixture'}};
 const putRun=async(id:string,image:string)=>{await store.put('runs/'+id,'contract',contract);await store.blob(id,'frame.png',image);await store.event(id,'observation',{id:'obs-'+id,screenshot:'runs/'+id+'/frame.png',width:100,height:100,appId:project.appId});const run={id,projectId:project.id,suiteId:suite.id,caseId:'case',device,startedAt:new Date().toISOString(),status:'completed',verdict:'passed',cleanup:{status:'complete'},contractHash:digest(contract),results:[{caseId:'case',scenarioId:null,status:'completed',verdict:'passed',checks:[{checkId:'visual',verdict:'passed',description:'No clipping',reason:'Synthetic comparison fixture',evidenceIds:['obs-'+id]}]}]};await store.put('runs',id,run);return run;};
 const original=await putRun('original','old fixture bytes'),mission={id:'reference',executionMode:'external',projectId:'p',sourceId:'source',executionSuiteId:suite.id,suiteId:suite.id,executionPackageId:pkg.id,device,status:'completed',request:'No clipping',gaps:[],runIds:['original'],taskIds:['task'],timeline:[]};await store.put('missions',mission.id,mission);await store.put('tasks','task',{id:'task',projectId:project.id,executionMode:'external',kind:'run',executionPackageId:pkg.id,ownedRunIds:['original']});await seedVersionWork(store,'work',project.id);
 return{root,store,project,device,original,mission,putRun,async close(){await rm(root,{recursive:true,force:true});}};
}

test('external candidate regression inherits mode and retains changed-frame review_required without a reviewer',async()=>{
 const f=await reference(),judge=CodexVisualReviewer.prototype.judge;let reviewed=0,replayed=0;CodexVisualReviewer.prototype.judge=async()=>{reviewed++;throw Error('Hidden reviewer forbidden');};
 const missions={replay:async(_id:string,_device:any,options:any)=>{replayed++;assert.equal(options.executionMode,'external');await f.putRun('candidate','changed fixture bytes');const mission={...f.mission,id:'candidate-mission',executionMode:options.executionMode,runIds:['candidate']};await f.store.put('missions',mission.id,mission);return mission;},wait:async()=>{},cancel:async()=>{}};
 const versions=new VersionRuns(f.store,missions as any);
 try{const started=await versions.start({workId:'work',referenceMissionId:f.mission.id,devices:[f.device]});await versions.wait(started.id);const saved=await f.store.get<any>('version-runs',started.id);assert.equal(saved.executionMode,'external');assert.equal(replayed,1);assert.equal(reviewed,0);assert.equal(saved.status,'completed');assert.equal(saved.verdict,'inconclusive');assert.equal(saved.rows[0].status,'review_required');assert.match(saved.rows[0].reasons.join(' '),/no managed reviewer/);}
 finally{await versions.close();CodexVisualReviewer.prototype.judge=judge;await f.close();}
});

test('verified replay and fast candidate replay pass inherited external mode to session creation',async()=>{
 const f=await reference();let creates=0;const sessions={create:async(...args:any[])=>{creates++;assert.deepEqual(args[7],{executionMode:'external'});const run=await f.putRun('fast-'+creates,'changed fixture '+creates);return{run};},batch:async()=>({status:'completed',completedSteps:1}),finish:async(id:string)=>f.store.get('runs',id),cancel:async()=>{}};
 const versions=new VersionRuns(f.store,{replay:async()=>{throw Error('Unexpected planner handoff')},cancel:async()=>{},wait:async()=>{}} as any,sessions as any);
 try{
  await f.store.event('original','batch_started',{steps:[{type:'observe',screenshot:false}]});await f.store.event('original','batch_completed',{completedSteps:1});
  const replay=await recordReplay(f.store,'original');assert.equal(replay.executionMode,'external');await runReplay(f.store,sessions as any,replay.id,f.device);
  const started=await versions.start({workId:'work',referenceMissionId:f.mission.id,devices:[f.device]});await versions.wait(started.id);const saved=await f.store.get<any>('version-runs',started.id);assert.equal(creates,2);assert.equal(saved.executionMode,'external');assert.equal((await f.store.get<any>('missions',saved.missionIds[0])).executionMode,'external');assert.equal(saved.rows[0].status,'review_required');
 }finally{await versions.close();await f.close();}
});

test('public MCP and CLI accept claims and scoped credentials against the same owned backend',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-stage2-public-')),app=await startServer(root),clients:Client[]=[];
 let workers=0;(app.service.host as any).options.spawn=()=>{workers++;throw Error('Managed worker forbidden by exact-launcher fixture');};
 const env=Object.fromEntries(Object.entries(process.env).filter((entry):entry is [string,string]=>entry[1]!==undefined&&!['MTEST_TASK_ID','MTEST_TASK_CLAIM_TOKEN'].includes(entry[0])));
 const connect=async(taskId?:string,token?:string)=>{const client=new Client({name:'stage2-fixture',version:'1'});clients.push(client);await client.connect(new StdioClientTransport({command:process.env.MTEST_LIFECYCLE_LAUNCHER??process.execPath,args:[...(process.env.MTEST_LIFECYCLE_LAUNCHER?[]:[path.resolve(import.meta.dirname,'../cli.js')]),'--home',root,'mcp'],env:{...env,...(taskId?{MTEST_TASK_ID:taskId,MTEST_TASK_CLAIM_TOKEN:token!}:{})},stderr:'pipe'}));return client;};
 try{
  const project=await app.service.call('project.save',{name:'Fixture',platform:'android',appId:'tv.danmaku.bili'});await app.service.store.put('sources','source',{name:'Fixture',hash:'hash',topics:[{id:'request',text:'Fixture',path:[]}],images:{image:'aGVsbG8='}});
  const task=await app.service.call('host.prepare',{executionMode:'external',kind:'analyze',projectId:project.id,sourceId:'source'});await app.service.call('host.start',{taskId:task.id,authorizeTaskTools:true});
  const workspace=await connect(),tools=(await workspace.listTools()).tools;assert.ok(tools.some(t=>t.name==='vela_claim_task'));assert.ok((tools.find(t=>t.name==='vela_task')!.inputSchema.properties as any)._taskClaimToken);
  assert.ok((tools.find(t=>t.name==='vela_start_work')!.inputSchema.properties as any).executionMode);
  const planned=await workspace.callTool({name:'vela_start_work',arguments:{projectId:project.id,goal:'Synthetic exact-launcher plan',executionMode:'external',planOnly:true,captureNetwork:false,authorizeTaskTools:true}});assert.notEqual(planned.isError,true);
  const work=JSON.parse((planned.content as any[])[0].text);let pending:any;
  for(let i=0;i<100&&!pending;i++){pending=(await app.service.store.list<any>('tasks')).find(t=>t.workId===work.id&&t.toolsAuthorizedAt);if(!pending)await new Promise(resolve=>setTimeout(resolve,5));}
  assert.ok(pending,'external plan-only stage must reach authorized pending');assert.equal(pending.status,'pending');assert.equal(pending.executionMode,'external');assert.equal(workers,0);
  const claimed=await workspace.callTool({name:'vela_claim_task',arguments:{taskId:task.id,executor:'Existing current session'}});assert.notEqual(claimed.isError,true);const claim=JSON.parse((claimed.content as any[])[0].text);
  assert.equal((await workspace.callTool({name:'vela_claim_task',arguments:{taskId:task.id,executor:'Second current session'}})).isError,true);
  assert.equal((await workspace.callTool({name:'vela_task',arguments:{taskId:task.id,_taskId:task.id,_taskClaimToken:'wrong'}})).isError,true);
  const missing=await workspace.callTool({name:'vela_task',arguments:{taskId:task.id,_taskId:task.id}});assert.equal(missing.isError,true);
  const scope={_taskId:task.id,_taskClaimToken:claim.taskClaimToken};const read=await workspace.callTool({name:'vela_read_source',arguments:{...scope,sourceId:'source'}});assert.notEqual(read.isError,true);
  const bound=await connect(task.id,claim.taskClaimToken);assert.notEqual((await bound.callTool({name:'vela_source_image',arguments:{sourceId:'source',image:'image'}})).isError,true);assert.equal((await bound.callTool({name:'vela_source_image',arguments:{sourceId:'foreign',image:'image'}})).isError,true);
  const file=path.join(root,'fixture-input.json');await writeFile(file,JSON.stringify({...scope,sourceId:'source'}),{mode:0o600});const output=await promisify(execFile)(process.env.MTEST_LIFECYCLE_LAUNCHER??process.execPath,[...(process.env.MTEST_LIFECYCLE_LAUNCHER?[]:[path.resolve(import.meta.dirname,'../cli.js')]),'--home',root,'call','source.read','--file',file],{env});assert.equal(JSON.parse(output.stdout).name,'Fixture');
  await app.service.call('host.cancel',{taskId:task.id});assert.equal((await bound.callTool({name:'vela_read_source',arguments:{sourceId:'source'}})).isError,true);
 }finally{for(const client of clients)await client.close();await app.close();assert.equal(workers,0);await rm(root,{recursive:true,force:true});}
});
