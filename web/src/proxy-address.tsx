import React,{useEffect,useState} from 'react';
import {call} from './api';

type Candidate={interface:string;host:string;address:string};
type Addresses={status:'ready'|'ambiguous'|'unavailable';candidates:Candidate[];selected?:Candidate;reason?:string};

export function ProxyAddress({port=8899,scenarios=[]}:{port?:number;scenarios?:any[]}){
  const [service,setService]=useState<any>(),[busy,setBusy]=useState(false),[selected,setSelected]=useState(''),[cursor,setCursor]=useState('');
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
  const manage=async(operation:string)=>{setBusy(true);setError('');try{if(operation==='start'&&service?.state==='not_configured')await call('proxy.setup',{port,access:'any-client'});const result=await call('proxy.'+operation,operation==='scene'?{scenarioId:selected}:operation==='evidence'?{cursor:cursor||undefined}:{});if(operation==='evidence'){setCursor((result as any).evidence?.nextCursor??'');const url=URL.createObjectURL(new Blob([JSON.stringify({exportedAt:new Date().toISOString(),status:service,...result as object},null,2)+'\n'],{type:'application/json'})),link=document.createElement('a');link.href=url;link.download='vilox-proxy-evidence-'+Date.now()+'.json';link.click();setTimeout(()=>URL.revokeObjectURL(url),0);}setService(await call('proxy.status'));}catch(e){setError(e instanceof Error?e.message:String(e));}finally{setBusy(false);}};
  return <section className="panel form"><div className="panel-title"><h2>手机代理连接地址</h2><span>随电脑网络变化自动刷新</span></div>
    <label>电脑网卡<select value={networkInterface} onChange={event=>{setValue(undefined);setNetworkInterface(event.target.value);}}><option value="">自动识别</option>{[...new Set(value?.candidates.map(candidate=>candidate.interface)??[]),...(networkInterface&&!value?.candidates.some(candidate=>candidate.interface===networkInterface)?[networkInterface]:[])].map(name=><option key={name} value={name}>{name}</option>)}</select></label>
    {error?<p className="error">{error}</p>:value?.selected?<p>代理主机：<strong>{value.selected.host}</strong>　端口：<strong>{actualPort}</strong></p>:<p>{value?.status==='ambiguous'?'存在多张网卡，请选择手机能够访问的网卡。':value?'当前没有可用的局域网地址。':'正在读取电脑地址…'}</p>}
    <p>独立代理：{service?.state??'检查中'}{service?.selection?' · 场景 '+service.selection.id+' · '+service.selection.rules+' 条规则':''}</p>
    {service?.error&&<p className="error">代理故障：{service.error}</p>}{service?.diagnostic&&<p className="error">控制连接无法确认：{service.diagnostic.message}。请核对原代理进程与日志，保留原归属。</p>}
    {service?.legacy?<p>旧代理需要一次运行包迁移。现有场景、证书和历史证据将保留，完成后可直接管理。</p>:<div className="actions"><button disabled={busy||service?.state==='ready'} onClick={()=>manage('start')}>启动局域网代理</button><button disabled={busy||service?.state!=='ready'} onClick={()=>manage('stop')}>停止代理</button></div>}
    <label>常驻手动 Mock<select value={selected} onChange={e=>setSelected(e.target.value)}><option value="">选择已保存的场景</option>{scenarios.map(s=><option key={s.id} value={s.id}>{s.title??s.name??s.id}</option>)}</select></label><button disabled={busy||!selected||service?.state!=='ready'} onClick={()=>manage('scene')}>应用常驻场景</button>
    <button disabled={busy||service?.state!=='ready'} onClick={()=>manage('evidence')}>{cursor?'继续导出下一页索引':'导出流量索引'}</button><small>按页导出已提交的流量索引；不含请求正文，也不代表业务通过。完整运行证据可从对应报告导出。</small>
    <small>手机与电脑网络互通即可使用，无需 USB；关闭窗口或聊天不停止常驻代理。目标 App 的代理路由、HTTPS 信任和实际 Mock 命中分别验证。首次使用可在手机 Run 测试 HTTP 连接。</small>
  </section>;
}
