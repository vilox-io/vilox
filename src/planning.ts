import {z} from 'zod';
import {CaseSchema,SuiteSchema,type SourceDocument,type Suite} from './contracts.js';
import {id} from './store.js';
export const PlanningBatchSchema=SuiteSchema.extend({cases:z.array(CaseSchema),planningBatch:z.literal(true)});
export function planningGroups(source:SourceDocument,size=12){
 const ids=source.topics.map(t=>t.id);if(!ids.length||new Set(ids).size!==ids.length)throw Error('规划来源为空或含重复标识');
 if(!Number.isInteger(size)||size<1||size>40)throw Error('规划分批大小无效');
 return Array.from({length:Math.ceil(ids.length/size)},(_,i)=>ids.slice(i*size,(i+1)*size));
}
export function validatePlanningBatch(source:SourceDocument,scope:string[],input:unknown,projectId:string){
 const suite=PlanningBatchSchema.parse(input),all=new Set(source.topics.map(t=>t.id)),selected=new Set(scope);
 if(!scope.length||selected.size!==scope.length||scope.some(k=>!all.has(k)))throw Error('规划批次来源无效');
 if(suite.projectId!==projectId||suite.sourceHash!==source.hash)throw Error('规划批次不属于当前项目或来源');
 if(suite.coverage.length!==scope.length||new Set(suite.coverage.map(c=>c.sourceId)).size!==scope.length||suite.coverage.some(c=>!selected.has(c.sourceId)||!c.disposition||!c.reason.trim()))throw Error('规划批次必须逐项说明指定范围');
 if(new Set(suite.cases.map(c=>c.id)).size!==suite.cases.length)throw Error('规划批次用例 ID 重复');
 for(const c of suite.cases){
  if(!c.design||!c.sourceIds.some(k=>selected.has(k))||c.sourceIds.some(k=>!all.has(k))||c.checks.some(ch=>!ch.sourceIds.length||ch.sourceIds.some(k=>!all.has(k))))throw Error('规划用例缺少指定范围和验收来源');
 }
 for(const c of suite.cases)if(!suite.coverage.some(row=>row.disposition==='covered'&&row.caseIds.includes(c.id)))throw Error('规划用例没有对应的覆盖声明');
 for(const row of suite.coverage){
  if(row.disposition==='covered'&&!row.caseIds.length||row.disposition!=='covered'&&row.caseIds.length)throw Error('规划覆盖状态与用例不一致');
  if(row.caseIds.some(k=>!suite.cases.some(c=>c.id===k&&c.sourceIds.includes(row.sourceId))))throw Error('规划覆盖引用了无关用例');
 }
 return suite;
}
export function combinePlanningBatches(source:SourceDocument,projectId:string,batches:unknown[],batchSize=12):Suite{
 const groups=planningGroups(source,batchSize);if(batches.length!==groups.length)throw Error('全量规划仍有未完成批次');
 const cases:Suite['cases']=[],coverage:Suite['coverage']=[],requirementCoverage:NonNullable<Suite['requirementCoverage']>=[];
 for(const [index,batch] of batches.entries()){
  const parsed=validatePlanningBatch(source,groups[index]!,batch,projectId),rename=new Map(parsed.cases.map(c=>[c.id,`batch${index+1}_${c.id}`]));
  cases.push(...parsed.cases.map(c=>({...c,id:rename.get(c.id)!})));
  requirementCoverage.push(...(parsed.requirementCoverage??[]).map(row=>({...row,checks:row.checks.map(ref=>({...ref,caseId:rename.get(ref.caseId)!}))})));
  coverage.push(...parsed.coverage.map(c=>({...c,caseIds:c.caseIds.map(k=>rename.get(k)!)})));
 }
 if(!cases.length)throw Error('全部来源已分类，但没有可验证用例；不能生成空的回归计划');
 return SuiteSchema.parse({id:id('suite'),projectId,title:source.name+' · 全量设计',sourceHash:source.hash,sourceName:source.name,createdAt:new Date().toISOString(),cases,coverage,...(requirementCoverage.length?{requirementCoverage}:{})});
}
