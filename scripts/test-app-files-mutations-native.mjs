import assert from 'node:assert/strict';import {execFile} from 'node:child_process';import {promisify} from 'node:util';
import {mkdir,readFile,writeFile,lstat,readdir} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';import {randomUUID,createHash} from 'node:crypto';import {pathToFileURL} from 'node:url';
const repo=path.resolve(import.meta.dirname,'..'),[platform,outputArg,...extra]=process.argv.slice(2);assert.ok(['android','ios','harmony'].includes(platform));assert.ok(outputArg&&!extra.length);assert.ok(process.env.VELA_FILES_VALIDATION&&process.env.VELA_DEVICE_ASSETS);
const base=path.resolve(process.env.VELA_FILES_VALIDATION),assets=path.resolve(process.env.VELA_DEVICE_ASSETS),output=path.resolve(outputArg),home=path.join(output,'home');await mkdir(output,{mode:0o700});
const load=name=>import(pathToFileURL(path.join(base,name+'.js')).href),{DeviceClient}=await load('client'),{DeviceSessionClient}=await load('sdk'),{startDeviceDaemon}=await load('daemon'),{driverFor,adbPath}=await load('index'),{hdcPath}=await load('harmony-transport'),{DeviceLock}=await load('lease'),{AppFileProcessOwner}=await load('app-files');
const deviceId={android:'emulator-5560',ios:'C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4',harmony:'127.0.0.1:5555'}[platform],appId={android:'dev.vela.demo.compose',ios:'dev.mtest.bridge.host',harmony:'dev.vela.demo'}[platform],owner='mutation_'+randomUUID().replaceAll('-',''),fixture=(platform==='ios'?'Library/Caches/':'cache/')+'vela-mutation-'+randomUUID().replaceAll('-',''),exec=promisify(execFile),quote=v=>"'"+v.replaceAll("'","'\\''")+"'",digest=b=>createHash('sha256').update(b).digest('hex');
const report={scope:'Direct private native mkdir/remove probe inside a real shared-lease selected simulator Demo session. Uses explicit prepared tool only on Android/Harmony. Not SDK/CLI/MCP/HTTP mutation, package/UI mutation, durable mutation journal or Bilibili business acceptance. Only owned random temporary directories; no real user file, physical target, trust/privilege or production mutation.',platform,deviceId,appId,source:base,assets,passed:false,closed:false,phases:[],cleanupErrors:[],native:[]};
let daemon,client,session,prepared,record,root,tool,fixtureIdentity,fixturePresent=false,actions=0;const processOwner=new AppFileProcessOwner(),lock=new DeviceLock();
const phase=name=>{report.phases.push(name);console.log(JSON.stringify({phase:name}));};
async function appShell(args){const command=args.map(quote).join(' '),argv=platform==='android'?['-s',deviceId,'shell',['run-as',appId,'--user',record.user,'sh','-c',command].map(quote).join(' ')]:['-t',deviceId,'shell','-b',appId,command];return(await exec(tool,argv,{timeout:15000,maxBuffer:1024*1024})).stdout.trim();}
async function stat(relative){if(platform==='ios'){const s=await lstat(path.join(root,relative),{bigint:true});assert.equal(s.isSymbolicLink(),false);return s.uid+':'+s.dev+':'+s.ino;}const observed=await appShell(['stat','-c','%u:%d:%i',(platform==='harmony'?'data/storage/el2/base/':'')+relative]);assert.match(observed,/^\d+:\d+:\d+$/);return observed;}
async function native(request){
 const args=['--root',root,'--owner',owner,'--request-b64',Buffer.from(JSON.stringify(request)).toString('base64'),'--root-id',prepared?.containerIdentity??report.rootIdentity];let file,argv;
 if(platform==='ios'){file=path.join(assets,'app-files/darwin-arm64/vela-app-files');argv=args;}
 else{args.push('--gate','gate','--gate-id',record.gateIdentity,'--gate-token',record.gateToken);if(platform==='android'&&['mkdir','remove'].includes(request.operation))args.push('--protected-path',prepared.temporaryDirectory,'--protected-id',record.toolDirectoryIdentity);file=tool;const directory=platform==='android'?prepared.temporaryDirectory:'/data/local/tmp/'+prepared.temporaryDirectory;
  const command='cd '+quote(directory)+' && [ "$(stat -c %u:%d:%i vela-app-files)" = '+quote(record.helperIdentity)+' ] && exec '+['./vela-app-files',...args].map(quote).join(' ');
  argv=platform==='android'?['-s',deviceId,'exec-out',['run-as',appId,'--user',record.user,'sh','-c',command].map(quote).join(' ')]:['-t',deviceId,'shell','-b',appId,['sh','-c',command].map(quote).join(' ')];
 }
 const captured=await processOwner.capture(file,argv,15000,16384),lines=captured.raw.toString('utf8').trim().split('\n').map(JSON.parse),expectedUid=platform==='ios'?process.getuid():platform==='android'?record.uid:record.toolUid;
 assert.equal(lines[0].owner,owner);assert.equal(lines[0].uid,expectedUid);assert.equal(lines[0].protocol,1);assert.ok(Number.isSafeInteger(lines[0].pid)&&lines[0].pid>0);assert.equal(captured.signal,null);report.native.push({request,frames:lines,code:captured.code});return{captured,lines};
}
async function mutate(request,expected='completed'){
 const {captured,lines}=await native({...request,timeoutMs:5000});
 if(expected.startsWith('PROTECT')){assert.equal(lines.length,2);assert.equal(lines[1].error,expected);assert.equal(lines.some(line=>line.dispatched===true),false);return;}
 if(expected==='rejected'){assert.equal(lines.length,2);assert.equal(lines[1].error,'INVALID_REQUEST');if(platform==='ios')assert.notEqual(captured.code,0);return;}
 assert.equal(lines.length,3);assert.deepEqual(lines[1],{dispatched:true,operation:request.operation,path:request.path,protocol:1});
 if(expected==='unknown'){assert.equal(lines[2].error,'MUTATION_OUTCOME_UNKNOWN');if(platform==='ios')assert.notEqual(captured.code,0);return;}
 assert.equal(captured.code,0);assert.equal(lines[2].completed,true);assert.equal(lines[2].atomic,false);assert.equal(lines[2].path,request.path);assert.equal(lines[2].operation,request.operation);
}
async function removeOwned(){if(!fixturePresent)return;assert.ok(fixtureIdentity,'fixture identity unresolved; preserve for inspection');assert.equal(await stat(fixture),fixtureIdentity);await mutate({operation:'remove',path:fixture,recursive:true});fixturePresent=false;report.fixtureRemoved=true;}
try{
 const manifest=JSON.parse(await readFile(path.join(assets,'app-files/manifest.json'),'utf8'));assert.equal(manifest.mutationProtocol,1);assert.equal(manifest.protectionProtocol,1);report.manifest=manifest;
 daemon=await startDeviceDaemon(home,{nativeTimeoutMs:120000,makeDriver:device=>{assert.equal(device.id,deviceId);assert.equal(device.kind,'simulator');const driver=driverFor(device),act=driver.act.bind(driver);driver.act=(...args)=>{actions++;return act(...args);};return driver;}});client=new DeviceClient(home);const opened=await client.call('open',{deviceId,appId,owner:'Direct native mutation fixture',launch:'reuse',startupTimeoutMs:60000},150000);session=new DeviceSessionClient(client,opened);
 if(platform==='ios'){root=(await exec('xcrun',['simctl','get_app_container',deviceId,appId,'data'],{timeout:5000})).stdout.trim();assert.ok(root.includes('/Devices/'+deviceId+'/data/Containers/Data/Application/'));const s=await lstat(root,{bigint:true});assert.ok(s.isDirectory()&&!s.isSymbolicLink());report.rootIdentity=s.uid+':'+s.dev+':'+s.ino;}
 else{prepared=(await session.prepareFiles()).value;const records=path.join(process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),platform+'-files',digest(Buffer.from(deviceId)));record=JSON.parse(await readFile(path.join(records,prepared.preparationId+'.json'),'utf8'));assert.equal(record.pid,process.pid);assert.equal(record.state,'ready');assert.equal(record.rootIdentity,prepared.containerIdentity);root=platform==='android'?'/data/user/'+record.user+'/'+appId:record.debugCwd+'/data/storage/el2/base';tool=platform==='android'?await adbPath():await hdcPath();}
 phase('real selected simulator Demo session owns its shared machine lease and verified native tool');
 await mutate({operation:'remove',path:'.',recursive:true},'rejected');phase('selected App root deletion refuses before mutation dispatch');
 report.fixtureIntent={path:fixture,rootIdentity:prepared?.containerIdentity??report.rootIdentity};await writeFile(path.join(output,'fixture-intent.json'),JSON.stringify(report.fixtureIntent)+'\n',{mode:0o600,flag:'wx'});fixturePresent=true;
 await mutate({operation:'mkdir',path:fixture,parents:false});fixtureIdentity=await stat(fixture);report.fixture={path:fixture,identity:fixtureIdentity};
 if(platform==='android'){
  for(const request of [{operation:'remove',path:'code_cache',recursive:true},{operation:'remove',path:prepared.temporaryDirectory,recursive:true},{operation:'mkdir',path:prepared.temporaryDirectory+'/child',parents:true}])await mutate(request,'PROTECTED_TOOL_PATH');
  report.phases.push('actual Android prepared tool, ancestor and descendant refuse before dispatch');
  const alias=fixture+'/tool-alias';await appShell(['ln','-s',path.posix.relative(fixture,prepared.temporaryDirectory),alias]);
  try{await mutate({operation:'remove',path:alias,recursive:true},'PROTECTED_TOOL_PATH');await mutate({operation:'remove',path:fixture,recursive:true},'PROTECTED_TOOL_PATH');}
  finally{assert.equal(await stat(fixture),fixtureIdentity);assert.equal(await appShell(['readlink',alias]),path.posix.relative(fixture,prepared.temporaryDirectory));await appShell(['rm',alias]);}
  const listed=(await session.files({operation:'list',path:prepared.temporaryDirectory})).value;assert.ok(listed.entries.some(entry=>entry.name==='vela-app-files'));assert.ok(listed.entries.some(entry=>entry.name==='gate'));
  report.phases.push('actual cross-subtree tool symlink refuses direct and recursive removal; SDK readonly tool inspection still works');
 }

 const child=fixture+'/目录 ; $(literal)/child';await mutate({operation:'mkdir',path:child,parents:true});const childIdentity=await stat(child);assert.match(childIdentity,/^\d+:\d+:\d+$/);phase('actual nested directory creation preserves literal Unicode/metacharacter names');
 await mutate({operation:'remove',path:fixture,recursive:false},'unknown');assert.equal(await stat(fixture),fixtureIdentity);assert.equal(await stat(child),childIdentity);phase('nonrecursive populated-directory failure records unknown dispatch outcome; inspected fixture remains intact');
 await mutate({operation:'remove',path:child,recursive:false});await mutate({operation:'remove',path:fixture+'/目录 ; $(literal)',recursive:false});await removeOwned();phase('explicit nonrecursive and recursive removals complete only inside the owned fixture');
 await session.close();session=undefined;processOwner.assertClosed();assert.equal(actions,0);report.deviceUiActions=actions;await lock.acquire({file:(...parts)=>path.join(output,'successor',...parts)},deviceId);await lock.release();report.successorAdmitted=true;
 if(platform!=='ios'){const records=path.join(process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),platform+'-files',digest(Buffer.from(deviceId)));assert.deepEqual((await readdir(records)).filter(n=>n.endsWith('.json')),[]);report.toolJournalRemoved=true;}
 phase('native host processes ended, explicit tool cleanup confirmed and shared successor lease admitted');report.passed=true;
}catch(error){report.error=String(error.stack??error);}
finally{
 if(session&&fixturePresent)try{await removeOwned();}catch(error){report.cleanupErrors.push(String(error));}
 for(const cleanup of [()=>session?.close(),()=>{client?.close();},()=>daemon?.close(),()=>lock.release()])try{await cleanup();}catch(error){report.cleanupErrors.push(String(error));}
 try{processOwner.assertClosed();}catch(error){report.cleanupErrors.push(String(error));}
 if(fixturePresent)report.cleanupErrors.push('Owned fixture removal unconfirmed; inspect report.fixture before retry');report.closed=report.cleanupErrors.length===0;if(!report.closed)report.passed=false;await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,closed:report.closed,phases:report.phases.length,error:report.error,cleanupErrors:report.cleanupErrors}));if(!report.passed)process.exitCode=1;
}
