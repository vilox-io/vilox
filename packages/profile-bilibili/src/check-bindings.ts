import type {Check,Scenario} from '@vilox/wright';
import {matchesEndpoint} from '@vilox/wright';
import {getField} from '@vilox/wright';
import {parseExactJSON,exactNumberLiteral} from '@vilox/wright';

/** Bind declared input references, never expected values, against the frozen scene. */
export function bindChecks(checks:Check[],scenario?:Scenario):Check[]{
 return checks.map(original=>{
  const check=structuredClone(original);
  for(const ref of check.fieldRefs??[]){
   if(!scenario)throw Error('事件身份需要本次输入数据');
   const rules=scenario.rules.filter(r=>r.enabled!==false&&r.required&&r.mode!=='event_ack'&&(r.id===ref.fromRule||matchesEndpoint('https://'+r.host+r.path,ref.fromRule)));
   if(rules.length!==1)throw Error('无法唯一定位输入规则：'+ref.fromRule);
   const rule=rules[0]!;
   if(['pb_patch','json_patch'].includes(rule.mode??'')){
    const controlled=rule.patches.some(p=>['add','replace','inject_feed_item','inject_story_item'].includes(p.op)&&(ref.inputField===p.path||ref.inputField.startsWith(p.path+'/'))&&!(p.op==='inject_feed_item'&&ref.inputField===p.path+'/idx'));
    if(!controlled)throw Error('这个字段仍由实时上游提供，不能把历史基准值绑定成当前输入：'+ref.inputField);
   }
   let found=getField(rules[0]!.body,ref.inputField);
   if(ref.jsonField!==undefined){if(typeof found.value!=='string')throw Error('输入字段不是 JSON 文本');found=getField(parseExactJSON(found.value,false),ref.jsonField);}
   if(!found.exists||found.value===null||typeof found.value==='object'&&exactNumberLiteral(found.value)===undefined)throw Error('事件身份需要明确的输入标量：'+ref.inputField);
   const fields=check[ref.into]??{};
   if(Object.hasOwn(fields,ref.field))throw Error('输入引用不能覆盖已有的固定字段预期：'+ref.field);
   fields[ref.field]=ref.asString?(exactNumberLiteral(found.value)??String(found.value)):found.value;check[ref.into]=fields;
  }
  delete check.fieldRefs;
  if(!check.ruleRef)return check;
  if(check.ruleId)throw Error('检查同时声明了具体规则和场景引用');
  if(!scenario)throw Error('检查需要本次场景数据：'+check.description);
  const target=check.profileCheck==='bilibili.feed_ad_exposure'?'app.bilibili.com/x/v2/feed/index':check.target;
  const rules=scenario.rules.filter(r=>r.enabled!==false&&r.required&&r.mode!=='event_ack'&&(!target||matchesEndpoint('https://'+r.host+r.path,target)));
  if(rules.length!==1)throw Error('本次场景无法唯一绑定检查：'+check.description);
  const {ruleRef,...frozen}=check;return{...structuredClone(frozen),ruleId:rules[0]!.id};
 });
}
