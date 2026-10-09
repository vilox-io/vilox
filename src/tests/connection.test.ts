import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp, rm,writeFile,readFile} from 'node:fs/promises';
import {stripTypeScriptTypes} from 'node:module';
import os from 'node:os';
import path from 'node:path';
import {startServer} from '../server.js';
import {connectWorkspace} from '../workspace-connection.js';
import {Store} from '../store.js';
import {Service} from '../service.js';
import {connectRemoteWorkspace} from '../remote-workspace.js';
import {randomBytes,createHash} from 'node:crypto';

await test('Workbench authenticates and pins one runtime for concurrent calls and artifacts without replaying lost input',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-workbench-')),nativeFetch=globalThis.fetch,location=Object.getOwnPropertyDescriptor(globalThis,'location');
  let owner:Awaited<ReturnType<typeof startServer>>|undefined;
  const requests:{method?:string;runtime:string|null}[]=[];
  try{
    owner=await startServer(root,0,{token:randomBytes(32).toString('hex')});
    Object.defineProperty(globalThis,'location',{value:{hash:new URL(owner.launchUrl).hash},configurable:true});
    globalThis.fetch=(input,init)=>{
      requests.push({method:typeof init?.body==='string'?JSON.parse(init.body).method:undefined,runtime:new Headers(init?.headers).get('X-Vela-Runtime')});
      return nativeFetch(typeof input==='string'?new URL(input,owner!.url):input,init);
    };
    const source=stripTypeScriptTypes(await readFile(new URL('../../web/src/api.ts',import.meta.url),'utf8')).replace("'../../src/artifact-path'",JSON.stringify(new URL('../artifact-path.js',import.meta.url).href));
    const client=await import('data:text/javascript;base64,'+Buffer.from(source).toString('base64')+'#'+randomBytes(8).toString('hex'));
    assert.deepEqual(await Promise.all([client.call('project.list'),client.call('project.list')]),[[],[]]);
    const handshake=requests.filter(request=>request.method==='service.info');assert.equal(handshake.length,1);assert.equal(handshake[0]!.runtime,null);
    const pinned=requests.find(request=>request.method==='project.list')!.runtime;assert.match(pinned!,/^[a-f0-9]{64}$/);
    const bytes=Buffer.from('Workbench evidence'),artifact=await owner.service.store.blob('workbench','evidence.txt',bytes);
    assert.deepEqual(Buffer.from(await(await client.loadArtifact(artifact)).arrayBuffer()),bytes);
    const beforeInvalid=requests.length;
    await assert.rejects(client.loadArtifact('artifacts/../workspace.sqlite'),/Invalid artifact path/);
    assert.equal(requests.length,beforeInvalid,'Private workspace paths are rejected before transport');
    assert.ok(requests.filter(request=>request.method!=='service.info').every(request=>request.runtime===pinned));
    const actual=owner.service.call.bind(owner.service);let mutations=0;
    owner.service.call=async<T>(method:string,input?:unknown):Promise<T>=>{
      if(method==='connection.rejected')throw Object.assign(new Error('Rejected before dispatch'),{code:'ACTION_REJECTED',diagnostic:{dispatched:false}});
      if(method==='connection.lost'){mutations++;owner!.server.closeAllConnections();return{dispatched:true} as T;}
      return actual<T>(method,input);
    };
    await assert.rejects(client.call('connection.rejected'),(error:any)=>error.code==='ACTION_REJECTED'&&error.details?.dispatched===false);
    await assert.rejects(client.call('connection.lost'));assert.equal(mutations,1);
    assert.deepEqual(await client.call('project.list'),[]);assert.equal(requests.filter(request=>request.method==='service.info').length,1);
  }finally{
    globalThis.fetch=nativeFetch;if(location)Object.defineProperty(globalThis,'location',location);else Reflect.deleteProperty(globalThis,'location');
    await owner?.close();await rm(root,{recursive:true,force:true});
  }
});

