import assert from 'node:assert/strict';import {execFile,spawn} from 'node:child_process';import {promisify} from 'node:util';
import {mkdir,readFile,writeFile,readdir} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';import {createHash,randomUUID} from 'node:crypto';import {pathToFileURL} from 'node:url';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
const repo=path.resolve(import.meta.dirname,'..'),base=path.resolve(process.env.VELA_FILES_VALIDATION??path.join(repo,'packages/device/dist')),load=name=>import(pathToFileURL(path.join(base,name+'.js')).href),
 {DeviceSessionClient}=await load('sdk'),{DeviceClient}=await load('client'),{startDeviceDaemon}=await load('daemon'),{driverFor}=await load('index'),{hdcPath}=await load('harmony-transport'),{DeviceLock}=await load('lease');
const output=path.join(repo,'../work/vela-enterprise-goal/app-files','harmony-public-'+Date.now()),home=path.join(output,'home'),exec=promisify(execFile),hdc=await hdcPath(),deviceId='127.0.0.1:5555',appId='dev.vela.demo',sleep=ms=>new Promise(resolve=>setTimeout(resolve,ms)),quote=v=>"'"+v.replaceAll("'","'\\''")+"'",digest=data=>createHash('sha256').update(data).digest('hex');
await mkdir(output,{recursive:true,mode:0o700});
const report={deviceId,appId,scope:'Selected local Harmony simulator Demo SDK/CLI/MCP with real shared machine lease, explicit shell-owned staging and owned synthetic EL2 fixture. Foundation only; no Bilibili user-file access, physical devices, trust/privilege/account changes or packaged desktop acceptance.',source:base,phases:[],cleanupErrors:[],passed:false,closed:false};
let daemon,client,session,mcp,prepared,actions=0,fixtureIdentity,rootIdentity;const holders=[],fixture='cache/vela-files-fixture-'+randomUUID().replaceAll('-',''),filename='二进制 ; $(literal).bin',fixtureFiles=[],lock=new DeviceLock();
const phase=name=>{report.phases.push(name);console.log(JSON.stringify({phase:name}));};
const shell=async(args,app=false)=>{const raw=(await exec(hdc,['-t',deviceId,'shell',...(app?['-b',appId]:[]),args.map(quote).join(' ')],{timeout:15000,maxBuffer:1024*1024})).stdout.trim();assert.ok(!raw.startsWith('[Fail]'),raw);return raw;},appShell=args=>shell(args,true),dataRegion='data/storage/el2/base';
const recordDirectory=path.join(process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),'harmony-files',digest(Buffer.from(deviceId)));
async function record(){return JSON.parse(await readFile(path.join(recordDirectory,prepared.preparationId+'.json'),'utf8'));}
async function holdGate(){
 const r=await record(),command='exec 3<'+quote('/data/local/tmp/'+prepared.temporaryDirectory+'/gate')+'; flock -x 3 3<&3 || exit 1; printf "locked\\n"; sleep 4; exec 3<&-; printf "closed\\n"';
 const child=spawn(hdc,['-t',deviceId,'shell',['sh','-c',command].map(quote).join(' ')],{detached:true,stdio:['ignore','pipe','pipe']});let text='';child.stdout.on('data',part=>text+=part);
 const timer=setTimeout(()=>{try{process.kill(-child.pid,'SIGKILL');}catch{}},10000),done=new Promise((resolve,reject)=>{child.once('error',reject);child.once('close',(code,signal)=>{clearTimeout(timer);resolve({code,signal,text});});});holders.push({child,done});
 for(let i=0;i<100&&!text.startsWith('locked\n');i++)await sleep(10);assert.ok(text.startsWith('locked\n'),'exact remote gate lock marker missing');assert.equal(r.toolUid,2000);return{child,done};
}
async function nativeReading(){
 for(let i=0;i<100;i++){
  const rows=(await shell(['ps','-A','-w','-o','PID,NAME,ARGS'])).split('\n').filter(line=>line.trim().split(/\s+/)[1]==='vela-app-files'&&line.includes('--root')&&line.includes('/debug_hap/'+appId+'/'));
  if(rows.length===1){report.nativeReadingProcess=rows[0];return;}await sleep(10);
 }
 throw Error('Actual gated Harmony native read process was not observed');
}
async function remember(name){const identity=await appShell(['stat','-c','%u:%d:%i',dataRegion+'/'+fixture+'/'+name]);assert.match(identity,/^\d+:\d+:\d+$/);fixtureFiles.push({name,identity});}
async function cleanupFixture(){
 if(!fixtureIdentity)return;
 assert.equal(await appShell(['stat','-c','%u:%d:%i',dataRegion]),rootIdentity);
 assert.equal(await appShell(['stat','-c','%u:%d:%i',dataRegion+'/'+fixture]),fixtureIdentity);
 for(const {name,identity} of fixtureFiles){const file=dataRegion+'/'+fixture+'/'+name;assert.equal(await appShell(['stat','-c','%u:%d:%i',file]),identity);assert.equal(await appShell(['sh','-c','rm '+quote(file)+' && printf removed']),'removed');}
 assert.equal(await appShell(['sh','-c','rmdir '+quote(dataRegion+'/'+fixture)+' && printf removed']),'removed');fixtureIdentity=undefined;
}
try{
 assert.equal(await shell(['uname','-m']),'aarch64');
 daemon=await startDeviceDaemon(home,{nativeTimeoutMs:120000,makeDriver:device=>{assert.equal(device.id,deviceId);assert.equal(device.kind,'simulator');const driver=driverFor(device),act=driver.act.bind(driver);driver.act=(...args)=>{actions++;return act(...args);};return driver;}});client=new DeviceClient(home);
 const opened=await client.call('open',{deviceId,appId,owner:'Harmony App files public acceptance',launch:'reuse',startupTimeoutMs:60000},150000);session=new DeviceSessionClient(client,opened);phase('actual official-control session owns the selected local simulator and Demo');
 const contender=new DeviceLock();await assert.rejects(contender.acquire({file:(...parts)=>path.join(output,'contender',...parts)},deviceId),/owned by another run/);await contender.release();phase('independent contender refused by the real machine-wide device lease');
 const absent=await client.call('files',{sessionId:opened.id,requestId:'unprepared-read',input:{request:{operation:'list',path:'.'}}});assert.equal(absent.status,'rejected');assert.match(absent.error,/显式 prepareFiles/);phase('readonly unprepared query refused without implicit staging');
 const first=await session.prepareFiles({timeoutMs:15000},'explicit-prepare');assert.equal(first.receipt.dispatched,true);prepared=first.value;assert.equal(prepared.source,'harmony-debug-bundle');assert.equal(prepared.temporaryScope,'device-staging');rootIdentity=prepared.containerIdentity;assert.match(rootIdentity,/^20020073:0:\d+$/);report.prepared=first;phase('SDK explicitly prepared verified ELF and gate in device staging with separate App root identity');
 // Explicit acceptance fixture setup, separate from the readonly public API.
 const relative=dataRegion+'/'+fixture,helper='/data/local/tmp/'+prepared.temporaryDirectory+'/vela-app-files';
 report.fixtureIntent={path:fixture};
 const created=await appShell(['sh','-c','umask 077 && mkdir '+quote(relative)+' && stat -c %u:%d:%i '+quote(relative)]);if(/^\d+:\d+:\d+$/.test(created))fixtureIdentity=created;assert.match(created,/^20020073:0:\d+$/);report.fixtureIntent.identity=created;
 assert.equal(await appShell(['sh','-c','cp '+quote(helper)+' '+quote(relative+'/'+filename)+' && printf copied']),'copied');await remember(filename);
 report.specialFixtureRefusals=[];
 for(const [name,command] of [['fifo','mkfifo '+quote(relative+'/fifo')],['outside-link','ln -s '+quote(helper)+' '+quote(relative+'/outside-link')]]){
  const created=await appShell(['sh','-c',command+' && printf created']);
  if(created==='created')await remember(name);
  else{assert.ok(created.endsWith(': Operation not permitted'),created);report.specialFixtureRefusals.push({name,error:created,nativeReadAccepted:false,reason:'Official sharefs view forbids this fixture; actual native special-file read remains untested on Harmony'});}
 }
 report.fixture={path:fixture,identity:fixtureIdentity,files:fixtureFiles};
 const assets=process.env.VELA_DEVICE_ASSETS??path.join(path.dirname(base),'assets'),manifest=JSON.parse(await readFile(path.join(assets,'app-files/manifest.json'),'utf8')),target=manifest.targets['linux-arm64'],bytes=await readFile(path.join(assets,'app-files',target.file));
 const request={operation:'read',path:fixture+'/'+filename,maxBytes:1024,timeoutMs:10000},read=await session.files(request,'sdk-binary');assert.equal(read.receipt.dispatched,false);assert.equal(read.value.bytes,1024);assert.equal(read.value.truncated,true);assert.equal(read.value.source,'harmony-debug-bundle');assert.equal(read.value.scope,'el2-base');assert.equal(read.value.helperSha256,target.sha256);assert.deepEqual(Buffer.from(read.value.data,'base64'),bytes.subarray(0,1024));assert.equal(read.value.sha256,digest(bytes.subarray(0,1024)));report.sdk=read;
 assert.deepEqual(await client.call('files',{sessionId:opened.id,requestId:'sdk-binary',input:{request}}),read.receipt);assert.equal((await record()).state,'ready');phase('SDK Unicode literal path, bounded binary/hash and receipt reuse; exclusive drain preserves preparation');
 await assert.rejects(client.call('files',{sessionId:opened.id,requestId:'traversal',input:{request:{...request,path:'../outside'}}}),/Invalid parameters/);assert.equal((await record()).state,'ready');phase('public traversal refused before native dispatch');
 const cli=path.join(base,'device-cli.js'),listing=JSON.parse((await exec(process.execPath,[cli,'files','list','--home',home,'--session-id',opened.id,'--path',fixture,'--timeout','10000'],{timeout:30000,maxBuffer:2*1024*1024})).stdout);assert.equal(listing.status,'completed');assert.equal(listing.result.result.entries.length,fixtureFiles.length);
 for(const {name} of fixtureFiles)assert.equal(listing.result.result.entries.find(entry=>entry.name===name).kind,name==='fifo'?'other':name==='outside-link'?'symlink':'file');report.cli=listing;phase('actual CLI enumerates every admitted fixture; sharefs special-file creation refusals recorded separately');
 mcp=new Client({name:'vela-harmony-files-acceptance',version:'1'});await mcp.connect(new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',home],env:{...(process.env.ELECTRON_RUN_AS_NODE==='1'?{ELECTRON_RUN_AS_NODE:'1'}:{}),...(process.env.VELA_DEVICE_ASSETS?{VELA_DEVICE_ASSETS:process.env.VELA_DEVICE_ASSETS}:{})},stderr:'pipe'}));const catalog=await mcp.listTools();
 assert.equal(catalog.tools.find(tool=>tool.name==='device_files').annotations.readOnlyHint,true);for(const name of ['device_files_prepare','device_files_release'])assert.equal(catalog.tools.find(tool=>tool.name===name).annotations.readOnlyHint,false);
 const packet=await mcp.callTool({name:'device_files',arguments:{sessionId:opened.id,requestId:'mcp-binary',request}});assert.notEqual(packet.isError,true);const received=JSON.parse(packet.content.find(item=>item.type==='text').text);assert.equal(received.result.sha256,read.value.sha256);report.mcp=received;phase('actual MCP returns exact binary capture and distinct readonly/lifecycle annotations');
 for(const name of fixtureFiles.map(file=>file.name).filter(name=>['outside-link','fifo'].includes(name))){
  const rejected=await client.call('files',{sessionId:opened.id,requestId:'reject-'+name,input:{request:{...request,path:fixture+'/'+name}}});assert.equal(rejected.status,'rejected');assert.match(rejected.error,/PATH_OR_FILE_UNAVAILABLE/);assert.equal(rejected.result,undefined);assert.equal((await record()).state,'cleanup');await session.releaseFiles('release-'+name);prepared=(await session.prepareFiles()).value;
 }phase('special-file coverage recorded; sharefs creation refusals are exclusions from actual native read acceptance');
 const holder=await holdGate(),cancelling=client.call('files',{sessionId:opened.id,requestId:'cancel-active-native',input:{request}});await nativeReading();await session.cancel();const cancelled=await cancelling;assert.equal(cancelled.status,'cancelled');assert.equal((await record()).state,'cleanup');assert.equal((await holder.done).text,'locked\nclosed\n');report.cancelled=cancelled;
 await assert.rejects(session.files(request),/ownership is unresolved/);await session.releaseFiles('release-cancelled');prepared=undefined;phase('actual gated native cancellation confirmed revocation; further reads blocked until release');
 const fromCli=JSON.parse((await exec(process.execPath,[cli,'files','prepare','--home',home,'--session-id',opened.id],{timeout:30000,maxBuffer:65536})).stdout);assert.equal(fromCli.status,'completed');prepared=fromCli.result.result;report.cliPrepare=fromCli;
 const releasePacket=await mcp.callTool({name:'device_files_release',arguments:{sessionId:opened.id,requestId:'mcp-release'}});assert.notEqual(releasePacket.isError,true);const released=JSON.parse(releasePacket.content.find(item=>item.type==='text').text);assert.equal(released.status,'completed');assert.deepEqual(released.result.preparationIds,[prepared.preparationId]);prepared=undefined;phase('actual CLI prepare and MCP release remove only admitted device-staging files');
 prepared=(await session.prepareFiles()).value;const finalHolder=await holdGate(),closing=client.call('files',{sessionId:opened.id,requestId:'close-active-native',input:{request}});await nativeReading();await session.close();session=undefined;assert.equal((await closing).status,'cancelled');assert.equal((await finalHolder.done).text,'locked\nclosed\n');prepared=undefined;
 assert.deepEqual((await readdir(recordDirectory)).filter(name=>name.endsWith('.json')),[]);const remaining=(await shell(['ps','-A','-w','-o','PID,NAME,ARGS'])).split('\n').filter(line=>line.trim().split(/\s+/)[1]==='vela-app-files');assert.deepEqual(remaining,[]);report.ownedNativeProcessesAfterClose=0;assert.equal(actions,0);report.uiActions=actions;phase('actual close waited for native exit and staging/journal removal before handoff');
 await lock.acquire({file:(...parts)=>path.join(output,...parts)},deviceId);await cleanupFixture();await lock.release();phase('new lease admitted after close; owned synthetic fixture removed by exact inode checks');report.passed=true;
}catch(error){report.error=String(error.stack??error);}
finally{
 if(session&&fixtureIdentity)try{await cleanupFixture();}catch(error){report.cleanupErrors.push(String(error));}
 for(const cleanup of [()=>session?.close(),()=>mcp?.close(),()=>{client?.close();},()=>daemon?.close()])try{await cleanup();}catch(error){report.cleanupErrors.push(String(error));}
 for(const holder of holders){try{process.kill(-holder.child.pid,'SIGKILL');}catch{}try{await holder.done;}catch(error){report.cleanupErrors.push(String(error));}}
 if(fixtureIdentity)try{await lock.acquire({file:(...parts)=>path.join(output,...parts)},deviceId);await cleanupFixture();}catch(error){report.cleanupErrors.push(String(error));}
 try{await lock.release();}catch(error){report.cleanupErrors.push(String(error));}
 report.closed=report.cleanupErrors.length===0;if(!report.closed)report.passed=false;await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,closed:report.closed,phases:report.phases.length,error:report.error,cleanupErrors:report.cleanupErrors}));if(!report.passed)process.exitCode=1;
}
