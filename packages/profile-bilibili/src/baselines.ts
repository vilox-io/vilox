import {placementRecipes} from './placement-recipes.js';
import {isDeepStrictEqual} from 'node:util';
import {exactNumberLiteral, id, digest, getField, RuleSchema, type ArtifactStore, type NetworkFlow, type Project, type RunAttempt} from '@vilox/wright';

export type TrafficReader = (runId: string) => Promise<NetworkFlow[]>;

function requestIdentityValue(value:unknown):string|number|boolean|Record<string,string>{
 if(typeof value==='string'||typeof value==='boolean')return value;
 if(typeof value==='number'&&Number.isSafeInteger(value))return value;
 if(exactNumberLiteral(value)!==undefined)return structuredClone(value) as Record<string,string>;
 throw Error('实测请求身份字段不是受支持的标量');
}

export async function baselineFromFlow(store:ArtifactStore,readTraffic:TrafficReader,project:Project,runId:string,flowId:string){
 const run=await store.get<RunAttempt>('run-attempts',runId);if(run.projectId!==project.id)throw new Error('探索流量与当前项目不一致');
 const flows=await readTraffic(runId);const flow=flows.find(f=>f.id===flowId);if(!flow||!flow.complete||flow.error||flow.truncated||flow.decodeError||flow.responseJson===undefined)throw new Error('响应没有完整解码，不能作为数据基准');
 const url=new URL(flow.url);if(url.port)throw new Error('该响应使用独立端口，需要显式端口匹配契约');if(flow.status<200||flow.status>=300)throw new Error('自动基准需要成功响应，不能把错误响应当作正常样本');
 if(!flow.responseJson||typeof flow.responseJson!=='object')throw new Error('该响应不是结构化 JSON 对象');
 const hasUnsafeInteger=(v:unknown):boolean=>typeof v==='number'?Number.isInteger(v)&&!Number.isSafeInteger(v):Array.isArray(v)?v.some(hasUnsafeInteger):!!v&&typeof v==='object'?Object.values(v).some(hasUnsafeInteger):false;
 const isTianmaFeed=flow.method==='GET'&&url.hostname==='app.bilibili.com'&&url.pathname==='/x/v2/feed/index';
 const isStoryFeed=flow.method==='GET'&&url.hostname==='app.bilibili.com'&&url.pathname==='/x/v2/feed/index/story';
 if(hasUnsafeInteger(flow.responseJson)&&!isTianmaFeed&&!isStoryFeed)throw new Error('响应包含超出安全整数范围的值，需要无损数字适配，不能生成会改变网关字段的 Mock');
 let rule,matchScope:string;
 const grpcRoutes:Record<string,string>={
  '/bilibili.app.viewunite.v1.View/View':'',
  '/bilibili.app.viewunite.v1.View/AIRelateAsync':'/req',
 };
 const recipe=Object.values(placementRecipes).find(r=>r.protocol==='grpc'&&r.host===url.hostname&&r.path===url.pathname);
 if(recipe&&'requestKeys'in recipe&&flow.method==='POST'){
  if(!flow.contentType?.includes('application/grpc')||flow.grpcStatus!=='0'||!flow.requestComplete||flow.requestError||!flow.schemaHash)throw Error('广告位 PB 基准需要完整成功的请求、响应及描述符');
  if(!project.schemaPath||project.schemaSnapshot?.hash&&project.schemaSnapshot.hash!==flow.schemaHash)throw Error('抓包描述符与项目快照不一致');
  const requestFields:Record<string,ReturnType<typeof requestIdentityValue>>={};
  for(const field of recipe.requestKeys){const found=getField(flow.requestJson,field);if(!found.exists)continue;requestFields[field]=requestIdentityValue(found.value);}
  if(recipe.requiredRequestKeys.some(field=>!Object.hasOwn(requestFields,field)))throw Error('实测请求缺少广告位身份字段：'+recipe.requiredRequestKeys.join(', '));
  rule=RuleSchema.parse({id:id('rule'),host:url.hostname,path:url.pathname,method:'POST',protocol:'grpc',mode:'pb_patch',schemaHash:flow.schemaHash,requestFields,body:flow.responseJson,status:200,required:true});
  matchScope='placement-specific unary gRPC request identity; guarded patch of the live response';
 }else if(flow.method==='POST'&&url.hostname==='grpc.biliapi.net'&&Object.hasOwn(grpcRoutes,url.pathname)){
  if(!flow.contentType?.includes('application/grpc')||flow.grpcStatus!=='0'||!flow.requestComplete||flow.requestError||!flow.schemaHash)throw new Error('播放页 gRPC 基准需要完整请求、成功响应和已绑定描述符');
  if(!project.schemaPath)throw new Error('项目尚未绑定 PB 描述符快照');
  if(project.schemaSnapshot?.hash&&project.schemaSnapshot.hash!==flow.schemaHash)throw new Error('抓包描述符与项目快照不一致');
  const req=flow.requestJson as any;const parent=grpcRoutes[url.pathname]?req?.req:req;
  const aid=parent?.aid,bvid=parent?.bvid;
  const identity=typeof aid==='string'&&aid!=='0'&&/^\d+$/.test(aid)?{field:'aid',value:aid}:typeof bvid==='string'&&bvid.length>0?{field:'bvid',value:bvid}:null;
  if(!identity)throw new Error('播放页请求缺少可匹配的视频身份 aid/bvid');
  const field=grpcRoutes[url.pathname]+'/'+identity.field;const requestFields={[field]:identity.value};
  const competing=flows.filter(candidate=>{if(candidate.id===flow.id||candidate.method!==flow.method)return false;let other:URL;try{other=new URL(candidate.url);}catch{return false;}if(other.hostname!==url.hostname||other.pathname!==url.pathname)return false;const r=grpcRoutes[url.pathname]?(candidate.requestJson as any)?.req:candidate.requestJson as any;return r?.[identity.field]===identity.value;});
  if(competing.some(candidate=>!candidate.complete||candidate.truncated||candidate.decodeError||candidate.responseJson===undefined||digest(candidate.responseJson)!==digest(flow.responseJson)))throw new Error('同一视频请求出现不同或不完整的响应，请先确定目标阶段，不能把单份响应当作唯一基准');
  rule=RuleSchema.parse({id:id('rule'),host:url.hostname,path:url.pathname,method:'POST',protocol:'grpc',mode:'pb_patch',schemaHash:flow.schemaHash,requestFields,body:flow.responseJson,status:200,required:true});
  matchScope=`unary gRPC ${url.hostname}${url.pathname} with ${field}; live upstream PB is patched at execution`;
 }else{
  if(flow.method!=='GET'||flow.grpcStatus!==undefined||/(login|passport|token|logout|password|pay|purchase|order|reserve|follow|account)/i.test(url.pathname))throw new Error('自动响应基准目前仅支持只读 HTTP GET JSON 或已识别的播放页 gRPC 查询');
  rule=RuleSchema.parse({id:id('rule'),host:url.hostname,path:url.pathname,method:flow.method,protocol:'json',mode:isTianmaFeed||isStoryFeed?'json_patch':'replace',body:flow.responseJson,status:flow.status,required:true});
  matchScope=isTianmaFeed?'Tianma design baseline only; scenario must select observed query fields and patch the current upstream JSON without replacing numeric gateway fields':isStoryFeed?'Story design baseline only; scenario must bind captured pull and aid/cid query identity and patch one ad-free live item':'host/path/method for this isolated run; query parameters are not matched';
 }
 const baseline={id:id('baseline'),projectId:project.id,runId,flowId,rule,responseHash:digest(flow.responseJson),matchScope,createdAt:new Date().toISOString()};await store.put('baselines',baseline.id,baseline,true);return baselineSummary(baseline);
}
export function baselineSummary(b:any){return{id:b.id,projectId:b.projectId,runId:b.runId,flowId:b.flowId,responseHash:b.responseHash,matchScope:b.matchScope,mode:b.rule.mode,ruleId:b.rule.id,host:b.rule.host,path:b.rule.path,method:b.rule.method,protocol:b.rule.protocol,schemaHash:b.rule.schemaHash,requestIdentityFields:Object.keys(b.rule.requestFields??{}),bodyKeys:Object.keys(b.rule.body??{}),createdAt:b.createdAt};}
export async function readBaseline(store:ArtifactStore,project:Project,key:string,field:string){const b=await store.get<any>('baselines',key);if(b.projectId!==project.id)throw new Error('基准不属于当前项目');const selected=getField(b.rule.body,field);if(!selected.exists)throw new Error('基准字段不存在');const value=JSON.stringify(selected.value);return value.length<=48000?{...baselineSummary(b),field,value:selected.value}:{...baselineSummary(b),field,tooLarge:true,keys:Object.keys(selected.value as any),instruction:'请使用更具体的 JSON Pointer 读取子字段'};}

