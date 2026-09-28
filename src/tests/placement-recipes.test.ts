import test from 'node:test';import assert from 'node:assert/strict';import {RuleSchema,type MockRule} from '../contracts.js';
import {createPlacementScenario,placementRecipes,type RecipePlacement} from '../placement-recipes.js';import {validateScenario,patchValue} from '../scenarios.js';
import {parseExactJSON} from '../exact-json.js';
const source=()=>({'@type':'type.googleapis.com/bilibili.ad.v1.SourceContentDto',sourceId:1,resourceId:2,adContent:{creativeId:'9223372036854775807',cardType:706,extra:{title:'fixture'}}});
const jsonSource=()=>({source_id:1,resource_id:2,ad_content:{creative_id:'9223372036854775807',extra:{title:'fixture'}}});
function fixture(kind:RecipePlacement){
 const cfg=placementRecipes[kind];let body:any,card:any,slotIndex:number|undefined,moduleIndex:number|undefined,queryFields:Record<string,string>|undefined;
 switch(kind){
 case 'video_dm':body={data:{ads:[],activities:[{keep:true}]},other:'keep'};card={source_id:1,resource_id:2,ad_info:{creative_id:3}};queryFields={aid:'7',oid:'8',type:'1'};break;
 case 'live_tab':body={data:{card_list:[{card_data:{banner_v1:{list:[{pic:'organic'}]}}}]},other:'keep'};card={pic:'https://fixture.invalid/image',link:'bilibili://video/7',ad_transparent_content:jsonSource()};moduleIndex=0;slotIndex=0;queryFields={page:'1'};break;
 case 'story_selection':case 'story_subcard':body={data:{items:[{title:'organic'}]},other:'keep'};card={player_args:{aid:7,cid:8},card_goto:'av',ad_info:{creative_id:9,extra:{card:{[kind==='story_selection'?'story_style_selection_module':'subcard_module']:{title:'fixture'}}}}};slotIndex=0;queryFields={pull:'1',aid:'7',cid:'8'};break;
 case 'pause_ad':body={bar:{title:'gateway bar'},other:'keep'};card={sourceContent:source(),av:{aid:'7'}};break;
 case 'end_page':body={relates:[],other:'keep'};card={sourceContent:source()};break;
 case 'comment':body={replies:[{id:'7'}],cm:{sourceContent:{...source(),adContent:null}},other:'keep'};card=source();break;
 case 'dynamic':body={dynamicList:{list:[{extend:{},cardType:'DYNAMIC_TYPE_AV',modules:[{host:'keep'}]}]},other:'keep'};slotIndex=0;card={extend:{sourceContent:source()},cardType:'DYNAMIC_TYPE_AD',itemType:'DYNAMIC_TYPE_AV',modules:[{ad:'fixture'}]};break;
 case 'search':body={item:[{goto:'av',ugc:{aid:'7'}}],pagination:{next:'keep'},other:'keep'};slotIndex=0;card={cm:{jsonStr:'{"goto":"video_ad","linktype":"video_ad","brand_ad":{"creative_id":9223372036854775807,"extra":{"title":"fixture"}},"gateway_flag":true}'},goto:'wrong-old-value',linktype:'wrong-old-value',position:1};break;
 case 'popular':body={items:[{smallCoverV5:{base:{param:'7'}}}],other:'keep'};slotIndex=0;card={smallCoverV5Ad:{base:{param:'9',adInfo:{creativeId:'9223372036854775807',isAdLoc:true,cardType:95,extra:Buffer.from(JSON.stringify({card:{card_type:0}})).toString('base64')}}}};break;
 case 'personal_space':body={data:{mid:'7',ad_source_content_v2:{source_id:1,ad_content:null},other:'keep'}};card=jsonSource();queryFields={vmid:'7'};break;
 case 'pgc_page':body={result:{modules:[{id:'module-7',items:[{title:'gateway title',source_content:{source_id:1}}]}]},other:'keep'};card=jsonSource();slotIndex=0;moduleIndex=0;queryFields={name:'bangumi'};break;
 }
 if(cfg.protocol==='json')body.code=0;
 const requestFields='requiredRequestKeys'in cfg?Object.fromEntries(cfg.requiredRequestKeys.map(k=>[k,'7'])):{};
 const baseline=RuleSchema.parse({id:'rule',host:cfg.host,path:cfg.path,method:cfg.protocol==='grpc'?'POST':'GET',protocol:cfg.protocol,mode:cfg.protocol==='grpc'?'pb_patch':'replace',...(cfg.protocol==='grpc'?{schemaHash:'fixture-schema',requestFields}:{}),body});
 return{placementId:kind,platform:'android' as const,projectId:'p',name:kind,baseline,fixtureItem:card,fixtureSource:'test fixture',fieldBasis:'explicit fixture contract',caseIds:['case'],slotIndex,moduleIndex,queryFields,marker:'mtest-recipe-12345678'};
}
test('placement recipes create independent guarded scenarios and retain gateway data outside their declared carrier',()=>{
 for(const kind of Object.keys(placementRecipes) as RecipePlacement[]){const input=fixture(kind),before=structuredClone(input);const scene=createPlacementScenario(input);validateScenario(scene);assert.deepEqual(input,before);assert.ok(scene.rules[0]!.patches.some(p=>p.op==='assert_unset'||p.op==='inject_story_item'));assert.equal(scene.rules[1]!.mode,'event_ack');assert.equal(JSON.parse(scene.notes).businessAcceptance,'not-established-by-data-construction');
 const body=scene.rules[0]!.body as any;if(kind==='personal_space')assert.equal(body.data.other,'keep');else assert.equal(body.other,'keep');
 if(kind==='pause_ad'){assert.deepEqual(body.bar,{title:'gateway bar'});assert.equal(body.type,'PAUSE_TYPE_ADS');}
 if(kind==='end_page')assert.equal(body.type,'END_CM_HALF');
 if(kind==='comment')assert.deepEqual(body.replies,[{id:'7'}]);
 if(kind==='pgc_page')assert.equal(body.result.modules[0].items[0].title,'gateway title');
 if(kind==='search'){assert.deepEqual(body.pagination,{next:'keep'});const item=body.item[0];assert.equal(item.goto,'video_ad');assert.equal(item.linktype,'video_ad');assert.match(item.cm.jsonStr,/9223372036854775807/);assert.equal(parseExactJSON(item.cm.jsonStr).brand_ad.ad_cb,input.marker);}
 }
});
test('occupied slots, wrong platforms, unbound requests and missing carriers are refused',()=>{
 for(const kind of Object.keys(placementRecipes) as RecipePlacement[]){const input=fixture(kind);assert.throws(()=>createPlacementScenario({...input,platform:'ios'}),/Android/);assert.throws(()=>createPlacementScenario({...input,baseline:{...input.baseline,path:'/other'}}),/endpoint/);assert.throws(()=>createPlacementScenario({...input,fieldBasis:''}),/provenance/);if(input.baseline.protocol==='grpc')assert.throws(()=>createPlacementScenario({...input,baseline:{...input.baseline,requestFields:{}}}),/identity/);}
 const pause=fixture('pause_ad');(pause.baseline.body as any).ads={list:[{sourceContent:source()}]};assert.throws(()=>createPlacementScenario(pause),/occupied/);
 const search=fixture('search');(search.baseline.body as any).item[0].cm={jsonStr:'existing'};assert.throws(()=>createPlacementScenario(search),/occupied/);
 const personal=fixture('personal_space');(personal.baseline.body as any).data.ad_source_content_v2.ad_content={creative_id:'old'};assert.throws(()=>createPlacementScenario(personal),/occupied/);
 const pgc=fixture('pgc_page');assert.throws(()=>createPlacementScenario({...pgc,moduleIndex:3}),/missing/);
});
test('embedded Search variants synchronize outer routing and keep large numeric IDs exact',()=>{
 const input=fixture('search');const scene=createPlacementScenario({...input,jsonPatches:[{op:'replace',path:'/goto',value:'picture_ad'},{op:'replace',path:'/linktype',value:'picture_ad'}]});const item=(scene.rules[0]!.body as any).item[0];assert.equal(item.goto,'picture_ad');assert.equal(item.linktype,'picture_ad');assert.match(item.cm.jsonStr,/9223372036854775807/);assert.equal(parseExactJSON(item.cm.jsonStr).gateway_flag,true);
 assert.throws(()=>patchValue({ad:0},[{op:'assert_unset',path:'/ad'}]),/occupied/);
});

