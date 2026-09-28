import test from 'node:test';
import assert from 'node:assert/strict';
import {CheckSchema,type NetworkFlow} from '../contracts.js';
import {linkFeedAdExposure} from '../ad-exposure.js';
import {evaluate} from '../oracles.js';

const marker='mtest-current';
const feed:NetworkFlow={id:'feed',scenarioId:'scene',ruleId:'feed-rule',method:'GET',url:'https://app.bilibili.com/x/v2/feed/index?pull=true&flush=6',startedAt:'2026-01-01T00:00:00Z',endedAt:'2026-01-01T00:00:01Z',status:200,complete:true,responseJson:{data:{items:[{}, {ad_info:{ad_cb:marker,request_id:marker,card_type:88,creative_id:123}}]}}};
const wise:NetworkFlow={id:'wise',scenarioId:'scene',method:'POST',url:'https://cm.bilibili.com/cm/api/fees/wise',startedAt:'2026-01-01T00:00:02Z',status:200,complete:true,requestComplete:true,responseJson:{code:0},requestJson:{uploads:[{event:'show',ad_cb:marker,request_id:marker},{event:'strict_show',ad_cb:marker,request_id:marker},{event:'show',ad_cb:'other',request_id:'other'}]}};
const check=CheckSchema.parse({id:'feed-exposure',kind:'feed_ad_exposure',description:'天马卡展点',ruleId:'feed-rule',adCardType:88,expected:{show:1,strict_show:1}});
const run=(flows:NetworkFlow[],extras={})=>evaluate(check,undefined,{flows,inflight:0,droppedFlows:0,observedRequestsComplete:true,...extras});

test('binds the injected card to later wise uploads using its unique marker',()=>{
 const links=linkFeedAdExposure([feed,wise]);
 assert.deepEqual(links[0]?.events.map(e=>e.event),['show','strict_show']);
 const result=run([feed,wise]);
 assert.equal(result.verdict,'passed');
 assert.deepEqual((result.actual as any).counts,{show:1,strict_show:1});
 assert.deepEqual(result.evidenceIds,['feed','wise']);
});
test('duplicate strict_show fails and unrelated uploads cannot make a missing event pass',()=>{
 const duplicated={...wise,requestJson:{uploads:[...(wise.requestJson as any).uploads,{event:'strict_show',ad_cb:marker,request_id:marker}]}};
 assert.equal(run([feed,duplicated]).verdict,'failed');
 const unrelated={...wise,requestJson:{uploads:[{event:'show',ad_cb:'other',request_id:'other'},{event:'strict_show',ad_cb:'other',request_id:'other'}]}};
 const missing=run([feed,unrelated]);assert.equal(missing.verdict,'failed');assert.deepEqual(missing.evidenceIds,['feed','wise']);
});
test('missing capture, ambiguous injection and failed upload never pass',()=>{
 assert.equal(run([feed]).verdict,'blocked');
 assert.equal(run([feed,{...wise,complete:false}]).verdict,'inconclusive');
 assert.equal(run([feed,wise],{archiveError:'disk full'}).verdict,'inconclusive');
 assert.equal(run([feed,wise,{...feed,id:'feed-2'}]).verdict,'blocked');
 assert.equal(run([feed,{...wise,status:500}]).verdict,'failed');
 assert.equal(run([feed,{...wise,responseJson:{code:-1}}]).verdict,'failed');
});
test('requires exact positive expectation and a specific mock rule',()=>{
 assert.equal(CheckSchema.safeParse({...check,ruleId:undefined}).success,false);
 assert.equal(CheckSchema.safeParse({...check,target:'anything'}).success,false);
 assert.equal(CheckSchema.safeParse({...check,expected:{show:0}}).success,false);
});
