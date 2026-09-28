import {parseExactJSON} from './exact-json.js';
import { z } from 'zod';
import { RuleSchema } from './contracts.js';

/** Raw response JSON remains raw; it never invents an endpoint or expected UI. */
export function parseMockJson(text:string){
  if(Buffer.byteLength(text)>30*1024*1024)throw new Error('Mock JSON 超过 30 MB');
  let value:any;try{value=parseExactJSON(text,false);}catch{throw new Error('Mock 文件不是有效 JSON');}
  const looksLikeRule=(v:any)=>v&&typeof v==='object'&&!Array.isArray(v)&&typeof v.host==='string'&&typeof v.path==='string'&&Object.hasOwn(v,'body');
  let rules:any[]|undefined;
  if(looksLikeRule(value))rules=[value];
  else if(Array.isArray(value)&&value.length&&value.every(looksLikeRule))rules=value;
  else if(value&&typeof value==='object'&&!Array.isArray(value)&&Array.isArray(value.rules)&&value.rules.length>0&&value.rules.every(looksLikeRule)){
    const bundle=z.object({rules:z.array(z.unknown()).min(1)}).strict().safeParse(value);
    if(!bundle.success)throw new Error('规则包含无法识别的字段，请提供 rules 数组或原始响应 JSON');
    rules=bundle.data.rules;
  }
  if(!rules)return{kind:'body' as const,body:value};
  const parsed=rules.map((r,i)=>RuleSchema.strict().parse({id:`imported_${i+1}`,...r}));
  if(new Set(parsed.map(r=>r.id)).size!==parsed.length)throw new Error('Mock 规则 ID 重复');
  return{kind:'rules' as const,rules:parsed};
}
