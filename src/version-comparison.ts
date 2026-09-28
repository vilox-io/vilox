import {CodexVisualReviewer} from './visual-review.js';
import {CheckSchema} from './contracts.js';
import {z} from 'zod';
import {readFile} from 'node:fs/promises';
import {Store,digest,id,bytesHash} from './store.js';
import type {RunRecord,Scenario} from './contracts.js';
import {sceneAsset} from './scene-library.js';
const ReferenceSchema=z.object({schema:z.literal('mtest-reference-v1'),id:z.string(),name:z.string(),assetId:z.string(),assetHash:z.string(),platform:z.string(),appId:z.string(),runIds:z.array(z.string()).min(1),samples:z.array(z.any()),status:z.enum(['candidate','approved']),createdAt:z.string(),approvedAt:z.string().optional(),hash:z.string()});
function body(r:any){const {id,hash,status,approvedAt,createdAt,...data}=r;return data}
async function samples(store:Store,assetId:string,runIds:string[]){
 const asset=await sceneAsset(store,assetId);if(!asset.suiteId)throw Error('先给场景绑定固定用例和检查');
 const suite=await store.get<any>('suites',asset.suiteId);const data=await Promise.all(asset.scenarioIds.map(k=>store.get<Scenario>('scenarios',k)));const dataHashes=new Set(data.map(s=>digest({rules:s.rules,strictHosts:s.strictHosts})));const output:any[]=[];
 for(const runId of runIds){
  const run=await store.get<RunRecord>('runs',runId),contract=await store.get<any>(`runs/${runId}`,'contract');
  if(!run.contractHash||digest(contract)!==run.contractHash)throw Error('运行冻结数据校验失败');
  if(run.status!=='completed'||run.projectId!==asset.projectId||contract.debug||!run.results.length)throw Error('对照需要属于该场景的完整固定用例运行');
  const actualSuite=await store.get<any>('suites',run.suiteId);if(actualSuite.sourceHash!==suite.sourceHash)throw Error('运行来源与场景不一致');
  const dataHash=digest({rules:contract.scenario?.rules,strictHosts:contract.scenario?.strictHosts});if(!dataHashes.has(dataHash))throw Error('运行没有使用场景绑定的数据版本');
  if(contract.project?.appId!==asset.appId||run.device.platform!==asset.platform)throw Error('运行客户端不一致');
  if(!contract.appIdentity?.versionCode&&!contract.appIdentity?.versionName)throw Error('运行缺少实际 App 构建身份');
  const events=await store.events(runId),observation=events.filter(e=>e.type==='observation').map(e=>e.data as any).at(-1);
  let frame:any;
  if(observation?.screenshot){const p=observation.screenshot;if(!new RegExp('^runs/'+runId+'/[A-Za-z0-9_.-]+\\.png$').test(p))throw Error('截图身份异常');frame={appId:observation.appId,path:p,hash:bytesHash(await readFile(store.file(p))),width:observation.screenshotWidth??observation.width,height:observation.screenshotHeight??observation.height};}
  for(const result of run.results){
   const testCase=suite.cases.find((c:any)=>c.id===result.caseId);if(!testCase||!result.checks.length)throw Error('运行结果缺少固定检查');
   const contractCase=contract.case??contract.testCase;if(!contractCase||digest(contractCase)!==digest(testCase))throw Error('运行用例与场景版本不一致');
   const checks=testCase.checks.map((check:any)=>{const found=result.checks.filter(c=>c.checkId===check.id);if(found.length!==1)throw Error('要求的检查缺失或存在多次结果，需要明确选择有效尝试');return found[0]});
   output.push({caseId:result.caseId,runId,checks:result.checks,verdict:result.verdict,runVerdict:run.verdict,caseHash:digest(testCase),scenarioHash:dataHash,appIdentity:{appId:contract.appIdentity.appId,versionCode:contract.appIdentity.versionCode,versionName:contract.appIdentity.versionName,debuggable:contract.appIdentity.debuggable},environment:contract.runtimeContext??null,device:{kind:run.device.kind,name:run.device.name},frame});
  }
 }
 const expected=suite.cases.map((c:any)=>c.id).sort(),actual=output.map(s=>s.caseId).sort();if(digest(expected)!==digest(actual))throw Error('对照范围不完整或同一用例有重复运行；请逐用例选择一次完整运行');
 if(new Set(output.map(s=>digest(s.appIdentity))).size!==1)throw Error('同一参照不能混用不同 App 构建');
 return{asset,samples:output};
}
export async function proposeReference(store:Store,input:any){
 const v=z.object({assetId:z.string(),name:z.string().trim().min(1),runIds:z.array(z.string()).min(1)}).strict().parse(input);
 const result=await samples(store,v.assetId,v.runIds);if(result.samples.some(s=>s.runVerdict!=='passed'||s.verdict!=='passed'||s.checks.some((c:any)=>c.verdict!=='passed')))throw Error('基准候选要求全部原始检查通过；不能将失败或未知提升为参照');
 const r=ReferenceSchema.parse({schema:'mtest-reference-v1',id:id('reference'),name:v.name,assetId:result.asset.id,assetHash:result.asset.hash,platform:result.asset.platform,appId:result.asset.appId,runIds:v.runIds,samples:result.samples,status:'candidate',createdAt:new Date().toISOString(),hash:''});r.hash=digest(body(r));await store.put('references',r.id,r,true);return r;
}
export async function approveReference(store:Store,key:string){
 const r=ReferenceSchema.parse(await store.get('references',key));if(digest(body(r))!==r.hash)throw Error('基准已损坏');
 const latest=await samples(store,r.assetId,r.runIds);if(digest(latest.samples)!==digest(r.samples))throw Error('原始证据发生变化');
 const approval={id:id('approval'),referenceId:r.id,referenceHash:r.hash,at:new Date().toISOString()};await store.put('reference-approvals',approval.id,approval,true);return approval;
}
export async function compareVersion(store:Store,input:any){
 const v=z.object({referenceId:z.string(),runIds:z.array(z.string()).min(1)}).strict().parse(input);
 const ref=ReferenceSchema.parse(await store.get('references',v.referenceId));if(digest(body(ref))!==ref.hash)throw Error('基准校验失败');
 if(!(await store.list<any>('reference-approvals')).some(a=>a.referenceId===ref.id&&a.referenceHash===ref.hash))throw Error('所选基准尚未被认可');
 const baseline=await samples(store,ref.assetId,ref.runIds);if(digest(baseline.samples)!==digest(ref.samples))throw Error('基准源证据已改变');
 const candidate=await samples(store,ref.assetId,v.runIds);if(candidate.asset.hash!==ref.assetHash)throw Error('场景数据版本已改变，需要重新生成对应参照');
 const rows=candidate.samples.map(current=>{
  const old=ref.samples.find(s=>s.caseId===current.caseId);const reasons:string[]=[];
  if(current.scenarioHash!==old.scenarioHash||current.caseHash!==old.caseHash)reasons.push('数据或检查版本不同');
  if(!current.environment||!old.environment||Object.values(current.environment).some(v=>v===null||v==='')||Object.values(old.environment).some(v=>v===null||v===''))reasons.push('缺少运行环境证据');
  else if(digest(current.environment)!==digest(old.environment))reasons.push('设备系统、显示或语言条件不同');
  if(current.frame&&old.frame&&current.frame.appId!==old.frame.appId)reasons.push('画面处于不同应用');
  if(current.frame&&old.frame&&(current.frame.width!==old.frame.width||current.frame.height!==old.frame.height))reasons.push('截图尺寸不同');
  const failed=current.checks.filter((c:any)=>c.verdict==='failed'),unknown=current.checks.filter((c:any)=>!['passed','failed'].includes(c.verdict));
  const visual=current.frame&&old.frame?(current.frame.hash===old.frame.hash?'identical':'changed'):'missing';
  return{caseId:current.caseId,baselineRunId:old.runId,currentRunId:current.runId,baselineFrame:old.frame,currentFrame:current.frame,checks:current.checks,comparable:!reasons.length,reasons,visual,status:failed.length||current.runVerdict==='failed'||current.verdict==='failed'?'failed':unknown.length||current.runVerdict!=='passed'||current.verdict!=='passed'?'inconclusive':reasons.length?'not_comparable':visual==='changed'?'review_required':visual==='missing'?'inconclusive':'passed'};
 });
 const result={id:id('comparison'),referenceId:ref.id,referenceHash:ref.hash,assetId:ref.assetId,runIds:v.runIds,rows,createdAt:new Date().toISOString(),scope:'Within-platform version comparison; changed frames require visual review, never automatic baseline replacement.'};await store.put('comparisons',result.id,result,true);return result;
}

