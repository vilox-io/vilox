import test from 'node:test';
import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {once} from 'node:events';
import {mkdtemp,rm,readFile,writeFile,access,truncate} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import {createServer} from 'node:net';
import {request as httpRequest} from 'node:http';
import path from 'node:path';
import os from 'node:os';
import {pathToFileURL} from 'node:url';
import {NetworkWorker} from '../network.js';
import {NetworkRuntimePool} from '../network-runtime-pool.js';
import {GoTrafficProvider} from '../traffic-provider.js';
import {Store} from '../store.js';
import {Service} from '../service.js';
import {recoveryStatus,recoverNetwork} from '../recovery.js';
import {processExited} from '@vilox/device/integration';
import {createScenario,ProjectSchema,RuleSchema} from '@vilox/wright';
import {freezeNetworkSchema,verifyFrozenNetworkSchema} from '../network-schema.js';

function deferred<T=void>(){let resolve!:(value:T)=>void,reject!:(reason:unknown)=>void;const promise=new Promise<T>((yes,no)=>{resolve=yes;reject=no;});return{promise,resolve,reject};}
function sharedInput(clientIp='192.168.1.13',scenarioId='same-mock'){
 const project:any={id:'project',name:'Project',appId:'dev.example',platform:'android',fixtureRoots:[],secretEnv:{},caseMaxActions:40,caseTimeoutMs:600000,updatedAt:new Date().toISOString(),networkRoute:{mode:'app-proxy',host:'192.168.1.9',port:8899,tokenEnv:'TOKEN',clientIp}};
 const scenario=createScenario('project','Mock',[]);scenario.id=scenarioId;
 return{attemptId:'attempt-'+clientIp+'-'+scenarioId,deviceId:'device-'+clientIp,project,scenario,token:'t'.repeat(32)};
}
function fakeSharedWorker(label:string){
 const id='network_'+createHash('sha256').update(label).digest('hex').slice(0,32),scopes=new Map<string,string>(),events:string[]=[],sessions=new Map<string,any>(),proofs=new Map<string,any>();let schemaHash='',revision=0;
 const worker:any={id,info:undefined,privateCapability:()=> 'a'.repeat(64),start:async()=>{events.push('start');return worker.info={workerId:id,admin:'127.0.0.1:44001',proxy:'192.168.1.9:8899'};},connectionProxy:async()=>worker.info.proxy,activate:async()=>{events.push('activate');},scope:async(client:string,scene:string)=>{events.push('scope:'+client+':'+scene);if(scene)scopes.set(client,scene);else scopes.delete(client);},snapshot:async(client:string)=>({clientAddress:client,scenarioId:scopes.get(client),flows:[],inflight:0,droppedFlows:0,observedRequestsComplete:true}),stop:async()=>{events.push('stop');worker.info=undefined;scopes.clear();}};
 worker.call=async(route:string,input:any)=>{
  if(route==='/health')return{workerId:id,proxy:worker.info.proxy,ready:true,sessionProtocol:2,status:{schemaHash}};
  if(route==='/schema'){schemaHash=createHash('sha256').update(await readFile(input.path)).digest('hex');return{hash:schemaHash};}
  const identity=()=>({sessionId:input.sessionId,ownerId:input.ownerId,client:input.client,schemaHash:input.schemaHash,configurationRevision:revision,baselineHash:'0'.repeat(64)});
  if(route==='/sessions/acquire'){if(sessions.has(input.client)&&sessions.get(input.client).input.sessionId!==input.sessionId)throw Error('peer already owned');sessions.set(input.client,{input,presets:new Map()});return{...identity(),state:'active'};}
  const session=sessions.get(input.client);if(route==='/sessions/release'){if(session){await worker.scope(input.client,'');sessions.delete(input.client);const proof={...identity(),state:'released',restoredHash:'0'.repeat(64)};proofs.set(input.sessionId,proof);return proof;}return proofs.get(input.sessionId);}
  if(!session||session.input.sessionId!==input.sessionId||session.input.token!==input.token)throw Error('session ownership differs');
  if(route==='/sessions/prepare'){await worker.activate(input.scene);session.presets.set(input.scene.id,input.scene);return{scenarioId:input.scene.id};}
  if(route==='/sessions/activate'){if(!session.presets.has(input.scenarioId))throw Error('missing private preset');await worker.scope(input.client,input.scenarioId);revision++;session.ack={scenarioId:input.scenarioId,captureGeneration:1,scopeGeneration:revision,configurationRevision:revision};return session.ack;}
  if(route==='/sessions/snapshot'){const snapshot=await worker.snapshot(input.client);return{...snapshot,...session.ack,sessionId:input.sessionId,snapshotId:input.sessionId,evidenceRevision:revision,totalFlows:snapshot.flows.length,nextOffset:snapshot.flows.length,pageComplete:true,flows:snapshot.flows.map((flow:any)=>({...session.ack,...flow}))};}
  if(route==='/sessions/snapshot/end')return{ended:true};throw Error('unexpected session route '+route);
 };
 return{worker,scopes,events};
}

async function freeProxyPort(){
 const server=createServer();await new Promise<void>((resolve,reject)=>{server.once('error',reject);server.listen(0,'0.0.0.0',resolve);});const port=(server.address() as {port:number}).port;await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));return port;
}
function proxyRequest(host:string,port:number,source:string,headers:Record<string,string>={},method='GET'){
 return new Promise<{status:number;body:string}>((resolve,reject)=>{
  const request=httpRequest({host,port,localAddress:source,method,path:method==='CONNECT'?'vilox.invalid:443':'http://vilox.invalid/shared',headers:{Connection:'close',...headers}},response=>{
   const chunks:Buffer[]=[];response.on('data',chunk=>chunks.push(Buffer.from(chunk)));response.once('error',reject);response.once('end',()=>resolve({status:response.statusCode!,body:Buffer.concat(chunks).toString('utf8')}));
  });
  request.once('connect',(response,socket)=>{socket.destroy();resolve({status:response.statusCode!,body:''});});request.once('error',reject);request.setTimeout(5000,()=>request.destroy(new Error('Owned proxy fixture request timed out')));request.end();
 });
}
function localLanIp(){return Object.values(os.networkInterfaces()).flatMap(addresses=>addresses??[]).find(address=>address.family==='IPv4'&&!address.internal)?.address;}
function sharedProxyScenario(projectId:string){return createScenario(projectId,'Same peer-isolated Mock',[RuleSchema.parse({id:'shared',host:'vilox.invalid',path:'/shared',method:'GET',mode:'replace',body:{message:'shared response'},delayMs:100})],[],[],['vilox.invalid']);}

