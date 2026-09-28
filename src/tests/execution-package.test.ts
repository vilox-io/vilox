import {coldStartForCase} from '../case-startup.js';
import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,writeFile} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {Store,id,digest} from '../store.js';
import {ProjectSchema,SuiteSchema,RuleSchema,type Device} from '../contracts.js';
import {freezeExecution,verifyExecution,readExecution} from '../execution-package.js';
import {createScenario} from '../scenarios.js';
import {Missions,type Mission} from '../missions.js';
import {missionReview} from '../mission-review.js';
import {Service} from '../service.js';

const device:Device={id:'fixture-phone',name:'unit test only',platform:'android',kind:'physical',status:'device'};
async function fixture(){
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-replay-')));await store.init();
 const project=ProjectSchema.parse({id:'p',name:'unit fixture',appId:'fixture.app'});await store.put('projects',project.id,project);
 await store.put('sources','source',{hash:'source-version',name:'fixture',topics:[{id:'req',text:'required'}],images:{}});
 const suite=SuiteSchema.parse({id:'suite',projectId:'p',title:'data variants',sourceHash:'source-version',sourceName:'fixture',createdAt:'2026-09-26',cases:['a','b','live'].map(key=>({id:key,title:key,goal:'verify '+key,steps:['open'],sourceIds:['req'],checks:[{id:'check',kind:'ui_text',expected:key,description:'text is '+key,sourceIds:['req']}],design:{basis:'requirement',category:'normal',rationale:'fixture source',dataStrategy:key==='live'?'live':'generated',dataGoal:'fixture'}})),coverage:[{sourceId:'req',caseIds:['a','b','live'],reason:'fixture',disposition:'covered'}]});
 await store.put('suites',suite.id,suite,true);
 const rule=RuleSchema.parse({id:'rule',host:'fixture.test',path:'/feed',method:'GET',body:{title:'baseline'}});
 const s1=createScenario('p','empty',[rule],[{ruleId:'rule',patches:[{op:'replace',path:'/title',value:''}]}],['a','b']);
 const s2=createScenario('p','long',[rule],[{ruleId:'rule',patches:[{op:'replace',path:'/title',value:'long value'}]}],['a']);
 for(const s of [s1,s2])await store.put('scenarios',s.id,s,true);
 const pkg=await freezeExecution(store,project,'source',suite,[s1,s2],true,false);
 const original:Mission={id:'original',projectId:'p',sourceId:'source',request:'unit test',createdAt:'2026-09-26',ownerPid:0,status:'completed',stage:'report',device,autoData:true,captureNetwork:true,allowAccountActions:false,maxCases:12,suiteId:suite.id,executionSuiteId:suite.id,executionPackageId:pkg.id,taskIds:[],discoveryRunIds:[],runIds:[],scenarioIds:[s1.id,s2.id],verdict:'failed',gaps:[],timeline:[]};
 await store.put('missions',original.id,original);
 return{store,project,suite,s1,s2,pkg,original};
}
test('Mock replay selects a case with all its original variants and creates new evidence without replanning',async()=>{
 const f=await fixture(),phases:string[]=[];
 const missions=new Missions(f.store,{async prepare(input){phases.push(input.kind);const t={...input,id:id('task'),status:'pending'};await f.store.put('tasks',t.id,t);return t},async start(key){const t=await f.store.get<any>('tasks',key);const pkg=await verifyExecution(f.store,t.executionPackageId,f.project);assert.equal(t.captureNetwork,true);assert.equal(t.configureDeviceProxy,true);assert.equal(t.coldStart,false);assert.equal(t.startupPolicy,'case');assert.equal(coldStartForCase(pkg.suite.cases[0]!,{requested:t.coldStart,scoped:true}),true);assert.deepEqual(pkg.suite.cases.map(c=>c.id),['a']);assert.equal(pkg.scenarios.length,2);await f.store.put('tasks',key,{...t,status:'completed',ownedRunIds:[],verdict:'passed',summary:'unit executor'});},async wait(){},cancel(){},async devices(){return[device]}});
 const next=await missions.replay('original',device,{caseIds:['a']});await missions.wait(next.id);
 const completed=await f.store.get<Mission>('missions',next.id),pkg=await readExecution(f.store,completed.executionPackageId!);
 assert.deepEqual(phases,['run']);assert.equal(completed.parentMissionId,'original');assert.equal(pkg.parentPackageId,f.pkg.id);assert.equal(completed.status,'completed');
 assert.deepEqual(pkg.scenarios.map(s=>digest(s.rules)).sort(),[digest(f.s1.rules),digest(f.s2.rules)].sort());
 assert.ok(pkg.scenarios.every(s=>s.caseIds.length===1&&s.caseIds[0]==='a'));
 assert.deepEqual(await f.store.get('missions','original'),f.original);assert.deepEqual(await f.store.get('scenarios',f.s1.id),f.s1);
});
test('execution package rejects duplicate scope and remains the historical source of run identity',async()=>{
 const f=await fixture();await assert.rejects(freezeExecution(f.store,f.project,'source',f.suite,[f.s1,f.s1],true,false),/场景 ID 重复/);
 await f.store.put('missions','original',{...f.original,runIds:['r1']});
 await f.store.put('runs','r1',{id:'r1',projectId:'p',suiteId:'suite',device,startedAt:'r1',status:'completed',verdict:'passed',results:[{caseId:'a',scenarioId:f.s1.id,status:'completed',verdict:'passed',checks:[{checkId:'check',verdict:'passed',description:'test',actual:'value',reason:'fixture',evidenceIds:[]}]}]});
 await f.store.put('scenarios',f.s1.id,{...f.s1,notes:'later external edit'});
 const changedSuite={...f.suite,cases:f.suite.cases.map(c=>c.id==='a'?{...c,checks:c.checks.map(check=>({...check,expected:'changed'}))}:c)};await f.store.put('suites','suite',changedSuite);
 const result=await missionReview(f.store,'original');const reviewed=result.items.find(item=>item.id==='a::'+f.s1.id);assert.equal(reviewed?.state,'passed');assert.equal(reviewed?.testCase.checks[0]?.expected,'a');
 await assert.rejects(verifyExecution(f.store,f.pkg.id,f.project),/冻结用例被修改/);
});
test('replay rejects altered frozen data, source and schema before dispatch',async()=>{
 const f=await fixture();await f.store.put('scenarios',f.s1.id,{...f.s1,notes:'changed'});await assert.rejects(verifyExecution(f.store,f.pkg.id,f.project),/Mock 被修改/);
 await f.store.put('scenarios',f.s1.id,f.s1);await f.store.put('sources','source',{hash:'source-version',topics:[]});await assert.rejects(verifyExecution(f.store,f.pkg.id,f.project),/来源已变化/);
 const g=await fixture();const file=g.store.file('descriptor.json');await writeFile(file,'original');const p={...g.project,schemaPath:file};const pkg=await freezeExecution(g.store,p,'source',g.suite,[g.s1,g.s2],true,false);await writeFile(file,'changed');await assert.rejects(verifyExecution(g.store,pkg.id,p),/PB 协议已改变/);
});
test('replay requires a fresh account decision and the original device; foreign case IDs cannot expand scope',async()=>{
 const f=await fixture();const pkg=await freezeExecution(f.store,f.project,'source',f.suite,[f.s1,f.s2],true,true);await f.store.put('missions','original',{...f.original,executionPackageId:pkg.id,allowAccountActions:true});
 const missions=new Missions(f.store,{async prepare(){throw Error('must not dispatch')},async start(){},async wait(){},cancel(){},async devices(){return[device]}});
 await assert.rejects(missions.replay('original',device),/账号操作/);
 await assert.rejects(missions.replay('original',{...device,id:'other'},{allowAccountActions:true}),/原任务设备/);
 await assert.rejects(missions.replay('original',device,{allowAccountActions:true,caseIds:['foreign']}),/冻结执行范围/);
});
test('historical records with missing artifacts stay viewable, blocked and non-replayable',async()=>{
 const f=await fixture();await f.store.put('missions','original',{...f.original,executionPackageId:'missing-package',scenarioIds:['deleted-scenario'],runIds:['deleted-run']});
 const result=await missionReview(f.store,'original');assert.equal(result.mission.id,'original');assert.equal(result.items.length,3);assert.equal(result.counts.passed,0);assert.equal(result.items.find(item=>item.caseId==='a')?.state,'blocked');assert.equal(result.replay.available,false);assert.equal(result.replay.selectable,false);assert.ok(result.gaps.some(gap=>gap.includes('冻结执行包')));assert.ok(result.gaps.some(gap=>gap.includes('deleted-scenario')));assert.ok(result.gaps.some(gap=>gap.includes('deleted-run')));
});
test('review reports missing suite, analysis, scenario, run and package references',async()=>{
 const f=await fixture();await f.store.put('missions','original',{...f.original,executionPackageId:undefined,suiteId:'deleted-suite',executionSuiteId:'deleted-execution',analysisId:'deleted-analysis',scenarioIds:['deleted-scene'],runIds:['deleted-run']});
 const review=await missionReview(f.store,'original');assert.equal(review.items.length,0);for(const id of ['deleted-suite','deleted-execution','deleted-analysis','deleted-scene','deleted-run'])assert.ok(review.gaps.some(gap=>gap.includes(id)),`expected an explicit gap for ${id}`);
});
test('successful historical results with missing or mismatched scenario attribution never count as real passes',async()=>{
 const f=await fixture();await f.store.put('runs','ambiguous',{id:'ambiguous',projectId:'p',suiteId:'suite',device,startedAt:'ambiguous',status:'completed',verdict:'passed',results:[{caseId:'a',scenarioId:'deleted-scene',status:'completed',verdict:'passed',checks:[]},{caseId:'a',scenarioId:null,status:'completed',verdict:'passed',checks:[]}]});
 await f.store.put('missions','original',{...f.original,runIds:['ambiguous']});const review=await missionReview(f.store,'original');assert.equal(review.counts.passed,0);assert.equal(review.items.filter(item=>item.id.includes('unresolved')).length,2);assert.ok(review.items.some(item=>item.id.includes('unresolved')&&item.state==='inconclusive'));assert.ok(review.gaps.some(gap=>gap.includes('deleted-scene')));
 const legacy=await fixture();await legacy.store.put('missions','original',{...legacy.original,executionPackageId:undefined,scenarioIds:[],runIds:['live-unknown']});await legacy.store.put('runs','live-unknown',{id:'live-unknown',projectId:'p',suiteId:'suite',device,startedAt:'live-unknown',status:'completed',verdict:'passed',results:[{caseId:'a',scenarioId:null,status:'completed',verdict:'passed',checks:[]}]});const oldReview=await missionReview(legacy.store,'original');assert.equal(oldReview.counts.passed,0);assert.ok(oldReview.items.some(item=>item.id.includes('unresolved')&&item.state==='inconclusive'));
});
test('review preserves failed, blocked and result-less attempts, counts missing variants and excludes exploration',async()=>{
 const f=await fixture();const check=(verdict:'passed'|'failed')=>({checkId:'check',verdict,description:'test',actual:'value',reason:'fixture',evidenceIds:[]});
 for(const [key,verdict] of [['r1','failed'],['r2','passed']] as const)await f.store.put('runs',key,{id:key,projectId:'p',suiteId:'suite',device,startedAt:key,status:'completed',verdict,results:[{caseId:'a',scenarioId:f.s1.id,status:'completed',verdict,checks:[check(verdict)]}]});
 await f.store.put('runs','r3',{id:'r3',projectId:'p',suiteId:'suite',device,startedAt:'r3',status:'completed',verdict:'passed',results:[{caseId:'live',scenarioId:null,status:'completed',verdict:'passed',checks:[]}]});
 await f.store.put('runs','r4',{id:'r4',projectId:'p',suiteId:'suite',caseId:'b',device,startedAt:'r4',status:'blocked',verdict:'blocked',results:[],error:'driver failed before checks'});
 await f.store.put('runs/r4','contract',{case:{id:'b'},scenario:{id:f.s1.id}},true);
 await f.store.put('runs','r5',{id:'r5',projectId:'p',suiteId:'suite',caseId:'b',device,startedAt:'r5',status:'completed',verdict:'passed',results:[]});
 await f.store.put('runs/r5','contract',{case:{id:'b'},scenario:{id:f.s1.id}},true);
 await f.store.put('runs','explore',{id:'explore',projectId:'p',suiteId:'host-session',device,startedAt:'r0',status:'completed',verdict:'passed',results:[]});
 await f.store.put('missions','original',{...f.original,runIds:['r1','r2','r3','r4','r5'],discoveryRunIds:['explore'],gaps:['unverified source']});
 const result=await missionReview(f.store,'original');assert.equal(result.items.length,4);assert.equal(result.counts.failed,1);assert.equal(result.counts.blocked,1);assert.equal(result.counts.not_run,1);assert.equal(result.counts.inconclusive,1);assert.equal(result.counts.passed,0);const blockedVariant=result.items.find(item=>item.id==='b::'+f.s1.id)!;assert.equal(blockedVariant.state,'blocked');assert.deepEqual(blockedVariant.attempts.map(attempt=>attempt.state),['blocked','inconclusive']);assert.equal(result.items[0]!.attempts.length,2);assert.equal(result.explorationRuns.length,1);assert.deepEqual(result.gaps,['unverified source']);
});
test('host.start revalidates frozen package and task scope before authorization or process start',async()=>{
 const f=await fixture(),service=new Service(f.store);const task=await service.call('host.prepare',{projectId:'p',sourceId:'source',kind:'run',suiteId:'suite',scenarioIds:[f.s1.id,f.s2.id],captureNetwork:true,configureDeviceProxy:true,device});
 let starts=0;service.host.start=async()=>{starts++;return task.id};
 await f.store.put('tasks',task.id,{...task,scenarioIds:[f.s1.id]});await assert.rejects(service.call('host.start',{taskId:task.id,authorizeTaskTools:true}),/执行任务与冻结包不一致/);assert.equal((await f.store.get<any>('tasks',task.id)).toolsAuthorizedAt,undefined);assert.equal(starts,0);
 await f.store.put('tasks',task.id,task);await f.store.put('scenarios',f.s1.id,{...f.s1,notes:'changed before host start'});await assert.rejects(service.call('host.start',{taskId:task.id,authorizeTaskTools:true}),/Mock 被修改/);assert.equal((await f.store.get<any>('tasks',task.id)).toolsAuthorizedAt,undefined);assert.equal(starts,0);await service.close();
});
test('host task freezes inputs and checks package integrity again before session creation',async()=>{
 const f=await fixture(),service=new Service(f.store);
 const task=await service.call('host.prepare',{projectId:'p',sourceId:'source',kind:'run',suiteId:'suite',scenarioIds:[f.s1.id,f.s2.id],captureNetwork:true,configureDeviceProxy:true,device});
 assert.ok(task.executionPackageId);await f.store.put('tasks',task.id,{...task,status:'running'});
 await f.store.put('suites','suite',{...f.suite,title:'tampered'});
 await assert.rejects(service.call('session.case',{_taskId:task.id,suiteId:'suite',caseId:'a',scenarioId:f.s1.id,device}),/冻结用例被修改/);
 assert.deepEqual(await f.store.keys('runs'),[]);await service.close();
});
test('mission review recognizes only contract-bound host capture-only scenarios',async()=>{
 const check={checkId:'check',verdict:'passed' as const,description:'fixture',actual:'live',reason:'fixture',evidenceIds:[]};
 const f=await fixture(),liveCase=f.suite.cases.find(c=>c.id==='live')!,capture=createScenario('p','全程网络采集',[]);
 await f.store.put('runs','capture-result',{id:'capture-result',projectId:'p',suiteId:'suite',device,startedAt:'capture-result',status:'completed',verdict:'passed',results:[{caseId:'live',scenarioId:capture.id,status:'completed',verdict:'passed',checks:[check]}]});
 await f.store.put('runs/capture-result','contract',{project:f.project,case:liveCase,scenario:capture},true);
 await f.store.put('missions','original',{...f.original,runIds:['capture-result']});
 const resultReview=await missionReview(f.store,'original');assert.equal(resultReview.items.find(item=>item.id==='live::live')?.state,'passed');assert.equal(resultReview.items.some(item=>item.id.includes('unresolved')),false);
 const empty=await fixture(),emptyCase=empty.suite.cases.find(c=>c.id==='live')!,emptyCapture=createScenario('p','全程网络采集',[]);
 await empty.store.put('runs','capture-no-result',{id:'capture-no-result',projectId:'p',suiteId:'suite',caseId:'live',device,startedAt:'capture-no-result',status:'completed',verdict:'passed',results:[]});
 await empty.store.put('runs/capture-no-result','contract',{project:empty.project,case:emptyCase,scenario:emptyCapture},true);
 await empty.store.put('missions','original',{...empty.original,runIds:['capture-no-result']});
 const emptyReview=await missionReview(empty.store,'original'),live=emptyReview.items.find(item=>item.id==='live::live')!;assert.equal(live.attempts.length,1);assert.equal(live.attempts[0]?.resultIndex,null);assert.equal(live.state,'inconclusive');assert.equal(emptyReview.items.some(item=>item.id.includes('unresolved')),false);
});
test('unknown or missing nonempty scenarios stay inconclusive and untrusted capture contracts are rejected',async()=>{
 const f=await fixture(),liveCase=f.suite.cases.find(c=>c.id==='live')!,capture=createScenario('p','unknown empty scene',[]),mock=createScenario('p','unknown mock scene',[f.s1.rules[0]!]);
 const passing={checkId:'check',verdict:'passed' as const,description:'fixture',actual:'live',reason:'fixture',evidenceIds:[]};
 await f.store.put('runs','foreign-capture',{id:'foreign-capture',projectId:'p',suiteId:'suite',device,startedAt:'foreign-capture',status:'completed',verdict:'passed',results:[{caseId:'live',scenarioId:capture.id,status:'completed',verdict:'passed',checks:[passing]}]});
 await f.store.put('runs/foreign-capture','contract',{project:{...f.project,id:'foreign'},case:liveCase,scenario:capture},true);
 await f.store.put('runs','missing-attribution',{id:'missing-attribution',projectId:'p',suiteId:'suite',device,startedAt:'missing-attribution',status:'completed',verdict:'passed',results:[{caseId:'live',scenarioId:null,status:'completed',verdict:'passed',checks:[passing]}]});
 await f.store.put('runs/missing-attribution','contract',{project:f.project,case:liveCase,scenario:mock},true);
 await f.store.put('runs','unknown-mock-no-result',{id:'unknown-mock-no-result',projectId:'p',suiteId:'suite',caseId:'live',device,startedAt:'unknown-mock-no-result',status:'completed',verdict:'passed',results:[]});
 await f.store.put('runs/unknown-mock-no-result','contract',{project:f.project,case:liveCase,scenario:mock},true);
 await f.store.put('missions','original',{...f.original,runIds:['foreign-capture','missing-attribution','unknown-mock-no-result']});
 const review=await missionReview(f.store,'original'),unresolved=review.items.filter(item=>item.id.includes('unresolved'));assert.equal(unresolved.length,3);assert.ok(unresolved.every(item=>item.state==='inconclusive'));assert.equal(review.counts.passed,0);
});
test('recorded check failures and run-level failures cannot be hidden by a passing result',async()=>{
 const f=await fixture(),check=(verdict:'passed'|'failed')=>({checkId:'check',verdict,description:'fixture',actual:'value',reason:'fixture',evidenceIds:[]});
 await f.store.put('runs','check-failed',{id:'check-failed',projectId:'p',suiteId:'suite',device,startedAt:'check-failed',status:'completed',verdict:'passed',results:[{caseId:'a',scenarioId:f.s1.id,status:'completed',verdict:'passed',checks:[check('failed')]}]});
 await f.store.put('runs','run-failed',{id:'run-failed',projectId:'p',suiteId:'suite',device,startedAt:'run-failed',status:'completed',verdict:'failed',results:[{caseId:'a',scenarioId:f.s1.id,status:'completed',verdict:'passed',checks:[check('passed')]}]});
 for(const [id,status] of [['blocked-failed','blocked'],['cancelled-failed','cancelled']] as const){await f.store.put('runs',id,{id,projectId:'p',suiteId:'suite',caseId:'b',device,startedAt:id,status,verdict:'failed',results:[]});await f.store.put(`runs/${id}`,'contract',{case:f.suite.cases.find(c=>c.id==='b'),scenario:f.s1},true);}
 await f.store.put('missions','original',{...f.original,runIds:['check-failed','run-failed','blocked-failed','cancelled-failed']});
 const review=await missionReview(f.store,'original'),a=review.items.find(item=>item.id==='a::'+f.s1.id)!,b=review.items.find(item=>item.id==='b::'+f.s1.id)!;
 assert.ok(a.attempts.some(attempt=>attempt.runId==='check-failed'&&attempt.state==='failed'));assert.ok(a.attempts.some(attempt=>attempt.runId==='run-failed'&&attempt.state==='inconclusive'));assert.ok(b.attempts.filter(attempt=>attempt.runId==='blocked-failed'||attempt.runId==='cancelled-failed').every(attempt=>attempt.state==='failed'));
});
