import assert from 'node:assert/strict';
import {mkdir,mkdtemp,readFile,writeFile} from 'node:fs/promises';
import {parseArgs} from 'node:util';
import {fileURLToPath} from 'node:url';
import path from 'node:path';
import {Service} from '../dist/service.js';
import {Store} from '../dist/store.js';
import {runtimeIdentity} from '../dist/runtime-identity.js';
import {runConfig,collectFromConfig,evaluateSuite,ModelConfigSchema} from '@vela/wright';

const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const {values}=parseArgs({options:{target:{type:'string',multiple:true},kind:{type:'string'},output:{type:'string'},environment:{type:'string'},'reset-demo':{type:'boolean'},'crash-demo':{type:'boolean'},'model-config':{type:'string'},'hdc-path':{type:'string'}}});
const targets=(values.target??[]).map(value=>{const split=value.indexOf('=');assert.ok(split>0);return{platform:value.slice(0,split),id:value.slice(split+1),kind:values.kind??'simulator'};});
assert.ok(targets.length&&targets.every(t=>['android','ios','harmony'].includes(t.platform)&&t.id&&!t.id.startsWith('-')&&['physical','simulator'].includes(t.kind)),'Use explicit --target platform=ID and --kind');
assert.equal(new Set(targets.map(t=>t.platform)).size,targets.length,'Choose one target per platform');
// External settings/reset are opt-in. This script never changes physical screen policies.
const preparation=values.environment?JSON.parse(await readFile(path.resolve(values.environment),'utf8')):undefined;
if(preparation||values['reset-demo'])assert.ok(targets.every(t=>t.kind==='simulator'),'Environment/reset acceptance is simulator-only');
const model=values['model-config']?ModelConfigSchema.parse(JSON.parse(await readFile(path.resolve(values['model-config']),'utf8'))):undefined;
if(model)assert.ok(process.env[model.apiKeyEnv],'Configured model credential environment variable is missing');
process.env.VELA_DEVICE_ASSETS??=path.join(root,'packages/device/assets');process.env.VELA_IOS_WDA_ROOT??=path.join(root,'bin/ios-wda');
if(values['hdc-path'])process.env.VELA_HDC_PATH=path.resolve(values['hdc-path']);
const parent=path.resolve(values.output??path.join(root,'output/foundation-devices'));await mkdir(parent,{recursive:true});
const output=await mkdtemp(path.join(parent,'run-')),store=new Store(path.join(output,'workspace')),service=new Service(store,{profilePlugins:[]});await service.init();
const evidence={output,targets,buildId:await runtimeIdentity(),phases:[],model:model?{provider:model.provider,model:model.model}:undefined};
const save=()=>writeFile(path.join(output,'acceptance.json'),JSON.stringify(evidence,null,2));
const phase=(name,data)=>{evidence.phases.push({name,...data});console.log(JSON.stringify({phase:name,...data}));};
const clean=async()=>{const state=await service.call('workspace.state');assert.equal(state.activeOperations.length,0);assert.equal(state.pendingCleanup.length,0);assert.equal(state.pendingRecovery.devices.length,0);assert.equal(state.pendingRecovery.proxies.length,0);};
const configure=async(name,testDir,selected=targets,options={})=>{
 const file=path.join(output,name+'.config.mjs');
 await writeFile(file,'export default '+JSON.stringify({testDir,workers:targets.length,retries:0,caseTimeoutMs:120000,reporters:['json','junit','html'],outputDir:path.join(output,name),targets:selected.map(target=>({name:target.platform,device:{id:target.id,kind:target.kind},project:{id:'foundation-'+target.platform,name:'Vela Demo',platform:target.platform,appId:'dev.vela.demo',...(model?{model}: {})},...options}))})+';\n');return file;
};
const suite=async(name,config)=>{const result=await runConfig(service,config);await writeFile(path.join(output,name+'.json'),JSON.stringify(result,null,2));console.log(result.text);await clean();return result;};
try{
 const inventory=await service.call('devices');for(const target of targets)assert.ok(inventory.some(d=>d.id===target.id&&d.platform===target.platform&&d.kind===target.kind&&d.status==='device'),'Specified ready device missing: '+target.id);
 phase('inventory',{targets});
 const tests=path.join(output,'native-tests');await mkdir(tests);
 await writeFile(path.join(tests,'native.vela.mjs'),`import {test,describe,defineAction,z,expect} from '@vela/wright';
const counter=defineAction({name:'counter',parameters:z.object({id:z.string()}),result:z.object({count:z.number().int()}),call:async({id},{screen})=>{await screen.getByTestId(id).tap();return{count:1};}});
const t=test.extend({resource:{scope:'suite',deps:[],setup:async({},use)=>{await use('suite-owned');}}});
describe('Stateful native lifecycle',{mode:'serial',timeoutMs:120000},()=>{
 t.beforeAll(async({resource})=>{if(resource!=='suite-owned')throw Error('Suite setup missing');});
 t.afterAll(async({resource})=>{if(resource!=='suite-owned')throw Error('Suite cleanup missing');});
 t('typed action records native dispatch',async({screen})=>{await expect(screen.getByTestId('vela-counter')).toHaveText('Tap count: 0');await expect((await counter({id:'vela-counter'})).count).toBe(1);await expect(screen.getByTestId('vela-counter')).toHaveText('Tap count: 1');});
 t('the next serial case retains App state and reads native diagnostics',async({screen,device,workerInfo})=>{
  await expect(screen.getByTestId('vela-counter')).toHaveText('Tap count: 1');
  for(const metric of ${JSON.stringify(targets.some(t=>t.platform==='ios'&&t.kind==='physical'))}&&workerInfo.target==='ios'?['memory']:['memory','cpu']){const perf=await device.execute({operation:'perf.sample',appId:'dev.vela.demo',metric,durationMs:500});await expect(perf.complete).toBe(true);await expect(perf.process.pid).toBeGreaterThan(0);await expect(perf.metrics[metric==='memory'?'rssKb':'cpuPercent']).toBeGreaterThanOrEqual(0);}
  const crashes=await device.execute({operation:'crashes.list',appId:'dev.vela.demo',since:new Date(Date.now()-60000).toISOString(),until:new Date().toISOString()});await expect(crashes.appId).toBe('dev.vela.demo');await expect(crashes.historyComplete).toBe(false);await expect(crashes.complete).toBe(true);
 });
});\n`);
 const native=await suite('native',await configure('native',tests));assert.equal(native.report.status,'passed');
 for(const entry of native.report.tests)for(const attempt of entry.attempts){assert.equal(attempt.cleanup,'complete');assert.equal(attempt.codeCleanup,'complete');const rows=await store.events(attempt.attemptId);if(entry.title.startsWith('typed'))assert.ok(rows.some(row=>row.type==='registered_action_completed'&&row.data.dispatch==='completed'));else assert.ok(rows.some(row=>row.type==='test_step'&&row.data.title==='afterAll Stateful native lifecycle'&&row.data.phase==='completed'));}
 phase('native-lifecycle-and-diagnostics',{summary:native.report.summary});
 const android=targets.filter(t=>t.platform==='android');if(android.length){
  const hybrid=await suite('hybrid',await configure('hybrid',path.join(root,'examples/wright/hybrid'),android));assert.equal(hybrid.report.status,'passed');phase('native-dom-frame-shadow',{summary:hybrid.report.summary});
  const negative=path.join(output,'dom-guards');await mkdir(negative);await writeFile(path.join(negative,'navigation.vela.mjs'),`import {test} from '@vela/wright';test('Old page cannot follow navigation',async({screen,device})=>{await device.openUrl('vela-demo://hybrid');const page=await screen.webview({url:'file:///android_asset/hybrid.html'});await page.getByTestId('web-navigate').click();await page.getByTestId('web-name').fill('must not dispatch');});\n`);
  const guarded=await suite('dom-guards',await configure('dom-guards',negative,android));assert.equal(guarded.report.summary.inconclusive,1);
  const attempt=guarded.report.tests[0].attempts[0],rows=await store.events(attempt.attemptId);assert.ok(rows.some(row=>row.type==='webview_failed'&&row.data.actionType==='fill'&&row.data.dispatched===false));assert.equal(rows.some(row=>row.type==='webview_completed'&&row.data.actionType==='fill'),false);assert.equal(rows.some(row=>row.type==='action_unknown'),false);phase('stale-dom-refusal',{dispatched:false,cleanup:attempt.cleanup});
  const disabled=path.join(output,'disabled-dom');await mkdir(disabled);await writeFile(path.join(disabled,'disabled.vela.mjs'),`import {test,expect} from '@vela/wright';test('Disabled fieldset prevents DOM input',async({screen,device})=>{await device.openUrl('vela-demo://hybrid');const page=await screen.webview({url:'file:///android_asset/hybrid.html'});await expect(page.getByTestId('web-disabled')).not.toBeEnabled();await page.getByTestId('web-disabled').fill('must not dispatch',{timeoutMs:1000});});\n`);
  const refused=await suite('disabled-dom',await configure('disabled-dom',disabled,android));assert.equal(refused.report.summary.inconclusive,1);const disabledEvents=await store.events(refused.report.tests[0].attempts[0].attemptId);assert.ok(disabledEvents.some(row=>row.type==='webview_failed'&&row.data.actionType==='fill'&&row.data.dispatched===false));assert.equal(disabledEvents.some(row=>row.type==='webview_completed'&&row.data.actionType==='fill'||row.type==='action_unknown'),false);phase('disabled-dom-refusal',{dispatched:false});
  if(values['crash-demo']){
   const directory=path.join(output,'crash-test');await mkdir(directory);await writeFile(path.join(directory,'crash.vela.mjs'),`import {test,expect} from '@vela/wright';test('Deliberate Demo crash',async({device,screen})=>{await device.openUrl('vela-demo://crash');await expect(screen.getByTestId('vela-title')).toBeVisible({timeoutMs:500});});\n`);
   const since=new Date().toISOString(),crashed=await suite('crash',await configure('crash',directory,android,{diagnostics:{crashes:true,performance:false}}));assert.notEqual(crashed.report.status,'passed');
   const target=android[0],until=new Date(Date.now()+5000).toISOString(),deadline=Date.now()+10000;let inventory;
   for(;;){inventory=await service.call('device.execute',{operation:'crashes.list',deviceId:target.id,appId:'dev.vela.demo',since,until});if(inventory.result.records.length)break;assert.ok(Date.now()<deadline,'Native Demo crash was not retained');await new Promise(resolve=>setTimeout(resolve,250));}
   const record=inventory.result.records.find(record=>record.kind==='crash');assert.ok(record&&record.process==='dev.vela.demo'&&record.pid>0);
   const detail=await service.call('device.execute',{operation:'crashes.detail',deviceId:target.id,appId:'dev.vela.demo',since,until,id:record.id});assert.equal(detail.result.record.native.sha256,record.native.sha256);assert.equal(detail.result.record.id,record.id);await writeFile(path.join(output,'native-crash.json'),JSON.stringify({inventory,detail},null,2));
   const events=await store.events(crashed.report.tests[0].attempts[0].attemptId);assert.ok(events.some(e=>e.type==='native_diagnostic'&&e.data.source==='android-application-exit-info'));phase('actual-native-crash-and-detail',{appId:'dev.vela.demo',pid:record.pid,id:record.id,retainedHistoryOnly:true});
   await service.call('device.execute',{operation:'apps.terminate',deviceId:target.id,appId:'dev.vela.demo'});await clean();
  }
 }
 if(preparation){
  const originals=[];for(const target of targets){const plan=preparation.targets.find(p=>p.deviceId===target.id&&p.platform===target.platform);assert.ok(plan&&plan.kind===target.kind,'Explicit environment plan must match target');for(const setting of Object.keys(plan.environment))originals.push({target,setting,value:(await service.call('device.execute',{operation:'environment.read',deviceId:target.id,setting})).result.values});}
  evidence.environmentOriginals=originals;await save();
  for(const target of targets){const environment=preparation.targets.find(p=>p.deviceId===target.id).environment;
   for(const negative of [false,true]){const directory=path.join(output,'environment-'+target.platform+'-'+negative);await mkdir(directory);await writeFile(path.join(directory,'environment.vela.mjs'),`import {test,expect} from '@vela/wright';test('Environment restoration',async({screen,device})=>{await expect(screen.getByTestId('vela-title')).toHaveText('Vela Demo');${negative?'await expect(false).toBe(true);':''}});\n`);const result=await suite('environment-'+target.platform+'-'+negative,await configure('environment-'+target.platform+'-'+negative,directory,[target],{environment}));assert.equal(result.report.status,negative?'failed':'passed');const rows=await store.events(result.report.tests[0].attempts[0].attemptId);assert.ok(rows.some(row=>row.type==='environment_prepared'));assert.ok(rows.some(row=>row.type==='environment_restored'));for(const original of originals.filter(o=>o.target.id===target.id))assert.deepEqual((await service.call('device.execute',{operation:'environment.read',deviceId:target.id,setting:original.setting})).result.values,original.value);}
  }phase('environment-restoration',{verified:true,successAndFailure:true});
 }
 if(values['reset-demo']){for(const target of targets){const result=await service.call('device.execute',{operation:'appData.reset',deviceId:target.id,appId:'dev.vela.demo',confirmAppId:'dev.vela.demo'});assert.equal(result.result.reset,true);}const reset=await suite('reset',await configure('reset',tests));assert.equal(reset.report.status,'passed');phase('selected-demo-data-reset',{verified:true,targets:targets.length});}
 if(model){
  const directory=path.join(output,'vision-tests');await mkdir(directory);await writeFile(path.join(directory,'vision.vela.mjs'),`import {test,expect} from '@vela/wright';
test('Deep visual counter has independent native truth',{tags:['positive']},async({agent,screen})=>{const target=await agent.locate('The visible button showing Tap count: 0',{deep:true,maxModelCalls:2});await target.tap();await expect(screen.getByTestId('vela-counter')).toHaveText('Tap count: 1');});
test('False visual expectation is rejected',{tags:['negative']},async({agent,screen})=>{await expect(screen.getByTestId('vela-counter')).toHaveText('Tap count: 0');await agent.check('The counter button visibly shows Tap count: 999');});\n`);
  const config=await configure('vision',directory),collected=await collectFromConfig(config),manifest={name:'Vela foundation visual tasks',sourceHash:collected.bundle.hash,cases:collected.cases.flatMap(c=>targets.map(t=>({id:c.id,target:t.platform,expected:c.tags.includes('negative')?'failed':'passed'})))};await writeFile(path.join(output,'vision-manifest.json'),JSON.stringify(manifest,null,2));
  const result=await suite('vision',config),evaluation=evaluateSuite(result.report,manifest);await writeFile(path.join(output,'vision-evaluation.json'),JSON.stringify(evaluation,null,2));phase('real-model-deep-grounding',{evaluation,model:model.vision??'canonical bounds via insight query',groundTruth:'fresh native counter text, declared before execution'});
  assert.equal(evaluation.summary.falsePasses,0);assert.equal(evaluation.summary.correct,evaluation.summary.total);for(const entry of result.report.tests.filter(t=>t.tags.includes('positive')))for(const attempt of entry.attempts){assert.equal(attempt.model.calls,2);const rows=await store.events(attempt.attemptId);assert.equal(rows.filter(row=>row.type==='model_call_completed'&&row.data.purpose==='locate').length,2);}
 }
 await clean();evidence.status='passed';
}catch(error){evidence.status='failed';evidence.error=error instanceof Error?error.message:String(error);throw error;}
finally{try{await service.close();store.close();}finally{await save();}console.log(JSON.stringify({status:evidence.status,evidence:path.join(output,'acceptance.json')}));}
