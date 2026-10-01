import test from 'node:test';import assert from 'node:assert/strict';
import {validateRequirementCoverage,requirementGaps,subsetRequirementCoverage} from '../requirement-coverage.js';
const analysis={requirements:[{id:'visible',sourceId:'request',basis:'specified'},{id:'editable',sourceId:'request',basis:'specified'}]};
const suite=()=>({cases:[{id:'search',checks:[{id:'shown',sourceIds:['request']},{id:'edit',sourceIds:['request']}]}],requirementCoverage:[{requirementId:'visible',disposition:'covered',reason:'shown',checks:[{caseId:'search',checkId:'shown'}]},{requirementId:'editable',disposition:'covered',reason:'editable',checks:[{caseId:'search',checkId:'edit'}]}]}) as any;
test('each specified analysis requirement must have a real source-bound check or explicit gap',()=>{
 const s=suite();validateRequirementCoverage(s,analysis);assert.deepEqual(requirementGaps(s),[]);
 s.requirementCoverage.pop();assert.throws(()=>validateRequirementCoverage(s,analysis),/逐项映射/);
});
test('missing, foreign and duplicated checkpoint mappings are rejected',()=>{
 for(const change of [(s:any)=>s.requirementCoverage[0].checks[0].checkId='missing',(s:any)=>s.cases[0].checks[0].sourceIds=['other'],(s:any)=>s.requirementCoverage[0].checks.push({...s.requirementCoverage[0].checks[0]})]){const s=suite();change(s);assert.throws(()=>validateRequirementCoverage(s,analysis));}
});
test('deferral is retained as an explicit gap, never a covered empty row',()=>{
 const s=suite();s.requirementCoverage[0]={requirementId:'visible',disposition:'deferred',reason:'no observable evidence',checks:[]};validateRequirementCoverage(s,analysis);assert.match(requirementGaps(s)[0]!,/visible.*no observable evidence/);
 s.requirementCoverage[0].disposition='covered';assert.throws(()=>validateRequirementCoverage(s,analysis),/不一致/);
});
test('batch mapping covers only specified requirements in its assigned source scope',()=>{
 const s=suite();validateRequirementCoverage(s,{requirements:[...analysis.requirements,{id:'other',sourceId:'elsewhere',basis:'specified'}]},['request']);
 assert.throws(()=>validateRequirementCoverage(s,{requirements:[...analysis.requirements,{id:'other',sourceId:'elsewhere',basis:'specified'}]}),/逐项映射/);
});

test('selecting a subset never retains a covered pointer to an omitted case',()=>{
 const original=suite(),rows=subsetRequirementCoverage(original,[]);assert.ok(rows?.every(r=>r.disposition==='deferred'&&r.checks.length===0));assert.equal(original.requirementCoverage[0].disposition,'covered');
});

test('frozen replay preserves inherited and explicitly deferred requirements despite green executed checks',async()=>{
 const {mkdtemp}=await import('node:fs/promises'),os=await import('node:os'),path=await import('node:path');
 const {Store,id}=await import('../store.js'),{ProjectSchema,SuiteSchema}=await import('../contracts.js'),{freezeExecution}=await import('../execution-package.js'),{Missions}=await import('../missions.js');
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-replay-gaps-')));await store.init();const project=ProjectSchema.parse({id:'p',name:'test',appId:'tv.danmaku.bili'});await store.put('projects','p',project);await store.put('sources','source',{hash:'h'});
 const suite=SuiteSchema.parse({id:'s',projectId:'p',title:'s',sourceHash:'h',sourceName:'s',createdAt:'now',coverage:[],requirementCoverage:[{requirementId:'visible',disposition:'deferred',reason:'missing observation',checks:[]}],cases:[{id:'c',title:'c',goal:'c',steps:['verify'],checks:[{id:'check',kind:'ui_text',description:'text',expected:'text'}]}]});await store.put('suites','s',suite);const pkg=await freezeExecution(store,project,'source',suite,[],false,false);
 const device={id:'sim',name:'sim',platform:'android',kind:'simulator',status:'device'} as const;
 await store.put('missions','original',{id:'original',projectId:'p',sourceId:'source',executionSuiteId:'s',executionPackageId:pkg.id,status:'completed',device,request:'verify',gaps:['source question'],runIds:[],scenarioIds:[],taskIds:[],timeline:[]});
 const missions=new Missions(store,{prepare:async input=>{const t={...input,id:id('task')};await store.put('tasks',t.id,t);return t},start:async key=>{const t=await store.get<any>('tasks',key);await store.put('tasks',key,{...t,status:'completed',verdict:'passed',ownedRunIds:[]})},wait:async()=>{},cancel:()=>{},devices:async()=>[device]});
 try{const child=await missions.replay('original',device);await missions.wait(child.id);const saved=await store.get<any>('missions',child.id);assert.equal(saved.status,'partial');assert.equal(saved.verdict,'inconclusive');assert.ok(saved.gaps.includes('source question'));assert.ok(saved.gaps.some((g:string)=>g.includes('visible')));}finally{await missions.close()}
});
