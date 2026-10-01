import React, {useEffect,useRef,useState} from 'react';
import {WebViewAction,WebViewTargets,WebViewInspection,WebViewMutation,type WebViewResultFor} from '@vela/device/protocol';
import {api,ApiError} from './api';

type Targets=WebViewResultFor<{type:'list'}>;
type Inspection=WebViewResultFor<{type:'inspect';targetId:string}>;
interface Props {runId?:string;platform?:string;manual:boolean;disabled:boolean;events:{type:string;data?:any}[];}

export default function WebViewPanel({runId,platform,manual,disabled,events}:Props){
 const [targets,setTargets]=useState<Targets>(),[targetId,setTargetId]=useState(''),[inspection,setInspection]=useState<Inspection>();
 const [rootText,setRootText]=useState(''),[selector,setSelector]=useState(''),[expectedUrl,setExpectedUrl]=useState(''),[text,setText]=useState('');
 const [busy,setBusy]=useState(false),[error,setError]=useState(''),[message,setMessage]=useState(''),[uncertain,setUncertain]=useState(false);
 const mounted=useRef(true),inFlight=useRef(false);
 useEffect(()=>{mounted.current=true;return()=>{mounted.current=false;};},[]);
 let needsRecovery=uncertain;
 for(const event of events){
  if(event.type==='recovery_observed')needsRecovery=uncertain;
  else if(['action_error','post_action_observation_error','recovery_started','recovery_failed'].includes(event.type)||(event.type==='webview_error'&&event.data?.dispatched==='unknown'))needsRecovery=true;
 }
 const available=platform==='android'&&!!runId&&manual,blocked=!available||disabled||busy;
 const roots=()=>rootText.trim()?JSON.parse(rootText):undefined;
 async function perform(type:'list'|'inspect'|'click'|'fill'|'recover'){
  if(blocked||inFlight.current)return;
  const mutation=type==='click'||type==='fill';
  if(mutation&&(needsRecovery||!inspection))return;
  let action:WebViewAction|undefined;
  try{if(type!=='recover')action=WebViewAction.parse(type==='list'?{type}:{type,targetId,rootPath:roots(),...(mutation?{selector,expectedUrl,...(type==='fill'?{text}:{})}:{})});}
  catch(e){setError('请核对页面、定位条件与根路径：'+(e as Error).message);return;}
  inFlight.current=true;setBusy(true);setError('');setMessage('');
  if(type==='list'||type==='inspect'||type==='recover')setInspection(undefined);
  try{
   const value=await api(type==='recover'?'session.recover':'session.webview',{runId,...(action?{action}:{})});
   if(!mounted.current)return;
   if(type==='recover'){
    if(value.needsPostconditionCheck!==true)throw Error('恢复取证未得到确认');
    setUncertain(false);setTargets(undefined);setTargetId('');setInspection(undefined);setExpectedUrl('');
    setMessage('连接已恢复，没有重放动作。重新读取页面，核对上次结果后再操作。');
   }else if(type==='list'){
    const result=WebViewTargets.parse(value);setTargets(result);setInspection(undefined);
    if(!result.targets.some(target=>target.id===targetId)){setTargetId('');setExpectedUrl('');}
   }else if(type==='inspect'){
    const result=WebViewInspection.parse(value);setInspection(result);setExpectedUrl(result.url);
    setMessage('已读取当前页面；节点清单不代表整个页面的全部内容。');
   }else{
    const result=WebViewMutation.parse(value);
    if(type==='fill'&&result.value!==text)throw Error('当前填写值未得到确认');
    setInspection(undefined);
    setMessage(type==='fill'?'填写值已确认，请读取页面核对后续状态。':'点击已派发，请读取页面核对业务结果。');
   }
  }catch(e){
   if(mounted.current){setError((e as Error).message);if(mutation||type==='recover'){if(!(e instanceof ApiError&&e.rejectedBeforeDispatch))setUncertain(true);setInspection(undefined);}}
  }finally{inFlight.current=false;if(mounted.current)setBusy(false);}
 }
 return <details className="lab-webview" aria-label="WebView 操作"><summary>WebView 页面</summary>
  {platform!=='android'?<p>当前平台尚无 WebView 操作通道。</p>:!available?<p>在手动现场中读取当前 App 的可调试 WebView。</p>:<>
   <button disabled={blocked} onClick={()=>void perform('list')}>读取 WebView 页面</button>
   {targets&&<><label>选择页面<select aria-label="选择 WebView 页面" disabled={blocked} value={targetId} onChange={e=>{setTargetId(e.target.value);setInspection(undefined);setExpectedUrl('');setError('');setMessage('');}}><option value="">请选择页面</option>{targets.targets.map(target=><option key={target.id} value={target.id}>{target.title||target.url}</option>)}</select></label>{!targets.targets.length&&<p role="status">{targets.reason??'当前 App 没有可调试 WebView。'}</p>}</>}
   <details><summary>子页面或 Shadow 根</summary><label>根路径 JSON<textarea aria-label="WebView 根路径" disabled={blocked} value={rootText} onChange={e=>{setRootText(e.target.value);setInspection(undefined);setExpectedUrl('');}} placeholder={'[{"kind":"shadow","selector":"#host"}]'}/></label><small>留空读取主页面；iframe 需明确 selector 和 expectedUrl。</small></details>
   <button disabled={blocked||!targetId} onClick={()=>void perform('inspect')}>读取 WebView 节点</button>
   {inspection&&<div className="lab-webview-nodes"><p>{inspection.title||'当前页面'} · {inspection.elements.length}/{inspection.totalElements} 节点{!inspection.complete?' · 清单已截断':''}</p><small>{inspection.scope==='main-document'?'主页面':'所选根'} · {inspection.contextUrl}</small>{inspection.elements.map((element,index)=><div key={index}><strong>{element.tag}{element.id?' #'+element.id:''}</strong><span>{element.text}</span>{element.value!==undefined&&<code>{element.value}</code>}<small>{element.visible?'可见':'不可见'} · {element.enabled?'启用':'禁用'}{element.readOnly?' · 只读':''}{element.focused?' · 已聚焦':''}</small>{element.id&&<button disabled={blocked} onClick={()=>setSelector('#'+CSS.escape(element.id))}>使用此 ID</button>}</div>)}</div>}
   <label>预期页面 URL<input aria-label="WebView 预期 URL" disabled={blocked} value={expectedUrl} onChange={e=>setExpectedUrl(e.target.value)}/></label>
   <label>CSS 定位条件<input aria-label="WebView CSS 定位条件" disabled={blocked} value={selector} onChange={e=>setSelector(e.target.value)}/></label>
   <label>填写内容<textarea aria-label="WebView 填写内容" disabled={blocked} value={text} onChange={e=>setText(e.target.value)}/></label>
   <div className="lab-webview-actions"><button disabled={blocked||needsRecovery||!inspection||!selector||!expectedUrl} onClick={()=>void perform('click')}>点击 WebView 元素</button><button disabled={blocked||needsRecovery||!inspection||!selector||!expectedUrl} onClick={()=>void perform('fill')}>填写 WebView 元素</button></div>
   {needsRecovery&&<p role="status">操作结果尚未核对，继续修改已阻断。恢复连接不会重放动作。</p>}
   <button disabled={blocked} onClick={()=>void perform('recover')}>恢复连接并取证</button>
   <small>填写空内容会清空文本。页面变化、遮挡或定位不唯一会拒绝操作；操作完成不等于业务检查通过。</small>
  </>}
  {busy&&<p role="status">正在处理 WebView 操作…</p>}{error&&<p className="error" role="alert">{error}</p>}{message&&<p role="status">{message}</p>}
 </details>;
}
