import {z} from 'zod';
import {ActionRejectedError,ScreenTextConfigSchema} from '@vilox/device/integration';
import {ScreenTextQuerySchema,ScreenTextResultSchema,screenTextConfigHash,matchingScreenText} from './screen-text.js';
import {AssertionDeadline,BudgetExceededError} from './budget.js';
import {ConditionWait,ConditionWaitSummarySchema} from './condition-wait.js';

export const ScreenTextWaitSchema=z.object({timeoutMs:z.number().int().min(1).max(60000),pollIntervalMs:z.number().int().min(100).max(10000)}).strict();
export const ScreenTextConditionsRequestSchema=z.object({config:ScreenTextConfigSchema,queries:z.array(ScreenTextQuerySchema).min(1).max(32),wait:ScreenTextWaitSchema.optional()}).strict();
export type ScreenTextConditionsRequest=z.infer<typeof ScreenTextConditionsRequestSchema>;
const ms=z.number().finite().nonnegative();
const timing=z.object({captureMs:ms,recognitionMs:ms,cleanupMs:ms,persistenceMs:ms}).strict();
export const ScreenTextConditionsResultSchema=z.object({
 schema:z.literal('vilox-screen-text-conditions-v1'),scope:z.literal('screen_text'),status:z.enum(['matched','not_observed','unavailable','failed']),reason:z.enum(['matched','single_capture','deadline','provider_unavailable','provider_failed']),
 queries:z.array(ScreenTextQuerySchema).min(1).max(32),matches:z.array(z.object({index:z.number().int().nonnegative(),lineIds:z.array(z.string())}).strict()).max(32),
 result:ScreenTextResultSchema.optional(),budgetMs:ms,attempts:z.number().int().nonnegative(),omittedSamples:z.number().int().nonnegative(),
 samples:z.array(z.object({resultId:z.string(),observationId:z.string(),imageHash:z.string(),configHash:z.string(),status:z.enum(['completed','unavailable','failed']),matchedIndexes:z.array(z.number().int().nonnegative()),withinBudget:z.boolean(),elapsedMs:ms,timings:timing.optional()}).strict()).max(64),
 timings:timing.extend({totalMs:ms,waitMs:ms}).strict(),
 polling:ConditionWaitSummarySchema.optional(),
 limitations:z.array(z.string().max(4000)).max(32),
}).strict().superRefine((value,ctx)=>{
 const reject=(message:string)=>ctx.addIssue({code:'custom',message});
 if(value.polling&&(value.polling.source!=='ocr'||value.polling.attempts!==value.attempts||value.polling.budgetMs!==value.budgetMs||value.polling.waitingMs!==value.timings.waitMs||value.polling.elapsedMs>value.timings.totalMs||value.status==='matched'&&value.polling.reason!=='matched'))reject('Condition polling differs from its OCR evidence and timing');
 if(value.attempts<value.samples.length+value.omittedSamples)reject('Condition samples exceed attempted reads');
 if(value.matches.length!==(value.result?value.queries.length:0))reject('Condition matches do not cover the exact queries');
 for(const [index,match] of value.matches.entries()){
  const expected=value.result?.status==='completed'?matchingScreenText(value.result,value.queries[index]!).map(line=>line.id):[];
  if(match.index!==index||JSON.stringify(match.lineIds)!==JSON.stringify(expected))reject('Condition matches differ from the exact last OCR result');
 }
 const last=value.samples.at(-1);
 if(Boolean(value.result)!==Boolean(last))reject('Condition result lacks its sampled capture');
 if(value.result&&last&&(last.resultId!==value.result.resultId||last.observationId!==value.result.capture.observationId||last.imageHash!==value.result.imageHash||last.configHash!==value.result.configHash||last.status!==value.result.status||JSON.stringify(last.matchedIndexes)!==JSON.stringify(value.matches.filter(match=>match.lineIds.length).map(match=>match.index))))reject('Condition summary differs from its exact last capture');
 for(const [index,sample] of value.samples.entries()){
  if(sample.elapsedMs>value.timings.totalMs||sample.elapsedMs<(value.samples[index-1]?.elapsedMs??0)||sample.withinBudget!==(sample.elapsedMs<value.budgetMs)||sample.configHash!==value.result?.configHash||sample.matchedIndexes.some((matched,i)=>matched>=value.queries.length||matched<=(sample.matchedIndexes[i-1]??-1)))reject('Condition sample timing, configuration or query indexes differ');
 }
 if(value.status==='matched'&&(value.reason!=='matched'||value.result?.status!=='completed'||!value.matches.every(match=>match.lineIds.length)||!last?.withinBudget||value.timings.totalMs>=value.budgetMs))reject('Matched conditions require timely positive evidence in one completed capture');
 if(value.status==='not_observed'&&!['single_capture','deadline'].includes(value.reason)||value.status==='unavailable'&&(value.reason!=='provider_unavailable'||value.result?.status!=='unavailable')||value.status==='failed'&&(value.reason!=='provider_failed'||value.result?.status!=='failed'))reject('Condition status and reason differ');
});
export type ScreenTextConditionsResult=z.infer<typeof ScreenTextConditionsResultSchema>;
export interface ScreenTextConditionSample {result:ScreenTextConditionsResult['result']&{};timings?:z.infer<typeof timing>}

