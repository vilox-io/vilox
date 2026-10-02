import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,readFile} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {startServer} from '../server.js';
import {taskMethods} from '../task-methods.js';

async function connect(root:string,taskId?:string,profile='generic'){
 const env=Object.fromEntries(Object.entries(process.env).filter((entry):entry is [string,string]=>entry[1]!==undefined&&entry[0]!=='MTEST_TASK_ID'));
 if(taskId)env.MTEST_TASK_ID=taskId;
 const client=new Client({name:'vela-task-catalog-test',version:'1'});
 try{await client.connect(new StdioClientTransport({command:process.execPath,args:[path.resolve(import.meta.dirname,'../cli.js'),'--home',root,'mcp','--profile',profile],env,stderr:'pipe'}));return client;}
 catch(error){await client.close();throw error;}
}
test('MCP advertises phase tools while backend authorization still checks every request',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-task-mcp-')),app=await startServer(root),store=app.service.store;
 const clients:Client[]=[];
 try{
  const full=await connect(root);clients.push(full);const all=(await full.listTools()).tools;
  const domain=await connect(root,undefined,'bilibili');
  try{const expanded=(await domain.listTools()).tools;assert.equal(expanded.length,65);assert.ok(expanded.some(t=>t.name==='vela_placement_fixture'));}finally{await domain.close();}
  assert.ok(!all.some(t=>t.name.includes('_ad_')||t.name.endsWith('_fixture')));
  assert.equal(all.length,56,'generic catalog: context proxies removed, files consolidated, business adapter opt-in');
  assert.ok(!all.some(t=>t.name.startsWith('vela_context_')||t.name.startsWith('vela_files_')));
  assert.equal(all.find(t=>t.name==='vela_files')?.annotations?.readOnlyHint,true);for(const name of ['vela_file_control','vela_file_source','vela_file_upload','vela_file_download'])assert.equal(all.find(t=>t.name===name)?.annotations?.readOnlyHint,false);
  assert.equal(all.find(t=>t.name==='vela_import_app_build')?.annotations?.readOnlyHint,false);
  const stats:{kind:string;count:number;bytes:number}[]=[{kind:'unscoped',count:all.length,bytes:Buffer.byteLength(JSON.stringify(all))}];
  const expected={
   analyze:{yes:['vela_save_analysis','vela_read_source','vela_source_image'],no:['vela_save_suite','vela_start_case','vela_batch','vela_image','vela_file_control','vela_file_source','vela_file_upload','vela_file_download']},
   plan:{yes:['vela_save_suite','vela_read_source','vela_source_image'],no:['vela_save_analysis','vela_start_case','vela_batch','vela_image','vela_file_control','vela_file_source','vela_file_upload','vela_file_download']},
   variants:{yes:['vela_create_scenario','vela_read_source'],no:['vela_save_analysis','vela_save_suite','vela_start_case','vela_batch','vela_file_control','vela_file_source','vela_file_upload','vela_file_download']},
   discover:{yes:['vela_observe','vela_batch','vela_image','vela_file_control','vela_file_source','vela_file_upload','vela_file_download'],no:['vela_save_analysis','vela_save_suite','vela_start_case']},
   run:{yes:['vela_start_case','vela_check','vela_batch','vela_image','vela_file_control','vela_file_source','vela_file_upload','vela_file_download'],no:['vela_save_analysis','vela_save_suite','vela_create_scenario']},
  };
  for(const [kind,{yes,no}] of Object.entries(expected)){
   await store.put('tasks',kind,{id:kind,ownerPid:process.pid,status:'running',kind,sourceId:'source',projectId:'project',ownedRunIds:['own']});
   const client=await connect(root,kind);clients.push(client);const catalog=(await client.listTools()).tools,names=new Set(catalog.map(t=>t.name));
   for(const name of yes)assert.ok(names.has(name),kind+' requires '+name);
   for(const name of [...no,'vela_start_work','vela_tasks','vela_import_app_build'])assert.ok(!names.has(name),kind+' must not advertise '+name);
   const result=await client.callTool({name:'vela_task',arguments:{taskId:'foreign'}});
   assert.equal(JSON.parse((result.content as any[])[0].text).id,kind,'server binds the call to the active task');
   stats.push({kind,count:catalog.length,bytes:Buffer.byteLength(JSON.stringify(catalog))});
   assert.ok(catalog.length<all.length);
  }
  await assert.rejects(app.service.call('session.act',{_taskId:'plan',runId:'own'}),/授权范围/,'hiding a tool is not the authorization guard');
  await assert.rejects(app.service.call('app.build.import',{_taskId:'plan',projectId:'project',path:'/must-not-read.app'}),/授权范围/,'analysis/planning cannot import packages through a hidden method');
  const run=clients[5]!,calls:string[]=[];
  await store.put('runs','own',{id:'own',projectId:'project'});
  await store.put('runs','foreign',{id:'foreign',projectId:'project'});
  app.service.sessions.pendingFileMutations=async runId=>{calls.push(runId);return [] as any;};
  const pending={operation:'session.files.pending',runId:'own'};
  const inspected=await run.callTool({name:'vela_file_control',arguments:{request:pending}});
  assert.equal(inspected.isError,undefined,JSON.stringify(inspected));
  assert.deepEqual(calls,['own']);
  for(const request of [
    {...pending,runId:'foreign'},
    {...pending,operation:'session.files.push.pending'},
    {...pending,_taskId:'another'},
    {...pending,unexpected:'must-not-strip'},
    {operation:'session.files.ack',runId:'own',mutationId:'mutation_'+'a'.repeat(32),acceptUnknown:false},
  ])assert.equal((await run.callTool({name:'vela_file_control',arguments:{request}})).isError,true);
  assert.deepEqual(calls,['own'],'invalid and cross-run operations must not reach the original backend');
  await store.put('tasks','run',{...(await store.get<any>('tasks','run')),status:'completed'});
  assert.equal((await run.callTool({name:'vela_file_control',arguments:{request:pending}})).isError,true);
  assert.deepEqual(calls,['own'],'closed tasks cannot use the merged entry');
  await store.put('sources','source',{images:{'fixture.png':Buffer.from('owned source image').toString('base64')}});
  const plan=clients[2]!;
  assert.equal((await plan.callTool({name:'vela_source_image',arguments:{sourceId:'source',image:'fixture.png'}})).isError,undefined);
  const task=await store.get<any>('tasks','plan');await store.put('tasks','plan',{...task,status:'completed'});
  const stopped=await plan.callTool({name:'vela_source_image',arguments:{sourceId:'source',image:'fixture.png'}});
  assert.equal(stopped.isError,true,'artifact reads cannot bypass task closure');
  assert.match(JSON.stringify(stopped),/结束/);
  console.log('Task catalog sizes '+JSON.stringify(stats));
 }finally{for(const client of clients)await client.close();await app.close();}
});

test('unknown or closed tasks never receive a run catalog or a replacement backend',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-task-mcp-invalid-')),app=await startServer(root),store=app.service.store;
 try{
  assert.throws(()=>taskMethods('typo'),/Unknown task kind/);
  assert.throws(()=>taskMethods('toString'),/Unknown task kind/);
  await store.put('tasks','invalid',{id:'invalid',status:'running',kind:'typo'});
  await assert.rejects(connect(root,'invalid'));
  await store.put('tasks','closed',{id:'closed',status:'completed',kind:'run'});
  await assert.rejects(connect(root,'closed'));
  const before=await readFile(store.file('runtime','service.json'),'utf8');
  await app.close();
  await assert.rejects(connect(root,'invalid'));
  assert.equal(await readFile(store.file('runtime','service.json'),'utf8'),before,'task MCP must never replace the owning service');
 }finally{await app.close();}
});
