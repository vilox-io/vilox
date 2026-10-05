import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,writeFile,rm} from 'node:fs/promises';
import {createServer} from 'node:net';
import os from 'node:os';import path from 'node:path';
import {applicationOperation,describeApplicationOperations,parseApplicationCommand,type Driver} from '@vela/device/integration';
import type {Device} from '@vela/device/protocol';

const device:Device={id:'local',platform:'android',kind:'simulator',name:'Fixture',status:'device'};
await test('native app commands share CLI/schema semantics and do not invent successful installation evidence',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-app-ops-')),calls:string[][]=[];let installed=true;
 const driver={device,shell:async(args:string[])=>{calls.push(args);return Buffer.from(installed?'package:dev.vela.demo\n':'package:android\n');},adb:async(args:string[])=>{calls.push(args);if(args[0]==='uninstall')installed=false;return Buffer.from('Success\n');}} as unknown as Driver;
 try{
  const apk=path.join(root,'Vela demo.apk');await writeFile(apk,'fixture');
  const request=parseApplicationCommand('install',apk,device.id);assert.equal(request.operation,'apps.install');
  const receipt:any=await applicationOperation(device,driver,request);assert.equal(receipt.receipt,'native-package-manager-acknowledged');assert.equal(receipt.installed,undefined);assert.deepEqual(calls[0],['install','--no-incremental','-r',apk]);
  const removed:any=await applicationOperation(device,driver,parseApplicationCommand('uninstall','dev.vela.demo',device.id));assert.equal(removed.installed,false);assert.ok(calls.some(args=>args[0]==='pm'));
  assert.throws(()=>parseApplicationCommand('uninstall','bad; shell',device.id));
 }finally{await rm(root,{recursive:true,force:true});}
});
await test('native mutation errors remain unknown and a read-only inventory has a discoverable schema',async()=>{
 const driver={device,shell:async()=>{throw new Error('transport lost');}} as unknown as Driver;
 await assert.rejects(applicationOperation(device,driver,{operation:'apps.terminate',deviceId:device.id,appId:'dev.vela.demo'}),(error:any)=>error.code==='ACTION_OUTCOME_UNKNOWN');
 const catalog=describeApplicationOperations(device),list=catalog.find(c=>c.operation==='apps.list')!;
 assert.equal(list.readOnly,true);assert.equal(list.inputSchema.type,'object');assert.equal(catalog.find(c=>c.operation==='apps.uninstall')!.readOnly,false);
});

await test('the device pool assigns distinct matching devices, queues local owners and cancels pending allocation',async()=>{
 const {DevicePool}=await import('@vela/device/integration');const second={...device,id:'second'},held=new Set<string>();
 const pool=new DevicePool({list:async()=>[device,second],open:()=>{throw Error('unused');},acquire:async(_store,id)=>{assert.equal(held.has(id),false);held.add(id);return async()=>{held.delete(id);};}});
 const store:any={file:(...parts:string[])=>path.join(os.tmpdir(),...parts)};
 try{
  const first=await pool.reserve(store,{platform:'android'}),next=await pool.reserve(store,{platform:'android'});assert.notEqual(first.device.id,next.device.id);
  const controller=new AbortController(),cancelled=pool.reserve(store,{platform:'android'},{signal:controller.signal});controller.abort(new Error('cancel queue'));await assert.rejects(cancelled,/cancel queue/);
  const queued=pool.reserve(store,{id:first.device.id});let resolved=false;void queued.then(()=>{resolved=true;});await new Promise(resolve=>setImmediate(resolve));assert.equal(resolved,false);
  await first.releaseUnclaimed();const third=await queued;assert.equal(third.device.id,first.device.id);await next.releaseUnclaimed();await third.releaseUnclaimed();assert.equal(pool.inventory.length,0);
 }finally{pool.close();await pool.closeReservations();}
});

