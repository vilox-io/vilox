import test,{mock} from 'node:test';
import assert from 'node:assert/strict';
import {encodePng} from '@vilox/device/integration';
import {HarmonyScreenDecoder,HarmonyScreenSource} from '../../packages/device/dist/harmony-screen.js';
import {HarmonyDriver} from '../../packages/device/dist/harmony.js';
import {harmonyPermissionState} from '../../packages/device/dist/harmony-permissions.js';
import {SystemRequestSchema,describeSystemOperations,isReadOnlyDeviceOperation} from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';
import {mkdtemp,rm} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {Store} from '../store.js';
import {AppLogRequest,captureLogProcess} from '../../packages/device/dist/app-logs.js';

test('signed Harmony observations share the recording source and never launch competing CLI screenshots',async()=>{
 const original=process.env.VILOX_HARMONY_SCREEN_RUNNER;process.env.VILOX_HARMONY_SCREEN_RUNNER='/explicit/signed/manifest.json';
 const png=encodePng(2,2,Buffer.alloc(16,255)),raw={attributes:{bounds:'[0,0][2,2]'},children:[{attributes:{bounds:'[0,0][2,2]',bundleName:'dev.vilox.demo',focused:'true',hashcode:'window'}}]};
 let opens=0,reads=0,closes=0,cliScreenshots=0,failed=false;
 const read=async()=>{reads++;if(failed)throw Error('native capture ended');return{sequence:reads,receivedAt:new Date().toISOString(),mimeType:'image/png' as const,bytes:png};};
 const capture=mock.method(HarmonyScreenSource,'open',async()=>{opens++;return{deviceId:'harmony',source:'harmony-testkit-screen',mode:'continuous',latest:()=>undefined,next:async()=>({...await read(),bytes:encodePng(2,2,Buffer.alloc(16,0))}),captureFresh:read,close:async()=>{closes++;}};});
 const driver=new HarmonyDriver({id:'harmony',platform:'harmony',kind:'physical',name:'Harmony',status:'device'},()=>({source:'harmony-uitest-cli',ready:async()=>{},tree:async()=>raw,screenshot:async()=>{cliScreenshots++;throw Error('Competing CLI screenshot');},click:async()=>{},doubleClick:async()=>{},longClick:async()=>{},swipe:async()=>{},back:async()=>{},inputText:async()=>{},close:async()=>{}}));
 driver.appIdentity=async appId=>({appId,module:'entry',ability:'EntryAbility',versionCode:1,versionName:'1'});
 try{
  assert.equal((await driver.observe()).screenshot,png.toString('base64'));
  const recording=await driver.openFrameSource();await recording.next();await recording.close();assert.equal(closes,0);
  assert.equal((await driver.observe()).screenshot,png.toString('base64'));assert.equal(opens,1);assert.equal(reads,3);
  failed=true;await assert.rejects(driver.observe(),/native capture ended/);assert.equal(cliScreenshots,0);
 }finally{await driver.close();capture.mock.restore();if(original===undefined)delete process.env.VILOX_HARMONY_SCREEN_RUNNER;else process.env.VILOX_HARMONY_SCREEN_RUNNER=original;}
 assert.equal(closes,1);
});

test('Harmony context images retain dynamic native values while aligned images and foreign geometry stay rejected',async()=>{
 const {hasAlignedImage,ObservationUnavailableError}=await import('@vilox/device/integration'),original=process.env.VILOX_HARMONY_SCREEN_RUNNER;delete process.env.VILOX_HARMONY_SCREEN_RUNNER;
 let reads=0,mode='dynamic';const png=encodePng(2,2,Buffer.alloc(16,255));
 const raw=()=>{const later=++reads%2===0,bounds=mode==='geometry'&&later?'[0,0][3,2]':'[0,0][2,2]';return{attributes:{bounds},children:[{attributes:{bounds,bundleName:mode==='foreground'&&later?'foreign.app':'dev.vilox.demo',focused:'true',hashcode:'window',text:'FPS '+reads}}]};};
 const driver=new HarmonyDriver({id:'harmony-context',platform:'harmony',kind:'physical',name:'Harmony',status:'device'},()=>({source:'harmony-uitest-cli',ready:async()=>{},tree:async()=>raw(),screenshot:async()=>png,click:async()=>{throw Error('No actions');},doubleClick:async()=>{},longClick:async()=>{},swipe:async()=>{},back:async()=>{},inputText:async()=>{},close:async()=>{}}));
 try{
  const request={tree:{scope:'active-window' as const,completeness:'available' as const},image:'context' as const};
  const observation=await driver.observe({request});assert.equal(reads,2);assert.equal(observation.coverage!.image.alignment,'context-only');assert.equal(observation.coverage!.satisfied,true);assert.equal(hasAlignedImage(observation),false);
  await assert.rejects(driver.observe({request:{...request,image:'aligned'}}),ObservationUnavailableError);
  for(const change of ['geometry','foreground']){mode=change;reads=0;await assert.rejects(driver.observe({request}),ObservationUnavailableError);}
 }finally{await driver.close();if(original===undefined)delete process.env.VILOX_HARMONY_SCREEN_RUNNER;else process.env.VILOX_HARMONY_SCREEN_RUNNER=original;}
});