/** All queries must be positive in one current capture. No union across pages,
 * cached image, absence assertion or implicit native/visual input is admitted. */
export async function readScreenTextConditions(input:ScreenTextConditionsRequest,ports:{read:(deadline:number)=>Promise<ScreenTextConditionSample>;deadline:number;signal:AbortSignal}):Promise<ScreenTextConditionsResult>{
 const request=ScreenTextConditionsRequestSchema.parse(input);
 if(!Number.isFinite(ports.deadline))throw new ActionRejectedError('Screen text conditions require the original bounded owner deadline');
 const budget=new AssertionDeadline(request.wait?.timeoutMs??0,ports.deadline),allowance=budget.budgetMs,elapsed=()=>budget.elapsedMs;
 const polling=new ConditionWait(budget,{source:'ocr',intervalMs:request.wait?.pollIntervalMs??0,once:!request.wait,signal:ports.signal});
 const samples:ScreenTextConditionsResult['samples']=[],seen=new Set<string>(),totals={captureMs:0,recognitionMs:0,cleanupMs:0,persistenceMs:0,waitMs:0};
 let attempts=0,completedSamples=0,result:ScreenTextConditionsResult['result'],matches:ScreenTextConditionsResult['matches']=[],bound:{deviceId:string;appId:string;endedAt:number}|undefined;
 const finish=(status:ScreenTextConditionsResult['status'],reason:ScreenTextConditionsResult['reason'])=>{
  const totalMs=elapsed();if(status==='matched'&&totalMs>=allowance){status='not_observed';reason='deadline';}
  return ScreenTextConditionsResultSchema.parse({schema:'vilox-screen-text-conditions-v1',scope:'screen_text',status,reason,queries:request.queries,matches,result,budgetMs:allowance,attempts,omittedSamples:Math.max(0,completedSamples-samples.length),samples,timings:{...totals,waitMs:polling.summary().waitingMs,totalMs},polling:polling.summary(),limitations:['Only positive literal text in one exact capture is established.','Unmatched OCR does not prove absence, native coverage, image loading or business success.','Read-only conditions do not issue an input target or authorize replay.']});
 };
 const sampled=await polling.run<{status:ScreenTextConditionsResult['status'];reason:ScreenTextConditionsResult['reason']}>(async({deadline})=>{
  let sample:ScreenTextConditionSample;
  try{attempts++;sample=await ports.read(deadline);}
  catch(error){ports.signal.throwIfAborted();if(error instanceof BudgetExceededError)return{state:'stop',value:{status:'not_observed',reason:'deadline'}} as const;throw error;}
  ports.signal.throwIfAborted();result=ScreenTextResultSchema.parse(sample.result);
  if(result.configHash!==screenTextConfigHash(request.config))throw new ActionRejectedError('Screen text condition configuration changed');
  const capture=result.capture;
  if(seen.has(capture.observationId)||bound&&(capture.deviceId!==bound.deviceId||capture.appId!==bound.appId||Date.parse(capture.captureStartedAt)<bound.endedAt))throw new ActionRejectedError('Screen text conditions require a new capture in the same device and App');
  seen.add(capture.observationId);bound={deviceId:capture.deviceId,appId:capture.appId,endedAt:Date.parse(capture.captureEndedAt)};
  if(sample.timings)for(const key of ['captureMs','recognitionMs','cleanupMs','persistenceMs'] as const)totals[key]+=timing.parse(sample.timings)[key];
  const elapsedMs=elapsed(),withinBudget=elapsedMs<allowance;
  matches=request.queries.map((query,index)=>({index,lineIds:result!.status==='completed'?matchingScreenText(result!,query).map(line=>line.id):[]}));
  completedSamples++;samples.push({resultId:result.resultId,observationId:capture.observationId,imageHash:result.imageHash,configHash:result.configHash,status:result.status,matchedIndexes:matches.filter(match=>match.lineIds.length).map(match=>match.index),withinBudget,elapsedMs,timings:sample.timings});if(samples.length>64)samples.shift();
  if(!withinBudget)return{state:'pending',value:{status:'not_observed',reason:'deadline'}} as const;
  if(result.status!=='completed')return{state:'stop',value:{status:result.status,reason:result.status==='unavailable'?'provider_unavailable':'provider_failed'}} as const;
  if(matches.every(match=>match.lineIds.length))return{state:'matched',value:{status:'matched',reason:'matched'}} as const;
  return{state:'pending',value:{status:'not_observed',reason:'single_capture'}} as const;
 });
 return sampled.reason==='deadline'?finish('not_observed','deadline'):finish(sampled.value!.status,sampled.value!.reason);
}
