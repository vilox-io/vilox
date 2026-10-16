import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,rm,readFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {spawn} from 'node:child_process';
import {pathToFileURL} from 'node:url';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {connectWorkspace} from '../workspace-connection.js';
import {stopWorkspaceOwner,workspaceOwnerStatus} from '../workspace-owner.js';
import {startServer} from '../server.js';
import {Store,id} from '../store.js';
import {Service} from '../service.js';
import {acquireServiceLease} from '../service-lease.js';
import type {Device,Observation} from '@vilox/wright';
import type {Driver,DeviceAllocator} from '@vilox/device/integration';

const cli=path.resolve('dist/cli.js');
async function stopIsolated(root:string){
  const retained=await readFile(path.join(root,'runtime/owner.json')).then(()=>true,()=>false);
  if(retained)await stopWorkspaceOwner(root);
}
async function readMcp(client:Client){
  const result=await client.callTool({name:'vilox_state',arguments:{limit:1}});
  assert.notEqual(result.isError,true);return result.structuredContent as any;
}

await test('competing owner reservations expose only one complete published identity',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-owner-publication-')),store=new Store(root);
  let lease:Awaited<ReturnType<typeof acquireServiceLease>>|undefined;
  try{
    const results=await Promise.allSettled(Array.from({length:16},()=>acquireServiceLease(store)));
    const owners=results.flatMap(result=>result.status==='fulfilled'?[result.value]:[]);lease=owners[0];
    assert.equal(owners.length,1);await lease!.assertOwned();
    assert.deepEqual(JSON.parse(await readFile(path.join(root,'runtime/owner.json'),'utf8')),{pid:process.pid,token:lease!.id});
    for(const result of results)if(result.status==='rejected')assert.equal(result.reason.code,'SERVICE_BUSY');
  }finally{await lease?.release();store.close();await rm(root,{recursive:true,force:true});}
});

await test('the MCP that bootstraps Service can close or crash without closing the shared owner',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-mcp-owner-'));
  const first=new Client({name:'owner-bootstrap',version:'1'}),second=new Client({name:'owner-peer',version:'1'});
  const creator=new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',root],stderr:'pipe'});
  first.onerror=()=>{};
  let crashed:Client|undefined;
  try{
    await first.connect(creator);
    const initial:any=await workspaceOwnerStatus(root);
    assert.equal(initial.owner.mode,'managed');assert.notEqual(initial.owner.pid,creator.pid);assert.equal(initial.owner.creatorPid,creator.pid);assert.equal(initial.leaseMatchesOwner,true);
    await second.connect(new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',root],stderr:'pipe'}));
    assert.ok(creator.pid);process.kill(creator.pid!,'SIGKILL');await first.close().catch(()=>{});await readMcp(second);
    const afterClose:any=await workspaceOwnerStatus(root);assert.deepEqual(afterClose.owner,initial.owner);
    crashed=new Client({name:'crashed-client',version:'1'});crashed.onerror=()=>{};
    const transport=new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',root],stderr:'pipe'});await crashed.connect(transport);
    assert.ok(transport.pid);process.kill(transport.pid!,'SIGKILL');
    await crashed.close().catch(()=>{});crashed=undefined;
    await readMcp(second);assert.deepEqual((await workspaceOwnerStatus(root) as any).owner,initial.owner);
    const stopped=await stopWorkspaceOwner(root);assert.equal(stopped.owner.id,initial.owner.id);assert.equal(stopped.leaseReleased,true);
    const store=new Store(root);await store.init();try{const events=await store.events(initial.owner.id);assert.ok(events.some(event=>event.type==='service_owner_started'));assert.equal(events.at(-1)!.type,'service_owner_stopped');assert.equal((events.at(-1)!.data as any).reason,'service.stop');}finally{store.close();}
  }finally{await first.close().catch(()=>{});await second.close().catch(()=>{});await crashed?.close().catch(()=>{});await stopIsolated(root);await rm(root,{recursive:true,force:true});}
});

await test('concurrent first clients create exactly one owner and both detach without destroying it',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-concurrent-owner-'));
  let clients:Awaited<ReturnType<typeof connectWorkspace>>[]=[];
  try{
    const results=await Promise.allSettled([connectWorkspace(root),connectWorkspace(root)]);
    clients=results.flatMap(result=>result.status==='fulfilled'?[result.value]:[]);
    assert.equal(clients.length,2,JSON.stringify(results.filter(result=>result.status==='rejected').map(result=>String(result.reason))));
    assert.equal(clients[0]!.url,clients[1]!.url);const initial:any=await workspaceOwnerStatus(root);assert.notEqual(initial.owner.pid,process.pid);
    await clients[0]!.call('project.save',{id:'shared-owner',name:'Shared',appId:'dev.vilox.demo',platform:'android'});
    await Promise.all(clients.map(client=>client.close()));
    const next=await connectWorkspace(root);clients.push(next);assert.equal((await next.call<any[]>('project.list')).length,1);assert.deepEqual((await workspaceOwnerStatus(root) as any).owner,initial.owner);
    const store=new Store(root);await store.init();try{assert.equal((await store.list<any>('service-owners')).filter(record=>record.state==='running').length,1);}finally{store.close();}
  }finally{await Promise.all(clients.map(client=>client.close()));await stopIsolated(root);await rm(root,{recursive:true,force:true});}
});

