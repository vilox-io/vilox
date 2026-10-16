import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,writeFile,readFile,readdir,rm,mkdir,symlink,chmod} from 'node:fs/promises';
import {createServer} from 'node:net';
import os from 'node:os';import path from 'node:path';
import {applicationOperation,describeApplicationOperations,parseApplicationCommand,type Driver} from '@vilox/device/integration';
import type {Action,Device,Element,Observation} from '@vilox/device/protocol';

function androidFixture(driver:Driver):Driver{
 const native=driver as Driver & {shell(args:string[],timeout?:number):Promise<Buffer>;adb?(args:string[],timeout?:number):Promise<Buffer>};
 return {...driver,platformTransport:{platform:'android',shell:(args,timeout)=>native.shell(args,timeout),adb:(args,timeout)=>{if(!native.adb)throw Error('Unexpected ADB call');return native.adb(args,timeout);}}};
}

const device:Device={id:'local',platform:'android',kind:'simulator',name:'Fixture',status:'device'};
await test('Android attaches to the native system window without resolving a Launcher and refuses missing or changed evidence',async()=>{
 const {AndroidDriver}=await import('@vilox/device/integration');
 for(const mode of ['stable','different','unavailable','locked'] as const){
  const driver=new AndroidDriver(device),calls:string[]=[];
  driver.shell=async args=>{calls.push(args.join(' '));if(args.join(' ')==='dumpsys window policy')return Buffer.from('showing='+(mode==='locked'?'true':'false'));if(mode==='unavailable'&&args.join(' ')==='dumpsys window')return Buffer.from('mCurrentFocus=Window{a u0 com.vivo.frameworkui/VivoUsbDialog}\ncur=200x250\nmRotation=0');throw Error('Unexpected App mutation '+args.join(' '));};
  (driver as any).treeReader.read=async()=>{if(mode==='unavailable')throw Error('Native root unavailable');return{unlocked:true,raw:'{}',format:'json',source:'vilox-helper',elements:[],treeComplete:true,warnings:[],deviceState:{appId:mode==='different'?'other.app':'com.vivo.frameworkui',width:200,height:250,rotation:0,snapshotId:'system-window',capturedAtMs:100}};};
  if(mode==='stable'){await driver.attach('com.vivo.frameworkui');assert.equal((await driver.observe({screenshot:false})).appId,'com.vivo.frameworkui');}
  else await assert.rejects(driver.attach('com.vivo.frameworkui'),mode==='different'?/Foreground App/:mode==='locked'?/锁屏/:/no native UI evidence/);
  assert.ok(calls.every(call=>call==='dumpsys window policy'||mode==='unavailable'&&call==='dumpsys window'));
 }
});
await test('Android attach retains native failure diagnostics in the public error without retrying or activating the App',async()=>{
 const {AndroidDriver}=await import('@vilox/device/integration');
 const {HelperReadError}=await import('../../packages/device/dist/android-tree.js');
 const {operationError}=await import('../errors.js');
 const driver=new AndroidDriver(device),calls:string[]=[];let reads=0;
 driver.shell=async args=>{calls.push(args.join(' '));if(args.join(' ')==='dumpsys window policy')return Buffer.from('showing=false');if(args.join(' ')==='dumpsys window')return Buffer.from('mCurrentFocus=Window{a u0 com.vivo.frameworkui/VivoUsbDialog}\ncur=200x250\nmRotation=0');throw Error('Unexpected App mutation '+args.join(' '));};
 const failure=new HelperReadError('READ_TIMEOUT','artemis-multi-window-tree',{rootMs:9,traversalMs:1500},['Android UI tree incomplete: CHILD_UNAVAILABLE at w12/0 child 2 (1)']);
 (driver as any).treeReader.read=async()=>{reads++;throw failure;};
 await assert.rejects(driver.attach('com.vivo.frameworkui'),(error:any)=>{
  const exposed=operationError(error),details=exposed.details as any;
  assert.equal(exposed.code,'OBSERVATION_UNAVAILABLE');assert.equal(exposed.retryable,false);
  assert.ok(exposed.message.includes(failure.message));assert.equal(details.treeError,failure.message);assert.equal(details.treeErrorCode,'READ_TIMEOUT');
  assert.equal(details.operation,'attach');assert.equal(details.deviceId,device.id);assert.equal(details.expectedAppId,'com.vivo.frameworkui');assert.equal(details.observedAppId,'com.vivo.frameworkui');
  assert.match(details.observationId,/^obs_/);assert.ok(Number.isFinite(details.timings.treeMs)&&details.timings.treeMs>=0);return true;
 });
 assert.equal(reads,1);assert.deepEqual(calls,['dumpsys window policy','dumpsys window']);
});
await test('iOS attaches through a bundle-less control session and checks the lock and exact foreground identity',async()=>{
 const {IosDriver}=await import('../../packages/device/dist/ios-wda.js');
 for(const mode of ['stable','different','locked'] as const){
  const selected:Device={...device,platform:'ios'},calls:string[]=[];
  const native={call:async(method:string,route:string,body?:any)=>{
   calls.push(method+' '+route);
   if(route==='/wda/locked')return{value:mode==='locked'};
   if(route==='/session'){assert.deepEqual(body.capabilities.alwaysMatch,{shouldTerminateApp:false});return{sessionId:'attached'};}
   if(route.endsWith('/appium/settings')){assert.equal(body.settings.respectSystemAlerts,true);assert.equal(body.settings.waitForIdleTimeout,0);return{value:null};}
   if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:mode==='different'?'other.app':'com.apple.springboard'}};
   if(method==='DELETE')return{value:null};throw Error('Unexpected App activation '+route);
  },close:async()=>{}};
  const driver=new IosDriver(selected,async()=>native);
  try{
   if(mode==='stable'){await driver.attach('com.apple.springboard');assert.equal((await driver.foreground()).appId,'com.apple.springboard');}
   else await assert.rejects(driver.attach('com.apple.springboard'),mode==='locked'?/锁屏/:/Foreground App/);
   assert.equal(calls.filter(call=>call==='POST /session').length,mode==='locked'?0:1);
  }finally{await driver.close();}
 }
});
await test('HarmonyOS attaches to the exact focused UiTest window without reading or starting an App ability',async()=>{
 const {HarmonyDriver}=await import('../../packages/device/dist/harmony.js');
 for(const mode of ['stable','different','ambiguous'] as const){
  const selected:Device={...device,platform:'harmony'},window=(bundleName:string)=>({attributes:{bounds:'[0,0][200,250]',focused:'true',bundleName},children:[]});
  const control={source:'harmony-uitest-cli' as const,ready:async()=>{},tree:async()=>({attributes:{bounds:'[0,0][200,250]'},children:mode==='ambiguous'?[window('org.example.system'),window('other.app')]:[window(mode==='different'?'other.app':'org.example.system')]}),screenshot:async()=>{throw Error('Unexpected screenshot');},click:async()=>{throw Error('Unexpected input');},doubleClick:async()=>{},longClick:async()=>{},swipe:async()=>{},back:async()=>{},inputText:async()=>{},close:async()=>{}};
  const driver=new HarmonyDriver(selected,()=>control);(driver as any).shell=async()=>{throw Error('Unexpected App ability mutation');};
  try{if(mode==='stable'){await driver.attach('org.example.system');assert.equal((await driver.observe({screenshot:false})).appId,'org.example.system');}else await assert.rejects(driver.attach('org.example.system'),mode==='different'?/Foreground App/:/ambiguous/);}finally{await driver.close();}
 }
});
await test('HDC_HOME supplies the toolchains directory and PATH is the only fallback command source',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-hdc-home-')),home=path.join(root,'toolchains'),pathDirectory=path.join(root,'path');
 const previous={home:process.env.HDC_HOME,path:process.env.PATH};
 try{
  await mkdir(home);await writeFile(path.join(home,process.platform==='win32'?'hdc.exe':'hdc'),'fixture');await chmod(path.join(home,process.platform==='win32'?'hdc.exe':'hdc'),0o700);
  await mkdir(pathDirectory);await writeFile(path.join(pathDirectory,process.platform==='win32'?'hdc.exe':'hdc'),'fixture');await chmod(path.join(pathDirectory,process.platform==='win32'?'hdc.exe':'hdc'),0o700);process.env.HDC_HOME=home;process.env.PATH=pathDirectory;
  const {hdcPath}=await import('@vilox/device/integration');assert.equal(await hdcPath(),path.join(home,process.platform==='win32'?'hdc.exe':'hdc'));
  delete process.env.HDC_HOME;assert.equal(await hdcPath(),path.join(pathDirectory,process.platform==='win32'?'hdc.exe':'hdc'));
 }finally{
  if(previous.home===undefined)delete process.env.HDC_HOME;else process.env.HDC_HOME=previous.home;
  if(previous.path===undefined)delete process.env.PATH;else process.env.PATH=previous.path;
  await rm(root,{recursive:true,force:true});
 }
});
await test('environment transactions restore exact absent rows after partial writes and retain cleanup when an external edit appears',async()=>{
 const {EnvironmentTransaction}=await import('@vilox/device/integration'),rows=new Map<string,string>(),operations:string[][]=[];let failKey:string|undefined;
 const driver=androidFixture({device,shell:async(args:string[])=>{operations.push(args);const [cmd,verb,namespace,key,value]=args;if(cmd!=='settings')throw Error('Unexpected native command');const name=namespace+':'+key;if(verb==='get')return Buffer.from(rows.get(name)??'null');if(key===failKey){failKey=undefined;throw Error('Native write interrupted');}if(verb==='put')rows.set(name,value!);else if(verb==='delete')rows.delete(name);return Buffer.from('');}} as unknown as Driver);
 const env=new EnvironmentTransaction(device,driver);failKey='transition_animation_scale';await assert.rejects(env.apply({fontScale:1.25,animationScale:0}),/interrupted/);assert.equal(rows.get('system:font_scale'),'1.25');await env.close();assert.equal(rows.size,0);assert.ok(operations.some(args=>args[1]==='delete'));
 const changed=new EnvironmentTransaction(device,driver);await changed.apply({fontScale:1.25});rows.set('system:font_scale','2');await assert.rejects(changed.close(),/restoration is incomplete/);assert.equal(rows.get('system:font_scale'),'2','An independent device edit must survive');
});

await test('native performance rejects PID reuse, missing process data and foreign crash records',async()=>{
 const {diagnosticOperation,parseAndroidExitRecords,parseIpsCrash,parseHarmonyFaultlog}=await import('@vilox/device/integration');let reused=false,identityReads=0;
 const proc=(start:number)=>'40 (dev.vilox.demo) S '+Array.from({length:49},(_,i)=>String(i===18?start:0)).join(' ');
 const driver=androidFixture({device,shell:async(args:string[])=>{
  const key=args.join(' ');if(key==='pidof dev.vilox.demo'){identityReads++;return Buffer.from('40');}if(key==='am get-current-user')return Buffer.from('0');if(key==='cat /proc/40/cmdline')return Buffer.from('dev.vilox.demo\0');if(key==='cat /proc/40/stat')return Buffer.from(proc(reused&&identityReads>1?200:100));if(key==='cat /proc/40/status')return Buffer.from('Uid:\t10042\t10042\t10042\t10042\nVmRSS:\t1024 kB\nVmHWM:\t2048 kB\n');if(key==='dumpsys meminfo 40')return Buffer.from('** MEMINFO in pid 40 [dev.vilox.demo] **\nTOTAL PSS: 512\n');throw Error(key);
 }} as unknown as Driver);
 const request={operation:'perf.sample',deviceId:device.id,appId:'dev.vilox.demo'};const memory=await diagnosticOperation(device,driver,request) as any;assert.deepEqual(memory.metrics,{rssKb:1024,peakRssKb:2048,pssKb:512});assert.equal(memory.process.startIdentity,'100');identityReads=0;reused=true;await assert.rejects(diagnosticOperation(device,driver,request),/Process changed/);
 const raw='ACTIVITY MANAGER PROCESS EXIT INFO (dumpsys activity exit-info)\npackage: dev.vilox.demo\nApplicationExitInfo #0:\ntimestamp=2026-10-07 10:00:00.000 pid=40 realUid=10042 packageUid=10042 user=0\nprocess=dev.vilox.demo reason=4 (CRASH) subreason=0 (UNKNOWN)\n';
 const crashes=parseAndroidExitRecords(raw,'dev.vilox.demo',Date.parse('2026-10-07T09:00:00Z'),Date.parse('2026-10-07T11:00:00Z'),'+00:00');assert.equal(crashes.length,1);assert.equal(crashes[0]!.pid,40);assert.equal(parseAndroidExitRecords(raw,'dev.vilox.demo',Date.parse('2026-10-07T11:00:00Z'),Date.parse('2026-10-07T12:00:00Z'),'+00:00').length,0);assert.throws(()=>parseAndroidExitRecords(raw.replace('pid=40','pid=?'),'dev.vilox.demo',0,Infinity,'+00:00'),/incomplete/);
 const ips=JSON.stringify({timestamp:'2026-10-07T10:00:00Z'})+'\n'+JSON.stringify({bundleInfo:{CFBundleIdentifier:'dev.vilox.demo'},pid:40,procPath:'/App/ViloxDemo',procLaunch:'2026-10-07T09:00:00Z',captureTime:'2026-10-07T10:00:00Z',exception:{type:'EXC_BAD_ACCESS'}});assert.equal(parseIpsCrash(ips,'dev.vilox.demo')!.pid,40);assert.equal(parseIpsCrash(ips,'foreign.app'),undefined);
 const harmony='Process name: dev.vilox.demo\nPid: 40\nUid: 10042\nTimestamp: 2026-10-07 10:00:00.000\nReason: SIGSEGV\n';assert.equal(parseHarmonyFaultlog(harmony,'dev.vilox.demo','+00:00')!.pid,40);assert.equal(parseHarmonyFaultlog(harmony,'foreign.app','+00:00'),undefined);
});

