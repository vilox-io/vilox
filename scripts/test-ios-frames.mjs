import path from 'node:path';
import os from 'node:os';
import assert from 'node:assert/strict';
import {createConnection} from 'node:net';
import {mkdtemp,writeFile} from 'node:fs/promises';
import {setTimeout as pause} from 'node:timers/promises';
import {parseArgs} from 'node:util';
import {LocalDeviceAllocator,DeviceSession} from '../packages/device/dist/integration.js';
import {IosDriver,startWda} from '../packages/device/dist/ios-wda.js';
import {Store} from '../dist/store.js';
import {runtimeIdentity} from '../dist/runtime-identity.js';

const {values}=parseArgs({options:{device:{type:'string'},'app-id':{type:'string'},output:{type:'string'},rounds:{type:'string'}}});
if(!values.device||!values['app-id']||!values.output)throw new Error('Usage: npm run test:ios-frames -- --device SIMULATOR_UDID --app-id DEMO_APP --output evidence.json [--rounds 3]');
const rounds=Number(values.rounds??3);if(!Number.isSafeInteger(rounds)||rounds<1||rounds>10)throw new Error('--rounds must be from 1 to 10');
process.env.VILOX_IOS_WDA_ROOT??=path.resolve('bin/ios-wda');
const buildId=await runtimeIdentity(),base=new LocalDeviceAllocator(),device=(await base.list()).find(d=>d.id===values.device);
assert.equal(device?.kind,'simulator');assert.equal(device?.status,'device');
const results=[];
for(let round=1;round<=rounds;round++){
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-verified-stream-')),store=new Store(root);await store.init();
 let transport,socket,phase='prepare',failure;
 const owner=await DeviceSession.acquire({list:()=>base.list(),acquire:(...args)=>base.acquire(...args),open:(selected,ownership)=>new IosDriver(selected,async()=>{transport=await startWda(selected,ownership);return transport;},ownership)},store,device);
 const result={round,root};
 try{
  await owner.trackedDriver.prepare();
  for(const [name,headers] of [['missing',{}],['wrong',{'X-Vilox-Token':'wrong-session-token'}]]){
   phase=name;const response=await fetch(transport.frameUrl,{headers,signal:AbortSignal.timeout(3000)}),bytes=(await response.arrayBuffer()).byteLength;
   assert.equal(response.status,401);assert.equal(bytes,0);result[name]={status:response.status,bytes};
  }
  phase='fragmented-header';socket=createConnection({host:'127.0.0.1',port:Number(new URL(transport.frameUrl).port)});
  let received=Buffer.alloc(0),resolveImage,rejectImage;
  const picture=new Promise((resolve,reject)=>{resolveImage=resolve;rejectImage=reject;});void picture.catch(()=>{});
  socket.on('data',chunk=>{received=Buffer.concat([received,chunk]);if(received.includes(Buffer.from([255,216])))resolveImage();});
  socket.on('error',rejectImage);socket.on('end',()=>rejectImage(new Error('Stream ended before JPEG')));
  await new Promise(resolve=>socket.once('connect',resolve));socket.write('GET / HTTP/1.1\r\nHost: localhost\r\nX-Vilox-');
  await pause(100);assert.equal(received.length,0);socket.write('Token: '+transport.token+'\r\n\r\n');
  const timer=setTimeout(()=>rejectImage(new Error('Authenticated stream did not send a frame')),3000);
  try{await picture;}finally{clearTimeout(timer);socket.destroy();}result.fragmentedHeader={beforeAuthenticationBytes:0,authenticatedFrame:true};
  phase='frames';await owner.trackedDriver.launch(values['app-id']);
  const source=await owner.trackedDriver.openFrameSource(),frames=[source.latest()];
  while(frames.length<3)frames.push(await source.next({timeoutMs:2000}));
  result.frames=frames.map(f=>({sequence:f.sequence,bytes:f.bytes.length,mimeType:f.mimeType}));await source.close();
  phase='close';await owner.close();result.cleanup='complete';result.pendingWork=owner.pendingWork;
 }catch(error){failure=error;result.failure={phase,message:error.message};}
 finally{
  socket?.destroy();
  try{await owner.close();}catch(error){result.finalCleanupError=error.message;failure??=error;}
  result.nativeProcesses=(await store.list('native-processes')).map(p=>({role:p.role,state:p.state}));
  store.close();results.push(result);
  await writeFile(path.resolve(values.output),JSON.stringify({buildId,deviceId:device.id,kind:device.kind,appId:values['app-id'],results},null,2));
  if(!result.nativeProcesses.every(p=>p.state==='closed'))failure??=new Error('Native process cleanup is incomplete; evidence retained in '+root);
 }
 console.log(JSON.stringify(result));
 if(failure)throw failure;
}
