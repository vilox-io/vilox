import {createHash} from 'node:crypto';
import {mkdtemp,rm,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {performance} from 'node:perf_hooks';
import {parseArgs} from 'node:util';
import {setTimeout as pause} from 'node:timers/promises';
import {DeviceSession,LocalDeviceAllocator} from '@vela/device/integration';
import {captureTimeline} from '../packages/wright/dist/timeline.js';
import {Store} from '../dist/store.js';
import {runtimeIdentity} from '../dist/runtime-identity.js';

const {values}=parseArgs({options:{target:{type:'string',multiple:true},'app-id':{type:'string'},rounds:{type:'string'},duration:{type:'string'},interval:{type:'string'},frames:{type:'string'},output:{type:'string'},'hdc-path':{type:'string'}}});
const targets=(values.target??[]).map(value=>{const index=value.indexOf('=');if(index<1)throw new Error('--target requires PLATFORM=DEVICE_ID');const platform=value.slice(0,index);if(!['android','ios','harmony'].includes(platform))throw new Error(`Unsupported platform: ${platform}`);return{platform,deviceId:value.slice(index+1)};});
if(!targets.length||!values['app-id'])throw new Error('Usage: npm run benchmark:timeline -- --target android=DEVICE --target ios=DEVICE --target harmony=DEVICE --app-id APP_ID [--rounds 5 --duration 2500 --interval 500 --frames 6]');
const integer=(name,value,fallback,min,max)=>{const parsed=Number(value??fallback);if(!Number.isInteger(parsed)||parsed<min||parsed>max)throw new Error(`--${name} must be an integer from ${min} to ${max}`);return parsed;};
const rounds=integer('rounds',values.rounds,5,3,50),durationMs=integer('duration',values.duration,2500,500,15000),intervalMs=integer('interval',values.interval,500,50,5000),maxFrames=integer('frames',values.frames,6,2,12);if(durationMs<intervalMs)throw new Error('--duration must include at least one --interval');
if(values['hdc-path'])process.env.VELA_HDC_PATH=path.resolve(values['hdc-path']);
process.env.VELA_DEVICE_ASSETS??=path.resolve('bin');process.env.VELA_IOS_WDA_ROOT??=path.resolve('bin/ios-wda');
const percentile=(samples,p)=>{const sorted=[...samples].sort((a,b)=>a-b);return Number(sorted[Math.max(0,Math.ceil(sorted.length*p)-1)].toFixed(2));};
const summary=samples=>samples.length?{min:Number(Math.min(...samples).toFixed(2)),p50:percentile(samples,.5),p95:percentile(samples,.95),max:Number(Math.max(...samples).toFixed(2))}:null;
const root=await mkdtemp(path.join(os.tmpdir(),'vela-timeline-benchmark-')),store=new Store(root),allocator=new LocalDeviceAllocator(),results=[];await store.init();
const observeReady=async driver=>{const deadline=Date.now()+15000;for(;;)try{return await driver.observe({screenshot:false,tree:true});}catch(error){if(error?.code!=='OBSERVATION_UNAVAILABLE'||Date.now()>=deadline)throw error;await pause(100);}};
try{
 const inventory=await allocator.list();
 for(const target of targets){
  const device=inventory.find(candidate=>candidate.id===target.deviceId);if(!device)throw new Error(`Device is not discovered: ${target.deviceId}`);if(device.platform!==target.platform||device.status!=='device')throw new Error(`Device ${target.deviceId} is ${device.platform}/${device.status}, expected ready ${target.platform}`);
  const owner=await DeviceSession.acquire(allocator,store,device),driver=owner.driver;let closed=false,closeMs=0;
  try{
   await owner.run(async()=>{await driver.prepare?.();await driver.launch(values['app-id'],true);});
   const identity=driver.appIdentity?await owner.run(()=>driver.appIdentity(values['app-id'],{strong:true})):null;
   const capture=()=>owner.run(async()=>{const before=await observeReady(driver),wallStarted=performance.now(),timeline=await captureTimeline(driver,{durationMs,intervalMs,maxFrames,deadline:Date.now()+durationMs+30000},AbortSignal.timeout(durationMs+30000)),wallMs=performance.now()-wallStarted,after=await driver.observe({screenshot:false,tree:true});if(before.appId!==values['app-id']||after.appId!==before.appId)throw new Error('Foreground App changed across benchmark window');const intervals=timeline.frames.slice(1).map((frame,index)=>Date.parse(frame.receivedAt)-Date.parse(timeline.frames[index].receivedAt)),hashes=timeline.frames.map(frame=>createHash('sha256').update(frame.bytes).digest('hex'));return{wallMs:Number(wallMs.toFixed(2)),actualWindowMs:Date.parse(timeline.endedAt)-Date.parse(timeline.startedAt),source:timeline.source,mode:timeline.mode,frameCount:timeline.frames.length,uniqueFrames:new Set(hashes).size,totalBytes:timeline.frames.reduce((total,frame)=>total+frame.bytes.length,0),intervalsMs:intervals,observedFps:intervals.length?Number((intervals.length/(intervals.reduce((total,value)=>total+value,0)/1000)).toFixed(2)):null};});
   await capture();const samples=[];for(let round=0;round<rounds;round++)samples.push({round:round+1,...await capture()});
   const walls=samples.map(sample=>sample.wallMs),windows=samples.map(sample=>sample.actualWindowMs),intervals=samples.flatMap(sample=>sample.intervalsMs);results.push({platform:target.platform,device,appIdentity:identity,requested:{durationMs,intervalMs,maxFrames},source:[...new Set(samples.map(sample=>sample.source))],mode:[...new Set(samples.map(sample=>sample.mode))],wallMs:summary(walls),actualWindowMs:summary(windows),frameIntervalMs:summary(intervals),frameCount:summary(samples.map(sample=>sample.frameCount)),observedFps:summary(samples.flatMap(sample=>sample.observedFps===null?[]:[sample.observedFps])),samples,cleanup:{closed:true,pendingWork:owner.pendingWork}});
  }finally{const started=performance.now();await owner.close();closed=true;closeMs=performance.now()-started;const result=results.at(-1);if(result&&result.device.id===device.id)result.cleanup={closed,pendingWork:owner.pendingWork,closeMs:Number(closeMs.toFixed(2))};}
 }
 const report={format:'vela-timeline-benchmark-1',createdAt:new Date().toISOString(),buildId:await runtimeIdentity(),host:{platform:process.platform,arch:process.arch,node:process.version,cpu:os.cpus()[0]?.model},appId:values['app-id'],rounds,results};if(values.output)await writeFile(path.resolve(values.output),JSON.stringify(report,null,2));console.log(JSON.stringify(report,null,2));
}finally{store.close();await rm(root,{recursive:true,force:true});}
