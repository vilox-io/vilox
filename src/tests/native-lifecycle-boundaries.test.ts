import test from 'node:test';
import {createHash} from 'node:crypto';
import assert from 'node:assert/strict';
import {mkdtemp,rm,access} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {PassThrough} from 'node:stream';
import {DeviceSession,DevicePool,OwnedNativeProcess,requireAndroidTransport,type Driver,type DeviceAllocator} from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';
import {HarmonyArtifactCapture} from '../../packages/device/dist/harmony-official.js';
import {harmonyTree} from '../../packages/device/dist/harmony.js';
import {FrameRecording} from '../../packages/device/dist/frame-recording.js';
import {Store} from '../store.js';
import {NetworkWorker} from '../network.js';
import {GoTrafficProvider} from '../traffic-provider.js';

const device:Device={id:'native-lifecycle',platform:'android',kind:'simulator',name:'Fixture',status:'device'};
test('recording cleanup retries missing evidence without repeating native finalization or immutable blobs',async t=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-recording-retry-')),store=new Store(root);await store.init();
 let encoderStops=0,sourceCloses=0,blobs=0,coverageWrites=0;
 const png=Buffer.alloc(24);Buffer.from('89504e470d0a1a0a','hex').copy(png);png.writeUInt32BE(2,16);png.writeUInt32BE(2,20);
 const frame={sequence:1,receivedAt:new Date().toISOString(),mimeType:'image/png' as const,bytes:png};
 const start=t.mock.method(OwnedNativeProcess,'start',async()=>({child:{stdin:new PassThrough(),stderr:new PassThrough(),exitCode:0},wait:async()=>true,stop:async()=>{encoderStops++;}} as unknown as OwnedNativeProcess));
 const event=store.event.bind(store),blob=store.blob.bind(store);
 store.event=async(owner,type,data)=>{if(type==='video_coverage'&&++coverageWrites===1)throw Error('Transient coverage write failure');return event(owner,type,data);};
 store.blob=async(...args)=>{blobs++;return blob(...args);};
 const recording=new FrameRecording(store,'recording_retry',async()=>({deviceId:device.id,source:'fixture',mode:'snapshot',latest:()=>frame,next:async()=>frame,close:async()=>{sourceCloses++;}}));
 try{
  await recording.start();await assert.rejects(recording.stop(),/Transient coverage write failure/);
  const result=await recording.stop();assert.equal(await recording.stop(),result);
  assert.equal(start.mock.callCount(),1);assert.equal(encoderStops,1);assert.equal(sourceCloses,1);assert.equal(blobs,1);assert.equal(coverageWrites,2);
  assert.equal(result.artifacts.filter(file=>file.endsWith('.json')).length,1);assert.equal((await store.events('recording_retry')).filter(entry=>entry.type==='video_coverage').length,1);
 }finally{start.mock.restore();store.close();await rm(root,{recursive:true,force:true});}
});

test('Harmony cleanup merges concurrent closes but retries failed native work and preserves password subtree semantics',async()=>{
 let attempts=0,release!:()=>void;const gate=new Promise<void>(resolve=>release=resolve);
 const capture=new HarmonyArtifactCapture('fixture',{shell:async()=>{attempts++;await gate;if(attempts===1)throw Error('HDC unavailable');return '';}});
 const first=capture.close(),concurrent=capture.close();assert.equal(first,concurrent);release();await assert.rejects(first,/cleanup failed/);await capture.close();await capture.close();assert.equal(attempts,2);
 const raw={attributes:{bounds:'[0,0][100,100]'},children:[{attributes:{bundleName:'dev.vilox.demo',focused:'true',bounds:'[0,0][100,100]'},children:[{attributes:{bounds:'[0,0][50,50]',password:'true',text:'parent-secret'},children:[{attributes:{bounds:'[1,1][20,20]',text:'pre-filled-secret',description:'secret-hint'}},{attributes:{bounds:'[20,1][40,20]',text:'child-says-public',password:'false'}}]},{attributes:{bounds:'[1,60][80,80]',text:'safe-label'}}]}]};
 const tree=harmonyTree(raw);assert.equal(JSON.stringify(tree).includes('secret'),false);assert.equal(JSON.stringify(tree).includes('child-says-public'),false);assert.equal(tree.elements.filter(node=>node.password).length,3);assert.ok(tree.elements.some(node=>node.text==='safe-label'));
});