await test('system controls distinguish native receipts, readback failures and unsupported platform surfaces',async()=>{
 const {deviceOperation,describeSystemOperations}=await import('@vela/device/integration');const calls:string[][]=[];let keyboard=true,rotation='free';
 const driver={device,shell:async(args:string[])=>{calls.push(args);if(args[0]==='dumpsys')return Buffer.from('mInputShown='+keyboard);if(args[0]==='input'){keyboard=false;return Buffer.alloc(0);}if(args[0]==='cmd'&&args[2]==='user-rotation'){if(args[3])rotation=args[3]+' '+args[4];return Buffer.from(rotation);}throw Error('unexpected');}} as unknown as Driver;
 assert.deepEqual(await deviceOperation(device,driver,{operation:'keyboard.hide',deviceId:device.id}),{visible:false,changed:true});assert.equal(calls.filter(c=>c[0]==='input').length,1);
 await deviceOperation(device,driver,{operation:'keyboard.hide',deviceId:device.id});assert.equal(calls.filter(c=>c[0]==='input').length,1);
 assert.equal((await deviceOperation(device,driver,{operation:'orientation.set',deviceId:device.id,orientation:'landscape'}) as any).policy,'lock 1');
 await assert.rejects(deviceOperation(device,driver,{operation:'clipboard.write',deviceId:device.id,text:'text'}),(error:any)=>error.code==='UNSUPPORTED_CAPABILITY');
 assert.equal(describeSystemOperations({...device,platform:'harmony'}).find(c=>c.operation==='keyboard.hide')?.availability,'unsupported');
});

await test('package inventory errors cannot become proof that an App was uninstalled',async()=>{
 const {parseHarmonyApplications}=await import('../../packages/device/dist/applications.js');
 assert.throws(()=>parseHarmonyApplications('error: permission denied'),/inventory/);assert.throws(()=>parseHarmonyApplications('ID: 100:\ncom.example\nerror'),/inventory/);
 assert.deepEqual(parseHarmonyApplications('ID: 100:\n\tdev.vela.demo\nID: 101:\n\tdev.vela.demo'),[{appId:'dev.vela.demo'}]);
 const {installedApplications}=await import('@vela/device/integration');const broken={device,shell:async()=>Buffer.from('Failure [unknown package manager state]')} as unknown as Driver;
 await assert.rejects(installedApplications(device,broken),/inventory/);
});

await test('visual target validation tolerates only sparse transient pixels',async()=>{
 const {cropPng,sameTargetRegion}=await import('@vela/device/integration'),{deflateSync,crc32}=await import('node:zlib');
 const png=(mutate?:(raw:Buffer)=>void)=>{const width=128,height=128,stride=width*4,raw=Buffer.alloc((stride+1)*height,255);for(let row=0;row<height;row++)raw[row*(stride+1)]=0;mutate?.(raw);const chunk=(name:string,data:Buffer)=>{const result=Buffer.alloc(data.length+12);result.writeUInt32BE(data.length);result.write(name,4);data.copy(result,8);result.writeUInt32BE(crc32(result.subarray(4,8+data.length)),8+data.length);return result;},header=Buffer.alloc(13);header.writeUInt32BE(width);header.writeUInt32BE(height,4);header[8]=8;header[9]=6;return Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),chunk('IHDR',header),chunk('IDAT',deflateSync(raw)),chunk('IEND',Buffer.alloc(0))]);};
 const baseline=png(),pixel=(raw:Buffer,x:number,y:number)=>1+y*(128*4+1)+x*4;
 const transient=png(raw=>{for(let y=32;y<96;y++)raw.fill(0,pixel(raw,64,y),pixel(raw,64,y)+3);});
 const changedTarget=png(raw=>{for(let y=58;y<70;y++)for(let x=58;x<70;x++)raw.fill(0,pixel(raw,x,y),pixel(raw,x,y)+3);});
 assert.equal(sameTargetRegion(baseline,transient,.5,.5),true);assert.equal(sameTargetRegion(baseline,changedTarget,.5,.5),false);
 const focused=cropPng(baseline,{x:.25,y:.25,width:.5,height:.5});assert.equal(focused.width,64);assert.equal(focused.height,64);assert.equal(focused.png.readUInt32BE(16),64);assert.equal(focused.png.readUInt32BE(20),64);assert.deepEqual(focused.rect,{x:.25,y:.25,width:.5,height:.5});assert.throws(()=>cropPng(baseline,{x:.9,y:.9,width:.2,height:.2}));
});

