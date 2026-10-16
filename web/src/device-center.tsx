import React,{useEffect,useState} from 'react';
import {call} from './api';
export function DeviceCenter({deviceId,platform}:{deviceId:string;platform:string}){
 const [result,setResult]=useState<any>(),[error,setError]=useState(''),[busy,setBusy]=useState(false),[address,setAddress]=useState(''),[code,setCode]=useState(''),[serial,setSerial]=useState(deviceId),[saved,setSaved]=useState<any>();
 const [transport,setTransport]=useState('network');
 useEffect(()=>{setResult(undefined);setSerial(deviceId);setAddress('');setCode('');setSaved(undefined);setTransport('network');},[deviceId,platform]);
 const perform=async(method:string,input:unknown)=>{setBusy(true);setError('');try{const value=await call(method,input);setResult(value);return value;}catch(e){setError(e instanceof Error?e.message:String(e));}finally{setBusy(false);}};
 const connection=(operation:string,extra:object={})=>perform('device.connection',{platform,operation,...extra});
 return <section className="panel form"><div className="panel-title"><h2>设备接入与 Run</h2><span>USB / 无线使用同一执行引擎</span></div>
  {platform==='android'?<>
   <p>选择精确手机后核对 Run 版本、无障碍授权与原生健康。首次系统授权在手机完成。</p>
   <div className="actions"><button disabled={busy||!deviceId} onClick={()=>perform('helper.status',{deviceId})}>检查手机 Run</button><button disabled={busy||!deviceId} onClick={()=>perform('helper.install',{deviceId})}>安装 / 更新 Run</button><button disabled={busy||!deviceId} onClick={()=>perform('device.execute',{operation:'apps.launch',deviceId,appId:'dev.vilox.helper'})}>打开手机 Run</button></div>
  </>:<p>{platform==='ios'?'iOS 使用受管 XCTest Runner；本机签名、系统信任与开发连接就绪后才能操作。':'Harmony 使用官方 HDC / UiTest，实际准备条件见精确设备诊断。'}无线能力按本机真实连接验证。</p>}
  <details><summary>管理 USB / 无线连接</summary>
   <p>{platform==='android'?'先在开发者选项开启无线调试；配对端口和连接端口不同。':platform==='ios'?'先完成 Apple 系统配对与开发者授权。网络连接必须由 Apple 和 usbmux 同时确认；选择网络后不回落 USB。':'首次以已授权 USB 连接键绑定系统 UDID，再选择网络地址；不会自动切换 tmode、重启或开启 root。'}</p>
   <button disabled={busy} onClick={async()=>setSaved(await connection('discover'))}>发现连接</button>
   {saved?.instructions&&<p>{saved.instructions}</p>}
   {saved?.services?.map((s:any)=><p key={s.name}>{s.type} · {s.address}</p>)}
   {saved?.devices?.map((d:any,index:number)=><p key={d.target??d.identifier??index}>{d.target??d.hardwareProperties?.udid} · {d.transport??d.connectionProperties?.transportType} · {d.state??d.connectionProperties?.pairingState}</p>)}
   <label>{platform==='ios'?'iPhone UDID':platform==='harmony'?'首次 USB 连接键 / 已绑定设备 ID':'硬件序列号'}<input value={serial} onChange={e=>setSerial(e.target.value)}/></label>
   {platform!=='android'&&<label>控制连接<select value={transport} onChange={e=>setTransport(e.target.value)}><option value="network">网络</option><option value="usb">USB</option></select></label>}
   {platform!=='ios'&&transport==='network'&&<label>手机 IP:连接端口<input value={address} onChange={e=>setAddress(e.target.value)}/></label>}
   {platform==='android'&&<><label>系统配对码<input type="password" autoComplete="off" value={code} onChange={e=>setCode(e.target.value)}/></label><button disabled={busy||!code||!address} onClick={async()=>{try{await connection('pair',{address,code});}finally{setCode('');}}}>完成系统配对</button></>}
   {platform==='ios'&&<button disabled={busy||!serial} onClick={()=>connection('pair',{deviceId:serial})}>请求 Apple 系统配对</button>}
   <button disabled={busy||!serial||platform!=='ios'&&transport==='network'&&!address} onClick={()=>connection('connect',{deviceId:serial,transport,...(platform!=='ios'&&transport==='network'?{address}:{})})}>选择连接并核验身份</button>
   {saved?.saved?.map((s:any)=><p key={s.deviceId??s.id}>{s.deviceId??s.id} · {s.target??s.transportId} <button disabled={busy} onClick={()=>connection('forget',{deviceId:s.deviceId??s.id})}>移除连接记录</button></p>)}
   <small>连接核验与测试运行分开。签名、原生健康、旧会话清理和 App 代理/TLS 仍按本次任务检查；移除连接记录不撤销系统信任。</small>
  </details>
  {error&&<p className="error">{error}</p>}
  {result?.instructions&&<p>{result.instructions}</p>}
  {result?.health?.run&&<p>手机会话：{result.health.run.state} · {result.health.run.peer||'无已验证电脑'} · {result.health.run.taskPhase}</p>}
  {result?.ready!==undefined&&<p>当前检查：{result.ready?'原生健康通过':'准备尚未完成'}{result.healthError?' · '+result.healthError:''}</p>}
  {result?.paired&&<p>系统配对完成。{result.nextAction}</p>}{result?.connected&&<p>已核验连接：{result.transport??'network'} · {result.target??result.transportId}。刷新总览后选择设备；本次没有启动测试。</p>}
 </section>;
}
