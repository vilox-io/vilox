import assert from 'node:assert/strict';
import {mkdir,readFile,writeFile} from 'node:fs/promises';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {createHash} from 'node:crypto';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {DeviceSessionClient} from '@vela/device';
import {DeviceClient} from '@vela/device/client';
import {adbPath,driverFor} from '@vela/device/integration';
import {startDeviceDaemon} from '../packages/device/dist/daemon.js';
import {targetGeometry} from '../packages/device/dist/viewport.js';
import {androidLaunchWindowState} from '../packages/device/dist/android-launch.js';

const [serial,roundsText,cacheMode='framework-events']=process.argv.slice(2),rounds=Number(roundsText);assert.match(serial??'',/^emulator-\d+$/);assert.ok(Number.isSafeInteger(rounds)&&rounds>=1&&rounds<=100);assert.ok([4,5].includes(process.argv.length));assert.ok(['framework-events','explicit-clear'].includes(cacheMode));
const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),output=path.resolve(repo,'../work/vela-enterprise-goal/native-menu',`run-${Date.now()}`),home=path.join(output,'home');await mkdir(output,{recursive:true,mode:0o700});
const exec=promisify(execFile),adb=await adbPath(),adbCall=async args=>(await exec(adb,['-s',serial,...args],{timeout:30000,maxBuffer:8*1024*1024})).stdout.trim();
assert.equal(await adbCall(['shell','getprop','ro.kernel.qemu']),'1');assert.match(await adbCall(['emu','avd','name']),/^AndroidWorldAvd/);
const originalForwards=await adbCall(['forward','--list']),originalProxy=await adbCall(['shell','settings','get','global','http_proxy']);
const installed=(await adbCall(['shell','pm','path','dev.vela.demo'])).replace(/^package:/,'');assert.match(installed,/^\/data\/app\/.+\/base\.apk$/);await adbCall(['pull',installed,path.join(output,'installed-demo.apk')]);
const sha=b=>createHash('sha256').update(b).digest('hex'),apkSha256=sha(await readFile(path.join(output,'installed-demo.apk')));assert.equal(apkSha256,sha(await readFile(path.join(repo,'bin/vela-demo.apk'))));
const helperManifest=JSON.parse(await readFile(path.join(repo,'bin/mtest-helper.json'),'utf8'));
const helperPath=(await adbCall(['shell','pm','path','dev.mtest.helper'])).replace(/^package:/,'');assert.match(helperPath,/^\/data\/app\/.+\/base\.apk$/);await adbCall(['pull',helperPath,path.join(output,'installed-helper.apk')]);
const helperSha256=sha(await readFile(path.join(output,'installed-helper.apk')));assert.equal(helperSha256,helperManifest.sha256);
for(const [file,expected] of Object.entries(helperManifest.sourceFiles))assert.equal(sha(await readFile(path.join(repo,file))),expected,file);
const report={serial,rounds,cacheMode,helperSha256,helperRevision:helperManifest.collectorRevision,apkSha256,node:process.version,scope:'Separate cold Demo menu trials with fresh public SDK sessions; actual Driver observation instrumentation only. Each mutation sent once. No business verdict, physical device, CA, recovery retry or global timeout change.',trials:[],cleanupErrors:[],passed:false};
let daemon,client,session,current;
const identity={text:'WEBVIEW 诊断面板',className:'android.widget.Button'};
try{
 daemon=await startDeviceDaemon(home,{makeDriver:device=>{
  assert.equal(device.id,serial);assert.equal(device.kind,'simulator');const driver=driverFor(device),observe=driver.observe.bind(driver),shell=driver.shell.bind(driver);
  driver.shell=async(args,timeout)=>{const startedAt=new Date().toISOString(),start=performance.now();try{const response=await shell(args,timeout);if(args.join(' ')==='dumpsys window -a')current?.windowReads.push({startedAt,endedAt:new Date().toISOString(),wallMs:performance.now()-start,state:androidLaunchWindowState(response.toString(),'dev.vela.demo')});return response;}catch(error){current?.shellFailures.push({operation:args.slice(0,3),timeoutMs:timeout??15000,startedAt,endedAt:new Date().toISOString(),wallMs:performance.now()-start,error:String(error)});throw error;}};
  const reader=driver.treeReader,exchange=reader.exchange.bind(reader),read=reader.read.bind(reader);
  if(cacheMode==='explicit-clear')reader.read=options=>read({...options,clearCache:true});
  reader.exchange=async(socket,request)=>{const input=JSON.parse(request),startedAt=new Date().toISOString(),started=performance.now(),response=await exchange(socket,request);current?.helperExchanges.push({socket,input,response,startedAt,endedAt:new Date().toISOString(),wallMs:performance.now()-started});return response;};
  driver.observe=async options=>{const packet=await observe(options);current?.observations.push({...packet,screenshot:undefined,targets:packet.elements.filter(element=>element.text===identity.text&&element.className===identity.className).map(element=>({element,geometry:targetGeometry(element,packet)}))});return packet;};return driver;
 }});client=new DeviceClient(home);
 for(let index=0;index<rounds;index++){
  current={index,observations:[],helperExchanges:[],windowReads:[],shellFailures:[],startedAt:new Date().toISOString(),passed:false};report.trials.push(current);
  try{
   const opened=await client.call('open',{deviceId:serial,appId:'dev.vela.demo',owner:'native menu diagnostics '+index,launch:'restart'});session=new DeviceSessionClient(client,opened);current.sessionId=opened.id;
   current.menu=await session.wait({selector:identity,state:'actionable',stableMs:150,timeoutMs:15000});const matches=current.menu.elements.filter(element=>element.text===identity.text&&element.className===identity.className);assert.equal(matches.length,1);current.target=matches[0];
   const start=performance.now();
   try{current.action=(await session.act(current.menu.id,{type:'tap',ref:current.target.ref})).receipt;current.actionWallMs=performance.now()-start;}
   catch(error){current.failureReceipt=error.receipt;throw error;}
   // A separate DOM inventory proves the navigation effect, not the tap receipt.
   const targets=(await session.webview({type:'list'})).value.targets;assert.equal(targets.length,1);const dom=(await session.webview({type:'inspect',targetId:targets[0].id})).value;assert.equal(dom.elements.find(element=>element.id==='result')?.text,'Vela Demo WebView');current.dom={target:targets[0],url:dom.url,result:dom.elements.find(element=>element.id==='result')};current.passed=true;
  }catch(error){
   current.error=String(error.stack??error);current.errorCode=error.code;
   // Collect evidence after rejection; never retry the failed mutation.
   if(session)try{current.afterFailure=await session.snapshot({screenshot:true,compact:false,maxElements:3000});}catch(e){current.afterFailureError=String(e);}
  }finally{
   if(session)try{await session.close();session=undefined;}catch(error){report.cleanupErrors.push(String(error));throw error;}
   current.endedAt=new Date().toISOString();await writeFile(path.join(output,`trial-${index}.json`),JSON.stringify(current,null,2)+'\n',{mode:0o600});
  }
 }
 report.passed=report.trials.every(trial=>trial.passed);
}catch(error){report.error=String(error.stack??error);}
finally{
 for(const cleanup of [()=>session?.close(),()=>{client?.close();},()=>daemon?.close()])try{await cleanup();}catch(error){report.cleanupErrors.push(String(error));}
 try{assert.equal(await adbCall(['forward','--list']),originalForwards);assert.equal(await adbCall(['shell','settings','get','global','http_proxy']),originalProxy);report.routesUnchanged=true;}catch(error){report.cleanupErrors.push(String(error));}
 report.closed=report.cleanupErrors.length===0;if(!report.closed)report.passed=false;
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,trials:report.trials.length,failures:report.trials.filter(trial=>!trial.passed).map(trial=>({index:trial.index,error:trial.error,errorCode:trial.errorCode})),closed:report.closed,cleanupErrors:report.cleanupErrors}));if(!report.passed)process.exitCode=1;
}
