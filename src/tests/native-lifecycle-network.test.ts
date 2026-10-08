import test from 'node:test';
import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {once} from 'node:events';
import {mkdtemp,rm,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {pathToFileURL} from 'node:url';
import {NetworkWorker} from '../network.js';
import {Store} from '../store.js';
import {recoveryStatus,recoverNetwork} from '../recovery.js';
import {processExited} from '@vela/device/integration';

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
