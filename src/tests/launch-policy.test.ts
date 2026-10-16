import assert from 'node:assert/strict';
import test from 'node:test';
import {createServer} from 'node:http';
import {execFile as callback} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdtemp,rm,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {RunSpecSchema,ExplorationInputSchema} from '@vilox/wright';
import {RunInputSchema} from '../run-input.js';
import {runtimeIdentity} from '../runtime-identity.js';
import {Store} from '../store.js';

const exec=promisify(callback);

await test('run and exploration contracts require an explicit opt-in to App restart on all platforms',()=>{
 for(const platform of ['android','ios','harmony'] as const){
  const spec={id:'run',projectId:'project',planId:'plan',caseIds:['case'],deviceId:'device',appId:'dev.vilox.demo',platform,createdAt:new Date().toISOString()};
  const run={planId:'plan',deviceId:'device'},explore={projectId:'project',deviceId:'device',goal:'Inspect current App'};
  for(const [schema,input] of [[RunSpecSchema,spec],[RunInputSchema,run],[ExplorationInputSchema,explore]] as const){
   assert.equal(schema.parse(input).restartApp,false);
   assert.equal(schema.parse({...input,restartApp:true}).restartApp,true);
   assert.equal(schema.parse({...input,restartApp:false}).restartApp,false);
  }
 }
});

await test('real CLI complete-tree request remains complete after an acknowledged action and stops on unmet coverage',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-cli-complete-tree-')),store=new Store(root),calls:{method:string;input:any}[]=[],buildId=await runtimeIdentity();
 const observation={id:'current',appId:'dev.example',treeComplete:false,coverage:{satisfied:false}};
 const server=createServer(async(request,response)=>{
  const chunks:Buffer[]=[];for await(const chunk of request)chunks.push(Buffer.from(chunk));
  const call=JSON.parse(Buffer.concat(chunks).toString());response.setHeader('Content-Type','application/json');
  if(call.method==='service.info'){response.end(JSON.stringify({product:{apiVersion:1},buildId}));return;}
  calls.push(call);response.end(JSON.stringify(call.method==='debug.attach'?{sessionId:'attached-session',observation}:call.method==='debug.observe'?{sessionId:'attached-session',observation:{...observation,treeComplete:true,coverage:{satisfied:true}}}:call.method==='debug.act'?{sessionId:'attached-session',observation,requiresObservation:true,observationError:'requested native scope is not proven complete'}:{closed:true}));
 });
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();assert.ok(address&&typeof address!=='string');
 try{
  await store.init();await store.put('runtime','service',{url:`http://127.0.0.1:${address.port}`,token:'fixture-token-'.repeat(4)});
  const actions=path.join(root,'actions.json');await writeFile(actions,JSON.stringify([{type:'back'},{type:'back'}]));
  for(const treeOnly of [false,true]){
   const offset=calls.length;
   await assert.rejects(exec(process.execPath,[path.resolve('dist/cli.js'),'debug','run','--attach','--complete-tree',...(treeOnly?['--tree-only']:[]),'--home',root,'--device','device','--app-id','dev.example','--file',actions],{timeout:30000}),(error:any)=>{
    assert.equal(error.code,2);const receipt=JSON.parse(error.stdout);assert.equal(receipt.requiresObservation,true);assert.equal(receipt.receipts.length,1);assert.equal(receipt.receipts[0].action.type,'back');assert.match(receipt.observationError,/not proven complete/);return true;
   });
   const actual=calls.slice(offset);assert.deepEqual(actual.map(call=>call.method),['debug.attach','debug.observe','debug.act','debug.close']);
   assert.equal(actual[1]!.input.completeTree,true);assert.equal(actual[1]!.input.screenshot,!treeOnly);
   assert.deepEqual(actual[2]!.input.request,{tree:{scope:'app',completeness:'complete'},image:treeOnly?'none':'aligned'});
   assert.deepEqual(actual[2]!.input.action,{type:'back',observationId:'current'});
  }
 }finally{store.close();await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));await rm(root,{recursive:true,force:true});}
});

