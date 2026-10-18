import {parseExactJSON} from '@vilox/wright';
import { readdir, readFile } from 'node:fs/promises';
import {RuleSchema,importHassan} from '@vilox/wright';
import type { NetworkFlow, RunEvent, RunRecord, TestProfile } from '@vilox/wright';
import { Store } from './store.js';
import {InterceptionFailureSchema,type InterceptionFailure} from '@vilox/wright';
import {z} from 'zod';

export const TrafficDraftSchema=z.object({
 id:z.string().min(1),sourceRunId:z.string().min(1),sourceFlowId:z.string().min(1),projectId:z.string().min(1),
 rule:RuleSchema,losses:z.array(z.string()),schemaStatus:z.enum(['unverified','dry_run_passed','dry_run_failed']),status:z.enum(['draft','activated','rejected']),
 activationId:z.string().optional(),createdAt:z.string().datetime(),updatedAt:z.string().datetime(),
 previousDraftId:z.string().min(1).optional(),sourceFlowHash:z.string().regex(/^[a-f0-9]{64}$/).optional(),
}).strict();
export type TrafficDraft=z.infer<typeof TrafficDraftSchema>;
export function trafficFlowDetail(flows:NetworkFlow[],flowId:string){const flow=flows.find(item=>item.id===flowId);if(!flow)throw new Error('Traffic flow is not owned by this run');return flow;}
export function draftRuleFromFlow(flow:NetworkFlow,projectId:string,runId:string,name?:string):TrafficDraft{
 let url:URL;try{url=new URL(flow.url);}catch{throw Error('Captured flow URL is invalid');}
 const protocol=flow.grpcStatus!==undefined||url.pathname.includes('/')&&url.pathname.split('/').length>3?'grpc':'json';
 const rule=RuleSchema.parse({id:`draft_${flow.id}`,host:url.host,path:url.pathname||'/',method:flow.method,protocol,body:flow.responseJson??{},status:flow.status||200,grpcStatus:flow.grpcStatus??0,headers:{},trailers:{},delayMs:0,required:true,schemaHash:flow.schemaHash});
 const now=new Date().toISOString();return TrafficDraftSchema.parse({id:`traffic_draft_${flow.id}`,sourceRunId:runId,sourceFlowId:flow.id,projectId,rule,losses:[...(flow.decodeError?['decode_error']:[]),...(flow.complete?[]:['incomplete_response']),...(flow.truncated?['truncated']:[])],schemaStatus:'unverified',status:'draft',createdAt:now,updatedAt:now});
}
export function dryRunTrafficDraft(draft:TrafficDraft){
 const losses=[...draft.losses];try{RuleSchema.parse(draft.rule);}catch(error){losses.push(error instanceof Error?error.message:'rule_schema_invalid');}
 return{status:losses.length?'failed':'passed',losses:[...new Set(losses)],ruleId:draft.rule.id,sourceFlowId:draft.sourceFlowId};
}
export function importHassanDrafts(items:unknown[],projectId:string){
 return items.map((item,index)=>{try{const rule=importHassan([item])[0]!,parsed=RuleSchema.parse(rule);return{index,status:'draft' as const,rule:parsed,losses:[] as string[]};}catch(error){return{index,status:'rejected' as const,losses:[error instanceof Error?error.message:'unsupported_hassan_rule']};}});
}

