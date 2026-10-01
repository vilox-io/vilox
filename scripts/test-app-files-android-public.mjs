import assert from 'node:assert/strict';import {execFile,spawn} from 'node:child_process';import {promisify} from 'node:util';
import {mkdir,readFile,writeFile,readdir} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';import {createHash} from 'node:crypto';import {pathToFileURL} from 'node:url';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
const repo=path.resolve(import.meta.dirname,'..'),base=path.resolve(process.env.VELA_FILES_VALIDATION??path.join(repo,'packages/device/dist')),load=name=>import(pathToFileURL(path.join(base,name+'.js')).href),
 {DeviceSessionClient}=await load('sdk'),{DeviceClient}=await load('client'),{startDeviceDaemon}=await load('daemon'),{driverFor,adbPath}=await load('index'),{AndroidAppFiles}=await load('android-app-files');
const output=path.join(repo,'../work/vela-enterprise-goal/app-files','android-public-'+Date.now()),home=path.join(output,'home'),exec=promisify(execFile),adb=await adbPath(),deviceId='emulator-5560',appId='dev.vela.demo.compose',sleep=ms=>new Promise(resolve=>setTimeout(resolve,ms)),quote=v=>"'"+v.replaceAll("'","'\\''")+"'";
await mkdir(output,{recursive:true,mode:0o700});
const report={deviceId,appId,scope:'Actual selected Android simulator Compose Demo SDK/CLI/MCP; explicit owned code_cache tool preparation and lifecycle only. No Bilibili container writes/reads, user data mutation, physical device, trust/privilege/account changes or product/packaged desktop acceptance.',source:base,phases:[],cleanupErrors:[],passed:false,closed:false};
let daemon,client,session,mcp,prepared,actions=0;const holders=[];
const phase=name=>{report.phases.push(name);console.log(JSON.stringify({phase:name}));};
const shell=async args=>(await exec(adb,['-s',deviceId,'shell',args.map(quote).join(' ')],{timeout:15000,maxBuffer:1024*1024})).stdout.trim();
const recordDirectory=path.join(process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),'android-files',createHash('sha256').update(deviceId).digest('hex'));
async function record(){return JSON.parse(await readFile(path.join(recordDirectory,prepared.preparationId+'.json'),'utf8'));}
async function holdGate(){
 const r=await record(),command='exec 3<'+quote(prepared.temporaryDirectory+'/gate')+'; flock -x 3 3<&3 || exit 1; printf "locked\\n"; sleep 2; exec 3<&-; printf "closed\\n"';
 const child=spawn(adb,['-s',deviceId,'exec-out',['run-as',appId,'--user',r.user,'sh','-c',command].map(quote).join(' ')],{detached:true,stdio:['ignore','pipe','pipe']});let text='';child.stdout.on('data',part=>text+=part);
 let timer=setTimeout(()=>{try{process.kill(-child.pid,'SIGKILL');}catch{}},8000);const done=new Promise((resolve,reject)=>{child.once('error',reject);child.once('close',(code,signal)=>{clearTimeout(timer);resolve({code,signal,text});});});holders.push({child,done});
 for(let i=0;i<100&&!text.startsWith('locked\n');i++)await sleep(10);assert.ok(text.startsWith('locked\n'),'actual gate lock was not admitted');return{child,done};
}
async function nativeReading(){
 for(let i=0;i<100;i++){
  const rows=(await shell(['ps','-A','-w','-o','PID,NAME,ARGS'])).split('\n').filter(line=>line.trim().split(/\s+/)[1]==='vela-app-files'&&line.includes('--root')&&line.includes('/data/user/0/'+appId));
  if(rows.length===1){report.nativeReadingProcess=rows[0];return;}await sleep(10);
 }
 throw Error('Did not observe an actual gated remote native read process');
}
try{
 assert.equal(await shell(['getprop','ro.kernel.qemu']),'1');
 daemon=await startDeviceDaemon(home,{nativeTimeoutMs:120000,makeDriver:device=>{assert.equal(device.id,deviceId);assert.equal(device.kind,'simulator');const driver=driverFor(device),act=driver.act.bind(driver);driver.act=(...args)=>{actions++;return act(...args);};return driver;}});client=new DeviceClient(home);
 const opened=await client.call('open',{deviceId,appId,owner:'Android App files public acceptance',launch:'reuse',startupTimeoutMs:60000},150000);session=new DeviceSessionClient(client,opened);phase('actual helper-backed session owns the selected simulator and Compose Demo');
 const absent=await client.call('files',{sessionId:opened.id,requestId:'unprepared-read',input:{request:{operation:'list',path:'.'}}});assert.equal(absent.status,'rejected');assert.match(absent.error,/显式 prepareFiles/);phase('readonly unprepared query refused; no implicit tool installation');
 const first=await session.prepareFiles({timeoutMs:15000},'explicit-prepare');assert.equal(first.receipt.dispatched,true);assert.equal(first.value.prepared,true);prepared=first.value;report.prepared=first;phase('SDK explicitly prepared provenance-verified tool and admitted gate/container');
 const request={operation:'read',path:prepared.temporaryDirectory+'/vela-app-files',maxBytes:1024,timeoutMs:10000},read=await session.files(request,'sdk-binary');assert.equal(read.receipt.dispatched,false);assert.equal(read.value.bytes,1024);assert.equal(read.value.truncated,true);
 const assets=process.env.VELA_DEVICE_ASSETS??path.join(path.dirname(base),'assets'),manifest=JSON.parse(await readFile(path.join(assets,'app-files/manifest.json'),'utf8')),target=manifest.targets['linux-arm64'],bytes=await readFile(path.join(assets,'app-files',target.file));assert.equal(read.value.helperSha256,target.sha256);assert.deepEqual(Buffer.from(read.value.data,'base64'),bytes.subarray(0,1024));assert.equal(read.value.sha256,createHash('sha256').update(bytes.subarray(0,1024)).digest('hex'));report.sdk=read;
 assert.deepEqual(await client.call('files',{sessionId:opened.id,requestId:'sdk-binary',input:{request}}),read.receipt);assert.equal((await record()).state,'ready');phase('SDK bounded binary/hash and receipt reuse; actual exclusive drain preserved preparation');
 const cli=path.join(base,'device-cli.js'),listing=JSON.parse((await exec(process.execPath,[cli,'files','list','--home',home,'--session-id',opened.id,'--path',prepared.temporaryDirectory,'--timeout','10000'],{timeout:30000,maxBuffer:2*1024*1024})).stdout);assert.equal(listing.status,'completed');assert.equal(listing.result.result.entries.length,2);report.cli=listing;phase('actual CLI listing uses the same App/container and tool lifecycle');
 mcp=new Client({name:'vela-android-files-acceptance',version:'1'});await mcp.connect(new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',home],env:{...(process.env.ELECTRON_RUN_AS_NODE==='1'?{ELECTRON_RUN_AS_NODE:'1'}:{}),...(process.env.VELA_DEVICE_ASSETS?{VELA_DEVICE_ASSETS:process.env.VELA_DEVICE_ASSETS}:{})},stderr:'pipe'}));const catalog=await mcp.listTools();
 assert.equal(catalog.tools.find(tool=>tool.name==='device_files').annotations.readOnlyHint,true);assert.equal(catalog.tools.find(tool=>tool.name==='device_files_prepare').annotations.readOnlyHint,false);assert.equal(catalog.tools.find(tool=>tool.name==='device_files_release').annotations.readOnlyHint,false);
 const packet=await mcp.callTool({name:'device_files',arguments:{sessionId:opened.id,requestId:'mcp-binary',request}});assert.notEqual(packet.isError,true);const received=JSON.parse(packet.content.find(item=>item.type==='text').text);assert.equal(received.result.sha256,read.value.sha256);report.mcp=received;phase('actual MCP read/lifecycle annotations and exact binary result');
 const holder=await holdGate(),cancelling=client.call('files',{sessionId:opened.id,requestId:'cancel-active-native',input:{request}});await nativeReading();await session.cancel();const cancelled=await cancelling;assert.equal(cancelled.status,'cancelled');assert.equal((await record()).state,'revoked');assert.equal((await holder.done).text,'locked\nclosed\n');report.cancelled=cancelled;
 await assert.rejects(session.files(request),/ownership is unresolved/);await session.releaseFiles('release-cancelled');prepared=undefined;phase('actual native cancellation confirmed monotonic revocation; later reads blocked until explicit release');
 const fromCli=JSON.parse((await exec(process.execPath,[cli,'files','prepare','--home',home,'--session-id',opened.id],{timeout:30000,maxBuffer:65536})).stdout);assert.equal(fromCli.status,'completed');prepared=fromCli.result.result;report.cliPrepare=fromCli;
 const releasePacket=await mcp.callTool({name:'device_files_release',arguments:{sessionId:opened.id,requestId:'mcp-release'}});assert.notEqual(releasePacket.isError,true);const released=JSON.parse(releasePacket.content.find(item=>item.type==='text').text);assert.equal(released.status,'completed');assert.deepEqual(released.result.preparationIds,[prepared.preparationId]);prepared=undefined;phase('actual CLI prepare and MCP release remove only their admitted temporary files');
 prepared=(await session.prepareFiles()).value;
 const finalHolder=await holdGate(),closingRead=client.call('files',{sessionId:opened.id,requestId:'close-active-native',input:{request:{...request,path:prepared.temporaryDirectory+'/vela-app-files'}}});await nativeReading();await session.close();session=undefined;assert.equal((await closingRead).status,'cancelled');assert.equal((await finalHolder.done).text,'locked\nclosed\n');prepared=undefined;assert.equal(actions,0);report.uiActions=actions;phase('actual close waited for native revocation/removal before machine-wide device handoff');
 assert.deepEqual((await readdir(recordDirectory)).filter(name=>name.endsWith('.json')),[]);
 const remaining=(await shell(['ps','-A','-w','-o','PID,NAME,ARGS'])).split('\n').filter(line=>line.trim().split(/\s+/)[1]==='vela-app-files'&&line.includes('/data/user/0/'+appId));assert.deepEqual(remaining,[]);report.ownedNativeProcessesAfterClose=0;
 const nonDebuggable=new AndroidAppFiles({id:deviceId,platform:'android',kind:'simulator',status:'device',name:'Selected emulator'},adbPath);await assert.rejects(nonDebuggable.prepare('dev.vela.demo'),/被拒绝/);await nonDebuggable.close();phase('nondebuggable Demo preparation refused before any temporary tool write');
 report.passed=true;
}catch(error){report.error=String(error.stack??error);}
finally{
 for(const cleanup of [()=>session?.close(),()=>mcp?.close(),()=>{client?.close();},()=>daemon?.close()])try{await cleanup();}catch(error){report.cleanupErrors.push(String(error));}
 for(const holder of holders){try{process.kill(-holder.child.pid,'SIGKILL');}catch{}try{await holder.done;}catch(error){report.cleanupErrors.push(String(error));}}
 report.closed=report.cleanupErrors.length===0;if(!report.closed)report.passed=false;
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,closed:report.closed,phases:report.phases.length,error:report.error,cleanupErrors:report.cleanupErrors}));if(!report.passed)process.exitCode=1;
}
