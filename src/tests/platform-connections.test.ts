import test,{mock} from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,writeFile,readFile,rm} from 'node:fs/promises';
import {createServer} from 'node:net';
import os from 'node:os';
import path from 'node:path';
import {connectionBinding,savedDeviceConnections,saveDeviceConnection,platformConnectionOperation,verifyIosConnection,DeviceConnectionSchema,iosTransportFlag,DeviceSession,DeviceTunnel,LocalDriverOwnership,DeviceLock,type DeviceAllocator,type Driver} from '@vilox/device/integration';
import {DeviceSchema,type Device} from '@vilox/device/protocol';
import {coreDeviceIdentity,physicalIosReadiness} from '../../packages/device/dist/ios-coredevice.js';
import {usbmuxDevices,assertUsbmuxRoute} from '../../packages/device/dist/ios-usbmux.js';
import {harmonyShell} from '../../packages/device/dist/harmony-transport.js';
import {harmonyWindowContext} from '../../packages/device/dist/harmony-cli-control.js';
import {HarmonyDriver} from '../../packages/device/dist/harmony.js';
import {HarmonyScreenSource} from '../../packages/device/dist/harmony-screen.js';
import {encodePng,ObservationSchema} from '@vilox/device/integration';
import {Store} from '../store.js';
import {recoverDevice} from '../recovery.js';
import {createHash} from 'node:crypto';
import {UnknownActionOutcomeError} from '../../packages/device/dist/errors.js';
import {ExecutionReceiptSchema,RunCoordinator,RunSpecSchema,TestPlanner,WrightCorePolicy,ProjectSchema,TestRequestSchema,CheckSchema,type CodeExecutor} from '@vilox/wright';

const nativeId='A'.repeat(64),otherId='B'.repeat(64);

test('Harmony independent OCR capture uses the selected signed source without traversing a tree or invoking CLI screenCap',async()=>{
 const previous=process.env.VILOX_HARMONY_SCREEN_RUNNER;process.env.VILOX_HARMONY_SCREEN_RUNNER='/explicit/signed/manifest.json';
 let trees=0,cliCaptures=0,frames=0,closes=0;const png=encodePng(32,64,Buffer.alloc(32*64*4,255));
 const patched=mock.method(HarmonyScreenSource,'open',async()=>({deviceId:'ocr-harmony',mode:'continuous' as const,source:'harmony-testkit-screen',latest:()=>undefined,next:async()=>{throw Error('Cached frame cannot authorize OCR');},captureFresh:async()=>({sequence:++frames,receivedAt:new Date().toISOString(),mimeType:'image/png' as const,bytes:png}),close:async()=>{closes++;}}));
 const driver=new HarmonyDriver({id:'ocr-harmony',name:'Fixture',platform:'harmony',kind:'physical',status:'device'},()=>({source:'harmony-uitest-cli',ready:async()=>{},context:async()=>({appId:'dev.vilox.fixture',windowId:7,displayId:0,pid:123,width:32,height:64,orientation:0}),tree:async()=>{trees++;throw Error('No UI traversal available');},screenshot:async()=>{cliCaptures++;throw Error('Official CLI screenCap unavailable');},click:async()=>{},doubleClick:async()=>{},longClick:async()=>{},swipe:async()=>{},back:async()=>{},inputText:async()=>{},close:async()=>{}}));
 driver.appIdentity=async appId=>({appId,module:'entry',ability:'EntryAbility',versionCode:1,versionName:'1'});
 try{const observation=await driver.observe({request:{image:'screen'}});assert.equal(observation.screenshot,png.toString('base64'));assert.equal(observation.rotationSource,'harmony-window-orientation');assert.equal(observation.treeComplete,false);assert.equal(frames,1);assert.equal(trees,0);assert.equal(cliCaptures,0);}finally{await driver.close();patched.mock.restore();if(previous===undefined)delete process.env.VILOX_HARMONY_SCREEN_RUNNER;else process.env.VILOX_HARMONY_SCREEN_RUNNER=previous;}assert.equal(closes,1);
});