test('Harmony closes a created directory after its path persistence fails without recreating it',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-harmony-path-save-')),store=new Store(root);await store.init();
 const put=store.put.bind(store);let fail=true,created=0,directory='',close:()=>Promise<void>=async()=>{};
 store.put=async(kind,key,value,immutable)=>{if(kind==='harmony-artifacts'&&(value as any).localDirectory&&(value as any).state==='open'&&fail){fail=false;throw Error('Path persistence unavailable');}return put(kind,key,value,immutable);};
 const capture=new HarmonyArtifactCapture('fixture',{
  makeTempDirectory:async prefix=>{created++;directory=await mkdtemp(prefix);return directory;},
  temporaryRoot:()=>root,
  shell:async(_serial,args)=>args[0]==='sh'?'VILOX_ARTIFACTS_ABSENT':'',
  receive:async()=>{throw Error('No capture may proceed before ownership is saved');},
 },{sessionId:'path-save',deviceId:'fixture',store,retainResource:async(_name,cleanup)=>{close=cleanup;}});
 try{
  await assert.rejects(capture.capture('json'),/Path persistence unavailable/);await access(directory);
  await close();await close();assert.equal(created,1);await assert.rejects(access(directory),{code:'ENOENT'});
  const records=await store.list<any>('harmony-artifacts');assert.equal(records.length,1);assert.equal(records[0].state,'closed');
 }finally{await capture.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('cancelled late leases remain retryable without opening native drivers',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-native-lifecycle-')),store=new Store(root);await store.init();
 try{
  let releaseCount=0,opened=0,retained:DeviceSession|undefined;const controller=new AbortController();
  const allocator:DeviceAllocator={list:async()=>[device],open:()=>{opened++;throw Error('Cancelled acquisition must not open');},acquire:async()=>{controller.abort(Error('cancelled'));return async()=>{releaseCount++;if(releaseCount===1)throw Error('release not confirmed');};}};
  const pool=new DevicePool(allocator);
  await assert.rejects(DeviceSession.acquire(pool.asAllocator(),store,device,{signal:controller.signal,onCleanupFailure:session=>{retained=session;}}),/cleanup remains pending/);
  assert.equal(opened,0);assert.equal(retained!.device.id,device.id);assert.equal(releaseCount,1);await retained!.close();assert.equal(releaseCount,2);assert.deepEqual((await store.get<any>('device-sessions',retained!.id)).resources,[]);pool.close();await pool.closeReservations();
 }finally{store.close();await rm(root,{recursive:true,force:true});}
});

test('Android operations require explicit capabilities and session ports share the root operation queue',async()=>{
 assert.throws(()=>requireAndroidTransport({device} as Driver),(error:any)=>error.code==='UNSUPPORTED_CAPABILITY');
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-platform-port-')),store=new Store(root);await store.init();
 const calls:string[]=[],driver={device,platformTransport:{platform:'android',shell:async()=>{calls.push('shell');return Buffer.from('');},adb:async()=>Buffer.from('')},close:async()=>{calls.push('close');},launch:async()=>{},observe:async()=>{throw Error('Unexpected observation');},act:async()=>{},createRecording:()=>{throw Error('Unexpected recording');}} satisfies Driver;
 let begin!:()=>void;const gate=new Promise<void>(resolve=>begin=resolve);
 const allocator:DeviceAllocator={list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{calls.push('release');}};
 try{const session=await DeviceSession.acquire(allocator,store,device),operation=session.run(async()=>{calls.push('operation');await gate;}),native=session.trackedDriver.platformTransport!.shell(['test']);await new Promise(resolve=>setImmediate(resolve));assert.deepEqual(calls,['operation']);begin();await Promise.all([operation,native]);await session.close();assert.deepEqual(calls,['operation','shell','close','release']);}finally{store.close();await rm(root,{recursive:true,force:true});}
});

test('pure network capture loads its frozen schema and profile before session activation',async t=>{
 const calls:{route:string;body:any}[]=[],root=await mkdtemp(path.join(os.tmpdir(),'vilox-capture-config-')),store=new Store(root);await store.init();
 t.mock.method(NetworkWorker.prototype,'start',async function(this:NetworkWorker){return this.info={workerId:this.id,proxy:'127.0.0.1:44000',admin:'127.0.0.1:44001',ca:'fixture'};});
 const graph=Buffer.from('owned-compiled-graph'),hash=createHash('sha256').update(graph).digest('hex');
 t.mock.method(NetworkWorker.prototype,'call',async function(this:NetworkWorker,route:string,body:any){calls.push({route,body});
  if(route==='/schema')return{hash};if(route==='/health')return{workerId:this.id,proxy:this.info!.proxy,ready:true,sessionProtocol:2,status:{schemaHash:hash}};
  if(route==='/sessions/acquire'||route==='/sessions/release')return{sessionId:body.sessionId,ownerId:body.ownerId,client:body.client,schemaHash:hash,configurationRevision:1,baselineHash:'a'.repeat(64),state:route.endsWith('acquire')?'active':'released',...(route.endsWith('release')?{restoredHash:'a'.repeat(64)}:{})};
  if(route==='/sessions/prepare')return{scenarioId:body.scene.id};if(route==='/sessions/activate')return{scenarioId:body.scenarioId,captureGeneration:1,scopeGeneration:1,configurationRevision:1};throw Error('Unexpected session request');
 });
 t.mock.method(NetworkWorker.prototype,'stop',async()=>{});
 try{
  const descriptor=await store.blob('network_schema_fixture','schema.pb',graph),project:any={id:'capture-project',name:'Capture',platform:'android',appId:'dev.vilox.demo',schemaPath:store.file(descriptor),schemaSnapshot:{hash,reference:'fixture.proto',moduleCommits:{},failedModules:{}},networkRoute:{mode:'app-proxy',host:'127.0.0.1',port:44000},profileId:'core'};
  const provider=new GoTrafficProvider(store,'capture-attempt',device,{device} as Driver,project);await provider.start();
  assert.deepEqual(calls.map(call=>call.route),['/schema','/health','/sessions/acquire','/sessions/prepare','/sessions/activate']);assert.deepEqual(calls[0]!.body,{path:project.schemaPath});assert.equal(calls[3]!.body.scene.profileId,'core');assert.deepEqual(calls[3]!.body.scene.rules,[]);await provider.close();assert.equal(calls.at(-1)!.route,'/sessions/release');
 }finally{store.close();await rm(root,{recursive:true,force:true});}
});

test('session resource journals cannot regress when asynchronous persistence overlaps registration',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-session-journal-')),store=new Store(root);await store.init();
 let open!:()=>void,entered!:()=>void;const gate=new Promise<void>(resolve=>open=resolve),writing=new Promise<void>(resolve=>entered=resolve);const put=store.put.bind(store);let writes=0,block=true;
 const driver={device,close:async()=>{},launch:async()=>{},observe:async()=>{throw Error('unused');},act:async()=>{},createRecording:()=>{throw Error('unused');}} satisfies Driver;
 const allocator:DeviceAllocator={list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{}};let session:DeviceSession|undefined;
 try{
  session=await DeviceSession.acquire(allocator,store,device);
  store.put=async(kind,key,value,immutable)=>{if(kind==='device-sessions'){writes++;if(block){block=false;entered();await gate;}}return put(kind,key,value,immutable);};
  const first=session.addCleanup('resource:first',async()=>{});await writing;const second=session.addCleanup('resource:second',async()=>{});await new Promise(resolve=>setImmediate(resolve));assert.equal(writes,1,'The second write must await the first');open();await Promise.all([first,second]);
  const saved=await store.get<any>('device-sessions',session.id);assert.deepEqual(saved.resources.map((r:any)=>r.name),['driver','resource:first','resource:second']);await session.close();
 }finally{open();await session?.close();store.close();await rm(root,{recursive:true,force:true});}
});


