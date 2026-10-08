import {parseArgs} from 'node:util';
import {mkdtemp,rm,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {performance} from 'node:perf_hooks';
import {Service} from '../dist/service.js';
import {Store} from '../dist/store.js';
import {runtimeIdentity} from '../dist/runtime-identity.js';

const {values}=parseArgs({options:{target:{type:'string',multiple:true},'app-id':{type:'string'},rounds:{type:'string'},output:{type:'string'},'hdc-path':{type:'string'}}});
const targets=(values.target??[]).map(value=>{const index=value.indexOf('=');if(index<1)throw new Error('--target requires PLATFORM=DEVICE_ID');const platform=value.slice(0,index);if(!['android','ios','harmony'].includes(platform))throw new Error(`Unsupported platform: ${platform}`);return{platform,deviceId:value.slice(index+1)};});
if(!targets.length||!values['app-id'])throw new Error('Usage: npm run benchmark:device -- --target android=DEVICE --target ios=DEVICE --target harmony=DEVICE --app-id APP_ID [--rounds 10] [--output report.json]');
const rounds=Number(values.rounds??10);if(!Number.isInteger(rounds)||rounds<3||rounds>100)throw new Error('--rounds must be an integer from 3 to 100');
if(values['hdc-path'])process.env.VELA_HDC_PATH=path.resolve(values['hdc-path']);
process.env.VELA_DEVICE_ASSETS??=path.resolve('bin');process.env.VELA_IOS_WDA_ROOT??=path.resolve('bin/ios-wda');
const percentile=(samples,p)=>{const sorted=[...samples].sort((a,b)=>a-b);return Number(sorted[Math.max(0,Math.ceil(sorted.length*p)-1)].toFixed(2));};
const summary=samples=>({minMs:Number(Math.min(...samples).toFixed(2)),p50Ms:percentile(samples,.5),p95Ms:percentile(samples,.95),maxMs:Number(Math.max(...samples).toFixed(2))});
const root=await mkdtemp(path.join(os.tmpdir(),'vela-device-benchmark-')),store=new Store(root),service=new Service(store,{profilePlugins:[]});await service.init();const results=[];
try{
 const inventory=await service.call('devices');
 for(const target of targets){const device=inventory.find(candidate=>candidate.id===target.deviceId);if(!device)throw new Error(`Device is not discovered: ${target.deviceId}`);if(device.platform!==target.platform||device.status!=='device')throw new Error(`Device ${target.deviceId} is ${device.platform}/${device.status}, expected ready ${target.platform}`);
  const identity=await service.call('device.execute',{operation:'apps.info',deviceId:target.deviceId,appId:values['app-id'],strong:true});
  const coldStart=performance.now(),started=await service.call('debug.start',{deviceId:target.deviceId,appId:values['app-id'],restartApp:true}),coldStartMs=performance.now()-coldStart;
  const samples=[];let closed=false,closeMs=0;
  try{await service.call('debug.observe',{sessionId:started.sessionId,screenshot:true,tree:true});for(let round=0;round<rounds;round++){const before=performance.now(),value=await service.call('debug.observe',{sessionId:started.sessionId,screenshot:true,tree:true}),wallMs=performance.now()-before,observation=value.observation;samples.push({round:round+1,wallMs:Number(wallMs.toFixed(2)),native:observation.timings??{},elements:observation.elementCount,treeComplete:observation.treeComplete,screenshot:Boolean(observation.screenshot)});}}
  finally{const before=performance.now();await service.call('debug.close',{sessionId:started.sessionId});closed=true;closeMs=performance.now()-before;}
  const state=await service.call('workspace.state'),walls=samples.map(sample=>sample.wallMs);results.push({platform:target.platform,device,appIdentity:identity.result,coldStartMs:Number(coldStartMs.toFixed(2)),hotObservation:summary(walls),closeMs:Number(closeMs.toFixed(2)),samples,cleanup:{closed,active:state.activeOperations,pending:state.pendingCleanup,recovery:state.pendingRecovery}});
 }
 const report={format:'vela-device-benchmark-1',createdAt:new Date().toISOString(),buildId:await runtimeIdentity(),host:{platform:process.platform,arch:process.arch,node:process.version,cpu:os.cpus()[0]?.model},appId:values['app-id'],rounds,results};
 if(values.output)await writeFile(path.resolve(values.output),JSON.stringify(report,null,2));console.log(JSON.stringify(report,null,2));
}finally{await service.close();store.close();await rm(root,{recursive:true,force:true});}
