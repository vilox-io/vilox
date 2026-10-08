import assert from 'node:assert/strict';
import test from 'node:test';
import {stripTypeScriptTypes} from 'node:module';
import {mkdtemp,readFile,writeFile,access,rm} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {collectFromConfig,reportJunit,reportHtml,reportMarkdown,collectDefinitions,executeDefinition,beforeEach,afterEach,compileInspectorCommand,defineFlow,expect,finalSuiteAttempts,inspectObservation,locate,renderInspectorTest,test as velaTest,writeReports,SuiteReportSchema,SuiteAttemptSchema} from '@vela/wright';
import type {Element} from '@vela/device/protocol';

await test('Code collection never runs test bodies; actions, assertions and teardown execute in source order',async()=>{
 const events:string[]=[];
 const definitions=await collectDefinitions(process.cwd(),async()=>{
   velaTest('live code',async({screen})=>{
     events.push('body');await expect(screen.getByText('Before')).toBeVisible();
     await screen.getByText('Next').tap();events.push('after tap');
     throw new Error('body failed');
   });
   beforeEach(async()=>{events.push('before');});
   afterEach(async()=>{events.push('after');});
 });
 assert.equal(events.length,0);assert.equal(definitions[0]!.testCase.mode,'code');
 await assert.rejects(executeDefinition(definitions[0]!,{signal:new AbortController().signal,deadline:Date.now()+10000,action:async()=>{events.push('tap completed');},check:async()=>{events.push('assert before');},observe:async()=>{throw new Error('unused');}}),/body failed/);
 assert.deepEqual(events,['before','body','assert before','tap completed','after tap','after']);
});

await test('Wright locator algebra scopes, filters, combines and selects deterministically',()=>{
 const elements:Element[]=[
  {id:'row-a',text:'Budget Result',description:'',resourceId:'row-a',className:'Row',role:'list',clickable:false,bounds:[0,0,100,50]},
  {id:'delete-a',parentId:'row-a',text:'Delete',description:'',resourceId:'delete',className:'Button',role:'button',clickable:true,bounds:[60,5,95,45]},
  {id:'row-b',text:'Draft',description:'',resourceId:'row-b',className:'Row',role:'list',clickable:false,bounds:[0,60,100,110]},
  {id:'delete-b',parentId:'row-b',text:'Delete',description:'',resourceId:'delete',className:'Button',role:'button',clickable:true,bounds:[60,65,95,105]},
 ];
 const locator={kind:'descendant' as const,ancestor:{kind:'filter' as const,locator:{role:'list'},hasText:'Budget'},locator:{kind:'and' as const,locators:[{role:'button'},{text:'Delete'}]}};assert.deepEqual(locate(elements,locator).map(element=>element.id),['delete-a']);
});

await test('Wright list collection scrolls one explicit container, deduplicates rows and proves coverage only with a complete end marker',async()=>{
 let page=0,result:any,actions=0;
 const observation=()=>{const labels=page===0?['One','Two']:page===1?['Two','Three']:['Three','Four'];const elements:Element[]=[{id:'list',text:'',description:'',resourceId:'list',className:'List',role:'list',clickable:false,scrollable:true,visible:true,enabled:true,bounds:[0,0,200,300]},...labels.map((text,index)=>({id:`row-${page}-${index}`,parentId:'list',text,description:'',resourceId:'row',className:'Cell',role:'listitem',clickable:true,visible:true,enabled:true,bounds:[0,index*100,200,(index+1)*100]} as Element)),...(page===2?[{id:'end',parentId:'list',text:'End',description:'',resourceId:'end',className:'Text',role:'text',clickable:false,visible:true,enabled:true,bounds:[0,220,100,260]} as Element]:[])];return{id:`obs-${page}`,deviceId:'device',appId:'dev.example',at:new Date().toISOString(),width:200,height:300,tree:'{}',treeComplete:true,treeScope:'app',elements};};
 const definitions=await collectDefinitions(process.cwd(),async()=>{velaTest('collect list',async({screen})=>{result=await screen.getByRole('listitem').collect({container:screen.getByTestId('list'),end:screen.getByTestId('end'),maxPages:5});});});
 await executeDefinition(definitions[0]!,{signal:new AbortController().signal,deadline:Date.now()+10000,observe:async()=>observation(),check:async()=>{},action:async(_title,action)=>{assert.equal(action.type,'scroll');actions++;page++;}});
 assert.deepEqual(result.items.map((item:any)=>item.text),['One','Two','Three','Four']);assert.equal(result.stopReason,'end_marker');assert.equal(result.coverageVerified,true);assert.equal(actions,2);

 page=0;actions=0;let repeated:any;const stuck=await collectDefinitions(process.cwd(),async()=>{velaTest('stuck list',async({screen})=>{repeated=await screen.getByRole('listitem').collect({container:screen.getByTestId('list'),maxPages:4});});});
 await executeDefinition(stuck[0]!,{signal:new AbortController().signal,deadline:Date.now()+10000,observe:async()=>({...observation(),id:`stuck-${actions}`}),check:async()=>{},action:async()=>{actions++;}});
 assert.equal(repeated.stopReason,'no_progress');assert.equal(repeated.coverageVerified,false);assert.equal(actions,1);
});

