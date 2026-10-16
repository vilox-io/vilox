import assert from 'node:assert/strict';
import test from 'node:test';
import {createServer} from 'node:http';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdtemp,rm,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {runtimeIdentity} from '../runtime-identity.js';
import {Store} from '../store.js';

test('real CLI and plugin MCP expose batch preparation, bounded execution and compact progress through the shared Service',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-batch-clients-')),store=new Store(root),buildId=await runtimeIdentity(),calls:{method:string;input:any}[]=[],exec=promisify(execFile);
 const server=createServer(async(req,res)=>{
  const chunks:Buffer[]=[];for await(const chunk of req)chunks.push(Buffer.from(chunk));const call=JSON.parse(Buffer.concat(chunks).toString());res.setHeader('Content-Type','application/json');
  if(call.method==='service.info'){res.end(JSON.stringify({product:{apiVersion:1},buildId}));return;}
  calls.push(call);res.end(JSON.stringify({id:'batch-fixture',verdict:'passed',reports:[]}));
 });
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const port=(server.address() as {port:number}).port;
 const cli=path.resolve('dist/cli.js'),client=new Client({name:'batch-clients',version:'1.0.1'});let connected=false;
 try{
  await store.init();await store.put('runtime','service',{url:'http://127.0.0.1:'+port,token:'isolated-fixture-'.repeat(4)});
  const run={runs:[{planId:'prepared-plan',deviceId:'a',scenarioId:'preset-1'},{planId:'prepared-plan',deviceId:'b',scenarioId:'preset-2'}],timeoutMs:10000},request={projectId:'fixture',title:'Prepared',goal:'Inspect',cases:[{id:'case',title:'Case',goal:'Inspect',steps:[{id:'observe',title:'Observe',action:{type:'observe',screenshot:false,tree:true}}],checks:[{id:'app',kind:'foreground',description:'Foreground',expected:'fixture.app'}]}]},prepare={requests:[request]};
  for(const [command,input] of [['prepare-batch',prepare],['run-batch',run]] as const){const file=path.join(root,command+'.json');await writeFile(file,JSON.stringify(input));await exec(process.execPath,[cli,command,'--home',root,'--file',file],{timeout:30000});}
  await exec(process.execPath,[cli,'batches','batch-fixture','--home',root],{timeout:30000});assert.deepEqual(calls.map(c=>c.method),['plan.batch','run.batch','batch.get']);assert.deepEqual(calls[1]!.input,run);
  await client.connect(new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',root],stderr:'pipe'}));connected=true;
  const tools=(await client.listTools()).tools;for(const name of ['vilox_prepare_batch','vilox_run_batch','vilox_batches'])assert.ok(tools.some(t=>t.name===name));
  for(const [name,args] of [['vilox_prepare_batch',prepare],['vilox_run_batch',run],['vilox_batches',{id:'batch-fixture'}]] as const){const receipt=await client.callTool({name,arguments:args});assert.notEqual(receipt.isError,true);}
  assert.deepEqual(calls.slice(3).map(c=>c.method),['plan.batch','run.batch','batch.get']);assert.equal(calls[4]!.input.runs[0].restartApp,false);assert.equal(calls[4]!.input.timeoutMs,10000);
  const before=calls.length;const invalid=await client.callTool({name:'vilox_run_batch',arguments:{runs:run.runs}});assert.equal(invalid.isError,true);assert.equal(calls.length,before,'Missing whole-batch deadline must not dispatch');
 }finally{if(connected)await client.close();store.close();await new Promise<void>(resolve=>server.close(()=>resolve()));await rm(root,{recursive:true,force:true});}
});
