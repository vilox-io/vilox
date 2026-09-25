import { isDeepStrictEqual } from 'node:util';
import type { Check, CheckResult, NetworkFlow, Observation } from './contracts.js';
import { getField } from './scenarios.js';
import { linkViewAdExposure, linkFeedAdExposure } from './ad-exposure.js';

export function compare(value:unknown,expected:unknown,operator:Check['operator']):boolean {
  if(operator==='equals')return isDeepStrictEqual(value,expected);
  if(operator==='contains')return typeof value==='string'&&typeof expected==='string'?value.includes(expected):Array.isArray(value)&&value.some(v=>isDeepStrictEqual(v,expected));
  if(operator==='gte'||operator==='lte')return typeof value==='number'&&typeof expected==='number'&&(operator==='gte'?value>=expected:value<=expected);
  return false;
}
export function matchesEndpoint(raw:string,target:string):boolean {
  if(!target)return true;
  try{
    const url=new URL(raw);
    if(target.startsWith('/')){const wanted=new URL(target,'https://mtest.invalid');return url.pathname===wanted.pathname&&(!wanted.search||url.search===wanted.search);}
    const wanted=new URL(target.includes('://')?target:'https://'+target);
    return url.host===wanted.host&&url.pathname===wanted.pathname&&(!wanted.search||url.search===wanted.search);
  }catch{return false;}
}
export function evaluate(check:Check,observation:Observation|undefined,network:{flows:NetworkFlow[];inflight:number;droppedFlows:number;observedRequestsComplete?:boolean;archiveError?:string}|undefined):CheckResult {
  const base={checkId:check.id,description:check.description,expected:check.expected,evidenceIds:[] as string[]};
  if(check.kind==='visual')return{...base,verdict:'inconclusive',reason:'需要独立视觉模型或人工证据审核'};
  if(check.kind==='ui_text'||check.kind==='ui_element'||check.kind==='foreground'){
    if(!observation)return{...base,verdict:'blocked',reason:'缺少设备观察'};
    if((check.kind==='ui_text'||check.kind==='ui_element')&&observation.treeError)return{...base,evidenceIds:[observation.id],verdict:'inconclusive',reason:'UI 树采集失败，不能证明文本存在或缺失'};
    if(check.kind==='ui_element'){
      if(!check.elementSelector)return{...base,verdict:'blocked',reason:'缺少明确元素身份'};
      const matches=observation.elements.filter(e=>Object.entries(check.elementSelector!).every(([k,v])=>e[k as keyof typeof e]===v));
      const passed=compare(matches.length>0,check.expected,check.operator);return{...base,actual:{present:matches.length>0,count:matches.length},evidenceIds:[observation.id],verdict:passed?'passed':'failed',reason:passed?'元素存在性符合预期':'元素存在性不符合预期'};
    }
    const values=check.kind==='foreground'?[observation.appId]:observation.elements.flatMap(e=>check.textSource==='text'?[e.text]:check.textSource==='description'?[e.description]:[e.text,e.description]).filter(Boolean);
    const matched=check.operator==='absent'?!values.some(v=>v.includes(check.target)):values.some(v=>compare(v,check.expected??check.target,check.operator));
    return{...base,actual:values,evidenceIds:[observation.id],verdict:matched?'passed':'failed',reason:matched?'当前观察满足检查':'当前观察与预期不一致'};
  }
  if(!network)return{...base,verdict:'blocked',reason:'未接入本次运行的网络采集'};
  if(check.kind==='view_ad_exposure'){
    if(network.archiveError||network.droppedFlows||network.observedRequestsComplete===false)return{...base,verdict:'inconclusive',reason:'网络归档不完整，不能验收展点'};
    const viewUrl='https://grpc.biliapi.net/bilibili.app.viewunite.v1.View/View';
    const wiseUrl='https://cm.bilibili.com/cm/api/fees/wise';
    const views=network.flows.filter(f=>f.method==='POST'&&f.url===viewUrl);
    const candidates=views.filter(f=>!check.target||String((f.requestJson as any)?.aid??'')===check.target||!f.requestComplete||!f.requestJson);
    if(!candidates.length)return{...base,verdict:'blocked',reason:'未观察到目标视频的 View 响应'};
    if(candidates.some(f=>!f.complete||f.truncated||f.error||f.decodeError||!f.requestComplete||f.requestError))return{...base,evidenceIds:candidates.map(f=>f.id),verdict:'inconclusive',reason:'目标 View 请求或响应未完整解码'};
    if(candidates.some(f=>f.status!==200||f.grpcStatus!=='0'))return{...base,evidenceIds:candidates.map(f=>f.id),verdict:'inconclusive',reason:'目标 View 返回失败，无法判定广告展点'};
    const links=linkViewAdExposure(network.flows).filter(link=>(!check.target||link.aid===check.target)&&(check.adCardType===undefined||link.cardType===String(check.adCardType)));
    if(!links.length)return{...base,evidenceIds:candidates.map(f=>f.id),verdict:'blocked',reason:'本观察窗没有满足目标卡型的可识别广告，不能把缺少投放当作业务失败'};
    if(links.length!==1)return{...base,evidenceIds:links.map(link=>link.viewFlowId),verdict:'blocked',reason:'目标广告不唯一，需限定视频、卡型或观察窗口'};
    const link=links[0]!;
    const selectedView=views.find(v=>v.id===link.viewFlowId)!;
    const wise=network.flows.filter(f=>f.method==='POST'&&f.url===wiseUrl&&f.startedAt>=(selectedView.endedAt??selectedView.startedAt));
    if(!wise.length)return{...base,evidenceIds:[link.viewFlowId],verdict:'blocked',reason:'未观察到展点通道，不能将采集缺失判为零事件'};
    const evidenceIds=[link.viewFlowId,...wise.map(f=>f.id)];
    if(link.incompleteFlowIds.length)return{...base,evidenceIds,verdict:'inconclusive',reason:'展点通道存在未完成或未解码的请求'};
    const expected=check.expected as Record<string,number>;
    const counts=Object.fromEntries(Object.keys(expected).map(event=>[event,link.events.filter(e=>e.event===event).length]));
    const matchedWise=wise.filter(f=>link.events.some(e=>e.flowId===f.id));
    const actual={aid:link.aid,creativeId:link.creativeId,cardType:link.cardType,counts,eventRefs:link.events.filter(e=>Object.hasOwn(expected,e.event)),localAckFlowIds:matchedWise.filter(f=>f.ruleId?.endsWith('_wise_ack')).map(f=>f.id)};
    if(matchedWise.some(f=>f.responseJson===undefined))return{...base,actual,evidenceIds,verdict:'inconclusive',reason:'目标广告展点响应未解码，无法确认业务应答'};
    const failedUploads=matchedWise.filter(f=>!(f.status>=200&&f.status<300)||(f.responseJson as any)?.code!==0);
    if(failedUploads.length)return{...base,actual,evidenceIds,verdict:'failed',reason:'目标广告展点已发出，但业务应答未成功'};
    const passed=Object.entries(expected).every(([event,count])=>counts[event]===count);
    return{...base,actual,evidenceIds,verdict:passed?'passed':'failed',reason:passed?'本次广告身份与展点次数均符合用例预期':'本次广告的展点次数不符合用例预期'};
  }
  if(check.kind==='feed_ad_exposure'){
    if(network.archiveError||network.droppedFlows||network.observedRequestsComplete===false)return{...base,verdict:'inconclusive',reason:'网络归档不完整，不能验收天马展点'};
    const feedUrl='https://app.bilibili.com/x/v2/feed/index',wiseUrl='https://cm.bilibili.com/cm/api/fees/wise';
    const feeds=network.flows.filter(f=>f.method==='GET'&&f.url.split('?')[0]===feedUrl&&(!check.ruleId||f.ruleId===check.ruleId));
    if(!feeds.length)return{...base,verdict:'blocked',reason:'未观察到目标天马请求'};
    if(feeds.some(f=>!f.complete||f.truncated||f.error||f.decodeError||f.status!==200))return{...base,evidenceIds:feeds.map(f=>f.id),verdict:'inconclusive',reason:'目标天马响应未完整成功解码'};
    const links=linkFeedAdExposure(feeds.concat(network.flows.filter(f=>f.method==='POST'&&f.url===wiseUrl))).filter(link=>(!check.ruleId||link.ruleId===check.ruleId)&&(check.adCardType===undefined||link.cardType===String(check.adCardType)));
    if(links.length!==1)return{...base,evidenceIds:feeds.map(f=>f.id),verdict:'blocked',reason:links.length?'本观察窗注入广告不唯一':'未找到本次注入广告的唯一身份'};
    const link=links[0]!;
    const wise=network.flows.filter(f=>f.method==='POST'&&f.url===wiseUrl&&f.startedAt>=(feeds.find(f=>f.id===link.feedFlowId)?.endedAt??''));
    if(!wise.length)return{...base,evidenceIds:[link.feedFlowId],verdict:'blocked',reason:'未观察到展点通道'};
    const evidenceIds=[link.feedFlowId,...wise.map(f=>f.id)];
    if(link.incompleteFlowIds.length)return{...base,evidenceIds,verdict:'inconclusive',reason:'本次广告的 wise 请求未完整采集'};
    const expected=check.expected as Record<string,number>;
    const counts=Object.fromEntries(Object.keys(expected).map(event=>[event,link.events.filter(e=>e.event===event).length]));
    const matchedWise=wise.filter(f=>link.events.some(e=>e.flowId===f.id));
    const actual={slotIndex:link.slotIndex,cardType:link.cardType,creativeId:link.creativeId,marker:link.marker,counts,eventRefs:link.events.filter(e=>Object.hasOwn(expected,e.event)),localAckFlowIds:matchedWise.filter(f=>f.ruleId?.endsWith('_wise_ack')).map(f=>f.id)};
    if(matchedWise.some(f=>f.responseJson===undefined))return{...base,actual,evidenceIds,verdict:'inconclusive',reason:'目标天马展点响应未解码，无法确认业务应答'};
    if(matchedWise.some(f=>!(f.status>=200&&f.status<300)||(f.responseJson as any)?.code!==0))return{...base,actual,evidenceIds,verdict:'failed',reason:'目标天马展点已发送，但业务应答未成功'};
    const passed=Object.entries(expected).every(([event,count])=>counts[event]===count);
    return{...base,actual,evidenceIds,verdict:passed?'passed':'failed',reason:passed?'天马广告身份和展点次数符合预期':'天马广告展点次数不符合冻结预期'};
  }
  const matching=network.flows.filter(f=>check.kind==='mock_hit'?f.ruleId===(check.ruleId??check.target):matchesEndpoint(f.url,check.target)&&(!check.ruleId||f.ruleId===check.ruleId));
  if(network.archiveError||network.droppedFlows||(network.inflight&&!network.observedRequestsComplete)||matching.some(f=>!f.complete||f.truncated||f.error))return{...base,verdict:'inconclusive',evidenceIds:matching.map(f=>f.id),reason:'网络观察窗口不完整、消息解析失败或请求尚未结束'};
  if(check.kind==='mock_hit'){
    const found=network.flows.filter(f=>f.ruleId===(check.ruleId??check.target)&&f.complete&&!f.error);
    if(!found.length)return{...base,actual:0,evidenceIds:[],verdict:'blocked',reason:'必需 Mock 未命中，不能验收对应行为'};
    const passed=check.expected===undefined?true:compare(found.length,check.expected,check.operator);
    return{...base,actual:found.length,evidenceIds:found.map(f=>f.id),verdict:passed?'passed':'failed',reason:passed?'已捕获对应 Mock 的实际命中':'Mock 命中次数与预期不符'};
  }
  if(check.kind==='network_count'){
    const passed=compare(matching.length,check.expected,check.operator);
    return{...base,actual:matching.length,evidenceIds:matching.map(f=>f.id),verdict:passed?'passed':'failed',reason:passed?'观察窗内数量满足预期':'观察窗内数量与预期不同'};
  }
  if(check.kind==='event_count'){
    if(check.direction!=='request'||!check.field)return{...base,verdict:'blocked',reason:'事件检查需要明确请求方向与批次数组路径'};
    if(!matching.length)return{...base,verdict:'blocked',reason:'未观测到事件通道，不能把缺少采集当成零事件'};
    if(matching.some(f=>!f.requestComplete||f.requestError))return{...base,verdict:'inconclusive',evidenceIds:matching.map(f=>f.id),reason:'事件请求未完整解码'};
    const selected:{flowId:string;index:number;event:unknown}[]=[];
    for(const f of matching){
      const batch=getField(f.requestJson,check.field);
      if(!batch.exists||!Array.isArray(batch.value))return{...base,verdict:'inconclusive',evidenceIds:[f.id],reason:'事件批次结构与约定不符'};
      for(const [index,event] of batch.value.entries())if(Object.entries(check.eventFilters??{}).every(([key,expected])=>{const actual=getField(event,key);return actual.exists&&isDeepStrictEqual(actual.value,expected)})&&(check.eventConditions??[]).every(cond=>{const value=getField(event,cond.field);if(cond.op==='exists')return value.exists;if(cond.op==='not_exists')return !value.exists;if(!value.exists)return false;if(cond.op==='not_equals')return !isDeepStrictEqual(value.value,cond.value);if(cond.op==='contains'||cond.op==='not_contains'){const matched=typeof value.value==='string'&&typeof cond.value==='string'&&value.value.includes(cond.value);return cond.op==='contains'?matched:typeof value.value==='string'&&!matched;}if(typeof value.value!=='number'||typeof cond.value!=='number')return false;return cond.op==='gt'?value.value>cond.value:cond.op==='lt'?value.value<cond.value:cond.op==='gte'?value.value>=cond.value:value.value<=cond.value;}))selected.push({flowId:f.id,index,event});
    }
    const asString=(v:unknown)=>typeof v==='boolean'?(v?'True':'False'):String(v);
    const fieldErrors=selected.flatMap(item=>Object.entries(check.eventFields??{}).flatMap(([key,expected])=>{const actual=getField(item.event,key);const equal=actual.exists&&(check.eventFieldMode==='string'?asString(actual.value)===asString(expected):isDeepStrictEqual(actual.value,expected));return equal?[]:[{flowId:item.flowId,index:item.index,field:key,actual:actual.value,expected}]}));
    for(const item of selected)for(const group of check.eventJsonFields??[]){
      const outer=getField(item.event,group.field);let decoded:unknown;
      try{if(typeof outer.value!=='string')throw new Error('not a JSON string');decoded=JSON.parse(outer.value);}catch{fieldErrors.push({flowId:item.flowId,index:item.index,field:group.field,actual:outer.value,expected:'valid JSON string'});continue;}
      for(const [key,expected] of Object.entries(group.values)){const actual=getField(decoded,key);if(!actual.exists||!isDeepStrictEqual(actual.value,expected))fieldErrors.push({flowId:item.flowId,index:item.index,field:group.field+'#'+key,actual:actual.value,expected});}
    }
    const passed=compare(selected.length,check.expected,check.operator)&&!fieldErrors.length;
    return{...base,actual:{count:selected.length,eventRefs:selected.map(e=>({flowId:e.flowId,index:e.index})),fieldErrors},evidenceIds:matching.map(f=>f.id),verdict:passed?'passed':'failed',reason:passed?'本观察窗内事件数量与字段满足预期':'事件数量或字段不符合预期'};
  }
  if(!matching.length)return{...base,verdict:'blocked',reason:'没有匹配的已捕获请求'};
  if(check.direction==='request'&&matching.some(f=>!f.requestComplete||f.requestError))return{...base,verdict:'inconclusive',evidenceIds:matching.map(f=>f.id),reason:'请求消息没有完整采集或解码'};
  if(matching.some(f=>f.decodeError))return{...base,verdict:'inconclusive',evidenceIds:matching.map(f=>f.id),reason:'响应尚未完成结构化解码，需匹配协议描述'};
  const actual=matching.map(f=>({flowId:f.id,...getField(check.direction==='request'?f.requestJson:f.responseJson,check.field)}));
  if(matching.some(f=>f.grpcStatus!==undefined)&&(check.operator==='absent'||actual.some(v=>!v.exists)))return{...base,actual,verdict:'inconclusive',evidenceIds:matching.map(f=>f.id),reason:'PB 缺失字段需要结合 descriptor 的默认值和 presence 判定，不能只靠 JSON 键缺失'};
  const passed=actual.every(v=>check.operator==='absent'?!v.exists:v.exists&&compare(v.value,check.expected,check.operator));
  return{...base,actual,evidenceIds:matching.map(f=>f.id),verdict:passed?'passed':'failed',reason:passed?'字段检查满足预期':'字段缺失或实际值不符合预期'};
}