test('Harmony URL dispatch selects the observed App entry ability and preserves the exact URI',async()=>{
 const selected:Device={id:'harmony-url',platform:'harmony',kind:'physical',name:'Harmony',status:'device'},appId='dev.vilox.demo',uri='vilox-demo://screen?name=A%26B&value=one';
 const driver=new HarmonyDriver(selected,()=>({source:'harmony-uitest-cli',ready:async()=>{},tree:async()=>{throw Error('Unexpected tree');},screenshot:async()=>{throw Error('Unexpected screenshot');},click:async()=>{throw Error('Unexpected click');},doubleClick:async()=>{},longClick:async()=>{},swipe:async()=>{},back:async()=>{},inputText:async()=>{},close:async()=>{}}));
 const observed:any={id:'observed',deviceId:selected.id,appId,at:new Date().toISOString(),width:200,height:400,tree:'{}',elements:[]};let starts=0;
 driver.observe=async()=>({...observed,id:'fresh'});driver.appIdentity=async id=>{assert.equal(id,appId);return{appId,module:'entry',ability:'EntryAbility',versionCode:1,versionName:'1'};};
 (driver as any).shell=async(args:string[])=>{assert.deepEqual(args,['aa','start','-b',appId,'-a','EntryAbility','-m','entry','-U',uri]);starts++;return'start ability successfully';};
 try{await driver.act({type:'open_url',observationId:observed.id,url:uri},observed);assert.equal(starts,1);}finally{await driver.close();}
});

test('native screen framing handles split TCP reads and rejects invalid frame budgets',()=>{
 const png=encodePng(2,2,Buffer.alloc(16,255)),header=Buffer.alloc(8);header.writeUInt32BE(png.length+4);header.writeUInt32BE(7,4);
 const message=Buffer.concat([Buffer.from('VILOX_SCREEN_1\n'),header,png,header,png]),decoder=new HarmonyScreenDecoder(),frames:{bytes:Buffer;requestTicket:number}[]=[];
 for(let offset=0;offset<message.length;offset+=7)frames.push(...decoder.push(message.subarray(offset,offset+7)));
 assert.equal(frames.length,2);assert.deepEqual(frames[0],{bytes:png,requestTicket:7});
 for(const offset of [12,png.length-1]){const invalid=Buffer.from(png);invalid[offset]=0;assert.throws(()=>new HarmonyScreenDecoder().push(Buffer.concat([Buffer.from('VILOX_SCREEN_1\n'),header,invalid])),/complete PNG/);}
 for(const size of [0,23,16*1024*1024+5]){const head=Buffer.alloc(4);head.writeUInt32BE(size);assert.throws(()=>new HarmonyScreenDecoder().push(Buffer.concat([Buffer.from('VILOX_SCREEN_1\n'),head])),/budget/);}
 assert.throws(()=>new HarmonyScreenDecoder().push(Buffer.from('WRONG_SCREEN_1\n')),/protocol/);
});

test('a native capture barrier rejects a late old image while a recording still receives it',async()=>{
 const source=Reflect.construct(HarmonyScreenSource,['fixture',{}]) as HarmonyScreenSource;
 const transport=source as unknown as {socket:{writable:boolean;destroyed:boolean;write:(command:string)=>void};publish:(bytes:Buffer,requestTicket:number)=>void};
 const commands:string[]=[];transport.socket={writable:true,destroyed:false,write:command=>{commands.push(command);}};
 const old=encodePng(2,2,Buffer.alloc(16,255)),fresh=encodePng(2,2,Buffer.alloc(16,0));
 let completed=false;const capture=source.captureFresh({timeoutMs:1000}).then(frame=>{completed=true;return frame;});
 const recording=source.next({timeoutMs:1000});
 transport.publish(old,0);assert.deepEqual((await recording).bytes,old);await Promise.resolve();assert.equal(completed,false);
 transport.publish(fresh,1);assert.deepEqual((await capture).bytes,fresh);assert.deepEqual(commands,['FRESH 1\n']);
 assert.throws(()=>transport.publish(old,0),/identity differs/);
});