await test('frame sources require a newer sequence and close their owned capture',async()=>{
 const {MjpegFrameSource,SnapshotFrameSource}=await import('../../packages/device/dist/frames.js');let controller:any,fetches=0,clock=1000;
 const body=new ReadableStream<Uint8Array>({start(value){controller=value;}});
 const source=new MjpegFrameSource('ios-fixture','http://127.0.0.1:9100',{
  now:()=>clock++,reconnectDelayMs:1,
  fetch:async(_input:any,init:any)=>{fetches++;init.signal.addEventListener('abort',()=>controller.error(init.signal.reason),{once:true});return new Response(body,{headers:{'content-type':'multipart/x-mixed-replace; boundary=BoundaryString'}});},
 });
 const jpeg=(value:number)=>Buffer.from([0xff,0xd8,value,0xff,0xd9]),part=(frame:Buffer)=>Buffer.concat([Buffer.from(`--BoundaryString\r\nContent-Type: image/jpeg\r\nContent-Length: ${frame.length}\r\n\r\n`),frame,Buffer.from('\r\n\r\n')]);
 const firstPending=source.next({timeoutMs:1000}),firstPart=part(jpeg(1));controller.enqueue(firstPart.subarray(0,17));controller.enqueue(firstPart.subarray(17));const first=await firstPending;
 assert.equal(first.sequence,1);assert.equal(first.mimeType,'image/jpeg');assert.deepEqual(first.bytes,jpeg(1));assert.equal(first.receivedAt,new Date(1000).toISOString());
 let staleResolved=false;const freshPending=source.next({afterSequence:first.sequence,timeoutMs:1000}).then((frame:any)=>{staleResolved=true;return frame;});await new Promise(resolve=>setImmediate(resolve));assert.equal(staleResolved,false);
 controller.enqueue(part(jpeg(2)));const fresh=await freshPending;assert.equal(fresh.sequence,2);assert.deepEqual(fresh.bytes,jpeg(2));assert.equal(fetches,1);
 await source.close();await source.close();assert.equal(source.latest(),undefined);await assert.rejects(source.next(),/closed/);
 let captures=0;const png=Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),Buffer.alloc(16)]),snapshots=new SnapshotFrameSource('harmony-fixture','harmony-uitest-snapshot',async()=>{captures++;return{bytes:png,mimeType:'image/png'}},{now:()=>clock++});
 const [snapshotA,snapshotB]=await Promise.all([snapshots.next(),snapshots.next()]);assert.equal(snapshotA.sequence,1);assert.equal(snapshotB.sequence,1);assert.equal(captures,1);
 const snapshotC=await snapshots.next({afterSequence:snapshotA.sequence});assert.equal(snapshotC.sequence,2);assert.equal(captures,2);await snapshots.close();await assert.rejects(snapshots.next(),/closed/);
});

await test('Android helper transport uses one bounded length-framed request and response',async()=>{
 const requests:any[]=[],server=createServer(socket=>{let input=Buffer.alloc(0),expected:number|undefined;socket.on('data',chunk=>{input=Buffer.concat([input,Buffer.from(chunk)]);if(expected===undefined&&input.length>=4)expected=input.readUInt32BE(0);if(expected===undefined||input.length<expected+4)return;requests.push(JSON.parse(input.toString('utf8',4)));const body=Buffer.from(JSON.stringify({protocol:1,requestId:requests[0].requestId,ok:true,connected:true,collectorRevision:27,instance:'fixture',busy:false,phase:'idle',operationAgeMs:0,lastFailurePhase:'',lastOperationDurationMs:1,collectorTimings:{}})),header=Buffer.alloc(4);header.writeUInt32BE(body.length);socket.write(header.subarray(0,2));socket.write(Buffer.concat([header.subarray(2),body.subarray(0,5)]));socket.end(body.subarray(5));});});
 await new Promise<void>((resolve,reject)=>{server.once('error',reject);server.listen(0,'127.0.0.1',resolve);});const address=server.address();if(!address||typeof address==='string')throw Error('fixture server address');const calls:string[][]=[];
 const {AndroidTreeReader}=await import('@vela/device/integration'),reader=new AndroidTreeReader({adb:async(args:string[])=>{calls.push(args);return Buffer.from(args[0]==='forward'&&args[1]==='tcp:0'?String(address.port):'');},shell:async()=>Buffer.alloc(0)},'fixture');
 try{const health=await reader.health();assert.equal(health.collectorRevision,27);assert.equal(health.instance,'fixture');assert.equal(requests.length,1);assert.equal(requests[0].command,'health');await reader.close();assert.deepEqual(calls.at(-1),['forward','--remove','tcp:'+address.port]);}
 finally{await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}
});