await test('Wright reporters emit versioned JSON, JUnit, HTML and Markdown',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-reporters-'));try{const report=SuiteReportSchema.parse({sourceHash:'a'.repeat(64),schemaVersion:'vela-suite-report-1',runner:{name:'vela',version:'1.0.0'},startedAt:new Date().toISOString(),finishedAt:new Date().toISOString(),status:'inconclusive',exitCode:2,tests:[],summary:{total:0,passed:0,failed:0,inconclusive:0}});const written=await writeReports(report,['json','junit','html','markdown'],root);assert.equal(written.length,4);assert.match(await readFile(path.join(root,'junit.xml'),'utf8'),/<testsuite/);}finally{await rm(root,{recursive:true,force:true});}
});

await test('report replay diagnostics distinguish a normal cache miss from drift and never invent model execution',async()=>{
 const source=stripTypeScriptTypes(await readFile(new URL('../../web/src/replay-diagnostic.ts',import.meta.url),'utf8'));
 const {replayDiagnostic}=await import('data:text/javascript;base64,'+Buffer.from(source).toString('base64'));
 const normal=replayDiagnostic({type:'agent_replay_miss',data:{reason:'no_record'}});
 assert.equal(normal.kind,'miss');assert.equal(normal.label,'无回放记录');assert.doesNotMatch(normal.summary,/指纹|重新调用|重新决策/);
 for(const reason of ['start_observation_changed','pre-action observation changed','post-action observation changed'])assert.equal(replayDiagnostic({type:reason==='start_observation_changed'?'agent_replay_miss':'agent_replay_stale',data:{reason}}).kind,'changed');
 assert.equal(replayDiagnostic({type:'agent_replay_miss',data:{reason:'environment_changed'}}).label,'环境变化');
 const unavailable=replayDiagnostic({type:'agent_replay_miss',data:{reason:'trace_record_missing'}});assert.match(unavailable.summary,/严格回放不会自动/);
 assert.equal(replayDiagnostic({type:'agent_replay_stale',data:{error:'Target rejected'}}).kind,'stale');
 assert.equal(replayDiagnostic({type:'observation',data:{reason:'no_record'}}),undefined);
});

await test('Suite summary selects the final attempt independently for every target',()=>{
 const base={platform:'android' as const,deviceId:'device',reportId:'report',attemptId:'attempt',status:'completed',cleanup:'complete',model:{calls:0,inputTokens:0,outputTokens:0,durationMs:0},checks:[],artifacts:[]};
 const attempts=[SuiteAttemptSchema.parse({...base,target:'android',verdict:'failed'}),SuiteAttemptSchema.parse({...base,target:'ios',platform:'ios',verdict:'passed'}),SuiteAttemptSchema.parse({...base,target:'android',verdict:'passed',attemptId:'retry'})];
 const final=finalSuiteAttempts([{attempts}]);assert.equal(final.length,2);assert.deepEqual(final.map(attempt=>[attempt.target,attempt.verdict]),[['android','passed'],['ios','passed']]);
});

await test('Inspector converts observation-scoped element IDs into stable VelaWright code',()=>{
 const element:Element={id:'node-19',text:'Submit',description:'',resourceId:'vela-submit',className:'Button',role:'button',clickable:true,visible:true,bounds:[10,20,110,70]};
 const observation:any={id:'obs-1',deviceId:'device-1',at:new Date().toISOString(),width:200,height:400,appId:'dev.vela.demo',tree:'{}',elements:[element]};
 const candidates=inspectObservation(observation);assert.equal(candidates[0]?.locatorCode,'screen.getByTestId("vela-submit")');
 const action=compileInspectorCommand({type:'tap',elementId:'node-19'},observation);assert.deepEqual(action.action,{type:'tap',observationId:'obs-1',elementId:'node-19'});
 const assertion=compileInspectorCommand({type:'expect_text',elementId:'node-19',text:'Submitted'},observation);
 const code=renderInspectorTest('Submit form',[action.code,assertion.code]);assert.match(code,/getByTestId\("vela-submit"\)\.tap/);assert.match(code,/toHaveText\("Submitted"\)/);assert.doesNotMatch(code,/node-19/);
});