function fieldPaths(value:unknown,prefix='',depth=0):string[]{
  if(depth>5||!value||typeof value!=='object')return [];
  return Object.entries(value).slice(0,80).flatMap(([key,v])=>{
    const path=prefix+'/'+key.replaceAll('~','~0').replaceAll('/','~1');
    return [path,...fieldPaths(v,path,depth+1)];
  }).slice(0,200);
}
export async function readTraffic(store:Store,runId:string):Promise<NetworkFlow[]>{
  await store.get<RunRecord>('run-attempts',runId);
  let files:string[];
  try{files=await readdir(store.file('artifacts',runId,'network'));}catch(e:any){if(e.code==='ENOENT')return [];throw e;}
  const flows:NetworkFlow[]=[];
  for(const file of files.filter(f=>/^flow_[a-f0-9]+\.json$/.test(f))){
    flows.push(parseExactJSON(await readFile(store.file('artifacts',runId,'network',file),'utf8')));
  }
  return flows.sort((a,b)=>a.startedAt.localeCompare(b.startedAt));
}
export async function readInterceptionFailures(store:Store,runId:string):Promise<InterceptionFailure[]>{
 await store.get<RunRecord>('run-attempts',runId);
 let files:string[];
 try{files=await readdir(store.file('artifacts',runId,'network'));}catch(e:any){if(e.code==='ENOENT')return [];throw e;}
 return Promise.all(files.filter(f=>/^intercept_[a-f0-9]{24}\.json$/.test(f)).map(async file=>{const failure=InterceptionFailureSchema.parse(parseExactJSON(await readFile(store.file('artifacts',runId,'network',file),'utf8')));if(file!==`intercept_${failure.id}.json`)throw Error('TLS 诊断归档身份不匹配');return failure;}));
}
export function summarizeTraffic(flows:NetworkFlow[],events:RunEvent[]){
  const actions=events.filter(e=>['action_intent','host_session_started','case_started'].includes(e.type));
  const scoped=events.find(event=>event.type==='proxy_attached'&&typeof (event.data as {clientIp?:unknown})?.clientIp==='string')?.data as {clientIp?:string}|undefined;
  const groups=new Map<string,any>();
  const requests=flows.map(f=>{
    let url:URL;try{url=new URL(f.url);}catch{return{id:f.id,error:'Invalid captured URL'};}
    const action=actions.filter(a=>a.at<=f.startedAt).at(-1);
    const key=f.method+' '+url.host+url.pathname;
    const durationMs=f.endedAt?Date.parse(f.endedAt)-Date.parse(f.startedAt):null;
    let group=groups.get(key);
    if(!group){group={endpoint:key,host:url.host,path:url.pathname,method:f.method,count:0,failures:0,incomplete:0,mockHits:0,totalDurationMs:0,requestFields:[],responseFields:[],flowIds:[]};groups.set(key,group);}
    group.count++;group.failures+=f.status>=400||Boolean(f.error)||(!!f.grpcStatus&&f.grpcStatus!=='0')?1:0;
    group.incomplete+=!f.complete?1:0;group.mockHits+=f.ruleId?1:0;group.totalDurationMs+=durationMs??0;
    group.requestFields=[...new Set([...group.requestFields,...fieldPaths(f.requestJson)])];
    group.responseFields=[...new Set([...group.responseFields,...fieldPaths(f.responseJson)])];
    group.flowIds.push(f.id);
    return{id:f.id,endpoint:key,startedAt:f.startedAt,durationMs,status:f.status,grpcStatus:f.grpcStatus,ruleId:f.ruleId,upstreamSha256:f.upstreamSha256,appliedPatchCount:f.appliedPatches?.length??0,patchSkipped:f.patchSkipped,complete:f.complete,truncated:f.truncated,decodeError:f.decodeError,requestError:f.requestError,error:f.error,actionEventId:action?.id,attribution:'temporal-correlation-only'};
  });
  return{total:flows.length,endpoints:[...groups.values()],requests,scope:scoped?.clientIp?`HTTP(S) requests observed from this run's registered TCP peer ${scoped.clientIp}. Other registered devices are excluded at capture scope; action correlation still does not prove App ownership. Direct sockets, QUIC, IP changes and pinned TLS can bypass or fail interception.`:'All HTTP(S) requests observed by this run proxy. Device-wide traffic; action correlation does not prove App ownership. Direct sockets, QUIC and pinned TLS can bypass or fail interception.'};
}

export async function trafficReport(store:Store,runId:string,profile:TestProfile){const flows=await readTraffic(store,runId),report=summarizeTraffic(flows,await store.events(runId));return{...report,...profile.summarizeNetwork(flows),scope:report.scope+' TLS diagnostics record failure observations: scenarioId is active at failure-record time, not proof of the CONNECT origin scene or App ownership.',interceptionFailures:await readInterceptionFailures(store,runId)};}