test('Harmony action revalidation preserves the complete observation projection and its ancestry',async()=>{
 const window={attributes:{bounds:'[0,0][100,200]',type:'WindowScene',bundleName:'dev.vilox.fixture',hashcode:'window',focused:'true',displayId:0},children:[{attributes:{bounds:'[10,40][90,100]',type:'Button',id:'go',text:'Go',hashcode:'button',visible:'true',enabled:'true',clickable:'true'}}]};
 const raw={attributes:{bounds:'[0,0][100,200]',type:'Screen'},children:[window]};let fullCaptures=0,clicks=0;
 const driver=new HarmonyDriver({id:'harmony-projection',platform:'harmony',kind:'physical',status:'device',name:'Fixture'},()=>({source:'harmony-uitest-cli',ready:async()=>{},tree:async options=>{if(options?.unfiltered){fullCaptures++;return[window];}return raw;},screenshot:async()=>{throw Error('No pixels required');},click:async()=>{clicks++;},doubleClick:async()=>{},longClick:async()=>{},swipe:async()=>{},back:async()=>{},inputText:async()=>{},close:async()=>{}}));
 try{for(const completeTree of [true,false]){const observation=await driver.observe({screenshot:false,completeTree}),target=observation.elements.find(e=>e.resourceId==='go')!,before=fullCaptures;await driver.act({type:'tap',elementId:target.id,observationId:observation.id},observation);assert.equal(fullCaptures-before,completeTree?1:0);}assert.equal(clicks,2);}finally{await driver.close();}
});

test('Harmony combined native-tree and screen capture serializes measured rotation and rejects a changed native window',async()=>{
 const previous=process.env.VILOX_HARMONY_SCREEN_RUNNER;delete process.env.VILOX_HARMONY_SCREEN_RUNNER;
 const window={attributes:{bounds:'[0,0][32,64]',type:'WindowScene',bundleName:'dev.vilox.fixture',hashcode:'window',focused:'true',displayId:0}},raw={attributes:{bounds:'[0,0][32,64]',type:'Screen'},children:[window]},png=encodePng(32,64,Buffer.alloc(32*64*4,255));
 let reads=0,orientation=0,change=false,clock=0;const monotonic=mock.method(performance,'now',()=>clock);
 const context=async()=>{clock+=10;return{appId:'dev.vilox.fixture',windowId:7,displayId:0,pid:123,width:32,height:64,orientation:change&&++reads>1?1:orientation};};
 const driver=new HarmonyDriver({id:'harmony-screen-tree',platform:'harmony',kind:'physical',status:'device',name:'Fixture'},()=>({source:'harmony-uitest-cli',ready:async()=>{},context,tree:async options=>{clock+=5;return options?.unfiltered?[window]:raw;},screenshot:async()=>{clock+=2;return png;},click:async()=>{},doubleClick:async()=>{},longClick:async()=>{},swipe:async()=>{},back:async()=>{},inputText:async()=>{},close:async()=>{}}));
 try{
  for(orientation of [0,1,2,3]){const frame=await driver.observe({request:{tree:{scope:'app',completeness:'complete'},image:'screen'}});assert.equal(ObservationSchema.parse(JSON.parse(JSON.stringify(frame))).rotationSource,'harmony-window-orientation');assert.equal(frame.rotation,orientation);assert.equal(frame.treeComplete,true);assert.equal(frame.coverage?.satisfied,true);assert.equal(['contextMs','treeMs','screenshotMs','consistencyTreeMs','consistencyContextMs'].reduce((sum,key)=>sum+frame.timings![key]!,0),frame.timings!.totalMs,'Native context and tree time must not be counted twice');}
  change=true;orientation=0;await assert.rejects(driver.observe({request:{tree:{scope:'app',completeness:'complete'},image:'screen'}}),/window changed/);
 }finally{await driver.close();monotonic.mock.restore();if(previous===undefined)delete process.env.VILOX_HARMONY_SCREEN_RUNNER;else process.env.VILOX_HARMONY_SCREEN_RUNNER=previous;}
});

