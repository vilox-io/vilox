import assert from 'node:assert/strict';
import {mkdir,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {Store} from '../dist/store.js';
import {devices,DeviceLock} from '../dist/devices.js';
import {HarmonyDriver} from '../packages/device/dist/harmony.js';
import {HarmonyCliControl} from '../packages/device/dist/harmony-cli-control.js';
import {harmonyShell} from '../packages/device/dist/harmony-transport.js';
import {captureHarmonyArtifact} from '../packages/device/dist/harmony-official.js';

const serial=process.argv[2];assert.ok(serial&&!process.argv[3],'Provide one explicit Harmony simulator');
const device=(await devices()).find(device=>device.id===serial);assert.equal(device?.platform,'harmony');assert.equal(device.kind,'simulator');assert.equal(device.status,'device');
const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),output=path.resolve(repo,'../work/vela-enterprise-goal/harmony-input-comparison',`run-${Date.now()}`);
await mkdir(output,{recursive:true});const store=new Store(path.join(output,'store'));await store.init();const lock=new DeviceLock();
const report={scope:'Interleaved ABBA on one simulator Demo; driver wall time including fresh pre-action and exact post-action readback, excluding CLI/model/startup/reset. Baseline control is the retained original coordinate-input algorithm, not an upstream product.',serial,trials:[],passed:false};
let mode='candidate',trace=[],failure,claimed=false,driver;
const shell=async(serial,args,timeout)=>{const start=performance.now();try{return await harmonyShell(serial,args,timeout)}finally{trace.push({operation:args.slice(0,3).join(' '),wallMs:performance.now()-start})}};
const capture=async(serial,kind)=>{const start=performance.now();try{return await captureHarmonyArtifact(serial,kind)}finally{trace.push({operation:'capture-'+kind,wallMs:performance.now()-start})}};
// The baseline retains the pre-repair sequence for valid native values only.
// It is measurement code, not another public Harmony backend.
class BaselineControl extends HarmonyCliControl{
 async inputText(target,x,y,text){
  await this.input(['click',String(x),String(y)]);await this.focusedField(target);
  await this.input(['keyEvent','2072','2017']);await this.input(['keyEvent','2055']);
  const cleared=await this.focusedField(target);assert.equal(cleared.text,'');
  if(text)await this.input(['inputText',String(x),String(y),text]);
 }
}
const candidate=new HarmonyCliControl(serial,shell,capture),baseline=new BaselineControl(serial,shell,capture);
const control={source:'harmony-uitest-cli',ready:()=>candidate.ready(),tree:()=>candidate.tree(),screenshot:()=>candidate.screenshot(),inputText:(...args)=>(mode==='baseline'?baseline:candidate).inputText(...args),close:()=>candidate.close()};
function input(observation){assert.equal(observation.appId,'dev.vela.demo');const fields=observation.elements.filter(element=>element.resourceId==='vela-input');assert.equal(fields.length,1);assert.equal(fields[0].textAvailable,true);return fields[0]}
async function fill(value){const observation=await driver.observe({screenshot:false}),target=input(observation);await driver.act({type:'fill',observationId:observation.id,elementId:target.id,text:value},observation)}
async function verify(value){const observation=await driver.observe({screenshot:false});assert.equal(input(observation).text,value);const echo=observation.elements.filter(element=>element.resourceId==='vela-echo');assert.equal(echo.length,1);assert.equal(echo[0].textAvailable,true);assert.equal(echo[0].text,'Value: '+value)}
try{
 await lock.acquire(store,serial);claimed=true;driver=new HarmonyDriver(device,()=>control);
 await driver.launch('dev.vela.demo',true);mode='candidate';await fill('预热 🎯');await verify('预热 🎯');
 for(const scenario of ['empty','replacement']){
  for(const [index,selected] of ['baseline','candidate','candidate','baseline'].entries()){
   mode='candidate';const initial=scenario==='empty'?'':'initial-'+index;await fill(initial);await verify(initial);
   const observation=await driver.observe({screenshot:false}),target=input(observation);assert.equal(target.text,initial);
   mode=selected;trace=[];const requested='Vela 中文 🎯 '+scenario+' '+index,start=performance.now();
   await driver.act({type:'fill',observationId:observation.id,elementId:target.id,text:requested},observation);
   const wallMs=performance.now()-start,operations=[...trace];await verify(requested);
   report.trials.push({scenario,mode:selected,initial,requested,wallMs,operations,verified:true});console.log(JSON.stringify({scenario,mode:selected,wallMs}));
  }
 }
 report.passed=true;
}catch(error){failure=error;report.error=String(error.stack??error)}finally{
 try{await driver?.close();report.driverClosed=true}catch(error){failure??=error;report.passed=false;report.cleanupError=String(error)}
 if(claimed&&report.driverClosed){try{await lock.release();report.lockReleased=true}catch(error){failure??=error;report.passed=false;report.cleanupError=String(error)}}
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n');console.log(JSON.stringify({output,passed:report.passed,error:report.error}));
}
if(failure)process.exitCode=1;
