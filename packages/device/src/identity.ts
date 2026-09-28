import {createHash,randomUUID} from 'node:crypto';

export const bytesHash=(value:Uint8Array)=>createHash('sha256').update(value).digest('hex');
export const id=(prefix:string)=>`${prefix}_${randomUUID().replaceAll('-','').slice(0,16)}`;

export function stableJson(value:unknown):string {
  if(value===null||typeof value!=='object')return JSON.stringify(value);
  if(Array.isArray(value))return '['+value.map(v=>stableJson(v)).join(',')+']';
  return '{'+Object.entries(value).filter(([,v])=>v!==undefined).sort(([a],[b])=>a<b?-1:a>b?1:0).map(([k,v])=>JSON.stringify(k)+':'+stableJson(v)).join(',')+'}';
}