/** Re-read the actual receipt, not only the saved response projection. */
export async function verifyBaselineEvidence(store:ArtifactStore,readTraffic:TrafficReader,baseline:any){
 const run=await store.get<RunAttempt>('run-attempts',baseline.runId);
 const flow=(await readTraffic(baseline.runId)).find(f=>f.id===baseline.flowId);
 if(run.projectId!==baseline.projectId||!flow||!flow.complete||flow.truncated||flow.error||flow.decodeError||flow.responseJson===undefined||digest(flow.responseJson)!==baseline.responseHash)throw Error('原始抓包基准证据缺失或变化');
 const url=new URL(flow.url);
 if(url.host!==baseline.rule.host||url.pathname!==baseline.rule.path||flow.method!==baseline.rule.method||flow.status!==baseline.rule.status)throw Error('原始请求身份已变化');
 if(baseline.rule.protocol==='grpc'){
  if(!flow.requestComplete||flow.requestError||flow.grpcStatus!=='0'||flow.schemaHash!==baseline.rule.schemaHash)throw Error('原始 PB 请求或描述符证据已变化');
  for(const [field,expected] of Object.entries(baseline.rule.requestFields??{})){
   const found=getField(flow.requestJson,field);if(!found.exists||!isDeepStrictEqual(requestIdentityValue(found.value),requestIdentityValue(expected)))throw Error('原始 PB 请求筛选值已变化');
  }
 }
 return flow;
}
