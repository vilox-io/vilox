import {exactNumberLiteral} from '../../src/exact-json.js';
import React,{useEffect,useState} from 'react';
import {api} from './api';
import './regression-reports.css';
const labels:Record<string,string>={passed:'通过',failed:'断言失败',blocked:'执行受阻',inconclusive:'证据不足',not_executed:'未执行'};
const pretty=(value:unknown)=>JSON.stringify(value,(_key,v)=>exactNumberLiteral(v)??v,2);
const key=(c:any)=>c.file+'::'+c.name;
function reasonFor(c:any){
 const categories:Record<string,string>={source_contract_not_translated:'此用例的动作或检查尚未完成适配',event_isolation:'尚未绑定独立测试广告，无法隔离本次上报',device_platform:'缺少对应设备或测试包',baseline:'缺少历史截图基线',cross_scene_contract:'跨场景入口与状态条件待核对',ready_not_run:'已准备，尚未执行'};
 if(c.verdict==='not_executed')return categories[c.category]??'尚未具备执行条件';
 const reason=c.reason??'';if(reason.includes('Timed out waiting'))return'等待目标控件超时';if(reason.includes('ambiguous'))return'找到多个目标控件，需要限定范围';if(reason.includes('Target moved'))return'目标控件变化，尚未确认安全点击位置';if(reason.includes('Tree unavailable'))return'未能获得可验证的界面状态';return reason||'检查点与证据已保存';
}

