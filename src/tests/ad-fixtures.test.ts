import assert from 'node:assert/strict';
import { test } from 'node:test';
import { RuleSchema } from '../contracts.js';
import { createUnderPlayerScenario, createFeedAdScenario, createStoryAdScenario } from '../ad-fixtures.js';

const baseline = RuleSchema.parse({id:'view',host:'grpc.biliapi.net',path:'/bilibili.app.viewunite.v1.View/View',method:'POST',protocol:'grpc',mode:'pb_patch',schemaHash:'pinned',requestFields:{'/aid':'42'},body:{arc:{aid:'42'},cm:{sourceContentItem:[]}},required:true});
const fixtureItem = {sourceContent:{'@type':'type.googleapis.com/bilibili.ad.v1.SourceContentDto',requestId:'old',sourceId:2338,resourceId:2337,adContent:{creativeId:'100',cardType:139,adCb:'old',extra:{card:{title:'Original'}}}}};
const common={projectId:'bili',name:'框下标题',baseline,fixtureItem,fixtureSource:'gradation fixture at recorded SHA',fieldBasis:'KNTR AdMossHelper maps extra.card.title; requirement expects title text',caseIds:['title-case'],marker:'mtest-fixed-12345678'};

test('under-player fixture seeds a no-ad View and materializes a field variant without mutating source',()=>{
 const scene=createUnderPlayerScenario({...common,variantPatches:[{op:'replace',path:'/sourceContent/adContent/extra/card/title',value:'Variant'}]});
 const rule=scene.rules[0]!;
 assert.deepEqual(rule.patches.map(p=>p.op),['assert_no_view_ad','add']);
 assert.equal(rule.patches[1]!.path,'/cm/sourceContentItem');
 const injected=(rule.body as any).cm.sourceContentItem[0].sourceContent;
 assert.equal(injected.adContent.extra.card.title,'Variant');
 assert.equal(injected.requestId,'mtest-fixed-12345678');
 assert.equal(injected.adContent.adCb,'mtest-fixed-12345678');
 assert.deepEqual((baseline.body as any).cm.sourceContentItem,[]);
 assert.equal((fixtureItem.sourceContent.adContent.extra.card.title),'Original');
 assert.deepEqual(scene.caseIds,['title-case']);
});

test('fixture preparation rejects competing ads and missing provenance',()=>{
 assert.throws(()=>createUnderPlayerScenario({...common,baseline:RuleSchema.parse({...baseline,body:{cm:{cmUnderPlayer:{'@type':'other'}}}})}),/another under-player/);
 assert.throws(()=>createUnderPlayerScenario({...common,baseline:RuleSchema.parse({...baseline,body:{cm:{sourceContentItem:[fixtureItem]}}})}),/already contains an ad/);
 assert.throws(()=>createUnderPlayerScenario({...common,fieldBasis:''}),/provenance/);
});

test('Tianma adapter seeds one first-page slot and keeps its captured cursor',()=>{
 const feed=RuleSchema.parse({id:'feed',host:'app.bilibili.com',path:'/x/v2/feed/index',method:'GET',protocol:'json',mode:'replace',body:{code:0,data:{items:[{card_type:'organic',idx:987,title:'original'},{card_type:'organic',idx:988,title:'keep'}]}},required:true});
 const fixture={card_type:'cm_v2',idx:1,ad_info:{creative_id:123,card_type:3,ad_cb:'old',extra:{card:{title:'Old'}}}};
 const scene=createFeedAdScenario({projectId:'bili',name:'天马标题',baseline:feed,fixtureItem:fixture,fixtureSource:'feed fixture at recorded SHA',fieldBasis:'source case requires title and wise show',slotIndex:0,queryFields:{idx:'0',pull:'true'},caseIds:['feed-title'],marker:'mtest-feed-12345678',variantPatches:[{op:'replace',path:'/ad_info/extra/card/title',value:'New'}]});
 assert.equal(scene.rules[0]!.mode,'json_patch');
 assert.equal(scene.rules[1]!.mode,'event_ack');assert.equal(scene.rules[1]!.marker,'mtest-feed-12345678');assert.equal(scene.rules[1]!.required,false);
 assert.equal(scene.rules[0]!.patches[0]!.op,'inject_feed_item');
 assert.equal((scene.rules[0]!.body as any).data.items[0].idx,987);
 assert.equal((scene.rules[0]!.body as any).data.items[0].ad_info.extra.card.title,'New');
 assert.equal((scene.rules[0]!.body as any).data.items[1].title,'keep');
 assert.equal((fixture.ad_info.extra.card.title),'Old');
 const refresh=createFeedAdScenario({projectId:'bili',name:'刷新天马',baseline:feed,fixtureItem:fixture,fixtureSource:'fixture',fieldBasis:'basis',slotIndex:0,queryFields:{pull:'true',flush:'6'},caseIds:['refresh'],marker:'mtest-refresh-12345678'});
 assert.deepEqual(refresh.rules[0]!.queryFields,{pull:'true',flush:'6'});
 assert.throws(()=>createFeedAdScenario({projectId:'bili',name:'bad',baseline:feed,fixtureItem:fixture,fixtureSource:'fixture',fieldBasis:'basis',slotIndex:0,queryFields:{idx:'0',pull:'true',access_key:'secret'},caseIds:['x']}),/non-sensitive/);
});

test('Story adapter replaces only an ad-free item without inventing a Tianma cursor',()=>{
 const story=RuleSchema.parse({id:'story',host:'app.bilibili.com',path:'/x/v2/feed/index/story',method:'GET',protocol:'json',mode:'json_patch',body:{code:0,data:{items:[{title:'organic'},{title:'keep'}],config:{gateway:'preserved'}}},required:true});
 const fixture={title:'Story ad',card_goto:'av',player_args:{aid:42},ad_info:{creative_id:123,ad_cb:'old'}};
 const input={projectId:'bili',name:'Story card',baseline:story,fixtureItem:fixture,fixtureSource:'recorded fixture SHA',fieldBasis:'current Story card consumer and source requirement',slotIndex:0,queryFields:{pull:'1',aid:'42',cid:'77'},caseIds:['story-case'],marker:'mtest-story-12345678'};
 const scene=createStoryAdScenario(input);
 assert.equal(scene.rules[0]!.patches[0]!.op,'inject_story_item');
 assert.equal((scene.rules[0]!.body as any).data.items[0].ad_info.ad_cb,input.marker);
 assert.equal((scene.rules[0]!.body as any).data.items[0].idx,undefined);
 assert.equal((scene.rules[0]!.body as any).data.items[1].title,'keep');
 assert.equal((scene.rules[0]!.body as any).data.config.gateway,'preserved');
 assert.equal(fixture.ad_info.ad_cb,'old');
 assert.throws(()=>createStoryAdScenario({...input,queryFields:{pull:'1',access_key:'secret'}}),/captured pull/);
 assert.throws(()=>createStoryAdScenario({...input,queryFields:{pull:'1'}}),/aid\/cid/);
 assert.throws(()=>createStoryAdScenario({...input,baseline:RuleSchema.parse({...story,body:{data:{items:[{ad_info:{creative_id:1}}]}}})}),/occupied/);
});
