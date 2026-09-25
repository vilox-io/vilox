import {readFile,writeFile} from 'node:fs/promises';
const first=JSON.parse(await readFile('artifacts/pegasus-full-results.json','utf8'));
if(first.status==='running'||!first.executionEndedAt)throw new Error('First cohort still owns the phone');
const next=JSON.parse(await readFile('artifacts/pegasus-full-expanded-plan.json','utf8'));
const corrected=new Set(['test_视频banner展点上报','test_inline滑动互动','test_149多素材轮播inline手动切帧上报','test_149多素材轮播无副素材展点上报']);
next.parentCampaignId=first.id;next.status='prepared';next.createdAt=new Date().toISOString();
for(const c of next.cases){
 if(c.status!=='ready')continue;
 const old=first.cases.find(x=>x.file===c.file&&x.name===c.name&&x.runId);
 if(!old){c.attemptReason='新增完整转换或已获测试账号确认';continue;}
 const reasons=old.checks?.filter(x=>x.verdict!=='passed').map(x=>x.reason).join('；')??'';
 if(corrected.has(c.name))c.attemptReason='补齐来源字段存在性或滑动后等待；保留旧尝试';
 else if(/网络观察窗口不完整/.test(reasons))c.attemptReason='修复网络双快照竞态后复测；保留旧尝试';
 else if(/取树失败|未接入本次运行的网络采集/.test((old.reason??'')+reasons))c.attemptReason='一次新会话复核取树或必需 Mock 采集阻塞；保留旧尝试';
 else{c.status='previous_attempt_retained';c.previousRunId=old.runId;continue;}
 c.previousRunId=old.runId;
}
await writeFile('artifacts/pegasus-full-followup-plan.json',JSON.stringify(next,null,2));
console.log(JSON.stringify({total:next.cases.length,ready:next.cases.filter(x=>x.status==='ready').length,cases:next.cases.filter(x=>x.status==='ready').map(c=>({name:c.name,reason:c.attemptReason}))},null,2));
