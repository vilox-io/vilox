import {Store,id} from '../dist/store.js';
import {readFile,writeFile,readdir} from 'node:fs/promises';
import path from 'node:path';
const home=process.env.MTEST_HOME;if(!home)throw new Error('MTEST_HOME required');
const manifests=await Promise.all(process.argv.slice(2).map(async p=>JSON.parse(await readFile(p,'utf8'))));
if(!manifests.length||manifests.some(m=>m.status==='running'))throw new Error('Only completed campaign manifests can be reported');
manifests.sort((a,b)=>String(a.executionStartedAt).localeCompare(String(b.executionStartedAt)));
const key=c=>c.file+'::'+c.name;
const catalog=JSON.parse(await readFile(process.env.MTEST_FULL_PLAN_PATH||'artifacts/pegasus-full-expanded-plan.json','utf8'));
const cases=[];const observations=[];let archivedFlows=0;const warnings={};
for(const c of catalog.cases){
 const attempts=[...new Map(manifests.flatMap(m=>m.cases.filter(x=>key(x)===key(c)&&x.runId).map(x=>({campaignId:m.id,...x}))).map(a=>[a.runId,a])).values()];
 for(const a of attempts){
  const events=(await readFile(path.join(home,'runs',a.runId,'events.jsonl'),'utf8')).trim().split('\n').filter(Boolean).map(JSON.parse);
  const recorded=events.filter(e=>e.type==='run_finished').at(-1)?.data?.results?.flatMap(r=>r.checks)??[];
  a.checks=(a.checks??[]).map(c=>{const full=recorded.find(x=>x.checkId===c.id);return{...c,expected:full?.expected,description:full?.description}});
  a.proxyRestored=events.some(e=>e.type==='proxy_restored');
  a.observations=events.filter(e=>e.type==='observation').length;
  a.screenshots=events.filter(e=>e.type==='observation'&&e.data.screenshot).length;
  a.captureWarnings=events.filter(e=>e.type==='capture_warning').map(e=>e.data.message);
  observations.push(...events.filter(e=>e.type==='observation').map(e=>({source:e.data.treeSource??'unavailable',treeError:!!e.data.treeError,timings:e.data.timings})));
  for(const w of a.captureWarnings)warnings[w]=(warnings[w]??0)+1;
  archivedFlows+=(await readdir(path.join(home,'runs',a.runId,'network')).catch(()=>[])).filter(f=>/^flow_[a-f0-9]+\.json$/.test(f)).length;
 }
 const latest=attempts.at(-1);
 const strip=a=>({runId:a.runId,campaignId:a.campaignId,verdict:a.verdict,status:a.status,reason:a.reason,elapsedMs:a.elapsedMs,proxyRestored:a.proxyRestored,observations:a.observations,screenshots:a.screenshots,captureWarnings:a.captureWarnings,checks:a.checks,evidenceDirectory:path.join(home,'runs',a.runId)});
 cases.push({file:c.file,name:c.name,line:c.line,verdict:latest?.verdict??'not_executed',reason:latest?.reason??(latest?latest.checks?.filter(x=>x.verdict!=='passed').map(x=>x.reason).join('；'):c.reason),category:latest?'executed':c.category??'ready_not_run',attempts:attempts.map(strip)});
}
const count=(items,field)=>items.reduce((a,x)=>(a[x[field]]=(a[x[field]]??0)+1,a),{});
const percentile=(xs,p)=>xs.length?[...xs].sort((a,b)=>a-b)[Math.floor((xs.length-1)*p)]:null;
const attempts=cases.flatMap(c=>c.attempts);
const times=attempts.map(a=>a.elapsedMs);
const deviceMs=times.reduce((a,b)=>a+b,0);
const start=manifests.map(m=>m.executionStartedAt).sort()[0],end=manifests.map(m=>m.executionEndedAt).sort().at(-1);
const performance=Object.fromEntries([...new Set(observations.map(o=>o.source))].map(source=>{const rows=observations.filter(o=>o.source===source),ms=rows.map(o=>o.timings?.totalMs).filter(Number.isFinite);return[source,{observations:rows.length,p50Ms:percentile(ms,.5),p95Ms:percentile(ms,.95)}]}));
const report={id:id('regression'),title:process.env.MTEST_REPORT_TITLE||'天马 Android 回归',projectId:process.env.MTEST_PROJECT_ID||'bilibili-pegasus-full',createdAt:new Date().toISOString(),scope:catalog.cases.length,sourceRevision:catalog.sourceRevision,startedAt:start,endedAt:end,device:'10AC5710QH0014Q',package:'tv.danmaku.bili',uniqueExecuted:cases.filter(c=>c.attempts.length).length,attempts:attempts.length,latestVerdicts:count(cases,'verdict'),unexecutedCategories:count(cases.filter(c=>!c.attempts.length),'category'),deviceExecutionMs:deviceMs,campaignCalendarMs:Date.parse(end)-Date.parse(start),cohorts:manifests.map(m=>({id:m.id,startedAt:m.executionStartedAt,endedAt:m.executionEndedAt,executionMs:Date.parse(m.executionEndedAt)-Date.parse(m.executionStartedAt)})),perAttempt:{meanMs:Math.round(deviceMs/attempts.length),p50Ms:percentile(times,.5),p95Ms:percentile(times,.95)},archivedFlows,observationPerformance:performance,allAttemptProxiesRestored:attempts.every(a=>a.proxyRestored),captureWarnings:warnings,cases};
await new Store(home).put('regression-reports',report.id,report,true);
const out=path.resolve(process.env.MTEST_REPORT_PATH||'../outputs/天马全量-真机执行结果-2026-09-24');await writeFile(out+'.json',JSON.stringify(report,null,2));
const categoryLabels={ready_not_run:'已准备但尚未执行',event_isolation:'缺少显式测试广告身份绑定',source_contract_not_translated:'动作或断言尚未完整转换',device_platform:'缺少对应设备或平台执行支持',baseline:'缺少已认可的截图基线',cross_scene_contract:'跨场景入口与协议尚未验证'};
const mins=n=>(n/60000).toFixed(2);const esc=s=>String(s??'').replaceAll('|','\\|').replaceAll('\n',' ');
let md=`# 天马全量执行结果\n\n源版本：${report.sourceRevision}。设备：Vivo V2183A / ${report.device}；App：${report.package}。\n\n**${report.scope} 个平台用例条目，尝试执行 ${report.uniqueExecuted} 个，累计 ${report.attempts} 次尝试。未执行项不计为通过。**\n\n最终结果：${Object.entries(report.latestVerdicts).map(([k,v])=>`${k} ${v}`).join('，')}。\n\n- 真机执行累计：${mins(deviceMs)} 分钟（含冷启、来源要求的等待、检查与证据归档）。\n- 第一批开始至最后一批结束：${mins(report.campaignCalendarMs)} 分钟（包含中间修复、检查与准备）。\n- 单次尝试平均 ${(report.perAttempt.meanMs/1000).toFixed(2)} 秒，中位数 ${(report.perAttempt.p50Ms/1000).toFixed(2)} 秒，P95 ${(report.perAttempt.p95Ms/1000).toFixed(2)} 秒。\n- 抓取 ${archivedFlows} 条代理请求；每次代理恢复事件齐全：${report.allAttemptProxiesRestored}。\n\n## 结果边界\n\n仅验证客户端界面、请求、批次事件与必需 Mock 命中。计费及已识别监测 URL 的本地回执不证明后端入账；未匹配的请求仍走原网关。未把缺失的截图基线、iOS/HD 设备、未翻译的动作/协议当作通过，也未以新截图充当金图。取树失败、缺少 Mock、目标不唯一均保留为阻塞。断言失败只说明当前测试包与素材组合不满足原期望，不等于已经定位为 App 缺陷。\n\n保留各批次独立契约与原始证据，按当前报告所选清单统计，不复用其他平台的固定总数。没有启动旧 pytest/Appium。专用测试账号已获确认；没有全量清理下载记录。\n\n## 未执行范围\n\n${Object.entries(report.unexecutedCategories).map(([k,v])=>`- ${categoryLabels[k]??k}：${v}`).join('\n')}\n\n## 非通过的实际执行项\n\n| 用例 | 最终判定 | 原因 | 尝试次数 |\n|---|---|---|---|\n`;
for(const c of cases.filter(c=>c.attempts.length&&c.verdict!=='passed'))md+=`| ${esc(c.name)} | ${c.verdict} | ${esc(c.reason)} | ${c.attempts.length} |\n`;
md+='\n## 全部条目与证据\n\n| 用例 | 来源行 | 最终判定 | 耗时（秒，全部尝试） | 原因 / 最后证据 |\n|---|---|---|---|---|\n';
for(const c of cases){const a=c.attempts.at(-1);md+=`| ${esc(c.name)} | ${esc(c.file)}:${c.line} | ${c.verdict} | ${(c.attempts.reduce((s,a)=>s+a.elapsedMs,0)/1000).toFixed(2)} | ${a?`[${a.runId}](${a.evidenceDirectory}/events.jsonl)`:esc(c.reason)} |\n`;}
md+=`\n原始尝试、逐条检查结果、来源映射与取树时延统计：[JSON](${out}.json)。原始流量证据仅保存在本机目录，报告不展开凭据或请求内容。\n`;
await writeFile(out+'.md',md);console.log(JSON.stringify({...report,cases:undefined,captureWarnings:undefined},null,2));
