import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp,mkdir,writeFile,symlink,readFile,realpath} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';
import {Store,id} from '../store.js';import {ProjectSchema,SuiteSchema,RuleSchema,type Device} from '../contracts.js';
import {Missions} from '../missions.js';import {Research} from '../research.js';import {baselineFromFlow,readBaseline} from '../baselines.js';import {createScenario} from '../scenarios.js';import {authorizeTask} from '../task-scope.js';import {Service} from '../service.js';
import {createFeedAdScenario} from '../ad-fixtures.js';
const device:Device={id:'fixture-device',name:'unit-test phone',platform:'android',kind:'physical',status:'device'};
const makeStore=async()=>{const s=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-intelligence-')));await s.init();await s.put('projects','p',ProjectSchema.parse({id:'p',name:'Synthetic intelligence owner',appId:'app.fixture'}));return s;};
async function fixture(connected=true,withGap=false,dataFailure=false){
 const store=await makeStore();await store.put('projects','p',ProjectSchema.parse({id:'p',name:'unit test only',appId:'app.fixture'}));
 const phases:string[]=[];let online=connected,currentDevice=device;
 const suite=SuiteSchema.parse({id:'designed',projectId:'p',title:'fixture design',sourceName:'requirement',sourceHash:'hash',createdAt:'now',coverage:[{sourceId:'r',caseIds:['live','boundary',...(withGap?['uncertain']:[])],reason:'source'}],cases:[
  {id:'live',title:'正常',goal:'normal',sourceIds:['r'],steps:['open'],checks:[{id:'text',kind:'ui_text',description:'required',expected:'title',sourceIds:['r']}],design:{category:'normal',basis:'requirement',rationale:'source',dataStrategy:'live',dataGoal:'real response'}},
  {id:'boundary',title:'边界',goal:'boundary',sourceIds:['r'],steps:['open'],checks:[{id:'text',kind:'ui_text',description:'required',expected:'empty',sourceIds:['r']}],design:{category:'boundary',basis:'requirement',rationale:'source',dataStrategy:'generated',dataGoal:'remove optional title'}},
  ...(withGap?[{id:'uncertain',title:'未知',goal:'unknown',sourceIds:['r'],steps:['inspect'],checks:[{id:'unknown',kind:'visual',description:'unknown',sourceIds:['r']}],unresolved:['设计尚未明确']}]:[]),
 ]});
 const missions=new Missions(store,{
  async prepare(input){const t={...input,id:id('task'),status:'pending'};await store.put('tasks',t.id,t);return t;},
  async start(key){const t=await store.get<any>('tasks',key);phases.push(t.kind);let result:any={...t,status:'completed',summary:'unit test executor'};
   if(t.kind==='analyze'){await store.put('analyses','analysis',{id:'analysis',summary:'fixture',requirements:[],risks:[],dataNeeds:[],questions:withGap?[{question:'设计预期？'}]:[]});result.analysisId='analysis';}
   if(t.kind==='plan'){await store.put('suites',suite.id,suite);result.suiteIds=[suite.id];}
   if(t.kind==='discover'){await store.put('runs','discovery',{id:'discovery',projectId:'p',suiteId:'host-session',status:'completed',verdict:'inconclusive',results:[]});result.ownedRunIds=['discovery'];result.runIds=['discovery'];}
   if(t.kind==='variants'){assert.deepEqual(t.evidenceRunIds,t.rules?.length?[]:['discovery']);if(dataFailure){await store.put('tasks',key,{...result,status:'blocked',summary:'fixture: unsupported protocol'});return;}const scene=createScenario('p','generated',[RuleSchema.parse({id:'r',host:'api.test',path:'/feed',method:'GET',body:{items:[]}})],[],['boundary']);await store.put('scenarios',scene.id,scene);result.scenarioIds=[scene.id];}
   if(t.kind==='run'){assert.equal(t.scenarioIds.length,dataFailure?0:1);const chosen=await store.get<any>('suites',t.suiteId);assert.deepEqual(chosen.cases.map((c:any)=>c.id),dataFailure?['live']:['live','boundary']);await store.put('runs','verified',{id:'verified',projectId:'p',suiteId:t.suiteId,status:'completed',verdict:'passed',results:[]});result.ownedRunIds=['verified'];result.runIds=['verified'];result.verdict='passed';}
   await store.put('tasks',key,result);
  },async wait(){},cancel(){},async devices(){return online?[currentDevice]:[];},
 });
 const input={projectId:'p',sourceId:'source',request:'test requirement',device,autoData:true,captureNetwork:true,allowAccountActions:false,maxCases:12};return{store,missions,input,phases,online:(next:Device=device)=>{online=true;currentDevice=next;}};
}
test('intelligent mission needs no supplied mock, explores then prepares data and preserves unresolved coverage',async()=>{
 const f=await fixture(true,true);const m=await f.missions.start(f.input);await f.missions.wait(m.id);const result=await f.store.get<any>('missions',m.id);
 assert.deepEqual(f.phases,['analyze','plan','discover','variants','run']);assert.equal(result.status,'partial');assert.equal(result.verdict,'inconclusive');assert.equal(result.runIds.length,1);assert.deepEqual(result.discoveryRunIds,['discovery']);assert.equal((await f.store.get<any>('suites','designed')).cases.length,3);assert.ok(result.gaps.some((x:string)=>x.includes('未知')));
});
test('offline mission finishes design and resumes without repeating analysis or losing the frozen suite',async()=>{
 const f=await fixture(false);const m=await f.missions.start(f.input);await f.missions.wait(m.id);assert.equal((await f.store.get<any>('missions',m.id)).status,'waiting_device');assert.deepEqual(f.phases,['analyze','plan']);f.online();await f.missions.resume(m.id,device);await f.missions.wait(m.id);assert.equal((await f.store.get<any>('missions',m.id)).verdict,'passed');assert.deepEqual(f.phases,['analyze','plan','discover','variants','run']);
});
test('simultaneous resume cannot create competing device executions',async()=>{
 const f=await fixture(false);const m=await f.missions.start(f.input);await f.missions.wait(m.id);f.online();const results=await Promise.allSettled([f.missions.resume(m.id,device),f.missions.resume(m.id,device)]);assert.equal(results.filter(x=>x.status==='fulfilled').length,1);await f.missions.wait(m.id);
});
test('direct replay executes a new run from a frozen live case without repeating analysis or planning',async()=>{
 const store=await makeStore();await store.put('projects','p',ProjectSchema.parse({id:'p',name:'replay fixture',appId:'app.fixture'}));
 const suite=SuiteSchema.parse({id:'frozen',projectId:'p',title:'visible entry',sourceName:'request',sourceHash:'hash',createdAt:'now',coverage:[{sourceId:'request',caseIds:['visible'],reason:'source'}],cases:[{id:'visible',title:'visible entry',goal:'entry visible',sourceIds:['request'],steps:['open'],checks:[{id:'entry',kind:'ui_text',description:'visible',expected:'entry',sourceIds:['request']}],design:{category:'normal',basis:'requirement',rationale:'source',dataStrategy:'live',dataGoal:'current UI'}}]});
 await store.put('analyses','analysis',{id:'analysis',summary:'source requirement',requirements:[],risks:[],dataNeeds:[],questions:[]});await store.put('suites','frozen',suite);
 const original={id:'original',projectId:'p',sourceId:'source',request:'entry visible',createdAt:'now',ownerPid:0,status:'completed',stage:'report',device,autoData:false,captureNetwork:false,allowAccountActions:false,maxCases:1,analysisId:'analysis',suiteId:'frozen',executionSuiteId:'frozen',taskIds:[],discoveryRunIds:[],runIds:['old-run'],scenarioIds:[],verdict:'passed',gaps:[],timeline:[]};await store.put('missions','original',original);
 const phases:string[]=[];const missions=new Missions(store,{async prepare(input){const task={...input,id:id('task'),status:'pending'};await store.put('tasks',task.id,task);return task;},async start(key){const task=await store.get<any>('tasks',key);phases.push(task.kind);await store.put('runs','new-run',{id:'new-run',projectId:'p',suiteId:'frozen',status:'completed',verdict:'passed',results:[]});await store.put('tasks',key,{...task,status:'completed',summary:'new device result',ownedRunIds:['new-run'],verdict:'passed'});},async wait(){},cancel(){},async devices(){return[device];}});
 const replay=await missions.replay('original',device);await missions.wait(replay.id);const done=await store.get<any>('missions',replay.id);
 assert.deepEqual(phases,['run']);assert.deepEqual(done.runIds,['new-run']);assert.equal(done.verdict,'passed');assert.deepEqual((await store.get<any>('missions','original')).runIds,['old-run']);
 await store.put('missions','unsafe',{...original,id:'unsafe',captureNetwork:true});await assert.rejects(missions.replay('unsafe',device),/不能直接复用/);
 await assert.rejects(missions.replay('original',{...device,id:'other-phone'}),/原任务设备/);
});
test('actual response baseline retains gateway fields and removal cannot be resurrected by an overlay',async()=>{
 const store=await makeStore();const task={id:'variants',projectId:'p',evidenceRunIds:['discovery']};await store.put('runs','discovery',{id:'discovery',projectId:'p'});await mkdir(store.file('runs','discovery','network'),{recursive:true});
 const original={data:{gateway:{required:'keep'},ad_info:{title:'title',optional:1}}};const flow={id:'abcdef',scenarioId:'scene',method:'GET',url:'https://api.test/feed?request=first',status:200,complete:true,startedAt:'now',responseJson:original};await writeFile(store.file('runs','discovery','network','flow_abcdef.json'),JSON.stringify(flow));
 const summary=await baselineFromFlow(store,task,'discovery','abcdef');const b=await store.get<any>('baselines',summary.id);assert.equal(b.rule.mode,'replace');assert.equal(summary.matchScope.includes('query'),true);
 const scene=createScenario('p','missing field',[b.rule],[{ruleId:b.rule.id,patches:[{op:'test',path:'/data/ad_info/optional',value:1},{op:'remove',path:'/data/ad_info/optional'}]}],['case']);assert.deepEqual((scene.rules[0]!.body as any).data.gateway,{required:'keep'});assert.equal('optional' in (scene.rules[0]!.body as any).data.ad_info,false);assert.deepEqual((await store.get<any>('baselines',summary.id)).rule.body,original);
 const fields=await readBaseline(store,task,summary.id,'/data/gateway');assert.ok('value' in fields);assert.deepEqual(fields.value,{required:'keep'});await assert.rejects(readBaseline(store,{id:'other'},summary.id,''),/不属于/);
 for(const bad of [{complete:false},{decodeError:'bad'},{method:'POST'},{status:500},{url:'https://api.test:8443/feed'},{url:'https://api.test/login'}]){await writeFile(store.file('runs','discovery','network','flow_abcdef.json'),JSON.stringify({...flow,...bad}));await assert.rejects(baselineFromFlow(store,task,'discovery','abcdef'));}
 await writeFile(store.file('runs','discovery','network','flow_abcdef.json'),JSON.stringify({...flow,responseJson:{id:'EXACT'}}).replace('"EXACT"','9223372036854775807'));
 const exact=await baselineFromFlow(store,task,'discovery','abcdef');assert.deepEqual((await store.get<any>('baselines',exact.id)).rule.body.id,{__mtest_exact_json_number__:'9223372036854775807'});

});
test('Tianma baseline with large gateway IDs is design-only and produces a live JSON patch',async()=>{
 const store=await makeStore(),task={id:'variants',projectId:'p',evidenceRunIds:['discovery']};
 await store.put('runs','discovery',{id:'discovery',projectId:'p'});await mkdir(store.file('runs','discovery','network'),{recursive:true});
 const flow={id:'abc123',method:'GET',url:'https://app.bilibili.com/x/v2/feed/index?idx=0&pull=true',status:200,complete:true,startedAt:'now',responseJson:{data:{items:[{card_type:'organic',idx:100000000000000000}]}}};
 await writeFile(store.file('runs','discovery','network','flow_abc123.json'),JSON.stringify(flow));
 const summary=await baselineFromFlow(store,task,'discovery','abc123');
 const baseline=await store.get<any>('baselines',summary.id);
 assert.equal(baseline.rule.mode,'json_patch');assert.match(summary.matchScope,/current upstream JSON/);
 const scene=createFeedAdScenario({projectId:'p',name:'Tianma',baseline:baseline.rule,fixtureItem:{card_type:'cm_v2',ad_info:{creative_id:42,card_type:3}},fixtureSource:'source hash',fieldBasis:'case field basis',slotIndex:0,queryFields:{idx:'0',pull:'true'},caseIds:['case'],marker:'mtest-feed-12345678'});
 assert.equal(scene.rules[0]?.mode,'json_patch');assert.equal(scene.rules[0]?.patches[0]?.op,'inject_feed_item');
});
test('Story service binds the captured video query before saving an independent mock',async()=>{
 const store=await makeStore(),task={id:'variants',projectId:'p',evidenceRunIds:['discovery']};
 await store.put('projects','p',ProjectSchema.parse({id:'p',name:'fixture',appId:'app.fixture'}));
 await store.put('runs','discovery',{id:'discovery',projectId:'p'});await mkdir(store.file('runs','discovery','network'),{recursive:true});
 const flow={id:'abc123',method:'GET',url:'https://app.bilibili.com/x/v2/feed/index/story?pull=1&aid=42&cid=77',status:200,complete:true,startedAt:'now',responseJson:{data:{items:[{title:'organic'}],gateway:{id:100000000000000000}}}};
 await writeFile(store.file('runs','discovery','network','flow_abc123.json'),JSON.stringify(flow));
 const summary=await baselineFromFlow(store,task,'discovery','abc123');assert.equal(summary.mode,'json_patch');
 const service=new Service(store),input={projectId:'p',baselineId:summary.id,name:'Story fixture',fixtureItem:{title:'ad',card_goto:'av',player_args:{aid:42},ad_info:{creative_id:123}},fixtureSource:'fixture SHA',fieldBasis:'source-backed Story card',slotIndex:0,queryFields:{pull:'1',aid:'42',cid:'77'},caseIds:['case']};
 const scene=await service.call('scenario.story_ad',input);assert.equal(scene.rules[0].patches[0].op,'inject_story_item');
 await assert.rejects(service.call('scenario.story_ad',{...input,queryFields:{pull:'1',aid:'43',cid:'77'}}),/captured request/);
 await service.close();
});
test('playback gRPC baseline binds descriptor and video identity before creating immutable PB patches',async()=>{
 const store=await makeStore(),task={id:'variants',projectId:'p',evidenceRunIds:['discovery']};
 await store.put('projects','p',{id:'p',schemaPath:'/fixture/descriptors.pb',schemaSnapshot:{hash:'schema-a'}});
 await store.put('runs','discovery',{id:'discovery',projectId:'p'});await mkdir(store.file('runs','discovery','network'),{recursive:true});
 const path='/bilibili.app.viewunite.v1.View/View';
 const flow={id:'abc123',method:'POST',url:'https://grpc.biliapi.net'+path,status:200,grpcStatus:'0',contentType:'application/grpc',schemaHash:'schema-a',requestComplete:true,requestJson:{aid:'9007199254740993'},responseJson:{arc:{aid:'9007199254740993'},cm:{sourceContentItem:[{sourceContent:{'@type':'type.googleapis.com/bilibili.ad.v1.SourceContentDto',requestId:'original',adContent:{cardType:139,extra:{card:{title:'original title'}}}}}]}},complete:true,startedAt:'now'};
 const file=store.file('runs','discovery','network','flow_abc123.json');await writeFile(file,JSON.stringify(flow));
 const summary=await baselineFromFlow(store,task,'discovery','abc123');const baseline=await store.get<any>('baselines',summary.id);
 assert.equal(summary.mode,'pb_patch');assert.deepEqual(baseline.rule.requestFields,{'/aid':'9007199254740993'});assert.equal(summary.schemaHash,'schema-a');
 const scene=createScenario('p','different requestId',[baseline.rule],[{ruleId:baseline.rule.id,patches:[{op:'test',path:'/cm/sourceContentItem/0/sourceContent/requestId',value:'original'},{op:'replace',path:'/cm/sourceContentItem/0/sourceContent/requestId',value:'changed'}]}],['case']);
 assert.equal(scene.rules[0]!.mode,'pb_patch');assert.equal(scene.rules[0]!.patches.length,2);assert.equal((baseline.rule.body as any).cm.sourceContentItem[0].sourceContent.requestId,'original');
 assert.equal((scene.rules[0]!.body as any).cm.sourceContentItem[0].sourceContent.requestId,'changed');
 const target='/cm/sourceContentItem/0/sourceContent/adContent/extra/card/title';
 const selected=createScenario('p','card type',[baseline.rule],[{ruleId:baseline.rule.id,patches:[{op:'replace',path:target,value:'new title',selector:{collection:'/cm/sourceContentItem',field:'/sourceContent/adContent/cardType',equals:139}}]}],['case']);
 assert.equal(selected.rules[0]!.patches[0]!.selector?.equals,139);assert.equal((selected.rules[0]!.body as any).cm.sourceContentItem[0].sourceContent.adContent.extra.card.title,'new title');
 assert.throws(()=>createScenario('p','wrong card type',[baseline.rule],[{ruleId:baseline.rule.id,patches:[{op:'replace',path:target,value:'new title',selector:{collection:'/cm/sourceContentItem',field:'/sourceContent/adContent/cardType',equals:48}}]}]),/exactly/);
 for(const bad of [{schemaHash:'other'},{requestComplete:false},{grpcStatus:'1'},{requestJson:{aid:'0'}},{contentType:'application/json'},{url:'https://grpc.biliapi.net/bilibili.app.viewunite.v1.View/PlayPause'}]){
   await writeFile(file,JSON.stringify({...flow,...bad}));await assert.rejects(baselineFromFlow(store,task,'discovery','abc123'));
 }
 await writeFile(file,JSON.stringify(flow));await writeFile(store.file('runs','discovery','network','flow_def456.json'),JSON.stringify({...flow,id:'def456',responseJson:{cm:{sourceContentItem:[]}}}));
 await assert.rejects(baselineFromFlow(store,task,'discovery','abc123'),/不同或不完整的响应/);
 await writeFile(store.file('runs','discovery','network','flow_def456.json'),JSON.stringify({...flow,id:'def456',url:flow.url+'?phase=async',responseJson:{cm:{sourceContentItem:[]}}}));
 await assert.rejects(baselineFromFlow(store,task,'discovery','abc123'),/不同或不完整的响应/);
 await writeFile(store.file('runs','discovery','network','flow_def456.json'),JSON.stringify({...flow,id:'def456',url:flow.url+'?phase=async',complete:false,responseJson:undefined}));
 await assert.rejects(baselineFromFlow(store,task,'discovery','abc123'),/不完整/);
 await assert.rejects(baselineFromFlow(store,{...task,projectId:'another'},'discovery','abc123'),/项目不一致/);
});
test('analysis separates quoted requirements from implementation guesses and rejects foreign evidence',async()=>{
 const store=await makeStore();const research=new Research(store);const task={id:'task',projectId:'p',sourceId:'s'};await store.put('sources','s',{hash:'h',topics:[{id:'r',text:'标题为空时隐藏标题区域。'}]});
 const input={summary:'source based',requirements:[{id:'r1',title:'空标题',basis:'specified',sourceId:'r',quote:'标题为空时隐藏标题区域。',expected:'隐藏标题区域'}]};assert.equal((await research.save(task,input)).requirements[0]!.basis,'specified');
 const envelope={...input,requirements:[{...input.requirements[0],sourceId:'s'}]};assert.equal((await research.save(task,envelope)).requirements[0]!.sourceId,'r');
 await assert.rejects(research.save(task,{...input,requirements:[{...input.requirements[0],expected:'显示红色按钮'}]}),/摘自/);
 await store.put('research','foreign',{id:'foreign',taskId:'other',projectId:'p'});await assert.rejects(research.save(task,{...input,evidenceIds:['foreign']}),/其他任务/);
});
test('source envelope alias is rejected when a quote matches multiple topics',async()=>{
 const store=await makeStore();const research=new Research(store);const task={id:'task',projectId:'p',sourceId:'s'};
 await store.put('sources','s',{hash:'h',topics:[{id:'first',text:'显示推荐入口'},{id:'second',text:'显示推荐入口'}]});
 await assert.rejects(research.save(task,{summary:'ambiguous',requirements:[{id:'r1',title:'推荐',basis:'specified',sourceId:'s',quote:'显示推荐入口',expected:'显示推荐入口'}]}),/唯一主题 ID/);
});
test('mission refuses an unavailable execution device before creating a source or task',async()=>{
 const store=await makeStore();await store.put('projects','p',ProjectSchema.parse({id:'p',name:'test',appId:'app.fixture'}));const service=new Service(store),call=service.call.bind(service);
 service.call=async(method,input)=>method==='app.preflight'?{connected:false,installed:false,reason:'设备已离线或平台与 App 不一致'}:call(method,input);
 try{await assert.rejects(service.call('mission.start',{projectId:'p',request:'verify UI',device,authorizeTaskTools:true}),/设备已离线/);assert.deepEqual(await store.keys('sources'),[]);assert.deepEqual(await store.keys('missions'),[]);}finally{await service.close();}
});
test('source reading rejects traversal, credential paths and symlink escape',async()=>{
 const store=await makeStore(),repo=await mkdtemp(path.join(os.tmpdir(),'mtest-repo-'));await writeFile(path.join(repo,'Feature.kt'),'val title = data.title\n');const outside=path.join(store.root,'outside.kt');await writeFile(outside,'private');await symlink(outside,path.join(repo,'Escape.kt'));
 const research=new Research(store);research.snapshot=async()=>({root:await realpath(repo),head:'fixture-head',branch:'fixture',changedFiles:[],scope:'unit-test'});
 const task={id:'task',projectId:'p'};const result=await research.read(task,'Feature.kt');assert.match(result.text,/data.title/);assert.ok(result.hash);
 for(const file of ['../outside.kt','.env.json','credentials.json','Escape.kt'])await assert.rejects(research.read(task,file));
});
test('exploration cannot inject acceptance checks and evidence read does not grant device mutation',async()=>{
 const store=await makeStore();await store.put('tasks','discover',{id:'discover',kind:'discover',status:'running',projectId:'p',device,captureNetwork:true,configureDeviceProxy:true,ownedRunIds:[]});
 const input:any={projectId:'p',device,checks:[{id:'fake-pass'}],scenarioId:'foreign',captureNetwork:false};await authorizeTask(store,'discover','session.start',input);assert.deepEqual(input.checks,[]);assert.equal(input.scenarioId,undefined);assert.equal(input.captureNetwork,true);
 await store.put('runs','discovery',{id:'discovery',projectId:'p'});await store.put('tasks','variant',{id:'variant',kind:'variants',status:'running',projectId:'p',missionId:'m',evidenceRunIds:['discovery']});
 await authorizeTask(store,'variant','run.flow',{runId:'discovery'});await assert.rejects(authorizeTask(store,'variant','session.act',{runId:'discovery'}),/授权范围/);
});
test('analyze task completion requires its own source-bound report',async()=>{
 const store=await makeStore(),service=new Service(store);await store.put('tasks','task',{id:'task',kind:'analyze',status:'running',projectId:'p',sourceId:'s'});await store.put('analyses','wrong',{id:'wrong',taskId:'other',sourceId:'s'});await assert.rejects(service.call('host.complete',{_taskId:'task',taskId:'task',analysisId:'wrong',summary:'done'}),/不属于/);await service.close();
});

test('variant completion cannot reuse a scene from another task even within the same project',async()=>{
 const store=await makeStore(),service=new Service(store);await store.put('tasks','task',{id:'task',kind:'variants',status:'running',projectId:'p',ownedScenarioIds:['own']});await store.put('scenarios','foreign',{id:'foreign',projectId:'p'});
 await assert.rejects(service.call('host.complete',{_taskId:'task',taskId:'task',scenarioIds:['foreign'],summary:'done'}),/本任务/);await service.close();
});

test('cancellation during preparation leaves no pending child that can run later',async()=>{
 const store=await makeStore();await store.put('projects','p',ProjectSchema.parse({id:'p',name:'fixture',appId:'app.test'}));
 let release!:()=>void,entered!:()=>void;const ready=new Promise<void>(r=>entered=r),gate=new Promise<void>(r=>release=r);let starts=0;
 const missions=new Missions(store,{async prepare(input){entered();await gate;const t={...input,id:'prepared',status:'pending'};await store.put('tasks','prepared',t);return t;},async start(){starts++;},async wait(){},cancel(){},async devices(){return[]}});
 const m=await missions.start({projectId:'p',sourceId:'s',request:'fixture',autoData:true,captureNetwork:true,allowAccountActions:false,maxCases:6});await ready;const cancelling=missions.cancel(m.id);release();const result=await cancelling;assert.equal(result.status,'cancelled');assert.equal(starts,0);assert.equal((await store.get<any>('tasks','prepared')).status,'blocked');
});

test('visual evidence carries actual earlier frames and frozen input facts, never operator verdicts',async()=>{
 const {visualEvidence}=await import('../visual-review.js');const store=await makeStore();await store.put('runs/run','contract',{scenario:{hash:'frozen',rules:[{id:'r',body:{subcard:{url:'bilibili://video/123'}}}],patches:[]},case:{design:{dataGoal:'match the frozen target'}}});
 await store.event('run','observation',{id:'before',at:'before',screenshot:'runs/run/before.png'});await store.event('run','observation',{id:'foreign',screenshot:'runs/another/foreign.png'});await store.event('run','decision',{claimedVerdict:'passed',message:'operator claim'});
 const packet=await visualEvidence(store,'run',{id:'now',at:'now',deviceId:'d',appId:'app',width:100,height:100,tree:'',elements:[],screenshot:'image'});
 assert.deepEqual(packet.previous.map(x=>x.id),['before']);assert.equal(packet.facts[0].body.subcard.url,'bilibili://video/123');assert.equal(packet.scenarioHash,'frozen');assert.equal(JSON.stringify(packet).includes('operator claim'),false);
 assert.equal('dataGoal' in packet,false,'case preparation and later checkpoints cannot extend a visual assertion');
 assert.equal(JSON.stringify(packet).includes('match the frozen target'),false);
});


test('unavailable generated data does not prevent independently executable live cases',async()=>{
 const f=await fixture(true,false,true);const m=await f.missions.start(f.input);await f.missions.wait(m.id);const result=await f.store.get<any>('missions',m.id);
 assert.equal(result.status,'partial');assert.equal(result.verdict,'inconclusive');assert.deepEqual(f.phases,['analyze','plan','discover','variants','run']);assert.equal((await f.store.get<any>('suites',result.executionSuiteId)).cases.length,1);assert.equal((await f.store.get<any>('suites','designed')).cases.length,2);assert.ok(result.gaps.some((g:string)=>g.includes('边界')));
});


test('account permissions cannot silently move from the original phone to another device',async()=>{
 const f=await fixture(false);const m=await f.missions.start({...f.input,allowAccountActions:true});await f.missions.wait(m.id);const other={...device,id:'different-phone'};f.online(other);await assert.rejects(f.missions.resume(m.id,other),/不能自动转移/);const saved=await f.store.get<any>('missions',m.id);assert.equal(saved.status,'waiting_device');assert.equal(saved.device.id,device.id);assert.deepEqual(f.phases,['analyze','plan']);
});

test('design-only task cannot resume on a different platform',async()=>{
 const f=await fixture(false);const m=await f.missions.start({...f.input,device:undefined});await f.missions.wait(m.id);
 const wrong={...device,id:'other-platform',platform:'ios' as const};f.online(wrong);
 await assert.rejects(f.missions.resume(m.id,wrong),/平台不一致/);
 assert.equal((await f.store.get<any>('missions',m.id)).status,'waiting_device');
 assert.deepEqual(f.phases,['analyze','plan']);
});

test('iOS design-only task rejects network and Mock options before persisting a mission',async()=>{
 const f=await fixture(false);await f.store.put('projects','p',ProjectSchema.parse({id:'p',name:'iOS fixture',appId:'app.fixture',platform:'ios'}));
 await assert.rejects(f.missions.start({...f.input,device:undefined}),/无网络采集、无 Mock/);
 assert.equal((await f.store.list<any>('missions')).length,0);
});

test('saved input scenes bypass online discovery but still generate case-bound variants',async()=>{
 const f=await fixture();const scene=createScenario('p','saved data',[RuleSchema.parse({id:'seed',host:'api.test',path:'/feed',method:'GET',body:{title:'existing'}})]);await f.store.put('scenarios',scene.id,scene,true);
 const m=await f.missions.start({...f.input,seedScenarioIds:[scene.id]});await f.missions.wait(m.id);const result=await f.store.get<any>('missions',m.id);
 assert.deepEqual(f.phases,['analyze','plan','variants','run']);assert.equal(result.status,'completed');assert.equal(result.scenarioIds.length,1);assert.deepEqual(result.discoveryRunIds,[]);
 const variant=(await f.store.list<any>('tasks')).find(t=>t.kind==='variants');assert.equal(variant.rules[0].id,'seed');assert.match(variant.request,/无需重新抓取/);
});


test('alternative supplied scenes stay separate instead of colliding as one active ruleset',async()=>{
 const f=await fixture();const inputs=[];
 for(const title of ['first','second']){const scene=createScenario('p',title,[RuleSchema.parse({id:'shared-rule',host:'api.test',path:'/feed',method:'GET',body:{title}})]);await f.store.put('scenarios',scene.id,scene,true);inputs.push(scene.id);}
 const m=await f.missions.start({...f.input,seedScenarioIds:inputs});await f.missions.wait(m.id);
 assert.deepEqual(f.phases,['analyze','plan','variants','run']);const variant=(await f.store.list<any>('tasks')).find(t=>t.kind==='variants');assert.deepEqual(variant.rules,[]);assert.deepEqual(variant.seedScenarioIds,inputs);assert.match(variant.request,/不要把不同变体/);
});
