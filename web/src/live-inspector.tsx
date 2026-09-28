import React,{useEffect,useMemo,useState} from 'react';
import {token} from './api';
import {selectElements,suggestSelector} from '../../src/device-kit/locator.js';
import type {Element,Observation} from '../../src/device-kit/contracts.js';
import './live-inspector.css';

type Props={
 project:any;devices:any[];deviceId:string;session:any;otherSession:boolean;busy:boolean;captureNetwork:boolean;
 onDevice:(id:string)=>void;onDiscover:()=>void;onStart:()=>void;onAct:(action:any)=>void;onObserve:()=>void;onFinish:()=>void;
 onCaptureNetwork:(value:boolean)=>void;onNewTest:()=>void;onInstallHelper:()=>void;
};

function Screenshot({path,onPoint,highlight,observation}:{path?:string;onPoint:(x:number,y:number)=>void;highlight?:Element;observation:Observation}){
 const [url,setUrl]=useState('');
 useEffect(()=>{if(!path){setUrl('');return;}let live=true,object='';fetch('/artifact/'+path,{headers:{Authorization:'Bearer '+token}}).then(r=>{if(!r.ok)throw Error('截图不可用');return r.blob()}).then(b=>{object=URL.createObjectURL(b);if(live)setUrl(object)}).catch(()=>{if(live)setUrl('')});return()=>{live=false;if(object)URL.revokeObjectURL(object)}},[path]);
 if(!url)return <div className="li-no-image">本次只有控件树；刷新画面可采集截图。</div>;
 return <div className="li-screen" onClick={event=>{const rect=event.currentTarget.getBoundingClientRect();onPoint((event.clientX-rect.left)/rect.width*observation.width,(event.clientY-rect.top)/rect.height*observation.height)}}><img src={url} alt="当前设备观察截图"/>{highlight&&<span className="li-highlight" style={{left:highlight.bounds[0]/observation.width*100+'%',top:highlight.bounds[1]/observation.height*100+'%',width:(highlight.bounds[2]-highlight.bounds[0])/observation.width*100+'%',height:(highlight.bounds[3]-highlight.bounds[1])/observation.height*100+'%'}}/>}</div>;
}

function identity(element:Element){return element.text||element.description||element.resourceId||element.role||element.className;}
function probe(element:Element,kind:string,expected:string){
 if(kind==='visible')return element.visible===undefined?'状态未知':element.visible?'符合当前快照':'当前快照不符合';
 if(kind==='enabled')return element.enabled===undefined?'状态未知':element.enabled?'符合当前快照':'当前快照不符合';
 if(kind==='text')return element.text===expected?'符合当前快照':'当前快照不符合';
 return '状态未知';
}