test('pool cancellation waits for dispatched native acquisition and retains failed unclaimed release for retry',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-pool-lifecycle-')),store=new Store(root);await store.init();
 let finish!:()=>void,entered!:()=>void,failRelease=true,releases=0,settled=false,closed=false;
 const native=new Promise<void>(resolve=>finish=resolve),started=new Promise<void>(resolve=>entered=resolve),controller=new AbortController();
 const pool=new DevicePool({list:async()=>[device],open:()=>{throw Error('No driver may open');},acquire:async()=>{entered();await native;return async()=>{releases++;if(failRelease)throw Error('Native lease release unavailable');};}});
 try{
  const reservation=pool.reserve(store,{id:device.id},{signal:controller.signal});void reservation.then(()=>{settled=true;},()=>{settled=true;});await started;controller.abort(Error('allocation cancelled'));await new Promise(resolve=>setImmediate(resolve));assert.equal(settled,false);
  pool.close();const closing=pool.closeReservations();void closing.then(()=>{closed=true;},()=>{closed=true;});await new Promise(resolve=>setImmediate(resolve));assert.equal(closed,false,'Pool close waits for the actual acquisition');
  finish();await assert.rejects(reservation,(error:any)=>error.code==='RECOVERY_REQUIRED'&&typeof error.diagnostic.reservationId==='string');await assert.rejects(closing,/reservations could not be released/);
  const pending=pool.inventory[0]!;assert.equal(pending.cleanupPending,true);assert.equal(releases,2);failRelease=false;await pool.retryCleanup(pending.sessionId);assert.equal(releases,3);assert.deepEqual(pool.inventory,[]);
 }finally{finish();failRelease=false;pool.close();await pool.closeReservations();store.close();await rm(root,{recursive:true,force:true});}
});
