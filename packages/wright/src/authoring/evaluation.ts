import {z} from 'zod';
import {SuiteReportSchema,finalSuiteResults} from './report.js';
export const EvaluationManifestSchema=z.object({
 name:z.string().min(1),sourceHash:z.string().regex(/^[a-f0-9]{64}$/),
 cases:z.array(z.object({id:z.string().min(1),target:z.string().min(1),expected:z.enum(['passed','failed'])}).strict()).min(1),
 pricing:z.object({inputUsdPerMillion:z.number().nonnegative(),outputUsdPerMillion:z.number().nonnegative()}).strict().optional(),
}).strict().superRefine((manifest,ctx)=>{const keys=manifest.cases.map(c=>JSON.stringify([c.id,c.target]));if(new Set(keys).size!==keys.length)ctx.addIssue({code:'custom',message:'Evaluation cases must be unique per target'});});
/** Ground truth is supplied before evaluation, never inferred from the run's own verdict. */
export function evaluateSuite(rawReport:unknown,rawManifest:unknown){
 const report=SuiteReportSchema.parse(rawReport),manifest=EvaluationManifestSchema.parse(rawManifest);
 if(report.sourceHash!==manifest.sourceHash)throw new Error('Evaluation source bundle differs from the declared benchmark');
 const expected=new Map(manifest.cases.map(c=>[JSON.stringify([c.id,c.target]),c.expected])),results=finalSuiteResults(report.tests);
 if(results.length!==expected.size||results.some(({test,attempt})=>!expected.has(JSON.stringify([test.id,attempt.target]))))throw new Error('Evaluation coverage differs from the declared benchmark');
 const rows=results.map(({test,attempt,history,flaky})=>({id:test.id,target:attempt.target,expected:expected.get(JSON.stringify([test.id,attempt.target]))!,actual:attempt.verdict,flaky,attempts:history.length,durationMs:attempt.durationMs,device:{platform:attempt.platform,model:attempt.deviceModel,osVersion:attempt.osVersion,appIdentity:attempt.appIdentity}}));
 const positive=rows.filter(row=>row.expected==='passed').length,negative=rows.length-positive,successes=rows.filter(row=>row.expected===row.actual).length,falsePasses=rows.filter(row=>row.expected==='failed'&&row.actual==='passed').length,falseFailures=rows.filter(row=>row.expected==='passed'&&row.actual==='failed').length,abstentions=rows.filter(row=>!['passed','failed'].includes(row.actual)).length;
 const attempts=report.tests.flatMap(test=>test.attempts),inputTokens=attempts.reduce((sum,a)=>sum+a.model.inputTokens,0),outputTokens=attempts.reduce((sum,a)=>sum+a.model.outputTokens,0),durations=rows.flatMap(row=>row.durationMs===undefined?[]:[row.durationMs]).sort((a,b)=>a-b);
 const percentile=(p:number)=>durations.length?durations[Math.max(0,Math.ceil(durations.length*p)-1)]!:null;
 return{name:manifest.name,sourceHash:report.sourceHash,summary:{total:rows.length,correct:successes,successRate:successes/rows.length,falsePasses,falsePassRate:negative?falsePasses/negative:null,falseFailures,falseFailureRate:positive?falseFailures/positive:null,abstentions,abstentionRate:abstentions/rows.length,flaky:rows.filter(row=>row.flaky).length},performance:{wallTimeMs:Date.parse(report.finishedAt)-Date.parse(report.startedAt),p50CaseMs:percentile(.5),p95CaseMs:percentile(.95),modelCalls:attempts.reduce((sum,a)=>sum+a.model.calls,0),inputTokens,outputTokens,estimatedCostUsd:manifest.pricing?(inputTokens*manifest.pricing.inputUsdPerMillion+outputTokens*manifest.pricing.outputUsdPerMillion)/1e6:null,costBasis:manifest.pricing?'Caller-supplied flat token rates; cache discounts and provider billing are not verified':'No price supplied'},rows};
}