await test('CLI and MCP connections attach to one owning workspace service', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-connection-'));
  let owner: Awaited<ReturnType<typeof startServer>> | undefined;
  let replacement: Awaited<ReturnType<typeof connectWorkspace>> | undefined;
  try {
    owner = await startServer(root);
    const endpoint=await owner.service.store.get('runtime','service'),lease=await readFile(path.join(root,'runtime/owner.json'),'utf8');
    await assert.rejects(startServer(root),/已有 Vela 服务/);
    assert.deepEqual(await owner.service.store.get('runtime','service'),endpoint);
    assert.equal(await readFile(path.join(root,'runtime/owner.json'),'utf8'),lease);
    const attached = await connectWorkspace(root);
    assert.equal(attached.mode, 'attached');
    const info: any = await attached.call('service.info');
    assert.equal(info.product.apiVersion, 1);
    const nativeCall=owner.service.call.bind(owner.service);let delayed=0,disconnected=0;
    owner.service.call=async<T>(method:string,input?:unknown):Promise<T>=>{
      if(method==='connection.delayed'){delayed++;await new Promise(resolve=>setTimeout(resolve,25));return{complete:true} as T;}
      if(method==='connection.disconnected'){disconnected++;owner!.server.closeAllConnections();return{complete:true} as T;}
      if(method==='connection.rejected')throw Object.assign(new Error('Rejected before dispatch'),{code:'ACTION_REJECTED',diagnostic:{dispatched:false}});
      return nativeCall<T>(method,input);
    };
    assert.deepEqual(await attached.call('connection.delayed'),{complete:true});assert.equal(delayed,1);
    await assert.rejects(attached.call('connection.rejected'),(error:any)=>error.code==='ACTION_REJECTED'&&error.details?.dispatched===false);
    await assert.rejects(attached.call('connection.disconnected'));assert.equal(disconnected,1,'Unknown transport outcomes must not replay the operation');
    assert.equal((await attached.call<any>('service.info')).product.apiVersion,1);
    await attached.close();
    assert.equal((await owner.service.call('service.info') as any).product.name, 'Vela');
    await owner.close(); owner = undefined;
    const probe = new Store(root); await probe.init();
    await assert.rejects(probe.get('runtime', 'service'), /Missing runtime\/service/);
    probe.close();
    replacement = await connectWorkspace(root);
    assert.equal(replacement.mode, 'owned');
  } finally {
    await replacement?.close().catch(() => {});
    await owner?.close().catch(() => {});
    await rm(root, {recursive: true, force: true});
  }
});

await test('failed service teardown retains ownership and metadata until its resources close',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-owner-cleanup-'));let owner:Awaited<ReturnType<typeof startServer>>|undefined;
 try{
  owner=await startServer(root);const close=owner.service.close.bind(owner.service),endpoint=await owner.service.store.get('runtime','service');let fail=true;
  owner.service.close=async()=>{if(fail)throw Error('Owned native resource is still live');await close();};
  await assert.rejects(owner.close(),/cleanup failed/);
  assert.deepEqual(await owner.service.store.get('runtime','service'),endpoint);
  await assert.rejects(startServer(root),/已有 Vela 服务/);
  fail=false;await owner.close();owner=undefined;
  const replacement=await startServer(root);await replacement.close();
 }finally{if(owner){owner.service.close=Service.prototype.close.bind(owner.service);await owner.close();}await rm(root,{recursive:true,force:true});}
});

await test('startup failures release only their own lease and preserve unpublished endpoint records',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-owner-startup-')),store=new Store(root),originalInit=Service.prototype.init,originalPut=Store.prototype.put;
 const sentinel={pid:2147483647,token:'old-service-token',url:'http://127.0.0.1:1'};
 try{
  await store.init();await store.put('runtime','service',sentinel);
  for(const stage of ['init','publish']){
   if(stage==='init')Service.prototype.init=async()=>{throw Error('Injected init failure');};
   else Store.prototype.put=async function(kind,key,value,immutable){if(kind==='runtime'&&key==='service')throw Error('Injected publish failure');return originalPut.call(this,kind,key,value,immutable);};
   await assert.rejects(startServer(root),new RegExp('Injected '+stage+' failure'));
   assert.deepEqual(await store.get('runtime','service'),sentinel);
   await assert.rejects(readFile(path.join(root,'runtime/owner.json')),{code:'ENOENT'});
   Service.prototype.init=originalInit;Store.prototype.put=originalPut;
  }
  const owner=await startServer(root);await owner.close();
 }finally{Service.prototype.init=originalInit;Store.prototype.put=originalPut;store.close();await rm(root,{recursive:true,force:true});}
});