export default function LiveInspector(p:Props){
 const observation:Observation|undefined=p.session?.observation;
 const [selectedId,setSelectedId]=useState(''),[query,setQuery]=useState(''),[appOnly,setAppOnly]=useState(true),[fillText,setFillText]=useState(''),[expected,setExpected]=useState(''),[checkKind,setCheckKind]=useState('visible'),[probeResult,setProbeResult]=useState(''),[autoRefresh,setAutoRefresh]=useState(false),[autoCount,setAutoCount]=useState(0);
 useEffect(()=>{setSelectedId('');setProbeResult('')},[observation?.id]);
 useEffect(()=>{setAutoRefresh(false);setAutoCount(0)},[p.session?.run?.id]);
 useEffect(()=>{if(!autoRefresh||!observation||p.busy)return;const timer=setTimeout(()=>{if(autoCount>=12){setAutoRefresh(false);return;}setAutoCount(n=>n+1);p.onObserve()},2500);return()=>clearTimeout(timer)},[autoRefresh,autoCount,observation?.id,p.busy]);
 const elements:Element[]=observation?.elements??[];
 const selected=elements.find(e=>e.id===selectedId);
 const visible=elements.filter(e=>(!appOnly||!e.packageName||e.packageName===observation?.appId)&&[e.text,e.description,e.resourceId,e.className,e.role].some(s=>s?.toLowerCase().includes(query.toLowerCase())));
 const selector=useMemo(()=>selected?suggestSelector(selected,elements):undefined,[selected,observation?.id]);
 const unique=selector?selectElements(elements,selector).length===1:false;
 const canAct=!!selected&&unique&&selected.visible!==false&&selected.enabled===true&&!p.busy;
 const runnableDevices=p.devices.filter(d=>d.platform===p.project?.platform);
 const select=(id:string)=>{setSelectedId(id);setProbeResult('')};
 const pickPoint=(x:number,y:number)=>{const matches=visible.filter(e=>e.bounds[0]<=x&&x<=e.bounds[2]&&e.bounds[1]<=y&&y<=e.bounds[3]);matches.sort((a,b)=>(a.bounds[2]-a.bounds[0])*(a.bounds[3]-a.bounds[1])-(b.bounds[2]-b.bounds[0])*(b.bounds[3]-b.bounds[1]));select(matches[0]?.id??'')};
 const runAction=(type:string)=>{if(!selected||!observation||!canAct)return;p.onAct({type,observationId:observation.id,elementId:selected.id,...(type==='fill'?{text:fillText}:{}),...(type==='long_press'?{durationMs:700}:{})})};
 return <div className="li-root">
  <header className="li-heading"><div><span className="li-eyebrow">LIVE DEVICE INSPECTOR</span><h1>实时检查器</h1><p>取树定位、查看画面、试操作与临时断言都在同一个会话中。每次设备动作留在运行证据里。</p></div><button className="secondary" onClick={p.onNewTest}>转到自然语言测试 →</button></header>
  <div className="li-toolbar"><label>设备<select aria-label="检查器设备" value={runnableDevices.some(d=>d.id===p.deviceId)?p.deviceId:''} disabled={!!p.session} onChange={e=>p.onDevice(e.target.value)}><option value="">选择设备</option>{runnableDevices.map(d=><option key={d.id} value={d.id} disabled={d.status!=='device'}>{d.name} · {d.kind==='physical'?'真机':'模拟器'}</option>)}</select></label><span className="li-device-state">{p.session?<><i className="online"/>会话进行中 · {p.session.run.device?.name}</>:<><i/>等待连接 · {p.project?.name??'尚未选择 App'}</>}</span><button className="secondary" disabled={!!p.busy} onClick={p.onDiscover}>刷新设备</button>{p.session?<button className="secondary" disabled={!!p.busy} onClick={p.onFinish}>结束并保存观察</button>:<button className="primary" disabled={!!p.busy||!p.project||!runnableDevices.some(d=>d.id===p.deviceId&&d.status==='device')||p.otherSession} onClick={p.onStart}>打开 App · 开始检查</button>}</div>
  {!p.session?<div className="li-setup"><div className="li-setup-main"><strong>连接后即可检查真实页面</strong><p>左侧显示设备截图，右侧列出可访问性控件。选中控件后才会出现操作入口；截图选点本身不会点击手机。</p>{p.otherSession&&<p className="li-warning">当前 App 另有未结束的手动会话，请回到原设备继续。</p>}</div><div className="li-setup-options"><label><input type="checkbox" checked={p.captureNetwork} disabled={p.project?.platform==='ios'} onChange={e=>p.onCaptureNetwork(e.target.checked)}/> 本次采集网络请求，结束后恢复代理</label>{p.project?.platform==='android'&&<button className="secondary" disabled={!!p.busy||!p.deviceId} onClick={p.onInstallHelper}>安装或检查 Android 助手</button>}<small>{p.project?.platform==='ios'?'iOS 模拟器目前只支持界面操作，代理与 Mock 尚未接通。':'网络采集需要设备信任 MTest 证书；启动会话不代表已经抓到业务请求。'}</small></div></div>:<>
   <div className="li-meta"><span>观察 {new Date(observation!.at).toLocaleTimeString()} · {observation!.appId}</span><span>{observation!.width}×{observation!.height} · {elements.length} 个控件 · 树{observation!.treeComplete?'完整':'范围未确认'}</span><div><button className="secondary" disabled={!!p.busy} onClick={p.onObserve}>刷新画面与树</button><label><input type="checkbox" checked={autoRefresh} onChange={e=>{setAutoCount(0);setAutoRefresh(e.target.checked)}}/> 自动刷新</label></div></div>
   <div className="li-columns"><section className="li-visual"><div className="li-pane-title"><strong>设备画面</strong><small>点画面仅选择控件</small></div><div className="li-visual-body"><Screenshot path={observation!.screenshot} observation={observation!} highlight={selected} onPoint={pickPoint}/></div><p>截图和控件树可能不是同一瞬间；动态内容需要刷新后重新核对。自动刷新最多记录 12 次观察。</p></section>
   <section className="li-tree"><div className="li-pane-title"><strong>控件树</strong><small>{visible.length}/{elements.length}</small></div><div className="li-filter"><input aria-label="查找控件" value={query} onChange={e=>setQuery(e.target.value)} placeholder="搜索文案、ID、类型"/><label><input type="checkbox" checked={appOnly} onChange={e=>setAppOnly(e.target.checked)}/> 当前 App 与未标明来源</label></div><div className="li-elements">{visible.map(e=><button key={e.id} className={e.id===selectedId?'selected':''} onClick={()=>select(e.id)}><strong>{identity(e)}</strong><small>{e.className} · {e.enabled===false?'禁用':e.enabled===true?'启用':'状态未知'}{e.visible===false?' · 不可见':''}</small></button>)}{!visible.length&&<p>当前筛选条件下没有控件；先核对采集范围与搜索词。</p>}</div></section>
   <section className="li-inspect"><div className="li-pane-title"><strong>定位与操作</strong><small>{selected?'已选控件':'等待选择'}</small></div>{selected?<div className="li-inspect-content"><strong className="li-target-name">{identity(selected)}</strong><p>{selected.resourceId||selected.className} · {selected.bounds.join(', ')}</p><div className={'li-locator-state '+(unique?'ready':'blocked')}>{unique?'唯一定位已确认':'无法构造唯一定位；请缩小卡片范围或重新观察'}</div>{selector&&<pre>{JSON.stringify(selector,null,2)}</pre>}<div className="li-actions"><button disabled={!canAct} onClick={()=>runAction('tap')}>点击</button><button disabled={!canAct} onClick={()=>runAction('double_tap')}>双击</button><button disabled={!canAct} onClick={()=>runAction('long_press')}>长按</button></div><label>填写文本<input aria-label="填写控件文本" value={fillText} onChange={e=>setFillText(e.target.value)} placeholder="输入后明确执行"/></label><button className="li-fill" disabled={!canAct||!fillText||!(selected.editable||/EditText|TextField|SearchField/.test(selected.className))} onClick={()=>runAction('fill')}>清空、填写并回读</button><div className="li-probe"><strong>快照试断言</strong><p>只检查当前观察，不计入冻结用例验收。</p><select aria-label="临时断言类型" value={checkKind} onChange={e=>setCheckKind(e.target.value)}><option value="visible">当前可见</option><option value="enabled">当前可操作</option><option value="text">文案等于</option></select>{checkKind==='text'&&<input aria-label="预期文案" value={expected} onChange={e=>setExpected(e.target.value)} placeholder="预期文案"/>}<button disabled={!unique||checkKind==='text'&&!expected} onClick={()=>setProbeResult(probe(selected,checkKind,expected))}>检查当前快照</button>{probeResult&&<p role="status">{probeResult} · 观察 {observation!.id.slice(0,8)}</p>}</div></div>:<div className="li-inspect-empty">选中控件后查看唯一定位器、状态与可用动作。这里不会自动选择第一个重复目标。</div>}</section></div>
   <div className="li-bottom"><button disabled={!!p.busy} onClick={()=>p.onAct({type:'back',observationId:observation!.id})}>返回</button><button disabled={!!p.busy} onClick={()=>p.onAct({type:'swipe',observationId:observation!.id,fromX:.5,fromY:.75,toX:.5,toY:.3,durationMs:450})}>向上滑动</button><span>动作由 MTest 服务端再次校验目标与现场；结果不确定时会要求恢复连接。</span></div>
  </>}
 </div>;
}
