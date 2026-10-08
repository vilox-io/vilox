import assert from 'node:assert/strict';
import {mkdir,mkdtemp,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {parseArgs} from 'node:util';
import {acceptanceTargets,assertReadyTargets} from './acceptance-targets.mjs';
import {Service} from '../dist/service.js';
import {Store} from '../dist/store.js';
import {runtimeIdentity} from '../dist/runtime-identity.js';
import {verifyReportExport} from '../dist/report-export.js';
import {ModelConfigSchema,collectFromConfig,runConfig,evaluateSuite} from '@vela/wright';

const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const {values}=parseArgs({options:{target:{type:'string',multiple:true},kind:{type:'string'},model:{type:'string'},output:{type:'string'},workers:{type:'string',default:'3'}}});
assert.match(values.workers,/^[1-3]$/,'--workers must be 1, 2 or 3');
const workers=Number(values.workers);
assert.ok(values.model,'Provide --model with a ModelConfig JSON file; credentials remain in its apiKeyEnv');
const model=ModelConfigSchema.parse(JSON.parse(await readFile(path.resolve(values.model),'utf8')));
assert.ok(process.env[model.apiKeyEnv],'The configured model credential environment variable is missing');
const targets=acceptanceTargets(values);
process.env.VELA_DEVICE_ASSETS??=path.join(root,'packages/device/assets');process.env.VELA_IOS_WDA_ROOT??=path.join(root,'bin/ios-wda');
const parent=path.resolve(values.output??path.join(root,'output/intelligence-devices'));await mkdir(parent,{recursive:true});
const output=await mkdtemp(path.join(parent,'run-')),store=new Store(path.join(output,'workspace')),service=new Service(store);
const evidence={output,targets,model,workers,kind:'real-provider-device-evaluation',startedAt:new Date().toISOString(),runtime:await runtimeIdentity(),status:'running'};
const save=()=>writeFile(path.join(output,'intelligence.json'),JSON.stringify(evidence,null,2)+'\n');
await service.init();
try{
 assertReadyTargets(await service.call('devices'),targets);
 const tests=path.join(output,'tests');await mkdir(tests);
 await writeFile(path.join(tests,'intelligence.vela.mjs'),`import {test,expect,defineAction} from '@vela/wright';
import {z} from 'zod';
const submitForm=defineAction({name:'submit_demo_form',description:'Fill the Demo name field, press Submit, and read the visible submitted result.',effect:'device',parameters:z.object({name:z.literal('Vela Tools')}).strict(),result:z.object({submitted:z.string()}).strict(),call:async({name},{screen,device,workerInfo})=>{
 await screen.getByTestId('vela-input').fill(name);
 if(workerInfo.target==='android')await device.execute({operation:'keyboard.hide'});
 await screen.getByTestId('vela-submit').tap();
 return{submitted:await screen.getByTestId('vela-submitted').textContent()};
}});
test('Registered action task',async({agent,screen})=>{
 await agent.act('必须调用已注册工具 submit_demo_form，参数 name 为 Vela Tools。依据返回结果确认表单已提交；不要以原始动作替代该工具。',{tools:[submitForm],cache:'off',maxDecisions:6,maxModelCalls:6});
 await expect(screen.getByTestId('vela-submitted')).toHaveText('Submitted: Vela Tools');
});
test('Planned form submission',async({agent,screen})=>{
 await agent.act('在当前 Vela Demo 中，将输入框填写为 Vela Intelligence，再点击 Submit 提交。完成后页面应显示 Submitted: Vela Intelligence。',{strategy:'planned',maxModelCalls:16});
 await expect(screen.getByTestId('vela-submitted')).toHaveText('Submitted: Vela Intelligence');
});
test('Visual target action',async({agent,screen})=>{
 await agent.tap('显示 Tap count: 0 的计数按钮；点击一次会把计数增加到 1');
 await expect(screen.getByTestId('vela-counter')).toHaveText('Tap count: 1');
});
test('Structured observation and independent check',async({agent,screen})=>{
 const result=await agent.query('读取当前 Tap count 按钮显示的计数。不要点击或改变任何控件。',z.object({count:z.number().int()}));
 await expect(result.count).toBe(0);
 await agent.check('页面中计数按钮显示 Tap count: 0');
 await expect(screen.getByTestId('vela-counter')).toHaveText('Tap count: 0');
});
test('Negative visual expectation',async({agent})=>{
 await agent.check('页面中计数按钮显示 Tap count: 999');
});
`);
 const config=path.join(output,'vela.config.mjs');
 await writeFile(config,'export default '+JSON.stringify({testDir:tests,workers,retries:0,caseTimeoutMs:240000,setupTimeoutMs:150000,cleanupTimeoutMs:30000,reporters:['json','junit','html'],outputDir:path.join(output,'reports'),targets:targets.map(target=>({name:target.platform,project:{id:'intelligence-'+target.platform,name:'Intelligence '+target.platform,platform:target.platform,appId:'dev.vela.demo',caseMaxActions:24,model},device:{id:target.id,kind:target.kind}}))})+';\n');
 const collected=await collectFromConfig(config);
 const truth={'Registered action task':'passed','Planned form submission':'passed','Visual target action':'passed','Structured observation and independent check':'passed','Negative visual expectation':'failed'};
 assert.equal(collected.cases.length,Object.keys(truth).length);
 for(const test of collected.cases)assert.ok(Object.hasOwn(truth,test.title),'Ground truth must be declared before execution');
 const manifest={name:'Vela three-platform real-model Demo',sourceHash:collected.bundle.hash,cases:collected.cases.flatMap(test=>targets.map(target=>({id:test.id,target:target.platform,expected:truth[test.title]})))};
 await writeFile(path.join(output,'ground-truth.json'),JSON.stringify(manifest,null,2));await save();
 const result=await runConfig(service,config,{agentCache:'off'});
 await writeFile(path.join(output,'suite.json'),JSON.stringify(result,null,2));
 const toolCase=collected.cases.find(test=>test.title==='Registered action task');
 for(const entry of result.report.tests.filter(entry=>entry.id===toolCase.id))for(const attempt of entry.attempts){
  const events=await store.events(attempt.attemptId);
  assert.ok(events.some(event=>event.type==='agent_tool_completed'&&event.data.name==='submit_demo_form'),'Real model must execute the declared tool, not bypass it with raw actions');
 }
 evidence.evaluation=evaluateSuite(result.report,manifest);
 const reports=[...new Set(result.report.tests.flatMap(entry=>entry.attempts.map(attempt=>attempt.reportId).filter(Boolean)))];
 for(const reportId of reports){
  const exported=await service.call('report.export',{id:reportId,directory:path.join(output,'exports',reportId)});
  assert.equal((await verifyReportExport(exported.directory)).verified,true);
 }
 const state=await service.call('workspace.state');assert.equal(state.activeOperations.length,0);assert.equal(state.pendingCleanup.length,0);assert.equal(state.pendingRecovery.devices.length,0);assert.equal(state.pendingRecovery.proxies.length,0);
 assert.equal(await runtimeIdentity(),evidence.runtime,'The runtime changed during model evaluation');
 const summary=evidence.evaluation.summary;
 evidence.status=summary.correct===summary.total&&summary.falsePasses===0&&summary.abstentions===0?'passed':'failed';
 evidence.finishedAt=new Date().toISOString();await save();
 console.log(JSON.stringify({output,status:evidence.status,evaluation:evidence.evaluation},null,2));
 if(evidence.status!=='passed')process.exitCode=1;
}catch(error){evidence.status='failed';evidence.failure=error instanceof Error?error.message:String(error);await save();throw error;}
finally{await service.close();store.close();}
