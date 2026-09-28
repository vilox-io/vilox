import type {RecipePlacement} from './placement-recipes.js';
import {getField} from './scenarios.js';
import {parseExactJSON,stringifyExactJSON,exactNumberLiteral} from './exact-json.js';
import { createHash } from 'node:crypto';
import { readFile, readdir, realpath, stat } from 'node:fs/promises';
import { isAbsolute, join } from 'node:path';
import type { Project } from './contracts.js';

type Kind='view_under_player'|'tianma_feed'|'story_feed'|'splash'|'topview'|RecipePlacement;
const fileName=/^[a-zA-Z0-9_.-]+\.json$/;
const parseFixture=(raw:string)=>parseExactJSON(raw,false);
function candidates(data:any):{kind:Kind;index:number;cardType:string;pointer?:string}[]{
 const result:{kind:Kind;index:number;cardType:string;pointer?:string}[]=[];
 const view=data?.cm?.sourceContentItem;
 if(Array.isArray(view))for(const [index,item] of view.entries())if(item?.sourceContent?.['@type']==='type.googleapis.com/bilibili.ad.v1.SourceContentDto'&&item.sourceContent.adContent)result.push({kind:'view_under_player',index,cardType:String(item.sourceContent.adContent.cardType??'')});
 const feed=data?.data?.items;
 if(Array.isArray(feed))for(const [index,item] of feed.entries()){
  if(item?.ad_info&&item.card_type)result.push({kind:'tianma_feed',index,cardType:String(item.ad_info.card_type??item.card_type)});
  else if(item?.ad_info&&item.player_args&&item.card_goto)result.push({kind:'story_feed',index,cardType:String(item.ad_info.card_type??item.card_goto)});
 }
 const offer=(kind:RecipePlacement|'splash'|'topview',pointer:string,valid:boolean,cardType:unknown='')=>{if(valid)result.push({kind,index:result.filter(c=>c.kind===kind).length,cardType:String(cardType??''),pointer});};
 for(const [i,item] of (Array.isArray(data?.data?.items)?data.data.items:[]).entries()){
  const card=item?.ad_info?.extra?.card;
  offer('story_selection',`/data/items/${i}`,!!card?.story_style_selection_module,item?.ad_info?.card_type);
  offer('story_subcard',`/data/items/${i}`,!!card?.subcard_module,item?.ad_info?.card_type);
 }
 for(const [i,order] of (Array.isArray(data?.data?.list)?data.data.list:[]).entries())if(order?.type===0||order?.type===1||order?.type===4)offer(order.type===4?'topview':'splash',`/data/list/${i}`,[14,39].includes(order.card_type),order.card_type);
 for(const [i,ad] of (Array.isArray(data?.data?.ads)?data.data.ads:[]).entries())offer('video_dm',`/data/ads/${i}`,!!ad?.ad_info?.creative_id,ad?.ad_info?.card_type);
 for(const [m,group] of (Array.isArray(data?.data?.card_list)?data.data.card_list:[]).entries())for(const [i,item] of (Array.isArray(group?.card_data?.banner_v1?.list)?group.card_data.banner_v1.list:[]).entries())offer('live_tab',`/data/card_list/${m}/card_data/banner_v1/list/${i}`,!!item?.ad_transparent_content?.ad_content);
 const searchBranches=['brand_ad','picture_ad_147','game_ad','brand_ad_av','brand_ad_local_av','brand_ad_live','banner_ad_108'];
 offer('search','',typeof data?.goto==='string'&&typeof data?.linktype==='string'&&searchBranches.some(key=>data[key]?.creative_id!=null),data?.goto);
 const typed=(v:any)=>v?.['@type']==='type.googleapis.com/bilibili.ad.v1.SourceContentDto'&&v.adContent&&typeof v.adContent==='object';
 for(const [i,item] of (Array.isArray(data?.ads?.list)?data.ads.list:[]).entries())offer('pause_ad',`/ads/list/${i}`,!!typed(item?.sourceContent),item?.sourceContent?.adContent?.cardType);
 for(const [i,item] of (Array.isArray(data?.half?.ads?.list)?data.half.ads.list:[]).entries())offer('end_page',`/half/ads/list/${i}`,!!typed(item?.sourceContent),item?.sourceContent?.adContent?.cardType);
 offer('comment','/cm/sourceContent',!!typed(data?.cm?.sourceContent),data?.cm?.sourceContent?.adContent?.cardType);
 for(const [i,item] of (Array.isArray(data?.dynamicList?.list)?data.dynamicList.list:[]).entries())offer('dynamic',`/dynamicList/list/${i}`,!!typed(item?.extend?.sourceContent),item?.extend?.sourceContent?.adContent?.cardType);
 for(const [i,item] of (Array.isArray(data?.item)?data.item:[]).entries())offer('search',`/item/${i}`,typeof item?.cm?.jsonStr==='string'&&item.cm.jsonStr.trim().length>0,item?.goto);
 for(const [i,item] of (Array.isArray(data?.items)?data.items:[]).entries())offer('popular',`/items/${i}`,!!item?.smallCoverV5Ad?.base?.adInfo,item?.smallCoverV5Ad?.base?.adInfo?.cardType);
 offer('personal_space','/data/ad_source_content_v2',data?.data?.ad_source_content_v2?.ad_content?.creative_id!=null&&data?.data?.ad_source_content_v2?.source_id!=null&&data?.data?.ad_source_content_v2?.resource_id!=null);
 for(const [m,module] of (Array.isArray(data?.result?.modules)?data.result.modules:[]).entries())for(const [i,item] of (Array.isArray(module?.items)?module.items:[]).entries())offer('pgc_page',`/result/modules/${m}/items/${i}/source_content`,!!item?.source_content?.ad_content);
 return result;
}
async function fixture(project:Project,id:string){
 const match=/^(\d+):([a-zA-Z0-9_.-]+\.json)$/.exec(id);if(!match||!fileName.test(match[2]!))throw new Error('Invalid fixture identifier');
 const root=project.fixtureRoots[Number(match[1])];if(!root||!isAbsolute(root))throw new Error('Fixture root is not configured');
 const actualRoot=await realpath(root),path=join(actualRoot,match[2]!);if((await realpath(path))!==path)throw new Error('Fixture symlink is not allowed');
 const size=(await stat(path)).size;if(size>3_000_000)throw new Error('Fixture file exceeds 3 MB');
 const raw=await readFile(path);const data=parseFixture(raw.toString('utf8'));
 return{path,data,hash:createHash('sha256').update(raw).digest('hex')};
}
export async function listAdFixtures(project:Project){
 const results:{id:string;path:string;sha256:string;candidates:ReturnType<typeof candidates>}[]=[];
 for(const [rootIndex,root] of project.fixtureRoots.entries()){
  if(!isAbsolute(root))throw new Error('Fixture root must be absolute');
  const names=(await readdir(root)).filter(name=>fileName.test(name)).slice(0,2000);
  for(const name of names){
   try{const found=await fixture(project,`${rootIndex}:${name}`);const entries=candidates(found.data);if(entries.length)results.push({id:`${rootIndex}:${name}`,path:found.path,sha256:found.hash,candidates:entries});}
   catch(e:any){if(e?.code==='ENOENT'||/exceeds 3 MB|symlink/.test(e?.message??''))continue;throw e;}
  }
 }
 return results;
}
export async function readAdFixture(project:Project,id:string,kind:Kind,index:number){
 const found=await fixture(project,id);
 if(!Number.isInteger(index)||index<0||!candidates(found.data).some(c=>c.kind===kind&&c.index===index))throw new Error('Fixture candidate is not an advertisement of the requested placement');
 const selected=candidates(found.data).find(c=>c.kind===kind&&c.index===index)!;
 let item=selected.pointer!==undefined?getField(found.data,selected.pointer).value:kind==='view_under_player'?found.data.cm.sourceContentItem[index]:found.data.data.items[index];
 if(kind==='search'&&selected.pointer===''){
  const raw=item as Record<string,unknown>,carrier:Record<string,unknown>={cm:{jsonStr:stringifyExactJSON(raw)}};
  for(const key of ['goto','linktype','uri','param','trackid'])if(raw[key]!==undefined&&raw[key]!==null){const exact=exactNumberLiteral(raw[key]);if(typeof raw[key]!=='string'&&typeof raw[key]!=='number'&&exact===undefined)throw Error('Search outer routing value is not scalar: '+key);carrier[key]=exact??String(raw[key]);}
  if(raw.position!==undefined)carrier.position=raw.position;
  item=carrier;
 }
 return{source:found.path,sha256:found.hash,kind,index,item,sourcePointer:selected.pointer,representation:kind==='search'&&selected.pointer===''?'search-json-to-pb-carrier':'as-stored'};
}
