import type {NetworkFlow} from './contracts.js';

type ObjectValue=Record<string,unknown>;
const object=(value:unknown):ObjectValue|undefined=>value!==null&&typeof value==='object'&&!Array.isArray(value)?value as ObjectValue:undefined;
const identity=(value:unknown):string|undefined=>typeof value==='string'||typeof value==='number'?String(value):undefined;
const viewEndpoint='https://grpc.biliapi.net/bilibili.app.viewunite.v1.View/View';
const wiseEndpoint='https://cm.bilibili.com/cm/api/fees/wise';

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
