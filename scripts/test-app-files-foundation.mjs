import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp,readFile,writeFile,rm} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';import {createHash} from 'node:crypto';import {pathToFileURL} from 'node:url';
const base=path.resolve(process.env.VELA_FILES_VALIDATION??path.join(import.meta.dirname,'../packages/device/dist'));
const load=name=>import(pathToFileURL(path.join(base,name+'.js')).href);
const {AppFileRequest,AppFileResult,AppFilePreparation}=await load('app-files-contract'),{parseAppFileFrames,validateAppFileCapture,AppFileBudget,AppFileProcessOwner,AppFileCancelledError,AppFileOwnershipError}=await load('app-files'),
 {compileDeviceCommand}=await load('command'),{DeviceRuntime}=await load('runtime'),{startDeviceDaemon}=await load('daemon'),{DeviceClient}=await load('client'),
 {parseAppFileGateFrames}=await load('app-files'),{AndroidAppFiles}=await load('android-app-files'),{HarmonyAppFiles,harmonyFileRootProof}=await load('harmony-app-files');
process.env.MTEST_DEVICE_LOCK_ROOT=path.join(os.tmpdir(),'vela-files-contract-locks-'+process.pid);
const digest=data=>createHash('sha256').update(data).digest('hex'),at=()=>new Date().toISOString(),sleep=ms=>new Promise(r=>setTimeout(r,ms));
const options=AppFileRequest.parse({operation:'read',path:'cache/fixture.bin',maxBytes:1024});
const native=(bytes=Buffer.from([0,255,10,128]))=>({protocol:1,operation:'read',path:options.path,atomic:false,truncated:false,data:bytes.toString('base64'),bytes:bytes.length,sha256:digest(bytes),observedSize:bytes.length,changedDuringRead:false});
const capture=(device)=>({...native(),appId:'tv.danmaku.bili',deviceId:device.id,source:'android-run-as',scope:'app-data',containerIdentity:'10195:1:2',helperSha256:'a'.repeat(64),startedAt:at(),endedAt:at(),warnings:['non-atomic fixture']});
const harmonyApp='dev.vela.demo',debugCwd='/mnt/debug/100/debug_hap/'+harmonyApp,
 harmonyBundle={name:harmonyApp,applicationInfo:{bundleName:harmonyApp,debug:true,uid:20020073}},
 harmonyMounts='185 21 254:48 /app/el2/100/base/'+harmonyApp+' /mnt/debugtmp/100/debug_hap/'+harmonyApp+'/data/storage/el2/base rw,nosuid,nodev,noatime shared:12 - ext4 /dev/block/vdd rw\n'+
 '187 21 0:132 / /mnt/debug/100/debug_hap/'+harmonyApp+' rw,nodev,relatime shared:14 - sharefs /mnt/debugtmp/100/debug_hap/'+harmonyApp+' rw';
