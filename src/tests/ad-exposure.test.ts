import test from 'node:test';
import assert from 'node:assert/strict';
import {linkViewAdExposure} from '../ad-exposure.js';
import type {NetworkFlow} from '../contracts.js';

const view:NetworkFlow={id:'view',scenarioId:'s',method:'POST',url:'https://grpc.biliapi.net/bilibili.app.viewunite.v1.View/View',startedAt:'2026-01-01T00:00:00Z',status:200,grpcStatus:'0',complete:true,requestJson:{aid:'42'},responseJson:{cm:{sourceContentItem:[{sourceContent:{requestId:'request-a',sourceId:2338,resourceId:2337,adContent:{creativeId:'100',cardType:139}}}]}}};
const wise:NetworkFlow={id:'wise',scenarioId:'s',method:'POST',url:'https://cm.bilibili.com/cm/api/fees/wise',startedAt:'2026-01-01T00:00:01Z',status:200,complete:true,requestComplete:true,requestJson:{uploads:[{event:'show',creative_id:100,request_id:'request-a',src_id:2338,resource_id:2337,av_id:42},{event:'strict_show',creative_id:100,request_id:'request-a',src_id:2338,resource_id:2337,av_id:42},{event:'show',creative_id:101,request_id:'request-a',src_id:2338,resource_id:2337,av_id:42}]}};

test('links View ad to show and strict_show by all five live identity fields',()=>{
 const links=linkViewAdExposure([view,wise]);
 assert.equal(links.length,1);
 assert.deepEqual(links[0]?.events.map(e=>e.event),['show','strict_show']);
 assert.equal(links[0]?.creativeId,'100');
});
test('does not conflate another request or earlier upload with this ad',()=>{
 const previous={...wise,id:'previous',startedAt:'2025-12-31T23:59:59Z'};
 const rotated={...wise,id:'rotated',requestJson:{uploads:[{event:'show',creative_id:100,request_id:'request-b',src_id:2338,resource_id:2337,av_id:42}]}};
 assert.deepEqual(linkViewAdExposure([view,previous,rotated])[0]?.events,[]);
 assert.deepEqual(linkViewAdExposure([{...view,responseJson:{...view.responseJson as object,arc:{aid:'43'}}},wise]),[]);
 assert.deepEqual(linkViewAdExposure([{...view,endedAt:'2026-01-01T00:00:02Z'},wise])[0]?.events,[]);
});
test('reports incomplete event channel without treating it as proof of absence',()=>{
 const broken={...wise,requestComplete:false,requestError:'decode failed'};
 const link=linkViewAdExposure([view,broken])[0];
 assert.deepEqual(link?.events,[]);assert.deepEqual(link?.incompleteFlowIds,['wise']);
});
