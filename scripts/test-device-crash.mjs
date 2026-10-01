import assert from 'node:assert/strict';
import {fork,execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir,readFile,writeFile,readdir,unlink} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import path from 'node:path';
import os from 'node:os';
import {fileURLToPath} from 'node:url';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {DeviceSessionClient} from '@vela/device';
import {DeviceClient} from '@vela/device/client';
import {startDeviceDaemon} from '../packages/device/dist/daemon.js';
import {adbPath,driverFor} from '@vela/device/integration';
import {AndroidForwardOwner} from '../packages/device/dist/android-forwards.js';
import {targetGeometry} from '../packages/device/dist/viewport.js';

const self=fileURLToPath(import.meta.url),repo=path.resolve(path.dirname(self),'..'),exec=promisify(execFile);
const requestId='crash-fill-once';
if(process.argv[2]==='--worker'){
 const [home,serial,stage]=process.argv.slice(3);
 if(stage==='allocation'){
  const save=AndroidForwardOwner.prototype.save;
  AndroidForwardOwner.prototype.save=async function(record){
   if(record.state==='owned'){process.send({event:'gate',record});await new Promise(()=>{});}
   return save.call(this,record);
  };
 }
 const daemon=await startDeviceDaemon(home,{idleTimeoutMs:0,makeDriver:device=>{
  assert.equal(device.id,serial);assert.equal(device.kind,'simulator');assert.equal(device.platform,'android');const driver=driverFor(device),observe=driver.observe.bind(driver);
  driver.observe=async options=>{const packet=await observe(options);process.send({event:'native-observation',packet:{id:packet.id,at:packet.at,appId:packet.appId,width:packet.width,height:packet.height,treeError:packet.treeError,treeScope:packet.treeScope,elements:packet.elements,targets:packet.elements.filter(element=>element.text==='WEBVIEW 诊断面板').map(element=>({element,geometry:targetGeometry(element,packet)}))}});return packet;};return driver;
 }});
 const operation=daemon.runtime.journal.operation.bind(daemon.runtime.journal);
 daemon.runtime.journal.operation=async receipt=>{
  if(receipt.id!==requestId||stage==='normal')return operation(receipt);
  if(stage==='intent'&&receipt.status==='started'){
   await operation(receipt);process.send({event:'gate',status:receipt.status});await new Promise(()=>{});
  }else if(stage==='effect'&&receipt.status==='completed'){
   process.send({event:'gate',status:receipt.status});await new Promise(()=>{});
  }else if(stage==='receipt'&&receipt.status==='completed'){
   await operation(receipt);process.send({event:'gate',status:receipt.status});await new Promise(()=>{});
  }else await operation(receipt);
 };
 process.send({event:'ready',pid:process.pid});
 process.on('message',async message=>{if(message==='stop')try{await daemon.close();process.send({event:'stopped'});process.disconnect();}catch(error){process.send({event:'stop-error',error:String(error)});}});
}else{
 const [serial]=process.argv.slice(2);assert.match(serial??'',/^emulator-\d+$/);assert.equal(process.argv.length,3);
 const output=path.resolve(repo,'../work/vela-enterprise-goal/device-crash',`run-${Date.now()}`);await mkdir(output,{recursive:true,mode:0o700});
 const adb=await adbPath(),adbCall=async args=>(await exec(adb,['-s',serial,...args],{timeout:30000,maxBuffer:8*1024*1024})).stdout.trim();
 assert.equal(await adbCall(['shell','getprop','ro.kernel.qemu']),'1');assert.match(await adbCall(['emu','avd','name']),/^AndroidWorldAvd/);
 const initialForwards=await adbCall(['forward','--list']),initialProxy=await adbCall(['shell','settings','get','global','http_proxy']);
 const installed=(await adbCall(['shell','pm','path','dev.vela.demo'])).replace(/^package:/,'');assert.match(installed,/^\/data\/app\/.+\/base\.apk$/);
 await adbCall(['pull',installed,path.join(output,'installed-demo.apk')]);const sha=bytes=>createHash('sha256').update(bytes).digest('hex');
 const apkSha256=sha(await readFile(path.join(output,'installed-demo.apk')));assert.equal(apkSha256,sha(await readFile(path.join(repo,'bin/vela-demo.apk'))));
 const report={passed:false,serial,apkSha256,scope:'Actual simulator/Driver/daemon process crashes at controlled journal boundaries; SDK/CLI/MCP persisted consumers. No business, pending native-child crash, power-loss/fsync, other-platform or long-term reliability claim.',trials:[],cleanupErrors:[]};
 const workers=new Set(),clients=new Set(),mcps=new Set();
 function worker(home,stage){
  const child=fork(self,['--worker',home,serial,stage],{cwd:repo,env:process.env,stdio:['ignore','pipe','pipe','ipc']});workers.add(child);
  const messages=[],waiters=[];let stdout='',stderr='',exitResult;child.stdout.on('data',bytes=>stdout+=bytes);child.stderr.on('data',bytes=>stderr+=bytes);
  child.on('message',message=>{messages.push(message);for(const waiter of [...waiters])if(waiter.event===message.event){clearTimeout(waiter.timer);waiters.splice(waiters.indexOf(waiter),1);waiter.resolve(message);}});
  const exited=new Promise((resolve,reject)=>{child.once('error',reject);child.once('close',(code,signal)=>{workers.delete(child);exitResult={code,signal,stdout,stderr};for(const waiter of waiters){clearTimeout(waiter.timer);waiter.reject(Error('Worker exited before '+waiter.event+': '+stderr));}waiters.length=0;resolve(exitResult);});});
  const event=name=>messages.find(message=>message.event===name)?Promise.resolve(messages.find(message=>message.event===name)):exitResult?Promise.reject(Error('Worker already exited before '+name+': '+stderr)):new Promise((resolve,reject)=>{const waiter={event:name,resolve,reject,timer:setTimeout(()=>{waiters.splice(waiters.indexOf(waiter),1);reject(Error('Worker event timeout: '+name+' '+stderr));},30000)};waiters.push(waiter);});
  return{child,event,exited,messages};
 }
 const connect=home=>{const client=new DeviceClient(home);clients.add(client);return client;};
 const cli=async(home,args)=>{
  const result=await exec(process.execPath,[path.join(repo,'packages/cli/bin/vela.mjs'),'device',...args,'--home',home],{cwd:repo,timeout:30000,maxBuffer:8*1024*1024});return JSON.parse(result.stdout);
 };
 const currentField=packet=>{const fields=packet.elements.filter(element=>element.id==='name');assert.equal(fields.length,1);return fields[0].value;};
 try{
  for(const stage of ['intent','effect','receipt']){
   const home=path.join(output,stage,'home'),trial={stage,home,checks:[]};report.trials.push(trial);await mkdir(home,{recursive:true});
   const first=worker(home,stage);trial.nativeObservations=first.messages;await first.event('ready');const client=connect(home);assert.equal((await client.call('info')).pid,first.child.pid);
   const opened=await client.call('open',{deviceId:serial,appId:'dev.vela.demo',owner:'controlled crash acceptance',launch:'restart'});const session=new DeviceSessionClient(client,opened);
   const menu=await session.wait({selector:{text:'WEBVIEW 诊断面板',className:'android.widget.Button'},state:'actionable',stableMs:150,timeoutMs:15000});trial.menu=menu;const buttons=menu.elements.filter(element=>element.text==='WEBVIEW 诊断面板'&&element.className==='android.widget.Button');assert.equal(buttons.length,1);try{await session.act(menu.id,{type:'tap',ref:buttons[0].ref});}catch(error){trial.setupFailureReceipt=error.receipt;throw error;}
   const deadline=performance.now()+15000;let target,packet;
   do{const listed=(await session.webview({type:'list'})).value;if(listed.targets.length===1){target=listed.targets[0];packet=(await session.webview({type:'inspect',targetId:target.id})).value;if(packet.elements.some(element=>element.id==='result'&&element.text==='Vela Demo WebView'))break;}await new Promise(resolve=>setTimeout(resolve,100));}while(performance.now()<deadline);
   assert.ok(packet);assert.equal(currentField(packet),'');target.url=packet.url;
   const native=await session.snapshot(),value='crash '+stage+' 中文';
   const lost=session.webview({type:'fill',targetId:target.id,expectedUrl:target.url,selector:'#name',text:value},{requestId}).then(result=>({unexpectedResult:result}),error=>({code:error.code,error:String(error)}));
   trial.gate=await first.event('gate');trial.beforeCrash=JSON.parse(await readFile(path.join(home,'operations',opened.id,requestId+'.json'),'utf8'));
   assert.equal(trial.beforeCrash.status,stage==='receipt'?'completed':'started');
   assert.equal(first.child.kill('SIGKILL'),true);trial.crashed=await first.exited;assert.equal(trial.crashed.signal,'SIGKILL');assert.throws(()=>process.kill(first.child.pid,0),{code:'ESRCH'});
   trial.transport=await lost;assert.equal(trial.transport.code,'TRANSPORT_CLOSED');client.close();clients.delete(client);trial.checks.push('owned daemon exited and outstanding SDK request failed without replay');
   const successor=worker(home,'normal');await successor.event('ready');const fresh=connect(home);assert.equal((await fresh.call('info')).pid,successor.child.pid);
   trial.sessions=await fresh.call('sessions');const saved=trial.sessions.find(item=>item.id===opened.id);assert.equal(saved.active,false);assert.equal(saved.state,'needs_recovery');
   const history=await fresh.call('history',{sessionId:opened.id}),receipt=history.find(item=>item.id===requestId);trial.recoveredReceipt=receipt;assert.equal(history.filter(item=>item.id===requestId).length,1);assert.equal(receipt.status,stage==='receipt'?'completed':'unknown');assert.equal(receipt.requestHash,trial.beforeCrash.requestHash);
   if(stage==='receipt')assert.deepEqual(receipt,trial.beforeCrash);else assert.match(receipt.error,/没有自动重放/);
   for(const method of ['snapshot','recover'])await assert.rejects(fresh.call(method,{sessionId:opened.id,requestId:'old-'+method,input:{}}),error=>error.code==='SESSION_NOT_ACTIVE');
   await assert.rejects(fresh.call('act',{sessionId:opened.id,requestId:'old-act',input:{snapshotId:native.id,action:{type:'tap',ref:native.elements[0].ref}}}),error=>error.code==='SESSION_NOT_ACTIVE');trial.checks.push('startup preserves completed receipt or classifies pending intent unknown; old session cannot dispatch or recover refs');
   await assert.rejects(fresh.call('webview',{sessionId:opened.id,requestId,input:{action:{type:'fill',targetId:target.id,expectedUrl:target.url,selector:'#name',text:value}}}),error=>error.code==='SESSION_NOT_ACTIVE');
   const cliHistory=await cli(home,['history','--session-id',opened.id]);assert.deepEqual(cliHistory.result,history);trial.cliHistory=cliHistory;
   const mcp=new Client({name:'vela-crash-consumer',version:'1'});mcps.add(mcp);await mcp.connect(new StdioClientTransport({command:process.execPath,args:[path.join(repo,'packages/cli/bin/vela.mjs'),'device','mcp','--home',home],stderr:'pipe',env:Object.fromEntries(Object.entries(process.env).filter(entry=>entry[1]!==undefined))}));
   const mcpHistory=await mcp.callTool({name:'device_history',arguments:{sessionId:opened.id}});assert.equal(mcpHistory.isError,undefined);assert.deepEqual(JSON.parse(mcpHistory.content.find(item=>item.type==='text').text),history);trial.checks.push('SDK CLI MCP read identical durable crash history');await mcp.close();mcps.delete(mcp);
   const reused=await fresh.call('open',{deviceId:serial,appId:'dev.vela.demo',owner:'fresh crash successor',launch:'reuse'}),next=new DeviceSessionClient(fresh,reused);
   await assert.rejects(next.act(native.id,{type:'tap',ref:native.elements[0].ref}),error=>error.receipt?.status==='rejected'&&error.receipt.errorCode==='STALE_SNAPSHOT');
   const targets=(await next.webview({type:'list'})).value.targets;assert.equal(targets.length,1);assert.equal(targets[0].id,target.id);
   for(let i=0;i<3;i++){const observed=(await next.webview({type:'inspect',targetId:target.id})).value;assert.equal(currentField(observed),stage==='intent'?'':value);}
   trial.checks.push('fresh owner reuses original DOM and independently observes exactly the dispatched value without replay');
   trial.archivedLocks=[];for(const directory of [process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),path.join(home,'locks')])for(const name of await readdir(directory))if(name.includes('.abandoned-')){const owner=JSON.parse(await readFile(path.join(directory,name),'utf8'));if(owner.pid===first.child.pid)trial.archivedLocks.push({directory,name,owner});}
   assert.ok(trial.archivedLocks.some(item=>item.owner.pid===first.child.pid));
   await next.close();fresh.close();clients.delete(fresh);successor.child.send('stop');await successor.event('stopped');trial.stopped=await successor.exited;assert.equal(trial.stopped.code,0);assert.throws(()=>process.kill(successor.child.pid,0),{code:'ESRCH'});trial.checks.push('abandoned ownership evidence retained; successor closed session and daemon exited');trial.passed=true;
  }
  const home=path.join(output,'allocation','home'),trial={stage:'allocation',home,checks:[]};report.trials.push(trial);await mkdir(home,{recursive:true});
  const first=worker(home,'allocation');await first.event('ready');const client=connect(home);
  const lost=client.call('open',{deviceId:serial,appId:'dev.vela.demo',owner:'allocation gap crash acceptance',launch:'reuse'}).then(result=>({unexpectedResult:result}),error=>({code:error.code,error:String(error)}));
  trial.gate=await first.event('gate');const record=trial.gate.record;assert.equal(record.pid,first.child.pid);assert.equal(record.serial,serial);
  const directory=path.join(process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),'android-forwards',sha(Buffer.from(serial))),file=path.join(directory,record.id+'.json');
  trial.intent=JSON.parse(await readFile(file,'utf8'));assert.equal(trial.intent.state,'allocating');assert.equal(trial.intent.local,undefined);
  const tuple=[serial,record.local,record.remote].join(' '),allocated=await adbCall(['forward','--list']);assert.ok(allocated.split('\n').includes(tuple));
  first.child.kill('SIGKILL');trial.crashed=await first.exited;assert.equal(trial.crashed.signal,'SIGKILL');trial.transport=await lost;assert.equal(trial.transport.code,'TRANSPORT_CLOSED');client.close();clients.delete(client);
  const successor=worker(home,'normal');await successor.event('ready');const fresh=connect(home);
  await assert.rejects(fresh.call('open',{deviceId:serial,appId:'dev.vela.demo',owner:'unknown allocation successor',launch:'reuse'}),error=>{trial.blocked={code:error.code,error:String(error)};return error.code==='OPEN_FAILED'&&/unconfirmed allocation/.test(error.message);});
  assert.equal(await adbCall(['forward','--list']),allocated);assert.deepEqual(JSON.parse(await readFile(file,'utf8')),trial.intent);trial.checks.push('actual allocated-but-unconfirmed crash blocks a fresh open and preserves the intent and all mappings');
  // Controlled fixture recovery uses the child IPC proof of the chosen port.
  // Production has no such proof after a crash and must not infer this tuple.
  assert.throws(()=>process.kill(record.pid,0),{code:'ESRCH'});assert.ok((await adbCall(['forward','--list'])).split('\n').includes(tuple));
  await adbCall(['forward','--remove',record.local]);assert.ok(!(await adbCall(['forward','--list'])).split('\n').includes(tuple));await unlink(file);trial.fixtureRecovery={exactOwnedTuple:tuple,intentRemoved:file,automaticProductRecovery:false};
  fresh.close();clients.delete(fresh);successor.child.send('stop');await successor.event('stopped');trial.stopped=await successor.exited;assert.equal(trial.stopped.code,0);assert.throws(()=>process.kill(successor.child.pid,0),{code:'ESRCH'});trial.checks.push('only known test-owned tuple recovered explicitly; successor daemon exited');trial.passed=true;
  report.passed=true;
 }catch(error){report.error=String(error.stack??error);}
 finally{
  for(const mcp of mcps)try{await mcp.close();}catch(error){report.cleanupErrors.push(String(error));}
  for(const client of clients)client.close();
  for(const child of workers){try{child.send('stop');await new Promise((resolve,reject)=>{const timer=setTimeout(()=>reject(Error('Owned worker cleanup did not close: '+child.pid)),5000);child.once('close',()=>{clearTimeout(timer);resolve();});});}catch(error){report.cleanupErrors.push(String(error));child.kill('SIGKILL');}}
  try{assert.equal(await adbCall(['forward','--list']),initialForwards);assert.equal(await adbCall(['shell','settings','get','global','http_proxy']),initialProxy);report.routesUnchanged=true;}catch(error){report.cleanupErrors.push(String(error));}
  report.closed=workers.size===0&&report.cleanupErrors.length===0;if(!report.closed)report.passed=false;
  await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,trials:report.trials.length,closed:report.closed,error:report.error,cleanupErrors:report.cleanupErrors}));if(!report.passed)process.exitCode=1;
 }
}
