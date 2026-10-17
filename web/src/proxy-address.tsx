import React,{useEffect,useState} from 'react';
import {call} from './api';

type Candidate={interface:string;host:string;address:string};
type Addresses={status:'ready'|'ambiguous'|'unavailable';candidates:Candidate[];selected?:Candidate;reason?:string};

export function ProxyAddress({port=8899,scenarios=[]}:{port?:number;scenarios?:any[]}){
  const [service,setService]=useState<any>(),[busy,setBusy]=useState(false),[selected,setSelected]=useState(''),[cursor,setCursor]=useState(''),[evidence,setEvidence]=useState<any>(),[scenario,setScenario]=useState<any>(),[scenarioText,setScenarioText]=useState(''),[scenarioError,setScenarioError]=useState('');
  const [networkInterface,setNetworkInterface]=useState(''),[value,setValue]=useState<Addresses>(),[error,setError]=useState('');
  const listenerPort=(status:any)=>{if(status?.state==='not_configured')return port;const match=typeof status?.proxy==='string'?/:(\d+)$/.exec(status.proxy):undefined;const selected=Number(match?.[1]);if(!Number.isInteger(selected)||selected<1||selected>65535)throw Error('独立代理没有返回可验证的监听端口');return selected;};
  const actualPort=service?.proxy?Number(service.proxy.split(':').at(-1)):port;
  useEffect(()=>{
    let stopped=false,timer:ReturnType<typeof setTimeout>|undefined;
    const refresh=async()=>{
      try{const status=await call('proxy.status'),selectedPort=listenerPort(status),result=await call<Addresses>('network.addresses',{port:selectedPort,interface:networkInterface||undefined});if(!stopped){setValue(result);setService(status);setError('');}}
      catch(error){if(!stopped){setValue(undefined);setError(error instanceof Error?error.message:String(error));}}
      if(!stopped)timer=setTimeout(refresh,5000);
    };
    void refresh();
    return()=>{stopped=true;clearTimeout(timer);};
  },[port,networkInterface]);
  useEffect(()=>{let active=true;if(!selected){setScenario(undefined);setScenarioText('');return;}call<any>('scenario.get',{id:selected}).then(value=>{if(active){setScenario(value);setScenarioText(JSON.stringify(value,null,2));setScenarioError('');}}).catch(e=>{if(active)setScenarioError(e instanceof Error?e.message:String(e));});return()=>{active=false;};},[selected]);
  const refreshEvidence=async()=>{setBusy(true);setError('');try{setEvidence(await call('proxy.evidence',{cursor:cursor||undefined,limit:50}));}catch(e){setError(e instanceof Error?e.message:String(e));}finally{setBusy(false);}};
  const manage=async(operation:string)=>{setBusy(true);setError('');try{if(operation==='start'&&service?.state==='not_configured')await call('proxy.setup',{port,access:'any-client'});const result=await call('proxy.'+operation,operation==='scene'?{scenarioId:selected}:operation==='evidence'?{cursor:cursor||undefined}:{});if(operation==='evidence'){setEvidence(result);setCursor((result as any).evidence?.nextCursor??'');const url=URL.createObjectURL(new Blob([JSON.stringify({exportedAt:new Date().toISOString(),status:service,...result as object},null,2)+'\n'],{type:'application/json'})),link=document.createElement('a');link.href=url;link.download='vilox-proxy-evidence-'+Date.now()+'.json';link.click();setTimeout(()=>URL.revokeObjectURL(url),0);}setService(await call('proxy.status'));}catch(e){setError(e instanceof Error?e.message:String(e));}finally{setBusy(false);}};
  const page=(evidence as any)?.evidence??evidence,flows=Array.isArray(page?.flows)?page.flows:Array.isArray(page?.requests)?page.requests:[];
  const saveScenario=async()=>{setBusy(true);setScenarioError('');try{const value=JSON.parse(scenarioText);const saved=await call<any>('scenario.save',value);setScenario(saved);setScenarioText(JSON.stringify(saved,null,2));}catch(e){setScenarioError(e instanceof Error?e.message:String(e));}finally{setBusy(false);}};
  return <section className="panel form"><div className="panel-title"><h2>手机代理连接地址</h2><span>随电脑网络变化自动刷新</span></div>
    <label>电脑网卡<select value={networkInterface} onChange={event=>{setValue(undefined);setNetworkInterface(event.target.value);}}><option value="">自动识别</option>{[...new Set(value?.candidates.map(candidate=>candidate.interface)??[]),...(networkInterface&&!value?.candidates.some(candidate=>candidate.interface===networkInterface)?[networkInterface]:[])].map(name=><option key={name} value={name}>{name}</option>)}</select></label>
    {error?<p className="error">{error}</p>:value?.selected?<p>代理主机：<strong>{value.selected.host}</strong>　端口：<strong>{actualPort}</strong></p>:<p>{value?.status==='ambiguous'?'存在多张网卡，请选择手机能够访问的网卡。':value?'当前没有可用的局域网地址。':'正在读取电脑地址…'}</p>}
    <p>独立代理：{service?.state??'检查中'}{service?.selection?' · 场景 '+service.selection.id+' · '+service.selection.rules+' 条规则':''}</p>
    {service?.caFingerprint256&&<p>CA 指纹：<code>{service.caFingerprint256}</code> · 控制端：{service.reachable?'可达':'不可达'} · 清理：{service.cleanupConfirmed===false?'待确认':'已确认'}</p>}
    {service?.error&&<p className="error">代理故障：{service.error}</p>}{service?.diagnostic&&<p className="error">控制连接无法确认：{service.diagnostic.message}。请核对原代理进程与日志，保留原归属。</p>}
    {service?.legacy?<p>旧代理需要一次运行包迁移。现有场景、证书和历史证据将保留，完成后可直接管理。</p>:<div className="actions"><button disabled={busy||service?.state==='ready'} onClick={()=>manage('start')}>启动局域网代理</button><button disabled={busy||service?.state!=='ready'} onClick={()=>manage('stop')}>停止代理</button></div>}
    <label>常驻手动 Mock<select value={selected} onChange={e=>setSelected(e.target.value)}><option value="">选择已保存的场景</option>{scenarios.map(s=><option key={s.id} value={s.id}>{s.title??s.name??s.id}</option>)}</select></label><button disabled={busy||!selected||service?.state!=='ready'} onClick={()=>manage('scene')}>应用常驻场景</button>
    <div className="proxy-rule-studio"><div className="proxy-inspector-heading"><strong>Rule Studio</strong><small>{scenario?'编辑已保存场景':'服务在线即可管理保存的 Mock'}</small></div>{scenario?<><textarea value={scenarioText} onChange={e=>setScenarioText(e.target.value)} spellCheck={false}/><div className="actions"><button className="secondary" disabled={busy} onClick={saveScenario}>保存场景</button><button className="secondary" disabled={busy||service?.state!=='ready'} onClick={()=>manage('scene')}>保存后应用</button></div></>:<p className="empty-inline">还没有选择保存的 Mock。可以先导入场景，或从真实 Flow 生成 Draft Rule；编辑器不依赖 Flow 才显示。</p>}{scenarioError&&<p className="error">{scenarioError}</p>}</div>
    <div className="proxy-inspector-heading"><strong>Traffic Inspector</strong><button className="secondary" disabled={busy||service?.state!=='ready'} onClick={refreshEvidence}>刷新流量</button></div>
    {flows.length>0?<div className="proxy-flow-list">{flows.slice(0,50).map((flow:any,index:number)=><article key={flow.id??index}><div><strong>{flow.endpoint??flow.url??flow.id??'未命名流量'}</strong><small>{flow.method??''} · {flow.status??flow.grpcStatus??'状态未知'} · {flow.complete===false?'未完成':'已完成'}</small></div><span>{flow.ruleId?'命中 '+flow.ruleId:flow.error?'错误':'未命中'}</span></article>)}</div>:<p className="empty-inline">点击“刷新流量”读取受 Service owner 保护的分页索引；空列表不等于无流量证明。</p>}
    <button disabled={busy||service?.state!=='ready'} onClick={()=>manage('evidence')}>{cursor?'继续导出下一页索引':'导出流量索引'}</button><small>分页索引不含请求正文，也不代表业务通过。完整运行证据可从对应报告导出；UI 不直接访问 NetworkWorker。</small>
    <small>手机与电脑网络互通即可使用，无需 USB；关闭窗口或聊天不停止常驻代理。目标 App 的代理路由、HTTPS 信任和实际 Mock 命中分别验证。首次使用可在手机 Run 测试 HTTP 连接。</small>
  </section>;
}
