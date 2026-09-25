import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { zipSync, strToU8 } from 'fflate';
import { aggregate, RuleSchema, CheckSchema } from '../contracts.js';
import { createScenario, patchValue, validateScenario } from '../scenarios.js';
import { parseSource } from '../intake.js';
import { evaluate, matchesEndpoint } from '../oracles.js';
import { Store } from '../store.js';

test('variants preserve baseline, enforce patch preconditions and immutable hashes',()=>{
  const rule=RuleSchema.parse({id:'r',host:'api.test',path:'/items',protocol:'json',body:{items:[{name:'original'}],enabled:true}});
  const scene=createScenario('p','empty',[rule],[{ruleId:'r',patches:[{op:'test',path:'/enabled',value:true},{op:'replace',path:'/items',value:[]}]}]);
  assert.deepEqual(rule.body,{items:[{name:'original'}],enabled:true});validateScenario(scene);
  assert.deepEqual(scene.rules[0]!.body,{items:[],enabled:true});
  scene.rules[0]!.body={items:['changed']};assert.throws(()=>validateScenario(scene),/changed/);
  assert.throws(()=>patchValue({enabled:false},[{op:'test',path:'/enabled',value:true}]),/precondition/);
  assert.throws(()=>patchValue({},[{op:'add',path:'/__proto__/polluted',value:true}]),/Unsafe/);
  assert.throws(()=>patchValue({items:[]},[{op:'replace',path:'/items/0',value:1}]),/range/);
});
test('XMind retains arbitrary depth, platform ancestors and embedded image',()=>{
  const content=[{id:'sheet',title:'测试',rootTopic:{id:'root',title:'应用',children:{attached:[{id:'android',title:'Android',children:{attached:[{id:'rule',title:'不支持该手势',image:{src:'resources/ref.png'}}]}}]}}}];
  const bytes=zipSync({'content.json':strToU8(JSON.stringify(content)),'resources/ref.png':new Uint8Array([1,2,3])});
  const doc=parseSource('cases.xmind',bytes);
  assert.equal(doc.topics.length,3);assert.deepEqual(doc.topics[2]!.path,['测试','应用','Android','不支持该手势']);assert.equal(doc.topics[2]!.id,'sheet:rule');assert.ok(doc.images['resources/ref.png']);
});
test('missing traffic is blocked, incomplete negative evidence is never passed',()=>{
  const check=CheckSchema.parse({id:'zero',kind:'network_count',description:'no request',target:'/items',operator:'equals',expected:0});
  assert.equal(evaluate(check,undefined,undefined).verdict,'blocked');
  assert.equal(evaluate(check,undefined,{flows:[],inflight:0,droppedFlows:1}).verdict,'inconclusive');
  assert.equal(evaluate(check,undefined,{flows:[],inflight:1,droppedFlows:0}).verdict,'inconclusive');
  const hit=CheckSchema.parse({id:'hit',kind:'mock_hit',description:'required mock',target:'rule'});
  assert.equal(evaluate(hit,undefined,{flows:[],inflight:0,droppedFlows:0}).verdict,'blocked');
});
test('business failure remains sticky and empty checklists cannot pass',()=>{
  assert.equal(aggregate([]),'inconclusive');
  assert.equal(aggregate([{verdict:'failed'},{verdict:'passed'}]),'failed');
  assert.equal(aggregate([{verdict:'passed'},{verdict:'blocked'}]),'blocked');
});
test('artifact store prevents traversal and overwriting immutable evidence',async()=>{
  const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-store-')));await store.init();
  await store.put('scenarios','one',{v:1},true);
  await assert.rejects(store.put('scenarios','one',{v:2},true));
  assert.throws(()=>store.file('../outside'),/outside/);
  await assert.rejects(store.get('projects','../../file'),/identity/);
  assert.deepEqual(await store.get('scenarios','one'),{v:1});
});

test('visual judgment requires visible observations and a supported verdict',async()=>{
 const {parseVisualVerdict}=await import('../visual-review.js');
 assert.throws(()=>parseVisualVerdict('{"verdict":"passed","reason":"looks fine","observations":[]}'),/观察/);
 assert.throws(()=>parseVisualVerdict('{"verdict":"done","reason":"ok","observations":["title"]}'),/观察/);
 assert.equal(parseVisualVerdict('{"verdict":"inconclusive","reason":"not visible","observations":["screen covered"]}').verdict,'inconclusive');
});

test('mock hit count and wrong response fields cannot falsely pass',()=>{
 const flow={id:'f',scenarioId:'s',ruleId:'r',method:'GET',url:'https://api.test/items',startedAt:'2026-09-23',status:200,complete:true,responseJson:{title:'actual'}};
 const network={flows:[flow,{...flow,id:'f2'}],inflight:0,droppedFlows:0};
 const hit=CheckSchema.parse({id:'hit',kind:'mock_hit',description:'exactly once',target:'r',operator:'equals',expected:1});
 assert.equal(evaluate(hit,undefined,network).verdict,'failed');
 const field=CheckSchema.parse({id:'field',kind:'network_field',description:'required title',target:'/items',field:'/title',expected:'wrong'});
 assert.equal(evaluate(field,undefined,{...network,flows:[flow]}).verdict,'failed');
 assert.equal(evaluate(field,undefined,{...network,flows:[{...flow,decodeError:'missing descriptor'}]}).verdict,'inconclusive');
});

test('network checks match exact endpoint paths, not substrings',()=>{
 assert.equal(matchesEndpoint('https://api.test/items?q=1','api.test/items'),true);
 assert.equal(matchesEndpoint('https://other.test/items','api.test/items'),false);
 assert.equal(matchesEndpoint('https://api.test/items-extra','/items'),false);
 assert.equal(matchesEndpoint('https://api.test/items?q=2','/items?q=1'),false);
});