await test('Activity Monitor binds exact native process references and never matches merely by name',async()=>{
 const {parseActivityMonitor}=await import('@vilox/device/integration');
 const xml='<trace-query-result><node><schema name="activity-monitor-process-live"><col><mnemonic>start</mnemonic></col><col><mnemonic>process</mnemonic></col><col><mnemonic>memory-real</mnemonic></col><col><mnemonic>pid</mnemonic></col></schema><row><start-time>100</start-time><process id="process-40"><pid>40</pid></process><size-in-bytes id="size-1">1048576</size-in-bytes><pid>40</pid></row><row><start-time>200</start-time><process ref="process-40"/><size-in-bytes ref="size-1"/><pid>40</pid></row></node></trace-query-result>';
 assert.deepEqual(parseActivityMonitor(xml,40).map(s=>s.rssKb),[1024,1024]);assert.throws(()=>parseActivityMonitor(xml,41),/incomplete/);assert.throws(()=>parseActivityMonitor(xml.replace('memory-real','missing'),40),/columns/);
});
await test('parent touch regions exclude nested controls without hiding readable or scrollable content',async()=>{
 const {targetRect,targetGeometry,scrollRect}=await import('@vilox/device/integration');
 const parent:Element={id:'row',nativeId:'row',resourceId:'row',text:'Row',description:'',className:'Cell',clickable:true,scrollable:true,enabled:true,visible:true,bounds:[20,40,120,140]};
 const container:Element={...parent,id:'content',nativeId:'content',resourceId:'content',parentId:'row',clickable:false,scrollable:false};
 const child:Element={...container,id:'button',nativeId:'button',resourceId:'button',parentId:'content',className:'Button',clickable:true,bounds:[55,75,85,105]};
 const frame:Observation={id:'frame',deviceId:device.id,at:new Date().toISOString(),appId:'dev.vilox.demo',width:200,height:250,tree:'{}',elements:[parent,container,child]};
 const rect=targetRect(parent,frame,'touch')!;const x=Math.round((rect[0]+rect[2])/2),y=Math.round((rect[1]+rect[3])/2);
 assert.ok(x<child.bounds[0]||x>=child.bounds[2]||y<child.bounds[1]||y>=child.bounds[3]);
 assert.deepEqual(targetGeometry(parent,frame,'touch').blockerIds,['button']);
 assert.deepEqual(targetRect(parent,frame),parent.bounds);assert.deepEqual(scrollRect(parent,frame),parent.bounds);
 for(const state of [{clickable:false},{enabled:false},{visible:false}])assert.deepEqual(targetRect(parent,{...frame,elements:[parent,{...child,parentId:'row',...state}]},'touch'),parent.bounds);
 const covered={...frame,elements:[parent,{...child,parentId:'row',bounds:parent.bounds}]};
 assert.equal(targetGeometry(parent,covered,'touch').reason,'occluded');assert.deepEqual(targetRect(parent,covered),parent.bounds);
 const narrow={...parent,bounds:[0,0,1,20] as Element['bounds']},rounded={...frame,elements:[narrow,{...child,parentId:'row',bounds:[0,0,.5,20] as Element['bounds']}]};
 assert.equal(targetRect(narrow,rounded,'touch'),undefined,'Rounding cannot move the dispatch point outside its unblocked region');
});
await test('three native drivers dispatch parent touches outside child controls and reject fully covered targets',async()=>{
 const {AndroidDriver}=await import('@vilox/device/integration'),{HarmonyDriver}=await import('../../packages/device/dist/harmony.js'),{IosDriver}=await import('../../packages/device/dist/ios-wda.js');
 const parent:Element={id:'row',nativeId:'native-row',resourceId:'row',text:'Row',description:'Row',className:'Cell',clickable:true,enabled:true,visible:true,bounds:[20,40,120,140]};
 const child:Element={...parent,id:'button',nativeId:'button',resourceId:'button',parentId:'row',className:'Button',bounds:[55,75,85,105]};
 for(const platform of ['android','harmony','ios'] as const){
  const selected:Device={...device,platform},mutations:{type:string;x:number;y:number;duration?:number}[]=[];
  let covered=false;
  const observed:Observation={id:'frame',deviceId:selected.id,at:new Date().toISOString(),appId:'dev.vilox.demo',width:200,height:250,tree:'{}',deviceSnapshotId:'native',elements:[parent,child]};
  let driver:Driver & {close():Promise<void>};
  if(platform==='android'){
   const android=new AndroidDriver(selected);(android as any).treeReader.action=async(body:any)=>{mutations.push({type:body.type,x:body.x,y:body.y,duration:body.durationMs});assert.deepEqual(body.bounds,parent.bounds);assert.equal(body.nativeId,parent.nativeId);return true;};
   android.shell=async()=>{throw Error('Unexpected shell mutation');};driver=android;
  }else if(platform==='harmony')driver=new HarmonyDriver(selected,()=>({source:'harmony-uitest-cli',ready:async()=>{},tree:async()=>{throw Error('Unexpected native tree');},screenshot:async()=>{throw Error('Unexpected screenshot');},click:async(_app,x,y)=>{mutations.push({type:'tap',x,y});},doubleClick:async(_app,x,y)=>{mutations.push({type:'double_tap',x,y});},longClick:async(_app,x,y,duration)=>{mutations.push({type:'long_press',x,y,duration});},swipe:async()=>{throw Error('Unexpected swipe');},back:async()=>{throw Error('Unexpected back');},inputText:async()=>{throw Error('Unexpected input');},close:async()=>{}}));
  else{
   const native={call:async(method:string,route:string,body?:any)=>{
    if(route==='/wda/locked')return{value:false};if(route==='/session')return{sessionId:'owned'};if(route.endsWith('/appium/settings'))return{value:null};if(route.endsWith('/wda/apps/state'))return{value:4};if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:observed.appId}};
    if(route.endsWith('/elements'))return{value:[{ELEMENT:'native-row'}]};if(route.endsWith('/element/native-row/rect'))return{value:{x:23,y:42,width:100,height:100}};
    const action=route.match(/\/wda\/element\/native-row\/(tap|doubleTap|touchAndHold)$/);
    if(action){assert.equal(method,'POST');mutations.push({type:action[1]==='tap'?'tap':action[1]==='doubleTap'?'double_tap':'long_press',x:body.x+23,y:body.y+42,duration:body.duration===undefined?undefined:body.duration*1000});return{value:null};}
    if(method==='DELETE')return{value:null};throw Error('Unexpected WDA request: '+route);
   },close:async()=>{}};
   const ios=new IosDriver(selected,async()=>native);await ios.launch(observed.appId);driver=ios;
  }
  driver.observe=async()=>({...observed,id:'fresh',at:new Date().toISOString(),elements:[parent,covered?{...child,bounds:parent.bounds}:child]});
  try{
   for(const type of ['tap','long_press','double_tap'] as const){
    const action:Action=type==='long_press'?{type,observationId:observed.id,elementId:parent.id,durationMs:800}:{type,observationId:observed.id,elementId:parent.id};
    await driver.act(action,observed);const last=mutations.at(-1)!;assert.equal(last.type,type);assert.deepEqual([last.x,last.y],[70,58],'Small native rect drift must not shift the selected point');
    assert.ok(last.x>=20&&last.x<120&&last.y>=40&&last.y<140);assert.ok(last.x<55||last.x>=85||last.y<75||last.y>=105,platform+' must avoid the child');if(type==='long_press')assert.equal(last.duration,800);
    covered=true;const count=mutations.length;await assert.rejects(driver.act(action,observed),/independent touch region/);assert.equal(mutations.length,count,'Covered targets never reach native mutation');covered=false;
   }
   assert.equal(mutations.length,3);
   const controller=new AbortController();driver.observe=async()=>{controller.abort(Error('Cancelled during native revalidation'));return{...observed,id:'cancelled-fresh',at:new Date().toISOString()};};
   await assert.rejects(driver.act({type:'tap',observationId:observed.id,elementId:parent.id},observed,{deadline:Infinity,signal:controller.signal}),error=>error instanceof Error&&(error as any).dispatched===false);
   assert.equal(mutations.length,3,'Cancellation during revalidation cannot dispatch a native touch');
  }finally{await driver.close();}
 }
});
await test('iOS text taps send the validated point instead of delegating the hit point to XCTest',async()=>{
 const {IosDriver}=await import('../../packages/device/dist/ios-wda.js'),selected:Device={...device,platform:'ios'},appId='dev.vilox.demo';
 const text:Element={id:'title',nativeId:'native-title',resourceId:'',text:'Ad title',description:'Ad title',className:'StaticText',clickable:false,visible:true,enabled:true,bounds:[192,183,366,200]};
 const observed:Observation={id:'current',deviceId:selected.id,at:new Date().toISOString(),appId,width:390,height:844,tree:'{}',elements:[text]};let taps=0;
 const native={call:async(method:string,route:string,body?:any)=>{
  if(route==='/wda/locked')return{value:false};
  if(route==='/session'){assert.equal(body.capabilities.alwaysMatch.waitForIdleTimeout,0);assert.equal(body.capabilities.alwaysMatch.forceAppLaunch,false);assert.equal(body.capabilities.alwaysMatch.shouldTerminateApp,false);return{sessionId:'owned'};}
  if(route.endsWith('/appium/settings')){assert.equal(body.settings.respectSystemAlerts,true);assert.equal(body.settings.animationCoolOffTimeout,0);return{value:null};}
  if(route.endsWith('/wda/apps/state'))return{value:4};if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:appId}};
  if(route.endsWith('/elements'))return{value:[{ELEMENT:'native-title'}]};
  if(route.endsWith('/element/native-title/rect'))return{value:{x:194,y:184,width:174,height:17}};
  if(route.endsWith('/wda/element/native-title/tap')){assert.equal(method,'POST');assert.deepEqual(body,{x:85,y:8});taps++;return{value:null};}
  if(method==='DELETE')return{value:null};throw Error('Unexpected native request: '+route);
 },close:async()=>{}};
 const driver=new IosDriver(selected,async()=>native);assert.deepEqual(await driver.launch(appId),{mode:'activated'});driver.observe=async()=>observed;
 try{await driver.act({type:'tap',observationId:observed.id,elementId:text.id},observed);assert.equal(taps,1);}finally{await driver.close();}
});

await test('Android pre-input transitions reject before dispatch while post-input reads keep an unknown outcome',async()=>{
 const {AndroidDriver,ObservationUnavailableError,TargetChangedError}=await import('@vilox/device/integration');
 const target:Element={id:'field',nativeId:'field',resourceId:'field',text:'',description:'',className:'EditText',editable:true,clickable:true,scrollable:true,enabled:true,visible:true,bounds:[10,10,90,90]};
 const observed:Observation={id:'before',deviceId:device.id,at:new Date().toISOString(),appId:'dev.vilox.demo',width:100,height:100,tree:'{}',elements:[target]};
 const driver=new AndroidDriver(device),mutations:string[]=[];
 (driver as any).treeReader.action=async()=>{mutations.push('helper input');return true;};
 driver.shell=async()=>{mutations.push('shell input');throw Error('Unexpected dispatch');};
 const transition=new ObservationUnavailableError('READ_MOVING; phase=validate-root');
 const requests:Action[]=[
  {type:'tap',observationId:observed.id,elementId:target.id},
  {type:'fill',observationId:observed.id,elementId:target.id,text:'test'},
  {type:'append',observationId:observed.id,elementId:target.id,text:'test'},
  {type:'scroll',observationId:observed.id,elementId:target.id,direction:'up',distance:.5,durationMs:350},
  {type:'press',observationId:observed.id,key:'Enter'},
  {type:'type',observationId:observed.id,text:'test'},
  {type:'back',observationId:observed.id},
  {type:'background',observationId:observed.id,milliseconds:0},
  {type:'open_url',observationId:observed.id,url:'https://vilox.invalid/'},
 ];
 try{
  driver.observe=async()=>{throw transition;};
  for(const action of requests)await assert.rejects(driver.act(action,observed),(error:any)=>error instanceof TargetChangedError&&error.dispatched===false);
  assert.equal(mutations.length,0);
  const transport=new Error('Snapshot transport lost');driver.observe=async()=>{throw transport;};
  await assert.rejects(driver.act(requests[0]!,observed),error=>error===transport,'An unconfirmed transport failure cannot become a retryable page transition');
  let reads=0;driver.observe=async()=>{if(++reads===1)return observed;throw transition;};
  driver.shell=async args=>{if(args[0]==='cmd')return Buffer.from('dev.vilox.launcher/.Home');if(args.join(' ')==='input keyevent 3'){mutations.push('Home');return Buffer.from('');}throw Error('Unexpected command');};
  driver.screenState=async()=>({locked:false} as any);
  await assert.rejects(driver.act({type:'background',observationId:observed.id,milliseconds:0},observed),error=>error===transition);
  assert.deepEqual(mutations,['Home'],'A read after native input must not authorize another dispatch');
 }finally{await driver.close();}
});
await test('iOS compound SwiftUI switches keep the labelled locator and hit only their unique matching native control',async()=>{
 const {IosDriver,wdaElements}=await import('../../packages/device/dist/ios-wda.js'),{targetGeometry}=await import('@vilox/device/integration');
 const selected:Device={...device,platform:'ios'},appId='dev.vilox.demo',mutations:{route:string;body:{x:number;y:number};absolute:{x:number;y:number}}[]=[];let drift=0;
 // The saved iOS 27 hierarchy exposes a labelled 362-point row and a nested
 // 63-point anonymous Switch, whose frame extends one point above the row.
 const raw=(checked=false)=>({type:'Application',rect:{x:0,y:0,width:402,height:874},children:[{type:'ScrollView',rect:{x:0,y:0,width:402,height:874},isVisible:'1',isEnabled:'1',children:[{
  type:'Switch',nativeId:'native-labelled-switch',rawIdentifier:'vilox-toggle',label:'Enabled',rawValue:checked?'1':'0',isVisible:'1',isEnabled:'1',rect:{x:20,y:792,width:362,height:28},children:[
   {type:'StaticText',nativeId:'label-native',label:'Enabled',isVisible:'1',isEnabled:'1',rect:{x:20,y:795,width:62,height:22}},
   {type:'Switch',nativeId:'leaf-native',rawIdentifier:null,label:null,rawValue:checked?'1':'0',isVisible:'1',isEnabled:'1',rect:{x:321,y:791,width:63,height:29}},
  ],
 }]}]});
 const observe=(tree:unknown,id='switch-observation'):Observation=>({id,deviceId:selected.id,at:new Date().toISOString(),appId,width:402,height:874,tree:JSON.stringify(tree),treeComplete:true,visibilityModel:'per-node',elements:wdaElements(tree)});
 let current=observe(raw());
 const native={call:async(method:string,route:string,body?:any)=>{
  if(route==='/wda/locked')return{value:false};if(route==='/session')return{sessionId:'owned'};if(route.endsWith('/appium/settings'))return{value:null};if(route.endsWith('/wda/apps/state'))return{value:4};if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:appId}};
  if(route.endsWith('/elements')){assert.match(body.value,/name == "vilox-toggle"/);return{value:[{ELEMENT:'native-labelled-switch'}]};}
  if(route.endsWith('/element/native-labelled-switch/rect'))return{value:{x:20+drift,y:792+drift,width:362,height:28}};
  if(route.endsWith('/wda/element/native-labelled-switch/tap')){assert.equal(method,'POST');mutations.push({route,body,absolute:{x:body.x+20+drift,y:body.y+792+drift}});return{value:null};}
  throw Error('Unexpected WDA dispatch: '+route);
 },close:async()=>{}};
 const driver=new IosDriver(selected,async()=>native);await driver.launch(appId);driver.observe=async()=>current;
 try{
  for(const checked of [false,true]){
   current=observe(raw(checked));const target=current.elements.find(element=>element.resourceId==='vilox-toggle')!,leaf=current.elements.find(element=>element.nativeId==='leaf-native')!;
   assert.deepEqual(targetGeometry(target,current,'touch').blockerIds,[leaf.id],'The generic nested-control protection stays intact');
   await driver.act({type:'tap',observationId:current.id,elementId:target.id},current);
   assert.deepEqual(mutations.at(-1)!.absolute,{x:353,y:806});assert.ok(mutations.at(-1)!.absolute.x>=leaf.bounds[0]&&mutations.at(-1)!.absolute.x<leaf.bounds[2]);drift=2;
  }
  const before=mutations.length;
  for(const invalid of ['multiple','different-state','different-type','identified-child','disabled-child','hidden-child']){
   const tree=raw(),container=tree.children[0]!.children[0]!,leaf=container.children[1]!;
   if(invalid==='multiple')container.children.push({...leaf,nativeId:'other-leaf',rect:{x:240,y:791,width:63,height:29}});
   if(invalid==='different-state')leaf.rawValue='1';
   if(invalid==='different-type')leaf.type='Button';
   if(invalid==='identified-child')leaf.rawIdentifier='independent-toggle' as any;
   if(invalid==='disabled-child')leaf.isEnabled='0';if(invalid==='hidden-child')leaf.isVisible='0';
   current=observe(tree);const target=current.elements.find(element=>element.resourceId==='vilox-toggle')!;
   await assert.rejects(driver.act({type:'tap',observationId:current.id,elementId:target.id},current),/Composite iOS Switch/);assert.equal(mutations.length,before,invalid+' must not dispatch');
  }
  const previous=observe(raw()),changed=raw();changed.children[0]!.children[0]!.children[1]!.nativeId='replacement-leaf';current=observe(changed,'replacement-observation');
  await assert.rejects(driver.act({type:'tap',observationId:previous.id,elementId:previous.elements.find(element=>element.resourceId==='vilox-toggle')!.id},previous),(error:any)=>error.code==='TARGET_CHANGED'&&error.dispatched===false);assert.equal(mutations.length,before);
 }finally{await driver.close();}
});

