import assert from 'node:assert/strict';
import test from 'node:test';
import {setTimeout as pause} from 'node:timers/promises';
import {DeviceSession,FrameSourcePool,FrameWaitTimeoutError,type Driver,type DeviceLeaseStore,type DeviceFrame,type DeviceFrameSource} from '@vilox/device/integration';
import {mkdtemp,mkdir,writeFile,rm} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {SnapshotFrameSource,MjpegFrameSource,type FrameRequest} from '../../packages/device/dist/frames.js';
import {captureTimeline} from '../../packages/wright/dist/timeline.js';

const device={id:'temporal-fixture',name:'Temporal fixture',platform:'android' as const,kind:'simulator' as const,status:'device'};
const png=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aZxkAAAAASUVORK5CYII=','base64');
const deferred=()=>{let resolve!:()=>void;return{promise:new Promise<void>(yes=>{resolve=yes;}),resolve:()=>resolve()};};
const flush=()=>new Promise<void>(resolve=>setImmediate(resolve));

await test('a capped temporal window still captures a late transition and closes the source',async()=>{
 let started=0,closed=0;
 const source=new SnapshotFrameSource(device.id,'fixture',async()=>({mimeType:'image/png',bytes:Date.now()-started>=200?Buffer.concat([png,Buffer.from('late')]):png}),{onClose:()=>closed++});
 const driver={device,openFrameSource:async()=>{started=Date.now();return source;}} as unknown as Driver;
 const result=await captureTimeline(driver,{durationMs:240,intervalMs:10,maxFrames:3,deadline:Date.now()+3000},new AbortController().signal);
 assert.equal(result.frames.length,3);assert.ok(Date.parse(result.endedAt)-Date.parse(result.startedAt)>=240);
 assert.ok(result.frames.at(-1)!.bytes.includes(Buffer.from('late')));assert.equal(closed,1);
});

await test('a temporal consumer selects a buffered new frame even after another consumer reads it',async()=>{
 let stream!:ReadableStreamDefaultController<Uint8Array>,closed=0;
 const body=new ReadableStream<Uint8Array>({start(controller){stream=controller;}});
 const source=new MjpegFrameSource(device.id,'http://127.0.0.1:9100','test-only-token',{fetch:async(_url,init)=>{
  init?.signal?.addEventListener('abort',()=>stream.close(),{once:true});
  return new Response(body,{headers:{'content-type':'multipart/x-mixed-replace'}});
 },onClose:()=>closed++});
 const pool=new FrameSourcePool(),other=await pool.open(()=>source),controller=new AbortController(),selected=deferred();
 const publish=(value:number)=>stream.enqueue(Buffer.concat([Buffer.from('--Frame\r\nContent-Length: 5\r\n\r\n'),Buffer.from([255,216,value,255,217])]));
 let running:ReturnType<typeof captureTimeline>|undefined;
 try{
  const primed=other.next({afterSequence:0,timeoutMs:1000});publish(1);const first=await primed;
  const driver={device,openFrameSource:async()=>{const lease=await pool.open(()=>source);return{...lease,latest:()=>{const frame=lease.latest();selected.resolve();return frame;}};}} as unknown as Driver;
  running=captureTimeline(driver,{durationMs:100,intervalMs:50,maxFrames:2,deadline:Date.now()+3000},controller.signal);void running.catch(()=>{});
  await selected.promise;
  const received=other.next({afterSequence:first.sequence,timeoutMs:1000});publish(2);const buffered=await received,receipt=buffered.receivedAt,bytes=Buffer.from(buffered.bytes);
  const result=await running;
  assert.deepEqual(result.frames.map(frame=>frame.sequence),[first.sequence,buffered.sequence]);
  assert.equal(result.frames[0],first);assert.equal(result.frames[1],buffered);
  assert.equal(result.frames[1]!.receivedAt,receipt);assert.deepEqual(result.frames[1]!.bytes,bytes);
  assert.equal(closed,0,'Closing the temporal lease must preserve the other consumer');
  await other.close();assert.equal(closed,1);
 }finally{controller.abort(Error('Temporal fixture complete'));await running?.catch(()=>{});await other.close();}
});

await test('a buffered terminal sample does not hide a frame source cleanup failure',async()=>{
 const selected=deferred(),cleanup=new Error('Temporal native cleanup unconfirmed');let closed=0;
 let current:DeviceFrame={sequence:1,receivedAt:new Date().toISOString(),mimeType:'image/png',bytes:png};
 const source:DeviceFrameSource={deviceId:device.id,source:'buffered-fixture',mode:'continuous',latest:()=>{selected.resolve();return current;},next:async request=>{
  const after=request?.afterSequence??current.sequence;if(current.sequence>after)return current;
  throw new FrameWaitTimeoutError(device.id,'buffered-fixture',after,request?.timeoutMs??3000);
 },close:async()=>{closed++;throw cleanup;}};
 const running=captureTimeline({device,openFrameSource:async()=>source} as unknown as Driver,{durationMs:100,intervalMs:50,maxFrames:2,deadline:Date.now()+3000},new AbortController().signal);
 const rejected=assert.rejects(running,error=>error===cleanup);
 await selected.promise;current={sequence:2,receivedAt:new Date().toISOString(),mimeType:'image/png',bytes:Buffer.concat([png,Buffer.from('new')])};
 await rejected;assert.equal(closed,1);
});

