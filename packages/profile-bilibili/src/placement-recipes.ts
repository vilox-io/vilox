import {createStoryAdScenario} from './ad-fixtures.js';
import {randomUUID} from 'node:crypto';
import {RuleSchema,type MockRule,type Patch,type Scenario} from '@vilox/wright';
import {getField,patchValue,createScenarioWithPatcher,pointerParts} from '@vilox/wright';
import {digest} from '@vilox/wright';
import {parseExactJSON,stringifyExactJSON} from '@vilox/wright';

import {placementRecipes,type RecipePlacement} from './placement-contracts.js';
import {bilibiliPatchValue} from './patches.js';
export {placementRecipes,type RecipePlacement} from './placement-contracts.js';
const sourceType='type.googleapis.com/bilibili.ad.v1.SourceContentDto';
const object=(v:unknown):v is Record<string,any>=>v!==null&&typeof v==='object'&&!Array.isArray(v);
const nonempty=(v:unknown)=>v!==undefined&&v!==null&&v!=='';
const standardPatches=(patches:Patch[])=>{if(patches.some(p=>!['add','replace','remove','test'].includes(p.op)||p.selector))throw Error('Fixture variants require ordinary field patches');if(patches.some(p=>p.op!=='test'&&['adCb','ad_cb','requestId','request_id'].includes(pointerParts(p.path).at(-1)??'')))throw Error('Runtime marker fields cannot be overwritten by a variant');return patches;};
function typedSource(value:unknown,marker:string){
 if(!object(value)||value['@type']!==sourceType||!object(value.adContent)||!nonempty(value.adContent.creativeId)||!nonempty(value.sourceId)||!nonempty(value.resourceId))throw Error('Fixture requires typed SourceContentDto with creative/source/resource identities');
 value.requestId=marker;value.adContent.adCb=marker;return value;
}
function jsonSource(value:unknown,marker:string){
 if(!object(value)||!object(value.ad_content)||!nonempty(value.ad_content.creative_id)||!nonempty(value.source_id)||!nonempty(value.resource_id))throw Error('Fixture requires JSON source_content and advertising identities');
 value.request_id=marker;value.ad_content.ad_cb=marker;return value;
}
function index(value:number|undefined){if(!Number.isInteger(value)||value!<0||value!>50)throw Error('An explicit existing slot index from 0 to 50 is required');return value!;}
// PB creates missing message parents. Match that behavior only in the design
// projection, while leaving live parent creation to descriptor-aware patching.
function scaffold(body:unknown,path:string){let node=body as any;for(const part of pointerParts(path).slice(0,-1)){if(!object(node)&&!Array.isArray(node))throw Error('Fixture parent is not a container');if((node as any)[part]==null){if(Array.isArray(node))throw Error('Missing list slot');node[part]={};}node=(node as any)[part];}}
export function createPlacementScenario(input:{
 placementId:RecipePlacement;platform:'android'|'ios'|'harmony';projectId:string;name:string;baseline:MockRule;
 fixtureItem:unknown;fixtureSource:string;fieldBasis:string;caseIds:string[];variantPatches?:Patch[];jsonPatches?:Patch[];
 slotIndex?:number;moduleIndex?:number;queryFields?:Record<string,string>;marker?:string;
}):Scenario{
 const recipe=placementRecipes[input.placementId];if(!Object.hasOwn(placementRecipes,input.placementId)||!recipe||input.platform!=='android')throw Error('This recipe is verified for Android data contracts only');
 const baseline=RuleSchema.parse(input.baseline),pb=recipe.protocol==='grpc';
 if(baseline.host!==recipe.host||baseline.path!==recipe.path||baseline.protocol!==recipe.protocol||baseline.method!==(pb?'POST':'GET')||baseline.patches.length)throw Error('Baseline endpoint or protocol does not match the selected placement');
 if(!input.fixtureSource.trim()||!input.fieldBasis.trim()||!input.caseIds.length)throw Error('Fixture provenance, field-consumption basis and bound cases are required');
 if(pb){
  if(baseline.mode!=='pb_patch'||!baseline.schemaHash)throw Error('PB recipe requires a pinned descriptor baseline');
  const cfg=recipe as Extract<typeof recipe,{protocol:'grpc'}>;
  if(cfg.requiredRequestKeys.some(k=>!Object.hasOwn(baseline.requestFields,k)))throw Error('Captured request identity is incomplete');
 }
 const marker=input.marker??`vilox-${randomUUID()}`;if(!/^vilox-[a-zA-Z0-9-]{8,80}$/.test(marker))throw Error('Invalid test marker');
 if(input.placementId==='search'&&(input.variantPatches??[]).some(p=>p.op!=='test'&&['/goto','/linktype','/cm/jsonStr','/cm'].includes(p.path)))throw Error('Use jsonPatches for Search routing and inner data; coupled outer fields are not silently overridden');
 let fixture=patchValue(input.fixtureItem,standardPatches(input.variantPatches??[]));if(!object(fixture))throw Error('Fixture must be an object');
 if(input.jsonPatches?.length&&!['search','popular'].includes(input.placementId))throw Error('Embedded JSON variants require Search cm.jsonStr or Popular base64 JSON extra');
 if(input.placementId==='story_selection'||input.placementId==='story_subcard'){
  const module=input.placementId==='story_selection'?'story_style_selection_module':'subcard_module';
  if(!object(input.fixtureItem)||!object(input.fixtureItem.ad_info?.extra?.card?.[module]))throw Error('Story fixture does not contain the selected card module');
  const scene=createStoryAdScenario({projectId:input.projectId,name:input.name,baseline,fixtureItem:input.fixtureItem,fixtureSource:input.fixtureSource,fieldBasis:input.fieldBasis,variantPatches:input.variantPatches,slotIndex:index(input.slotIndex),queryFields:input.queryFields??{},caseIds:input.caseIds,marker});
  scene.notes=JSON.stringify({...JSON.parse(scene.notes),placementId:input.placementId,scope:recipe.scope,platform:input.platform,businessAcceptance:'not-established-by-data-construction'});return scene;
 }
 const body=structuredClone(baseline.body),patches:Patch[]=[];
 const guard=(path:string)=>{patchValue(body,[{op:'assert_unset',path}]);patches.push({op:'assert_unset',path});};
 const jsonSourceGuard=(path:string)=>{const current=getField(body,path).value;if(current==null)guard(path);else if(object(current))guard(path+'/ad_content');else throw Error('Existing JSON ad container is unknown');};
 const put=(path:string,value:unknown)=>{if(pb)scaffold(body,path);patches.push({op:'add',path,value});};
 const sourceGuard=(path:string)=>{const current=getField(body,path).value;if(current==null){guard(path);return;}if(!object(current)||current['@type']!==sourceType)throw Error('Existing source container is untyped or unknown');guard(path+'/adContent');};
 switch(input.placementId){
 case 'pause_ad':
 case 'end_page':{
  typedSource(fixture.sourceContent,marker);
  const prefix=input.placementId==='pause_ad'?'':'/half';
  if(input.placementId==='end_page')guard('/relates');
  guard(prefix+'/ads/list');put(prefix+'/ads',{list:[fixture]});put(prefix+'/type','PAUSE_TYPE_ADS');
  if(prefix)put('/type','END_CM_HALF');break;
 }
 case 'comment':typedSource(fixture,marker);sourceGuard('/cm/sourceContent');put('/cm/sourceContent',fixture);break;
 case 'dynamic':{
  const path='/dynamicList/list/'+index(input.slotIndex),current=getField(body,path).value;
  if(!object(current)||!object(current.extend))throw Error('Existing dynamic carrier missing');
  if(!object(fixture.extend)||!Array.isArray(fixture.modules)||!fixture.modules.length||!nonempty(fixture.cardType)||!nonempty(fixture.itemType))throw Error('Dynamic fixture requires the complete gateway carrier and modules');
  typedSource(fixture.extend.sourceContent,marker);sourceGuard(path+'/extend/sourceContent');
  patches.push({op:'replace',path,value:fixture});break;
 }
 case 'search':{
  const path='/item/'+index(input.slotIndex);if(!object(getField(body,path).value))throw Error('Search slot missing');guard(path+'/cm');
  if(!object(fixture.cm)||typeof fixture.cm.jsonStr!=='string')throw Error('Search fixture requires the complete PB item and cm.jsonStr');
  const original=parseExactJSON(fixture.cm.jsonStr,false),payload=patchValue(original,standardPatches(input.jsonPatches??[]));
  if(!object(payload)||typeof payload.goto!=='string'||typeof payload.linktype!=='string')throw Error('Embedded Search data requires goto/linktype');
  // SearchAdItem.getAdInfoByGoto in the pinned local source chooses this branch;
  // choosing any populated advertising object would break coupled variants.
  const byGoto:Record<string,string>={game_ad:'game_ad',brand_ad_av:'brand_ad_av',brand_ad_155:'brand_ad_av',brand_ad_163:'brand_ad_av',brand_ad_local_av:'brand_ad_local_av',brand_ad_164:'brand_ad_local_av',brand_ad_live:'brand_ad_live',brand_ad_165:'brand_ad_live',banner_ad_108:'banner_ad_108',picture_ad_147:'picture_ad_147'};
  const branch=byGoto[payload.goto]??'brand_ad';
  if(!object(payload[branch])||!nonempty(payload[branch].creative_id))throw Error('Search goto requires its corresponding FeedAdInfo branch: '+branch);
  payload[branch].ad_cb=marker;payload[branch].request_id=marker;
  fixture.cm.jsonStr=stringifyExactJSON(payload);fixture.goto=payload.goto;fixture.linktype=payload.linktype;
  patches.push({op:'replace',path,value:fixture});break;
 }
 case 'popular':{
  const path='/items/'+index(input.slotIndex),current=getField(body,path).value;
  if(!object(current)||!object(current.smallCoverV5))throw Error('Only an existing smallCoverV5 organic slot is supported');
  guard(path+'/smallCoverV5/base/adInfo');guard(path+'/smallCoverV5Ad');
  const ad=fixture.smallCoverV5Ad?.base?.adInfo;
  if(!object(ad)||!nonempty(ad.creativeId)||ad.isAdLoc!==true||typeof ad.extra!=='string'||!ad.extra||Buffer.from(ad.extra,'base64').toString('base64')!==ad.extra)throw Error('Popular fixture requires ad identity and canonical base64 JSON extra bytes');
  let extra:unknown;try{extra=parseExactJSON(new TextDecoder('utf-8',{fatal:true}).decode(Buffer.from(ad.extra,'base64')),false);}catch{throw Error('Popular extra is not UTF-8 JSON; no decoder was guessed');}
  extra=patchValue(extra,standardPatches(input.jsonPatches??[]));
  if(!object(extra)||(Number(extra.card?.card_type)>0?Number(extra.card.card_type):Number(ad.cardType))!==95)throw Error('Popular fixture must render as card type 95');
  ad.extra=Buffer.from(stringifyExactJSON(extra),'utf8').toString('base64');
  ad.adCb=marker;ad.requestId=marker;patches.push({op:'replace',path,value:fixture});break;
 }
 case 'video_dm':{
  if(!object(fixture.ad_info)||!nonempty(fixture.ad_info.creative_id)||!nonempty(fixture.source_id)||!nonempty(fixture.resource_id))throw Error('DM fixture needs ad_info and source/resource identities');
  if(input.queryFields?.type!=='1'||!/^\d+$/.test(input.queryFields?.aid??'')||!/^\d+$/.test(input.queryFields?.oid??''))throw Error('DM requires captured UGC type=1, aid and oid (cid), not a guessed cid query key');
  fixture.request_id=marker;fixture.ad_info.ad_cb=marker;guard('/data/ads');put('/data/ads',[fixture]);break;
 }
 case 'live_tab':{
  const path='/data/card_list/'+index(input.moduleIndex)+'/card_data/banner_v1/list/'+index(input.slotIndex);
  if(!object(getField(body,path).value)||typeof fixture.pic!=='string'||!fixture.pic||typeof fixture.link!=='string'||!fixture.link)throw Error('Live recipe requires a captured banner_v1 slot and full banner fixture');
  jsonSource(fixture.ad_transparent_content,marker);jsonSourceGuard(path+'/ad_transparent_content');patches.push({op:'replace',path,value:fixture});break;
 }
 case 'personal_space':
  jsonSource(fixture,marker);guard('/data/ad_source_content');jsonSourceGuard('/data/ad_source_content_v2');put('/data/ad_source_content_v2',fixture);break;
 case 'pgc_page':{
  const path='/result/modules/'+index(input.moduleIndex)+'/items/'+index(input.slotIndex);if(!object(getField(body,path).value))throw Error('Existing PGC module item missing');
  jsonSource(fixture,marker);jsonSourceGuard(path+'/source_content');put(path+'/source_content',fixture);break;
 }
 default:{const unhandled:never=input.placementId;throw Error('Recipe not implemented: '+unhandled);}
 }
 const query=input.queryFields??{};
 if(!pb){if(!object(body)||body.code!==0)throw Error('HTTP recipe requires a successful code=0 baseline');patches.unshift({op:'test',path:'/code',value:0});const allowed=(recipe as Extract<typeof recipe,{protocol:'json'}>).queryKeys as readonly string[];if(!Object.keys(query).length||allowed.some(k=>!nonempty(query[k]))||Object.keys(query).some(k=>input.placementId==='live_tab'?!/^[a-z][a-z0-9_]{0,63}$/.test(k)||/token|key|cookie|buvid|ad_extra|sign|password/i.test(k):!allowed.includes(k)))throw Error('Captured page/owner query selector is required');}
 const rule=RuleSchema.parse({...baseline,body,mode:pb?'pb_patch':'json_patch',...(pb?{}:{queryFields:query}),patches:[]});
 const ack=RuleSchema.parse({id:rule.id+'_wise_ack',host:'cm.bilibili.com',path:'/cm/api/fees/wise',method:'POST',protocol:'json',mode:'event_ack',marker,body:{code:0},required:false});
 const scene=createScenarioWithPatcher(input.projectId,input.name,[rule,ack],[{ruleId:rule.id,patches}],input.caseIds,[],bilibiliPatchValue);
 scene.notes=JSON.stringify({kind:'placement-recipe',placementId:input.placementId,platform:input.platform,scope:recipe.scope,fixtureSource:input.fixtureSource,fixtureHash:digest(input.fixtureItem),fieldBasis:input.fieldBasis,marker,baselineHash:digest(baseline),variantPatches:input.variantPatches??[],jsonPatches:input.jsonPatches??[],businessAcceptance:'not-established-by-data-construction'});
 return scene;
}
