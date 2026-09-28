import test from 'node:test';import assert from 'node:assert/strict';
import {coldStartForCase} from '../case-startup.js';import {CaseSchema} from '../contracts.js';
const base={id:'c',title:'展示',goal:'核对展示',steps:['刷新并核对当前数据'],checks:[{id:'c',kind:'ui_text',description:'标题',expected:'广告'}],sourceIds:['requirement']};
test('startup policy is source-bound and cannot weaken a required cold start',()=>{
 const reuse=CaseSchema.parse({...base,execution:{launch:'reuse',reason:'需求检查当前广告展示，先刷新当前场景',sourceIds:['requirement']}});
 const restart=CaseSchema.parse({...base,execution:{launch:'restart',reason:'需求指定冷启曝光',sourceIds:['requirement']}});
 assert.equal(coldStartForCase(reuse,{scoped:true}),false);assert.equal(coldStartForCase(restart,{requested:false,scoped:true}),true);assert.equal(coldStartForCase(reuse,{requested:true}),true);
 assert.equal(CaseSchema.safeParse({...base,execution:{launch:'reuse',reason:'unbound',sourceIds:['missing']}}).success,false);
});
test('old scoped plans retain isolation without adding fields or changing their frozen content',()=>{
 const old=CaseSchema.parse(base);assert.equal(old.execution,undefined);assert.equal(coldStartForCase(old,{scoped:true}),true);assert.equal(coldStartForCase(old),false);assert.equal(coldStartForCase(old,{scoped:true,legacyColdStart:false}),false);
});

test('new product planning tasks must declare lifecycle while legacy imports stay compatible',async()=>{
 const {mkdtemp}=await import('node:fs/promises'),os=await import('node:os'),path=await import('node:path');const {Store}=await import('../store.js'),{Service}=await import('../service.js');
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-case-policy-'))),service=new Service(store);await service.init();
 try{await service.call('project.save',{id:'p',name:'fixture',appId:'app.test'});await store.put('sources','source',{name:'fixture',hash:'hash',topics:[{id:'requirement',text:'展示'}],images:{}});await store.put('tasks','task',{id:'task',status:'running',kind:'plan',projectId:'p',sourceId:'source',startupPolicy:'case'});
 const suite={id:'suite',projectId:'p',title:'fixture',sourceHash:'hash',sourceName:'fixture',createdAt:'2026-09-27',cases:[base],coverage:[{sourceId:'requirement',caseIds:['c'],reason:'fixture'}]};
 await assert.rejects(service.call('suite.import',{_taskId:'task',sourceId:'source',suite}),/启动策略/);
 const result=await service.call('suite.import',{_taskId:'task',sourceId:'source',suite:{...suite,cases:[{...base,execution:{launch:'reuse',reason:'不依赖启动过程',sourceIds:['requirement']}}]}});assert.equal(result.cases[0].execution.launch,'reuse');
 }finally{await service.close();}
});