await test('iOS launch waits for native foreground without dispatching another launch',async()=>{
 const {IosDriver}=await import('../../packages/device/dist/ios-wda.js');
 for(const exited of [false,true]){
  let launches=0,reads=0;
  const native={call:async(_method:string,route:string)=>{
   if(route==='/wda/locked')return{value:false};
   if(route==='/session'){launches++;return{sessionId:'owned'};}
   if(route.endsWith('/appium/settings'))return{value:null};
   if(route.endsWith('/wda/apps/state'))return{value:exited?1:++reads===1?3:4};
   if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:reads<2?'com.apple.springboard':'dev.vilox.demo'}};
   if(_method==='DELETE')return{value:null};
   throw Error('Unexpected WDA request: '+route);
  },close:async()=>{}};
  const driver=new IosDriver({id:'phone',platform:'ios',kind:'physical',name:'iPhone',status:'device'},async()=>native);
  try{if(exited)await assert.rejects(driver.launch('dev.vilox.demo'),/exited/);else await driver.launch('dev.vilox.demo');assert.equal(launches,1);assert.equal(reads,exited?0:2);}
  finally{await driver.close();}
 }
});
await test('physical iOS clipboard writes once and restores foreground after verification failure',async()=>{
 const {IosDriver}=await import('../../packages/device/dist/ios-wda.js');
 for(const mismatch of [false,true]){
  const calls:{route:string;body:any}[]=[];let foreground='dev.vilox.demo',text='';
  const native={runnerBundleId:'dev.vilox.runner',call:async(_method:string,route:string,body?:any)=>{
   calls.push({route,body});
   if(route==='/session')return{sessionId:'owned'};
   if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:foreground}};
   if(route.endsWith('/wda/apps/activate')){foreground=body.bundleId;return{value:null};}
   if(route==='/wda/setPasteboard'){text=Buffer.from(body.content,'base64').toString('utf8');return{value:null};}
   if(route==='/wda/getPasteboard')return{value:Buffer.from(mismatch?'different':text).toString('base64')};
   throw Error('Unexpected WDA request: '+route);
  },close:async()=>{}};
  const phone:Device={id:'phone',platform:'ios',kind:'physical',name:'iPhone',status:'device'};
  const driver=new IosDriver(phone,async()=>native);
  try{
   await assert.rejects(driver.system({operation:'clipboard.write',deviceId:phone.id,text:'Vilox 中文'}),/foreground:true/);
   assert.equal(calls.some(call=>call.route.endsWith('/wda/apps/activate')||call.route==='/wda/setPasteboard'),false);
   const operation=driver.system({operation:'clipboard.write',deviceId:phone.id,text:'Vilox 中文',foreground:true});
   if(mismatch)await assert.rejects(operation,/readback differs/);else assert.deepEqual(await operation,{verified:true});
   assert.equal(calls.filter(call=>call.route==='/wda/setPasteboard').length,1);
   assert.equal(foreground,'dev.vilox.demo');
   assert.deepEqual(calls.filter(call=>call.route.endsWith('/wda/apps/activate')).map(call=>call.body.bundleId),['dev.vilox.runner','dev.vilox.demo']);
  }finally{await driver.close();}
 }
});
await test('iOS append and focused type confirm each new text prefix without clearing or replaying it',async()=>{
 const {IosDriver}=await import('../../packages/device/dist/ios-wda.js'),selected:Device={...device,platform:'ios'},appId='dev.vilox.demo';let text='first',writes=0;
 const field=():Element=>({id:'field',nativeId:'native-field',resourceId:'input',text,textAvailable:true,description:'Input',className:'TextField',role:'textbox',clickable:true,editable:true,focused:true,visible:true,enabled:true,bounds:[0,0,200,60]});
 const observed=():Observation=>({id:'input-observation-'+writes,deviceId:selected.id,at:new Date().toISOString(),appId,width:200,height:400,tree:'{}',treeComplete:true,elements:[field()]});
 const native={call:async(method:string,route:string,body?:any)=>{
  if(route==='/wda/locked')return{value:false};if(route==='/session')return{sessionId:'owned'};if(route.endsWith('/appium/settings'))return{value:null};if(route.endsWith('/wda/apps/state'))return{value:4};if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:appId}};
  if(route.endsWith('/elements'))return{value:[{ELEMENT:'native-field'}]};if(route.endsWith('/element/native-field/rect'))return{value:{x:0,y:0,width:200,height:60}};
  if(route.endsWith('/element/native-field/value')){assert.equal(method,'POST');assert.equal(body.frequency,60);text+=body.text;writes++;return{value:null};}
  if(method==='DELETE')return{value:null};throw Error('Unexpected WDA request: '+route);
 },close:async()=>{}};
 const driver=new IosDriver(selected,async()=>native);await driver.launch(appId);driver.observe=async()=>observed();
 try{let before=observed();await driver.act({type:'append',observationId:before.id,elementId:'field',text:'-second'},before);assert.equal(text,'first-second');before=observed();await driver.act({type:'type',observationId:before.id,text:'-third'},before);assert.equal(text,'first-second-third');assert.equal(writes,2);}
 finally{await driver.close();}
});

type IosInputFixtureMode='normal'|'missing_uid'|'duplicate_uid'|'lookup_changed'|'replaced_after_clear'|'ancestry_changed'|'duplicate_after_clear'|'lookup_changed_after_clear'|'wrong_readback'|'locked_after_clear'|'channel_missing_after_clear'|'locked_after_value'|'channel_missing_after_value';
async function iosInputFixture(mode:IosInputFixtureMode='normal',identity:{resourceId?:string;description?:string;placeholder?:string;valueLabel?:boolean;secure?:boolean}={placeholder:'Name'},options:{initialText?:string;afterClear?:()=>Promise<void>}={}){
 const {IosDriver}=await import('../../packages/device/dist/ios-wda.js'),selected:Device={...device,platform:'ios'},appId='dev.vilox.demo';let text=options.initialText??'existing',uid:string|undefined=mode==='missing_uid'?undefined:'native-field',parentUid='native-parent',writes=0,clears=0,confirmationReads=0;
 const mutations:Array<{type:string;text?:string;frequency?:number;timeoutMs?:number}>=[];
 const observed=():Observation=>{
  const parent:Element={id:'parent',nativeId:parentUid,resourceId:'window',className:'Window',text:`Window value: ${text}`,description:`Window label: ${text}`,clickable:false,visible:true,enabled:true,bounds:[0,0,200,400]},field:Element={id:'field',parentId:parent.id,nativeId:uid,resourceId:identity.resourceId??'',text:identity.secure?'':text,textAvailable:!identity.secure,password:identity.secure===true,description:identity.valueLabel?text:identity.description??'',placeholder:identity.placeholder,className:identity.secure?'SecureTextField':'TextField',role:'textbox',clickable:true,editable:true,focused:true,visible:true,enabled:true,bounds:[0,0,200,60]};
  return{id:`input-${writes}-${clears}`,deviceId:selected.id,at:new Date().toISOString(),appId:mode==='wrong_readback'&&writes&&++confirmationReads>1?'dev.foreign.app':appId,width:200,height:400,tree:'{}',treeComplete:true,elements:[parent,field,...(mode==='duplicate_uid'||mode==='duplicate_after_clear'&&clears?[{...field,id:'duplicate',bounds:[0,100,200,160] as Element['bounds']}]:[])]};
 };
 const native={call:async(method:string,route:string,body?:any,_signal?:AbortSignal,timeoutMs?:number)=>{
  if(route==='/wda/locked')return{value:false};if(route==='/session')return{sessionId:'owned'};if(route.endsWith('/appium/settings'))return{value:null};if(route.endsWith('/wda/apps/state'))return{value:4};if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:appId}};
  if(route.endsWith('/elements'))return{value:[{ELEMENT:mode==='lookup_changed'||mode==='lookup_changed_after_clear'&&clears?'replacement':uid}]};
  if(route.endsWith('/rect'))return{value:{x:0,y:0,width:200,height:60}};
  if(route.endsWith('/clear')){mutations.push({type:'clear',timeoutMs});text='';clears++;if(mode==='replaced_after_clear')uid='replacement';if(mode==='ancestry_changed')parentUid='new-parent';await options.afterClear?.();return{value:null};}
  if(route.endsWith('/value')){mutations.push({type:'value',text:body.text,frequency:body.frequency});text+=body.text+(mode==='wrong_readback'?' extra':'');writes++;return{value:null};}
  if(method==='DELETE')return{value:null};throw Error('Unexpected WDA request: '+route);
 },close:async()=>{}};
 const driver=new IosDriver(selected,async()=>native);await driver.launch(appId);driver.observe=async()=>{if(clears&&(mode==='locked_after_clear'||mode==='channel_missing_after_clear')||writes&&(mode==='locked_after_value'||mode==='channel_missing_after_value')){const {ActionRejectedError}=await import('@vilox/device/integration');throw new ActionRejectedError(mode.startsWith('locked')?'iPhone is locked':'Native iOS snapshot has no declared full raw-value channel');}return observed();};
 return{driver,observed,mutations,value:()=>text};
}

await test('iOS cancellation after clear waits for its ACK and never dispatches replacement text',async()=>{
 const {UnknownActionOutcomeError}=await import('@vilox/device/integration'),controller=new AbortController();
 let acknowledge!:()=>void,clearStarted!:()=>void,settled=false;
 const ack=new Promise<void>(resolve=>{acknowledge=resolve;}),started=new Promise<void>(resolve=>{clearStarted=resolve;});
 const {driver,observed,mutations}=await iosInputFixture('normal',undefined,{afterClear:async()=>{clearStarted();await ack;}});
 try{
  const before=observed(),entering=driver.act({type:'fill',observationId:before.id,elementId:'field',text:'replacement'},before,{signal:controller.signal,deadline:Infinity});
  const result=assert.rejects(entering,UnknownActionOutcomeError).finally(()=>{settled=true;});
  await started;controller.abort(Error('Cancelled by caller'));await new Promise(resolve=>setTimeout(resolve,5));
  assert.equal(settled,false,'An admitted native clear must settle before the driver returns');
  acknowledge();await result;assert.deepEqual(mutations.map(call=>call.type),['clear']);
 }finally{acknowledge();await driver.close();}
});

await test('iOS expired action revalidation cannot clear or type after its deadline',async()=>{
 const {ActionRejectedError}=await import('@vilox/device/integration'),{driver,observed,mutations}=await iosInputFixture();
 let release!:()=>void;const gate=new Promise<void>(resolve=>{release=resolve;});
 driver.observe=async()=>{await gate;return observed();};
 try{
  const before=observed(),entering=driver.act({type:'fill',observationId:before.id,elementId:'field',text:'replacement'},before,{signal:new AbortController().signal,deadline:Date.now()+20});
  const result=assert.rejects(entering,ActionRejectedError);await new Promise(resolve=>setTimeout(resolve,30));release();await result;assert.deepEqual(mutations,[]);
 }finally{release();await driver.close();}
});

await test('iOS filling an empty readable field types once without redundant clear and verifies exact text',async()=>{
 const {driver,observed,mutations,value}=await iosInputFixture('normal',undefined,{initialText:''});
 try{const before=observed();await driver.act({type:'fill',observationId:before.id,elementId:'field',text:'Vilox 中文👩‍🚀'},before);assert.equal(value(),'Vilox 中文👩‍🚀');assert.deepEqual(mutations.map(call=>call.type),['value']);}
 finally{await driver.close();}
});

await test('iOS input binds the native instance independently of editable value, label and observation references',async()=>{
 for(const identity of [{placeholder:'Name'},{description:'Input label'},{resourceId:'input',description:'Input'},{placeholder:'Name',valueLabel:true}]){
  const fixture=await iosInputFixture('normal',identity),{driver,observed,mutations}=fixture;
  try{
   const fill=async(text:string)=>{const before=observed();await driver.act({type:'fill',observationId:before.id,elementId:'field',text},before);};
   await fill('Vilox 中文👩‍🚀');let before=observed();await driver.act({type:'append',observationId:before.id,elementId:'field',text:'-追加'},before);
   before=observed();await driver.act({type:'type',observationId:before.id,text:'!'},before);assert.equal(fixture.value(),'Vilox 中文👩‍🚀-追加!');
   await fill('replacement');assert.equal(fixture.value(),'replacement');assert.equal(mutations.filter(call=>call.type==='clear').length,2);assert.ok(mutations.filter(call=>call.type==='clear').every(call=>call.timeoutMs!>=25000));assert.ok(mutations.filter(call=>call.type==='value').every(call=>call.frequency===60));
  }finally{await driver.close();}
 }
});