test('Harmony permission readback rejects other users and incomplete native permission inventories',()=>{
 const data={name:'dev.vilox.demo',userInfo:[{bundleName:'dev.vilox.demo',uid:20020073,accessTokenId:537535392,bundleUserInfo:{userId:100}}],reqPermissions:['ohos.permission.INTERNET'],reqPermissionStates:[0]};
 const read=(value:unknown,userId=100)=>harmonyPermissionState('dev.vilox.demo:\n'+JSON.stringify(value),'dev.vilox.demo','ohos.permission.INTERNET',userId);
 assert.equal(read(data).granted,true);assert.equal(read({...data,reqPermissionStates:[-1]}).granted,false);
 assert.throws(()=>read(data,101),/selected App and user/);
 assert.throws(()=>read({...data,userInfo:[...data.userInfo,...data.userInfo]}),/selected App and user/);
 assert.throws(()=>read({...data,reqPermissionStates:[]}),/incomplete/);
 assert.throws(()=>read({...data,reqPermissionStates:[1]}),/incomplete/);
 assert.throws(()=>read({...data,reqPermissions:[],reqPermissionStates:[]}),/not declared/);
});

test('CoreDevice console capture requires an explicit restart and has a distinct mutation contract',()=>{
 const options={mode:'follow',captureId:'logs_'+'a'.repeat(32),durationMs:1000,timeoutMs:5000};
 assert.throws(()=>SystemRequestSchema.parse({operation:'logs.launch',deviceId:'phone',appId:'dev.vilox.demo',options}));
 assert.equal(SystemRequestSchema.parse({operation:'logs.launch',deviceId:'phone',appId:'dev.vilox.demo',restartApp:true,options}).operation,'logs.launch');
 assert.equal(isReadOnlyDeviceOperation({operation:'logs.launch'}),false);assert.equal(isReadOnlyDeviceOperation({operation:'logs.read'}),true);
 const device:Device={id:'phone',name:'iPhone',platform:'ios',kind:'physical',status:'driver_unavailable'};
 assert.equal(describeSystemOperations(device).find(operation=>operation.operation==='logs.launch')!.availability,'available');
 assert.equal(describeSystemOperations({...device,platform:'android'}).find(operation=>operation.operation==='logs.launch')!.availability,'unsupported');
 assert.equal(describeSystemOperations({...device,platform:'harmony',status:'device'}).find(operation=>operation.operation==='permissions.read')!.availability,'available');
});

test('bounded console captures preserve early output and journal closed process ownership',async()=>{
 const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-native-logs-')),store=new Store(directory),retained:string[]=[];
 await store.init();
 try{
  const ownership={store,sessionId:'session_'+'a'.repeat(16),deviceId:'phone',retainProcess:async(reference:string)=>{retained.push(reference);}};
  const options=AppLogRequest.parse({mode:'follow',captureId:'logs_'+'b'.repeat(32),durationMs:1000,timeoutMs:5000});
  const result=await captureLogProcess(process.execPath,['-e',"console.log('first line');setInterval(()=>{},1000)"],options,undefined,ownership);
  assert.match(result.raw.toString(),/first line/);assert.equal(result.endReason,'duration');assert.equal(retained.length,1);
  assert.equal((await store.get<any>('native-processes',retained[0]!)).state,'closed');
 }finally{await store.close();await rm(directory,{recursive:true,force:true});}
});

test('cancellation during persisted launch intent stops the subsequently spawned console',async()=>{
 const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-native-abort-')),store=new Store(directory),controller=new AbortController(),original=store.put.bind(store);let reference='';
 await store.init();
 try{
  store.put=async(kind,key,value,immutable)=>{await original(kind,key,value,immutable);if(kind==='native-processes'&&(value as any).state==='starting'){reference=key;controller.abort();}};
  const options=AppLogRequest.parse({mode:'follow',captureId:'logs_'+'c'.repeat(32),durationMs:1000,timeoutMs:5000});
  await assert.rejects(captureLogProcess(process.execPath,['-e','setInterval(()=>{},1000)'],options,controller.signal,{store,sessionId:'session_'+'c'.repeat(16),deviceId:'phone'}),/取消/);
  assert.equal((await store.get<any>('native-processes',reference)).state,'closed');
 }finally{await store.close();await rm(directory,{recursive:true,force:true});}
});