export default function RegressionReports({reports,projectId}:{reports:any[];projectId:string}){
 const choices=reports.filter(r=>r.projectId===projectId),[chosen,setChosen]=useState(''),[report,setReport]=useState<any>(),[error,setError]=useState(''),[filter,setFilter]=useState('all'),[query,setQuery]=useState(''),[selection,setSelection]=useState(''),[page,setPage]=useState(0);
 const current=choices.find(r=>r.id===chosen)??choices[0];
 useEffect(()=>{let live=true;setReport(undefined);setError('');setSelection('');if(current)api('regression.get',{reportId:current.id}).then(r=>{if(live)setReport(r)}).catch(e=>{if(live)setError(e.message)});return()=>{live=false}},[current?.id]);
 const rows=(report?.cases??[]).filter((c:any)=>(filter==='all'||c.verdict===filter)&&((c.name+' '+(c.reason??'')).toLowerCase().includes(query.toLowerCase())));
 useEffect(()=>{setPage(0)},[report?.id,filter,query]);
 const currentPage=Math.min(page,Math.max(0,Math.ceil(rows.length/25)-1)),visibleRows=rows.slice(currentPage*25,(currentPage+1)*25);
 const selected=report?.cases.find((c:any)=>key(c)===selection),attempt=selected?.attempts.at(-1);
 return <section className="rr"><div className="s-page-heading s-heading-row"><div><div className="s-kicker">REGRESSION REPORTS</div><h1>回归报告</h1><p>从真实执行证据查看覆盖与差异；未执行项单独列出。</p></div>{choices.length>0&&<select aria-label="选择回归报告" value={current?.id??''} onChange={e=>setChosen(e.target.value)}>{choices.map(r=><option key={r.id} value={r.id}>{r.title} · {new Date(r.createdAt).toLocaleString()}</option>)}</select>}</div>
 {!current?<div className="s-empty"><h2>暂无回归报告</h2><p>完成回归并汇总后，报告会保存在当前项目。</p></div>:error?<div role="alert" className="s-empty">{error}</div>:!report?<div className="s-empty">正在读取报告与检查证据…</div>:<>
 <div className="rr-metrics">{[['已执行',report.uniqueExecuted+'/'+report.scope],['通过',report.latestVerdicts.passed??0],['断言失败',report.latestVerdicts.failed??0],['执行受阻',(report.latestVerdicts.blocked??0)+(report.latestVerdicts.inconclusive??0)],['未执行',report.latestVerdicts.not_executed??0]].map(([label,value])=><div key={label}><span>{label}</span><strong>{value}</strong></div>)}</div>
 <div className="rr-context"><span>{report.title}</span><span>累计设备执行 {(report.deviceExecutionMs/60000).toFixed(1)} 分钟 · {report.attempts} 次尝试</span><span>代理恢复：{report.allAttemptProxiesRestored?'已逐次确认':'需要核对'}</span></div>
 <div className="rr-filters"><div>{[['all','全部'],...Object.entries(labels)].map(([value,label])=><button className={filter===value?'selected':''} key={value} onClick={()=>{setFilter(value!);setSelection('')}}>{label} <small>{value==='all'?report.scope:report.latestVerdicts[value!]??0}</small></button>)}</div><input aria-label="搜索回归用例" placeholder="搜索用例或原因" value={query} onChange={e=>setQuery(e.target.value)}/></div>
 <div className="rr-layout"><div className="rr-table"><div className="rr-table-scroll"><table><thead><tr><th>用例</th><th>结论</th><th>最近耗时</th></tr></thead><tbody>{visibleRows.map((c:any)=><tr key={key(c)} className={selection===key(c)?'selected':''}><td><button onClick={()=>setSelection(key(c))}>{c.name.replace(/^test_/,'')}</button><small>{reasonFor(c)}</small></td><td><span className={'rr-badge '+c.verdict}>{labels[c.verdict]??c.verdict}</span></td><td>{c.attempts.length?(c.attempts.at(-1).elapsedMs/1000).toFixed(1)+' s':'—'}</td></tr>)}</tbody></table>{!rows.length&&<p className="rr-empty">没有符合筛选条件的用例。</p>}</div><div className="rr-pagination"><span>{rows.length?`${currentPage*25+1}–${Math.min(rows.length,(currentPage+1)*25)} / ${rows.length}`:'无匹配结果'}</span><div><button disabled={currentPage===0} onClick={()=>{setPage(currentPage-1);setSelection('')}}>上一页</button><button disabled={(currentPage+1)*25>=rows.length} onClick={()=>{setPage(currentPage+1);setSelection('')}}>下一页</button></div></div></div>
 <aside className="rr-detail">{!selected?<div className="rr-empty"><h3>检查证据</h3><p>选择一条用例，查看实际检查结果、期望值与证据编号。</p></div>:<><span className={'rr-badge '+selected.verdict}>{labels[selected.verdict]??selected.verdict}</span><h2>{selected.name.replace(/^test_/,'')}</h2><p>{reasonFor(selected)}</p>{selected.reason&&selected.reason!==reasonFor(selected)&&<details><summary>原始诊断</summary><p>{selected.reason}</p></details>}<p className="rr-source">来源：{selected.file.split('/').at(-1)}:{selected.line}</p>{attempt?<><p>共 {selected.attempts.length} 次尝试 · 最近一次 {(attempt.elapsedMs/1000).toFixed(1)} 秒</p>{attempt.checks?.map((check:any)=><details key={check.id} open={check.verdict!=='passed'}><summary><span className={'rr-badge '+check.verdict}>{labels[check.verdict]??check.verdict}</span> {check.reason}</summary>{check.expected!==undefined&&<><h4>期望结果</h4><pre>{pretty(check.expected)}</pre></>}{check.actual!==undefined&&<><h4>实际结果</h4><pre>{pretty(check.actual)}</pre></>}<small>证据：{check.evidenceIds?.join('、')||'暂无'}</small></details>)}<details><summary>历史尝试</summary>{selected.attempts.map((a:any)=><p key={a.runId}><span className={'rr-badge '+a.verdict}>{labels[a.verdict]??a.verdict}</span><small>{a.runId}</small></p>)}</details></>:<p>此项尚未执行，需要先补齐上述条件。</p>}</>}</aside></div>
 </>}
 </section>;
}
