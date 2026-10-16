import {acceptanceTargets,assertReadyTargets} from './acceptance-targets.mjs';
import assert from 'node:assert/strict';
import {execFile as callback} from 'node:child_process';
import {mkdtemp,mkdir,writeFile} from 'node:fs/promises';
import {parseArgs,promisify} from 'node:util';
import {setTimeout as pause} from 'node:timers/promises';
import {fileURLToPath} from 'node:url';
import path from 'node:path';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {startServer} from '../dist/server.js';
import {runtimeIdentity} from '../dist/runtime-identity.js';
import {applyObservationDelta} from '@vilox/device/integration';
import {Screen} from '@vilox/wright';
import {waitForLocators} from '@vilox/wright/locator';

const exec=promisify(callback),root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const {values}=parseArgs({options:{target:{type:'string',multiple:true},kind:{type:'string'},output:{type:'string'}}});
const targets=acceptanceTargets(values);
process.env.VILOX_DEVICE_ASSETS??=path.join(root,'packages/device/assets');
const parent=path.resolve(values.output??path.join(root,'output/device-acceptance'));await mkdir(parent,{recursive:true});
const output=await mkdtemp(path.join(parent,'run-')),workspace=path.join(output,'workspace');
const owner=await startServer(workspace),client=new Client({name:'vilox-device-acceptance',version:'1.0.0'}),transport=new StdioClientTransport({command:process.execPath,args:[path.join(root,'dist/cli.js'),'mcp','--home',workspace],cwd:root,env:process.env,stderr:'pipe'});
const evidence={buildId:await runtimeIdentity(),output,workspace,targets,phases:[]};
const save=()=>writeFile(path.join(output,'acceptance.json'),JSON.stringify(evidence,null,2));
const phase=(name,data)=>{evidence.phases.push({name,at:new Date().toISOString(),...data});console.log(JSON.stringify({phase:name,...data}));};
const call=async(name,args={})=>{const result=await client.callTool({name,arguments:args},undefined,{timeout:600000});if(result.isError)throw new Error(`${name}: ${JSON.stringify(result.structuredContent)}`);return result.structuredContent;};
const cli=async(...args)=>JSON.parse((await exec(process.execPath,[path.join(root,'dist/cli.js'),...args,'--home',workspace],{cwd:root,env:process.env,timeout:120000,maxBuffer:16*1024*1024})).stdout);
const config=async(name,testDir)=>{const file=path.join(output,name+'.config.mjs');await writeFile(file,'export default '+JSON.stringify({testDir,workers:3,retries:0,reporters:['json','junit','html'],outputDir:path.join(output,name),targets:targets.map(t=>({name:t.platform,device:{id:t.id,kind:t.kind},restartApp:true,project:{id:'acceptance-'+t.platform,name:'Vilox Demo '+t.platform,platform:t.platform,appId:'dev.vilox.demo'}}))})+';\n');return file;};
const clean=state=>{assert.equal(state.activeOperations.length,0);assert.equal(state.pendingCleanup.length,0);assert.equal(state.pendingRecovery.devices.length,0);assert.equal(state.pendingRecovery.proxies.length,0);};
let running;
try{
 await client.connect(transport);
 const tools=await client.listTools();
 for(const required of [
  'vilox_device_capabilities','vilox_device','vilox_launch','vilox_foreground','vilox_apps','vilox_terminate','vilox_press',
  'vilox_doctor','vilox_devices','vilox_state','vilox_profiles','vilox_projects','vilox_project_save','vilox_suites',
  'vilox_recordings','vilox_recording_run','vilox_export_report','vilox_scenarios','vilox_test','vilox_plan','vilox_explore',
  'vilox_freeze','vilox_run','vilox_regress','vilox_cleanup','vilox_cancel','vilox_report','vilox_inspect','vilox_debug','vilox_screen',
])assert.ok(tools.tools.some(tool=>tool.name===required),'Required MCP tool is missing: '+required);
 const state=await call('vilox_state'),profiles=await call('vilox_profiles'),inventory=await call('vilox_devices'),doctor=await call('vilox_doctor');clean(state);
 assertReadyTargets(inventory.result,targets);
 await writeFile(path.join(output,'preflight.json'),JSON.stringify({state,profiles,inventory,doctor},null,2));phase('preflight',{tools:tools.tools.length});
 const complete=await Promise.allSettled(targets.map(async target=>{const snapshot=await cli('debug','observe','--device',target.id,'--app-id','dev.vilox.demo','--restart','--complete-tree');await writeFile(path.join(output,'cli-complete-'+target.platform+'.json'),JSON.stringify(snapshot,null,2));assert.equal(snapshot.observation.treeComplete,true,target.platform+': CLI complete native scope');return{platform:target.platform,scope:snapshot.observation.treeScope,nodes:snapshot.observation.elements.length};}));
 const failedScopes=complete.filter(result=>result.status==='rejected');if(failedScopes.length)throw new AggregateError(failedScopes.map(result=>result.reason),'CLI full-scope acceptance failed');phase('cli-complete-tree',{captures:complete.map(result=>result.value)});
 const mainConfig=await config('demo',path.join(root,'examples/wright/tests')),listed=await cli('list','--config',mainConfig);assert.ok(listed.some(t=>t.tags.includes('scope'))&&listed.some(t=>t.tags.includes('dialog')));
 const suite=await call('vilox_test',{config:mainConfig});await writeFile(path.join(output,'suite.json'),JSON.stringify(suite,null,2));
 phase('three-platform-demo',{summary:suite.report.summary});assert.equal(suite.report.status,'passed',suite.text);
 const reports=[...new Set(suite.report.tests.flatMap(t=>t.attempts.map(a=>a.reportId)))];
 for(const id of reports){const trace=await call('vilox_report',{id,trace:true});assert.ok(trace.rows.some(row=>row.type==='action_intent'&&row.data.action?.type==='scroll'));assert.ok(trace.checks.some(check=>check.evidence.length));const exported=await cli('report',id,'--output',path.join(output,'exports',id)),verified=await cli('verify-report',exported.directory);assert.equal(verified.verified,true);}
 phase('cli-mcp-report-contract',{collected:listed.length,reports:reports.length,verified:true});clean(await call('vilox_state'));

 const deltaResults=await Promise.allSettled(targets.map(async target=>{
  const opened=await call('vilox_debug',{operation:'start',deviceId:target.id,appId:'dev.vilox.demo',restartApp:true});
  try{
   // Cold launch can still replace a native window after its first valid frame.
   // Establish the ordinary Wright stability contract before testing delta refs.
   const selector=new Screen({}).getByTestId('vilox-counter').expression;
   const ready=await waitForLocators(async()=>{return(await call('vilox_debug',{operation:'observe',sessionId:opened.sessionId,screenshot:false})).observation;},[selector],{timeoutMs:30000,actionable:true,interaction:'touch',appId:'dev.vilox.demo'});
   const baseline=ready.observation,changed=await call('vilox_debug',{operation:'observe',sessionId:opened.sessionId,sinceObservationId:baseline.id,screenshot:false});
   await writeFile(path.join(output,'delta-'+target.platform+'.json'),JSON.stringify({baseline,delta:changed.delta},null,2));
   assert.equal(changed.delta.kind,'delta',target.platform+': native identities must support snapshot deltas');
   const current=applyObservationDelta({...baseline,tree:''},changed.delta);
   assert.equal(current.treeComplete,changed.delta.treeComplete);assert.ok(current.elements.every(e=>!e.parentId||current.elements.some(p=>p.id===e.parentId)));
   const counter=current.elements.filter(e=>e.resourceId==='vilox-counter'||e.description==='vilox-counter');assert.equal(counter.length,1);
   const acted=await call('vilox_debug',{operation:'act',sessionId:opened.sessionId,action:{type:'tap',observationId:current.id,elementId:counter[0].id}});
   let confirmed=acted.observation;
   if(acted.requiresObservation){
    assert.ok(acted.observationError,'A completed action requiring observation must retain its read failure');
    confirmed=(await call('vilox_debug',{operation:'observe',sessionId:opened.sessionId,screenshot:false})).observation;
   }
   const events=await owner.service.store.events(opened.sessionId);
   assert.equal(events.filter(event=>event.type==='debug_action_intent').length,1);assert.equal(events.filter(event=>event.type==='debug_action_completed').length,1);assert.equal(events.some(event=>event.type==='debug_action_failed'),false);
   await writeFile(path.join(output,'delta-action-'+target.platform+'.json'),JSON.stringify({acted,confirmed},null,2));
   assert.ok(confirmed.elements.some(e=>(e.resourceId==='vilox-counter'||e.description==='vilox-counter')&&e.text==='Tap count: 1'));
   return{platform:target.platform,delta:changed.delta,reconstructedElements:current.elements.length,currentIdsUsable:true};
  }finally{await call('vilox_debug',{operation:'close',sessionId:opened.sessionId});}
 }));
 const deltaErrors=deltaResults.filter(result=>result.status==='rejected');if(deltaErrors.length)throw new AggregateError(deltaErrors.map(result=>result.reason),'Native snapshot delta acceptance failed');
 const deltas=deltaResults.map(result=>result.value);
 await writeFile(path.join(output,'deltas.json'),JSON.stringify(deltas,null,2));phase('native-snapshot-deltas',{verified:true,targets:deltas.length});clean(await call('vilox_state'));

 const guards=path.join(output,'guard-tests');await mkdir(guards);await writeFile(path.join(guards,'modal.vilox.mjs'),`import {test,expect} from '@vilox/wright';
test('Reject interaction behind a native dialog',async({screen,testInfo})=>{
 const opener=screen.getByTestId('vilox-open-dialog');await opener.scrollIntoViewIfNeeded({timeoutMs:20000});await opener.tap();await expect(screen.getByText('Confirm')).toBeVisible();
 await testInfo.attach('guard-ready',{contentType:'text/plain',body:'dialog visible'});await screen.getByTestId('vilox-counter').tap({timeoutMs:500});
});\n`);
 const guard=await call('vilox_test',{config:await config('guards',guards)});await writeFile(path.join(output,'guards.json'),JSON.stringify(guard,null,2));
 for(const test of guard.report.tests)for(const attempt of test.attempts){assert.equal(attempt.cleanup,'complete');assert.equal(attempt.codeCleanup,'complete');assert.equal(attempt.verdict,'inconclusive');const trace=await call('vilox_report',{id:attempt.reportId,trace:true}),barrier=trace.rows.findIndex(row=>row.type==='test_attachment'&&row.data.name==='guard-ready');assert.ok(barrier>=0);const rejected=trace.rows.slice(barrier).find(row=>row.type==='test_operation_failed');assert.equal(rejected?.data.code,'TARGET_NOT_READY');assert.equal(rejected.data.dispatched,false);assert.ok(rejected.eventId&&rejected.data.diagnostic);assert.equal(trace.rows.slice(barrier).some(row=>row.type==='action_intent'||row.type==='action_unknown'),false,'A covered target must be rejected before native dispatch');}
 phase('native-dialog-guards',{verified:true,targets:targets.length});clean(await call('vilox_state'));

 const cancellation=path.join(output,'cancel-tests');await mkdir(cancellation);await writeFile(path.join(cancellation,'cancel.vilox.mjs'),`import {test,afterEach} from '@vilox/wright';
afterEach(async({testInfo})=>{await testInfo.attach('cancel-teardown',{contentType:'text/plain',body:'teardown complete'});});
test('Cancellation waits for native readiness',async({device,testInfo,signal})=>{await device.observe();await testInfo.attach('cancel-ready',{contentType:'text/plain',body:'ready'});await new Promise((resolve,reject)=>{if(signal.aborted)reject(signal.reason);else signal.addEventListener('abort',()=>reject(signal.reason),{once:true});});});\n`);
 running=call('vilox_test',{config:await config('cancellation',cancellation)});void running.catch(()=>{});
 const deadline=Date.now()+120000;let operation;
 for(;;){const current=await call('vilox_state');operation=current.activeOperations.find(item=>item.kind==='suite');const runs=current.activeOperations.filter(item=>item.kind==='run'),attempts=current.attempts.filter(attempt=>runs.some(run=>run.id===attempt.specId));if(attempts.length===3){const events=await Promise.all(attempts.map(attempt=>owner.service.call('run.events',{id:attempt.id})));if(events.every(rows=>rows.some(row=>row.type==='test_attachment'&&row.data.name==='cancel-ready')))break;}if(Date.now()>=deadline)throw new Error('All three targets did not reach the cancellation barrier');await pause(250);}
 await call('vilox_cancel',{id:operation.id});const cancelled=await running;running=undefined;await writeFile(path.join(output,'cancelled.json'),JSON.stringify(cancelled,null,2));
 assert.notEqual(cancelled.report.status,'passed');for(const test of cancelled.report.tests)for(const attempt of test.attempts){assert.equal(attempt.cleanup,'complete');assert.equal(attempt.codeCleanup,'complete');const trace=await call('vilox_report',{id:attempt.reportId,trace:true});assert.ok(trace.rows.some(row=>row.type==='test_attachment'&&row.data.name==='cancel-teardown'));}clean(await call('vilox_state'));phase('three-platform-cancellation',{verified:true});
 const reopened=await call('vilox_test',{config:await config('reuse',path.join(root,'examples/wright/tests')),grep:'计数器'});assert.equal(reopened.report.summary.passed,3);clean(await call('vilox_state'));phase('reuse-after-cancellation',{passed:3});
 evidence.status='passed';
}catch(error){evidence.status='failed';evidence.error=error instanceof Error?error.message:String(error);throw error;}
finally{
 if(running){const state=await owner.service.call('workspace.state');for(const operation of state.activeOperations.filter(item=>item.kind==='suite'))await owner.service.call('operation.cancel',{id:operation.id});await running.catch(()=>{});}
 try{await client.close();}finally{await owner.close();await save();}console.log(JSON.stringify({status:evidence.status,evidence:path.join(output,'acceptance.json')}));
}
