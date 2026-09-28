import test from 'node:test';import assert from 'node:assert/strict';import {CheckSchema} from '../contracts.js';import {evaluate} from '../oracles.js';
const base={id:'flow',scenarioId:'scene',method:'POST',url:'https://cm.test/wise',startedAt:'now',status:200,complete:true,requestComplete:true};
const check=CheckSchema.parse({id:'show',kind:'event_count',description:'one show for target',target:'cm.test/wise',direction:'request',field:'/uploads',eventFilters:{'/ad_cb':'case','/event':'show'},eventFields:{'/src_id':10},eventFieldMode:'string',expected:1,operator:'equals'});
test('events are counted across the entire upload array and isolated by object identity',()=>{
 const flows=[{...base,requestJson:{uploads:[{ad_cb:'other',event:'show',src_id:10},{ad_cb:'case',event:'show',src_id:'10'}]}}];assert.equal(evaluate(check,undefined,{flows,inflight:0,droppedFlows:0}).verdict,'passed');
 flows[0]!.requestJson.uploads.push({ad_cb:'case',event:'show',src_id:10});assert.equal(evaluate(check,undefined,{flows,inflight:0,droppedFlows:0}).verdict,'failed');
});
test('wrong event fields fail rather than being filtered out',()=>{
 const result=evaluate(check,undefined,{flows:[{...base,requestJson:{uploads:[{ad_cb:'case',event:'show',src_id:99}]}}],inflight:0,droppedFlows:0});assert.equal(result.verdict,'failed');assert.equal((result.actual as any).count,1);assert.equal((result.actual as any).fieldErrors.length,1);
});
test('missing channel, undecoded body and invalid batches do not pass',()=>{
 assert.equal(evaluate(check,undefined,{flows:[],inflight:0,droppedFlows:0}).verdict,'blocked');
 assert.equal(evaluate(check,undefined,{flows:[{...base,requestError:'br failed'}],inflight:0,droppedFlows:0}).verdict,'inconclusive');
 assert.equal(evaluate(check,undefined,{flows:[{...base,requestJson:{uploads:{}}}],inflight:0,droppedFlows:0}).verdict,'inconclusive');
});

test('event existence, exclusions and numeric predicates preserve source guards',()=>{
 const guarded=CheckSchema.parse({...check,eventFilters:{},eventFields:{},eventConditions:[{field:'/ad_cb',op:'exists'},{field:'/error',op:'not_exists'},{field:'/event',op:'not_equals',value:'click'},{field:'/url',op:'contains',value:'/show'},{field:'/url',op:'not_contains',value:'wrong'},{field:'/progress',op:'gte',value:3}],expected:1});
 const event={ad_cb:'case',event:'show',url:'https://fixture.test/show',progress:3};
 const run=(uploads:unknown[])=>evaluate(guarded,undefined,{flows:[{...base,requestJson:{uploads}}],inflight:0,droppedFlows:0});
 assert.equal(run([event,{event:'show',url:event.url,progress:3},{...event,error:null},{...event,progress:'3'},{...event,url:'wrong/show'}]).verdict,'passed');
 assert.equal(run([{event:'show',url:event.url,progress:3}]).verdict,'failed');
});

test('incomplete event conditions cannot become frozen passing checks',()=>{
 for(const condition of [{field:'/x',op:'not_equals'},{field:'/x',op:'contains',value:3},{field:'/x',op:'gte',value:'3'},{field:'/x',op:'exists',value:false}])assert.equal(CheckSchema.safeParse({...check,eventConditions:[condition]}).success,false);
});

test('complete membership ignores unrelated inflight traffic but preserves target and archive errors',()=>{
 const flow={...base,requestJson:{uploads:[{ad_cb:'case',event:'show',src_id:10}]}};
 const snapshot={flows:[flow,{...base,id:'other',url:'https://other.test/video',complete:false}],inflight:1,droppedFlows:0,observedRequestsComplete:true};
 assert.equal(evaluate(check,undefined,snapshot).verdict,'passed');
 assert.equal(evaluate(check,undefined,{...snapshot,archiveError:'disk full'}).verdict,'inconclusive');
 assert.equal(evaluate(check,undefined,{...snapshot,droppedFlows:1}).verdict,'inconclusive');
 assert.equal(evaluate(check,undefined,{...snapshot,flows:[{...flow,complete:false}]}).verdict,'passed');
 const hit=CheckSchema.parse({id:'hit',kind:'mock_hit',description:'exact mock count',target:'rule',expected:1});
 assert.equal(evaluate(hit,undefined,{...snapshot,flows:[{...flow,ruleId:'rule'},{...flow,id:'second',ruleId:'rule',complete:false}]}).verdict,'inconclusive');
});

