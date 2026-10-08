import test from 'node:test';
import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {once} from 'node:events';
import {mkdtemp,rm,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {pathToFileURL} from 'node:url';
import {NetworkWorker} from '../network.js';
import {NetworkRuntimePool} from '../network-runtime-pool.js';
import {GoTrafficProvider} from '../traffic-provider.js';
import {Store} from '../store.js';
import {recoveryStatus,recoverNetwork} from '../recovery.js';
import {processExited} from '@vela/device/integration';

test('one immutable LAN mock runtime isolates concurrent devices by registered client IP',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-network-shared-')),store=new Store(root);await store.init();let activations=0,stops=0;
 const scopes=new Map<string,string>(),worker:any={id:'network_shared_fixture',info:undefined,activate:async()=>{activations++;worker.info={proxy:'192.168.1.9:8899'};},capture:async()=>{},scope:async(clientIp:string,scenarioId:string)=>{if(scenarioId)scopes.set(clientIp,scenarioId);else scopes.delete(clientIp);},snapshot:async(clientIp:string)=>({clientAddress:clientIp,scenarioId:scopes.get(clientIp),flows:[{id:clientIp,scenarioId:scopes.get(clientIp),method:'GET',url:'https://fixture.invalid',startedAt:new Date().toISOString(),status:200,complete:true,clientAddress:clientIp}],inflight:0,droppedFlows:0,observedRequestsComplete:true}),stop:async()=>{stops++;}};
 const pool=new NetworkRuntimePool(store,()=>worker),base={id:'project',name:'Project',appId:'dev.example',platform:'android',fixtureRoots:[],secretEnv:{},caseMaxActions:40,caseTimeoutMs:600000,updatedAt:new Date().toISOString(),networkRoute:{mode:'app-proxy',host:'192.168.1.9',port:8899,tokenEnv:'TOKEN'}} as any;
 const scenario={id:'same-mock',name:'Same Mock',projectId:'project',caseIds:[],rules:[],strictHosts:[],createdAt:new Date().toISOString()} as any,token='t'.repeat(32);
 try{
  const android=pool.reserve({attemptId:'android-run',deviceId:'android',project:{...base,networkRoute:{...base.networkRoute,clientIp:'192.168.1.13'}},scenario,token});
  const ios=pool.reserve({attemptId:'ios-run',deviceId:'ios',project:{...base,platform:'ios',networkRoute:{...base.networkRoute,clientIp:'192.168.1.7'}},scenario,token});
  const [a,i]=await Promise.all([android.start(),ios.start()]);assert.equal(a.proxy,i.proxy);assert.equal(activations,1);
  assert.equal((await android.snapshot()).flows[0]!.clientAddress,'192.168.1.13');assert.equal((await ios.snapshot()).flows[0]!.clientAddress,'192.168.1.7');
  assert.throws(()=>pool.reserve({attemptId:'duplicate',deviceId:'other',project:{...base,networkRoute:{...base.networkRoute,clientIp:'192.168.1.13'}},scenario,token}),/already owned/);
  assert.throws(()=>pool.reserve({attemptId:'different',deviceId:'other',project:{...base,networkRoute:{...base.networkRoute,port:8899,clientIp:'192.168.1.8'}},scenario:{...scenario,id:'different-mock',rules:[{id:'other'}]},token}),/different Scenario/);
  await android.close();assert.equal(scopes.has('192.168.1.13'),false);assert.equal(stops,0);await ios.close();assert.equal(stops,1);
 }finally{await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('shared LAN snapshots archive only the selected device flows under its own attempt',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-network-scope-archive-')),store=new Store(root);await store.init();const previous=process.env.VELA_SHARED_TEST_TOKEN;process.env.VELA_SHARED_TEST_TOKEN='t'.repeat(32);
 const scopes=new Map<string,string>(),worker:any={id:'network_shared_archive',info:undefined,activate:async()=>{worker.info={proxy:'192.168.1.9:8899'};},scope:async(client:string,scenario:string)=>scenario?scopes.set(client,scenario):scopes.delete(client),snapshot:async(client:string)=>({clientAddress:client,scenarioId:scopes.get(client),flows:[{id:'a'.repeat(24),scenarioId:scopes.get(client),method:'GET',url:'https://fixture.invalid',startedAt:new Date().toISOString(),status:200,complete:true,clientAddress:client}],inflight:0,droppedFlows:0,observedRequestsComplete:true}),stop:async()=>{}};
 const pool=new NetworkRuntimePool(store,()=>worker),project:any={id:'project',name:'Project',appId:'dev.example',platform:'ios',fixtureRoots:[],secretEnv:{},caseMaxActions:40,caseTimeoutMs:600000,updatedAt:new Date().toISOString(),networkRoute:{mode:'app-proxy',host:'192.168.1.9',port:8899,tokenEnv:'VELA_SHARED_TEST_TOKEN',clientIp:'192.168.1.7'}},scenario:any={id:'ios-mock',name:'Mock',projectId:'project',caseIds:[],rules:[],strictHosts:[],createdAt:new Date().toISOString()},provider=new GoTrafficProvider(store,'attempt-ios',{id:'ios',name:'iPhone',platform:'ios',kind:'physical',status:'device'} as any,{} as any,project,scenario,pool);
 try{await provider.start();const snapshot=await provider.snapshot();assert.equal(snapshot.flows.length,1);const archived=JSON.parse(await readFile(store.file('artifacts','attempt-ios','network','flow_'+ 'a'.repeat(24)+'.json'),'utf8'));assert.equal(archived.clientAddress,'192.168.1.7');assert.equal(archived.scenarioId,'ios-mock');await provider.close();}
 finally{if(previous===undefined)delete process.env.VELA_SHARED_TEST_TOKEN;else process.env.VELA_SHARED_TEST_TOKEN=previous;await pool.close();store.close();await rm(root,{recursive:true,force:true});}
});

// A real local process implementing the protected channel; Go's parent EOF and
// binary protocol are independently exercised by its process lifecycle tests.
const fixture=String.raw`
import {createServer} from 'node:http';import {writeFileSync} from 'node:fs';import {createHash} from 'node:crypto';
const workerId=process.env.VELA_NETWORK_WORKER_ID,token=process.env.VELA_NETWORK_TOKEN,record={workerId,ownerPid:Number(process.env.VELA_NETWORK_OWNER_PID),pid:process.pid,tokenHash:createHash('sha256').update(token).digest('hex'),state:'starting'};
const save=()=>writeFileSync(process.env.VELA_NETWORK_LIFECYCLE,JSON.stringify(record),{mode:0o600});save();
const server=createServer((req,res)=>{res.setHeader('content-type','application/json');if(req.headers.authorization!=='Bearer '+token){res.writeHead(401);res.end('{}');return;}if(req.url==='/shutdown'){res.end(JSON.stringify({workerId}));server.close(()=>{record.state='closed';save();process.exit(0);});}else res.end('{}');});
server.listen(0,'127.0.0.1',()=>{record.admin='127.0.0.1:'+server.address().port;record.proxy='127.0.0.1:44000';record.state='running';save();console.log(JSON.stringify({...record,ca:'fixture'}));});
`;

test('network startup is fenced by durable intent and stop confirms the shared native process close',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-network-start-')),store=new Store(root);await store.init();let worker:NetworkWorker|undefined,spawned=false;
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
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-network-cold-')),store=new Store(root);await store.init();let host:ReturnType<typeof spawn>|undefined,workerId:string|undefined,orphanPid:number|undefined,savedReceipt:string|undefined;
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
