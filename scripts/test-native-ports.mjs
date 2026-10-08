import assert from 'node:assert/strict';
import {mkdir,mkdtemp,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {parseArgs} from 'node:util';
import {acceptanceTargets,assertReadyTargets} from './acceptance-targets.mjs';
import {Service} from '../dist/service.js';
import {Store} from '../dist/store.js';
import {runtimeIdentity} from '../dist/runtime-identity.js';
import {runConfig} from '@vela/wright';

const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const {values}=parseArgs({options:{target:{type:'string',multiple:true},kind:{type:'string'},output:{type:'string'},'hdc-path':{type:'string'}}});
const targets=acceptanceTargets(values);
const harmonyFrames=process.env.VELA_HARMONY_SCREEN_RUNNER?{source:'harmony-testkit-screen',mode:'continuous'}:{source:'harmony-uitest-snapshot',mode:'snapshot'};
process.env.VELA_DEVICE_ASSETS??=path.join(root,'packages/device/assets');
process.env.VELA_IOS_WDA_ROOT??=path.join(root,'bin/ios-wda');
if(values['hdc-path'])process.env.VELA_HDC_PATH=path.resolve(values['hdc-path']);
const parent=path.resolve(values.output??path.join(root,'output/native-ports'));await mkdir(parent,{recursive:true});
const output=await mkdtemp(path.join(parent,'run-')),tests=path.join(output,'tests');await mkdir(tests);
const store=new Store(path.join(output,'workspace'));
// This fixture checks transport metadata only. Real model quality has a separate evaluator.
const model={identity:{provider:'fixture',model:'native-frame-contract',policyVersion:'1'},plan:async()=>{throw Error('not used');},decide:async()=>{throw Error('not used');},queryTimeline:async({timeline})=>({source:timeline.source,mode:timeline.mode,frames:timeline.frames.length})};
const service=new Service(store,{modelFactory:()=>model}),evidence={output,targets,kind:'native-transport-acceptance',runtime:await runtimeIdentity(),status:'running'};
await service.init();
try{
 assertReadyTargets(await service.call('devices'),targets);
 await writeFile(path.join(tests,'native.vela.mjs'),`import {test,expect} from '@vela/wright';import {z} from 'zod';
test('Declared temporal frame source',async({agent,screen,workerInfo})=>{
 await expect(screen.getByTestId('vela-counter')).toHaveText('Tap count: 0');
 const timeline=await agent.watch('Return the supplied native transport metadata',z.object({source:z.string(),mode:z.string(),frames:z.number().int()}),{durationMs:2200,intervalMs:500,maxFrames:3});
 await expect(timeline.frames).toBeGreaterThanOrEqual(2);
 const expected={android:{source:'android-scrcpy-h264',mode:'continuous'},ios:{source:'ios-wda-mjpeg',mode:'continuous'},harmony:${JSON.stringify(harmonyFrames)}}[workerInfo.target];
 await expect(timeline.source).toBe(expected.source);await expect(timeline.mode).toBe(expected.mode);
});
test('Android native playback PCM',{platform:'android'},async({device,testInfo})=>{
 const measurement=await device.execute({operation:'audio.probe',source:'device-output',durationMs:2000,bucketMs:250});
 await expect(measurement.appBound).toBe(false);await expect(measurement.encoding).toBe('pcm-s16le');
 await expect(measurement.sampleRate).toBe(48000);await expect(measurement.samples).toBeGreaterThan(0);
 await expect(measurement.buckets.length).toBeGreaterThan(0);
 await testInfo.attach('native-playback-measurement',{contentType:'application/json',body:JSON.stringify(measurement)});
});
test('iOS native clipboard foreground restoration',{platform:'ios'},async({device})=>{
 const before=await device.observe();const clipboard=await device.execute({operation:'clipboard.read',foreground:true});
 await expect(typeof clipboard.text).toBe('string');await expect((await device.observe()).appId).toBe(before.appId);
});
test('Harmony declared permission readback',{platform:'harmony'},async({device,testInfo})=>{
 const permission=await device.execute({operation:'permissions.read',appId:'dev.vela.demo',permission:'ohos.permission.INTERNET'});
 await expect(permission.granted).toBe(true);await expect(permission.source).toBe('harmony-bundle-manager');
 await testInfo.attach('native-permission-readback',{contentType:'application/json',body:JSON.stringify(permission)});
});
${targets.some(target=>target.platform==='ios'&&target.kind==='physical')?`test('iOS explicit console launch',{platform:'ios'},async({device,testInfo})=>{
 const console=await device.execute({operation:'logs.launch',appId:'dev.vela.demo',restartApp:true,options:{mode:'follow',captureId:'logs_'+(await import('node:crypto')).randomBytes(16).toString('hex'),durationMs:8000,timeoutMs:20000}});
 await expect(console.source).toBe('ios-coredevice-console');await expect(console.endReason).toBe('duration');await expect(console.pid).toBeGreaterThan(0);
 await expect(console.entries.some(entry=>entry.text==='Vela Demo started')).toBe(true);
 await expect(console.complete).toBe(false);await testInfo.attach('native-console',{contentType:'application/json',body:JSON.stringify(console)});
});`:''}
`);
 const config=path.join(output,'vela.config.mjs');
 await writeFile(config,'export default '+JSON.stringify({testDir:tests,workers:3,retries:0,setupTimeoutMs:150000,caseTimeoutMs:120000,cleanupTimeoutMs:30000,reporters:['json'],outputDir:path.join(output,'reports'),targets:targets.map(target=>({name:target.platform,project:{id:'native-'+target.platform,name:'Native '+target.platform,platform:target.platform,appId:'dev.vela.demo'},device:{id:target.id,kind:target.kind}}))})+';\n');
 const suite=await runConfig(service,config);await writeFile(path.join(output,'suite.json'),JSON.stringify(suite,null,2));console.log(suite.text);
 assert.equal(suite.report.status,'passed');
 const state=await service.call('workspace.state');assert.equal(state.activeOperations.length,0);assert.equal(state.pendingCleanup.length,0);assert.equal(state.pendingRecovery.devices.length,0);
 const resources=await store.list('native-captures');assert.ok(resources.length>=2);assert.ok(resources.every(resource=>resource.state==='closed'));
 assert.equal(await runtimeIdentity(),evidence.runtime);evidence.status='passed';evidence.resources=resources;
}catch(error){evidence.status='failed';evidence.failure=error instanceof Error?error.message:String(error);throw error;}
finally{await service.close();store.close();await writeFile(path.join(output,'acceptance.json'),JSON.stringify(evidence,null,2)+'\n');console.log(JSON.stringify({output,status:evidence.status}));}