test('explicit proxy peer policy rejects invalid, duplicate and unprotected LAN routes without guessing identities',()=>{
 const route=ProjectSchema.shape.networkRoute,base={mode:'app-proxy',host:'192.168.1.3',port:18089,clientIp:'192.168.1.7'};
 assert.equal(route.safeParse({...base,allowedClients:['192.168.1.7','192.168.1.6']}).success,true);
 assert.equal(route.safeParse({...base,tokenEnv:'PROXY_TOKEN'}).success,true);
 assert.equal(route.safeParse({...base,tokenEnv:'PROXY_TOKEN',allowedClients:['192.168.1.7']}).success,true);
 for(const policy of [{},{allowedClients:[]},{allowedClients:['192.168.1.7','192.168.1.7']},{allowedClients:['192.168.1.6']},{allowedClients:Array.from({length:65},(_,index)=>`10.0.0.${index+1}`)}])assert.equal(route.safeParse({...base,...policy}).success,false);
 for(const invalid of ['*','192.168.1.0/24','phone.local','0.0.0.0','224.0.0.1','255.255.255.255','192.168.001.7'])assert.equal(route.safeParse({...base,allowedClients:[invalid]}).success,false);
});

test('production TrafficProvider shares one real Go Worker for two explicitly allowlisted transport peers without credentials',async t=>{
 const lan=localLanIp();if(!lan){t.skip('A second assigned IPv4 transport peer is unavailable');return;}
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-allowed-peers-')),store=new Store(root);await store.init();const port=await freeProxyPort(),workers:NetworkWorker[]=[],providers:GoTrafficProvider[]=[];
 const pool=new NetworkRuntimePool(store,(runId,options)=>{const worker=new NetworkWorker(store,runId,{...options,upstreamEnv:async()=>({})});workers.push(worker);return worker;});
 try{
  for(const [index,peer] of ['127.0.0.1',lan].entries()){
   const input=sharedInput(peer,'allowlisted-'+index);input.project=ProjectSchema.parse({...input.project,platform:index?'ios':'android',networkRoute:{mode:'app-proxy',host:'0.0.0.0',port,clientIp:peer,allowedClients:index?[lan,'127.0.0.1']:['127.0.0.1',lan]}});
   providers.push(new GoTrafficProvider(store,input.attemptId,{id:'transport-peer-'+index,name:'Local transport peer',platform:input.project.platform,kind:'simulator',status:'device'} as any,{} as any,input.project,sharedProxyScenario(input.project.id),pool));
  }
  await Promise.all(providers.map(provider=>provider.start()));assert.equal(workers.length,1);
  const responses=await Promise.all([proxyRequest('127.0.0.1',port,'127.0.0.1'),proxyRequest(lan,port,lan)]);assert.ok(responses.every(response=>response.status===200&&JSON.parse(response.body).message==='shared response'));
  const snapshots=await Promise.all(providers.map(provider=>provider.snapshot()));assert.deepEqual(snapshots.map(value=>value.clientAddress),['127.0.0.1',lan]);assert.ok(snapshots.every(snapshot=>snapshot.flows.length===1&&snapshot.flows[0]!.clientAddress===snapshot.clientAddress&&snapshot.flows[0]!.scenarioId===snapshot.scenarioId));assert.notEqual(snapshots[0]!.scenarioId,snapshots[1]!.scenarioId);
  const first=snapshots[0]!.flows[0]!,second=snapshots[1]!.flows[0]!;assert.ok(Date.parse(first.startedAt)<Date.parse(second.endedAt!)&&Date.parse(second.startedAt)<Date.parse(first.endedAt!),'The two real transport requests must overlap on one listener');
  const native=await store.get<any>('native-processes',workers[0]!.id+'_network');assert.deepEqual(native.args.flatMap((argument:string,index:number)=>argument==='--proxy-client'?[native.args[index+1]]:[]).sort(),['127.0.0.1',lan].sort());
  await providers[0]!.close();assert.equal((await store.get<any>('network-workers',workers[0]!.id)).state,'running');await providers[1]!.close();assert.equal((await store.get<any>('network-workers',workers[0]!.id)).state,'closed');assert.equal(processExited(native.pid),true);
 }finally{for(const provider of providers)await provider.close();await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('production peer policy rejects unlisted HTTP and CONNECT despite forged headers and never bypasses a configured token',async t=>{
 const lan=localLanIp();if(!lan){t.skip('An assigned non-loopback IPv4 transport peer is unavailable');return;}
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-peer-denials-')),store=new Store(root);await store.init();const workers:NetworkWorker[]=[],pool=new NetworkRuntimePool(store,(runId,options)=>{const worker=new NetworkWorker(store,runId,{...options,upstreamEnv:async()=>({})});workers.push(worker);return worker;});
 const name='VILOX_SHARED_ALLOWLIST_TEST_TOKEN',previous=process.env[name];process.env[name]='p'.repeat(32);let provider:GoTrafficProvider|undefined;
 try{
  for(const token of [false,true]){
   const port=await freeProxyPort(),input=sharedInput(lan,'denial-'+token);input.project=ProjectSchema.parse({...input.project,networkRoute:{mode:'app-proxy',host:'0.0.0.0',port,clientIp:lan,allowedClients:[lan],...(token?{tokenEnv:name}:{})}});
   provider=new GoTrafficProvider(store,input.attemptId,{id:'allowed-peer',name:'Local transport peer',platform:'android',kind:'simulator',status:'device'} as any,{} as any,input.project,sharedProxyScenario(input.project.id),pool);await provider.start();
   const authorization='Basic '+Buffer.from('vilox:'+process.env[name]).toString('base64'),forged:Record<string,string>={'Forwarded':'for='+lan,'X-Forwarded-For':lan,'X-Real-IP':lan,...(token?{'Proxy-Authorization':authorization}:{})};
   for(const method of ['GET','CONNECT'])assert.equal((await proxyRequest('127.0.0.1',port,'127.0.0.1',forged,method)).status,403);
   if(token)assert.equal((await proxyRequest(lan,port,lan)).status,407);
   assert.equal((await provider.snapshot()).flows.length,0,'Denied connections must not enter HTTP or CONNECT evidence');
   const response=await proxyRequest(lan,port,lan,token?{'Proxy-Authorization':authorization}:{});assert.equal(response.status,200);
   const snapshot=await provider.snapshot();assert.equal(snapshot.flows.length,1);assert.equal(snapshot.flows[0]!.requestHeaders?.['Proxy-Authorization'],undefined);assert.equal(snapshot.flows[0]!.requestHeaders?.['proxy-authorization'],undefined);
   await provider.close();provider=undefined;
  }
  assert.equal(workers.length,2);assert.ok((await store.list<any>('network-workers')).every(record=>record.state==='closed'));
 }finally{await provider?.close();await pool.close();if(previous===undefined)delete process.env[name];else process.env[name]=previous;store.close();await rm(root,{recursive:true,force:true});}
});

async function schemaSources(root:string){
 const source=path.join(root,'probe.proto'),dependency=path.join(root,'types.proto');
 await writeFile(source,'syntax="proto3";package example;import "types.proto";message Request{Detail input=1;}message Response{string ok=1;}service Probe{rpc Get(Request)returns(Response);}');
 await writeFile(dependency,'syntax="proto3";package example;message Detail{string name=1;}');
 return{source,dependency};
}

test('compiled schema snapshots preserve all imports and provenance after original sources disappear',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-schema-freeze-')),store=new Store(root);await store.init();const workers:NetworkWorker[]=[];
 const factory=(runId?:string)=>{const worker=new NetworkWorker(store,runId,{upstreamEnv:async()=>({})});workers.push(worker);return worker;};
 try{
  const {source,dependency}=await schemaSources(root),project=sharedInput().project;project.schemaPath=source;
  const frozen=await freezeNetworkSchema(store,project,factory);assert.equal(project.schemaPath,source);assert.equal(project.schemaSnapshot,undefined);assert.match(path.relative(root,frozen.schemaPath!),/^artifacts\/network_schema_[a-f0-9]+\/schema\.pb$/);
  const bytes=await store.readArtifact(path.relative(root,frozen.schemaPath!));assert.equal(createHash('sha256').update(bytes).digest('hex'),frozen.schemaSnapshot!.hash);await verifyFrozenNetworkSchema(store,frozen.schemaPath!,frozen.schemaSnapshot!.hash);
  frozen.schemaSnapshot!.moduleCommits={schema:'revision'};frozen.schemaSnapshot!.failedModules={optional:'unavailable'};
  await rm(source);await rm(dependency);const copied=await freezeNetworkSchema(store,frozen,factory);
  assert.equal(copied.schemaPath,frozen.schemaPath);assert.deepEqual(copied.schemaSnapshot,frozen.schemaSnapshot);assert.equal(workers.length,1,'An owned frozen graph is verified and reused without another schema Worker');
  const capture=factory('schema_capture');await capture.capture('core',copied.schemaPath,copied.schemaSnapshot!.hash);await capture.stop();
  for(const worker of workers){assert.equal((await store.get<any>('network-workers',worker.id)).state,'closed');const native=await store.get<any>('native-processes',worker.id+'_network');assert.equal(processExited(native.pid),true);}
 }finally{for(const worker of workers)await worker.stop();store.close();await rm(root,{recursive:true,force:true});}
});

test('shared schema identity uses the actual complete graph and accepts equal graphs in different artifacts',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-schema-identity-')),store=new Store(root);await store.init();const native:NetworkWorker[]=[],values:ReturnType<typeof fakeSharedWorker>[]=[];
 const factory=(runId?:string)=>{const worker=new NetworkWorker(store,runId,{upstreamEnv:async()=>({})});native.push(worker);return worker;};
 const pool=new NetworkRuntimePool(store,()=>{const value=fakeSharedWorker('schema-shared-'+values.length);values.push(value);return value.worker;});
 try{
  const {source,dependency}=await schemaSources(root),firstInput=sharedInput();firstInput.project.schemaPath=source;const before=await readFile(source,'utf8');firstInput.project=await freezeNetworkSchema(store,firstInput.project,factory);
  const first=pool.reserve(firstInput);await first.start();
  const copied=sharedInput('192.168.1.7');copied.project=await freezeNetworkSchema(store,{...firstInput.project,networkRoute:copied.project.networkRoute},factory);copied.project.schemaSnapshot.reference='different-provenance';
  const peer=pool.reserve(copied);await peer.start();assert.equal(first.workerId,peer.workerId);assert.equal(values.length,1);
  await writeFile(dependency,'syntax="proto3";package example;message Detail{int64 account_id=1;}');assert.equal(await readFile(source,'utf8'),before);
  const changed=sharedInput('192.168.1.8');changed.project.schemaPath=source;changed.project=await freezeNetworkSchema(store,changed.project,factory);
  assert.notEqual(changed.project.schemaSnapshot.hash,firstInput.project.schemaSnapshot.hash);assert.throws(()=>pool.reserve(changed),/infrastructure binding differs/);
  const unpinned=sharedInput('192.168.1.20');unpinned.project.schemaPath=source;assert.throws(()=>pool.reserve(unpinned),/pinned compiled graph hash/);
  await peer.close();await first.close();
 }finally{await pool.close();for(const worker of native)await worker.stop();store.close();await rm(root,{recursive:true,force:true});}
});

test('tampered frozen descriptors and provenance mismatches cannot activate or join a listener',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-schema-tamper-')),store=new Store(root);await store.init();const native:NetworkWorker[]=[],value=fakeSharedWorker('tampered-schema');
 const factory=(runId?:string)=>{const worker=new NetworkWorker(store,runId,{upstreamEnv:async()=>({})});native.push(worker);return worker;},pool=new NetworkRuntimePool(store,()=>value.worker);
 try{
  const {source,dependency}=await schemaSources(root),input=sharedInput();input.project.schemaPath=source;const frozen=await freezeNetworkSchema(store,input.project,factory);
  await writeFile(dependency,'syntax="proto3";package example;message Detail{int64 account_id=1;}');const other=await freezeNetworkSchema(store,input.project,factory);
  const provenance={...input.project,schemaSnapshot:{reference:source,hash:frozen.schemaSnapshot!.hash,moduleCommits:{},failedModules:{}}};await assert.rejects(freezeNetworkSchema(store,provenance,factory),/provenance hash differs/);
  await writeFile(store.file(frozen.schemaPath!),await store.readArtifact(path.relative(root,other.schemaPath!)));input.project=frozen;
  const lease=pool.reserve(input);await assert.rejects(lease.start(),/descriptor differs/);assert.equal(value.events.includes('activate'),false);await lease.close();
  const worker=factory('tampered_capture'),routes:string[]=[],call=worker.call.bind(worker);worker.call=async(route:string,body?:unknown,signal?:AbortSignal)=>{routes.push(route);return call(route,body,signal);};
  await assert.rejects(worker.capture('core',frozen.schemaPath,frozen.schemaSnapshot!.hash),/Loaded network schema differs/);assert.deepEqual(routes,['/schema']);await worker.stop();
 }finally{await pool.close();for(const worker of native)await worker.stop();store.close();await rm(root,{recursive:true,force:true});}
});

