import type {Suite} from './contracts.js';
export function validateRequirementCoverage(suite:Pick<Suite,'cases'|'requirementCoverage'>,analysis:{requirements:{id:string;sourceId:string;basis:string}[]},sourceIds?:string[]){
 const requirements=analysis.requirements.filter(r=>r.basis==='specified'&&(!sourceIds||sourceIds.includes(r.sourceId))),rows=suite.requirementCoverage??[];
 if(rows.length!==requirements.length||new Set(rows.map(r=>r.requirementId)).size!==rows.length||rows.some(row=>!requirements.some(r=>r.id===row.requirementId)))throw Error('明确要求必须逐项映射到检查点或标记 deferred；请填写 requirementCoverage');
 for(const row of rows){
  if(!row.reason.trim()||(row.disposition==='covered')!==(row.checks.length>0))throw Error('要求覆盖状态与检查点不一致：'+row.requirementId);
  if(new Set(row.checks.map(c=>c.caseId+'\0'+c.checkId)).size!==row.checks.length)throw Error('要求引用了重复检查点');
  const requirement=requirements.find(r=>r.id===row.requirementId)!;
  for(const ref of row.checks){const c=suite.cases.find(c=>c.id===ref.caseId),check=c?.checks.find(ch=>ch.id===ref.checkId);if(!check||!check.sourceIds.includes(requirement.sourceId))throw Error('要求引用了不存在或来源不匹配的检查点：'+row.requirementId);}
 }
}
export function requirementGaps(suite:Pick<Suite,'requirementCoverage'>){return(suite.requirementCoverage??[]).filter(r=>r.disposition==='deferred').map(r=>'要求 '+r.requirementId+' 未覆盖：'+r.reason);}

export function subsetRequirementCoverage(suite:Pick<Suite,'requirementCoverage'>,caseIds:string[]){
 return suite.requirementCoverage?.map(row=>row.checks.some(ref=>!caseIds.includes(ref.caseId))?{...row,disposition:'deferred' as const,reason:'本次未执行该要求的全部检查；'+row.reason,checks:[]}:row);
}
