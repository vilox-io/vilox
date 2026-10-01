import React from 'react';
import type {InterceptionFailure} from '../../src/contracts';

export default function NetworkInterceptionNotice({failures}:{failures:InterceptionFailure[]}) {
 if(!failures.length)return null;
 const count=failures.reduce((total,f)=>total+f.count,0),certificates=failures.filter(f=>f.reason==='certificate_rejected').reduce((total,f)=>total+f.count,0);
 return <div className="lab-banner lab-capture-diagnostics" role="status" aria-label="抓包诊断">
  <strong>{count} 次 TLS 连接在请求解码前失败，相关流量可能缺失。</strong>
  <p>{certificates?`其中 ${certificates} 次客户端拒绝了证书。请核对被测 App 对当前测试 CA 的信任和证书固定策略。`:'请核对连接与证书配置。'} 现有请求列表不能证明业务流量完整；这些连接也不能直接归属到某个 App。场景按失败记录时间标记，不能证明连接的发起场景。</p>
  <details><summary>查看连接诊断</summary><ul>{failures.map(f=><li key={f.id}><code>{f.host||'无法限定域名'}</code> · {f.count} 次 · {f.reason==='certificate_rejected'?'客户端拒绝证书':f.reason==='diagnostic_limit'?'超过域名诊断上限':'TLS 握手失败'}</li>)}</ul></details>
 </div>;
}
