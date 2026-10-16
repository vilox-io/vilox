import assert from 'node:assert/strict';
import {mkdtemp, rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import {RuleSchema, ScenarioSchema, createScenario, digest, getField, patchValue, pointerParts, validateScenario, type MockRule} from '@vilox/wright';
import {z} from 'zod';
import {parseMockJson} from '../mock-intake.js';
import {Service} from '../service.js';
import {Store} from '../store.js';

const invalidKeys=['keyword','','#/keyword','/a~','/a~2'];
const rule=(requestFields:Record<string,unknown>={}):MockRule=>RuleSchema.parse({id:'search-rule',host:'grpc.example.com',path:'/example.Search/SearchAll',protocol:'grpc',body:{keyword:'Vilox'},requestFields});
const invalidRule=(key:string)=>({...rule({'/keyword':'Vilox'}),requestFields:{'/keyword':'Vilox',[key]:'Vilox'}});
function hasIssue(error:unknown,expectedPath:(string|number)[]){
  assert.ok(error instanceof z.ZodError);
  assert.ok(error.issues.some(issue=>JSON.stringify(issue.path)===JSON.stringify(expectedPath)),JSON.stringify(error.issues));
  return true;
}

await test('RuleSchema rejects malformed request pointers at the original key without repairing dual predicates',()=>{
  for(const key of invalidKeys){
    const input=invalidRule(key),parsed=RuleSchema.safeParse(input);
    assert.equal(parsed.success,false,key);
    if(!parsed.success)hasIssue(parsed.error,['requestFields',key]);
    assert.throws(()=>RuleSchema.parse(input),error=>hasIssue(error,['requestFields',key]));
    assert.deepEqual(Object.keys(input.requestFields),['/keyword',key]);
  }
});

await test('ScenarioSchema and scenario materialization reject malformed pointers before content hashing',()=>{
  const scene=createScenario('mock-project','Search',[rule()],[],['search-case']);
  for(const key of invalidKeys){
    const invalid={...scene,rules:[rule(),{...invalidRule(key),id:'second-rule'}]};
    assert.throws(()=>ScenarioSchema.parse(invalid),error=>hasIssue(error,['rules',1,'requestFields',key]));
    assert.throws(()=>validateScenario(invalid),error=>hasIssue(error,['rules',1,'requestFields',key]));
    assert.throws(()=>createScenario('mock-project','Search',[invalidRule(key)]),error=>hasIssue(error,['requestFields',key]));
  }
});

await test('lawful pointer bytes and materialization hashes remain stable without URI decoding or alias rewriting',()=>{
  const requestFields={'/keyword':'Vilox','/pagination/next':'','/a~0b':'tilde','/a~1b':'slash','/~01':'once','/':'empty','/%2F':'literal','/snake_name':'literal','/__proto__':'syntax-only'};
  const parsed=rule(requestFields),scene=createScenario('mock-project','Escapes',[parsed],[],['search-case']);
  assert.deepEqual(parsed.requestFields,requestFields);
  assert.deepEqual(scene.rules[0]!.requestFields,requestFields);
  assert.equal(scene.baselineHash,digest([parsed]));
  assert.equal(scene.hash,digest({projectId:scene.projectId,baselineHash:scene.baselineHash,rules:[parsed],patches:[],caseIds:['search-case'],strictHosts:[]}));
  validateScenario(scene);
  assert.equal(createScenario('mock-project','Another name',[parsed],[],['search-case']).hash,scene.hash);
  assert.deepEqual(pointerParts('/~01'),['~1']);
  assert.deepEqual(pointerParts('/%2F'),['%2F']);
  assert.deepEqual(pointerParts('/'),['']);
});

await test('request pointer admission preserves generic JSON root pointers and unsafe write rejection',()=>{
  const body={'a/b':{'~1':'value'},'':'empty'};
  assert.deepEqual(pointerParts(''),[]);
  assert.deepEqual(getField(body,''),{exists:true,value:body});
  assert.deepEqual(getField(body,'/a~1b/~01'),{exists:true,value:'value'});
  assert.deepEqual(getField(body,'/'),{exists:true,value:'empty'});
  assert.deepEqual(patchValue(body,[{op:'test',path:'',value:body},{op:'replace',path:'',value:{replaced:true}}]),{replaced:true});
  assert.throws(()=>patchValue({},[{op:'add',path:'/__proto__',value:{unsafe:true}}]),/Unsafe property/);
  assert.throws(()=>patchValue({},[{op:'add',path:'/constructor',value:1}]),/Unsafe property/);
});

await test('pointer syntax admission leaves request values and protocol shape checks unchanged',()=>{
  const requestFields={'/null':null,'/list':[1,'two'],'/message':{value:1},'/fraction':1.5,'/int64':'9007199254740993'};
  assert.deepEqual(rule(requestFields).requestFields,requestFields,'Descriptor and native request scalar validation remain separate');
  assert.deepEqual(RuleSchema.parse({...rule(requestFields),protocol:'json'}).requestFields,requestFields);
  assert.equal(RuleSchema.safeParse({...rule(),protocol:'unsupported'}).success,false);
  assert.equal(RuleSchema.safeParse({...rule(),requestFields:{'/value':Infinity}}).success,false);
  assert.deepEqual(rule().requestFields,{});
});

await test('Mock JSON imports reject malformed request pointers and preserve unbound response bodies',()=>{
  for(const key of invalidKeys){
    for(const input of [invalidRule(key),[invalidRule(key)],{rules:[invalidRule(key)]}]){
      assert.throws(()=>parseMockJson(JSON.stringify(input)),error=>hasIssue(error,['requestFields',key]));
    }
  }
  const valid=rule({'/keyword':'Vilox','/pagination/next':''});
  assert.deepEqual(parseMockJson(JSON.stringify({rules:[valid]})),{kind:'rules',rules:[valid]});
  assert.deepEqual(parseMockJson('{"keyword":"Vilox"}'),{kind:'body',body:{keyword:'Vilox'}});
});

await test('Service save and import share early request pointer admission without device access or invalid persistence',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-mock-admission-')),store=new Store(root);
  let deviceCalls=0;
  const forbidden=()=>{deviceCalls++;throw Error('Mock admission must not access a device');};
  const service=new Service(store,{profilePlugins:[],deviceAllocator:{list:async()=>forbidden(),open:()=>forbidden(),acquire:async()=>forbidden()}});
  try{
    await service.init();
    await service.call('project.save',{id:'mock-project',name:'Mock admission',platform:'android',appId:'dev.example'});
    for(const key of invalidKeys){
      const scene=createScenario('mock-project','Invalid',[rule()],[],['search-case']);
      scene.rules[0]!.requestFields=invalidRule(key).requestFields;
      await assert.rejects(service.call('scenario.save',scene),error=>hasIssue(error,['rules',0,'requestFields',key]));
      await assert.rejects(service.call('scenario.import',{projectId:'mock-project',name:'Invalid',text:JSON.stringify(invalidRule(key)),caseIds:['search-case']}),error=>hasIssue(error,['requestFields',key]));
      assert.deepEqual(await store.list('scenarios'),[]);
    }
    const scene=createScenario('mock-project','Valid',[rule({'/keyword':'Vilox','/pagination/next':''})],[],['search-case']);
    assert.deepEqual(await service.call('scenario.save',scene),scene);
    const imported=await service.call('scenario.import',{projectId:'mock-project',name:'Valid import',text:JSON.stringify(scene.rules),caseIds:['search-case']}) as typeof scene;
    assert.deepEqual(imported.rules,scene.rules);
    validateScenario(imported);
    assert.equal((await store.list('scenarios')).length,2);
    assert.equal(deviceCalls,0);
  }finally{
    await service.close();store.close();await rm(root,{recursive:true,force:true});
  }
});
