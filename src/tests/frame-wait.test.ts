import assert from 'node:assert/strict';
import test from 'node:test';
import {FrameWaitTimeoutError,FrameSourcePool,MjpegFrameSource,SnapshotFrameSource,LocalDriverOwnership,type Driver,type DeviceLeaseStore} from '@vilox/device/integration';
import {AndroidVideoFrameSource} from '../../packages/device/dist/android-capture.js';
import {HarmonyScreenSource} from '../../packages/device/dist/harmony-screen.js';
import {captureTimeline} from '../../packages/wright/dist/timeline.js';
import {operationError} from '../errors.js';

const device={id:'frame-wait-fixture',platform:'android' as const,kind:'simulator' as const,status:'device',name:'Frame wait fixture'};
const png=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aZxkAAAAASUVORK5CYII=','base64');
const frame={sequence:1,receivedAt:new Date().toISOString(),mimeType:'image/png' as const,bytes:png};

await test('Android passive frame waits keep sequence and pixels, then receive a new frame on the same source',async()=>{
 // Exercise the actual source state machine without starting a native process.
 const source:any=Reflect.construct(AndroidVideoFrameSource,[device.id,{close:async()=>{}}]);
 try{
  source.publish(png);const first=await source.next({afterSequence:0});
  await assert.rejects(source.next({afterSequence:1,timeoutMs:20}),FrameWaitTimeoutError);
  assert.equal(source.latest(),first);
  const next=source.next({afterSequence:1,timeoutMs:100});source.publish(png);assert.equal((await next).sequence,2);
  const failure=source.next({afterSequence:2});source.fail(new Error('native transport ended'));
  await assert.rejects(failure,/native transport ended/);assert.equal(source.latest(),undefined);
 }finally{await source.close();}
});

await test('MJPEG waiting neither reconnects nor returns cached pixels; abort and producer failure stay failures',async()=>{
 let controller!:ReadableStreamDefaultController<Uint8Array>,connections=0;
 const body=new ReadableStream<Uint8Array>({start(value){controller=value;}});
 const source=new MjpegFrameSource(device.id,'http://127.0.0.1:9100','unit-token',{fetch:async()=>{connections++;return new Response(body,{headers:{'content-type':'multipart/x-mixed-replace'}});}});
 const publish=()=>controller.enqueue(Buffer.concat([Buffer.from('--Frame\r\nContent-Length: 5\r\n\r\n'),Buffer.from([255,216,1,255,217])]));
 try{
  const first=source.next();publish();assert.equal((await first).sequence,1);
  for(let n=0;n<2;n++)await assert.rejects(source.next({afterSequence:1,timeoutMs:20}),(e:any)=>e instanceof FrameWaitTimeoutError&&e.diagnostic.afterSequence===1);
  assert.equal(connections,1);assert.equal(source.latest()?.sequence,1);
  const next=source.next({afterSequence:1});publish();assert.equal((await next).sequence,2);
  const abort=new AbortController(),cancelled=source.next({afterSequence:2,signal:abort.signal});abort.abort(new Error('cancelled'));
  await assert.rejects(cancelled,(e:any)=>!(e instanceof FrameWaitTimeoutError)&&e.message==='cancelled');
  const ended=source.next({afterSequence:2});controller.close();await assert.rejects(ended,/stream failed/);
  assert.equal(source.latest(),undefined);assert.equal(connections,1);
 }finally{await source.close();}
});

await test('Harmony passive waits are typed but a dispatched fresh capture deadline is a failure',async()=>{
 const source:any=Reflect.construct(HarmonyScreenSource,[device.id,{}]);let sent='';
 source.socket={writable:true,destroyed:false,write:(value:string)=>{sent=value;}};
 source.publish(png,0);
 await assert.rejects(source.next({afterSequence:1,timeoutMs:20}),FrameWaitTimeoutError);
 await assert.rejects(source.captureFresh({timeoutMs:20}),(e:any)=>!(e instanceof FrameWaitTimeoutError)&&/fresh capture deadline/.test(e.message));
 assert.equal(sent,'FRESH 1\n');source.publish(png,1);assert.equal(source.latest().sequence,2);
});

