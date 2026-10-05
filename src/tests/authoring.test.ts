import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,readFile,rm} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {collectDefinitions,executeDefinition,beforeEach,afterEach,compileInspectorCommand,defineFlow,expect,finalSuiteAttempts,inspectObservation,locate,renderInspectorTest,test as velaTest,writeReports,SuiteReportSchema,SuiteAttemptSchema} from '@vela/wright';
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

await test('Wright reporters emit versioned JSON, JUnit, HTML and Markdown',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-reporters-'));try{const report=SuiteReportSchema.parse({schemaVersion:'vela-suite-report-1',runner:{name:'vela',version:'1.0.0'},startedAt:new Date().toISOString(),finishedAt:new Date().toISOString(),status:'passed',exitCode:0,tests:[],summary:{total:0,passed:0,failed:0,inconclusive:0}});const written=await writeReports(report,['json','junit','html','markdown'],root);assert.equal(written.length,4);assert.match(await readFile(path.join(root,'junit.xml'),'utf8'),/<testsuite/);}finally{await rm(root,{recursive:true,force:true});}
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