test('Harmony 6.1 physical window metadata retains exact focus, geometry and transform guards',()=>{
 const header='WindowName DisplayId Pid WinId Type Mode Flag ZOrd Orientation [ x y w h ] [ OffsetX OffsetY ] [ ScaleX ScaleY PivotX PivotY ]\n';
 const row='demo0 0 42501 252 1 1 0 102 0 [ 0 0 1260 2720 ] [ 0 0 ] [ 1 1 0.5 0.5 ]\n';
 const table=header+'SCBDesktop7 0 3496 10 2001 1 0 2 0 [ 0 0 1260 2720 ] [ 0 0 ] [ 1 1 0.5 0.5 ]\n'+row+'Focus window: 252\n';
 assert.deepEqual(harmonyWindowContext(table),{displayId:0,pid:42501,windowId:252,orientation:0,width:1260,height:2720});
 for(const bad of [table.replace('OffsetX','UnknownX'),table.replace('[ 1 1 0.5 0.5 ]\nFocus','[ 0.85 1 0.5 0.5 ]\nFocus'),table.replace('[ 0 0 ] [ 1 1 0.5 0.5 ]\nFocus','[ 8 0 ] [ 1 1 0.5 0.5 ]\nFocus'),table.replace('demo0 0','demo0 1'),table.replace('Focus window: 252',row+'Focus window: 252'),table.replace('Focus window: 252','Focus window: 253'),table.replace('Focus window: 252','Focus window: 252\nFocus window: 252')])assert.throws(()=>harmonyWindowContext(bad));
 const legacy='WindowName DisplayId Pid WinId Type Mode Flag ZOrd Orientation [ x y w h ]\ndemo0 0 42501 252 1 1 0 102 0 [ 0 0 1260 2720 ]\nFocus window: 252\n';
 assert.deepEqual(harmonyWindowContext(legacy),harmonyWindowContext(table));
 assert.throws(()=>harmonyWindowContext(table.replace(row,row.replace(' [ 0 0 ] [ 1 1 0.5 0.5 ]',''))));
});
const appleDetails=(id:string,transport='localNetwork')=>({info:{outcome:'success'},result:{identifier:'core-'+id,hardwareProperties:{udid:id},deviceProperties:{bootState:'booted',developerModeStatus:'enabled'},connectionProperties:{transportType:transport,pairingState:'paired'}}});
const mux=(id:string,transport='Network')=>({DeviceID:42,Properties:{SerialNumber:id,ConnectionType:transport}});
const harmony=(target='192.0.2.7:10178',id='usb-serial')=>connectionBinding({deviceId:id,platform:'harmony',backend:'hdc',transport:'network',target,nativeIdentity:{kind:'harmony-udid',value:nativeId},aliases:[id]});
async function isolated(work:(root:string)=>Promise<void>){
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-platform-connection-')),saved={connection:process.env.VILOX_CONNECTION_ROOT,locks:process.env.VILOX_DEVICE_LOCK_ROOT,hdc:process.env.HDC_HOME};process.env.VILOX_CONNECTION_ROOT=path.join(root,'registry');process.env.VILOX_DEVICE_LOCK_ROOT=path.join(root,'locks');
 try{await work(root);}finally{for(const[key,value]of Object.entries({VILOX_CONNECTION_ROOT:saved.connection,VILOX_DEVICE_LOCK_ROOT:saved.locks,HDC_HOME:saved.hdc}))if(value===undefined)delete process.env[key];else process.env[key]=value;await rm(root,{recursive:true,force:true});}
}