test('Story module recipes support nested ad fields and gateway ad_type without mutating the seed',()=>{const input=fixture('story_selection');const scene=createPlacementScenario({...input,variantPatches:[{op:'replace',path:'/ad_info/extra/card/story_style_selection_module/title',value:'variant'},{op:'add',path:'/ad_type',value:1}]});const item=(scene.rules[0]!.body as any).data.items[0];assert.equal(item.ad_type,1);assert.equal(item.ad_info.extra.card.story_style_selection_module.title,'variant');assert.equal(input.fixtureItem.ad_type,undefined);});

test('DM is bound to observed aid/oid and live banners cannot use credential selectors',()=>{const dm=fixture('video_dm');assert.throws(()=>createPlacementScenario({...dm,queryFields:{aid:'7',cid:'8',type:'1'}}),/oid/);const live=fixture('live_tab');assert.throws(()=>createPlacementScenario({...live,queryFields:{access_key:'secret'}}),/selector/);});

test('Popular extra bytes are decoded, varied and re-encoded without rounding nested IDs',()=>{const input=fixture('popular');input.fixtureItem.smallCoverV5Ad.base.adInfo.cardType=0;input.fixtureItem.smallCoverV5Ad.base.adInfo.extra=Buffer.from('{"card":{"card_type":95,"title":"seed"},"id":9223372036854775807}').toString('base64');const scene=createPlacementScenario({...input,jsonPatches:[{op:'replace',path:'/card/title',value:'variant'}]});const ad=(scene.rules[0]!.body as any).items[0].smallCoverV5Ad.base.adInfo;const raw=Buffer.from(ad.extra,'base64').toString();assert.match(raw,/9223372036854775807/);assert.equal(parseExactJSON(raw).card.title,'variant');assert.equal(ad.cardType,0);});

test('Search goto cannot switch to a missing coupled advertising branch',()=>{assert.throws(()=>createPlacementScenario({...fixture('search'),jsonPatches:[{op:'replace',path:'/goto',value:'brand_ad_av'}]}),/corresponding FeedAdInfo/);});

test('coupled routing and runtime markers cannot be silently overwritten by variant patches',()=>{assert.throws(()=>createPlacementScenario({...fixture('search'),variantPatches:[{op:'replace',path:'/goto',value:'game_ad'}]}),/jsonPatches/);assert.throws(()=>createPlacementScenario({...fixture('pause_ad'),variantPatches:[{op:'add',path:'/sourceContent/requestId',value:'old-token'}]}),/marker/);});

test('design-time unset guard checks the original response even after a preceding removal',()=>{assert.throws(()=>patchValue({ad:{creative_id:1}},[{op:'remove',path:'/ad'},{op:'assert_unset',path:'/ad'}]),/occupied/);});
