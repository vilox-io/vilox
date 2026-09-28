import {exactNumberLiteral} from './exact-json.js';
import type {NetworkFlow} from './contracts.js';

type ObjectValue=Record<string,unknown>;
const object=(value:unknown):ObjectValue|undefined=>value!==null&&typeof value==='object'&&!Array.isArray(value)?value as ObjectValue:undefined;
const identity=(value:unknown):string|undefined=>typeof value==='string'||typeof value==='number'?String(value):exactNumberLiteral(value);
const viewEndpoint='https://grpc.biliapi.net/bilibili.app.viewunite.v1.View/View';
const wiseEndpoint='https://cm.bilibili.com/cm/api/fees/wise';
const feedEndpoint='https://app.bilibili.com/x/v2/feed/index';

/** Source-backed evidence links only. A run verdict still requires a case expectation and a complete capture window. */
export function linkViewAdExposure(flows:NetworkFlow[]){
 const wise=flows.filter(f=>f.method==='POST'&&f.url===wiseEndpoint);
 const links=[];
 for(const view of flows.filter(f=>f.method==='POST'&&f.url===viewEndpoint&&f.complete&&!f.error&&f.status===200&&f.grpcStatus==='0')){
  const response=object(view.responseJson),cm=object(response?.cm),request=object(view.requestJson);
  const aid=identity(request?.aid),items=cm?.sourceContentItem;
  if(!aid||!Array.isArray(items))continue;
  const responseAid=identity(object(response?.arc)?.aid);
  if(responseAid&&responseAid!==aid)continue;
  for(const [index,item] of items.entries()){
   const source=object(object(item)?.sourceContent),ad=object(source?.adContent);
   const creativeId=identity(ad?.creativeId),requestId=identity(source?.requestId),sourceId=identity(source?.sourceId),resourceId=identity(source?.resourceId);
   if(!creativeId||!requestId||!sourceId||!resourceId)continue;
   const events:{flowId:string;index:number;event:string}[]=[];
   const incompleteFlowIds:string[]=[];
   for(const flow of wise){
    if(flow.startedAt<(view.endedAt??view.startedAt))continue;
    if(!flow.complete||!flow.requestComplete||flow.requestError||flow.error){incompleteFlowIds.push(flow.id);continue;}
    const uploads=object(flow.requestJson)?.uploads;
    if(!Array.isArray(uploads)){incompleteFlowIds.push(flow.id);continue;}
    for(const [uploadIndex,raw] of uploads.entries()){
     const upload=object(raw);
     if(identity(upload?.creative_id)!==creativeId||identity(upload?.request_id)!==requestId||identity(upload?.src_id)!==sourceId||identity(upload?.resource_id)!==resourceId||identity(upload?.av_id)!==aid)continue;
     if(typeof upload?.event==='string')events.push({flowId:flow.id,index:uploadIndex,event:upload.event});
    }
   }
   links.push({viewFlowId:view.id,adIndex:index,aid,creativeId,requestId,sourceId,resourceId,cardType:identity(ad?.cardType),events,incompleteFlowIds});
  }
 }
 return links;
}

/** Match a product-injected feed card to the uploads emitted after its feed response. */
export function linkFeedAdExposure(flows:NetworkFlow[]){
 const wise=flows.filter(f=>f.method==='POST'&&f.url===wiseEndpoint);
 const links=[];
 for(const feed of flows.filter(f=>f.method==='GET'&&f.url.split('?')[0]===feedEndpoint&&f.ruleId&&f.complete&&!f.error&&f.status===200)){
  const items=object(object(feed.responseJson)?.data)?.items;
  if(!Array.isArray(items))continue;
  for(const [index,item] of items.entries()){
   const ad=object(object(item)?.ad_info),marker=identity(ad?.ad_cb);
   if(!marker?.startsWith('mtest-')||identity(ad?.request_id)!==marker)continue;
   const events:{flowId:string;index:number;event:string}[]=[];
   const incompleteFlowIds:string[]=[];
   for(const flow of wise){
    if(flow.startedAt<(feed.endedAt??feed.startedAt))continue;
    if(!flow.complete||!flow.requestComplete||flow.requestError||flow.error){incompleteFlowIds.push(flow.id);continue;}
    const uploads=object(flow.requestJson)?.uploads;
    if(!Array.isArray(uploads)){incompleteFlowIds.push(flow.id);continue;}
    for(const [uploadIndex,raw] of uploads.entries()){
     const upload=object(raw);
     if(identity(upload?.ad_cb)!==marker||identity(upload?.request_id)!==marker)continue;
     if(typeof upload?.event==='string')events.push({flowId:flow.id,index:uploadIndex,event:upload.event});
    }
   }
   links.push({feedFlowId:feed.id,ruleId:feed.ruleId!,slotIndex:index,marker,cardType:identity(ad?.card_type),creativeId:identity(ad?.creative_id),events,incompleteFlowIds});
  }
 }
 return links;
}
