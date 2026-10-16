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
import {admitMock,digest,MockAdmissionResultSchema,type MockAdmissionResult} from '@vilox/wright';
import {runtimeIdentity} from '../runtime-identity.js';
import {Store} from '../store.js';
function result(status:'admitted'|'rejected'='admitted'){
 const content={protocolVersion:1,scope:'offline_mock_admission',id:'admission_fixture',planId:'plan_fixture',definitionHash:'a'.repeat(64),caseIds:['case'],scenarioId:'scenario_fixture',scenarioHash:'b'.repeat(64),runtimeId:'c'.repeat(64),status,schemaMode:'compiled',schemaHash:'d'.repeat(64),sceneInputSha256:'e'.repeat(64),nativeBinarySha256:'f'.repeat(64),profileId:'core',profileIdentityHash:'a'.repeat(64),startedAt:new Date().toISOString(),finishedAt:new Date().toISOString(),durationMs:1,issues:status==='admitted'?[]:[{stage:'response_encoding',code:'scene_rejected',correction:'Correct fields'}],cleanup:{status:'complete'},...(status==='admitted'?{receipt:{sceneHashNamespace:'vilox.native.scene-input.sha256.v1',profileHashNamespace:'vilox.native.profile.sha256.v1',nativeBinaryHashNamespace:'vilox.native.executable-file.sha256.v1',rules:[],runtimePreparationRequired:true,businessAcceptance:'not_evaluated'}}:{})};return MockAdmissionResultSchema.parse({...content,hash:digest(content)});
}
test('typed SDK checks shared Service response identity and refuses unsuccessful receipts',async()=>{
 const calls:{method:string;input:unknown}[]=[],receipt=result();const connection={async call<T>(method:string,input:unknown){calls.push({method,input});return receipt as T;}};
 assert.equal((await admitMock(connection,{planId:'plan_fixture',scenarioId:'scenario_fixture'})).id,receipt.id);assert.deepEqual(calls,[{method:'scenario.admit',input:{planId:'plan_fixture',scenarioId:'scenario_fixture',timeoutMs:10000}}]);
 await assert.rejects(admitMock(connection,{planId:'other',scenarioId:'scenario_fixture'}),/differs/);
 const bad={...receipt,status:'rejected'};assert.equal(MockAdmissionResultSchema.safeParse(bad).success,false);
});
test('real CLI and plugin MCP use one public admission entry without device flags',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-admission-clients-')),store=new Store(root),buildId=await runtimeIdentity(),calls:{method:string;input:any}[]=[],exec=promisify(execFile);let receipt:MockAdmissionResult=result();
 const server=createServer(async(req,res)=>{const chunks:Buffer[]=[];for await(const chunk of req)chunks.push(Buffer.from(chunk));const call=JSON.parse(Buffer.concat(chunks).toString());res.setHeader('Content-Type','application/json');if(call.method==='service.info'){res.end(JSON.stringify({product:{apiVersion:1},buildId}));return;}calls.push(call);res.end(JSON.stringify(receipt));});
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const port=(server.address() as {port:number}).port,cli=path.resolve('dist/cli.js'),client=new Client({name:'admission-clients',version:'1.0.1'});let connected=false;
 try{
  await store.init();await store.put('runtime','service',{url:'http://127.0.0.1:'+port,token:'isolated-fixture-'.repeat(4)});
  const input={planId:'plan_fixture',scenarioId:'scenario_fixture',caseIds:['case'],timeoutMs:5000},file=path.join(root,'admission.json');await writeFile(file,JSON.stringify(input));const output=await exec(process.execPath,[cli,'admit-mock','--home',root,'--file',file],{timeout:30000});assert.equal(JSON.parse(output.stdout).status,'admitted');
  await client.connect(new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',root],stderr:'pipe'}));connected=true;assert.ok((await client.listTools()).tools.some(tool=>tool.name==='vilox_admit_mock'));
  const response=await client.callTool({name:'vilox_admit_mock',arguments:input});assert.notEqual(response.isError,true);assert.deepEqual(calls.map(call=>call.method),['scenario.admit','scenario.admit']);assert.deepEqual(calls[0]!.input,input);assert.deepEqual(calls[1]!.input,input);
  const before=calls.length;const invalid=await client.callTool({name:'vilox_admit_mock',arguments:{planId:'plan_fixture',scenarioId:'scenario_fixture',caseIds:[]}});assert.equal(invalid.isError,true);assert.equal(calls.length,before);
  receipt=result('rejected');await assert.rejects(exec(process.execPath,[cli,'admit-mock','--home',root,'--file',file],{timeout:30000}),error=>{assert.equal((error as any).code,1);assert.equal(JSON.parse((error as any).stdout).status,'rejected');return true;});
 }finally{if(connected)await client.close();store.close();await new Promise<void>(resolve=>server.close(()=>resolve()));await rm(root,{recursive:true,force:true});}
});
