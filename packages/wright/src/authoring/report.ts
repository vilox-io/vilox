import {mkdir,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {type TestBundle} from './bundle.js';
import {startCodeProcess} from './code-process.js';
import {z} from 'zod';
import {CheckResultSchema,JsonValue} from '../contracts.js';

const Timestamp=z.string().datetime();
export const SuiteArtifactSchema=z.object({path:z.string(),size:z.number().int().nonnegative(),sha256:z.string().regex(/^[a-f0-9]{64}$/)}).strict();
export const SuiteAttemptSchema=z.object({
  target:z.string(),platform:z.enum(['android','ios','harmony']),deviceId:z.string(),deviceModel:z.string().optional(),osVersion:z.string().optional(),reportId:z.string().optional(),attemptId:z.string().optional(),
  verdict:z.enum(['passed','failed','blocked','inconclusive','skipped']),status:z.string(),startedAt:Timestamp.optional(),endedAt:Timestamp.optional(),durationMs:z.number().nonnegative().optional(),cleanup:z.string(),
  model:z.object({calls:z.number().int().nonnegative().optional(),inputTokens:z.number().int().nonnegative().optional(),outputTokens:z.number().int().nonnegative().optional(),durationMs:z.number().nonnegative().optional(),usageStatus:z.enum(['known','estimated','partial','unavailable']).optional(),measuredCalls:z.number().int().nonnegative().optional(),estimatedCalls:z.number().int().nonnegative().optional(),unavailableCalls:z.number().int().nonnegative().optional(),measuredInputTokens:z.number().int().nonnegative().optional(),measuredOutputTokens:z.number().int().nonnegative().optional(),estimatedInputTokens:z.number().int().nonnegative().optional(),estimatedOutputTokens:z.number().int().nonnegative().optional(),reservedTokens:z.number().nonnegative().optional(),reservedCostUsd:z.number().nonnegative().optional()}).strict(),
  appIdentity:z.record(z.string(),JsonValue).optional(),checks:z.array(CheckResultSchema).default([]),outcome:z.literal('action_unknown').optional(),codeCleanup:z.enum(['complete','failed','unknown']).optional(),artifacts:z.array(SuiteArtifactSchema),error:z.string().optional(),
}).strict();
export type SuiteAttempt=z.infer<typeof SuiteAttemptSchema>;
export const SuiteTestSchema=z.object({id:z.string(),title:z.string(),titlePath:z.array(z.string()),tags:z.array(z.string()),source:z.object({file:z.string(),line:z.number().int().positive(),column:z.number().int().positive()}).optional(),attempts:z.array(SuiteAttemptSchema)}).strict();
export const SuiteReportSchema=z.object({
  sourceHash:z.string().regex(/^[a-f0-9]{64}$/),
  schemaVersion:z.literal('vilox-suite-report-1'),runner:z.object({name:z.literal('vilox'),version:z.string()}).strict(),
  startedAt:Timestamp,finishedAt:Timestamp,status:z.enum(['passed','failed','inconclusive','skipped']),exitCode:z.number().int().min(0).max(2),
  tests:z.array(SuiteTestSchema),summary:z.object({total:z.number().int().nonnegative(),passed:z.number().int().nonnegative(),failed:z.number().int().nonnegative(),inconclusive:z.number().int().nonnegative(),skipped:z.number().int().nonnegative().default(0)}).strict(),
}).strict().superRefine((report,context)=>{const total=report.summary.passed+report.summary.failed+report.summary.inconclusive+report.summary.skipped;if(total!==report.summary.total)context.addIssue({code:'custom',path:['summary'],message:'Suite summary counts do not add up'});const status=report.summary.failed?'failed':report.summary.inconclusive||!report.summary.total?'inconclusive':report.summary.skipped===report.summary.total?'skipped':'passed',exitCode=status==='passed'||status==='skipped'?0:status==='failed'?1:2;if(report.status!==status)context.addIssue({code:'custom',path:['status'],message:'Suite status disagrees with summary'});if(report.exitCode!==exitCode)context.addIssue({code:'custom',path:['exitCode'],message:'Suite exit code disagrees with status'});if(Date.parse(report.finishedAt)<Date.parse(report.startedAt))context.addIssue({code:'custom',path:['finishedAt'],message:'Suite finished before it started'});});
export type SuiteReport=z.infer<typeof SuiteReportSchema>;
export type ReporterConfig='line'|'json'|'junit'|'html'|'markdown'|{type:'json'|'junit'|'html'|'markdown';output:string}|{type:'custom';module:string;options?:Record<string,unknown>};
export interface Reporter {
 onTestEnd?(result:ReturnType<typeof finalSuiteResults>[number]):void|Promise<void>;
 onEnd(report:Readonly<SuiteReport>,context:{outputDir:string}):void|Promise<void>;
}
export type ReporterFactory=(options:Record<string,unknown>)=>Reporter;
export interface ReporterWorkerRequest {root:string;module:string;options?:Record<string,unknown>;outputDir:string;bundle:TestBundle;report:SuiteReport}
async function customReport(request:ReporterWorkerRequest){
 const process=await startCodeProcess(request,undefined,'reporter-worker'),child=process.child;child.stdout!.resume();child.stderr!.resume();
 try{await new Promise<void>((resolve,reject)=>{
  const timer=setTimeout(()=>reject(new Error('Custom reporter exceeded 30 seconds')),30000),finish=(error?:Error)=>{clearTimeout(timer);error?reject(error):resolve();};
  child.once('error',finish);child.once('exit',code=>finish(new Error(`Custom reporter exited without a result (${code})`)));
  child.once('message',(message:any)=>finish(message.type==='complete'?undefined:new Error(message.type==='failed'?message.error:'Custom reporter attempted a runtime operation')));process.start();
 });}finally{await process.owned.stop();}
}
export function finalSuiteResults<T extends {attempts:SuiteAttempt[]}>(tests:readonly T[]){
  return tests.flatMap(test=>{
    const targets=new Map<string,SuiteAttempt[]>();
    for(const attempt of test.attempts){const history=targets.get(attempt.target)??[];history.push(attempt);targets.set(attempt.target,history);}
    return [...targets.values()].map(history=>({test,attempt:history.at(-1)!,history,flaky:history.at(-1)!.verdict==='passed'&&history.some(a=>a.verdict==='failed')}));
  });
}
export function finalSuiteAttempts(tests:readonly {attempts:SuiteAttempt[]}[]){return finalSuiteResults(tests).map(result=>result.attempt);}
const escapeXml=(value:unknown)=>String(value).replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;').replaceAll("'",'&apos;');
const escapeHtml=(value:unknown)=>escapeXml(value);
const attemptReason=(attempt:SuiteAttempt)=>attempt.error??(attempt.checks.filter(check=>check.verdict!=='passed').map(check=>`${check.description}: ${check.reason}`).join('; ')||attempt.verdict);
const historyData=(history:SuiteAttempt[])=>history.map(({verdict,error,reportId,attemptId,cleanup,codeCleanup})=>({verdict,error,reportId,attemptId,cleanup,codeCleanup}));
export function reportText(report:SuiteReport){return finalSuiteResults(report.tests).map(({test,attempt,history,flaky})=>`${attempt.verdict==='passed'?'✓':attempt.verdict==='skipped'?'−':'✗'} ${attempt.target} › ${test.title} (${attempt.verdict}${flaky?', flaky':''})${history.length>1?` [${history.length} attempts]`:''}${attempt.verdict==='passed'?'':`: ${attemptReason(attempt)}`}`).join('\n')+`\n${report.summary.passed} passed, ${report.summary.failed} failed, ${report.summary.inconclusive} inconclusive, ${report.summary.skipped} skipped\n`;}
export function reportJunit(report:SuiteReport){
  const results=finalSuiteResults(report.tests);let failures=0,errors=0,skipped=0;
  const cases=results.map(({test,attempt,history,flaky})=>{
    const name=escapeXml(`${attempt.target} › ${test.title}`),time=(history.reduce((sum,a)=>sum+(a.durationMs??0),0)/1000).toFixed(3);
    const tag=attempt.verdict==='passed'?undefined:attempt.verdict==='skipped'?'skipped':attempt.verdict==='failed'?'failure':'error';if(tag==='skipped')skipped++;if(tag==='failure')failures++;if(tag==='error')errors++;
    const verdict=tag?`<${tag} type="${escapeXml(attempt.verdict)}" message="${escapeXml(attemptReason(attempt))}"/>`:'';
    const details=escapeXml(JSON.stringify({retryCount:history.length-1,flaky,attempts:historyData(history)}));
    return`<testcase classname="vilox.${escapeXml(attempt.target)}" name="${name}" time="${time}">${verdict}<system-out>${details}</system-out></testcase>`;
  });
  return`<?xml version="1.0" encoding="UTF-8"?>\n<testsuite name="Vilox" tests="${cases.length}" failures="${failures}" errors="${errors}" skipped="${skipped}">${cases.join('')}</testsuite>\n`;
}
export function reportMarkdown(report:SuiteReport){
  const cell=(value:unknown)=>String(value??'—').replaceAll('|','\\|').replace(/[\r\n]/g,' ');
  const rows=finalSuiteResults(report.tests).map(({test,attempt,history,flaky})=>`| ${cell(attempt.target)} | ${cell(attempt.platform+' '+(attempt.osVersion??''))} | ${cell(test.title)} | ${attempt.verdict}${flaky?' (flaky)':''} | ${history.length} | ${cell(attempt.reportId)} |`);
  const history=finalSuiteResults(report.tests).filter(result=>result.history.length>1).map(({test,attempt,history})=>`### ${cell(attempt.target)} › ${cell(test.title)}\n\n${history.map((a,i)=>`- Attempt ${i+1}: ${a.verdict}${a.error?` — ${cell(a.error)}`:''}`).join('\n')}`).join('\n\n');
  return`# Vilox test report\n\n| Target | Device | Test | Verdict | Attempts | Report |\n| --- | --- | --- | --- | ---: | --- |\n${rows.join('\n')}\n\n**${report.summary.passed} passed · ${report.summary.failed} failed · ${report.summary.inconclusive} inconclusive · ${report.summary.skipped} skipped**\n\n${history}\n`;
}
export function reportHtml(report:SuiteReport){
  const rows=finalSuiteResults(report.tests).map(({test,attempt,history,flaky})=>`<tr><td>${escapeHtml(attempt.target)}</td><td>${escapeHtml(`${attempt.deviceModel??attempt.deviceId} · ${attempt.platform} ${attempt.osVersion??''}`)}</td><td>${escapeHtml(test.title)}</td><td class="${attempt.verdict}">${attempt.verdict}${flaky?' (flaky)':''}</td><td><details><summary>${history.length} attempt(s)</summary><pre>${escapeHtml(JSON.stringify(historyData(history),null,2))}</pre></details></td><td><code>${escapeHtml(attempt.reportId??'—')}</code></td></tr>`);
  return`<!doctype html><meta charset="utf-8"><title>Vilox report</title><style>body{font:14px system-ui;margin:32px;color:#172033}table{border-collapse:collapse;width:100%}th,td{padding:10px;border-bottom:1px solid #ddd;text-align:left}.passed{color:#18794e}.failed{color:#b42318}.blocked,.inconclusive{color:#9a6700}pre{white-space:pre-wrap;overflow-wrap:anywhere}</style><h1>Vilox test report</h1><p>${report.summary.passed} passed · ${report.summary.failed} failed · ${report.summary.inconclusive} inconclusive · ${report.summary.skipped} skipped</p><table><thead><tr><th>Target</th><th>Device</th><th>Test</th><th>Verdict</th><th>Attempts</th><th>Report</th></tr></thead><tbody>${rows.join('')}</tbody></table>`;
}
export async function writeReports(report:SuiteReport,configs:ReporterConfig[],outputDir:string,context?:{root:string;bundle:TestBundle}){await mkdir(outputDir,{recursive:true});const written:string[]=[];for(const config of configs){const type=typeof config==='string'?config:config.type;if(typeof config!=='string'&&config.type==='custom'){
 if(!context)throw new Error('Custom reporters require a frozen source bundle');
 await customReport({...context,module:config.module,options:config.options,outputDir,report});continue;
 }if(type==='line')continue;const fallback=type==='json'?'report.json':type==='junit'?'junit.xml':type==='html'?'report.html':'report.md',file=path.resolve(outputDir,typeof config==='string'?fallback:(config as {output:string}).output);if(file!==path.resolve(outputDir)&&!file.startsWith(path.resolve(outputDir)+path.sep))throw new Error('Reporter output must stay inside outputDir');const value=type==='json'?JSON.stringify(report,null,2)+'\n':type==='junit'?reportJunit(report):type==='html'?reportHtml(report):reportMarkdown(report);await mkdir(path.dirname(file),{recursive:true});await writeFile(file,value);written.push(file);}return written;}