export async function reviewComparisonFrame(store:Store,comparisonId:string,caseId:string){
 const comparison=await store.get<any>('comparisons',comparisonId),row=comparison.rows.find((r:any)=>r.caseId===caseId);
 if(!row||!row.comparable||row.status!=='review_required'||!row.baselineFrame||!row.currentFrame)throw Error('只有条件可比且画面发生变化的项目可以进行独立视觉检查');
 const fresh=await compareVersion(store,{referenceId:comparison.referenceId,runIds:comparison.runIds});const checked=fresh.rows.find(r=>r.caseId===caseId);
 if(!checked||digest(checked)!==digest(row))throw Error('对照证据已变化，请重新比较');
 const events=await store.events(row.currentRunId);const observation=events.filter(e=>e.type==='observation').map(e=>e.data as any).find(o=>o.screenshot===row.currentFrame.path);if(!observation)throw Error('当前观察缺失');
 const bytes=await readFile(store.file(row.currentFrame.path));if(bytesHash(bytes)!==row.currentFrame.hash)throw Error('当前截图已改变');
 const contract=await store.get<any>(`runs/${row.currentRunId}`,'contract');
 const check=CheckSchema.parse({id:'version-visual-'+caseId,kind:'visual',description:'核对相同业务场景的新旧版本可见表现；无法证明的差异保持未知。',expected:{goal:contract.case.goal,visualRequirements:contract.case.checks.filter((c:any)=>['visual','ui_text','ui_element'].includes(c.kind))}});
 const result=await new CodexVisualReviewer(store).judge(row.currentRunId,check,{...observation,screenshot:bytes.toString('base64')},{...row.baselineFrame,label:comparison.referenceId});
 const record={id:id('comparison_review'),comparisonId,caseId,referenceHash:comparison.referenceHash,result,createdAt:new Date().toISOString()};await store.put('comparison-reviews',record.id,record,true);return record;
}
