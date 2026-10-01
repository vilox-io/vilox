import assert from 'node:assert/strict';
import {execFile,spawn} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir,readFile,writeFile,lstat,readdir,open,rename,unlink} from 'node:fs/promises';
import {createReadStream} from 'node:fs';
import {randomUUID,createHash} from 'node:crypto';
import path from 'node:path';
import os from 'node:os';
import {pathToFileURL} from 'node:url';
const [platform,outputArg,...extra]=process.argv.slice(2);
const repetitions=extra.length?Number(extra[1]):4;
assert.ok(['android','ios','harmony'].includes(platform));assert.ok(outputArg);assert.ok(!extra.length||extra.length===2&&extra[0]==='--fixture-repetitions'&&[1,4].includes(repetitions));
assert.ok(process.env.VELA_FILES_VALIDATION&&process.env.VELA_DEVICE_ASSETS);
const base=path.resolve(process.env.VELA_FILES_VALIDATION),assets=path.resolve(process.env.VELA_DEVICE_ASSETS),output=path.resolve(outputArg),home=path.join(output,'home');
await mkdir(output,{mode:0o700});
const load=name=>import(pathToFileURL(path.join(base,name+'.js')).href);
const {DeviceClient}=await load('client'),{DeviceSessionClient}=await load('sdk'),{startDeviceDaemon}=await load('daemon'),{driverFor,adbPath}=await load('index'),{hdcPath}=await load('harmony-transport'),{DeviceLock}=await load('lease'),{AppFileProcessOwner,parseAppFileGateFrames}=await load('app-files');
const deviceId={android:'emulator-5560',ios:'C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4',harmony:'127.0.0.1:5555'}[platform],appId={android:'dev.vela.demo.compose',ios:'dev.mtest.bridge.host',harmony:'dev.vela.demo'}[platform];
const token='pull_'+randomUUID().replaceAll('-',''),fixture=(platform==='ios'?'Library/Caches/':'cache/')+'vela-pull-'+randomUUID().replaceAll('-',''),exec=promisify(execFile),quote=v=>"'"+v.replaceAll("'","'\\''")+"'",digest=b=>createHash('sha256').update(b).digest('hex'),identity=s=>s.uid+':'+s.dev+':'+s.ino;
const report={scope:'Private native complete pull inside real SDK-owned simulator Demo leases. Bounded streaming receiver is an acceptance harness, not a public SDK/CLI/MCP/HTTP/UI transfer API or durable production transfer journal. No Bilibili business acceptance.',platform,deviceId,appId,assets,source:base,nativeTransferTimeoutMs:60000,hostTransferTimeoutMs:65000,passed:false,closed:false,fixtureRepetitions:repetitions,phases:[],cleanupErrors:[],transfers:[]};
let daemon,client,session,prepared,record,root,transport,fixtureIdentity,fixturePresent=false,actions=0;
const processOwner=new AppFileProcessOwner(),lock=new DeviceLock(),fixtureFiles=new Map(),children=new Set();
const phase=name=>{report.phases.push(name);console.log(JSON.stringify({phase:name}));};
async function appShell(args){const command=args.map(quote).join(' '),argv=platform==='android'?['-s',deviceId,'shell',['run-as',appId,'--user',record.user,'sh','-c',command].map(quote).join(' ')]:['-t',deviceId,'shell','-b',appId,command];return(await exec(transport,argv,{timeout:15000,maxBuffer:16384})).stdout.trim();}
const relative=name=>(platform==='harmony'?'data/storage/el2/base/':'')+name;
async function stat(name){if(platform==='ios'){const s=await lstat(path.join(root,name),{bigint:true});assert.equal(s.isSymbolicLink(),false);return identity(s);}const value=await appShell(['stat','-c','%u:%d:%i',relative(name)]);assert.match(value,/^\d+:\d+:\d+$/);return value;}
function invocation(args){
 if(platform==='ios')return{file:path.join(assets,'app-files/darwin-arm64/vela-app-files'),args};
 const directory=platform==='android'?prepared.temporaryDirectory:'/data/local/tmp/'+prepared.temporaryDirectory;
 const command='cd '+quote(directory)+' && [ "$(stat -c %u:%d:%i vela-app-files)" = '+quote(record.helperIdentity)+' ] && exec '+['./vela-app-files',...args].map(quote).join(' ');
 return{file:transport,args:platform==='android'?['-s',deviceId,'exec-out',['run-as',appId,'--user',record.user,'sh','-c',command].map(quote).join(' ')]:['-t',deviceId,'shell','-b',appId,['sh','-c',command].map(quote).join(' ')]};
}
function requestArgs(request){const args=['--root',root,'--owner',token,'--request-b64',Buffer.from(JSON.stringify({...request,timeoutMs:request.operation==='pull'?60000:10000})).toString('base64'),'--root-id',prepared?.containerIdentity??report.rootIdentity];if(platform!=='ios')args.push('--gate','gate','--gate-id',record.gateIdentity,'--gate-token',record.gateToken);return args;}
const uid=()=>platform==='ios'?process.getuid():platform==='android'?record.uid:record.toolUid;
async function drain(){if(platform==='ios')return;const call=invocation(['--drain-gate','gate','--gate-id',record.gateIdentity,'--gate-token',record.gateToken,'--owner',token]);const captured=await processOwner.capture(call.file,call.args,12000,4096);parseAppFileGateFrames(captured.raw,token,uid(),record.gateIdentity,record.gateToken,'drained');assert.equal(captured.signal,null);}
function kill(child){if(child.pid)try{process.kill(-child.pid,'SIGKILL');}catch(error){if(error.code!=='ESRCH')throw error;}}
function alive(child){if(!child.pid)return false;try{process.kill(-child.pid,0);return true;}catch(error){if(error.code==='ESRCH')return false;throw error;}}
async function hashFile(file){const sum=createHash('sha256');let bytes=0n;for await(const chunk of createReadStream(file,{highWaterMark:65536})){sum.update(chunk);bytes+=BigInt(chunk.length);}return{bytes:bytes.toString(),sha256:sum.digest('hex')};}
function keys(frame,expected){assert.deepEqual(Object.keys(frame).sort(),expected.split(',').sort());}
async function pull(name,{cancel=false}={}){
 const started=performance.now(),progress=[];
 const call=invocation(requestArgs({operation:'pull',path:name})),local=path.join(output,'download-'+randomUUID()),part=local+'.part',handle=await open(part,'wx',0o600),partIdentity=identity(await handle.stat({bigint:true}));
 await writeFile(local+'.intent.json',JSON.stringify({path:name,containerIdentity:prepared?.containerIdentity??report.rootIdentity,part,partIdentity,cancel})+'\n',{flag:'wx',mode:0o600});
 const child=spawn(call.file,call.args,{detached:true,stdio:['ignore','pipe','pipe']});children.add(child);let spawnError;child.once('error',error=>{spawnError=error;});child.stderr.on('data',()=>{});
 const done=new Promise(resolve=>child.once('close',(code,signal)=>resolve({code,signal}))),timer=setTimeout(()=>kill(child),65000);
 let pending=Buffer.alloc(0),ownerSeen=false,begin,end,total=0n,chunks=0,maxPending=0,cancelled=false,sum=createHash('sha256'),failure;
 try{
  for await(const chunk of child.stdout){
   assert.ok(pending.length+chunk.length<=160000,'bounded receiver accumulation exceeded');pending=Buffer.concat([pending,chunk]);maxPending=Math.max(maxPending,pending.length);
   let index;while((index=pending.indexOf(10))!==-1){
    assert.ok(index<90000,'native frame exceeds fixed memory bound');const bytes=pending.subarray(0,index);pending=pending.subarray(index+1);const frame=JSON.parse(new TextDecoder('utf-8',{fatal:true}).decode(bytes));
    if(!ownerSeen){keys(frame,'owner,pid,protocol,uid');assert.equal(frame.owner,token);assert.equal(frame.uid,uid());assert.equal(frame.protocol,1);assert.ok(Number.isSafeInteger(frame.pid)&&frame.pid>0);ownerSeen=true;continue;}
    assert.equal(frame.protocol,1);assert.equal(frame.operation,'pull');
    if(frame.phase==='begin'){keys(frame,'protocol,operation,path,phase,fileIdentity,observedSize,chunkBytes,atomic');assert.ok(!begin&&!end);assert.equal(frame.path,name);assert.equal(frame.atomic,false);assert.equal(frame.chunkBytes,65536);assert.match(frame.fileIdentity,/^\d+:\d+:\d+$/);assert.match(frame.observedSize,/^(0|[1-9]\d*)$/);assert.equal(frame.fileIdentity,fixtureFiles.get(name));begin=frame;}
    else if(frame.phase==='chunk'){keys(frame,'protocol,operation,phase,offset,data');assert.ok(begin&&!end);assert.equal(frame.offset,total.toString());const data=Buffer.from(frame.data,'base64');assert.equal(data.toString('base64'),frame.data);assert.ok(data.length>0&&data.length<=65536);await handle.writeFile(data);sum.update(data);total+=BigInt(data.length);chunks++;if(chunks===1||chunks%16===0)progress.push({bytes:total.toString(),elapsedMs:performance.now()-started});if(cancel){cancelled=true;kill(child);break;}}
    else if(frame.phase==='end'){keys(frame,'protocol,operation,path,phase,fileIdentity,bytes,sha256,observedSize,changedDuringRead,atomic,completed,truncated');assert.ok(begin&&!end);assert.equal(frame.path,name);assert.equal(frame.fileIdentity,begin.fileIdentity);assert.equal(frame.observedSize,begin.observedSize);assert.equal(frame.bytes,total.toString());assert.equal(frame.sha256,sum.digest('hex'));assert.equal(frame.changedDuringRead,false);assert.equal(frame.atomic,false);assert.equal(frame.completed,true);assert.equal(frame.truncated,false);end=frame;}
    else throw Error('Unexpected native transfer frame');
   }
   if(cancelled)break;
  }
  const exit=await done;if(spawnError)throw spawnError;
  if(cancel){assert.equal(cancelled,true);assert.equal(end,undefined);}
  else{assert.equal(exit.signal,null);assert.equal(exit.code,0);assert.equal(pending.length,0);assert.ok(end);assert.equal(total.toString(),begin.observedSize);await handle.sync();}
 }catch(error){failure=error;kill(child);await done;}
 finally{clearTimeout(timer);await handle.close();if(alive(child))throw Error('Host native transport process group remains alive');children.delete(child);await drain();}
 assert.equal(identity(await lstat(part,{bigint:true})),partIdentity);
 if(cancel||failure){await unlink(part);await assert.rejects(lstat(local+'.bin'),{code:'ENOENT'});report.transfers.push({path:name,cancelled,completed:false,bytes:total.toString(),chunks,maxPending,partRemoved:true,elapsedMs:performance.now()-started,progress,error:failure?String(failure):undefined});if(failure)throw failure;return;}
 await rename(part,local+'.bin');assert.equal(identity(await lstat(local+'.bin',{bigint:true})),partIdentity);assert.deepEqual(await hashFile(local+'.bin'),{bytes:end.bytes,sha256:end.sha256});report.transfers.push({path:name,completed:true,bytes:end.bytes,sha256:end.sha256,chunks,maxPending,fileIdentity:begin.fileIdentity,download:local+'.bin',elapsedMs:performance.now()-started,progress});return end;
}
async function removeFixture(){if(!fixturePresent)return;assert.ok(fixtureIdentity,'unresolved owned fixture identity; preserve');assert.equal(await stat(fixture),fixtureIdentity);for(const [name,id] of fixtureFiles)assert.equal(await stat(name),id);const call=invocation(requestArgs({operation:'remove',path:fixture,recursive:true})),captured=await processOwner.capture(call.file,call.args,15000,4096),frames=captured.raw.toString('utf8').trim().split('\n').map(JSON.parse);assert.equal(frames.length,3);assert.equal(frames[0].owner,token);assert.equal(frames[1].dispatched,true);assert.equal(frames[2].completed,true);assert.equal(frames[2].path,fixture);await drain();fixturePresent=false;report.fixtureRemoved=true;}
try{
 const manifest=JSON.parse(await readFile(path.join(assets,'app-files/manifest.json'),'utf8'));assert.equal(manifest.transferProtocol,1);report.manifest=manifest;
 daemon=await startDeviceDaemon(home,{nativeTimeoutMs:120000,makeDriver:device=>{assert.equal(device.id,deviceId);assert.equal(device.kind,'simulator');const driver=driverFor(device),act=driver.act.bind(driver);driver.act=(...args)=>{actions++;return act(...args);};return driver;}});client=new DeviceClient(home);
 const opened=await client.call('open',{deviceId,appId,owner:'Private native full-pull acceptance',launch:'reuse',startupTimeoutMs:60000},150000);session=new DeviceSessionClient(client,opened);
 if(platform==='ios'){root=(await exec('xcrun',['simctl','get_app_container',deviceId,appId,'data'],{timeout:5000})).stdout.trim();assert.ok(root.includes('/Devices/'+deviceId+'/data/Containers/Data/Application/'));const s=await lstat(root,{bigint:true});assert.ok(s.isDirectory()&&!s.isSymbolicLink());report.rootIdentity=identity(s);}
 else{prepared=(await session.prepareFiles()).value;const records=path.join(process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),platform+'-files',digest(Buffer.from(deviceId)));record=JSON.parse(await readFile(path.join(records,prepared.preparationId+'.json'),'utf8'));assert.equal(record.pid,process.pid);assert.equal(record.state,'ready');assert.equal(record.rootIdentity,prepared.containerIdentity);root=platform==='android'?'/data/user/'+record.user+'/'+appId:record.debugCwd+'/data/storage/el2/base';transport=platform==='android'?await adbPath():await hdcPath();}
 phase('real shared simulator Demo lease and admitted native helper/container');
 await writeFile(path.join(output,'fixture-intent.json'),JSON.stringify({path:fixture,containerIdentity:prepared?.containerIdentity??report.rootIdentity})+'\n',{flag:'wx',mode:0o600});fixturePresent=true;
 const large=fixture+'/二进制 ; $(literal).bin',empty=fixture+'/empty';
 const key=platform==='ios'?'darwin-arm64':'linux-arm64',asset=manifest.targets[key],helperBytes=await readFile(path.join(assets,'app-files',asset.file));assert.equal(digest(helperBytes),asset.sha256);const expected=createHash('sha256');for(let n=0;n<repetitions;n++)expected.update(helperBytes);const expectedHash=expected.digest('hex'),expectedBytes=String(helperBytes.length*repetitions);
 if(platform==='ios'){await mkdir(path.join(root,fixture),{mode:0o700});fixtureIdentity=await stat(fixture);const f=await open(path.join(root,large),'wx',0o600);try{for(let n=0;n<repetitions;n++)for(let at=0;at<helperBytes.length;at+=65536)await f.writeFile(helperBytes.subarray(at,at+65536));await f.sync();}finally{await f.close();}await writeFile(path.join(root,empty),Buffer.alloc(0),{flag:'wx',mode:0o600});}
 else{assert.match(await appShell(['sh','-c','umask 077 && mkdir '+quote(relative(fixture))+' && stat -c %u:%d:%i '+quote(relative(fixture))]),/^\d+:\d+:\d+$/);fixtureIdentity=await stat(fixture);const helper=platform==='android'?prepared.temporaryDirectory+'/vela-app-files':'/data/local/tmp/'+prepared.temporaryDirectory+'/vela-app-files';assert.equal(await appShell(['sh','-c','umask 077 && cat '+Array(repetitions).fill(quote(helper)).join(' ')+' > '+quote(relative(large))+' && : > '+quote(relative(empty))+' && printf created']),'created');}
 for(const name of [large,empty])fixtureFiles.set(name,await stat(name));report.fixture={path:fixture,identity:fixtureIdentity,files:[...fixtureFiles].map(([path,identity])=>({path,identity}))};await writeFile(path.join(output,'fixture-owned.json'),JSON.stringify(report.fixture)+'\n',{mode:0o600,flag:'wx'});phase('owned literal-path binary fixture exceeds preview bound; identities persisted');
 const completed=await pull(large);assert.equal(completed.bytes,expectedBytes);assert.equal(completed.sha256,expectedHash);assert.ok(BigInt(completed.bytes)>1048576n);phase('complete multi-megabyte stream downloaded without whole-file buffering or truncation; disk bytes/hash match');
 const zero=await pull(empty);assert.equal(zero.bytes,'0');assert.equal(zero.sha256,digest(Buffer.alloc(0)));phase('empty full file yields explicit complete zero-byte receipt');
 await pull(large,{cancel:true});phase('actual stream interruption has no completion or published partial file; gate drain confirms native exit');
 await removeFixture();await session.close();session=undefined;assert.equal(actions,0);processOwner.assertClosed();await lock.acquire({file:(...parts)=>path.join(output,'successor',...parts)},deviceId);await lock.release();report.successorAdmitted=true;report.deviceUiActions=actions;
 if(platform!=='ios'){const records=path.join(process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),platform+'-files',digest(Buffer.from(deviceId)));assert.deepEqual((await readdir(records)).filter(n=>n.endsWith('.json')),[]);report.toolJournalRemoved=true;}
 phase('owned remote fixture/tool/process cleanup and successor device lease confirmed');report.passed=true;
}catch(error){report.error=String(error.stack??error);}
finally{
 for(const child of children)try{kill(child);}catch(error){report.cleanupErrors.push(String(error));}
 if(session&&fixturePresent)try{await removeFixture();}catch(error){report.cleanupErrors.push(String(error));}
 for(const cleanup of [()=>session?.close(),()=>{client?.close();},()=>daemon?.close(),()=>lock.release()])try{await cleanup();}catch(error){report.cleanupErrors.push(String(error));}
 try{processOwner.assertClosed();}catch(error){report.cleanupErrors.push(String(error));}
 for(const child of children)if(alive(child))report.cleanupErrors.push('Host process group remains alive');
 if(fixturePresent)report.cleanupErrors.push('Owned fixture cleanup unconfirmed; inspect saved intent and identities');report.closed=report.cleanupErrors.length===0;if(!report.closed)report.passed=false;
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,closed:report.closed,phases:report.phases.length,error:report.error,cleanupErrors:report.cleanupErrors}));if(!report.passed)process.exitCode=1;
}
