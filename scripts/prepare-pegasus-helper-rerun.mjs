import {readFile,writeFile} from 'node:fs/promises';import path from 'node:path';import {id} from '../dist/store.js';
const home=process.env.MTEST_HOME;if(!home)throw new Error('MTEST_HOME required');
const files=['artifacts/pegasus-full-results.json','artifacts/pegasus-full-followup-results.json'];
const previous=await Promise.all(files.map(async f=>JSON.parse(await readFile(f,'utf8'))));
if(previous.some(m=>m.status==='running'||!m.executionEndedAt))throw new Error('Device campaign still active');
const next=JSON.parse(await readFile('artifacts/pegasus-full-expanded-plan.json','utf8'));next.id=id('campaign');next.status='prepared';next.createdAt=new Date().toISOString();next.helperArtifact=JSON.parse(await readFile('bin/mtest-helper.json','utf8'));
for(const c of next.cases){
 if(c.status!=='ready')continue;
 const old=previous.flatMap(m=>m.cases.filter(x=>x.file===c.file&&x.name===c.name&&x.runId)).at(-1);
 if(!old||!/取树失败|READ_TIMEOUT|READ_BUSY/.test(old.reason??'')){c.status='previous_attempt_retained';continue;}
 const events=(await readFile(path.join(home,'runs',old.runId,'events.jsonl'),'utf8')).trim().split('\n').filter(Boolean).map(JSON.parse);
 const dispatched=events.filter(e=>e.type==='action'&&e.data.action?.type!=='wait');
 if(dispatched.length){c.status='previous_attempt_retained';c.helperRerunExclusion='已发送操作，需要先核对其状态，不能盲目重放';continue;}
 c.attemptReason='更新助手超时与不可见子树处理；前次没有发出设备操作';c.previousRunId=old.runId;
}
await writeFile('artifacts/pegasus-full-helper-plan.json',JSON.stringify(next,null,2));console.log(JSON.stringify({id:next.id,ready:next.cases.filter(c=>c.status==='ready').length,cases:next.cases.filter(c=>c.status==='ready').map(c=>c.name),helperSha256:next.helperArtifact.sha256},null,2));