const runtime=()=>({signal:new AbortController().signal,deadline:Date.now()+10000,action:async()=>{},check:async()=>{},observe:async()=>{throw new Error('unused');}});
await test('typed fixtures start by dependency and tear down in reverse order after failed hooks',async()=>{
 const events:string[]=[];
 const extended=velaTest.extend<{account:{name:string};resource:string}>({
   resource:{deps:['account'],setup:async({account},use)=>{events.push(`resource:${account.name}`);try{await use('resource');}finally{events.push('resource closed');}}},
   account:{deps:['vars'],setup:async({vars},use)=>{events.push('account');try{await use({name:vars.name!});}finally{events.push('account closed');}}},
 });
 const definitions=await collectDefinitions(process.cwd(),async()=>{
   extended.beforeEach(async({resource})=>{events.push(resource);throw new Error('hook failed');});
   extended.afterEach(async({account})=>{events.push(`after:${account.name}`);});
   extended('fixture flow',async()=>{events.push('body must not run');});
 });
 assert.deepEqual(events,[]);
 await assert.rejects(executeDefinition(definitions[0]!,runtime(),{name:'Alice'}),/hook failed/);
 assert.deepEqual(events,['account','resource:Alice','resource','after:Alice','resource closed','account closed']);
});
await test('fixture dependency graphs fail before setup and dependency declarations are enforced',async()=>{
 let started=false;
 const cyclic=velaTest.extend<{a:string;b:string}>({a:{deps:['b'],setup:async({},use)=>{started=true;await use('a');}},b:{deps:['a'],setup:async({},use)=>{await use('b');}}});
 const definitions=await collectDefinitions(process.cwd(),async()=>{cyclic('cycle',async()=>{});});
 await assert.rejects(executeDefinition(definitions[0]!,runtime()),/Cyclic fixture dependency/);assert.equal(started,false);
 const invalid=velaTest.extend<{a:string}>({a:{deps:[],setup:async({vars},use)=>{await use(vars.a!);}}});
 const missing=await collectDefinitions(process.cwd(),async()=>{invalid('undeclared',async()=>{});});
 await assert.rejects(executeDefinition(missing[0]!,runtime()),/undeclared dependency vars/);
});
await test('fixture cleanup completes on cancellation and hangs are reported within the cleanup budget',async()=>{
 const events:string[]=[],controller=new AbortController();let entered!:()=>void;
 const ready=new Promise<void>(resolve=>{entered=resolve;});
 const extended=velaTest.extend<{resource:string}>({resource:{deps:[],setup:async({},use)=>{try{await use('ready');}finally{events.push('closed');}}}});
 const definitions=await collectDefinitions(process.cwd(),async()=>{extended('cancel fixture',async()=>{entered();await new Promise(()=>{});});});
 const result=executeDefinition(definitions[0]!,{...runtime(),signal:controller.signal},{},100);
 await ready;controller.abort(new Error('cancel requested'));await assert.rejects(result,/cancel requested/);assert.deepEqual(events,['closed']);
 const hung=velaTest.extend<{resource:string}>({resource:{deps:[],setup:async({},use)=>{await use('ready');await new Promise(()=>{});}}});
 const stuck=await collectDefinitions(process.cwd(),async()=>{hung('hung cleanup',async()=>{});});
 await assert.rejects(executeDefinition(stuck[0]!,runtime(),{},30),(error:any)=>error.cleanup==='failed'&&/teardown deadline/.test(error.message));
});

await test('cancellation drains admitted device work before releasing a fixture resource',async()=>{
 let entered!:()=>void,finish!:()=>void;const started=new Promise<void>(resolve=>{entered=resolve;}),inFlight=new Promise<void>(resolve=>{finish=resolve;}),controller=new AbortController(),events:string[]=[];
 const extended=velaTest.extend<{resource:string}>({resource:{deps:[],setup:async({},use)=>{try{await use('resource');}finally{events.push('cleanup');}}}});
 const definitions=await collectDefinitions(process.cwd(),async()=>{extended('drain',async({device})=>{await device.back();});});
 const executing=executeDefinition(definitions[0]!,{...runtime(),signal:controller.signal,action:async()=>{entered();await inFlight;events.push('native finished');}});
 await started;controller.abort(new Error('cancel'));await new Promise(resolve=>setImmediate(resolve));assert.deepEqual(events,[]);
 finish();await assert.rejects(executing,/cancel/);assert.deepEqual(events,['native finished','cleanup']);
});