await test('iOS missing, duplicate and changed lookup identities reject before any clear or value input',async()=>{
 const {ActionRejectedError}=await import('@vilox/device/integration');
 for(const mode of ['missing_uid','duplicate_uid','lookup_changed'] as const){
  const {driver,observed,mutations,value}=await iosInputFixture(mode);
  try{const before=observed();await assert.rejects(driver.act({type:'fill',observationId:before.id,elementId:'field',text:'new'},before),error=>error instanceof ActionRejectedError);assert.deepEqual(mutations,[]);assert.equal(value(),'existing');}
  finally{await driver.close();}
 }
});

await test('iOS cannot rebind a replaced or ambiguous field after clearing it',async()=>{
 const {ActionRejectedError}=await import('@vilox/device/integration');
 for(const mode of ['replaced_after_clear','ancestry_changed','duplicate_after_clear','lookup_changed_after_clear'] as const){
  const {driver,observed,mutations,value}=await iosInputFixture(mode);
  try{const before=observed();await assert.rejects(driver.act({type:'fill',observationId:before.id,elementId:'field',text:'new'},before),error=>!(error instanceof ActionRejectedError)&&/binding|bound/.test((error as Error).message));assert.deepEqual(mutations.map(call=>call.type),['clear']);assert.equal(value(),'');}
  finally{await driver.close();}
 }
});

await test('iOS exact input readback rejects extra content without resubmitting accepted text',async()=>{
 const {driver,observed,mutations}=await iosInputFixture('wrong_readback');
 try{const before=observed();await assert.rejects(driver.act({type:'append',observationId:before.id,elementId:'field',text:'-new'},before),/system interruption/);assert.deepEqual(mutations.map(call=>call.type),['value']);}
 finally{await driver.close();}
});

await test('iOS sensitive fill validates the same native password instance after clear without reading its value',async()=>{
 for(const mode of ['normal','replaced_after_clear','lookup_changed_after_clear'] as const){
  const {driver,observed,mutations,value}=await iosInputFixture(mode,{resourceId:'password',secure:true});
  try{
   const before=observed(),entering=driver.act({type:'fill',observationId:before.id,elementId:'field',text:'fixture-secret',sensitive:true},before);
   if(mode==='normal'){await entering;assert.equal(value(),'fixture-secret');assert.deepEqual(mutations.map(call=>call.type),['clear','value']);assert.equal(observed().elements.find(node=>node.id==='field')!.textAvailable,false);}
   else{await assert.rejects(entering,/cleared.*no password value dispatched/);assert.deepEqual(mutations.map(call=>call.type),['clear']);}
  }finally{await driver.close();}
 }
});

await test('iOS post-ACK observation rejections remain unknown input outcomes and never become pre-dispatch retries',async()=>{
 const {ActionRejectedError,UnknownActionOutcomeError}=await import('@vilox/device/integration');
 for(const mode of ['locked_after_clear','channel_missing_after_clear','locked_after_value','channel_missing_after_value'] as const)for(const input of ['fill','append','type'] as const){
  if(mode.endsWith('clear')&&input!=='fill')continue;
  const {driver,observed,mutations}=await iosInputFixture(mode);
  try{const before=observed(),action:Action=input==='type'?{type:'type',observationId:before.id,text:'new'}:{type:input,observationId:before.id,elementId:'field',text:'new'};await assert.rejects(driver.act(action,before),error=>error instanceof UnknownActionOutcomeError&&!(error instanceof ActionRejectedError));assert.deepEqual(mutations.map(call=>call.type),mode.endsWith('clear')?['clear']:input==='fill'?['clear','value']:['value']);}
  finally{await driver.close();}
 }
});

function iosFullValueTree(text:string|null,changes:{uid?:string;source?:boolean;secret?:boolean;pairChanged?:boolean}={}){
 return{type:'Application',nativeId:'app-native',rect:{x:0,y:0,width:200,height:400},children:[{type:changes.secret?'SecureTextField':'TextField',nativeId:changes.uid??'field-native',rawIdentifier:'input',label:'',value:text??'Name',rawValue:text,placeholderValue:'Name',hasKeyboardFocus:true,isVisible:true,isEnabled:true,rect:{x:0,y:0,width:200,height:60}}],viloxSnapshot:{scope:'app-accessibility-snapshot',complete:true,nodeCount:2,depthLimit:50,childLimit:100,...(changes.source===false?{}:{rawValueSource:'xctest-paired-raw-values-v2',rawValuesComplete:!changes.pairChanged,...(changes.pairChanged?{rawValueError:'snapshot_pair_changed'}:{})})}};
}

await test('iOS declared paired snapshots expose exact 800/10000 input values and never accept a clipped 512 prefix',async()=>{
 const {wdaElements}=await import('../../packages/device/dist/ios-wda.js'),{evaluate,CheckSchema}=await import('@vilox/wright');
 for(const length of [800,10000]){
  const text='V'.repeat(length),prefix=text.slice(0,512),full=iosFullValueTree(text),field=wdaElements(full).find(node=>node.resourceId==='input')!,check=CheckSchema.parse({id:'exact-value',kind:'ui_locator',description:'Full native input',elementSelector:{resourceId:'input'},locatorProperty:'value',expected:prefix});
  const observation:Observation={id:'full',deviceId:device.id,appId:'dev.vilox.demo',at:new Date().toISOString(),width:200,height:400,tree:JSON.stringify(full),treeComplete:true,elements:wdaElements(full)};
  assert.equal(field.text.length,length);assert.equal(field.textAvailable,true);assert.equal(evaluate(check,observation,undefined).verdict,'failed');assert.equal(evaluate({...check,expected:text},observation,undefined).verdict,'passed');
  const clipped=iosFullValueTree(prefix,{source:false}),legacy={...observation,id:'legacy',tree:JSON.stringify(clipped),elements:wdaElements(clipped)};assert.equal(legacy.elements.find(node=>node.resourceId==='input')!.textAvailable,false);assert.equal(evaluate(check,legacy,undefined).verdict,'inconclusive');
 }
 for(const value of [null,'','Name','Enter test text']){const field=wdaElements(iosFullValueTree(value)).find(node=>node.resourceId==='input')!;assert.equal(field.text,value??'');assert.equal(field.placeholder,'Name');assert.equal(field.textAvailable,true);}
 const secret=wdaElements(iosFullValueTree('must-not-be-read',{secret:true})).find(node=>node.resourceId==='input')!;assert.equal(secret.text,'');assert.equal(secret.textAvailable,false);
});

await test('iOS observations require the full-value channel and discard suffix/UID mixed screenshots',async()=>{
 const {IosDriver}=await import('../../packages/device/dist/ios-wda.js'),{ObservationUnavailableError,ActionRejectedError}=await import('@vilox/device/integration');
 for(const mode of ['stable','suffix_changed','uid_changed','missing_channel','pair_changed','visibility_changed'] as const){
  let trees=0,screenshots=0;const selected:Device={...device,platform:'ios'},appId='dev.vilox.demo',value='V'.repeat(800),png=Buffer.alloc(24);png.writeUInt32BE(200,16);png.writeUInt32BE(400,20);
  const native={call:async(_method:string,route:string)=>{
   if(route==='/wda/locked')return{value:false};if(route==='/session')return{sessionId:'owned'};if(route.endsWith('/appium/settings'))return{value:null};if(route.endsWith('/wda/apps/state'))return{value:4};if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:appId}};
   if(route.includes('/source?')){trees++;const tree=iosFullValueTree(mode==='suffix_changed'&&trees>1?value+'new-suffix':value,{uid:mode==='uid_changed'&&trees>1?'replaced-field':'field-native',source:mode!=='missing_channel',pairChanged:mode==='pair_changed'});if(mode==='visibility_changed')Object.assign(tree.viloxSnapshot,{visibilityComplete:false,visibilityError:'bulk_snapshot_changed'});return{value:tree};}
   if(route.endsWith('/screenshot')){screenshots++;return{value:png.toString('base64')};}if(route.includes('/session/'))return{value:null};throw Error('Unexpected request: '+route);
  },close:async()=>{}};
  const driver=new IosDriver(selected,async()=>native);await driver.launch(appId);
  try{
   if(mode==='stable'){const observation=await driver.observe();assert.equal(observation.elements.find(node=>node.resourceId==='input')!.text.length,800);assert.ok(observation.screenshot);assert.equal(trees,2);}
   else if(mode==='missing_channel'){await assert.rejects(driver.observe(),error=>error instanceof ActionRejectedError&&/full raw-value/.test(error.message));assert.equal(screenshots,0);assert.equal(trees,1);}
   else if(mode==='pair_changed'){await assert.rejects(driver.observe(),error=>error instanceof ObservationUnavailableError&&/snapshot pair changed/.test(error.message));assert.equal(screenshots,0);assert.equal(trees,1);}
   else if(mode==='visibility_changed'){await assert.rejects(driver.observe(),error=>error instanceof ObservationUnavailableError&&/bulk visibility snapshot/.test(error.message));assert.equal(screenshots,0);assert.equal(trees,1);}
   else{await assert.rejects(driver.observe(),ObservationUnavailableError);const observation=await driver.observe({screenshot:false,completeTree:true}),field=observation.elements.find(node=>node.resourceId==='input')!;assert.equal(observation.screenshot,undefined);assert.equal(observation.treeComplete,true);assert.equal(field.text,mode==='suffix_changed'?value+'new-suffix':value);assert.equal(field.nativeId,mode==='uid_changed'?'replaced-field':'field-native');assert.equal(trees,3);assert.equal(screenshots,1);}
  }finally{await driver.close();}
 }
});

await test('iOS context images tolerate changing native values without claiming alignment and reject context changes',async()=>{
 const {IosDriver}=await import('../../packages/device/dist/ios-wda.js'),{hasAlignedImage,requireAlignedImage,ObservationUnavailableError}=await import('@vilox/device/integration');
 for(const mode of ['dynamic','foreground','orientation','geometry','pixel_geometry','malformed','missing_channel'] as const){
  let trees=0,screenshots=0;const appId='dev.vilox.demo',png=Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),Buffer.alloc(16)]);png.writeUInt32BE(mode==='pixel_geometry'?400:200,16);png.writeUInt32BE(400,20);
  const native={call:async(_method:string,route:string)=>{
   if(route==='/wda/locked')return{value:false};if(route==='/session')return{sessionId:'owned'};if(route.endsWith('/appium/settings'))return{value:null};if(route.endsWith('/wda/apps/state'))return{value:4};
   if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:mode==='foreground'&&screenshots?'foreign.app':appId}};
   if(route.endsWith('/orientation'))return{value:mode==='orientation'&&screenshots?'LANDSCAPELEFT':'PORTRAIT'};
   if(route.endsWith('/window/size'))return{value:{width:mode==='geometry'&&screenshots?201:200,height:400}};
   if(route.includes('/source?'))return{value:iosFullValueTree('CPU '+(++trees),{source:mode!=='missing_channel'})};
   if(route.endsWith('/screenshot')){screenshots++;return{value:mode==='malformed'?'invalid':png.toString('base64')};}
   if(route.includes('/session/'))return{value:null};throw Error('Unexpected request: '+route);
  },close:async()=>{}};
  const driver=new IosDriver({...device,platform:'ios'},async()=>native);await driver.launch(appId);
  try{
   const reading=driver.observe({request:{tree:{scope:'app',completeness:'complete'},image:'context'}});
   if(mode==='dynamic'){
    const observation=await reading;assert.equal(trees,1);assert.equal(screenshots,1);assert.equal(observation.coverage!.satisfied,true);assert.equal(observation.coverage!.tree.complete,true);assert.equal(observation.coverage!.image.alignment,'context-only');assert.equal(hasAlignedImage(observation),false);assert.throws(()=>requireAlignedImage(observation),/alignment/);
    await assert.rejects(driver.observe({request:{tree:{scope:'app',completeness:'complete'},image:'aligned'}}),ObservationUnavailableError);assert.equal(trees,3);
    const image=await driver.observe({request:{image:'context'}});assert.equal(trees,3);assert.equal(image.tree,'');assert.equal(image.coverage!.tree.state,'not_requested');assert.equal(image.coverage!.image.alignment,'context-only');
   }else{await assert.rejects(reading,mode==='malformed'?/Invalid iOS screenshot/:mode==='missing_channel'?/full raw-value/:ObservationUnavailableError);assert.equal(trees,1);assert.equal(screenshots,mode==='missing_channel'?0:1);}
  }finally{await driver.close();}
 }
});

await test('iOS products without the declared full-value snapshot channel fail before native setup',async()=>{
 const {IosDriver,wdaAvailable}=await import('../../packages/device/dist/ios-wda.js'),root=await mkdtemp(path.join(os.tmpdir(),'vilox-wda-full-values-')),previous=process.env.VILOX_IOS_WDA_ROOT;
 try{
  const directory=path.join(root,'simulator');await mkdir(path.join(directory,'Products'),{recursive:true});await writeFile(path.join(directory,'Products','fixture.xctestrun'),'fixture');
  const manifest={backend:'vilox-vendored-wda',kind:'simulator',frameStream:'authenticated-loopback-mjpeg',xctestrun:'fixture.xctestrun'};await writeFile(path.join(directory,'manifest.json'),JSON.stringify(manifest));process.env.VILOX_IOS_WDA_ROOT=root;
  assert.equal(await wdaAvailable('simulator'),false);const driver=new IosDriver({...device,platform:'ios'});try{await assert.rejects(driver.prepare(),/full raw-value snapshot/);}finally{await driver.close();}
  await writeFile(path.join(directory,'manifest.json'),JSON.stringify({...manifest,snapshotSource:'xctest-paired-raw-values-v2'}));assert.equal(await wdaAvailable('simulator'),true);
 }finally{if(previous===undefined)delete process.env.VILOX_IOS_WDA_ROOT;else process.env.VILOX_IOS_WDA_ROOT=previous;await rm(root,{recursive:true,force:true});}
});