await test('snapshot capture deadlines never become passive waiting',async()=>{
 const source=new SnapshotFrameSource(device.id,'snapshot',async()=>{await new Promise(resolve=>setTimeout(resolve,20));return{bytes:png,mimeType:'image/png'};});
 try{await assert.rejects(source.next({timeoutMs:5}),(e:any)=>!(e instanceof FrameWaitTimeoutError)&&/exceeded/.test(e.message));assert.equal(source.latest(),undefined);}
 finally{await source.close();}
});

await test('last frame lease retains failed physical cleanup across retries and cannot close a replacement source',async()=>{
 const pool=new FrameSourcePool();let attempts=0,fail=true,replacementCloses=0;
 const source={deviceId:device.id,source:'pooled',mode:'continuous' as const,latest:()=>frame,next:async()=>frame,close:async()=>{attempts++;if(fail)throw Error('stop proof missing');}};
 const first=await pool.open(()=>source),last=await pool.open(()=>source);
 await first.close();assert.equal(attempts,0);
 await assert.rejects(last.close(),/stop proof missing/);await assert.rejects(last.close(),/stop proof missing/);assert.equal(attempts,2);
 await assert.rejects(pool.open(()=>source),/cleanup/);fail=false;await pool.close();
 const replacement=await pool.open(()=>({...source,close:async()=>{replacementCloses++;}}));await last.close();assert.equal(replacementCloses,0);
 await replacement.close();assert.equal(replacementCloses,1);
});

await test('settled passive waits neither introduce nor clear uncertain native work',async()=>{
 const records=new Map<string,unknown>(),store={file:()=>'',put:async(kind:string,key:string,value:unknown)=>{records.set(kind+key,structuredClone(value));},get:async<T>(kind:string,key:string)=>records.get(kind+key) as T} satisfies DeviceLeaseStore;
 const ownership=new LocalDriverOwnership({store,sessionId:'frame-wait-owner',deviceId:device.id},'android');
 const source={deviceId:device.id,source:'owned',mode:'continuous' as const,latest:()=>frame,next:async()=>{throw new FrameWaitTimeoutError(device.id,'owned',1,20);},captureFresh:async()=>{throw Error('native barrier failed');},close:async()=>{}};
 const driver=ownership.bind({device,openFrameSource:async()=>source,act:async()=>{throw Error('input outcome unknown');},close:async()=>{}} as unknown as Driver),frames=await driver.openFrameSource!();
 await assert.rejects(frames.next(),FrameWaitTimeoutError);assert.equal((await store.get<any>('native-drivers','frame-wait-owner')).uncertain,false);
 await assert.rejects(driver.act({type:'back',observationId:'unit'},{} as any),/unknown/);
 await assert.rejects(frames.next(),FrameWaitTimeoutError);assert.equal((await store.get<any>('native-drivers','frame-wait-owner')).uncertain,true);
 await assert.rejects(frames.captureFresh!(),/barrier/);await driver.close?.();
});

await test('temporal evidence still fails without new frames and retains the typed deadline diagnostic',async()=>{
 let closed=0;
 const source={deviceId:device.id,source:'timeline',mode:'continuous' as const,latest:()=>frame,next:async()=>{throw new FrameWaitTimeoutError(device.id,'timeline',1,20);},close:async()=>{closed++;}};
 await assert.rejects(captureTimeline({device,openFrameSource:async()=>source} as unknown as Driver,{durationMs:20,intervalMs:10,maxFrames:3,deadline:Date.now()+2000},new AbortController().signal),FrameWaitTimeoutError);
 assert.equal(closed,1);const error=operationError(new FrameWaitTimeoutError(device.id,'timeline',1,20));assert.equal(error.code,'FRAME_WAIT_TIMEOUT');assert.equal(error.retryable,false);
});