test('Harmony root admission binds the selected debug App, sharefs view and lower EL2 mount while retaining dev0 descriptor identity',()=>{
 const prove=(bundle=harmonyBundle,cwd=debugCwd,stat='directory:20020073:0:826803',mounts=harmonyMounts)=>harmonyFileRootProof(bundle,harmonyApp,cwd,stat,mounts),proof=prove();
 assert.equal(proof.rootIdentity,'20020073:0:826803');assert.equal(proof.appUid,20020073);assert.equal(proof.debugCwd,debugCwd);
 for(const bundle of [{...harmonyBundle,name:'foreign'},{...harmonyBundle,applicationInfo:{...harmonyBundle.applicationInfo,bundleName:'foreign'}},
  {...harmonyBundle,applicationInfo:{...harmonyBundle.applicationInfo,debug:false}},{...harmonyBundle,applicationInfo:{...harmonyBundle.applicationInfo,uid:2000}}])assert.throws(()=>prove(bundle));
 for(const cwd of ['/data/storage/el2/base',debugCwd+'/child',debugCwd.replace(harmonyApp,'foreign')])assert.throws(()=>prove(harmonyBundle,cwd));
 for(const stat of ['symbolic link:20020073:0:826803','directory:2000:0:826803','directory:20020073:0:x'])assert.throws(()=>prove(harmonyBundle,debugCwd,stat));
 for(const mounts of [harmonyMounts.replace(' - sharefs ',' - ext4 '),harmonyMounts.replace(' - ext4 ',' - tmpfs '),
  harmonyMounts.replace('/app/el2/100/base/'+harmonyApp,'/app/el2/101/base/'+harmonyApp),harmonyMounts.replace('sharefs /mnt/debugtmp/100/debug_hap/'+harmonyApp,'sharefs /mnt/debugtmp/100/debug_hap/foreign'),
  harmonyMounts+'\n'+harmonyMounts.split('\n')[0],harmonyMounts+'\n'+harmonyMounts.split('\n')[1],harmonyMounts.split('\n')[1]])assert.throws(()=>prove(harmonyBundle,debugCwd,'directory:20020073:0:826803',mounts));
 assert.notEqual(prove(harmonyBundle,debugCwd,'directory:20020073:0:826803',harmonyMounts.replace('shared:14','shared:15')).mountProof,proof.mountProof);
});
test('Harmony readonly files never stage tools; unknown preparation survives owner death without absence guesses',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-harmony-files-owner-')),device={id:'127.0.0.1:42424',name:'No device',platform:'harmony',kind:'simulator',status:'device'};let calls=0;
 const transport=async()=>{calls++;throw Error('No remote process permitted');},harmony=new HarmonyAppFiles(device,transport,root);
 try{
  await assert.rejects(harmony.files(harmonyApp,options),/显式 prepareFiles/);assert.equal(calls,0);
  for(const patch of [{kind:'physical'},{id:'192.168.1.2:5555'},{id:'127.0.0.1:65536'}])await assert.rejects(new HarmonyAppFiles({...device,...patch},transport,root).prepare(harmonyApp),/本机模拟器/);
  const {spawn}=await import('node:child_process'),child=spawn(process.execPath,['-e','']);await new Promise((resolve,reject)=>{child.once('error',reject);child.once('close',resolve);});
  const {mkdir}=await import('node:fs/promises'),directory=path.join(root,digest(Buffer.from(device.id))),id='files_'+'c'.repeat(32);await mkdir(directory);
  const record={version:1,id,serial:device.id,pid:child.pid,appId:harmonyApp,...harmonyFileRootProof(harmonyBundle,harmonyApp,debugCwd,'directory:20020073:0:826803',harmonyMounts),toolUid:2000,baseIdentity:'2000:65072:46',sha256:'a'.repeat(64),gateToken:'b'.repeat(32),state:'preparing'};
  const file=path.join(directory,id+'.json');await writeFile(file,JSON.stringify(record));assert.throws(()=>harmony.assertQuiescent(),AppFileOwnershipError);await assert.rejects(harmony.prepare(harmonyApp),AppFileOwnershipError);await assert.rejects(harmony.close(),/delayed writes cannot be excluded/);
  await assert.rejects(harmony.release(harmonyApp),/delayed writes cannot be excluded/);assert.deepEqual(JSON.parse(await readFile(file,'utf8')),record);assert.equal(calls,0);
 }finally{await rm(root,{recursive:true,force:true});}
});
test('Harmony temporary staging scope is mandatory and lifecycle results cannot cross App, device or platform',async()=>{
 const common={protocol:1,appId:'tv.danmaku.bili',deviceId:'fixture',preparationId:'files_'+'c'.repeat(32),containerIdentity:'20020073:0:826803',helperSha256:'a'.repeat(64),temporaryDirectory:'vela-files_'+'c'.repeat(32),prepared:true,warnings:['fixture']},value={...common,source:'harmony-debug-bundle',temporaryScope:'device-staging'};
 assert.equal(AppFilePreparation.safeParse(value).success,true);
 for(const patch of [{temporaryScope:undefined},{temporaryScope:'app-data'},{source:'android-run-as'}])assert.equal(AppFilePreparation.safeParse({...value,...patch}).success,false);
 const f=await fixture(1000,false,'harmony');try{
  f.driver.prepareFiles=async()=>({...value,deviceId:f.device.id});assert.equal((await f.runtime.execute(f.session.id,'harmony-valid','files_prepare',{})).status,'completed');
  for(const [i,patch] of [{appId:'foreign'},{deviceId:'foreign'},{source:'android-run-as',temporaryScope:undefined}].entries()){
   const foreign={...value,deviceId:f.device.id,...patch};if(foreign.source==='android-run-as')delete foreign.temporaryScope;
   assert.equal(AppFilePreparation.safeParse(foreign).success,true);f.driver.prepareFiles=async()=>foreign;assert.equal((await f.runtime.execute(f.session.id,'harmony-foreign-'+i,'files_prepare',{})).status,'unknown');await f.runtime.execute(f.session.id,'harmony-recover-'+i,'recover',{});
  }
 }finally{await f.close();}
});
test('gate drain/revoke receipts require exact owner UID inode token state and complete frames',()=>{
 const head={protocol:1,owner:'owned',pid:100,uid:501},result={protocol:1,gateIdentity:'501:1:2',gateToken:'a'.repeat(32),state:'revoked'},frame=(h=head,r=result)=>Buffer.from(JSON.stringify(h)+'\n'+JSON.stringify(r)+'\n');
 assert.equal(parseAppFileGateFrames(frame(),'owned',501,'501:1:2','a'.repeat(32),'revoked'),100);
 for(const [h,r] of [[{...head,owner:'foreign'},result],[{...head,uid:2000},result],[head,{...result,gateIdentity:'501:1:3'}],[head,{...result,gateToken:'b'.repeat(32)}],[head,{...result,state:'drained'}],[head,{...result,data:'private'}]])assert.throws(()=>parseAppFileGateFrames(frame(h,r),'owned',501,'501:1:2','a'.repeat(32),'revoked'),AppFileOwnershipError);
 assert.throws(()=>parseAppFileGateFrames(frame().subarray(0,-1),'owned',501,'501:1:2','a'.repeat(32),'revoked'),AppFileOwnershipError);
});
test('Android readonly files never install a tool and uncertain preparation survives owner death without remote guesses',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-android-files-owner-')),device={id:'emulator-424242',name:'No device',platform:'android',kind:'simulator',status:'device'};let calls=0;
 const android=new AndroidAppFiles(device,async()=>{calls++;throw Error('No remote process allowed');},root);
 try{
  await assert.rejects(android.files('app.test',options),/显式 prepareFiles/);assert.equal(calls,0);
  const physical=new AndroidAppFiles({...device,kind:'physical'},async()=>{calls++;return 'never';},root);await assert.rejects(physical.prepare('app.test'),/明确模拟器/);assert.equal(calls,0);
  const {spawn}=await import('node:child_process'),child=spawn(process.execPath,['-e','']);await new Promise((resolve,reject)=>{child.once('error',reject);child.once('close',resolve);});
  const {mkdir}=await import('node:fs/promises'),directory=path.join(root,digest(Buffer.from(device.id))),id='files_'+'c'.repeat(32);await mkdir(directory);
  const record={version:1,id,serial:device.id,pid:child.pid,appId:'app.test',user:'0',uid:501,rootIdentity:'501:1:2',cacheIdentity:'501:1:3',sha256:'a'.repeat(64),gateToken:'b'.repeat(32),state:'preparing'};
  const file=path.join(directory,id+'.json');await writeFile(file,JSON.stringify(record));assert.throws(()=>android.assertQuiescent(),AppFileOwnershipError);await assert.rejects(android.prepare('app.test'),AppFileOwnershipError);await assert.rejects(android.close(),/delayed writes cannot be excluded/);
  assert.deepEqual(JSON.parse(await readFile(file,'utf8')),record);assert.equal(calls,0);
 }finally{await rm(root,{recursive:true,force:true});}
});
test('CLI explicit tool lifecycle is strict and readonly file requests keep their existing schema',async()=>{
 const prepared=await compileDeviceCommand(['files','prepare','--session-id','owned','--timeout','15000']);assert.equal(prepared.method,'files_prepare');assert.deepEqual(prepared.params.input,{timeoutMs:15000});
 const released=await compileDeviceCommand(['files','release','--session-id','owned']);assert.equal(released.method,'files_release');assert.deepEqual(released.params.input,{});
 for(const args of [['files','prepare','--path','.'],['files','release','--timeout','5000'],['files','release','--max-bytes','1024']])await assert.rejects(compileDeviceCommand(args));
});
test('file release remains reachable after ownership failure but cannot clear unrelated recovery state',async()=>{
 const f=await fixture();let unresolved=false;
 f.driver.assertQuiescent=()=>{if(unresolved)throw new AppFileOwnershipError('owned native resources');};
 f.driver.prepareFiles=async()=>{unresolved=true;throw new AppFileOwnershipError('preparation unconfirmed');};
 f.driver.releaseFiles=async()=>{unresolved=false;return{protocol:1,appId:'tv.danmaku.bili',deviceId:f.device.id,source:'android-run-as',preparationIds:[],released:true};};
 try{
  const failure=await f.runtime.execute(f.session.id,'prepare-failure','files_prepare',{});assert.equal(failure.status,'unknown');
  await assert.rejects(f.runtime.execute(f.session.id,'blocked-snapshot','snapshot',{}),AppFileOwnershipError);
  const released=await f.runtime.execute(f.session.id,'release-ownership','files_release',{});assert.equal(released.status,'completed');
  await assert.rejects(f.runtime.execute(f.session.id,'needs-recovery','snapshot',{}),/请先恢复/);
  const recovered=await f.runtime.execute(f.session.id,'recover-after-release','recover',{});assert.equal(recovered.status,'completed');
 }finally{await f.close();}
});
async function fixture(timeout=1000,daemon=false,platform='android'){
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-files-contract-')),device={id:'files-fixture-'+path.basename(root),name:'No device operations',platform,kind:'simulator',status:'device'},
  driver={device,closed:false,observe:async()=>({id:'obs',deviceId:device.id,appId:'tv.danmaku.bili',at:at(),width:20,height:20,tree:'<hierarchy/>',treeFormat:'xml',treeComplete:true,treeScope:'active-window',elements:[{id:'one',text:'fixture',description:'',resourceId:'one',className:'Text',bounds:[0,0,10,10]}]}),launch:async()=>{},act:async()=>{throw Error('No UI mutation permitted');},close:async()=>{driver.closed=true;},startCapture:async()=>async()=>[]};
 const opts={discover:async()=>[device],makeDriver:()=>driver,nativeTimeoutMs:timeout};
 const server=daemon?await startDeviceDaemon(root,{...opts,idleTimeoutMs:0}):undefined,runtime=server?.runtime??new DeviceRuntime(root,opts),session=await runtime.open({deviceId:device.id,appId:'tv.danmaku.bili',owner:'file-contract-fixture'});
 return{root,driver,device,runtime,session,server,close:async()=>{if(server)await server.close();else await runtime.shutdown();await rm(root,{recursive:true,force:true});}};
}
test('strict public syntax, Unicode byte limit, bounds and CLI reject arbitrary roots and mutations',async()=>{
 for(const request of [{operation:'read',path:'.'},{operation:'read',path:'/outside'},{operation:'list',path:'../outside'},{operation:'list',path:'a//b'},
  {operation:'list',path:'a/./b'},{operation:'list',path:'a\\b'},{operation:'list',path:'\ud800'},{operation:'list',path:'中'.repeat(1366)},
  {operation:'read',path:'file',maxEntries:0},{operation:'list',path:'.',maxBytes:1023},{operation:'list',path:'.',maxEntries:1001},{operation:'read',path:'file',timeoutMs:10001},
  {operation:'remove',path:'file'},{operation:'read',path:'file',root:'/tmp'}])assert.equal(AppFileRequest.safeParse(request).success,false,JSON.stringify(request));
 assert.equal(AppFileRequest.parse({operation:'read',path:'缓存/二进制 ; $(literal).bin'}).maxBytes,65536);
 const cmd=await compileDeviceCommand(['files','list','--session-id','owned','--path','.','--max-entries','7']);assert.equal(cmd.method,'files');assert.equal(cmd.params.input.request.maxEntries,7);
 for(const args of [['files','read','--path','file','--max-entries','2'],['files','read','--path','../outside'],['files','push','--path','file'],['files','list','--path','.','--root','/tmp']])await assert.rejects(compileDeviceCommand(args));
});
test('protocol verifies both exact frames, owner/UID, binary bytes/hash and structured errors independent of exit code',()=>{
 const head={protocol:1,owner:'token',pid:123,uid:501},frame=(h=head,r=native())=>Buffer.from(JSON.stringify(h)+'\n'+JSON.stringify(r)+'\n');
 assert.deepEqual(parseAppFileFrames(frame(),'token',501,options).result,native());
 for(const h of [{...head,owner:'foreign'},{...head,uid:0},{...head,pid:1.5},{...head,extra:true}])assert.throws(()=>parseAppFileFrames(frame(h),'token',501,options));
 for(const r of [{...native(),data:'A==='},{...native(),bytes:1},{...native(),sha256:'0'.repeat(64)},{...native(),path:'foreign'},{...native(),atomic:true},{...native(),extra:true},
  {protocol:1,error:'PATH_OR_FILE_UNAVAILABLE'},{protocol:1,error:'INVALID_REQUEST',data:'private'}])assert.throws(()=>parseAppFileFrames(frame(head,r),'token',501,options));
 for(const raw of [Buffer.concat([frame(),Buffer.from('{}\n')]),Buffer.from([255]),frame().subarray(0,-1)])assert.throws(()=>parseAppFileFrames(raw,'token',501,options));
});
test('directory validator enforces identity, entry bounds, exact child paths, byte limits and non-atomic completeness',()=>{
 const input=AppFileRequest.parse({operation:'list',path:'.',maxBytes:1024,maxEntries:1}),head={protocol:1,owner:'token',pid:123,uid:501},entry={name:'file',path:'file',kind:'file',size:1,modifiedAt:at()},result={protocol:1,operation:'list',path:'.',atomic:false,truncated:false,listingComplete:true,entries:[entry]},parse=r=>parseAppFileFrames(Buffer.from(JSON.stringify(head)+'\n'+JSON.stringify(r)+'\n'),'token',501,input);
 assert.equal(parse(result).result.entries.length,1);
 for(const r of [{...result,listingComplete:false},{...result,entries:[entry,entry]},{...result,entries:[{...entry,path:'../outside'}]},{...result,entries:[{...entry,name:'long'.repeat(500),path:'long'.repeat(500)}]}])assert.throws(()=>parse(r));
 assert.equal(parse({...result,truncated:true,listingComplete:false,entries:[]}).result.listingComplete,false);
});
test('session-result validator rejects foreign device, App, platform, scope, modified bytes and unknown fields',()=>{
 const device={id:'device'},value=capture(device);assert.deepEqual(validateAppFileCapture(value,'tv.danmaku.bili','device','android',options),value);assert.equal(AppFileResult.safeParse(value).success,true);
 for(const patch of [{appId:'foreign'},{deviceId:'foreign'},{source:'ios-simctl-container'},{scope:'el2-base'},{bytes:0},{sha256:'0'.repeat(64)},{endedAt:'1970-01-01T00:00:00Z'},{complete:true}])assert.throws(()=>validateAppFileCapture({...value,...patch},'tv.danmaku.bili','device','android',options));
});
test('budget does not release a pending read, starts no later probe, and preserves first cancellation reason',async()=>{
 const budget=new AppFileBudget(100);let release;try{const reading=budget.read(async()=>{await new Promise(r=>{release=r;});return 'late';});await sleep(120);assert.equal(budget.controller.signal.aborted,true);release();await assert.rejects(reading,/超过预算/);let started=false;await assert.rejects(budget.read(async()=>{started=true;}));assert.equal(started,false);}finally{budget.close();}
 const external=new AbortController(),cancelled=new AppFileBudget(100,external.signal);try{const reading=cancelled.read(async()=>{external.abort();await sleep(120);});await assert.rejects(reading,AppFileCancelledError);}finally{cancelled.close();}
});
test('host cancellation owns a process and descendants until they are absent; pre-cancel never spawns',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-files-process-')),ready=path.join(root,'ready'),owner=new AppFileProcessOwner(),abort=new AbortController();let ids=[];
 try{
  const script=`process.on('SIGTERM',()=>{});const c=require('node:child_process').spawn(process.execPath,['-e',"process.on('SIGTERM',()=>{});setInterval(()=>{},1000)"],{stdio:'ignore'});require('node:fs').writeFileSync(${JSON.stringify(ready)},JSON.stringify([process.pid,c.pid]));setInterval(()=>{},1000)`;
  const reading=owner.capture(process.execPath,['-e',script],5000,1024,abort.signal);const until=Date.now()+3000;while(Date.now()<until){try{ids=JSON.parse(await readFile(ready,'utf8'));break;}catch{}await sleep(10);}assert.equal(ids.length,2);assert.throws(()=>owner.assertClosed());
  abort.abort();await assert.rejects(reading,AppFileCancelledError);owner.assertClosed();for(const pid of ids)assert.throws(()=>process.kill(pid,0));
  const pre=new AbortController();pre.abort();await assert.rejects(owner.capture(process.execPath,['-e',`require('node:fs').writeFileSync(${JSON.stringify(path.join(root,'never'))},'bad')`],1000,1024,pre.signal),AppFileCancelledError);await assert.rejects(readFile(path.join(root,'never')));
 }finally{for(const pid of ids)try{process.kill(pid,'SIGKILL');}catch{}await rm(root,{recursive:true,force:true});}
});
test('host timeout/overflow never returns partial success, and spawn failure is terminal',async()=>{
 const owner=new AppFileProcessOwner();await assert.rejects(owner.capture(process.execPath,['-e','setInterval(()=>{},1000)'],100,1024),/超过预算/);owner.assertClosed();
 // Allow host startup under whole-suite load; this assertion tests overflow,
 // while the preceding capture independently tests the short timeout.
 await assert.rejects(owner.capture(process.execPath,['-e',"process.on('SIGTERM',()=>{});process.stdout.write('x'.repeat(2048));setInterval(()=>{},1000)"],5000,1024),/输出超过边界/);owner.assertClosed();
 await assert.rejects(owner.capture('/no-vela-files-executable',[],1000,1024),/无法启动/);owner.assertClosed();
});
test('Runtime owns file receipts, denies unsupported adapters, serializes reads and refuses request reuse',async()=>{
 const f=await fixture();try{
  assert.equal((await f.runtime.execute(f.session.id,'unsupported','files',{request:options})).status,'rejected');let calls=0;f.driver.files=async()=>{calls++;return capture(f.device);};
  const first=await f.runtime.execute(f.session.id,'same-read','files',{request:options});assert.equal(first.status,'completed');assert.deepEqual(await f.runtime.execute(f.session.id,'same-read','files',{request:options}),first);assert.equal(calls,1);
  await assert.rejects(f.runtime.execute(f.session.id,'same-read','files',{request:{...options,path:'other'}}),/不能更换/);
  f.driver.files=async()=>({...capture(f.device),deviceId:'foreign'});assert.notEqual((await f.runtime.execute(f.session.id,'foreign','files',{request:options})).status,'completed');
  await f.runtime.close(f.session.id);await assert.rejects(f.runtime.execute(f.session.id,'after-close','files',{request:options}));
 }finally{await f.close();}
});
test('Runtime timeout aborts files and retains the lease until driver settlement',async()=>{
 const f=await fixture(100);let release,signal;try{f.driver.files=async(_app,_request,owned)=>{signal=owned;await new Promise(r=>{release=r;});throw new AppFileCancelledError('owner stopped');};
  const receipt=await f.runtime.execute(f.session.id,'pending','files',{request:options});assert.equal(receipt.errorCode,'NATIVE_TIMEOUT');assert.equal(signal.aborted,true);assert.ok(f.runtime.session(f.session.id).readAbort);
  await assert.rejects(f.runtime.close(f.session.id),/尚未结束/);assert.equal(f.driver.closed,false);release();await sleep(0);await f.runtime.close(f.session.id);assert.equal(f.driver.closed,true);
 }finally{release?.();await f.close();}
});
test('session close cancels files and waits for driver cleanup; disconnected clients cancel their pending reads',async()=>{
 for(const disconnected of [false,true]){
  const f=await fixture(5000,disconnected);let entered;const started=new Promise(r=>{entered=r;});let stopped=false,client;
  try{f.driver.files=async(_app,_request,signal)=>{entered();await new Promise(r=>signal.addEventListener('abort',r,{once:true}));await sleep(20);stopped=true;throw new AppFileCancelledError('cleaned');};
   let reading;if(disconnected){client=new DeviceClient(f.root);reading=client.call('files',{sessionId:f.session.id,requestId:'disconnect-read',input:{request:options}});reading.catch(()=>{});}else reading=f.runtime.execute(f.session.id,'close-read','files',{request:options});
   await started;if(disconnected){client.close();await assert.rejects(reading);const until=Date.now()+1000;while(!stopped&&Date.now()<until)await sleep(10);assert.equal(stopped,true);}await f.runtime.close(f.session.id);
   if(!disconnected)assert.equal((await reading).status,'cancelled');assert.equal(stopped,true);assert.equal(f.driver.closed,true);
  }finally{client?.close();await f.close();}
 }
});
test('unconfirmed file cleanup blocks unrelated operations, recovery and lease release until resolved',async()=>{
 const f=await fixture(5000);let unresolved=true;
 try{
  f.driver.assertQuiescent=()=>{if(unresolved)throw new AppFileOwnershipError('cleanup unconfirmed');};
  f.driver.close=async()=>{f.driver.assertQuiescent();f.driver.closed=true;};
  for(const method of ['snapshot','recover'])await assert.rejects(f.runtime.execute(f.session.id,'blocked-'+method,method,{}),AppFileOwnershipError);
  await assert.rejects(f.runtime.close(f.session.id),AppFileOwnershipError);assert.equal(f.driver.closed,false);assert.equal(f.runtime.activeSessionCount,1);
  unresolved=false;await f.runtime.close(f.session.id);assert.equal(f.driver.closed,true);assert.equal(f.runtime.activeSessionCount,0);
 }finally{unresolved=false;await f.close();}
 const budget=new AppFileBudget(100);try{await assert.rejects(budget.read(async()=>{await sleep(120);throw new AppFileOwnershipError('cleanup unconfirmed');}),AppFileOwnershipError);}finally{budget.close();}
});
