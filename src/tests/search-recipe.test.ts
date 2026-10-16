import assert from 'node:assert/strict';
import {mkdtemp, rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import test, {type TestContext} from 'node:test';
import {baselineFromFlow, createPlacementScenario, verifyBaselineEvidence} from '@vilox/profile-bilibili';
import {ProjectSchema, type MockRule, type NetworkFlow} from '@vilox/wright';
import {Store} from '../store.js';

const project = ProjectSchema.parse({id:'search-project',name:'Search',appId:'tv.danmaku.bili',platform:'android',profileId:'bilibili',schemaPath:'/captured/search.pb',updatedAt:'2026-01-01T00:00:00Z'});
const flow: NetworkFlow = {id:'search-flow',scenarioId:'search-scene',startedAt:'2026-01-01T00:00:00Z',endedAt:'2026-01-01T00:00:01Z',url:'https://grpc.biliapi.net/bilibili.polymer.app.search.v1.Search/SearchAll',method:'POST',status:200,complete:true,requestComplete:true,contentType:'application/grpc',grpcStatus:'0',schemaHash:'a'.repeat(64),requestJson:{keyword:'Vilox',pagination:{pageSize:20,next:''}},responseJson:{item:[{goto:'av',av:{title:'Organic slot'}}]}};
type SavedBaseline = {id:string;projectId:string;runId:string;flowId:string;rule:MockRule;responseHash:string};
async function workspace(t:TestContext) {
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-search-recipe-')),store=new Store(root);
  await store.init();await store.put('run-attempts','search-run',{projectId:project.id});
  t.after(async()=>{store.close();await rm(root,{recursive:true,force:true});});
  return store;
}
async function capture(store:Store, current:NetworkFlow=flow) {
  const summary=await baselineFromFlow(store,async()=>[current],project,'search-run',current.id);
  return store.get<SavedBaseline>('baselines',summary.id);
}
function scenario(baseline:MockRule) {
  return createPlacementScenario({placementId:'search',platform:'android',projectId:project.id,name:'One search ad',baseline,
    fixtureItem:{goto:'picture_ad',linktype:'picture_ad',cm:{jsonStr:JSON.stringify({goto:'picture_ad',linktype:'picture_ad',brand_ad:{creative_id:'123',is_ad_loc:true,extra:{card:{card_type:96}}}})}},
    fixtureSource:'Synthetic recipe contract fixture, not device acceptance',fieldBasis:'SearchAll item.cm.jsonStr with picture_ad carrier',caseIds:['search-click'],slotIndex:0,marker:'vilox-search-contract-1234'});
}

await test('Search capture and recipe preserve first-page protobuf scalar identity',async t=>{
  const store=await workspace(t),baseline=await capture(store),scene=scenario(baseline.rule);
  const expected={'/keyword':'Vilox','/pagination/pageSize':20,'/pagination/next':''};
  assert.deepEqual(baseline.rule.requestFields,expected);
  assert.deepEqual(scene.rules[0]!.requestFields,expected);
  assert.equal((scene.rules[0]!.body as any).item[0].goto,'picture_ad');
  await verifyBaselineEvidence(store,async()=>[flow],baseline);
  const otherSize=await capture(store,{...flow,requestJson:{keyword:'Vilox',pagination:{pageSize:37,next:''}}});
  assert.equal(otherSize.rule.requestFields['/pagination/pageSize'],37);
});

await test('Search receipts reject another cursor or a changed scalar type',async t=>{
  const store=await workspace(t),baseline=await capture(store);
  const nextPage={...flow,requestJson:{keyword:'Vilox',pagination:{pageSize:20,next:'page-two-token'}}};
  await assert.rejects(verifyBaselineEvidence(store,async()=>[nextPage],baseline),/请求筛选值已变化/);
  await assert.rejects(verifyBaselineEvidence(store,async()=>[{...flow,requestJson:{keyword:'Vilox',pagination:{pageSize:'20',next:''}}}],baseline),/请求筛选值已变化/);
  const nextBaseline=await capture(store,nextPage),nextScenario=scenario(nextBaseline.rule);
  assert.equal(nextScenario.rules[0]!.requestFields['/pagination/next'],'page-two-token');
  assert.notEqual(nextScenario.hash,scenario(baseline.rule).hash);
});

await test('Search refuses missing pagination evidence and obsolete pn instead of inventing defaults',async t=>{
  const store=await workspace(t),baseline=await capture(store);
  for(const requestJson of [{keyword:'Vilox',pn:1},{keyword:'Vilox',pagination:{}},{keyword:'Vilox',pagination:{pageSize:20}},{keyword:'Vilox',pagination:{next:''}},{pagination:{pageSize:20,next:''}}]){
    await assert.rejects(capture(store,{...flow,requestJson}),/缺少广告位身份字段/);
  }
  for(const field of ['/keyword','/pagination/pageSize','/pagination/next']){
    const requestFields={...baseline.rule.requestFields};delete requestFields[field];
    assert.throws(()=>scenario({...baseline.rule,requestFields}),/request identity is incomplete/);
  }
  await assert.rejects(capture(store,{...flow,requestJson:{keyword:'Vilox',pagination:{pageSize:{value:20},next:''}}}),/不是受支持的标量/);
});

await test('PB baseline identity keeps int64 strings distinct from JSON numbers',async t=>{
  const store=await workspace(t),pause={...flow,url:'https://grpc.biliapi.net/bilibili.app.viewunite.v1.View/PlayPause',requestJson:{aid:'9007199254740993',cid:'42',tabType:0},responseJson:{}};
  const baseline=await capture(store,pause);
  assert.deepEqual(baseline.rule.requestFields,{'/aid':'9007199254740993','/cid':'42','/tabType':0});
  await verifyBaselineEvidence(store,async()=>[pause],baseline);
  await assert.rejects(verifyBaselineEvidence(store,async()=>[{...pause,requestJson:{...pause.requestJson,cid:42}}],baseline),/请求筛选值已变化/);
});