await test('a failed native drain retains a reachable control listener, lease and exact failed stop receipt',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-stop-failure-'));let owner:Awaited<ReturnType<typeof startServer>>|undefined;
  try{
    owner=await startServer(root);const actual=owner.service.close.bind(owner.service);let fail=true,calls=0;
    owner.service.close=async()=>{calls++;if(fail)throw Error('Fixture native cleanup unconfirmed');await actual();};
    await assert.rejects(stopWorkspaceOwner(root),/Fixture native cleanup unconfirmed/);assert.equal(calls,1);
    const status:any=await workspaceOwnerStatus(root);assert.equal(status.leaseMatchesOwner,true);assert.equal(status.lifecycle.state,'cleanup_failed');
    const prior:any=(await owner.service.store.list('service-stop-requests'))[0];
    const replay:Response=await fetch(owner.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+owner.token,'Content-Type':'application/json','X-Vilox-Runtime':status.buildId},body:JSON.stringify({method:'service.stop',input:{ownerId:status.owner.id,requestId:prior.id}})});
    assert.equal(replay.status,202);assert.equal(calls,1,'The same stop request must not repeat native cleanup');
    const client=await connectWorkspace(root);try{await client.call('workspace.overview',{limit:1});await assert.rejects(client.call('project.save',{id:'blocked',name:'Blocked',appId:'dev.vilox.demo',platform:'android'}),/shutdown in progress/);}finally{await client.close();}
    await assert.rejects(startServer(root),/已有 Vilox 服务/);
    fail=false;const stopped=await stopWorkspaceOwner(root);assert.equal(stopped.state,'stopped');assert.equal(calls,2);owner=undefined;
    const store=new Store(root);await store.init();try{const receipts=await store.list<any>('service-stop-requests');assert.deepEqual(receipts.map(record=>record.state).sort(),['cleanup_failed','stopped']);}finally{store.close();}
  }finally{if(owner){owner.service.close=Service.prototype.close.bind(owner.service);await owner.close();}await rm(root,{recursive:true,force:true});}
});

await test('a lost stop ACK is read back by request identity without repeating the stop',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-stop-ack-')),nativeFetch=globalThis.fetch;let owner:Awaited<ReturnType<typeof startServer>>|undefined;
  try{
    owner=await startServer(root);let sends=0,closes=0;const actual=owner.service.close.bind(owner.service);owner.service.close=async()=>{closes++;await actual();};
    globalThis.fetch=async(input,options)=>{
      const stop=typeof options?.body==='string'&&JSON.parse(options.body).method==='service.stop';
      const response:Response=await nativeFetch(input,options);
      if(stop){sends++;await response.text();throw Error('Fixture stop ACK lost after dispatch');}
      return response;
    };
    const receipt=await stopWorkspaceOwner(root);assert.equal(receipt.state,'stopped');assert.equal(sends,1);assert.equal(closes,1);owner=undefined;
  }finally{globalThis.fetch=nativeFetch;await owner?.close();await rm(root,{recursive:true,force:true});}
});

await test('an unconfirmed stop retains ownership and read-only inspection while the actual Service drain is pending',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-stop-pending-'));let owner:Awaited<ReturnType<typeof startServer>>|undefined,release!:()=>void;
  const pending=new Promise<void>(resolve=>{release=resolve;});
  try{
    owner=await startServer(root);const pool=(owner.service as any).networkRuntimePool,close=pool.close.bind(pool);let drains=0;
    pool.close=async()=>{drains++;await pending;await close();};
    await assert.rejects(stopWorkspaceOwner(root,50),(error:any)=>error.code==='SERVICE_STOP_UNKNOWN');
    const status:any=await workspaceOwnerStatus(root);assert.equal(status.leaseMatchesOwner,true);assert.equal(status.lifecycle.state,'stopping');assert.equal(drains,1);
    const client=await connectWorkspace(root);try{assert.deepEqual((await client.call<any>('workspace.overview',{limit:1})).activeOperations,[]);await assert.rejects(client.call('project.save',{id:'not-admitted',name:'Blocked',appId:'dev.vilox.demo',platform:'android'}),/shutdown in progress/);}finally{await client.close();}
    release();await owner.closed;owner=undefined;
    const store=new Store(root);await store.init();try{const records=await store.list<any>('service-stop-requests');assert.equal(records.length,1);assert.equal(records[0].state,'stopped');assert.equal(records[0].leaseReleased,true);}finally{store.close();}
  }finally{release();await owner?.close();await rm(root,{recursive:true,force:true});}
});