test('UI identity uses all exact selector fields and failed trees never prove absence',()=>{
 const ui=CheckSchema.parse({id:'ui',kind:'ui_element',description:'identity',elementSelector:{resourceId:'label',className:'Text'},expected:true});
 const obs={id:'o',deviceId:'d',at:'now',appId:'test',width:100,height:100,tree:'',elements:[{id:'e',text:'广告',description:'',resourceId:'label',className:'Text',clickable:false,bounds:[0,0,10,10] as [number,number,number,number]}]};
 assert.equal(evaluate(ui,obs,undefined).verdict,'passed');
 assert.equal(evaluate(ui,{...obs,elements:[{...obs.elements[0]!,className:'Button'}]},undefined).verdict,'failed');
 assert.equal(evaluate({...ui,expected:false},{...obs,treeError:'failed'},undefined).verdict,'inconclusive');
});

test('JSON encoded event attributes keep nested booleans, arrays and missing fields distinct',()=>{
 const nested=CheckSchema.parse({...check,eventFields:{},eventJsonFields:[{field:'/widgets',values:{'/quality/0/icon':true,'/quality/0/text':'13.9万'}}]});
 const run=(widgets:unknown)=>evaluate(nested,undefined,{flows:[{...base,requestJson:{uploads:[{ad_cb:'case',event:'show',widgets}]}}],inflight:0,droppedFlows:0});
 assert.equal(run(JSON.stringify({quality:[{icon:true,text:'13.9万'}]})).verdict,'passed');
 assert.equal(run(JSON.stringify({quality:[{icon:'true',text:'13.9万'}]})).verdict,'failed');
 assert.equal(run(JSON.stringify({quality:[{icon:true}]})).verdict,'failed');
 assert.equal(run('{invalid').verdict,'failed');
});

test('request event counts do not claim response success and never accept an incomplete request',()=>{
 const flow={...base,status:0,complete:false,requestJson:{uploads:[{ad_cb:'case',event:'show',src_id:10}]}};
 const snapshot={flows:[flow],inflight:1,droppedFlows:0,observedRequestsComplete:true};
 assert.equal(evaluate(check,undefined,snapshot).verdict,'passed');
 assert.equal(evaluate(check,undefined,{...snapshot,flows:[{...flow,requestComplete:false}]}).verdict,'inconclusive');
 assert.equal(evaluate(check,undefined,{...snapshot,flows:[{...flow,requestError:'body incomplete'}]}).verdict,'inconclusive');
 assert.equal(evaluate(check,undefined,{...snapshot,observedRequestsComplete:false}).verdict,'inconclusive');
 const response=CheckSchema.parse({id:'response',kind:'network_field',description:'business response',target:'cm.test/wise',direction:'response',field:'/code',expected:0});
 assert.equal(evaluate(response,undefined,snapshot).verdict,'inconclusive');
});

test('legacy scalar comparison preserves int64 identity and never stringifies objects into a false pass',()=>{
 const exact=(s:string)=>({__mtest_exact_json_number__:s});
 const run=(actual:unknown,expected:unknown)=>evaluate({...check,eventFields:{'/src_id':expected}},undefined,{flows:[{...base,requestJson:{uploads:[{ad_cb:'case',event:'show',src_id:actual}]}}],inflight:0,droppedFlows:0});
 assert.equal(run(exact('9223372036854775807'),'9223372036854775807').verdict,'passed');
 assert.equal(run(exact('9223372036854775807'),exact('9223372036854775806')).verdict,'failed');
 assert.equal(run({value:1},{value:2}).verdict,'inconclusive');
 assert.equal(run(null,'None').verdict,'passed');assert.equal(run(null,'null').verdict,'failed');
});