test('Apple network enrollment binds both CoreDevice and the selected usbmux identity without starting a Runner',async()=>isolated(async()=>{
 const calls:string[][]=[],id='00008101-fixture';
 const apple=async(args:string[])=>{calls.push(args);return appleDetails(id);};
 const connected:any=await platformConnectionOperation({platform:'ios',operation:'connect',deviceId:id},{apple,mux:async()=>[mux(id,'USB'),mux(id)]});
 assert.equal(connected.transport,'network');assert.equal(connected.runnerStarted,false);assert.equal(iosTransportFlag(connected.connection),'-n');assert.deepEqual(calls,[['device','info','details','--device',id]]);assert.equal((await savedDeviceConnections('ios')).length,1);
 for(const changed of [{...appleDetails(id),result:{...appleDetails(id).result,hardwareProperties:{udid:'foreign'}}},appleDetails(id,'wired')])await assert.rejects(verifyIosConnection(connected.connection,{apple:async()=>changed,mux:async()=>[mux(id)]}));
 await assert.rejects(verifyIosConnection(connected.connection,{apple,mux:async()=>[mux(id,'USB')]}),/Network usbmux/);
 await assert.rejects(verifyIosConnection(connected.connection,{apple,mux:async()=>[mux(id,'USB'),mux(id)],exclusive:true}),/exclusive selected usbmux/);
 assert.equal((await verifyIosConnection(connected.connection,{apple,mux:async()=>[mux(id)],exclusive:true})).route.exclusive,true);
 assert.throws(()=>assertUsbmuxRoute([mux(id),mux(id)],id,'network'),/unique/);
 assert.throws(()=>coreDeviceIdentity(appleDetails(id),id),/wired/,'Explicit reboot recovery still defaults to wired');
 const command=async(args:string[])=>args.includes('lockState')?{info:{outcome:'success'},result:{deviceIdentifier:'core-'+id,passcodeRequired:false,unlockedSinceBoot:true}}:appleDetails(id);
 assert.equal((await physicalIosReadiness(id,command,'network')).transport,'localNetwork');
 await assert.rejects(physicalIosReadiness(id,command),/wired/);
}));

test('usbmux discovery reads bounded framed plist inventory and never connects to a device service',async()=>isolated(async root=>{
 const socketPath=path.join(root,'mux.sock'),requests:string[]=[];
 const server=createServer(socket=>{let pending=Buffer.alloc(0);socket.on('data',chunk=>{pending=Buffer.concat([pending,Buffer.from(chunk)]);if(pending.length<16||pending.length<pending.readUInt32LE())return;assert.equal(pending.readUInt32LE(8),8);requests.push(pending.subarray(16).toString());const xml=Buffer.from('<plist><dict><key>DeviceList</key><array><dict><key>DeviceID</key><integer>42</integer><key>Properties</key><dict><key>SerialNumber</key><string>phone</string><key>ConnectionType</key><string>Network</string></dict></dict></array></dict></plist>'.replaceAll('><','>\n\t<')),header=Buffer.alloc(16);header.writeUInt32LE(xml.length+16);header.writeUInt32LE(1,4);header.writeUInt32LE(8,8);header.writeUInt32LE(1,12);socket.write(header.subarray(0,8));socket.end(Buffer.concat([header.subarray(8),xml]));});});
 await new Promise<void>(resolve=>server.listen(socketPath,resolve));try{const devices=await usbmuxDevices({socketPath});assert.equal(assertUsbmuxRoute(devices,'phone','network').usbmuxDeviceId,42);assert.equal(requests.length,1);assert.match(requests[0]!,/ListDevices/);assert.doesNotMatch(requests[0]!,/ReadPairRecord|Connect|StartService/);}finally{await new Promise<void>(resolve=>server.close(()=>resolve()));}
}));

test('Harmony enrolls one stable USB identity, checks TCP UDID, and refuses a foreign peer without input or server reset',async()=>isolated(async()=>{
 const calls:string[][]=[];let connected=false,identity=nativeId;
 const run=async(_file:string,args:string[])=>{calls.push(args);if(args[0]==='list')return'usb-serial USB Connected\n'+(connected?'192.0.2.7:10178 TCP Connected\n':'');if(args[0]==='tconn'){connected=true;return'Connect OK';}if(args.includes('--udid'))return'udid of current device is :\n'+(args[1]==='usb-serial'?nativeId:identity)+'\n';throw Error('Unexpected command '+args);};
 const result:any=await platformConnectionOperation({platform:'harmony',operation:'connect',deviceId:'usb-serial',address:'192.0.2.7:10178'},{hdc:'fixture',run});assert.equal(result.deviceId,'usb-serial');assert.equal(result.target,'192.0.2.7:10178');assert.equal(result.nativeIdentity.value,nativeId);assert.equal(calls.filter(call=>call[0]==='tconn').length,1);
 const original=result.generation;identity=otherId;
 await assert.rejects(platformConnectionOperation({platform:'harmony',operation:'connect',deviceId:'usb-serial',address:'192.0.2.7:10178'},{hdc:'fixture',run}),/hardware identity differs/);
 assert.equal((await savedDeviceConnections('harmony'))[0]!.generation,original);assert.equal(calls.filter(call=>call[0]==='tconn').length,1);
 assert.ok(calls.every(call=>!call.includes('tmode')&&!call.includes('kill')&&!call.includes('-remove')&&!call.includes('uiInput')));
}));