await test('stop requests reject the wrong generation or an unpinned runtime before native drain',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-stop-pin-'));let owner:Awaited<ReturnType<typeof startServer>>|undefined;
  try{
    owner=await startServer(root);const endpoint:any=await owner.service.store.get('runtime','service'),actual=owner.service.close.bind(owner.service);let calls=0;owner.service.close=async()=>{calls++;await actual();};
    for(const input of [{ownerId:'wrong-owner',runtime:endpoint.buildId},{ownerId:endpoint.owner.id,runtime:undefined}]){
      const response:Response=await fetch(owner.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+owner.token,'Content-Type':'application/json',...(input.runtime?{'X-Vilox-Runtime':input.runtime}:{})},body:JSON.stringify({method:'service.stop',input:{ownerId:input.ownerId,requestId:id('service_stop')}})});
      assert.equal(response.status,409);assert.equal(calls,0);assert.equal((await workspaceOwnerStatus(root) as any).leaseMatchesOwner,true);
    }
  }finally{await owner?.close();await rm(root,{recursive:true,force:true});}
});

await test('an unexpected owner exception records its cause and retains exclusion without claiming native cleanup',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-owner-crash-cause-'));
  const source=`import {startServer} from ${JSON.stringify(pathToFileURL(path.resolve('dist/server.js')).href)};const owner=await startServer(${JSON.stringify(root)},0,{lifecycle:'managed'});setTimeout(()=>{throw Error('Fixture fatal owner exception');},10);await owner.closed;`;
  const child=spawn(process.execPath,['--input-type=module','-e',source],{stdio:['ignore','ignore','pipe']});child.stderr!.resume();
  try{
    const code=await new Promise<number|null>((resolve,reject)=>{child.once('error',reject);child.once('exit',resolve);});assert.equal(code,1);
    const store=new Store(root);await store.init();try{
      const records=await store.list<any>('service-owners');assert.equal(records.length,1);assert.equal(records[0].state,'interrupted');assert.equal(records[0].cause.error,'Fixture fatal owner exception');
      const last=(await store.events(records[0].owner.id)).at(-1)!;assert.equal(last.type,'service_owner_aborted');assert.equal((last.data as any).cleanupConfirmed,false);assert.equal((await store.list('service-stop-requests')).length,0);
      assert.ok(await readFile(path.join(root,'runtime/owner.json')));assert.ok(await store.get('runtime','service'));
    }finally{store.close();}
  }finally{await rm(root,{recursive:true,force:true});}
});

await test('debug start and completed cleanup persist the exact native session and Service identity',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-debug-owner-link-')),store=new Store(root);
  const device:Device={id:'owner-link-fixture',name:'Fixture',platform:'android',kind:'physical',status:'device'};let fail=true,released=0;
  const driver:Driver={device,appIdentity:async appId=>({appId}),launch:async()=>{},observe:async():Promise<Observation>=>({id:'linked-observation',deviceId:device.id,appId:'dev.vilox.demo',at:new Date().toISOString(),width:100,height:200,tree:'{}',elements:[]}),act:async()=>{},close:async()=>{if(fail)throw Error('Fixture native pending');},createRecording:()=>({start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native',completeness:'partial'})})};
  const allocator:DeviceAllocator={list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{released++;}},service=new Service(store,{deviceAllocator:allocator,profilePlugins:[]});
  try{
    await service.init();const started:any=await service.call('debug.start',{deviceId:device.id,appId:'dev.vilox.demo'}),events=await store.events(started.sessionId);
    assert.equal((events[0]!.data as any).nativeSessionId,started.nativeSessionId);assert.deepEqual((events[0]!.data as any).serviceOwner,service.ownerIdentity);
    await assert.rejects(service.call('debug.close',{sessionId:started.sessionId}),/Fixture native pending/);assert.equal((await store.events(started.sessionId)).some(event=>event.type==='debug_closed'),false);assert.equal(released,0);
    fail=false;const result:any=await service.call('debug.close',{sessionId:started.sessionId});assert.equal(result.nativeSessionId,started.nativeSessionId);assert.equal(result.cleanup.proof,'device_session_close_completed');assert.equal(released,1);
    const closed=(await store.events(started.sessionId)).at(-1)!;assert.equal(closed.type,'debug_closed');assert.equal((closed.data as any).nativeSessionId,started.nativeSessionId);assert.deepEqual((closed.data as any).serviceOwner,started.serviceOwner);
  }finally{fail=false;await service.close();store.close();await rm(root,{recursive:true,force:true});}
});
