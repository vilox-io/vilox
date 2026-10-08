import React from 'react';
export function SuiteResults({suites,onReport}:{suites:any[];onReport:(id:string)=>void}){
  const download=(suite:any)=>{const url=URL.createObjectURL(new Blob([JSON.stringify(suite.report??suite,null,2)],{type:'application/json'})),link=document.createElement('a');link.href=url;link.download=suite.id+'.json';link.click();setTimeout(()=>URL.revokeObjectURL(url),0);};
  if(!suites.length)return <div className="empty">执行代码测试或录制用例后，这里保留每个目标、重试和聚合结果。</div>;
  return <div className="suite-results">{suites.map(suite=><details className="panel" key={suite.id}>
    <summary><strong>{suite.id}</strong> · {suite.status==='running'&&suite.ownership!=='active'?({unverified:'归属未核实',other_host:'属于其他宿主或工作区',live_or_unconfirmed:'原进程仍存在，执行状态待核实',owner_exited:'原进程已退出'} as Record<string,string>)[suite.ownership]??'状态待核实':suite.status} · {new Date(suite.startedAt).toLocaleString()}</summary>
    {suite.status==='interrupted'&&<p className="notice">运行所属进程已退出。已完成的结果与证据仍保留；请先检查恢复状态，再决定是否重新执行。</p>}
    {!suite.report&&suite.related?.reports?.length>0&&<div><h3>已保留的运行结果</h3>{suite.related.reports.map((report:any)=><p key={report.id}><span className={`status status-${report.verdict}`}>{report.verdict}</span> <button className="secondary" onClick={()=>onReport(report.id)}>{report.id} · 查看证据</button></p>)}</div>}
    {suite.related?.pendingRecoveryIds?.length>0&&<p>仍需在“活动与恢复”中确认资源：{suite.related.pendingRecoveryIds.join('、')}</p>}
    {suite.error&&<p className="error">{suite.error}</p>}
    {suite.report&&<><p>{suite.report.summary.passed} 通过 · {suite.report.summary.failed} 失败 · {suite.report.summary.inconclusive} 不确定 · {suite.report.summary.skipped} 跳过</p>{suite.report.tests.map((test:any)=><article key={test.id}><h3>{test.titlePath?.join(' › ')??test.title}</h3>{test.attempts.map((attempt:any,index:number)=><div className="suite-attempt" key={index}><span>{attempt.target} · {attempt.platform} · {attempt.deviceId}</span><span className={`status status-${attempt.verdict}`}>{attempt.verdict}</span><span>清理：{attempt.cleanup}</span><span>模型：{attempt.model?.calls??'未知'} 次 · {attempt.model?.calls!==0?`${({known:'完整计量',estimated:'估算',partial:'部分计量',unavailable:'用量未知'} as Record<string,string>)[attempt.model?.usageStatus]??'用量未知'} · 输入 ${attempt.model?.inputTokens??'未知'} / 输出 ${attempt.model?.outputTokens??'未知'}`:'未调用'}</span>{attempt.reportId&&<button className="secondary" onClick={()=>onReport(attempt.reportId)}>证据与运行配置</button>}{attempt.error&&<p>{attempt.error}</p>}</div>)}</article>)}</>}
    <button className="secondary" onClick={()=>download(suite)}>下载聚合报告 JSON</button>
    <details><summary>完整聚合报告</summary><pre className="json">{JSON.stringify(suite.report??suite,null,2)}</pre></details>
  </details>)}</div>;
}
