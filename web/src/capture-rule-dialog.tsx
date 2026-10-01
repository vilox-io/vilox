import React, {lazy, Suspense, useEffect, useMemo, useRef, useState} from 'react';
import {exactNumberLiteral, stringifyExactJSON} from '../../src/exact-json';
import type {NetworkFlow} from '../../src/contracts';
const JsonEditor=lazy(()=>import('./json-editor'));

function fields(value:unknown, path='', depth=0):{path:string;value:unknown}[]{
  if(depth>8)return [];
  if(value===null)return [];
  if(typeof value!=='object'||exactNumberLiteral(value)!==undefined)return path?[{path,value}]:[];
  if(Array.isArray(value))return []; // Request array positions are not stable identities.
  return Object.entries(value).slice(0,200).flatMap(([key,child])=>['__proto__','prototype','constructor'].includes(key)?[]:fields(child,path+'/'+key.replaceAll('~','~0').replaceAll('/','~1'),depth+1)).slice(0,200);
}
function lists(value:unknown,path='',depth=0):{collection:string;fields:string[]}[]{
  if(depth>8||!value||typeof value!=='object')return [];
  if(Array.isArray(value)){
    if(!value.length)return [];
    const get=(item:any,p:string)=>p.slice(1).split('/').reduce((v,key)=>v?.[key.replaceAll('~1','/').replaceAll('~0','~')],item);
    return [{collection:path,fields:fields(value[0]).filter(f=>{
      const ids=value.map(item=>get(item,f.path));
      return ids.every(id=>typeof id==='string'||typeof id==='boolean'||(typeof id==='number'&&Number.isSafeInteger(id)))&&new Set(ids.map(id=>JSON.stringify(id))).size===value.length;
    }).map(f=>f.path)}];
  }
  return Object.entries(value).slice(0,200).flatMap(([key,child])=>lists(child,path+'/'+key.replaceAll('~','~0').replaceAll('/','~1'),depth+1)).slice(0,30);
}
export default function CaptureRuleDialog({flow,onClose,onSave}:{flow:NetworkFlow;onClose:()=>void;onSave:(input:{mode:'pb_patch'|'replace';text:string;requestFields:Record<string,unknown>;queryKeys:string[];listIdentities:{collection:string;field:string}[]})=>Promise<void>}){
  const dialog=useRef<HTMLDialogElement>(null),locked=useRef(false);
  const [mode,setMode]=useState<'pb_patch'|'replace'>('pb_patch');
  const [text,setText]=useState(()=>stringifyExactJSON(flow.responseJson,2));
  const [selected,setSelected]=useState<string[]>([]),[queryKeys,setQueryKeys]=useState<string[]>([]);
  const [identities,setIdentities]=useState<Record<string,string>>({});
  const [saving,setSaving]=useState(false),[error,setError]=useState('');
  const candidates=useMemo(()=>fields(flow.requestJson),[flow]);
  const collections=useMemo(()=>lists(flow.responseJson),[flow]);
  const queries=useMemo(()=>{const params=new URL(flow.url).searchParams;return [...new Set(params.keys())].filter(k=>params.getAll(k).length===1&&!['__proto__','prototype','constructor'].includes(k)).map(k=>({key:k,value:params.get(k)!}));},[flow]);
  useEffect(()=>{dialog.current?.showModal();},[]);
  async function save(){
    if(locked.current)return;locked.current=true;setSaving(true);setError('');
    try{await onSave({mode,text,requestFields:Object.fromEntries(candidates.filter(f=>selected.includes(f.path)).map(f=>[f.path,f.value])),queryKeys,listIdentities:Object.entries(identities).filter(([,field])=>field).map(([collection,field])=>({collection,field}))});}
    catch(e){setError(String(e instanceof Error?e.message:e));}
    finally{locked.current=false;setSaving(false);}
  }
  return <dialog ref={dialog} className="lab-capture-dialog" aria-label="从 PB 抓包创建规则" onCancel={e=>{e.preventDefault();if(!saving)onClose();}}>
    <header><h2>从这次请求建立 Mock</h2><p>{new URL(flow.url).hostname}{new URL(flow.url).pathname}</p></header>
    <div className="lab-capture-layout"><aside>
      <label>响应方式<select aria-label="响应方式" value={mode} disabled={saving} onChange={e=>setMode(e.target.value as 'pb_patch'|'replace')}><option value="pb_patch">只修改编辑的字段</option><option value="replace">替换整个响应</option></select></label>
      <p>{mode==='pb_patch'?'以实际返回为基础修改字段，保留未修改的数据。':'整个响应使用下方 JSON；未包含的未知 PB 字段不会保留。'}</p>
      <fieldset disabled={saving}><legend>请求条件</legend><p>{mode==='pb_patch'?'至少选择一个能定位本次业务的字段。':'未选条件时，同接口的全部请求都会匹配。'}</p>
      {candidates.map(f=><label className="lab-capture-field" key={f.path}><input type="checkbox" aria-label={'匹配 '+f.path} checked={selected.includes(f.path)} onChange={e=>setSelected(old=>e.target.checked?[...old,f.path]:old.filter(p=>p!==f.path))}/><span><code>{f.path}</code><small>{stringifyExactJSON(f.value)}</small></span></label>)}
      {!candidates.length&&<p>没有可用的标量请求字段，不能创建带身份条件的字段补丁。</p>}
      {queries.map(q=><label className="lab-capture-field" key={q.key}><input type="checkbox" aria-label={'匹配查询 '+q.key} checked={queryKeys.includes(q.key)} onChange={e=>setQueryKeys(old=>e.target.checked?[...old,q.key]:old.filter(k=>k!==q.key))}/><span><code>查询 · {q.key}</code><small>{q.value}</small></span></label>)}
      </fieldset>
      {mode==='pb_patch'&&collections.length>0&&<fieldset disabled={saving}><legend>卡片身份</legend><p>修改列表中的卡片时选择身份字段，顺序变化后仍定位同一张卡。</p>{collections.map(c=><label key={c.collection}><code>{c.collection}</code><select aria-label={'卡片身份 '+c.collection} value={identities[c.collection]??''} onChange={e=>setIdentities(old=>({...old,[c.collection]:e.target.value}))}><option value="">选择身份字段</option>{c.fields.map(field=><option key={field} value={field}>{field}</option>)}</select>{!c.fields.length&&<p>未找到唯一标量字段，不能安全定位卡片。</p>}</label>)}</fieldset>}
    </aside><section><strong>编辑响应 JSON</strong><Suspense fallback={<p>加载编辑器…</p>}><JsonEditor label="PB 响应 JSON" value={text} onChange={setText} readOnly={saving}/></Suspense></section></div>
    {error&&<p role="alert" className="lab-capture-error">{error}</p>}
    <footer><span>保存为独立规则，不会立即激活。</span><button disabled={saving} onClick={onClose}>取消</button><button className="primary" disabled={saving||(mode==='pb_patch'&&!selected.length)||selected.length>30||queryKeys.length>30} onClick={()=>void save()}>{saving?'保存中…':'保存规则'}</button></footer>
  </dialog>;
}