await test('frame reads and native capture barriers keep the device queue and lease until capture settles',async()=>{
 for(const method of ['next','captureFresh'] as const){
 const gate=deferred(),entered=deferred();let reads=0,released=0,closed=0;
 const source=new SnapshotFrameSource(device.id,'fixture',async()=>{entered.resolve();await gate.promise;return{bytes:png,mimeType:'image/png'};});
 const native=Object.assign(source,{captureFresh:(request?:FrameRequest)=>source.next(request)});
 const driver={device,openFrameSource:async()=>native,observe:async()=>{reads++;return{};},close:async()=>{await source.close();closed++;}} as unknown as Driver;
 const records=new Map<string,unknown>(),store={file:()=>'',put:async(kind:string,key:string,value:unknown)=>{records.set(kind+key,value);},get:async<T>(kind:string,key:string)=>records.get(kind+key) as T} satisfies DeviceLeaseStore;
 const owner=await DeviceSession.acquire({list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{released++;}},store,device);
 try{
  const frames=await owner.trackedDriver.openFrameSource!(),reading=frames[method]!();await entered.promise;
  const observation=owner.trackedDriver.observe();await flush();assert.equal(reads,0);assert.equal(owner.pendingWork,2);
  await assert.rejects(owner.close({timeoutMs:20}),/cleanup exceeded/);assert.equal(released,0);assert.equal(closed,0);
  gate.resolve();await reading;await observation;await owner.close();assert.equal(released,1);assert.equal(closed,1);
  await assert.rejects(frames[method]!(),/closed/);
 }finally{gate.resolve();await owner.close();}
 }
});

await test('an aborted queued frame request never starts another capture or returns cached pixels',async()=>{
 const gate=deferred(),entered=deferred();let captures=0;
 const source=new SnapshotFrameSource(device.id,'fixture',async()=>{captures++;entered.resolve();await gate.promise;return{bytes:png,mimeType:'image/png'};});
 try{
  const first=source.next();await entered.promise;const cancelled=new AbortController(),second=source.next({signal:cancelled.signal});
  const rejected=assert.rejects(second,/cancelled frame/);cancelled.abort(new Error('cancelled frame'));gate.resolve();await first;await rejected;assert.equal(captures,1);
  await assert.rejects(source.next({afterSequence:0,timeoutMs:0}),/timeout/);
  assert.equal((await source.next()).sequence,2);
 }finally{gate.resolve();await source.close();}
});

await test('stream disconnect invalidates retained pixels and fails the reader without reconnecting',async()=>{
 let stream!:ReadableStreamDefaultController<Uint8Array>,requests=0;
 const body=new ReadableStream<Uint8Array>({start(controller){stream=controller;}});
 const source=new MjpegFrameSource('ios-fixture','http://127.0.0.1:9100','test-only-token',{fetch:async(_url,init)=>{assert.equal(new Headers(init?.headers).get('X-Vilox-Token'),'test-only-token');requests++;return new Response(body,{headers:{'content-type':'multipart/x-mixed-replace'}});}});
 try{
  const first=source.next();stream.enqueue(Buffer.from('--Frame\r\nContent-Length: 5\r\n\r\n','ascii'));stream.enqueue(Buffer.from([255,216,1,255,217]));await first;
  const next=source.next({afterSequence:1,timeoutMs:200});const rejected=assert.rejects(next,/stream.*(ended|disconnect|failed)/i);stream.close();await rejected;
  assert.equal(source.latest(),undefined);await assert.rejects(source.next({afterSequence:0}),/stream/i);assert.equal(requests,1);
 }finally{await source.close();}
});

await test('cancelling a temporal window closes its stream without returning partial success',async()=>{
 let closed=0;const controller=new AbortController(),source=new SnapshotFrameSource(device.id,'fixture',async()=>({bytes:png,mimeType:'image/png'}),{onClose:()=>closed++});
 const driver={device,openFrameSource:async()=>source} as unknown as Driver;
 const window=captureTimeline(driver,{durationMs:1000,intervalMs:100,maxFrames:4,deadline:Date.now()+5000},controller.signal),rejected=assert.rejects(window,/cancel temporal/);
 await pause(30);controller.abort(new Error('cancel temporal'));await rejected;assert.equal(closed,1);assert.equal(source.latest(),undefined);
});

await test('WDA rejects products without the authenticated stream contract before starting native processes',async()=>{
 const {startWda,wdaAvailable}=await import('../../packages/device/dist/ios-wda.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-wda-contract-')),previous=process.env.VILOX_IOS_WDA_ROOT;
 try{
  await mkdir(path.join(root,'simulator'));await writeFile(path.join(root,'simulator','manifest.json'),JSON.stringify({backend:'vilox-vendored-wda',kind:'simulator',xctestrun:'old.xctestrun'}));
  process.env.VILOX_IOS_WDA_ROOT=root;
  assert.equal(await wdaAvailable('simulator'),false);await assert.rejects(startWda({...device,platform:'ios'}),/Rebuild.*authenticated/);
 }finally{if(previous===undefined)delete process.env.VILOX_IOS_WDA_ROOT;else process.env.VILOX_IOS_WDA_ROOT=previous;await rm(root,{recursive:true,force:true});}
});