test('registry rejects duplicate native identities and serializes competing endpoint publication',async()=>isolated(async()=>{
 await saveDeviceConnection(harmony());await assert.rejects(saveDeviceConnection(harmony('192.0.2.8:10178','other-usb')),/different saved identity/);
 await assert.rejects(saveDeviceConnection({...harmony(),nativeIdentity:{kind:'harmony-udid',value:otherId}}),/cannot be replaced/);assert.equal((await savedDeviceConnections('harmony'))[0]!.nativeIdentity.value,nativeId);
 const attempts=await Promise.allSettled([saveDeviceConnection(harmony('192.0.2.9:10178','one')),saveDeviceConnection(harmony('192.0.2.9:10178','two'))]);assert.equal(attempts.filter(result=>result.status==='fulfilled').length,0,'The original native identity already has its stable owner');assert.equal((await savedDeviceConnections('harmony')).length,1);
 const contenders=[{...harmony('192.0.2.10:10178','new-one'),nativeIdentity:{kind:'harmony-udid' as const,value:'C'.repeat(64)}},{...harmony('192.0.2.10:10178','new-two'),nativeIdentity:{kind:'harmony-udid' as const,value:'D'.repeat(64)}}];const published=await Promise.allSettled(contenders.map(saveDeviceConnection));assert.equal(published.filter(value=>value.status==='fulfilled').length,1);assert.equal((await savedDeviceConnections('harmony')).length,2);
 const raw={...harmony(),deviceId:'foreign'};assert.equal(DeviceConnectionSchema.safeParse(raw).success,false);assert.equal(DeviceSchema.safeParse({id:'foreign',platform:'harmony',kind:'physical',status:'device',name:'Phone',connection:harmony()}).success,false);
}));

test('Harmony guards every original endpoint before dispatch and never selects a new saved route during cleanup',async()=>isolated(async root=>{
 const executable=path.join(root,'hdc'),calls=path.join(root,'calls'),identity=path.join(root,'identity'),route=path.join(root,'route');await writeFile(identity,nativeId);process.env.HDC_HOME=root;
 await writeFile(executable,`#!${process.execPath}\nconst fs=require('node:fs'),a=process.argv.slice(2),root=${JSON.stringify(root)};fs.appendFileSync(root+'/calls',JSON.stringify(a)+'\\n');if(a.includes('--udid')){console.log('udid of current device is :\\n'+fs.readFileSync(root+'/identity','utf8'));}else if(a[2]==='rport'){fs.writeFileSync(root+'/route',a[1]+' '+a[3]+' '+a[4]+' [Reverse]');console.log('Forwardport result:OK');}else if(a[2]==='fport'&&a[3]==='ls'){console.log(fs.existsSync(root+'/route')?fs.readFileSync(root+'/route','utf8'):'[Empty]');}else if(a[2]==='fport'&&a[3]==='rm'){fs.unlinkSync(root+'/route');}else{console.log('ack');}\n`,{mode:0o755});
 const store=new Store(path.join(root,'workspace'));await store.init();const connection=harmony(),device:Device={id:connection.deviceId,platform:'harmony',kind:'physical',name:'Phone',status:'device',connection},sessionId='session_1234567890abcdef';
 try{const tunnel=await DeviceTunnel.open(device,18081,18082,{deviceId:device.id,sessionId,store,retainResource:async()=>{}});await saveDeviceConnection(harmony('192.0.2.99:10178'));await tunnel.close();assert.equal(await readFile(route,'utf8').then(()=>true,()=>false),false);
  await writeFile(identity,otherId);await assert.rejects(harmonyShell(device.id,['uitest','uiInput','keyEvent','Home'],5000,connection),/hardware changed/);const log=(await readFile(calls,'utf8')).trim().split('\n').map(line=>JSON.parse(line) as string[]);assert.ok(log.every(call=>call[1]==='192.0.2.7:10178'));assert.ok(log.every(call=>!call.join(' ').includes('uiInput')));
 }finally{store.close();}
}));

