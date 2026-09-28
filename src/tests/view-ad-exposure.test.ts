import test from 'node:test';
import assert from 'node:assert/strict';
import {CheckSchema,type NetworkFlow} from '../contracts.js';
import {evaluate} from '../oracles.js';

const view:NetworkFlow={id:'view',scenarioId:'s',method:'POST',url:'https://grpc.biliapi.net/bilibili.app.viewunite.v1.View/View',startedAt:'2026-01-01T00:00:00Z',endedAt:'2026-01-01T00:00:01Z',status:200,grpcStatus:'0',complete:true,requestComplete:true,requestJson:{aid:'42'},responseJson:{arc:{aid:'42'},cm:{sourceContentItem:[{sourceContent:{requestId:'current-request',sourceId:2338,resourceId:2337,adContent:{creativeId:'new-creative',cardType:139}}}]}}};
const wise:NetworkFlow={id:'wise',scenarioId:'s',method:'POST',url:'https://cm.bilibili.com/cm/api/fees/wise',startedAt:'2026-01-01T00:00:02Z',status:200,complete:true,requestComplete:true,responseJson:{code:0},requestJson:{uploads:[{event:'show',creative_id:'new-creative',request_id:'current-request',src_id:2338,resource_id:2337,av_id:42},{event:'strict_show',creative_id:'new-creative',request_id:'current-request',src_id:2338,resource_id:2337,av_id:42},{event:'show',creative_id:'old-creative',request_id:'old-request',src_id:2338,resource_id:2337,av_id:42}]}};
const check=CheckSchema.parse({id:'exposure',kind:'view_ad_exposure',description:'当前框下卡展点',target:'42',adCardType:139,expected:{show:1,strict_show:1}});
const run=(flows:NetworkFlow[],extras={})=>evaluate(check,undefined,{flows,inflight:0,droppedFlows:0,observedRequestsComplete:true,...extras});

test('freezes event expectations and binds the current View creative at runtime',()=>{
 const result=run([view,wise]);assert.equal(result.verdict,'passed');
 assert.deepEqual((result.actual as any).counts,{show:1,strict_show:1});
 assert.equal((result.actual as any).creativeId,'new-creative');
 assert.deepEqual(result.evidenceIds,['view','wise']);
});
test('missing or duplicate target events fail, but absent ads and channels block',()=>{
 const missing=run([view,{...wise,requestJson:{uploads:[]}}]);assert.equal(missing.verdict,'failed');assert.deepEqual(missing.evidenceIds,['view','wise']);
 assert.equal(run([view,{...wise,requestJson:{uploads:[...(wise.requestJson as any).uploads,(wise.requestJson as any).uploads[0]]}}]).verdict,'failed');
 assert.equal(run([view]).verdict,'blocked');
 assert.equal(run([{...view,responseJson:{arc:{aid:'42'},cm:{sourceContentItem:[]}}},wise]).verdict,'blocked');
 assert.equal(run([{...view,responseJson:{arc:{aid:'42'},cm:{cmUnderPlayer:{'@type':'type.googleapis.com/bilibili.ad.v1.Tab2ExtraDto',title:'native card'}}}},wise]).verdict,'blocked');
});
test('incomplete traffic, ambiguous cards and failed uploads cannot pass',()=>{
 assert.equal(run([view,{...wise,complete:false}]).verdict,'inconclusive');
 assert.equal(run([view,wise],{archiveError:'disk full'}).verdict,'inconclusive');
 assert.equal(run([{...view,status:500},wise]).verdict,'inconclusive');
 assert.equal(run([view,wise,{...view,id:'view2'}]).verdict,'blocked');
 assert.equal(run([view,{...wise,status:500}]).verdict,'failed');
 assert.equal(run([view,{...wise,responseJson:{code:-1}}]).verdict,'failed');
});
test('invalid frozen exposure expectations are rejected',()=>{
 for(const expected of [{},{show:0},{show:-1},{show:'1'},['show']])assert.equal(CheckSchema.safeParse({...check,expected}).success,false);
 assert.equal(CheckSchema.safeParse({...check,target:'BV123'}).success,false);
 assert.equal(CheckSchema.safeParse({...check,operator:'gte'}).success,false);
});