await test('real CLI and MCP clients distinguish warm launch, restart and current-window attachment at the shared service boundary',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-launch-policy-')),store=new Store(root),calls:{method:string;input:any}[]=[],buildId=await runtimeIdentity();
 const server=createServer(async(request,response)=>{
  const chunks:Buffer[]=[];for await(const chunk of request)chunks.push(Buffer.from(chunk));
  const call=JSON.parse(Buffer.concat(chunks).toString());response.setHeader('Content-Type','application/json');
  if(call.method==='service.info'){response.end(JSON.stringify({product:{apiVersion:1},buildId}));return;}
  calls.push(call);response.end(JSON.stringify(call.method==='debug.attach'?{sessionId:'attached-session',observation:{id:'current',appId:'com.vivo.frameworkui'}}:call.method==='debug.act'?{observation:{id:'current',appId:'com.vivo.frameworkui'},requiresObservation:true,observationError:'Foreground App is dev.example'}:{verdict:'passed'}));
 });
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();assert.ok(address&&typeof address!=='string');
 const cli=path.resolve('dist/cli.js'),client=new Client({name:'launch-policy-test',version:'1.0.1'});let connected=false;
 try{
  await store.init();await store.put('runtime','service',{url:`http://127.0.0.1:${address.port}`,token:'fixture-token-'.repeat(4)});
  for(const args of [['run'],['run','--restart'],['regress','--baseline','report']])await exec(process.execPath,[cli,...args,'--home',root,'--plan','plan','--device','device'],{timeout:30000});
  assert.deepEqual(calls.map(call=>call.input.restartApp),[false,true,false]);
  await client.connect(new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',root],stderr:'pipe'}));connected=true;
  const tools=(await client.listTools()).tools,run=tools.find(tool=>tool.name==='vilox_run')!;
  assert.equal((run.inputSchema as any).properties.restartApp.default,false);
  for(const args of [{planId:'plan',deviceId:'device'},{planId:'plan',deviceId:'device',restartApp:true}]){
   const result=await client.callTool({name:'vilox_run',arguments:args});assert.notEqual(result.isError,true);
  }
  assert.deepEqual(calls.map(call=>call.input.restartApp),[false,true,false,false,true]);
  const offset=calls.length;
  await exec(process.execPath,[cli,'debug','observe','--attach','--home',root,'--device','device','--app-id','com.vivo.frameworkui'],{timeout:30000});
  assert.deepEqual(calls.slice(offset),[{method:'debug.attach',input:{deviceId:'device',appId:'com.vivo.frameworkui',screenshot:true}},{method:'debug.close',input:{sessionId:'attached-session'}}]);
  const count=calls.length;
  await assert.rejects(exec(process.execPath,[cli,'debug','observe','--attach','--restart','--home',root,'--device','device','--app-id','com.vivo.frameworkui'],{timeout:30000}),/cannot be combined/);assert.equal(calls.length,count);
  const debug=tools.find(tool=>tool.name==='vilox_debug')!;assert.ok((debug.inputSchema as any).properties.operation.enum.includes('attach'));
  const attached=await client.callTool({name:'vilox_debug',arguments:{operation:'attach',deviceId:'device',appId:'com.vivo.frameworkui',screenshot:false}});assert.notEqual(attached.isError,true);
  assert.deepEqual(calls.at(-1),{method:'debug.attach',input:{deviceId:'device',appId:'com.vivo.frameworkui',screenshot:false}});
  const afterAttach=calls.length;const rejected=await client.callTool({name:'vilox_debug',arguments:{operation:'attach',deviceId:'device',appId:'com.vivo.frameworkui',restartApp:true}});assert.equal(rejected.isError,true);assert.equal(calls.length,afterAttach);
  const commands=path.join(root,'dialog-actions.json');await writeFile(commands,JSON.stringify([{type:'tap',elementId:'cancel'},{type:'tap',elementId:'old-control'}]));
  await assert.rejects(exec(process.execPath,[cli,'debug','run','--attach','--home',root,'--device','device','--app-id','com.vivo.frameworkui','--file',commands],{timeout:30000}),(error:any)=>{
   assert.equal(error.code,2);const receipt=JSON.parse(error.stdout);assert.equal(receipt.requiresObservation,true);assert.equal(receipt.receipts.length,1);assert.equal(receipt.receipts[0].action.elementId,'cancel');assert.match(receipt.observationError,/dev.example/);return true;
  });
  assert.deepEqual(calls.slice(afterAttach).map(call=>call.method),['debug.attach','debug.act','debug.close']);
  assert.deepEqual(calls[afterAttach+1]!.input.action,{type:'tap',elementId:'cancel',observationId:'current'});
 }finally{
  if(connected)await client.close();store.close();await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));await rm(root,{recursive:true,force:true});
 }
});