test('a session freezes its selected connection while other device scopes can complete and release independently',async()=>isolated(async root=>{
 const store=new Store(path.join(root,'workspace'));await store.init();const opened:Device[]=[],released:string[]=[],allocator:DeviceAllocator={list:async()=>[],acquire:async(_store,id)=>async()=>{released.push(id);},open:device=>{opened.push(device);return{device,prepare:async()=>{},launch:async()=>{},observe:async()=>{throw Error('No native read');},act:async()=>{},createRecording:()=>{throw Error('No recording');},close:async()=>{}} as Driver;}};
 const devices=Array.from({length:6},(_,i):Device=>({id:'phone-'+i,platform:'harmony',kind:'physical',name:'Phone',status:'device',connection:{...harmony('192.0.2.'+(i+1)+':10178','phone-'+i),nativeIdentity:{kind:'harmony-udid',value:i.toString(16).toUpperCase().repeat(64)}}}));
 const sessions=await Promise.all(devices.map(device=>DeviceSession.acquire(allocator,store,device)));try{devices[0]!.connection!.target='192.0.2.200:10178';assert.equal(opened[0]!.connection!.target,'192.0.2.1:10178');await sessions[0]!.close();await sessions[5]!.run(async()=>{});assert.deepEqual(released,['phone-0']);}finally{await Promise.all(sessions.map(session=>session.close()));store.close();}assert.equal(released.length,6);
}));

test('a lost Harmony input response retains native ownership even if dependent cleanup would succeed',async()=>isolated(async root=>{
 const store=new Store(path.join(root,'workspace'));await store.init();let releases=0,closed=0,inputs=0;const device:Device={id:'fixture-harmony',platform:'harmony',name:'Phone',kind:'physical',status:'device'};
 const allocator:DeviceAllocator={acquisitionScope:'lease-only',list:async()=>[device],acquire:async()=>async()=>{releases++;},open:(selected,ownership)=>new LocalDriverOwnership(ownership!,'harmony').bind({device:selected,launch:async()=>{},observe:async()=>{throw Error('No UI read');},act:async()=>{inputs++;throw new UnknownActionOutcomeError('Lost native ACK');},createRecording:()=>{throw Error('No recording');},close:async()=>{closed++;}})};
 const session=await DeviceSession.acquire(allocator,store,device);try{await assert.rejects(session.run(()=>session.driver.act({type:'observe'},{} as any)),UnknownActionOutcomeError);await assert.rejects(session.run(async()=>{inputs++;}),UnknownActionOutcomeError);await assert.rejects(session.close(),/unresolved/);assert.equal(inputs,1);assert.equal(releases,0);assert.equal(closed,0);const record=await store.get<any>('native-drivers',session.id),journal=await store.get<any>('device-sessions',session.id);assert.equal(record.remoteInputUnknown,true);assert.equal(record.uncertain,true);assert.equal(journal.unresolvedInput.nativeSessionId,session.id);assert.ok(journal.nativeOperation);}finally{store.close();}
}));