await test('all report adapters agree on final retry outcomes and retain the failed attempt history',()=>{
 const now=new Date().toISOString(),base={target:'android',platform:'android',deviceId:'d',status:'completed',cleanup:'complete',codeCleanup:'complete',model:{calls:0,inputTokens:0,outputTokens:0,durationMs:0},checks:[],artifacts:[]};
 const report=SuiteReportSchema.parse({sourceHash:'a'.repeat(64),schemaVersion:'vela-suite-report-1',runner:{name:'vela',version:'1.0.0'},startedAt:now,finishedAt:now,status:'passed',exitCode:0,summary:{total:1,passed:1,failed:0,inconclusive:0},tests:[{id:'retry',title:'Retry <case>',titlePath:['Retry'],tags:[],attempts:[{...base,verdict:'failed',error:'first assertion <failed>'},{...base,verdict:'passed'}]}]});
 const xml=reportJunit(report);assert.match(xml,/tests="1" failures="0" errors="0"/);assert.doesNotMatch(xml,/<failure /);assert.match(xml,/flaky&quot;:true/);assert.match(xml,/first assertion &lt;failed&gt;/);
 assert.match(reportHtml(report),/passed \(flaky\)/);assert.match(reportMarkdown(report),/passed \(flaky\)/);
});

await test('frozen code bundles reject imported helper changes before evaluating the changed module',async()=>{
 const {pathToFileURL}=await import('node:url'),{CodeWorker}=await import(process.cwd()+'/packages/wright/dist/authoring/worker-client.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-bundle-'));
 try{
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,config=root+'/vela.config.mjs';
  await writeFile(config,`export default {testDir:'.',reporters:[],targets:[{name:'local',project:{id:'local',name:'Local',platform:'android',appId:'dev.example'}}]};`);
  await writeFile(root+'/helper.mjs',`export const label='original';`);
  await writeFile(root+'/sample.vela.mjs',`import {test,expect} from ${JSON.stringify(api)};import {label} from './helper.mjs';test('source',async({screen})=>{await expect(screen.getByText(label)).toBeVisible();});`);
  const collected=await collectFromConfig(config),testCase=collected.cases[0]!;
  await writeFile(root+'/helper.mjs',`import {writeFile} from 'node:fs/promises';await writeFile(${JSON.stringify(root+'/evaluated')},'unsafe');export const label='changed';`);
  const worker=new CodeWorker({bundle:collected.bundle,config,selection:{}});try{await assert.rejects(worker.execute(testCase.id,testCase.codeHash,runtime(),true),/bundle input changed/);}finally{await worker.close();}
  await assert.rejects(access(root+'/evaluated'));
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('declared lazy modules can load from a frozen bundle while undeclared modules are rejected',async()=>{
 const {pathToFileURL}=await import('node:url'),{CodeWorker}=await import(process.cwd()+'/packages/wright/dist/authoring/worker-client.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-lazy-bundle-'));
 try{
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,config=root+'/vela.config.mjs';
  const configuration={testDir:'.',inputs:['lazy.mjs'],reporters:[],targets:[{name:'local',project:{id:'local',name:'Local',platform:'android',appId:'dev.example'}}]};
  await writeFile(config,'export default '+JSON.stringify(configuration));await writeFile(root+'/lazy.mjs',`export const label='lazy';`);
  await writeFile(root+'/sample.vela.mjs',`import {test,expect} from ${JSON.stringify(api)};test('lazy',async({screen})=>{const {label}=await import('./lazy.mjs');await expect(screen.getByText(label)).toBeVisible();});`);
  let collected=await collectFromConfig(config),selected=collected.cases[0]!;const seen:unknown[]=[];
  const execute=async()=>{const worker=new CodeWorker({bundle:collected.bundle,config,selection:{}});try{await worker.execute(selected.id,selected.codeHash,{...runtime(),check:async(check:any)=>{seen.push(check.elementSelector);}},true);}finally{await worker.close();}};
  await execute();assert.deepEqual(seen,[{text:'lazy'}]);
  await writeFile(config,'export default '+JSON.stringify({...configuration,inputs:[]}));collected=await collectFromConfig(config);selected=collected.cases[0]!;
  await assert.rejects(execute(),/outside the frozen test bundle/);
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('MCP sends screenshot content as an image and makes projection loss explicit',async()=>{
 const {mcpResult}=await import('../mcp-output.js');const pixel=Buffer.from('png-fixture').toString('base64');
 const observed:any={id:'obs',deviceId:'d',appId:'app',at:new Date().toISOString(),width:100,height:100,tree:'large duplicated raw tree',treeComplete:true,screenshot:pixel,elements:[]};
 const result=mcpResult({observation:observed});assert.equal(result.content.length,2);assert.equal(result.content[1]!.type,'image');assert.equal((result.content[1] as any).data,pixel);assert.equal((result.content[0] as any).text.includes(pixel),false);assert.equal((result.structuredContent as any).observation.tree,undefined);assert.equal((result.structuredContent as any).observation.image.contentIndex,1);
 const jpeg=Buffer.from('jpeg-frame').toString('base64'),screen=mcpResult({frame:{id:'screen_1',deviceId:'device',width:20,height:40,mimeType:'image/jpeg',screenshot:jpeg}});assert.equal((screen.content[1] as any).mimeType,'image/jpeg');assert.equal((screen.content[0] as any).text.includes(jpeg),false);
});

await test('lazy fixtures start only when selected, include dependencies, and refuse undeclared use',async()=>{
 const events:string[]=[],extended=velaTest.extend<{account:string;unused:string;resource:string}>({account:{auto:false,deps:[],setup:async({},use)=>{events.push('account');await use('A');events.push('account closed');}},resource:{auto:false,deps:['account'],setup:async({account},use)=>{events.push('resource');await use(account);events.push('resource closed');}},unused:{auto:false,deps:[],setup:async()=>{throw Error('must not start');}}});
 const definitions=await collectDefinitions(process.cwd(),async()=>{extended('uses one resource',{fixtures:['resource']},async({resource})=>{assert.equal(resource,'A');});extended('no resources',async()=>{});extended('unselected',async({account})=>{void account;});});
 await executeDefinition(definitions[0]!,runtime());assert.deepEqual(events,['account','resource','resource closed','account closed']);events.length=0;
 await executeDefinition(definitions[1]!,runtime());assert.deepEqual(events,[]);
 await assert.rejects(executeDefinition(definitions[2]!,runtime()),/lazy/);
});

await test('worker fixtures cannot capture test-scoped device resources',async()=>{
 const extended=velaTest.extend<{shared:string}>({shared:{scope:'worker',deps:['device'],setup:async({},use)=>{await use('forbidden');}}});
 const definitions=await collectDefinitions(process.cwd(),async()=>{extended('invalid scope',async()=>{});});
 await assert.rejects(executeDefinition(definitions[0]!,runtime()),/cannot depend on test-scoped device/);
});

await test('task evaluation uses declared ground truth, counts false passes and excludes abstentions from success',async()=>{
 const {evaluateSuite}=await import('@vela/wright'),now=new Date().toISOString(),base={target:'android',platform:'android',deviceId:'d',status:'completed',cleanup:'complete',model:{calls:1,inputTokens:10,outputTokens:5,durationMs:1},checks:[],artifacts:[]};
 const report={sourceHash:'d'.repeat(64),schemaVersion:'vela-suite-report-1',runner:{name:'vela',version:'1.0.0'},startedAt:now,finishedAt:now,status:'inconclusive',exitCode:2,summary:{total:3,passed:2,failed:0,inconclusive:1},tests:[{id:'good',title:'Good',titlePath:['Good'],tags:[],attempts:[{...base,verdict:'passed',durationMs:10}]},{id:'wrong',title:'Wrong',titlePath:['Wrong'],tags:[],attempts:[{...base,verdict:'passed',durationMs:30}]},{id:'unknown',title:'Unknown',titlePath:['Unknown'],tags:[],attempts:[{...base,verdict:'inconclusive',durationMs:20}]}]};
 const manifest={name:'Ground truth',sourceHash:report.sourceHash,cases:[{id:'good',target:'android',expected:'passed'},{id:'wrong',target:'android',expected:'failed'},{id:'unknown',target:'android',expected:'passed'}]};
 const result=evaluateSuite(report,manifest);assert.equal(result.summary.correct,1);assert.equal(result.summary.falsePassRate,1);assert.equal(result.summary.abstentions,1);assert.equal(result.performance.modelCalls,3);assert.equal(result.performance.p50CaseMs,20);assert.equal(result.performance.estimatedCostUsd,null);
 assert.throws(()=>evaluateSuite(report,{...manifest,sourceHash:'e'.repeat(64)}),/source bundle/);assert.throws(()=>evaluateSuite(report,{...manifest,cases:manifest.cases.slice(1)}),/coverage/);
});
