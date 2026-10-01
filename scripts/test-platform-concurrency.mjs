import assert from 'node:assert/strict';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
const exec=promisify(execFile),root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const [android,ios,harmony]=process.argv.slice(2);
if(!android||!ios||!harmony)throw Error('Usage: node scripts/test-platform-concurrency.mjs ANDROID_SIM IOS_SIM HARMONY_SIM');
const output=path.resolve(root,'../work/vela-enterprise-goal/platform-concurrency',`run-${Date.now()}`),home=path.join(output,'home');
await mkdir(output,{recursive:true});
const report={passed:false,lanes:[],cleanupErrors:[]};
const contenderHome=path.join(output,'contender-home');
async function cli(name,args,commandHome=home){
 const start=performance.now();
 const {stdout}=await exec(process.execPath,[path.join(root,'dist/cli.js'),'device',...args,'--home',commandHome],{cwd:root,timeout:60000,maxBuffer:8*1024*1024});
 const value=JSON.parse(stdout);await writeFile(path.join(output,name+'.json'),stdout);assert.equal(value.status,'completed',name);
 return{value,start,end:performance.now()};
}
const lanes=[{id:android,platform:'android',app:'dev.vela.demo'},{id:ios,platform:'ios',app:'dev.mtest.bridge.host'},{id:harmony,platform:'harmony',app:'dev.vela.demo'}];
let failure;const released=new Set();
try{
 const {value}=await cli('devices',['list']);
 for(const lane of lanes){const found=value.result.find(d=>d.id===lane.id);assert.equal(found?.platform,lane.platform);assert.equal(found?.kind,'simulator');assert.equal(found?.status,'device');}
 await cli('android-open',['open',lanes[0].app,'--device',android,'--session','concurrent-android','--launch','restart']);
 await cli('android-input-panel',['click','--session','concurrent-android','--text','设备诊断面板']);
 const opened=await Promise.allSettled(lanes.slice(1).map(lane=>cli(lane.platform+'-open',['open',lane.app,'--device',lane.id,'--session','concurrent-'+lane.platform])));
 if(opened.some(r=>r.status==='rejected'))throw new AggregateError(opened.filter(r=>r.status==='rejected').map(r=>r.reason),'Platform setup failed');
 report.contention=[];
 for(const lane of lanes){
  let rejected;
  try{
   await exec(process.execPath,[path.join(root,'dist/cli.js'),'device','open',lane.app,'--device',lane.id,'--session','contender-'+lane.platform,'--home',contenderHome],{cwd:root,timeout:15000,maxBuffer:1024*1024});
  }catch(error){
   rejected=JSON.parse(error.stdout);assert.match(JSON.stringify(rejected),/owned|占用|busy/i);
   await writeFile(path.join(output,lane.platform+'-contention.json'),JSON.stringify(rejected,null,2));
  }
  assert.ok(rejected,'Second client must not acquire an occupied device');
  report.contention.push({platform:lane.platform,rejected:true});
 }
 const outcomes=await Promise.allSettled(lanes.map(async lane=>{
  const session='concurrent-'+lane.platform,record={...lane,session,snapshots:[],started:performance.now()};report.lanes.push(record);
  for(let i=0;i<5;i++){
   const sample=await cli(lane.platform+'-snapshot-'+i,['snapshot','--session',session]);
   const snapshot=sample.value.result.result;
   assert.equal(snapshot.deviceId,lane.id);assert.equal(snapshot.appId,lane.app);assert.ok(snapshot.elements.length>0);
   record.snapshots.push({id:snapshot.id,sessionId:snapshot.sessionId,start:sample.start,end:sample.end,wallMs:sample.end-sample.start});
  }
  record.ended=performance.now();
 }));
 const rejected=outcomes.filter(r=>r.status==='rejected');if(rejected.length)throw new AggregateError(rejected.map(r=>r.reason),'Concurrent platform lane failed');
 assert.equal(new Set(report.lanes.flatMap(l=>l.snapshots.map(s=>s.sessionId))).size,3);
 assert.ok(Math.max(...report.lanes.map(l=>l.snapshots[0].start))<Math.min(...report.lanes.map(l=>l.snapshots[0].end)),'First snapshot requests must overlap across all three platforms');
 report.inputRounds=[];
 for(const clear of [false,true]){
  const inputs=await Promise.allSettled(lanes.map(async lane=>{
   const session='concurrent-'+lane.platform,field=lane.platform==='harmony'?'vela-input':'mtest-input',value=clear?'':lane.platform+' 中文 42';
   const fill=await cli(lane.platform+'-'+(clear?'clear':'fill'),['fill','--session',session,lane.platform==='android'?'--description':'--id',field,'--value',value]);
   const read=await cli(lane.platform+'-'+(clear?'cleared':'filled'),['snapshot','--session',session]);
   const snapshot=read.value.result.result;assert.equal(snapshot.deviceId,lane.id);assert.equal(snapshot.appId,lane.app);
   const matches=snapshot.elements.filter(e=>lane.platform==='android'?e.description===field:e.resourceId===field);assert.equal(matches.length,1);assert.equal(matches[0].text,value);
   if(lane.platform==='harmony')assert.equal(snapshot.elements.find(e=>e.resourceId==='vela-echo')?.text,'Value: '+value);
   return{platform:lane.platform,value,start:fill.start,end:fill.end,readback:true};
  }));
  report.inputRounds.push(inputs.map(r=>r.status==='fulfilled'?r.value:{error:String(r.reason)}));
  const failed=inputs.filter(r=>r.status==='rejected');if(failed.length)throw new AggregateError(failed.map(r=>r.reason),'Concurrent input failed');
  const samples=inputs.map(r=>r.value);assert.ok(Math.max(...samples.map(s=>s.start))<Math.min(...samples.map(s=>s.end)),'Input requests must overlap');
 }
 report.handoffs=[];
 for(const lane of lanes){
  await cli(lane.platform+'-release',['close','--session','concurrent-'+lane.platform]);released.add(lane.platform);
  await cli(lane.platform+'-takeover',['open',lane.app,'--device',lane.id,'--session','contender-'+lane.platform],contenderHome);
  const sample=await cli(lane.platform+'-takeover-snapshot',['snapshot','--session','contender-'+lane.platform],contenderHome);
  assert.equal(sample.value.result.result.deviceId,lane.id);assert.equal(sample.value.result.result.appId,lane.app);
  await cli(lane.platform+'-takeover-close',['close','--session','contender-'+lane.platform],contenderHome);
  report.handoffs.push({platform:lane.platform,passed:true});
 }
 report.passed=true;
}catch(error){failure=error;report.error=String(error.stack??error);}
finally{
 for(const lane of lanes)if(!released.has(lane.platform))try{await cli(lane.platform+'-close',['close','--session','concurrent-'+lane.platform]);}catch(error){report.cleanupErrors.push(String(error));}
 try{const {stdout}=await exec(process.execPath,[path.join(root,'dist/cli.js'),'device','daemon','stop','--home',contenderHome],{cwd:root,timeout:15000});const result=JSON.parse(stdout);assert.equal(result.status,'completed');report.contenderStopped=true;}catch(error){report.cleanupErrors.push(String(error));}
 try{await cli('daemon-stop',['daemon','stop']);report.daemonStopped=true;}catch(error){report.cleanupErrors.push(String(error));}
 if(report.cleanupErrors.length)report.passed=false;
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n');
}
console.log(JSON.stringify({output,passed:report.passed,error:report.error,cleanupErrors:report.cleanupErrors}));
if(failure||!report.passed)process.exitCode=1;