test('cold cleanup cannot reinterpret an interrupted Harmony scope as an idle native driver',async()=>isolated(async root=>{
 const store=new Store(path.join(root,'workspace'));await store.init();const device:Device={id:'cold-harmony',platform:'harmony',name:'Phone',kind:'physical',status:'device'},sessionId='session_1234567890abcdef',fakePid=99999999,lock=new DeviceLock();await lock.acquire(store,device.id,sessionId);
 const leaseFile=path.join(process.env.VILOX_DEVICE_LOCK_ROOT!,createHash('sha256').update(device.id).digest('hex')+'.json'),owner=JSON.parse(await readFile(leaseFile,'utf8'));owner.pid=fakePid;await writeFile(leaseFile,JSON.stringify(owner));
 await store.put('device-sessions',sessionId,{id:sessionId,device,ownerPid:fakePid,leaseOnly:true,nativeOperation:'native_call_1234567890abcdef',resources:[{name:'driver'}],updatedAt:new Date().toISOString()});await store.put('native-drivers',sessionId,{id:sessionId,sessionId,deviceId:device.id,ownerPid:fakePid,kind:'local-driver',backend:'harmony',state:'idle',active:[],uncertain:false,children:[],background:[]});
 const allocator:DeviceAllocator={list:async()=>[],open:()=>{throw Error('No driver dispatch');},acquire:async()=>{throw Error('No lease replacement');}};try{const result=await recoverDevice(store,allocator,owner.token);assert.equal(result.released,false);assert.match(result.unresolved.join(' '),/no completion proof/);assert.equal(JSON.parse(await readFile(leaseFile,'utf8')).token,owner.token);assert.equal((await store.get<any>('native-drivers',sessionId)).state,'idle');}finally{store.close();}
}));

test('execution receipts preserve the actual control generation and reject another device connection',()=>{
 const connection=harmony(),receipt={id:'execution_receipt_1234567890abcdef',attemptId:'attempt_1234567890abcdef',definitionHash:'a'.repeat(64),deviceId:connection.deviceId,deviceSessionId:'session_1234567890abcdef',controlConnection:connection,appIdentity:null,runtimeContext:null,installationContentVerified:false,network:null,createdAt:new Date().toISOString()};assert.equal(ExecutionReceiptSchema.parse(receipt).controlConnection!.generation,connection.generation);assert.equal(ExecutionReceiptSchema.safeParse({...receipt,deviceId:'another-phone'}).success,false);
});

test('code worker preparation uses the setup budget once, before independent short case budgets',async()=>isolated(async root=>{
 const store=new Store(path.join(root,'workspace'));await store.init();const appId='dev.vilox.fixture',device:Device={id:'worker-preparation',name:'Fixture',platform:'android',kind:'simulator',status:'device'},project=ProjectSchema.parse({id:'worker-preparation',name:'Worker preparation',platform:'android',appId,updatedAt:new Date().toISOString()});
 const cases=['first','second'].map(id=>({id,title:id,goal:'Prepared code body',mode:'code',codeHash:'a'.repeat(64),source:{file:'fixture.mjs',line:1,column:1},steps:[],checks:[]})),plan=await new TestPlanner(new WrightCorePolicy()).plan(project,TestRequestSchema.parse({id:'request_fixture',projectId:project.id,title:'Separate preparation',goal:'Do not charge worker cold start to either body',purpose:'probe',cases,createdAt:new Date().toISOString()}));
 let prepared=false,preparations=0,bodies=0,releases=0,observations=0;const execute:CodeExecutor=async(_test,runtime)=>{bodies++;await runtime.check(CheckSchema.parse({id:'foreground',kind:'foreground',description:'Prepared fixture App',expected:appId}));await runtime.assertValue!({description:'Worker is prepared before body',verdict:prepared?'passed':'failed',actual:String(prepared),expected:'true',soft:false,reason:'Independent setup-state observation'});};execute.prepare=async()=>{preparations++;await new Promise(resolve=>setTimeout(resolve,1500));prepared=true;};
 const driver:Driver={device,launch:async()=>{},observe:async()=>({id:'obs_fixture_'+(++observations),deviceId:device.id,appId,at:new Date().toISOString(),width:100,height:100,tree:'{}',treeComplete:true,treeScope:'all-unfiltered-windows',elements:[]}),act:async()=>{throw Error('No native input');},createRecording:()=>{throw Error('No recording');},close:async()=>{}};
 try{const spec=RunSpecSchema.parse({id:'run_fixture',projectId:project.id,planId:plan.id,deviceId:device.id,platform:'android',appId,caseIds:['first','second'],caseTimeoutMs:1000,setupTimeoutMs:10000,caseMaxActions:10,createdAt:new Date().toISOString()}),report=await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:{list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{releases++;}},executeCode:execute}).run(spec,project,plan);assert.equal(report.verdict,'passed',JSON.stringify(report));assert.equal(preparations,1);assert.equal(bodies,2);assert.equal(releases,1);}finally{store.close();}
}));