async function wdaProductFixture(root:string){
 const {createHash}=await import('node:crypto'),hash=(bytes:Buffer|string)=>createHash('sha256').update(bytes).digest('hex'),products=path.join(root,'Products'),host='Debug-iphonesimulator/WebDriverAgentRunner-Runner.app',run='fixture.xctestrun';
 const files:Record<string,string>={
  [run]:JSON.stringify({TestConfigurations:[{TestTargets:[{TestHostPath:'__TESTROOT__/'+host,TestBundlePath:'__TESTHOST__/PlugIns/WebDriverAgentRunner.xctest',UITargetAppPath:'__TESTROOT__/'+host,DependentProductPaths:['__TESTROOT__/'+host]}]}]}),
  [host+'/Info.plist']:JSON.stringify({CFBundleIdentifier:'dev.vilox.WebDriverAgentRunner.xctrunner',CFBundleExecutable:'runner'}),
  [host+'/runner']:'verified runner bytes',
  [host+'/PlugIns/WebDriverAgentRunner.xctest/runner']:'verified test bundle bytes',
 };
 for(const [name,bytes]of Object.entries(files)){await mkdir(path.dirname(path.join(products,name)),{recursive:true});await writeFile(path.join(products,name),bytes);}
 const manifest={backend:'vilox-vendored-wda',kind:'simulator',frameStream:'authenticated-loopback-mjpeg',snapshotSource:'xctest-paired-raw-values-v2',upstreamCommit:'478b4ef00be2b9dcc12805418fa6e9911c9db51b',sourceFiles:{'vendor/WebDriverAgent/source.m':hash('verified source')},xctestrun:run,productFiles:Object.fromEntries(Object.entries(files).map(([name,bytes])=>['Products/'+name,{bytes:Buffer.byteLength(bytes),sha256:hash(bytes)}]))};
 await writeFile(path.join(root,'manifest.json'),JSON.stringify(manifest));return{manifest,products,host,files,hash};
}

