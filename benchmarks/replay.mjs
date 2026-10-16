import {mkdtemp,rm,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {performance} from 'node:perf_hooks';
import {parseArgs} from 'node:util';
import {ProjectSchema,RunCoordinator,RunSpecSchema,TestPlanSchema,WrightCorePolicy} from '@vilox/wright';
import {Store} from '../dist/store.js';
import {runtimeIdentity} from '../dist/runtime-identity.js';

const {values}=parseArgs({options:{output:{type:'string'}}}),device={id:'replay-benchmark',name:'Replay fixture',platform:'android',kind:'simulator',status:'device'},createdAt=new Date().toISOString();
const project=ProjectSchema.parse({id:'replay_benchmark',name:'Replay benchmark',appId:'dev.vilox.replay',platform:'android',updatedAt:createdAt});
const plan=TestPlanSchema.parse({id:'replay_plan',requestId:'replay_request',projectId:project.id,project:{appId:project.appId,platform:project.platform},title:'Replay benchmark',sourceHash:'b'.repeat(64),createdAt,cases:[{id:'replay_case',title:'Open result',goal:'Open result',steps:[{id:'agent_step',title:'Open result',action:{type:'agent',goal:'Open the result',cache:'fallback',maxDecisions:3,maxModelCalls:3}}],checks:[{id:'foreground',kind:'foreground',description:'App remains foreground',expected:project.appId}]}]});
const spec=id=>RunSpecSchema.parse({id,projectId:project.id,planId:plan.id,caseIds:['replay_case'],deviceId:device.id,appId:project.appId,platform:project.platform,restartApp:true,suiteTimeoutMs:30000,caseMaxActions:3,createdAt:new Date().toISOString()});

class Driver{
 constructor(initial='Go',build='one',verified=true){this.initial=initial;this.build=build;this.verified=verified;this.device=device;this.actions=0;this.done=false;}
 async appIdentity(appId){return{appId,build:this.build,source:'benchmark-fixture',...(this.verified?{contentIdentity:{algorithm:'sha256',scope:'installed-bundle',digest:'a'.repeat(64),files:1}}:{})};}
 async runtimeContext(){return{os:'android-fixture',display:'100x200',density:'fixture-density',theme:'fixture-light',font:'1.0',locale:'fixture-en',appLocale:'system'};}
 async launch(){this.done=false;return{mode:'restarted'};}
 async observe(){const text=this.done?'Done':this.initial;return{id:`obs_${crypto.randomUUID()}`,deviceId:device.id,at:new Date().toISOString(),appId:project.appId,width:100,height:200,tree:'{}',treeFormat:'json',treeComplete:true,elements:[{id:'go',resourceId:'go',text,description:'',className:'Button',role:'button',clickable:true,visible:true,enabled:true,bounds:[10,10,80,50]}]};}
 async act(){this.actions++;this.done=true;}
 async close(){}
 async startCapture(){return async()=>[];}
}
class Model{constructor(){this.calls=0;}async plan(){throw Error('unused');}async decide(){this.calls++;return this.calls===1?{status:'action',rationale:'Tap Go',action:{type:'tap',selector:{resourceId:'go'},timeoutMs:1000}}:{status:'done',summary:'Done is visible'};}}
class Allocator{constructor(driver){this.driver=driver;}async list(){return[device];}open(){return this.driver;}async acquire(){return async()=>{};}}
const root=await mkdtemp(path.join(os.tmpdir(),'vilox-replay-benchmark-')),store=new Store(root),profile=new WrightCorePolicy(),results=[];await store.init();
try{
 const run=async(name,{initial='Go',build='one',host='benchmark-host',cache='fallback',model=true,verified=true}={})=>{const driver=new Driver(initial,build,verified),actor=model?new Model():{calls:0,plan:async()=>{throw Error('unused')},decide:async()=>{throw Error('Model must not run during strict replay')}},started=performance.now(),report=await new RunCoordinator(store,profile,{deviceAllocator:new Allocator(driver),model:actor,environmentSignature:host}).run({...spec(name),agentCache:cache},project,plan),events=await store.events(report.attemptId);const result={name,verdict:report.verdict,durationMs:Number((performance.now()-started).toFixed(2)),modelCalls:actor.calls,actions:driver.actions,replayCompleted:events.some(event=>event.type==='agent_replay_completed'),missReason:events.find(event=>event.type==='agent_replay_miss')?.data?.reason??null};results.push(result);return result;};
 await run('record');await run('strict_replay',{cache:'strict',model:false});await run('changed_start',{initial:'Alternate'});await run('changed_environment',{host:'benchmark-host-two'});await run('unverified_app',{verified:false});await run('unverified_strict',{verified:false,cache:'strict',model:false});
 const expected={record:{modelCalls:2,actions:1},strict_replay:{modelCalls:0,actions:1,replayCompleted:true},changed_start:{missReason:'start_observation_changed'},changed_environment:{missReason:'environment_changed'},unverified_app:{modelCalls:2,actions:1,missReason:'environment_identity_unavailable'},unverified_strict:{verdict:'blocked',modelCalls:0,actions:0,missReason:'environment_identity_unavailable'}};
 for(const result of results){if(result.verdict!==(expected[result.name].verdict??'passed'))throw new Error(`${result.name} did not pass`);for(const [key,value] of Object.entries(expected[result.name]))if(result[key]!==value)throw new Error(`${result.name} ${key} mismatch: ${result[key]}`);}
 const report={format:'vilox-agent-replay-benchmark-1',createdAt:new Date().toISOString(),buildId:await runtimeIdentity(),host:{platform:process.platform,arch:process.arch,node:process.version,cpu:os.cpus()[0]?.model},results};if(values.output)await writeFile(path.resolve(values.output),JSON.stringify(report,null,2));console.log(JSON.stringify(report,null,2));
}finally{store.close();await rm(root,{recursive:true,force:true});}
