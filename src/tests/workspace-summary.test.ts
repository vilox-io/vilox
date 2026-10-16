import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {type Device,type Observation} from '@vilox/wright';
import {type Driver,type DeviceAllocator} from '@vilox/device/integration';
import {startServer} from '../server.js';
import {Service} from '../service.js';
import {Store} from '../store.js';
import {mcpResult} from '../mcp-output.js';

test('real plugin MCP and CLI browse history larger than the stdio frame limit without dropping records or losing full details',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-summary-mcp-')),client=new Client({name:'summary-history-regression',version:'1.0.1'}),exec=promisify(execFile);
  let owner:Awaited<ReturnType<typeof startServer>>|undefined,connected=false;
  try{
    owner=await startServer(root);
    const endpoint=await owner.service.store.get('runtime','service'),cli=path.resolve('dist/cli.js'),goal='retained evidence input '.repeat(1800),ids:string[]=[];
    for(let index=0;index<300;index++){
      const id='request_'+String(index).padStart(3,'0');ids.push(id);
      await owner.service.store.put('test-requests',id,{id,projectId:'summary-project',title:'Saved request '+index,goal,constraints:[],sourceIds:[],createdAt:'2026-10-10T12:00:00.000Z'},true);
    }
    await owner.service.call('project.save',{id:'summary-project',name:'Summary project',appId:'dev.vilox.demo',platform:'android',secretEnv:{password:'PRIVATE_SECRET_ENV_NAME'}});
    const full=await owner.service.state();
    assert.ok(Buffer.byteLength(JSON.stringify({jsonrpc:'2.0',id:1,result:mcpResult(full)}))>10*1024*1024,'The fixture must reproduce the original default MCP frame overflow');
    assert.equal(full.requests.length,300);
    const transport=new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',root],stderr:'pipe'}),errors:unknown[]=[];
    client.onerror=error=>errors.push(error);
    await client.connect(transport);connected=true;
    const listed=await client.listTools(),stateTool=listed.tools.find(tool=>tool.name==='vilox_state')!;
    assert.equal(stateTool.annotations?.readOnlyHint,true);
    assert.ok(stateTool.inputSchema.properties&&'collection'in stateTool.inputSchema.properties);
    const read=async(input:Record<string,unknown>={})=>{
      const response=await client.callTool({name:'vilox_state',arguments:input});
      assert.notEqual(response.isError,true,JSON.stringify(response));
      assert.ok(Buffer.byteLength(JSON.stringify(response))<128*1024,'Default summaries and selected detail must fit the unchanged transport limit');
      return response.structuredContent as any;
    };
    const overview=await read();
    assert.equal(overview.history.mode,'summary');assert.equal(overview.history.consistency,'live');
    assert.equal(overview.history.counts.requests,300);assert.equal(overview.requests.length,20);
    assert.equal(overview.requests.some((record:any)=>'goal'in record),false);
    assert.equal(overview.projects.some((project:any)=>'secretEnv'in project),false);
    assert.deepEqual(overview.activeOperations,full.activeOperations);
    assert.deepEqual(overview.pendingCleanup,full.pendingCleanup);
    assert.deepEqual(overview.pendingRecovery,full.pendingRecovery);
    const visited:string[]=[];let cursor:string|undefined;
    do{
      const page=await read({collection:'requests',limit:79,...(cursor?{cursor}:{})});
      assert.equal(page.history.counts.requests,300);
      visited.push(...page.requests.map((record:any)=>record.id));cursor=page.history.pages.requests.nextCursor;
    }while(cursor);
    assert.equal(new Set(visited).size,300);assert.deepEqual(visited.sort(),ids.sort());
    const detail=await read({collection:'requests',id:ids[0]});
    assert.equal(detail.goal,goal);assert.equal(detail.id,ids[0]);
    const firstCursor=overview.history.pages.requests.nextCursor;
    const wrongScope=await client.callTool({name:'vilox_state',arguments:{collection:'reports',cursor:firstCursor}});
    assert.equal(wrongScope.isError,true);assert.equal((wrongScope.structuredContent as any).error.code,'INVALID_INPUT');
    for(const invalid of [{cursor:firstCursor},{id:ids[0]},{collection:'requests',id:ids[0],cursor:firstCursor},{collection:'requests',limit:101}])assert.equal((await client.callTool({name:'vilox_state',arguments:invalid})).isError,true);
    const cliOverview=JSON.parse((await exec(process.execPath,[cli,'status','--home',root],{timeout:15000})).stdout);
    assert.equal(cliOverview.history.counts.requests,300);assert.equal(cliOverview.requests.length,20);
    const cliPage=JSON.parse((await exec(process.execPath,[cli,'status','--home',root,'--collection','requests','--limit','1','--cursor',firstCursor],{timeout:15000})).stdout);
    assert.equal(cliPage.requests.length,1);assert.equal(cliPage.requests[0].id,(full.requests[20] as any).id);
    const cliDetail=JSON.parse((await exec(process.execPath,[cli,'status',ids[0]!,'--collection','requests','--home',root],{timeout:15000})).stdout);
    assert.equal(cliDetail.goal,goal);
    assert.deepEqual(errors,[]);assert.deepEqual(await owner.service.store.get('runtime','service'),endpoint);
    assert.equal((await owner.service.store.keys('test-requests')).length,300);
  }finally{if(connected)await client.close();await owner?.close();await rm(root,{recursive:true,force:true});}
});

