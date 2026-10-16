import assert from 'node:assert/strict';
import test from 'node:test';
import {stripTypeScriptTypes} from 'node:module';
import {mkdtemp,readFile,writeFile,access,rm,cp,unlink,mkdir,realpath} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {collectFromConfig,reportJunit,reportHtml,reportMarkdown,collectDefinitions,executeDefinition,beforeEach,afterEach,compileInspectorCommand,defineFlow,expect,finalSuiteAttempts,inspectObservation,locate,renderInspectorTest,test as viloxTest,writeReports,SuiteReportSchema,SuiteAttemptSchema,RunCoordinator,WrightCorePolicy,ProjectSchema,RunSpecSchema,TestPlanSchema} from '@vilox/wright';
import type {Element,Observation} from '@vilox/device/protocol';

await test('Code collection never runs test bodies; actions, assertions and teardown execute in source order',async()=>{
 const events:string[]=[];
 const definitions=await collectDefinitions(process.cwd(),async()=>{
   viloxTest('live code',async({screen})=>{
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

function listPage(labels:string[],boundaries:{start?:boolean;end?:boolean}={}):Observation{
 const marker=(id:string,y:number):Element=>({id,parentId:'list',text:id,description:'',resourceId:id,className:'Text',role:'text',clickable:false,visible:true,enabled:true,bounds:[0,y,100,y+30]});
 return{id:'page',deviceId:'device',appId:'dev.example',at:new Date().toISOString(),width:200,height:300,tree:'{}',treeComplete:true,treeScope:'app',elements:[
  {id:'list',text:'',description:'',resourceId:'list',className:'List',role:'list',clickable:false,scrollable:true,visible:true,enabled:true,bounds:[0,0,200,300]},
  ...labels.map((text,index)=>({id:`row-${index}`,parentId:'list',text,description:'',resourceId:'row',className:'Cell',role:'listitem',clickable:true,visible:true,enabled:true,bounds:[0,60+index*100,200,140+index*100]} as Element)),
  ...(boundaries.start?[marker('start',0)]:[]),...(boundaries.end?[marker('end',260)]:[]),
 ]};
}
async function collectListPages(observations:Observation[],options:{start?:boolean;end?:boolean;direction?:'up'|'down'|'left'|'right';maxPages?:number;key?:(item:any)=>string;onScroll?:()=>void}={}){
 let page=0,reads=0,result:any;
 const definitions=await collectDefinitions(process.cwd(),async()=>{viloxTest('collect native list',async({screen})=>{
  result=await screen.getByRole('listitem').collect({container:screen.getByTestId('list'),start:options.start===false?undefined:screen.getByTestId('start'),end:options.end===false?undefined:screen.getByTestId('end'),direction:options.direction,maxPages:options.maxPages??6,key:options.key});
 });});
 await executeDefinition(definitions[0]!,{signal:new AbortController().signal,deadline:Date.now()+10000,observe:async()=>({...structuredClone(observations[Math.min(page,observations.length-1)]!),id:`page-${reads++}`}),check:async()=>{},action:async(_title,action)=>{assert.equal(action.type,'scroll');options.onScroll?.();page++;}});
 return{result,scrolls:page};
}

await test('Wright list collection verifies a scoped start-to-end range through moving ordered overlap',async()=>{
 const {result,scrolls}=await collectListPages([listPage(['One','Two'],{start:true}),listPage(['Two','Three']),listPage(['Three','Four'],{end:true})]);
 assert.deepEqual(result.items.map((item:any)=>item.text),['One','Two','Three','Four']);assert.equal(result.stopReason,'end_marker');assert.equal(result.coverageVerified,true);assert.equal(result.startMarkerSeen,true);assert.equal(scrolls,2);
 assert.deepEqual(result.pages.map((page:any)=>[page.newItems,page.overlapItems,page.progress]),[[2,0,'initial'],[1,1,'verified'],[1,1,'verified']]);
 const reverse=[listPage(['Two','One'],{start:true}),listPage(['Three','Two'],{end:true})];reverse[0]!.elements.find(element=>element.id==='start')!.bounds=[0,260,100,290];reverse[1]!.elements.find(element=>element.id==='end')!.bounds=[0,0,100,30];
 assert.equal((await collectListPages(reverse,{direction:'down'})).result.coverageVerified,true);
});

await test('Wright list collection rejects missing, ambiguous or non-scrollable containers before accepting an end marker',async()=>{
 let scrolls=0;
 for(const state of ['missing','ambiguous','not_scrollable'] as const){
  const observed=listPage(['One'],{start:true,end:true});
  if(state==='missing')observed.elements=observed.elements.filter(element=>element.id!=='list');
  else if(state==='ambiguous')observed.elements.push({...observed.elements[0]!,id:'other-list'});
  else observed.elements[0]!.scrollable=false;
  await assert.rejects(collectListPages([observed],{onScroll:()=>{scrolls++;}}),/requires (one explicit|a visible platform-confirmed) scroll container/);
 }
 assert.equal(scrolls,0);
});

await test('Wright list collection excludes unrelated panes and nested scroll surfaces from rows and boundaries',async()=>{
 const observed=listPage(['One','Two'],{start:true});observed.width=400;observed.elements[0]!.bounds=[0,0,400,300];
 observed.elements.push(
  {id:'other-pane',text:'',description:'',resourceId:'pane',className:'List',scrollable:true,clickable:false,visible:true,bounds:[200,0,400,300]},
  {id:'foreign-row',parentId:'other-pane',text:'Foreign',description:'',resourceId:'row',className:'Cell',role:'listitem',clickable:false,visible:true,bounds:[220,60,380,140]},
  {id:'foreign-end',parentId:'other-pane',text:'End',description:'',resourceId:'end',className:'Text',clickable:false,visible:true,bounds:[220,260,380,290]},
  {id:'nested',parentId:'list',text:'',description:'',resourceId:'nested',className:'List',scrollable:true,clickable:false,visible:true,bounds:[200,0,400,250]},
  {id:'nested-row',parentId:'nested',text:'Nested',description:'',resourceId:'row',className:'Cell',role:'listitem',clickable:false,visible:true,bounds:[220,60,380,140]},
  {id:'nested-end',parentId:'nested',text:'End',description:'',resourceId:'end',className:'Text',clickable:false,visible:true,bounds:[220,210,380,240]},
 );
 const {result}=await collectListPages([observed],{maxPages:1});
 assert.deepEqual(result.items.map((item:any)=>item.text),['One','Two']);assert.equal(result.endMarkerSeen,false);assert.equal(result.coverageVerified,false);
});

await test('Wright list collection retains useful rows but rejects end-only and skipped-page completeness',async()=>{
 const endOnly=await collectListPages([listPage(['Three','Four'],{end:true})],{start:false});assert.equal(endOnly.result.endMarkerSeen,true);assert.equal(endOnly.result.coverageVerified,false);
 const gap=await collectListPages([listPage(['One','Two'],{start:true}),listPage(['Four','Five'],{end:true})]);
 assert.deepEqual(gap.result.items.map((item:any)=>item.text),['One','Two','Four','Five']);assert.equal(gap.result.stopReason,'end_marker');assert.equal(gap.result.endMarkerSeen,true);assert.equal(gap.result.coverageVerified,false);
 assert.match(gap.result.limitations.join(' '),/skipped or changing rows/);
 const reordered=listPage(['Two','One'],{end:true});reordered.elements.find(element=>element.text==='Two')!.bounds=[0,10,200,90];
 assert.equal((await collectListPages([listPage(['One','Two'],{start:true}),reordered])).result.coverageVerified,false);
});

await test('Wright list collection preserves partial rows when native capture or its context changes',async()=>{
 const initial=listPage(['One','Two'],{start:true}),partial=listPage(['Two','Three'],{end:true});partial.treeComplete=false;
 const incomplete=await collectListPages([initial,partial]);assert.equal(incomplete.result.stopReason,'incomplete_tree');assert.equal(incomplete.result.coverageVerified,false);assert.deepEqual(incomplete.result.items.map((item:any)=>item.text),['One','Two','Three']);assert.equal(incomplete.scrolls,1);
 for(const mutation of [(page:Observation)=>{page.rotation=90;},(page:Observation)=>{page.treeScope='different-window';},(page:Observation)=>{page.treeSource='different-collector';},(page:Observation)=>{page.elements[0]!.windowId=2;}]){
  const changed=listPage(['Two','Three'],{end:true});mutation(changed);
  const result=await collectListPages([initial,changed]);assert.equal(result.result.stopReason,'context_changed');assert.equal(result.result.coverageVerified,false);assert.deepEqual(result.result.items.map((item:any)=>item.text),['One','Two']);assert.equal(result.scrolls,1);
 }
 const malformed=listPage(['One','Two'],{start:true,end:true});malformed.elements[1]!.parentId='absent-parent';
 const invalid=await collectListPages([malformed]);assert.equal(invalid.result.stopReason,'incomplete_tree');assert.equal(invalid.result.coverageVerified,false);assert.equal(invalid.scrolls,0);
});

await test('Wright list collection never treats repeated pages or unreadable and collapsed rows as complete',async()=>{
 const initial=listPage(['One','Two'],{start:true}),stuck=await collectListPages([initial,initial],{end:false});
 assert.equal(stuck.result.stopReason,'no_progress');assert.equal(stuck.result.coverageVerified,false);assert.equal(stuck.scrolls,1);assert.deepEqual(stuck.result.items.map((item:any)=>item.text),['One','Two']);
 const duplicate=await collectListPages([listPage(['Same','Same'],{start:true,end:true})]);assert.equal(duplicate.result.coverageVerified,false);assert.equal(duplicate.result.items.length,1);assert.match(duplicate.result.limitations.join(' '),/multiplicity/);
 const protectedPage=listPage(['One','Secret'],{start:true,end:true});protectedPage.elements[2]!.textAvailable=false;
 const protectedResult=await collectListPages([protectedPage]);assert.equal(protectedResult.result.coverageVerified,false);assert.deepEqual(protectedResult.result.items.map((item:any)=>item.text),['One']);
 const hidden=listPage(['One','Hidden'],{start:true,end:true});hidden.elements[2]!.visible=false;
 assert.deepEqual((await collectListPages([hidden])).result.items.map((item:any)=>item.text),['One']);
});

await test('Wright list collection detects mutable row identities and invalid or ambiguous range boundaries',async()=>{
 const initial=listPage(['One','Two'],{start:true}),changed=listPage(['Updated Two','Three'],{end:true});
 initial.elements[1]!.resourceId='one';initial.elements[2]!.resourceId='two';changed.elements[1]!.resourceId='two';changed.elements[2]!.resourceId='three';
 const mutable=await collectListPages([initial,changed],{key:item=>item.resourceId});assert.equal(mutable.result.stopReason,'context_changed');assert.equal(mutable.result.coverageVerified,false);assert.deepEqual(mutable.result.items.map((item:any)=>item.text),['One','Two','Three']);
 const earlyEnd=listPage(['One','Two'],{start:true,end:true});earlyEnd.elements.find(element=>element.id==='end')!.bounds=[100,0,200,30];
 assert.equal((await collectListPages([earlyEnd])).result.coverageVerified,false);
 const ambiguous=listPage(['One'],{start:true,end:true});ambiguous.elements.push({...ambiguous.elements.find(element=>element.id==='end')!,id:'second-end',bounds:[100,260,200,290]});
 await assert.rejects(collectListPages([ambiguous]),/end marker is ambiguous within the scroll container/);
});

await test('Wright reporters emit versioned JSON, JUnit, HTML and Markdown',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-reporters-'));try{const report=SuiteReportSchema.parse({sourceHash:'a'.repeat(64),schemaVersion:'vilox-suite-report-1',runner:{name:'vilox',version:'1.0.0'},startedAt:new Date().toISOString(),finishedAt:new Date().toISOString(),status:'inconclusive',exitCode:2,tests:[],summary:{total:0,passed:0,failed:0,inconclusive:0}});const written=await writeReports(report,['json','junit','html','markdown'],root);assert.equal(written.length,4);assert.match(await readFile(path.join(root,'junit.xml'),'utf8'),/<testsuite/);}finally{await rm(root,{recursive:true,force:true});}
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

await test('Inspector converts observation-scoped element IDs into stable ViloxWright code',()=>{
 const element:Element={id:'node-19',text:'Submit',description:'',resourceId:'vilox-submit',className:'Button',role:'button',clickable:true,visible:true,bounds:[10,20,110,70]};
 const observation:any={id:'obs-1',deviceId:'device-1',at:new Date().toISOString(),width:200,height:400,appId:'dev.vilox.demo',tree:'{}',elements:[element]};
 const candidates=inspectObservation(observation);assert.equal(candidates[0]?.locatorCode,'screen.getByTestId("vilox-submit")');
 const action=compileInspectorCommand({type:'tap',elementId:'node-19'},observation);assert.deepEqual(action.action,{type:'tap',observationId:'obs-1',elementId:'node-19'});
 const assertion=compileInspectorCommand({type:'expect_text',elementId:'node-19',text:'Submitted'},observation);
 const code=renderInspectorTest('Submit form',[action.code,assertion.code]);assert.match(code,/getByTestId\("vilox-submit"\)\.tap/);assert.match(code,/toHaveText\("Submitted"\)/);assert.doesNotMatch(code,/node-19/);
});

const runtime=()=>({signal:new AbortController().signal,deadline:Date.now()+10000,action:async()=>{},check:async()=>{},observe:async()=>{throw new Error('unused');}});
await test('typed fixtures start by dependency and tear down in reverse order after failed hooks',async()=>{
 const events:string[]=[];
 const extended=viloxTest.extend<{account:{name:string};resource:string}>({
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
 const cyclic=viloxTest.extend<{a:string;b:string}>({a:{deps:['b'],setup:async({},use)=>{started=true;await use('a');}},b:{deps:['a'],setup:async({},use)=>{await use('b');}}});
 const definitions=await collectDefinitions(process.cwd(),async()=>{cyclic('cycle',async()=>{});});
 await assert.rejects(executeDefinition(definitions[0]!,runtime()),/Cyclic fixture dependency/);assert.equal(started,false);
 const invalid=viloxTest.extend<{a:string}>({a:{deps:[],setup:async({vars},use)=>{await use(vars.a!);}}});
 const missing=await collectDefinitions(process.cwd(),async()=>{invalid('undeclared',async()=>{});});
 await assert.rejects(executeDefinition(missing[0]!,runtime()),/undeclared dependency vars/);
});
await test('fixture cleanup completes on cancellation and hangs are reported within the cleanup budget',async()=>{
 const events:string[]=[],controller=new AbortController();let entered!:()=>void;
 const ready=new Promise<void>(resolve=>{entered=resolve;});
 const extended=viloxTest.extend<{resource:string}>({resource:{deps:[],setup:async({},use)=>{try{await use('ready');}finally{events.push('closed');}}}});
 const definitions=await collectDefinitions(process.cwd(),async()=>{extended('cancel fixture',async({signal})=>{entered();await new Promise<void>((_resolve,reject)=>{const cancelled=()=>reject(signal.reason);if(signal.aborted)cancelled();else signal.addEventListener('abort',cancelled,{once:true});});});});
 const result=executeDefinition(definitions[0]!,{...runtime(),signal:controller.signal},{},100);
 await ready;controller.abort(new Error('cancel requested'));await assert.rejects(result,/cancel requested/);assert.deepEqual(events,['closed']);
 const hung=viloxTest.extend<{resource:string}>({resource:{deps:[],setup:async({},use)=>{await use('ready');await new Promise(()=>{});}}});
 const stuck=await collectDefinitions(process.cwd(),async()=>{hung('hung cleanup',async()=>{});});
 await assert.rejects(executeDefinition(stuck[0]!,runtime(),{},30),(error:any)=>error.cleanup==='unknown'&&/teardown deadline/.test(error.message));
});

await test('cancellation drains admitted device work before releasing a fixture resource',async()=>{
 let entered!:()=>void,finish!:()=>void;const started=new Promise<void>(resolve=>{entered=resolve;}),inFlight=new Promise<void>(resolve=>{finish=resolve;}),controller=new AbortController(),events:string[]=[];
 const extended=viloxTest.extend<{resource:string}>({resource:{deps:[],setup:async({},use)=>{try{await use('resource');}finally{events.push('cleanup');}}}});
 const definitions=await collectDefinitions(process.cwd(),async()=>{extended('drain',async({device})=>{await device.back();});});
 const executing=executeDefinition(definitions[0]!,{...runtime(),signal:controller.signal,action:async()=>{entered();await inFlight;events.push('native finished');}});
 await started;controller.abort(new Error('cancel'));await new Promise(resolve=>setImmediate(resolve));assert.deepEqual(events,[]);
 finish();await assert.rejects(executing,/cancel/);assert.deepEqual(events,['native finished','cleanup']);
});

async function runAuthoredContract(definition:Awaited<ReturnType<typeof collectDefinitions>>[number]){
 const {Store}=await import('../store.js'),root=await mkdtemp(path.join(os.tmpdir(),'vilox-authored-contract-')),store=new Store(root);await store.init();
 const now=new Date().toISOString(),device={id:'contract-device',platform:'android' as const,name:'Contract simulation',kind:'physical' as const,status:'device'},project=ProjectSchema.parse({id:'contract',name:'Contract',platform:'android',appId:'dev.example',updatedAt:now});let reads=0;
 const driver={device,launch:async()=>({mode:'restarted' as const}),act:async()=>{},close:async()=>{},observe:async()=>({id:`obs-${++reads}`,deviceId:device.id,at:new Date().toISOString(),appId:project.appId,width:200,height:300,tree:'{}',treeComplete:true,elements:[]})};
 const testCase={...definition.testCase,codeHash:'a'.repeat(64)},plan=TestPlanSchema.parse({id:'plan-contract',requestId:'request-contract',projectId:project.id,project:{appId:project.appId,platform:'android'},title:'Contract',sourceHash:'a'.repeat(64),createdAt:now,cases:[testCase]}),spec=RunSpecSchema.parse({id:'run-contract',projectId:project.id,planId:plan.id,caseIds:[testCase.id],deviceId:device.id,appId:project.appId,platform:'android',captureVideo:false,captureNetwork:false,restartApp:true,createdAt:now});
 try{
  const report=await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:{list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{}} as any,executeCode:async(_testCase,ports)=>executeDefinition(definition,ports)}).run(spec,project,plan);
  return{report,events:await store.events(report.attemptId)};
 }finally{store.close();await rm(root,{recursive:true,force:true});}
}

await test('named steps and dynamically admitted child steps cannot report success before failure settles',async()=>{
 for(const nested of [false,true]){
  const definitions=await collectDefinitions(process.cwd(),async()=>{viloxTest('owned named step',async()=>{
   await expect(1).toBe(1);
   const fail=async()=>{await new Promise(resolve=>setTimeout(resolve,10));await expect(1).toBe(2);};
   void viloxTest.step('outer',nested?async()=>{void viloxTest.step('child',fail).catch(()=>{});}:fail).catch(()=>{});
  });});
  const {report,events}=await runAuthoredContract(definitions[0]!);
  assert.equal(report.verdict,'failed');assert.equal(report.caseResults[0]!.codeCleanup,'complete');assert.ok(report.caseResults[0]!.checks.some(check=>check.verdict==='failed'));
  const steps=events.filter(event=>event.type==='test_step').map(event=>event.data as {id:string;phase:string});
  for(const started of steps.filter(step=>step.phase==='started'))assert.ok(steps.some(step=>step.id===started.id&&['completed','failed'].includes(step.phase)),'Every admitted named step has terminal evidence before success is possible');
 }
});

await test('afterEach native work and detached teardown steps settle before fixture resources release',async()=>{
 for(const detached of [false,true]){
  const events:string[]=[];let finish!:()=>void,entered!:()=>void;const native=new Promise<void>(resolve=>{finish=resolve;}),admitted=new Promise<void>(resolve=>{entered=resolve;});
  const extended=viloxTest.extend<{resource:string}>({resource:{deps:[],setup:async({},use)=>{try{await use('resource');}finally{events.push('fixture released');}}}});
  const definitions=await collectDefinitions(process.cwd(),async()=>{
   extended.afterEach(async({device})=>{const action=async()=>{await device.back();events.push('hook finished');};if(detached)void viloxTest.step('teardown native input',action).catch(()=>{});else await action();});
   extended('cleanup ownership',async()=>{});
  });
  const executing=executeDefinition(definitions[0]!,{...runtime(),event:async()=>{},action:async()=>{events.push('native admitted');entered();await native;events.push('native settled');}}, {},100);
  await admitted;assert.deepEqual(events,['native admitted']);finish();await executing;assert.deepEqual(events,['native admitted','native settled','hook finished','fixture released']);
 }
});

await test('unsettled afterEach and dependent fixture teardown fence prerequisites instead of releasing them on timeout',async()=>{
 for(const phase of ['hook','fixture'] as const){
  const events:string[]=[];let finish!:()=>void;const native=new Promise<void>(resolve=>{finish=resolve;});
  const extended=viloxTest.extend<{base:string;dependent:string}>({
   base:{deps:[],setup:async({},use)=>{try{await use('base');}finally{events.push('base released');}}},
   dependent:{deps:['base','device'],setup:async({device},use)=>{try{await use('dependent');}finally{if(phase==='fixture'){await device.back();events.push('dependent settled');}}}},
  });
  const definitions=await collectDefinitions(process.cwd(),async()=>{if(phase==='hook')extended.afterEach(async({device})=>{await device.back();events.push('hook settled');});extended('fenced cleanup',async()=>{});});
  await assert.rejects(executeDefinition(definitions[0]!,{...runtime(),action:async()=>{events.push('native admitted');await native;events.push('native settled');}}, {},30),(error:any)=>error.cleanup==='unknown');
  assert.deepEqual(events,['native admitted'],'A cleanup deadline cannot release a prerequisite still used by admitted work');
  finish();await new Promise(resolve=>setImmediate(resolve));assert.equal(events.includes('base released'),false,'Unknown cleanup stays fenced until the owning execution boundary is terminated');
 }
});

await test('settled fixture failure still releases prerequisites and independent resources in dependency order',async()=>{
 const events:string[]=[];
 const extended=viloxTest.extend<{independent:string;base:string;dependent:string}>({
  independent:{deps:[],setup:async({},use)=>{try{await use('independent');}finally{events.push('independent released');}}},
  base:{deps:[],setup:async({},use)=>{try{await use('base');}finally{events.push('base released');}}},
  dependent:{deps:['base'],setup:async({},use)=>{await use('dependent');events.push('dependent failed');throw new Error('settled cleanup failure');}},
 });
 const definitions=await collectDefinitions(process.cwd(),async()=>{extended('settled cleanup',async()=>{});});
 await assert.rejects(executeDefinition(definitions[0]!,runtime()),(error:any)=>error.cleanup==='failed'&&/settled cleanup failure/.test(error.message));
 assert.deepEqual(events,['dependent failed','base released','independent released']);
});

await test('isolated worker preserves unknown cleanup and fences suite and worker prerequisites',async()=>{
 const {pathToFileURL}=await import('node:url'),{CodeWorker}=await import(process.cwd()+'/packages/wright/dist/authoring/worker-client.js'),root=await mkdtemp(path.join(os.tmpdir(),'vilox-worker-fence-'));let finish!:()=>void;const native=new Promise<void>(resolve=>{finish=resolve;});
 try{
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,config=root+'/vilox.config.mjs',workerMarker=root+'/worker-released',suiteMarker=root+'/suite-released';
  await writeFile(config,"export default {testDir:'.',reporters:[],teardownTimeoutMs:100,targets:[{name:'local',project:{id:'local',name:'Local',platform:'android',appId:'dev.example'}}]};");
  await writeFile(root+'/fenced.vilox.mjs',`import {test} from ${JSON.stringify(api)};import {writeFile} from 'node:fs/promises';const extended=test.extend({base:{scope:'worker',deps:[],setup:async({},use)=>{try{await use('base');}finally{await writeFile(${JSON.stringify(workerMarker)},'released');}}},suite:{scope:'suite',deps:['base'],setup:async({},use)=>{try{await use('suite');}finally{await writeFile(${JSON.stringify(suiteMarker)},'released');}}},local:{deps:['suite','device'],setup:async({device},use)=>{try{await use('local');}finally{await device.back();}}}});extended('fenced prerequisites',async()=>{});`);
  const collected=await collectFromConfig(config),selected=collected.cases[0]!,worker=new CodeWorker({bundle:collected.bundle,config,selection:{},teardownTimeoutMs:100});
  try{await assert.rejects(worker.execute(selected.id,selected.codeHash!,{...runtime(),action:async()=>{await native;}},true),(error:any)=>error.cleanup==='unknown');assert.equal(worker.reusable,false);await assert.rejects(access(workerMarker));await assert.rejects(access(suiteMarker));}
  finally{finish();await worker.close();}
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('real code worker IPC loss fences active authored callbacks, while settled idle scopes still tear down once',async()=>{
 const {pathToFileURL}=await import('node:url'),{once}=await import('node:events'),{CodeWorker}=await import(process.cwd()+'/packages/wright/dist/authoring/worker-client.js');
 for(const phase of ['body','beforeEach','idle']){
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-worker-disconnect-')),config=path.join(root,'vilox.config.mjs'),marker=path.join(root,'teardown.log'),api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;
  let release!:()=>void;const gate=new Promise<void>(resolve=>{release=resolve;});let admitted!:()=>void;const started=new Promise<void>(resolve=>{admitted=resolve;});let worker:InstanceType<typeof CodeWorker>|undefined;
  try{
   await writeFile(config,'export default '+JSON.stringify({testDir:'.',reporters:[],teardownTimeoutMs:300,targets:[{name:'local',project:{id:'local',name:'Local',platform:'android',appId:'dev.vilox.demo'}}]}));
   await writeFile(path.join(root,'disconnect.vilox.mjs'),`import {test} from ${JSON.stringify(api)};import {appendFile} from 'node:fs/promises';process.on('message',message=>{if(message?.type==='audit-disconnect')process.disconnect();});const extended=test.extend({parent:{scope:'worker',deps:[],setup:async(_,use)=>{try{await use('owned');}finally{await appendFile(${JSON.stringify(marker)},${JSON.stringify('worker\n')});}}}});extended.afterAll(async()=>{await appendFile(${JSON.stringify(marker)},${JSON.stringify('afterAll\n')});});${phase==='beforeEach'?"extended.beforeEach(async({device,parent})=>{if(parent!=='owned')throw Error('Missing prerequisite');await device.back();});":''}extended('IPC '+${JSON.stringify(phase)},async({device,parent})=>{if(parent!=='owned')throw Error('Missing prerequisite');${phase==='body'?'await device.back();':''}});`);
   const collected=await collectFromConfig(config),selected=collected.cases[0]!;worker=new CodeWorker({bundle:collected.bundle,config,selection:{},teardownTimeoutMs:300});
   const running=worker.execute(selected.id,selected.codeHash!,{...runtime(),event:async()=>{},action:async()=>{admitted();await gate;}},false);void running.catch(()=>{});
   if(phase==='idle')await running;else await Promise.race([started,running.then(()=>{throw Error('No authored callback admitted');},(error:unknown)=>{throw error;})]);
   const child=Reflect.get(worker,'worker') as import('node:child_process').ChildProcess;assert.ok(child?.connected);const exited=once(child,'exit');child.send({type:'audit-disconnect'});
   let timer:ReturnType<typeof setTimeout>|undefined;let status:any[];
   try{status=await Promise.race([exited,new Promise<never>((_,reject)=>{timer=setTimeout(()=>reject(Error('Isolated disconnected child did not exit')),3000);})]);}finally{clearTimeout(timer);}
   // The test asks its own child to disconnect through Node's supported IPC
   // lifecycle, then verifies real exit. Existing OwnedNativeProcess.stop owns
   // final close confirmation; no private state edits or PID signalling.
   if(phase==='idle'){assert.equal(status[0],0);assert.deepEqual((await readFile(marker,'utf8')).trim().split('\n'),['afterAll','worker']);}
   else{assert.equal(status[0],2);await assert.rejects(running,(error:any)=>error.cleanup==='unknown');await assert.rejects(access(marker));}
  }finally{release();await worker?.close();await rm(root,{recursive:true,force:true});}
 }
});

await test('real worker floated attachments settle before fixture cleanup and retain caught persistence failure',async()=>{
 const {pathToFileURL}=await import('node:url'),{CodeWorker}=await import(process.cwd()+'/packages/wright/dist/authoring/worker-client.js'),root=await mkdtemp(path.join(os.tmpdir(),'vilox-worker-attachment-'));
 const config=path.join(root,'vilox.config.mjs'),released=path.join(root,'fixture-released'),api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;let release!:()=>void,admitted!:()=>void,worker:InstanceType<typeof CodeWorker>|undefined;
 const gate=new Promise<void>(resolve=>{release=resolve;}),started=new Promise<void>(resolve=>{admitted=resolve;});
 try{
  await writeFile(config,'export default '+JSON.stringify({testDir:'.',reporters:[],teardownTimeoutMs:1000,targets:[{name:'local',project:{id:'local',name:'Local',platform:'android',appId:'dev.vilox.demo'}}]}));
  await writeFile(path.join(root,'attach.vilox.mjs'),`import {test} from ${JSON.stringify(api)};import {writeFile} from 'node:fs/promises';const extended=test.extend({resource:{deps:[],setup:async(_,use)=>{try{await use('ready');}finally{await writeFile(${JSON.stringify(released)},'released');}}}});extended('floating attachment',async({testInfo})=>{void testInfo.attach('slow',{contentType:'text/plain',body:'evidence'}).catch(()=>{});});`);
  const collected=await collectFromConfig(config),selected=collected.cases[0]!;worker=new CodeWorker({bundle:collected.bundle,config,selection:{},teardownTimeoutMs:1000});let completed=false;
  const running=worker.execute(selected.id,selected.codeHash!,{...runtime(),event:async()=>{},attach:async(name:string)=>{if(name==='slow'){admitted();await gate;throw Error('Attachment persistence failed');}}},true).finally(()=>{completed=true;});void running.catch(()=>{});
  await Promise.race([started,running.then(()=>{throw Error('Attachment was never admitted');},(error:unknown)=>{throw error;})]);await new Promise(resolve=>setImmediate(resolve));assert.equal(completed,false);await assert.rejects(access(released));release();await assert.rejects(running,(error:any)=>error.cleanup==='complete'&&/Attachment persistence failed/.test(error.message));await access(released);
 }finally{release();await worker?.close();await rm(root,{recursive:true,force:true});}
});

await test('real worker cannot borrow the next epoch to dispatch a retained old testInfo attachment',async()=>{
 const {pathToFileURL}=await import('node:url'),{CodeWorker}=await import(process.cwd()+'/packages/wright/dist/authoring/worker-client.js'),root=await mkdtemp(path.join(os.tmpdir(),'vilox-worker-attachment-epoch-')),writes:string[]=[];let worker:InstanceType<typeof CodeWorker>|undefined;
 try{
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,config=path.join(root,'vilox.config.mjs');await writeFile(config,'export default '+JSON.stringify({testDir:'.',reporters:[],targets:[{name:'local',project:{id:'local',name:'Local',platform:'android',appId:'dev.vilox.demo'}}]}));
  await writeFile(path.join(root,'epoch.vilox.mjs'),`import {test} from ${JSON.stringify(api)};let previous;test('first',{id:'first'},async({testInfo})=>{previous=testInfo;});test('second',{id:'second'},async({testInfo})=>{let rejected=false;try{await previous.attach('stale',{contentType:'text/plain',body:'no write'});}catch{rejected=true;}if(!rejected)throw Error('Old attachment owner was accepted');await testInfo.attach('current',{contentType:'text/plain',body:'current'});});`);
  const collected=await collectFromConfig(config);worker=new CodeWorker({bundle:collected.bundle,config,selection:{}});const live={...runtime(),event:async()=>{},attach:async(name:string)=>{writes.push(name);}};
  await worker.execute(collected.cases[0]!.id,collected.cases[0]!.codeHash!,live,false);await worker.execute(collected.cases[1]!.id,collected.cases[1]!.codeHash!,{...live,deadline:Date.now()+10000},true);assert.deepEqual(writes,['current']);
 }finally{await worker?.close();await rm(root,{recursive:true,force:true});}
});

await test('all report adapters agree on final retry outcomes and retain the failed attempt history',()=>{
 const now=new Date().toISOString(),base={target:'android',platform:'android',deviceId:'d',status:'completed',cleanup:'complete',codeCleanup:'complete',model:{calls:0,inputTokens:0,outputTokens:0,durationMs:0},checks:[],artifacts:[]};
 const report=SuiteReportSchema.parse({sourceHash:'a'.repeat(64),schemaVersion:'vilox-suite-report-1',runner:{name:'vilox',version:'1.0.0'},startedAt:now,finishedAt:now,status:'passed',exitCode:0,summary:{total:1,passed:1,failed:0,inconclusive:0},tests:[{id:'retry',title:'Retry <case>',titlePath:['Retry'],tags:[],attempts:[{...base,verdict:'failed',error:'first assertion <failed>'},{...base,verdict:'passed'}]}]});
 const xml=reportJunit(report);assert.match(xml,/tests="1" failures="0" errors="0"/);assert.doesNotMatch(xml,/<failure /);assert.match(xml,/flaky&quot;:true/);assert.match(xml,/first assertion &lt;failed&gt;/);
 assert.match(reportHtml(report),/passed \(flaky\)/);assert.match(reportMarkdown(report),/passed \(flaky\)/);
});

await test('frozen code bundles reject imported helper changes before evaluating the changed module',async()=>{
 const {pathToFileURL}=await import('node:url'),{CodeWorker}=await import(process.cwd()+'/packages/wright/dist/authoring/worker-client.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-bundle-'));
 try{
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,config=root+'/vilox.config.mjs';
  await writeFile(config,`export default {testDir:'.',reporters:[],targets:[{name:'local',project:{id:'local',name:'Local',platform:'android',appId:'dev.example'}}]};`);
  await writeFile(root+'/helper.mjs',`export const label='original';`);
  await writeFile(root+'/sample.vilox.mjs',`import {test,expect} from ${JSON.stringify(api)};import {label} from './helper.mjs';test('source',async({screen})=>{await expect(screen.getByText(label)).toBeVisible();});`);
  const collected=await collectFromConfig(config),testCase=collected.cases[0]!;
  await writeFile(root+'/helper.mjs',`import {writeFile} from 'node:fs/promises';await writeFile(${JSON.stringify(root+'/evaluated')},'unsafe');export const label='changed';`);
  const worker=new CodeWorker({bundle:collected.bundle,config,selection:{}});try{await assert.rejects(worker.execute(testCase.id,testCase.codeHash,runtime(),true),/bundle input changed/);}finally{await worker.close();}
  await assert.rejects(access(root+'/evaluated'));
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('real worker collection freezes cached bootstrap Zod sources and rejects same-version byte changes before the test body',async()=>{
 const {pathToFileURL,fileURLToPath}=await import('node:url'),{CodeWorker}=await import(process.cwd()+'/packages/wright/dist/authoring/worker-client.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-bootstrap-zod-')),previous=process.env.NODE_OPTIONS;
 try{
  const original=path.dirname(fileURLToPath(import.meta.resolve('zod/package.json'))),copied=path.join(root,'cached zod');await cp(original,copied,{recursive:true});
  const entry=path.join(copied,'index.js'),preload=path.join(root,'early setup.mjs'),body=path.join(root,'body-ran');
  await writeFile(preload,`import {z} from ${JSON.stringify(pathToFileURL(entry).href)};globalThis.viloxBootstrapCheck=z.string().parse('loaded');`);
  process.env.NODE_OPTIONS='--max-old-space-size=256 --import '+JSON.stringify(preload);
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,config=path.join(root,'vilox.config.mjs');
  await writeFile(config,'export default '+JSON.stringify({testDir:'.',reporters:[],targets:[{name:'local',project:{id:'local',name:'Local',platform:'android',appId:'dev.vilox.demo'}}]}));
  await writeFile(path.join(root,'sample.vilox.mjs'),`import {test,expect} from ${JSON.stringify(api)};import {writeFile} from 'node:fs/promises';test('bootstrap proof',async({screen})=>{await writeFile(${JSON.stringify(body)},'body');await expect(screen.getByText('known')).toBeVisible();});`);
  const collected=await collectFromConfig(config),repeat=await collectFromConfig(config),selected=collected.cases[0]!;assert.equal(repeat.bundle.hash,collected.bundle.hash);
  const canonicalEntry=pathToFileURL(await realpath(entry)).href;assert.ok(collected.bundle.files.some(file=>file.url===canonicalEntry),'A cached inherited preload must be recorded by the first loader');
  assert.ok(collected.bundle.files.some(file=>/\/node_modules\/zod\//.test(file.url)),'Real SDK bootstrap Zod dependencies must also belong to the frozen closure');
  const clean=new CodeWorker({bundle:collected.bundle,config,selection:{}});try{await clean.execute(selected.id,selected.codeHash,runtime(),true);}finally{await clean.close();}await access(body);await unlink(body);
  const version=JSON.parse(await readFile(path.join(copied,'package.json'),'utf8')).version;await writeFile(entry,(await readFile(entry,'utf8'))+'\n// same version, different bootstrap source\n');assert.equal(JSON.parse(await readFile(path.join(copied,'package.json'),'utf8')).version,version);
  const changed=new CodeWorker({bundle:collected.bundle,config,selection:{}});try{await assert.rejects(changed.execute(selected.id,selected.codeHash,runtime(),true),(error:any)=>error.code==='TEST_INPUT_CHANGED'&&/bundle input changed/.test(error.message));}finally{await changed.close();}
  await assert.rejects(access(body));
 }finally{if(previous===undefined)delete process.env.NODE_OPTIONS;else process.env.NODE_OPTIONS=previous;await rm(root,{recursive:true,force:true});}
});

await test('early loader policy preserves quoted ESM preload paths and runtime flags, and rejects unrecordable CJS/legacy preloads',async()=>{
 const {codeProcessBootstrap}=await import(process.cwd()+'/packages/wright/dist/authoring/code-process.js');
 const configured=codeProcessBootstrap(['--input-type=module','--trace-warnings','--import','./user setup.mjs'],{NODE_OPTIONS:'--max-old-space-size=512 --import "./env setup.mjs"'});
 assert.equal(configured.args[0],'--import');assert.match(configured.args[1]!,/bootstrap\.js$/);assert.deepEqual(configured.args.slice(2),['--import','./env setup.mjs','--import','./user setup.mjs','--trace-warnings']);assert.match(configured.env.NODE_OPTIONS!,/max-old-space-size=512/);assert.doesNotMatch(configured.env.NODE_OPTIONS!,/--import/);
 for(const options of ['--require "./cjs setup.cjs"','-r./setup.cjs','--experimental-loader ./loader.mjs','--loader=./loader.mjs'])assert.throws(()=>codeProcessBootstrap([],{NODE_OPTIONS:options}),(error:any)=>error.code==='TEST_INPUT_CHANGED');
 assert.throws(()=>codeProcessBootstrap(['--require','./setup.cjs'],{}),/cannot freeze/);assert.throws(()=>codeProcessBootstrap([],{NODE_OPTIONS:'--import "unterminated'}),/unterminated/);
});

await test('custom reporters use the same frozen bootstrap closure and reject a cached helper edit before rendering',async()=>{
 const {pathToFileURL}=await import('node:url'),root=await mkdtemp(path.join(os.tmpdir(),'vilox-reporter-bootstrap-')),previous=process.env.NODE_OPTIONS;
 try{
  const helper=path.join(root,'reporter-helper.mjs'),preload=path.join(root,'preload.mjs'),config=path.join(root,'vilox.config.mjs'),api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;
  await writeFile(helper,"export const label='original';");await writeFile(preload,"import './reporter-helper.mjs';");process.env.NODE_OPTIONS='--import '+JSON.stringify(preload);
  await writeFile(path.join(root,'reporter.mjs'),`import {label} from './reporter-helper.mjs';import {writeFile} from 'node:fs/promises';import path from 'node:path';export default {onEnd:async(_report,{outputDir})=>{await writeFile(path.join(outputDir,label+'.txt'),'rendered');}};`);
  const reporters=[{type:'custom' as const,module:'reporter.mjs'}];await writeFile(config,'export default '+JSON.stringify({testDir:'.',reporters,targets:[{name:'local',project:{id:'local',name:'Local',platform:'android',appId:'dev.vilox.demo'}}]}));await writeFile(path.join(root,'sample.vilox.mjs'),`import {test} from ${JSON.stringify(api)};test('collect reporter',async()=>{});`);
  const collected=await collectFromConfig(config),now=new Date().toISOString(),report=SuiteReportSchema.parse({sourceHash:collected.bundle.hash,schemaVersion:'vilox-suite-report-1',runner:{name:'vilox',version:'1.0.1'},startedAt:now,finishedAt:now,status:'inconclusive',exitCode:2,tests:[],summary:{total:0,passed:0,failed:0,inconclusive:0}}),output=path.join(root,'report');await mkdir(output);
  await writeReports(report,reporters,output,{root,bundle:collected.bundle});assert.equal(await readFile(path.join(output,'original.txt'),'utf8'),'rendered');await unlink(path.join(output,'original.txt'));
  await writeFile(helper,"export const label='changed';");await assert.rejects(writeReports(report,reporters,output,{root,bundle:collected.bundle}),/bundle input changed/);await assert.rejects(access(path.join(output,'changed.txt')));
 }finally{if(previous===undefined)delete process.env.NODE_OPTIONS;else process.env.NODE_OPTIONS=previous;await rm(root,{recursive:true,force:true});}
});

await test('declared lazy modules can load from a frozen bundle while undeclared modules are rejected',async()=>{
 const {pathToFileURL}=await import('node:url'),{CodeWorker}=await import(process.cwd()+'/packages/wright/dist/authoring/worker-client.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-lazy-bundle-'));
 try{
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,config=root+'/vilox.config.mjs';
  const configuration={testDir:'.',inputs:['lazy.mjs'],reporters:[],targets:[{name:'local',project:{id:'local',name:'Local',platform:'android',appId:'dev.example'}}]};
  await writeFile(config,'export default '+JSON.stringify(configuration));await writeFile(root+'/lazy.mjs',`export const label='lazy';`);
  await writeFile(root+'/sample.vilox.mjs',`import {test,expect} from ${JSON.stringify(api)};test('lazy',async({screen})=>{const {label}=await import('./lazy.mjs');await expect(screen.getByText(label)).toBeVisible();});`);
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
 const events:string[]=[],extended=viloxTest.extend<{account:string;unused:string;resource:string}>({account:{auto:false,deps:[],setup:async({},use)=>{events.push('account');await use('A');events.push('account closed');}},resource:{auto:false,deps:['account'],setup:async({account},use)=>{events.push('resource');await use(account);events.push('resource closed');}},unused:{auto:false,deps:[],setup:async()=>{throw Error('must not start');}}});
 const definitions=await collectDefinitions(process.cwd(),async()=>{extended('uses one resource',{fixtures:['resource']},async({resource})=>{assert.equal(resource,'A');});extended('no resources',async()=>{});extended('unselected',async({account})=>{void account;});});
 await executeDefinition(definitions[0]!,runtime());assert.deepEqual(events,['account','resource','resource closed','account closed']);events.length=0;
 await executeDefinition(definitions[1]!,runtime());assert.deepEqual(events,[]);
 await assert.rejects(executeDefinition(definitions[2]!,runtime()),/lazy/);
});

await test('worker fixtures cannot capture test-scoped device resources',async()=>{
 const extended=viloxTest.extend<{shared:string}>({shared:{scope:'worker',deps:['device'],setup:async({},use)=>{await use('forbidden');}}});
 const definitions=await collectDefinitions(process.cwd(),async()=>{extended('invalid scope',async()=>{});});
 await assert.rejects(executeDefinition(definitions[0]!,runtime()),/cannot depend on test-scoped device/);
});

await test('task evaluation uses declared ground truth, counts false passes and excludes abstentions from success',async()=>{
 const {evaluateSuite}=await import('@vilox/wright'),now=new Date().toISOString(),base={target:'android',platform:'android',deviceId:'d',status:'completed',cleanup:'complete',model:{calls:1,inputTokens:10,outputTokens:5,durationMs:1},checks:[],artifacts:[]};
 const report={sourceHash:'d'.repeat(64),schemaVersion:'vilox-suite-report-1',runner:{name:'vilox',version:'1.0.0'},startedAt:now,finishedAt:now,status:'inconclusive',exitCode:2,summary:{total:3,passed:2,failed:0,inconclusive:1},tests:[{id:'good',title:'Good',titlePath:['Good'],tags:[],attempts:[{...base,verdict:'passed',durationMs:10}]},{id:'wrong',title:'Wrong',titlePath:['Wrong'],tags:[],attempts:[{...base,verdict:'passed',durationMs:30}]},{id:'unknown',title:'Unknown',titlePath:['Unknown'],tags:[],attempts:[{...base,verdict:'inconclusive',durationMs:20}]}]};
 const manifest={name:'Ground truth',sourceHash:report.sourceHash,cases:[{id:'good',target:'android',expected:'passed'},{id:'wrong',target:'android',expected:'failed'},{id:'unknown',target:'android',expected:'passed'}]};
 const result=evaluateSuite(report,manifest);assert.equal(result.summary.correct,1);assert.equal(result.summary.falsePassRate,1);assert.equal(result.summary.abstentions,1);assert.equal(result.performance.modelCalls,3);assert.equal(result.performance.p50CaseMs,20);assert.equal(result.performance.estimatedCostUsd,null);
 assert.throws(()=>evaluateSuite(report,{...manifest,sourceHash:'e'.repeat(64)}),/source bundle/);assert.throws(()=>evaluateSuite(report,{...manifest,cases:manifest.cases.slice(1)}),/coverage/);
});
