import {randomUUID} from 'node:crypto';
import {RuleSchema,type MockRule,type Patch} from '@vilox/wright';
import {createScenarioWithPatcher,patchValue} from '@vilox/wright';
import {digest} from '@vilox/wright';
import {parseExactJSON} from '@vilox/wright';
import {bilibiliPatchValue} from './patches.js';
export const splashRecipeContract={placements:['splash','topview'],platform:'android',endpoints:['/x/v2/splash/list','/x/v2/splash/show'],scope:'paired preload image/video order and show strategy; cache, asset completion and frequency state need device evidence',queryKeys:['width','height'],timeUnit:'epoch-seconds',orderTypes:{splash:[0,1],topview:[4]},supportedCardTypes:[14,39]} as const;
const object=(v:unknown):v is Record<string,any>=>v!==null&&typeof v==='object'&&!Array.isArray(v);
export function createSplashScenario(input:{projectId:string;platform:string;placementId:'splash'|'topview';name:string;listBaseline:MockRule;showBaseline:MockRule;listQuery:Record<string,string>;showQuery:Record<string,string>;fixtureItem:unknown;fixtureSource:string;fieldBasis:string;caseIds:string[];testOrderId:string;window:{start:number;end:number};variantPatches?:Patch[];marker?:string}){
 if(!['splash','topview'].includes(input.placementId))throw Error('Unknown splash placement');
 if(input.platform!=='android')throw Error('Splash data recipe currently targets Android only');
 if(!input.fixtureSource.trim()||!input.fieldBasis.trim()||!input.caseIds.length)throw Error('Fixture provenance, field basis and bound cases required');
 if(!/^[1-9]\d{0,18}$/.test(input.testOrderId)||BigInt(input.testOrderId)>9223372036854775807n)throw Error('Explicit positive int64 test order ID required');
 if(!Number.isSafeInteger(input.window.start)||!Number.isSafeInteger(input.window.end)||input.window.start<0||input.window.start>input.window.end)throw Error('Explicit ordered epoch-second window required');
 if((input.variantPatches??[]).some(p=>!['add','replace','remove','test'].includes(p.op)||p.selector))throw Error('Order variants require ordinary field patches');
 if((input.variantPatches??[]).some(p=>p.op!=='test'&&['/id','/begin_time','/end_time','/ad_cb','/request_id'].includes(p.path)))throw Error('Use testOrderId/window for order identity and time; runtime marker fields are reserved');
 const order=patchValue(input.fixtureItem,input.variantPatches??[]);
 if(!object(order)||(input.placementId==='topview'?order.type!==4:![0,1].includes(order.type))||![14,39].includes(order.card_type))throw Error('Recipe supports explicit normal/TopView preload image or video orders only');
 if(order.card_type===14&&(!order.thumb||!order.hash)||order.card_type===39&&(!order.video_url||!order.video_hash))throw Error('Fixture must identify its actual asset URL and hash; no invented media defaults');
 const marker=input.marker??`vilox-${randomUUID()}`;if(!/^vilox-[a-zA-Z0-9-]{8,80}$/.test(marker))throw Error('Invalid test marker');
 order.id=parseExactJSON(input.testOrderId,false);order.begin_time=input.window.start;order.end_time=input.window.end;order.ad_cb=marker;order.request_id=marker;
 const strategy={id:order.id,stime:input.window.start,etime:input.window.end,ad_cb:marker};
 const baselines=[RuleSchema.parse(input.listBaseline),RuleSchema.parse(input.showBaseline)],queries=[input.listQuery,input.showQuery];
 const rules=baselines.map((b,i)=>{
  if(b.host!=='app.bilibili.com'||b.path!==splashRecipeContract.endpoints[i]||b.protocol!=='json'||b.method!=='GET'||b.patches.length||!object(b.body)||b.body.code!==0||!object(b.body.data))throw Error('Requires two complete successful splash baselines in list/show order');
  const query=queries[i]!;if(Object.keys(query).some(k=>!splashRecipeContract.queryKeys.includes(k as 'width'|'height'))||splashRecipeContract.queryKeys.some(k=>!/^\d+$/.test(query[k]??'')||Number(query[k])<=0))throw Error('Captured width and height are required');
  if(i&&splashRecipeContract.queryKeys.some(k=>query[k]!==queries[0]![k]))throw Error('Paired splash baselines must belong to the same viewport');
  return RuleSchema.parse({...b,mode:'json_patch',queryFields:query,patches:[]});
 });
 const changes=rules.map((r,i)=>({ruleId:r.id,patches:[{op:'test' as const,path:'/code',value:0},{op:'add' as const,path:'/data/splash_request_id',value:marker},{op:'add' as const,path:'/data/show',value:[strategy]},...(i===0?[{op:'add' as const,path:'/data/list',value:[order]},{op:'add' as const,path:'/data/keep_ids',value:[order.id]}]:[])]}));
 const ack=RuleSchema.parse({id:rules[0]!.id+'_wise_ack',host:'cm.bilibili.com',path:'/cm/api/fees/wise',method:'POST',protocol:'json',mode:'event_ack',marker,body:{code:0},required:false});
 const scene=createScenarioWithPatcher(input.projectId,input.name,[...rules,ack],changes,input.caseIds,[],bilibiliPatchValue);
 scene.notes=JSON.stringify({kind:'splash-paired-recipe',placementId:input.placementId,scope:splashRecipeContract.scope,fixtureHash:digest(input.fixtureItem),fixtureSource:input.fixtureSource,fieldBasis:input.fieldBasis,testOrderId:input.testOrderId,window:input.window,marker,preserved:'upstream policies and unrelated gateway members',businessAcceptance:'not-established-by-data-construction'});
 return scene;
}