await test('iOS starts from a verified private product snapshot and its frozen identity survives source replacement and relocation',async()=>{
 const {snapshotIosWdaProducts}=await import('../../packages/device/dist/ios-wda.js'),root=await mkdtemp(path.join(os.tmpdir(),'vilox-wda-product-identity-'));
 try{
  const source=path.join(root,'selected'),relocated=path.join(root,'relocated'),work=path.join(root,'private'),otherWork=path.join(root,'other-private');await mkdir(source);await mkdir(relocated);await mkdir(work);await mkdir(otherWork);
  const fixture=await wdaProductFixture(source),moved=await wdaProductFixture(relocated);moved.manifest.productFiles=Object.fromEntries(Object.entries(moved.manifest.productFiles).reverse().map(([name,file])=>[name,{sha256:file.sha256,bytes:file.bytes}]));await writeFile(path.join(relocated,'manifest.json'),JSON.stringify(moved.manifest));
  const selected=await snapshotIosWdaProducts(source,work,'simulator'),equivalent=await snapshotIosWdaProducts(relocated,otherWork,'simulator'),identity=structuredClone(selected.nativeIdentity);
  assert.deepEqual(selected.nativeIdentity,equivalent.nativeIdentity);assert.equal(selected.nativeIdentity.name,'vilox-vendored-wda');assert.equal(selected.nativeIdentity.bundleId,'dev.vilox.WebDriverAgentRunner.xctrunner');assert.equal(selected.nativeIdentity.contentIdentity.scope,'wda-products');assert.equal(selected.nativeIdentity.contentIdentity.files,4);assert.equal(selected.nativeIdentity.contentIdentity.bytes,Object.values(fixture.files).reduce((sum,bytes)=>sum+Buffer.byteLength(bytes),0));assert.ok(Object.isFrozen(selected.nativeIdentity));assert.ok(Object.isFrozen(selected.nativeIdentity.contentIdentity));
  assert.equal(selected.config.TestConfigurations[0].TestTargets[0].TestHostPath,path.join(selected.productRoot,fixture.host));
  await writeFile(path.join(fixture.products,fixture.host,'runner'),'replacement runner');await selected.verify();assert.deepEqual(selected.nativeIdentity,identity);assert.equal(await readFile(path.join(selected.productRoot,fixture.host,'runner'),'utf8'),'verified runner bytes');
  const rejected=path.join(root,'rejected-private');await mkdir(rejected);await assert.rejects(snapshotIosWdaProducts(source,rejected,'simulator'),/bytes or complete membership differ/);
  const bytes=await readFile(path.join(fixture.products,fixture.host,'runner'));fixture.manifest.productFiles['Products/'+fixture.host+'/runner']={bytes:bytes.length,sha256:fixture.hash(bytes)};await writeFile(path.join(source,'manifest.json'),JSON.stringify(fixture.manifest));
  const replacementWork=path.join(root,'replacement-private');await mkdir(replacementWork);const replacement=await snapshotIosWdaProducts(source,replacementWork,'simulator');assert.notEqual(replacement.nativeIdentity.contentIdentity.digest,identity.contentIdentity.digest);assert.deepEqual(selected.nativeIdentity,identity);
  await writeFile(path.join(selected.productRoot,fixture.host,'runner'),'private snapshot drift');await assert.rejects(selected.verify(),/bytes or complete membership differ/);assert.deepEqual(selected.nativeIdentity,identity);
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('iOS product selection rejects incomplete membership, unsafe paths and symlinks before any native process starts',async()=>{
 const {snapshotIosWdaProducts,startWda}=await import('../../packages/device/dist/ios-wda.js'),root=await mkdtemp(path.join(os.tmpdir(),'vilox-wda-product-rejection-')),previous=process.env.VILOX_IOS_WDA_ROOT;
 try{
  for(const mode of ['extra','missing','unsafe','symlink','external_run','untracked_reference','private_symlink','existing_products'] as const){
   const source=path.join(root,mode),work=path.join(root,mode+'-private');await mkdir(source);await mkdir(work);const fixture=await wdaProductFixture(source);
   if(mode==='extra')await writeFile(path.join(fixture.products,'untracked'),'untracked');
   if(mode==='missing')await rm(path.join(fixture.products,fixture.host,'runner'));
   if(mode==='unsafe'){fixture.manifest.productFiles['Products/../outside']={bytes:1,sha256:'a'.repeat(64)};await writeFile(path.join(source,'manifest.json'),JSON.stringify(fixture.manifest));}
   if(mode==='symlink'){await writeFile(path.join(root,'external'),'external');await symlink(path.join(root,'external'),path.join(fixture.products,'link'));}
   if(mode==='external_run'){const run=JSON.stringify({TestBundlePath:'__TESTROOT__/bundle.xctest',TestHostPath:'/outside/runner.app'});await writeFile(path.join(fixture.products,fixture.manifest.xctestrun),run);fixture.manifest.productFiles['Products/'+fixture.manifest.xctestrun]={bytes:Buffer.byteLength(run),sha256:fixture.hash(run)};await writeFile(path.join(source,'manifest.json'),JSON.stringify(fixture.manifest));}
   if(mode==='untracked_reference'){const run=JSON.stringify({TestBundlePath:'__TESTROOT__/absent.xctest',TestHostPath:'__TESTROOT__/'+fixture.host});await writeFile(path.join(fixture.products,fixture.manifest.xctestrun),run);fixture.manifest.productFiles['Products/'+fixture.manifest.xctestrun]={bytes:Buffer.byteLength(run),sha256:fixture.hash(run)};await writeFile(path.join(source,'manifest.json'),JSON.stringify(fixture.manifest));}
   if(mode==='private_symlink'){const target=path.join(root,'private-target');await mkdir(target);await rm(work,{recursive:true});await symlink(target,work);}
   if(mode==='existing_products'){await mkdir(path.join(work,'Products'));await writeFile(path.join(work,'Products','preserve'),'existing private content');}
   await assert.rejects(snapshotIosWdaProducts(source,work,'simulator'),/membership|invalid member|unsafe|outside the private snapshot|absent from its verified inventory|private workspace must be a regular directory|EEXIST/);
   if(mode==='existing_products')assert.equal(await readFile(path.join(work,'Products','preserve'),'utf8'),'existing private content');
  }
  const iosRoot=path.join(root,'start'),source=path.join(iosRoot,'simulator');await mkdir(source,{recursive:true});const fixture=await wdaProductFixture(source);await writeFile(path.join(fixture.products,fixture.host,'runner'),'drift');process.env.VILOX_IOS_WDA_ROOT=iosRoot;
  const owned=path.join(root,'owned');await mkdir(owned);let nativeRecords=0;const ownership={sessionId:'session_rejected',deviceId:device.id,store:{file:(...parts:string[])=>path.join(owned,...parts),put:async()=>{nativeRecords++;}}};
  await assert.rejects(startWda({...device,platform:'ios'},ownership as any),/bytes or complete membership differ/);assert.equal(nativeRecords,0);assert.deepEqual(await readdir(path.join(owned,'runtime','wda','session_rejected')),[],'Rejected pre-native startup must remove its own private snapshot');
 }finally{if(previous===undefined)delete process.env.VILOX_IOS_WDA_ROOT;else process.env.VILOX_IOS_WDA_ROOT=previous;await rm(root,{recursive:true,force:true});}
});

await test('installed App identity includes dynamic libraries and resources, and rejects unbound content',async()=>{
 const {installedBundleContent,verifiedAppContent}=await import('@vilox/device/integration');
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-bundle-content-')),bundle=path.join(root,'Example.app');await mkdir(path.join(bundle,'Frameworks'),{recursive:true});
 try{
  await writeFile(path.join(bundle,'Example'),'unchanged launcher');await writeFile(path.join(bundle,'Example.debug.dylib'),'implementation one');await writeFile(path.join(bundle,'Assets.car'),'resources one');
  const first=await installedBundleContent(bundle);assert.equal(verifiedAppContent({contentIdentity:first}),true);assert.equal(verifiedAppContent({version:'1',executableSha256:'a'.repeat(64)}),false);
  await writeFile(path.join(bundle,'Example.debug.dylib'),'implementation two');const second=await installedBundleContent(bundle);assert.notEqual(second.digest,first.digest);
  await writeFile(path.join(bundle,'Assets.car'),'resources two');assert.notEqual((await installedBundleContent(bundle)).digest,second.digest);
  await writeFile(path.join(root,'external'),'unbound');await symlink(path.join(root,'external'),path.join(bundle,'outside'));await assert.rejects(installedBundleContent(bundle),/outside/);
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('Android installed identity binds every split APK and rejects a changing package set',async()=>{
 const {androidInstalledApkIdentity}=await import('../../packages/device/dist/android-app-identity.js');
 const files=['/data/app/dev.example/base.apk','/data/app/dev.example/split_config.arm64_v8a.apk'];let split='b',unstable=false,stats=0;
 const shell=async(args:string[])=>{
  if(args[0]==='am')return Buffer.from('0');
  if(args[0]==='dumpsys')return Buffer.from('versionCode=1\nversionName=1.0\nlastUpdateTime=2026-10-05\nUser 0: installed=true\n');
  if(args[0]==='pm')return Buffer.from(files.map(file=>'package:'+file).join('\n'));
  if(args[0]==='stat')return Buffer.from(unstable&&++stats>2?'1:2:33:44:56':'1:2:33:44:55');
  if(args[0]==='sha256sum')return Buffer.from((args[1]===files[0]?'a':split).repeat(64)+'  '+args[1]);
  throw new Error('Unexpected installed App read');
 };
 const first=await androidInstalledApkIdentity(shell,'dev.example');assert.equal(first.packages.length,2);assert.equal(first.contentIdentity.files,2);
 split='c';assert.notEqual((await androidInstalledApkIdentity(shell,'dev.example')).contentIdentity.digest,first.contentIdentity.digest);
 unstable=true;await assert.rejects(androidInstalledApkIdentity(shell,'dev.example'),/changed during byte verification/);
});
await test('native app commands share CLI/schema semantics and do not invent successful installation evidence',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-app-ops-')),calls:string[][]=[];let installed=true;
 const driver=androidFixture({device,shell:async(args:string[])=>{calls.push(args);return Buffer.from(installed?'package:dev.vilox.demo\n':'package:android\n');},adb:async(args:string[])=>{calls.push(args);if(args[0]==='uninstall')installed=false;return Buffer.from('Success\n');}} as unknown as Driver);
 try{
  const apk=path.join(root,'Vilox demo.apk');await writeFile(apk,'fixture');
  const request=parseApplicationCommand('install',apk,device.id);assert.equal(request.operation,'apps.install');
  const receipt:any=await applicationOperation(device,driver,request);assert.equal(receipt.receipt,'native-package-manager-acknowledged');assert.equal(receipt.installed,undefined);assert.deepEqual(calls[0],['install','--no-incremental','-r',apk]);
  const split=path.join(root,'config.arm64.apk');await writeFile(split,'split fixture');
  await applicationOperation(device,driver,{operation:'apps.install',deviceId:device.id,path:apk,splits:[split]});assert.deepEqual(calls.at(-1),['install-multiple','--no-incremental','-r',apk,split]);
  const before=calls.length;await assert.rejects(applicationOperation(device,driver,{operation:'apps.install',deviceId:device.id,path:apk,splits:[apk]}),/duplicate/);await assert.rejects(applicationOperation({...device,platform:'ios'},driver,{operation:'apps.install',deviceId:device.id,path:apk,splits:[split]}),/Android-only/);assert.equal(calls.length,before);
  const removed:any=await applicationOperation(device,driver,parseApplicationCommand('uninstall','dev.vilox.demo',device.id));assert.equal(removed.installed,false);assert.ok(calls.some(args=>args[0]==='pm'));
  assert.throws(()=>parseApplicationCommand('uninstall','bad; shell',device.id));
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('scroll correction and native input state preserve platform geometry and focus semantics',async()=>{
 const {scrollAdjustment,scrollTargetVisible}=await import('../../packages/wright/dist/scroll.js'),{resolveScroll,harmonyKeyboardState,describeActions}=await import('@vilox/device/integration'),{wdaElements}=await import('../../packages/device/dist/ios-wda.js');
 const container:any={id:'list',resourceId:'list',text:'',description:'',className:'List',clickable:false,scrollable:true,visible:true,bounds:[10,100,190,400]};
 const target:any={...container,id:'row',parentId:'list',resourceId:'row',scrollable:false,bounds:[10,100,190,125],rawBounds:[10,75,190,125]};
 const observation:any={id:'current',deviceId:device.id,at:new Date().toISOString(),appId:'dev.vilox.demo',width:200,height:500,tree:'{}',elements:[container,target]};
 assert.equal(scrollTargetVisible(target,observation),false);const adjustment=scrollAdjustment(container,target,observation,'up');assert.equal(adjustment.direction,'down');assert.equal(adjustment.distance,.5);
 const swipe=resolveScroll({type:'scroll',elementId:'list',observationId:'current',durationMs:350,...adjustment},observation,observation);assert.ok(swipe.toY>swipe.fromY);
 const input=wdaElements({type:'TextField',rect:{x:0,y:0,width:100,height:30},rawValue:'value',isFocused:'0',hasKeyboardFocus:true})[0]!;assert.equal(input.focused,true);
 assert.equal(wdaElements({type:'TextField',rect:{x:0,y:0,width:100,height:30},isFocused:'0'})[0]!.focused,undefined);
 const header='WindowName DisplayId Pid WinId Type Mode Flag ZOrd Orientation [ x y w h ]\n';
 const footer='Focus window: 25\nTotal window num: 4\nHighlighted windows: 25\n';
 assert.equal(harmonyKeyboardState(header+'IME 0 123 25 2105 1 0 5 0 [ 0 400 200 100 ]\n'+footer).visible,true);
 assert.equal(harmonyKeyboardState(header+'IME 0 123 25 2105 1 0 -1 0 [ 0 400 200 100 ]\n'+footer).visible,false);
 assert.throws(()=>harmonyKeyboardState(header+'IME 0 123 25 2105 1 0 5 0 [ 0 400 200 100 ]\ntruncated window\n'+footer),/incomplete/);
 assert.throws(()=>harmonyKeyboardState(header+'Total window num: 1\n'),/incomplete/);
 assert.equal(describeActions({...device,status:'offline'}).find(a=>a.type==='pinch')!.availability,'unavailable');assert.equal(describeActions({...device,platform:'harmony'}).find(a=>a.type==='pinch')!.availability,'unsupported');
});
await test('native mutation errors remain unknown and a read-only inventory has a discoverable schema',async()=>{
 const driver=androidFixture({device,shell:async()=>{throw new Error('transport lost');}} as unknown as Driver);
 await assert.rejects(applicationOperation(device,driver,{operation:'apps.terminate',deviceId:device.id,appId:'dev.vilox.demo'}),(error:any)=>error.code==='ACTION_OUTCOME_UNKNOWN');
 const catalog=describeApplicationOperations(device),list=catalog.find(c=>c.operation==='apps.list')!;
 assert.equal(list.readOnly,true);assert.equal(list.inputSchema.type,'object');assert.equal(catalog.find(c=>c.operation==='apps.uninstall')!.readOnly,false);
});

await test('the device pool assigns distinct matching devices, queues local owners and cancels pending allocation',async()=>{
 const {DevicePool}=await import('@vilox/device/integration');const second={...device,id:'second'},held=new Set<string>();
 const pool=new DevicePool({list:async()=>[device,second],open:()=>{throw Error('unused');},acquire:async(_store,id)=>{assert.equal(held.has(id),false);held.add(id);return async()=>{held.delete(id);};}});
 const store:any={file:(...parts:string[])=>path.join(os.tmpdir(),...parts),put:async()=>{}};
 try{
  const first=await pool.reserve(store,{platform:'android'}),next=await pool.reserve(store,{platform:'android'});assert.notEqual(first.device.id,next.device.id);
  const controller=new AbortController(),cancelled=pool.reserve(store,{platform:'android'},{signal:controller.signal});controller.abort(new Error('cancel queue'));await assert.rejects(cancelled,/cancel queue/);
  const queued=pool.reserve(store,{id:first.device.id});let resolved=false;void queued.then(()=>{resolved=true;});await new Promise(resolve=>setImmediate(resolve));assert.equal(resolved,false);
  await first.releaseUnclaimed();const third=await queued;assert.equal(third.device.id,first.device.id);await next.releaseUnclaimed();await third.releaseUnclaimed();assert.equal(pool.inventory.length,0);
 }finally{pool.close();await pool.closeReservations();}
});

await test('system controls distinguish native receipts, readback failures and unsupported platform surfaces',async()=>{
 const {deviceOperation,describeSystemOperations}=await import('@vilox/device/integration');const calls:string[][]=[];let keyboard=true,rotation='free';
 const driver=androidFixture({device,shell:async(args:string[])=>{calls.push(args);if(args[0]==='dumpsys')return Buffer.from('mInputShown='+keyboard);if(args[0]==='input'){keyboard=false;return Buffer.alloc(0);}if(args[0]==='cmd'&&args[2]==='user-rotation'){if(args[3])rotation=args[3]+' '+args[4];return Buffer.from(rotation);}throw Error('unexpected');}} as unknown as Driver);
 assert.deepEqual(await deviceOperation(device,driver,{operation:'keyboard.hide',deviceId:device.id}),{visible:false,changed:true});assert.equal(calls.filter(c=>c[0]==='input').length,1);
 await deviceOperation(device,driver,{operation:'keyboard.hide',deviceId:device.id});assert.equal(calls.filter(c=>c[0]==='input').length,1);
 assert.equal((await deviceOperation(device,driver,{operation:'orientation.set',deviceId:device.id,orientation:'landscape'}) as any).policy,'lock 1');
 await assert.rejects(deviceOperation(device,driver,{operation:'clipboard.write',deviceId:device.id,text:'text'}),/foreground:true/);
 assert.equal(describeSystemOperations({...device,platform:'harmony'}).find(c=>c.operation==='keyboard.hide')?.availability,'available');
});

await test('package inventory errors cannot become proof that an App was uninstalled',async()=>{
 const {parseHarmonyApplications}=await import('../../packages/device/dist/applications.js');
 assert.throws(()=>parseHarmonyApplications('error: permission denied'),/inventory/);assert.throws(()=>parseHarmonyApplications('ID: 100:\ncom.example\nerror'),/inventory/);
 assert.deepEqual(parseHarmonyApplications('ID: 100:\n\tdev.vilox.demo\nID: 101:\n\tdev.vilox.demo'),[{appId:'dev.vilox.demo'}]);
 const {installedApplications}=await import('@vilox/device/integration');const broken=androidFixture({device,shell:async()=>Buffer.from('Failure [unknown package manager state]')} as unknown as Driver);
 await assert.rejects(installedApplications(device,broken),/inventory/);
});

await test('visual target validation tolerates only sparse transient pixels',async()=>{
 const {cropPng,sameTargetRegion}=await import('@vilox/device/integration'),{deflateSync,crc32}=await import('node:zlib');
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
 const source=new MjpegFrameSource('ios-fixture','http://127.0.0.1:9100','test-only-token',{
  now:()=>clock++,
  fetch:async(_input:any,init:any)=>{fetches++;init.signal.addEventListener('abort',()=>controller.error(init.signal.reason),{once:true});return new Response(body,{headers:{'content-type':'multipart/x-mixed-replace; boundary=BoundaryString'}});},
 });
 const jpeg=(value:number)=>Buffer.from([0xff,0xd8,value,0xff,0xd9]),part=(frame:Buffer)=>Buffer.concat([Buffer.from(`--BoundaryString\r\nContent-Type: image/jpeg\r\nContent-Length: ${frame.length}\r\n\r\n`),frame,Buffer.from('\r\n\r\n')]);
 const firstPending=source.next({timeoutMs:1000}),firstPart=part(jpeg(1));controller.enqueue(firstPart.subarray(0,17));controller.enqueue(firstPart.subarray(17));const first=await firstPending;
 assert.equal(first.sequence,1);assert.equal(first.mimeType,'image/jpeg');assert.deepEqual(first.bytes,jpeg(1));assert.equal(first.receivedAt,new Date(1000).toISOString());
 let staleResolved=false;const freshPending=source.next({afterSequence:first.sequence,timeoutMs:1000}).then((frame:any)=>{staleResolved=true;return frame;});await new Promise(resolve=>setImmediate(resolve));assert.equal(staleResolved,false);
 controller.enqueue(part(jpeg(2)));const fresh=await freshPending;assert.equal(fresh.sequence,2);assert.deepEqual(fresh.bytes,jpeg(2));assert.equal(fetches,1);
 assert.equal(source.droppedFrames(),0,'Delivered frames are not dropped');
 controller.enqueue(part(jpeg(3)));await new Promise(resolve=>setImmediate(resolve));assert.equal(source.latest()!.sequence,3);
 controller.enqueue(part(jpeg(4)));await new Promise(resolve=>setImmediate(resolve));assert.equal((await source.next({afterSequence:3})).sequence,4);assert.equal(source.droppedFrames(),0);
 controller.enqueue(Buffer.concat([part(jpeg(5)),part(jpeg(6)),part(jpeg(7))]));await new Promise(resolve=>setImmediate(resolve));assert.equal(source.latest()!.sequence,7);assert.equal(source.droppedFrames(),2,'Only the two unread overwritten frames are dropped');
 await source.close();await source.close();assert.equal(source.latest(),undefined);await assert.rejects(source.next(),/closed/);
 let captures=0;const png=Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),Buffer.alloc(16)]),snapshots=new SnapshotFrameSource('harmony-fixture','harmony-uitest-snapshot',async()=>{captures++;return{bytes:png,mimeType:'image/png'}},{now:()=>clock++});
 const [snapshotA,snapshotB]=await Promise.all([snapshots.next(),snapshots.next()]);assert.equal(snapshotA.sequence,1);assert.equal(snapshotB.sequence,1);assert.equal(captures,1);
 const snapshotC=await snapshots.next({afterSequence:snapshotA.sequence});assert.equal(snapshotC.sequence,2);assert.equal(captures,2);await snapshots.close();await assert.rejects(snapshots.next(),/closed/);
});

await test('Android helper transport uses one bounded length-framed request and response',async()=>{
 const {SUPPORTED_COLLECTOR_REVISION}=await import('../../packages/device/dist/android-tree.js');
 let mode='changed';const requests:any[]=[],server=createServer(socket=>{let input=Buffer.alloc(0),expected:number|undefined;socket.on('data',chunk=>{
  input=Buffer.concat([input,Buffer.from(chunk)]);if(expected===undefined&&input.length>=4)expected=input.readUInt32BE(0);if(expected===undefined||input.length<expected+4)return;
  const request=JSON.parse(input.toString('utf8',4));requests.push(request);
  const response:any={protocol:1,requestId:request.requestId,recoveryProtocol:1,...(request.settleRequestId?{settlement:{requestId:request.settleRequestId,status:'settled'}}:{}),ok:true,connected:true,collectorRevision:SUPPORTED_COLLECTOR_REVISION,screenshotBackend:'accessibility',instance:'fixture',busy:false,phase:'idle',operationAgeMs:0,lastFailurePhase:'',lastOperationDurationMs:1,collectorTimings:{}};
  if(request.command==='snapshot')Object.assign(response,{actionsAvailable:true,appId:'dev.vilox.demo',snapshotId:'current',capturedAtMs:100,screen:{width:100,height:100,rotation:0},activeWindowId:1,hierarchy:[{nodeId:'w1',windowId:1,package:'dev.vilox.demo',bounds:[0,0,100,100]}],treeComplete:true,treeScope:'all-interactive-windows'});
  if(request.command==='action')Object.assign(response,{ok:mode==='completed',...(mode==='completed'?{}:{error:'TARGET_CHANGED'}),actionStatus:mode==='completed'?'completed':mode==='changed'||mode==='foreign'?'rejected':'unknown',dispatched:mode!=='changed'&&mode!=='foreign',...(mode==='foreign'?{collectorRevision:34}:{})});
  const body=Buffer.from(JSON.stringify(response)),header=Buffer.alloc(4);header.writeUInt32BE(body.length);socket.write(header.subarray(0,2));socket.write(Buffer.concat([header.subarray(2),body.subarray(0,5)]));socket.end(body.subarray(5));
 });});
 await new Promise<void>((resolve,reject)=>{server.once('error',reject);server.listen(0,'127.0.0.1',resolve);});const address=server.address();if(!address||typeof address==='string')throw Error('fixture server address');const calls:string[][]=[];
 const {AndroidTreeReader,TargetChangedError}=await import('@vilox/device/integration'),reader=new AndroidTreeReader({adb:async(args:string[])=>{calls.push(args);return Buffer.from(args[0]==='forward'&&args[1]==='tcp:0'?String(address.port):'');},shell:async(args:string[])=>Buffer.from(args[0]==='pm'?'package:dev.vilox.helper':'dev.vilox.helper/.TreeService')},'fixture');
 try{
  const health=await reader.health();assert.equal(health.collectorRevision,SUPPORTED_COLLECTOR_REVISION);assert.equal(health.instance,'fixture');assert.equal(requests.length,1);assert.equal(requests[0].command,'health');
  for(const outcome of ['changed','unknown','completed','foreign']){
   mode=outcome;await reader.read();const before:number=requests.length,action=reader.action({type:'scroll',snapshotId:'current',nativeId:'w1'});
   if(outcome==='changed')await assert.rejects(action,(error:any)=>error instanceof TargetChangedError&&error.dispatched===false);
   else if(outcome==='completed')assert.equal(await action,true);
   else await assert.rejects(action,(error:any)=>!(error instanceof TargetChangedError));
   assert.equal(requests.length,before+1,'One native request per action, including unknown outcomes');
  }
  await assert.rejects(reader.read(),/collector revision changed/);
  await reader.close();assert.deepEqual(calls.at(-1),['forward','--remove','tcp:'+address.port]);
 }
 finally{await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}
});

await test('Android context images retain dynamic native values without weakening foreground and rotation checks',async()=>{
 const {SUPPORTED_COLLECTOR_REVISION}=await import('../../packages/device/dist/android-tree.js'),{AndroidDriver,hasAlignedImage,ObservationUnavailableError}=await import('@vilox/device/integration');
 const png=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aZxkAAAAASUVORK5CYII=','base64'),appId='dev.vilox.demo';let reads=0,mode='dynamic';
 const server=createServer(socket=>{let input=Buffer.alloc(0);socket.on('data',chunk=>{
  input=Buffer.concat([input,Buffer.from(chunk)]);if(input.length<4||input.length<input.readUInt32BE(0)+4)return;const request=JSON.parse(input.toString('utf8',4)),response:any={protocol:1,requestId:request.requestId,collectorRevision:SUPPORTED_COLLECTOR_REVISION,ok:true,busy:false,instance:'fixture'};
  if(request.command==='health')Object.assign(response,{connected:true,screenshotBackend:'accessibility'});
  else if(request.command==='screenshot')Object.assign(response,{unlocked:true,image:{mimeType:'image/png',base64:png.toString('base64'),width:1,height:1,capturedUptimeMs:100},context:{appId,windowId:1,width:1,height:1,rotation:0}});
  else if(request.command==='snapshot'){
   const later=++reads%2===0,current=mode==='foreground'&&later?'foreign.app':appId;
   Object.assign(response,{actionsAvailable:true,appId:current,snapshotId:'capture-'+reads,capturedAtMs:100+reads,screen:{width:1,height:1,rotation:mode==='rotation'&&later?1:0},activeWindowId:1,hierarchy:[{nodeId:'w1',windowId:1,package:current,class:'Text',text:'CPU '+reads,bounds:[0,0,1,1],enabled:true,'visible-to-user':true,children:[]}],treeComplete:false,treeScope:'active-window-and-ime-with-occluders'});
  }else throw Error('Unexpected helper command');
  const bytes=Buffer.from(JSON.stringify(response)),header=Buffer.alloc(4);header.writeUInt32BE(bytes.length);socket.end(Buffer.concat([header,bytes]));
 });});
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();if(!address||typeof address==='string')throw Error('fixture server');
 const driver=new AndroidDriver(device);driver.adb=async args=>{if(args[0]!=='forward')throw Error('Unexpected shell screenshot fallback');return Buffer.from(args[1]==='tcp:0'?String(address.port):'');};driver.shell=async args=>Buffer.from(args[0]==='pm'?'package:dev.vilox.helper':args[0]==='settings'?'dev.vilox.helper/.TreeService':'');
 try{
  const request={tree:{scope:'active-window' as const,completeness:'available' as const},image:'context' as const};
  const observation=await driver.observe({request});assert.equal(reads,2);assert.equal(observation.elements[0]!.text,'CPU 2');assert.equal(observation.coverage!.satisfied,true);assert.equal(observation.coverage!.image.alignment,'context-only');assert.equal(hasAlignedImage(observation),false);
  await assert.rejects(driver.observe({request:{...request,image:'aligned'}}),ObservationUnavailableError);
  for(const change of ['foreground','rotation']){mode=change;reads=0;await assert.rejects(driver.observe({request}),ObservationUnavailableError);}
 }finally{await driver.close();await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}
});

await test('native Android screenshots bind image geometry and foreground identity without shell fallback on failure',async()=>{
 const {SUPPORTED_COLLECTOR_REVISION}=await import('../../packages/device/dist/android-tree.js');
 const {AndroidDriver}=await import('@vilox/device/integration');
 const png=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aZxkAAAAASUVORK5CYII=','base64');
 const context={appId:'dev.vilox.demo',windowId:1,width:1,height:1,rotation:0},commands:string[]=[],shellCalls:string[][]=[];let mode='valid';
 const server=createServer(socket=>{let input=Buffer.alloc(0);socket.on('data',chunk=>{input=Buffer.concat([input,Buffer.from(chunk)]);if(input.length<4||input.length<input.readUInt32BE(0)+4)return;const request=JSON.parse(input.toString('utf8',4));commands.push(request.command);
  const response:any={protocol:1,requestId:request.requestId,recoveryProtocol:1,...(request.settleRequestId?{settlement:{requestId:request.settleRequestId,status:'settled'}}:{}),collectorRevision:SUPPORTED_COLLECTOR_REVISION,ok:true,busy:false,instance:'fixture',...(request.command==='health'?{connected:true,instance:'fixture',screenshotBackend:'accessibility'}:{unlocked:true,image:{mimeType:'image/png',base64:png.toString('base64'),width:1,height:1,capturedUptimeMs:100},context})};
  if(request.command==='screenshot'){if(mode==='geometry')response.context={...context,width:2};if(mode==='identity')response.requestId='foreign';if(mode==='protected')Object.assign(response,{ok:false,error:'SCREENSHOT_NATIVE_ERROR_6',failurePhase:'screenshot'});if(mode==='transition')Object.assign(response,{ok:false,error:'SCREENSHOT_CONTEXT_CHANGED',failurePhase:'screenshot-validation'});if(['SCREENSHOT_CONTEXT_UNAVAILABLE','NO_ACTIVE_WINDOW','STALE_ACTIVE_ROOT','READ_TIMEOUT'].includes(mode))Object.assign(response,{ok:false,error:mode,failurePhase:'screenshot-context'});if(mode==='foreign-transition')Object.assign(response,{ok:false,error:'SCREENSHOT_CONTEXT_UNAVAILABLE',failurePhase:'screenshot-context',requestId:'foreign'});if(mode==='wrong-phase')Object.assign(response,{ok:false,error:'SCREENSHOT_CONTEXT_UNAVAILABLE',failurePhase:'screenshot'});if(mode==='truncated')response.image.base64=png.subarray(0,-1).toString('base64');}
  if(request.command==='snapshot'){
   Object.assign(response,{ok:false,error:mode==='tree-timeout'?'READ_TIMEOUT':'READ_MOVING',failurePhase:mode==='tree-scroll'?'scroll-settle':mode==='tree-wrong-phase'?'collect-tree':'validate-root'});
   if(mode==='tree-foreign-request')response.requestId='foreign';
   if(mode==='tree-foreign-revision')response.collectorRevision--;
   if(mode==='tree-foreign-protocol')response.protocol=2;
  }
  const body=Buffer.from(JSON.stringify(response)),header=Buffer.alloc(4);header.writeUInt32BE(body.length);socket.end(Buffer.concat([header,body]));
 });});
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();if(!address||typeof address==='string')throw Error('fixture server');
 const newDriver=()=>{const driver=new AndroidDriver(device);
 driver.adb=async(args:string[])=>{if(args[0]!=='forward')throw Error('Unexpected ADB screenshot fallback');return Buffer.from(args[1]==='tcp:0'?String(address.port):'');};
 driver.shell=async(args:string[])=>{shellCalls.push(args);if(args[0]==='pm')return Buffer.from('package:dev.vilox.helper');if(args[0]==='settings')return Buffer.from('dev.vilox.helper/.TreeService');if(args[0]==='dumpsys'&&args[1]==='window')return Buffer.from(args[2]==='policy'?'showing=false':'mCurrentFocus=Window{1 u0 dev.vilox.demo/Main}\n cur=1x1\n mRotation=ROTATION_0');throw Error('Unexpected screenshot shell query');};
 return driver;};let driver=newDriver();
 const isolateNextCase=async()=>{await driver.close();driver=newDriver();};
 try{
  const observed=await driver.observe({tree:false});assert.equal(observed.appId,context.appId);assert.equal(observed.width,1);assert.equal(observed.screenshot,png.toString('base64'));assert.equal(observed.treeErrorCode,'SCREENSHOT_ONLY');
  for(const [failure,pattern] of [['geometry',/geometry mismatch/],['identity',/response is unconfirmed/],['protected',/SCREENSHOT_NATIVE_ERROR_6/],['truncated',/complete PNG/]] as const){mode=failure;await assert.rejects(driver.observe({tree:false}),pattern);if(failure==='identity')await isolateNextCase();}
  mode='transition';await assert.rejects(driver.observe({tree:false}),(error:any)=>error.code==='OBSERVATION_UNAVAILABLE'&&error.cause?.code==='SCREENSHOT_CONTEXT_CHANGED');
  for(const failure of ['SCREENSHOT_CONTEXT_UNAVAILABLE','NO_ACTIVE_WINDOW','STALE_ACTIVE_ROOT']){mode=failure;await assert.rejects(driver.observe({tree:false}),(error:any)=>error.code==='OBSERVATION_UNAVAILABLE'&&error.cause?.code===failure);}
  for(const failure of ['READ_TIMEOUT','foreign-transition','wrong-phase']){mode=failure;await assert.rejects(driver.observe({tree:false}),(error:any)=>error.code!=='OBSERVATION_UNAVAILABLE');if(failure==='foreign-transition')await isolateNextCase();}
  assert.equal(commands.filter(command=>command==='screenshot').length,12);assert.equal(commands.filter(command=>command==='health').length,5);assert.ok(commands.every(command=>command==='health'||command==='screenshot'));assert.deepEqual(shellCalls.map(args=>args[0]),Array(3).fill(['pm','settings']).flat());
  for(const failure of ['tree-root','tree-scroll']){mode=failure;const before:number=commands.length;await assert.rejects(driver.observe(),(error:any)=>error.code==='OBSERVATION_UNAVAILABLE'&&error.cause?.code==='READ_MOVING');assert.deepEqual(commands.slice(before),['snapshot']);}
  for(const failure of ['tree-timeout','tree-wrong-phase','tree-foreign-request','tree-foreign-revision','tree-foreign-protocol']){mode=failure;await assert.rejects(driver.observe(),(error:any)=>error.code===(failure.startsWith('tree-foreign')?'HELPER_RESPONSE_UNCONFIRMED':'OBSERVATION_UNAVAILABLE'));const partial=await driver.observe({screenshot:false});assert.equal(partial.treeComplete,false);assert.equal(partial.treeErrorCode,failure==='tree-timeout'?'READ_TIMEOUT':failure==='tree-wrong-phase'?'READ_MOVING':'HELPER_RESPONSE_UNCONFIRMED');if(failure.startsWith('tree-foreign'))await isolateNextCase();}
 }finally{try{await driver.close();}finally{await new Promise<void>(resolve=>server.close(()=>resolve()));}}
});

await test('ARTEMIS semantics reach Locator, occlusion, model observations and replay without exposing password metadata',async()=>{
 const {normalizeTree,redactAndroidTree}=await import('../../packages/device/dist/android-tree.js');
 const {targetGeometry}=await import('@vilox/device/integration'),{locate}=await import('../../packages/wright/dist/locator.js'),{modelObservation}=await import('@vilox/wright'),{observationFingerprint}=await import('../../packages/wright/dist/agent.js');
 const node=(id:string,rect:number[],extra:Record<string,unknown>={})=>({nodeId:id,package:'dev.vilox.demo',class:'android.widget.TextView',text:'',bounds:rect,'visible-to-user':true,enabled:true,...extra});
 const secret='private-field-fixture',raw=[node('w1',[0,0,100,100],{windowId:1,window_id:1,window_type:'application',window_layer:0,children:[
  node('w1/0',[10,5,90,25],{class:'android.widget.EditText',editable:true,hint:'Email',state_description:'invalid',error:'Required',pane_title:'Contact form','drawing-order':1}),
  node('w1/1',[10,30,90,45],{text:'Contact',is_heading:true,'drawing-order':2}),
  node('w1/2',[10,45,90,55],{password:true,text:secret,hint:secret,error:secret,state_description:secret,pane_title:secret,tooltip:secret,children:[node('w1/2/0',[12,46,80,54],{error:secret,text:secret})]}),
  node('w1/3',[10,65,90,95],{class:'android.widget.Button',text:'Submit',clickable:true,rawBounds:[10,65,90,110]}),
 ]}),node('w2',[0,60,100,100],{package:'input.method',class:'android.widget.FrameLayout',window_id:2,window_type:'input_method',window_layer:5,children:[node('w2/0',[0,60,30,90],{package:'input.method',text:'A',clickable:true})]})];
 const elements=normalizeTree(raw),observation:any={id:'current',deviceId:device.id,at:new Date().toISOString(),appId:'dev.vilox.demo',width:100,height:100,tree:'{}',elements,visibilityModel:'ancestor-clipped'};
 const input=locate(elements,{placeholder:'Email'})[0]!;assert.equal(input.errorText,'Required');assert.equal(input.paneTitle,'Contact form');assert.equal(input.stateDescription,'invalid');assert.equal(input.drawingOrder,1);
 assert.equal(locate(elements,{role:'heading'})[0]!.text,'Contact');assert.equal(locate(elements,{windowType:2,text:'A'}).length,1);
 const submit=locate(elements,{text:'Submit'})[0]!;assert.equal(submit.windowId,1);assert.deepEqual(submit.rawBounds,[10,65,90,110]);assert.equal(targetGeometry(submit,observation).reason,'occluded');
 const projected=modelObservation(observation);assert.equal(projected.elements.find(e=>e.id===input.id)!.errorText,'Required');assert.equal(JSON.stringify(projected).includes(secret),false);
 assert.equal(redactAndroidTree(JSON.stringify(raw),'json').includes(secret),false);
 assert.equal(redactAndroidTree(`<hierarchy><node password="true" text="${secret}" state-description="${secret}" error="${secret}"><node pane-title="${secret}"/></node></hierarchy>`,'xml').includes(secret),false);
 const before=observationFingerprint(observation),changed=structuredClone(observation);changed.elements.find((e:any)=>e.id===input.id).errorText='Invalid address';assert.notEqual(observationFingerprint(changed),before);
});

await test('shared frame leases preserve recording readers and retain failed source cleanup',async()=>{
 const {FrameSourcePool}=await import('../../packages/device/dist/frames.js');let starts=0,closes=0,fail=true;
 const pool=new FrameSourcePool(),factory=()=>{starts++;return{deviceId:'fixture',source:'fixture',mode:'continuous' as const,latest:()=>undefined,next:async()=>({sequence:1,receivedAt:new Date().toISOString(),mimeType:'image/png' as const,bytes:Buffer.alloc(0)}),droppedFrames:()=>2,close:async()=>{closes++;if(fail)throw Error('stream cleanup pending');}};};
 const [recording,timeline]=await Promise.all([pool.open(factory),pool.open(factory)]);assert.equal(starts,1);assert.equal(recording.droppedFrames!(),2);assert.equal(timeline.droppedFrames!(),2);await timeline.close();assert.equal(closes,0);await recording.next();
 await assert.rejects(recording.close(),/pending/);await assert.rejects(pool.open(factory),/cleanup/);fail=false;await pool.close();assert.equal(closes,2);
 await assert.rejects(recording.next(),/closed/);
});

await test('Android cleanup attempts independent resources but retains their forward dependency on failure',async()=>{
 const {AndroidDriver}=await import('@vilox/device/integration'),driver=new AndroidDriver(device),calls:string[]=[];
 for(const key of ['frameSources','webviews','treeReader','forwardOwner'])(driver as any)[key]={close:async()=>{calls.push(key);throw Error(key+' pending');}};
 await assert.rejects(driver.close(),(error:any)=>error instanceof AggregateError&&error.errors.length===3);
 assert.deepEqual(calls,['frameSources','webviews','treeReader']);
});

await test('recording shutdown retains frame-write failures and missing ADB never creates unknown ownership',async()=>{
 const {FrameRecording}=await import('../../packages/device/dist/frame-recording.js'),{AndroidRecording}=await import('../../packages/device/dist/android-recording.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-recording-fault-')),previous=process.env.VILOX_FFMPEG_PATH;
 // The encoder fixture only acknowledges bytes; real decoding is checked by test:media.
 const encoder=path.join(root,'encoder');await writeFile(encoder,"#!/usr/bin/env node\nconst fs=require('node:fs');process.stdin.resume();process.stdin.on('end',()=>fs.writeFileSync(process.argv.at(-1),Buffer.alloc(64)));\n",{mode:0o700});
 process.env.VILOX_FFMPEG_PATH=encoder;
 const sink={file:(...parts:string[])=>path.join(root,...parts),event:async()=>{},blob:async(runId:string,name:string,data:string|Uint8Array)=>{const relative=path.join('artifacts',runId,name);await writeFile(path.join(root,relative),data);return relative;}};
 let recording:InstanceType<typeof FrameRecording>|undefined,sequence=0,closed=false;const valid=Buffer.alloc(24);valid.writeUInt32BE(2,16);valid.writeUInt32BE(2,20);
 try{
  recording=new FrameRecording(sink,'fixture',async()=>({deviceId:device.id,source:'fault-fixture',mode:'continuous',latest:()=>undefined,next:async()=>{sequence++;if(sequence===3)recording!.quiesce();return{sequence,receivedAt:new Date().toISOString(),mimeType:'image/png',bytes:sequence===3?Buffer.alloc(24):valid};},close:async()=>{closed=true;}}));
  await recording.start();while(sequence<3)await new Promise(resolve=>setImmediate(resolve));
  const result=await recording.stop();assert.equal(result.completeness,'partial');assert.match(result.reason!,/dimensions/);assert.equal(closed,true);
  let calls=0;const android=new AndroidRecording(device,{adb:async()=>{calls++;return Buffer.alloc(0);},shell:async()=>{calls++;return Buffer.alloc(0);}},async()=>{throw Error('ADB not found');},sink,'fixture');
  await assert.rejects(android.start(),/ADB not found/);const missing=await android.stop();assert.equal(missing.completeness,'partial');assert.match(missing.reason!,/ADB not found/);assert.equal(calls,0);
 }finally{await recording?.stop();if(previous===undefined)delete process.env.VILOX_FFMPEG_PATH;else process.env.VILOX_FFMPEG_PATH=previous;await rm(root,{recursive:true,force:true});}
});

await test('owned device reverse routes preserve existing and replaced mappings',async()=>{
 const {DeviceTunnel,tunnelRoutes}=await import('@vilox/device/integration');
 assert.deepEqual(tunnelRoutes('127.0.0.1:5555 tcp:1111 ark:1@2 [Forward]\n127.0.0.1:5555 tcp:22334 tcp:33445 [Reverse]','harmony','127.0.0.1:5555'),[{devicePort:22334,hostPort:33445}]);
 const records=new Map<string,unknown>(),commands:string[][]=[];let route='',cleanup:(()=>Promise<void>)|undefined;
 const ownership:any={sessionId:'session_fixture',deviceId:device.id,store:{put:async(_kind:string,key:string,value:unknown)=>{records.set(key,structuredClone(value));},get:async(_kind:string,key:string)=>records.get(key)},retainResource:async(_name:string,close:()=>Promise<void>)=>{cleanup=close;}};
 const bridge=async(args:string[])=>{commands.push(args);if(args[1]==='--list')return route;if(args[1]==='--no-rebind'){route='usb tcp:22334 tcp:33445';return'';}if(args[1]==='--remove'){route='';return'';}throw Error('unexpected bridge operation');};
 const tunnel=await DeviceTunnel.open(device,33445,22334,ownership,bridge);assert.equal(tunnel.address,'127.0.0.1:22334');
 await assert.rejects(DeviceTunnel.open(device,33445,22334,ownership,bridge),/already has an owner/);
 route='usb tcp:22334 tcp:44444';await assert.rejects(tunnel.close(),/replaced/);assert.equal(commands.some(command=>command[1]==='--remove'),false);
 route='usb tcp:22334 tcp:33445';await cleanup!();assert.equal(route,'');assert.equal([...records.values()].every((value:any)=>value.state==='closed'),true);
});

await test('ArkWeb binds native socket UID and process start, journals forwards before creation and preserves replacement routes',async()=>{
 const {HarmonyWebViews}=await import('@vilox/device/integration'),{createServer}=await import('node:http');
 const rows=new Map<string,unknown>();let retained=false,foreign=false,reused=false,identityReads=0,hostPort=0,routePort=9222,removes=0;
 const server=createServer((_request,response)=>{response.setHeader('Content-Type','application/json');response.end(JSON.stringify([{type:'page',id:'demo',title:'Demo',url:'resource://rawfile/hybrid.html',webSocketDebuggerUrl:'ws://localhost:9222/devtools/page/demo'}]));});
 const store={put:async(kind:string,key:string,value:unknown)=>{rows.set(kind+'/'+key,structuredClone(value));},get:async(kind:string,key:string)=>rows.get(kind+'/'+key)} as any;
 const ownership={store,deviceId:'harmony-contract',sessionId:'owned-session',retainResource:async()=>{retained=true;}};
 const bridge={shell:async(args:string[])=>{
  const command=args.join(' ');if(command==='pidof dev.vilox.demo'){identityReads++;return'40';}if(command==='cat /proc/40/cmdline')return'dev.vilox.demo\0';
  if(command==='cat /proc/40/stat')return'40 (dev.vilox.demo) S '+Array.from({length:49},(_,i)=>String(i===18?(reused&&identityReads>1?200:100):0)).join(' ');
  if(command==='cat /proc/40/status')return'Uid:\t20020073\t20020073\t20020073\t20020073\n';
  if(command==='cat /proc/net/tcp /proc/net/tcp6')return` sl local_address rem_address st\n 0: 00000000:2406 00000000:0000 0A 0:0 00:0 0 ${foreign?'20020074':'20020073'} 0 64703\n`;
  throw Error('Unexpected discovery read '+command);
 },hdc:async(args:string[])=>{
  if(args.join(' ')==='fport ls')return hostPort?`harmony-contract tcp:${hostPort} tcp:${routePort} [Forward]`:'[Empty]';
  if(args[0]==='fport'&&args[1]==='rm'){removes++;hostPort=0;return'OK';}
  assert.ok(retained);assert.ok([...rows.values()].some((r:any)=>r.state==='starting'),'Durable intent must precede native route creation');
  hostPort=Number(args[1]!.slice(4));await new Promise<void>((resolve,reject)=>{server.once('error',reject);server.listen(hostPort,'127.0.0.1',resolve);});return'Forwardport result:OK';
 }};
 const views=new HarmonyWebViews('harmony-contract',ownership,'9222',bridge);
 try{
  foreign=true;await assert.rejects(views.execute('dev.vilox.demo',{type:'list'}),/App UID/);assert.equal(hostPort,0);foreign=false;
  assert.equal((await views.execute('dev.vilox.demo',{type:'list'}) as any).targets[0].id,'demo');
  reused=true;identityReads=0;await assert.rejects(views.execute('dev.vilox.demo',{type:'click',selector:'#submit',targetId:'demo',expectedUrl:'resource://rawfile/hybrid.html'}),/process or ArkWeb socket changed/);
  routePort=9223;await assert.rejects(views.close(),/owner changed/);assert.equal(removes,0);
  routePort=9222;await views.close();assert.equal(removes,1);assert.ok([...rows.values()].every((r:any)=>r.state==='closed'));
 }finally{routePort=9222;await views.close();if(server.listening)await new Promise<void>(resolve=>server.close(()=>resolve()));}
});

await test('Android forwards preserve lost allocation outcomes, reconcile absence and never remove replacements',async()=>{
 const {AndroidForwardOwner,AndroidForwardOwnershipError}=await import('@vilox/device/integration');
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-forward-'));
 try{
  let mode:'fail'|'lost'|'ok'='fail',allocations=0,removals=0;const forwards=new Map<string,string>();
  const records=async()=>{const dirs=await readdir(root);return(await Promise.all(dirs.map(async dir=>(await readdir(path.join(root,dir))).filter(name=>name.endsWith('.json')).map(name=>path.join(root,dir,name))))).flat();};
  const adb=async(args:string[])=>{
   if(args[0]==='forward'&&args[1]==='--no-rebind'){
    allocations++;const journals=await records();assert.equal(journals.length,forwards.size+1);const intent=JSON.parse(await readFile(journals.at(-1)!,'utf8'));
    assert.ok(journals.some(file=>file.endsWith(intent.id+'.json')));assert.ok((await Promise.all(journals.map(async file=>JSON.parse(await readFile(file,'utf8'))))).some(row=>row.state==='allocating'&&row.local===args[2]&&row.remote===args[3]),'Exact port intent must precede ADB');
    if(mode==='fail')throw new Error('adb: device offline');
    assert.equal(forwards.has(args[2]!),false);forwards.set(args[2]!,args[3]!);if(mode==='lost')throw Error('ADB response lost after effect');return Buffer.alloc(0);
   }
   if(args[0]==='forward'&&args[1]==='--list')return Buffer.from([...forwards].map(([l,r])=>'serial '+l+' '+r).concat('other localabstract:external tcp:1234').join('\n'));
   if(args[0]==='forward'&&args[1]==='--remove'){removals++;forwards.delete(args[2]!);return Buffer.from('');}
   throw new Error('unexpected adb '+args.join(' '));
  };
  const owner=new AndroidForwardOwner('serial',adb,root);
  await assert.rejects(owner.allocate('localabstract:vilox.helper'),/device offline/);
  assert.equal((await records()).length,0,'Native absence settles the failed intent');
  mode='lost';await assert.rejects(owner.allocate('localabstract:vilox.helper'),(error:any)=>error instanceof AndroidForwardOwnershipError&&error.code==='RECOVERY_REQUIRED');
  assert.equal(forwards.size,1);assert.equal((await records()).length,1);
  await assert.rejects(owner.close(),/allocation is unconfirmed/);const before=allocations;
  await assert.rejects(owner.allocate('localabstract:vilox.other'),/allocation is unconfirmed/);assert.equal(allocations,before);assert.equal(removals,0);
  forwards.clear();await owner.close();assert.equal((await records()).length,0);
  mode='ok';const out=await owner.allocate('localabstract:vilox.helper');
  assert.match(out.toString(),/^\d+$/);
  const out2=await owner.allocate('localabstract:vilox.other');
  assert.match(out2.toString(),/^\d+$/);
  forwards.set('tcp:'+out.toString(),'localabstract:replacement');await owner.close();
  assert.equal(removals,1);assert.equal(forwards.get('tcp:'+out.toString()),'localabstract:replacement');assert.equal((await records()).length,0);
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('Android explicit URL activities are App-bound, verified before dispatch and rejected on other platforms',async()=>{
 const {AndroidDriver}=await import('@vilox/device/integration'),{ActionSchema}=await import('@vilox/device/protocol'),{IosDriver}=await import('../../packages/device/dist/ios-wda.js'),{HarmonyDriver}=await import('../../packages/device/dist/harmony.js');
 const appId='dev.vilox.demo',url="bilibili://ksearch?keyword=it's&needle=$(id)",activity='.ui.intent.IntentHandlerActivity';
 const observed:Observation={id:'url-observation',deviceId:device.id,at:new Date().toISOString(),appId,width:100,height:100,tree:'{}',elements:[]};
 const driver=new AndroidDriver(device),commands:string[][]=[];let mode='valid',userReads=0,observations=0;
 driver.observe=async()=>({...observed,id:'fresh',appId:mode==='app-changed'&&++observations>1?'other.app':appId});
 driver.shell=async args=>{
  commands.push([...args]);
  if(args[0]==='am'&&args[1]==='get-current-user')return Buffer.from(mode==='unknown-user'?'unknown':mode==='user-changed'&&++userReads>1?'11':'10');
  if(args[0]==='cmd')return Buffer.from(mode==='missing'?'No activity found':mode==='foreign'?'other.app/.ui.intent.IntentHandlerActivity':mode==='wrong-class'?appId+'/.Other':appId+'/'+appId+'.ui.intent.IntentHandlerActivity');
  if(args[0]==='am'&&args[1]==='start'){if(mode==='lost-response')throw Error('Native response lost');return Buffer.from('Status: ok');}
  throw Error('Unexpected native request');
 };
 const action={type:'open_url' as const,observationId:observed.id,url,androidActivity:activity};
 for(const selected of [activity,appId+activity]){
  commands.length=0;await driver.act({...action,androidActivity:selected},observed);
  assert.deepEqual(commands[1],['cmd','package','resolve-activity','--brief','--user','10','-a','android.intent.action.VIEW','-d',url,'-n',appId+'/'+selected]);
  assert.deepEqual(commands.at(-1),['am','start','-W','--user','10','-a','android.intent.action.VIEW','-d',url,'-n',appId+'/'+selected]);
  assert.equal(commands.filter(args=>args[1]==='start').length,1);
 }
 for(const invalid of ['other.app/.Activity','.Activity --user 0','.Activity;id','.Activity/Other','Activity','..Activity','.Activity\n',''])assert.equal(ActionSchema.safeParse({...action,androidActivity:invalid}).success,false,invalid);
 for(const failure of ['missing','foreign','wrong-class','unknown-user','user-changed','app-changed']){
  mode=failure;commands.length=0;userReads=0;observations=0;await assert.rejects(driver.act(action,observed),(error:any)=>error.dispatched===false);assert.equal(commands.filter(args=>args[1]==='start').length,0,failure);
 }
 mode='lost-response';commands.length=0;await assert.rejects(driver.act(action,observed),/response lost/);assert.equal(commands.filter(args=>args[1]==='start').length,1,'A lost result cannot trigger an implicit retry');
 mode='valid';commands.length=0;await driver.act({type:'open_url',observationId:observed.id,url},observed);assert.deepEqual(commands,[['am','start','-W','-a','android.intent.action.VIEW','-d',url,'-p',appId]]);
 const quoting=new AndroidDriver(device);let wire:string[]=[];quoting.adb=async args=>{wire=args;return Buffer.alloc(0);};await quoting.shell(['am','start','-d',url,'-n',appId+'/.Activity$Nested']);assert.equal(wire[0],'shell');assert.ok(wire[1]!.includes("'bilibili://ksearch?keyword=it'\\''s&needle=$(id)'"));assert.ok(wire[1]!.includes("'dev.vilox.demo/.Activity$Nested'"));
 for(const platform of ['ios','harmony'] as const){
  let reads=0;const selected={...device,platform};const other=platform==='ios'?new IosDriver(selected,async()=>{reads++;throw Error('Unexpected WDA setup');}):new HarmonyDriver(selected);
  other.observe=async()=>{reads++;throw Error('Unexpected platform read');};await assert.rejects(other.act(action,{...observed,deviceId:selected.id}),/only supported on Android/);assert.equal(reads,0);
 }
});
