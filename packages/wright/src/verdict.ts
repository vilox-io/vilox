import {provesApplicationTree} from '@vilox/device/integration';
import type {TestProfile} from './profile.js';
import {parseExactJSON,exactNumberLiteral} from './exact-json.js';
import {locateObservation,applicationElements,locatorNeedsCompleteTree,TextPatternSchema,matchText} from './locator.js';
import {targetRect} from '@vilox/device/integration';
import { isDeepStrictEqual } from 'node:util';
import type { Check, CheckResult, NetworkObservation, Observation } from './contracts.js';
import { getField } from './scenarios.js';

function treeReason(reason:string,observation:Observation|undefined){
  const details=[observation?.treeError,...(observation?.warnings??[])].filter(Boolean);
  return reason+(details.length?'；'+details.join('；'):'');
}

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
    if(target.startsWith('/')){const wanted=new URL(target,'https://vilox.invalid');return url.pathname===wanted.pathname&&(!wanted.search||url.search===wanted.search);}
    const wanted=new URL(target.includes('://')?target:'https://'+target);
    return url.host===wanted.host&&url.pathname===wanted.pathname&&(!wanted.search||url.search===wanted.search);
  }catch{return false;}
}
export function checkNeedsCompleteTree(check:Check){
  if(check.elementSelector&&locatorNeedsCompleteTree(check.elementSelector)||check.geometry&&locatorNeedsCompleteTree(check.geometry.relativeTo))return true;
  if(check.kind==='ui_locator')return check.locatorProperty==='count'||check.locatorProperty==='present'||check.locatorProperty==='visible'&&check.expected===false;
  return check.kind==='ui_text'&&check.operator==='absent'||check.kind==='ui_element'&&(check.operator==='absent'||!check.elementState&&check.expected===false);
}
export function evaluate(check:Check,observation:Observation|undefined,network:NetworkObservation|undefined):CheckResult {
  const base={checkId:check.id,description:check.description,expected:check.expected,evidenceIds:[] as string[]};
  if(check.kind==='screen_text_present')return{...base,verdict:'inconclusive',reason:'Positive screen text requires a fresh capture and derived OCR evidence through CaseExecutor; native elements cannot establish it'};
  if(check.kind==='profile')return{...base,verdict:'blocked',reason:'Profile check reached Wright Core without its profile evaluator'};
  if(check.kind==='visual')return{...base,verdict:'inconclusive',reason:'需要独立视觉模型或人工证据审核'};
  if(check.kind==='screenshot')return{...base,verdict:'inconclusive',reason:'Screenshot baselines must be resolved by the evidence-owning executor'};
  if(check.kind==='ui_geometry'){
    if(!observation||observation.treeError||!check.elementSelector||!check.geometry)return{...base,verdict:'inconclusive',reason:'几何检查需要可读取的界面与明确的控件关系'};
    if(!provesApplicationTree(observation)&&(locatorNeedsCompleteTree(check.elementSelector)||locatorNeedsCompleteTree(check.geometry.relativeTo)))return{...base,verdict:'inconclusive',reason:'Negative Locator filters require a complete UI scope',evidenceIds:[observation.id]};
    let first,second;try{first=locateObservation(observation,check.elementSelector);second=locateObservation(observation,check.geometry.relativeTo);}catch(error){return{...base,verdict:'inconclusive',reason:String(error),evidenceIds:[observation.id]};}
    if(first.length!==1||second.length!==1||first[0]!.visible!==true||second[0]!.visible!==true)return{...base,evidenceIds:[observation.id],verdict:'inconclusive',reason:'目标或参照控件不唯一，或可见状态未知'};
    const a=first[0]!.bounds,b=second[0]!.bounds,t=check.geometry.tolerancePx;
    if([...a,...b].some(v=>!Number.isFinite(v))||a[2]<=a[0]||a[3]<=a[1]||b[2]<=b[0]||b[3]<=b[1])return{...base,evidenceIds:[observation.id],verdict:'inconclusive',reason:'控件边界无效'};
    const relation=check.geometry.relation;
    const passed=relation==='inside'?a[0]>=b[0]-t&&a[1]>=b[1]-t&&a[2]<=b[2]+t&&a[3]<=b[3]+t:relation==='non_overlap'?a[2]<=b[0]+t||b[2]<=a[0]+t||a[3]<=b[1]+t||b[3]<=a[1]+t:relation==='centered_x'?Math.abs((a[0]+a[2]-b[0]-b[2])/2)<=t:Math.abs((a[1]+a[3]-b[1]-b[3])/2)<=t;
    return{...base,actual:{bounds:a,relativeBounds:b,relation,tolerancePx:t},evidenceIds:[observation.id],verdict:passed?'passed':'failed',reason:passed?'可见控件边界满足指定几何关系':'控件边界不满足指定几何关系'};
  }
  if(check.kind==='ui_locator'){
    if(!observation||observation.treeError||!check.elementSelector||!check.locatorProperty)return{...base,verdict:'inconclusive',reason:treeReason('Locator 检查需要可读取的界面树、Locator 和属性',observation)};
    let matches;try{matches=locateObservation(observation,check.elementSelector);}catch(error){return{...base,verdict:'inconclusive',reason:String(error),evidenceIds:[observation.id]};}
    const property=check.locatorProperty;
    if((property==='present'||property==='count')&&!provesApplicationTree(observation)&&matches.length===0)return{...base,actual:property==='count'?0:false,evidenceIds:[observation.id],verdict:'inconclusive',reason:treeReason('界面树不完整，不能证明 Locator 不存在',observation)};
    if(property==='count'){
      if(!provesApplicationTree(observation)){
        const proven=check.operator==='gte'&&compare(matches.length,check.expected,'gte');
        const contradicted=(check.operator==='equals'||check.operator==='lte')&&typeof check.expected==='number'&&matches.length>check.expected;
        return{...base,actual:matches.length,evidenceIds:[observation.id],verdict:proven?'passed':contradicted?'failed':'inconclusive',reason:treeReason('不完整界面树只证明已观察数量的下界，不能证明精确数量或上界',observation)};
      }
      const passed=check.operator==='absent'?!compare(matches.length,check.expected,'equals'):compare(matches.length,check.expected,check.operator);return{...base,actual:matches.length,evidenceIds:[observation.id],verdict:passed?'passed':'failed',reason:passed?'Locator 数量符合预期':'Locator 数量不符合预期'};
    }
    if(property==='present'){
      const actual=matches.length>0,passed=compare(actual,check.expected,check.operator);return{...base,actual,evidenceIds:[observation.id],verdict:passed?'passed':'failed',reason:passed?'Locator 存在性符合预期':'Locator 存在性不符合预期'};
    }
    if(matches.length===0&&property==='visible'&&check.expected===false){if(!provesApplicationTree(observation))return{...base,actual:false,evidenceIds:[observation.id],verdict:'inconclusive',reason:treeReason('界面树不完整，不能证明 Locator 不可见',observation)};return{...base,actual:false,evidenceIds:[observation.id],verdict:'passed',reason:'完整界面树中没有匹配 Locator'};}
    if(matches.length===0)return{...base,actual:{count:0},evidenceIds:[observation.id],verdict:provesApplicationTree(observation)?'failed':'inconclusive',reason:provesApplicationTree(observation)?'完整界面树中没有匹配 Locator':treeReason('界面树不完整，Locator 目标可能缺失',observation)};
    if(matches.length>1)return{...base,actual:{count:matches.length},evidenceIds:[observation.id],verdict:'inconclusive',reason:'Locator 目标不唯一'};
    const element=matches[0]!,actual=property==='text'||property==='value'?element.text:element[property];
    if(actual===undefined||(property==='text'||property==='value')&&element.textAvailable===false)return{...base,actual,evidenceIds:[observation.id],verdict:'inconclusive',reason:'平台没有提供该 Locator 属性的可验证值'};
    const pattern=TextPatternSchema.safeParse(check.expected),value=property==='visible'?Boolean(targetRect({...element,enabled:true},observation)):actual;
    const matched=pattern.success&&typeof value==='string'?matchText(value,pattern.data):compare(value,check.expected,check.operator==='absent'?'equals':check.operator);
    const passed=check.operator==='absent'?!matched:matched;return{...base,actual:value,evidenceIds:[observation.id],verdict:passed?'passed':'failed',reason:passed?'Locator 属性符合预期':'Locator 属性不符合预期'};
  }
  if(check.kind==='ui_text'||check.kind==='ui_element'||check.kind==='foreground'){
    if(check.kind!=='ui_element'){
      const expected=check.operator==='absent'?check.target:check.expected??check.target;
      if(check.expected!==undefined&&typeof check.expected!=='string'||typeof expected!=='string'||!expected.trim()||!['equals','contains','absent'].includes(check.operator))return{...base,verdict:'blocked',reason:'检查定义有误：文本/前台检查需要非空字符串与文本运算符，不能以布尔值代替文本预期'};
    }
    if(check.kind==='ui_element'&&check.expected!==undefined&&typeof check.expected!=='boolean')return{...base,verdict:'blocked',reason:'检查定义有误：元素存在性或状态预期必须是布尔值'};
    if(!observation)return{...base,verdict:'blocked',reason:'缺少设备观察'};
    if((check.kind==='ui_text'||check.kind==='ui_element')&&observation.treeError)return{...base,evidenceIds:[observation.id],verdict:'inconclusive',reason:treeReason('UI 树采集失败，不能证明文本存在或缺失',observation)};
    const negative=check.operator==='absent'||(check.kind==='ui_element'&&!check.elementState&&check.expected===false);
    if(negative&&!provesApplicationTree(observation))return{...base,evidenceIds:[observation.id],verdict:'inconclusive',reason:treeReason('缺少完整作用域的界面树，不能证明不存在',observation)};
    if(check.kind==='ui_element'){
      if(!check.elementSelector)return{...base,verdict:'blocked',reason:'缺少明确元素身份'};
      let matches;try{matches=locateObservation(observation,check.elementSelector);}catch(e){return{...base,verdict:'inconclusive',reason:String(e),evidenceIds:[observation.id]};}
      if(check.elementState){const value=matches.length===1?matches[0]![check.elementState]:undefined;return{...base,actual:value,evidenceIds:[observation.id],verdict:value===undefined?'inconclusive':compare(value,check.expected,check.operator)?'passed':'failed',reason:value===undefined?'元素不唯一或状态未知':'按指定控件状态检查'};}
      const passed=check.operator==='absent'?matches.length===0:compare(matches.length>0,check.expected??true,check.operator);return{...base,actual:{present:matches.length>0,count:matches.length},evidenceIds:[observation.id],verdict:passed?'passed':'failed',reason:passed?'元素存在性符合预期':'元素存在性不符合预期'};
    }
    const values=check.kind==='foreground'?[observation.appId]:applicationElements(observation).filter(e=>e.visible!==false).flatMap(e=>check.textSource==='text'?[e.text]:check.textSource==='description'?[e.description]:[e.text,e.description]).filter(Boolean);
    const matched=check.operator==='absent'?!values.some(v=>v.includes(check.target)):values.some(v=>compare(v,check.expected??check.target,check.operator));
    if(check.kind==='ui_text'&&!matched&&!provesApplicationTree(observation))return{...base,actual:values,evidenceIds:[observation.id],verdict:'inconclusive',reason:treeReason('不完整界面树不能证明预期文本缺失',observation)};
    if(check.kind==='ui_text'&&check.textSource!=='description'&&(check.operator==='absent'?matched:!matched)&&applicationElements(observation).some(e=>e.visible!==false&&e.textAvailable===false&&!e.password))
      return{...base,actual:values,evidenceIds:[observation.id],verdict:'inconclusive',reason:'部分可见控件的原生文本不可读取，不能据此断言所需文本缺失'};
    return{...base,actual:values,evidenceIds:[observation.id],verdict:matched?'passed':'failed',reason:matched?'当前观察满足检查':'当前观察与预期不一致'};
  }
  if(!network)return{...base,verdict:'blocked',reason:'未接入本次运行的网络采集'};
  const ruleEndpoint=check.kind==='mock_hit'?network.ruleEndpoints?.[check.ruleId??check.target]:undefined;
  const failureHosts=ruleEndpoint?[ruleEndpoint.host]:check.target.startsWith('/')||!check.target||check.kind==='mock_hit'?undefined:(()=>{try{return[new URL(check.target.includes('://')?check.target:'https://'+check.target).host]}catch{return undefined}})();
  const failures=network.interceptionFailures?.filter(f=>{if(!f.host||!failureHosts)return true;try{return failureHosts.includes(new URL('https://'+f.host).host)}catch{return true}})??[];
  const matching=network.flows.filter(f=>check.kind==='mock_hit'?f.ruleId===(check.ruleId??check.target):matchesEndpoint(f.url,check.target)&&(!check.ruleId||f.ruleId===check.ruleId));
  const complete=matching.filter(f=>f.complete&&!f.truncated&&!f.error);
  // Captured complete hits prove a lower bound even when unrelated connections
  // failed or more requests remain in flight. Exact/upper/zero counts still
  // require the full scoped window and all potentially matching requests.
  const lowerBound=(check.kind==='mock_hit'||check.kind==='network_count')&&complete.length>0&&(check.operator==='gte'||check.kind==='mock_hit'&&check.expected===undefined)&&(check.expected===undefined||compare(complete.length,check.expected,check.operator));
  if(lowerBound&&!network.archiveError)return{...base,actual:complete.length,evidenceIds:complete.map(f=>f.id),verdict:'passed',reason:'完整已捕获请求已证明数量下界；不声称观察窗内精确次数'};
  if(check.kind==='event_count'&&check.operator==='gte'&&typeof check.expected==='number'&&check.expected>0&&!network.archiveError){
    const proven=evaluateEvents(check,matching.filter(flow=>flow.requestComplete&&!flow.requestError&&!flow.truncated));
    if(proven.verdict==='passed')return{...proven,reason:'完整已捕获事件及字段已证明数量下界；不声称观察窗内精确次数'};
  }
  if(network.droppedInterceptionFailures||failures.length)return{...base,actual:{interceptionFailures:failures,droppedInterceptionFailures:network.droppedInterceptionFailures},evidenceIds:failures.map(f=>'intercept_'+f.id),verdict:'inconclusive',reason:'相关 TLS 连接在请求解码前失败，不能用缺失流量验收网络事件；请核对证书信任与连接诊断'};
  const pendingRuleMatch=ruleEndpoint&&network.flows.some(f=>!f.complete&&!f.error&&f.method===ruleEndpoint.method&&matchesEndpoint(f.url,'https://'+ruleEndpoint.host+ruleEndpoint.path)&&!f.ruleId);
  const requestEvents=check.kind==='event_count'&&check.direction==='request';
  if(network.archiveError||network.droppedFlows||network.observedRequestsComplete===false||(network.inflight&&network.observedRequestsComplete!==true)||pendingRuleMatch||matching.some(f=>requestEvents?(!f.requestComplete||Boolean(f.requestError)):(!f.complete||f.truncated||Boolean(f.error))))return{...base,verdict:'inconclusive',evidenceIds:matching.map(f=>f.id),reason:'网络观察窗口不完整、消息解析失败或相关请求尚未结束'};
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
  if(check.kind==='event_count')return evaluateEvents(check,matching);
  if(!matching.length)return{...base,verdict:'blocked',reason:'没有匹配的已捕获请求'};
  if(check.direction==='request'&&matching.some(f=>!f.requestComplete||f.requestError))return{...base,verdict:'inconclusive',evidenceIds:matching.map(f=>f.id),reason:'请求消息没有完整采集或解码'};
  if(check.direction==='response'&&matching.some(f=>f.decodeError))return{...base,verdict:'inconclusive',evidenceIds:matching.map(f=>f.id),reason:'响应尚未完成结构化解码，需匹配协议描述'};
  const actual=matching.map(f=>({flowId:f.id,...getField(check.direction==='request'?f.requestJson:f.responseJson,check.field)}));
  if(matching.some(f=>f.grpcStatus!==undefined)&&(check.operator==='absent'||actual.some(v=>!v.exists)))return{...base,actual,verdict:'inconclusive',evidenceIds:matching.map(f=>f.id),reason:'PB 缺失字段需要结合 descriptor 的默认值和 presence 判定，不能只靠 JSON 键缺失'};
  const passed=actual.every(v=>check.operator==='absent'?!v.exists:v.exists&&compare(v.value,check.expected,check.operator));
  return{...base,actual,evidenceIds:matching.map(f=>f.id),verdict:passed?'passed':'failed',reason:passed?'字段检查满足预期':'字段缺失或实际值不符合预期'};
}

