import assert from 'node:assert/strict';
import {execFile as callback} from 'node:child_process';
import {mkdir,mkdtemp,writeFile} from 'node:fs/promises';
import {parseArgs,promisify} from 'node:util';
import {fileURLToPath} from 'node:url';
import path from 'node:path';
import {Service} from '../dist/service.js';
import {Store} from '../dist/store.js';
import {runtimeIdentity} from '../dist/runtime-identity.js';
import {verifyReportExport} from '../dist/report-export.js';
import {runConfig} from '@vela/wright';
import {adbPath} from '@vela/device/integration';

const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const {values}=parseArgs({options:{target:{type:'string',multiple:true},output:{type:'string'},'hdc-path':{type:'string'}}});
const targets=(values.target??[]).map(value=>{const at=value.indexOf('=');return{platform:value.slice(0,at),id:value.slice(at+1)};});
assert.deepEqual(targets.map(target=>target.platform).sort(),['android','harmony','ios']);
assert.ok(targets.every(target=>target.id&&!target.id.startsWith('-')));
process.env.VELA_DEVICE_ASSETS??=path.join(root,'bin');process.env.VELA_IOS_WDA_ROOT??=path.join(root,'bin/ios-wda');
if(values['hdc-path'])process.env.VELA_HDC_PATH=path.resolve(values['hdc-path']);
const parent=path.resolve(values.output??path.join(root,'output/verification-devices'));await mkdir(parent,{recursive:true});
const output=await mkdtemp(path.join(parent,'run-')),store=new Store(path.join(output,'workspace'));
// Scripted insight verifies the native execution contract, not model accuracy.
const model={identity:{provider:'fixture',model:'grounding-contract',policyVersion:'1'},plan:async()=>{throw Error('Planner must not run');},decide:async()=>{throw Error('Actor must not run');},query:async input=>{
 if(input.instruction.includes('fixture:ambiguous'))return{status:'ambiguous',reason:'Explicit ambiguity fixture'};
 const observation=input.observation,candidates=observation.elements.filter(element=>element.resourceId==='vela-counter'||element.description==='vela-counter');assert.equal(candidates.length,1);
 const [left,top,right,bottom]=candidates[0].bounds;
 return{status:'found',bounds:{x:left/observation.width,y:top/observation.height,width:(right-left)/observation.width,height:(bottom-top)/observation.height},reason:'Scripted native counter region'};
}};
const service=new Service(store,{modelFactory:()=>model});await service.init();
const evidence={output,targets,buildId:await runtimeIdentity(),model:{kind:'scripted-contract-fixture',qualityEvaluated:false},phases:[]};
const save=()=>writeFile(path.join(output,'verification.json'),JSON.stringify(evidence,null,2));
const phase=(name,data)=>{evidence.phases.push({name,...data});console.log(JSON.stringify({phase:name,...data}));};
const exec=promisify(callback),android=targets.find(target=>target.platform==='android'),settings=[];
const setting=async(...args)=>(await exec(await adbPath(),['-s',android.id,'shell','settings',...args],{timeout:15000})).stdout.trim();
const clean=async()=>{const state=await service.call('workspace.state');assert.equal(state.activeOperations.length,0);assert.equal(state.pendingCleanup.length,0);assert.equal(state.pendingRecovery.devices.length,0);assert.equal(state.pendingRecovery.proxies.length,0);};
const configure=async(name,testDir)=>{
 const file=path.join(output,name+'.config.mjs');await writeFile(file,'export default '+JSON.stringify({testDir,inputs:targets.map(target=>'baseline-'+target.platform+'.png'),workers:3,retries:0,caseTimeoutMs:120000,reporters:['json','junit','html'],outputDir:path.join(output,name),targets:targets.map(target=>({name:target.platform,project:{id:'verification-'+target.platform,name:'Verification '+target.platform,platform:target.platform,appId:'dev.vela.demo'},device:{id:target.id,kind:'simulator'}}))})+';\n');return file;
};
try{
 const inventory=await service.call('devices');
 assert.ok(inventory.some(device=>device.id===android.id&&device.kind==='simulator'&&device.status==='device'),'Screenshot preparation requires the exact ready Android simulator');
 // Developer touch overlays are part of native pixels. Prepare the test environment,
 // retaining the originals instead of weakening the screenshot comparator.
 for(const key of ['show_touches','pointer_location']){
  const original=await setting('get','system',key);settings.push({key,original});
  await setting('put','system',key,'0');assert.equal(await setting('get','system',key),'0');
 }
 phase('screenshot-environment',{android:{deviceId:android.id,settings}});await save();
 const captures=await Promise.allSettled(targets.map(async target=>{
  const opened=await service.call('debug.start',{deviceId:target.id,appId:'dev.vela.demo',restartApp:true});
  try{
   const full=await service.call('debug.observe',{sessionId:opened.sessionId,screenshot:false,completeTree:true});
   assert.equal(full.observation.treeComplete,true,target.platform+': native full-scope proof');
   assert.ok(full.observation.elements.some(element=>element.resourceId==='vela-counter'||element.description==='vela-counter'));
   await writeFile(path.join(output,'scope-'+target.platform+'.json'),JSON.stringify(full.observation,null,2));
   const visual=await service.call('debug.observe',{sessionId:opened.sessionId,screenshot:true});assert.ok(visual.observation.screenshot);
   await writeFile(path.join(output,'baseline-'+target.platform+'.png'),Buffer.from(visual.observation.screenshot,'base64'));
   return{platform:target.platform,scope:full.observation.treeScope,complete:true,nodes:full.observation.elements.length};
  }finally{await service.call('debug.close',{sessionId:opened.sessionId});}
 }));
 const failures=captures.filter(result=>result.status==='rejected');if(failures.length)throw new AggregateError(failures.map(result=>result.reason),'Native full-scope acceptance failed');
 phase('native-full-scopes',{captures:captures.map(result=>result.value)});await clean();
 const tests=path.join(output,'tests');await mkdir(tests);
 await writeFile(path.join(tests,'verification.vela.mjs'),`import {test,expect} from '@vela/wright';
test('Regex, exact count, negative filter and disappearance',async({screen})=>{
 const counter=screen.getByTestId('vela-counter');await counter.waitFor({state:'attached',timeoutMs:20000});await expect(counter).toHaveCount(1,{timeoutMs:20000});
 await expect(screen.getByText(/^Tap count: \\d+$/)).toHaveText(/count: 0$/);
 await expect(counter.filter({hasNotText:/count: 99/})).toBeVisible({timeoutMs:20000});
 await expect(screen.getByTestId('vela-never-present')).not.toExist({timeoutMs:20000});
 const opener=screen.getByTestId('vela-open-dialog');await opener.scrollIntoViewIfNeeded({timeoutMs:30000});await opener.tap();const confirm=screen.getByText(/^Confirm$/);await confirm.waitFor({state:'visible',timeoutMs:20000});await confirm.tap();
 await confirm.waitFor({state:'hidden',timeoutMs:20000});await confirm.waitFor({state:'detached',timeoutMs:20000});await expect(screen.getByTestId('vela-dialog-result')).toHaveText(/confirmations: 1$/);
});
test('Frozen pixel baseline passes without updating',async({screen,workerInfo})=>{await expect(screen).toHaveScreenshot('baseline-'+workerInfo.target+'.png',{masks:[{x:0,y:0,width:1,height:.08},{x:0,y:.95,width:1,height:.05}]});});
test('Grounding executes one guarded action',async({screen,agent})=>{
 const target=await agent.locate('fixture:counter');await expect(target.bounds.width).toBeGreaterThan(0);await expect(target.observationId).toContain('obs_');await target.tap();await expect(screen.getByTestId('vela-counter')).toHaveText('Tap count: 1');
});
for(const platform of ['android','ios'])test(platform+' clipboard roundtrip and foreground restoration',{platform},async({device})=>{
 const foreground=platform==='android'?{foreground:true}:{};const before=await device.execute({operation:'clipboard.read',...foreground});
 try{await device.execute({operation:'clipboard.write',text:'Vela clipboard contract',...foreground});await expect((await device.execute({operation:'clipboard.read',...foreground})).text).toBe('Vela clipboard contract');await expect((await device.execute({operation:'apps.foreground'})).appId).toBe('dev.vela.demo');}
 finally{await device.execute({operation:'clipboard.write',text:before.text,...foreground});}
});
test('Android permission native readback and state restoration',{platform:'android'},async({device})=>{
 const permission='android.permission.POST_NOTIFICATIONS',appId='dev.vela.demo',before=await device.execute({operation:'permissions.read',appId,permission});
 try{await device.execute({operation:'permissions.set',appId,permission,state:before.granted?'revoke':'grant'});await expect((await device.execute({operation:'permissions.read',appId,permission})).granted).toBe(!before.granted);}
 finally{await device.execute({operation:'permissions.set',appId,permission,state:before.granted?'grant':'revoke'});await device.execute({operation:'apps.launch',appId});}
 await expect((await device.execute({operation:'apps.foreground'})).appId).toBe(appId);
});\n`);
 const suite=await runConfig(service,await configure('positive',tests));await writeFile(path.join(output,'suite.json'),JSON.stringify(suite,null,2));console.log(suite.text);assert.equal(suite.report.status,'passed');phase('native-verification',{summary:suite.report.summary});await clean();
 const negatives=path.join(output,'negative-tests');await mkdir(negatives);await writeFile(path.join(negatives,'difference.vela.mjs'),`import {test,expect} from '@vela/wright';
 test('Changed counter fails the frozen pixel baseline',async({screen,workerInfo})=>{await screen.getByTestId('vela-counter').tap();await expect(screen).toHaveScreenshot('baseline-'+workerInfo.target+'.png',{masks:[{x:0,y:0,width:1,height:.08},{x:0,y:.95,width:1,height:.05}]});});
 test('Ambiguous grounding dispatches no action',async({agent})=>{await agent.locate('fixture:ambiguous');});
 test('Changed grounding region is rejected before native dispatch',async({screen,agent})=>{const target=await agent.locate('fixture:counter');await screen.getByTestId('vela-counter').tap();await target.tap();});\n`);
 const changed=await runConfig(service,await configure('negative',negatives));await writeFile(path.join(output,'changed.json'),JSON.stringify(changed,null,2));
 assert.equal(changed.report.summary.failed,3);assert.equal(changed.report.summary.inconclusive,6);
 for(const entry of changed.report.tests)for(const attempt of entry.attempts){
  assert.equal(attempt.cleanup,'complete');assert.equal(attempt.codeCleanup,'complete');
  const trace=await service.call('report.trace',{id:attempt.reportId});
  if(entry.title.startsWith('Changed counter')){const comparison=trace.rows.find(row=>row.type==='screenshot_comparison');assert.ok(comparison?.data.diff&&comparison.data.changedPixels>0);}
  else{const rejected=trace.rows.filter(row=>row.type==='test_operation_failed'&&row.data.caseId===entry.id);assert.ok(rejected.some(row=>row.data.dispatched===false));assert.equal(trace.rows.some(row=>row.type==='action_intent'&&row.data.caseId===entry.id&&row.data.action?.type==='tap_point'),false);}
  const exported=await service.call('report.export',{id:attempt.reportId,directory:path.join(output,'exports',entry.id+'-'+attempt.reportId)});assert.equal((await verifyReportExport(exported.directory)).verified,true);
 }
 phase('intentional-pixel-difference',{expectedPixelFailures:3,expectedGuardRejections:6,baselineActualDiffExportVerified:true});await clean();evidence.status='passed';
}catch(error){evidence.status='failed';evidence.error=error instanceof Error?error.message:String(error);if(error instanceof AggregateError)evidence.causes=error.errors.map(item=>String(item));throw error;}
finally{
 try{await service.close();}
 finally{
  const restored=await Promise.allSettled(settings.map(async({key,original})=>{await setting(original==='null'?'delete':'put','system',key,...(original==='null'?[]:[original]));assert.equal(await setting('get','system',key),original);}));
  evidence.settingsRestored=restored.every(result=>result.status==='fulfilled');
  if(!evidence.settingsRestored){evidence.status='failed';evidence.restorationErrors=restored.filter(result=>result.status==='rejected').map(result=>String(result.reason));}
  await save();console.log(JSON.stringify({status:evidence.status,evidence:path.join(output,'verification.json')}));
  if(!evidence.settingsRestored)throw new AggregateError(restored.filter(result=>result.status==='rejected').map(result=>result.reason),'Android screenshot settings restoration failed');
 }
}
