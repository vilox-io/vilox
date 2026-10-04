import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,readFile,rm} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {collectCases,compileInspectorCommand,defineFlow,expect,finalSuiteAttempts,inspectObservation,locate,renderInspectorTest,resetTests,test as velaTest,writeReports,SuiteReportSchema,SuiteAttemptSchema} from '@vela/wright';
import type {Element} from '@vela/device/protocol';

await test('VelaWright public authoring compiles locators, flows, agent steps and expectations into one plan contract',async()=>{
 resetTests();
 const login=defineFlow(async({screen},{value}:{value:string})=>{await screen.getByTestId('input').fill(value);await screen.getByRole('button',{name:'Submit'}).tap();});
 velaTest('intelligent flow',{id:'intelligent_flow',tags:['smoke'],dependsOn:[]},async fixtures=>{await login(fixtures,{value:fixtures.vars.value!});const row=fixtures.screen.getByRole('text').filter({hasText:'Result'}).first();await row.scrollIntoViewIfNeeded();await expect(row).toBeVisible();await fixtures.agent.act('Open the detail page',{cache:'fallback',maxDecisions:3});await expect(fixtures.screen.getByText('Done')).toBeVisible();});
 const cases=await collectCases({value:'Vela'});assert.equal(cases.length,1);assert.equal(cases[0]?.id,'intelligent_flow');assert.deepEqual(cases[0]?.tags,['smoke']);assert.deepEqual(cases[0]?.steps.map(step=>step.action.type),['fill','tap','scroll_to','agent']);assert.equal(cases[0]?.checks.length,2);assert.doesNotMatch(cases[0]!.source!.file,/^at |[?#]/);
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