export class VerdictEngine {
  constructor(private readonly profile: TestProfile) {}
  needsNetwork(check: Check) { return this.profile.needsNetwork(check); }
  evaluate(check: Check, observation: Observation | undefined, network: NetworkObservation | undefined): CheckResult {
    return this.profile.evaluate(check, observation, network) ?? evaluate(check, observation, network);
  }
}

/** Positive events can prove a lower bound without waiting for unrelated responses. */
function evaluateEvents(check:Check,matching:NetworkObservation['flows']):CheckResult {
  const base={checkId:check.id,description:check.description,expected:check.expected,evidenceIds:[] as string[]};
  if(check.direction!=='request'||!check.field)return{...base,verdict:'blocked',reason:'事件检查需要明确请求方向与批次数组路径'};
  if(!matching.length)return{...base,verdict:'blocked',reason:'未观测到事件通道，不能把缺少采集当成零事件'};
  if(matching.some(f=>!f.requestComplete||f.requestError))return{...base,verdict:'inconclusive',evidenceIds:matching.map(f=>f.id),reason:'事件请求未完整解码'};
  const selected:{flowId:string;index:number;event:unknown}[]=[];
  for(const f of matching){
    const batch=getField(f.requestJson,check.field);
    if(!batch.exists||!Array.isArray(batch.value))return{...base,verdict:'inconclusive',evidenceIds:[f.id],reason:'事件批次结构与约定不符'};
    for(const [index,event] of batch.value.entries())if(Object.entries(check.eventFilters??{}).every(([key,expected])=>{const actual=getField(event,key);return actual.exists&&isDeepStrictEqual(actual.value,expected)})&&(check.eventConditions??[]).every(cond=>{const value=getField(event,cond.field);if(cond.op==='exists')return value.exists;if(cond.op==='not_exists')return !value.exists;if(!value.exists)return false;if(cond.op==='not_equals')return !isDeepStrictEqual(value.value,cond.value);if(cond.op==='contains'||cond.op==='not_contains'){const matched=typeof value.value==='string'&&typeof cond.value==='string'&&value.value.includes(cond.value);return cond.op==='contains'?matched:typeof value.value==='string'&&!matched;}if(typeof value.value!=='number'||typeof cond.value!=='number')return false;return cond.op==='gt'?value.value>cond.value:cond.op==='lt'?value.value<cond.value:cond.op==='gte'?value.value>=cond.value:value.value<=cond.value;}))selected.push({flowId:f.id,index,event});
  }
  const asString=(v:unknown):string|undefined=>{const exact=exactNumberLiteral(v);if(exact!==undefined)return exact;if(v===null)return'None';return typeof v==='boolean'?(v?'True':'False'):typeof v==='string'||typeof v==='number'?String(v):undefined;};
  let unsupportedStringField=false;
  const fieldErrors=selected.flatMap(item=>Object.entries(check.eventFields??{}).flatMap(([key,expected])=>{const actual=getField(item.event,key);const actualString=check.eventFieldMode==='string'?asString(actual.value):undefined,expectedString=check.eventFieldMode==='string'?asString(expected):undefined;if(actual.exists&&check.eventFieldMode==='string'&&(actualString===undefined||expectedString===undefined))unsupportedStringField=true;const equal=actual.exists&&(check.eventFieldMode==='string'?actualString!==undefined&&expectedString!==undefined&&actualString===expectedString:isDeepStrictEqual(actual.value,expected));return equal?[]:[{flowId:item.flowId,index:item.index,field:key,actual:actual.value,expected}]}));
  for(const item of selected)for(const group of check.eventJsonFields??[]){
    const outer=getField(item.event,group.field);let decoded:unknown;
    try{if(typeof outer.value!=='string')throw new Error('not a JSON string');decoded=parseExactJSON(outer.value);}catch{fieldErrors.push({flowId:item.flowId,index:item.index,field:group.field,actual:outer.value,expected:'valid JSON string'});continue;}
    for(const [key,expected] of Object.entries(group.values)){const actual=getField(decoded,key);if(!actual.exists||!isDeepStrictEqual(actual.value,expected))fieldErrors.push({flowId:item.flowId,index:item.index,field:group.field+'#'+key,actual:actual.value,expected});}
  }
  if(unsupportedStringField)return{...base,actual:{count:selected.length,fieldErrors},evidenceIds:matching.map(f=>f.id),verdict:'inconclusive',reason:'字符串字段比较遇到复合对象，需要明确 JSON 字段比较契约'};
  const passed=compare(selected.length,check.expected,check.operator)&&!fieldErrors.length;
  return{...base,actual:{count:selected.length,eventRefs:selected.map(e=>({flowId:e.flowId,index:e.index})),fieldErrors},evidenceIds:matching.map(f=>f.id),verdict:passed?'passed':'failed',reason:passed?'本观察窗内事件数量与字段满足预期':'事件数量或字段不符合预期'};
}