test('schema export enforces its byte limit and retains failed preparation intent',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-schema-limit-')),store=new Store(root);await store.init();let closes=0,intentPath='';
 const worker:any={id:'schema-limit-worker',start:async()=>{},call:async(_route:string,body:{destination:string})=>{intentPath=path.join(path.dirname(body.destination),'schema-intent.json');await writeFile(body.destination,Buffer.from('x'));await truncate(body.destination,128*1024*1024+1);return{exported:true,hash:'0'.repeat(64)};},stop:async()=>{closes++;}};
 try{
  const project=sharedInput().project;project.schemaPath='/configured/probe.proto';await assert.rejects(freezeNetworkSchema(store,project,()=>worker),/at most 128 MiB/);assert.equal(closes,1);
  const intent=JSON.parse(await readFile(intentPath,'utf8'));assert.equal(intent.workerId,worker.id);assert.equal(intent.source,project.schemaPath);await access(path.join(path.dirname(intentPath),'compiled.pb'));
 }finally{store.close();await rm(root,{recursive:true,force:true});}
});

test('closing a lease while its descriptor is verified prevents late worker dispatch',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-schema-close-race-')),store=new Store(root);await store.init();const value=fakeSharedWorker('schema-close-race'),entered=deferred(),gate=deferred(),owned=store.ownedArtifact.bind(store);
 const pool=new NetworkRuntimePool(store,()=>value.worker);
 try{
  const bytes=Buffer.from('compiled-graph-fixture'),relative=await store.blob('pinned-graph','schema.pb',bytes),input=sharedInput();input.project.schemaPath=store.file(relative);input.project.schemaSnapshot={reference:'source',hash:createHash('sha256').update(bytes).digest('hex'),moduleCommits:{},failedModules:{}};
  store.ownedArtifact=async artifact=>{entered.resolve();await gate.promise;return owned(artifact);};
  const lease=pool.reserve(input),starting=lease.start();void starting.catch(()=>{});await entered.promise;const closing=lease.close();gate.resolve();await assert.rejects(starting,/closed during schema verification/);await closing;assert.equal(value.events.includes('activate'),false);
 }finally{gate.resolve();store.ownedArtifact=owned;await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('shared listener successor waits for confirmed shutdown and retains its new map ownership',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-handoff-')),store=new Store(root);await store.init();const workers:ReturnType<typeof fakeSharedWorker>[]=[];
 const stopEntered=deferred(),stopGate=deferred(),pool=new NetworkRuntimePool(store,()=>{const value=fakeSharedWorker('worker-'+workers.length);workers.push(value);return value.worker;});
 try{
  const first=pool.reserve(sharedInput());await first.start();workers[0]!.worker.stop=async()=>{workers[0]!.events.push('stop');stopEntered.resolve();await stopGate.promise;};
  const closing=first.close();await stopEntered.promise;
  const successor=pool.reserve(sharedInput(undefined,'next-mock')),starting=successor.start();await new Promise(resolve=>setImmediate(resolve));
  assert.notEqual(first.workerId,successor.workerId);assert.equal(workers[1]!.events.includes('activate'),false);
  stopGate.resolve();await closing;await starting;
  assert.throws(()=>pool.reserve(sharedInput(undefined,'next-mock')),/already owned/);
  assert.equal((await successor.snapshot()).scenarioId,'next-mock');await successor.close();assert.equal(workers[1]!.events.filter(event=>event==='stop').length,1);
 }finally{stopGate.resolve();await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('failed shared cleanup blocks a queued successor until the old owner explicitly retries',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-cleanup-retry-')),store=new Store(root);await store.init();const workers:ReturnType<typeof fakeSharedWorker>[]=[];
 const stopEntered=deferred(),stopGate=deferred(),pool=new NetworkRuntimePool(store,()=>{const value=fakeSharedWorker('worker-'+workers.length);workers.push(value);return value.worker;});
 try{
  const first=pool.reserve(sharedInput());await first.start();let attempts=0;
  workers[0]!.worker.stop=async()=>{attempts++;if(attempts===1){stopEntered.resolve();await stopGate.promise;throw Error('owned shutdown receipt unavailable');}};
  const closing=first.close();void closing.catch(()=>{});await stopEntered.promise;const next=pool.reserve(sharedInput(undefined,'next-mock')),starting=next.start();void starting.catch(()=>{});
  stopGate.resolve();await assert.rejects(closing,/receipt unavailable/);await assert.rejects(starting,/receipt unavailable/);
  const queued=(pool as any).entries.get('192.168.1.9:8899');assert.equal(queued.predecessor.service.id,first.workerId);assert.equal(queued.predecessor.state,'cleanup-failed');
  await assert.rejects(next.start(),/receipt unavailable/);assert.equal(attempts,1);assert.equal(workers[1]!.events.includes('activate'),false);
  await first.close();assert.equal(attempts,2);await next.start();assert.equal(queued.predecessor,undefined);await next.close();
 }finally{stopGate.resolve();await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('public cleanup retry settles the complete shared owner and preserves a queued successor through failed retries',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-public-retry-')),store=new Store(root);await store.init();const service=new Service(store),workers:ReturnType<typeof fakeSharedWorker>[]=[];
 const pending=(service as any).pendingNetworkCleanup as Map<string,unknown>;
 const pool=new NetworkRuntimePool(store,()=>{const value=fakeSharedWorker('network_public_'+workers.length);workers.push(value);return value.worker;});(service as any).networkRuntimePool=pool;
 try{
  const first=pool.reserve(sharedInput());await first.start();const original=workers[0]!.worker.stop;let attempts=0;
  workers[0]!.worker.stop=async()=>{attempts++;if(attempts<=2){pending.set(first.workerId,workers[0]!.worker);throw Error('owned native close receipt unavailable');}await original();pending.delete(first.workerId);};
  await assert.rejects(first.close(),/receipt unavailable/);
  const next=pool.reserve(sharedInput(undefined,'next-mock')),entry=(pool as any).entries.get('192.168.1.9:8899');
  await assert.rejects(next.start(),/receipt unavailable/);assert.equal(workers[1]!.events.includes('activate'),false);
  await assert.rejects(service.call('cleanup.retry',{id:first.workerId}),/receipt unavailable/);assert.equal(pending.has(first.workerId),true);assert.equal(entry.predecessor.state,'cleanup-failed');
  await assert.rejects(next.start(),/receipt unavailable/);assert.equal(attempts,2);
  assert.deepEqual(await service.call('cleanup.retry',{id:first.workerId}),{id:first.workerId,released:true});assert.equal(pending.has(first.workerId),false);assert.equal(attempts,3);
  assert.equal((pool as any).entries.get('192.168.1.9:8899'),entry);await next.start();assert.equal(entry.predecessor,undefined);
  await first.close();assert.equal(workers[1]!.events.includes('stop'),false);assert.equal((await next.snapshot()).scenarioId,'next-mock');
  const peer=pool.reserve(sharedInput('192.168.1.7','next-mock'));await peer.start();assert.equal(peer.workerId,next.workerId);await peer.close();await next.close();
 }finally{await service.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('public cleanup retry refuses live shared leases and keeps nonshared native cleanup available',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-live-retry-')),store=new Store(root);await store.init();const service=new Service(store),value=fakeSharedWorker('network_live_owned');
 const pending=(service as any).pendingNetworkCleanup as Map<string,unknown>,pool=new NetworkRuntimePool(store,()=>value.worker);(service as any).networkRuntimePool=pool;
 try{
  const lease=pool.reserve(sharedInput());await lease.start();pending.set(lease.workerId,value.worker);
  await assert.rejects(service.call('cleanup.retry',{id:lease.workerId}),/Live client leases prevent/);assert.equal(value.events.includes('stop'),false);assert.equal(pending.has(lease.workerId),true);assert.equal((await lease.snapshot()).clientAddress,lease.clientIp);
  let nativeStops=0;pending.set('network_unshared',{stop:async()=>{nativeStops++;}});
  assert.deepEqual(await service.call('cleanup.retry',{id:'network_unshared'}),{id:'network_unshared',released:true});assert.equal(nativeStops,1);assert.equal(pending.has('network_unshared'),false);
  await lease.close();pending.delete(lease.workerId);
 }finally{await service.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('continuous listener succession retains only unconfirmed ancestors and releases confirmed generations',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-generation-retention-')),store=new Store(root);await store.init();const workers:ReturnType<typeof fakeSharedWorker>[]=[],gates:(()=>void)[]=[];
 const pool=new NetworkRuntimePool(store,()=>{const value=fakeSharedWorker('generation-'+workers.length);workers.push(value);return value.worker;});
 try{
  let current=pool.reserve(sharedInput());await current.start();
  for(let generation=1;generation<=8;generation++){
   const entered=deferred(),gate=deferred();gates.push(()=>gate.resolve());const worker=workers.at(-1)!.worker;worker.stop=async()=>{entered.resolve();await gate.promise;};
   const closing=current.close();await entered.promise;const successor=pool.reserve(sharedInput(undefined,'generation-'+generation)),starting=successor.start();
   const entry=(pool as any).entries.get('192.168.1.9:8899');assert.equal(entry.predecessor.service.id,current.workerId);assert.equal((pool as any).owners.size,2);
   gate.resolve();await closing;await starting;assert.equal(entry.predecessor,undefined);assert.equal((pool as any).owners.size,1);assert.equal((pool as any).entries.size,1);current=successor;
  }
  await current.close();assert.equal((pool as any).owners.size,0);assert.equal((pool as any).entries.size,0);
 }finally{for(const release of gates)release();await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('shared lease close serializes in-flight scoping and rejects reuse until release is proved',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-scope-race-')),store=new Store(root);await store.init();const value=fakeSharedWorker('scope-worker'),scopeEntered=deferred(),scopeGate=deferred(),original=value.worker.scope;
 value.worker.scope=async(client:string,scene:string)=>{if(scene){scopeEntered.resolve();await scopeGate.promise;}return original(client,scene);};
 const pool=new NetworkRuntimePool(store,()=>value.worker);
 try{
  const lease=pool.reserve(sharedInput()),starting=lease.start();void starting.catch(()=>{});await scopeEntered.promise;
  const closing=lease.close();assert.equal(lease.close(),closing);assert.throws(()=>pool.reserve(sharedInput()),/already owned/);assert.equal(value.events.includes('stop'),false);
  scopeGate.resolve();await assert.rejects(starting,/closed during client scoping/);await closing;assert.equal(value.scopes.size,0);assert.equal(value.events.filter(event=>event==='stop').length,1);await lease.close();
 }finally{scopeGate.resolve();await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('closing during asynchronous address discovery cannot publish a late usable route',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-address-close-')),store=new Store(root);await store.init();const value=fakeSharedWorker('address-close'),entered=deferred(),address=deferred<string>();
 value.worker.connectionProxy=async()=>{entered.resolve();return address.promise;};const pool=new NetworkRuntimePool(store,()=>value.worker),lease=pool.reserve(sharedInput());
 try{
  const starting=lease.start();await entered.promise;const closing=lease.close();address.resolve('192.168.1.9:8899');
  await assert.rejects(starting,/closed during address discovery/);await closing;assert.ok(value.events.includes('stop'));assert.equal(value.worker.info,undefined);
 }finally{await lease.close();await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('failed scope acknowledgement and release retain ownership without stopping a live peer',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-unknown-scope-')),store=new Store(root);await store.init();const value=fakeSharedWorker('unknown-scope-worker'),original=value.worker.scope;let rejectScope=true,rejectRelease=true;
 value.worker.scope=async(client:string,scene:string)=>{if(client==='192.168.1.13'){if(scene&&rejectScope){await original(client,scene);rejectScope=false;throw Error('scope acknowledgement lost');}if(!scene&&rejectRelease){rejectRelease=false;throw Error('scope release failed');}}return original(client,scene);};
 const pool=new NetworkRuntimePool(store,()=>value.worker);
 try{
  const android=pool.reserve(sharedInput()),ios=pool.reserve(sharedInput('192.168.1.7'));await ios.start();await assert.rejects(android.start(),/acknowledgement lost/);
  await assert.rejects(android.close(),/release failed/);assert.throws(()=>pool.reserve(sharedInput()),/already owned/);assert.equal(value.events.includes('stop'),false);
  await android.close();assert.equal(value.scopes.has('192.168.1.13'),false);assert.equal(value.events.includes('stop'),false);
  const replacement=pool.reserve(sharedInput());await replacement.start();await replacement.close();await ios.close();assert.equal(value.events.filter(event=>event==='stop').length,1);
 }finally{await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('a sole busy client releases its authenticated session before infrastructure closes',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-busy-final-')),store=new Store(root);await store.init();const value=fakeSharedWorker('busy-final'),original=value.worker.scope;let releases=0;
 value.worker.scope=async(client:string,scene:string)=>{if(!scene)releases++;return original(client,scene);};
 const pool=new NetworkRuntimePool(store,()=>value.worker);
 try{const lease=pool.reserve(sharedInput());await lease.start();await lease.close();assert.equal(releases,1);assert.equal(value.events.filter(event=>event==='stop').length,1);assert.equal(value.scopes.size,0);await lease.close();}
 finally{await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('shared activation is immutable and failed activation stays owned until all clients clean up',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-activation-')),store=new Store(root);await store.init();const workers:ReturnType<typeof fakeSharedWorker>[]=[];let seen:any;
 const pool=new NetworkRuntimePool(store,()=>{const value=fakeSharedWorker('activation-'+workers.length);if(!workers.length)value.worker.activate=async(scene:any)=>{seen=scene;throw Error('activation rejected');};workers.push(value);return value.worker;});
 try{
  const input=sharedInput(),first=pool.reserve(input),peer=pool.reserve(sharedInput('192.168.1.7'));input.scenario.strictHosts.push('mutated.invalid');input.scenario.id='mutated-id';
  await assert.rejects(first.start(),/activation rejected/);await assert.rejects(peer.start(),/activation rejected/);assert.equal(seen.id,'same-mock');assert.deepEqual(seen.strictHosts,[]);
  const independent=pool.reserve(sharedInput('192.168.1.8'));await independent.close();await first.close();assert.equal(workers[0]!.events.includes('stop'),false);await peer.close();
  const fresh=pool.reserve(sharedInput());await fresh.start();assert.notEqual(first.workerId,fresh.workerId);await fresh.close();
 }finally{await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('every shared client proves Scenario materialization before it can join a running listener',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-scene-integrity-')),store=new Store(root);await store.init();const value=fakeSharedWorker('scene-integrity'),pool=new NetworkRuntimePool(store,()=>value.worker);
 try{
  const first=pool.reserve(sharedInput());await first.start();const tampered=sharedInput('192.168.1.7');tampered.scenario.hash='0'.repeat(64);
  assert.throws(()=>pool.reserve(tampered),/content changed after materialization/);
  const peer=pool.reserve(sharedInput('192.168.1.7'));await peer.start();await peer.close();await first.close();
 }finally{await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('pool-wide shutdown fences a queued successor before any new worker dispatch',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-pool-close-')),store=new Store(root);await store.init();const workers:ReturnType<typeof fakeSharedWorker>[]=[];
 const stopEntered=deferred(),stopGate=deferred(),pool=new NetworkRuntimePool(store,()=>{const value=fakeSharedWorker('worker-'+workers.length);workers.push(value);return value.worker;});
 try{
  const first=pool.reserve(sharedInput());await first.start();workers[0]!.worker.stop=async()=>{stopEntered.resolve();await stopGate.promise;};
  const firstClosing=first.close();await stopEntered.promise;const next=pool.reserve(sharedInput(undefined,'next-scene')),starting=next.start();void starting.catch(()=>{});await new Promise(resolve=>setImmediate(resolve));
  const closing=pool.close();stopGate.resolve();await firstClosing;await assert.rejects(starting,/closed before startup|already closing|session is closing/);await closing;
  assert.equal(workers[1]!.events.includes('activate'),false);assert.throws(()=>pool.reserve(sharedInput()),/shutting down/);
 }finally{stopGate.resolve();await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('scoped snapshots reject nested evidence from another peer before it can be archived',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-invalid-snapshot-')),store=new Store(root);await store.init();const value=fakeSharedWorker('invalid-snapshot');
 value.worker.snapshot=async(client:string)=>({clientAddress:client,scenarioId:'same-mock',flows:[{clientAddress:'192.168.1.7',scenarioId:'same-mock'}],inflight:0,droppedFlows:0,observedRequestsComplete:true});
 const pool=new NetworkRuntimePool(store,()=>value.worker);
 try{const lease=pool.reserve(sharedInput());await assert.rejects(lease.snapshot(),/acknowledged window/);await lease.close();}finally{await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('shared traffic start persistence and event failures release reservations and concurrent starts share ownership',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-provider-lifecycle-')),store=new Store(root);await store.init();const previous=process.env.VILOX_SHARED_TEST_TOKEN;process.env.VILOX_SHARED_TEST_TOKEN='t'.repeat(32);const workers:ReturnType<typeof fakeSharedWorker>[]=[];
 const pool=new NetworkRuntimePool(store,()=>{const value=fakeSharedWorker('provider-'+workers.length);workers.push(value);return value.worker;});
 const make=()=>{const input=sharedInput();input.project.networkRoute.tokenEnv='VILOX_SHARED_TEST_TOKEN';return new GoTrafficProvider(store,input.attemptId,{id:input.deviceId,name:'Device',platform:'ios',kind:'physical',status:'device'} as any,{} as any,input.project,input.scenario,pool);};
 const put=store.put.bind(store),event=store.event.bind(store);
 try{
  store.put=async(kind,key,value,immutable)=>{if(kind==='traffic-cleanup')throw Error('cleanup intent unavailable');return put(kind,key,value,immutable);};
  const failedIntent=make();await assert.rejects(failedIntent.start(),/intent unavailable/);await failedIntent.close();assert.equal(workers[0]!.events.includes('activate'),false);
  store.put=put;store.event=async()=>{throw Error('event persistence unavailable');};const failedEvent=make();await assert.rejects(failedEvent.start(),/event persistence unavailable/);await failedEvent.close();assert.equal(workers[1]!.scopes.size,0);
  store.event=event;const provider=make();await Promise.all([provider.start(),provider.start()]);assert.equal(workers.length,3);assert.equal(workers[2]!.events.filter(value=>value==='activate').length,1);await Promise.all([provider.close(),provider.close()]);assert.equal(workers[2]!.events.filter(value=>value==='stop').length,1);
  await assert.rejects(provider.start(),/closing or closed/);
 }finally{store.put=put;store.event=event;if(previous===undefined)delete process.env.VILOX_SHARED_TEST_TOKEN;else process.env.VILOX_SHARED_TEST_TOKEN=previous;await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('one immutable LAN mock runtime isolates concurrent devices by registered client IP',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-shared-')),store=new Store(root);await store.init();let activations=0,stops=0;
 const value=fakeSharedWorker('shared-fixture'),worker=value.worker,scopes=value.scopes;worker.snapshot=async(clientIp:string)=>({clientAddress:clientIp,scenarioId:scopes.get(clientIp),flows:[{id:clientIp,scenarioId:scopes.get(clientIp),method:'GET',url:'https://fixture.invalid',startedAt:new Date().toISOString(),status:200,complete:true,clientAddress:clientIp}],inflight:0,droppedFlows:0,observedRequestsComplete:true});const originalStop=worker.stop;worker.stop=async()=>{stops++;await originalStop();};const originalStart=worker.start;worker.start=async()=>{activations++;return originalStart();};
 const pool=new NetworkRuntimePool(store,()=>worker),base={id:'project',name:'Project',appId:'dev.example',platform:'android',fixtureRoots:[],secretEnv:{},caseMaxActions:40,caseTimeoutMs:600000,updatedAt:new Date().toISOString(),networkRoute:{mode:'app-proxy',host:'192.168.1.9',port:8899,tokenEnv:'TOKEN'}} as any;
 const scenario=createScenario('project','Same Mock',[]),token='t'.repeat(32);scenario.id='same-mock';
 try{
  const android=pool.reserve({attemptId:'android-run',deviceId:'android',project:{...base,networkRoute:{...base.networkRoute,clientIp:'192.168.1.13'}},scenario,token});
  const ios=pool.reserve({attemptId:'ios-run',deviceId:'ios',project:{...base,platform:'ios',networkRoute:{...base.networkRoute,clientIp:'192.168.1.7'}},scenario,token});
  const [a,i]=await Promise.all([android.start(),ios.start()]);assert.equal(a.proxy,i.proxy);assert.equal(activations,1);
  assert.equal((await android.snapshot()).flows[0]!.clientAddress,'192.168.1.13');assert.equal((await ios.snapshot()).flows[0]!.clientAddress,'192.168.1.7');
  assert.throws(()=>pool.reserve({attemptId:'duplicate',deviceId:'other',project:{...base,networkRoute:{...base.networkRoute,clientIp:'192.168.1.13'}},scenario,token}),/already owned/);
  const different=pool.reserve({attemptId:'different',deviceId:'other',project:{...base,networkRoute:{...base.networkRoute,port:8899,clientIp:'192.168.1.8'}},scenario:createScenario('project','Different Mock',[],[],[],['different.invalid']),token});await different.start();await different.close();
  await android.close();assert.equal(scopes.has('192.168.1.13'),false);assert.equal(stops,0);await ios.close();assert.equal(stops,1);
 }finally{await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('shared LAN snapshots archive only the selected device flows under its own attempt',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-scope-archive-')),store=new Store(root);await store.init();const previous=process.env.VILOX_SHARED_TEST_TOKEN;process.env.VILOX_SHARED_TEST_TOKEN='t'.repeat(32);
 const value=fakeSharedWorker('shared-archive'),worker=value.worker,scopes=value.scopes;worker.snapshot=async(client:string)=>({clientAddress:client,scenarioId:scopes.get(client),flows:[{id:'a'.repeat(24),scenarioId:scopes.get(client),method:'GET',url:'https://fixture.invalid',startedAt:new Date().toISOString(),status:200,complete:true,clientAddress:client}],inflight:0,droppedFlows:0,observedRequestsComplete:true});
 const pool=new NetworkRuntimePool(store,()=>worker),project:any={id:'project',name:'Project',appId:'dev.example',platform:'ios',fixtureRoots:[],secretEnv:{},caseMaxActions:40,caseTimeoutMs:600000,updatedAt:new Date().toISOString(),networkRoute:{mode:'app-proxy',host:'192.168.1.9',port:8899,tokenEnv:'VILOX_SHARED_TEST_TOKEN',clientIp:'192.168.1.7'}},scenario=createScenario('project','Mock',[]);scenario.id='ios-mock';
 const provider=new GoTrafficProvider(store,'attempt-ios',{id:'ios',name:'iPhone',platform:'ios',kind:'physical',status:'device'} as any,{} as any,project,scenario,pool);
 try{await provider.start();const snapshot=await provider.snapshot();assert.equal(snapshot.flows.length,1);const archived=JSON.parse(await readFile(store.file('artifacts','attempt-ios','network','flow_'+ 'a'.repeat(24)+'.json'),'utf8'));assert.equal(archived.clientAddress,'192.168.1.7');assert.equal(archived.scenarioId,'ios-mock');await provider.close();}
 finally{if(previous===undefined)delete process.env.VILOX_SHARED_TEST_TOKEN;else process.env.VILOX_SHARED_TEST_TOKEN=previous;await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

// A real local process implementing the protected channel; Go's parent EOF and
// binary protocol are independently exercised by its process lifecycle tests.
const fixture=String.raw`
import {createServer} from 'node:http';import {writeFileSync} from 'node:fs';import {createHash} from 'node:crypto';
const workerId=process.env.VILOX_NETWORK_WORKER_ID,token=process.env.VILOX_NETWORK_TOKEN,record={workerId,ownerPid:Number(process.env.VILOX_NETWORK_OWNER_PID),pid:process.pid,tokenHash:createHash('sha256').update(token).digest('hex'),state:'starting'};
const save=()=>writeFileSync(process.env.VILOX_NETWORK_LIFECYCLE,JSON.stringify(record),{mode:0o600});save();
const server=createServer((req,res)=>{res.setHeader('content-type','application/json');if(req.headers.authorization!=='Bearer '+token){res.writeHead(401);res.end('{}');return;}if(req.url==='/shutdown'){res.end(JSON.stringify({workerId}));server.close(()=>{record.state='closed';save();process.exit(0);});}else res.end('{}');});
server.listen(0,'127.0.0.1',()=>{record.admin='127.0.0.1:'+server.address().port;record.proxy='127.0.0.1:44000';record.state='running';save();console.log(JSON.stringify({...record,ca:'fixture'}));});
`;

test('cancelled schema preparation waits for dispatched ownership to settle and never spawns after cancellation',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-schema-cancel-')),store=new Store(root);await store.init();const entered=deferred(),gate=deferred(),controller=new AbortController();let worker:NetworkWorker|undefined,spawned=false,settled=false;
 const put=store.put.bind(store);store.put=async(kind,key,value,immutable)=>{if(kind==='native-processes'&&(value as any).state==='starting'&&!(value as any).pid){entered.resolve();await gate.promise;}return put(kind,key,value,immutable);};
 try{
  const project=sharedInput().project;project.schemaPath='/configured/probe.proto';
  const freezing=freezeNetworkSchema(store,project,runId=>worker=new NetworkWorker(store,runId,{binary:process.execPath,args:['--input-type=module','-e',fixture],upstreamEnv:async()=>({}),spawn:(binary,args,options)=>{spawned=true;return spawn(binary,args,options);}}),controller.signal);
  void freezing.then(()=>{settled=true;},()=>{settled=true;});await entered.promise;controller.abort(Error('schema preparation cancelled'));await new Promise(resolve=>setImmediate(resolve));assert.equal(settled,false);gate.resolve();
  await assert.rejects(freezing,/schema preparation cancelled/);assert.equal(spawned,false);assert.equal((await store.get<any>('network-workers',worker!.id)).state,'closed');
  await access(store.file('artifacts',worker!.runId!,'schema-intent.json'));await assert.rejects(access(store.file('artifacts',worker!.runId!,'compiled.pb')),{code:'ENOENT'});
 }finally{gate.resolve();store.put=put;await worker?.stop();store.close();await rm(root,{recursive:true,force:true});}
});

test('schema native cleanup failure retains the factory owner and durable evidence for explicit retry',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-schema-cleanup-')),store=new Store(root);await store.init();const put=store.put.bind(store);let retained:NetworkWorker|undefined,worker:NetworkWorker|undefined,failClose=true;
 store.put=async(kind,key,value,immutable)=>{if(kind==='native-processes'&&(value as any).state==='closed'&&failClose){failClose=false;throw Error('native close receipt unavailable');}return put(kind,key,value,immutable);};
 try{
  const {source}=await schemaSources(root),project=sharedInput().project;project.schemaPath=source;
  await assert.rejects(freezeNetworkSchema(store,project,runId=>worker=new NetworkWorker(store,runId,{upstreamEnv:async()=>({}),onCleanupFailure:owner=>{retained=owner;},onClosed:()=>{retained=undefined;}})),/owned cleanup remains pending/);
  assert.equal(retained,worker);await access(store.file('artifacts',worker!.runId!,'schema-intent.json'));await access(store.file('artifacts',worker!.runId!,'compiled.pb'));await access(store.file('artifacts',worker!.runId!,'schema.pb'));
  await retained!.stop();assert.equal(retained,undefined);const native=await store.get<any>('native-processes',worker!.id+'_network');assert.equal(native.state,'closed');assert.equal(processExited(native.pid),true);
 }finally{store.put=put;await worker?.stop();store.close();await rm(root,{recursive:true,force:true});}
});

test('real single-use NetworkWorkers hand off a queued shared listener without restarting a stopping owner',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-real-handoff-')),store=new Store(root);await store.init();const workers:NetworkWorker[]=[],stopping=deferred(),allowClose=deferred();
 const pool=new NetworkRuntimePool(store,(runId,options)=>{const worker=new NetworkWorker(store,runId,{...options,upstreamEnv:async()=>({})});if(!workers.length){const stop=worker.stop.bind(worker);worker.stop=async()=>{stopping.resolve();await allowClose.promise;await stop();};}workers.push(worker);return worker;});
 try{
  const port=await freeProxyPort(),local=(scene='same-mock')=>{const input=sharedInput('127.0.0.1',scene);input.project.networkRoute={mode:'app-proxy',host:'0.0.0.0',port,clientIp:'127.0.0.1',allowedClients:['127.0.0.1']};return input;};const first=pool.reserve(local());await first.start();const closing=first.close();await stopping.promise;
  const next=pool.reserve(local('next-mock')),starting=next.start();await new Promise(resolve=>setImmediate(resolve));assert.equal(workers[1]!.info,undefined);
  allowClose.resolve();await closing;await starting;assert.equal((await store.get<any>('network-workers',workers[0]!.id)).state,'closed');assert.equal((await store.get<any>('network-workers',workers[1]!.id)).state,'running');
  await next.close();for(const worker of workers){const native=await store.get<any>('native-processes',worker.id+'_network');assert.equal(native.state,'closed');assert.equal(processExited(native.pid),true);}
 }finally{allowClose.resolve();await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('network startup is fenced by durable intent and stop confirms the shared native process close',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-start-')),store=new Store(root);await store.init();let worker:NetworkWorker|undefined,spawned=false;
 try{
  const original=store.put.bind(store);let allow!:()=>void,entered!:()=>void;const gate=new Promise<void>(resolve=>allow=resolve),writing=new Promise<void>(resolve=>entered=resolve);
  store.put=async(kind,key,value,immutable)=>{if(kind==='native-processes'&&(value as any).state==='starting'&&!(value as any).pid){entered();await gate;}return original(kind,key,value,immutable);};
  worker=new NetworkWorker(store,'operation_start',{binary:process.execPath,args:['--input-type=module','-e',fixture],upstreamEnv:async()=>({}),spawn:(binary,args,options)=>{spawned=true;return spawn(binary,args,options);}});
  const starting=worker.start();await writing;assert.equal(spawned,false);assert.equal((await store.get<any>('network-workers',worker.id)).state,'starting');allow();await starting;
  await assert.rejects(NetworkWorker.restoreAbandoned(store,worker.id,process.pid),/still live/);
  let failCloseWrite=true;store.put=async(kind,key,value,immutable)=>{if(kind==='native-processes'&&(value as any).state==='closed'&&failCloseWrite){failCloseWrite=false;throw Error('Close receipt persistence unavailable');}return original(kind,key,value,immutable);};
  await assert.rejects(worker.stop(),/receipt persistence unavailable/);await worker.stop();const native=await store.get<any>('native-processes',worker.id+'_network');assert.equal(native.state,'closed');assert.equal(processExited(native.pid),true);assert.equal((await store.get<any>('network-workers',worker.id)).state,'closed');await worker.stop();
  let openGate!:()=>void,atIntent!:()=>void;const intentGate=new Promise<void>(resolve=>openGate=resolve),intentEntered=new Promise<void>(resolve=>atIntent=resolve);spawned=false;
  store.put=async(kind,key,value,immutable)=>{if(kind==='native-processes'&&(value as any).state==='starting'&&!(value as any).pid){atIntent();await intentGate;}return original(kind,key,value,immutable);};
  worker=new NetworkWorker(store,'operation_cancel',{binary:process.execPath,args:['--input-type=module','-e',fixture],upstreamEnv:async()=>({}),spawn:(binary,args,options)=>{spawned=true;return spawn(binary,args,options);}});
  const cancelled=worker.start();void cancelled.catch(()=>{});await intentEntered;const stopped=worker.stop();openGate();await assert.rejects(cancelled,/cancelled/);await stopped;assert.equal(spawned,false);assert.equal((await store.get<any>('network-workers',worker.id)).state,'closed');
 }finally{await worker?.stop();store.close();await rm(root,{recursive:true,force:true});}
});

test('cold recovery authenticates the abandoned network worker and proves exit without signalling saved PIDs',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-network-cold-')),store=new Store(root);await store.init();let host:ReturnType<typeof spawn>|undefined,workerId:string|undefined,orphanPid:number|undefined,savedReceipt:string|undefined;
 try{
  const source=`import {Store} from ${JSON.stringify(pathToFileURL(path.resolve('dist/store.js')).href)};import {NetworkWorker} from ${JSON.stringify(pathToFileURL(path.resolve('dist/network.js')).href)};const store=new Store(${JSON.stringify(root)});await store.init();const worker=new NetworkWorker(store,'operation_cold',{binary:process.execPath,args:['--input-type=module','-e',${JSON.stringify(fixture)}],upstreamEnv:async()=>({})});await worker.start();console.log(JSON.stringify({id:worker.id,pid:(await store.get('native-processes',worker.id+'_network')).pid}));setInterval(()=>{},1000);`;
  host=spawn(process.execPath,['--input-type=module','-e',source],{stdio:['ignore','pipe','pipe']});let errors='';host.stderr!.on('data',chunk=>{errors+=chunk;});
  const line=await new Promise<string>((resolve,reject)=>{const timer=setTimeout(()=>reject(Error('Host readiness timeout: '+errors)),10000);host!.stdout!.once('data',chunk=>{clearTimeout(timer);resolve(String(chunk));});host!.once('error',reject);host!.once('exit',code=>{clearTimeout(timer);reject(Error('Host exited '+code+': '+errors));});});
  const ready=JSON.parse(line);workerId=ready.id;orphanPid=ready.pid;const ended=once(host,'close');host.kill('SIGKILL');await ended;assert.equal(processExited(orphanPid!),false);
  const pending=await recoveryStatus(store);assert.equal(pending.networks[0]!.canRecover,true);assert.equal(JSON.stringify(pending).includes('token'),false);assert.equal(pending.networks[0]!.deviceId,undefined);
  const receiptPath=store.file('network-workers',workerId!+'.json'),receipt=await readFile(receiptPath,'utf8');savedReceipt=receipt;await writeFile(receiptPath,JSON.stringify({...JSON.parse(receipt),tokenHash:'0'.repeat(64)}),{mode:0o600});
  await assert.rejects(recoverNetwork(store,workerId!));assert.equal(processExited(orphanPid!),false,'Invalid ownership proof cannot stop the worker');await writeFile(receiptPath,receipt,{mode:0o600});
  const result=await recoverNetwork(store,workerId!);assert.equal(result.released,true);assert.equal(processExited(orphanPid!),true);assert.deepEqual((await recoveryStatus(store)).networks,[]);assert.equal((await store.get<any>('native-processes',workerId+'_network')).state,'closed');
 }finally{
  if(host&&host.exitCode===null&&host.signalCode===null){const exited=once(host,'close');host.kill('SIGKILL');await exited;}
  if(workerId&&savedReceipt)await writeFile(store.file('network-workers',workerId+'.json'),savedReceipt,{mode:0o600});
  if(workerId&&orphanPid&&!processExited(orphanPid)){try{await NetworkWorker.restoreAbandoned(store,workerId,host!.pid!);}catch{}}
  store.close();await rm(root,{recursive:true,force:true});
 }
});