await test('DeviceHost authenticates, pins runtime, shares one Service and never replays a lost request',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-')),token=randomBytes(32).toString('hex'),name='VELA_TEST_DEVICE_HOST_TOKEN',previous=process.env[name];
  process.env[name]=token;let owner:Awaited<ReturnType<typeof startServer>>|undefined;
  try{
    owner=await startServer(root,0,{token});
    const unauthorized=await fetch(owner.url+'/api/call',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({method:'service.info'})});assert.equal(unauthorized.status,401);
    const first=await connectRemoteWorkspace({url:owner.url,tokenEnv:name}),second=await connectRemoteWorkspace({url:owner.url,tokenEnv:name});
    assert.equal(first.mode,'remote');assert.equal(first.launchUrl.includes(token),false);
    const actual=owner.service.call.bind(owner.service);let dispatched=0;
    owner.service.call=async<T>(method:string,input?:unknown):Promise<T>=>{
      if(method==='connection.shared')return{dispatchCount:dispatched} as T;
      if(method==='connection.lost'){dispatched++;owner!.server.closeAllConnections();return{dispatched:true} as T;}
      return actual<T>(method,input);
    };
    const stale=await fetch(owner.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+token,'Content-Type':'application/json','X-Vela-Runtime':'0'.repeat(64)},body:JSON.stringify({method:'connection.lost'})});assert.equal(stale.status,409);assert.equal(dispatched,0);
    await assert.rejects(first.call('connection.lost'));assert.equal(dispatched,1);
    assert.deepEqual(await second.call('connection.shared'),{dispatchCount:1});
    await first.close();await assert.rejects(first.call('service.info'),/closed/);
    assert.equal((await second.call<any>('service.info')).product.name,'Vela');
    const bytes=Buffer.from('Frozen Vela artifact'),source=await owner.service.store.blob('host-test','evidence.txt',bytes),descriptor={size:bytes.length,sha256:createHash('sha256').update(bytes).digest('hex')};
    assert.deepEqual(await second.artifact!(source,descriptor),bytes);
    await assert.rejects(second.artifact!(source,{...descriptor,sha256:'0'.repeat(64)}),/identity changed/);
    await assert.rejects(second.artifact!(source,{...descriptor,size:bytes.length-1}),/size changed/);
    await assert.rejects(second.artifact!('artifacts/host-test/../../workspace.sqlite',descriptor));
    await second.close();
    await assert.rejects(connectRemoteWorkspace({url:owner.url+'/path',tokenEnv:name}),/root HTTPS/);
    process.env[name]='incorrect'.repeat(8);await assert.rejects(connectRemoteWorkspace({url:owner.url,tokenEnv:name}),/Unauthorized/);
  }finally{if(previous===undefined)delete process.env[name];else process.env[name]=previous;await owner?.close();await rm(root,{recursive:true,force:true});}
});

await test('a public DeviceHost refuses plaintext and incomplete TLS before taking a workspace lease',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-config-'));
  try{
    await assert.rejects(startServer(root,0,{bind:'0.0.0.0',token:'x'.repeat(64)}),/requires TLS/);
    await assert.rejects(startServer(root,0,{token:'short'}),/32–512/);
    const key=path.join(root,'key.pem'),cert=path.join(root,'cert.pem');await writeFile(key,'invalid key');await writeFile(cert,'invalid cert');
    await assert.rejects(startServer(root,0,{token:'x'.repeat(64),tls:{key,cert}}));
    const owner=await startServer(root);await owner.close();
  }finally{await rm(root,{recursive:true,force:true});}
});

await test('DeviceHost shutdown cancels service work before waiting for active HTTP requests',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-stop-')),token=randomBytes(32).toString('hex'),name='VELA_TEST_STOP_TOKEN';process.env[name]=token;
  let owner:Awaited<ReturnType<typeof startServer>>|undefined,finish:()=>void=()=>{};
  try{
    owner=await startServer(root,0,{token});const client=await connectRemoteWorkspace({url:owner.url,tokenEnv:name}),actual=owner.service.call.bind(owner.service),close=owner.service.close.bind(owner.service);
    let entered!:()=>void;const started=new Promise<void>(resolve=>{entered=resolve;}),pending=new Promise<void>(resolve=>{finish=resolve;});
    owner.service.call=async<T>(method:string,input?:unknown)=>{if(method!=='connection.wait')return actual<T>(method,input);entered();await pending;return{cancelled:true} as T;};
    owner.service.close=async()=>{finish();await close();};
    const request=client.call('connection.wait');await started;
    let timer:ReturnType<typeof setTimeout>|undefined;
    try{await Promise.race([owner.close(),new Promise((_,reject)=>{timer=setTimeout(()=>reject(Error('Host did not cancel the admitted request')),2000);})]);}finally{clearTimeout(timer);}
    assert.deepEqual(await request,{cancelled:true});owner=undefined;await client.close();
  }finally{finish();delete process.env[name];await owner?.close();await rm(root,{recursive:true,force:true});}
});
