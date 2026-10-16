import test from 'node:test';
import assert from 'node:assert/strict';
import type {NetworkInterfaceInfo} from 'node:os';
import {mkdtemp,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {createServer} from 'node:net';
import {request} from 'node:http';
import {selectProxyAddresses,localProxyAddresses} from '../network-address.js';
import {NetworkWorker} from '../network.js';
import {NetworkRuntimePool} from '../network-runtime-pool.js';
import {Store} from '../store.js';
import {Service} from '../service.js';
import {ProjectSchema,createScenario,RuleSchema} from '@vilox/wright';

const nic=(address:string,netmask='255.255.255.0'):NetworkInterfaceInfo=>({address,netmask,family:'IPv4',internal:address.startsWith('127.'),mac:'00:00:00:00:00:00',cidr:`${address}/24`});

test('automatic proxy addresses follow DHCP snapshots and omit loopback, USB link-local and VPN interfaces',()=>{
  const interfaces={lo0:[nic('127.0.0.1')],en0:[nic('192.0.2.8')],en10:[nic('169.254.8.1')],utun3:[nic('10.8.0.2')],docker0:[nic('172.17.0.1')]};
  const first=selectProxyAddresses({},interfaces,'utun3');assert.deepEqual(first.selected,{interface:'en0',host:'192.0.2.8',address:'192.0.2.8:8899'});assert.equal(first.candidates.length,1);
  interfaces.en0=[nic('198.51.100.8')];const next=selectProxyAddresses({},interfaces);
  assert.equal(next.selected?.address,'198.51.100.8:8899');assert.ok(!next.candidates.some(value=>value.host==='192.0.2.8'));
  interfaces.en0=[];assert.equal(selectProxyAddresses({},interfaces).status,'unavailable');
});

test('multi-interface selection uses the actual default route or device subnet; ambiguous and missing interfaces stay explicit',()=>{
  const interfaces={en0:[nic('192.0.2.8')],en1:[nic('198.51.100.8')]};
  assert.equal(selectProxyAddresses({},interfaces).status,'ambiguous');
  assert.equal(selectProxyAddresses({},interfaces,'en1').selected?.interface,'en1');
  assert.equal(selectProxyAddresses({clientIp:'192.0.2.20'},interfaces,'en1').selected?.interface,'en0');
  assert.equal(selectProxyAddresses({interface:'en1',port:18089},interfaces).selected?.address,'198.51.100.8:18089');
  assert.equal(selectProxyAddresses({interface:'missing'},interfaces,'en0').status,'unavailable');
  assert.equal(selectProxyAddresses({}, {en0:[nic('192.0.2.8'),nic('192.0.2.9')]},'en0').status,'ambiguous');
  assert.equal(selectProxyAddresses({}, {en0:[nic('192.0.2.8'),nic('192.0.2.8')]}).candidates.length,1);
  assert.throws(()=>selectProxyAddresses({port:NaN},interfaces));assert.throws(()=>selectProxyAddresses({interface:'en0\nother'},interfaces));
});

test('automatic LAN routes retain authentication and exact device identity requirements',()=>{
  const schema=ProjectSchema.shape.networkRoute,route={mode:'app-proxy',host:'auto',port:8899,clientIp:'192.0.2.20'};
  assert.equal(schema.safeParse(route).success,false);
  assert.equal(schema.safeParse({...route,allowedClients:['192.0.2.20'],interface:'en0'}).success,true);
  assert.equal(schema.safeParse({...route,tokenEnv:'PROXY_TOKEN'}).success,true);
  assert.equal(schema.safeParse({...route,allowedClients:['192.0.2.21']}).success,false);
  assert.equal(schema.safeParse({...route,host:'192.0.2.8',interface:'en0',tokenEnv:'PROXY_TOKEN'}).success,false);
});

test('the product exposes current proxy addresses without acquiring a device or starting a network worker',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-proxy-address-')),store=new Store(root);await store.init();const service=new Service(store,{deviceAllocator:{list:async()=>{throw Error('Device discovery is outside this read-only address query');}} as any});
  try{const value:any=await service.call('network.addresses',{port:18089});assert.ok(['ready','ambiguous','unavailable'].includes(value.status));assert.equal(value.bindHost,'0.0.0.0');assert.ok(value.candidates.every((item:any)=>item.address===`${item.host}:18089`));assert.deepEqual(await store.list('network-workers'),[]);await assert.rejects(service.call('network.addresses',{port:70000}));}
  finally{await service.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('automatic routes use one real wildcard Go listener and preserve two concurrent client scopes',async t=>{
  const detected=await localProxyAddresses();if(!detected.selected){t.skip(detected.reason);return;}
  const lan=detected.selected.host,server=createServer();await new Promise<void>(resolve=>server.listen(0,'0.0.0.0',resolve));const port=(server.address() as {port:number}).port;await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-auto-')),store=new Store(root);await store.init();const workers:NetworkWorker[]=[],pool=new NetworkRuntimePool(store,(runId,options)=>{const worker=new NetworkWorker(store,runId,{...options,upstreamEnv:async()=>({})});workers.push(worker);return worker;});
  const scene=createScenario('auto-project','Automatic address',[RuleSchema.parse({id:'mock',host:'vilox.invalid',path:'/auto',method:'GET',mode:'replace',body:{automatic:true},delayMs:50})]);
  const peers=['127.0.0.1',lan],leases=peers.map((clientIp,index)=>pool.reserve({attemptId:'auto-'+index,deviceId:'device-'+index,scenario:{...scene,id:'scene-'+index},project:ProjectSchema.parse({id:'auto-project',name:'Auto',platform:index?'ios':'android',appId:'dev.vilox.demo',updatedAt:new Date().toISOString(),networkRoute:{mode:'app-proxy',host:'auto',port,clientIp,allowedClients:peers}})}));
  try{
    const started=await Promise.all(leases.map(lease=>lease.start()));assert.equal(workers.length,1);assert.ok(started.every(value=>value.proxy===`${lan}:${port}`));assert.equal(workers[0]!.info?.proxy,`0.0.0.0:${port}`);
    await Promise.all(peers.map(localAddress=>new Promise<void>((resolve,reject)=>{const req=request({host:lan,port,localAddress,path:'http://vilox.invalid/auto',headers:{Connection:'close'}},res=>{const chunks:Buffer[]=[];res.on('data',chunk=>chunks.push(Buffer.from(chunk)));res.once('error',reject);res.once('end',()=>{try{assert.equal(res.statusCode,200);assert.deepEqual(JSON.parse(Buffer.concat(chunks).toString()),{automatic:true});resolve();}catch(error){reject(error);}});});req.once('error',reject);req.setTimeout(5000,()=>req.destroy(new Error('Proxy fixture timed out')));req.end();})));
    const evidence=await Promise.all(leases.map(lease=>lease.snapshot()));assert.deepEqual(evidence.map(value=>value.clientAddress),peers);assert.ok(evidence.every(value=>value.flows.length===1&&value.flows[0]!.clientAddress===value.clientAddress&&value.observedRequestsComplete));
    const native=await store.get<any>('native-processes',workers[0]!.id+'_network');assert.ok(native.args.includes('--proxy-local-clients'));assert.ok(!native.args.includes(`${lan}:${port}`));
    const collision=ProjectSchema.parse({id:'collision',name:'Other',platform:'android',appId:'dev.vilox.demo',updatedAt:new Date().toISOString(),networkRoute:{mode:'app-proxy',host:'0.0.0.0',port,clientIp:'192.0.2.20',allowedClients:['192.0.2.20']}});
    assert.throws(()=>pool.reserve({attemptId:'conflict',deviceId:'conflict',project:collision,scenario:scene}),/infrastructure binding differs/);
  }finally{for(const lease of leases)await lease.close();await pool.close();assert.ok((await store.list<any>('network-workers')).every(value=>value.state==='closed'));store.close();await rm(root,{recursive:true,force:true});}
});