test('compact history reads retain live device sessions and failed cleanup without loading historical bodies',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-summary-cleanup-')),store=new Store(root);
  const device:Device={id:'summary-cleanup-device',name:'Summary fixture',platform:'android',kind:'physical',status:'device'};
  let failClose=true,releases=0;
  const driver:Driver={
    device,
    appIdentity:async(appId:string)=>({appId,contentIdentity:{algorithm:'sha256',scope:'installed-bundle',digest:'a'.repeat(64),files:1}}),
    launch:async()=>{},
    observe:async():Promise<Observation>=>({id:'summary-observation',deviceId:device.id,appId:'dev.vilox.demo',at:new Date().toISOString(),width:100,height:200,tree:'{}',treeComplete:true,elements:[]}),
    act:async()=>{throw Error('No action is allowed in this read-only fixture');},
    createRecording:()=>({start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native',completeness:'partial'})}),
    close:async()=>{if(failClose)throw Error('Fixture cleanup remains unconfirmed');},
  };
  const allocator:DeviceAllocator={list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{releases++;}};
  const service=new Service(store,{deviceAllocator:allocator,profilePlugins:[]});
  try{
    await service.init();
    const session:any=await service.call('debug.start',{deviceId:device.id,appId:'dev.vilox.demo'});
    await assert.rejects(service.call('debug.close',{sessionId:session.sessionId}),/unconfirmed/);
    const full=await service.state(),list=store.list.bind(store);
    store.list=async<T>(kind:string):Promise<T[]>=>{
      if(['projects','test-requests','test-plans','scenarios','explorations','run-attempts','test-reports','inspector-recordings','suite-results','batch-results'].includes(kind))throw Error('Unbounded historical read is forbidden');
      return list<T>(kind);
    };
    const overview:any=await service.call('workspace.overview',{collection:'requests',limit:1});
    for(const name of ['activeOperations','deviceReservations','pendingCleanup','pendingRecovery','debugSessions'] as const)assert.deepEqual(overview[name],full[name]);
    assert.equal(overview.debugSessions[0].id,session.sessionId);assert.equal(overview.pendingCleanup[0].id,session.sessionId);assert.equal(releases,0);
    store.list=list;failClose=false;
    assert.equal((await service.call<any>('cleanup.retry',{id:session.sessionId})).released,true);
    const cleaned:any=await service.call('workspace.overview',{});assert.deepEqual(cleaned.pendingCleanup,[]);assert.deepEqual(cleaned.debugSessions,[]);assert.equal(releases,1);
  }finally{failClose=false;await service.close();store.close();await rm(root,{recursive:true,force:true});}
});
